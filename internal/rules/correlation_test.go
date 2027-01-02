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
		{`related_event.component.value["battery-charge"] < 10`, saved(map[string]string{"battery-charge": "4"}), true, nil},
		{`related_event.component.value["battery-charge"] < 10`, saved(map[string]string{"battery-charge": "80"}), false, nil},
		// One that is not there is never zero, never empty and never "something else".
		{`related_event.component.value["battery-charge"] < 10`, saved(nil, "battery-charge"), false, rules.ErrValueNotReported},
		{`related_event.component.value["battery-charge"] != 3`, saved(nil, "battery-charge"), false, rules.ErrValueNotReported},
		{`related_event.component.value["power-mode"] != "mains"`, saved(nil, "power-mode"), false, rules.ErrValueNotReported},
		{`!(related_event.component.value["power-mode"] in ["mains"])`, saved(nil, "power-mode"), false, rules.ErrValueNotReported},
		{`related_event.component.value["power-mode"] contains "a"`, saved(nil, "power-mode"), false, rules.ErrValueNotReported},
		{`!related_event.component.value["on-battery"]`, saved(nil, "on-battery"), false, rules.ErrValueNotReported},
		{`related_event.component.value["on-battery"]`, saved(map[string]string{"on-battery": "true"}), true, nil},
		{`related_event.component.value["on-battery"] == false`, saved(map[string]string{"on-battery": "false"}), true, nil},
		// has turns the rule away before the value is read.
		{`!related_event.component.has["battery-charge"] || related_event.component.value["battery-charge"] < 10`, saved(nil, "battery-charge"), true, nil},
		{`!related_event.component.has["battery-charge"] || related_event.component.value["battery-charge"] < 10`, saved(map[string]string{"battery-charge": "80"}), false, nil},
		{`related_event.component.has["battery-charge"] && related_event.component.value["battery-charge"] < 10`, saved(nil, "battery-charge"), false, nil},
		// One nobody looked for cannot be asked about, by has either.
		{`!related_event.component.has["battery-charge"]`, saved(nil), false, rules.ErrValueNotSaved},
		{`related_event.component.has["battery-charge"]`, nil, false, rules.ErrValueNotSaved},
		{`related_event.component.type != "pdu"`, nil, false, rules.ErrValueNotSaved},
		{`event.component.type == "pdu"`, nil, true, nil},
		// A part is named, and the others say nothing of it.
		{`related_event.component.value["cell-charge"]["a"] < 10 && related_event.component.has["cell-charge"]["a"]`, saved(map[string]string{"cell-charge[a]": "4"}), true, nil},
		{`related_event.component.value["cell-charge"]["a"] < 10 || related_event.component.value["cell-charge"]["b"] < 10`, saved(map[string]string{"cell-charge[b]": "4"}, "cell-charge[a]"), false, rules.ErrValueNotReported},
		{`related_event.component.type == "camera" && related_event.component.product == "cam-1" && event.component.type == "pdu"`, saved(nil), true, nil},
		{`relationship.protocol == "ac_power" && relationship.event_port == "outlet-3" && relationship.related_event_port == ""`, saved(nil), true, nil},
	} {
		w, err := rules.CompileCorrelation(correlationCatalogAsSaved(), c.when)
		if err != nil {
			t.Errorf("%s: %v", c.when, err)
			continue
		}
		got, err := w.Holds(rules.CorrelationPair{Event: pdu, Related: c.event, Protocol: "ac_power", EventPort: "outlet-3"})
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
		{`related_event.component.value["battery-charg"] < 10`, `"battery-charg" is not a property or a metric`},
		{`related_event.component.value["link-state"] == "down"`, `name one, for example related_event.component.value["link-state"]["Gi1"]`},
		{`related_event.component.has["link-state"]`, `name one, for example related_event.component.value["link-state"]["Gi1"]`},
		{`related_event.component.value[relationship.protocol] == "x"`, "name the key"},
		{`related_event.component.value["link-state"][relationship.related_event_port] == "down"`, "name the part by a constant"},
		{`related_event == event`, "is read by field"},
		{`related_event["battery-charge"] < 10`, "battery-charge"},
		{`related_event.component.value == 3`, "name the key"},
		{`related_event.location == "hq"`, "location"},
		{`related_event.component.value["battery-charge"] == "low"`, "mismatched"},
		{`related_event.component.value["battery-charge"]`, "bool"},
		{`system.name == "x"`, "system"},
		{`now() > 3`, "now"},
		{`related_event.component.type ==`, "unexpected"},
	} {
		_, err := rules.CompileCorrelation(correlationCatalog(), c.when)
		var at *expression.Error
		if !errors.As(err, &at) || at.Line == 0 || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v, want a refusal with its place that says %q", c.when, err, c.says)
		}
	}
	// Reading a key whole and by part is one thing said two ways.
	if _, err := rules.CompileCorrelation(correlationCatalogAsSaved(), `related_event.component.has["cell-charge"] && related_event.component.value["cell-charge"]["a"] < 3`); err == nil {
		t.Error("a key read whole and by part is taken")
	}
}

