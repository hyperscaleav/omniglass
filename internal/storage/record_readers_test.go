package storage_test

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest/accesspath"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest/querycount"
	"github.com/hyperscaleav/omniglass/internal/tail"
)

// A service keeps the values it reports about a record on itself, under the
// record (#3820). A relationship says which component the record describes,
// and every read of that component follows it: a system rule reading its
// member, a calc rule, a rule's window, the instance table, the latest-value
// reads. Each test here lands the platform's values as the bus lands them and
// reads them where the component's own would be read.

// recordRig is the classroom (room-101, its projector proj-1 in the
// projection slot) and a platform service, meetings-cloud, whose record zr-1
// a manages relationship links to the projector.
type recordRig struct {
	*sysAlarmFixture
	service string // the platform's id
	rel     string // the relationship linking zr-1 to proj-1
}

func newRecordRig(t *testing.T) *recordRig {
	t.Helper()
	f := newRuleFixture(t)
	c, err := f.gw.CreateComponent(f.ctx, "", storage.ComponentSpec{Name: "meetings-cloud"}, f.all, f.all, f.all, f.all, f.all)
	if err != nil {
		t.Fatal(err)
	}
	rel, err := f.gw.CreateRelationship(f.ctx, "", manage("meetings-cloud", "zr-1", f.projectorN), allRelScopes())
	if err != nil {
		t.Fatal(err)
	}
	return &recordRig{sysAlarmFixture: f, service: c.ID, rel: rel.ID}
}

// inst is the instance the platform keeps record (key, value) under
// (storage.RecordInstance).
func (r *recordRig) inst(t *testing.T, key, value string) string {
	t.Helper()
	return recordInstanceIn(t, r.ctx, r.dsn, key, value)
}

// recordInstanceIn is the instance a service keeps record (key, value) under
// (storage.RecordInstance), with the key's id read from the database at dsn.
func recordInstanceIn(t *testing.T, ctx context.Context, dsn, key, value string) string {
	t.Helper()
	var id string
	if err := connectDSN(t, dsn).QueryRow(ctx, `select id::text from property_type where name = $1`, key).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return storage.RecordInstance(id, value, "")
}

// rec is the instance the platform keeps its room record value under.
func (r *recordRig) rec(t *testing.T, value string) string {
	t.Helper()
	return r.inst(t, "ucc-room-id", value)
}

// keepMetric lands a metric the platform reports about zr-1, at ts, as the
// bus lands it: on the platform, under the record, naming the relationship.
func (r *recordRig) keepMetric(t *testing.T, key string, v float64, ts time.Time) {
	t.Helper()
	if err := r.gw.InsertMetricSamples(r.ctx, storage.PushWriter(), []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: r.service,
		Key: key, Instance: r.rec(t, "zr-1"), Value: v, Source: "feed", TS: ts, Record: &storage.KeptRecord{Relationship: r.rel}}}); err != nil {
		t.Fatalf("keep %s = %v: %v", key, v, err)
	}
}

// keepProperty is keepMetric on the property lane.
func (r *recordRig) keepProperty(t *testing.T, key, v string, ts time.Time) {
	t.Helper()
	if err := r.gw.InsertPropertySamples(r.ctx, storage.PushWriter(), []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: r.service,
		Key: key, Instance: r.rec(t, "zr-1"), Value: v, Source: "feed", TS: ts, Record: &storage.KeptRecord{Relationship: r.rel}}}); err != nil {
		t.Fatalf("keep %s = %q: %v", key, v, err)
	}
}

func (r *recordRig) tick(t *testing.T) {
	t.Helper()
	if _, err := r.gw.CalcTick(r.ctx); err != nil {
		t.Fatal(err)
	}
}

// A system rule that reads its member's value raises from a value the
// platform keeps about the member.
func TestASystemRuleReadsAValueThePlatformKeeps(t *testing.T) {
	t.Parallel()
	r := newRecordRig(t)
	spec := storage.SystemEventRuleSpec{ComponentRead: scope.Set{All: true}, SystemRead: scope.Set{All: true}, Name: "hot-lamp",
		FireCriteria: sp(`slot.projection["light-source-hours"] > 100`), Severity: sp("high")}
	if _, err := createBoundRule(r.ctx, r.gw, "classroom-std", spec); err != nil {
		t.Fatal(err)
	}
	r.keepMetric(t, "light-source-hours", 150, time.Now().UTC())
	r.tick(t)
	if got := r.openOn(t, "room-101"); len(got) != 1 || got[0] != "hot-lamp high" {
		t.Errorf("room-101's open alarms = %v, want hot-lamp from the platform's 150 hours", got)
	}
}

// A calc rule on a component reads a value the platform keeps about it.
func TestACalcRuleReadsAValueThePlatformKeeps(t *testing.T) {
	t.Parallel()
	r := newRecordRig(t)
	if _, err := r.gw.CreateMetricType(r.ctx, "", storage.MetricTypeSpec{Name: "hours-twice", DataType: "float"}); err != nil {
		t.Fatal(err)
	}
	rule, err := r.gw.CreateCalcRule(r.ctx, "", storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "twice", OwnerKind: rules.OwnerComponent,
		Inputs: []rules.CalcInput{{Alias: "h", Key: "light-source-hours"}}, Reduce: rules.CalcReduce{Expr: "avg(h) * 2"}, OutputKey: "hours-twice"}, r.all)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.gw.BindCalcRuleUnfit(r.ctx, "component", rule.Name, storage.CalcRulePoint{Component: r.projectorN}, storage.CalcRuleOverrides{}); err != nil {
		t.Fatal(err)
	}
	r.keepMetric(t, "light-source-hours", 21, time.Now().UTC())
	r.tick(t)
	got, err := r.gw.ListMetricSeries(r.ctx, "component", r.projectorN, "hours-twice", time.Hour, 1)
	if err != nil || len(got) != 1 || got[0].Value != 42 {
		t.Errorf("proj-1's hours-twice = %+v (%v), want 42 from the platform's 21", got, err)
	}
}

// A rule that reads its series' window reads the values the platform kept
// about the component over that window.
func TestARuleWindowReadsTheValuesThePlatformKeeps(t *testing.T) {
	t.Parallel()
	r := newRecordRig(t)
	if _, err := r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: "long-run", SampleKey: "light-source-hours",
		Fire: exprCriteria("span(window) >= 1800"), SampleWindow: time.Hour, Severity: "warning", FireEventType: "rule-fired"}, r.all); err != nil {
		t.Fatal(err)
	}
	bindComponents(t, r.gw, "long-run", r.projectorN)
	// the platform linked zr-1 to proj-1 two hours ago: a window reads only
	// what the record held while it described the projector
	r.exec(t, `update manages_relationship set created_at = now() - interval '2 hours' where id = $1::uuid`, r.rel)
	now := time.Now().UTC()
	for _, ago := range []time.Duration{50 * time.Minute, 30 * time.Minute, 10 * time.Minute, 0} {
		r.keepMetric(t, "light-source-hours", 10, now.Add(-ago))
	}
	r.tick(t)
	if got := r.rows(t, `select a.id::text from alarm a where a.component_id = $1::uuid and a.cleared_at is null`, r.projector); len(got) != 1 {
		t.Errorf("proj-1's open alarms = %v, want long-run from the platform's 50 minutes of values", got)
	}
}

// The instance table of a component, asked for one key, shows the value the
// platform keeps about it.
func TestTheInstanceReadShowsAValueThePlatformKeeps(t *testing.T) {
	t.Parallel()
	r := newRecordRig(t)
	r.keepMetric(t, "light-source-hours", 150, time.Now().UTC())
	keys, err := r.gw.ComponentInstances(r.ctx, r.projectorN, "light-source-hours", r.all)
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 1 || len(keys[0].Instances) != 1 || string(keys[0].Instances[0].Value) != "150" ||
		keys[0].Instances[0].Source != "meetings-cloud/feed" {
		t.Errorf("proj-1's light-source-hours instances = %+v, want the platform's 150 from meetings-cloud/feed", keys)
	}
}

// The latest-value reads of a component return the value the platform keeps
// about it.
func TestTheLatestReadsShowAValueThePlatformKeeps(t *testing.T) {
	t.Parallel()
	r := newRecordRig(t)
	r.keepMetric(t, "light-source-hours", 150, time.Now().UTC())
	r.keepProperty(t, "power-state", "on", time.Now().UTC())
	m, err := r.gw.LatestMetricInstance(r.ctx, r.projectorN, "light-source-hours", "")
	if err != nil || m == nil || m.Value != 150 {
		t.Errorf("proj-1's latest light-source-hours = %+v (%v), want the platform's 150", m, err)
	}
	v, err := r.gw.LatestValue(r.ctx, "component", r.projectorN, "power-state", "", "observed", r.all)
	if err != nil || v == nil || string(v.Value) != `"on"` {
		t.Errorf("proj-1's latest power-state = %+v (%v), want the platform's on", v, err)
	}
}

// A command sent to a codec through the platform is settled by the value the
// platform then keeps about the codec's record.
func TestARoutedCommandSettlesOnTheValueThePlatformKeeps(t *testing.T) {
	t.Parallel()
	r := newRouteRig(t, codecSpec)
	keep := func(v float64) {
		t.Helper()
		if err := r.gw.InsertMetricSamples(r.ctx, storage.PushWriter(), []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: r.ucc,
			Key: "volume", Instance: recordInstanceIn(t, r.ctx, r.dsn, "ucc-room-id", "D-1"), Value: v, Source: r.uccEP, TS: r.dbNow(t), Record: &storage.KeptRecord{Relationship: r.rel}}}); err != nil {
			t.Fatal(err)
		}
	}
	keep(0.2)
	cmd := r.mustIssue(t, "set-volume", "0.4", "")
	if d := r.pull(t, "outpost-a"); len(d) != 1 {
		t.Fatalf("the platform's outpost pulled %+v, want the volume", d)
	}
	if err := r.gw.RecordCommandExecution(r.ctx, "outpost-a", cmd.ID, "", "OK"); err != nil {
		t.Fatal(err)
	}
	keep(0.4)
	r.exec(t, `update command set ts = ts - interval '1 minute' where id = $1`, cmd.ID)
	r.exec(t, `update metric_declared set ts = ts - interval '1 minute' where command_id = $1`, cmd.ID)
	if err := r.gw.SweepCommandSettlements(r.ctx); err != nil {
		t.Fatal(err)
	}
	if rec := r.command(t, cmd.ID); rec.Status != "settled" {
		t.Errorf("the command is %s (%s), want settled by the platform's 0.4", rec.Status, rec.Reason)
	}
}

