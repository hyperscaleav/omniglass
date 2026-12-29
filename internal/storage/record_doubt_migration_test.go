package storage_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/db"
	"github.com/hyperscaleav/omniglass/internal/migrate"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// The upgrade from 0.2.0 gave a metric series the record of the one link there
// was. These tests fill the schema of 0.2.0 as its server did, audit rows
// included, upgrade, and purge the link (#4186).

const (
	// after020 is the first migration 0.2.0 did not have.
	after020 = "20261211170000"
	// metricSeriesDoubtVersion is the migration under test.
	metricSeriesDoubtVersion = "20261229031935"
)

// install020 is an install on 0.2.0: a service, svc, and the things it reports on.
type install020 struct {
	t    *testing.T
	ctx  context.Context
	dsn  string
	conn *pgx.Conn
	gw   *storage.PG
	ids  map[string]string
	n    int
	// at is the time it is on 0.2.0: hours before the upgrade, a minute later at
	// each step, since a link's last report is stamped once in a while.
	at time.Time
}

// migrateBelow runs the migrations from from on, up to and without below.
func migrateBelow(t *testing.T, conn *pgx.Conn, from, below string) {
	t.Helper()
	entries, err := db.FS.ReadDir("migrations")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		version, _, _ := strings.Cut(e.Name(), "_")
		if version < from || version >= below {
			continue
		}
		raw, err := db.FS.ReadFile("migrations/" + e.Name())
		if err != nil {
			t.Fatal(err)
		}
		up, _, _ := strings.Cut(string(raw), "-- migrate:down")
		// The first line is dbmate's own.
		_, sql, _ := strings.Cut(up, "\n")
		mustExec(t, conn, sql)
		mustExec(t, conn, `insert into schema_migrations (version) values ($1)`, version)
	}
}

func newInstall020(t *testing.T, components ...string) *install020 {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	dsn := storagetest.NewDSN(t)
	r := &install020{t: t, ctx: context.Background(), dsn: dsn, ids: map[string]string{}, at: time.Now().Add(-5 * time.Hour).Truncate(time.Millisecond)}
	r.must(migrate.RollbackBelow(dsn, after020))
	r.conn = connectDSN(t, dsn)
	// The log starts with the install's first person, before any component.
	r.exec(`insert into audit_log (ts, verb, resource) values ($1, 'create', 'user')`, r.now())
	r.exec(`insert into property_type (name, official, data_type) values ('t-id', false, 'string'), ('listed-by-service', true, 'string')`)
	r.exec(`insert into metric_type (name, official, data_type) values ('t-temp', false, 'float')`)
	r.exec(`insert into location_type (name) values ('t-place')`)
	r.exec(`with t as (insert into component_type (name) values ('t-type') returning id)
		insert into product (name, kind, component_type_id) select 't-product', 'device', id from t`)
	for _, c := range append([]string{"svc"}, components...) {
		r.component(c, c)
	}
	return r
}

func (r *install020) now() time.Time {
	r.at = r.at.Add(time.Minute)
	return r.at
}

func (r *install020) must(err error) {
	r.t.Helper()
	if err != nil {
		r.t.Fatal(err)
	}
}

func (r *install020) exec(sql string, args ...any) {
	r.t.Helper()
	if _, err := r.conn.Exec(r.ctx, sql, args...); err != nil {
		r.t.Fatalf("%v\n%s", err, sql)
	}
}

func (r *install020) text(sql string, args ...any) string {
	r.t.Helper()
	var s string
	if err := r.conn.QueryRow(r.ctx, sql, args...).Scan(&s); err != nil {
		r.t.Fatalf("%v\n%s", err, sql)
	}
	return s
}

// component makes a component the test calls as, named name.
func (r *install020) component(as, name string) {
	r.t.Helper()
	r.n++
	// Names are unique in a place, so each has a place of its own.
	r.ids[as] = r.text(`with l as (insert into location (name, location_type) values ('place-' || $2::int, (select id from location_type where name = 't-place')) returning id)
		insert into component (name, location_id, product_id, created_at) select $1::text, l.id, p.id, $3 from l, product p where p.name = 't-product' returning id::text`, name, r.n, r.now())
}

