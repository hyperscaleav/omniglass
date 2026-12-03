package bus

import (
	"testing"

	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
	ogv1 "github.com/hyperscaleav/omniglass/proto/og/v1"
)

// testCatalog is the minimal catalog these cases resolve against.
func testCatalog(t *testing.T) collection.Catalog {
	t.Helper()
	return collection.NewCatalog([]storage.MetricType{{Name: "icmp-rtt-avg"}, {Name: "audio-level"}}, nil, nil)
}

// pushOwner is what apiBinding produces: a component, and no interface labels.
func pushOwner() storage.TaskOwner {
	return storage.TaskOwner{ComponentID: "boardroom-a-bar"}
}

// outpostOwner is what ResolveTaskOwner produces: the interface supplies the instance
// discriminator and the source.
func outpostOwner() storage.TaskOwner {
	return storage.TaskOwner{ComponentID: "disp-1", EndpointName: "api", Transport: "icmp"}
}

// The trust model in one place: a batch's owner is believed because of the SUBJECT
// it arrived on, never because the field is populated. apiBinding is the API lane's
// half of that, so these pin what it will and will not accept.

func TestAPIBindingRequiresAnAddressableOwner(t *testing.T) {
	cases := []struct {
		name  string
		batch *ogv1.TelemetryBatch
	}{
		{"no owner at all", &ogv1.TelemetryBatch{}},
		{"owner with no kind", &ogv1.TelemetryBatch{Owner: &ogv1.Owner{Ref: "disp-1"}}},
		{"owner with no ref", &ogv1.TelemetryBatch{Owner: &ogv1.Owner{Kind: "component"}}},
		// A push names a component or a system (ADR-0422). No route pushes for a
		// location or an outpost, so a batch naming one is refused rather than landed
		// on an arc nothing authorized.
		{"location owner, never pushed", &ogv1.TelemetryBatch{Owner: &ogv1.Owner{Kind: "location", Ref: "hq-west"}}},
		{"outpost owner, never pushed", &ogv1.TelemetryBatch{Owner: &ogv1.Owner{Kind: "outpost", Ref: "edge-hq"}}},
		// A log line is component-owned (#589), so a system batch carrying one
		// has nowhere to land it: the route refuses it with a 422, and the
		// consumer refuses it again rather than land half a batch.
		{"system owner with log lines", &ogv1.TelemetryBatch{Owner: &ogv1.Owner{Kind: "system", Ref: "boardroom-a"},
			Logs: []*ogv1.LogLine{{Message: "a line"}}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, ok := apiBinding(c.batch); ok {
				t.Fatalf("apiBinding accepted %s; it must refuse rather than guess an arc", c.name)
			}
		})
	}
}

// A push has ONE owner, unlike the outpost lane where log lines are outpost-owned
// self-logs while samples belong to the task's component.
func TestAPIBindingOwnsBothLanesOfTheBatch(t *testing.T) {
	bind, ok := apiBinding(&ogv1.TelemetryBatch{
		Owner: &ogv1.Owner{Kind: "component", Ref: "boardroom-a-bar"},
	})
	if !ok {
		t.Fatal("apiBinding refused a well-formed component owner")
	}
	if bind.LogComponent != "boardroom-a-bar" || bind.LogOutpost != "" {
		t.Fatalf("log destination = component %q / outpost %q, want component boardroom-a-bar only", bind.LogComponent, bind.LogOutpost)
	}
	if bind.SampleOwner == nil || bind.SampleOwner.ComponentID != "boardroom-a-bar" {
		t.Fatalf("sample owner = %+v, want component boardroom-a-bar", bind.SampleOwner)
	}
	// A push has no interface, so the interface-derived fallbacks must be empty and
	// the batch's own source/instance are what land.
	if bind.SampleOwner.EndpointName != "" || bind.SampleOwner.Transport != "" {
		t.Fatalf("push binding invented interface labels: %+v", bind.SampleOwner)
	}
	// Its samples speak for the push lane, which the gateway holds every key
	// to (ADR-0161).
	if bind.Writer.Kind != writerclass.Push {
		t.Fatalf("push binding writer = %q, want the push lane", bind.Writer.Kind)
	}
}

// A system push (ADR-0422) lands every sample on the system's arc: the
// binding names the system, carries no log destination (a log line is
// component-owned, #589) and no endpoint, and speaks for the push lane.
func TestAPIBindingLandsASystemOwnerOnTheSystemArc(t *testing.T) {
	bind, ok := apiBinding(&ogv1.TelemetryBatch{
		Owner:   &ogv1.Owner{Kind: "system", Ref: "boardroom-a"},
		Metrics: []*ogv1.MetricSample{{Name: "audio-level", Value: 1}},
	})
	if !ok {
		t.Fatal("apiBinding refused a well-formed system owner")
	}
	if bind.Arc != (sampleArc{Kind: "system", ID: "boardroom-a"}) {
		t.Fatalf("sample arc = %+v, want system boardroom-a", bind.Arc)
	}
	if bind.LogComponent != "" || bind.LogOutpost != "" {
		t.Fatalf("a system batch named a log destination: component %q / outpost %q", bind.LogComponent, bind.LogOutpost)
	}
	if bind.SampleOwner == nil || bind.SampleOwner.ComponentID != "" || bind.SampleOwner.EndpointName != "" || bind.SampleOwner.EndpointID != "" {
		t.Fatalf("sample owner = %+v, want one with no component and no endpoint", bind.SampleOwner)
	}
	if bind.Writer.Kind != writerclass.Push {
		t.Fatalf("system binding writer = %q, want the push lane", bind.Writer.Kind)
	}
}

