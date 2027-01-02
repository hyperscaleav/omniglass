package storage

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/hyperscaleav/omniglass/internal/health"
	"github.com/hyperscaleav/omniglass/internal/rules"
)

// A system as its event rules read it (#3205, #3253, #3655, #3696): each slot
// of its standard and each it declares itself, with its members, and the
// members in no slot. A rule reads a slot one member at a time
// (slot.x["key"]), a slot whole (slot.x.members and its counts), or the lists
// over the whole system (members, unslotted, slots).

// noSlot is the key a system's members in no slot are held under beside its
// slots. No slot has an empty name.
const noSlot = ""

// ruleMember is one member of a system as a rule binds it.
//
// A member is a component, or a child system in a slot that holds systems
// (#3657): componentID is then the child's id (system ids and component ids
// never meet), and child is set, so its values are read off the system.
//
// service is a component that fills a slot through its link to the system and is
// no member (#3756), such as a meeting platform. A rule reads its alarms, and
// never its values: they say how the platform is, not how this system is. What
// it says of the system lands on the system.
//
// kind is its product's kind, empty for a child system. presence is what the
// service says of this system's record, live or missing, and empty for a member,
// which fills its slot through no link; missingSince is when it dropped it.
type ruleMember struct {
	componentID, name, route string
	kind, presence           string
	child, service           bool
	missingSince             time.Time
	// effect is the strongest health effect among its open alarms, "" for
	// none, read only for a rule that reads its members' alarms
	// (markEffects). failedAt is when the newest alarm at that effect
	// opened: the change time of the effect (#3363, #3656).
	effect   string
	failedAt time.Time
}

// alarmSlot is the alarm slot row naming the member in slot (noSlot for
// none).
func (m ruleMember) alarmSlot(slot string) AlarmSlot {
	if m.child {
		return AlarmSlot{Slot: slot, ChildSystemID: m.componentID}
	}
	return AlarmSlot{Slot: slot, ComponentID: m.componentID}
}

// ruleSlot is one of a system's slots as its rules read it: whether it is in
// use (an unconditional slot, or a slot of its choice's active alternate), its
// expected input and quorum in force, and its members in position order.
type ruleSlot struct {
	name     string
	active   bool
	expected string
	quorum   int
	members  []ruleMember
}

