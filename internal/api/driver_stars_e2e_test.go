package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A driver stars the keys that matter (#3159): a bad star is a 422 naming the
// key, and the list and get reads carry each star resolved along the search
// path to {key, lane, namespace}, in declared order. Skipped under -short.
func TestDriverStarsAPI(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, labSeededDSN(t))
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
	srv := httptest.NewServer(api.NewHandler(gw))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}

	// An operator's own property: a local key, which a star resolves to.
	c.do(tok, http.MethodPost, "/property-types", map[string]any{"name": "rack-slot", "data_type": "string"}, http.StatusCreated)

	spec := func(stars ...string) map[string]any {
		return map[string]any{"version": 1, "transport": "tcp", "stars": stars, "polls": []map[string]any{{
			"name": "p", "schedule": map[string]any{"every": "10s"},
			"request": map[string]any{"line": "X"},
			"emits": []map[string]any{
				{"name": "uptime", "extract": map[string]any{"regex": `UP (\d+)`}},
				{"name": "rack-slot", "extract": map[string]any{"regex": `SLOT (\S+)`}},
			},
		}}}
	}

	status, body := c.send(tok, http.MethodPost, "/drivers", map[string]any{
		"name": "starry", "label": "Starry", "spec": spec("serial-number"),
	})
	if status != http.StatusUnprocessableEntity || !strings.Contains(string(body), "serial-number") {
		t.Fatalf("a star the spec never emits: status %d body %s, want a 422 naming serial-number", status, body)
	}

	c.do(tok, http.MethodPost, "/drivers", map[string]any{
		"name": "starry", "label": "Starry", "spec": spec("rack-slot", "uptime"),
	}, http.StatusCreated)

	want := []map[string]string{
		{"key": "rack-slot", "lane": "property", "namespace": "local"},
		{"key": "uptime", "lane": "metric", "namespace": "builtin"},
	}
	var got struct {
		Stars []map[string]string `json:"stars"`
	}
	if err := json.Unmarshal(c.do(tok, http.MethodGet, "/drivers/local/starry", nil, http.StatusOK), &got); err != nil {
		t.Fatalf("decode get: %v", err)
	}
	if !reflect.DeepEqual(got.Stars, want) {
		t.Fatalf("get stars = %v, want %v", got.Stars, want)
	}

	var list struct {
		Drivers []struct {
			Name  string              `json:"name"`
			Stars []map[string]string `json:"stars"`
		} `json:"drivers"`
	}
	if err := json.Unmarshal(c.do(tok, http.MethodGet, "/drivers", nil, http.StatusOK), &list); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	seen := false
	for _, d := range list.Drivers {
		if d.Stars == nil {
			t.Fatalf("driver %s reads no stars list; want [] when it stars nothing", d.Name)
		}
		if d.Name == "starry" {
			seen = true
			if !reflect.DeepEqual(d.Stars, want) {
				t.Fatalf("list stars = %v, want %v", d.Stars, want)
			}
		}
	}
	if !seen {
		t.Fatal("list does not carry starry")
	}

	// It lists no identity (#4039), so its read says the default it falls back to.
	var fallback struct {
		Default  bool                `json:"identity_default"`
		Identity []map[string]string `json:"identity"`
	}
	if err := json.Unmarshal(c.do(tok, http.MethodGet, "/drivers/local/starry", nil, http.StatusOK), &fallback); err != nil {
		t.Fatalf("decode the default identity: %v", err)
	}
	if want := []map[string]string{
		{"key": "serial-number", "lane": "property", "namespace": "builtin"},
		{"key": "hostname", "lane": "property", "namespace": "builtin"},
		{"key": "ip-address", "lane": "property", "namespace": "builtin", "instead_of": "hostname"},
	}; !fallback.Default || !reflect.DeepEqual(fallback.Identity, want) {
		t.Fatalf("a driver with no list reads %+v, want the default %v", fallback, want)
	}

	// Its identity is held to the same rules, and to the stars: a key in
	// both lists is refused, and the reads carry the list resolved.
	both := spec("uptime")
	both["identity"] = []string{"rack-slot", "uptime"}
	status, body = c.send(tok, http.MethodPatch, "/drivers/local/starry", map[string]any{"spec": both})
	if status != http.StatusUnprocessableEntity || !strings.Contains(string(body), "uptime") || !strings.Contains(string(body), "both stars and identity") {
		t.Fatalf("a key in both lists: status %d body %s, want a 422 naming it", status, body)
	}
	both["identity"] = []string{"rack-slot"}
	c.do(tok, http.MethodPatch, "/drivers/local/starry", map[string]any{"spec": both}, http.StatusOK)
	var listed struct {
		Default  bool                `json:"identity_default"`
		Identity []map[string]string `json:"identity"`
	}
	if err := json.Unmarshal(c.do(tok, http.MethodGet, "/drivers/local/starry", nil, http.StatusOK), &listed); err != nil {
		t.Fatalf("decode identity: %v", err)
	}
	if listed.Default || !reflect.DeepEqual(listed.Identity, want[:1]) {
		t.Fatalf("get identity = %v, want %v", listed.Identity, want[:1])
	}

	// A lab driver's stars are seeded with it (#3160): the lab writes them
	// (ADR-3250) and they read back resolved against the builtin catalog.
	if err := json.Unmarshal(c.do(tok, http.MethodGet, "/drivers/local/kestrel-api", nil, http.StatusOK), &got); err != nil {
		t.Fatalf("decode the lab driver: %v", err)
	}
	if len(got.Stars) == 0 || got.Stars[0]["key"] != "call-state" || got.Stars[0]["namespace"] != "builtin" {
		t.Fatalf("kestrel-api stars = %v, want call-state first, builtin", got.Stars)
	}

	// An update to the stars is held to the same rules, and the read follows it.
	status, body = c.send(tok, http.MethodPatch, "/drivers/local/starry", map[string]any{"spec": spec("uptime", "uptime")})
	if status != http.StatusUnprocessableEntity || !strings.Contains(string(body), "twice") {
		t.Fatalf("a star listed twice: status %d body %s, want a 422 saying twice", status, body)
	}
	if err := json.Unmarshal(c.do(tok, http.MethodPatch, "/drivers/local/starry", map[string]any{"spec": spec("uptime")}, http.StatusOK), &got); err != nil {
		t.Fatalf("decode update: %v", err)
	}
	if !reflect.DeepEqual(got.Stars, want[1:]) {
		t.Fatalf("update stars = %v, want %v", got.Stars, want[1:])
	}
}
