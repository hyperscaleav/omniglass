package api_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// Power, connection, host and signal relationships and relationship proposals
// over HTTP (#3634, Epic #3624).

type anyJSON = map[string]any

func joinBody(ty, up, instance, down string) anyJSON {
	b := anyJSON{"type": ty, "upstream": up, "downstream_kind": "component", "downstream": down}
	if instance != "" {
		b["upstream_instance"] = instance
	}
	return b
}

func with(b anyJSON, kv ...string) anyJSON {
	for i := 0; i < len(kv); i += 2 {
		b[kv[i]] = kv[i+1]
	}
	return b
}

// newPowerE2E is the relationship fixture with a PDU, a switch and a display.
func newPowerE2E(t *testing.T) *relationshipE2E {
	f := newRelationshipE2E(t)
	for _, c := range []string{"pdu-1", "sw-1", "display-1"} {
		f.component(c, f.display)
		f.ids[c] = entityID(t, f.c, f.owner, "/components", c)
	}
	return f
}

// propose writes an open proposal, as a source's pass will.
func (f *relationshipE2E) propose(ty, up, instance, down string) string {
	f.t.Helper()
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		f.t.Fatal(err)
	}
	defer conn.Close(f.ctx)
	var id string
	if err := conn.QueryRow(f.ctx, `insert into relationship_proposal (relationship_type, upstream_component_id, upstream_instance, downstream_component_id, source, evidence)
		values ($1, $2, $3, $4, 'switch-tables', '[{"table":"lldpRemTable","row":"0.1.1","field":"lldpRemSysName","value":"display-1","port":"ge1"}]') returning id::text`,
		ty, f.ids[up], instance, f.ids[down]).Scan(&id); err != nil {
		f.t.Fatal(err)
	}
	return id
}

func (f *relationshipE2E) get(tok, path string) anyJSON {
	f.t.Helper()
	var out anyJSON
	mustJSON(f.t, f.c.do(tok, http.MethodGet, path, nil, http.StatusOK), &out)
	return out
}

// Each of the four is made with its own parts, reads them back on both ends'
// lists, and ends. A part a relationship does not have is absent, not empty.
func TestTheDependencyTypesRoundTripOverHTTP(t *testing.T) {
	t.Parallel()
	f := newPowerE2E(t)
	for _, c := range []struct {
		body anyJSON
		verb string
		lack []string
	}{
		{with(joinBody("power", "pdu-1", "3", "display-1"), "downstream_instance", "psu-1", "quorum_group", "supplies"), "powered by", []string{"carries", "key", "value", "upstream_row"}},
		{joinBody("connection", "sw-1", "", "display-1"), "connected through", []string{"upstream_instance", "presence", "downstream_instance", "quorum_group"}},
		{joinBody("host", "sw-1", "2", "display-1"), "runs on", []string{"carries"}},
		{with(joinBody("signal", "sw-1", "out-1", "display-1"), "downstream_instance", "hdmi-1", "carries", "media"), "gets signal from", []string{"key"}},
	} {
		var r anyJSON
		mustJSON(t, f.c.do(f.owner, http.MethodPost, "/relationships", c.body, http.StatusCreated), &r)
		for k, want := range c.body {
			if r[k] != want {
				t.Errorf("%s: %s = %v, want %v", c.body["type"], k, r[k], want)
			}
		}
		if r["downstream_verb"] != c.verb {
			t.Errorf("%s reads %v, want %s", c.body["type"], r["downstream_verb"], c.verb)
		}
		for _, k := range c.lack {
			if v, ok := r[k]; ok {
				t.Errorf("%s has %s = %v, want it absent", c.body["type"], k, v)
			}
		}
		id := r["id"].(string)
		for _, comp := range []string{c.body["upstream"].(string), "display-1"} {
			if l := f.relationships(f.owner, "/components/"+comp+"/relationships?type="+c.body["type"].(string)); len(l.Relationships) != 1 || l.Relationships[0].ID != id {
				t.Errorf("%s's %s list = %+v", comp, c.body["type"], l)
			}
		}
		if got := f.relationshipAudits(id); len(got) != 1 || !strings.HasSuffix(got[0], ":"+c.body["type"].(string)) {
			t.Errorf("%s's audit = %v", c.body["type"], got)
		}
		f.c.do(f.owner, http.MethodDelete, "/relationships/"+id, nil, http.StatusNoContent)
		f.c.do(f.owner, http.MethodPost, "/relationships/"+id+":purge", nil, http.StatusNoContent)
	}

	for _, ty := range f.get(f.owner, "/relationship-types")["relationship_types"].([]any) {
		m := ty.(anyJSON)
		required := slices.Contains([]string{"management", "observation", "power"}, m["name"].(string))
		if m["upstream_instance_required"] != required {
			t.Errorf("%s: upstream_instance_required = %v, want %v", m["name"], m["upstream_instance_required"], required)
		}
	}
}

