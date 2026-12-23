package api_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// firstMatchE2E is a platform on an outpost whose driver matches its records
// to components by serial number and sends their reboot. It reports d1 with
// serial number SN4, which nothing in the fleet has yet, and it is panel-1
// that gets it.
type firstMatchE2E struct {
	*routedHTTP
}

func newFirstMatchE2E(t *testing.T) *firstMatchE2E {
	t.Helper()
	r := newRoutedHTTP(t)
	f := &firstMatchE2E{r}
	if _, err := r.pg.CreateDriver(f.ctx, "", storage.Driver{Name: "platform", Label: "Platform", Version: "1.0.0", Spec: []byte(`{"version": 1, "transport": "https",
		"inputs": [{"name": "host", "kind": "string", "required": true}, {"name": "port", "kind": "number", "default": "443"}],
		"polls": [{"name": "devices", "schedule": {"every": "30s"}, "records": "devices", "request": {"path": "/devices"},
			"record_key": {"key": "ucc-device-id", "extract": {"jsonpath": "id"}}, "emits": [{"name": "serial-number", "extract": {"jsonpath": "sn"}}]}],
		"commands": [{"command_type": "device-reboot", "request": {"method": "POST", "path": "/devices/${arg.record}/reboot"}}],
		"provides": [{"type": "manages", "instances": "records", "for": "component", "record_key": {"key": "ucc-device-id", "unique": true},
			"match": ["record[\"serial-number\"] == component[\"serial-number\"]"],
			"operations": {"reboot": {"command": "device-reboot", "record": "$instance"}}}]}`)}); err != nil {
		t.Fatal(err)
	}
	f.c.do(f.owner, http.MethodPost, "/products", map[string]any{"name": "platform", "label": "Platform", "kind": "service", "component_type": "generic-device", "driver_id": "platform"}, http.StatusCreated)
	f.component("cloud", "platform")
	f.ids["cloud"] = entityID(t, f.c, f.owner, "/components", "cloud")
	f.component("panel-9", f.display)
	f.ids["panel-9"] = entityID(t, f.c, f.owner, "/components", "panel-9")
	f.c.do(f.owner, http.MethodPost, "/endpoints", map[string]any{"component": "cloud", "driver": "platform", "outpost": "edge-cloud", "inputs": map[string]string{"host": "10.20.9.61"}}, http.StatusCreated)
	now := time.Now()
	if _, err := r.pg.LandBatch(f.ctx, storage.IngestBatch{BatchID: "f1", Writer: storage.PushWriter(),
		Records:   []storage.ServiceRecordWrite{{ServiceID: f.ids["cloud"], Key: "ucc-device-id", Value: "d1", Fields: map[string]string{"serial-number": "SN4"}}},
		Unmatched: []storage.UnmatchedRecordWrite{{ManagedByID: f.ids["cloud"], Key: "ucc-device-id", Value: "d1", Count: 1, FirstAt: now, LastAt: now}}}); err != nil {
		t.Fatal(err)
	}
	f.match(t)
	return f
}

func (f *firstMatchE2E) match(t *testing.T) {
	t.Helper()
	if _, err := f.pg.MatchRecords(f.ctx); err != nil {
		t.Fatal(err)
	}
}

// landsOn is the component a value the platform sends for d1 lands on, empty
// for none: what a person who reads that component would see of it.
func (f *firstMatchE2E) landsOn(t *testing.T) string {
	t.Helper()
	key := storage.IdentityKey{Key: "ucc-device-id", Value: "d1"}
	got, err := f.pg.ResolveRecordOwners(f.ctx, map[string][]storage.IdentityKey{f.ids["cloud"]: {key}})
	if err != nil {
		t.Fatal(err)
	}
	if got[f.ids["cloud"]] == nil {
		return ""
	}
	return got[f.ids["cloud"]].Owners[key].ID
}

func (f *firstMatchE2E) approvals(t *testing.T, tok string) approvalsList {
	t.Helper()
	var l approvalsList
	mustJSON(t, f.c.do(tok, http.MethodGet, "/approvals", nil, http.StatusOK), &l)
	return l
}

// types is a person giving panel-9 the platform's serial number.
func (f *firstMatchE2E) types(t *testing.T, tok, serial string) {
	t.Helper()
	f.c.do(tok, http.MethodPut, "/components/panel-9/properties/serial-number", map[string]any{"value": serial}, http.StatusOK)
}

