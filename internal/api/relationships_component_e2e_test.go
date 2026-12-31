package api_test

import (
	"net/http"
	"slices"
	"strings"
	"testing"
)

// Someone with rights on both ends makes a manages relationship, whichever kind
// the downstream is, and either side ends it (#3889; link_rights_e2e_test.go has
// each right in turn). The fixture is a service (ucc-cloud), two
// rooms and a panel; each refusal is checked to make nothing and to name
// nothing the caller cannot read.

// Rights on the service make a relationship to nothing outside the caller's read:
// that is a 404 that reads the same as one that does not exist. With rights on
// the downstream too, it is made.
func TestManagingNeedsReadOfTheDownstream(t *testing.T) {
	t.Parallel()
	f := newRelationshipE2E(t)
	service := grant{role: "operator", scopeKind: "component", scopeID: f.ids["ucc-cloud"]}
	serviceOnly := f.user("service-only", service)
	both := f.user("both-sides", service, grant{role: "operator", scopeKind: "component", scopeID: f.ids["panel-1"]}, grant{role: "room-editor", scopeKind: "system", scopeID: f.ids["room-a"]})
	for _, c := range []struct {
		name string
		body func(service, value, downstream string) map[string]any
		real string
	}{{"a system", manageSystemBody, "room-a"}, {"a component", manageComponentBody, "panel-1"}} {
		st, raw := f.c.send(serviceOnly, http.MethodPost, "/relationships", c.body("ucc-cloud", "X-1", c.real))
		stNone, rawNone := f.c.send(serviceOnly, http.MethodPost, "/relationships", c.body("ucc-cloud", "X-1", "no-such-thing"))
		if st != http.StatusNotFound || stNone != http.StatusNotFound || string(raw) != string(rawNone) {
			t.Errorf("%s outside read = %d %s, one that does not exist = %d %s; want the same 404", c.name, st, raw, stNone, rawNone)
		}
		if l := f.relationships(f.owner, "/components/ucc-cloud/relationships"); len(l.Relationships) != 0 {
			t.Fatalf("after every refusal the service has %+v, want none", l)
		}
		var made relationshipWire
		mustJSON(t, f.c.do(both, http.MethodPost, "/relationships", c.body("ucc-cloud", "X-1", c.real), http.StatusCreated), &made)
		f.c.do(both, http.MethodDelete, "/relationships/"+made.ID, nil, http.StatusNoContent)
	}
}

// Rights on the managed component alone make none, and update there ends one: a 404
// or a 403 on making it, by what the caller can read, and an end either way.
func TestManagingNeedsRightsOnTheService(t *testing.T) {
	t.Parallel()
	f := newRelationshipE2E(t)
	panel := grant{role: "component-editor", scopeKind: "component", scopeID: f.ids["panel-1"]}
	panelOnly := f.user("panel-only", panel)
	panelReader := f.user("panel-reads-all", panel, grant{role: "viewer", scopeKind: "all"})
	st, raw := f.c.send(panelOnly, http.MethodPost, "/relationships", manageComponentBody("ucc-cloud", "D-1", "panel-1"))
	stNone, rawNone := f.c.send(panelOnly, http.MethodPost, "/relationships", manageComponentBody("no-such-service", "D-1", "panel-1"))
	if st != http.StatusNotFound || stNone != http.StatusNotFound || string(raw) != string(rawNone) {
		t.Errorf("a service outside read = %d %s, one that does not exist = %d %s; want the same 404", st, raw, stNone, rawNone)
	}
	if st, raw := f.c.send(panelReader, http.MethodPost, "/relationships", manageComponentBody("ucc-cloud", "D-1", "panel-1")); st != http.StatusForbidden || !strings.Contains(string(raw), "you need component:update and command:issue on ucc-cloud, and command:issue on panel-1. ") {
		t.Errorf("a service readable, not writable = %d %s, want 403 naming what is missing on each", st, raw)
	}
	if l := f.relationships(f.owner, "/components/panel-1/relationships"); len(l.Relationships) != 0 {
		t.Fatalf("after every refusal the panel has %+v, want none", l)
	}
	serviceEditor := f.user("service-editor", grant{role: "viewer", scopeKind: "all"}, grant{role: "component-editor", scopeKind: "component", scopeID: f.ids["ucc-cloud"], scopeOp: "self"})
	stranger := f.user("room-editor-only", grant{role: "viewer", scopeKind: "all"}, grant{role: "room-editor", scopeKind: "system", scopeID: f.ids["room-a"]})
	for _, tok := range []string{panelOnly, panelReader, serviceEditor} {
		var made relationshipWire
		mustJSON(t, f.c.do(f.owner, http.MethodPost, "/relationships", manageComponentBody("ucc-cloud", "D-1", "panel-1"), http.StatusCreated), &made)
		if st, raw := f.c.send(stranger, http.MethodDelete, "/relationships/"+made.ID, nil); st != http.StatusForbidden || !strings.Contains(string(raw), "one of its ends") {
			t.Errorf("ending one with update on neither end = %d %s, want 403 saying either is enough", st, raw)
		}
		f.c.do(tok, http.MethodDelete, "/relationships/"+made.ID, nil, http.StatusNoContent)
	}
}

