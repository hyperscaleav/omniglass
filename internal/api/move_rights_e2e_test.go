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

// moveRights is a fleet for the rule that moving something needs the rights
// you would have over it in its new place (#4446), driven with the shipped
// roles. Two campuses, here and there, each hold a building; every system and
// component starts with no location unless its name says otherwise.
type moveRights struct {
	c     *apiClient
	ctx   context.Context
	dsn   string
	owner string
	ids   map[string]string
}

func newMoveRights(t *testing.T) *moveRights {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	dsn, ctx := seededDSN(t), context.Background()
	insertRole(t, ctx, dsn, "place-mover", []string{"location:read,create,move"})
	insertRole(t, ctx, dsn, "place-mover-and-more", []string{"location:read,create,move", "component:read"})
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	t.Cleanup(gw.Close)
	srv := httptest.NewServer(api.NewHandler(gw))
	t.Cleanup(srv.Close)
	r := &moveRights{c: &apiClient{t: t, ctx: ctx, base: srv.URL}, ctx: ctx, dsn: dsn, ids: map[string]string{},
		owner: userWithGrants(t, ctx, dsn, "owner-all", []grant{{role: "owner", scopeKind: "all"}})}
	r.location("here", "campus", "")
	r.location("there", "campus", "")
	r.location("here-b", "building", "here")
	r.location("there-b", "building", "there")
	return r
}

func (r *moveRights) make(path, name string, body map[string]any) {
	r.c.t.Helper()
	for k, v := range body {
		if v == "" {
			delete(body, k)
		}
	}
	body["name"] = name
	r.ids[name] = createdID(r.c.t, r.c.do(r.owner, http.MethodPost, path, body, http.StatusCreated))
}

func (r *moveRights) location(name, kind, parent string) {
	r.c.t.Helper()
	r.make("/locations", name, map[string]any{"location_type": kind, "parent": parent})
}

func (r *moveRights) system(name, location, parent string) {
	r.c.t.Helper()
	r.make("/systems", name, map[string]any{"location": location, "parent": parent})
}

func (r *moveRights) component(name, location, parent, system string) {
	r.c.t.Helper()
	r.make("/components", name, map[string]any{"product": "generic-device", "location": location, "parent": parent, "system": system})
}

// at is one grant of a shipped role: at a location, a system or a component
// of the fleet.
func (r *moveRights) at(role, kind, name string) grant {
	return grant{role: role, scopeKind: kind, scopeID: r.ids[name]}
}

func (r *moveRights) user(name string, grants ...grant) string {
	r.c.t.Helper()
	return userWithGrants(r.c.t, r.ctx, r.dsn, name, grants)
}

// refused sends a write and checks the 403 says why, names nothing of the
// fleet, and left row as it was.
func (r *moveRights) refused(tok, method, path string, body any, row string) {
	r.c.t.Helper()
	r.refusedSaying("rights you do not hold", tok, method, path, body, row)
}

// refusedSaying is refused for a refusal with other words.
func (r *moveRights) refusedSaying(words, tok, method, path string, body any, row string) {
	r.c.t.Helper()
	before := r.placeOf(row)
	code, out := r.c.send(tok, method, path, body)
	if code != http.StatusForbidden {
		r.c.t.Errorf("%s %s: %d %s, want 403", method, path, code, out)
		return
	}
	var said struct {
		Detail string `json:"detail"`
	}
	if err := json.Unmarshal(out, &said); err != nil {
		r.c.t.Fatal(err)
	}
	if !strings.Contains(said.Detail, words) {
		r.c.t.Errorf("%s %s: the refusal says %q", method, path, said.Detail)
	}
	for name, id := range r.ids {
		if strings.Contains(said.Detail, id) || strings.Contains(said.Detail, `"`+name+`"`) {
			r.c.t.Errorf("%s %s: the refusal names %s: %q", method, path, name, said.Detail)
		}
	}
	if after := r.placeOf(row); after != before {
		r.c.t.Errorf("%s %s: a refused move changed %s: %s, was %s", method, path, row, after, before)
	}
}

