package capacity

import "testing"

func wantNear(t *testing.T, what string, got, want float64) {
	t.Helper()
	if !near(got, want) {
		t.Errorf("%s: %v, want %v", what, got, want)
	}
}

// opts with no engine detail the test is not about: a one second pass, no
// recheck, no alarm marks.
var plain = CatalogOptions{EventPassEveryS: 1, SystemPassEveryS: 1, CalcPassEveryS: 1, SweepEveryS: 5, CalcRecheckS: -1}

// oneKey is a standard of one member with one series and one rule on it.
func oneKey(lane string, s CatalogSeries, r CatalogComponentRule) CatalogStandard {
	s.Key, s.Lane = "k", lane
	r.Key = "k"
	return CatalogStandard{
		Slots:   []CatalogSlot{{Name: "a", Quorum: 1}},
		Members: []CatalogMember{{Slot: "a", Series: []CatalogSeries{s}, Rules: []CatalogComponentRule{r}}},
	}
}

// A series that changes is read once for each change: one visit a change,
// whatever its lane, and a sample that carries no new value costs none.
func TestAChangeIsOneVisitAndASteadySampleNone(t *testing.T) {
	t.Parallel()
	for _, lane := range []string{LaneMetric, LaneProperty} {
		w := EstimateCatalogWork(oneKey(lane, CatalogSeries{SamplesPerS: 1.0 / 30, ChangesPerS: 1.0 / 100}, CatalogComponentRule{}), plain)
		wantNear(t, lane+" visits", w.ComponentEvent.Visits, 1.0/100)
		wantNear(t, lane+" transitions", w.ComponentEvent.Transitions, 0)
	}
}

// A rule that reads time (a window, an age, a variable) cannot skip a metric
// sample that did not change, so each metric sample is a visit. A property
// sample that did not change is never landed, so the rule changes nothing.
func TestARuleThatReadsTimeVisitsEveryMetricSample(t *testing.T) {
	t.Parallel()
	w := EstimateCatalogWork(oneKey(LaneMetric, CatalogSeries{SamplesPerS: 1.0 / 30, ChangesPerS: 1.0 / 100}, CatalogComponentRule{ReadsTime: true}), plain)
	wantNear(t, "metric", w.ComponentEvent.Visits, 1.0/30)
	w = EstimateCatalogWork(oneKey(LaneProperty, CatalogSeries{SamplesPerS: 1.0 / 30, ChangesPerS: 1.0 / 100}, CatalogComponentRule{ReadsTime: true}), plain)
	wantNear(t, "property", w.ComponentEvent.Visits, 1.0/100)
}

// A fault is two changes (down and back) and, for a rule it fires, two alarm
// changes. While a series is down or held quiet it makes no healthy change,
// so the healthy changes are paid only for the share of time it is up.
func TestAFaultIsTwoChangesAndTwoAlarmChanges(t *testing.T) {
	t.Parallel()
	s := CatalogSeries{SamplesPerS: 1.0 / 30, ChangesPerS: 0.01, Fault: CatalogFault{PerS: 1.0 / 1000, DurationS: 300, QuietS: 200}}
	w := EstimateCatalogWork(oneKey(LaneProperty, s, CatalogComponentRule{Fires: true}), plain)
	up := 1 - 0.001*500
	wantNear(t, "visits", w.ComponentEvent.Visits, 0.01*up+2.0/1000)
	wantNear(t, "transitions", w.ComponentEvent.Transitions, 2.0/1000)
	// A rule the fault does not fire still reads the changes.
	w = EstimateCatalogWork(oneKey(LaneProperty, s, CatalogComponentRule{}), plain)
	wantNear(t, "visits, not fired", w.ComponentEvent.Visits, 0.01*up+2.0/1000)
	wantNear(t, "transitions, not fired", w.ComponentEvent.Transitions, 0)
}

