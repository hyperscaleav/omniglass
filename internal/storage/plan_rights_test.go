package storage_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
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
	for _, l := range []storage.LocationSpec{{Name: "hq", LocationType: "building"}, {Name: "f1", LocationType: "floor", ParentName: ptr("hq")}, {Name: "annex", LocationType: "building"}, {Name: "f1x", LocationType: "floor", ParentName: ptr("hq")}, {Name: "f1x", LocationType: "floor", ParentName: ptr("annex")}} {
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

	if _, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "bay", ParentName: ptr("wing")}, all, all, all); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "loose"}, all, all, all); err != nil {
		t.Fatal(err)
	}
	named := func(name string, ps storage.PlannedSystem) storage.PlannedSystem {
		ps.System.Name = name
		return ps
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
		// Every spelling of a reference, and a batch over several places: the
		// check resolves them all at once and the write one row at a time.
		"a location by its address":           {room(nil, ptr("hq.f1"))},
		"a location by its id":                {room(nil, ptr(place["f1"]))},
		"a location by its id in capitals":    {room(nil, ptr(strings.ToUpper(place["f1"])))},
		"a location by an address, missing":   {room(nil, ptr("hq.nowhere"))},
		"a location by no address at all":     {room(nil, ptr("hq..f1"))},
		"a location two places go by":         {room(nil, ptr("f1x"))},
		"one of two places, by its address":   {room(nil, ptr("annex.f1x"))},
		"a parent by its address":             {room(ptr("annex.$sys.wing"), nil)},
		"a parent by its nested address":      {room(ptr("annex.$sys.wing.bay"), nil)},
		"a parent by its address, elsewhere":  {room(ptr("hq.$sys.wing"), nil)},
		"a parent with no place, by address":  {room(ptr("$sys.loose"), nil)},
		"a parent by its id":                  {room(ptr(wing.ID), nil)},
		"a parent spelled as a location":      {room(ptr("hq.f1"), nil)},
		"the platform system as the parent":   {room(ptr(storage.PlatformSystemName), ptr("f1"))},
		"rows in three places":                {named("r1", room(nil, ptr("hq.f1"))), named("r2", room(nil, ptr("annex"))), named("r3", room(ptr("wing"), ptr("hq")))},
		"rows in three places, another order": {named("r1", room(ptr("wing"), ptr("hq"))), named("r2", room(nil, ptr("annex"))), named("r3", room(nil, ptr("f1")))},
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
	// location:read decides what a row may name: the check must leave a place
	// the caller cannot see to the write, never answer for it.
	held := append(slices.Clone(rights), storage.PlanRight{Resource: "location", Action: "read"})
	refusals := map[string]int{}
	for landing, systems := range landings {
		for _, held := range held {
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

// TestPlanReachLeavesARepeatedNameToTheWrite (#3306): a row whose parent is an
// earlier row of the batch lands even when a system elsewhere, one the caller
// may read but not create under, already goes by that name. The check must not
// refuse for that other system.
func TestPlanReachLeavesARepeatedNameToTheWrite(t *testing.T) {
	t.Parallel()
	gw, _ := planFixture(t)
	ctx, all := context.Background(), scope.Set{All: true}
	hq, err := gw.CreateLocation(ctx, "", storage.LocationSpec{Name: "hq", LocationType: "building"}, all, all)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateLocation(ctx, "", storage.LocationSpec{Name: "annex", LocationType: "building"}, all, all); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "floor", LocationName: ptr("annex")}, all, all, all); err != nil {
		t.Fatal(err)
	}
	sc := storage.NewPlanScopes(func(resource, action string) scope.Set {
		if resource == "system" && action == "create" {
			return scope.Set{LocationIDs: []string{hq.ID}}
		}
		return all
	}, true)
	batch := []storage.PlannedSystem{
		{System: storage.SystemSpec{Name: "floor", LocationName: ptr("hq")}},
		{System: storage.SystemSpec{Name: "room", ParentName: ptr("floor")}},
	}
	if _, err := gw.BatchCreatePlannedSystems(ctx, "", batch, sc, true); err != nil {
		t.Fatalf("the write refuses: %v", err)
	}
	if err := gw.CheckPlanReach(ctx, batch, sc); err != nil {
		t.Errorf("the write lands and the check refuses: %v", err)
	}
	if err := gw.CheckPlanReach(ctx, batch[1:], sc); !errors.Is(err, storage.ErrParentSystemForbidden) {
		t.Errorf("with no earlier row of that name the check answers %v, want the parent refused", err)
	}
}
