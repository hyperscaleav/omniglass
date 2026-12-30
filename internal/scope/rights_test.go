package scope_test

import (
	"fmt"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/rbac"
	"github.com/hyperscaleav/omniglass/internal/scope"
)

func TestRightsOfHoldsEachDifferentScopeOnceOnTheTiersItReaches(t *testing.T) {
	idx := rbac.NewRoleIndex([]rbac.Role{
		{ID: "reader", Permissions: []string{"*:read"}},
		{ID: "builder", Permissions: []string{"location:update,move", "system:create,update,polish", "endpoint:run"}, Inherits: []string{"reader"}},
		{ID: "vault", Permissions: []string{"secret:bind"}},
	})
	permissions := []string{"location:read", "location:update", "location:move", "system:read", "system:create", "system:update",
		"component:read", "endpoint:run", "secret:bind", "tag:read", "user:read:admin", "nonsense"}
	at := func(role, kind, id, op string) scope.Grant {
		return scope.Grant{Role: role, ScopeKind: kind, ScopeID: id, ScopeOp: op}
	}
	set := func(ids, excluded, self, locations []string) scope.Set {
		return scope.Set{IDs: ids, ExcludeRootIDs: excluded, SelfIDs: self, LocationIDs: locations}
	}
	inSystem := func(s scope.Set, id string) scope.Set { s.SystemIDs = []string{id}; return s }
	none := []string{}
	cases := []struct {
		name   string
		grants []scope.Grant
		more   []string
		want   scope.Rights
	}{
		{"no grant", nil, nil, scope.Rights{}},
		{"everything", []scope.Grant{at("builder", "all", "", "")}, nil, scope.Rights{}},
		{"a location reaches what is placed in it", []scope.Grant{at("builder", "location", "L", "")}, nil, scope.Rights{
			Locations:  []scope.Set{set([]string{"L"}, none, none, none)},
			Systems:    []scope.Set{set(none, none, none, []string{"L"})},
			Components: []scope.Set{set(none, none, none, []string{"L"})}}},
		{"below a location only", []scope.Grant{at("builder", "location", "L", scope.OpSubtreeExclRoot)}, nil, scope.Rights{
			Locations:  []scope.Set{set([]string{"L"}, none, none, none), set([]string{"L"}, []string{"L"}, none, none)},
			Systems:    []scope.Set{set(none, none, none, []string{"L"})},
			Components: []scope.Set{set(none, none, none, []string{"L"})}}},
		{"one row alone", []scope.Grant{at("builder", "system", "S", scope.OpSelf)}, nil, scope.Rights{
			Systems: []scope.Set{set(none, none, []string{"S"}, nil)}}},
		{"a system reaches the components in it", []scope.Grant{at("builder", "system", "S", "")}, nil, scope.Rights{
			Systems:    []scope.Set{set([]string{"S"}, none, none, none)},
			Components: []scope.Set{inSystem(set(none, none, none, none), "S")}}},
		{"held over everything beside one location", []scope.Grant{at("reader", "all", "", ""), at("builder", "location", "L", "")}, nil, scope.Rights{
			Locations:  []scope.Set{set([]string{"L"}, none, none, none)},
			Systems:    []scope.Set{set(none, none, none, []string{"L"})},
			Components: []scope.Set{set(none, none, none, []string{"L"})}}},
		{"a secret's scope is split by tier", []scope.Grant{at("vault", "system", "S", ""), at("vault", "component", "C", ""), at("vault", "location", "L", "")}, nil, scope.Rights{
			Locations:  []scope.Set{set([]string{"L"}, none, none, none)},
			Systems:    []scope.Set{set([]string{"S"}, none, none, []string{"L"})},
			Components: []scope.Set{inSystem(set([]string{"C"}, none, none, []string{"L"}), "S")}}},
		// A permission counts from the day a route asks for it.
		{"a new permission", []scope.Grant{at("reader", "system", "S", ""), at("builder", "system", "T", "")}, []string{"system:polish"}, scope.Rights{
			Systems: []scope.Set{set([]string{"S", "T"}, none, none, none), set([]string{"T"}, none, none, none)}}},
	}
	for _, c := range cases {
		ask := permissions
		if c.more != nil {
			ask = append([]string{"system:read"}, c.more...)
		}
		got := scope.RightsOf(c.grants, idx, ask)
		got.MoveComponents = scope.Set{} // asked for by name, below
		if fmt.Sprint(got) != fmt.Sprint(c.want) {
			t.Errorf("%s:\n got %+v\nwant %+v", c.name, got, c.want)
		}
	}
}

// Where the person may move components is carried whole, everything included: a
// move of a system or a location asks it about what it brings along (ADR-4464).
func TestRightsOfHoldsWhereComponentsMayBeMoved(t *testing.T) {
	idx := rbac.NewRoleIndex([]rbac.Role{{ID: "mover", Permissions: []string{"component:move"}}, {ID: "reader", Permissions: []string{"*:read"}}})
	if got := scope.RightsOf([]scope.Grant{{Role: "mover", ScopeKind: "all"}}, idx, nil).MoveComponents; !got.All {
		t.Errorf("held everywhere = %+v, want everything", got)
	}
	got := scope.RightsOf([]scope.Grant{{Role: "reader", ScopeKind: "all"}, {Role: "mover", ScopeKind: "system", ScopeID: "S"}}, idx, nil).MoveComponents
	if got.All || fmt.Sprint(got.SystemIDs) != "[S]" {
		t.Errorf("held on one system = %+v, want the components in it alone", got)
	}
}
