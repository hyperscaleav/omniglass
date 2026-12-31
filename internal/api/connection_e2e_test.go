package api_test

import (
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/connection"
)

// Connections over HTTP (#4165): a power cord, a network link or a cable is a
// relationship of type connection. Each test drives the routes as an operator
// would.

type connectionWire struct {
	ID               string `json:"id"`
	Type             string `json:"type"`
	Kind             string `json:"kind"`
	UpstreamVerb     string `json:"upstream_verb"`
	DownstreamVerb   string `json:"downstream_verb"`
	Upstream         string `json:"upstream"`
	UpstreamID       string `json:"upstream_id"`
	UpstreamInstance string `json:"upstream_instance"`
	UpstreamPort     string `json:"upstream_port"`
	Downstream       string `json:"downstream"`
	PortState        string `json:"port_state"`
	By               string `json:"by"`
	Carries          []struct {
		Protocol  string `json:"protocol"`
		Direction string `json:"direction"`
		Provider  string `json:"provider"`
	} `json:"carries"`
}

func connectBody(kind, up, port, down string) map[string]any {
	b := map[string]any{"type": "connection", "kind": kind, "upstream": up, "downstream_kind": "component", "downstream": down}
	if port != "" {
		b["upstream_port"] = port
	}
	return b
}

func (f *staffingFixture) connect(tok, kind, up, port, down string) connectionWire {
	f.t.Helper()
	var w connectionWire
	mustJSON(f.t, f.c.do(tok, http.MethodPost, "/relationships", connectBody(kind, up, port, down), http.StatusCreated), &w)
	return w
}

func (f *staffingFixture) connections(tok, component string) []connectionWire {
	f.t.Helper()
	var w struct {
		Relationships []connectionWire `json:"relationships"`
	}
	mustJSON(f.t, f.c.do(tok, http.MethodGet, "/components/"+component+"/relationships?type=connection", nil, http.StatusOK), &w)
	return w.Relationships
}

// A connection reads as its kind does, names its port in upstream_port, says
// what it carries, and is ended like any relationship.
func TestAConnectionRoundTripsOverHTTP(t *testing.T) {
	t.Parallel()
	f := newDependencyE2E(t)
	cord := f.connect(f.owner, "power-cord", "pdu-1", "3", "codec-1")
	if cord.Type != "connection" || cord.Kind != "power-cord" || cord.UpstreamVerb != "powers" || cord.DownstreamVerb != "powered by" ||
		cord.Upstream != "pdu-1" || cord.UpstreamID != f.ids["pdu-1"] || cord.UpstreamPort != "3" || cord.UpstreamInstance != "" ||
		cord.Downstream != "codec-1" || cord.By != "hand" || cord.PortState != "" || len(cord.Carries) != 1 || cord.Carries[0].Protocol != "ac_power" {
		t.Fatalf("the power cord = %+v", cord)
	}
	link := f.connect(f.owner, "network-link", "codec-1", "ge2", "panel-1")
	if link.UpstreamVerb != "connected to" || link.DownstreamVerb != "connected to" || link.UpstreamPort != "ge2" || link.PortState != "unknown" ||
		len(link.Carries) != 1 || link.Carries[0].Protocol != "network" || link.Carries[0].Direction != "both" || link.Carries[0].Provider != "from" {
		t.Fatalf("the network link = %+v, want port ge2, its state unknown until the switch reports it", link)
	}
	if got := f.connections(f.owner, "codec-1"); len(got) != 2 {
		t.Fatalf("the codec's connections = %+v, want one each way", got)
	}
	f.c.do(f.owner, http.MethodDelete, "/relationships/"+cord.ID, nil, http.StatusNoContent)
	f.c.do(f.owner, http.MethodDelete, "/relationships/"+cord.ID, nil, http.StatusConflict)
	if got := f.connections(f.owner, "codec-1"); len(got) != 1 || got[0].ID != link.ID {
		t.Fatalf("the codec's connections once the cord is gone = %+v, want the network link", got)
	}
}