// A fault shorter than the rule's sustain never opens an alarm.
func TestAFaultShorterThanTheSustainOpensNoAlarm(t *testing.T) {
	t.Parallel()
	s := CatalogSeries{SamplesPerS: 1.0 / 30, Fault: CatalogFault{PerS: 1.0 / 1000, DurationS: 10}}
	w := EstimateCatalogWork(oneKey(LaneProperty, s, CatalogComponentRule{Fires: true, FireSustainS: 15}), plain)
	wantNear(t, "transitions", w.ComponentEvent.Transitions, 0)
	s.Fault.DurationS = 20
	w = EstimateCatalogWork(oneKey(LaneProperty, s, CatalogComponentRule{Fires: true, FireSustainS: 15}), plain)
	wantNear(t, "transitions", w.ComponentEvent.Transitions, 2.0/1000)
	// The sweep acts on the streak once a fault, when it fires.
	wantNear(t, "sweep visits", w.SweepVisits, 1.0/1000)
}

// A metric series that is waiting out a sustain is read on each sample until
// the streak acts: the sustain and half a sweep, over the poll. A property
// series is not landed again, so it costs nothing more.
func TestAMetricWaitingOutASustainIsReadOnEachSample(t *testing.T) {
	t.Parallel()
	s := CatalogSeries{SamplesPerS: 1.0 / 10, Fault: CatalogFault{PerS: 1.0 / 1000, DurationS: 100}}
	r := CatalogComponentRule{Fires: true, FireSustainS: 30}
	w := EstimateCatalogWork(oneKey(LaneMetric, s, r), plain)
	extra := (30 + 2.5) / 10.0
	wantNear(t, "metric", w.ComponentEvent.Visits, (2+extra)/1000)
	w = EstimateCatalogWork(oneKey(LaneProperty, s, r), plain)
	wantNear(t, "property", w.ComponentEvent.Visits, 2.0/1000)
}

// Two rules on one series read it once; each moves its own alarms.
func TestTwoRulesOnASeriesReadItOnce(t *testing.T) {
	t.Parallel()
	st := oneKey(LaneProperty, CatalogSeries{SamplesPerS: 1.0 / 30, Fault: CatalogFault{PerS: 1.0 / 1000, DurationS: 100}}, CatalogComponentRule{Fires: true})
	st.Members[0].Rules = append(st.Members[0].Rules, CatalogComponentRule{Key: "k", Fires: true})
	w := EstimateCatalogWork(st, plain)
	wantNear(t, "visits", w.ComponentEvent.Visits, 2.0/1000)
	wantNear(t, "transitions", w.ComponentEvent.Transitions, 4.0/1000)
}

// A rule on a key its member's product does not report has nothing to read.
func TestARuleOnAKeyTheMemberDoesNotReportReadsNothing(t *testing.T) {
	t.Parallel()
	st := oneKey(LaneProperty, CatalogSeries{SamplesPerS: 1.0 / 30, ChangesPerS: 0.1}, CatalogComponentRule{})
	st.Members[0].Rules[0].Key = "other"
	if w := EstimateCatalogWork(st, plain); w.ComponentEvent != (CatalogKindWork{}) {
		t.Errorf("work %+v, want none", w.ComponentEvent)
	}
}

// A series cannot be read more often than the pass runs.
func TestAPassReadsASeriesAtMostOnce(t *testing.T) {
	t.Parallel()
	o := plain
	o.EventPassEveryS = 2
	w := EstimateCatalogWork(oneKey(LaneMetric, CatalogSeries{SamplesPerS: 5, ChangesPerS: 5}, CatalogComponentRule{}), o)
	wantNear(t, "visits", w.ComponentEvent.Visits, 0.5)
}

// twoDisplays is a system of a control member and a slot of two displays,
// with one rule on the display's power and the control's source.
func twoDisplays(power, source CatalogSeries) CatalogStandard {
	power.Key, power.Lane = "power", LaneProperty
	source.Key, source.Lane = "source", LaneProperty
	return CatalogStandard{
		Slots: []CatalogSlot{{Name: "display", Quorum: 1}, {Name: "ctl", Quorum: 1}},
		Members: []CatalogMember{
			{Slot: "display", Series: []CatalogSeries{power}},
			{Slot: "display", Series: []CatalogSeries{power}},
			{Slot: "ctl", Series: []CatalogSeries{source}},
		},
		SystemRules: []CatalogSystemRule{{Reads: []CatalogRead{{"display", "power"}}}},
	}
}

