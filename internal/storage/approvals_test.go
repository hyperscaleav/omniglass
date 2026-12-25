package storage_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/jackc/pgx/v5"
)

// The approvals inbox (#3761): every change that waits for an approver is one
// item, with a kind, a subject and the permission that approves it. Its first
// kinds come from what the matching pass found: a record with several
// candidates, a link the match now says belongs elsewhere, and a record that
// came back under a new ID.

func allApprovalScopes() storage.ApprovalScopes {
	return storage.ApprovalScopes{RelationshipScopes: allRelScopes(), LocationRead: all}
}

func (r *matchRig) approvals(f storage.ApprovalFilter, sc storage.ApprovalScopes) []storage.Approval {
	r.t.Helper()
	items, err := r.gw.ListApprovals(r.ctx, f, sc)
	r.must(err)
	return items
}

// only is the one waiting item, failing when there is not exactly one.
func (r *matchRig) only(when string) storage.Approval {
	r.t.Helper()
	items := r.approvals(storage.ApprovalFilter{}, allApprovalScopes())
	if len(items) != 1 {
		r.t.Fatalf("%s: %d items wait, want one: %+v", when, len(items), items)
	}
	return items[0]
}

func (r *matchRig) none(when string) {
	r.t.Helper()
	if items := r.approvals(storage.ApprovalFilter{}, allApprovalScopes()); len(items) != 0 {
		r.t.Errorf("%s: %d items wait, want none: %+v", when, len(items), items)
	}
}

func choiceNames(a storage.Approval) []string {
	var out []string
	for _, c := range a.Choices {
		out = append(out, c.Name)
	}
	return out
}

// audits counts the audit rows of a verb on a resource.
func (r *matchRig) audits(verb, resource string) int {
	return r.count(`select count(*) from audit_log where verb = $1 and resource = $2`, verb, resource)
}

// on is whether an item says it matched on a field's value, and on these
// components of the system.
func on(a storage.Approval, field, value string, components ...string) bool {
	var got []string
	for _, c := range a.MatchedOn.Components {
		got = append(got, c.Name)
	}
	return a.MatchedOn.Field == field && a.MatchedOn.Value == value && slices.Equal(got, components)
}

func (r *matchRig) approve(id, choice string) storage.ApprovalResult {
	r.t.Helper()
	res, err := r.gw.ApproveApprovals(r.ctx, "", []storage.ApprovalDecision{{ID: id, Choice: choice}}, allApprovalScopes())
	r.must(err)
	if len(res) != 1 {
		r.t.Fatalf("%d results for one item", len(res))
	}
	return res[0]
}

// A record four components share a serial number with waits in the inbox and
// in the pairing panel, naming all four; picking one links it, by a person's
// choice, with its audit rows.
func TestAnAmbiguousRecordWaitsNamingEveryCandidate(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("cloud", "platform", "")
	for _, c := range []string{"codec-1", "codec-2", "codec-3", "codec-4"} {
		r.at(c, "", "")
		r.says(c, "serial-number", "SN1")
	}
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	r.matchAndApprove()
	r.wantLink("four have it", "cloud", "d1", "")
	a := r.only("four have it")
	if a.Kind != storage.ApprovalAmbiguousMatch || a.Subject.Name != "d1" || a.Upstream.Name != "cloud" {
		t.Errorf("the item is %s on %s of %s, want an ambiguous match on d1 of cloud", a.Kind, a.Subject.Name, a.Upstream.Name)
	}
	if got := choiceNames(a); !slices.Equal(got, []string{"codec-1", "codec-2", "codec-3", "codec-4"}) || a.Found != 4 {
		t.Errorf("the item names %v of %d, want all four", got, a.Found)
	}
	if len(a.Permissions) != 4 || !a.CanApprove || !on(a, "Serial number", "SN1") {
		t.Errorf("the item needs %+v (may approve: %v), matched on %+v", a.Permissions, a.CanApprove, a.MatchedOn)
	}
	// The pairing panel names every one too.
	us, err := r.gw.ListUnmatchedRecords(r.ctx, "cloud", all, all)
	r.must(err)
	if len(us) != 1 || us[0].Match == nil || len(us[0].Match.Candidates) != 4 || us[0].Match.Found != 4 {
		t.Fatalf("the unmatched record names %+v, want all four", us)
	}
	// No choice is no approval.
	if res := r.approve(a.ID, ""); !errors.Is(res.Err, storage.ErrApprovalChoice) {
		t.Errorf("an approval with no choice: %v", res.Err)
	}
	if res := r.approve(a.ID, r.ids["codec-2"]); res.Err != nil || res.RelationshipID == "" {
		t.Fatalf("approve: %+v", res)
	}
	r.wantLink("an admin chose", "cloud", "d1", "codec-2 by proposal")
	if r.audits("approve", "approval") != 1 || r.audits("create", "relationship") != 1 {
		t.Errorf("audit rows: approve %d, create %d, want one each", r.audits("approve", "approval"), r.audits("create", "relationship"))
	}
	r.none("once chosen")
	r.matchAndApprove()
	r.wantLink("the match ran again", "cloud", "d1", "codec-2 by proposal")
	r.none("the match ran again")
}

// An approved link stays where it is when the match finds another thing; the
// move waits in the inbox and happens only on approval, the old link kept as
// history.
func TestALinkMoveWaitsForApprovalAndKeepsHistory(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("cloud", "platform", "")
	r.at("codec-1", "", "")
	r.at("codec-2", "", "")
	r.says("codec-1", "serial-number", "SN1")
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	r.matchAndApprove()
	r.none("it matched one")
	old := r.relationship("manages_relationship", "cloud", "d1")
	r.says("codec-1", "serial-number", "SN9")
	r.says("codec-2", "serial-number", "SN1")
	r.matchAndApprove()
	r.wantLink("the serial number moved", "cloud", "d1", "codec-1 by proposal")
	a := r.only("the serial number moved")
	if a.Kind != storage.ApprovalLinkMove || a.Current == nil || a.Current.Name != "codec-1" || a.CurrentBy != "proposal" || !on(a, "Serial number", "SN1") {
		t.Fatalf("the item is %+v, want a move from codec-1", a)
	}
	if got := choiceNames(a); !slices.Equal(got, []string{"codec-2"}) {
		t.Errorf("the move is to %v, want codec-2", got)
	}
	// Running the match again moves nothing.
	r.matchAndApprove()
	r.wantLink("the match ran again", "cloud", "d1", "codec-1 by proposal")
	if res := r.approve(a.ID, ""); res.Err != nil {
		t.Fatalf("approve: %v", res.Err)
	}
	r.wantLink("approved", "cloud", "d1", "codec-2 by proposal")
	if n := r.count(`select count(*) from manages_relationship where id = $1 and ended_at is not null`, old); n != 1 {
		t.Errorf("the old link is not kept as history")
	}
	if r.audits("approve", "approval") != 2 || r.audits("end", "relationship") != 1 || r.audits("create", "relationship") != 2 {
		t.Errorf("audit rows: approve %d, end %d, create %d, want 2, 1 and 2 for the first match and the move",
			r.audits("approve", "approval"), r.audits("end", "relationship"), r.audits("create", "relationship"))
	}
	r.matchAndApprove()
	r.none("after the move")
	// An item read before it was approved is gone.
	if res := r.approve(a.ID, ""); !errors.Is(res.Err, storage.ErrApprovalChanged) {
		t.Errorf("approving it twice: %v", res.Err)
	}
}

