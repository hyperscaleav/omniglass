package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/jackc/pgx/v5"
)

// What a LOCATION-scoped deploy grant reaches on the system and component
// tiers, driven against the shape devseed ships as `tech-east`
// (internal/devseed/fixtures.yaml): one deploy grant at a location root, with
// the under-only operator, and nothing else.
//
// Until #1498 that grant reached no system and no component at all, not even
// to read one, because every tree tier was contained by its own scope kind
// alone (#714). The cross-tier expansion's create-and-read half has landed: a
// location grant now reads the systems and components placed under its
// location, and creates root ones placed there, while every modify action
// (update, rename, move, delete) keeps its own tier until the rest of #10. This
// file is where each half of that line shows up as a deliberate decision.

type locationGrantFixture struct {
	c *apiClient
	// dsn is kept so a test can mint a further user against the same fleet.
	dsn string
	// owner runs the control half: the identical body, served, so every refusal
	// below is a scope boundary rather than a broken route.
	owner string
	// techEast is devseed's shape exactly: one deploy grant at a location root,
	// with the under-only operator, and nothing else.
	techEast string
	// floored is that same grant beside the all-scoped viewer floor, so it can
	// READ west, the location outside its grant: a refusal there is then about
	// the create scope, not about visibility.
	floored string
	rackID  string
}

// newLocationGrantFixture builds east (with annex under it) and west, each
// holding a system and a component placed by the owner. amp is placed by its
// primary system alone (no location of its own), which is the effective-place
// rule a component follows.
func newLocationGrantFixture(t *testing.T) *locationGrantFixture {
	t.Helper()
	dsn := seededDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	t.Cleanup(gw.Close)
	srv := httptest.NewServer(api.NewHandler(gw))
	t.Cleanup(srv.Close)
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}
	owner := userWithGrants(t, ctx, dsn, "owner-all", []grant{{role: "owner", scopeKind: "all"}})

	c.do(owner, http.MethodPost, "/locations", map[string]any{"name": "east", "location_type": "campus"}, http.StatusCreated)
	c.do(owner, http.MethodPost, "/locations", map[string]any{
		"name": "annex", "location_type": "building", "parent": "east",
	}, http.StatusCreated)
	c.do(owner, http.MethodPost, "/locations", map[string]any{"name": "west", "location_type": "campus"}, http.StatusCreated)
	c.do(owner, http.MethodPost, "/systems", map[string]any{
		"name": "av", "system_type_id": "board", "location": "annex",
	}, http.StatusCreated)
	c.do(owner, http.MethodPost, "/systems", map[string]any{
		"name": "av-west", "system_type_id": "board", "location": "west",
	}, http.StatusCreated)
	rack := createdID(t, c.do(owner, http.MethodPost, "/components", map[string]any{
		"name": "rack", "product": "generic-device", "location": "annex",
	}, http.StatusCreated))
	c.do(owner, http.MethodPost, "/components", map[string]any{
		"name": "amp", "product": "generic-device", "system": "av",
	}, http.StatusCreated)
	c.do(owner, http.MethodPost, "/components", map[string]any{
		"name": "rack-west", "product": "generic-device", "location": "west",
	}, http.StatusCreated)

	eastID := entityID(t, c, owner, "/locations", "east")
	deployAtEast := grant{role: "deploy", scopeKind: "location", scopeID: eastID, scopeOp: "subtree_excl_root"}
	return &locationGrantFixture{
		c: c, dsn: dsn, owner: owner, rackID: rack,
		techEast: userWithGrants(t, ctx, dsn, "tech-east", []grant{deployAtEast}),
		floored:  userWithGrants(t, ctx, dsn, "tech-east-floored", []grant{deployAtEast, {role: "viewer", scopeKind: "all"}}),
	}
}

