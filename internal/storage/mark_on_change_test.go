package storage_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest/querycount"
)

// A landing marks a rule's input for re-evaluation only when the landed value
// differs from the series' previous one (#3358): an unchanged sample moves
// nothing a rule reads, so its mark and the WAL behind it bought nothing. A
// rule that reads time, not only the value, is evaluated on its own schedule.

func echoSpec(name string, in rules.CalcInput) storage.CalcRuleSpec {
	return storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: name, OwnerKind: rules.OwnerComponent,
		Inputs: []rules.CalcInput{in}, Reduce: rules.CalcReduce{Expr: "max(t)"}, OutputKey: "avg-temp"}
}

// An unchanged value lands with no calc mark; a changed one, the first sample
// of a series, and one that brings back a series gone stale mark it.
func TestAnUnchangedValueMarksNoCalcRule(t *testing.T) {
	t.Parallel()
	r := newEvalRig(t)
	if _, err := r.create(echoSpec("echo", rules.CalcInput{Alias: "t", Key: "room-temperature"})); err != nil {
		t.Fatal(err)
	}
	r.metric("room-temperature", "", 20)
	if n := r.pending(); n != 1 {
		t.Fatalf("the first sample of a series left %d marks, want 1", n)
	}
	r.drain()
	r.metric("room-temperature", "", 20)
	if n := r.pending(); n != 0 {
		t.Fatalf("an unchanged value left %d marks, want none", n)
	}
	r.metric("room-temperature", "", 21)
	if n := r.pending(); n != 1 {
		t.Fatalf("a changed value left %d marks, want 1", n)
	}
	r.drain()
	// Another instance is its own series: its first sample marks.
	r.metric("room-temperature", "north", 21)
	if n := r.pending(); n != 1 {
		t.Fatalf("the first sample of another instance left %d marks, want 1", n)
	}
	r.drain()
	// A batch that carries the series twice with two values moved it.
	if err := r.gw.InsertMetricSamples(r.ctx, storage.PushWriter(), []storage.MetricSampleWrite{
		{OwnerKind: "component", OwnerID: r.comp, Key: "room-temperature", Value: 22, Source: "test", TS: time.Now().Add(-time.Second)},
		{OwnerKind: "component", OwnerID: r.comp, Key: "room-temperature", Value: 21, Source: "test", TS: time.Now()}}); err != nil {
		t.Fatal(err)
	}
	if n := r.pending(); n != 1 {
		t.Fatalf("a batch whose value moved and came back left %d marks, want 1", n)
	}
	r.drain()
	// A series whose previous sample is older than the staleness bound was
	// left out of the rule's list: the same value brings it back.
	if _, err := r.conn.Exec(r.ctx, `update metric set ts = ts - interval '3 hours' where series_id in (select id from metric_series where component_id = $1)`, r.comp); err != nil {
		t.Fatal(err)
	}
	r.metric("room-temperature", "", 21)
	if n := r.pending(); n != 1 {
		t.Fatalf("a value landing on a stale series left %d marks, want 1", n)
	}
}

// A windowed input depends on every sample in its window, not only on the
// newest value: each landing marks it.
func TestAnUnchangedValueStillMarksAWindowedCalcRule(t *testing.T) {
	t.Parallel()
	r := newEvalRig(t)
	if _, err := r.create(windowSpec("temp-5m", 300)); err != nil {
		t.Fatal(err)
	}
	r.metric("room-temperature", "", 20)
	r.drain()
	r.metric("room-temperature", "", 20)
	if n := r.pending(); n != 1 {
		t.Fatalf("an unchanged value on a windowed input left %d marks, want 1", n)
	}
}

