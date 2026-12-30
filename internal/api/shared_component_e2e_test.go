package api_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"
)

// A component in two systems belongs to the people who work on either (ADR-4464).
// The fleet: amp stands at there-b and is in mine, at here-b, and theirs, at
// there-b.
func newSharedComponent(t *testing.T) *moveRights {
	t.Helper()
	r := newMoveRights(t)
	r.system("mine", "here-b", "")
	r.system("theirs", "there-b", "")
	r.component("amp", "there-b", "", "mine")
	r.c.do(r.owner, http.MethodPut, "/systems/theirs/members/amp", nil, http.StatusNoContent)
	return r
}

// What the refusals say: of the one component asked for, and of one that would
// move along with something else.
const (
	noDeleteWords   = "this component is in more than one system, and you do not have the right to delete it"
	noMoveWords     = "this component is in more than one system, and you do not have the right to move it"
	comesAlongWords = "a component that would move too is in more than one system"
)

// Someone with every right on one of the two systems works on the component and
// takes it out of their own. They may not delete or move it, by any road, and
// the refusal names neither system.
func TestASharedComponentIsDeletedAndMovedByWhoeverMayOnAllItsSystems(t *testing.T) {
	t.Parallel()
	r := newSharedComponent(t)
	for name, tok := range map[string]string{
		"on the system":      r.user("on-system", r.at("admin", "system", "mine")),
		"on its location":    r.user("on-location", r.at("admin", "location", "here")),
		"on the component":   r.user("on-component", r.at("admin", "component", "amp")),
		"on where it stands": r.user("on-place", r.at("admin", "location", "there")),
	} {
		r.c.do(tok, http.MethodPatch, "/components/amp", map[string]any{"label": "Changed " + name}, http.StatusOK)
		r.c.do(tok, http.MethodPost, "/components/amp/commands:issue", map[string]any{"command_type": "reboot"}, http.StatusOK)
		r.refusedSaying(noDeleteWords, tok, http.MethodDelete, "/components/amp", nil, "/components/amp")
		r.refusedSaying(noDeleteWords, tok, http.MethodGet, "/components/amp:previewDelete", nil, "/components/amp")
		r.refusedSaying(noMoveWords, tok, http.MethodPost, "/components/amp:move", to("location", ""), "/components/amp")
		if got := r.actions(tok, "/components", "amp"); slices.Contains(got, "delete") || !slices.Contains(got, "update") {
			t.Errorf("%s: the console offers %v, want update and no delete", name, got)
		}
	}
	mine := r.user("mine-admin", r.at("admin", "system", "mine"))
	if r.seen(mine, "/systems/theirs") {
		t.Fatal("a role on one of its systems opens the other")
	}
	both := r.user("both", r.at("admin", "system", "mine"), r.at("admin", "system", "theirs"))
	if got := r.actions(both, "/components", "amp"); !slices.Contains(got, "delete") {
		t.Errorf("held on both, the console offers %v, want delete", got)
	}

	// Out of their own system, and then it is no longer theirs.
	r.c.do(mine, http.MethodDelete, "/systems/mine/members/amp", nil, http.StatusNoContent)
	if r.seen(mine, "/components/amp") {
		t.Error("they still open a component they took out of their system")
	}
	// In one system, it is deleted by whoever may there.
	r.c.do(r.user("theirs-admin", r.at("admin", "system", "theirs")), http.MethodDelete, "/components/amp", nil, http.StatusNoContent)
}

func TestSomeoneWithTheRightOnBothSystemsDeletesASharedComponent(t *testing.T) {
	t.Parallel()
	r := newSharedComponent(t)
	both := r.user("both", r.at("admin", "system", "mine"), r.at("admin", "location", "there"))
	r.c.do(both, http.MethodPost, "/components/amp:move", to("location", "there"), http.StatusOK)
	r.c.do(both, http.MethodDelete, "/components/amp", nil, http.StatusNoContent)
}

