package api_test

import (
	"net/http"
	"strings"
	"testing"
)

// A manages relationship costs a write on both of its ends, whichever
// kind the downstream is (#3633). The fixture is a service (ucc-cloud), two
// rooms and a panel; each refusal is checked to make nothing and to name
// nothing the caller cannot read.

// Holding update on the service alone makes no relationship: a downstream
// outside the caller's read is a 404 that reads the same as one that does not
// exist, and one it reads but cannot write is a 403 naming the downstream.
func TestManagingNeedsUpdateOnTheDownstream(t *testing.T) {
	t.Parallel()
	f := newRelationshipE2E(t)
	service := grant{role: "component-editor", scopeKind: "component", scopeID: f.ids["ucc-cloud"]}
	serviceOnly := f.user("service-only", service)
	serviceReader := f.user("service-reads-all", service, grant{role: "viewer", scopeKind: "all"})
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
		if st, raw := f.c.send(serviceReader, http.MethodPost, "/relationships", c.body("ucc-cloud", "X-1", c.real)); st != http.StatusForbidden || !strings.Contains(string(raw), "downstream") {
			t.Errorf("%s readable, not writable = %d %s, want 403 naming the downstream", c.name, st, raw)
		}
	}
	if l := f.relationships(f.owner, "/components/ucc-cloud/relationships"); len(l.Relationships) != 0 {
		t.Fatalf("after every refusal the service has %+v, want none", l)
	}
}

// Holding update on the managed component alone makes none either.
func TestManagingNeedsUpdateOnTheService(t *testing.T) {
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
	if st, raw := f.c.send(panelReader, http.MethodPost, "/relationships", manageComponentBody("ucc-cloud", "D-1", "panel-1")); st != http.StatusForbidden || !strings.Contains(string(raw), "upstream") {
		t.Errorf("a service readable, not writable = %d %s, want 403 naming the upstream", st, raw)
	}
	if l := f.relationships(f.owner, "/components/panel-1/relationships"); len(l.Relationships) != 0 {
		t.Fatalf("after every refusal the panel has %+v, want none", l)
	}
}

// A component's list reads from both ends: the service lists what it
// manages, the panel what manages it. A relationship whose other end the
// caller cannot read is left out, with no count of it (#3633), and such a
// relationship cannot be ended by it.
func TestAComponentsRelationshipsLeaveOutAnEndTheCallerCannotRead(t *testing.T) {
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
	if len(l.Relationships) != 1 || l.Relationships[0].ID != room.ID || strings.Contains(raw, "room-b") || strings.Contains(raw, "panel-1") || strings.Contains(raw, "hidden") {
		t.Fatalf("the service's list to a reader of room-a = %s, want room-a alone and no count", raw)
	}
	if st, raw := f.c.send(narrow, http.MethodGet, "/components/panel-1/relationships", nil); st != http.StatusNotFound {
		t.Errorf("the panel's list to a caller who cannot read it = %d %s, want 404", st, raw)
	}
	if st, raw := f.c.send(narrow, http.MethodDelete, "/relationships/"+panel.ID, nil); st != http.StatusNotFound {
		t.Errorf("ending a relationship with an end out of read = %d %s, want 404", st, raw)
	}
	f.c.do(narrow, http.MethodDelete, "/relationships/"+room.ID, nil, http.StatusNoContent)
	if got := f.relationshipAudits(room.ID); len(got) != 2 || !strings.HasPrefix(got[1], "delete:narrow-reader:") {
		t.Errorf("audit rows after the end = %v, want the create and one end naming who ended it", got)
	}
}

// A component read alone, with every other end out of read, lists nothing and
// says nothing of what it left out: no count, no name, no record.
func TestAComponentReadAloneListsNothingItCannotRead(t *testing.T) {
	t.Parallel()
	f := newRelationshipE2E(t)
	f.component("monitor", f.display)
	f.c.do(f.owner, http.MethodPost, "/relationships", manageComponentBody("ucc-cloud", "D-1", "panel-1"), http.StatusCreated)
	f.c.do(f.owner, http.MethodPost, "/relationships", manageComponentBody("monitor", "M-1", "ucc-cloud"), http.StatusCreated)
	f.c.do(f.owner, http.MethodPost, "/relationships", manageSystemBody("ucc-cloud", "R-A", "room-a"), http.StatusCreated)
	for _, c := range []struct {
		component string
		never     []string
	}{
		{"panel-1", []string{"ucc-cloud", "D-1", f.ids["ucc-cloud"], "hidden"}},
		{"ucc-cloud", []string{"monitor", "M-1", "panel-1", "room-a", "hidden"}},
	} {
		tok := f.user("reads-"+c.component, grant{role: "component-editor", scopeKind: "component", scopeID: f.ids[c.component]})
		raw := string(f.c.do(tok, http.MethodGet, "/components/"+c.component+"/relationships", nil, http.StatusOK))
		if l := f.relationships(tok, "/components/"+c.component+"/relationships"); len(l.Relationships) != 0 {
			t.Errorf("%s read alone = %s, want none", c.component, raw)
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
