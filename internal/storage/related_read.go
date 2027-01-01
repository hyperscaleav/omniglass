package storage

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/scope"
)

// maxRelatedShown is how many related events one alarm or event lists, the
// newest. One busy event can be linked to by any number.
const maxRelatedShown = 50

// Related is the other end of a link, as one reader may see it.
type Related struct {
	RuleID, Rule string
	EventID      int64
	EventType    string
	ReceivedAt   time.Time
	Message      string
	// AlarmID and Severity are set when the other event opened an alarm.
	AlarmID, Severity                          string
	ComponentID, ComponentName, ComponentLabel string
	SystemID, SystemName, SystemLabel          string
}

// RelatedTo is the links of some alarms, by alarm id, and of some events, by
// event id.
type RelatedTo struct {
	Alarms map[string][]Related
	Events map[int64][]Related
}

// relatedSeen is the one check of who may see the other end of a link (#4198):
// a reader sees it only where they may open it, a component's event within
// their component:read and a system's within their system:read. Where they may
// not, nothing of it is read: no name, no id, no rule, no count. The other end
// is the row o, an event.
func relatedSeen(components, systems readFilter) string {
	return `(o.component_id is not null and ` + components.Pred("o.component_id") + ` or o.system_id is not null and ` + systems.Pred("o.system_id") + `)`
}

// ListRelated reads what the alarms and events given are related to, for a
// reader with componentRead and systemRead. The caller has already admitted the
// reader to the alarms and events themselves.
func (p *PG) ListRelated(ctx context.Context, alarmIDs []string, eventIDs []int64, componentRead, systemRead scope.Set) (RelatedTo, error) {
	out := RelatedTo{Alarms: map[string][]Related{}, Events: map[int64][]Related{}}
	if len(alarmIDs) == 0 && len(eventIDs) == 0 {
		return out, nil
	}
	components := newNamedReadFilter(componentTable, componentRead, 3, "related_component")
	systems := newNamedReadFilter(systemTable, systemRead, 3+len(components.Args), "related_system")
	args := append([]any{uuidRoots(alarmIDs), eventIDs}, components.Args...)
	args = append(args, systems.Args...)
	rows, err := p.pool.Query(ctx, joinReadFilters(components, systems)+`
		select h.alarm, h.event, h.rule_id::text, h.rule_name, o.id, et.name, o.received_at, o.message,
			coalesce(a.id::text, ''), coalesce(a.severity, ''),
			coalesce(c.id::text, ''), coalesce(c.name, ''), coalesce(c.label, ''),
			coalesce(s.id::text, ''), coalesce(s.name, ''), coalesce(s.label, '')
		from (
			select distinct on (l.alarm, l.event, l.other, l.rule_id) l.*, dense_rank() over (partition by l.alarm, l.event order by l.other desc, l.rule_id) as place
			from (
				select alarm_id::text as alarm, 0::bigint as event, related_event_id as other, rule_id, rule_name from correlation_link where alarm_id = any($1::uuid[])
				union all
				select related_alarm_id::text, 0, event_id, rule_id, rule_name from correlation_link where related_alarm_id = any($1::uuid[])
				union all
				select '', event_id, related_event_id, rule_id, rule_name from correlation_link where event_id = any($2::bigint[])
				union all
				select '', related_event_id, event_id, rule_id, rule_name from correlation_link where related_event_id = any($2::bigint[])
			) l
			join event o on o.id = l.other
			where `+relatedSeen(components, systems)+`
		) h
		join event o on o.id = h.other
		join event_type et on et.id = o.event_type_id
		left join alarm a on a.opening_event_id = o.id and a.id = o.alarm_id
		left join component c on c.id = o.component_id
		left join system s on s.id = o.system_id
		where h.place <= `+fmt.Sprint(maxRelatedShown)+`
		order by h.alarm, h.event, o.received_at desc, o.id desc, h.rule_name`, args...)
	if err != nil {
		return out, fmt.Errorf("storage: read related events: %w", err)
	}
	var alarm string
	var event int64
	var r Related
	var received *time.Time
	if _, err := pgx.ForEachRow(rows, []any{&alarm, &event, &r.RuleID, &r.Rule, &r.EventID, &r.EventType, &received, &r.Message,
		&r.AlarmID, &r.Severity, &r.ComponentID, &r.ComponentName, &r.ComponentLabel, &r.SystemID, &r.SystemName, &r.SystemLabel}, func() error {
		x := r
		if received != nil {
			x.ReceivedAt = *received
		}
		if alarm != "" {
			out.Alarms[alarm] = append(out.Alarms[alarm], x)
		} else {
			out.Events[event] = append(out.Events[event], x)
		}
		return nil
	}); err != nil {
		return out, fmt.Errorf("storage: read related events: %w", err)
	}
	return out, nil
}
