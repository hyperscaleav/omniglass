package api_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// An observation relationship costs a write on both of its ends, whichever
// kind the downstream is (#3633). The fixture is a service (ucc-cloud), two
// rooms and a panel; each refusal is checked to make nothing and to name
// nothing the caller cannot read.

// Holding update on the service alone makes no relationship: a downstream
// outside the caller's read is a 404 that reads the same as one that does not
// exist, and one it reads but cannot write is a 403 naming the downstream.
func TestObservingNeedsUpdateOnTheDownstream(t *testing.T) {
	t.Parallel()
	f := newRelationshipE2E(t)
	service := grant{role: "observer-editor", scopeKind: "component", scopeID: f.ids["ucc-cloud"]}
	serviceOnly := f.user("service-only", service)
	serviceReader := f.user("service-reads-all", service, grant{role: "viewer", scopeKind: "all"})
	for _, c := range []struct {
		name string
		body func(service, value, downstream string) map[string]any
		real string
	}{{"a system", observeBody, "room-a"}, {"a component", observeComponentBody, "panel-1"}} {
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

// Holding update on the observed component alone makes none either.
func TestObservingNeedsUpdateOnTheService(t *testing.T) {
	t.Parallel()
	f := newRelationshipE2E(t)
	panel := grant{role: "observer-editor", scopeKind: "component", scopeID: f.ids["panel-1"]}
	panelOnly := f.user("panel-only", panel)
	panelReader := f.user("panel-reads-all", panel, grant{role: "viewer", scopeKind: "all"})
	st, raw := f.c.send(panelOnly, http.MethodPost, "/relationships", observeComponentBody("ucc-cloud", "D-1", "panel-1"))
	stNone, rawNone := f.c.send(panelOnly, http.MethodPost, "/relationships", observeComponentBody("no-such-service", "D-1", "panel-1"))
	if st != http.StatusNotFound || stNone != http.StatusNotFound || string(raw) != string(rawNone) {
		t.Errorf("a service outside read = %d %s, one that does not exist = %d %s; want the same 404", st, raw, stNone, rawNone)
	}
	if st, raw := f.c.send(panelReader, http.MethodPost, "/relationships", observeComponentBody("ucc-cloud", "D-1", "panel-1")); st != http.StatusForbidden || !strings.Contains(string(raw), "upstream") {
		t.Errorf("a service readable, not writable = %d %s, want 403 naming the upstream", st, raw)
	}
	if l := f.relationships(f.owner, "/components/panel-1/relationships"); len(l.Relationships) != 0 {
		t.Fatalf("after every refusal the panel has %+v, want none", l)
	}
}

// A component's list reads from both ends: the service lists what it
// observes, the panel what observes it. An end the caller cannot read is
// counted and never named, and such a relationship cannot be ended by it.
func TestAComponentsRelationshipsCountAnEndTheCallerCannotRead(t *testing.T) {
	t.Parallel()
	f := newRelationshipE2E(t)
	var room, panel relationshipWire
	mustJSON(t, f.c.do(f.owner, http.MethodPost, "/relationships", observeBody("ucc-cloud", "R-A", "room-a"), http.StatusCreated), &room)
	f.c.do(f.owner, http.MethodPost, "/relationships", observeBody("ucc-cloud", "R-B", "room-b"), http.StatusCreated)
	mustJSON(t, f.c.do(f.owner, http.MethodPost, "/relationships", observeComponentBody("ucc-cloud", "D-1", "panel-1"), http.StatusCreated), &panel)
	if l := f.relationships(f.owner, "/components/ucc-cloud/relationships"); len(l.Relationships) != 3 || l.HiddenUpstreams != 0 || l.HiddenDownstreams != 0 {
		t.Fatalf("the service's list = %+v, want its three", l)
	}
	if l := f.relationships(f.owner, "/components/panel-1/relationships"); len(l.Relationships) != 1 || l.Relationships[0].ID != panel.ID || l.Relationships[0].Upstream != "ucc-cloud" {
		t.Fatalf("the panel's list = %+v, want it observed by ucc-cloud", l)
	}
	narrow := f.user("narrow-reader",
		grant{role: "observer-editor", scopeKind: "component", scopeID: f.ids["ucc-cloud"]},
		grant{role: "room-editor", scopeKind: "system", scopeID: f.ids["room-a"]})
	raw := string(f.c.do(narrow, http.MethodGet, "/components/ucc-cloud/relationships", nil, http.StatusOK))
	l := f.relationships(narrow, "/components/ucc-cloud/relationships")
	if len(l.Relationships) != 1 || l.Relationships[0].ID != room.ID || l.HiddenDownstreams != 2 || l.HiddenUpstreams != 0 || strings.Contains(raw, "room-b") || strings.Contains(raw, "panel-1") {
		t.Fatalf("the service's list to a reader of room-a = %s, want room-a named and two counted", raw)
	}
	if st, raw := f.c.send(narrow, http.MethodGet, "/components/panel-1/relationships", nil); st != http.StatusNotFound {
		t.Errorf("the panel's list to a caller who cannot read it = %d %s, want 404", st, raw)
	}
	if st, raw := f.c.send(narrow, http.MethodDelete, "/relationships/"+panel.ID, nil); st != http.StatusNotFound {
		t.Errorf("ending a relationship with a hidden end = %d %s, want 404", st, raw)
	}
	f.c.do(narrow, http.MethodDelete, "/relationships/"+room.ID, nil, http.StatusNoContent)
	if got := f.relationshipAudits(room.ID); len(got) != 2 || !strings.HasPrefix(got[1], "delete:narrow-reader:") {
		t.Errorf("audit rows after the end = %v, want the create and one end naming who ended it", got)
	}
}

// What a caller cannot read is counted by the end it is at (#3633): a device
// observed by a service the caller cannot open counts one hidden upstream and
// no hidden downstream, so its page never reads as a service's. A service that
// is itself observed counts each end on its own. Neither names what is hidden.
func TestAComponentsHiddenRelationshipsAreCountedByEnd(t *testing.T) {
	t.Parallel()
	f := newRelationshipE2E(t)
	f.component("monitor", f.display)
	f.c.do(f.owner, http.MethodPost, "/relationships", observeComponentBody("ucc-cloud", "D-1", "panel-1"), http.StatusCreated)
	f.c.do(f.owner, http.MethodPost, "/relationships", observeComponentBody("monitor", "M-1", "ucc-cloud"), http.StatusCreated)
	f.c.do(f.owner, http.MethodPost, "/relationships", observeBody("ucc-cloud", "R-A", "room-a"), http.StatusCreated)
	f.c.do(f.owner, http.MethodPost, "/relationships", observeBody("ucc-cloud", "R-B", "room-b"), http.StatusCreated)
	for _, c := range []struct {
		component             string
		upstreams, downstream int
		never                 []string
	}{
		{"panel-1", 1, 0, []string{"ucc-cloud", "D-1", f.ids["ucc-cloud"]}},
		{"ucc-cloud", 1, 3, []string{"monitor", "M-1", "panel-1", "room-a", "room-b"}},
	} {
		tok := f.user("reads-"+c.component, grant{role: "observer-editor", scopeKind: "component", scopeID: f.ids[c.component]})
		raw := string(f.c.do(tok, http.MethodGet, "/components/"+c.component+"/relationships", nil, http.StatusOK))
		l := f.relationships(tok, "/components/"+c.component+"/relationships")
		if len(l.Relationships) != 0 || l.HiddenUpstreams != c.upstreams || l.HiddenDownstreams != c.downstream {
			t.Errorf("%s read alone = %s, want none named, %d hidden upstream and %d hidden downstream", c.component, raw, c.upstreams, c.downstream)
		}
		for _, n := range c.never {
			if strings.Contains(raw, n) {
				t.Errorf("%s read alone names the hidden %q: %s", c.component, n, raw)
			}
		}
	}
}

// A component's list narrows to one type, and its hidden counts with it
// (#3633): the Records card asks for observations alone, so a component the
// service only manages is never counted as a record it reports.
func TestAComponentsHiddenCountsFollowTheTypeAskedFor(t *testing.T) {
	t.Parallel()
	f := newRelationshipE2E(t)
	f.c.do(f.owner, http.MethodPost, "/relationships", manageBody("ucc-cloud", "D-1", "panel-1"), http.StatusCreated)
	service := f.user("reads-service", grant{role: "observer-editor", scopeKind: "component", scopeID: f.ids["ucc-cloud"]})
	panel := f.user("reads-panel", grant{role: "observer-editor", scopeKind: "component", scopeID: f.ids["panel-1"]})
	for _, c := range []struct {
		tok, component, query string
		upstreams, downs      int
	}{
		{service, "ucc-cloud", "", 0, 1},
		{service, "ucc-cloud", "?type=management", 0, 1},
		{service, "ucc-cloud", "?type=observation", 0, 0},
		{panel, "panel-1", "", 1, 0},
		{panel, "panel-1", "?type=observation", 0, 0},
	} {
		l := f.relationships(c.tok, "/components/"+c.component+"/relationships"+c.query)
		if len(l.Relationships) != 0 || l.HiddenUpstreams != c.upstreams || l.HiddenDownstreams != c.downs {
			t.Errorf("%s%s = %+v, want none named, %d hidden upstream and %d hidden downstream", c.component, c.query, l, c.upstreams, c.downs)
		}
	}
	if l := f.relationships(f.owner, "/components/panel-1/relationships"); len(l.Relationships) != 1 || l.Relationships[0].DownstreamVerb != "managed by" {
		t.Errorf("the panel's list = %+v, want it managed by the service", l)
	}
	if l := f.relationships(f.owner, "/components/panel-1/relationships?type=observation"); len(l.Relationships) != 0 {
		t.Errorf("the panel's observations = %+v, want none", l)
	}
	f.c.do(f.owner, http.MethodGet, "/components/panel-1/relationships?type=no-such-type", nil, http.StatusUnprocessableEntity)
}

// A relationship on a port says what the switch last reported for it, over
// HTTP, from both ends, and only to a reader who may read the switch (#3634).
func TestARelationshipOnAPortSaysWhatTheSwitchLastReported(t *testing.T) {
	t.Parallel()
	f := newDependencyE2E(t)
	f.relate(f.owner, "connection", "pdu-1", "ge2", "codec-1", http.StatusCreated)
	f.relate(f.owner, "connection", "pdu-1", "ge9", "panel-1", http.StatusCreated)
	if err := insertProperties(f.ctx, f.gw, []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: f.ids["pdu-1"],
		Key: storage.PortLinkKey, Instance: "ge2", Value: "down", TS: time.Now().UTC()}}); err != nil {
		t.Fatal(err)
	}
	up := f.upstreams(f.owner, "codec-1")
	if len(up) != 1 || up[0].UpstreamState != "down" || !up[0].UpstreamOff {
		t.Fatalf("the codec's upstream = %+v, want its port down", up)
	}
	if up := f.upstreams(f.owner, "panel-1"); len(up) != 1 || up[0].UpstreamState != "" || up[0].UpstreamOff || up[0].Presence != "never_reported" {
		t.Errorf("the panel's upstream = %+v, want a port the switch never reported", up)
	}
	var l relationshipListWire
	mustJSON(t, f.c.do(f.owner, http.MethodGet, "/components/pdu-1/relationships", nil, http.StatusOK), &l)
	var seen int
	for _, r := range l.Relationships {
		if r.UpstreamInstance == "ge2" && r.UpstreamState == "down" {
			seen++
		}
	}
	if seen != 1 {
		t.Errorf("the switch's own list shows its port down %d times, want once", seen)
	}
	// A reader who may not read the switch is told how many, and nothing else.
	codecOnly := userWithGrants(t, f.ctx, f.dsn, "codec-only", []grant{{role: "viewer", scopeKind: "component", scopeID: f.ids["codec-1"]}})
	var narrow relationshipListWire
	mustJSON(t, f.c.do(codecOnly, http.MethodGet, "/components/codec-1/relationships", nil, http.StatusOK), &narrow)
	if len(narrow.Relationships) != 0 || narrow.HiddenUpstreams != 1 {
		t.Errorf("a reader without the switch sees %+v, want one hidden and nothing named", narrow)
	}
}
