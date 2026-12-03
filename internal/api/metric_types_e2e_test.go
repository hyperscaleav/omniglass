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

// TestMetricTypeAPI drives the /metric-types catalog over HTTP, the metric-lane
// mirror of TestPropertyAPI: an owner registers, reads, updates, and deletes a
// custom metric type; an official (seeded) one is read-only; a malformed name, a
// non-numeric data type, and a duplicate are rejected; and an ungranted user
// is forbidden to create.
func TestMetricTypeAPI(t *testing.T) {
	t.Parallel()
	dsn := seededDSN(t)
	ctx := context.Background()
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

	srv := httptest.NewServer(api.NewHandler(gw))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}

	// Register a custom metric type with its numeric facts.
	created := c.do(ownerTok, http.MethodPost, "/metric-types", map[string]any{
		"name": "pump-speed", "data_type": "int", "label": "Pump speed",
		"unit": "rpm", "precision": 0,
	}, http.StatusCreated)
	var mt struct {
		Name      string `json:"name"`
		DataType  string `json:"data_type"`
		Unit      string `json:"unit"`
		Precision *int   `json:"precision"`
		Official  bool   `json:"official"`
	}
	json.Unmarshal(created, &mt)
	if mt.Name != "pump-speed" || mt.DataType != "int" || mt.Unit != "rpm" || mt.Precision == nil || *mt.Precision != 0 || mt.Official {
		t.Fatalf("created = %+v", mt)
	}

	// Get it back.
	c.do(ownerTok, http.MethodGet, "/metric-types/local/pump-speed", nil, http.StatusOK)

	// List includes the custom type and the seeded official ones.
	var listed struct {
		MetricTypes []struct {
			Name string `json:"name"`
		} `json:"metric_types"`
	}
	json.Unmarshal(c.do(ownerTok, http.MethodGet, "/metric-types", nil, http.StatusOK), &listed)
	names := map[string]bool{}
	for _, m := range listed.MetricTypes {
		names[m.Name] = true
	}
	if !names["pump-speed"] || !names["icmp-rtt-avg"] || !names["tcp-connect-time"] {
		t.Fatalf("list missing metric types: %v", names)
	}

	// Update a mutable field.
	c.do(ownerTok, http.MethodPatch, "/metric-types/local/pump-speed", map[string]any{"label": "Pump Speed (RPM)"}, http.StatusOK)

	// A malformed name is a 422, and so is a non-numeric data type (the enum).
	c.do(ownerTok, http.MethodPost, "/metric-types", map[string]any{"name": "Bad-Name", "data_type": "int"}, http.StatusUnprocessableEntity)
	c.do(ownerTok, http.MethodPost, "/metric-types", map[string]any{"name": "power-state", "data_type": "string"}, http.StatusUnprocessableEntity)

	// A duplicate name is a 409.
	c.do(ownerTok, http.MethodPost, "/metric-types", map[string]any{"name": "pump-speed", "data_type": "int"}, http.StatusConflict)

	// An official (seeded) metric type is read-only (409).
	c.do(ownerTok, http.MethodPatch, "/metric-types/builtin/tcp-connect-time", map[string]any{"label": "x"}, http.StatusConflict)
	c.do(ownerTok, http.MethodDelete, "/metric-types/builtin/tcp-connect-time", nil, http.StatusConflict)

	// An unknown metric type is a 404.
	c.do(ownerTok, http.MethodGet, "/metric-types/local/nope", nil, http.StatusNotFound)

	// Delete the custom type.
	c.do(ownerTok, http.MethodDelete, "/metric-types/local/pump-speed", nil, http.StatusNoContent)

	// An ungranted user is forbidden to create.
	noneTok := userWithGrants(t, ctx, dsn, "nometrics", nil)
	c.do(noneTok, http.MethodPost, "/metric-types", map[string]any{"name": "nope-metric", "data_type": "int"}, http.StatusForbidden)
}

// A metric type's precision is a nullable integer, so it has no empty value to
// overload: it clears by being named in update_mask with no value (#1189,
// ADR-0091). Omitting it leaves it, a value sets it, and a mask naming other
// fields leaves it alone.
func TestMetricTypePrecisionClearsUnderUpdateMask(t *testing.T) {
	t.Parallel()
	dsn := seededDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	ownerTok := bootstrapOwnerTok(t, ctx, gw)
	srv := httptest.NewServer(api.NewHandler(gw))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}

	c.do(ownerTok, http.MethodPost, "/metric-types", map[string]any{
		"name": "blower-rpm", "data_type": "int", "unit": "rpm", "precision": 2,
	}, http.StatusCreated)

	precision := func(body map[string]any) *int {
		t.Helper()
		var mt struct {
			Precision *int `json:"precision"`
		}
		if err := json.Unmarshal(c.do(ownerTok, http.MethodPatch, "/metric-types/local/blower-rpm", body, http.StatusOK), &mt); err != nil {
			t.Fatalf("decode patch: %v", err)
		}
		return mt.Precision
	}
	want := func(step string, got *int, want int) {
		t.Helper()
		if got == nil || *got != want {
			t.Fatalf("%s: precision = %v, want %d", step, got, want)
		}
	}

	want("omitted", precision(map[string]any{"label": "Fan speed"}), 2)
	want("set", precision(map[string]any{"precision": 3}), 3)
	// A mask naming another field leaves precision, even though it is not in the body.
	want("mask names another field", precision(map[string]any{"unit": "rpm", "update_mask": []string{"unit"}}), 3)
	// Naming precision with no value clears it, on the response and on a re-read.
	if got := precision(map[string]any{"update_mask": []string{"precision"}}); got != nil {
		t.Fatalf("cleared: precision = %d, want none", *got)
	}
	var reread struct {
		Precision *int `json:"precision"`
	}
	json.Unmarshal(c.do(ownerTok, http.MethodGet, "/metric-types/local/blower-rpm", nil, http.StatusOK), &reread)
	if reread.Precision != nil {
		t.Fatalf("reread: precision = %d, want none", *reread.Precision)
	}
	// A mask naming a field the route does not patch is a 422, never a no-op.
	c.do(ownerTok, http.MethodPatch, "/metric-types/local/blower-rpm",
		map[string]any{"update_mask": []string{"data_type"}}, http.StatusUnprocessableEntity)
}