// Each refusal says what to change, in the words of the thing being made.
func TestABadConnectionIsRefusedInPlainWordsOverHTTP(t *testing.T) {
	t.Parallel()
	f := newDependencyE2E(t)
	f.connect(f.owner, "network-link", "pdu-1", "ge1", "codec-1")
	f.connect(f.owner, "network-link", "codec-1", "", "panel-1")
	with := func(b map[string]any, key string, v any) map[string]any { b[key] = v; return b }
	for what, c := range map[string]struct {
		body map[string]any
		code int
		says string
	}{
		"a power cord with no outlet":   {connectBody("power-cord", "pdu-1", "", "codec-1"), 422, "outlet"},
		"no kind":                       {connectBody("", "pdu-1", "3", "codec-1"), 422, "kind"},
		"an old word for the kind":      {connectBody("path", "pdu-1", "3", "codec-1"), 422, "network-link"},
		"a component to itself":         {connectBody("network-link", "pdu-1", "", "pdu-1"), 422, "itself"},
		"the port in upstream_instance": {with(connectBody("network-link", "pdu-1", "", "panel-1"), "upstream_instance", "ge2"), 422, "upstream_port"},
		"a record":                      {with(connectBody("network-link", "pdu-1", "", "panel-1"), "value", "x"), 422, "value"},
		"a second link for one thing":   {connectBody("network-link", "pdu-1", "ge7", "codec-1"), 409, "already"},
		"a loop":                        {connectBody("network-link", "panel-1", "", "pdu-1"), 409, "loop"},
		"an upstream nobody has":        {connectBody("network-link", "no-such", "", "pdu-1"), 404, "not found"},
		"a port on a manages":           {with(manageComponentBody("pdu-1", "D-1", "panel-1"), "upstream_port", "3"), 422, "upstream_port"},
		"a kind on a manages":           {with(manageComponentBody("pdu-1", "D-1", "panel-1"), "kind", "power-cord"), 422, "kind"},
	} {
		if c.body["kind"] == "" {
			delete(c.body, "kind")
		}
		if st, raw := f.c.send(f.owner, http.MethodPost, "/relationships", c.body); st != c.code || !strings.Contains(string(raw), c.says) || strings.Contains(string(raw), "storage:") {
			t.Errorf("%s = %d %s, want a %d naming %q", what, st, raw, c.code, c.says)
		}
	}
	if st, raw := f.c.send(f.owner, http.MethodGet, "/relationships?type=connection", nil); st != http.StatusUnprocessableEntity || !strings.Contains(string(raw), "name a component") {
		t.Errorf("every connection of the fleet = %d %s, want a 422 asking for a component", st, raw)
	}
}

// Making one takes component:update and command:issue on both ends, and the
// refusal names what is missing and on what. Update on either end ends one.
func TestMakingAConnectionTakesRightsOnBothEndsOverHTTP(t *testing.T) {
	t.Parallel()
	f := newRelationshipE2E(t)
	at := func(role, comp string) grant { return grant{role: role, scopeKind: "component", scopeID: f.ids[comp]} }
	body := connectBody("network-link", "ucc-cloud", "ge2", "panel-1")
	for missing, tok := range map[string]string{
		"command:issue on panel-1 too":                                                  f.user("commands-one", at("component-editor", "ucc-cloud"), at("component-editor", "panel-1"), at("component-commander", "ucc-cloud")),
		"command:issue on ucc-cloud too":                                                f.user("commands-other", at("component-editor", "ucc-cloud"), at("component-editor", "panel-1"), at("component-commander", "panel-1")),
		"component:update on ucc-cloud too":                                             f.user("edits-one", at("component-commander", "ucc-cloud"), at("component-commander", "panel-1"), at("component-editor", "panel-1")),
		"component:update and command:issue on ucc-cloud too":                           f.user("reads-one", at("viewer", "ucc-cloud"), at("component-editor", "panel-1"), at("component-commander", "panel-1")),
		"command:issue on both ucc-cloud and panel-1":                                   f.user("commands-none", at("component-editor", "ucc-cloud"), at("component-editor", "panel-1")),
		"command:issue on ucc-cloud, and component:update and command:issue on panel-1": f.user("edits-the-first", at("component-editor", "ucc-cloud"), at("viewer", "panel-1")),
	} {
		if st, raw := f.c.send(tok, http.MethodPost, "/relationships", body); st != http.StatusForbidden || !strings.Contains(string(raw), `"you need `+missing+`. Ask for a grant that covers it."`) {
			t.Errorf("without %s = %d %s, want a 403 naming it alone", missing, st, raw)
		}
	}
	both := f.user("holds-both", at("component-editor", "ucc-cloud"), at("component-editor", "panel-1"), at("component-commander", "ucc-cloud"), at("component-commander", "panel-1"))
	for _, end := range []string{"ucc-cloud", "panel-1"} {
		made := f.connect(both, "network-link", "ucc-cloud", "ge2", "panel-1")
		f.c.do(f.user("edits-only-"+end, at("component-editor", end)), http.MethodDelete, "/relationships/"+made.ID, nil, http.StatusNoContent)
	}
}

