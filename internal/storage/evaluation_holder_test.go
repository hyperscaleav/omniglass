package storage_test

import (
	"sync"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// keyHolder is an EvaluationHolder holding only the keys it is given, as one
// replica of several would (#3311). handOff, when set, is called on each
// Holds, before it answers.
type keyHolder struct {
	mu      sync.Mutex
	keys    map[storage.EvalKey]bool
	handOff func(o *keyHolder, k storage.EvalKey)
}

func holding(keys ...storage.EvalKey) *keyHolder {
	o := &keyHolder{keys: map[storage.EvalKey]bool{}}
	for _, k := range keys {
		o.keys[k] = true
	}
	return o
}

func (o *keyHolder) Holds(k storage.EvalKey) (uint64, bool) {
	if o.handOff != nil {
		o.handOff(o, k)
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	return 1, o.keys[k]
}

func (o *keyHolder) Held() ([]storage.EvalKey, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	out := make([]storage.EvalKey, 0, len(o.keys))
	for k := range o.keys {
		out = append(out, k)
	}
	return out, false
}

func (o *keyHolder) drop(k storage.EvalKey) {
	o.mu.Lock()
	defer o.mu.Unlock()
	delete(o.keys, k)
}

// A replica holding only system A's key drains A's system calc marks and
// leaves B's untouched, still pending; a replica holding B's then computes
// them (#3311).
func TestTheCalcDrainServesOnlyTheSystemsItOwns(t *testing.T) {
	t.Parallel()
	r := newSystemRig(t)
	r.assign("sys-1", "left", "m1")
	r.assign("sys-2", "left", "m2")
	r.systemRule("kind-mean", []string{"sys-1", "sys-2"}, rules.CalcReduce{Expr: "avg(t)"})
	r.temp("m1", "", 20)
	r.temp("m2", "", 30)
	r.gw.ExportSetEvaluationHolder(holding(storage.SystemKey(r.ids["sys-1"])))
	r.drain()
	if got := r.systemOutput("sys-1"); got != "20 kind-mean 1 system" {
		t.Fatalf("sys-1 output %q, want 20 from its holder's drain", got)
	}
	if got := r.systemOutput("sys-2"); got != "" {
		t.Fatalf("sys-2 output %q from a replica that does not own it, want none", got)
	}
	if n := count(t, r.conn, `select count(*) from system_calc_rule_pending where system_id = '`+r.ids["sys-2"]+`'`); n != 1 {
		t.Fatalf("sys-2 has %d marks after the other holder's drain, want its one left", n)
	}
	r.gw.ExportSetEvaluationHolder(holding(storage.SystemKey(r.ids["sys-2"])))
	r.drain()
	if got := r.systemOutput("sys-2"); got != "30 kind-mean 1 system" {
		t.Fatalf("sys-2 output %q, want 30 from its holder's drain", got)
	}
	if n := r.pending(); n != 0 {
		t.Fatalf("%d marks left, want none", n)
	}
}

// A component calc rule's mark is drained only by the holder of the
// component's primary system, else of its location, else of the fleet
// (#3218 decision 26, #3311).
func TestAComponentCalcMarkIsDrainedByItsEvalKey(t *testing.T) {
	t.Parallel()
	r := newSystemRig(t)
	loc, err := r.gw.CreateLocation(r.ctx, "", storage.LocationSpec{Name: "east", LocationType: "campus"}, r.all, r.all)
	if err != nil {
		t.Fatal(err)
	}
	east := "east"
	for _, c := range []struct {
		name string
		loc  *string
	}{{"in-system", &east}, {"in-place", &east}, {"nowhere", nil}} {
		comp, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: c.name, LocationName: c.loc}, r.all, r.all, r.all, r.all, r.all)
		if err != nil {
			t.Fatal(err)
		}
		r.ids[c.name] = comp.ID
	}
	// A primary system outranks the component's own location.
	if err := r.gw.AddMember(r.ctx, "", "sys-1", "in-system", r.all, r.all, r.all, r.all); err != nil {
		t.Fatal(err)
	}
	if _, err := r.createAt(storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "echo", OwnerKind: rules.OwnerComponent,
		Inputs: []rules.CalcInput{{Alias: "t", Key: "room-temperature"}}, Reduce: rules.CalcReduce{Expr: "max(t)"}, OutputKey: "avg-temp"},
		storage.CalcRulePoint{Component: "in-system"}, storage.CalcRulePoint{Component: "in-place"}, storage.CalcRulePoint{Component: "nowhere"}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []string{"in-system", "in-place", "nowhere"} {
		r.temp(c, "", 21)
	}
	computed := func(comp string) bool {
		t.Helper()
		return count(t, r.conn, `select count(*) from component_calc_rule_state where component_id = '`+r.ids[comp]+`'`) == 1
	}
	steps := []struct {
		key  storage.EvalKey
		comp string
	}{
		{storage.LocationKey(loc.ID), "in-place"},
		{storage.SystemKey(r.ids["sys-1"]), "in-system"},
		{storage.FleetKey(), "nowhere"},
	}
	done := map[string]bool{}
	for _, s := range steps {
		// The resolution an evaluator calls agrees with the claim's.
		if k, err := r.gw.ExportEvalKeyOf(r.ctx, rules.OwnerComponent, r.ids[s.comp]); err != nil || k != s.key {
			t.Fatalf("evaluation key of %s = %v (%v), want %v", s.comp, k, err, s.key)
		}
		r.gw.ExportSetEvaluationHolder(holding(s.key))
		r.drain()
		done[s.comp] = true
		for _, c := range []string{"in-system", "in-place", "nowhere"} {
			if computed(c) != done[c] {
				t.Fatalf("after a drain owning %v, %s computed = %v, want %v", s.key, c, computed(c), done[c])
			}
		}
	}
	if n := r.pending(); n != 0 {
		t.Fatalf("%d marks left, want none", n)
	}
}

