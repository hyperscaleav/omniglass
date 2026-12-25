package storage_test

import (
	"context"
	"fmt"
	"testing"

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

// Every system the platform serves is linked twice, the older link gone from its
// list, and all are due. The rules read each service's presence from one aggregate
// over the links, so no system adds a statement, and none has been dropped.
func TestQueryCostOfReadingAPlatformsLinksForTheRules(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name:         "the rules run on every system a platform serves by two links",
		LocksPerItem: "each system is evaluated under a lock of its own, 200 systems to a transaction (defaultBatchSize)",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			gw := servedFleet(t, db, items, true)
			db.Exec(t, `insert into manages_relationship (upstream_component_id, upstream_instance, downstream_system_id, key_id, value, by)
				select upstream_component_id, upstream_instance || '-again', downstream_system_id, key_id, value || '-again', by from manages_relationship`)
			db.Exec(t, `update manages_relationship_live set missing_since = now(), presence_written = 'missing'`)
			db.Exec(t, `insert into manages_relationship_live (relationship_id, last_reported_at, presence_written)
				select id, now(), 'live' from manages_relationship where value like '%-again'`)
			db.Exec(t, `analyze manages_relationship`)
			db.Exec(t, `analyze manages_relationship_live`)
			db.Exec(t, `insert into system_event_rule_due (system_id) select id from system where name like 'room-%'`)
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
}
