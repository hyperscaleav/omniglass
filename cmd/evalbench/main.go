// Command evalbench is `make eval-bench` (#3340): it runs each evaluation
// candidate over a synthetic fleet (internal/evalbench) and writes one run's
// JSON report; `evalbench merge` puts runs into the file the scaling page
// renders. A diagnostic, never a gate (ADR-0094).
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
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
		scenarioN  = flag.String("scenario", "", "the shipped scenario the fleet is resolved from (default corporate; university has the reference standards)")
		standard   = flag.String("standard", "", "make every system of the fleet one standard of the scenario, each device driven at its product's rates (a name, or parent/variant such as classroom/medium); empty is the scenario's mix at the stream's cadence")
		faultRate  = flag.Float64("fault-rate", 1, "with -standard: multiply how often devices go into and out of a fault, which moves the alarms (2 doubles the fault toggles)")
		churnRate  = flag.Float64("churn-rate", 1, "with -standard: multiply how often values change without a fault, which moves the evaluations they set off and nothing else (2 doubles the value changes)")
		clock      = flag.String("clock", d.Clock, "wall (a measurement, at the real cadence) or sim (a simulated clock the database reads; for development, its report is not a measurement)")
		warmup     = flag.Duration("warmup", 0, "run the stream this long before the measured window, unmeasured: every rate, share and count of a run covers the steady window after it (-duration), not the warm-up (0: measure from the start)")
		duration   = flag.Duration("duration", time.Duration(d.SimSeconds)*time.Second, "how long the measured stream runs, on the run's clock (after -warmup)")
		speed      = flag.Float64("speed", d.Speed, "on -clock sim, simulated seconds per wall second (0: as fast as the database allows)")
		batch      = flag.Int("batch", d.BatchRows, "samples per ingest batch (a unit's samples are never split)")
		seed       = flag.Uint64("seed", d.Stream.Seed, "the stream's seed; one seed is one input")
		cadence    = flag.Duration("cadence", time.Duration(d.Stream.Cadence)*time.Second, "how often each series is sampled")
		every      = flag.Duration("change-every", time.Duration(d.Stream.ChangeEvery)*time.Second, "a unit's mean time between scripted changes")
		drain      = flag.Duration("drain", time.Duration(d.DrainLimit)*time.Second, "most time to wait, on the run's clock, after the stream for awaited outcomes")
		evalBatch  = flag.Int("eval-batch", d.EvalBatch, "the production candidate's marks or owners a batch")
		replicas   = flag.Int("replicas", 1, "evaluators holding disjoint evaluation keys by a static hash (2 needs the wall clock)")
		dropWakes  = flag.Float64("drop-wakes", 0, "percent of the production candidate's wake-ups lost on purpose, to measure its fallback to the durable marks")
		records    = flag.Float64("records", 0, "the records fleet: the share (0 to 1) of the components with collected keys a platform service reports as its records instead of themselves, to measure what a record's values cost (0: no records)")
		unlinked   = flag.Float64("unlinked", 0, "of the records fleet, the share (0 to 1) of records nothing is linked to: their values are stored with no subject and no rule evaluates them")
		platform   = flag.Bool("platform", false, "the platform fleet: one meeting platform fills a slot on every system, goes down a quarter of the way through the run and comes back at three eighths; reports how long it takes to reach every system, and how long an edit to one of them takes meanwhile (needs -clock wall)")
		actions    = flag.Bool("actions", d.Actions, "bind the action rules (a webhook to a receiver the bench starts, and a person's inbox) and drive the outbox worker; -actions=false runs the same fleet without them, to read their effect on the evaluators")
		burst      = flag.Int("burst", d.Stream.BurstUnits, "faultable units the stream faults at once, midway through the stream, to fill the outbox (0: no burst)")
		candidates = flag.String("candidates", "", "comma-separated evaluators to run (default all)")
		steps      = flag.String("capacity-steps", "", "capacity mode: comma-separated fleet sizes, ascending (0,3000,6000,12000; a first 0 is the idle step, the server with no fleet): each is run on the wall clock until a size does not keep up; reports the largest that held and what gave out at the next (needs -clock wall)")
		paces      = flag.String("saturate-paces", "", "saturation mode: comma-separated paces, ascending (1,1.5,2,3,4,6,8): at each fleet size of -capacity-steps (or -systems), the stream runs at each pace (its seconds a wall second) on a fresh copy of the fleet, ingest on the server's landing slots, until the pipeline's and ingest's backlogs have both grown; reports each queue's measured maximum (needs -clock wall)")
		satSecs    = flag.Duration("saturate-seconds", 120*time.Second, "saturation mode: how long each pace runs")
		landing    = flag.Int("landing-slots", 0, "capacity mode: batches each replica lands at once (0: the server's count)")
		abortLate  = flag.Duration("capacity-abort-late", 0, "capacity mode: cut a step's stream short when ingest starts this far behind its schedule (default 30s)")
		primary    = flag.String("primary-dsn", "", "the primary to run on (default a throwaway container); its database is the maintenance one")
		standby    = flag.String("standby-dsn", "", "the primary's standby, to read its round trip")
		out        = flag.String("out", "bin/eval-bench-run.json", "the JSON report's path (evalbench merge puts runs into the page's file)")
	)
	flag.Parse()
	cfg := d
	cfg.Systems, cfg.Clock, cfg.SimSeconds, cfg.Speed, cfg.BatchRows = *systems, *clock, int(duration.Seconds()), *speed, *batch
	cfg.Scenario, cfg.Standard = *scenarioN, *standard
	cfg.FaultRate, cfg.ChurnRate = *faultRate, *churnRate
	cfg.WarmupSeconds = int(warmup.Seconds())
	cfg.EvalBatch, cfg.Replicas, cfg.DropWakes = *evalBatch, *replicas, *dropWakes
	cfg.Stream = evalbench.StreamConfig{Seed: *seed, Cadence: int(cadence.Seconds()), ChangeEvery: int(every.Seconds()), BurstUnits: *burst}
	cfg.Actions, cfg.Records, cfg.Unlinked, cfg.Platform = *actions, *records, *unlinked, *platform
	cfg.PrimaryDSN, cfg.StandbyDSN, cfg.DrainLimit, cfg.Now, cfg.Log = *primary, *standby, int(drain.Seconds()), time.Now(), os.Stderr
	if *steps != "" {
		for _, f := range strings.Split(*steps, ",") {
			n, err := strconv.Atoi(strings.TrimSpace(f))
			if err != nil {
				return fmt.Errorf("-capacity-steps %q: %w", *steps, err)
			}
			cfg.CapacitySteps = append(cfg.CapacitySteps, n)
		}
	}
	cfg.AbortLate = *abortLate
	cfg.LandingSlots = *landing
	if *paces != "" {
		for _, f := range strings.Split(*paces, ",") {
			p, err := strconv.ParseFloat(strings.TrimSpace(f), 64)
			if err != nil {
				return fmt.Errorf("-saturate-paces %q: %w", *paces, err)
			}
			cfg.SaturatePaces = append(cfg.SaturatePaces, p)
		}
		cfg.SaturateSeconds = int(satSecs.Seconds())
	}
	if *candidates != "" {
		for _, c := range strings.Split(*candidates, ",") {
			cfg.Candidates = append(cfg.Candidates, strings.TrimSpace(c))
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	rep, runErr := evalbench.Run(ctx, cfg)
	if runErr != nil && len(rep.Capacity) == 0 && len(rep.Saturation) == 0 {
		return runErr
	}
	if !rep.Measurement {
		fmt.Println("simulated clock: this report is not a measurement")
	}
	for _, r := range rep.Saturation {
		fmt.Printf("%s on %d replica(s), saturation:\n", r.Candidate, r.Replicas)
		for _, f := range r.Fleets {
			if f.Failed != "" {
				fmt.Printf("  %6d systems: failed: %s\n", f.Systems, f.Failed)
				continue
			}
			for _, lv := range f.Levels {
				fmt.Printf("  %6d systems, pace %4.2f:", f.Systems, lv.Pace)
				for _, q := range lv.Queues {
					held := "held"
					if !q.Bounded {
						held = "grew"
					}
					fmt.Printf("  %s %.1f/s, backlog %s (%.1f/s)", q.Queue, q.CompletedPerS, held, q.BacklogPerS)
				}
				fmt.Println()
			}
			for _, m := range f.Max {
				at := "the most it did"
				if !m.Reached {
					at = "at least: no pace made its backlog grow"
				}
				fmt.Printf("  %6d systems: %s maximum %.2f %s a second (%s)\n", f.Systems, m.Queue, m.PerS, m.Unit, at)
			}
		}
	}
	for _, r := range rep.Capacity {
		fmt.Printf("%s on %d replica(s): largest fleet that held: %d systems\n", r.Candidate, r.Replicas, r.LargestHeld)
		for _, st := range r.Steps {
			if st.Failed != "" {
				fmt.Printf("  %6d systems: failed: %s\n", st.Systems, st.Failed)
				continue
			}
			fmt.Printf("  %6d systems: %s; calc p99 %.0f ms, steady sweep p99 %.0f ms, ingest start p99 %.0f ms, %.0f evaluations/s, evaluator %.0f millicores\n",
				st.Systems, st.Verdict, st.CalcTickLag.P99Ms, st.SweepLag.P99Ms, st.IngestStartLag.P99Ms, st.EvalsPerS, st.EvaluatorMillicores)
			fmt.Printf("          members per system: mean %.2f, %d to %d, over %d systems\n", st.Members.Mean, st.Members.Min, st.Members.Max, st.Members.Systems)
			var opened, cleared int64
			for _, c := range st.AlarmChanges {
				opened += c.Opened
				cleared += c.Cleared
			}
			fmt.Printf("          alarm changes: %d opened, %d cleared, by %d rules\n", opened, cleared, len(st.AlarmChanges))
			for _, p := range st.PipelinePhases {
				fmt.Printf("          %s: %d passes, %.0f ms; %d statements, %.0f database ms; %d commits, %.0f commit ms\n",
					p.Phase, p.Passes, p.WallMs, p.Statements, p.DBMs, p.Commits, p.CommitMs)
			}
			if b := st.Burst; b != nil {
				drain := fmt.Sprintf("its queue drained in %.0f s", b.DrainS)
				if !b.Drained {
					drain = fmt.Sprintf("its queue had not drained after %.0f s", b.DrainS)
				}
				fmt.Printf("          burst: %d sweeps, the slowest %.0f ms; %s\n", b.Sweeps, b.SweepMaxMs, drain)
			}
		}
		if r.StopsHoldingAt != nil {
			fmt.Printf("  stops holding at %d systems\n", *r.StopsHoldingAt)
		}
		if b := r.Next; b != nil {
			fmt.Printf("  bottleneck at %d systems: %s (%.2f of its limit), %.0f of %.0f database ms/s\n", b.Systems, b.Phase, b.LagRatio, b.PhaseDBMsPerS, b.TotalDBMsPerS)
		}
	}
	if p := rep.Fleet.Platform; p != nil && p.SlotFillMs.N > 0 {
		fmt.Printf("platform: fills a slot on %d systems; one link p50 %.1f ms p99 %.1f ms, giving a standard the slot max %.0f ms\n",
			p.Systems, p.LinkMs.P50Ms, p.LinkMs.P99Ms, p.SlotFillMs.MaxMs)
	}
	for _, c := range rep.Candidates {
		fmt.Printf("%s: %.1f s wall, %d samples (%.0f/s), %.0f evaluations/s, ingest p50 %.2f ms p99 %.2f ms, digest %s\n",
			c.Name, c.WallSeconds, c.Samples, c.SamplesPerS, c.EvalsPerS, c.Ingest.P50Ms, c.Ingest.P99Ms, c.Digest.SHA256[:12])
		if r := c.Resources; r != nil {
			fmt.Printf("  %s\n", r)
		}
		if o := c.Own; o != nil {
			if m := o.EvalKeyMap; m != nil {
				fmt.Printf("  eval-key map: %d entries, %.0f B each, built in %.1f ms; %d misses, %d invalidations\n",
					m.Entries, m.BytesPerEntry, m.BuildMs, m.Misses, m.Invalidations)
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
		if p := c.Platform; p != nil {
			for _, t := range []struct {
				what string
				turn evalbench.PlatformTurn
			}{{"down", p.Down}, {"back", p.Up}} {
				fmt.Printf("  platform %s at %.0f s: written in %.0f ms, reached %d of %d systems in %.1f s\n",
					t.what, t.turn.AtS, t.turn.WriteMs, t.turn.Reached, p.Systems, t.turn.AllMs/1000)
			}
			fmt.Printf("  edits of a system it serves: before p50 %.1f ms p99 %.1f ms max %.1f ms (n %d); during p50 %.1f ms p99 %.1f ms max %.1f ms (n %d)\n",
				p.EditsBefore.P50Ms, p.EditsBefore.P99Ms, p.EditsBefore.MaxMs, p.EditsBefore.N,
				p.EditsDuring.P50Ms, p.EditsDuring.P99Ms, p.EditsDuring.MaxMs, p.EditsDuring.N)
		}
		if a := c.Actions; a != nil {
			fmt.Printf("  actions: %d rows queued, %d taken by the worker, %d requests received; webhook latency p50 %.1f ms p99 %.1f ms max %.1f ms (n %d)\n",
				a.Queued, a.Taken, a.Received, a.Latency.P50Ms, a.Latency.P99Ms, a.Latency.MaxMs, a.Latency.N)
			b := a.Backlog
			fmt.Printf("  outbox backlog: steady max %d, peak %d at %.1f s after the burst of %d units, drained %v in %.1f s\n",
				b.SteadyMax, b.PeakDepth, b.PeakAtS, a.BurstUnits, b.Drained, b.DrainS)
		}
		for _, w := range c.WindowCosts {
			fmt.Printf("  window %-16s %-6s %7d evals  %6.2f ms wall  %6.4f cpu ms  per evaluation\n", w.Kind, w.WindowClass, w.Evaluations, w.WallMsPerEval, w.CPUPerEval)
		}
	}
	for _, e := range rep.EntityRAM {
		fmt.Printf("entity RAM %-26s %6.0f B each over %d entries\n", e.Entity, e.BytesPerEntry, e.Entries)
	}
	// A capacity run that failed at a step still writes what finished, then
	// exits non-zero with the failure.
	if err := evalbench.WriteJSON(*out, rep); err != nil {
		return errors.Join(runErr, err)
	}
	return runErr
}

// merge is `evalbench merge`: it puts run reports into the one file the
// scaling page renders, a section a question:
//
//	evalbench merge [-out path] [-host-kind what] [-standby-on where] [-standards-ref ref:dir] section=report.json[,report.json...] ...
//
// The sections are single_replica, wake_drops, two_replicas, capacity (runs
// of -capacity-steps), no_actions (the single-replica run with -actions=false,
// for the action rules' effect on the evaluators), correctness and standards
// (the capacity campaign, #3618); every run must come from one host class.
// The standards runs are stored slim: each names where its full report is
// kept (-standards-ref, a git ref and the directory in it that holds the
// reports by file name) and the SHA-256 of its bytes.
func merge(args []string) error {
	fs := flag.NewFlagSet("merge", flag.ContinueOnError)
	out := fs.String("out", "docs/src/generated/eval-bench.json", "the merged report's path")
	kind := fs.String("host-kind", "", "what the host is (VM, laptop), as the page says it")
	standbyOn := fs.String("standby-on", "", "where the synchronous standby ran (no run can read it), as the page says it")
	standardsRef := fs.String("standards-ref", "", "where the standards runs' full reports are kept, as <git ref>:<directory> (refs/bench/campaign-3618:bench/campaign-3618); each report is the file of its name there")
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
			r, sum, err := evalbench.ReadReport(p)
			if err != nil {
				return err
			}
			s.Reports = append(s.Reports, r)
			if id == evalbench.SectionStandards && *standardsRef != "" {
				s.Stored = append(s.Stored, evalbench.StoredReport{Ref: storedAt(*standardsRef, p), SHA256: sum})
			}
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

// storedAt is where the report read from path is kept under ref
// ("<git ref>:<directory>"): the file of its name in that directory.
func storedAt(ref, path string) string {
	return strings.TrimSuffix(ref, "/") + "/" + filepath.Base(path)
}