// A value the platform keeps about a record no relationship links is
// evaluated by no rule: not the platform's own rules, which are about the
// platform, and no component's, since none is named.
func TestAnUnlinkedRecordsValueIsEvaluatedByNoRule(t *testing.T) {
	t.Parallel()
	r := newRecordRig(t)
	if _, err := r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: "worn-lamp", SampleKey: "light-source-hours",
		Fire: exprCriteria("value > 100"), Severity: "warning", FireEventType: "rule-fired"}, r.all); err != nil {
		t.Fatal(err)
	}
	bindComponents(t, r.gw, "worn-lamp", "meetings-cloud")
	if err := r.gw.InsertMetricSamples(r.ctx, storage.PushWriter(), []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: r.service,
		Key: "light-source-hours", Instance: r.inst(t, "serial-number", "zr-9"), Value: 150, Source: "feed", TS: time.Now().UTC(), Record: &storage.KeptRecord{}}}); err != nil {
		t.Fatal(err)
	}
	// the bus notes the record it heard but could not match
	r.exec(t, `insert into unmatched_record (upstream_component_id, key_id, value, heard_count, first_heard_at, last_heard_at)
		values ($1::uuid, (select id from property_type where name = 'serial-number'), 'zr-9', 1, now(), now())`, r.service)
	r.tick(t)
	// the drift check reads every new row, this one too, and takes it for none
	// of the platform's own series either
	if err := r.gw.ReconcileEventRules(r.ctx, &storage.RuleReconcileState{}); err != nil {
		t.Fatal(err)
	}
	if got := r.rows(t, `select a.id::text from alarm a where a.component_id = $1::uuid`, r.service); len(got) != 0 {
		t.Errorf("the platform raised alarms %v for a value about a record nothing is linked to", got)
	}
}

// A record that moves away and back is evaluated again where it lands: the
// component's rules evaluate its current value, however recently they last
// evaluated it there.
func TestARecordMovedBackIsEvaluatedAgain(t *testing.T) {
	t.Parallel()
	r := newRecordRig(t)
	if _, err := r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: "left-on", SampleKey: "power-state",
		Fire: exprCriteria(`value == "on"`), FireSustain: time.Hour, Severity: "warning", FireEventType: "rule-fired"}, r.all); err != nil {
		t.Fatal(err)
	}
	bindComponents(t, r.gw, "left-on", r.projectorN)
	streaks := `select s.since::text from component_event_rule_state s join component_event_rule e on e.id = s.rule_id
		where e.name = 'left-on' and s.component_id = $1::uuid`
	r.keepProperty(t, "power-state", "on", time.Now().UTC())
	r.tick(t)
	if got := r.rows(t, streaks, r.projector); len(got) != 1 {
		t.Fatalf("proj-1 holds streaks %v, want the one the platform's value started", got)
	}
	if err := r.gw.EndRelationship(r.ctx, "", r.rel, allRelScopes()); err != nil {
		t.Fatal(err)
	}
	if got := r.rows(t, streaks, r.projector); len(got) != 0 {
		t.Fatalf("proj-1 holds streaks %v after the record left it, want none", got)
	}
	if _, err := r.gw.CreateRelationship(r.ctx, "", manage("meetings-cloud", "zr-1", r.projectorN), allRelScopes()); err != nil {
		t.Fatal(err)
	}
	r.tick(t)
	if got := r.rows(t, streaks, r.projector); len(got) != 1 {
		t.Errorf("proj-1 holds streaks %v after the record came back, want one started by its current value", got)
	}
}

// A rule made after the platform reported a value starts from that value on
// the component the record describes, and from none on the platform itself.
func TestARuleMadeLaterStartsFromAValueThePlatformKeeps(t *testing.T) {
	t.Parallel()
	r := newRecordRig(t)
	r.keepProperty(t, "power-state", "on", time.Now().UTC())
	if _, err := r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: "lamp-on", SampleKey: "power-state",
		Fire: exprCriteria(`value == "on"`), Severity: "warning", FireEventType: "rule-fired"}, r.all); err != nil {
		t.Fatal(err)
	}
	bindComponents(t, r.gw, "lamp-on", r.projectorN, "meetings-cloud")
	r.tick(t)
	if got := r.rows(t, `select a.id::text from alarm a where a.component_id = $1::uuid and a.cleared_at is null`, r.projector); len(got) != 1 {
		t.Errorf("proj-1's open alarms = %v, want lamp-on from the platform's on", got)
	}
	if got := r.rows(t, `select a.id::text from alarm a where a.component_id = $1::uuid`, r.service); len(got) != 0 {
		t.Errorf("the platform raised %v on a value it keeps about proj-1", got)
	}
}

// A record linked to a component after its value arrived is read by the
// component's calc rule and its system's rules at once: the link asks them to
// evaluate again.
func TestALinkMadeLaterWakesTheComponentsRules(t *testing.T) {
	t.Parallel()
	r := newRecordRig(t)
	if err := r.gw.EndRelationship(r.ctx, "", r.rel, allRelScopes()); err != nil {
		t.Fatal(err)
	}
	if _, err := r.gw.CreateMetricType(r.ctx, "", storage.MetricTypeSpec{Name: "hours-twice", DataType: "float"}); err != nil {
		t.Fatal(err)
	}
	rule, err := r.gw.CreateCalcRule(r.ctx, "", storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "twice", OwnerKind: rules.OwnerComponent,
		Inputs: []rules.CalcInput{{Alias: "h", Key: "light-source-hours"}}, Reduce: rules.CalcReduce{Expr: "avg(h) * 2"}, OutputKey: "hours-twice"}, r.all)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.gw.BindCalcRuleUnfit(r.ctx, "component", rule.Name, storage.CalcRulePoint{Component: r.projectorN}, storage.CalcRuleOverrides{}); err != nil {
		t.Fatal(err)
	}
	spec := storage.SystemEventRuleSpec{ComponentRead: scope.Set{All: true}, SystemRead: scope.Set{All: true}, Name: "hot-lamp",
		FireCriteria: sp(`slot.projection["light-source-hours"] > 100`), Severity: sp("high")}
	if _, err := createBoundRule(r.ctx, r.gw, "classroom-std", spec); err != nil {
		t.Fatal(err)
	}
	// zr-1 is linked to nothing now: its value is kept and evaluated nowhere
	if err := r.gw.InsertMetricSamples(r.ctx, storage.PushWriter(), []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: r.service,
		Key: "light-source-hours", Instance: r.rec(t, "zr-1"), Value: 150, Source: "feed", TS: time.Now().UTC(), Record: &storage.KeptRecord{}}}); err != nil {
		t.Fatal(err)
	}
	r.tick(t)
	if _, err := r.gw.CreateRelationship(r.ctx, "", manage("meetings-cloud", "zr-1", r.projectorN), allRelScopes()); err != nil {
		t.Fatal(err)
	}
	r.tick(t)
	got, err := r.gw.ListMetricSeries(r.ctx, "component", r.projectorN, "hours-twice", time.Hour, 1)
	if err != nil || len(got) != 1 || got[0].Value != 300 {
		t.Errorf("proj-1's hours-twice = %+v (%v), want 300 from the platform's 150 once linked", got, err)
	}
	if got := r.openOn(t, "room-101"); len(got) != 1 || got[0] != "hot-lamp high" {
		t.Errorf("room-101's open alarms = %v, want hot-lamp once zr-1 is linked", got)
	}
}

// A calc rule bound to a component after the platform reported its value
// computes from that value at once.
func TestACalcRuleBoundLaterReadsAValueThePlatformKeeps(t *testing.T) {
	t.Parallel()
	r := newRecordRig(t)
	r.keepMetric(t, "light-source-hours", 21, time.Now().UTC())
	if _, err := r.gw.CreateMetricType(r.ctx, "", storage.MetricTypeSpec{Name: "hours-twice", DataType: "float"}); err != nil {
		t.Fatal(err)
	}
	rule, err := r.gw.CreateCalcRule(r.ctx, "", storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "twice", OwnerKind: rules.OwnerComponent,
		Inputs: []rules.CalcInput{{Alias: "h", Key: "light-source-hours"}}, Reduce: rules.CalcReduce{Expr: "avg(h) * 2"}, OutputKey: "hours-twice"}, r.all)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.gw.BindCalcRuleUnfit(r.ctx, "component", rule.Name, storage.CalcRulePoint{Component: r.projectorN}, storage.CalcRuleOverrides{}); err != nil {
		t.Fatal(err)
	}
	r.tick(t)
	got, err := r.gw.ListMetricSeries(r.ctx, "component", r.projectorN, "hours-twice", time.Hour, 1)
	if err != nil || len(got) != 1 || got[0].Value != 42 {
		t.Errorf("proj-1's hours-twice = %+v (%v), want 42 from the platform's 21", got, err)
	}
}

// A component's latest property reads when the platform last saw the value,
// which the platform stamps on the record it keeps.
func TestTheLatestPropertyShowsWhenThePlatformLastSawIt(t *testing.T) {
	t.Parallel()
	r := newRecordRig(t)
	// landed as the bus lands a batch: each series it saw is stamped seen
	if _, err := r.gw.LandBatch(r.ctx, storage.IngestBatch{BatchID: "zr-1-power", Writer: storage.PushWriter(),
		Properties: []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: r.service, Key: "power-state", Instance: r.rec(t, "zr-1"),
			Value: "on", Source: "feed", TS: time.Now().UTC(), Record: &storage.KeptRecord{Relationship: r.rel}}}}); err != nil {
		t.Fatal(err)
	}
	got, err := r.gw.LatestProperty(r.ctx, r.projectorN, "power-state", "")
	if err != nil || got == nil || got.Value != "on" || got.ObservedAt == nil {
		t.Errorf("proj-1's latest power-state = %+v (%v), want on, seen when the platform saw it", got, err)
	}
}

