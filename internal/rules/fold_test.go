package rules

import (
	"errors"
	"strings"
	"testing"
)

// A fold parses to its canonical form: time_in_state of a quoted string
// literal, spacing dropped, the literal re-quoted (#3168).
func TestParseFold(t *testing.T) {
	for src, want := range map[string]string{
		`time_in_state("healthy")`:       `time_in_state("healthy")`,
		` time_in_state ( "healthy" ) `:  `time_in_state("healthy")`,
		`time_in_state("on \"air\"")`:    `time_in_state("on \"air\"")`,
		`time_in_state("degraded mode")`: `time_in_state("degraded mode")`,
	} {
		f, err := ParseFold(src)
		if err != nil {
			t.Errorf("%s: %v", src, err)
			continue
		}
		if f.Kind != FoldTimeInState || f.String() != want {
			t.Errorf("%s: %+v (%s), want %s", src, f, f.String(), want)
		}
		again, err := ParseFold(f.String())
		if err != nil || again != f {
			t.Errorf("%s: canonical form does not round trip: %+v, %v", src, again, err)
		}
	}
	if f, _ := ParseFold(`time_in_state("healthy")`); f.Value != "healthy" {
		t.Errorf("value %q, want healthy", f.Value)
	}
	for src, says := range map[string]string{
		``:                           "a fold is",
		`median`:                     "a fold is",
		`p90`:                        "a fold is",
		`time_in_state`:              "a value",
		`time_in_state()`:            "a value",
		`time_in_state(healthy)`:     "quoted",
		`time_in_state('healthy')`:   "quoted",
		`time_in_state("")`:          "a value",
		`time_in_state("a", "b")`:    "quoted",
		`time_in_state("healthy"`:    "a fold is",
		`time_in_state("healthy") x`: "a fold is",
	} {
		if _, err := ParseFold(src); err == nil || !strings.Contains(err.Error(), says) {
			t.Errorf("%q: %v, want a refusal saying %q", src, err, says)
		}
	}
}

func folded(alias, key string, lane Lane, valueType, win, zone, fold string) TypedInput {
	return TypedInput{Alias: alias, Key: key, Lane: lane, ValueType: valueType, WindowExpr: win, Zone: zone, Fold: fold}
}

// A fold input binds its alias as one number, the share, never a list, so
// the expression reads it as a value (avail * 100) (#3168).
func TestCompileCalcFoldBindsOneNumber(t *testing.T) {
	x := folded("avail", "status", LaneProperty, ValueText, "month", "America/Denver", `time_in_state("healthy")`)
	c, err := CompileCalc(OwnerComponent, []TypedInput{x}, CalcReduce{Expr: "avail * 100"}, ValueNumber)
	if err != nil {
		t.Fatal(err)
	}
	var typ, doc string
	for _, b := range c.Env.Bindings() {
		if b.Name == "avail" {
			typ, doc = b.Type, b.Doc
		}
	}
	if typ != "float64" || !strings.Contains(doc, "share") || !strings.Contains(doc, "month") {
		t.Fatalf("avail binds %q (%q), want float64 documented as the share over month", typ, doc)
	}
	v, err := c.Reduce([][]any{{0.75}})
	if err != nil || v != 75.0 {
		t.Fatalf("avail * 100 = %v, %v; want 75", v, err)
	}
	if _, err := c.Reduce([][]any{{}}); !errors.Is(err, ErrMissingInput) {
		t.Errorf("no share: %v, want a missing input", err)
	}
	// A fold beside a current-value input: each binds as its own kind.
	c = mustCompile(t, OwnerComponent, []TypedInput{x, in("t", "room-temperature", ValueNumber)},
		CalcReduce{Expr: "avail * max(t)"}, ValueNumber)
	if v, err := c.Reduce([][]any{{0.5}, {10.0, 20.0}}); err != nil || v != 10.0 {
		t.Errorf("avail * max(t) = %v, %v; want 10", v, err)
	}
	// A list function over the share is a type error: it is a number.
	if _, err := CompileCalc(OwnerComponent, []TypedInput{x}, CalcReduce{Expr: "avg(avail)"}, ValueNumber); err == nil {
		t.Error("avg(avail) compiled, want a type error: a fold binds one number")
	}
}

