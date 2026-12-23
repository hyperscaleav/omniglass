package storage_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// What a person reads of a match (#3760): why a record is unmatched, what the
// service says the thing is, and whether a link still matches.

// unmatched reads one of a service's unmatched records as a caller with these
// scopes does.
func (r *matchRig) unmatched(service, value string, components, systems scope.Set) storage.UnmatchedRecord {
	r.t.Helper()
	us, err := r.gw.ListUnmatchedRecords(r.ctx, r.ids[service], components, systems)
	r.must(err)
	for _, u := range us {
		if u.Value == value {
			return u
		}
	}
	r.t.Fatalf("%s is not unmatched on %s", value, service)
	return storage.UnmatchedRecord{}
}

// factsOf is a finding as a line to compare: its outcome, what was looked up,
// which other records have it, and whether it waits or was rejected.
func factsOf(m *storage.MatchFinding) string {
	if m == nil {
		return ""
	}
	out := strings.TrimSpace(m.Outcome + ": " + strings.TrimSpace(m.MatchedOn.Field+" "+m.MatchedOn.Value))
	if m.AlsoOnCount > 0 {
		out += fmt.Sprintf("; also on %s of %d", strings.Join(m.AlsoOn, ", "), m.AlsoOnCount)
	}
	if m.Waiting {
		out += "; waiting"
	}
	if m.Rejected {
		out += "; rejected"
	}
	return out
}

func (r *matchRig) wantMatch(when, service, value, want string) {
	r.t.Helper()
	if got := factsOf(r.unmatched(service, value, all, all).Match); got != want {
		r.t.Errorf("%s: the match is\n %q, want\n %q", when, got, want)
	}
}

// Each record still unmatched says what was looked up and what came of it.
func TestAnUnmatchedRecordSaysWhatTheMatchFound(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.location("north", "")
	r.at("cloud", "platform", "")
	r.at("north-cloud", "platform", "north")
	r.at("twin-1", "", "")
	r.at("twin-2", "", "")
	r.says("twin-1", "serial-number", "SN2")
	r.says("twin-2", "serial-number", "SN2")
	r.at("torn", "", "")
	r.says("torn", "serial-number", "SN3")
	r.typed("torn", "serial-number", "SN3-typed")
	r.at("once", "", "")
	r.says("once", "serial-number", "SN4")

	r.hears("cloud", "ucc-device-id", "early", "serial-number=SN1")
	r.wantMatch("before the first pass", "cloud", "early", "")
	r.hears("cloud", "ucc-device-id", "several", "serial-number=SN2")
	r.hears("cloud", "ucc-device-id", "disagrees", "serial-number=SN3")
	r.hears("cloud", "ucc-device-id", "unlinked", "serial-number=SN4")
	r.hears("cloud", "ucc-device-id", "bare", "manufacturer=Acme")
	r.hears("cloud", "ucc-room-id", "room-9")
	r.hears("north-cloud", "ucc-device-id", "far", "serial-number=SN2")
	r.matchAndApprove()
	r.must(r.gw.EndRelationship(r.ctx, "", r.relationship("manages_relationship", "cloud", "unlinked"), storage.RelationshipScopes{
		ComponentRead: all, ComponentUpdate: all, SystemRead: all, SystemUpdate: all}))
	r.hears("cloud", "ucc-device-id", "unlinked", "serial-number=SN4")
	r.matchAndApprove()

	r.wantMatch("none", "cloud", "early", "none: Serial number SN1")
	r.wantMatch("two", "cloud", "several", "several: Serial number SN2; waiting")
	r.wantMatch("a component with two", "cloud", "disagrees", "disagrees: Serial number SN3")
	r.wantMatch("ended by a person", "cloud", "unlinked", "unlinked: Serial number SN4")
	r.wantMatch("nothing to compare", "cloud", "bare", "no_field: Serial number or MAC address")
	r.wantMatch("a room nothing is in", "cloud", "room-9", "none: UCC room id room-9")
	r.wantMatch("a service at a location", "north-cloud", "far", "none: Serial number SN2")

	u := r.unmatched("cloud", "several", all, all)
	if u.Match.Outcome != storage.MatchSeveral || u.Match.Found != 2 || !strings.Contains(u.Match.Line, "serial-number") {
		t.Errorf("several reads %+v", *u.Match)
	}
}

// What the service says the thing is comes with it, make and model first, so a
// person can tell which thing it is without its ID.
func TestAnUnmatchedRecordSaysWhatItIs(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("cloud", "platform", "")
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1", "manufacturer=Acme")
	r.hears("cloud", "ucc-room-id", "room-9")
	var got []string
	for _, s := range r.unmatched("cloud", "d1", all, all).Says {
		got = append(got, s.Key+"/"+s.Label+"/"+s.Value)
	}
	if strings.Join(got, " ") != "manufacturer/Manufacturer/Acme serial-number/Serial number/SN1" {
		t.Errorf("it says %q", got)
	}
	if s := r.unmatched("cloud", "room-9", all, all).Says; len(s) != 0 {
		t.Errorf("its ID is said twice: %+v", s)
	}
}