// What the request got wrong is a 422, and what is in its way a 409, each with
// its sentence.
func TestTheDependencyTypesRefusalsOverHTTP(t *testing.T) {
	t.Parallel()
	f := newPowerE2E(t)
	f.c.do(f.owner, http.MethodPost, "/relationships", joinBody("power", "pdu-1", "1", "display-1"), http.StatusCreated)
	f.c.do(f.owner, http.MethodPost, "/relationships", joinBody("host", "sw-1", "", "display-1"), http.StatusCreated)
	toSystem := with(joinBody("power", "pdu-1", "1", "room-a"), "downstream_kind", "system")
	for name, c := range map[string]struct {
		body   anyJSON
		status int
		says   string
	}{
		"an unknown type":          {joinBody("teleports", "pdu-1", "1", "display-1"), 422, "GET /relationship-types"},
		"power on no outlet":       {joinBody("power", "pdu-1", "", "display-1"), 422, "an outlet, a port or an output"},
		"power to a system":        {toSystem, 422, "only an observation"},
		"power to itself":          {joinBody("power", "pdu-1", "1", "pdu-1"), 422, "two different components"},
		"a signal carrying smoke":  {with(joinBody("signal", "sw-1", "", "display-1"), "carries", "smoke"), 422, "media, audio or control"},
		"a connection with a load": {with(joinBody("connection", "sw-1", "", "display-1"), "carries", "media"), 422, "leave carries out"},
		"the same one twice":       {joinBody("power", "pdu-1", "1", "display-1"), 409, "end that one first"},
		"a second host":            {joinBody("host", "pdu-1", "", "display-1"), 409, "live host relationship"},
		"a loop":                   {joinBody("power", "display-1", "1", "pdu-1"), 409, "close a loop"},
		"an upstream not there":    {joinBody("power", "pdu-9", "1", "display-1"), 404, "upstream component not found"},
	} {
		if st, raw := f.c.send(f.owner, http.MethodPost, "/relationships", c.body); st != c.status || !strings.Contains(string(raw), c.says) {
			t.Errorf("%s = %d %s, want %d saying %q", name, st, raw, c.status, c.says)
		}
	}
}

// A proposal lists with its evidence and makes nothing until it is accepted. A
// decided one is a 409, a dismissed one stays listed, and one whose upstream
// the caller cannot read is a count and a 404.
func TestRelationshipProposalsOverHTTP(t *testing.T) {
	t.Parallel()
	f := newPowerE2E(t)
	moved := f.propose("connection", "sw-1", "ge1", "display-1")
	power := f.propose("power", "pdu-1", "4", "display-1")
	f.c.do(f.owner, http.MethodPost, "/relationships", joinBody("connection", "sw-1", "ge7", "display-1"), http.StatusCreated)

	list := func(tok, query string) ([]string, float64) {
		t.Helper()
		l := f.get(tok, "/relationship-proposals"+query)
		var out []string
		for _, p := range l["proposals"].([]any) {
			m := p.(anyJSON)
			out = append(out, m["type"].(string)+":"+m["state"].(string))
		}
		return out, l["hidden"].(float64)
	}
	if got, hidden := list(f.owner, ""); !slices.Equal(got, []string{"power:open", "connection:open"}) || hidden != 0 {
		t.Fatalf("proposals = %v, %v hidden", got, hidden)
	}
	first := f.get(f.owner, "/relationship-proposals?type=connection&component=sw-1")["proposals"].([]any)[0].(anyJSON)
	ev := first["evidence"].([]any)[0].(anyJSON)
	if first["upstream"] != "sw-1" || first["upstream_instance"] != "ge1" || first["downstream"] != "display-1" || first["downstream_kind"] != "component" ||
		first["source"] != "switch-tables" || ev["table"] != "lldpRemTable" || ev["port"] != "ge1" {
		t.Errorf("the connection's proposal = %v", first)
	}
	f.c.do(f.owner, http.MethodGet, "/relationship-proposals?state=maybe", nil, http.StatusUnprocessableEntity)
	f.c.do(f.owner, http.MethodGet, "/relationship-proposals?type=teleports", nil, http.StatusUnprocessableEntity)
	f.c.do(f.owner, http.MethodGet, "/relationship-proposals?component=nobody", nil, http.StatusNotFound)

	panel := f.user("display-editor", grant{role: "observer-editor", scopeKind: "component", scopeID: f.ids["display-1"]})
	if got, hidden := list(panel, ""); len(got) != 0 || hidden != 2 {
		t.Errorf("to a reader of the display only = %v, %v hidden, want 2 hidden", got, hidden)
	}
	f.c.do(panel, http.MethodPost, "/relationship-proposals/"+power+":accept", nil, http.StatusNotFound)
	viewer := f.user("looker", grant{role: "viewer", scopeKind: "all"})
	f.c.do(viewer, http.MethodPost, "/relationship-proposals/"+power+":dismiss", nil, http.StatusForbidden)

	var done anyJSON
	mustJSON(t, f.c.do(f.owner, http.MethodPost, "/relationship-proposals/"+moved+":accept", nil, http.StatusOK), &done)
	made, ended := done["relationship"].(anyJSON), done["ended"].(anyJSON)
	if done["proposal"].(anyJSON)["state"] != "accepted" || made["by"] != "proposal" || made["upstream_instance"] != "ge1" || ended["upstream_instance"] != "ge7" || ended["ended_at"] == nil {
		t.Errorf("accept = %v", done)
	}
	f.c.do(f.owner, http.MethodPost, "/relationship-proposals/"+moved+":dismiss", nil, http.StatusConflict)

	var down anyJSON
	mustJSON(t, f.c.do(f.owner, http.MethodPost, "/relationship-proposals/"+power+":dismiss", nil, http.StatusOK), &down)
	if down["state"] != "dismissed" || down["decided_at"] == nil {
		t.Errorf("dismiss = %v", down)
	}
	f.c.do(f.owner, http.MethodPost, "/relationship-proposals/"+power+":accept", nil, http.StatusConflict)
	f.c.do(f.owner, http.MethodPost, "/relationship-proposals/nope:accept", nil, http.StatusNotFound)
	if got, _ := list(f.owner, "?state=dismissed"); !slices.Equal(got, []string{"power:dismissed"}) {
		t.Errorf("dismissed = %v", got)
	}
	var raw json.RawMessage = f.c.do(f.owner, http.MethodGet, "/components/display-1/relationships?type=power", nil, http.StatusOK)
	if strings.Contains(string(raw), "pdu-1") {
		t.Errorf("a dismissed proposal made a relationship: %s", raw)
	}
}
