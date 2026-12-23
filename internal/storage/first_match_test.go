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
	r.wantMatch("before anyone approved", "cloud", "d1", "matched: Serial number SN4; waiting")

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
	if len(a.Permissions) != 4 || !a.CanApprove {
		t.Errorf("it needs %+v (may approve: %v)", a.Permissions, a.CanApprove)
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
	// Naming the components would say what is in the system, so one who may not
	// read the system is told neither.
	blind := allApprovalScopes()
	blind.SystemRead = scope.Set{}
	if got := r.approvals(storage.ApprovalFilter{}, blind); len(got) != 1 || len(got[0].Choices) != 0 || !on(got[0], "UCC room id", "room-9") {
		t.Errorf("one who may not read the system sees %+v, want neither it nor what is in it", got)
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
	r.wantMatch("rejected", "cloud", "d1", "matched: Serial number SN1; rejected")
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
	if m := r.relationshipOf("codec-1", "d1", allRelScopes()).Match; m == nil || m.MatchedOn.Field != "Serial number" || m.DiffersFromLink {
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

// Someone who may edit and command the service and what a record matches approves
// it. What they cannot read is counted, not named, and not theirs to approve.
func TestApprovingTakesBothSidesAndReadOfItsTarget(t *testing.T) {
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
	both := scope.Set{SelfIDs: []string{r.ids["cloud"], r.ids["codec-1"]}}
	every := scope.Set{SelfIDs: []string{r.ids["cloud"], r.ids["codec-1"], r.ids["codec-2"]}}
	sc := storage.ApprovalScopes{LocationRead: all, RelationshipScopes: storage.RelationshipScopes{
		ComponentRead: both, ComponentUpdate: every, ComponentCommand: every}}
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
	// Someone who may edit and command a component, and only read the service,
	// sees what is proposed for it and what is missing, and may decide nothing.
	codecs := scope.Set{SelfIDs: []string{r.ids["codec-1"], r.ids["codec-2"]}}
	editor := storage.ApprovalScopes{LocationRead: all, RelationshipScopes: storage.RelationshipScopes{ComponentRead: all,
		ComponentUpdate: codecs, ComponentCommand: codecs}}
	got := r.approvals(storage.ApprovalFilter{}, editor)
	if len(got) != 1 || got[0].Subject.Name != "d2" || got[0].CanApprove {
		t.Fatalf("the components' editor sees %+v, want d2 alone and not approvable", got)
	}
	lacksOnly := func(missing []storage.MissingRight) bool {
		return len(missing) == 2 && missing[0].On.Name == "cloud" && missing[0].Permission == "component:update" &&
			missing[1].On.Name == "cloud" && missing[1].Permission == "command:issue"
	}
	if !lacksOnly(got[0].Missing) {
		t.Errorf("it says %+v is missing, want edit and command rights on the service", got[0].Missing)
	}
	res, err = r.gw.ApproveApprovals(r.ctx, "", []storage.ApprovalDecision{{ID: items["d2"].ID}}, editor)
	r.must(err)
	var rights *storage.LinkRightsError
	if !errors.As(res[0].Err, &rights) || !lacksOnly(rights.Missing) {
		t.Errorf("approving with rights on the component alone: %v, want what is missing on the service", res[0].Err)
	}
	rights = nil
	if res, err = r.gw.RejectApprovals(r.ctx, "", []string{items["d2"].ID}, editor); err != nil || !errors.As(res[0].Err, &rights) || !lacksOnly(rights.Missing) {
		t.Errorf("rejecting with rights on the component alone: %v %v, want what is missing on the service", res, err)
	}
	r.wantLink("the components' editor", "cloud", "d2", "")
	// One who may only read both is told the same whether the item waits or not.
	reader := storage.ApprovalScopes{LocationRead: all, RelationshipScopes: storage.RelationshipScopes{ComponentRead: all}}
	if got := r.approvals(storage.ApprovalFilter{}, reader); len(got) != 0 {
		t.Errorf("a reader of both sees %+v, want nothing", got)
	}
	res, err = r.gw.ApproveApprovals(r.ctx, "", []storage.ApprovalDecision{{ID: items["d2"].ID}, {ID: items["d1"].ID}}, reader)
	r.must(err)
	if !errors.As(res[0].Err, &end) || !errors.As(res[1].Err, &end) || res[0].Err.Error() != res[1].Err.Error() {
		t.Errorf("a reader approving one that waits: %v, and one that is gone: %v; want the same refusal", res[0].Err, res[1].Err)
	}
	res, err = r.gw.RejectApprovals(r.ctx, "", []string{items["d2"].ID, items["d1"].ID}, reader)
	r.must(err)
	if !errors.As(res[0].Err, &end) || !errors.As(res[1].Err, &end) || res[0].Err.Error() != res[1].Err.Error() {
		t.Errorf("a reader rejecting one that waits: %v, and one that is gone: %v; want the same refusal", res[0].Err, res[1].Err)
	}
	// Rejecting one whose target it cannot read is refused as approving it is.
	res, err = r.gw.RejectApprovals(r.ctx, "", []string{items["d2"].ID}, sc)
	r.must(err)
	if !errors.As(res[0].Err, &end) || end.End != "downstream" || !errors.Is(end.Err, storage.ErrComponentNotFound) {
		t.Errorf("rejecting what it cannot read: %v, want the target not found", res[0].Err)
	}
	if n := r.count(`select count(*) from approval_rejection`); n != 0 {
		t.Errorf("%d rejections kept, want none", n)
	}
}

// Every kind of proposal takes the same four rights (#3889), to approve it and to
// reject it: a first match, an ambiguous match, a move and a re-point are each
// refused to someone who lacks one of them, and go through with all four. A move also ends a link, which
// update on the service is enough for: the component it leaves needs nothing.
func TestEveryKindOfProposalTakesTheSameRights(t *testing.T) {
	t.Parallel()
	for kind, set := range map[string]func(r *matchRig) string{
		storage.ApprovalFirstMatch: func(r *matchRig) string {
			r.says("codec-2", "serial-number", "SN2")
			r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN2")
			return ""
		},
		storage.ApprovalAmbiguousMatch: func(r *matchRig) string {
			r.says("codec-1", "serial-number", "SN2")
			r.says("codec-2", "serial-number", "SN2")
			r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN2")
			return r.ids["codec-2"]
		},
		storage.ApprovalLinkMove: func(r *matchRig) string {
			r.says("codec-1", "serial-number", "SN1")
			r.says("codec-2", "serial-number", "SN2")
			r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
			r.matchAndApprove()
			r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN2")
			return ""
		},
		storage.ApprovalRePoint: func(r *matchRig) string {
			r.says("codec-2", "serial-number", "SN2")
			r.hears("cloud", "ucc-device-id", "d0", "serial-number=SN2")
			r.matchAndApprove()
			r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN2")
			return ""
		},
	} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			r := newMatchRig(t)
			r.at("cloud", "platform", "")
			r.at("codec-1", "", "")
			r.at("codec-2", "", "")
			choice := set(r)
			r.match()
			a := r.only(kind)
			if a.Kind != kind {
				t.Fatalf("the item is a %s", a.Kind)
			}
			on := func(names ...string) (s scope.Set) {
				for _, n := range names {
					s.SelfIDs = append(s.SelfIDs, r.ids[n])
				}
				return s
			}
			scopes := func(update, command scope.Set) storage.ApprovalScopes {
				return storage.ApprovalScopes{LocationRead: all,
					RelationshipScopes: storage.RelationshipScopes{ComponentRead: all, ComponentUpdate: update, ComponentCommand: command}}
			}
			approve := func(update, command scope.Set) error {
				res, err := r.gw.ApproveApprovals(r.ctx, "", []storage.ApprovalDecision{{ID: a.ID, Choice: choice}}, scopes(update, command))
				r.must(err)
				return res[0].Err
			}
			reject := func(update, command scope.Set) error {
				res, err := r.gw.RejectApprovals(r.ctx, "", []string{a.ID}, scopes(update, command))
				r.must(err)
				return res[0].Err
			}
			both := on("cloud", "codec-2")
			for _, c := range []struct {
				end, permission, on string
				update, command     scope.Set
			}{
				{"upstream", "component:update", "cloud", on("codec-2"), both},
				{"upstream", "command:issue", "cloud", both, on("codec-2")},
				{"downstream", "component:update", "codec-2", on("cloud"), both},
				{"downstream", "command:issue", "codec-2", both, on("cloud")},
			} {
				for verb, decide := range map[string]func(update, command scope.Set) error{"approving": approve, "rejecting": reject} {
					// No choice is made to reject, so it is held to having one the
					// caller could approve, and says what is missing on each.
					says := func(m storage.MissingRight) bool {
						return m.End == c.end && m.Permission == c.permission && m.On.Name == c.on
					}
					var rights *storage.LinkRightsError
					if err := decide(c.update, c.command); !errors.As(err, &rights) || !slices.ContainsFunc(rights.Missing, says) ||
						(len(rights.Missing) != 1 && !(verb == "rejecting" && kind == storage.ApprovalAmbiguousMatch)) {
						t.Errorf("%s without %s on %s: %v, want a refusal that says so", verb, c.permission, c.on, err)
					}
				}
			}
			if err := approve(both, both); err != nil {
				t.Fatalf("with all four: %v", err)
			}
			r.wantLink("approved", "cloud", "d1", "codec-2 by proposal")

			// And the same proposal on another fleet is rejected with all four.
			r = newMatchRig(t)
			r.at("cloud", "platform", "")
			r.at("codec-1", "", "")
			r.at("codec-2", "", "")
			set(r)
			r.match()
			a = r.only(kind)
			both = on("cloud", "codec-2")
			if err := reject(both, both); err != nil {
				t.Fatalf("rejecting with all four: %v", err)
			}
			r.none("rejected")
		})
	}
}

// The list narrows to one service's items (#3889), for the service's own page.
// A service the caller cannot read is not found, and one it can read lists
// nothing when they may update neither it nor what it proposes.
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
		ComponentRead: scope.Set{SelfIDs: []string{r.ids["cloud-1"]}}, ComponentUpdate: scope.Set{SelfIDs: []string{r.ids["codec-2"]}}}}
	if got := r.approvals(storage.ApprovalFilter{Upstream: "cloud-1"}, sc); len(got) != 0 {
		t.Errorf("a reader of the service lists %+v, want nothing", got)
	}
	if _, err := r.gw.ListApprovals(r.ctx, storage.ApprovalFilter{Upstream: "cloud-2"}, sc); !errors.Is(err, storage.ErrComponentNotFound) {
		t.Errorf("a service outside read: %v, want not found", err)
	}
}
