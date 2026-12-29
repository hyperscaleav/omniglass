package api_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// TestARecordsMatchOverTheAPI drives what a person reads of a driver's match
// (#3760): why a record is unmatched with what the service says it is, only
// the components the caller may view by name, the line on a link the match
// made, and the refusal of a move that would let the service match more than
// the caller may update.
func TestARecordsMatchOverTheAPI(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newRelationshipE2E(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	line := matchingPlatform(f)
	f.component("cloud", "platform")
	f.ids["cloud"] = entityID(t, f.c, f.owner, "/components", "cloud")
	f.component("panel-2", f.display)
	for _, c := range []string{"panel-1", "panel-2"} {
		id := entityID(t, f.c, f.owner, "/components", c)
		_, err := f.gw.SetProperty(f.ctx, "", "component", id, "serial-number", "", json.RawMessage(`"SN1"`), scope.Set{All: true}, scope.Set{All: true})
		must(err)
	}
	now := time.Now()
	_, err := f.gw.LandBatch(f.ctx, storage.IngestBatch{BatchID: "m1", Writer: storage.PushWriter(),
		Records: []storage.ServiceRecordWrite{{ServiceID: f.ids["cloud"], Key: "ucc-device-id", Value: "d1", Fields: map[string]string{"serial-number": "SN1", "manufacturer": "Acme"},
			Values: []storage.RecordValue{{Name: "icmp-rtt-avg", Metric: true, Value: "12.5"}, {Name: "software-version", Value: "1.0"}}}},
		Unmatched: []storage.UnmatchedRecordWrite{{ManagedByID: f.ids["cloud"], Key: "ucc-device-id", Value: "d1", Count: 1, FirstAt: now, LastAt: now}}})
	must(err)
	_, err = f.gw.MatchRecords(f.ctx)
	must(err)

	type matchView struct {
		Outcome         string                        `json:"outcome"`
		Line            string                        `json:"line"`
		Found           int                           `json:"found"`
		Candidates      []struct{ Name string }       `json:"candidates"`
		DiffersFromLink bool                          `json:"differs_from_link"`
		MatchedOn       struct{ Field, Value string } `json:"matched_on"`
		AlsoOn          []string                      `json:"also_on"`
		AlsoOnCount     int                           `json:"also_on_count"`
		Pending         bool                          `json:"pending"`
	}
	var r struct {
		Records []struct {
			Says   []struct{ Key, Label, Value string } `json:"says"`
			Values []struct {
				Key, Label, Kind, Value, Unit string
				LastObservedAt                time.Time `json:"last_observed_at"`
			} `json:"values"`
			Match *matchView `json:"match"`
		} `json:"records"`
	}
	mustJSON(t, f.c.do(f.owner, http.MethodGet, "/components/cloud/unmatched", nil, http.StatusOK), &r)
	if len(r.Records) != 1 || r.Records[0].Match == nil {
		t.Fatalf("unmatched reads %+v", r)
	}
	if m := r.Records[0].Match; m.Outcome != "several" || m.MatchedOn.Field != "Serial number" || m.MatchedOn.Value != "SN1" || !m.Pending || len(m.Candidates) != 2 || m.Line != line {
		t.Errorf("the owner reads %+v", *m)
	}
	if s := r.Records[0].Says; len(s) != 2 || s[0].Value != "Acme" || s[1].Label != "Serial number" {
		t.Errorf("it says %+v", s)
	}
	for _, v := range r.Records[0].Values {
		if age := time.Since(v.LastObservedAt); age < 0 || age > time.Minute {
			t.Errorf("%s last observed %v ago, want just now", v.Key, age)
		}
	}
	// What it sent and what its driver compares, in order of name.
	var keys []string
	for _, v := range r.Records[0].Values {
		keys = append(keys, v.Key)
	}
	if v := r.Records[0].Values; !slices.Equal(keys, []string{"icmp-rtt-avg", "manufacturer", "serial-number", "software-version"}) ||
		v[0].Kind != "metric" || v[0].Value != "12.5" || v[0].Unit != "ms" || v[0].Label == "" ||
		v[1].Kind != "property" || v[1].Value != "Acme" || v[3].Kind != "property" || v[3].Value != "1.0" {
		t.Errorf("its values read %+v", v)
	}
	// Only someone who can approve a match reads the list, the values it keeps
	// among it: a viewer of the service is refused, and is shown none of them.
	viewer := f.user("cloud-viewer", grant{role: "viewer", scopeKind: "component", scopeID: f.ids["cloud"]}, grant{role: "viewer", scopeKind: "component", scopeID: f.ids["panel-1"]})
	if body := string(f.c.do(viewer, http.MethodGet, "/components/cloud/unmatched", nil, http.StatusForbidden)); strings.Contains(body, "12.5") || strings.Contains(body, "SN1") {
		t.Errorf("a viewer of the service reads %s", body)
	}
	// One who may update the service, and reads one panel, is named that one.
	approver := f.user("cloud-approver", grant{role: "component-editor", scopeKind: "component", scopeID: f.ids["cloud"]}, grant{role: "viewer", scopeKind: "component", scopeID: f.ids["panel-1"]})
	body := f.c.do(approver, http.MethodGet, "/components/cloud/unmatched", nil, http.StatusOK)
	mustJSON(t, body, &r)
	if m := r.Records[0].Match; m.Found != 2 || len(m.Candidates) != 1 || m.Candidates[0].Name != "panel-1" || strings.Contains(string(body), "panel-2") ||
		len(r.Records[0].Values) == 0 {
		t.Errorf("an approver who reads one panel reads %s", body)
	}

	// One panel changes, and the record fits the other alone: it waits, and
	// links once approved.
	_, err = f.gw.SetProperty(f.ctx, "", "component", entityID(t, f.c, f.owner, "/components", "panel-2"), "serial-number", "", json.RawMessage(`"SN2"`), scope.Set{All: true}, scope.Set{All: true})
	must(err)
	_, err = f.gw.MatchRecords(f.ctx)
	must(err)
	mustJSON(t, f.c.do(f.owner, http.MethodGet, "/components/cloud/unmatched", nil, http.StatusOK), &r)
	if m := r.Records[0].Match; m == nil || m.Outcome != "matched" || m.MatchedOn.Value != "SN1" || !m.Pending || m.Line != line {
		t.Errorf("a first match reads %+v", m)
	}
	_, err = storagetest.MatchAndApprove(f.ctx, f.gw)
	must(err)
	var l struct {
		Relationships []struct {
			By    string     `json:"by"`
			Match *matchView `json:"match"`
		} `json:"relationships"`
	}
	mustJSON(t, f.c.do(f.owner, http.MethodGet, "/components/panel-1/relationships", nil, http.StatusOK), &l)
	if len(l.Relationships) != 1 || l.Relationships[0].By != "proposal" || l.Relationships[0].Match != nil {
		t.Errorf("the link reads %+v", l.Relationships)
	}

	// Into a location, the service matches less: allowed. Out again, it matches
	// the whole fleet, which takes update on every system too.
	f.c.do(f.owner, http.MethodPost, "/locations", map[string]any{"name": "north", "location_type": "campus"}, http.StatusCreated)
	mover := f.user("mover", grant{role: "service-mover", scopeKind: "all"})
	f.c.do(f.owner, http.MethodPost, "/components/cloud:move", map[string]any{"location": "north"}, http.StatusOK)
	if got := string(f.c.do(mover, http.MethodPost, "/components/cloud:move", map[string]any{"location": ""}, http.StatusForbidden)); !strings.Contains(got, "system:update") {
		t.Errorf("the refusal does not say what is missing: %s", got)
	}
	f.c.do(f.owner, http.MethodPost, "/components/cloud:move", map[string]any{"location": ""}, http.StatusOK)

	// A second record on panel-1, which d1 is linked to, is shared: the
	// outcome the API sends is one its schema says it can send.
	_, err = f.gw.LandBatch(f.ctx, storage.IngestBatch{BatchID: "m2", Writer: storage.PushWriter(),
		Records:   []storage.ServiceRecordWrite{{ServiceID: f.ids["cloud"], Key: "ucc-device-id", Value: "d2", Fields: map[string]string{"serial-number": "SN1"}}},
		Unmatched: []storage.UnmatchedRecordWrite{{ManagedByID: f.ids["cloud"], Key: "ucc-device-id", Value: "d2", Count: 1, FirstAt: now, LastAt: now}}})
	must(err)
	_, err = f.gw.MatchRecords(f.ctx)
	must(err)
	mustJSON(t, f.c.do(f.owner, http.MethodGet, "/components/cloud/unmatched", nil, http.StatusOK), &r)
	if len(r.Records) != 1 || r.Records[0].Match == nil || r.Records[0].Match.Outcome != "shared" ||
		r.Records[0].Match.MatchedOn.Value != "SN1" || !slices.Equal(r.Records[0].Match.AlsoOn, []string{"d1"}) || r.Records[0].Match.AlsoOnCount != 1 {
		t.Fatalf("the second record reads %+v", r.Records)
	}
	if outcomes := specOutcomes(t); !slices.Contains(outcomes, "shared") {
		t.Errorf("the API sends shared, and its schema says an outcome is one of %v", outcomes)
	}
}

// specOutcomes is what the generated API schema says a match's outcome can be.
func specOutcomes(t *testing.T) []string {
	t.Helper()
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
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("parse openapi.json: %v", err)
	}
	var out []string
	for _, v := range doc.Components.Schemas["RecordMatchBody"].Properties["outcome"].Enum {
		out = append(out, fmt.Sprint(v))
	}
	return out
}

