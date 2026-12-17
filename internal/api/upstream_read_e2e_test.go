package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A rule on a display reads the current of the outlet that powers it, over HTTP
// (#3634): a misspelled key is refused when the rule is saved, the preview shows
// when the outlet stopped drawing to a caller who may read the PDU and leaves the
// display out for one who may not, and the outlet dropping raises the alarm on
// the display.
func TestARuleReadsThroughARelationshipOverHTTP(t *testing.T) {
	t.Parallel()
	dsn := seededDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	owner, hash, prefix, err := auth.NewBearerToken()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gw.BootstrapOwner(ctx, storage.OwnerSpec{Username: "root", SecretHash: hash, Prefix: prefix}); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(api.NewHandler(gw))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}
	all := scope.Set{All: true}
	ids := map[string]string{}
	for _, name := range []string{"pdu-1", "disp-1"} {
		made, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: name}, all, all, all, all, all)
		if err != nil {
			t.Fatal(err)
		}
		ids[name] = made.ID
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	// The display's product says it reports power-state, so a rule on it binds there.
	if _, err := conn.Exec(ctx, `insert into product_property (product_id, property_type_id)
		select c.product_id, p.id from component c, property_type p where c.name = 'disp-1' and p.name = 'power-state' on conflict do nothing`); err != nil {
		t.Fatal(err)
	}
	c.do(owner, http.MethodPost, "/relationships", map[string]any{"type": "power", "upstream": "pdu-1", "upstream_instance": "3",
		"downstream_kind": "component", "downstream": "disp-1"}, http.StatusCreated)

	rule := map[string]any{"name": "draws-nothing", "sample_key": "power-state", "severity": "average", "fire_event_type": "rule-fired",
		"fire_criteria": map[string]any{"expr": `value == "on" && upstream.power["outlet-curent"] < 0.2`}}
	refused := string(c.do(owner, http.MethodPost, "/event-rules", rule, http.StatusUnprocessableEntity))
	if !strings.Contains(refused, "outlet-curent") || !strings.Contains(refused, "column") {
		t.Errorf("a misspelled key was refused with %s, want the key and where it is", refused)
	}
	rule["fire_criteria"] = map[string]any{"expr": `value == "on" && upstream.power["outlet-current"] < 0.2`}
	c.do(owner, http.MethodPost, "/event-rules", rule, http.StatusCreated)
	c.do(owner, http.MethodPost, "/event-rules/local/draws-nothing/bindings", map[string]any{"component": "disp-1"}, http.StatusCreated)

	land := func(amps float64, ago time.Duration) {
		t.Helper()
		if err := insertMetrics(ctx, gw, []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: "pdu-1", Key: "outlet-current",
			Instance: "3", Value: amps, TS: time.Now().Add(-ago)}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := insertProperties(ctx, gw, []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: "disp-1", Key: "power-state",
		Value: "on", TS: time.Now().Add(-30 * time.Hour)}}); err != nil {
		t.Fatal(err)
	}
	land(1.2, 30*time.Hour)
	land(0.1, 3*time.Hour)
	land(1.1, 2*time.Hour)

	preview := func(tok string) previewOut {
		t.Helper()
		var out previewOut
		if err := json.Unmarshal(c.do(tok, http.MethodPost, "/event-rules:preview", map[string]any{"name": "draws-nothing"}, http.StatusOK), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	got := preview(owner).transitions()
	if len(got) != 2 || got[0] != (previewSeries{component: "disp-1", kind: "fire"}) || got[1] != (previewSeries{component: "disp-1", kind: "clear"}) {
		t.Errorf("the preview's transitions = %+v, want disp-1 fired and cleared", got)
	}
	dispViewer := setupScopedUser(t, ctx, dsn, "disp-viewer", grantSpec{role: "viewer", scopeKind: "component", scopeID: ids["disp-1"]})
	if p := preview(dispViewer); p.OwnersTotal != 0 || len(p.Owners) != 0 {
		t.Errorf("a caller who may not read the PDU was shown %+v, want no component", p)
	}

	// Someone who may change disp-1 but not read its PDU cannot write criteria of
	// their own that read the PDU: moving the line would tell them its current.
	c.do(owner, http.MethodPost, "/event-rules", map[string]any{"name": "probe", "sample_key": "power-state", "severity": "average",
		"fire_event_type": "rule-fired", "fire_criteria": map[string]any{"expr": `value == "nothing"`}}, http.StatusCreated)
	operator := setupScopedUser(t, ctx, dsn, "disp-operator", grantSpec{role: "operator", scopeKind: "component", scopeID: ids["disp-1"]})
	reads := map[string]any{"expr": `value == "on" && upstream.power["outlet-current"] > 1.0`}
	c.do(operator, http.MethodPost, "/event-rules/local/probe/bindings", map[string]any{"component": "disp-1", "fire_criteria": reads}, http.StatusForbidden)
	var bound struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(c.do(operator, http.MethodPost, "/event-rules/local/probe/bindings", map[string]any{"component": "disp-1"},
		http.StatusCreated), &bound); err != nil {
		t.Fatal(err)
	}
	c.do(operator, http.MethodPatch, "/event-rules/local/probe/bindings/"+bound.ID, map[string]any{"fire_criteria": reads}, http.StatusForbidden)
	c.do(owner, http.MethodPatch, "/event-rules/local/probe/bindings/"+bound.ID, map[string]any{"fire_criteria": reads}, http.StatusOK)

	type alarms struct {
		Alarms []struct {
			RaisedByRule string `json:"raised_by_rule"`
		} `json:"alarms"`
	}
	raised := func() bool {
		var l alarms
		if err := json.Unmarshal(c.do(owner, http.MethodGet, "/components/disp-1/alarms", nil, http.StatusOK), &l); err != nil {
			t.Fatal(err)
		}
		for _, a := range l.Alarms {
			if a.RaisedByRule == "draws-nothing" {
				return true
			}
		}
		return false
	}
	if raised() {
		t.Fatal("an alarm is open while the outlet draws 1.1 A")
	}
	land(0.01, 0)
	if !raised() {
		t.Error("the outlet fell to 0.01 A and no alarm opened on disp-1")
	}
	land(1.0, -time.Second)
	if raised() {
		t.Error("the outlet draws again and the alarm is still open")
	}
}
