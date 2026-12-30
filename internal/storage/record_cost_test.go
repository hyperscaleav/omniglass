package storage_test

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest/querycost"
)

// What a service of many records costs to read, to link and to delete (#3820).

// serviceOfRecords fills db with a service, ucc, of items records R-n with a
// value of each kind three times over the last hour. The first linked of them
// are linked to components codec-n since two hours ago, and the rest to
// nothing. It returns the service's id.
func serviceOfRecords(t testing.TB, db *querycost.DB, items, linked int) (*storage.PG, string) {
	t.Helper()
	ctx := context.Background()
	gw := db.Gateway(t)
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	db.Exec(t, `insert into component (name, product_id) select n, (select id from product where name = 'generic-device')
		from (select 'ucc' union all select 'codec-' || i from generate_series(1, $1::int) i) v(n)`, items)
	var id string
	if err := db.Conn.QueryRow(ctx, `select id::text from component where name = 'ucc'`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	db.Exec(t, `insert into service_record (service_id, key_id, value, was_linked) select $1::uuid, (select id from property_type where name = 'ucc-room-id'), 'R-' || n, n <= $3
		from generate_series(1, $2::int) n`, id, items, linked)
	db.Exec(t, `insert into manages_relationship (upstream_component_id, key_id, value, upstream_instance, downstream_component_id, by, created_at)
		select r.service_id, r.key_id, r.value, r.value, c.id, 'seed', now() - interval '2 hours'
		from service_record r join component c on c.name = replace(r.value, 'R-', 'codec-') where r.was_linked`)
	const rows = `from service_record r left join component c on r.was_linked and c.name = replace(r.value, 'R-', 'codec-')
		cross join generate_series(1, 3) k cross join lateral (select now() - k * interval '15 minutes' - substr(r.value, 3)::int * interval '1 millisecond' as ts) a`
	const owner = `case when c.id is null then 'record' else 'component' end, c.id, r.id`
	db.Exec(t, `insert into metric_series (metric_type_id, owner_kind, component_id, record_id, provenance, source, upstream_component_id)
		select distinct (select id from metric_type where name = 'participant-count'), `+owner+`, 'observed', 'ucc/http', r.service_id `+rows)
	db.Exec(t, `insert into metric (series_id, ts, value) select s.id, a.ts, k `+rows+` join metric_series s on s.record_id = r.id`)
	db.Exec(t, `insert into property (ts, owner_kind, component_id, record_id, property_type_id, instance, value, provenance, source, upstream_component_id)
		select a.ts, `+owner+`, (select id from property_type where name = 'call-state'), '', to_jsonb('s' || k), 'observed', 'ucc/http', r.service_id `+rows)
	db.Exec(t, `insert into property_observed (component_id, record_id, property_type_id, instance, provenance, observer, observed_at)
		select distinct on (r.id) c.id, case when c.id is null then r.id end, (select id from property_type where name = 'call-state'), '', 'observed', r.service_id::text || '/http', a.ts `+rows)
	db.Exec(t, `insert into event (ts, owner_kind, component_id, record_id, event_type_id, instance, origin, message, provenance, source, upstream_component_id)
		select a.ts, `+owner+`, (select id from event_type where name = 'rule-fired'), '', 'caught', 'reported', 'observed', 'ucc/http', r.service_id `+rows)
	db.Exec(t, `insert into log_line (ts, received_at, component_id, record_id, source, message, upstream_component_id)
		select a.ts, a.ts, c.id, r.id, 'http', 'reported', r.service_id `+rows)
	// Ten of its own of each, older than all of those.
	db.Exec(t, `insert into event (ts, owner_kind, component_id, event_type_id, instance, origin, message, provenance, source)
		select now() - interval '90 minutes' - k * interval '1 second', 'component', $1::uuid, (select id from event_type where name = 'rule-fired'), '', 'caught', 'own', 'observed', 'http' from generate_series(1, 10) k`, id)
	db.Exec(t, `insert into log_line (ts, received_at, component_id, source, message)
		select now() - interval '90 minutes' - k * interval '1 second', now() - interval '90 minutes' - k * interval '1 second', $1::uuid, 'http', 'own' from generate_series(1, 10) k`, id)
	db.Exec(t, `analyze`)
	return gw, id
}

// keyNames are the tables of the keys there are. They hold the same hundred or so
// rows at any number of items, and Postgres reads them whole or by an index as
// their pages happen to fall: 4 pages in one test database and 5 in the next.
var keyNames = []string{"property_type", "metric_type", "event_type", "reserved_key"}

// readsNoMore fails when a statement of the path that match picks reads more rows
// at many items than at few, the names of keys left out.
func readsNoMore(t *testing.T, r querycost.Report, match string) {
	t.Helper()
	found := false
	for sql, large := range r.Large.Costs {
		if !strings.Contains(sql, match) {
			continue
		}
		found = true
		small := r.Small.Costs[sql]
		if small.Read < 0 || large.Read < 0 {
			t.Errorf("no plan was logged for %.90s", sql)
		}
		few, many := querycost.RowsRead(small.Plan, keyNames...), querycost.RowsRead(large.Plan, keyNames...)
		t.Logf("reads %d rows at %d items and %d at %d: %.90s", few, r.Small.Items, many, r.Large.Items, sql)
		if many > few+few/10+5 {
			t.Errorf("it reads %d rows at %d items and %d at %d: it must not grow\n%s\n%s", few, r.Small.Items, many, r.Large.Items, sql, large.Plan)
		}
	}
	if !found {
		t.Errorf("no statement with %q ran", match)
	}
}

// A service's own Events and Logs, and the pages of what it reported, each stop
// at their limit: they read as many rows whether it reports on a few records
// or thousands, linked or not (#3879). There are 25 records an item, so 500 and
// 5,000: fewer fit in so few pages that Postgres reads a table whole.
func TestQueryCostOfAServicesPagesBesideItsRecords(t *testing.T) {
	t.Parallel()
	for name, share := range map[string]int{"of 25 linked records an item": 1, "of 25 records an item, one in ten linked": 10} {
		r := querycost.Check(t, querycost.Path{
			Name:         "read a service's own and reported events and lines, " + name,
			LogEveryPlan: true,
			Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
				ctx := context.Background()
				gw, id := serviceOfRecords(t, db, items*25, items*25/share)
				return func() error {
					const page = 10
					own, err := gw.ListComponentEvents(ctx, "ucc", storage.Trailing(24*time.Hour), page, storage.EventFilter{})
					if err != nil {
						return err
					}
					lines, err := gw.ListComponentLogs(ctx, "ucc", storage.Trailing(24*time.Hour), page, storage.LogFilter{Unlinked: true})
					if err != nil {
						return err
					}
					e, err := gw.ReportedEvents(ctx, id, storage.Trailing(24*time.Hour), page, all, all)
					if err != nil {
						return err
					}
					l, err := gw.ReportedLogs(ctx, id, storage.Trailing(24*time.Hour), page, storage.LogFilter{}, all, all)
					if err != nil {
						return err
					}
					if len(own) != page || own[0].Message != "own" || len(lines) != page || len(e.Rows) != page || !e.More || len(l.Rows) != page || !l.More {
						return fmt.Errorf("the pages hold %d own events, %d lines, %d reported events and %d reported lines, want %d of each", len(own), len(lines), len(e.Rows), len(l.Rows), page)
					}
					return nil
				}
			},
		})
		readsNoMore(t, r, "from event")
		readsNoMore(t, r, "from log_line")
	}
}

