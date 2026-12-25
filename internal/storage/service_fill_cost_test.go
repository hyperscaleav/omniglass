package storage_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest/querycost"
)

// What a platform that serves the whole fleet costs (#3756): one component that
// fills a slot on every system. Each path below runs the same statements for a
// few hundred systems as for a few, and takes no lock for each.

// servedFleet is items systems of one standard, each managed by the platform
// "ucc", whose slot asks for it when slotted. A second platform, "ucc-b", manages
// none.
func servedFleet(t testing.TB, db *querycost.DB, items int, slotted bool) *storage.PG {
	t.Helper()
	ctx := context.Background()
	gw := db.Gateway(t)
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateProduct(ctx, "", storage.Product{Name: "ucc-product", Label: "UCC", Kind: string(storage.ProductService), ComponentType: "ucc-service"}); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateStandard(ctx, "", storage.Standard{Name: "served", Label: "Served"}); err != nil {
		t.Fatal(err)
	}
	db.Exec(t, `insert into component (name, product_id) select n, p.id from product p, unnest(array['ucc', 'ucc-b']) n where p.name = 'ucc-product'`)
	db.Exec(t, `insert into system (name, standard_id) select 'room-' || n, (select id from standard where name = 'served') from generate_series(1, $1::int) n`, items)
	db.Exec(t, `insert into manages_relationship (upstream_component_id, upstream_instance, downstream_system_id, key_id, value, by)
		select (select id from component where name = 'ucc'), s.name, s.id, (select id from property_type where name = 'ucc-room-id'), s.name, 'seed' from system s where s.name like 'room-%'`)
	db.Exec(t, `insert into manages_relationship_live (relationship_id, last_reported_at, presence_written) select id, now(), 'live' from manages_relationship`)
	if slotted {
		if _, err := gw.SetSystemSlot(ctx, "", "standard", "served", askForPlatform); err != nil {
			t.Fatal(err)
		}
		filled(t, db, items)
		db.Exec(t, `delete from system_event_rule_due`)
	}
	for _, table := range []string{"system", "component", "manages_relationship", "slot_fill"} {
		db.Exec(t, `analyze `+table)
	}
	return gw
}

var askForPlatform = storage.SystemSlotSpec{Name: "meetings", AcceptedTypes: []string{"ucc-service"}}

func filled(t testing.TB, db *querycost.DB, want int) {
	t.Helper()
	var n int
	if err := db.Conn.QueryRow(context.Background(), `select count(*) from slot_fill`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != want {
		t.Fatalf("%d slots are filled, want %d", n, want)
	}
}

func TestQueryCostOfAStandardAskingForAPlatform(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name:         "a standard's slot comes to ask for the platform its systems have",
		LocksPerItem: "a slot's declaration moves every system built to the standard, and each one's health is locked up to 1,000 of them (maxHealthLocks)",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			gw := servedFleet(t, db, items, false)
			return func() error {
				_, err := gw.SetSystemSlot(context.Background(), "", "standard", "served", askForPlatform)
				return err
			}
		},
		Verify: filled,
	})
}

func TestQueryCostOfAPlatformGoingDown(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name: "a platform that fills a slot on every system goes down",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			gw := servedFleet(t, db, items, true)
			return func() error {
				_, err := gw.RaiseAlarm(context.Background(), "", "ucc", storage.AlarmSpec{Severity: "high", Message: "down", DedupKey: "down"})
				return err
			}
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var n int
			if err := db.Conn.QueryRow(context.Background(), `select count(distinct system_id) from system_event_rule_due`).Scan(&n); err != nil {
				t.Fatal(err)
			}
			if n != items {
				t.Errorf("%d systems are due, want %d", n, items)
			}
		},
	})
}

// The platform reads its whole list and it is empty, so it dropped every system
// it fills: each is marked for its rules by the statement that notes it.
func TestQueryCostOfAPlatformDroppingEverySystem(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name:         "a platform that fills a slot on every system lists none of them any more",
		LocksPerItem: "the presence is written on each system in batches of 1,000 (recordPresenceWrite), and each write locks what it writes on",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			gw := servedFleet(t, db, items, true)
			return func() error {
				var ucc string
				if err := db.Conn.QueryRow(context.Background(), `select id::text from component where name = 'ucc'`).Scan(&ucc); err != nil {
					return err
				}
				_, err := gw.LandBatch(context.Background(), storage.IngestBatch{BatchID: "drops", Groups: []storage.IngestGroup{{
					Writer: storage.OutpostWriter(ucc, "ep"), RecordRead: &storage.RecordReadWrite{Key: "ucc-room-id", Values: []string{}}}}})
				return err
			}
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var n int
			if err := db.Conn.QueryRow(context.Background(), `select count(distinct system_id) from system_event_rule_due`).Scan(&n); err != nil {
				t.Fatal(err)
			}
			if n != items {
				t.Errorf("%d systems are due, want %d", n, items)
			}
		},
	})
}