// A system's calc rule reads its member's value the platform keeps: the
// system reads its members with whether a record links to each, and the
// member's read follows the link (#3820).
func TestASystemCalcRuleReadsAMembersValueThePlatformKeeps(t *testing.T) {
	t.Parallel()
	r := newRecordRig(t)
	if _, err := r.gw.CreateMetricType(r.ctx, "", storage.MetricTypeSpec{Name: "hours-twice", DataType: "float"}); err != nil {
		t.Fatal(err)
	}
	rule, err := r.gw.CreateCalcRule(r.ctx, "", storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "room-twice", OwnerKind: rules.OwnerSystem,
		Inputs: []rules.CalcInput{{Alias: "h", Key: "light-source-hours"}}, Reduce: rules.CalcReduce{Expr: "avg(h) * 2"},
		OutputKey: "hours-twice"}, r.all)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.gw.BindCalcRuleUnfit(r.ctx, "system", rule.Name, storage.CalcRulePoint{System: "room-101"}, storage.CalcRuleOverrides{}); err != nil {
		t.Fatal(err)
	}
	r.keepMetric(t, "light-source-hours", 21, time.Now().UTC())
	r.tick(t)
	got, err := r.gw.ListMetricSeries(r.ctx, "system", "room-101", "hours-twice", time.Hour, 1)
	if err != nil || len(got) != 1 || got[0].Value != 42 {
		t.Errorf("room-101's hours-twice = %+v (%v), want 42 from the platform's 21 on proj-1", got, err)
	}
}

// A platform keeps thousands of records. A member read finds the values kept
// for its component's record by the record itself, one index search, not by
// a walk over every record the platform keeps that tests each one after
// (#3820). The access path is asserted, not the plan: the search must use the
// record in its index condition.
func TestAMemberReadFindsAKeptValueByItsRecord(t *testing.T) {
	t.Parallel()
	r := newRecordRig(t)
	now := time.Now().UTC()
	r.keepMetric(t, "light-source-hours", 150, now)
	r.keepProperty(t, "power-state", "on", now)
	conn, err := pgx.Connect(r.ctx, r.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(r.ctx) }()
	// 3,000 more records on the platform, each with the same two values, and
	// 5,000 other components with one value each: a fleet, where a component
	// holds few rows and the planner expects the platform to hold as few.
	for _, sql := range []string{
		`insert into component (name, product_id)
			select 'fleet-' || g, (select id from product where name = 'generic-device') from generate_series(1, 5000) g`,
		`insert into property (ts, owner_kind, instance, provenance, source, component_id, property_type_id, value)
			select p.ts, p.owner_kind, '', p.provenance, p.source, c.id, p.property_type_id, p.value
			from property p, component c where p.component_id = $1::uuid and p.instance = '` + r.rec(t, "zr-1") + `' and c.name like 'fleet-%'`,
		`insert into property (ts, owner_kind, instance, provenance, source, component_id, property_type_id, value)
			select p.ts, p.owner_kind, '` + r.rec(t, "zr-x") + `' || g, p.provenance, p.source, p.component_id, p.property_type_id, p.value
			from property p, generate_series(1, 3000) g where p.component_id = $1::uuid and p.instance = '` + r.rec(t, "zr-1") + `'`,
		`insert into metric_series (owner_kind, component_id, metric_type_id, instance, provenance, source)
			select s.owner_kind, s.component_id, s.metric_type_id, '` + r.rec(t, "zr-x") + `' || g, s.provenance, s.source
			from metric_series s, generate_series(1, 3000) g where s.owner_id = $1::uuid and s.instance = '` + r.rec(t, "zr-1") + `'`,
	} {
		var args []any
		if strings.Contains(sql, "$1") {
			args = append(args, r.service)
		}
		if _, err := conn.Exec(r.ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := conn.Exec(r.ctx, `analyze property; analyze metric_series; analyze manages_relationship; analyze component`); err != nil {
		t.Fatal(err)
	}
	for relation, sql := range storage.ExportLinkedMemberReads() {
		plan, err := accesspath.Explain(r.ctx, conn, sql, []string{r.projector}, []string{"light-source-hours", "power-state"})
		if err != nil {
			t.Fatalf("explain the %s read: %v", relation, err)
		}
		if !slices.ContainsFunc(plan.Scans(relation), func(s accesspath.Scan) bool {
			return !s.Disabled && strings.Contains(s.Cond, "instance")
		}) {
			t.Errorf("the %s read does not search the platform's rows by the record:\n\t%s", relation, plan)
		}
	}
}

// A component reads a record's log lines by when each arrived, so the read
// searches the platform's lines by the record and the arrival time, never
// every line of the record (#3820). The access path is asserted, not the plan.
func TestAComponentFindsARecordsLinesByArrival(t *testing.T) {
	t.Parallel()
	r := newRecordRig(t)
	now := time.Now().UTC()
	if err := r.gw.InsertLogLines(r.ctx, []storage.LogLineWrite{
		{OwnerKind: "component", OwnerID: r.service, Instance: r.rec(t, "zr-1"), Source: "feed", Message: "kept-line", TS: now},
	}); err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(r.ctx, r.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(r.ctx) }()
	// 3,000 more records on the platform, each with a day of lines, so the
	// planner sees a service that holds far more than one record's lines.
	for _, sql := range []string{
		`insert into log_line (ts, component_id, instance, source, message, received_at)
			select now() - g * interval '1 minute', $1::uuid, '` + r.rec(t, "zr-x") + `' || (g % 3000), 'feed', 'other', now() - g * interval '1 minute'
			from generate_series(1, 30000) g`,
		`insert into log_line (ts, component_id, instance, source, message, received_at)
			select now() - g * interval '1 minute', $1::uuid, '` + r.rec(t, "zr-1") + `', 'feed', 'old', now() - g * interval '1 minute'
			from generate_series(1, 1440) g`,
		`analyze log_line`,
	} {
		var args []any
		if strings.Contains(sql, "$1") {
			args = append(args, r.service)
		}
		if _, err := conn.Exec(r.ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	plan, err := accesspath.Explain(r.ctx, conn, storage.ExportLinkedLogRead(), r.projector)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(plan.Scans("log_line"), func(s accesspath.Scan) bool {
		return !s.Disabled && strings.Contains(s.Cond, "instance") && strings.Contains(s.Cond, "COALESCE")
	}) {
		t.Errorf("the read does not search the platform's lines by the record and arrival:\n\t%s", plan)
	}
}

// A service's own reads show only its own facts (#3820). It keeps what it
// reports about its records on itself, under each record, but those values
// belong in its reported-on-others lists and its unmatched records, never on
// its identity card, its own Telemetry rows or its instance list. Here the
// platform keeps a value under zr-1 (linked to proj-1), under a part of
// zr-1, and under zr-9 (unmatched), and reports two values of its own: one
// about itself and one at an instance of its own (port-9).
func TestAServicesOwnReadsLeaveOutItsRecords(t *testing.T) {
	t.Parallel()
	r := newRecordRig(t)
	now := time.Now().UTC()
	keep := func(instance, rel string, v float64, s string) {
		t.Helper()
		if err := r.gw.InsertMetricSamples(r.ctx, storage.PushWriter(), []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: r.service,
			Key: "light-source-hours", Instance: instance, Value: v, Source: "feed", TS: now, Record: &storage.KeptRecord{Relationship: rel}}}); err != nil {
			t.Fatal(err)
		}
		if err := r.gw.InsertPropertySamples(r.ctx, storage.PushWriter(), []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: r.service,
			Key: "power-state", Instance: instance, Value: s, Source: "feed", TS: now, Record: &storage.KeptRecord{Relationship: rel}}}); err != nil {
			t.Fatal(err)
		}
	}
	keep(r.rec(t, "zr-1"), r.rel, 4242.125, "kept-linked")
	keep(r.rec(t, "zr-1")+"/cam-1", "", 4343.125, "kept-part")
	keep(r.rec(t, "zr-9"), "", 4444.125, "kept-unmatched")
	conn := connectDSN(t, r.dsn)
	mustExec(t, conn, `insert into unmatched_record (upstream_component_id, key_id, value, heard_count, first_heard_at, last_heard_at)
		values ($1, (select id from property_type where name = 'ucc-room-id'), 'zr-9', 1, now(), now())`, r.service)
	own := func(instance string, v float64, s string) {
		t.Helper()
		if err := r.gw.InsertMetricSamples(r.ctx, storage.PushWriter(), []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: r.service,
			Key: "light-source-hours", Instance: instance, Value: v, Source: "feed", TS: now}}); err != nil {
			t.Fatal(err)
		}
		if err := r.gw.InsertPropertySamples(r.ctx, storage.PushWriter(), []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: r.service,
			Key: "power-state", Instance: instance, Value: s, Source: "feed", TS: now}}); err != nil {
			t.Fatal(err)
		}
	}
	own("", 11, "own-whole")
	own("port-9", 19, "own-port")

	text := func(v any, err error) string {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	for name, got := range map[string]string{
		"identity (effective properties)": text(r.gw.EffectiveProperties(r.ctx, "component", r.service, r.all)),
		"own metrics (effective metrics)": text(r.gw.EffectiveMetrics(r.ctx, "component", r.service, r.all)),
		"instances of power-state":        text(r.gw.ComponentInstances(r.ctx, "meetings-cloud", "power-state", r.all)),
		"instances of light-source-hours": text(r.gw.ComponentInstances(r.ctx, "meetings-cloud", "light-source-hours", r.all)),
	} {
		for _, leak := range []string{"kept-", "zr-1", "zr-9", "4242.125", "4343.125", "4444.125"} {
			if strings.Contains(got, leak) {
				t.Errorf("the platform's %s shows %q, a value it keeps under a record:\n%s", name, leak, got)
			}
		}
		if !strings.Contains(got, "own-") && !strings.Contains(got, "port-9") {
			t.Errorf("the platform's %s lost its own values:\n%s", name, got)
		}
	}
	// The record's values still show where they belong: on proj-1.
	if v, err := r.gw.LatestValue(r.ctx, "component", r.projectorN, "power-state", "", "observed", r.all); err != nil || v == nil || string(v.Value) != `"kept-linked"` {
		t.Errorf("proj-1's power-state = %+v (%v), want the platform's kept-linked", v, err)
	}
}

