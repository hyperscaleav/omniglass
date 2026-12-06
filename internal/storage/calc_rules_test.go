package storage_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/collection/probekeys"
	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

type calcRig struct {
	t    *testing.T
	ctx  context.Context
	gw   *storage.PG
	conn *pgx.Conn
	all  scope.Set
	dsn  string
}

func newCalcRig(t *testing.T) *calcRig { return newCalcRigAt(t, time.Time{}) }

// newCalcRigAt is newCalcRig with the database's clock stopped at at (a zero
// at leaves it running), so a test reads "now" from the clock it is given.
func newCalcRigAt(t *testing.T, at time.Time) *calcRig {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	if !at.IsZero() {
		storagetest.StopClock(t, dsn, at)
	}
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(ctx) })
	r := &calcRig{t: t, ctx: ctx, gw: gw, conn: conn, all: scope.Set{All: true}, dsn: dsn}
	// Keys no collection writes, for the rules to derive.
	for _, m := range []string{"avg-temp", "temp-sum", "temp-twice"} {
		if _, err := gw.CreateMetricType(ctx, "", storage.MetricTypeSpec{Name: m, DataType: "float"}); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []string{"busy-flag", "in-call"} {
		if _, err := gw.CreatePropertyType(ctx, "", storage.PropertyTypeSpec{Name: p, DataType: "bool"}); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

// create makes a rule and binds it where an empty selector reached before
// bindings (#3256): every product for a component rule, every standard and
// every standard-less system for a system rule. Only what exists now is bound:
// a product, standard or standard-less system made later needs rebind.
func (r *calcRig) create(spec storage.CalcRuleSpec) (*storage.CalcRule, error) {
	rule, err := r.gw.CreateCalcRule(r.ctx, "", spec, r.all)
	if err != nil {
		return nil, err
	}
	if err := r.gw.BindCalcRuleEverywhere(r.ctx, spec.OwnerKind, rule.Name); err != nil {
		return rule, err
	}
	return rule, nil
}

// rebind binds a rule again where it is not yet, after a product, standard or
// standard-less system came to be.
func (r *calcRig) rebind(kind, rule string) {
	r.t.Helper()
	if err := r.gw.BindCalcRuleEverywhere(r.ctx, kind, rule); err != nil {
		r.t.Fatal(err)
	}
}

// createAt makes a rule bound only at the given points (a component or a
// product for a component rule; a system or a standard for a system rule).
func (r *calcRig) createAt(spec storage.CalcRuleSpec, pts ...storage.CalcRulePoint) (*storage.CalcRule, error) {
	rule, err := r.gw.CreateCalcRule(r.ctx, "", spec, r.all)
	if err != nil {
		return nil, err
	}
	for _, pt := range pts {
		if _, err := r.gw.BindCalcRuleUnfit(r.ctx, spec.OwnerKind, rule.Name, pt, storage.CalcRuleOverrides{}); err != nil {
			return rule, err
		}
	}
	return rule, nil
}

// bindAt binds an existing rule at points.
func (r *calcRig) bindAt(kind, rule string, pts ...storage.CalcRulePoint) {
	r.t.Helper()
	for _, pt := range pts {
		if _, err := r.gw.BindCalcRuleUnfit(r.ctx, kind, rule, pt, storage.CalcRuleOverrides{}); err != nil {
			r.t.Fatal(err)
		}
	}
}

func avgSpec(name string) storage.CalcRuleSpec {
	return storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: name, OwnerKind: rules.OwnerComponent,
		Inputs: []rules.CalcInput{{Alias: "t", Key: "room-temperature"}}, Reduce: rules.CalcReduce{Expr: "avg(t)"}, OutputKey: "avg-temp"}
}

// TestCalcRules proves a calc rule is authored config the gateway keeps
// honest (#995): its inputs read registered keys under bindable names, its
// reduce compiles against them and yields the output key's type, its output
// key is referenced by id on its lane, a write bumps its version and is
// audited, and rules read like a catalog, written only on an all-scope grant.
func TestCalcRules(t *testing.T) {
	t.Parallel()
	r := newCalcRig(t)
	got, err := r.create(avgSpec("temp-mean"))
	if err != nil {
		t.Fatal(err)
	}
	if got.ID == "" || got.OutputLane != rules.LaneMetric || got.OutputKey != "avg-temp" || got.Version != 1 || !got.Enabled ||
		got.Official || got.OwnerKind != "component" || got.Reduce.Expr != "avg(t)" || len(got.Inputs) != 1 {
		t.Fatalf("created %+v, want an enabled component rule writing avg-temp on the metric lane", got)
	}
	if n := count(t, r.conn, `select count(*) from component_calc_rule c join metric_type m on m.id = c.output_metric_type_id
		where c.id = '`+got.ID+`' and m.name = 'avg-temp' and c.output_property_type_id is null`); n != 1 {
		t.Fatal("the output key is not held by the metric type's id")
	}
	if n := count(t, r.conn, `select count(*) from audit_log where resource = 'component_calc_rule' and verb = 'create' and resource_id = '`+got.ID+`'`); n != 1 {
		t.Fatalf("%d create audit rows, want 1", n)
	}
	for _, ref := range []string{"temp-mean", got.ID} {
		if g, err := r.gw.GetCalcRule(r.ctx, rules.OwnerComponent, ref); err != nil || g.ID != got.ID {
			t.Errorf("get %q: %+v (%v)", ref, g, err)
		}
	}
	if _, err := r.gw.GetCalcRule(r.ctx, rules.OwnerComponent, "nobody"); !errors.Is(err, storage.ErrCalcRuleNotFound) {
		t.Errorf("an unknown rule: %v", err)
	}

	// A cross-key component expression writing a bool property.
	inUse, err := r.create(storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "in-use", OwnerKind: rules.OwnerComponent,
		Inputs: []rules.CalcInput{{Alias: "input", Key: "video-input"}, {Alias: "call", Key: "in-call"}},
		Reduce: rules.CalcReduce{Expr: `any(call) || majority(input) != "hdmi1"`}, OutputKey: "busy-flag"})
	if err != nil {
		t.Fatal(err)
	}
	if inUse.OutputLane != rules.LaneProperty || inUse.Reduce.Expr == "" {
		t.Fatalf("created %+v, want a property-lane expression rule", inUse)
	}

	// A system rule averages its members' values.
	if _, err := r.create(storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "sys-avg", OwnerKind: rules.OwnerSystem,
		Inputs: []rules.CalcInput{{Alias: "temps", Key: "room-temperature"}}, Reduce: rules.CalcReduce{Expr: "len(members) > 0 ? members[0].value.temps : 0.0"},
		OutputKey: "temp-twice"}); err != nil {
		t.Fatalf("a system rule: %v", err)
	}

	list, err := r.gw.ListCalcRules(r.ctx, rules.OwnerComponent)
	if err != nil || len(list) != 2 || list[0].Name != "in-use" || list[1].Name != "temp-mean" {
		t.Fatalf("list %+v (%v), want the two component rules by name", list, err)
	}
	if sys, err := r.gw.ListCalcRules(r.ctx, rules.OwnerSystem); err != nil || len(sys) != 1 || sys[0].Name != "sys-avg" {
		t.Fatalf("system list %+v (%v), want the one system rule", sys, err)
	}

	for name, tc := range map[string]struct {
		spec  storage.CalcRuleSpec
		field string
	}{
		"unknown input key": {storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "x1", OwnerKind: "component", Inputs: []rules.CalcInput{{Alias: "a", Key: "no-such-key"}},
			Reduce: rules.CalcReduce{Expr: "1.0"}, OutputKey: "temp-sum"}, "inputs[0].key"},
		"bad as": {storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "x2", OwnerKind: "component", Inputs: []rules.CalcInput{{Alias: "in-call", Key: "in-call"}},
			Reduce: rules.CalcReduce{Expr: "true"}, OutputKey: "busy-flag"}, "inputs[0].alias"},
		"reduce does not compile": {storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "x3", OwnerKind: "component", Inputs: []rules.CalcInput{{Alias: "a", Key: "room-temperature"}},
			Reduce: rules.CalcReduce{Expr: "max(a) + nope"}, OutputKey: "temp-sum"}, "reduce.expr"},
		"result is not the output's type": {storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "x4", OwnerKind: "component", Inputs: []rules.CalcInput{{Alias: "a", Key: "room-temperature"}},
			Reduce: rules.CalcReduce{Expr: "max(a) > 1"}, OutputKey: "temp-sum"}, "reduce.expr"},
		"a result of the output's other type": {storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "x5", OwnerKind: "component", Inputs: []rules.CalcInput{{Alias: "a", Key: "room-temperature"}},
			Reduce: rules.CalcReduce{Expr: "avg(a)"}, OutputKey: "busy-flag"}, "reduce.expr"},
		"unknown output": {storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "x6", OwnerKind: "component", Inputs: []rules.CalcInput{{Alias: "a", Key: "room-temperature"}},
			Reduce: rules.CalcReduce{Expr: "avg(a)"}, OutputKey: "no-such-key"}, "output_key"},
		"health as input": {storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "x7", OwnerKind: "component", Inputs: []rules.CalcInput{{Alias: "h", Key: "health"}},
			Reduce: rules.CalcReduce{Expr: `majority(h) == "outage"`}, OutputKey: "busy-flag"}, "inputs[0].key"},
		"health as output": {storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "x8", OwnerKind: "component", Inputs: []rules.CalcInput{{Alias: "a", Key: "video-input"}},
			Reduce: rules.CalcReduce{Expr: "majority(a)"}, OutputKey: "health"}, "output_key"},
		"output a driver emits": {storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "x9", OwnerKind: "component", Inputs: []rules.CalcInput{{Alias: "a", Key: "room-temperature"}},
			Reduce: rules.CalcReduce{Expr: "max(a)"}, OutputKey: "uptime"}, "output_key"},
		"bad owner": {storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "x12", OwnerKind: "location", Inputs: []rules.CalcInput{{Alias: "a", Key: "room-temperature"}},
			Reduce: rules.CalcReduce{Expr: "max(a)"}, OutputKey: "temp-sum"}, "owner_kind"},
		"bad name": {storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "Bad Name", OwnerKind: "component", Inputs: []rules.CalcInput{{Alias: "a", Key: "room-temperature"}},
			Reduce: rules.CalcReduce{Expr: "max(a)"}, OutputKey: "temp-sum"}, ""},
	} {
		_, err := r.create(tc.spec)
		if !errors.Is(err, storage.ErrCalcRuleInvalid) {
			t.Errorf("%s: err %v, want ErrCalcRuleInvalid", name, err)
			continue
		}
		var ce *rules.CalcError
		if tc.field != "" && (!errors.As(err, &ce) || ce.Field != tc.field) {
			t.Errorf("%s: %v, want a fault on %s", name, err, tc.field)
		}
	}
	taken, disabled := avgSpec("temp-mean"), false
	taken.Enabled = &disabled
	if _, err := r.create(taken); !errors.Is(err, storage.ErrCalcRuleExists) {
		t.Errorf("a taken name: %v, want ErrCalcRuleExists", err)
	}
	// The driver refusal names the driver that declares the key.
	_, err = r.create(storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "x13", OwnerKind: "component", Inputs: []rules.CalcInput{{Alias: "a", Key: "room-temperature"}},
		Reduce: rules.CalcReduce{Expr: "max(a)"}, OutputKey: "uptime"})
	if err == nil || !strings.Contains(err.Error(), "driver") {
		t.Errorf("an output a driver emits: %v, want a refusal naming the driver", err)
	}

	// A bounded grant writes nothing.
	bounded := scope.Set{}
	if _, err := r.gw.CreateCalcRule(r.ctx, "", avgSpec("other"), bounded); !errors.Is(err, storage.ErrCalcRuleForbidden) {
		t.Errorf("a bounded create: %v, want forbidden", err)
	}
	if _, err := r.gw.UpdateCalcRule(r.ctx, "", rules.OwnerComponent, "temp-mean", storage.CalcRulePatch{}, bounded); !errors.Is(err, storage.ErrCalcRuleForbidden) {
		t.Errorf("a bounded update: %v, want forbidden", err)
	}
	if _, err := r.gw.RenameCalcRule(r.ctx, "", rules.OwnerComponent, "temp-mean", "x", bounded); !errors.Is(err, storage.ErrCalcRuleForbidden) {
		t.Errorf("a bounded rename: %v, want forbidden", err)
	}
	if err := r.gw.DeleteCalcRule(r.ctx, "", rules.OwnerComponent, "temp-mean", bounded); !errors.Is(err, storage.ErrCalcRuleForbidden) {
		t.Errorf("a bounded delete: %v, want forbidden", err)
	}

	// An update bumps the version and is audited; one that changes nothing
	// writes nothing.
	label := "Room average"
	up, err := r.gw.UpdateCalcRule(r.ctx, "", rules.OwnerComponent, "temp-mean", storage.CalcRulePatch{ComponentRead: scope.Set{All: true}, Label: &label}, r.all)
	if err != nil || up.Version != 2 || up.Label != label {
		t.Fatalf("update %+v (%v), want version 2", up, err)
	}
	same, err := r.gw.UpdateCalcRule(r.ctx, "", rules.OwnerComponent, "temp-mean", storage.CalcRulePatch{ComponentRead: scope.Set{All: true}, Label: &label}, r.all)
	if err != nil || same.Version != 2 {
		t.Fatalf("a no-op update %+v (%v), want version 2 kept", same, err)
	}
	reducer := rules.CalcReduce{Expr: "max(t)"}
	if up, err = r.gw.UpdateCalcRule(r.ctx, "", rules.OwnerComponent, "temp-mean", storage.CalcRulePatch{ComponentRead: scope.Set{All: true}, Reduce: &reducer}, r.all); err != nil || up.Version != 3 || up.Reduce.Expr != "max(t)" {
		t.Fatalf("a reduce update %+v (%v)", up, err)
	}
	bad := rules.CalcReduce{Expr: "max(t) + nope"}
	if _, err := r.gw.UpdateCalcRule(r.ctx, "", rules.OwnerComponent, "temp-mean", storage.CalcRulePatch{ComponentRead: scope.Set{All: true}, Reduce: &bad}, r.all); !errors.Is(err, storage.ErrCalcRuleInvalid) {
		t.Errorf("a bad reduce update: %v", err)
	}
	if n := count(t, r.conn, `select count(*) from audit_log where resource = 'component_calc_rule' and verb = 'update' and resource_id = '`+got.ID+`'`); n != 2 {
		t.Errorf("%d update audit rows, want 2", n)
	}

	// An official rule is read-only.
	if _, err := r.conn.Exec(r.ctx, `update system_calc_rule set official = true where name = 'sys-avg'`); err != nil {
		t.Fatal(err)
	}
	if _, err := r.gw.UpdateCalcRule(r.ctx, "", rules.OwnerSystem, "sys-avg", storage.CalcRulePatch{ComponentRead: scope.Set{All: true}, Label: &label}, r.all); !errors.Is(err, storage.ErrCalcRuleOfficial) {
		t.Errorf("an official update: %v", err)
	}
	if err := r.gw.DeleteCalcRule(r.ctx, "", rules.OwnerSystem, "sys-avg", r.all); !errors.Is(err, storage.ErrCalcRuleOfficial) {
		t.Errorf("an official delete: %v", err)
	}

	// The output key a rule writes cannot be deleted from its catalog.
	if _, err := r.conn.Exec(r.ctx, `delete from metric_type where name = 'avg-temp'`); err == nil {
		t.Error("the output key a rule writes was deleted")
	}

	if err := r.gw.DeleteCalcRule(r.ctx, "", rules.OwnerComponent, "in-use", r.all); err != nil {
		t.Fatal(err)
	}
	if _, err := r.gw.GetCalcRule(r.ctx, rules.OwnerComponent, "in-use"); !errors.Is(err, storage.ErrCalcRuleNotFound) {
		t.Errorf("a deleted rule: %v", err)
	}
	if n := count(t, r.conn, `select count(*) from audit_log where resource = 'component_calc_rule' and verb = 'delete' and resource_id = '`+inUse.ID+`'`); n != 1 {
		t.Errorf("%d delete audit rows, want 1", n)
	}
}