// systemRuleSlots resolves a system's slots for its rules: its standard's
// and its own (a system built to no standard has only its own), each with
// the system's overrides, its members and their routes, and whether it is in
// use (the choice not taken is not), and its members in no slot (noSlot).
func (p *PG) systemRuleSlots(ctx context.Context, q txQuerier, systemID string) (map[string]*ruleSlot, error) {
	many, choices, err := systemRuleSlotsMany(ctx, q, []string{systemID})
	if err != nil {
		return nil, err
	}
	out := many[systemID]
	if out == nil {
		out = map[string]*ruleSlot{}
	}
	if choices[systemID] {
		if err := p.applyChoiceActivity(ctx, q, systemID, out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// systemRuleSlotsMany is systemRuleSlots for a batch of systems in one
// statement, before the choice a slot may sit on is applied: choices names
// the systems with a slot on a choice's alternate, whose slots
// applyChoiceActivity then marks in use or not (a system with none has every
// slot in use, so the read that decides it is not made for it).
//
// It reads the rows of the batch's own systems and no others, however large the
// fleet. Each table is asked for the batch's rows by its index before anything is
// joined. A join from the slots outward does not do that: Postgres can't carry the
// batch's systems through an outer join, so it read every fill, link and member in
// the fleet for each batch, and a pass over the fleet cost its square.
func systemRuleSlotsMany(ctx context.Context, q txQuerier, systemIDs []string) (map[string]map[string]*ruleSlot, map[string]bool, error) {
	rows, err := q.Query(ctx, `
		with link as materialized (
			select l.id, l.downstream_system_id as system_id, l.upstream_component_id as component_id
			from manages_relationship l where l.downstream_system_id = any($1::uuid[]) and l.ended_at is null),
		-- what each service says of each system, over all its links to it: one that
		-- never reported the system has no row
		listed as (
			select k.system_id, k.component_id as service_id, `+linksMissingSinceSQL+` as missing_since
			from link k join manages_relationship_live v on v.relationship_id = k.id
			where v.relationship_id = any(array(select id from link))
			group by k.system_id, k.component_id),
		member as materialized (
			select m.id, m.downstream_system_id as system_id, m.upstream_component_id as component_id, m.upstream_system_id as child_id
			from membership_relationship m where m.downstream_system_id = any($1::uuid[])),
		fill as materialized (
			select f.system_id, f.slot_id, f.position, f.route_instance, f.membership_relationship_id as member_id, f.manages_relationship_id is not null as service,
				coalesce(m.component_id, k.component_id) as component_id, m.child_id
			from slot_fill f left join member m on m.id = f.membership_relationship_id left join link k on k.id = f.manages_relationship_id
			where f.system_id = any($1::uuid[])),
		thing as materialized (
			select c.id, c.name, pk.kind from component c join product pk on pk.id = c.product_id
			where c.id = any(array(select component_id from member where component_id is not null union select component_id from link)))
		select s.id::text, r.name, coalesce(o.expected_input, r.expected_input, ''), coalesce(o.quorum, r.quorum),
			coalesce(array_agg(coalesce(c.id, cs.id)::text order by ra.position) filter (where coalesce(c.id, cs.id) is not null), '{}'),
			coalesce(array_agg(coalesce(c.name, cs.name) order by ra.position) filter (where coalesce(c.id, cs.id) is not null), '{}'),
			coalesce(array_agg(coalesce(ra.route_instance, '') order by ra.position) filter (where coalesce(c.id, cs.id) is not null), '{}'),
			coalesce(array_agg(cs.id is not null order by ra.position) filter (where coalesce(c.id, cs.id) is not null), '{}'),
			coalesce(array_agg(ra.service order by ra.position) filter (where coalesce(c.id, cs.id) is not null), '{}'),
			coalesce(array_agg(coalesce(c.kind, '') order by ra.position) filter (where coalesce(c.id, cs.id) is not null), '{}'),
			coalesce(array_agg(fr.missing_since order by ra.position) filter (where coalesce(c.id, cs.id) is not null), '{}'),
			exists (select 1 from system_slot x where `+slotOfSystemSQL("x", "s")+` and x.alternate_id is not null)
		from system s
		join system_slot r on `+slotOfSystemSQL("r", "s")+`
		left join system_slot_override o on o.system_id = s.id and o.slot_id = r.id
		left join (fill ra left join listed fr on fr.system_id = ra.system_id and fr.service_id = ra.component_id and ra.service)
			on ra.system_id = s.id and ra.slot_id = r.id
				-- a service that never reported this system's record is not in the slot yet
				and (not ra.service or fr.service_id is not null)
		left join thing c on c.id = ra.component_id
		left join (select y.id, y.name from system y where y.id = any(array(select child_id from member where child_id is not null))) cs on cs.id = ra.child_id
		where s.id = any($1::uuid[])
		group by s.id, r.id, r.name, o.expected_input, r.expected_input, o.quorum, r.quorum
		union all
		-- the components in no slot of the system, as one slot of no name
		select m.system_id::text, '', '', 0, array_agg(c.id::text order by c.name, c.id), array_agg(c.name order by c.name, c.id),
			array_agg(''::text), array_agg(false), array_agg(false), array_agg(c.kind order by c.name, c.id), array_agg(null::timestamptz), false
		from member m join thing c on c.id = m.component_id
		where not exists (select 1 from fill ra where ra.member_id = m.id)
		group by m.system_id`, systemIDs)
	if err != nil {
		return nil, nil, fmt.Errorf("storage: rule slots of %d systems: %w", len(systemIDs), err)
	}
	defer rows.Close()
	out := map[string]map[string]*ruleSlot{}
	choices := map[string]bool{}
	for rows.Next() {
		var sys string
		var s ruleSlot
		var ids, names, routes, kinds []string
		var child, service []bool
		var missing []*time.Time
		var choice bool
		if err := rows.Scan(&sys, &s.name, &s.expected, &s.quorum, &ids, &names, &routes, &child, &service, &kinds, &missing, &choice); err != nil {
			return nil, nil, fmt.Errorf("storage: scan rule slot: %w", err)
		}
		for i := range ids {
			m := ruleMember{componentID: ids[i], name: names[i], route: routes[i], kind: kinds[i], child: child[i], service: service[i]}
			switch {
			case missing[i] != nil:
				m.presence, m.missingSince = rules.PresenceMissing, *missing[i]
			case m.service:
				m.presence = rules.PresenceLive
			}
			s.members = append(s.members, m)
		}
		s.active = true
		if out[sys] == nil {
			out[sys] = map[string]*ruleSlot{}
		}
		out[sys][s.name] = &s
		choices[sys] = choices[sys] || choice
	}
	return out, choices, rows.Err()
}

// applyChoiceActivity marks not in use each slot on the choice not taken
// (#626, health.Choice.Active).
func (p *PG) applyChoiceActivity(ctx context.Context, q txQuerier, systemID string, out map[string]*ruleSlot) error {
	resolved, err := p.resolveHealthSlots(ctx, q, systemID)
	if err != nil {
		return err
	}
	active := activeAlternates(resolved)
	for _, r := range resolved {
		if r.ChoiceID == nil {
			continue
		}
		if s, ok := out[r.Name]; ok && active[*r.ChoiceID] != *r.AlternateName {
			s.active = false
		}
	}
	return nil
}

// memberValues reads members' current values of the keys a rule reads:
// each property series' newest observed or calculated value (on the empty
// instance, the value set by hand first, ADR-4549), and each
// metric series' newest sample, across its observers, by component, key and
// instance.
//
// A child system in a slot that holds systems (#3657), named in children,
// reports its own values (its calc outputs among them) at the empty
// instance, as systemOwnValues reads them.
func (p *PG) memberValues(ctx context.Context, q txQuerier, componentIDs []string, children map[string]bool, j *rules.StandardEvaluator) (map[string]map[string]map[string]string, error) {
	props, metrics := memberKeysRead(j)
	return p.memberValuesOf(ctx, q, componentIDs, children, props, metrics)
}

// memberValuesOf is memberValues for the property keys and metric keys given,
// so a batch reads every rule's keys of every member in one statement each.
func (p *PG) memberValuesOf(ctx context.Context, q txQuerier, memberIDs []string, children map[string]bool, props, metrics []string) (map[string]map[string]map[string]string, error) {
	var componentIDs, childIDs []string
	for _, id := range memberIDs {
		if children[id] {
			childIDs = append(childIDs, id)
		} else {
			componentIDs = append(componentIDs, id)
		}
	}
	out, err := propertyMemberValues(ctx, q, componentIDs, props)
	if err != nil {
		return out, err
	}
	if err := p.addMetricMemberValues(ctx, q, out, componentIDs, metrics); err != nil {
		return out, err
	}
	if len(childIDs) == 0 {
		return out, nil
	}
	own, err := p.systemOwnValues(ctx, q, childIDs, props, metrics)
	if err != nil {
		return out, err
	}
	for id, kv := range own {
		out[id] = map[string]map[string]string{}
		for k, v := range kv {
			out[id][k] = map[string]string{"": v}
		}
	}
	return out, nil
}

// childrenIn is the members of the slots given that are child systems.
func childrenIn(slots ...map[string]*ruleSlot) map[string]bool {
	out := map[string]bool{}
	for _, ss := range slots {
		for _, s := range ss {
			for _, m := range s.members {
				if m.child {
					out[m.componentID] = true
				}
			}
		}
	}
	return out
}

// addMetricMemberValues adds to out (component, key, instance, value) the
// newest value of each live metric series of the keys given, for the components
// given: the read the rules' evaluation and the skip's fingerprint share, so
// what the skip sees is what a rule reads (#3608).
func (p *PG) addMetricMemberValues(ctx context.Context, q txQuerier, out map[string]map[string]map[string]string, componentIDs, metrics []string) error {
	if len(metrics) == 0 || len(componentIDs) == 0 {
		return nil
	}
	days, err := p.metricLane(ctx, q)
	if err != nil {
		return err
	}
	rows, err := q.Query(ctx, `
		select distinct on (s.owner_id, t.name, s.instance) s.owner_id::text, t.name, s.instance, n.value::text, n.ts, coalesce(s.upstream_component_id::text, '')
		from metric_series s join metric_type_in_effect() t on t.id = s.metric_type_id
		cross join lateral (`+metricNewestSQL("s.id", days)+`) n
		where s.owner_kind = 'component' and s.owner_id = any($1::uuid[]) and t.name = any($2::text[])
		  and `+liveInstanceSQL("s.instance", "s.source", "s.upstream_component_id", "s.record_id", "n.ts", "'component'", "s.owner_id", "$3::text[]", "t.name", "$4::text[]")+`
		  and `+notOverSQL("s.upstream_component_id", "s.owner_id", "s.metric_type_id", "n.ts")+`
		order by s.owner_id, t.name, s.instance, n.ts desc`, componentIDs, metrics, transportNames(), nativeKeys())
	if err != nil {
		return fmt.Errorf("storage: member metric values: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var comp, key, inst, v, by string
		var at time.Time
		if err := rows.Scan(&comp, &key, &inst, &v, &at, &by); err != nil {
			return fmt.Errorf("storage: scan member metric value: %w", err)
		}
		streakWritesFrom(ctx).noteMember(comp, at)
		managersFrom(ctx).noteMember(comp, key, inst, by)
		if out[comp] == nil {
			out[comp] = map[string]map[string]string{}
		}
		if out[comp][key] == nil {
			out[comp][key] = map[string]string{}
		}
		out[comp][key][inst] = v
	}
	return rows.Err()
}

func propertyMemberValues(ctx context.Context, q txQuerier, componentIDs, keys []string) (map[string]map[string]map[string]string, error) {
	sink := managersFrom(ctx)
	out := map[string]map[string]map[string]string{}
	if len(componentIDs) == 0 || len(keys) == 0 {
		return out, nil
	}
	// A value set by hand is the member's value, whatever was reported (#4549).
	hand, err := handValues(ctx, q, componentIDs, keys)
	if err != nil {
		return nil, err
	}
	for comp, byKey := range hand {
		out[comp] = map[string]map[string]string{}
		for key, v := range byKey {
			streakWritesFrom(ctx).noteMember(comp, v.at)
			out[comp][key] = map[string]string{"": v.value}
		}
	}
	rows, err := q.Query(ctx, `
		select distinct on (p.component_id, t.name, p.instance) p.component_id::text, t.name, p.instance, p.value #>> '{}', p.ts, coalesce(p.upstream_component_id::text, '')
		from property p join property_type_in_effect() t on t.id = p.property_type_id
		where p.component_id = any($1::uuid[]) and t.name = any($2::text[]) and p.provenance in ('observed', 'calculated')
		  -- a live observer and instance only (ADR-2877): a retired endpoint's
		  -- last reading is no current value
		  and (p.provenance <> 'observed' or `+liveInstanceSQL("p.instance", "p.source", "p.upstream_component_id", "p.record_id", "p.ts", "'component'", "p.component_id", "$3::text[]", "t.name", "$4::text[]")+`)
		  and `+notOverSQL("p.upstream_component_id", "p.component_id", "p.property_type_id", "p.ts")+`
		order by p.component_id, t.name, p.instance, p.ts desc, p.id desc`, componentIDs, keys, transportNames(), nativeKeys())
	if err != nil {
		return nil, fmt.Errorf("storage: member values: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var comp, key, inst, by string
		var v *string
		var at time.Time
		if err := rows.Scan(&comp, &key, &inst, &v, &at, &by); err != nil {
			return nil, fmt.Errorf("storage: scan member value: %w", err)
		}
		if _, set := hand[comp][key]; set && inst == "" {
			continue
		}
		streakWritesFrom(ctx).noteMember(comp, at)
		if v == nil {
			continue
		}
		sink.noteMember(comp, key, inst, by)
		if out[comp] == nil {
			out[comp] = map[string]map[string]string{}
		}
		if out[comp][key] == nil {
			out[comp][key] = map[string]string{}
		}
		out[comp][key][inst] = *v
	}
	return out, rows.Err()
}

// markEffects records, on every member of the slots given, the strongest
// health effect among its open alarms and when the newest alarm at that
// effect opened. A child system (#3657) reads the same way, by its own open
// alarms. One read for every member.
func markEffects(ctx context.Context, q txQuerier, slots ...map[string]*ruleSlot) error {
	var ids []string
	for _, ss := range slots {
		for _, s := range ss {
			for _, m := range s.members {
				ids = append(ids, m.componentID)
			}
		}
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := q.Query(ctx, `select a.component_id::text, l.health_effect, max(a.raised_at)
		from alarm a join severity_level l on l.name = a.severity and l.health_effect <> 'none'
		where a.component_id = any($1::uuid[]) and a.cleared_at is null
		group by 1, 2
		union all
		select a.system_id::text, l.health_effect, max(a.raised_at)
		from alarm a join severity_level l on l.name = a.severity and l.health_effect <> 'none'
		where a.system_id = any($1::uuid[]) and a.cleared_at is null
		group by 1, 2`, distinctIDs(ids))
	if err != nil {
		return fmt.Errorf("storage: the faults of %d members: %w", len(ids), err)
	}
	type fault struct {
		effect string
		at     time.Time
	}
	faults := map[string]fault{}
	for rows.Next() {
		var id string
		var f fault
		if err := rows.Scan(&id, &f.effect, &f.at); err != nil {
			rows.Close()
			return err
		}
		if had, ok := faults[id]; !ok || health.EffectValue(f.effect) > health.EffectValue(had.effect) {
			faults[id] = f
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("storage: the faults of %d members: %w", len(ids), err)
	}
	for _, ss := range slots {
		for _, s := range ss {
			for i := range s.members {
				f := faults[s.members[i].componentID]
				s.members[i].effect, s.members[i].failedAt = f.effect, f.at
			}
		}
	}
	return nil
}

// readsAlarms reports whether any rule reads its members' open alarms, so
// markEffects must run.
func readsAlarms(rs []evaluatedRule) bool {
	for _, r := range rs {
		if r.evaluate.ReadsAlarms() {
			return true
		}
	}
	return false
}

// systemOwnValues reads systems' own current values of the keys given: each
// property's value set by hand (ADR-4549), else its newest observed or
// calculated one, and each metric's newest
// sample, at the empty instance, by system and key. A system calc rule's
// output is one (#3655). A value counts while its link stands (#4369).
func (p *PG) systemOwnValues(ctx context.Context, q txQuerier, systemIDs, props, metrics []string) (map[string]map[string]string, error) {
	out := map[string]map[string]string{}
	if len(systemIDs) == 0 {
		return out, nil
	}
	sink := managersFrom(ctx)
	put := func(sys, key, v string) {
		if out[sys] == nil {
			out[sys] = map[string]string{}
		}
		out[sys][key] = v
	}
	if len(props) > 0 {
		rows, err := q.Query(ctx, `
			select n.owner_id::text, t.name, n.value #>> '{}', coalesce(n.upstream_component_id::text, '')
			from (`+handFirstSQL(rules.OwnerSystem, `select p.* from unnest($1::uuid[]) s(id) cross join property_type_in_effect() t
				cross join lateral (`+newestHandPropertySQL("system_id", "s.id", "t.id", "''")+`) p where t.name = any($2::text[])`)+`) n join property_type t on t.id = n.property_type_id`, systemIDs, props)
		if err != nil {
			return nil, fmt.Errorf("storage: system values: %w", err)
		}
		for rows.Next() {
			var sys, key, by string
			var v *string
			if err := rows.Scan(&sys, &key, &v, &by); err != nil {
				rows.Close()
				return nil, err
			}
			if v != nil {
				put(sys, key, *v)
				sink.noteOwn(sys, key, by)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	if len(metrics) > 0 {
		days, err := p.metricLane(ctx, q)
		if err != nil {
			return nil, err
		}
		rows, err := q.Query(ctx, `
			select s.owner_id::text, t.name, n.value::text, coalesce(s.upstream_component_id::text, '')
			from metric_series s join metric_type_in_effect() t on t.id = s.metric_type_id
			cross join lateral (`+metricNewestSQL("s.id", days)+`) n
			where s.owner_kind = 'system' and s.owner_id = any($1::uuid[]) and t.name = any($2::text[]) and s.instance = ''
				and `+seriesStandsSQL("s", "n.ts")+`
			order by s.owner_id, t.name, n.ts`, systemIDs, metrics)
		if err != nil {
			return nil, fmt.Errorf("storage: system metric values: %w", err)
		}
		for rows.Next() {
			var sys, key, v, by string
			if err := rows.Scan(&sys, &key, &v, &by); err != nil {
				rows.Close()
				return nil, err
			}
			put(sys, key, v) // newest last: a key with two series keeps the newest sample
			sink.noteOwn(sys, key, by)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// systemKeysRead splits the keys rules read on their systems by lane.
func systemKeysRead(rs []evaluatedRule) (props, metrics []string) {
	seen := map[string]bool{}
	for _, r := range rs {
		for _, x := range r.evaluate.SystemReads() {
			if seen[x.Key] {
				continue
			}
			seen[x.Key] = true
			if x.Metric {
				metrics = append(metrics, x.Key)
			} else {
				props = append(props, x.Key)
			}
		}
	}
	slices.Sort(props)
	slices.Sort(metrics)
	return props, metrics
}

// slotFill is one evaluation of a rule on a system. A rule that reads slots
// one member at a time has one fill per choice of a member per slot (the
// architect's ruling of 2026-12-05), and those members are part of the
// firing's and the alarm's identity. Any other rule has one fill, whatever
// its slots and lists hold, so it opens one alarm on a system (#3696).
type slotFill struct {
	members map[string]ruleMember // slot read one member at a time -> member
	values  map[string]rules.SlotMember
	// fill is everything the evaluation reads (values among it).
	fill rules.Fill
	// listed is every member the fill reads through a slot read whole or a
	// list, by the slot it fills.
	listed []listedMember
	// valued is whether the rule reads a key on the listed members, not only
	// their alarms and how many there are.
	valued bool
	// gone is set when a slot the rule names has no member or is not in use
	// (offChoice: it is on the choice not taken): there is nothing to
	// evaluate, and what it held ends.
	gone, offChoice bool
	// alarms is whether the rule reads its members' open alarms.
	alarms bool
	// missing is why the fill does not apply ("" when it does).
	missing string
	// lostAt is when the last of the values it reads that were removed was; zero
	// when none was.
	lostAt time.Time
	// managers are the managing components behind the values the fill read
	// (#3633), set by the evaluation that read them.
	managers []string
}

type listedMember struct {
	slot string
	ruleMember
	values map[string]string
}

// componentIDs is every member a fill reads.
func (b slotFill) componentIDs() []string {
	out := b.memberIDs()
	for _, m := range b.listed {
		out = append(out, m.componentID)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func (b slotFill) memberIDs() []string {
	var out []string
	for _, m := range b.members {
		out = append(out, m.componentID)
	}
	return out
}

// valuedIDs is every member a fill reads a key on: those whose samples are
// its input.
func (b slotFill) valuedIDs() []string {
	if b.valued {
		return b.componentIDs()
	}
	return b.memberIDs()
}

// failedAt is when the newest fault among the members a fill reads began: its
// newest alarm opened, or a service dropped the system. Zero when it reads no
// alarms or there are none.
func (b slotFill) failedAt() time.Time {
	var at time.Time
	if !b.alarms {
		return at
	}
	for _, m := range b.listed {
		for _, t := range []time.Time{m.failedAt, m.missingSince} {
			if t.After(at) {
				at = t
			}
		}
	}
	return at
}

// identity is the fill's part of its firing's and alarm's key: each slot read
// one member at a time with its member, by id, in slot order. It is empty
// for a rule that reads none, so a member coming or going does not end the
// firing.
func (b slotFill) identity(slots []string) string {
	parts := make([]string, 0, len(slots))
	for _, s := range slots {
		if m, ok := b.members[s]; ok {
			parts = append(parts, s+"="+m.componentID)
		}
	}
	return strings.Join(parts, ",")
}

// alarmSlots are what a firing fill's alarm names: each slot read one member
// at a time with its member, and what raised it in the slots and lists it
// reads whole (rules.StandardEvaluator.Behind).
func (b slotFill) alarmSlots(j *rules.StandardEvaluator, vars map[string]float64) []AlarmSlot {
	var out []AlarmSlot
	for _, s := range j.SlotsRead() {
		out = append(out, b.members[s].alarmSlot(s))
	}
	by := make(map[string]ruleMember, len(b.listed))
	for _, m := range b.listed {
		by[m.componentID] = m.ruleMember
	}
	for _, w := range j.Behind(b.fill, vars) {
		a := AlarmSlot{Slot: w.Slot}
		if w.ID != "" {
			a = by[w.ID].alarmSlot(w.Slot)
		}
		if !slices.Contains(out, a) {
			out = append(out, a)
		}
	}
	return out
}

// listMembers is a slot's members as a list read sees them, each with its
// current values of keys.
func listMembers(s *ruleSlot, keys []string, values map[string]map[string]map[string]string, lost removedOn) []rules.ListMember {
	out := make([]rules.ListMember, len(s.members))
	for i, m := range s.members {
		lm := rules.ListMember{ID: m.componentID, Member: m.name, Slot: s.name, Effect: m.effect, Kind: m.kind, Presence: m.presence}
		if len(keys) > 0 {
			lm.Values = make(map[string]string, len(keys))
		}
		for _, k := range keys {
			if v, ok := values[m.componentID][k][""]; ok {
				lm.Values[k] = v
			}
		}
		lm.Lost = lost.of(m.componentID)
		out[i] = lm
	}
	return out
}

// readKeys is the keys rs reads on slot.
func readKeys(rs []rules.SlotRead, slot string) []string {
	var out []string
	for _, r := range rs {
		if r.Slot == slot {
			out = append(out, r.Key)
		}
	}
	return out
}

// sortedSlots is slots in name order, the members in no slot first.
func sortedSlots(slots map[string]*ruleSlot) []*ruleSlot {
	out := make([]*ruleSlot, 0, len(slots))
	for _, n := range slices.Sorted(maps.Keys(slots)) {
		out = append(out, slots[n])
	}
	return out
}

// wholeFill is what a rule reads besides the slots it reads one member at a
// time: each slot it names whole, the lists over the system, and the system's
// own values, and which of those were removed. why is set when a slot it names whole has no member or is not
// in use.
func wholeFill(j *rules.StandardEvaluator, slots map[string]*ruleSlot, values map[string]map[string]map[string]string, system map[string]string, lost removedOn) (f rules.Fill, listed []listedMember, why string) {
	f = rules.Fill{Slots: map[string]rules.SlotState{}, System: system, SystemLost: lost.of(lost.system)}
	all := readKeys(j.MemberReads(), "")
	add := func(s *ruleSlot) {
		for i, m := range listMembers(s, append(readKeys(j.ListReads(), s.name), all...), values, lost) {
			listed = append(listed, listedMember{s.name, s.members[i], m.Values})
		}
	}
	for _, n := range j.ListSlots() {
		s, ok := slots[n]
		if w := unusable(n, s, ok); w != "" {
			if why == "" {
				why = w
			}
			continue
		}
		f.Slots[n] = rules.SlotState{Name: n, Quorum: s.quorum, Members: listMembers(s, readKeys(j.ListReads(), n), values, lost)}
		if !j.ReadsLists() {
			add(s)
		}
	}
	if !j.ReadsLists() {
		return f, listed, why
	}
	for _, s := range sortedSlots(slots) {
		ms := listMembers(s, all, values, lost)
		f.All = append(f.All, ms...)
		switch {
		case s.name == noSlot:
			f.Unslotted = ms
		case s.active:
			f.InUse = append(f.InUse, rules.SlotState{Name: s.name, Quorum: s.quorum, Members: ms})
		}
		add(s)
	}
	return f, listed, why
}

// unusable is why a slot a rule names has nothing to read, "" when it does.
func unusable(name string, s *ruleSlot, ok bool) string {
	switch {
	case !ok || s.active && len(s.members) == 0:
		return "slot " + name + " has no member"
	case !s.active:
		return "slot " + name + " is on the choice not taken"
	}
	return ""
}

// fillsOf enumerates a rule's fills on a system: the product of the members
// of the slots it reads one member at a time, so one fill when it reads none
// that way. A slot the rule names that is empty or not in use leaves one fill
// with nothing to evaluate (gone). Each fill carries the slots and lists the
// rule reads whole and the system's own values.
func fillsOf(j *rules.StandardEvaluator, slots map[string]*ruleSlot, values map[string]map[string]map[string]string, system map[string]string, lost removedOn) []slotFill {
	base, listed, why := wholeFill(j, slots, values, system, lost)
	valued := len(j.ListReads())+len(j.MemberReads()) > 0
	first := slotFill{members: map[string]ruleMember{}, missing: why, gone: why != ""}
	for _, n := range append(j.SlotsRead(), j.ListSlots()...) {
		if s, ok := slots[n]; ok && !s.active {
			first.offChoice = true
		}
	}
	out := []slotFill{first}
	for _, s := range j.SlotsRead() {
		rs, ok := slots[s]
		if w := unusable(s, rs, ok); w != "" {
			for i := range out {
				out[i].gone = true
				if out[i].missing == "" {
					out[i].missing = w
				}
			}
			continue
		}
		var next []slotFill
		for _, b := range out {
			for _, m := range rs.members {
				nb := slotFill{members: map[string]ruleMember{}, missing: b.missing, gone: b.gone, offChoice: b.offChoice}
				for k, v := range b.members {
					nb.members[k] = v
				}
				nb.members[s] = m
				next = append(next, nb)
			}
		}
		out = next
	}
	for i := range out {
		b := &out[i]
		b.values = map[string]rules.SlotMember{}
		for s, m := range b.members {
			sm := rules.SlotMember{Member: m.name, ExpectedInput: slots[s].expected, RouteInstance: m.route,
				Values: map[string]string{}, Instances: map[string]map[string]string{}, Lost: lost.instances(m.componentID)}
			for _, r := range j.Reads() {
				if r.Slot != s {
					continue
				}
				series := values[m.componentID][r.Key]
				if r.Instanced {
					if len(series) > 0 {
						sm.Instances[r.Key] = series
					}
				} else if v, ok := series[""]; ok {
					sm.Values[r.Key] = v
				}
			}
			b.values[s] = sm
		}
		b.fill, b.listed, b.valued, b.alarms = base, listed, valued, j.ReadsAlarms()
		b.fill.Members = b.values
		if b.missing == "" {
			b.missing = j.MissingFill(b.fill)
		}
		if b.missing == "" {
			b.lostAt = lost.newest(*b, j)
		}
	}
	return out
}

// componentIDsOf lists the members whose values a rule reads: those of each
// slot it reads one member at a time, of each slot whose members it reads a
// key on, and, for a key on a list over the system, every member.
func componentIDsOf(j *rules.StandardEvaluator, slots map[string]*ruleSlot) []string {
	var ids []string
	add := func(s string) {
		if rs, ok := slots[s]; ok {
			for _, m := range rs.members {
				if !m.service {
					ids = append(ids, m.componentID)
				}
			}
		}
	}
	for _, s := range j.SlotsRead() {
		add(s)
	}
	for _, r := range j.ListReads() {
		add(r.Slot)
	}
	if len(j.MemberReads()) > 0 {
		for s := range slots {
			add(s)
		}
	}
	sort.Strings(ids)
	return slices.Compact(ids)
}

// memberKeysRead splits the keys a rule reads on members, one at a time or on
// a list, by lane.
func memberKeysRead(j *rules.StandardEvaluator) (props, metrics []string) {
	for _, rs := range [][]rules.SlotRead{j.Reads(), j.ListReads(), j.MemberReads()} {
		for _, r := range rs {
			if r.Metric {
				metrics = append(metrics, r.Key)
			} else {
				props = append(props, r.Key)
			}
		}
	}
	slices.Sort(props)
	slices.Sort(metrics)
	return slices.Compact(props), slices.Compact(metrics)
}