// TestALocationGrantCreatesARootSystemAndComponentInItsLocation is the field
// tech's build-out (#1498): with the one grant devseed ships, a root system and
// a root component placed inside the granted location are served. A location
// outside the grant, which the caller cannot read, is the placement bind's
// non-disclosing 422; a root with no location at all has nothing that could
// admit it and stays the 403 it was.
func TestALocationGrantCreatesARootSystemAndComponentInItsLocation(t *testing.T) {
	t.Parallel()
	f := newLocationGrantFixture(t)

	f.c.do(f.techEast, http.MethodPost, "/systems", map[string]any{
		"name": "lab-av", "label": "Media Lab AV", "location": "annex",
	}, http.StatusCreated)
	f.c.do(f.techEast, http.MethodPost, "/components", map[string]any{
		"name": "lab-display", "label": "Lab Display", "product": "generic-device", "location": "annex",
	}, http.StatusCreated)

	// Outside east: not readable, so refused as absent, exactly as before.
	f.c.do(f.techEast, http.MethodPost, "/systems", map[string]any{
		"name": "far-av", "location": "west",
	}, http.StatusUnprocessableEntity)
	f.c.do(f.techEast, http.MethodPost, "/components", map[string]any{
		"name": "far-display", "product": "generic-device", "location": "west",
	}, http.StatusUnprocessableEntity)

	// Readable through the floor but outside the create scope: the location
	// exists for this caller, so the refusal names the missing authority.
	f.c.do(f.floored, http.MethodPost, "/systems", map[string]any{
		"name": "far-av", "location": "west",
	}, http.StatusForbidden)
	f.c.do(f.floored, http.MethodPost, "/components", map[string]any{
		"name": "far-display", "product": "generic-device", "location": "west",
	}, http.StatusForbidden)

	// No location: a root placed nowhere still needs an all-scoped grant.
	f.c.do(f.techEast, http.MethodPost, "/systems", map[string]any{"name": "loose-av"}, http.StatusForbidden)
	f.c.do(f.techEast, http.MethodPost, "/components", map[string]any{
		"name": "loose-display", "product": "generic-device",
	}, http.StatusForbidden)

	// The owner is served on the refused bodies, so each refusal above is a
	// scope boundary rather than a broken route.
	f.c.do(f.owner, http.MethodPost, "/systems", map[string]any{"name": "far-av", "location": "west"}, http.StatusCreated)
	f.c.do(f.owner, http.MethodPost, "/systems", map[string]any{"name": "loose-av"}, http.StatusCreated)
}

// TestALocationGrantReadsTheSystemsAndComponentsPlacedInIt is the read half:
// the list and the get answer with exactly the rows placed under east, the
// ones the tech created beside the ones already there, and nothing in west. A
// component with no location of its own is placed by its primary system.
func TestALocationGrantReadsTheSystemsAndComponentsPlacedInIt(t *testing.T) {
	t.Parallel()
	f := newLocationGrantFixture(t)

	f.c.do(f.techEast, http.MethodPost, "/systems", map[string]any{"name": "lab-av", "location": "annex"}, http.StatusCreated)
	f.c.do(f.techEast, http.MethodPost, "/components", map[string]any{
		"name": "lab-display", "product": "generic-device", "location": "annex",
	}, http.StatusCreated)
	// A child under a component placed in east is inside the create scope too:
	// the placed row brings its subtree, as a same-tier grant on it would.
	f.c.do(f.techEast, http.MethodPost, "/components", map[string]any{
		"name": "plate", "product": "generic-device", "parent": f.rackID,
	}, http.StatusCreated)

	systems := listNames(t, f.c, f.techEast, "/systems")
	slices.Sort(systems)
	if want := []string{"av", "lab-av"}; !slices.Equal(systems, want) {
		t.Errorf("tech-east lists systems %v, want %v", systems, want)
	}
	components := listNames(t, f.c, f.techEast, "/components")
	slices.Sort(components)
	if want := []string{"amp", "lab-display", "plate", "rack"}; !slices.Equal(components, want) {
		t.Errorf("tech-east lists components %v, want %v", components, want)
	}

	for _, path := range []string{"/systems/av", "/systems/lab-av", "/components/rack", "/components/amp", "/components/lab-display"} {
		f.c.do(f.techEast, http.MethodGet, path, nil, http.StatusOK)
	}
	for _, path := range []string{"/systems/av-west", "/components/rack-west"} {
		f.c.do(f.techEast, http.MethodGet, path, nil, http.StatusNotFound)
	}
}