// A record's rows stay out of the service's own reads after the unmatched
// list and the match let the record go (#3820): past the list's bound, or
// not heard for its age, its rows are still on the service, under the record.
// Here the platform kept a value under zr-9, which no relationship names, and
// then forgot zr-9 everywhere it lists the records it heard.
func TestARecordLetGoOfStaysOutOfTheServicesOwnReads(t *testing.T) {
	t.Parallel()
	r := newRecordRig(t)
	now := time.Now().UTC()
	if err := r.gw.InsertMetricSamples(r.ctx, storage.PushWriter(), []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: r.service,
		Key: "light-source-hours", Instance: r.rec(t, "zr-9"), Value: 4444.125, Source: "feed", TS: now, Record: &storage.KeptRecord{}}}); err != nil {
		t.Fatal(err)
	}
	if err := r.gw.InsertPropertySamples(r.ctx, storage.PushWriter(), []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: r.service,
		Key: "power-state", Instance: r.rec(t, "zr-9"), Value: "kept-forgotten", Source: "feed", TS: now, Record: &storage.KeptRecord{}}}); err != nil {
		t.Fatal(err)
	}
	if err := r.gw.InsertPropertySamples(r.ctx, storage.PushWriter(), []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: r.service,
		Key: "power-state", Value: "own-whole", Source: "feed", TS: now}}); err != nil {
		t.Fatal(err)
	}
	// the bound or the age pass let zr-9 go from both lists
	r.exec(t, `delete from unmatched_record where upstream_component_id = $1::uuid`, r.service)
	r.exec(t, `delete from service_record where service_id = $1::uuid`, r.service)
	text := func(v any, err error) string {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	for name, got := range map[string]string{
		"identity (effective properties)": text(r.gw.EffectiveProperties(r.ctx, "component", r.service, r.all)),
		"own metrics (effective metrics)": text(r.gw.EffectiveMetrics(r.ctx, "component", r.service, r.all)),
		"instances of power-state":        text(r.gw.ComponentInstances(r.ctx, "meetings-cloud", "power-state", r.all)),
		"instances of light-source-hours": text(r.gw.ComponentInstances(r.ctx, "meetings-cloud", "light-source-hours", r.all)),
	} {
		for _, leak := range []string{"kept-forgotten", "zr-9", "4444.125"} {
			if strings.Contains(got, leak) {
				t.Errorf("the platform's %s shows %q after zr-9 was let go of:\n%s", name, leak, got)
			}
		}
	}
}

