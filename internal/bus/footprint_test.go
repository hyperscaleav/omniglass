package bus

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/devseed"
	"github.com/hyperscaleav/omniglass/internal/footprint"
	"github.com/hyperscaleav/omniglass/internal/lab/scenario"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/secret"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest/querycount"
	"github.com/hyperscaleav/omniglass/internal/timingbench"
	ogv1 "github.com/hyperscaleav/omniglass/proto/og/v1"
	"github.com/jackc/pgx/v5"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"google.golang.org/protobuf/proto"
)

// The ingest footprint (#1272): what one outpost batch costs the database, counted.
//
// This is the counting instrument of ADR-0094 extended from reads to ingest.
// The standard workload (internal/footprint) is delivered through the real
// handler, handleTelemetry, exactly as JetStream would: the owner binding, the
// catalog fingerprint read, LandBatch with its receipt, locks, transition guard and rule
// evaluation, and the endpoint's seen stamp. Only the transport is a double.
// The fleet is the corporate world at 20, seeded for real, and every batch is bound to
// one of its simulated endpoints' tasks, so the outpost writer's binding check
// runs as it does in production.
//
// What gates, all deterministic: statements per batch (exact), rows per
// observation on each lane (exact), metric rows per full heap page (exact),
// the metric table's index definitions (exact), and metric index bytes per
// row after REINDEX (bounded). None of these depends on the machine or the
// day; bytes depend on the schema and the Postgres major, which the harness
// pins. What does not gate: the live index size (its page splits follow the
// fleet's random uuids), receipt bytes, WAL bytes per observation, which move
// with checkpoint timing, and wall-clock time, which BenchmarkIngestFootprint
// measures and ADR-0094 forbids gating on.

const footprintOutpost = "edge-hq"

// footprintTicks is how many checks the measurement window spans, after one
// warm-up check that lands every property's first value.
const footprintTicks = 4

// The held footprint of the standard workload, measured 2026-10-27 on main at
// 50d4ae8d. A change that moves one of these on purpose updates it in the same
// PR and says why in the PR body; one that moves it by accident fails here
// with what moved.
const (
	// wantStatementsPerBatch is every statement one batch costs, from the
	// owner resolution to the endpoint's seen stamp. Exact. 31 until #1279,
	// which replaced the three catalog reads with one fingerprint read and a
	// catalog kept between batches (29); #1274 resolves each owner and reads
	// the clock once per batch and lands the metric lane in one statement (19);
	// #1299 carries the command-targeted property names on the kept catalog,
	// so the property lane no longer reads them in the batch's transaction
	// (18). Until #1582 a batch was one task's check; since, it is one outpost
	// tick, a group for every task the outpost checked (215 here), resolved in
	// one read, landed in one transaction and stamped seen in one write, so
	// 19 statements carry what 215 batches of 18 did. #1592 moved the probe
	// states (icmp-reachable, tcp-open) from the metric lane to the property
	// lane, which the tick batch locks and lands set-based too, so the three
	// properties a task now emits move nothing here. #1928 takes each rule
	// read, calc probe and series lock once in the batch's transaction, stamps
	// the endpoints seen inside it rather than in a second commit, and reads
	// the catalogs' fingerprint once every few seconds rather than per batch
	// (13). #3091 stamps every property series a tick delivers observed, in
	// one upsert in the same transaction (14).
	wantStatementsPerBatch = 14
	// wantMetricRowsPerPage is how many of the window's metric rows fill one
	// 8 KiB heap page (about 60 bytes a row). Exact on every full page. Density
	// rather than a page count, so a fleet that grows by a few endpoints moves
	// nothing here unless a row does. 65 (about 126 bytes) until #1275 moved
	// the series out of the row: (id, series_id, ts, value) is 32 bytes of
	// data beside the 24-byte tuple header and the 4-byte line pointer.
	wantMetricRowsPerPage = 136
	// maxMetricIndexBytesPerRow bounds the metric indexes per window row,
	// measured after REINDEX so the figure is the same on every run (a live
	// index's page splits follow the fleet's random uuids and vary by a fifth).
	// The bound is a little over the measured figure; the index definitions
	// below are pinned exactly, so an added index fails by name, not by size.
	// 96 until #1275, which left one btree, (series_id, ts desc, id desc),
	// beside two block range indexes (measured 39.4).
	maxMetricIndexBytesPerRow = 44
)