// An output key a collection writes is refused, judged from declarations: a
// driver's declared emits (TestCalcRules: uptime) and the native probes'
// keys (probekeys). An observed sample is no declaration: a hand-posted or
// simulated one leaves the key free.
func TestCalcRuleOutputCollected(t *testing.T) {
	t.Parallel()
	r := newCalcRig(t)
	for _, key := range probekeys.Native() {
		if key == probekeys.CollectionFailed {
			continue // an event: no calc rule outputs one
		}
		lane, _, err := r.gw.SampleKeyType(r.ctx, key)
		if err != nil || lane == "" {
			t.Fatalf("native probe key %s is not a registered property or metric (%v)", key, err)
		}
	}
	_, err := r.create(storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "probe-out", OwnerKind: "component", Inputs: []rules.CalcInput{{Alias: "a", Key: "room-temperature"}},
		Reduce: rules.CalcReduce{Expr: "max(a)"}, OutputKey: probekeys.ICMPRTTAvg})
	var ce *rules.CalcError
	if !errors.Is(err, storage.ErrCalcRuleInvalid) || !errors.As(err, &ce) || ce.Field != "output_key" || !strings.Contains(err.Error(), "probe") {
		t.Fatalf("a native probe's key as output: %v, want refused on output_key naming the probe", err)
	}
	c, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: "probe-target"}, r.all, r.all, r.all, r.all, r.all)
	if err != nil {
		t.Fatal(err)
	}
	if err := insertMetrics(r.ctx, r.gw, []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: c.ID, Key: "avg-temp",
		Value: 21, Source: "hand", TS: time.Now()}}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.create(avgSpec("after-sample")); err != nil {
		t.Fatalf("an output with a hand-posted sample: %v, want it accepted", err)
	}
}

