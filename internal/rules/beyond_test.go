package rules

import (
	"reflect"
	"strings"
	"testing"
)

var beyondSpec = StandardEnvSpec{
	Slots:    []string{"seat"},
	Property: func(k string) (string, bool) { return "string", k == "state" },
	Metric:   func(k string) bool { return k == "temp" },
}

func TestWhatASystemRuleReadsBeyondValues(t *testing.T) {
	for _, c := range []struct {
		fire, clear string
		want        bool
	}{
		{`system["state"] == "bad"`, "", false},
		{`system["temp"] > var["max"]`, "", false},
		{`slot.seat["state"] != slot.seat.expected_input`, "", false},
		{`slot.seat["state"] == "bad" && slot.seat.member != "x"`, "", false},
		{`any(slot.seat.members, #["state"] == "bad")`, "", false},
		{`count(slot.seat.members, #["state"] == "ok") < slot.seat.quorum`, "", false},
		{`len(filter(slot.seat.members, #["state"] == "bad")) > 1`, "", false},
		{`slot.seat.members[0]["state"] == "bad"`, "", false},
		{`sum(slot.seat.members, #["temp"]) > 50`, "", false},

		{`any(members, .alarm_effect == "outage") || system["state"] == "bad"`, "", true},
		{`slot.seat.satisfying < slot.seat.quorum || system["state"] == "bad"`, "", true},
		{`slot.seat.healthy < 2 || system["state"] == "bad"`, "", true},
		{`any(slots, .satisfying < .quorum) || system["state"] == "bad"`, "", true},
		{`any(slots, len(.members) < .quorum) || system["state"] == "bad"`, "", true},
		{`len(unslotted) > 0 || system["state"] == "bad"`, "", true},
		{`none(members, #["state"] == "ok") || system["state"] == "bad"`, "", true},
		{`any(slot.seat.members, .alarm_effect == "outage" || #["state"] == "bad")`, "", true},
		{`any(slot.seat.members, .presence == "missing") || system["state"] == "bad"`, "", true},
		{`slot.seat.members[0].alarm_effect == "outage" || system["state"] == "bad"`, "", true},
		{`len(slot.seat.members) < slot.seat.quorum || system["state"] == "bad"`, "", true},
		{`count(slot.seat.members, true) < 2 || system["state"] == "bad"`, "", true},
		{`system["state"] == "bad"`, `system["state"] == "ok" && slot.seat.satisfying > 0`, true},
	} {
		j, err := CompileStandard(beyondSpec, c.fire, c.clear)
		if err != nil {
			t.Errorf("%s: %v", c.fire, err)
			continue
		}
		if got := j.ReadsBeyondValues(); got != c.want {
			t.Errorf("%s (clear %q): reads beyond values %v, want %v", c.fire, c.clear, got, c.want)
		}
	}
}

func TestWhatACalcRuleReadsBeyondValues(t *testing.T) {
	in := []TypedInput{{Alias: "level", Key: "level", ValueType: ValueNumber}}
	for _, c := range []struct {
		expr string
		want bool
	}{
		{`max(level)`, false},
		{`avg(level) + var["offset"]`, false},
		{`sum(members, .value.level)`, false},
		{`count(members, .has.level && .value.level > 5) + 0.0`, false},
		{`len(filter(members, .has.level and .value.level > 5)) + 0.0`, false},
		{`members[0].value.level`, false},

		{`max(level) + len(members)`, true},
		{`count(members, !.has.level) + 0.0`, true},
		{`count(members, .has.level == false) + 0.0`, true},
		{`sum(members, .has.level ? 0 : 1) + 0.0`, true},
		{`count(members, .name == "x") + 0.0`, true},
		{`count(members, true) + max(level)`, true},
	} {
		p, err := CompileCalc(OwnerSystem, in, CalcReduce{Expr: c.expr}, ValueNumber)
		if err != nil {
			t.Errorf("%s: %v", c.expr, err)
			continue
		}
		if got := p.ReadsBeyondValues(); got != c.want {
			t.Errorf("%s: reads beyond values %v, want %v", c.expr, got, c.want)
		}
	}
}

// Everything a rule can read by a fixed name is placed, taken from the
// environments the rules compile against, so a new one can't slip by.
func TestEveryReadIsPlaced(t *testing.T) {
	j, err := CompileStandard(beyondSpec, `slot.seat["state"] == "bad" || any(members, #["temp"] > 1)`, "")
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	keys := map[string]bool{"state": true, "temp": true}
	var walk func(t reflect.Type, prefix string)
	placed := func(name string) {
		seen++
		if _, ok := readBeyond[name]; !ok {
			t.Errorf("a rule can read %s, and readBeyond does not say whether an alarm can stand on it with no value", name)
		}
	}
	fields := func(rt reflect.Type) map[string]reflect.Type {
		out := map[string]reflect.Type{}
		for i := range rt.NumField() {
			out[strings.Split(rt.Field(i).Tag.Get("expr"), ",")[0]] = rt.Field(i).Type
		}
		return out
	}
	walk = func(rt reflect.Type, prefix string) {
		for name, ft := range fields(rt) {
			if keys[name] {
				continue
			}
			placed(prefix + name)
			if ft.Kind() == reflect.Slice && ft.Elem().Kind() == reflect.Struct {
				if name == ListSlots {
					walk(ft.Elem(), "slot.")
				} else {
					walk(ft.Elem(), "member.")
				}
			}
		}
	}
	walk(j.top, "")
	for _, slot := range fields(fields(j.top)["slot"]) {
		walk(slot, "slot.")
	}
	in := []TypedInput{{Alias: "level", Key: "level", ValueType: ValueNumber}}
	p, err := CompileCalc(OwnerSystem, in, CalcReduce{Expr: "max(level)"}, ValueNumber)
	if err != nil {
		t.Fatal(err)
	}
	for name, ft := range fields(p.envType) {
		if name == "level" {
			continue
		}
		placed(name)
		if name == ListMembers {
			for f := range fields(ft.Elem()) {
				placed("record." + f)
			}
		}
	}
	if seen < 30 {
		t.Errorf("only %d reads were checked", seen)
	}
	if !isBeyond("something new") {
		t.Error("a read nobody placed must keep an alarm open")
	}
}
