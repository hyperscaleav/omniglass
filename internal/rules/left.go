package rules

import (
	"reflect"
	"slices"
	"sync"

	"github.com/expr-lang/expr/ast"

	"github.com/hyperscaleav/omniglass/internal/expression"
)

// What a rule makes of a value that was removed (#4369): a link ended, or a service
// was deleted, and nothing gives the value now. The rule is evaluated on what is
// left. A part of it that needs the removed value is unknown, so it is never true
// just because the value is gone, and the rest still counts
// (expression.Partial). A value that is missing for any other reason is not
// removed, and the rule waits for it.

// leftOf is an expression ready to be evaluated on what is left, split the first
// time it is needed: few rules ever lose a value.
type leftOf func() (*expression.Partial, error)

func newLeft(raw string, env expression.Env, read func(ast.Node, map[ast.Node]ast.Node) string) leftOf {
	return sync.OnceValues(func() (*expression.Partial, error) {
		return expression.NewPartial(raw, env, func(root ast.Node) func(ast.Node) []string {
			parents := parentsOf(root)
			var under func(n ast.Node) []string
			under = func(n ast.Node) []string {
				var out []string
				if r := read(n, parents); r != "" {
					out = append(out, r)
				}
				for _, c := range children(n) {
					out = append(out, under(c)...)
				}
				return out
			}
			return under
		})
	})
}

// run evaluates the expression with the reads in lost unknown.
func (l leftOf) run(in any, lost map[string]bool) (out any, known bool, err error) {
	p, err := l()
	if err != nil {
		return nil, false, err
	}
	return p.Run(in, func(r string) bool { return lost[r] })
}

// The names of what a rule reads, for leftOf.
func slotReadName(slot, key string) string   { return "slot\x00" + slot + "\x00" + key }
func systemReadName(key string) string       { return "system\x00" + key }
func listReadName(source, key string) string { return "list\x00" + source + "\x00" + key }
func inputReadName(alias string) string      { return "input\x00" + alias }

// criteriaRead names the key a node of a system rule's criteria reads, "" when it
// reads none.
func criteriaRead(n ast.Node, parents map[ast.Node]ast.Node) string {
	m, ok := n.(*ast.MemberNode)
	if !ok {
		return ""
	}
	key, ok := m.Property.(*ast.StringNode)
	if !ok {
		return ""
	}
	switch x := m.Node.(type) {
	case *ast.IdentifierNode:
		if x.Value == "system" {
			return systemReadName(key.Value)
		}
	case *ast.MemberNode:
		id, ok := x.Node.(*ast.IdentifierNode)
		name, named := x.Property.(*ast.StringNode)
		if ok && named && id.Value == "slot" {
			return slotReadName(name.Value, key.Value)
		}
	}
	if src := recordOf(m.Node, parents); src != "" {
		return listReadName(src, key.Value)
	}
	return ""
}

// inputRead names the input a node of a calc rule's reduce reads the value of: by
// its alias, or off a member's record. Whether a member has a value (.has.x) is
// known without one.
func inputRead(aliases []string) func(ast.Node, map[ast.Node]ast.Node) string {
	return func(n ast.Node, parents map[ast.Node]ast.Node) string {
		switch x := n.(type) {
		case *ast.IdentifierNode:
			if slices.Contains(aliases, x.Value) {
				return inputReadName(x.Value)
			}
		case *ast.MemberNode:
			of, ok := x.Node.(*ast.MemberNode)
			alias, named := x.Property.(*ast.StringNode)
			if !ok || !named {
				return ""
			}
			if f, ok := of.Property.(*ast.StringNode); ok && f.Value == "value" && recordOf(of.Node, parents) != "" {
				return inputReadName(alias.Value)
			}
		}
		return ""
	}
}

// listLoss is what a rule does about a member of a list whose value was removed.
type listLoss int

const (
	listWaits     listLoss = iota // as for any value that is missing
	listLeavesOut                 // the list goes on without the member
	listUnknown                   // what is asked of the list is unknown
)