// A component's list reads from both ends: the service lists what it
// manages, the panel what manages it. A relationship whose other end the
// caller cannot read is listed with that end's name alone (ADR-4472). One neither end
// of which the caller may update is not there for it to end.
func TestAComponentsRelationshipsNameAnEndTheCallerCannotRead(t *testing.T) {
	t.Parallel()
	f := newRelationshipE2E(t)
	var room, panel relationshipWire
	mustJSON(t, f.c.do(f.owner, http.MethodPost, "/relationships", manageSystemBody("ucc-cloud", "R-A", "room-a"), http.StatusCreated), &room)
	f.c.do(f.owner, http.MethodPost, "/relationships", manageSystemBody("ucc-cloud", "R-B", "room-b"), http.StatusCreated)
	mustJSON(t, f.c.do(f.owner, http.MethodPost, "/relationships", manageComponentBody("ucc-cloud", "D-1", "panel-1"), http.StatusCreated), &panel)
	if l := f.relationships(f.owner, "/components/ucc-cloud/relationships"); len(l.Relationships) != 3 {
		t.Fatalf("the service's list = %+v, want its three", l)
	}
	if l := f.relationships(f.owner, "/components/panel-1/relationships"); len(l.Relationships) != 1 || l.Relationships[0].ID != panel.ID || l.Relationships[0].Upstream != "ucc-cloud" {
		t.Fatalf("the panel's list = %+v, want it managed by ucc-cloud", l)
	}
	narrow := f.user("narrow-reader",
		grant{role: "component-editor", scopeKind: "component", scopeID: f.ids["ucc-cloud"]},
		grant{role: "room-editor", scopeKind: "system", scopeID: f.ids["room-a"]})
	raw := string(f.c.do(narrow, http.MethodGet, "/components/ucc-cloud/relationships", nil, http.StatusOK))
	l := f.relationships(narrow, "/components/ucc-cloud/relationships")
	opened := []string{}
	for _, r := range l.Relationships {
		if r.DownstreamID != "" {
			opened = append(opened, r.Downstream)
		}
	}
	if len(l.Relationships) != 3 || !slices.Equal(opened, []string{"room-a"}) || strings.Contains(raw, f.ids["room-b"]) || strings.Contains(raw, f.ids["panel-1"]) {
		t.Fatalf("the service's list to a reader of room-a = %s, want all three, room-a alone with an id", raw)
	}
	if st, raw := f.c.send(narrow, http.MethodGet, "/components/panel-1/relationships", nil); st != http.StatusNotFound {
		t.Errorf("the panel's list to a caller who cannot read it = %d %s, want 404", st, raw)
	}
	roomOnly := f.user("room-reader", grant{role: "room-editor", scopeKind: "system", scopeID: f.ids["room-b"]})
	st, raw404 := f.c.send(roomOnly, http.MethodDelete, "/relationships/"+panel.ID, nil)
	stNone, rawNone := f.c.send(roomOnly, http.MethodDelete, "/relationships/"+f.ids["panel-1"], nil)
	if st != http.StatusNotFound || stNone != st || string(raw404) != string(rawNone) {
		t.Errorf("ending a relationship it can read neither end of = %d %s, one that does not exist = %d %s; want the same 404", st, raw404, stNone, rawNone)
	}
	f.c.do(narrow, http.MethodDelete, "/relationships/"+room.ID, nil, http.StatusNoContent)
	if got := f.relationshipAudits(room.ID); len(got) != 2 || !strings.HasPrefix(got[1], "end:narrow-reader:") {
		t.Errorf("audit rows after the end = %v, want the create and one end naming who ended it", got)
	}
}

