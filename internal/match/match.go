// Package match reads a driver's match lines (#3760): expressions that say
// which component or system a record of a service is, such as
//
//	record["serial-number"] == component["serial-number"]
//	any(members, #["ucc-room-id"] == record["ucc-room-id"])
//
// Every line holds at least one equals between a field of the record and a
// field of the candidate that must be true for the line to be. The matching
// pass looks candidates up by that one pair, and evaluates the whole line on
// the few that come back, so it never compares every record with every
// component. Pure: no I/O.
package match

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/expr-lang/expr/ast"

	"github.com/hyperscaleav/omniglass/internal/expression"
	"github.com/hyperscaleav/omniglass/internal/relationship"
)

// Equal is one pair of fields a line says are equal.
type Equal struct{ Record, Candidate string }

// Line is one match line, compiled.
type Line struct {
	Source string
	// Kind is what the line matches a record to: component or system.
	Kind string
	// Lookup is the pair the pass looks candidates up by. With Members its
	// candidate field is on a component of the system, else on the candidate.
	Lookup  Equal
	Members bool
	// Whole says the lookup is all the line asks, so a candidate it finds
	// needs no further evaluation.
	Whole bool
	// RecordKeys and CandidateKeys are every field the line reads on each
	// side, sorted.
	RecordKeys, CandidateKeys []string
	// ownKeys are those of CandidateKeys read on the candidate itself, not on
	// one of its members.
	ownKeys []string

	program *expression.Program
}

// Candidate is a component or system as a line reads it: its own fields, and
// for a system the fields of each component in it.
type Candidate struct {
	Own     map[string]string
	Members []map[string]string
}

type componentInput struct {
	Record    map[string]string `expr:"record" doc:"what the service says of the record"`
	Component map[string]string `expr:"component" doc:"the current values on the component"`
}

type systemInput struct {
	Record  map[string]string   `expr:"record" doc:"what the service says of the record"`
	System  map[string]string   `expr:"system" doc:"the current values on the system"`
	Members []map[string]string `expr:"members" doc:"the current values on each component in the system"`
}

var (
	componentEnv = expression.MustEnv[componentInput](expression.Bool, expression.WithBuiltins(expression.CriteriaBuiltins()...), expression.WithSite("match"))
	systemEnv    = expression.MustEnv[systemInput](expression.Bool, expression.WithBuiltins(expression.CriteriaBuiltins()...), expression.WithSite("match"))
)

// ErrNotALookup is a line with no equals that must hold between the record and
// the candidate.
var ErrNotALookup = errors.New(`a match line needs one "equals" that must be true, between a field of the record and a field of what it matches, for example record["serial-number"] == component["serial-number"]`)

// Compile reads one line that matches a record to a kind.
func Compile(source, kind string) (*Line, error) {
	var env expression.Env
	switch kind {
	case relationship.KindComponent:
		env = componentEnv
	case relationship.KindSystem:
		env = systemEnv
	default:
		return nil, fmt.Errorf("a record matches a component or system, not %q", kind)
	}
	if strings.TrimSpace(source) == "" {
		return nil, errors.New("the match line is empty")
	}
	root, _, err := expression.ParseTree(source, env)
	if err != nil {
		return nil, err
	}
	l := &Line{Source: source, Kind: kind}
	w := &reads{}
	ast.Walk(&root, w)
	if w.err != nil {
		return nil, w.err
	}
	if l.program, err = expression.Compile(source, env); err != nil {
		return nil, err
	}
	l.RecordKeys, l.CandidateKeys, l.ownKeys = sorted(w.record), sorted(append(w.members, w.own...)), sorted(w.own)
	parts := conjuncts(root)
	for _, n := range parts {
		if e, members, whole, ok := equalOf(n); ok {
			l.Lookup, l.Members, l.Whole = e, members, whole && len(parts) == 1
			return l, nil
		}
	}
	return nil, ErrNotALookup
}

// Holds evaluates the whole line for one candidate. A field the line reads
// that the record does not have is no match, and so is one the candidate does
// not have, so two empty values never agree.
func (l *Line) Holds(record map[string]string, c Candidate) (bool, error) {
	for _, k := range l.RecordKeys {
		if record[k] == "" {
			return false, nil
		}
	}
	for _, k := range l.ownKeys {
		if c.Own[k] == "" {
			return false, nil
		}
	}
	var in any = systemInput{Record: record, System: c.Own, Members: c.Members}
	if l.Kind == relationship.KindComponent {
		in = componentInput{Record: record, Component: c.Own}
	}
	out, err := l.program.Run(in)
	if err != nil {
		return false, err
	}
	ok, _ := out.(bool)
	return ok, nil
}

