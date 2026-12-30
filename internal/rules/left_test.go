package rules

import (
	"fmt"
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
		f := Fill{Members: map[string]SlotMember{"seat": {Member: "codec", ExpectedInput: "hdmi", Values: map[string]string{"mode": "test"}, Lost: map[string]map[string]bool{"state": {"": true}}}},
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
		out, known, err := p.ReduceLeft(make([]any, 2), ms, nil, []bool{true, false}, nil)
		if err != nil || known != (c.want != nil) || out != c.want {
			t.Errorf("%s: %v, known %v, %v; want %v", c.expr, out, known, err, c.want)
		}
	}
}

// However a reduce gets to a member's record, a removed value read off it is unknown,
// never 0, and its members go on without the one that lost it. A rule that asks
// whether a member has the value keeps them all.
func TestARemovedValueIsUnknownHoweverTheMemberIsReached(t *testing.T) {
	in := []TypedInput{{Alias: "a", Key: "a", ValueType: ValueNumber}, {Alias: "b", Key: "b", ValueType: ValueNumber}}
	member := func(name string, a any) CalcMember {
		m := CalcMember{ID: name, Name: name, Values: [][]any{nil, {4.0}}, Record: []any{a, 4.0}, Lost: []bool{a == nil, false}}
		if a != nil {
			m.Values[0] = []any{a}
		}
		return m
	}
	none, some := []CalcMember{member("1", nil), member("2", nil)}, []CalcMember{member("1", 5.0), member("2", nil)}
	for _, reads := range []string{
		`members[0].value.a`, `members[-1].value.a`, `members[len(members) - 1].value.a`, `members?.[0]?.value?.a`, `members[0]["value"]["a"]`,
		`members[0:1][0].value.a`, `filter(members, .value.b > 1)[0].value.a`, `(true ? members[0] : members[1]).value.a`,
		`(true ? members : members)[0].value.a`, `(members[0] ?? members[1]).value.a`, `(members[0].value ?? members[1].value).a`,
		`[members[0]][0].value.a`, `[members[0].value][0].a`, `{"x": members[0].value}.x.a`, `(let m = members[0]; m.value).a`,
		`sum(members, .value.a)`, `sum(members, let m = #; m.value.a)`, `sum([members[0]], .value.a)`,
	} {
		for _, form := range []string{`%s < 1 ? 1.0 : 0.0`, `let v = %s; v < 1 ? 1.0 : 0.0`, `let ms = members; let picked = ms[0]; let v = picked.value; v.a < 1 || %s < 1 ? 1.0 : 0.0`} {
			source := fmt.Sprintf(form, reads)
			p, err := CompileCalc(OwnerSystem, in, CalcReduce{Expr: source}, ValueNumber)
			if err != nil {
				t.Errorf("%s: %v", source, err)
				continue
			}
			if out, known, err := p.ReduceLeft(make([]any, 2), none, nil, []bool{true, false}, nil); known || err != nil {
				t.Errorf("%s: %v, known %v, %v; want unknown", source, out, known, err)
			}
			if out, err := p.ReduceSystem(some); out != 0.0 || err != nil {
				t.Errorf("%s, with one member left: %v, %v; want 0", source, out, err)
			}
		}
	}
	for source, want := range map[string]float64{
		`let ms = members; count(ms, .has.a) < len(ms) ? 1.0 : 0.0`:             1,
		`let ms = members; count(ms, let h = .has; !h.a || .value.a < 1) + 0.0`: 1,
		`let m = members[-1]; m.value.b + 0.0`:                                  4,
		`let ms = members; count(ms, .value.b > 1) + 0.0`:                       2,
		`let ms = members; max(b) + (any(ms, let v = .value; v.b > 9) ? 1 : 0)`: 4,
	} {
		p, err := CompileCalc(OwnerSystem, in, CalcReduce{Expr: source}, ValueNumber)
		if err != nil {
			t.Errorf("%s: %v", source, err)
			continue
		}
		if out, err := p.ReduceSystem(some); out != want || err != nil {
			t.Errorf("%s: %v, %v; want %v", source, out, err, want)
		}
	}
}

