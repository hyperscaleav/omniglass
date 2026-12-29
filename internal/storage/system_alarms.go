package storage

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// A system alarm (#3204, ADR-3200 amending ADR-0050) is a standard rule's
// evaluation over a system's slots together: a routing mismatch between the
// control processor and a display, no picture on the input the room's
// standard expects. It is owned by the system (alarm.owner_kind 'system'),
// names the slots it is about with the member it evaluated in each
// (alarm_slot), moves the system's health directly by its level's health
// effect, and is read by whoever may read the system, each member named only
// within the reader's component read.

// SystemAlarmSpec is a system alarm's raise input: a severity level, the
// message, the dedup key naming what it is about (one open alarm per
// (system, dedup_key)), and the slots with the member evaluated in each.
type SystemAlarmSpec struct {
	Severity string
	Message  string
	DedupKey string
	Slots    []AlarmSlot
	// StandardRuleID is the standard rule that raised it (#3205), nil when
	// none did.
	StandardRuleID *string
	// RootAlarmID is the open alarm that explains it (#3209), "" for none, when
	// the caller knows it. A rule's raise sets ask instead, and its root is
	// chosen once its event is written (#4196).
	RootAlarmID string
	ask         *rootAsk
	// OpensAt is the newest input change its rule read (#3656), nil for
	// now: it opens then, never before its root nor the system's last
	// alarm change (systemAlarmOpensSQL).
	OpensAt *time.Time
	// ManagedBy are the managing components behind the values its rule read
	// (#3633); the alarm keeps a copy of its firing's.
	ManagedBy []string
}

// Clear reasons a system alarm carries in its audit image (#3207): resolved
// when its rule's clear held, replaced when a member it named left its slot
// (the old member's alarm is not the new one's), and rule when its rule was
// disabled, deleted or changed.
const (
	ClearReasonResolved = "resolved"
	ClearReasonReplaced = "replaced"
	ClearReasonRule     = "rule"
	// ClearReasonAlternate clears a slot member's alarm whose slot's alternate
	// stopped being the one its choice takes (#3656).
	ClearReasonAlternate = "alternate"
)

// raiseSystemAlarmTx raises an alarm on a system inside the caller's
// transaction, through the same guarded conditional insert a component's
// raise uses (ADR-0075): a raise landing on an open alarm of the same
// (system, dedup_key) returns it and writes nothing. A new alarm writes its
// slots, the event that opens it (opening, #4196), its root, an audit row, the
// system's health chain and its notifications.
func (p *PG) raiseSystemAlarmTx(ctx context.Context, tx pgx.Tx, actorID string, sys ownerRef, spec SystemAlarmSpec, opening alarmOpening) (*Alarm, bool, error) {
	if spec.DedupKey == "" {
		return nil, false, fmt.Errorf("%w: a system alarm needs a dedup key", ErrAlarmInvalid)
	}
	var id string
	var eventID int64
	err := tx.QueryRow(ctx, `
		insert into alarm (owner_kind, system_id, severity, message, dedup_key, system_event_rule_id, raised_at, upstream_component_ids, opening_event_id)
		select 'system', t.s, $2, $3, $4, $5::uuid, `+systemAlarmOpensSQL+`, $7::uuid[], coalesce(nullif($8::bigint, 0), `+nextEventIDSQL+`)
		from (select $1::uuid as s, $6::timestamptz as at) t
		on conflict (system_id, dedup_key) where cleared_at is null and system_id is not null do nothing
		returning id, opening_event_id`, sys.ID, spec.Severity, spec.Message, spec.DedupKey, spec.StandardRuleID, spec.OpensAt, managerArray(spec.ManagedBy), opening.eventID).Scan(&id, &eventID)
	if errors.Is(err, pgx.ErrNoRows) {
		existing, gerr := scanAlarm(tx.QueryRow(ctx, `select `+alarmCols+` from alarm a
			where a.system_id = $1::uuid and a.dedup_key = $2 and a.cleared_at is null`, sys.ID, spec.DedupKey))
		if gerr != nil {
			return nil, false, fmt.Errorf("storage: read existing open alarm on system %s: %w", sys.ID, gerr)
		}
		return existing, false, nil
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23503" && pgErr.ConstraintName == "alarm_severity_fkey" {
		return nil, false, ErrAlarmSeverity
	}
	if err != nil {
		return nil, false, fmt.Errorf("storage: insert alarm on system %s: %w", sys.ID, err)
	}
	if len(spec.Slots) > 0 {
		sa, sn, sc, sk := alarmSlotArgs(id, spec.Slots)
		if _, err := tx.Exec(ctx, insertAlarmSlotsSQL, sa, sn, sc, sk); err != nil {
			return nil, false, fmt.Errorf("storage: name the slots of alarm %s: %w", id, err)
		}
	}
	if opening.write != nil {
		if err := opening.write(id, eventID); err != nil {
			return nil, false, err
		}
	}
	root := spec.RootAlarmID
	if spec.ask != nil {
		roots, err := systemAlarmRoots(ctx, tx, []rootAsk{*spec.ask}, []string{id})
		if err != nil {
			return nil, false, err
		}
		root = roots[0]
	}
	if err := rootOpenedSystemAlarms(ctx, tx, []string{id}, []string{root}); err != nil {
		return nil, false, err
	}
	a, err := scanAlarm(tx.QueryRow(ctx, `select `+alarmCols+` from alarm a where a.id = $1::uuid`, id))
	if err != nil {
		return nil, false, fmt.Errorf("storage: read raised system alarm %s: %w", id, err)
	}
	a.Slots = append([]AlarmSlot(nil), spec.Slots...)
	if err := writeAlarmAudit(ctx, tx, actorID, "create", a.ID, nil, a); err != nil {
		return nil, false, err
	}
	if err := p.recomputeChain(ctx, tx, nil, []ownerRef{sys}, nil); err != nil {
		return nil, false, err
	}
	if err := p.queueSystemNotificationsTx(ctx, tx, sys.ID, a.ID, TransitionRaised); err != nil {
		return nil, false, err
	}
	return a, true, nil
}

