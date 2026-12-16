package rules_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/expression"
	"github.com/hyperscaleav/omniglass/internal/rules"
)

var classroom = rules.StandardEnvSpec{
	Slots: []string{"control-system", "projection", "room-mic"},
	Property: func(k string) (string, bool) {
		switch k {
		case "power-state", "video-input", "signal-state", "selected-source":
			return "string", true
		case "muted":
			return "bool", true
		}
		return "", false
	},
	Metric: func(k string) bool { return k == "light-source-hours" },
}

const (
	noPictureFire  = `slot.projection["power-state"] == "on" && slot.projection["video-input"] == slot.projection.expected_input && slot.projection["signal-state"] == "absent"`
	noPictureClear = `slot.projection["signal-state"] == "present" || slot.projection["video-input"] != slot.projection.expected_input`
	routingFire    = `slot["control-system"]["selected-source"][slot.projection.route_instance] != slot.projection["video-input"]`
	routingClear   = `slot["control-system"]["selected-source"][slot.projection.route_instance] == slot.projection["video-input"]`
)

func projector(power, input, signal string) rules.SlotMember {
	return rules.SlotMember{Member: "proj-1", ExpectedInput: "hdmi1", RouteInstance: "out1",
		Values: map[string]string{"power-state": power, "video-input": input, "signal-state": signal}}
}

func processor(out1 string) rules.SlotMember {
	return rules.SlotMember{Member: "core-1", Instances: map[string]map[string]string{"selected-source": {"out1": out1, "out2": "hdmi1"}}}
}

// No picture on the expected input fires only while the projector is on, on
// the input its slot expects, with no signal; it holds when the room empties
// and clears only when the signal returns (#3205, clear means resolved).
func TestNoPictureOnTheExpectedInput(t *testing.T) {
	t.Parallel()
	j, err := rules.CompileStandard(classroom, noPictureFire, noPictureClear)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name string
		p    rules.SlotMember
		want rules.Action
	}{
		{"on, expected input, no signal", projector("on", "hdmi1", "absent"), rules.Fire},
		{"powered off with the signal still absent holds", projector("standby", "hdmi1", "absent"), rules.Hold},
		{"the signal returns", projector("on", "hdmi1", "present"), rules.Clear},
		{"moved off the expected input", projector("on", "hdmi2", "absent"), rules.Clear},
	} {
		got, applies, err := j.Decide(map[string]rules.SlotMember{"projection": c.p}, nil)
		if err != nil || !applies || got != c.want {
			t.Errorf("%s: Decide = %v (applies %v, err %v), want %v", c.name, got, applies, err, c.want)
		}
	}
	if got := j.SlotsRead(); strings.Join(got, ",") != "projection" {
		t.Errorf("slots read = %v, want [projection]", got)
	}
}

// Routing mismatch reads the processor's selected source for the output that
// feeds the projector's member, by instance.
func TestRoutingMismatch(t *testing.T) {
	t.Parallel()
	j, err := rules.CompileStandard(classroom, routingFire, routingClear)
	if err != nil {
		t.Fatal(err)
	}
	b := map[string]rules.SlotMember{"control-system": processor("hdmi1"), "projection": projector("on", "hdmi3", "present")}
	if got, _, err := j.Decide(b, nil); err != nil || got != rules.Fire {
		t.Fatalf("hdmi1 routed while the projector sits on hdmi3 = %v (%v), want Fire", got, err)
	}
	b["control-system"] = processor("hdmi3")
	if got, _, _ := j.Decide(b, nil); got != rules.Clear {
		t.Fatalf("routes agreeing = %v, want Clear", got)
	}
	var reads []string
	for _, r := range j.Reads() {
		reads = append(reads, r.Slot+"/"+r.Key)
		if r.Key == "selected-source" && !r.Instanced {
			t.Errorf("selected-source read as one value, want by instance")
		}
	}
	if strings.Join(reads, " ") != "control-system/selected-source projection/video-input" {
		t.Errorf("reads = %v", reads)
	}
}

