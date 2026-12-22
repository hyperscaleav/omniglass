package storage_test

import (
	"context"
	"encoding/json"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/db"
	"github.com/hyperscaleav/omniglass/internal/migrate"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/hyperscaleav/omniglass/internal/window"
)

// Before #3820 the server stored a matched record's values on the component
// the record was matched to, naming the service in upstream_component_id and
// in source as <service>/<endpoint>. The move puts them back on the service,
// under the record. These tests plant a database the way the old server
// filled it, run the move, and check that every value and its time moved,
// that the component's page reads the same, and that a second run changes
// nothing.

const recordMoveVersion = "20261222165501"

const recordMoveMigration = "20261222165501_record_values_stay_with_the_service.sql"

const recordMoveFile = "migrations/" + recordMoveMigration

// fannedStore is a database the old server filled. The platform service
// manages three codecs, each through records keyed by t-device-id:
//   - codec-1 by one live record, CODEC-1: its values move;
//   - codec-2 by a record that ended and a live one: which record each value
//     came from is not stored, so its values stay;
//   - codec-3 by one live record, with two series of one metric (the
//     platform was renamed between them), only one of which can move.
type fannedStore struct {
	oldStore
	platform, codec1, codec2, codec3 string
	// link is the relationship linking CODEC-1 to codec-1, made at
	// linkedAt, the start of today; the device dated its first value a day
	// before.
	link     string
	linkedAt time.Time
	gw       *storage.PG
}

// record is the instance the platform keeps its device record value under:
// the key's id and the value (storage.RecordInstance).
func (f fannedStore) record(t *testing.T, value string) string {
	t.Helper()
	return storage.RecordInstance(f.scalarText(t, `select id::text from property_type where name = 't-device-id'`), value, "")
}

