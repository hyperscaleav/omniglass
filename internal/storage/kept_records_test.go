package storage_test

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// agingRig is a service, meetings-cloud, with records no relationship names,
// whose reports can be made to lie days in the past.
type agingRig struct {
	*recordRig
	n int
}

func newAgingRig(t *testing.T) *agingRig {
	t.Helper()
	r := &agingRig{recordRig: newRecordRig(t)}
	// Every hour reads as closed, so the metric lane's prune holds nothing back.
	if err := r.gw.SetMetricTrendMark(r.ctx, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	return r
}

// reports lands one report of a record no relationship names, as the bus lands
// it: a metric, a property and a log line under the record, and the record on
// the unmatched list. part, when set, is the part of the record they are about.
func (r *agingRig) reports(t *testing.T, record, part string, hours float64, power string) {
	t.Helper()
	r.n++
	now := time.Now().UTC()
	at, kept := r.rec(t, record), &storage.KeptRecord{}
	if part != "" {
		at += "/" + part
	}
	res, err := r.gw.LandBatch(r.ctx, storage.IngestBatch{BatchID: fmt.Sprintf("kept-%d", r.n), Writer: storage.PushWriter(),
		Metrics:    []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: r.service, Key: "light-source-hours", Instance: at, Value: hours, Source: "feed", TS: now, Record: kept}},
		Properties: []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: r.service, Key: "power-state", Instance: at, Value: power, Source: "feed", TS: now, Record: kept}},
		LogLines:   []storage.LogLineWrite{{OwnerKind: "component", OwnerID: r.service, Instance: at, Source: "syslog", Message: "about " + record, TS: now, Record: kept}},
		Unmatched:  []storage.UnmatchedRecordWrite{{ManagedByID: r.service, Key: "ucc-room-id", Value: record, Count: 1, FirstAt: now, LastAt: now}},
	})
	if err != nil || !res.Landed || len(res.Refused) != 0 {
		t.Fatalf("land a report of %s: %+v, %v", record, res, err)
	}
}

// ago puts everything the service holds days further into the past, as if that
// long had gone by since.
func (r *agingRig) ago(t *testing.T, days int) {
	t.Helper()
	for back := range days + 60 {
		if err := r.gw.MakeMetricDays(r.ctx, time.Now().UTC().AddDate(0, 0, -back)); err != nil {
			t.Fatal(err)
		}
	}
	by := fmt.Sprintf(`- interval '%d days'`, days)
	for _, q := range []string{
		`update metric set ts = ts ` + by + ` where series_id in (select id from metric_series where owner_id = $1::uuid)`,
		`update property set ts = ts ` + by + ` where component_id = $1::uuid`,
		`update property_observed set observed_at = observed_at ` + by + ` where owner_id = $1::uuid`,
		`update log_line set ts = ts ` + by + `, received_at = received_at ` + by + ` where component_id = $1::uuid`,
		`update event set ts = ts ` + by + ` where component_id = $1::uuid`,
		`update unmatched_record set last_heard_at = last_heard_at ` + by + `, first_heard_at = first_heard_at ` + by + ` where upstream_component_id = $1::uuid`,
		`update service_record set heard_at = heard_at ` + by + ` where service_id = $1::uuid`,
		`update kept_record set heard_at = heard_at ` + by + ` where service_id = $1::uuid`,
	} {
		r.exec(t, q, r.service)
	}
}

// pass is a retention pass's lanes over what the service holds, as the server
// runs them: 14 days of metrics and log lines, 90 of properties.
func (r *agingRig) pass(t *testing.T) {
	t.Helper()
	back := func(days int) time.Time { return time.Now().UTC().AddDate(0, 0, -days) }
	if _, err := r.gw.DropMetricPartitions(r.ctx, back(14)); err != nil {
		t.Fatal(err)
	}
	if _, err := r.gw.PruneSamples(r.ctx, "metric", back(14), 1000); err != nil {
		t.Fatal(err)
	}
	if _, err := r.gw.PruneSamples(r.ctx, "property", back(90), 1000); err != nil {
		t.Fatal(err)
	}
	if _, err := r.gw.PruneLogs(r.ctx, "log_line", "info", back(14), 1000); err != nil {
		t.Fatal(err)
	}
	r.prune(t, 1000)
}