// A system handed off between the sweep's read and its evaluation is not
// evaluated by the old holder: its evaluation re-checks holding, and leaves
// the system marked due for its new holder, who evaluates it (#3311).
func TestASystemHandedOffAfterTheSweepReadIsLeftToItsNewHolder(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	f.rule(t, "no-picture", noPictureFire, noPictureClear)
	f.sweep(t)
	f.report(t, f.projectorN, "power-state", "on", "video-input", "hdmi1", "signal-state", "absent")
	sys := storage.SystemKey(f.sysID)
	o := holding(sys)
	asked := 0
	// The sweep's own check answers held; the key moves away before the
	// evaluation's re-check.
	o.handOff = func(o *keyHolder, k storage.EvalKey) {
		if k == sys {
			asked++
			if asked == 2 {
				o.drop(sys)
			}
		}
	}
	f.gw.ExportSetEvaluationHolder(o)
	f.sweep(t)
	if asked < 2 {
		t.Fatalf("holding asked %d times, want the sweep's check and the evaluation's re-check", asked)
	}
	if n := len(f.open(t)); n != 0 {
		t.Fatalf("the old holder raised %d alarms on a system handed off before its evaluation, want none", n)
	}
	f.gw.ExportSetEvaluationHolder(holding(sys))
	f.sweep(t)
	if n := len(f.open(t)); n != 1 {
		t.Fatalf("the new holder's sweep left %d alarms open, want the one the sample raises", n)
	}
}

