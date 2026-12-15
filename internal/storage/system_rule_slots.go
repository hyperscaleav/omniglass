package storage

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/hyperscaleav/omniglass/internal/rules"
)

// A system's slots as a system event rule reads them (#3205, #3253, #3655):
// each slot of its standard and each it declares itself, with its members,
// and each way a rule reads them: one member per slot read one at a time, a
// slot read whole, or each slot a per-slot rule checks.

// ruleMember is one member of a slot as a rule binds it. satisfying is
// whether it counts toward the slot (no open outage alarm), read only when a
// rule reads a slot whole.
//
// A member is a component, or a child system in a slot that holds systems
// (#3657): componentID is then the child's id (system ids and component ids
// never meet), and child is set, so its values are read off the system.
type ruleMember struct {
	componentID, name, route string
	child                    bool
	satisfying               bool
	// failedAt is when the newest of its open outage-level alarms opened,
	// zero while it is satisfying: the change time of its satisfying
	// (#3656).
	failedAt time.Time
}

// alarmSlot is the alarm slot row naming the member in slot.
func (m ruleMember) alarmSlot(slot string) AlarmSlot {
	if m.child {
		return AlarmSlot{Slot: slot, ChildSystemID: m.componentID}
	}
	return AlarmSlot{Slot: slot, ComponentID: m.componentID}
}

// ruleSlot is one of a system's slots as its rules read it: whether it
// counts (an unconditional slot, or a slot of its choice's active
// alternate), its expected input in force, its quorum and impact, and its
// members in position order.
type ruleSlot struct {
	name     string
	active   bool
	expected string
	quorum   int
	impact   string
	members  []ruleMember
}

