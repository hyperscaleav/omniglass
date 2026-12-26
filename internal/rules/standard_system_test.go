package rules_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/rules"
)

// The shipped rules' criteria, as the seed writes them.
const (
	fireOutage     = `any(slots, .satisfying < .quorum && any(.members, .product_kind != "service" && .alarm_effect == "outage")) || any(unslotted, .product_kind != "service" && .alarm_effect == "outage")`
	fireDegraded   = `any(slots, .healthy < .quorum && any(.members, .product_kind != "service" && .alarm_effect == "degraded")) || any(unslotted, .product_kind != "service" && .alarm_effect == "degraded")`
	fireService    = `any(slots, .satisfying < .quorum && any(.members, .product_kind == "service" && .alarm_effect == "outage")) || any(unslotted, .product_kind == "service" && .alarm_effect == "outage")`
	fireNotListed  = `any(slots, .satisfying < .quorum && any(.members, .presence == "missing"))`
	fireIncomplete = `any(slots, len(.members) < .quorum)`
)

// slotOf is a slot in use whose members have the alarm effects given, named
// <slot>-1 on.
func slotOf(name string, quorum int, effects ...string) rules.SlotState {
	s := rules.SlotState{Name: name, Quorum: quorum}
	for i, e := range effects {
		n := fmt.Sprintf("%s-%d", name, i+1)
		s.Members = append(s.Members, rules.ListMember{ID: "id-" + n, Member: n, Slot: name, Effect: e})
	}
	return s
}

// system is a fill over the slots in use and the members in no slot.
func system(unslotted []rules.ListMember, slots ...rules.SlotState) rules.Fill {
	f := rules.Fill{InUse: slots, Unslotted: unslotted, Slots: map[string]rules.SlotState{}}
	for _, s := range slots {
		f.All = append(f.All, s.Members...)
		if len(s.Members) > 0 {
			f.Slots[s.Name] = s
		}
	}
	f.All = append(f.All, unslotted...)
	return f
}

func mustCompile(t *testing.T, fire string) *rules.StandardEvaluator {
	t.Helper()
	j, err := rules.CompileStandard(lecture, fire, "")
	if err != nil {
		t.Fatalf("%s: %v", fire, err)
	}
	return j
}

func decide(t *testing.T, j *rules.StandardEvaluator, f rules.Fill) rules.Action {
	t.Helper()
	got, applies, err := j.DecideFill(f, nil)
	if err != nil || !applies {
		t.Fatalf("applies %v (%v), want a decision", applies, err)
	}
	return got
}

func behind(j *rules.StandardEvaluator, f rules.Fill) string {
	var out []string
	for _, b := range j.Behind(f, nil) {
		out = append(out, b.Slot+"/"+b.Member)
	}
	return strings.Join(out, " ")
}

// The two-microphone table (#3645): which of the shipped rules fire as the
// quorum changes, and a spare covers a fault.
func TestAQuorumDecidesWhenAFaultMatters(t *testing.T) {
	t.Parallel()
	out, deg := mustCompile(t, fireOutage), mustCompile(t, fireDegraded)
	for _, c := range []struct {
		name    string
		effects []string
		want    [3]string // at quorum 0, 1, 2
	}{
		{"one high", []string{"outage", "none"}, [3]string{"", "", "outage"}},
		{"one average", []string{"degraded", "none"}, [3]string{"", "", "degraded"}},
		{"one high one average", []string{"outage", "degraded"}, [3]string{"", "degraded", "outage"}},
		{"both high", []string{"outage", "outage"}, [3]string{"", "outage", "outage"}},
		{"both average", []string{"degraded", "degraded"}, [3]string{"", "degraded", "degraded"}},
		{"both well", []string{"none", "none"}, [3]string{"", "", ""}},
	} {
		for q, want := range c.want {
			f := system(nil, slotOf("microphone", q, c.effects...))
			got := ""
			if decide(t, deg, f) == rules.Fire {
				got = "degraded"
			}
			if decide(t, out, f) == rules.Fire {
				got = "outage"
			}
			if got != want {
				t.Errorf("%s at quorum %d = %q, want %q", c.name, q, got, want)
			}
		}
	}
}

