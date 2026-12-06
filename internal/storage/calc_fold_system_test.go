package storage_test

import (
	"errors"
	"math"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// newSystemFoldRig is a system rig with a metric to write a share to
// (availability), a system-owned text property (mode), and the health rows
// the rollup recorded for its systems cleared, so each test lays down the
// transitions it folds.
func newSystemFoldRig(t *testing.T) *systemRig {
	r := newSystemRig(t)
	if _, err := r.gw.CreateMetricType(r.ctx, "", storage.MetricTypeSpec{Name: "availability", DataType: "float"}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.gw.CreatePropertyType(r.ctx, "", storage.PropertyTypeSpec{Name: "mode", DataType: "string"}); err != nil {
		t.Fatal(err)
	}
	return r
}

// clearHealth drops the health rows recorded on an owner, so the test's own
// transitions are the whole series.
func (r *systemRig) clearHealth(col, id string) {
	r.t.Helper()
	if _, err := r.conn.Exec(r.ctx, `delete from property where `+col+` = $1::uuid
		and property_type_id = (select id from property_type where name = 'health')`, id); err != nil {
		r.t.Fatal(err)
	}
}

// healthAt records a health transition on a system at ts, as the rollup
// records it: calculated, its source rule health-rollup, the aggregate
// instance.
func (r *systemRig) healthAt(system, v string, ts time.Time) {
	r.t.Helper()
	if _, err := r.conn.Exec(r.ctx, `insert into property (ts, owner_kind, system_id, property_type_id, instance, value, provenance, source_rule)
		values ($1, 'system', $2::uuid, (select id from property_type where name = 'health'), '', to_jsonb($3::text), 'calculated', 'health-rollup')`,
		ts, r.ids[system], v); err != nil {
		r.t.Fatal(err)
	}
}

// systemFoldState is one system's state of a rule: its value (ok false when
// none), what it missed, its covered start, and its due time.
func (r *systemRig) systemFoldState(rule, system string) (value float64, ok bool, missing string, from *time.Time, due *time.Time) {
	r.t.Helper()
	var v *string
	if err := r.conn.QueryRow(r.ctx, `select s.value::text, s.missing::text, s.covered_from, s.window_due_at
		from system_calc_rule_state s join system_calc_rule c on c.id = s.rule_id where c.name = $1 and s.system_id = $2::uuid`, rule, r.ids[system]).
		Scan(&v, &missing, &from, &due); err != nil {
		r.t.Fatalf("state of %s on %s: %v", rule, system, err)
	}
	if v != nil {
		f, err := strconv.ParseFloat(*v, 64)
		if err != nil {
			r.t.Fatal(err)
		}
		value, ok = f, true
	}
	return value, ok, missing, from, due
}

func healthFold(win string) rules.CalcInput {
	return rules.CalcInput{Alias: "avail", Key: rules.HealthKey, WindowExpr: win, Fold: `time_in_state("healthy")`}
}

// TestCalcSystemFoldsItsOwnHealth proves a system rule folds the system's
// own recorded health (#3171): over yesterday, down carried in, healthy
// 06:00 to 18:00 and 23:30 to midnight, sys-1 was available 12.5 of 24
// hours, whatever its members' own health says. A fold alone needs no member
// (sys-3 has none and was healthy all day); a plain input beside the fold
// still reads the members' values; a system with no health in or carried
// into the span is missing the input. A reader outside the systems' scope
// gets no state.
func TestCalcSystemFoldsItsOwnHealth(t *testing.T) {
	t.Parallel()
	r := newSystemFoldRig(t)
	r.assign("sys-1", "left", "m1")
	r.assign("sys-1", "right", "m2")
	r.temp("m1", "", 20)
	r.temp("m2", "", 24)
	for _, s := range []string{"sys-1", "sys-2", "sys-3"} {
		r.clearHealth("system_id", r.ids[s])
	}
	today := time.Now().UTC().Truncate(24 * time.Hour)
	yesterday := today.Add(-24 * time.Hour)
	r.healthAt("sys-1", "down", yesterday.Add(-time.Hour))
	r.healthAt("sys-1", "healthy", yesterday.Add(6*time.Hour))
	r.healthAt("sys-1", "down", yesterday.Add(18*time.Hour))
	r.healthAt("sys-1", "healthy", yesterday.Add(23*time.Hour+30*time.Minute))
	r.healthAt("sys-3", "healthy", yesterday.Add(-time.Hour))
	// A member's own health is not the system's: m1 down all day moves
	// nothing.
	r.clearHealth("component_id", r.ids["m1"])
	if _, err := r.conn.Exec(r.ctx, `insert into property (ts, owner_kind, component_id, property_type_id, instance, value, provenance, source_rule)
		values ($1, 'component', $2::uuid, (select id from property_type where name = 'health'), '', to_jsonb('down'::text), 'calculated', 'health-rollup')`,
		yesterday.Add(-time.Hour), r.ids["m1"]); err != nil {
		t.Fatal(err)
	}

	if _, err := r.create(storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "sys-avail", OwnerKind: rules.OwnerSystem,
		Inputs: []rules.CalcInput{healthFold("previous(day)")}, Reduce: rules.CalcReduce{Expr: "avail * 100"}, OutputKey: "availability"}); err != nil {
		t.Fatalf("a system rule folding health: %v, want it admitted", err)
	}
	if _, err := r.createAt(storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "sys-avail-temp", OwnerKind: rules.OwnerSystem,
		Inputs: []rules.CalcInput{healthFold("previous(day)"), {Alias: "t", Key: "room-temperature"}},
		Reduce: rules.CalcReduce{Expr: "avail * 100 + max(t) + len(members)"}, OutputKey: "avg-temp"}, storage.CalcRulePoint{System: "sys-1"}); err != nil {
		t.Fatal(err)
	}
	r.drain()

	want := 12.5 / 24 * 100
	if v, ok, _, from, _ := r.systemFoldState("sys-avail", "sys-1"); !ok || math.Abs(v-want) > 1e-9 || from == nil || !from.Equal(yesterday) {
		t.Fatalf("sys-1 availability %v (ok %v, covered from %v), want %v over the whole day", v, ok, from, want)
	}
	if v, ok, _, _, _ := r.systemFoldState("sys-avail", "sys-3"); !ok || v != 100 {
		t.Fatalf("sys-3 (no members, healthy all day) %v (ok %v), want 100", v, ok)
	}
	if _, ok, missing, _, due := r.systemFoldState("sys-avail", "sys-2"); ok || missing != `["health"]` || due == nil {
		t.Fatalf("sys-2 (no health recorded) ok %v missing %s due %v, want health missing and due again", ok, missing, due)
	}
	got := strings.Fields(r.systemOutput("sys-1"))
	if len(got) < 2 || got[1] != "sys-avail-temp" {
		t.Fatalf("sys-1 output %q, want sys-avail-temp's", got)
	}
	if f, err := strconv.ParseFloat(got[0], 64); err != nil || math.Abs(f-(want+26)) > 1e-9 {
		t.Fatalf("sys-1 avail * 100 + max(t) + len(members) = %q, want %v: the fold the system's, t its members'", got, want+26)
	}
	if n := count(t, r.conn, `select count(*) from property p join property_type pt on pt.id = p.property_type_id
		where pt.name = 'health' and p.system_id is not null and p.provenance = 'calculated' and p.source_rule <> 'health-rollup'`); n != 0 {
		t.Fatalf("%d health rows a rule wrote, want none", n)
	}

	live, err := r.gw.CalcRuleState(r.ctx, rules.OwnerSystem, "sys-avail", r.all, r.all, 0)
	if err != nil || len(live.Owners) < 3 {
		t.Fatalf("state %+v, %v; want every selected system (the seeded platform system too)", live, err)
	}
	hidden, err := r.gw.CalcRuleState(r.ctx, rules.OwnerSystem, "sys-avail", r.all, scope.Set{}, 0)
	if err != nil || len(hidden.Owners) != 0 || hidden.Total != 0 {
		t.Fatalf("state outside the systems' scope %+v, %v; want no owner", hidden, err)
	}
}

