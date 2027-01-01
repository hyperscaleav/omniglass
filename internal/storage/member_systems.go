package storage

import (
	"context"
	"errors"
	"fmt"

	"github.com/hyperscaleav/omniglass/internal/relationship"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/jackc/pgx/v5"
)

// A system can be in another with no slot (#4569). Such a member is listed
// with the outer system and counts for nothing in its health: a slot is how a
// member comes to matter.

var (
	// ErrSystemMemberNotFound is a removal of a system that is not in the other.
	ErrSystemMemberNotFound = errors.New("storage: that system is not in this one")
	// ErrSystemMemberOccupied is a removal of a system that fills a slot.
	ErrSystemMemberOccupied = errors.New("storage: that system still fills a slot here")
)

// SystemUpdateNeeded is a membership refused for want of system:update on one
// of its two ends, which the caller may read and so may be told.
type SystemUpdateNeeded struct{ System string }

func (e *SystemUpdateNeeded) Error() string {
	return "you need system:update on " + e.System
}

// MemberSystem is one system that is in another. Slot is empty when it fills
// none. One outside the caller's system:read is its name and label alone.
type MemberSystem struct {
	ID    string
	Name  string
	Label string
	Slot  string
}

// ListMemberSystems is the systems in a system, ordered by name.
func (p *PG) ListMemberSystems(ctx context.Context, systemName string, read scope.Set) ([]MemberSystem, error) {
	sys, err := scopedGet(ctx, p, systemConfig, systemName, read)
	if err != nil {
		return nil, err
	}
	f := newReadFilter(systemTable, read, 2)
	rows, err := p.pool.Query(ctx, f.With+`
		select case when `+f.Pred("cs.id")+` then cs.id::text else '' end, cs.name, coalesce(cs.label, ''), coalesce(r.name, '')
		from membership_relationship m
		join system cs on cs.id = m.upstream_system_id
		left join slot_fill f on f.membership_relationship_id = m.id
		left join system_slot r on r.id = f.slot_id
		where m.downstream_system_id = $1::uuid and m.ended_at is null
		order by cs.name, cs.id`, append([]any{sys.ID}, f.Args...)...)
	if err != nil {
		return nil, fmt.Errorf("storage: list the systems in %s: %w", systemName, err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[MemberSystem])
	if err != nil {
		return nil, fmt.Errorf("storage: list the systems in %s: %w", systemName, err)
	}
	return out, nil
}

// memberSystemEnds resolves both ends of a membership between systems. Each
// must be in the caller's system:read and system:update, the check filling a
// slot with a system makes (assignChildOnce).
func memberSystemEnds(ctx context.Context, q querier, systemName, memberName string, read, action scope.Set, add bool) (*System, *System, error) {
	sys, err := resolveScoped(ctx, q, systemConfig, systemName, read, action)
	if errors.Is(err, ErrSystemForbidden) {
		return nil, nil, &SystemUpdateNeeded{System: systemName}
	} else if err != nil {
		return nil, nil, err
	}
	// An add means any system by that name, so two of them are ambiguous even
	// when one is in already. A removal means the one that is in.
	var member *System
	if add {
		member, err = resolveScoped(ctx, q, systemConfig, memberName, read, action)
	} else {
		member, err = resolveChild(ctx, q, sys.ID, memberName, read, action)
	}
	if errors.Is(err, ErrSystemForbidden) {
		return nil, nil, &SystemUpdateNeeded{System: memberName}
	} else if err != nil {
		return nil, nil, err
	}
	// The platform system takes no system as a member and joins none (#1625).
	for _, id := range []string{sys.ID, member.ID} {
		if ok, err := isPlatformSystem(ctx, q, id); err != nil {
			return nil, nil, err
		} else if ok {
			return nil, nil, ErrPlatformMemberReserved
		}
	}
	return sys, member, nil
}

// memberSystemImage is the audit image of one system's place in another.
func memberSystemImage(ctx context.Context, q querier, sys, member *System) (map[string]any, error) {
	img := map[string]any{
		"type": "membership", "system": sys.Name, "system_id": sys.ID,
		"member_system": member.Name, "member_system_id": member.ID, "member": false,
	}
	var id string
	err := q.QueryRow(ctx, `select id::text from membership_relationship
		where downstream_system_id = $1::uuid and upstream_system_id = $2::uuid`, sys.ID, member.ID).Scan(&id)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return img, nil
	case err != nil:
		return nil, fmt.Errorf("storage: read whether %s is in %s: %w", member.Name, sys.Name, err)
	}
	img["member"], img["id"] = true, id
	return img, nil
}

