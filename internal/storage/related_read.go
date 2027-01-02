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
	// RuleLabel is the rule's label as it is now, its name when it has none,
	// and empty once the rule is deleted.
	RuleLabel  string
	EventID    int64
	EventType  string
	ReceivedAt time.Time
	Message    string
	// AlarmID and Severity are set when the other event opened an alarm.
	AlarmID, Severity                          string
	ComponentID, ComponentName, ComponentLabel string
	SystemID, SystemName, SystemLabel          string
	// Hidden is an end the reader may not open: only the name and label of its
	// component or system are set.
	Hidden bool
}

// RelatedTo is the links of some alarms, by alarm id, and of some events, by
// event id.
type RelatedTo struct {
	Alarms map[string][]Related
	Events map[int64][]Related
}

// relatedSeen is the one check of who may open the other end of a link (#4198):
// a component's event within their component:read and a system's within their
// system:read. Where they may not, they are told the name and label of its
// component or system and nothing else, as a hidden cause is named (ADR-3869):
// no id, no rule, no time, no count.
func relatedSeen(component, system string, components, systems readFilter) string {
	return `(` + component + ` is not null and ` + components.Pred(component) + ` or ` + system + ` is not null and ` + systems.Pred(system) + `)`
}

// relatedOf is the links of each key in keys, an alarm or an event, whichever
// end of a link it is: column holds it where it is the event side, and reverse
// where it is the related one. For each key the newest other ends the reader may
// see are picked first, each side through its index, so a key linked to by
// thousands reads no more than it lists; then the rules that made those links.
func relatedOf(alarm, event, keys, column, reverse, seen string) string {
	newest := func(at, other string) string {
		return `(select distinct l.` + other + ` as other from correlation_link l join event o on o.id = l.` + other + `
			where l.` + at + ` = k.key and ` + seen + ` order by 1 desc limit ` + fmt.Sprint(maxRelatedShown) + `)`
	}
	return `
		select ` + alarm + ` as alarm, ` + event + ` as event, top.other, made.rule_id, made.rule_name
		from unnest(` + keys + `) k(key)
		cross join lateral (` + newest(column, "related_event_id") + ` union ` + newest(reverse, "event_id") + `
			order by other desc limit ` + fmt.Sprint(maxRelatedShown) + `) top
		cross join lateral (select distinct on (u.rule_id) u.rule_id, u.rule_name from (
			select rule_id, rule_name from correlation_link where ` + column + ` = k.key and related_event_id = top.other
			union all
			select rule_id, rule_name from correlation_link where ` + reverse + ` = k.key and event_id = top.other) u
			order by u.rule_id, u.rule_name) made`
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
	seen := relatedSeen("o.component_id", "o.system_id", components, systems)
	// A list of thousands is planned dear enough for Postgres to compile it,
	// which costs more than the read.
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return out, fmt.Errorf("storage: begin read related events: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := noJIT(ctx, tx); err != nil {
		return out, err
	}
	rows, err := tx.Query(ctx, joinReadFilters(components, systems)+`
		select h.alarm, h.event, h.rule_id::text, h.rule_name, coalesce(nullif(cr.label, ''), cr.name, ''), o.id, et.name, o.received_at, o.message,
			coalesce(a.id::text, ''), coalesce(a.severity, ''),
			coalesce(c.id::text, ''), coalesce(c.name, ''), coalesce(c.label, ''),
			coalesce(s.id::text, ''), coalesce(s.name, ''), coalesce(s.label, '')
		from (`+relatedOf("k.key::text", "0::bigint", "$1::uuid[]", "alarm_id", "related_alarm_id", seen)+`
			union all`+relatedOf("''", "k.key", "$2::bigint[]", "event_id", "related_event_id", seen)+`
		) h
		join event o on o.id = h.other
		join event_type et on et.id = o.event_type_id
		left join correlation_rule cr on cr.id = h.rule_id
		left join alarm a on a.opening_event_id = o.id and a.id = o.alarm_id
		left join component c on c.id = o.component_id
		left join system s on s.id = o.system_id
		order by h.alarm, h.event, o.received_at desc, o.id desc, h.rule_name`, args...)
	if err != nil {
		return out, fmt.Errorf("storage: read related events: %w", err)
	}
	var alarm string
	var event int64
	var r Related
	var received *time.Time
	if _, err := pgx.ForEachRow(rows, []any{&alarm, &event, &r.RuleID, &r.Rule, &r.RuleLabel, &r.EventID, &r.EventType, &received, &r.Message,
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
	if componentRead.All && systemRead.All {
		return out, nil
	}
	hidden := relatedSeen("c.id", "s.id", components, systems)
	rows, err = tx.Query(ctx, joinReadFilters(components, systems)+
		relatedHidden("k.key::text", "0::bigint", "$1::uuid[]", "alarm_id", "related_alarm_id", hidden)+`
		union all`+relatedHidden("''", "k.key", "$2::bigint[]", "event_id", "related_event_id", hidden)+`
		order by 1, 2, 3, 5, 4, 6`, args...)
	if err != nil {
		return out, fmt.Errorf("storage: read hidden related ends: %w", err)
	}
	var isSystem bool
	var name, label string
	if _, err := pgx.ForEachRow(rows, []any{&alarm, &event, &isSystem, &name, &label, new(string)}, func() error {
		x := Related{Hidden: true, ComponentName: name, ComponentLabel: label}
		if isSystem {
			x = Related{Hidden: true, SystemName: name, SystemLabel: label}
		}
		// The ends the reader may open come first, and count against the limit.
		if alarm != "" {
			if len(out.Alarms[alarm]) < maxRelatedShown {
				out.Alarms[alarm] = append(out.Alarms[alarm], x)
			}
		} else if len(out.Events[event]) < maxRelatedShown {
			out.Events[event] = append(out.Events[event], x)
		}
		return nil
	}); err != nil {
		return out, fmt.Errorf("storage: read hidden related ends: %w", err)
	}
	return out, nil
}

// relatedHidden is the components and systems at the other end of each key's
// links that the reader may not open, each once. It steps from one owner to the
// next through the index, so its cost is the number of owners, not of links.
func relatedHidden(alarm, event, keys, column, reverse, seen string) string {
	owners := func(at, owner string) string {
		return `(with recursive w(owner) as (
				(select ` + owner + ` from correlation_link where ` + at + ` = k.key order by 1 limit 1)
				union all
				select (select l.` + owner + ` from correlation_link l where l.` + at + ` = k.key and l.` + owner + ` > w.owner order by 1 limit 1) from w where w.owner is not null)
			select owner from w where owner is not null)`
	}
	return `
		select ` + alarm + ` as alarm, ` + event + ` as event, h.system, h.name, h.label, h.owner::text
		from unnest(` + keys + `) k(key)
		cross join lateral (
			select u.owner, c.id is null as system, coalesce(c.name, s.name) as name, coalesce(c.label, s.label, '') as label
			from (` + owners(column, "related_owner_id") + ` union ` + owners(reverse, "owner_id") + `) u
			left join component c on c.id = u.owner
			left join system s on s.id = u.owner
			where coalesce(c.id, s.id) is not null and not coalesce(` + seen + `, false)
			order by u.owner limit ` + fmt.Sprint(maxRelatedShown) + `) h`
}
