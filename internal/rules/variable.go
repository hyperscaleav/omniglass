package rules

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/expr-lang/expr/ast"

	"github.com/hyperscaleav/omniglass/internal/expression"
)

// A criteria reads a cascaded variable (#3255) as var["<name>"] (var.<name>
// for a name with no hyphen), resolved for the owner being evaluated: a
// component's cascade for a component event rule, a system's for a system
// event rule. var binds the owner's number variables (int and float) by
// name, so a threshold one room changes is a variable the rule reads. The
// name is always a constant, so the variables a rule reads are known at
// save: the save checks them against the variable catalog and records them,
// and a variable write finds the rules to evaluate again by them.

// VariableBinding is the binding a criteria reads variables through.
const VariableBinding = "var"

// VariableRead is one read of a variable in a criteria: which criteria, the
// variable's name, and the 1-based line and column of the read.
type VariableRead struct {
	Field  string
	Name   string
	Line   int
	Column int
}

// variableUse is one read of var as the walk finds it: the name, and the
// node the read starts at.
type variableUse struct {
	name string
	node ast.Node
}

// variableUses walks an expression for every read of var; a read that is
// not by a constant name is the refusal, at its position.
func variableUses(raw string) ([]variableUse, string, *expression.Error) {
	root, source, err := expression.ParseTree(raw, parseEnv)
	if err != nil {
		var ee *expression.Error
		if errors.As(err, &ee) {
			return nil, source, ee
		}
		return nil, source, &expression.Error{Phase: expression.PhaseParse, Line: 1, Column: 1, Message: err.Error()}
	}
	var uses []variableUse
	var bad *expression.Error
	var walk func(n, parent ast.Node)
	walk = func(n, parent ast.Node) {
		if n == nil || bad != nil {
			return
		}
		if id, ok := n.(*ast.IdentifierNode); ok && id.Value == VariableBinding {
			m, ok := parent.(*ast.MemberNode)
			if !ok || m.Node != n {
				bad = posError(source, n, `var is read by a variable's name: var["<name>"]`)
				return
			}
			name, ok := m.Property.(*ast.StringNode)
			if !ok {
				bad = posError(source, n, `a variable is named by a constant: var["<name>"]`)
				return
			}
			uses = append(uses, variableUse{name: name.Value, node: n})
		}
		for _, c := range children(n) {
			walk(c, n)
		}
	}
	walk(root, nil)
	return uses, source, bad
}

// VariableReads lists the variables a criteria's expression reads, in source
// order, each read with its position; a read not by a constant name is the
// *CriteriaError the compile gives.
func VariableReads(field, source string) ([]VariableRead, error) {
	if strings.TrimSpace(source) == "" {
		return nil, nil
	}
	uses, src, bad := variableUses(source)
	if bad != nil {
		return nil, &CriteriaError{Field: field, Err: bad}
	}
	out := make([]VariableRead, 0, len(uses))
	for _, u := range uses {
		e := posError(src, u.node, "")
		out = append(out, VariableRead{Field: field, Name: u.name, Line: e.Line, Column: e.Column})
	}
	return out, nil
}

// CriteriaVariableReads is VariableReads over a rule's criteria, lowered (a
// short form reads no variable), the fire criteria's first.
func CriteriaVariableReads(fire Criteria, clear *Criteria) ([]VariableRead, error) {
	out, err := VariableReads("fire_criteria", fire.Expr)
	if err != nil || clear == nil {
		return out, err
	}
	more, err := VariableReads("clear_criteria", clear.Expr)
	return append(out, more...), err
}

// VariableFault is a refusal of one variable read, in the criteria fault
// shape: the field, and the read's line and column.
func VariableFault(r VariableRead, format string, args ...any) error {
	return &CriteriaError{Field: r.Field, Err: &expression.Error{Phase: expression.PhaseType, Line: r.Line, Column: r.Column,
		Message: fmt.Sprintf(format, args...)}}
}

// variableNames is the sorted, distinct names among reads.
func variableNames(reads ...[]variableUse) []string {
	var out []string
	for _, rs := range reads {
		for _, r := range rs {
			out = append(out, r.name)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// missingVariable is the first of names vars does not hold, "" when it holds
// them all.
func missingVariable(names []string, vars map[string]float64) string {
	for _, n := range names {
		if _, ok := vars[n]; !ok {
			return n
		}
	}
	return ""
}
