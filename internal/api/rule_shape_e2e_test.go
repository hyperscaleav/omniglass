package api_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// One API shape across the event rule kinds (#3329): a criterion is an
// {expr} object and a sustain a Go duration on the rule, on a binding's
// overrides and on an effective rule, whichever tier the rule evaluates; a
// binding's criteria override inherits again on {} and a sustain on null.
func TestEventRuleKindsSpeakOneShape(t *testing.T) {
	t.Parallel()
	f := newStaffingFixture(t)
	c, owner, gw := f.c, f.owner, f.gw
	if err := gw.UpsertStandard(f.ctx, storage.Standard{Name: "sh-std"}); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.SetSystemSlot(f.ctx, "", "standard", "sh-std", storage.SystemSlotSpec{Name: "sensor", Quorum: 1}); err != nil {
		t.Fatal(err)
	}
	calcProduct(t, c, owner, "sh-dev", []string{"builtin/room-temperature"}, nil)

	rules := []struct{ route, name, point, target, expr string }{
		{"/event-rules", "sh-ce", "product", "sh-dev", "value > 30"},
		{"/system-event-rules", "sh-se", "standard", "sh-std", `slot.sensor["signal-state"] == "absent"`},
	}
	type shape struct {
		FireCriteria  map[string]any `json:"fire_criteria"`
		ClearCriteria map[string]any `json:"clear_criteria"`
		FireSustain   any            `json:"fire_sustain"`
		ClearSustain  any            `json:"clear_sustain"`
		FireSeconds   any            `json:"fire_sustain_seconds"`
		CompileError  any            `json:"compile_error"`
	}
	for _, r := range rules {
		body := map[string]any{"name": r.name, "fire_criteria": map[string]any{"expr": r.expr}, "clear_criteria": map[string]any{"expr": "!(" + r.expr + ")"},
			"fire_sustain": "1m30s", "clear_sustain": "500ms", "fire_event_type": "rule-fired"}
		if r.route == "/event-rules" {
			body["sample_key"] = "room-temperature"
		}
		var got shape
		if err := json.Unmarshal(c.do(owner, http.MethodPost, r.route, body, http.StatusCreated), &got); err != nil {
			t.Fatal(err)
		}
		if got.FireCriteria["expr"] != r.expr || got.ClearCriteria["expr"] != "!("+r.expr+")" || got.FireSustain != "1m30s" || got.ClearSustain != "500ms" ||
			got.FireSeconds != nil || got.CompileError != nil {
			t.Errorf("%s: the rule reads back as %+v, want {expr} criteria and duration sustains", r.route, got)
		}

		bindings := r.route + "/local/" + r.name + "/bindings"
		var b struct {
			Address   string `json:"address"`
			Overrides shape  `json:"overrides"`
		}
		if err := json.Unmarshal(c.do(owner, http.MethodPost, bindings, map[string]any{r.point: r.target,
			"fire_criteria": map[string]any{"expr": r.expr}, "fire_sustain": "5s"}, http.StatusCreated), &b); err != nil {
			t.Fatal(err)
		}
		if b.Overrides.FireCriteria["expr"] != r.expr || b.Overrides.FireSustain != "5s" || b.Overrides.FireSeconds != nil {
			t.Errorf("%s: the binding's overrides read %+v, want {expr} and a duration", r.route, b.Overrides)
		}
		var inherited struct {
			Overrides shape `json:"overrides"`
		}
		if err := json.Unmarshal(c.do(owner, http.MethodPatch, bindings+"/"+b.Address, map[string]any{"fire_criteria": map[string]any{},
			"fire_sustain": nil}, http.StatusOK), &inherited); err != nil {
			t.Fatal(err)
		}
		if inherited.Overrides.FireCriteria != nil || inherited.Overrides.FireSustain != nil {
			t.Errorf("%s: after {} and null the binding still overrides %+v", r.route, inherited.Overrides)
		}
	}

	// The effective rule a standard reads speaks the same shape.
	var eff struct {
		Rules []shape `json:"system_event_rules"`
	}
	if err := json.Unmarshal(c.do(owner, http.MethodGet, "/standards/local/sh-std/system-event-rules", nil, http.StatusOK), &eff); err != nil {
		t.Fatal(err)
	}
	if len(eff.Rules) != 1 || eff.Rules[0].FireCriteria["expr"] == nil || eff.Rules[0].FireSustain != "1m30s" {
		t.Errorf("the standard's effective rules read %+v, want {expr} criteria and duration sustains", eff.Rules)
	}
}