// A service's own history reads leave its records out too (#3820): its events,
// its log lines, and its metric and property series. A reader who may read the
// service but not the component a record describes reads none of that
// component's events, lines or samples through the service.
func TestAServicesOwnHistoryLeavesOutItsRecords(t *testing.T) {
	t.Parallel()
	r := newRecordRig(t)
	// the platform linked zr-1 to proj-1 two hours ago
	r.exec(t, `update manages_relationship set created_at = now() - interval '2 hours' where id = $1::uuid`, r.rel)
	now := time.Now().UTC().Add(-time.Minute)
	r.keepMetric(t, "light-source-hours", 4242.125, now)
	r.keepProperty(t, "power-state", "kept-linked", now)
	if err := r.gw.InsertEvents(r.ctx, storage.PushWriter(), []storage.EventWrite{
		{OwnerKind: "component", OwnerID: r.service, Key: "call-started", Instance: r.rec(t, "zr-1"), Message: "kept-call", Source: "feed", TS: now,
			Record: &storage.KeptRecord{Relationship: r.rel}},
		{OwnerKind: "component", OwnerID: r.service, Key: "call-started", Message: "own-call", Source: "feed", TS: now},
	}); err != nil {
		t.Fatal(err)
	}
	if err := r.gw.InsertLogLines(r.ctx, []storage.LogLineWrite{
		{OwnerKind: "component", OwnerID: r.service, Instance: r.rec(t, "zr-1"), Source: "feed", Message: "kept-line", TS: now},
		{OwnerKind: "component", OwnerID: r.service, Source: "feed", Message: "own-line", TS: now},
	}); err != nil {
		t.Fatal(err)
	}
	text := func(v any, err error) string {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	for name, got := range map[string]string{
		"events":                    text(r.gw.ListComponentEvents(r.ctx, "meetings-cloud", storage.Trailing(time.Hour), 50, storage.EventFilter{})),
		"log lines":                 text(r.gw.ListComponentLogs(r.ctx, "meetings-cloud", storage.Trailing(time.Hour), 50, storage.LogFilter{})),
		"light-source-hours series": text(r.gw.ListMetricSeries(r.ctx, "component", "meetings-cloud", "light-source-hours", time.Hour, 50)),
		"power-state series":        text(r.gw.ListPropertySeries(r.ctx, "component", "meetings-cloud", "power-state", time.Hour, 50)),
	} {
		for _, leak := range []string{"kept-", "zr-1", "4242.125"} {
			if strings.Contains(got, leak) {
				t.Errorf("the platform's own %s show %q, which it keeps about proj-1:\n%s", name, leak, got)
			}
		}
	}
	for name, got := range map[string]string{
		"events":    text(r.gw.ListComponentEvents(r.ctx, "meetings-cloud", storage.Trailing(time.Hour), 50, storage.EventFilter{})),
		"log lines": text(r.gw.ListComponentLogs(r.ctx, "meetings-cloud", storage.Trailing(time.Hour), 50, storage.LogFilter{})),
	} {
		if !strings.Contains(got, "own-") {
			t.Errorf("the platform's own %s lost its own rows:\n%s", name, got)
		}
	}
	// proj-1 still reads them, through the relationship.
	for name, got := range map[string]string{
		"events":    text(r.gw.ListComponentEvents(r.ctx, r.projectorN, storage.Trailing(time.Hour), 50, storage.EventFilter{})),
		"log lines": text(r.gw.ListComponentLogs(r.ctx, r.projectorN, storage.Trailing(time.Hour), 50, storage.LogFilter{})),
	} {
		if !strings.Contains(got, "kept-") {
			t.Errorf("proj-1's %s lost the platform's rows about it:\n%s", name, got)
		}
	}
}

// A service's reported lists show the events and lines it keeps under a
// record on the component the record describes (#3820), whether the page is
// the whole list or narrowed to that one component.
func TestAServicesReportedListsShowWhatItKeepsUnderARecord(t *testing.T) {
	t.Parallel()
	r := newRecordRig(t)
	r.exec(t, `update manages_relationship set created_at = now() - interval '2 hours' where id = $1::uuid`, r.rel)
	now := time.Now().UTC().Add(-time.Minute)
	if err := r.gw.InsertEvents(r.ctx, storage.PushWriter(), []storage.EventWrite{
		{OwnerKind: "component", OwnerID: r.service, Key: "call-started", Instance: r.rec(t, "zr-1"), Message: "kept-call", Source: "feed", TS: now,
			Record: &storage.KeptRecord{Relationship: r.rel}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := r.gw.InsertLogLines(r.ctx, []storage.LogLineWrite{
		{OwnerKind: "component", OwnerID: r.service, Instance: r.rec(t, "zr-1"), Source: "feed", Message: "kept-line", TS: now},
	}); err != nil {
		t.Fatal(err)
	}
	for name, only := range map[string][]storage.ReportedOwner{"whole": nil, "narrowed": {{Kind: "component", ID: r.projector}}} {
		e, err := r.gw.ReportedEvents(r.ctx, r.service, storage.Trailing(time.Hour), 50, r.all, r.all, only...)
		if err != nil {
			t.Fatalf("%s events: %v", name, err)
		}
		if len(e.Rows) != 1 || e.Rows[0].Message != "kept-call" || e.Rows[0].OwnerID != r.projector {
			t.Errorf("%s: the platform's reported events = %+v, want kept-call on proj-1", name, e.Rows)
		}
		l, err := r.gw.ReportedLogs(r.ctx, r.service, storage.Trailing(time.Hour), 50, storage.LogFilter{}, r.all, only...)
		if err != nil {
			t.Fatalf("%s lines: %v", name, err)
		}
		if len(l.Rows) != 1 || l.Rows[0].Message != "kept-line" {
			t.Errorf("%s: the platform's reported lines = %+v, want kept-line on proj-1", name, l.Rows)
		}
	}
}

// A record's rows stay out of the service's own reads after the relationship
// that named it is ended and purged (#3820), even when nothing else marked it
// a record: here a row an older release stored on the component, which the
// move migration put on the service under zr-1, and which no unmatched list,
// match or kept_record row names.
func TestAPurgedRelationshipsRecordStaysOutOfTheServicesOwnReads(t *testing.T) {
	t.Parallel()
	r := newRecordRig(t)
	if err := r.gw.InsertPropertySamples(r.ctx, storage.PushWriter(), []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: r.service,
		Key: "power-state", Instance: r.rec(t, "zr-1"), Value: "kept-moved", Source: "feed", TS: time.Now().UTC()}}); err != nil {
		t.Fatal(err)
	}
	r.exec(t, `delete from kept_record where service_id = $1::uuid`, r.service)
	r.exec(t, `delete from service_record where service_id = $1::uuid`, r.service)
	if err := r.gw.EndRelationship(r.ctx, "", r.rel, allRelScopes()); err != nil {
		t.Fatal(err)
	}
	if err := r.gw.PurgeRelationship(r.ctx, "", r.rel, allRelScopes()); err != nil {
		t.Fatal(err)
	}
	props, err := r.gw.EffectiveProperties(r.ctx, "component", r.service, r.all)
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(props)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(b); strings.Contains(got, "kept-moved") || strings.Contains(got, "zr-1") {
		t.Errorf("the platform's identity shows its record zr-1 after the relationship naming it was purged:\n%s", got)
	}
}

// A service's chart reads (the bucketed series and the carried-in value) leave
// its records out too (#3820): a reader who may read the service but not the
// component a record describes reads none of its samples by naming the
// record's instance, and an unnamed read neither lists the record nor counts it
// as a second instance.
func TestAServicesBucketReadsLeaveOutItsRecords(t *testing.T) {
	t.Parallel()
	r := newRecordRig(t)
	now := time.Now().UTC().Add(-time.Minute)
	r.keepMetric(t, "light-source-hours", 4242.125, now)
	r.keepProperty(t, "power-state", "kept-linked", now)
	r.keepProperty(t, "power-state", "kept-older", now.Add(-2*time.Hour))
	if err := r.gw.InsertMetricSamples(r.ctx, storage.PushWriter(), []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: r.service,
		Key: "light-source-hours", Value: 11, Source: "feed", TS: now}}); err != nil {
		t.Fatal(err)
	}
	if err := r.gw.InsertPropertySamples(r.ctx, storage.PushWriter(), []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: r.service,
		Key: "power-state", Value: "own-whole", Source: "feed", TS: now}}); err != nil {
		t.Fatal(err)
	}
	record := r.rec(t, "zr-1")
	mb, err := r.gw.ListMetricBuckets(r.ctx, "component", "meetings-cloud", "light-source-hours", &record, 4*time.Hour, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range mb.Buckets {
		if b.Count != 0 {
			t.Errorf("the platform's light-source-hours buckets at zr-1 hold %+v, a value it keeps about proj-1", b)
		}
	}
	pb, err := r.gw.ListPropertyBuckets(r.ctx, "component", "meetings-cloud", "power-state", &record, 4*time.Hour, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if pb.CarriedIn != nil {
		t.Errorf("the platform's power-state buckets at zr-1 carry in %q, a value it keeps about proj-1", *pb.CarriedIn)
	}
	for _, b := range pb.Buckets {
		if b.Count != 0 {
			t.Errorf("the platform's power-state buckets at zr-1 hold %+v, a value it keeps about proj-1", b)
		}
	}
	if v, err := r.gw.PropertyCarriedIn(r.ctx, "component", "meetings-cloud", "power-state", &record, time.Hour); err != nil || v != nil {
		t.Errorf("the platform's power-state at zr-1 carries in %v (%v), want nothing", v, err)
	}
	// Unnamed, the one instance is the platform's own: the record is no second.
	if mb, err := r.gw.ListMetricBuckets(r.ctx, "component", "meetings-cloud", "light-source-hours", nil, 4*time.Hour, time.Hour); err != nil || mb.Instance != "" {
		t.Errorf("the platform's unnamed light-source-hours read = %q (%v), want its own instance", mb.Instance, err)
	}
	if pb, err := r.gw.ListPropertyBuckets(r.ctx, "component", "meetings-cloud", "power-state", nil, 4*time.Hour, time.Hour); err != nil || pb.Instance != "" {
		t.Errorf("the platform's unnamed power-state read = %q (%v), want its own instance", pb.Instance, err)
	}
}

// A quiet system is passed over only while nothing its rules read moves
// (#3820): a member's property the platform keeps under a record is one of
// those inputs, so a new value of it is evaluated on the next tick, not when
// the remembered fingerprint lapses.
func TestASystemIsNotPassedOverWhenAKeptPropertyMoves(t *testing.T) {
	t.Parallel()
	r := newRecordRig(t)
	spec := storage.SystemEventRuleSpec{ComponentRead: scope.Set{All: true}, SystemRead: scope.Set{All: true}, Name: "lamp-off",
		FireCriteria: sp(`slot.projection["power-state"] == "off"`), Severity: sp("high")}
	if _, err := createBoundRule(r.ctx, r.gw, "classroom-std", spec); err != nil {
		t.Fatal(err)
	}
	acct := &skipAccount{}
	ctx := storage.WithEvalAccount(r.ctx, acct)
	tick := func() {
		t.Helper()
		if _, err := r.gw.CalcTick(ctx); err != nil {
			t.Fatal(err)
		}
	}
	for range 3 {
		r.keepProperty(t, "power-state", "on", time.Now().UTC())
		tick()
	}
	// the skip is seen working before the value moves
	r.keepProperty(t, "power-state", "on", time.Now().UTC())
	_, skipped := acct.counts()
	tick()
	if _, got := acct.counts(); got <= skipped {
		t.Fatalf("a repeated kept reading skipped no system, want room-101 passed over (the skip must still work)")
	}
	r.keepProperty(t, "power-state", "off", time.Now().UTC())
	tick()
	if got := r.openOn(t, "room-101"); len(got) != 1 || got[0] != "lamp-off high" {
		t.Errorf("room-101's open alarms = %v a tick after the kept power-state went off, want lamp-off: the system was passed over", got)
	}
}

// Ending a relationship ends the streaks its record held on the component,
// but never one whose sustain has already run out (#3820): what the sweep
// owed the component is paid first, while the record still describes it, so
// the alarm it owed opens. The record's value was all it stood on, so it then
// clears with the link (link_ended).
func TestEndingALinkPaysAStreakAlreadyDue(t *testing.T) {
	t.Parallel()
	r := newRecordRig(t)
	if _, err := r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: "left-on", SampleKey: "power-state",
		Fire: exprCriteria(`value == "on"`), FireSustain: time.Hour, Severity: "warning", FireEventType: "rule-fired"}, r.all); err != nil {
		t.Fatal(err)
	}
	bindComponents(t, r.gw, "left-on", r.projectorN)
	r.keepProperty(t, "power-state", "on", time.Now().UTC())
	r.tick(t)
	streaks := `select s.since::text from component_event_rule_state s join component_event_rule e on e.id = s.rule_id
		where e.name = 'left-on' and s.component_id = $1::uuid`
	if got := r.rows(t, streaks, r.projector); len(got) != 1 {
		t.Fatalf("proj-1 holds streaks %v, want the one the platform's value started", got)
	}
	// the hour ran out, and no sweep has come by yet
	r.exec(t, `update component_event_rule_state set since = since - interval '2 hours' where component_id = $1::uuid`, r.projector)
	// A person ends it: the clear is theirs, written after the owed fire.
	zeros := make([]byte, 32)
	if err := r.gw.UpsertRole(r.ctx, storage.Role{Name: "owner", Official: true, Permissions: []string{"*:*"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.gw.BootstrapOwner(r.ctx, storage.OwnerSpec{Username: "root", SecretHash: zeros, Prefix: "root0000"}); err != nil {
		t.Fatal(err)
	}
	root, err := r.gw.AuthenticateBearer(r.ctx, zeros)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.gw.EndRelationship(r.ctx, root.ID, r.rel, allRelScopes()); err != nil {
		t.Fatal(err)
	}
	if got := r.rows(t, `select coalesce(a.cleared_reason, 'open') from alarm a where a.component_id = $1::uuid`, r.projector); len(got) != 1 || got[0] != storage.ClearReasonLinkEnded {
		t.Errorf("proj-1's alarms = %v after the link ended past the sustain, want left-on, which the sweep owed, cleared with the link", got)
	}
	if got := r.rows(t, streaks, r.projector); len(got) != 0 {
		t.Errorf("proj-1 holds streaks %v after the record left it, want none", got)
	}
}

// Deleting the service takes its relationships with it, and each goes as an
// ended link goes (#3820): an alarm that stood on the record's value alone
// clears with the reason link_ended, rather than staying open with nothing
// left that could clear it.
func TestDeletingTheServiceClearsAnAlarmItsRecordAloneHeld(t *testing.T) {
	t.Parallel()
	r := newRecordRig(t)
	if _, err := r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: "lamp-on", SampleKey: "power-state",
		Fire: exprCriteria(`value == "on"`), Severity: "warning", FireEventType: "rule-fired"}, r.all); err != nil {
		t.Fatal(err)
	}
	bindComponents(t, r.gw, "lamp-on", r.projectorN)
	r.keepProperty(t, "power-state", "on", time.Now().UTC())
	r.tick(t)
	alarms := `select coalesce(a.cleared_reason, 'open') from alarm a where a.component_id = $1::uuid`
	if got := r.rows(t, alarms, r.projector); len(got) != 1 || got[0] != "open" {
		t.Fatalf("proj-1's alarms = %v, want lamp-on open from the platform's value", got)
	}
	if err := r.gw.DeleteComponent(r.ctx, "", "meetings-cloud", r.all, r.all); err != nil {
		t.Fatal(err)
	}
	if got := r.rows(t, alarms, r.projector); len(got) != 1 || got[0] != storage.ClearReasonLinkEnded {
		t.Errorf("proj-1's alarms = %v after the service was deleted, want lamp-on cleared with the link", got)
	}
	firings := `select 1 from component_event_rule_firing where component_id = $1::uuid`
	if got := r.rows(t, firings, r.projector); len(got) != 0 {
		t.Errorf("proj-1 holds %d firings after the service was deleted, want none", len(got))
	}
}

// keepPropertyFor is keepProperty for any record the platform keeps, through
// the relationship rel that links it.
func (r *recordRig) keepPropertyFor(t *testing.T, owner, rel, record, key, v string) {
	t.Helper()
	if err := r.gw.InsertPropertySamples(r.ctx, storage.PushWriter(), []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: owner,
		Key: key, Instance: r.rec(t, record), Value: v, Source: "feed", TS: time.Now().UTC(), Record: &storage.KeptRecord{Relationship: rel}}}); err != nil {
		t.Fatalf("keep %s of %s = %q: %v", key, record, v, err)
	}
}