// One enabled rule writes an output key on an owner: a second enabled writer
// is refused where its bindings reach an owner the first reaches (#3256: the
// refusal moves from the create to the binding), a disabled one is accepted,
// and enabling it is checked.
func TestCalcRuleOneWriter(t *testing.T) {
	t.Parallel()
	r := newCalcRig(t)
	if _, err := r.create(avgSpec("temp-mean")); err != nil {
		t.Fatal(err)
	}
	second := storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "temp-high", OwnerKind: rules.OwnerComponent,
		Inputs: []rules.CalcInput{{Alias: "t", Key: "room-temperature"}}, Reduce: rules.CalcReduce{Expr: "max(t)"}, OutputKey: "avg-temp"}
	if _, err := r.gw.CreateCalcRule(r.ctx, "", second, r.all); err != nil {
		t.Fatalf("an unbound second writer: %v, want accepted (it computes nowhere)", err)
	}
	err := r.gw.BindCalcRuleEverywhere(r.ctx, rules.OwnerComponent, "temp-high")
	var ce *rules.CalcError
	if !errors.Is(err, storage.ErrCalcRuleInvalid) || !errors.As(err, &ce) || ce.Field != "output_key" || !strings.Contains(err.Error(), "temp-mean") {
		t.Fatalf("binding a second writer: %v, want refused on output_key naming temp-mean", err)
	}
	off, on := false, true
	if _, err := r.gw.UpdateCalcRule(r.ctx, "", rules.OwnerComponent, "temp-high", storage.CalcRulePatch{ComponentRead: scope.Set{All: true}, Enabled: &off}, r.all); err != nil {
		t.Fatal(err)
	}
	if err := r.gw.BindCalcRuleEverywhere(r.ctx, rules.OwnerComponent, "temp-high"); err != nil {
		t.Fatalf("binding a disabled second writer: %v", err)
	}
	if _, err := r.gw.UpdateCalcRule(r.ctx, "", rules.OwnerComponent, "temp-high", storage.CalcRulePatch{ComponentRead: scope.Set{All: true}, Enabled: &on}, r.all); !errors.Is(err, storage.ErrCalcRuleInvalid) ||
		!strings.Contains(err.Error(), "temp-mean") {
		t.Fatalf("enabling the second writer: %v", err)
	}
	if _, err := r.gw.UpdateCalcRule(r.ctx, "", rules.OwnerComponent, "temp-mean", storage.CalcRulePatch{ComponentRead: scope.Set{All: true}, Enabled: &off}, r.all); err != nil {
		t.Fatal(err)
	}
	if _, err := r.gw.UpdateCalcRule(r.ctx, "", rules.OwnerComponent, "temp-high", storage.CalcRulePatch{ComponentRead: scope.Set{All: true}, Enabled: &on}, r.all); err != nil {
		t.Fatalf("enabling once the first is disabled: %v", err)
	}
	// Moving a rule onto a written key is the same refusal.
	other := "temp-twice"
	if _, err := r.create(storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "twice", OwnerKind: "component", Inputs: []rules.CalcInput{{Alias: "t", Key: "room-temperature"}},
		Reduce: rules.CalcReduce{Expr: "max(t) * 2"}, OutputKey: other}); err != nil {
		t.Fatal(err)
	}
	taken := "avg-temp"
	if _, err := r.gw.UpdateCalcRule(r.ctx, "", rules.OwnerComponent, "twice", storage.CalcRulePatch{ComponentRead: scope.Set{All: true}, OutputKey: &taken}, r.all); !errors.Is(err, storage.ErrCalcRuleInvalid) {
		t.Fatalf("moving onto a written key: %v", err)
	}
}