// A link made by hand is pinned: the match never changes it, and when it
// disagrees, the disagreement is a proposal.
func TestALinkMadeByHandIsPinned(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("cloud", "platform", "")
	r.at("codec-1", "", "")
	r.at("codec-2", "", "")
	r.says("codec-1", "serial-number", "SN1")
	_, err := r.gw.CreateRelationship(r.ctx, "", storage.RelationshipSpec{Type: "manages", Upstream: "cloud", DownstreamKind: "component",
		Downstream: "codec-2", Key: "ucc-device-id", Value: "d1"}, allRelScopes())
	r.must(err)
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	r.matchAndApprove()
	r.matchAndApprove()
	r.wantLink("the match disagrees", "cloud", "d1", "codec-2 by hand")
	a := r.only("the match disagrees")
	if a.Kind != storage.ApprovalLinkMove || a.CurrentBy != "hand" || a.Current == nil || a.Current.Name != "codec-2" {
		t.Fatalf("the proposal is %+v, want a move of the link made by hand", a)
	}
	if got := choiceNames(a); !slices.Equal(got, []string{"codec-1"}) {
		t.Errorf("the proposal is to %v, want codec-1", got)
	}
}

// A record that comes back under a new ID matches what the old one is linked
// to: neither moves by itself, and a re-point waits for an approver.
func TestARecordThatChangesIDRaisesARePoint(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("cloud", "platform", "")
	r.at("codec-1", "", "")
	r.says("codec-1", "serial-number", "SN1")
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	r.matchAndApprove()
	old := r.relationship("manages_relationship", "cloud", "d1")
	r.hears("cloud", "ucc-device-id", "d2", "serial-number=SN1")
	r.matchAndApprove()
	r.wantLink("a new ID", "cloud", "d2", "")
	r.wantLink("a new ID", "cloud", "d1", "codec-1 by proposal")
	r.wantMatch("a new ID", "cloud", "d2", "shared: Serial number SN1; also on d1 of 1; pending")
	a := r.only("a new ID")
	if a.Kind != storage.ApprovalRePoint || a.Subject.Name != "d2" || a.Current == nil || a.Current.Name != "codec-1" || a.Replaces != "d1" || !on(a, "Serial number", "SN1") {
		t.Fatalf("the item is %+v, want a re-point of d1's link to d2", a)
	}
	if res := r.approve(a.ID, ""); res.Err != nil {
		t.Fatalf("approve: %v", res.Err)
	}
	r.wantLink("re-pointed", "cloud", "d2", "codec-1 by proposal")
	r.wantLink("re-pointed", "cloud", "d1", "")
	r.none("right after the re-point, before the next pass")
	if n := r.count(`select count(*) from manages_relationship where id = $1 and ended_at is not null`, old); n != 1 {
		t.Errorf("the old link is not kept as history")
	}
	r.matchAndApprove()
	r.none("after the re-point")
}

// A rejected item stays gone until the match finds something else for it, and
// the rejection is audited.
func TestARejectedItemStaysGoneUntilTheFindingChanges(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("cloud", "platform", "")
	r.at("codec-1", "", "")
	r.at("codec-2", "", "")
	r.says("codec-1", "serial-number", "SN1")
	r.says("codec-2", "serial-number", "SN1")
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	r.matchAndApprove()
	a := r.only("two have it")
	res, err := r.gw.RejectApprovals(r.ctx, "", []string{a.ID}, allApprovalScopes())
	r.must(err)
	if len(res) != 1 || res[0].Err != nil {
		t.Fatalf("reject: %+v", res)
	}
	if r.audits("reject", "approval") != 1 {
		t.Errorf("%d reject audit rows, want one", r.audits("reject", "approval"))
	}
	// The trail names the row by its record, as it names a component by its name.
	var named string
	r.must(r.conn.QueryRow(r.ctx, `select coalesce(new->>'name', '') from audit_log where verb = 'reject' and resource = 'approval'`).Scan(&named))
	if named != "d1" {
		t.Errorf("the reject audit row names %q, want the record d1", named)
	}
	r.matchAndApprove()
	r.none("rejected")
	r.wantLink("rejected", "cloud", "d1", "")
	r.at("codec-3", "", "")
	r.says("codec-3", "serial-number", "SN1")
	r.matchAndApprove()
	if b := r.only("a third has it"); len(b.Choices) != 3 {
		t.Errorf("the item came back with %v, want all three", choiceNames(b))
	}
}

