package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/busca"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

type collectorResp struct {
	ID             string  `json:"id"`
	Outpost        *string `json:"outpost"`
	OutpostID      *string `json:"outpost_id"`
	PinnedToServer bool    `json:"pinned_to_server"`
	CollectedBy    string  `json:"collected_by"`
	CollectionNote string  `json:"collection_note"`
}

// TestServerCollectionOverHTTP drives the server-collection surface (#3513):
// an unplaced endpoint reads as collected by the server, a pin reads the same
// and not as an outpost, an endpoint on an outpost reads as the outpost's,
// turning server collection off reads an unplaced endpoint as collected by no
// one with the reason, and the server is never an outpost: it is not listed or
// read, no outpost can take its token for a name, and nothing claims it.
func TestServerCollectionOverHTTP(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	dsn := labSeededDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	ownerTok, hash, prefix, err := auth.NewBearerToken()
	if err != nil {
		t.Fatalf("mint owner: %v", err)
	}
	if _, err := gw.BootstrapOwner(ctx, storage.OwnerSpec{Username: "root", SecretHash: hash, Prefix: prefix}); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	all := scope.Set{All: true}
	for _, n := range []string{"sc-a", "sc-b", "sc-c"} {
		if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: n}, all, all, all, all, all); err != nil {
			t.Fatalf("create %s: %v", n, err)
		}
	}
	ca, err := busca.New(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(api.NewHandler(gw, api.WithBusCA(ca.CertPEM())))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}

	c.do(ownerTok, http.MethodPost, "/outposts", map[string]any{"name": "edge-a"}, http.StatusCreated)
	read := func(out []byte) collectorResp {
		var r collectorResp
		if err := json.Unmarshal(out, &r); err != nil {
			t.Fatalf("decode: %v", err)
		}
		return r
	}
	params := map[string]any{"target": "203.0.113.5:22"}
	unplaced := read(c.do(ownerTok, http.MethodPost, "/endpoints", map[string]any{"transport": "tcp", "component": "sc-a", "params": params}, http.StatusCreated))
	pinned := read(c.do(ownerTok, http.MethodPost, "/endpoints", map[string]any{"transport": "tcp", "component": "sc-b", "params": params, "pinned_to_server": true}, http.StatusCreated))
	placed := read(c.do(ownerTok, http.MethodPost, "/endpoints", map[string]any{"transport": "tcp", "component": "sc-c", "params": params, "outpost": "edge-a"}, http.StatusCreated))

	if unplaced.CollectedBy != "server" || unplaced.Outpost != nil || unplaced.PinnedToServer {
		t.Fatalf("unplaced endpoint read = %+v, want collected by the server, not pinned, no outpost", unplaced)
	}
	if pinned.CollectedBy != "server" || !pinned.PinnedToServer || pinned.Outpost != nil || pinned.OutpostID != nil {
		t.Fatalf("pinned endpoint read = %+v, want collected by the server, pinned, no outpost name or id", pinned)
	}
	if placed.CollectedBy != "outpost" || placed.Outpost == nil || *placed.Outpost != "edge-a" {
		t.Fatalf("placed endpoint read = %+v, want collected by outpost edge-a", placed)
	}
	// An outpost and a pin together, and a pin on an outpost named for the
	// server's own, are refused.
	c.do(ownerTok, http.MethodPost, "/endpoints", map[string]any{"transport": "tcp", "component": "sc-a", "params": params, "pinned_to_server": true, "outpost": "edge-a"}, http.StatusUnprocessableEntity)
	c.do(ownerTok, http.MethodPatch, "/endpoints/"+unplaced.ID, map[string]any{"outpost": "_server"}, http.StatusUnprocessableEntity)

	// The pin can be moved and cleared through the update.
	cleared := read(c.do(ownerTok, http.MethodPatch, "/endpoints/"+pinned.ID, map[string]any{"pinned_to_server": false}, http.StatusOK))
	if cleared.PinnedToServer || cleared.CollectedBy != "server" {
		t.Fatalf("pin cleared = %+v, want unplaced and still the server's", cleared)
	}

	// Server collection off: the unplaced endpoint reads as no one's, with why.
	if _, err := gw.UpsertSettingBinding(ctx, "", "platform", "collection", map[string]any{"server_enabled": false}, nil); err != nil {
		t.Fatalf("turn server collection off: %v", err)
	}
	off := read(c.do(ownerTok, http.MethodGet, "/endpoints/"+unplaced.ID, nil, http.StatusOK))
	if off.CollectedBy != "none" || off.CollectionNote == "" {
		t.Fatalf("unplaced endpoint with server collection off = %+v, want collected_by none and a note", off)
	}
	if on := read(c.do(ownerTok, http.MethodGet, "/endpoints/"+placed.ID, nil, http.StatusOK)); on.CollectedBy != "outpost" {
		t.Fatalf("placed endpoint with server collection off = %+v, want still the outpost's", on)
	}

	// The server is no outpost: never listed or read, never changed or
	// enrolled (there is no row to address), and no outpost can take its token
	// for a name.
	var list struct {
		Outposts []struct {
			Name string `json:"name"`
		} `json:"outposts"`
	}
	if err := json.Unmarshal(c.do(ownerTok, http.MethodGet, "/outposts", nil, http.StatusOK), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Outposts) != 1 || list.Outposts[0].Name != "edge-a" {
		t.Fatalf("outposts list = %+v, want only edge-a", list.Outposts)
	}
	c.do(ownerTok, http.MethodGet, "/outposts/_server", nil, http.StatusNotFound)
	c.do(ownerTok, http.MethodGet, "/outposts/_server/logs", nil, http.StatusNotFound)
	c.do(ownerTok, http.MethodPatch, "/outposts/_server", map[string]any{"label": "x"}, http.StatusNotFound)
	c.do(ownerTok, http.MethodDelete, "/outposts/_server", nil, http.StatusNotFound)
	c.do(ownerTok, http.MethodPost, "/outposts/_server:enroll", nil, http.StatusNotFound)
	c.do(ownerTok, http.MethodPost, "/outposts", map[string]any{"name": "_server"}, http.StatusUnprocessableEntity)
	c.do("", http.MethodPost, "/outposts:claim", map[string]any{"name": "_server", "token_hash": fmt.Sprintf("%064d", 0)}, http.StatusUnauthorized)
}
