package cli

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// The example in a create command's --help runs as written on a fresh install
// (#3545). It once left out the required --product, and the location example
// named the placeholder `location_type` instead of a real type. Each example
// is read from the command tree and run against a seeded server.
func TestCreateHelpExamplesRunAsWritten(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("gw: %v", err)
	}
	t.Cleanup(gw.Close)
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("seed: %v", err)
	}
	tok, hash, prefix, err := auth.NewBearerToken()
	if err != nil {
		t.Fatalf("token: %v", err)
	}
	if _, err := gw.BootstrapOwner(ctx, storage.OwnerSpec{Username: "root", SecretHash: hash, Prefix: prefix}); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	srv := httptest.NewServer(api.NewHandler(gw))
	t.Cleanup(srv.Close)

	root := Root("test")
	for _, path := range [][]string{{"location", "create"}, {"component", "create"}, {"system", "create"}} {
		cmd, _, err := root.Find(path)
		if err != nil || cmd.Name() != "create" {
			t.Fatalf("%v: not found: %v", path, err)
		}
		fields := strings.Fields(cmd.Example)
		if len(fields) < 3 || fields[0] != "omniglass" {
			t.Fatalf("%v: example %q is not an omniglass command", path, cmd.Example)
		}
		args := append(fields[1:], "--server", srv.URL, "--token", tok)
		if out, err := runCLI(t, args...); err != nil {
			t.Errorf("%q fails as written: %v\n%s", cmd.Example, err, out)
		}
	}
}