// With the setting off, someone who can edit only the component cannot make,
// approve or cause a link: nothing links, lands or reboots until someone who
// may update the service approves it, which takes read of the component and
// nothing more there (#3889).
func TestAnEditedComponentLinksNothingUntilTheServicesSideApproves(t *testing.T) {
	t.Parallel()
	f := newFirstMatchE2E(t)
	on := func(role, component string) grant {
		return grant{role: role, scopeKind: "component", scopeID: f.ids[component]}
	}
	reader := grant{role: "viewer", scopeKind: "all"}
	editor := f.user("panel-editor", on("operator", "panel-9"), on("component-editor", "panel-9"), reader)
	service := f.user("service-editor", on("component-editor", "cloud"), grant{role: "viewer", scopeKind: "component", scopeID: f.ids["panel-9"]})
	link := map[string]any{"type": "manages", "upstream": "cloud", "downstream_kind": "component", "downstream": "panel-9", "key": "ucc-device-id", "value": "d1"}
	reboot := map[string]any{"command_type": "reboot"}

	f.c.do(service, http.MethodPatch, "/components/cloud", map[string]any{"link_matches_automatically": false}, http.StatusOK)
	f.types(t, editor, "SN4")
	f.match(t)

	// Nothing links, so nothing is read and nothing is sent through it.
	nothing := func(when string) {
		t.Helper()
		if l := f.relationships(f.owner, "/components/panel-9/relationships"); len(l.Relationships) != 0 {
			t.Errorf("%s: panel-9 has %+v, want no link", when, l.Relationships)
		}
		if got := f.landsOn(t); got != "" {
			t.Errorf("%s: d1's values land on %s, want nowhere", when, got)
		}
		var sent routedWire
		mustJSON(t, f.c.do(editor, http.MethodPost, "/components/panel-9/commands:issue", reboot, http.StatusOK), &sent)
		if sent.Via != nil {
			t.Errorf("%s: the reboot went through %+v, want the panel's own", when, sent.Via)
		}
	}
	nothing("the serial number was typed")

	// The component's editor cannot turn it on, approve it or make it.
	for what, c := range map[string]struct {
		method, path string
		body         map[string]any
	}{
		"turn the setting on": {http.MethodPatch, "/components/cloud", map[string]any{"link_matches_automatically": true}},
		"make the link":       {http.MethodPost, "/relationships", link},
	} {
		if st, raw := f.c.send(editor, c.method, c.path, c.body); st != http.StatusForbidden {
			t.Errorf("the component's editor could %s: %d %s, want 403", what, st, raw)
		}
	}
	if l := f.approvals(t, editor); len(l.Approvals) != 0 {
		t.Errorf("the component's editor reads %+v waiting, want nothing", l.Approvals)
	}
	waits := f.approvals(t, service)
	if len(waits.Approvals) != 1 {
		t.Fatalf("the service's editor reads %+v, want the first match", waits)
	}
	a := waits.Approvals[0]
	if a.Kind != "first_match" || !a.CanApprove || a.Permission != "component:update" || len(a.Choices) != 1 || a.Choices[0].Name != "panel-9" || !strings.HasPrefix(a.Reason, "Same serial number, SN4") {
		t.Errorf("the first match reads %+v", a)
	}
	approve := map[string]any{"items": []map[string]any{{"id": a.ID}}}
	var res approvalResults
	mustJSON(t, f.c.do(editor, http.MethodPost, "/approvals:approve", approve, http.StatusOK), &res)
	if res.Results[0].Outcome != "refused" || res.Results[0].Status != http.StatusForbidden {
		t.Errorf("the component's editor approving = %+v, want refused with a 403", res.Results)
	}
	nothing("the component's editor tried")

	// The service's editor, who may only read the component, approves it.
	mustJSON(t, f.c.do(service, http.MethodPost, "/approvals:approve", approve, http.StatusOK), &res)
	if res.Results[0].Outcome != "approved" {
		t.Fatalf("the service's editor approving = %+v", res.Results)
	}
	if got := f.landsOn(t); got != f.ids["panel-9"] {
		t.Errorf("once approved, d1's values land on %q, want panel-9", got)
	}
	var sent routedWire
	mustJSON(t, f.c.do(editor, http.MethodPost, "/components/panel-9/commands:issue", reboot, http.StatusOK), &sent)
	if sent.Via == nil || sent.Via.Component != "cloud" {
		t.Errorf("once approved, the reboot went through %+v, want cloud", sent.Via)
	}

	// Either side ends it, and it is not proposed again.
	rel := f.relationships(f.owner, "/components/panel-9/relationships").Relationships[0]
	f.c.do(editor, http.MethodDelete, "/relationships/"+rel.ID, nil, http.StatusNoContent)
	f.match(t)
	nothing("the component's editor ended it")
	if l := f.approvals(t, service); len(l.Approvals) != 0 {
		t.Errorf("an ended link waits again: %+v", l.Approvals)
	}
}