// A rule that reads a list leaves out a member whose value was removed, and works
// from the rest. With none left the list is empty, as a list over a system where
// nothing reports the value always was.
func TestAListLeavesOutAMemberWhoseValueWasRemoved(t *testing.T) {
	has := func(name, key, value string) ListMember {
		return ListMember{ID: name, Member: name, Slot: "seat", Values: map[string]string{key: value}}
	}
	gone := func(name string) ListMember {
		return ListMember{ID: name, Member: name, Slot: "seat", Lost: map[string]bool{"state": true, "temp": true}}
	}
	ms := func(m ...ListMember) []ListMember { return m }
	const average = `sum(LIST, #["temp"]) / len(LIST) > 30`
	for _, c := range []struct {
		fire, clear string
		members     []ListMember
		want        Action
		needed      bool // it clears because the value was removed
	}{
		{average, "", ms(has("a", "temp", "40"), has("b", "temp", "30"), gone("c")), Fire, false}, // 23 if c counted as 0
		{average, "", ms(has("a", "temp", "20"), has("b", "temp", "30"), gone("c")), Clear, true},
		{average, average, ms(has("a", "temp", "20"), gone("c")), Hold, false},
		{`count(LIST, #["state"] == "ok") < 2`, "", ms(has("a", "state", "ok"), gone("b")), Fire, false},
		{`count(LIST, #["state"] == "ok") < 2`, "", ms(has("a", "state", "ok"), has("b", "state", "ok"), gone("c")), Clear, true},
		{`any(LIST, #["state"] == "bad")`, "", ms(has("a", "state", "bad"), gone("b")), Fire, false},
		{`any(LIST, #["state"] == "bad")`, "", ms(has("a", "state", "ok"), gone("b")), Clear, true},
		{`any(LIST, #["state"] != "ok")`, "", ms(has("a", "state", "ok"), gone("b")), Clear, true},
		{`all(LIST, #["state"] == "bad")`, "", ms(has("a", "state", "bad"), gone("b")), Fire, false},
		{`all(LIST, #["state"] == "bad")`, "", ms(has("a", "state", "ok"), gone("b")), Clear, true},
		// The clear works from the rest too.
		{`any(LIST, #["state"] == "bad")`, `all(LIST, #["state"] == "ok")`, ms(has("a", "state", "ok"), gone("b")), Clear, true},
		// None left.
		{average, "", ms(gone("a")), Clear, true},
		{`any(LIST, #["state"] == "bad")`, "", ms(gone("a")), Clear, true},
		{`count(LIST, #["state"] == "ok") < 2`, "", ms(gone("a")), Fire, false},
		{`all(LIST, #["state"] == "bad")`, "", ms(gone("a")), Fire, false},
	} {
		for _, list := range []string{"slot.seat.members", "members"} {
			in := func(s string) string { return strings.ReplaceAll(s, "LIST", list) }
			clear := in(c.clear)
			if c.clear == average {
				clear = in(`sum(LIST, #["temp"]) / len(LIST) < 10`)
			}
			j, err := CompileStandard(leftSpec, in(c.fire), clear)
			if err != nil {
				t.Fatal(err)
			}
			f := Fill{All: c.members, Slots: map[string]SlotState{"seat": {Name: "seat", Quorum: 2, Members: c.members}}}
			if action, needed, applies, err := j.DecideLeft(f, nil); action != c.want || needed != c.needed || !applies || err != nil {
				t.Errorf("%s, clear %q, %d members: %v, needed %v, applies %v, %v; want %v, needed %v", in(c.fire), clear, len(c.members), action, needed, applies, err, c.want, c.needed)
			}
		}
	}
}

// The system and a slot are read by name alone, so a read of a removed value off
// either is always seen for one: no other way to it can be saved.
func TestASystemAndASlotAreReadByNameAlone(t *testing.T) {
	for _, reads := range []string{
		`let s = system; s["state"]`, `(true ? system : system)["state"]`, `(system ?? system)["state"]`, `[system][0]["state"]`,
		`let s = slot; s.seat["state"]`, `let s = slot.seat; s["state"]`, `(true ? slot.seat : slot.seat)["state"]`, `[slot.seat][0]["state"]`,
	} {
		if _, err := CompileStandard(leftSpec, reads+` != "good" || system["state"] == "x" || slot.seat["state"] == "x"`, ""); err == nil {
			t.Errorf("%s compiles", reads)
		}
	}
}