// matchingPlatform makes the platform product, a service whose driver links
// a device record to the component with its serial number, and returns that
// match line.
func matchingPlatform(f *relationshipE2E) string {
	line := `record["serial-number"] == component["serial-number"]`
	f.c.do(f.owner, http.MethodPost, "/drivers", map[string]any{"name": "platform", "label": "Platform", "spec": map[string]any{
		"version": 1, "transport": "https", "inputs": []map[string]any{{"name": "host", "kind": "string", "required": true}},
		"polls": []map[string]any{{"name": "devices", "schedule": map[string]any{"every": "30s"}, "records": "devices", "request": map[string]any{"path": "/devices"},
			"record_key": map[string]any{"key": "ucc-device-id", "extract": map[string]any{"jsonpath": "id"}},
			"emits":      []map[string]any{{"name": "serial-number", "extract": map[string]any{"jsonpath": "sn"}}}}},
		"provides": []map[string]any{{"type": "manages", "instances": "records", "for": "component",
			"record_key": map[string]any{"key": "ucc-device-id"}, "match": []string{line}}}}}, http.StatusCreated)
	f.c.do(f.owner, http.MethodPost, "/products", map[string]any{"name": "platform", "label": "Platform", "kind": "service", "component_type": "generic-device", "driver_id": "platform"}, http.StatusCreated)
	return line
}