// The inbox filters by kind and by location, and lists only the items of a
// service the caller may update. Update of the service and read of the choice
// approve one (#3889); update of the choice alone lists nothing.
func TestTheInboxFiltersAndHoldsEachItemToItsPermission(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.location("east", "")
	r.location("west", "")
	r.at("cloud-e", "platform", "east")
	r.at("cloud-w", "platform", "west")
	for _, c := range [][2]string{{"e1", "east"}, {"e2", "east"}, {"w1", "west"}, {"w2", "west"}} {
		r.at(c[0], "", c[1])
		r.says(c[0], "serial-number", "SN-"+c[1])
	}
	r.hears("cloud-e", "ucc-device-id", "de", "serial-number=SN-east")
	r.hears("cloud-w", "ucc-device-id", "dw", "serial-number=SN-west")
	r.matchAndApprove()
	sc := allApprovalScopes()
	if n := len(r.approvals(storage.ApprovalFilter{}, sc)); n != 2 {
		t.Fatalf("%d items, want two", n)
	}
	if n := len(r.approvals(storage.ApprovalFilter{Kind: storage.ApprovalLinkMove}, sc)); n != 0 {
		t.Errorf("%d link moves, want none", n)
	}
	if n := len(r.approvals(storage.ApprovalFilter{Kind: storage.ApprovalAmbiguousMatch}, sc)); n != 2 {
		t.Errorf("%d ambiguous matches, want two", n)
	}
	west := r.approvals(storage.ApprovalFilter{Location: "west"}, sc)
	if len(west) != 1 || west[0].Subject.Name != "dw" {
		t.Errorf("west lists %+v, want dw alone", west)
	}
	if _, err := r.gw.ListApprovals(r.ctx, storage.ApprovalFilter{Kind: "nonsense"}, sc); !errors.Is(err, storage.ErrApprovalKind) {
		t.Errorf("an unknown kind: %v", err)
	}
	// A caller who may edit and command in the east alone sees the east's item,
	// and may approve it.
	inEast := scope.Set{LocationIDs: []string{r.ids["east"]}}
	east := storage.ApprovalScopes{RelationshipScopes: storage.RelationshipScopes{ComponentRead: all, SystemRead: all,
		ComponentUpdate: inEast, ComponentCommand: inEast, SystemUpdate: inEast}, LocationRead: all}
	if got := r.approvals(storage.ApprovalFilter{}, east); len(got) != 1 || got[0].Subject.Name != "de" || !got[0].CanApprove {
		t.Errorf("the east's admin sees %+v, want de alone, approvable", got)
	}
	// One who holds both rights on the service and on one of its two choices sees
	// the item, and may approve it with that choice and not the other.
	some := scope.Set{SelfIDs: []string{r.ids["cloud-e"], r.ids["e1"]}}
	svc := storage.ApprovalScopes{RelationshipScopes: storage.RelationshipScopes{ComponentRead: all, SystemRead: all,
		ComponentUpdate: some, ComponentCommand: some}, LocationRead: all}
	got := r.approvals(storage.ApprovalFilter{}, svc)
	if len(got) != 1 || !got[0].CanApprove || len(got[0].Choices) != 2 || len(got[0].Missing) != 2 || got[0].Missing[0].On.Name != "e2" || got[0].Missing[1].On.Name != "e2" {
		t.Fatalf("the service's admin sees %+v, want one item it may approve, with two rights missing on e2", got)
	}
	var rights *storage.LinkRightsError
	res, err := r.gw.ApproveApprovals(r.ctx, "", []storage.ApprovalDecision{{ID: got[0].ID, Choice: r.ids["e2"]}}, svc)
	r.must(err)
	if !errors.As(res[0].Err, &rights) {
		t.Errorf("approving with the choice it lacks rights on: %v", res[0].Err)
	}
	// One who holds them on a choice and not the service sees the item, and its
	// approval is refused.
	e1 := scope.Set{SelfIDs: []string{r.ids["e1"]}}
	display := storage.ApprovalScopes{RelationshipScopes: storage.RelationshipScopes{ComponentRead: all, SystemRead: all,
		ComponentUpdate: e1, ComponentCommand: e1}, LocationRead: all}
	if theirs := r.approvals(storage.ApprovalFilter{}, display); len(theirs) != 1 || theirs[0].ID != got[0].ID || theirs[0].CanApprove {
		t.Errorf("the choice's editor sees %+v, want the item and no say in it", theirs)
	}
	res, err = r.gw.ApproveApprovals(r.ctx, "", []storage.ApprovalDecision{{ID: got[0].ID, Choice: r.ids["e1"]}}, display)
	r.must(err)
	if !errors.As(res[0].Err, &rights) || rights.Missing[0].End != "upstream" {
		t.Errorf("approving with rights on the choice alone: %v", res[0].Err)
	}
	r.wantLink("refused", "cloud-e", "de", "")
	// Several at once: each item on its own, so the west's is refused to the
	// east service's admin and the east's goes through.
	ws := r.approvals(storage.ApprovalFilter{Location: "west"}, sc)
	res, err = r.gw.ApproveApprovals(r.ctx, "", []storage.ApprovalDecision{{ID: got[0].ID, Choice: r.ids["e1"]}, {ID: ws[0].ID, Choice: r.ids["w2"]}}, svc)
	r.must(err)
	if res[0].Err != nil || res[1].Err == nil {
		t.Fatalf("approving the east's and the west's as the east service's admin: %+v", res)
	}
	r.wantLink("approved", "cloud-e", "de", "e1 by proposal")
	r.wantLink("refused", "cloud-w", "dw", "")
}

