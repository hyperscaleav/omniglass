package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/jackc/pgx/v5"
)

// patchedLine is one contract line of either lane, on any classifier.
type patchedLine struct {
	DefaultValue json.RawMessage `json:"default_value"`
	Required     bool            `json:"required"`
}

// TestContractLinePatchAPI is #4208 at the API: the partial write of a contract
// line changes the fields it carries and leaves the rest, so a save from an old
// page cannot write back a value the person never changed. All six lines
// (property and metric, on a product, a standard and a location type).
func TestContractLinePatchAPI(t *testing.T) {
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
	ownerTok := bootstrapOwnerTok(t, ctx, gw)
	viewerTok := userWithGrants(t, ctx, dsn, "reader", []grant{{role: "viewer", scopeKind: "all"}})
	srv := httptest.NewServer(api.NewHandler(gw))
	t.Cleanup(srv.Close)
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}

	c.do(ownerTok, http.MethodPost, "/standards", map[string]any{"name": "patch-room", "label": "Patch Room"}, http.StatusCreated)
	c.do(ownerTok, http.MethodPost, "/location-types", map[string]any{"name": "patch-annex", "label": "Annex", "allowed_parent_types": []string{"campus"}}, http.StatusCreated)
	c.do(ownerTok, http.MethodPost, "/products", map[string]any{"name": "patch-panel", "label": "Patch Panel", "component_type": "display", "kind": "device"}, http.StatusCreated)

	for _, tc := range []struct {
		name, resource, parent, sub, key string
		first, second                    string
	}{
		{"standard property", "standard", "/standards/local/patch-room", "properties", "model-number", `"first"`, `"second"`},
		{"standard metric", "standard", "/standards/local/patch-room", "metrics", "room-temperature", `5`, `7`},
		{"location type property", "location_type", "/location-types/local/patch-annex", "properties", "model-number", `"first"`, `"second"`},
		{"location type metric", "location_type", "/location-types/local/patch-annex", "metrics", "room-temperature", `5`, `7`},
		{"product property", "product", "/products/local/patch-panel", "properties", "model-number", `"first"`, `"second"`},
		{"product metric", "product", "/products/local/patch-panel", "metrics", "room-temperature", `5`, `7`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &apiClient{t: t, ctx: ctx, base: srv.URL}
			path := tc.parent + "/" + tc.sub + "/builtin/" + tc.key
			read := func() []patchedLine {
				var out struct {
					Properties []patchedLine `json:"properties"`
					Metrics    []patchedLine `json:"metrics"`
				}
				if err := json.Unmarshal(c.do(ownerTok, http.MethodGet, tc.parent+"/"+tc.sub, nil, http.StatusOK), &out); err != nil {
					t.Fatalf("decode list: %v", err)
				}
				return append(out.Properties, out.Metrics...)
			}
			want := func(when, def string, required bool) {
				t.Helper()
				got := read()
				if len(got) != 1 || string(got[0].DefaultValue) != def || got[0].Required != required {
					t.Fatalf("%s: line = %+v, want default %q required %v", when, got, def, required)
				}
			}
			raw := func(s string) json.RawMessage { return json.RawMessage(s) }

			// A line the classifier does not declare is not created by a patch.
			c.do(ownerTok, http.MethodPatch, path, map[string]any{"required": true}, http.StatusNotFound)
			if got := read(); len(got) != 0 {
				t.Fatalf("patch of a missing line created %+v", got)
			}
			c.do(ownerTok, http.MethodPut, path, map[string]any{"default_value": raw(tc.first)}, http.StatusOK)

			c.do(ownerTok, http.MethodPatch, path, map[string]any{"required": true}, http.StatusOK)
			want("default left out", tc.first, true)
			c.do(ownerTok, http.MethodPatch, path, map[string]any{"default_value": raw(tc.second)}, http.StatusOK)
			want("required left out", tc.second, true)
			c.do(ownerTok, http.MethodPatch, path, map[string]any{"update_mask": []string{"required"}}, http.StatusOK)
			want("required cleared", tc.second, false)
			// A field the mask does not name is not written, even when sent.
			c.do(ownerTok, http.MethodPatch, path, map[string]any{"update_mask": []string{"required"}, "required": true, "default_value": raw(tc.first)}, http.StatusOK)
			want("mask names required only", tc.second, true)
			c.do(ownerTok, http.MethodPatch, path, map[string]any{"update_mask": []string{"default_value"}}, http.StatusOK)
			want("default cleared", "", true)
			c.do(ownerTok, http.MethodPatch, path, map[string]any{"update_mask": []string{"label"}}, http.StatusUnprocessableEntity)

			c.do(viewerTok, http.MethodPatch, path, map[string]any{"required": false}, http.StatusForbidden)
			want("after a refused write", "", true)

			// The audit row carries the line before and after the write.
			conn, err := pgx.Connect(ctx, dsn)
			if err != nil {
				t.Fatalf("connect: %v", err)
			}
			defer func() { _ = conn.Close(ctx) }()
			var n int
			if err := conn.QueryRow(ctx, `select count(*) from audit_log where verb = 'update' and resource = $1 and old is not null and new is not null`, tc.resource).Scan(&n); err != nil {
				t.Fatalf("count audit: %v", err)
			}
			if n == 0 {
				t.Fatalf("no audit row for the patched %s", tc.name)
			}
			c.do(ownerTok, http.MethodDelete, path, nil, http.StatusNoContent)
		})
	}

	// A shipped location type's contract is writable (#703), so its line patches.
	for _, line := range []string{"/properties/builtin/model-number", "/metrics/builtin/room-temperature"} {
		at := "/location-types/builtin/campus" + line
		c.do(ownerTok, http.MethodPut, at, map[string]any{}, http.StatusOK)
		c.do(ownerTok, http.MethodPatch, at, map[string]any{"required": true}, http.StatusOK)
	}

	// A shipped product's contract stays read-only.
	var products struct {
		Products []struct {
			Name     string `json:"name"`
			Official bool   `json:"official"`
		} `json:"products"`
	}
	if err := json.Unmarshal(c.do(ownerTok, http.MethodGet, "/products", nil, http.StatusOK), &products); err != nil {
		t.Fatalf("decode products: %v", err)
	}
	shipped := ""
	for _, p := range products.Products {
		if p.Official {
			shipped = p.Name
			break
		}
	}
	if shipped == "" {
		t.Fatal("no official product to try")
	}
	c.do(ownerTok, http.MethodPatch, "/products/builtin/"+shipped+"/properties/builtin/model-number",
		map[string]any{"required": true}, http.StatusUnprocessableEntity)
}

