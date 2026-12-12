package capacity

import (
	"math"
	"strings"
	"testing"
)

// collectionCosts is a cost table with measured polls and driver tasks for
// three transports, as the generated table has them: CPU a poll and memory a
// task, by transport and cadence.
func collectionCosts() SizingCosts {
	c := fullCosts()
	c.Operations = []OperationCost{
		op("ingest", 0.2), op("evaluation:threshold", 0.4), op("evaluation:window", 0.6), op("calc_tick", 10),
		op("poll/snmp/30s", 2.5), op("poll/snmp/5m0s", 2.5), op("poll/https/30s", 6.0), op("poll/tcp/30s", 1.0),
	}
	c.Entities = []EntityCost{
		{Entity: "binding", RAMBytes: 2000, State: Calibrated, Host: host},
		{Entity: "fingerprint", RAMBytes: 100, State: Calibrated, Host: host},
		{Entity: "driver_task/snmp/30s", RAMBytes: 4000, State: Calibrated, Host: host},
		{Entity: "driver_task/snmp/5m0s", RAMBytes: 4000, State: Calibrated, Host: host},
		{Entity: "driver_task/https/30s", RAMBytes: 6000, State: Calibrated, Host: host},
		{Entity: "driver_task/tcp/30s", RAMBytes: 130000, State: Calibrated, Host: host},
	}
	return c
}

func pollsOn(transport, collector string, every float64, instances int) Volume {
	v := vol(100, 1, 10)
	v.Polls = []PollVolume{{Driver: "d", Task: "t", Transport: transport, Collector: collector, EverySeconds: every,
		SamplesPerPoll: 10, PollsPerSecond: PollsAtCadence(instances, every), State: PollObserved}}
	return v
}

func TestCollectionCPUFollowsTheTransportsMeasuredCost(t *testing.T) {
	snmp := roleOf(Model(pollsOn("snmp", "", 30, 3000), collectionCosts(), deployment(), nil), RoleOutpost)
	https := roleOf(Model(pollsOn("https", "", 30, 3000), collectionCosts(), deployment(), nil), RoleOutpost)
	if snmp.CollectionCores <= 0 || https.CollectionCores <= 0 {
		t.Fatalf("collection cores snmp %v https %v, want both above zero", snmp.CollectionCores, https.CollectionCores)
	}
	if got, want := https.CollectionCores/snmp.CollectionCores, 6.0/2.5; math.Abs(got-want) > 1e-9 {
		t.Fatalf("https over snmp = %v, want %v, the ratio of their measured costs", got, want)
	}
}

func TestATaskHoldsItsMemoryWhateverItsCadence(t *testing.T) {
	fast := roleOf(Model(pollsOn("snmp", "", 30, 1000), collectionCosts(), deployment(), nil), RoleOutpost)
	slow := roleOf(Model(pollsOn("snmp", "", 300, 1000), collectionCosts(), deployment(), nil), RoleOutpost)
	if fast.CollectionRAMBytes != 4000*1000 {
		t.Fatalf("30 s tasks hold %d bytes, want 1000 tasks of 4000", fast.CollectionRAMBytes)
	}
	if slow.CollectionRAMBytes != fast.CollectionRAMBytes {
		t.Fatalf("5 minute tasks hold %d bytes, 30 s tasks %d: a task holds its memory whatever its cadence", slow.CollectionRAMBytes, fast.CollectionRAMBytes)
	}
}

func TestMemoryFollowsTheTransportsTask(t *testing.T) {
	tcp := roleOf(Model(pollsOn("tcp", "", 30, 100), collectionCosts(), deployment(), nil), RoleOutpost)
	if tcp.CollectionRAMBytes != 130000*100 {
		t.Fatalf("tcp tasks hold %d bytes, want 100 tasks of 130000", tcp.CollectionRAMBytes)
	}
}

func TestACadenceWithNoRowTakesItsTransportsFigure(t *testing.T) {
	// There is a poll/snmp/30s row and a poll/snmp/5m0s row; a 1 minute
	// cadence has none of its own.
	f := roleOf(Model(pollsOn("snmp", "", 60, 600), collectionCosts(), deployment(), nil), RoleOutpost)
	if want := 600.0 / 60 * 2.5 / 1000; math.Abs(f.CollectionCores-want) > 1e-12 {
		t.Fatalf("collection cores = %v, want %v at the transport's measured figure", f.CollectionCores, want)
	}
	if f.CoresState != FigureCalibrated {
		t.Fatalf("cores state = %v, want calibrated", f.CoresState)
	}
}