// A rule that reads an empty slot, an unset declaration or a key the member
// has not reported does not apply: it neither fires nor clears.
func TestARuleThatReadsWhatIsNotThereDoesNotApply(t *testing.T) {
	t.Parallel()
	j, err := rules.CompileStandard(classroom, routingFire, routingClear)
	if err != nil {
		t.Fatal(err)
	}
	noRoute := projector("on", "hdmi3", "present")
	noRoute.RouteInstance = ""
	for name, b := range map[string]map[string]rules.SlotMember{
		"no processor":     {"projection": projector("on", "hdmi3", "present")},
		"no route":         {"control-system": processor("hdmi1"), "projection": noRoute},
		"nothing reported": {"control-system": {Member: "core-1"}, "projection": projector("on", "hdmi3", "present")},
	} {
		if got, applies, err := j.Decide(b, nil); applies || got != rules.Hold || err != nil {
			t.Errorf("%s: Decide = %v applies %v (%v), want Hold, not applying", name, got, applies, err)
		}
	}
}

func refusal(t *testing.T, fire string) *expression.Error {
	t.Helper()
	_, err := rules.CompileStandard(classroom, fire, "")
	var ce *rules.CriteriaError
	var ee *expression.Error
	if !errors.As(err, &ce) || !errors.As(err, &ee) {
		t.Fatalf("CompileStandard(%q) = %v, want a positioned criteria error", fire, err)
	}
	return ee
}

// A slot the standard does not declare, a key not in the catalog (snake_case
// included), a metric, or a slot read without a name is refused at save with
// its line and column (the architect's ruling: exact names, checked at save).
func TestAStandardRuleIsRefusedAtSaveNamingWhere(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		fire, want string
		col        int
	}{
		{`slot.projector["signal-state"] == "absent"`, `"projector" is not a slot of this standard`, 6},
		{`slot.projection["signal_state"] == "absent"`, `"signal_state" is not a property or a metric in the catalog`, 17},
		{`true`, `reads nothing of its system`, 1},
		{`slot.projection["signal-state"] == 3`, `mismatched types`, 0},
		{`len(slot) > 0`, `slot is read by name`, 5},
	} {
		e := refusal(t, c.fire)
		if !strings.Contains(e.Message, c.want) || e.Line != 1 || (c.col != 0 && e.Column != c.col) {
			t.Errorf("%q refused as %+v, want %q at line 1 column %d", c.fire, e, c.want, c.col)
		}
	}
}

// A refusal's example reads a hyphenated slot in brackets, the only way it
// compiles: slot.room-mic would read slot.room minus mic.
func TestARefusalsExampleWritesAHyphenatedSlotInBrackets(t *testing.T) {
	t.Parallel()
	e := refusal(t, `slot["room-mic"]["mutd"] == true`)
	if !strings.Contains(e.Message, `slot["room-mic"]["signal-state"]`) || strings.Contains(e.Message, "slot.room-mic") {
		t.Fatalf("refusal = %q, want its example as slot[\"room-mic\"][\"signal-state\"]", e.Message)
	}
	if e := refusal(t, `slot.projection["signal_state"] == "absent"`); !strings.Contains(e.Message, `slot.projection["signal-state"]`) {
		t.Fatalf("refusal = %q, want a plain slot name to stay dotted", e.Message)
	}
}

// A bool property reads as a truth value.
func TestABoolKeyReadsAsABool(t *testing.T) {
	t.Parallel()
	j, err := rules.CompileStandard(classroom, `slot["room-mic"]["muted"]`, "")
	if err != nil {
		t.Fatal(err)
	}
	got, _, err := j.Decide(map[string]rules.SlotMember{"room-mic": {Member: "mic-1", Values: map[string]string{"muted": "true"}}}, nil)
	if err != nil || got != rules.Fire {
		t.Fatalf("muted true = %v (%v), want Fire", got, err)
	}
}