// Every lane stamps the binding's arc, never a hardcoded component (#422):
// a system's metric, property and event each land with owner_kind system.
func TestDerivedSamplesCarryTheBindingsArc(t *testing.T) {
	reg := collection.NewCatalog([]storage.MetricType{{Name: "audio-level"}},
		[]storage.PropertyType{{Name: "room-state", DataType: "string"}},
		[]storage.EventType{{Name: "call-started"}})
	ev := &ogv1.TelemetryBatch{
		Metrics:    []*ogv1.MetricSample{{Name: "audio-level", Value: 3}},
		Properties: []*ogv1.PropertySample{{Name: "room-state", ValueJson: `"busy"`}},
		Events:     []*ogv1.EventSample{{Name: "call-started", Message: "started"}},
	}
	arc := sampleArc{Kind: "system", ID: "boardroom-a"}
	w := storage.PushWriter()
	m := deriveMetrics(ev, arc, storage.TaskOwner{}, reg, w, nil)
	p := deriveProperties(ev, arc, storage.TaskOwner{}, reg, w, nil)
	e := deriveEvents(ev, arc, storage.TaskOwner{}, reg, w, nil)
	if len(m) != 1 || m[0].OwnerKind != "system" || m[0].OwnerID != "boardroom-a" || m[0].Instance != "" {
		t.Fatalf("metric = %+v, want one on system boardroom-a at the owner level", m)
	}
	if len(p) != 1 || p[0].OwnerKind != "system" || p[0].OwnerID != "boardroom-a" || p[0].Instance != "" {
		t.Fatalf("property = %+v, want one on system boardroom-a at the owner level", p)
	}
	if len(e) != 1 || e[0].OwnerKind != "system" || e[0].OwnerID != "boardroom-a" || e[0].Instance != "" {
		t.Fatalf("event = %+v, want one on system boardroom-a at the owner level", e)
	}
}

// The wire value wins where supplied, else the endpoint-derived value (its
// name, for both instance and source), while a push expresses both.
func TestDeriveMetricsInstanceAndSourcePrecedence(t *testing.T) {
	reg := testCatalog(t)

	t.Run("push supplies instance and source", func(t *testing.T) {
		metrics := deriveMetrics(&ogv1.TelemetryBatch{
			Source:  "webex-cloud",
			Metrics: []*ogv1.MetricSample{{Name: "audio-level", Instance: "mic-1", Value: 12.4}},
		}, componentArc(pushOwner()), pushOwner(), reg, storage.PushWriter(), nil)
		if len(metrics) != 1 {
			t.Fatalf("got %d metrics, want 1", len(metrics))
		}
		if metrics[0].Instance != "mic-1" || metrics[0].Source != "webex-cloud" {
			t.Fatalf("instance/source = %q/%q, want mic-1/webex-cloud", metrics[0].Instance, metrics[0].Source)
		}
	})

	t.Run("a push never carries a native probe key", func(t *testing.T) {
		metrics := deriveMetrics(&ogv1.TelemetryBatch{
			Metrics: []*ogv1.MetricSample{{Name: "icmp-rtt-avg", Instance: "mic-1", Value: 12.4}},
		}, componentArc(pushOwner()), pushOwner(), reg, storage.PushWriter(), nil)
		if len(metrics) != 0 {
			t.Fatalf("a pushed icmp-rtt-avg derived %+v, want it dropped", metrics)
		}
	})

	// The observer is the task's endpoint, by name (ADR-2877).
	t.Run("outpost lane falls back to the endpoint", func(t *testing.T) {
		metrics := deriveMetrics(&ogv1.TelemetryBatch{
			Metrics: []*ogv1.MetricSample{{Name: "icmp-rtt-avg", Value: 12.4}},
		}, componentArc(outpostOwner()), outpostOwner(), reg, storage.OutpostWriter(outpostOwner().ComponentID, outpostOwner().EndpointName), nil)
		if len(metrics) != 1 {
			t.Fatalf("got %d metrics, want 1", len(metrics))
		}
		if metrics[0].Instance != "api" || metrics[0].Source != "api" {
			t.Fatalf("instance/source = %q/%q, want the endpoint's api/api", metrics[0].Instance, metrics[0].Source)
		}
	})
}

