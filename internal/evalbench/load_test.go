package evalbench

import (
	"context"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/capacity"
	"github.com/hyperscaleav/omniglass/internal/labload"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// TestLoadProfileSeedsItsRules seeds a small fleet's profile copy with each
// seeding dial turned up, and counts what each wrote: rules per key 3 binds
// two copies of each bound component event rule wherever it is bound and two
// more peak rules a key; a window share of a half gives half the keys a
// windowed rule; two system rules give every system on a standard with rules
// two more; event lines seed their event type. The fleet's own database is
// left as it was.
func TestLoadProfileSeedsItsRules(t *testing.T) {
	// Serial: a container.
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
	admin, err := pgx.Connect(ctx, db.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = admin.Close(ctx) }()
	fleetDB := fleetDBFor(20, fleetOf{})
	if err := ensureDatabase(ctx, admin, fleetDB, ""); err != nil {
		t.Fatal(err)
	}
	fleetDSN, _ := withDatabase(db.dsn, fleetDB)
	if _, err := prepare(ctx, fleetDSN, 20, fleetOf{}); err != nil {
		t.Fatal(err)
	}
	cfg := DefaultConfig()
	cfg.Load = LoadProfile{ChangeEvery: 600, Cadence: 30, RulesPerKey: 3, WindowShare: 0.5, SystemRules: 2, EventsPerMinute: 4}
	cfg.Log = testLog{t}
	name, err := withProfile(ctx, cfg, admin, db, fleetDB)
	if err != nil {
		t.Fatal(err)
	}
	if name == fleetDB {
		t.Fatal("a seeding profile seeded into the fleet's own database")
	}
	if same, err := withProfile(ctx, Config{Load: BaseProfile()}, admin, db, fleetDB); err != nil || same != fleetDB {
		t.Fatalf("the base profile took database %q (%v), want the fleet's own", same, err)
	}
	count := func(dbName, q string, args ...any) int {
		t.Helper()
		dsn, _ := withDatabase(db.dsn, dbName)
		c, err := pgx.Connect(ctx, dsn)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = c.Close(ctx) }()
		var n int
		if err := c.QueryRow(ctx, q, args...).Scan(&n); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		return n
	}
	const boundRules = `select count(*) from component_event_rule_binding b join component_event_rule r on r.id = b.rule_id
		where r.enabled and (r.name like 'loadbench-%') = $1`
	if orig, copies := count(name, boundRules, false), count(name, boundRules, true); orig == 0 || copies != 2*orig {
		t.Errorf("component event rule bindings: %d of the fleet's, %d copies; want two copies of each", orig, copies)
	}
	keys := count(name, `select count(*) from component_calc_rule where name like 'evalbench-%-peak'`)
	if peaks := count(name, `select count(*) from component_calc_rule where name like 'loadbench-%-peak-x%'`); keys == 0 || peaks != 2*keys {
		t.Errorf("peak rules: %d of the bench's, %d copies; want two more a key", keys, peaks)
	}
	if win := count(name, `select count(*) from component_calc_rule where name like 'loadbench-%-avg-5m'`); win != windowShareKeys(keys, 0.5) || win == 0 {
		t.Errorf("windowed rules: %d over %d keys, want half the keys", win, keys)
	}
	const perSystem = `select coalesce(min(n), -1) from (
		select s.id, count(*) filter (where r.name like 'loadbench-%') as n
		from system s join system_event_rule_binding b on b.standard_id = s.standard_id
		join system_event_rule r on r.id = b.rule_id group by s.id) x`
	if n := count(name, perSystem); n != 2 {
		t.Errorf("each system with system rules has at least %d copies, want 2 (every one exactly 2)", n)
	}
	if n := count(name, `select coalesce(max(n), -1) from (
		select s.id, count(*) filter (where r.name like 'loadbench-%') as n
		from system s join system_event_rule_binding b on b.standard_id = s.standard_id
		join system_event_rule r on r.id = b.rule_id group by s.id) x`); n != 2 {
		t.Errorf("a system holds %d copies, want 2", n)
	}
	if n := count(name, `select count(*) from event_type where name = $1`, eventKey); n != 1 {
		t.Errorf("the event line's type: %d rows", n)
	}
	if n := count(fleetDB, `select (select count(*) from component_event_rule where name like 'loadbench-%') + (select count(*) from system_event_rule where name like 'loadbench-%')`); n != 0 {
		t.Errorf("the fleet's own database holds %d profile rules", n)
	}
	// The bench's two window classes' rules come with the window dial alone
	// (#3454): the fleet holds none, the window share's copy all four.
	const winbench = `select count(*) from component_calc_rule where name like 'winbench-%'`
	if n := count(fleetDB, winbench); n != 0 {
		t.Errorf("the fleet's own database holds %d of the bench's windowed rules, want none", n)
	}
	if n := count(name, winbench); n != windowCalcKeys*len(windowCalcSpans) {
		t.Errorf("the window share's copy holds %d of the bench's windowed rules, want %d", n, windowCalcKeys*len(windowCalcSpans))
	}
}