// A component's or a system's own page asks for what waits on it alone (#4036):
// the items on its own records, and those that would link something to it. Asking
// shows no more than the whole list does.
func TestTheInboxNarrowsToOneComponentOrSystem(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("cloud", "platform", "")
	r.at("other", "platform", "")
	for _, c := range [][2]string{{"bar-1", "SN1"}, {"bar-2", "SN1"}, {"codec", "SN2"}, {"desk", "SN3"}} {
		r.at(c[0], "", "")
		r.says(c[0], "serial-number", c[1])
	}
	r.says("codec", "ucc-room-id", "R1")
	r.system("room", "", "codec")
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	r.hears("cloud", "ucc-device-id", "d2", "serial-number=SN2")
	r.hears("cloud", "ucc-room-id", "R1")
	r.hears("other", "ucc-device-id", "o3", "serial-number=SN3")
	r.match()
	sc := allApprovalScopes()
	names := func(f storage.ApprovalFilter, sc storage.ApprovalScopes) string {
		var out []string
		for _, a := range r.approvals(f, sc) {
			out = append(out, a.Subject.Name)
		}
		slices.Sort(out)
		return strings.Join(out, " ")
	}
	for _, c := range []struct {
		f    storage.ApprovalFilter
		want string
	}{
		{storage.ApprovalFilter{}, "R1 d1 d2 o3"},
		{storage.ApprovalFilter{Component: "cloud"}, "R1 d1 d2"},
		{storage.ApprovalFilter{Component: "other"}, "o3"},
		// One of two an ambiguous record may be, and the one thing another fits.
		{storage.ApprovalFilter{Component: "bar-2"}, "d1"},
		{storage.ApprovalFilter{Component: r.ids["codec"]}, "d2"},
		{storage.ApprovalFilter{System: "room"}, "R1"},
		{storage.ApprovalFilter{Component: "codec", Upstream: "other"}, ""},
		{storage.ApprovalFilter{Component: "bar-1", Kind: storage.ApprovalFirstMatch}, ""},
	} {
		if got := names(c.f, sc); got != c.want {
			t.Errorf("%+v lists %q, want %q", c.f, got, c.want)
		}
	}
	// Someone who may update the codec alone is shown the item that proposes it,
	// from the codec's page and from the service's, and none of the others.
	mine := scope.Set{SelfIDs: []string{r.ids["codec"]}}
	codec := storage.ApprovalScopes{RelationshipScopes: storage.RelationshipScopes{ComponentRead: all, SystemRead: all, ComponentUpdate: mine, ComponentCommand: mine}, LocationRead: all}
	for ref, want := range map[string]string{"codec": "d2", "cloud": "d2", "bar-1": ""} {
		if got := names(storage.ApprovalFilter{Component: ref}, codec); got != want {
			t.Errorf("the codec's editor asking of %s reads %q, want %q", ref, got, want)
		}
	}
	// One outside the caller's read is not found, the same as one that is not there.
	blind := storage.ApprovalScopes{RelationshipScopes: storage.RelationshipScopes{ComponentRead: mine, ComponentUpdate: mine, ComponentCommand: mine}, LocationRead: all}
	for _, ref := range []string{"cloud", "nowhere"} {
		if _, err := r.gw.ListApprovals(r.ctx, storage.ApprovalFilter{Component: ref}, blind); !errors.Is(err, storage.ErrComponentNotFound) {
			t.Errorf("asking of %s, which is outside the read: %v, want not found", ref, err)
		}
	}
	if _, err := r.gw.ListApprovals(r.ctx, storage.ApprovalFilter{System: "room"}, blind); !errors.Is(err, storage.ErrSystemNotFound) {
		t.Errorf("asking of a system outside the read: %v, want not found", err)
	}
}

// fakeSource is a kind the inbox does not know, as proposed connections will
// be: it plugs in with no change to the inbox.
type fakeSource struct{ decided *[]string }

func (fakeSource) Kinds() []string { return []string{"proposed_connection"} }

func (fakeSource) List(context.Context, pgx.Tx, storage.ApprovalFilter, storage.ApprovalScopes) ([]storage.Approval, error) {
	return []storage.Approval{{ID: "proposed_connection~1", Kind: "proposed_connection", Subject: storage.ApprovalSubject{Kind: "port", Name: "gi1/0/3"},
		Permissions: []storage.LinkRight{{End: "upstream", Permission: "component:update"}}, CanApprove: true}}, nil
}

func (f fakeSource) Decide(_ context.Context, _ *storage.PG, _ pgx.Tx, _ string, d storage.ApprovalDecision, _ bool, _ storage.ApprovalScopes) (storage.ApprovalDone, error) {
	*f.decided = append(*f.decided, d.ID)
	return storage.ApprovalDone{}, nil
}

func TestAnotherKindPlugsIn(t *testing.T) {
	// Serial: it adds a source to the process-wide registry, which every
	// parallel test's inbox list would read while it is there.
	r := newMatchRig(t)
	var decided []string
	storage.AddApprovalSourceForTest(t, fakeSource{decided: &decided})
	items := r.approvals(storage.ApprovalFilter{Kind: "proposed_connection"}, allApprovalScopes())
	if len(items) != 1 || items[0].Subject.Kind != "port" {
		t.Fatalf("the new kind lists %+v", items)
	}
	res, err := r.gw.ApproveApprovals(r.ctx, "", []storage.ApprovalDecision{{ID: items[0].ID}}, allApprovalScopes())
	r.must(err)
	if res[0].Err != nil || !slices.Equal(decided, []string{"proposed_connection~1"}) {
		t.Errorf("approving it: %+v, decided %v", res, decided)
	}
	if r.audits("approve", "approval") != 1 {
		t.Errorf("%d approve audit rows, want one", r.audits("approve", "approval"))
	}
}

// An item waits since the match first found what it says, so the time does
// not jump each time the match looks at the record again and finds the same.
func TestAnItemWaitsSinceItsFindingFirstStood(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	start := time.Now().UTC().Truncate(time.Second)
	storagetest.StopClock(t, r.dsn, start)
	r.at("cloud", "platform", "")
	for _, c := range []string{"codec-1", "codec-2", "codec-3"} {
		r.at(c, "", "")
		r.says(c, "serial-number", "SN1")
	}
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	r.matchAndApprove()
	if first := r.only("three have it").ProposedAt; !first.Equal(start) {
		t.Fatalf("the item waits since %v, want %v", first, start)
	}
	storagetest.StopClock(t, r.dsn, start.Add(time.Minute))
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	r.says("codec-1", "serial-number", "SN1")
	r.at("panel-1", "", "")
	r.says("panel-1", "serial-number", "SN9")
	r.typed("codec-2", "mac-address", "02:00:00:00:00:02")
	r.matchAndApprove()
	if again := r.only("the same three").ProposedAt; !again.Equal(start) {
		t.Errorf("the same finding waits since %v, want %v, when it first stood", again, start)
	}
	storagetest.StopClock(t, r.dsn, start.Add(2*time.Minute))
	r.at("codec-4", "", "")
	r.says("codec-4", "serial-number", "SN1")
	r.matchAndApprove()
	if moved := r.only("four have it"); !moved.ProposedAt.Equal(start.Add(2 * time.Minute)) {
		t.Errorf("a new finding (%v) waits since %v, want %v", choiceNames(moved), moved.ProposedAt, start.Add(2*time.Minute))
	}
}

// A linked record whose component's only matching value came in through that
// same link does not count that component as a candidate, so another that
// says the value of itself makes a link move, not an ambiguous match.
func TestALinkedRecordIsNotItsOwnCandidate(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("cloud", "platform", "")
	r.at("codec-1", "", "")
	r.at("codec-2", "", "")
	r.typed("codec-1", "serial-number", "SN1")
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	r.matchAndApprove()
	r.wantLink("by its own serial number", "cloud", "d1", "codec-1 by proposal")
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	// codec-1 no longer says it, so its only SN1 is what d1 sends through its link.
	_, err := r.conn.Exec(r.ctx, `delete from match_value where component_id = $1`, r.ids["codec-1"])
	r.must(err)
	r.says("codec-2", "serial-number", "SN1")
	r.matchAndApprove()
	r.wantLink("the link stays", "cloud", "d1", "codec-1 by proposal")
	r.wantFound("codec-2 alone says it", "cloud", "d1", storage.MatchMatched, 1)
	if a := r.only("codec-2 alone says it"); a.Kind != storage.ApprovalLinkMove || !slices.Equal(choiceNames(a), []string{"codec-2"}) {
		t.Errorf("the item is %s naming %v, want a link move to codec-2", a.Kind, choiceNames(a))
	}
}

