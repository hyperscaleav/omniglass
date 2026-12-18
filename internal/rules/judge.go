package rules

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/hyperscaleav/omniglass/internal/expression"
)

// Component is the sample's owning component, as the criteria site binds it.
type Component struct {
	Name string `expr:"name" doc:"The component's name"`
	Type string `expr:"type" doc:"The component's type, by name; empty when its product names none"`
	// RelationshipInstances is what a rule on one of the component's own
	// instances reads (#2895, #3634): a switch port nothing is plugged into
	// raises nothing.
	RelationshipInstances RelationshipInstances `expr:"relationship_instances"`
}

// RelationshipInstancesField is the name criteria read those instances by:
// component.relationship_instances.
const RelationshipInstancesField = "relationship_instances"

// RelationshipInstances are the instances of a component (its ports, outlets
// and outputs) that a live relationship has something else on, by the type of
// the relationship, each list sorted. They are kept apart because port 3 is
// not outlet 3.
type RelationshipInstances struct {
	Connection []string `expr:"connection" doc:"The component's ports that another component is connected through (the switch port a codec is plugged into), sorted; empty when none. instance in component.relationship_instances.connection evaluates only the ports something is connected through"`
	Host       []string `expr:"host" doc:"The component's card slots that another component sits in, sorted; empty when none"`
	Power      []string `expr:"power" doc:"The component's outlets, ports or outputs that power another component, sorted; empty when none"`
	Signal     []string `expr:"signal" doc:"The component's outputs that send another component signal, sorted; empty when none"`
}

// MetricInput is the criteria site's prepared input on the metric lane.
type MetricInput struct {
	Value     float64            `expr:"value" doc:"The sample's value, typed by the key: a metric's number, a property's text, or a bool property's truth value"`
	Key       string             `expr:"key" doc:"The sample key the rule reads: a property or a metric, by name"`
	Instance  string             `expr:"instance" doc:"Which value of the key the sample is (a port, an outlet, a channel), empty for the component's own value"`
	Source    string             `expr:"source" doc:"The sample's observer: the endpoint whose task collected it, a push sender's name, or <component>/<endpoint> for a fanned value"`
	Component Component          `expr:"component" doc:"The component the sample is about"`
	Var       map[string]float64 `expr:"var" doc:"The owner's number variables (int and float), resolved down its cascade (platform, location, system, component), read by name: var[\"max-temperature\"]. A variable that resolves to nothing for the owner holds the rule there"`
	Window    []Point            `expr:"window" doc:"The series' samples over the rule's sample_window, oldest first, each a record of value and at (unix seconds), in at most 360 even buckets, each the mean of its newest 4 samples; empty for a rule with no sample_window. Read it with slope, growth and span"`
	Age       float64            `expr:"age" doc:"How long the series has run, in seconds: since the process last started for a process's own key (process-uptime), else since the series' oldest sample still kept; gate a trend on it so a fill from empty or a refill after a restart is not growth"`
}

// Point is one point of the series a windowed rule reads (#1985): a value,
// and when it was taken, in unix seconds (an expression environment holds no
// time.Time). A window's points are bucket means (WindowBucket).
type Point struct {
	Value float64 `expr:"value" doc:"The bucket's mean value"`
	At    float64 `expr:"at" doc:"The bucket's mean time, in unix seconds"`
}

// Window bounds (#1985).
const (
	// MaxSampleWindow is the longest window a rule reads: a week, past any
	// trend worth alarming on and inside the metric lane's raw retention.
	MaxSampleWindow = 7 * 24 * time.Hour
	// MaxWindowPoints is the most points a window binds, whatever the
	// series' cadence: the window is this many even buckets, each the mean
	// of a bounded few samples, so a run's cost is bounded by the site's
	// budget and not by how often the key is written.
	MaxWindowPoints = 360
)

// WindowBucket is the width of one point of a window: the window over
// MaxWindowPoints, kept to the microsecond a store's interval holds.
func WindowBucket(window time.Duration) time.Duration {
	return (window / MaxWindowPoints).Truncate(time.Microsecond)
}