// TestALocationGrantModifiesNoSystemOrComponent is the half that has not moved
// (#10): every modify action keeps its own tier. The rows are readable now, so
// each refusal is the 403 side of the read-then-action split rather than a 404.
func TestALocationGrantModifiesNoSystemOrComponent(t *testing.T) {
	t.Parallel()
	f := newLocationGrantFixture(t)

	f.c.do(f.techEast, http.MethodPatch, "/systems/av", map[string]any{"label": "Renamed"}, http.StatusForbidden)
	f.c.do(f.techEast, http.MethodPost, "/systems/av:rename", map[string]any{"name": "av-renamed"}, http.StatusForbidden)
	f.c.do(f.techEast, http.MethodPost, "/systems/av:move", map[string]any{"location": "annex"}, http.StatusForbidden)
	f.c.do(f.techEast, http.MethodDelete, "/systems/av", nil, http.StatusForbidden)
	f.c.do(f.techEast, http.MethodPut, "/systems/av/members/"+f.rackID, nil, http.StatusForbidden)
	// A child system is a write under av, which the create scope admits now
	// that av is placed in east, so it is served; editing av itself is not.
	f.c.do(f.techEast, http.MethodPost, "/systems", map[string]any{"name": "sub", "parent": "av"}, http.StatusCreated)

	f.c.do(f.techEast, http.MethodPatch, "/components/rack", map[string]any{"label": "Renamed"}, http.StatusForbidden)
	f.c.do(f.techEast, http.MethodPost, "/components/rack:rename", map[string]any{"name": "rack-renamed"}, http.StatusForbidden)
	f.c.do(f.techEast, http.MethodPost, "/components/rack:move", map[string]any{"location": "annex"}, http.StatusForbidden)
	f.c.do(f.techEast, http.MethodDelete, "/components/rack", nil, http.StatusForbidden)

	// A row the tech created itself is no different: it is placed in east, so
	// it reads, and modifying it still takes a grant on its own tier.
	f.c.do(f.techEast, http.MethodPost, "/systems", map[string]any{"name": "lab-av", "location": "annex"}, http.StatusCreated)
	f.c.do(f.techEast, http.MethodPatch, "/systems/lab-av", map[string]any{"label": "Renamed"}, http.StatusForbidden)

	// The location tier of the same grant, minus the scope root, which is what
	// "under only" means.
	f.c.do(f.techEast, http.MethodPost, "/locations", map[string]any{
		"name": "closet", "location_type": "room", "parent": "annex",
	}, http.StatusCreated)
	f.c.do(f.techEast, http.MethodPatch, "/locations/east", map[string]any{"label": "Renamed root"}, http.StatusForbidden)

	// The owner runs the identical bodies and is served on each.
	f.c.do(f.owner, http.MethodPatch, "/systems/av", map[string]any{"label": "Renamed"}, http.StatusOK)
	f.c.do(f.owner, http.MethodPost, "/systems/av:move", map[string]any{"location": "annex"}, http.StatusOK)
	f.c.do(f.owner, http.MethodPut, "/systems/av/members/"+f.rackID, nil, http.StatusNoContent)
	f.c.do(f.owner, http.MethodPatch, "/components/rack", map[string]any{"label": "Renamed"}, http.StatusOK)
	f.c.do(f.owner, http.MethodPost, "/components/rack:move", map[string]any{"location": "annex"}, http.StatusOK)
}

// TestAComponentCreateNamingASystemStillNeedsTheSystemWrite pins #707 under
// the new reach: the tech reads av and may create a component, but naming av
// inserts a membership, a system write a location grant does not carry. The
// refusal names that authority rather than denying a system the caller reads.
func TestAComponentCreateNamingASystemStillNeedsTheSystemWrite(t *testing.T) {
	t.Parallel()
	f := newLocationGrantFixture(t)

	f.c.do(f.techEast, http.MethodGet, "/systems/av", nil, http.StatusOK)
	status, body := f.c.send(f.techEast, http.MethodPost, "/components", map[string]any{
		"name": "panel", "product": "generic-device", "location": "annex", "system": "av",
	})
	if status != http.StatusForbidden {
		t.Fatalf("create naming a readable system out of the update scope = %d, want 403\nbody: %s", status, body)
	}
	if !strings.Contains(string(body), "system:update") {
		t.Errorf("refusal = %s, want it to name the authority that is missing rather than the row's existence", body)
	}
	if strings.Contains(string(body), "not found") {
		t.Errorf("refusal = %s, want it not to deny the existence of a system the caller just read", body)
	}
	// Nothing was written.
	f.c.do(f.techEast, http.MethodGet, "/components/panel", nil, http.StatusNotFound)
}