// An item names only the locations the caller may read (#3761): a caller who
// may update the service and its choices, and may not read where they are,
// sees the item with no location.
func TestAnItemNamesOnlyTheLocationsTheCallerMayRead(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.location("exec-floor", "")
	r.at("cloud", "platform", "")
	r.at("codec-1", "", "exec-floor")
	r.at("codec-2", "", "exec-floor")
	r.says("codec-1", "serial-number", "SN1")
	r.says("codec-2", "serial-number", "SN1")
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	r.matchAndApprove()
	if a := r.only("two have it"); len(a.Locations) != 1 || a.Locations[0].Name != "exec-floor" {
		t.Fatalf("with location read the item is at %+v, want exec-floor", a.Locations)
	}
	blind := storage.ApprovalScopes{RelationshipScopes: allRelScopes()}
	got := r.approvals(storage.ApprovalFilter{}, blind)
	if len(got) != 1 || len(got[0].Locations) != 0 {
		t.Errorf("with no location read the caller sees %+v, want the item with no location", got)
	}
}

// A rejection answers one finding: once the match finds something else, the
// rejection goes, so the same finding coming back later waits again.
func TestARejectionEndsWithTheFindingItAnswered(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("cloud", "platform", "")
	for _, c := range []string{"codec-1", "codec-2", "codec-3"} {
		r.at(c, "", "")
	}
	r.says("codec-1", "serial-number", "SN1")
	r.says("codec-2", "serial-number", "SN1")
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	r.matchAndApprove()
	a := r.only("two have it")
	res, err := r.gw.RejectApprovals(r.ctx, "", []string{a.ID}, allApprovalScopes())
	r.must(err)
	if res[0].Err != nil {
		t.Fatalf("reject: %v", res[0].Err)
	}
	r.none("rejected")
	r.says("codec-3", "serial-number", "SN1")
	r.matchAndApprove()
	r.only("a third has it")
	r.says("codec-3", "serial-number", "SN9")
	r.matchAndApprove()
	if b := r.only("back to the two"); !slices.Equal(choiceNames(b), []string{"codec-1", "codec-2"}) {
		t.Errorf("the item came back naming %v, want the two", choiceNames(b))
	}
}

// An id whose record value decodes to a NUL, or to bytes that are not UTF-8,
// is not an item: it is refused as not found, and the rest of the batch still
// goes through.
func TestAnItemIDThatIsNotTextIsNotFound(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("cloud", "platform", "")
	r.at("codec-1", "", "")
	r.at("codec-2", "", "")
	r.says("codec-1", "serial-number", "SN1")
	r.says("codec-2", "serial-number", "SN1")
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	r.matchAndApprove()
	a := r.only("two have it")
	parts := strings.Split(a.ID, "~")
	nul, bad := slices.Clone(parts), slices.Clone(parts)
	nul[3], bad[3] = "AA", "_w"
	res, err := r.gw.ApproveApprovals(r.ctx, "", []storage.ApprovalDecision{
		{ID: strings.Join(nul, "~"), Choice: r.ids["codec-1"]},
		{ID: strings.Join(bad, "~"), Choice: r.ids["codec-1"]},
		{ID: a.ID, Choice: r.ids["codec-1"]},
	}, allApprovalScopes())
	r.must(err)
	if !errors.Is(res[0].Err, storage.ErrApprovalNotFound) || !errors.Is(res[1].Err, storage.ErrApprovalNotFound) || res[2].Err != nil {
		t.Errorf("the batch: %+v, want the two bad ids not found and the good one approved", res)
	}
	r.wantLink("the good one approved", "cloud", "d1", "codec-1 by proposal")
}

// A choice is the uuid of one of the item's candidates, never a name (#3835):
// a uuid has no second reading, so two candidates that share a name, a
// candidate the caller cannot see and a name nothing has never need telling
// apart. A candidate's name, or the uuid of a thing that is not one of this
// item's candidates, is refused as no choice.
func TestAChoiceIsACandidatesUUIDOnly(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("cloud", "platform", "")
	r.at("codec-1", "", "")
	r.at("codec-2", "", "")
	r.at("codec-3", "", "")
	r.says("codec-1", "serial-number", "SN1")
	r.says("codec-2", "serial-number", "SN1")
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	r.matchAndApprove()
	a := r.only("two have it")
	if res := r.approve(a.ID, "codec-2"); !errors.Is(res.Err, storage.ErrApprovalChoice) {
		t.Errorf("choosing a candidate by its name: %v, want refused as no choice", res.Err)
	}
	if res := r.approve(a.ID, r.ids["codec-3"]); !errors.Is(res.Err, storage.ErrApprovalChoice) {
		t.Errorf("choosing the uuid of a thing that is not a candidate: %v, want refused as no choice", res.Err)
	}
	r.wantLink("refused", "cloud", "d1", "")
	if res := r.approve(a.ID, r.ids["codec-2"]); res.Err != nil {
		t.Fatalf("choosing codec-2 by its uuid: %v", res.Err)
	}
	r.wantLink("chosen by uuid", "cloud", "d1", "codec-2 by proposal")
}

