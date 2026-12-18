package storage_test

import (
	"context"
	"errors"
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
			ctx := context.Background()
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into component (name, product_id) select n, (select id from product limit 1) from unnest(array['core', 'access']) n`)
			db.Exec(t, `insert into component (name, product_id) select 'leaf-' || n, (select id from product limit 1) from generate_series(1, $1::int) n`, items)
			db.Exec(t, `insert into connection_relationship (downstream_component_id, upstream_component_id, by)
				select c.id, u.id, 'seed' from component c join component u on u.name = case when c.name = 'access' then 'core' else 'access' end
				where c.name = 'access' or c.name like 'leaf-%'`)
			db.Exec(t, unreachableSQL, `core`)
			db.Exec(t, unreachableSQL, `leaf-%`)
			db.Exec(t, `update alarm set root_alarm_id = (select a.id from alarm a join component c on c.id = a.component_id where c.name = 'core')
				where component_id in (select id from component where name like 'leaf-%')`)
			unrelate(t, gw, "connection", "access", "core")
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
			db.Exec(t, `insert into connection_relationship (downstream_component_id, upstream_component_id, by)
				select c.id, u.id, 'seed' from component c join component u on u.name = case when c.name = 'access' then 'core' else 'access' end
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
	db.Exec(t, `insert into management_relationship (upstream_component_id, upstream_instance, downstream_component_id, key_id, value, by)
		select (select id from component where name = 'ucc'), 'D-' || name, id, (select id from property_type where name = 'ucc-room-id'), 'D-' || name, 'seed'
		from component where name like 'codec-%'`)
	db.Exec(t, `insert into command (owner_kind, component_id, command_type_id, instance, status, dispatched_at, first_dispatched_at, delivery_count,
			relationship_type, relationship_id, target_kind, target_id, via_component_id)
		select 'component', r.downstream_component_id, (select id from command_type where name = 'reboot'), '', 'issued', now() - interval '1 minute', now() - interval '1 minute', 1,
			'management', r.id, 'component', r.downstream_component_id, r.upstream_component_id
		from management_relationship r`)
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
// landing through the observation relationship for its record key, as the bus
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
			db.Exec(t, `insert into observation_relationship (upstream_component_id, upstream_instance, downstream_system_id, key_id, value, by)
				select c.id, s.name, s.id, k.id, s.name, 'seed' from component c, system s, property_type k
				where c.name = 'bookings' and s.name like 'sys-%' and k.name = 'ucc-room-id'`)
			db.Exec(t, `insert into observation_relationship_live (relationship_id, last_reported_at) select id, now() from observation_relationship`)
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
				(select count(*) from observation_relationship_live where missing_since is not null),
				(select count(*) from observation_relationship_live where presence_written = 'missing')`).Scan(&missing, &written); err != nil {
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
			spec := `{"version": 1, "provides": [{"type": "observation", "serves": "booking", "instances": "records", "for": "system",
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
			db.Exec(t, `insert into observation_relationship (upstream_component_id, upstream_instance, downstream_system_id, key_id, value, by)
				select c.id, s.name, s.id, k.id, s.name, 'seed' from component c, system s, property_type k
				where c.name = 'bookings' and s.name like 'sys-%' and k.name = 'ucc-room-id'`)
			db.Exec(t, `insert into observation_relationship_live (relationship_id, last_reported_at)
				select id, now() - interval '1 hour' from observation_relationship`)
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
				(select count(*) from observation_relationship_live where missing_since is not null),
				(select count(*) from observation_relationship_live where presence_written = 'missing')`).Scan(&missing, &written); err != nil {
				t.Fatal(err)
			}
			if missing != items || written != items {
				t.Errorf("%d records marked missing and %d written, want %d", missing, written, items)
			}
		},
	})
}

// A switch connects, powers and hosts a large site, each port and outlet a row
// its driver lists (#3634). The fleet's list and the switch's own each read
// their rows, the words for them and their presence in a set number of
// statements.
func TestQueryCostOfListingRelationships(t *testing.T) {
	t.Parallel()
	var made, named, said int
	querycost.Check(t, querycost.Path{
		Name: "list the relationships and proposals of a large switch",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx, all := context.Background(), allRelScopes()
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into component (name, product_id) select 'core', (select id from product limit 1)`)
			db.Exec(t, `insert into component (name, product_id) select 'leaf-' || n, (select id from product limit 1) from generate_series(1, $1::int) n`, items)
			db.Exec(t, `insert into driver (name, label, version, spec) values ('a-switch', 'a-switch', '1.0.0',
				'{"version":1,"transport":"snmp","polls":[{"name":"ports","row":"port","schedule":{"every":"30s"},"request":{"walk":{"columns":["1.2"]}},"emits":[{"name":"outlet-state","extract":{"oid":"1.2"}}]}]}')`)
			db.Exec(t, `insert into endpoint (component, name, transport, driver_id) select c.id, 'snmp', 'snmp', d.id from component c, driver d where c.name = 'core' and d.name = 'a-switch'`)
			db.Exec(t, `insert into table_read (endpoint_id, function_name, read_at) select id, 'ports', now() from endpoint`)
			db.Exec(t, `insert into table_instance (endpoint_id, function_name, instance, last_observed_at) select e.id, 'ports', n::text, now() from endpoint e, generate_series(1, $1::int) n`, items)
			const leaves = ` from component u, component d where u.name = 'core' and d.name like 'leaf-%'`
			for _, ty := range []string{"power", "connection", "host", "management"} {
				db.Exec(t, `insert into `+ty+`_relationship (upstream_component_id, upstream_instance, downstream_component_id, by) select u.id, substr(d.name, 6), d.id, 'hand'`+leaves)
			}
			db.Exec(t, `insert into signal_relationship (upstream_component_id, upstream_instance, downstream_component_id, carries, by) select u.id, substr(d.name, 6), d.id, 'media', 'hand'`+leaves)
			// The switch reports the link of every port it has.
			var links []storage.PropertySampleWrite
			for n := 1; n <= items; n++ {
				links = append(links, storage.PropertySampleWrite{OwnerKind: "component", OwnerID: "core", Key: storage.PortLinkKey, Instance: fmt.Sprint(n), Value: "down", TS: time.Now().UTC()})
			}
			if err := insertProperties(ctx, gw, links); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `analyze`)
			return func() error {
				fleet, err := gw.ListRelationships(ctx, storage.RelationshipFilter{}, all)
				if err != nil {
					return err
				}
				core, err := gw.ListComponentRelationships(ctx, "core", "", all)
				if err != nil {
					return err
				}
				made, named, said = len(fleet.Relationships)+len(core.Relationships), 0, 0
				for _, r := range core.Relationships {
					if r.UpstreamRow == "port" && r.Presence == "live" {
						named++
					}
					if r.Type == "connection" && r.UpstreamState == "down" && r.UpstreamOff {
						said++
					}
				}
				return nil
			}
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			// Power and connection are on ports; the type's instances decide
			// which rows its word comes from.
			if made != 2*5*items || named < 2*items {
				t.Errorf("listed %d relationships and %d on a live port; want %d and at least %d", made, named, 10*items, 2*items)
			}
			// Every connection is on a port the switch said down, however many
			// there are, read in the same few statements.
			if said != items {
				t.Errorf("%d connections read their port down, want %d", said, items)
			}
		},
	})
}

