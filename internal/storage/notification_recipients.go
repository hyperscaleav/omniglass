package storage

import (
	"context"
	"fmt"

	"github.com/hyperscaleav/omniglass/internal/rbac"
	"github.com/hyperscaleav/omniglass/internal/scope"
)

// The queue-time recipient filter (#1341, ADR-1341): a group, person or role
// target is expanded to the people it names at the transition (a role's
// holders read off the grant table, a grant made to a group reaching its
// members, #1987), and each
// person is kept only when their own component read scope admits the alarm's
// component, so nothing about an alarm reaches a person who could not read it.
// It runs inside the alarm transition's transaction, under #618's savepoint,
// so it is set-based: one statement for the members, one for all their
// grants, one for the role index and one ancestor walk of the component, then
// a pure resolve per person. Its cost does not grow with a group's size.

// recipient is one person a target reaches, on the channels it names.
type recipient struct {
	id, name string
	channels []string
}

// recipientsFor expands the person targets among targetIDs to the human,
// active members they name today, keeping only those whose component read
// scope admits componentID. The map is keyed by target uuid, each list in
// username order.
func recipientsFor(ctx context.Context, q querier, owner alarmOwner, targetIDs []string) (map[string][]recipient, error) {
	rows, err := q.Query(ctx, `
		select t.id::text, pr.id::text, h.username, t.channels
		  from notification_target t
		  join user_group_member m on m.group_id = t.user_group_id
		  join users pr on pr.id = m.user_id
		  join person h on h.user_id = pr.id
		 where t.id = any($1::uuid[]) and t.kind = 'user_group' and pr.active and pr.archived_at is null
		union all
		select t.id::text, pr.id::text, h.username, t.channels
		  from notification_target t
		  join users pr on pr.id = t.user_id
		  join person h on h.user_id = pr.id
		 where t.id = any($1::uuid[]) and t.kind = 'user' and pr.active and pr.archived_at is null
		union all
		select t.id::text, pr.id::text, h.username, t.channels
		  from notification_target t
		  join lateral (
		        select g.user_id from user_grant g where g.role_id = t.role_id and g.user_id is not null
		        union
		        select m.user_id from user_grant g join user_group_member m on m.group_id = g.group_id
		         where g.role_id = t.role_id) holder on true
		  join users pr on pr.id = holder.user_id
		  join person h on h.user_id = pr.id
		 where t.id = any($1::uuid[]) and t.kind = 'role' and pr.active and pr.archived_at is null
		order by 1, 3`, targetIDs)
	if err != nil {
		return nil, fmt.Errorf("storage: expand notification recipients: %w", err)
	}
	defer rows.Close()
	type member struct {
		target string
		r      recipient
	}
	var members []member
	seen := map[string]bool{}
	var ids []string
	for rows.Next() {
		var m member
		if err := rows.Scan(&m.target, &m.r.id, &m.r.name, &m.r.channels); err != nil {
			return nil, fmt.Errorf("storage: scan notification recipient: %w", err)
		}
		members = append(members, m)
		if !seen[m.r.id] {
			seen[m.r.id] = true
			ids = append(ids, m.r.id)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: expand notification recipients: %w", err)
	}
	out := map[string][]recipient{}
	if len(members) == 0 {
		return out, nil
	}
	admitted, err := readersOf(ctx, q, owner, ids)
	if err != nil {
		return nil, err
	}
	for _, m := range members {
		if admitted[m.r.id] {
			out[m.target] = append(out[m.target], m.r)
		}
	}
	return out, nil
}

// readersOf reports which of the users can read the component: each
// one's component read scope, resolved from their effective grants exactly
// as a request of theirs would resolve it (scope.Resolve over the role
// index), judged against the component's ancestry walked once.
func readersOf(ctx context.Context, q querier, owner alarmOwner, userIDs []string) (map[string]bool, error) {
	grants, idx, chain, placed, err := accessOf(ctx, q, owner, userIDs)
	if err != nil {
		return nil, err
	}
	return admitReaders(owner.kind, userIDs, grants, idx, chain, placed), nil
}

// subscribersOf reports which personal rule owners may be told about the
// component (#1353): they read it, and they still hold notification:subscribe,
// so withholding the permission from a person stops their existing rules too.
func subscribersOf(ctx context.Context, q querier, owner alarmOwner, ownerIDs []string) (map[string]bool, error) {
	grants, idx, chain, placed, err := accessOf(ctx, q, owner, ownerIDs)
	if err != nil {
		return nil, err
	}
	out := admitReaders(owner.kind, ownerIDs, grants, idx, chain, placed)
	for id := range out {
		roles := make([]string, 0, len(grants[id]))
		for _, g := range grants[id] {
			roles = append(roles, g.Role)
		}
		if !idx.Flatten(roles).Allows("notification", "subscribe") {
			delete(out, id)
		}
	}
	return out, nil
}

// accessOf loads what judging users against one component takes, in
// four statements whatever their number: their effective grants, the role
// index, the component's ancestry and its placement.
func accessOf(ctx context.Context, q querier, owner alarmOwner, userIDs []string) (map[string][]scope.Grant, rbac.RoleIndex, []string, []string, error) {
	grants := make(map[string][]scope.Grant, len(userIDs))
	if err := eachUserGrant(ctx, q, userIDs, func(owner string, g Grant) {
		sg := scope.Grant{Role: g.Role, ScopeKind: g.ScopeKind, ScopeOp: g.ScopeOp}
		if g.ScopeID != nil {
			sg.ScopeID = *g.ScopeID
		}
		grants[owner] = append(grants[owner], sg)
	}); err != nil {
		return nil, nil, nil, nil, err
	}
	idx, err := roleIndexOf(ctx, q)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	chainOf, placeOf := componentChain, componentPlaceChain
	if owner.kind == "system" {
		chainOf, placeOf = systemChain, systemPlaceChain
	}
	chain, err := chainOf(ctx, q, owner.id)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	placed, err := placeOf(ctx, q, owner.id)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	return grants, idx, chain, placed, nil
}

// admitReaders is the pure half of readersOf: a user is admitted when
// its component read scope admits the component whose ancestry is chain, or
// whose placement (locations with their ancestors) is placed (#2554).
func admitReaders(kind string, userIDs []string, grants map[string][]scope.Grant, idx rbac.RoleIndex, chain, placed []string) map[string]bool {
	out := make(map[string]bool, len(userIDs))
	for _, id := range userIDs {
		set := scope.Resolve(grants[id], idx, kind, "read")
		if set.AdmitsChain(chain) || set.AdmitsPlacement(placed) {
			out[id] = true
		}
	}
	return out
}

// roleIndexOf reads the role index in one statement, the same shape the API
// caches from ListRoles.
func roleIndexOf(ctx context.Context, q querier) (rbac.RoleIndex, error) {
	rows, err := q.Query(ctx, `select name, permissions, inherits from role_in_effect() role`)
	if err != nil {
		return rbac.RoleIndex{}, fmt.Errorf("storage: read role index: %w", err)
	}
	defer rows.Close()
	var roles []rbac.Role
	for rows.Next() {
		var r rbac.Role
		if err := rows.Scan(&r.ID, &r.Permissions, &r.Inherits); err != nil {
			return rbac.RoleIndex{}, fmt.Errorf("storage: scan role: %w", err)
		}
		roles = append(roles, r)
	}
	if err := rows.Err(); err != nil {
		return rbac.RoleIndex{}, fmt.Errorf("storage: read role index: %w", err)
	}
	return rbac.NewRoleIndex(roles), nil
}

// componentChain is a component's ancestry, itself first, walked once
// (cycle-guarded, as inScopeTree's walk is). A component that does not exist
// has an empty chain, which no rooted scope admits.
func componentChain(ctx context.Context, q querier, componentID string) ([]string, error) {
	rows, err := q.Query(ctx, `
		with recursive anc(id, parent_id, depth) as (
			select id, parent_id, 0 from component where id = $1::uuid
			union all
			select c.id, c.parent_id, anc.depth + 1 from component c join anc on c.id = anc.parent_id
		) cycle id set is_cycle using path
		select id::text from anc where not is_cycle order by depth`, componentID)
	if err != nil {
		return nil, fmt.Errorf("storage: component ancestry: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("storage: scan component ancestry: %w", err)
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// componentPlaceChain is the locations a component is effectively placed in,
// each with its ancestors, in one statement (#2554). It mirrors placedCTEs: a
// component in the ancestry (itself first up) is placed at its own location,
// or, with none, at its primary system's location or that of a system above
// that one; a placed ancestor places its descendants. A component placed
// nowhere has an empty chain, which no location root admits.
func componentPlaceChain(ctx context.Context, q querier, componentID string) ([]string, error) {
	rows, err := q.Query(ctx, `
		with recursive anc(id, parent_id) as (
			select id, parent_id from component where id = $1::uuid
			union all
			select c.id, c.parent_id from component c join anc on c.id = anc.parent_id
		) cycle id set is_cycle using path,
		psys(id, parent_id) as (
			select s.id, s.parent_id from system s
			  join system_member m on m.system_id = s.id and m.is_primary
			  join component c on c.id = m.component_id
			 where c.location_id is null and c.id in (select id from anc)
			union all
			select s.id, s.parent_id from system s join psys on s.id = psys.parent_id
		) cycle id set is_cycle2 using path2,
		placed(id) as (
			select c.location_id from component c where c.id in (select id from anc) and c.location_id is not null
			union
			select s.location_id from system s where s.id in (select id from psys) and s.location_id is not null
		),
		up(id, parent_id) as (
			select l.id, l.parent_id from location l where l.id in (select id from placed)
			union all
			select l.id, l.parent_id from location l join up on l.id = up.parent_id
		) cycle id set is_cycle3 using path3
		select distinct id::text from up where not is_cycle3`, componentID)
	if err != nil {
		return nil, fmt.Errorf("storage: component placement: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("storage: scan component placement: %w", err)
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// alarmOwner is what an alarm is on, as the notification lane reads it
// (#3204): a component, or a system for a standard rule's alarm. A person is
// told about it only when their read scope on that tier admits it.
type alarmOwner struct{ kind, id string }

// systemChain is a system's ancestry, itself first, walked once
// (cycle-guarded), as componentChain is a component's.
func systemChain(ctx context.Context, q querier, systemID string) ([]string, error) {
	rows, err := q.Query(ctx, `
		with recursive anc(id, parent_id, depth) as (
			select id, parent_id, 0 from system where id = $1::uuid
			union all
			select s.id, s.parent_id, anc.depth + 1 from system s join anc on s.id = anc.parent_id
		) cycle id set is_cycle using path
		select id::text from anc where not is_cycle order by depth`, systemID)
	if err != nil {
		return nil, fmt.Errorf("storage: system ancestry: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("storage: scan system ancestry: %w", err)
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// systemPlaceChain is the location a system is placed in (its own, else the
// nearest system above it with one) and that location's ancestors, in one
// statement: the placement a location-rooted read scope admits it by.
func systemPlaceChain(ctx context.Context, q querier, systemID string) ([]string, error) {
	rows, err := q.Query(ctx, `
		with recursive anc(id, parent_id, location_id, depth) as (
			select id, parent_id, location_id, 0 from system where id = $1::uuid
			union all
			select s.id, s.parent_id, s.location_id, anc.depth + 1 from system s join anc on s.id = anc.parent_id
		) cycle id set is_cycle using path,
		placed as (select location_id from anc where not is_cycle and location_id is not null order by depth limit 1),
		locs(id, parent_id) as (
			select l.id, l.parent_id from location l where l.id = (select location_id from placed)
			union all
			select l.id, l.parent_id from location l join locs on l.id = locs.parent_id
		) cycle id set loc_cycle using loc_path
		select id::text from locs where not loc_cycle`, systemID)
	if err != nil {
		return nil, fmt.Errorf("storage: system placement: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("storage: scan system placement: %w", err)
		}
		out = append(out, id)
	}
	return out, rows.Err()
}
