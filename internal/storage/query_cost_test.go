package storage_test

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest/querycost"
)

// What the paths that run often cost Postgres as the fleet grows (#3707). Each
// runs at two sizes in every test run, and fails when a statement runs once per
// item with no reason given. make query-cost runs them with thousands of items
// and prints the tables for a PR body. Change a query on a path that is not
// here, and the path joins this file.

// A relationship with a fleet of quiet alarms below it is removed: the rule
// sweep checks them all.
func TestQueryCostOfCheckingAlarmsBelowARemovedRelationship(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name: "check the quiet alarms below a removed relationship",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx, all := context.Background(), scope.Set{All: true}
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into component (name, product_id) select n, (select id from product limit 1) from unnest(array['core', 'access']) n`)
			db.Exec(t, `insert into component (name, product_id) select 'leaf-' || n, (select id from product limit 1) from generate_series(1, $1::int) n`, items)
			db.Exec(t, `insert into component_dependency (component_id, upstream_id, kind)
				select c.id, u.id, 'path' from component c join component u on u.name = case when c.name = 'access' then 'core' else 'access' end
				where c.name = 'access' or c.name like 'leaf-%'`)
			db.Exec(t, unreachableSQL, `core`)
			db.Exec(t, unreachableSQL, `leaf-%`)
			db.Exec(t, `update alarm set root_alarm_id = (select a.id from alarm a join component c on c.id = a.component_id where c.name = 'core')
				where component_id in (select id from component where name like 'leaf-%')`)
			if err := gw.DeleteComponentDependency(ctx, "", "access", "path", "core", all, all); err != nil {
				t.Fatal(err)
			}
			return func() error { return gw.ExportRecheckRoots(ctx) }
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var moved int
			if err := db.Conn.QueryRow(context.Background(), `select count(*) from alarm where root_gone`).Scan(&moved); err != nil {
				t.Fatal(err)
			}
			if moved != items {
				t.Errorf("the sweep dropped the root of %d alarms, want %d", moved, items)
			}
		},
	})
}

// unreachableSQL opens a Reachability lost alarm, as the shipped rule raises
// it, on every component whose name is like $1.
const unreachableSQL = `insert into alarm (owner_kind, component_id, severity, message, dedup_key, raised_by_rule_id)
	select 'component', c.id, 'high', 'down', 'rule:' || r.id || ':tcp', r.id from component c, component_event_rule r
	where c.name like $1 and r.name = 'reachability-lost'`

// A switch stops answering above a fleet of open alarms, each already grouped
// under the smaller switch between: its one raise moves them all.
func TestQueryCostOfAnOutageMovingTheAlarmsBelowIt(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name: "an outage moves the open alarms below it",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into component (name, product_id) select n, (select id from product limit 1) from unnest(array['core', 'access']) n`)
			db.Exec(t, `insert into component (name, product_id) select 'leaf-' || n, (select id from product limit 1) from generate_series(1, $1::int) n`, items)
			db.Exec(t, `insert into component_dependency (component_id, upstream_id, kind)
				select c.id, u.id, 'path' from component c join component u on u.name = case when c.name = 'access' then 'core' else 'access' end
				where c.name = 'access' or c.name like 'leaf-%'`)
			db.Exec(t, unreachableSQL, `access`)
			db.Exec(t, unreachableSQL, `leaf-%`)
			db.Exec(t, `update alarm set root_alarm_id = (select a.id from alarm a join component c on c.id = a.component_id where c.name = 'access')
				where component_id in (select id from component where name like 'leaf-%')`)
			db.Exec(t, unreachableSQL, `core`)
			var core string
			if err := db.Conn.QueryRow(ctx, `select a.id::text from alarm a join component c on c.id = a.component_id where c.name = 'core'`).Scan(&core); err != nil {
				t.Fatal(err)
			}
			return func() error { return gw.ExportRootRound(ctx, core) }
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var moved int
			if err := db.Conn.QueryRow(context.Background(), `select count(*) from alarm a join alarm r on r.id = a.root_alarm_id
				join component c on c.id = r.component_id where c.name = 'core'`).Scan(&moved); err != nil {
				t.Fatal(err)
			}
			if moved != items+1 {
				t.Errorf("the core switch's outage took in %d alarms, want %d", moved, items+1)
			}
		},
	})
}

// recordsLanded is how many records one push of landSharePath names, and
// recordsPerItem how many its service has for each item: thousands at the
// larger size.
const (
	recordsLanded  = 60
	recordsPerItem = 20
)

// landSharePath lands a push of recordsLanded components' values, one metric a
// component rule and a system rule both read and one property, from a service
// of recordsPerItem records an item (#3820). With kept, each component is a record the
// service keeps the values under; without, the same values are the
// components' own, which is what a record's values are measured against.
func landSharePath(name string, kept bool) querycost.Path {
	const landed = `select count(*) from ` + storagetest.MetricRows + ` m where m.value = 1`
	return querycost.Path{
		Name:         name,
		LocksPerItem: "a landing locks what it lands, the same at both sizes",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx, all := context.Background(), scope.Set{All: true}
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			records := recordsPerItem * items
			db.Exec(t, `insert into component (name, product_id) values ('ucc', (select id from product where name = 'generic-service'))`)
			db.Exec(t, `insert into component (name, product_id) select 'codec-' || n, (select id from product limit 1) from generate_series(1, $1::int) n`, records)
			db.Exec(t, `insert into manages_relationship (upstream_component_id, key_id, value, upstream_instance, downstream_component_id, by)
				select u.id, (select id from property_type where name = 'ucc-room-id'), 'R-' || n, 'R-' || n, c.id, 'seed'
				from generate_series(1, $1::int) n cross join (select id from component where name = 'ucc') u join component c on c.name = 'codec-' || n`, records)
			for _, kind := range []string{rules.OwnerComponent, rules.OwnerSystem} {
				if _, err := gw.CreateCalcRule(ctx, "", storage.CalcRuleSpec{ComponentRead: all, Name: "cost-" + kind, OwnerKind: kind,
					Inputs: []rules.CalcInput{{Alias: "t", Key: "participant-count"}}, Reduce: rules.CalcReduce{Expr: "max(t)"}, OutputKey: "booking-count"}, all); err != nil {
					t.Fatal(err)
				}
			}
			// Each component fills a slot of a system of its own, and both rules
			// are bound, so both landing marks compare every value.
			db.Exec(t, `insert into standard (name) values ('cost-std')`)
			db.Exec(t, `insert into system_slot (owner_kind, name, standard_id) select 'standard', 'seat', id from standard where name = 'cost-std'`)
			db.Exec(t, `insert into system (name, standard_id) select replace(c.name, 'codec', 'sys'), (select id from standard where name = 'cost-std') from component c where c.name like 'codec-%'`)
			db.Exec(t, `with m as (insert into membership_relationship (upstream_component_id, downstream_system_id, by)
					select c.id, s.id, 'seed' from component c join system s on s.name = replace(c.name, 'codec', 'sys') where c.name like 'codec-%' returning id, downstream_system_id)
				insert into slot_fill (system_id, slot_id, position, membership_relationship_id) select m.downstream_system_id, sl.id, 1, m.id from m, system_slot sl where sl.name = 'seat'`)
			db.Exec(t, `insert into component_calc_rule_binding (rule_id, product_id) select r.id, (select product_id from component where name = 'codec-1') from component_calc_rule r where r.name = 'cost-component'`)
			db.Exec(t, `insert into system_calc_rule_binding (rule_id, standard_id) select r.id, (select id from standard where name = 'cost-std') from system_calc_rule r where r.name = 'cost-system'`)
			// An event rule reads the metric too; the server's pipeline evaluates it,
			// so the landing only marks.
			if _, err := gw.CreateEventRule(ctx, "", storage.EventRuleSpec{FireEventType: "rule-fired", Name: "cost-many", SampleKey: "participant-count",
				Fire: criteria("gt", 100), Severity: "warning", Message: "many"}, all); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into component_event_rule_binding (rule_id, product_id) select r.id, (select product_id from component where name = 'codec-1') from component_event_rule r where r.name = 'cost-many'`)
			gw.EventKicks()
			var service, key string
			if err := db.Conn.QueryRow(ctx, `select (select id::text from component where name = 'ucc'), (select id::text from property_type where name = 'ucc-room-id')`).Scan(&service, &key); err != nil {
				t.Fatal(err)
			}
			rows, err := db.Conn.Query(ctx, `select downstream_component_id::text, id::text, value from manages_relationship order by substr(value, 3)::int`)
			if err != nil {
				t.Fatal(err)
			}
			type link struct{ Component, ID, Value string }
			links, err := pgx.CollectRows(rows, pgx.RowToStructByPos[link])
			if err != nil {
				t.Fatal(err)
			}
			land := func(batch string, links []link, v float64) error {
				b := storage.IngestBatch{BatchID: batch, Writer: storage.PushWriter()}
				for _, l := range links {
					m := storage.MetricSampleWrite{OwnerKind: "component", OwnerID: l.Component, Key: "participant-count", Value: v, Source: "http", TS: time.Now().UTC()}
					if kept {
						m.OwnerID, m.Instance, m.Record = service, storage.RecordInstance(key, l.Value, ""), &storage.KeptRecord{Relationship: l.ID}
					}
					b.Metrics = append(b.Metrics, m)
					b.Properties = append(b.Properties, storage.PropertySampleWrite{OwnerKind: m.OwnerKind, OwnerID: m.OwnerID, Key: "call-state",
						Instance: m.Instance, Value: fmt.Sprintf("s%v", v), Source: m.Source, TS: m.TS, Record: m.Record})
				}
				_, err := gw.LandBatch(ctx, b)
				return err
			}
			// Every record has reported before, so the push measured is an
			// ordinary later one with nothing new in it.
			if err := land("first", links, 1); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `delete from component_event_due`)
			return func() error {
				// As with statistics from a time few relationships were live:
				// Postgres then takes the live ones for a handful, and a read that
				// lets it start from them reads every one.
				if _, err := db.Conn.Exec(ctx, `update pg_statistic s set stanullfrac = 0 from pg_attribute a
					where a.attrelid = s.starelid and a.attnum = s.staattnum and s.starelid = 'public.manages_relationship'::regclass and a.attname = 'ended_at'`); err != nil {
					return err
				}
				return land("second", links[:recordsLanded], 1)
			}
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var n int
			if err := db.Conn.QueryRow(context.Background(), landed).Scan(&n); err != nil {
				t.Fatal(err)
			}
			if want := recordsPerItem*items + recordsLanded; n != want {
				t.Errorf("%d values landed, want %d", n, want)
			}
			if err := db.Conn.QueryRow(context.Background(), `select count(*) from component_event_due where lane = 'metric'`).Scan(&n); err != nil {
				t.Fatal(err)
			}
			if n != 0 {
				t.Errorf("%d event due marks for values that did not change, want none", n)
			}
		},
	}
}

// A push names a few of a large service's records, and costs by what it names:
// no statement of it reads more pages because the service has thousands of
// records, and finding whether a record's value moved reads no more than
// finding it for a component's own.
func TestQueryCostOfLandingAFewRecordsOfALargeService(t *testing.T) {
	t.Parallel()
	kept := querycost.Check(t, landSharePath("land 60 records of a large service", true))
	own := querycost.Check(t, landSharePath("land the same values as the components' own", false))
	pages := func(r querycost.Run, part string) (n, calls int64) {
		for sql, c := range r.Costs {
			if strings.Contains(strings.Join(strings.Fields(sql), " "), part) {
				n, calls = n+c.Pages, calls+c.Calls
			}
		}
		return n, calls
	}
	for sql, large := range kept.Large.Costs {
		if small := kept.Small.Costs[sql]; large.Pages > 2*small.Pages+100 {
			t.Errorf("%d pages with %d records and %d with %d: it reads the service, not the push: %.200s",
				small.Pages, recordsPerItem*kept.Small.Items, large.Pages, recordsPerItem*kept.Large.Items, strings.Join(strings.Fields(sql), " "))
		}
	}
	for _, part := range []string{"::text, sc.name", "moved(component_id", "insert into kept_record", "insert into component_event_due"} {
		small, _ := pages(kept.Small, part)
		large, calls := pages(kept.Large, part)
		ownPages, _ := pages(own.Large, part)
		t.Logf("%q: %d pages with %d records, %d with %d in %d calls; %d for the components' own", part, small, recordsPerItem*kept.Small.Items, large, recordsPerItem*kept.Large.Items, calls, ownPages)
	}
	moved, calls := pages(kept.Large, "moved(component_id")
	if ownMoved, _ := pages(own.Large, "moved(component_id"); calls != 2 || moved > ownMoved+ownMoved/10 {
		t.Errorf("finding whether the values moved read %d pages in %d calls, want 2 calls and the %d a component's own values read", moved, calls, ownMoved)
	}
	due, calls := pages(kept.Large, "insert into component_event_due")
	if ownDue, _ := pages(own.Large, "insert into component_event_due"); calls == 0 || due > ownDue+ownDue/10 {
		t.Errorf("finding which values the event rules need read %d pages in %d calls, want the %d a component's own values read", due, calls, ownDue)
	}
	if _, calls := pages(kept.Large, "insert into kept_record"); calls != 1 {
		t.Errorf("a push noted its records %d times, want once", calls)
	}
}

// landRecordsPath lands one batch of a service's records, one value of each
// lane per record: the ingest path every UCC platform poll and webhook takes
// (#3633). Half the records are about components and half about systems. With
// matched false no record has a relationship, so all of them are kept as
// unmatched records. With compared the service's driver matches records
// (#3760), so each brings its compared fields, the same in both batches.
func landRecordsPath(name string, matched, compared bool) querycost.Path {
	const service, key = "ucc", "ucc-room-id"
	return querycost.Path{
		Name:         name,
		LocksPerItem: "a property value is written under its owner's own lock (ADR-1747), and each record here has an owner of its own",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into component (name, product_id) values ($1, (select id from product limit 1))`, service)
			db.Exec(t, `insert into component (name, product_id) select 'codec-' || n, (select id from product limit 1) from generate_series(1, $1::int, 2) n`, items)
			db.Exec(t, `insert into system (name) select 'room-' || n from generate_series(2, $1::int, 2) n`, items)
			if matched {
				db.Exec(t, `insert into manages_relationship (upstream_component_id, key_id, value, upstream_instance, downstream_component_id, downstream_system_id, by)
					select u.id, (select id from property_type where name = $2), 'R-' || n, 'R-' || n, c.id, s.id, 'seed'
					from generate_series(1, $1::int) n cross join (select id from component where name = $3) u
					left join component c on c.name = 'codec-' || n left join system s on s.name = 'room-' || n`, items, key, service)
			}
			if compared {
				matchingService(t, db, gw, service)
			}
			var id string
			if err := db.Conn.QueryRow(ctx, `select id::text from component where name = $1`, service).Scan(&id); err != nil {
				t.Fatal(err)
			}
			keys := make([]storage.IdentityKey, items)
			for n := range keys {
				keys[n] = storage.IdentityKey{Key: key, Value: fmt.Sprintf("R-%d", n+1)}
			}
			land := func(batch string, v float64) error {
				res, err := gw.ResolveRecordOwners(ctx, map[string][]storage.IdentityKey{id: keys})
				if err != nil {
					return err
				}
				b := storage.IngestBatch{BatchID: batch, Writer: storage.PushWriter()}
				f := &storage.FannedRows{Writer: storage.FanoutWriter(id)}
				now := time.Now().UTC()
				for _, k := range keys {
					if compared {
						b.Records = append(b.Records, storage.ServiceRecordWrite{ServiceID: id, Key: k.Key, Value: k.Value,
							Fields: map[string]string{"ucc-room-id": k.Value, "serial-number": "SN-" + k.Value}})
					}
					o, ok := res[id].Owners[k]
					if !ok {
						b.Unmatched = append(b.Unmatched, storage.UnmatchedRecordWrite{ManagedByID: id, Key: k.Key, Value: k.Value, Count: 2, FirstAt: now, LastAt: now, Keys: []string{"participant-count"}})
						continue
					}
					f.Relationships = append(f.Relationships, o.RelationshipID)
					f.Metrics = append(f.Metrics, storage.MetricSampleWrite{OwnerKind: o.Kind, OwnerID: o.ID, Key: "participant-count", Value: v, Source: service + "/http"})
					f.Properties = append(f.Properties, storage.PropertySampleWrite{OwnerKind: o.Kind, OwnerID: o.ID, Key: "call-state", Value: fmt.Sprintf("s%v", v), Source: service + "/http"})
				}
				if len(f.Metrics) > 0 {
					b.Fanned = f
				}
				_, err = gw.LandBatch(ctx, b)
				return err
			}
			// The first batch makes the series, so the one measured is an
			// ordinary later one. Its stamps are put back a minute, as they are
			// between two polls.
			if err := land("first", 1); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `update manages_relationship_live set last_reported_at = now() - interval '1 minute'`)
			db.Exec(t, `delete from match_due`)
			// As many records again as the batch names, not heard for longer
			// than the unmatched list keeps one: the landing lets them go.
			if compared && !matched {
				db.Exec(t, `insert into service_record (service_id, key_id, value, heard_at)
					select $1::uuid, (select id from property_type where name = $2), 'old-' || n, now() - $4::interval - interval '1 hour'
					from generate_series(1, $3::int) n`, id, key, items, storage.UnmatchedMaxAge.String())
			}
			return func() error { return land("second", 2) }
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			ctx := context.Background()
			var landed, unmatched int
			if err := db.Conn.QueryRow(ctx, `select count(*) from property where value = '"s2"'`).Scan(&landed); err != nil {
				t.Fatal(err)
			}
			if err := db.Conn.QueryRow(ctx, `select count(*) from unmatched_record`).Scan(&unmatched); err != nil {
				t.Fatal(err)
			}
			wantLanded, wantUnmatched := items, 0
			if !matched {
				wantLanded, wantUnmatched = 0, min(items, storage.UnmatchedBound)
			}
			if compared {
				var kept, due int
				if err := db.Conn.QueryRow(ctx, `select (select count(*) from service_record_field), (select count(*) from match_due)`).Scan(&kept, &due); err != nil {
					t.Fatal(err)
				}
				// Every record keeps what it says, past the unmatched list's
				// bound too, and the aged ones went, a batch at a time.
				var aged int
				if err := db.Conn.QueryRow(ctx, `select count(*) from service_record where value like 'old-%'`).Scan(&aged); err != nil {
					t.Fatal(err)
				}
				wantAged := 0
				if !matched {
					wantAged = max(0, items-storage.ServiceRecordAgeBatch)
				}
				if kept != 2*items || due != 0 || aged != wantAged {
					t.Errorf("%d fields kept, %d records due a match again and %d aged ones left, want %d, none and %d", kept, due, aged, 2*items, wantAged)
				}
			}
			if landed != wantLanded || unmatched != wantUnmatched {
				t.Errorf("%d values landed and %d records are unmatched, want %d and %d", landed, unmatched, wantLanded, wantUnmatched)
			}
		},
	}
}

