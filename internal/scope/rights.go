package scope

import (
	"slices"
	"strings"

	"github.com/hyperscaleav/omniglass/internal/rbac"
)

// Rights is everything a person's grants give them over the rows of the three
// trees, for a write that changes where a row sits (#4446): each list holds
// the scopes a row of that tier can be in or out of, one per different scope,
// however many permissions share it. A permission held over everything is in
// no list, since no move changes it, so a person who holds all theirs that way
// has none.
type Rights struct {
	Locations, Systems, Components []Set
}

// RightsOf resolves every permission, each written resource:action or
// resource:action:tier, on every tier that can hold its resource, by Resolve's
// own rules. Give it the permissions routes are gated by and a new one is
// counted from the day its route is.
func RightsOf(grants []Grant, idx rbac.RoleIndex, permissions []string) Rights {
	roles := map[string]rbac.Set{}
	permissionsOf := func(role string) rbac.Set {
		set, ok := roles[role]
		if !ok {
			set = idx.Flatten([]string{role})
			roles[role] = set
		}
		return set
	}
	rootsOf := map[string]map[string]bool{"location": {}, "system": {}, "component": {}}
	for _, g := range grants {
		if roots, ok := rootsOf[g.ScopeKind]; ok {
			roots[g.ScopeID] = true
		}
	}
	var out Rights
	seen := map[string]bool{}
	for _, permission := range permissions {
		tokens := strings.Split(permission, ":")
		if len(tokens) < 2 || FleetWide(tokens[0]) {
			continue
		}
		set := resolve(grants, permissionsOf, tokens[0], tokens[1], tokens[2:]...)
		if set.All {
			continue
		}
		for _, tier := range []struct {
			name string
			sets *[]Set
		}{{"location", &out.Locations}, {"system", &out.Systems}, {"component", &out.Components}} {
			if !Covers(tokens[0], tier.name) {
				continue
			}
			on := set.onTier(rootsOf[tier.name])
			if on.Empty() {
				continue
			}
			key := tier.name + " " + on.key()
			if !seen[key] {
				seen[key] = true
				*tier.sets = append(*tier.sets, on)
			}
		}
	}
	return out
}

// onTier is the part of s that can admit a row of one tier: the roots that are
// rows of it, and the cross-tier location roots. A secret's or a variable's
// scope holds the roots of all three tiers at once.
func (s Set) onTier(roots map[string]bool) Set {
	keep := func(ids []string) []string {
		return slices.DeleteFunc(slices.Clone(ids), func(id string) bool { return !roots[id] })
	}
	return Set{IDs: keep(s.IDs), ExcludeRootIDs: keep(s.ExcludeRootIDs), SelfIDs: keep(s.SelfIDs), LocationIDs: s.LocationIDs}
}

// key is the same for two sets that admit the same rows by the same roots.
func (s Set) key() string {
	var b strings.Builder
	for _, ids := range [][]string{s.IDs, s.ExcludeRootIDs, s.SelfIDs, s.LocationIDs} {
		ids = slices.Clone(ids)
		slices.Sort(ids)
		b.WriteString(strings.Join(ids, ",") + ";")
	}
	return b.String()
}