// TestTheCrossTierReachIsOnlyASubtreeLocationGrants holds the two negatives:
// a self location grant is a leaf-lock that grows nothing under its node on
// any tier, and a system-kind grant confers no location access, so neither
// gains a root create the subtree location grant now has.
func TestTheCrossTierReachIsOnlyASubtreeLocationGrants(t *testing.T) {
	t.Parallel()
	f := newLocationGrantFixture(t)
	ctx := context.Background()

	annexID := entityID(t, f.c, f.owner, "/locations", "annex")
	self := userWithGrants(t, ctx, f.dsn, "tech-annex-self", []grant{
		{role: "deploy", scopeKind: "location", scopeID: annexID, scopeOp: "self"},
	})
	// The self grant reads annex itself, so the bind resolves and the refusal
	// is the create scope's.
	f.c.do(self, http.MethodGet, "/locations/annex", nil, http.StatusOK)
	f.c.do(self, http.MethodPost, "/systems", map[string]any{"name": "lab-av", "location": "annex"}, http.StatusForbidden)
	f.c.do(self, http.MethodPost, "/components", map[string]any{
		"name": "lab-display", "product": "generic-device", "location": "annex",
	}, http.StatusForbidden)
	if names := listNames(t, f.c, self, "/systems"); len(names) != 0 {
		t.Errorf("a self location grant lists systems %v, want none", names)
	}

	avID := entityID(t, f.c, f.owner, "/systems", "av")
	sys := userWithGrants(t, ctx, f.dsn, "tech-av", []grant{{role: "deploy", scopeKind: "system", scopeID: avID}})
	if names := listNames(t, f.c, sys, "/locations"); len(names) != 0 {
		t.Errorf("a system grant lists locations %v, want none", names)
	}
	f.c.do(sys, http.MethodGet, "/locations/annex", nil, http.StatusNotFound)
	// Its create scope has no location root to place a root system by, so the
	// root is refused before the location is resolved, as it always was.
	f.c.do(sys, http.MethodPost, "/systems", map[string]any{"name": "lab-av", "location": "annex"}, http.StatusForbidden)
}

// TestALocationCreateParentOutsideReadIsNotDisclosed is #1343: a location
// create resolves its parent under location:read before location:create, so a
// parent the caller cannot read answers byte for byte what a parent that
// exists nowhere answers, and a location:create holder cannot probe place
// names outside their read. A parent the caller can read but not create under
// is the truthful 403, and one inside the grant is served.
func TestALocationCreateParentOutsideReadIsNotDisclosed(t *testing.T) {
	t.Parallel()
	f := newLocationGrantFixture(t)

	// west exists (the owner placed it) but sits outside tech-east's read.
	unreadStatus, unreadBody := f.c.send(f.techEast, http.MethodPost, "/locations", map[string]any{
		"name": "probe", "location_type": "building", "parent": "west",
	})
	missingStatus, missingBody := f.c.send(f.techEast, http.MethodPost, "/locations", map[string]any{
		"name": "probe", "location_type": "building", "parent": "nowhere",
	})
	if unreadStatus != http.StatusNotFound || missingStatus != http.StatusNotFound {
		t.Fatalf("unreadable parent = %d, nonexistent parent = %d, want 404 for both\nunreadable: %s\nnonexistent: %s",
			unreadStatus, missingStatus, unreadBody, missingBody)
	}
	if string(unreadBody) != string(missingBody) {
		t.Errorf("unreadable and nonexistent parents answered differently, which discloses the location:\nunreadable:  %s\nnonexistent: %s", unreadBody, missingBody)
	}

	// The batch create runs each request as the single create runs it.
	batch := func(parent string) (int, []byte) {
		return f.c.send(f.techEast, http.MethodPost, "/locations:batchCreate", map[string]any{
			"requests": []map[string]any{{"name": "probe", "location_type": "building", "parent": parent}},
		})
	}
	bUnreadStatus, bUnreadBody := batch("west")
	bMissingStatus, bMissingBody := batch("nowhere")
	if bUnreadStatus != http.StatusNotFound || bMissingStatus != http.StatusNotFound || string(bUnreadBody) != string(bMissingBody) {
		t.Errorf("batch: unreadable parent = %d %s, nonexistent parent = %d %s, want the same 404",
			bUnreadStatus, bUnreadBody, bMissingStatus, bMissingBody)
	}

	// Readable through the viewer floor but outside the create scope: the
	// caller already sees west, so the refusal names the missing authority.
	f.c.do(f.floored, http.MethodPost, "/locations", map[string]any{
		"name": "probe", "location_type": "building", "parent": "west",
	}, http.StatusForbidden)

	// Inside the grant: served.
	f.c.do(f.techEast, http.MethodPost, "/locations", map[string]any{
		"name": "closet", "location_type": "room", "parent": "annex",
	}, http.StatusCreated)
}