// TestSlotPatchThatMayNotCreate is #4208's other half at the API: an editor
// saving only what changed says so, and a slot somebody withdrew meanwhile is
// not brought back with defaults nobody chose.
func TestSlotPatchThatMayNotCreate(t *testing.T) {
	t.Parallel()
	c, tok, path := slotMaskFixture(t)

	c.do(tok, http.MethodPatch, path, map[string]any{"label": "Renamed", "allow_missing": false}, http.StatusOK)
	got := readDeclaredSlot(t, c, tok, "main-display")
	if got.Label != "Renamed" || got.Quorum != 2 || got.Capacity == nil || *got.Capacity != 3 {
		t.Fatalf("partial write = %+v, want the label alone changed", got)
	}

	c.do(tok, http.MethodDelete, path, nil, http.StatusNoContent)
	c.do(tok, http.MethodPatch, path, map[string]any{"label": "Back again", "allow_missing": false}, http.StatusNotFound)
	var list struct {
		Slots []declaredSlotWire `json:"slots"`
	}
	if err := json.Unmarshal(c.do(tok, http.MethodGet, "/standards/local/mask-room/slots", nil, http.StatusOK), &list); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(list.Slots) != 0 {
		t.Fatalf("slots = %+v, want the withdrawn slot to stay withdrawn", list.Slots)
	}
	// Left out, the write still declares, as it always has.
	c.do(tok, http.MethodPatch, path, map[string]any{"label": "Declared anew"}, http.StatusOK)
}
