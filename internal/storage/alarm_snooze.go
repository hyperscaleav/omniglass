package storage

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Snooze (#1318, ADR-1318): a fact about an ALARM, by the
// (component, dedup_key) identity of ADR-0075, set from any row of that
// alarm and lasting until a deadline. Not a fact about one alarm row: a
// row has only two transitions, and by the time an operator sees a raised alarm its
// raise has gone out, so a snooze on that row could only ever hold back its
// clear. A flapping alarm opens a new row on every re-raise, and the
// snooze on the alarm covers each of them until the deadline.
//
// A snooze governs notifications and nothing else: it does not acknowledge,
// does not recompute health, and is not ended by a clear.

// The bound on a snooze's duration (decision 3 of #1318): anything longer is
// a maintenance window or a paused rule, not a snooze.
const (
	SnoozeMin = time.Minute
	SnoozeMax = 7 * 24 * time.Hour
)

// ErrSnoozeDuration is a duration outside the bound: a 422 naming it.
var ErrSnoozeDuration = errors.New("storage: a snooze lasts from 1m to 7d (168h)")

// snoozeTarget resolves the alarm a snooze verb was called on, inside the
// verb's transaction: its component (by the name or id the route already
// resolved in scope) and its dedup key. Every miss (a malformed id, an
// unknown component, an id on another component) is ErrAlarmNotFound, as an
// acknowledgement's is.
func snoozeTarget(ctx context.Context, tx pgx.Tx, componentName, alarmID string) (*Component, string, error) {
	if _, err := uuid.Parse(alarmID); err != nil {
		return nil, "", ErrAlarmNotFound
	}
	component, err := scopedByName(ctx, tx, componentConfig, componentName)
	if errors.Is(err, ErrComponentNotFound) {
		return nil, "", ErrAlarmNotFound
	} else if err != nil {
		return nil, "", err
	}
	var key string
	err = tx.QueryRow(ctx, `select dedup_key from alarm where id = $1 and component_id = $2::uuid`, alarmID, component.ID).Scan(&key)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, "", ErrAlarmNotFound
	}
	if err != nil {
		return nil, "", fmt.Errorf("storage: read alarm %s: %w", alarmID, err)
	}
	// Every write to one alarm's snooze serializes here, held to the end
	// of the transaction: a row lock cannot, since the first snooze of an
	// alarm has no row to lock, and two of them would both audit an empty
	// before.
	if err := lockSnooze(ctx, tx, component.ID, key); err != nil {
		return nil, "", err
	}
	return component, key, nil
}

// snoozeOwner is what a snooze is on (#3211): a component's alarm identity,
// or a system's own, by the owner's id and name.
type snoozeOwner struct{ kind, id, name string }

// col is the alarm and snooze column naming the owner.
func (o snoozeOwner) col() string {
	if o.kind == "system" {
		return "system_id"
	}
	return "component_id"
}

func componentOwner(c *Component) snoozeOwner {
	return snoozeOwner{kind: "component", id: c.ID, name: c.Name}
}

// snoozeLockKey names one alarm's snooze for the advisory lock.
func snoozeLockKey(componentID, dedupKey string) string {
	return "alarm-snooze:" + componentID + "/" + dedupKey
}

// maxSnoozeLocks is the most alarms announced at once that each take their own
// snooze lock. Each lock has a place in Postgres's one lock table, so a write
// announcing a fleet's alarms would fill it and fail every time (#3701). Past
// this it shares snoozeFleetLock instead, which every snooze verb also takes.
const maxSnoozeLocks = 1000

const snoozeFleetLock = "alarm-snoozes"

// lockSnooze takes one alarm's snooze for a verb, to the end of its
// transaction: the alarm's own lock against an announcement of few, then the
// fleet's against one of many. The fleet's comes last, so a verb holding it
// waits on nothing more and an announcement waiting for it is never waited on
// by the verb it waits for.
//
// So two snoozes anywhere take turns, for one small write each, and any snooze
// waits out an announcement of many (about 3 s for 16,000 alarms). The other
// way round, verbs sharing it and announcements alone, would make the
// announcements of an alarm storm wait on each other instead.
func lockSnooze(ctx context.Context, q txQuerier, ownerID, dedupKey string) error {
	if err := lockAdvisory(ctx, q, snoozeLockKey(ownerID, dedupKey)); err != nil {
		return err
	}
	return lockAdvisory(ctx, q, snoozeFleetLock)
}