// wantMetricIndexes is every index on the metric table, by definition, as
// the partitioned parent declares it for every day (#1275, #1527). An added,
// dropped or re-keyed index changes this list.
var wantMetricIndexes = []string{
	"CREATE INDEX metric_id_brin ON ONLY public.metric USING brin (id)",
	"CREATE INDEX metric_series_ts_idx ON ONLY public.metric USING btree (series_id, ts DESC, id DESC)",
	"CREATE INDEX metric_ts_brin ON ONLY public.metric USING brin (ts)",
}

type footprintFixture struct {
	srv     *Server
	counter *querycount.Counter
	conn    *pgx.Conn
	tasks   []footprint.Task
	work    footprint.Workload
	seq     int
}

func newFootprintFixture(tb testing.TB) *footprintFixture {
	tb.Helper()
	return newFootprintFixtureAt(tb, time.Now())
}

// footprintStart is when the workload's first check is stamped, for a run that
// starts at now: an hour back, so every sample is on time. The measurement
// window is one check after another, 30 s apart, and every row of it must
// land in one day's partition. A window that crossed UTC midnight would put
// rows in two partitions, which leaves a part-filled heap page in the middle
// of the window and a second partition's index overhead in the per-row
// figure (#3382). So when the hour-back start is within the window of
// midnight, the start moves forward to midnight, which is still in the past.
func footprintStart(now time.Time) time.Time {
	start := now.UTC().Add(-time.Hour).Truncate(time.Second)
	end := start.Add(footprintTicks * 30 * time.Second)
	if midnight := end.Truncate(24 * time.Hour); midnight.After(start) {
		return midnight
	}
	return start
}

// newFootprintFixtureAt is the fixture for a run that starts at now. The
// tests pass the real clock; one passes a moment just before UTC midnight, the
// edge the window's partition turns on.
func newFootprintFixtureAt(tb testing.TB, now time.Time) *footprintFixture {
	tb.Helper()
	if testing.Short() {
		tb.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	dsn := storagetest.NewDSN(tb)
	counter := querycount.New()
	gw, err := storage.NewPG(ctx, dsn, storage.WithQueryTracer(counter),
		storage.WithSecretProvider(secret.NewStaticProvider(bytes.Repeat([]byte{0x7}, 32))))
	if err != nil {
		tb.Fatalf("open gateway: %v", err)
	}
	tb.Cleanup(gw.Close)
	if err := seed.Run(ctx, gw); err != nil {
		tb.Fatalf("boot seed: %v", err)
	}
	// The corporate world at the learner's size, its simulated endpoints on one
	// outpost: the fleet a lab runs, and what an outpost's tick carries.
	m, err := scenario.Shipped("corporate")
	if err != nil {
		tb.Fatalf("scenario: %v", err)
	}
	cat, err := scenario.ShippedCatalog()
	if err != nil {
		tb.Fatalf("catalog: %v", err)
	}
	plan, err := scenario.Resolve(m, cat, 20)
	if err != nil {
		tb.Fatalf("plan: %v", err)
	}
	all := scope.Set{All: true}
	if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: footprintOutpost, Label: "Footprint Outpost"}, all, all); err != nil {
		tb.Fatalf("outpost: %v", err)
	}
	if _, err := devseed.SeedPlan(ctx, gw, "", plan, devseed.PlanOptions{Endpoints: true, Outpost: footprintOutpost}); err != nil {
		tb.Fatalf("world seed: %v", err)
	}
	wl, err := gw.OutpostWorklist(ctx, footprintOutpost)
	if err != nil {
		tb.Fatalf("worklist: %v", err)
	}
	// One poll task per endpoint: an outpost checks each endpoint once per tick.
	byEndpoint := map[string]string{}
	for _, t := range wl.Tasks {
		if t.Mode != "poll" {
			continue
		}
		if cur, ok := byEndpoint[t.EndpointID]; !ok || t.ID < cur {
			byEndpoint[t.EndpointID] = t.ID
		}
	}
	var tasks []footprint.Task
	for _, id := range byEndpoint {
		tasks = append(tasks, footprint.Task{ID: id, Outpost: footprintOutpost})
	}
	sort.Slice(tasks, func(i, j int) bool { return tasks[i].ID < tasks[j].ID })
	if len(tasks) == 0 {
		tb.Fatalf("the world placed no poll task on %s", footprintOutpost)
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		tb.Fatalf("connect: %v", err)
	}
	tb.Cleanup(func() { _ = conn.Close(context.Background()) })
	srv := &Server{store: gw, orphans: newOrphanTally(orphanWindow)}
	// The catalog's clock stands still, so the warm-up reads the catalogs'
	// fingerprint and the window's batches fall inside its interval, as a
	// fleet's do once more than a few outposts tick (#1928).
	frozen := time.Now()
	srv.catalog.now = func() time.Time { return frozen }
	return &footprintFixture{
		srv:     srv,
		counter: counter,
		conn:    conn,
		tasks:   tasks,
		work: footprint.Workload{
			Mix:     footprint.StandardMix,
			Cadence: 30 * time.Second,
			Start:   footprintStart(now),
		},
	}
}

