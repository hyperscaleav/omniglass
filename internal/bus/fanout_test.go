package bus

import (
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/storage"
	ogv1 "github.com/hyperscaleav/omniglass/proto/og/v1"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func fanCatalog() collection.Catalog {
	return collection.NewCatalog(
		[]storage.MetricType{{Name: "participant-count"}, {Name: "tcp-connect-time"}},
		[]storage.PropertyType{{Name: "call-state", DataType: "string"}, {Name: "ucc-room-id", DataType: "string"}},
		[]storage.EventType{{Name: "call-started"}})
}

func room(id string) *ogv1.Identity { return &ogv1.Identity{Key: "ucc-room-id", Value: id} }

// TestSplitIdentified: a batch's identified samples are taken out for the
// fan-out, and what stays is exactly the managing component's own samples, untouched.
func TestSplitIdentified(t *testing.T) {
	ev := &ogv1.TelemetryBatch{
		Source:     "webhook",
		Metrics:    []*ogv1.MetricSample{{Name: "participant-count", Value: 3, Identity: room("zr-a")}, {Name: "tcp-connect-time", Value: 1}},
		Properties: []*ogv1.PropertySample{{Name: "call-state", ValueJson: `"active"`, Identity: room("zr-a")}},
		Events:     []*ogv1.EventSample{{Name: "call-started", Message: "m", Identity: room("zr-b")}},
		Logs:       []*ogv1.LogLine{{Message: "raw"}},
	}
	own, fanned := splitIdentified(ev)
	if len(own.GetMetrics()) != 1 || own.GetMetrics()[0].GetName() != "tcp-connect-time" || len(own.GetProperties()) != 0 || len(own.GetEvents()) != 0 || len(own.GetLogs()) != 1 {
		t.Fatalf("own = %v, want the unidentified metric and the log line", own)
	}
	if fanned == nil || len(fanned.GetMetrics()) != 1 || len(fanned.GetProperties()) != 1 || len(fanned.GetEvents()) != 1 {
		t.Fatalf("fanned = %v, want every identified sample", fanned)
	}
	if o, f := splitIdentified(&ogv1.TelemetryBatch{Metrics: []*ogv1.MetricSample{{Name: "tcp-connect-time"}}}); f != nil || len(o.GetMetrics()) != 1 {
		t.Fatal("a batch naming no identity split off a fan-out")
	}
}

// TestPlanFanOut: each sample naming a record lands on what the record's
// relationship says it is about, at the instance the wire names (an identified table's row,
// ADR-2865; empty for the owner's own value),
// naming its service and endpoint in source, admitted only for a collected
// key, with the id of each relationship that placed one; two records about
// one system share its rows. A record no relationship names lands about itself
// (#3820) and is listed as unmatched, dated by the server's clock and naming only
// catalog keys; one that is no valid record is dropped whole.
func TestPlanFanOut(t *testing.T) {
	t0 := time.Date(2026, 10, 29, 9, 0, 0, 0, time.UTC)
	fanned := &ogv1.TelemetryBatch{
		Metrics: []*ogv1.MetricSample{
			{Name: "participant-count", Value: 3, Instance: "cam-1", Identity: room("zr-a")},
			{Name: "tcp-connect-time", Value: 1, Identity: room("zr-a")}, // an outpost-probe key: refused
			{Name: "participant-count", Value: 2, Identity: room("zr-x"), Ts: timestamppb.New(t0)},
			{Name: "bad\x00name", Value: 2, Identity: room("zr-x")}, // no catalog key: counted, never named
		},
		Properties: []*ogv1.PropertySample{
			{Name: "call-state", ValueJson: `"active"`, Identity: room("zr-x"), Ts: timestamppb.New(t0.Add(time.Minute))},
			{Name: "call-state", ValueJson: `"idle"`, Identity: &ogv1.Identity{Key: "ucc-room-id", Value: "bad\x00id"}},
		},
		Events: []*ogv1.EventSample{{Name: "call-started", Message: "started", Identity: room("zr-a2")}},
	}
	owners := map[storage.IdentityKey]storage.IdentityOwner{
		{Key: "ucc-room-id", Value: "zr-a"}:  {Kind: "system", ID: "sys-a", RelationshipID: "rel-a"},
		{Key: "ucc-room-id", Value: "zr-a2"}: {Kind: "system", ID: "sys-a", RelationshipID: "rel-a2"},
		{Key: "ucc-room-id", Value: "zr-b"}:  {Kind: "system", ID: "sys-b", RelationshipID: "rel-b"}, // named by no sample
	}
	p := planFanOut(fanned, "observer-1", "meetings-cloud", "webhook", owners, nil, fanCatalog(), t0.Add(time.Hour), nil)

	if len(p.rows.Metrics) != 2 || len(p.rows.Events) != 1 || len(p.rows.Properties) != 1 {
		t.Fatalf("rows = %+v, want zr-a's metric and event, and zr-x's metric and property", p.rows)
	}
	if x, s := p.rows.Metrics[1], p.rows.Properties[0]; x.OwnerKind != "record" || x.Value != 2 || !x.TS.Equal(t0) || x.Record == nil || x.Record.Value != "zr-x" ||
		s.OwnerKind != "record" || s.Record != x.Record {
		t.Errorf("zr-x's rows = %+v and %+v, want both about the record zr-x, linked to nothing", x, s)
	}
	m := p.rows.Metrics[0]
	if m.OwnerKind != "system" || m.OwnerID != "sys-a" || m.Instance != "cam-1" || m.Source != "meetings-cloud/webhook" || m.Value != 3 {
		t.Errorf("fanned metric = %+v, want on sys-a at instance cam-1, source meetings-cloud/webhook", m)
	}
	if e := p.rows.Events[0]; e.OwnerID != "sys-a" || e.Instance != "" || e.Source != "meetings-cloud/webhook" {
		t.Errorf("fanned event = %+v", e)
	}
	if got := strings.Join(p.rows.Relationships, ","); got != "rel-a,rel-a2" {
		t.Errorf("relationships = %s, want the two that placed a row, once each", got)
	}
	if p.rows.Writer.Component != "observer-1" {
		t.Errorf("writer = %+v, want the service's own fan-out writer", p.rows.Writer)
	}
	if len(p.unmatched) != 1 {
		t.Fatalf("unmatched = %+v, want zr-x alone (the invalid one is not kept)", p.unmatched)
	}
	u := p.unmatched[0]
	if u.ManagedByID != "observer-1" || u.Key != "ucc-room-id" || u.Value != "zr-x" || u.Count != 3 ||
		!u.FirstAt.Equal(t0.Add(time.Hour)) || !u.LastAt.Equal(t0.Add(time.Hour)) || strings.Join(u.Keys, ",") != "call-state,participant-count" {
		t.Errorf("unmatched = %+v", u)
	}
	if p.invalid != 1 {
		t.Errorf("invalid = %d, want the one sample whose identity carries a NUL", p.invalid)
	}
}
