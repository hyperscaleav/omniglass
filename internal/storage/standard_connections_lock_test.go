package storage_test

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// cabledStandard declares one line between two slots and builds a system from
// it, with the switch slot filled.
func cabledStandard(t *testing.T) (*corrFixture, *pgx.Conn, storage.AssignOptions) {
	t.Helper()
	f := newCorrFixture(t)
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close(f.ctx) })
	std, err := f.gw.CreateStandard(f.ctx, "", storage.Standard{Name: "cabled"})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"switch", "speaker"} {
		if _, err := f.gw.SetSystemSlot(f.ctx, "", "standard", "cabled", storage.SystemSlotSpec{Name: s}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.gw.CreateStandardConnection(f.ctx, "", "cabled", storage.StandardConnectionSpec{
		Kind: connection.KindNetworkLink, FromSlot: "switch", FromPort: "ge2", ToSlot: "speaker"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.CreateSystem(f.ctx, "", storage.SystemSpec{Name: "cabled-1", StandardID: &std.ID}, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	opts := storage.AssignOptions{Connections: storage.ConnectionScopes{ComponentUpdate: f.all, ComponentCommand: f.all}}
	if err := f.gw.AssignSlotWith(f.ctx, "", "cabled-1", "switch", "switch-1", opts, f.all, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	return f, conn, opts
}

// A fill that meets a line being withdrawn waits for the withdrawal, then fills
// without it.
func TestAFillWaitsForALineBeingWithdrawn(t *testing.T) {
	t.Parallel()
	f, conn, opts := cabledStandard(t)
	tx, err := conn.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(f.ctx) }()
	if _, err := tx.Exec(f.ctx, `delete from standard_connection`); err != nil {
		t.Fatal(err)
	}
	filled := make(chan error, 1)
	go func() {
		filled <- f.gw.AssignSlotWith(f.ctx, "", "cabled-1", "speaker", "speaker-1", opts, f.all, f.all, f.all, f.all)
	}()
	watch, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer watch.Close(f.ctx)
	deadline := time.Now().Add(30 * time.Second)
	for waiting := 0; waiting == 0; time.Sleep(20 * time.Millisecond) {
		if err := watch.QueryRow(f.ctx, `select count(*) from pg_stat_activity where datname = current_database() and wait_event_type = 'Lock'`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if time.Now().After(deadline) {
			t.Fatal("the fill never waited on the withdrawal")
		}
	}
	if err := tx.Commit(f.ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-filled; err != nil {
		t.Fatalf("fill across a withdrawal: %v", err)
	}
	var cables int
	if err := conn.QueryRow(f.ctx, `select count(*) from connection_claim where source = 'standard'`).Scan(&cables); err != nil {
		t.Fatal(err)
	}
	if cables != 0 {
		t.Errorf("a withdrawn line made %d connections, want 0", cables)
	}
}

// Deleting a slot withdraws the lines declared on it, each with its audit row.
func TestDeletingASlotAuditsTheLinesItWithdraws(t *testing.T) {
	t.Parallel()
	f, conn, _ := cabledStandard(t)
	if err := f.gw.DeleteSystemSlot(f.ctx, "", "standard", "cabled", "speaker"); err != nil {
		t.Fatal(err)
	}
	var rows int
	if err := conn.QueryRow(f.ctx, `select count(*) from audit_log where verb = 'delete' and resource = 'standard_connection'`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 1 {
		t.Errorf("delete audit rows for the withdrawn line = %d, want 1", rows)
	}
}

// Deleting a standard withdraws every line it declares, each with its audit row.
func TestDeletingAStandardAuditsTheLinesItWithdraws(t *testing.T) {
	t.Parallel()
	f, conn, _ := cabledStandard(t)
	if err := f.gw.DeleteSystem(f.ctx, "", "cabled-1", f.all, f.all); err != nil {
		t.Fatal(err)
	}
	if err := f.gw.DeleteStandard(f.ctx, "", "cabled"); err != nil {
		t.Fatal(err)
	}
	var rows int
	if err := conn.QueryRow(f.ctx, `select count(*) from audit_log where verb = 'delete' and resource = 'standard_connection'`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 1 {
		t.Errorf("delete audit rows for the withdrawn line = %d, want 1", rows)
	}
}
