package rules

import (
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
)

// ErrMissingInput is an input with no current value on the owner: the rule
// cannot reduce, so it writes nothing (#525 decision 5) and says so.
var ErrMissingInput = errors.New("an input has no current value")

// MissingInputError names the input that had no value.
type MissingInputError struct {
	Alias, Key string
}

func (e *MissingInputError) Error() string {
	return fmt.Sprintf("input %s (%s) has no current value", e.Alias, e.Key)
}

func (e *MissingInputError) Unwrap() error { return ErrMissingInput }

// CalcValue reads a stored value as its value type: a metric's number, a
// property's text, a bool property's true or false.
func CalcValue(valueType, raw string) (any, error) {
	switch valueType {
	case ValueNumber:
		f, err := strconv.ParseFloat(raw, 64)
		if err != nil {
			return nil, fmt.Errorf("%q is not a number", raw)
		}
		return f, nil
	case ValueBool:
		switch raw {
		case "true":
			return true, nil
		case "false":
			return false, nil
		}
		return nil, fmt.Errorf("%q is not a bool (true or false)", raw)
	case ValueText:
		return raw, nil
	}
	return nil, fmt.Errorf("unknown value type %q", valueType)
}

// FormatCalcValue writes a property output's value as the text a property
// stores (a bool as true or false).
func FormatCalcValue(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case bool:
		return strconv.FormatBool(x)
	case float64:
		return strconv.FormatFloat(x, 'g', -1, 64)
	}
	return fmt.Sprint(v)
}

// CalcSample is one sample a windowed input reads: its value, of the
// input's type, when it was taken, and its instance.
type CalcSample struct {
	Value    any
	At       time.Time
	Instance string
}

// CalcMember is one slot-bound member of a system as a system rule reads
// it: its id and name, its values of each input in the rule's order (one per
// instance, under the instance rules), and its own value of each input (its
// aggregate instance's; nil when it has none), which its record carries. Lost,
// when set, is whether that own value was removed (left.go). Shorter, when set, is
// whether any of its values was, so that the input's list goes on without it.
type CalcMember struct {
	ID, Name string
	Values   [][]any
	Record   []any
	Lost     []bool
	Shorter  []bool
}

// ReduceSystem computes a system rule's output from its members: each input
// bound as every member's values, in member order (name, then id), and
// members as one record per member. An input no member holds a value of
// (every input, for a system with no members) is a MissingInputError. Pure.
func (c *CalcProgram) ReduceSystem(members []CalcMember) (any, error) {
	return c.ReduceSystemOwn(nil, members)
}

// ReduceSystemOwn is ReduceSystemVars with no variables.
func (c *CalcProgram) ReduceSystemOwn(own []any, members []CalcMember) (any, error) {
	return c.ReduceSystemVars(own, members, nil)
}

// ReduceSystemVars is ReduceSystem with the system's own fold values (#3171)
// and its number variables (#3256): own[i] is input i's one number when it is
// a fold (nil when its key held no value in the span: missing), and is not
// read for a plain input, which binds every member's values. A member's
// Values and Record at a fold are not read. vars are the system's variables
// by name; one the reduce reads that vars does not hold is an error.
func (c *CalcProgram) ReduceSystemVars(own []any, members []CalcMember, vars map[string]float64) (any, error) {
	if c.ownerKind != OwnerSystem {
		return nil, fmt.Errorf("a %s rule reduces with Reduce", c.ownerKind)
	}
	if err := c.checkVars(vars); err != nil {
		return nil, err
	}
	in, err := c.systemInput(own, members, vars, nil)
	if err != nil {
		return nil, err
	}
	return c.finish(c.Program.Run(in.Interface()))
}

// systemInput is a system rule's environment. lost, when set, is whether each
// input's value was removed: it may then have none.
func (c *CalcProgram) systemInput(own []any, members []CalcMember, vars map[string]float64, lost []bool) (reflect.Value, error) {
	in := reflect.New(c.envType).Elem()
	members = slices.Clone(members)
	slices.SortFunc(members, func(a, b CalcMember) int {
		if n := strings.Compare(a.Name, b.Name); n != 0 {
			return n
		}
		return strings.Compare(a.ID, b.ID)
	})
	lists := make([][]any, len(c.inputs))
	for _, m := range members {
		if len(m.Values) != len(c.inputs) || (m.Record != nil && len(m.Record) != len(c.inputs)) {
			return in, fmt.Errorf("member %s has %d inputs, the rule reads %d", m.ID, len(m.Values), len(c.inputs))
		}
		for i, in := range c.inputs {
			if !in.Folded() {
				lists[i] = append(lists[i], m.Values[i]...)
			}
		}
	}
	for i, in := range c.inputs {
		if in.Folded() && i < len(own) && own[i] != nil {
			lists[i] = []any{own[i]}
		}
	}
	if err := c.checkLists(lists, lost); err != nil {
		return in, err
	}
	if err := c.bindLists(in, lists); err != nil {
		return in, err
	}
	members, err := c.staying(members)
	if err != nil {
		return in, err
	}
	recs := in.Field(len(c.inputs))
	rec := recs.Type().Elem()
	list := reflect.MakeSlice(recs.Type(), len(members), len(members))
	for j, m := range members {
		r := reflect.New(rec).Elem()
		r.Field(0).SetString(m.ID)
		r.Field(1).SetString(m.Name)
		// A member's record holds the plain inputs alone, in order: field
		// f is the f-th plain input.
		f := -1
		for i, in := range c.inputs {
			if in.Folded() {
				continue
			}
			f++
			if m.Record == nil || m.Record[i] == nil {
				continue
			}
			if !valueIs(in.ValueType, m.Record[i]) {
				return reflect.Value{}, fmt.Errorf("input %s: %v is not a %s", in.Alias, m.Record[i], in.ValueType)
			}
			r.Field(2).Field(f).Set(reflect.ValueOf(m.Record[i]))
			r.Field(3).Field(f).SetBool(true)
		}
		list.Index(j).Set(r)
	}
	recs.Set(list)
	in.Field(len(c.inputs) + 1).Set(reflect.ValueOf(vars))
	return in, nil
}