// A service's poll lands on what its records are about, half of them
// components.
func TestQueryCostOfLandingMatchedRecords(t *testing.T) {
	t.Parallel()
	querycost.Check(t, landRecordsPath("land a service's batch, every record with a relationship", true, false))
}

// A service's batch of records no relationship names.
func TestQueryCostOfLandingUnmatchedRecords(t *testing.T) {
	t.Parallel()
	querycost.Check(t, landRecordsPath("land a service's batch, every record unmatched", false, false))
}

// The same two batches from a service whose driver matches records: what a
// poll pays to find that no compared field changed.
func TestQueryCostOfLandingComparedRecords(t *testing.T) {
	t.Parallel()
	querycost.Check(t, landRecordsPath("land a service's batch, every record with a relationship and unchanged compared fields", true, true))
	querycost.Check(t, landRecordsPath("land a service's batch, every record unmatched with unchanged compared fields", false, true))
}

// matchingService makes a component an instance of a product whose driver
// matches records.
func matchingService(t testing.TB, db *querycost.DB, gw *storage.PG, service string) {
	t.Helper()
	name := "platform"
	if _, err := gw.CreateDriver(context.Background(), "", storage.Driver{Name: name, Label: name, Version: "1.0.0", Spec: []byte(matchingSpec)}); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateProduct(context.Background(), "", storage.Product{Name: name, Label: name, Kind: string(storage.ProductService), DriverID: &name, ComponentType: "display"}); err != nil {
		t.Fatal(err)
	}
	db.Exec(t, `update component set product_id = (select id from product where name = $1) where name = $2`, name, service)
}

// A new platform's whole list is matched at once, in a fleet of 5,000 other
// components with serial numbers: the pass looks each value up and never walks
// the fleet. When every record and as many components all say one value, such
// as N/A, the pass still reads in step with the items: a record looked up
// against every component (a cross product) would read a hundred times more
// at ten times the items, which no count of calls can see.
func TestQueryCostOfMatchingRecords(t *testing.T) {
	t.Parallel()
	querycost.Check(t, matchCostPath("match a service's records to components and link them", false))
	shared := querycost.Check(t, matchCostPath("match a service's records that all say one value many components say too", true))
	pages := func(r querycost.Run) (n int64) {
		for _, c := range r.Costs {
			n += c.Pages
		}
		return n
	}
	// In step is about ten times the pages at ten times the items; a cross
	// product is about a hundred times. Three times in step is the line.
	small, large, grew := pages(shared.Small), pages(shared.Large), int64(shared.Large.Items/max(shared.Small.Items, 1))
	t.Logf("one shared value: %d pages for %d items, %d for %d", small, shared.Small.Items, large, shared.Large.Items)
	if large > 3*grew*small {
		t.Errorf("one shared value: the pass read %d pages for %d items and %d for %d, more than in step with the items",
			small, shared.Small.Items, large, shared.Large.Items)
	}
}

// matchCostPath is a service's records waiting to be matched against a fleet
// of 5,000 components. Shared, every record says N/A, and so do as many
// components as there are records, so none can link.
func matchCostPath(name string, shared bool) querycost.Path {
	return querycost.Path{
		Name: name,
		// A round is up to matchMarksAtOnce records, so its locks are taken once
		// a round, not once a record: more items are more rounds.
		PerItem: map[string]string{
			"select pg_advisory_xact_lock": "each round takes the pass's lock and, when it links a component, the manages lock a person's link takes too (#3760), so the loop check reads a settled set; a round is up to a thousand records",
		},
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into location (name, location_type) values ('north', (select id from location_type where name = 'campus'))`)
			db.Exec(t, `insert into component (name, product_id, location_id) select n, (select id from product where name = 'generic-device'), (select id from location) from unnest(array['ucc']) n`)
			db.Exec(t, `insert into component (name, product_id, location_id) select 'codec-' || n, (select id from product where name = 'generic-device'), (select id from location) from generate_series(1, 5000) n`)
			matchingService(t, db, gw, "ucc")
			db.Exec(t, `insert into property (ts, owner_kind, component_id, property_type_id, value, provenance, source)
				select now(), 'component', id, (select id from property_type where name = 'serial-number'),
					to_jsonb(case when $1 and substr(name, 7)::int <= $2 then 'N/A' else 'SN-' || substr(name, 7) end), 'observed', 'snmp'
				from component where name like 'codec-%'`, shared, items)
			db.Exec(t, `insert into unmatched_record (upstream_component_id, key_id, value, heard_count, first_heard_at, last_heard_at)
				select (select id from component where name = 'ucc'), (select id from property_type where name = 'ucc-device-id'), 'd' || n, 1, now(), now() from generate_series(1, $1::int) n`, items)
			db.Exec(t, `insert into service_record (service_id, key_id, value) select upstream_component_id, key_id, value from unmatched_record`)
			db.Exec(t, `delete from match_due`)
			db.Exec(t, `insert into service_record_field (service_id, key_id, value, property_type_id, compared, said_value)
				select upstream_component_id, key_id, value, (select id from property_type where name = 'serial-number'), true,
					case when $1 then 'N/A' else 'SN-' || substr(value, 2) end from unmatched_record`, shared)
			db.Exec(t, `update match_key set refilled = true`)
			for _, table := range []string{"component", "match_value", "service_record", "service_record_field", "unmatched_record", "match_due", "manages_relationship"} {
				db.Exec(t, `analyze `+table)
			}
			return func() error { _, err := gw.MatchRecords(ctx); return err }
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var linked, several, due int
			if err := db.Conn.QueryRow(context.Background(), `select (select count(*) from manages_relationship where by = 'match' and ended_at is null),
				(select count(*) from service_record where outcome = 'several'), (select count(*) from match_due)`).Scan(&linked, &several, &due); err != nil {
				t.Fatal(err)
			}
			want, wantSeveral := items, 0
			if shared {
				want, wantSeveral = 0, items
			}
			if linked != want || several != wantSeveral || due != 0 {
				t.Errorf("linked %d records, found several for %d and left %d marks, want %d, %d and none", linked, several, due, want, wantSeveral)
			}
		},
	}
}

// managedReboots fills db with items codecs, each managed by one platform as
// its own record and read by another outpost, and a reboot of each sent
// through the platform, its first delivery gone silent.
func managedReboots(t testing.TB, db *querycost.DB, items int) *storage.PG {
	ctx, all := context.Background(), scope.Set{All: true}
	gw := db.Gateway(t)
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	for _, o := range []string{"cloud", "site"} {
		if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: o}, all, all); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"rig-reboot", "rig-set-volume", "set-device-mute"} {
		spec := storage.CommandTypeSpec{Name: name}
		switch name {
		case "rig-set-volume":
			spec.TargetMetricType, spec.SettleWindowSeconds, spec.ValueParam = "volume", 15, "level"
			spec.ParamsSchema = []byte(`{"type":"object","required":["level"],"properties":{"level":{"type":"number"}}}`)
		case "set-device-mute":
			spec.TargetPropertyType, spec.SettleWindowSeconds = "mute", 15
		}
		if _, err := gw.CreateCommandType(ctx, "", spec); err != nil {
			t.Fatal(err)
		}
	}
	for name, spec := range map[string]string{"ucc-proto": uccSpec, "codec-proto": codecSpec} {
		if _, err := gw.CreateDriver(ctx, "", storage.Driver{Name: name, Label: name, Version: "1.0.0", Spec: []byte(spec)}); err != nil {
			t.Fatal(err)
		}
	}
	db.Exec(t, `insert into component (name, product_id) select 'ucc', (select id from product limit 1)`)
	db.Exec(t, `insert into component (name, product_id) select 'codec-' || n, (select id from product limit 1) from generate_series(1, $1::int) n`, items)
	db.Exec(t, `insert into endpoint (name, transport, component, outpost_id, driver_id, params)
		select 'tcp', 'tcp', c.id, (select user_id from outpost where name = case when c.name = 'ucc' then 'cloud' else 'site' end),
			(select id from driver where name = case when c.name = 'ucc' then 'ucc-proto' else 'codec-proto' end), '{"target": "10.0.0.1:1"}'
		from component c where c.name = 'ucc' or c.name like 'codec-%'`)
	db.Exec(t, `insert into manages_relationship (upstream_component_id, upstream_instance, downstream_component_id, key_id, value, by)
		select (select id from component where name = 'ucc'), 'D-' || name, id, (select id from property_type where name = 'ucc-room-id'), 'D-' || name, 'seed'
		from component where name like 'codec-%'`)
	db.Exec(t, `insert into command (owner_kind, component_id, command_type_id, instance, status, dispatched_at, first_dispatched_at, delivery_count,
			relationship_type, relationship_id, target_kind, target_id, via_component_id)
		select 'component', r.downstream_component_id, (select id from command_type where name = 'reboot'), '', 'issued', now() - interval '1 minute', now() - interval '1 minute', 1,
			'management', r.id, 'component', r.downstream_component_id, r.upstream_component_id
		from manages_relationship r`)
	return gw
}

// A platform's outpost pulls a reboot of every codec the platform manages
// (#3633), each held by the server as it goes.
func TestQueryCostOfPullingManagedReboots(t *testing.T) {
	t.Parallel()
	var pulled int
	querycost.Check(t, querycost.Path{
		Name: "pull a reboot of every component a platform manages",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			gw := managedReboots(t, db, items)
			return func() error {
				got, err := gw.PendingOutpostCommands(context.Background(), "cloud")
				pulled = len(got)
				return err
			}
		},
		LocksPerItem: "each command delivered is claimed by a row lock, so no second pull delivers it",
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var held int
			if err := db.Conn.QueryRow(context.Background(), `select count(*) from command_hold`).Scan(&held); err != nil {
				t.Fatal(err)
			}
			if pulled != items || held != items {
				t.Errorf("pulled %d and held %d, want %d of each", pulled, held, items)
			}
		},
	})
}

// The settlement sweep ends the hold of every codec that is back.
func TestQueryCostOfEndingCommandHolds(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name: "end the holds of every component that is back up",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			gw := managedReboots(t, db, items)
			db.Exec(t, `insert into command_hold (command_id, component_id) select id, component_id from command`)
			db.Exec(t, `update command set executed_at = now() - interval '30 seconds'`)
			db.Exec(t, `insert into property (ts, owner_kind, component_id, property_type_id, instance, value, provenance, source)
				select now() - s.ago, 'component', c.id, (select id from property_type where name = 'endpoint-reachable'), 'tcp', to_jsonb(s.v), 'observed', 'tcp'
				from component c cross join (values ('down', interval '20 seconds'), ('up', interval '5 seconds')) s(v, ago) where c.name like 'codec-%'`)
			return func() error { return gw.ExportEndCommandHolds(context.Background()) }
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var ended int
			if err := db.Conn.QueryRow(context.Background(), `select count(*) from command_hold where ended_at is not null`).Scan(&ended); err != nil {
				t.Fatal(err)
			}
			if ended != items {
				t.Errorf("ended %d holds, want %d", ended, items)
			}
		},
	})
}

// Many snoozes run out at the same moment: the sweep ends each in its own
// transaction and names the systems whose pages list the alarm (#3722).
func TestQueryCostOfEndingExpiredSnoozes(t *testing.T) {
	t.Parallel()
	// One transaction per alarm, so a snooze somebody is changing right now
	// holds up only itself.
	const own = "each snooze ends in its own transaction"
	querycost.Check(t, querycost.Path{
		Name: "end the snoozes that ran out",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into component (name, product_id) select 'leaf-' || n, (select id from product limit 1) from generate_series(1, $1::int) n`, items)
			db.Exec(t, `insert into system (name) select 'room-' || n from generate_series(1, $1::int) n`, items/10)
			db.Exec(t, `insert into membership_relationship (downstream_system_id, upstream_component_id, by)
				select y.id, c.id, 'hand' from component c join system y on y.name = 'room-' || (1 + substr(c.name, 6)::int % $1::int)`, items/10)
			db.Exec(t, `insert into alarm (owner_kind, component_id, severity, message, dedup_key)
				select 'component', id, 'high', 'down', 'hand' from component`)
			db.Exec(t, `insert into alarm_snooze (component_id, dedup_key, snoozed_until)
				select id, 'hand', now() - interval '1 minute' from component`)
			return func() error {
				_, err := gw.EndExpiredSnoozes(ctx, items)
				return err
			}
		},
		PerItem: map[string]string{
			"select $3 from alarm_snooze":                              own,
			"with lockable_rule as":                                    own,
			"select id::text from alarm where":                         own,
			"delete from alarm_snooze where":                           own,
			"from membership_relationship where upstream_component_id": own,
			"from unnest($1::uuid[]) as t(o) where":                    own,
			"advisory_xact_lock(hashtextextended(":                     own,
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var left int
			if err := db.Conn.QueryRow(context.Background(), `select count(*) from alarm_snooze`).Scan(&left); err != nil {
				t.Fatal(err)
			}
			if left != 0 {
				t.Errorf("%d of %d expired snoozes are still there", left, items)
			}
		},
	})
}

