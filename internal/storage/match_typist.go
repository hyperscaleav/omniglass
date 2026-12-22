package storage

import (
	"context"
	"fmt"
	"slices"

	"github.com/hyperscaleav/omniglass/internal/rbac"
	"github.com/hyperscaleav/omniglass/internal/relationship"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/jackc/pgx/v5"
)

// A match never does what you could not do by hand (#3889, ADR-3889.2). A
// value a component reports of itself, or one a trusted link carried, links a
// record on its own. A value a person typed links it on its own only when that
// person could have made the same link by hand: they may update the thing it
// links to, and hold the manages type's upstream permission on the service, as
// CreateRelationship asks. Any other match waits in Approvals (MatchTyped) for
// someone who may. So whoever may edit one display cannot point a platform at
// another device by typing that device's ID on their display: the link would
// hand them the device's values and a way to command it.
//
// The check runs once a round, over every link the round would make on typed
// values: one read of the typists who are still active, one of their grants,
// one of the role index and one walk up from each service and target, then a
// pure resolve for each, as the notification lane's recipient filter does.

// leaveTyped takes out of the links about to be made each one whose candidate
// was found only by values people typed, none of whom could have made the
// link by hand. Its record says so (MatchTyped). It returns the rest, in the
// same order.
func leaveTyped(ctx context.Context, tx pgx.Tx, byRecord map[[3]string]*matchRecord, services, keyIDs, values, kinds, targets []string) ([]string, []string, []string, []string, []string, error) {
	var claims []linkClaim
	var at []int
	for i := range services {
		c := byRecord[[3]string{services[i], keyIDs[i], values[i]}].found[0]
		if c.sure {
			continue
		}
		claims = append(claims, linkClaim{service: services[i], kind: kinds[i], target: targets[i], typists: c.typists})
		at = append(at, i)
	}
	if len(claims) == 0 {
		return services, keyIDs, values, kinds, targets, nil
	}
	may, err := typistsMayLink(ctx, tx, claims)
	if err != nil {
		return nil, nil, nil, nil, nil, err
	}
	leave := map[int]bool{}
	for j, i := range at {
		if !may[j] {
			leave[i] = true
			byRecord[[3]string{services[i], keyIDs[i], values[i]}].outcome = MatchTyped
		}
	}
	var s, k, v, kn, t []string
	for i := range services {
		if leave[i] {
			continue
		}
		s, k, v, kn, t = append(s, services[i]), append(k, keyIDs[i]), append(v, values[i]), append(kn, kinds[i]), append(t, targets[i])
	}
	return s, k, v, kn, t, nil
}

// linkClaim is a manages link a match would make on values people typed: the
// service, the kind and id of what it links to, and who typed the values.
type linkClaim struct {
	service, kind, target string
	typists               []string
}

// typistsMayLink reports, for each claim, whether one of its typists could
// make its link by hand today: an active person who may read and update the
// target, and read the service and act on it as the manages type's upstream
// permission says. A typist who is not known (a value typed before typists
// were recorded, or by the lab seed) vouches for nothing.
func typistsMayLink(ctx context.Context, q querier, claims []linkClaim) ([]bool, error) {
	out := make([]bool, len(claims))
	var users []string
	for _, c := range claims {
		users = append(users, c.typists...)
	}
	slices.Sort(users)
	users = slices.Compact(users)
	if len(users) == 0 {
		return out, nil
	}
	rows, err := q.Query(ctx, `select id::text from users where id = any($1::uuid[]) and active and archived_at is null`, users)
	if err != nil {
		return nil, fmt.Errorf("storage: read who typed the values a match found: %w", err)
	}
	active, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("storage: read who typed the values a match found: %w", err)
	}
	if len(active) == 0 {
		return out, nil
	}
	grants := map[string][]scope.Grant{}
	if err := eachUserGrant(ctx, q, active, func(owner string, g Grant) {
		sg := scope.Grant{Role: g.Role, ScopeKind: g.ScopeKind, ScopeOp: g.ScopeOp}
		if g.ScopeID != nil {
			sg.ScopeID = *g.ScopeID
		}
		grants[owner] = append(grants[owner], sg)
	}); err != nil {
		return nil, err
	}
	idx, err := roleIndexOf(ctx, q)
	if err != nil {
		return nil, err
	}
	var comps, syss []string
	for _, c := range claims {
		comps = append(comps, c.service)
		if c.kind == relationship.KindSystem {
			syss = append(syss, c.target)
		} else {
			comps = append(comps, c.target)
		}
	}
	slices.Sort(comps)
	comps = slices.Compact(comps)
	slices.Sort(syss)
	syss = slices.Compact(syss)
	chain, placed := map[string]map[string][]string{}, map[string]map[string][]string{}
	for _, tier := range []struct {
		kind          string
		ids           []string
		chainOf, upOf func(context.Context, querier, []string) (map[string][]string, error)
	}{{relationship.KindComponent, comps, componentChains, componentPlaceChains}, {relationship.KindSystem, syss, systemChains, systemPlaceChains}} {
		if len(tier.ids) == 0 {
			continue
		}
		if chain[tier.kind], err = tier.chainOf(ctx, q, tier.ids); err != nil {
			return nil, err
		}
		if placed[tier.kind], err = tier.upOf(ctx, q, tier.ids); err != nil {
			return nil, err
		}
	}
	t, _ := relationship.ByName(relationship.TypeManages)
	upAction := relationship.PermissionUpdate
	if t.UpstreamPermission == relationship.PermissionRead {
		upAction = relationship.PermissionRead
	}
	for i, c := range claims {
		for _, u := range c.typists {
			if mayOn(grants[u], idx, relationship.KindComponent, c.service, upAction, chain, placed) &&
				mayOn(grants[u], idx, c.kind, c.target, relationship.PermissionUpdate, chain, placed) {
				out[i] = true
				break
			}
		}
	}
	return out, nil
}

// mayOn is whether grants may read a component or system and act on it as
// action says, judged on its chain and placement as inScopeTree judges it.
// Pure.
func mayOn(grants []scope.Grant, idx rbac.RoleIndex, kind, id, action string, chain, placed map[string]map[string][]string) bool {
	for _, a := range []string{"read", action} {
		set := scope.Resolve(grants, idx, kind, a)
		if !set.AdmitsChain(chain[kind][id]) && !set.AdmitsPlacement(placed[kind][id]) {
			return false
		}
	}
	return true
}