func (r *agingRig) prune(t *testing.T, limit int) int64 {
	t.Helper()
	n, err := r.gw.PruneKeptRecords(r.ctx, 14, 90, limit)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// holds is what the service holds under a record: its series, their trend
// hours and blocks, its properties, their stamps and hours in state, its log
// lines, its events, and its note, by table.
func (r *agingRig) holds(t *testing.T, record string) map[string]int {
	t.Helper()
	at := r.rec(t, record)
	out := map[string]int{}
	for table, q := range map[string]string{
		"metric_series":        `select id::text from metric_series where owner_id = $1::uuid and (instance = $2 or starts_with(instance, $2 || '/'))`,
		"metric_trend":         `select x.hour::text from metric_trend x join metric_series s on s.id = x.series_id where s.owner_id = $1::uuid and (s.instance = $2 or starts_with(s.instance, $2 || '/'))`,
		"metric_block":         `select x.span from metric_block x join metric_series s on s.id = x.series_id where s.owner_id = $1::uuid and (s.instance = $2 or starts_with(s.instance, $2 || '/'))`,
		"property":             `select id::text from property where component_id = $1::uuid and (instance = $2 or starts_with(instance, $2 || '/'))`,
		"property_observed":    `select observer from property_observed where owner_id = $1::uuid and (instance = $2 or starts_with(instance, $2 || '/'))`,
		"property_state_trend": `select hour::text from property_state_trend where owner_id = $1::uuid and (instance = $2 or starts_with(instance, $2 || '/'))`,
		"log_line":             `select id::text from log_line where component_id = $1::uuid and (instance = $2 or starts_with(instance, $2 || '/'))`,
		"event":                `select id::text from event where component_id = $1::uuid and (instance = $2 or starts_with(instance, $2 || '/'))`,
		"kept_record":          `select value from kept_record where service_id = $1::uuid and key_id::text || ':' || value = $2`,
	} {
		if n := len(r.rows(t, q, r.service, at)); n > 0 {
			out[table] = n
		}
	}
	return out
}

func (r *agingRig) goes(t *testing.T, record, why string) {
	t.Helper()
	if got := r.holds(t, record); len(got) != 0 {
		t.Errorf("%s: %s still holds %v, want nothing", why, record, got)
	}
}

func (r *agingRig) stays(t *testing.T, record, why string) {
	t.Helper()
	got := r.holds(t, record)
	for _, table := range []string{"metric_series", "property", "property_observed", "kept_record"} {
		if got[table] == 0 {
			t.Errorf("%s: %s holds %v, want its %s kept", why, record, got, table)
		}
	}
}

// A service that names its records by ids that change (a meeting's) reports
// each for a while and never again. Each record's values go once their windows
// have passed, through the lanes that take them, the last ones too, with all
// that was worked out from them, and then its note does.
func TestARecordNeverLinkedAndNoLongerReportedAgesOutWhole(t *testing.T) {
	t.Parallel()
	r := newAgingRig(t)
	r.reports(t, "meeting-1", "", 5, "on")
	r.reports(t, "meeting-1", "mic-1", 6, "on")
	r.ago(t, 100)
	// What the compactions worked out from them while they were there.
	r.exec(t, `insert into metric_trend (series_id, hour, count, min, max, sum, first, last)
		select s.id, date_trunc('hour', now()) - h * interval '1 hour', 1, 5, 5, 5, 5, 5 from metric_series s, generate_series(1, 30) h where s.owner_id = $1::uuid`, r.service)
	r.exec(t, `insert into metric_block (series_id, span_start, span, n, offset_ms, value)
		select id, date_trunc('day', now()) - interval '100 days', 'day', 1, '{0}', '{5}' from metric_series where owner_id = $1::uuid`, r.service)
	r.exec(t, `insert into property_state_trend (component_id, property_type_id, instance, hour, value, value_hash, seconds, held_at_end)
		select component_id, property_type_id, instance, date_trunc('hour', ts) + h * interval '1 hour', 'on', '\x01', 3600, true
		from property, generate_series(1, 30) h where component_id = $1::uuid`, r.service)
	r.reports(t, "meeting-2", "", 5, "on")
	r.pass(t)
	r.goes(t, "meeting-1", "not reported for 100 days")
	r.stays(t, "meeting-2", "reported now")
	for _, q := range []string{
		`select instance from property_state_trend_end where owner_id = $1::uuid`,
		`select instance from property_state_trend_dirty where owner_id = $1::uuid and instance = $2`,
		`select value from unmatched_record where upstream_component_id = $1::uuid and value = 'meeting-1'`,
	} {
		args := []any{r.service}
		if slices.Contains([]byte(q), '2') {
			args = append(args, r.rec(t, "meeting-1"))
		}
		if got := r.rows(t, q, args...); len(got) != 0 {
			t.Errorf("%s leaves %v, want nothing", q, got)
		}
	}
	own, err := r.gw.ListComponentLogs(r.ctx, "meetings-cloud", storage.Trailing(time.Hour), 10, storage.LogFilter{})
	if err != nil || len(own) != 0 {
		t.Errorf("the service's own Logs show %+v (%v), want none", own, err)
	}
}

// A property writes a row only when it changes, so one that is steady for a
// year has one old row however often it is reported. It is reported, so it stays.
func TestASteadyValueStaysWhileItsRecordIsReported(t *testing.T) {
	t.Parallel()
	r := newAgingRig(t)
	r.reports(t, "room-a", "", 5, "on")
	r.ago(t, 200)
	r.reports(t, "room-a", "", 5, "on")
	if n := len(r.rows(t, `select id::text from property where component_id = $1::uuid and instance = $2`, r.service, r.rec(t, "room-a"))); n != 1 {
		t.Fatalf("the steady value has %d rows, want the one from 200 days ago", n)
	}
	r.pass(t)
	r.stays(t, "room-a", "its value unchanged for 200 days, reported now")
	// Past the metric window, inside the property's: reported 30 days ago.
	r.ago(t, 30)
	r.pass(t)
	got := r.holds(t, "room-a")
	if got["property"] == 0 || got["kept_record"] == 0 || got["metric_series"] != 0 {
		t.Errorf("30 days after its last report it holds %v, want its property and note kept and its metric gone", got)
	}
	r.ago(t, 50)
	r.pass(t)
	if got := r.holds(t, "room-a"); got["property"] == 0 {
		t.Errorf("80 days after its last report it holds %v, want its property kept", got)
	}
	r.ago(t, 20)
	r.pass(t)
	r.goes(t, "room-a", "100 days after its last report")
}

// The last report is the last of any kind. A record whose property was last
// said long ago is still reported while its metric is, and the pass remembers
// that report after the metric's own samples have gone.
func TestARecordsLastReportIsOfAnyKind(t *testing.T) {
	t.Parallel()
	r := newAgingRig(t)
	r.reports(t, "room-a", "", 5, "on")
	r.ago(t, 80)
	r.exec(t, `delete from unmatched_record`)
	if err := r.gw.InsertMetricSamples(r.ctx, storage.PushWriter(), []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: r.service,
		Key: "light-source-hours", Instance: r.rec(t, "room-a"), Value: 6, Source: "feed", TS: time.Now(), Record: &storage.KeptRecord{}}}); err != nil {
		t.Fatal(err)
	}
	r.ago(t, 2)
	r.pass(t) // the metric still says it was reported two days ago
	r.ago(t, 60)
	r.pass(t) // 62 days after that report, 142 after the property's
	if got := r.holds(t, "room-a"); got["property"] == 0 || got["metric_series"] != 0 {
		t.Errorf("62 days after its last report it holds %v, want its property kept and its metric gone", got)
	}
	r.ago(t, 40)
	r.pass(t)
	r.goes(t, "room-a", "102 days after its last report")
}

