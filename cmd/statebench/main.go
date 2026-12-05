// Command statebench is `make state-bench` (#3216): it measures one
// operation's cost in each home state can have (Postgres 18 in a throwaway
// container, embedded NATS JetStream key-value buckets and streams at file and
// memory storage, R1 and a 3-node R3, and a mutex-guarded map) at the same
// value sizes on one host, and writes the figures and the host as JSON for
// the "Where state lives" page. A diagnostic, never a gate (ADR-0094). Run it
// on a quiet host of the perf baseline's class; the committed JSON says which.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/hyperscaleav/omniglass/internal/statebench"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "state bench:", err)
		os.Exit(1)
	}
}

func run() error {
	d := statebench.DefaultSettings()
	var (
		iterations = flag.Int("iterations", d.Iterations, "timed operations per figure")
		warmup     = flag.Int("warmup", d.Warmup, "untimed operations before each figure")
		keys       = flag.Int("keys", d.Keys, "distinct keys each store holds")
		batch      = flag.Int("batch", d.Batch, "rows per batched upsert and marks per fetch")
		sizes      = flag.String("sizes", "64,1024", "value sizes in bytes")
		dir        = flag.String("dir", "", "where the NATS stores go (default the system temp dir)")
		out        = flag.String("out", "docs/src/generated/state-bench.json", "the JSON report's path")
	)
	flag.Parse()
	s := statebench.Settings{Iterations: *iterations, Warmup: *warmup, Keys: *keys, Batch: *batch, MemoryRun: d.MemoryRun}
	for _, v := range strings.Split(*sizes, ",") {
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil || n < 1 {
			return fmt.Errorf("-sizes: %q is not a byte count", v)
		}
		s.ValueSizes = append(s.ValueSizes, n)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	rep, err := statebench.Run(ctx, statebench.Config{Settings: s, Dir: *dir, Now: time.Now(), Log: os.Stderr})
	if err != nil {
		return err
	}
	for _, r := range rep.Results {
		b := "-"
		if r.BytesPerOp != nil {
			b = fmt.Sprintf("%.0f %s", *r.BytesPerOp, r.BytesKind)
		}
		fmt.Printf("%-24s %-13s %5d B  p50 %9.3f us  p99 %9.3f us  %10.0f ops/s  %s\n",
			r.Home, r.Op, r.ValueBytes, r.P50Micros, r.P99Micros, r.OpsPerSec, b)
	}
	return statebench.WriteJSON(*out, rep)
}
