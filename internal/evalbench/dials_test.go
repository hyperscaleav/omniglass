package evalbench

import (
	"context"
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/labload"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// dialUnits are n component key units, each a key polled every every seconds
// that changes on churn of its samples, built from a product's key rate the
// way a standard run builds them (everyOf, churnOf), the churn dial applied to
// the rate first.
func dialUnits(n int, k labload.KeyRate, churnRate float64) []Unit {
	k = scaleChurn(map[string]labload.ProductLoad{"p": {Keys: []labload.KeyRate{k}}}, churnRate)["p"].Keys[0]
	units := make([]Unit, n)
	for i := range units {
		units[i] = Unit{Kind: unitComponentKey, Levels: 3, Series: []int{i}, Every: everyOf(k), Churn: churnOf(k), Healthy: []int{0, 2}, Phase: i}
	}
	return units
}

// dialRun runs the stream over units for secs seconds and counts the value
// changes that were churn and the changes that were faults and their
// recoveries (the fault toggles).
func dialRun(units []Unit, cfg StreamConfig, secs int) (churn, toggles int) {
	s := NewStream(cfg, units, len(units))
	s.Prime()
	for sec := range secs {
		for _, smp := range s.Step(sec) {
			switch {
			case !smp.Changed:
			case smp.Churn:
				churn++
			default:
				toggles++
			}
		}
	}
	return churn, toggles
}

func near(got, want int, tol float64) bool {
	return math.Abs(float64(got)-float64(want)) <= tol*float64(want)
}

// The fault dial multiplies how often devices go into and out of a fault, and
// moves nothing else: at 2 the fault toggles double and the value changes that
// are not faults stay as they were; at 0.5 the toggles halve.
func TestTheFaultDialMovesOnlyTheFaultToggles(t *testing.T) {
	t.Parallel()
	k := labload.KeyRate{Key: "k", SamplesPerS: 1.0 / 30, ChangesPerS: 0.3 / 30}
	cfg := StreamConfig{Seed: 5, Cadence: 30, ChangeEvery: 1200, FaultHold: 4}
	units := dialUnits(40, k, 1)
	const secs = 60000
	churn1, toggles1 := dialRun(units, cfg, secs)
	if toggles1 < 500 || churn1 < 500 {
		t.Fatalf("the base run has %d toggles and %d churns, too few to read a dial from", toggles1, churn1)
	}
	for _, c := range []struct {
		rate float64
		mult float64
	}{{2, 2}, {0.5, 0.5}} {
		fc := cfg
		fc.FaultRate = c.rate
		churn, toggles := dialRun(units, fc, secs)
		if !near(toggles, int(float64(toggles1)*c.mult), 0.12) {
			t.Errorf("fault rate %v: %d fault toggles, want about %.0f times %d", c.rate, toggles, c.mult, toggles1)
		}
		if !near(churn, churn1, 0.08) {
			t.Errorf("fault rate %v: %d value changes that are not faults, want the %d it had", c.rate, churn, churn1)
		}
	}
	one := cfg
	one.FaultRate = 1
	if c, f := dialRun(units, one, secs); c != churn1 || f != toggles1 {
		t.Errorf("fault rate 1 gave %d and %d, want the stream as it was, %d and %d", c, f, churn1, toggles1)
	}
}

// The churn dial multiplies how often values change without a fault, and
// moves nothing else: at 2 the value changes double, for a key that changes on
// some samples and for one that changes on every sample, and the fault toggles
// stay as they were.
func TestTheChurnDialMovesOnlyTheValueChanges(t *testing.T) {
	t.Parallel()
	cfg := StreamConfig{Seed: 5, Cadence: 30, ChangeEvery: 1200, FaultHold: 4}
	const secs = 60000
	for _, k := range []labload.KeyRate{
		{Key: "some", SamplesPerS: 1.0 / 30, ChangesPerS: 0.2 / 30},
		{Key: "every", SamplesPerS: 1.0 / 30, ChangesPerS: 1.0 / 30},
	} {
		churn1, toggles1 := dialRun(dialUnits(40, k, 1), cfg, secs)
		if toggles1 < 500 || churn1 < 500 {
			t.Fatalf("%s: the base run has %d toggles and %d churns", k.Key, toggles1, churn1)
		}
		for _, c := range []struct{ rate, mult float64 }{{2, 2}, {0.5, 0.5}} {
			if k.ChangesPerS == k.SamplesPerS && c.rate < 1 {
				continue // a key that changes on every sample thins to a share of its samples
			}
			churn, toggles := dialRun(dialUnits(40, k, c.rate), cfg, secs)
			if !near(churn, int(float64(churn1)*c.mult), 0.1) {
				t.Errorf("%s at churn rate %v: %d value changes, want about %.1f times %d", k.Key, c.rate, churn, c.mult, churn1)
			}
			if !near(toggles, toggles1, 0.1) {
				t.Errorf("%s at churn rate %v: %d fault toggles, want the %d it had", k.Key, c.rate, toggles, toggles1)
			}
		}
	}
}

// Scaled rates: a key's changes are multiplied, its samples never fall below
// its changes, and a rate of 0 or 1 leaves the products as they are. The run's
// own products (standardProducts) are scaled the same way, and a run of the
// scenario's mix has none.
func TestScaleChurnMultipliesTheChanges(t *testing.T) {
	t.Parallel()
	in := map[string]labload.ProductLoad{"p": {Product: "p", Keys: []labload.KeyRate{{Key: "a", SamplesPerS: 1, ChangesPerS: 0.25}, {Key: "b", SamplesPerS: 1, ChangesPerS: 1}}}}
	got := scaleChurn(in, 2)["p"].Keys
	if got[0].ChangesPerS != 0.5 || got[0].SamplesPerS != 1 || got[1].ChangesPerS != 2 || got[1].SamplesPerS != 2 {
		t.Errorf("scaled keys %+v, want a: 0.5 of 1 and b: 2 of 2", got)
	}
	if in["p"].Keys[1].ChangesPerS != 1 {
		t.Error("scaling changed its input")
	}
	for _, r := range []float64{0, 1} {
		if g := scaleChurn(in, r)["p"].Keys; g[0].ChangesPerS != 0.25 || g[1].SamplesPerS != 1 {
			t.Errorf("rate %v changed the keys: %+v", r, g)
		}
	}
	base, err := standardProducts(Config{Standard: "medium-classroom"})
	if err != nil {
		t.Fatal(err)
	}
	dbl, err := standardProducts(Config{Standard: "medium-classroom", ChurnRate: 2})
	if err != nil {
		t.Fatal(err)
	}
	changed := 0
	for name, p := range base {
		for i, k := range p.Keys {
			if d := dbl[name].Keys[i]; math.Abs(d.ChangesPerS-2*k.ChangesPerS) > 1e-12 {
				t.Fatalf("%s %s: changes %v, want twice %v", name, k.Key, d.ChangesPerS, k.ChangesPerS)
			} else if k.ChangesPerS > 0 {
				changed++
			}
		}
	}
	if changed == 0 {
		t.Error("no product key changes: nothing to scale")
	}
	if p, err := standardProducts(Config{ChurnRate: 2}); p != nil || err != nil {
		t.Errorf("a run of the mix has products %v, %v", p, err)
	}
}

// The dials are multipliers on a standard run's rates: a negative one, or one
// on a run of the scenario's mix, is refused before anything runs.
func TestTheDialsNeedAStandardRun(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		cfg  Config
		want string
	}{
		{Config{Scenario: "university", Standard: "ds55", FaultRate: -1}, "multipliers"},
		{Config{Scenario: "university", Standard: "ds55", ChurnRate: -2}, "multipliers"},
		{Config{FaultRate: 2}, "-standard"},
		{Config{ChurnRate: 0.5}, "-standard"},
	} {
		cfg := DefaultConfig()
		cfg.Scenario, cfg.Standard, cfg.FaultRate, cfg.ChurnRate = c.cfg.Scenario, c.cfg.Standard, c.cfg.FaultRate, c.cfg.ChurnRate
		if _, err := Run(context.Background(), cfg); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: error %v, want one naming %q", c.cfg, err, c.want)
		}
	}
}