// audit writes the row 0.2.0 wrote with a binding: both ends by name.
func (r *install020) audit(verb, id, record, was, is string) {
	r.t.Helper()
	image := func(on string) string {
		if on == "" {
			return "null"
		}
		return fmt.Sprintf(`(select jsonb_build_object('conduit', (select name from component where id = '%s'), 'key', 't-id', 'value', '%s', 'owner_kind', 'component', 'owner', name) from component where id = '%s')`,
			r.ids["svc"], record, r.ids[on])
	}
	r.exec(`insert into audit_log (ts, verb, resource, resource_id, old, new) values ($3, $1, 'identity_binding', $2, `+image(was)+`, `+image(is)+`)`, verb, id, r.now())
}

func (r *install020) binding(record string) string {
	r.t.Helper()
	return r.text(`select id::text from identity_binding where value = $1`, record)
}

func (r *install020) bind(record, on string) {
	r.t.Helper()
	r.exec(`insert into identity_binding (conduit_id, property_type_id, value, owner_kind, component_id, created_at)
		select $1, id, $2, 'component', $3, $4 from property_type where name = 't-id'`, r.ids["svc"], record, r.ids[on], r.now())
	r.audit("create", r.binding(record), record, "", on)
}

func (r *install020) unbind(record, from string) {
	r.t.Helper()
	r.audit("delete", r.binding(record), record, from, "")
	r.exec(`delete from identity_binding where value = $1`, record)
}

func (r *install020) point(record, from, to string) {
	r.t.Helper()
	r.exec(`update identity_binding set component_id = $2 where value = $1`, record, r.ids[to])
	r.audit("update", r.binding(record), record, from, to)
}

func (r *install020) rename(as, to string) {
	r.t.Helper()
	r.exec(`insert into audit_log (ts, verb, resource, resource_id, old, new)
		select $3, 'rename', 'component', id::text, jsonb_build_object('Name', name), jsonb_build_object('Name', $2::text) from component where id = $1`, r.ids[as], to, r.now())
	r.exec(`update component set name = $2 where id = $1`, r.ids[as], to)
}

// reads lands readings as 0.2.0 stored them: on the component, with the service
// they came through and nothing of the record.
func (r *install020) reads(on string, values ...float64) {
	r.t.Helper()
	r.exec(`insert into metric_series (metric_type_id, owner_kind, component_id, instance, provenance, source, source_conduit_id)
		select id, 'component', $1, '', 'observed', 'svc/push', $2 from metric_type where name = 't-temp' on conflict do nothing`, r.ids[on], r.ids["svc"])
	for _, v := range values {
		r.exec(`insert into metric (series_id, ts, value) select id, $3, $2 from metric_series where component_id = $1`, r.ids[on], v, r.now())
	}
}

// to030 upgrades to 0.3.0, and runs every migration since but the one under test.
func (r *install020) to030() {
	r.t.Helper()
	migrateBelow(r.t, r.conn, after020, metricSeriesDoubtVersion)
	// The store and the boot seed here are this release's, so they need the
	// tables of the migrations after the one under test. Only that one waits.
	migrateBelow(r.t, r.conn, metricSeriesDoubtVersion+"0", "3")
	r.open()
}

// upgrade runs what is left to run and opens the server's store.
func (r *install020) upgrade() {
	r.t.Helper()
	r.must(migrate.Run(r.dsn))
	r.open()
}

func (r *install020) open() {
	r.t.Helper()
	if r.gw != nil {
		return
	}
	gw, err := storage.NewPG(r.ctx, r.dsn)
	r.must(err)
	r.t.Cleanup(gw.Close)
	r.gw = gw
}

// reports lands a reading of a record as this release does.
func (r *install020) reports(record string, value float64) {
	r.t.Helper()
	id, key := r.ids["svc"], storage.IdentityKey{Key: "t-id", Value: record}
	res, err := r.gw.ResolveRecordOwners(r.ctx, map[string][]storage.IdentityKey{id: {key}})
	r.must(err)
	o := res[id].Owners[key]
	r.n++
	_, err = r.gw.LandBatch(r.ctx, storage.IngestBatch{BatchID: fmt.Sprintf("b-%d", r.n), Writer: storage.PushWriter(), Fanned: &storage.FannedRows{
		Writer: storage.FanoutWriter(id), Relationships: []string{o.RelationshipID},
		Metrics: []storage.MetricSampleWrite{{OwnerKind: o.Kind, OwnerID: o.ID, Key: "t-temp", Value: value, Source: "svc/push", TS: time.Now(), Record: recordOf(res[id], key)}}}})
	r.must(err)
}

