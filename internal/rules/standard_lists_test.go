package rules_test

import (
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/rules"
)

// lecture is a standard whose sensors slot holds temperature sensors, with
// the system's own calc outputs in the catalog beside them.
var lecture = rules.StandardEnvSpec{
	Slots: []string{"sensors", "displays"},
	Property: func(k string) (string, bool) {
		switch k {
		case "power-state", "health":
			return "string", true
		case "muted":
			return "bool", true
		}
		return "", false
	},
	Metric: func(k string) bool { return k == "temperature" || k == "room-temperature" },
}

// six is a sensors slot of six members reading the temperatures given.
func six(temps ...string) rules.SlotState {
	s := rules.SlotState{Name: "sensors", Quorum: 4}
	for i, v := range temps {
		s.Members = append(s.Members, rules.ListMember{Member: "sensor-" + string(rune('a'+i)), Slot: "sensors",
			Values: map[string]string{"temperature": v}})
	}
	return s
}

// A system rule reads a slot's members as a list (#3655): the average of six
// sensors through sum and len fires over the line and clears under it, and
// the keys it reads are indexed on the slot.
func TestARuleReadsTheAverageOfASlotsMembers(t *testing.T) {
	t.Parallel()
	j, err := rules.CompileStandard(lecture, `sum(slot.sensors.members, #["temperature"]) / len(slot.sensors.members) > 30`, "")
	if err != nil {
		t.Fatal(err)
	}
	hot := rules.Fill{Slots: map[string]rules.SlotState{"sensors": six("31", "32", "29", "33", "30", "31")}}
	if got, applies, err := j.DecideFill(hot, nil); err != nil || !applies || got != rules.Fire {
		t.Fatalf("an average of 31 = %v applies %v (%v), want Fire", got, applies, err)
	}
	cool := rules.Fill{Slots: map[string]rules.SlotState{"sensors": six("21", "22", "29", "23", "20", "21")}}
	if got, _, err := j.DecideFill(cool, nil); err != nil || got != rules.Clear {
		t.Fatalf("an average of 22.7 = %v (%v), want Clear", got, err)
	}
	if r := j.ListReads(); len(r) != 1 || r[0].Slot != "sensors" || r[0].Key != "temperature" || !r[0].Metric {
		t.Fatalf("list reads = %+v, want sensors/temperature, a metric", r)
	}
	if len(j.SlotsRead()) != 0 || strings.Join(j.ListSlots(), ",") != "sensors" {
		t.Fatalf("member slots %v, list slots %v: a list read is no per-member fill", j.SlotsRead(), j.ListSlots())
	}
}

// A slot read by name gives its counts and its quorum, and each member its
// name, its slot and the effect of its open alarms.
func TestARuleReadsASlotsCounts(t *testing.T) {
	t.Parallel()
	s := six("20", "20", "20", "20", "20", "20")
	s.Members[0].Effect, s.Members[1].Effect, s.Members[2].Effect, s.Members[3].Effect = "outage", "outage", "outage", "degraded"
	for _, c := range []struct {
		fire string
		want rules.Action
	}{
		{`slot.sensors.satisfying < slot.sensors.quorum`, rules.Fire},
		{`slot.sensors.satisfying == 3 && slot.sensors.healthy == 2`, rules.Fire},
		{`slot.sensors.name == "sensors" && len(slot.sensors.members) == 6`, rules.Fire},
		{`slot.sensors.members[0].name == "sensor-a" && slot.sensors.members[0].slot == "sensors"`, rules.Fire},
		{`count(slot.sensors.members, .alarm_effect == "outage") == 3`, rules.Fire},
		{`all(slot.sensors.members, .alarm_effect == "none")`, rules.Clear},
	} {
		j, err := rules.CompileStandard(lecture, c.fire, "")
		if err != nil {
			t.Fatalf("%s: %v", c.fire, err)
		}
		got, applies, err := j.DecideFill(rules.Fill{Slots: map[string]rules.SlotState{"sensors": s}}, nil)
		if err != nil || !applies || got != c.want {
			t.Errorf("%s = %v applies %v (%v), want %v", c.fire, got, applies, err, c.want)
		}
		reads := strings.Contains(c.fire, "satisf") || strings.Contains(c.fire, "alarm_effect")
		if j.ReadsAlarms() != reads {
			t.Errorf("%s: ReadsAlarms is %v", c.fire, j.ReadsAlarms())
		}
	}
	for _, gone := range []string{`slot.sensors.impact == "none"`, `len(slot.sensors.assigned_to) > 1`, `all(slot.sensors.members, .satisfying)`, `each.quorum > 1`} {
		if _, err := rules.CompileStandard(lecture, gone, ""); err == nil {
			t.Errorf("%s compiled, want refused: no such field", gone)
		}
	}
}