// What was ever linked keeps its last values, and so does what a person is
// being asked about, and a service's own.
func TestALinkedOrWaitingRecordKeepsItsLastValues(t *testing.T) {
	t.Parallel()
	r := newAgingRig(t)
	link := func(record string) string {
		t.Helper()
		rel, err := r.gw.CreateRelationship(r.ctx, "", manage("meetings-cloud", record, r.projectorN), allRelScopes())
		if err != nil {
			t.Fatal(err)
		}
		return rel.ID
	}
	records := []string{"live", "ended", "purged", "orphaned", "waiting"}
	for _, rec := range records {
		r.reports(t, rec, "", 5, "on")
	}
	link("live")
	purged := link("purged")
	for _, id := range []string{link("ended"), purged} {
		if err := r.gw.EndRelationship(r.ctx, "", id, allRelScopes()); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.gw.PurgeRelationship(r.ctx, "", purged, allRelScopes()); err != nil {
		t.Fatal(err)
	}
	// Its component is deleted, and the relationship with it.
	if _, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: "short-lived"}, r.all, r.all, r.all, r.all, r.all); err != nil {
		t.Fatal(err)
	}
	if _, err := r.gw.CreateRelationship(r.ctx, "", manage("meetings-cloud", "orphaned", "short-lived"), allRelScopes()); err != nil {
		t.Fatal(err)
	}
	if err := r.gw.DeleteComponent(r.ctx, "", "short-lived", r.all, r.all); err != nil {
		t.Fatal(err)
	}
	r.exec(t, `insert into service_record (service_id, key_id, value, outcome, found) select $1::uuid, id, 'waiting', 'several', 2 from property_type where name = 'ucc-room-id'
		on conflict (service_id, key_id, value) do update set outcome = 'several', found = 2`, r.service)
	r.keepPropertyFor(t, r.service, "", "own", "power-state", "on")
	r.exec(t, `insert into property (ts, owner_kind, component_id, property_type_id, instance, value, provenance, source)
		select now(), 'component', $1::uuid, id, i, '"on"', 'observed', 'feed' from property_type, unnest(array['', 'port-1']) i where name = 'power-state'`, r.service)
	r.ago(t, 400)
	r.pass(t)
	for _, rec := range records {
		got := r.holds(t, rec)
		if got["property"] == 0 || got["metric_series"] == 0 || got["kept_record"] == 0 {
			t.Errorf("%s: 400 days after its last report it holds %v, want its last values kept", rec, got)
		}
	}
	r.goes(t, "own", "a record of the service never linked")
	if got := r.rows(t, `select instance from property where component_id = $1::uuid and instance in ('', 'port-1')`, r.service); len(got) != 2 {
		t.Errorf("the service's own values are at %v, want both kept", got)
	}
}

