package storage

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/hyperscaleav/omniglass/internal/scope"
)

// The shipped system rules and the switch to health from alarms alone
// (#3697, ADR-3331). component-outage, component-degraded and
// system-incomplete are official system event rules, bound at the platform by
// the boot seed, so a fault in a system reaches its health only through their
// alarms. An install upgraded from health worked out from slots keeps the
// health each system had until the rules have run on every system, or until a
// limit has passed (system_health_switch); a fresh install starts switched.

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
	// One server at a time, before anything is read: two starting together
	// would each read no rule and each write it, and the second would not
	// start. Nothing else takes this lock, so it goes before every other.
	if err := lockAdvisory(ctx, tx, "official system event rules"); err != nil {
		return err
	}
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

// healthSwitchPatience is the longest the switch waits for any one lock. It
// stays under the second Postgres waits before it looks for a deadlock, so a
// switch that meets a write it cannot pass gives way and no write is ended for
// it.
const healthSwitchPatience = 500 * time.Millisecond

// healthSwitchLimit is how long after the shipped rules were bound an upgraded
// install waits for every system to be evaluated. Past it the switch goes
// ahead, so one system that cannot be evaluated never holds health for the
// rest; a system not evaluated by then keeps the health it had on its own.
const healthSwitchLimit = 15 * time.Minute

// keptSystemsNamed is how many of the systems left out of a late switch its
// log line names.
const keptSystemsNamed = 20

// upgradeMarkSQL is whether due mark d is one the upgrade left: made at or
// before the shipped rules were bound (switch row w). A system with one has
// not been evaluated since, so its health is still the one it had.
const upgradeMarkSQL = `d.marked_at <= w.rules_bound_at`

// healthSwitchDone is whether every system's health comes from its alarms: no
// upgrade to finish, or one that has switched with no system left keeping the
// health it had. It stays true from then on.
func healthSwitchDone(ctx context.Context, q querier) (bool, error) {
	var done bool
	if err := q.QueryRow(ctx, `select not exists (select 1 from system_health_switch w where w.mode = 'slots'
		or exists (select 1 from system_event_rule_due d where `+upgradeMarkSQL+`))`).Scan(&done); err != nil {
		return false, fmt.Errorf("storage: read the health switch: %w", err)
	}
	return done, nil
}

// SwitchHealthWhenDrained flips an upgraded install to health from alarms
// alone once the boot seed has bound the shipped rules and no system the
// upgrade marked is still due from before then (a mark made since counts as
// drained), so every rule has run on every system before the health each one
// kept is written over. It flips anyway healthSwitchLimit after the rules were
// bound, by the database's clock. A system still marked then keeps the health
// it had (systemsToRecord), whether it cannot be evaluated or the server has
// not come to it yet, and the evaluation that spends its mark works its health
// out (spendSystemMarks).
//
// The flip and the recompute of every component, system and location, in sets
// (recomputeChain, one statement a kind), are one transaction: a reader sees
// the health kept or the health from alarms, never a mix. It holds the switch
// row first and waits for nothing to get it: an evaluation spending an
// upgrade's mark shares that row, so the two never pass over one system
// between them, and a flip that finds it shared is left to the next tick. Then
// it takes the one lock over every owner's health (healthFleetLock), and no
// owner's own, so it fits a fleet of any size. A recompute waits for the flip
// there and reads what it wrote. A write may hold an owner's row and wait for
// the flip while the flip waits for that row, so the flip waits for no lock
// longer than healthSwitchPatience: it gives up, keeps nothing, and is tried
// again on the next tick. Once no system keeps its old health, a server stops
// asking (healthSwitched).
func (p *PG) SwitchHealthWhenDrained(ctx context.Context) error {
	if p.healthSwitched.Load() {
		return nil
	}
	if done, err := healthSwitchDone(ctx, p.pool); err != nil || done {
		if done {
			p.healthSwitched.Store(true)
		}
		return err
	}
	err := p.switchHealth(ctx)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "55P03" {
		slog.Info("the switch to health from alarms met a write in progress; tried again on the next tick", "facility", "health")
		return nil
	}
	return err
}

