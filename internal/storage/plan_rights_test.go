package storage_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// TestPlanReachAgreesWithTheWrite (#3306): for every right a create given
// slots needs, held in every shape of scope, at every place a system can land,
// the check before the write refuses exactly what the write refuses, with the
// same kind of answer (forbidden, or not found for a read).
func TestPlanReachAgreesWithTheWrite(t *testing.T) {
	t.Parallel()
	gw, _ := planFixture(t)
	ctx := context.Background()
	all := scope.Set{All: true}
	disp := storagetest.MintProduct(t, ctx, gw, "display")
	std, sysType := "plan-room", "meeting"
	holdStandard(t, gw, storage.StandardFromTemplate{Template: "plan-room-template", Name: std, Label: "Plan Room", Slots: []storage.TemplateSlot{
		{SystemSlotSpec: storage.SystemSlotSpec{Name: "screen", AcceptedTypes: []string{"display"}}},
	}})
	place := map[string]string{}
	for _, l := range []storage.LocationSpec{{Name: "hq", LocationType: "building"}, {Name: "f1", LocationType: "floor", ParentName: ptr("hq")}, {Name: "annex", LocationType: "building"}} {
		made, err := gw.CreateLocation(ctx, "", l, all, all)
		if err != nil {
			t.Fatal(err)
		}
		place[l.Name] = made.ID
	}
	wing, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "wing", LocationName: ptr("annex")}, all, all, all)
	if err != nil {
		t.Fatal(err)
	}

	room := func(parent, location *string) storage.PlannedSystem {
		return storage.PlannedSystem{System: storage.SystemSpec{Name: "room", SystemTypeID: &sysType, StandardID: &std, ParentName: parent, LocationName: location},
			Components: []storage.PlannedComponent{{Slot: "screen", Component: storage.ComponentSpec{ProductName: &disp.Name},
				Endpoints: []storage.EndpointSpec{{Transport: "tcp", Params: []byte(`{"target":"10.9.8.7:80"}`)}}}}}
	}
	floor := storage.PlannedSystem{System: storage.SystemSpec{Name: "floor", ParentName: ptr("wing")}}
	placedFloor := storage.PlannedSystem{System: storage.SystemSpec{Name: "floor", LocationName: ptr("hq")}}
	landings := map[string][]storage.PlannedSystem{
		"a root on a floor":                     {room(nil, ptr("f1"))},
		"a root with no location":               {room(nil, nil)},
		"a child of a system":                   {room(ptr("wing"), ptr("f1"))},
		"a child with no location":              {room(ptr("wing"), nil)},
		"a child of an earlier child":           {floor, room(ptr("floor"), ptr("f1"))},
		"a child of an earlier placed root":     {placedFloor, room(ptr("floor"), nil)},
		"a placed child of an earlier one":      {placedFloor, room(ptr("floor"), ptr("annex"))},
		"a parent that does not exist":          {room(ptr("nowhere"), ptr("f1"))},
		"a location that does not exist":        {room(nil, ptr("nowhere"))},
		"an earlier parent, no such location":   {floor, room(ptr("floor"), ptr("nowhere"))},
		"two earlier systems of the same name":  {floor, placedFloor, room(ptr("floor"), ptr("f1"))},
		"a name that is not one, out of reach":  {{System: storage.SystemSpec{Name: "Not A Name", ParentName: ptr("wing")}}},
		"a system with no components, a parent": {floor},
	}
	shapes := map[string]scope.Set{
		"none":                       {},
		"the building":               {LocationIDs: []string{place["hq"]}},
		"another building":           {LocationIDs: []string{place["annex"]}},
		"the parent":                 {IDs: []string{wing.ID}},
		"under the parent only":      {IDs: []string{wing.ID}, ExcludeRootIDs: []string{wing.ID}},
		"the parent's own row alone": {SelfIDs: []string{wing.ID}},
	}
	kind := func(err error) string {
		switch {
		case err == nil:
			return "lands"
		case errors.Is(err, storage.ErrSystemForbidden), errors.Is(err, storage.ErrComponentForbidden), errors.Is(err, storage.ErrEndpointForbidden):
			return "forbidden"
		case errors.Is(err, storage.ErrSystemNotFound), errors.Is(err, storage.ErrComponentNotFound), errors.Is(err, storage.ErrEndpointComponentNotFound):
			return "not found"
		}
		return "left to the write: " + err.Error()
	}
	rights := storage.PlanNeeds(true)
	if len(rights) != 7 {
		t.Fatalf("a create given slots needs %v, want the seven it always has", rights)
	}
	refusals := map[string]int{}
	for landing, systems := range landings {
		for _, held := range rights {
			for shape, set := range shapes {
				if held.Action == "create" && len(set.SelfIDs) > 0 {
					continue // a self grant never resolves to a create scope
				}
				sc := storage.NewPlanScopes(func(resource, action string) scope.Set {
					if resource == held.Resource && action == held.Action {
						return set
					}
					return all
				}, true)
				name := fmt.Sprintf("%s, %s over %s", landing, held, shape)
				check := gw.CheckPlanReach(ctx, systems, sc)
				_, write := gw.BatchCreatePlannedSystems(ctx, "", systems, sc, true)
				got, want := kind(check), kind(write)
				switch {
				case check == nil && want == "forbidden":
					t.Errorf("%s: the check passes and the write refuses: %v", name, write)
				case check == nil && want == "not found" && held.Resource == "component":
					t.Errorf("%s: the check passes and the write finds nothing: %v", name, write)
				case check != nil && got != want:
					t.Errorf("%s: the check answers %s (%v), the write %s (%v)", name, got, check, want, write)
				}
				if check != nil {
					var c, w *storage.BatchError
					if !errors.As(check, &c) || !errors.As(write, &w) || c.Index != w.Index {
						t.Errorf("%s: the check refuses %v, the write %v", name, check, write)
					}
					refusals[held.String()+" "+got]++
				}
			}
		}
	}
	for _, r := range rights {
		want := "forbidden"
		if r.Action == "read" {
			want = "not found"
		}
		if refusals[r.String()+" "+want] == 0 {
			t.Errorf("no case had the check refuse %s as %s", r, want)
		}
	}
}
