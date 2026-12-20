package api_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/collection/probekeys"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// stopAnswering has comp's probe read down, which opens its "Reachability
// lost" alarm at once, and gives that alarm message. One component's alarm
// causes another's only when their rules read the values a defined cause names
// (ADR-3737), so a hand-raised alarm cannot stand in for an outage. It returns
// the alarm's id.
func (f *dependencyE2E) stopAnswering(comp, message string) string {
	f.t.Helper()
	all := scope.Set{All: true}
	if _, err := f.gw.CreateEventRuleBinding(f.ctx, "", "reachability-lost", storage.EventRuleBindingSpec{Component: comp, VariableRead: all,
		Overrides: storage.EventRuleOverrides{FireSustain: new(time.Duration(0))}}, all, all); err != nil && !errors.Is(err, storage.ErrEventRuleBindingExists) {
		f.t.Fatalf("bind reachability-lost to %s: %v", comp, err)
	}
	if err := insertProperties(f.ctx, f.gw, []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: f.ids[comp],
		Key: probekeys.EndpointReachable, Instance: "tcp", Value: "down", TS: time.Now().UTC()}}); err != nil {
		f.t.Fatalf("%s reads down: %v", comp, err)
	}
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		f.t.Fatal(err)
	}
	defer conn.Close(f.ctx)
	var id string
	if err := conn.QueryRow(f.ctx, `update alarm set message = $2 where component_id = $1::uuid and cleared_at is null returning id::text`,
		f.ids[comp], message).Scan(&id); err != nil {
		f.t.Fatalf("%s's reachability alarm: %v", comp, err)
	}
	return id
}

// An alarm explained by an upstream's outage reads as caused over
// HTTP, naming its root alarm (#3100, ADR-2895), and a reader who cannot open
// the root's component reads that component by name alone, with no id or
// message of its alarm (ADR-3633).
func TestACausedAlarmNamesItsRootWithinScopeOverHTTP(t *testing.T) {
	t.Parallel()
	f := newDependencyE2E(t)
	codecOnly := userWithGrants(t, f.ctx, f.dsn, "codec-viewer",
		[]grant{{role: "viewer", scopeKind: "component", scopeID: f.ids["codec-1"]}})
	f.c.do(f.owner, http.MethodPost, "/components/codec-1/dependencies", depBody("pdu-1", "path", ""), http.StatusCreated)
	root := f.stopAnswering("pdu-1", "pdu unreachable")
	f.stopAnswering("codec-1", "codec unreachable")

	type wire struct {
		Alarms []struct {
			Caused    bool `json:"caused"`
			RootAlarm *struct {
				ID          string `json:"id"`
				Component   string `json:"component"`
				ComponentID string `json:"component_id"`
				Message     string `json:"message"`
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
	if !owner.Caused || owner.RootAlarm == nil || owner.RootAlarm.ID != root || owner.RootAlarm.Component != "pdu-1" || owner.RootAlarm.Message != "pdu unreachable" {
		t.Errorf("owner reads %+v, want caused of pdu-1's alarm %s", owner, root)
	}
	scoped := read(codecOnly).Alarms[0]
	if !scoped.Caused || scoped.RootAlarm == nil || scoped.RootAlarm.Component != "pdu-1" ||
		scoped.RootAlarm.ID != "" || scoped.RootAlarm.ComponentID != "" || scoped.RootAlarm.Message != "" {
		t.Errorf("a reader outside pdu-1 reads %+v, want caused by pdu-1 by name alone", scoped)
	}
	var fleet wire
	if err := json.Unmarshal(f.c.do(codecOnly, http.MethodGet, "/alarms", nil, http.StatusOK), &fleet); err != nil {
		t.Fatal(err)
	}
	for _, a := range fleet.Alarms {
		if r := a.RootAlarm; r != nil && (r.ID != "" || r.ComponentID != "" || r.Message != "") {
			t.Errorf("the scoped fleet queue names more than a root's name outside the reader's read: %+v", r)
		}
	}
}

// A caused alarm's suppressed notification never carries its root's name or
// message on the row (#3100): the root is resolved at read time. A reader who
// can open the child but not the root reads the root's component by name
// alone, never its id or its alarm's message (ADR-3633), and a reader of both
// reads the root in full.
func TestASuppressedNotificationNamesItsRootOnlyWithinScopeOverHTTP(t *testing.T) {
	t.Parallel()
	f := newDependencyE2E(t)
	codecOnly := userWithGrants(t, f.ctx, f.dsn, "codec-viewer",
		[]grant{{role: "viewer", scopeKind: "component", scopeID: f.ids["codec-1"]}})
	f.c.do(f.owner, http.MethodPost, "/notification-targets", map[string]any{"name": "ops-chat", "kind": "webhook", "url": "https://hooks.example.com/ops"}, http.StatusCreated)
	f.c.do(f.owner, http.MethodPost, "/action-rules", map[string]any{"name": "page-ops", "on": []string{"raised", "cleared"},
		"when": "severity_rank >= 40", "targets": []string{"ops-chat"}}, http.StatusCreated)
	f.c.do(f.owner, http.MethodPost, "/components/codec-1/dependencies", depBody("pdu-1", "path", ""), http.StatusCreated)
	f.stopAnswering("pdu-1", "secret pdu message")
	child := f.stopAnswering("codec-1", "codec unreachable")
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
		raw := f.c.do(tok, http.MethodGet, "/notifications?alarm="+child, nil, http.StatusOK)
		if strings.Contains(string(raw), f.ids["pdu-1"]) || strings.Contains(string(raw), "secret pdu message") {
			if tok == codecOnly {
				t.Errorf("a reader outside pdu-1 read its id or message on the child's notification: %s", raw)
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
		if n.Status != "suppressed" || n.RootAlarm == nil || n.RootAlarm.Component != "pdu-1" || n.RootAlarm.Message != "" {
			t.Errorf("scoped reader's row = %+v, want suppressed with the root named pdu-1 alone", n)
		}
	}
	for _, n := range read(f.owner).Notifications {
		if n.RootAlarm == nil || n.RootAlarm.Component != "pdu-1" || n.RootAlarm.Message != "secret pdu message" {
			t.Errorf("owner's row = %+v, want the root named pdu-1", n)
		}
	}
}

// A component pulled down only by a caused alarm reads impacted, its root
// named on its health and recorded transition within the reader's scope
// alone (#3102): a reader outside the root's component reads impacted by
// it by name alone, with no id (ADR-3633).
func TestHealthReadsImpactedByItsRootWithinScopeOverHTTP(t *testing.T) {
	t.Parallel()
	f := newDependencyE2E(t)
	codecOnly := userWithGrants(t, f.ctx, f.dsn, "codec-viewer",
		[]grant{{role: "viewer", scopeKind: "component", scopeID: f.ids["codec-1"]}})
	f.c.do(f.owner, http.MethodPost, "/components/codec-1/dependencies", depBody("pdu-1", "power", "2"), http.StatusCreated)
	f.stopAnswering("pdu-1", "pdu dark")
	f.stopAnswering("codec-1", "codec unreachable")
	type root struct {
		ID          string `json:"id"`
		Component   string `json:"component"`
		ComponentID string `json:"component_id"`
	}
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
	scoped := read(codecOnly)
	for _, r := range []*root{scoped.RootAlarm, scoped.Transitions[len(scoped.Transitions)-1].RootAlarm} {
		if r == nil || r.Component != "pdu-1" || r.ID != "" || r.ComponentID != "" {
			t.Errorf("a reader outside pdu-1 reads its root %+v, want pdu-1 by name alone", r)
		}
	}
}
