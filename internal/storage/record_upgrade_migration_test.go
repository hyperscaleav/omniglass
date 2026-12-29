package storage_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/db"
	"github.com/hyperscaleav/omniglass/internal/migrate"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// valueNamesItsRecordVersion is the first migration of values that name their
// record (#3820).
const valueNamesItsRecordVersion = "20261223183000"

// An upgrade keeps every value a service had reported, with its time and what it
// is about, and every page reads what it read. The rows are written with the
// schema of the release before. codec-1 has one link, codec-2 has had two of one
// service, and codec-3's has ended. Afterwards a service's next report goes on
// where the last one was, and names its record.
func TestAnUpgradeKeepsEveryValueOfARecord(t *testing.T) {
	t.Parallel()
	r := newStartRig(t)
	r.system("sys-1", "")
	// The migrations' table is in public, and the rig's stopped clock is ahead of
	// it in the search path.
	sep := "?"
	if strings.Contains(r.dsn, "?") {
		sep = "&"
	}
	dsn := r.dsn + sep + "search_path=public"
	// Links as they stood, with no value yet.
	for _, l := range [][2]string{{"d1", "codec-1"}, {"d2", "codec-2"}, {"d2b", "codec-2"}, {"d3", "codec-3"}} {
		r.hand(l[0], l[1])
	}
	r.end("d3", "codec-3")
	r.offRule("off", 0)
	r.must(migrate.RollbackBelow(dsn, valueNamesItsRecordVersion))

	exec := func(sql string, args ...any) {
		t.Helper()
		_, err := r.conn.Exec(r.ctx, sql, args...)
		r.must(err)
	}
	at := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	// Each link was there before what came through it.
	exec(`update manages_relationship set created_at = $1`, at.Add(-time.Hour))
	for i, c := range []string{"codec-1", "codec-2", "codec-3", "sys-1"} {
		kind, col := "component", "component_id"
		if c == "sys-1" {
			kind, col = "system", "system_id"
		}
		exec(fmt.Sprintf(`with s as (insert into metric_series (metric_type_id, owner_kind, %s, instance, provenance, source, upstream_component_id)
				select id, $1, $2, '', 'observed', 'cloud/push', $3 from metric_type where name = 'participant-count' returning id)
			insert into metric (series_id, ts, value) select s.id, $4::timestamptz + n * interval '1 minute', n + $5 from s cross join generate_series(0, 9) n`, col), kind, r.ids[c], r.ids["cloud"], at, i*100)
		exec(fmt.Sprintf(`insert into property (ts, owner_kind, %s, property_type_id, instance, value, provenance, source, upstream_component_id)
			select $4::timestamptz + n * interval '1 minute', $1, $2, id, '', to_jsonb(case when n %% 2 = 0 then 'on' else 'off' end), 'observed', 'cloud/push', $3
			from property_type cross join generate_series(0, 3) n where name = 'power-state'`, col), kind, r.ids[c], r.ids["cloud"], at)
		exec(fmt.Sprintf(`insert into property_observed (%s, property_type_id, instance, provenance, observer, observed_at)
			select $1, id, '', 'observed', $2::text || '/push', $3 from property_type where name = 'power-state'`, col), r.ids[c], r.ids["cloud"], at.Add(4*time.Minute))
		exec(fmt.Sprintf(`insert into event (ts, owner_kind, %s, event_type_id, instance, origin, message, provenance, source, upstream_component_id)
			select $4, $1, $2, id, '', 'caught', 'call dropped', 'observed', 'cloud/push', $3 from event_type where name = 'rule-fired'`, col), kind, r.ids[c], r.ids["cloud"], at)
		if kind == "component" {
			exec(`insert into log_line (ts, received_at, component_id, source, message, upstream_component_id) values ($1, $1, $2, 'push', 'joined', $3)`, at, r.ids[c], r.ids["cloud"])
		}
	}
	// Every value with its time, what it is about and who reported it.
	stored := func() []string {
		t.Helper()
		rows, err := r.conn.Query(r.ctx, `
			select 'metric ' || m.id || ' ' || m.ts || ' ' || m.value || ' ' || s.owner_kind || ' ' || s.owner_id || ' ' || s.source || ' ' || coalesce(s.upstream_component_id::text, '-') from metric m join metric_series s on s.id = m.series_id
			union all select 'property ' || id || ' ' || ts || ' ' || value || ' ' || owner_kind || ' ' || coalesce(component_id, system_id)::text || ' ' || source || ' ' || coalesce(upstream_component_id::text, '-') from property where property_type_id = (select id from property_type where name = 'power-state')
			union all select 'event ' || id || ' ' || ts || ' ' || message || ' ' || owner_kind || ' ' || coalesce(component_id, system_id)::text || ' ' || coalesce(upstream_component_id::text, '-') from event
			union all select 'line ' || id || ' ' || ts || ' ' || message || ' ' || component_id || ' ' || coalesce(upstream_component_id::text, '-') from log_line
			union all select 'seen ' || owner_id || ' ' || observer || ' ' || observed_at from property_observed
			order by 1`)
		r.must(err)
		defer rows.Close()
		var out []string
		for rows.Next() {
			var s string
			r.must(rows.Scan(&s))
			out = append(out, s)
		}
		return out
	}
	before := stored()
	if len(before) < 60 {
		t.Fatalf("only %d rows were written before the upgrade", len(before))
	}
	r.must(migrate.Run(dsn))
	if after := stored(); !slices.Equal(before, after) {
		t.Errorf("the upgrade changed what is stored:\n%s\nwas\n%s", strings.Join(after, "\n"), strings.Join(before, "\n"))
	}
	// Applied again, as a migration may be, it changes nothing.
	for _, f := range []string{valueNamesItsRecordVersion + "_value_names_its_record.sql", metricSeriesRecordFile} {
		raw, err := db.FS.ReadFile("migrations/" + f)
		r.must(err)
		up, _, _ := strings.Cut(string(raw), "-- migrate:down")
		exec(strings.TrimPrefix(up, "-- migrate:up"))
	}
	if after := stored(); !slices.Equal(before, after) {
		t.Error("the migration applied twice changed what is stored")
	}

	// The pages.
	rng := storage.HistoryRange{Window: 24 * time.Hour}
	for i, c := range []string{"codec-1", "codec-2", "codec-3"} {
		ms, err := r.gw.ListMetricSeries(r.ctx, "component", r.ids[c], "participant-count", 24*time.Hour, 100)
		r.must(err)
		ps, err := r.gw.ListPropertySeries(r.ctx, "component", r.ids[c], "power-state", 24*time.Hour, 100)
		r.must(err)
		ev, err := r.gw.ListComponentEvents(r.ctx, c, rng, 100, storage.EventFilter{})
		r.must(err)
		ln, err := r.gw.ListComponentLogs(r.ctx, c, rng, 100, storage.LogFilter{})
		r.must(err)
		if len(ms) != 10 || ms[0].Value != float64(i*100+9) || len(ps) != 4 || ps[0].Value != "off" || len(ev) != 1 || len(ln) != 1 {
			t.Errorf("%s's page reads %d samples, %d properties, %d events and %d lines, want 10, 4, 1 and 1", c, len(ms), len(ps), len(ev), len(ln))
		}
		p, err := r.gw.LatestProperty(r.ctx, c, "power-state", "")
		r.must(err)
		// codec-3's link has ended, so its last value is its past.
		if live := c != "codec-3"; (p != nil) != live {
			t.Errorf("%s says now %+v, want a value only while a link stands", c, p)
		}
	}
	vs, err := r.gw.ReportedValues(r.ctx, r.ids["cloud"], 100, all, all)
	r.must(err)
	if vs.Total != 6 {
		t.Errorf("the service's page counts %d values, want 6: the system has no link", vs.Total)
	}

	// Only a series whose record is certain names it.
	if got := r.count(`select count(*) from metric_series s join service_record x on x.id = s.record_id where s.component_id = $1 and x.value = 'd1'`, r.ids["codec-1"]); got != 1 {
		t.Errorf("%d of codec-1's series name d1, want 1", got)
	}
	if got := r.count(`select count(*) from metric_series where component_id = $1 and record_id is null`, r.ids["codec-2"]); got != 1 {
		t.Errorf("%d of codec-2's series name no record, want 1: it has had two", got)
	}

	// The next report goes on with the same series, and names its record.
	r.sends("cloud", sent{"d1", "off", 500, at.Add(20 * time.Minute)})
	if n := r.count(`select count(*) from metric_series where component_id = $1`, r.ids["codec-1"]); n != 1 {
		t.Errorf("codec-1 has %d series after the next report, want the one it had", n)
	}
	r.looks()
	if got := r.open("codec-1"); got != "off" {
		t.Errorf("codec-1's open alarms = %q after the next report, want off", got)
	}

	// Down again, nothing about a component or system is lost.
	r.must(migrate.RollbackBelow(dsn, valueNamesItsRecordVersion))
	if n := r.matchRig.count(`select count(*) from metric m join metric_series s on s.id = m.series_id`); n != 41 {
		t.Errorf("%d samples after the rollback, want 41", n)
	}
	r.must(migrate.Run(dsn))
}
