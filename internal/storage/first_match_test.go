package storage_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The platform's side decides links (#3889). A service links the first match
// of each record by itself, or it leaves each one in Approvals for someone who
// may update the service.

// linkMatches turns a service's "Link matches automatically" on or off, as a
// person does.
func (r *matchRig) linkMatches(service string, on bool) {
	r.t.Helper()
	_, err := r.gw.UpdateComponent(r.ctx, "", service, storage.ComponentPatch{LinkMatchesAutomatically: &on}, all, all)
	r.must(err)
}

// With the setting off a first match links nothing. It waits in Approvals,
// saying what matched, and the service's unmatched records say so too. An
// approval links it, by a person, with its audit rows.
func TestAFirstMatchWaitsWhenItsServiceDoesNotLinkAutomatically(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("cloud", "platform", "")
	r.linkMatches("cloud", false)
	r.at("codec-1", "", "")
	r.says("codec-1", "serial-number", "SN4")
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN4")
	r.match()
	r.match()
	r.wantLink("the setting is off", "cloud", "d1", "")
	r.wantFound("the setting is off", "cloud", "d1", storage.MatchMatched, 1)
	r.wantReason("the setting is off", "cloud", "d1", "It waits in Approvals, since this service does not link matches automatically. One component has serial number SN4")

	a := r.only("the setting is off")
	if a.Kind != storage.ApprovalFirstMatch || a.Subject.Name != "d1" || a.Current != nil || a.CurrentHidden || a.Found != 1 {
		t.Fatalf("the item is %+v, want a first match on d1 with no link today", a)
	}
	if got := choiceNames(a); !slices.Equal(got, []string{"codec-1"}) {
		t.Errorf("it links to %v, want codec-1", got)
	}
	if want := "Same serial number, SN4. This service does not link matches automatically, so it links only if you approve."; a.Reason != want {
		t.Errorf("the reason is\n %q, want\n %q", a.Reason, want)
	}
	if a.Permission != "component:update" || !a.CanApprove {
		t.Errorf("it needs %q (may approve: %v)", a.Permission, a.CanApprove)
	}
	if n := len(r.approvals(storage.ApprovalFilter{Kind: storage.ApprovalFirstMatch}, allApprovalScopes())); n != 1 {
		t.Errorf("the kind filter lists %d first matches, want one", n)
	}
	if n := len(r.approvals(storage.ApprovalFilter{Kind: storage.ApprovalLinkMove}, allApprovalScopes())); n != 0 {
		t.Errorf("the kind filter lists %d link moves, want none", n)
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
func TestAFirstMatchToASystemWaitsAndSaysWhatMatched(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("cloud", "platform", "")
	r.linkMatches("cloud", false)
	r.at("codec-1", "", "")
	r.system("boardroom", "", "codec-1")
	r.says("codec-1", "ucc-room-id", "room-9")
	r.hears("cloud", "ucc-room-id", "room-9")
	r.match()
	r.wantLink("the setting is off", "cloud", "room-9", "")
	a := r.only("the setting is off")
	if want := "A component in it has the same UCC room id, room-9. This service does not link matches automatically, so it links only if you approve."; a.Reason != want {
		t.Errorf("the reason is\n %q, want\n %q", a.Reason, want)
	}
	if got := choiceNames(a); !slices.Equal(got, []string{"boardroom"}) || a.Choices[0].Kind != "system" {
		t.Errorf("it links to %+v, want the system boardroom", a.Choices)
	}
	if res := r.approve(a.ID, ""); res.Err != nil {
		t.Fatalf("approve: %v", res.Err)
	}
	r.wantLink("approved", "cloud", "room-9", "boardroom by proposal")
}

// Turning the setting off keeps the links there are. Turning it on links what
// waits and not what a person rejected, then or on any later look. Each change
// writes an audit row.
func TestTurningTheSettingOnLinksWhatWaitsExceptWhatWasRejected(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("cloud", "platform", "")
	for i, c := range []string{"codec-1", "codec-2", "codec-3"} {
		r.at(c, "", "")
		r.says(c, "serial-number", []string{"SN1", "SN2", "SN3"}[i])
	}
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	r.match()
	r.wantLink("on by default", "cloud", "d1", "codec-1 by match")

	r.linkMatches("cloud", false)
	r.hears("cloud", "ucc-device-id", "d2", "serial-number=SN2")
	r.hears("cloud", "ucc-device-id", "d3", "serial-number=SN3")
	r.match()
	r.wantLink("turned off", "cloud", "d1", "codec-1 by match")
	r.wantLink("turned off", "cloud", "d2", "")
	r.wantLink("turned off", "cloud", "d3", "")
	var reject string
	for _, a := range r.approvals(storage.ApprovalFilter{}, allApprovalScopes()) {
		if a.Subject.Name == "d3" {
			reject = a.ID
		}
	}
	res, err := r.gw.RejectApprovals(r.ctx, "", []string{reject}, allApprovalScopes())
	r.must(err)
	if len(res) != 1 || res[0].Err != nil {
		t.Fatalf("reject d3: %+v", res)
	}
	if a := r.only("d3 rejected"); a.Subject.Name != "d2" {
		t.Errorf("%s waits, want d2 alone", a.Subject.Name)
	}
	r.match()
	r.wantReason("rejected", "cloud", "d3", "A person ended or rejected its link to the component with serial number SN3, so it does not link there by itself")

	before := r.audits("update", "component")
	r.linkMatches("cloud", true)
	r.match()
	r.wantLink("turned on", "cloud", "d1", "codec-1 by match")
	r.wantLink("turned on", "cloud", "d2", "codec-2 by match")
	r.wantLink("turned on, but rejected", "cloud", "d3", "")
	r.none("turned on")
	// A rejection holds through a value that changes and changes back.
	r.says("codec-3", "serial-number", "SN9")
	r.match()
	r.says("codec-3", "serial-number", "SN3")
	r.match()
	r.wantLink("the value came back", "cloud", "d3", "")
	r.none("the value came back")

	r.linkMatches("cloud", false)
	r.match()
	r.wantLink("turned off again", "cloud", "d2", "codec-2 by match")
	if n := r.audits("update", "component") - before; n != 2 {
		t.Errorf("%d audit rows for two changes of the setting, want two", n)
	}
	var was, is bool
	r.must(r.conn.QueryRow(r.ctx, `select (old->>'LinkMatchesAutomatically')::boolean, (new->>'LinkMatchesAutomatically')::boolean from audit_log
		where verb = 'update' and resource = 'component' order by id desc limit 1`).Scan(&was, &is))
	if !was || is {
		t.Errorf("the last audit row says %v to %v, want on to off", was, is)
	}
}

// Approved, ended by a person, and matched again: the end is remembered with
// the setting off as with it on, so nothing waits and nothing links.
func TestAnEndedLinkIsNotProposedAgain(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("cloud", "platform", "")
	r.linkMatches("cloud", false)
	r.at("codec-1", "", "")
	r.says("codec-1", "serial-number", "SN1")
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	r.match()
	if res := r.approve(r.only("first").ID, ""); res.Err != nil {
		t.Fatalf("approve: %v", res.Err)
	}
	r.must(r.gw.EndRelationship(r.ctx, "", r.relationship("manages_relationship", "cloud", "d1"), allRelScopes()))
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	r.match()
	r.none("ended by a person")
	r.linkMatches("cloud", true)
	r.match()
	r.wantLink("turned on", "cloud", "d1", "")
}

// Two records of one service that fit one component are still several, and a
// component that already manages the service is still a loop: neither waits as
// a first match.
func TestOnlyAClearFirstMatchWaits(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("cloud", "platform", "")
	r.linkMatches("cloud", false)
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
	for name, on := range map[string]bool{"on": true, "off": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newMatchRig(t)
			r.at("cloud", "platform", "")
			r.at("codec-1", "", "")
			r.typed("codec-1", "serial-number", "SN1")
			r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
			r.hears("cloud", "ucc-device-id", "d2", "serial-number=SN2")
			r.match()
			r.linkMatches("cloud", on)
			r.typed("codec-1", "serial-number", "SN2")
			r.match()
			r.wantLink("the value was edited", "cloud", "d1", "codec-1 by match")
			r.wantLink("the value was edited", "cloud", "d2", "")
			a := r.only("the value was edited")
			if a.Kind != storage.ApprovalRePoint || a.Subject.Name != "d2" || a.Replaces != "d1" {
				t.Errorf("a %s on %s waits, want a re-point of d1 to d2", a.Kind, a.Subject.Name)
			}
		})
	}
}

// The setting means nothing on a component whose driver matches no records, so
// it is refused there, and nothing is written.
func TestTheSettingIsRefusedWhereNoRecordMatches(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("plain", "", "")
	off := false
	if _, err := r.gw.UpdateComponent(r.ctx, "", "plain", storage.ComponentPatch{LinkMatchesAutomatically: &off}, all, all); !errors.Is(err, storage.ErrComponentMatchesNothing) {
		t.Errorf("turning it off on a plain component: %v", err)
	}
	if n := r.audits("update", "component"); n != 0 {
		t.Errorf("%d audit rows for a refused change", n)
	}
}

// Someone who may update the service and read what a record matches approves
// it. What they cannot read is counted, not named, and not theirs to approve.
func TestApprovingTakesTheServiceAndReadOfItsTarget(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("cloud", "platform", "")
	r.linkMatches("cloud", false)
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
