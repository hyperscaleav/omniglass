package storage_test

import (
	"errors"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// systemRig is an eval rig with systems: sys-1 (type kind-b) and sys-2
// (kind-c), both subtypes of kind-a, and sys-3 (kind-z, outside kind-a),
// each with slots, and components to staff them.
type systemRig struct {
	*evalRig
	ids map[string]string // system and component name -> id
}

func newSystemRig(t *testing.T) *systemRig {
	r := &systemRig{evalRig: newEvalRig(t), ids: map[string]string{}}
	stem := "sys"
	root, err := r.gw.CreateSystemType(r.ctx, "", storage.SystemType{Name: "kind-a", Label: "Kind A", Stem: &stem})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"kind-b", "kind-c"} {
		if _, err := r.gw.CreateSystemType(r.ctx, "", storage.SystemType{Name: name, Label: name, ParentID: &root.ID}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.gw.CreateSystemType(r.ctx, "", storage.SystemType{Name: "kind-z", Label: "Kind Z", Stem: &stem}); err != nil {
		t.Fatal(err)
	}
	for name, typ := range map[string]string{"sys-1": "kind-b", "sys-2": "kind-c", "sys-3": "kind-z"} {
		ty := typ
		s, err := r.gw.CreateSystem(r.ctx, "", storage.SystemSpec{Name: name, SystemTypeID: &ty}, r.all, r.all, r.all)
		if err != nil {
			t.Fatal(err)
		}
		r.ids[name] = s.ID
		for _, slot := range []string{"left", "right", "spare"} {
			if _, err := r.gw.SetSystemSlot(r.ctx, "", "system", name, storage.SystemSlotSpec{Name: slot, Label: slot, Quorum: 1, Impact: "none"}); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, c := range []string{"m1", "m2", "m3", "m4"} {
		comp, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: c}, r.all, r.all, r.all, r.all, r.all)
		if err != nil {
			t.Fatal(err)
		}
		r.ids[c] = comp.ID
	}
	return r
}

func (r *systemRig) assign(system, slot, comp string) {
	r.t.Helper()
	if err := r.gw.AssignSlot(r.ctx, "", system, slot, comp, r.all, r.all, r.all, r.all); err != nil {
		r.t.Fatal(err)
	}
}

func (r *systemRig) temp(comp, instance string, v float64) {
	r.t.Helper()
	if err := r.gw.InsertMetricSamples(r.ctx, storage.PushWriter(), []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: r.ids[comp],
		Key: "room-temperature", Instance: instance, Value: v, TS: time.Now()}}); err != nil {
		r.t.Fatal(err)
	}
}

// systemOutput is the newest calculated avg-temp on a system, with its
// lineage, "" when none.
func (r *systemRig) systemOutput(system string) string {
	r.t.Helper()
	return scalar(r.t, r.conn, `select coalesce((select value::text || ' ' || source_rule || ' ' || source_rule_version::text || ' ' || owner_kind
		from `+storagetest.MetricRows+` metric where system_id = '`+r.ids[system]+`' and provenance = 'calculated' and instance = ''
		and metric_type_id = (select id from metric_type where name = 'avg-temp') order by id desc limit 1), '')`)
}

// systemRule makes a system rule averaging temperature, bound at the named
// systems.
func (r *systemRig) systemRule(name string, systems []string, reduce rules.CalcReduce) {
	r.t.Helper()
	pts := make([]storage.CalcRulePoint, len(systems))
	for i, s := range systems {
		pts[i] = storage.CalcRulePoint{System: s}
	}
	if _, err := r.createAt(storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: name, OwnerKind: rules.OwnerSystem,
		Inputs: []rules.CalcInput{{Alias: "t", Key: "room-temperature"}}, Reduce: reduce, OutputKey: "avg-temp"}, pts...); err != nil {
		r.t.Fatal(err)
	}
}

