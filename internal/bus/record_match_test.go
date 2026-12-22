package bus

import (
	"context"
	"maps"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	ogv1 "github.com/hyperscaleav/omniglass/proto/og/v1"
)

// matchStore counts matching passes.
type matchStore struct {
	fakeStore
	passes atomic.Int64
}

func (m *matchStore) MatchRecords(context.Context) (storage.MatchResult, error) {
	m.passes.Add(1)
	return storage.MatchResult{}, nil
}

func TestRecordMatchRunsOnTheClock(t *testing.T) {
	st := &matchStore{}
	runsOnTheClock(t, st, "record-match", func() bool { return st.passes.Load() > 0 })
}

// The fan-out gathers, of each record a batch names, the fields some driver
// compares and no others: placed or not, the record's own ID when it is
// compared, never a value on an instance or one its type refuses.
func TestTheFanOutGathersComparedFields(t *testing.T) {
	reg := collection.NewCatalog(nil, []storage.PropertyType{
		{Name: "serial-number", DataType: "string"}, {Name: "ucc-room-id", DataType: "string"}, {Name: "call-state", DataType: "string"}}, nil).
		WithCompared(map[string]bool{"serial-number": true, "ucc-room-id": true})
	dev := &ogv1.Identity{Key: "ucc-device-id", Value: "d1"}
	prop := func(id *ogv1.Identity, name, value, instance string) *ogv1.PropertySample {
		return &ogv1.PropertySample{Name: name, ValueJson: value, Instance: instance, Identity: id}
	}
	p := planFanOut(&ogv1.TelemetryBatch{
		Metrics: []*ogv1.MetricSample{{Name: "participant-count", Value: 1, Identity: room("r2")}},
		Properties: []*ogv1.PropertySample{
			prop(dev, "serial-number", `"SN1"`, ""), prop(dev, "ucc-room-id", `"r1"`, ""), prop(dev, "call-state", `"idle"`, ""),
			prop(dev, "serial-number", `"part"`, "cam-1"),
			prop(&ogv1.Identity{Key: "ucc-device-id", Value: "d2"}, "serial-number", `7`, ""),
			prop(room("r1"), "call-state", `"idle"`, ""),
		}}, "svc", "cloud", "", map[storage.IdentityKey]storage.IdentityOwner{{Key: "ucc-device-id", Value: "d1"}: {Kind: "component", ID: "c", RelationshipID: "r"}},
		fanKeys(), reg, time.Now(), nil)
	got := map[string]map[string]string{}
	for _, r := range p.records {
		if r.ServiceID != "svc" {
			t.Errorf("record of service %q", r.ServiceID)
		}
		got[r.Key+" "+r.Value] = r.Fields
	}
	want := map[string]map[string]string{
		"ucc-device-id d1": {"serial-number": "SN1", "ucc-room-id": "r1"},
		"ucc-room-id r1":   {"ucc-room-id": "r1"},
		"ucc-room-id r2":   {"ucc-room-id": "r2"},
	}
	if len(got) != len(want) {
		t.Fatalf("gathered %v, want %v", got, want)
	}
	for k := range want {
		if !maps.Equal(got[k], want[k]) {
			t.Errorf("%s: %v, want %v", k, got[k], want[k])
		}
	}
}

const pushedDevices = `{"version": 1, "transport": "https",
	"inputs": [{"name": "host", "kind": "string", "required": true}, {"name": "port", "kind": "number", "default": "443"}],
	"polls": [{"name": "devices", "schedule": {"every": "30s"}, "records": "devices", "request": {"path": "/devices"},
		"record_key": {"key": "ucc-device-id", "extract": {"jsonpath": "id"}},
		"emits": [{"name": "serial-number", "extract": {"jsonpath": "sn"}}, {"name": "software-version", "extract": {"jsonpath": "v"}}]}],
	"provides": [{"type": "manages", "instances": "records", "for": "component", "record_key": {"key": "ucc-device-id"},
		"match": ["record[\"serial-number\"] == component[\"serial-number\"]"]}]}`

// A push from a service links its records to what they match and their values
// land there from the next push on. One that names the serial number of a
// component outside the service's location lands nothing there, however it
// says so.
func TestAPushLandsOnlyOnWhatMatchesInItsServicesLocation(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newFanIngest(t)
	all, name := scope.Set{All: true}, "device-cloud"
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	_, err := f.gw.CreateDriver(f.ctx, "", storage.Driver{Name: name, Label: name, Version: "1.0.0", Spec: []byte(pushedDevices)})
	must(err)
	_, err = f.gw.CreateProduct(f.ctx, "", storage.Product{Name: name, Label: name, Kind: string(storage.ProductService), DriverID: &name, ComponentType: "display"})
	must(err)
	north, south := "north", "south"
	ids := map[string]string{}
	for _, l := range []string{north, south} {
		_, err := f.gw.CreateLocation(f.ctx, "", storage.LocationSpec{Name: l, LocationType: "campus"}, all, all)
		must(err)
	}
	for c, spec := range map[string]storage.ComponentSpec{
		name:     {ProductName: &name, LocationName: &north, Match: storage.MatchUse{ComponentUpdate: all, SystemUpdate: all}},
		"inside": {LocationName: &north}, "outside": {LocationName: &south}} {
		spec.Name = c
		made, err := f.gw.CreateComponent(f.ctx, "", spec, all, all, all, all, all)
		must(err)
		ids[c] = made.ID
	}
	for _, c := range []string{"inside", "outside"} {
		_, err := f.gw.SetProperty(f.ctx, f.actor, "component", ids[c], "serial-number", "", []byte(`"SN-`+c+`"`), all, all)
		must(err)
	}
	push := func() {
		t.Helper()
		ev := &ogv1.TelemetryBatch{Owner: &ogv1.Owner{Kind: "component", Ref: ids[name]}}
		for rec, sn := range map[string]string{"d1": "SN-inside", "d2": "SN-outside", ids["outside"]: "SN-outside"} {
			id := &ogv1.Identity{Key: "ucc-device-id", Value: rec}
			ev.Properties = append(ev.Properties, &ogv1.PropertySample{Name: "serial-number", ValueJson: `"` + sn + `"`, Identity: id},
				&ogv1.PropertySample{Name: "software-version", ValueJson: `"1.2"`, Identity: id})
		}
		f.deliver(t, collection.APITelemetrySubject, ev, "")
	}
	push()
	_, err = f.gw.MatchRecords(f.ctx)
	must(err)
	push()
	// The service keeps the records' values (#3820); the component that
	// matches reads its record's version through the link, one the service
	// reported before the match too, and the one outside reads none.
	version := func(c string) string {
		t.Helper()
		effs, err := f.gw.EffectiveProperties(f.ctx, "component", ids[c], all)
		must(err)
		for _, e := range effs {
			if e.PropertyTypeName == "software-version" && e.Reconciliation != nil {
				return string(e.Reconciliation.Is)
			}
		}
		return ""
	}
	if got := version("inside"); got != `"1.2"` {
		t.Errorf("the component that matches reads version %s, want \"1.2\"", got)
	}
	if got := version("outside"); got != "" {
		t.Errorf("the component outside the service's location reads version %s, want none", got)
	}
	if n := f.count(t, `select count(*) from unmatched_record where upstream_component_id = $1`, ids[name]); n != 2 {
		t.Errorf("%d records unmatched, want the two outside", n)
	}
}