// The approvals inbox holds a large site's proposals, every component plugged
// into one switch and proposed on a port (#3754). A page of the inbox, the next
// page, and a page for a caller who reads only some of the components each read
// their rows, their words and what the caller may decide in a set number of
// statements, and the page reads a set number of pages whatever the length of
// the queue.
func TestQueryCostOfThePageOfApprovals(t *testing.T) {
	t.Parallel()
	var first, second, scoped, waiting, readable int
	r := querycost.Check(t, querycost.Path{
		Name: "page through a large inbox of proposed relationships",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into component (name, product_id) select 'core', (select id from product limit 1)`)
			db.Exec(t, `insert into component (name, product_id) select 'leaf-' || n, (select id from product limit 1) from generate_series(1, $1::int) n`, items)
			db.Exec(t, `insert into relationship_proposal (relationship_type, upstream_component_id, upstream_instance, downstream_component_id, source, evidence, proposed_at)
				select 'connection', u.id, 'ge' || substr(d.name, 6), d.id, 'switch-tables', '[{"table":"lldpRemTable","row":"0.1.1","field":"lldpRemSysName","value":"x","port":"ge1"}]',
					timestamptz '2026-12-01' + (substr(d.name, 6)::int) * interval '1 second'
				from component u, component d where u.name = 'core' and d.name like 'leaf-%'`)
			db.Exec(t, `analyze`)
			var some []string
			rows, err := db.Conn.Query(ctx, `select id::text from component where name = 'core' or name in (select 'leaf-' || n from generate_series(1, $1::int) n)`, min(100, items))
			if err != nil {
				t.Fatal(err)
			}
			for rows.Next() {
				var id string
				if err := rows.Scan(&id); err != nil {
					t.Fatal(err)
				}
				some = append(some, id)
			}
			rows.Close()
			readable = len(some) - 1 // the switch is read but proposes nothing as a downstream
			all := scope.Set{All: true}
			full := storage.ApprovalScopes{RelationshipScopes: allRelScopes(), LocationRead: all}
			part := storage.ApprovalScopes{RelationshipScopes: storage.RelationshipScopes{ComponentRead: scope.Set{IDs: some}, ComponentUpdate: scope.Set{IDs: some[:min(50, len(some))]},
				SystemRead: all, SystemUpdate: all}, LocationRead: all}
			return func() error {
				a, err := gw.ListApprovals(ctx, storage.ApprovalFilter{State: "waiting"}, full)
				if err != nil {
					return err
				}
				b, err := gw.ListApprovals(ctx, storage.ApprovalFilter{State: "waiting", Offset: 50}, full)
				if err != nil {
					return err
				}
				c, err := gw.ListApprovals(ctx, storage.ApprovalFilter{State: "waiting"}, part)
				if err != nil {
					return err
				}
				first, second, scoped, waiting = len(a.Items), len(b.Items), len(c.Items), a.Waiting
				return nil
			}
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			if first != min(50, items) || second != max(0, min(50, items-50)) || scoped != min(50, readable) || waiting != items {
				t.Errorf("pages of %d, %d and %d (scoped), %d waiting; want %d, %d, %d and %d", first, second, scoped, waiting, min(50, items), max(0, min(50, items-50)), min(50, readable), items)
			}
		},
	})
	// The page of a caller who reads everything walks the index in the order
	// proposed and stops at the page: it reads no more at the larger size, and
	// does not scan the table. (A caller who reads only some components pays for
	// the scope's own expansion, which is not this page's.)
	pages := func(run querycost.Run) (most int64, found int) {
		for sql, c := range run.Costs {
			if strings.Contains(sql, "from approval_item a where") && strings.Contains(sql, " limit $") && !strings.Contains(sql, "vis_comp") {
				most, found = max(most, c.Pages/max(c.Calls, 1)), found+1
				// Postgres scans a small table on purpose, so the index is asked
				// for only once the queue is big enough that a scan would show.
				if run.Items >= 1000 && strings.Contains(c.Plan, "Seq Scan on public.relationship_proposal") {
					t.Errorf("the page of %d items scanned the table:\n%s", run.Items, c.Plan)
				}
			}
		}
		return most, found
	}
	small, foundSmall := pages(r.Small)
	large, foundLarge := pages(r.Large)
	if foundSmall != 1 || foundLarge != 1 {
		t.Fatalf("found %d and %d statements for the page, want one each", foundSmall, foundLarge)
	}
	// A page holds at most 50 items, so a queue shorter than that reads fewer
	// rows. The rows a page gains between the two sizes may add a few pages
	// each; past that, more items in the queue must add nothing.
	extraRows := int64(max(0, min(r.Large.Items, storage.ApprovalDefaultPage)-min(r.Small.Items, storage.ApprovalDefaultPage)))
	if large > 2*small+20+5*extraRows {
		t.Errorf("the page reads %d pages a call at %d items and %d at %d: it should not grow with the queue", small, r.Small.Items, large, r.Large.Items)
	}
}

// A bulk power cycle: many components fed by one PDU are cycled at once, each
// through its own outlet. The settlement of each outlet finds its own issued
// cycle among everyone's, and that find must be an index search, not a read of
// every issued cycle, or a bulk cycle grows with the square of its size
// (#3634).
func TestQueryCostOfSettlingBulkPowerCycles(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name: "read the settlement of each outlet of one PDU that is cycling its components",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into component (name, product_id) select 'pdu', (select id from product limit 1)`)
			db.Exec(t, `insert into component (name, product_id) select 'display-' || n, (select id from product limit 1) from generate_series(1, $1::int) n`, items)
			db.Exec(t, `insert into power_relationship (upstream_component_id, upstream_instance, downstream_component_id, by)
				select (select id from component where name = 'pdu'), substr(c.name, 9), c.id, 'hand' from component c where c.name like 'display-%'`)
			// Ordinary commands in the same table, which no power series wants.
			db.Exec(t, `insert into command (owner_kind, component_id, command_type_id, instance, status, ts)
				select 'component', c.id, (select id from command_type where name = 'reboot'), '', 'issued', now() - interval '1 minute' from component c where c.name like 'display-%'`)
			db.Exec(t, `insert into command (owner_kind, component_id, command_type_id, instance, status, ts, relationship_type, relationship_id, target_kind, target_id, target_instance, via_component_id)
				select 'component', r.downstream_component_id, (select id from command_type where name = 'power-cycle'), '', 'issued', now(),
					'power', r.id, 'component', r.downstream_component_id, r.upstream_instance, r.upstream_component_id
				from power_relationship r`)
			var pdu string
			if err := db.Conn.QueryRow(ctx, `select id::text from component where name = 'pdu'`).Scan(&pdu); err != nil {
				t.Fatal(err)
			}
			return func() error {
				for i := 1; i <= items; i++ {
					if _, err := gw.CommandSettlement(ctx, "component", pdu, "power-cycle", strconv.Itoa(i)); err != nil {
						return err
					}
				}
				return nil
			}
		},
		PerItem: map[string]string{
			"case when c.relationship_id is not null": "each outlet is its own series, read on its own",
			"select ts, executed_at is not null":      "each outlet is its own series, read on its own",
			"select nullif(value":                     "each outlet is its own series, read on its own",
			"select now()":                            "each outlet is its own series, read on its own",
			"select id, name, coalesce(label":         "each outlet is its own series, read on its own",
			"select c.dispatched_at is not null":      "each outlet is its own series, read on its own",
			"with recursive inst(instance, source)":   "each outlet is its own series, read on its own",
			"select status, settle_after_seconds":     "each outlet is its own series, read on its own",
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var open int
			if err := db.Conn.QueryRow(context.Background(), `select count(*) from command where relationship_type = 'power' and status = 'issued'`).Scan(&open); err != nil {
				t.Fatal(err)
			}
			if open != items {
				t.Errorf("%d power cycles are still issued, want all %d: each is inside its settle window", open, items)
			}
		},
	})
}