// A choice holding a NUL, or bytes that are not UTF-8, is no uuid: it is
// refused as no choice, and the rest of the batch still goes through.
func TestAChoiceThatIsNotTextNamesNothing(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("cloud", "platform", "")
	for _, c := range []string{"codec-1", "codec-2", "panel-1", "panel-2"} {
		r.at(c, "", "")
	}
	r.says("codec-1", "serial-number", "SN1")
	r.says("codec-2", "serial-number", "SN1")
	r.says("panel-1", "serial-number", "SN2")
	r.says("panel-2", "serial-number", "SN2")
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	r.hears("cloud", "ucc-device-id", "d2", "serial-number=SN2")
	r.matchAndApprove()
	ids := map[string]string{}
	for _, a := range r.approvals(storage.ApprovalFilter{}, allApprovalScopes()) {
		ids[a.Subject.Name] = a.ID
	}
	res, err := r.gw.ApproveApprovals(r.ctx, "", []storage.ApprovalDecision{
		{ID: ids["d1"], Choice: "codec-1\x00"},
		{ID: ids["d1"], Choice: "codec-\xff"},
		{ID: ids["d2"], Choice: r.ids["panel-2"]},
	}, allApprovalScopes())
	r.must(err)
	if !errors.Is(res[0].Err, storage.ErrApprovalChoice) || !errors.Is(res[1].Err, storage.ErrApprovalChoice) || res[2].Err != nil {
		t.Errorf("the batch: %+v, want the two bad choices refused and the good one approved", res)
	}
	r.wantLink("the bad choices refused", "cloud", "d1", "")
	r.wantLink("the good one approved", "cloud", "d2", "panel-2 by proposal")
}

// Names are unique only within a placement, so two candidates may share one:
// the name is refused, as every name is, and each is chosen by its uuid.
func TestTwoCandidatesThatShareANameAreChosenByUUID(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.location("room-a", "")
	r.location("room-b", "")
	r.at("cloud", "platform", "")
	r.at("codec", "", "room-a")
	a := r.ids["codec"]
	r.says("codec", "serial-number", "SN1")
	r.at("codec", "", "room-b")
	r.says("codec", "serial-number", "SN1")
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	r.matchAndApprove()
	item := r.only("two named codec have it")
	if res := r.approve(item.ID, "codec"); !errors.Is(res.Err, storage.ErrApprovalChoice) {
		t.Errorf("choosing a name two candidates share: %v", res.Err)
	}
	r.wantLink("refused", "cloud", "d1", "")
	if res := r.approve(item.ID, a); res.Err != nil {
		t.Fatalf("choosing room-a's codec by uuid: %v", res.Err)
	}
	if n := r.count(`select count(*) from manages_relationship where ended_at is null and downstream_component_id = $1`, a); n != 1 {
		t.Errorf("room-a's codec has %d links, want the one chosen", n)
	}
}

// A choice counts only among the candidates the caller may read: a hidden
// candidate's uuid is refused as no choice, the same as its name or a name
// nothing has, so guessing does not find what the item leaves out.
func TestAChoiceNamesOnlyACandidateTheCallerMayRead(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("cloud", "platform", "")
	for _, c := range []string{"codec-1", "codec-2", "exec-codec"} {
		r.at(c, "", "")
		r.says(c, "serial-number", "SN1")
	}
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	r.matchAndApprove()
	some := scope.Set{SelfIDs: []string{r.ids["cloud"], r.ids["codec-1"], r.ids["codec-2"]}}
	sc := storage.ApprovalScopes{RelationshipScopes: storage.RelationshipScopes{ComponentRead: some, SystemRead: some,
		ComponentUpdate: all, SystemUpdate: all, ComponentCommand: all}, LocationRead: all}
	got := r.approvals(storage.ApprovalFilter{}, sc)
	if len(got) != 1 || len(got[0].Choices) != 2 {
		t.Fatalf("the reader of two sees %+v, want one item naming two", got)
	}
	res, err := r.gw.ApproveApprovals(r.ctx, "", []storage.ApprovalDecision{
		{ID: got[0].ID, Choice: "exec-codec"},
		{ID: got[0].ID, Choice: "no-such-codec"},
		{ID: got[0].ID, Choice: r.ids["exec-codec"]},
	}, sc)
	r.must(err)
	if !errors.Is(res[0].Err, storage.ErrApprovalChoice) || !errors.Is(res[1].Err, storage.ErrApprovalChoice) || !errors.Is(res[2].Err, storage.ErrApprovalChoice) {
		t.Errorf("a hidden candidate's name: %v; a name nothing has: %v; a hidden candidate's uuid: %v; want each refused as no choice", res[0].Err, res[1].Err, res[2].Err)
	}
	r.wantLink("refused", "cloud", "d1", "")
}

// An item whose record fits more things than the match keeps says so (more),
// so no surface has to know how many the match keeps.
func TestAnItemSaysWhenTheMatchFoundMoreThanItNames(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("cloud", "platform", "")
	for i := range storage.MatchCountedMost + 1 {
		c := "codec-" + strconv.Itoa(i)
		r.at(c, "", "")
		r.says(c, "serial-number", "SN1")
	}
	r.at("panel-1", "", "")
	r.at("panel-2", "", "")
	r.says("panel-1", "serial-number", "SN2")
	r.says("panel-2", "serial-number", "SN2")
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	r.hears("cloud", "ucc-device-id", "d2", "serial-number=SN2")
	r.matchAndApprove()
	items := r.approvals(storage.ApprovalFilter{}, allApprovalScopes())
	if len(items) != 2 {
		t.Fatalf("%d items, want two", len(items))
	}
	for _, a := range items {
		switch a.Subject.Name {
		case "d1":
			if !a.More || len(a.Choices) != storage.MatchCountedMost {
				t.Errorf("d1 names %d (more: %v), want the %d kept and more", len(a.Choices), a.More, storage.MatchCountedMost)
			}
		case "d2":
			if a.More || len(a.Choices) != 2 {
				t.Errorf("d2 names %d (more: %v), want both and no more", len(a.Choices), a.More)
			}
		}
	}
}

// moveRig is a record linked to codec-1 that the match now finds codec-2 for:
// one link move waits.
func moveRig(t *testing.T) (*matchRig, storage.Approval) {
	t.Helper()
	r := newMatchRig(t)
	r.at("cloud", "platform", "")
	for _, c := range []string{"codec-1", "codec-2", "codec-3"} {
		r.at(c, "", "")
	}
	r.says("codec-1", "serial-number", "SN1")
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	r.matchAndApprove()
	r.says("codec-1", "serial-number", "SN9")
	r.says("codec-2", "serial-number", "SN1")
	r.matchAndApprove()
	return r, r.only("the serial number moved")
}

