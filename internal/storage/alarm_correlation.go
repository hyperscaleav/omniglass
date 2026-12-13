package storage

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/hyperscaleav/omniglass/internal/correlate"
	"github.com/jackc/pgx/v5"
)

// Dependency correlation (#2895, ADR-2895). An alarm on a component whose
// upstream, along any kind of dependency edge and transitively, is in outage
// (or, on a path edge naming a port, whose upstream has an open alarm about
// that port) is a consequence of that outage: its root_alarm_id names the
// root alarm, the nearest such upstream's, a chain flattened to one root
// (internal/correlate decides). It is judged when the alarm opens, and again
// for every open alarm downstream when an alarm that can explain others opens,
// so the rule is "an outage on the parent when the child's alarm opens, or
// opened while it is open". A root already named is kept unless it is an
// alarm the new outage itself now explains, which flattens the chain.
//
// A consequential alarm stays its own row. What it changes is who is told:
// its notifications are written suppressed with a neutral reason (ADR-1318's
// primitive, consequenceSuppression), and the console groups it under the
// root.

// dependencyEdgesSQL is every dependency edge, as a table expression with the
// columns component_id, upstream_id, kind, port: the stored edges and, derived
// when read, a feed edge for each identity binding owned by a component (the
// cloud component that names it is its upstream, #3565, ADR-3556). Nothing is
// copied, so a binding removed is an edge gone.
const dependencyEdgesSQL = `(
	select component_id, upstream_id, kind, port from component_dependency
	union all
	select component_id, conduit_id, '` + DependencyFeed + `', null::text from identity_binding where owner_kind = 'component'
)`

// correlationEdgesSQL reads every edge reachable upward from component $1,
// over every kind; the union keeps a cycle finite.
const correlationEdgesSQL = `
	with recursive up(id) as (
		select $1::uuid
		union
		select d.upstream_id from ` + dependencyEdgesSQL + ` d join up on d.component_id = up.id
	)
	select d.component_id::text, d.upstream_id::text, d.kind, coalesce(d.port, '')
	from ` + dependencyEdgesSQL + ` d join up on d.component_id = up.id`

// correlationAlarmsSQL reads the open alarms of components $1 that may
// explain others: each with its rule key when it is a port's link alarm (a
// rule on link-state, whose instance is the port; any other alarm's instance
// explains nothing, so a warning on a port's error counter never roots the
// device plugged into it), whether its level takes its
// component out, and its own root while that root is still open (a root
// cleared or gone passes nothing on, so the alarm stands as a root).
const correlationAlarmsSQL = `
	select a.id::text, a.component_id::text,
		case when er.sample_key = '` + PortLinkKey + `' then a.dedup_key else '' end, a.raised_at, l.health_effect = 'outage',
		coalesce((select r.id::text from alarm r where r.id = a.root_alarm_id and r.cleared_at is null and a.promoted_at is null), '')
	from alarm a join severity_level l on l.name = a.severity
	left join component_event_rule er on er.id = a.raised_by_rule_id
	where a.component_id = any($1::uuid[]) and a.cleared_at is null`

// correlationInputs loads what correlate.Root reads for one component: the
// edges above it and the open alarms of every component they name, its own
// included (an alarm rooted in its own is never passed back to it).
func correlationInputs(ctx context.Context, q querier, componentID string) ([]correlate.Edge, []correlate.Alarm, error) {
	rows, err := q.Query(ctx, correlationEdgesSQL, componentID)
	if err != nil {
		return nil, nil, fmt.Errorf("storage: correlation edges of %s: %w", componentID, err)
	}
	edges, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (correlate.Edge, error) {
		var e correlate.Edge
		return e, r.Scan(&e.Dependent, &e.Upstream, &e.Kind, &e.Port)
	})
	if err != nil {
		return nil, nil, fmt.Errorf("storage: correlation edges of %s: %w", componentID, err)
	}
	if len(edges) == 0 {
		return nil, nil, nil
	}
	ids := []string{componentID}
	for _, e := range edges {
		ids = append(ids, e.Upstream)
	}
	rows, err = q.Query(ctx, correlationAlarmsSQL, ids)
	if err != nil {
		return nil, nil, fmt.Errorf("storage: correlation alarms over %s: %w", componentID, err)
	}
	alarms, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (correlate.Alarm, error) {
		var a correlate.Alarm
		var key string
		if err := r.Scan(&a.ID, &a.Component, &key, &a.Since, &a.Outage, &a.Root); err != nil {
			return a, err
		}
		if strings.HasPrefix(key, "rule:") {
			a.Instance = ruleKeyInstance(key)
		}
		return a, nil
	})
	if err != nil {
		return nil, nil, fmt.Errorf("storage: correlation alarms over %s: %w", componentID, err)
	}
	return edges, alarms, nil
}

