package storage_test

import (
	"context"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// An endpoint added on a transport brings in the rules bound to that
// transport, and a value already breaching one fires it though it never
// changes again (#3249): the series' stored value stood before the rule
// reached it, so a landing of the same value reads as unchanged and marks
// nothing, and only the endpoint's write can evaluate it under the rule now.
func TestAnEndpointThatBringsInATransportRuleFiresOnASteadyValue(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()
	all := scope.Set{All: true}
	if _, err := f.gw.CreateEventRule(ctx, "", storage.EventRuleSpec{FireEventType: "rule-fired", Name: "tcp-hot",
		SampleKey: "room-temperature", Fire: criteria("gt", 30), Severity: "warning", Message: "Running hot"}, all); err != nil {
		t.Fatal(err)
	}
	if err := storage.ExportBindRule(ctx, f.gw, "tcp-hot", storage.EventRuleBindingSpec{Transport: "tcp"}); err != nil {
		t.Fatal(err)
	}
	c, err := f.gw.GetComponent(ctx, "bar-1", f.all)
	if err != nil {
		t.Fatal(err)
	}
	land := func() {
		t.Helper()
		if err := insertMetrics(ctx, f.gw, []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: c.ID,
			Key: "room-temperature", Instance: "tcp", Value: 35, TS: time.Now()}}); err != nil {
			t.Fatal(err)
		}
		if err := f.gw.EventTick(ctx); err != nil {
			t.Fatal(err)
		}
	}
	land()
	land()
	if n := openAlarms(t, f, "bar-1"); n != 0 {
		t.Fatalf("no tcp endpoint yet: %d open alarms, want none", n)
	}
	comp := "bar-1"
	if _, err := f.gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Transport: "tcp", Component: &comp,
		Params: []byte(`{"target":"127.0.0.1:1"}`)}, all); err != nil {
		t.Fatal(err)
	}
	land()
	if n := openAlarms(t, f, "bar-1"); n != 1 {
		t.Fatalf("a tcp endpoint added under a steady 35: %d open alarms, want 1", n)
	}
}
