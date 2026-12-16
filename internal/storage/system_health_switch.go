package storage

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/scope"
)

// The shipped system rules and the switch to health from alarms alone
// (#3697, ADR-3331). component-outage, component-degraded and
// system-incomplete are official system event rules, bound at the platform by
// the boot seed, so a fault in a system reaches its health only through their
// alarms. An install upgraded from health worked out from slots keeps the
// health each system had until the rules have run on every system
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
		id, moved := r.ID, create
		if create || !sameShippedRule(existing, &r) {
			if id, err = writeSystemEventRuleTx(ctx, tx, &r, create, true, all); err != nil {
				return fmt.Errorf("storage: official system event rule %s: %w", spec.Name, err)
			}
			moved = create || !sameEvaluation(existing, &r)
		}
		tag, err := tx.Exec(ctx, `insert into system_event_rule_binding (rule_id, platform, official) values ($1::uuid, true, true)
			on conflict (rule_id) where platform do nothing`, id)
		if err != nil {
			return fmt.Errorf("storage: bind official system event rule %s at the platform: %w", spec.Name, err)
		}
		// A boot that changes nothing the rule evaluates marks nothing: the
		// fleet is not evaluated again on every start.
		if tag.RowsAffected() > 0 || moved {
			if err := markRuleSystemsDue(ctx, tx, id); err != nil {
				return err
			}
		}
	}
	if _, err := tx.Exec(ctx, `update system_health_switch set rules_bound_at = clock_timestamp() where rules_bound_at is null`); err != nil {
		return fmt.Errorf("storage: record the system rules bound: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: commit official system event rules: %w", err)
	}
	return nil
}

// sameShippedRule is whether a shipped rule as stored already says what the
// boot seed writes, so the boot leaves it (and its compiled form) alone.
func sameShippedRule(a, b *SystemEventRule) bool {
	return sameEvaluation(a, b) && a.Label == b.Label && a.Description == b.Description &&
		a.FireEventType == b.FireEventType && a.ClearEventType == b.ClearEventType && a.Message == b.Message
}

// sameEvaluation is whether two versions of a rule evaluate the same.
func sameEvaluation(a, b *SystemEventRule) bool {
	return a.FireCriteria == b.FireCriteria && a.ClearCriteria == b.ClearCriteria && a.Severity == b.Severity &&
		a.FireSustain == b.FireSustain && a.ClearSustain == b.ClearSustain &&
		slices.Equal(a.Explains, b.Explains)
}

// SwitchHealthWhenDrained flips an upgraded install to health from alarms
// alone once the boot seed has bound the shipped rules and no system the
// upgrade marked is still due from before then (a mark made since counts
// as drained), so every rule has run on every system before the health each
// one kept is written over. The flip and the recompute of every component,
// system and location, in sets
// (recomputeChain, one statement a kind), are one transaction: a reader
// sees the health kept or the health from alarms, never a mix. Its health locks go in recomputeChain's order, so it waits on an
// evaluation's health locks and never the reverse. Once switched, a server
// stops asking (healthSwitched).
func (p *PG) SwitchHealthWhenDrained(ctx context.Context) error {
	if p.healthSwitched.Load() {
		return nil
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin the health switch: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var mode string
	err = tx.QueryRow(ctx, `select mode from system_health_switch`).Scan(&mode)
	if errors.Is(err, pgx.ErrNoRows) || mode == "alarms" {
		p.healthSwitched.Store(true)
		return nil
	}
	if err != nil {
		return fmt.Errorf("storage: read the health switch: %w", err)
	}
	tag, err := tx.Exec(ctx, `update system_health_switch w set mode = 'alarms', switched_at = clock_timestamp()
		where w.mode = 'slots' and w.rules_bound_at is not null
		  and not exists (select 1 from system_event_rule_due d where d.marked_at <= w.rules_bound_at)`)
	if err != nil {
		return fmt.Errorf("storage: flip the health switch: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return nil
	}
	var owners [3][]ownerRef
	for i, table := range []string{"component", "system", "location"} {
		rows, err := tx.Query(ctx, `select id::text, name from `+table+` order by name, id`)
		if err != nil {
			return fmt.Errorf("storage: each %s to recompute at the switch: %w", table, err)
		}
		if owners[i], err = pgx.CollectRows(rows, pgx.RowToStructByPos[ownerRef]); err != nil {
			return fmt.Errorf("storage: each %s to recompute at the switch: %w", table, err)
		}
	}
	if err := p.recomputeChain(ctx, tx, owners[0], owners[1], owners[2]); err != nil {
		return err
	}
	if p.switchFailAfterRecompute != nil {
		return p.switchFailAfterRecompute
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: commit the health switch: %w", err)
	}
	slog.Info("system health now comes from alarms alone", "facility", "health", "systems", len(owners[1]))
	p.healthSwitched.Store(true)
	return nil
}