// rootOf names the root alarm a component's alarms are consequences of now,
// "" for none. It reads; it writes nothing.
func rootOf(ctx context.Context, q querier, componentID string) (string, error) {
	edges, alarms, err := correlationInputs(ctx, q, componentID)
	if err != nil || len(edges) == 0 {
		return "", err
	}
	root, _ := correlate.Root(componentID, edges, alarms)
	return root, nil
}

// correlateAlarmTx judges one open alarm with no root yet: when an upstream's
// outage explains its component, the alarm is marked with that root. It
// reports the root ("" for none, or for an alarm already rooted or closed).
func correlateAlarmTx(ctx context.Context, tx pgx.Tx, alarmID, componentID string) (string, error) {
	root, err := rootOf(ctx, tx, componentID)
	if err != nil || root == "" {
		return "", err
	}
	tag, err := tx.Exec(ctx, `update alarm set root_alarm_id = $2::uuid, updated_at = now()
		where id = $1::uuid and root_alarm_id is null and cleared_at is null`, alarmID, root)
	if err != nil {
		return "", fmt.Errorf("storage: root alarm %s: %w", alarmID, err)
	}
	if tag.RowsAffected() == 0 {
		return "", nil
	}
	return root, nil
}

// adoptDependentsTx judges, once an alarm that can explain others opened on
// component (on port alone when it is a port's link alarm, so only what
// hangs off that port and below is read), every open alarm downstream of it (over every kind, transitively)
// that names no root yet or names one on a component downstream of it: the
// new outage may now explain the first, and flatten the second's chain. They
// are judged nearest first, so a child reads its parent's new root; each
// component's root is computed once. A row another transaction holds (an
// operator clearing it, another outage adopting it) is skipped, never waited
// on: adoption runs inside an ingest that may hold health locks, and waiting
// would invert ClearAlarm's row-then-health order. A skipped alarm keeps its
// root, or none, until it is judged again (the delivery tick judges its
// queued raise; ADR-2895 point 3). The components whose alarms it rooted
// are marked for the sweep's health recompute (markHealthDue, #3102).
func adoptDependentsTx(ctx context.Context, tx pgx.Tx, componentID, port string) error {
	rows, err := tx.Query(ctx, `
		with recursive down(id, depth) as (
			select $1::uuid, 0
			union
			select d.component_id, down.depth + 1 from `+dependencyEdgesSQL+` d join down on d.upstream_id = down.id
			where down.depth < 64 and ($2 = '' or down.depth > 0 or d.port = $2)
		), near as (select id, min(depth) as depth from down where id <> $1::uuid group by id)
		select a.id::text, a.component_id::text, coalesce(a.root_alarm_id::text, '')
		from alarm a join near on near.id = a.component_id
		where a.cleared_at is null and a.promoted_at is null
		  and (a.root_alarm_id is null
		       or exists (select 1 from alarm r join down on down.id = r.component_id where r.id = a.root_alarm_id))
		order by near.depth, a.id
		for no key update of a skip locked`, componentID, port)
	if err != nil {
		return fmt.Errorf("storage: dependents' alarms of %s: %w", componentID, err)
	}
	type open struct{ id, component, root string }
	alarms, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (open, error) {
		var o open
		return o, r.Scan(&o.id, &o.component, &o.root)
	})
	if err != nil {
		return fmt.Errorf("storage: dependents' alarms of %s: %w", componentID, err)
	}
	roots := map[string]string{}
	moved := map[string]bool{}
	for _, a := range alarms {
		root, seen := roots[a.component]
		if !seen {
			if root, err = rootOf(ctx, tx, a.component); err != nil {
				return err
			}
			roots[a.component] = root
		}
		if root == "" || root == a.root || root == a.id {
			continue
		}
		if _, err := tx.Exec(ctx, `update alarm set root_alarm_id = $2::uuid, updated_at = now()
			where id = $1::uuid and cleared_at is null`, a.id, root); err != nil {
			return fmt.Errorf("storage: root alarm %s: %w", a.id, err)
		}
		moved[a.component] = true
	}
	return markHealthDue(ctx, tx, moved)
}

// explainsOthers reports whether an alarm can explain alarms downstream of
// its component, and how far: its level takes its component out (port ""),
// or it is a port's link alarm (a rule on link-state), which explains only
// what hangs off that port (port named).
func explainsOthers(ctx context.Context, q querier, alarmID string) (bool, string, error) {
	var outage, link bool
	var key string
	if err := q.QueryRow(ctx, `select l.health_effect = 'outage', coalesce(er.sample_key = '`+PortLinkKey+`', false), a.dedup_key
		from alarm a join severity_level l on l.name = a.severity left join component_event_rule er on er.id = a.raised_by_rule_id
		where a.id = $1::uuid`, alarmID).Scan(&outage, &link, &key); err != nil {
		return false, "", fmt.Errorf("storage: alarm %s explains others: %w", alarmID, err)
	}
	switch {
	case link && ruleKeyInstance(key) != "":
		// A port's link alarm explains its port alone, whatever its level.
		return true, ruleKeyInstance(key), nil
	case outage:
		return true, "", nil
	}
	return false, "", nil
}

