package rules_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/expression"
	"github.com/hyperscaleav/omniglass/internal/rules"
)

func correlationCatalog() rules.CorrelationEnvSpec {
	return rules.CorrelationEnvSpec{
		Property: func(k string) (string, bool) {
			t, ok := map[string]string{"power-mode": "string", "link-state": "string", "on-battery": "bool"}[k]
			return t, ok
		},
		Metric: func(k string) bool { return k == "battery-charge" || k == "cell-charge" },
		Several: func(k string) (string, bool) {
			return map[string]string{"link-state": "Gi1, Gi2", "cell-charge": "a, b"}[k], k == "link-state" || k == "cell-charge"
		},
	}
}

func saved(values map[string]string, none ...string) *rules.CorrelationFacts {
	f := &rules.CorrelationFacts{Type: "camera", Product: "cam-1", Values: map[string]*string{}}
	for k, v := range values {
		f.Values[k] = &v
	}
	for _, k := range none {
		f.Values[k] = nil
	}
	return f
}

// What a when says of a pair of events, over what was saved of each.
func TestACorrelationWhenReadsWhatWasSaved(t *testing.T) {
	t.Parallel()
	pdu := &rules.CorrelationFacts{Type: "pdu", Product: "strip"}
	for _, c := range []struct {
		when  string
		event *rules.CorrelationFacts
		want  bool
		err   error
	}{
		{`event.value["battery-charge"] < 10`, saved(map[string]string{"battery-charge": "4"}), true, nil},
		{`event.value["battery-charge"] < 10`, saved(map[string]string{"battery-charge": "80"}), false, nil},
		// One that is not there is never zero, never empty and never "something else".
		{`event.value["battery-charge"] < 10`, saved(nil, "battery-charge"), false, rules.ErrValueNotReported},
		{`event.value["battery-charge"] != 3`, saved(nil, "battery-charge"), false, rules.ErrValueNotReported},
		{`event.value["power-mode"] != "mains"`, saved(nil, "power-mode"), false, rules.ErrValueNotReported},
		{`!(event.value["power-mode"] in ["mains"])`, saved(nil, "power-mode"), false, rules.ErrValueNotReported},
		{`event.value["power-mode"] contains "a"`, saved(nil, "power-mode"), false, rules.ErrValueNotReported},
		{`!event.value["on-battery"]`, saved(nil, "on-battery"), false, rules.ErrValueNotReported},
		{`event.value["on-battery"]`, saved(map[string]string{"on-battery": "true"}), true, nil},
		{`event.value["on-battery"] == false`, saved(map[string]string{"on-battery": "false"}), true, nil},
		// has turns the rule away before the value is read.
		{`!event.has["battery-charge"] || event.value["battery-charge"] < 10`, saved(nil, "battery-charge"), true, nil},
		{`!event.has["battery-charge"] || event.value["battery-charge"] < 10`, saved(map[string]string{"battery-charge": "80"}), false, nil},
		{`event.has["battery-charge"] && event.value["battery-charge"] < 10`, saved(nil, "battery-charge"), false, nil},
		// One nobody looked for cannot be asked about, by has either.
		{`!event.has["battery-charge"]`, saved(nil), false, rules.ErrValueNotSaved},
		{`event.has["battery-charge"]`, nil, false, rules.ErrValueNotSaved},
		{`event.type != "pdu"`, nil, false, rules.ErrValueNotSaved},
		{`related_event.type == "pdu"`, nil, true, nil},
		// A part is named, and the others say nothing of it.
		{`event.value["cell-charge"]["a"] < 10 && event.has["cell-charge"]["a"]`, saved(map[string]string{"cell-charge[a]": "4"}), true, nil},
		{`event.value["cell-charge"]["a"] < 10 || event.value["cell-charge"]["b"] < 10`, saved(map[string]string{"cell-charge[b]": "4"}, "cell-charge[a]"), false, rules.ErrValueNotReported},
		{`event.type == "camera" && event.product == "cam-1" && related_event.type == "pdu"`, saved(nil), true, nil},
		{`relationship.protocol == "ac_power" && relationship.related_event_port == "outlet-3" && relationship.event_port == ""`, saved(nil), true, nil},
	} {
		w, err := rules.CompileCorrelation(correlationCatalogAsSaved(), c.when)
		if err != nil {
			t.Errorf("%s: %v", c.when, err)
			continue
		}
		got, err := w.Holds(rules.CorrelationPair{Event: c.event, Related: pdu, Protocol: "ac_power", RelatedPort: "outlet-3"})
		if got != c.want || !errors.Is(err, c.err) || (err != nil) != (c.err != nil) {
			t.Errorf("%s: %v, %v; want %v, %v", c.when, got, err, c.want, c.err)
		}
	}
}