// A type that keeps its own window keeps a record's value for it.
func TestARecordsValueFollowsItsTypesOwnWindow(t *testing.T) {
	t.Parallel()
	r := newAgingRig(t)
	r.reports(t, "room-a", "", 5, "on")
	r.exec(t, `update property_type set retention_days = 365 where name = 'power-state'`)
	r.ago(t, 100)
	r.pass(t)
	if got := r.holds(t, "room-a"); got["property"] == 0 || got["kept_record"] == 0 {
		t.Errorf("100 days on, with a 365 day window, it holds %v, want its property kept", got)
	}
	r.exec(t, `update property_type set retention_days = 5 where name = 'power-state'`)
	r.pass(t)
	r.goes(t, "room-a", "100 days on, with a 5 day window")
}

// An instance does not say whether its slash is the record's own or starts a
// part, so hq/lobby may be a record or the lobby of hq. While either is
// reported, neither's rows go; once neither is, both do.
func TestASilentRecordsPruneLeavesOneThatSharesItsName(t *testing.T) {
	t.Parallel()
	for _, reported := range []string{"hq", "hq/lobby"} {
		t.Run(reported, func(t *testing.T) {
			t.Parallel()
			r := newAgingRig(t)
			r.reports(t, "hq", "", 5, "on")
			r.reports(t, "hq/lobby", "", 5, "on")
			r.ago(t, 100)
			r.reports(t, reported, "", 5, "on")
			r.pass(t)
			r.stays(t, "hq", reported+" is reported")
			if got := r.rows(t, `select instance from property where component_id = $1::uuid and instance = $2`, r.service, r.rec(t, "hq/lobby")); len(got) != 1 {
				t.Errorf("%s is reported: hq/lobby holds %d properties, want 1", reported, len(got))
			}
			r.ago(t, 100)
			r.pass(t)
			r.goes(t, "hq", "neither is reported")
			r.goes(t, "hq/lobby", "neither is reported")
		})
	}
}