// A link moves a record's metric series whole, whatever they hold, and leaves the
// rest to be filled in: what its own transaction reads and writes does not grow
// with the record's history.
func TestQueryCostOfLinkingARecordWithALongHistory(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name: "link a record, its history 25 changes an item",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw, id := serviceOfRecords(t, db, 1, 0)
			db.Exec(t, `insert into property (ts, owner_kind, record_id, property_type_id, instance, value, provenance, source, upstream_component_id)
				select now() - n * interval '1 minute', 'record', r.id, (select id from property_type where name = 'call-state'), '', to_jsonb(n::text), 'observed', 'ucc/http', $2::uuid
				from service_record r, generate_series(1, $1::int) n`, items*25, id)
			db.Exec(t, `insert into metric (series_id, ts, value) select s.id, now() - n * interval '1 millisecond', n from metric_series s, generate_series(1, $1::int) n where s.record_id is not null`, items*25)
			db.Exec(t, `update service_record set proposed_since = array[now() - interval '30 days'], candidate_ids = array[(select id from component where name = 'codec-1')], outcome = 'matched', first_match = true`)
			db.Exec(t, `analyze`)
			release := storage.ExportHoldRecordValues(gw)
			t.Cleanup(release)
			return func() error {
				_, err := gw.CreateRelationship(ctx, "", storage.RelationshipSpec{Type: "manages", Upstream: "ucc", DownstreamKind: "component", Downstream: "codec-1",
					Key: "ucc-room-id", Value: "R-1"}, allRelScopes())
				return err
			}
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var n int
			if err := db.Conn.QueryRow(context.Background(), `select count(*) from metric m join metric_series s on s.id = m.series_id where s.owner_kind = 'component'`).Scan(&n); err != nil {
				t.Fatal(err)
			}
			if n != items*25+3 {
				t.Errorf("codec-1 has %d samples as the link answers, want all %d", n, items*25+3)
			}
		},
	})
}

