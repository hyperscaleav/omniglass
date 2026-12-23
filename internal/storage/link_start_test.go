package storage_test

import (
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// When a link starts (#3889). An approved link counts from when the match first
// proposed that same thing for that record, not from the approval, so a
// component shows what the platform reported while the proposal waited. It never
// reaches back past an earlier link of the record.

// startRig is a platform, three codecs, and a clock each test moves by days.
type startRig struct {
	*matchRig
	day0 time.Time
}

func newStartRig(t *testing.T) *startRig {
	r := &startRig{matchRig: newMatchRig(t), day0: time.Now().UTC().Truncate(time.Second)}
	r.day(0)
	r.at("cloud", "platform", "")
	for _, c := range []string{"codec-1", "codec-2", "codec-3"} {
		r.at(c, "", "")
	}
	return r
}

// day stops the database's clock n days into the test.
func (r *startRig) day(n int) {
	r.t.Helper()
	storagetest.StopClock(r.t, r.dsn, r.day0.Add(time.Duration(n)*24*time.Hour))
}

// span is a record's link to a component: when it starts and ends, zero while
// live.
func (r *startRig) span(value, component string) (from, to time.Time) {
	r.t.Helper()
	var end *time.Time
	r.must(r.conn.QueryRow(r.ctx, `select created_at, ended_at from manages_relationship where value = $1 and downstream_component_id = $2 order by created_at desc limit 1`,
		value, r.ids[component]).Scan(&from, &end))
	if end != nil {
		to = *end
	}
	return from, to
}

func (r *startRig) wantSpan(when, value, component string, from, to int) {
	r.t.Helper()
	gotFrom, gotTo := r.span(value, component)
	if d := r.dayOf(gotFrom); d != from {
		r.t.Errorf("%s: %s on %s starts on day %d, want %d", when, value, component, d, from)
	}
	if d := r.dayOf(gotTo); d != to {
		r.t.Errorf("%s: %s on %s ends on day %d, want %d (-1 is live)", when, value, component, d, to)
	}
}

// dayOf is a time as a day of the test, -1 for none.
func (r *startRig) dayOf(at time.Time) int {
	if at.IsZero() {
		return -1
	}
	return int(at.Sub(r.day0).Round(time.Hour) / (24 * time.Hour))
}

func (r *startRig) hand(value, component string) *storage.Relationship {
	r.t.Helper()
	rel, err := r.gw.CreateRelationship(r.ctx, "", storage.RelationshipSpec{Type: "manages", Upstream: "cloud", DownstreamKind: "component",
		Downstream: component, Key: "ucc-device-id", Value: value}, allRelScopes())
	r.must(err)
	return rel
}

func (r *startRig) end(value, component string) {
	r.t.Helper()
	var id string
	r.must(r.conn.QueryRow(r.ctx, `select id::text from manages_relationship where value = $1 and downstream_component_id = $2 and ended_at is null`, value, r.ids[component]).Scan(&id))
	r.must(r.gw.EndRelationship(r.ctx, "", id, allRelScopes()))
}

// approveOnly approves the one item that waits.
func (r *startRig) approveOnly(when, choice string) {
	r.t.Helper()
	if choice != "" {
		choice = r.ids[choice]
	}
	if res := r.approve(r.only(when).ID, choice); res.Err != nil {
		r.t.Fatalf("%s: %v", when, res.Err)
	}
}

// Approved on day 3 for a proposal from day 0, a link starts on day 0. When the
// match changed its answer on day 2, it starts then. The match running again in
// between changes nothing, and the audit rows name the start.
func TestAnApprovedLinkStartsWhenItWasProposed(t *testing.T) {
	t.Parallel()
	r := newStartRig(t)
	r.day(0)
	r.says("codec-1", "serial-number", "SN1")
	r.says("codec-2", "serial-number", "SN2")
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	r.hears("cloud", "ucc-device-id", "d2", "serial-number=SN2")
	r.match()
	r.day(1)
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1", "mac-address=02:00:00:00:00:01")
	r.match()
	r.day(2)
	r.says("codec-2", "serial-number", "SN9")
	r.says("codec-3", "serial-number", "SN2")
	r.match()
	r.day(3)
	r.matchAndApprove()
	r.wantSpan("proposed on day 0", "d1", "codec-1", 0, -1)
	r.wantSpan("the answer changed on day 2", "d2", "codec-3", 2, -1)
	var approvals, creates int
	r.must(r.conn.QueryRow(r.ctx, `select count(*) filter (where verb = 'approve' and resource = 'approval'), count(*) filter (where verb = 'create' and resource = 'relationship')
		from audit_log a join manages_relationship m on m.id::text = coalesce(a.new->>'relationship_id', a.resource_id)
		where (a.new->>'start')::timestamptz = m.created_at`).Scan(&approvals, &creates))
	if approvals != 2 || creates != 2 {
		t.Errorf("%d approvals and %d creates name the link's start, want 2 of each", approvals, creates)
	}
}

// Of several choices, the link starts when the one chosen first became one of
// them.
func TestAChosenLinkStartsWhenItsChoiceAppeared(t *testing.T) {
	t.Parallel()
	for choice, day := range map[string]int{"codec-1": 0, "codec-3": 2} {
		t.Run(choice, func(t *testing.T) {
			t.Parallel()
			r := newStartRig(t)
			r.day(0)
			r.says("codec-1", "serial-number", "SN1")
			r.says("codec-2", "serial-number", "SN1")
			r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
			r.match()
			r.day(2)
			r.says("codec-3", "serial-number", "SN1")
			r.match()
			r.day(3)
			r.approveOnly("three have it", choice)
			r.wantSpan("chosen on day 3", "d1", choice, day, -1)
		})
	}
}

// A link never reaches back past an earlier link of its record, of either type.
func TestAnApprovedLinkNeverOverlapsAnEarlierOne(t *testing.T) {
	t.Parallel()
	r := newStartRig(t)
	r.system("room", "")
	r.day(0)
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	r.hears("cloud", "ucc-device-id", "d2", "serial-number=SN2")
	manages := r.hand("d1", "codec-2")
	schedules, err := r.gw.CreateRelationship(r.ctx, "", storage.RelationshipSpec{Type: "schedules", Upstream: "cloud", DownstreamKind: "system",
		Downstream: "room", Key: "ucc-device-id", Value: "d2"}, allRelScopes())
	r.must(err)
	r.day(1)
	r.says("codec-1", "serial-number", "SN1")
	r.says("codec-3", "serial-number", "SN2")
	r.match()
	r.day(2)
	r.must(r.gw.EndRelationship(r.ctx, "", manages.ID, allRelScopes()))
	r.must(r.gw.EndRelationship(r.ctx, "", schedules.ID, allRelScopes()))
	r.day(3)
	r.matchAndApprove()
	r.wantSpan("d1 was managed until day 2", "d1", "codec-1", 2, -1)
	r.wantSpan("d2 was scheduled until day 2", "d2", "codec-3", 2, -1)
}

// A move starts when it was proposed, and the old link ends then: the two meet,
// with no overlap and no gap. A link a person made after the match had its
// answer is where that move was first proposed.
func TestAMoveStartsWhereTheOldLinkEnds(t *testing.T) {
	t.Parallel()
	r := newStartRig(t)
	r.at("codec-4", "", "")
	r.day(0)
	r.says("codec-1", "serial-number", "SN1")
	r.says("codec-3", "serial-number", "SN3")
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	r.hears("cloud", "ucc-device-id", "d3", "serial-number=SN3")
	r.match()
	r.day(1)
	r.hand("d3", "codec-4")
	r.matchAndApprove() // d1 to codec-1
	r.day(2)
	r.says("codec-1", "serial-number", "SN9")
	r.says("codec-2", "serial-number", "SN1")
	r.match()
	r.day(4)
	for _, a := range r.approvals(storage.ApprovalFilter{Kind: storage.ApprovalLinkMove}, allApprovalScopes()) {
		r.must(r.approve(a.ID, "").Err)
	}
	r.wantSpan("moved off", "d1", "codec-1", 0, 2)
	r.wantSpan("moved to", "d1", "codec-2", 2, -1)
	r.wantSpan("moved off", "d3", "codec-4", 1, 1)
	r.wantSpan("moved to", "d3", "codec-3", 1, -1)
}

// A re-point is the same between two records: the old record's link ends where
// the new one's starts.
func TestARePointStartsWhereTheOldRecordEnds(t *testing.T) {
	t.Parallel()
	r := newStartRig(t)
	r.day(0)
	r.says("codec-1", "serial-number", "SN1")
	r.hears("cloud", "ucc-device-id", "old", "serial-number=SN1")
	r.matchAndApprove()
	r.day(2)
	r.hears("cloud", "ucc-device-id", "new", "serial-number=SN1")
	r.match()
	r.day(3)
	r.approveOnly("a new ID", "")
	r.wantSpan("the old ID", "old", "codec-1", 0, 2)
	r.wantSpan("the new ID", "new", "codec-1", 2, -1)
}

// A link made by hand starts when it is made, unless it is the very one that
// waits. A proposal a person rejected does not wait.
func TestALinkByHandStartsWhenItIsMadeUnlessItWaited(t *testing.T) {
	t.Parallel()
	r := newStartRig(t)
	r.day(0)
	for i, c := range []string{"codec-1", "codec-2"} {
		r.says(c, "serial-number", []string{"SN1", "SN2"}[i])
	}
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	r.hears("cloud", "ucc-device-id", "d2", "serial-number=SN2")
	r.hears("cloud", "ucc-device-id", "d3")
	r.match()
	r.day(1)
	for _, a := range r.approvals(storage.ApprovalFilter{}, allApprovalScopes()) {
		if a.Subject.Name == "d2" {
			_, err := r.gw.RejectApprovals(r.ctx, "", []string{a.ID}, allApprovalScopes())
			r.must(err)
		}
	}
	r.day(3)
	r.hand("d1", "codec-1")
	r.hand("d2", "codec-2")
	r.hand("d3", "codec-3")
	r.wantSpan("the one that waited", "d1", "codec-1", 0, -1)
	r.wantSpan("the rejected one", "d2", "codec-2", 3, -1)
	r.wantSpan("nothing waited", "d3", "codec-3", 3, -1)
	r.day(4)
	r.end("d1", "codec-1")
	r.wantSpan("ended by a person", "d1", "codec-1", 0, 4)
	r.day(5)
	r.hand("d1", "codec-3")
	r.wantSpan("another by hand", "d1", "codec-3", 5, -1)
}

// Two records of one service on one component are not proposed, so the time
// they shared it does not count once one of them goes.
func TestALinkDoesNotStartWhileNothingWasProposed(t *testing.T) {
	t.Parallel()
	r := newStartRig(t)
	r.day(0)
	r.says("codec-1", "serial-number", "SN1")
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	r.hears("cloud", "ucc-device-id", "d2", "serial-number=SN1")
	r.match()
	r.none("two records on one component")
	r.day(2)
	r.hears("cloud", "ucc-device-id", "d2", "serial-number=SN8")
	r.match()
	r.day(3)
	r.approveOnly("one is left", "")
	r.wantSpan("proposed on day 2", "d1", "codec-1", 2, -1)
}
