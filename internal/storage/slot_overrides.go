package storage

import (
	"context"
	"fmt"

	"github.com/hyperscaleav/omniglass/internal/scope"
)

// SetSlotOverride sets (expectedInput non-nil) or withdraws (nil) a system's
// override of one of its slots' expected input (#3206): the system's side of
// a standard's slot (or of its own), so the override survives a change of the
// declaration's default, as a contract property's does. Audited; read and
// action are the caller's system:read and system:update sets (a system it
// may read but not update is ErrSystemForbidden). An unknown slot is
// ErrSlotNotFound.
func (p *PG) SetSlotOverride(ctx context.Context, actorID, systemName, slotName string, expectedInput *string, read, action scope.Set) error {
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
	var before *string
	_ = tx.QueryRow(ctx, `select expected_input from system_slot_override where system_id = $1::uuid and slot_id = $2`, sys.ID, slotID).Scan(&before)
	if expectedInput == nil {
		if _, err := tx.Exec(ctx, `delete from system_slot_override where system_id = $1::uuid and slot_id = $2`, sys.ID, slotID); err != nil {
			return fmt.Errorf("storage: withdraw slot override %s/%s: %w", systemName, slotName, err)
		}
	} else if _, err := tx.Exec(ctx, `insert into system_slot_override (system_id, slot_id, expected_input) values ($1::uuid, $2, $3)
		on conflict (system_id, slot_id) do update set expected_input = excluded.expected_input, updated_at = now()`,
		sys.ID, slotID, *expectedInput); err != nil {
		return fmt.Errorf("storage: set slot override %s/%s: %w", systemName, slotName, err)
	}
	image := func(v *string) map[string]any {
		m := map[string]any{"system": sys.Name, "slot": slotName}
		if v != nil {
			m["expected_input"] = *v
		}
		return m
	}
	if err := writeAuditRes(ctx, tx, actorID, "update", "system_slot_override", slotID, image(before), image(expectedInput)); err != nil {
		return err
	}
	if err := p.markStandardRulesDue(ctx, tx, sys.ID); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: commit slot override: %w", err)
	}
	return nil
}

// markStandardRulesDue marks systems' standard rules due to be judged again
// (#3207): a declaration or membership change moves what they read. Until
// standard rules exist it marks nothing.
func (p *PG) markStandardRulesDue(ctx context.Context, q txQuerier, systemIDs ...string) error {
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