// Events have no retention window, so a record that sent one keeps it, and
// its note, which keeps the event off the service's own page. The rest goes.
func TestASilentRecordKeepsItsEventsAndItsNote(t *testing.T) {
	t.Parallel()
	r := newAgingRig(t)
	r.reports(t, "room-a", "", 5, "on")
	r.exec(t, `insert into event (owner_kind, component_id, event_type_id, instance, message, provenance, source)
		values ('component', $1::uuid, (select id from event_type limit 1), $2, 'm', 'observed', 'feed')`, r.service, r.rec(t, "room-a"))
	r.ago(t, 400)
	r.pass(t)
	if got := r.holds(t, "room-a"); len(got) != 2 || got["event"] != 1 || got["kept_record"] != 1 {
		t.Errorf("400 days on it holds %v, want its event and its note alone", got)
	}
}

// One call deletes about its limit, and the calls after it the rest.
func TestAKeptRecordsPruneIsBounded(t *testing.T) {
	t.Parallel()
	r := newAgingRig(t)
	r.reports(t, "room-a", "", 5, "on")
	r.reports(t, "room-b", "", 5, "on")
	r.ago(t, 100)
	r.exec(t, `insert into metric_trend (series_id, hour, count, min, max, sum, first, last)
		select s.id, date_trunc('hour', now()) - h * interval '1 hour', 1, 5, 5, 5, 5, 5 from metric_series s, generate_series(1, 25) h where s.owner_id = $1::uuid`, r.service)
	r.exec(t, `delete from metric`)
	r.exec(t, `delete from log_line`)
	// 50 trend hours, 2 series, 2 properties and 2 notes.
	var total int64
	calls := 0
	for {
		n := r.prune(t, 20)
		if n > 22 {
			t.Errorf("a prune of 20 took %d rows", n)
		}
		if total += n; n == 0 {
			break
		}
		if calls++; calls > 10 {
			t.Fatal("the prune never finished")
		}
	}
	if total != 56 || calls < 3 {
		t.Errorf("%d rows went in %d calls, want 56 in 3 or more", total, calls)
	}
	r.goes(t, "room-a", "after the last call")
	r.goes(t, "room-b", "after the last call")
}

