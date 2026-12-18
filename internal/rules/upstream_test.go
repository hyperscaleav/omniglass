package rules_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/expression"
	"github.com/hyperscaleav/omniglass/internal/relationship"
	"github.com/hyperscaleav/omniglass/internal/rules"
)

// Criteria read a value through a relationship (#3634) as
// upstream.<type>["<key>"]: the current the display's own outlet draws, though
// the value is the PDU's.

var upstreamKeys = map[string]string{"outlet-current": rules.ValueNumber, "link-state": rules.ValueText, "outlet-locked": rules.ValueBool}

func compileUpstream(fire string, clear *rules.Criteria) (*rules.Judge, error) {
	return rules.CompileReading(rules.LaneProperty, "string", rules.Criteria{Expr: fire}, clear, upstreamKeys)
}

func related(values map[rules.UpstreamKey]any, types ...string) rules.UpstreamValues {
	return rules.UpstreamValues{Related: types, Values: values}
}

func TestCriteriaReadTheUpstreamsValues(t *testing.T) {
	t.Parallel()
	current := rules.UpstreamKey{Type: "power", Key: "outlet-current"}
	link := rules.UpstreamKey{Type: "connection", Key: "link-state"}
	locked := rules.UpstreamKey{Type: "power", Key: "outlet-locked"}
	for name, c := range map[string]struct {
		fire string
		up   rules.UpstreamValues
		want rules.Action
		err  bool
	}{
		"a number":            {`value == "on" && upstream.power["outlet-current"] < 0.1`, related(map[rules.UpstreamKey]any{current: 0.02}, "power"), rules.Fire, false},
		"a number, not met":   {`value == "on" && upstream.power["outlet-current"] < 0.1`, related(map[rules.UpstreamKey]any{current: 0.7}, "power"), rules.Clear, false},
		"text":                {`upstream.connection["link-state"] == "down"`, related(map[rules.UpstreamKey]any{link: "down"}, "connection"), rules.Fire, false},
		"a bool":              {`upstream.power["outlet-locked"]`, related(map[rules.UpstreamKey]any{locked: "true"}, "power"), rules.Fire, false},
		"two types":           {`upstream.power["outlet-current"] < 1 && upstream.connection["link-state"] == "up"`, related(map[rules.UpstreamKey]any{current: 0.5, link: "up"}, "connection", "power"), rules.Fire, false},
		"no value yet":        {`upstream.power["outlet-current"] < 0.1`, related(nil, "power"), rules.Hold, true},
		"no relationship":     {`upstream.power["outlet-current"] < 0.1`, related(nil), rules.Clear, false},
		"one type of two":     {`upstream.power["outlet-current"] < 1 && upstream.connection["link-state"] == "up"`, related(map[rules.UpstreamKey]any{current: 0.5}, "power"), rules.Clear, false},
		"not a number":        {`upstream.power["outlet-current"] < 0.1`, related(map[rules.UpstreamKey]any{current: "lots"}, "power"), rules.Hold, true},
		"beside the bindings": {`component.name == "display-1" && upstream.power["outlet-current"] < 0.1`, related(map[rules.UpstreamKey]any{current: 0.0}, "power"), rules.Fire, false},
	} {
		j, err := compileUpstream(c.fire, nil)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		got, err := j.Decide(rules.Sample{Value: "on", Key: "power-state", Component: rules.Component{Name: "display-1"}, Upstream: c.up})
		if got != c.want || (err != nil) != c.err {
			t.Errorf("%s: %v (%v), want %v", name, got, err, c.want)
		}
		if name == "no value yet" && !errors.Is(err, rules.ErrNoUpstreamValue) {
			t.Errorf("%s: %v, want ErrNoUpstreamValue", name, err)
		}
	}
}