// A rule that reads one place in a list can find nothing there once a member is left
// out. That part of it is unknown: the rule clears, unless another part fires, and
// never stays as it was for good.
func TestAPlaceNobodyIsLeftInIsUnknown(t *testing.T) {
	ok := ListMember{ID: "a", Member: "a", Values: map[string]string{"state": "ok"}}
	down := ListMember{ID: "a", Member: "a", Values: map[string]string{"state": "ok"}, Effect: effectOutage}
	gone := ListMember{ID: "g", Member: "g", Lost: map[string]bool{"state": true}}
	const outage = ` || any(members, .alarm_effect == "outage")`
	for _, c := range []struct {
		fire, clear string
		members     []ListMember
		want        Action
		fails       bool
	}{
		{`members[0]["state"] == "bad"`, "", []ListMember{gone}, Clear, false},
		{`members[1]["state"] == "bad"`, "", []ListMember{ok, gone}, Clear, false},
		{`members[1]["state"] != "bad"`, "", []ListMember{ok, gone}, Clear, false},
		{`members[1]["state"] == "bad"` + outage, "", []ListMember{down, gone}, Fire, false},
		{`members[1]["state"] == "bad"` + outage, "", []ListMember{ok, gone}, Clear, false},
		{`any(members, #["state"] == "bad")`, `members[1]["state"] == "ok"`, []ListMember{ok, gone}, Clear, false},
		// Nobody was left out, so the rule is at fault, as it always was.
		{`members[1]["state"] == "bad"`, "", []ListMember{ok}, Hold, true},
	} {
		j, err := CompileStandard(leftSpec, c.fire, c.clear)
		if err != nil {
			t.Fatal(err)
		}
		action, needed, _, err := j.DecideLeft(Fill{All: c.members}, nil)
		if action != c.want || (err != nil) != c.fails || needed != (c.want == Clear) {
			t.Errorf("%s, clear %q, %d members: %v, needed %v, %v; want %v", c.fire, c.clear, len(c.members), action, needed, err, c.want)
		}
	}
	in := []TypedInput{{Alias: "a", Key: "a", ValueType: ValueNumber}}
	has := CalcMember{ID: "1", Name: "1", Values: [][]any{{5.0}}, Record: []any{5.0}, Lost: []bool{false}}
	lost := CalcMember{ID: "2", Name: "2", Values: [][]any{nil}, Record: []any{nil}, Lost: []bool{true}}
	none := CalcMember{ID: "2", Name: "2", Values: [][]any{nil}, Record: []any{nil}, Lost: []bool{false}}
	for _, c := range []struct {
		expr    string
		members []CalcMember
		want    any // nil when it can't be worked out
		fails   bool
	}{
		{`members[1].value.a`, []CalcMember{has, lost}, nil, false},
		{`members[0].value.a`, []CalcMember{has, lost}, 5.0, false},
		{`sum(members, .value.a) / (len(members) - 1)`, []CalcMember{has, lost}, nil, false},
		{`any(members, .value.a > 1) || members[1].value.a > 1 ? 1.0 : 0.0`, []CalcMember{has, lost}, 1.0, false},
		{`members[2].value.a`, []CalcMember{has, none}, nil, true},
	} {
		p, err := CompileCalc(OwnerSystem, in, CalcReduce{Expr: c.expr}, ValueNumber)
		if err != nil {
			t.Fatal(err)
		}
		out, known, err := p.ReduceLeft(make([]any, 1), c.members, nil, []bool{false}, nil)
		if out != c.want || known != (c.want != nil) || (err != nil) != c.fails {
			t.Errorf("%s: %v, known %v, %v; want %v", c.expr, out, known, err, c.want)
		}
	}
}

