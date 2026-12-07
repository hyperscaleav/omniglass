// Command evalbench is `make eval-bench` (#3340): it seeds a synthetic
// corporate fleet (3,000 systems by default), drives a deterministic sample
// stream at the 30 s production cadence through the real ingest path, runs
// each evaluation candidate over it, and writes each candidate's latency,
// tick lag, throughput, ingest latency, cost per evaluation by rule kind and
// correctness digest as JSON for the scaling page. With no -primary-dsn it
// runs on a throwaway Postgres 18 container; the VM run names its primary
// (and its synchronous standby) by DSN. A diagnostic, never a gate
// (ADR-0094).
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/hyperscaleav/omniglass/internal/evalbench"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "eval bench:", err)
		os.Exit(1)
	}
}

func run() error {
	d := evalbench.DefaultConfig()
	var (
		systems    = flag.Int("systems", d.Systems, "corporate systems in the fleet")
		duration   = flag.Duration("duration", time.Duration(d.SimSeconds)*time.Second, "simulated time the stream runs")
		speed      = flag.Float64("speed", d.Speed, "simulated seconds per wall second (0: as fast as the database allows)")
		batch      = flag.Int("batch", d.BatchRows, "samples per ingest batch (a unit's samples are never split)")
		seed       = flag.Uint64("seed", d.Stream.Seed, "the stream's seed; one seed is one input")
		cadence    = flag.Duration("cadence", time.Duration(d.Stream.Cadence)*time.Second, "how often each series is sampled")
		every      = flag.Duration("change-every", time.Duration(d.Stream.ChangeEvery)*time.Second, "a unit's mean time between scripted changes")
		hold       = flag.Duration("fault-hold", time.Duration(d.Stream.FaultHold)*time.Second, "how long a scripted fault holds")
		drain      = flag.Duration("drain", time.Duration(d.DrainLimit)*time.Second, "most simulated time to wait, after the stream, for awaited outcomes")
		candidates = flag.String("candidates", "", "comma-separated evaluators to run (default all)")
		primary    = flag.String("primary-dsn", "", "the primary to run on (default a throwaway container); its database is the maintenance one")
		standby    = flag.String("standby-dsn", "", "the primary's standby, to read its round trip")
		out        = flag.String("out", "docs/src/generated/eval-bench.json", "the JSON report's path")
	)
	flag.Parse()
	cfg := evalbench.Config{Systems: *systems, SimSeconds: int(duration.Seconds()), Speed: *speed, BatchRows: *batch,
		Stream:     evalbench.StreamConfig{Seed: *seed, Cadence: int(cadence.Seconds()), ChangeEvery: int(every.Seconds()), FaultHold: int(hold.Seconds())},
		PrimaryDSN: *primary, StandbyDSN: *standby, DrainLimit: int(drain.Seconds()), Now: time.Now(), Log: os.Stderr}
	if *candidates != "" {
		for _, c := range strings.Split(*candidates, ",") {
			cfg.Candidates = append(cfg.Candidates, strings.TrimSpace(c))
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	rep, err := evalbench.Run(ctx, cfg)
	if err != nil {
		return err
	}
	for _, c := range rep.Candidates {
		fmt.Printf("%s: %.1f s wall, %d samples (%.0f/s), %.0f evaluations/s, ingest p50 %.2f ms p99 %.2f ms, digest %s\n",
			c.Name, c.WallSeconds, c.Samples, c.SamplesPerS, c.EvalsPerS, c.Ingest.P50Ms, c.Ingest.P99Ms, c.Digest.SHA256[:12])
		for _, o := range c.Outcome {
			fmt.Printf("  outcome %-16s n %5d  p50 %9.2f ms  p99 %9.2f ms  max %9.2f ms  unresolved %d\n",
				o.Kind, o.Latency.N, o.Latency.P50Ms, o.Latency.P99Ms, o.Latency.MaxMs, o.Unresolved)
		}
		for _, k := range c.Costs {
			if k.Evaluations == 0 {
				continue
			}
			fmt.Printf("  cost %-10s %-16s %7d evals  %6.2f ms wall  %6.2f ms db  %6.1f stmts  %8.0f WAL B  per evaluation\n",
				k.Phase, k.Kind, k.Evaluations, k.WallMsPerEval, k.DBMsPerEval, k.StmtsPerEval, k.WALPerEval)
		}
	}
	return evalbench.WriteJSON(*out, rep)
}