// outletFleet fills db with one PDU and items displays, each on an outlet of its
// own that draws 1.2 A, on and saying so, and a rule on every display that reads
// its outlet's current. It returns the landing of a reading in which every outlet
// fell to 0.01 A.
func outletFleet(t testing.TB, db *querycost.DB, items int) func() error {
	ctx := context.Background()
	gw := db.Gateway(t)
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	gw.EventKicks()
	db.Exec(t, `insert into component (name, product_id) select n, (select id from product where name = 'generic-device') from unnest(array['pdu']) n`)
	db.Exec(t, `insert into component (name, product_id) select 'display-' || n, (select id from product where name = 'generic-device') from generate_series(1, $1::int) n`, items)
	db.Exec(t, `insert into power_relationship (upstream_component_id, upstream_instance, downstream_component_id, by)
		select (select id from component where name = 'pdu'), substr(name, 9), id, 'seed' from component where name like 'display-%'`)
	if _, err := gw.CreateEventRule(ctx, "", storage.EventRuleSpec{Name: drawsNothing, SampleKey: "power-state",
		Fire: rules.Criteria{Expr: drawFire}, Severity: "average", FireEventType: "rule-fired", ComponentRead: scope.Set{All: true}}, scope.Set{All: true}); err != nil {
		t.Fatal(err)
	}
	db.Exec(t, `insert into component_event_rule_binding (rule_id, product_id, official)
		select r.id, p.id, false from component_event_rule r, product p where r.name = $1 and p.name = 'generic-device'`, drawsNothing)
	db.Exec(t, `insert into property (ts, owner_kind, component_id, property_type_id, instance, value, provenance, source)
		select now() - interval '1 minute', 'component', c.id, (select id from property_type where name = 'power-state'), '', '"on"', 'observed', 'poll'
		from component c where c.name like 'display-%'`)
	var pdu string
	if err := db.Conn.QueryRow(ctx, `select id::text from component where name = 'pdu'`).Scan(&pdu); err != nil {
		t.Fatal(err)
	}
	land := func(amps float64, at time.Time) error {
		g := storage.IngestGroup{Writer: storage.PushWriter()}
		for n := 1; n <= items; n++ {
			g.Metrics = append(g.Metrics, storage.MetricSampleWrite{OwnerKind: "component", OwnerID: pdu, Key: "outlet-current",
				Instance: strconv.Itoa(n), Value: amps, Source: "poll", TS: at})
		}
		res, err := gw.LandBatch(ctx, storage.IngestBatch{BatchID: fmt.Sprintf("pdu-%v", amps), Writer: storage.PushWriter(), Groups: []storage.IngestGroup{g}})
		if err == nil && (!res.Landed || len(res.Refused) != 0) {
			err = fmt.Errorf("the PDU's batch was refused: %+v", res)
		}
		return err
	}
	now := time.Now().UTC()
	if err := land(1.2, now.Add(-30*time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := gw.EventTick(ctx); err != nil {
		t.Fatal(err)
	}
	// Everything the first reading marked is evaluated, so what is left is the second's.
	db.Exec(t, `delete from component_event_due`)
	db.Exec(t, `analyze`)
	return func() error { return land(0.01, now) }
}

// A PDU's poll brings a new current for every outlet (#3634): the landing finds
// the displays whose rules read them, and marks them, in one read and one write.
func TestQueryCostOfLandingAPDUThatDisplaysRead(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name: "land a PDU's poll that wakes a display per outlet",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			return outletFleet(t, db, items)
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var marked int
			if err := db.Conn.QueryRow(context.Background(), `select count(*) from component_event_due where upstream_moved`).Scan(&marked); err != nil {
				t.Fatal(err)
			}
			if marked != items {
				t.Errorf("the landing marked %d displays, want %d", marked, items)
			}
		},
	})
}