// Deleting a property or metric type an enabled or disabled calc rule writes
// is refused naming the rule, on both lanes.
func TestCalcRuleOutputTypeDelete(t *testing.T) {
	t.Parallel()
	r := newCalcRig(t)
	if _, err := r.create(avgSpec("temp-mean")); err != nil {
		t.Fatal(err)
	}
	if _, err := r.create(storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "busy", OwnerKind: "component", Inputs: []rules.CalcInput{{Alias: "c", Key: "in-call"}},
		Reduce: rules.CalcReduce{Expr: "any(c)"}, OutputKey: "busy-flag"}); err != nil {
		t.Fatal(err)
	}
	var inUse *storage.CalcOutputInUseError
	err := r.gw.DeleteMetricType(r.ctx, "", "avg-temp")
	if !errors.As(err, &inUse) || !errors.Is(err, storage.ErrKeyWrittenByCalcRule) || len(inUse.Rules) != 1 || inUse.Rules[0] != "temp-mean" {
		t.Fatalf("deleting a written metric type: %v, want refused naming temp-mean", err)
	}
	err = r.gw.DeletePropertyType(r.ctx, "", "busy-flag")
	if !errors.As(err, &inUse) || inUse.Rules[0] != "busy" {
		t.Fatalf("deleting a written property type: %v, want refused naming busy", err)
	}
	if err := r.gw.DeleteMetricType(r.ctx, "", "temp-sum"); err != nil {
		t.Fatalf("deleting an unwritten type: %v", err)
	}
}

