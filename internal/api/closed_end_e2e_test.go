package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// Every relationship of a row a reader can open is listed (#4472, ADR-4472).
// An end they cannot open is its name and label as plain text, and nothing
// else of it. The room is at one site and everything "far" at another. A role
// at the near site and a role on the room each open the room's parts wherever
// they are (ADR-4464), and nothing else far; a role on just the room's own row
// opens no part at all; a role over everything meets no closed end.
func TestEveryRelationshipIsListedAndAClosedEndIsOnlyItsName(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := seededDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	t.Cleanup(gw.Close)
	srv := httptest.NewServer(api.NewHandler(gw))
	t.Cleanup(srv.Close)
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}
	owner := userWithGrants(t, ctx, dsn, "owner-all", []grant{{role: "owner", scopeKind: "all"}})

	for _, name := range []string{"near-site", "far-site"} {
		c.do(owner, http.MethodPost, "/locations", map[string]any{"name": name, "location_type": "building"}, http.StatusCreated)
	}
	system := func(name, label, at string) {
		c.do(owner, http.MethodPost, "/systems", map[string]any{"name": name, "label": label, "location": at}, http.StatusCreated)
	}
	component := func(name, label, at string) {
		c.do(owner, http.MethodPost, "/components", map[string]any{"name": name, "label": label, "product": "generic-device", "location": at}, http.StatusCreated)
	}
	system("room", "Room", "near-site")
	system("far-sys", "Far Overflow", "far-site")
	component("codec", "Codec", "near-site")
	component("far-mic", "Far Microphone", "far-site")
	component("far-amp", "Far Amplifier", "far-site")
	component("far-pdu", "Far Power Unit", "far-site")
	component("far-screen", "Far Screen", "far-site")
	component("far-server", "Far Server", "far-site")
	component("far-card", "Far Card", "far-site")
	component("far-service", "Far Meetings", "far-site")

	// The codec and the two far parts are in the room: one far part fills a
	// slot, the other none. The far system fills a slot that holds systems.
	for _, name := range []string{"codec", "far-mic", "far-amp"} {
		c.do(owner, http.MethodPut, "/systems/room/members/"+name, nil, http.StatusNoContent)
	}
	c.do(owner, http.MethodPatch, "/systems/room/slots/mic", map[string]any{"quorum": 1}, http.StatusOK)
	c.do(owner, http.MethodPut, "/systems/room/slots/mic/assignments/far-mic", nil, http.StatusNoContent)
	c.do(owner, http.MethodPatch, "/systems/room/slots/overflow", map[string]any{"holds": "systems"}, http.StatusOK)
	c.do(owner, http.MethodPut, "/systems/room/slots/overflow/system-assignments/far-sys", nil, http.StatusNoContent)

	link := func(body map[string]any) {
		c.do(owner, http.MethodPost, "/relationships", body, http.StatusCreated)
	}
	link(map[string]any{"type": "connection", "kind": "power-cord", "upstream": "far-pdu", "upstream_port": "3", "downstream_kind": "component", "downstream": "codec"})
	link(map[string]any{"type": "connection", "kind": "hdmi-cable", "upstream": "codec", "upstream_port": "out1", "downstream_kind": "component", "downstream": "far-screen"})
	link(map[string]any{"type": "manages", "upstream": "far-service", "downstream_kind": "system", "downstream": "room", "key": "ucc-room-id", "value": "far-record-1"})
	link(map[string]any{"type": "manages", "upstream": "codec", "downstream_kind": "system", "downstream": "far-sys", "key": "ucc-room-id", "value": "codec-record-1"})
	c.do(owner, http.MethodPost, "/components/codec/dependencies", map[string]any{"upstream": "far-server", "kind": "host"}, http.StatusCreated)
	c.do(owner, http.MethodPost, "/components/far-card/dependencies", map[string]any{"upstream": "codec", "kind": "host"}, http.StatusCreated)

	// Every far thing's id, none of which a narrow reader may be told.
	ids := map[string]string{}
	for _, name := range []string{"far-mic", "far-amp", "far-pdu", "far-screen", "far-server", "far-card", "far-service"} {
		ids[name] = entityID(t, c, owner, "/components", name)
	}
	ids["far-sys"] = entityID(t, c, owner, "/systems", "far-sys")

	grantOn := func(name, kind, id string) string {
		return userWithGrants(t, ctx, dsn, name, []grant{{role: "viewer", scopeKind: kind, scopeID: id}})
	}
	nearReader := grantOn("near-reader", "location", entityID(t, c, owner, "/locations", "near-site"))
	roomReader := grantOn("room-reader", "system", entityID(t, c, owner, "/systems", "room"))
	rowReader := userWithGrants(t, ctx, dsn, "row-reader", []grant{{role: "viewer", scopeKind: "system", scopeID: entityID(t, c, owner, "/systems", "room"), scopeOp: scope.OpSelf}})

	labels := map[string]string{
		"far-sys": "Far Overflow", "far-mic": "Far Microphone", "far-amp": "Far Amplifier", "far-pdu": "Far Power Unit",
		"far-screen": "Far Screen", "far-server": "Far Server", "far-card": "Far Card", "far-service": "Far Meetings",
		"codec": "Codec",
	}
	ids["codec"] = entityID(t, c, owner, "/components", "codec")

	get := func(tok, path string, out any) string {
		t.Helper()
		raw := c.do(tok, http.MethodGet, path, nil, http.StatusOK)
		if err := json.Unmarshal(raw, out); err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		return string(raw)
	}
	noIDs := func(who, path, raw string, closed []string) {
		t.Helper()
		for _, name := range closed {
			if strings.Contains(raw, ids[name]) {
				t.Errorf("%s: GET %s carries the id of %s, which it cannot open: %s", who, path, name, raw)
			}
		}
	}
	// row is the keys and values of one row of a list, found by the value of one
	// of its fields.
	row := func(rows []map[string]any, field, want string) map[string]any {
		t.Helper()
		for _, r := range rows {
			if r[field] == want {
				return r
			}
		}
		t.Fatalf("no row with %s = %s in %v", field, want, rows)
		return nil
	}
	lacks := func(who, what string, r map[string]any, keys ...string) {
		t.Helper()
		for _, k := range keys {
			if v, ok := r[k]; ok {
				t.Errorf("%s: %s carries %s = %v of an end it cannot open", who, what, k, v)
			}
		}
	}
	names := func(refs []struct{ Name, Label string }) []string {
		out := []string{}
		for _, r := range refs {
			out = append(out, r.Name+"|"+r.Label)
		}
		sort.Strings(out)
		return out
	}
	want := func(who, what string, got []string, ends ...string) {
		t.Helper()
		exp := []string{}
		for _, e := range ends {
			exp = append(exp, e+"|"+labels[e])
		}
		sort.Strings(exp)
		if !slices.Equal(got, exp) {
			t.Errorf("%s: %s = %v, want %v", who, what, got, exp)
		}
	}

	farWired := []string{"far-sys", "far-pdu", "far-screen", "far-server", "far-card", "far-service"}
	for _, r := range []struct {
		who, tok string
		// The rows this reader cannot open.
		closed []string
	}{
		{"a role at the near site", nearReader, farWired},
		{"a role on the room", roomReader, farWired},
		{"a role on just the room", rowReader, append([]string{"codec", "far-mic", "far-amp"}, farWired...)},
		{"a role over everything", owner, nil},
	} {
		isClosed := func(name string) bool { return slices.Contains(r.closed, name) }

		// The system's relationships: its members, its child system and the
		// service that manages it.
		var rels struct {
			Relationships []map[string]any `json:"relationships"`
		}
		raw := get(r.tok, "/systems/room/relationships", &rels)
		noIDs(r.who, "/systems/room/relationships", raw, r.closed)
		for _, end := range []string{"far-sys", "far-mic", "far-amp", "far-service"} {
			got := row(rels.Relationships, "upstream", end)
			if got["upstream_label"] != labels[end] {
				t.Errorf("%s: %s is labelled %v, want %s", r.who, end, got["upstream_label"], labels[end])
			}
			if isClosed(end) {
				lacks(r.who, "the relationship with "+end, got, "upstream_id", "upstream_instance", "upstream_port", "key", "value", "last_reported_at", "missing_since", "match", "presence")
			} else if got["upstream_id"] != ids[end] {
				t.Errorf("%s: %s has upstream_id %v, want %s", r.who, end, got["upstream_id"], ids[end])
			}
		}

		// The codec's, for a reader who can open it.
		if isClosed("codec") {
			c.do(r.tok, http.MethodGet, "/components/codec/relationships", nil, http.StatusNotFound)
		} else {
			// What feeds it, what it feeds, what it manages.
			rels.Relationships = nil // decoding into used maps would keep their keys
			raw = get(r.tok, "/components/codec/relationships", &rels)
			noIDs(r.who, "/components/codec/relationships", raw, r.closed)
			feeds := row(rels.Relationships, "upstream", "far-pdu")
			if isClosed("far-pdu") {
				lacks(r.who, "the cord from far-pdu", feeds, "upstream_id", "upstream_instance", "upstream_port", "port_state")
			} else if feeds["upstream_port"] != "3" {
				t.Errorf("%s: the cord says outlet %v, want 3", r.who, feeds["upstream_port"])
			}
			fed := row(rels.Relationships, "downstream", "far-screen")
			if isClosed("far-screen") {
				lacks(r.who, "the cable to far-screen", fed, "downstream_id", "downstream_instance", "downstream_port")
			}
			if fed["upstream_port"] != "out1" {
				t.Errorf("%s: the codec's own port = %v, want out1", r.who, fed["upstream_port"])
			}
			managed := row(rels.Relationships, "downstream", "far-sys")
			if managed["value"] != "codec-record-1" {
				t.Errorf("%s: the codec's own record = %v, want codec-record-1", r.who, managed["value"])
			}

		}

		// The fleet list carries the same rows.
		rels.Relationships = nil
		raw = get(r.tok, "/relationships", &rels)
		noIDs(r.who, "/relationships", raw, r.closed)
		row(rels.Relationships, "upstream", "far-service")
		if !isClosed("codec") {
			row(rels.Relationships, "downstream", "far-sys")
		}

		// Members.
		var members struct {
			Members []map[string]any `json:"members"`
		}
		raw = get(r.tok, "/systems/room/members", &members)
		noIDs(r.who, "/systems/room/members", raw, r.closed)
		for _, end := range []string{"far-mic", "far-amp"} {
			m := row(members.Members, "component", end)
			if m["component_label"] != labels[end] {
				t.Errorf("%s: member %s is labelled %v, want %s", r.who, end, m["component_label"], labels[end])
			}
			if isClosed(end) {
				lacks(r.who, "member "+end, m, "component_id", "component_health", "system_count", "primary")
			} else if m["component_id"] != ids[end] || m["component_health"] == nil {
				t.Errorf("%s: member %s = %v, want it whole", r.who, end, m)
			}
		}

		// Host links, both ways.
		if !isClosed("codec") {
			var deps struct {
				Upstreams  []map[string]any `json:"upstreams"`
				Dependents []map[string]any `json:"dependents"`
			}
			raw = get(r.tok, "/components/codec/dependencies", &deps)
			noIDs(r.who, "/components/codec/dependencies", raw, r.closed)
			host := row(deps.Upstreams, "upstream", "far-server")
			card := row(deps.Dependents, "component", "far-card")
			if host["upstream_label"] != labels["far-server"] || card["component_label"] != labels["far-card"] {
				t.Errorf("%s: host links %v and %v are not labelled", r.who, host, card)
			}
			if isClosed("far-server") {
				lacks(r.who, "the host", host, "upstream_id")
				lacks(r.who, "the dependent", card, "component_id")
			}

		}

		// Slots name their occupants, those the reader cannot open apart.
		type ref = struct{ Name, Label string }
		var slots struct {
			Slots []struct {
				Name     string
				Assigned int
				To       []string `json:"assigned_to"`
				Unopened []ref    `json:"unopened_occupants"`
			}
		}
		raw = get(r.tok, "/systems/room/slots", &slots)
		noIDs(r.who, "/systems/room/slots", raw, r.closed)
		var health struct {
			Slots []struct {
				Name     string
				Hidden   int
				To       []string `json:"assigned_to"`
				Unopened []ref    `json:"unopened_occupants"`
			}
			Members  []map[string]any
			Unopened []ref `json:"unopened_members"`
		}
		raw = get(r.tok, "/systems/room/health", &health)
		noIDs(r.who, "/systems/room/health", raw, r.closed)
		occupant := map[string]string{"mic": "far-mic", "overflow": "far-sys"}
		for _, s := range slots.Slots {
			end := occupant[s.Name]
			if isClosed(end) {
				want(r.who, "slot "+s.Name+" unopened", names(s.Unopened), end)
				if len(s.To) != 0 {
					t.Errorf("%s: slot %s names %v as open", r.who, s.Name, s.To)
				}
			} else {
				want(r.who, "slot "+s.Name+" unopened", names(s.Unopened))
				if !slices.Equal(s.To, []string{end}) {
					t.Errorf("%s: slot %s assigned_to = %v, want %s", r.who, s.Name, s.To, end)
				}
			}
		}
		for _, s := range health.Slots {
			end := occupant[s.Name]
			if isClosed(end) {
				want(r.who, "health slot "+s.Name+" unopened", names(s.Unopened), end)
			} else {
				want(r.who, "health slot "+s.Name+" unopened", names(s.Unopened))
			}
			if s.Hidden != len(s.Unopened) {
				t.Errorf("%s: health slot %s hidden = %d beside %d names", r.who, s.Name, s.Hidden, len(s.Unopened))
			}
		}
		if len(slots.Slots) != 2 || len(health.Slots) != 2 {
			t.Fatalf("%s: slots = %d and %d, want 2", r.who, len(slots.Slots), len(health.Slots))
		}
		if isClosed("far-amp") {
			// The codec fills no slot either.
			want(r.who, "health unopened_members", names(health.Unopened), "codec", "far-amp")
		} else {
			want(r.who, "health unopened_members", names(health.Unopened))
		}
	}

	// Opening a closed end is still a 404.
	for _, path := range []string{"/components/far-pdu", "/systems/far-sys", "/components/far-screen/relationships"} {
		c.do(nearReader, http.MethodGet, path, nil, http.StatusNotFound)
	}
	c.do(nearReader, http.MethodGet, "/relationships?upstream_kind=component&upstream=far-pdu", nil, http.StatusNotFound)
}
