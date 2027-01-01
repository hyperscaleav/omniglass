package storage_test

import (
	"context"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// TestABatchTakesItsOuterSystemsLocksFirst (#4588): a standard change holds the
// outer system's staffing lock alone while it waits on the label lock, so a
// batch that makes a system inside it holds nothing when it waits for that lock,
// though an earlier row of the batch takes the label lock.
func TestABatchTakesItsOuterSystemsLocksFirst(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newHealthFixture(t)
	outer, err := f.gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "outer"}, f.all, f.all, f.all)
	if err != nil {
		t.Fatalf("create outer: %v", err)
	}
	loc, err := f.gw.CreateLocation(ctx, "", storage.LocationSpec{Name: "annex", LocationType: "building"}, f.all, f.all)
	if err != nil {
		t.Fatalf("create the location: %v", err)
	}
	change, err := f.conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = change.Rollback(ctx) }()
	if _, err := change.Exec(ctx, `select pg_advisory_xact_lock(hashtextextended($1, 0))`, "system/staffing/"+outer.ID); err != nil {
		t.Fatalf("hold the outer system's staffing lock: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := f.gw.BatchCreateSystems(ctx, "", []storage.SystemSpec{
			{Name: "first", LocationName: &loc.Name},
			{Name: "inner", MemberOf: &outer.Name, MemberOfWrite: f.all},
		}, f.all, f.all, f.all, false)
		done <- err
	}()
	var pid int
	for pid == 0 {
		select {
		case err := <-done:
			t.Fatalf("the batch did not wait for the lock: %v", err)
		case <-time.After(10 * time.Millisecond):
		}
		if err := change.QueryRow(ctx, `select coalesce(max(pid), 0) from pg_locks
			where not granted and pg_backend_pid() = any(pg_blocking_pids(pid))`).Scan(&pid); err != nil {
			t.Fatal(err)
		}
	}
	var held int
	if err := change.QueryRow(ctx, `select count(*) from pg_locks where pid = $1 and granted and locktype = 'advisory'`, pid).Scan(&held); err != nil {
		t.Fatal(err)
	}
	if held != 0 {
		t.Errorf("the batch holds %d advisory locks while it waits for the outer system's, want 0", held)
	}
	if err := change.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("batch: %v", err)
	}
}