// A stored rule whose reduce no longer compiles (an input key deleted, a
// row written outside the gateway) carries calc_error on every read, with
// its line and column when the expression is what failed; it can still be
// disabled, but enabling it again is refused until it compiles.
func TestCalcRuleCalcError(t *testing.T) {
	t.Parallel()
	r := newCalcRig(t)
	got, err := r.create(storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "busy", OwnerKind: "component", Inputs: []rules.CalcInput{{Alias: "c", Key: "in-call"}},
		Reduce: rules.CalcReduce{Expr: "any(c)"}, OutputKey: "busy-flag"})
	if err != nil {
		t.Fatal(err)
	}
	if got.CalcError != nil {
		t.Fatalf("a compiling rule carries %+v", got.CalcError)
	}
	if _, err := r.conn.Exec(r.ctx, `update component_calc_rule set reduce = '{"expr": "any(c) &&\n nope"}', version = version + 1 where id = $1`, got.ID); err != nil {
		t.Fatal(err)
	}
	g, err := r.gw.GetCalcRule(r.ctx, rules.OwnerComponent, "busy")
	if err != nil || g.CalcError == nil || g.CalcError.Field != "reduce.expr" || g.CalcError.Line != 2 || g.CalcError.Message == "" {
		t.Fatalf("a broken reduce reads %+v (%v), want calc_error at reduce.expr line 2", g, err)
	}
	list, err := r.gw.ListCalcRules(r.ctx, rules.OwnerComponent)
	if err != nil || len(list) != 1 || list[0].CalcError == nil {
		t.Fatalf("the list %+v (%v), want the rule's calc_error", list, err)
	}
	off, on := false, true
	if _, err := r.gw.UpdateCalcRule(r.ctx, "", rules.OwnerComponent, "busy", storage.CalcRulePatch{ComponentRead: scope.Set{All: true}, Enabled: &off}, r.all); err != nil {
		t.Fatalf("disabling a broken rule: %v", err)
	}
	if _, err := r.gw.UpdateCalcRule(r.ctx, "", rules.OwnerComponent, "busy", storage.CalcRulePatch{ComponentRead: scope.Set{All: true}, Enabled: &on}, r.all); !errors.Is(err, storage.ErrCalcRuleInvalid) {
		t.Fatalf("enabling a broken rule: %v, want refused", err)
	}
	fixed := rules.CalcReduce{Expr: "!any(c)"}
	if _, err := r.gw.UpdateCalcRule(r.ctx, "", rules.OwnerComponent, "busy", storage.CalcRulePatch{ComponentRead: scope.Set{All: true}, Reduce: &fixed, Enabled: &on}, r.all); err != nil {
		t.Fatalf("enabling with a fixed reduce: %v", err)
	}
	// An input key cannot be deleted under the rule (#1018: it is held by
	// id), and the refusal names the rule.
	var inUse *storage.CalcOutputInUseError
	if err := r.gw.DeletePropertyType(r.ctx, "", "in-call"); !errors.As(err, &inUse) || !inUse.Reads ||
		!errors.Is(err, storage.ErrKeyReadByCalcRule) || len(inUse.Rules) != 1 || inUse.Rules[0] != "busy" {
		t.Fatalf("deleting a read key: %v, want refused naming busy", err)
	}
	// An input key retyped under the rule leaves a reduce that no longer
	// compiles: any over text.
	if _, err := r.conn.Exec(r.ctx, `update property_type set data_type = 'string' where name = 'in-call'`); err != nil {
		t.Fatal(err)
	}
	g, err = r.gw.GetCalcRule(r.ctx, rules.OwnerComponent, "busy")
	if err != nil || g.CalcError == nil || g.CalcError.Field != "reduce.expr" || g.CalcError.Column != 6 {
		t.Fatalf("a retyped input key reads %+v (%v), want calc_error on reduce.expr at its argument", g, err)
	}
}