// TestCalcSystemFoldHealthAdmission proves health is foldable on a system
// rule alone, and never read as a current value (#3171, ADR-3171): a plain
// input naming health is refused on a system rule as on a component one,
// and a component rule folding health is refused on its fold, naming the
// feedback through an alarm.
func TestCalcSystemFoldHealthAdmission(t *testing.T) {
	t.Parallel()
	r := newSystemFoldRig(t)
	var ce *rules.CalcError
	_, err := r.create(storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "sys-health-plain", OwnerKind: rules.OwnerSystem,
		Inputs: []rules.CalcInput{{Alias: "h", Key: rules.HealthKey}}, Reduce: rules.CalcReduce{Expr: "1.0"}, OutputKey: "availability"})
	if !errors.Is(err, storage.ErrCalcRuleInvalid) || !errors.As(err, &ce) || ce.Field != "inputs[0].key" {
		t.Fatalf("a plain health input on a system rule: %v, want a refusal on inputs[0].key", err)
	}
	_, err = r.create(storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "comp-health-fold", OwnerKind: rules.OwnerComponent,
		Inputs: []rules.CalcInput{healthFold("month")}, Reduce: rules.CalcReduce{Expr: "avail"}, OutputKey: "availability"})
	if !errors.As(err, &ce) || ce.Field != "inputs[0].fold" || !strings.Contains(err.Error(), "system rule only") {
		t.Fatalf("a component rule folding health: %v, want a refusal on inputs[0].fold", err)
	}
	if _, err := r.create(storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "sys-health-fold", OwnerKind: rules.OwnerSystem,
		Inputs: []rules.CalcInput{healthFold("month")}, Reduce: rules.CalcReduce{Expr: "avail"}, OutputKey: "availability"}); err != nil {
		t.Fatalf("a system rule folding health: %v, want it admitted", err)
	}
}