// seen reports whether tok can open path.
func (r *moveRights) seen(tok, path string) bool {
	r.c.t.Helper()
	code, _ := r.c.send(tok, http.MethodGet, path, nil)
	return code == http.StatusOK
}

// placeOf is where a system, component or location sits, and for a component
// the system it is in first.
func (r *moveRights) placeOf(path string) string {
	r.c.t.Helper()
	var row map[string]any
	if err := json.Unmarshal(r.c.do(r.owner, http.MethodGet, path, nil, http.StatusOK), &row); err != nil {
		r.c.t.Fatal(err)
	}
	parent, _ := row["parent_id"].(string)
	location, _ := row["location_id"].(string)
	out := parent + " " + location
	if strings.HasPrefix(path, "/components/") {
		out += " " + string(r.c.do(r.owner, http.MethodGet, path+"/memberships", nil, http.StatusOK))
	}
	return out
}

func to(field, name string) map[string]any { return map[string]any{field: name} }

func TestMovingASystemNeedsTheRightsHeldInItsNewPlace(t *testing.T) {
	t.Parallel()
	r := newMoveRights(t)
	r.system("room", "", "")
	r.system("suite", "", "")
	under := r.user("under", r.at("deploy", "system", "room"), r.at("admin", "system", "suite"))
	r.refused(under, http.MethodPost, "/systems/room:move", to("parent", "suite"), "/systems/room")
	r.c.do(under, http.MethodDelete, "/systems/room", nil, http.StatusForbidden)

	// To a location: what counts is what comes along, here a component with no
	// location of its own in a system inside the one that moves.
	r.system("wing", "", "")
	r.system("closet", "", "wing")
	r.component("amp", "", "", "closet")
	for _, role := range []string{"viewer", "deploy", "operator", "admin"} {
		tok := r.user("to-"+role, r.at("deploy", "system", "wing"), r.at(role, "location", "there"))
		r.refused(tok, http.MethodPost, "/systems/wing:move", to("location", "there-b"), "/systems/wing")
		r.c.do(tok, http.MethodGet, "/components/amp", nil, http.StatusNotFound)
	}
}

func TestMovingAComponentNeedsTheRightsHeldInItsNewPlace(t *testing.T) {
	t.Parallel()
	r := newMoveRights(t)
	r.component("amp", "", "", "")
	r.component("card", "", "amp", "")
	r.component("rack", "", "", "")
	place := r.user("place", r.at("deploy", "component", "amp"), r.at("operator", "location", "there"))
	r.refused(place, http.MethodPost, "/components/amp:move", to("location", "there-b"), "/components/amp")
	under := r.user("under", r.at("deploy", "component", "amp"), r.at("admin", "component", "rack"))
	r.refused(under, http.MethodPost, "/components/amp:move", to("parent", "rack"), "/components/amp")
}

func TestMovingALocationNeedsTheRightsHeldInItsNewPlace(t *testing.T) {
	t.Parallel()
	r := newMoveRights(t)
	tok := r.user("mover", r.at("deploy", "location", "here-b"), r.at("admin", "location", "there"))
	r.refused(tok, http.MethodPost, "/locations/here-b:move", to("parent", "there"), "/locations/here-b")
	// The same rights over the location itself at both ends, and one more over
	// a component that comes along.
	r.system("room", "here-b", "")
	r.component("amp", "", "", "room")
	more := r.user("more", r.at("place-mover", "location", "here-b"), r.at("place-mover-and-more", "location", "there"))
	r.refused(more, http.MethodPost, "/locations/here-b:move", to("parent", "there"), "/locations/here-b")
}

