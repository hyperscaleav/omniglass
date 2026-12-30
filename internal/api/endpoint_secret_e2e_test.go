package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/secret"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// TestEndpointShowsItsSecretByName: an endpoint keeps the exact secret picked
// for it and shows that secret's name, never its id (#820): before and after
// another secret of the same name is made nearer to its component, after a
// rename, and when the secret was picked by its id. A deleted secret is marked.
func TestEndpointShowsItsSecretByName(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, seededDSN(t), storage.WithSecretProvider(secret.NewStaticProvider(bytes.Repeat([]byte{0x7}, 32))))
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	tok, hash, prefix, err := auth.NewBearerToken()
	if err != nil {
		t.Fatalf("mint owner: %v", err)
	}
	if _, err := gw.BootstrapOwner(ctx, storage.OwnerSpec{Username: "root", SecretHash: hash, Prefix: prefix}); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	all := scope.Set{All: true}
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "amp-1"}, all, all, all, all, all); err != nil {
		t.Fatalf("create component: %v", err)
	}
	srv := httptest.NewServer(api.NewHandler(gw))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}

	seal := func(owner map[string]any) string {
		t.Helper()
		body := map[string]any{"name": "comm", "secret_type": "snmp-community", "fields": map[string]string{"community": "public"}}
		for k, v := range owner {
			body[k] = v
		}
		var s struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(c.do(tok, http.MethodPost, "/secrets", body, http.StatusCreated), &s); err != nil || s.ID == "" {
			t.Fatalf("create secret: %v", err)
		}
		return s.ID
	}
	type shown struct {
		ID      string            `json:"id"`
		Inputs  map[string]string `json:"inputs"`
		Secrets []struct {
			Input string `json:"input"`
			Name  string `json:"name"`
			State string `json:"state"`
		} `json:"secrets"`
	}
	platform := seal(map[string]any{"owner_kind": "platform"})
	var ep shown
	if err := json.Unmarshal(c.do(tok, http.MethodPost, "/endpoints", map[string]any{
		"driver": "snmp-generic", "component": "amp-1", "inputs": map[string]string{"host": "10.20.4.61", "community": "comm"},
	}, http.StatusCreated), &ep); err != nil {
		t.Fatalf("decode endpoint: %v", err)
	}
	ids := []string{platform}
	// Every read of the endpoint: its own, and the list.
	expect := func(when, input, name, state string) {
		t.Helper()
		for _, path := range []string{"/endpoints/" + ep.ID, "/endpoints"} {
			raw := c.do(tok, http.MethodGet, path, nil, http.StatusOK)
			for _, id := range ids {
				if strings.Contains(string(raw), id) {
					t.Fatalf("%s: %s shows a secret's id: %s", when, path, raw)
				}
			}
			var got shown
			if path == "/endpoints" {
				var list struct {
					Endpoints []shown `json:"endpoints"`
				}
				if err := json.Unmarshal(raw, &list); err != nil || len(list.Endpoints) != 1 {
					t.Fatalf("%s: list = %s (%v)", when, raw, err)
				}
				got = list.Endpoints[0]
			} else if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatalf("%s: %v", when, err)
			}
			if got.Inputs["community"] != input {
				t.Fatalf("%s: %s community = %q, want %q", when, path, got.Inputs["community"], input)
			}
			if len(got.Secrets) != 1 || got.Secrets[0].Input != "community" || got.Secrets[0].Name != name || got.Secrets[0].State != state {
				t.Fatalf("%s: %s secrets = %+v, want community %q %s", when, path, got.Secrets, name, state)
			}
		}
	}
	expect("after the attach", "comm", "comm", "ready")

	near := seal(map[string]any{"owner_kind": "component", "owner": "amp-1"})
	ids = append(ids, near)
	expect("after another of the name", "comm", "comm", "ready")

	c.do(tok, http.MethodPatch, "/endpoints/"+ep.ID, map[string]any{"inputs": map[string]string{"community": near}}, http.StatusOK)
	expect("after a pick by id", "comm", "comm", "ready")

	c.do(tok, http.MethodDelete, "/secrets/"+platform, nil, http.StatusNoContent)
	expect("after a delete of the one it no longer holds", "comm", "comm", "ready")
	c.do(tok, http.MethodDelete, "/secrets/"+near, nil, http.StatusNoContent)
	expect("after a delete of its secret", "", "", "deleted")
}
