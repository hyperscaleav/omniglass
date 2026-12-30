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
// (expression.Partial). A list goes on without the member instead (leavesOut). A value that is missing for any other reason is not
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
func slotReadName(slot, key string) string { return "slot\x00" + slot + "\x00" + key }
func (x indexRef) readName(read string) string {
	return read + "\x00" + x.constant + "\x00" + x.routeSlot
}
func systemReadName(key string) string  { return "system\x00" + key }
func inputReadName(alias string) string { return "input\x00" + alias }

// criteriaRead names the key a node of a system rule's criteria reads on one member or
// on the system, "" when it reads none. A list leaves out what it has no value of.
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
			read := slotReadName(name.Value, key.Value)
			if at, ok := parents[n].(*ast.MemberNode); ok && at.Node == n {
				if ix, ok := indexRefOf(at.Property); ok {
					return ix.readName(read)
				}
			}
			return read
		}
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

// leavesOut is whether a list goes on without a member because its value of a key the
// rule reads on that list was removed. It is never unknown (architect ruling,
// 2026-12-30): an average of three is the average of the two left.
func (m ListMember) leavesOut(key string) bool {
	_, has := m.Values[key]
	return !has && m.Lost[key]
}

// memberDrops is whether a calc rule's members go on without one that lost each
// input: when the reduce reads the input off a member's record and never asks whether
// it has one (.has.x). A rule that asks says itself what to do without it.
func memberDrops(source string, aliases []string) []bool {
	out := make([]bool, len(aliases))
	tree, _, err := expression.ParseTree(source, parseEnv)
	if err != nil {
		return out // it compiled, so it parses
	}
	parents := parentsOf(tree)
	asks := make([]bool, len(aliases))
	for n := range parents {
		x, ok := n.(*ast.MemberNode)
		if !ok {
			continue
		}
		of, ok := x.Node.(*ast.MemberNode)
		alias, named := x.Property.(*ast.StringNode)
		if !ok || !named {
			continue
		}
		f, ok := of.Property.(*ast.StringNode)
		i := slices.Index(aliases, alias.Value)
		if !ok || i < 0 || recordOf(of.Node, parents) == "" {
			continue
		}
		out[i] = out[i] || f.Value == "value"
		asks[i] = asks[i] || f.Value == "has"
	}
	for i := range out {
		out[i] = out[i] && !asks[i]
	}
	return out
}

// leavesOut is whether a calc rule's members go on without one.
func (c *CalcProgram) leavesOut(m CalcMember) bool {
	for i, lost := range m.Lost {
		if lost && c.drops[i] && (m.Record == nil || m.Record[i] == nil) {
			return true
		}
	}
	return false
}

// shortened is whether a list the rule reads goes on without a member.
func (j *StandardEvaluator) shortened(f Fill) bool {
	short := func(rs []SlotRead, slot string, ms []ListMember) bool {
		return slices.ContainsFunc(rs, func(r SlotRead) bool {
			return r.Slot == slot && slices.ContainsFunc(ms, func(m ListMember) bool { return m.leavesOut(r.Key) })
		})
	}
	return slices.ContainsFunc(j.listSlots, func(s string) bool { return short(j.listReads, s, f.Slots[s].Members) }) ||
		short(j.memberReads, ListMembers, f.All) || short(j.memberReads, ListUnslotted, f.Unslotted) ||
		slices.ContainsFunc(f.InUse, func(s SlotState) bool { return short(j.memberReads, slotsMembersSource, s.Members) })
}

// lostReads names every read of one member or of the system whose value was removed.
func (j *StandardEvaluator) lostReads(f Fill) map[string]bool {
	var out map[string]bool // few fills lost anything, and this runs on every one
	add := func(name string) {
		if out == nil {
			out = map[string]bool{}
		}
		out[name] = true
	}
	for _, r := range j.reads {
		read := slotReadName(r.Slot, r.Key)
		if !r.Instanced {
			if len(j.RemovedOf(f, r)) > 0 {
				add(read)
			}
			continue
		}
		for _, ix := range j.indexes[r] {
			if slices.Contains(j.RemovedOf(f, r), ix.of(f.Members)) {
				add(ix.readName(read))
			}
		}
	}
	for _, r := range j.systemReads {
		if _, has := f.System[r.Key]; !has && f.SystemLost[r.Key] {
			add(systemReadName(r.Key))
		}
	}
	return out
}

// RemovedOf is the instances a read of one member needs whose value was removed, the
// empty one for a read that names none.
func (j *StandardEvaluator) RemovedOf(f Fill, r SlotRead) []string {
	m := f.Members[r.Slot]
	if len(m.Lost[r.Key]) == 0 {
		return nil
	}
	if !r.Instanced {
		if _, has := m.Values[r.Key]; !has && m.Lost[r.Key][""] {
			return []string{""}
		}
		return nil
	}
	var out []string
	for _, ix := range j.indexes[r] {
		inst := ix.of(f.Members)
		if _, has := m.Instances[r.Key][inst]; !has && m.Lost[r.Key][inst] {
			out = append(out, inst)
		}
	}
	return out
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
