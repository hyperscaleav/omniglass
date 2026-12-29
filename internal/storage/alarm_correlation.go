package storage

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/hyperscaleav/omniglass/internal/correlate"
	"github.com/jackc/pgx/v5"
)

// Dependency correlation (#2895, ADR-2895, ADR-3737). An alarm on a component
// is caused by one on its upstream only where a defined cause says so
// (correlate.Causes: what the upstream's rule reads, the protocols it
// travels along, what the alarm's own rule reads), and only when it did not
// open long before it (correlate.NoticeGap). Its root_alarm_id names the root alarm, the nearest such
// upstream's, a chain flattened to one root. Any other alarm is a root.
// internal/correlate is the one chooser (#3632): storage reads a round's
// inputs in one statement and records what correlate.Decide answers. It is
// judged when the alarm opens, and again for every open alarm downstream when
// an alarm that can explain others opens, so the rule is "an outage on the
// parent when the child's alarm opens, or opened while it is open". A root
// already named is kept unless it is an alarm the new outage itself now
// explains, which flattens the chain.
//
// A caused alarm stays its own row. What it changes is who is told:
// its notifications are written suppressed with a neutral reason (ADR-1318's
// primitive, causedSuppression), and the console groups it under the
// root.

// causeRowsSQL is correlate.Causes as rows of SQL, so the read below and the
// chooser go by one list.
func causeRowsSQL() string {
	rows := make([]string, len(correlate.Causes))
	for i, c := range correlate.Causes {
		rows[i] = fmt.Sprintf("('%s', %s, %t, '%s')", c.Key, textArraySQL(c.Protocols), c.OnPort, c.Causes)
	}
	return strings.Join(rows, ", ")
}

// linkInstanceSQL is, over an alarm a and the value k.key its rule reads, the
// port a port's link alarm is about (a rule on link-state, whose instance is
// the port), "" for any other alarm: any other alarm's instance explains
// nothing, so a warning on a port's error counter never roots the device
// plugged into it.
var linkInstanceSQL = `(case when k.key = '` + PortLinkKey + `' and a.dedup_key like 'rule:%' then ` + ruleKeyInstanceSQL("a.dedup_key") + ` else '' end)`