// A component in no slot always counts, and a slot short of components fires
// the incomplete rule alone, an optional one (quorum 0) never.
func TestTheShippedRulesOverAWholeSystem(t *testing.T) {
	t.Parallel()
	out, deg, inc := mustCompile(t, fireOutage), mustCompile(t, fireDegraded), mustCompile(t, fireIncomplete)
	loose := func(effect string) []rules.ListMember {
		return []rules.ListMember{{ID: "id-pdu", Member: "pdu", Effect: effect}}
	}
	for _, c := range []struct {
		name string
		f    rules.Fill
		want string
	}{
		{"a dead component in no slot", system(loose("outage")), "outage"},
		{"a degraded one in no slot", system(loose("degraded")), "degraded"},
		{"a slot nobody filled", system(nil, slotOf("display", 1)), "incomplete"},
		{"an optional slot nobody filled", system(nil, slotOf("display", 0)), ""},
		{"a slot half filled, its member well", system(nil, slotOf("display", 2, "none")), "incomplete"},
		{"a slot half filled, its member dead", system(nil, slotOf("display", 2, "outage")), "outage incomplete"},
		{"a dead component still fills its slot", system(nil, slotOf("display", 1, "outage")), "outage"},
		{"a system with no slot and no component", system(nil), ""},
	} {
		var got []string
		for _, r := range []struct {
			name string
			j    *rules.StandardEvaluator
		}{{"outage", out}, {"degraded", deg}, {"incomplete", inc}} {
			if decide(t, r.j, c.f) == rules.Fire {
				got = append(got, r.name)
			}
		}
		if strings.Join(got, " ") != c.want {
			t.Errorf("%s fires %q, want %q", c.name, strings.Join(got, " "), c.want)
		}
	}
	for _, j := range []*rules.StandardEvaluator{out, deg, inc} {
		if !j.ReadsLists() || !j.ReadsSlots() || len(j.SlotsRead()) != 0 || len(j.MemberReads()) != 0 {
			t.Errorf("reads lists %v, slots %v %v, keys %v", j.ReadsLists(), j.ReadsSlots(), j.SlotsRead(), j.MemberReads())
		}
	}
	if !out.ReadsAlarms() || !deg.ReadsAlarms() || inc.ReadsAlarms() {
		t.Error("the two fault rules read alarms, the incomplete rule does not")
	}
}

// An alarm names only the faults that raise it: never a dead spare another
// slot covers, and a short slot alone when no member is at fault.
func TestAnAlarmNamesOnlyTheFaultsThatRaiseIt(t *testing.T) {
	t.Parallel()
	pdu := []rules.ListMember{{ID: "id-pdu", Member: "pdu", Effect: "outage"}}
	for _, c := range []struct {
		name, fire string
		f          rules.Fill
		want       string
	}{
		{"a dead spare beside a dead display", fireOutage,
			system(nil, slotOf("mic", 1, "outage", "none"), slotOf("display", 1, "outage")), "display/display-1"},
		{"two displays of two", fireOutage, system(nil, slotOf("display", 1, "outage", "outage")), "display/display-1 display/display-2"},
		{"the degraded one is not behind an outage", fireOutage, system(nil, slotOf("mic", 2, "outage", "degraded")), "mic/mic-1"},
		{"a dead one and a degraded one, together", fireDegraded, system(nil, slotOf("mic", 1, "outage", "degraded")), "mic/mic-1 mic/mic-2"},
		{"more faults than it takes", fireOutage, system(nil, slotOf("mic", 2, "outage", "outage", "outage", "none")), "mic/mic-1 mic/mic-2 mic/mic-3"},
		{"a component in no slot", fireOutage, system(pdu, slotOf("display", 1, "none")), "/pdu"},
		{"one in no slot and one in a slot", fireOutage, system(pdu, slotOf("display", 1, "outage")), "display/display-1 /pdu"},
		{"each short slot alone", fireIncomplete, system(nil, slotOf("display", 1), slotOf("mic", 2, "outage"), slotOf("amp", 1, "none")), "display/ mic/"},
		{"a count across slots", `count(members, .alarm_effect == "outage") >= 2`,
			system(nil, slotOf("mic", 1, "outage", "none"), slotOf("display", 1, "outage"), slotOf("amp", 1, "degraded")),
			"mic/mic-1 display/display-1 amp/amp-1"},
		{"a standard that excuses one slot", `any(members, .slot != "mic" && .alarm_effect == "outage")`,
			system(nil, slotOf("mic", 1, "outage"), slotOf("display", 1, "outage")), "display/display-1"},
	} {
		j := mustCompile(t, c.fire)
		if decide(t, j, c.f) != rules.Fire {
			t.Errorf("%s: does not fire", c.name)
			continue
		}
		if got := behind(j, c.f); got != c.want {
			t.Errorf("%s names %q, want %q", c.name, got, c.want)
		}
	}
}