func TestQueryCostOfDeletingAPlatform(t *testing.T) {
	t.Parallel()
	edits := storage.Edits{Components: all, Systems: all}
	querycost.Check(t, querycost.Path{
		Name: "delete a platform that fills a slot on every system",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			gw := servedFleet(t, db, items, true)
			return func() error {
				ctx := context.Background()
				lost, err := gw.PreviewDeleteComponent(ctx, "ucc", all, all, edits)
				if err != nil {
					return err
				}
				if lost.EmptySlots != items {
					return fmt.Errorf("the preview says %d systems have an empty slot, want %d", lost.EmptySlots, items)
				}
				return gw.DeleteComponent(ctx, "", "ucc", all, all, edits)
			}
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) { filled(t, db, 0) },
	})
}

// The rules run on one batch of systems, 200 at the most (defaultBatchSize), in a
// fleet that grows: a pass over 5,000 systems is 25 of these, so what one reads
// must be its own systems' and never the fleet's. Every system is linked twice to
// the platform, the older link gone from its list, and has three members, one of
// them in a slot. The platform has dropped none, so nothing opens.
func TestQueryCostOfReadingAPlatformsLinksForTheRules(t *testing.T) {
	t.Parallel()
	const batch, fleet = 200, 10 // the systems due, and the systems for each item
	r := querycost.Check(t, querycost.Path{
		LogEveryPlan: true,
		Name:         "the rules run on one batch of the systems a platform serves by two links",
		LocksPerItem: "each system is evaluated under a lock of its own, 200 systems to a transaction (defaultBatchSize)",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			gw := servedFleet(t, db, fleet*items, true)
			db.Exec(t, `insert into manages_relationship (upstream_component_id, upstream_instance, downstream_system_id, key_id, value, by)
				select upstream_component_id, upstream_instance || '-again', downstream_system_id, key_id, value || '-again', by from manages_relationship`)
			db.Exec(t, `update manages_relationship_live set missing_since = now(), presence_written = 'missing'`)
			db.Exec(t, `insert into manages_relationship_live (relationship_id, last_reported_at, presence_written)
				select id, now(), 'live' from manages_relationship where value like '%-again'`)
			db.Exec(t, `insert into component (name, product_id) select 'm-' || n, (select id from product where name = 'generic-device') from generate_series(1, 3 * $1::int) n`, fleet*items)
			db.Exec(t, `insert into membership_relationship (upstream_component_id, downstream_system_id, by)
				select c.id, s.id, 'hand' from generate_series(1, 3 * $1::int) n join component c on c.name = 'm-' || n join system s on s.name = 'room-' || ((n - 1) / 3 + 1)`, fleet*items)
			db.Exec(t, `insert into system_slot (owner_kind, standard_id, name) select 'standard', id, 'screen' from standard where name = 'served'`)
			db.Exec(t, `insert into slot_fill (system_id, slot_id, membership_relationship_id, position)
				select m.downstream_system_id, (select id from system_slot where name = 'screen'), min(m.id::text)::uuid, 1 from membership_relationship m group by m.downstream_system_id`)
			db.Exec(t, `insert into system_event_rule_due (system_id) select id from system where name like 'room-%' order by name limit $1`, batch)
			for _, table := range []string{"manages_relationship", "manages_relationship_live", "component", "membership_relationship", "slot_fill", "system_event_rule_due"} {
				db.Exec(t, `analyze `+table)
			}
			return func() error {
				_, err := gw.CalcTick(context.Background())
				return err
			}
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var due, alarms int
			if err := db.Conn.QueryRow(context.Background(), `select (select count(*) from system_event_rule_due), (select count(*) from alarm where cleared_at is null)`).Scan(&due, &alarms); err != nil {
				t.Fatal(err)
			}
			if due != 0 || alarms != 0 {
				t.Errorf("%d systems still due and %d alarms open, want none", due, alarms)
			}
		},
	})
	found := false
	for sql, large := range r.Large.Costs {
		if !strings.Contains(sql, "component_id as service_id") {
			continue
		}
		found = true
		small := r.Small.Costs[sql]
		t.Logf("the slots of a batch read %d rows and %d pages among %d systems, and %d rows and %d pages among %d", small.Read, small.Pages, fleet*r.Small.Items, large.Read, large.Pages, fleet*r.Large.Items)
		if large.Read < 0 {
			t.Fatal("no plan was logged")
		}
		// A system here has 14 rows of its own: two fills, two links and their live
		// rows, three members and their components, and itself.
		if most := int64(30 * batch); large.Read > most {
			t.Errorf("a batch of %d systems read %d rows among %d, want %d or fewer: it must read its own systems and not the fleet's\n%s", batch, large.Read, fleet*r.Large.Items, most, large.Plan)
		}
	}
	if !found {
		t.Error("the read of a batch's slots did not run")
	}
}

