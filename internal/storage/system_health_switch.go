package storage

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/scope"
)

// The two shipped slot rules and the switch to health from alarms alone
// (#3656, ADR-3331). builtin/slot-outage and builtin/slot-degraded are
// official system event rules, run once per slot and bound at the platform by
// the boot seed, so a slot reaches its system's health only through their
// alarms. An install upgraded from health worked out from slots keeps that
// health until the rules have run on every system a slot can move
// (system_health_switch); a fresh install starts switched.

// UpsertOfficialSystemEventRules installs the official system event rules,
// authoritative on conflict (an operator's rule of the same name is a
// different row), and binds each at the platform once: an override on a
// shipped binding stands. Every system a new binding reaches is marked due.
// Once every rule is bound, the switch row (an upgraded install's) records
// when, the first time.
func (p *PG) UpsertOfficialSystemEventRules(ctx context.Context, specs []SystemEventRuleSpec) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin official system event rules: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	all := scope.Set{All: true}
	for _, spec := range specs {
		r := SystemEventRule{Namespace: NamespaceBuiltin, Name: spec.Name, Enabled: true, Official: true}
		existing, err := scanSystemEventRule(tx.QueryRow(ctx, `select `+systemEventRuleCols+` from system_event_rule r
			where r.namespace = $1 and r.name = $2`, NamespaceBuiltin, spec.Name))
		create := errors.Is(err, pgx.ErrNoRows)
		if err != nil && !create {
			return fmt.Errorf("storage: read official system event rule %s: %w", spec.Name, err)
		}
		if !create {
			// A rule edit's lock (level 3), then its row (level 4).
			if err := lockAdvisory(ctx, tx, systemRuleLockKey(existing.ID)); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `select 1 from system_event_rule where id = $1::uuid for update`, existing.ID); err != nil {
				return fmt.Errorf("storage: lock official system event rule %s: %w", spec.Name, err)
			}
			r.ID, r.Enabled = existing.ID, existing.Enabled
		}
		applySystemEventRuleSpec(&r, spec)
		id, err := writeSystemEventRuleTx(ctx, tx, &r, create, true, all)
		if err != nil {
			return fmt.Errorf("storage: official system event rule %s: %w", spec.Name, err)
		}
		tag, err := tx.Exec(ctx, `insert into system_event_rule_binding (rule_id, platform, official) values ($1::uuid, true, true)
			on conflict (rule_id) where platform do nothing`, id)
		if err != nil {
			return fmt.Errorf("storage: bind official system event rule %s at the platform: %w", spec.Name, err)
		}
		if tag.RowsAffected() > 0 || !create {
			if err := markRuleSystemsDue(ctx, tx, id); err != nil {
				return err
			}
		}
	}
	if _, err := tx.Exec(ctx, `update system_health_switch set slot_rules_bound_at = clock_timestamp() where slot_rules_bound_at is null`); err != nil {
		return fmt.Errorf("storage: record the slot rules bound: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: commit official system event rules: %w", err)
	}
	return nil
}
