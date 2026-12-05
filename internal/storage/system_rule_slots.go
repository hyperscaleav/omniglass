package storage

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/hyperscaleav/omniglass/internal/rules"
)

// A system's slots as a system event rule reads them (#3205, #3253): each
// slot of its standard with its members, and each way a rule's read slots are
// filled (one member per read slot).

// ruleMember is one member of a slot as a rule binds it.
type ruleMember struct {
	componentID, name, route string
}

// ruleSlot is one of a system's slots as its standard's rules read it:
// whether it counts (an unconditional slot, or a slot of its choice's active
// alternate), its expected input in force, and its members in position order.
type ruleSlot struct {
	name     string
	active   bool
	expected string
	members  []ruleMember
}

// systemRuleSlots resolves a conforming system's slots for its standard's
// rules: the standard's slots only (a rule names its standard's slots), each
// with the system's override of its expected input, its members and their
// routes, and whether it is active (the choice not taken is not).
func (p *PG) systemRuleSlots(ctx context.Context, q txQuerier, systemID string) (map[string]*ruleSlot, error) {
	rows, err := q.Query(ctx, `
		select r.name, coalesce(o.expected_input, r.expected_input, ''),
			coalesce(array_agg(c.id::text order by ra.position) filter (where c.id is not null), '{}'),
			coalesce(array_agg(c.name order by ra.position) filter (where c.id is not null), '{}'),
			coalesce(array_agg(coalesce(ra.route_instance, '') order by ra.position) filter (where c.id is not null), '{}')
		from system s
		join system_slot r on r.owner_kind = 'standard' and r.standard_id = s.standard_id
		left join system_slot_override o on o.system_id = s.id and o.slot_id = r.id
		left join system_slot_assignment ra on ra.system_id = s.id and ra.slot_id = r.id
		left join component c on c.id = ra.component_id
		where s.id = $1::uuid
		group by r.id, r.name, o.expected_input, r.expected_input`, systemID)
	if err != nil {
		return nil, fmt.Errorf("storage: rule slots of %s: %w", systemID, err)
	}
	out := map[string]*ruleSlot{}
	for rows.Next() {
		var s ruleSlot
		var ids, names, routes []string
		if err := rows.Scan(&s.name, &s.expected, &ids, &names, &routes); err != nil {
			rows.Close()
			return nil, fmt.Errorf("storage: scan rule slot: %w", err)
		}
		for i := range ids {
			s.members = append(s.members, ruleMember{componentID: ids[i], name: names[i], route: routes[i]})
		}
		s.active = true
		out[s.name] = &s
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// A slot on the choice not taken does not count (#626): the same fold
	// the system's health makes decides which alternate is active.
	resolved, err := p.resolveHealthSlots(ctx, q, systemID)
	if err != nil {
		return nil, err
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
	return out, nil
}

// memberValues reads members' current values of the keys a rule reads:
// each property series' newest observed or calculated value, and each
// metric series' newest sample, across its observers, by component, key and
// instance.
func (p *PG) memberValues(ctx context.Context, q txQuerier, componentIDs []string, j *rules.StandardEvaluator) (map[string]map[string]map[string]string, error) {
	var props, metrics []string
	for _, r := range j.Reads() {
		if r.Metric {
			metrics = append(metrics, r.Key)
		} else {
			props = append(props, r.Key)
		}
	}
	out, err := propertyMemberValues(ctx, q, componentIDs, props)
	if err != nil || len(metrics) == 0 || len(componentIDs) == 0 {
		return out, err
	}
	days, err := p.metricLane(ctx, q)
	if err != nil {
		return nil, err
	}
	rows, err := q.Query(ctx, `
		select distinct on (s.owner_id, t.name, s.instance) s.owner_id::text, t.name, s.instance, n.value::text
		from metric_series s join metric_type_in_effect() t on t.id = s.metric_type_id
		cross join lateral (`+metricNewestSQL("s.id", days)+`) n
		where s.owner_kind = 'component' and s.owner_id = any($1::uuid[]) and t.name = any($2::text[])
		  and `+liveInstanceSQL("s.instance", "s.source", "s.source_conduit_id", "'component'", "s.owner_id", "$3::text[]", "t.name", "$4::text[]")+`
		order by s.owner_id, t.name, s.instance, n.ts desc`, componentIDs, metrics, transportNames(), nativeKeys())
	if err != nil {
		return nil, fmt.Errorf("storage: member metric values: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var comp, key, inst, v string
		if err := rows.Scan(&comp, &key, &inst, &v); err != nil {
			return nil, fmt.Errorf("storage: scan member metric value: %w", err)
		}
		if out[comp] == nil {
			out[comp] = map[string]map[string]string{}
		}
		if out[comp][key] == nil {
			out[comp][key] = map[string]string{}
		}
		out[comp][key][inst] = v
	}
	return out, rows.Err()
}

func propertyMemberValues(ctx context.Context, q txQuerier, componentIDs, keys []string) (map[string]map[string]map[string]string, error) {
	out := map[string]map[string]map[string]string{}
	if len(componentIDs) == 0 || len(keys) == 0 {
		return out, nil
	}
	rows, err := q.Query(ctx, `
		select distinct on (p.component_id, t.name, p.instance) p.component_id::text, t.name, p.instance, p.value #>> '{}'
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
		if err := rows.Scan(&comp, &key, &inst, &v); err != nil {
			return nil, fmt.Errorf("storage: scan member value: %w", err)
		}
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

// slotFill is one way a rule's read slots are filled on a system: a member
// per slot. A multi-member slot is evaluated once per member, so a rule
// reading it has one fill per member (the architect's ruling of 2026-12-05),
// and the member is part of the firing's and the alarm's identity.
type slotFill struct {
	members map[string]ruleMember // slot -> member
	values  map[string]rules.SlotMember
	// missing is why the fill does not apply ("" when it does).
	missing string
}

// identity is the fill's part of its firing's and alarm's key: each read slot's
// member, by id, in slot order.
func (b slotFill) identity(slots []string) string {
	parts := make([]string, 0, len(slots))
	for _, s := range slots {
		if m, ok := b.members[s]; ok {
			parts = append(parts, s+"="+m.componentID)
		}
	}
	return strings.Join(parts, ",")
}

// fillsOf enumerates a rule's fills on a system: the product of its read
// slots' members. A read slot that is empty, or inactive (on the choice not
// taken), makes one fill that does not apply.
func fillsOf(j *rules.StandardEvaluator, slots map[string]*ruleSlot, values map[string]map[string]map[string]string) []slotFill {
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
		if b.missing == "" {
			b.missing = j.Missing(b.values)
		}
	}
	return out
}

// componentIDsOf lists the members of every slot a rule reads.
func componentIDsOf(j *rules.StandardEvaluator, slots map[string]*ruleSlot) []string {
	var ids []string
	for _, s := range j.SlotsRead() {
		if rs, ok := slots[s]; ok {
			for _, m := range rs.members {
				ids = append(ids, m.componentID)
			}
		}
	}
	sort.Strings(ids)
	return slices.Compact(ids)
}