func plantFannedStore(t *testing.T) fannedStore {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	dsn := storagetest.NewDSN(t)
	if err := migrate.RollbackBelow(dsn, recordMoveVersion); err != nil {
		t.Fatalf("roll back below the move: %v", err)
	}
	gw, err := storage.NewPG(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	// The metric's days, yesterday through the days ahead, as the server
	// makes them at boot.
	if _, err := gw.EnsureMetricPartitions(context.Background()); err != nil {
		t.Fatal(err)
	}
	f := fannedStore{oldStore: oldStore{dsn: dsn, conn: connectDSN(t, dsn)}, gw: gw,
		linkedAt: time.Now().UTC().Truncate(24 * time.Hour)}
	// The page reads here are today's, which read the records a service has
	// kept rows under: a later table, made beside the old store as its own
	// migration makes it.
	raw, err := db.FS.ReadFile("migrations/20261222165502_kept_record.sql")
	if err != nil {
		t.Fatal(err)
	}
	keptUp, _, _ := strings.Cut(string(raw), "-- migrate:down")
	mustExec(t, f.conn, strings.TrimPrefix(keptUp, "-- migrate:up"))
	linkedAt := f.linkedAt
	for _, sql := range []string{
		`insert into property_type (name, official, data_type) values ('t-device-id', false, 'string'), ('t-power', false, 'string')`,
		`insert into metric_type (name, data_type) values ('t-calls', 'float')`,
		`insert into event_type (name) values ('t-call-ended')`,
		`insert into component (name, product_id) select n, (select id from product where name = 'generic-device')
			from unnest(array['platform', 'codec-1', 'codec-2', 'codec-3']) n`,
	} {
		mustExec(t, f.conn, sql)
	}
	id := func(name string) string {
		return f.scalarText(t, `select id::text from component where name = $1`, name)
	}
	f.platform, f.codec1, f.codec2, f.codec3 = id("platform"), id("codec-1"), id("codec-2"), id("codec-3")
	link := func(value, codec string, made time.Time, ended *time.Time) string {
		return f.scalarText(t, `insert into manages_relationship (upstream_component_id, upstream_instance, downstream_component_id, key_id, value, by, created_at, ended_at)
			values ($1, $2, $3, (select id from property_type where name = 't-device-id'), $2, 'match', $4, $5) returning id::text`,
			f.platform, value, codec, made, ended)
	}
	f.link = link("CODEC-1", f.codec1, linkedAt, nil)
	ended := linkedAt.Add(24 * time.Hour)
	link("OLD-2", f.codec2, linkedAt, &ended)
	link("CODEC-2", f.codec2, ended, nil)
	link("CODEC-3", f.codec3, linkedAt, nil)

	// What the old server stored on each codec from the platform, all of it
	// yesterday, so none is dated ahead: a metric series of 48 samples, eight power-state changes, five call
	// events and five log lines, the first a day before the relationship.
	first := linkedAt.Add(-24 * time.Hour)
	for _, codec := range []string{f.codec1, f.codec2, f.codec3} {
		f.plantFanned(t, codec, "platform/feed", first)
	}
	// A second series on codec-3, from before the platform's rename.
	f.plantSeries(t, f.codec3, "platform-old/feed", first)
	// What stays on codec-1 whatever happens: its own value, a value about a
	// part of it (an instance of its own), and a rule's output.
	mustExec(t, f.conn, `insert into property (ts, owner_kind, component_id, property_type_id, instance, value, provenance, source, upstream_component_id)
		select $1::timestamptz + i * interval '1 hour', 'component', $2, (select id from property_type where name = 't-power'), inst, to_jsonb(v), 'observed', src, up
		from (values (1, '', 'own-on', 'own-port', null::uuid), (2, 'mic-1', 'mic-on', 'platform/feed', $3::uuid)) x(i, inst, v, src, up)`,
		first, f.codec1, f.platform)
	mustExec(t, f.conn, `insert into property (ts, owner_kind, component_id, property_type_id, instance, value, provenance, source, source_rule, upstream_component_id)
		values ($1, 'component', $2, (select id from property_type where name = 't-power'), '', '"calc-on"', 'calculated', 'rule:power', 'power', $3)`,
		first.Add(3*time.Hour), f.codec1, f.platform)
	return f
}

// plantFanned stores on codec what the old server stored from the platform.
func (f fannedStore) plantFanned(t *testing.T, codec, source string, first time.Time) {
	t.Helper()
	f.plantSeries(t, codec, source, first)
	mustExec(t, f.conn, `insert into property (ts, owner_kind, component_id, property_type_id, instance, value, provenance, source, upstream_component_id)
		select $1::timestamptz + i * interval '3 hours', 'component', $2, (select id from property_type where name = 't-power'), '',
			to_jsonb(case when i % 2 = 0 then 'on' else 'standby' end), 'observed', $3, $4
		from generate_series(0, 7) i`, first, codec, source, f.platform)
	mustExec(t, f.conn, `insert into property_observed (component_id, property_type_id, instance, provenance, observer, observed_at)
		values ($1, (select id from property_type where name = 't-power'), '', 'observed', $2::text || '/feed', $3)`,
		codec, f.platform, first.Add(23*time.Hour))
	mustExec(t, f.conn, `insert into event (ts, owner_kind, component_id, event_type_id, message, source, upstream_component_id)
		select $1::timestamptz + i * interval '4 hours', 'component', $2, (select id from event_type where name = 't-call-ended'),
			'call ' || i || ' ended', $3, $4
		from generate_series(0, 4) i`, first, codec, source, f.platform)
	mustExec(t, f.conn, `insert into log_line (ts, received_at, component_id, source, severity, message, upstream_component_id)
		select $1::timestamptz + i * interval '4 hours', $1::timestamptz + i * interval '4 hours' + interval '2 seconds', $2, 'syslog', 'info',
			'line ' || i, $3
		from generate_series(0, 4) i`, first, codec, f.platform)
}

// plantSeries stores one metric series of 48 half-hourly samples on codec.
func (f fannedStore) plantSeries(t *testing.T, codec, source string, first time.Time) {
	t.Helper()
	mustExec(t, f.conn, `with s as (insert into metric_series (metric_type_id, owner_kind, component_id, provenance, source, upstream_component_id)
			values ((select id from metric_type where name = 't-calls'), 'component', $2, 'observed', $3, $4) returning id)
		insert into metric (series_id, ts, value) select s.id, $1::timestamptz + i * interval '30 minutes', i from s, generate_series(0, 47) i`,
		first, codec, source, f.platform)
}

// codecPage is everything the codec's page reads, as text: the instance
// table of each key, the metric's history, the newest power state and when
// it was last seen, the events and the log lines.
func codecPage(t *testing.T, gw *storage.PG, codec string) string {
	t.Helper()
	ctx := context.Background()
	all := scope.Set{All: true}
	now := time.Now().UTC()
	rng := storage.HistoryRange{Since: now.AddDate(0, 0, -7), Until: now.AddDate(0, 0, 7)}
	var parts []any
	add := func(v any, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		parts = append(parts, v)
	}
	add(gw.ComponentInstances(ctx, codec, "t-calls", all))
	add(gw.ComponentInstances(ctx, codec, "t-power", all))
	add(gw.ListMetricSeriesRange(ctx, "component", codec, "t-calls", storage.SeriesRange{From: rng.Since, To: rng.Until, Limit: 1000}))
	add(gw.LatestProperty(ctx, codec, "t-power", ""))
	add(gw.ListComponentEvents(ctx, codec, rng, 100, storage.EventFilter{}))
	add(gw.ListComponentLogs(ctx, codec, rng, 100, storage.LogFilter{}))
	b, err := json.Marshal(parts)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// movedRows is every value the platform reported about a record, by table,
// id and time, wherever it is stored, with where it is stored.
const movedRowsSQL = `select 'metric', x.series_id, x.ts, x.value::text, s.component_id::text, s.instance, s.source, coalesce(s.upstream_component_id::text, '')
		from metric x join metric_series s on s.id = x.series_id where s.provenance = 'observed'
	union all select 'property', p.id, p.ts, p.value::text, p.component_id::text, p.instance, p.source, coalesce(p.upstream_component_id::text, '')
		from property p where p.provenance = 'observed'
	union all select 'event', e.id, e.ts, e.message, e.component_id::text, e.instance, e.source, coalesce(e.upstream_component_id::text, '')
		from event e
	union all select 'log', g.id, g.ts, g.message, g.component_id::text, g.instance, g.source, coalesce(g.upstream_component_id::text, '')
		from log_line g
	order by 1, 2, 3`

type movedRow struct {
	Table                              string
	ID                                 int64
	TS                                 time.Time
	Value, Owner, Instance, Source, Up string
}

// TestEveryMatchedValueMovesToTheServiceUnderItsRecord: every value the old
// server stored on codec-1 from the platform is, after the move, the same row
// with the same value and time, on the platform under CODEC-1, its source the
// endpoint alone (a log line keeps its own), naming no upstream. Every other
// row is untouched (codec-3's are TestValuesWhoseRecordIsNotPlainStayWhereTheyAre's).
// codec-1's page reads the same before and after.
func TestEveryMatchedValueMovesToTheServiceUnderItsRecord(t *testing.T) {
	t.Parallel()
	f := plantFannedStore(t)
	page := codecPage(t, f.gw, "codec-1")
	for _, want := range []string{`"call 4 ended"`, `"line 4"`, `"platform/feed"`, `"Value":47`, `"standby"`} {
		if !strings.Contains(page, want) {
			t.Fatalf("codec-1's page before the move lacks %s, so it reads nothing the move could change:\n%s", want, page)
		}
	}
	before := collect[movedRow](t, f.conn, movedRowsSQL)

	if err := migrate.Run(f.dsn); err != nil {
		t.Fatalf("migrate forward: %v", err)
	}
	after := collect[movedRow](t, f.conn, movedRowsSQL)
	if len(after) != len(before) {
		t.Fatalf("%d rows after the move, want the %d before", len(after), len(before))
	}
	moved := map[string]int{}
	for i, b := range before {
		a := after[i]
		if a.Table != b.Table || a.ID != b.ID || !a.TS.Equal(b.TS) || a.Value != b.Value {
			t.Fatalf("row %+v became %+v", b, a)
		}
		fromPlatform := b.Up == f.platform && b.Instance == ""
		if b.Owner == f.codec3 && fromPlatform {
			continue // TestValuesWhoseRecordIsNotPlainStayWhereTheyAre
		}
		if b.Owner != f.codec1 || !fromPlatform {
			if a != b {
				t.Fatalf("row %+v is not codec-1's from the platform, but changed to %+v", b, a)
			}
			continue
		}
		wantSource := strings.TrimPrefix(b.Source, "platform/")
		if a.Owner != f.platform || a.Instance != f.record(t, "CODEC-1") || a.Source != wantSource || a.Up != "" {
			t.Fatalf("row %+v moved to %+v, want it on the platform under CODEC-1 from %q", b, a, wantSource)
		}
		moved[b.Table]++
	}
	for table, want := range map[string]int{"metric": 48, "property": 8, "event": 5, "log": 5} {
		if moved[table] != want {
			t.Errorf("%d %s rows moved, want %d", moved[table], table, want)
		}
	}
	if got := codecPage(t, f.gw, "codec-1"); got != page {
		t.Errorf("codec-1's page changed in the move\nbefore %s\n after %s", page, got)
	}
}

// TestAMovedRecordsRelationshipStartsAtItsFirstValue: the device dated
// CODEC-1's first value a day before the relationship was made, so the
// relationship now starts then (a history read takes a record's values from
// its start), and its history records the change once. The stamp of when
// the platform last saw the power state moves with the rows.
func TestAMovedRecordsRelationshipStartsAtItsFirstValue(t *testing.T) {
	t.Parallel()
	f := plantFannedStore(t)
	if err := migrate.Run(f.dsn); err != nil {
		t.Fatalf("migrate forward: %v", err)
	}
	var made time.Time
	if err := f.conn.QueryRow(context.Background(), `select created_at from manages_relationship where id = $1`, f.link).Scan(&made); err != nil {
		t.Fatal(err)
	}
	if want := f.linkedAt.Add(-24 * time.Hour); !made.Equal(want) {
		t.Errorf("CODEC-1's relationship starts %v, want its first value's time %v", made, want)
	}
	if n := f.scalar(t, `select count(*) from relationship_history where relationship_id = $1 and change = 'updated'`, f.link); n != 1 {
		t.Errorf("%d updated rows in CODEC-1's relationship history, want 1", n)
	}
	if n := f.scalar(t, `select count(*) from property_observed where component_id = $1 and instance = $2 and observer = 'feed'`, f.platform, f.record(t, "CODEC-1")); n != 1 {
		t.Errorf("%d stamps on the platform under CODEC-1 from feed, want 1", n)
	}
	if n := f.scalar(t, `select count(*) from property_observed where component_id = $1`, f.codec1); n != 0 {
		t.Errorf("codec-1 still holds %d stamps of the platform's values", n)
	}
}

// TestValuesWhoseRecordIsNotPlainStayWhereTheyAre: codec-2's record moved
// away and back, so its rows do not say which record each came from, and
// they stay on codec-2. Of codec-3's two series of one metric, one moves and
// the other, whose new key the first now holds, stays: no two series merge,
// and no sample is lost.
func TestValuesWhoseRecordIsNotPlainStayWhereTheyAre(t *testing.T) {
	t.Parallel()
	f := plantFannedStore(t)
	held := func(codec string) int {
		return f.scalar(t, `select (select count(*) from metric x join metric_series s on s.id = x.series_id where s.component_id = $1)
			+ (select count(*) from property where component_id = $1) + (select count(*) from event where component_id = $1)
			+ (select count(*) from log_line where component_id = $1)`, codec)
	}
	codec2 := held(f.codec2)
	samples := f.scalar(t, `select count(*) from metric`)
	if err := migrate.Run(f.dsn); err != nil {
		t.Fatalf("migrate forward: %v", err)
	}
	if got := held(f.codec2); got != codec2 {
		t.Errorf("codec-2 holds %d rows after the move, want all %d it held", got, codec2)
	}
	if n := f.scalar(t, `select count(*) from metric_series where component_id = $1 and instance = $2 and source = 'feed'`, f.platform, f.record(t, "CODEC-3")); n != 1 {
		t.Errorf("%d of codec-3's series moved to the platform, want 1", n)
	}
	if n := f.scalar(t, `select count(*) from metric_series where component_id = $1 and upstream_component_id = $2`, f.codec3, f.platform); n != 1 {
		t.Errorf("%d of codec-3's series stayed, want 1", n)
	}
	if n := f.scalar(t, `select count(*) from metric`); n != samples {
		t.Errorf("%d metric samples after the move, want %d", n, samples)
	}
}

// TestMovingTheValuesTwiceChangesNothing: the file run again over a moved
// database changes no row.
func TestMovingTheValuesTwiceChangesNothing(t *testing.T) {
	t.Parallel()
	f := plantFannedStore(t)
	if err := migrate.Run(f.dsn); err != nil {
		t.Fatalf("migrate forward: %v", err)
	}
	image := func() string {
		return f.scalarText(t, `select md5(concat_ws('|',
			(select string_agg(s::text, ',' order by id) from metric_series s),
			(select string_agg(p::text, ',' order by id) from property p),
			(select string_agg(e::text, ',' order by id) from event e),
			(select string_agg(g::text, ',' order by id) from log_line g),
			(select string_agg(o::text, ',' order by owner_id, property_type_id, instance, observer) from property_observed o),
			(select string_agg(d::text, ',' order by owner_id, property_type_id, instance, hour) from property_state_trend_dirty d),
			(select string_agg(c::text, ',' order by owner_id, type_id, hour) from calc_fold_dirty c),
			(select string_agg(r::text, ',' order by id) from manages_relationship r),
			(select string_agg(h::text, ',' order by id) from relationship_history h)))`)
	}
	want := image()
	raw, err := db.FS.ReadFile(recordMoveFile)
	if err != nil {
		t.Fatal(err)
	}
	up, _, _ := strings.Cut(string(raw), "-- migrate:down")
	for i := 1; i <= 2; i++ {
		mustExec(t, f.conn, strings.TrimPrefix(up, "-- migrate:up"))
		if got := image(); got != want {
			t.Fatalf("run %d of the move over a moved database changed a row", i)
		}
	}
}

// TestAMovedRecordStaysOffTheServiceOnceItsComponentGoes: a record the move
// put rows under and that reports nothing after the upgrade is noted as a
// record (kept_record), so deleting the component its relationship links to,
// which takes the relationship, does not turn its moved rows into the
// platform's own values (#3820).
func TestAMovedRecordStaysOffTheServiceOnceItsComponentGoes(t *testing.T) {
	t.Parallel()
	f := plantFannedStore(t)
	if err := migrate.Run(f.dsn); err != nil {
		t.Fatalf("migrate forward: %v", err)
	}
	all := scope.Set{All: true}
	if err := f.gw.DeleteComponent(context.Background(), "", "codec-1", all, all); err != nil {
		t.Fatal(err)
	}
	if n := f.scalar(t, `select count(*) from manages_relationship where downstream_component_id = $1`, f.codec1); n != 0 {
		t.Fatalf("codec-1 still has %d relationships, so its delete took nothing", n)
	}
	page := codecPage(t, f.gw, "platform")
	for _, leak := range []string{`"call 4 ended"`, `"line 4"`, `"standby"`, `"Value":47`} {
		if strings.Contains(page, leak) {
			t.Errorf("the platform's own page shows %s, a value it kept about codec-1:\n%s", leak, page)
		}
	}
}

// stateRow is one change of a property on a component: value at at, from the
// service up through its feed, or the component's own when up is "".
type stateRow struct {
	component, key, value, service, up string
	at                                 time.Time
}

func (f fannedStore) plantStates(t *testing.T, rows ...stateRow) {
	t.Helper()
	for _, r := range rows {
		source, up := "own-port", (*string)(nil)
		if r.up != "" {
			source, up = r.service+"/feed", &r.up
		}
		mustExec(t, f.conn, `insert into property (ts, owner_kind, component_id, property_type_id, instance, value, provenance, source, upstream_component_id)
			values ($1, 'component', $2, (select id from property_type where name = $3), '', to_jsonb($4::text), 'observed', $5, $6)`,
			r.at, r.component, r.key, r.value, source, up)
	}
}

// compact closes every hour of the time-in-state rollup it can.
func (f fannedStore) compact(t *testing.T) {
	t.Helper()
	if c, err := f.gw.CompactPropertyStateTrends(context.Background(), 10000, 30); err != nil || c.Behind {
		t.Fatalf("compact the property states: %+v, %v", c, err)
	}
}

// held is how long the rollup says component held each value of key at
// instance over the whole hours of [from, to).
func (f fannedStore) held(t *testing.T, component, key, instance string, from, to time.Time) map[string]time.Duration {
	t.Helper()
	h, err := f.gw.PropertyStateHeld(context.Background(), "component", component,
		f.scalarText(t, `select id::text from property_type where name = $1`, key), instance, window.Span{Start: from, End: to})
	if err != nil {
		t.Fatal(err)
	}
	if !h.Through.Equal(to) {
		t.Fatalf("the rollup answers through %v, want %v: the test reads hours that are not closed", h.Through, to)
	}
	return h.Held
}

// TestAMovedPropertysTimeInStateMovesWithIt: every value codec-3 holds of
// t-mode came from the platform, so the time-in-state rollup moves with the
// rows, the hours whose changes the retention has already pruned too. codec-3
// is left with nothing: it no longer reads as holding the platform's last
// value through every hour since (#3820).
func TestAMovedPropertysTimeInStateMovesWithIt(t *testing.T) {
	t.Parallel()
	f := plantFannedStore(t)
	mustExec(t, f.conn, `insert into property_type (name, official, data_type) values ('t-mode', false, 'string')`)
	from, to := f.linkedAt.AddDate(0, 0, -6), f.linkedAt.AddDate(0, 0, -3)
	row := func(value string, at time.Time) stateRow {
		return stateRow{component: f.codec3, key: "t-mode", value: value, service: "platform", up: f.platform, at: at}
	}
	f.plantStates(t, row("idle", from), row("busy", from.Add(5*time.Hour)), row("idle", from.Add(30*time.Hour)))
	f.compact(t)
	mustExec(t, f.conn, `delete from property where component_id = $1 and value = '"busy"'`, f.codec3)
	before := f.held(t, f.codec3, "t-mode", "", from, to)
	if before["busy"] != 25*time.Hour || before["idle"] != 47*time.Hour {
		t.Fatalf("codec-3 held %v before the move, want busy 25h and idle 47h", before)
	}
	if err := migrate.Run(f.dsn); err != nil {
		t.Fatalf("migrate forward: %v", err)
	}
	f.compact(t)
	if got := f.held(t, f.codec3, "t-mode", "", from, to); len(got) != 0 {
		t.Errorf("codec-3 still holds %v after its values moved, want nothing", got)
	}
	if got := f.held(t, f.platform, "t-mode", f.record(t, "CODEC-3"), from, to); !maps.Equal(got, before) {
		t.Errorf("the platform holds %v under CODEC-3, want what codec-3 held, %v", got, before)
	}
}

// TestAPropertyFromTwoSourcesIsFoldedAgainOnBothSides: codec-1 reports t-mode
// itself and the platform reports it too, so its rollup was folded from both.
// After the move each side's rollup holds what its own values say.
func TestAPropertyFromTwoSourcesIsFoldedAgainOnBothSides(t *testing.T) {
	t.Parallel()
	f := plantFannedStore(t)
	mustExec(t, f.conn, `insert into property_type (name, official, data_type) values ('t-mode', false, 'string')`)
	from, to := f.linkedAt.AddDate(0, 0, -6), f.linkedAt.AddDate(0, 0, -3)
	f.plantStates(t,
		stateRow{component: f.codec1, key: "t-mode", value: "own", at: from},
		stateRow{component: f.codec1, key: "t-mode", value: "theirs", service: "platform", up: f.platform, at: from.Add(10 * time.Hour)})
	f.compact(t)
	if got := f.held(t, f.codec1, "t-mode", "", from, to); got["theirs"] != 62*time.Hour {
		t.Fatalf("codec-1 held %v before the move, want the platform's value for 62h", got)
	}
	if err := migrate.Run(f.dsn); err != nil {
		t.Fatalf("migrate forward: %v", err)
	}
	f.compact(t)
	if got := f.held(t, f.codec1, "t-mode", "", from, to); len(got) != 1 || got["own"] != 72*time.Hour {
		t.Errorf("codec-1 holds %v after the move, want its own value for all 72h", got)
	}
	if got := f.held(t, f.platform, "t-mode", f.record(t, "CODEC-1"), from, to); len(got) != 1 || got["theirs"] != 62*time.Hour {
		t.Errorf("the platform holds %v under CODEC-1, want its value for 62h", got)
	}
}

// TestAPropertyTwoServicesReportedLeavesItsComponentNone: two services each
// report t-mode on codec-3, and each one's values move to it. codec-3 is left
// with no value, so no hour carries one past the first that moved.
func TestAPropertyTwoServicesReportedLeavesItsComponentNone(t *testing.T) {
	t.Parallel()
	f := plantFannedStore(t)
	mustExec(t, f.conn, `insert into property_type (name, official, data_type) values ('t-mode', false, 'string')`)
	mustExec(t, f.conn, `insert into component (name, product_id) values ('booking', (select id from product where name = 'generic-device'))`)
	booking := f.scalarText(t, `select id::text from component where name = 'booking'`)
	mustExec(t, f.conn, `insert into manages_relationship (upstream_component_id, upstream_instance, downstream_component_id, key_id, value, by)
		values ($1, 'BOOK-3', $2, (select id from property_type where name = 't-device-id'), 'BOOK-3', 'match')`, booking, f.codec3)
	from, to := f.linkedAt.AddDate(0, 0, -6), f.linkedAt.AddDate(0, 0, -3)
	f.plantStates(t,
		stateRow{component: f.codec3, key: "t-mode", value: "a", service: "platform", up: f.platform, at: from.Add(90 * time.Minute)},
		stateRow{component: f.codec3, key: "t-mode", value: "b", service: "booking", up: booking, at: from.Add(20 * time.Hour)})
	f.compact(t)
	if err := migrate.Run(f.dsn); err != nil {
		t.Fatalf("migrate forward: %v", err)
	}
	f.compact(t)
	if got := f.held(t, f.codec3, "t-mode", "", from, to); len(got) != 0 {
		t.Errorf("codec-3 holds %v after both services' values moved, want nothing", got)
	}
	if got := f.held(t, f.platform, "t-mode", f.record(t, "CODEC-3"), from, to); got["a"] != 72*time.Hour-90*time.Minute {
		t.Errorf("the platform holds %v under CODEC-3, want a from when it reported it", got)
	}
	if got := f.held(t, booking, "t-mode", f.record(t, "BOOK-3"), from, to); got["b"] != 52*time.Hour {
		t.Errorf("the booking service holds %v under BOOK-3, want b for 52h", got)
	}
}

// TestAValueDatedAheadStaysWithTheComponentItWasAbout: codec-1's clock ran
// ahead, so the old server stored values of it dated hours ahead. They stay
// on codec-1, whose page reads the same, and do not follow the record to
// codec-4, where they would outrank every real report until their date came.
func TestAValueDatedAheadStaysWithTheComponentItWasAbout(t *testing.T) {
	t.Parallel()
	f := plantFannedStore(t)
	ctx := context.Background()
	mustExec(t, f.conn, `insert into property_type (name, official, data_type) values ('t-mode', false, 'string')`)
	mustExec(t, f.conn, `insert into metric_type (name, data_type) values ('t-load', 'float')`)
	mustExec(t, f.conn, `insert into component (name, product_id) values ('codec-4', (select id from product where name = 'generic-device'))`)
	now := time.Now().UTC()
	ahead := now.Add(20 * time.Hour)
	f.plantStates(t,
		stateRow{component: f.codec1, key: "t-mode", value: "before", service: "platform", up: f.platform, at: now.Add(-20 * time.Hour)},
		stateRow{component: f.codec1, key: "t-mode", value: "ahead-mode", service: "platform", up: f.platform, at: ahead})
	mustExec(t, f.conn, `with s as (insert into metric_series (metric_type_id, owner_kind, component_id, provenance, source, upstream_component_id)
			values ((select id from metric_type where name = 't-load'), 'component', $1, 'observed', 'platform/feed', $2) returning id)
		insert into metric (series_id, ts, value) select s.id, v.ts, v.value from s, (values ($3::timestamptz, 1), ($4::timestamptz, 99)) v(ts, value)`,
		f.codec1, f.platform, now.Add(-2*time.Hour), ahead)
	mustExec(t, f.conn, `insert into event (ts, owner_kind, component_id, event_type_id, message, source, upstream_component_id)
		values ($1, 'component', $2, (select id from event_type where name = 't-call-ended'), 'ahead-event', 'platform/feed', $3)`, ahead, f.codec1, f.platform)
	mustExec(t, f.conn, `insert into log_line (ts, component_id, source, severity, message, upstream_component_id)
		values ($1, $2, 'syslog', 'info', 'ahead-line', $3)`, ahead, f.codec1, f.platform)
	page := func(codec string) string {
		t.Helper()
		mode, err := f.gw.LatestProperty(ctx, codec, "t-mode", "")
		if err != nil {
			t.Fatal(err)
		}
		load, err := f.gw.LatestMetricInstance(ctx, codec, "t-load", "")
		if err != nil {
			t.Fatal(err)
		}
		b, err := json.Marshal([]any{mode, load})
		if err != nil {
			t.Fatal(err)
		}
		return codecPage(t, f.gw, codec) + string(b)
	}
	before := page("codec-1")
	for _, want := range []string{"ahead-mode", `"Value":99`, "ahead-event", "ahead-line"} {
		if !strings.Contains(before, want) {
			t.Fatalf("codec-1's page before the move lacks %s:\n%s", want, before)
		}
	}
	if err := migrate.Run(f.dsn); err != nil {
		t.Fatalf("migrate forward: %v", err)
	}
	if got := page("codec-1"); got != before {
		t.Errorf("codec-1's page changed in the move\nbefore %s\n after %s", before, got)
	}
	if err := f.gw.EndRelationship(ctx, "", f.link, allRelScopes()); err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.CreateRelationship(ctx, "", storage.RelationshipSpec{Type: "manages", Upstream: "platform", DownstreamKind: "component", Downstream: "codec-4",
		Key: "t-device-id", Value: "CODEC-1"}, allRelScopes()); err != nil {
		t.Fatal(err)
	}
	got := page("codec-4")
	if !strings.Contains(got, `"standby"`) {
		t.Errorf("codec-4 does not read the record's current power state, so this proves nothing:\n%s", got)
	}
	for _, leak := range []string{"ahead-mode", `"Value":99`, "ahead-event", "ahead-line"} {
		if strings.Contains(got, leak) {
			t.Errorf("codec-4 shows %s, a value of codec-1 dated ahead:\n%s", leak, got)
		}
	}
}

// TestAMovedMetricIsFoldedAgain: a calc rule keeps the hours it has folded
// of codec-1's metric while its series is there. The move takes the series, so
// it writes what a series' delete writes: a generation every kept hour is
// checked against, so none of them is used again.
func TestAMovedMetricIsFoldedAgain(t *testing.T) {
	t.Parallel()
	f := plantFannedStore(t)
	gone := `select count(*) from calc_fold_dirty where owner_id = $1 and hour = '-infinity' and type_id = (select id from metric_type where name = 't-calls')`
	if n := f.scalar(t, gone, f.codec1); n != 0 {
		t.Fatalf("codec-1 already holds %d generations for a series that went", n)
	}
	if err := migrate.Run(f.dsn); err != nil {
		t.Fatalf("migrate forward: %v", err)
	}
	if n := f.scalar(t, gone, f.codec1); n != 1 {
		t.Errorf("codec-1 holds %d generations for its moved series, want 1", n)
	}
	if n := f.scalar(t, gone, f.codec2); n != 0 {
		t.Errorf("codec-2, whose series stayed, holds %d generations, want none", n)
	}
}
