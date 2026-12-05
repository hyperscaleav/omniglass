package rules

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

// A calc reduce reads cascaded variables as criteria do (#3256): var["<name>"]
// binds the owner's number variables, the names read are known at compile,
// and a name the owner does not resolve holds the computation.
func TestCalcReduceReadsVariables(t *testing.T) {
	in := []TypedInput{{Alias: "t", Key: "temp", Lane: LaneMetric, ValueType: ValueNumber}}
	comp := mustCompile(t, OwnerComponent, in, CalcReduce{Expr: `max(t) - var["offset"] + var.base`}, ValueNumber)
	if got := comp.Variables(); !slices.Equal(got, []string{"base", "offset"}) {
		t.Fatalf("Variables = %v, want [base offset]", got)
	}
	if !comp.ReadsVariable("offset") || comp.ReadsVariable("other") || !comp.ReadsVariables() {
		t.Fatal("ReadsVariable disagrees with the reads")
	}
	got, err := comp.ReduceVars([][]any{{20.0, 25.0}}, map[string]float64{"offset": 3, "base": 1})
	if err != nil || got != 23.0 {
		t.Fatalf("ReduceVars = %v, %v; want 23", got, err)
	}
	if _, err := comp.ReduceVars([][]any{{20.0}}, map[string]float64{"base": 1}); err == nil || !strings.Contains(err.Error(), `"offset"`) {
		t.Fatalf("a variable the owner does not resolve: err = %v, want one naming offset", err)
	}

	sys := mustCompile(t, OwnerSystem, in, CalcReduce{Expr: `avg(t) * var["scale"]`}, ValueNumber)
	got, err = sys.ReduceSystemVars(nil, []CalcMember{{ID: "a", Name: "a", Values: [][]any{{2.0}}, Record: []any{2.0}},
		{ID: "b", Name: "b", Values: [][]any{{4.0}}, Record: []any{4.0}}}, map[string]float64{"scale": 10})
	if err != nil || got != 30.0 {
		t.Fatalf("ReduceSystemVars = %v, %v; want 30", got, err)
	}

	plain := mustCompile(t, OwnerComponent, in, CalcReduce{Expr: `max(t)`}, ValueNumber)
	if plain.ReadsVariables() {
		t.Fatal("a reduce reading no variable reports reads")
	}
	if got, err := plain.Reduce([][]any{{1.0}}); err != nil || got != 1.0 {
		t.Fatalf("Reduce with no variables = %v, %v", got, err)
	}

	_, err = CompileCalc(OwnerComponent, in, CalcReduce{Expr: `var[string(max(t))]`}, ValueNumber)
	var ce *CalcError
	if !errors.As(err, &ce) || ce.Field != "reduce.expr" {
		t.Fatalf("a variable not named by a constant: err = %v, want a reduce.expr refusal", err)
	}
	if err := CheckAlias("var"); err == nil {
		t.Fatal("var may not name an input: the site binds it")
	}
}