// A property sample of a calc rule's input is not compared: a landing that
// reaches the rule marks it as before.
func TestAPropertySampleStillMarksACalcRule(t *testing.T) {
	t.Parallel()
	r := newEvalRig(t)
	if _, err := r.create(storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "flag", OwnerKind: rules.OwnerComponent,
		Inputs: []rules.CalcInput{{Alias: "b", Key: "busy-flag", Lane: rules.LaneProperty}}, Reduce: rules.CalcReduce{Expr: "any(b)"}, OutputKey: "in-call"}); err != nil {
		t.Fatal(err)
	}
	r.property("busy-flag", "true")
	if n := r.pending(); n != 1 {
		t.Fatalf("a property sample left %d marks, want 1", n)
	}
}

func dueRule(t *testing.T, f *healthFixture, spec storage.EventRuleSpec, components ...string) {
	t.Helper()
	if _, err := f.gw.CreateEventRule(context.Background(), "", spec, scope.Set{All: true}); err != nil {
		t.Fatal(err)
	}
	bindComponents(t, f.gw, spec.Name, components...)
}

// An unchanged value lands with no due mark, a changed one and the first
// sample of a series mark; a rule that reads an age, or that has a streak
// pending on the series, is marked by every landing.
func TestAnUnchangedValueWritesNoEventDueMark(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		spec      storage.EventRuleSpec
		value     float64 // the value landed twice
		wantAgain int     // due marks after the unchanged landing
	}{
		{"plain", storage.EventRuleSpec{FireEventType: "rule-fired", Name: "due-plain", SampleKey: "room-temperature", Fire: criteria("gt", 30), Severity: "warning", Message: "hot"}, 20, 0},
		{"age", storage.EventRuleSpec{FireEventType: "rule-fired", Name: "due-age", SampleKey: "room-temperature", Fire: rules.Criteria{Expr: "age >= 0 && value > 30"}, Severity: "warning", Message: "hot"}, 20, 1},
		{"streak", storage.EventRuleSpec{FireEventType: "rule-fired", Name: "due-streak", SampleKey: "room-temperature", Fire: criteria("gt", 30), FireSustain: time.Hour, Severity: "warning", Message: "hot"}, 35, 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f := newHealthFixture(t)
			ctx := context.Background()
			dueRule(t, f, c.spec, "bar-1")
			f.gw.EventKicks() // the server drives: a landing evaluates nothing itself
			land := func(v float64) {
				t.Helper()
				if err := insertMetrics(ctx, f.gw, []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: "bar-1", Key: "room-temperature", Value: v, TS: time.Now()}}); err != nil {
					t.Fatal(err)
				}
			}
			land(c.value)
			if n := dueMarks(t, f); n != 1 {
				t.Fatalf("the first sample of a series left %d due marks, want 1", n)
			}
			if err := f.gw.EventTick(ctx); err != nil {
				t.Fatal(err)
			}
			if n := dueMarks(t, f); n != 0 {
				t.Fatalf("the tick left %d due marks, want it spent", n)
			}
			land(c.value)
			if n := dueMarks(t, f); n != c.wantAgain {
				t.Fatalf("an unchanged value left %d due marks, want %d", n, c.wantAgain)
			}
			if err := f.gw.EventTick(ctx); err != nil {
				t.Fatal(err)
			}
			land(c.value + 1)
			if n := dueMarks(t, f); n != 1 {
				t.Fatalf("a changed value left %d due marks, want 1", n)
			}
		})
	}
}

