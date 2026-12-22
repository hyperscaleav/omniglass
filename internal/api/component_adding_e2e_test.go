package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// TestComponentFinishAdding drives #3546 over HTTP: a create with being_added
// makes a component the list leaves out and a GET reads with being_added set,
// and POST :finishAdding clears the mark so the list shows it.
func TestComponentFinishAdding(t *testing.T) {
	t.Parallel()
	dsn := seededDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn)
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

	type comp struct {
		Name       string `json:"name"`
		BeingAdded bool   `json:"being_added"`
	}
	decode := func(raw []byte) comp {
		var v comp
		if err := json.Unmarshal(raw, &v); err != nil {
			t.Fatalf("decode component: %v", err)
		}
		return v
	}
	listed := func() bool {
		var out struct {
			Components []comp `json:"components"`
		}
		if err := json.Unmarshal(c.do(tok, http.MethodGet, "/components", nil, http.StatusOK), &out); err != nil {
			t.Fatalf("decode list: %v", err)
		}
		for _, x := range out.Components {
			if x.Name == "half-made" {
				return true
			}
		}
		return false
	}

	made := decode(c.do(tok, http.MethodPost, "/components", map[string]any{"name": "half-made", "product": "generic-device", "being_added": true}, http.StatusCreated))
	if !made.BeingAdded {
		t.Errorf("create with being_added = %+v, want being_added", made)
	}
	if listed() {
		t.Error("a component being added is in the list, want it left out")
	}
	if got := decode(c.do(tok, http.MethodGet, "/components/half-made", nil, http.StatusOK)); !got.BeingAdded {
		t.Errorf("GET = %+v, want being_added", got)
	}
	if got := decode(c.do(tok, http.MethodPost, "/components/half-made:finishAdding", nil, http.StatusOK)); got.BeingAdded {
		t.Errorf(":finishAdding = %+v, want being_added cleared", got)
	}
	if !listed() {
		t.Error("a finished component is not in the list")
	}
	c.do(tok, http.MethodPost, "/components/nowhere:finishAdding", nil, http.StatusNotFound)
}
