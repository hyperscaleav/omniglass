package storage_test

import (
	"testing"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// Purging a link moves a record's values off the component, and linking the
// record again brings them back. The rules look at them again only when the
// component is also told when each property was last reported, so that has to
// go to the record and come back with the values (#4257). Each test lets the
// background work after the purge finish first, which is what made the alarm
// stay shut every time.

// relinkRig is a startRig with a rule on the state, which raises on "off" and
// clears on "on", and one on the number, both bound to the components given.
func relinkRig(t *testing.T, components ...string) *startRig {
	t.Helper()
	r := newStartRig(t)
	clear := exprCriteria(`value == "on"`)
	_, err := r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: "off", SampleKey: "power-state", Fire: exprCriteria(`value == "off"`),
		Clear: &clear, Severity: "high", FireEventType: "rule-fired", ClearEventType: "rule-fired"}, all)
	r.must(err)
	_, err = r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: "many", SampleKey: "participant-count", Fire: exprCriteria(`value > 50`),
		Severity: "high", FireEventType: "rule-fired"}, all)
	r.must(err)
	bindComponents(t, r.gw, "off", components...)
	bindComponents(t, r.gw, "many", components...)
	return r
}

// linkedThenTakenBack links d1 to codec-1, has it report, then ends the link,
// and purges it when asked to.
func (r *startRig) linkedThenTakenBack(state string, purge bool, open string) {
	r.t.Helper()
	first := r.hand("d1", "codec-1")
	r.sends("cloud", sent{"d1", state, 90, r.hour(0)})
	r.looks()
	if got := r.open("codec-1"); got != open {
		r.t.Fatalf("linked: open alarms %q, want %q", got, open)
	}
	r.end("d1", "codec-1")
	r.looks()
	if purge {
		r.must(r.gw.PurgeRelationship(r.ctx, "", first.ID, allRelScopes()))
		r.looks()
	}
	if got := r.open("codec-1"); got != "" {
		r.t.Fatalf("taken back: open alarms %q, want none", got)
	}
}

// stamped is how many properties a component holds a time for from a service.
func (r *startRig) stamped(component string) int {
	r.t.Helper()
	return r.count(`select count(*) from property_observed where component_id = $1 and observer <> ''`, r.ids[component])
}

func TestARecordLinkedAgainAfterAPurgeRaisesItsAlarms(t *testing.T) {
	t.Parallel()
	r := relinkRig(t, "codec-1")
	r.linkedThenTakenBack("off", true, "many off")
	r.hand("d1", "codec-1")
	r.looks()
	if got := r.open("codec-1"); got != "many off" {
		t.Errorf("linked again: open alarms %q, want many off", got)
	}
	if n := r.stamped("codec-1"); n != 1 {
		t.Errorf("linked again: %d properties have a time last reported, want 1", n)
	}
	// The same value again changes nothing, and a good one closes the alarm.
	r.day(1)
	r.sends("cloud", sent{"d1", "off", 90, r.hour(1)})
	r.looks()
	if got := r.open("codec-1"); got != "many off" {
		t.Errorf("reported once more: open alarms %q, want many off", got)
	}
	r.day(2)
	r.sends("cloud", sent{"d1", "on", 90, r.hour(2)})
	r.looks()
	if got := r.open("codec-1"); got != "many" {
		t.Errorf("a good state: open alarms %q, want many alone", got)
	}
}

// The right component, linked after the wrong one was purged, gets the same.
func TestARecordLinkedElsewhereAfterAPurgeRaisesThere(t *testing.T) {
	t.Parallel()
	r := relinkRig(t, "codec-1", "codec-2")
	r.linkedThenTakenBack("off", true, "many off")
	r.hand("d1", "codec-2")
	r.looks()
	if got := r.open("codec-2"); got != "many off" {
		t.Errorf("open alarms %q on codec-2, want many off", got)
	}
	r.nothingHeld("codec-1", "linked elsewhere")
}

func TestAGoodStateLinkedAgainRaisesNothing(t *testing.T) {
	t.Parallel()
	r := relinkRig(t, "codec-1")
	r.linkedThenTakenBack("on", true, "many")
	r.hand("d1", "codec-1")
	r.looks()
	if got := r.open("codec-1"); got != "many" {
		t.Errorf("linked again: open alarms %q, want many alone", got)
	}
}

func TestARecordLinkedAgainAfterItsLinkEndedRaisesItsAlarms(t *testing.T) {
	t.Parallel()
	r := relinkRig(t, "codec-1")
	r.linkedThenTakenBack("off", false, "many off")
	r.hand("d1", "codec-1")
	// What the record said before the end stays in the ended link's time, so
	// the alarm comes with its next report.
	r.day(1)
	r.sends("cloud", sent{"d1", "off", 90, r.hour(1)})
	r.looks()
	if got := r.open("codec-1"); got != "many off" {
		t.Errorf("linked again: open alarms %q, want many off", got)
	}
}
