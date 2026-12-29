package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// TestACalculatedValueReadsWhenItWasWorkedOut drives the two fields a
// calculated value carries over HTTP (#4268): calculated_at is recent while the
// value's own row is hours old, and calculation_problem says why it may no
// longer be true, on the metrics and the properties read.
func TestACalculatedValueReadsWhenItWasWorkedOut(t *testing.T) {
	t.Parallel()
	dsn := seededDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	exec := func(sql string) {
		t.Helper()
		if _, err := conn.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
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
	c.do(tok, http.MethodPost, "/products", map[string]any{"name": "panel", "label": "Panel", "kind": "device", "component_type": "generic-device"}, http.StatusCreated)
	c.do(tok, http.MethodPut, "/products/local/panel/metrics/builtin/room-temperature", map[string]any{"required": false}, http.StatusOK)
	c.do(tok, http.MethodPost, "/components", map[string]any{"name": "c1", "product": "panel"}, http.StatusCreated)
	c.do(tok, http.MethodPost, "/metric-types", map[string]any{"name": "avg-temp", "data_type": "float"}, http.StatusCreated)
	c.do(tok, http.MethodPost, "/property-types", map[string]any{"name": "too-hot", "data_type": "bool"}, http.StatusCreated)
	for output, expr := range map[string]string{"avg-temp": "avg(t)", "too-hot": "max(t) > 30"} {
		c.do(tok, http.MethodPost, "/calc-rules", map[string]any{"name": "make-" + output, "inputs": []map[string]any{{"alias": "t", "key": "room-temperature"}},
			"reduce": map[string]any{"expr": expr}, "output_key": output}, http.StatusCreated)
		c.do(tok, http.MethodPost, "/calc-rules/local/make-"+output+"/bindings", map[string]any{"component": "c1"}, http.StatusCreated)
	}
	if err := gw.InsertMetricSamples(ctx, storage.PushWriter(), []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: "c1", Key: "room-temperature", Value: 20, TS: time.Now()}}); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.DrainCalcPending(ctx, 100); err != nil {
		t.Fatal(err)
	}
	exec(`update metric set ts = ts - interval '3 hours' where source_rule is not null`)
	exec(`update property set ts = ts - interval '3 hours' where source_rule is not null`)

	type value struct {
		Metric       string     `json:"metric_type_name"`
		Property     string     `json:"property_type_name"`
		SourceRule   string     `json:"source_rule"`
		CalculatedAt *time.Time `json:"calculated_at"`
		Problem      string     `json:"calculation_problem"`
	}
	read := func(key string) value {
		t.Helper()
		for _, lane := range []string{"metrics", "properties"} {
			var body map[string]json.RawMessage
			if err := json.Unmarshal(c.do(tok, http.MethodGet, "/components/c1/"+lane, nil, http.StatusOK), &body); err != nil {
				t.Fatal(err)
			}
			var vs []value
			if err := json.Unmarshal(body[lane], &vs); err != nil {
				t.Fatal(err)
			}
			for _, v := range vs {
				if v.Metric == key || v.Property == key {
					return v
				}
			}
		}
		t.Fatalf("no %s on c1", key)
		return value{}
	}
	for _, key := range []string{"avg-temp", "too-hot"} {
		v := read(key)
		if v.SourceRule != "make-"+key || v.Problem != "" || v.CalculatedAt == nil || time.Since(*v.CalculatedAt) > time.Minute {
			t.Errorf("steady %s: %+v, want worked out just now with no problem", key, v)
		}
	}
	exec(`update component_calc_rule_state set value = null, missing = '["room-temperature"]', stale = '[{"key":"room-temperature","instance":""}]'`)
	for _, key := range []string{"avg-temp", "too-hot"} {
		if v := read(key); v.Problem != "stale_input" || v.CalculatedAt != nil {
			t.Errorf("%s with a stale input: %+v, want stale_input and no calculated_at", key, v)
		}
	}
}
