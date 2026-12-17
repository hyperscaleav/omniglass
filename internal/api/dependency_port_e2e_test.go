package api_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// A switch port is a path dependency (#2875). What the switch's tables
// propose is decided in the approvals inbox (approvals_e2e_test.go).

// newProposalE2E is newDependencyE2E with a switch, a video bar and a camera.
func newProposalE2E(t *testing.T) *dependencyE2E {
	f := newDependencyE2E(t)
	for _, c := range []string{"sw-1", "bar-1", "cam-1"} {
		f.component(c, f.display)
		f.ids[c] = entityID(t, f.c, f.owner, "/components", c)
	}
	return f
}

func TestAPathEdgeNamesItsPortOverHTTP(t *testing.T) {
	t.Parallel()
	f := newProposalE2E(t)
	body := map[string]any{"upstream": "sw-1", "kind": "path", "port": "ge2"}
	var d struct {
		dependencyWire
		Port      string `json:"port"`
		PortState string `json:"port_state"`
	}
	if err := json.Unmarshal(f.c.do(f.owner, http.MethodPost, "/components/cam-1/dependencies", body, http.StatusCreated), &d); err != nil {
		t.Fatal(err)
	}
	if d.Kind != "path" || d.Port != "ge2" {
		t.Fatalf("create = %+v, want a path edge on ge2", d)
	}
	if st, raw := f.c.send(f.owner, http.MethodPost, "/components/bar-1/dependencies", map[string]any{"upstream": "pdu-1", "kind": "power", "outlet": "1", "port": "ge1"}); st != http.StatusUnprocessableEntity || !strings.Contains(string(raw), "port") {
		t.Fatalf("a power edge naming a port = %d %s, want a 422 naming the port", st, raw)
	}
	var l struct {
		Upstreams []struct {
			Port      string `json:"port"`
			PortState string `json:"port_state"`
		} `json:"upstreams"`
	}
	if err := json.Unmarshal(f.c.do(f.owner, http.MethodGet, "/components/cam-1/dependencies", nil, http.StatusOK), &l); err != nil {
		t.Fatal(err)
	}
	if len(l.Upstreams) != 1 || l.Upstreams[0].Port != "ge2" || l.Upstreams[0].PortState != "unknown" {
		t.Fatalf("the camera's upstreams = %+v, want ge2, its state unknown until the switch reports it", l.Upstreams)
	}
}