// The graph from input keys to output keys across every enabled rule stays
// acyclic: a rule closing a loop is refused naming the chain, a disabled rule
// is outside the graph until it is enabled, and an update is judged against
// the graph without its own stored version.
func TestCalcRuleCycle(t *testing.T) {
	t.Parallel()
	r := newCalcRig(t)
	if _, err := r.create(avgSpec("temp-mean")); err != nil { // room-temperature -> avg-temp
		t.Fatal(err)
	}
	if _, err := r.create(storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "doubled", OwnerKind: "component", // avg-temp -> temp-twice
		Inputs: []rules.CalcInput{{Alias: "a", Key: "avg-temp"}}, Reduce: rules.CalcReduce{Expr: "max(a) * 2"}, OutputKey: "temp-twice"}); err != nil {
		t.Fatal(err)
	}
	closing := storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "closing", OwnerKind: "component", // temp-twice -> avg-temp: a loop
		Inputs: []rules.CalcInput{{Alias: "a", Key: "temp-twice"}}, Reduce: rules.CalcReduce{Expr: "max(a) / 2"}, OutputKey: "avg-temp"}
	_, err := r.create(closing)
	if !errors.Is(err, storage.ErrCalcRuleInvalid) || !errors.Is(err, rules.ErrCalcCycle) {
		t.Fatalf("a closing rule: %v, want a cycle refusal", err)
	}
	var cyc *storage.CalcCycleError
	if !errors.As(err, &cyc) || cyc.Cycle.String() != "temp-twice -> avg-temp -> temp-twice" ||
		!strings.Contains(err.Error(), "temp-twice -> avg-temp -> temp-twice") {
		t.Fatalf("the refusal %v, want the chain temp-twice -> avg-temp -> temp-twice", err)
	}
	off := false
	closing.Enabled = &off
	if _, err := r.create(closing); err != nil {
		t.Fatalf("a disabled closing rule is outside the graph: %v", err)
	}
	on := true
	if _, err := r.gw.UpdateCalcRule(r.ctx, "", rules.OwnerComponent, "closing", storage.CalcRulePatch{ComponentRead: scope.Set{All: true}, Enabled: &on}, r.all); !errors.Is(err, rules.ErrCalcCycle) {
		t.Fatalf("enabling the closing rule: %v, want a cycle refusal", err)
	}
	// Repointing doubled away from avg-temp opens the loop, and closing may
	// then be enabled. The products it is bound to report the new input, as
	// an inputs edit must fit every binding (#3329).
	mustExec(t, r.conn, `insert into product_metric (product_id, metric_type_id)
		select p.id, m.id from product p, metric_type m where m.name = 'room-temperature'
		on conflict do nothing`)
	inputs := []rules.CalcInput{{Alias: "a", Key: "room-temperature"}}
	if _, err := r.gw.UpdateCalcRule(r.ctx, "", rules.OwnerComponent, "doubled", storage.CalcRulePatch{ComponentRead: scope.Set{All: true}, Inputs: &inputs}, r.all); err != nil {
		t.Fatal(err)
	}
	// With the loop open, closing is refused only as avg-temp's second writer.
	if _, err := r.gw.UpdateCalcRule(r.ctx, "", rules.OwnerComponent, "closing", storage.CalcRulePatch{ComponentRead: scope.Set{All: true}, Enabled: &on}, r.all); errors.Is(err, rules.ErrCalcCycle) ||
		!strings.Contains(err.Error(), "temp-mean") {
		t.Fatalf("enabling once the loop is open: %v, want only the second-writer refusal", err)
	}
	// A rule reading its own output is the shortest loop.
	_, err = r.create(storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "self", OwnerKind: "component", Inputs: []rules.CalcInput{{Alias: "s", Key: "temp-sum"}},
		Reduce: rules.CalcReduce{Expr: "max(s) + 1"}, OutputKey: "temp-sum"})
	if !errors.As(err, &cyc) || cyc.Cycle.String() != "temp-sum -> temp-sum" {
		t.Fatalf("a self loop: %v", err)
	}
}

