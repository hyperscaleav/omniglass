package api_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"
)

// An alarm names the services that observed the values holding its rule's
// firing, by name and id, over the list and the get (#3633). A reader who may
// not read a service sees its name and not its id, as a value's observed_by
// goes; an id whose component is gone is left out and breaks no read.
func TestAnAlarmNamesItsObservingServicesWithinScopeOverHTTP(t *testing.T) {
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
	if _, err := conn.Exec(f.ctx, `update alarm set observed_by = array[$1::uuid, $2::uuid, gen_random_uuid()] where id = $3`,
		f.ids["pdu-1"], f.ids["panel-1"], raised.ID); err != nil {
		t.Fatal(err)
	}

	type wire struct {
		ObservedBy []struct {
			Name string `json:"name"`
			ID   string `json:"id"`
		} `json:"observed_by"`
	}
	type listWire struct {
		Alarms []wire `json:"alarms"`
	}
	names := func(w wire) []string {
		var out []string
		for _, o := range w.ObservedBy {
			out = append(out, o.Name)
		}
		return out
	}
	idOf := func(w wire, name string) string {
		for _, o := range w.ObservedBy {
			if o.Name == name {
				return o.ID
			}
		}
		return "missing"
	}
	check := func(who, tok string, wantPDU string) {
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
				t.Errorf("%s %s: observed_by names %v, want panel-1 and pdu-1 only (the deleted service drops out)", who, where, got)
			}
			if idOf(w, "pdu-1") != wantPDU {
				t.Errorf("%s %s: pdu-1 id %q, want %q", who, where, idOf(w, "pdu-1"), wantPDU)
			}
			if idOf(w, "panel-1") != f.ids["panel-1"] {
				t.Errorf("%s %s: panel-1 id %q, want %q", who, where, idOf(w, "panel-1"), f.ids["panel-1"])
			}
		}
	}
	check("owner", f.owner, f.ids["pdu-1"])
	check("a reader of panel-1 and codec-1", readsPanel, "")
	// The body a write returns for one alarm names them the same way.
	var one wire
	if err := json.Unmarshal(f.c.do(f.owner, http.MethodPost, "/components/codec-1/alarms/"+raised.ID+":acknowledge", map[string]any{}, http.StatusOK), &one); err != nil {
		t.Fatal(err)
	}
	if got := names(one); !slices.Equal(got, []string{"panel-1", "pdu-1"}) {
		t.Errorf("one alarm's body names %v, want panel-1 and pdu-1", got)
	}
}