// TestALocationGrantDraftsTheRootsItsCreateServes is #3006: the component and
// system :renderLabel drafts admit exactly the roots their creates admit, so a
// create form previews the one root create #1498 gave a location-scoped
// technician and refuses, with the create's own words, every root the create
// refuses. Each body is drafted first and then created by the same caller, so
// the draft never answers about a bucket the create has already written into.
func TestALocationGrantDraftsTheRootsItsCreateServes(t *testing.T) {
	t.Parallel()
	f := newLocationGrantFixture(t)

	cases := []struct {
		name, tok, tier string
		body            map[string]any
		served          bool
	}{
		{"a root system inside the grant", f.techEast, "systems", map[string]any{"name": "lab-av", "location": "annex"}, true},
		{"a root component inside the grant", f.techEast, "components", map[string]any{"name": "lab-display", "product": "generic-device", "location": "annex"}, true},
		{"a root system at the grant's own location", f.techEast, "systems", map[string]any{"name": "east-av", "location": "east"}, true},
		{"a root system placed nowhere", f.techEast, "systems", map[string]any{"name": "loose-av"}, false},
		{"a root component placed nowhere", f.techEast, "components", map[string]any{"name": "loose-display", "product": "generic-device"}, false},
		{"a root system at an unreadable location", f.techEast, "systems", map[string]any{"name": "far-av", "location": "west"}, false},
		{"a root component at an unreadable location", f.techEast, "components", map[string]any{"name": "far-display", "product": "generic-device", "location": "west"}, false},
		{"a root system at a readable location outside the grant", f.floored, "systems", map[string]any{"name": "far-av", "location": "west"}, false},
		{"a root component at a readable location outside the grant", f.floored, "components", map[string]any{"name": "far-display", "product": "generic-device", "location": "west"}, false},
	}
	for _, tc := range cases {
		draftStatus, draftBody := f.c.send(tc.tok, http.MethodPost, "/"+tc.tier+":renderLabel", tc.body)
		createStatus, createBody := f.c.send(tc.tok, http.MethodPost, "/"+tc.tier, tc.body)
		if tc.served {
			if draftStatus != http.StatusOK || createStatus != http.StatusCreated {
				t.Errorf("%s: draft = %d %s, create = %d %s, want the draft served (200) beside the create (201)",
					tc.name, draftStatus, draftBody, createStatus, createBody)
			}
			continue
		}
		if createStatus < 400 {
			t.Fatalf("%s: create = %d, want a refusal: the case no longer tests a refused root", tc.name, createStatus)
		}
		if draftStatus != createStatus || problemDetail(t, draftBody) != problemDetail(t, createBody) {
			t.Errorf("%s: the draft and the create refuse differently:\ndraft:  %d %s\ncreate: %d %s",
				tc.name, draftStatus, draftBody, createStatus, createBody)
		}
	}
}