// lostOnList is what a rule does about a removed value of a key it reads on a
// member of a list. The one place that says so.
func (j *StandardEvaluator) lostOnList(m ListMember, key string) (loss listLoss, lost bool) {
	_, has := m.Values[key]
	return j.onList, !has && m.Lost[key]
}

// lostReads names every read of a fill whose value was removed.
func (j *StandardEvaluator) lostReads(f Fill) map[string]bool {
	var out map[string]bool // few fills lost anything, and this runs on every one
	add := func(name string) {
		if out == nil {
			out = map[string]bool{}
		}
		out[name] = true
	}
	for _, r := range j.reads {
		if f.Members[r.Slot].lost(r) {
			add(slotReadName(r.Slot, r.Key))
		}
	}
	for _, r := range j.systemReads {
		if _, has := f.System[r.Key]; !has && f.SystemLost[r.Key] {
			add(systemReadName(r.Key))
		}
	}
	list := func(source string, rs []SlotRead, slot string, ms []ListMember) {
		for _, r := range rs {
			if r.Slot != slot {
				continue
			}
			for _, m := range ms {
				if loss, lost := j.lostOnList(m, r.Key); lost && loss == listUnknown {
					add(listReadName(source, r.Key))
				}
			}
		}
	}
	for _, s := range j.listSlots {
		list(slotSource(s), j.listReads, s, f.Slots[s].Members)
	}
	list(ListMembers, j.memberReads, ListMembers, f.All)
	list(ListUnslotted, j.memberReads, ListUnslotted, f.Unslotted)
	for _, s := range f.InUse {
		list(slotsMembersSource, j.memberReads, slotsMembersSource, s.Members)
	}
	return out
}

// lost is whether a member's value of a key was removed.
func (m SlotMember) lost(r SlotRead) bool {
	if r.Instanced {
		return len(m.Instances[r.Key]) == 0 && m.Lost[r.Key]
	}
	_, has := m.Values[r.Key]
	return !has && m.Lost[r.Key]
}

// decideLeft decides a fill some of whose values were removed. The rule fires when
// what is left shows it does. When it can't be shown without a removed value, the
// cause is gone and it clears. Else what is left shows it does not fire, and its
// clear criteria decide, unless they need a removed value, when it clears too.
// needed is whether it clears for want of a removed value.
func (j *StandardEvaluator) decideLeft(in any, lost map[string]bool) (action Action, needed bool, err error) {
	fires, known, err := j.fireLeft.run(in, lost)
	if err != nil {
		return Hold, false, err
	}
	switch {
	case !known:
		return Clear, true, nil
	case fires == true:
		return Fire, false, nil
	case j.clearLeft == nil:
		return Clear, false, nil
	}
	clears, known, err := j.clearLeft.run(in, lost)
	if err != nil {
		return Hold, false, err
	}
	if !known || clears == true {
		return Clear, !known, nil
	}
	return Hold, false, nil
}

// ReduceLeft works out a calc rule's output on what is left, when the inputs that
// have no value lost it with a link: lost is whether input i did. known is false
// when the output needs one of them. The rest is as Reduce, or as ReduceSystemVars
// for a system's rule.
func (c *CalcProgram) ReduceLeft(own []any, members []CalcMember, vars map[string]float64, lost []bool) (out any, known bool, err error) {
	if err := c.checkVars(vars); err != nil {
		return nil, false, err
	}
	names := map[string]bool{}
	for i, in := range c.inputs {
		if lost[i] {
			names[inputReadName(in.Alias)] = true
		}
	}
	var in reflect.Value
	if c.ownerKind == OwnerSystem {
		in, err = c.systemInput(own, members, vars, lost)
	} else {
		in, err = c.input(members[0].Values, vars, lost)
	}
	if err != nil {
		return nil, false, err
	}
	v, known, err := c.left.run(in.Interface(), names)
	if err != nil || !known {
		return nil, false, err
	}
	out, err = c.finish(v, nil)
	return out, err == nil, err
}