func TestMovingCollectionToTheServerMovesItsCostWithIt(t *testing.T) {
	onOutpost := Model(pollsOn("https", CollectorOutpost, 30, 3000), collectionCosts(), deployment(), nil)
	onServer := Model(pollsOn("https", CollectorServer, 30, 3000), collectionCosts(), deployment(), nil)
	o1, s1 := roleOf(onOutpost, RoleOutpost), roleOf(onOutpost, RoleServer)
	o2, s2 := roleOf(onServer, RoleOutpost), roleOf(onServer, RoleServer)
	if o1.CollectionCores <= 0 || o1.CollectionRAMBytes <= 0 {
		t.Fatalf("outpost collection %+v, want its cost", o1)
	}
	if o2.CollectionCores != 0 || o2.CollectionRAMBytes != 0 {
		t.Fatalf("outpost still carries %v cores and %d bytes after the move", o2.CollectionCores, o2.CollectionRAMBytes)
	}
	if s1.CollectionCores != 0 || s2.CollectionCores != o1.CollectionCores || s2.CollectionRAMBytes != o1.CollectionRAMBytes {
		t.Fatalf("server collection %+v then %+v, want the outpost's %+v moved to it", s1, s2, o1)
	}
	if s2.RAMBytes-s1.RAMBytes != o1.CollectionRAMBytes {
		t.Fatalf("server RAM grew %d, want the tasks' %d", s2.RAMBytes-s1.RAMBytes, o1.CollectionRAMBytes)
	}
	if onServer.ServerCPUCores-onOutpost.ServerCPUCores <= 0 {
		t.Fatalf("server CPU did not grow with the collection it took")
	}
	if o1.RAMBytes+s1.RAMBytes != o2.RAMBytes+s2.RAMBytes {
		t.Fatalf("total RAM %d then %d, want the same", o1.RAMBytes+s1.RAMBytes, o2.RAMBytes+s2.RAMBytes)
	}
	if got, want := o2.CollectionCores+s2.CollectionCores, o1.CollectionCores+s1.CollectionCores; math.Abs(got-want) > 1e-12 {
		t.Fatalf("total collection cores %v then %v, want the same", want, got)
	}
}

func TestATransportWithNoMeasuredRowIsNotCalibrated(t *testing.T) {
	f := Model(pollsOn("bacnet", "", 30, 100), collectionCosts(), deployment(), nil)
	o := roleOf(f, RoleOutpost)
	if o.CoresState != FigureNotYetCalibrated || o.RAMState != FigureNotYetCalibrated {
		t.Fatalf("outpost states cores %v ram %v, want not calibrated", o.CoresState, o.RAMState)
	}
	if o.CollectionCores != 0 || o.CollectionRAMBytes != 0 {
		t.Fatalf("a transport with no row was priced at %v cores, %d bytes, another transport's figure", o.CollectionCores, o.CollectionRAMBytes)
	}
	named := false
	for _, n := range f.NotYetCalibrated {
		named = named || strings.Contains(n, "bacnet")
	}
	if !named {
		t.Fatalf("not calibrated = %v, want it to name bacnet", f.NotYetCalibrated)
	}
}

// standardOn is a standard with one slot whose product's driver polls two keys
// every 30 s over transport, collected by collector.
func standardOn(name, transport, collector string) StandardFacts {
	return StandardFacts{Name: name, Slots: []SlotFacts{{Slot: "device", Count: 1, Product: ProductFacts{
		Product: "p", ChangesKnown: true, ChangesPerS: 0.01,
		Polls: []PollFacts{{EverySeconds: 30, Keys: []string{"a", "b"}, Transport: transport, Collector: collector}},
	}}}}
}

func standardForecast(t *testing.T, f StandardFacts, systems int) Forecast {
	t.Helper()
	load := LoadOfFacts(f)
	known := []StandardLoad{load}
	mixLoad, n, err := MixLoad(map[string]int{f.Name: systems}, known, nil)
	if err != nil {
		t.Fatal(err)
	}
	mix := StandardMix{Systems: n, Load: mixLoad, Polls: MixPolls(map[string]int{f.Name: systems}, known, nil)}
	v := WithStandards(Volume{SystemsByType: map[string]int{"x": 1}, Standards: 1}, map[string]int{f.Name: systems}, mix, collectionCosts())
	return Model(v, collectionCosts(), deployment(), nil)
}

func TestTwoStandardsThatDifferInTheirDriversForecastDifferently(t *testing.T) {
	snmp := roleOf(standardForecast(t, standardOn("a", "snmp", ""), 3000), RoleOutpost)
	https := roleOf(standardForecast(t, standardOn("b", "https", ""), 3000), RoleOutpost)
	if snmp.CollectionCores <= 0 {
		t.Fatalf("snmp standard collection cores = %v, want its cost", snmp.CollectionCores)
	}
	if got, want := https.CollectionCores/snmp.CollectionCores, 6.0/2.5; math.Abs(got-want) > 1e-9 {
		t.Fatalf("https over snmp standard = %v, want %v", got, want)
	}
	if snmp.CollectionRAMBytes == https.CollectionRAMBytes {
		t.Fatalf("both standards hold %d bytes of tasks, want each its transport's", snmp.CollectionRAMBytes)
	}
}

func TestAStandardsDriverThatCollectsOnTheServerPutsItsCostThere(t *testing.T) {
	f := standardForecast(t, standardOn("a", "snmp", CollectorServer), 3000)
	if o, s := roleOf(f, RoleOutpost), roleOf(f, RoleServer); o.CollectionCores != 0 || s.CollectionCores <= 0 {
		t.Fatalf("outpost %v cores, server %v cores, want the collection on the server", o.CollectionCores, s.CollectionCores)
	}
}

func TestADriverDeltaCarriesItsTransportCollectorAndCadence(t *testing.T) {
	v := DriverDelta("d", []TaskCadence{{Task: "t", Samples: 3, EverySeconds: 60, Transport: "snmp", Collector: CollectorServer}})
	if len(v.Polls) != 1 {
		t.Fatalf("polls = %+v", v.Polls)
	}
	if p := v.Polls[0]; p.Transport != "snmp" || p.Collector != CollectorServer || p.EverySeconds != 60 {
		t.Fatalf("poll = %+v, want snmp on the server every 60 s", p)
	}
}
