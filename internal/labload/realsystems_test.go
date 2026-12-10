package labload

import (
	"strings"
	"testing"
)

// The shipped file parses: every system is a standard of the scenario, the
// lecture hall among them, and every figure says what it rests on.
func TestRealSystemsParse(t *testing.T) {
	t.Parallel()
	got, err := RealSystems()
	if err != nil {
		t.Fatal(err)
	}
	hall := false
	for _, s := range got {
		hall = hall || s.Standard == "lecture-hall"
		if len(s.Figures) != len(RealFigureNames()) {
			t.Errorf("%s: %d figures", s.Standard, len(s.Figures))
		}
	}
	if !hall {
		t.Error("no real lecture hall")
	}
}

// A figure with no source, an estimate with no value, a lab figure with
// one, an unknown basis or figure, a missing figure and a standard the
// scenario does not hold are each refused.
func TestRealSystemsRefuse(t *testing.T) {
	t.Parallel()
	all := func(over string) string {
		figs := map[string]string{
			FigureSamples:     "{basis: lab, source: s}",
			FigureChanges:     "{basis: estimate, value: 1, source: s}",
			FigureEvaluations: "{basis: estimate, value: 1, source: s}",
			FigureEventLines:  "{basis: unknown, source: s}",
		}
		var b strings.Builder
		b.WriteString("systems:\n  - standard: lecture-hall\n    figures:\n")
		for _, n := range RealFigureNames() {
			b.WriteString("      " + n + ": " + figs[n] + "\n")
		}
		return strings.Replace(b.String(), "lecture-hall", over, 1)
	}
	if _, err := ParseRealSystems([]byte(all("lecture-hall"))); err != nil {
		t.Fatalf("a good file: %v", err)
	}
	for name, doc := range map[string]string{
		"no source":          strings.Replace(all("lecture-hall"), "{basis: lab, source: s}", "{basis: lab}", 1),
		"estimate, no value": strings.Replace(all("lecture-hall"), "{basis: estimate, value: 1, source: s}", "{basis: estimate, source: s}", 1),
		"lab with a value":   strings.Replace(all("lecture-hall"), "{basis: lab, source: s}", "{basis: lab, value: 2, source: s}", 1),
		"unknown basis":      strings.Replace(all("lecture-hall"), "basis: lab", "basis: guess", 1),
		"unknown figure":     strings.Replace(all("lecture-hall"), FigureSamples, "readings_per_s", 1),
		"missing figure":     strings.Replace(all("lecture-hall"), "      "+FigureEventLines+": {basis: unknown, source: s}\n", "", 1),
		"not a standard":     all("ballroom"),
		"negative estimate":  strings.Replace(all("lecture-hall"), "value: 1", "value: -1", 1),
	} {
		if _, err := ParseRealSystems([]byte(doc)); err == nil {
			t.Errorf("%s: taken", name)
		}
	}
}
