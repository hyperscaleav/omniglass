package glance_test

import (
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/glance"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/valueorigin"
)

func polled(drv string, star int, every time.Duration) valueorigin.Origin {
	return valueorigin.Origin{Kind: valueorigin.KindPolled, Driver: drv, Star: star, Every: every}
}

func keys(g glance.Glance) []string {
	var out []string
	for _, k := range g.Keys {
		out = append(out, k.Lane+":"+k.Key)
	}
	return out
}

func eq(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// A value is At a glance when the driver that produced it stars its key, in
// that driver's star order; drivers sort by name, so the order is the same on
// every read.
func TestSelectKeepsTheStarredValuesInStarOrder(t *testing.T) {
	g := glance.Select(
		[]storage.EffectiveProperty{
			{PropertyTypeName: "video-input", ValueOrigin: polled("boreal-edge-snmp", 2, 30*time.Second)},
			{PropertyTypeName: "firmware", ValueOrigin: polled("boreal-edge-snmp", 0, time.Hour)},
			{PropertyTypeName: "power-state", ValueOrigin: polled("boreal-edge-snmp", 1, 30*time.Second)},
			{PropertyTypeName: "room-status", ValueOrigin: valueorigin.Origin{Kind: valueorigin.KindPolled, ManagedBy: "Meeting Platform", Driver: "ucc-rooms", Star: 1, Every: 30 * time.Second}},
			{PropertyTypeName: "occupancy-mode", ValueOrigin: valueorigin.Declared()},
		},
		[]storage.EffectiveMetric{
			{MetricTypeName: "uptime", ValueOrigin: polled("boreal-edge-snmp", 0, time.Minute)},
			{MetricTypeName: "temperature", ValueOrigin: polled("amp-snmp", 3, time.Minute)},
		},
		nil,
	)
	want := []string{"metric:temperature", "property:power-state", "property:video-input", "property:room-status"}
	if got := keys(g); !eq(got, want) {
		t.Fatalf("keys %v, want %v", got, want)
	}
	if len(g.Properties) != 3 || len(g.Metrics) != 1 {
		t.Fatalf("rows: %d properties, %d metrics", len(g.Properties), len(g.Metrics))
	}
	if g.Properties[0].PropertyTypeName != "power-state" || g.Properties[1].PropertyTypeName != "video-input" {
		t.Errorf("rows keep the keys' order: %v, %v", g.Properties[0].PropertyTypeName, g.Properties[1].PropertyTypeName)
	}
	if g.Keys[1].Every != 30*time.Second {
		t.Errorf("every %v", g.Keys[1].Every)
	}
}

// A key is starred when any value of it is: an observed-only property's
// reconciled reading, one observer of several, one instance of a metric, one
// row of a table.
func TestSelectReadsEveryValueOfAKey(t *testing.T) {
	g := glance.Select(
		[]storage.EffectiveProperty{
			{PropertyTypeName: "call-state", Reconciliation: &storage.PropertyReconciliation{IsOrigin: polled("kestrel-api", 1, 15*time.Second)}},
			{PropertyTypeName: "signal-state", Reconciliation: &storage.PropertyReconciliation{Observers: []storage.ObserverSample{
				{Source: "a", ValueOrigin: polled("x", 0, 0)},
				{Source: "b", ValueOrigin: polled("hdbt-snmp", 2, 20*time.Second)},
			}}},
		},
		[]storage.EffectiveMetric{
			{MetricTypeName: "audio-level", Instances: []storage.MetricInstanceSample{{Instance: "ch1", ValueOrigin: polled("dsp-snmp", 2, 10*time.Second)}}},
		},
		[]storage.KeyInstances{
			{Key: "outlet-state", Lane: "property", Instances: []storage.KeyInstance{{Instance: "1", ValueOrigin: polled("pdu-snmp", 1, time.Minute)}}},
			{Key: "outlet-load", Lane: "metric", Instances: []storage.KeyInstance{{Instance: "1", ValueOrigin: polled("pdu-snmp", 0, time.Minute)}}},
		},
	)
	want := []string{"metric:audio-level", "property:signal-state", "property:call-state", "property:outlet-state"}
	if got := keys(g); !eq(got, want) {
		t.Fatalf("keys %v, want %v", got, want)
	}
	if len(g.Instances) != 1 || g.Instances[0].Key != "outlet-state" {
		t.Errorf("instances: %+v", g.Instances)
	}
}

// Two drivers starring one key (a display read over two transports) list it
// once, at the first driver's place, with the faster cadence.
func TestSelectListsAKeyOnce(t *testing.T) {
	g := glance.Select(
		nil,
		[]storage.EffectiveMetric{{MetricTypeName: "uptime", Observers: []storage.ObserverSample{
			{Source: "snmp", ValueOrigin: polled("b-snmp", 1, time.Minute)},
			{Source: "https", ValueOrigin: polled("a-web", 2, 20*time.Second)},
		}}},
		nil,
	)
	if got := keys(g); !eq(got, []string{"metric:uptime"}) || g.Keys[0].Every != 20*time.Second {
		t.Fatalf("keys %v every %v", got, g.Keys)
	}
}

func TestSelectOfNothingStarredIsEmpty(t *testing.T) {
	g := glance.Select([]storage.EffectiveProperty{{PropertyTypeName: "x", ValueOrigin: valueorigin.Default()}}, nil, nil)
	if len(g.Keys) != 0 || len(g.Properties) != 0 || g.Keys == nil {
		t.Fatalf("empty glance: %+v", g)
	}
}

// A value whose managing component the caller cannot read orders by the managing component's name
// and lends no cadence: its driver is not the caller's to learn.
func TestSelectOrdersARestrictedOriginByItsManagingComponent(t *testing.T) {
	g := glance.Select([]storage.EffectiveProperty{
		{PropertyTypeName: "power-state", ValueOrigin: polled("m-display", 1, 30*time.Second)},
		{PropertyTypeName: "call-state", ValueOrigin: valueorigin.Origin{Kind: valueorigin.KindPolled, ManagedBy: "a-platform", Restricted: true, Star: 1}},
	}, nil, nil)
	if got := keys(g); !eq(got, []string{"property:call-state", "property:power-state"}) || g.Keys[0].Every != 0 {
		t.Fatalf("keys %v %+v", got, g.Keys)
	}
}