// readAlarmTx reads one alarm in the caller's transaction, so a verb returns
// the row as its own write left it.
func readAlarmTx(ctx context.Context, q querier, o snoozeOwner, alarmID string) (*Alarm, error) {
	a, err := scanAlarm(q.QueryRow(ctx, `select `+alarmCols+` from alarm a where a.id = $1 and a.`+o.col()+` = $2::uuid`, alarmID, o.id))
	if err != nil {
		return nil, fmt.Errorf("storage: read alarm %s: %w", alarmID, err)
	}
	return a, nil
}

// SnoozeAlarm snoozes the alarm it is called on for d from
// now, setting the deadline or replacing it (shorter or longer), and audits
// the call on that alarm with the deadline before (null when none was in
// force) and after. It queues nothing: a snooze is an operator act, not an alarm
// transition. A d outside [SnoozeMin, SnoozeMax] is ErrSnoozeDuration.
func (p *PG) SnoozeAlarm(ctx context.Context, actorID, componentName, alarmID string, d time.Duration) (*Alarm, error) {
	if d < SnoozeMin || d > SnoozeMax {
		return nil, ErrSnoozeDuration
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin snooze alarm: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	component, key, err := snoozeTarget(ctx, tx, componentName, alarmID)
	if err != nil {
		return nil, err
	}
	return p.snoozeTx(ctx, tx, actorID, componentOwner(component), alarmID, key, d)
}

// snoozeTx is a snooze's body on either owner (#3211), its target resolved
// and its lock held by the caller, committing the caller's transaction.
func (p *PG) snoozeTx(ctx context.Context, tx pgx.Tx, actorID string, component snoozeOwner, alarmID, key string, d time.Duration) (*Alarm, error) {
	if err := endExpiredTx(ctx, p, tx, component, key); err != nil {
		return nil, err
	}
	// The deadline in force before, read under the alarm's snooze lock so two
	// snoozes of one alarm audit a true before each.
	var before *time.Time
	err := tx.QueryRow(ctx, `select snoozed_until from alarm_snooze
		where `+component.col()+` = $1::uuid and dedup_key = $2 for update`, component.id, key).Scan(&before)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("storage: read snooze: %w", err)
	}
	var until time.Time
	if err := tx.QueryRow(ctx, `insert into alarm_snooze (`+component.col()+`, dedup_key, snoozed_until, snoozed_by)
		values ($1::uuid, $2, now() + make_interval(secs => $3), nullif($4, '')::uuid)
		on conflict (`+component.col()+`, dedup_key) do update set snoozed_until = excluded.snoozed_until,
			snoozed_by = excluded.snoozed_by, updated_at = now()
		returning snoozed_until`, component.id, key, d.Seconds(), actorID).Scan(&until); err != nil {
		return nil, fmt.Errorf("storage: snooze alarm %s: %w", alarmID, err)
	}
	// The before image always names the deadline, null when the alarm was
	// not snoozed: an alarm's audit rows outlive it (#1339), so each says what
	// it changed on its own.
	old := map[string]any{"snoozed_until": before}
	if err := writeAuditRes(ctx, tx, actorID, "snooze", "alarm", alarmID, old,
		map[string]any{component.kind: component.name, "dedup_key": key, "snoozed_until": until}); err != nil {
		return nil, err
	}
	a, err := readAlarmTx(ctx, tx, component, alarmID)
	if err != nil {
		return nil, err
	}
	if err := p.noteAlarmChange(ctx, tx, component.kind, component.id); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit snooze alarm: %w", err)
	}
	return a, nil
}

// UnsnoozeAlarm ends the snooze on the alarm it is called on,
// early, audited on that alarm as unsnooze naming the caller, and tells
// people again about the alarm if it is still raised, exactly as the
// deadline passing would (endSnoozeTx). An alarm
// that is not snoozed is not an error: nothing changed, so nothing is
// written, and the alarm is returned as it reads.
func (p *PG) UnsnoozeAlarm(ctx context.Context, actorID, componentName, alarmID string) (*Alarm, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin unsnooze alarm: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	c, key, err := snoozeTarget(ctx, tx, componentName, alarmID)
	if err != nil {
		return nil, err
	}
	return p.unsnoozeTx(ctx, tx, actorID, componentOwner(c), alarmID, key)
}