// Reduce computes a component rule's output from its inputs' current
// values, one list per input in the rule's order (one value per instance),
// each value of the input's type (CalcValue). An input with no value is a
// MissingInputError; a number output must be finite. Pure.
func (c *CalcProgram) Reduce(values [][]any) (any, error) {
	return c.ReduceVars(values, nil)
}

// ReduceVars is Reduce with the component's number variables by name (#3256);
// one the reduce reads that vars does not hold is an error.
func (c *CalcProgram) ReduceVars(values [][]any, vars map[string]float64) (any, error) {
	if c.ownerKind == OwnerSystem {
		return nil, errors.New("a system rule reduces with ReduceSystem")
	}
	if err := c.checkVars(vars); err != nil {
		return nil, err
	}
	in, err := c.input(values, vars, nil)
	if err != nil {
		return nil, err
	}
	return c.finish(c.Program.Run(in.Interface()))
}

// input is a component rule's environment, lost as systemInput takes it.
func (c *CalcProgram) input(values [][]any, vars map[string]float64, lost []bool) (reflect.Value, error) {
	in := reflect.New(c.envType).Elem()
	if len(values) != len(c.inputs) {
		return in, fmt.Errorf("%d inputs given, the rule reads %d", len(values), len(c.inputs))
	}
	if err := c.checkLists(values, lost); err != nil {
		return in, err
	}
	if err := c.bindLists(in, values); err != nil {
		return in, err
	}
	in.Field(len(c.inputs)).Set(reflect.ValueOf(vars))
	return in, nil
}

// checkVars refuses a variable the reduce reads that the owner does not
// resolve to a number.
func (c *CalcProgram) checkVars(vars map[string]float64) error {
	if n := missingVariable(c.vars, vars); n != "" {
		return fmt.Errorf("variable %q does not resolve to a number on this owner", n)
	}
	return nil
}

// checkLists refuses an input with no value (missing), but one lost says was
// removed, and a value of the wrong type.
func (c *CalcProgram) checkLists(lists [][]any, lost []bool) error {
	for i, vs := range lists {
		if len(vs) == 0 {
			if lost != nil && lost[i] {
				continue
			}
			return &MissingInputError{Alias: c.inputs[i].Alias, Key: c.inputs[i].Name()}
		}
		if c.inputs[i].Folded() {
			if _, ok := vs[0].(float64); !ok || len(vs) != 1 {
				return fmt.Errorf("input %s: a fold binds one number, not %d values (%T)", c.inputs[i].Alias, len(vs), vs[0])
			}
			continue
		}
		for _, v := range vs {
			if c.inputs[i].Window > 0 {
				s, ok := v.(CalcSample)
				if !ok {
					return fmt.Errorf("input %s: a windowed input takes samples, not %T", c.inputs[i].Alias, v)
				}
				v = s.Value
			}
			if !valueIs(c.inputs[i].ValueType, v) {
				return fmt.Errorf("input %s: %v is not a %s", c.inputs[i].Alias, v, c.inputs[i].ValueType)
			}
		}
	}
	return nil
}

// bindLists sets each input's list field (the env's first fields, in order).
func (c *CalcProgram) bindLists(in reflect.Value, lists [][]any) error {
	for i, vs := range lists {
		if len(vs) == 0 {
			continue // removed, so nothing reads it
		}
		f := in.Field(i)
		if c.inputs[i].Folded() {
			f.Set(reflect.ValueOf(vs[0]))
			continue
		}
		l := reflect.MakeSlice(f.Type(), len(vs), len(vs))
		for j, v := range vs {
			if s, ok := v.(CalcSample); ok {
				r := l.Index(j)
				r.Field(0).Set(reflect.ValueOf(s.Value))
				r.Field(1).SetFloat(float64(s.At.UnixNano()) / 1e9)
				r.Field(2).SetString(s.Instance)
				continue
			}
			l.Index(j).Set(reflect.ValueOf(v))
		}
		f.Set(l)
	}
	return nil
}

// finish refuses a number result that is not finite.
func (c *CalcProgram) finish(out any, err error) (any, error) {
	if err != nil {
		return nil, err
	}
	if f, ok := out.(float64); ok && (math.IsNaN(f) || math.IsInf(f, 0)) {
		return nil, errors.New("the result is not a finite number")
	}
	return out, nil
}

func valueIs(valueType string, v any) bool {
	switch valueType {
	case ValueNumber:
		_, ok := v.(float64)
		return ok
	case ValueText:
		_, ok := v.(string)
		return ok
	case ValueBool:
		_, ok := v.(bool)
		return ok
	}
	return false
}
