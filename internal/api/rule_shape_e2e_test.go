package api_test

import (
	"time"

	"encoding/json"
	"github.com/hyperscaleav/omniglass/internal/scope"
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
	if _, err := gw.SetSystemSlot(f.ctx, "", "standard", "sh-std", storage.SystemSlotSpec{Name: "sensor", Quorum: new(1)}); err != nil {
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
	// The standard's own, among the shipped rules bound at the platform
	// (#3697).
	own := 0
	for _, r := range eff.Rules {
		if r.FireCriteria["expr"] == nil {
			t.Errorf("a rule reads no {expr}: %+v", r)
		}
		if r.FireSustain == "1m30s" {
			own++
		}
	}
	if len(eff.Rules) != 6 || own != 1 {
		t.Errorf("the standard's effective rules read %+v, want {expr} criteria and duration sustains", eff.Rules)
	}
}

// One preview across the four kinds (#3329): each previews a saved rule by
// name where its bindings reach, or at a point given, and answers one
// envelope (owners judged of total, the cap, truncated) with a row per owner
// by name and uuid. Each rule is bound to one owner; a second owner of the
// same product or standard is reached only by naming it.
func TestEveryRuleKindPreviewsAtAPointOrItsBindings(t *testing.T) {
	t.Parallel()
	f := newStaffingFixture(t)
	c, owner, gw := f.c, f.owner, f.gw
	all := scope.Set{All: true}
	std := "pp-std"
	if err := gw.UpsertStandard(f.ctx, storage.Standard{Name: std}); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.SetSystemSlot(f.ctx, "", "standard", std, storage.SystemSlotSpec{Name: "sensor", Quorum: new(1)}); err != nil {
		t.Fatal(err)
	}
	calcProduct(t, c, owner, "pp-dev", []string{"builtin/room-temperature"}, nil)
	for _, m := range []string{"pp-comp-out", "pp-sys-out"} {
		c.do(owner, http.MethodPost, "/metric-types", map[string]any{"name": m, "data_type": "float"}, http.StatusCreated)
	}
	product := "pp-dev"
	for _, n := range []string{"pp-c1", "pp-c2"} {
		comp, err := gw.CreateComponent(f.ctx, "", storage.ComponentSpec{Name: n, ProductName: &product}, all, all, all, all, all)
		if err != nil {
			t.Fatal(err)
		}
		if err := gw.InsertMetricSamples(f.ctx, storage.PushWriter(), []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: comp.ID,
			Key: "room-temperature", Value: 40, TS: time.Now()}}); err != nil {
			t.Fatal(err)
		}
	}
	for _, n := range []string{"pp-s1", "pp-s2"} {
		if _, err := gw.CreateSystem(f.ctx, "", storage.SystemSpec{Name: n, StandardID: &std}, all, all, all); err != nil {
			t.Fatal(err)
		}
	}
	c.do(owner, http.MethodPost, "/event-rules", map[string]any{"name": "pp-ce", "sample_key": "room-temperature",
		"fire_criteria": map[string]any{"expr": "value > 30"}, "fire_event_type": "rule-fired"}, http.StatusCreated)
	c.do(owner, http.MethodPost, "/system-event-rules", map[string]any{"name": "pp-se", "fire_criteria": map[string]any{"expr": `slot.sensor["signal-state"] == "absent"`},
		"fire_event_type": "rule-fired"}, http.StatusCreated)
	c.do(owner, http.MethodPost, "/calc-rules", map[string]any{"name": "pp-cc", "inputs": []map[string]any{{"alias": "t", "key": "room-temperature"}},
		"reduce": map[string]any{"expr": "max(t)"}, "output_key": "pp-comp-out"}, http.StatusCreated)
	c.do(owner, http.MethodPost, "/system-calc-rules", map[string]any{"name": "pp-sc", "inputs": []map[string]any{{"alias": "t", "key": "room-temperature"}},
		"reduce": map[string]any{"expr": "max(t)"}, "output_key": "pp-sys-out"}, http.StatusCreated)

	kinds := []struct{ route, rule, narrow, bound, other string }{
		{"/event-rules", "pp-ce", "component", "pp-c1", "pp-c2"},
		{"/system-event-rules", "pp-se", "system", "pp-s1", "pp-s2"},
		{"/calc-rules", "pp-cc", "component", "pp-c1", "pp-c2"},
		{"/system-calc-rules", "pp-sc", "system", "pp-s1", "pp-s2"},
	}
	type answer struct {
		Rule         string `json:"rule"`
		OwnersJudged *int   `json:"owners_judged"`
		OwnersTotal  *int   `json:"owners_total"`
		OwnerCap     *int   `json:"owner_cap"`
		Truncated    *bool  `json:"truncated"`
		Owners       []struct {
			Owner   string `json:"owner"`
			OwnerID string `json:"owner_id"`
		} `json:"owners"`
	}
	ask := func(route string, body map[string]any) answer {
		t.Helper()
		var a answer
		if err := json.Unmarshal(c.do(owner, http.MethodPost, route+":preview", body, http.StatusOK), &a); err != nil {
			t.Fatal(err)
		}
		if a.OwnersJudged == nil || a.OwnersTotal == nil || a.OwnerCap == nil || a.Truncated == nil {
			t.Fatalf("%s:preview answers without the envelope: %+v", route, a)
		}
		return a
	}
	bindingAt := map[string]string{}
	for _, k := range kinds {
		var made struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(c.do(owner, http.MethodPost, k.route+"/local/"+k.rule+"/bindings", map[string]any{k.narrow: k.bound}, http.StatusCreated), &made); err != nil || made.ID == "" {
			t.Fatalf("%s: binding create answered no id (%v)", k.route, err)
		}
		bindingAt[k.route] = made.ID
		got := ask(k.route, map[string]any{"name": k.rule})
		if got.Rule != k.rule || len(got.Owners) != 1 || got.Owners[0].Owner != k.bound || got.Owners[0].OwnerID == "" {
			t.Errorf("%s: by its bindings the preview reads %+v, want %s alone", k.route, got, k.bound)
		}
		got = ask(k.route, map[string]any{"name": k.rule, k.narrow: k.other})
		if len(got.Owners) != 1 || got.Owners[0].Owner != k.other {
			t.Errorf("%s: at %s the preview reads %+v", k.route, k.other, got)
		}
	}
	// Each owner reads the rule as its bindings make it (#3333): an owner a
	// binding switches the rule off on is not evaluated, at every kind.
	for _, k := range kinds {
		c.do(owner, http.MethodPost, k.route+"/local/"+k.rule+"/bindings", map[string]any{k.narrow: k.other, "enabled": false}, http.StatusCreated)
		if got := ask(k.route, map[string]any{"name": k.rule, k.narrow: k.other}); len(got.Owners) != 0 || *got.OwnersTotal != 0 {
			t.Errorf("%s: where a binding switches it off the preview reads %+v, want nothing evaluated", k.route, got)
		}
	}
	// A binding's overriding criteria or reduce is the one in force there. An
	// event rule's preview keeps it under criteria the body gives, which stand
	// in for the rule's own as a save would (#4458).
	c.do(owner, http.MethodPatch, "/event-rules/local/pp-ce/bindings/"+bindingAt["/event-rules"], map[string]any{"fire_criteria": map[string]any{"expr": "value > 50"}}, http.StatusOK)
	c.do(owner, http.MethodPatch, "/calc-rules/local/pp-cc/bindings/"+bindingAt["/calc-rules"], map[string]any{"reduce": map[string]any{"expr": "max(t) + 1"}}, http.StatusOK)
	var ev struct {
		Owners []struct {
			Owner   string            `json:"owner"`
			InForce []json.RawMessage `json:"in_force"`
		} `json:"owners"`
	}
	if err := json.Unmarshal(c.do(owner, http.MethodPost, "/event-rules:preview", map[string]any{"name": "pp-ce"}, http.StatusOK), &ev); err != nil {
		t.Fatal(err)
	}
	if len(ev.Owners) != 1 || len(ev.Owners[0].InForce) != 0 {
		t.Errorf("under its binding's value > 50, 40 holds nothing in force; the preview reads %+v", ev.Owners)
	}
	if err := json.Unmarshal(c.do(owner, http.MethodPost, "/event-rules:preview", map[string]any{"name": "pp-ce", "fire_criteria": map[string]any{"expr": "value > 30"}}, http.StatusOK), &ev); err != nil {
		t.Fatal(err)
	}
	if len(ev.Owners) != 1 || len(ev.Owners[0].InForce) != 0 {
		t.Errorf("the body's value > 30 is the rule's, and the binding's value > 50 stays on top; the preview reads %+v", ev.Owners)
	}
	var cc struct {
		Owners []struct {
			Owner string          `json:"owner"`
			Value json.RawMessage `json:"value"`
		} `json:"owners"`
	}
	if err := json.Unmarshal(c.do(owner, http.MethodPost, "/calc-rules:preview", map[string]any{"name": "pp-cc"}, http.StatusOK), &cc); err != nil {
		t.Fatal(err)
	}
	if len(cc.Owners) != 1 || string(cc.Owners[0].Value) != "41" {
		t.Errorf("under its binding's max(t) + 1 the calc preview reads %+v, want 41", cc.Owners)
	}
	// An event rule also binds at a transport, and previews there.
	c.do(owner, http.MethodPost, "/event-rules:preview", map[string]any{"name": "pp-ce", "transport": "icmp"}, http.StatusOK)
	c.do(owner, http.MethodPost, "/event-rules:preview", map[string]any{"name": "pp-ce", "transport": "no-such-transport"}, http.StatusUnprocessableEntity)

	// The component event preview no longer takes a selector of types and
	// components: its body names a point, as every kind's does.
	c.do(owner, http.MethodPost, "/event-rules:preview", map[string]any{"name": "pp-ce", "selector": map[string]any{"components": []string{"pp-c2"}}},
		http.StatusUnprocessableEntity)
}

