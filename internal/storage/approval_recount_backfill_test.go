package storage_test

import (
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/db"
)

// The one-time backfill that has the match look again at every record it
// found several things for (#3761). Before this release a lookup stopped at
// three candidates, so such a record keeps at most three and says it found
// two; the next pass counts it again under the new limit, so the inbox does
// not offer the first three as if they were all. Driven from the embedded
// migration text, so the test runs the statement the migration applies.
const recountBackfill = "migrations/20261222052500_recount_several_records.sql"

func TestTheRecountBackfillMarksEveryRecordFoundSeveral(t *testing.T) {
	t.Parallel()
	raw, err := db.FS.ReadFile(recountBackfill)
	if err != nil {
		t.Fatalf("read the backfill: %v", err)
	}
	up, _, ok := strings.Cut(string(raw), "-- migrate:down")
	if !ok {
		t.Fatal("the backfill has no -- migrate:down")
	}
	r := newMatchRig(t)
	r.at("cloud", "platform", "")
	for _, c := range []string{"codec-1", "codec-2", "codec-3"} {
		r.at(c, "", "")
	}
	r.says("codec-1", "serial-number", "SN1")
	r.says("codec-2", "serial-number", "SN1")
	r.says("codec-3", "serial-number", "SN3")
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	r.hears("cloud", "ucc-device-id", "d3", "serial-number=SN3")
	r.matchAndApprove()
	r.wantFound("before the backfill", "cloud", "d1", "several", 2)
	due := func(value string) int {
		return r.count(`select count(*) from match_due where service_id = $1 and value = $2`, r.ids["cloud"], value)
	}
	if due("d1") != 0 || due("d3") != 0 {
		t.Fatalf("records are due before the backfill: d1 %d, d3 %d", due("d1"), due("d3"))
	}
	if _, err := r.conn.Exec(r.ctx, strings.TrimPrefix(up, "-- migrate:up")); err != nil {
		t.Fatalf("the backfill: %v", err)
	}
	if due("d1") != 1 || due("d3") != 0 {
		t.Errorf("after the backfill d1 is due %d times and d3 %d, want the one found several due once", due("d1"), due("d3"))
	}
	r.matchAndApprove()
	r.wantFound("the pass after", "cloud", "d1", "several", 2)
}