// TestCalcSystemRule proves system rules (#997): a rule bound at sys-1 and
// sys-2 averages each bound system's slot-bound members' values into a
// system-owned calculated sample carrying the rule's lineage; a member's
// sample marks the systems it staffs; a member leaving its slot drops out on
// the next tick; a system the rule is not bound at gets nothing.
func TestCalcSystemRule(t *testing.T) {
	t.Parallel()
	r := newSystemRig(t)
	r.assign("sys-1", "left", "m1")
	r.assign("sys-1", "right", "m2")
	r.assign("sys-3", "left", "m3")
	r.systemRule("kind-mean", []string{"sys-1", "sys-2"}, rules.CalcReduce{Expr: "avg(t)"})
	r.temp("m1", "", 20)
	r.temp("m2", "", 24)
	r.temp("m3", "", 99)
	r.drain()
	if got := r.systemOutput("sys-1"); got != "22 kind-mean 1 system" {
		t.Fatalf("sys-1 output %q, want 22 from kind-mean v1, system-owned", got)
	}
	if got := r.systemOutput("sys-3"); got != "" {
		t.Fatalf("sys-3 (not bound) got %q", got)
	}
	if n := count(t, r.conn, `select count(*) from `+storagetest.MetricRows+` metric where provenance = 'calculated' and component_id is not null`); n != 0 {
		t.Fatalf("%d calculated rows on components, want none", n)
	}
	// A member leaving the slot drops out on the next tick.
	if err := r.gw.UnassignSlot(r.ctx, "", "sys-1", "right", "m2", r.all, r.all, r.all, r.all); err != nil {
		t.Fatal(err)
	}
	if n := count(t, r.conn, `select count(*) from system_calc_rule_pending where system_id = '`+r.ids["sys-1"]+`'`); n != 1 {
		t.Fatal("the unassignment did not mark sys-1's rule")
	}
	r.drain()
	if got := r.systemOutput("sys-1"); got != "20 kind-mean 1 system" {
		t.Fatalf("sys-1 output %q after m2 left, want 20", got)
	}
	// A member's later sample marks the system; a sample of a component in
	// no bound system marks nothing.
	r.temp("m1", "", 30)
	r.temp("m3", "", 1)
	if n := r.pending(); n != 1 {
		t.Fatalf("%d marks, want sys-1's one", n)
	}
	r.drain()
	if got := r.systemOutput("sys-1"); got != "30 kind-mean 1 system" {
		t.Fatalf("sys-1 output %q, want 30", got)
	}
	// Binding the rule at sys-3 marks it, and it computes.
	r.bindAt(rules.OwnerSystem, "kind-mean", storage.CalcRulePoint{System: "sys-3"})
	r.drain()
	if got := r.systemOutput("sys-3"); got != "1 kind-mean 1 system" {
		t.Fatalf("sys-3 output %q after the rule was bound at it, want 1", got)
	}
	// Event rules do not judge system-owned samples yet (#1002): an event
	// rule on the output raises nothing for a system.
	if _, err := r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: "hot-output", SampleKey: "avg-temp",
		Fire: rules.Criteria{Expr: "value > 0.0"}, Severity: "high", FireEventType: "rule-fired"}, r.all); err != nil {
		t.Fatal(err)
	}
	r.temp("m1", "", 31)
	r.drain()
	if n := count(t, r.conn, `select count(*) from alarm`); n != 0 {
		t.Fatalf("%d alarms on a system-owned output, want none until #1002", n)
	}
}

// A member with no value is skipped and named in the state; with no member
// holding a value the input is missing and nothing is written. An expression
// reads its members as records, one per member.
func TestCalcSystemMembersMissing(t *testing.T) {
	t.Parallel()
	r := newSystemRig(t)
	r.assign("sys-2", "left", "m1")
	r.assign("sys-2", "right", "m2")
	r.systemRule("first", []string{"sys-2"}, rules.CalcReduce{Expr: "count(members, .has.t) * 1.0"})
	r.drain() // the create's marks: no member holds a value yet
	if got := scalar(t, r.conn, `select missing::text from system_calc_rule_state where system_id = '`+r.ids["sys-2"]+`'`); got != `["room-temperature"]` {
		t.Fatalf("state missing %s, want room-temperature", got)
	}
	r.temp("m1", "", 20)
	r.drain()
	if got := r.systemOutput("sys-2"); got != "1 first 1 system" {
		t.Fatalf("sys-2 output %q, want 1 (one member with a value)", got)
	}
	if got := scalar(t, r.conn, `select skipped::text from system_calc_rule_state where system_id = '`+r.ids["sys-2"]+`'`); got != `[{"key": "room-temperature", "component": "`+r.ids["m2"]+`"}]` {
		t.Fatalf("state skipped %s, want m2 by id", got)
	}
}

