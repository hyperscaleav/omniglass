package storage_test

import (
	"context"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A sample that lands in an IngestBatch's Groups is evaluated like a flat one
// (#3249): an outpost's tick lands every probe key (endpoint-reachable) through
// a group under OutpostWriter(component, endpoint), and the process lands the
// platform keys through a group under the process writer. Both are marked on
// landing, the pipeline's tick fires the bound rule, and a recovering sample
// clears it.
func TestGroupedSamplesAreEvaluatedByTheProductionPipeline(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()
	for _, name := range []string{"probe-1", "plat-1"} {
		if _, err := f.gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: name}, f.all, f.all, f.all, f.all, f.all); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.gw.CreateEventRule(ctx, "", storage.EventRuleSpec{FireEventType: "rule-fired", Name: "grp-probe-lost", SampleKey: "endpoint-reachable",
		Fire: criteria("eq", "down"), Clear: ptrCriteria(criteria("eq", "up")), Severity: "high"}, scope.Set{All: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.CreateEventRule(ctx, "", storage.EventRuleSpec{FireEventType: "rule-fired", Name: "grp-goroutines-high", SampleKey: "process-goroutine-count",
		Fire: criteria("gt", 1000), Clear: ptrCriteria(criteria("lt", 1000)), Severity: "warning"}, scope.Set{All: true}); err != nil {
		t.Fatal(err)
	}
	bindComponents(t, f.gw, "grp-probe-lost", "probe-1")
	bindComponents(t, f.gw, "grp-goroutines-high", "plat-1")

	gw, err := storage.NewPG(ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	gw.EventKicks() // the caller drives the evaluation, as the server does
	pl := storage.NewPipeline(gw, storage.PipelineOptions{})
	tick := func() {
		t.Helper()
		if err := pl.EventTick(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := pl.CalcTick(ctx); err != nil {
			t.Fatal(err)
		}
	}
	seq := 0
	land := func(probe string, goroutines float64) {
		t.Helper()
		seq++
		b := storage.IngestBatch{BatchID: "grp-" + string(rune('a'+seq)), Writer: storage.OutpostWriter("", ""), Groups: []storage.IngestGroup{
			{TaskID: "probe", Writer: storage.OutpostWriter("probe-1", "tcp"), Properties: []storage.PropertySampleWrite{{
				OwnerKind: "component", OwnerID: "probe-1", Key: "endpoint-reachable", Instance: "tcp", Value: probe, TS: time.Now().UTC()}}},
			{TaskID: "platform", Writer: storage.ProcessWriter(), Metrics: []storage.MetricSampleWrite{{
				OwnerKind: "component", OwnerID: "plat-1", Key: "process-goroutine-count", Value: goroutines, TS: time.Now().UTC()}}},
		}}
		if res, err := gw.LandBatch(ctx, b); err != nil || !res.Landed || len(res.Refused) != 0 {
			t.Fatalf("land: %+v, %v", res, err)
		}
	}
	want := func(when string, probe, plat int) {
		t.Helper()
		if n := openAlarms(t, f, "probe-1"); n != probe {
			t.Fatalf("%s: probe-1 has %d alarms, want %d", when, n, probe)
		}
		if n := openAlarms(t, f, "plat-1"); n != plat {
			t.Fatalf("%s: plat-1 has %d alarms, want %d", when, n, plat)
		}
	}
	land("down", 5000)
	tick()
	want("after the failing samples", 1, 1)
	land("up", 10)
	tick()
	want("after the recovering samples", 0, 0)
}
