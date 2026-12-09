package storage_test

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A landing whose due mark write waits on a release parking the same mark
// reports the mark unparked once the park commits (#3249). The landing read
// the mark as ordinary before it waited; the row it then writes is the
// parked one, so it unparks it, and the holder must hear that it did, or it
// passes the series over as unchanged and the released alarm never returns.
func TestALandingThatWaitsOnAParkReportsTheMarkUnparked(t *testing.T) {
	t.Parallel()
	for name, compare := range map[string]bool{"forced": false, "on change": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newHealthFixture(t)
			ctx := context.Background()
			c, err := f.gw.GetComponent(ctx, "bar-1", f.all)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.conn.Exec(ctx, `insert into component_event_due (component_id, lane, key, instance, source, ts, marked_at, eval_key)
				values ($1::uuid, 'metric', 'room-temperature', '', '', now(), now(), 'k')`, c.ID); err != nil {
				t.Fatal(err)
			}
			open := func() *pgx.Conn {
				conn, err := pgx.Connect(ctx, f.dsn)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = conn.Close(ctx) })
				return conn
			}
			park, err := open().Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = park.Rollback(ctx) }()
			if _, err := park.Exec(ctx, `update component_event_due set ts = '-infinity', marked_at = 'infinity'
				where component_id = $1::uuid and key = 'room-temperature'`, c.ID); err != nil {
				t.Fatal(err)
			}
			waitFor := lockWaiters(t, ctx, f.dsn)
			mark := storage.ExportDueMark{Lane: "metric", Component: c.ID, Key: "room-temperature"}
			type result struct {
				got map[storage.ExportDueMark]bool
				err error
			}
			done := make(chan result, 1)
			landing := open()
			go func() {
				tx, err := landing.Begin(ctx)
				if err != nil {
					done <- result{err: err}
					return
				}
				defer func() { _ = tx.Rollback(ctx) }()
				m := mark
				m.TS = time.Now()
				got, err := storage.ExportWriteDueMarks(ctx, f.gw, tx, []storage.ExportDueMark{m}, 35, compare)
				if err == nil {
					err = tx.Commit(ctx)
				}
				done <- result{got, err}
			}()
			waitFor(1, "the landing")
			if err := park.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			select {
			case r := <-done:
				if r.err != nil {
					t.Fatal(r.err)
				}
				unparked, written := r.got[mark]
				if !written || !unparked {
					t.Fatalf("the landing wrote the mark %v, unparked %v; want it written and unparked", written, unparked)
				}
			case <-time.After(20 * time.Second):
				t.Fatal("the landing never finished")
			}
		})
	}
}