// Only the components the caller may view are named. The rest are counted.
func TestACandidateOutsideTheCallersReadIsCountedNotNamed(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("cloud", "platform", "")
	for _, c := range []string{"seen", "unseen"} {
		r.at(c, "", "")
		r.says(c, "serial-number", "SN1")
	}
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	r.matchAndApprove()
	m := r.unmatched("cloud", "d1", scope.Set{IDs: []string{r.ids["cloud"], r.ids["seen"]}}, scope.Set{}).Match
	if m.Found != 2 || len(m.Candidates) != 1 || m.Candidates[0].Name != "seen" {
		t.Errorf("a caller who may view one of two reads %+v", *m)
	}
}

// A driver with no match lines gives no reason, since nothing was tried.
func TestAServiceWhoseDriverMatchesNothingGivesNoReason(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("plain", "", "")
	r.hears("plain", "ucc-device-id", "d1", "manufacturer=Acme")
	r.matchAndApprove()
	if m := r.unmatched("plain", "d1", all, all).Match; m != nil {
		t.Errorf("it says %+v", *m)
	}
}

func (r *matchRig) relationshipOf(component, value string, sc storage.RelationshipScopes) storage.Relationship {
	r.t.Helper()
	l, err := r.gw.ListComponentRelationships(r.ctx, r.ids[component], "", sc)
	r.must(err)
	for _, x := range l.Relationships {
		if x.Value == value {
			return x
		}
	}
	r.t.Fatalf("%s has no relationship on %s", component, value)
	return storage.Relationship{}
}

// A link an older match made says by which line, and says so when the match no
// longer holds. Nothing moves or ends it.
func TestALinkSaysWhenItsMatchNoLongerHolds(t *testing.T) {
	t.Parallel()
	full := storage.RelationshipScopes{ComponentRead: all, ComponentUpdate: all, SystemRead: all, SystemUpdate: all}
	r := newMatchRig(t)
	r.at("cloud", "platform", "")
	r.at("codec-1", "", "")
	r.at("codec-2", "", "")
	r.at("typed", "", "")
	r.says("codec-1", "serial-number", "SN1")
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	_, err := r.gw.CreateRelationship(r.ctx, "", storage.RelationshipSpec{Type: "manages", Upstream: "cloud", UpstreamKind: "component",
		Downstream: "typed", DownstreamKind: "component", Key: "ucc-device-id", Value: "d2", By: "hand"}, full)
	r.must(err)
	r.hears("cloud", "ucc-device-id", "d2", "serial-number=SN2")
	r.matchAndApprove()
	r.olderMatch("cloud", "d1")

	m := r.relationshipOf("cloud", "d1", full).Match
	if m == nil || m.DiffersFromLink || m.Waiting || m.MatchedOn != (storage.LookedUp{Field: "Serial number", Value: "SN1"}) || !strings.Contains(m.Line, "serial-number") {
		t.Fatalf("a link that matches reads %+v", m)
	}
	if m := r.relationshipOf("cloud", "d2", full).Match; m != nil {
		t.Errorf("a link made by hand that nothing matches reads %+v", *m)
	}

	// The unit is swapped: its serial number is now another component's.
	r.says("codec-1", "serial-number", "SN9")
	r.matchAndApprove()
	r.wantLink("after it changed", "cloud", "d1", "codec-1 by match")
	m = r.relationshipOf("codec-1", "d1", full).Match
	if m == nil || !m.DiffersFromLink || factsOf(m) != "none: Serial number SN1" {
		t.Errorf("a link whose match is gone reads %+v", m)
	}
	r.says("codec-2", "serial-number", "SN1")
	r.says("codec-2", "mac-address", "02:00:00:00:00:02")
	r.matchAndApprove()
	m = r.relationshipOf("codec-1", "d1", full).Match
	if m == nil || !m.DiffersFromLink || factsOf(m) != "matched: Serial number SN1; waiting" || len(m.Candidates) != 1 || m.Candidates[0].Name != "codec-2" {
		t.Errorf("a link whose match moved reads %+v", m)
	}
	// Someone who may not view the other component is told there is one.
	only := storage.RelationshipScopes{ComponentRead: scope.Set{IDs: []string{r.ids["cloud"], r.ids["codec-1"]}}}
	if m = r.relationshipOf("codec-1", "d1", only).Match; m == nil || len(m.Candidates) != 0 {
		t.Errorf("it names what the caller may not view: %+v", m)
	}

	// A link made by hand says it when the match finds another component.
	r.says("codec-2", "serial-number", "SN2")
	r.matchAndApprove()
	if m := r.relationshipOf("cloud", "d2", full).Match; m == nil || !m.DiffersFromLink || len(m.Candidates) != 1 {
		t.Errorf("a link made by hand reads %+v", m)
	}
}

// Of many records that say one value, each names the first few of the others and
// counts them all, whether a link or the match put them on the thing.
func TestARecordNamesTheOthersThatHaveItsValue(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("cloud", "platform", "")
	r.at("codec-1", "", "")
	r.says("codec-1", "serial-number", "SN1")
	for i := range 8 {
		r.hears("cloud", "ucc-device-id", fmt.Sprintf("d%d", i), "serial-number=SN1")
	}
	r.match()
	r.wantMatch("one of eight", "cloud", "d3", "shared: Serial number SN1; also on d0, d1, d2, d4, d5 of 7")
	r.wantMatch("the last of eight", "cloud", "d7", "shared: Serial number SN1; also on d0, d1, d2, d3, d4 of 7")
}