// ConsequenceSuppressed is the reason a consequence's notification is
// written suppressed with (#3100). It is neutral on purpose: a notification
// row is read under its own alarm's component scope, and the root may be on
// a component its reader cannot open, so the root is never denormalized into
// it. A read names the root through the alarm, under the reader's scope.
const ConsequenceSuppressed = "a consequence of an upstream outage: its root alarm notifies for it"

// consequenceSuppression is the reason a transition of alarmID is written
// suppressed because the alarm is a consequence (#3100), "" when it is not:
// the alarm names a root, and the transition is its raise, or a clear of a
// raise that was never announced (every raise row suppressed, or none
// written). A raise still queued counts as announced, so its clear is
// queued too, and the delivery tick, which takes the older raise first,
// judges the clear again once the raise has settled. An alarm
// whose raise did reach people always has its clear told.
func consequenceSuppression(ctx context.Context, q querier, alarmID, transition string) (string, error) {
	out, err := consequenceSuppressions(ctx, q, []string{alarmID}, transition)
	if err != nil {
		return "", err
	}
	return out[alarmID], nil
}

// consequenceRootSQL, over an alarm row in an UPDATE ... RETURNING, is its
// root while it is a consequence (named, not promoted), ” otherwise: what a
// clear's audit image names (#3101).
// ConsequenceCleared and ConsequencePromoted are what a consequence's clear
// and promotion read as on its timeline (#3101). Neutral, as the suppression
// reason is: the timeline is read under the alarm's own scope, and the root
// is named through the alarm read, within the reader's.
const (
	ConsequenceCleared  = "cleared while a consequence of an upstream outage"
	ConsequencePromoted = "its root cleared and it is still failing: now a root of its own, told as raised"
)

const consequenceRootSQL = `case when promoted_at is null then coalesce(root_alarm_id::text, '') else '' end`

// dueConsequenceSQL selects the open consequences due for promotion at $1:
// root cleared, the raising rule's fire sustain run since, no clear pending
// on its series. promoteDue lists them; promoteOne rechecks one.
var dueConsequenceSQL = `select a.id::text from alarm a
		join alarm r on r.id = a.root_alarm_id and r.cleared_at is not null
		left join component_event_rule er on er.id = a.raised_by_rule_id
		where a.cleared_at is null and a.promoted_at is null and a.component_id is not null
		  and r.cleared_at + coalesce(er.fire_sustain, interval '0') <= $1
		  and not exists (select 1 from component_event_rule_state s where s.rule_id = a.raised_by_rule_id
			and s.component_id = a.component_id and s.instance = ` + ruleKeyInstanceSQL("a.dedup_key") + ` and s.pending = 'clear')`

