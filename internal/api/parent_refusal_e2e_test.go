package api_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/api"
)

// The parent a create, a draft or a move names is refused by the three-way
// split on every tier (#1964, ADR-1343 applied to the rest): unreadable and
// nonexistent are one 404, byte for byte; readable but outside the write scope
// is a 403 that says so and what to do next (#1499); inside the scope is
// served. Driven against the location-grant fixture, so tech-east is the shape
// devseed ships, and floored is the same grant beside the viewer floor that
// lets it READ the west rows.

// parentRefusalFixture adds what the moves need to the location-grant fleet: a
// child to move on each tier, and a principal whose move scope covers it
// (a location grant reaches no modify action yet, #10), with and without the
// read floor.
type parentRefusalFixture struct {
	*locationGrantFixture
	mover, moverFloored string
}

func newParentRefusalFixture(t *testing.T) *parentRefusalFixture {
	t.Helper()
	f := newLocationGrantFixture(t)
	ctx := context.Background()
	f.c.do(f.owner, http.MethodPost, "/components", map[string]any{
		"name": "plate", "product": "generic-device", "parent": "rack",
	}, http.StatusCreated)
	f.c.do(f.owner, http.MethodPost, "/systems", map[string]any{"name": "sub-av", "parent": "av"}, http.StatusCreated)
	f.c.do(f.owner, http.MethodPost, "/locations", map[string]any{
		"name": "annex-2", "location_type": "building", "parent": "east",
	}, http.StatusCreated)
	f.c.do(f.owner, http.MethodPost, "/locations", map[string]any{
		"name": "closet", "location_type": "room", "parent": "annex",
	}, http.StatusCreated)

	grants := []grant{
		{role: "deploy", scopeKind: "component", scopeID: f.rackID},
		{role: "deploy", scopeKind: "system", scopeID: entityID(t, f.c, f.owner, "/systems", "av")},
		{role: "deploy", scopeKind: "location", scopeID: entityID(t, f.c, f.owner, "/locations", "east"), scopeOp: "subtree_excl_root"},
	}
	return &parentRefusalFixture{
		locationGrantFixture: f,
		mover:                userWithGrants(t, ctx, f.dsn, "mover", grants),
		moverFloored:         userWithGrants(t, ctx, f.dsn, "mover-floored", append(grants, grant{role: "viewer", scopeKind: "all"})),
	}
}

// parentOp is one route that names a parent: who is refused, who reads the
// parent through the floor, the request for a given parent, the parent that is
// served, the unreadable one, and the 403 detail a readable one earns.
type parentOp struct {
	name           string
	caller, floor  string
	path           string
	body           func(parent string) map[string]any
	served         string
	servedStatus   int
	unreadable     string
	readableDetail string
}

