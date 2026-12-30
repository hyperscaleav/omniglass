package rules

import (
	"slices"
	"sort"

	"github.com/expr-lang/expr/ast"

	"github.com/hyperscaleav/omniglass/internal/expression"
)

// A system rule reads its system whole (#3655, #3696, #1002):
//
//	members                    every component in the system, in a slot or not,
//	                           and each child system that fills a slot: a list of
//	                           records, m.name, m.slot ("" in none),
//	                           m.alarm_effect, m.product_kind, m.presence, and
//	                           m["<key>"] a current value
//	unslotted                  those of them in no slot
//	slots                      the slots in use, a list of records: name, quorum,
//	                           satisfying, healthy and members
//	slot.<name>.members        one slot's members, and its other fields the same
//	system["<key>"]            the system's own current value of a key, such as
//	                           a calc rule's output on it
//
// alarm_effect is the strongest health effect among a member's open alarms
// (outage, degraded or none). product_kind is what its product is (device, app
// or service). presence is whether a service that fills a slot still lists this
// system among its records (#3756). satisfying counts a slot's members that
// work: no open alarm that means outage, and not dropped by the service.
// healthy counts those of them with no alarm that means degraded either. A list is folded with the list functions the site admits: sum
// over a predicate and len make an average (sum(slot.temps.members,
// #["temperature"]) / len(slot.temps.members)), count and filter count, any
// and all test.

// The fields of a slot read whole, not as one member.
const (
	SlotName       = "name"
	SlotQuorum     = "quorum"
	SlotSatisfying = "satisfying"
	SlotHealthy    = "healthy"
	SlotMembers    = "members"
)

var slotAggregates = []string{SlotHealthy, SlotMembers, SlotName, SlotQuorum, SlotSatisfying}

// The fields a member record has beside its keys.
const (
	MemberName        = "name"
	MemberSlot        = "slot"
	MemberAlarmEffect = "alarm_effect"
	MemberProductKind = "product_kind"
	MemberPresence    = "presence"
)

var memberFields = []string{MemberAlarmEffect, MemberName, MemberPresence, MemberProductKind, MemberSlot}

// KindService is the product kind of a service, the one the shipped rules tell
// from the rest.
const KindService = "service"

// What a member's presence reads. PresenceUnknown is a service with an open
// alarm that means outage: one that is down cannot be said to have dropped
// anything. A member that fills no slot through a link reads empty.
const (
	PresenceLive    = "live"
	PresenceMissing = "missing"
	PresenceUnknown = "unknown"
)

// The lists over the whole system.
const (
	ListMembers   = "members"
	ListUnslotted = "unslotted"
	ListSlots     = "slots"
)

// The health effects of an alarm, strongest last (health.Effect*).
const (
	effectNone     = "none"
	effectDegraded = "degraded"
	effectOutage   = "outage"
)

// ListMember is one member as a list read sees it: who it is (ID is the
// caller's own, carried to what Behind names), the slot it fills ("" for
// none), the strongest health effect among its open alarms ("" reads as
// none), its product's kind ("" for a system in the slot), what its service last
// said of this system's record (PresenceLive or PresenceMissing, "" for a member
// that is there through no link), and its current values (at the empty instance) of the keys the rule
// reads on the list. Lost is the keys whose value was removed (left.go).
type ListMember struct {
	ID, Member, Slot string
	Effect           string
	Kind, Presence   string
	Values           map[string]string
	Lost             map[string]bool
}

func (m ListMember) effect() string {
	if m.Effect == "" {
		return effectNone
	}
	return m.Effect
}

// presence is what a rule reads: nothing can be said of what a service that is
// down lists.
func (m ListMember) presence() string {
	if m.Presence != "" && m.effect() == effectOutage {
		return PresenceUnknown
	}
	return m.Presence
}

// works is whether the member does its part in its slot: no open alarm on it
// means outage, and it is no service that dropped the system.
func (m ListMember) works() bool {
	return m.effect() != effectOutage && m.presence() != PresenceMissing
}

// faulty is whether something is wrong with the member: an open alarm that
// affects health, or a service that dropped the system.
func (m ListMember) faulty() bool { return m.effect() != effectNone || !m.works() }

