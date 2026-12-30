package rules

import "slices"

// Behind is one thing an alarm names (#3696): a member whose fault raised
// it, with the slot it fills ("" in none), or a slot alone (Member and ID
// empty) that raised it with no member at fault, as a slot short of
// components does.
type Behind struct {
	Slot, Member, ID string
}

// Behind is what raised a firing of a rule that reads its system whole: the
// slots, and the members in no slot, that fire the rule on their own, with
// every other slot's members free of faults. So a dead spare in one slot is
// not named for an outage another slot raised. In a slot that fires the
// rule, a faulty member (one with an open alarm that affects health, or a
// service that dropped the system) is named when the rule fires on its fault alone or stops firing without it;
// when no single one decides, each of them is named; and when the slot fires
// with every fault cleared, the slot is named alone. A rule nothing fires on
// its own (one that counts across slots) names every faulty member it reads.
//
// nil for a rule that reads no slot whole and no list: what it fires on is
// the member each slot binds. Pure.
func (j *StandardEvaluator) Behind(f Fill, vars map[string]float64) []Behind {
	if len(j.listSlots) == 0 && len(j.lists) == 0 {
		return nil
	}
	us := j.units(f)
	fires := func(u unit, ms []ListMember) bool {
		action, applies, err := j.DecideFill(u.alone(f, ms), vars)
		return err == nil && applies && action == Fire
	}
	var out []Behind
	for _, u := range us {
		if fires(u, u.members) {
			out = append(out, u.named(func(ms []ListMember) bool { return fires(u, ms) }, j.readsAlarms)...)
		}
	}
	if len(out) > 0 || !j.readsAlarms {
		return out
	}
	for _, u := range us {
		for _, m := range u.members {
			if m.faulty() {
				out = append(out, Behind{Slot: m.Slot, Member: m.Member, ID: m.ID})
			}
		}
	}
	return out
}

// unit is one slot's members, or one member in no slot (slot empty).
type unit struct {
	slot    string
	members []ListMember
}

// units are the parts of the system the rule reads: each slot it reads whole
// by name; with a list over the slots or the members, each slot in use, and
// with members, each slot not in use that has one; and with a list that
// holds them, each member in no slot.
func (j *StandardEvaluator) units(f Fill) []unit {
	var out []unit
	have := map[string]bool{}
	add := func(slot string, ms []ListMember) {
		if !have[slot] {
			have[slot] = true
			out = append(out, unit{slot, ms})
		}
	}
	for _, s := range j.listSlots {
		add(s, f.Slots[s].Members)
	}
	if j.lists[ListSlots] || j.lists[ListMembers] {
		for _, s := range f.InUse {
			add(s.Name, s.Members)
		}
	}
	if j.lists[ListMembers] {
		idle := map[string][]ListMember{}
		var order []string
		for _, m := range f.All {
			if m.Slot != "" && !have[m.Slot] {
				if idle[m.Slot] == nil {
					order = append(order, m.Slot)
				}
				idle[m.Slot] = append(idle[m.Slot], m)
			}
		}
		for _, s := range order {
			add(s, idle[s])
		}
	}
	if j.lists[ListMembers] || j.lists[ListUnslotted] {
		for _, m := range f.Unslotted {
			out = append(out, unit{"", []ListMember{m}})
		}
	}
	return out
}

// alone is f with only the unit in its lists, its members as ms gives them,
// and every other slot read by name free of faults.
func (u unit) alone(f Fill, ms []ListMember) Fill {
	g := Fill{Members: f.Members, System: f.System, SystemLost: f.SystemLost, Slots: map[string]SlotState{}, All: ms}
	for n, s := range f.Slots {
		if n == u.slot {
			s.Members = ms
		} else {
			s.Members = cleared(s.Members, func(ListMember) bool { return true })
		}
		g.Slots[n] = s
	}
	if u.slot == "" {
		g.Unslotted = ms
		return g
	}
	for _, s := range f.InUse {
		if s.Name == u.slot {
			s.Members = ms
			g.InUse = []SlotState{s}
		}
	}
	return g
}

// named is what a unit that fires the rule names.
func (u unit) named(fires func([]ListMember) bool, readsAlarms bool) []Behind {
	var faulty []ListMember
	for _, m := range u.members {
		if m.faulty() {
			faulty = append(faulty, m)
		}
	}
	if len(faulty) == 0 || !readsAlarms || fires(cleared(u.members, func(ListMember) bool { return true })) {
		if u.slot == "" {
			return []Behind{{Member: u.members[0].Member, ID: u.members[0].ID}}
		}
		return []Behind{{Slot: u.slot}}
	}
	var out []Behind
	for _, m := range faulty {
		only := cleared(u.members, func(o ListMember) bool { return o.ID != m.ID || o.Member != m.Member })
		without := cleared(u.members, func(o ListMember) bool { return o.ID == m.ID && o.Member == m.Member })
		if fires(only) || !fires(without) {
			out = append(out, Behind{Slot: u.slot, Member: m.Member, ID: m.ID})
		}
	}
	if len(out) == 0 {
		for _, m := range faulty {
			out = append(out, Behind{Slot: u.slot, Member: m.Member, ID: m.ID})
		}
	}
	return out
}

// cleared is ms with the faults of those which picks taken away.
func cleared(ms []ListMember, which func(ListMember) bool) []ListMember {
	out := slices.Clone(ms)
	for i := range out {
		if which(out[i]) {
			out[i].Effect = effectNone
			if out[i].Presence != "" {
				out[i].Presence = PresenceLive
			}
		}
	}
	return out
}
