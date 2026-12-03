package storage_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/db"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest/querycount"
)

// TestLandBatchStampsEachObservedSeries pins the series stamp (#3091): every
// property series a batch delivers is stamped observed in the batch's
// transaction, in one statement however many groups, its value changed or
// not; a refused group stamps nothing; a delivery inside the coalescing
// window writes nothing, one after it advances the stamp without a sample
// row, and the latest property read serves the stamp.
func TestLandBatchStampsEachObservedSeries(t *testing.T) {
	t.Parallel()
	f := newGroupFixture(t)
	ctx := context.Background()
	stampOf := func(owner string) (time.Time, bool) {
		t.Helper()
		var at time.Time
		err := f.conn.QueryRow(ctx, `select o.observed_at from property_observed o
			join property_type pt on pt.id = o.property_type_id
			where o.owner_id = $1::uuid and pt.name = 'power-state' and o.instance = '' and o.observer = 'poll'`, owner).Scan(&at)
		return at, err == nil
	}
	rowsOf := func(owner string) int {
		t.Helper()
		var n int
		if err := f.conn.QueryRow(ctx, `select count(*) from property p join property_type pt on pt.id = p.property_type_id
			where p.component_id = $1::uuid and pt.name = 'power-state'`, owner).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	counter := querycount.New()
	gw, err := storage.NewPG(ctx, f.dsn, storage.WithQueryTracer(counter))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	land := func(id string, groups ...storage.IngestGroup) storage.LandResult {
		t.Helper()
		res, err := gw.LandBatch(ctx, storage.IngestBatch{BatchID: id, Writer: storage.OutpostWriter("", ""), Groups: groups})
		if err != nil || !res.Landed {
			t.Fatalf("land %s = %+v, %v", id, res, err)
		}
		return res
	}

	ts := time.Now().UTC().Add(-time.Minute).Truncate(time.Microsecond)
	refused := taskGroup("task-refused", f.disp2, f.outpost, "on", ts)
	refused.Metrics[0].OwnerID = f.disp1 // not the group's owner: refused
	counter.Reset()
	if res := land("obs-1", taskGroup("task-a", f.disp1, f.outpost, "on", ts), refused); len(res.Refused) != 1 {
		t.Fatalf("refused = %+v, want the one group", res.Refused)
	}
	stamps, commitAt, stampAt := 0, -1, -1
	for i, s := range counter.Statements() {
		s = strings.Join(strings.Fields(s), " ")
		switch {
		case strings.Contains(s, "insert into property_observed"):
			stamps++
			stampAt = i
		case s == "commit":
			commitAt = i
		}
	}
	if stamps != 1 || stampAt > commitAt {
		t.Errorf("%d stamp statements (the last at %d, commit at %d), want one inside the batch's transaction", stamps, stampAt, commitAt)
	}
	if at, ok := stampOf(f.disp1); !ok || !at.Equal(ts) {
		t.Fatalf("stamp = %v (%v), want the delivered value's time %v", at, ok, ts)
	}
	if _, ok := stampOf(f.disp2); ok {
		t.Error("the refused group's series is stamped, want no stamp")
	}

	// The same value inside the window: no sample row, and the stamp stands.
	land("obs-2", taskGroup("task-a", f.disp1, f.outpost, "on", ts.Add(time.Second)))
	if at, _ := stampOf(f.disp1); !at.Equal(ts) {
		t.Errorf("a delivery inside the window moved the stamp from %v to %v", ts, at)
	}
	// After the window: the stamp advances, still with no sample row.
	later := ts.Add(10 * time.Second)
	land("obs-3", taskGroup("task-a", f.disp1, f.outpost, "on", later))
	if at, _ := stampOf(f.disp1); !at.Equal(later) {
		t.Errorf("a delivery after the window left the stamp at %v, want %v", at, later)
	}
	if n := rowsOf(f.disp1); n != 1 {
		t.Errorf("%d power-state rows, want the one transition", n)
	}
	got, err := gw.LatestProperty(ctx, f.disp1, "power-state", "")
	if err != nil || got == nil {
		t.Fatalf("latest = %+v, %v", got, err)
	}
	if !got.TS.Equal(ts) || got.ObservedAt == nil || !got.ObservedAt.Equal(later) {
		t.Errorf("latest = ts %v observed %v, want it changed at %v and observed at %v", got.TS, got.ObservedAt, ts, later)
	}
}

// The property_observed migration round-trips (#3091): its up is idempotent on
// a migrated database, its down drops the table, and the up again restores it,
// a deleted owner's stamps cascading away with it.
func TestPropertyObservedMigrationRoundTrips(t *testing.T) {
	t.Parallel()
	f := newGroupFixture(t)
	ctx := context.Background()
	raw, err := db.FS.ReadFile("migrations/20261203230000_property_observed.sql")
	if err != nil {
		t.Fatal(err)
	}
	up, down, ok := strings.Cut(string(raw), "-- migrate:down")
	if !ok {
		t.Fatal("the migration has no -- migrate:down")
	}
	exists := func() bool {
		t.Helper()
		var reg *string
		if err := f.conn.QueryRow(ctx, `select to_regclass('public.property_observed')::text`).Scan(&reg); err != nil {
			t.Fatal(err)
		}
		return reg != nil
	}
	for _, step := range []struct {
		name, sql string
		want      bool
	}{{"up again", up, true}, {"down", down, false}, {"up", up, true}} {
		if _, err := f.conn.Exec(ctx, step.sql); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		if got := exists(); got != step.want {
			t.Fatalf("after %s property_observed exists = %v, want %v", step.name, got, step.want)
		}
	}
	for _, sql := range []string{
		`insert into property_observed (component_id, property_type_id, instance, provenance, observer, observed_at)
			values ($1::uuid, (select id from property_type where name = 'power-state'), '', 'observed', 'poll', now())`,
		`delete from component where id = $1::uuid`,
	} {
		if _, err := f.conn.Exec(ctx, sql, f.disp2); err != nil {
			t.Fatal(err)
		}
	}
	var n int
	if err := f.conn.QueryRow(ctx, `select count(*) from property_observed`).Scan(&n); err != nil || n != 0 {
		t.Errorf("a deleted owner left %d stamps (%v), want them cascaded away", n, err)
	}
}

// TestAnObservedStampIsRewrittenInPlace (#3091): a stamp is rewritten on
// every delivery, so its update must stay heap-only (HOT), touching no index:
// observed_at is in none, and the table's fillfactor leaves its pages room.
// The transaction's own counters say how each update landed. A batch that
// rewrites every stamp on a freshly filled page moves the rows its free
// space cannot hold once (measured: 28 of 50 at fillfactor 70); from then on
// the page holds a row and its next version, and every rewrite is in place.
func TestAnObservedStampIsRewrittenInPlace(t *testing.T) {
	t.Parallel()
	f := newGroupFixture(t)
	ctx := context.Background()
	t0 := time.Now().UTC().Add(-time.Hour)
	stamp := func(at time.Time) (updated, hot int64) {
		t.Helper()
		tx, err := f.conn.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		// The counters hold what this backend has not flushed yet, so a
		// round reads them before and after its own updates.
		counts := func() (u, h int64) {
			t.Helper()
			if err := tx.QueryRow(ctx, `select pg_stat_get_xact_tuples_updated('property_observed'::regclass),
				pg_stat_get_xact_tuples_hot_updated('property_observed'::regclass)`).Scan(&u, &h); err != nil {
				t.Fatal(err)
			}
			return u, h
		}
		u0, h0 := counts()
		for i := range 50 {
			if err := storage.ExportStampObserved(ctx, tx, f.disp1, "power-state", fmt.Sprintf("p%d", i), "poll", at); err != nil {
				t.Fatal(err)
			}
		}
		u1, h1 := counts()
		updated, hot = u1-u0, h1-h0
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		return updated, hot
	}
	if updated, _ := stamp(t0); updated != 0 {
		t.Fatalf("the first stamps updated %d rows, want inserts alone", updated)
	}
	if updated, hot := stamp(t0.Add(time.Minute)); updated != 50 {
		t.Fatalf("the settling round: %d updates (%d heap-only), want 50", updated, hot)
	}
	for round := 2; round <= 5; round++ {
		updated, hot := stamp(t0.Add(time.Duration(round) * time.Minute))
		if updated != 50 || hot != updated {
			t.Errorf("round %d: %d updates, %d of them heap-only; want all 50 in place", round, updated, hot)
		}
	}
	var opts []string
	if err := f.conn.QueryRow(ctx, `select reloptions from pg_class where oid = 'property_observed'::regclass`).Scan(&opts); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(opts, "fillfactor=70") {
		t.Errorf("property_observed options = %v, want fillfactor=70", opts)
	}
}
