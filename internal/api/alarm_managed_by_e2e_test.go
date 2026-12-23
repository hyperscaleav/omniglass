package api_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"
)

// An alarm names the services the values came through holding its rule's
// firing, by name and id, over the list and the get (#3633). A reader who may
// not read a service sees its name and not its id (ADR-3869). An id whose
// component is gone is left out and breaks no read.
func TestAnAlarmNamesItsManagingServicesWithinScopeOverHTTP(t *testing.T) {
	t.Parallel()
	f := newDependencyE2E(t)
	readsPanel := userWithGrants(t, f.ctx, f.dsn, "codec-panel-viewer", []grant{
		{role: "viewer", scopeKind: "component", scopeID: f.ids["codec-1"]},
		{role: "viewer", scopeKind: "component", scopeID: f.ids["panel-1"]},
	})
	var raised struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(f.c.do(f.owner, http.MethodPost, "/components/codec-1/alarms",
		map[string]any{"severity": "high", "message": "too many"}, http.StatusCreated), &raised); err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(f.ctx)
	if _, err := conn.Exec(f.ctx, `update alarm set upstream_component_ids = array[$1::uuid, $2::uuid, gen_random_uuid()] where id = $3`,
		f.ids["pdu-1"], f.ids["panel-1"], raised.ID); err != nil {
		t.Fatal(err)
	}

	type wire struct {
		ManagedBy []struct {
			Name string `json:"name"`
			ID   string `json:"id"`
		} `json:"managed_by"`
	}
	type listWire struct {
		Alarms []wire `json:"alarms"`
	}
	names := func(w wire) []string {
		var out []string
		for _, o := range w.ManagedBy {
			out = append(out, o.Name)
		}
		return out
	}
	idOf := func(w wire, name string) string {
		for _, o := range w.ManagedBy {
			if o.Name == name {
				return o.ID
			}
		}
		return "missing"
	}
	check := func(who, tok string, hidden string) {
		t.Helper()
		var l listWire
		if err := json.Unmarshal(f.c.do(tok, http.MethodGet, "/components/codec-1/alarms", nil, http.StatusOK), &l); err != nil || len(l.Alarms) != 1 {
			t.Fatalf("%s: list %v, %v", who, l, err)
		}
		var fleet listWire
		if err := json.Unmarshal(f.c.do(tok, http.MethodGet, "/alarms", nil, http.StatusOK), &fleet); err != nil || len(fleet.Alarms) != 1 {
			t.Fatalf("%s: fleet %v, %v", who, fleet, err)
		}
		for where, w := range map[string]wire{"list": l.Alarms[0], "fleet": fleet.Alarms[0]} {
			if got := names(w); !slices.Equal(got, []string{"panel-1", "pdu-1"}) {
				t.Errorf("%s %s: managed_by names %v, want panel-1 and pdu-1 (the deleted service drops out)", who, where, got)
			}
			for _, name := range []string{"panel-1", "pdu-1"} {
				want := f.ids[name]
				if name == hidden {
					want = ""
				}
				if idOf(w, name) != want {
					t.Errorf("%s %s: %s id %q, want %q", who, where, name, idOf(w, name), want)
				}
			}
		}
	}
	check("owner", f.owner, "")
	check("a reader of panel-1 and codec-1", readsPanel, "pdu-1")
	// The body a write returns for one alarm names them the same way.
	var one wire
	if err := json.Unmarshal(f.c.do(f.owner, http.MethodPost, "/components/codec-1/alarms/"+raised.ID+":acknowledge", map[string]any{}, http.StatusOK), &one); err != nil {
		t.Fatal(err)
	}
	if got := names(one); !slices.Equal(got, []string{"panel-1", "pdu-1"}) {
		t.Errorf("one alarm's body names %v, want panel-1 and pdu-1", got)
	}
}

// The word follows the relationship (#3633): a service that manages the
// alarm's component is listed under managed_by, and one whose values came
// through a schedules relationship under scheduled_by. A service with no row
// to the alarm's owner reads by the rows it has anywhere.
func TestAnAlarmSplitsItsServicesByHowTheyRelate(t *testing.T) {
	t.Parallel()
	f := newDependencyE2E(t)
	f.c.do(f.owner, http.MethodPost, "/systems", map[string]any{"name": "room-1"}, http.StatusCreated)
	f.c.do(f.owner, http.MethodPost, "/relationships", manageComponentBody("panel-1", "p-1", "codec-1"), http.StatusCreated)
	f.c.do(f.owner, http.MethodPost, "/relationships", map[string]any{"type": "schedules", "upstream": "pdu-1",
		"downstream_kind": "system", "downstream": "room-1", "key": "ucc-room-id", "value": "cal-1"}, http.StatusCreated)
	var raised struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(f.c.do(f.owner, http.MethodPost, "/components/codec-1/alarms",
		map[string]any{"severity": "high", "message": "too many"}, http.StatusCreated), &raised); err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(f.ctx)
	if _, err := conn.Exec(f.ctx, `update alarm set upstream_component_ids = array[$1::uuid, $2::uuid] where id = $3`,
		f.ids["pdu-1"], f.ids["panel-1"], raised.ID); err != nil {
		t.Fatal(err)
	}
	type svc struct {
		Name string `json:"name"`
	}
	var l struct {
		Alarms []struct {
			ManagedBy   []svc `json:"managed_by"`
			ScheduledBy []svc `json:"scheduled_by"`
		} `json:"alarms"`
	}
	if err := json.Unmarshal(f.c.do(f.owner, http.MethodGet, "/components/codec-1/alarms", nil, http.StatusOK), &l); err != nil || len(l.Alarms) != 1 {
		t.Fatalf("list %v, %v", l, err)
	}
	a := l.Alarms[0]
	if len(a.ManagedBy) != 1 || a.ManagedBy[0].Name != "panel-1" {
		t.Errorf("managed_by = %v, want panel-1 alone", a.ManagedBy)
	}
	if len(a.ScheduledBy) != 1 || a.ScheduledBy[0].Name != "pdu-1" {
		t.Errorf("scheduled_by = %v, want pdu-1 alone", a.ScheduledBy)
	}
}
