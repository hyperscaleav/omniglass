package storage_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// The narrow metric lane's partitions (#1275, #420, #1527, ADR-1527): a UTC
// day per partition, yesterday through three ahead of today, a missing day made on demand
// rather than a batch dropped, and a day past every window dropped whole.

func dayName(t time.Time) string { return "metric_p" + t.UTC().Format("20060102") }

func dayStart(t time.Time) time.Time {
	u := t.UTC()
	return time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC)
}

// TestMetricPartitionsRollAhead: the roll keeps yesterday, today and the
// next three days, creates nothing it already has, and a dropped day ahead
// comes back; at the real clock and either side of a UTC midnight (#1567).
func TestMetricPartitionsRollAhead(t *testing.T) {
	t.Parallel()
	storagetest.AtEachMidnight(t, func(t *testing.T, at time.Time) {
		t.Parallel()
		f := newPruneFixtureAt(t, at)
		if _, err := f.gw.EnsureMetricPartitions(f.ctx); err != nil {
			t.Fatal(err)
		}
		today := dayStart(f.now())
		var want []string
		for i := -1; i <= 3; i++ {
			want = append(want, dayName(today.AddDate(0, 0, i)))
		}
		if created, err := f.gw.EnsureMetricPartitions(f.ctx); err != nil || len(created) != 0 {
			t.Fatalf("a second roll created %v (%v), want nothing", created, err)
		}
		last := want[len(want)-1]
		mustExec(t, f.conn, `drop table `+last)
		created, err := f.gw.EnsureMetricPartitions(f.ctx)
		if err != nil || len(created) != 1 || created[0] != last {
			t.Fatalf("the roll created %v (%v), want %s back", created, err, last)
		}
		parts := partitionsOf(t, f.conn, "metric")
		for _, w := range want {
			if !strings.Contains(strings.Join(parts, ","), w) {
				t.Errorf("partitions %v, want %s", parts, w)
			}
		}
		// A partition made by the roll carries the parent's indexes.
		var idx int
		if err := f.conn.QueryRow(f.ctx, `select count(*) from pg_indexes where tablename = $1`, last).Scan(&idx); err != nil || idx != 3 {
			t.Errorf("%s has %d indexes (%v), want the parent's 3", last, idx, err)
		}
	})
}

// TestTheRollKeepsYesterday: the days the roll keeps run from the day before
// now's through three after it, the same set whichever second of the day now
// is, and a second past midnight moves them all by one (#1567).
func TestTheRollKeepsYesterday(t *testing.T) {
	t.Parallel()
	d := func(day int) time.Time { return time.Date(2026, 11, day, 0, 0, 0, 0, time.UTC) }
	for _, tc := range []struct {
		now   time.Time
		first time.Time
	}{
		{d(7), d(6)},
		{d(7).Add(12 * time.Hour), d(6)},
		{d(8).Add(-time.Nanosecond), d(6)},
		{d(8), d(7)},
		{d(8).Add(30 * time.Second), d(7)},
		// An hour into the 8th east of Greenwich is still the 7th in UTC.
		{time.Date(2026, 11, 8, 1, 0, 0, 0, time.FixedZone("UTC+2", 2*3600)), d(6)},
	} {
		days := storage.ExportMetricRollDays(tc.now)
		if len(days) != 5 {
			t.Fatalf("at %s the roll keeps %v, want 5 days", tc.now, days)
		}
		for i, day := range days {
			if want := tc.first.AddDate(0, 0, i); !day.Equal(want) {
				t.Errorf("at %s the roll keeps %v, want day %d to be %s", tc.now, days, i, want)
			}
		}
	}
}

// TestAWriteAtMidnightLands: on a database whose clock reads exactly 00:00:00Z
// of a new UTC day and whose roll has just run (the boot roll of a server, or
// a template, first rolled after midnight), a row stamped at that instant, one
// stamped the last microsecond of the day before (a sample landed late across
// midnight) and one stamped at now() all route to a partition with no 23514,
// written straight to the table so no on-demand retry can hide a gap (#1567).
func TestAWriteAtMidnightLands(t *testing.T) {
	t.Parallel()
	midnight := time.Date(2026, 11, 8, 0, 0, 0, 0, time.UTC)
	f := newPruneFixtureAt(t, midnight)
	if _, err := f.gw.EnsureMetricPartitions(f.ctx); err != nil {
		t.Fatal(err)
	}
	insert := storagetest.WideMetricInsert(`ts, owner_kind, component_id, metric_type_id, instance, provenance, value`,
		`values (coalesce($1, now()), 'component', (select id from component where name = 'prune-c1'), (select id from metric_type where name = 'prune-rtt'), '', 'observed', 1)`)
	late := midnight.Add(-time.Microsecond)
	for _, ts := range []*time.Time{&midnight, &late, nil} {
		if _, err := f.conn.Exec(f.ctx, insert, ts); err != nil {
			t.Fatalf("a metric row at %v on a new day: %v", ts, err)
		}
	}
	var n int
	if err := f.conn.QueryRow(f.ctx, `select count(*) from metric where ts >= $1 and ts < $2`,
		midnight.Add(-time.Hour), midnight.Add(time.Hour)).Scan(&n); err != nil || n != 3 {
		t.Fatalf("%d rows either side of midnight (%v), want 3", n, err)
	}
}