// A service pushes a record for each system of a large fleet (#3633), each
// landing through the manages relationship for its record key, as the bus
// lands it: one read places them all, one transaction lands them.
func TestQueryCostOfLandingAServicesRecords(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name:         "land a push of one record per system",
		LocksPerItem: "the first report of a record writes its presence (live) as a property value under its owner's own lock (ADR-1747), and each record here has an owner of its own",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into component (name, product_id) select 'bookings', id from product where name = 'generic-service'`)
			db.Exec(t, `insert into system (name) select 'sys-' || n from generate_series(1, $1::int) n`, items)
			db.Exec(t, `insert into manages_relationship (upstream_component_id, upstream_instance, downstream_system_id, key_id, value, by)
				select c.id, s.name, s.id, k.id, s.name, 'seed' from component c, system s, property_type k
				where c.name = 'bookings' and s.name like 'sys-%' and k.name = 'ucc-room-id'`)
			db.Exec(t, `analyze`)
			var service string
			if err := db.Conn.QueryRow(ctx, `select id::text from component where name = 'bookings'`).Scan(&service); err != nil {
				t.Fatal(err)
			}
			keys := make([]storage.IdentityKey, items)
			for i := range keys {
				keys[i] = storage.IdentityKey{Key: "ucc-room-id", Value: fmt.Sprintf("sys-%d", i+1)}
			}
			at := time.Now().UTC()
			return func() error {
				found, err := gw.ResolveRecordOwners(ctx, map[string][]storage.IdentityKey{service: keys})
				if err != nil {
					return err
				}
				fanned := storage.FannedRows{Writer: storage.FanoutWriter(service)}
				for i, k := range keys {
					o, ok := found[service].Owners[k]
					if !ok {
						return fmt.Errorf("record %s matched no relationship", k.Value)
					}
					fanned.Relationships = append(fanned.Relationships, o.RelationshipID)
					fanned.Metrics = append(fanned.Metrics, storage.MetricSampleWrite{OwnerKind: o.Kind, OwnerID: o.ID,
						Key: "booking-count", Value: float64(i % 7), TS: at, Source: "bookings/push"})
				}
				_, err = gw.LandBatch(ctx, storage.IngestBatch{BatchID: "og.push.records.1", Writer: storage.PushWriter(),
					Fanned: &fanned, PushedBy: service})
				return err
			}
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var landed, heard int
			if err := db.Conn.QueryRow(context.Background(), `select (select count(*) from `+storagetest.MetricRows+` m where m.system_id is not null),
				(select count(*) from component_push_live)`).Scan(&landed, &heard); err != nil {
				t.Fatal(err)
			}
			if landed != items || heard != 1 {
				t.Errorf("landed %d values and stamped %d services heard, want %d and 1", landed, heard, items)
			}
		},
	})
}

// A service lists its records of a large fleet, and half of them are gone from
// the list (#3633). One complete read marks every record it left out, and
// writes the presence of each, in sets and not one record at a time.
func TestQueryCostOfACompleteReadOfAServicesList(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name:         "land a complete read that leaves half the records out",
		LocksPerItem: "the presence of a record is written as a property value under its owner's own lock (ADR-1747), and each record here has an owner of its own",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into component (name, product_id) select 'bookings', id from product where name = 'generic-service'`)
			db.Exec(t, `insert into system (name) select 'sys-' || n from generate_series(1, $1::int) n`, items)
			db.Exec(t, `insert into manages_relationship (upstream_component_id, upstream_instance, downstream_system_id, key_id, value, by)
				select c.id, s.name, s.id, k.id, s.name, 'seed' from component c, system s, property_type k
				where c.name = 'bookings' and s.name like 'sys-%' and k.name = 'ucc-room-id'`)
			db.Exec(t, `insert into manages_relationship_live (relationship_id, last_reported_at) select id, now() from manages_relationship`)
			db.Exec(t, `analyze`)
			var service string
			if err := db.Conn.QueryRow(ctx, `select id::text from component where name = 'bookings'`).Scan(&service); err != nil {
				t.Fatal(err)
			}
			listed := make([]string, 0, items/2)
			for i := 1; i <= items; i += 2 {
				listed = append(listed, fmt.Sprintf("sys-%d", i))
			}
			return func() error {
				_, err := gw.LandBatch(ctx, storage.IngestBatch{BatchID: "og.read.records.1",
					Groups: []storage.IngestGroup{{Writer: storage.OutpostWriter(service, "ep"),
						RecordRead: &storage.RecordReadWrite{Key: "ucc-room-id", Values: listed}}}})
				return err
			}
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var missing, written int
			if err := db.Conn.QueryRow(context.Background(), `select
				(select count(*) from manages_relationship_live where missing_since is not null),
				(select count(*) from manages_relationship_live where presence_written = 'missing')`).Scan(&missing, &written); err != nil {
				t.Fatal(err)
			}
			if want := items / 2; missing != want || written != want {
				t.Errorf("%d records marked missing and %d written, want %d of %d", missing, written, want, items)
			}
		},
	})
}