// Moving a component under a service that matches lets the service place
// data on it, so it takes component:update on what moves, not only
// component:move. A move out from under it takes nothing more.
func TestMovingAComponentUnderAMatchingServiceTakesUpdate(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newRelationshipE2E(t)
	matchingPlatform(f)
	f.c.do(f.owner, http.MethodPost, "/locations", map[string]any{"name": "north", "location_type": "campus"}, http.StatusCreated)
	f.c.do(f.owner, http.MethodPost, "/locations", map[string]any{"name": "south", "location_type": "campus"}, http.StatusCreated)
	f.component("cloud", "platform")
	f.c.do(f.owner, http.MethodPost, "/components/cloud:move", map[string]any{"location": "north"}, http.StatusOK)
	f.c.do(f.owner, http.MethodPost, "/components/panel-1:move", map[string]any{"location": "south"}, http.StatusOK)
	mover := f.user("mover", grant{role: "component-mover", scopeKind: "all"}, grant{role: "viewer", scopeKind: "all"})
	if got := string(f.c.do(mover, http.MethodPost, "/components/panel-1:move", map[string]any{"location": "north"}, http.StatusForbidden)); !strings.Contains(got, "component:update") {
		t.Errorf("the refusal does not say what is missing: %s", got)
	}
	// Somewhere no service matches, the same mover may move it.
	f.c.do(f.owner, http.MethodPost, "/locations", map[string]any{"name": "east", "location_type": "campus"}, http.StatusCreated)
	f.c.do(mover, http.MethodPost, "/components/panel-1:move", map[string]any{"location": "east"}, http.StatusOK)
	// The owner may move it under the service.
	f.c.do(f.owner, http.MethodPost, "/components/panel-1:move", map[string]any{"location": "north"}, http.StatusOK)
	// And the mover may move it out again.
	f.c.do(mover, http.MethodPost, "/components/panel-1:move", map[string]any{"location": "east"}, http.StatusOK)
}