// The event pass after that landing evaluates each display it marked, in one
// batch as large as a pass takes (2,000 marks), so what it runs is once per
// pass, whatever the pass holds. A smaller batch only runs it more times.
func TestQueryCostOfEvaluatingTheDisplaysAPDUWoke(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name:         "evaluate the displays a PDU's poll marked",
		LocksPerItem: "a batch locks each mark it evaluates and each series it writes",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			land := outletFleet(t, db, items)
			if err := land(); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `analyze`)
			gw := db.Gateway(t)
			gw.EventKicks() // the pass runs when asked, not inside the landing
			pass := storage.NewPipeline(gw, storage.PipelineOptions{BatchSize: items})
			return func() error {
				// A backlog larger than a pass drains over passes.
				for range 50 {
					if err := pass.EventTick(context.Background()); err != nil {
						return err
					}
					var left int
					if err := db.Conn.QueryRow(context.Background(), `select count(*) from component_event_due where upstream_moved`).Scan(&left); err != nil {
						return err
					}
					if left == 0 {
						return nil
					}
				}
				return errors.New("marks still left after 50 passes")
			}
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var open int
			if err := db.Conn.QueryRow(context.Background(), `select count(*) from alarm a join component_event_rule r on r.id = a.raised_by_rule_id
				where r.name = $1 and a.cleared_at is null`, drawsNothing).Scan(&open); err != nil {
				t.Fatal(err)
			}
			if open != items {
				t.Errorf("the pass raised %d alarms, want %d", open, items)
			}
		},
	})
}