// A system is marked once for a change of a key its rules read, on any
// member of the slot: each member is its own source, and sources that land in
// the same pass are one visit.
func TestASystemIsMarkedByEachMembersChangesAndOncePerPass(t *testing.T) {
	t.Parallel()
	st := twoDisplays(CatalogSeries{SamplesPerS: 1.0 / 30, ChangesPerS: 0.01}, CatalogSeries{})
	w := EstimateCatalogWork(st, plain)
	wantNear(t, "visits", w.SystemEvent.Visits, 1-(1-0.01)*(1-0.01))
	// A key the rules do not read marks nothing: the control's source.
	st = twoDisplays(CatalogSeries{}, CatalogSeries{SamplesPerS: 1, ChangesPerS: 1})
	wantNear(t, "unread key", EstimateCatalogWork(st, plain).SystemEvent.Visits, 0)
}

// A pass longer than a second merges more: the share of passes marked is the
// rate over the pass rate.
func TestALongerPassMergesMoreMarks(t *testing.T) {
	t.Parallel()
	o := plain
	o.SystemPassEveryS = 4
	st := twoDisplays(CatalogSeries{SamplesPerS: 1.0 / 30, ChangesPerS: 0.02}, CatalogSeries{})
	p := 0.02 * 4
	wantNear(t, "visits", EstimateCatalogWork(st, o).SystemEvent.Visits, (1-(1-p)*(1-p))/4)
}

// A metric sample marks the system on every sample, changed or not; a
// property marks it only on a change.
func TestAMetricSampleMarksTheSystemEachTime(t *testing.T) {
	t.Parallel()
	st := twoDisplays(CatalogSeries{SamplesPerS: 1.0 / 10, ChangesPerS: 0.01}, CatalogSeries{})
	for i := range st.Members {
		for j := range st.Members[i].Series {
			st.Members[i].Series[j].Lane = LaneMetric
		}
	}
	wantNear(t, "visits", EstimateCatalogWork(st, plain).SystemEvent.Visits, 1-0.9*0.9)
}

// Keys of one member that a poll lands together, and that move together,
// mark the system once; the same keys on different members, labelled as one
// movement, are also one.
func TestKeysThatMoveTogetherMarkTheSystemOnce(t *testing.T) {
	t.Parallel()
	mk := func(label string) CatalogStandard {
		a := CatalogSeries{Key: "power", Lane: LaneProperty, SamplesPerS: 1.0 / 30, ChangesPerS: 0.01, Together: label}
		b := CatalogSeries{Key: "input", Lane: LaneProperty, SamplesPerS: 1.0 / 30, ChangesPerS: 0.01, Together: label}
		return CatalogStandard{
			Slots:       []CatalogSlot{{Name: "d", Quorum: 1}},
			Members:     []CatalogMember{{Slot: "d", Series: []CatalogSeries{a, b}}, {Slot: "d", Series: []CatalogSeries{a, b}}},
			SystemRules: []CatalogSystemRule{{Reads: []CatalogRead{{"d", "power"}, {"d", "input"}}}},
		}
	}
	// Alone, each key of a member changes on its own: a poll marks the system
	// when either moved, and the two members are two sources.
	q := 0.01 * 30
	each := (1.0 / 30) * (1 - (1-q)*(1-q))
	wantNear(t, "independent", EstimateCatalogWork(mk(""), plain).SystemEvent.Visits, 1-(1-each)*(1-each))
	// Together, it is one movement for the whole system.
	wantNear(t, "together", EstimateCatalogWork(mk("m"), plain).SystemEvent.Visits, 0.01)
}