// TestACheckNameReferenceOutsideReadIsNotDisclosed is #3008: the :checkName
// advisories resolve the parent (and a component's or system's location) they
// are asked about within the caller's read scope on that reference's tier, so
// a reference the caller cannot read gets the byte-identical answer a
// reference to nothing gets, and the advisory is not a probe of which names
// exist outside the caller's read (ADR-1343, ADR-1964). A reference the caller
// can read still gets the availability answer, which stays bucket-wide.
func TestACheckNameReferenceOutsideReadIsNotDisclosed(t *testing.T) {
	t.Parallel()
	f := newLocationGrantFixture(t)

	probes := []struct {
		name, path, field, unreadable string
		missing                       int
	}{
		{"a component parent", "/components:checkName", "parent", "rack-west", http.StatusNotFound},
		{"a component location", "/components:checkName", "location", "west", http.StatusUnprocessableEntity},
		{"a system parent", "/systems:checkName", "parent", "av-west", http.StatusNotFound},
		{"a system location", "/systems:checkName", "location", "west", http.StatusUnprocessableEntity},
		{"a location parent", "/locations:checkName", "parent", "west", http.StatusNotFound},
	}
	for _, p := range probes {
		unreadStatus, unreadBody := f.c.send(f.techEast, http.MethodPost, p.path, map[string]any{"name": "x", p.field: p.unreadable})
		missingStatus, missingBody := f.c.send(f.techEast, http.MethodPost, p.path, map[string]any{"name": "x", p.field: "nowhere"})
		// The status a reference to nothing gets is the one it got before:
		// 404 for a same-tier parent, the placement bind's 422 for a location.
		if missingStatus != p.missing || unreadStatus != p.missing {
			t.Errorf("%s: unreadable = %d, nonexistent = %d, want %d for both\nunreadable:  %s\nnonexistent: %s",
				p.name, unreadStatus, missingStatus, p.missing, unreadBody, missingBody)
			continue
		}
		if problemDetail(t, unreadBody) != problemDetail(t, missingBody) {
			t.Errorf("%s: an unreadable and a nonexistent reference answer differently, which discloses the row:\nunreadable:  %s\nnonexistent: %s",
				p.name, unreadBody, missingBody)
		}
	}

	type advice struct {
		Valid     bool `json:"valid"`
		Available bool `json:"available"`
	}
	check := func(tok, path string, body map[string]any) advice {
		var a advice
		if err := json.Unmarshal(f.c.do(tok, http.MethodPost, path, body, http.StatusOK), &a); err != nil {
			t.Fatalf("decode %s: %v", path, err)
		}
		return a
	}
	// Readable references still get the answer they got before: rack at
	// annex, a free name under rack, av at annex, annex under east, all
	// inside tech-east's read.
	if a := check(f.techEast, "/components:checkName", map[string]any{"name": "rack", "location": "annex"}); !a.Valid || a.Available {
		t.Errorf("rack at annex = %+v, want valid and taken", a)
	}
	if a := check(f.techEast, "/components:checkName", map[string]any{"name": "shelf", "parent": "rack"}); !a.Valid || !a.Available {
		t.Errorf("shelf under rack = %+v, want valid and free", a)
	}
	if a := check(f.techEast, "/systems:checkName", map[string]any{"name": "av", "location": "annex"}); !a.Valid || a.Available {
		t.Errorf("av at annex = %+v, want valid and taken", a)
	}
	if a := check(f.techEast, "/locations:checkName", map[string]any{"name": "annex", "parent": "east"}); !a.Valid || a.Available {
		t.Errorf("annex under east = %+v, want valid and taken", a)
	}
	// Read decides, not the write grant: the viewer floor lets this caller
	// read west, so the advisory answers about west's buckets.
	if a := check(f.floored, "/components:checkName", map[string]any{"name": "rack-west", "location": "west"}); !a.Valid || a.Available {
		t.Errorf("floored: rack-west at west = %+v, want valid and taken", a)
	}
	if a := check(f.floored, "/systems:checkName", map[string]any{"name": "x", "parent": "av-west"}); !a.Valid || !a.Available {
		t.Errorf("floored: x under av-west = %+v, want valid and free", a)
	}
	if a := check(f.floored, "/locations:checkName", map[string]any{"name": "x", "parent": "west"}); !a.Valid || !a.Available {
		t.Errorf("floored: x under west = %+v, want valid and free", a)
	}
}

