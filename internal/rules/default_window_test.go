package rules

import (
	"strings"
	"testing"
)

// The default window input compiles: it binds one number, as a named
// window does, and its doc says it reads the owner's default (#3172).
func TestCompileCalcDefaultWindow(t *testing.T) {
	x := folded("avail", "status", LaneProperty, ValueText, "default", "", `time_in_state("healthy")`)
	p, err := CompileCalc(OwnerComponent, []TypedInput{x}, CalcReduce{Expr: "avail * 100"}, ValueNumber)
	if err != nil {
		t.Fatalf("default window: %v, want it compiled", err)
	}
	if p == nil {
		t.Fatal("no program")
	}
	if doc := foldDoc(OwnerComponent, x); !strings.Contains(doc, "the owner's default window ("+DefaultWindowVariable+")") {
		t.Errorf("doc %q, want it to name the default window's variable", doc)
	}
}

// A default window value is a json object naming a window and its zone,
// parsed as an input's window is: the zone UTC when absent, every refusal
// saying what the value may be (#3172).
func TestParseDefaultWindow(t *testing.T) {
	for raw, want := range map[string]string{
		`{"window": "month", "zone": "America/Denver"}`:  "month America/Denver",
		`{"window": "over(quarter)"}`:                    "quarter UTC",
		`{"window": "last_30d", "zone": "Europe/Paris"}`: "last_30d ",
		`{"window": "previous(week(sunday))"}`:           "previous(week(sunday)) UTC",
	} {
		w, err := ParseDefaultWindow([]byte(raw))
		if err != nil {
			t.Errorf("%s: %v", raw, err)
			continue
		}
		if got := w.String() + " " + w.Zone(); got != want {
			t.Errorf("%s: %q, want %q", raw, got, want)
		}
	}
	for raw, says := range map[string]string{
		`"month"`:                 `{"window": "<window>", "zone": "<IANA zone>"}`,
		`{}`:                      "names a window",
		`{"window": "fortnight"}`: "a window is",
		`{"window": "month", "zone": "Mars/Base"}`: "IANA",
		`{"window": "default"}`:                    "default window",
		`{"window": "month", "zon": "UTC"}`:        "unknown field",
		`{"window": 30}`:                           `{"window": "<window>", "zone": "<IANA zone>"}`,
	} {
		if _, err := ParseDefaultWindow([]byte(raw)); err == nil || !strings.Contains(err.Error(), says) {
			t.Errorf("%s: %v, want a refusal saying %q", raw, err, says)
		}
	}
}

// With no default bound anywhere, a default input reads the built-in
// fallback, the last 30 days (#3172).
func TestFallbackWindow(t *testing.T) {
	if got := FallbackWindow().String(); got != "last_30d" {
		t.Errorf("fallback %q, want last_30d", got)
	}
}

// ResolveDefault puts a resolved window in a default input's place, in its
// canonical form, so the read and its span are the resolved window's; an
// input naming a window is left as it is (#3172).
func TestResolveDefaultInput(t *testing.T) {
	w, err := ParseDefaultWindow([]byte(`{"window": "over(month)", "zone": "America/Denver"}`))
	if err != nil {
		t.Fatal(err)
	}
	in := folded("a", "status", LaneProperty, ValueText, "default", "", `time_in_state("ok")`)
	got := ResolveDefault(in, w)
	if got.WindowExpr != "month" || got.Zone != "America/Denver" {
		t.Errorf("resolved %+v, want month in America/Denver", got)
	}
	named := folded("a", "status", LaneProperty, ValueText, "week", "UTC", `time_in_state("ok")`)
	if got := ResolveDefault(named, w); got != named {
		t.Errorf("a named window became %+v", got)
	}
}