// TestTheRollRefusesAnUncoveredDay: a partition that covers only the first
// half of a day ahead (so the roll, seeing the day's start covered, makes
// nothing) leaves the second half routing nowhere; the roll reports the
// first uncovered instant rather than answering as if the days were whole.
func TestTheRollRefusesAnUncoveredDay(t *testing.T) {
	t.Parallel()
	storagetest.AtEachMidnight(t, func(t *testing.T, at time.Time) {
		t.Parallel()
		f := newPruneFixtureAt(t, at)
		if _, err := f.gw.EnsureMetricPartitions(f.ctx); err != nil {
			t.Fatal(err)
		}
		ahead := dayStart(f.now()).AddDate(0, 0, 2)
		half := ahead.Add(12 * time.Hour)
		mustExec(t, f.conn, `drop table `+dayName(ahead))
		mustExec(t, f.conn, `create table metric_half partition of metric for values from ('`+ahead.Format(time.RFC3339)+`') to ('`+half.Format(time.RFC3339)+`')`)
		if _, err := f.gw.EnsureMetricPartitions(f.ctx); err == nil || !strings.Contains(err.Error(), half.Format(time.RFC3339)) {
			t.Fatalf("a roll over a half-covered day: err %v, want a refusal naming %s", err, half.Format(time.RFC3339))
		}
	})
}

// TestMetricCoverageGap: the coverage check walks the partitions in order
// and answers the first instant of [from, to) none of them covers.
func TestMetricCoverageGap(t *testing.T) {
	t.Parallel()
	d := func(day int) time.Time { return time.Date(2026, 11, day, 0, 0, 0, 0, time.UTC) }
	part := func(from, to time.Time) storage.MetricPartition {
		return storage.MetricPartition{Name: dayName(from), From: from, To: to}
	}
	for _, tc := range []struct {
		name  string
		parts []storage.MetricPartition
		gap   time.Time
		ok    bool
	}{
		{"every day", []storage.MetricPartition{part(d(5), d(6)), part(d(6), d(7)), part(d(7), d(8)), part(d(8), d(9)), part(d(9), d(10))}, time.Time{}, false},
		{"older days before the window", []storage.MetricPartition{part(d(1), d(2)), part(d(6), d(7)), part(d(7), d(8)), part(d(8), d(9)), part(d(9), d(10))}, time.Time{}, false},
		{"none", nil, d(6), true},
		{"today missing", []storage.MetricPartition{part(d(7), d(8)), part(d(8), d(9)), part(d(9), d(10))}, d(6), true},
		{"a day missing ahead", []storage.MetricPartition{part(d(6), d(7)), part(d(7), d(8)), part(d(9), d(10))}, d(8), true},
		{"the last day missing", []storage.MetricPartition{part(d(6), d(7)), part(d(7), d(8)), part(d(8), d(9))}, d(9), true},
		{"half a day", []storage.MetricPartition{part(d(6), d(7)), part(d(7), d(7).Add(12*time.Hour)), part(d(8), d(9)), part(d(9), d(10))}, d(7).Add(12 * time.Hour), true},
		{"a month covers it", []storage.MetricPartition{part(d(1), time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))}, time.Time{}, false},
	} {
		gap, ok := storage.ExportMetricCoverageGap(tc.parts, d(6), d(10))
		if ok != tc.ok || !gap.Equal(tc.gap) {
			t.Errorf("%s: gap %v (%v), want %v (%v)", tc.name, gap, ok, tc.gap, tc.ok)
		}
	}
}

