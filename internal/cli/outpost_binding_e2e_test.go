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

// `omniglass endpoint update --outpost ""` clears an endpoint's own outpost
// pin, so it follows its bindings again (#3514).
func TestEndpointOutpostPinCanBeClearedFromTheCLI(t *testing.T) {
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
	for _, n := range []string{"edge-a", "edge-b"} {
		if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: n}, all, all); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "dev-1"}, all, all, all, all, all); err != nil {
		t.Fatal(err)
	}
	edgeB, dev := "edge-b", "dev-1"
	ep, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Transport: "tcp", Component: &dev, Outpost: &edgeB, Choice: storage.AnyOutpost, Params: []byte(`{"target":"203.0.113.7:22"}`)}, all)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(api.NewHandler(gw))
	t.Cleanup(srv.Close)
	run := func(args ...string) string {
		t.Helper()
		out, err := runCLI(t, append(args, "--server", srv.URL, "--token", tok)...)
		if err != nil {
			t.Fatalf("omniglass %v: %v\n%s", args, err, out)
		}
		return out
	}
	run("component", "outpost-binding", "set", "dev-1", "--outpost", "edge-a")
	var got struct {
		Outpost   string `json:"outpost"`
		Placement struct {
			Outpost string `json:"outpost"`
			Source  string `json:"source"`
		} `json:"placement"`
	}
	if err := json.Unmarshal([]byte(run("endpoint", "update", ep.ID, "--outpost", "")), &got); err != nil {
		t.Fatal(err)
	}
	if got.Outpost != "" || got.Placement.Source != "component" || got.Placement.Outpost != "edge-a" {
		t.Fatalf("after --outpost \"\": %+v, want no pin and edge-a from the component binding", got)
	}
}