// SlotState is a slot as a list read sees it: its members in position order
// and the quorum in force.
type SlotState struct {
	Name    string
	Members []ListMember
	Quorum  int
}

// Satisfying counts the members that work.
func (s SlotState) Satisfying() int {
	n := 0
	for _, m := range s.Members {
		if m.works() {
			n++
		}
	}
	return n
}

// Healthy counts the members with nothing wrong: they work, and have no open
// alarm that means degraded.
func (s SlotState) Healthy() int {
	n := 0
	for _, m := range s.Members {
		if !m.faulty() {
			n++
		}
	}
	return n
}

// Fill is everything one evaluation of a rule reads: a member per slot read
// one member at a time (Members), each slot read whole by name (Slots; a
// slot that is empty or on the choice not taken is absent), the lists over
// the whole system (All, Unslotted and InUse, the slots in use, an empty one
// among them), and the system's own values (System), with the keys whose value
// was removed (SystemLost). Missing is whether a member of a list had a value of what
// the rule reads there (QuietInLists) and has none now, for another reason than a
// removal. It is asked only when a part of the rule fails to run; nil is no.
type Fill struct {
	Members    map[string]SlotMember
	Slots      map[string]SlotState
	All        []ListMember
	Unslotted  []ListMember
	InUse      []SlotState
	System     map[string]string
	SystemLost map[string]bool
	Missing    func() bool
}

// slotSource names a slot's members list as a source of member records;
// slotsMembersSource the members of a slot of slots. The other two sources
// are the lists themselves.
func slotSource(name string) string { return "slot:" + name }

const slotsMembersSource = "slots.members"

// extraUse is one read of the forms a list read adds: a list over the whole
// system ("list", source its name), a field of a slot of slots ("slot"), a
// key or field on a member record ("member", source its list), or a key of
// the system ("system").
type extraUse struct {
	kind   string
	source string
	field  string
	node   ast.Node
}

// extraUses walks an expression for every read of a list over the whole
// system, of a record of one, and of the system. A record is reached through
// a list function's predicate (#["key"], .alarm_effect) or by index
// (members[0]["key"]); one whose list the walk cannot trace is left to the
// compile's type check.
func extraUses(raw string) ([]extraUse, string, *expression.Error) {
	root, source, err := expression.ParseTree(raw, parseEnv)
	if err != nil {
		return nil, source, nil // slotUses reports a parse error
	}
	parents := parentsOf(root)
	var uses []extraUse
	var bad *expression.Error
	for n, parent := range parents {
		switch x := n.(type) {
		case *ast.IdentifierNode:
			switch x.Value {
			case ListMembers, ListUnslotted, ListSlots:
				uses = append(uses, extraUse{kind: "list", source: x.Value, node: n})
				continue
			case "system":
			default:
				continue
			}
			m, ok := parent.(*ast.MemberNode)
			if !ok || m.Node != n {
				bad = posError(source, n, `the system is read by key: system["<key>"]`)
				continue
			}
			f, ok := m.Property.(*ast.StringNode)
			if !ok {
				bad = posError(source, m.Property, "system is read by a constant name")
				continue
			}
			uses = append(uses, extraUse{kind: "system", field: f.Value, node: f})
		case *ast.MemberNode:
			key, ok := x.Property.(*ast.StringNode)
			if !ok {
				continue
			}
			switch src := recordOf(x.Node, parents); src {
			case "":
			case ListSlots:
				uses = append(uses, extraUse{kind: "slot", field: key.Value, node: key})
			default:
				uses = append(uses, extraUse{kind: "member", source: src, field: key.Value, node: key})
			}
		}
	}
	sort.Slice(uses, func(i, j int) bool { return uses[i].node.Location().From < uses[j].node.Location().From })
	return uses, source, bad
}

// recordOf is the list whose record an expression is: the element a
// predicate walks (#), or a list indexed by a number; "" for anything else.
func recordOf(n ast.Node, parents map[ast.Node]ast.Node) string {
	switch x := n.(type) {
	case *ast.PointerNode:
		if x.Name == "" {
			return predicateList(n, parents)
		}
	case *ast.MemberNode:
		if _, ok := x.Property.(*ast.IntegerNode); ok {
			return listOf(x.Node, parents)
		}
	}
	return ""
}