// Purging a link keeps on the record when its properties were last reported
// (#4257). It reads a row or two of the history to know the record said each
// one, not all of it.
func TestQueryCostOfPurgingARecordsLink(t *testing.T) {
	t.Parallel()
	r := querycost.Check(t, querycost.Path{
		Name:         "purge a record's link, its history 25 changes an item",
		LogEveryPlan: true,
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw, id := serviceOfRecords(t, db, 1, 1)
			db.Exec(t, `insert into property (ts, owner_kind, component_id, record_id, property_type_id, instance, value, provenance, source, upstream_component_id)
				select now() - n * interval '1 minute', 'component', (select id from component where name = 'codec-1'), r.id, (select id from property_type where name = 'call-state'), '', to_jsonb(n::text), 'observed', 'ucc/http', $2::uuid
				from service_record r, generate_series(1, $1::int) n`, items*25, id)
			db.Exec(t, `update manages_relationship set ended_at = now(), created_at = now() - interval '30 days'`)
			db.Exec(t, `analyze`)
			release := storage.ExportHoldRecordValues(gw)
			t.Cleanup(release)
			var link string
			if err := db.Conn.QueryRow(ctx, `select id::text from manages_relationship`).Scan(&link); err != nil {
				t.Fatal(err)
			}
			return func() error { return gw.PurgeRelationship(ctx, "", link, allRelScopes()) }
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var n int
			if err := db.Conn.QueryRow(context.Background(), `select count(*) from property_observed where record_id is not null`).Scan(&n); err != nil {
				t.Fatal(err)
			}
			if n != 1 {
				t.Errorf("the record holds %d last reported times after the purge, want 1", n)
			}
		},
	})
	checked := false
	for sql, c := range r.Large.Costs {
		if !strings.Contains(sql, "insert into property_observed (record_id") {
			continue
		}
		checked = true
		if c.Read < 0 || c.Read > 500 {
			t.Errorf("keeping the times read %d rows beside a history of %d, want under 500\n%s", c.Read, r.Large.Items*25, c.Plan)
		}
	}
	if !checked {
		t.Fatal("the purge kept no times: the test proves nothing")
	}
}

// The count shown before a service's delete asks for one row of each thing it
// linked, never for its history.
func TestQueryCostOfPreviewingAServiceDelete(t *testing.T) {
	t.Parallel()
	r := querycost.Check(t, querycost.Path{
		Name:         "count who loses history with a service of 40 records, 25 changes an item each",
		LogEveryPlan: true,
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw, id := serviceOfRecords(t, db, 40, 40)
			db.Exec(t, `insert into property (ts, owner_kind, component_id, record_id, property_type_id, instance, value, provenance, source, upstream_component_id)
				select now() - n * interval '1 minute', 'component', s.component_id, s.record_id, (select id from property_type where name = 'call-state'), '', to_jsonb(n::text), 'observed', 'ucc/http', $2::uuid
				from metric_series s, generate_series(1, $1::int) n where s.record_id is not null`, items, id)
			db.Exec(t, `analyze`)
			return func() error {
				n, err := gw.PreviewDeleteComponent(ctx, "ucc", all, all, storage.Edits{Components: all, Systems: all})
				if err == nil && n.Components != 40 {
					err = fmt.Errorf("%+v lose history, want 40 components", n)
				}
				return err
			}
		},
	})
	readsNoMore(t, r, "array_agg(distinct l.c")
}

