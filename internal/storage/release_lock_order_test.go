package storage_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A release parking a series' mark and an evaluation spending that mark take
// the mark and the series lock in one order, so neither waits on the other in
// a cycle (#3249). The evaluation takes the mark, then the series lock; a
// release that took the series lock first and the mark at its park would wait
// on the evaluation while the evaluation waited on it. With a third
// transaction holding the mark, the evaluation queues on it first and the
// release second; once it lets go both finish, the release releases, and the
// database counts no deadlock.
func TestAReleaseNeverDeadlocksAnEvaluationOfItsMark(t *testing.T) {
	t.Parallel()
	releases := map[string]func(t *testing.T, r *tableRig) error{
		"expired": func(t *testing.T, r *tableRig) error {
			n, err := r.gw.EndTableInstances(r.ctx, time.Now().Add(8*24*time.Hour))
			if err == nil && n.Released != 1 {
				return fmt.Errorf("released %+v, want f2's rule released", n)
			}
			return err
		},
		"endpoint deleted": func(t *testing.T, r *tableRig) error {
			var ep string
			if err := r.conn.QueryRow(r.ctx, `select id::text from endpoint where component = $1::uuid`, r.comp).Scan(&ep); err != nil {
				return err
			}
			all := scope.Set{All: true}
			return r.gw.DeleteEndpoint(r.ctx, "", ep, all, all)
		},
	}
	for name, release := range releases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			releaseRace(t, release)
		})
	}
}

func releaseRace(t *testing.T, release func(t *testing.T, r *tableRig) error) {
	r := newTableRig(t)
	ctx := r.ctx
	r.hot(t)
	r.read(t, map[string]float64{"f1": 1200, "f2": 1400}, "f1", "f2")
	r.read(t, map[string]float64{"f1": 1200, "f2": 1400}, "f1", "f2")
	r.read(t, map[string]float64{"f1": 1200}, "f1")
	if !r.firing(t, "f2") {
		t.Fatal("f2 at 1400: want the rule firing on it")
	}
	var ruleID string
	if err := r.conn.QueryRow(ctx, `select id::text from component_event_rule where name = 'fan-hot'`).Scan(&ruleID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.conn.Exec(ctx, `insert into component_event_due (component_id, lane, key, instance, source, ts, marked_at, eval_key)
		values ($1::uuid, 'metric', 'fan-speed', 'f2', 'http', now() - interval '1 hour', now(), 'k')
		on conflict (component_id, lane, key, instance, source) do update set ts = excluded.ts, marked_at = excluded.marked_at`, r.comp); err != nil {
		t.Fatal(err)
	}
	deadlocks := func() int64 {
		var n int64
		if err := r.conn.QueryRow(ctx, `select deadlocks from pg_stat_database where datname = current_database()`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := deadlocks()
	open := func() *pgx.Conn {
		conn, err := pgx.Connect(ctx, r.dsn)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close(ctx) })
		return conn
	}
	hold, err := open().Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = hold.Rollback(ctx) }()
	if _, err := hold.Exec(ctx, `select 1 from component_event_due where component_id = $1::uuid and instance = 'f2' for update`, r.comp); err != nil {
		t.Fatal(err)
	}
	waitFor := lockWaiters(t, ctx, r.dsn)
	evalConn := open()
	evaluated := make(chan error, 1)
	go func() {
		evaluated <- func() error {
			tx, err := evalConn.Begin(ctx)
			if err != nil {
				return err
			}
			defer func() { _ = tx.Rollback(ctx) }()
			mark := storage.ExportDueMark{Lane: "metric", Component: r.comp, Key: "fan-speed", Instance: "f2", Source: "http", TS: time.Now()}
			if err := storage.ExportLockDue(ctx, tx, []storage.ExportDueMark{mark}); err != nil {
				return err
			}
			if err := storage.ExportLockRuleSeries(ctx, tx, ruleID, r.comp, "f2"); err != nil {
				return err
			}
			return tx.Commit(ctx)
		}()
	}()
	waitFor(1, "the evaluation")
	released := make(chan error, 1)
	go func() { released <- release(t, r) }()
	waitFor(2, "the release")
	if err := hold.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-evaluated:
		if err != nil {
			t.Errorf("the evaluation failed: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the evaluation never finished")
	}
	select {
	case err := <-released:
		if err != nil {
			t.Errorf("the release: %v", err)
		} else if r.firing(t, "f2") {
			t.Error("the release left the rule firing on f2")
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the release never finished")
	}
	if n := deadlocks() - before; n != 0 {
		t.Fatalf("the database counted %d deadlocks", n)
	}
}
