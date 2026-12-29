package capacity

import "testing"

// snapFault is a fault the tests share: one in 1000 s, down 100 s.
var snapFault = CatalogFault{PerS: 1.0 / 1000, DurationS: 100}

// oneProduct is a snapshot of one standard, "room", whose one slot holds one
// component of product "box" reporting the keys given.
func oneProduct(keys ...SnapshotKey) CatalogSnapshot {
	return CatalogSnapshot{
		Products:  []SnapshotProduct{{Name: "box", Keys: keys}},
		Standards: []SnapshotStandard{{Name: "room", Slots: []SnapshotSlot{{Name: "a", Product: "box", Count: 1, Quorum: 1}}}},
	}
}

func buildOne(t *testing.T, snap CatalogSnapshot) CatalogStandard {
	t.Helper()
	out := BuildCatalogStandards(snap)
	st, ok := out["room"]
	if !ok {
		t.Fatalf("no standard room in %v", out)
	}
	return st
}

// A slot of Count components of a product is that many members, each
// reporting the product's keys.
func TestASlotIsItsCountOfMembers(t *testing.T) {
	t.Parallel()
	snap := oneProduct(SnapshotKey{Key: "power-state", Lane: LaneProperty, SamplesPerS: 1.0 / 30, ChangesPerS: 0.01})
	snap.Standards[0].Slots[0].Count, snap.Standards[0].Slots[0].Quorum = 3, 2
	st := buildOne(t, snap)
	if len(st.Members) != 3 || len(st.Slots) != 1 || st.Slots[0].Quorum != 2 {
		t.Fatalf("members %d, slots %+v", len(st.Members), st.Slots)
	}
	for _, m := range st.Members {
		if m.Slot != "a" || len(m.Series) != 1 || m.Series[0].ChangesPerS != 0.01 {
			t.Errorf("member %+v", m)
		}
	}
}

// A component rule binds to every member of a product it is bound to that
// reports its key, and to no other.
func TestAComponentRuleBindsWhereItsKeyIsReported(t *testing.T) {
	t.Parallel()
	snap := oneProduct(SnapshotKey{Key: "lamp-state", Lane: LaneProperty, SamplesPerS: 1.0 / 30, Fault: snapFault})
	snap.ComponentRules = []SnapshotComponentRule{
		{Name: "lamp-out", Key: "lamp-state", Fires: true, Effect: EffectDegraded, Products: []string{"box"}},
		{Name: "battery-low", Key: "battery-charge", Fires: true, Products: []string{"box"}},
	}
	st := buildOne(t, snap)
	if got := st.Members[0].Rules; len(got) != 1 || got[0].Key != "lamp-state" {
		t.Fatalf("rules %+v", got)
	}
}

// A rule bound to one product is not carried by a member of another product
// that reports the same key (#3619): on an install a rule applies where it is
// bound, not wherever its key is reported.
func TestAComponentRuleBindsOnlyToTheProductsItIsBoundTo(t *testing.T) {
	t.Parallel()
	lamp := SnapshotKey{Key: "lamp-state", Lane: LaneProperty, SamplesPerS: 1.0 / 30, Fault: snapFault}
	snap := CatalogSnapshot{
		Products: []SnapshotProduct{{Name: "a", Keys: []SnapshotKey{lamp}}, {Name: "b", Keys: []SnapshotKey{lamp}}},
		Standards: []SnapshotStandard{{Name: "room", Slots: []SnapshotSlot{
			{Name: "first", Product: "a", Count: 1, Quorum: 1}, {Name: "second", Product: "b", Count: 1, Quorum: 1}}}},
		ComponentRules: []SnapshotComponentRule{{Name: "lamp-out", Key: "lamp-state", Fires: true, Effect: EffectDegraded, Products: []string{"a"}}},
	}
	st := buildOne(t, snap)
	if got := st.Members[0].Rules; len(got) != 1 {
		t.Errorf("a member of a, the bound product, carries %+v, want lamp-out", got)
	}
	if got := st.Members[1].Rules; len(got) != 0 {
		t.Errorf("a member of b, a product the rule is not bound to, carries %+v, want none", got)
	}
}

// A rule bound to no product, or to none but transports, is carried by no
// member's own keys.
func TestAComponentRuleBoundToNoProductBindsNoMember(t *testing.T) {
	t.Parallel()
	snap := oneProduct(SnapshotKey{Key: "lamp-state", Lane: LaneProperty, SamplesPerS: 1.0 / 30, Fault: snapFault})
	snap.ComponentRules = []SnapshotComponentRule{
		{Name: "lamp-out", Key: "lamp-state", Fires: true},
		{Name: "lamp-probe", Key: "lamp-state", Fires: true, Transports: []string{"icmp"}},
	}
	if got := buildOne(t, snap).Members[0].Rules; len(got) != 0 {
		t.Fatalf("rules %+v, want none", got)
	}
}