// unsnoozeTx is an unsnooze's body on either owner (#3211).
func (p *PG) unsnoozeTx(ctx context.Context, tx pgx.Tx, actorID string, component snoozeOwner, alarmID, key string) (*Alarm, error) {
	// A snooze past its deadline that the sweep has not reached was not
	// ended by this caller: it is ended as the sweep would end it (snooze-end
	// from the platform, and the announcement it owes), and what is left to
	// unsnooze is nothing.
	if err := endExpiredTx(ctx, p, tx, component, key); err != nil {
		return nil, err
	}
	var until time.Time
	err := tx.QueryRow(ctx, `delete from alarm_snooze where `+component.col()+` = $1::uuid and dedup_key = $2
		returning snoozed_until`, component.id, key).Scan(&until)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		return nil, fmt.Errorf("storage: unsnooze alarm %s: %w", alarmID, err)
	default:
		if err := endSnoozeTx(ctx, p, tx, actorID, "unsnooze", alarmID, component, key, until); err != nil {
			return nil, err
		}
	}
	a, err := readAlarmTx(ctx, tx, component, alarmID)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit unsnooze alarm: %w", err)
	}
	return a, nil
}

// SnoozeReason is the reason a suppressed row carries (#1318): when the
// snooze on its alarm ends and who set it. The deadline is written in
// UTC, the one zone every reader of the row shares.
func SnoozeReason(until time.Time, by string) string {
	r := "the alarm is snoozed until " + until.UTC().Format("2006-01-02 15:04 UTC")
	if by != "" {
		r += " by " + by
	}
	return r
}

// alarmSnooze reads the snooze in force on an alarm, by the
// alarm's id, as the reason a row about it is suppressed: "" when the
// alarm is not snoozed. Two primary-key lookups (the alarm, then its
// dedup key's snooze), so the queue seam and the tick can afford it on every
// transition and every row.
//
// With lock (the queue seam) it first takes the alarm's snooze lock SHARED, to the end of the
// caller's transaction, against the verbs' exclusive hold: a snooze cannot
// commit between this read and the commit of the rows it judged (an inbox
// row is delivered by that commit, so no later check could catch it), and a
// transition of the alarm waits for a snooze in flight. Shared, so
// transitions never wait on each other. The verbs take nothing before the
// lock, and the fleet's after it (lockSnooze); the sweep only tries the
// alarm's, then waits for the fleet's, which no holder waits under. So no
// order of the three can deadlock.
func alarmSnooze(ctx context.Context, q txQuerier, alarmID string, lock bool) (string, error) {
	out, err := alarmSnoozes(ctx, q, []string{alarmID}, lock)
	if err != nil {
		return "", err
	}
	return out[alarmID], nil
}

// endSnoozeTx is what the end of a snooze does, by hand or at the deadline,
// in the transaction that deleted its row (#1318, ADR-1318): audit a person's
// end on auditAlarmID, the alarm :unsnooze named ("" for the sweep, whose end
// is the platform's and writes no audit row, ADR-3357), then, if an alarm of that dedup key is still open, announce
// it again as a raised transition through the one queue seam, judged against
// the rules and memberships as they stand now. The audit row goes first, so
// at one instant the timeline reads the end before the rows it caused. It is
// the one operator act that queues notifications: a snooze notifies nothing,
// and its end re-sends only a transition the platform already announced.
func endSnoozeTx(ctx context.Context, p *PG, tx pgx.Tx, actorID, verb, auditAlarmID string, component snoozeOwner, key string, until time.Time) error {
	if err := p.noteAlarmChange(ctx, tx, component.kind, component.id); err != nil {
		return err
	}
	if auditAlarmID != "" {
		if err := writeAlarmAudit(ctx, tx, actorID, verb, auditAlarmID,
			map[string]any{"snoozed_until": until}, map[string]any{component.kind: component.name, "dedup_key": key, "snoozed_until": nil}); err != nil {
			return err
		}
	}
	var open string
	err := tx.QueryRow(ctx, `select id::text from alarm where `+component.col()+` = $1::uuid and dedup_key = $2 and cleared_at is null`,
		component.id, key).Scan(&open)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("storage: read the open row of a snoozed alarm: %w", err)
	}
	return p.queueOwnerNotificationsTx(ctx, tx, alarmOwner{kind: component.kind, id: component.id}, open, TransitionRaised)
}

// endExpiredTx ends the alarm's snooze if it is past its deadline, as
// the sweep does: deleted, a still-raised alarm announced again, and no
// audit row (the platform's snooze-end has an empty actor, ADR-3357). A
// verb calls it first under the alarm's snooze lock, so a snooze whose deadline
// passed is never swallowed by a later act (an unsnooze or a re-snooze in
// the moments before the sweep reaches it) without the announcement it owes.
func endExpiredTx(ctx context.Context, p *PG, tx pgx.Tx, component snoozeOwner, key string) error {
	var until time.Time
	err := tx.QueryRow(ctx, `delete from alarm_snooze where `+component.col()+` = $1::uuid and dedup_key = $2 and snoozed_until <= now()
		returning snoozed_until`, component.id, key).Scan(&until)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("storage: end an expired snooze: %w", err)
	}
	return endSnoozeTx(ctx, p, tx, "", "snooze-end", "", component, key, until)
}

