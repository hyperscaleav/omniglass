package storage_test

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The variables list takes the read scope into its query, the way the secrets
// list does (#4228): a root reaches the owners of its own tier at and below it,
// a platform row needs the whole install, and the order never changes.
func TestListVariablesScope(t *testing.T) {
	t.Parallel()
	gw := variableGateway(t)
	ctx := context.Background()

	mustLoc(t, gw, "campus", "campus", nil)
	mustLoc(t, gw, "bldg", "building", strptr("campus"))
	mustLoc(t, gw, "room", "room", strptr("bldg"))
	mustLoc(t, gw, "annex", "building", strptr("campus"))
	comp, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "codec-1", LocationName: strptr("room")}, all, all, all, all, all)
	if err != nil {
		t.Fatalf("component: %v", err)
	}
	sys, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "av-1", LocationName: strptr("room")}, all, all, all)
	if err != nil {
		t.Fatalf("system: %v", err)
	}

	mk := func(name, label, ownerKind string, owner *string) {
		t.Helper()
		if _, err := gw.CreateVariable(ctx, "", storage.VariableSpec{
			Name: name, Label: label, ValueType: "int", OwnerKind: ownerKind, OwnerName: owner, Value: json.RawMessage(`1`),
		}, all); err != nil {
			t.Fatalf("variable %s: %v", name, err)
		}
	}
	mk("in-room", "", "location", strptr("room"))
	mk("in-bldg", "B", "location", strptr("bldg"))
	mk("in-annex", "A", "location", strptr("annex"))
	mk("on-codec", "", "component", strptr("codec-1"))
	mk("on-av", "", "system", strptr("av-1"))
	mk("install-wide", "C", "platform", nil)

	id := func(name string) string { return mustLocID(t, gw, name) }
	names := func(set scope.Set) []string {
		t.Helper()
		got, err := gw.ListVariables(ctx, set)
		if err != nil {
			t.Fatalf("list %+v: %v", set, err)
		}
		out := []string{}
		for _, v := range got {
			// The seeded platform settings show only to a read of everything.
			if set.All && strings.HasPrefix(v.Name, "capacity-") {
				continue
			}
			out = append(out, v.Name)
		}
		return out
	}
	for _, tc := range []struct {
		what string
		set  scope.Set
		want []string
	}{
		// Labelled rows by label, then unlabelled by name, in every arm.
		{"everything", all, []string{"in-annex", "in-bldg", "install-wide", "in-room", "on-av", "on-codec"}},
		{"a location and below", scope.Set{IDs: []string{id("bldg")}}, []string{"in-bldg", "in-room"}},
		{"a root above both", scope.Set{IDs: []string{id("campus")}}, []string{"in-annex", "in-bldg", "in-room"}},
		{"the root left out", scope.Set{IDs: []string{id("bldg")}, ExcludeRootIDs: []string{id("bldg")}}, []string{"in-room"}},
		{"self only", scope.Set{SelfIDs: []string{id("bldg")}}, []string{"in-bldg"}},
		{"two grants", scope.Set{IDs: []string{id("annex")}, SelfIDs: []string{id("room")}}, []string{"in-annex", "in-room"}},
		{"a component root", scope.Set{IDs: []string{comp.ID}}, []string{"on-codec"}},
		{"a system root", scope.Set{IDs: []string{sys.ID}}, []string{"on-av"}},
		{"nothing", scope.Set{}, []string{}},
	} {
		if got := names(tc.set); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %v, want %v", tc.what, got, tc.want)
		}
	}
}