// advisoryLocks is how many advisory locks are held in the rig's database.
func (r *recordRig) advisoryLocks(t *testing.T) int {
	t.Helper()
	got := r.rows(t, `select count(*)::text from pg_locks where locktype = 'advisory' and granted
		and database = (select oid from pg_database where datname = current_database())`)
	n, err := strconv.Atoi(got[0])
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// Deleting a service that links many records ends the links a few rule
// series at a time (#3820): one transaction locking every series would fill
// Postgres's shared lock table ("out of shared memory"). Each part settles
// what its records held, so every alarm a record alone held clears, however
// many parts the delete took.
func TestDeletingAServiceSettlesItsLinksAFewSeriesAtATime(t *testing.T) {
	t.Parallel()
	r := newRecordRig(t)
	// Four devices, each reaching two rule series: lamp-on, and the
	// not-listed-by-service rule their product binds (an end locks the series
	// of every rule bound to its component, #3820). proj-1's product binds
	// more, so its link is ended first.
	if err := r.gw.EndRelationship(r.ctx, "", r.rel, allRelScopes()); err != nil {
		t.Fatal(err)
	}
	var comps, rels []string
	for i, name := range []string{"dev-a", "dev-b", "dev-c", "dev-d"} {
		if _, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: name}, r.all, r.all, r.all, r.all, r.all); err != nil {
			t.Fatal(err)
		}
		rel, err := r.gw.CreateRelationship(r.ctx, "", manage("meetings-cloud", "zr-"+strconv.Itoa(i+2), name), allRelScopes())
		if err != nil {
			t.Fatal(err)
		}
		comps, rels = append(comps, name), append(rels, rel.ID)
	}
	if _, err := r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: "lamp-on", SampleKey: "power-state",
		Fire: exprCriteria(`value == "on"`), Severity: "warning", FireEventType: "rule-fired"}, r.all); err != nil {
		t.Fatal(err)
	}
	bindComponents(t, r.gw, "lamp-on", comps...)
	for i, rel := range rels {
		r.keepPropertyFor(t, r.service, rel, "zr-"+strconv.Itoa(i+2), "power-state", "on")
	}
	r.tick(t)
	alarms := `select coalesce(a.cleared_reason, 'open') from alarm a join component c on c.id = a.component_id where c.name = any($1) order by 1`
	if got := r.rows(t, alarms, comps); len(got) != 4 || got[0] != "open" || got[3] != "open" {
		t.Fatalf("the components' alarms = %v, want lamp-on open on all four from the platform's values", got)
	}
	r.gw.ExportSetLinkSeriesCap(1)
	var parts, most int
	r.gw.ExportSetLinkHook(func(stage string) {
		if stage == "locked" {
			parts++
			most = max(most, r.advisoryLocks(t))
		}
	})
	if err := r.gw.DeleteComponent(r.ctx, "", "meetings-cloud", r.all, r.all); err != nil {
		t.Fatal(err)
	}
	r.gw.ExportSetLinkHook(nil)
	// One link's two series locks a part, the shared lock that holds the
	// rules' keys, and the label and member locks a component's delete takes.
	if parts < 4 || most > 5 {
		t.Errorf("the delete locked its four links' series in %d parts, holding at most %d advisory locks, want four parts of one link each", parts, most)
	}
	if got := r.rows(t, alarms, comps); len(got) != 4 || slices.ContainsFunc(got, func(s string) bool { return s != storage.ClearReasonLinkEnded }) {
		t.Errorf("the components' alarms = %v after the service was deleted, want all four cleared with their links", got)
	}
	if got := r.rows(t, `select name from component where name = 'meetings-cloud'`); len(got) != 0 {
		t.Errorf("meetings-cloud is still there after its delete")
	}
	if got := r.rows(t, `select 1 from component_event_rule_firing`); len(got) != 0 {
		t.Errorf("%d firings left after the service was deleted, want none", len(got))
	}
	// Each part commits on its own, so each names who ended its links.
	audited := r.rows(t, `select resource_id from audit_log where verb = 'end' and resource = 'relationship' and resource_id = any($1) order by 1`, rels)
	if want := slices.Sorted(slices.Values(rels)); !slices.Equal(audited, want) {
		t.Errorf("audited relationship ends = %v, want one for each of %v", audited, want)
	}
}

// An outpost's platform component can be the service end of a relationship.
// Deleting the outpost deletes that component, and its links go as a
// service's links go (#3820): an alarm its record alone held clears.
func TestDeletingAnOutpostClearsAnAlarmItsPlatformRecordAloneHeld(t *testing.T) {
	t.Parallel()
	r := newRecordRig(t)
	o, err := r.gw.CreateOutpost(r.ctx, "", storage.OutpostSpec{Name: "edge-1"}, r.all, r.all)
	if err != nil {
		t.Fatal(err)
	}
	if o.PlatformComponentID == nil {
		t.Fatal("edge-1 has no platform component")
	}
	if _, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: "dev-a"}, r.all, r.all, r.all, r.all, r.all); err != nil {
		t.Fatal(err)
	}
	rel, err := r.gw.CreateRelationship(r.ctx, "", manage("edge-1", "zr-9", "dev-a"), allRelScopes())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: "lamp-on", SampleKey: "power-state",
		Fire: exprCriteria(`value == "on"`), Severity: "warning", FireEventType: "rule-fired"}, r.all); err != nil {
		t.Fatal(err)
	}
	bindComponents(t, r.gw, "lamp-on", "dev-a")
	r.keepPropertyFor(t, *o.PlatformComponentID, rel.ID, "zr-9", "power-state", "on")
	r.tick(t)
	alarms := `select coalesce(a.cleared_reason, 'open') from alarm a join component c on c.id = a.component_id where c.name = 'dev-a'`
	if got := r.rows(t, alarms); len(got) != 1 || got[0] != "open" {
		t.Fatalf("dev-a's alarms = %v, want lamp-on open from edge-1's value", got)
	}
	if err := r.gw.DeleteOutpost(r.ctx, "", "edge-1", r.all, r.all, allSecrets); err != nil {
		t.Fatal(err)
	}
	if got := r.rows(t, alarms); len(got) != 1 || got[0] != storage.ClearReasonLinkEnded {
		t.Errorf("dev-a's alarms = %v after the outpost was deleted, want lamp-on cleared with the link", got)
	}
}

// A rule moved onto a record's key while a link ends waits for the end
// (#3820). The end locks the series of every rule on the keys the record
// carries. A rule moved there after it read them, and judged before it
// commits, would raise from the record's value on a series the end never
// settles: an alarm nothing could clear. A rule made on the key is the same
// write.
func TestARuleMadeWhileALinkEndsWaitsForTheEnd(t *testing.T) {
	t.Parallel()
	r := newRecordRig(t)
	if _, err := r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: "lamp-on", SampleKey: "call-state",
		Fire: exprCriteria(`value == "on"`), Severity: "warning", FireEventType: "rule-fired"}, r.all); err != nil {
		t.Fatal(err)
	}
	bindComponents(t, r.gw, "lamp-on", r.projectorN)
	// The projector's product declares power-state, so the rule's binding
	// still fits it once the rule moves there.
	r.exec(t, `insert into product_property (product_id, property_type_id)
		select c.product_id, pt.id from component c, property_type pt where c.id = $1::uuid and pt.name = 'power-state'`, r.projector)
	r.keepProperty(t, "power-state", "on", time.Now().UTC())
	r.tick(t)
	created := make(chan error, 1)
	var once sync.Once
	r.gw.ExportSetLinkHook(func(stage string) {
		if stage != "reach" {
			return
		}
		once.Do(func() {
			go func() {
				_, err := r.gw.UpdateEventRule(r.ctx, "", "lamp-on", storage.EventRulePatch{SampleKey: new("power-state")}, r.all)
				created <- err
			}()
			// The move either finishes or waits on a lock the end holds.
			for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
				if len(created) > 0 {
					break
				}
				if waits := r.rows(t, `select 1 from pg_locks where not granted
					and database = (select oid from pg_database where datname = current_database())`); len(waits) > 0 {
					break
				}
			}
			r.tick(t)
		})
	})
	if err := r.gw.EndRelationship(r.ctx, "", r.rel, allRelScopes()); err != nil {
		t.Fatal(err)
	}
	r.gw.ExportSetLinkHook(nil)
	select {
	case err := <-created:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the rule was never made")
	}
	r.tick(t)
	if got := r.rows(t, `select a.id::text from alarm a where a.component_id = $1::uuid and a.cleared_at is null`, r.projector); len(got) != 0 {
		t.Errorf("proj-1 has %d open alarms after the link ended, want none: the record's value no longer describes it", len(got))
	}
	if got := r.rows(t, `select 1 from component_event_rule_firing where component_id = $1::uuid`, r.projector); len(got) != 0 {
		t.Errorf("proj-1 holds %d firings after the link ended, want none", len(got))
	}
}

// A batch reads a record's value before it takes any lock. A link that ends
// between that read and the batch's judging is settled by the end, and the
// batch does not then raise from the value it read (#3820): its alarm would
// stand on a record no longer linked, with nothing left that could clear it.
func TestABatchDoesNotRaiseFromARecordWhoseLinkEndedAfterItsRead(t *testing.T) {
	t.Parallel()
	r := newRecordRig(t)
	if _, err := r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: "lamp-on", SampleKey: "power-state",
		Fire: exprCriteria(`value == "on"`), Severity: "warning", FireEventType: "rule-fired"}, r.all); err != nil {
		t.Fatal(err)
	}
	bindComponents(t, r.gw, "lamp-on", r.projectorN)
	var once sync.Once
	var endErr error
	r.gw.ExportSetBatchHook(func(stage string) error {
		if stage == "read" {
			once.Do(func() { endErr = r.gw.EndRelationship(r.ctx, "", r.rel, allRelScopes()) })
		}
		return nil
	})
	r.keepProperty(t, "power-state", "on", time.Now().UTC())
	r.tick(t)
	r.gw.ExportSetBatchHook(nil)
	if endErr != nil {
		t.Fatal(endErr)
	}
	if got := r.rows(t, `select coalesce(a.cleared_reason, 'open') from alarm a where a.component_id = $1::uuid and a.cleared_at is null`, r.projector); len(got) != 0 {
		t.Errorf("proj-1's open alarms = %v, want none: the link ended before the batch judged the record's value", got)
	}
	if got := r.rows(t, `select 1 from component_event_rule_firing where component_id = $1::uuid`, r.projector); len(got) != 0 {
		t.Errorf("proj-1 holds %d firings, want none", len(got))
	}
}

