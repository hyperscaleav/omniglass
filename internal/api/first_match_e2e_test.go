package api_test

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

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

// Someone who can edit and command only the component cannot make, approve or
// cause a link, and neither can someone who can only edit both: nothing links,
// lands or reboots until someone who may edit and command both approves it
// (#3889).
func TestAnEditedComponentLinksNothingUntilSomeoneWithBothSidesApproves(t *testing.T) {
	t.Parallel()
	f := newFirstMatchE2E(t)
	on := func(role, component string) grant {
		return grant{role: role, scopeKind: "component", scopeID: f.ids[component]}
	}
	reader := grant{role: "viewer", scopeKind: "all"}
	editor := f.user("panel-editor", on("operator", "panel-9"), on("component-editor", "panel-9"), reader)
	edits := f.user("edits-both", on("component-editor", "cloud"), on("component-editor", "panel-9"))
	both := f.user("both-sides", on("operator", "cloud"), on("operator", "panel-9"))
	link := map[string]any{"type": "manages", "upstream": "cloud", "downstream_kind": "component", "downstream": "panel-9", "key": "ucc-device-id", "value": "d1"}
	reboot := map[string]any{"command_type": "reboot"}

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

	// The component's editor cannot make it or approve it.
	if st, raw := f.c.send(editor, http.MethodPost, "/relationships", link); st != http.StatusForbidden {
		t.Errorf("the component's editor making the link: %d %s, want 403", st, raw)
	}
	for name, tok := range map[string]string{"the component's editor": editor, "an editor of both": edits} {
		l := f.approvals(t, tok)
		if len(l.Approvals) != 1 || l.Approvals[0].CanApprove || len(l.Approvals[0].Missing) != 2 {
			t.Errorf("%s reads %+v waiting, want the proposal and the two rights they lack", name, l.Approvals)
		}
	}
	waits := f.approvals(t, both)
	if len(waits.Approvals) != 1 {
		t.Fatalf("someone with both sides reads %+v, want the first match", waits)
	}
	a := waits.Approvals[0]
	if a.Kind != "first_match" || !a.CanApprove || len(a.Permissions) != 4 || len(a.Choices) != 1 || a.Choices[0].Name != "panel-9" || a.MatchedOn.Field != "Serial number" || a.MatchedOn.Value != "SN4" || a.ProposedAt == "" {
		t.Errorf("the first match reads %+v", a)
	}
	approve := map[string]any{"items": []map[string]any{{"id": a.ID}}}
	var res approvalResults
	for name, tok := range map[string]string{"the component's editor": editor, "an editor of both": edits} {
		mustJSON(t, f.c.do(tok, http.MethodPost, "/approvals:approve", approve, http.StatusOK), &res)
		if res.Results[0].Outcome != "refused" || res.Results[0].Status != http.StatusForbidden {
			t.Errorf("%s approving = %+v, want refused with a 403", name, res.Results)
		}
		nothing(name + " tried")
	}

	// Someone who may edit and command both approves it.
	mustJSON(t, f.c.do(both, http.MethodPost, "/approvals:approve", approve, http.StatusOK), &res)
	if res.Results[0].Outcome != "approved" {
		t.Fatalf("someone with both sides approving = %+v", res.Results)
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
	if l := f.approvals(t, both); len(l.Approvals) != 0 {
		t.Errorf("an ended link waits again: %+v", l.Approvals)
	}
}

// A new platform's whole list is approved from its own page (#3889): the list
// narrows to that service, and several hundred go through in calls of up to
// 500. Another service's items are left alone.
func TestANewPlatformsProposalsAreApprovedAtOnce(t *testing.T) {
	t.Parallel()
	const n = 600
	f := newFirstMatchE2E(t)
	f.component("cloud-2", "platform")
	f.ids["cloud-2"] = entityID(t, f.c, f.owner, "/components", "cloud-2")
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(f.ctx)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := conn.Exec(f.ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`insert into component (name, product_id) select 'bar-' || i, (select product_id from component where id = $2) from generate_series(1, $1::int) i`, n, f.ids["panel-9"])
	exec(`insert into property (ts, owner_kind, component_id, property_type_id, value, provenance, source)
		select now(), 'component', id, (select id from property_type where name = 'serial-number'), to_jsonb('SN-' || name), 'observed', 'https' from component where name like 'bar-%'`)
	now := time.Now()
	b := storage.IngestBatch{BatchID: "new", Writer: storage.PushWriter()}
	record := func(service, value, serial string) {
		b.Records = append(b.Records, storage.ServiceRecordWrite{ServiceID: f.ids[service], Key: "ucc-device-id", Value: value, Fields: map[string]string{"serial-number": serial}})
		b.Unmatched = append(b.Unmatched, storage.UnmatchedRecordWrite{ManagedByID: f.ids[service], Key: "ucc-device-id", Value: value, Count: 1, FirstAt: now, LastAt: now})
	}
	for i := range n {
		record("cloud-2", fmt.Sprintf("r-%d", i+1), fmt.Sprintf("SN-bar-%d", i+1))
	}
	if _, err := f.pg.LandBatch(f.ctx, b); err != nil {
		t.Fatal(err)
	}
	f.types(t, f.owner, "SN4")
	f.match(t)

	installer := f.user("installer", grant{role: "operator", scopeKind: "all"})
	list := func() approvalsList {
		var l approvalsList
		mustJSON(t, f.c.do(installer, http.MethodGet, "/approvals?upstream=cloud-2", nil, http.StatusOK), &l)
		return l
	}
	waits := list().Approvals
	if len(waits) != n {
		t.Fatalf("%d proposals wait on the new platform, want %d", len(waits), n)
	}
	for len(waits) > 0 {
		batch := waits[:min(500, len(waits))]
		waits = waits[len(batch):]
		items := make([]map[string]any, len(batch))
		for i, a := range batch {
			items[i] = map[string]any{"id": a.ID}
		}
		var res approvalResults
		mustJSON(t, f.c.do(installer, http.MethodPost, "/approvals:approve", map[string]any{"items": items}, http.StatusOK), &res)
		for _, r := range res.Results {
			if r.Outcome != "approved" {
				t.Fatalf("approving %s: %+v", r.ID, r)
			}
		}
	}
	if left := len(list().Approvals); left != 0 {
		t.Errorf("%d still wait", left)
	}
	if got := f.count(`select count(*) from manages_relationship where upstream_component_id = $1 and by = 'proposal' and ended_at is null`, f.ids["cloud-2"]); got != n {
		t.Errorf("%d links, want %d", got, n)
	}
	// The other service's one still waits.
	if l := f.approvals(t, f.owner); len(l.Approvals) != 1 || l.Approvals[0].Subject.Name != "d1" {
		t.Errorf("%+v wait, want the other service's d1 alone", l.Approvals)
	}
	// A service the caller cannot read is not there.
	panel := f.user("panel-only", grant{role: "component-editor", scopeKind: "component", scopeID: f.ids["panel-9"]})
	f.c.do(panel, http.MethodGet, "/approvals?upstream=cloud-2", nil, http.StatusNotFound)
}
