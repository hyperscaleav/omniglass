package storage_test

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

func heldGateway(t *testing.T, ctx context.Context, params string) *storage.PG {
	t.Helper()
	gw, err := storage.NewPG(ctx, storagetest.NewDSN(t)+params)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	t.Cleanup(gw.Close)
	return gw
}

// Queries run one at a time reuse one connection, and each is still counted as
// a hold (#4109). A release hook makes pgx hand the connection back on another
// goroutine, so the next query can ask before it is back and the pool opens
// one more.
func TestQueriesRunOneAtATimeReuseOneConnection(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	gw := heldGateway(t, ctx, "")
	pool := storage.PoolOf(gw)

	const queries = 200
	before := gw.PoolStat()
	for range queries {
		var one int
		if err := pool.QueryRow(ctx, "select 1").Scan(&one); err != nil {
			t.Fatalf("query: %v", err)
		}
	}
	after := gw.PoolStat()
	if n := pool.Stat().NewConnsCount(); n != 1 {
		t.Errorf("the pool opened %d connections for queries run one at a time, want 1", n)
	}
	// No waiting: the hold is booked before the release returns.
	if n := after.Releases - before.Releases; n != queries {
		t.Errorf("counted %d releases, want %d", n, queries)
	}
	if after.Held <= before.Held {
		t.Errorf("held time did not grow: %s to %s", before.Held, after.Held)
	}
}

