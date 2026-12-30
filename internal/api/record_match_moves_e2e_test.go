package api_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A Deploy grant at a campus may move locations and systems there, and still
// may not move one under a service so that the service's records can land on
// what it may not update (#3760): the move is a 403 that says what is missing,
// and nothing links.
func TestAMoveCannotWidenAServicesMatchPastTheCallersUpdate(t *testing.T) {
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
	line := `record["serial-number"] == component["serial-number"]`
	f.c.do(f.owner, http.MethodPost, "/drivers", map[string]any{"name": "platform", "label": "Platform", "spec": map[string]any{
		"version": 1, "transport": "https", "inputs": []map[string]any{{"name": "host", "kind": "string", "required": true}},
		"polls": []map[string]any{{"name": "devices", "schedule": map[string]any{"every": "30s"}, "records": "devices", "request": map[string]any{"path": "/devices"},
			"record_key": map[string]any{"key": "ucc-device-id", "extract": map[string]any{"jsonpath": "id"}},
			"emits":      []map[string]any{{"name": "serial-number", "extract": map[string]any{"jsonpath": "sn"}}}}},
		"provides": []map[string]any{{"type": "manages", "instances": "records", "for": "component",
			"record_key": map[string]any{"key": "ucc-device-id"}, "match": []string{line}}}}}, http.StatusCreated)
	f.c.do(f.owner, http.MethodPost, "/products", map[string]any{"name": "platform", "label": "Platform", "kind": "service", "component_type": "generic-device", "driver_id": "platform"}, http.StatusCreated)
	for _, l := range [][3]string{{"c1", "campus", ""}, {"ba", "building", "c1"}, {"bb", "building", "c1"}, {"fl", "floor", "bb"}} {
		b := map[string]any{"name": l[0], "location_type": l[1]}
		if l[2] != "" {
			b["parent"] = l[2]
		}
		f.c.do(f.owner, http.MethodPost, "/locations", b, http.StatusCreated)
	}
	f.c.do(f.owner, http.MethodPost, "/components", map[string]any{"name": "cloud", "product": "platform", "location": "ba"}, http.StatusCreated)
	f.c.do(f.owner, http.MethodPost, "/components", map[string]any{"name": "victim", "product": f.display, "location": "fl"}, http.StatusCreated)
	f.c.do(f.owner, http.MethodPost, "/components", map[string]any{"name": "drifter", "product": f.display}, http.StatusCreated)
	f.c.do(f.owner, http.MethodPost, "/systems", map[string]any{"name": "room-c", "location": "bb"}, http.StatusCreated)
	all := scope.Set{All: true}
	must(f.gw.AddMember(f.ctx, "", "room-c", "drifter", all, all, all, all))
	cloud := entityID(t, f.c, f.owner, "/components", "cloud")
	land := func(value, serial string) {
		now := time.Now()
		_, err := f.gw.LandBatch(f.ctx, storage.IngestBatch{BatchID: "m-" + value, Writer: storage.PushWriter(),
			Records:   []storage.ServiceRecordWrite{{ServiceID: cloud, Key: "ucc-device-id", Value: value, Fields: map[string]string{"serial-number": serial}}},
			Unmatched: []storage.UnmatchedRecordWrite{{ManagedByID: cloud, Key: "ucc-device-id", Value: value, Count: 1, FirstAt: now, LastAt: now}}})
		must(err)
	}
	for c, sn := range map[string]string{"victim": "SN1", "drifter": "SN2"} {
		_, err := f.gw.SetProperty(f.ctx, "", "component", entityID(t, f.c, f.owner, "/components", c), "serial-number", "", json.RawMessage(`"`+sn+`"`),
			all, all)
		must(err)
	}
	land("d1", "SN1")
	land("d2", "SN2")
	conn, err := pgx.Connect(f.ctx, f.dsn)
	must(err)
	t.Cleanup(func() { _ = conn.Close(f.ctx) })
	proposed := func() int {
		var n int
		must(conn.QueryRow(f.ctx, `select count(*) from service_record where first_match`).Scan(&n))
		return n
	}
	_, err = f.gw.MatchRecords(f.ctx)
	must(err)
	if n := proposed(); n != 0 {
		t.Fatalf("%d proposals before any move", n)
	}
	// They may move the floor and the system, and change nothing in either.
	at := func(role, kind, name, op string) grant {
		return grant{role: role, scopeKind: kind, scopeID: entityID(t, f.c, f.owner, "/"+kind+"s", name), scopeOp: op}
	}
	tech := f.user("tech", grant{role: "viewer", scopeKind: "all"}, at("deploy", "location", "fl", scope.OpSelf), at("deploy", "location", "ba", scope.OpSelf), at("deploy", "system", "room-c", scope.OpSelf))
	f.c.do(tech, http.MethodPatch, "/components/victim", map[string]any{"label": "x"}, http.StatusForbidden)
	body := f.c.do(tech, http.MethodPost, "/locations/fl:move", map[string]any{"parent": "ba"}, http.StatusForbidden)
	if !strings.Contains(string(body), "it needs component:update") {
		t.Errorf("the refused location move says %s", body)
	}
	f.c.do(tech, http.MethodPost, "/systems/room-c:move", map[string]any{"location": "ba"}, http.StatusForbidden)
	_, err = f.gw.MatchRecords(f.ctx)
	must(err)
	if n := proposed(); n != 0 {
		t.Errorf("%d proposals after the refused moves", n)
	}
	// The same role over the whole campus covers all the service would newly match.
	campus := f.user("campus", at("deploy", "location", "c1", scope.OpSubtree))
	f.c.do(campus, http.MethodPost, "/locations/fl:move", map[string]any{"parent": "ba"}, http.StatusOK)
	f.c.do(campus, http.MethodPost, "/systems/room-c:move", map[string]any{"location": "ba"}, http.StatusOK)
	_, err = f.gw.MatchRecords(f.ctx)
	must(err)
	if n := proposed(); n != 2 {
		t.Errorf("%d proposals after the moves of someone with the role over both, want two", n)
	}
}