// The time to fill in approved links by how long their records' history is. It
// measures and does not judge: run it with RECORD_FILL_COST=1.
func TestCostOfFillingInApprovedLinks(t *testing.T) {
	t.Parallel()
	if os.Getenv("RECORD_FILL_COST") == "" {
		t.Skip("set RECORD_FILL_COST=1 to measure")
	}
	for _, c := range []struct{ links, days int }{{1, 1}, {1, 30}, {300, 1}, {300, 30}} {
		r := newStartRig(t)
		_, err := r.conn.Exec(r.ctx, `insert into component (name, product_id) select 'many-' || n, (select id from product limit 1) from generate_series(1, $1::int) n`, c.links)
		r.must(err)
		var first []sent
		for n := range c.links {
			first = append(first, sent{fmt.Sprintf("m%d", n+1), "on", 1, r.hour(0)})
		}
		r.sends("cloud", first...)
		for d := range c.days + 1 {
			r.day(d)
			_, err := r.gw.EnsureMetricPartitions(r.ctx)
			r.must(err)
		}
		// A sample a minute and a property change an hour, all since the proposal
		// but for the first hour.
		_, err = r.conn.Exec(r.ctx, `insert into metric (series_id, ts, value) select s.id, $1::timestamptz + n * interval '1 minute', n % 9 from metric_series s, generate_series(1, $2::int) n where s.record_id is not null`, r.day0, c.days*1440-1)
		r.must(err)
		_, err = r.conn.Exec(r.ctx, `insert into property (ts, owner_kind, record_id, property_type_id, instance, value, provenance, source, upstream_component_id)
			select $1::timestamptz + n * interval '1 hour', 'record', p.record_id, p.property_type_id, '', to_jsonb(case when n % 2 = 0 then 'on' else 'off' end), 'observed', p.source, p.upstream_component_id
			from property p, generate_series(1, $2::int) n where p.record_id is not null`, r.day0, c.days*24-1)
		r.must(err)
		_, err = r.conn.Exec(r.ctx, `update service_record s set proposed_since = array[$1::timestamptz], candidate_ids = array[c.id], outcome = 'matched', target_kind = 'component', first_match = true
			from component c where c.name = replace(s.value, 'm', 'many-')`, r.day0.Add(time.Hour))
		r.must(err)
		_, err = r.conn.Exec(r.ctx, `analyze`)
		r.must(err)
		release := storage.ExportHoldRecordValues(r.gw)
		items := r.approvals(storage.ApprovalFilter{}, storage.ApprovalScopes{RelationshipScopes: allRelScopes(), LocationRead: all})
		ds := make([]storage.ApprovalDecision, len(items))
		for i, a := range items {
			ds[i] = storage.ApprovalDecision{ID: a.ID, Choice: a.Choices[0].ID}
		}
		began := time.Now()
		res, err := r.gw.ApproveApprovals(r.ctx, "", ds, storage.ApprovalScopes{RelationshipScopes: allRelScopes(), LocationRead: all})
		r.must(err)
		for _, x := range res {
			r.must(x.Err)
		}
		answered := time.Since(began)
		release()
		began = time.Now()
		r.must(r.gw.SettleRecordValues(r.ctx))
		t.Logf("| %d links | %d days | %d samples, %d properties | answers in %s | filled in %s |", c.links, c.days, c.links*c.days*1440, c.links*c.days*24, answered.Round(time.Millisecond), time.Since(began).Round(time.Millisecond))
		if n := r.count(`select count(*) from metric_series where owner_kind = 'component' and record_id is not null`); n < c.links {
			t.Errorf("%d series given their subject, want %d", n, c.links)
		}
	}
}