func TestChangingWhereAComponentsSystemPutsItNeedsTheRightsHeldThere(t *testing.T) {
	t.Parallel()
	r := newMoveRights(t)
	r.system("loose", "", "")
	r.system("room", "there-b", "")
	r.c.do(r.owner, http.MethodPatch, "/systems/room/slots/display", map[string]any{"label": "Display"}, http.StatusOK)
	joins := func(user, component string) string {
		return r.user(user, r.at("deploy", "component", component), r.at("deploy", "system", "loose"), r.at("deploy", "system", "room"),
			r.at("operator", "location", "there"))
	}

	// Its first system.
	r.component("first", "", "", "")
	r.refused(joins("adder", "first"), http.MethodPut, "/systems/room/members/first", nil, "/components/first")
	// Its first system, by filling a slot.
	r.component("filler", "", "", "")
	r.refused(joins("filler-user", "filler"), http.MethodPut, "/systems/room/slots/display/assignments/filler", nil, "/components/filler")
	// A component made inside it.
	r.refused(joins("maker", "first"), http.MethodPost, "/components", map[string]any{"name": "made", "product": "generic-device", "parent": "first", "system": "room"}, "/components/first")
	if r.seen(r.owner, "/components/made") {
		t.Error("a refused create left its component")
	}
}

// Every system a component is in counts already, so which of them is its primary
// gives nobody anything (ADR-4464).
func TestChangingAPrimaryGivesNoRight(t *testing.T) {
	t.Parallel()
	r := newMoveRights(t)
	r.system("loose", "", "")
	r.system("room", "there-b", "")
	shared := func(name string) {
		t.Helper()
		r.component(name, "", "", "loose")
		r.c.do(r.owner, http.MethodPut, "/systems/room/members/"+name, nil, http.StatusNoContent)
	}
	both := r.user("both", r.at("deploy", "system", "loose"), r.at("deploy", "system", "room"), r.at("operator", "location", "there"))
	issue := func(name string) {
		t.Helper()
		r.c.do(both, http.MethodPost, "/components/"+name+"/commands:issue", map[string]any{"command_type": "reboot"}, http.StatusOK)
	}
	shared("switched")
	issue("switched")
	r.c.do(both, http.MethodPost, "/systems/room/members/switched:setPrimary", nil, http.StatusNoContent)
	issue("switched")
	// Taken out of its primary system, the one it is left in becomes it.
	shared("left")
	issue("left")
	r.c.do(both, http.MethodDelete, "/systems/loose/members/left", nil, http.StatusNoContent)
	issue("left")
}

// A move that adds no right is as it was: within one grant, between grants of
// one role, for a grant over everything, and one that only takes rights away.
func TestAMoveThatAddsNoRightIsAllowed(t *testing.T) {
	t.Parallel()
	r := newMoveRights(t)
	move := func(tok, path, field, name string) {
		t.Helper()
		r.c.do(tok, http.MethodPost, path+":move", to(field, name), http.StatusOK)
	}
	r.location("here-c", "building", "here")
	r.location("floor", "floor", "here-b")
	r.system("room", "floor", "")
	r.component("amp", "", "", "room")
	r.component("rack", "", "", "")
	r.system("suite", "here-c", "")

	// One grant covers both ends.
	tech := r.user("tech", grant{role: "deploy", scopeKind: "location", scopeID: r.ids["here"], scopeOp: "subtree_excl_root"}, r.at("deploy", "system", "room"))
	move(tech, "/locations/floor", "parent", "here-c")
	move(tech, "/systems/room", "location", "here-b")
	// The same role at both ends.
	both := r.user("both", r.at("deploy", "system", "room"), r.at("deploy", "system", "suite"), r.at("deploy", "location", "here"))
	move(both, "/systems/room", "parent", "suite")
	// More rights at the end it leaves.
	down := r.user("down", r.at("admin", "component", "amp"), r.at("admin", "component", "rack"), r.at("admin", "system", "room"), r.at("viewer", "location", "there"))
	move(down, "/components/amp", "location", "there-b")
	move(down, "/components/amp", "parent", "rack")
	// A role over everything.
	all := r.user("everywhere", grant{role: "deploy", scopeKind: "all"})
	move(all, "/systems/room", "location", "there-b")
	move(all, "/components/amp", "parent", "")
	move(all, "/locations/floor", "parent", "there-b")
}

