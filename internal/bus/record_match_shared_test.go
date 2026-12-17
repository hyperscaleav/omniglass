package bus

import (
	"testing"

	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	ogv1 "github.com/hyperscaleav/omniglass/proto/og/v1"
)

// Two records of one service that say one component's serial number are
// several (#3760): neither links, so the component's values do not flip
// between the two each poll.
func TestTwoRecordsWithOneSerialNumberNeverLandOnItsComponent(t *testing.T) {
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
	north := "north"
	_, err = f.gw.CreateLocation(f.ctx, "", storage.LocationSpec{Name: north, LocationType: "campus"}, all, all)
	must(err)
	ids := map[string]string{}
	for c, spec := range map[string]storage.ComponentSpec{
		name:    {ProductName: &name, LocationName: &north, Match: storage.MatchUse{ComponentUpdate: all, SystemUpdate: all}},
		"codec": {LocationName: &north}} {
		spec.Name = c
		made, err := f.gw.CreateComponent(f.ctx, "", spec, all, all, all, all, all)
		must(err)
		ids[c] = made.ID
	}
	_, err = f.gw.SetProperty(f.ctx, f.actor, "component", ids["codec"], "serial-number", "", []byte(`"SN-1"`), all, all)
	must(err)
	versions := `select count(*) from property p join property_type t on t.id = p.property_type_id where p.component_id = $1 and t.name = 'software-version'`
	for n := range 4 {
		ev := &ogv1.TelemetryBatch{Owner: &ogv1.Owner{Kind: "component", Ref: ids[name]}}
		for _, rec := range []string{"d1", "d2"} {
			id := &ogv1.Identity{Key: "ucc-device-id", Value: rec}
			ev.Properties = append(ev.Properties, &ogv1.PropertySample{Name: "serial-number", ValueJson: `"SN-1"`, Identity: id},
				&ogv1.PropertySample{Name: "software-version", ValueJson: `"` + rec + `"`, Identity: id})
		}
		f.deliver(t, collection.APITelemetrySubject, ev, "")
		_, err := f.gw.MatchRecords(f.ctx)
		must(err)
		if got := f.count(t, versions, ids["codec"]); got != 0 {
			t.Fatalf("poll %d: %d software versions landed on the component, want none", n, got)
		}
	}
	if got := f.count(t, `select count(*) from observation_relationship where ended_at is null and by = 'match'`); got != 0 {
		t.Errorf("%d links, want none", got)
	}
}