// The server clock's pass finds the records not reported for their record_every
// across a large fleet (#3633): one set of statements, however many records.
func TestQueryCostOfThePassOverRecordsNotReportedInTime(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name:         "mark the records not reported in time",
		LocksPerItem: "the presence of a record is written as a property value under its owner's own lock (ADR-1747), and each record here has an owner of its own",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			spec := `{"version": 1, "provides": [{"type": "manages", "instances": "records", "for": "system",
				"values": ["booking-count"], "record_key": {"key": "ucc-room-id", "unique": true}, "record_every": "10m"}]}`
			if _, err := gw.CreateDriver(ctx, "", storage.Driver{Name: "listing", Label: "Listing", Version: "1.0.0", Spec: []byte(spec)}); err != nil {
				t.Fatal(err)
			}
			driver := "listing"
			if _, err := gw.CreateProduct(ctx, "", storage.Product{Name: "listing", Label: "Listing", Kind: string(storage.ProductService),
				DriverID: &driver, ComponentType: "display"}); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into component (name, product_id) select 'bookings', id from product where name = 'listing'`)
			db.Exec(t, `insert into system (name) select 'sys-' || n from generate_series(1, $1::int) n`, items)
			db.Exec(t, `insert into manages_relationship (upstream_component_id, upstream_instance, downstream_system_id, key_id, value, by)
				select c.id, s.name, s.id, k.id, s.name, 'seed' from component c, system s, property_type k
				where c.name = 'bookings' and s.name like 'sys-%' and k.name = 'ucc-room-id'`)
			db.Exec(t, `insert into manages_relationship_live (relationship_id, last_reported_at)
				select id, now() - interval '1 hour' from manages_relationship`)
			// Not the first pass, which marks nothing: it gives each record a whole record_every.
			db.Exec(t, `insert into record_presence_pass (checked_at) values (now())`)
			db.Exec(t, `analyze`)
			return func() error {
				_, err := gw.RecordPresencePass(ctx)
				return err
			}
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var missing, written int
			if err := db.Conn.QueryRow(context.Background(), `select
				(select count(*) from manages_relationship_live where missing_since is not null),
				(select count(*) from manages_relationship_live where presence_written = 'missing')`).Scan(&missing, &written); err != nil {
				t.Fatal(err)
			}
			if missing != items || written != items {
				t.Errorf("%d records marked missing and %d written, want %d", missing, written, items)
			}
		},
	})
}

// reportedFixture fills db with a managing component that manages items records, half
// components and half systems, and lands a metric, a property and an event on
// each, and a log line on each component, all through the managing component (#3739).
// It returns the managing component's id.
func reportedFixture(t testing.TB, db *querycost.DB, items int) (*storage.PG, string) {
	t.Helper()
	ctx := context.Background()
	gw := db.Gateway(t)
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	const manager = "ucc"
	db.Exec(t, `insert into component (name, product_id) values ($1, (select id from product limit 1))`, manager)
	db.Exec(t, `insert into component (name, product_id) select 'codec-' || n, (select id from product limit 1) from generate_series(1, $1::int, 2) n`, items)
	db.Exec(t, `insert into system (name) select 'room-' || n from generate_series(2, $1::int, 2) n`, items)
	db.Exec(t, `insert into manages_relationship (upstream_component_id, key_id, value, upstream_instance, downstream_component_id, downstream_system_id, by)
		select u.id, (select id from property_type where name = 'ucc-room-id'), 'R-' || n, 'R-' || n, c.id, s.id, 'seed'
		from generate_series(1, $1::int) n cross join (select id from component where name = $2) u
		left join component c on c.name = 'codec-' || n left join system s on s.name = 'room-' || n`, items, manager)
	var id string
	if err := db.Conn.QueryRow(ctx, `select id::text from component where name = $1`, manager).Scan(&id); err != nil {
		t.Fatal(err)
	}
	keys := make([]storage.IdentityKey, items)
	for n := range keys {
		keys[n] = storage.IdentityKey{Key: "ucc-room-id", Value: fmt.Sprintf("R-%d", n+1)}
	}
	res, err := gw.ResolveRecordOwners(ctx, map[string][]storage.IdentityKey{id: keys})
	if err != nil {
		t.Fatal(err)
	}
	f := &storage.FannedRows{Writer: storage.FanoutWriter(id)}
	at := time.Now().UTC().Add(-time.Minute)
	for _, k := range keys {
		o := res[id].Owners[k]
		f.Relationships = append(f.Relationships, o.RelationshipID)
		f.Metrics = append(f.Metrics, storage.MetricSampleWrite{OwnerKind: o.Kind, OwnerID: o.ID, Key: "participant-count", Value: 3, TS: at, Source: manager + "/http"})
		f.Properties = append(f.Properties, storage.PropertySampleWrite{OwnerKind: o.Kind, OwnerID: o.ID, Key: "call-state", Value: "active", TS: at, Source: manager + "/http"})
		f.Events = append(f.Events, storage.EventWrite{OwnerKind: o.Kind, OwnerID: o.ID, Key: "call-started", Message: "started", TS: at, Source: manager + "/http"})
		if o.Kind == "component" {
			f.LogLines = append(f.LogLines, storage.LogLineWrite{OwnerKind: "component", OwnerID: o.ID, UpstreamID: id, Source: "rooms", Message: "joined", TS: at})
		}
	}
	if _, err := gw.LandBatch(ctx, storage.IngestBatch{BatchID: "reported-fixture", Writer: storage.PushWriter(), Fanned: f}); err != nil {
		t.Fatal(err)
	}
	db.Exec(t, `analyze`)
	return gw, id
}

// The managing component's page reads what it reported on its records (#3739): its
// current values, then its events, then its log lines, for a reader who may
// view the components and none of the systems, so half of each is counted and
// half is read. Each read is a fixed number of statements, whatever the
// number of records.
func TestQueryCostOfReadingWhatAManagerReported(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name: "read the values, events and log lines a managing component reported",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx, all := context.Background(), scope.Set{All: true}
			gw, id := reportedFixture(t, db, items)
			return func() error {
				v, err := gw.ReportedValues(ctx, id, 200, all, scope.Set{})
				if err != nil {
					return err
				}
				if v.Total != items {
					return fmt.Errorf("%d values viewable, want %d", v.Total, items)
				}
				e, err := gw.ReportedEvents(ctx, id, storage.Trailing(24*time.Hour), 200, all, scope.Set{})
				if err != nil {
					return err
				}
				if len(e.Rows) != min(200, (items+1)/2) {
					return fmt.Errorf("%d events read, want %d", len(e.Rows), min(200, (items+1)/2))
				}
				l, err := gw.ReportedLogs(ctx, id, storage.Trailing(24*time.Hour), 200, storage.LogFilter{}, all)
				if err != nil {
					return err
				}
				if len(l.Rows) != min(200, (items+1)/2) {
					return fmt.Errorf("%d lines read, want %d", len(l.Rows), min(200, (items+1)/2))
				}
				return nil
			}
		},
	})
}

// The side panel reads what a managing component reported on one thing (#3739): its
// values, events and log lines for one component, and its values and events
// for one system. The filter goes into the SQL, so the read costs one thing's
// rows and never the managing component's records: the same statements, and the rows read
// do not grow with them.
func TestQueryCostOfReadingWhatAManagerReportedOnOneThing(t *testing.T) {
	t.Parallel()
	r := querycost.Check(t, querycost.Path{
		Name:         "read what a managing component reported on one component and on one system",
		LogEveryPlan: true,
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			// At a few hundred rows a scan is cheaper than any index, so the planner
			// takes it whatever indexes there are. With scans off, the read is cheap
			// only when an index can serve it, which is what this proves; the
			// setting is for connections opened after it, which are the gateway's.
			var database string
			if err := db.Conn.QueryRow(context.Background(), `select current_database()`).Scan(&database); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `alter database `+pgx.Identifier{database}.Sanitize()+` set enable_seqscan = off`)
			ctx, all := context.Background(), scope.Set{All: true}
			gw, id := reportedFixture(t, db, items)
			var codec, room string
			if err := db.Conn.QueryRow(ctx, `select id::text from component where name = 'codec-1'`).Scan(&codec); err != nil {
				t.Fatal(err)
			}
			if err := db.Conn.QueryRow(ctx, `select id::text from system where name = 'room-2'`).Scan(&room); err != nil {
				t.Fatal(err)
			}
			return func() error {
				for _, one := range []storage.ReportedOwner{{Kind: "component", ID: codec}, {Kind: "system", ID: room}} {
					v, err := gw.ReportedValues(ctx, id, 200, all, all, one)
					if err != nil {
						return err
					}
					if len(v.Rows) != 2 || v.Total != 2 {
						return fmt.Errorf("%s: %d values, total %d, want 2, 2", one.Kind, len(v.Rows), v.Total)
					}
					e, err := gw.ReportedEvents(ctx, id, storage.Trailing(24*time.Hour), 200, all, all, one)
					if err != nil {
						return err
					}
					if len(e.Rows) != 1 {
						return fmt.Errorf("%s: %d events, want 1", one.Kind, len(e.Rows))
					}
					l, err := gw.ReportedLogs(ctx, id, storage.Trailing(24*time.Hour), 200, storage.LogFilter{}, all, one)
					if err != nil {
						return err
					}
					if want := map[string]int{"component": 1, "system": 0}[one.Kind]; len(l.Rows) != want {
						return fmt.Errorf("%s: %d log lines, want %d", one.Kind, len(l.Rows), want)
					}
				}
				return nil
			}
		},
	})
	// The filter is in the SQL, but a filter is only as cheap as the index that
	// answers it: without one, the read walks every row the managing component sent in the
	// range to return one thing's. So each statement's rows read must stay put as the
	// managing component's records grow ten times over. Rows read counts the rows a
	// filter throws away too, so a walk shows there. Pages per call is logged but not
	// checked: at 200 items each table here is at most 7 pages, so the count is index
	// and name-lookup overhead, and it moved between 10 and 20 pages on the same code,
	// which failed a merge with nothing wrong. Every plan is logged so a statement that
	// was never planned cannot pass.
	checked := 0
	for sql, large := range r.Large.Costs {
		small := r.Small.Costs[sql]
		if large.Plan == "" || large.Read < 0 {
			continue
		}
		checked++
		short := strings.Join(strings.Fields(sql), " ")
		if len(short) > 120 {
			short = short[:120]
		}
		t.Logf("%s\n  rows read %d -> %d, pages per call %d -> %d\n%s", short, small.Read, large.Read, small.Pages/max(small.Calls, 1), large.Pages/max(large.Calls, 1), large.Plan)
		if grew := large.Read > 2*small.Read && large.Read-small.Read >= 10; grew {
			t.Errorf("a statement reads %d rows at %d items and %d at %d: it reads what the managing component reported on others to return one thing's\n%s\n%s", small.Read, r.Small.Items, large.Read, r.Large.Items, short, large.Plan)
		}
	}
	if checked == 0 {
		t.Error("no statement had a plan logged, so nothing was checked")
	}
}

// A system's property keeps its past values, and a long-lived series has many.
// The values read picks each series' newest one by an index, so its cost is the
// number of series and never how much history each holds (#3739). The history
// here is older than the value in force and landed after it, so a read that
// took the highest id would also give the wrong value; this checks both.
func TestQueryCostOfReadingWhatAManagerReportedDoesNotReadHistory(t *testing.T) {
	t.Parallel()
	const deep = 3 // the series given a history, the first the read picks
	r := querycost.Check(t, querycost.Path{
		Name:         "read the values a managing component reported on systems that keep a long history",
		LogEveryPlan: true,
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx, all := context.Background(), scope.Set{All: true}
			gw, id := reportedFixture(t, db, items)
			db.Exec(t, `insert into property (ts, owner_kind, system_id, property_type_id, instance, value, provenance, source, upstream_component_id)
				select now() - interval '1 hour' - n * interval '1 second', 'system', y.id, (select id from property_type where name = 'call-state'), '',
					to_jsonb(case when n % 2 = 0 then 'idle' else 'ringing' end), 'observed', 'ucc/http', $2::uuid
				from (select id from system order by name limit $1) y cross join generate_series(1, $3::int) n`, deep, id, items*10)
			db.Exec(t, `analyze property`)
			return func() error {
				v, err := gw.ReportedValues(ctx, id, 200, all, all)
				if err != nil {
					return err
				}
				for _, row := range v.Rows {
					if row.Kind == "property" && row.OwnerKind == "system" && string(row.Value) != `"active"` {
						return fmt.Errorf("%s %s reads %s, want the value in force, active", row.Owner, row.Key, row.Value)
					}
				}
				return nil
			}
		},
	})
	// The rows the read takes from the property table itself: one per series it
	// returns when each series' newest row is an index probe, and a series'
	// whole history when it is not. The plan also reads the small owner tables
	// for names, which this leaves out.
	propertyScan := regexp.MustCompile(`on public\.property pr .*\(actual rows=([0-9.]+) loops=(\d+)\)`)
	checked := false
	for _, c := range r.Large.Costs {
		if !strings.Contains(c.SQL, "from property pr") || !strings.Contains(c.SQL, "pr.system_id") || c.Plan == "" {
			continue
		}
		checked = true
		var read float64
		for _, line := range strings.Split(c.Plan, "\n") {
			if m := propertyScan.FindStringSubmatch(line); m != nil {
				rows, _ := strconv.ParseFloat(m[1], 64)
				loops, _ := strconv.ParseFloat(m[2], 64)
				read += rows * loops
			}
		}
		if limit := float64(3 * c.Returned); read > limit {
			t.Errorf("the system properties read takes %.0f rows from the property table to return %d, over %.0f: it reads each series' history\n%s", read, c.Returned, limit, c.Plan)
		}
	}
	if !checked {
		t.Error("no plan was logged for the system properties read, so its rows read were not checked")
	}
}

// A managing component's batch lands a log line on each component its records are about,
// beside a metric, a property and an event on every record: the lines add one
// statement, not one per line (#3739).
func TestQueryCostOfLandingLogLinesOnTheirRecords(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name:         "land a managing component's batch with a log line on each component",
		LocksPerItem: "a property value is written under its owner's own lock (ADR-1747), and each record here has an owner of its own",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw, id := reportedFixture(t, db, items)
			keys := make([]storage.IdentityKey, items)
			for n := range keys {
				keys[n] = storage.IdentityKey{Key: "ucc-room-id", Value: fmt.Sprintf("R-%d", n+1)}
			}
			db.Exec(t, `update manages_relationship_live set last_reported_at = now() - interval '1 minute'`)
			return func() error {
				res, err := gw.ResolveRecordOwners(ctx, map[string][]storage.IdentityKey{id: keys})
				if err != nil {
					return err
				}
				f := &storage.FannedRows{Writer: storage.FanoutWriter(id)}
				for _, k := range keys {
					o := res[id].Owners[k]
					f.Relationships = append(f.Relationships, o.RelationshipID)
					if o.Kind == "component" {
						f.LogLines = append(f.LogLines, storage.LogLineWrite{OwnerKind: "component", OwnerID: o.ID, UpstreamID: id, Source: "rooms", Message: "again"})
					}
				}
				_, err = gw.LandBatch(ctx, storage.IngestBatch{BatchID: "reported-lines", Writer: storage.PushWriter(), Fanned: f})
				return err
			}
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var n int
			if err := db.Conn.QueryRow(context.Background(), `select count(*) from log_line where message = 'again' and upstream_component_id is not null`).Scan(&n); err != nil {
				t.Fatal(err)
			}
			if want := (items + 1) / 2; n != want {
				t.Errorf("%d lines landed, want %d", n, want)
			}
		},
	})
}

// A managing component reports a value on a system through a relationship, and the landing
// writes it only when it changes the series' newest row, so each landing reads
// that one row first (#3739). The read must be a probe of the series' index and
// cost the same whatever history the series holds: a series on a system with
// months of samples must land as fast as a new one. The history here is older
// than the value in force, and the landed value alternates so a row is written.
func TestQueryCostOfLandingASystemPropertyReadsOneRowOfItsSeries(t *testing.T) {
	t.Parallel()
	var landed int
	r := querycost.Check(t, querycost.Path{
		Name:         "land a managing component's value on a system whose series keeps a long history",
		LogEveryPlan: true,
		LocksPerItem: "a property value is written under its owner's own lock (ADR-1747)",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw, id := reportedFixture(t, db, items)
			db.Exec(t, `insert into property (ts, owner_kind, system_id, property_type_id, instance, value, provenance, source, upstream_component_id)
				select now() - interval '1 hour' - n * interval '1 second', 'system', y.id, (select id from property_type where name = 'call-state'), '',
					to_jsonb(case when n % 2 = 0 then 'idle' else 'ringing' end), 'observed', 'ucc/http', $2::uuid
				from (select id from system where name = 'room-2') y cross join generate_series(1, $1::int) n`, items*10, id)
			db.Exec(t, `analyze property`)
			key := storage.IdentityKey{Key: "ucc-room-id", Value: "R-2"}
			return func() error {
				res, err := gw.ResolveRecordOwners(ctx, map[string][]storage.IdentityKey{id: {key}})
				if err != nil {
					return err
				}
				o := res[id].Owners[key]
				landed++
				f := &storage.FannedRows{Writer: storage.FanoutWriter(id), Relationships: []string{o.RelationshipID}}
				f.Properties = append(f.Properties, storage.PropertySampleWrite{OwnerKind: o.Kind, OwnerID: o.ID, Key: "call-state", Value: fmt.Sprintf("state-%d", landed), TS: time.Now().UTC(), Source: "ucc/http"})
				_, err = gw.LandBatch(ctx, storage.IngestBatch{BatchID: fmt.Sprintf("system-guard-%d", landed), Writer: storage.PushWriter(), Fanned: f})
				return err
			}
		},
	})
	checked := false
	for _, c := range r.Large.Costs {
		if !strings.Contains(c.SQL, "insert into property") || !strings.Contains(c.SQL, "not exists") || c.Plan == "" {
			continue
		}
		checked = true
		small := r.Small.Costs[c.SQL]
		t.Logf("the landing's rows read: %d at %d items, %d at %d\n%s", small.Read, r.Small.Items, c.Read, r.Large.Items, c.Plan)
		if !strings.Contains(c.Plan, "property_system_series_idx") {
			t.Errorf("the landing guard does not read the system series index\n%s", c.Plan)
		}
		if c.Read > 2*small.Read+10 {
			t.Errorf("the landing reads %d rows at %d items and %d at %d: it reads the series' history\n%s", small.Read, r.Small.Items, c.Read, r.Large.Items, c.Plan)
		}
	}
	if !checked {
		t.Error("no landing statement had a plan logged, so nothing was checked")
	}
}

// The components list says of each component whether it is, or was, the
// upstream end of a manages relationship (#3739). It must be one index search
// per listed component, never a scan of the relationships per component, with
// a few managing components among the components and thousands of relationships.
func TestQueryCostOfListingComponentsThatMayManage(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name: "list every component with whether it reports on others",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx, all := context.Background(), scope.Set{All: true}
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into component (name, product_id) select 'comp-' || n, id from generate_series(1, $1::int) n, product where name = 'generic-service'`, items)
			db.Exec(t, `insert into system (name) select 'sys-' || n from generate_series(1, $1::int) n`, items)
			// Every tenth component is a managing component holding a share of the relationships.
			db.Exec(t, `insert into manages_relationship (upstream_component_id, upstream_instance, downstream_system_id, key_id, value, by)
				select c.id, s.name, s.id, k.id, s.name, 'seed'
				from (select id, row_number() over (order by name) rn from component where name like 'comp-%') c
				join (select id, name, row_number() over (order by name) rn from system where name like 'sys-%') s
				  on c.rn % 10 = 0 and s.rn % (greatest($1::int, 10) / 10) = c.rn / 10 % (greatest($1::int, 10) / 10)
				cross join (select id from property_type where name = 'ucc-room-id') k`, items)
			db.Exec(t, `analyze`)
			var managers int
			if err := db.Conn.QueryRow(ctx, `select count(distinct upstream_component_id) from manages_relationship`).Scan(&managers); err != nil {
				t.Fatal(err)
			}
			if managers == 0 {
				t.Fatal("no managing components among the components")
			}
			return func() error {
				got, err := gw.ListComponents(ctx, all)
				if err != nil {
					return err
				}
				n := 0
				for _, c := range got {
					if c.ReportsOnOthers {
						n++
					}
				}
				if len(got) < items || n != managers {
					return fmt.Errorf("%d components listed, %d say they report on others, want at least %d and %d", len(got), n, items, managers)
				}
				return nil
			}
		},
	})
}