// The views read follows the relationship as every other read does (#3820):
// a view of the service shows none of what it keeps under a record (that is
// the component's, held to the reader's scope of the component), and a view
// of the component shows it, as its own, in raw points, buckets and changes.
func TestTheViewsReadFollowsTheRelationship(t *testing.T) {
	t.Parallel()
	r := newRecordRig(t)
	mustExec(t, connectDSN(t, r.dsn), `update manages_relationship set created_at = now() - interval '1 hour' where id = $1`, r.rel)
	now := time.Now().UTC().Add(-time.Minute)
	r.keepMetric(t, "light-source-hours", 4242.125, now)
	r.keepProperty(t, "power-state", "kept-linked", now)
	from := now.Add(-2 * time.Hour)
	bind := func(ref string, p tail.Lane, key string, step time.Duration) storage.ViewBinding {
		return storage.ViewBinding{Primitive: p, Kind: "component", Refs: []string{ref}, Keys: []string{key}, From: from, Step: step, Read: r.all}
	}
	read := func(ref string) []storage.ViewResult {
		t.Helper()
		snap, err := r.gw.ReadViews(r.ctx, []storage.ViewBinding{
			bind(ref, tail.LaneMetric, "light-source-hours", 0),
			bind(ref, tail.LaneMetric, "light-source-hours", time.Hour),
			bind(ref, tail.LaneProperty, "power-state", 0),
		})
		if err != nil {
			t.Fatal(err)
		}
		return snap.Results
	}
	svc := read("meetings-cloud")
	if len(svc[0].Metric) != 0 || len(svc[1].Metric) != 0 || len(svc[2].Property) != 0 {
		t.Errorf("the platform's view shows what it keeps about proj-1: points %+v, buckets %+v, changes %+v", svc[0].Metric, svc[1].Metric, svc[2].Property)
	}
	comp := read(r.projectorN)
	if m := comp[0].Metric; len(m) != 1 || m[0].Instance != "" || len(m[0].Points) != 1 || m[0].Points[0].Value != 4242.125 {
		t.Errorf("proj-1's view points = %+v, want the platform's 4242.125 as its own", m)
	}
	if m := comp[1].Metric; len(m) != 1 || m[0].Instance != "" {
		t.Errorf("proj-1's view buckets = %+v, want one series of its own", m)
	} else {
		n := int64(0)
		for _, b := range m[0].Buckets {
			n += b.Count
		}
		if n != 1 {
			t.Errorf("proj-1's view buckets hold %d samples, want the platform's one", n)
		}
	}
	if p := comp[2].Property; len(p) != 1 || p[0].Instance != "" || len(p[0].Points) != 1 || p[0].Points[0].Value != "kept-linked" {
		t.Errorf("proj-1's view changes = %+v, want the platform's kept-linked as its own", p)
	}
}

// A system's Events and Logs tabs follow the relationship as a member's own
// reads do (#3820): when the service is itself a member, what it keeps under
// a record is not read as the service's, and shows once, as the component's
// the record describes, only to a reader of that component.
func TestASystemsEventsAndLogsFollowTheRelationship(t *testing.T) {
	t.Parallel()
	r := newRecordRig(t)
	if err := r.gw.AddMember(r.ctx, "", "room-101", "meetings-cloud", r.all, r.all, r.all, r.all); err != nil {
		t.Fatal(err)
	}
	mustExec(t, connectDSN(t, r.dsn), `update manages_relationship set created_at = now() - interval '1 hour' where id = $1`, r.rel)
	now := time.Now().UTC().Add(-time.Minute)
	if err := r.gw.InsertEvents(r.ctx, storage.PushWriter(), []storage.EventWrite{
		{OwnerKind: "component", OwnerID: r.service, Key: "call-started", Instance: r.rec(t, "zr-1"), Message: "kept-call", Source: "feed", TS: now,
			Record: &storage.KeptRecord{Relationship: r.rel}},
		{OwnerKind: "component", OwnerID: r.service, Key: "call-started", Message: "own-call", Source: "feed", TS: now},
	}); err != nil {
		t.Fatal(err)
	}
	if err := r.gw.InsertLogLines(r.ctx, []storage.LogLineWrite{
		{OwnerKind: "component", OwnerID: r.service, Instance: r.rec(t, "zr-1"), Source: "kept-feed", Message: "kept-line", TS: now},
		{OwnerKind: "component", OwnerID: r.service, Source: "own-feed", Message: "own-line", TS: now},
	}); err != nil {
		t.Fatal(err)
	}
	read := func(compRead scope.Set) (events, lines, sources []string) {
		t.Helper()
		ev, err := r.gw.ListSystemEvents(r.ctx, r.sysID, storage.Trailing(time.Hour), 50, storage.EventFilter{}, compRead)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range ev {
			events = append(events, e.Message+"@"+e.Owner)
		}
		ls, err := r.gw.ListSystemLogs(r.ctx, r.sysID, storage.Trailing(time.Hour), 50, storage.LogFilter{}, compRead)
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range ls {
			lines = append(lines, l.Message+"@"+l.Component)
		}
		if sources, err = r.gw.ListSystemLogSources(r.ctx, r.sysID, storage.Trailing(time.Hour), compRead); err != nil {
			t.Fatal(err)
		}
		return events, lines, sources
	}
	ev, ls, src := read(scope.Set{IDs: []string{r.service}})
	if !slices.Equal(ev, []string{"own-call@meetings-cloud"}) || !slices.Equal(ls, []string{"own-line@meetings-cloud"}) || !slices.Equal(src, []string{"own-feed"}) {
		t.Errorf("a reader of the platform alone reads events %v, lines %v, sources %v; want only the platform's own", ev, ls, src)
	}
	ev, ls, src = read(r.all)
	if !slices.Contains(ev, "kept-call@"+r.projectorN) || slices.Contains(ev, "kept-call@meetings-cloud") {
		t.Errorf("a reader of both reads events %v; want kept-call once, on %s", ev, r.projectorN)
	}
	if !slices.Contains(ls, "kept-line@"+r.projectorN) || slices.Contains(ls, "kept-line@meetings-cloud") {
		t.Errorf("a reader of both reads lines %v; want kept-line once, on %s", ls, r.projectorN)
	}
	if !slices.Contains(src, "kept-feed") {
		t.Errorf("a reader of both reads sources %v; want kept-feed among them", src)
	}
}

// Ending a link writes a row that names the service, and deleting the service
// ends its links and then takes its row (#3820). Neither waits on the other
// while it holds what the other wants (Locking): the end is held here after it
// has the link, and the delete starts behind it.
func TestALinkEndAndAServiceDeleteNeverWaitOnEachOther(t *testing.T) {
	t.Parallel()
	r := newRecordRig(t)
	r.ruledRecord(t)
	gw := patientGateway(t, r.ctx, r.dsn)
	bothFinish(t, r.ctx, r.dsn, `select 1 from component_event_rule where name = 'left-on' for update`, nil,
		func(ctx context.Context) error { return gw.EndRelationship(ctx, "", r.rel, allRelScopes()) },
		func(ctx context.Context) error {
			return gw.DeleteComponent(ctx, "", "meetings-cloud", r.all, r.all)
		})
}

// A link that ends while its record first reports a key leaves no alarm on
// that key behind (#3820). The end reads which rule series the record
// reaches before the batch that brings the key commits, so it takes the
// series of every rule bound to the component, not only those on keys the
// record already carries: the batch waits for the end, then judges no value
// of a link that has ended.
func TestALinkEndingAsItsRecordFirstReportsAKeyLeavesNoAlarm(t *testing.T) {
	t.Parallel()
	r := newRecordRig(t)
	r.exec(t, `insert into product_property (product_id, property_type_id)
		select c.product_id, pt.id from component c, property_type pt where c.id = $1::uuid and pt.name = 'power-state'
		on conflict do nothing`, r.projector)
	if _, err := r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: "lamp-on", SampleKey: "power-state",
		Fire: exprCriteria(`value == "on"`), Severity: "warning", FireEventType: "rule-fired"}, r.all); err != nil {
		t.Fatal(err)
	}
	bindComponents(t, r.gw, "lamp-on", r.projectorN)
	landed := make(chan error, 1)
	var once sync.Once
	r.gw.ExportSetLinkHook(func(stage string) {
		if stage != "reach" {
			return
		}
		once.Do(func() {
			go func() {
				err := r.gw.InsertPropertySamples(r.ctx, storage.PushWriter(), []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: r.service,
					Key: "power-state", Instance: r.rec(t, "zr-1"), Value: "on", Source: "feed", TS: time.Now().UTC(), Record: &storage.KeptRecord{Relationship: r.rel}}})
				if err == nil {
					_, err = r.gw.CalcTick(r.ctx)
				}
				landed <- err
			}()
			// The batch either finishes or waits on a lock the end holds.
			for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
				if len(landed) > 0 {
					break
				}
				if waits := r.rows(t, `select 1 from pg_locks where not granted
					and database = (select oid from pg_database where datname = current_database())`); len(waits) > 0 {
					break
				}
			}
		})
	})
	if err := r.gw.EndRelationship(r.ctx, "", r.rel, allRelScopes()); err != nil {
		t.Fatal(err)
	}
	r.gw.ExportSetLinkHook(nil)
	select {
	case err := <-landed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the batch never landed")
	}
	r.tick(t)
	if got := r.rows(t, `select a.id::text from alarm a where a.component_id = $1::uuid and a.cleared_at is null`, r.projector); len(got) != 0 {
		t.Errorf("proj-1 has %d open alarms after the link ended, want none: the record's value no longer describes it", len(got))
	}
	if got := r.rows(t, `select 1 from component_event_rule_firing where component_id = $1::uuid`, r.projector); len(got) != 0 {
		t.Errorf("proj-1 holds %d firings after the link ended, want none", len(got))
	}
}

