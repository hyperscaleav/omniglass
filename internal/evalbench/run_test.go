package evalbench

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// TestRunIsDeterministicEndToEnd runs the reference over a tiny corporate fleet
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
		t.Fatalf("candidates = %d, want the reference alone", len(rep.Candidates))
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
	checkNewFigures(t, rep, c)
	checkActionFigures(t, c, false)
	checkFootprint(t, c, cfg.Systems)

	second, err := Run(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if got := second.Candidates[0].Digest; got.SHA256 != c.Digest.SHA256 {
		t.Fatalf("two runs of seed %d: digests %s %v and %s %v", cfg.Stream.Seed, c.Digest.SHA256, c.Digest.Rows, got.SHA256, got.Rows)
	}
}

// TestWallClockRunsMatch runs the reference twice on the wall clock, at the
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
		checkActionFigures(t, c, true)
	}
	if a.Digest.SHA256 != b.Digest.SHA256 {
		t.Fatalf("two wall-clock runs of seed %d: digests %s %v and %s %v", cfg.Stream.Seed, a.Digest.SHA256, a.Digest.Rows, b.Digest.SHA256, b.Digest.Rows)
	}
}

// TestTwoReplicasSplitTheKeysAndMatch runs candidates 1, 3, the eval-key map,
// the wake candidate (losing a third of its wakes), the due marks and the
// watermark as two replicas
// holding disjoint evaluation keys, on the wall clock: each replica holds some
// keys and evaluates on its own, the wakes reach both, and every
// candidate's digest still matches the reference's.
//
// A run that falls behind its schedule past the hold's margin voids the
// comparison (digestCheck): it proves neither a match nor a mismatch. A busy
// runner does that now and then (#3448), so a void run is run again, up to
// replicaAttempts times; a mismatch fails at once, and only a run whose
// comparison held is checked.
func TestTwoReplicasSplitTheKeysAndMatch(t *testing.T) {
	// Serial: a wall-clock run, paced to the second.
	if testing.Short() {
		t.Skip("starts a Postgres container and runs on the wall clock")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	var rep Report
	for attempt := 1; ; attempt++ {
		cfg := DefaultConfig()
		cfg.Systems, cfg.SimSeconds, cfg.DrainLimit, cfg.Replicas = 20, 20, 30, 2
		cfg.SweepEvery, cfg.sustainCap = 1, time.Second
		cfg.Stream.Cadence, cfg.Stream.ChangeEvery = 3, 3
		cfg.DropWakes = 30
		cfg.Now, cfg.Log = time.Now(), testLog{t}
		var err error
		if rep, err = Run(ctx, cfg); err != nil {
			t.Fatal(err)
		}
		void := voidedBy(rep)
		if void == "" {
			break
		}
		if attempt == replicaAttempts {
			t.Fatalf("the runner fell behind on all %d runs, so no digest comparison held (the last: %s); this is the machine's lag, not a mismatch", replicaAttempts, void)
		}
		t.Logf("run %d: %s; the comparison proves nothing, so running again", attempt, void)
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
			t.Errorf("%s on two replicas: digest check %+v, digest %s %v; per-mark-serial's %s %v", c.Name, got, c.Digest.SHA256, c.Digest.Rows,
				rep.Candidates[0].Digest.SHA256, rep.Candidates[0].Digest.Rows)
		}
	}
	if w := rep.Candidates[1].Own; w == nil || w.Wakes == nil || w.Wakes.Carried == 0 || w.Wakes.Fallbacks == 0 {
		t.Fatalf("production on two replicas: own figures %+v, want wakes carried and the lost ones recovered from their due marks", w)
	}
}

// replicaAttempts is how many runs TestTwoReplicasSplitTheKeysAndMatch makes
// before a runner that keeps falling behind fails it.
const replicaAttempts = 3

// voidedBy is the reason the first void digest comparison in rep gives, or
// "" when every comparison held (matched or not) or any one mismatched: a
// mismatch is checked, and fails, on the run that made it, even beside a
// void one, so a retry never hides it behind a later run's lag.
func voidedBy(rep Report) string {
	void := ""
	for _, c := range rep.Candidates[1:] {
		switch c.DigestCheck.Result {
		case DigestMismatch:
			return ""
		case DigestVoid:
			if void == "" {
				void = c.Name + ": " + c.DigestCheck.Reason
			}
		}
	}
	return void
}