// TestAMissingDayDropsNoBatch: a batch straddling midnight whose second day
// has no partition (the roll was late at the day boundary) misses, is retried
// with its days made, and lands whole; the miss itself is never classified as
// a refusal, so a batch that misses again is redelivered, not dropped.
func TestAMissingDayDropsNoBatch(t *testing.T) {
	t.Parallel()
	f := newPruneFixture(t)
	next := dayStart(time.Now()).AddDate(0, 0, 1)
	mustExec(t, f.conn, `drop table `+dayName(next))
	landed, err := landOf(f.gw.LandBatch(f.ctx, storage.IngestBatch{BatchID: "missed-day", Writer: storage.PushWriter(),
		Metrics: []storage.MetricSampleWrite{
			{OwnerKind: "component", OwnerID: "prune-c1", Key: "prune-rtt", Value: 7, TS: next.Add(-time.Minute)},
			{OwnerKind: "component", OwnerID: "prune-c1", Key: "prune-rtt", Value: 8, TS: next.Add(time.Minute)},
		}}))
	if err != nil || !landed {
		t.Fatalf("the batch over a missing day: landed %v, err %v; want it landed", landed, err)
	}
	var n int
	if err := f.conn.QueryRow(f.ctx, `select count(*) from `+storagetest.MetricRows+` m where m.source = '' and m.value in (7, 8)`).Scan(&n); err != nil || n != 2 {
		t.Fatalf("%d of the batch's samples stored (%v), want both", n, err)
	}
	if parts := partitionsOf(t, f.conn, "metric"); !strings.Contains(strings.Join(parts, ","), dayName(next)) {
		t.Fatalf("partitions %v, want %s made on the retry", parts, dayName(next))
	}
	far := next.AddDate(0, 0, 9)
	_, err = f.conn.Exec(f.ctx, `insert into metric (series_id, ts, value) values (1, $1, 1)`, far)
	if err == nil || !storage.ExportIsPartitionRoutingMiss(err) || storage.IsRefusedWrite(err) {
		t.Fatalf("a routing miss: err %v, routing miss %v, refused %v; want a miss the ingest retries", err,
			storage.ExportIsPartitionRoutingMiss(err), storage.IsRefusedWrite(err))
	}
}

