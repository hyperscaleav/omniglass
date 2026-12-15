package storage

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/scope"
)

// SlotOverrideSpec is a write of a system's override of one of its slots
// (#3206, #3656): each field set when non-nil and left as it is when nil, and
// the fields Withdraw names returned to the declaration's. So setting one
// never drops another.
type SlotOverrideSpec struct {
	// ExpectedInput is the input the slot is expected to show here.
	ExpectedInput *string
	// Impact is what the slot's failure means here: outage, degraded or
	// none. none drops the slot from the shipped slot rules and from
	// incomplete, on this system alone.
	Impact *string
	// Quorum is how many working members the slot needs here: at least 1,
	// and no more than the slot's capacity.
	Quorum *int
	// Withdraw names the fields withdrawn: expected_input, impact, quorum.
	Withdraw []string
}

// The fields a slot override holds, by their API names.
const (
	SlotOverrideExpectedInput = "expected_input"
	SlotOverrideImpact        = "impact"
	SlotOverrideQuorum        = "quorum"
)

// ErrSlotOverrideInvalid is an override the slot cannot take: an impact that
// is not outage, degraded or none, a quorum below 1 or above the slot's
// capacity, or a field to withdraw that an override does not hold.
var ErrSlotOverrideInvalid = errors.New("storage: the slot cannot take this override")

// slotOverrideRow is a system's override of one slot as stored: nil inherits.
type slotOverrideRow struct {
	ExpectedInput *string `json:"expected_input,omitempty"`
	Impact        *string `json:"impact,omitempty"`
	Quorum        *int    `json:"quorum,omitempty"`
}

func (o slotOverrideRow) empty() bool {
	return o.ExpectedInput == nil && o.Impact == nil && o.Quorum == nil
}

// apply is the row ov makes of o, or why the slot cannot take it.
func (o slotOverrideRow) apply(ov SlotOverrideSpec, capacity *int) (slotOverrideRow, error) {
	for _, f := range ov.Withdraw {
		switch f {
		case SlotOverrideExpectedInput:
			o.ExpectedInput = nil
		case SlotOverrideImpact:
			o.Impact = nil
		case SlotOverrideQuorum:
			o.Quorum = nil
		default:
			return o, fmt.Errorf("%w: %q is not a field a slot override holds (expected_input, impact, quorum)", ErrSlotOverrideInvalid, f)
		}
	}
	if ov.ExpectedInput != nil {
		o.ExpectedInput = ov.ExpectedInput
	}
	if ov.Impact != nil {
		switch *ov.Impact {
		case "outage", "degraded", "none":
		default:
			return o, fmt.Errorf("%w: impact %q is not outage, degraded or none", ErrSlotOverrideInvalid, *ov.Impact)
		}
		o.Impact = ov.Impact
	}
	if ov.Quorum != nil {
		if *ov.Quorum < 1 {
			return o, fmt.Errorf("%w: a quorum of %d is below 1", ErrSlotOverrideInvalid, *ov.Quorum)
		}
		if capacity != nil && *ov.Quorum > *capacity {
			return o, fmt.Errorf("%w: a quorum of %d is above the slot's capacity of %d", ErrSlotOverrideInvalid, *ov.Quorum, *capacity)
		}
		o.Quorum = ov.Quorum
	}
	return o, nil
}

// SetSlotOverride writes a system's override of one of its slots (#3206,
// #3656): its expected input, impact and quorum, each set and withdrawn on
// its own (SlotOverrideSpec), so the override survives a change of the
// declaration's default, as a contract property's does. Audited; read and
// action are the caller's system:read and system:update sets (a system it
// may read but not update is ErrSystemForbidden). An unknown slot is
// ErrSlotNotFound, an override it cannot take ErrSlotOverrideInvalid. The
// system's rules are marked due and its health recomputed: an impact or
// quorum moves what its slot rules check and whether it is incomplete.
func (p *PG) SetSlotOverride(ctx context.Context, actorID, systemName, slotName string, ov SlotOverrideSpec, read, action scope.Set) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin slot override: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	sys, err := resolveScoped(ctx, tx, systemConfig, systemName, read, action)
	if err != nil {
		return err
	}
	slotID, _, _, _, err := p.resolveSlot(ctx, tx, sys.ID, slotName)
	if err != nil {
		return err
	}
	var capacity *int
	// FOR SHARE holds the capacity until commit, so a declaration lowering it
	// waits and then sees this override (quorumOverridesFit).
	if err := tx.QueryRow(ctx, `select capacity from system_slot where id = $1 for share`, slotID).Scan(&capacity); err != nil {
		return fmt.Errorf("storage: read slot %s/%s: %w", systemName, slotName, err)
	}
	// FOR UPDATE locks nothing while no row exists, so two first writes to
	// one slot would each read none and the later one would drop the
	// other's field. The lock on (system, slot) is taken before the read.
	if _, err := tx.Exec(ctx, `select pg_advisory_xact_lock(hashtextextended($1, 0))`, "slot-override:"+sys.ID+"/"+slotID); err != nil {
		return fmt.Errorf("storage: lock slot override %s/%s: %w", systemName, slotName, err)
	}
	var before slotOverrideRow
	err = tx.QueryRow(ctx, `select expected_input, impact, quorum from system_slot_override where system_id = $1::uuid and slot_id = $2 for update`,
		sys.ID, slotID).Scan(&before.ExpectedInput, &before.Impact, &before.Quorum)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("storage: read slot override %s/%s: %w", systemName, slotName, err)
	}
	if p.slotOverrideRead != nil {
		p.slotOverrideRead()
	}
	after, err := before.apply(ov, capacity)
	if err != nil {
		return err
	}
	if after.empty() {
		if _, err := tx.Exec(ctx, `delete from system_slot_override where system_id = $1::uuid and slot_id = $2`, sys.ID, slotID); err != nil {
			return fmt.Errorf("storage: withdraw slot override %s/%s: %w", systemName, slotName, err)
		}
	} else if _, err := tx.Exec(ctx, `insert into system_slot_override (system_id, slot_id, expected_input, impact, quorum) values ($1::uuid, $2, $3, $4, $5)
		on conflict (system_id, slot_id) do update set expected_input = excluded.expected_input, impact = excluded.impact,
			quorum = excluded.quorum, updated_at = now()`,
		sys.ID, slotID, after.ExpectedInput, after.Impact, after.Quorum); err != nil {
		return fmt.Errorf("storage: set slot override %s/%s: %w", systemName, slotName, err)
	}
	image := func(o slotOverrideRow) map[string]any {
		m := map[string]any{"system": sys.Name, "slot": slotName}
		if o.ExpectedInput != nil {
			m[SlotOverrideExpectedInput] = *o.ExpectedInput
		}
		if o.Impact != nil {
			m[SlotOverrideImpact] = *o.Impact
		}
		if o.Quorum != nil {
			m[SlotOverrideQuorum] = *o.Quorum
		}
		return m
	}
	if err := writeAuditRes(ctx, tx, actorID, "update", "system_slot_override", slotID, image(before), image(after)); err != nil {
		return err
	}
	// The due mark before the health lock, the order every writer keeps
	// (system_event_rule_eval.go).
	if err := p.markStandardRulesDue(ctx, tx, sys.ID); err != nil {
		return err
	}
	if err := p.recomputeChain(ctx, tx, nil, []ownerRef{{ID: sys.ID, Name: sys.Name}}, nil); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: commit slot override: %w", err)
	}
	return nil
}