// deliver hands one outpost tick, a group for each of tasks (#1582), to the
// handler as JetStream would, and fails unless the batch was acked and every
// group landed: a refused, orphaned or redelivered group means the workload no
// longer fits the fleet, and every count after it would lie.
func (f *footprintFixture) deliver(tb testing.TB, tasks []footprint.Task, tick int) {
	tb.Helper()
	data, err := proto.Marshal(f.tickBatch(tasks, tick))
	if err != nil {
		tb.Fatalf("marshal: %v", err)
	}
	f.seq++
	m := &deliveredMsg{
		subject: collection.TelemetrySubject(footprintOutpost),
		data:    data,
		header:  nats.Header{jetstream.MsgIDHeader: []string{fmt.Sprintf("fp-%d", f.seq)}},
	}
	f.srv.handleTelemetry(m)
	if !m.acked || m.termed || m.naked {
		tb.Fatalf("tick %d: acked=%v termed=%v naked=%v (the batch did not land)", tick, m.acked, m.termed, m.naked)
	}
	if orphans := f.srv.orphans.drain(); len(orphans) > 0 {
		tb.Fatalf("tick %d: orphaned groups %v (the workload no longer fits the fleet)", tick, orphans)
	}
}

// tickBatch is one outpost tick of the standard workload: each task's check as
// its own group, in task order, on the footprint outpost.
func (f *footprintFixture) tickBatch(tasks []footprint.Task, tick int) *ogv1.TelemetryBatch {
	ev := &ogv1.TelemetryBatch{OutpostId: footprintOutpost}
	for _, task := range tasks {
		ev.Groups = append(ev.Groups, asTick(f.work.Batch(task, tick)).GetGroups()...)
	}
	return ev
}

func (f *footprintFixture) tick(tb testing.TB, tick int) {
	f.deliver(tb, f.tasks, tick)
}