// Ending a record's link leaves alone what the component's own values hold
// (#3820). An end locks the series of every rule bound to the component, but
// it settles only those on a key the record carries: a streak on another key
// goes on from when it began.
func TestEndingALinkLeavesTheComponentsOwnStreaks(t *testing.T) {
	t.Parallel()
	r := newRecordRig(t)
	if _, err := r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: "left-on", SampleKey: "power-state",
		Fire: exprCriteria(`value == "on"`), FireSustain: time.Hour, Severity: "warning", FireEventType: "rule-fired"}, r.all); err != nil {
		t.Fatal(err)
	}
	bindComponents(t, r.gw, "left-on", r.projectorN)
	r.keepMetric(t, "light-source-hours", 150, time.Now().UTC())
	if err := r.gw.InsertPropertySamples(r.ctx, storage.PushWriter(), []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: r.projector,
		Key: "power-state", Value: "on", Source: "feed", TS: time.Now().UTC()}}); err != nil {
		t.Fatal(err)
	}
	r.tick(t)
	streak := `select s.since::text from component_event_rule_state s join component_event_rule e on e.id = s.rule_id
		where e.name = 'left-on' and s.component_id = $1::uuid`
	before := r.rows(t, streak, r.projector)
	if len(before) != 1 {
		t.Fatalf("proj-1 holds streaks %v, want the one its own value started", before)
	}
	if err := r.gw.EndRelationship(r.ctx, "", r.rel, allRelScopes()); err != nil {
		t.Fatal(err)
	}
	if got := r.rows(t, streak, r.projector); !slices.Equal(got, before) {
		t.Errorf("proj-1's own streak = %v after a record that never reported its key left, want %v", got, before)
	}
}

// A push may name a record's instance itself, with no relationship beside it.
// The row lands among the record's rows, so its time is held to the server's
// clock as theirs is (#3820, ADR-3820 point 10): dated a year ahead, it would
// outrank every report about the record's next component until then.
func TestARowPushedToARecordsInstanceIsHeldToTheClock(t *testing.T) {
	t.Parallel()
	r := newRecordRig(t)
	ahead := time.Now().UTC().AddDate(1, 0, 0)
	if err := r.gw.InsertPropertySamples(r.ctx, storage.PushWriter(), []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: r.service,
		Key: "power-state", Instance: r.rec(t, "zr-1"), Value: "on", Source: "feed", TS: ahead}}); err != nil {
		t.Fatal(err)
	}
	if err := r.gw.EndRelationship(r.ctx, "", r.rel, allRelScopes()); err != nil {
		t.Fatal(err)
	}
	next, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: "proj-2"}, r.all, r.all, r.all, r.all, r.all)
	if err != nil {
		t.Fatal(err)
	}
	rel, err := r.gw.CreateRelationship(r.ctx, "", manage("meetings-cloud", "zr-1", next.Name), allRelScopes())
	if err != nil {
		t.Fatal(err)
	}
	r.keepPropertyFor(t, r.service, rel.ID, "zr-1", "power-state", "off")
	v, err := r.gw.LatestValue(r.ctx, "component", next.Name, "power-state", "", "observed", r.all)
	if err != nil || v == nil || string(v.Value) != `"off"` {
		t.Errorf("proj-2's power state = %+v (%v), want its own report, off, not the value pushed with a time a year ahead", v, err)
	}
}

// A value an older release stored on the component from the platform, and that
// the upgrade could not move, has the same observer as what the platform keeps
// now (#3820). The newer of the two speaks for that observer: an alarm the old
// value raised clears once the platform reports otherwise, and the component's
// page shows one value, not two.
func TestAnOlderStoredValueGivesWayToWhatThePlatformKeepsNow(t *testing.T) {
	t.Parallel()
	r := newRecordRig(t)
	if _, err := r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: "lamp-on", SampleKey: "power-state",
		Fire: exprCriteria(`value == "on"`), Severity: "warning", FireEventType: "rule-fired"}, r.all); err != nil {
		t.Fatal(err)
	}
	r.exec(t, `insert into property (ts, owner_kind, component_id, property_type_id, instance, value, provenance, source, upstream_component_id)
		values (now() - interval '1 hour', 'component', $1, (select id from property_type where name = 'power-state'), '', '"on"', 'observed', 'meetings-cloud/feed', $2)`,
		r.projector, r.service)
	r.exec(t, `with s as (insert into metric_series (metric_type_id, owner_kind, component_id, provenance, source, upstream_component_id)
			values ((select id from metric_type where name = 'light-source-hours'), 'component', $1, 'observed', 'meetings-cloud/feed', $2) returning id)
		insert into metric (series_id, ts, value) select id, now() - interval '1 minute', 7 from s`, r.projector, r.service)
	bindComponents(t, r.gw, "lamp-on", r.projectorN)
	r.tick(t)
	open := `select a.id::text from alarm a where a.component_id = $1::uuid and a.cleared_at is null`
	if got := r.rows(t, open, r.projector); len(got) != 1 {
		t.Fatalf("proj-1's open alarms = %v, want lamp-on from the value stored on it", got)
	}
	r.keepProperty(t, "power-state", "off", time.Now().UTC())
	r.keepMetric(t, "light-source-hours", 8, time.Now().UTC())
	r.tick(t)
	if got := r.rows(t, open, r.projector); len(got) != 0 {
		t.Errorf("proj-1's open alarms = %v after the platform reported off, want none", got)
	}
	// Another service's record says off too, and its link ends: the end
	// evaluates the rule again on what the component still reads.
	other, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: "other-cloud"}, r.all, r.all, r.all, r.all, r.all)
	if err != nil {
		t.Fatal(err)
	}
	rel, err := r.gw.CreateRelationship(r.ctx, "", manage("other-cloud", "zr-9", r.projectorN), allRelScopes())
	if err != nil {
		t.Fatal(err)
	}
	r.keepPropertyFor(t, other.ID, rel.ID, "zr-9", "power-state", "on")
	r.tick(t)
	if got := r.rows(t, open, r.projector); len(got) != 1 {
		t.Fatalf("proj-1's open alarms = %v, want lamp-on from the other service", got)
	}
	if err := r.gw.EndRelationship(r.ctx, "", rel.ID, allRelScopes()); err != nil {
		t.Fatal(err)
	}
	if got := r.rows(t, open, r.projector); len(got) != 0 {
		t.Errorf("proj-1's open alarms = %v once the other service's link ended, want none: the platform says off, and the older value stored on it is not a second voice", got)
	}
	for key, want := range map[string]string{"power-state": `"off"`, "light-source-hours": "8"} {
		keys, err := r.gw.ComponentInstances(r.ctx, r.projectorN, key, r.all)
		if err != nil {
			t.Fatal(err)
		}
		if len(keys) != 1 || len(keys[0].Instances) != 1 || string(keys[0].Instances[0].Value) != want {
			t.Errorf("proj-1's %s = %+v, want the one value %s from meetings-cloud/feed", key, keys, want)
		}
	}
}

// A landing that evaluates its samples (the bench's reference) asks once which
// of its components a record links to (#3820), not once for each sample: a
// batch brings many samples of one component, and the answer is the same for
// all of them.
func TestALandingAsksOnceWhichComponentsARecordLinks(t *testing.T) {
	t.Parallel()
	r := newRecordRig(t)
	if _, err := r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: "left-on", SampleKey: "power-state",
		Fire: exprCriteria(`value == "on"`), FireSustain: time.Hour, Severity: "warning", FireEventType: "rule-fired"}, r.all); err != nil {
		t.Fatal(err)
	}
	bindComponents(t, r.gw, "left-on", r.projectorN)
	counter := querycount.New()
	gw, err := storage.NewPG(r.ctx, r.dsn, storage.WithQueryTracer(counter))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	reference, err := gw.Evaluator("per-mark-serial")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	batch := storage.IngestBatch{Writer: storage.PushWriter()}
	for i := range 20 {
		batch.Properties = append(batch.Properties, storage.PropertySampleWrite{OwnerKind: "component", OwnerID: r.projector,
			Key: "power-state", Source: "feed", Value: []string{"on", "off"}[i%2], TS: now.Add(time.Duration(i-20) * time.Second)})
	}
	counter.Reset()
	if res, err := reference.Land(r.ctx, batch); err != nil || !res.Landed {
		t.Fatalf("land the batch: %+v, %v", res, err)
	}
	asked := 0
	for _, sql := range counter.Statements() {
		if strings.Contains(sql, "bool_or(r.ended_at is null)") {
			asked++
		}
	}
	if asked != 1 {
		t.Errorf("a batch of 20 samples of one component asked %d times which components a record links to, want once", asked)
	}
}

// The rules' own drift check reads the rows that arrived since it last ran,
// and one a service keeps under a linked record is evaluated on the component
// it describes (#3820). Here the alarm its value raised is lost, so only that
// check can raise it again.
func TestTheDriftCheckFindsALinkedRecordsValue(t *testing.T) {
	t.Parallel()
	r := newRecordRig(t)
	if _, err := r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: "lamp-on", SampleKey: "power-state",
		Fire: exprCriteria(`value == "on"`), Severity: "warning", FireEventType: "rule-fired"}, r.all); err != nil {
		t.Fatal(err)
	}
	bindComponents(t, r.gw, "lamp-on", r.projectorN)
	r.tick(t)
	state := &storage.RuleReconcileState{}
	if err := r.gw.ReconcileEventRules(r.ctx, state); err != nil {
		t.Fatal(err)
	}
	r.keepProperty(t, "power-state", "on", time.Now().UTC())
	r.tick(t)
	r.exec(t, `delete from component_event_rule_firing`)
	r.exec(t, `delete from alarm`)
	r.exec(t, `delete from component_event_due`)
	open := `select a.id::text from alarm a where a.component_id = $1::uuid and a.cleared_at is null`
	if got := r.rows(t, open, r.projector); len(got) != 0 {
		t.Fatalf("proj-1's open alarms = %v before the drift check, so it proves nothing", got)
	}
	if err := r.gw.ReconcileEventRules(r.ctx, state); err != nil {
		t.Fatal(err)
	}
	if got := r.rows(t, open, r.projector); len(got) != 1 {
		t.Errorf("proj-1's open alarms = %v after the drift check, want lamp-on from the platform's on", got)
	}
}
