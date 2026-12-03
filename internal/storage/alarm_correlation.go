package storage

import (
	"context"
	"errors"
	"fmt"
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
// its notifications are written suppressed naming the root (ADR-1318's
// primitive, notificationsSuppressedBy), and the console groups it under the
// root.

// correlationEdgesSQL reads every edge reachable upward from component $1,
// over every kind; the union keeps a cycle finite.
const correlationEdgesSQL = `
	with recursive up(id) as (
		select $1::uuid
		union
		select d.upstream_id from component_dependency d join up on d.component_id = up.id
	)
	select d.component_id::text, d.upstream_id::text, d.kind, coalesce(d.port, '')
	from component_dependency d join up on d.component_id = up.id`

// correlationAlarmsSQL reads the open alarms of components $1 that may
// explain others: each with its instance's key, whether its level takes its
// component out, and its own root while that root is still open (a root
// cleared or gone passes nothing on, so the alarm stands as a root).
const correlationAlarmsSQL = `
	select a.id::text, a.component_id::text, a.dedup_key, a.raised_at, l.health_effect = 'outage',
		coalesce((select r.id::text from alarm r where r.id = a.root_alarm_id and r.cleared_at is null), '')
	from alarm a join severity_level l on l.name = a.severity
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
// component, every open alarm downstream of it (over every kind, transitively)
// that names no root yet or names one on a component downstream of it: the
// new outage may now explain the first, and flatten the second's chain. They
// are judged nearest first, so a child reads its parent's new root; each
// component's root is computed once. Row locks are taken in that order.
func adoptDependentsTx(ctx context.Context, tx pgx.Tx, componentID string) error {
	rows, err := tx.Query(ctx, `
		with recursive down(id, depth) as (
			select $1::uuid, 0
			union
			select d.component_id, down.depth + 1 from component_dependency d join down on d.upstream_id = down.id
			where down.depth < 64
		), near as (select id, min(depth) as depth from down where id <> $1::uuid group by id)
		select a.id::text, a.component_id::text, coalesce(a.root_alarm_id::text, '')
		from alarm a join near on near.id = a.component_id
		where a.cleared_at is null
		  and (a.root_alarm_id is null
		       or exists (select 1 from alarm r join down on down.id = r.component_id where r.id = a.root_alarm_id))
		order by near.depth, a.id`, componentID)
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
	}
	return nil
}

// explainsOthers reports whether an alarm can explain alarms downstream of
// its component: its level takes its component out, or it is about an
// instance (a switch's port).
func explainsOthers(ctx context.Context, q querier, alarmID string) (bool, error) {
	var ok bool
	if err := q.QueryRow(ctx, `select l.health_effect = 'outage' or (a.dedup_key like 'rule:%' and `+ruleKeyInstanceSQL("a.dedup_key")+` <> '')
		from alarm a join severity_level l on l.name = a.severity where a.id = $1::uuid`, alarmID).Scan(&ok); err != nil {
		return false, fmt.Errorf("storage: alarm %s explains others: %w", alarmID, err)
	}
	return ok, nil
}

// ConsequenceReason is the suppressed notification's reason for an alarm
// explained by root: the root's component and message, and since when.
func ConsequenceReason(rootComponent, rootMessage string, since time.Time) string {
	return fmt.Sprintf("a consequence of %s's outage (%q, open since %s): the root alarm notifies for it",
		rootComponent, rootMessage, since.UTC().Format("2006-01-02 15:04 UTC"))
}

// consequenceSuppression is the reason a transition of alarmID is written
// suppressed because the alarm is a consequence (#3100), "" when it is not:
// the alarm names a root, and the transition is its raise, or a clear of a
// raise that was never announced (one suppressed, or none written). An alarm
// whose raise did reach people always has its clear told.
func consequenceSuppression(ctx context.Context, q querier, alarmID, transition string) (string, error) {
	var comp, msg *string
	var since *time.Time
	var announced bool
	err := q.QueryRow(ctx, `select (select c.name from component c where c.id = r.component_id), r.message, r.raised_at,
			exists (select 1 from notification n where n.alarm_id = a.id and n.transition = 'raised' and n.status <> 'suppressed')
		from alarm a left join alarm r on r.id = a.root_alarm_id
		where a.id = $1::uuid and a.root_alarm_id is not null`, alarmID).Scan(&comp, &msg, &since, &announced)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("storage: consequence of alarm %s: %w", alarmID, err)
	}
	if comp == nil || msg == nil || since == nil {
		return "", nil
	}
	if transition != TransitionRaised && announced {
		return "", nil
	}
	return ConsequenceReason(*comp, *msg, *since), nil
}
