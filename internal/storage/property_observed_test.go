package storage_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/db"
	"github.com/hyperscaleav/omniglass/internal/scope"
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
	raw, err := db.FS.ReadFile("migrations/20261204024500_property_observed.sql")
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
// observed_at is in none, and the table's fillfactor leaves each page room for
// a row's next version. The test fills several pages, then rewrites stamps on
// the first, whose inserts stopped at the fillfactor: every rewrite must land
// on that page. Only the fillfactor's slack is used, never space a prune would
// free, since a prune waits on the oldest transaction anywhere on the server
// and a parallel test's can hold it back (an earlier steady-state version of
// this test failed that way under load). At a fillfactor of 100 the first page
// is full and none of these rewrites is heap-only.
func TestAnObservedStampIsRewrittenInPlace(t *testing.T) {
	t.Parallel()
	f := newGroupFixture(t)
	ctx := context.Background()
	t0 := time.Now().UTC().Add(-time.Hour)
	const rows, rewrites = 200, 10
	tx, err := f.conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	for i := range rows {
		if err := storage.ExportStampObserved(ctx, tx, f.disp1, "power-state", fmt.Sprintf("p%03d", i), "poll", t0); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	var pages int
	var first []string
	if err := f.conn.QueryRow(ctx, `select count(distinct (ctid::text::point)[0]),
		(array_agg(instance order by instance) filter (where (ctid::text::point)[0] = 0))[1:$1]
		from property_observed where component_id = $2::uuid`, rewrites, f.disp1).Scan(&pages, &first); err != nil {
		t.Fatal(err)
	}
	if pages < 2 || len(first) != rewrites {
		t.Fatalf("the stamps filled %d pages with %d rows read off the first, want at least 2 and %d", pages, len(first), rewrites)
	}
	tx, err = f.conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// The counters hold what this backend has not flushed yet, so the
	// rewrite reads them before and after its own updates.
	counts := func() (u, h int64) {
		t.Helper()
		if err := tx.QueryRow(ctx, `select pg_stat_get_xact_tuples_updated('property_observed'::regclass),
			pg_stat_get_xact_tuples_hot_updated('property_observed'::regclass)`).Scan(&u, &h); err != nil {
			t.Fatal(err)
		}
		return u, h
	}
	u0, h0 := counts()
	for _, instance := range first {
		if err := storage.ExportStampObserved(ctx, tx, f.disp1, "power-state", instance, "poll", t0.Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	u1, h1 := counts()
	if updated, hot := u1-u0, h1-h0; updated != rewrites || hot != updated {
		t.Errorf("rewriting %d stamps on the first page: %d updates, %d of them heap-only; want all %d in place", rewrites, updated, hot, rewrites)
	}
	var opts []string
	if err := tx.QueryRow(ctx, `select reloptions from pg_class where oid = 'property_observed'::regclass`).Scan(&opts); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(opts, "fillfactor=70") {
		t.Errorf("property_observed options = %v, want fillfactor=70", opts)
	}
}

// TestPropertyObservedIsUnlogged (#3127): the stamp writes no WAL, so the
// table and every index on it are unlogged. A crash empties it, which
// TestALostStampRecoversWithinOnePoll shows is harmless.
func TestPropertyObservedIsUnlogged(t *testing.T) {
	t.Parallel()
	f := newGroupFixture(t)
	rows, err := f.conn.Query(context.Background(), `select c.relname, c.relpersistence::text from pg_class c
		where c.oid = 'property_observed'::regclass
		   or c.oid in (select indexrelid from pg_index where indrelid = 'property_observed'::regclass)
		order by c.relname`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var name, persistence string
		if err := rows.Scan(&name, &persistence); err != nil {
			t.Fatal(err)
		}
		n++
		if persistence != "u" {
			t.Errorf("%s persistence = %q, want unlogged (u)", name, persistence)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if n < 2 {
		t.Fatalf("read %d relations, want the table and its indexes", n)
	}
}

// The unlogged migration round-trips (#3127): its up is a no-op on a
// migrated database, its down logs the table again, and the up again unlogs it.
func TestPropertyObservedUnloggedMigrationRoundTrips(t *testing.T) {
	t.Parallel()
	f := newGroupFixture(t)
	ctx := context.Background()
	raw, err := db.FS.ReadFile("migrations/20261204140111_property_observed_unlogged.sql")
	if err != nil {
		t.Fatal(err)
	}
	up, down, ok := strings.Cut(string(raw), "-- migrate:down")
	if !ok {
		t.Fatal("the migration has no -- migrate:down")
	}
	for _, step := range []struct{ name, sql, want string }{{"up again", up, "u"}, {"down", down, "p"}, {"up", up, "u"}} {
		if _, err := f.conn.Exec(ctx, step.sql); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		var got string
		if err := f.conn.QueryRow(ctx, `select relpersistence::text from pg_class where oid = 'property_observed'::regclass`).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != step.want {
			t.Fatalf("after %s property_observed persistence = %q, want %q", step.name, got, step.want)
		}
	}
}

// TestALostStampRecoversWithinOnePoll (#3127): a crash truncates the unlogged
// stamp table. Until the next poll a read keeps the value and its ts and
// reports no observed time, as for a series never stamped; the next poll that
// delivers the series, its value unchanged, restamps it, and the read is
// whole again without a new sample row.
func TestALostStampRecoversWithinOnePoll(t *testing.T) {
	t.Parallel()
	f := newGroupFixture(t)
	ctx := context.Background()
	all := scope.Set{All: true}
	land := func(id string, ts time.Time) {
		t.Helper()
		res, err := f.gw.LandBatch(ctx, storage.IngestBatch{BatchID: id, Writer: storage.OutpostWriter("", ""),
			Groups: []storage.IngestGroup{taskGroup("task-a", f.disp1, f.outpost, "on", ts)}})
		if err != nil || !res.Landed {
			t.Fatalf("land %s = %+v, %v", id, res, err)
		}
	}
	// The latest-property read and the properties read, the one the
	// console's Last observed comes from.
	read := func() (*storage.PropertySample, *storage.EffectiveProperty) {
		t.Helper()
		latest, err := f.gw.LatestProperty(ctx, f.disp1, "power-state", "")
		if err != nil || latest == nil {
			t.Fatalf("latest property = %+v, %v", latest, err)
		}
		effs, err := f.gw.EffectiveProperties(ctx, "component", "disp-1", all)
		if err != nil {
			t.Fatal(err)
		}
		for i := range effs {
			if effs[i].PropertyTypeName == "power-state" {
				return latest, &effs[i]
			}
		}
		t.Fatalf("the properties read has no power-state in %d rows", len(effs))
		return nil, nil
	}

	ts := time.Now().UTC().Add(-time.Minute).Truncate(time.Microsecond)
	land("lost-1", ts)
	if latest, cv := read(); latest.ObservedAt == nil || !latest.ObservedAt.Equal(ts) || cv.ObservedAt == nil || !cv.ObservedAt.Equal(ts) {
		t.Fatalf("before the crash: observed %v and %v, want %v", latest.ObservedAt, cv.ObservedAt, ts)
	}

	if _, err := f.conn.Exec(ctx, `truncate property_observed`); err != nil {
		t.Fatal(err)
	}
	latest, cv := read()
	if latest.ObservedAt != nil || cv.ObservedAt != nil {
		t.Errorf("after the crash: observed %v and %v, want none until the next poll", latest.ObservedAt, cv.ObservedAt)
	}
	if !latest.TS.Equal(ts) || cv.Reconciliation == nil || string(cv.Reconciliation.Is) != `"on"` {
		t.Errorf("after the crash: changed at %v (%+v), want on, changed at %v", latest.TS, cv.Reconciliation, ts)
	}

	next := ts.Add(30 * time.Second)
	land("lost-2", next)
	latest, cv = read()
	if latest.ObservedAt == nil || !latest.ObservedAt.Equal(next) || cv.ObservedAt == nil || !cv.ObservedAt.Equal(next) {
		t.Errorf("after the next poll: observed %v and %v, want %v", latest.ObservedAt, cv.ObservedAt, next)
	}
	if !latest.TS.Equal(ts) {
		t.Errorf("after the next poll: changed at %v, want still %v (no new sample row)", latest.TS, ts)
	}
}