// An item with one choice takes no other: a choice that is not its one
// target is refused before anything is written, a NUL included, and its own
// target, which the console sends, goes through.
func TestAnItemWithOneChoiceTakesThatOneOrNone(t *testing.T) {
	t.Parallel()
	r, a := moveRig(t)
	for _, choice := range []string{"\x00", "codec-\xff", r.ids["codec-3"]} {
		if res := r.approve(a.ID, choice); !errors.Is(res.Err, storage.ErrApprovalChoice) {
			t.Errorf("choice %q on a link move: %v, want it refused as no choice", choice, res.Err)
		}
	}
	r.wantLink("the stray choices refused", "cloud", "d1", "codec-1 by proposal")
	if res := r.approve(a.ID, r.ids["codec-2"]); res.Err != nil {
		t.Fatalf("its own target: %v", res.Err)
	}
	r.wantLink("approved", "cloud", "d1", "codec-2 by proposal")
}

// An item names the link it ends: when a person changes that link after the
// list was read, approving the item read before is refused, rather than
// ending a link the admin was never shown. The match proposes the move again,
// from the new link, and that one goes through.
func TestAMoveWhoseLinkChangedSinceItWasReadIsRefused(t *testing.T) {
	t.Parallel()
	r, a := moveRig(t)
	r.must(r.gw.EndRelationship(r.ctx, "", r.relationship("manages_relationship", "cloud", "d1"), allRelScopes()))
	_, err := r.gw.CreateRelationship(r.ctx, "", storage.RelationshipSpec{Type: "manages", Upstream: "cloud", DownstreamKind: "component",
		Downstream: "codec-3", Key: "ucc-device-id", Value: "d1"}, allRelScopes())
	r.must(err)
	if res := r.approve(a.ID, ""); !errors.Is(res.Err, storage.ErrApprovalChanged) {
		t.Errorf("approving the move read before the link changed: %v, want it refused as changed", res.Err)
	}
	r.wantLink("the stale approval refused", "cloud", "d1", "codec-3 by hand")
	r.none("before the match looks at the new link")
	r.match()
	b := r.only("read again")
	if b.Current == nil || b.Current.Name != "codec-3" {
		t.Fatalf("read again, the move is %+v, want it to end the link to codec-3", b)
	}
	if res := r.approve(b.ID, ""); res.Err != nil {
		t.Fatalf("approving the item read again: %v", res.Err)
	}
	r.wantLink("approved", "cloud", "d1", "codec-2 by proposal")
}

// The location filter searches every item, not only the newest the list
// holds: an older item in the west still lists when more than the list holds
// wait in the east.
func TestALocationFilterSearchesPastTheNewestTheListHolds(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.location("east", "")
	r.location("west", "")
	r.at("cloud", "platform", "")
	r.at("w1", "", "west")
	r.at("w2", "", "west")
	r.says("w1", "serial-number", "SN-W")
	r.says("w2", "serial-number", "SN-W")
	r.hears("cloud", "ucc-device-id", "dw", "serial-number=SN-W")
	r.matchAndApprove()
	n := storage.ApprovalsMost + 1
	rows, err := r.conn.Query(r.ctx, `insert into component (name, location_id, product_id)
		select 'e-' || g || '-' || p, $1, (select product_id from component where id = $3)
		from generate_series(1, $2::int) g, unnest(array['a', 'b']) p returning id::text, name`, r.ids["east"], n, r.ids["w1"])
	r.must(err)
	b := storage.IngestBatch{BatchID: r.next(), Writer: storage.PushWriter()}
	now := time.Now()
	for rows.Next() {
		var id, name string
		r.must(rows.Scan(&id, &name))
		serial := "SN-" + strings.TrimSuffix(strings.TrimSuffix(name, "-a"), "-b")
		b.Properties = append(b.Properties, storage.PropertySampleWrite{OwnerKind: "component", OwnerID: id, Key: "serial-number", Value: serial, TS: now})
	}
	r.must(rows.Err())
	for g := 1; g <= n; g++ {
		v := fmt.Sprintf("de-%d", g)
		b.Records = append(b.Records, storage.ServiceRecordWrite{ServiceID: r.ids["cloud"], Key: "ucc-device-id", Value: v,
			Fields: map[string]string{"serial-number": fmt.Sprintf("SN-e-%d", g)}})
		b.Unmatched = append(b.Unmatched, storage.UnmatchedRecordWrite{ManagedByID: r.ids["cloud"], Key: "ucc-device-id", Value: v, Count: 1, FirstAt: now, LastAt: now})
	}
	_, err = r.gw.LandBatch(r.ctx, b)
	r.must(err)
	r.matchAndApprove()
	if all := r.approvals(storage.ApprovalFilter{}, allApprovalScopes()); len(all) != storage.ApprovalsMost {
		t.Fatalf("%d items list, want the newest %d", len(all), storage.ApprovalsMost)
	}
	west := r.approvals(storage.ApprovalFilter{Location: "west"}, allApprovalScopes())
	if len(west) != 1 || west[0].Subject.Name != "dw" {
		t.Errorf("west lists %d items, want dw alone", len(west))
	}
}