// A judge says what it reads through relationships, each once, fire and clear
// together, and nothing for criteria that read none.
func TestAJudgeNamesItsUpstreamReads(t *testing.T) {
	t.Parallel()
	j, err := compileUpstream(`upstream.power["outlet-current"] < 0.1`, &rules.Criteria{Expr: `upstream.power["outlet-current"] > 0.2 && upstream.connection["link-state"] == "up"`})
	if err != nil {
		t.Fatal(err)
	}
	want := []rules.UpstreamKey{{Type: "connection", Key: "link-state"}, {Type: "power", Key: "outlet-current"}}
	if got := j.UpstreamReads(); !slices.Equal(got, want) {
		t.Errorf("reads %v, want %v", got, want)
	}
	plain, err := rules.Compile(rules.LaneProperty, "string", rules.Criteria{Expr: `value == "on"`}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := plain.UpstreamReads(); len(got) != 0 {
		t.Errorf("criteria that read no relationship name %v", got)
	}
}

// What a rule cannot read is refused when it is compiled, where it is written,
// in words that say what to write.
func TestAnUpstreamReadThatCannotBeIsRefused(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		expr, says string
		col        int
	}{
		"a mistyped type":           {`value == "on" && upstream.powr["outlet-current"] < 1`, `"powr"`, 27},
		"a type that reads none":    {`upstream.signal["link-state"] == "up"`, "connection", 10},
		"a service":                 {`upstream.observation["link-state"] == "up"`, "power", 10},
		"an unknown key":            {`upstream.power["outlet-curent"] < 1`, `"outlet-curent"`, 16},
		"a key that is computed":    {`upstream.power[value] < 1`, `upstream.<type>["<key>"]`, 1},
		"a type that is computed":   {`upstream[value]["link-state"] == "up"`, `upstream.<type>["<key>"]`, 1},
		"the relationship itself":   {`len(upstream.power) > 0`, `upstream.<type>["<key>"]`, 5},
		"upstream itself":           {`upstream == value`, `upstream.<type>["<key>"]`, 1},
		"a number read as text":     {`upstream.power["outlet-current"] == "0"`, "mismatched", 34},
		"a hyphen without brackets": {`upstream.power.outlet-current < 1`, `"outlet"`, 16},
	} {
		_, err := compileUpstream(c.expr, nil)
		var ce *rules.CriteriaError
		var ee *expression.Error
		if !errors.As(err, &ce) || ce.Field != "fire_criteria" || !errors.As(err, &ee) {
			t.Errorf("%s: %v, want a positioned refusal of fire_criteria", name, err)
			continue
		}
		if !strings.Contains(ee.Message, c.says) {
			t.Errorf("%s: %q does not say %q", name, ee.Message, c.says)
		}
		if ee.Line != 1 || ee.Column != c.col {
			t.Errorf("%s: at %d:%d, want 1:%d", name, ee.Line, ee.Column, c.col)
		}
	}
}

// The types a rule reads through are the ones whose catalog row says so, and
// the criteria site lists a name for each.
func TestTheReadableTypesAreTheCatalogs(t *testing.T) {
	t.Parallel()
	var want, names []string
	for _, ty := range relationship.Catalog() {
		if ty.Has(relationship.BehaviorReadsThrough) {
			want = append(want, "upstream."+ty.Name)
		}
	}
	site, _ := rules.LookupSite("criteria")
	for _, v := range site.Facts().Variants {
		names = nil
		for _, b := range v.Bindings {
			if strings.HasPrefix(b.Name, "upstream.") {
				names = append(names, b.Name)
				if b.Doc == "" {
					t.Errorf("%s says nothing of what it holds", b.Name)
				}
			}
		}
		slices.Sort(want)
		if !slices.Equal(names, want) || len(want) != 2 {
			t.Errorf("%s: the site lists %v, want %v", v.ValueType, names, want)
		}
	}
}

// A component with no single upstream of a type makes the rule clear there. That
// is sound only when the rest of the criteria cannot fire on their own, so a
// read through a relationship must be joined to the rest by && alone: under
// ||, !, ??, a ternary or a list function it is refused where it is read.
func TestAnUpstreamReadMustBeJoinedByAnd(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		expr string
		col  int
	}{
		"under or":           {`value == "off" || upstream.power["outlet-current"] > 5`, 19},
		"under the word or":  {`value == "off" or upstream.power["outlet-current"] > 5`, 19},
		"under not":          {`value == "on" && !(upstream.power["outlet-current"] > 5)`, 20},
		"under a default":    {`(upstream.connection["link-state"] ?? "up") == "down"`, 2},
		"under a ternary":    {`value == "on" ? upstream.power["outlet-current"] < 1 : false`, 17},
		"in a list function": {`any(["a"], upstream.power["outlet-current"] < 1)`, 12},
		"deep inside an or":  {`value == "on" && (value == "x" || upstream.power["outlet-current"] < 1)`, 35},
	} {
		_, err := compileUpstream(c.expr, nil)
		var ee *expression.Error
		if !errors.As(err, &ee) || !strings.Contains(ee.Message, "&&") {
			t.Errorf("%s: %v, want a refusal that says to join it by &&", name, err)
			continue
		}
		if ee.Line != 1 || ee.Column != c.col {
			t.Errorf("%s: at %d:%d, want 1:%d", name, ee.Line, ee.Column, c.col)
		}
	}
	for _, ok := range []string{
		`value == "on" && upstream.power["outlet-current"] < 0.2`,
		`value == "on" and upstream.power["outlet-current"] * 2 < 0.4 && upstream.connection["link-state"] == "up"`,
		`(value == "on" || value == "standby") && upstream.power["outlet-current"] < 0.2`,
	} {
		if _, err := compileUpstream(ok, nil); err != nil {
			t.Errorf("%s: %v, want it to compile", ok, err)
		}
	}
}