// With the setting on, as it is unless someone turns it off, the same edit
// links the record by itself, and command:issue on the component alone then
// reboots it through the platform, which stays hidden (#3889).
func TestAFirstMatchLinksByItselfUnlessTurnedOff(t *testing.T) {
	t.Parallel()
	f := newFirstMatchE2E(t)
	f.types(t, f.owner, "SN4")
	f.match(t)
	l := f.relationships(f.owner, "/components/panel-9/relationships").Relationships
	if len(l) != 1 || l[0].By != "match" || l[0].Upstream != "cloud" {
		t.Fatalf("panel-9 has %+v, want its link by match", l)
	}
	if got := f.landsOn(t); got != f.ids["panel-9"] {
		t.Errorf("d1's values land on %q, want panel-9", got)
	}
	if n := len(f.approvals(t, f.owner).Approvals); n != 0 {
		t.Errorf("%d items wait, want none", n)
	}
	panelOnly := f.user("panel-commander", grant{role: "operator", scopeKind: "component", scopeID: f.ids["panel-9"]})
	var sent routedWire
	mustJSON(t, f.c.do(panelOnly, http.MethodPost, "/components/panel-9/commands:issue", map[string]any{"command_type": "reboot"}, http.StatusOK), &sent)
	if sent.Via == nil || !sent.Via.Hidden {
		t.Errorf("the reboot went through %+v, want a sender it may not see", sent.Via)
	}
	f.c.do(panelOnly, http.MethodGet, "/components/cloud", nil, http.StatusNotFound)
}

// The setting reads on a component whose driver matches records and nowhere
// else, is on until turned off, and each change writes an audit row naming
// who made it.
func TestTheLinkMatchesAutomaticallySettingOverHTTP(t *testing.T) {
	t.Parallel()
	f := newFirstMatchE2E(t)
	type component struct {
		Links *bool `json:"link_matches_automatically"`
	}
	read := func(tok, name string) *bool {
		t.Helper()
		var c component
		mustJSON(t, f.c.do(tok, http.MethodGet, "/components/"+name, nil, http.StatusOK), &c)
		return c.Links
	}
	if got := read(f.owner, "cloud"); got == nil || !*got {
		t.Errorf("the platform reads %v, want true", got)
	}
	if got := read(f.owner, "panel-9"); got != nil {
		t.Errorf("a panel reads %v, want the setting left out", *got)
	}
	var list struct {
		Components []struct {
			Name  string `json:"name"`
			Links *bool  `json:"link_matches_automatically"`
		} `json:"components"`
	}
	mustJSON(t, f.c.do(f.owner, http.MethodGet, "/components", nil, http.StatusOK), &list)
	for _, c := range list.Components {
		if (c.Links != nil) != (c.Name == "cloud") {
			t.Errorf("the list says %v of %s, want the setting on cloud alone", c.Links, c.Name)
		}
	}
	if st, raw := f.c.send(f.owner, http.MethodPatch, "/components/panel-9", map[string]any{"link_matches_automatically": false}); st != http.StatusUnprocessableEntity || !strings.Contains(string(raw), "matches no records") {
		t.Errorf("setting it on a panel = %d %s, want a 422 saying why", st, raw)
	}
	service := f.user("service-editor", grant{role: "component-editor", scopeKind: "component", scopeID: f.ids["cloud"]})
	var c component
	mustJSON(t, f.c.do(service, http.MethodPatch, "/components/cloud", map[string]any{"link_matches_automatically": false}, http.StatusOK), &c)
	if c.Links == nil || *c.Links {
		t.Errorf("the change answers %v, want false", c.Links)
	}
	viewer := f.user("service-viewer", grant{role: "viewer", scopeKind: "component", scopeID: f.ids["cloud"]})
	if got := read(viewer, "cloud"); got == nil || *got {
		t.Errorf("a viewer reads %v, want false", got)
	}
	f.c.do(viewer, http.MethodPatch, "/components/cloud", map[string]any{"link_matches_automatically": true}, http.StatusForbidden)
	// A change of something else leaves it alone.
	f.c.do(service, http.MethodPatch, "/components/cloud", map[string]any{"label": "Cloud"}, http.StatusOK)
	if got := read(service, "cloud"); got == nil || *got {
		t.Errorf("after a new label it reads %v, want false still", got)
	}
	if n := f.count(`select count(*) from audit_log a where a.verb = 'update' and a.resource = 'component' and a.resource_id = $1
		and a.actor_username = 'service-editor' and (a.old->>'LinkMatchesAutomatically')::boolean and not (a.new->>'LinkMatchesAutomatically')::boolean`, f.ids["cloud"]); n != 1 {
		t.Errorf("%d audit rows name who turned it off, want one", n)
	}
}
