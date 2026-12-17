package storage_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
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
			root, err := gw.RaiseAlarm(ctx, "", "core", storage.AlarmSpec{Severity: "high", Message: "unreachable", DedupKey: "unreachable"})
			if err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into alarm (owner_kind, component_id, severity, message, dedup_key, root_alarm_id)
				select 'component', id, 'high', 'down', 'hand', $1::uuid from component where name like 'leaf-%'`, root.ID)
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

// landRecordsPath lands one batch of a service's records, one value of each
// lane per record: the ingest path every UCC platform poll and webhook takes
// (#3633). Half the records are about components and half about systems. With
// matched false no record has a relationship, so all of them are kept as
// unmatched records.
func landRecordsPath(name string, matched bool) querycost.Path {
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
				db.Exec(t, `insert into observation_relationship (upstream_component_id, key_id, value, upstream_instance, downstream_component_id, downstream_system_id, by)
					select u.id, (select id from property_type where name = $2), 'R-' || n, 'R-' || n, c.id, s.id, 'seed'
					from generate_series(1, $1::int) n cross join (select id from component where name = $3) u
					left join component c on c.name = 'codec-' || n left join system s on s.name = 'room-' || n`, items, key, service)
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
					o, ok := res[id].Owners[k]
					if !ok {
						b.Unmatched = append(b.Unmatched, storage.UnmatchedRecordWrite{ObservedByID: id, Key: k.Key, Value: k.Value, Count: 2, FirstAt: now, LastAt: now, Keys: []string{"participant-count"}})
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
			db.Exec(t, `update observation_relationship_live set last_reported_at = now() - interval '1 minute'`)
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
			if landed != wantLanded || unmatched != wantUnmatched {
				t.Errorf("%d values landed and %d records are unmatched, want %d and %d", landed, unmatched, wantLanded, wantUnmatched)
			}
		},
	}
}

// A service's batch lands on what its records are about.
func TestQueryCostOfLandingAServicesRecords(t *testing.T) {
	t.Parallel()
	querycost.Check(t, landRecordsPath("land a service's batch, every record with a relationship", true))
}

// A service's batch of records no relationship names.
func TestQueryCostOfLandingUnmatchedRecords(t *testing.T) {
	t.Parallel()
	querycost.Check(t, landRecordsPath("land a service's batch, every record unmatched", false))
}