// A rule is evaluated once for each fill, one member picked from every slot
// it reads. Each fill moves its own alarms; a slot left empty has no fill.
func TestASystemRuleHasAFillForEachPickOfMembers(t *testing.T) {
	t.Parallel()
	f := CatalogFault{PerS: 1.0 / 1000, DurationS: 100}
	st := twoDisplays(CatalogSeries{SamplesPerS: 1.0 / 30}, CatalogSeries{SamplesPerS: 1.0 / 30})
	st.SystemRules = []CatalogSystemRule{{Reads: []CatalogRead{{"display", "power"}}, Fires: true, Fault: f}}
	wantNear(t, "two displays", EstimateCatalogWork(st, plain).SystemEvent.Transitions, 2*2.0/1000)
	st.SystemRules = []CatalogSystemRule{{Reads: []CatalogRead{{"display", "power"}, {"ctl", "source"}}, Fires: true, Fault: f}}
	wantNear(t, "two displays and a control", EstimateCatalogWork(st, plain).SystemEvent.Transitions, 2*2.0/1000)
	st.SystemRules = []CatalogSystemRule{{Reads: []CatalogRead{{"nowhere", "power"}}, Fires: true, Fault: f}}
	wantNear(t, "an empty slot", EstimateCatalogWork(st, plain).SystemEvent.Transitions, 0)
}

// A system rule waiting out a sustain comes due once when it fires, and a
// system that is due is evaluated in its own pass, apart from a mark.
func TestASystemStreakComesDueOnce(t *testing.T) {
	t.Parallel()
	f := CatalogFault{PerS: 1.0 / 1000, DurationS: 100}
	st := twoDisplays(CatalogSeries{SamplesPerS: 1.0 / 30}, CatalogSeries{})
	st.SystemRules = []CatalogSystemRule{{Reads: []CatalogRead{{"display", "power"}}, Fires: true, Fault: f, FireSustainS: 15}}
	w := EstimateCatalogWork(st, plain)
	// No member changes in this input, so every visit is a due streak: two
	// fills, each once.
	wantNear(t, "visits", w.SystemEvent.Visits, 1-(1-2.0/1000)*1)
	wantNear(t, "transitions", w.SystemEvent.Transitions, 2*2.0/1000)
}

// The current build marks a system when a member's alarm that moves its
// health opens or clears, whatever the rules read. The platform's rules read
// those alarms and fire when a slot loses more members than its quorum
// allows.
func TestAMemberAlarmMarksTheSystemAndMovesThePlatformRules(t *testing.T) {
	t.Parallel()
	fault := CatalogFault{PerS: 1.0 / 1000, DurationS: 100}
	member := func(slot string) CatalogMember {
		return CatalogMember{Slot: slot, Series: []CatalogSeries{{Key: "k", Lane: LaneProperty, SamplesPerS: 1.0 / 30, Fault: fault}},
			Rules: []CatalogComponentRule{{Key: "k", Fires: true, Effect: "outage"}}}
	}
	st := CatalogStandard{
		Slots:       []CatalogSlot{{Name: "one", Quorum: 1}, {Name: "two", Quorum: 1}},
		Members:     []CatalogMember{member("one"), member("two"), member("two"), member("")},
		SystemRules: []CatalogSystemRule{{Alarm: "outage"}},
	}
	o := plain
	o.AlarmsMarkSystems = true
	w := EstimateCatalogWork(st, o)
	// Four members, two alarm changes each episode.
	wantNear(t, "component transitions", w.ComponentEvent.Transitions, 4*2.0/1000)
	wantNear(t, "system visits", w.SystemEvent.Visits, 4*2.0/1000)
	// The platform rule fires for the member alone in its slot and for the one in no
	// slot, not for one of the two in a slot whose quorum is one. Each of the
	// two is down a tenth of the time, when the other's alarm opens nothing.
	wantNear(t, "system transitions", w.SystemEvent.Transitions, 2*2.0/1000*0.9)
	// Before the build did this, nothing marked.
	w = EstimateCatalogWork(st, plain)
	wantNear(t, "no alarm marks", w.SystemEvent.Visits, 0)
	// A rule whose alarm moves no health marks nothing.
	st.Members[0].Rules[0].Effect = ""
	st.Members[1].Rules[0].Effect = ""
	st.Members[2].Rules[0].Effect = ""
	st.Members[3].Rules[0].Effect = ""
	wantNear(t, "no effect", EstimateCatalogWork(st, o).SystemEvent.Visits, 0)
}

