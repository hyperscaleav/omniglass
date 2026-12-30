package e2e

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/busca"
)

// pinnedToken is the token an outpost is started with, for the secret a test
// stored the hash of: the running server's CA is in its database.
func pinnedToken(t *testing.T, dsn, secret string) string {
	t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect for the bus CA: %v", err)
	}
	defer func() { _ = conn.Close(ctx) }()
	var cert string
	if err := conn.QueryRow(ctx, `select certificate from bus_ca`).Scan(&cert); err != nil {
		t.Fatalf("read the bus CA: %v", err)
	}
	tok, err := busca.EnrollmentToken(secret, []byte(cert))
	if err != nil {
		t.Fatal(err)
	}
	return tok
}
