package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

// Every alarm has an event (#4196, ADR-4196). A rule's alarm is opened by the
// rule's fire event, a person's by alarm-raised, and the alarm names it in
// opening_event_id. One save writes, in this order, the alarm, its event, its
// cause and its notifications, so whatever chooses a cause can read the event.
//
// The event names its alarm and the alarm names its event, so one id is drawn
// before either row is written (nextEventIDSQL): the alarm goes in naming an
// event that is not there yet, and the key, checked at the commit, holds it to
// be written. The rows cost one insert each and no update.

// nextEventIDSQL draws an event's id ahead of its row.
const nextEventIDSQL = `nextval(pg_get_serial_sequence('event', 'id'))`

// genericFireEvent is the fire event of a rule with no type of its own, and of
// one whose own type the writer ruling refuses but whose alarm opens anyway.
const genericFireEvent = "rule-fired"

// handAlarmSource is the source of the events a person's raise and clear write,
// which tells them from a command's: both are caused.
const handAlarmSource = "operator"

// alarmOpening is the event that opens an alarm. Every raise takes one.
type alarmOpening struct {
	// eventID is the event's id, 0 to draw one with the alarm.
	eventID int64
	// write writes the event for the alarm just inserted; nil when the event is
	// already there (a severity turned on for a rule that already fired).
	write func(alarmID string, eventID int64) error
	// at is when the event happened, for an alarm opened later than it; nil when
	// the alarm opens with its event.
	at *time.Time
}

// eventMark is an event's own id and time, for one written with a drawn id or
// for a moment already past. Zero values draw an id and stamp now.
type eventMark struct {
	id int64
	at time.Time
}

// handOpening is a person's raise on a component: the alarm-raised event.
func handOpening(ctx context.Context, tx pgx.Tx, actorID, componentID, message string) alarmOpening {
	return alarmOpening{write: func(alarmID string, eventID int64) error {
		return writeHandAlarmEvent(ctx, tx, writerclass.AlarmRaised, actorID, componentID, alarmID, message, eventID)
	}}
}

// writeHandAlarmEvent records a person raising or clearing an alarm (key is
// alarm-raised or alarm-cleared) on its component's timeline. The person is
// named in the message and in the by attribute, by the name the audit log would
// keep, so the event reads the same after the account is gone. The type is the
// platform's own row: an operator's type of the same name, from before the name
// was reserved, is not it.
func writeHandAlarmEvent(ctx context.Context, tx pgx.Tx, key, actorID, componentID, alarmID, message string, eventID int64) error {
	if err := admitWrites(ctx, tx, writeEvent, gatewayWriter(writerclass.HandAlarm), []keyedWrite{{key: key}}); err != nil {
		return err
	}
	did := "raised"
	if key == writerclass.AlarmCleared {
		did = "cleared"
	}
	if _, err := tx.Exec(ctx, `insert into event (id, owner_kind, component_id, event_type_id, instance, origin, message, attributes, provenance, source, alarm_id)
		overriding system value
		select coalesce(nullif($1::bigint, 0), `+nextEventIDSQL+`), 'component', $2::uuid,
			(select id from event_type where namespace = 'builtin' and name = $3), '', 'caused',
			coalesce(who.name, 'Someone') || ' ' || $4::text || ' an alarm' || case when $5::text = '' then '' else ': ' || $5::text end,
			jsonb_strip_nulls(jsonb_build_object('by', who.name)), 'declared', $6, $7::uuid
		from (select `+userIdentSQL("nullif($8::text, '')::uuid")+` as name) who`,
		eventID, componentID, key, did, message, handAlarmSource, alarmID, actorID); err != nil {
		return fmt.Errorf("storage: write the %s event of alarm %s: %w", key, alarmID, err)
	}
	return nil
}

// firingEvent is the event a component rule wrote when it fired on a component
// and instance, and when it fired, for an alarm opened later on the same
// firing: the one the firing kept, else, for a firing from before firings kept it (#4196) or by an older
// replica, the rule's newest event there at the time it fired. A firing that never had one (the
// upgrade that began recording firings made some from open alarms) is given its
// fire event now, at the time it fired, so nothing is written twice and no alarm
// goes without. It is 0 when the rule holds no firing there: the edit that turned
// the severity on may have ended it.
func firingEvent(ctx context.Context, tx pgx.Tx, r EventRule, comp *Component, instance string) (int64, time.Time, error) {
	var kept, found *int64
	var since time.Time
	if err := tx.QueryRow(ctx, `select f.fire_event_id, f.since, coalesce(
			(select e.id from event e where e.id = f.fire_event_id),
			(select e.id from event e where e.component_id = f.component_id and e.ts = f.since and e.derived_by_rule_id = f.rule_id and e.instance = f.instance
				order by e.id desc limit 1))
		from component_event_rule_firing f where f.rule_id = $1::uuid and f.component_id = $2::uuid and f.instance = $3`,
		r.ID, comp.ID, instance).Scan(&kept, &since, &found); errors.Is(err, pgx.ErrNoRows) {
		return 0, since, nil
	} else if err != nil {
		return 0, since, fmt.Errorf("storage: read the event rule %s wrote when it fired on %s: %w", r.Name, comp.Name, err)
	}
	if found != nil && kept != nil && *found == *kept {
		return *found, since, nil
	}
	var id int64
	if found != nil {
		id = *found
	} else {
		var err error
		if id, err = drawEventID(ctx, tx); err != nil {
			return 0, since, err
		}
		if err := orGenericFire(r.FireEventType, func(typ string) error {
			return writeRuleEvent(ctx, tx, r, typ, comp, instance, "", transitionSample{}, clearCause{}, eventMark{id, since})
		}); err != nil {
			return 0, since, err
		}
	}
	if _, err := tx.Exec(ctx, `update component_event_rule_firing set fire_event_id = $4
		where rule_id = $1::uuid and component_id = $2::uuid and instance = $3`, r.ID, comp.ID, instance, id); err != nil {
		return 0, since, fmt.Errorf("storage: record the event rule %s wrote when it fired on %s: %w", r.Name, comp.Name, err)
	}
	return id, since, nil
}