// TextInput is the prepared input for a property whose data type is string
// or json (json stays text for now).
type TextInput struct {
	Value     string             `expr:"value" doc:"The sample's value, typed by the key: a metric's number, a property's text, or a bool property's truth value"`
	Key       string             `expr:"key" doc:"The sample key the rule reads: a property or a metric, by name"`
	Instance  string             `expr:"instance" doc:"Which value of the key the sample is (a port, an outlet, a channel), empty for the component's own value"`
	Source    string             `expr:"source" doc:"The sample's observer: the endpoint whose task collected it, a push sender's name, or <component>/<endpoint> for a fanned value"`
	Component Component          `expr:"component" doc:"The component the sample is about"`
	Var       map[string]float64 `expr:"var" doc:"The owner's number variables (int and float), resolved down its cascade (platform, location, system, component), read by name: var[\"max-temperature\"]. A variable that resolves to nothing for the owner holds the rule there"`
}

// BoolInput is the prepared input for a bool property.
type BoolInput struct {
	Value     bool               `expr:"value" doc:"The sample's value, typed by the key: a metric's number, a property's text, or a bool property's truth value"`
	Key       string             `expr:"key" doc:"The sample key the rule reads: a property or a metric, by name"`
	Instance  string             `expr:"instance" doc:"Which value of the key the sample is (a port, an outlet, a channel), empty for the component's own value"`
	Source    string             `expr:"source" doc:"The sample's observer: the endpoint whose task collected it, a push sender's name, or <component>/<endpoint> for a fanned value"`
	Component Component          `expr:"component" doc:"The component the sample is about"`
	Var       map[string]float64 `expr:"var" doc:"The owner's number variables (int and float), resolved down its cascade (platform, location, system, component), read by name: var[\"max-temperature\"]. A variable that resolves to nothing for the owner holds the rule there"`
}

// The criteria site's environments: the criteria builtins, the criteria
// budget, a bool result.
var (
	metricEnv = expression.MustEnv[MetricInput](expression.Bool, criteriaOptions()...)
	textEnv   = expression.MustEnv[TextInput](expression.Bool, criteriaOptions()...)
	boolEnv   = expression.MustEnv[BoolInput](expression.Bool, criteriaOptions()...)
)

// criteriaOptions are the criteria site's declaration: its builtins and the
// list functions (a metric's window is a list, #1985), and its name, so the
// diagnostic rules for criteria run on its expressions.
func criteriaOptions() []expression.Option {
	return []expression.Option{expression.WithBuiltins(expression.CriteriaBuiltins()...),
		expression.WithListFunctions(expression.ListFunctions()...), expression.WithSite("criteria")}
}

// CriteriaEnv is the environment a criterion compiles against: the lane,
// and for a property its data type.
func CriteriaEnv(lane Lane, dataType string) expression.Env {
	switch {
	case lane == LaneMetric:
		return metricEnv
	case dataType == "bool":
		return boolEnv
	}
	return textEnv
}

// Sample is one sample as a rule judges it, with its series' window and age
// when the rule reads them (the window oldest first, the age in seconds; the
// store reads both, Decide stays pure).
type Sample struct {
	Value     any
	Key       string
	Instance  string
	Source    string
	Component Component
	Window    []Point
	Age       float64
	// Variables are the owner's number variables, resolved down its
	// cascade, by name: what var reads (#3255).
	Variables map[string]float64
	// Upstream are the values read through the owner's relationships
	// (#3634), for a rule that reads any.
	Upstream UpstreamValues
}

// CriteriaError is a criterion refused at compile time, naming which
// (fire_criteria or clear_criteria); it wraps an *expression.Error, with
// its line and column, when the expression is what failed.
type CriteriaError struct {
	Field string
	// Short is true when the criterion was given as the short form {op,
	// value}, so the fault is the criteria's, not an expression's text.
	Short bool
	Err   error
}

func (e *CriteriaError) Error() string { return e.Field + ": " + e.Err.Error() }
func (e *CriteriaError) Unwrap() error { return e.Err }

// Judge is a rule's criteria compiled for its lane and data type: compile it
// once per rule version, then decide any number of samples.
type Judge struct {
	lane        Lane
	dataType    string
	fire, clear Criteria
	fireProg    *expression.Program
	clearProg   *expression.Program // nil: the negation of fire
	// vars are the variables the criteria read, sorted (#3255).
	vars []string
	// upstream is what the criteria read through relationships (#3634).
	upstream *upstreamEnv
}

var compiles atomic.Int64

// CompileCount is how many judges have been compiled, so a caller can prove
// it compiles once per rule and not per sample.
func CompileCount() int64 { return compiles.Load() }