// A part of a rule that fails to run is settled by a removed value only when that is why
// it fails. A member that had a value and has none now, for no reason of a link's, keeps
// the rule waiting, whatever another one lost. One that never had it is no reason.
func TestARemovedValueSettlesNoOtherMissingOne(t *testing.T) {
	member := func(id string, values map[string]string, lost map[string]bool) ListMember {
		return ListMember{ID: id, Member: id, Slot: "seat", Values: values, Lost: lost}
	}
	a, quiet := member("a", map[string]string{"state": "ok"}, nil), member("b", nil, nil)
	gone := member("c", nil, map[string]bool{"state": true})
	for _, c := range []struct {
		name, fire string
		fails      bool // without the quiet one's value it can't run
	}{
		{"index", `members[1]["state"] == "bad"`, true},
		{"index behind a removed value", `system["state"] == "bad" || members[1]["state"] == "bad"`, true},
		{"let", `let v = members[1]["state"]; v == "bad"`, true},
		{"filter", `filter(members, #["state"] == "bad")[0].name == "b"`, true},
		{"unslotted", `unslotted[1]["state"] == "bad"`, true},
		{"slots", `slots[0].members[1]["state"] == "bad"`, true},
		{"count", `count(members, #["state"] == "bad") > 0`, false},
		{"any", `any(slots, any(.members, #["state"] == "bad"))`, false},
	} {
		j, err := CompileStandard(leftSpec, c.fire, "")
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		for _, had := range []bool{true, false} {
			ms := []ListMember{a, quiet, gone}
			f := Fill{All: ms, Unslotted: ms, InUse: []SlotState{{Name: "seat", Members: ms}}, SystemLost: map[string]bool{"state": true},
				Missing: func() bool { return had }}
			if q := j.QuietInLists(f); len(q) != 1 || q[0] != (MemberKey{"b", "state"}) {
				t.Errorf("%s: %v is quiet, want b's state", c.name, q)
			}
			action, _, _, err := j.DecideLeft(f, nil)
			if want := had && c.fails; (action == Hold) != want || (err != nil) != want {
				t.Errorf("%s, the quiet one had a value %v: %v, %v; want it to wait %v", c.name, had, action, err, want)
			}
		}
	}
	// A slot's members wait for any that is quiet, whatever it had.
	j, err := CompileStandard(leftSpec, `slot.seat.members[1]["state"] == "bad"`, "")
	if err != nil {
		t.Fatal(err)
	}
	if action, applies, err := j.DecideFill(Fill{Slots: map[string]SlotState{"seat": {Name: "seat", Members: []ListMember{a, quiet, gone}}}}, nil); action != Hold || applies || err != nil {
		t.Errorf("slot members: %v, applies %v, %v; want it to wait", action, applies, err)
	}

	in := []TypedInput{{Alias: "a", Key: "a", ValueType: ValueNumber}}
	calc := func(id string, lost bool, v ...any) CalcMember {
		m := CalcMember{ID: id, Name: id, Values: [][]any{v}, Record: []any{nil}, Lost: []bool{lost}}
		if len(v) > 0 {
			m.Record[0] = v[0]
		}
		return m
	}
	for _, expr := range []string{`a[1] + 0.0`, `filter(members, .value.a > 5)[0].value.a`, `let v = filter(members, .has.a)[1]; v.value.a`} {
		p, err := CompileCalc(OwnerSystem, in, CalcReduce{Expr: expr}, ValueNumber)
		if err != nil {
			t.Fatal(err)
		}
		for _, had := range []bool{true, false} {
			out, known, err := p.ReduceLeft(make([]any, 1), []CalcMember{calc("a", false, 5.0), calc("b", false), calc("c", true)}, nil, []bool{false}, func() bool { return had })
			if out != nil || known || (err != nil) != had {
				t.Errorf("%s, the quiet one had a value %v: %v, known %v, %v", expr, had, out, known, err)
			}
		}
	}
}

// A member of a slot that has no value for any other reason holds the rule, though
// another one's was removed.
func TestAListWaitsForAValueNothingRemoved(t *testing.T) {
	j, err := CompileStandard(leftSpec, `any(slot.seat.members, #["state"] == "bad")`, "")
	if err != nil {
		t.Fatal(err)
	}
	f := Fill{Slots: map[string]SlotState{"seat": {Name: "seat", Members: []ListMember{
		{ID: "a", Member: "a", Lost: map[string]bool{"state": true}}, {ID: "b", Member: "late"}}}}}
	if action, applies, err := j.DecideFill(f, nil); action != Hold || applies || err != nil || !strings.Contains(j.MissingFill(f), "late") {
		t.Errorf("%v, applies %v, %v, %q; want it to wait for late", action, applies, err, j.MissingFill(f))
	}
}