// A fold input's refusals, each on its field (#3168).
func TestCompileCalcFoldRefusals(t *testing.T) {
	tis := `time_in_state("healthy")`
	prop := func(win, zone, fold string) TypedInput {
		return folded("s", "status", LaneProperty, ValueText, win, zone, fold)
	}
	withSeconds := prop("month", "", tis)
	withSeconds.Window = 300
	for name, tc := range map[string]struct {
		owner string
		in    TypedInput
		field string
		says  string
	}{
		"fold without a window":  {OwnerComponent, prop("", "", tis), "inputs[0].window", "together"},
		"window without a fold":  {OwnerComponent, prop("month", "", ""), "inputs[0].fold", "together"},
		"zone without a window":  {OwnerComponent, prop("", "UTC", ""), "inputs[0].zone", "window"},
		"window and seconds":     {OwnerComponent, withSeconds, "inputs[0].window_seconds", "window_seconds"},
		"unknown window":         {OwnerComponent, prop("fortnight", "", tis), "inputs[0].window", "a window is"},
		"unknown zone":           {OwnerComponent, prop("month", "Mars/Olympus", tis), "inputs[0].zone", "IANA"},
		"zone beside default":    {OwnerComponent, prop("default", "America/Denver", tis), "inputs[0].zone", "default window carries its own zone"},
		"unknown fold":           {OwnerComponent, prop("month", "", "median"), "inputs[0].fold", "a fold is"},
		"health on a component":  {OwnerComponent, folded("h", HealthKey, LaneProperty, ValueText, "month", "", tis), "inputs[0].fold", "system rule"},
		"time_in_state a metric": {OwnerComponent, folded("s", "cpu", LaneMetric, ValueNumber, "month", "", tis), "inputs[0].fold", "property"},
		"plain health on system": {OwnerSystem, in("h", HealthKey, ValueText), "inputs[0].key", "may not be an input"},
		"avg a property":         {OwnerComponent, prop("month", "", "avg"), "inputs[0].fold", "metric"},
		"p95 a property":         {OwnerComponent, prop("month", "", "p95"), "inputs[0].fold", "metric"},
		"time_above a property":  {OwnerComponent, prop("month", "", "time_above(3)"), "inputs[0].fold", "metric"},
	} {
		_, err := CompileCalc(tc.owner, []TypedInput{tc.in}, CalcReduce{Expr: "1.0"}, ValueNumber)
		var ce *CalcError
		if !errors.As(err, &ce) || ce.Field != tc.field || !strings.Contains(err.Error(), tc.says) {
			t.Errorf("%s: %v, want a refusal on %s saying %q", name, err, tc.field, tc.says)
		}
	}
}

