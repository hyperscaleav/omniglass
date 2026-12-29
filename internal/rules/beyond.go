package rules

import (
	"slices"

	"github.com/expr-lang/expr/ast"

	"github.com/hyperscaleav/omniglass/internal/expression"
)

// What a rule reads beyond the values of keys (#4369). When the values a rule
// reads are lost with a link, what it holds is let go of only if it could have
// stood on nothing else. A member's alarm, a slot's counts and who is there are
// known without any value, so a rule that reads one of them may still be right.

// readBeyond places each thing a rule can read by a fixed name: true when an
// alarm can stand on it with no value of any key. A setting can't hold one up: it
// is what a value is compared with, and it is the same with the value and
// without. A name that is not here counts as true, so an alarm stays open when
// nobody has said.
var readBeyond = map[string]bool{
	// A slot read one member at a time. Its member is part of what the alarm is
	// about, so it never comes or goes under one.
	"slot." + DeclExpectedInput: false,
	"slot." + DeclRouteInstance: false,
	"slot." + DeclMember:        false,
	// A slot read whole. Its members are placed by how the list is read.
	"slot." + SlotName:       false,
	"slot." + SlotQuorum:     false,
	"slot." + SlotSatisfying: true,
	"slot." + SlotHealthy:    true,
	"slot." + SlotMembers:    false,
	// A list over the whole system leaves out a member with no value, so it can
	// always be worked out.
	ListMembers:   true,
	ListUnslotted: true,
	ListSlots:     true,
	// The fields of a member beside its keys.
	"member." + MemberName:        true,
	"member." + MemberSlot:        true,
	"member." + MemberAlarmEffect: true,
	"member." + MemberProductKind: true,
	"member." + MemberPresence:    true,
	// Read by key.
	"slot":          false,
	"system":        false,
	VariableBinding: false,
	// A member's record in a calc rule. Whether it has a value is placed by how
	// it is asked (asksForValue).
	"record.id":    true,
	"record.name":  true,
	"record.value": false,
	"record.has":   false,
}

func isBeyond(name string) bool {
	beyond, placed := readBeyond[name]
	return beyond || !placed
}

// criteriaReadBeyond is whether a system rule's criteria read anything beyond the
// values of keys. One that does not parse is refused elsewhere.
func criteriaReadBeyond(raw string) bool {
	root, _, err := expression.ParseTree(raw, parseEnv)
	if err != nil {
		return true
	}
	slots, _, _ := slotUses(raw)
	for _, u := range slots {
		if (slices.Contains(slotAggregates, u.field) || slices.Contains(standardDecls, u.field)) && isBeyond("slot."+u.field) {
			return true
		}
	}
	extra, _, _ := extraUses(raw)
	for _, u := range extra {
		if u.kind == "list" && isBeyond(u.source) || u.kind == "member" && slices.Contains(memberFields, u.field) && isBeyond("member."+u.field) {
			return true
		}
	}
	return countsMembers(parentsOf(root), func(n ast.Node, _ map[ast.Node]ast.Node) bool {
		return !slices.Contains(memberFields, n.(*ast.MemberNode).Property.(*ast.StringNode).Value)
	})
}

// calcReadsBeyond is criteriaReadBeyond for a system calc rule's reduce, whose
// members are records of id, name, value and has.
func calcReadsBeyond(raw string) bool {
	root, _, err := expression.ParseTree(raw, parseEnv)
	if err != nil {
		return true
	}
	parents := parentsOf(root)
	for n := range parents {
		if f, ok := recordField(n, parents); ok && (isBeyond("record."+f) || f == "has" && !asksForValue(n, parents)) {
			return true
		}
	}
	return countsMembers(parents, func(n ast.Node, parents map[ast.Node]ast.Node) bool {
		f, _ := recordField(n, parents)
		return f == "value" || f == "has"
	})
}

// recordField is the field a node reads off a member's record.
func recordField(n ast.Node, parents map[ast.Node]ast.Node) (string, bool) {
	m, ok := n.(*ast.MemberNode)
	if !ok {
		return "", false
	}
	f, ok := m.Property.(*ast.StringNode)
	if !ok || recordOf(m.Node, parents) == "" {
		return "", false
	}
	return f.Value, true
}

// countsMembers is whether an expression reads a list of members but through a
// value of each: how many there are (len), or a test that reads no key. byKey is
// whether a constant field of a record is, or leads to, the value of a key.
func countsMembers(parents map[ast.Node]ast.Node, byKey func(ast.Node, map[ast.Node]ast.Node) bool) bool {
	for n, parent := range parents {
		if b, ok := n.(*ast.BuiltinNode); ok && b.Name == "filter" || listOf(n, parents) == "" {
			continue
		}
		switch x := parent.(type) {
		case *ast.MemberNode: // one member, by its place in the list
			if x.Node == n && recordOf(x, parents) != "" {
				continue
			}
		case *ast.BuiltinNode:
			if len(x.Arguments) > 1 && x.Arguments[0] == n && readsKey(x.Arguments[1], parents, byKey) {
				continue
			}
		}
		return true
	}
	return false
}

// readsKey is whether a test over a list reads a key off its records.
func readsKey(test ast.Node, parents map[ast.Node]ast.Node, byKey func(ast.Node, map[ast.Node]ast.Node) bool) bool {
	if _, ok := recordField(test, parents); ok && byKey(test, parents) {
		return true
	}
	return slices.ContainsFunc(children(test), func(c ast.Node) bool { return readsKey(c, parents, byKey) })
}

// asksForValue is whether a record's has only guards the member's value, as in
// .has.power && .value.power == "on": then nothing is true of a member without
// one. Asked any other way, such as how many have none, the answer is known with
// no value at all.
func asksForValue(has ast.Node, parents map[ast.Node]ast.Node) bool {
	n := parents[has] // .has.<alias>
	for {
		switch p := parents[n].(type) {
		case *ast.PredicateNode:
			return true
		case *ast.BinaryNode:
			if p.Operator != "&&" && p.Operator != "and" {
				return false
			}
			n = p
		default:
			return false
		}
	}
}