// AddMemberSystem puts a system in another with no slot. Idempotent: one that
// is in it already, in a slot or not, stays as it is. Refused when the outer
// system is already inside the member, or is the member (SystemLoopError).
func (p *PG) AddMemberSystem(ctx context.Context, actorID, systemName, memberName string, read, action scope.Set) error {
	_, err := retryDeadlock(ctx, func() (struct{}, error) {
		return struct{}{}, p.writeMemberSystem(ctx, actorID, systemName, memberName, read, action, true)
	})
	return err
}

// RemoveMemberSystem takes a system out of another. Refused while it fills a
// slot there, since the fill hangs on the membership.
func (p *PG) RemoveMemberSystem(ctx context.Context, actorID, systemName, memberName string, read, action scope.Set) error {
	_, err := retryDeadlock(ctx, func() (struct{}, error) {
		return struct{}{}, p.writeMemberSystem(ctx, actorID, systemName, memberName, read, action, false)
	})
	return err
}

// joinSystemTx puts a system just made inside outer, with no slot, audited and
// with outer's rules marked, the write AddMemberSystem makes for one that
// exists. The caller holds outer's staffing lock and recomputes its health.
func (p *PG) joinSystemTx(ctx context.Context, tx pgx.Tx, actorID string, outer, member *System) error {
	before, err := memberSystemImage(ctx, tx, outer, member)
	if err != nil {
		return err
	}
	if _, err := addChildMemberTx(ctx, tx, outer.ID, member.ID); err != nil {
		return err
	}
	after, err := memberSystemImage(ctx, tx, outer, member)
	if err != nil {
		return err
	}
	if err := writeMemberAudit(ctx, tx, actorID, "create", before, after); err != nil {
		return err
	}
	return p.rerunRules(ctx, tx, dataChange{kind: changedMembers, systems: []string{outer.ID}})
}

// firstOuterName is the name of the system this one joined first of those it is
// in, "" when it is in none: the one whose name goes in front of a name the
// platform makes for it (ADR-4588).
func firstOuterName(ctx context.Context, q querier, systemID string) (string, error) {
	var name string
	err := q.QueryRow(ctx, `select o.name from membership_relationship m join system o on o.id = m.downstream_system_id
		where m.upstream_system_id = $1::uuid order by m.created_at, m.id limit 1`, systemID).Scan(&name)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", fmt.Errorf("storage: read the system %s is in: %w", systemID, err)
	}
	return name, nil
}

// writeMemberSystem is one attempt at either write, in assignChildOnce's lock
// order: the outer system's staffing lock, the loop lock, the member's row.
func (p *PG) writeMemberSystem(ctx context.Context, actorID, systemName, memberName string, read, action scope.Set, add bool) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin member system write: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	sys, member, err := memberSystemEnds(ctx, tx, systemName, memberName, read, action, add)
	if err != nil {
		return err
	}
	if err := lockSystemForStaffing(ctx, tx, sys.ID); err != nil {
		return err
	}
	if err := relationshipLoopLock(ctx, tx, relationship.TypeMembership); err != nil {
		return err
	}
	before, err := memberSystemImage(ctx, tx, sys, member)
	if err != nil {
		return err
	}
	in := before["member"].(bool)
	switch {
	case add && in:
		return tx.Commit(ctx)
	case !add && !in:
		return ErrSystemMemberNotFound
	}
	if add {
		loop, err := systemLoop(ctx, tx, member.ID, sys.ID)
		if err != nil {
			return err
		}
		if loop {
			return &SystemLoopError{Inner: member.Name, Outer: sys.Name}
		}
		if _, err := tx.Exec(ctx, `select 1 from system where id = $1::uuid for share`, member.ID); err != nil {
			return fmt.Errorf("storage: lock member system %s: %w", member.Name, err)
		}
		if _, err := addChildMemberTx(ctx, tx, sys.ID, member.ID); err != nil {
			return err
		}
	} else {
		var filling bool
		if err := tx.QueryRow(ctx, `select exists (select 1 from slot_fill where membership_relationship_id = $1::uuid)`, before["id"]).Scan(&filling); err != nil {
			return fmt.Errorf("storage: check whether %s fills a slot: %w", member.Name, err)
		}
		if filling {
			return ErrSystemMemberOccupied
		}
		if _, err := tx.Exec(ctx, `delete from membership_relationship where id = $1::uuid`, before["id"]); err != nil {
			return fmt.Errorf("storage: end member system: %w", err)
		}
	}
	after, err := memberSystemImage(ctx, tx, sys, member)
	if err != nil {
		return err
	}
	verb := "create"
	if !add {
		verb = "delete"
	}
	if err := writeMemberAudit(ctx, tx, actorID, verb, before, after); err != nil {
		return err
	}
	if err := p.rerunRules(ctx, tx, dataChange{kind: changedMembers, systems: []string{sys.ID}}); err != nil {
		return err
	}
	if err := p.recomputeChain(ctx, tx, nil, []ownerRef{{ID: sys.ID, Name: sys.Name}}, nil); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: commit member system write: %w", err)
	}
	return nil
}