// A list read over an empty or inactive slot, or a member that reports no
// value of a key the rule reads, does not apply, as a per-member read does not.
func TestAListReadOverWhatIsNotThereDoesNotApply(t *testing.T) {
	t.Parallel()
	j, err := rules.CompileStandard(lecture, `sum(slot.sensors.members, #["temperature"]) > 0`, "")
	if err != nil {
		t.Fatal(err)
	}
	quiet := six("20", "21")
	quiet.Members[1].Values = map[string]string{}
	for name, f := range map[string]rules.Fill{
		"no slot":           {},
		"a member is quiet": {Slots: map[string]rules.SlotState{"sensors": quiet}},
	} {
		if got, applies, err := j.DecideFill(f, nil); applies || got != rules.Hold || err != nil {
			t.Errorf("%s: %v applies %v (%v), want Hold, not applying", name, got, applies, err)
		}
	}
	if m := j.MissingFill(rules.Fill{Slots: map[string]rules.SlotState{"sensors": quiet}}); !strings.Contains(m, "sensor-b reports no temperature") {
		t.Errorf("missing = %q, want it to name the quiet member", m)
	}
}

// A system rule reads its system's own values, a calc output among them, as
// system["key"]; a system with no value of it does not apply.
func TestARuleReadsItsSystemsOwnValues(t *testing.T) {
	t.Parallel()
	j, err := rules.CompileStandard(lecture, `system["room-temperature"] > 27`, `system["room-temperature"] < 25`)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		v       string
		want    rules.Action
		applies bool
	}{{"28.5", rules.Fire, true}, {"26", rules.Hold, true}, {"24", rules.Clear, true}, {"", rules.Hold, false}} {
		f := rules.Fill{System: map[string]string{}}
		if c.v != "" {
			f.System["room-temperature"] = c.v
		}
		if got, applies, err := j.DecideFill(f, nil); err != nil || applies != c.applies || got != c.want {
			t.Errorf("room-temperature %q = %v applies %v (%v), want %v", c.v, got, applies, err, c.want)
		}
	}
	if r := j.SystemReads(); len(r) != 1 || r[0].Key != "room-temperature" || !r[0].Metric {
		t.Fatalf("system reads = %+v", r)
	}
	if e := refusal(t, `system["room_temperature"] > 1`); !strings.Contains(e.Message, "not a property or a metric") || e.Column != 8 {
		t.Fatalf("an unknown system key refused as %+v", e)
	}
	if e := refusal(t, `len(system) > 1`); !strings.Contains(e.Message, `system["<key>"]`) {
		t.Fatalf("system read whole refused as %+v", e)
	}
}

// A key read through a list keeps to the list it walks: a predicate over one
// slot's members reads that slot's members, a filter's too.
func TestListKeysKeepToTheListTheyWalk(t *testing.T) {
	t.Parallel()
	j, err := rules.CompileStandard(lecture,
		`len(filter(slot.sensors.members, #["temperature"] > 30)) > 0 && any(slot.displays.members, #["power-state"] == "on")`, "")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range j.ListReads() {
		got = append(got, r.Slot+"/"+r.Key)
	}
	if strings.Join(got, " ") != "displays/power-state sensors/temperature" {
		t.Fatalf("list reads = %v", got)
	}
}

// A rule that fires on what a service lists never has a member's alarm behind it.
// One that reads the alarms too may, so it is left to the alarms.
func TestWhichRulesFireOnWhatAServiceLists(t *testing.T) {
	t.Parallel()
	for fire, want := range map[string]bool{
		`any(slots, .satisfying < .quorum && any(.members, .presence == "missing"))`:    true,
		`any(slot.meetings.members, .presence == "missing")`:                            true,
		`any(members, .presence == "missing" || .alarm_effect == "outage")`:             false,
		`any(slots, .satisfying < .quorum && any(.members, .alarm_effect == "outage"))`: false,
		`any(slots, len(.members) < .quorum)`:                                           false,
		`slot.display["power-state"] == "off"`:                                          false,
	} {
		if got := rules.FiresOnListing(fire); got != want {
			t.Errorf("%s: %v, want %v", fire, got, want)
		}
	}
}