// A fold on a system rule reads the system's own series of its key, so it
// binds one number like a component's and is no part of a member's record;
// a plain input beside it still reads every member's values (#3171). A fold
// may read health on a system rule, whose output cannot alarm (ADR-3171).
func TestCompileCalcSystemFold(t *testing.T) {
	avail := folded("avail", HealthKey, LaneProperty, ValueText, "month", "UTC", `time_in_state("healthy")`)
	c := mustCompile(t, OwnerSystem, []TypedInput{avail, in("t", "room-temperature", ValueNumber)},
		CalcReduce{Expr: "avail * 100 + max(t) + len(members)"}, ValueNumber)
	var typ, doc string
	for _, b := range c.Env.Bindings() {
		if b.Name == "avail" {
			typ, doc = b.Type, b.Doc
		}
	}
	if typ != "float64" || !strings.Contains(doc, "the system's own") {
		t.Fatalf("avail binds %q (%q), want float64 documented as the system's own series", typ, doc)
	}
	members := []CalcMember{
		{ID: "1", Name: "a", Values: [][]any{nil, {20.0}}, Record: []any{nil, 20.0}},
		{ID: "2", Name: "b", Values: [][]any{nil, {30.0}}, Record: []any{nil, 30.0}},
	}
	v, err := c.ReduceSystemOwn([]any{0.5, nil}, members)
	if err != nil || v != 82.0 {
		t.Fatalf("avail * 100 + max(t) + len(members) = %v, %v; want 50 + 30 + 2", v, err)
	}
	// A member's record holds the plain inputs alone.
	if _, err := CompileCalc(OwnerSystem, []TypedInput{avail, in("t", "room-temperature", ValueNumber)},
		CalcReduce{Expr: "members[0].value.avail"}, ValueNumber); err == nil {
		t.Error("members[0].value.avail compiled, want it unknown: a fold is the system's own, not a member's")
	}
	if v, err := mustCompile(t, OwnerSystem, []TypedInput{avail, in("t", "room-temperature", ValueNumber)},
		CalcReduce{Expr: "members[1].value.t"}, ValueNumber).ReduceSystemOwn([]any{0.5, nil}, members); err != nil || v != 30.0 {
		t.Errorf("members[1].value.t = %v, %v; want 30", v, err)
	}
	// A fold alone needs no member: it reads the system itself.
	alone := mustCompile(t, OwnerSystem, []TypedInput{avail}, CalcReduce{Expr: "avail"}, ValueNumber)
	if v, err := alone.ReduceSystemOwn([]any{0.25}, nil); err != nil || v != 0.25 {
		t.Errorf("a fold alone with no members = %v, %v; want 0.25", v, err)
	}
	if _, err := alone.ReduceSystemOwn([]any{nil}, nil); !errors.Is(err, ErrMissingInput) {
		t.Errorf("no share: %v, want a missing input", err)
	}
}

// CanonicalFoldInput rewrites a fold input's window, zone and fold to their
// canonical forms, so the stored rule reads one way however it was written;
// a rolling window keeps no zone, a calendar one defaults to UTC.
func TestCanonicalFoldInput(t *testing.T) {
	for _, tc := range []struct{ in, want CalcInput }{
		{CalcInput{Alias: "a", WindowExpr: "over(month)", Fold: ` time_in_state( "ok" )`}, CalcInput{Alias: "a", WindowExpr: "month", Zone: "UTC", Fold: `time_in_state("ok")`}},
		{CalcInput{Alias: "a", WindowExpr: "last_7d", Zone: "America/Denver", Fold: `time_in_state("ok")`}, CalcInput{Alias: "a", WindowExpr: "last_7d", Fold: `time_in_state("ok")`}},
		{CalcInput{Alias: "a", WindowExpr: "previous(week)", Zone: "Europe/Paris", Fold: `time_in_state("ok")`}, CalcInput{Alias: "a", WindowExpr: "previous(week)", Zone: "Europe/Paris", Fold: `time_in_state("ok")`}},
		{CalcInput{Alias: "a", Window: 60}, CalcInput{Alias: "a", Window: 60}},
		{CalcInput{Alias: "a", WindowExpr: "nope", Fold: "x"}, CalcInput{Alias: "a", WindowExpr: "nope", Fold: "x"}},
		{CalcInput{Alias: "a", WindowExpr: " default ", Fold: ` time_in_state( "ok" )`}, CalcInput{Alias: "a", WindowExpr: "default", Fold: `time_in_state("ok")`}},
	} {
		if got := CanonicalFoldInput(tc.in); got != tc.want {
			t.Errorf("%+v: %+v, want %+v", tc.in, got, tc.want)
		}
	}
}