// A rule whose severity puts its component in outage moves the platform's
// outage rule; one that degrades it, the degraded rule; and each only that.
func TestAnEffectMovesThePlatformRuleOfThatEffect(t *testing.T) {
	t.Parallel()
	for _, effect := range []string{EffectOutage, EffectDegraded} {
		snap := oneProduct(SnapshotKey{Key: "k", Lane: LaneProperty, SamplesPerS: 1.0 / 30, Fault: snapFault})
		snap.ComponentRules = []SnapshotComponentRule{{Name: "r", Key: "k", Fires: true, Effect: effect, Products: []string{"box"}}}
		snap.PlatformRules = []SnapshotPlatformRule{{Name: "component-outage", Alarm: EffectOutage}, {Name: "component-degraded", Alarm: EffectDegraded}}
		st := buildOne(t, snap)
		if len(st.SystemRules) != 2 {
			t.Fatalf("system rules %+v", st.SystemRules)
		}
		o := plain
		o.AlarmsMarkSystems = true
		w := EstimateCatalogWork(st, o)
		// One platform rule opens and clears once a fault; the other never.
		wantNear(t, effect+" system transitions", w.SystemEvent.Transitions, 2.0/1000)
		wantNear(t, effect+" system visits", w.SystemEvent.Visits, 2.0/1000)
	}
}

// A platform rule that reads no alarm (a slot left short) fires on no fault.
func TestAPlatformRuleWithNoAlarmFiresOnNoFault(t *testing.T) {
	t.Parallel()
	snap := oneProduct(SnapshotKey{Key: "k", Lane: LaneProperty, SamplesPerS: 1.0 / 30, Fault: snapFault})
	snap.ComponentRules = []SnapshotComponentRule{{Name: "r", Key: "k", Fires: true, Effect: EffectOutage, Products: []string{"box"}}}
	snap.PlatformRules = []SnapshotPlatformRule{{Name: "system-incomplete"}}
	o := plain
	o.AlarmsMarkSystems = true
	w := EstimateCatalogWork(buildOne(t, snap), o)
	wantNear(t, "transitions", w.SystemEvent.Transitions, 0)
	// The member's alarm still marks the system for it.
	wantNear(t, "visits", w.SystemEvent.Visits, 2.0/1000)
}

// An endpoint check reaches only a share of the components: each member
// carries it at that share, so its faults, and the alarms they move, are that
// share of a whole endpoint's.
func TestAnEndpointCheckIsScaledByItsShareForAComponentRule(t *testing.T) {
	t.Parallel()
	snap := oneProduct()
	snap.Standards[0].Slots[0].Count = 4
	snap.Endpoints = []SnapshotEndpoint{{Key: "endpoint-reachable", Lane: LaneProperty, Share: 1.0 / 8, SamplesPerS: 1.0 / 30, Fault: snapFault}}
	snap.ComponentRules = []SnapshotComponentRule{{Name: "reachability-lost", Key: "endpoint-reachable", Fires: true, Effect: EffectOutage, FireSustainS: 15, Transports: []string{"icmp"}}}
	w := EstimateCatalogWork(buildOne(t, snap), plain)
	// Four members, an eighth of an endpoint each: half an endpoint.
	wantNear(t, "transitions", w.ComponentEvent.Transitions, 0.5*2.0/1000)
	wantNear(t, "visits", w.ComponentEvent.Visits, 0.5*2.0/1000)
}

// The platform rules read the same scaled endpoint: a system holds half an
// endpoint on average, so it opens half as often as one with a whole one.
func TestAnEndpointCheckIsScaledByItsShareForASystemRule(t *testing.T) {
	t.Parallel()
	snap := oneProduct()
	snap.Standards[0].Slots = []SnapshotSlot{{Name: "a", Product: "box", Count: 1, Quorum: 1}, {Name: "b", Product: "box", Count: 1, Quorum: 1}}
	snap.Endpoints = []SnapshotEndpoint{{Key: "endpoint-reachable", Lane: LaneProperty, Share: 0.25, SamplesPerS: 1.0 / 30, Fault: snapFault}}
	snap.ComponentRules = []SnapshotComponentRule{{Name: "reachability-lost", Key: "endpoint-reachable", Fires: true, Effect: EffectOutage, Transports: []string{"icmp"}}}
	snap.PlatformRules = []SnapshotPlatformRule{{Name: "component-outage", Alarm: EffectOutage}}
	o := plain
	o.AlarmsMarkSystems = true
	w := EstimateCatalogWork(buildOne(t, snap), o)
	// Two members, each holding the endpoint a quarter of the time; the other's
	// open alarm (a quarter of a tenth of the time) opens nothing more.
	each := 0.25 / 1000
	open := 0.25 * 0.1
	wantNear(t, "system transitions", w.SystemEvent.Transitions, 2*2*each*(1-open))
	wantNear(t, "system visits", w.SystemEvent.Visits, 2*2*each)
}

