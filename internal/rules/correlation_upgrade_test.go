package rules_test

import (
	"testing"

	"github.com/hyperscaleav/omniglass/internal/rules"
)

// A when saved before #4604 named what follows event and its cause
// related_event, and read a component's facts off the event itself. The upgrade
// says the same thing in the new names, and touches nothing else.
func TestUpgradeCorrelationWhen(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ old, want string }{
		{`event.type == "display"`, `related_event.component.type == "display"`},
		{`related_event.product == "pdu-8"`, `event.component.product == "pdu-8"`},
		{`event.value["battery-charge"] < 10 && related_event.has["battery-charge"]`,
			`related_event.component.value["battery-charge"] < 10 && event.component.has["battery-charge"]`},
		{`event.value["cell-charge"]["a"] < 10`, `related_event.component.value["cell-charge"]["a"] < 10`},
		{`event["type"] == related_event?.type`, `related_event.component["type"] == event.component?.type`},
		{`event.component.upstream.network != nil`, `related_event.component.upstream.network != nil`},
		{`any(related_event.component.downstream.power, .has["firmware"] && .down)`,
			`any(event.component.downstream.power, .has["firmware"] && .down)`},
		{`let fed = filter(related_event.component.downstream.power, len(.upstream.power) == 1 && !.has["battery-charge"]); any(fed, .down) && all(fed, .down) && any(related_event.component.upstream.network, any(.downstream.network, .answers))`,
			`let fed = filter(event.component.downstream.power, len(.upstream.power) == 1 && !.has["battery-charge"]); any(fed, .down) && all(fed, .down) && any(event.component.upstream.network, any(.downstream.network, .answers))`},
		{`relationship.event_port == "a" && relationship.related_event_port == "b" && relationship.protocol == "network"`,
			`relationship.related_event_port == "a" && relationship.event_port == "b" && relationship.protocol == "network"`},
		{`relationship["event_port"] == ""`, `relationship["related_event_port"] == ""`},
		// A word in a text, a map's key and a member's own name are not the event.
		{`event.type in ["event", "related_event.type"] && event.value["event_port"] == "event.value"`,
			`related_event.component.type in ["event", "related_event.type"] && related_event.component.value["event_port"] == "event.value"`},
		{`{"event": event.type}.event == "x"`, `{"event": related_event.component.type}.event == "x"`},
		{"event.type == \"a\" // event.type is the display\n  || /* related_event */ false",
			"related_event.component.type == \"a\" // event.type is the display\n  || /* related_event */ false"},
		// Text before an event, one character and many bytes long.
		{`"écran €" != event.type`, `"écran €" != related_event.component.type`},
		{`any([event.type], # == "x")`, `any([related_event.component.type], # == "x")`},
		{`false`, `false`},
	} {
		got, err := rules.UpgradeCorrelationWhen(c.old)
		if err != nil || got != c.want {
			t.Errorf("upgrade %q\n got %q, %v\nwant %q", c.old, got, err, c.want)
		}
	}
}

// What cannot be rewritten for certain is an error, never a guess: the rule is
// then switched off.
func TestUpgradeCorrelationWhenRefusesWhatItCannotFollow(t *testing.T) {
	t.Parallel()
	for _, old := range []string{
		`let r = relationship; r.event_port == ""`,
		`relationship[event.type] == ""`,
		`event.type == "a" &&`,
		`len($env) > 0`,
		`let e = event; e != nil`,
		`event.nothing == 1`,
	} {
		if got, err := rules.UpgradeCorrelationWhen(old); err == nil {
			t.Errorf("upgrade %q = %q, want an error", old, got)
		}
	}
}
