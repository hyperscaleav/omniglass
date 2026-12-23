package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A slot fill makes the filler a member of the holder (#3636), so it is a
// membership write like any other: the platform system neither takes an
// operator system as a member through one of its slots, nor joins an
// operator system by filling one of that system's slots (#1625). Both are
// the 409 every other membership write into or out of it gets.
func TestASlotFillRefusesThePlatformSystem(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	dsn := seededDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	t.Cleanup(gw.Close)
	owner := bootstrapOwnerTok(t, ctx, gw)
	srv := httptest.NewServer(api.NewHandler(gw))
	t.Cleanup(srv.Close)
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}
	platform := storage.PlatformSystemName
	detail := func(body []byte) string {
		t.Helper()
		var p struct {
			Detail string `json:"detail"`
		}
		if err := json.Unmarshal(body, &p); err != nil {
			t.Fatal(err)
		}
		return p.Detail
	}

	c.do(owner, http.MethodPost, "/systems", map[string]any{"name": "room-1"}, http.StatusCreated)
	c.do(owner, http.MethodPatch, "/systems/room-1/slots/hosts",
		map[string]any{"label": "Hosts", "holds": "systems"}, http.StatusOK)
	c.do(owner, http.MethodPatch, "/systems/"+platform+"/slots/rooms",
		map[string]any{"label": "Rooms", "holds": "systems"}, http.StatusOK)

	for _, put := range []string{
		"/systems/" + platform + "/slots/rooms/system-assignments/room-1",
		"/systems/room-1/slots/hosts/system-assignments/" + platform,
	} {
		if d := detail(c.do(owner, http.MethodPut, put, nil, http.StatusConflict)); !strings.Contains(d, "platform system") {
			t.Errorf("PUT %s: %q, want the platform system's refusal", put, d)
		}
	}

	var rels struct {
		Relationships []struct {
			Type string `json:"type"`
		} `json:"relationships"`
	}
	if err := json.Unmarshal(c.do(owner, http.MethodGet, "/systems/room-1/relationships", nil, http.StatusOK), &rels); err != nil {
		t.Fatal(err)
	}
	for _, r := range rels.Relationships {
		if r.Type == "membership" {
			t.Errorf("room-1 relationships = %+v, want no membership with the platform system", rels.Relationships)
		}
	}
}