// purge ends the record's link and purges it, as a person does.
func (r *install020) purge(record string) {
	r.t.Helper()
	id := r.text(`select id::text from manages_relationship where value = $1`, record)
	r.must(r.gw.EndRelationship(r.ctx, "", id, allRelScopes()))
	r.must(r.gw.PurgeRelationship(r.ctx, "", id, allRelScopes()))
	storage.ExportWaitRecordValues(r.gw)
}

func (r *install020) wantShows(when, on string, want ...float64) {
	r.t.Helper()
	ms, err := r.gw.ListMetricSeries(r.ctx, "component", r.ids[on], "t-temp", 0, 100)
	r.must(err)
	var got []float64
	for _, m := range ms {
		got = append(got, m.Value)
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		r.t.Errorf("%s: %s shows %v, want %v", when, on, got, want)
	}
}

func (r *install020) wantReported(record string, want bool) {
	r.t.Helper()
	l, err := r.gw.ListRelationships(r.ctx, storage.RelationshipFilter{}, allRelScopes())
	r.must(err)
	for _, x := range l.Relationships {
		if x.Value == record {
			if got := x.LastReportedAt != nil; got != want {
				r.t.Errorf("%s says it last reported at %v, want a time: %v", record, x.LastReportedAt, want)
			}
			return
		}
	}
	r.t.Errorf("no link of %s", record)
}

// Each is what 0.2.0 was left with: what the component's one record is now, and
// what stays when that record's link is purged after the upgrade.
var doubtCases = []struct {
	name string
	fill func(r *install020)
	// purged is the record whose link goes, stays what box still shows.
	purged string
	stays  []float64
	// claims is whether that link still says when its record last reported.
	claims bool
}{
	{"a binding deleted", func(r *install020) {
		r.bind("OLD", "box")
		r.reads("box", 21, 22)
		r.unbind("OLD", "box")
		r.bind("WRONG", "box")
	}, "WRONG", []float64{21, 22}, false},
	{"a binding pointed at another component", func(r *install020) {
		r.bind("OLD", "box")
		r.reads("box", 21, 22)
		r.point("OLD", "box", "other")
		r.bind("WRONG", "box")
	}, "WRONG", []float64{21, 22}, false},
	{"two IDs that both reported", func(r *install020) {
		r.bind("OLD", "box")
		r.reads("box", 21)
		r.unbind("OLD", "box")
		r.bind("NEW", "box")
		r.reads("box", 22)
	}, "NEW", []float64{21, 22}, false},
	{"two links still live", func(r *install020) {
		r.bind("OLD", "box")
		r.bind("NEW", "box")
		r.reads("box", 21, 22)
	}, "NEW", []float64{21, 22}, false},
	{"only ever one binding", func(r *install020) {
		r.bind("ONE", "box")
		r.reads("box", 21, 22)
		// Another of the service's, on something else, says nothing of this one.
		r.bind("OTHER", "other")
		r.unbind("OTHER", "other")
	}, "ONE", nil, true},
	{"the same record bound again", func(r *install020) {
		r.bind("ONE", "box")
		r.reads("box", 21)
		r.unbind("ONE", "box")
		r.bind("ONE", "box")
		r.reads("box", 22)
	}, "ONE", nil, true},
	{"both renamed since", func(r *install020) {
		r.bind("OLD", "box")
		r.reads("box", 21, 22)
		r.unbind("OLD", "box")
		r.rename("box", "box-2")
		r.rename("svc", "svc-2")
		r.bind("WRONG", "box")
	}, "WRONG", []float64{21, 22}, false},
	{"no audit row of the binding", func(r *install020) {
		r.bind("OLD", "box")
		r.reads("box", 21, 22)
		r.unbind("OLD", "box")
		r.bind("WRONG", "box")
		r.exec(`delete from audit_log where resource = 'identity_binding'`)
	}, "WRONG", []float64{21, 22}, false},
	{"an audit log cut short", func(r *install020) {
		r.bind("OLD", "box")
		r.reads("box", 21, 22)
		r.unbind("OLD", "box")
		r.exec(`delete from audit_log`)
		r.bind("WRONG", "box")
	}, "WRONG", []float64{21, 22}, false},
}

