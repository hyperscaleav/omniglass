package labload

import (
	"math"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/capacity"
)

// benchDrive is how the standards campaign (#3618) drove the lab: its
// reports' settings (cadence_s 30, change_every_s 600, fault_hold_s 330), the
// bench's probed endpoint on one component in eight (evalbench probeEvery),
// and what its fleet says it could not move (undriven_rules).
var benchDrive = Drive{
	CadenceS: 30, ChangeEveryS: 600, FaultHoldS: 330, FaultRate: 1,
	EndpointTransport: "icmp", EndpointShare: 1.0 / 8,
	Unchurned: []string{"filter-state", "link-state"},
	Undriven:  []string{"port-link-down", "process-goroutines-growing", "process-heap-growing", "queue-forecast-high", "queue-saturating"},
	Unlanded:  []string{"queue-forecast-utilization", "queue-saturation-days"},
	Outposts:  1,
}

func benchSnapshot(t *testing.T) capacity.CatalogSnapshot {
	t.Helper()
	snap, err := CatalogSnapshot(Scenario, benchDrive)
	if err != nil {
		t.Fatal(err)
	}
	return snap
}

// A rule's effect is its severity's: a high alarm puts its component in
// outage, an average one degrades it, a warning moves nothing.
func TestARulesEffectIsItsSeveritys(t *testing.T) {
	t.Parallel()
	want := map[string]string{
		"reachability-lost": capacity.EffectOutage, "recorder-failed": capacity.EffectOutage,
		"port-link-down": capacity.EffectDegraded, "storage-full": capacity.EffectDegraded, "lamp-out": capacity.EffectDegraded,
		"battery-low": "",
	}
	got := map[string]string{}
	for _, r := range benchSnapshot(t).ComponentRules {
		got[r.Name] = r.Effect
	}
	for name, effect := range want {
		if e, ok := got[name]; !ok || e != effect {
			t.Errorf("%s: effect %q (found %v), want %q", name, e, ok, effect)
		}
	}
}

// A rule fires on a fault of its key when it reads the value alone; one
// reading the sample's instance, a window or a variable does not, nor one
// the drive cannot fire.
func TestARuleFiresWhenItReadsTheValueAlone(t *testing.T) {
	t.Parallel()
	want := map[string]bool{"reachability-lost": true, "lamp-out": true, "port-link-down": false,
		"process-heap-growing": false, "queue-saturating": false}
	for _, r := range benchSnapshot(t).ComponentRules {
		if w, ok := want[r.Name]; ok && r.Fires != w {
			t.Errorf("%s: fires %v, want %v", r.Name, r.Fires, w)
		}
	}
}

// The platform rules fire on the components' alarms of their effect; one
// that reads no component's alarm fires on none.
func TestThePlatformRulesReadTheirEffect(t *testing.T) {
	t.Parallel()
	want := map[string]string{"component-outage": capacity.EffectOutage, "component-degraded": capacity.EffectDegraded, "system-incomplete": ""}
	got := map[string]string{}
	for _, r := range benchSnapshot(t).PlatformRules {
		got[r.Name] = r.Alarm
	}
	for name, alarm := range want {
		if a, ok := got[name]; !ok || a != alarm {
			t.Errorf("%s: alarm %q (found %v), want %q", name, a, ok, alarm)
		}
	}
}

// A fault keeps to its key's sample grid: a key polled every 30 s faults one
// sample in 20 once free, holds 330 s and 330 s more; one polled every 300 s
// holds 600 s each, the next sample past 330.
func TestAFaultKeepsToItsKeysSampleGrid(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		every, hold, cycle float64
	}{{30, 330, 330 + 330 + 19*30}, {300, 600, 600 + 600 + 300}} {
		f := benchDrive.fault(1 / c.every)
		if f.DurationS != c.hold || f.QuietS != c.hold || math.Abs(f.PerS-1/c.cycle) > 1e-12 {
			t.Errorf("every %v: %+v, want hold %v and one in %v s", c.every, f, c.hold, c.cycle)
		}
	}
	d := benchDrive
	d.FaultRate = 2
	if f := d.fault(1.0 / 30); math.Abs(f.PerS-1/(660+9*30.0)) > 1e-12 {
		t.Errorf("fault rate 2: %+v", f)
	}
}

// The endpoint a share of the components carry lands the probe keys a rule
// reads, at that share, faulting as the drive does.
func TestTheEndpointCheckIsCarriedAtItsShare(t *testing.T) {
	t.Parallel()
	eps := benchSnapshot(t).Endpoints
	if len(eps) != 1 || eps[0].Key != "endpoint-reachable" || eps[0].Share != 1.0/8 || eps[0].Fault.PerS <= 0 {
		t.Fatalf("endpoints %+v", eps)
	}
}

// The standards are the scenario's, each slot filled as its first planned
// system fills it, with its template's quorums and rules: a no-picture rule
// moves its keys together and fires, a routing rule reads and does not.
func TestTheStandardsAreTheScenarios(t *testing.T) {
	t.Parallel()
	by := map[string]capacity.SnapshotStandard{}
	for _, s := range benchSnapshot(t).Standards {
		by[s.Name] = s
	}
	members := map[string]int{"small-classroom": 4, "medium-classroom": 11, "large-classroom": 14, "lecture-hall": 21,
		"training-room": 21, "ds55": 2, "divisible-conference": 19}
	for name, n := range members {
		got := 0
		for _, sl := range by[name].Slots {
			got += sl.Count
		}
		if got != n {
			t.Errorf("%s: %d members, want %d", name, got, n)
		}
	}
	for _, sl := range by["divisible-conference"].Slots {
		if sl.Name == "main-display" && (sl.Quorum != 2 || sl.Count != 2) {
			t.Errorf("main-display %+v", sl)
		}
	}
	for _, r := range by["divisible-conference"].Rules {
		switch r.Name {
		case "no-picture-main-display":
			if !r.Fires || !r.Together || r.Fault.PerS <= 0 || r.FireSustainS != 15 {
				t.Errorf("%+v", r)
			}
		case "routing-main-display":
			if r.Fires || r.Together || len(r.Reads) == 0 {
				t.Errorf("%+v", r)
			}
		}
	}
}

// The install's own system holds one server and the drive's outposts.
func TestThePlatformIsAServerAndItsOutposts(t *testing.T) {
	t.Parallel()
	p := benchSnapshot(t).Platform
	if len(p.Slots) != 2 || p.Slots[0].Count != 1 || p.Slots[1].Count != benchDrive.Outposts || p.Slots[0].Name != "" {
		t.Fatalf("%+v", p)
	}
}
