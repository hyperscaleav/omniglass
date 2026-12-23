package storage_test

import (
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/db"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The one-time backfill that gives what waited before the upgrade the time it
// was proposed (#3889), so approving it starts the link there and not at the
// approval. Driven from the embedded migration text, so the test runs the
// statement the migration applies.
const proposedSinceBackfill = "migrations/20261223021501_backfill_service_record_proposed_since.sql"

func TestTheProposedSinceBackfillKeepsWhenEachItemWasProposed(t *testing.T) {
	t.Parallel()
	raw, err := db.FS.ReadFile(proposedSinceBackfill)
	if err != nil {
		t.Fatalf("read the backfill: %v", err)
	}
	up, _, ok := strings.Cut(string(raw), "-- migrate:down")
	if !ok {
		t.Fatal("the backfill has no -- migrate:down")
	}
	r := newStartRig(t)
	for _, c := range []string{"codec-4", "codec-5", "codec-6", "codec-7"} {
		r.at(c, "", "")
	}
	for c, sn := range map[string]string{"codec-1": "SN1", "codec-2": "SN1", "codec-3": "SN3", "codec-5": "SN5", "codec-6": "SN6", "codec-7": "SN7"} {
		r.says(c, "serial-number", sn)
	}
	// d1 fits two. d3 is linked to codec-4 and fits codec-3. d5 is linked, and
	// d5b came back as a new ID for it. d6 and d6b fit one codec and neither is
	// linked, so neither waits. d7 is linked and fits what it is linked to.
	for value, sn := range map[string]string{"d1": "SN1", "d3": "SN3", "d5": "SN5", "d6": "SN6", "d6b": "SN6", "d7": "SN7"} {
		r.hears("cloud", "ucc-device-id", value, "serial-number="+sn)
	}
	r.hand("d3", "codec-4")
	r.hand("d5", "codec-5")
	r.hand("d7", "codec-7")
	r.hears("cloud", "ucc-device-id", "d5b", "serial-number=SN5")
	r.day(1)
	r.match()
	// As an install from before the upgrade holds them.
	exec := func(sql string, args ...any) {
		t.Helper()
		_, err := r.conn.Exec(r.ctx, sql, args...)
		r.must(err)
	}
	exec(`update service_record set proposed_since = '{}'`)
	r.day(3)
	exec(strings.TrimPrefix(up, "-- migrate:up"))
	exec(strings.TrimPrefix(up, "-- migrate:up")) // twice sets the same
	since := func(value string) (n int, at *time.Time) {
		t.Helper()
		r.must(r.conn.QueryRow(r.ctx, `select cardinality(proposed_since), proposed_since[1] from service_record where value = $1`, value).Scan(&n, &at))
		return n, at
	}
	for value, want := range map[string]int{"d1": 2, "d3": 1, "d5b": 1, "d6": 0, "d6b": 0} {
		n, at := since(value)
		if n != want || (want > 0 && r.dayOf(*at) != 1) {
			t.Errorf("%s has %d times, the first %v, want %d from day 1", value, n, at, want)
		}
	}
	r.day(4)
	for _, a := range r.approvals(storage.ApprovalFilter{}, allApprovalScopes()) {
		r.must(r.approve(a.ID, a.Choices[0].ID).Err)
	}
	r.wantSpan("one of two", "d1", "codec-1", 1, -1)
	r.wantSpan("a move", "d3", "codec-3", 1, -1)
	r.wantSpan("a new ID", "d5b", "codec-5", 1, -1)
	// d6 is proposed only once d6b goes, so its link starts then.
	r.hears("cloud", "ucc-device-id", "d6b", "serial-number=SN9")
	r.match()
	r.day(5)
	r.approveOnly("one is left", "")
	r.wantSpan("proposed after the upgrade", "d6", "codec-6", 4, -1)
}