// roundInputsSQL reads, in one statement, what the root chooser reads for a
// round's raised component alarms $1. cause is the defined causes, and
// named_rule the rules that read a value one of them names: not a rule on an
// operator's own key of the same name, which takes the shipped one's place. An
// alarm of any other rule, or raised by hand, causes nothing and nothing causes
// it. It walks as the chooser does, along the defined causes, each component
// passed with the value it would show there. With $2, each raised alarm that can cause others (its level takes its
// component out, or it is a port's link alarm, which reaches only what hangs
// off that port) walks down, and the open, unpromoted alarms below it that it
// can cause, and that name no root, or name one on a component at or below it,
// are the round's to adopt: each locked, and one another transaction holds is
// skipped, never waited on (adoption runs inside an ingest that may hold
// health locks, and waiting would invert ClearAlarm's row-then-health order).
// An alarm with no open root that opened too long ago for any of it is left
// alone: longer than correlate.NoticeGap before the oldest alarm the raise could pass
// on (earliest: the raise itself, those above it, and the roots they name).
// Then the edges above the raised and adoptable alarms' components (the union
// keeps a cycle finite; the causes of one value are merged first, so each
// component's edges are looked up once), and the open alarms a cause names on a component
// there: the value its rule reads, whether its level takes its component out,
// its port when it is a port's link alarm, and its own root while that root is
// still open and it is unpromoted (a root cleared or gone passes nothing on,
// so the alarm stands as a root), and the root it names as stored, open or
// not, with that root's component and when it opened (adoption reads them).
// The raised alarms are always among them. An edge row's first column is
// false, an alarm row's true.
var roundInputsSQL = `
	with recursive cause(key, protocols, on_port, causes) as (values ` + causeRowsSQL() + `
	), named_rule(id, key) as materialized (
		select r.id, r.sample_key from component_event_rule r
		where r.sample_lane = 'property' and r.sample_key in (select t.name from property_type_in_effect() t
			where t.namespace = 'builtin' and t.name in (select key from cause union select causes from cause))
	), mine as (
		select a.id, a.component_id, coalesce(k.key, '') as key, l.health_effect = 'outage' as outage, ` + linkInstanceSQL + ` as port
		from alarm a join severity_level l on l.name = a.severity left join named_rule k on k.id = a.raised_by_rule_id
		where a.id = any($1::uuid[]) and a.component_id is not null
	), expl as (
		select distinct m.component_id as src, m.key, m.port from mine m
		where $2 and exists (select 1 from cause c where c.key = m.key and case when c.on_port then m.port <> '' else m.outage end)
	), down(src, src_key, port, id, key, depth) as (
		select src, key, port, src, key, 0 from expl
		union
		select down.src, down.src_key, down.port, d.dependent_component_id, c.causes, down.depth + 1
		from down join cause c on c.key = down.key
		join connection_edge d on d.provider_component_id = down.id and d.protocol = any(c.protocols) and (not c.on_port or d.provider_port = down.port)
		where down.depth < 64
	), above(id, key) as (
		select src, key from expl
		union
		select d.provider_component_id, c.key from above join cause c on c.causes = above.key
		join connection_edge d on d.dependent_component_id = above.id and d.protocol = any(c.protocols)
	), earliest(at) as (
		select min(least(a.raised_at, r.raised_at)) - make_interval(secs => ` + fmt.Sprint(correlate.NoticeGap.Seconds()) + `)
		from alarm a join named_rule k on k.id = a.raised_by_rule_id left join alarm r on r.id = a.root_alarm_id
		where a.component_id in (select id from above) and a.cleared_at is null
	), adopt as (
		select a.id, a.component_id, k.key from down x
		join alarm a on a.component_id = x.id join named_rule k on k.id = a.raised_by_rule_id and k.key = x.key
		left join alarm r on r.id = a.root_alarm_id
		where x.id <> x.src and a.cleared_at is null and a.promoted_at is null and a.id <> all($1::uuid[])
		  and (a.raised_at >= (select at from earliest) or (r.id is not null and r.cleared_at is null))
		  and (r.id is null or (x.src, x.src_key, x.port, r.component_id) in (select src, src_key, port, id from down))
		for no key update of a skip locked
	), up(id, key) as (
		select component_id, key from (select component_id, key from mine union select component_id, key from adopt) s
		union
		select d.provider_component_id, c.key from up join cause c on c.causes = up.key
		join connection_edge d on d.dependent_component_id = up.id and d.protocol = any(c.protocols)
	)
	select distinct false, d.dependent_component_id::text, d.provider_component_id::text, d.protocol, coalesce(d.provider_port, ''), null::timestamptz, false, '', false, '', '', null::timestamptz, ''
	from up join (select causes, array_agg(distinct p) as protocols from cause, unnest(protocols) as p group by causes) c on c.causes = up.key
	join connection_edge d on d.dependent_component_id = up.id and d.protocol = any(c.protocols)
	union all
	select true, a.id::text, a.component_id::text, ` + linkInstanceSQL + `, '', a.raised_at, l.health_effect = 'outage',
		case when r.cleared_at is null and a.promoted_at is null then coalesce(r.id::text, '') else '' end,
		a.id in (select id from adopt), coalesce(r.id::text, ''), coalesce(r.component_id::text, ''), r.raised_at, coalesce(k.key, '')
	from alarm a join severity_level l on l.name = a.severity
	left join named_rule k on k.id = a.raised_by_rule_id left join alarm r on r.id = a.root_alarm_id
	where a.component_id in (select id from up) and a.cleared_at is null and (k.id is not null or a.id = any($1::uuid[]))`

