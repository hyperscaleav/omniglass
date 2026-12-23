package storage_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A match proposes and a person links (#3889). A record's first match waits in
// Approvals for someone who may update its service.

// However often the match runs, a first match links nothing. It waits in
// Approvals, saying what matched, and the service's unmatched records say so
// too. An approval links it, by a person, with its audit rows.
func TestAFirstMatchWaitsForApproval(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("cloud", "platform", "")
	r.at("codec-1", "", "")
	r.says("codec-1", "serial-number", "SN4")
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN4")
	if res := r.match(); res.Proposed != 1 {
		t.Errorf("the pass says %d first matches wait, want one", res.Proposed)
	}
	r.match()
	r.wantLink("before anyone approved", "cloud", "d1", "")
	r.wantFound("before anyone approved", "cloud", "d1", storage.MatchMatched, 1)
	r.wantReason("before anyone approved", "cloud", "d1", "One component has serial number SN4")

	a := r.only("before anyone approved")
	if a.Kind != storage.ApprovalFirstMatch || a.Subject.Name != "d1" || a.Current != nil || a.CurrentHidden || a.Found != 1 {
		t.Fatalf("the item is %+v, want a first match on d1 with no link today", a)
	}
	if got := choiceNames(a); !slices.Equal(got, []string{"codec-1"}) {
		t.Errorf("it links to %v, want codec-1", got)
	}
	if !on(a, "Serial number", "SN4") {
		t.Errorf("it matched on %+v, want the serial number SN4", a.MatchedOn)
	}
	if a.Permission != "component:update" || !a.CanApprove {
		t.Errorf("it needs %q (may approve: %v)", a.Permission, a.CanApprove)
	}
	for kind, want := range map[string]int{storage.ApprovalFirstMatch: 1, storage.ApprovalLinkMove: 0} {
		if n := len(r.approvals(storage.ApprovalFilter{Kind: kind}, allApprovalScopes())); n != want {
			t.Errorf("the kind filter lists %d of %s, want %d", n, kind, want)
		}
	}

	if res := r.approve(a.ID, ""); res.Err != nil {
		t.Fatalf("approve: %v", res.Err)
	}
	r.wantLink("approved", "cloud", "d1", "codec-1 by proposal")
	if r.audits("approve", "approval") != 1 || r.audits("create", "relationship") != 1 {
		t.Errorf("audit rows: approve %d, create %d, want one each", r.audits("approve", "approval"), r.audits("create", "relationship"))
	}
	r.none("approved")
	r.match()
	r.none("the match ran again")
	r.wantLink("the match ran again", "cloud", "d1", "codec-1 by proposal")
}

// A system matched through the components in it waits too, and the reason says
// whose value it is.
func TestAFirstMatchToASystemSaysWhatMatched(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("cloud", "platform", "")
	r.at("codec-1", "", "")
	r.at("panel-1", "", "")
	r.at("bar-1", "", "")
	r.system("boardroom", "", "codec-1", "panel-1", "bar-1")
	r.says("codec-1", "ucc-room-id", "room-9")
	r.says("panel-1", "ucc-room-id", "room-9")
	r.hears("cloud", "ucc-room-id", "room-9")
	r.match()
	a := r.only("one system fits")
	if !on(a, "UCC room id", "room-9", "codec-1", "panel-1") {
		t.Errorf("it matched on %+v, want the room id room-9 on codec-1 and panel-1", a.MatchedOn)
	}
	if got := choiceNames(a); !slices.Equal(got, []string{"boardroom"}) || a.Choices[0].Kind != "system" {
		t.Errorf("it links to %+v, want the system boardroom", a.Choices)
	}
	if res := r.approve(a.ID, ""); res.Err != nil {
		t.Fatalf("approve: %v", res.Err)
	}
	r.wantLink("approved", "cloud", "room-9", "boardroom by proposal")
}

// A rejected first match stays gone while the match finds the same thing, and
// the unmatched record says why. It waits again once the match finds something
// else.
func TestARejectedFirstMatchWaitsAgainOnlyForSomethingElse(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("cloud", "platform", "")
	r.at("codec-1", "", "")
	r.at("codec-2", "", "")
	r.says("codec-1", "serial-number", "SN1")
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	r.match()
	res, err := r.gw.RejectApprovals(r.ctx, "", []string{r.only("first").ID}, allApprovalScopes())
	r.must(err)
	if len(res) != 1 || res[0].Err != nil || r.audits("reject", "approval") != 1 {
		t.Fatalf("reject: %+v, %d audit rows", res, r.audits("reject", "approval"))
	}
	r.none("rejected")
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1", "mac-address=02:00:00:00:00:01")
	r.match()
	r.none("the match found the same thing")
	r.wantReason("rejected", "cloud", "d1", "A person rejected the component with serial number SN1")
	r.says("codec-1", "serial-number", "SN9")
	r.says("codec-2", "serial-number", "SN1")
	r.match()
	if got := choiceNames(r.only("another has it")); !slices.Equal(got, []string{"codec-2"}) {
		t.Errorf("it waits for %v, want codec-2", got)
	}
	r.wantLink("nobody approved", "cloud", "d1", "")
}

// A link a person ended is not proposed again.
func TestAnEndedLinkIsNotProposedAgain(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("cloud", "platform", "")
	r.at("codec-1", "", "")
	r.says("codec-1", "serial-number", "SN1")
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	r.matchAndApprove()
	r.must(r.gw.EndRelationship(r.ctx, "", r.relationship("manages_relationship", "cloud", "d1"), allRelScopes()))
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	r.match()
	r.none("ended by a person")
	r.wantFound("ended by a person", "cloud", "d1", storage.MatchUnlinked, 1)
}

// A link approved, or made by hand, and then ended before the match has run
// again is not offered again: linking the record clears what the match had
// proposed for it, whatever kind of proposal it was.
func TestAnEndedLinkIsNotOfferedBeforeTheNextPass(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{storage.ApprovalFirstMatch, storage.ApprovalAmbiguousMatch, storage.ApprovalLinkMove, storage.ApprovalRePoint} {
		for _, how := range []string{"approved", "by hand"} {
			t.Run(kind+" "+how, func(t *testing.T) {
				t.Parallel()
				r := newMatchRig(t)
				r.at("cloud", "platform", "")
				r.at("codec-1", "", "")
				r.at("codec-2", "", "")
				hand := func(value, component string) {
					t.Helper()
					_, err := r.gw.CreateRelationship(r.ctx, "", storage.RelationshipSpec{Type: "manages", Upstream: "cloud", DownstreamKind: "component",
						Downstream: component, Key: "ucc-device-id", Value: value}, allRelScopes())
					r.must(err)
				}
				end := func(value string) {
					t.Helper()
					var id string
					r.must(r.conn.QueryRow(r.ctx, `select id::text from manages_relationship where value = $1 and ended_at is null`, value).Scan(&id))
					r.must(r.gw.EndRelationship(r.ctx, "", id, allRelScopes()))
				}
				r.says("codec-1", "serial-number", "SN1")
				r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
				value := "d1"
				switch kind {
				case storage.ApprovalAmbiguousMatch:
					r.says("codec-2", "serial-number", "SN1")
				case storage.ApprovalLinkMove:
					hand("d1", "codec-2")
				case storage.ApprovalRePoint:
					hand("d1", "codec-1")
					r.hears("cloud", "ucc-device-id", "d2", "serial-number=SN1")
					value = "d2"
				}
				r.match()
				a := r.only("proposed")
				if a.Kind != kind || a.Subject.Name != value {
					t.Fatalf("%s waits as a %s, want %s as a %s", a.Subject.Name, a.Kind, value, kind)
				}
				if how == "approved" {
					r.must(r.approve(a.ID, r.ids["codec-1"]).Err)
				} else {
					if kind == storage.ApprovalLinkMove {
						end("d1")
					}
					hand(value, "codec-1")
				}
				end(value)
				r.none("ended before the next pass")
				if n := r.count(`select count(*) from service_record where value = $1 and (first_match or moved or proposed_since <> '{}')`, value); n != 0 {
					t.Error("the record still holds a proposal")
				}
			})
		}
	}
}

// Two records of one service that fit one component are several, and a
// component that already manages the service is a loop: neither waits as a first
// match.
func TestOnlyAClearFirstMatchWaits(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("cloud", "platform", "")
	r.at("codec-1", "", "")
	r.says("codec-1", "serial-number", "SN1")
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	r.match()
	if a := r.only("one record"); a.Kind != storage.ApprovalFirstMatch {
		t.Fatalf("a %s waits, want a first match", a.Kind)
	}
	r.hears("cloud", "ucc-device-id", "d2", "serial-number=SN1")
	r.match()
	r.none("two records on one component")
	r.wantFound("two records on one component", "cloud", "d1", storage.MatchShared, 1)

	r.at("above", "", "")
	r.says("above", "serial-number", "SN2")
	_, err := r.gw.CreateRelationship(r.ctx, "", storage.RelationshipSpec{Type: "manages", Upstream: "above", DownstreamKind: "component",
		Downstream: "cloud", Key: "ucc-device-id", Value: "c1"}, allRelScopes())
	r.must(err)
	r.hears("cloud", "ucc-device-id", "d3", "serial-number=SN2")
	r.match()
	r.none("a component that manages the service")
	r.wantFound("a component that manages the service", "cloud", "d3", storage.MatchLoop, 1)
}

// An edited value never moves a link. It can only add a proposal: the linked
// component's serial number changes to one another record of the service has,
// and the link stays while a re-point waits.
func TestAnEditedValueLeavesTheLinkAndAddsAProposal(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("cloud", "platform", "")
	r.at("codec-1", "", "")
	r.typed("codec-1", "serial-number", "SN1")
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	r.hears("cloud", "ucc-device-id", "d2", "serial-number=SN2")
	r.matchAndApprove()
	r.typed("codec-1", "serial-number", "SN2")
	r.match()
	r.wantLink("the value was edited", "cloud", "d1", "codec-1 by proposal")
	r.wantLink("the value was edited", "cloud", "d2", "")
	a := r.only("the value was edited")
	if a.Kind != storage.ApprovalRePoint || a.Subject.Name != "d2" || a.Replaces != "d1" {
		t.Errorf("a %s on %s waits, want a re-point of d1 to d2", a.Kind, a.Subject.Name)
	}
}

// A link an older match made stands: the match runs and leaves it, even when it
// now finds something else, which waits as a move. A person can end it, and it
// is not proposed again.
func TestALinkAnOlderMatchMadeStands(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("cloud", "platform", "")
	r.at("codec-1", "", "")
	r.at("codec-2", "", "")
	r.says("codec-1", "serial-number", "SN1")
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	r.matchAndApprove()
	r.olderMatch("cloud", "d1")
	r.match()
	r.none("it agrees")
	r.wantLink("it agrees", "cloud", "d1", "codec-1 by match")
	if m := r.relationshipOf("codec-1", "d1", allRelScopes()).Match; m == nil || m.Field != "Serial number" || m.DiffersFromLink {
		t.Errorf("the link says %+v, want the line that made it", m)
	}
	r.says("codec-1", "serial-number", "SN9")
	r.says("codec-2", "serial-number", "SN1")
	r.match()
	r.wantLink("the match finds another", "cloud", "d1", "codec-1 by match")
	if a := r.only("the match finds another"); a.Kind != storage.ApprovalLinkMove {
		t.Errorf("a %s waits, want a move", a.Kind)
	}
	r.says("codec-2", "serial-number", "SN2")
	r.says("codec-1", "serial-number", "SN1")
	r.must(r.gw.EndRelationship(r.ctx, "", r.relationship("manages_relationship", "cloud", "d1"), allRelScopes()))
	r.match()
	r.wantLink("a person ended it", "cloud", "d1", "")
	r.none("a person ended it")
}

// Someone who may update the service and read what a record matches approves
// it. What they cannot read is counted, not named, and not theirs to approve.
func TestApprovingTakesTheServiceAndReadOfItsTarget(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("cloud", "platform", "")
	for _, c := range [][2]string{{"codec-1", "SN1"}, {"codec-2", "SN2"}} {
		r.at(c[0], "", "")
		r.says(c[0], "serial-number", c[1])
	}
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	r.hears("cloud", "ucc-device-id", "d2", "serial-number=SN2")
	r.match()
	cloud := scope.Set{SelfIDs: []string{r.ids["cloud"]}}
	sc := storage.ApprovalScopes{LocationRead: all, RelationshipScopes: storage.RelationshipScopes{
		ComponentRead: scope.Set{SelfIDs: []string{r.ids["cloud"], r.ids["codec-1"]}}, ComponentUpdate: cloud}}
	items := map[string]storage.Approval{}
	for _, a := range r.approvals(storage.ApprovalFilter{}, sc) {
		items[a.Subject.Name] = a
	}
	if a := items["d1"]; !a.CanApprove || len(a.Choices) != 1 {
		t.Fatalf("d1 reads %+v, want codec-1 named and approvable", a)
	}
	if a := items["d2"]; a.CanApprove || len(a.Choices) != 0 || a.Found != 1 {
		t.Errorf("d2 reads %+v, want its target counted, not named and not approvable", a)
	}
	res, err := r.gw.ApproveApprovals(r.ctx, "", []storage.ApprovalDecision{{ID: items["d1"].ID}, {ID: items["d2"].ID}}, sc)
	r.must(err)
	if res[0].Err != nil {
		t.Errorf("approving what it can read: %v", res[0].Err)
	}
	var end *storage.RelationshipEndError
	if !errors.As(res[1].Err, &end) || end.End != "downstream" || !errors.Is(end.Err, storage.ErrComponentNotFound) {
		t.Errorf("approving what it cannot read: %v, want the target not found", res[1].Err)
	}
	r.wantLink("approved", "cloud", "d1", "codec-1 by proposal")
	r.wantLink("refused", "cloud", "d2", "")
	// Someone who may update the components and not the service sees no item
	// and may decide none.
	editor := storage.ApprovalScopes{LocationRead: all, RelationshipScopes: storage.RelationshipScopes{ComponentRead: all,
		ComponentUpdate: scope.Set{SelfIDs: []string{r.ids["codec-1"], r.ids["codec-2"]}}}}
	if got := r.approvals(storage.ApprovalFilter{}, editor); len(got) != 0 {
		t.Errorf("the components' editor sees %+v, want nothing", got)
	}
	res, err = r.gw.ApproveApprovals(r.ctx, "", []storage.ApprovalDecision{{ID: items["d2"].ID}}, editor)
	r.must(err)
	if !errors.As(res[0].Err, &end) || end.End != "upstream" {
		t.Errorf("approving with update on the component alone: %v, want the service's refusal", res[0].Err)
	}
	r.wantLink("the components' editor", "cloud", "d2", "")
}

// The list narrows to one service's items (#3889), for the service's own page.
// A service the caller cannot read is not found, and one it can read and not
// update lists nothing.
func TestApprovalsNarrowToOneService(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("cloud-1", "platform", "")
	r.at("cloud-2", "platform", "")
	for i, c := range []string{"codec-1", "codec-2"} {
		r.at(c, "", "")
		r.says(c, "serial-number", []string{"SN1", "SN2"}[i])
	}
	r.hears("cloud-1", "ucc-device-id", "d1", "serial-number=SN1")
	r.hears("cloud-2", "ucc-device-id", "d2", "serial-number=SN2")
	r.match()
	for _, ref := range []string{"cloud-2", r.ids["cloud-2"]} {
		if got := r.approvals(storage.ApprovalFilter{Upstream: ref}, allApprovalScopes()); len(got) != 1 || got[0].Subject.Name != "d2" {
			t.Errorf("the list of %s is %+v, want d2 alone", ref, got)
		}
	}
	sc := storage.ApprovalScopes{LocationRead: all, RelationshipScopes: storage.RelationshipScopes{
		ComponentRead: scope.Set{SelfIDs: []string{r.ids["cloud-1"]}}, ComponentUpdate: scope.Set{SelfIDs: []string{r.ids["codec-1"]}}}}
	if got := r.approvals(storage.ApprovalFilter{Upstream: "cloud-1"}, sc); len(got) != 0 {
		t.Errorf("a reader of the service lists %+v, want nothing", got)
	}
	if _, err := r.gw.ListApprovals(r.ctx, storage.ApprovalFilter{Upstream: "cloud-2"}, sc); !errors.Is(err, storage.ErrComponentNotFound) {
		t.Errorf("a service outside read: %v, want not found", err)
	}
}