// A rule reads a key on the members of a list over the whole system: a
// component that does not report it is left out of that list, and the slot
// that fired is named alone, whatever alarms its members have open.
func TestAListOverTheSystemReadsAKey(t *testing.T) {
	t.Parallel()
	s := slotOf("sensors", 1, "outage", "none")
	s.Members[0].Values = map[string]string{"temperature": "41"}
	s.Members[1].Values = map[string]string{"temperature": "20"}
	f := system([]rules.ListMember{{Member: "pdu"}}, s, slotOf("display", 1, "none"))
	for _, c := range []struct {
		fire string
		want rules.Action
	}{
		{`any(members, #["temperature"] > 40)`, rules.Fire},
		{`any(members, #["temperature"] > 50)`, rules.Clear},
		{`count(members, #["temperature"] > 0) == 2`, rules.Fire},
		{`any(slots, any(.members, #["temperature"] > 40) && .satisfying == 1)`, rules.Fire},
		{`any(unslotted, #["temperature"] > 0)`, rules.Clear},
	} {
		j := mustCompile(t, c.fire)
		if got := decide(t, j, f); got != c.want {
			t.Errorf("%s = %v, want %v", c.fire, got, c.want)
		}
		if r := j.MemberReads(); len(r) != 1 || r[0].Key != "temperature" || !r[0].Metric || r[0].Slot != "" {
			t.Errorf("%s reads %+v, want temperature on any member", c.fire, r)
		}
	}
	if got := behind(mustCompile(t, `any(members, #["temperature"] > 40)`), f); got != "sensors/" {
		t.Errorf("a hot slot names %q, want the slot alone", got)
	}
}

// A list over the system refuses what it does not hold, at its column.
func TestAListOverTheSystemRefusesWhatItDoesNotHold(t *testing.T) {
	t.Parallel()
	for expr, want := range map[string]string{
		`any(slots, .impact == "outage")`:    "quorum",
		`any(members, .temprature > 1)`:      "not a property or a metric",
		`any(slots, any(.members, .nope))`:   "not a property or a metric",
		`any(unslotted, .satisfying)`:        "not a property or a metric",
		`any(slots, .members[0].quorum > 1)`: "not a property or a metric",
	} {
		if e := refusal(t, expr); !strings.Contains(e.Message, want) || e.Column < 5 {
			t.Errorf("%s refused as %+v, want %q", expr, e, want)
		}
	}
}

// The shipped rules evaluate a system of thousands of components, none of
// them in a slot (an install's own outposts are such a system's).
func TestTheShippedRulesReachALargeSystem(t *testing.T) {
	t.Parallel()
	var loose []rules.ListMember
	for i := range 5000 {
		loose = append(loose, rules.ListMember{ID: fmt.Sprint(i), Member: fmt.Sprintf("outpost-%d", i), Effect: "none"})
	}
	j := mustCompile(t, fireOutage)
	if got := decide(t, j, system(loose)); got != rules.Clear {
		t.Fatalf("five thousand well components = %v, want Clear", got)
	}
	loose[4999].Effect = "outage"
	if got := decide(t, j, system(loose)); got != rules.Fire {
		t.Fatalf("one dead of five thousand = %v, want Fire", got)
	}
	if got := behind(j, system(loose)); got != "/outpost-4999" {
		t.Fatalf("names %q, want the dead one", got)
	}
}

// serving is a slot in use with one service in it, that has the alarm effect
// and says the presence given.
func serving(slot string, quorum int, effect, presence string) rules.SlotState {
	n := slot + "-platform"
	return rules.SlotState{Name: slot, Quorum: quorum, Members: []rules.ListMember{
		{ID: "id-" + n, Member: n, Slot: slot, Effect: effect, Kind: rules.KindService, Presence: presence}}}
}