// The first value of a record after its link ended is written beside a long
// history about what it was linked to. Whether it changed anything is read from
// the record's newest row alone.
func TestQueryCostOfTheFirstValueAfterALinkEnds(t *testing.T) {
	t.Parallel()
	n := 0
	r := querycost.Check(t, querycost.Path{
		Name:         "land a record's value after its link ended, its history 25 changes an item",
		LogEveryPlan: true,
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw, id := serviceOfRecords(t, db, 1, 1)
			db.Exec(t, `insert into property (ts, owner_kind, component_id, record_id, property_type_id, instance, value, provenance, source, upstream_component_id)
				select now() - n * interval '1 minute', 'component', (select id from component where name = 'codec-1'), r.id, (select id from property_type where name = 'call-state'), '', to_jsonb(n::text), 'observed', 'ucc/http', $2::uuid
				from service_record r, generate_series(1, $1::int) n`, items*25, id)
			db.Exec(t, `update manages_relationship set ended_at = now()`)
			db.Exec(t, `analyze`)
			var ref storage.RecordRef
			if err := db.Conn.QueryRow(ctx, `select id::text, value from service_record`).Scan(&ref.ID, &ref.Value); err != nil {
				t.Fatal(err)
			}
			ref.Key = "ucc-room-id"
			return func() error {
				n++
				_, err := gw.LandBatch(ctx, storage.IngestBatch{BatchID: fmt.Sprint("after-the-end-", n), Writer: storage.PushWriter(), Fanned: &storage.FannedRows{Writer: storage.FanoutWriter(id),
					Properties: []storage.PropertySampleWrite{{OwnerKind: "record", OwnerID: ref.ID, Key: "call-state", Value: "idle", TS: time.Now().UTC().Add(-time.Hour), Source: "ucc/http", Record: &ref}}},
					Unmatched: []storage.UnmatchedRecordWrite{{ManagedByID: id, Key: ref.Key, Value: ref.Value, Count: 1, FirstAt: time.Now(), LastAt: time.Now()}}})
				return err
			}
		},
	})
	// The rest is the names of keys, a hundred or two of them.
	checked := false
	for sql, c := range r.Large.Costs {
		if !strings.Contains(sql, "insert into property (ts") {
			continue
		}
		checked = true
		if c.Read < 0 || c.Read > 500 {
			t.Errorf("the write read %d rows beside a history of %d, want under 500\n%s", c.Read, r.Large.Items*25, c.Plan)
		}
	}
	if !checked {
		t.Error("no write of the value ran")
	}
}

// A component's page reads each of its values with which of the service's links
// still stand for it. It asks about the component's own links, never about all
// the service has: the page is read every few seconds, and a service may manage
// thousands. There are 25 records an item: with a few dozen links Postgres reads
// them all whatever is asked.
func TestQueryCostOfReadingOneComponentOfAServiceWithThousands(t *testing.T) {
	t.Parallel()
	r := querycost.Check(t, querycost.Path{
		Name:         "read one component's values, its service linked to 25 components an item",
		LogEveryPlan: true,
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw, service := serviceOfRecords(t, db, items*25, items*25)
			// The endpoint the values came through, so they are live.
			db.Exec(t, `insert into endpoint (name, transport, component, params) values ('http', 'http', $1::uuid, '{}'::jsonb)`, service)
			var id string
			if err := db.Conn.QueryRow(ctx, `select id::text from component where name = 'codec-1'`).Scan(&id); err != nil {
				t.Fatal(err)
			}
			return func() error {
				ps, err := gw.EffectiveProperties(ctx, "component", id, all)
				if err != nil {
					return err
				}
				in, err := gw.ComponentInstances(ctx, "codec-1", "call-state", all)
				if err != nil {
					return err
				}
				if len(ps) == 0 || len(in) != 1 {
					return fmt.Errorf("%d properties and %d keys read, want some and one", len(ps), len(in))
				}
				return nil
			}
		},
	})
	readsNoMore(t, r, "linked as materialized")
}

// The timed pass lets go of records long silent that keep nothing (#3773). It
// must not read the ones that do keep something, linked once or waiting for
// their retention, however many there are: none of them may go.
func TestQueryCostOfExpiringBesideSilentRecords(t *testing.T) {
	t.Parallel()
	r := querycost.Check(t, querycost.Path{
		Name:         "expire a record beside 25 silent records an item that keep their values",
		LogEveryPlan: true,
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw, id := serviceOfRecords(t, db, items*25, items*10)
			db.Exec(t, `update manages_relationship set ended_at = now()`)
			db.Exec(t, `update service_record set heard_at = now() - interval '20 days', has_values = true`)
			db.Exec(t, `insert into service_record (service_id, key_id, value, heard_at)
				select $1::uuid, (select id from property_type where name = 'ucc-room-id'), 'quiet', now() - interval '20 days'`, id)
			db.Exec(t, `analyze service_record`)
			return func() error {
				n, err := gw.PruneUnmatchedRecords(ctx, time.Now().Add(-7*24*time.Hour), 1000)
				if err == nil && n != 1 {
					return fmt.Errorf("%d rows went, want the one that keeps nothing", n)
				}
				return err
			}
		},
	})
	readsNoMore(t, r, "delete from service_record s using doomed")
}