// An approval takes the record's rows in the matching pass's order: its
// unmatched record first, then what the pass keeps for it (writeMatches). So
// when a pass holds the unmatched record, the approval waits holding nothing
// the pass wants next, rather than the two deadlocking.
func TestAnApprovalTakesTheRecordsRowsInThePasssOrder(t *testing.T) {
	t.Parallel()
	r := newMatchRig(t)
	r.at("cloud", "platform", "")
	r.at("codec-1", "", "")
	r.at("codec-2", "", "")
	r.says("codec-1", "serial-number", "SN1")
	r.says("codec-2", "serial-number", "SN1")
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	r.matchAndApprove()
	a := r.only("two have it")

	// The pass's side: the unmatched record FOR UPDATE, as writeMatches takes it.
	pass, err := r.conn.Begin(r.ctx)
	r.must(err)
	defer func() { _ = pass.Rollback(r.ctx) }()
	if n, err := pass.Exec(r.ctx, `select 1 from unmatched_record where upstream_component_id = $1 and value = 'd1' for update`, r.ids["cloud"]); err != nil || n.RowsAffected() != 1 {
		t.Fatalf("hold the unmatched record: %v (%d rows)", err, n.RowsAffected())
	}
	done := make(chan storage.ApprovalResult, 1)
	go func() {
		res, err := r.gw.ApproveApprovals(r.ctx, "", []storage.ApprovalDecision{{ID: a.ID, Choice: r.ids["codec-1"]}}, allApprovalScopes())
		if err != nil {
			res = []storage.ApprovalResult{{Err: err}}
		}
		done <- res[0]
	}()
	deadline := time.Now().Add(10 * time.Second)
	for !waitsOnTx(t, pass) {
		if time.Now().After(deadline) {
			t.Fatal("the approval never waited on the unmatched record the pass holds")
		}
		time.Sleep(20 * time.Millisecond)
	}
	// Blocked there, the approval must hold no service_record row the pass
	// wants next.
	if _, err := pass.Exec(r.ctx, `select 1 from service_record where service_id = $1 and value = 'd1' for update nowait`, r.ids["cloud"]); err != nil {
		t.Fatalf("the approval held the record's service_record row while it waited on its unmatched record: the pass would deadlock with it: %v", err)
	}
	r.must(pass.Rollback(r.ctx))
	select {
	case res := <-done:
		if res.Err != nil {
			t.Fatalf("approve once the pass let go: %v", res.Err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("the approval never went through once the pass let go")
	}
	r.wantLink("approved", "cloud", "d1", "codec-1 by proposal")
}

// An item's id names nothing its reader may not read: a move whose new
// target and current link sit outside the caller's read lists without either
// one's uuid, in its id as in the rest of it. Approved by one who may read
// both, the same id still goes through.
func TestAnItemIDNamesNothingTheCallerMayNotRead(t *testing.T) {
	t.Parallel()
	r, _ := moveRig(t)
	link := r.relationship("manages_relationship", "cloud", "d1")
	cloud := scope.Set{SelfIDs: []string{r.ids["cloud"]}}
	sc := storage.ApprovalScopes{RelationshipScopes: storage.RelationshipScopes{ComponentRead: cloud, SystemRead: cloud,
		ComponentUpdate: all, SystemUpdate: all, ComponentCommand: all}, LocationRead: all}
	got := r.approvals(storage.ApprovalFilter{}, sc)
	if len(got) != 1 || len(got[0].Choices) != 0 || !got[0].CurrentHidden || got[0].CanApprove {
		t.Fatalf("the reader of the service alone sees %+v, want one move naming neither end", got)
	}
	for name, id := range map[string]string{"codec-1": r.ids["codec-1"], "codec-2": r.ids["codec-2"], "the live link": link} {
		if strings.Contains(got[0].ID, id) {
			t.Errorf("the item's id %q carries %s's uuid, which its reader may not read", got[0].ID, name)
		}
	}
	if res := r.approve(got[0].ID, ""); res.Err != nil {
		t.Fatalf("approving by the same id, reading both ends: %v", res.Err)
	}
	r.wantLink("approved", "cloud", "d1", "codec-2 by proposal")
}

// An item is the record's own key, by uuid, never its key's name: once an
// operator's property type of the same name shadows the shipped one, a
// record kept under the shipped key still lists described by its own finding,
// and approving it is refused as a key no longer in effect, rather than
// ending its link and linking a record under the operator's key.
func TestAnItemKeepsToItsRecordsOwnKey(t *testing.T) {
	t.Parallel()
	r, _ := moveRig(t)
	var shipped, local string
	r.must(r.conn.QueryRow(r.ctx, `select id::text from property_type_in_effect() where name = 'ucc-device-id'`).Scan(&shipped))
	// The console refuses a local row of a shipped name, so the twin is
	// written past that trigger: the state a builtin row seeded under a name
	// an operator already holds reaches, as catalog_key_e2e_test.go builds it.
	_, err := r.conn.Exec(r.ctx, `set session_replication_role = replica`)
	r.must(err)
	r.must(r.conn.QueryRow(r.ctx, `insert into property_type select (jsonb_populate_record(null::property_type,
			to_jsonb(t) || jsonb_build_object('id', gen_random_uuid(), 'namespace', 'local', 'official', false))).*
		from property_type t where t.id = $1 returning id::text`, shipped).Scan(&local))
	_, err = r.conn.Exec(r.ctx, `set session_replication_role = origin`)
	r.must(err)
	var inEffect string
	r.must(r.conn.QueryRow(r.ctx, `select id::text from property_type_in_effect() where name = 'ucc-device-id'`).Scan(&inEffect))
	if inEffect != local {
		t.Fatalf("the operator's ucc-device-id does not shadow the shipped one")
	}
	a := r.only("the key is shadowed")
	if a.Kind != storage.ApprovalLinkMove || a.Subject.Key != "ucc-device-id" || len(a.Choices) != 1 || a.Choices[0].Name != "codec-2" {
		t.Fatalf("the item is %+v, want the move to codec-2 under its own key", a)
	}
	if res := r.approve(a.ID, ""); !errors.Is(res.Err, storage.ErrRecordKeyNotInEffect) {
		t.Errorf("approving a record under a shadowed key: %v, want it refused as a key not in effect", res.Err)
	}
	r.wantLink("refused", "cloud", "d1", "codec-1 by proposal")
	if n := r.count(`select count(*) from manages_relationship where key_id = $1`, local); n != 0 {
		t.Errorf("%d links under the operator's key, want none", n)
	}
}

// busySource is a kind whose decision always finds the slot it fills changing.
type busySource struct{ fakeSource }

func (b busySource) Decide(ctx context.Context, p *storage.PG, tx pgx.Tx, actor string, d storage.ApprovalDecision, approve bool, sc storage.ApprovalScopes) (storage.ApprovalDone, error) {
	_, _ = b.fakeSource.Decide(ctx, p, tx, actor, d, approve, sc)
	return storage.ApprovalDone{}, storage.ErrFillSlotBusy
}

// One whose slot never holds still is refused as changed, like any item that is no
// longer what was shown, and the item after it is still decided.
func TestAnApprovalWhoseSlotNeverHoldsStillIsRefusedAsChanged(t *testing.T) {
	// Serial: it adds a source to the process-wide registry, as TestAnotherKindPlugsIn does.
	r := newMatchRig(t)
	var tries []string
	storage.AddApprovalSourceForTest(t, busySource{fakeSource{decided: &tries}})
	res, err := r.gw.ApproveApprovals(r.ctx, "", []storage.ApprovalDecision{{ID: "proposed_connection~1"}, {ID: "proposed_connection~2"}}, allApprovalScopes())
	r.must(err)
	for _, one := range res {
		if !errors.Is(one.Err, storage.ErrApprovalChanged) {
			t.Errorf("%s: %v, want it refused as changed", one.ID, one.Err)
		}
	}
	if len(res) != 2 || len(tries) <= 2 {
		t.Errorf("%d results after %d tries, want both items tried more than once", len(res), len(tries))
	}
}