// SetAssignmentRoute sets (or, with "", clears) the route instance of an
// existing assignment (#3206): the control processor output feeding the
// component in this slot of this system. Like every staffing write (#510) it
// is scope-checked on both ends: the system in read and action, the component
// in componentRead and componentAction (an occupant outside read a miss,
// readable but not writable ErrComponentForbidden); a component that does not
// fill the slot is ErrAssignmentMissing.
func (p *PG) SetAssignmentRoute(ctx context.Context, actorID, systemName, slotName, componentName, route string, read, action, componentRead, componentAction scope.Set) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin set route: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	sys, err := resolveScoped(ctx, tx, systemConfig, systemName, read, action)
	if err != nil {
		return err
	}
	slotID, _, _, _, err := p.resolveSlot(ctx, tx, sys.ID, slotName)
	if err != nil {
		return err
	}
	component, err := resolveRelatedComponent(ctx, tx, componentName, componentRead, componentAction, ErrAssignmentMissing, func(id string) (bool, error) {
		var ok bool
		err := tx.QueryRow(ctx, `select exists(select 1 from system_slot_assignment
			where system_id = $1::uuid and slot_id = $2 and component_id = $3::uuid)`, sys.ID, slotID, id).Scan(&ok)
		return ok, err
	})
	if err != nil {
		return err
	}
	if err := lockAdvisory(ctx, tx, slotPositionLockKey(sys.ID, slotID)); err != nil {
		return err
	}
	before, err := assignmentImage(ctx, tx, sys.ID, slotID, component.ID, sys.Name, slotName, component.Name)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `update system_slot_assignment set route_instance = nullif($4, '')
		where system_id = $1::uuid and slot_id = $2 and component_id = $3::uuid`, sys.ID, slotID, component.ID, route); err != nil {
		return fmt.Errorf("storage: set route %s/%s/%s: %w", systemName, slotName, componentName, err)
	}
	after, err := assignmentImage(ctx, tx, sys.ID, slotID, component.ID, sys.Name, slotName, component.Name)
	if err != nil {
		return err
	}
	if err := writeAuditRes(ctx, tx, actorID, "update", "system_slot_assignment", slotID, before, after); err != nil {
		return err
	}
	if err := p.markStandardRulesDue(ctx, tx, sys.ID); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: commit set route: %w", err)
	}
	return nil
}

// quorumOverridesFit refuses a capacity below any system's quorum override
// of the slot, listing every such system, the highest quorum first, fleet-wide
// (the API names only those the caller may read, #1216).
func quorumOverridesFit(ctx context.Context, tx pgx.Tx, slotID, label string, capacity int) error {
	rows, err := tx.Query(ctx, `
		select s.id, s.name, o.quorum from system_slot_override o
		  join system s on s.id = o.system_id
		 where o.slot_id = $1 and o.quorum > $2
		 order by o.quorum desc, s.name, s.id`, slotID, capacity)
	if err != nil {
		return fmt.Errorf("storage: quorum override precheck %s: %w", slotID, err)
	}
	excess, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (CapacityExcess, error) {
		var e CapacityExcess
		return e, r.Scan(&e.SystemID, &e.System, &e.Have)
	})
	if err != nil {
		return fmt.Errorf("storage: quorum override precheck %s: %w", slotID, err)
	}
	if len(excess) == 0 {
		return nil
	}
	return &QuorumOverrideShortfall{Slot: label, System: excess[0].System, Quorum: excess[0].Have, Want: capacity, Exceeding: excess}
}