// correlationCatalogAsSaved is the catalog a saved rule is read against, which
// asks no more whether a value has parts.
func correlationCatalogAsSaved() rules.CorrelationEnvSpec {
	c := correlationCatalog()
	c.Several = nil
	return c
}

// A when that could not mean what it says is refused, at its place.
func TestACorrelationWhenIsRefusedWithItsPlace(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ when, says string }{
		{`event.value["battery-charg"] < 10`, `"battery-charg" is not a property or a metric`},
		{`event.value["link-state"] == "down"`, `name one, for example event.value["link-state"]["Gi1"]`},
		{`event.has["link-state"]`, `name one, for example event.value["link-state"]["Gi1"]`},
		{`event.value[relationship.protocol] == "x"`, "name the key"},
		{`event.value["link-state"][relationship.event_port] == "down"`, "name the part by a constant"},
		{`event == related_event`, "is read by field"},
		{`event["battery-charge"] < 10`, "battery-charge"},
		{`event.value == 3`, "name the key"},
		{`event.location == "hq"`, "location"},
		{`event.value["battery-charge"] == "low"`, "mismatched"},
		{`event.value["battery-charge"]`, "bool"},
		{`system.name == "x"`, "system"},
		{`now() > 3`, "now"},
		{`event.type ==`, "unexpected"},
	} {
		_, err := rules.CompileCorrelation(correlationCatalog(), c.when)
		var at *expression.Error
		if !errors.As(err, &at) || at.Line == 0 || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v, want a refusal with its place that says %q", c.when, err, c.says)
		}
	}
	// Reading a key whole and by part is one thing said two ways.
	if _, err := rules.CompileCorrelation(correlationCatalogAsSaved(), `event.has["cell-charge"] && event.value["cell-charge"]["a"] < 3`); err == nil {
		t.Error("a key read whole and by part is taken")
	}
}

// What is saved of a component's values: the key's own value, or that of its only
// part, and never one of several.
func TestSavingAValueNeverPicksOneOfSeveral(t *testing.T) {
	t.Parallel()
	whole := rules.CorrelationRead{Side: rules.SideEvent, Key: "cell-charge", Metric: true}
	part := whole
	part.Instance = "a"
	w, err := rules.CompileCorrelation(correlationCatalogAsSaved(), `event.value["cell-charge"] < 10`)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		found map[string]string
		want  bool
		err   error
	}{
		{map[string]string{"": "4", "a": "90"}, true, nil},
		{map[string]string{"a": "4"}, true, nil},
		{map[string]string{"a": "4", "b": "4"}, false, rules.ErrValueSeveral},
		{nil, false, rules.ErrValueNotReported},
	} {
		var f rules.CorrelationFacts
		f.Save(whole, c.found)
		if got, err := w.Holds(rules.CorrelationPair{Event: &f}); got != c.want || !errors.Is(err, c.err) {
			t.Errorf("found %v: %v, %v; want %v, %v", c.found, got, err, c.want, c.err)
		}
		f.Save(part, c.found)
		if v, looked := f.Values["cell-charge[a]"]; !looked || (v != nil) != (c.found["a"] != "") {
			t.Errorf("found %v: the part is saved as %v (%v)", c.found, v, looked)
		}
	}
}

// A when that runs too long is an error, and never an answer.
func TestACorrelationWhenThatRunsLongIsAnError(t *testing.T) {
	t.Parallel()
	// Each let doubles the text before it.
	long := `let x0 = event.product + "xxxxxxxx"; `
	for i := range 30 {
		long += fmt.Sprintf("let x%d = x%d + x%d; ", i+1, i, i)
	}
	long += `len(x30) > 0`
	w, err := rules.CompileCorrelation(correlationCatalogAsSaved(), long)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := w.Holds(rules.CorrelationPair{Event: saved(nil)}); ok || err == nil {
		t.Errorf("answered %v, %v, want an error", ok, err)
	}
}
