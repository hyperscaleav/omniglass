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

// readVia is the rig's read landed through ev, as the bench lands a batch.
func (r *tableRig) readVia(t *testing.T, ev storage.Evaluator, rows map[string]float64, order ...string) {
	t.Helper()
	r.seq++
	ts := r.base.Add(time.Duration(r.seq) * time.Minute)
	w := storage.OutpostWriter(r.comp, "http")
	w.Outpost = r.outpost
	g := storage.IngestGroup{TaskID: r.task, Writer: w, TableRead: &storage.TableReadWrite{Instances: order}}
	for _, in := range order {
		g.Metrics = append(g.Metrics, storage.MetricSampleWrite{OwnerKind: "component", OwnerID: r.comp, Key: "fan-speed",
			Instance: in, Source: "http", Value: rows[in], TS: ts})
	}
	res, err := ev.Land(r.ctx, storage.IngestBatch{BatchID: fmt.Sprintf("table-%s-%d", ev.Name(), r.seq), Groups: []storage.IngestGroup{g}})
	if err != nil || !res.Landed || len(res.Refused) != 0 {
		t.Fatalf("land read %d: %+v %v", r.seq, res, err)
	}
	if _, err := ev.CalcTick(r.ctx); err != nil {
		t.Fatal(err)
	}
}

// A firing an instance's end lets go of outside an evaluation (the expiry
// sweep, an operator's end, its endpoint deleted) is evaluated again when the
// row comes back at the value it left at: the reference, which evaluates every
// sample, fires on it, and so must the pipeline, though the value did not
// change since the stored sample before the end.
func TestAnEndedInstanceThatReturnsAtItsOldValueFiresAgain(t *testing.T) {
	t.Parallel()
	all := scope.Set{All: true}
	ends := map[string]func(t *testing.T, r *tableRig){
		"expired": func(t *testing.T, r *tableRig) {
			if n := r.ends(t, time.Now().Add(8*24*time.Hour)); n.Released != 1 {
				t.Fatalf("eight days on: want f2's rule released, got %+v", n)
			}
		},
		"operator": func(t *testing.T, r *tableRig) {
			if _, err := r.gw.EndInstance(r.ctx, "", "rack-t", "f2", nil, all, all); err != nil {
				t.Fatalf("end f2: %v", err)
			}
		},
		"endpoint deleted": func(t *testing.T, r *tableRig) {
			if err := r.gw.DeleteEndpoint(r.ctx, "", "rack-t/http", all, all); err != nil {
				t.Fatalf("delete the endpoint: %v", err)
			}
			name, node, c := "rack-table", "edge-t", "rack-t"
			if _, err := r.gw.CreateEndpoint(r.ctx, "", storage.EndpointSpec{Driver: &name, Component: &c, Outpost: &node,
				Inputs: map[string]string{"host": "10.0.0.1"}}, all); err != nil {
				t.Fatalf("attach again: %v", err)
			}
			if err := r.conn.QueryRow(r.ctx, `select t.id from task t join endpoint e on e.id = t.endpoint_id
				where e.component = $1::uuid and t.spec->>'function' = 'fans'`, r.comp).Scan(&r.task); err != nil {
				t.Fatalf("the new endpoint's table task: %v", err)
			}
		},
	}
	for kind, end := range ends {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			active := map[string]bool{}
			for _, name := range storage.EvaluatorNames() {
				r := newTableRig(t)
				r.hot(t)
				// The rig's samples are dated before now: date the rule and its
				// binding before them, so neither being newer marks the series.
				for _, q := range []string{`update component_event_rule set updated_at = now() - interval '1 hour'`,
					`update component_event_rule_binding set updated_at = now() - interval '1 hour'`} {
					if _, err := r.conn.Exec(r.ctx, q); err != nil {
						t.Fatal(err)
					}
				}
				ev, err := r.gw.Evaluator(name)
				if err != nil {
					t.Fatal(err)
				}
				// f2 is the table's one row, so no other row's streak marks the
				// key on the component.
				r.readVia(t, ev, map[string]float64{"f2": 1400}, "f2")
				r.readVia(t, ev, nil)
				if a := r.alarm(t, "f2"); !a.Active() {
					t.Fatalf("%s: f2 at 1400 and missing: want its alarm open and held, got %+v", name, a)
				}
				end(t, r)
				if a := r.alarm(t, "f2"); a.Active() {
					t.Fatalf("%s: f2 %s: want its alarm cleared, got %+v", name, kind, a)
				}
				r.readVia(t, ev, map[string]float64{"f2": 1400}, "f2")
				active[name] = r.alarm(t, "f2").Active()
			}
			if !active["per-mark-serial"] || !active["production"] {
				t.Fatalf("f2 back at 1400 after it %s: alarm open per evaluator %v, want both", kind, active)
			}
		})
	}
}