func TestAPurgeAfterTheUpgradeKeepsWhatAnOlderRecordReported(t *testing.T) {
	t.Parallel()
	for _, c := range doubtCases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r := newInstall020(t, "box", "other")
			c.fill(r)
			r.upgrade()
			r.wantShows("after the upgrade", "box", 21, 22)
			r.wantReported(c.purged, c.claims)
			// What it reports next names it, beside what stood, and is current.
			r.reports(c.purged, 30)
			r.wantReported(c.purged, true)
			r.wantShows("after the next report", "box", 21, 22, 30)
			r.purge(c.purged)
			r.wantShows("after "+c.purged+" was purged", "box", c.stays...)
		})
	}
}

// The same on an install that took 0.3.0 first, where the record has reported
// since. Its readings since went into the series that holds the older ones, and
// cannot be told from them, so they stay too.
func TestAPurgeKeepsAnOlderRecordsReadingsOnAnInstallAlreadyOn030(t *testing.T) {
	t.Parallel()
	for _, c := range doubtCases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r := newInstall020(t, "box", "other")
			c.fill(r)
			r.to030()
			r.wantReported(c.purged, true)
			r.reports(c.purged, 30)
			r.upgrade()
			r.wantShows("after the upgrade", "box", 21, 22, 30)
			// It has reported since, so the time is its own.
			r.wantReported(c.purged, true)
			r.reports(c.purged, 31)
			r.purge(c.purged)
			stays := c.stays
			if stays != nil && c.name != "two links still live" {
				stays = append(slices.Clone(stays), 30)
			}
			r.wantShows("after "+c.purged+" was purged", "box", stays...)
		})
	}
}

// An unearned time goes on an install already on 0.3.0 as well, while the record
// has not reported.
func TestALinkClaimsNoTimeOfAnotherRecordOnAnInstallAlreadyOn030(t *testing.T) {
	t.Parallel()
	for _, c := range doubtCases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r := newInstall020(t, "box", "other")
			c.fill(r)
			r.to030()
			r.upgrade()
			r.wantReported(c.purged, c.claims)
		})
	}
}

// A link made on 0.3.0 names its record's series for certain. An older binding of
// the same component takes nothing from it: a purge of it goes on as before.
func TestALinkMadeOn030KeepsItsRecord(t *testing.T) {
	t.Parallel()
	r := newInstall020(t, "box")
	r.bind("OLD", "box")
	r.reads("box", 21, 22)
	r.unbind("OLD", "box")
	r.bind("WRONG", "box")
	r.to030()
	r.must(r.gw.EndRelationship(r.ctx, "", r.text(`select id::text from manages_relationship where value = 'WRONG'`), allRelScopes()))
	_, err := r.gw.CreateRelationship(r.ctx, "", storage.RelationshipSpec{Type: "manages", Upstream: "svc", DownstreamKind: "component",
		Downstream: "box", Key: "t-id", Value: "RIGHT"}, allRelScopes())
	r.must(err)
	r.reports("RIGHT", 30)
	r.upgrade()
	r.wantReported("RIGHT", true)
	r.wantShows("after the upgrade", "box", 21, 22, 30)
	r.purge("RIGHT")
	r.wantShows("after RIGHT was purged", "box", 21, 22)
}

// Two components in different places may share a name, and the log names an old
// binding's by its name alone. Either may be the one it was on, so both keep
// their readings. One the service never had two on is left as it was.
func TestAnOldBindingOfASharedNameLeavesBothInDoubt(t *testing.T) {
	t.Parallel()
	r := newInstall020(t, "sure")
	r.component("a", "display")
	r.component("b", "display")
	r.bind("OLD", "a")
	r.reads("a", 21)
	r.unbind("OLD", "a")
	for _, c := range []string{"a", "b", "sure"} {
		r.bind("NOW-"+c, c)
	}
	r.reads("b", 22)
	r.reads("sure", 23)
	r.upgrade()
	for _, c := range []string{"a", "b", "sure"} {
		r.purge("NOW-" + c)
	}
	r.wantShows("after the purges", "a", 21)
	r.wantShows("after the purges", "b", 22)
	r.wantShows("after the purges", "sure")
}

