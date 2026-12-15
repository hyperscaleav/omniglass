package rules

import (
	"slices"
	"sort"

	"github.com/expr-lang/expr/ast"

	"github.com/hyperscaleav/omniglass/internal/expression"
)

// A system rule reads more than one member at a time (#3655, #1002):
//
//	slot.<name>.members        the slot's members, a list of records:
//	                           m["<key>"] a member's current value, m.satisfying
//	                           whether it counts toward the slot
//	slot.<name>.satisfying     how many members count (have no open outage alarm)
//	slot.<name>.quorum         how many the slot needs
//	slot.<name>.assigned_to    the members' names, a list
//	slot.<name>.impact         what the slot's failure means (outage, degraded, none)
//	each                       the slot a per-slot rule is checking: the same
//	                           fields, and each.name
//	system["<key>"]            the system's own current value of a key, such as
//	                           a calc rule's output on it
//
// A list is folded with the list functions the site admits: sum over a
// predicate and len make an average (sum(slot.temps.members, #["temperature"])
// / len(slot.temps.members)), count and filter count, any and all test.

// The fields a slot reads as a whole, not as one member.
const (
	SlotMembers    = "members"
	SlotSatisfying = "satisfying"
	SlotQuorum     = "quorum"
	SlotAssignedTo = "assigned_to"
	SlotImpact     = "impact"
	// EachName is the name of the slot a per-slot rule is checking.
	EachName = "name"
)

var slotAggregates = []string{SlotAssignedTo, SlotImpact, SlotMembers, SlotQuorum, SlotSatisfying}

// ListMember is one member of a slot as a list read sees it: who it is,
// whether it counts toward the slot, and its current values (at the empty
// instance) of the keys the rule reads on the list.
type ListMember struct {
	Member     string
	Satisfying bool
	Values     map[string]string
}

// SlotState is a slot as a list read and a per-slot rule see it: its
// members in position order, the quorum and impact in force.
type SlotState struct {
	Name    string
	Members []ListMember
	Quorum  int
	Impact  string
}

// Satisfying counts the members that count toward the slot.
func (s SlotState) Satisfying() int {
	n := 0
	for _, m := range s.Members {
		if m.Satisfying {
			n++
		}
	}
	return n
}

// Fill is everything one evaluation of a rule reads: a member per slot read
// one member at a time (Members), each slot read whole (Slots; a slot that is
// empty or on the choice not taken is absent), the slot a per-slot rule
// checks (Each), and the system's own values (System).
type Fill struct {
	Members map[string]SlotMember
	Slots   map[string]SlotState
	Each    *SlotState
	System  map[string]string
}

// listSource is where a member record comes from: a slot's members list
// ("slot:<name>") or each's ("each").
const eachSource = "each"

func slotSource(name string) string { return "slot:" + name }

// extraUse is one read of the forms a list read adds: a key or satisfying on
// a member record (source set), a field of each, or a key of the system.
type extraUse struct {
	kind   string // "member", "each", "system"
	source string // a member read's list
	field  string // the key, or the field of each
	node   ast.Node
}

// extraUses walks an expression for every read of each, system and a member
// record. A member record is reached through a list function's predicate
// (#["key"], .satisfying) or by index (slot.x.members[0]["key"]); one whose
// list the walk cannot trace is left to the compile's type check.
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
			if x.Value != eachSource && x.Value != "system" {
				continue
			}
			m, ok := parent.(*ast.MemberNode)
			if !ok || m.Node != n {
				if x.Value == "system" {
					bad = posError(source, n, `the system is read by key: system["<key>"]`)
				} else {
					bad = posError(source, n, "each is read by field: each.members, each.satisfying, each.quorum, each.assigned_to, each.impact or each.name")
				}
				continue
			}
			f, ok := m.Property.(*ast.StringNode)
			if !ok {
				bad = posError(source, m.Property, "%s is read by a constant name", x.Value)
				continue
			}
			kind := "each"
			if x.Value == "system" {
				kind = "system"
			}
			uses = append(uses, extraUse{kind: kind, field: f.Value, node: f})
		case *ast.MemberNode:
			key, ok := x.Property.(*ast.StringNode)
			if !ok {
				continue
			}
			var src string
			switch base := x.Node.(type) {
			case *ast.PointerNode:
				if base.Name != "" {
					continue
				}
				src = predicateList(n, parents)
			case *ast.MemberNode:
				if _, ok := base.Property.(*ast.IntegerNode); ok {
					src = listOf(base.Node)
				}
			}
			if src != "" {
				uses = append(uses, extraUse{kind: "member", source: src, field: key.Value, node: key})
			}
		}
	}
	sort.Slice(uses, func(i, j int) bool { return uses[i].node.Location().From < uses[j].node.Location().From })
	return uses, source, bad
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
			return listOf(b.Arguments[0])
		}
		return ""
	}
	return ""
}

// listOf names the members list an expression is: slot.<name>.members,
// each.members, or a filter over one; "" for anything else.
func listOf(n ast.Node) string {
	switch x := n.(type) {
	case *ast.MemberNode:
		f, ok := x.Property.(*ast.StringNode)
		if !ok || f.Value != SlotMembers {
			return ""
		}
		switch base := x.Node.(type) {
		case *ast.IdentifierNode:
			if base.Value == eachSource {
				return eachSource
			}
		case *ast.MemberNode:
			id, ok := base.Node.(*ast.IdentifierNode)
			name, ok2 := base.Property.(*ast.StringNode)
			if ok && ok2 && id.Value == "slot" {
				return slotSource(name.Value)
			}
		}
	case *ast.BuiltinNode:
		if x.Name == "filter" && len(x.Arguments) > 0 {
			return listOf(x.Arguments[0])
		}
	}
	return ""
}

// ListReads are the keys the rule reads on slots' members lists, by slot:
// indexed so a member's sample of one marks its systems.
func (j *StandardEvaluator) ListReads() []SlotRead { return slices.Clone(j.listReads) }

// EachReads are the keys a per-slot rule reads on each.members: indexed for
// any slot.
func (j *StandardEvaluator) EachReads() []SlotRead { return slices.Clone(j.eachReads) }

// SystemReads are the keys the rule reads on its system (Slot empty).
func (j *StandardEvaluator) SystemReads() []SlotRead { return slices.Clone(j.systemReads) }

// ListSlots are the slots the rule reads whole (a list or a count), sorted.
func (j *StandardEvaluator) ListSlots() []string { return slices.Clone(j.listSlots) }

// PerSlot reports whether the rule runs once per slot, reading it as each.
func (j *StandardEvaluator) PerSlot() bool { return j.perSlot }

// ReadsSatisfying reports whether the rule reads whether members count
// toward a slot: what a member's outage alarm moves.
func (j *StandardEvaluator) ReadsSatisfying() bool { return j.satisfying }

// ReadsSlots reports whether the rule reads any slot at all, one member at a
// time, whole, or as each: a rule reading only its system's own values reads
// none.
func (j *StandardEvaluator) ReadsSlots() bool {
	return len(j.slots) > 0 || len(j.listSlots) > 0 || j.perSlot
}
