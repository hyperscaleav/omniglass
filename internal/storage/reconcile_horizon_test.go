package storage_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// On a quiet server a landing can be the newest transaction there is, with
// none after it finished. The reconcile still waits for it (#3710). A snapshot's
// xmax is one past the newest finished transaction, so it can be the open
// landing's own id, and a horizon that waits only for the ids below xmax moves
// past the landing's row while it is open.
func TestTheReconcileHorizonWaitsForTheNewestTransaction(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := storagetest.NewStockDSN(t) // its own server: another test's transactions would move xmax
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	begin := func() (pgx.Tx, uint64) {
		conn, err := pgx.Connect(ctx, dsn)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close(ctx) })
		tx, err := conn.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var id uint64
		if err := tx.QueryRow(ctx, `select pg_current_xact_id()::text::bigint`).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return tx, id
	}
	// The older transaction writes the higher row id and commits first.
	older, olderID := begin()
	landing, landingID := begin()
	if landingID != olderID+1 {
		t.Fatalf("transactions %d and %d: another one ran between them", olderID, landingID)
	}
	if err := older.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	var h storage.ExportHorizon
	for n := range 4 {
		safe, err := h.Pass(ctx, gw, 548)
		if err != nil {
			t.Fatal(err)
		}
		if safe != 0 {
			t.Fatalf("pass %d moved the watermark to %d with the landing still open: its row is never read", n+1, safe)
		}
	}
	if err := landing.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		safe, err := h.Pass(ctx, gw, 548)
		if err != nil {
			t.Fatal(err)
		}
		if safe == 548 {
			return
		}
	}
	t.Fatal("the watermark never moved once the landing had ended")
}