// relationBytes is a relation's heap and its indexes after VACUUM. With
// rebuilt set, the indexes are rebuilt first (REINDEX), so the figure is what
// the entries occupy packed, the same on every run, rather than what this
// run's page splits left.
func (f *footprintFixture) relationBytes(tb testing.TB, table string, rebuilt bool) (heap, index int64) {
	tb.Helper()
	ctx := context.Background()
	if _, err := f.conn.Exec(ctx, "vacuum "+pgx.Identifier{table}.Sanitize()); err != nil {
		tb.Fatalf("vacuum %s: %v", table, err)
	}
	if rebuilt {
		if _, err := f.conn.Exec(ctx, "reindex table "+pgx.Identifier{table}.Sanitize()); err != nil {
			tb.Fatalf("reindex %s: %v", table, err)
		}
	}
	// A partitioned table (metric, #1275) holds nothing itself: its size is
	// its partitions', heap and indexes, summed over the partition tree.
	if err := f.conn.QueryRow(ctx, `select coalesce(sum(pg_relation_size(r)), 0)::bigint, coalesce(sum(pg_indexes_size(r)), 0)::bigint
		from (select relid as r from pg_partition_tree($1::regclass) where isleaf
			union select $1::regclass where not exists (select 1 from pg_partition_tree($1::regclass))) leaves`, table).Scan(&heap, &index); err != nil {
		tb.Fatalf("size %s: %v", table, err)
	}
	return heap, index
}

// rowsPerFullPage is how many of the metric rows after afterID each heap page
// holds, for every page but the window's first and last (which share space
// with rows outside it, or are not full yet).
func (f *footprintFixture) rowsPerFullPage(tb testing.TB, afterID int64) []int64 {
	tb.Helper()
	rows, err := f.conn.Query(context.Background(), `select count(*) from metric where id > $1
		group by tableoid, (ctid::text::point)[0] order by tableoid, (ctid::text::point)[0]`, afterID)
	if err != nil {
		tb.Fatalf("rows per page: %v", err)
	}
	counts, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		tb.Fatalf("rows per page: %v", err)
	}
	if len(counts) < 3 {
		tb.Fatalf("the window spans %d heap pages; at least 3 are needed to see a full one", len(counts))
	}
	return counts[1 : len(counts)-1]
}

// checkPageDensity holds the heap layout of the window's pages, given the rows
// each holds (rowsPerFullPage), to its two real promises: no page holds more
// than want rows, and some page holds exactly want. A row that grows lowers
// every page's most, and a row that shrinks raises it, so either fails here.
//
// It does not ask every page to be full. Each connection that wrote keeps its
// own open page and fills it first on its next insert, so when a batch lands
// on a different pooled connection than the last one (under host load, or with
// a background write holding the usual one) the batches interleave and leave
// one part-filled page per connection (#3461). A window's part-filled pages
// can then be no more than the connections that could have written it.
func checkPageDensity(perPage []int64, want int64, connections int) error {
	most, partial := int64(0), 0
	for _, n := range perPage {
		most = max(most, n)
		if n < want {
			partial++
		}
	}
	if most != want {
		return fmt.Errorf("the fullest page of the window holds %d rows, want %d (%.1f bytes a row, want %.1f); pages hold %v",
			most, want, 8192/float64(max(most, 1)), 8192/float64(want), perPage)
	}
	if partial > connections {
		return fmt.Errorf("%d pages of the window hold fewer than %d rows, more than the %d connections that could each leave one open; pages hold %v",
			partial, want, connections, perPage)
	}
	return nil
}

func (f *footprintFixture) indexDefinitions(tb testing.TB, table string) []string {
	tb.Helper()
	rows, err := f.conn.Query(context.Background(), `select indexdef from pg_indexes where tablename = $1 order by indexname`, table)
	if err != nil {
		tb.Fatalf("index definitions: %v", err)
	}
	defs, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		tb.Fatalf("index definitions: %v", err)
	}
	return defs
}

func (f *footprintFixture) count(tb testing.TB, sql string) int64 {
	tb.Helper()
	var n int64
	if err := f.conn.QueryRow(context.Background(), sql).Scan(&n); err != nil {
		tb.Fatalf("%s: %v", sql, err)
	}
	return n
}

func (f *footprintFixture) walLSN(tb testing.TB) string {
	tb.Helper()
	var lsn string
	if err := f.conn.QueryRow(context.Background(), `select pg_current_wal_lsn()::text`).Scan(&lsn); err != nil {
		tb.Fatalf("wal lsn: %v", err)
	}
	return lsn
}

// TestIngestFootprint measures the standard workload over the corporate world's
// fleet and holds the counts. A change to the ingest path that moves a count
// fails here with the number, and the PR that moves it on purpose (batched
// writes, #1274; narrow rows, #1275) updates the pin and says why.
func TestIngestFootprint(t *testing.T) {
	measureIngestFootprint(t, time.Now())
}

