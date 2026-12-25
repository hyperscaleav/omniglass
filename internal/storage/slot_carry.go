package storage

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// strandedAssignment is one assignment a standard change has to settle: an
// occupant of a slot the system no longer has, because the slot belongs to
// the standard it is leaving.
type strandedAssignment struct {
	ID            string
	SlotID        string
	SlotName      string
	Standard      string
	ComponentID   string
	ComponentName string
	// Child is set when the occupant is a child system (#3657): ComponentID
	// and ComponentName are then the child's.
	Child    bool
	Position int
}

// image is the audit image of the assignment in slot of standard at
// position: the occupant named by its kind.
func (a strandedAssignment) image(systemName, standard string, position int) map[string]any {
	key := "component"
	if a.Child {
		key = "child_system"
	}
	return map[string]any{"system": systemName, "standard": standard, "slot": a.SlotName, key: a.ComponentName, "position": position}
}

// carryTarget is the slot a stranded assignment's slot name means on the new
// standard, with what the guard and the capacity need to judge each occupant.
type carryTarget struct {
	ID             string
	Label          string
	Capacity       *int
	AcceptedTypes  []slotRef
	PinnedProducts []slotRef
	// Holds and AcceptedStandards are what fills the slot and, for a slot
	// that holds systems, the standards a child must be built to (#3657).
	Holds             string
	AcceptedStandards []slotRef
	// Taken holds the positions already occupied in the target slot, the
	// carried ones included as they land.
	Taken map[int]bool
}

// carryStaffing settles a system's staffing after its standard moved (#506,
// ADR-0506), inside the change's transaction, after the system's row is
// updated and before its health recomputes. Every assignment whose slot is
// neither the system's own nor its current standard's is either carried or
// released:
//
//   - carried onto the slot of the same name the new standard declares, when
//     the component is still a typed match for it (the guard runs again) and
//     the slot has room under its capacity, lowest positions first. It keeps
//     its position when that is free and within the capacity, and takes the
//     lowest free one otherwise. The row is moved, not replaced, so its id and
//     its history hold, and the move is audited as an update.
//   - released otherwise (no such slot, a component that no longer fits, an
//     occupant past the capacity), audited as a delete. A released component
//     stays a member, so it can be unbound, restaffed or deleted at once. A
//     released system stops being a member: a system is a member only while
//     it fills a slot (#3636).
//
// A name means one slot in a system (ADR-0503), so the match by name cannot
// restaff onto the wrong slot. standardID is the new standard, nil for a
// one-off system, which releases every inherited assignment.
//
// The caller already holds the system's staffing lock exclusive, which is what
// keeps a staffing write out (lockSystemStandardChange); the stranded rows are
// taken for update and the target slot for key share, so a concurrent
// withdrawal of either waits rather than leaving the carry pointing at a row
// that is gone.
func (p *PG) carryStaffing(ctx context.Context, tx pgx.Tx, actorID, systemID, systemName string, standardID *string) error {
	stranded, err := loadStrandedAssignments(ctx, tx, systemID)
	if err != nil || len(stranded) == 0 {
		return err
	}
	var newStandard string
	if standardID != nil {
		if err := tx.QueryRow(ctx, `select name from standard where id = $1::uuid`, *standardID).Scan(&newStandard); err != nil {
			return fmt.Errorf("storage: carry standard %s: %w", *standardID, err)
		}
	}
	targets := map[string]*carryTarget{}
	for _, a := range stranded {
		target, seen := targets[a.SlotName]
		if !seen {
			if target, err = p.loadCarryTarget(ctx, tx, systemID, standardID, a.SlotName); err != nil {
				return err
			}
			targets[a.SlotName] = target
		}
		position, fits, err := p.carryPosition(ctx, tx, target, a)
		if err != nil {
			return err
		}
		if fits {
			if err := carryAssignment(ctx, tx, actorID, systemName, newStandard, target, a, position); err != nil {
				return err
			}
			continue
		}
		if err := releaseAssignment(ctx, tx, actorID, systemName, a); err != nil {
			return err
		}
	}
	return nil
}