// A reader of one end of a connection is told the other end's name and no more:
// no id, and not the port on the end it cannot open (ADR-4472).
func TestAHiddenEndOfAConnectionOverHTTP(t *testing.T) {
	t.Parallel()
	f := newDependencyE2E(t)
	f.connect(f.owner, "power-cord", "pdu-1", "3", "codec-1")
	f.connect(f.owner, "network-link", "pdu-1", "ge1", "codec-1")
	codecOnly := userWithGrants(t, f.ctx, f.dsn, "reads-the-codec", []grant{{role: "viewer", scopeKind: "component", scopeID: f.ids["codec-1"]}})
	got := f.connections(codecOnly, "codec-1")
	slices.SortFunc(got, func(a, b connectionWire) int { return strings.Compare(a.Kind, b.Kind) })
	if len(got) != 2 || got[0].Kind != "network-link" || got[0].PortState != "" ||
		got[1].Upstream != "pdu-1" || got[1].UpstreamPort != "" || got[1].UpstreamID != "" || got[1].DownstreamVerb != "powered by" {
		t.Fatalf("what feeds the codec, to its reader = %+v, want the PDU's name, no id, outlet or port state", got)
	}
	raw := string(f.c.do(codecOnly, http.MethodGet, "/components/codec-1/relationships", nil, http.StatusOK))
	if strings.Contains(raw, f.ids["pdu-1"]) || strings.Contains(raw, `"upstream_id"`) {
		t.Errorf("the answer carries the PDU's id: %s", raw)
	}
	pduOnly := userWithGrants(t, f.ctx, f.dsn, "reads-the-pdu", []grant{{role: "viewer", scopeKind: "component", scopeID: f.ids["pdu-1"]}})
	raw = string(f.c.do(pduOnly, http.MethodGet, "/components/pdu-1/relationships", nil, http.StatusOK))
	fed := f.connections(pduOnly, "pdu-1")
	if len(fed) != 2 || strings.Contains(raw, f.ids["codec-1"]) || strings.Contains(raw, `"downstream_id"`) {
		t.Errorf("the PDU's list to a reader who cannot open the codec = %s, want the codec by name with no id", raw)
	}
	for _, c := range fed {
		if c.Downstream != "codec-1" || c.UpstreamPort == "" {
			t.Errorf("the PDU's connection = %+v, want the codec's name and the PDU's own port", c)
		}
	}
}

// Every kind and protocol the catalog ships is one the API can say.
func TestTheAPISaysEveryKindAndProtocolOfTheCatalog(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("../../api/openapi.json")
	if err != nil {
		t.Fatalf("read openapi.json (run make gen): %v", err)
	}
	var doc struct {
		Components struct {
			Schemas map[string]struct {
				Properties map[string]struct {
					Enum []any `json:"enum"`
				} `json:"properties"`
			} `json:"schemas"`
		} `json:"components"`
	}
	mustJSON(t, raw, &doc)
	var kinds, protocols []string
	for _, k := range connection.Kinds() {
		kinds = append(kinds, k.Name)
	}
	for _, p := range connection.Protocols() {
		if p.Name != connection.ProtocolHost {
			protocols = append(protocols, p.Name)
		}
	}
	slices.Sort(kinds)
	slices.Sort(protocols)
	for _, c := range []struct {
		schema, field string
		want          []string
	}{{"RelationshipBody", "kind", kinds}, {"CreateRelationshipInputBody", "kind", kinds}, {"PortEndBody", "kind", kinds}, {"ProposedConnBody", "kind", kinds}, {"EndedConnectionBody", "kind", kinds}, {"CarriedBody", "protocol", protocols}} {
		var got []string
		for _, v := range doc.Components.Schemas[c.schema].Properties[c.field].Enum {
			got = append(got, fmt.Sprint(v))
		}
		slices.Sort(got)
		if !slices.Equal(got, c.want) {
			t.Errorf("%s.%s = %v, want the catalog's %v", c.schema, c.field, got, c.want)
		}
	}
}