// fired is which of the shipped rules fire on a system, by the words a test
// says them in.
func fired(t *testing.T, f rules.Fill) string {
	t.Helper()
	var out []string
	for _, r := range []struct{ name, fire string }{{"outage", fireOutage}, {"degraded", fireDegraded}, {"service", fireService},
		{"not listed", fireNotListed}, {"incomplete", fireIncomplete}} {
		if j := mustCompile(t, r.fire); decide(t, j, f) == rules.Fire {
			out = append(out, r.name+" "+behind(j, f))
		}
	}
	return strings.Join(out, ", ")
}

// A service has rules of its own (#3756): one that is down, and one that
// dropped the system. An outage never opens the second, and neither moves what a
// display's fault raises.
func TestAServiceHasRulesOfItsOwn(t *testing.T) {
	t.Parallel()
	display := func(effect string) rules.SlotState { return slotOf("display", 1, effect) }
	two := serving("meetings", 1, "outage", "live")
	two.Members = append(two.Members, rules.ListMember{ID: "id-b", Member: "b", Slot: "meetings", Kind: rules.KindService, Presence: "live"})
	loose := []rules.ListMember{{ID: "id-old", Member: "old", Effect: "outage", Kind: rules.KindService}}
	for _, c := range []struct {
		name string
		f    rules.Fill
		want string
	}{
		{"it works", system(nil, display("none"), serving("meetings", 1, "none", "live")), ""},
		{"it is down", system(nil, display("none"), serving("meetings", 1, "outage", "live")), "service meetings/meetings-platform"},
		{"it dropped the system", system(nil, display("none"), serving("meetings", 1, "none", "missing")), "not listed meetings/meetings-platform"},
		{"it dropped the system, then went down", system(nil, serving("meetings", 1, "outage", "missing")), "service meetings/meetings-platform"},
		{"it is only degraded", system(nil, serving("meetings", 1, "degraded", "live")), ""},
		{"the slot is optional", system(nil, serving("meetings", 0, "outage", "missing")), ""},
		{"another covers for it", system(nil, two), ""},
		{"a display is down beside it", system(nil, display("outage"), serving("meetings", 1, "none", "live")), "outage display/display-1"},
		{"both are down", system(nil, display("outage"), serving("meetings", 1, "outage", "live")), "outage display/display-1, service meetings/meetings-platform"},
		{"a member in no slot, from before a service filled through its link", system(loose, display("none")), "service /old"},
	} {
		if got := fired(t, c.f); got != c.want {
			t.Errorf("%s fires %q, want %q", c.name, got, c.want)
		}
	}
}

// What the setup not in use holds changes nothing of what a service's outage
// raises: a dead video bar there is no fault of the system.
func TestTheSetupNotInUseDoesNotMoveAServicesOutage(t *testing.T) {
	t.Parallel()
	f := system(nil, slotOf("codec", 1, "none"), serving("meetings", 1, "outage", "live"))
	want := fired(t, f)
	idle := slotOf("video-bar", 1, "outage")
	f.All = append(f.All, idle.Members...)
	if got := fired(t, f); got != want || want != "service meetings/meetings-platform" {
		t.Errorf("with a dead video bar in the setup not in use it fires %q, and %q without", got, want)
	}
}

// A slot's counts leave out a service that dropped the system, and what a rule
// reads of one that is down is that nothing is known.
func TestASlotCountsAServiceThatDroppedTheSystemAsNotWorking(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		effect, presence string
		satisfying       int
		reads            string
	}{{"none", "live", 1, "live"}, {"none", "missing", 0, "missing"}, {"outage", "missing", 0, "unknown"}, {"outage", "live", 0, "unknown"}, {"degraded", "missing", 0, "missing"}, {"none", "", 1, ""}} {
		s := serving("meetings", 1, c.effect, c.presence)
		if s.Satisfying() != c.satisfying {
			t.Errorf("%s and %q: %d work, want %d", c.effect, c.presence, s.Satisfying(), c.satisfying)
		}
		if j := mustCompile(t, fmt.Sprintf(`any(members, .presence == %q)`, c.reads)); decide(t, j, system(nil, s)) != rules.Fire {
			t.Errorf("%s and %q does not read %q", c.effect, c.presence, c.reads)
		}
	}
}