// systemRuleSlots resolves a system's slots for its rules: its standard's
// and its own (a system built to no standard has only its own), each with
// the system's override of its expected input, its members and their routes,
// and whether it is active (the choice not taken is not).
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
// applyChoiceActivity then marks active or not (a system with none has every
// slot active, so the health fold that decides it is not read for it).
func systemRuleSlotsMany(ctx context.Context, q txQuerier, systemIDs []string) (map[string]map[string]*ruleSlot, map[string]bool, error) {
	rows, err := q.Query(ctx, `
		select s.id::text, r.name, coalesce(o.expected_input, r.expected_input, ''), coalesce(o.quorum, r.quorum), coalesce(o.impact, r.impact),
			coalesce(array_agg(coalesce(c.id, cs.id)::text order by ra.position) filter (where coalesce(c.id, cs.id) is not null), '{}'),
			coalesce(array_agg(coalesce(c.name, cs.name) order by ra.position) filter (where coalesce(c.id, cs.id) is not null), '{}'),
			coalesce(array_agg(coalesce(ra.route_instance, '') order by ra.position) filter (where coalesce(c.id, cs.id) is not null), '{}'),
			coalesce(array_agg(cs.id is not null order by ra.position) filter (where coalesce(c.id, cs.id) is not null), '{}'),
			exists (select 1 from system_slot x where `+slotOfSystemSQL("x", "s")+` and x.alternate_id is not null)
		from system s
		join system_slot r on `+slotOfSystemSQL("r", "s")+`
		left join system_slot_override o on o.system_id = s.id and o.slot_id = r.id
		left join system_slot_assignment ra on ra.system_id = s.id and ra.slot_id = r.id
		left join component c on c.id = ra.component_id
		left join system cs on cs.id = ra.child_system_id
		where s.id = any($1::uuid[])
		group by s.id, r.id, r.name, o.expected_input, r.expected_input, o.quorum, r.quorum, o.impact, r.impact`, systemIDs)
	if err != nil {
		return nil, nil, fmt.Errorf("storage: rule slots of %d systems: %w", len(systemIDs), err)
	}
	defer rows.Close()
	out := map[string]map[string]*ruleSlot{}
	choices := map[string]bool{}
	for rows.Next() {
		var sys string
		var s ruleSlot
		var ids, names, routes []string
		var child []bool
		var choice bool
		if err := rows.Scan(&sys, &s.name, &s.expected, &s.quorum, &s.impact, &ids, &names, &routes, &child, &choice); err != nil {
			return nil, nil, fmt.Errorf("storage: scan rule slot: %w", err)
		}
		for i := range ids {
			s.members = append(s.members, ruleMember{componentID: ids[i], name: names[i], route: routes[i], child: child[i]})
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

// applyChoiceActivity marks inactive each slot on the choice not taken
// (#626): the same fold the system's health makes decides which alternate is
// active.
func (p *PG) applyChoiceActivity(ctx context.Context, q txQuerier, systemID string, out map[string]*ruleSlot) error {
	resolved, err := p.resolveHealthSlots(ctx, q, systemID)
	if err != nil {
		return err
	}
	_, _, byID := splitHealthSlots(resolved)
	active := map[string]string{}
	for cid, c := range byID {
		if alt, ok := c.Active(); ok {
			active[cid] = alt.Name
		}
	}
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
// each property series' newest observed or calculated value, and each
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
		select distinct on (s.owner_id, t.name, s.instance) s.owner_id::text, t.name, s.instance, n.value::text, n.ts
		from metric_series s join metric_type_in_effect() t on t.id = s.metric_type_id
		cross join lateral (`+metricNewestSQL("s.id", days)+`) n
		where s.owner_kind = 'component' and s.owner_id = any($1::uuid[]) and t.name = any($2::text[])
		  and `+liveInstanceSQL("s.instance", "s.source", "s.source_conduit_id", "'component'", "s.owner_id", "$3::text[]", "t.name", "$4::text[]")+`
		order by s.owner_id, t.name, s.instance, n.ts desc`, componentIDs, metrics, transportNames(), nativeKeys())
	if err != nil {
		return fmt.Errorf("storage: member metric values: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var comp, key, inst, v string
		var at time.Time
		if err := rows.Scan(&comp, &key, &inst, &v, &at); err != nil {
			return fmt.Errorf("storage: scan member metric value: %w", err)
		}
		streakWritesFrom(ctx).noteMember(comp, at)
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
	out := map[string]map[string]map[string]string{}
	if len(componentIDs) == 0 || len(keys) == 0 {
		return out, nil
	}
	rows, err := q.Query(ctx, `
		select distinct on (p.component_id, t.name, p.instance) p.component_id::text, t.name, p.instance, p.value #>> '{}', p.ts
		from property p join property_type_in_effect() t on t.id = p.property_type_id
		where p.component_id = any($1::uuid[]) and t.name = any($2::text[]) and p.provenance in ('observed', 'calculated')
		  -- a live observer and instance only (ADR-2877): a retired endpoint's
		  -- last reading is no current value
		  and (p.provenance <> 'observed' or `+liveInstanceSQL("p.instance", "p.source", "p.source_conduit_id", "'component'", "p.component_id", "$3::text[]", "t.name", "$4::text[]")+`)
		order by p.component_id, t.name, p.instance, p.ts desc, p.id desc`, componentIDs, keys, transportNames(), nativeKeys())
	if err != nil {
		return nil, fmt.Errorf("storage: member values: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var comp, key, inst string
		var v *string
		var at time.Time
		if err := rows.Scan(&comp, &key, &inst, &v, &at); err != nil {
			return nil, fmt.Errorf("storage: scan member value: %w", err)
		}
		streakWritesFrom(ctx).noteMember(comp, at)
		if v == nil {
			continue
		}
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

// markSatisfying records, on every member of the slots given, whether it
// counts toward its slot: its own health, worked out from its open alarms as
// the health rollup does, is not outage (health.Component.Occupies). One read
// for every member.
func markSatisfying(ctx context.Context, q txQuerier, slots ...map[string]*ruleSlot) error {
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
	// A member satisfies its slot unless it has an open outage-level
	// alarm; the newest such alarm's open time is when it stopped.
	// A child system (#3657) counts the same way, by its own open alarms.
	rows, err := q.Query(ctx, `select a.component_id::text, max(a.raised_at)
		from alarm a join severity_level l on l.name = a.severity and l.health_effect = 'outage'
		where a.component_id = any($1::uuid[]) and a.cleared_at is null
		group by a.component_id
		union all
		select a.system_id::text, max(a.raised_at)
		from alarm a join severity_level l on l.name = a.severity and l.health_effect = 'outage'
		where a.system_id = any($1::uuid[]) and a.cleared_at is null
		group by a.system_id`, distinctIDs(ids))
	if err != nil {
		return fmt.Errorf("storage: the failing members of %d components: %w", len(ids), err)
	}
	failed := map[string]time.Time{}
	for rows.Next() {
		var id string
		var at time.Time
		if err := rows.Scan(&id, &at); err != nil {
			rows.Close()
			return err
		}
		failed[id] = at
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("storage: the failing members of %d components: %w", len(ids), err)
	}
	for _, ss := range slots {
		for _, s := range ss {
			for i := range s.members {
				at, down := failed[s.members[i].componentID]
				s.members[i].satisfying, s.members[i].failedAt = !down, at
			}
		}
	}
	return nil
}

// readsWhole reports whether any rule reads a slot whole or per slot, so
// its members' satisfying must be read.
func readsWhole(rs []evaluatedRule) bool {
	for _, r := range rs {
		if len(r.evaluate.ListSlots()) > 0 || r.evaluate.PerSlot() {
			return true
		}
	}
	return false
}

// systemOwnValues reads systems' own current values of the keys given: each
// property's newest observed or calculated value and each metric's newest
// sample, at the empty instance, by system and key. A system calc rule's
// output is one (#3655).
func (p *PG) systemOwnValues(ctx context.Context, q txQuerier, systemIDs, props, metrics []string) (map[string]map[string]string, error) {
	out := map[string]map[string]string{}
	if len(systemIDs) == 0 {
		return out, nil
	}
	put := func(sys, key, v string) {
		if out[sys] == nil {
			out[sys] = map[string]string{}
		}
		out[sys][key] = v
	}
	if len(props) > 0 {
		rows, err := q.Query(ctx, `
			select distinct on (p.system_id, t.name) p.system_id::text, t.name, p.value #>> '{}'
			from property p join property_type_in_effect() t on t.id = p.property_type_id
			where p.system_id = any($1::uuid[]) and t.name = any($2::text[]) and p.instance = '' and p.provenance in ('observed', 'calculated')
			order by p.system_id, t.name, p.ts desc, p.id desc`, systemIDs, props)
		if err != nil {
			return nil, fmt.Errorf("storage: system values: %w", err)
		}
		for rows.Next() {
			var sys, key string
			var v *string
			if err := rows.Scan(&sys, &key, &v); err != nil {
				rows.Close()
				return nil, err
			}
			if v != nil {
				put(sys, key, *v)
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
			select s.owner_id::text, t.name, n.value::text
			from metric_series s join metric_type_in_effect() t on t.id = s.metric_type_id
			cross join lateral (`+metricNewestSQL("s.id", days)+`) n
			where s.owner_kind = 'system' and s.owner_id = any($1::uuid[]) and t.name = any($2::text[]) and s.instance = ''
			order by s.owner_id, t.name, n.ts`, systemIDs, metrics)
		if err != nil {
			return nil, fmt.Errorf("storage: system metric values: %w", err)
		}
		for rows.Next() {
			var sys, key, v string
			if err := rows.Scan(&sys, &key, &v); err != nil {
				rows.Close()
				return nil, err
			}
			put(sys, key, v) // newest last: a key with two series keeps the newest sample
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

// slotFill is one evaluation of a rule on a system: a member per slot read
// one member at a time (a multi-member slot is evaluated once per member, so
// a rule reading it has one fill per member, the architect's ruling of
// 2026-12-05, and the member is part of the firing's and the alarm's
// identity), or, for a per-slot rule, one slot (its identity is the slot).
type slotFill struct {
	members map[string]ruleMember // slot -> member
	values  map[string]rules.SlotMember
	// fill is everything the evaluation reads (values among it).
	fill rules.Fill
	// slot is the slot a per-slot fill checks, "" for none.
	slot string
	// whole are the slots read whole, with the slot a per-slot fill checks:
	// the slots its alarm names each failing member of.
	whole []*ruleSlot
	// missing is why the fill does not apply ("" when it does).
	missing string
}

// componentIDs is every member a fill reads: one per slot read one member at
// a time, and every member of a slot it reads whole or checks per slot.
func (b slotFill) componentIDs() []string {
	var out []string
	for _, m := range b.members {
		out = append(out, m.componentID)
	}
	for _, s := range b.whole {
		for _, m := range s.members {
			out = append(out, m.componentID)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// failedAt is when the newest of a fill's failing members failed, zero
// when none is failing: the newest satisfying change it read.
func (b slotFill) failedAt() time.Time {
	var at time.Time
	for _, m := range b.members {
		if m.failedAt.After(at) {
			at = m.failedAt
		}
	}
	for _, s := range b.whole {
		for _, m := range s.members {
			if m.failedAt.After(at) {
				at = m.failedAt
			}
		}
	}
	return at
}

// perSlotIdentity is a per-slot fill's identity: the slot (#3655). It has no
// member in it, so a member leaving the slot does not end the firing.
const perSlotIdentity = "slot:"

// identity is the fill's part of its firing's and alarm's key: for a
// per-slot fill the slot, else each read slot's member, by id, in slot order.
func (b slotFill) identity(slots []string) string {
	if b.slot != "" {
		return perSlotIdentity + b.slot
	}
	parts := make([]string, 0, len(slots))
	for _, s := range slots {
		if m, ok := b.members[s]; ok {
			parts = append(parts, s+"="+m.componentID)
		}
	}
	return strings.Join(parts, ",")
}

// alarmSlots are the slots a fill's alarm names: each slot read one member
// at a time with its member, and each slot read whole (or checked per slot)
// once per member that does not count toward it, or once alone when every
// member counts.
func (b slotFill) alarmSlots(memberSlots []string) []AlarmSlot {
	out := make([]AlarmSlot, 0, len(memberSlots)+len(b.whole))
	for _, s := range memberSlots {
		out = append(out, b.members[s].alarmSlot(s))
	}
	for _, s := range b.whole {
		failing := false
		for _, m := range s.members {
			if !m.satisfying {
				out = append(out, m.alarmSlot(s.name))
				failing = true
			}
		}
		if !failing {
			out = append(out, AlarmSlot{Slot: s.name})
		}
	}
	return out
}

// slotState is a slot as a list read sees it, its members reporting the
// keys rs reads on it (those whose Slot is slot).
func slotState(s *ruleSlot, rs []rules.SlotRead, slot string, values map[string]map[string]map[string]string) rules.SlotState {
	st := rules.SlotState{Name: s.name, Quorum: s.quorum, Impact: s.impact, Members: make([]rules.ListMember, len(s.members))}
	for i, m := range s.members {
		lm := rules.ListMember{Member: m.name, Satisfying: m.satisfying, Values: map[string]string{}}
		for _, r := range rs {
			if r.Slot != slot {
				continue
			}
			if v, ok := values[m.componentID][r.Key][""]; ok {
				lm.Values[r.Key] = v
			}
		}
		st.Members[i] = lm
	}
	return st
}

// fillsOf enumerates a rule's fills on a system. A per-slot rule has one per
// slot that is active and has a member. Any other has the product of its
// read slots' members: a read slot that is empty, or inactive (on the
// choice not taken), makes one fill that does not apply. Each fill carries
// the slots the rule reads whole (an empty or inactive one is left out, so
// the fill does not apply) and the system's own values.
func fillsOf(j *rules.StandardEvaluator, slots map[string]*ruleSlot, values map[string]map[string]map[string]string, system map[string]string) []slotFill {
	whole := map[string]rules.SlotState{}
	var wholeSlots []*ruleSlot
	for _, s := range j.ListSlots() {
		if rs, ok := slots[s]; ok && rs.active && len(rs.members) > 0 {
			whole[s] = slotState(rs, j.ListReads(), s, values)
			wholeSlots = append(wholeSlots, rs)
		}
	}
	if j.PerSlot() {
		names := make([]string, 0, len(slots))
		for n := range slots {
			names = append(names, n)
		}
		slices.Sort(names)
		var out []slotFill
		for _, n := range names {
			rs := slots[n]
			if !rs.active || len(rs.members) == 0 {
				continue
			}
			each := slotState(rs, j.EachReads(), "", values)
			ws := slices.Clone(wholeSlots)
			if !slices.Contains(ws, rs) {
				ws = append(ws, rs)
			}
			f := slotFill{members: map[string]ruleMember{}, values: map[string]rules.SlotMember{}, slot: n,
				whole: ws,
				fill:  rules.Fill{Members: map[string]rules.SlotMember{}, Slots: whole, Each: &each, System: system}}
			f.missing = j.MissingFill(f.fill)
			out = append(out, f)
		}
		return out
	}
	read := j.SlotsRead()
	out := []slotFill{{members: map[string]ruleMember{}}}
	for _, s := range read {
		rs, ok := slots[s]
		if !ok || !rs.active || len(rs.members) == 0 {
			reason := "slot " + s + " has no member"
			if ok && !rs.active {
				reason = "slot " + s + " is on the choice not taken"
			}
			for i := range out {
				if out[i].missing == "" {
					out[i].missing = reason
				}
			}
			continue
		}
		var next []slotFill
		for _, b := range out {
			for _, m := range rs.members {
				nb := slotFill{members: map[string]ruleMember{}, missing: b.missing}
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
				Values: map[string]string{}, Instances: map[string]map[string]string{}}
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
		b.whole = wholeSlots
		b.fill = rules.Fill{Members: b.values, Slots: whole, System: system}
		if b.missing == "" {
			b.missing = j.MissingFill(b.fill)
		}
	}
	return out
}

// componentIDsOf lists the members of every slot a rule reads: one member at
// a time, whole, or (a per-slot rule) every slot.
func componentIDsOf(j *rules.StandardEvaluator, slots map[string]*ruleSlot) []string {
	var ids []string
	add := func(s string) {
		if rs, ok := slots[s]; ok {
			for _, m := range rs.members {
				ids = append(ids, m.componentID)
			}
		}
	}
	for _, s := range j.SlotsRead() {
		add(s)
	}
	for _, s := range j.ListSlots() {
		add(s)
	}
	if j.PerSlot() {
		for s := range slots {
			add(s)
		}
	}
	sort.Strings(ids)
	return slices.Compact(ids)
}

// memberKeysRead splits the keys a rule reads on members, one at a time, on
// a list or on each, by lane.
func memberKeysRead(j *rules.StandardEvaluator) (props, metrics []string) {
	for _, rs := range [][]rules.SlotRead{j.Reads(), j.ListReads(), j.EachReads()} {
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