// systemFiringEvent is firingEvent for a system rule. A system rule's event
// names its rule and its members but not the firing's identity, so one looked up
// by its time is the rule's event naming the identity's members. A firing given its event now has a start, so
// its end writes a clear event like any other's (from_alarm off).
func systemFiringEvent(ctx context.Context, tx pgx.Tx, r *SystemEventRule, systemID, identity string) (int64, error) {
	var kept, found *int64
	var since time.Time
	var slots, members []string
	for _, s := range identitySlots(identity) {
		slots, members = append(slots, s.Slot), append(members, s.member())
	}
	if err := tx.QueryRow(ctx, `select f.fire_event_id, f.since, coalesce(
			(select e.id from event e where e.id = f.fire_event_id),
			(select e.id from event e
				where e.system_id = f.system_id and e.ts = f.since and e.attributes ->> 'rule_id' = f.rule_id::text
				order by coalesce(e.attributes -> 'slots', '{}') @> (
						select coalesce(jsonb_object_agg(m.slot, coalesce(c.name, s.name)), '{}') from unnest($4::text[], $5::text[]) as m(slot, id)
						left join component c on c.id = m.id::uuid left join system s on s.id = m.id::uuid) desc,
					e.event_type_id = (select r.fire_event_type_id from system_event_rule r where r.id = f.rule_id) desc, e.id desc limit 1))
		from system_event_rule_firing f where f.rule_id = $1::uuid and f.system_id = $2::uuid and f.identity = $3`,
		r.ID, systemID, identity, textArray(slots), textArray(members)).Scan(&kept, &since, &found); errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	} else if err != nil {
		return 0, fmt.Errorf("storage: read the event rule %s wrote when it fired on system %s: %w", r.Name, systemID, err)
	}
	if found != nil && kept != nil && *found == *kept {
		return *found, nil
	}
	var id int64
	if found != nil {
		id = *found
	} else {
		var err error
		if id, err = drawEventID(ctx, tx); err != nil {
			return 0, err
		}
		if err := orGenericFire(r.FireEventType, func(typ string) error {
			return writeSystemRuleEvent(ctx, tx, r, typ, systemID, "", nil, "", eventMark{id, since})
		}); err != nil {
			return 0, err
		}
	}
	if _, err := tx.Exec(ctx, `update system_event_rule_firing set fire_event_id = $4, from_alarm = false
		where rule_id = $1::uuid and system_id = $2::uuid and identity = $3`, r.ID, systemID, identity, id); err != nil {
		return 0, fmt.Errorf("storage: record the event rule %s wrote when it fired on system %s: %w", r.Name, systemID, err)
	}
	return id, nil
}

// textArray is s, never nil: a nil slice binds as null, which unnests to
// nothing but compares as unknown.
func textArray(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func drawEventID(ctx context.Context, tx pgx.Tx) (int64, error) {
	var id int64
	if err := tx.QueryRow(ctx, `select `+nextEventIDSQL).Scan(&id); err != nil {
		return 0, fmt.Errorf("storage: draw an event id: %w", err)
	}
	return id, nil
}

// orGenericFire writes a rule's fire event as typ, or as rule-fired when the
// writer ruling refuses typ: an alarm that opens has an event all the same.
func orGenericFire(typ string, write func(typ string) error) error {
	err := write(typ)
	if errors.Is(err, ErrKeyWriterRefused) {
		return write(genericFireEvent)
	}
	return err
}

// handRaised reports whether a person raised an alarm, by what its row keeps: no
// rule, and a dedup key outside the rules' own (RaiseAlarm refuses one in it),
// so an alarm whose rule was deleted is still the rule's.
func handRaised(ruleID *string, dedupKey string) bool {
	return ruleID == nil && !strings.HasPrefix(dedupKey, "rule:")
}

// ruleEventAttrs is what a component rule's event says of its rule.
func ruleEventAttrs(rule, sampleKey string) ([]byte, error) {
	return json.Marshal(map[string]any{"rule": rule, "key": sampleKey})
}