// switchHealth is one try at the switch (SwitchHealthWhenDrained).
func (p *PG) switchHealth(ctx context.Context) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin the health switch: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, fmt.Sprintf(`set local lock_timeout = %d`, healthSwitchPatience.Milliseconds())); err != nil {
		return fmt.Errorf("storage: begin the health switch: %w", err)
	}
	var held bool
	err = tx.QueryRow(ctx, `select true from system_health_switch where mode = 'slots' and rules_bound_at is not null
		for update skip locked`).Scan(&held)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("storage: hold the health switch: %w", err)
	}
	// A statement after the hold, so it sees every mark spent before it.
	tag, err := tx.Exec(ctx, `update system_health_switch w set mode = 'alarms', switched_at = clock_timestamp()
		where w.mode = 'slots'
		  and (clock_timestamp() >= w.rules_bound_at + $1::interval
		    or not exists (select 1 from system_event_rule_due d where `+upgradeMarkSQL+`))`, healthSwitchLimit)
	if err != nil {
		return fmt.Errorf("storage: flip the health switch: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return nil
	}
	kept, named, err := systemsKeepingHealth(ctx, tx)
	if err != nil {
		return err
	}
	if ctx, err = lockHealthFleet(ctx, tx); err != nil {
		return err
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
	slog.Info("system health now comes from alarms alone", "facility", "health", "systems", len(owners[1])-kept)
	if kept > 0 {
		slog.Warn("some systems were not evaluated in time after the upgrade; each keeps the health it had until it is evaluated",
			"facility", "health", "count", kept, "systems", named, "waited", healthSwitchLimit.String())
		return nil
	}
	p.healthSwitched.Store(true)
	return nil
}

// systemsKeepingHealth is how many systems the upgrade's marks are left on,
// and the names of the first of them.
func systemsKeepingHealth(ctx context.Context, q querier) (int, []string, error) {
	var n int
	var named []string
	if err := q.QueryRow(ctx, `with kept as (
			select s.name from system s where exists (select 1 from system_event_rule_due d join system_health_switch w on `+upgradeMarkSQL+`
				where d.system_id = s.id))
		select (select count(*) from kept), array(select name from kept order by name limit $1)`, keptSystemsNamed).Scan(&n, &named); err != nil {
		return 0, nil, fmt.Errorf("storage: systems not evaluated since the upgrade: %w", err)
	}
	return n, named, nil
}

// spendSystemMarks deletes the due marks it sees on systems, and returns those
// of them it spent an upgrade's mark on after the switch: each kept the health
// it had until now, so the caller recomputes it whether or not an alarm of its
// moves. It also returns, by system, when the newest write whose mark carries
// its time was made (markSystemsChanged). Spending an upgrade's mark shares
// the switch row to the end of the transaction. A flip in progress is waited
// for here, before this transaction holds any health lock, and one that comes
// later leaves the row alone.
func spendSystemMarks(ctx context.Context, tx pgx.Tx, systems []string) ([]ownerRef, map[string]time.Time, error) {
	rows, err := tx.Query(ctx, `with spent as (
			delete from system_event_rule_due where system_id = any($1::uuid[]) returning system_id, marked_at, by_change),
		d as (
			select system_id, marked_at, max(marked_at) filter (where by_change) as changed_at from spent group by system_id, marked_at),
		read as materialized (
			select d.system_id, d.changed_at, (select w.mode from system_health_switch w where `+upgradeMarkSQL+` for share of w) as mode from d)
		select system_id::text, changed_at, coalesce(mode, '') from read where changed_at is not null or mode is not null`, systems)
	if err != nil {
		return nil, nil, fmt.Errorf("storage: spend the standard rule marks: %w", err)
	}
	defer rows.Close()
	kept, changes := refSet{}, map[string]time.Time{}
	for rows.Next() {
		var id, mode string
		var changed *time.Time
		if err := rows.Scan(&id, &changed, &mode); err != nil {
			return nil, nil, fmt.Errorf("storage: spend the standard rule marks: %w", err)
		}
		if mode == "alarms" {
			kept.add(ownerRef{ID: id})
		}
		if changed != nil && changed.After(changes[id]) {
			changes[id] = *changed
		}
	}
	if err := rows.Err(); err != nil {
		return nil, nil, fmt.Errorf("storage: spend the standard rule marks: %w", err)
	}
	return kept.sorted(), changes, nil
}