// The create form's preview answers as the create does, and a batch as one
// create, naming the row.
func TestADraftAndABatchAnswerAsTheCreateDoesOnJoiningASystem(t *testing.T) {
	t.Parallel()
	r := newMoveRights(t)
	r.system("suite", "here-b", "")
	r.component("rack", "there-b", "", "")
	tok := r.user("maker", r.at("deploy", "location", "there"), r.at("admin", "system", "suite"))
	even := r.user("even", r.at("deploy", "location", "there"), r.at("deploy", "system", "suite"))
	for _, body := range []map[string]any{
		{"name": "joins", "product": "generic-device", "location": "there-b", "system": "suite"},
		{"name": "joins", "product": "generic-device", "parent": "rack", "system": "suite"},
	} {
		draft, said := r.c.send(tok, http.MethodPost, "/components:renderLabel", body)
		create, why := r.c.send(tok, http.MethodPost, "/components", body)
		if create != http.StatusForbidden || draft != create || problemDetail(t, said) != problemDetail(t, why) {
			t.Errorf("%v: the draft answers %d %s, the create %d %s, want the same 403", body, draft, said, create, why)
		}
		r.c.do(even, http.MethodPost, "/components:renderLabel", body, http.StatusOK)
	}
	alone := map[string]any{"name": "alone", "product": "generic-device", "location": "there-b"}
	joins := map[string]any{"name": "joins", "product": "generic-device", "location": "there-b", "system": "suite"}
	code, out := r.c.send(tok, http.MethodPost, "/components:batchCreate", map[string]any{"requests": []any{alone, joins}})
	if code != http.StatusForbidden || !strings.Contains(string(out), "rights you do not hold") || !strings.Contains(string(out), "requests[1]") {
		t.Errorf("batch: %d %s, want the 403 of the second row", code, out)
	}
	if r.seen(r.owner, "/components/alone") {
		t.Error("a refused batch made its first row")
	}
	r.c.do(even, http.MethodPost, "/components:batchCreate", map[string]any{"requests": []any{alone, joins}}, http.StatusCreated)
}

// Joining a system is a change of access whether or not the component has a
// location of its own (ADR-4464).
func TestJoiningASystemGivesNobodyARight(t *testing.T) {
	t.Parallel()
	r := newMoveRights(t)
	r.system("suite", "here-b", "")
	r.c.do(r.owner, http.MethodPatch, "/systems/suite/slots/display", map[string]any{"label": "Display"}, http.StatusOK)
	r.component("amp", "there-b", "", "")
	// Deploy on the component and admin on the system: in it, they could delete it.
	joiner := r.user("joiner", r.at("deploy", "component", "amp"), r.at("admin", "system", "suite"))
	r.refused(joiner, http.MethodPut, "/systems/suite/members/amp", nil, "/components/amp")
	r.refused(joiner, http.MethodPut, "/systems/suite/slots/display/assignments/amp", nil, "/components/amp")
	// The same through a role on the system's location.
	near := r.user("near", r.at("deploy", "component", "amp"), r.at("admin", "location", "here"))
	r.refused(near, http.MethodPut, "/systems/suite/members/amp", nil, "/components/amp")
	r.c.do(near, http.MethodDelete, "/components/amp", nil, http.StatusForbidden)
	// The same role at both ends gains nothing.
	same := r.user("same", r.at("deploy", "component", "amp"), r.at("deploy", "system", "suite"))
	r.c.do(same, http.MethodPut, "/systems/suite/members/amp", nil, http.StatusNoContent)
}