// Every rule kind answers one API shape (#3333): a create binds at a point of
// its tier in the same write (one the rule does not fit refuses the create
// and leaves no rule), a preview at a point the caller cannot resolve is a
// 422, a calc rule names the variables it reads as every kind does, a preview
// body refuses a field it does not take, and /expressions:validate names a calc
// rule's tier the way the routes do.
func TestEveryRuleKindTakesOneAPIShape(t *testing.T) {
	t.Parallel()
	f := newStaffingFixture(t)
	c, owner, gw := f.c, f.owner, f.gw
	all := scope.Set{All: true}
	std := "os-std"
	if err := gw.UpsertStandard(f.ctx, storage.Standard{Name: std}); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.SetSystemSlot(f.ctx, "", "standard", std, storage.SystemSlotSpec{Name: "sensor", Quorum: new(1)}); err != nil {
		t.Fatal(err)
	}
	calcProduct(t, c, owner, "os-dev", []string{"builtin/room-temperature"}, nil)
	for _, m := range []string{"os-comp-out", "os-sys-out", "os-unfit-out"} {
		c.do(owner, http.MethodPost, "/metric-types", map[string]any{"name": m, "data_type": "float"}, http.StatusCreated)
	}
	product := "os-dev"
	if _, err := gw.CreateComponent(f.ctx, "", storage.ComponentSpec{Name: "os-c1", ProductName: &product}, all, all, all, all, all); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateSystem(f.ctx, "", storage.SystemSpec{Name: "os-s1", StandardID: &std}, all, all, all); err != nil {
		t.Fatal(err)
	}
	c.do(owner, http.MethodPost, "/variables", varReq("os-offset", "float", "platform", "", 1), http.StatusCreated)
	calc := func(name, out string) map[string]any {
		return map[string]any{"name": name, "inputs": []map[string]any{{"alias": "t", "key": "room-temperature"}},
			"reduce": map[string]any{"expr": `max(t) + var["os-offset"]`}, "output_key": out}
	}
	with := func(body map[string]any, k, v string) map[string]any {
		out := map[string]any{k: v}
		for key, val := range body {
			out[key] = val
		}
		return out
	}
	kinds := []struct {
		route, narrow, at string
		body              map[string]any
	}{
		{"/event-rules", "component", "os-c1", map[string]any{"name": "os-ce", "sample_key": "room-temperature",
			"fire_criteria": map[string]any{"expr": "value > 30"}, "fire_event_type": "rule-fired"}},
		{"/system-event-rules", "system", "os-s1", map[string]any{"name": "os-se",
			"fire_criteria": map[string]any{"expr": `slot.sensor["signal-state"] == "absent"`}, "fire_event_type": "rule-fired"}},
		{"/calc-rules", "component", "os-c1", calc("os-cc", "os-comp-out")},
		{"/system-calc-rules", "system", "os-s1", calc("os-sc", "os-sys-out")},
	}
	for _, k := range kinds {
		name := k.body["name"].(string)
		c.do(owner, http.MethodPost, k.route, with(k.body, k.narrow, k.at), http.StatusCreated)
		var bs struct {
			Bindings []json.RawMessage `json:"bindings"`
		}
		if err := json.Unmarshal(c.do(owner, http.MethodGet, k.route+"/local/"+name+"/bindings", nil, http.StatusOK), &bs); err != nil {
			t.Fatal(err)
		}
		if len(bs.Bindings) != 1 {
			t.Errorf("%s: created at %s %s, it holds %d bindings, want 1", k.route, k.narrow, k.at, len(bs.Bindings))
		}
		c.do(owner, http.MethodPost, k.route+":preview", map[string]any{"name": name, k.narrow: "no-such-" + k.narrow}, http.StatusUnprocessableEntity)
	}
	// A point the rule does not fit (a system whose standard declares no
	// slot it reads; a component that reports no input) leaves no rule.
	if _, err := gw.CreateSystem(f.ctx, "", storage.SystemSpec{Name: "os-bare"}, all, all, all); err != nil {
		t.Fatal(err)
	}
	c.do(owner, http.MethodPost, "/system-event-rules", with(map[string]any{"name": "os-se-unfit",
		"fire_criteria": map[string]any{"expr": `slot.sensor["signal-state"] == "absent"`}, "fire_event_type": "rule-fired"}, "system", "os-bare"),
		http.StatusUnprocessableEntity)
	c.do(owner, http.MethodGet, "/system-event-rules/local/os-se-unfit", nil, http.StatusNotFound)
	if _, err := gw.CreateComponent(f.ctx, "", storage.ComponentSpec{Name: "os-bare-c"}, all, all, all, all, all); err != nil {
		t.Fatal(err)
	}
	c.do(owner, http.MethodPost, "/calc-rules", with(calc("os-unfit", "os-unfit-out"), "component", "os-bare-c"), http.StatusUnprocessableEntity)
	c.do(owner, http.MethodGet, "/calc-rules/local/os-unfit", nil, http.StatusNotFound)

	for _, route := range []string{"/calc-rules/local/os-cc", "/system-calc-rules/local/os-sc"} {
		var r struct {
			Variables []string `json:"variables"`
		}
		if err := json.Unmarshal(c.do(owner, http.MethodGet, route, nil, http.StatusOK), &r); err != nil {
			t.Fatal(err)
		}
		if len(r.Variables) != 1 || r.Variables[0] != "os-offset" {
			t.Errorf("%s reads variables %v, want [os-offset]", route, r.Variables)
		}
	}
	c.do(owner, http.MethodPost, "/event-rules:preview", map[string]any{"name": "os-ce", "fire_sustain": "1m"}, http.StatusUnprocessableEntity)

	var chk struct {
		Bindings []struct {
			Name string `json:"name"`
		} `json:"bindings"`
	}
	if err := json.Unmarshal(c.do(owner, http.MethodPost, "/expressions:validate", map[string]any{"site": "calc", "source": "max(t)", "key": "os-sys-out",
		"tier": "system", "inputs": []map[string]any{{"alias": "t", "key": "room-temperature"}}}, http.StatusOK), &chk); err != nil {
		t.Fatal(err)
	}
	members := false
	for _, b := range chk.Bindings {
		members = members || b.Name == "members"
	}
	if !members {
		t.Errorf("a system tier's check binds %+v, want members among them", chk.Bindings)
	}
}
