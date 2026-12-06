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

// TestCalcRuleFoldAPI drives a fold input over HTTP (#3168): a rule written
// with an input's window, zone and fold reads them back in their canonical
// form, the validate route binds the alias as one number, the preview and the
// tick compute the share, the state route returns the resolved span and the
// covered span, and a window past its fold's tier is a 422 on the input's
// window naming the fold and the limit.
func TestCalcRuleFoldAPI(t *testing.T) {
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
	today := time.Now().UTC().Truncate(24 * time.Hour)
	yesterday := today.Add(-24 * time.Hour)
	for _, s := range []struct {
		v  string
		at time.Time
	}{{"down", yesterday.Add(-time.Hour)}, {"healthy", yesterday.Add(6 * time.Hour)}, {"down", yesterday.Add(12 * time.Hour)}} {
		if err := gw.InsertPropertySamples(ctx, storage.PushWriter(), []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: comp.ID,
			Key: "link-status", Value: s.v, Source: "test", TS: s.at}}); err != nil {
			t.Fatal(err)
		}
	}
	input := map[string]any{"alias": "avail", "key": "link-status", "window": "previous(over(day))", "zone": "UTC",
		"fold": `time_in_state( "healthy" )`}
	rule := map[string]any{"name": "link-availability", "inputs": []map[string]any{input},
		"reduce": map[string]any{"expr": "avail * 100"}, "output_key": "availability"}

	var v struct {
		OK       bool `json:"ok"`
		Bindings []struct {
			Name string `json:"name"`
			Type string `json:"type"`
		} `json:"bindings"`
	}
	if err := json.Unmarshal(c.do(tok, http.MethodPost, "/expressions:validate", map[string]any{"site": "calc", "source": "avail * 100",
		"key": "availability", "inputs": []map[string]any{input}}, http.StatusOK), &v); err != nil {
		t.Fatal(err)
	}
	// The site also binds var, the owner's number variables.
	if !v.OK || len(v.Bindings) != 2 || v.Bindings[0].Name != "avail" || v.Bindings[0].Type != "float64" {
		t.Fatalf("validate %+v, want avail bound as one float64", v)
	}

	var pv struct {
		Owners []struct {
			Value json.RawMessage `json:"value"`
		} `json:"owners"`
	}
	if err := json.Unmarshal(c.do(tok, http.MethodPost, "/calc-rules:preview", rule, http.StatusOK), &pv); err != nil {
		t.Fatal(err)
	}
	if len(pv.Owners) != 1 || string(pv.Owners[0].Value) != "25" {
		t.Fatalf("preview %+v, want 25: six of yesterday's 24 hours healthy", pv)
	}

	var made struct {
		Inputs []struct {
			Window string `json:"window"`
			Zone   string `json:"zone"`
			Fold   string `json:"fold"`
		} `json:"inputs"`
	}
	if err := json.Unmarshal(c.do(tok, http.MethodPost, "/calc-rules", rule, http.StatusCreated), &made); err != nil {
		t.Fatal(err)
	}
	if len(made.Inputs) != 1 || made.Inputs[0].Window != "previous(day)" || made.Inputs[0].Zone != "UTC" || made.Inputs[0].Fold != `time_in_state("healthy")` {
		t.Fatalf("made inputs %+v, want the canonical window and fold", made.Inputs)
	}
	c.do(tok, http.MethodPost, "/calc-rules/local/link-availability/bindings", map[string]any{"product": "link-dev"}, http.StatusCreated)
	if _, err := gw.DrainCalcPending(ctx, 10); err != nil {
		t.Fatal(err)
	}
	var st struct {
		Owners []struct {
			Value          json.RawMessage `json:"value"`
			WindowStart    *time.Time      `json:"window_start"`
			WindowEnd      *time.Time      `json:"window_end"`
			CoveredFrom    *time.Time      `json:"covered_from"`
			CoveredThrough *time.Time      `json:"covered_through"`
		} `json:"owners"`
	}
	if err := json.Unmarshal(c.do(tok, http.MethodGet, "/calc-rules/local/link-availability/state", nil, http.StatusOK), &st); err != nil {
		t.Fatal(err)
	}
	if len(st.Owners) != 1 {
		t.Fatalf("state %+v, want one owner", st)
	}
	o := st.Owners[0]
	if string(o.Value) != "25" || o.WindowStart == nil || !o.WindowStart.Equal(yesterday) || o.WindowEnd == nil || !o.WindowEnd.Equal(today) ||
		o.CoveredFrom == nil || !o.CoveredFrom.Equal(yesterday) || o.CoveredThrough == nil || !o.CoveredThrough.Equal(today) {
		t.Fatalf("state owner %+v, want 25 over yesterday, covered whole", o)
	}

	long := map[string]any{"name": "link-2y",
		"inputs": []map[string]any{{"alias": "avail", "key": "link-status", "window": "previous(year)", "fold": `time_in_state("healthy")`}},
		"reduce": map[string]any{"expr": "avail"}, "output_key": "availability", "enabled": false}
	p := problem{}
	if err := json.Unmarshal(c.do(tok, http.MethodPost, "/calc-rules", long, http.StatusUnprocessableEntity), &p); err != nil {
		t.Fatal(err)
	}
	if len(p.Errors) != 1 || p.Errors[0].Location != "body.inputs[0].window" || !strings.Contains(p.Errors[0].Message, "retention.trend_days") {
		t.Fatalf("previous(year): %+v, want a 422 at body.inputs[0].window naming retention.trend_days", p)
	}
}
