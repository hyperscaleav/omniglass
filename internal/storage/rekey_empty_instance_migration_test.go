package storage_test

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/db"
	"github.com/hyperscaleav/omniglass/internal/migrate"
	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// ADR-2877 point 2 and the architect's backfill ruling (#2885): every
// observed series a component holds at an instance naming its endpoint moves
// to the empty instance with that endpoint in source, its history carried;
// a probe key keeps its endpoint instance. Alarms open on a moved series
// close with the reason "re-keyed by ADR-2877", their firings and streaks
// go, and closed alarms stay. These tests stand a database at the head,
// roll the rewrite back (its down is a no-op, so the rows planted after it
// are the rows a database held before it), plant, and migrate forward.

const rekeyEmptyInstanceVersion = "20261129014821"

const rekeyEmptyInstanceFile = "migrations/20261129014821_observed_values_move_to_the_empty_instance.sql"

// TestEndpointNamedSeriesMoveToTheEmptyInstance is the rewrite's round
// trip: an endpoint-named series reads back at the empty instance with its
// endpoint as its source, every row and sample still there; metric series
// the rewrite lands on one key fold onto one series with every sample, trend
// hour and block kept; a probe key and a row's own instance stay; the
// rule's open alarm on the old key closes with the reason and its firing
// and streak go, a closed alarm stays, a criterion naming the endpoint as
// the instance names it as the source; and a re-run changes nothing.
func TestEndpointNamedSeriesMoveToTheEmptyInstance(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("seed: %v", err)
	}
	all := scope.Set{All: true}
	comp, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "pdu-1"}, all, all, all, all, all)
	if err != nil {
		t.Fatalf("create component: %v", err)
	}
	rule, err := gw.CreateEventRule(ctx, "", storage.EventRuleSpec{FireEventType: "rule-fired", Name: "hot-snmp",
		SampleKey: "temperature", Fire: rules.Criteria{Expr: `instance == "snmp" && value > 50`}, Severity: "high"}, all)
	if err != nil {
		t.Fatalf("create rule: %v", err)
	}
	bindEverywhere(t, gw, "hot-snmp")
	if err := migrate.RollbackBelow(dsn, rekeyEmptyInstanceVersion); err != nil {
		t.Fatalf("roll back below the rewrite: %v", err)
	}
	conn := connectDSN(t, dsn)
	// Hours of today (UTC): the metric table is partitioned by time and a
	// fresh database holds partitions around now, so a pinned date stops
	// having one once the calendar passes it.
	today := time.Now().UTC().Truncate(24 * time.Hour)
	at := func(h int) time.Time { return today.Add(time.Duration(h) * time.Hour) }
	prop := func(key, instance, source, value string, ts time.Time) {
		t.Helper()
		mustExec(t, conn, `insert into property (ts, owner_kind, component_id, property_type_id, instance, value, provenance, source)
			values ($1, 'component', $2::uuid, (select id from property_type where name = $3), $4, to_jsonb($5::text), 'observed', $6)`,
			ts, comp.ID, key, instance, value, source)
	}
	prop("video-input", "snmp", "snmp", "hdmi1", at(1))
	prop("video-input", "snmp", "snmp", "hdmi2", at(2))
	prop("video-input", "http", "", "hdmi6", at(0))            // no observer named: the endpoint is it
	prop("video-input", "http", "room-cloud", "hdmi5", at(2))  // a push sender naming the endpoint: the sender stays its observer
	prop("video-input", "http", "webex-cloud", "hdmi3", at(3)) // another sender: a series of its own
	prop("video-input", "port-3", "snmp", "hdmi4", at(3))      // a value of the key: stays
	prop("endpoint-reachable", "snmp", "snmp", "up", at(1))    // a probe key: stays
	// series plants one metric_series row and n samples an hour apart.
	series := func(key, instance, source string, n int, first float64) int64 {
		t.Helper()
		var id int64
		if err := conn.QueryRow(ctx, `insert into metric_series (metric_type_id, owner_kind, component_id, instance, provenance, source)
			values ((select id from metric_type where name = $1), 'component', $2::uuid, $3, 'observed', $4) returning id`,
			key, comp.ID, instance, source).Scan(&id); err != nil {
			t.Fatalf("plant series: %v", err)
		}
		mustExec(t, conn, `insert into metric (series_id, ts, value) select $1, $2::timestamptz + g * interval '1 minute', $3 + g
			from generate_series(0, $4 - 1) g`, id, at(4), first, n)
		return id
	}
	moved := series("temperature", "snmp", "snmp", 3, 10)     // folds onto the series already at the key
	already := series("temperature", "", "snmp", 2, 100)      // a series already at the empty instance from snmp
	fromHTTP := series("temperature", "http", "http", 2, 200) // survives the fold below (the lower id)
	unnamed := series("temperature", "http", "", 1, 300)      // no observer named: takes the endpoint, folding onto fromHTTP
	pushed := series("temperature", "http", "webex-cloud", 1, 400)
	roomCloud := series("temperature", "http", "room-cloud", 1, 500)
	probe := series("tcp-connect-time", "snmp", "snmp", 2, 1)
	portFan := series("fan-speed", "intake", "snmp", 1, 1200)
	// Both folding series hold the same trend hour and the same day block.
	for _, s := range []struct {
		id         int64
		count, sum float64
		min, max   float64
	}{{moved, 3, 33, 10, 12}, {already, 2, 201, 100, 101}} {
		mustExec(t, conn, `insert into metric_trend (series_id, hour, count, min, max, sum, first, last)
			values ($1, $2, $3, $4, $5, $6, $4, $5)`, s.id, at(4), int(s.count), s.min, s.max, s.sum)
	}
	mustExec(t, conn, `insert into metric_block (series_id, span_start, span, n, offset_ms, value) values
		($1, $3, 'day', 2, '{0,120000}', '{10,12}'), ($2, $3, 'day', 1, '{60000}', '{100}')`, moved, already, at(0))
	// The http survivor's day is compacted into a block and the pushed
	// series folding onto it still holds that day as raw rows only: its
	// sample joins the survivor's block, since a read skips the raw rows of a
	// day a block covers.
	mustExec(t, conn, `insert into metric_block (series_id, span_start, span, n, offset_ms, value) values
		($1, $2, 'day', 2, '{14400000,14460000}', '{200,201}')`, fromHTTP, at(0))
	// The rule fired on snmp's temperature: its alarm, firing and streak on
	// the old key, and an alarm it raised and cleared on http.
	mustExec(t, conn, `insert into alarm (severity, message, component_id, dedup_key, raised_by_rule_id)
		values ('high', 'hot', $1::uuid, 'rule:' || $2 || ':snmp', $2::uuid)`, comp.ID, rule.ID)
	mustExec(t, conn, `insert into alarm (severity, message, component_id, dedup_key, raised_by_rule_id, raised_at, cleared_at)
		values ('high', 'hot', $1::uuid, 'rule:' || $2 || ':http', $2::uuid, $3, $4)`, comp.ID, rule.ID, at(1), at(2))
	mustExec(t, conn, `insert into event_rule_firing (rule_id, component_id, instance, since) values ($1::uuid, $2::uuid, 'snmp', $3)`, rule.ID, comp.ID, at(4))
	mustExec(t, conn, `insert into event_rule_state (rule_id, component_id, instance, pending, since) values ($1::uuid, $2::uuid, 'snmp', 'clear', $3)`, rule.ID, comp.ID, at(5))

	var samplesBefore int
	if err := conn.QueryRow(ctx, `select count(*) from metric`).Scan(&samplesBefore); err != nil {
		t.Fatal(err)
	}
	if err := migrate.Run(dsn); err != nil {
		t.Fatalf("migrate forward: %v", err)
	}

	// The property lane: each row in place, at its new key.
	if got, want := snapshotRows(t, conn, `select t.name || '[' || p.instance || ']@' || p.source || '=' || (p.value #>> '{}')
		from property p join property_type t on t.id = p.property_type_id
		where p.component_id = '`+comp.ID+`' and p.provenance = 'observed'`, true), []string{
		"endpoint-reachable[snmp]@snmp=up",
		"video-input[]@http=hdmi6",
		"video-input[]@room-cloud=hdmi5",
		"video-input[]@snmp=hdmi1",
		"video-input[]@snmp=hdmi2",
		"video-input[]@webex-cloud=hdmi3",
		"video-input[port-3]@snmp=hdmi4",
	}; !slices.Equal(sortedCopy(got), want) {
		t.Errorf("property rows after the rewrite:\n got %v\nwant %v", sortedCopy(got), want)
	}
	// The metric lane: every sample kept, the series folded by key.
	var samplesAfter int
	if err := conn.QueryRow(ctx, `select count(*) from metric`).Scan(&samplesAfter); err != nil {
		t.Fatal(err)
	}
	if samplesAfter != samplesBefore {
		t.Errorf("samples after the rewrite: %d, want the %d before it", samplesAfter, samplesBefore)
	}
	metricSeries := `select t.name || '[' || s.instance || ']@' || s.source || ' #' || s.id || ' n=' ||
			(select count(*) from metric m where m.series_id = s.id)
		from metric_series s join metric_type t on t.id = s.metric_type_id where s.owner_id = '` + comp.ID + `'`
	if got, want := snapshotRows(t, conn, metricSeries, true), []string{
		"fan-speed[intake]@snmp #" + itoa(portFan) + " n=1",
		"tcp-connect-time[snmp]@snmp #" + itoa(probe) + " n=2",
		"temperature[]@http #" + itoa(fromHTTP) + " n=3",
		"temperature[]@room-cloud #" + itoa(roomCloud) + " n=1",
		"temperature[]@snmp #" + itoa(already) + " n=5",
		"temperature[]@webex-cloud #" + itoa(pushed) + " n=1",
	}; !slices.Equal(sortedCopy(got), want) {
		t.Errorf("metric series after the rewrite:\n got %v\nwant %v", sortedCopy(got), want)
	}
	_ = unnamed
	// A sender's own name names no transport, so its series stays live (the
	// component has no endpoint here, so the endpoint-named sources are
	// retired): the instance's newest live reading is webex-cloud's.
	if got, err := gw.LatestProperty(ctx, "pdu-1", "video-input", ""); err != nil || got == nil || got.Source != "webex-cloud" || got.Value != "hdmi3" {
		t.Errorf("the empty instance's newest live reading after the rewrite: %+v (%v), want webex-cloud's hdmi3", got, err)
	}
	if got := snapshotRows(t, conn, `select b.n || ':' || array_to_string(b.offset_ms, ',') || ':' || array_to_string(b.value, ',')
		from metric_block b where b.series_id = `+itoa(fromHTTP), true); len(got) != 1 || got[0] != "3:14400000,14400000,14460000:200,300,201" {
		t.Errorf("the survivor's block after a raw-only series folded onto it: %v, want the folded sample in it", got)
	}
	var count int
	var mn, mx, sum float64
	if err := conn.QueryRow(ctx, `select count, min, max, sum from metric_trend where series_id = $1 and hour = $2`, already, at(4)).
		Scan(&count, &mn, &mx, &sum); err != nil || count != 5 || mn != 10 || mx != 101 || sum != 234 {
		t.Errorf("the folded trend hour: count %d min %v max %v sum %v (%v), want 5, 10, 101, 234", count, mn, mx, sum, err)
	}
	if got := snapshotRows(t, conn, `select b.n || ':' || array_to_string(b.offset_ms, ',') || ':' || array_to_string(b.value, ',')
		from metric_block b where b.series_id = `+itoa(already), true); len(got) != 1 || got[0] != "3:0,60000,120000:10,100,12" {
		t.Errorf("the folded day block: %v, want one block of 3 in offset order", got)
	}
	// The rule's state on the old key: rebuilt, not carried.
	if got := snapshotRows(t, conn, `select a.dedup_key || ' cleared=' || (a.cleared_at is not null) from alarm a where a.component_id = '`+comp.ID+`'`, true); !slices.Equal(sortedCopy(got), []string{
		"rule:" + rule.ID + ":http cleared=true", "rule:" + rule.ID + ":snmp cleared=true"}) {
		t.Errorf("alarms after the rewrite: %v, want both cleared", got)
	}
	var reasons int
	if err := conn.QueryRow(ctx, `select count(*) from audit_log l join alarm a on a.id::text = l.resource_id
		where l.resource = 'alarm' and l.verb = 'update' and l.actor_user_id is null and a.dedup_key like '%:snmp'
		  and l.new->>'Message' = 're-keyed by ADR-2877'`).Scan(&reasons); err != nil || reasons != 1 {
		t.Errorf("audit rows closing the snmp alarm with the reason: %d (%v), want 1", reasons, err)
	}
	var closedAt time.Time
	if err := conn.QueryRow(ctx, `select cleared_at from alarm where dedup_key like '%:http'`).Scan(&closedAt); err != nil || !closedAt.Equal(at(2)) {
		t.Errorf("the alarm closed before the rewrite: cleared at %v (%v), want it untouched at %v", closedAt, err, at(2))
	}
	var firings, streaks int
	if err := conn.QueryRow(ctx, `select (select count(*) from component_event_rule_firing where rule_id = $1::uuid),
		(select count(*) from component_event_rule_state where rule_id = $1::uuid)`, rule.ID).Scan(&firings, &streaks); err != nil || firings != 0 || streaks != 0 {
		t.Errorf("the rule's firings and streaks on the old key: %d and %d (%v), want none", firings, streaks, err)
	}
	var expr string
	var version int
	if err := conn.QueryRow(ctx, `select fire_criteria->>'expr', version from component_event_rule where id = $1::uuid`, rule.ID).Scan(&expr, &version); err != nil ||
		expr != `source == "snmp" && value > 50` || version != rule.Version+1 {
		t.Errorf("the rule's criterion: %q at version %d (%v), want it to name snmp as the source at version %d", expr, version, err, rule.Version+1)
	}

	// A re-run changes nothing.
	// The rewrite names the rule tables as they were, below the tier split (#3251).
	if err := migrate.RollbackBelow(dsn, ruleCatalogTierVersion); err != nil {
		t.Fatalf("roll back below the tier split: %v", err)
	}
	state := `select 'p' || p.id || p.instance || p.source from property p
		union all select 's' || s.id || s.instance || s.source from metric_series s
		union all select 'm' || m.series_id || '/' || count(*) from metric m group by m.series_id
		union all select 'a' || a.id || coalesce(a.cleared_at::text, '') from alarm a
		union all select 'l' || count(*) from audit_log
		union all select 'r' || r.id || r.version || r.fire_criteria::text from event_rule r
		union all select 't' || series_id || count || sum from metric_trend
		union all select 'b' || series_id || n from metric_block`
	before := sortedCopy(snapshotRows(t, conn, state, true))
	raw, err := db.FS.ReadFile(rekeyEmptyInstanceFile)
	if err != nil {
		t.Fatal(err)
	}
	up, _, _ := strings.Cut(string(raw), "-- migrate:down")
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, up); err != nil {
		t.Fatalf("re-run the rewrite: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if after := sortedCopy(snapshotRows(t, conn, state, true)); !slices.Equal(before, after) {
		t.Errorf("a re-run of the rewrite changed the rows:\nbefore %v\n after %v", before, after)
	}
}