// readRound reads a round's inputs (roundInputsSQL) as the chooser takes
// them, and each alarm's component.
func readRound(ctx context.Context, q querier, raised []string, adopt bool) (correlate.Round, map[string]string, error) {
	round := correlate.Round{Raised: raised, Adopting: adopt}
	comps := map[string]string{}
	rows, err := q.Query(ctx, roundInputsSQL, raised, adopt)
	if err != nil {
		return round, nil, fmt.Errorf("storage: the root inputs of %d alarms: %w", len(raised), err)
	}
	defer rows.Close()
	for rows.Next() {
		var isAlarm, outage, adoptable bool
		var a, b, c, d string
		var since, namedSince *time.Time
		var root, named, namedOn, key string
		if err := rows.Scan(&isAlarm, &a, &b, &c, &d, &since, &outage, &root, &adoptable, &named, &namedOn, &namedSince, &key); err != nil {
			return round, nil, fmt.Errorf("storage: the root inputs of %d alarms: %w", len(raised), err)
		}
		if !isAlarm {
			round.Edges = append(round.Edges, correlate.Edge{Dependent: a, Upstream: b, Protocol: c, Port: d})
			continue
		}
		x := correlate.Alarm{ID: a, Component: b, Key: key, Instance: c, Since: *since, Outage: outage, Root: root, Named: named, NamedOn: namedOn}
		if namedSince != nil {
			x.NamedSince = *namedSince
		}
		round.Alarms = append(round.Alarms, x)
		comps[a] = b
		if adoptable {
			round.Adopt = append(round.Adopt, a)
		}
	}
	if err := rows.Err(); err != nil {
		return round, nil, fmt.Errorf("storage: the root inputs of %d alarms: %w", len(raised), err)
	}
	return round, comps, nil
}

// rootRoundTx roots a round's raised component alarms, raised in the order
// given, together, in sets: one read (readRound), the one chooser
// (correlate.Decide, which judges them in that order), one write for the
// raised alarms' roots (an alarm already rooted or closed since is left as it
// is) and, with adopt, one for the open alarms below the raised alarms that
// explain others whose roots move. The components whose alarms it adopted
// are marked for the sweep's health recompute (markHealthDue, #3102): their
// health locks are not waited on while their alarm rows are held. It reports
// each raised alarm it rooted, to its root. A skipped (locked) alarm keeps
// its root, or none, until it is judged again (the delivery tick judges its
// queued raise; ADR-2895 point 3). One still under an alarm that got a new
// root here is marked for the sweep's check (markBelowMoved, #3741), and so is
// a moved alarm that named no open root (markMovedRoots, #4132).
func rootRoundTx(ctx context.Context, tx pgx.Tx, raised []string, adopt bool) (map[string]string, error) {
	if len(raised) == 0 {
		return nil, nil
	}
	round, comps, err := readRound(ctx, tx, raised, adopt)
	if err != nil {
		return nil, err
	}
	d := correlate.Decide(round)
	rooted := map[string]string{}
	var changed, wereRoots []string
	if len(d.Raised) > 0 {
		ids, roots := splitRoots(d.Raised)
		rows, err := tx.Query(ctx, `update alarm a set root_alarm_id = t.root, root_gone = false, updated_at = now()
			from unnest($1::uuid[], $2::uuid[]) as t(id, root)
			where a.id = t.id and a.root_alarm_id is null and a.cleared_at is null
			returning a.id::text, a.root_alarm_id::text`, ids, roots)
		if err != nil {
			return nil, fmt.Errorf("storage: root %d raised alarms: %w", len(ids), err)
		}
		for rows.Next() {
			var id, root string
			if err := rows.Scan(&id, &root); err != nil {
				rows.Close()
				return nil, err
			}
			rooted[id] = root
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("storage: root %d raised alarms: %w", len(ids), err)
		}
		// With adopt the raised alarms are new, so nothing names one yet. The
		// delivery tick asks without it, for an alarm that has been open.
		if !adopt {
			changed, _ = splitRoots(rooted)
			wereRoots = append(wereRoots, changed...)
		}
	}
	if len(d.Adopted) > 0 {
		ids, roots := splitRoots(d.Adopted)
		if _, err := tx.Exec(ctx, `update alarm a set root_alarm_id = nullif(t.root, '')::uuid,
				root_gone = case when t.root <> '' then false else a.root_gone end, updated_at = now()
			from unnest($1::uuid[], $2::text[]) as t(id, root)
			where a.id = t.id and a.cleared_at is null`, ids, roots); err != nil {
			return nil, fmt.Errorf("storage: adopt %d alarms: %w", len(ids), err)
		}
		changed = append(changed, ids...)
		for _, a := range round.Alarms {
			if _, ok := d.Adopted[a.ID]; ok && a.Root == "" {
				wereRoots = append(wereRoots, a.ID)
			}
		}
		moved := map[string]bool{}
		for _, id := range ids {
			moved[comps[id]] = true
		}
		if err := markHealthDue(ctx, tx, moved); err != nil {
			return nil, err
		}
	}
	if err := markBelowMoved(ctx, tx, changed); err != nil {
		return nil, err
	}
	if err := markMovedRoots(ctx, tx, wereRoots); err != nil {
		return nil, err
	}
	return rooted, nil
}