// A component with no location of its own sits where its primary system does, or
// where the component it is inside does. What moves those moves it.
func TestASharedComponentIsNotMovedAlongEither(t *testing.T) {
	t.Parallel()
	r := newMoveRights(t)
	r.location("floor", "floor", "here-b")
	r.system("mine", "floor", "")
	r.system("theirs", "there-b", "")
	r.component("amp", "", "", "mine")
	r.component("rack", "floor", "", "mine")
	r.component("card", "", "rack", "mine")
	for _, c := range []string{"amp", "card"} {
		r.c.do(r.owner, http.MethodPut, "/systems/theirs/members/"+c, nil, http.StatusNoContent)
	}
	tok := r.user("here-admin", r.at("admin", "location", "here"))
	r.refusedSaying(comesAlongWords, tok, http.MethodPost, "/systems/mine:move", to("location", "here-b"), "/systems/mine")
	r.refusedSaying(comesAlongWords, tok, http.MethodPost, "/locations/floor:move", to("parent", "here"), "/locations/floor")
	r.refusedSaying(comesAlongWords, tok, http.MethodPost, "/components/rack:move", to("location", "here-b"), "/components/rack")
	// Another primary moves it too.
	switcher := r.user("switcher", r.at("admin", "component", "amp"), r.at("admin", "system", "mine"))
	r.refusedSaying(noMoveWords, switcher, http.MethodPost, "/systems/mine/members/amp:setPrimary", nil, "/components/amp")

	// Deleting the system only ends what it was to the component.
	r.c.do(tok, http.MethodDelete, "/systems/mine", nil, http.StatusNoContent)
	if !r.seen(r.owner, "/components/amp") {
		t.Error("deleting a system deleted a component other people use")
	}
}

// Who works on something follows where it is, and a move takes the right at both
// ends.
func TestAMoveChangesWhoWorksOnAComponent(t *testing.T) {
	t.Parallel()
	r := newMoveRights(t)
	r.component("amp", "here-b", "", "")
	r.system("room", "here-b", "")
	here, there := r.user("here-tech", r.at("deploy", "location", "here")), r.user("there-tech", r.at("deploy", "location", "there"))
	label := map[string]any{"label": "Changed"}
	for _, row := range []string{"/components/amp", "/systems/room"} {
		r.c.do(here, http.MethodPatch, row, label, http.StatusOK)
		r.c.do(there, http.MethodPatch, row, label, http.StatusNotFound)
		// Reading the far end is not enough.
		wide := r.user("reads-"+row[1:4], r.at("deploy", "location", "here"), r.at("viewer", "location", "there"))
		r.refusedSaying("at both ends", wide, http.MethodPost, row+":move", to("location", "there-b"), row)
		both := r.user("both-"+row[1:4], r.at("deploy", "location", "here"), r.at("deploy", "location", "there"))
		r.c.do(both, http.MethodPost, row+":move", to("location", "there-b"), http.StatusOK)
		r.c.do(here, http.MethodPatch, row, label, http.StatusNotFound)
		r.c.do(there, http.MethodPatch, row, label, http.StatusOK)
	}
}

// actions is what the console offers tok on one row of a list.
func (r *moveRights) actions(tok, path, name string) []string {
	r.c.t.Helper()
	var env map[string]json.RawMessage
	if err := json.Unmarshal(r.c.do(tok, http.MethodGet, path, nil, http.StatusOK), &env); err != nil {
		r.c.t.Fatal(err)
	}
	for _, raw := range env {
		var rows []struct {
			Name    string   `json:"name"`
			Actions []string `json:"actions"`
		}
		if json.Unmarshal(raw, &rows) != nil {
			continue
		}
		for _, row := range rows {
			if row.Name == name {
				return row.Actions
			}
		}
	}
	r.c.t.Errorf("%s does not list %s", path, name)
	return nil
}