// A metric reads as its current number (Fred's ruling of 2026-12-05 on #3200:
// standard rules may read metric keys).
func TestAMetricKeyReadsAsANumber(t *testing.T) {
	t.Parallel()
	j, err := rules.CompileStandard(classroom, `slot.projection["light-source-hours"] > 20000`, "")
	if err != nil {
		t.Fatal(err)
	}
	b := map[string]rules.SlotMember{"projection": {Member: "proj-1", Values: map[string]string{"light-source-hours": "21000.5"}}}
	if got, applies, err := j.Decide(b, nil); err != nil || !applies || got != rules.Fire {
		t.Fatalf("21000.5 hours = %v applies %v (%v), want Fire", got, applies, err)
	}
	b["projection"].Values["light-source-hours"] = "12"
	if got, _, _ := j.Decide(b, nil); got != rules.Clear {
		t.Fatalf("12 hours = %v, want Clear", got)
	}
	if r := j.Reads(); len(r) != 1 || !r[0].Metric {
		t.Fatalf("reads = %+v, want one metric read", r)
	}
}

// A routing rule whose output the processor does not report does not apply:
// a map miss must never read as "" and fire (review of #3205).
func TestAnInstanceNotReportedDoesNotApply(t *testing.T) {
	t.Parallel()
	j, err := rules.CompileStandard(classroom, routingFire, routingClear)
	if err != nil {
		t.Fatal(err)
	}
	b := map[string]rules.SlotMember{
		"control-system": {Member: "core-1", Instances: map[string]map[string]string{"selected-source": {"out2": "hdmi1"}}},
		"projection":     projector("on", "hdmi1", "present"),
	}
	if got, applies, err := j.Decide(b, nil); applies || got != rules.Hold || err != nil {
		t.Fatalf("out1 unreported = %v applies %v (%v), want Hold, not applying", got, applies, err)
	}
	if _, err := rules.CompileStandard(classroom, `slot["control-system"]["selected-source"][slot.projection["video-input"]] == "x"`, ""); err == nil {
		t.Fatal("an instance indexed by a reading compiled; want it refused (a constant or slot.<name>.route_instance)")
	}
}

// The walk reads the tree the compile checks: a slot read inside a
// one-argument list form is seen, so a rule over it does not apply without
// its member, and such a rule is not refused as reading no slot.
func TestTheWalkSeesSlotsInsideListForms(t *testing.T) {
	t.Parallel()
	j, err := rules.CompileStandard(classroom, `any([slot["room-mic"].expected_input == ""])`, `slot.projection["power-state"] == "on"`)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(j.SlotsRead(), ","); got != "projection,room-mic" {
		t.Fatalf("slots read = %s, want projection,room-mic", got)
	}
	if got, applies, _ := j.Decide(map[string]rules.SlotMember{"projection": projector("on", "hdmi1", "present")}, nil); applies || got != rules.Hold {
		t.Fatalf("no room-mic member = %v applies %v, want Hold, not applying", got, applies)
	}
	if _, err := rules.CompileStandard(classroom, `all([slot.projection["power-state"] == "on", slot.projection["signal-state"] == "absent"])`, ""); err != nil {
		t.Fatalf("a one-argument all over a slot was refused: %v", err)
	}
}

// A system event rule declares the slots its criteria read (#3253): the
// slots a standard it binds to must declare, a declaration read included.
func TestARuleNamesTheSlotsItReads(t *testing.T) {
	t.Parallel()
	got, err := rules.SlotsNamed(routingFire, `slot.projection.expected_input == "hdmi1"`)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, ",") != "control-system,projection" {
		t.Errorf("slots = %v, want control-system and projection", got)
	}
	if _, err := rules.SlotsNamed(`slot[x]["k"] == "y"`, ""); err == nil {
		t.Error("a slot named by a variable was accepted")
	}
}
