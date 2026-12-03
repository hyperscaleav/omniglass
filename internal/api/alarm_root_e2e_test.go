package api_test

import (
	"encoding/json"
	"net/http"
	"testing"
)

// An alarm explained by an upstream's outage reads as consequential over
// HTTP, naming its root alarm (#3100, ADR-2895), and a reader who cannot open
// the root's component learns it is a consequence, never which component
// caused it.
func TestAConsequentialAlarmNamesItsRootWithinScopeOverHTTP(t *testing.T) {
	t.Parallel()
	f := newDependencyE2E(t)
	codecOnly := userWithGrants(t, f.ctx, f.dsn, "codec-viewer",
		[]grant{{role: "viewer", scopeKind: "component", scopeID: f.ids["codec-1"]}})
	f.c.do(f.owner, http.MethodPost, "/components/codec-1/dependencies", depBody("pdu-1", "path", ""), http.StatusCreated)
	var root struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(f.c.do(f.owner, http.MethodPost, "/components/pdu-1/alarms",
		map[string]any{"severity": "high", "message": "pdu unreachable"}, http.StatusCreated), &root); err != nil {
		t.Fatal(err)
	}
	f.c.do(f.owner, http.MethodPost, "/components/codec-1/alarms", map[string]any{"severity": "high", "message": "codec unreachable"}, http.StatusCreated)

	type wire struct {
		Alarms []struct {
			Consequential bool `json:"consequential"`
			RootAlarm     *struct {
				ID, Component, Message string
			} `json:"root_alarm"`
		} `json:"alarms"`
	}
	read := func(tok string) wire {
		t.Helper()
		var w wire
		if err := json.Unmarshal(f.c.do(tok, http.MethodGet, "/components/codec-1/alarms", nil, http.StatusOK), &w); err != nil {
			t.Fatal(err)
		}
		if len(w.Alarms) != 1 {
			t.Fatalf("codec alarms = %+v, want one", w)
		}
		return w
	}
	owner := read(f.owner).Alarms[0]
	if !owner.Consequential || owner.RootAlarm == nil || owner.RootAlarm.ID != root.ID || owner.RootAlarm.Component != "pdu-1" || owner.RootAlarm.Message != "pdu unreachable" {
		t.Errorf("owner reads %+v, want consequential of pdu-1's alarm %s", owner, root.ID)
	}
	scoped := read(codecOnly).Alarms[0]
	if !scoped.Consequential || scoped.RootAlarm != nil {
		t.Errorf("a reader outside pdu-1 reads %+v, want consequential with no root named", scoped)
	}
	var fleet wire
	if err := json.Unmarshal(f.c.do(codecOnly, http.MethodGet, "/alarms", nil, http.StatusOK), &fleet); err != nil {
		t.Fatal(err)
	}
	for _, a := range fleet.Alarms {
		if a.RootAlarm != nil {
			t.Errorf("the scoped fleet queue names a root %+v outside the reader's read", a.RootAlarm)
		}
	}
}