// A fleet's members per system are counted: the mean, the fewest and most,
// and how many systems have each count.
func TestMembersPerSystemIsTheirDistribution(t *testing.T) {
	t.Parallel()
	got := membersOf([]int{3, 5, 3, 4, 3, 5})
	want := MembersPerSystem{Systems: 6, Mean: 3.83, Min: 3, Max: 5, Distribution: []MemberCount{{3, 3}, {4, 1}, {5, 2}}}
	b1, _ := json.Marshal(got)
	b2, _ := json.Marshal(want)
	if string(b1) != string(b2) {
		t.Errorf("members %s, want %s", b1, b2)
	}
	if z := membersOf(nil); z.Systems != 0 || z.Mean != 0 || len(z.Distribution) != 0 {
		t.Errorf("no systems: %+v", z)
	}
}

// The run's upper limit is explicit: the first step that did not hold, in the
// JSON, and null when every step held. A step that failed to run is not one.
func TestTheStepWhereARunStopsHoldingIsRecorded(t *testing.T) {
	t.Parallel()
	held := func(n int) CapacityStep { return CapacityStep{Systems: n, Held: true, KeptUp: true, Verdict: "held"} }
	notHeld := func(n int) CapacityStep {
		return CapacityStep{Systems: n, Verdict: "evaluation backlog grew", Backlogs: []StepBacklog{{Queue: backlogQueues[0]}}}
	}
	res := &CapacityResult{Steps: []CapacityStep{held(0), held(10), {Systems: 25, Verdict: "failed", Failed: "x"}, notHeld(50), held(100), notHeld(250)}}
	finishCapacity(res)
	if res.StopsHoldingAt == nil || *res.StopsHoldingAt != 50 || res.LargestHeld != 10 || res.Next == nil || res.Next.Systems != 50 {
		t.Fatalf("stops holding at %v, largest held %d, next %+v; want 50, 10 and the step at 50", res.StopsHoldingAt, res.LargestHeld, res.Next)
	}
	all := &CapacityResult{Steps: []CapacityStep{held(0), held(10)}}
	finishCapacity(all)
	b, _ := json.Marshal(all)
	if all.StopsHoldingAt != nil || !strings.Contains(string(b), `"stops_holding_at_systems":null`) {
		t.Errorf("every step held: %s, want the field present and null", b)
	}
	b, _ = json.Marshal(res)
	if !strings.Contains(string(b), `"stops_holding_at_systems":50`) {
		t.Errorf("the result does not carry the step: %s", b)
	}
	idle := &CapacityResult{Steps: []CapacityStep{notHeld(0)}}
	finishCapacity(idle)
	if idle.StopsHoldingAt == nil || *idle.StopsHoldingAt != 0 {
		t.Errorf("an idle step that did not hold is %v, want 0", idle.StopsHoldingAt)
	}
}

