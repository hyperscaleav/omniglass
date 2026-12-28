package storage_test

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// Every property series shares a fixed number of locks (#3765, ADR-3765). A
// batch then never fills the table of locks that all of Postgres shares, two
// batches of one series still write each change once, and two writers whose
// owners have nothing to do with each other but one lock never deadlock.

// Two servers keep each other out only while both give an owner one name, so
// the names are pinned: a change here is a change of which servers may run side
// by side.
func TestAnOwnersPropertyLockIsFixed(t *testing.T) {
	t.Parallel()
	const id = "0198c0de-0000-7000-8000-000000000001"
	for _, c := range []struct{ kind, id, want string }{
		{"component", id, "property/0235"},
		{"system", id, "property/0271"},
	} {
		if got := storage.PropertyLockName(c.kind, c.id); got != c.want {
			t.Errorf("lock of %s %s = %q, want %q", c.kind, c.id, got, c.want)
		}
	}
	names := map[string]bool{}
	for n := range 50_000 {
		names[storage.PropertyLockName("component", fmt.Sprintf("owner-%d", n))] = true
	}
	if len(names) != storage.PropertyLocks {
		t.Errorf("50,000 owners take %d locks, want all %d and no more", len(names), storage.PropertyLocks)
	}
}

// lockFleet is a seeded database with components codec-1 to codec-n.
func lockFleet(t *testing.T, dsn string, n int) (*storage.PG, *pgx.Conn) {
	t.Helper()
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(ctx) })
	if _, err := conn.Exec(ctx, `insert into component (name, product_id) select 'codec-' || n, (select id from product limit 1) from generate_series(1, $1::int) n`, n); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `analyze component`); err != nil {
		t.Fatal(err)
	}
	return gw, conn
}

// powerBatch says value of the power of codec-from to codec-to.
func powerBatch(id, value string, from, to int, at time.Time) storage.IngestBatch {
	b := storage.IngestBatch{BatchID: id, Writer: storage.PushWriter()}
	for n := from; n <= to; n++ {
		b.Properties = append(b.Properties, storage.PropertySampleWrite{OwnerKind: "component", OwnerID: fmt.Sprintf("codec-%d", n),
			Key: "power-state", Value: value, Source: "push", TS: at})
	}
	return b
}

// atOnce runs every f together and waits for them all.
func atOnce(fs ...func() error) []error {
	errs := make([]error, len(fs))
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i, f := range fs {
		wg.Add(1)
		go func() { defer wg.Done(); <-start; errs[i] = f() }()
	}
	close(start)
	wg.Wait()
	return errs
}

