package api_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// A reader who may read a room sees everything about the components in it,
// and each outside thing that touched one of them by its name and label alone
// (ADR-3633): the root alarm that caused a room component's alarm, and the
// service the values behind it came through. Neither carries its id, its
// alarm's message or times, or anything else of it, on any read that returns
// the alarm.
func TestARoomReaderSeesWhatTouchedItsComponentByNameOverHTTP(t *testing.T) {
	t.Parallel()
	f := newDependencyE2E(t)
	f.c.do(f.owner, http.MethodPost, "/locations", map[string]any{"name": "site-a", "location_type": "building"}, http.StatusCreated)
	f.c.do(f.owner, http.MethodPost, "/locations", map[string]any{"name": "room-a", "location_type": "room", "parent": "site-a"}, http.StatusCreated)
	f.c.do(f.owner, http.MethodPost, "/components", map[string]any{"name": "codec-a", "product": f.display, "location": "room-a"}, http.StatusCreated)
	f.ids["codec-a"] = entityID(t, f.c, f.owner, "/components", "codec-a")
	f.c.do(f.owner, http.MethodPost, "/systems", map[string]any{"name": "sys-a", "location": "room-a"}, http.StatusCreated)
	f.c.do(f.owner, http.MethodPut, "/systems/sys-a/members/codec-a", nil, http.StatusNoContent)
	f.c.do(f.owner, http.MethodPatch, "/components/pdu-1", map[string]any{"label": "Main PDU"}, http.StatusOK)
	roomID := entityID(t, f.c, f.owner, "/locations", "room-a")
	viewer := userWithGrants(t, f.ctx, f.dsn, "room-a-viewer", []grant{{role: "viewer", scopeKind: "location", scopeID: roomID}})
	// An alarm action resolves on the component tier, never through a room
	// grant (#714), so the one who acknowledges and snoozes holds codec-a.
	operator := userWithGrants(t, f.ctx, f.dsn, "codec-a-operator", []grant{{role: "operator", scopeKind: "component", scopeID: f.ids["codec-a"]}})

	f.c.do(f.owner, http.MethodPost, "/components/codec-a/dependencies", depBody("pdu-1", "path", ""), http.StatusCreated)
	rootID := f.stopAnswering("pdu-1", "secret pdu message")
	child := f.stopAnswering("codec-a", "codec unreachable")
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(f.ctx)
	if _, err := conn.Exec(f.ctx, `update alarm set upstream_component_ids = array[$1::uuid] where id = $2`, f.ids["pdu-1"], child); err != nil {
		t.Fatal(err)
	}

	// An alarm is read as a plain map, so a field the server adds to a hidden
	// root or managing service shows up here.
	type alarmMap = map[string]any
	keysOf := func(m map[string]any) []string {
		var out []string
		for k := range m {
			out = append(out, k)
		}
		slices.Sort(out)
		return out
	}
	// check holds one alarm body as the room's readers must see it.
	check := func(where string, raw []byte, a alarmMap) {
		t.Helper()
		for _, leak := range []string{f.ids["pdu-1"], rootID, "secret pdu message"} {
			if strings.Contains(string(raw), leak) {
				t.Errorf("%s: names %q of pdu-1, which the reader cannot open: %s", where, leak, raw)
			}
		}
		if a["caused"] != true {
			t.Errorf("%s: caused = %v, want true", where, a["caused"])
		}
		root, _ := a["root_alarm"].(map[string]any)
		if got := keysOf(root); !slices.Equal(got, []string{"component", "component_label"}) {
			t.Errorf("%s: hidden root carries %v, want only component and component_label", where, got)
		}
		if root["component"] != "pdu-1" || root["component_label"] != "Main PDU" {
			t.Errorf("%s: hidden root = %v, want pdu-1 labelled Main PDU", where, root)
		}
		obs, _ := a["managed_by"].([]any)
		if len(obs) != 1 {
			t.Fatalf("%s: managed_by = %v, want pdu-1 named", where, a["managed_by"])
		}
		o, _ := obs[0].(map[string]any)
		if got := keysOf(o); !slices.Equal(got, []string{"label", "name"}) {
			t.Errorf("%s: hidden managing service carries %v, want only name and label", where, got)
		}
		if o["name"] != "pdu-1" || o["label"] != "Main PDU" {
			t.Errorf("%s: hidden managing service = %v, want pdu-1 labelled Main PDU", where, o)
		}
	}
	listOne := func(tok, path string) ([]byte, alarmMap) {
		t.Helper()
		raw := f.c.do(tok, http.MethodGet, path, nil, http.StatusOK)
		var l struct {
			Alarms []alarmMap `json:"alarms"`
		}
		if err := json.Unmarshal(raw, &l); err != nil {
			t.Fatal(err)
		}
		for _, a := range l.Alarms {
			if a["id"] == child {
				return raw, a
			}
		}
		t.Fatalf("%s: codec-a's alarm %s not in %s", path, child, raw)
		return nil, nil
	}
	one := func(tok, method, path string, body any) ([]byte, alarmMap) {
		t.Helper()
		raw := f.c.do(tok, method, path, body, http.StatusOK)
		var a alarmMap
		if err := json.Unmarshal(raw, &a); err != nil {
			t.Fatal(err)
		}
		return raw, a
	}
	for _, path := range []string{"/components/codec-a/alarms", "/alarms", "/systems/sys-a/alarms"} {
		raw, a := listOne(viewer, path)
		check("viewer GET "+path, raw, a)
	}
	raw, a := one(operator, http.MethodPost, "/components/codec-a/alarms/"+child+":acknowledge", map[string]any{})
	check("operator acknowledge", raw, a)
	raw, a = one(operator, http.MethodPost, "/components/codec-a/alarms/"+child+":snooze", map[string]any{"duration": "1h"})
	check("operator snooze", raw, a)

	// The health of the room's component names its root the same way.
	raw, h := one(viewer, http.MethodGet, "/components/codec-a/health", nil)
	if strings.Contains(string(raw), f.ids["pdu-1"]) || strings.Contains(string(raw), rootID) {
		t.Errorf("health names pdu-1's id: %s", raw)
	}
	if root, _ := h["root_alarm"].(map[string]any); !slices.Equal(keysOf(root), []string{"component", "component_label"}) ||
		root["component"] != "pdu-1" || root["component_label"] != "Main PDU" {
		t.Errorf("health root = %v, want only pdu-1 labelled Main PDU", h["root_alarm"])
	}

	// A reader of both reads the whole root and the managing service's id.
	_, full := listOne(f.owner, "/components/codec-a/alarms")
	root, _ := full["root_alarm"].(map[string]any)
	if root["id"] != rootID || root["component_id"] != f.ids["pdu-1"] || root["message"] != "secret pdu message" || root["component_label"] != "Main PDU" {
		t.Errorf("owner's root = %v, want pdu-1's alarm %s in full", root, rootID)
	}
	if obs, _ := full["managed_by"].([]any); len(obs) != 1 || obs[0].(map[string]any)["id"] != f.ids["pdu-1"] {
		t.Errorf("owner's managed_by = %v, want pdu-1 with its id", full["managed_by"])
	}
}
