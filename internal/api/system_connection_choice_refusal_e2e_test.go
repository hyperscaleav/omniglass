package api_test

import (
	"net/http"
	"strings"
	"testing"
)

// A refused choice names the component at the far end of the cable in the way,
// as that cable is already listed on the end the caller holds: by name, with
// no id (ADR-4472).
func TestARefusedChoiceSaysOnlyWhatTheEndsOwnListSaysOverHTTP(t *testing.T) {
	t.Parallel()
	f := newWiringE2E(t)
	_, display := f.filled()
	f.choose(f.owner, "huddle-a", display, notWired)
	f.add("pdu-2")
	body := connectBody("power-cord", "pdu-2", "7", "display-1")
	f.c.do(f.owner, http.MethodPost, "/relationships", body, http.StatusCreated)
	// A hand write names no input port. One that does comes from elsewhere, so
	// it is set directly.
	f.count(`with u as (update connection_relationship set to_port = 'psu1' where from_component_id = $1 returning 1) select count(*) from u`, f.ids["pdu-2"])

	// Both rights on the line's two ends, and no grant at all on pdu-2.
	grants := []grant{{role: "system-editor", scopeKind: "system", scopeID: f.ids["huddle-a"]}}
	for _, c := range []string{"pdu-1", "display-1"} {
		for _, role := range []string{"component-editor", "component-commander"} {
			grants = append(grants, grant{role: role, scopeKind: "component", scopeID: f.ids[c]})
		}
	}
	tok := userWithGrants(t, f.ctx, f.dsn, "two-ends", grants)
	f.c.do(tok, http.MethodGet, "/components/pdu-2", nil, http.StatusNotFound)

	own := string(f.c.do(tok, http.MethodGet, "/components/display-1/relationships", nil, http.StatusOK))
	if !strings.Contains(own, "pdu-2") || strings.Contains(own, f.ids["pdu-2"]) {
		t.Errorf("the display's own list = %s, want pdu-2 by name and no id", own)
	}
	st, raw := f.c.send(tok, http.MethodPatch, choice("huddle-a", display), map[string]any{"to_port": "psu1"})
	if st != http.StatusConflict || !strings.Contains(string(raw), "display-1 is already connected from pdu-2") || strings.Contains(string(raw), f.ids["pdu-2"]) {
		t.Errorf("a port beside that cable = %d %s, want a 409 naming pdu-2 and no id", st, raw)
	}
}
