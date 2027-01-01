package api_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// TestDeleteATypeWithStoredValuesAPI: the delete of a metric or property type
// with a stored value is a 409 that says why (#4550).
func TestDeleteATypeWithStoredValuesAPI(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, seededDSN(t))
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

	c.do(tok, http.MethodPost, "/metric-types", map[string]any{"name": "pump-speed", "data_type": "int"}, http.StatusCreated)
	c.do(tok, http.MethodPost, "/property-types", map[string]any{"name": "pump-state", "data_type": "string"}, http.StatusCreated)
	c.do(tok, http.MethodPost, "/locations", map[string]any{"name": "hq", "location_type": "campus"}, http.StatusCreated)
	owner := "hq"
	if err := gw.InsertMetricSamples(ctx, storage.PushWriter(), []storage.MetricSampleWrite{{OwnerKind: "location", OwnerID: owner, Key: "pump-speed", Value: 1, Source: "feed", TS: time.Now().UTC()}}); err != nil {
		t.Fatalf("store metric: %v", err)
	}
	c.do(tok, http.MethodPut, "/locations/hq/properties/pump-state", map[string]any{"value": "on"}, http.StatusOK)

	for _, path := range []string{"/metric-types/local/pump-speed", "/property-types/local/pump-state"} {
		body := c.do(tok, http.MethodDelete, path, nil, http.StatusConflict)
		if !strings.Contains(string(body), "it has stored values, and history is always kept") {
			t.Errorf("DELETE %s: %s", path, body)
		}
		c.do(tok, http.MethodGet, path, nil, http.StatusOK)
	}
}