// A component's memberships name every system it is in, for a reader who may
// open none of them, one of them, or all (#3869). Whether the reader may open
// each is decided in the one statement, from the reader's own scope, so the
// read costs the same however many systems the fleet holds.
func TestQueryCostOfReadingAComponentsMemberships(t *testing.T) {
	t.Parallel()
	for _, r := range []struct {
		name string
		read func(first string) scope.Set
		open int // how many of the component's systems the reader may open
	}{
		{"none of its systems", func(string) scope.Set { return scope.Set{} }, 0},
		{"one of its systems", func(id string) scope.Set { return scope.Set{IDs: []string{id}} }, 1},
	} {
		querycost.Check(t, querycost.Path{
			Name: "read a component's memberships as a reader who may open " + r.name,
			Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
				ctx, all := context.Background(), scope.Set{All: true}
				gw := db.Gateway(t)
				if err := seed.Run(ctx, gw); err != nil {
					t.Fatal(err)
				}
				db.Exec(t, `insert into component (name, product_id) select 'comp-' || n, id from generate_series(1, $1::int) n, product where name = 'generic-device'`, items)
				db.Exec(t, `insert into system (name, label) select 'sys-' || n, 'System ' || n from generate_series(1, $1::int) n`, items)
				db.Exec(t, `insert into membership_relationship (downstream_system_id, upstream_component_id, is_primary, by)
					select s.id, c.id, s.name = c.name, 'hand' from (select id, substr(name, 6) as name from component where name like 'comp-%') c
					join (select id, substr(name, 5) as name from system where name like 'sys-%') s on s.name = c.name or (c.name = '1' and s.name in ('2', '3'))`)
				db.Exec(t, `analyze`)
				var first string
				if err := db.Conn.QueryRow(ctx, `select id from system where name = 'sys-1'`).Scan(&first); err != nil {
					t.Fatal(err)
				}
				read := r.read(first)
				return func() error {
					got, err := gw.ComponentMemberships(ctx, "comp-1", all, read)
					if err != nil {
						return err
					}
					open := 0
					for _, m := range got {
						if m.SystemUUID != "" {
							open++
						}
						if m.SystemLabel == "" {
							return fmt.Errorf("a membership with no label: %+v", m)
						}
					}
					if len(got) != 3 || open != r.open {
						return fmt.Errorf("%d systems named and %d open, want 3 and %d", len(got), open, r.open)
					}
					return nil
				}
			},
		})
	}
}

// A page of caused alarms names their causes, then reads what each cause the
// reader may open says of itself (#3869): one search by id for each cause on the
// page, however many alarms the fleet holds.
func TestQueryCostOfReadingWhatRootAlarmsSay(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name: "read what the causes on a page of alarms say",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into component (name, product_id) select 'comp-' || n, id from generate_series(1, $1::int) n, product where name = 'generic-device'`, items)
			db.Exec(t, `insert into alarm (component_id, severity, message, dedup_key) select id, 'high', name || ' is down', name from component where name like 'comp-%'`)
			db.Exec(t, `analyze`)
			rows, err := db.Conn.Query(ctx, `select id::text from alarm order by dedup_key limit 10`)
			if err != nil {
				t.Fatal(err)
			}
			ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
			if err != nil {
				t.Fatal(err)
			}
			return func() error {
				got, err := gw.RootAlarms(ctx, ids)
				if err != nil {
					return err
				}
				for _, id := range ids {
					if a := got[id]; a.Message == "" || a.RaisedAt.IsZero() {
						return fmt.Errorf("the cause %s says %+v, want its message and when it was raised", id, a)
					}
				}
				return nil
			}
		},
	})
}

// The fleet queue lists the system alarms a service's values hold, from a
// service that manages a large fleet of records but none of these systems
// (#3633). How it relates is read by a probe per type that stops at its first
// row, not a sort of every row it has, so the page costs the same however many
// records the service has.
func TestQueryCostOfListingAlarmsHeldByAServiceOfManyRecords(t *testing.T) {
	t.Parallel()
	const alarms = 5
	r := querycost.Check(t, querycost.Path{
		Name: "list the system alarms a service of many records holds",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx, all := context.Background(), scope.Set{All: true}
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into component (name, product_id) select 'ucc', id from product where name = 'generic-service'`)
			// The service's records are rooms, so the list's own read of the
			// components stays the same size; fifteen to an item, so the
			// default sizes already reach a service of thousands.
			db.Exec(t, `insert into system (name) select 'room-' || n from generate_series(1, $1::int) n`, 15*items)
			db.Exec(t, `insert into manages_relationship (upstream_component_id, upstream_instance, downstream_system_id, key_id, value, by)
				select u.id, s.name, s.id, k.id, s.name, 'seed' from component u, system s, property_type k
				where u.name = 'ucc' and s.name like 'room-%' and k.name = 'ucc-room-id'`)
			db.Exec(t, `insert into system (name) select 'sys-' || n from generate_series(1, $1::int) n`, alarms)
			db.Exec(t, `insert into alarm (owner_kind, system_id, severity, message, dedup_key, upstream_component_ids)
				select 'system', s.id, 'high', 'down', 'down', array[(select id from component where name = 'ucc')] from system s where s.name like 'sys-%'`)
			return func() error {
				got, _, err := gw.ListFleetAlarms(ctx, all, all, storage.AlarmFilter{}, alarms)
				if err != nil {
					return err
				}
				if len(got) != alarms {
					return fmt.Errorf("listed %d alarms, want %d", len(got), alarms)
				}
				for _, a := range got {
					if len(a.Services) != 1 || a.Services[0].Name != "ucc" || a.Services[0].Through != "manages" {
						return fmt.Errorf("alarm %s services = %+v, want ucc through manages", a.ID, a.Services)
					}
				}
				return nil
			}
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {},
	})
	// One statement reads the page, so its calls do not grow with the
	// records; what it reads must not either.
	for sql, large := range r.Large.Costs {
		if !strings.Contains(sql, "upstream_component_ids") {
			continue
		}
		if small := r.Small.Costs[sql]; large.Pages > 2*max(small.Pages, 1) {
			t.Errorf("the alarm read of %d alarms reads %d pages with %d records, %d with %d: it grows with the records",
				alarms, small.Pages, 15*r.Small.Items, large.Pages, 15*r.Large.Items)
		}
	}
}