// A calc rule binds to every standard and reads its keys on every slotted
// member that reports them.
func TestACalcRuleReadsItsKeyOnEveryStandard(t *testing.T) {
	t.Parallel()
	snap := oneProduct(SnapshotKey{Key: "room-sensor-temperature", Lane: LaneMetric, SamplesPerS: 1.0 / 30, ChangesPerS: 1.0 / 30})
	snap.CalcRules = []SnapshotCalcRule{{Name: "room-temperature", Keys: []string{"room-sensor-temperature"}}, {Name: "room-occupancy", Keys: []string{"people-count"}}}
	w := EstimateCatalogWork(buildOne(t, snap), plain)
	// The temperature moves on every sample; nothing reports a people count.
	wantNear(t, "visits", w.SystemCalc.Visits, 1.0/30)
	wantNear(t, "transitions", w.SystemCalc.Transitions, 1.0/30)
}

// A standard's own rule reads its slots' keys and fires as often as it says.
func TestAStandardRuleReadsItsSlotsKeys(t *testing.T) {
	t.Parallel()
	snap := oneProduct(SnapshotKey{Key: "selected-source", Lane: LaneProperty, SamplesPerS: 1.0 / 7.5, ChangesPerS: 0.1})
	snap.Standards[0].Rules = []SnapshotSystemRule{{Name: "routing", Reads: []CatalogRead{{Slot: "a", Key: "selected-source"}}}}
	w := EstimateCatalogWork(buildOne(t, snap), plain)
	wantNear(t, "visits", w.SystemEvent.Visits, 0.1)
	wantNear(t, "transitions", w.SystemEvent.Transitions, 0)
}

// Keys that rules mark as moving together are one movement for the system,
// at the fastest of their rates, faulting as the rule does.
func TestKeysThatMoveTogetherAreOneMovementAtTheFastestRate(t *testing.T) {
	t.Parallel()
	snap := oneProduct(
		SnapshotKey{Key: "power-state", Lane: LaneProperty, SamplesPerS: 1.0 / 30, ChangesPerS: 0.01},
		SnapshotKey{Key: "signal-state", Lane: LaneProperty, SamplesPerS: 1.0 / 30, ChangesPerS: 0.02},
	)
	snap.Standards[0].Slots[0].Count = 2
	snap.Standards[0].Rules = []SnapshotSystemRule{{Name: "no-picture", Reads: []CatalogRead{{"a", "power-state"}, {"a", "signal-state"}},
		Fires: true, Fault: snapFault, FireSustainS: 15, Together: true}}
	w := EstimateCatalogWork(buildOne(t, snap), plain)
	up := 1 - 0.001*100
	moves := 0.02*up + 2*0.001
	// One movement marks the system; the sustain comes due once per fill and
	// fault, two fills.
	wantNear(t, "visits", w.SystemEvent.Visits, 1-(1-moves)*(1-2*0.001))
	wantNear(t, "transitions", w.SystemEvent.Transitions, 2*2*0.001)
}

// Standards come out by name, one each, and a slot naming a product the
// snapshot does not hold is a member that reports nothing.
func TestEachStandardComesOutByName(t *testing.T) {
	t.Parallel()
	snap := CatalogSnapshot{Standards: []SnapshotStandard{
		{Name: "a", Slots: []SnapshotSlot{{Name: "s", Product: "missing", Count: 2, Quorum: 1}}},
		{Name: "b"},
	}}
	out := BuildCatalogStandards(snap)
	if len(out) != 2 || len(out["a"].Members) != 2 || len(out["a"].Members[0].Series) != 0 || len(out["b"].Members) != 0 {
		t.Fatalf("%+v", out)
	}
}

// The install's own system holds its platform components in no slot: a fault
// of one opens the platform rule of its effect there, and its work is the
// install's once.
func TestThePlatformSystemHoldsItsComponentsInNoSlot(t *testing.T) {
	t.Parallel()
	snap := CatalogSnapshot{
		Products:       []SnapshotProduct{{Name: "server", Keys: []SnapshotKey{{Key: "checkin-age", Lane: LaneMetric, SamplesPerS: 1.0 / 30, Fault: snapFault}}}},
		ComponentRules: []SnapshotComponentRule{{Name: "outpost-silent", Key: "checkin-age", Fires: true, Effect: EffectOutage, Products: []string{"server"}}},
		PlatformRules:  []SnapshotPlatformRule{{Name: "component-outage", Alarm: EffectOutage}},
		Platform:       SnapshotStandard{Name: "platform", Slots: []SnapshotSlot{{Product: "server", Count: 1}}},
	}
	st := BuildPlatformStandard(snap)
	if len(st.Slots) != 0 || len(st.Members) != 1 || st.Members[0].Slot != "" {
		t.Fatalf("%+v", st)
	}
	o := plain
	o.AlarmsMarkSystems = true
	w := EstimateCatalogWork(st, o)
	wantNear(t, "members in slots", w.Members, 0)
	wantNear(t, "component transitions", w.ComponentEvent.Transitions, 2.0/1000)
	wantNear(t, "system transitions", w.SystemEvent.Transitions, 2.0/1000)
}