// TestAnAlarmOpenAtTheRewriteIsRaisedAfreshOnTheNewKey: a rule's alarm open
// on an endpoint-named series when the rewrite runs closes with the
// reason, the component's health is recomputed at the next boot, and the
// rule raises a fresh alarm on the empty instance at the series' next
// sample.
func TestAnAlarmOpenAtTheRewriteIsRaisedAfreshOnTheNewKey(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("seed: %v", err)
	}
	all := scope.Set{All: true}
	comp, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "proj-1"}, all, all, all, all, all)
	if err != nil {
		t.Fatalf("create component: %v", err)
	}
	if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: "edge"}, all, all); err != nil {
		t.Fatalf("create outpost: %v", err)
	}
	conn := connectDSN(t, dsn)
	mustExec(t, conn, `insert into endpoint (name, transport, component, outpost_id, params) values
		('tcp', 'tcp', $1::uuid, (select user_id from outpost where name = 'edge'), '{"target":"10.0.0.1:23"}'::jsonb)`, comp.ID)
	rule, err := gw.CreateEventRule(ctx, "", storage.EventRuleSpec{FireEventType: "rule-fired", Name: "lamp-hot",
		SampleKey: "temperature", Fire: criteria("gt", 50), Severity: "high"}, all)
	if err != nil {
		t.Fatalf("create rule: %v", err)
	}
	bindEverywhere(t, gw, "lamp-hot")
	base := time.Now().UTC().Truncate(time.Second).Add(-10 * time.Minute)
	land := func(id, instance string, v float64, at time.Duration) {
		t.Helper()
		if _, err := gw.LandBatch(ctx, storage.IngestBatch{BatchID: id, Writer: storage.OutpostWriter(comp.ID, "tcp"),
			Metrics: []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: comp.ID, Key: "temperature",
				Instance: instance, Source: "tcp", Value: v, TS: base.Add(at)}}}); err != nil {
			t.Fatalf("land %s: %v", id, err)
		}
	}
	open := func() []storage.Alarm {
		t.Helper()
		got, err := gw.ListAlarms(ctx, "proj-1", storage.AlarmFilter{})
		if err != nil {
			t.Fatalf("list alarms: %v", err)
		}
		return got
	}
	// Before the rewrite the series is the endpoint's, and so is the alarm.
	land("old", "tcp", 60, 0)
	if got := open(); len(got) != 1 || got[0].DedupKey != "rule:"+rule.ID+":tcp" {
		t.Fatalf("before the rewrite: open alarms %+v, want one on the endpoint's key", got)
	}
	old := open()[0]
	if h, err := gw.ComponentHealth(ctx, comp.ID); err != nil || h == "healthy" {
		t.Fatalf("before the rewrite: health %q (%v), want the alarm's effect", h, err)
	}

	if err := migrate.RollbackBelow(dsn, rekeyEmptyInstanceVersion); err != nil {
		t.Fatalf("roll back below the rewrite: %v", err)
	}
	if err := migrate.Run(dsn); err != nil {
		t.Fatalf("migrate forward: %v", err)
	}
	if got := open(); len(got) != 0 {
		t.Fatalf("after the rewrite: open alarms %+v, want none", got)
	}
	timeline, err := gw.AlarmTimeline(ctx, comp.ID, old.ID, storage.RecipientView{})
	if err != nil {
		t.Fatalf("timeline: %v", err)
	}
	if last := timeline[len(timeline)-1]; last.What != "clear" || last.Message != "re-keyed by ADR-2877" || last.Rule != "lamp-hot" {
		t.Errorf("the closed alarm's last line: %+v, want its clear for lamp-hot with the reason", last)
	}
	// The next boot recomputes the health the closed alarm held.
	if _, err := gw.HealRekeyedHealth(ctx); err != nil {
		t.Fatalf("heal re-keyed health: %v", err)
	}
	var recorded string
	if err := conn.QueryRow(ctx, `select value #>> '{}' from property where component_id = $1::uuid
		and property_type_id = (select id from property_type where name = 'health') order by id desc limit 1`, comp.ID).Scan(&recorded); err != nil || recorded != "healthy" {
		t.Errorf("recorded health after the boot heal: %q (%v), want healthy", recorded, err)
	}
	// The series' next sample lands at the empty instance, and the rule
	// raises a fresh alarm on the new key.
	land("new", "", 61, time.Minute)
	got := open()
	if len(got) != 1 || got[0].DedupKey != "rule:"+rule.ID || got[0].ID == old.ID {
		t.Fatalf("after the next sample: open alarms %+v, want a fresh one on the empty instance's key", got)
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
