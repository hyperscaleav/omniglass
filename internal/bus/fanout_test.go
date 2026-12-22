package bus

import (
	"fmt"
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

// Stand-in ids of the record keys, as the batch's resolution carries them.
const (
	roomKeyID   = "00000000-0000-0000-0000-00000000000a"
	deviceKeyID = "00000000-0000-0000-0000-00000000000b"
)

// fanKeys is the ids of the record keys the unit tests name.
func fanKeys() map[string]string {
	return map[string]string{"ucc-room-id": roomKeyID, "ucc-device-id": deviceKeyID}
}

// roomInstance is the instance the service keeps room record value under.
func roomInstance(value string) string { return storage.RecordInstance(roomKeyID, value, "") }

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
// one system share its rows. A record no relationship names lands on nothing
// and is counted as unmatched, dated by the server's clock and naming only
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
	fanned.Metrics = append(fanned.Metrics, &ogv1.MetricSample{Name: "participant-count", Value: 5, Instance: "cam-2", Identity: room("zr-c")})
	owners := map[storage.IdentityKey]storage.IdentityOwner{
		{Key: "ucc-room-id", Value: "zr-a"}:  {Kind: "system", ID: "sys-a", RelationshipID: "rel-a"},
		{Key: "ucc-room-id", Value: "zr-a2"}: {Kind: "system", ID: "sys-a", RelationshipID: "rel-a2"},
		{Key: "ucc-room-id", Value: "zr-b"}:  {Kind: "system", ID: "sys-b", RelationshipID: "rel-b"},      // named by no sample
		{Key: "ucc-room-id", Value: "zr-c"}:  {Kind: "component", ID: "codec-c", RelationshipID: "rel-c"}, // a component's record
	}
	p := planFanOut(fanned, "observer-1", "meetings-cloud", "webhook", owners, fanKeys(), fanCatalog(), t0.Add(time.Hour), nil)

	if len(p.rows.Metrics) != 1 || len(p.rows.Events) != 1 || len(p.rows.Properties) != 0 {
		t.Fatalf("rows = %+v, want zr-a's metric and event only", p.rows)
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
	// The unmatched record's values and the component's record's value stay
	// with the service, each under its record (#3820): its own rows, its own
	// source, at the record's instance (and the sample's own instance after it).
	var kept []string
	for _, m := range p.kept.Metrics {
		kept = append(kept, fmt.Sprintf("metric %s %s/%s [%s] %s %v", m.Key, m.OwnerKind, m.OwnerID, m.Instance, m.Source, m.Value))
	}
	for _, r := range p.kept.Properties {
		kept = append(kept, fmt.Sprintf("property %s %s/%s [%s] %s %v", r.Key, r.OwnerKind, r.OwnerID, r.Instance, r.Source, r.Value))
	}
	want := []string{
		"metric participant-count component/observer-1 [" + roomInstance("zr-x") + "] webhook 2",
		"metric participant-count component/observer-1 [" + roomInstance("zr-c") + "/cam-2] webhook 5",
		"property call-state component/observer-1 [" + roomInstance("zr-x") + "] webhook active",
	}
	if strings.Join(kept, "|") != strings.Join(want, "|") {
		t.Errorf("kept on the service = %v, want %v", kept, want)
	}
	if !p.kept.Metrics[0].TS.Equal(t0) || !p.kept.Properties[0].TS.Equal(t0.Add(time.Minute)) {
		t.Errorf("kept times = %v, %v, want each sample's own", p.kept.Metrics[0].TS, p.kept.Properties[0].TS)
	}
	for _, r := range p.rows.Relationships {
		if r == "rel-c" {
			t.Errorf("relationships = %v: a component's record lands nothing to check", p.rows.Relationships)
		}
	}
}

// A service keeps a record's sample under the record's key and value, and a
// sample that names a part of the record (its own instance) under those and
// the part (#3820).
func TestRecordInstanceNamesTheRecordAndItsPart(t *testing.T) {
	for _, c := range []struct{ rec, instance, want string }{
		{roomInstance("zr-1"), "", roomKeyID + ":zr-1"},
		{roomInstance("zr-1"), "cam-2", roomKeyID + ":zr-1/cam-2"},
	} {
		if got := recordInstance(c.rec, c.instance); got != c.want {
			t.Errorf("recordInstance(%q, %q) = %q, want %q", c.rec, c.instance, got, c.want)
		}
	}
}

// Two records of one service that share a value under two keys (a room and
// a device both "7") are two records: each is kept under its own instance,
// and only the linked one names its relationship (#3820). A record whose key
// no catalog holds names no record and is dropped.
func TestTwoKeysThatShareAValueAreKeptApart(t *testing.T) {
	device := &ogv1.Identity{Key: "ucc-device-id", Value: "7"}
	p := planFanOut(&ogv1.TelemetryBatch{Metrics: []*ogv1.MetricSample{
		{Name: "participant-count", Value: 1, Identity: room("7")},
		{Name: "participant-count", Value: 2, Identity: device},
		{Name: "participant-count", Value: 3, Identity: &ogv1.Identity{Key: "no-such-key", Value: "7"}},
	}}, "svc", "cloud", "", map[storage.IdentityKey]storage.IdentityOwner{{Key: "ucc-device-id", Value: "7"}: {Kind: "component", ID: "codec-c", RelationshipID: "rel-d"}},
		fanKeys(), fanCatalog(), time.Now(), nil)
	got := map[string]string{}
	for _, m := range p.kept.Metrics {
		got[fmt.Sprint(m.Value)] = m.Instance + " " + m.Record.Relationship
	}
	want := map[string]string{"1": roomKeyID + ":7 ", "2": deviceKeyID + ":7 rel-d"}
	if len(got) != len(want) || got["1"] != want["1"] || got["2"] != want["2"] {
		t.Errorf("kept = %v, want the room's and the device's 7 apart, %v", got, want)
	}
	if p.invalid != 1 {
		t.Errorf("invalid = %d, want the one sample whose key no catalog holds", p.invalid)
	}
}

// A row kept under a record names the relationship that links the whole
// record to a component, and none for a record no relationship links to a
// component or for a part of a record (#3820).
func TestAKeptRowNamesTheRelationshipOfItsWholeRecord(t *testing.T) {
	linked := storage.IdentityOwner{Kind: "component", ID: "codec", RelationshipID: "rel-1"}
	for _, c := range []struct {
		name     string
		owner    storage.IdentityOwner
		instance string
		want     string
	}{
		{"the whole record", linked, "", "rel-1"},
		{"a part of the record", linked, "camera-1", ""},
		{"a record nothing links", storage.IdentityOwner{}, "", ""},
	} {
		if got := keptRelationship(c.owner, c.instance); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
