// Command evalbench is `make eval-bench` (#3340): it seeds a synthetic
// corporate fleet (3,000 systems by default), drives a deterministic sample
// stream at the 30 s production cadence through the real ingest path, runs
// each evaluation candidate over it, and writes each candidate's latency,
// tick lag, throughput, ingest latency, cost per evaluation by rule kind and
// correctness digest as one run's JSON report; `evalbench merge` puts runs
// into the file the scaling page renders. It runs on the wall
// clock at the real cadence; -clock sim is a development look whose report
// is not a measurement. With no -primary-dsn it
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
	if len(os.Args) > 1 && os.Args[1] == "merge" {
		return merge(os.Args[2:])
	}
	d := evalbench.DefaultConfig()
	var (
		systems    = flag.Int("systems", d.Systems, "corporate systems in the fleet")
		clock      = flag.String("clock", d.Clock, "wall (a measurement, at the real cadence) or sim (a simulated clock the database reads; for development, its report is not a measurement)")
		duration   = flag.Duration("duration", time.Duration(d.SimSeconds)*time.Second, "how long the stream runs, on the run's clock")
		speed      = flag.Float64("speed", d.Speed, "on -clock sim, simulated seconds per wall second (0: as fast as the database allows)")
		batch      = flag.Int("batch", d.BatchRows, "samples per ingest batch (a unit's samples are never split)")
		seed       = flag.Uint64("seed", d.Stream.Seed, "the stream's seed; one seed is one input")
		cadence    = flag.Duration("cadence", time.Duration(d.Stream.Cadence)*time.Second, "how often each series is sampled")
		every      = flag.Duration("change-every", time.Duration(d.Stream.ChangeEvery)*time.Second, "a unit's mean time between scripted changes")
		drain      = flag.Duration("drain", time.Duration(d.DrainLimit)*time.Second, "most simulated time to wait, after the stream, for awaited outcomes")
		workers    = flag.Int("workers", d.Workers, "the per-mark-parallel candidate's workers")
		evalBatch  = flag.Int("eval-batch", d.EvalBatch, "the set-based candidates' marks or owners a batch")
		replicas   = flag.Int("replicas", 1, "evaluators holding disjoint owner keys by a static hash (2 needs the wall clock)")
		dropWakes  = flag.Float64("drop-wakes", 0, "percent of the wake candidate's wake-ups lost on purpose, to measure its fallback to the durable marks")
		candidates = flag.String("candidates", "", "comma-separated evaluators to run (default all)")
		primary    = flag.String("primary-dsn", "", "the primary to run on (default a throwaway container); its database is the maintenance one")
		standby    = flag.String("standby-dsn", "", "the primary's standby, to read its round trip")
		out        = flag.String("out", "bin/eval-bench-run.json", "the JSON report's path (evalbench merge puts runs into the page's file)")
	)
	flag.Parse()
	cfg := d
	cfg.Systems, cfg.Clock, cfg.SimSeconds, cfg.Speed, cfg.BatchRows = *systems, *clock, int(duration.Seconds()), *speed, *batch
	cfg.Workers, cfg.EvalBatch, cfg.Replicas, cfg.DropWakes = *workers, *evalBatch, *replicas, *dropWakes
	cfg.Stream = evalbench.StreamConfig{Seed: *seed, Cadence: int(cadence.Seconds()), ChangeEvery: int(every.Seconds())}
	cfg.PrimaryDSN, cfg.StandbyDSN, cfg.DrainLimit, cfg.Now, cfg.Log = *primary, *standby, int(drain.Seconds()), time.Now(), os.Stderr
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
	if !rep.Measurement {
		fmt.Println("simulated clock: this report is not a measurement")
	}
	for _, c := range rep.Candidates {
		fmt.Printf("%s: %.1f s wall, %d samples (%.0f/s), %.0f evaluations/s, ingest p50 %.2f ms p99 %.2f ms, digest %s\n",
			c.Name, c.WallSeconds, c.Samples, c.SamplesPerS, c.EvalsPerS, c.Ingest.P50Ms, c.Ingest.P99Ms, c.Digest.SHA256[:12])
		if o := c.Own; o != nil {
			if m := o.OwnerMap; m != nil {
				fmt.Printf("  owner map: %d entries, %.0f B each, built in %.1f ms; %d misses, %d invalidations\n",
					m.Entries, m.BytesPerEntry, m.BuildMs, m.Misses, m.Invalidations)
			}
			if w := o.Watermark; w != nil {
				fmt.Printf("  watermark: %d scans, %d series read, %d judged, %d keys behind\n", w.Scans, w.SeriesRead, w.SeriesAdmitted, w.KeysBehind)
			}
			if w := o.Wakes; w != nil {
				fmt.Printf("  wakes: %d carried, %d dropped, %d fallbacks; %d due mark rows (%.1f per landing)\n",
					w.Carried, w.Dropped, w.Fallbacks, w.DueMarkRows, o.DurableWritesPerLanding)
			}
		}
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

// merge is `evalbench merge`: it puts run reports into the one file the
// scaling page renders, a section a question:
//
//	evalbench merge [-out path] [-host-kind what] [-standby-on where] section=report.json[,report.json...] ...
//
// The sections are single_replica, wake_drops, two_replicas and
// correctness; every run must come from one host class.
func merge(args []string) error {
	fs := flag.NewFlagSet("merge", flag.ContinueOnError)
	out := fs.String("out", "docs/src/generated/eval-bench.json", "the merged report's path")
	kind := fs.String("host-kind", "", "what the host is (VM, laptop), as the page says it")
	standbyOn := fs.String("standby-on", "", "where the synchronous standby ran (no run can read it), as the page says it")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() == 0 {
		return fmt.Errorf("merge: name a section and its reports, e.g. single_replica=a.json,b.json")
	}
	var in []evalbench.SectionInput
	for _, a := range fs.Args() {
		id, paths, ok := strings.Cut(a, "=")
		if !ok || paths == "" {
			return fmt.Errorf("merge: %q: want section=report.json[,report.json...]", a)
		}
		s := evalbench.SectionInput{ID: id}
		for _, p := range strings.Split(paths, ",") {
			r, err := evalbench.ReadReport(p)
			if err != nil {
				return err
			}
			s.Reports = append(s.Reports, r)
		}
		in = append(in, s)
	}
	m, err := evalbench.Merge(in, *kind, *standbyOn)
	if err != nil {
		return err
	}
	fmt.Println(m.HostClass.Summary)
	return evalbench.WriteMerged(*out, m)
}
