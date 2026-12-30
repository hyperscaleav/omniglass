package storage_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/migrate"
	"github.com/hyperscaleav/omniglass/internal/scope"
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

// enrolledOutpost is an outpost with a live token, and whether the token still
// signs it in.
func enrolledOutpost(t *testing.T, gw *storage.PG, name string) (works func() bool) {
	t.Helper()
	ctx := context.Background()
	all := scope.Set{All: true}
	if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: name}, all, all); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("secret-" + name))
	hash := hex.EncodeToString(sum[:])
	if _, err := gw.SetEnrollmentToken(ctx, "", name, hash, all); err != nil {
		t.Fatal(err)
	}
	works = func() bool {
		_, err := gw.ClaimOutpost(ctx, name, hash)
		return err == nil
	}
	if !works() {
		t.Fatal("the new token does not claim")
	}
	return works
}

// Whoever had the old CA's key could have read the tokens, so a reset ends them.
func TestAResetEndsEveryOutpostsToken(t *testing.T) {
	t.Parallel()
	gw := busCAGateway(t, storagetest.NewDSN(t), 7)
	works := enrolledOutpost(t, gw, "edge-1")
	if _, err := gw.ResetBusCA(context.Background()); err != nil {
		t.Fatal(err)
	}
	if works() {
		t.Error("a token from before the reset still signs in")
	}
}

// A token sent before the bus was encrypted may have been read on the way, so
// the upgrade ends it. A person's sign-in is not touched.
func TestTheUpgradeToAnEncryptedBusEndsOutpostTokensOnly(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	if err := migrate.RollbackBelow(dsn, "20261230170647"); err != nil {
		t.Fatal(err)
	}
	gw := busCAGateway(t, dsn, 7)
	works := enrolledOutpost(t, gw, "edge-1")
	conn := busCAConn(t, dsn)
	mustExec(t, conn, `insert into users (kind) values ('person')`)
	mustExec(t, conn, `insert into credential (user_id, kind, secret_hash, prefix) select id, 'bearer', '\x01', 'p' from users where kind = 'person' limit 1`)
	if err := migrate.Run(dsn); err != nil {
		t.Fatal(err)
	}
	if works() {
		t.Error("a token from before the upgrade still signs in")
	}
	var n int
	if err := conn.QueryRow(ctx, `select count(*) from credential where kind = 'bearer'`).Scan(&n); err != nil || n != 1 {
		t.Errorf("credentials left = %d (%v), want the person's one", n, err)
	}
}
