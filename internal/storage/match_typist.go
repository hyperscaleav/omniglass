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
// value a component's own outpost read from it, or one an outpost read from a
// service over a link a match made and trusts, links a record on its own, as long as nobody
// known set up the component's endpoints. A reading through an endpoint a
// person set up is their word, since they chose the host it reads. A value a person
// typed links it on its own only when that person could have made the same
// link by hand: they may update the thing it links to, and hold the manages
// type's upstream permission on the service, as CreateRelationship asks. A
// value somebody pushed is as good as one typed by nobody known, since a push
// does not say who sent it. Any other match waits in Approvals (MatchTyped)
// for someone who may. So whoever may edit one display, or push for it, cannot
// point a platform at another device by giving their display that device's ID:
// the link would hand them the device's values and a way to command it.
//
// The check runs at most twice a round, over the links there are and the links
// the round would make: each is one read of the typists who are still active,
// one of their grants, one of the role index and one walk up from each service
// and target, then a pure resolve for each, as the notification lane's
// recipient filter does.

// restandLinks holds each link a match made to what it stands on now, as if
// the match made it again: it is trusted when what it leads to is found on
// proof, or on values typed by people who could make it by hand. One that was
// trusted and is found on anything less ends, and its record waits in
// Approvals. One that was not trusted (made before typists were kept) stays,
// still not trusted, so it goes on doing what it did.
//
// A link the match no longer finds at all stays in place, as one a person made
// does, but nothing holds it up, so it is not trusted. It keeps its trust when
// the record is found on something else only by someone's word: nobody takes a
// link from others by typing what they could not end by hand.
//
// When a link's trust changes, the records it helps prove are looked at again.
func restandLinks(ctx context.Context, tx pgx.Tx, recs []*matchRecord) error {
	var ids, lines, proofs, end []string
	var trust, again []bool
	set := func(r *matchRecord, to, found bool) {
		line, proof := "", ""
		if found {
			line, proof = r.line.Source, r.found[0].proof
		}
		ids, lines, proofs = append(ids, r.link), append(lines, line), append(proofs, proof)
		trust, again = append(trust, to), append(again, found)
	}
	var claims []linkClaim
	var claimed []*matchRecord
	for _, r := range recs {
		if r.link == "" || r.by != relationship.ByMatch {
			continue
		}
		i := slices.IndexFunc(r.found, func(c matchCandidate) bool { return c.id == r.target })
		switch {
		case i >= 0 && r.found[i].proven():
			set(r, true, r.outcome == MatchMatched)
		case i >= 0:
			claims = append(claims, linkClaim{service: r.service, kind: r.line.Kind, target: r.target, words: r.found[i].words})
			claimed = append(claimed, r)
		case len(r.found) > matchCountedMost:
			// More were found than are kept, so it may be one of them.
		case len(r.found) == 0 || slices.ContainsFunc(r.found, matchCandidate.proven):
			set(r, false, false)
		}
	}
	may, err := typistsMayLink(ctx, tx, claims)
	if err != nil {
		return err
	}
	for i, r := range claimed {
		if !may[i] && r.trusted && r.outcome == MatchMatched {
			end = append(end, r.link)
			r.link, r.by, r.target, r.outcome = "", "", "", MatchTyped
			continue
		}
		set(r, may[i], r.outcome == MatchMatched)
	}
	if len(ids) > 0 {
		// A link whose proof ended stands on the proof found now.
		if _, err := tx.Exec(ctx, `
			with cur as materialized (
				select u.*, m.trusted as was, u.again and m.proof_relationship_id is not null
					and not exists (select 1 from manages_relationship p where p.id = m.proof_relationship_id and p.ended_at is null) as gone
				from unnest($1::uuid[], $2::text[], $3::text[], $4::bool[], $5::bool[]) as u(id, line, proof, trust, again)
				join manages_match m on m.relationship_id = u.id
			), changed as (
				update manages_match m set trusted = cur.trust, line = case when cur.gone then cur.line else m.line end,
					proof_relationship_id = case when cur.gone then nullif(cur.proof, '')::uuid else m.proof_relationship_id end
				from cur where m.relationship_id = cur.id and (cur.gone or cur.was <> cur.trust)
				returning cur.id, cur.was <> cur.trust as turned
			)
			insert into match_due (field_key_id, said_value)
			select distinct f.field_key_id, f.said_value from changed join manages_relationship r on r.id = changed.id
			join service_record_field f on f.service_id = r.upstream_component_id and f.key_id = r.key_id and f.value = r.value and f.compared
			where changed.turned`,
			ids, lines, proofs, trust, again); err != nil {
			return fmt.Errorf("storage: hold a match's links to what they stand on now: %w", err)
		}
	}
	if len(end) > 0 {
		// Not remembered as ended by a person (keepEnded): the match makes it
		// again once it is proven.
		if _, err := tx.Exec(ctx, `update manages_relationship r set ended_at = greatest(now(), r.created_at)
			from (select id from manages_relationship where id = any($1::uuid[]) and ended_at is null order by id for update) held where r.id = held.id`, end); err != nil {
			return fmt.Errorf("storage: end a match's links that stand on a typed value alone: %w", err)
		}
	}
	return nil
}

// leaveTyped takes out of the links about to be made each one that stands on a
// value nobody who could make the link by hand is known to have typed. Its
// record says so (MatchTyped). It returns the rest, in the same order.
func leaveTyped(ctx context.Context, tx pgx.Tx, byRecord map[[3]string]*matchRecord, services, keyIDs, values, kinds, targets []string) ([]string, []string, []string, []string, []string, error) {
	var claims []linkClaim
	var at []int
	for i := range services {
		c := byRecord[[3]string{services[i], keyIDs[i], values[i]}].found[0]
		if c.proven() {
			continue
		}
		claims = append(claims, linkClaim{service: services[i], kind: kinds[i], target: targets[i], words: c.words})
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

// linkClaim is a manages link a match stands on values nothing proves: the
// service, the kind and id of what it links to, and for each such value who
// typed it.
type linkClaim struct {
	service, kind, target string
	words                 [][]string
}

// typistsMayLink reports, for each claim, whether each of its values was typed
// by someone who could make its link by hand today: an active person who may
// read and update the target, and read the service and act on it as the
// manages type's upstream permission says. A value with no known typist (one
// that was pushed, or typed before typists were kept, or by the lab seed)
// vouches for nothing. Whoever set up an endpoint a value was read through is
// one of its typists here (vouchers). The match looks again whenever what a
// typist may do changes (match_due_typists).
func typistsMayLink(ctx context.Context, q querier, claims []linkClaim) ([]bool, error) {
	out := make([]bool, len(claims))
	var users []string
	for _, c := range claims {
		for _, typists := range c.words {
			users = append(users, typists...)
		}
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
		can := func(u string) bool {
			return mayOn(grants[u], idx, relationship.KindComponent, c.service, upAction, chain, placed) &&
				mayOn(grants[u], idx, c.kind, c.target, relationship.PermissionUpdate, chain, placed)
		}
		out[i] = !slices.ContainsFunc(c.words, func(typists []string) bool { return !slices.ContainsFunc(typists, can) })
	}
	return out, nil
}

// mayOn is whether grants may read a component or system and act on it as
// action says, by its chain and placement, as inScopeTree does.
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
