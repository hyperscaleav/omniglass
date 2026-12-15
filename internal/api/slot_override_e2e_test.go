package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// overriddenSlotWire is one effective slot as a system reads it, with the
// fields a per-system override moves (#3656).
type overriddenSlotWire struct {
	Name                    string `json:"name"`
	Quorum                  int    `json:"quorum"`
	Impact                  string `json:"impact"`
	ExpectedInput           string `json:"expected_input"`
	ExpectedInputOverridden bool   `json:"expected_input_overridden"`
	ImpactDefault           string `json:"impact_default"`
	ImpactOverridden        bool   `json:"impact_overridden"`
	QuorumDefault           int    `json:"quorum_default"`
	QuorumOverridden        bool   `json:"quorum_overridden"`
}

// A system's slot override sets and withdraws expected_input, impact and
// quorum each on its own: setting one never drops another, and a quorum
// outside 1 and the slot's capacity is refused.
func TestASlotOverrideSetsEachFieldOnItsOwn(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, seededDSN(t))
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	t.Cleanup(gw.Close)
	owner := bootstrapOwnerTok(t, ctx, gw)
	srv := httptest.NewServer(api.NewHandler(gw))
	t.Cleanup(srv.Close)
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}

	c.do(owner, http.MethodPost, "/systems", map[string]any{"name": "room-1"}, http.StatusCreated)
	c.do(owner, http.MethodPatch, "/systems/room-1/slots/main-display", map[string]any{
		"label": "Main display", "quorum": 1, "capacity": 2, "impact": "outage", "expected_input": "hdmi1",
	}, http.StatusOK)
	read := func() overriddenSlotWire {
		t.Helper()
		var list struct {
			Slots []overriddenSlotWire `json:"slots"`
		}
		if err := json.Unmarshal(c.do(owner, http.MethodGet, "/systems/room-1/slots", nil, http.StatusOK), &list); err != nil {
			t.Fatal(err)
		}
		return list.Slots[0]
	}
	override := "/systems/room-1/slots/main-display:override"

	c.do(owner, http.MethodPost, override, map[string]any{"expected_input": "hdmi3"}, http.StatusNoContent)
	c.do(owner, http.MethodPost, override, map[string]any{"impact": "none"}, http.StatusNoContent)
	got := read()
	if got.ExpectedInput != "hdmi3" || !got.ExpectedInputOverridden || got.Impact != "none" || !got.ImpactOverridden || got.ImpactDefault != "outage" {
		t.Fatalf("after setting impact = %+v, want hdmi3 kept beside impact none over outage", got)
	}
	c.do(owner, http.MethodPost, override, map[string]any{"quorum": 2}, http.StatusNoContent)
	if got := read(); got.Quorum != 2 || !got.QuorumOverridden || got.QuorumDefault != 1 || got.Impact != "none" {
		t.Fatalf("after setting quorum = %+v, want quorum 2 over 1, impact still none", got)
	}
	c.do(owner, http.MethodPost, override, map[string]any{"withdraw": []string{"expected_input"}}, http.StatusNoContent)
	if got := read(); got.ExpectedInput != "hdmi1" || got.ExpectedInputOverridden || got.Impact != "none" || got.Quorum != 2 {
		t.Fatalf("after withdrawing expected_input = %+v, want hdmi1 back, impact and quorum kept", got)
	}
	c.do(owner, http.MethodPost, override, map[string]any{"quorum": 3}, http.StatusUnprocessableEntity)
	c.do(owner, http.MethodPost, override, map[string]any{"quorum": 0}, http.StatusUnprocessableEntity)
	c.do(owner, http.MethodPost, override, map[string]any{"impact": "broken"}, http.StatusUnprocessableEntity)
	c.do(owner, http.MethodPost, override, map[string]any{"withdraw": []string{"label"}}, http.StatusUnprocessableEntity)
	c.do(owner, http.MethodPost, override, map[string]any{"withdraw": []string{"impact", "quorum"}}, http.StatusNoContent)
	if got := read(); got.ImpactOverridden || got.QuorumOverridden || got.Impact != "outage" || got.Quorum != 1 {
		t.Fatalf("after withdrawing the rest = %+v, want the declaration's own", got)
	}
}