// deadlocksOf counts the deadlocks Postgres has ended in this database. A
// backend is sure to have reported what it saw only once it has ended, and
// closing a gateway does not wait for that. So the caller closes its gateways,
// and this waits until no session is left but conn's and the others the test
// still holds.
func deadlocksOf(t *testing.T, conn *pgx.Conn, others int) int64 {
	t.Helper()
	ctx := context.Background()
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		var left int
		if err := conn.QueryRow(ctx, `select count(*) from pg_stat_activity
			where datname = current_database() and backend_type = 'client backend' and pid <> pg_backend_pid()`).Scan(&left); err != nil {
			t.Fatal(err)
		}
		if left <= others {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d sessions still open, want %d: a deadlock one of them saw may not be counted yet", left, others)
		}
	}
	var n int64
	if err := conn.QueryRow(ctx, `select deadlocks from pg_stat_database where datname = current_database()`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// Three batches of 10,000 series each land at once on a Postgres with the
// settings it ships with. With a lock for each series they need 30,000, and it
// has room for a few thousand.
func TestThreeWideBatchesLandAtOnceOnAStockPostgres(t *testing.T) {
	t.Parallel()
	const wide = 10_000
	gw, conn := lockFleet(t, storagetest.NewStockDSN(t), 3*wide)
	ctx, at := context.Background(), time.Now().UTC()
	var lands []func() error
	for i := range 3 {
		b := powerBatch(fmt.Sprintf("wide-%d", i), "on", i*wide+1, (i+1)*wide, at)
		lands = append(lands, func() error {
			res, err := gw.LandBatch(ctx, b)
			if err == nil && !res.Landed {
				err = fmt.Errorf("batch %s did not land", b.BatchID)
			}
			return err
		})
	}
	for _, err := range atOnce(lands...) {
		if err != nil {
			t.Errorf("land: %v", err)
		}
	}
	var n int
	if err := conn.QueryRow(ctx, `select count(*) from property where provenance = 'observed'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 3*wide {
		t.Errorf("%d properties landed, want %d", n, 3*wide)
	}
}

// lockRounds is how many times a test of two holders runs them against each
// other: PROPERTY_LOCK_ROUNDS, or a few.
func lockRounds(t *testing.T) int {
	t.Helper()
	v := os.Getenv("PROPERTY_LOCK_ROUNDS")
	if v == "" {
		return 10
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// Two servers land batches of the same and of different components at once, each
// naming them in its own order. Each change is stored once, and no landing ever
// waits on one that waits on it.
func TestTwoServersStoreEachChangeOnceAndNeverDeadlock(t *testing.T) {
	t.Parallel()
	const owners = 600
	dsn := storagetest.NewDSN(t)
	gw, conn := lockFleet(t, dsn, 3*owners)
	ctx := context.Background()
	other, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(other.Close)
	rounds, at := lockRounds(t), time.Now().UTC().Add(-time.Hour)
	for r := range rounds {
		ts := at.Add(time.Duration(r) * time.Second)
		value := []string{"on", "standby"}[r%2]
		var lands []func() error
		for i, w := range []struct {
			gw       *storage.PG
			from, to int
			back     bool
		}{{gw, 1, owners, false}, {other, 1, owners, true}, {gw, owners + 1, 2 * owners, true}, {other, 2*owners + 1, 3 * owners, false}} {
			b := powerBatch(fmt.Sprintf("r%d-%d", r, i), value, w.from, w.to, ts)
			if w.back {
				for a, z := 0, len(b.Properties)-1; a < z; a, z = a+1, z-1 {
					b.Properties[a], b.Properties[z] = b.Properties[z], b.Properties[a]
				}
			}
			lands = append(lands, func() error { _, err := w.gw.LandBatch(ctx, b); return err })
		}
		for i, err := range atOnce(lands...) {
			if err != nil {
				t.Fatalf("round %d, batch %d: %v", r, i, err)
			}
		}
		var n int
		if err := conn.QueryRow(ctx, `select count(*) from property where provenance = 'observed'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if want := 3 * owners * (r + 1); n != want {
			t.Fatalf("round %d: %d changes stored, want %d, each once", r, n, want)
		}
	}
	gw.Close()
	other.Close()
	n := deadlocksOf(t, conn, 0)
	if n != 0 {
		t.Errorf("%d deadlocks in %d rounds, want 0", n, rounds)
	}
	t.Logf("two servers, %d rounds of 4 batches at once: %d deadlocks", rounds, n)
}

// A landing reports on a component that has nothing to do with a service but
// shares a lock with one the service lists, and in the same batch reads the
// service's list, just as the server writes the presence of what the service
// lists. Each needs the lock and the list's rows, and they take them in one
// order, so neither waits on the other for good.
func TestAPresenceWriteAndALandingOnASharedLockNeverDeadlock(t *testing.T) {
	t.Parallel()
	r := newPresenceRig(t)
	r.subject("codec-1", "D-1")
	r.report("D-1")
	// A component whose id shares codec-1's lock.
	lock, neighbour := storage.PropertyLockName("component", r.ids["codec-1"]), ""
	for n := 0; neighbour == ""; n++ {
		if id := fmt.Sprintf("0198c0de-0000-7000-8000-%012d", n); storage.PropertyLockName("component", id) == lock {
			neighbour = id
		}
	}
	if _, err := r.conn.Exec(r.ctx, `insert into component (id, name, product_id) values ($1, 'neighbour', (select id from product limit 1))`, neighbour); err != nil {
		t.Fatal(err)
	}
	other, err := storage.NewPG(r.ctx, r.dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(other.Close)
	waitFor := lockWaiters(t, r.ctx, r.dsn)
	rounds := lockRounds(t)
	for n := range rounds {
		landed := make(chan error, 1)
		storage.OnRecordPresenceWrite(r.svc, func() {
			go func() {
				_, err := other.LandBatch(r.ctx, storage.IngestBatch{BatchID: fmt.Sprintf("both-%d", n), Groups: []storage.IngestGroup{
					{Writer: storage.OutpostWriter(neighbour, "ep"), Properties: []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: neighbour,
						Key: "power-state", Value: []string{"on", "standby"}[n%2], Source: "ep", TS: time.Now().UTC()}}},
					{Writer: storage.OutpostWriter(r.svc, "ep"), RecordRead: &storage.RecordReadWrite{Key: "ucc-room-id", Values: []string{"D-1"}}}}})
				landed <- err
			}()
			waitFor(1, "the landing")
		})
		r.read(fmt.Sprintf("left-out-%d", n), "other") // D-1 is missing, so its presence is written
		if err := <-landed; err != nil {
			t.Fatalf("round %d: the landing: %v", n, err)
		}
		if got := r.lastWritten("codec-1"); got != "live@ucc" {
			t.Fatalf("round %d: the record was listed last, but the value is %q", n, got)
		}
	}
	other.Close()
	r.gw.Close()
	n := deadlocksOf(t, r.conn, 2) // waitFor's, and that of the gateway that made the database
	if n != 0 {
		t.Errorf("%d deadlocks in %d rounds, want 0", n, rounds)
	}
	t.Logf("a presence write and a landing, %d rounds: %d deadlocks", rounds, n)
}