// parentsOf maps every node of a tree to its parent.
func parentsOf(root ast.Node) map[ast.Node]ast.Node {
	parents := map[ast.Node]ast.Node{}
	var walk func(n, parent ast.Node)
	walk = func(n, parent ast.Node) {
		if n == nil {
			return
		}
		parents[n] = parent
		for _, c := range children(n) {
			walk(c, n)
		}
	}
	walk(root, nil)
	return parents
}

// predicateList is the list a pointer's predicate walks: the first argument
// of the list function whose predicate holds n, "" when not a members list.
func predicateList(n ast.Node, parents map[ast.Node]ast.Node) string {
	for p := parents[n]; p != nil; p = parents[p] {
		if _, ok := p.(*ast.PredicateNode); !ok {
			continue
		}
		if b, ok := parents[p].(*ast.BuiltinNode); ok && len(b.Arguments) > 0 {
			return listOf(b.Arguments[0], parents)
		}
		return ""
	}
	return ""
}

// listOf names the list an expression is: one over the whole system,
// slot.<name>.members, the members of a slot of slots, or a filter over any
// of them; "" for anything else.
func listOf(n ast.Node, parents map[ast.Node]ast.Node) string {
	switch x := n.(type) {
	case *ast.IdentifierNode:
		switch x.Value {
		case ListMembers, ListUnslotted, ListSlots:
			return x.Value
		}
	case *ast.MemberNode:
		f, ok := x.Property.(*ast.StringNode)
		if !ok || f.Value != SlotMembers {
			return ""
		}
		if recordOf(x.Node, parents) == ListSlots {
			return slotsMembersSource
		}
		if base, ok := x.Node.(*ast.MemberNode); ok {
			id, ok := base.Node.(*ast.IdentifierNode)
			name, ok2 := base.Property.(*ast.StringNode)
			if ok && ok2 && id.Value == "slot" {
				return slotSource(name.Value)
			}
		}
	case *ast.BuiltinNode:
		if x.Name == "filter" && len(x.Arguments) > 0 {
			return listOf(x.Arguments[0], parents)
		}
	}
	return ""
}

// ListReads are the keys the rule reads on slots' members lists, by slot:
// indexed so a member's sample of one marks its systems.
func (j *StandardEvaluator) ListReads() []SlotRead { return slices.Clone(j.listReads) }

// MemberReads are the keys the rule reads on the members of a list over the
// whole system (Slot empty, each once): indexed for any member.
func (j *StandardEvaluator) MemberReads() []SlotRead {
	seen := map[string]bool{}
	var out []SlotRead
	for _, r := range j.memberReads {
		if !seen[r.Key] {
			seen[r.Key] = true
			out = append(out, SlotRead{Key: r.Key, Metric: r.Metric})
		}
	}
	return out
}

// SystemReads are the keys the rule reads on its system (Slot empty).
func (j *StandardEvaluator) SystemReads() []SlotRead { return slices.Clone(j.systemReads) }

// ListSlots are the slots the rule reads whole by name, sorted.
func (j *StandardEvaluator) ListSlots() []string { return slices.Clone(j.listSlots) }

// ReadsLists reports whether the rule reads a list over the whole system:
// members, unslotted or slots.
func (j *StandardEvaluator) ReadsLists() bool { return len(j.lists) > 0 }

// ReadsAlarms reports whether the rule reads its members' open alarms:
// alarm_effect, satisfying, healthy or presence (an outage says nothing can be
// told of what a service lists).
func (j *StandardEvaluator) ReadsAlarms() bool { return j.readsAlarms }

// ReadsSlots reports whether the rule reads any member at all, one at a
// time, a slot whole, or a list over the system: a rule reading only its
// system's own values reads none.
func (j *StandardEvaluator) ReadsSlots() bool {
	return len(j.slots) > 0 || len(j.listSlots) > 0 || len(j.lists) > 0
}