// The rule sweep checks the services named on system firings and alarms, each
// held by a member's value from a service that manages a large fleet of
// records (#3633). Each check starts from the system's few members, so the
// sweep costs the same however many records the service has, and keeps the
// service, which still manages the members.
func TestQueryCostOfSweepingTheServicesOnSystemFirings(t *testing.T) {
	t.Parallel()
	const systems = 5
	r := querycost.Check(t, querycost.Path{
		Name: "sweep the services on system firings held by members' values",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into component (name, product_id) select 'ucc', id from product where name = 'generic-service'`)
			db.Exec(t, `insert into system (name) select 'sys-' || n from generate_series(1, $1::int) n`, systems)
			db.Exec(t, `insert into component (name, product_id) select 'bar-' || n, (select id from product limit 1) from generate_series(1, $1::int) n`, systems)
			db.Exec(t, `insert into membership_relationship (downstream_system_id, upstream_component_id, by) select s.id, c.id, 'hand' from system s join component c on c.name = 'bar-' || substr(s.name, 5)`)
			db.Exec(t, `insert into manages_relationship (upstream_component_id, upstream_instance, downstream_component_id, key_id, value, by)
				select u.id, c.name, c.id, k.id, c.name, 'seed' from component u, component c, property_type k
				where u.name = 'ucc' and c.name like 'bar-%' and k.name = 'ucc-room-id'`)
			// The service's other records, fifteen to an item.
			db.Exec(t, `insert into system (name) select 'room-' || n from generate_series(1, $1::int) n`, 15*items)
			db.Exec(t, `insert into manages_relationship (upstream_component_id, upstream_instance, downstream_system_id, key_id, value, by)
				select u.id, s.name, s.id, k.id, s.name, 'seed' from component u, system s, property_type k
				where u.name = 'ucc' and s.name like 'room-%' and k.name = 'ucc-room-id'`)
			db.Exec(t, `insert into system_event_rule_firing (rule_id, system_id, identity, upstream_component_ids)
				select (select id from system_event_rule order by id limit 1), s.id, '', array[(select id from component where name = 'ucc')]
				from system s where s.name like 'sys-%'`)
			db.Exec(t, `insert into alarm (owner_kind, system_id, severity, message, dedup_key, upstream_component_ids)
				select 'system', s.id, 'high', 'down', 'down', array[(select id from component where name = 'ucc')] from system s where s.name like 'sys-%'`)
			return func() error { return gw.SweepEventRules(ctx, time.Now()) }
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var firings, alarms int
			if err := db.Conn.QueryRow(context.Background(), `select
				(select count(*) from system_event_rule_firing where upstream_component_ids <> '{}'),
				(select count(*) from alarm where upstream_component_ids <> '{}')`).Scan(&firings, &alarms); err != nil {
				t.Fatal(err)
			}
			if firings != systems || alarms != systems {
				t.Errorf("after the sweep %d firings and %d alarms name the service, want %d of each", firings, alarms, systems)
			}
		},
	})
	for sql, large := range r.Large.Costs {
		if !strings.Contains(sql, "upstream_component_ids = array(") {
			continue
		}
		if small := r.Small.Costs[sql]; large.Pages > 2*max(small.Pages, 1) {
			t.Errorf("the sweep reads %d pages with %d records, %d with %d: it grows with the records",
				small.Pages, 15*r.Small.Items, large.Pages, 15*r.Large.Items)
		}
	}
}

// The rule sweep checks the services named on system and component firings
// and alarms, from one service that manages thousands of records (#3972). A
// system has a few members, and each check must read only its own system's
// members and their links, however many records the service has and whatever
// Postgres knows about the tables. On tables that were never analyzed, as in
// a database copied from a template, it once joined every member to every
// live link of every component, for each firing: millions of pages a sweep.
func TestQueryCostOfSweepingAServiceOfManyRecordsWithoutStatistics(t *testing.T) {
	t.Parallel()
	sweepOfAServiceOfManyRecords(t, false)
}

// The same sweep with statistics gathered.
func TestQueryCostOfSweepingAServiceOfManyRecordsWithStatistics(t *testing.T) {
	t.Parallel()
	sweepOfAServiceOfManyRecords(t, true)
}

func sweepOfAServiceOfManyRecords(t *testing.T, analyzed bool) {
	const held = 200
	name := "sweep the service on firings when it manages many records, without statistics"
	if analyzed {
		name = "sweep the service on firings when it manages many records, with statistics"
	}
	relationshipTables := `('manages_relationship'::regclass, 'schedules_relationship'::regclass, 'membership_relationship'::regclass, 'slot_fill'::regclass)`
	r := querycost.Check(t, querycost.Path{
		Name: name,
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `alter table manages_relationship set (autovacuum_enabled = false)`)
			db.Exec(t, `insert into component (name, product_id) select 'ucc', id from product where name = 'generic-service'`)
			db.Exec(t, `insert into component (name, product_id) select 'other', id from product where name = 'generic-service'`)
			// Every system has three members. The service manages all of them,
			// and another service schedules every system.
			n := 15*items + held
			db.Exec(t, `insert into system (name) select 'sys-' || n from generate_series(1, $1::int) n`, n)
			db.Exec(t, `insert into component (name, product_id) select 'bar-' || n, (select id from product limit 1) from generate_series(1, $1::int) n`, 3*n)
			db.Exec(t, `insert into membership_relationship (downstream_system_id, upstream_component_id, by)
				select s.id, c.id, 'hand' from system s join component c on (substr(c.name, 5)::int - 1) / 3 = substr(s.name, 5)::int - 1 where s.name like 'sys-%' and c.name like 'bar-%'`)
			db.Exec(t, `insert into manages_relationship (upstream_component_id, upstream_instance, downstream_component_id, key_id, value, by)
				select u.id, c.name, c.id, k.id, c.name, 'seed' from component u, component c, property_type k
				where u.name = 'ucc' and c.name like 'bar-%' and k.name = 'ucc-room-id'`)
			db.Exec(t, `insert into schedules_relationship (upstream_component_id, upstream_instance, downstream_system_id, key_id, value, by)
				select u.id, s.name, s.id, k.id, s.name, 'seed' from component u, system s, property_type k
				where u.name = 'other' and s.name like 'sys-%' and k.name = 'ucc-room-id'`)
			// Only the last systems hold a firing and an alarm naming the service, so
			// a check that scans the links reads them nearly all before it finds one.
			db.Exec(t, `insert into system_event_rule_firing (rule_id, system_id, identity, upstream_component_ids)
				select (select id from system_event_rule order by id limit 1), s.id, '', array[(select id from component where name = 'ucc')]
				from system s where s.name = any(select 'sys-' || g from generate_series($1::int - $2::int + 1, $1::int) g)`, n, held)
			db.Exec(t, `insert into alarm (owner_kind, system_id, severity, message, dedup_key, upstream_component_ids)
				select 'system', s.id, 'high', 'down', 'down', array[(select id from component where name = 'ucc')]
				from system s where s.name = any(select 'sys-' || g from generate_series($1::int - $2::int + 1, $1::int) g)`, n, held)
			db.Exec(t, `insert into component_event_rule_firing (rule_id, component_id, instance, since, upstream_component_ids)
				select (select id from component_event_rule order by id limit 1), c.id, '', now(), array[(select id from component where name = 'ucc')]
				from component c where c.name = any(select 'bar-' || g from generate_series(3 * $1::int - $2::int + 1, 3 * $1::int) g)`, n, held)
			if analyzed {
				db.Exec(t, `analyze`)
			} else {
				// Never analyzed: no statistics. And the planner is made to
				// avoid nested loops, as wrong estimates did in a copied
				// database, so it joins whole tables if the SQL lets it.
				db.Exec(t, `delete from pg_statistic where starelid in `+relationshipTables)
				db.Exec(t, `update pg_class set relpages = greatest(pg_relation_size(oid) / 8192, 1), reltuples = 200000000 where oid in `+relationshipTables)
				db.Exec(t, `do $$ begin execute format('alter database %I set enable_nestloop = off', current_database()); end $$`)
				gw = db.Gateway(t)
			}
			return func() error { return gw.SweepEventRules(ctx, time.Now()) }
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var firings, alarms, comps int
			if err := db.Conn.QueryRow(context.Background(), `select
				(select count(*) from system_event_rule_firing where upstream_component_ids <> '{}'),
				(select count(*) from alarm where upstream_component_ids <> '{}'),
				(select count(*) from component_event_rule_firing where upstream_component_ids <> '{}')`).Scan(&firings, &alarms, &comps); err != nil {
				t.Fatal(err)
			}
			if firings != held || alarms != held || comps != held {
				t.Errorf("after the sweep %d system firings, %d alarms and %d component firings name the service, want %d of each", firings, alarms, comps, held)
			}
		},
	})
	found := false
	for sql, large := range r.Large.Costs {
		if !strings.Contains(sql, "upstream_component_ids = array(") {
			continue
		}
		found = true
		if small := r.Small.Costs[sql]; large.Pages > 2*max(small.Pages, 1) {
			t.Errorf("the sweep reads %d pages with %d records, %d with %d: it grows with the records",
				small.Pages, 45*r.Small.Items, large.Pages, 45*r.Large.Items)
		}
	}
	if !found {
		t.Error("the sweep's check did not run")
	}
}

// The rule sweep checks the services on many system firings, each held by a
// member's value from a service that manages only those few members (#3633).
// The check is one statement Postgres prices far above what it costs, by the
// firings it reads, and it runs on every sweep, so it must not be compiled
// (JIT) first: that took about 2 s a sweep, for a check of a millisecond.
func TestQueryCostOfSweepingManySystemFiringsWithFewRelationships(t *testing.T) {
	t.Parallel()
	r := querycost.Check(t, querycost.Path{
		Name: "sweep the services on many system firings with few relationships",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into component (name, product_id) select 'ucc', id from product where name = 'generic-service'`)
			db.Exec(t, `insert into system (name) select 'sys-' || n from generate_series(1, $1::int) n`, items)
			db.Exec(t, `insert into component (name, product_id) select 'bar-' || n, (select id from product limit 1) from generate_series(1, $1::int) n`, items)
			db.Exec(t, `insert into membership_relationship (downstream_system_id, upstream_component_id, by) select s.id, c.id, 'hand' from system s join component c on c.name = 'bar-' || substr(s.name, 5)`)
			db.Exec(t, `insert into manages_relationship (upstream_component_id, upstream_instance, downstream_component_id, key_id, value, by)
				select u.id, c.name, c.id, k.id, c.name, 'seed' from component u, component c, property_type k
				where u.name = 'ucc' and c.name like 'bar-%' and k.name = 'ucc-room-id'`)
			db.Exec(t, `insert into system_event_rule_firing (rule_id, system_id, identity, upstream_component_ids)
				select (select id from system_event_rule order by id limit 1), s.id, '', array[(select id from component where name = 'ucc')]
				from system s where s.name like 'sys-%'`)
			db.Exec(t, `insert into alarm (owner_kind, system_id, severity, message, dedup_key, upstream_component_ids)
				select 'system', s.id, 'high', 'down', 'down', array[(select id from component where name = 'ucc')] from system s where s.name like 'sys-%'`)
			return func() error { return gw.SweepEventRules(ctx, time.Now()) }
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var firings, alarms int
			if err := db.Conn.QueryRow(context.Background(), `select
				(select count(*) from system_event_rule_firing where upstream_component_ids <> '{}'),
				(select count(*) from alarm where upstream_component_ids <> '{}')`).Scan(&firings, &alarms); err != nil {
				t.Fatal(err)
			}
			if firings != items || alarms != items {
				t.Errorf("after the sweep %d firings and %d alarms name the service, want %d of each", firings, alarms, items)
			}
		},
	})
	found := false
	for sql, large := range r.Large.Costs {
		if !strings.Contains(sql, "upstream_component_ids = array(") {
			continue
		}
		found = true
		for _, run := range []struct {
			items int
			c     querycost.Cost
		}{{r.Small.Items, r.Small.Costs[sql]}, {r.Large.Items, large}} {
			if run.c.JIT > 0 {
				t.Errorf("with %d firings the sweep spent %s compiling its check: it must not be compiled", run.items, run.c.JIT)
			}
		}
	}
	if !found {
		t.Error("the sweep's check did not run")
	}
}

// A service's own page reads only its own values (#3820): its identity, its
// own metrics and the instances of a key leave out every value it keeps under
// a record, linked or unmatched. Each row it keeps is tested against its
// records by value, one index probe each, so the statements stay the same
// whatever the number of records.
func TestQueryCostOfReadingAServicesOwnValues(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name: "read a service's own values while it keeps values under many records",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx, all := context.Background(), scope.Set{All: true}
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			if _, err := gw.EnsureMetricPartitions(ctx); err != nil {
				t.Fatal(err)
			}
			const service = "ucc"
			db.Exec(t, `insert into component (name, product_id) values ($1, (select id from product limit 1))`, service)
			db.Exec(t, `insert into component (name, product_id) select 'codec-' || n, (select id from product limit 1) from generate_series(1, $1::int, 2) n`, items)
			// Odd records link to a codec; even ones are unmatched.
			db.Exec(t, `insert into manages_relationship (upstream_component_id, key_id, value, upstream_instance, downstream_component_id, by)
				select u.id, (select id from property_type where name = 'ucc-room-id'), 'R-' || n, 'R-' || n, c.id, 'seed'
				from generate_series(1, $1::int, 2) n cross join (select id from component where name = $2) u
				join component c on c.name = 'codec-' || n`, items, service)
			db.Exec(t, `insert into unmatched_record (upstream_component_id, key_id, value, heard_count, first_heard_at, last_heard_at)
				select u.id, (select id from property_type where name = 'ucc-room-id'), 'R-' || n, 1, now(), now()
				from generate_series(2, $1::int, 2) n cross join (select id from component where name = $2) u`, items, service)
			// What it keeps under each record, and one value of its own.
			db.Exec(t, `insert into property (ts, owner_kind, component_id, property_type_id, instance, value, provenance, source)
				select now() - interval '1 minute', 'component', u.id, (select id from property_type where name = 'call-state'), inst, '"active"', 'observed', 'http'
				from (select (select id::text from property_type where name = 'ucc-room-id') || ':R-' || n as inst from generate_series(1, $1::int) n union all select '') i cross join (select id from component where name = $2) u`, items, service)
			db.Exec(t, `with s as (insert into metric_series (metric_type_id, owner_kind, component_id, instance, provenance, source)
					select (select id from metric_type where name = 'participant-count'), 'component', u.id, inst, 'observed', 'http'
					from (select (select id::text from property_type where name = 'ucc-room-id') || ':R-' || n as inst from generate_series(1, $1::int) n union all select '') i cross join (select id from component where name = $2) u
					returning id)
				insert into metric (series_id, ts, value) select id, now() - interval '1 minute', 3 from s`, items, service)
			db.Exec(t, `analyze`)
			var id string
			if err := db.Conn.QueryRow(ctx, `select id::text from component where name = $1`, service).Scan(&id); err != nil {
				t.Fatal(err)
			}
			return func() error {
				props, err := gw.EffectiveProperties(ctx, "component", id, all)
				if err != nil {
					return err
				}
				for _, p := range props {
					if p.Reconciliation != nil && p.Reconciliation.IsInstance != "" {
						return fmt.Errorf("its identity reads %s at %q, a record's", p.PropertyTypeName, p.Reconciliation.IsInstance)
					}
				}
				metrics, err := gw.EffectiveMetrics(ctx, "component", id, all)
				if err != nil {
					return err
				}
				for _, m := range metrics {
					if m.InstanceCount > 1 || m.Instance != "" {
						return fmt.Errorf("its own %s reads %d instances, at %q", m.MetricTypeName, m.InstanceCount, m.Instance)
					}
				}
				keys, err := gw.ComponentInstances(ctx, service, "call-state", all)
				if err != nil {
					return err
				}
				for _, k := range keys {
					for _, in := range k.Instances {
						if in.Instance != "" {
							return fmt.Errorf("its call-state lists the instance %q, a record's", in.Instance)
						}
					}
				}
				return nil
			}
		},
	})
}

