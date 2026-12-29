package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// overriddenSlotWire is one effective slot as a system reads it, with the
// fields a per-system override moves (#3656).
type overriddenSlotWire struct {
	Name                    string `json:"name"`
	Quorum                  int    `json:"quorum"`
	ExpectedInput           string `json:"expected_input"`
	ExpectedInputOverridden bool   `json:"expected_input_overridden"`
	QuorumDefault           int    `json:"quorum_default"`
	QuorumOverridden        bool   `json:"quorum_overridden"`
}

// A system's slot override sets and withdraws expected_input and quorum each
// on its own: setting one never drops the other. A quorum of 0 is taken, and
// one below 0 or above the slot's capacity is refused.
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
		"label": "Main display", "quorum": 1, "capacity": 2, "expected_input": "hdmi1",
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
	if got := read(); got.ExpectedInput != "hdmi3" || !got.ExpectedInputOverridden || got.Quorum != 1 || got.QuorumOverridden {
		t.Fatalf("after setting expected_input = %+v, want hdmi3 and the declared quorum", got)
	}
	for _, q := range []int{2, 0} {
		c.do(owner, http.MethodPost, override, map[string]any{"quorum": q}, http.StatusNoContent)
		if got := read(); got.Quorum != q || !got.QuorumOverridden || got.QuorumDefault != 1 || got.ExpectedInput != "hdmi3" {
			t.Fatalf("after setting quorum = %+v, want quorum %d over 1, hdmi3 kept", got, q)
		}
	}
	c.do(owner, http.MethodPost, override, map[string]any{"withdraw": []string{"expected_input"}}, http.StatusNoContent)
	if got := read(); got.ExpectedInput != "hdmi1" || got.ExpectedInputOverridden || got.Quorum != 0 || !got.QuorumOverridden {
		t.Fatalf("after withdrawing expected_input = %+v, want hdmi1 back, quorum 0 kept", got)
	}
	for _, refused := range []map[string]any{{"quorum": 3}, {"quorum": -1}, {"impact": "none"}, {"withdraw": []string{"label"}}, {"withdraw": []string{"impact"}}} {
		c.do(owner, http.MethodPost, override, refused, http.StatusUnprocessableEntity)
	}
	c.do(owner, http.MethodPost, override, map[string]any{"withdraw": []string{"quorum"}}, http.StatusNoContent)
	if got := read(); got.QuorumOverridden || got.Quorum != 1 {
		t.Fatalf("after withdrawing the rest = %+v, want the declaration's own", got)
	}

	// The slot's own quorum takes 0 too, and refuses what an override does.
	slot := "/systems/room-1/slots/main-display"
	c.do(owner, http.MethodPatch, slot, map[string]any{"quorum": 0}, http.StatusOK)
	if got := read(); got.Quorum != 0 {
		t.Fatalf("after declaring a quorum of 0 = %+v, want it kept", got)
	}
	c.do(owner, http.MethodPatch, slot, map[string]any{"quorum": -1}, http.StatusUnprocessableEntity)
	c.do(owner, http.MethodPatch, slot, map[string]any{"quorum": 3}, http.StatusUnprocessableEntity)
}

// Lowering a standard slot's capacity below a system's quorum override is a
// 409 that names the system only to a caller who may read it (#3656, #1216).
func TestLoweringCapacityBelowAQuorumOverrideIsAConflict(t *testing.T) {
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
	owner := bootstrapOwnerTok(t, ctx, gw)
	srv := httptest.NewServer(api.NewHandler(gw))
	t.Cleanup(srv.Close)
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}

	c.do(owner, http.MethodPost, "/standards", map[string]any{"name": "cap-std", "label": "Cap"}, http.StatusCreated)
	slot := "/standards/local/cap-std/slots/mics"
	c.do(owner, http.MethodPatch, slot, map[string]any{"label": "Mics", "quorum": 1, "capacity": 4}, http.StatusOK)
	c.do(owner, http.MethodPost, "/systems", map[string]any{"name": "cap-room", "standard_id": "cap-std"}, http.StatusCreated)
	c.do(owner, http.MethodPost, "/systems/cap-room/slots/mics:override", map[string]any{"quorum": 3}, http.StatusNoContent)

	var problem struct {
		Detail string `json:"detail"`
	}
	if err := json.Unmarshal(c.do(owner, http.MethodPatch, slot, map[string]any{"capacity": 2}, http.StatusConflict), &problem); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(problem.Detail, "cap-room") || !strings.Contains(problem.Detail, "quorum") {
		t.Fatalf("owner's refusal = %q, want it to name cap-room and its quorum", problem.Detail)
	}
	// Someone who edits every standard and reads only another location cannot
	// read cap-room: refused, nothing named.
	c.do(owner, http.MethodPost, "/locations", map[string]any{"name": "elsewhere", "location_type": "campus"}, http.StatusCreated)
	c, editor := standardEditor(t, c, dsn, grant{role: "admin", scopeKind: "location", scopeID: entityID(t, c, owner, "/locations", "elsewhere")})
	c.do(editor, http.MethodGet, "/systems/cap-room", nil, http.StatusNotFound)
	raw := string(c.do(editor, http.MethodPatch, slot, map[string]any{"capacity": 2}, http.StatusConflict))
	if strings.Contains(raw, "cap-room") {
		t.Fatalf("the editor's refusal = %s, want no system named", raw)
	}
}