// TestIngestFootprintJustBeforeMidnight runs the measurement as a run that
// starts a minute before the hour past UTC midnight, when the hour-back start
// falls seconds before midnight and the second check is the last of its day.
// The run in #3382 did, and its window put rows in two day partitions. The
// window must still sit in one.
func TestIngestFootprintJustBeforeMidnight(t *testing.T) {
	// Nightly (#3493): what it does depends on the time of day it runs.
	timingbench.Require(t)
	midnight := time.Now().UTC().Truncate(24 * time.Hour)
	// The window starts at that midnight (footprintStart), and a sample more
	// than 23 hours old makes the landing check it against its series' window,
	// two more statements a batch (tooOldSlack, #3490). That is a late-data
	// path, not the on-time one this test counts. In the day's last hour the
	// midnight is that old, so the test has nothing to measure; the pure
	// TestFootprintStartStaysInOneDay still holds the edge then.
	if age := time.Since(midnight); age > 22*time.Hour {
		t.Skipf("the day's midnight is %s old, so its samples would take the late-data path; the edge is held by TestFootprintStartStaysInOneDay", age.Round(time.Minute))
	}
	measureIngestFootprint(t, midnight.Add(time.Hour-32*time.Second))
}

// TestCheckPageDensity holds the page check to its promise without a database:
// a part-filled page per connection passes; a row that grew or shrank, or more
// part-filled pages than connections, fails.
func TestCheckPageDensity(t *testing.T) {
	const want = 136
	cases := []struct {
		name  string
		pages []int64
		conns int
		ok    bool
	}{
		{"all full", []int64{136, 136, 136, 136}, 4, true},
		{"one open page per connection (#3461)", []int64{136, 116, 136, 84, 136, 64}, 4, true},
		{"more part pages than connections", []int64{136, 100, 90, 80, 136}, 2, false},
		{"row grew by 4 bytes", []int64{132, 132, 132, 132}, 4, false},
		{"row grew, one page still short", []int64{130, 130, 130, 64}, 4, false},
		{"row shrank", []int64{140, 140, 140, 140}, 4, false},
		{"one page too many rows", []int64{136, 137, 136}, 4, false},
	}
	for _, c := range cases {
		if err := checkPageDensity(c.pages, want, c.conns); (err == nil) != c.ok {
			t.Errorf("%s: err = %v, want ok = %v", c.name, err, c.ok)
		}
	}
}

// TestFootprintStartStaysInOneDay holds footprintStart to its promise at every
// 10 s of a day: the window's first and last check are in the same UTC day,
// and the window is in the past.
func TestFootprintStartStaysInOneDay(t *testing.T) {
	day := time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)
	window := footprintTicks * 30 * time.Second
	for at := day; at.Before(day.AddDate(0, 0, 1)); at = at.Add(10 * time.Second) {
		start := footprintStart(at)
		if !start.Truncate(24 * time.Hour).Equal(start.Add(window).Truncate(24 * time.Hour)) {
			t.Fatalf("a run at %s starts its window at %s, which ends in another UTC day", at.Format(time.RFC3339), start.Format(time.RFC3339))
		}
		if start.Add(window).After(at) {
			t.Fatalf("a run at %s starts its window at %s, which ends in the future", at.Format(time.RFC3339), start.Format(time.RFC3339))
		}
		if at.Sub(start) < time.Hour-window || at.Sub(start) > time.Hour+time.Second {
			t.Fatalf("a run at %s starts its window at %s, not about an hour back", at.Format(time.RFC3339), start.Format(time.RFC3339))
		}
	}
}

