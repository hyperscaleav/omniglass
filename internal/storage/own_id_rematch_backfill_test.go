package storage_test

import (
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/db"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The one-time backfill that has the match look again at every record it
// found something for (#4038). Before this release a record's own ID counted
// when it came through another platform's link, so a room record could be
// proposed for a room only another platform calls by that ID. The rule change
// alone marks nothing due, so the backfill does. Driven from the embedded
// migration text, so the test runs the statement the migration applies.
const ownIDBackfill = "migrations/20261224120000_rematch_records_by_own_id.sql"

func TestTheOwnIDBackfillWithdrawsAnOldRuleProposal(t *testing.T) {
	t.Parallel()
	raw, err := db.FS.ReadFile(ownIDBackfill)
	if err != nil {
		t.Fatalf("read the backfill: %v", err)
	}
	up, _, ok := strings.Cut(string(raw), "-- migrate:down")
	if !ok {
		t.Fatal("the backfill has no -- migrate:down")
	}
	r := twoPlatforms(t, matchingSpec)
	r.hears("cloud-a", "ucc-device-id", "a1", "serial-number=SN1", "ucc-room-id=r1")
	r.matchAndApprove()
	r.hears("cloud-a", "ucc-room-id", "r1")
	r.hears("cloud-b", "ucc-room-id", "r1")
	r.match()
	r.wantFound("under the new rule", "cloud-b", "r1", storage.MatchNone, 0)
	// What the old rule left behind: cloud-b's room proposed for room-1
	// through cloud-a's link.
	if _, err := r.conn.Exec(r.ctx, `update service_record set outcome = 'matched', found = 1,
		candidate_ids = array[$2::uuid], first_match = true, proposed_since = array[now()]
		where service_id = $1 and value = 'r1'`, r.ids["cloud-b"], r.ids["room-1"]); err != nil {
		t.Fatalf("seed the old-rule outcome: %v", err)
	}
	if n := len(r.approvals(storage.ApprovalFilter{}, allApprovalScopes())); n != 2 {
		t.Fatalf("%d proposals wait before the backfill, want the old-rule one beside cloud-a's", n)
	}
	if _, err := r.conn.Exec(r.ctx, strings.TrimPrefix(up, "-- migrate:up")); err != nil {
		t.Fatalf("the backfill: %v", err)
	}
	due := r.count(`select count(*) from match_due where service_id = $1 and value = 'r1'`, r.ids["cloud-b"])
	if due != 1 {
		t.Fatalf("cloud-b's room is due %d times after the backfill, want once", due)
	}
	r.match()
	r.wantFound("the pass after", "cloud-b", "r1", storage.MatchNone, 0)
	items := r.approvals(storage.ApprovalFilter{}, allApprovalScopes())
	if len(items) != 1 || items[0].Upstream.Name != "cloud-a" {
		t.Fatalf("after the pass %+v wait, want cloud-a's proposal alone", items)
	}
}