// A log line's own source wins, else the batch's.
func TestLogLineSourceFallsBackToTheBatch(t *testing.T) {
	logs := logLineWrites(&ogv1.TelemetryBatch{
		Source: "webex-cloud",
		Logs: []*ogv1.LogLine{
			{Message: "explicit", Source: "media"},
			{Message: "inherited"},
		},
	}, "boardroom-a-bar")
	if len(logs) != 2 {
		t.Fatalf("got %d log writes, want 2", len(logs))
	}
	if logs[0].Source != "media" {
		t.Fatalf("explicit line source = %q, want media", logs[0].Source)
	}
	if logs[1].Source != "webex-cloud" {
		t.Fatalf("inherited line source = %q, want the batch's webex-cloud", logs[1].Source)
	}
	for _, l := range logs {
		if l.OwnerKind != "component" || l.OwnerID != "boardroom-a-bar" {
			t.Fatalf("log owner = %s/%s, want the authorized component", l.OwnerKind, l.OwnerID)
		}
	}
}

// A pushed line names the endpoint it arrived through (#1024): a webhook's
// post lands under its endpoint's name, as a task's collected line does.
func TestAPushedLineKeepsItsEndpointInstance(t *testing.T) {
	logs := logLineWrites(&ogv1.TelemetryBatch{
		Source: "webhook",
		Logs:   []*ogv1.LogLine{{Message: "{}", Instance: "webhook"}, {Message: "bare"}},
	}, "ucc-1")
	if logs[0].Instance != "webhook" || logs[1].Instance != "" {
		t.Fatalf("instances = %q, %q; want webhook, then none", logs[0].Instance, logs[1].Instance)
	}
}

// An outpost's self-logs resolve ts and source exactly as a push's lines do (the
// shared per-line helpers), and every write is stamped with the publishing
// outpost: the origin-true landing #589 split out of log_line.
func TestOutpostLogWritesStampTheOutpost(t *testing.T) {
	logs := outpostLogWrites(&ogv1.TelemetryBatch{
		Source: "outpost",
		Logs: []*ogv1.LogLine{
			{Message: "explicit", Source: "collection", Severity: "warning"},
			{Message: "inherited"},
		},
	}, "site-a")
	if len(logs) != 2 {
		t.Fatalf("got %d outpost log writes, want 2", len(logs))
	}
	if logs[0].Source != "collection" || logs[0].Severity != "warning" {
		t.Fatalf("explicit line = %+v, want source collection severity warning", logs[0])
	}
	if logs[1].Source != "outpost" {
		t.Fatalf("inherited line source = %q, want the batch's outpost", logs[1].Source)
	}
	for _, l := range logs {
		if l.Outpost != "site-a" {
			t.Fatalf("outpost log stamped %q, want the publishing outpost site-a", l.Outpost)
		}
	}
}

// A sample naming its namespace lands there (#1433): builtin/x while the operator's
// x shadows it carries builtin to the write; a namespace that is the one the bare
// name resolves to still names it (#1457), so the write reads x there exactly,
// and is flagged as the bare row so the rules reading the key still judge it;
// a bare sample walks the search path; a namespace holding no x drops it.
func TestDerivedSamplesCarryTheirNamespace(t *testing.T) {
	reg := collection.NewCatalog(
		[]storage.MetricType{{Name: "x", Official: true}, {Name: "x"}},
		[]storage.PropertyType{{Name: "p", DataType: "string", Official: true}, {Name: "p", DataType: "string"}},
		[]storage.EventType{{Name: "e", Official: true}, {Name: "e"}},
	)
	ev := &ogv1.TelemetryBatch{
		Metrics: []*ogv1.MetricSample{
			{Namespace: "builtin", Name: "x", Value: 1}, {Namespace: "local", Name: "x", Value: 2},
			{Name: "x", Value: 3}, {Namespace: "acme", Name: "x", Value: 4},
		},
		Properties: []*ogv1.PropertySample{{Namespace: "builtin", Name: "p", ValueJson: `"a"`}, {Namespace: "acme", Name: "p", ValueJson: `"b"`}},
		Events:     []*ogv1.EventSample{{Namespace: "builtin", Name: "e", Message: "m"}, {Namespace: "acme", Name: "e", Message: "n"}},
	}
	arc := sampleArc{Kind: "component", ID: "disp-1"}
	w := storage.PushWriter()
	m := deriveMetrics(ev, arc, storage.TaskOwner{}, reg, w, nil)
	want := []struct {
		ns   string
		bare bool
	}{{"builtin", false}, {"local", true}, {"", false}}
	if len(m) != len(want) {
		t.Fatalf("metrics = %+v, want %d: acme holds no x", m, len(want))
	}
	for i, w := range want {
		if m[i].Namespace != w.ns || m[i].BareInEffect != w.bare {
			t.Errorf("metric %v carries namespace %q bare %v, want %q bare %v", m[i].Value, m[i].Namespace, m[i].BareInEffect, w.ns, w.bare)
		}
	}
	if p := deriveProperties(ev, arc, storage.TaskOwner{}, reg, w, nil); len(p) != 1 || p[0].Namespace != "builtin" {
		t.Errorf("properties = %+v, want builtin/p only", p)
	}
	if e := deriveEvents(ev, arc, storage.TaskOwner{}, reg, w, nil); len(e) != 1 || e[0].Namespace != "builtin" {
		t.Errorf("events = %+v, want builtin/e only", e)
	}
}