// Links approved together leave as many moves to work through. Each turn takes
// the next few of its own kind and must not read past all the others: that made
// the work grow with the square of the links.
func TestQueryCostOfMovingTheValuesOfManyLinks(t *testing.T) {
	t.Parallel()
	r := querycost.Check(t, querycost.Path{
		Name:         "move one slice of values with 25 links an item waiting",
		LogEveryPlan: true,
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			gw, _ := serviceOfRecords(t, db, items*25, items*25)
			db.Exec(t, `insert into record_value_move (lane, record_id, component_id, from_at, until_at)
				select l.lane, r.id, c.id, case when l.lane <> 'rules' then now() - interval '1 day' end, case when l.lane <> 'rules' then now() end
				from service_record r join component c on c.name = replace(r.value, 'R-', 'codec-')
				cross join unnest(array['rules', 'property', 'event', 'log_line']) with ordinality l(lane, n) order by r.id, l.n`)
			db.Exec(t, `analyze record_value_move`)
			return func() error { return storage.ExportMoveValuesOnce(context.Background(), gw) }
		},
	})
	readsNoMore(t, r, "from record_value_move m where m.lane")
}

// Counting what a delete takes asks of each linked component whether it holds
// anything of the service's. It must not read the component's own history to
// find that it does not.
func TestQueryCostOfPreviewingADeleteBesideALongHistory(t *testing.T) {
	t.Parallel()
	r := querycost.Check(t, querycost.Path{
		Name:         "count what loses history, a linked component keeping 25 events and lines of its own an item, and 39 with 5 lines each",
		LogEveryPlan: true,
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			gw, _ := serviceOfRecords(t, db, 40, 40)
			// codec-1 is linked and holds nothing of the service's.
			for _, table := range []string{"event", "log_line", "property_observed", "property"} {
				db.Exec(t, `delete from `+table+` where component_id = (select id from component where name = 'codec-1')`)
			}
			db.Exec(t, `delete from metric using metric_series s where s.id = series_id and s.component_id = (select id from component where name = 'codec-1')`)
			db.Exec(t, `delete from metric_series where component_id = (select id from component where name = 'codec-1')`)
			db.Exec(t, `insert into event (ts, owner_kind, component_id, event_type_id, instance, origin, message, provenance, source)
				select now() - n * interval '1 minute', 'component', (select id from component where name = 'codec-1'), (select id from event_type where name = 'rule-fired'), '', 'caught', 'own', 'observed', 'http' from generate_series(1, $1::int) n`, items*25)
			db.Exec(t, `insert into log_line (ts, received_at, component_id, source, message)
				select now() - n * interval '1 minute', now() - n * interval '1 minute', (select id from component where name = 'codec-1'), 'http', 'own' from generate_series(1, $1::int) n`, items*25)
			// The others hold only lines, a long history of them.
			for _, table := range []string{"event", "property_observed", "property"} {
				db.Exec(t, `delete from `+table+` where component_id is not null and component_id <> (select id from component where name = 'codec-1')`)
			}
			db.Exec(t, `delete from metric`)
			db.Exec(t, `delete from metric_series`)
			db.Exec(t, `insert into log_line (ts, received_at, component_id, record_id, source, message, upstream_component_id)
				select now() - n * interval '1 minute', now() - n * interval '1 minute', c.id, r.id, 'http', 'reported', r.service_id
				from service_record r join component c on c.name = replace(r.value, 'R-', 'codec-') and c.name <> 'codec-1', generate_series(1, $1::int) n`, items*5)
			db.Exec(t, `analyze`)
			return func() error {
				n, err := gw.PreviewDeleteComponent(context.Background(), "ucc", all, all, storage.Edits{Components: all, Systems: all})
				if err == nil && n.Components != 39 {
					return fmt.Errorf("%d components lose history, want 39", n.Components)
				}
				return err
			}
		},
	})
	readsNoMore(t, r, "array_agg(distinct l.c")
}

