package rules

import (
	"strings"
	"testing"
)

var leftSpec = StandardEnvSpec{
	Slots:    []string{"seat"},
	Property: func(k string) (string, bool) { return "string", k == "state" || k == "mode" },
	Metric:   func(k string) bool { return k == "temp" },
}

// A rule is evaluated on what is left once a value is removed: what needs the value
// is unknown, and never true for want of it. state is removed in every case.
func TestARuleIsEvaluatedOnWhatIsLeft(t *testing.T) {
	const out = `any(members, .alarm_effect == "outage")`
	for _, c := range []struct {
		fire, clear string
		down        bool
		want        Action
		needed      bool
	}{
		{out + ` || system["state"] == "bad"`, "", true, Fire, false},
		{out + ` || system["state"] == "bad"`, "", false, Clear, true},
		{out + ` && system["state"] == "bad"`, "", true, Clear, true},
		{out + ` && system["state"] == "bad"`, "", false, Clear, false},
		{`system["state"] != "good"`, "", true, Clear, true},
		{`not (system["state"] == "good")`, "", true, Clear, true},
		{`system["state"] == ""`, "", true, Clear, true},
		{`slot.seat["state"] == "bad" || slot.seat["mode"] == "test"`, "", true, Fire, false},
		{`slot.seat["state"] != slot.seat.expected_input`, "", true, Clear, true},
		{`system["temp"] < 10 || ` + out, "", true, Fire, false},
		{`system["temp"] < 10`, "", true, Clear, true},
		// What is left shows the rule does not fire: its clear decides, unless it
		// needs the removed value.
		{out, `system["state"] == "good"`, false, Clear, true},
		{out, `slot.seat["mode"] == "live" && system["state"] == "good"`, false, Hold, false},
		{out, `slot.seat["mode"] == "live" || system["state"] == "good"`, false, Clear, true},
		{out + ` && system["state"] == "bad"`, `slot.seat["mode"] == "live"`, false, Hold, false},
		// It can't be shown to fire, so a clear does not hold it open.
		{out + ` || system["state"] == "bad"`, `slot.seat["mode"] == "live"`, false, Clear, true},
	} {
		j, err := CompileStandard(leftSpec, c.fire, c.clear)
		if err != nil {
			t.Errorf("%s: %v", c.fire, err)
			continue
		}
		lost := map[string]bool{"state": true, "temp": true}
		m := ListMember{ID: "1", Member: "codec", Slot: "seat"}
		if c.down {
			m.Effect = effectOutage
		}
		f := Fill{Members: map[string]SlotMember{"seat": {Member: "codec", ExpectedInput: "hdmi", Values: map[string]string{"mode": "test"}, Lost: lost}},
			All: []ListMember{m}, SystemLost: lost}
		action, needed, applies, err := j.DecideLeft(f, nil)
		if err != nil || !applies || action != c.want || needed != c.needed {
			t.Errorf("%s (clear %q, down %v): %v, needed %v, applies %v, %v; want %v, needed %v", c.fire, c.clear, c.down, action, needed, applies, err, c.want, c.needed)
		}
	}
}

// A value that is missing for any other reason holds the rule, as it does with
// nothing removed.
func TestARuleWaitsForAValueNothingRemoved(t *testing.T) {
	j, err := CompileStandard(leftSpec, `any(members, .alarm_effect == "outage") || system["state"] == "bad" || system["mode"] == "test"`, "")
	if err != nil {
		t.Fatal(err)
	}
	down := []ListMember{{ID: "1", Member: "codec", Effect: effectOutage}}
	for name, lost := range map[string]map[string]bool{"nothing removed": nil, "the other one removed": {"state": true}} {
		f := Fill{All: down, SystemLost: lost}
		if action, applies, err := j.DecideFill(f, nil); action != Hold || applies || err != nil {
			t.Errorf("%s: %v, applies %v, %v; want it to wait", name, action, applies, err)
		}
		if why := j.MissingFill(f); !strings.Contains(why, "mode") && lost != nil || why == "" {
			t.Errorf("%s: it waits for %q", name, why)
		}
	}
}

// A value there is counts, whatever is said to be removed of it.
func TestAValueThatIsThereIsNotRemoved(t *testing.T) {
	j, err := CompileStandard(leftSpec, `system["state"] == "bad"`, "")
	if err != nil {
		t.Fatal(err)
	}
	f := Fill{System: map[string]string{"state": "bad"}, SystemLost: map[string]bool{"state": true}}
	if action, needed, _, err := j.DecideLeft(f, nil); action != Fire || needed || err != nil {
		t.Errorf("%v, needed %v, %v; want it to fire", action, needed, err)
	}
}