func measureIngestFootprint(t *testing.T, now time.Time) {
	f := newFootprintFixtureAt(t, now)
	ctx := context.Background()

	// The warm-up check lands every property's first value and the endpoints'
	// first seen stamps; the window after it is the steady state.
	f.tick(t, 0)

	metricRows0 := f.count(t, `select count(*) from metric`)
	lastMetricID := f.count(t, `select coalesce(max(id), 0) from metric`)
	propertyRows0 := f.count(t, `select count(*) from property where provenance = 'observed'`)
	_, metricIndex0 := f.relationBytes(t, "metric", true)
	receiptHeap0, receiptIndex0 := f.relationBytes(t, "telemetry_receipt", false)
	lsn0 := f.walLSN(t)
	f.counter.Reset()

	for tick := 1; tick <= footprintTicks; tick++ {
		f.tick(t, tick)
	}

	statements := f.counter.N()
	lsn1 := f.walLSN(t)
	// One batch is one outpost tick (#1582), a group for every task, so the
	// statements and the receipt are per tick and the rows per check.
	batches := footprintTicks
	checks := footprintTicks * len(f.tasks)
	var metricsPerBatch, propertiesPerBatch int
	for _, s := range footprint.StandardMix {
		if s.Lane == footprint.MetricLane {
			metricsPerBatch++
		} else {
			propertiesPerBatch++
		}
	}
	observations := checks * (metricsPerBatch + propertiesPerBatch)
	metricRows := f.count(t, `select count(*) from metric`) - metricRows0
	propertyRows := f.count(t, `select count(*) from property where provenance = 'observed'`) - propertyRows0
	_, liveIndex := f.relationBytes(t, "metric", false)
	liveIndex -= metricIndex0
	perPage := f.rowsPerFullPage(t, lastMetricID)
	_, metricIndex := f.relationBytes(t, "metric", true)
	metricIndex -= metricIndex0
	receiptHeap, receiptIndex := f.relationBytes(t, "telemetry_receipt", false)
	receiptBytes := receiptHeap - receiptHeap0 + receiptIndex - receiptIndex0
	var walBytes int64
	if err := f.conn.QueryRow(ctx, `select pg_wal_lsn_diff($1::pg_lsn, $2::pg_lsn)::bigint`, lsn1, lsn0).Scan(&walBytes); err != nil {
		t.Fatalf("wal diff: %v", err)
	}

	t.Logf("ingest footprint, standard mix, corporate scenario, 20 systems, %d tasks x %d ticks = %d batches of %d groups, %d observations",
		len(f.tasks), footprintTicks, batches, len(f.tasks), observations)
	t.Logf("  statements per batch     %8.2f", float64(statements)/float64(batches))
	t.Logf("  metric rows per obs      %8.3f  (%d rows for %d metric observations)", float64(metricRows)/float64(checks*metricsPerBatch), metricRows, checks*metricsPerBatch)
	t.Logf("  property rows per obs    %8.3f  (%d rows for %d property observations)", float64(propertyRows)/float64(checks*propertiesPerBatch), propertyRows, checks*propertiesPerBatch)
	densest := slices.Max(perPage)
	t.Logf("  metric rows per heap page %7d  (%d pages; %.1f bytes a row)", densest, len(perPage), 8192/float64(densest))
	t.Logf("  metric index per row     %8.1f  (after REINDEX; held)", float64(metricIndex)/float64(metricRows))
	t.Logf("  metric index per row     %8.1f  (live, as this run's splits left it; varies with the fleet's random uuids)", float64(liveIndex)/float64(metricRows))
	t.Logf("  receipt bytes per batch  %8.1f", float64(receiptBytes)/float64(batches))
	seriesHeap, seriesIndex := f.relationBytes(t, "metric_series", false)
	t.Logf("  metric series            %8d  (%d bytes, heap and index: one row per series, not per sample)",
		f.count(t, `select count(*) from metric_series`), seriesHeap+seriesIndex)
	t.Logf("  WAL bytes per obs        %8.1f  (diagnostic, not held)", float64(walBytes)/float64(observations))

	if statements != wantStatementsPerBatch*batches {
		t.Errorf("statements: %d over %d batches (%.2f a batch), want exactly %d a batch; one batch issued:\n  %s",
			statements, batches, float64(statements)/float64(batches), wantStatementsPerBatch,
			strings.Join(firstBatchStatements(f.counter, statements/batches), "\n  "))
	}
	if want := int64(checks * metricsPerBatch); metricRows != want {
		t.Errorf("metric rows: %d for %d metric observations; a quantity stores every observation", metricRows, want)
	}
	if propertyRows != 0 {
		t.Errorf("property rows: %d in a window where no property changed; the property lane stores transitions only", propertyRows)
	}
	if err := checkPageDensity(perPage, wantMetricRowsPerPage, f.srv.store.(*storage.PG).PoolSize()); err != nil {
		t.Errorf("metric heap: %v", err)
	}
	if perRow := float64(metricIndex) / float64(metricRows); perRow > maxMetricIndexBytesPerRow {
		t.Errorf("metric indexes: %.1f bytes a row after REINDEX, over the %d bound", perRow, maxMetricIndexBytesPerRow)
	}
	if got := f.indexDefinitions(t, "metric"); strings.Join(got, "\n") != strings.Join(wantMetricIndexes, "\n") {
		t.Errorf("metric indexes changed:\n  got  %s\n  want %s", strings.Join(got, "\n       "), strings.Join(wantMetricIndexes, "\n       "))
	}
	if testing.Verbose() {
		t.Logf("the statements of one batch:\n  %s", strings.Join(firstBatchStatements(f.counter, wantStatementsPerBatch), "\n  "))
	}
}

