package api_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

type polledRow struct {
	Name           string          `json:"property_type_name"`
	IsSet          bool            `json:"is_set"`
	Value          json.RawMessage `json:"value"`
	DefaultValue   json.RawMessage `json:"default_value"`
	Origin         *originBody     `json:"value_origin"`
	Reconciliation *struct {
		Is       json.RawMessage `json:"is"`
		IsOrigin *originBody     `json:"is_origin"`
	} `json:"reconciliation"`
}

// Once a poll has read a property, the row shows what was read and names the
// poll, the same as its reconciliation block does (#3343). A contract default,
// or no default at all, never stands in front of it. A property nothing has read
// keeps saying so, and one a person set keeps saying that.
func TestAPolledPropertyShowsWhatThePollRead(t *testing.T) {
	t.Parallel()
	r := newOriginRig(t)
	all := scope.Set{All: true}
	if _, err := r.gw.CreateProduct(r.ctx, "", storage.Product{Name: "polled-panel", Label: "Polled panel", Kind: "device"}); err != nil {
		t.Fatalf("create product: %v", err)
	}
	for _, p := range []storage.ProductPropertySpec{
		{PropertyTypeName: "call-state", DefaultValue: json.RawMessage(`"idle"`)},
		{PropertyTypeName: "model-number", DefaultValue: json.RawMessage(`"M-0"`)},
		{PropertyTypeName: "serial-number"},
		{PropertyTypeName: "firmware-version", DefaultValue: json.RawMessage(`"1.0.0"`)},
	} {
		if _, err := r.gw.SetProductProperty(r.ctx, "", "polled-panel", p); err != nil {
			t.Fatalf("contract %s: %v", p.PropertyTypeName, err)
		}
	}
	spec := []byte(`{"version": 1, "transport": "http",
		"inputs": [{"name": "host", "kind": "string", "required": true}],
		"polls": [{"name": "identity", "schedule": {"every": "30s"}, "request": {"path": "/api/info"},
			"emits": [{"name": "call-state", "extract": {"jsonpath": "c"}}, {"name": "serial-number", "extract": {"jsonpath": "s"}},
				{"name": "model-number", "extract": {"jsonpath": "m"}}, {"name": "firmware-version", "extract": {"jsonpath": "f"}}]}]}`)
	if _, err := r.gw.CreateDriver(r.ctx, "", storage.Driver{Name: "polled-panel", Label: "Polled panel", Version: "1.0.0", Spec: spec}); err != nil {
		t.Fatalf("create driver: %v", err)
	}
	product, drv := "polled-panel", "polled-panel"
	if _, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: "panel-1", ProductName: &product}, all, all, all, all, all); err != nil {
		t.Fatalf("create component: %v", err)
	}
	comp := "panel-1"
	if _, err := r.gw.CreateEndpoint(r.ctx, "", storage.EndpointSpec{Driver: &drv, Component: &comp, Inputs: map[string]string{"host": "10.0.0.9"}}, all); err != nil {
		t.Fatalf("attach: %v", err)
	}
	if _, err := r.gw.SetProperty(r.ctx, "", "component", comp, "firmware-version", "", json.RawMessage(`"2.0.0"`), all, all); err != nil {
		t.Fatalf("declare: %v", err)
	}
	r.c.do(r.owner, http.MethodPost, "/telemetry:push", map[string]any{"owner": map[string]any{"kind": "component", "ref": comp}, "source": "http",
		"properties": []map[string]any{
			{"name": "call-state", "value": "active"},
			{"name": "serial-number", "value": "SN-7"},
			{"name": "firmware-version", "value": "3.0.0"},
		}}, http.StatusAccepted)

	rows := func() map[string]polledRow {
		var body struct {
			Properties []polledRow `json:"properties"`
		}
		if err := json.Unmarshal(r.c.do(r.owner, http.MethodGet, "/components/panel-1/properties", nil, http.StatusOK), &body); err != nil {
			t.Fatal(err)
		}
		out := map[string]polledRow{}
		for _, p := range body.Properties {
			out[p.Name] = p
		}
		return out
	}
	var got map[string]polledRow
	waitFor(t, "the polled samples", func() bool {
		got = rows()
		for _, k := range []string{"call-state", "serial-number", "firmware-version"} {
			if rec := got[k].Reconciliation; rec == nil || rec.IsOrigin == nil {
				return false
			}
		}
		return true
	})

	for key, want := range map[string]string{"call-state": `"active"`, "serial-number": `"SN-7"`} {
		p := got[key]
		if p.IsSet || string(p.Value) != want {
			t.Errorf("%s: is_set %v, value %s; want not set and %s", key, p.IsSet, p.Value, want)
		}
		if p.Origin == nil || p.Origin.Kind != "polled" || p.Origin.Summary != "Read by polled-panel's identity poll over http." {
			t.Errorf("%s: value_origin = %+v, want the identity poll", key, p.Origin)
			continue
		}
		if is := p.Reconciliation.IsOrigin; p.Origin.Kind != is.Kind || p.Origin.Summary != is.Summary || string(p.Value) != string(p.Reconciliation.Is) {
			t.Errorf("%s: row and reconciliation disagree: %s %+v / %s %+v", key, p.Value, p.Origin, p.Reconciliation.Is, is)
		}
	}
	if string(got["call-state"].DefaultValue) != `"idle"` {
		t.Errorf("call-state default_value = %s, want it kept", got["call-state"].DefaultValue)
	}
	if p := got["model-number"]; p.IsSet || string(p.Value) != `"M-0"` || p.Origin == nil || p.Origin.Kind != "default" {
		t.Errorf("model-number, never read = %s %+v, want the contract default", p.Value, p.Origin)
	}
	if p := got["firmware-version"]; !p.IsSet || string(p.Value) != `"2.0.0"` || p.Origin == nil || p.Origin.Kind != "declared" {
		t.Errorf("firmware-version, set here = is_set %v %s %+v, want the declared value", p.IsSet, p.Value, p.Origin)
	}
}