// Every way a connection leaves a caller's hands, and what it adds to the
// hold tally: a healthy connection given back counts once, with the time it
// was out; one the pool throws away, or the caller keeps, does not count.
func TestTheHoldTallyOnEveryReleasePath(t *testing.T) {
	t.Parallel()
	const hold = 20 * time.Millisecond

	acquire := func(t *testing.T, ctx context.Context, pool *pgxpool.Pool) *pgxpool.Conn {
		t.Helper()
		c, err := pool.Acquire(ctx)
		if err != nil {
			t.Fatalf("acquire: %v", err)
		}
		return c
	}
	begin := func(t *testing.T, ctx context.Context, pool *pgxpool.Pool) pgx.Tx {
		t.Helper()
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatalf("begin: %v", err)
		}
		return tx
	}

	for _, tc := range []struct {
		name string
		want int64
		run  func(t *testing.T, ctx context.Context, pool *pgxpool.Pool)
	}{
		{"exec", 1, func(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
			if _, err := pool.Exec(ctx, "select pg_sleep(0.02)"); err != nil {
				t.Fatal(err)
			}
		}},
		{"a row", 1, func(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
			row := pool.QueryRow(ctx, "select 1")
			time.Sleep(hold)
			var n int
			if err := row.Scan(&n); err != nil {
				t.Fatal(err)
			}
		}},
		{"rows read to the end", 1, func(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
			rows, err := pool.Query(ctx, "select generate_series(1, 3)")
			if err != nil {
				t.Fatal(err)
			}
			time.Sleep(hold)
			for rows.Next() {
			}
			rows.Close()
		}},
		{"rows closed early", 1, func(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
			rows, err := pool.Query(ctx, "select generate_series(1, 3)")
			if err != nil {
				t.Fatal(err)
			}
			rows.Next()
			time.Sleep(hold)
			rows.Close()
		}},
		{"a query the database refuses", 1, func(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
			if _, err := pool.Exec(ctx, "do $$ begin perform pg_sleep(0.02); raise exception 'no'; end $$"); err == nil {
				t.Fatal("want an error")
			}
		}},
		{"a batch", 1, func(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
			b := &pgx.Batch{}
			b.Queue("select pg_sleep(0.02)")
			if err := pool.SendBatch(ctx, b).Close(); err != nil {
				t.Fatal(err)
			}
		}},
		{"a commit", 1, func(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
			tx := begin(t, ctx, pool)
			time.Sleep(hold)
			if err := tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			_ = tx.Rollback(ctx) // the deferred rollback every caller has
		}},
		{"a rollback", 1, func(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
			tx := begin(t, ctx, pool)
			time.Sleep(hold)
			if err := tx.Rollback(ctx); err != nil {
				t.Fatal(err)
			}
		}},
		{"an acquired connection released twice", 1, func(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
			c := acquire(t, ctx, pool)
			time.Sleep(hold)
			c.Release()
			c.Release()
		}},
		{"a hijacked connection", 0, func(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
			c := acquire(t, ctx, pool).Hijack()
			if err := c.Close(ctx); err != nil {
				t.Fatal(err)
			}
		}},
		{"a closed connection", 0, func(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
			c := acquire(t, ctx, pool)
			if err := c.Conn().Close(ctx); err != nil {
				t.Fatal(err)
			}
			c.Release()
		}},
		{"a connection left in a transaction", 0, func(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
			c := acquire(t, ctx, pool)
			if _, err := c.Exec(ctx, "begin"); err != nil {
				t.Fatal(err)
			}
			c.Release()
		}},
		{"a connection with rows still open", 0, func(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
			c := acquire(t, ctx, pool)
			if _, err := c.Query(ctx, "select generate_series(1, 3)"); err != nil {
				t.Fatal(err)
			}
			c.Release()
		}},
		{"a query cancelled while it runs", 0, func(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
			// Long enough that the query is on the wire when it ends: one
			// cancelled before it is sent leaves a healthy connection.
			short, cancel := context.WithTimeout(ctx, 2*time.Second)
			defer cancel()
			if _, err := pool.Exec(short, "select pg_sleep(30)"); err == nil {
				t.Fatal("want a deadline error")
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			gw := heldGateway(t, ctx, "")
			before := settledTally(t, gw)
			tc.run(t, ctx, storage.PoolOf(gw))
			after := settledTally(t, gw)
			if n := after.Releases - before.Releases; n != tc.want {
				t.Fatalf("counted %d releases, want %d", n, tc.want)
			}
			held := after.Held - before.Held
			if tc.want == 0 && held != 0 {
				t.Errorf("booked %s of hold for a connection that does not count", held)
			}
			if tc.want == 1 && (held < hold/2 || held > 30*time.Second) {
				t.Errorf("booked %s of hold, want about %s or more", held, hold)
			}
		})
	}

	// A connection past its lifetime is closed when it comes back. Its last
	// hold happened all the same, so it counts.
	t.Run("a connection past its lifetime", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		gw := heldGateway(t, ctx, "&pool_max_conn_lifetime=500ms")
		pool := storage.PoolOf(gw)
		before := settledTally(t, gw)
		expired := pool.Stat().MaxLifetimeDestroyCount()
		c := acquire(t, ctx, pool)
		time.Sleep(time.Second)
		c.Release()
		after := settledTally(t, gw)
		if pool.Stat().MaxLifetimeDestroyCount() == expired {
			t.Fatal("the connection did not expire, so the path was not taken")
		}
		if n := after.Releases - before.Releases; n != 1 {
			t.Fatalf("counted %d releases, want 1", n)
		}
		if held := after.Held - before.Held; held < time.Second {
			t.Errorf("booked %s of hold, want a second or more", held)
		}
	})

	// A caller that gives up while the pool is full never held anything.
	t.Run("a context cancelled while waiting", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		gw := heldGateway(t, ctx, "&pool_max_conns=1")
		pool := storage.PoolOf(gw)
		before := settledTally(t, gw)
		c := acquire(t, ctx, pool)
		short, stop := context.WithTimeout(ctx, hold)
		defer stop()
		if _, err := pool.Acquire(short); err == nil {
			t.Fatal("want a deadline error")
		}
		c.Release()
		if n := settledTally(t, gw).Releases - before.Releases; n != 1 {
			t.Fatalf("counted %d releases, want only the one that was held", n)
		}
	})
}

// settledTally reads the tally once it has stopped moving, so the path tests
// say what is counted and not how soon.
func settledTally(t *testing.T, gw *storage.PG) storage.PoolStat {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	last := gw.PoolStat()
	for time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
		cur := gw.PoolStat()
		if cur.Releases == last.Releases && cur.Acquired == 0 {
			return cur
		}
		last = cur
	}
	t.Fatalf("the pool never settled: %d connections still out", last.Acquired)
	return last
}