// A component read alone, with every other end out of read, lists each
// relationship and says of the other end its name and label alone: no id, and
// not the record the other end holds it by (ADR-4472).
func TestAComponentReadAloneNamesWhatItCannotRead(t *testing.T) {
	t.Parallel()
	f := newRelationshipE2E(t)
	f.component("monitor", f.display)
	monitorID := entityID(t, f.c, f.owner, "/components", "monitor")
	f.c.do(f.owner, http.MethodPost, "/relationships", manageComponentBody("ucc-cloud", "D-1", "panel-1"), http.StatusCreated)
	f.c.do(f.owner, http.MethodPost, "/relationships", manageComponentBody("monitor", "M-1", "ucc-cloud"), http.StatusCreated)
	f.c.do(f.owner, http.MethodPost, "/relationships", manageSystemBody("ucc-cloud", "R-A", "room-a"), http.StatusCreated)
	for _, c := range []struct {
		component string
		lists     int
		never     []string
	}{
		{"panel-1", 1, []string{"D-1", f.ids["ucc-cloud"]}},
		{"ucc-cloud", 3, []string{"M-1", monitorID, f.ids["panel-1"], f.ids["room-a"]}},
	} {
		tok := f.user("reads-"+c.component, grant{role: "component-editor", scopeKind: "component", scopeID: f.ids[c.component]})
		raw := string(f.c.do(tok, http.MethodGet, "/components/"+c.component+"/relationships", nil, http.StatusOK))
		if l := f.relationships(tok, "/components/"+c.component+"/relationships"); len(l.Relationships) != c.lists {
			t.Errorf("%s read alone = %s, want %d", c.component, raw, c.lists)
		}
		for _, n := range c.never {
			if strings.Contains(raw, n) {
				t.Errorf("%s read alone says %q: %s", c.component, n, raw)
			}
		}
	}
}

// A component's list narrows to one type (#3633).
func TestAComponentsListNarrowsToOneType(t *testing.T) {
	t.Parallel()
	f := newRelationshipE2E(t)
	f.c.do(f.owner, http.MethodPost, "/relationships", manageBody("ucc-cloud", "D-1", "panel-1"), http.StatusCreated)
	if l := f.relationships(f.owner, "/components/panel-1/relationships?type=manages"); len(l.Relationships) != 1 || l.Relationships[0].DownstreamVerb != "managed by" {
		t.Errorf("the panel's managers = %+v, want it managed by the service", l)
	}
	if l := f.relationships(f.owner, "/components/ucc-cloud/relationships?type=schedules"); len(l.Relationships) != 0 {
		t.Errorf("the service's schedules = %+v, want none", l)
	}
	f.c.do(f.owner, http.MethodGet, "/components/panel-1/relationships?type=no-such-type", nil, http.StatusUnprocessableEntity)
}