// clearSystemAlarmTx clears one open system alarm inside the caller's
// transaction, with the reason its audit image carries, then recomputes the
// system's health and queues its clear's notifications. An alarm already
// cleared is no error: nothing is written and false is returned.
func (p *PG) clearSystemAlarmTx(ctx context.Context, tx pgx.Tx, actorID string, sys ownerRef, alarmID, reason, message string) (bool, error) {
	var cleared time.Time
	var dedupKey, root string
	err := tx.QueryRow(ctx, `
		update alarm set cleared_at = now(), updated_at = now(), cleared_reason = nullif($3, '')
		where id = $1::uuid and system_id = $2::uuid and cleared_at is null
		returning cleared_at, dedup_key, `+causedRootSQL, alarmID, sys.ID, reason).Scan(&cleared, &dedupKey, &root)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("storage: clear system alarm %s: %w", alarmID, err)
	}
	image := map[string]any{"system": sys.ID, "dedup_key": dedupKey, "cleared_at": cleared}
	if reason != "" {
		image["reason"], image["Message"] = reason, message
	}
	if root != "" {
		image["root_alarm_id"] = root
	}
	if err := writeAlarmAudit(ctx, tx, actorID, "update", alarmID, map[string]any{"cleared_at": nil}, image); err != nil {
		return false, err
	}
	if err := p.recomputeChain(ctx, tx, nil, []ownerRef{sys}, nil); err != nil {
		return false, err
	}
	return true, p.queueSystemNotificationsTx(ctx, tx, sys.ID, alarmID, TransitionCleared)
}

