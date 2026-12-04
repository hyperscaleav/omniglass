package correlate_test

import (
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/correlate"
)

var t0 = time.Date(2026, 12, 3, 14, 2, 0, 0, time.UTC)

func at(s int) time.Time { return t0.Add(time.Duration(s) * time.Second) }

func edge(dep, up, kind string) correlate.Edge {
	return correlate.Edge{Dependent: dep, Upstream: up, Kind: kind}
}

func outage(id, comp string, since int) correlate.Alarm {
	return correlate.Alarm{ID: id, Component: comp, Since: at(since), Outage: true}
}

func rootOf(t *testing.T, comp string, edges []correlate.Edge, alarms []correlate.Alarm) string {
	t.Helper()
	r, _ := correlate.Root(comp, edges, alarms)
	return r
}

// A switch in outage roots every component reached through it, and the
// component itself is no root of its own alarm.
func TestRootIsTheUpstreamInOutage(t *testing.T) {
	t.Parallel()
	edges := []correlate.Edge{edge("decoder", "switch", "path"), edge("speaker", "amp", "signal")}
	alarms := []correlate.Alarm{outage("sw-down", "switch", 0)}
	if got := rootOf(t, "decoder", edges, alarms); got != "sw-down" {
		t.Errorf("decoder root = %q, want sw-down", got)
	}
	if got := rootOf(t, "speaker", edges, alarms); got != "" {
		t.Errorf("speaker root = %q, want none: its amplifier is fine", got)
	}
	if got := rootOf(t, "switch", edges, alarms); got != "" {
		t.Errorf("switch root = %q, want none: its own alarm explains nothing of itself", got)
	}
}

// Every kind correlates, transitively: a speaker on an amplifier powered
// from a PDU whose feed is down.
func TestRootFollowsEveryKindTransitively(t *testing.T) {
	t.Parallel()
	edges := []correlate.Edge{edge("speaker", "amp", "signal"), edge("amp", "pdu", "power"), edge("panel", "codec", "host")}
	alarms := []correlate.Alarm{outage("pdu-down", "pdu", 0), outage("codec-down", "codec", 5)}
	if got := rootOf(t, "speaker", edges, alarms); got != "pdu-down" {
		t.Errorf("speaker root = %q, want pdu-down two hops up", got)
	}
	if got := rootOf(t, "panel", edges, alarms); got != "codec-down" {
		t.Errorf("panel root = %q, want codec-down by host", got)
	}
}

// The nearest upstream in outage roots it; at one distance the earliest
// outage wins, then the smaller id.
func TestRootIsTheNearestThenTheEarliest(t *testing.T) {
	t.Parallel()
	edges := []correlate.Edge{
		edge("decoder", "edge-sw", "path"), edge("edge-sw", "core-sw", "path"),
		edge("decoder", "server", "signal"),
	}
	alarms := []correlate.Alarm{outage("core", "core-sw", 0), outage("server", "server", 30)}
	if got := rootOf(t, "decoder", edges, alarms); got != "server" {
		t.Errorf("root = %q, want server: one hop beats two", got)
	}
	alarms = append(alarms, outage("edge", "edge-sw", 20))
	if got := rootOf(t, "decoder", edges, alarms); got != "edge" {
		t.Errorf("root = %q, want edge: at one hop the earlier outage", got)
	}
	alarms = []correlate.Alarm{outage("b", "edge-sw", 10), outage("a", "server", 10)}
	if got := rootOf(t, "decoder", edges, alarms); got != "a" {
		t.Errorf("root = %q, want a: a tie in time goes to the smaller id", got)
	}
}

// A consequential upstream passes its own root on, so a chain names one root
// (ADR-1652 point 5's rule for the hold); a promoted alarm is a root.
func TestRootOfAConsequentialUpstreamIsItsRoot(t *testing.T) {
	t.Parallel()
	edges := []correlate.Edge{edge("decoder", "edge-sw", "path"), edge("edge-sw", "core-sw", "path")}
	edgeAlarm := outage("edge", "edge-sw", 5)
	edgeAlarm.Root = "core"
	alarms := []correlate.Alarm{edgeAlarm}
	if got := rootOf(t, "decoder", edges, alarms); got != "core" {
		t.Errorf("root = %q, want core, the edge switch's own root", got)
	}
}

// Only an outage explains: a degraded upstream roots nothing. A port alarm
// (an alarm on the upstream whose instance is the edge's port) roots the
// component plugged into that port, and no other.
func TestOnlyAnOutageOrTheEdgesPortExplains(t *testing.T) {
	t.Parallel()
	edges := []correlate.Edge{
		{Dependent: "cam-1", Upstream: "switch", Kind: "path", Port: "ge2"},
		{Dependent: "cam-2", Upstream: "switch", Kind: "path", Port: "ge3"},
	}
	alarms := []correlate.Alarm{
		{ID: "warm", Component: "switch", Since: at(0)},
		{ID: "ge2-down", Component: "switch", Instance: "ge2", Since: at(1)},
	}
	if got := rootOf(t, "cam-1", edges, alarms); got != "ge2-down" {
		t.Errorf("cam-1 root = %q, want ge2-down, its own port", got)
	}
	if got := rootOf(t, "cam-2", edges, alarms); got != "" {
		t.Errorf("cam-2 root = %q, want none: neither its port nor its switch is down", got)
	}
	// A port alarm at a level that takes its component out (an operator's
	// own port rule raised at High) still explains its port alone.
	loud := []correlate.Alarm{{ID: "ge2-loud", Component: "switch", Instance: "ge2", Since: at(1), Outage: true}}
	if got := rootOf(t, "cam-1", edges, loud); got != "ge2-loud" {
		t.Errorf("cam-1 root = %q, want ge2-loud", got)
	}
	if got := rootOf(t, "cam-2", edges, loud); got != "" {
		t.Errorf("cam-2 root = %q, want none: an outage-level alarm about ge2 says nothing of ge3", got)
	}
}

// A cycle terminates, and never roots a component in its own outage.
func TestRootIsCycleSafe(t *testing.T) {
	t.Parallel()
	edges := []correlate.Edge{edge("a", "b", "host"), edge("b", "c", "path"), edge("c", "a", "signal")}
	alarms := []correlate.Alarm{outage("a-down", "a", 0)}
	if got := rootOf(t, "a", edges, alarms); got != "" {
		t.Errorf("a root = %q, want none: the cycle leads back to itself", got)
	}
	if got := rootOf(t, "b", edges, alarms); got != "a-down" {
		t.Errorf("b root = %q, want a-down through the cycle", got)
	}
	// A consequential alarm whose root is on the component being judged
	// passes nothing back to it.
	loop := outage("c-down", "c", 1)
	loop.Root = "b-own"
	if got := rootOf(t, "b", edges, []correlate.Alarm{loop, {ID: "b-own", Component: "b", Since: at(0), Outage: true}}); got != "" {
		t.Errorf("b root = %q, want none: c's root is b's own alarm", got)
	}
}