// A component fed by many supplies is asked which power cycles it has: the
// answer is read in the same few statements however many feed it (#3753).
func TestQueryCostOfListingTheCyclesAComponentHas(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name: "list the power cycles of a component fed by many outlets",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into driver (name, label, version, spec) values ('a-pdu', 'a-pdu', '1.0.0',
				'{"version": 1, "transport": "https", "commands": [{"command_type": "set-outlet", "request": {"method": "POST", "path": "/o", "body": {"outlet": "${arg.outlet}", "state": "${arg.state}"}}}],
				 "provides": [{"type": "power", "instances": "outlets", "values": ["outlet-state"], "state": {"key": "outlet-state", "off": ["off"]},
				 "operations": {"power-cycle": {"command": "set-outlet", "outlet": "$instance", "state": "reboot"}}}]}')`)
			db.Exec(t, `insert into component (name, product_id) select 'display', (select id from product limit 1)`)
			db.Exec(t, `insert into component (name, product_id) select 'pdu-' || n, (select id from product limit 1) from generate_series(1, $1::int) n`, items)
			db.Exec(t, `insert into endpoint (component, name, transport, driver_id) select c.id, 'api', 'https', d.id from component c, driver d where c.name like 'pdu-%' and d.name = 'a-pdu'`)
			db.Exec(t, `insert into power_relationship (upstream_component_id, upstream_instance, downstream_component_id, by)
				select c.id, '1', (select id from component where name = 'display'), 'hand' from component c where c.name like 'pdu-%'`)
			var display string
			if err := db.Conn.QueryRow(ctx, `select id::text from component where name = 'display'`).Scan(&display); err != nil {
				t.Fatal(err)
			}
			all := scope.Set{All: true}
			return func() error {
				got, err := gw.ListDerivedCommands(ctx, display, storage.CommandRouteScopes{ComponentRead: all, CommandIssue: all})
				if err != nil {
					return err
				}
				if len(got) != items {
					return fmt.Errorf("%d cycles listed, want %d", len(got), items)
				}
				return nil
			}
		},
	})
}