func TestAParentOutsideReadIsNotDisclosedOnAnyCreateDraftOrMove(t *testing.T) {
	t.Parallel()
	f := newParentRefusalFixture(t)

	comp := func(extra map[string]any) func(string) map[string]any {
		return func(parent string) map[string]any {
			b := map[string]any{"parent": parent}
			for k, v := range extra {
				b[k] = v
			}
			return b
		}
	}
	ops := []parentOp{
		{"component create", f.techEast, f.floored, "/components", comp(map[string]any{"name": "probe", "product": "generic-device"}),
			"rack", http.StatusCreated, "rack-west", api.ErrComponentParentOutOfScope},
		{"component draft", f.techEast, f.floored, "/components:renderLabel", comp(map[string]any{"name": "probe-d", "product": "generic-device"}),
			"rack", http.StatusOK, "rack-west", api.ErrComponentParentOutOfScope},
		{"component move", f.mover, f.moverFloored, "/components/plate:move", comp(nil),
			"rack", http.StatusOK, "rack-west", api.ErrComponentParentOutOfScope},
		{"system create", f.techEast, f.floored, "/systems", comp(map[string]any{"name": "probe"}),
			"av", http.StatusCreated, "av-west", api.ErrSystemParentOutOfScope},
		{"system draft", f.techEast, f.floored, "/systems:renderLabel", comp(map[string]any{"name": "probe-d"}),
			"av", http.StatusOK, "av-west", api.ErrSystemParentOutOfScope},
		{"system move", f.mover, f.moverFloored, "/systems/sub-av:move", comp(nil),
			"av", http.StatusOK, "av-west", api.ErrSystemParentOutOfScope},
		{"location create", f.techEast, f.floored, "/locations", comp(map[string]any{"name": "probe", "location_type": "room"}),
			"annex", http.StatusCreated, "west", "forbidden"},
		{"location draft", f.techEast, f.floored, "/locations:renderLabel", comp(map[string]any{"name": "probe-d", "location_type": "room"}),
			"annex", http.StatusOK, "west", "forbidden"},
		{"location move", f.techEast, f.floored, "/locations/closet:move", comp(nil),
			"annex-2", http.StatusOK, "west", "forbidden"},
	}

	for _, op := range ops {
		unreadStatus, unreadBody := f.c.send(op.caller, http.MethodPost, op.path, op.body(op.unreadable))
		missingStatus, missingBody := f.c.send(op.caller, http.MethodPost, op.path, op.body("nowhere"))
		if unreadStatus != http.StatusNotFound || missingStatus != http.StatusNotFound {
			t.Errorf("%s: unreadable parent = %d, nonexistent parent = %d, want 404 for both\nunreadable:  %s\nnonexistent: %s",
				op.name, unreadStatus, missingStatus, unreadBody, missingBody)
		}
		if string(unreadBody) != string(missingBody) {
			t.Errorf("%s: unreadable and nonexistent parents answered differently, which discloses the row:\nunreadable:  %s\nnonexistent: %s",
				op.name, unreadBody, missingBody)
		}

		// Readable through the floor, outside the write scope: the caller can
		// already GET the parent, so the refusal names it and the way forward.
		status, body := f.c.send(op.floor, http.MethodPost, op.path, op.body(op.unreadable))
		if status != http.StatusForbidden {
			t.Errorf("%s: readable parent outside the write scope = %d %s, want 403", op.name, status, body)
		} else if got := problemDetail(t, body); got != op.readableDetail {
			t.Errorf("%s: readable parent outside the write scope said %q, want %q", op.name, got, op.readableDetail)
		}

		// Inside the scope: served.
		if status, body := f.c.send(op.caller, http.MethodPost, op.path, op.body(op.served)); status != op.servedStatus {
			t.Errorf("%s: parent inside the write scope = %d %s, want %d", op.name, status, body, op.servedStatus)
		}
	}
}

// TestAScopedRootCreateSaysWhatWouldAdmitIt is #1499's root half: tech-east
// creating a component or system with no parent and no location (or at a
// location its grant does not reach, which the floor lets it read) is told that
// a root needs a fleet-wide grant or a location inside its own grant, never a
// bare "forbidden". The owner is served on the same bodies.
func TestAScopedRootCreateSaysWhatWouldAdmitIt(t *testing.T) {
	t.Parallel()
	f := newLocationGrantFixture(t)

	cases := []struct {
		name, caller, path string
		body               map[string]any
		detail             string
	}{
		{"component, no location", f.techEast, "/components", map[string]any{"name": "loose", "product": "generic-device"}, api.ErrComponentRootOutOfScope},
		{"component, readable location outside the grant", f.floored, "/components", map[string]any{"name": "loose", "product": "generic-device", "location": "west"}, api.ErrComponentRootOutOfScope},
		{"system, no location", f.techEast, "/systems", map[string]any{"name": "loose"}, api.ErrSystemRootOutOfScope},
		{"system, readable location outside the grant", f.floored, "/systems", map[string]any{"name": "loose", "location": "west"}, api.ErrSystemRootOutOfScope},
	}
	for _, c := range cases {
		status, body := f.c.send(c.caller, http.MethodPost, c.path, c.body)
		if status != http.StatusForbidden {
			t.Errorf("%s: %d %s, want 403", c.name, status, body)
			continue
		}
		if got := problemDetail(t, body); got != c.detail {
			t.Errorf("%s: said %q, want %q", c.name, got, c.detail)
		}
		f.c.do(f.owner, http.MethodPost, c.path, c.body, http.StatusCreated)
	}

	// The owner is served under a parent too, the body the scoped callers above
	// are refused on.
	f.c.do(f.owner, http.MethodPost, "/components", map[string]any{"name": "probe", "product": "generic-device", "parent": "rack-west"}, http.StatusCreated)
	f.c.do(f.owner, http.MethodPost, "/systems", map[string]any{"name": "probe", "parent": "av-west"}, http.StatusCreated)
}