// askingFleet is five rooms, each with one record of the platform "ucc" waiting
// to be linked to it and one slot that asks for it, among items*20 other systems
// with three slots each that ask for the same.
func askingFleet(t testing.TB, db *querycost.DB, items int) *storage.PG {
	t.Helper()
	ctx := context.Background()
	gw := db.Gateway(t)
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	db.Exec(t, `insert into component (name, product_id) select n, p.id from product p, unnest(array['ucc', 'bar-1', 'bar-2', 'bar-3', 'bar-4', 'bar-5']) n where p.name = 'generic-device'`)
	matchingService(t, db, gw, "ucc")
	db.Exec(t, `insert into system (name) select 'room-' || n from generate_series(1, $1::int) n`, askingRooms+20*items)
	db.Exec(t, `insert into system_slot (owner_kind, system_id, name) select 'system', s.id, 'meetings-' || k
		from generate_series(1, $2::int) n join system s on s.name = 'room-' || n, generate_series(1, 3) k where k = 1 or n > $1`, askingRooms, askingRooms+20*items)
	db.Exec(t, `insert into system_slot_type (slot_id, component_type_id) select r.id, t.id from system_slot r, component_type t where t.name = 'display' and r.owner_kind = 'system'`)
	var ucc string
	if err := db.Conn.QueryRow(ctx, `select id::text from component where name = 'ucc'`).Scan(&ucc); err != nil {
		t.Fatal(err)
	}
	b := storage.IngestBatch{BatchID: "rooms", Writer: storage.PushWriter()}
	now := time.Now()
	for n := 1; n <= askingRooms; n++ {
		record := fmt.Sprintf("R%d", n)
		if err := gw.AddMember(ctx, "", fmt.Sprintf("room-%d", n), fmt.Sprintf("bar-%d", n), all, all, all, all); err != nil {
			t.Fatal(err)
		}
		db.Exec(t, `insert into property (ts, owner_kind, component_id, property_type_id, value, provenance, source)
			select now(), 'component', c.id, t.id, to_jsonb($2::text), 'observed', 'snmp' from component c, property_type t where c.name = $1 and t.name = 'ucc-room-id'`, fmt.Sprintf("bar-%d", n), record)
		b.Records = append(b.Records, storage.ServiceRecordWrite{ServiceID: ucc, Key: "ucc-room-id", Value: record, Fields: map[string]string{"ucc-room-id": record}})
		b.Unmatched = append(b.Unmatched, storage.UnmatchedRecordWrite{ManagedByID: ucc, Key: "ucc-room-id", Value: record, Count: 1, FirstAt: now, LastAt: now})
	}
	if _, err := gw.LandBatch(ctx, b); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.MatchRecords(ctx); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"system", "component", "system_slot", "system_slot_type", "slot_fill", "service_record"} {
		db.Exec(t, `analyze `+table)
	}
	return gw
}

const askingRooms = 5

// Which slot a service fits is read for one link, or for a whole page of
// approvals, and reads the slots of the systems asked about, never the fleet's.
func TestQueryCostOfFindingTheSlotAServiceFits(t *testing.T) {
	t.Parallel()
	for _, p := range []querycost.Path{{
		Name: "link a platform to one system, in a fleet with many slots",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			gw := askingFleet(t, db, items)
			return func() error {
				_, err := gw.CreateRelationship(context.Background(), "", storage.RelationshipSpec{Type: "manages", Upstream: "ucc", DownstreamKind: "system",
					Downstream: "room-1", Key: "ucc-room-id", Value: "R1"}, allRelScopes())
				return err
			}
		},
		Verify: func(t testing.TB, db *querycost.DB, _ int) { filled(t, db, 1) },
	}, {
		Name: "list the approvals onto systems, in a fleet with many slots",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			gw := askingFleet(t, db, items)
			return func() error {
				got, err := gw.ListApprovals(context.Background(), storage.ApprovalFilter{}, allApprovalScopes())
				if err != nil {
					return err
				}
				for _, a := range got {
					if len(a.Slots) != 1 {
						return fmt.Errorf("%s fills no slot: %+v", a.ID, a)
					}
				}
				if len(got) != askingRooms {
					return fmt.Errorf("%d approvals wait, want %d", len(got), askingRooms)
				}
				return nil
			}
		},
	}} {
		p.LogEveryPlan = true
		r := querycost.Check(t, p)
		found := false
		for sql, large := range r.Large.Costs {
			if !strings.Contains(sql, "asks_for") {
				continue
			}
			found = true
			small := r.Small.Costs[sql]
			// The slots, types and fills of the systems asked about, and the service's
			// own rows. On the small fleet Postgres reads whole tables, as is right.
			const most = 20 * askingRooms
			t.Logf("%s: the slots a service fits read %d rows and %d pages in %d calls with %d other systems, and %d rows and %d pages in %d calls with %d", p.Name,
				small.Read, small.Pages, small.Calls, 20*r.Small.Items, large.Read, large.Pages, large.Calls, 20*r.Large.Items)
			if small.Read < 0 || large.Read < 0 {
				t.Fatal("no plan was logged")
			}
			if large.Read > most {
				t.Errorf("%s: it read %d rows for %d systems among %d others, want %d or fewer\n%s", p.Name, large.Read, askingRooms, 20*r.Large.Items, most, large.Plan)
			}
		}
		if !found {
			t.Errorf("%s: the read of the slots a service fits did not run", p.Name)
		}
	}
}