// A component on an outlet that feeds many others is asked which cycles it
// has: the answer says no, naming the others, in the same few statements
// however many share the outlet (#3753).
func TestQueryCostOfSayingNoToACycleOfASharedOutlet(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name: "list the cycles of a component on an outlet that feeds many",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into driver (name, label, version, spec) values ('a-pdu', 'a-pdu', '1.0.0',
				'{"version": 1, "transport": "https", "commands": [{"command_type": "set-outlet", "request": {"method": "POST", "path": "/o", "body": {"outlet": "${arg.outlet}", "state": "${arg.state}"}}}],
				 "provides": [{"type": "power", "instances": "outlets", "values": ["outlet-state"], "state": {"key": "outlet-state", "off": ["off"]},
				 "operations": {"power-cycle": {"command": "set-outlet", "outlet": "$instance", "state": "reboot"}}}]}')`)
			db.Exec(t, `insert into driver (name, label, version, spec) values ('a-pdu-reader', 'a-pdu-reader', '1.0.0',
				'{"version": 1, "transport": "http", "polls": [{"name": "outlets", "schedule": {"every": "30s"}, "request": {"path": "/outlets"}, "records": "outlets", "row": "outlet", "instance": {"jsonpath": "id"}, "emits": [{"name": "outlet-state", "extract": {"jsonpath": "state"}}]}]}')`)
			db.Exec(t, `insert into component (name, product_id) select 'pdu', (select id from product limit 1)`)
			db.Exec(t, `insert into component (name, product_id) select 'display-' || n, (select id from product limit 1) from generate_series(0, $1::int) n`, items)
			db.Exec(t, `insert into endpoint (component, name, transport, driver_id) select c.id, 'api', 'https', d.id from component c, driver d where c.name = 'pdu' and d.name = 'a-pdu'`)
			db.Exec(t, `insert into endpoint (component, name, transport, driver_id) select c.id, 'read', 'http', d.id from component c, driver d where c.name = 'pdu' and d.name = 'a-pdu-reader'`)
			db.Exec(t, `insert into table_read (endpoint_id, function_name, read_at) select id, 'outlets', now() from endpoint where name = 'read'`)
			db.Exec(t, `insert into table_instance (endpoint_id, function_name, instance, last_observed_at) select id, 'outlets', '1', now() from endpoint where name = 'read'`)
			db.Exec(t, `insert into power_relationship (upstream_component_id, upstream_instance, downstream_component_id, by)
				select (select id from component where name = 'pdu'), '1', c.id, 'hand' from component c where c.name like 'display-%'`)
			var display string
			if err := db.Conn.QueryRow(ctx, `select id::text from component where name = 'display-0'`).Scan(&display); err != nil {
				t.Fatal(err)
			}
			all := scope.Set{All: true}
			return func() error {
				got, err := gw.ListDerivedCommands(ctx, display, storage.CommandRouteScopes{ComponentRead: all, CommandIssue: all})
				if err != nil {
					return err
				}
				if len(got) != 1 || got[0].Allowed || !strings.Contains(got[0].Reason, "also powers") {
					return fmt.Errorf("listed %+v, want one that says the outlet feeds others", got)
				}
				return nil
			}
		},
	})
}

// reportedFixture fills db with a service that observes items records, half
// components and half systems, and lands a metric, a property and an event on
// each, and a log line on each component, all through the service (#3739).
// It returns the service's id.
func reportedFixture(t testing.TB, db *querycost.DB, items int) (*storage.PG, string) {
	t.Helper()
	ctx := context.Background()
	gw := db.Gateway(t)
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	const service = "ucc"
	db.Exec(t, `insert into component (name, product_id) values ($1, (select id from product limit 1))`, service)
	db.Exec(t, `insert into component (name, product_id) select 'codec-' || n, (select id from product limit 1) from generate_series(1, $1::int, 2) n`, items)
	db.Exec(t, `insert into system (name) select 'room-' || n from generate_series(2, $1::int, 2) n`, items)
	db.Exec(t, `insert into observation_relationship (upstream_component_id, key_id, value, upstream_instance, downstream_component_id, downstream_system_id, by)
		select u.id, (select id from property_type where name = 'ucc-room-id'), 'R-' || n, 'R-' || n, c.id, s.id, 'seed'
		from generate_series(1, $1::int) n cross join (select id from component where name = $2) u
		left join component c on c.name = 'codec-' || n left join system s on s.name = 'room-' || n`, items, service)
	var id string
	if err := db.Conn.QueryRow(ctx, `select id::text from component where name = $1`, service).Scan(&id); err != nil {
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
		f.Metrics = append(f.Metrics, storage.MetricSampleWrite{OwnerKind: o.Kind, OwnerID: o.ID, Key: "participant-count", Value: 3, TS: at, Source: service + "/http"})
		f.Properties = append(f.Properties, storage.PropertySampleWrite{OwnerKind: o.Kind, OwnerID: o.ID, Key: "call-state", Value: "active", TS: at, Source: service + "/http"})
		f.Events = append(f.Events, storage.EventWrite{OwnerKind: o.Kind, OwnerID: o.ID, Key: "call-started", Message: "started", TS: at, Source: service + "/http"})
		if o.Kind == "component" {
			f.LogLines = append(f.LogLines, storage.LogLineWrite{OwnerKind: "component", OwnerID: o.ID, ObservedByID: id, Source: "rooms", Message: "joined", TS: at})
		}
	}
	if _, err := gw.LandBatch(ctx, storage.IngestBatch{BatchID: "reported-fixture", Writer: storage.PushWriter(), Fanned: f}); err != nil {
		t.Fatal(err)
	}
	db.Exec(t, `analyze`)
	return gw, id
}