// TestHeavyProfileMatchesTheBaseline runs every candidate on the simulated
// clock under a profile with every dial turned up from the base: the copies
// and the extra system rules are driven and held to their outcomes, the event
// lines land, the burst drains, and every candidate's digest matches
// per-mark-serial's.
func TestHeavyProfileMatchesTheBaseline(t *testing.T) {
	// Serial: one container running every candidate in turn.
	if testing.Short() {
		t.Skip("starts a Postgres container")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	cfg := DefaultConfig()
	cfg.Clock = ClockSim
	cfg.Systems, cfg.SimSeconds, cfg.DrainLimit = 20, 60, 60
	cfg.SweepEvery, cfg.sustainCap = 1, time.Second
	// A change a minute on average, so most units are free to move when the
	// burst comes.
	cfg.Stream.Cadence, cfg.Stream.ChangeEvery = 3, 60
	cfg.Load = LoadProfile{RulesPerKey: 2, WindowShare: 0.5, SystemRules: 2, EventsPerMinute: 6, Burst: 0.3}
	cfg.EvalBatch = 7
	cfg.Now, cfg.Log = time.Now(), testLog{t}
	rep, err := Run(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	want := LoadProfile{ChangeEvery: 60, Cadence: 3, RulesPerKey: 2, WindowShare: 0.5, SystemRules: 2, EventsPerMinute: 6, Burst: 0.3}
	if rep.Settings.Load != want || rep.Settings.Stream.BurstAt != 30 {
		t.Fatalf("report profile %+v, stream %+v; want %+v with the burst at 30 s", rep.Settings.Load, rep.Settings.Stream, want)
	}
	var copies, sysCopies int
	for _, n := range rep.Fleet.Driven[storage.EvalComponentEvent] {
		if strings.HasPrefix(n, loadPrefix) {
			copies++
		}
	}
	for _, n := range rep.Fleet.Driven[storage.EvalSystemEvent] {
		if strings.HasPrefix(n, loadPrefix) {
			sysCopies++
		}
	}
	if copies == 0 || sysCopies == 0 {
		t.Errorf("driven copies: %d component event, %d system event; want the profile's rules driven", copies, sysCopies)
	}
	first := rep.Candidates[0]
	for _, c := range rep.Candidates {
		for _, o := range c.Outcome {
			if o.Unresolved != 0 {
				t.Errorf("%s: %d %s outcomes never came", c.Name, o.Unresolved, o.Kind)
			}
		}
		// Each device, 6 lines a minute, for the stream's one minute.
		if c.EventLines == 0 || c.EventLines != 6*int64(rep.Fleet.Devices) {
			t.Errorf("%s: %d event lines landed, want 6 for each of %d devices", c.Name, c.EventLines, rep.Fleet.Devices)
		}
		if c.Changes == 0 || c.ChangesPerS <= 0 || c.WindowEvalsPerS <= 0 || c.Refused != 0 {
			t.Errorf("%s: %d changes (%.1f/s), %.1f window evaluations/s, %d refused; want changes, window evaluations and nothing refused", c.Name, c.Changes, c.ChangesPerS, c.WindowEvalsPerS, c.Refused)
		}
		if b := c.Burst; b == nil || b.AtS != 30 || b.Changes == 0 || b.Outcomes == 0 || b.Unresolved != 0 {
			t.Errorf("%s: burst %+v, want its changes drained", c.Name, b)
		}
		if c.Name != first.Name && c.DigestCheck.Result != DigestMatch {
			t.Errorf("%s: digest check %+v, digest %s %v, per-mark-serial's %s %v", c.Name, c.DigestCheck, c.Digest.SHA256, c.Digest.Rows, first.Digest.SHA256, first.Digest.Rows)
		}
	}
}

// TestCapacityDialStepsTheLoad runs the capacity mode over a dial on the wall
// clock at a small fleet: each step is the one fleet at the dial's value,
// carries its profile, its rates and its pipeline phases, and the result
// names the dial.
func TestCapacityDialStepsTheLoad(t *testing.T) {
	// Serial: a container and two wall-clock runs.
	if testing.Short() {
		t.Skip("starts a Postgres container and runs on the wall clock")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	cfg := DefaultConfig()
	cfg.Systems, cfg.SimSeconds, cfg.DrainLimit = 20, 15, 20
	cfg.CapacityDial, cfg.CapacityDialSteps = DialRulesPerKey, []float64{1, 2}
	cfg.SweepEvery, cfg.sustainCap = 1, time.Second
	cfg.Stream.Cadence, cfg.Stream.ChangeEvery = 3, 3
	cfg.Candidates = []string{storage.EvaluatorNames()[1]}
	cfg.Now, cfg.Log = time.Now(), testLog{t}
	rep, err := Run(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Capacity) != 1 || rep.Settings.CapacityDial != DialRulesPerKey {
		t.Fatalf("%d results, settings %+v", len(rep.Capacity), rep.Settings)
	}
	res := rep.Capacity[0]
	if res.Dial != DialRulesPerKey || len(res.Steps) == 0 {
		t.Fatalf("result %+v, want the dial named and its steps", res)
	}
	for i, st := range res.Steps {
		if st.Systems != 20 || st.Value != cfg.CapacityDialSteps[i] || st.Load.RulesPerKey != int(st.Value) || st.EvalsPerS <= 0 || st.ChangesPerS <= 0 {
			t.Errorf("step %d: %+v, want 20 systems at rules per key %v with its rates", i, st, cfg.CapacityDialSteps[i])
		}
	}
	// Every step reports the pipeline's phases and the sweep (#3391): each
	// with its passes, its time and the evaluations of the kinds it runs.
	runs := map[string][]storage.EvalKind{
		storage.PipelineEventPass:  {storage.EvalComponentEvent},
		storage.PipelineCalcDrain:  {storage.EvalComponentCalc, storage.EvalSystemCalc},
		storage.PipelineSystemPass: {storage.EvalSystemEvent},
		capacity.PhaseSweep:        {storage.EvalComponentEvent},
	}
	for i, st := range res.Steps {
		got := map[string]PipelinePhase{}
		for _, ph := range st.PipelinePhases {
			got[ph.Phase] = ph
		}
		for phase, kinds := range runs {
			ph, ok := got[phase]
			if !ok || ph.Passes == 0 || ph.WallMs <= 0 {
				t.Errorf("step %d: phase %s %+v, want passes and their time", i, phase, ph)
				continue
			}
			for _, k := range kinds {
				if ph.Evaluations[string(k)] == 0 {
					t.Errorf("step %d: phase %s evaluated no %s: %+v", i, phase, k, ph)
				}
				// The work counts the model prices a pass by (#3454).
				if ph.Units[string(k)] == 0 || ph.Visited[string(k)] == 0 {
					t.Errorf("step %d: phase %s %s units %d visited %d, want both", i, phase, k, ph.Units[string(k)], ph.Visited[string(k)])
				}
			}
			if ph.Statements == 0 || ph.DBMs <= 0 {
				t.Errorf("step %d: phase %s %d statements in %v ms, want its database work", i, phase, ph.Statements, ph.DBMs)
			}
			// A phase that evaluated commits what it wrote: the commits and
			// their time, where the wait on the standby lands (#3454).
			if ph.Commits == 0 || ph.CommitMs <= 0 {
				t.Errorf("step %d: phase %s %d commits in %v ms, want its commits", i, phase, ph.Commits, ph.CommitMs)
			}
			// The statements by shape, the ten costliest and the rest, add up
			// to the phase's statements and database time.
			if len(ph.StatementShapes) == 0 || len(ph.StatementShapes) > 10 {
				t.Errorf("step %d: phase %s has %d statement shapes, want 1 to 10", i, phase, len(ph.StatementShapes))
			}
			var n int64
			var ms float64
			for _, s := range ph.StatementShapes {
				n += s.Count
				ms += s.TotalMs
				if s.Hash == "" || s.SQL == "" || res.StatementTexts[s.Hash] == "" {
					t.Errorf("step %d: phase %s shape %+v, want a hash, its head and its text in the run's map", i, phase, s)
				}
			}
			if r := ph.ShapesRest; r != nil {
				n += r.Count
				ms += r.TotalMs
			}
			if n != ph.Statements || math.Abs(ms-ph.DBMs) > 0.01*float64(len(ph.StatementShapes)+1) {
				t.Errorf("step %d: phase %s shapes hold %d statements in %.2f ms, the phase %d in %.2f ms", i, phase, n, ms, ph.Statements, ph.DBMs)
			}
		}
		var trans int64
		for _, ph := range st.PipelinePhases {
			for _, n := range ph.Transitions {
				trans += n
			}
		}
		if trans == 0 {
			t.Errorf("step %d: no transitions in any phase: %+v", i, st.PipelinePhases)
		}
	}
	// Every step reports its pool, and what the database's sessions did (#3454).
	for i, st := range res.Steps {
		if st.Pool == nil || st.Pool.Acquires <= 0 || st.Pool.MaxConns <= 0 {
			t.Errorf("step %d: pool %+v, want acquires over its window", i, st.Pool)
		}
		if st.DBWaits == nil || st.DBWaits.Samples <= 0 || st.DBWaits.ActiveSamples <= 0 || len(st.DBWaits.Waits) == 0 {
			t.Errorf("step %d: db waits %+v, want samples of active sessions", i, st.DBWaits)
		} else if st.DBWaits.WAL == nil || st.DBWaits.WAL.Records <= 0 || st.DBWaits.WAL.Bytes <= 0 {
			t.Errorf("step %d: wal %+v, want the WAL the window wrote", i, st.DBWaits.WAL)
		}
	}
	if len(res.Steps) == 2 && res.Steps[1].Units != res.Steps[0].Units {
		t.Errorf("units %d then %d: copies of a rule ride their key, so the units stay", res.Steps[0].Units, res.Steps[1].Units)
	}
	if res.Steps[0].Held && (res.HeldValue == nil || *res.HeldValue < 1) {
		t.Errorf("the first step held but the held value is %v", res.HeldValue)
	}
}

// TestFleetOfOneStandard runs every candidate over a fleet made of one lab
// reference standard on the simulated clock: the university's large
// classroom, named as the classroom's variant (classroom/large, #3391). Every
// system is that variant, each holds the products, as many of each as its
// slots take, and the system event rules its estimate is read from
// (labload.Shape), and every candidate's digest matches per-mark-serial's.
func TestFleetOfOneStandard(t *testing.T) {
	// Serial: one container running every candidate in turn.
	if testing.Short() {
		t.Skip("starts a Postgres container")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	db, err := startContainer(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer db.stop()
	const ref, standard = "classroom/large", "large-classroom"
	cfg := DefaultConfig()
	cfg.Clock, cfg.Scenario, cfg.Standard, cfg.PrimaryDSN = ClockSim, "university", ref, db.dsn
	cfg.Systems, cfg.SimSeconds, cfg.DrainLimit = 20, 60, 60
	cfg.SweepEvery, cfg.sustainCap = 1, time.Second
	cfg.Stream.Cadence, cfg.Stream.ChangeEvery = 3, 30
	cfg.Now, cfg.Log = time.Now(), testLog{t}
	rep, err := Run(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Settings.Scenario != "university" || rep.Settings.Standard != standard || rep.Fleet.Seed.Systems != 20 {
		t.Fatalf("settings %+v, fleet %+v; want 20 university systems of %s", rep.Settings, rep.Fleet.Seed, standard)
	}
	first := rep.Candidates[0]
	for _, c := range rep.Candidates {
		for _, o := range c.Outcome {
			if o.Unresolved != 0 {
				t.Errorf("%s: %d %s outcomes never came", c.Name, o.Unresolved, o.Kind)
			}
		}
		if c.Name != first.Name && c.DigestCheck.Result != DigestMatch {
			t.Errorf("%s: digest check %+v", c.Name, c.DigestCheck)
		}
	}
	shape, err := labload.Shape(ref)
	if err != nil {
		t.Fatal(err)
	}
	var sysEvent int
	for _, r := range shape.Rules {
		if !r.Calc {
			sysEvent++
		}
	}
	dsn, _ := withDatabase(db.dsn, fleetDBFor(20, fleetOf{Scenario: "university", Standard: standard}))
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	var others, slotsMin, slotsMax, rulesMin, rulesMax int
	if err := conn.QueryRow(ctx, `select
			(select count(*) from system s join standard st on st.id = s.standard_id where st.name <> $1),
			(select coalesce(min(n), 0) from (select count(*) n from system_slot_assignment a join system s on s.id = a.system_id join standard st on st.id = s.standard_id where st.name = $1 group by a.system_id) x),
			(select coalesce(max(n), 0) from (select count(*) n from system_slot_assignment a join system s on s.id = a.system_id join standard st on st.id = s.standard_id where st.name = $1 group by a.system_id) x),
			(select coalesce(min(n), 0) from (select count(b.id) n from system s join standard st on st.id = s.standard_id left join system_event_rule_binding b on b.standard_id = s.standard_id where st.name = $1 group by s.id) x),
			(select coalesce(max(n), 0) from (select count(b.id) n from system s join standard st on st.id = s.standard_id left join system_event_rule_binding b on b.standard_id = s.standard_id where st.name = $1 group by s.id) x)`,
		standard).Scan(&others, &slotsMin, &slotsMax, &rulesMin, &rulesMax); err != nil {
		t.Fatal(err)
	}
	if others != 0 {
		t.Errorf("%d systems of another standard in the fleet", others)
	}
	if slotsMin != len(shape.Slots) || slotsMax != len(shape.Slots) {
		t.Errorf("each system fills %d to %d slots; its estimate reads %d", slotsMin, slotsMax, len(shape.Slots))
	}
	if rulesMin != sysEvent || rulesMax != sysEvent {
		t.Errorf("each system is bound %d to %d system event rules; its estimate reads %d", rulesMin, rulesMax, sysEvent)
	}
}

// rateMargin is how far a standard run's measured work a second per system
// may be from its estimate, kind by kind (#3454).
const rateMargin = 0.2

// TestStandardRunMeetsItsEstimate runs a fleet of one reference standard on
// the simulated clock and holds what each system did a second to the
// standard's estimate (labload.Shape, capacity.EstimateStandard): its
// samples, changes, event rule, calc and window evaluations of the shipped
// rules and event lines each within rateMargin, the bench's own rules apart.
// Every component reports at its product's rates, so the fleet is as busy as
// the estimate says, not as the bench-wide change time makes it.
func TestStandardRunMeetsItsEstimate(t *testing.T) {
	// Serial: a container and a simulated-clock run.
	if testing.Short() {
		t.Skip("starts a Postgres container")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	const ref = "classroom/medium"
	cfg := DefaultConfig()
	cfg.Clock, cfg.Scenario, cfg.Standard = ClockSim, labload.Scenario, ref
	cfg.Systems, cfg.SimSeconds, cfg.DrainLimit = 10, 900, 60
	cfg.Candidates = storage.EvaluatorNames()[:1]
	cfg.Now, cfg.Log = time.Now(), testLog{t}
	rep, err := Run(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	est := rep.Settings.Estimate
	shape, err := labload.Shape(ref)
	if err != nil {
		t.Fatal(err)
	}
	if want := capacity.EstimateStandard(shape); est == nil || *est != want {
		t.Fatalf("the report's estimate %+v, want the standard's %+v", est, want)
	}
	c := rep.Candidates[0]
	if c.Refused != 0 {
		t.Fatalf("%d groups refused; want every key of every product landed", c.Refused)
	}
	for _, o := range c.Outcome {
		if o.Unresolved != 0 {
			t.Errorf("%s: %d outcomes never came", o.Kind, o.Unresolved)
		}
	}
	got := c.PerSystem
	if got == nil {
		t.Fatal("no per-system figures")
	}
	// A real system runs no rule the bench made up: a fleet of one standard
	// holds none of the bench's own calc rules, so none is evaluated.
	if got.BenchRuleEvalsPerS != 0 || len(rep.Fleet.Driven[storage.EvalComponentCalc]) != 0 {
		t.Errorf("the bench's own rules: %.4f evaluations a second a system, driven %v; want none on a standard run",
			got.BenchRuleEvalsPerS, rep.Fleet.Driven[storage.EvalComponentCalc])
	}
	t.Logf("per system a second, measured against estimated: %+v against %+v", *got, *est)
	for _, k := range []struct {
		name          string
		measured, est float64
	}{
		{"samples", got.SamplesPerS, est.SamplesPerS},
		{"changes", got.ChangesPerS, est.ChangesPerS},
		{"event rule evaluations", got.EventRuleEvalsPerS, est.EventRuleEvalsPerS},
		{"calc evaluations", got.CalcEvalsPerS, est.CalcEvalsPerS},
		{"window evaluations", got.WindowEvalsPerS, est.WindowEvalsPerS},
		{"event lines", got.EventLinesPerS, est.EventLinesPerS},
	} {
		if !capacity.Within(k.measured, k.est, rateMargin) {
			t.Errorf("%s: %.4f a second a system, the estimate %.4f; want within %.0f%%", k.name, k.measured, k.est, rateMargin*100)
		}
	}
}