// A system rule binds to a standard or a system that exists, a component
// rule takes no system point and a system rule no component one. Binding a
// rule marks every system it reaches, and a system named in a binding is held
// by its id.
func TestCalcSystemBinding(t *testing.T) {
	t.Parallel()
	r := newSystemRig(t)
	if _, err := r.gw.CreateCalcRule(r.ctx, "", storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "kinds", OwnerKind: rules.OwnerSystem,
		Inputs: []rules.CalcInput{{Alias: "t", Key: "room-temperature"}}, Reduce: rules.CalcReduce{Expr: "max(t)"}, OutputKey: "avg-temp"}, r.all); err != nil {
		t.Fatal(err)
	}
	// An unknown system is refused as not found, naming it (the error a
	// system outside the caller's read reads as too, as for an event rule).
	if _, err := r.gw.BindCalcRuleUnfit(r.ctx, rules.OwnerSystem, "kinds", storage.CalcRulePoint{System: "nowhere"}, storage.CalcRuleOverrides{}); !errors.Is(err, storage.ErrSystemNotFound) ||
		!strings.Contains(err.Error(), `"nowhere"`) {
		t.Errorf("binding at an unknown system: %v, want ErrSystemNotFound naming nowhere", err)
	}
	if _, err := r.gw.BindCalcRuleUnfit(r.ctx, rules.OwnerSystem, "kinds", storage.CalcRulePoint{Component: "m1"}, storage.CalcRuleOverrides{}); !errors.Is(err, storage.ErrCalcRuleBindingInvalid) {
		t.Errorf("a system rule at a component point: %v, want refused", err)
	}
	// A rule is found in its own tier's catalog only: the component tier
	// knows no rule named kinds, so binding it there, at a point that tier
	// takes, is a rule not found (not a binding of the system rule).
	if _, err := r.gw.BindCalcRuleUnfit(r.ctx, rules.OwnerComponent, "kinds", storage.CalcRulePoint{Component: "m1"}, storage.CalcRuleOverrides{}); !errors.Is(err, storage.ErrCalcRuleNotFound) {
		t.Errorf("a component-tier bind of a system rule's name: %v, want ErrCalcRuleNotFound", err)
	}
	if _, err := r.create(storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "bad", OwnerKind: rules.OwnerComponent,
		Inputs: []rules.CalcInput{{Alias: "t", Key: "room-temperature"}}, Reduce: rules.CalcReduce{Expr: "max(t)"}, OutputKey: "avg-temp"}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.gw.BindCalcRuleUnfit(r.ctx, rules.OwnerComponent, "bad", storage.CalcRulePoint{System: "sys-3"}, storage.CalcRuleOverrides{}); !errors.Is(err, storage.ErrCalcRuleBindingInvalid) {
		t.Errorf("a component rule at a system point: %v, want refused", err)
	}
	r.bindAt(rules.OwnerSystem, "kinds", storage.CalcRulePoint{System: "sys-1"}, storage.CalcRulePoint{System: "sys-2"})
	if n := count(t, r.conn, `select count(*) from system_calc_rule_pending`); n != 2 {
		t.Fatalf("%d system marks after the bindings, want 2 (sys-1 and sys-2)", n)
	}
	bs, err := r.gw.ListCalcRuleBindings(r.ctx, rules.OwnerSystem, "kinds", r.all)
	if err != nil || len(bs) != 2 {
		t.Fatalf("bindings %+v (%v), want two", bs, err)
	}
	for _, b := range bs {
		if b.Point != "system" || (b.PointID != r.ids["sys-1"] && b.PointID != r.ids["sys-2"]) {
			t.Fatalf("a binding by name stores the id: %+v", b)
		}
	}
}

// The sample write's probe for the calc rules reading its keys is an index
// probe of component_calc_rule_input by key id, on both lanes and for both owner kinds
// (#997, #1018): a batch no rule reads pays for nothing more, and a system
// rule adds no scan to it.
func TestCalcProbeUsesTheInputIndexes(t *testing.T) {
	t.Parallel()
	r := newEvalRig(t)
	if _, err := r.conn.Exec(r.ctx, "set enable_seqscan = off"); err != nil {
		t.Fatal(err)
	}
	sql, lanes, names := storage.ExportCalcProbeSQL([]string{"metric:room-temperature", "property:in-call"})
	rows, err := r.conn.Query(r.ctx, "explain "+sql, lanes, names, "")
	if err != nil {
		t.Fatal(err)
	}
	var plan string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		plan += line + "\n"
	}
	rows.Close()
	for _, idx := range []string{"calc_rule_input_metric_key", "calc_rule_input_property_key"} {
		if !strings.Contains(plan, idx) {
			t.Fatalf("the calc probe does not reach for %s:\n%s", idx, plan)
		}
	}
}