// What a landing of unchanged samples costs in marking: statements that write
// marks, and the rows they write (#3358). The figures are logged so the PR
// can report them before and after.
func TestMarkingCostOfAnUnchangedLanding(t *testing.T) {
	t.Parallel()
	r := newEvalRig(t)
	if _, err := r.create(echoSpec("echo", rules.CalcInput{Alias: "t", Key: "room-temperature"})); err != nil {
		t.Fatal(err)
	}
	if _, err := r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{FireEventType: "rule-fired", Name: "cost-hot", SampleKey: "room-temperature",
		Fire: criteria("gt", 30), Severity: "warning", Message: "hot"}, scope.Set{All: true}); err != nil {
		t.Fatal(err)
	}
	bindComponents(t, r.gw, "cost-hot", "calc-target")
	r.metric("room-temperature", "", 20)
	r.drain()
	if _, err := r.conn.Exec(r.ctx, `delete from component_event_due`); err != nil {
		t.Fatal(err)
	}
	counter := querycount.New()
	gw, err := storage.NewPG(r.ctx, r.dsn, storage.WithQueryTracer(counter))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	gw.EventKicks()
	counter.Reset()
	if err := gw.InsertMetricSamples(r.ctx, storage.PushWriter(), []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: r.comp, Key: "room-temperature", Value: 20, Source: "test", TS: time.Now()}}); err != nil {
		t.Fatal(err)
	}
	var marking int
	for _, s := range counter.Summary() {
		low := strings.ToLower(s)
		if strings.HasPrefix(low, "with moved(") || strings.HasPrefix(low, "insert into component_event_due") || strings.HasPrefix(low, "insert into component_calc_rule_pending") || strings.HasPrefix(low, "insert into system_calc_rule_pending") {
			marking++
		}
	}
	rows := count(t, r.conn, `select (select count(*) from component_calc_rule_pending) + (select count(*) from component_event_due)`)
	t.Logf("an unchanged sample of a series one calc rule and one event rule read: %d marking statements, %d mark rows", marking, rows)
	if rows != 0 {
		t.Fatalf("an unchanged landing wrote %d mark rows, want none", rows)
	}
}

// Anything that changes what an owner resolves leaves a mark the next tick
// re-evaluates (#3358). A person's clear of a rule's alarm while its condition
// holds is one: whatever the reference evaluator, which evaluates every sample,
// does on the sample after it, the pipeline does on its next tick, with no
// sample at all.
func TestAHandClearOfARuleAlarmIsEvaluatedAgainOnTheNextTick(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()
	for _, n := range []string{"ref-c", "pipe-c"} {
		if _, err := f.gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: n}, f.all, f.all, f.all, f.all, f.all); err != nil {
			t.Fatal(err)
		}
	}
	hotRule(t, f, "ref-c", "pipe-c")
	land := func(ev storage.Evaluator, c string) {
		t.Helper()
		b := storage.IngestBatch{BatchID: fmt.Sprintf("hc-%s-%d", c, time.Now().UnixNano()), Writer: storage.OutpostWriter("", "")}
		b.Groups = append(b.Groups, storage.IngestGroup{TaskID: "t-" + c, Writer: storage.OutpostWriter(c, "ep-"+c),
			Metrics: []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: c, Key: "room-temperature", Value: 35, Source: "poll", TS: time.Now()}}})
		if res, err := ev.Land(ctx, b); err != nil || !res.Landed {
			t.Fatalf("land %s: %+v, %v", c, res, err)
		}
	}
	run := func(name, c string) (ev storage.Evaluator) {
		t.Helper()
		ev, err := f.gw.Evaluator(name)
		if err != nil {
			t.Fatal(err)
		}
		land(ev, c)
		if _, err := ev.CalcTick(ctx); err != nil {
			t.Fatal(err)
		}
		alarms, err := f.gw.ListAlarms(ctx, c, storage.AlarmFilter{})
		if err != nil || len(alarms) != 1 {
			t.Fatalf("%s: %d alarms, %v; want the rule's one", c, len(alarms), err)
		}
		if err := f.gw.ClearAlarm(ctx, "", c, alarms[0].ID); err != nil {
			t.Fatal(err)
		}
		if n := openAlarms(t, f, c); n != 0 {
			t.Fatalf("%s: %d open alarms after the hand clear", c, n)
		}
		return ev
	}
	ref := run("per-mark-serial", "ref-c")
	land(ref, "ref-c")
	if _, err := ref.CalcTick(ctx); err != nil {
		t.Fatal(err)
	}
	want := openAlarms(t, f, "ref-c")
	pipe := run("production", "pipe-c")
	if _, err := pipe.CalcTick(ctx); err != nil {
		t.Fatal(err)
	}
	if got := openAlarms(t, f, "pipe-c"); got != want {
		t.Fatalf("after a hand clear the reference holds %d open alarms on the next sample, the pipeline %d on the next tick", want, got)
	}
	t.Logf("a hand clear of a firing rule's alarm: %d open alarm(s) on the next sample (reference), %d on the next tick (pipeline)", want, openAlarms(t, f, "pipe-c"))
}

