package storage

import (
	"context"
	"fmt"
	"slices"
	"strings"
)

// Who hears about a caused alarm (#3100, #4510). Its cause notifies for it,
// so it is held back from whoever can open the cause and from every target
// that is not a person. A person who cannot open the cause is told about their
// own component or system instead, with the cause's name as plain text and
// nothing else of it (ADR-3633). "Can open" is the cause's owner read on its
// own tier, checked as the recipients of any alarm are (accessMany).

// causeFact is the fact a row told past its cause carries: the cause's name.
// It marks the row for the delivery tick and for the all-clear, which count
// such a row as a message to that one person, not as the alarm announced.
const causeFact = "Cause"

// causeLine is what such a row's message ends with.
func causeLine(cause string) string { return "\n\nCaused by " + cause + "." }

// causedAlarm is what deciding one alarm's rows takes.
type causedAlarm struct {
	// caused is false for an alarm promoted out of being one.
	caused bool
	// The root's owner, its tier and name; all empty when the root was
	// deleted or stopped explaining the alarm, so nothing is left to open.
	causeKind, causeID, cause string
	// announced is whether a raise reached anyone other than a person told
	// past the cause: what a target that is not a person heard.
	announced bool
	// heard is the people a raise of this alarm was written to.
	heard []string
}

// causedRows is, in one statement whatever their number, each of alarmIDs that
// is caused or was, by id; any other alarm is absent. An alarm whose root was
// deleted, or stopped explaining it, is still caused until it is promoted
// (dueCausedSQL, dueSystemCausedSQL).
func causedRows(ctx context.Context, q querier, alarmIDs []string) (map[string]*causedAlarm, error) {
	out := map[string]*causedAlarm{}
	if len(alarmIDs) == 0 {
		return out, nil
	}
	rows, err := q.Query(ctx, `
		select a.id::text, a.promoted_at is null,
			case when r.component_id is not null then 'component' when r.system_id is not null then 'system' else '' end,
			coalesce(r.component_id::text, r.system_id::text, ''), coalesce(c.name, s.name, ''),
			exists (select 1 from notification n where n.alarm_id = a.id and n.transition = 'raised'
				and n.status <> 'suppressed' and not n.facts ? $2),
			coalesce((select array_agg(distinct n.recipient_user_id::text) from notification n where n.alarm_id = a.id
				and n.transition = 'raised' and n.status in ('queued', 'sent') and n.recipient_user_id is not null), '{}')
		from alarm a
		left join alarm r on r.id = a.root_alarm_id
		left join component c on c.id = r.component_id
		left join system s on s.id = r.system_id
		where a.id = any($1::uuid[]) and (a.root_alarm_id is not null or a.root_gone)`, alarmIDs, causeFact)
	if err != nil {
		return nil, fmt.Errorf("storage: caused alarms among %d alarms: %w", len(alarmIDs), err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var c causedAlarm
		if err := rows.Scan(&id, &c.caused, &c.causeKind, &c.causeID, &c.cause, &c.announced, &c.heard); err != nil {
			return nil, fmt.Errorf("storage: caused alarms: %w", err)
		}
		out[id] = &c
	}
	return out, rows.Err()
}

// causedVerdict is what becomes of one row of a caused alarm that would
// otherwise be sent: held back with CausedSuppressed, or sent, naming the
// cause in by when it is sent only because the person cannot open it. person
// is "" for a target that is not one.
func causedVerdict(c *causedAlarm, transition, person string, canOpen bool) (suppress bool, by string) {
	switch {
	case person == "" && transition == TransitionRaised:
		return true, ""
	case person == "":
		// A clear is told when its raise was.
		return !c.announced, ""
	case transition != TransitionRaised:
		// The all-clear goes to whoever got the first message.
		return !slices.Contains(c.heard, person), ""
	case c.cause != "" && !canOpen:
		return false, c.cause
	}
	return true, ""
}

// causeOpeners is which of userIDs can open each caused alarm's cause, by
// cause owner id: one read of their grants and one of the causes' places for
// each tier a cause is on, at any number of people and alarms.
func causeOpeners(ctx context.Context, q querier, caused map[string]*causedAlarm, userIDs []string) (map[string]map[string]bool, error) {
	owners := map[string][]string{}
	for _, c := range caused {
		if c.caused && c.causeID != "" && !slices.Contains(owners[c.causeKind], c.causeID) {
			owners[c.causeKind] = append(owners[c.causeKind], c.causeID)
		}
	}
	out := map[string]map[string]bool{}
	if len(userIDs) == 0 {
		return out, nil
	}
	for kind, ids := range owners {
		a, err := accessMany(ctx, q, kind, ids, userIDs)
		if err != nil {
			return nil, err
		}
		for _, id := range ids {
			out[id] = a.readers(id, userIDs)
		}
	}
	return out, nil
}

// decideQueuedRow is causedVerdict for a row already queued, as the delivery
// tick sends it: the reason it is suppressed, or "" with the cause to name
// (in by) on a raise sent only because its person cannot open the cause.
func decideQueuedRow(ctx context.Context, q querier, alarmID, transition string, recipientID *string) (reason, by string, err error) {
	caused, err := causedRows(ctx, q, []string{alarmID})
	if err != nil {
		return "", "", err
	}
	c := caused[alarmID]
	if c == nil || !c.caused {
		return "", "", nil
	}
	person := ""
	var openers map[string]map[string]bool
	if recipientID != nil {
		person = *recipientID
		if openers, err = causeOpeners(ctx, q, caused, []string{person}); err != nil {
			return "", "", err
		}
	}
	suppress, by := causedVerdict(c, transition, person, openers[c.causeID][person])
	if suppress {
		return CausedSuppressed, "", nil
	}
	return "", by, nil
}

// withCause rewrites a message queued naming the cause was (or none, "") so it
// names cause.
func withCause(text, was, cause string) string {
	if was != "" {
		text = strings.TrimSuffix(text, causeLine(was))
	}
	return text + causeLine(cause)
}
