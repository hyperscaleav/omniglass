package api_test

import (
	"encoding/json"
	"net/http"
	"strings"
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

// A consequence's suppressed notification never carries its root's name or
// message on the row (#3100): a reader who can open the child but not the
// root reads it as a consequence of an upstream outage, and a reader of
// both reads the root named, resolved at read time.
func TestASuppressedNotificationNamesItsRootOnlyWithinScopeOverHTTP(t *testing.T) {
	t.Parallel()
	f := newDependencyE2E(t)
	codecOnly := userWithGrants(t, f.ctx, f.dsn, "codec-viewer",
		[]grant{{role: "viewer", scopeKind: "component", scopeID: f.ids["codec-1"]}})
	f.c.do(f.owner, http.MethodPost, "/notification-targets", map[string]any{"name": "ops-chat", "kind": "webhook", "url": "https://hooks.example.com/ops"}, http.StatusCreated)
	f.c.do(f.owner, http.MethodPost, "/action-rules", map[string]any{"name": "page-ops", "on": []string{"raised", "cleared"},
		"when": "severity_rank >= 40", "targets": []string{"ops-chat"}}, http.StatusCreated)
	f.c.do(f.owner, http.MethodPost, "/components/codec-1/dependencies", depBody("pdu-1", "path", ""), http.StatusCreated)
	f.c.do(f.owner, http.MethodPost, "/components/pdu-1/alarms", map[string]any{"severity": "high", "message": "secret pdu message"}, http.StatusCreated)
	var child struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(f.c.do(f.owner, http.MethodPost, "/components/codec-1/alarms",
		map[string]any{"severity": "high", "message": "codec unreachable"}, http.StatusCreated), &child); err != nil {
		t.Fatal(err)
	}
	type wire struct {
		Notifications []struct {
			Status    string `json:"status"`
			LastError string `json:"last_error"`
			RootAlarm *struct {
				Component, Message string
			} `json:"root_alarm"`
		} `json:"notifications"`
	}
	read := func(tok string) wire {
		t.Helper()
		var w wire
		raw := f.c.do(tok, http.MethodGet, "/notifications?alarm="+child.ID, nil, http.StatusOK)
		if strings.Contains(string(raw), "pdu-1") || strings.Contains(string(raw), "secret pdu message") {
			if tok == codecOnly {
				t.Errorf("a reader outside pdu-1 read its name or message on the child's notification: %s", raw)
			}
		}
		if err := json.Unmarshal(raw, &w); err != nil {
			t.Fatal(err)
		}
		if len(w.Notifications) == 0 {
			t.Fatalf("no notification on the child: %s", raw)
		}
		return w
	}
	for _, n := range read(codecOnly).Notifications {
		if n.Status != "suppressed" || n.RootAlarm != nil {
			t.Errorf("scoped reader's row = %+v, want suppressed with no root", n)
		}
	}
	for _, n := range read(f.owner).Notifications {
		if n.RootAlarm == nil || n.RootAlarm.Component != "pdu-1" || n.RootAlarm.Message != "secret pdu message" {
			t.Errorf("owner's row = %+v, want the root named pdu-1", n)
		}
	}
}

// A component pulled down only by a consequence reads impacted, its root
// named on its health and recorded transition within the reader's scope
// alone (#3102): a reader outside the root's component reads impacted with
// no root.
func TestHealthReadsImpactedByItsRootWithinScopeOverHTTP(t *testing.T) {
	t.Parallel()
	f := newDependencyE2E(t)
	codecOnly := userWithGrants(t, f.ctx, f.dsn, "codec-viewer",
		[]grant{{role: "viewer", scopeKind: "component", scopeID: f.ids["codec-1"]}})
	f.c.do(f.owner, http.MethodPost, "/components/codec-1/dependencies", depBody("pdu-1", "power", "2"), http.StatusCreated)
	f.c.do(f.owner, http.MethodPost, "/components/pdu-1/alarms", map[string]any{"severity": "high", "message": "pdu dark"}, http.StatusCreated)
	f.c.do(f.owner, http.MethodPost, "/components/codec-1/alarms", map[string]any{"severity": "high", "message": "codec unreachable"}, http.StatusCreated)
	type root struct{ Component string }
	type wire struct {
		Health      string `json:"health"`
		Cause       string `json:"cause"`
		RootAlarm   *root  `json:"root_alarm"`
		Transitions []struct {
			Cause     string `json:"cause"`
			RootAlarm *root  `json:"root_alarm"`
		} `json:"transitions"`
	}
	read := func(tok string) wire {
		t.Helper()
		var w wire
		if err := json.Unmarshal(f.c.do(tok, http.MethodGet, "/components/codec-1/health", nil, http.StatusOK), &w); err != nil {
			t.Fatal(err)
		}
		if w.Health != "outage" || w.Cause != "impacted" || len(w.Transitions) == 0 || w.Transitions[len(w.Transitions)-1].Cause != "impacted" {
			t.Fatalf("codec-1 health = %+v, want outage, impacted, recorded so", w)
		}
		return w
	}
	if w := read(f.owner); w.RootAlarm == nil || w.RootAlarm.Component != "pdu-1" || w.Transitions[len(w.Transitions)-1].RootAlarm == nil {
		t.Errorf("owner reads %+v, want impacted by pdu-1", w)
	}
	if w := read(codecOnly); w.RootAlarm != nil || w.Transitions[len(w.Transitions)-1].RootAlarm != nil {
		t.Errorf("a reader outside pdu-1 reads its root %+v", w)
	}
}