// What is saved of a component's values: the key's own value, or that of its only
// part, and never one of several.
func TestSavingAValueNeverPicksOneOfSeveral(t *testing.T) {
	t.Parallel()
	whole := rules.CorrelationRead{Side: rules.SideRelatedEvent, Key: "cell-charge", Metric: true}
	part := whole
	part.Instance = "a"
	w, err := rules.CompileCorrelation(correlationCatalogAsSaved(), `related_event.component.value["cell-charge"] < 10`)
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
		if got, err := w.Holds(rules.CorrelationPair{Related: &f}); got != c.want || !errors.Is(err, c.err) {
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
	long := `let x0 = related_event.component.product + "xxxxxxxx"; `
	for i := range 30 {
		long += fmt.Sprintf("let x%d = x%d + x%d; ", i+1, i, i)
	}
	long += `len(x30) > 0`
	w, err := rules.CompileCorrelation(correlationCatalogAsSaved(), long)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := w.Holds(rules.CorrelationPair{Related: saved(nil)}); ok || err == nil {
		t.Errorf("answered %v, %v, want an error", ok, err)
	}
}

// The names #4604 added: the event rule's name, the types above a component's
// own, and a system's.
func TestACorrelationWhenReadsNamesAndTypes(t *testing.T) {
	t.Parallel()
	display := &rules.CorrelationFacts{Name: "reachability-lost", Type: "interactive-display", Types: []string{"interactive-display", "display"}}
	room := &rules.CorrelationFacts{Name: "room-down", OnSystem: true, SystemTypes: []string{"huddle", "meeting-room"}, Types: []string{}}
	unsaved := &rules.CorrelationFacts{Type: "display"}
	for _, c := range []struct {
		when  string
		event *rules.CorrelationFacts
		want  bool
		err   error
	}{
		{`"display" in event.component.types`, display, true, nil},
		{`"interactive-display" in event.component.types`, display, true, nil},
		{`"pdu" in event.component.types`, display, false, nil},
		{`event.component.type == "display"`, display, false, nil},
		{`event.name == "reachability-lost"`, display, true, nil},
		{`event.name in ["outlet-off", "room-down"]`, room, true, nil},
		{`"meeting-room" in event.system.types`, room, true, nil},
		// Nobody saved them, so nothing is claimed by their absence.
		{`!("display" in event.component.types)`, unsaved, false, rules.ErrValueNotSaved},
		{`event.name != "x"`, unsaved, false, rules.ErrValueNotSaved},
		// The wrong one of component and system.
		{`event.component.type != "x"`, room, false, rules.ErrNoComponent},
		{`!("huddle" in event.system.types)`, display, false, rules.ErrNoSystem},
	} {
		w, err := rules.CompileCorrelation(correlationCatalogAsSaved(), c.when)
		if err != nil {
			t.Errorf("%s: %v", c.when, err)
			continue
		}
		got, err := w.Holds(rules.CorrelationPair{Event: c.event})
		if got != c.want || !errors.Is(err, c.err) || (err != nil) != (c.err != nil) {
			t.Errorf("%s: %v, %v; want %v, %v", c.when, got, err, c.want, c.err)
		}
	}
}

// A name from before #4604 is refused with the one to write instead.
func TestAnOldNameSaysTheNewOne(t *testing.T) {
	t.Parallel()
	for when, says := range map[string]string{
		`event.type == "pdu"`:                    "event.type is now event.component.type",
		`related_event.product == "x"`:           "related_event.product is now related_event.component.product",
		`event.value["battery-charge"] < 1`:      "event.value is now event.component.value",
		`related_event.has["battery-charge"]`:    "related_event.has is now related_event.component.has",
		`let c = event.component; c.type == ""`:  "read type straight from event.component",
		`let s = event.system; len(s.types) > 0`: "read types straight from event.system",
		`event.system == related_event.system`:   "name what of the system you mean",
		`event.system.name == "x"`:               "an event's system has no name: it has types",
	} {
		_, err := rules.CompileCorrelation(correlationCatalog(), when)
		if err == nil || !strings.Contains(err.Error(), says) {
			t.Errorf("%s: %v, want a refusal that says %q", when, err, says)
		}
	}
}