// markMovedRoots marks, for the sweep's root check, the components of moved,
// alarms that named no open root until this transaction put them under another
// (#4132). One whose root had cleared counts: it passes itself on as a root
// until it is promoted. An alarm opening below one at that moment may name it
// and not have committed, so markBelowMoved cannot see it. The sweep checks a
// mark a second time once every older transaction has ended, and finds it then.
// Only a component something can sit behind is marked: one that a relationship
// leads down from, by a protocol a defined cause travels along from the value
// the alarm's rule reads. It reads, and inserts marks, and waits on no one.
func markMovedRoots(ctx context.Context, tx pgx.Tx, moved []string) error {
	if len(moved) == 0 {
		return nil
	}
	if _, err := tx.Exec(ctx, `with cause(key, protocols, on_port, causes) as (values `+causeRowsSQL()+`)
		insert into alarm_root_recheck_due (component_id)
		select distinct a.component_id from unnest($1::uuid[]) as m(id) join alarm a on a.id = m.id
		join component_event_rule r on r.id = a.raised_by_rule_id
		where a.component_id is not null and exists (select 1 from connection_edge d join cause c on d.protocol = any(c.protocols)
			where d.provider_component_id = a.component_id and c.key = r.sample_key and r.sample_lane = 'property')`, moved); err != nil {
		return fmt.Errorf("storage: mark %d alarms that were roots: %w", len(moved), err)
	}
	return nil
}

// markBelowMoved marks, for the sweep's root check (recheckRoots), the
// components of the open caused alarms that still name one of moved, alarms
// this transaction gave a new root (#3741). A chain names one root, so they
// should name the new one too. They are not moved here: that would lock their
// rows. This reads them and inserts marks, and waits on no one. Call it after
// the moved alarms' roots are written, so one that moved with them is left out.
//
// Each path that gives an alarm a new root calls it, but for the sweep's own
// check: that one reads everything below what it checks and moves it together.
// A clear and a promotion need no mark: they give no alarm another root.
func markBelowMoved(ctx context.Context, tx pgx.Tx, moved []string) error {
	if len(moved) == 0 {
		return nil
	}
	if _, err := tx.Exec(ctx, `insert into alarm_root_recheck_due (component_id)
		select distinct a.component_id from unnest($1::uuid[]) as m(id) join alarm a on a.root_alarm_id = m.id
		where a.component_id is not null and a.cleared_at is null and a.promoted_at is null`, moved); err != nil {
		return fmt.Errorf("storage: mark the alarms below %d moved ones: %w", len(moved), err)
	}
	return nil
}