// TestARenameDryRunAnswersAsTheRenameAndWritesNothing is the console's rename
// check under #3008: the edit form asks :rename with validate_only rather than
// :checkName, because :checkName names a placement and a grant on the renamed
// row alone may not read it (a system grant reads no location, a component
// grant on a child reads none of its ancestors). The dry run resolves the row
// in the rename's own scopes, answers exactly what the rename answers, served
// or refused, and writes nothing: no rename, no audit row.
func TestARenameDryRunAnswersAsTheRenameAndWritesNothing(t *testing.T) {
	t.Parallel()
	f := newLocationGrantFixture(t)
	ctx := context.Background()

	f.c.do(f.owner, http.MethodPost, "/components", map[string]any{
		"name": "shelf", "product": "generic-device", "parent": "rack",
	}, http.StatusCreated)
	f.c.do(f.owner, http.MethodPost, "/components", map[string]any{
		"name": "bracket", "product": "generic-device", "parent": "rack",
	}, http.StatusCreated)
	f.c.do(f.owner, http.MethodPost, "/systems", map[string]any{"name": "av-2", "location": "annex"}, http.StatusCreated)
	avID := entityID(t, f.c, f.owner, "/systems", "av")
	shelfID := entityID(t, f.c, f.owner, "/components", "shelf")
	onAV := userWithGrants(t, ctx, f.dsn, "deploy-on-av", []grant{{role: "deploy", scopeKind: "system", scopeID: avID}})
	onShelf := userWithGrants(t, ctx, f.dsn, "deploy-on-shelf", []grant{{role: "deploy", scopeKind: "component", scopeID: shelfID}})

	// Neither caller can read the placement its own row sits by, so neither
	// could ask :checkName about its row's bucket.
	f.c.do(onAV, http.MethodGet, "/locations/annex", nil, http.StatusNotFound)
	f.c.do(onShelf, http.MethodGet, "/components/rack", nil, http.StatusNotFound)

	renames := func() int {
		t.Helper()
		conn, err := pgx.Connect(ctx, f.dsn)
		if err != nil {
			t.Fatalf("connect: %v", err)
		}
		defer conn.Close(ctx)
		var n int
		if err := conn.QueryRow(ctx, `select count(*) from audit_log where verb = 'rename'`).Scan(&n); err != nil {
			t.Fatalf("count rename audit rows: %v", err)
		}
		return n
	}
	before := renames()

	cases := []struct {
		name, tok, path, to string
		want                int
	}{
		{"a system grant renames its own system", onAV, "/systems/av:rename", "av-renamed", http.StatusOK},
		{"a system grant renames onto a taken name", onAV, "/systems/av:rename", "av-2", http.StatusConflict},
		{"a child component grant renames its own component", onShelf, "/components/shelf:rename", "shelf-renamed", http.StatusOK},
		{"a child component grant renames onto a taken name", onShelf, "/components/shelf:rename", "bracket", http.StatusConflict},
		{"an illegal name", onShelf, "/components/shelf:rename", "Bad Name", http.StatusUnprocessableEntity},
	}
	for _, tc := range cases {
		dryStatus, dryBody := f.c.send(tc.tok, http.MethodPost, tc.path, map[string]any{"name": tc.to, "validate_only": true})
		if dryStatus != tc.want {
			t.Errorf("%s: dry run = %d %s, want %d", tc.name, dryStatus, dryBody, tc.want)
		}
		if tc.want != http.StatusOK {
			// A refused dry run and a refused rename are the same answer.
			realStatus, realBody := f.c.send(tc.tok, http.MethodPost, tc.path, map[string]any{"name": tc.to})
			if realStatus != dryStatus || problemDetail(t, realBody) != problemDetail(t, dryBody) {
				t.Errorf("%s: dry run = %d %s, rename = %d %s, want the same refusal", tc.name, dryStatus, dryBody, realStatus, realBody)
			}
			continue
		}
		var row struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(dryBody, &row); err != nil || row.Name != tc.to {
			t.Errorf("%s: dry run answered %s, want the row as renamed to %q", tc.name, dryBody, tc.to)
		}
	}

	// Nothing was written: both rows keep their names and no rename was audited.
	f.c.do(f.owner, http.MethodGet, "/systems/av", nil, http.StatusOK)
	f.c.do(f.owner, http.MethodGet, "/components/shelf", nil, http.StatusOK)
	f.c.do(f.owner, http.MethodGet, "/systems/av-renamed", nil, http.StatusNotFound)
	f.c.do(f.owner, http.MethodGet, "/components/shelf-renamed", nil, http.StatusNotFound)
	if after := renames(); after != before {
		t.Errorf("rename audit rows = %d after the dry runs, want %d: a dry run wrote one", after, before)
	}

	// The real rename it previewed is then served.
	f.c.do(onAV, http.MethodPost, "/systems/av:rename", map[string]any{"name": "av-renamed"}, http.StatusOK)
	f.c.do(onShelf, http.MethodPost, "/components/shelf:rename", map[string]any{"name": "shelf-renamed"}, http.StatusOK)

	// A location and a user group take the same dry run.
	f.c.do(f.owner, http.MethodPost, "/locations/annex:rename", map[string]any{"name": "annex-2", "validate_only": true}, http.StatusOK)
	f.c.do(f.owner, http.MethodGet, "/locations/annex", nil, http.StatusOK)
	f.c.do(f.owner, http.MethodPost, "/user-groups", map[string]any{"name": "night-shift"}, http.StatusCreated)
	f.c.do(f.owner, http.MethodPost, "/user-groups/night-shift:rename", map[string]any{"name": "late-shift", "validate_only": true}, http.StatusOK)
	f.c.do(f.owner, http.MethodGet, "/user-groups/night-shift", nil, http.StatusOK)
}