// The service's page reads what it reported on its records (#3739): its
// current values, then its events, then its log lines, for a reader who may
// view the components and none of the systems, so half of each is counted and
// half is read. Each read is a fixed number of statements, whatever the
// number of records.
func TestQueryCostOfReadingWhatAServiceReported(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name: "read the values, events and log lines a service reported",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx, all := context.Background(), scope.Set{All: true}
			gw, id := reportedFixture(t, db, items)
			return func() error {
				v, err := gw.ReportedValues(ctx, id, 200, all, scope.Set{})
				if err != nil {
					return err
				}
				if v.Total != items || v.Hidden != items {
					return fmt.Errorf("%d values viewable and %d hidden, want %d of each", v.Total, v.Hidden, items)
				}
				e, err := gw.ReportedEvents(ctx, id, storage.Trailing(24*time.Hour), 200, all, scope.Set{})
				if err != nil {
					return err
				}
				if len(e.Rows) != min(200, (items+1)/2) || e.Hidden != min(items/2, storage.ReportedHiddenCap) {
					return fmt.Errorf("%d events read and %d hidden, want %d and %d", len(e.Rows), e.Hidden, min(200, (items+1)/2), min(items/2, storage.ReportedHiddenCap))
				}
				l, err := gw.ReportedLogs(ctx, id, storage.Trailing(24*time.Hour), 200, storage.LogFilter{}, all)
				if err != nil {
					return err
				}
				if len(l.Rows) != min(200, (items+1)/2) || l.Hidden != 0 {
					return fmt.Errorf("%d lines read and %d hidden, want %d and 0", len(l.Rows), l.Hidden, min(200, (items+1)/2))
				}
				return nil
			}
		},
	})
}

