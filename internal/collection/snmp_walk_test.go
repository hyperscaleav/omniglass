package collection_test

import (
	"context"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/hyperscaleav/omniglass/sim"
	"github.com/hyperscaleav/omniglass/sim/surface"
	"github.com/hyperscaleav/omniglass/sim/surface/snmp"
)

// The real SNMP walker against the simulator's agent over a real UDP socket
// (#2853, the capability carve-out): GETBULK to the end of each column's
// subtree, bounded by the row cap and the poll's timeout, every datagram on
// the outpost's request tally. A refused community is the get's terminal
// refusal, and a silent agent a named timeout, never an empty table.

const (
	walkNameCol   = "1.3.6.1.4.1.55555.1.2.1.2"
	walkSpeedCol  = "1.3.6.1.4.1.55555.1.2.1.3"
	walkCommunity = "lab-ro"
)

// fanAgent is a simulated agent serving a fan table whose rows the test sets.
type fanAgent struct {
	dev  *sim.Component
	mu   sync.Mutex
	rows []string
}

func (a *fanAgent) set(rows ...string) { a.mu.Lock(); a.rows = rows; a.mu.Unlock() }

func newFanAgent(t *testing.T, rows ...string) *fanAgent {
	t.Helper()
	a := &fanAgent{rows: rows}
	a.dev = sim.NewComponent("fans", "fan-host", net.ParseIP("127.0.0.1"), "p", 1, map[string]any{})
	a.dev.SetSNMPRefusedCommunity("revoked")
	a.dev.AttachSubtrees(snmp.Table{
		Path: "status.fans",
		Rows: func() []string { a.mu.Lock(); defer a.mu.Unlock(); return slices.Clone(a.rows) },
		Columns: []snmp.Column{
			{OID: walkNameCol, Kind: surface.KindOctetString, Get: func(i string) any { return "fan-" + i }},
			{OID: walkSpeedCol, Kind: surface.KindGauge32, Get: func(i string) any { n, _ := strconv.Atoi(i); return uint(1000 + n) }},
		},
	}.Subtree())
	if err := a.dev.StartSNMP(0, walkCommunity); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.dev.StopSNMP)
	return a
}

func TestTheSNMPWalkerReadsEachColumnToTheEndOfItsSubtree(t *testing.T) {
	if testing.Short() {
		t.Skip("real-socket integration test")
	}
	a := newFanAgent(t, "1", "2", "3")
	tally := collection.NewRequestTally()
	g := collection.NewTalliedSNMPGetter(tally)
	w := driver.Walk{Columns: []string{walkNameCol, "." + walkSpeedCol}, MaxRepetitions: 2}
	got, err := g.Walk(context.Background(), a.dev.SNMPAddr().String(), walkCommunity, w, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if got.Capped != 0 || len(got.Columns[walkNameCol]) != 3 || got.Columns[walkNameCol]["2"] != "fan-2" || got.Columns[walkSpeedCol]["3"] != "1003" {
		t.Fatalf("walked %+v, want three rows of each column", got)
	}
	// Three rows at two repetitions a GETBULK: two requests a column, the
	// second answering the last row and the first OID past the column.
	c := tally.Counters(collection.TallySNMP)
	if c.Sent != 4 || c.Answered != 4 || c.InFlight != 0 {
		t.Fatalf("the walk tallied %+v, want four answered requests", c)
	}
	if seen := simObservedEventually(t, a.dev, "snmp", func(o sim.ObservationCounters) bool { return o.Settled() == 4 }); seen.Answered != 4 {
		t.Fatalf("the agent observed %+v, want the four requests the tally counted", seen)
	}

	a.set("1", "3", "4", "5")
	got, err = g.Walk(context.Background(), a.dev.SNMPAddr().String(), walkCommunity, w, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, gone := got.Columns[walkNameCol]["2"]; gone || got.Columns[walkNameCol]["5"] != "fan-5" || len(got.Columns[walkSpeedCol]) != 4 {
		t.Fatalf("after row 2 left and rows 4 and 5 joined, walked %+v", got)
	}
	a.set()
	got, err = g.Walk(context.Background(), a.dev.SNMPAddr().String(), walkCommunity, w, 2*time.Second)
	if err != nil || got.Capped != 0 || len(got.Columns[walkNameCol]) != 0 {
		t.Fatalf("an empty table walked %+v, %v; want a complete read of no rows", got, err)
	}
}

func TestTheSNMPWalkerStopsAtItsRowCap(t *testing.T) {
	if testing.Short() {
		t.Skip("real-socket integration test")
	}
	a := newFanAgent(t, "1", "2", "3", "4", "5")
	w := driver.Walk{Columns: []string{walkNameCol, walkSpeedCol}, MaxRows: 3}
	got, err := collection.NewSNMPGetter().Walk(context.Background(), a.dev.SNMPAddr().String(), walkCommunity, w, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if got.Capped != 3 || got.CappedColumn != walkNameCol || len(got.Columns[walkNameCol]) != 3 || got.Columns[walkNameCol]["3"] != "fan-3" {
		t.Fatalf("a five-row table under a cap of three walked %+v", got)
	}
}

func TestASilentOrRefusingAgentIsANamedFaultNotAnEmptyTable(t *testing.T) {
	if testing.Short() {
		t.Skip("real-socket integration test")
	}
	a := newFanAgent(t, "1", "2", "3")
	w := driver.Walk{Columns: []string{walkNameCol}}
	g := collection.NewSNMPGetter()
	start := time.Now()
	got, err := g.Walk(context.Background(), a.dev.SNMPAddr().String(), "public", w, 300*time.Millisecond)
	if err == nil || got != nil {
		t.Fatalf("a silent agent walked %+v, %v; want a fault", got, err)
	}
	if !strings.Contains(err.Error(), "walk of "+walkNameCol) || !strings.Contains(err.Error(), "timed out after 300ms") {
		t.Fatalf("a silent agent = %v, want a timeout naming the column and the budget", err)
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("the walk took %v, past its timeout", took)
	}
	_, err = g.Walk(context.Background(), a.dev.SNMPAddr().String(), "revoked", w, time.Second)
	if terr, ok := collection.AsTerminal(err); !ok || terr.Class != driver.ClassAuth {
		t.Fatalf("a refused community = %v, want the get's terminal auth refusal", err)
	}
}