// The metric folds parse to their canonical forms (#3170): a combinable fold
// or a percentile is its bare name (empty parentheses dropped), time_above
// its threshold as a number; each reads its tier.
func TestParseMetricFold(t *testing.T) {
	for src, want := range map[string]struct {
		canon string
		kind  FoldKind
		reads FoldRead
	}{
		`avg`:                {"avg", FoldAvg, FoldReadsTrends},
		` sum () `:           {"sum", FoldSum, FoldReadsTrends},
		`count`:              {"count", FoldCount, FoldReadsTrends},
		`min`:                {"min", FoldMin, FoldReadsTrends},
		`max()`:              {"max", FoldMax, FoldReadsTrends},
		`first`:              {"first", FoldFirst, FoldReadsTrends},
		`last`:               {"last", FoldLast, FoldReadsTrends},
		`rate`:               {"rate", FoldRate, FoldReadsTrends},
		`p50`:                {"p50", FoldP50, FoldReadsRaw},
		`p95`:                {"p95", FoldP95, FoldReadsRaw},
		`p99()`:              {"p99", FoldP99, FoldReadsRaw},
		`time_above(80)`:     {"time_above(80)", FoldTimeAbove, FoldReadsRaw},
		`time_above( -2.50)`: {"time_above(-2.5)", FoldTimeAbove, FoldReadsRaw},
		`time_above(1e3)`:    {"time_above(1000)", FoldTimeAbove, FoldReadsRaw},
		`time_in_state("x")`: {`time_in_state("x")`, FoldTimeInState, FoldReadsTransitions},
	} {
		f, err := ParseFold(src)
		if err != nil {
			t.Errorf("%s: %v", src, err)
			continue
		}
		if f.Kind != want.kind || f.String() != want.canon || f.Reads() != want.reads {
			t.Errorf("%s: %+v (%s, reads %v), want %s reading %v", src, f, f.String(), f.Reads(), want.canon, want.reads)
		}
		again, err := ParseFold(f.String())
		if err != nil || again != f {
			t.Errorf("%s: canonical form does not round trip: %+v, %v", src, again, err)
		}
	}
	if f, _ := ParseFold("time_above(2.5)"); f.Threshold != 2.5 {
		t.Errorf("threshold %v, want 2.5", f.Threshold)
	}
	if f, _ := ParseFold("p95"); f.Percentile() != 0.95 {
		t.Errorf("p95 percentile %v, want 0.95", f.Percentile())
	}
	for src, says := range map[string]string{
		`avg(1)`:            "takes nothing",
		`avg("x")`:          "takes nothing",
		`p95(2)`:            "takes nothing",
		`time_above`:        "threshold",
		`time_above()`:      "threshold",
		`time_above("80")`:  "a number",
		`time_above(80, 2)`: "a number",
		`time_above(NaN)`:   "a number",
		`time_above(Inf)`:   "a number",
		`time_in_state(1)`:  "quoted",
		`avg(`:              "a fold is",
	} {
		if _, err := ParseFold(src); err == nil || !strings.Contains(err.Error(), says) {
			t.Errorf("%q: %v, want a refusal saying %q", src, err, says)
		}
	}
}

// A metric fold binds one number, documented as what it folds (#3170).
func TestCompileCalcMetricFoldBindsOneNumber(t *testing.T) {
	for fold, says := range map[string]string{
		"avg":            "mean",
		"rate":           "per second",
		"p95":            "95th percentile",
		"time_above(80)": "above 80",
		"count":          "samples",
	} {
		x := folded("t", "temp", LaneMetric, ValueNumber, "last_30d", "", fold)
		c, err := CompileCalc(OwnerComponent, []TypedInput{x}, CalcReduce{Expr: "t * 2"}, ValueNumber)
		if err != nil {
			t.Errorf("%s: %v", fold, err)
			continue
		}
		var typ, doc string
		for _, b := range c.Env.Bindings() {
			if b.Name == "t" {
				typ, doc = b.Type, b.Doc
			}
		}
		if typ != "float64" || !strings.Contains(doc, says) || !strings.Contains(doc, "last_30d") {
			t.Errorf("%s binds %q (%q), want float64 documented with %q over last_30d", fold, typ, doc, says)
		}
	}
}