// promoteDue promotes, as of now, every open consequence whose root has
// cleared and which is still failing once its raising rule's fire sustain
// has run since that clear (#3101, ADR-2895): still failing is its rule
// still firing with no clear pending on its series; a hand-raised one, which
// no rule judges again, is due at the root's clear. Each is promoted in its
// own transaction (promoteOne). The sweep calls it.
func (p *PG) promoteDue(ctx context.Context, now time.Time) error {
	rows, err := p.pool.Query(ctx, dueConsequenceSQL+` order by a.id`, now)
	if err != nil {
		return fmt.Errorf("storage: due promotions: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return fmt.Errorf("storage: due promotions: %w", err)
	}
	for _, id := range ids {
		if err := p.promoteOne(ctx, id, now); err != nil {
			slog.Warn("a consequence whose root cleared was not promoted", "facility", "rules", "alarm", id, "error", err.Error())
		}
	}
	return nil
}

// promoteOne judges one due consequence again under its series' rule lock and
// its row lock: still open, unpromoted, its root cleared. If another outage
// upstream now explains it, it is re-pointed there and stays a consequence;
// otherwise it is promoted, audited, health recomputed, and announced as
// raised through the one queue seam, as a snooze's end announces (ADR-1318).
func (p *PG) promoteOne(ctx context.Context, alarmID string, now time.Time) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin promote: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var compID, compName, dedup, root string
	var ruleID *string
	if err := tx.QueryRow(ctx, `select a.component_id::text, c.name, a.dedup_key, a.raised_by_rule_id::text, a.root_alarm_id::text
		from alarm a join component c on c.id = a.component_id where a.id = $1::uuid`, alarmID).Scan(&compID, &compName, &dedup, &ruleID, &root); err != nil {
		return fmt.Errorf("storage: read alarm %s: %w", alarmID, err)
	}
	if ruleID != nil {
		if err := lockAdvisory(ctx, tx, ruleSeriesLockKey(*ruleID, compID, ruleKeyInstance(dedup))); err != nil {
			return err
		}
	}
	// The row lock in its own statement, then the recheck in the next, so
	// the recheck reads past whatever the lock waited on (a READ COMMITTED
	// statement keeps the snapshot it began with): a clear or another
	// replica's promotion committed meanwhile is seen. The recheck repeats
	// promoteDue's whole test, sustain and no clear pending included.
	if _, err := tx.Exec(ctx, `select 1 from alarm where id = $1::uuid for no key update`, alarmID); err != nil {
		return fmt.Errorf("storage: lock alarm %s: %w", alarmID, err)
	}
	var due bool
	if err := tx.QueryRow(ctx, `select exists (`+dueConsequenceSQL+` and a.id = $2::uuid)`, now, alarmID).Scan(&due); err != nil {
		return fmt.Errorf("storage: recheck alarm %s: %w", alarmID, err)
	}
	if !due {
		return nil
	}
	other, err := rootOf(ctx, tx, compID)
	if err != nil {
		return err
	}
	if other != "" && other != alarmID {
		if _, err := tx.Exec(ctx, `update alarm set root_alarm_id = $2::uuid, updated_at = now() where id = $1::uuid`, alarmID, other); err != nil {
			return fmt.Errorf("storage: re-root alarm %s: %w", alarmID, err)
		}
		if err := p.RecomputeHealth(ctx, tx, compID); err != nil {
			return err
		}
		return tx.Commit(ctx)
	}
	var promoted time.Time
	if err := tx.QueryRow(ctx, `update alarm set promoted_at = now(), updated_at = now()
		where id = $1::uuid and cleared_at is null and promoted_at is null returning promoted_at`, alarmID).Scan(&promoted); errors.Is(err, pgx.ErrNoRows) {
		return nil
	} else if err != nil {
		return fmt.Errorf("storage: promote alarm %s: %w", alarmID, err)
	}
	if err := writeAlarmAudit(ctx, tx, "", "promote", alarmID, map[string]any{"promoted_at": nil, "root_alarm_id": root},
		map[string]any{"component": compName, "dedup_key": dedup, "promoted_at": promoted, "root_alarm_id": root, "Message": ConsequencePromoted}); err != nil {
		return err
	}
	if err := p.RecomputeHealth(ctx, tx, compID); err != nil {
		return err
	}
	if err := p.queueNotificationsTx(ctx, tx, compID, alarmID, TransitionRaised); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// markHealthDue marks components whose cause moved under a write that must
// not wait on their health locks (#3102): plain inserts, which wait on no
// one. recomputeHealthDue, on the sweep, recomputes them.
func markHealthDue(ctx context.Context, q txQuerier, ids map[string]bool) error {
	if len(ids) == 0 {
		return nil
	}
	list := make([]string, 0, len(ids))
	for id := range ids {
		list = append(list, id)
	}
	if _, err := q.Exec(ctx, `insert into health_recompute_due (component_id) select unnest($1::uuid[])`, list); err != nil {
		return fmt.Errorf("storage: mark health due: %w", err)
	}
	return nil
}

// recomputeHealthDue recomputes, each in its own transaction, the health of
// every marked component, clearing its marks there: a mark written after
// the read waits for the next sweep. A component gone since is dropped.
func (p *PG) recomputeHealthDue(ctx context.Context) error {
	rows, err := p.pool.Query(ctx, `select distinct component_id::text from health_recompute_due`)
	if err != nil {
		return fmt.Errorf("storage: read health due: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return fmt.Errorf("storage: read health due: %w", err)
	}
	for _, id := range ids {
		if err := p.recomputeOneDue(ctx, id); err != nil {
			slog.Warn("a component's health could not be recomputed; its mark stays for the next sweep", "facility", "health", "component", id, "error", err.Error())
		}
	}
	return nil
}

func (p *PG) recomputeOneDue(ctx context.Context, id string) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin health due: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `delete from health_recompute_due where component_id = $1::uuid`, id); err != nil {
		return fmt.Errorf("storage: clear health due %s: %w", id, err)
	}
	var exists bool
	if err := tx.QueryRow(ctx, `select exists (select 1 from component where id = $1::uuid)`, id).Scan(&exists); err != nil {
		return fmt.Errorf("storage: health due %s: %w", id, err)
	}
	if exists {
		if err := p.RecomputeHealth(ctx, tx, id); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}
