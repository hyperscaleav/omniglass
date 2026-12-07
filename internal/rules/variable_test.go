package rules_test

import (
	"errors"
	"reflect"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/expression"
	"github.com/hyperscaleav/omniglass/internal/rules"
)

// A criteria reading var["<name>"] judges each sample by the value the
// caller resolved for the sample's owner, so one rule fires in one room and
// not in another at the same reading (#3255).
func TestCriteriaReadTheOwnersVariable(t *testing.T) {
	t.Parallel()
	j, err := rules.Compile(rules.LaneMetric, "", rules.Criteria{Expr: `value > var["max-temperature"]`}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name string
		max  float64
		want rules.Action
	}{
		{"a room at 80 fires at 85", 80, rules.Fire},
		{"a room at 90 clears at 85", 90, rules.Clear},
	} {
		got, err := j.Decide(rules.Sample{Value: 85.0, Variables: map[string]float64{"max-temperature": c.max}})
		if err != nil || got != c.want {
			t.Errorf("%s: Decide = %v, %v; want %v", c.name, got, err, c.want)
		}
	}
}

// A variable that resolves to nothing for the owner leaves the rule unable to
// judge there: it holds, with the variable named, rather than reading a zero.
func TestAVariableThatDoesNotResolveHolds(t *testing.T) {
	t.Parallel()
	j, err := rules.Compile(rules.LaneMetric, "", rules.Criteria{Expr: `value > var["max-temperature"]`}, nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err := j.Decide(rules.Sample{Value: 85.0, Variables: map[string]float64{"other": 1}})
	if got != rules.Hold || err == nil {
		t.Fatalf("Decide = %v, %v; want Hold with an error", got, err)
	}
}

// A judge names the variables its criteria read, fire and clear together,
// sorted, each once: what the read index records at save.
func TestAJudgeNamesTheVariablesItReads(t *testing.T) {
	t.Parallel()
	clear := rules.Criteria{Expr: `value < var["max-temperature"] - var.hysteresis`}
	j, err := rules.Compile(rules.LaneMetric, "", rules.Criteria{Expr: `value > var["max-temperature"]`}, &clear)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := j.Variables(), []string{"hysteresis", "max-temperature"}; !reflect.DeepEqual(got, want) {
		t.Errorf("Variables() = %v, want %v", got, want)
	}
	if !j.ReadsVariables() || !j.ReadsVariable("hysteresis") || j.ReadsVariable("max") {
		t.Error("ReadsVariable disagrees with Variables")
	}
	plain, err := rules.Compile(rules.LaneMetric, "", rules.Criteria{Expr: `value > 80.0`}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := plain.Variables(); len(got) != 0 || plain.ReadsVariables() {
		t.Errorf("a rule reading no variable names %v", got)
	}
}

// var is read only by a constant name, so the variables a rule reads are
// known at save: a computed name, or var on its own, is refused at its line
// and column.
func TestAVariableIsReadByAConstantName(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		expr      string
		line, col int
	}{
		{`value > var[key]`, 1, 9},
		{"value > 1 &&\n  len(var) > 0", 2, 7},
	} {
		_, err := rules.Compile(rules.LaneMetric, "", rules.Criteria{Expr: c.expr}, nil)
		var ce *rules.CriteriaError
		var ee *expression.Error
		if !errors.As(err, &ce) || !errors.As(err, &ee) {
			t.Fatalf("%q: err = %v, want a criteria error with a position", c.expr, err)
		}
		if ce.Field != "fire_criteria" || ee.Line != c.line || ee.Column != c.col {
			t.Errorf("%q: %s at %d:%d, want fire_criteria at %d:%d", c.expr, ce.Field, ee.Line, ee.Column, c.line, c.col)
		}
	}
}

// VariableReads locates every variable read, so a save can refuse a name the
// catalog does not hold at its line and column, and VariableFault builds that
// refusal in the criteria fault shape.
func TestVariableReadsAreLocated(t *testing.T) {
	t.Parallel()
	reads, err := rules.VariableReads("clear_criteria", "value > 1 &&\n  value < var[\"max-temperature\"]")
	if err != nil {
		t.Fatal(err)
	}
	want := []rules.VariableRead{{Field: "clear_criteria", Name: "max-temperature", Line: 2, Column: 11}}
	if !reflect.DeepEqual(reads, want) {
		t.Fatalf("VariableReads = %+v, want %+v", reads, want)
	}
	err = rules.VariableFault(reads[0], "no variable %q", reads[0].Name)
	var ce *rules.CriteriaError
	var ee *expression.Error
	if !errors.As(err, &ce) || !errors.As(err, &ee) || ce.Field != "clear_criteria" || ee.Line != 2 || ee.Column != 11 {
		t.Errorf("VariableFault = %v, want clear_criteria at 2:11", err)
	}
}

// A system event rule reads variables the same way, resolved for the system
// it evaluates (#3255).
func TestAStandardRuleReadsTheSystemsVariable(t *testing.T) {
	t.Parallel()
	j, err := rules.CompileStandard(classroom, `slot.projection["light-source-hours"] > var["lamp-hours"]`, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := j.Variables(); !reflect.DeepEqual(got, []string{"lamp-hours"}) {
		t.Errorf("Variables() = %v", got)
	}
	b := map[string]rules.SlotMember{"projection": {Member: "proj-1", Values: map[string]string{"light-source-hours": "1500"}}}
	for _, c := range []struct {
		vars map[string]float64
		want rules.Action
		err  bool
	}{
		{map[string]float64{"lamp-hours": 1000}, rules.Fire, false},
		{map[string]float64{"lamp-hours": 2000}, rules.Clear, false},
		{map[string]float64{}, rules.Hold, true},
	} {
		got, _, err := j.Decide(b, c.vars)
		if got != c.want || (err != nil) != c.err {
			t.Errorf("vars %v: Decide = %v, %v; want %v (error %v)", c.vars, got, err, c.want, c.err)
		}
	}
	if _, err := rules.CompileStandard(classroom, `slot.projection["light-source-hours"] > var[slot.projection.member]`, ""); err == nil {
		t.Error("a computed variable name compiled")
	}
}