// TestCalcSystemFoldRollsOver proves a system's windowed fold is due again
// with no new sample and the tick re-marks it on the system (#3171): over
// the last six hours, healthy from four to two hours ago is 2 of 6; three
// hours on (the transitions moved back, the due time brought to now), it is
// 1 of 6.
func TestCalcSystemFoldRollsOver(t *testing.T) {
	t.Parallel()
	r := newSystemFoldRig(t)
	r.clearHealth("system_id", r.ids["sys-1"])
	now := time.Now().UTC()
	r.healthAt("sys-1", "down", now.Add(-10*time.Hour))
	r.healthAt("sys-1", "healthy", now.Add(-4*time.Hour))
	r.healthAt("sys-1", "down", now.Add(-2*time.Hour))
	if _, err := r.createAt(storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "sys-rolling", OwnerKind: rules.OwnerSystem,
		Inputs: []rules.CalcInput{healthFold("last_6h")}, Reduce: rules.CalcReduce{Expr: "avail"}, OutputKey: "availability"}, storage.CalcRulePoint{System: "sys-1"}); err != nil {
		t.Fatal(err)
	}
	r.drain()
	v, ok, _, _, due := r.systemFoldState("sys-rolling", "sys-1")
	if !ok || math.Abs(v-2.0/6) > 1e-3 || due == nil {
		t.Fatalf("last_6h share %v (ok %v, due %v), want 2 of 6 hours and a due time", v, ok, due)
	}
	if n := r.drain(); n != 0 {
		t.Fatalf("served %d before anything was due, want 0", n)
	}
	if _, err := r.conn.Exec(r.ctx, `update property set ts = ts - interval '3 hours'
		where system_id = $1::uuid and property_type_id = (select id from property_type where name = 'health')`, r.ids["sys-1"]); err != nil {
		t.Fatal(err)
	}
	if _, err := r.conn.Exec(r.ctx, `update system_calc_rule_state set window_due_at = now() - interval '1 second', computed_at = now() - interval '2 seconds'`); err != nil {
		t.Fatal(err)
	}
	if n := r.drain(); n != 1 {
		t.Fatalf("served %d once due with no new sample, want the system's one", n)
	}
	if v, ok, _, _, _ := r.systemFoldState("sys-rolling", "sys-1"); !ok || math.Abs(v-1.0/6) > 1e-3 {
		t.Fatalf("last_6h after three hours %v, want 1 of 6 hours", v)
	}
}