// How many work counts every member, with a value or not.
func TestASlotsCountsKeepAMemberWhoseValueWasRemoved(t *testing.T) {
	j, err := CompileStandard(leftSpec, `slot.seat.satisfying < slot.seat.quorum || any(slot.seat.members, #["state"] == "bad")`, "")
	if err != nil {
		t.Fatal(err)
	}
	f := Fill{Slots: map[string]SlotState{"seat": {Name: "seat", Quorum: 1, Members: []ListMember{
		{ID: "a", Member: "a", Effect: effectOutage, Lost: map[string]bool{"state": true}}}}}}
	if action, applies, err := j.DecideFill(f, nil); action != Fire || !applies || err != nil {
		t.Errorf("%v, applies %v, %v; want it to fire on the member that is down", action, applies, err)
	}
}

// One instance of a key is removed and another is not: only what reads the one is
// unknown, and one that is missing for another reason still holds the rule.
func TestAnInstanceIsRemovedOnItsOwn(t *testing.T) {
	const one, two, route = `slot.seat["state"]["1"] == "bad"`, `slot.seat["state"]["2"] == "bad"`, `slot.seat["state"][slot.seat.route_instance] == "bad"`
	for _, c := range []struct {
		fire, left string
		want       Action
		needed     bool
		applies    bool
	}{
		{one, "bad", Fire, false, true},
		{two, "bad", Clear, true, true},
		{route, "bad", Clear, true, true},
		{one + " || " + two, "bad", Fire, false, true},
		{one + " || " + two, "ok", Clear, true, true},
		{one + " && " + two, "ok", Clear, false, true},
		{one + " || " + `slot.seat["state"]["3"] == "bad"`, "bad", Hold, false, false},
	} {
		j, err := CompileStandard(leftSpec, c.fire, "")
		if err != nil {
			t.Fatal(err)
		}
		f := Fill{Members: map[string]SlotMember{"seat": {Member: "pdu", RouteInstance: "2",
			Instances: map[string]map[string]string{"state": {"1": c.left}}, Lost: map[string]map[string]bool{"state": {"2": true}}}}}
		if action, needed, applies, err := j.DecideLeft(f, nil); action != c.want || needed != c.needed || applies != c.applies || err != nil {
			t.Errorf("%s with 1 %s: %v, needed %v, applies %v, %v; want %v, %v, %v", c.fire, c.left, action, needed, applies, err, c.want, c.needed, c.applies)
		}
	}
}

// A system's calc rule leaves a member out of its members, as any list does, when the
// rule reads a value the member lost. A rule that asks .has says itself what to do.
func TestACalcLeavesAMemberOutOfItsMembers(t *testing.T) {
	for expr, want := range map[string]float64{
		`sum(members, .value.temp) / len(members)`:                   35,
		`count(members, .value.temp < 10) + 0.0`:                     0,
		`avg(temp)`:                                                  35,
		`len(members) + 0.0`:                                         3,
		`count(members, !.has.temp) + 0.0`:                           1,
		`sum(members, .has.temp ? .value.temp : 1.0) + len(members)`: 74,
		`sum(members, .value.volts) + 0.0`:                           6,
	} {
		c, err := CompileCalc(OwnerSystem, []TypedInput{{Alias: "temp", Key: "t", ValueType: ValueNumber}, {Alias: "volts", Key: "v", ValueType: ValueNumber}}, CalcReduce{Expr: expr}, ValueNumber)
		if err != nil {
			t.Fatalf("%s: %v", expr, err)
		}
		ms := []CalcMember{
			{ID: "a", Name: "a", Values: [][]any{{40.0}, {1.0}}, Record: []any{40.0, 1.0}},
			{ID: "b", Name: "b", Values: [][]any{{30.0}, {2.0}}, Record: []any{30.0, 2.0}},
			{ID: "c", Name: "c", Values: [][]any{nil, {3.0}}, Record: []any{nil, 3.0}, Lost: []bool{true, false}},
		}
		if got, err := c.ReduceSystem(ms); err != nil || got != want {
			t.Errorf("%s is %v (%v), want %v", expr, got, err, want)
		}
		ms[2].Lost = nil
		if _, err := c.ReduceSystem(ms); err != nil {
			t.Errorf("%s with c missing for another reason: %v", expr, err)
		}
	}
}