// A component retyped into a rule's product has the rule evaluate its last value
// on the next tick, though no sample lands after.
func TestARetypedComponentIsEvaluatedOnItsLastValue(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()
	display := storagetest.MintProduct(t, ctx, f.gw, "display").Name
	f.gw.EventKicks()
	if err := insertMetrics(ctx, f.gw, hot("bar-1")); err != nil {
		t.Fatal(err)
	}
	if err := f.gw.EventTick(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.CreateEventRule(ctx, "", storage.EventRuleSpec{FireEventType: "rule-fired", Name: "display-hot", SampleKey: "room-temperature",
		Fire: criteria("gt", 30), Severity: "warning", Message: "hot"}, scope.Set{All: true}); err != nil {
		t.Fatal(err)
	}
	if err := storage.ExportBindRule(ctx, f.gw, "display-hot", storage.EventRuleBindingSpec{Product: display}); err != nil {
		t.Fatal(err)
	}
	if n := openAlarms(t, f, "bar-1"); n != 0 {
		t.Fatalf("%d alarms before the retype, want none", n)
	}
	if _, err := f.gw.UpdateComponent(ctx, "", "bar-1", storage.ComponentPatch{ProductName: &display}, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	if err := f.gw.EventTick(ctx); err != nil {
		t.Fatal(err)
	}
	if n := openAlarms(t, f, "bar-1"); n != 1 {
		t.Fatalf("%d alarms after the retype and a tick with no new sample, want the rule's one", n)
	}
}

// A value a service keeps under a record is compared with the component's
// newest one, as the component's own is (#3358, #3820). The record's own
// series says it, unless the component's value can come from another: a second
// record of the service linked to it, or a series an older release stored on it.
func TestAnUnchangedRecordValueMarksNoCalcRuleUnlessTheComponentsMoved(t *testing.T) {
	t.Parallel()
	r := newRecordRig(t) // zr-1 is linked to proj-1
	if _, err := r.gw.CreateCalcRule(r.ctx, "", storage.CalcRuleSpec{ComponentRead: r.all, Name: "echo", OwnerKind: rules.OwnerComponent,
		Inputs: []rules.CalcInput{{Alias: "t", Key: "light-source-hours"}}, Reduce: rules.CalcReduce{Expr: "max(t)"}, OutputKey: "participant-count"}, r.all); err != nil {
		t.Fatal(err)
	}
	r.exec(t, `insert into component_calc_rule_binding (rule_id, component_id) select r.id, c.id from component_calc_rule r, component c where r.name = 'echo' and c.name = $1`, r.projectorN)
	second, err := r.gw.CreateRelationship(r.ctx, "", manage("meetings-cloud", "zr-2", r.projectorN), allRelScopes())
	if err != nil {
		t.Fatal(err)
	}
	land := func(record, rel string, v float64) int {
		t.Helper()
		r.tick(t)
		if err := r.gw.InsertMetricSamples(r.ctx, storage.PushWriter(), []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: r.service,
			Key: "light-source-hours", Instance: r.rec(t, record), Value: v, Source: "feed", TS: time.Now(), Record: &storage.KeptRecord{Relationship: rel}}}); err != nil {
			t.Fatal(err)
		}
		return len(r.rows(t, `select rule_id::text from component_calc_rule_pending where rule_id = (select id from component_calc_rule where name = 'echo')`))
	}
	for _, step := range []struct {
		what, record, rel string
		value             float64
		want              int
	}{
		{"the first value of a record", "zr-1", r.rel, 5, 1},
		{"the same value again", "zr-1", r.rel, 5, 0},
		{"a new value", "zr-1", r.rel, 6, 1},
		{"a second record's first value, the component's own newest", "zr-2", second.ID, 6, 0},
		{"the first record's new value", "zr-1", r.rel, 7, 1},
		{"the second record's own old value, no longer the component's newest", "zr-2", second.ID, 6, 1},
	} {
		if n := land(step.record, step.rel, step.value); n != step.want {
			t.Errorf("%s (%s = %v) left %d marks, want %d", step.what, step.record, step.value, n, step.want)
		}
	}
	if err := r.gw.EndRelationship(r.ctx, "", second.ID, allRelScopes()); err != nil {
		t.Fatal(err)
	}
	if n := land("zr-1", r.rel, 6); n != 1 {
		t.Fatalf("a new value after the second record's end left %d marks, want 1", n)
	}
	r.exec(t, `with s as (insert into metric_series (metric_type_id, owner_kind, component_id, provenance, source, upstream_component_id)
			select mt.id, 'component', c.id, 'observed', 'meetings-cloud/feed', $2::uuid from metric_type mt, component c where mt.name = 'light-source-hours' and c.name = $1 returning id)
		insert into metric (ts, series_id, value) select now(), id, 9 from s`, r.projectorN, r.service)
	if n := land("zr-1", r.rel, 6); n != 1 {
		t.Errorf("a record's old value over a newer one an older release stored left %d marks, want 1", n)
	}
	if n := land("zr-1", r.rel, 6); n != 0 {
		t.Errorf("the same value again left %d marks, want none", n)
	}
}