// TestCalcSystemOwnSampleMarksItsFold proves a system's own sample of a key
// a system rule folds marks the rule on that system (#3171), while a rule
// reading the key as a plain input (its members') is not marked by it: the
// system's sample is not a member's. A member's sample, the other way round,
// marks the plain rule and not the fold.
func TestCalcSystemOwnSampleMarksItsFold(t *testing.T) {
	t.Parallel()
	r := newSystemFoldRig(t)
	r.assign("sys-1", "left", "m1")
	if _, err := r.createAt(storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "sys-mode-fold", OwnerKind: rules.OwnerSystem,
		Inputs: []rules.CalcInput{{Alias: "on", Key: "mode", WindowExpr: "day", Fold: `time_in_state("on")`}},
		Reduce: rules.CalcReduce{Expr: "on"}, OutputKey: "availability"}, storage.CalcRulePoint{System: "sys-1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.createAt(storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "sys-mode-plain", OwnerKind: rules.OwnerSystem,
		Inputs: []rules.CalcInput{{Alias: "m", Key: "mode"}}, Reduce: rules.CalcReduce{Expr: "len(m) * 1.0"}, OutputKey: "avg-temp"}, storage.CalcRulePoint{System: "sys-1"}); err != nil {
		t.Fatal(err)
	}
	r.drain()
	if n := r.pending(); n != 0 {
		t.Fatalf("%d marks after the drain, want none", n)
	}
	// A member's sample marks the plain rule (it reads members) and not the
	// fold (it reads the system's own series).
	if err := r.gw.InsertPropertySamples(r.ctx, storage.PushWriter(), []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: r.ids["m1"],
		Key: "mode", Value: "on", Source: "test", TS: time.Now()}}); err != nil {
		t.Fatal(err)
	}
	if n := count(t, r.conn, `select count(*) from system_calc_rule_pending p join system_calc_rule c on c.id = p.rule_id where c.name = 'sys-mode-fold'`); n != 0 {
		t.Fatalf("%d marks of the fold by a member's sample, want none: a fold reads the system's own series", n)
	}
	if n := count(t, r.conn, `select count(*) from system_calc_rule_pending p join system_calc_rule c on c.id = p.rule_id where c.name = 'sys-mode-plain'`); n != 1 {
		t.Fatalf("%d marks of the plain rule by a member's sample, want one", n)
	}
	r.drain()
	if err := r.gw.InsertPropertySamples(r.ctx, storage.PushWriter(), []storage.PropertySampleWrite{{OwnerKind: "system", OwnerID: r.ids["sys-1"],
		Key: "mode", Value: "on", Source: "test", TS: time.Now().Add(-time.Second)}}); err != nil {
		t.Fatal(err)
	}
	if n := count(t, r.conn, `select count(*) from system_calc_rule_pending p join system_calc_rule c on c.id = p.rule_id
		where c.name = 'sys-mode-fold' and p.system_id = '`+r.ids["sys-1"]+`'`); n != 1 {
		t.Fatalf("%d marks of the fold on sys-1, want one", n)
	}
	if n := count(t, r.conn, `select count(*) from system_calc_rule_pending p join system_calc_rule c on c.id = p.rule_id where c.name = 'sys-mode-plain'`); n != 0 {
		t.Fatalf("%d marks of the plain rule, want none: it reads members", n)
	}
	r.drain()
	if v, ok, _, _, _ := r.systemFoldState("sys-mode-fold", "sys-1"); !ok || v != 1 {
		t.Fatalf("mode on since a second ago over today %v (ok %v), want 1: on over all it covers", v, ok)
	}
}

// TestCalcSystemFoldsItsOwnMetric proves a metric fold on a system rule
// reads the system's own metric series, as a property fold does (#3171,
// #3170): avg over the last six hours of the system's own booking-count
// (2, 4, 6) is 4, whatever its member reports of the same key.
func TestCalcSystemFoldsItsOwnMetric(t *testing.T) {
	t.Parallel()
	r := newSystemFoldRig(t)
	r.assign("sys-1", "left", "m1")
	now := time.Now()
	var ws []storage.MetricSampleWrite
	for i, v := range []float64{2, 4, 6} {
		ws = append(ws, storage.MetricSampleWrite{OwnerKind: "system", OwnerID: r.ids["sys-1"], Key: "booking-count", Value: v,
			Source: "test", TS: now.Add(time.Duration(i-3) * time.Hour)})
	}
	ws = append(ws, storage.MetricSampleWrite{OwnerKind: "component", OwnerID: r.ids["m1"], Key: "booking-count", Value: 100, Source: "test", TS: now.Add(-time.Hour)})
	if err := r.gw.InsertMetricSamples(r.ctx, storage.PushWriter(), ws); err != nil {
		t.Fatal(err)
	}
	if _, err := r.createAt(storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "sys-bookings", OwnerKind: rules.OwnerSystem,
		Inputs: []rules.CalcInput{{Alias: "b", Key: "booking-count", WindowExpr: "last_6h", Fold: "avg"}},
		Reduce: rules.CalcReduce{Expr: "b"}, OutputKey: "availability"}, storage.CalcRulePoint{System: "sys-1"}); err != nil {
		t.Fatal(err)
	}
	r.drain()
	if v, ok, missing, _, _ := r.systemFoldState("sys-bookings", "sys-1"); !ok || v != 4 {
		t.Fatalf("avg of the system's own booking-count %v (ok %v, missing %s), want 4: the member's 100 is not the system's", v, ok, missing)
	}
}
