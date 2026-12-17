package storage_test

import (
	"context"
	"fmt"
	"testing"
	"time"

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

// A service pushes a record for each system of a large fleet (#3633), each
// landing through the observation relationship for its record key, as the bus
// lands it: one read places them all, one transaction lands them.
func TestQueryCostOfLandingAServicesRecords(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name: "land a push of one record per system",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into component (name, product_id) select 'bookings', id from product where name = 'generic-service'`)
			db.Exec(t, `insert into system (name) select 'sys-' || n from generate_series(1, $1::int) n`, items)
			db.Exec(t, `insert into observation_relationship (upstream_component_id, upstream_instance, downstream_system_id, key_id, value, by)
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
				found, err := gw.ResolveIdentityBindings(ctx, map[string][]storage.IdentityKey{service: keys})
				if err != nil {
					return err
				}
				fanned := storage.FannedRows{Writer: storage.FanoutWriter(service)}
				for i, k := range keys {
					o, ok := found[service].Owners[k]
					if !ok {
						return fmt.Errorf("record %s matched no relationship", k.Value)
					}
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
