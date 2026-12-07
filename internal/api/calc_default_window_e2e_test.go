package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// TestCalcDefaultWindowAPI drives the default window over HTTP (#3172): a
// calc-window that is not a window is a 422 at the variable write; a rule
// whose input names window default reads the platform's default, and its
// state returns the span it resolved to; changing the default moves the
// next computation's span.
func TestCalcDefaultWindowAPI(t *testing.T) {
	t.Parallel()
	dsn := seededDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	tok, hash, prefix, err := auth.NewBearerToken()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gw.BootstrapOwner(ctx, storage.OwnerSpec{Username: "root", SecretHash: hash, Prefix: prefix}); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(api.NewHandler(gw))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}
	c.do(tok, http.MethodPost, "/metric-types", map[string]any{"name": "availability", "data_type": "float"}, http.StatusCreated)
	c.do(tok, http.MethodPost, "/property-types", map[string]any{"name": "link-status", "data_type": "string"}, http.StatusCreated)
	calcProduct(t, c, tok, "link-dev", nil, []string{"local/link-status"})
	var comp struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(c.do(tok, http.MethodPost, "/components", map[string]any{"name": "codec-1", "product": "link-dev"}, http.StatusCreated), &comp); err != nil {
		t.Fatal(err)
	}
	if err := gw.InsertPropertySamples(ctx, storage.PushWriter(), []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: comp.ID,
		Key: "link-status", Value: "healthy", Source: "test", TS: time.Now().Add(-72 * time.Hour)}}); err != nil {
		t.Fatal(err)
	}

	p := problem{}
	if err := json.Unmarshal(c.do(tok, http.MethodPost, "/variables", map[string]any{"name": "calc-window", "value_type": "json",
		"owner_kind": "platform", "value": map[string]any{"window": "fortnight"}}, http.StatusUnprocessableEntity), &p); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(p.Detail, "a window is") {
		t.Fatalf("calc-window fortnight: %+v, want a 422 saying what a window is", p)
	}
	c.do(tok, http.MethodPost, "/variables", map[string]any{"name": "calc-window", "value_type": "json",
		"owner_kind": "platform", "value": map[string]any{"window": "previous(day)", "zone": "UTC"}}, http.StatusCreated)

	rule := map[string]any{"name": "link-availability",
		"inputs": []map[string]any{{"alias": "avail", "key": "link-status", "window": "default", "fold": `time_in_state("healthy")`}},
		"reduce": map[string]any{"expr": "avail * 100"}, "output_key": "availability"}
	var made struct {
		Inputs []struct {
			Window string `json:"window"`
			Zone   string `json:"zone"`
		} `json:"inputs"`
	}
	if err := json.Unmarshal(c.do(tok, http.MethodPost, "/calc-rules", rule, http.StatusCreated), &made); err != nil {
		t.Fatal(err)
	}
	if len(made.Inputs) != 1 || made.Inputs[0].Window != "default" || made.Inputs[0].Zone != "" {
		t.Fatalf("made inputs %+v, want window default, no zone", made.Inputs)
	}
	c.do(tok, http.MethodPost, "/calc-rules/local/link-availability/bindings", map[string]any{"product": "link-dev"}, http.StatusCreated)
	type state struct {
		Owners []struct {
			Value       json.RawMessage `json:"value"`
			WindowStart *time.Time      `json:"window_start"`
			WindowEnd   *time.Time      `json:"window_end"`
		} `json:"owners"`
	}
	read := func() state {
		t.Helper()
		if _, err := gw.DrainCalcPending(ctx, 10); err != nil {
			t.Fatal(err)
		}
		var st state
		if err := json.Unmarshal(c.do(tok, http.MethodGet, "/calc-rules/local/link-availability/state", nil, http.StatusOK), &st); err != nil {
			t.Fatal(err)
		}
		if len(st.Owners) != 1 || st.Owners[0].WindowStart == nil || st.Owners[0].WindowEnd == nil {
			t.Fatalf("state %+v, want one owner with a span", st)
		}
		return st
	}
	today := time.Now().UTC().Truncate(24 * time.Hour)
	if o := read().Owners[0]; !o.WindowStart.Equal(today.Add(-24*time.Hour)) || !o.WindowEnd.Equal(today) || string(o.Value) != "100" {
		t.Fatalf("state %+v, want 100 over yesterday: the platform default", o)
	}
	c.do(tok, http.MethodPatch, "/variables/calc-window", map[string]any{"value": map[string]any{"window": "day"}}, http.StatusOK)
	if o := read().Owners[0]; !o.WindowStart.Equal(today) {
		t.Fatalf("state %+v after the default changed, want today", o)
	}
}