// attachAlarmSlots fills each system alarm's Slots in one read, naming a
// member only where compRead admits it (#3040's rule): a reader with the
// system but not the member sees the slot, never the component. A child
// system in a slot (#3657) is named only where sysRead admits it.
func (p *PG) attachAlarmSlots(ctx context.Context, q querier, alarms []Alarm, compRead, sysRead scope.Set) error {
	var ids []string
	for _, a := range alarms {
		if a.OwnerKind == "system" {
			ids = append(ids, a.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	cf := newReadFilter(componentTable, compRead, 2)
	sf := newNamedReadFilter(systemTable, sysRead, 2+len(cf.Args), "sysvis")
	var ctes []string
	for _, c := range []string{cf.cte, sf.cte} {
		if c != "" {
			ctes = append(ctes, c)
		}
	}
	with := ""
	if len(ctes) > 0 {
		with = "with recursive " + strings.Join(ctes, ", ") + " "
	}
	args := append(append([]any{ids}, cf.Args...), sf.Args...)
	rows, err := q.Query(ctx, with+`
		select s.alarm_id::text, s.slot_name,
			coalesce(case when c.id is not null and `+cf.Pred("c.id")+` then c.id::text end, ''),
			coalesce(case when c.id is not null and (p.kind = 'service' or `+cf.Pred("c.id")+`) then c.name end, ''),
			coalesce(case when c.id is not null and (p.kind = 'service' or `+cf.Pred("c.id")+`) then c.label end, ''),
			coalesce(case when cs.id is not null and `+sf.Pred("cs.id")+` then cs.id::text end, ''),
			coalesce(case when cs.id is not null and `+sf.Pred("cs.id")+` then cs.name end, ''),
			coalesce(case when cs.id is not null and `+sf.Pred("cs.id")+` then cs.label end, '')
		from alarm_slot s left join component c on c.id = s.component_id
		left join product p on p.id = c.product_id
		left join system cs on cs.id = s.child_system_id
		where s.alarm_id = any($1::uuid[])
		  -- a member in no slot, deleted since, leaves nothing to name
		  and (s.slot_name <> '' or coalesce(s.component_id, s.child_system_id) is not null)
		order by s.alarm_id, s.slot_name, s.id`, args...)
	if err != nil {
		return fmt.Errorf("storage: read alarm slots: %w", err)
	}
	defer rows.Close()
	by := map[string][]AlarmSlot{}
	for rows.Next() {
		var id string
		var s AlarmSlot
		if err := rows.Scan(&id, &s.Slot, &s.ComponentID, &s.ComponentName, &s.ComponentLabel, &s.ChildSystemID, &s.ChildSystemName, &s.ChildLabel); err != nil {
			return fmt.Errorf("storage: scan alarm slot: %w", err)
		}
		by[id] = append(by[id], s)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for i := range alarms {
		if alarms[i].OwnerKind == "system" {
			alarms[i].Slots = by[alarms[i].ID]
			if alarms[i].Slots == nil {
				alarms[i].Slots = []AlarmSlot{}
			}
		}
	}
	return nil
}

// openSystemAlarms is a system's open alarms, newest first, their slots named
// within compRead: what the system's health report shows beside its slots.
func (p *PG) openSystemAlarms(ctx context.Context, q txQuerier, systemID string, compRead, sysRead scope.Set) ([]Alarm, error) {
	rows, err := q.Query(ctx, `select `+alarmCols+` from alarm a
		where a.system_id = $1::uuid and a.cleared_at is null
		order by a.raised_at desc, a.id desc`, systemID)
	if err != nil {
		return nil, fmt.Errorf("storage: open system alarms %s: %w", systemID, err)
	}
	out := []Alarm{}
	for rows.Next() {
		a, err := scanAlarm(rows)
		if err != nil {
			rows.Close()
			return nil, fmt.Errorf("storage: scan system alarm: %w", err)
		}
		out = append(out, *a)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, p.attachAlarmSlots(ctx, q, out, compRead, sysRead)
}

// AcknowledgeSystemAlarm records that a human has seen a system's own alarm
// (#3204, Fred's ruling on #3200), as AcknowledgeAlarm does a component's:
// idempotent, audited, health untouched. systemID is already resolved in the
// caller's read and action scopes; an id naming no alarm of that system is
// ErrAlarmNotFound.
func (p *PG) AcknowledgeSystemAlarm(ctx context.Context, actorID, systemID, alarmID string) (*Alarm, error) {
	if _, err := uuid.Parse(alarmID); err != nil {
		return nil, ErrAlarmNotFound
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin acknowledge system alarm: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	acked, err := scanAlarm(tx.QueryRow(ctx, `
		update alarm a set acknowledged_at = now(), acknowledged_by = nullif($3, '')::uuid, updated_at = now()
		where a.id = $1 and a.system_id = $2::uuid and a.acknowledged_at is null
		returning `+alarmCols, alarmID, systemID, actorID))
	if errors.Is(err, pgx.ErrNoRows) {
		existing, gerr := scanAlarm(tx.QueryRow(ctx, `select `+alarmCols+` from alarm a where a.id = $1 and a.system_id = $2::uuid`, alarmID, systemID))
		if errors.Is(gerr, pgx.ErrNoRows) {
			return nil, ErrAlarmNotFound
		}
		if gerr != nil {
			return nil, fmt.Errorf("storage: read acknowledged alarm %s: %w", alarmID, gerr)
		}
		return existing, p.attachAlarmSlots(ctx, tx, []Alarm{*existing}, scope.Set{}, scope.Set{})
	}
	if err != nil {
		return nil, fmt.Errorf("storage: acknowledge system alarm %s: %w", alarmID, err)
	}
	if err := writeAuditRes(ctx, tx, actorID, "acknowledge", "alarm", alarmID, map[string]any{"acknowledged_at": nil},
		map[string]any{"system": acked.SystemName, "dedup_key": acked.DedupKey, "acknowledged_at": acked.AcknowledgedAt}); err != nil {
		return nil, err
	}
	if err := p.attachAlarmSlots(ctx, tx, []Alarm{*acked}, scope.Set{}, scope.Set{}); err != nil {
		return nil, err
	}
	if err := p.noteAlarmChange(ctx, tx, "system", systemID); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit acknowledge system alarm: %w", err)
	}
	return acked, nil
}

// SnoozeSystemAlarm snoozes a system's own alarm on its identity
// (system, dedup_key) for d (#3211), as SnoozeAlarm does a component's.
// systemID is resolved in the caller's scopes.
func (p *PG) SnoozeSystemAlarm(ctx context.Context, actorID, systemID, alarmID string, d time.Duration) (*Alarm, error) {
	if d < SnoozeMin || d > SnoozeMax {
		return nil, ErrSnoozeDuration
	}
	tx, o, key, err := p.systemSnoozeTarget(ctx, systemID, alarmID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	return p.snoozeTx(ctx, tx, actorID, o, alarmID, key, d)
}

// UnsnoozeSystemAlarm ends a system alarm's snooze early, announcing a
// still-raised alarm again (#3211).
func (p *PG) UnsnoozeSystemAlarm(ctx context.Context, actorID, systemID, alarmID string) (*Alarm, error) {
	tx, o, key, err := p.systemSnoozeTarget(ctx, systemID, alarmID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	return p.unsnoozeTx(ctx, tx, actorID, o, alarmID, key)
}

// systemSnoozeTarget opens the snooze verb's transaction on a system's own
// alarm: its key read, its snooze lock held.
func (p *PG) systemSnoozeTarget(ctx context.Context, systemID, alarmID string) (pgx.Tx, snoozeOwner, string, error) {
	if _, err := uuid.Parse(alarmID); err != nil {
		return nil, snoozeOwner{}, "", ErrAlarmNotFound
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, snoozeOwner{}, "", fmt.Errorf("storage: begin snooze system alarm: %w", err)
	}
	o := snoozeOwner{kind: "system", id: systemID}
	var key string
	err = tx.QueryRow(ctx, `select a.dedup_key, s.name from alarm a join system s on s.id = a.system_id
		where a.id = $1 and a.system_id = $2::uuid`, alarmID, systemID).Scan(&key, &o.name)
	if errors.Is(err, pgx.ErrNoRows) {
		_ = tx.Rollback(ctx)
		return nil, snoozeOwner{}, "", ErrAlarmNotFound
	}
	if err != nil {
		_ = tx.Rollback(ctx)
		return nil, snoozeOwner{}, "", fmt.Errorf("storage: read system alarm %s: %w", alarmID, err)
	}
	if err := lockSnooze(ctx, tx, systemID, key); err != nil {
		_ = tx.Rollback(ctx)
		return nil, snoozeOwner{}, "", err
	}
	return tx, o, key, nil
}
