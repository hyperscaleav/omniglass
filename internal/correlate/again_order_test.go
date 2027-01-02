package correlate_test

import (
	"testing"

	"github.com/hyperscaleav/omniglass/internal/correlate"
)

// A check run again decides alarms in the order they opened, as if each later
// one were not open yet: in a loop of a host and a network link, the older
// outage stays the root, however the ids sort and whatever order they are given.
func TestAgainKeepsTheOlderOutageTheRootAcrossALoop(t *testing.T) {
	t.Parallel()
	edges := []correlate.Edge{
		{Dependent: "switch", Upstream: "pdu", Protocol: "host"},
		{Dependent: "pdu", Upstream: "switch", Protocol: "network"},
	}
	for _, ids := range [][2]string{{"a1", "a2"}, {"a2", "a1"}} {
		older, newer := outage(ids[0], "pdu", 0), outage(ids[1], "switch", 60)
		for _, raised := range [][]string{{older.ID, newer.ID}, {newer.ID, older.ID}} {
			got := correlate.Again(correlate.Round{Rules: shipped, Edges: edges, Alarms: []correlate.Alarm{older, newer}, Raised: raised})
			if got[newer.ID].Root != older.ID || got[older.ID].Root != "" {
				t.Errorf("ids %v given %v: %+v, want the newer under the older and the older a root", ids, raised, got)
			}
		}
	}
}

// An alarm that opened before its cause still goes under it.
func TestAgainPutsAnOlderAlarmUnderALaterCause(t *testing.T) {
	t.Parallel()
	tv, pdu := outage("a1", "tv", 0), outage("a2", "pdu", 60)
	got := correlate.Again(correlate.Round{Rules: shipped, Alarms: []correlate.Alarm{tv, pdu}, Raised: []string{tv.ID, pdu.ID},
		Edges: []correlate.Edge{{Dependent: "tv", Upstream: "pdu", Protocol: "ac_power"}}})
	if got[tv.ID].Root != pdu.ID {
		t.Errorf("%+v, want the TV under the PDU", got)
	}
}

// The same loop where the newer outage already has an alarm under it: the
// older one stays the root, and what was under the newer goes with it.
func TestAgainKeepsTheOlderOutageTheRootOfANewerOneThatHasAlarmsUnderIt(t *testing.T) {
	t.Parallel()
	pdu, sw, phone := outage("a1", "pdu", 0), outage("a2", "switch", 60), outage("a3", "phone", 90)
	phone.Root, phone.Cause = sw.ID, correlate.Cause{Alarm: sw.ID, Rule: "r-upstream-network-lost", Via: "phone", Protocol: "network"}
	got := correlate.Again(correlate.Round{Rules: shipped, Alarms: []correlate.Alarm{pdu, sw, phone}, Raised: []string{pdu.ID, sw.ID, phone.ID}, Edges: []correlate.Edge{
		{Dependent: "switch", Upstream: "pdu", Protocol: "host"},
		{Dependent: "pdu", Upstream: "switch", Protocol: "network"},
		{Dependent: "phone", Upstream: "switch", Protocol: "network"},
	}})
	if got[pdu.ID].Root != "" || got[sw.ID].Root != pdu.ID || got[phone.ID].Root != pdu.ID {
		t.Errorf("%+v, want the switch and the phone under the PDU, and the PDU a root", got)
	}
}