// A service's page is read every few seconds, and asks which keys the service
// reports itself (#3820). It keeps a history under each of its records too,
// here an item's changes under each of 50 rooms, of ten keys it never reports
// itself. Which keys are its own is asked of the instances its rows are at, so
// the page costs the same however long the records' histories grow.
func TestQueryCostOfReadingAServicesOwnKeysBesideLongHistories(t *testing.T) {
	t.Parallel()
	const rooms = 50
	r := querycost.Check(t, querycost.Path{
		Name: "read a service's own keys, an item's changes under each of 50 records",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx, all := context.Background(), scope.Set{All: true}
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into component (name, product_id) values ('ucc', (select id from product where name = 'generic-service'))`)
			db.Exec(t, `insert into property_type (name, data_type) select 'cost-' || n, 'string' from generate_series(1, 10) n`)
			db.Exec(t, `insert into kept_record (service_id, key_id, value)
				select (select id from component where name = 'ucc'), (select id from property_type where name = 'ucc-room-id'), 'R-' || n from generate_series(1, $1::int) n`, rooms)
			db.Exec(t, `insert into property (ts, owner_kind, component_id, property_type_id, instance, value, provenance, source)
				select now() - n * interval '1 minute', 'component', (select id from component where name = 'ucc'), pt.id,
					(select id::text from property_type where name = 'ucc-room-id') || ':R-' || room, to_jsonb(n::text), 'observed', 'feed'
				from generate_series(1, $1::int) n, generate_series(1, $2::int) room, property_type pt where pt.name like 'cost-%'`, items, rooms)
			db.Exec(t, `insert into property (ts, owner_kind, component_id, property_type_id, instance, value, provenance, source)
				select now(), 'component', (select id from component where name = 'ucc'), (select id from property_type where name = 'call-state'), '', '"active"', 'observed', 'feed'`)
			db.Exec(t, `analyze`)
			return func() error {
				props, err := gw.EffectiveProperties(ctx, "component", "ucc", all)
				if err != nil {
					return err
				}
				var own bool
				for _, p := range props {
					own = own || p.PropertyTypeName == "call-state"
					if strings.HasPrefix(p.PropertyTypeName, "cost-") {
						return fmt.Errorf("the service's own keys hold %s, which it only keeps under its records", p.PropertyTypeName)
					}
				}
				if !own {
					return fmt.Errorf("the service's own keys lack call-state, which it reports itself")
				}
				keys, err := gw.ComponentInstances(ctx, "ucc", "", all)
				if err == nil && len(keys) != 0 {
					err = fmt.Errorf("the service lists %d keys by instance, want none: its records' are not its own", len(keys))
				}
				return err
			}
		},
	})
	pages := func(run querycost.Run) (n int64) {
		for _, c := range run.Costs {
			n += c.Pages
		}
		return n
	}
	small, large := pages(r.Small), pages(r.Large)
	t.Logf("the page's reads: %d pages with %d changes a record, %d with %d", small, r.Small.Items, large, r.Large.Items)
	if large > 2*small {
		t.Errorf("the page reads %d pages with %d changes a record and %d with %d: it grows with the records' history", small, r.Small.Items, large, r.Large.Items)
	}
}

// A service's own events and log lines pages, and its reported ones, while it
// keeps three events and three lines under each of its records (#3820). Its
// own rows are older than every kept row, so a newest-first read of its own
// passes every kept row in the range. These are operator pages, read when a
// person opens them and never polled, so what they read is measured here and
// not held to the page size: the reads grow with the kept rows in the range.
func TestQueryCostOfReadingAServicesOwnAndReportedEvents(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name:         "read a service's own and reported events and lines while it keeps three of each under every record",
		LogEveryPlan: true,
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx, all := context.Background(), scope.Set{All: true}
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			const service = "ucc"
			db.Exec(t, `insert into component (name, product_id) values ($1, (select id from product limit 1))`, service)
			db.Exec(t, `insert into component (name, product_id) select 'codec-' || n, (select id from product limit 1) from generate_series(1, $1::int) n`, items)
			db.Exec(t, `insert into manages_relationship (upstream_component_id, key_id, value, upstream_instance, downstream_component_id, by, created_at)
				select u.id, (select id from property_type where name = 'ucc-room-id'), 'R-' || n, 'R-' || n, c.id, 'seed', now() - interval '2 hours'
				from generate_series(1, $1::int) n cross join (select id from component where name = $2) u
				join component c on c.name = 'codec-' || n`, items, service)
			// Three kept rows of each kind under every record in the last hour,
			// and ten of the service's own, older than all of them.
			db.Exec(t, `insert into event (ts, owner_kind, component_id, event_type_id, instance, origin, message, provenance, source)
				select now() - k * interval '1 minute' - n * interval '1 millisecond', 'component', u.id, (select id from event_type where name = 'rule-fired'),
					(select id::text from property_type where name = 'ucc-room-id') || ':R-' || n, 'caught', 'kept', 'observed', 'http'
				from generate_series(1, $1::int) n, generate_series(1, 3) k, (select id from component where name = $2) u`, items, service)
			db.Exec(t, `insert into event (ts, owner_kind, component_id, event_type_id, instance, origin, message, provenance, source)
				select now() - interval '90 minutes' - k * interval '1 second', 'component', u.id, (select id from event_type where name = 'rule-fired'),
					'', 'caught', 'own', 'observed', 'http'
				from generate_series(1, 10) k, (select id from component where name = $1) u`, service)
			db.Exec(t, `insert into log_line (ts, received_at, component_id, instance, source, severity, message)
				select t, t, u.id, (select id::text from property_type where name = 'ucc-room-id') || ':R-' || n, 'http', 'info', 'kept'
				from generate_series(1, $1::int) n, generate_series(1, 3) k, (select id from component where name = $2) u,
					lateral (select now() - k * interval '1 minute' - n * interval '1 millisecond' as t) x`, items, service)
			db.Exec(t, `insert into log_line (ts, received_at, component_id, instance, source, severity, message)
				select t, t, u.id, '', 'http', 'info', 'own'
				from generate_series(1, 10) k, (select id from component where name = $1) u,
					lateral (select now() - interval '90 minutes' - k * interval '1 second' as t) x`, service)
			db.Exec(t, `insert into kept_record (service_id, key_id, value) select id, (select id from property_type where name = 'ucc-room-id'), 'R-' || n from component, generate_series(1, $1::int) n where name = $2`, items, service)
			var id string
			if err := db.Conn.QueryRow(ctx, `select id::text from component where name = $1`, service).Scan(&id); err != nil {
				t.Fatal(err)
			}
			return func() error {
				own, err := gw.ListComponentEvents(ctx, id, storage.Trailing(24*time.Hour), 50, storage.EventFilter{})
				if err != nil {
					return err
				}
				lines, err := gw.ListComponentLogs(ctx, id, storage.Trailing(24*time.Hour), 50, storage.LogFilter{})
				if err != nil {
					return err
				}
				if len(own) != 10 || len(lines) != 10 {
					return fmt.Errorf("its own pages hold %d events and %d lines, want its own 10 of each", len(own), len(lines))
				}
				e, err := gw.ReportedEvents(ctx, id, storage.Trailing(24*time.Hour), 50, all, all)
				if err != nil {
					return err
				}
				l, err := gw.ReportedLogs(ctx, id, storage.Trailing(24*time.Hour), 50, storage.LogFilter{}, all)
				if err != nil {
					return err
				}
				if len(e.Rows) != 50 || len(l.Rows) != 50 {
					return fmt.Errorf("its reported pages hold %d events and %d lines, want a page of 50 each", len(e.Rows), len(l.Rows))
				}
				return nil
			}
		},
	})
}

// A codec reads the call state a service keeps under the codec's record
// (#3820): its rules' newest value, its current value and a calc rule's input.
// Each read is the newest row of each of the record's sources, so what it
// reads stays the same however long the record's history grows; read as one
// ordered list, it would read every row the record ever kept.
func TestQueryCostOfReadingARecordsCurrentValue(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	var codec, typeID string
	r := querycost.Check(t, querycost.Path{
		Name: "read a linked record's current call state, the record's history 25 changes an item",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into component (name, product_id) select n, (select id from product where name = 'generic-device') from unnest(array['ucc', 'codec-1', 'codec-2']) n`)
			db.Exec(t, `insert into manages_relationship (upstream_component_id, upstream_instance, downstream_component_id, key_id, value, by)
				select (select id from component where name = 'ucc'), r, (select id from component where name = c), (select id from property_type where name = 'ucc-room-id'), r, 'seed'
				from (values ('zr-1', 'codec-1'), ('zr-2', 'codec-2')) v(r, c)`)
			// 25 changes an item, from each of two sources, and a second
			// record with as long a history, so a read that walks past its own
			// record's rows shows.
			db.Exec(t, `insert into property (ts, owner_kind, component_id, property_type_id, instance, value, provenance, source)
				select now() - n * interval '1 second', 'component', (select id from component where name = 'ucc'),
					(select id from property_type where name = 'call-state'), (select id::text from property_type where name = 'ucc-room-id') || ':' || r, to_jsonb(case when n % 2 = 1 then 'active' else 'idle' end), 'observed', s
				from generate_series(1, $1::int * 25) n, unnest(array['zr-1', 'zr-2']) r, unnest(array['feed', 'poll']) s`, items)
			if err := db.Conn.QueryRow(ctx, `select (select id::text from component where name = 'codec-1'), (select id::text from property_type where name = 'call-state')`).Scan(&codec, &typeID); err != nil {
				t.Fatal(err)
			}
			pool := db.Pool(t)
			return func() error {
				var newest []byte
				if err := pool.QueryRow(ctx, storage.ExportSeriesNewestSQL("property", true), codec, typeID, "").Scan(&newest); err != nil {
					return err
				}
				if !strings.Contains(string(newest), `["ucc/feed", "active"`) || !strings.Contains(string(newest), `["ucc/poll", "active"`) {
					return fmt.Errorf("the rule's newest values = %s, want each source's newest, active", newest)
				}
				cv, err := gw.LatestValue(ctx, "component", "codec-1", "call-state", "", "observed", scope.Set{All: true})
				if err != nil {
					return err
				}
				if cv == nil || !strings.Contains(string(cv.Value), "active") {
					return fmt.Errorf("the current value = %+v, want active", cv)
				}
				// The component's page: its newest value from each source.
				keys, err := gw.ComponentInstances(ctx, "codec-1", "call-state", scope.Set{All: true})
				if err != nil {
					return err
				}
				if len(keys) != 1 || len(keys[0].Instances) != 1 || string(keys[0].Instances[0].Value) != `"active"` || len(keys[0].Instances[0].Sources) != 2 {
					return fmt.Errorf("the page's values = %+v, want active from each source", keys)
				}
				tx, err := pool.Begin(ctx)
				if err != nil {
					return err
				}
				defer func() { _ = tx.Rollback(ctx) }()
				vs, err := storage.ExportReadCalcInput(ctx, tx, codec, "call-state", typeID)
				if err != nil {
					return err
				}
				if len(vs) != 1 || fmt.Sprint(vs[0]) != "active" {
					return fmt.Errorf("the calc input = %v, want [active]", vs)
				}
				return nil
			}
		},
	})
	pages := func(run querycost.Run) (n int64) {
		for sql, c := range run.Costs {
			if strings.Contains(sql, "from property") {
				n += c.Pages
			}
		}
		return n
	}
	small, large := pages(r.Small), pages(r.Large)
	t.Logf("the reads of property: %d pages for %d items of history, %d for %d", small, r.Small.Items, large, r.Large.Items)
	if large > 2*small && large-small >= 10 {
		t.Errorf("reading the record's current value read %d pages for %d items of its history and %d for %d: it grows with the history",
			small, r.Small.Items, large, r.Large.Items)
	}
}

// Linking a record marks each of its values an event rule reads due on the
// component (#3820). It needs the sources that report the key, not the changes
// they reported: a record can sit unmatched for weeks, its history kept on the
// service, before anything links it.
func TestQueryCostOfLinkingARecordWithALongHistory(t *testing.T) {
	t.Parallel()
	r := querycost.Check(t, querycost.Path{
		Name: "link a record, its history 25 changes an item",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx, all := context.Background(), scope.Set{All: true}
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into component (name, product_id) select n, (select id from product where name = 'generic-device') from unnest(array['ucc', 'codec-1']) n`)
			if _, err := gw.CreateEventRule(ctx, "", storage.EventRuleSpec{Name: "in-a-call", SampleKey: "call-state",
				Fire: exprCriteria(`value == "active"`), Severity: "warning", FireEventType: "rule-fired"}, all); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into property (ts, owner_kind, component_id, property_type_id, instance, value, provenance, source)
				select now() - n * interval '1 second', 'component', (select id from component where name = 'ucc'), (select id from property_type where name = 'call-state'),
					(select id::text from property_type where name = 'ucc-room-id') || ':' || rec, to_jsonb(case when n % 2 = 1 then 'active' else 'idle' end), 'observed', s
				from generate_series(1, $1::int * 25) n, unnest(array['zr-1', 'zr-2']) rec, unnest(array['feed', 'poll']) s`, items)
			db.Exec(t, `analyze property`)
			return func() error {
				_, err := gw.CreateRelationship(ctx, "", manage("ucc", "zr-1", "codec-1"), allRelScopes())
				return err
			}
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var due int
			if err := db.Conn.QueryRow(context.Background(), `select count(*) from component_event_due where key = 'call-state' and source in ('ucc/feed', 'ucc/poll')`).Scan(&due); err != nil {
				t.Fatal(err)
			}
			if due != 2 {
				t.Errorf("%d marks on codec-1 after the link, want one for each of the record's two sources", due)
			}
		},
	})
	pages := func(run querycost.Run) (n int64) {
		for sql, c := range run.Costs {
			if strings.Contains(sql, "insert into component_event_due") {
				n += c.Pages
			}
		}
		return n
	}
	small, large := pages(r.Small), pages(r.Large)
	t.Logf("marking the record due: %d pages for %d items of history, %d for %d", small, r.Small.Items, large, r.Large.Items)
	if large > 2*small && large-small >= 10 {
		t.Errorf("linking a record read %d pages for %d items of its history and %d for %d: it grows with the history", small, r.Small.Items, large, r.Large.Items)
	}
}

