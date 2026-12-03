package collection_test

import (
	"testing"

	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// TestCatalogLaneMembership: with the per-lane wire (#594) the lane IS the
// routing, so the catalog answers membership per catalog, not a kind string. A
// name resolves only on its own lane, and the resolved entry carries the catalog
// row so ingest can validate against it (data_type, validation, payload_schema).
func TestCatalogLaneMembership(t *testing.T) {
	reg := collection.NewCatalog(
		[]storage.MetricType{
			{Name: "tcp-connect-time"},
			{Name: "icmp-rtt-avg"},
		},
		[]storage.PropertyType{{Name: "video-input", DataType: "string", Validation: []byte(`{"enum":["hdmi1","hdmi2"]}`)}},
		[]storage.EventType{{Name: "call-started", PayloadSchema: []byte(`{"type":"object"}`)}},
	)

	if _, ok := reg.Metric("tcp-connect-time"); !ok {
		t.Error("tcp-connect-time: want metric-lane membership")
	}
	pt, ok := reg.Property("video-input")
	if !ok || pt.DataType != "string" || len(pt.Validation) == 0 {
		t.Errorf("video-input: want the property row (data_type, validation) back, got %+v ok=%v", pt, ok)
	}
	et, ok := reg.Event("call-started")
	if !ok || len(et.PayloadSchema) == 0 {
		t.Errorf("call-started: want the event row (payload_schema) back, got %+v ok=%v", et, ok)
	}

	// A name is refused BY LANE: a property name pushed as a metric is unknown on
	// the metric lane, even though the catalog knows the name elsewhere.
	if _, ok := reg.Metric("video-input"); ok {
		t.Error("video-input resolved on the metric lane; membership is per catalog")
	}
	if _, ok := reg.Property("tcp-connect-time"); ok {
		t.Error("tcp-connect-time resolved on the property lane; membership is per catalog")
	}
	if _, ok := reg.Event("tcp-connect-time"); ok {
		t.Error("tcp-connect-time resolved on the event lane; membership is per catalog")
	}

	// Unregistered everywhere: refused everywhere.
	for _, probe := range []func(string) bool{
		func(n string) bool { _, ok := reg.Metric(n); return ok },
		func(n string) bool { _, ok := reg.Property(n); return ok },
		func(n string) bool { _, ok := reg.Event(n); return ok },
	} {
		if probe("bogus.key") {
			t.Error("bogus.key: want reject on every lane")
		}
	}
}

// TestCatalogReportsCollisions pins the shadowing bug. The catalogs are separate
// tables with separate uniqueness, so nothing stops the same name existing in two
// of them. Resolving a colliding name would pick a winner arbitrarily, so it must
// resolve on NO lane, and Collisions() names it so the refusal is visible.
func TestCatalogReportsCollisions(t *testing.T) {
	reg := collection.NewCatalog(
		[]storage.MetricType{
			{Name: "call-started"}, // collides with the event type below
		},
		[]storage.PropertyType{{Name: "video-input"}},
		[]storage.EventType{{Name: "call-started"}, {Name: "command-issued"}},
	)

	got := reg.Collisions()
	if len(got) != 1 || got[0] != "call-started" {
		t.Fatalf("Collisions() = %v, want exactly [call-started]", got)
	}

	// A colliding name must not resolve on either of its lanes.
	if _, ok := reg.Metric("call-started"); ok {
		t.Fatal("a colliding name resolved on the metric lane; it must be refused until the collision is fixed")
	}
	if _, ok := reg.Event("call-started"); ok {
		t.Fatal("a colliding name resolved on the event lane; it must be refused until the collision is fixed")
	}
	// Non-colliding names are unaffected.
	if _, ok := reg.Property("video-input"); !ok {
		t.Fatal("video-input: want property-lane membership")
	}
	if _, ok := reg.Event("command-issued"); !ok {
		t.Fatal("command-issued: want event-lane membership")
	}
}

// TestCatalogReportsCrossLaneCollisions is the same refusal for the catalog
// split's seam: a name in BOTH catalog lanes (metric and property) would land in
// two sinks, so it must resolve to nothing until one side is renamed.
func TestCatalogReportsCrossLaneCollisions(t *testing.T) {
	reg := collection.NewCatalog(
		[]storage.MetricType{{Name: "fan-speed"}},
		[]storage.PropertyType{{Name: "fan-speed"}, {Name: "video-input"}},
		nil,
	)
	if got := reg.Collisions(); len(got) != 1 || got[0] != "fan-speed" {
		t.Fatalf("Collisions() = %v, want exactly [fan-speed]", got)
	}
	if _, ok := reg.Metric("fan-speed"); ok {
		t.Fatal("a cross-lane colliding name resolved on the metric lane; it must be refused")
	}
	if _, ok := reg.Property("fan-speed"); ok {
		t.Fatal("a cross-lane colliding name resolved on the property lane; it must be refused")
	}
	if _, ok := reg.Property("video-input"); !ok {
		t.Fatal("video-input: want property-lane membership")
	}
}

// TestCatalogNoCollisionsIsEmpty keeps the common path honest: the seeded
// vocabulary has no overlap, so Collisions() must stay empty rather than
// reporting noise every boot.
func TestCatalogNoCollisionsIsEmpty(t *testing.T) {
	reg := collection.NewCatalog(
		[]storage.MetricType{{Name: "icmp-rtt-avg"}},
		[]storage.PropertyType{{Name: "video-input"}},
		[]storage.EventType{{Name: "call-started"}},
	)
	if got := reg.Collisions(); len(got) != 0 {
		t.Fatalf("Collisions() = %v, want none", got)
	}
}

// A name an official row and an operator's row both hold, in different catalogs
// (#1307): a release shipped a name an operator had already coined. The official
// row is the platform's and always stays, but on this install the operator's
// shadows it at ingest, so the operator's series keep landing where they did and
// nothing is refused. Shadowed() names it so it is visible.
func TestAnOperatorsNameShadowsAnOfficialOneInAnotherCatalog(t *testing.T) {
	cases := []struct {
		what                            string
		metrics                         []storage.MetricType
		properties                      []storage.PropertyType
		events                          []storage.EventType
		wantMetric, wantProp, wantEvent bool
	}{
		{"official metric, operator property",
			[]storage.MetricType{{Name: "x", Official: true}}, []storage.PropertyType{{Name: "x"}}, nil, false, true, false},
		{"official property, operator metric",
			[]storage.MetricType{{Name: "x"}}, []storage.PropertyType{{Name: "x", Official: true}}, nil, true, false, false},
		{"official event, operator property",
			nil, []storage.PropertyType{{Name: "x"}}, []storage.EventType{{Name: "x", Official: true}}, false, true, false},
		{"official metric, operator event",
			[]storage.MetricType{{Name: "x", Official: true}}, nil, []storage.EventType{{Name: "x"}}, false, false, true},
	}
	for _, c := range cases {
		reg := collection.NewCatalog(c.metrics, c.properties, c.events)
		if got := reg.Collisions(); len(got) != 0 {
			t.Errorf("%s: Collisions() = %v, want none: the operator's row wins", c.what, got)
		}
		if got := reg.Shadowed(); len(got) != 1 || got[0] != "x" {
			t.Errorf("%s: Shadowed() = %v, want [x]", c.what, got)
		}
		_, m := reg.Metric("x")
		_, p := reg.Property("x")
		_, e := reg.Event("x")
		if m != c.wantMetric || p != c.wantProp || e != c.wantEvent {
			t.Errorf("%s: x resolves metric %v property %v event %v, want %v %v %v", c.what, m, p, e, c.wantMetric, c.wantProp, c.wantEvent)
		}
	}
}

// The shadow is one operator row over official ones. Two official rows is a
// release bug and two operator rows is a create the fence should have refused;
// an operator row among several is ambiguous: each still resolves to nothing.
func TestOnlyAnUnambiguousOperatorRowShadows(t *testing.T) {
	for _, c := range []struct {
		what       string
		metrics    []storage.MetricType
		properties []storage.PropertyType
		events     []storage.EventType
	}{
		{"two official rows", []storage.MetricType{{Name: "x", Official: true}}, []storage.PropertyType{{Name: "x", Official: true}}, nil},
		{"two operator rows", []storage.MetricType{{Name: "x"}}, []storage.PropertyType{{Name: "x"}}, nil},
		{"two operator rows over an official one", []storage.MetricType{{Name: "x"}}, []storage.PropertyType{{Name: "x"}}, []storage.EventType{{Name: "x", Official: true}}},
	} {
		reg := collection.NewCatalog(c.metrics, c.properties, c.events)
		if got := reg.Collisions(); len(got) != 1 || got[0] != "x" {
			t.Errorf("%s: Collisions() = %v, want [x]", c.what, got)
		}
		if got := reg.Shadowed(); len(got) != 0 {
			t.Errorf("%s: Shadowed() = %v, want none", c.what, got)
		}
		if _, ok := reg.Metric("x"); ok {
			t.Errorf("%s: x resolved on the metric lane", c.what)
		}
		if _, ok := reg.Property("x"); ok {
			t.Errorf("%s: x resolved on the property lane", c.what)
		}
		if _, ok := reg.Event("x"); ok {
			t.Errorf("%s: x resolved on the event lane", c.what)
		}
	}
}

// A reserved key (the outpost's or the platform's own) is never shadowed: held in two
// catalogs it resolves to nothing, so an operator row that appears beside a key a
// later release reserves cannot take the official probe key's place.
func TestAReservedKeyIsNeverShadowed(t *testing.T) {
	reg := collection.NewCatalog(
		[]storage.MetricType{{Name: "icmp-rtt-avg", Official: true}},
		[]storage.PropertyType{{Name: "icmp-rtt-avg"}},
		nil,
	)
	if got := reg.Collisions(); len(got) != 1 || got[0] != "icmp-rtt-avg" {
		t.Errorf("Collisions() = %v, want [icmp-rtt-avg]", got)
	}
	if got := reg.Shadowed(); len(got) != 0 {
		t.Errorf("Shadowed() = %v, want none", got)
	}
	if _, ok := reg.Property("icmp-rtt-avg"); ok {
		t.Error("an operator row took a reserved key")
	}
}

// A qualified name reaches its namespace's row (#1433): builtin/x resolves to the
// platform's row even while the operator's x shadows it, an empty namespace
// walks the search path, and a namespace holding no x, or holding it in two
// catalogs, resolves to nothing.
func TestAQualifiedNameReachesItsNamespacesRow(t *testing.T) {
	reg := collection.NewCatalog(
		[]storage.MetricType{{Name: "x", Official: true, Label: "builtin"}, {Name: "x", Label: "local"}, {Name: "y", Namespace: "acme"}},
		[]storage.PropertyType{{Name: "dup", Namespace: "acme"}},
		[]storage.EventType{{Name: "dup", Namespace: "acme"}, {Name: "e", Official: true}},
	)
	for _, c := range []struct {
		namespace, name string
		ok              bool
		label           string
	}{
		{"builtin", "x", true, "builtin"},
		{"local", "x", true, "local"},
		{"", "x", true, "local"},
		{"acme", "x", false, ""},
		{"acme", "y", true, ""},
		{"", "y", false, ""},
	} {
		mt, ok := reg.MetricIn(c.namespace, c.name)
		if ok != c.ok || mt.Label != c.label {
			t.Errorf("MetricIn(%q, %q) = %q %v, want %q %v", c.namespace, c.name, mt.Label, ok, c.label, c.ok)
		}
	}
	if _, ok := reg.PropertyIn("acme", "dup"); ok {
		t.Error("acme/dup resolved on the property lane; acme holds it in two catalogs")
	}
	if _, ok := reg.EventIn("acme", "dup"); ok {
		t.Error("acme/dup resolved on the event lane; acme holds it in two catalogs")
	}
	if _, ok := reg.EventIn("builtin", "e"); !ok {
		t.Error("builtin/e did not resolve on the event lane")
	}
	if _, ok := reg.PropertyIn("builtin", "e"); ok {
		t.Error("builtin/e resolved on the property lane; it is an event")
	}
}
