package storage_test

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/secret"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

func busCAGateway(t *testing.T, dsn string, key byte) *storage.PG {
	t.Helper()
	gw, err := storage.NewPG(context.Background(), dsn,
		storage.WithSecretProvider(secret.NewStaticProvider(bytes.Repeat([]byte{key}, 32))))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	return gw
}

func busCAConn(t *testing.T, dsn string) *pgx.Conn {
	t.Helper()
	conn, err := pgx.Connect(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	return conn
}

// Servers that boot together on one database end with one CA, and a restart
// keeps it: an outpost trusts them all.
func TestEveryServerOnADatabaseSharesOneBusCA(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	const servers = 4
	got := make([][]byte, servers)
	var wg sync.WaitGroup
	for i := range servers {
		gw := busCAGateway(t, dsn, 7)
		wg.Add(1)
		go func() {
			defer wg.Done()
			ca, err := gw.EnsureBusCA(ctx)
			if err != nil {
				t.Error(err)
				return
			}
			got[i] = ca.CertPEM()
		}()
	}
	wg.Wait()
	for i := range got {
		if len(got[i]) == 0 || !bytes.Equal(got[i], got[0]) {
			t.Fatalf("server %d has another CA", i)
		}
	}
	var sealed string
	if err := busCAConn(t, dsn).QueryRow(ctx, `select key_sealed::text from bus_ca`).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(sealed, "PRIVATE KEY") {
		t.Error("the CA's private key is stored in the clear")
	}
}

// A server with another encryption key must not quietly make a CA of its own,
// which would cut every outpost off: it refuses, and a reset is the way out.
func TestABusCAUnderAnotherKeyIsRefusedUntilItIsReset(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	first, err := busCAGateway(t, dsn, 7).EnsureBusCA(ctx)
	if err != nil {
		t.Fatal(err)
	}
	other := busCAGateway(t, dsn, 8)
	if _, err := other.EnsureBusCA(ctx); !errors.Is(err, storage.ErrBusCAUnreadable) || !strings.Contains(err.Error(), "reset-bus-ca") {
		t.Fatalf("under another key: %v, want ErrBusCAUnreadable naming the command", err)
	}
	fresh, err := other.ResetBusCA(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(fresh.CertPEM(), first.CertPEM()) {
		t.Error("the reset kept the CA")
	}
	again, err := other.EnsureBusCA(ctx)
	if err != nil || !bytes.Equal(again.CertPEM(), fresh.CertPEM()) {
		t.Fatalf("after the reset: %v, want the new CA", err)
	}
	var n int
	if err := busCAConn(t, dsn).QueryRow(ctx, `select count(*) from audit_log where resource = 'bus_ca' and verb = 'reset'`).Scan(&n); err != nil || n != 1 {
		t.Errorf("audit rows = %d (%v), want 1", n, err)
	}
}
