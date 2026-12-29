package correlate_test

import (
	"fmt"
	"math/rand"
	"os"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/correlate"
)

// minutes is a moment m minutes after the tests' start, as at takes it.
func minutes(m int) int { return m * 60 }

// Every pair of values, along every kind: only the defined causes name a
// root, and every other pair leaves the alarm alone.
func TestOnlyADefinedCauseNamesARoot(t *testing.T) {
	t.Parallel()
	const reach, link, signal, lamp, hand = correlate.ReachableKey, correlate.LinkKey, correlate.SignalKey, "lamp-state", ""
	causes := map[string]bool{}
	for _, c := range []string{"network", "ac_power", "host"} {
		causes[reach+" "+c+" "+reach] = true
	}
	causes[link+" network "+reach] = true
	// The control role explains nothing: only what carries a picture or a
	// sound can take a signal away (#3752).
	causes[reach+" video "+signal], causes[reach+" audio "+signal] = true, true
	keys := []string{reach, link, signal, lamp, hand}
	for _, up := range keys {
		for _, kind := range []string{"network", "ac_power", "host", "video", "audio", "rs232_control", "poe"} {
			for _, down := range keys {
				e := correlate.Edge{Dependent: "display", Upstream: "switch", Protocol: kind, Port: "ge2"}
				cause := correlate.Alarm{ID: "cause", Component: "switch", Key: up, Since: at(0), Outage: true}
				if up == link {
					cause.Instance = "ge2"
				}
				child := correlate.Alarm{ID: "child", Component: "display", Key: down, Since: at(1), Outage: true}
				want := ""
				if causes[up+" "+kind+" "+down] {
					want = "cause"
				}
				alarms := []correlate.Alarm{cause, child}
				if got, _ := correlate.Root(child, []correlate.Edge{e}, alarms); got != want {
					t.Errorf("%q along %s to %q: root %q, want %q", up, kind, down, got, want)
				}
				// The same answer when the cause opens second and takes in
				// what is open below it.
				d := correlate.Decide(correlate.Round{Edges: []correlate.Edge{e}, Alarms: alarms, Raised: []string{"cause"}, Adopt: []string{"child"}, Adopting: true})
				if got := d.Adopted["child"]; got != want {
					t.Errorf("%q opening along %s above %q takes it in under %q, want %q", up, kind, down, got, want)
				}
			}
		}
	}
}

// An alarm that opened more than five minutes before the outage is not caused
// by it, whichever way it is asked: at its own raise, when the outage opens
// and looks below it, and on a recheck.
func TestAnAlarmThatOpenedFirstIsNotCaused(t *testing.T) {
	t.Parallel()
	edges := []correlate.Edge{edge("display", "switch", "network")}
	for _, c := range []struct {
		before int // seconds the display opened before the switch
		want   string
	}{{3600, ""}, {301, ""}, {300, "s"}, {60, "s"}, {-3600, "s"}} {
		display, sw := outage("d", "display", 3600-c.before), outage("s", "switch", 3600)
		alarms := []correlate.Alarm{display, sw}
		if got, _ := correlate.Root(display, edges, alarms); got != c.want {
			t.Errorf("opened %d s before: root %q, want %q", c.before, got, c.want)
		}
		d := correlate.Decide(correlate.Round{Edges: edges, Alarms: alarms, Raised: []string{"s"}, Adopt: []string{"d"}, Adopting: true})
		if got := d.Adopted["d"]; got != c.want {
			t.Errorf("opened %d s before: the outage takes it in under %q, want %q", c.before, got, c.want)
		}
		grouped := display
		grouped.Root, grouped.Named = "s", "s"
		moved, ok := correlate.Recheck(correlate.Round{Edges: edges, Alarms: []correlate.Alarm{grouped, sw}, Raised: []string{"d"}})["d"]
		if ok != (c.want == "") || moved != "" {
			t.Errorf("opened %d s before and grouped: the recheck moves it (%v) to %q, want it freed only when it opened first", c.before, ok, moved)
		}
	}
}