// A line a service reported about a record nothing links is on no component's
// page yet. It shows on the service's own Logs, its source among the sources to
// pick from, only to someone who may update the service, as the rest of what
// the record sent does (#3820).
func TestAnUnlinkedRecordsLinesShowToWhoMayUpdateTheService(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newRelationshipE2E(t)
	matchingPlatform(f)
	f.component("cloud", "platform")
	cloud := entityID(t, f.c, f.owner, "/components", "cloud")
	now := time.Now()
	key := storage.IdentityKey{Key: "ucc-device-id", Value: "d1"}
	if _, err := f.gw.LandBatch(f.ctx, storage.IngestBatch{BatchID: "l1", Writer: storage.PushWriter(),
		LogLines:  []storage.LogLineWrite{{OwnerKind: "component", OwnerID: cloud, Source: "platform-feed", Message: "the platform's own", TS: now}},
		Unmatched: []storage.UnmatchedRecordWrite{{ManagedByID: cloud, Key: key.Key, Value: key.Value, Count: 1, FirstAt: now, LastAt: now}},
		Fanned: &storage.FannedRows{Writer: storage.FanoutWriter(cloud), LogLines: []storage.LogLineWrite{
			{OwnerKind: "record", UpstreamID: cloud, Source: "device-feed", Message: "the secret of d1", TS: now, Record: &storage.RecordRef{IdentityKey: key}}}}}); err != nil {
		t.Fatal(err)
	}
	reads := func(tok string) string {
		return string(f.c.do(tok, http.MethodGet, "/components/cloud/logs", nil, http.StatusOK))
	}
	viewer := f.user("lines-viewer", grant{role: "viewer", scopeKind: "component", scopeID: cloud})
	editor := f.user("lines-editor", grant{role: "component-editor", scopeKind: "component", scopeID: cloud})
	for who, c := range map[string]struct {
		tok string
		all bool
	}{"a viewer": {viewer, false}, "an editor": {editor, true}, "the owner": {f.owner, true}} {
		body := reads(c.tok)
		if !strings.Contains(body, "the platform's own") {
			t.Errorf("%s does not read the service's own line: %s", who, body)
		}
		if strings.Contains(body, "the secret of d1") != c.all || strings.Contains(body, "device-feed") != c.all {
			t.Errorf("%s reads %s, want the unlinked record's line there: %v", who, body, c.all)
		}
	}
}

// Deleting a service takes history from what it reported on, so someone who may
// not edit all of that is refused, with a count and no name, and the preview
// says the same first (#3820).
func TestDeletingAServiceTakesTheRightToEditWhatLosesHistory(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newRelationshipE2E(t)
	matchingPlatform(f)
	f.component("cloud", "platform")
	f.component("panel-2", f.display)
	cloud := entityID(t, f.c, f.owner, "/components", "cloud")
	now := time.Now()
	fan := &storage.FannedRows{Writer: storage.FanoutWriter(cloud)}
	for i, c := range []string{"panel-1", "panel-2"} {
		key := storage.IdentityKey{Key: "ucc-device-id", Value: fmt.Sprintf("d%d", i)}
		id := entityID(t, f.c, f.owner, "/components", c)
		var rel struct{ ID string }
		mustJSON(t, f.c.do(f.owner, http.MethodPost, "/relationships", map[string]any{"type": "manages", "upstream": "cloud",
			"downstream_kind": "component", "downstream": c, "key": key.Key, "value": key.Value}, http.StatusCreated), &rel)
		fan.Relationships = append(fan.Relationships, rel.ID)
		fan.LogLines = append(fan.LogLines, storage.LogLineWrite{OwnerKind: "component", OwnerID: id, UpstreamID: cloud, Source: "feed", Message: "about " + c, TS: now, Record: &storage.RecordRef{IdentityKey: key}})
	}
	if _, err := f.gw.LandBatch(f.ctx, storage.IngestBatch{BatchID: "h1", Writer: storage.PushWriter(), Fanned: fan}); err != nil {
		t.Fatal(err)
	}
	preview := func(tok string) (p struct {
		Lost    int `json:"components_losing_history"`
		Refusal string
	}) {
		mustJSON(t, f.c.do(tok, http.MethodGet, "/components/cloud:previewDelete", nil, http.StatusOK), &p)
		return p
	}
	const why = "1 component outside your access would lose history. Ask someone who can edit it."
	admin := grant{role: "admin", scopeKind: "component", scopeID: cloud}
	some := f.user("service-admin", admin, grant{role: "admin", scopeKind: "component", scopeID: entityID(t, f.c, f.owner, "/components", "panel-1")})
	if p := preview(some); p.Lost != 2 || p.Refusal != why {
		t.Errorf("the preview reads %+v, want 2 and %q", p, why)
	}
	body := string(f.c.do(some, http.MethodDelete, "/components/cloud", nil, http.StatusForbidden))
	if !strings.Contains(body, why) || strings.Contains(body, "panel-2") {
		t.Errorf("the refusal reads %s, want %q and no name", body, why)
	}
	if logs := string(f.c.do(f.owner, http.MethodGet, "/components/panel-2/logs", nil, http.StatusOK)); !strings.Contains(logs, "about panel-2") {
		t.Errorf("panel-2 lost its history to a refused delete: %s", logs)
	}
	if p := preview(f.owner); p.Lost != 2 || p.Refusal != "" {
		t.Errorf("the owner's preview reads %+v, want 2 and no refusal", p)
	}
	f.c.do(f.owner, http.MethodDelete, "/components/cloud", nil, http.StatusNoContent)
}