// A platform rule holds one alarm on a system, however many of its members
// are down: an alarm that opens while another holds the rule opens nothing
// more, and the rule clears when the last one does.
func TestAPlatformRuleHoldsOneAlarmForFaultsThatOverlap(t *testing.T) {
	t.Parallel()
	member := func(slot string, r CatalogComponentRule) CatalogMember {
		r.Key, r.Fires, r.Effect = "k", true, "degraded"
		return CatalogMember{Slot: slot, Rules: []CatalogComponentRule{r},
			Series: []CatalogSeries{{Key: "k", Lane: LaneProperty, SamplesPerS: 1.0 / 30, Fault: CatalogFault{PerS: 1.0 / 1000, DurationS: 250}}}}
	}
	st := CatalogStandard{Slots: []CatalogSlot{{Name: "a", Quorum: 1}, {Name: "b", Quorum: 1}, {Name: "c", Quorum: 1}},
		SystemRules: []CatalogSystemRule{{Alarm: "degraded"}}}
	for _, c := range []struct {
		what  string
		rules []CatalogComponentRule
		want  float64
	}{
		{"one member", make([]CatalogComponentRule, 1), 2.0 / 1000},
		{"two, each down a quarter of the time", make([]CatalogComponentRule, 2), 2 * 2.0 / 1000 * 0.75},
		{"three", make([]CatalogComponentRule, 3), 3 * 2.0 / 1000 * 0.75 * 0.75},
		// An alarm opens once its fire sustain has run and stays open through
		// its clear sustain: 250 - 150 + 400 = 500 of each 1000 s.
		{"sustains move how long an alarm is open", []CatalogComponentRule{{}, {FireSustainS: 150, ClearSustainS: 400}}, 2.0/1000*0.5 + 2.0/1000*0.75},
	} {
		st.Members = nil
		for i, r := range c.rules {
			st.Members = append(st.Members, member(st.Slots[i].Name, r))
		}
		wantNear(t, c.what, EstimateCatalogWork(st, plain).SystemEvent.Transitions, c.want)
	}
}

// A calc rule is marked when an input moved, once for however many inputs
// moved in a pass. A windowed input moves with every sample.
func TestASystemCalcIsMarkedOnceWhenAnInputMoves(t *testing.T) {
	t.Parallel()
	temp := CatalogSeries{Key: "temp", Lane: LaneMetric, SamplesPerS: 1.0 / 30, ChangesPerS: 1.0 / 30}
	st := CatalogStandard{
		Slots:      []CatalogSlot{{Name: "a", Quorum: 1}},
		Members:    []CatalogMember{{Slot: "a", Series: []CatalogSeries{temp}}, {Slot: "a", Series: []CatalogSeries{temp}}, {Slot: "", Series: []CatalogSeries{temp}}},
		SystemCalc: []CatalogCalc{{Keys: []string{"temp"}}},
	}
	w := EstimateCatalogWork(st, plain)
	// Two members in a slot read it; the one in no slot does not.
	p := 1.0 / 30
	wantNear(t, "visits", w.SystemCalc.Visits, 1-(1-p)*(1-p))
	// Every evaluation moves the output.
	wantNear(t, "transitions", w.SystemCalc.Transitions, w.SystemCalc.Visits)
	st.SystemCalc[0].UnchangedShare = 0.5
	w = EstimateCatalogWork(st, plain)
	wantNear(t, "half unchanged", w.SystemCalc.Transitions, w.SystemCalc.Visits/2)
	st.SystemCalc[0].UnchangedShare = 0
	st.Members[0].Series[0].ChangesPerS = 0
	st.Members[1].Series[0].ChangesPerS = 0
	st.SystemCalc[0].Window = true
	wantNear(t, "window", EstimateCatalogWork(st, plain).SystemCalc.Visits, 1-(1-p)*(1-p))
}