// In a chain the time is compared with the root an alarm would name. The
// display opened 8 minutes before the PDU, with a switch noticed in between:
// it may not name the PDU, and once the switch does, it may not name the
// switch, which is no root. So it stands alone.
func TestAChainComparesTheTimeWithTheRootItWouldName(t *testing.T) {
	t.Parallel()
	edges := []correlate.Edge{edge("display", "switch", "network"), edge("switch", "pdu", "ac_power")}
	display, sw, pdu := outage("d", "display", 0), outage("s", "switch", minutes(4)), outage("p", "pdu", minutes(8))
	display.Root = "s"
	d := correlate.Decide(correlate.Round{Edges: edges, Alarms: []correlate.Alarm{display, sw, pdu}, Raised: []string{"p"}, Adopt: []string{"d", "s"}, Adopting: true})
	if d.Adopted["s"] != "p" {
		t.Errorf("the switch is under %q, want the PDU", d.Adopted["s"])
	}
	if root, ok := d.Adopted["d"]; !ok || root != "" {
		t.Errorf("the display moves (%v) to %q, want it left with no root", ok, root)
	}
	// Noticed two minutes apart, all three are one group.
	display, sw, pdu = outage("d", "display", 0), outage("s", "switch", minutes(2)), outage("p", "pdu", minutes(4))
	display.Root = "s"
	d = correlate.Decide(correlate.Round{Edges: edges, Alarms: []correlate.Alarm{display, sw, pdu}, Raised: []string{"p"}, Adopt: []string{"d", "s"}, Adopting: true})
	if d.Adopted["s"] != "p" || d.Adopted["d"] != "p" {
		t.Errorf("adopted %v, want the switch and the display under the PDU", d.Adopted)
	}
	// The switch noticed last, long after the display: the display is under
	// the older PDU outage, not left out because the switch opened late.
	display, sw, pdu = outage("d", "display", minutes(1)), outage("s", "switch", minutes(10)), outage("p", "pdu", 0)
	if got, _ := correlate.Root(display, edges, []correlate.Alarm{display, sw, pdu}); got != "p" {
		t.Errorf("root %q, want the PDU, past the switch that opened late", got)
	}
}

// A root that cleared and opened again is a new outage. What has been open
// since the first one opened long before the second, so it is not under it.
func TestAnOldAlarmIsNotCausedByAnOutageThatOpensAgain(t *testing.T) {
	t.Parallel()
	edges := []correlate.Edge{edge("display", "switch", "network")}
	old, again := outage("d", "display", 0), outage("s2", "switch", minutes(30))
	old.Named, old.NamedOn = "s1", "switch" // the first outage, cleared
	d := correlate.Decide(correlate.Round{Edges: edges, Alarms: []correlate.Alarm{old, again}, Raised: []string{"s2"}, Adopt: []string{"d"}, Adopting: true})
	if len(d.Adopted) != 0 {
		t.Errorf("adopted %v, want nothing: the cleared root's end decides what becomes of it", d.Adopted)
	}
}

// Over random fleets no alarm names a root that opened more than five minutes
// after it, or a root that names one itself.
func TestNoAlarmNamesARootThatOpenedLongAfterIt(t *testing.T) {
	t.Parallel()
	kinds := []string{"network", "ac_power", "host", "video"}
	keys := []string{correlate.ReachableKey, correlate.ReachableKey, correlate.SignalKey}
	grouped, alone := 0, 0
	for seed := range int64(4000) {
		rng := rand.New(rand.NewSource(seed))
		n := 3 + rng.Intn(4)
		o := &opener{}
		// A tree with a few extra links, no loops.
		for i := 1; i < n; i++ {
			for j := range i {
				if j == i-1 || rng.Intn(4) == 0 {
					o.edges = append(o.edges, edge(fmt.Sprintf("c%d", i), fmt.Sprintf("c%d", j), kinds[rng.Intn(len(kinds))]))
				}
			}
		}
		now := 0
		for k, i := range rng.Perm(n) {
			now += rng.Intn(minutes(4))
			a := outage(fmt.Sprintf("a%02d", k), fmt.Sprintf("c%d", i), now)
			a.Key = keys[rng.Intn(len(keys))]
			o.open(a)
		}
		byID := map[string]correlate.Alarm{}
		for _, a := range o.alarms {
			byID[a.ID] = a
		}
		for _, a := range o.alarms {
			if a.Root == "" {
				alone++
				continue
			}
			grouped++
			if r := byID[a.Root]; a.Since.Add(correlate.NoticeGap).Before(r.Since) {
				t.Fatalf("seed %d: %s opened at %v names %s, opened at %v", seed, a.ID, a.Since, r.ID, r.Since)
			} else if r.Root != "" {
				t.Fatalf("seed %d, edges %v: %s names %s, which names %s: not one root", seed, o.edges, a.ID, r.ID, r.Root)
			}
		}
	}
	if grouped < 1000 || alone < 1000 {
		t.Errorf("%d grouped and %d alone: the fleets prove too little", grouped, alone)
	}
}

// The docs table is the committed copy of the causes. `make gen` writes it.
func TestDocsCausesAreCurrent(t *testing.T) {
	t.Parallel()
	want, err := correlate.FactsJSON()
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile("../../docs/src/generated/causes.json")
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Error("docs/src/generated/causes.json is stale: run make gen")
	}
}
