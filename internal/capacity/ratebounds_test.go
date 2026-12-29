package capacity

import (
	"math"
	"testing"
)

// boundsSnapshot is two products in one benched standard and one product in
// a standard the bench did not run: power is read by value, temp only over a
// window.
func boundsSnapshot() CatalogSnapshot {
	return CatalogSnapshot{
		Products: []SnapshotProduct{
			{Name: "display", Keys: []SnapshotKey{
				{Key: "power", Lane: LaneProperty, SamplesPerS: 1.0 / 30, ChangesPerS: 0.001, Fault: CatalogFault{PerS: 1.0 / 1230, DurationS: 330, QuietS: 330}},
				{Key: "temp", Lane: LaneMetric, SamplesPerS: 1.0 / 60, ChangesPerS: 1.0 / 60},
			}},
			{Name: "camera", Keys: []SnapshotKey{
				{Key: "power", Lane: LaneProperty, SamplesPerS: 1.0 / 300, ChangesPerS: 0, Fault: CatalogFault{PerS: 1.0 / 1500, DurationS: 600, QuietS: 600}},
				{Key: "name", Lane: LaneProperty, SamplesPerS: 1.0 / 300},
			}},
			{Name: "unbenched", Keys: []SnapshotKey{{Key: "power", Lane: LaneProperty, SamplesPerS: 10, ChangesPerS: 10}}},
		},
		Standards: []SnapshotStandard{
			{Name: "room", Slots: []SnapshotSlot{{Name: "display", Product: "display", Count: 2, Quorum: 1}, {Name: "camera", Product: "camera", Count: 1, Quorum: 1}},
				Rules: []SnapshotSystemRule{{Name: "no-picture", Fires: true}, {Name: "routing"}}},
			{Name: "other", Slots: []SnapshotSlot{{Name: "x", Product: "unbenched", Count: 1}}},
		},
		ComponentRules: []SnapshotComponentRule{
			{Name: "power-off", Key: "power", Fires: true, Products: []string{"display", "camera"}, Transports: []string{"icmp"}},
			{Name: "hot", Key: "temp", ReadsTime: true, Products: []string{"display"}},
		},
		Endpoints: []SnapshotEndpoint{{Key: "power", Lane: LaneProperty, Share: 0.5}},
	}
}

// displayChanges is the display's power changes over all the time: its
// healthy changes held back while it is down or held after a fault.
var displayChanges = 0.001 * (1 - 660.0/1230)

// The bounds are each kind's lowest and highest among the benched
// standards' products: a standard the bench did not run adds nothing, a key
// no rule reads by value has no fault, and changes are read over all the
// time.
func TestRateBoundsAreEachKindsLowestAndHighest(t *testing.T) {
	t.Parallel()
	got := RateBoundsOf(boundsSnapshot(), []string{"room"})
	want := []RateBound{
		{Lane: LaneProperty, Faulted: false, Low: RateValue{SamplesPerS: 1.0 / 300}, High: RateValue{SamplesPerS: 1.0 / 300}},
		{Lane: LaneProperty, Faulted: true,
			Low:  RateValue{SamplesPerS: 1.0 / 300, ChangesPerS: 0, FaultsPerS: 1.0 / 1500, FaultS: 330},
			High: RateValue{SamplesPerS: 1.0 / 30, ChangesPerS: displayChanges, FaultsPerS: 1.0 / 1230, FaultS: 600}},
		{Lane: LaneMetric, Faulted: false, Low: RateValue{SamplesPerS: 1.0 / 60, ChangesPerS: 1.0 / 60}, High: RateValue{SamplesPerS: 1.0 / 60, ChangesPerS: 1.0 / 60}},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("bound %d: got %+v, want %+v", i, got[i], want[i])
		}
	}
}

