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
	// Each record sent those, as a landing marks it.
	db.Exec(t, `update service_record set sent_value = true`)
	// Ten of its own of each, older than all of those.
	db.Exec(t, `insert into event (ts, owner_kind, component_id, event_type_id, instance, origin, message, provenance, source)
		select now() - interval '90 minutes' - k * interval '1 second', 'component', $1::uuid, (select id from event_type where name = 'rule-fired'), '', 'caught', 'own', 'observed', 'http' from generate_series(1, 10) k`, id)
	db.Exec(t, `insert into log_line (ts, received_at, component_id, source, message)
		select now() - interval '90 minutes' - k * interval '1 second', now() - interval '90 minutes' - k * interval '1 second', $1::uuid, 'http', 'own' from generate_series(1, 10) k`, id)
	db.Exec(t, `analyze`)
	return gw, id
}

// readsNoMore fails when a statement of the path that match picks reads more rows
// at many items than at few.
func readsNoMore(t *testing.T, r querycost.Report, match string) {
	t.Helper()
	found := false
	for sql, large := range r.Large.Costs {
		if !strings.Contains(sql, match) {
			continue
		}
		found = true
		small := r.Small.Costs[sql]
		t.Logf("reads %d rows at %d items and %d at %d: %.90s", small.Read, r.Small.Items, large.Read, r.Large.Items, sql)
		if small.Read < 0 || large.Read < 0 {
			t.Errorf("no plan was logged for %.90s", sql)
		}
		if large.Read > small.Read+small.Read/10+5 {
			t.Errorf("it reads %d rows at %d items and %d at %d: it must not grow\n%s\n%s", small.Read, r.Small.Items, large.Read, r.Large.Items, sql, large.Plan)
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
					lines, err := gw.ListComponentLogs(ctx, "ucc", storage.Trailing(24*time.Hour), page, storage.LogFilter{Unmatched: true})
					if err != nil {
						return err
					}
					e, err := gw.ReportedEvents(ctx, id, storage.Trailing(24*time.Hour), page, all, all)
					if err != nil {
						return err
					}
					l, err := gw.ReportedLogs(ctx, id, storage.Trailing(24*time.Hour), page, storage.LogFilter{}, all)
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

// The count shown before a service's delete asks for one row of each thing it
// linked, never for its history, nor for the history of one it reported nothing
// on.
func TestQueryCostOfPreviewingAServiceDelete(t *testing.T) {
	t.Parallel()
	r := querycost.Check(t, querycost.Path{
		Name:         "count who loses history with a service of 40 records, a change, event and line an item each, beside 10 it reported nothing on",
		LogEveryPlan: true,
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw, id := serviceOfRecords(t, db, 40, 40)
			db.Exec(t, `insert into property (ts, owner_kind, component_id, record_id, property_type_id, instance, value, provenance, source, upstream_component_id)
				select now() - n * interval '1 minute', 'component', s.component_id, s.record_id, (select id from property_type where name = 'call-state'), '', to_jsonb(n::text), 'observed', 'ucc/http', $2::uuid
				from metric_series s, generate_series(1, $1::int) n where s.record_id is not null`, items, id)
			db.Exec(t, `insert into event (ts, owner_kind, component_id, record_id, event_type_id, instance, origin, message, provenance, source, upstream_component_id)
				select now() - n * interval '1 minute', 'component', s.component_id, s.record_id, (select id from event_type where name = 'rule-fired'), '', 'caught', 'reported', 'observed', 'ucc/http', $2::uuid
				from metric_series s, generate_series(1, $1::int) n where s.record_id is not null`, items, id)
			db.Exec(t, `insert into log_line (ts, received_at, component_id, record_id, source, message, upstream_component_id)
				select now() - n * interval '1 minute', now() - n * interval '1 minute', s.component_id, s.record_id, 'http', 'reported', $2::uuid
				from metric_series s, generate_series(1, $1::int) n where s.record_id is not null`, items, id)
			// And ten links to components it reported nothing on, each with 25
			// events and log lines an item of its own.
			db.Exec(t, `insert into component (name, product_id) select 'quiet-' || n, (select id from product where name = 'generic-device') from generate_series(1, 10) n`)
			db.Exec(t, `insert into manages_relationship (upstream_component_id, key_id, value, upstream_instance, downstream_component_id, by)
				select $1::uuid, (select id from property_type where name = 'ucc-room-id'), c.name, c.name, c.id, 'seed' from component c where c.name like 'quiet-%'`, id)
			db.Exec(t, `insert into event (ts, owner_kind, component_id, event_type_id, instance, origin, message, provenance, source)
				select now() - n * interval '1 second', 'component', c.id, (select id from event_type where name = 'rule-fired'), '', 'caught', 'own', 'observed', 'http'
				from component c, generate_series(1, $1::int) n where c.name like 'quiet-%'`, items*25)
			db.Exec(t, `insert into log_line (ts, received_at, component_id, source, message)
				select now() - n * interval '1 second', now() - n * interval '1 second', c.id, 'http', 'own' from component c, generate_series(1, $1::int) n where c.name like 'quiet-%'`, items*25)
			db.Exec(t, `analyze`)
			return func() error {
				n, err := gw.PreviewDeleteComponent(ctx, "ucc", all, all, all)
				if err == nil && n.Components != 40 {
					err = fmt.Errorf("%+v lose history, want 40 components", n)
				}
				return err
			}
		},
	})
	readsNoMore(t, r, "array_agg(distinct l.c::text)")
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

// A landing that lets go of a service's aged records reads only those it can
// let go of: a record that sent a value waits for the record retention
// (PruneRecords), so however many of them have gone quiet, the sweep each
// landing runs reads no more of them (#3820).
func TestQueryCostOfALandingBesideQuietRecordsWithValues(t *testing.T) {
	t.Parallel()
	r := querycost.Check(t, querycost.Path{
		Name:         "land one unmatched record beside quiet records that hold values",
		LogEveryPlan: true,
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw, id := serviceOfRecords(t, db, items, items/2)
			db.Exec(t, `update service_record set heard_at = now() - $1::interval - interval '1 hour'`, storage.UnmatchedMaxAge.String())
			db.Exec(t, `delete from manages_relationship`)
			db.Exec(t, `analyze`)
			return func() error {
				k := storage.IdentityKey{Key: "ucc-room-id", Value: "R-new"}
				now := time.Now().UTC()
				_, err := gw.LandBatch(ctx, storage.IngestBatch{BatchID: "new", Writer: storage.PushWriter(),
					Unmatched: []storage.UnmatchedRecordWrite{{ManagedByID: id, Key: k.Key, Value: k.Value, Count: 1, FirstAt: now, LastAt: now, Keys: []string{"participant-count"}}},
					Fanned: &storage.FannedRows{Writer: storage.FanoutWriter(id), Metrics: []storage.MetricSampleWrite{{OwnerKind: "record",
						Key: "participant-count", Value: 1, Source: "ucc/http", Record: &storage.RecordRef{IdentityKey: k}}}}})
				return err
			}
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var kept int
			if err := db.Conn.QueryRow(context.Background(), `select count(*) from service_record where value like 'R-%' and value <> 'R-new'`).Scan(&kept); err != nil {
				t.Fatal(err)
			}
			if kept != items {
				t.Errorf("%d quiet records with values kept, want all %d", kept, items)
			}
		},
	})
	readsNoMore(t, r, "with aged as")
}

// One slice of the values links left to move reads only its own lane's moves:
// however many moves of another lane wait in the queue (every approved link's
// rules move stays to the end), the read of the next slice stops inside its lane
// (#3820). There are ten records an item, each with a log line move, and five
// rules moves: an index that does not lead with the lane is skipped through
// once for each record, so the pages read are what is held.
func TestQueryCostOfASliceOfValuesBesideOtherLanesMoves(t *testing.T) {
	t.Parallel()
	r := querycost.Check(t, querycost.Path{
		Name:         "move one slice of a record's events beside the rules and log line moves of many links",
		LogEveryPlan: true,
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw, _ := serviceOfRecords(t, db, items*10, items*10)
			release := storage.ExportHoldRecordValues(gw)
			t.Cleanup(release)
			db.Exec(t, `insert into record_value_move (lane, component_id) select 'rules', c.id from component c, generate_series(1, 5) n
				where c.name like 'codec-%' order by n, c.name`)
			// And every record's log lines wait, behind the one record's events.
			db.Exec(t, `insert into record_value_move (lane, record_id, component_id, from_at, until_at)
				select 'log_line', r.id, c.id, now() - interval '1 day', now() from service_record r join component c on c.name = replace(r.value, 'R-', 'codec-')`)
			db.Exec(t, `insert into record_value_move (lane, record_id, component_id, from_at, until_at)
				select 'event', r.id, c.id, now() - interval '1 day', now() from service_record r join component c on c.name = 'codec-1' where r.value = 'R-1'`)
			db.Exec(t, `analyze`)
			return func() error {
				more, err := storage.ExportMoveRecordValues(ctx, gw)
				if err == nil && !more {
					err = fmt.Errorf("found no move to take")
				}
				return err
			}
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var left, rules int
			if err := db.Conn.QueryRow(context.Background(), `select count(*) filter (where lane = 'event'), count(*) filter (where lane <> 'event') from record_value_move`).Scan(&left, &rules); err != nil {
				t.Fatal(err)
			}
			if left != 0 || rules != items*60 {
				t.Errorf("%d event moves and %d others left, want none and %d", left, rules, items*60)
			}
		},
	})
	readsNoMore(t, r, "from record_value_move m where m.lane")
	for sql, large := range r.Large.Costs {
		if !strings.Contains(sql, "from record_value_move m where m.lane") {
			continue
		}
		small := r.Small.Costs[sql]
		if large.Pages/max(large.Calls, 1) > small.Pages/max(small.Calls, 1)+2 {
			t.Errorf("it reads %d pages at %d items and %d at %d: it must not grow\n%s\n%s", small.Pages, r.Small.Items, large.Pages, r.Large.Items, sql, large.Plan)
		}
	}
}