// The event lane compares a record's value the same way (#3358, #3820): an
// unchanged one writes no due mark, whichever series the component's value
// came from before, and a landing after the service's links to the component
// changed marks it once, since nothing evaluated the component's value after.
func TestAnUnchangedRecordValueWritesNoEventDueMark(t *testing.T) {
	t.Parallel()
	r := newRecordRig(t) // zr-1 is linked to proj-1
	if _, err := r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{FireEventType: "rule-fired", Name: "due-record", SampleKey: "light-source-hours",
		Fire: criteria("gt", 100), Severity: "warning", Message: "old"}, r.all); err != nil {
		t.Fatal(err)
	}
	bindComponents(t, r.gw, "due-record", r.projectorN)
	r.gw.EventKicks() // the test drives: a landing evaluates nothing itself
	marks := func() []string {
		return r.rows(t, `select component_id::text || ' ' || instance || ' ' || source from component_event_due where key = 'light-source-hours'`)
	}
	spend := func() {
		t.Helper()
		if err := r.gw.EventTick(r.ctx); err != nil {
			t.Fatal(err)
		}
		if got := marks(); len(got) != 0 {
			t.Fatalf("a tick left the due marks %v", got)
		}
	}
	land := func(what, record, rel string, v float64, want int) {
		t.Helper()
		if err := r.gw.InsertMetricSamples(r.ctx, storage.PushWriter(), []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: r.service,
			Key: "light-source-hours", Instance: r.rec(t, record), Value: v, Source: "feed", TS: time.Now(), Record: &storage.KeptRecord{Relationship: rel}}}); err != nil {
			t.Fatal(err)
		}
		if got := marks(); len(got) != want {
			t.Errorf("%s (%s = %v) left the due marks %v, want %d", what, record, v, got, want)
		}
		spend()
	}
	link := func(record string) string {
		t.Helper()
		rel, err := r.gw.CreateRelationship(r.ctx, "", manage("meetings-cloud", record, r.projectorN), allRelScopes())
		if err != nil {
			t.Fatal(err)
		}
		spend()
		return rel.ID
	}
	end := func(rel string) {
		t.Helper()
		if err := r.gw.EndRelationship(r.ctx, "", rel, allRelScopes()); err != nil {
			t.Fatal(err)
		}
	}
	land("a first value", "zr-1", r.rel, 5, 1)
	land("the same value again", "zr-1", r.rel, 5, 0)
	land("a changed value", "zr-1", r.rel, 6, 1)
	land("the changed value again", "zr-1", r.rel, 6, 0)

	end(r.rel)
	again := link("zr-1")
	land("the same value after the record is linked again", "zr-1", again, 6, 1)
	land("and once more", "zr-1", again, 6, 0)

	second := link("zr-2")
	land("a second record's first value", "zr-2", second, 7, 1)
	land("the first record's old value, no longer the component's newest", "zr-1", again, 6, 1)
	land("the second record's old value, no longer the newest either", "zr-2", second, 7, 1)
	end(second)
	land("the first record's old value once the second's link ends", "zr-1", again, 6, 1)
	land("and once more", "zr-1", again, 6, 0)

	r.exec(t, `with s as (insert into metric_series (metric_type_id, owner_kind, component_id, provenance, source, upstream_component_id)
			select mt.id, 'component', c.id, 'observed', 'meetings-cloud/feed', $2::uuid from metric_type mt, component c where mt.name = 'light-source-hours' and c.name = $1 returning id)
		insert into metric (ts, series_id, value) select now(), id, 9 from s`, r.projectorN, r.service)
	land("a record's old value over a newer one an older release stored", "zr-1", again, 6, 1)
	land("and once more", "zr-1", again, 6, 0)
}