// A serve held mid-transaction does not hold up the delete of the binding that
// reaches its system, and the serve, rechecking the binding
// once it resumes, computes nothing there: no state and no output remain
// (review finding 1: a retype out of the rule's reach deadlocked against the
// held serve).
func TestCalcUnbindWhileServing(t *testing.T) {
	t.Parallel()
	r := newSystemRig(t)
	r.assign("sys-1", "left", "m1")
	r.temp("m1", "", 20)
	r.systemRule("kind-mean", []string{"sys-1", "sys-2"}, rules.CalcReduce{Expr: "avg(t)"})
	bindingAt := scalar(t, r.conn, `select b.id::text from system_calc_rule_binding b where b.system_id = '`+r.ids["sys-1"]+`'`)
	if _, err := r.conn.Exec(r.ctx, `delete from system_calc_rule_pending where system_id <> $1`, r.ids["sys-1"]); err != nil {
		t.Fatal(err)
	}
	taken, resume := make(chan struct{}), make(chan struct{})
	r.gw.SetCalcServeHook(func(stage string) error {
		if stage == "taken" {
			close(taken)
			<-resume
		}
		return nil
	})
	drained := make(chan error, 1)
	go func() { _, err := r.gw.DrainCalcPending(r.ctx, 1); drained <- err }()
	<-taken
	r.gw.SetCalcServeHook(nil)
	retyped := make(chan error, 1)
	go func() {
		retyped <- r.gw.DeleteCalcRuleBinding(r.ctx, "", rules.OwnerSystem, "kind-mean", bindingAt, r.all, r.all)
	}()
	select {
	case err := <-retyped:
		if err != nil {
			t.Fatalf("the binding delete: %v", err)
		}
	case <-time.After(10 * time.Second):
		close(resume)
		t.Fatal("the binding delete waited on the held serve")
	}
	close(resume)
	if err := <-drained; err != nil {
		t.Fatal(err)
	}
	r.drain()
	if got := r.systemOutput("sys-1"); got != "" {
		t.Fatalf("sys-1 got output %q after leaving the binding", got)
	}
	if n := count(t, r.conn, `select count(*) from system_calc_rule_state where system_id = '`+r.ids["sys-1"]+`'`); n != 0 {
		t.Fatalf("sys-1 kept %d state rows after leaving the binding", n)
	}
}

// A system whose last member leaves keeps its last calculated value (no
// tombstone sample), and its state says since when it has had no members.
func TestCalcSystemNoMembers(t *testing.T) {
	t.Parallel()
	r := newSystemRig(t)
	r.assign("sys-1", "left", "m1")
	r.temp("m1", "", 20)
	r.systemRule("kind-mean", []string{"sys-1"}, rules.CalcReduce{Expr: "avg(t)"})
	r.drain()
	if got := r.systemOutput("sys-1"); got != "20 kind-mean 1 system" {
		t.Fatalf("sys-1 output %q, want 20", got)
	}
	if err := r.gw.UnassignSlot(r.ctx, "", "sys-1", "left", "m1", r.all, r.all, r.all, r.all); err != nil {
		t.Fatal(err)
	}
	r.drain()
	if got := r.systemOutput("sys-1"); got != "20 kind-mean 1 system" {
		t.Fatalf("sys-1 output %q with no members, want the last value kept", got)
	}
	since := scalar(t, r.conn, `select coalesce(no_members_since::text, '') from system_calc_rule_state where system_id = '`+r.ids["sys-1"]+`'`)
	if since == "" {
		t.Fatal("the state does not say the system has no members")
	}
	// Still none on the next computation: the since stays.
	if _, err := r.conn.Exec(r.ctx, `insert into system_calc_rule_pending (rule_id, owner_kind, system_id) select id, 'system', $1::uuid from system_calc_rule`, r.ids["sys-1"]); err != nil {
		t.Fatal(err)
	}
	r.drain()
	if again := scalar(t, r.conn, `select no_members_since::text from system_calc_rule_state where system_id = '`+r.ids["sys-1"]+`'`); again != since {
		t.Fatalf("no_members_since moved from %s to %s", since, again)
	}
	r.assign("sys-1", "left", "m2")
	r.temp("m2", "", 30)
	r.drain()
	if got := scalar(t, r.conn, `select coalesce(no_members_since::text, 'null') from system_calc_rule_state where system_id = '`+r.ids["sys-1"]+`'`); got != "null" {
		t.Fatalf("no_members_since %s with a member back, want null", got)
	}
}

