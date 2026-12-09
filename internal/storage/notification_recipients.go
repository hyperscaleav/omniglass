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
	out, err := recipientsMany(ctx, q, owner.kind, []string{owner.id}, targetIDs)
	if err != nil {
		return nil, err
	}
	return out[owner.id], nil
}

// expandTargets expands the person targets among targetIDs to the human,
// active members they name today, in target then username order, with the
// members' distinct user ids.
func expandTargets(ctx context.Context, q querier, targetIDs []string) ([]targetMember, []string, error) {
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
		return nil, nil, fmt.Errorf("storage: expand notification recipients: %w", err)
	}
	defer rows.Close()
	var members []targetMember
	seen := map[string]bool{}
	var ids []string
	for rows.Next() {
		var m targetMember
		if err := rows.Scan(&m.target, &m.r.id, &m.r.name, &m.r.channels); err != nil {
			return nil, nil, fmt.Errorf("storage: scan notification recipient: %w", err)
		}
		members = append(members, m)
		if !seen[m.r.id] {
			seen[m.r.id] = true
			ids = append(ids, m.r.id)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, nil, fmt.Errorf("storage: expand notification recipients: %w", err)
	}
	return members, ids, nil
}

// readersOf reports which of the users can read the component: each
// one's component read scope, resolved from their effective grants exactly
// as a request of theirs would resolve it (scope.Resolve over the role
// index), judged against the component's ancestry walked once.
func readersOf(ctx context.Context, q querier, owner alarmOwner, userIDs []string) (map[string]bool, error) {
	a, err := accessMany(ctx, q, owner.kind, []string{owner.id}, userIDs)
	if err != nil {
		return nil, err
	}
	return a.readers(owner.id, userIDs), nil
}

// subscribersOf reports which personal rule owners may be told about the
// component (#1353): they read it, and they still hold notification:subscribe,
// so withholding the permission from a person stops their existing rules too.
func subscribersOf(ctx context.Context, q querier, owner alarmOwner, ownerIDs []string) (map[string]bool, error) {
	out, err := subscribersMany(ctx, q, owner.kind, []string{owner.id}, ownerIDs)
	if err != nil {
		return nil, err
	}
	return out[owner.id], nil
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

// alarmOwner is what an alarm is on, as the notification lane reads it
// (#3204): a component, or a system for a standard rule's alarm. A person is
// told about it only when their read scope on that tier admits it.
type alarmOwner struct{ kind, id string }