// A calc rule's name is renameable (ADR-0062, ADR-0076): the rule keeps its
// uuid and version, the old name stops resolving, the rename is audited on
// the uuid, and the cycle graph (keyed by rule) still knows it.
func TestCalcRuleRename(t *testing.T) {
	t.Parallel()
	r := newCalcRig(t)
	got, err := r.create(avgSpec("before"))
	if err != nil {
		t.Fatal(err)
	}
	renamed, err := r.gw.RenameCalcRule(r.ctx, "", rules.OwnerComponent, "before", "after", r.all)
	if err != nil || renamed.ID != got.ID || renamed.Name != "after" || renamed.Version != got.Version {
		t.Fatalf("renamed %+v (%v), want the same id and version under the new name", renamed, err)
	}
	if _, err := r.gw.GetCalcRule(r.ctx, rules.OwnerComponent, "before"); !errors.Is(err, storage.ErrCalcRuleNotFound) {
		t.Errorf("the old name: %v", err)
	}
	if n := count(t, r.conn, `select count(*) from audit_log where resource = 'component_calc_rule' and verb = 'rename' and resource_id = '`+got.ID+`'
		and old->>'Name' = 'before' and new->>'Name' = 'after'`); n != 1 {
		t.Errorf("%d rename audit rows, want 1", n)
	}
	off := false
	other := avgSpec("other")
	other.Enabled = &off
	if _, err := r.create(other); err != nil {
		t.Fatal(err)
	}
	// A rename to the rule's own name changes nothing and writes no audit row.
	same, err := r.gw.RenameCalcRule(r.ctx, "", rules.OwnerComponent, "after", "after", r.all)
	if err != nil || same.ID != got.ID {
		t.Fatalf("a rename to the same name: %+v (%v)", same, err)
	}
	if n := count(t, r.conn, `select count(*) from audit_log where resource = 'component_calc_rule' and verb = 'rename' and resource_id = '`+got.ID+`'`); n != 1 {
		t.Errorf("%d rename audit rows after a same-name rename, want 1", n)
	}
	if _, err := r.gw.RenameCalcRule(r.ctx, "", rules.OwnerComponent, "after", "other", r.all); !errors.Is(err, storage.ErrCalcRuleExists) {
		t.Errorf("a taken name: %v", err)
	}
	if _, err := r.gw.RenameCalcRule(r.ctx, "", rules.OwnerComponent, "after", "Bad Name", r.all); !errors.Is(err, storage.ErrCalcRuleInvalid) {
		t.Errorf("an illegal name: %v", err)
	}
	// The renamed rule still closes a loop under its new name.
	_, err = r.create(storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "loop", OwnerKind: "component", Inputs: []rules.CalcInput{{Alias: "a", Key: "avg-temp"}},
		Reduce: rules.CalcReduce{Expr: "max(a)"}, OutputKey: "room-temperature"})
	var cyc *storage.CalcCycleError
	if !errors.As(err, &cyc) {
		t.Fatalf("a loop through the renamed rule: %v", err)
	}
}
