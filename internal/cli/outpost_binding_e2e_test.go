package cli

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// TestOutpostBindingCanNameTheServerFromTheCLI: against a real server, the
// generated `location outpost-binding set` binds an outpost with --outpost,
// binds the server with --server-collects, and refuses both together and
// neither (#3514). Skipped under -short.
func TestOutpostBindingCanNameTheServerFromTheCLI(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, storagetest.NewDSN(t))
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
	all := scope.Set{All: true}
	if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: "edge-a"}, all, all); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateLocation(ctx, "", storage.LocationSpec{Name: "campus-a", LocationType: "campus"}, all, all); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(api.NewHandler(gw))
	t.Cleanup(srv.Close)
	run := func(args ...string) (string, error) {
		t.Helper()
		return runCLI(t, append(args, "--server", srv.URL, "--token", tok)...)
	}
	type binding struct {
		Outpost *string `json:"outpost"`
	}
	set := func(args ...string) (binding, string, error) {
		out, err := run(append([]string{"location", "outpost-binding", "set", "campus-a"}, args...)...)
		var b binding
		if err == nil {
			if jerr := json.Unmarshal([]byte(out), &b); jerr != nil {
				t.Fatalf("printed %q, not a binding: %v", out, jerr)
			}
		}
		return b, out, err
	}

	if b, out, err := set("--outpost", "edge-a"); err != nil || b.Outpost == nil || *b.Outpost != "edge-a" {
		t.Fatalf("--outpost edge-a: binding %+v, err %v\n%s", b, err, out)
	}
	if b, out, err := set("--server-collects"); err != nil || b.Outpost != nil {
		t.Fatalf("--server-collects: binding %+v, err %v, want the server (no outpost)\n%s", b, err, out)
	}
	list, err := run("outpost-binding", "list")
	if err != nil || !strings.Contains(list, "campus-a") || strings.Contains(list, "edge-a") {
		t.Fatalf("list after binding the server = %q, err %v: want campus-a bound with no outpost", list, err)
	}
	if _, out, err := set("--outpost", "edge-a", "--server-collects"); err == nil {
		t.Fatalf("--outpost with --server-collects was accepted:\n%s", out)
	}
	if _, out, err := set(); err == nil {
		t.Fatalf("neither --outpost nor --server-collects was accepted:\n%s", out)
	}
	// The refused calls changed nothing: the server still collects.
	if list, err = run("outpost-binding", "list"); err != nil || strings.Contains(list, "edge-a") {
		t.Fatalf("a refused set changed the binding: %q, err %v", list, err)
	}
}