// A calculated value is worked out on what is left when it can be.
func TestACalculatedValueIsWorkedOutOnWhatIsLeft(t *testing.T) {
	in := []TypedInput{{Alias: "a", Key: "a", ValueType: ValueNumber}, {Alias: "b", Key: "b", ValueType: ValueNumber}}
	members := []CalcMember{{ID: "1", Name: "one", Values: [][]any{nil, {4.0}}, Record: []any{nil, 4.0}}, {ID: "2", Name: "two", Values: [][]any{nil, {6.0}}, Record: []any{nil, 6.0}}}
	for _, c := range []struct {
		owner, expr string
		want        any // nil when it can't be
	}{
		{OwnerComponent, `max(a)`, nil},
		{OwnerComponent, `max(a) + max(b)`, nil},
		{OwnerComponent, `any(b, # > 3) || any(a, # > 3) ? 1.0 : 0.0`, 1.0},
		{OwnerComponent, `any(b, # > 9) || any(a, # > 3) ? 1.0 : 0.0`, nil},
		{OwnerComponent, `any(b, # > 9) ? max(a) : 2.0`, 2.0},
		{OwnerSystem, `max(b)`, 6.0},
		{OwnerSystem, `any(a, # > 3) ? len(members) + 0.0 : 0.0`, nil},
		{OwnerSystem, `len(members) + 0.0`, 2.0},
		{OwnerSystem, `count(members, .has.b) + 0.0`, 2.0},
		{OwnerSystem, `count(members, !.has.a) + 0.0`, 2.0},
		{OwnerSystem, `count(members, .has.a && .value.a > 1) + 0.0`, nil},
		{OwnerSystem, `count(members, .value.a < 1) + 0.0`, nil},
	} {
		p, err := CompileCalc(c.owner, in, CalcReduce{Expr: c.expr}, ValueNumber)
		if err != nil {
			t.Errorf("%s: %v", c.expr, err)
			continue
		}
		ms := members
		if c.owner == OwnerComponent {
			ms = members[:1]
		}
		out, known, err := p.ReduceLeft(make([]any, 2), ms, nil, []bool{true, false})
		if err != nil || known != (c.want != nil) || out != c.want {
			t.Errorf("%s: %v, known %v, %v; want %v", c.expr, out, known, err, c.want)
		}
	}
}

// The two ways a rule could treat a member of a list whose value was removed. Which
// one it is has not been settled (#4369), so this says what each comes to and not
// which is right. Until then such a rule waits.
func TestAListWithARemovedValueUnderEachReading(t *testing.T) {
	member := func(name string, values map[string]string) ListMember {
		return ListMember{ID: name, Member: name, Slot: "seat", Values: values, Lost: map[string]bool{"state": true, "temp": true}}
	}
	hot, ok := map[string]string{"temp": "40"}, map[string]string{"state": "ok"}
	for _, c := range []struct {
		fire             string
		members          []ListMember
		leftOut, unknown Action
	}{
		{`sum(slot.seat.members, #["temp"]) / len(slot.seat.members) > 30`, []ListMember{member("a", hot), member("b", hot), member("c", nil)}, Fire, Clear},
		{`count(slot.seat.members, #["state"] == "ok") < 2`, []ListMember{member("a", ok), member("b", nil)}, Fire, Clear},
		{`sum(members, #["temp"]) / len(members) > 30`, []ListMember{member("a", hot), member("b", hot), member("c", nil)}, Fire, Clear},
		{`count(members, #["state"] == "ok") < 2`, []ListMember{member("a", ok), member("b", nil)}, Fire, Clear},
	} {
		for loss, want := range map[listLoss]Action{listLeavesOut: c.leftOut, listUnknown: c.unknown} {
			j, err := CompileStandard(leftSpec, c.fire, "")
			if err != nil {
				t.Fatal(err)
			}
			j.onList = loss
			f := Fill{All: c.members, Slots: map[string]SlotState{"seat": {Name: "seat", Quorum: 2, Members: c.members}}}
			if action, applies, err := j.DecideFill(f, nil); action != want || !applies || err != nil {
				t.Errorf("%s under reading %d: %v, applies %v, %v; want %v", c.fire, loss, action, applies, err, want)
			}
		}
	}
}

// One test over a list that asks two things of a member. The member is down, and
// the other value it is asked for was removed.
func TestAListThatAlsoReadsAnAlarmUnderEachReading(t *testing.T) {
	down := []ListMember{{ID: "a", Member: "a", Slot: "seat", Effect: effectOutage, Lost: map[string]bool{"state": true}}}
	for _, loss := range []listLoss{listLeavesOut, listUnknown} {
		j, err := CompileStandard(leftSpec, `any(slot.seat.members, .alarm_effect == "outage" || #["state"] == "bad")`, "")
		if err != nil {
			t.Fatal(err)
		}
		j.onList = loss
		action, applies, err := j.DecideFill(Fill{Slots: map[string]SlotState{"seat": {Name: "seat", Members: down}}}, nil)
		if err != nil || !applies {
			t.Fatal(applies, err)
		}
		t.Logf("reading %d: %v", loss, action)
	}
}
