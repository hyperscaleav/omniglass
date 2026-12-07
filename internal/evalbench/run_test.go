package evalbench

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// TestRunIsDeterministicEndToEnd runs candidate 1 over a tiny corporate fleet
// on the simulated clock twice, each on a Postgres container of its own, and
// reads the report back: every rule kind has bound owners and outcomes,
// every kind's evaluations carry a cost, the report says it is no
// measurement, and the two runs of one seed leave the same digest.
func TestRunIsDeterministicEndToEnd(t *testing.T) {
	// Serial: two containers and a timed loop; the figures are not asserted,
	// but a run beside other tests is slower to no end.
	if testing.Short() {
		t.Skip("starts two Postgres containers")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	cfg := DefaultConfig()
	cfg.Clock = ClockSim
	cfg.Systems, cfg.SimSeconds, cfg.DrainLimit = 20, 180, 60
	cfg.Candidates = storage.EvaluatorNames()[:1]
	cfg.Stream.ChangeEvery = 40
	cfg.Now = time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
	cfg.Log = testLog{t}
	first, err := Run(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "eval-bench.json")
	if err := WriteJSON(path, first); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var rep Report
	if err := json.Unmarshal(b, &rep); err != nil {
		t.Fatalf("the report is not valid JSON: %v", err)
	}
	if rep.Date != "2026-12-07" || rep.Host.Postgres == "" || rep.Host.Cores < 1 || rep.Host.PostgresSettings["fsync"] != "on" || rep.Host.CommitRoundTripMs <= 0 {
		t.Fatalf("report header: date %q, host %+v; want the date, the server and the commit round trip", rep.Date, rep.Host)
	}
	if rep.Measurement || rep.Settings.Clock != ClockSim || !strings.Contains(rep.NotMeasured[0].Why, "simulated clock") {
		t.Fatalf("a simulated-clock report: measurement %v, clock %q, first omission %+v; want it marked no measurement", rep.Measurement, rep.Settings.Clock, rep.NotMeasured[0])
	}
	if rep.Fleet.Seed.Systems != 20 || rep.Fleet.Series == 0 {
		t.Fatalf("fleet = %+v, want 20 systems and series to drive", rep.Fleet)
	}
	if len(rep.Candidates) != 1 || rep.Candidates[0].Name != storage.EvaluatorNames()[0] {
		t.Fatalf("candidates = %d, want candidate 1 alone", len(rep.Candidates))
	}
	c := rep.Candidates[0]
	if c.Samples == 0 || c.Refused != 0 || c.Ingest.N != c.Batches || c.SamplesPerS <= 0 || c.EvalsPerS <= 0 || c.CalcTickLag.N == 0 || c.SweepLag.N == 0 {
		t.Fatalf("candidate %+v, want samples landed unrefused, every batch timed, both ticks timed and both rates", c)
	}
	costed := map[storage.EvalKind]bool{}
	for _, k := range c.Costs {
		if k.Role == "" || (k.Kind == "") != (k.Role == RoleLanding) {
			t.Errorf("an anonymous cost row: %+v", k)
		}
		if k.Role == RoleEvaluation && k.Evaluations > 0 && k.Statements > 0 && k.StmtsPerEval > 0 && k.WallMsPerEval > 0 {
			costed[k.Kind] = true
		}
	}
	for _, k := range storage.EvalKinds() {
		if rep.Fleet.BoundOwners[k] == 0 || len(rep.Fleet.Driven[k]) == 0 {
			t.Errorf("%s: %d bound owners, driven %v; want both", k, rep.Fleet.BoundOwners[k], rep.Fleet.Driven[k])
		}
		if !costed[k] {
			t.Errorf("%s: no evaluation cost in %+v", k, c.Costs)
		}
	}
	for _, o := range c.Outcome {
		if o.Latency.N == 0 || o.Unresolved != 0 {
			t.Errorf("%s: %d outcomes timed, %d never came; want some and none", o.Kind, o.Latency.N, o.Unresolved)
		}
	}
	if c.Digest.SHA256 == "" || c.Digest.Rows["alarms"] == 0 || c.Digest.Rows["system_calc"] == 0 {
		t.Fatalf("digest = %+v, want alarms and calc outputs hashed", c.Digest)
	}

	second, err := Run(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if got := second.Candidates[0].Digest; got.SHA256 != c.Digest.SHA256 {
		t.Fatalf("two runs of seed %d: digests %s %v and %s %v", cfg.Stream.Seed, c.Digest.SHA256, c.Digest.Rows, got.SHA256, got.Rows)
	}
}

// TestWallClockRunsMatch runs candidate 1 twice on the wall clock, at the
// real cadence, over a tiny fleet whose rules' sustains are capped at a
// second and with the sweep every second, so it ends in under a minute: the
// fault hold derived from the rules makes every fault fire and every
// recovery clear in both runs, so their digests match whatever the timing.
func TestWallClockRunsMatch(t *testing.T) {
	// Serial: a wall-clock run, paced to the second.
	if testing.Short() {
		t.Skip("starts a Postgres container and runs on the wall clock")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	cfg := DefaultConfig()
	cfg.Systems, cfg.SimSeconds, cfg.DrainLimit = 20, 20, 30
	cfg.SweepEvery, cfg.sustainCap = 1, time.Second
	cfg.Stream.Cadence, cfg.Stream.ChangeEvery = 3, 3
	cfg.Candidates = []string{storage.EvaluatorNames()[0], storage.EvaluatorNames()[0]}
	cfg.Now, cfg.Log = time.Now(), testLog{t}
	start := time.Now()
	rep, err := Run(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("two wall-clock runs in %s", time.Since(start).Round(time.Second))
	if !rep.Measurement || rep.Settings.Clock != ClockWall || rep.Settings.Stream.FaultHold != 9 {
		t.Fatalf("measurement %v, clock %q, fault hold %d s; want a wall-clock measurement holding 9 s",
			rep.Measurement, rep.Settings.Clock, rep.Settings.Stream.FaultHold)
	}
	a, b := rep.Candidates[0], rep.Candidates[1]
	for _, c := range rep.Candidates {
		if c.WallSeconds < float64(cfg.SimSeconds)-1 {
			t.Fatalf("a %d s stream took %.1f s on the wall clock", cfg.SimSeconds, c.WallSeconds)
		}
		fired := false
		for _, o := range c.Outcome {
			if o.Unresolved != 0 {
				t.Errorf("%s: %d outcomes never came", o.Kind, o.Unresolved)
			}
			fired = fired || (o.Kind == storage.EvalSystemEvent && o.Latency.N > 0)
		}
		if !fired {
			t.Errorf("no system event rule fired or cleared in %+v", c.Outcome)
		}
	}
	if a.Digest.SHA256 != b.Digest.SHA256 {
		t.Fatalf("two wall-clock runs of seed %d: digests %s %v and %s %v", cfg.Stream.Seed, a.Digest.SHA256, a.Digest.Rows, b.Digest.SHA256, b.Digest.Rows)
	}
}

// TestTwoReplicasSplitTheKeysAndMatch runs candidates 1, 3, the owner map,
// the wake candidate (losing a third of its wakes), the due marks and the
// watermark as two replicas
// holding disjoint owner keys, on the wall clock: each replica holds some
// keys and evaluates on its own, the wakes reach both, and every
// candidate's digest still matches candidate 1's.
func TestTwoReplicasSplitTheKeysAndMatch(t *testing.T) {
	// Serial: a wall-clock run, paced to the second.
	if testing.Short() {
		t.Skip("starts a Postgres container and runs on the wall clock")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	cfg := DefaultConfig()
	cfg.Systems, cfg.SimSeconds, cfg.DrainLimit, cfg.Replicas = 20, 20, 30, 2
	cfg.SweepEvery, cfg.sustainCap = 1, time.Second
	cfg.Stream.Cadence, cfg.Stream.ChangeEvery = 3, 3
	cfg.DropWakes = 30
	cfg.Candidates = []string{storage.EvaluatorNames()[0], "set-batch", "owner-map", "wake-carried", "due-marks", "watermark"}
	cfg.Now, cfg.Log = time.Now(), testLog{t}
	rep, err := Run(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range rep.Candidates {
		if c.Replicas != 2 || len(c.PerReplica) != 2 {
			t.Fatalf("%s: %d replicas, %d replica figures; want 2 and 2", c.Name, c.Replicas, len(c.PerReplica))
		}
		for _, r := range c.PerReplica {
			var evals int64
			for _, k := range r.Costs {
				if k.Role == RoleEvaluation {
					evals += k.Evaluations
				}
			}
			if r.HeldKeys == 0 || evals == 0 {
				t.Errorf("%s replica %d: %d keys held, %d evaluations; want some of each", c.Name, r.Replica, r.HeldKeys, evals)
			}
		}
	}
	for _, c := range rep.Candidates[1:] {
		if got := c.DigestCheck; got.Result != DigestMatch {
			t.Errorf("%s on two replicas: digest check %+v, digest %s %v; candidate 1's %s %v", c.Name, got, c.Digest.SHA256, c.Digest.Rows,
				rep.Candidates[0].Digest.SHA256, rep.Candidates[0].Digest.Rows)
		}
	}
	if w := rep.Candidates[3].Own; w == nil || w.Wakes == nil || w.Wakes.Carried == 0 || w.Wakes.Dropped == 0 {
		t.Fatalf("wake-carried on two replicas: own figures %+v, want wakes carried and dropped", w)
	}
}

// TestASlowRunOnTheSimulatedClockLosesNothing runs candidate 1 on the
// simulated clock as fast as the database allows and again with a sweep
// that takes far longer than a simulated second on the wall, so the slow
// run falls well behind the wall: every second still waits for its work,
// every outcome still comes, and the slow run leaves the fast run's digest.
func TestASlowRunOnTheSimulatedClockLosesNothing(t *testing.T) {
	// Serial: two containers, one run held back on purpose.
	if testing.Short() {
		t.Skip("starts two Postgres containers")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	cfg := DefaultConfig()
	cfg.Clock = ClockSim
	// The drain's limit is the hold's floor (Run raises it to twice the
	// fault hold).
	cfg.Systems, cfg.SimSeconds, cfg.DrainLimit = 20, 30, 1
	cfg.SweepEvery, cfg.sustainCap = 1, 3*time.Second
	cfg.Stream.Cadence, cfg.Stream.ChangeEvery = 3, 3
	cfg.Candidates = storage.EvaluatorNames()[:1]
	cfg.Now, cfg.Log = time.Now(), testLog{t}
	fast, err := Run(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	cfg.slowSweep = 2500 * time.Millisecond
	slow, err := Run(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	f, s := fast.Candidates[0], slow.Candidates[0]
	t.Logf("fast: %.1f s wall, %.0f simulated; slow: %.1f s wall, %.0f simulated", f.WallSeconds+f.DrainSeconds, f.SimulatedSeconds,
		s.WallSeconds+s.DrainSeconds, s.SimulatedSeconds)
	if s.WallSeconds < 2*float64(cfg.SimSeconds) {
		t.Fatalf("the slow run's %d simulated seconds took %.1f s on the wall; want it well behind the wall", cfg.SimSeconds, s.WallSeconds)
	}
	// A second a step: the slow run's clock spans its stream and at most
	// its drain, never the wall time its steps took.
	if most := float64(cfg.SimSeconds + slow.Settings.DrainLimitS); s.SimulatedSeconds < float64(cfg.SimSeconds) || s.SimulatedSeconds > most {
		t.Fatalf("the slow run's clock spanned %.2f simulated seconds over %.1f s on the wall; want %d to %.0f, a second a step",
			s.SimulatedSeconds, s.WallSeconds+s.DrainSeconds, cfg.SimSeconds, most)
	}
	for _, c := range []Candidate{f, s} {
		for _, o := range c.Outcome {
			if o.Unresolved != 0 {
				t.Errorf("%.1f s run: %d %s outcomes never came", c.WallSeconds, o.Unresolved, o.Kind)
			}
		}
	}
	if s.Digest.SHA256 != f.Digest.SHA256 {
		t.Fatalf("the slow run's digest %s %v, the fast run's %s %v", s.Digest.SHA256, s.Digest.Rows, f.Digest.SHA256, f.Digest.Rows)
	}
}

// testLog sends the run's progress to the test log.
type testLog struct{ t *testing.T }

func (l testLog) Write(p []byte) (int, error) {
	l.t.Log(strings.TrimRight(string(p), "\n"))
	return len(p), nil
}

// TestEveryCandidateMatchesTheBaseline runs every candidate over one tiny
// fleet and one seed and holds each to candidate 1's digest: a candidate
// that drops or changes an outcome fails here, whatever it costs. The
// simulated clock keeps it short; the hold derived from the capped sustains
// makes the outcomes the stream sets independent of when each candidate
// evaluates.
func TestEveryCandidateMatchesTheBaseline(t *testing.T) {
	// Serial: one container running every candidate in turn.
	if testing.Short() {
		t.Skip("starts a Postgres container")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	cfg := DefaultConfig()
	cfg.Clock = ClockSim
	cfg.Systems, cfg.SimSeconds, cfg.DrainLimit = 20, 60, 60
	cfg.SweepEvery, cfg.sustainCap = 1, time.Second
	cfg.Stream.Cadence, cfg.Stream.ChangeEvery = 3, 3
	cfg.Workers, cfg.EvalBatch = 4, 7
	// A third of the wakes lost: the wake candidate's fallback to its
	// durable marks must leave the same outcomes.
	cfg.DropWakes = 30
	cfg.Now, cfg.Log = time.Now(), testLog{t}
	rep, err := Run(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Candidates) != len(storage.EvaluatorNames()) {
		t.Fatalf("%d candidates ran, want every one (%v)", len(rep.Candidates), storage.EvaluatorNames())
	}
	first := rep.Candidates[0]
	dueRows := map[string]int64{}
	for _, c := range rep.Candidates {
		if c.Own != nil && c.Own.Wakes != nil {
			dueRows[c.Name] = c.Own.Wakes.DueMarkRows
		}
	}
	// A landing marks a series only when its value changed (#3358): over a
	// stream of unchanged readings the pipeline writes fewer due marks than the
	// candidate that marks every sample.
	if p, w := dueRows["production"], dueRows["wake-carried"]; p == 0 || p >= w {
		t.Errorf("production wrote %d due mark rows, wake-carried %d: want some, and fewer than a mark for every sample", p, w)
	}
	for _, c := range rep.Candidates {
		for _, o := range c.Outcome {
			if o.Unresolved != 0 {
				t.Errorf("%s: %d %s outcomes never came", c.Name, o.Unresolved, o.Kind)
			}
		}
		var eventSkips int64
		for _, k := range c.Costs {
			if k.Kind == storage.EvalSystemEvent && k.Role == RoleEvaluation {
				t.Logf("%s: system event %s: %d evaluations, %d statements (%.1f each)", c.Name, k.Phase, k.Evaluations, k.Statements, k.StmtsPerEval)
			}
			if k.Kind == storage.EvalComponentEvent {
				eventSkips += k.Skips
			}
		}
		// The landing marks a series only when its value changed (#3358), for
		// every candidate that lands through the gateway's batch landing, so
		// the evaluators' own skips of an unchanged owner have little left to
		// pass over: the saving is shown by the marks the production candidate
		// did not write, below, and the digests that still match.
		if c.Name == "production" {
			// Component event rules are judged on the tick, none in the landing.
			var atIngest, onTick int64
			for _, k := range c.Costs {
				if k.Kind != storage.EvalComponentEvent || k.Role != RoleEvaluation {
					continue
				}
				switch k.Phase {
				case PhaseIngest.String():
					atIngest += k.Evaluations
				case PhaseCalc.String():
					onTick += k.Evaluations
				}
			}
			if atIngest != 0 || onTick == 0 {
				t.Errorf("production judged %d component event evaluations at ingest and %d on the tick, want none at ingest", atIngest, onTick)
			}
			// System event rules are evaluated on the tick, none by the sweep.
			var sysOnSweep, sysOnTick int64
			for _, k := range c.Costs {
				if k.Kind != storage.EvalSystemEvent || k.Role != RoleEvaluation {
					continue
				}
				switch k.Phase {
				case PhaseSweep.String():
					sysOnSweep += k.Evaluations
				case PhaseCalc.String():
					sysOnTick += k.Evaluations
				}
			}
			if sysOnSweep != 0 || sysOnTick == 0 {
				t.Errorf("production evaluated %d system event rules in the sweep and %d on the tick, want all on the tick", sysOnSweep, sysOnTick)
			}
			if w := c.Own.Wakes; w == nil || w.Carried == 0 || w.DueMarkRows == 0 {
				t.Errorf("production: wakes %+v, want wakes carried and due marks written by its landings", w)
			}
		}
		if c.Name == "wake-carried" && eventSkips == 0 {
			t.Errorf("wake-carried's owner skip passed over no component event sample")
		}
		switch c.Name {
		case "owner-map", "wake-carried", "production":
			if c.Own == nil || c.Own.OwnerMap == nil || c.Own.OwnerMap.Entries == 0 || c.Own.OwnerMap.BytesPerEntry <= 0 {
				t.Errorf("%s: own figures %+v %+v, want an owner map with entries and their heap", c.Name, c.Own, c.Own.OwnerMap)
			}
		}
		switch c.Name {
		case "due-marks":
			if w := c.Own.Wakes; w == nil || w.Carried != 0 || w.Fallbacks == 0 || w.DueMarkRows == 0 || c.Own.DurableWritesPerLanding <= 0 || c.Own.Recovery == "" {
				t.Errorf("due-marks: own figures %+v, wakes %+v; want every judgment read through its written marks, and its recovery named", c.Own, w)
			}
		case "watermark":
			if w := c.Own.Watermark; w == nil || w.Scans == 0 || w.SeriesAdmitted == 0 || c.Own.DurableWritesPerLanding != 0 || c.Own.Wakes != nil || c.Own.Recovery == "" {
				t.Errorf("watermark: own figures %+v, watermark %+v; want scans that judged series, no durable write a landing, and its recovery named", c.Own, w)
			}
		}
		if c.Name == "wake-carried" {
			w := c.Own.Wakes
			if w == nil || w.Carried == 0 || w.Dropped == 0 || w.Fallbacks == 0 || w.DueMarkRows == 0 || c.Own.DurableWritesPerLanding <= 0 {
				t.Errorf("wake-carried: wakes %+v, %.2f durable writes a landing; want wakes carried, dropped and fallen back on, and marks written", w, c.Own.DurableWritesPerLanding)
			}
		}
		if c.Name != first.Name && c.DigestCheck.Result != DigestMatch {
			t.Errorf("%s: digest check %+v, digest %s %v, candidate 1's %s %v", c.Name, c.DigestCheck, c.Digest.SHA256, c.Digest.Rows, first.Digest.SHA256, first.Digest.Rows)
		}
	}
}

// The production candidate is the server's pipeline, built by the
// constructor the server's calc tick uses: it is registered after the
// experiments, starts (builds its owner map) before a run, and reports it.
func TestProductionCandidateIsThePipeline(t *testing.T) {
	t.Parallel()
	names := storage.EvaluatorNames()
	if names[len(names)-1] != "production" {
		t.Fatalf("candidates %v, want production registered last", names)
	}
	e, err := (&storage.PG{}).Evaluator("production")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := e.(storage.Starter); !ok {
		t.Error("the production candidate has no Start: its owner map would build on the first tick, inside the run")
	}
	if _, ok := e.(storage.StatsReporter); !ok {
		t.Error("the production candidate reports no owner map figures")
	}
}

// TestProbeAndPlatformRulesFireAndClear runs candidate 1 over a tiny fleet
// with the sustains capped: the reachability rule (bound on a transport, its
// key an outpost-probe key landed under an endpoint through an outpost's
// group) and the platform rules (landed under the process's writer) are
// driven, and each fires and clears on the database. No batch is refused,
// and what is left undriven is named with a reason.
func TestProbeAndPlatformRulesFireAndClear(t *testing.T) {
	// Serial: a container and a timed loop.
	if testing.Short() {
		t.Skip("starts a Postgres container")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	db, err := startContainer(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer db.stop()
	cfg := DefaultConfig()
	cfg.Clock = ClockSim
	cfg.Systems, cfg.SimSeconds, cfg.DrainLimit, cfg.PrimaryDSN = 20, 90, 30, db.dsn
	cfg.SweepEvery, cfg.sustainCap = 1, 2*time.Second
	cfg.Stream.Cadence, cfg.Stream.ChangeEvery = 3, 3
	cfg.Candidates = storage.EvaluatorNames()[:1]
	cfg.Now, cfg.Log = time.Now(), testLog{t}
	rep, err := Run(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if c := rep.Candidates[0]; c.Refused != 0 {
		t.Fatalf("%d samples refused; want every key landed by its writer class", c.Refused)
	}
	driven := map[string]bool{}
	for _, n := range rep.Fleet.Driven[storage.EvalComponentEvent] {
		driven[n] = true
	}
	// The undriven are the rules no constant script fires, named with why.
	for _, u := range rep.Fleet.Undriven {
		if u.Why == "" {
			t.Errorf("%s is undriven with no reason", u.What)
		}
	}
	conn, err := pgx.Connect(ctx, strings.Replace(db.dsn, "/evalbench?", "/evalbench_run?", 1))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	for _, rule := range []string{"reachability-lost", "outpost-silent", "worklist-stale", "disk-nearly-full"} {
		if !driven[rule] {
			t.Errorf("%s is not driven; driven %v, undriven %+v", rule, rep.Fleet.Driven[storage.EvalComponentEvent], rep.Fleet.Undriven)
			continue
		}
		var fired, cleared int
		if err := conn.QueryRow(ctx, `select count(*) filter (where t.name = 'rule-fired'), count(*) filter (where t.name = 'rule-cleared')
			from event e join event_type t on t.id = e.event_type_id where e.source_rule = $1`, rule).Scan(&fired, &cleared); err != nil {
			t.Fatal(err)
		}
		if fired == 0 || cleared == 0 {
			t.Errorf("%s: %d fire and %d clear events; want it fired and cleared", rule, fired, cleared)
		}
	}
}