// Compile lowers and compiles a rule's criteria. A nil clear clears on the
// negation of fire, !(fire). Criteria that read through a relationship need
// their keys' types: CompileReading.
func Compile(lane Lane, dataType string, fire Criteria, clear *Criteria) (*Judge, error) {
	return CompileReading(lane, dataType, fire, clear, nil)
}

// CompileReading is Compile for criteria that may read values through
// relationships (#3634): keyTypes is each such key's value type
// (ValueTypeFor), by name. A key it does not hold is refused as unknown.
func CompileReading(lane Lane, dataType string, fire Criteria, clear *Criteria, keyTypes map[string]string) (*Judge, error) {
	compiles.Add(1)
	reads, err := CriteriaUpstreamReads(fire, clear)
	if err != nil {
		return nil, err
	}
	up, err := newUpstreamEnv(lane, dataType, reads, keyTypes)
	if err != nil {
		return nil, err
	}
	env := up.env
	j := &Judge{lane: lane, dataType: dataType, upstream: up}
	var fireVars, clearVars []variableUse
	if j.fire, j.fireProg, fireVars, err = compileOne(fire, lane, dataType, env, "fire_criteria"); err != nil {
		return nil, err
	}
	if clear != nil {
		if j.clear, j.clearProg, clearVars, err = compileOne(*clear, lane, dataType, env, "clear_criteria"); err != nil {
			return nil, err
		}
	}
	j.vars = variableNames(fireVars, clearVars)
	return j, nil
}

func compileOne(c Criteria, lane Lane, dataType string, env expression.Env, field string) (Criteria, *expression.Program, []variableUse, error) {
	short := c.Expr == ""
	low, err := Lower(c, lane, dataType)
	if err != nil {
		return Criteria{}, nil, nil, &CriteriaError{Field: field, Short: short, Err: err}
	}
	p, err := expression.Compile(low.Expr, env)
	if err != nil {
		return Criteria{}, nil, nil, &CriteriaError{Field: field, Short: short, Err: err}
	}
	// var is read by a constant name only, so what a rule reads is known
	// at save (#3255).
	uses, _, bad := variableUses(low.Expr)
	if bad != nil {
		return Criteria{}, nil, nil, &CriteriaError{Field: field, Short: short, Err: bad}
	}
	return low, p, uses, nil
}

// Variables are the variables the criteria read, sorted, each once (#3255).
func (j *Judge) Variables() []string { return slices.Clone(j.vars) }

// ReadsVariables reports whether the criteria read any variable, so a store
// resolves an owner's variables only for a rule that asks for them.
func (j *Judge) ReadsVariables() bool { return len(j.vars) > 0 }

// ReadsVariable reports whether the criteria read the variable name.
func (j *Judge) ReadsVariable(name string) bool {
	_, ok := slices.BinarySearch(j.vars, name)
	return ok
}

// UpstreamReads are the values the criteria read through relationships, by
// type then key, each once (#3634), so a store reads relationships only for a
// rule that asks for them.
func (j *Judge) UpstreamReads() []UpstreamKey { return slices.Clone(j.upstream.keys) }

// ReadsUpstream reports whether the criteria read any.
func (j *Judge) ReadsUpstream() bool { return len(j.upstream.keys) > 0 }

// FieldDiagnostic is a diagnostic on one of a rule's expressions, naming
// which (fire_criteria, clear_criteria, reduce.expr).
type FieldDiagnostic struct {
	Field string
	expression.Diagnostic
}

// warningsOf are a program's warnings (its hints are the editor's alone),
// each named for its field.
func warningsOf(field string, p *expression.Program) []FieldDiagnostic {
	var out []FieldDiagnostic
	if p == nil {
		return out
	}
	for _, d := range p.Diagnostics() {
		if d.Severity == expression.SeverityWarning {
			out = append(out, FieldDiagnostic{Field: field, Diagnostic: d})
		}
	}
	return out
}

// Warnings are the warnings the rule's criteria compiled with, the fire
// criteria's first: notes on a rule that judges all the same.
func (j *Judge) Warnings() []FieldDiagnostic {
	return append(warningsOf("fire_criteria", j.fireProg), warningsOf("clear_criteria", j.clearProg)...)
}

// The metric criteria's series bindings, by name: the window and the age.
const (
	windowBinding = "window"
	ageBinding    = "age"
)

// ReadsWindow reports whether either criterion reads the series' window, so
// a store reads one only for a rule that asks for it.
func (j *Judge) ReadsWindow() bool { return j.reads(windowBinding) }