// The migration moves no reading and changes none, and run again it changes
// nothing.
func TestTakingADoubtfulRecordOffASeriesMovesNoReading(t *testing.T) {
	t.Parallel()
	r := newInstall020(t, "box", "other")
	doubtCases[0].fill(r)
	r.to030()
	stored := func() string {
		return r.text(`select string_agg(concat_ws(' ', m.id, m.series_id, m.ts, m.value, s.owner_id, s.source, s.upstream_component_id), ',' order by m.id)
			from metric m join metric_series s on s.id = m.series_id`)
	}
	before := stored()
	r.upgrade()
	raw, err := db.FS.ReadFile("migrations/" + metricSeriesDoubtFile)
	r.must(err)
	up, _, _ := strings.Cut(string(raw), "-- migrate:down")
	r.exec(up)
	if after := stored(); after != before {
		t.Errorf("the readings changed:\n%s\nwas\n%s", after, before)
	}
	r.must(migrate.RollbackBelow(r.dsn, metricSeriesDoubtVersion))
	r.must(migrate.Run(r.dsn))
	if after := stored(); after != before {
		t.Errorf("the readings changed down and up again:\n%s\nwas\n%s", after, before)
	}
}

// says is what the component says at the moment: its current reading and mode,
// and how many alarms are open and were ever opened on it.
func (r *install020) says(on string) string {
	r.t.Helper()
	storage.ExportWaitRecordValues(r.gw)
	r.must(r.gw.EventTick(r.ctx))
	ms, err := r.gw.EffectiveMetrics(r.ctx, "component", r.ids[on], all)
	r.must(err)
	reading, mode := "nothing", "nothing"
	for _, m := range ms {
		if m.MetricTypeName == "t-temp" && m.Value != nil {
			reading = string(m.Value)
		}
	}
	if p, err := r.gw.LatestProperty(r.ctx, on, "t-mode", ""); err != nil {
		r.t.Fatal(err)
	} else if p != nil {
		mode = p.Value
	}
	return fmt.Sprintf("%s, %s, %s", reading, mode, r.text(`select count(*) filter (where cleared_at is null) || ' of ' || count(*) || ' alarms' from alarm where component_id = $1`, r.ids[on]))
}

// mode lands a property as 0.2.0 stored it.
func (r *install020) mode(on, value string) {
	r.t.Helper()
	r.exec(`insert into property_type (name, official, data_type) values ('t-mode', false, 'string') on conflict do nothing`)
	r.exec(`insert into property (owner_kind, component_id, property_type_id, value, provenance, source, source_conduit_id, ts)
		select 'component', $1, id, to_jsonb($4::text), 'observed', 'svc/push', $2, $3 from property_type where name = 't-mode'`, r.ids[on], r.ids["svc"], r.now(), value)
}

// hotRule has an alarm open on a reading over 30 on the component.
func (r *install020) hotRule(on string) {
	r.t.Helper()
	r.must(seed.Run(r.ctx, r.gw))
	_, err := r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: "hot", SampleKey: "t-temp", Fire: exprCriteria(`value > 30`), Severity: "warning", FireEventType: "rule-fired"}, all)
	r.must(err)
	bindComponents(r.t, r.gw, "hot", on)
}

func (r *install020) wantSays(when, on, want string) {
	r.t.Helper()
	if got := r.says(on); got != want {
		r.t.Errorf("%s: %s says %q, want %q", when, on, got, want)
	}
}

// replaced is a component whose record was replaced on 0.2.0: OLD reported 40,
// and a mode, and NEW took its place and reported nothing.
func replaced(t *testing.T) *install020 {
	r := newInstall020(t, "box")
	r.bind("OLD", "box")
	r.reads("box", 40)
	r.mode("box", "old")
	r.unbind("OLD", "box")
	r.bind("NEW", "box")
	return r
}