// The prune reads what is spent without a lock. A record reported between that
// read and the hold it deletes under stays, whatever of it the report carried.
func TestARecordReportedWhileAPruneRunsStays(t *testing.T) {
	t.Parallel()
	for name, land := range map[string]func(t *testing.T, r *agingRig){
		"the same values": func(t *testing.T, r *agingRig) { r.reports(t, "room-a", "", 5, "on") },
		"a part it never had": func(t *testing.T, r *agingRig) {
			r.reports(t, "room-a", "mic-9", 5, "on")
			r.exec(t, `delete from unmatched_record`)
		},
		"a value it had, off the list": func(t *testing.T, r *agingRig) {
			r.reports(t, "room-a", "", 5, "on")
			r.exec(t, `delete from unmatched_record`)
		},
		"a relationship": func(t *testing.T, r *agingRig) {
			if _, err := r.gw.CreateRelationship(r.ctx, "", manage("meetings-cloud", "room-a", r.projectorN), allRelScopes()); err != nil {
				t.Error(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newAgingRig(t)
			r.reports(t, "room-a", "", 5, "on")
			r.reports(t, "room-b", "", 5, "on")
			r.ago(t, 100)
			r.exec(t, `delete from metric`)
			r.exec(t, `delete from log_line`)
			once := false
			r.gw.ExportSetKeptHook(func(string) {
				if !once {
					once = true
					land(t, r)
				}
			})
			r.prune(t, 1000)
			r.stays(t, "room-a", "reported while the prune ran")
			r.goes(t, "room-b", "not reported")
		})
	}
}

// A landing that is half-way through holds its service's row, so the prune
// waits for it, or leaves the service for the next pass.
func TestAKeptRecordIsNotPrunedUnderALanding(t *testing.T) {
	t.Parallel()
	r := newAgingRig(t)
	r.reports(t, "room-a", "", 5, "on")
	r.ago(t, 100)
	r.exec(t, `delete from metric`)
	tx, err := connectDSN(t, r.dsn).Begin(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(r.ctx) }()
	// What a landing takes before it writes a record's rows (lockRecordServices).
	if _, err := tx.Exec(r.ctx, `select 1 from component where id = $1::uuid for key share`, r.service); err != nil {
		t.Fatal(err)
	}
	if n := r.prune(t, 100); n != 0 {
		t.Errorf("a prune beside a landing took %d rows, want none", n)
	}
	if err := tx.Rollback(r.ctx); err != nil {
		t.Fatal(err)
	}
	if n := r.prune(t, 100); n == 0 {
		t.Error("the next prune took nothing")
	}
}

// Deleting the property type a service names its records by takes no row the
// service kept under them, so those rows stay its records' and never become
// its own. They age out as any record's do.
func TestDeletingAKeyTypeLeavesItsRecordsRowsTheirs(t *testing.T) {
	t.Parallel()
	r := newAgingRig(t)
	if _, err := r.gw.CreatePropertyType(r.ctx, "", storage.PropertyTypeSpec{Name: "pod-id", Label: "Pod", DataType: "string"}); err != nil {
		t.Fatal(err)
	}
	at := r.inst(t, "pod-id", "pod-1")
	kept := &storage.KeptRecord{}
	now := time.Now().UTC()
	if _, err := r.gw.LandBatch(r.ctx, storage.IngestBatch{BatchID: "pod", Writer: storage.PushWriter(),
		Properties: []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: r.service, Key: "power-state", Instance: at, Value: "on", Source: "feed", TS: now, Record: kept}},
		LogLines:   []storage.LogLineWrite{{OwnerKind: "component", OwnerID: r.service, Instance: at, Source: "syslog", Message: "about pod-1", TS: now, Record: kept}},
		Unmatched:  []storage.UnmatchedRecordWrite{{ManagedByID: r.service, Key: "pod-id", Value: "pod-1", Count: 1, FirstAt: now, LastAt: now}}}); err != nil {
		t.Fatal(err)
	}
	if err := r.gw.DeletePropertyType(r.ctx, "", "pod-id"); err != nil {
		t.Fatal(err)
	}
	lines, err := r.gw.ListComponentLogs(r.ctx, "meetings-cloud", storage.Trailing(time.Hour), 10, storage.LogFilter{})
	if err != nil || len(lines) != 0 {
		t.Errorf("the service's own Logs show %+v (%v) once the key is gone, want none", lines, err)
	}
	props, err := r.gw.EffectiveProperties(r.ctx, "component", "meetings-cloud", r.all)
	if err != nil {
		t.Fatal(err)
	}
	if i := slices.IndexFunc(props, func(p storage.EffectiveProperty) bool { return p.PropertyTypeName == "power-state" }); i >= 0 {
		t.Errorf("the service's own properties hold %+v once the key is gone, want no power-state", props[i])
	}
	r.ago(t, 100)
	r.pass(t)
	if got := r.rows(t, `select instance from property where component_id = $1::uuid`, r.service); len(got) != 0 {
		t.Errorf("100 days on the service holds properties at %v, want none", got)
	}
}