// A fill reads every rate from its kind's end and leaves the structure as it
// was: a faulted key faults at its kind's fault with no quiet hold, the
// shortest fault at the high end and the longest at the low, its changes over
// all the time spread over the time it is up; a firing system rule faults at
// the widest fault, a kind the bounds lack reads the widest of the others,
// and the snapshot filled from is not changed.
func TestAFillReadsEachRateFromItsKind(t *testing.T) {
	t.Parallel()
	snap := boundsSnapshot()
	bounds := RateBoundsOf(snap, []string{"room"})
	hi := FillRates(snap, bounds, RangeHigh)
	lo := FillRates(snap, bounds, RangeLow)
	power := func(s CatalogSnapshot) SnapshotKey { return s.Products[0].Keys[0] }
	if k := power(hi); k.SamplesPerS != 1.0/30 || math.Abs(k.ChangesPerS-displayChanges/(1-330.0/1230)) > 1e-15 ||
		k.Fault != (CatalogFault{PerS: 1.0 / 1230, DurationS: 330}) {
		t.Errorf("high power %+v", k)
	}
	if k := power(lo); k.SamplesPerS != 1.0/300 || k.ChangesPerS != 0 || k.Fault != (CatalogFault{PerS: 1.0 / 1500, DurationS: 600}) {
		t.Errorf("low power %+v", k)
	}
	if k := hi.Products[1].Keys[1]; k.Fault != (CatalogFault{}) || k.SamplesPerS != 1.0/300 {
		t.Errorf("a steady key %+v", k)
	}
	if r := hi.Standards[0].Rules; r[0].Fault != (CatalogFault{PerS: 1.0 / 1230, DurationS: 330}) || r[1].Fault != (CatalogFault{}) {
		t.Errorf("system rules %+v", r)
	}
	if e := hi.Endpoints[0]; e.Share != 0.5 || e.SamplesPerS != 1.0/30 || e.Fault.PerS != 1.0/1230 {
		t.Errorf("endpoint %+v", e)
	}
	// metric and faulted: no benched key of that kind.
	snap.ComponentRules = append(snap.ComponentRules, SnapshotComponentRule{Name: "too-hot", Key: "temp", Products: []string{"display"}})
	if k := FillRates(snap, bounds, RangeHigh).Products[0].Keys[1]; k.SamplesPerS != 1.0/30 || k.Fault.PerS != 1.0/1230 {
		t.Errorf("a kind with no bound %+v", k)
	}
	if power(snap).Fault.QuietS != 330 {
		t.Error("the fill changed the snapshot it read")
	}
}

// The bounds round-trip through the unit-cost table.
func TestRateBoundsRoundTripThroughTheTable(t *testing.T) {
	t.Parallel()
	b := RateBoundsOf(boundsSnapshot(), []string{"room"})
	if err := (PhaseModel{HeldOut: PhaseModelHeldOut{Verdict: VerdictProven}, RateBounds: b}).check(); err != nil {
		t.Fatal(err)
	}
	bad := b[1]
	bad.Low.SamplesPerS = bad.High.SamplesPerS * 2
	if err := (PhaseModel{HeldOut: PhaseModelHeldOut{Verdict: VerdictProven}, RateBounds: []RateBound{bad}}).check(); err == nil {
		t.Error("a low above its high passed the check")
	}
}

// A key is faulted for a product only when a rule bound to that product, or
// to a transport whose check lands the key, reads it by value. A rule bound
// to another product does not make the key faulted here, and an endpoint key
// is faulted only when a rule bound to a transport reads it.
func TestAKeyIsFaultedOnlyForTheProductsItsRuleIsBoundTo(t *testing.T) {
	t.Parallel()
	snap := boundsSnapshot()
	snap.ComponentRules[0].Products = []string{"camera"}
	snap.ComponentRules[0].Transports = nil
	got := RateBoundsOf(snap, []string{"room"})
	want := []RateBound{
		{Lane: LaneProperty, Faulted: false,
			Low:  RateValue{SamplesPerS: 1.0 / 300},
			High: RateValue{SamplesPerS: 1.0 / 30, ChangesPerS: displayChanges}},
		{Lane: LaneProperty, Faulted: true,
			Low:  RateValue{SamplesPerS: 1.0 / 300, FaultsPerS: 1.0 / 1500, FaultS: 600},
			High: RateValue{SamplesPerS: 1.0 / 300, FaultsPerS: 1.0 / 1500, FaultS: 600}},
		{Lane: LaneMetric, Faulted: false, Low: RateValue{SamplesPerS: 1.0 / 60, ChangesPerS: 1.0 / 60}, High: RateValue{SamplesPerS: 1.0 / 60, ChangesPerS: 1.0 / 60}},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("bound %d: got %+v, want %+v", i, got[i], want[i])
		}
	}
	filled := FillRates(snap, got, RangeHigh)
	if k := filled.Products[0].Keys[0]; k.Fault != (CatalogFault{}) {
		t.Errorf("the display's power faulted with no rule bound to the display: %+v", k)
	}
	if k := filled.Products[1].Keys[0]; k.Fault.PerS == 0 {
		t.Errorf("the camera's power did not fault: %+v", k)
	}
	if e := filled.Endpoints[0]; e.Fault != (CatalogFault{}) {
		t.Errorf("the endpoint faulted with no rule bound to a transport: %+v", e)
	}
	// A rule bound to a transport reads the key on every product that reports
	// it, since every component carries the endpoint.
	snap.ComponentRules[0].Transports = []string{"icmp"}
	if k := FillRates(snap, RateBoundsOf(snap, []string{"room"}), RangeHigh).Products[0].Keys[0]; k.Fault.PerS == 0 {
		t.Errorf("a transport rule left the display's power steady: %+v", k)
	}
}
