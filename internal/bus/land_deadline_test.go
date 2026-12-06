package bus_test

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/hyperscaleav/omniglass/internal/bus"
	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The landing's own deadline firing is the batch's fault (too big to land in
// time), so it answers retry, which the outpost counts toward abandoning it; a
// database that cannot be reached answers busy, which it never counts (#3300).
func TestALandingPastItsDeadlineAnswersRetryAndAnUnreachableDatabaseBusy(t *testing.T) {
	r := newLedgerRig(t)
	defer bus.SetLandDeadline(300 * time.Millisecond)()
	var mode sync.Map
	mode.Store("m", "slow")
	store := &hookStore{PG: r.gw, before: func(ctx context.Context, _ storage.IngestBatch) error {
		if m, _ := mode.Load("m"); m == "connect" {
			return fmt.Errorf("acquire: %w", &pgconn.ConnectError{})
		}
		<-ctx.Done() // a batch too big to land inside its deadline
		return ctx.Err()
	}}
	srv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1}, store)
	if err != nil {
		t.Fatalf("start bus: %v", err)
	}
	defer srv.Shutdown()
	nc := r.connect(t, srv)

	if w, err := requestBatch(nc, r.ledgered(1, 0), "slow-1", 10*time.Second); err != nil || w != collection.AckRetry {
		t.Fatalf("a landing past its deadline: answer %q, %v; want %q", w, err, collection.AckRetry)
	}
	mode.Store("m", "connect")
	if w, err := requestBatch(nc, r.ledgered(1, 0), "slow-1", 10*time.Second); err != nil || w != collection.AckBusy {
		t.Fatalf("a database that cannot be connected: answer %q, %v; want %q", w, err, collection.AckBusy)
	}
}