// A rule on a key no member reports has no input, so it is never marked,
// not even by the recheck.
func TestACalcWithNoInputIsNeverMarked(t *testing.T) {
	t.Parallel()
	st := CatalogStandard{
		Slots:      []CatalogSlot{{Name: "a", Quorum: 1}},
		Members:    []CatalogMember{{Slot: "a", Series: []CatalogSeries{{Key: "x", Lane: LaneMetric, SamplesPerS: 1, ChangesPerS: 1}}}},
		SystemCalc: []CatalogCalc{{Keys: []string{"temp"}}},
	}
	o := plain
	o.CalcRecheckS = 7200
	if w := EstimateCatalogWork(st, o); w.SystemCalc != (CatalogKindWork{}) {
		t.Errorf("work %+v, want none", w.SystemCalc)
	}
}

// A calc rule over an input that is sampled and never moves is still
// computed once in a recheck.
func TestACalcIsRecheckedWhenItsInputsHoldStill(t *testing.T) {
	t.Parallel()
	st := CatalogStandard{
		Slots:      []CatalogSlot{{Name: "a", Quorum: 1}},
		Members:    []CatalogMember{{Slot: "a", Series: []CatalogSeries{{Key: "temp", Lane: LaneMetric, SamplesPerS: 1.0 / 30}}}},
		SystemCalc: []CatalogCalc{{Keys: []string{"temp"}}},
	}
	o := plain
	o.CalcRecheckS = 7200
	wantNear(t, "visits", EstimateCatalogWork(st, o).SystemCalc.Visits, 1.0/7200)
}

// A component calc rule is a mark for each component whose inputs moved.
func TestAComponentCalcIsMarkedOnEachMembersMovedInput(t *testing.T) {
	t.Parallel()
	temp := CatalogSeries{Key: "temp", Lane: LaneMetric, SamplesPerS: 1.0 / 30, ChangesPerS: 0.02}
	load := CatalogSeries{Key: "load", Lane: LaneMetric, SamplesPerS: 1.0 / 30, ChangesPerS: 0.01}
	st := CatalogStandard{
		Slots: []CatalogSlot{{Name: "a", Quorum: 1}},
		Members: []CatalogMember{
			{Slot: "a", Series: []CatalogSeries{temp, load}, Calc: []CatalogCalc{{Keys: []string{"temp", "load"}}}},
			{Slot: "a", Series: []CatalogSeries{load}, Calc: []CatalogCalc{{Keys: []string{"temp"}}}},
		},
	}
	w := EstimateCatalogWork(st, plain)
	wantNear(t, "visits", w.ComponentCalc.Visits, (1-(1-0.02)*(1-0.01))+0)
	wantNear(t, "transitions", w.ComponentCalc.Transitions, w.ComponentCalc.Visits)
}

// The members of a system are the components in its slots.
func TestMembersAreTheComponentsInSlots(t *testing.T) {
	t.Parallel()
	st := CatalogStandard{
		Slots:   []CatalogSlot{{Name: "a", Quorum: 1}},
		Members: []CatalogMember{{Slot: "a"}, {Slot: "a"}, {Slot: ""}},
	}
	wantNear(t, "members", EstimateCatalogWork(st, plain).Members, 2)
}

// An empty standard does no work, and a zero-value option set reads the
// engine's own figures.
func TestAnEmptyStandardDoesNoWork(t *testing.T) {
	t.Parallel()
	if w := EstimateCatalogWork(CatalogStandard{}, CatalogOptions{}); w != (CatalogWork{}) {
		t.Errorf("work %+v, want none", w)
	}
	o := CatalogOptions{}.withDefaults()
	if o.EventPassEveryS != 1 || o.SystemPassEveryS != 1 || o.CalcPassEveryS != 1 || o.SweepEveryS != 5 || o.CalcRecheckS != 7200 {
		t.Errorf("defaults %+v", o)
	}
}