// Deleting a service writes down what each component it reported on loses with
// it (#4369), in one statement however many there are.
func TestQueryCostOfDeletingAServiceWithRecords(t *testing.T) {
	t.Parallel()
	r := querycost.Check(t, querycost.Path{
		Name:         "delete a service whose records are linked",
		Items:        500,
		LogEveryPlan: true,
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			gw, _ := serviceOfRecords(t, db, items, items)
			return func() error {
				return gw.DeleteComponent(context.Background(), "", "ucc", all, all, storage.Edits{Components: all, Systems: all})
			}
		},
	})
	for _, c := range r.Large.Costs {
		if strings.Contains(c.SQL, "insert into value_lost") {
			t.Logf("noting the losses reads %d rows at %d and %d at %d, %d calls", r.Small.Costs[c.SQL].Read, r.Small.Items, c.Read, r.Large.Items, c.Calls)
			if c.JIT > 0 {
				t.Errorf("noting the losses spent %s compiling: it must not be compiled", c.JIT)
			}
		}
	}
}

// Once a link has ended, or a value worked out behind one, what was last seen from
// a service that says nothing here now is let go of. That is asked of the few
// times the owner holds, never of all that it or any other component ever said (#4369).
func TestQueryCostOfLettingGoOfLastSeenTimes(t *testing.T) {
	t.Parallel()
	r := querycost.Check(t, querycost.Path{
		Name:         "look again at a component whose link ended, beside 100 changes an item of others and 100 of its own",
		LogEveryPlan: true,
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			gw, _ := serviceOfRecords(t, db, 2, 2)
			db.Exec(t, `insert into component (name, product_id) select 'other-' || n, (select id from product limit 1) from generate_series(1, $1::int) n`, items)
			db.Exec(t, `insert into property (ts, owner_kind, component_id, property_type_id, instance, value, provenance, source)
				select now() - n * interval '1 minute', 'component', c.id, (select id from property_type where name = 'call-state'), '', to_jsonb(n::text), 'observed', 'http'
				from component c, generate_series(1, 100) n where c.name like 'other-%'`)
			// What codec-1 says of itself is another key.
			db.Exec(t, `insert into property (ts, owner_kind, component_id, property_type_id, instance, value, provenance, source)
				select now() - n * interval '1 minute', 'component', c.id, (select id from property_type where name = 'power-state'), '', to_jsonb(n::text), 'observed', 'http'
				from component c, generate_series(1, $1::int * 100) n where c.name = 'codec-1'`, items)
			db.Exec(t, `insert into property_observed (component_id, property_type_id, instance, provenance, observer, observed_at)
				select c.id, (select id from property_type where name = 'call-state'), '', 'observed', 'http', now() from component c where c.name like 'other-%'`)
			// Nothing codec-2's service said is left. What it said of codec-1 is.
			db.Exec(t, `update manages_relationship set ended_at = now()`)
			db.Exec(t, `delete from property where component_id = (select id from component where name = 'codec-2')`)
			db.Exec(t, `analyze`)
			db.Exec(t, `insert into record_value_move (lane, component_id) select 'rules', id from component where name in ('codec-1', 'codec-2')`)
			return func() error { return gw.SettleRecordValues(context.Background()) }
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var one, two, others int
			if err := db.Conn.QueryRow(context.Background(), `select count(*) filter (where c.name = 'codec-1'), count(*) filter (where c.name = 'codec-2'), count(*) filter (where c.name like 'other-%')
				from property_observed o join component c on c.id = o.component_id`).Scan(&one, &two, &others); err != nil {
				t.Fatal(err)
			}
			if one != 1 || two != 0 || others != items {
				t.Errorf("%d, %d and %d last seen times are left, want 1, 0 and %d", one, two, others, items)
			}
		},
	})
	checked := false
	for sql, c := range r.Large.Costs {
		if !strings.Contains(sql, "delete from property_observed") {
			continue
		}
		checked = true
		if c.Read < 0 || c.Read > 500 {
			t.Errorf("letting go of the times read %d rows beside a history of %d, want under 500\n%s", c.Read, r.Large.Items*200, c.Plan)
		}
	}
	if !checked {
		t.Fatal("no time was let go of: the test proves nothing")
	}
}