// BenchmarkIngestFootprint is the timed half (#1272): the wall-clock cost of one
// outpost tick through the real handler, one batch of a group per task (#1582),
// at a small fleet and the whole corporate world at 20 systems, about a factor of ten apart
// (ADR-0094: two sizes, so a constant reads apart from a linear cost).
// Diagnostic only: run with make bench before and after a change that claims
// an effect, compare with benchstat, never assert.
func BenchmarkIngestFootprint(b *testing.B) {
	f := newFootprintFixture(b)
	f.tick(b, 0) // first values and seen stamps, outside the timed section
	sizes := []struct {
		name  string
		tasks []footprint.Task
	}{
		{"fleet=13", f.tasks[:min(13, len(f.tasks))]},
		{fmt.Sprintf("fleet=%d", len(f.tasks)), f.tasks},
	}
	tick := 1
	for _, size := range sizes {
		b.Run(size.name, func(b *testing.B) {
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				tick++
				f.deliver(b, size.tasks, tick)
			}
		})
	}
}

// firstBatchStatements is the statements the first measured batch issued, so a
// count that moves names what moved.
func firstBatchStatements(c *querycount.Counter, n int) []string {
	all := c.Summary()
	if n > len(all) {
		n = len(all)
	}
	return all[:n]
}

// deliveredMsg is the transport double: a JetStream delivery carrying an outpost's
// batch on its own subject with a message id, recording how the handler
// answered it. Everything behind it is real.
type deliveredMsg struct {
	subject string
	data    []byte
	header  nats.Header
	acked   bool
	naked   bool
	termed  bool
}

func (m *deliveredMsg) Metadata() (*jetstream.MsgMetadata, error) {
	return &jetstream.MsgMetadata{NumDelivered: 1}, nil
}
func (m *deliveredMsg) Data() []byte                    { return m.data }
func (m *deliveredMsg) Headers() nats.Header            { return m.header }
func (m *deliveredMsg) Subject() string                 { return m.subject }
func (m *deliveredMsg) Reply() string                   { return "" }
func (m *deliveredMsg) Ack() error                      { m.acked = true; return nil }
func (m *deliveredMsg) DoubleAck(context.Context) error { m.acked = true; return nil }
func (m *deliveredMsg) Nak() error                      { m.naked = true; return nil }
func (m *deliveredMsg) NakWithDelay(time.Duration) error {
	m.naked = true
	return nil
}
func (m *deliveredMsg) InProgress() error { return nil }
func (m *deliveredMsg) Term() error       { m.termed = true; return nil }
func (m *deliveredMsg) TermWithReason(string) error {
	m.termed = true
	return nil
}