// splitRoots is a map of alarm to root as two parallel lists, by alarm.
func splitRoots(m map[string]string) ([]string, []string) {
	ids := make([]string, 0, len(m))
	for id := range m {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	roots := make([]string, len(ids))
	for i, id := range ids {
		roots[i] = m[id]
	}
	return ids, roots
}

// rootNow is the root the chooser names for an open component alarm now,
// whatever root it names today, "" for none. It reads; it writes nothing.
func rootNow(ctx context.Context, q querier, alarmID string) (string, error) {
	round, _, err := readRound(ctx, q, []string{alarmID}, false)
	if err != nil {
		return "", err
	}
	return correlate.Decide(round).Raised[alarmID], nil
}

// CausedSuppressed is the reason a caused alarm's notification is
// written suppressed with (#3100). It is neutral on purpose: a notification
// row is read under its own alarm's component scope, and the root may be on
// a component its reader cannot open, so the root is never denormalized into
// it. A read names the root through the alarm, under the reader's scope.
const CausedSuppressed = "caused by an upstream outage: its root alarm notifies for it"

// causedSuppression is the reason a transition of alarmID is written
// suppressed because the alarm is a caused alarm (#3100), "" when it is not:
// the alarm names a root, and the transition is its raise, or a clear of a
// raise that was never announced (every raise row suppressed, or none
// written). A raise still queued counts as announced, so its clear is
// queued too, and the delivery tick, which takes the older raise first,
// judges the clear again once the raise has settled. An alarm
// whose raise did reach people always has its clear told.
func causedSuppression(ctx context.Context, q querier, alarmID, transition string) (string, error) {
	out, err := causedSuppressions(ctx, q, []string{alarmID}, transition)
	if err != nil {
		return "", err
	}
	return out[alarmID], nil
}

// causedRootSQL, over an alarm row in an UPDATE ... RETURNING, is its
// root while it is a caused alarm (named, not promoted), ” otherwise: what a
// clear's audit image names (#3101).
// CausedCleared and CausedPromoted are what a caused alarm's clear
// and promotion read as on its timeline (#3101). Neutral, as the suppression
// reason is: the timeline is read under the alarm's own scope, and the root
// is named through the alarm read, within the reader's.
const (
	CausedCleared  = "cleared while caused by an upstream outage"
	CausedPromoted = "its root cleared and it is still failing: now a root of its own, told as raised"
)

const causedRootSQL = `case when promoted_at is null then coalesce(root_alarm_id::text, '') else '' end`

// dueCausedSQL selects the open caused alarms due for promotion at $1:
// root cleared, the raising rule's fire sustain run since, no clear pending
// on its series; or root gone (its row deleted, or the relationship that
// made it explain the alarm removed: root_gone, alarm_root_gone.sql), which
// waits on no sustain, as a system alarm's does (systemRootLostSQL). An alarm
// that never had a root has root_gone false and is never due. promoteDue
// lists them; promoteOne rechecks one.
var dueCausedSQL = `select a.id::text from alarm a
		left join alarm r on r.id = a.root_alarm_id
		left join component_event_rule er on er.id = a.raised_by_rule_id
		where a.cleared_at is null and a.promoted_at is null and a.component_id is not null
		  and ((r.cleared_at is not null and r.cleared_at + coalesce(er.fire_sustain, interval '0') <= $1)
			or (a.root_alarm_id is null and a.root_gone))
		  and not exists (select 1 from component_event_rule_state s where s.rule_id = a.raised_by_rule_id
			and s.component_id = a.component_id and s.instance = ` + ruleKeyInstanceSQL("a.dedup_key") + ` and s.pending = 'clear')`

// promoteDue promotes, as of now, every open caused alarm whose root has
// cleared and which is still failing once its raising rule's fire sustain
// has run since that clear (#3101, ADR-2895): still failing is its rule
// still firing with no clear pending on its series. Each is promoted in its
// own transaction (promoteOne). The sweep calls it.
func (p *PG) promoteDue(ctx context.Context, now time.Time) error {
	rows, err := p.pool.Query(ctx, dueCausedSQL+` order by a.id`, now)
	if err != nil {
		return fmt.Errorf("storage: due promotions: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return fmt.Errorf("storage: due promotions: %w", err)
	}
	for _, id := range ids {
		if err := p.promoteOne(ctx, id, now); err != nil {
			slog.Warn("a caused alarm whose root cleared was not promoted", "facility", "rules", "alarm", id, "error", err.Error())
		}
	}
	return nil
}

// promoteOne judges one due caused alarm again under its series' rule lock and
// its row lock: still open, unpromoted, its root cleared. If another outage
// upstream now explains it, it is re-pointed there and stays a caused alarm;
// otherwise it is promoted, audited, health recomputed, and announced as
// raised through the one queue seam, as a snooze's end announces (ADR-1318).
func (p *PG) promoteOne(ctx context.Context, alarmID string, now time.Time) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin promote: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := noJIT(ctx, tx); err != nil {
		return err
	}
	var compID, compName, dedup, root string
	var ruleID *string
	if err := tx.QueryRow(ctx, `select a.component_id::text, c.name, a.dedup_key, a.raised_by_rule_id::text, coalesce(a.root_alarm_id::text, '')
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
	if err := tx.QueryRow(ctx, `select exists (`+dueCausedSQL+` and a.id = $2::uuid)`, now, alarmID).Scan(&due); err != nil {
		return fmt.Errorf("storage: recheck alarm %s: %w", alarmID, err)
	}
	if !due {
		return nil
	}
	other, err := rootNow(ctx, tx, alarmID)
	if err != nil {
		return err
	}
	if other != "" && other != alarmID {
		if _, err := tx.Exec(ctx, `update alarm set root_alarm_id = $2::uuid, root_gone = false, updated_at = now() where id = $1::uuid`, alarmID, other); err != nil {
			return fmt.Errorf("storage: re-root alarm %s: %w", alarmID, err)
		}
		// One below it, asked before it in this sweep, may name it by now.
		if err := markBelowMoved(ctx, tx, []string{alarmID}); err != nil {
			return err
		}
		// Its root had cleared or was gone, so one opening below it now names it.
		if err := markMovedRoots(ctx, tx, []string{alarmID}); err != nil {
			return err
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
		map[string]any{"component": compName, "dedup_key": dedup, "promoted_at": promoted, "root_alarm_id": root, "Message": CausedPromoted}); err != nil {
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

// takeRootRechecksSQL takes the marks due a check and reports their
// components. A transaction that was open when a relationship went may have
// read it already and commit a quiet alarm later, so each mark is checked
// twice. The first check stamps it with the sweep's own transaction id, which
// is given out after the removal committed. The second runs once every
// transaction with a lower id has ended: it sees all they wrote, and the mark
// goes. (The stamp is not the snapshot's xmax: that is one past the newest
// finished transaction, and a newer one may still be running.) Postgres
// counts the open transactions of the whole server, so a long one anywhere
// only makes the second check later. A mark another server holds is skipped:
// that server is checking it.
const takeRootRechecksSQL = `with due as (
		select ctid as at, component_id, recheck_after is not null as last from alarm_root_recheck_due
		where recheck_after is null or recheck_after <= pg_snapshot_xmin(pg_current_snapshot())
		for update skip locked
	), gone as (
		delete from alarm_root_recheck_due m using due where m.ctid = due.at and due.last
	), kept as (
		update alarm_root_recheck_due m set recheck_after = pg_current_xact_id() from due where m.ctid = due.at and not due.last
	)
	select distinct component_id::text from due`

// recheckRoots checks again the open caused alarms below every marked
// component (alarm_root_recheck_due): one whose relationship was removed or
// changed, which the trigger on connection_edge marks (#3663), one with
// a caused alarm when the defined causes shipped, which that migration marked
// (#3737), one with an alarm under another that got a new root
// (markBelowMoved, #3741), or one whose alarm was a root and got one
// (markMovedRoots, #4132). The alarms to check are the open, unpromoted ones
// on it and on everything below it that name a still-open root. They are read
// together and decided together (correlate.Recheck): the same root, nothing
// to do; another open alarm, it moves there and stays quiet; none, its root
// is dropped, which sets root_gone, and promoteDue, next in the sweep, tells
// it once, after asking again what roots it.
//
// A switch can have thousands of alarms below it, so no alarm is locked while
// the answers are worked out: the one write at the end takes the rows that
// move, and only where the alarm still names the root it was read with. It
// waits on no row and no health lock: the components whose cause moved are
// marked for the sweep's health recompute, and one whose alarm another
// transaction holds, or changed since, is marked for another check. The
// marks go in the same transaction as the work, so a failure leaves them for
// the next sweep.
func (p *PG) recheckRoots(ctx context.Context) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin root recheck: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	marked, err := collectStrings(ctx, tx, takeRootRechecksSQL)
	if err != nil {
		return fmt.Errorf("storage: take root rechecks: %w", err)
	}
	if len(marked) == 0 {
		return nil
	}
	if err := recheckBelow(ctx, tx, marked); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// recheckBelow is recheckRoots for the marked components it took, in tx.
func recheckBelow(ctx context.Context, tx pgx.Tx, marked []string) error {
	if err := noJIT(ctx, tx); err != nil {
		return err
	}
	ids, err := collectStrings(ctx, tx, `with recursive down(id, depth) as (
			select unnest($1::uuid[]), 0
			union
			select d.dependent_component_id, down.depth + 1 from connection_edge d join down on d.provider_component_id = down.id where down.depth < 64
		)
		select a.id::text from alarm a join alarm r on r.id = a.root_alarm_id and r.cleared_at is null
		where a.component_id in (select id from down) and a.cleared_at is null and a.promoted_at is null
		order by a.id`, marked)
	if err != nil {
		return fmt.Errorf("storage: alarms to check for a root: %w", err)
	}
	if len(ids) == 0 {
		return nil
	}
	round, comps, err := readRound(ctx, tx, ids, false)
	if err != nil {
		return err
	}
	return moveRoots(ctx, tx, round, comps, correlate.Recheck(round))
}

// moveRoots writes the roots recheckRoots decided, in one statement.
func moveRoots(ctx context.Context, tx pgx.Tx, round correlate.Round, comps, move map[string]string) error {
	if len(move) == 0 {
		return nil
	}
	ids, roots := splitRoots(move)
	was := map[string]string{}
	for _, a := range round.Alarms {
		was[a.ID] = a.Root
	}
	old := make([]string, len(ids))
	for i, id := range ids {
		old[i] = was[id]
	}
	wrote, err := collectStrings(ctx, tx, `with t as (
			select * from unnest($1::uuid[], $2::uuid[], $3::text[]) as t(id, old, root)
		), mine as (
			select a.id, t.root from alarm a join t on t.id = a.id
			where a.root_alarm_id = t.old and a.cleared_at is null and a.promoted_at is null
			for no key update of a skip locked
		)
		update alarm a set root_alarm_id = nullif(mine.root, '')::uuid, root_gone = (mine.root = ''), updated_at = now()
		from mine where a.id = mine.id returning a.id::text`, ids, old, roots)
	if err != nil {
		return fmt.Errorf("storage: move %d alarms off their roots: %w", len(ids), err)
	}
	moved, done := map[string]bool{}, map[string]bool{}
	for _, id := range wrote {
		moved[comps[id]], done[id] = true, true
	}
	var again []string
	for _, id := range ids {
		if !done[id] {
			again = append(again, comps[id])
		}
	}
	if len(again) > 0 {
		if _, err := tx.Exec(ctx, `insert into alarm_root_recheck_due (component_id) select distinct unnest($1::uuid[])`, again); err != nil {
			return fmt.Errorf("storage: mark root rechecks: %w", err)
		}
	}
	return markHealthDue(ctx, tx, moved)
}

// noJIT keeps Postgres from compiling this transaction's statements. It
// prices the walk over relationships (roundInputsSQL) far above what it costs
// and, with its default on, compiles it each time: about 50 ms for a read of
// 1 ms, once for each alarm a sweep tells (#3609 asks this of every evaluator
// statement).
func noJIT(ctx context.Context, tx pgx.Tx) error {
	if _, err := tx.Exec(ctx, `set local jit = off`); err != nil {
		return fmt.Errorf("storage: turn jit off: %w", err)
	}
	return nil
}

// collectStrings runs a query of one text column and returns its rows.
func collectStrings(ctx context.Context, q querier, sql string, args ...any) ([]string, error) {
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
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
