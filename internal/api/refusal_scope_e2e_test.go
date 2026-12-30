package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/secret"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// TestARefusalAnswersARowOutsideReadAsItAnswersNoRow is #3040's refusal
// family over HTTP: every write below names a row on another tier, and a row
// the caller cannot read gets the answer a row that does not exist gets,
// status and body, byte for byte. A row the caller can read keeps the truthful
// 403 (ADR-1964's three-way split), so the readable direction is pinned too.
//
// The rows a refusal must not tell apart, for a caller holding deploy on the
// system room-av (system:update), viewer on disp-ro, and deploy and operator
// on disp-rw:
//
//   - disp-hidden: a member of room-av filling its display slot at position
//     1, which the caller cannot read;
//   - disp-free: a component the caller cannot read that is bound nowhere;
//   - ghost: no row at all.
func TestARefusalAnswersARowOutsideReadAsItAnswersNoRow(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := seededDSN(t)
	gw, err := storage.NewPG(ctx, dsn, storage.WithSecretProvider(secret.NewStaticProvider(bytes.Repeat([]byte{0x7}, 32))))
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	t.Cleanup(gw.Close)
	srv := httptest.NewServer(api.NewHandler(gw))
	t.Cleanup(srv.Close)
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}
	owner := userWithGrants(t, ctx, dsn, "owner-all", []grant{{role: "owner", scopeKind: "all"}})

	c.do(owner, http.MethodPost, "/standards", map[string]any{"name": "refusal-room", "label": "Refusal Room"}, http.StatusCreated)
	c.do(owner, http.MethodPatch, "/standards/local/refusal-room/slots/display", map[string]any{
		"label": "Display", "quorum": 3, "accepted_types": []string{"generic-device"},
	}, http.StatusOK)
	c.do(owner, http.MethodPost, "/systems", map[string]any{"name": "room-av", "standard_id": "refusal-room"}, http.StatusCreated)
	c.do(owner, http.MethodPost, "/systems", map[string]any{"name": "room-hidden"}, http.StatusCreated)
	c.do(owner, http.MethodPost, "/locations", map[string]any{"name": "site-hidden", "location_type": "building"}, http.StatusCreated)
	// Positions 1, 2 and 3 in order: disp-hidden, disp-ro, disp-rw.
	for _, name := range []string{"disp-hidden", "disp-ro", "disp-rw"} {
		c.do(owner, http.MethodPost, "/components", map[string]any{"name": name, "product": "generic-device"}, http.StatusCreated)
		c.do(owner, http.MethodPut, "/systems/room-av/slots/display/assignments/"+name, nil, http.StatusNoContent)
	}
	c.do(owner, http.MethodPost, "/components", map[string]any{"name": "disp-free", "product": "generic-device"}, http.StatusCreated)
	// disp-rw is also bound into room-hidden, whose band carries a tag.
	c.do(owner, http.MethodPut, "/systems/room-hidden/members/disp-rw", nil, http.StatusNoContent)
	c.do(owner, http.MethodPost, "/tags", map[string]any{"name": "cost-center"}, http.StatusCreated)
	c.do(owner, http.MethodPost, "/systems/room-hidden:setTag", map[string]any{"key": "cost-center", "value": "cc-hidden"}, http.StatusOK)
	c.do(owner, http.MethodPost, "/systems/room-av:setTag", map[string]any{"key": "cost-center", "value": "cc-seen"}, http.StatusOK)

	id := func(base, name string) string { return entityID(t, c, owner, base, name) }
	caller := userWithGrants(t, ctx, dsn, "refusal-caller", []grant{
		{role: "deploy", scopeKind: "system", scopeID: id("/systems", "room-av"), scopeOp: scope.OpSelf},
		{role: "viewer", scopeKind: "component", scopeID: id("/components", "disp-ro")},
		{role: "deploy", scopeKind: "component", scopeID: id("/components", "disp-rw")},
		{role: "operator", scopeKind: "component", scopeID: id("/components", "disp-rw")},
	})

	// The premise: the caller opens room-av, disp-ro and disp-rw, and nothing else.
	for path, want := range map[string]int{
		"/systems/room-av": http.StatusOK, "/systems/room-hidden": http.StatusNotFound,
		"/components/disp-ro": http.StatusOK, "/components/disp-rw": http.StatusOK,
		"/components/disp-hidden": http.StatusNotFound, "/components/disp-free": http.StatusNotFound,
		"/locations/site-hidden": http.StatusNotFound,
	} {
		c.do(caller, http.MethodGet, path, nil, want)
	}

	// Each check records and moves on (Errorf, never Fatal), so one run names
	// every refusal that still tells the rows apart.
	type call func() (int, []byte)
	req := func(method, path string, body any) call {
		return func() (int, []byte) { return c.send(caller, method, path, body) }
	}
	// same asserts that every call answers status want with one body, the
	// first call's (a row that does not exist, where there is one).
	same := func(what string, want int, calls ...call) {
		t.Helper()
		var first string
		for i, r := range calls {
			status, body := r()
			if status != want {
				t.Errorf("%s (call %d) = %d %s, want %d", what, i, status, body, want)
				continue
			}
			if i == 0 {
				first = string(body)
			} else if string(body) != first {
				t.Errorf("%s (call %d) = %s, want the answer a row that does not exist gets, %s", what, i, body, first)
			}
		}
	}

	// A member or an occupant outside read answers as no row does.
	for _, route := range []struct {
		what, method, path string
	}{
		{"remove member", http.MethodDelete, "/systems/room-av/members/%s"},
		{"set primary", http.MethodPost, "/systems/room-av/members/%s:setPrimary"},
		{"unassign", http.MethodDelete, "/systems/room-av/slots/display/assignments/%s"},
	} {
		at := func(name string) call {
			return req(route.method, strings.Replace(route.path, "%s", name, 1), nil)
		}
		same(route.what, http.StatusNotFound, at("ghost"), at("disp-free"), at("disp-hidden"))
		// One the caller reads but may not update keeps the truthful 403.
		if status, body := at("disp-ro")(); status != http.StatusForbidden || !strings.Contains(string(body), "component:update") {
			t.Errorf("%s of a readable member outside component:update = %d %s, want a 403 naming component:update", route.what, status, body)
		}
	}

	// A swap reaching a position held outside read answers as an empty one.
	swap := func(a, b int) call {
		return req(http.MethodPost, "/systems/room-av/slots/display:swapPositions", map[string]any{"position": a, "with": b})
	}
	same("swap", http.StatusNotFound, swap(2, 4), swap(1, 2), swap(3, 1))
	// Two readable occupants swap, and swap back.
	same("swap readable", http.StatusNoContent, swap(2, 3), swap(2, 3))

	// A secret or variable owner outside read answers as no owner.
	secret := func(kind, owner string) call {
		return req(http.MethodPost, "/secrets", map[string]any{
			"name": "probe", "secret_type": "hmac-key", "owner_kind": kind, "owner": owner,
			"fields": map[string]string{"key": "k"},
		})
	}
	variable := func(kind, owner string) call {
		return req(http.MethodPost, "/variables", map[string]any{
			"name": "probe", "value_type": "string", "owner_kind": kind, "owner": owner, "value": "v",
		})
	}
	same("secret on a component", http.StatusUnprocessableEntity, secret("component", "ghost"), secret("component", "disp-hidden"))
	same("secret on a location", http.StatusUnprocessableEntity, secret("location", "ghost"), secret("location", "site-hidden"))
	same("variable on a component", http.StatusUnprocessableEntity, variable("component", "ghost"), variable("component", "disp-hidden"))
	same("variable on a system", http.StatusUnprocessableEntity, variable("system", "ghost"), variable("system", "room-hidden"))
	same("variable on a location", http.StatusUnprocessableEntity, variable("location", "ghost"), variable("location", "site-hidden"))
	// One the caller reads but may not create on keeps its 403.
	same("secret on a readable component outside secret:create", http.StatusForbidden, secret("component", "disp-ro"))
	same("variable on a readable component outside variable:create", http.StatusForbidden, variable("component", "disp-ro"))

	// An effective-tags system outside read answers as no system.
	tags := func(system string) call {
		return req(http.MethodGet, "/components/disp-rw/effective-tags?system="+system, nil)
	}
	same("effective tags", http.StatusOK, tags("ghost"), tags("room-hidden"))
	if _, body := tags("room-av")(); !strings.Contains(string(body), "cc-seen") {
		t.Errorf("effective tags against a readable system = %s, want its band's cc-seen", body)
	}

	// Two readable members sharing a name: the removal is refused as ambiguous
	// and names both by address, as the bind beside it does (#697), since
	// ambiguity is judged among rows the caller may read.
	for _, rack := range []string{"rack-a", "rack-b"} {
		c.do(owner, http.MethodPost, "/components", map[string]any{"name": rack, "product": "generic-device"}, http.StatusCreated)
		var twin struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(c.do(owner, http.MethodPost, "/components", map[string]any{"name": "twin", "product": "generic-device", "parent": rack}, http.StatusCreated), &twin); err != nil {
			t.Fatal(err)
		}
		c.do(owner, http.MethodPut, "/systems/room-av/members/"+twin.ID, nil, http.StatusNoContent)
	}
	if status, body := c.send(owner, http.MethodDelete, "/systems/room-av/members/twin", nil); status != http.StatusConflict ||
		!strings.Contains(string(body), "rack-a") || !strings.Contains(string(body), "rack-b") {
		t.Errorf("removing an ambiguous member = %d %s, want a 409 naming both candidates by address", status, body)
	}

	// Nothing a refusal answered moved anything: the slot still holds all
	// three, in order.
	var slots struct {
		Slots []struct {
			AssignedTo []string `json:"assigned_to"`
			Positions  []int    `json:"positions"`
		} `json:"slots"`
	}
	if err := json.Unmarshal(c.do(owner, http.MethodGet, "/systems/room-av/slots", nil, http.StatusOK), &slots); err != nil {
		t.Fatal(err)
	}
	got := slots.Slots[0]
	if !slices.Equal(got.AssignedTo, []string{"disp-hidden", "disp-ro", "disp-rw"}) || !slices.Equal(got.Positions, []int{1, 2, 3}) {
		t.Errorf("room-av's display slot after the refusals = %v at %v, want disp-hidden, disp-ro, disp-rw at 1, 2, 3", got.AssignedTo, got.Positions)
	}
}
