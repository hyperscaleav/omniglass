package bus

import (
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/hyperscaleav/omniglass/internal/ingress"
	"github.com/hyperscaleav/omniglass/internal/scope"
)

// A webhook post's unidentified emits are the observing component's own values (ADR-2877
// point 2): through the real consumer they land at the empty instance, the
// endpoint their source, and an owner-level read shows them; an emit that
// authored an instance (#1252) lands at it. Stamped at the endpoint's name,
// as the receiver did before, an owner-level read counted none of them,
// liveness reading an instance named for a transport as no value of a
// non-probe key.
func TestAWebhooksValuesReadOnTheirOwner(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newFanIngest(t)
	fns := []*driver.BakedFunction{{
		Driver: "hook", Function: "report",
		Match: &driver.Match{Field: &driver.FieldMatch{Path: "kind", Equals: "report"}},
		Emits: []driver.BakedEmit{
			{Name: "participant-count", Lane: driver.LaneMetric, Extract: driver.Extract{JSONPath: "total"}},
			{Name: "participant-count", Instance: "lobby", Lane: driver.LaneMetric, Extract: driver.Extract{JSONPath: "lobby"}},
		},
	}}
	msg := driver.WebhookMessage([]byte(`{"kind":"report","total":7,"lobby":2}`), driver.FormatJSON, nil)
	b := ingress.Batch(f.observedBy, "http", ingress.Route(fns, msg, time.Now().UTC()))
	f.deliver(t, collection.APITelemetrySubject, b, "")

	ms, err := f.gw.EffectiveMetrics(f.ctx, "component", "meetings-cloud", scope.Set{All: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range ms {
		if m.MetricTypeName != "participant-count" {
			continue
		}
		if m.InstanceCount != 2 {
			t.Fatalf("participant-count on the observing component: %d live instances (%+v), want the empty one and lobby", m.InstanceCount, m)
		}
		got := map[string]string{}
		for _, in := range m.Instances {
			got[in.Instance] = in.Source
		}
		if got[""] != "http" || got["lobby"] != "http" {
			t.Fatalf("participant-count instances by source = %v, want the empty instance and lobby, each from http", got)
		}
		return
	}
	t.Fatal("participant-count reads on no owner-level read of the observing component")
}