// EndExpiredSnoozes is the end-of-snooze sweep (#1318), run on the
// notifier's tick until the time primitive (#419) exists: it ends up to max
// snoozes past their deadline, each in its own transaction, taken FOR UPDATE
// SKIP LOCKED (a snooze another replica holds is skipped, not waited on) and
// deleted in the same transaction that announces a still-raised alarm
// again. The platform's snooze-end writes no audit row (ADR-3357).
// Two replicas therefore never end one snooze twice, and a restart loses
// nothing. An alarm whose snooze lock is held (a verb or a transition of it in
// flight) is skipped for the rest of the pass, so it never holds up the
// others. It reports how many it ended.
//
// The due snoozes are listed once, oldest deadline first, and each is then
// taken by its own key. Looking for the next one afresh each time read every
// due snooze to take one (#3729).
func (p *PG) EndExpiredSnoozes(ctx context.Context, max int) (int, error) {
	ended := 0
	last := dueSnooze{ownerID: uuid.Nil.String()}
	for ended < max {
		want := max - ended
		due, err := p.dueSnoozes(ctx, last, want)
		if err != nil {
			return ended, err
		}
		for _, d := range due {
			ok, err := p.endDueSnooze(ctx, d)
			if err != nil {
				return ended, err
			}
			if ok {
				ended++
			}
		}
		if len(due) < want {
			return ended, nil
		}
		last = due[len(due)-1]
	}
	return ended, nil
}

// dueSnooze is one snooze past its deadline, as the sweep lists it.
type dueSnooze struct {
	until              time.Time
	kind, ownerID, key string
}

// dueSnoozes lists up to limit snoozes past their deadline, the oldest first,
// from after the one given.
func (p *PG) dueSnoozes(ctx context.Context, after dueSnooze, limit int) ([]dueSnooze, error) {
	rows, err := p.pool.Query(ctx, `select snoozed_until, case when component_id is not null then 'component' else 'system' end,
			coalesce(component_id, system_id)::text, dedup_key
		from alarm_snooze
		where snoozed_until <= now() and (snoozed_until, coalesce(component_id, system_id), dedup_key) > ($1, $2::uuid, $3)
		order by snoozed_until, coalesce(component_id, system_id), dedup_key
		limit $4`, after.until, after.ownerID, after.key, limit)
	if err != nil {
		return nil, fmt.Errorf("storage: list expired snoozes: %w", err)
	}
	due, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (dueSnooze, error) {
		var d dueSnooze
		err := row.Scan(&d.until, &d.kind, &d.ownerID, &d.key)
		return d, err
	})
	if err != nil {
		return nil, fmt.Errorf("storage: read expired snoozes: %w", err)
	}
	return due, nil
}

// endDueSnooze ends one listed snooze in its own transaction. It reports
// false, and leaves the snooze for a later tick, when another transaction
// holds it or its alarm, or when it ended or was set again since the list.
func (p *PG) endDueSnooze(ctx context.Context, d dueSnooze) (bool, error) {
	owner := snoozeOwner{kind: d.kind, id: d.ownerID}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("storage: begin end snooze: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var held bool
	err = tx.QueryRow(ctx, `select true from alarm_snooze
		where `+owner.col()+` = $1::uuid and dedup_key = $2 and snoozed_until <= now()
		for update skip locked`, d.ownerID, d.key).Scan(&held)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("storage: take an expired snooze: %w", err)
	}
	// The alarm's snooze lock, tried and never waited on: a verb holding it may
	// be waiting on the row lock just taken, so waiting here could deadlock.
	// A held lock means a verb or a transition of this alarm is in
	// flight, and the next tick sees what it left.
	var locked bool
	if err := tx.QueryRow(ctx, `select pg_try_advisory_xact_lock(hashtextextended($1, 0))`, snoozeLockKey(d.ownerID, d.key)).Scan(&locked); err != nil {
		return false, fmt.Errorf("storage: lock an expired snooze: %w", err)
	}
	if !locked {
		return false, nil
	}
	// The fleet's is waited on: a verb of another alarm or another replica's
	// sweep holds it for a moment, and neither waits on what this holds.
	if err := lockAdvisory(ctx, tx, snoozeFleetLock); err != nil {
		return false, err
	}
	if err := endExpiredTx(ctx, p, tx, owner, d.key); err != nil {
		return false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("storage: commit end snooze: %w", err)
	}
	return true, nil
}