// An overriding reduce is an evaluation over members' keys, so writing one is
// reading them (#3256 review, one guard with system event rules' criteria): on
// a standard binding it reaches every member of every system built to the
// standard, so it takes an all-scope component read; on a system binding a
// component read over the members of the slots it reads, which for a reduce
// is every slot (its inputs are every member's).
func TestAnOverridingReduceIsHeldToTheMembersItReads(t *testing.T) {
	t.Parallel()
	r := newSystemRig(t)
	if err := r.gw.UpsertStandard(r.ctx, storage.Standard{Name: "reduce-std"}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.gw.SetSystemSlot(r.ctx, "", "standard", "reduce-std", storage.SystemSlotSpec{Name: "seat", Quorum: 1, Impact: "none"}); err != nil {
		t.Fatal(err)
	}
	std := "reduce-std"
	if _, err := r.gw.CreateSystem(r.ctx, "", storage.SystemSpec{Name: "sys-std", StandardID: &std}, r.all, r.all, r.all); err != nil {
		t.Fatal(err)
	}
	r.assign("sys-std", "seat", "m3")
	r.assign("sys-1", "left", "m1")
	r.assign("sys-1", "right", "m2")
	if _, err := r.gw.CreateCalcRule(r.ctx, "", storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "held-mean", OwnerKind: rules.OwnerSystem,
		Inputs: []rules.CalcInput{{Alias: "t", Key: "room-temperature"}}, Reduce: rules.CalcReduce{Expr: "avg(t)"}, OutputKey: "avg-temp"}, r.all); err != nil {
		t.Fatal(err)
	}
	over := storage.CalcRuleOverrides{Reduce: &rules.CalcReduce{Expr: "max(t)"}}
	bind := func(pt storage.CalcRulePoint, compRead scope.Set) error {
		_, err := r.gw.CreateCalcRuleBinding(r.ctx, "", rules.OwnerSystem, "held-mean",
			storage.CalcRuleBindingSpec{CalcRulePoint: pt, Overrides: over, VariableRead: r.all}, r.all, r.all, compRead)
		return err
	}
	if err := bind(storage.CalcRulePoint{Standard: "reduce-std"}, self(r.ids["m3"])); !errors.Is(err, storage.ErrCalcRuleReduceForbidden) {
		t.Errorf("a standard binding's reduce with a scoped component read = %v, want forbidden", err)
	}
	if err := bind(storage.CalcRulePoint{System: "sys-1"}, self(r.ids["m1"])); !errors.Is(err, storage.ErrCalcRuleReduceForbidden) {
		t.Errorf("a system binding's reduce with a member outside the component read = %v, want forbidden", err)
	}
	if err := bind(storage.CalcRulePoint{System: "sys-1"}, self(r.ids["m1"], r.ids["m2"])); err != nil {
		t.Errorf("a system binding's reduce over members the caller reads = %v, want allowed", err)
	}
	if err := bind(storage.CalcRulePoint{Standard: "reduce-std"}, r.all); err != nil {
		t.Errorf("a standard binding's reduce with an all-scope component read = %v, want allowed", err)
	}
}

// A serve that read the bindings reaching its owner before an unbind
// committed writes nothing there after it (#3256 review): the unbind settled
// the owner (its state and fold hours gone), so the serve's state and output
// writes re-check that a binding still reaches the owner, in the statement
// that writes, and write nothing for an owner no binding reaches.
func TestCalcUnbindAfterTheServeReadItsBindings(t *testing.T) {
	t.Parallel()
	r := newSystemRig(t)
	r.assign("sys-1", "left", "m1")
	r.temp("m1", "", 20)
	r.systemRule("kind-mean", []string{"sys-1"}, rules.CalcReduce{Expr: "avg(t)"})
	bindingAt := scalar(t, r.conn, `select b.id::text from system_calc_rule_binding b where b.system_id = '`+r.ids["sys-1"]+`'`)
	read, resume := make(chan struct{}), make(chan struct{})
	r.gw.SetCalcServeHook(func(stage string) error {
		if stage == "levels" {
			close(read)
			<-resume
		}
		return nil
	})
	drained := make(chan error, 1)
	go func() { _, err := r.gw.DrainCalcPending(r.ctx, 1); drained <- err }()
	select {
	case <-read:
	case <-time.After(10 * time.Second):
		t.Fatal("the serve has no stage after it reads the bindings")
	}
	r.gw.SetCalcServeHook(nil)
	if err := r.gw.DeleteCalcRuleBinding(r.ctx, "", rules.OwnerSystem, "kind-mean", bindingAt, r.all, r.all); err != nil {
		close(resume)
		t.Fatalf("the binding delete: %v", err)
	}
	close(resume)
	if err := <-drained; err != nil {
		t.Fatal(err)
	}
	if got := r.systemOutput("sys-1"); got != "" {
		t.Fatalf("sys-1 got output %q from a serve that lost its binding", got)
	}
	if n := count(t, r.conn, `select count(*) from system_calc_rule_state where system_id = '`+r.ids["sys-1"]+`'`); n != 0 {
		t.Fatalf("sys-1 holds %d state rows from a serve that lost its binding", n)
	}
}