// A record that ends gives the component's value back to the other record of
// the service linked to it. That record's value has not changed, but no rule
// has evaluated it since the ended one's was the newest, so its next landing
// is evaluated and raises, though the ended relationship was purged by then.
func TestAnEndedRecordLeavesTheOthersValueToBeEvaluated(t *testing.T) {
	t.Parallel()
	for _, purged := range []bool{false, true} {
		t.Run(fmt.Sprintf("purged %v", purged), func(t *testing.T) {
			t.Parallel()
			endedRecordLeavesTheOthers(t, purged)
		})
	}
}

func endedRecordLeavesTheOthers(t *testing.T, purged bool) {
	r := newRecordRig(t)
	if _, err := r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{FireEventType: "rule-fired", Name: "due-other", SampleKey: "light-source-hours",
		Fire: criteria("gt", 100), Severity: "warning", Message: "old"}, r.all); err != nil {
		t.Fatal(err)
	}
	bindComponents(t, r.gw, "due-other", r.projectorN)
	second, err := r.gw.CreateRelationship(r.ctx, "", manage("meetings-cloud", "zr-2", r.projectorN), allRelScopes())
	if err != nil {
		t.Fatal(err)
	}
	land := func(record, rel string, v float64) {
		t.Helper()
		if err := r.gw.InsertMetricSamples(r.ctx, storage.PushWriter(), []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: r.service,
			Key: "light-source-hours", Instance: r.rec(t, record), Value: v, Source: "feed", TS: time.Now(), Record: &storage.KeptRecord{Relationship: rel}}}); err != nil {
			t.Fatal(err)
		}
		if err := r.gw.EventTick(r.ctx); err != nil {
			t.Fatal(err)
		}
	}
	open := func() int {
		t.Helper()
		return len(r.rows(t, `select a.id::text from alarm a join component c on c.id = a.component_id where c.name = $1 and a.cleared_at is null`, r.projectorN))
	}
	land("zr-1", r.rel, 200)
	land("zr-2", second.ID, 5)
	if n := open(); n != 0 {
		t.Fatalf("%d open alarms while the newest value is 5, want none", n)
	}
	if err := r.gw.EndRelationship(r.ctx, "", second.ID, allRelScopes()); err != nil {
		t.Fatal(err)
	}
	if purged { // before any landing, so nothing says when it ended
		if err := r.gw.PurgeRelationship(r.ctx, "", second.ID, allRelScopes()); err != nil {
			t.Fatal(err)
		}
	}
	land("zr-1", r.rel, 200)
	if n := open(); n != 1 {
		t.Errorf("%d open alarms once zr-1's 200 is the component's value again, want 1", n)
	}
}