// ReadsAge reports whether either criterion reads the series' age, so a
// store reads one only for a rule that asks for it.
func (j *Judge) ReadsAge() bool { return j.reads(ageBinding) }

// ReadsRelationshipInstances reports whether either criterion reads the
// instances of the component that relationships are on, so a store reads
// relationships only for a rule that asks for them.
func (j *Judge) ReadsRelationshipInstances() bool {
	return j.fireProg.ReadsField("component", RelationshipInstancesField) || (j.clearProg != nil && j.clearProg.ReadsField("component", RelationshipInstancesField))
}

func (j *Judge) reads(binding string) bool {
	return j.fireProg.Reads(binding) || (j.clearProg != nil && j.clearProg.Reads(binding))
}

// Fire is the fire criterion, lowered.
func (j *Judge) Fire() Criteria { return j.fire }

// Clear is the clear criterion, lowered; nil clears on !(fire).
func (j *Judge) Clear() *Criteria {
	if j.clearProg == nil {
		return nil
	}
	c := j.clear
	return &c
}

// Decide is what a sample means for the rule: Fire when it meets the fire
// criteria, else Clear when it meets the clear criteria (absent: the
// negation of fire), else Hold. An error (a value its lane cannot read, a
// number that is no number, a run over its budget) is the caller's to hold
// on. Criteria that read through a relationship the component does not have,
// or has more than one of, are met by nothing there, so what the rule holds
// clears. Pure; sustains are the caller's concern.
func (j *Judge) Decide(s Sample) (Action, error) {
	if j.upstream.unrelated(s.Upstream) {
		return Clear, nil
	}
	if n := missingVariable(j.vars, s.Variables); n != "" {
		return Hold, fmt.Errorf("variable %q does not resolve to a number here", n)
	}
	in, err := j.input(s)
	if err == nil {
		in, err = j.upstream.with(in, s.Upstream)
	}
	if err != nil {
		return Hold, err
	}
	fires, err := run(j.fireProg, in)
	if err != nil {
		return Hold, err
	}
	if fires {
		return Fire, nil
	}
	if j.clearProg == nil {
		return Clear, nil
	}
	clears, err := run(j.clearProg, in)
	if err != nil {
		return Hold, err
	}
	if clears {
		return Clear, nil
	}
	return Hold, nil
}

func run(p *expression.Program, in any) (bool, error) {
	out, err := p.Run(in)
	if err != nil {
		return false, err
	}
	return out.(bool), nil
}

// input prepares a sample for the lane: a metric's value is a finite number
// (a number that is no number would meet neither a criterion nor its
// negation, so it holds); a bool property's is exactly true or false; any
// other property's is its text.
func (j *Judge) input(s Sample) (any, error) {
	switch {
	case j.lane == LaneMetric:
		f, err := number(s.Value)
		if err != nil {
			return nil, err
		}
		return MetricInput{Value: f, Key: s.Key, Instance: s.Instance, Source: s.Source, Component: s.Component, Window: s.Window, Age: s.Age, Var: s.Variables}, nil
	case j.dataType == "bool":
		var b bool
		switch v := s.Value.(type) {
		case bool:
			b = v
		case string:
			switch v {
			case "true":
				b = true
			case "false":
			default:
				return nil, fmt.Errorf("sample value %q is not a bool (true or false)", v)
			}
		default:
			return nil, fmt.Errorf("sample value %v is not a bool", s.Value)
		}
		return BoolInput{Value: b, Key: s.Key, Instance: s.Instance, Source: s.Source, Component: s.Component, Var: s.Variables}, nil
	}
	text, ok := s.Value.(string)
	if !ok {
		return nil, fmt.Errorf("a property compares text, not %T", s.Value)
	}
	return TextInput{Value: text, Key: s.Key, Instance: s.Instance, Source: s.Source, Component: s.Component, Var: s.Variables}, nil
}

func number(v any) (float64, error) {
	var f float64
	switch x := v.(type) {
	case float64:
		f = x
	case float32:
		f = float64(x)
	case int:
		f = float64(x)
	case int64:
		f = float64(x)
	case string:
		p, err := strconv.ParseFloat(x, 64)
		if err != nil {
			return 0, fmt.Errorf("sample value %q is not a number", x)
		}
		f = p
	default:
		return 0, fmt.Errorf("sample value %v is not a number", v)
	}
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, errors.New("sample value is not a finite number")
	}
	return f, nil
}