// TestASlowRunOnTheSimulatedClockLosesNothing runs the reference on the
// simulated clock as fast as the database allows and again paced at five
// simulated seconds a wall second with a sweep that takes far longer than
// its fifth of a second, so the slow run falls well behind its pace: every
// second still waits for its work, every outcome still comes, and the slow
// run leaves the fast run's digest. A clock read off the wall would skip
// seconds here as it would at one second a second; the pace keeps it short.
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
	cfg.Speed, cfg.slowSweep = 5, 500*time.Millisecond
	slow, err := Run(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	f, s := fast.Candidates[0], slow.Candidates[0]
	t.Logf("fast: %.1f s wall, %.0f simulated; slow: %.1f s wall, %.0f simulated", f.WallSeconds+f.DrainSeconds, f.SimulatedSeconds,
		s.WallSeconds+s.DrainSeconds, s.SimulatedSeconds)
	if paced := float64(cfg.SimSeconds) / cfg.Speed; s.WallSeconds < 2*paced {
		t.Fatalf("the slow run's %d simulated seconds took %.1f s on the wall; want it well behind its pace's %.0f s", cfg.SimSeconds, s.WallSeconds, paced)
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

// TestEveryCandidateMatchesTheBaseline runs the production candidate over one
// tiny fleet and one seed and holds it to per-mark-serial's digest: an
// outcome it drops or changes fails here, whatever it costs. The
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
	cfg.EvalBatch = 7
	// A third of the wakes lost: the fallback to the due marks must leave the
	// same outcomes.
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
	for _, c := range rep.Candidates {
		for _, o := range c.Outcome {
			if o.Unresolved != 0 {
				t.Errorf("%s: %d %s outcomes never came", c.Name, o.Unresolved, o.Kind)
			}
		}
		for _, k := range c.Costs {
			if k.Kind == storage.EvalSystemEvent && k.Role == RoleEvaluation {
				t.Logf("%s: system event %s: %d evaluations, %d statements (%.1f each)", c.Name, k.Phase, k.Evaluations, k.Statements, k.StmtsPerEval)
			}
		}
		// The landing marks a series only when its value changed (#3358), for
		// every candidate that lands through the gateway's batch landing, so
		// the evaluators' own skips of an unchanged owner have little left to
		// pass over: the saving is shown by the marks the production candidate
		// did not write, below, and the digests that still match.
		if c.Name == "production" {
			// Component event rules are evaluated on the tick, none in the landing.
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
				t.Errorf("production evaluated %d component event evaluations at ingest and %d on the tick, want none at ingest", atIngest, onTick)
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
		if c.Name == "production" {
			if c.Own == nil || c.Own.EvalKeyMap == nil || c.Own.EvalKeyMap.Entries == 0 || c.Own.EvalKeyMap.BytesPerEntry <= 0 {
				t.Errorf("production: own figures %+v, want an eval-key map with entries and their heap", c.Own)
			}
			if w := c.Own.Wakes; w == nil || w.Carried == 0 || w.Fallbacks == 0 || w.DueMarkRows == 0 || c.Own.DurableWritesPerLanding <= 0 || c.Own.Recovery == "" {
				t.Errorf("production: own figures %+v, wakes %+v; want wakes carried, the lost ones recovered from their marks, marks written, and its recovery named", c.Own, w)
			}
		}
		if c.Name != first.Name && c.DigestCheck.Result != DigestMatch {
			t.Errorf("%s: digest check %+v, digest %s %v, per-mark-serial's %s %v", c.Name, c.DigestCheck, c.Digest.SHA256, c.Digest.Rows, first.Digest.SHA256, first.Digest.Rows)
		}
	}
}

// The production candidate is the server's pipeline, built by the
// constructor the server's calc tick uses: it starts (builds its eval-key map) before a run, and reports it.
func TestProductionCandidateIsThePipeline(t *testing.T) {
	t.Parallel()
	names := storage.EvaluatorNames()
	if len(names) != 2 || names[0] != "per-mark-serial" || names[1] != "production" {
		t.Fatalf("candidates %v, want exactly per-mark-serial and production (ADR-3359)", names)
	}
	e, err := (&storage.PG{}).Evaluator("production")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := e.(storage.Starter); !ok {
		t.Error("the production candidate has no Start: its eval-key map would build on the first tick, inside the run")
	}
	if _, ok := e.(storage.StatsReporter); !ok {
		t.Error("the production candidate reports no eval-key map figures")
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
	checkDigestRows(t, ctx, conn)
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

// checkDigestRows holds the digest's sections, read on the run's database
// conn, to what they leave out (#3354): the windowed calc rules are costed,
// not asserted, so neither calc section of a component holds one; and a
// delivery sent or suppressed is one settled state, so no row says which.
func checkDigestRows(t *testing.T, ctx context.Context, conn *pgx.Conn) {
	t.Helper()
	var windowed, settled int
	if err := conn.QueryRow(ctx, `select count(*) from component_calc_rule_state st join component_calc_rule r on r.id = st.rule_id
		where r.name like $1`, windowCalcPrefix+"%").Scan(&windowed); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRow(ctx, `select count(*) from notification where status in ('sent', 'suppressed')`).Scan(&settled); err != nil {
		t.Fatal(err)
	}
	if windowed == 0 || settled == 0 {
		t.Fatalf("%d windowed calc states and %d sent or suppressed rows; want some of each to leave out", windowed, settled)
	}
	for _, sec := range digestSections {
		lines, err := readSection(ctx, conn, sec.sql)
		if err != nil {
			t.Fatalf("%s: %v", sec.name, err)
		}
		for _, line := range lines {
			f := strings.Split(line, "\t")
			switch sec.name {
			case "component_calc", "component_calc_output":
				if strings.HasPrefix(f[0], windowCalcPrefix) {
					t.Errorf("%s holds the windowed rule %q, which is costed, not asserted", sec.name, line)
				}
			case "deliveries":
				if f[4] == "sent" || f[4] == "suppressed" {
					t.Errorf("deliveries holds %q, want sent and suppressed hashed as settled", line)
				}
			}
		}
	}
}

// checkNewFigures holds a run's report to every figure #3353 added: the run's CPU
// and I/O and their share on each cost row, the cost by window class, and the
// entity RAM.
func checkNewFigures(t *testing.T, rep Report, c Candidate) {
	t.Helper()
	r := c.Resources
	if r == nil || r.Seconds <= 0 || r.EvaluatorCPUMs <= 0 || r.EvaluatorMillicores() <= 0 {
		t.Fatalf("resources = %+v, want the evaluator's CPU over the run", r)
	}
	if c.Pool == nil || c.Pool.Acquires <= 0 || c.Pool.MaxConns <= 0 {
		t.Errorf("pool = %+v, want the window's acquires", c.Pool)
	}
	// The server ran in a container: its CPU is read through the postmaster's
	// pid as this host sees it (Docker inspect), and left out where the host
	// cannot see that pid (a remote Docker host). Read, it is real CPU.
	if r.PostgresCPUMs != nil && *r.PostgresCPUMs <= 0 {
		t.Errorf("a containerised server's CPU read as %v ms, want more than 0", *r.PostgresCPUMs)
	}
	if r.IOReadBytes == nil || r.IOWriteBytes == nil || *r.IOReadBytes < 0 || *r.IOWriteBytes < 0 {
		t.Errorf("I/O = %v read, %v written; want pg_stat_io's, which Postgres 18 has", r.IOReadBytes, r.IOWriteBytes)
	}
	var cpu, io float64
	var perEval bool
	for _, k := range c.Costs {
		cpu += k.CPUMs
		if k.IOBytes != nil {
			io += *k.IOBytes
		} else {
			t.Errorf("a cost row with no I/O: %+v", k)
		}
		if k.Role == RoleEvaluation && k.Evaluations > 0 && k.CPUMsPerEval > 0 && k.IOPerEval != nil {
			perEval = true
		}
	}
	if !perEval || cpu < r.EvaluatorCPUMs*0.99 || cpu > r.EvaluatorCPUMs*1.01 {
		t.Errorf("rows carry %.2f CPU ms of the run's %.2f (per evaluation shown: %v)", cpu, r.EvaluatorCPUMs, perEval)
	}
	if want := *r.IOReadBytes + *r.IOWriteBytes; io < want*0.99-1 || io > want*1.01+1 {
		t.Errorf("rows carry %.0f I/O bytes of the run's %.0f", io, want)
	}
	if len(c.WindowCosts) == 0 {
		t.Fatalf("no cost by window class in %+v", c.Costs)
	}
	classes := map[string]bool{}
	var evals int64
	for _, w := range c.WindowCosts {
		classes[w.WindowClass] = true
		evals += w.Evaluations
		if w.Evaluations == 0 || w.CPUPerEval < 0 || w.IOPerEval == nil {
			t.Errorf("window cost row %+v", w)
		}
	}
	if !classes[WindowNone] || (!classes[WindowShort] && !classes[WindowLong]) {
		t.Errorf("classes %v, want evaluations of rules with no window and of rules with one", classes)
	}
	var costed int64
	for _, k := range c.Costs {
		if k.Role == RoleEvaluation {
			costed += k.Evaluations
		}
	}
	if evals != costed {
		t.Errorf("window classes hold %d evaluations, the cost rows %d", evals, costed)
	}
	if len(rep.EntityRAM) != 4 {
		t.Fatalf("entity RAM = %+v, want the four structures", rep.EntityRAM)
	}
	for _, e := range rep.EntityRAM {
		if e.Entries < 100_000 || e.BytesPerEntry < 16 || e.BytesPerEntry > 2000 {
			t.Errorf("entity %s: %.0f B over %d entries", e.Entity, e.BytesPerEntry, e.Entries)
		}
	}
}

// TestCapacityStepsGrowTheFleet runs the production candidate at two fleet
// sizes on the wall clock: the second size's fleet is the first's copied and
// grown by the difference, not reseeded; each step reports its lag p99s, its
// database time by phase and its CPU, and the result its largest size held.
//
// The bench normally stops at the first step that does not hold. This test
// is about how the fleet grows, not how fast the machine is, so it takes both
// steps whatever their lag (Config.pastLag, #3488): a busy runner misses a
// tick at 20 systems on every run, and a retry did not help (#3460). The stop
// rule itself is TestCapacityStopsAtTheFirstStepThatLags.
func TestCapacityStepsGrowTheFleet(t *testing.T) {
	// Serial: a container and two wall-clock runs.
	if testing.Short() {
		t.Skip("starts a Postgres container and runs on the wall clock")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	// The scenario resolves 15 systems at most, so both fleets (20, then 20
	// more) grow past it in two chunks each, the second under its own prefix.
	defer func(old int) { scenarioMax = old }(scenarioMax)
	scenarioMax = 15
	db, err := startContainer(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer db.stop()
	cfg := DefaultConfig()
	cfg.Systems, cfg.SimSeconds, cfg.DrainLimit, cfg.PrimaryDSN = 20, 15, 20, db.dsn
	cfg.CapacitySteps = []int{20, 40}
	cfg.SweepEvery, cfg.sustainCap, cfg.pastLag = 1, time.Second, true
	cfg.Stream.Cadence, cfg.Stream.ChangeEvery = 3, 3
	cfg.Candidates = []string{storage.EvaluatorNames()[1]}
	cfg.Now, cfg.Log = time.Now(), testLog{t}
	rep, err := Run(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Measurement || len(rep.Capacity) != 1 || len(rep.Candidates) != 0 {
		t.Fatalf("report: measurement %v, %d capacity results, %d candidates; want one result and no candidate runs", rep.Measurement, len(rep.Capacity), len(rep.Candidates))
	}
	res := rep.Capacity[0]
	if res.Candidate != "production" || res.Replicas != 1 || len(res.Steps) != 2 {
		t.Fatalf("result %+v, want production on one replica with two steps", res)
	}
	var comps [2]int
	for i, size := range cfg.CapacitySteps {
		st := res.Steps[i]
		if st.Systems != size || st.Units == 0 || st.Series == 0 || st.CalcTickLag.N == 0 || st.SweepLag.N == 0 || st.IngestStartLag.N == 0 ||
			st.DBMsPerS["calc_tick"] <= 0 || st.EvaluatorMillicores <= 0 || st.EvalsPerS <= 0 || st.Verdict == "" || len(st.Queues) != 2 {
			t.Errorf("step %d: %+v, want every figure", i, st)
		}
		// The verdict is the rule over the step's own backlogs and lateness
		// (#3454), each read on every step.
		held, _ := stepVerdict(factsOf(st))
		if held != st.Held || len(st.Backlogs) != len(backlogQueues) || len(st.Lateness) != 4 || st.TickBusyShare <= 0 || st.SweepBusyShare <= 0 {
			t.Errorf("step %d held %v, its own figures say %v; backlogs %+v, lateness %+v, busy %.3f/%.3f", i, st.Held, held, st.Backlogs, st.Lateness, st.TickBusyShare, st.SweepBusyShare)
		}
		// Each phase of the tick and the sweep report what they did: the
		// owners they visited, their statements and database time, their
		// commits and the time those took (pipeline.go).
		phases := map[string]PipelinePhase{}
		for _, p := range st.PipelinePhases {
			phases[p.Phase] = p
		}
		for _, name := range pipePhases {
			p, ok := phases[name]
			if !ok || p.Passes == 0 || p.WallMs <= 0 || p.Statements <= 0 || p.DBMs <= 0 {
				t.Errorf("step %d phase %s = %+v, want passes, wall time, statements and database time", i, name, p)
			}
		}
		var visits, commits int64
		var commitMs float64
		for _, p := range st.PipelinePhases {
			for _, n := range p.Visited {
				visits += n
			}
			commits += p.Commits
			commitMs += p.CommitMs
		}
		if visits <= 0 || commits <= 0 || commitMs <= 0 || commitMs > st.PipelinePhases[0].DBMs+st.PipelinePhases[1].DBMs+st.PipelinePhases[2].DBMs+st.PipelinePhases[3].DBMs {
			t.Errorf("step %d: %d visits, %d commits in %.1f ms; want each counted, the commit time inside the database time", i, visits, commits, commitMs)
		}
		conn, err := pgx.Connect(ctx, strings.Replace(db.dsn, "/evalbench?", "/"+fleetDBFor(size, fleetOf{})+"?", 1))
		if err != nil {
			t.Fatal(err)
		}
		var systems, dup int
		if err := conn.QueryRow(ctx, `select (select count(*) from system s left join system_type st on st.id = s.system_type_id
			where not (st.namespace is not distinct from 'builtin' and st.name is not distinct from 'platform')), (select count(*) from (select name from component group by name having count(*) > 1) d),
			(select count(*) from component)`).Scan(&systems, &dup, &comps[i]); err != nil {
			t.Fatal(err)
		}
		_ = conn.Close(ctx)
		if systems != size || dup != 0 {
			t.Errorf("the %d-system fleet holds %d systems and %d duplicate component names", size, systems, dup)
		}
	}
	if comps[1] <= comps[0] {
		t.Errorf("components %d then %d: the second fleet did not grow", comps[0], comps[1])
	}
	if res.Steps[0].Held && res.Steps[1].Held && (res.LargestHeld != 40 || res.Next != nil) {
		t.Errorf("both steps held but the result says largest %d, bottleneck %+v", res.LargestHeld, res.Next)
	}
}

// TestCapacityGoesOnPastALateStep holds a sweep back on purpose (the
// reference, whose sweep takes two and a half seconds against a one second
// tick): the outcomes it matures come late, so the first step is marked late
// and is the run's first late step; the run goes on to the
// next size unless that step's backlog grew, since lateness is recorded on
// the curve, never a stop (#3454).
func TestCapacityGoesOnPastALateStep(t *testing.T) {
	// Serial: a container and a wall-clock run.
	if testing.Short() {
		t.Skip("starts a Postgres container and runs on the wall clock")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	cfg := DefaultConfig()
	cfg.Systems, cfg.SimSeconds, cfg.DrainLimit = 20, 12, 10
	cfg.CapacitySteps = []int{20, 40}
	cfg.SweepEvery, cfg.sustainCap, cfg.slowSweep = 1, time.Second, 2500*time.Millisecond
	cfg.Stream.Cadence, cfg.Stream.ChangeEvery = 3, 3
	cfg.Candidates = storage.EvaluatorNames()[:1]
	cfg.Now, cfg.Log = time.Now(), testLog{t}
	rep, err := Run(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	res := rep.Capacity[0]
	first := res.Steps[0]
	if !first.Late || res.FallsLateAt != 20 {
		t.Fatalf("result %+v, want the first step late and the run's first late step", res)
	}
	if want := map[bool]int{true: 2, false: 1}[first.KeptUp]; len(res.Steps) != want {
		t.Fatalf("%d steps after a first step that kept up %v, want %d: only a step that did not keep up stops the run", len(res.Steps), first.KeptUp, want)
	}
	kinds := []string{QueueEvaluation}
	for _, k := range storage.EvalKinds() {
		kinds = append(kinds, string(k))
	}
	// A step that did not hold names a late kind or a grown backlog.
	if b := res.Next; b != nil && (!slices.Contains(kinds, b.Phase) || b.LagRatio <= 1) {
		t.Fatalf("bottleneck %+v, want outcomes late past their limit or the pipeline's backlog grown", res.Next)
	}
}

// TestCapacityStepThatFailsKeepsTheStepsBefore grows the fleet by one system
// after a first step that held: the scenario cannot resolve one system, so the
// second step fails, and the report still carries the first step, the failed
// one with its error, and the omission, alongside the error.
func TestCapacityStepThatFailsKeepsTheStepsBefore(t *testing.T) {
	// Serial: a container and a wall-clock run.
	if testing.Short() {
		t.Skip("starts a Postgres container and runs on the wall clock")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	cfg := DefaultConfig()
	cfg.Systems, cfg.SimSeconds, cfg.DrainLimit = 20, 12, 20
	cfg.CapacitySteps = []int{20, 21}
	// The server's 5 s sweep, not a 1 s one: the first step must hold, and a
	// sweep that waits a second on a health lock would pass a 1 s tick.
	cfg.sustainCap = time.Second
	cfg.Stream.Cadence, cfg.Stream.ChangeEvery = 3, 3
	cfg.Candidates = []string{storage.EvaluatorNames()[1]}
	cfg.Now, cfg.Log = time.Now(), testLog{t}
	rep, err := Run(ctx, cfg)
	if err == nil || !strings.Contains(err.Error(), "out of range") {
		t.Fatalf("error %v, want the scenario's out of range", err)
	}
	if len(rep.Capacity) != 1 {
		t.Fatalf("%d capacity results, want the one that ran", len(rep.Capacity))
	}
	steps := rep.Capacity[0].Steps
	if len(steps) != 2 || steps[0].Systems != 20 || steps[0].Failed != "" || steps[0].CalcTickLag.N == 0 {
		t.Fatalf("steps %+v, want the finished 20-system step first", steps)
	}
	if f := steps[1]; f.Systems != 21 || f.Held || !strings.Contains(f.Failed, "out of range") {
		t.Fatalf("failed step %+v, want 21 systems, not held, with its error", f)
	}
	if len(rep.NotMeasured) == 0 || !strings.Contains(rep.NotMeasured[0].What, "21 systems") {
		t.Errorf("not_measured %+v, want the failed step first", rep.NotMeasured)
	}
}

// checkFootprint holds a run's footprint to what the capacity model reads
// (#3281): an idle footprint of the process and the database, and a figure a
// sample for each lane the stream grows (the metric lane and the trend; the
// stream lands no property).
func checkFootprint(t *testing.T, c Candidate, systems int) {
	t.Helper()
	f := c.Footprint
	if f == nil {
		t.Fatal("no footprint on the candidate")
	}
	if f.Idle.ProcessRSSBytes == nil || *f.Idle.ProcessRSSBytes <= 0 || f.Idle.DatabaseBytes <= 0 ||
		f.Idle.DatabaseSharedMemoryBytes == nil || *f.Idle.DatabaseSharedMemoryBytes <= 0 || f.Idle.Systems != systems {
		t.Fatalf("idle footprint %+v, want the process's memory, the database's size and shared memory, and the fleet", f.Idle)
	}
	by := map[string]LaneBytes{}
	for _, l := range f.Lanes {
		by[l.Lane] = l
	}
	for _, lane := range []string{LaneMetric, LaneTrend} {
		l, ok := by[lane]
		if !ok || l.BytesPerSample == nil || *l.BytesPerSample <= 0 || l.Samples != c.Samples {
			t.Errorf("lane %s = %+v, want a figure a sample over the run's %d samples", lane, l, c.Samples)
		}
	}
	if _, ok := by[LaneProperty]; !ok {
		t.Errorf("lanes %+v, want the property lane named", f.Lanes)
	}
}

// TestSaturationDrivesTheQueuesAndReadsTheirMaxima runs the saturation mode
// at one small fleet on the wall clock, at two paces: each level reads every
// queue (what it completed a second, how its backlog moved), the drive
// reports each queue's maximum with its unit, and the run records its
// host's timing loop for the model's per-core speed.
func TestSaturationDrivesTheQueuesAndReadsTheirMaxima(t *testing.T) {
	// Serial: a container and wall-clock runs.
	if testing.Short() {
		t.Skip("starts a Postgres container and runs on the wall clock")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	cfg := DefaultConfig()
	cfg.Systems, cfg.DrainLimit = 20, 0
	cfg.SaturatePaces, cfg.SaturateSeconds, cfg.saturateWarmup = []float64{1, 4}, 13, 3
	cfg.SweepEvery, cfg.sustainCap = 1, time.Second
	cfg.Stream.Cadence, cfg.Stream.ChangeEvery = 3, 3
	cfg.Candidates = []string{storage.EvaluatorNames()[1]}
	cfg.Now, cfg.Log = time.Now(), testLog{t}
	rep, err := Run(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Saturation) != 1 || len(rep.Capacity) != 0 || len(rep.Candidates) != 0 {
		t.Fatalf("report: %d saturation results, %d capacity, %d candidates; want one saturation result alone", len(rep.Saturation), len(rep.Capacity), len(rep.Candidates))
	}
	if rep.Host.SpeedLoopNanos <= 0 {
		t.Error("the run recorded no timing loop")
	}
	res := rep.Saturation[0]
	if res.Candidate != "production" || len(res.Fleets) != 1 || res.Fleets[0].Systems != 20 || res.Fleets[0].Failed != "" {
		t.Fatalf("result %+v, want production at 20 systems", res)
	}
	f := res.Fleets[0]
	if len(f.Levels) == 0 || f.Levels[0].Pace != 1 {
		t.Fatalf("levels %+v, want the first at pace 1", f.Levels)
	}
	for _, lv := range f.Levels {
		if len(lv.Queues) != len(saturationQueues) {
			t.Fatalf("level %+v, want every queue read", lv)
		}
		for _, q := range lv.Queues {
			if q.Queue == QueueIngest && q.CompletedPerS <= 0 {
				t.Errorf("pace %.1f: ingest completed nothing: %+v", lv.Pace, q)
			}
		}
	}
	if len(f.Levels) == 2 {
		if a, b := f.Levels[0].Queues[1].CompletedPerS, f.Levels[1].Queues[1].CompletedPerS; b <= a {
			t.Errorf("ingest landed %.1f a second at pace 1 and %.1f at pace 4: the drive did not drive harder", a, b)
		}
	}
	if len(f.Max) != len(saturationQueues) {
		t.Fatalf("max %+v, want one per queue", f.Max)
	}
	for _, m := range f.Max {
		if m.Unit == "" || (m.Queue == QueueIngest && m.PerS <= 0) {
			t.Errorf("max %+v, want a unit and, for ingest, a rate", m)
		}
	}
}

// TestCapacityTakesAnEmptyFleetAndSmallSteps runs the capacity mode over an
// idle baseline (0 systems: the server and its platform rules, no fleet) and a
// small fleet. Every figure must be a number a report can write (no NaN, no
// division by zero), and the empty step must run, keep up and name its
// figures.
func TestCapacityTakesAnEmptyFleetAndSmallSteps(t *testing.T) {
	// Serial: a container and wall-clock runs.
	if testing.Short() {
		t.Skip("starts a Postgres container and runs on the wall clock")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	cfg := DefaultConfig()
	cfg.Systems, cfg.SimSeconds, cfg.DrainLimit = 10, 8, 10
	cfg.CapacitySteps = []int{0, 10}
	cfg.SweepEvery, cfg.sustainCap, cfg.pastLag = 1, time.Second, true
	cfg.Stream.Cadence, cfg.Stream.ChangeEvery = 3, 3
	cfg.Stream.BurstUnits = 0
	cfg.Candidates = []string{storage.EvaluatorNames()[1]}
	cfg.Now, cfg.Log = time.Now(), testLog{t}
	rep, err := Run(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := json.Marshal(rep); err != nil {
		t.Fatalf("the report does not marshal: %v", err)
	}
	if len(rep.Build.EvaluatorHash) != 64 || rep.Build.Commit == "" {
		t.Errorf("the run's build record is %+v, want the commit and the evaluator's hash", rep.Build)
	}
	if len(rep.Capacity) != 1 || len(rep.Capacity[0].Steps) != 2 {
		t.Fatalf("capacity %+v, want one result with two steps", rep.Capacity)
	}
	empty, small := rep.Capacity[0].Steps[0], rep.Capacity[0].Steps[1]
	if empty.Systems != 0 || empty.Failed != "" || empty.Units >= small.Units || empty.CalcTickLag.N == 0 || empty.TickBusyShare < 0 || empty.TickBusyShare > 1 {
		t.Errorf("the empty step = %+v, want 0 systems and fewer units than the small fleet (the platform's own probes), its ticks measured, a busy share from 0 to 1", empty)
	}
	if _, err := os.Stat("/proc/loadavg"); err == nil && (empty.StealShare == nil || empty.Load1Start == nil || empty.Load1End == nil) {
		t.Errorf("the empty step has no host isolation: %+v", empty.HostIsolation)
	}
	if !empty.KeptUp || empty.Burst != nil {
		t.Errorf("the empty step kept up %v, burst %+v: want it to keep up with no burst", empty.KeptUp, empty.Burst)
	}
	if small.Systems != 10 || small.Failed != "" || small.Units == 0 || small.SamplesPerS <= 0 {
		t.Errorf("the 10-system step = %+v", small)
	}
}

// TestCapacityWarmupLeavesTheMeasuredWindowToTheSteadyState runs a step with
// a warm-up: the stream runs for the warm-up and the window, and every figure
// covers the window alone. The window's wall time is the window's, not the
// stream's; the busy share stays between 0 and 1; the burst lands halfway
// through the window.
func TestCapacityWarmupLeavesTheMeasuredWindowToTheSteadyState(t *testing.T) {
	// Serial: a container and a wall-clock run.
	if testing.Short() {
		t.Skip("starts a Postgres container and runs on the wall clock")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	cfg := DefaultConfig()
	cfg.Systems, cfg.SimSeconds, cfg.WarmupSeconds, cfg.DrainLimit = 10, 8, 6, 15
	cfg.CapacitySteps = []int{10}
	cfg.SweepEvery, cfg.sustainCap, cfg.pastLag = 1, time.Second, true
	cfg.Stream.Cadence, cfg.Stream.ChangeEvery = 3, 3
	cfg.Stream.BurstUnits = 3
	cfg.Candidates = []string{storage.EvaluatorNames()[1]}
	cfg.Now, cfg.Log = time.Now(), testLog{t}
	rep, err := Run(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := json.Marshal(rep); err != nil {
		t.Fatalf("the report does not marshal: %v", err)
	}
	if rep.Settings.WarmupSeconds != 6 || rep.Settings.SimSeconds != 8 {
		t.Errorf("settings warm-up %d, stream %d, want 6 and 8", rep.Settings.WarmupSeconds, rep.Settings.SimSeconds)
	}
	st := rep.Capacity[0].Steps[0]
	if st.WarmupSeconds != 6 || st.WallSeconds < 6.5 || st.WallSeconds > 11 {
		t.Errorf("warm-up %d s, wall %.2f s: want 6, and about the 8 s window (its last second starts at 7 s), not the 14 s stream", st.WarmupSeconds, st.WallSeconds)
	}
	if st.TickBusyShare < 0 || st.TickBusyShare > 1 || st.SweepBusyShare < 0 || st.SweepBusyShare > 1 {
		t.Errorf("busy shares %v / %v, want 0 to 1", st.TickBusyShare, st.SweepBusyShare)
	}
	// The rates are over the window.
	if st.SamplesPerS <= 0 || st.EvalsPerS <= 0 {
		t.Errorf("rates %v samples/s, %v evaluations/s, want both over the window", st.SamplesPerS, st.EvalsPerS)
	}
	var passes int64
	for _, p := range st.PipelinePhases {
		if p.Phase == "sweep" {
			passes = p.Passes
		}
	}
	if passes < 4 || passes > 10 {
		t.Errorf("%d sweeps at a 1 s cadence, want about the 8 s window's, not the 14 s stream's", passes)
	}
	if st.BurstOutcomes == nil || st.BurstOutcomes.AtS != 6+8/2 {
		t.Errorf("burst %+v, want it at second 10, halfway through the window after the warm-up", st.BurstOutcomes)
	}
}