// Putting a wrong link right after the upgrade: a record that has reported
// nothing is linked in its place. What an older record said is history. It does
// not come back as the current reading, and opens no alarm.
func TestLinkingARecordThatSaidNothingBringsNoOldReadingBack(t *testing.T) {
	t.Parallel()
	for _, purge := range []bool{false, true} {
		t.Run(map[bool]string{false: "ended", true: "purged"}[purge], func(t *testing.T) {
			t.Parallel()
			r := replaced(t)
			r.upgrade()
			r.hotRule("box")
			r.reports("NEW", 20)
			r.wantSays("after NEW reported", "box", "20, nothing, 0 of 0 alarms")
			stays := []float64{20, 40}
			if purge {
				r.purge("NEW")
				stays = []float64{40}
			} else {
				r.must(r.gw.EndRelationship(r.ctx, "", r.text(`select id::text from manages_relationship where value = 'NEW'`), allRelScopes()))
			}
			_, err := r.gw.CreateRelationship(r.ctx, "", storage.RelationshipSpec{Type: "manages", Upstream: "svc", DownstreamKind: "component",
				Downstream: "box", Key: "t-id", Value: "THIRD"}, allRelScopes())
			r.must(err)
			r.wantSays("after THIRD was linked", "box", "nothing, nothing, 0 of 0 alarms")
			r.wantShows("after THIRD was linked", "box", stays...)
			r.reports("THIRD", 50)
			r.wantSays("after THIRD reported", "box", "50, nothing, 1 of 1 alarms")
		})
	}
}

// An alarm open at the upgrade on a reading from before its link closes: the
// reading is not the current one any more. The next report decides afresh.
func TestAnAlarmOnAReadingOlderThanItsLinkClosesAtTheUpgrade(t *testing.T) {
	t.Parallel()
	r := replaced(t)
	r.to030()
	r.hotRule("box")
	r.wantSays("on 0.3.0", "box", "40, nothing, 1 of 1 alarms")
	r.upgrade()
	// As the server does once it is up.
	r.must(r.gw.SettleRecordValues(r.ctx))
	r.wantSays("after the upgrade", "box", "nothing, nothing, 0 of 1 alarms")
	r.wantShows("after the upgrade", "box", 40)
	r.reports("NEW", 45)
	r.wantSays("after NEW reported", "box", "45, nothing, 1 of 2 alarms")
}

// A reading that came after its link counts though it names no record, and its
// alarm stays open over the upgrade.
func TestAReadingFromAfterItsLinkCounts(t *testing.T) {
	t.Parallel()
	r := newInstall020(t, "box")
	r.bind("OLD", "box")
	r.bind("NEW", "box")
	r.reads("box", 40)
	r.mode("box", "on")
	r.to030()
	r.hotRule("box")
	r.wantSays("on 0.3.0", "box", "40, on, 1 of 1 alarms")
	r.upgrade()
	r.must(r.gw.SettleRecordValues(r.ctx))
	r.wantSays("after the upgrade", "box", "40, on, 1 of 1 alarms")
	// The link it may have come through is still there.
	r.purge("NEW")
	r.wantSays("after NEW was purged", "box", "40, on, 1 of 1 alarms")
}

// The same where the old link was deleted on 0.2.0 and the new one made on
// 0.3.0: the link was never a 0.2.0 one, and the alarm on the older reading
// closes at the upgrade all the same.
func TestAnAlarmHeldThroughALinkMadeOn030ClosesAtTheUpgrade(t *testing.T) {
	t.Parallel()
	r := newInstall020(t, "box")
	r.bind("OLD", "box")
	r.reads("box", 40)
	r.unbind("OLD", "box")
	r.to030()
	_, err := r.gw.CreateRelationship(r.ctx, "", storage.RelationshipSpec{Type: "manages", Upstream: "svc", DownstreamKind: "component",
		Downstream: "box", Key: "t-id", Value: "NEW"}, allRelScopes())
	r.must(err)
	// 0.3.0 did not ask when the link was made. An old one stands in for that.
	r.exec(`update manages_relationship set created_at = now() - interval '1 year'`)
	r.hotRule("box")
	r.wantSays("on 0.3.0", "box", "40, nothing, 1 of 1 alarms")
	r.exec(`update manages_relationship set created_at = now()`)
	r.upgrade()
	r.must(r.gw.SettleRecordValues(r.ctx))
	r.wantSays("after the upgrade", "box", "nothing, nothing, 0 of 1 alarms")
}