// Reads reports whether the record has every field the line reads of it.
func (l *Line) Reads(record map[string]string) bool {
	return !slices.ContainsFunc(l.RecordKeys, func(k string) bool { return record[k] == "" })
}

func sorted(keys []string) []string {
	slices.Sort(keys)
	return slices.Compact(keys)
}

// reads collects the fields a line names on each side, and refuses a name.
type reads struct {
	record, own, members []string
	err                  error
}

func (r *reads) Visit(node *ast.Node) {
	m, ok := (*node).(*ast.MemberNode)
	if !ok || r.err != nil {
		return
	}
	side := sideOf(m.Node)
	if side == "" {
		return
	}
	key, ok := m.Property.(*ast.StringNode)
	if !ok {
		r.err = fmt.Errorf(`a match line names each field in quotes, for example %s["serial-number"]`, side)
		return
	}
	if isName(key.Value) {
		r.err = fmt.Errorf("a record is never matched by name, so a match line cannot read %s[%q]: compare a serial number, an address or an ID", side, key.Value)
		return
	}
	switch side {
	case "record":
		r.record = append(r.record, key.Value)
	case "#":
		r.members = append(r.members, key.Value)
	default:
		r.own = append(r.own, key.Value)
	}
}

// isName reports whether a key holds a name people give a thing. Two things
// can share one, so it never says they are the same.
func isName(key string) bool {
	return strings.HasSuffix(key, "name") || strings.HasSuffix(key, "label")
}

// sideOf names what a field is read on: record, component, system, or # for
// one of the members; empty for anything else.
func sideOf(n ast.Node) string {
	switch n := n.(type) {
	case *ast.IdentifierNode:
		switch n.Value {
		case "record", relationship.KindComponent, relationship.KindSystem:
			return n.Value
		}
	case *ast.PointerNode:
		if n.Name == "" {
			return "#"
		}
	}
	return ""
}

// conjuncts splits a tree at its top-level ands: each part must be true for
// the whole to be.
func conjuncts(n ast.Node) []ast.Node {
	if b, ok := n.(*ast.BinaryNode); ok && (b.Operator == "&&" || b.Operator == "and") {
		return append(conjuncts(b.Left), conjuncts(b.Right)...)
	}
	return []ast.Node{n}
}

// equalOf reads one conjunct as an equals between the record and the
// candidate, or an any over the system's members whose predicate holds one.
// whole says the equals is all there is of it.
func equalOf(n ast.Node) (e Equal, members, whole, ok bool) {
	if b, isAny := n.(*ast.BuiltinNode); isAny && b.Name == "any" && len(b.Arguments) == 2 {
		list, isList := b.Arguments[0].(*ast.IdentifierNode)
		pred, isPred := b.Arguments[1].(*ast.PredicateNode)
		if !isList || list.Value != "members" || !isPred {
			return Equal{}, false, false, false
		}
		parts := conjuncts(pred.Node)
		for _, c := range parts {
			if e, ok := pair(c, "#"); ok {
				return e, true, len(parts) == 1, true
			}
		}
		return Equal{}, false, false, false
	}
	for _, side := range []string{relationship.KindComponent, relationship.KindSystem} {
		if e, ok := pair(n, side); ok {
			return e, false, true, true
		}
	}
	return Equal{}, false, false, false
}

// pair reads n as record["a"] == <side>["b"], either way round.
func pair(n ast.Node, side string) (Equal, bool) {
	b, ok := n.(*ast.BinaryNode)
	if !ok || b.Operator != "==" {
		return Equal{}, false
	}
	for _, o := range [][2]ast.Node{{b.Left, b.Right}, {b.Right, b.Left}} {
		r, okR := field(o[0], "record")
		c, okC := field(o[1], side)
		if okR && okC {
			return Equal{Record: r, Candidate: c}, true
		}
	}
	return Equal{}, false
}

func field(n ast.Node, side string) (string, bool) {
	m, ok := n.(*ast.MemberNode)
	if !ok || sideOf(m.Node) != side {
		return "", false
	}
	k, ok := m.Property.(*ast.StringNode)
	if !ok {
		return "", false
	}
	return k.Value, true
}
