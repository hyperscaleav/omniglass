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

// A system is added to another with no slot and taken out again (#4569). It is
// listed with no slot, never affects the outer system's health, and takes
// system:update on both.
func TestASystemIsInAnotherWithNoSlot(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := seededDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	t.Cleanup(gw.Close)
	srv := httptest.NewServer(api.NewHandler(gw))
	t.Cleanup(srv.Close)
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}
	owner := userWithGrants(t, ctx, dsn, "owner-all", []grant{{role: "owner", scopeKind: "all"}})

	ids := map[string]string{}
	create := func(name string) {
		t.Helper()
		var made struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(c.do(owner, http.MethodPost, "/systems", map[string]any{"name": name}, http.StatusCreated), &made); err != nil {
			t.Fatal(err)
		}
		ids[name] = made.ID
	}
	create("boardroom")
	create("signage")
	create("hidden")
	outerOnly := userWithGrants(t, ctx, dsn, "outer-only", []grant{
		{role: "admin", scopeKind: "system", scopeID: ids["boardroom"]},
		{role: "viewer", scopeKind: "system", scopeID: ids["signage"]},
	})
	innerOnly := userWithGrants(t, ctx, dsn, "inner-only", []grant{
		{role: "admin", scopeKind: "system", scopeID: ids["signage"]},
		{role: "viewer", scopeKind: "system", scopeID: ids["boardroom"]},
	})

	const path = "/systems/boardroom/member-systems/signage"
	refused := func(tok, names string) {
		t.Helper()
		if body := string(c.do(tok, http.MethodPut, path, nil, http.StatusForbidden)); !strings.Contains(body, "you need system:update on "+names) {
			t.Errorf("the refusal = %s, want it to ask for system:update on %s", body, names)
		}
	}
	refused(outerOnly, "signage")
	refused(innerOnly, "boardroom")
	// A system the caller may not read is one that does not exist.
	c.do(outerOnly, http.MethodPut, "/systems/boardroom/member-systems/hidden", nil, http.StatusNotFound)

	c.do(owner, http.MethodPut, path, nil, http.StatusNoContent)
	c.do(owner, http.MethodPut, path, nil, http.StatusNoContent)
	// The other way round would be a loop.
	if body := string(c.do(owner, http.MethodPut, "/systems/signage/member-systems/boardroom", nil, http.StatusConflict)); !strings.Contains(body, "boardroom") {
		t.Errorf("the loop refusal = %s", body)
	}
	c.do(owner, http.MethodPut, "/systems/boardroom/member-systems/hidden", nil, http.StatusNoContent)

	type member struct {
		Name string `json:"name"`
		ID   string `json:"id"`
		Slot string `json:"slot"`
	}
	list := func(tok string) []member {
		t.Helper()
		var body struct {
			Members []member `json:"members"`
		}
		if err := json.Unmarshal(c.do(tok, http.MethodGet, "/systems/boardroom/member-systems", nil, http.StatusOK), &body); err != nil {
			t.Fatal(err)
		}
		return body.Members
	}
	if got := list(owner); len(got) != 2 || got[0] != (member{"hidden", ids["hidden"], ""}) || got[1] != (member{"signage", ids["signage"], ""}) {
		t.Errorf("the systems in boardroom = %+v", got)
	}
	// One the reader may not open is a name alone.
	if got := list(outerOnly); len(got) != 2 || got[0] != (member{Name: "hidden"}) {
		t.Errorf("what a reader of boardroom and signage is shown = %+v", got)
	}

	// Its failing leaves the outer system healthy, and the health read lists it
	// outside a slot.
	c.do(owner, http.MethodPost, "/components", map[string]any{"name": "screen", "product": "generic-device", "system": "signage"}, http.StatusCreated)
	c.do(owner, http.MethodPost, "/components/screen/alarms", map[string]any{"severity": "high", "message": "dark"}, http.StatusCreated)
	tick(t, ctx, gw)
	var health struct {
		Health  string `json:"health"`
		Members []struct {
			Kind, Name, Health string
			OutsideSlot        bool `json:"outside_slot"`
		} `json:"members"`
	}
	read := func(name string) {
		t.Helper()
		if err := json.Unmarshal(c.do(owner, http.MethodGet, "/systems/"+name+"/health", nil, http.StatusOK), &health); err != nil {
			t.Fatal(err)
		}
	}
	read("signage")
	if health.Health != "outage" {
		t.Fatalf("signage = %s, want outage", health.Health)
	}
	read("boardroom")
	if health.Health != "healthy" {
		t.Errorf("boardroom = %s with a system in no slot down, want healthy", health.Health)
	}
	found := false
	for _, m := range health.Members {
		if m.Name == "signage" {
			found = m.Kind == "system" && m.OutsideSlot && m.Health == "outage"
		}
	}
	if !found {
		t.Errorf("boardroom's members = %+v, want signage outside a slot", health.Members)
	}

	// In a slot it counts, by the slot's quorum, and cannot be taken out until
	// it leaves the slot.
	c.do(owner, http.MethodPatch, "/systems/boardroom/slots/screens", map[string]any{"holds": "systems", "quorum": 1}, http.StatusOK)
	c.do(owner, http.MethodPut, "/systems/boardroom/slots/screens/system-assignments/signage", nil, http.StatusNoContent)
	tick(t, ctx, gw)
	read("boardroom")
	if health.Health != "outage" {
		t.Errorf("boardroom = %s with signage down in its slot, want outage", health.Health)
	}
	c.do(owner, http.MethodDelete, path, nil, http.StatusConflict)
	c.do(owner, http.MethodDelete, "/systems/boardroom/slots/screens/system-assignments/signage", nil, http.StatusNoContent)
	// Leaving the slot ends the membership, as before.
	c.do(owner, http.MethodDelete, path, nil, http.StatusNotFound)

	c.do(owner, http.MethodPut, path, nil, http.StatusNoContent)
	c.do(outerOnly, http.MethodDelete, path, nil, http.StatusForbidden)
	c.do(owner, http.MethodDelete, path, nil, http.StatusNoContent)
	if got := list(owner); len(got) != 1 {
		t.Errorf("after signage is taken out, boardroom holds %+v", got)
	}
}