// Before a service is deleted, the console asks how many components lose
// history with it (#3820). The answer is one read, asked when the dialog
// opens. It stops at a record's first row, so it costs the records the service
// keeps, never the history under them: here each of 100 records' histories
// grows with the items.
func TestQueryCostOfPreviewingAServiceDelete(t *testing.T) {
	t.Parallel()
	const records = 100
	r := querycost.Check(t, querycost.Path{
		Name: "count the components a service's delete takes history from, 100 records of an item's changes each",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx, all := context.Background(), scope.Set{All: true}
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into component (name, product_id) values ('ucc', (select id from product where name = 'generic-service'))`)
			db.Exec(t, `insert into component (name, product_id) select 'codec-' || n, (select id from product where name = 'generic-device') from generate_series(1, $1::int) n`, records)
			// Half the relationships ended an hour ago, so their rows are
			// asked for by time; the rest are live.
			db.Exec(t, `insert into manages_relationship (upstream_component_id, upstream_instance, downstream_component_id, key_id, value, by, created_at, ended_at)
				select u.id, c.name, c.id, k.id, c.name, 'seed', now() - interval '30 days', case when substr(c.name, 7)::int % 2 = 0 then now() - interval '1 hour' end
				from component u, component c, property_type k where u.name = 'ucc' and c.name like 'codec-%' and k.name = 'ucc-room-id'`)
			// Half the records report a property, half only log lines.
			db.Exec(t, `insert into property (ts, owner_kind, component_id, property_type_id, instance, value, provenance, source)
				select now() - n * interval '1 minute', 'component', (select id from component where name = 'ucc'), (select id from property_type where name = 'call-state'),
					(select id::text from property_type where name = 'ucc-room-id') || ':codec-' || c, to_jsonb(case when n % 2 = 1 then 'active' else 'idle' end), 'observed', 'feed'
				from generate_series(1, $1::int) c, generate_series(1, $2::int) n where c % 4 < 2`, records, items)
			db.Exec(t, `insert into log_line (ts, received_at, component_id, instance, source, message)
				select now() - n * interval '1 minute', now() - n * interval '1 minute', (select id from component where name = 'ucc'),
					(select id::text from property_type where name = 'ucc-room-id') || ':codec-' || c, 'syslog', 'joined'
				from generate_series(1, $1::int) c, generate_series(1, $2::int) n where c % 4 >= 2`, records, items)
			db.Exec(t, `analyze property`)
			db.Exec(t, `analyze log_line`)
			return func() error {
				n, err := gw.PreviewDeleteComponent(ctx, "ucc", all, all)
				if err == nil && items >= 200 && n != records {
					err = fmt.Errorf("%d components lose history, want all %d", n, records)
				}
				return err
			}
		},
	})
	pages := func(run querycost.Run) (n int64) {
		for sql, c := range run.Costs {
			if strings.Contains(sql, "count(distinct l.component)") {
				n += c.Pages
			}
		}
		return n
	}
	small, large := pages(r.Small), pages(r.Large)
	t.Logf("the count reads %d pages with %d changes a record, %d with %d", small, r.Small.Items, large, r.Large.Items)
	if large > 3*small {
		t.Errorf("the count reads %d pages with %d changes a record and %d with %d: it grows with the history", small, r.Small.Items, large, r.Large.Items)
	}
}

// Deleting a service ends every link it keeps a record through, and settles
// what each record held on its component (#3820). Its live links are read in
// one statement a type and deleted in one, never one round trip a link. The
// series a record reaches are locked one each, so the locks held grow with
// the links up to linkSeriesCapDefault in one transaction; past it the
// delete ends them in parts (TestDeletingAServiceSettlesItsLinksAFewSeriesAtATime).
func TestQueryCostOfDeletingAServiceThatKeepsManyRecords(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	all := scope.Set{All: true}
	querycost.Check(t, querycost.Path{
		Name: "delete a service whose records reach a rule on every component they link",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into component (name, product_id) select n, (select id from product where name = 'generic-device')
				from (select 'ucc' union all select 'codec-' || i from generate_series(1, $1::int) i) v(n)`, items)
			db.Exec(t, `insert into manages_relationship (upstream_component_id, upstream_instance, downstream_component_id, key_id, value, by)
				select (select id from component where name = 'ucc'), 'zr-' || i, (select id from component where name = 'codec-' || i),
					(select id from property_type where name = 'ucc-room-id'), 'zr-' || i, 'seed'
				from generate_series(1, $1::int) i`, items)
			db.Exec(t, `insert into property (ts, owner_kind, component_id, property_type_id, instance, value, provenance, source)
				select now(), 'component', (select id from component where name = 'ucc'), (select id from property_type where name = 'call-state'),
					(select id::text from property_type where name = 'ucc-room-id') || ':zr-' || i, to_jsonb('idle'::text), 'observed', 'feed'
				from generate_series(1, $1::int) i`, items)
			if _, err := gw.CreateEventRule(ctx, "", storage.EventRuleSpec{Name: "in-call", SampleKey: "call-state",
				Fire: exprCriteria(`value == "active"`), Severity: "warning", FireEventType: "rule-fired"}, all); err != nil {
				t.Fatal(err)
			}
			return func() error { return gw.DeleteComponent(ctx, "", "ucc", all, all) }
		},
		PerItem: map[string]string{
			// At the default sizes the delete is one transaction. Past
			// linkSeriesCapDefault series it runs once a part, and each run
			// takes the keys lock (ITEMS=5000: 10 calls in 10 parts).
			"pg_advisory_xact_lock_shared": "the rules' keys lock, once in each part of a delete whose records reach more than linkSeriesCapDefault (500) series",
		},
		LocksPerItem: "a series lock for each rule series a linked record reaches, at most linkSeriesCapDefault (500) in one transaction",
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var left int
			if err := db.Conn.QueryRow(ctx, `select (select count(*) from component where name = 'ucc') + (select count(*) from manages_relationship)`).Scan(&left); err != nil {
				t.Fatal(err)
			}
			if left != 0 {
				t.Errorf("%d of the service and its links are left after its delete, want none", left)
			}
		},
	})
}

// An admin approves a batch of ambiguous matches in a fleet with as many links
// already live (#3761). Each item is decided in its own transaction, so its
// statements run once per item; none may read every live link to decide one.
func TestQueryCostOfApprovingABatch(t *testing.T) {
	t.Parallel()
	own := "each item is decided in its own transaction, so one refused leaves the rest to go through, and each reads only its own record"
	wake := "linking a record wakes its component's rules and systems, in the item's own transaction, reading only that record"
	querycost.Check(t, querycost.Path{
		Name:         "approve a batch of ambiguous matches among as many live links",
		LocksPerItem: "each item takes its own record's lock and row, and the manages lock a person's link takes, in its own transaction",
		PerItem: map[string]string{
			"advisory_xact_lock(hashtextextended(": own,
			"select pg_advisory_xact_lock":         own,
			"from service_record where service_id": own,
			"with recursive anc":                   own,
			"with live as":                         own,
			"insert into manages_relationship":     own,
			"from manages_relationship":            own,
			"from component where id = any($1::uuid[]) order by id for key share": own,
			"property_type property_type where id":                                own,
			"from unmatched_record where upstream_component_id":                   own,
			"select exists (select $4 from":                                       own,
			"delete from unmatched_record where":                                  own,
			"delete from service_record_field":                                    own,
			"insert into audit_log":                                               own,
			"begin":                                                               own,
			"commit":                                                              own,
			// #3820: a new link wakes what the record now describes.
			"insert into component_event_due":                                         wake,
			"select distinct r.downstream_component_id":                               wake,
			"insert into component_calc_rule_pending":                                 wake,
			"select distinct downstream_system_id::text from membership_relationship": wake,
		},
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := waitingFleet(t, db, items)
			sc := storage.ApprovalScopes{RelationshipScopes: storage.RelationshipScopes{ComponentRead: all, ComponentUpdate: all, SystemRead: all, SystemUpdate: all}, LocationRead: all}
			items_, err := gw.ListApprovals(ctx, storage.ApprovalFilter{}, sc)
			if err != nil {
				t.Fatal(err)
			}
			ds := make([]storage.ApprovalDecision, len(items_))
			for i, a := range items_ {
				ds[i] = storage.ApprovalDecision{ID: a.ID, Choice: a.Choices[0].ID}
			}
			return func() error {
				res, err := gw.ApproveApprovals(ctx, "", ds, sc)
				for _, r := range res {
					if err == nil && r.Err != nil {
						err = r.Err
					}
				}
				return err
			}
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var proposed, matched int
			if err := db.Conn.QueryRow(context.Background(), `select count(*) filter (where by = 'proposal'), count(*) filter (where by = 'match')
				from manages_relationship where ended_at is null`).Scan(&proposed, &matched); err != nil {
				t.Fatal(err)
			}
			// The batch is what the list showed, and it shows the newest 1,000.
			if proposed != min(items, 1000) || matched != items {
				t.Errorf("%d approved and %d matched links, want %d and %d", proposed, matched, min(items, 1000), items)
			}
		},
	})
}

// waitingFleet is a service with items records of each of two kinds among 3
// times as many components: d-n fits a-n and b-n, so it waits as an
// ambiguous match, and e-n fits c-n alone, so it links (#3761).
func waitingFleet(t testing.TB, db *querycost.DB, items int) *storage.PG {
	ctx := context.Background()
	gw := db.Gateway(t)
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	db.Exec(t, `insert into component (name, product_id) values ('ucc', (select id from product where name = 'generic-device'))`)
	db.Exec(t, `insert into component (name, product_id) select p || '-' || n, (select id from product where name = 'generic-device')
			from generate_series(1, $1::int) n, unnest(array['a', 'b', 'c']) p`, items)
	matchingService(t, db, gw, "ucc")
	// a-n and b-n both say X-n, so d-n is ambiguous; c-n alone says Y-n, so e-n links.
	db.Exec(t, `insert into property (ts, owner_kind, component_id, property_type_id, value, provenance, source)
			select now(), 'component', id, (select id from property_type where name = 'serial-number'),
				to_jsonb(case when name like 'c-%' then 'Y-' else 'X-' end || substr(name, 3)), 'observed', 'snmp'
			from component where name ~ '^[abc]-'`)
	db.Exec(t, `insert into unmatched_record (upstream_component_id, key_id, value, heard_count, first_heard_at, last_heard_at)
			select (select id from component where name = 'ucc'), (select id from property_type where name = 'ucc-device-id'), p || '-' || n, 1, now(), now()
			from generate_series(1, $1::int) n, unnest(array['d', 'e']) p`, items)
	db.Exec(t, `insert into service_record (service_id, key_id, value) select upstream_component_id, key_id, value from unmatched_record`)
	db.Exec(t, `insert into service_record_field (service_id, key_id, value, property_type_id, compared, said_value)
			select upstream_component_id, key_id, value, (select id from property_type where name = 'serial-number'), true,
				case when value like 'd-%' then 'X-' else 'Y-' end || substr(value, 3) from unmatched_record`)
	db.Exec(t, `update match_key set refilled = true`)
	if _, err := gw.MatchRecords(ctx); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"component", "service_record", "manages_relationship", "approval_rejection", "property", "metric_series"} {
		db.Exec(t, `analyze `+table)
	}
	return gw
}

// An admin opens Approvals with a batch of ambiguous matches waiting
// (#3761). The list is read in a fixed number of statements whatever the
// count: each one reads the whole list at once, bounded at the newest 1,000.
func TestQueryCostOfListingApprovals(t *testing.T) {
	t.Parallel()
	sc := storage.ApprovalScopes{RelationshipScopes: storage.RelationshipScopes{ComponentRead: all, ComponentUpdate: all, SystemRead: all, SystemUpdate: all}, LocationRead: all}
	querycost.Check(t, querycost.Path{
		Name: "list the approvals waiting",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			gw := waitingFleet(t, db, items)
			return func() error {
				got, err := gw.ListApprovals(context.Background(), storage.ApprovalFilter{}, sc)
				if err == nil && len(got) != min(items, 1000) {
					err = fmt.Errorf("%d items listed, want %d", len(got), min(items, 1000))
				}
				return err
			}
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var n int
			if err := db.Conn.QueryRow(context.Background(), `select count(*) from service_record where outcome = 'several'`).Scan(&n); err != nil {
				t.Fatal(err)
			}
			if n != items {
				t.Errorf("%d records wait, want %d", n, items)
			}
		},
	})
}

// An admin opens Approvals in a fleet where every record is linked and none
// waits (#3761). The list reads the records that wait, by their partial
// index, so what it reads does not grow with the linked records.
func TestQueryCostOfListingApprovalsAmongLinkedRecords(t *testing.T) {
	t.Parallel()
	sc := storage.ApprovalScopes{RelationshipScopes: storage.RelationshipScopes{ComponentRead: all, ComponentUpdate: all, SystemRead: all, SystemUpdate: all}, LocationRead: all}
	r := querycost.Check(t, querycost.Path{
		Name:         "list the approvals when only linked records exist",
		LogEveryPlan: true,
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			gw := waitingFleet(t, db, items)
			// Only the linked records stay: the ambiguous ones are let go.
			db.Exec(t, `delete from service_record where outcome = 'several'`)
			db.Exec(t, `analyze service_record`)
			return func() error {
				got, err := gw.ListApprovals(context.Background(), storage.ApprovalFilter{}, sc)
				if err == nil && len(got) != 0 {
					err = fmt.Errorf("%d items listed, want none", len(got))
				}
				return err
			}
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var linked int
			if err := db.Conn.QueryRow(context.Background(), `select count(*) from service_record where outcome = 'matched'`).Scan(&linked); err != nil {
				t.Fatal(err)
			}
			if linked != items {
				t.Errorf("%d linked records, want %d", linked, items)
			}
		},
	})
	found := false
	for sql, large := range r.Large.Costs {
		if !strings.Contains(sql, "from service_record s") || !strings.Contains(sql, "s.moved") {
			continue
		}
		found = true
		small := r.Small.Costs[sql]
		if large.Read < 0 || small.Read < 0 {
			t.Errorf("no plan was logged for the waiting-services read")
		}
		if large.Read > small.Read {
			t.Errorf("the read of the waiting services read %d rows with %d linked records and %d with %d: it must not grow", small.Read, r.Small.Items, large.Read, r.Large.Items)
		}
	}
	if !found {
		t.Error("the waiting-services read did not run")
	}
}