// TestDropMetricPartitionsHonorsEveryWindow: a day wholly past the metric
// window is dropped whole, its rows with it; a day holding a sample of a type
// whose own longer window still reaches it is kept until that window passes
// too (the chunked delete works inside it); a day after the trend
// compaction's mark is never dropped (#1276); today is never dropped.
func TestDropMetricPartitionsHonorsEveryWindow(t *testing.T) {
	t.Parallel()
	f := newPruneFixture(t)
	today := dayStart(time.Now())
	short, long := today.AddDate(0, 0, -30).Add(time.Hour), today.AddDate(0, 0, -29).Add(time.Hour)
	f.row("metric", "component", short, "observed", 1)
	f.row("metric", "component", long, "observed", 2)
	mustExec(t, f.conn, `insert into metric_type (name, data_type) values ('rt-year', 'float')`)
	mustExec(t, f.conn, storagetest.WideMetricInsert(`ts, owner_kind, component_id, metric_type_id, instance, provenance, value`,
		`values ($1, 'component', (select id from component where name = 'prune-c1'), (select id from metric_type where name = 'rt-year'), '', 'observed', 3)`),
		long.Add(time.Minute))
	days := 365
	if _, err := f.gw.SetMetricTypeRetention(f.ctx, "", "rt-year", &days); err != nil {
		t.Fatal(err)
	}
	// The compacted mark stands between the two days: the later is not yet
	// compacted, whatever the windows say.
	if err := f.gw.SetMetricTrendMark(f.ctx, dayStart(long)); err != nil {
		t.Fatal(err)
	}
	dropped, err := f.gw.DropMetricPartitions(f.ctx, today.AddDate(0, 0, -14))
	if err != nil || strings.Join(dropped, ",") != dayName(short) {
		t.Fatalf("with the mark at %s, dropped %v (%v), want only %s", dayStart(long), dropped, err, dayName(short))
	}
	if err := f.gw.SetMetricTrendMark(f.ctx, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if dropped, err := f.gw.DropMetricPartitions(f.ctx, today.AddDate(0, 0, -14)); err != nil || len(dropped) != 0 {
		t.Fatalf("with a type kept a year holding a sample in %s, dropped %v (%v), want nothing", dayName(long), dropped, err)
	}
	if v := f.values("metric", "component"); strings.Join(v, ",") != "observed:2" {
		t.Fatalf("rows %v, want the held day's prune-rtt row", v)
	}
	yearRows := func() int {
		var n int
		if err := f.conn.QueryRow(f.ctx, `select count(*) from metric m join metric_series s on s.id = m.series_id
			where s.metric_type_id = (select id from metric_type where name = 'rt-year')`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := yearRows(); n != 1 {
		t.Fatalf("rt-year rows %d, want the one that holds its day", n)
	}
	if _, err := f.gw.SetMetricTypeRetention(f.ctx, "", "rt-year", nil); err != nil {
		t.Fatal(err)
	}
	dropped, err = f.gw.DropMetricPartitions(f.ctx, today.AddDate(0, 0, -14))
	if err != nil || strings.Join(dropped, ",") != dayName(long) {
		t.Fatalf("with the override cleared, dropped %v (%v), want %s", dropped, err, dayName(long))
	}
	if strings.Contains(strings.Join(partitionsOf(t, f.conn, "metric"), ","), dayName(long)) {
		t.Fatalf("%s still attached after its drop", dayName(long))
	}
	if v := f.values("metric", "component"); len(v) != 0 || yearRows() != 0 {
		t.Fatalf("rows of a dropped day still read: %v, rt-year %d", v, yearRows())
	}
}

// TestMetricNewestReadsTheNewestDayFirst: a series' newest sample is an
// index probe of each day's series index, newest day first, stopping at the
// first that holds one: an ordered Append, never a Merge Append or a Sort
// across every day (the "LIMIT 1 with no bound" shape the review warned of).
func TestMetricNewestReadsTheNewestDayFirst(t *testing.T) {
	t.Parallel()
	f := newPruneFixture(t)
	mustExec(t, f.conn, "set enable_seqscan = off")
	rows, err := f.conn.Query(f.ctx, "explain (costs off) "+storage.ExportMetricNewestSQL(), int64(1))
	if err != nil {
		t.Fatal(err)
	}
	var plan []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, line)
	}
	rows.Close()
	text := strings.Join(plan, "\n")
	if strings.Contains(text, "Merge Append") || strings.Contains(text, "Sort") || !strings.Contains(text, "Append") {
		t.Fatalf("the newest read is not an ordered Append:\n%s", text)
	}
	// The newest day the table has, read rather than counted from today: the
	// template's days are its binary's, which can be a midnight behind (#1567).
	parts := partitionsOf(t, f.conn, "metric")
	newest := parts[len(parts)-1]
	for _, line := range plan {
		if strings.Contains(line, "Index Scan") {
			if !strings.Contains(line, newest) {
				t.Fatalf("the first day probed is not the newest (%s):\n%s", newest, text)
			}
			break
		}
	}
}

// TestACollectingOutpostStartsItsOwnSeries: an outpost's samples record the outpost that
// collected them on their series, so the same key, owner and instance
// collected by another outpost is a series of its own; every read of the key
// merges them, reading the newest of either.
func TestACollectingOutpostStartsItsOwnSeries(t *testing.T) {
	t.Parallel()
	f := newWriterFixture(t)
	comp, err := f.gw.GetComponent(f.ctx, "disp-1", scope.Set{All: true})
	if err != nil {
		t.Fatal(err)
	}
	var outpostA string
	if err := f.conn.QueryRow(f.ctx, `select user_id::text from outpost where name = 'outpost-a'`).Scan(&outpostA); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for i, outpost := range []string{outpostA, "00000000-0000-7000-8000-000000000001"} {
		w := storage.OutpostWriter(comp.ID, "ssh")
		w.Outpost = outpost
		if err := f.gw.InsertMetricSamples(f.ctx, w, []storage.MetricSampleWrite{
			{OwnerKind: "component", OwnerID: comp.ID, Key: "tcp-connect-time", Instance: "ssh", Value: float64(10 + i), TS: now.Add(time.Duration(i) * time.Second)}}); err != nil {
			t.Fatal(err)
		}
	}
	if n := f.count(t, `select count(*) from metric_series s join metric_type t on t.id = s.metric_type_id
		where t.name = 'tcp-connect-time' and s.collector_outpost_id is not null`); n != 2 {
		t.Fatalf("%d collected series, want one per collecting outpost", n)
	}
	if m, err := f.gw.LatestMetricInstance(f.ctx, "disp-1", "tcp-connect-time", "ssh"); err != nil || m == nil || m.Value != 11 {
		t.Fatalf("the latest across both outposts' series = %+v (%v), want the newer 11", m, err)
	}
}

// TestADeletedOwnersSamplesReadAsNothing: deleting an owner removes its series
// in the delete's transaction and leaves its samples, which no read can reach
// (every read joins the series), for retention to remove: a day no longer type
// holds goes with the drop, not the lane's prune (#1957).
func TestADeletedOwnersSamplesReadAsNothing(t *testing.T) {
	t.Parallel()
	f := newPruneFixture(t)
	now := time.Now().UTC()
	f.row("metric", "component", now.Add(-48*time.Hour), "observed", 1)
	f.row("metric", "component", now.Add(-time.Hour), "observed", 2)
	all := scope.Set{All: true}
	if err := f.gw.DeleteComponent(context.Background(), "", "prune-c1", all, all, storage.Edits{Components: all, Systems: all}); err != nil {
		t.Fatal(err)
	}
	var series, hidden, orphans int
	if err := f.conn.QueryRow(f.ctx, `select (select count(*) from metric_series), (select count(*) from `+storagetest.MetricRows+` m),
		(select count(*) from metric)`).Scan(&series, &hidden, &orphans); err != nil {
		t.Fatal(err)
	}
	if series != 0 || hidden != 0 || orphans != 2 {
		t.Fatalf("after the delete: %d series, %d readable samples, %d stored; want 0, 0 and the 2 left for retention", series, hidden, orphans)
	}
	cutoff := now.Add(-24 * time.Hour)
	if n := f.prune("metric", cutoff, 100); n != 0 {
		t.Fatalf("the lane prune took %d orphaned samples from a droppable day, want it left to the drop", n)
	}
	if _, err := f.gw.DropMetricPartitions(f.ctx, cutoff); err != nil {
		t.Fatal(err)
	}
	if err := f.conn.QueryRow(f.ctx, `select count(*) from metric`).Scan(&orphans); err != nil {
		t.Fatal(err)
	}
	if orphans != 1 {
		t.Fatalf("after the drop %d orphaned samples stored, want the 1 inside the window", orphans)
	}
}

// TestARoutingMissIsReadFromItsFieldsNotItsText: the classifier reads the
// error's code, table and constraint, never its message, which a server with
// a translated lc_messages words differently; a CHECK on the table names its
// constraint and stays a refusal.
func TestARoutingMissIsReadFromItsFieldsNotItsText(t *testing.T) {
	t.Parallel()
	miss := &pgconn.PgError{Code: "23514", TableName: "metric", Message: "keine Partition der Relation gefunden"}
	if !storage.ExportIsPartitionRoutingMiss(miss) || storage.IsRefusedWrite(miss) {
		t.Fatal("a translated routing miss was read as a refusal")
	}
	check := &pgconn.PgError{Code: "23514", TableName: "metric_series", ConstraintName: "metric_series_owner_arc_check"}
	if storage.ExportIsPartitionRoutingMiss(check) || !storage.IsRefusedWrite(check) {
		t.Fatal("a CHECK violation was read as a routing miss")
	}
}

// TestAHalfDetachedDayStillLands: a retention pass's concurrent detach that
// stopped halfway (a reader held the table past its lock timeout) leaves the
// day routing nothing; a batch carrying a sample in it finishes the detach,
// makes the day afresh and lands, rather than missing on every delivery.
func TestAHalfDetachedDayStillLands(t *testing.T) {
	t.Parallel()
	f := newPruneFixture(t)
	// A day past the lane's default window, inside prune-rtt's own: a sample
	// older than its series' window is dropped before it routes (#1529).
	mustExec(t, f.conn, `update metric_type set retention_days = 60 where name = 'prune-rtt'`)
	old := dayStart(time.Now()).AddDate(0, 0, -40)
	if err := f.gw.MakeMetricDays(f.ctx, old); err != nil {
		t.Fatal(err)
	}
	reader := connectDSN(t, f.dsn)
	tx, err := reader.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(f.ctx, `select count(*) from metric`); err != nil {
		t.Fatal(err)
	}
	mustExec(t, f.conn, `set lock_timeout = '300ms'`)
	if _, err := f.conn.Exec(f.ctx, `alter table metric detach partition `+dayName(old)+` concurrently`); err == nil {
		t.Fatal("the detach finished under a held reader; the test needs it halfway")
	}
	mustExec(t, f.conn, `reset lock_timeout`)
	_ = tx.Rollback(f.ctx)
	var pending bool
	if err := f.conn.QueryRow(f.ctx, `select exists (select 1 from pg_inherits where inhdetachpending)`).Scan(&pending); err != nil || !pending {
		t.Fatalf("no detach pending (%v)", err)
	}
	landed, err := landOf(f.gw.LandBatch(f.ctx, storage.IngestBatch{BatchID: "half-detached", Writer: storage.PushWriter(),
		Metrics: []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: "prune-c1", Key: "prune-rtt", Value: 5, TS: old.Add(time.Hour)}}}))
	if err != nil || !landed {
		t.Fatalf("a batch into a half-detached day: landed %v, err %v", landed, err)
	}
	if v := f.values("metric", "component"); len(v) != 1 {
		t.Fatalf("rows %v, want the one sample landed", v)
	}
}