// The evaluation key an evaluator resolves in Go (evalKeyOf) and the one a claim
// filters on in SQL (evalKeySQL) agree for every kind of owner, so what an
// owner Holds and what it Holds never differ (#3311).
func TestTheEvalKeyAgreesInGoAndSQL(t *testing.T) {
	t.Parallel()
	r := newSystemRig(t)
	loc, err := r.gw.CreateLocation(r.ctx, "", storage.LocationSpec{Name: "east", LocationType: "campus"}, r.all, r.all)
	if err != nil {
		t.Fatal(err)
	}
	east := "east"
	for _, c := range []struct {
		name string
		loc  *string
	}{{"in-system", nil}, {"in-place", &east}, {"nowhere", nil}} {
		comp, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: c.name, LocationName: c.loc}, r.all, r.all, r.all, r.all, r.all)
		if err != nil {
			t.Fatal(err)
		}
		r.ids[c.name] = comp.ID
	}
	if err := r.gw.AddMember(r.ctx, "", "sys-1", "in-system", r.all, r.all, r.all, r.all); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, kind, id, comp, sys, loc string
		want                           storage.EvalKey
	}{
		{"system", "system", r.ids["sys-2"], "", r.ids["sys-2"], "", storage.SystemKey(r.ids["sys-2"])},
		{"component in a primary system", "component", r.ids["in-system"], r.ids["in-system"], "", "", storage.SystemKey(r.ids["sys-1"])},
		{"component at a location", "component", r.ids["in-place"], r.ids["in-place"], "", "", storage.LocationKey(loc.ID)},
		{"component nowhere", "component", r.ids["nowhere"], r.ids["nowhere"], "", "", storage.FleetKey()},
		{"location", "location", loc.ID, "", "", loc.ID, storage.LocationKey(loc.ID)},
	} {
		inGo, err := r.gw.ExportEvalKeyOf(r.ctx, c.kind, c.id)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		inSQL, err := r.gw.ExportEvalKeySQL(r.ctx, c.kind, c.comp, c.sys, c.loc)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if inGo != c.want || inSQL != c.want {
			t.Errorf("%s: Go %v, SQL %v, want %v from both", c.name, inGo, inSQL, c.want)
		}
	}
}

// A pass reports the depth of the marks it may serve: those of the owner
// keys this replica holds, not another replica's (#3311).
func TestTheCalcDrainDepthCountsOnlyHeldMarks(t *testing.T) {
	t.Parallel()
	r := newSystemRig(t)
	r.assign("sys-1", "left", "m1")
	r.assign("sys-2", "left", "m2")
	r.systemRule("kind-mean", []string{"sys-1", "sys-2"}, rules.CalcReduce{Expr: "avg(t)"})
	r.temp("m1", "", 20)
	r.temp("m2", "", 30)
	r.gw.ExportSetEvaluationHolder(holding(storage.SystemKey(r.ids["sys-1"])))
	// Holding sys-1 alone: its mark is served, sys-2's waits for its holder
	// and is not this replica's depth.
	d, err := r.gw.DrainCalcPending(r.ctx, 100)
	if err != nil {
		t.Fatal(err)
	}
	if d.Served != 1 || d.Depth != 0 {
		t.Fatalf("pass served %d with depth %d, want 1 served and depth 0 (sys-2's mark is not held)", d.Served, d.Depth)
	}
	r.gw.ExportSetEvaluationHolder(holding(storage.SystemKey(r.ids["sys-1"]), storage.SystemKey(r.ids["sys-2"])))
	d, err = r.gw.DrainCalcPending(r.ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	if d.Depth != 1 {
		t.Fatalf("depth %d holding sys-2 with its mark unserved, want 1", d.Depth)
	}
}

// A failed batch gives its mark locks back before the per-mark fallback
// claims, so the fallback serves the batch's marks instead of skipping them.
func TestABatchFallbackServesTheMarksTheBatchHeld(t *testing.T) {
	t.Parallel()
	r := newSystemRig(t)
	r.assign("sys-1", "left", "m1")
	r.systemRule("kind-mean", []string{"sys-1"}, rules.CalcReduce{Expr: "avg(t)"})
	r.temp("m1", "", 20)
	served, err := r.gw.ExportFallbackAfterClaim(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if served != 1 {
		t.Fatalf("fallback served %d marks, want the 1 the failed batch held", served)
	}
	if got := r.systemOutput("sys-1"); got != "20 kind-mean 1 system" {
		t.Fatalf("sys-1 output %q, want 20", got)
	}
}
