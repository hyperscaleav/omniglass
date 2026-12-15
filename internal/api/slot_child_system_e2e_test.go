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

// A slot that holds systems takes a system's own child through the API
// (#3657): the slot reads back what it holds and the child in it, the
// refusals name both parties, a child in a slot cannot be moved or deleted,
// and the unassign frees it again.
func TestAChildSystemFillsASlotThroughTheAPI(t *testing.T) {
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
	c.do(owner, http.MethodPost, "/systems", map[string]any{"name": "codec-a", "parent": "room-1"}, http.StatusCreated)
	c.do(owner, http.MethodPost, "/systems", map[string]any{"name": "stray"}, http.StatusCreated)
	c.do(owner, http.MethodPatch, "/systems/room-1/slots/codecs",
		map[string]any{"label": "Codecs", "holds": "systems", "impact": "outage"}, http.StatusOK)
	detail := func(body []byte) string {
		t.Helper()
		var p struct {
			Detail string `json:"detail"`
		}
		if err := json.Unmarshal(body, &p); err != nil {
			t.Fatal(err)
		}
		return p.Detail
	}

	// What a slot holds cannot mix with the other kind's requirements.
	c.do(owner, http.MethodPatch, "/systems/room-1/slots/codecs",
		map[string]any{"accepted_types": []string{"display"}}, http.StatusUnprocessableEntity)

	put := "/systems/room-1/slots/codecs/system-assignments/"
	if d := detail(c.do(owner, http.MethodPut, put+"stray", nil, http.StatusUnprocessableEntity)); !strings.Contains(d, "stray") || !strings.Contains(d, "room-1") {
		t.Fatalf("assigning a system that is not room-1's child: %q, want it to name both", d)
	}
	c.do(owner, http.MethodPut, put+"codec-a", nil, http.StatusNoContent)
	c.do(owner, http.MethodPut, put+"codec-a", nil, http.StatusNoContent) // idempotent

	var list struct {
		Slots []struct {
			Name              string   `json:"name"`
			Holds             string   `json:"holds"`
			AcceptedStandards []string `json:"accepted_standards"`
			AssignedTo        []string `json:"assigned_to"`
		} `json:"slots"`
	}
	if err := json.Unmarshal(c.do(owner, http.MethodGet, "/systems/room-1/slots", nil, http.StatusOK), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Slots) != 1 || list.Slots[0].Holds != "systems" || list.Slots[0].AcceptedStandards == nil ||
		len(list.Slots[0].AssignedTo) != 1 || list.Slots[0].AssignedTo[0] != "codec-a" {
		t.Fatalf("room-1's slots = %+v, want codecs holding systems with codec-a in it", list.Slots)
	}

	var report struct {
		Members []struct {
			Kind string `json:"kind"`
			Name string `json:"name"`
			Slot string `json:"slot"`
		} `json:"members"`
	}
	if err := json.Unmarshal(c.do(owner, http.MethodGet, "/systems/room-1/health", nil, http.StatusOK), &report); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, m := range report.Members {
		found = found || (m.Kind == "system" && m.Name == "codec-a" && m.Slot == "codecs")
	}
	if !found {
		t.Fatalf("room-1's health members = %+v, want codec-a as a system in codecs", report.Members)
	}

	if d := detail(c.do(owner, http.MethodPost, "/systems/codec-a:move", map[string]any{"parent": ""}, http.StatusConflict)); !strings.Contains(d, "codecs") {
		t.Fatalf("moving the assigned child: %q, want it to name the codecs slot", d)
	}
	if d := detail(c.do(owner, http.MethodDelete, "/systems/codec-a", nil, http.StatusConflict)); !strings.Contains(d, "codecs") {
		t.Fatalf("deleting the assigned child: %q, want it to name the codecs slot", d)
	}
	c.do(owner, http.MethodPatch, "/systems/room-1/slots/codecs", map[string]any{"holds": "components"}, http.StatusConflict)

	c.do(owner, http.MethodDelete, put+"codec-a", nil, http.StatusNoContent)
	if d := detail(c.do(owner, http.MethodDelete, put+"codec-a", nil, http.StatusNotFound)); !strings.Contains(d, "system") {
		t.Fatalf("unassigning a child not in the slot: %q, want it to say the system is not filling it", d)
	}
	c.do(owner, http.MethodDelete, "/systems/codec-a", nil, http.StatusNoContent)
}