// A capacity step counts the alarms each rule opened and cleared, and the
// members of its systems: the rules' counts add up to the alarms the database
// holds, each is named by its rule and kind, and the members are the fleet's.
func TestAStepCountsAlarmChangesByRuleAndMembersPerSystem(t *testing.T) {
	// Serial: a container and a wall-clock run.
	if testing.Short() {
		t.Skip("starts a Postgres container and runs on the wall clock")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	db, err := startContainer(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer db.stop()
	cfg := DefaultConfig()
	cfg.Systems, cfg.SimSeconds, cfg.DrainLimit, cfg.PrimaryDSN = 10, 20, 10, db.dsn
	cfg.CapacitySteps = []int{10}
	cfg.SweepEvery, cfg.sustainCap, cfg.pastLag = 1, time.Second, true
	cfg.Stream.Cadence, cfg.Stream.ChangeEvery = 3, 3
	cfg.Stream.BurstUnits = 0
	cfg.Candidates = []string{storage.EvaluatorNames()[1]}
	cfg.Now, cfg.Log = time.Now(), testLog{t}
	rep, err := Run(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	st := rep.Capacity[0].Steps[0]
	if len(st.AlarmChanges) < 2 {
		t.Fatalf("%d rules changed alarms, want several", len(st.AlarmChanges))
	}
	var opened, cleared int64
	kinds := map[string]bool{}
	for _, c := range st.AlarmChanges {
		if c.Rule == "" || c.ID == "" || (c.Kind != "component" && c.Kind != "system") || c.Opened+c.Cleared == 0 || c.Cleared > c.Opened {
			t.Errorf("rule changes %+v, want a named rule of a kind with its alarms opened and cleared", c)
		}
		kinds[c.Kind] = true
		opened += c.Opened
		cleared += c.Cleared
	}
	conn, err := pgx.Connect(ctx, strings.Replace(db.dsn, "/evalbench?", "/evalbench_run?", 1))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	var inDB, clearedInDB int64
	if err := conn.QueryRow(ctx, `select count(*), count(cleared_at) from alarm where raised_by_rule_id is not null or system_event_rule_id is not null`).Scan(&inDB, &clearedInDB); err != nil {
		t.Fatal(err)
	}
	if opened != inDB || cleared != clearedInDB {
		t.Errorf("the rules opened %d and cleared %d alarms, the database holds %d and %d", opened, cleared, inDB, clearedInDB)
	}
	m := st.Members
	total := 0
	for _, d := range m.Distribution {
		total += d.Systems
	}
	if m.Systems != 10 || total != 10 || m.Mean <= 0 || m.Min > m.Max || rep.Fleet.Members.Systems != 10 {
		t.Errorf("members per system %+v (fleet %+v), want the 10 systems' distribution", m, rep.Fleet.Members)
	}
}