// The side panel reads what a service reported on one thing (#3739): its
// values, events and log lines for one component, and its values and events
// for one system. The filter goes into the SQL, so the read costs one thing's
// rows and never the service's records: the same statements, and the rows read
// do not grow with them.
func TestQueryCostOfReadingWhatAServiceReportedOnOneThing(t *testing.T) {
	t.Parallel()
	r := querycost.Check(t, querycost.Path{
		Name:         "read what a service reported on one component and on one system",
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
					if len(v.Rows) != 2 || v.Total != 2 || v.Hidden != 0 {
						return fmt.Errorf("%s: %d values, total %d, hidden %d, want 2, 2, 0", one.Kind, len(v.Rows), v.Total, v.Hidden)
					}
					e, err := gw.ReportedEvents(ctx, id, storage.Trailing(24*time.Hour), 200, all, all, one)
					if err != nil {
						return err
					}
					if len(e.Rows) != 1 || e.Hidden != 0 {
						return fmt.Errorf("%s: %d events, hidden %d, want 1, 0", one.Kind, len(e.Rows), e.Hidden)
					}
					l, err := gw.ReportedLogs(ctx, id, storage.Trailing(24*time.Hour), 200, storage.LogFilter{}, all, one)
					if err != nil {
						return err
					}
					if want := map[string]int{"component": 1, "system": 0}[one.Kind]; len(l.Rows) != want || l.Hidden != 0 {
						return fmt.Errorf("%s: %d log lines, hidden %d, want %d, 0", one.Kind, len(l.Rows), l.Hidden, want)
					}
				}
				return nil
			}
		},
	})
	// The filter is in the SQL, but a filter is only as cheap as the index that
	// answers it: without one, the read walks every row the service sent in the
	// range to return one thing's. So each statement's rows read, and its pages
	// per call, must stay put as the service's records grow ten times over. Every
	// plan is logged so a statement that was never planned cannot pass.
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
			t.Errorf("a statement reads %d rows at %d items and %d at %d: it reads what the service reported on others to return one thing's\n%s\n%s", small.Read, r.Small.Items, large.Read, r.Large.Items, short, large.Plan)
		}
		if perSmall, perLarge := small.Pages/max(small.Calls, 1), large.Pages/max(large.Calls, 1); perLarge > 2*perSmall && perLarge-perSmall >= 10 {
			t.Errorf("a statement reads %d pages a call at %d items and %d at %d\n%s\n%s", perSmall, r.Small.Items, perLarge, r.Large.Items, short, large.Plan)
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
func TestQueryCostOfReadingWhatAServiceReportedDoesNotReadHistory(t *testing.T) {
	t.Parallel()
	const deep = 3 // the series given a history, the first the read picks
	r := querycost.Check(t, querycost.Path{
		Name:         "read the values a service reported on systems that keep a long history",
		LogEveryPlan: true,
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx, all := context.Background(), scope.Set{All: true}
			gw, id := reportedFixture(t, db, items)
			db.Exec(t, `insert into property (ts, owner_kind, system_id, property_type_id, instance, value, provenance, source, observed_by_id)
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

// A service's batch lands a log line on each component its records are about,
// beside a metric, a property and an event on every record: the lines add one
// statement, not one per line (#3739).
func TestQueryCostOfLandingLogLinesOnTheirRecords(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name:         "land a service's batch with a log line on each component",
		LocksPerItem: "a property value is written under its owner's own lock (ADR-1747), and each record here has an owner of its own",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw, id := reportedFixture(t, db, items)
			keys := make([]storage.IdentityKey, items)
			for n := range keys {
				keys[n] = storage.IdentityKey{Key: "ucc-room-id", Value: fmt.Sprintf("R-%d", n+1)}
			}
			db.Exec(t, `update observation_relationship_live set last_reported_at = now() - interval '1 minute'`)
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
						f.LogLines = append(f.LogLines, storage.LogLineWrite{OwnerKind: "component", OwnerID: o.ID, ObservedByID: id, Source: "rooms", Message: "again"})
					}
				}
				_, err = gw.LandBatch(ctx, storage.IngestBatch{BatchID: "reported-lines", Writer: storage.PushWriter(), Fanned: f})
				return err
			}
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var n int
			if err := db.Conn.QueryRow(context.Background(), `select count(*) from log_line where message = 'again' and observed_by_id is not null`).Scan(&n); err != nil {
				t.Fatal(err)
			}
			if want := (items + 1) / 2; n != want {
				t.Errorf("%d lines landed, want %d", n, want)
			}
		},
	})
}

// A service reports a value on a system through a relationship, and the landing
// writes it only when it changes the series' newest row, so each landing reads
// that one row first (#3739). The read must be a probe of the series' index and
// cost the same whatever history the series holds: a series on a system with
// months of samples must land as fast as a new one. The history here is older
// than the value in force, and the landed value alternates so a row is written.
func TestQueryCostOfLandingASystemPropertyReadsOneRowOfItsSeries(t *testing.T) {
	t.Parallel()
	var landed int
	r := querycost.Check(t, querycost.Path{
		Name:         "land a service's value on a system whose series keeps a long history",
		LogEveryPlan: true,
		LocksPerItem: "a property value is written under its owner's own lock (ADR-1747)",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw, id := reportedFixture(t, db, items)
			db.Exec(t, `insert into property (ts, owner_kind, system_id, property_type_id, instance, value, provenance, source, observed_by_id)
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
// service on an observation relationship (#3739). It must be one index search
// per listed component, never a scan of the relationships per component, with
// a few services among the components and thousands of relationships.
func TestQueryCostOfListingComponentsThatMayBeServices(t *testing.T) {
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
			// Every tenth component is a service holding a share of the relationships.
			db.Exec(t, `insert into observation_relationship (upstream_component_id, upstream_instance, downstream_system_id, key_id, value, by)
				select c.id, s.name, s.id, k.id, s.name, 'seed'
				from (select id, row_number() over (order by name) rn from component where name like 'comp-%') c
				join (select id, name, row_number() over (order by name) rn from system where name like 'sys-%') s
				  on c.rn % 10 = 0 and s.rn % (greatest($1::int, 10) / 10) = c.rn / 10 % (greatest($1::int, 10) / 10)
				cross join (select id from property_type where name = 'ucc-room-id') k`, items)
			db.Exec(t, `analyze`)
			var services int
			if err := db.Conn.QueryRow(ctx, `select count(distinct upstream_component_id) from observation_relationship`).Scan(&services); err != nil {
				t.Fatal(err)
			}
			if services == 0 {
				t.Fatal("no services among the components")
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
				if len(got) < items || n != services {
					return fmt.Errorf("%d components listed, %d say they report on others, want at least %d and %d", len(got), n, items, services)
				}
				return nil
			}
		},
	})
}
