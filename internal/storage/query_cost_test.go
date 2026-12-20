package storage_test

import (
	"context"
	"fmt"
	"strings"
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
				db.Exec(t, `insert into manages_relationship (upstream_component_id, key_id, value, upstream_instance, downstream_component_id, downstream_system_id, by)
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

// A service's poll lands on what its records are about, half of them
// components.
func TestQueryCostOfLandingMatchedRecords(t *testing.T) {
	t.Parallel()
	querycost.Check(t, landRecordsPath("land a service's batch, every record with a relationship", true))
}

// A service's batch of records no relationship names.
func TestQueryCostOfLandingUnmatchedRecords(t *testing.T) {
	t.Parallel()
	querycost.Check(t, landRecordsPath("land a service's batch, every record unmatched", false))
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
			db.Exec(t, `insert into system_member (system_id, component_id)
				select y.id, c.id from component c join system y on y.name = 'room-' || (1 + substr(c.name, 6)::int % $1::int)`, items/10)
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
			"select $3 from alarm_snooze":           own,
			"with lockable_rule as":                 own,
			"select id::text from alarm where":      own,
			"delete from alarm_snooze where":        own,
			"from system_member where component_id": own,
			"from unnest($1::uuid[]) as t(o) where": own,
			"advisory_xact_lock(hashtextextended(":  own,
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
			db.Exec(t, `insert into system_member (system_id, component_id) select s.id, c.id from system s join component c on c.name = 'bar-' || substr(s.name, 5)`)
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
			db.Exec(t, `insert into system_member (system_id, component_id) select s.id, c.id from system s join component c on c.name = 'bar-' || substr(s.name, 5)`)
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