// loadStrandedAssignments reads the assignments a standard change has to
// settle, ordered by slot name and then position, which is the order the
// capacity is filled in. Taken for update, so a slot withdrawal racing the
// change waits for it (and one that already committed has taken its rows).
func loadStrandedAssignments(ctx context.Context, tx pgx.Tx, systemID string) ([]strandedAssignment, error) {
	rows, err := tx.Query(ctx, `
		select ra.id, ra.slot_id, r.name, coalesce(st.name, ''), coalesce(fm.upstream_component_id, fm.upstream_system_id, fl.upstream_component_id), coalesce(c.name, cs.name),
		       fm.upstream_system_id is not null, ra.position
		  from slot_fill ra
		  left join membership_relationship fm on fm.id = ra.membership_relationship_id
		  left join manages_relationship fl on fl.id = ra.manages_relationship_id
		  join system s on s.id = ra.system_id
		  join system_slot r on r.id = ra.slot_id
		  left join component c on c.id = coalesce(fm.upstream_component_id, fl.upstream_component_id)
		  left join system cs on cs.id = fm.upstream_system_id
		  left join standard st on st.id = r.standard_id
		 where ra.system_id = $1::uuid
		   and not (r.owner_kind = 'system' and r.system_id = s.id)
		   and not (r.owner_kind = 'standard' and r.standard_id is not distinct from s.standard_id)
		 order by r.name, ra.position
		   for update of ra`, systemID)
	if err != nil {
		return nil, fmt.Errorf("storage: stranded assignments %s: %w", systemID, err)
	}
	defer rows.Close()
	var out []strandedAssignment
	for rows.Next() {
		var a strandedAssignment
		if err := rows.Scan(&a.ID, &a.SlotID, &a.SlotName, &a.Standard, &a.ComponentID, &a.ComponentName, &a.Child, &a.Position); err != nil {
			return nil, fmt.Errorf("storage: scan stranded assignment: %w", err)
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// loadCarryTarget resolves the slot a stranded slot name means on the new
// standard, or nil when the system has no standard now or its standard does
// not declare the name. The slot row is taken for key share so it cannot be
// withdrawn under the carry.
func (p *PG) loadCarryTarget(ctx context.Context, tx pgx.Tx, systemID string, standardID *string, slotName string) (*carryTarget, error) {
	if standardID == nil {
		return nil, nil
	}
	t := &carryTarget{Taken: map[int]bool{}}
	err := tx.QueryRow(ctx, `
		select id, coalesce(label, ''), capacity from system_slot
		 where owner_kind = 'standard' and standard_id = $1::uuid and name = $2
		   for key share`, *standardID, slotName).Scan(&t.ID, &t.Label, &t.Capacity)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("storage: carry target %s: %w", slotName, err)
	}
	if t.AcceptedTypes, t.PinnedProducts, err = slotGuardSets(ctx, tx, t.ID); err != nil {
		return nil, err
	}
	if t.Holds, t.AcceptedStandards, err = slotHolds(ctx, tx, t.ID); err != nil {
		return nil, err
	}
	rows, err := tx.Query(ctx, `select position from slot_fill where system_id = $1::uuid and slot_id = $2`, systemID, t.ID)
	if err != nil {
		return nil, fmt.Errorf("storage: carry target positions %s: %w", slotName, err)
	}
	defer rows.Close()
	for rows.Next() {
		var pos int
		if err := rows.Scan(&pos); err != nil {
			return nil, fmt.Errorf("storage: scan carry target position: %w", err)
		}
		t.Taken[pos] = true
	}
	return t, rows.Err()
}

// carryPosition decides whether a stranded occupant is carried onto target,
// and at which position. It is not carried when there is no target, when the
// target is full, or when the guard refuses the component; a shortfall here is
// the reason to release, not an error.
func (p *PG) carryPosition(ctx context.Context, tx pgx.Tx, target *carryTarget, a strandedAssignment) (position int, fits bool, err error) {
	if target == nil {
		return 0, false, nil
	}
	if target.Capacity != nil && len(target.Taken) >= *target.Capacity {
		return 0, false, nil
	}
	// A slot of the same name that holds the other kind is no match
	// (#3657); a child is carried only onto a slot accepting its standard.
	if a.Child {
		if target.Holds != SlotHoldsSystems {
			return 0, false, nil
		}
		if ok, err := childStandardAccepted(ctx, tx, a.ComponentID, target.AcceptedStandards); err != nil || !ok {
			return 0, false, err
		}
		return carriedPosition(a.Position, target.Capacity, target.Taken), true, nil
	}
	if target.Holds != SlotHoldsComponents {
		return 0, false, nil
	}
	err = p.slotShortfall(ctx, tx, a.ComponentID, a.ComponentName, target.Label, target.AcceptedTypes, target.PinnedProducts)
	var typeShort *TypeShortfall
	var pinShort *ProductPinShortfall
	if errors.As(err, &typeShort) || errors.As(err, &pinShort) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	return carriedPosition(a.Position, target.Capacity, target.Taken), true, nil
}

// carriedPosition is where a carried occupant lands: its own position when that
// is free and within the capacity, otherwise the lowest free one. The caller
// has already established there is room, so a free position within the
// capacity always exists.
func carriedPosition(own int, capacity *int, taken map[int]bool) int {
	within := func(n int) bool { return capacity == nil || n <= *capacity }
	if !taken[own] && within(own) {
		return own
	}
	n := 1
	for taken[n] {
		n++
	}
	return n
}

// carryAssignment moves one assignment onto the new standard's slot, audited
// as an update of the assignment naming the slot on both sides.
func carryAssignment(ctx context.Context, tx pgx.Tx, actorID, systemName, newStandard string, target *carryTarget, a strandedAssignment, position int) error {
	if _, err := tx.Exec(ctx, `update slot_fill set slot_id = $2, position = $3 where id = $1`,
		a.ID, target.ID, position); err != nil {
		return mapSlotWriteErr(err)
	}
	target.Taken[position] = true
	return writeAuditRes(ctx, tx, actorID, "update", "slot_fill", a.ID,
		a.image(systemName, a.Standard, a.Position), a.image(systemName, newStandard, position))
}

// releaseAssignment drops one fill, audited as a delete of it. A component
// stays a member; a child system is a member only while it fills a slot, so
// its membership goes with the fill (#3636). A service keeps its link (#3756).
func releaseAssignment(ctx context.Context, tx pgx.Tx, actorID, systemName string, a strandedAssignment) error {
	var membershipID *string
	if err := tx.QueryRow(ctx, `delete from slot_fill where id = $1 returning membership_relationship_id::text`, a.ID).Scan(&membershipID); err != nil {
		return fmt.Errorf("storage: release assignment %s: %w", a.ID, err)
	}
	if a.Child {
		if _, err := tx.Exec(ctx, `delete from membership_relationship where id = $1::uuid`, membershipID); err != nil {
			return fmt.Errorf("storage: end the membership of child %s: %w", a.ComponentID, err)
		}
	}
	return writeAuditRes(ctx, tx, actorID, "delete", "slot_fill", a.ID,
		a.image(systemName, a.Standard, a.Position), nil)
}
