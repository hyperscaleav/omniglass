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
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// calcProduct creates a custom product whose contract declares the given
// keys, each "<namespace>/<name>" (builtin/room-temperature, local/link-status):
// a calc rule binds to a product only for keys it reports (#3256), and a
// shipped product's contract is read-only, so a test that computes on a
// product's components brings its own.
func calcProduct(t *testing.T, c *apiClient, tok, name string, metrics, properties []string) {
	t.Helper()
	c.do(tok, http.MethodPost, "/products", map[string]any{
		"name": name, "label": name, "kind": "device", "component_type": "generic-device",
	}, http.StatusCreated)
	for _, m := range metrics {
		c.do(tok, http.MethodPut, "/products/local/"+name+"/metrics/"+m, map[string]any{}, http.StatusOK)
	}
	for _, p := range properties {
		c.do(tok, http.MethodPut, "/products/local/"+name+"/properties/"+p, map[string]any{}, http.StatusOK)
	}
}

// calcBindingResp is a calc rule binding as the API returns it.
type calcBindingResp struct {
	ID        string `json:"id"`
	Rule      string `json:"rule"`
	Point     string `json:"point"`
	PointName string `json:"point_name"`
	Address   string `json:"address"`
	Overrides struct {
		Enabled *bool `json:"enabled"`
		Reduce  *struct {
			Expr string `json:"expr"`
		} `json:"reduce"`
	} `json:"overrides"`
}

type calcBindingList struct {
	Bindings []calcBindingResp `json:"bindings"`
}

// addresses is the set of binding addresses a list holds.
func (l calcBindingList) addresses() map[string]bool {
	out := map[string]bool{}
	for _, b := range l.Bindings {
		out[b.Address] = true
	}
	return out
}

// calcEffectiveResp is an effective calc rule read: the rules bound to a
// product, standard, component or system as its bindings make them.
type calcEffectiveResp struct {
	CalcRules []struct {
		Rule      string `json:"rule"`
		OutputKey string `json:"output_key"`
		Enabled   bool   `json:"enabled"`
		Reduce    struct {
			Expr string `json:"expr"`
		} `json:"reduce"`
		Fields map[string]struct {
			From      string `json:"from"`
			BindingID string `json:"binding_id"`
		} `json:"fields"`
		BoundVia []string `json:"bound_via"`
	} `json:"calc_rules"`
}

// rule is the effective rule named name, failing the test when absent.
func (e calcEffectiveResp) rule(t *testing.T, name string) (out struct {
	Enabled   bool
	Reduce    string
	FieldFrom map[string]string
	BindingID map[string]string
	BoundVia  []string
}) {
	t.Helper()
	for _, r := range e.CalcRules {
		if r.Rule != name {
			continue
		}
		out.Enabled, out.Reduce, out.BoundVia = r.Enabled, r.Reduce.Expr, r.BoundVia
		out.FieldFrom, out.BindingID = map[string]string{}, map[string]string{}
		for k, f := range r.Fields {
			out.FieldFrom[k], out.BindingID[k] = f.From, f.BindingID
		}
		return out
	}
	t.Fatalf("%s is not among the effective rules %+v", name, e.CalcRules)
	return out
}

// calcStateResp is a calc rule's state: the owners it holds a value on.
type calcStateResp struct {
	Owners []struct {
		Owner string          `json:"owner"`
		Value json.RawMessage `json:"value"`
	} `json:"owners"`
	Total int `json:"total"`
}

// values is the value the rule last computed on each owner, by name.
func (s calcStateResp) values() map[string]string {
	out := map[string]string{}
	for _, o := range s.Owners {
		out[o.Owner] = string(o.Value)
	}
	return out
}

func getJSON[T any](t *testing.T, c *apiClient, tok, path string, want int) T {
	t.Helper()
	var out T
	if err := json.Unmarshal(c.do(tok, http.MethodGet, path, nil, want), &out); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
	return out
}

func sendJSON[T any](t *testing.T, c *apiClient, tok, method, path string, body any, want int) T {
	t.Helper()
	var out T
	if err := json.Unmarshal(c.do(tok, method, path, body, want), &out); err != nil {
		t.Fatalf("decode %s %s: %v", method, path, err)
	}
	return out
}

// auditCount is how many audit rows a resource holds for a verb.
func (f *staffingFixture) auditCount(resource, verb string) int {
	f.t.Helper()
	return f.count(`select count(*) from audit_log where resource = $1 and verb = $2`, resource, verb)
}

// TestCalcRuleBindingAPI drives every component calc rule binding route as each
// kind of caller (#3256), the shape event rule bindings have: binding to a
// component takes component:update over it (an operator scoped to one
// component binds there and nowhere else), to a product product:update with
// an all-scope grant; a binding that does not fit is a 422 naming the key, a
// duplicate a 409; a binding overrides its rule's reduce and enabled and null
// inherits again; the effective reads say where each field came from; two
// rules writing one key cannot be bound where they could meet; every write is
// audited.
func TestCalcRuleBindingAPI(t *testing.T) {
	t.Parallel()
	f := newStaffingFixture(t)
	c, owner := f.c, f.owner
	c.do(owner, http.MethodPost, "/metric-types", map[string]any{"name": "avg-temp", "data_type": "float"}, http.StatusCreated)
	calcProduct(t, c, owner, "cb-thermo", []string{"builtin/room-temperature"}, nil)
	calcProduct(t, c, owner, "cb-plain", nil, nil)
	for _, site := range []string{"cb-site-a", "cb-site-b"} {
		c.do(owner, http.MethodPost, "/locations", map[string]any{"name": site, "location_type": "campus"}, http.StatusCreated)
	}
	for name, spec := range map[string][2]string{"cb-a1": {"cb-thermo", "cb-site-a"}, "cb-a2": {"cb-thermo", "cb-site-a"},
		"cb-b1": {"cb-thermo", "cb-site-b"}, "cb-p1": {"cb-plain", "cb-site-a"}} {
		c.do(owner, http.MethodPost, "/components", map[string]any{"name": name, "product": spec[0], "location": spec[1]}, http.StatusCreated)
	}
	compA1 := entityID(t, c, owner, "/components", "cb-a1")
	viewer := setupAllViewer(t, f.ctx, f.dsn, "cb-viewer")
	// An operator and an admin over one component: component:update there,
	// and nowhere else.
	operator := userWithGrants(t, f.ctx, f.dsn, "cb-operator", []grant{{role: "operator", scopeKind: "component", scopeID: compA1}})
	scopedAdmin := userWithGrants(t, f.ctx, f.dsn, "cb-admin", []grant{{role: "admin", scopeKind: "component", scopeID: compA1}})

	rule := map[string]any{"name": "temp-mean", "inputs": []map[string]any{{"alias": "t", "key": "room-temperature"}},
		"reduce": map[string]any{"expr": "avg(t)"}, "output_key": "avg-temp"}
	c.do(owner, http.MethodPost, "/calc-rules", rule, http.StatusCreated)
	const bindings = "/calc-rules/local/temp-mean/bindings"

	// Writing a binding takes the point's own write permission, and a product
	// binding an all-scope grant: an admin over one component holds
	// product:update, yet a product binding reaches past its scope.
	c.do(viewer, http.MethodPost, bindings, map[string]any{"component": "cb-a1"}, http.StatusForbidden)
	c.do(operator, http.MethodPost, bindings, map[string]any{"product": "cb-thermo"}, http.StatusForbidden)
	c.do(scopedAdmin, http.MethodPost, bindings, map[string]any{"product": "cb-thermo"}, http.StatusForbidden)

	// A component binding is scoped: the operator binds its own component and
	// cannot reach another, which reads as one that does not exist.
	made := sendJSON[calcBindingResp](t, c, operator, http.MethodPost, bindings, map[string]any{"component": "cb-a1"}, http.StatusCreated)
	if made.ID == "" || made.Rule != "temp-mean" || made.Point != "component" || made.PointName != "cb-a1" || made.Address != "component:cb-a1" ||
		made.Overrides.Enabled != nil || made.Overrides.Reduce != nil {
		t.Fatalf("made %+v", made)
	}
	c.do(operator, http.MethodPost, bindings, map[string]any{"component": "cb-b1"}, http.StatusUnprocessableEntity)
	c.do(operator, http.MethodPost, bindings, map[string]any{"component": "cb-a1"}, http.StatusConflict)

	// Exactly one point, of this tier.
	c.do(owner, http.MethodPost, bindings, map[string]any{"product": "cb-thermo", "component": "cb-a2"}, http.StatusUnprocessableEntity)
	c.do(owner, http.MethodPost, bindings, map[string]any{}, http.StatusUnprocessableEntity)
	c.do(owner, http.MethodPost, bindings, map[string]any{"standard": "anything"}, http.StatusUnprocessableEntity)
	c.do(owner, http.MethodPost, bindings, map[string]any{"system": "anything"}, http.StatusUnprocessableEntity)
	c.do(owner, http.MethodPost, bindings, map[string]any{"product": "no-such-product"}, http.StatusUnprocessableEntity)
	c.do(owner, http.MethodPost, "/calc-rules/local/no-such-rule/bindings", map[string]any{"product": "cb-thermo"}, http.StatusNotFound)

	// A binding that does not fit names the key it lacks: a product, or a
	// component, that does not report room-temperature.
	for _, point := range []map[string]any{{"product": "cb-plain"}, {"component": "cb-p1"}} {
		if body := c.do(owner, http.MethodPost, bindings, point, http.StatusUnprocessableEntity); !strings.Contains(string(body), "room-temperature") {
			t.Errorf("an unfit binding to %v: %s, want the key room-temperature named", point, body)
		}
	}

	// The owner binds the product (once) and another component.
	c.do(owner, http.MethodPost, bindings, map[string]any{"product": "cb-thermo"}, http.StatusCreated)
	c.do(owner, http.MethodPost, bindings, map[string]any{"product": "cb-thermo"}, http.StatusConflict)
	c.do(owner, http.MethodPost, bindings, map[string]any{"component": "cb-b1"}, http.StatusCreated)

	// Every rule:read holder lists the bindings; a component binding only on a
	// component the caller reads.
	if got := getJSON[calcBindingList](t, c, viewer, bindings, http.StatusOK).addresses(); len(got) != 3 ||
		!got["product:cb-thermo"] || !got["component:cb-a1"] || !got["component:cb-b1"] {
		t.Fatalf("the viewer lists %v, want the product's and both components'", got)
	}
	if got := getJSON[calcBindingList](t, c, operator, bindings, http.StatusOK).addresses(); len(got) != 2 ||
		!got["product:cb-thermo"] || !got["component:cb-a1"] {
		t.Fatalf("the operator lists %v, want the product's and its own component's, not cb-b1's", got)
	}
	c.do(operator, http.MethodGet, "/calc-rules/local/no-such-rule/bindings", nil, http.StatusNotFound)

	// The effective reads mark each field's source: before any override
	// every field is the rule's, bound through the product, the component or both.
	eff := getJSON[calcEffectiveResp](t, c, viewer, "/products/local/cb-thermo/calc-rules", http.StatusOK).rule(t, "temp-mean")
	if !eff.Enabled || eff.Reduce != "avg(t)" || eff.FieldFrom["enabled"] != "rule" || eff.FieldFrom["reduce"] != "rule" || strings.Join(eff.BoundVia, ",") != "product" {
		t.Errorf("temp-mean on the product: %+v", eff)
	}
	eff = getJSON[calcEffectiveResp](t, c, operator, "/components/cb-a1/calc-rules", http.StatusOK).rule(t, "temp-mean")
	if len(eff.BoundVia) != 2 {
		t.Errorf("temp-mean on cb-a1 is bound via %v, want the product and the component", eff.BoundVia)
	}
	if got := getJSON[calcEffectiveResp](t, c, viewer, "/components/cb-a2/calc-rules", http.StatusOK).rule(t, "temp-mean"); strings.Join(got.BoundVia, ",") != "product" {
		t.Errorf("temp-mean on cb-a2 is bound via %v, want the product alone", got.BoundVia)
	}
	if got := getJSON[calcEffectiveResp](t, c, viewer, "/components/cb-p1/calc-rules", http.StatusOK); len(got.CalcRules) != 0 {
		t.Errorf("cb-p1 is built from no bound product but has %+v", got.CalcRules)
	}
	// A component outside the caller's read scope is a 404, not an empty list.
	c.do(operator, http.MethodGet, "/components/cb-b1/calc-rules", nil, http.StatusNotFound)
	c.do(operator, http.MethodGet, "/components/cb-a2/calc-rules", nil, http.StatusNotFound)

	// An override: the reduce, on a binding the caller may write; the point's
	// permission gates it, and a reduce that does not compile, or does not
	// yield the output's type, is a 422 at body.reduce.expr.
	const a1 = bindings + "/component:cb-a1"
	const prod = bindings + "/product:cb-thermo"
	c.do(viewer, http.MethodPatch, a1, map[string]any{"enabled": false}, http.StatusForbidden)
	c.do(operator, http.MethodPatch, prod, map[string]any{"enabled": false}, http.StatusForbidden)
	c.do(scopedAdmin, http.MethodPatch, prod, map[string]any{"enabled": false}, http.StatusForbidden)
	c.do(scopedAdmin, http.MethodDelete, prod, nil, http.StatusForbidden)
	c.do(operator, http.MethodPatch, bindings+"/component:cb-b1", map[string]any{"enabled": false}, http.StatusNotFound)
	c.do(operator, http.MethodDelete, bindings+"/component:cb-b1", nil, http.StatusNotFound)
	for _, bad := range []string{"nope + t", "t > 1.0", "avg("} {
		var p problem
		if err := json.Unmarshal(c.do(operator, http.MethodPatch, a1, map[string]any{"reduce": map[string]any{"expr": bad}}, http.StatusUnprocessableEntity), &p); err != nil {
			t.Fatal(err)
		}
		if len(p.Errors) != 1 || p.Errors[0].Location != "body.reduce.expr" {
			t.Errorf("an override %q: %+v, want one 422 at body.reduce.expr", bad, p)
		}
	}
	patched := sendJSON[calcBindingResp](t, c, operator, http.MethodPatch, a1, map[string]any{"reduce": map[string]any{"expr": "max(t) + 1.0"}}, http.StatusOK)
	if patched.Overrides.Reduce == nil || patched.Overrides.Reduce.Expr != "max(t) + 1.0" || patched.Overrides.Enabled != nil {
		t.Fatalf("patched %+v, want the reduce overridden and enabled inherited", patched)
	}
	eff = getJSON[calcEffectiveResp](t, c, operator, "/components/cb-a1/calc-rules", http.StatusOK).rule(t, "temp-mean")
	if eff.Reduce != "max(t) + 1.0" || eff.FieldFrom["reduce"] != "component" || eff.BindingID["reduce"] != made.ID || eff.FieldFrom["enabled"] != "rule" {
		t.Errorf("temp-mean on cb-a1 after the override: %+v, want the reduce from the component binding %s", eff, made.ID)
	}
	// The override reaches cb-a1 alone: cb-a2 still reads the rule's.
	if got := getJSON[calcEffectiveResp](t, c, viewer, "/components/cb-a2/calc-rules", http.StatusOK).rule(t, "temp-mean"); got.Reduce != "avg(t)" || got.FieldFrom["reduce"] != "rule" {
		t.Errorf("temp-mean on cb-a2 after cb-a1's override: %+v, want the rule's reduce", got)
	}
	// A rule edit an override no longer fits is refused, naming the binding.
	if body := c.do(owner, http.MethodPatch, "/calc-rules/local/temp-mean", map[string]any{"inputs": []map[string]any{{"alias": "x", "key": "room-temperature"}},
		"reduce": map[string]any{"expr": "avg(x)"}}, http.StatusUnprocessableEntity); !strings.Contains(string(body), "cb-a1") {
		t.Errorf("a rule edit its override no longer fits: %s, want the binding named", body)
	}

	// enabled overrides too, and null inherits
	// again; a patch that changes nothing writes nothing.
	off := sendJSON[calcBindingResp](t, c, operator, http.MethodPatch, a1, map[string]any{"enabled": false}, http.StatusOK)
	if off.Overrides.Enabled == nil || *off.Overrides.Enabled || off.Overrides.Reduce == nil {
		t.Fatalf("patched %+v, want the rule off here and the reduce still overridden", off)
	}
	eff = getJSON[calcEffectiveResp](t, c, operator, "/components/cb-a1/calc-rules", http.StatusOK).rule(t, "temp-mean")
	if eff.Enabled || eff.FieldFrom["enabled"] != "component" {
		t.Errorf("temp-mean on cb-a1 disabled by its binding: %+v", eff)
	}
	updates := f.auditCount("component_calc_rule_binding", "update")
	c.do(operator, http.MethodPatch, a1, map[string]any{"enabled": false}, http.StatusOK)
	if got := f.auditCount("component_calc_rule_binding", "update"); got != updates {
		t.Errorf("a patch that changed nothing wrote %d audit rows", got-updates)
	}
	// An empty reduce object inherits again, as an event rule's {} criteria
	// does; set once more, null inherits it too.
	cleared := sendJSON[calcBindingResp](t, c, operator, http.MethodPatch, a1, map[string]any{"reduce": map[string]any{}}, http.StatusOK)
	if cleared.Overrides.Reduce != nil || cleared.Overrides.Enabled == nil {
		t.Fatalf("patched %+v, want the reduce inherited by {} and enabled still overridden", cleared)
	}
	c.do(operator, http.MethodPatch, a1, map[string]any{"reduce": map[string]any{"expr": "max(t) + 1.0"}}, http.StatusOK)
	inherited := sendJSON[calcBindingResp](t, c, operator, http.MethodPatch, a1, map[string]any{"enabled": nil, "reduce": nil}, http.StatusOK)
	if inherited.Overrides.Enabled != nil || inherited.Overrides.Reduce != nil {
		t.Fatalf("patched %+v, want both inherited again", inherited)
	}
	eff = getJSON[calcEffectiveResp](t, c, operator, "/components/cb-a1/calc-rules", http.StatusOK).rule(t, "temp-mean")
	if !eff.Enabled || eff.Reduce != "avg(t)" || eff.FieldFrom["enabled"] != "rule" || eff.FieldFrom["reduce"] != "rule" {
		t.Errorf("temp-mean on cb-a1 after inheriting again: %+v, want every field the rule's", eff)
	}

	// Two enabled rules writing one key may not be bound where they could meet
	// on one component: the same product, or one at the product and the other
	// at a component of it. The refusal names the other rule.
	c.do(owner, http.MethodPost, "/calc-rules", map[string]any{"name": "temp-other", "inputs": rule["inputs"],
		"reduce": map[string]any{"expr": "max(t)"}, "output_key": "avg-temp"}, http.StatusCreated)
	for _, point := range []map[string]any{{"product": "cb-thermo"}, {"component": "cb-a2"}} {
		if body := c.do(owner, http.MethodPost, "/calc-rules/local/temp-other/bindings", point, http.StatusUnprocessableEntity); !strings.Contains(string(body), "temp-mean") {
			t.Errorf("a second writer bound at %v: %s, want temp-mean named", point, body)
		}
	}

	// A rename moves the address, not the bindings: they hold the rule's uuid.
	c.do(owner, http.MethodPost, "/calc-rules/local/temp-mean:rename", map[string]any{"name": "temp-average"}, http.StatusOK)
	if got := getJSON[calcBindingList](t, c, viewer, "/calc-rules/local/temp-average/bindings", http.StatusOK).addresses(); len(got) != 3 {
		t.Errorf("after a rename the rule lists %v, want its three bindings", got)
	}
	if got := getJSON[calcEffectiveResp](t, c, viewer, "/components/cb-a2/calc-rules", http.StatusOK).rule(t, "temp-average"); strings.Join(got.BoundVia, ",") != "product" {
		t.Errorf("after a rename cb-a2 reads %+v", got)
	}

	// Unbinding: the point's permission gates it, and a binding is gone once.
	const renamed = "/calc-rules/local/temp-average/bindings"
	c.do(viewer, http.MethodDelete, renamed+"/component:cb-a1", nil, http.StatusForbidden)
	c.do(operator, http.MethodDelete, renamed+"/component:cb-a1", nil, http.StatusNoContent)
	c.do(operator, http.MethodDelete, renamed+"/component:cb-a1", nil, http.StatusNotFound)
	c.do(owner, http.MethodDelete, renamed+"/product:cb-plain", nil, http.StatusNotFound)
	c.do(owner, http.MethodDelete, renamed+"/product:cb-thermo", nil, http.StatusNoContent)
	if got := getJSON[calcEffectiveResp](t, c, viewer, "/components/cb-a2/calc-rules", http.StatusOK); len(got.CalcRules) != 0 {
		t.Errorf("cb-a2 still has %+v after its product was unbound", got.CalcRules)
	}

	// Every write is audited under its own resource: three creates, five
	// overrides (the reduce, the enabled, the reduce inherited by {}, the
	// reduce again, both inherited by null), two deletes.
	for verb, want := range map[string]int{"create": 3, "update": 5, "delete": 2} {
		if got := f.auditCount("component_calc_rule_binding", verb); got != want {
			t.Errorf("%d component_calc_rule_binding %s audit rows, want %d", got, verb, want)
		}
	}
	if got := f.auditCount("component_calc_rule", "create"); got != 2 {
		t.Errorf("%d component_calc_rule create audit rows, want 2 (temp-mean and temp-other)", got)
	}
}

// pushTemps lands one room-temperature sample on each named component.
func (f *staffingFixture) pushTemps(temps map[string]float64) {
	f.t.Helper()
	var ws []storage.MetricSampleWrite
	for comp, v := range temps {
		ws = append(ws, storage.MetricSampleWrite{OwnerKind: "component", OwnerID: comp, Key: "room-temperature", Value: v, TS: time.Now()})
	}
	if err := f.gw.InsertMetricSamples(f.ctx, storage.PushWriter(), ws); err != nil {
		f.t.Fatal(err)
	}
}

// tick runs the calc tick: the marks every write left are computed.
func (f *staffingFixture) tick() {
	f.t.Helper()
	if _, err := f.gw.DrainCalcPending(f.ctx, 1000); err != nil {
		f.t.Fatal(err)
	}
}

// TestCalcRuleComputesWhereBound proves a rule computes where its bindings
// reach and nowhere else (#3256): unbound it computes nothing; bound to a
// product it computes on every component of the product and on no other; an
// override on one component changes that component alone, whether it
// rewrites the reduce or turns the rule off; unbinding the product leaves
// the rule computing only where another binding still reaches; deleting the
// rule takes its bindings with it.
func TestCalcRuleComputesWhereBound(t *testing.T) {
	t.Parallel()
	f := newStaffingFixture(t)
	c, owner := f.c, f.owner
	c.do(owner, http.MethodPost, "/metric-types", map[string]any{"name": "avg-temp", "data_type": "float"}, http.StatusCreated)
	calcProduct(t, c, owner, "cc-thermo", []string{"builtin/room-temperature"}, nil)
	calcProduct(t, c, owner, "cc-plain", nil, nil)
	for name, product := range map[string]string{"cc-1": "cc-thermo", "cc-2": "cc-thermo", "cc-3": "cc-thermo", "cc-other": "cc-plain"} {
		c.do(owner, http.MethodPost, "/components", map[string]any{"name": name, "product": product}, http.StatusCreated)
	}
	c.do(owner, http.MethodPost, "/calc-rules", map[string]any{"name": "temp-mean", "inputs": []map[string]any{{"alias": "t", "key": "room-temperature"}},
		"reduce": map[string]any{"expr": "avg(t)"}, "output_key": "avg-temp"}, http.StatusCreated)
	f.pushTemps(map[string]float64{"cc-1": 21, "cc-2": 22, "cc-3": 23, "cc-other": 99})
	const rule, state = "/calc-rules/local/temp-mean", "/calc-rules/local/temp-mean/state"
	values := func() map[string]string {
		t.Helper()
		f.tick()
		return getJSON[calcStateResp](t, c, owner, state, http.StatusOK).values()
	}
	same := func(got, want map[string]string) bool {
		if len(got) != len(want) {
			return false
		}
		for k, v := range want {
			if got[k] != v {
				return false
			}
		}
		return true
	}

	// Unbound: a rule over keys the components hold computes nothing.
	if got := values(); len(got) != 0 {
		t.Fatalf("an unbound rule computed %v", got)
	}

	// Bound to the product: every component of it, and not the one built from
	// another.
	c.do(owner, http.MethodPost, rule+"/bindings", map[string]any{"product": "cc-thermo"}, http.StatusCreated)
	if got, want := values(), map[string]string{"cc-1": "21", "cc-2": "22", "cc-3": "23"}; !same(got, want) {
		t.Fatalf("bound to the product it computes %v, want %v", got, want)
	}

	// An override on cc-2 rewrites its reduce, on cc-3 turns the rule off:
	// each changes that component alone.
	c.do(owner, http.MethodPost, rule+"/bindings", map[string]any{"component": "cc-2", "reduce": map[string]any{"expr": "max(t) + 100.0"}}, http.StatusCreated)
	c.do(owner, http.MethodPost, rule+"/bindings", map[string]any{"component": "cc-3", "enabled": false}, http.StatusCreated)
	if got, want := values(), map[string]string{"cc-1": "21", "cc-2": "122"}; !same(got, want) {
		t.Fatalf("with cc-2 rewritten and cc-3 off it computes %v, want %v", got, want)
	}
	// Turning the override off again computes cc-3 afresh, over the values stored.
	c.do(owner, http.MethodPatch, rule+"/bindings/component:cc-3", map[string]any{"enabled": nil}, http.StatusOK)
	if got, want := values(), map[string]string{"cc-1": "21", "cc-2": "122", "cc-3": "23"}; !same(got, want) {
		t.Fatalf("with cc-3's override cleared it computes %v, want %v", got, want)
	}

	// The rule's own reduce moves every component without an override.
	c.do(owner, http.MethodPatch, rule, map[string]any{"reduce": map[string]any{"expr": "avg(t) * 2.0"}}, http.StatusOK)
	if got, want := values(), map[string]string{"cc-1": "42", "cc-2": "122", "cc-3": "46"}; !same(got, want) {
		t.Fatalf("after the rule's reduce changed it computes %v, want %v (cc-2 keeps its override)", got, want)
	}

	// Unbound from the product, it computes only where another binding reaches.
	c.do(owner, http.MethodDelete, rule+"/bindings/product:cc-thermo", nil, http.StatusNoContent)
	if got, want := values(), map[string]string{"cc-2": "122", "cc-3": "46"}; !same(got, want) {
		t.Fatalf("with the product unbound it computes %v, want %v", got, want)
	}
	if got := getJSON[calcEffectiveResp](t, c, owner, "/components/cc-1/calc-rules", http.StatusOK); len(got.CalcRules) != 0 {
		t.Errorf("cc-1 still has %+v after its product was unbound", got.CalcRules)
	}

	// Deleting the rule takes its bindings.
	c.do(owner, http.MethodDelete, rule, nil, http.StatusNoContent)
	c.do(owner, http.MethodGet, rule+"/bindings", nil, http.StatusNotFound)
	if n := f.count(`select count(*) from component_calc_rule_binding`); n != 0 {
		t.Errorf("%d bindings outlive their rule", n)
	}
	if got := getJSON[calcEffectiveResp](t, c, owner, "/components/cc-2/calc-rules", http.StatusOK); len(got.CalcRules) != 0 {
		t.Errorf("cc-2 still has %+v after its rule was deleted", got.CalcRules)
	}
}

// TestSystemCalcRuleBindingAPI drives the system tier's binding routes (#3256):
// a standard binding takes standard:update with an all-scope grant, a system
// binding system:update over that system; a rule reading its members' keys
// needs slots to read them from (a 422 naming the key); an overriding reduce
// reads every member, so it takes component:read over each of them (a 403);
// the effective reads, the audit rows and the compute follow the component
// tier's, with the standard in the product's place.
func TestSystemCalcRuleBindingAPI(t *testing.T) {
	t.Parallel()
	f := newStaffingFixture(t)
	c, owner, gw := f.c, f.owner, f.gw
	all := scope.Set{All: true}
	c.do(owner, http.MethodPost, "/metric-types", map[string]any{"name": "room-max-temp", "data_type": "float"}, http.StatusCreated)
	for _, std := range []string{"cs-std", "cs-bare"} {
		if err := gw.UpsertStandard(f.ctx, storage.Standard{Name: std}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := gw.SetSystemSlot(f.ctx, "", "standard", "cs-std", storage.SystemSlotSpec{Name: "sensor", Quorum: new(1)}); err != nil {
		t.Fatal(err)
	}
	var roomA string
	for name, std := range map[string]string{"cs-room-a": "cs-std", "cs-room-b": "cs-std", "cs-bare-room": "cs-bare"} {
		std := std
		s, err := gw.CreateSystem(f.ctx, "", storage.SystemSpec{Name: name, StandardID: &std}, all, all, all)
		if err != nil {
			t.Fatal(err)
		}
		if name == "cs-room-a" {
			roomA = s.ID
		}
	}
	// A sensor in each of the two rooms.
	for sys, comp := range map[string]string{"cs-room-a": "cs-sensor-a", "cs-room-b": "cs-sensor-b"} {
		if _, err := gw.CreateComponent(f.ctx, "", storage.ComponentSpec{Name: comp}, all, all, all, all, all); err != nil {
			t.Fatal(err)
		}
		if err := gw.AssignSlot(f.ctx, "", sys, "sensor", comp, all, all, all, all); err != nil {
			t.Fatal(err)
		}
	}
	viewer := setupAllViewer(t, f.ctx, f.dsn, "cs-viewer")
	// Over one room alone: system:update there, and no read of its sensor.
	deployer := userWithGrants(t, f.ctx, f.dsn, "cs-deployer", []grant{{role: "deploy", scopeKind: "system", scopeID: roomA, scopeOp: scope.OpSelf}})
	scopedAdmin := userWithGrants(t, f.ctx, f.dsn, "cs-admin", []grant{{role: "admin", scopeKind: "system", scopeID: roomA}})

	rule := map[string]any{"name": "room-max", "inputs": []map[string]any{{"alias": "t", "key": "room-temperature"}},
		"reduce": map[string]any{"expr": "max(t)"}, "output_key": "room-max-temp"}
	c.do(viewer, http.MethodPost, "/system-calc-rules", rule, http.StatusForbidden)
	c.do(owner, http.MethodPost, "/system-calc-rules", rule, http.StatusCreated)
	// The two catalogs are separate: a system rule is no component rule.
	c.do(owner, http.MethodGet, "/calc-rules/local/room-max", nil, http.StatusNotFound)
	c.do(owner, http.MethodPost, "/calc-rules/local/room-max/bindings", map[string]any{"component": "cs-sensor-a"}, http.StatusNotFound)
	const bindings = "/system-calc-rules/local/room-max/bindings"

	// Permission and scope.
	c.do(viewer, http.MethodPost, bindings, map[string]any{"system": "cs-room-a"}, http.StatusForbidden)
	c.do(deployer, http.MethodPost, bindings, map[string]any{"standard": "cs-std"}, http.StatusForbidden)
	c.do(scopedAdmin, http.MethodPost, bindings, map[string]any{"standard": "cs-std"}, http.StatusForbidden)
	c.do(deployer, http.MethodPost, bindings, map[string]any{"system": "cs-room-b"}, http.StatusUnprocessableEntity)

	// An overriding reduce on a system binding reads every member, so the
	// deployer, who reads the room and not its sensor, is refused it on create
	// and on patch; the overrides that read no member it may set.
	c.do(deployer, http.MethodPost, bindings, map[string]any{"system": "cs-room-a", "reduce": map[string]any{"expr": "max(t) + 1.0"}}, http.StatusForbidden)
	made := sendJSON[calcBindingResp](t, c, deployer, http.MethodPost, bindings, map[string]any{"system": "cs-room-a", "enabled": false}, http.StatusCreated)
	if made.Point != "system" || made.PointName != "cs-room-a" || made.Address != "system:cs-room-a" || made.Overrides.Enabled == nil || *made.Overrides.Enabled {
		t.Fatalf("made %+v", made)
	}
	const roomABinding = bindings + "/system:cs-room-a"
	c.do(deployer, http.MethodPost, bindings, map[string]any{"system": "cs-room-a"}, http.StatusConflict)
	c.do(deployer, http.MethodPatch, roomABinding, map[string]any{"reduce": map[string]any{"expr": "max(t) + 1.0"}}, http.StatusForbidden)
	c.do(deployer, http.MethodPatch, roomABinding, map[string]any{"enabled": nil}, http.StatusOK)
	// The owner reads every member: the same override is taken.
	c.do(owner, http.MethodPatch, roomABinding, map[string]any{"reduce": map[string]any{"expr": "max(t) + 1.0"}}, http.StatusOK)
	c.do(owner, http.MethodPatch, roomABinding, map[string]any{"reduce": nil}, http.StatusOK)

	// Exactly one point, of this tier; a binding that does not fit names the
	// key: a standard, or a system, that declares no slot for a member to fill.
	c.do(owner, http.MethodPost, bindings, map[string]any{"standard": "cs-std", "system": "cs-room-b"}, http.StatusUnprocessableEntity)
	c.do(owner, http.MethodPost, bindings, map[string]any{}, http.StatusUnprocessableEntity)
	c.do(owner, http.MethodPost, bindings, map[string]any{"product": "anything"}, http.StatusUnprocessableEntity)
	c.do(owner, http.MethodPost, bindings, map[string]any{"standard": "no-such-standard"}, http.StatusUnprocessableEntity)
	for _, point := range []map[string]any{{"standard": "cs-bare"}, {"system": "cs-bare-room"}} {
		if body := c.do(owner, http.MethodPost, bindings, point, http.StatusUnprocessableEntity); !strings.Contains(string(body), "room-temperature") {
			t.Errorf("an unfit binding to %v: %s, want the key room-temperature named", point, body)
		}
	}
	c.do(owner, http.MethodPost, bindings, map[string]any{"standard": "cs-std"}, http.StatusCreated)
	c.do(owner, http.MethodPost, bindings, map[string]any{"standard": "cs-std"}, http.StatusConflict)
	c.do(owner, http.MethodPost, bindings, map[string]any{"system": "cs-room-b"}, http.StatusCreated)

	// The lists: a system binding only on a system the caller reads.
	if got := getJSON[calcBindingList](t, c, viewer, bindings, http.StatusOK).addresses(); len(got) != 3 ||
		!got["standard:cs-std"] || !got["system:cs-room-a"] || !got["system:cs-room-b"] {
		t.Fatalf("the viewer lists %v, want the standard's and both systems'", got)
	}
	if got := getJSON[calcBindingList](t, c, deployer, bindings, http.StatusOK).addresses(); len(got) != 2 || !got["standard:cs-std"] || !got["system:cs-room-a"] {
		t.Fatalf("the deployer lists %v, want the standard's and its own system's, not cs-room-b's", got)
	}

	// The effective reads, and where each field came from.
	eff := getJSON[calcEffectiveResp](t, c, viewer, "/standards/local/cs-std/system-calc-rules", http.StatusOK).rule(t, "room-max")
	if !eff.Enabled || eff.Reduce != "max(t)" || eff.FieldFrom["reduce"] != "rule" || strings.Join(eff.BoundVia, ",") != "standard" {
		t.Errorf("room-max on the standard: %+v", eff)
	}
	roomB := sendJSON[calcBindingResp](t, c, owner, http.MethodPatch, bindings+"/system:cs-room-b", map[string]any{"reduce": map[string]any{"expr": "max(t) + 100.0"}}, http.StatusOK)
	eff = getJSON[calcEffectiveResp](t, c, viewer, "/systems/cs-room-b/system-calc-rules", http.StatusOK).rule(t, "room-max")
	if eff.Reduce != "max(t) + 100.0" || eff.FieldFrom["reduce"] != "system" || eff.BindingID["reduce"] != roomB.ID || len(eff.BoundVia) != 2 {
		t.Errorf("room-max on cs-room-b: %+v, want the reduce from its system binding %s, bound via the standard and the system", eff, roomB.ID)
	}
	if eff = getJSON[calcEffectiveResp](t, c, deployer, "/systems/cs-room-a/system-calc-rules", http.StatusOK).rule(t, "room-max"); eff.Reduce != "max(t)" || eff.FieldFrom["reduce"] != "rule" {
		t.Errorf("room-max on cs-room-a: %+v, want the rule's reduce", eff)
	}
	c.do(deployer, http.MethodGet, "/systems/cs-room-b/system-calc-rules", nil, http.StatusNotFound)

	// A second writer of the key may not be bound where it could meet this one.
	c.do(owner, http.MethodPost, "/system-calc-rules", map[string]any{"name": "room-other", "inputs": rule["inputs"],
		"reduce": map[string]any{"expr": "min(t)"}, "output_key": "room-max-temp"}, http.StatusCreated)
	for _, point := range []map[string]any{{"standard": "cs-std"}, {"system": "cs-room-a"}} {
		if body := c.do(owner, http.MethodPost, "/system-calc-rules/local/room-other/bindings", point, http.StatusUnprocessableEntity); !strings.Contains(string(body), "room-max") {
			t.Errorf("a second writer bound at %v: %s, want room-max named", point, body)
		}
	}

	// It computes where bound: the standard's two rooms, cs-room-b by its own
	// override.
	f.pushTemps(map[string]float64{"cs-sensor-a": 20, "cs-sensor-b": 40})
	f.tick()
	got := getJSON[calcStateResp](t, c, owner, "/system-calc-rules/local/room-max/state", http.StatusOK).values()
	if len(got) != 2 || got["cs-room-a"] != "20" || got["cs-room-b"] != "140" {
		t.Errorf("room-max computes %v, want 20 on cs-room-a and 140 on cs-room-b (its override)", got)
	}

	// Unbinding.
	c.do(viewer, http.MethodDelete, roomABinding, nil, http.StatusForbidden)
	c.do(deployer, http.MethodDelete, bindings+"/standard:cs-std", nil, http.StatusForbidden)
	c.do(scopedAdmin, http.MethodDelete, bindings+"/standard:cs-std", nil, http.StatusForbidden)
	c.do(deployer, http.MethodDelete, roomABinding, nil, http.StatusNoContent)
	c.do(deployer, http.MethodDelete, roomABinding, nil, http.StatusNotFound)
	c.do(owner, http.MethodDelete, bindings+"/standard:cs-std", nil, http.StatusNoContent)
	f.tick()
	got = getJSON[calcStateResp](t, c, owner, "/system-calc-rules/local/room-max/state", http.StatusOK).values()
	if len(got) != 1 || got["cs-room-b"] != "140" {
		t.Errorf("with the standard unbound room-max computes %v, want cs-room-b alone", got)
	}

	// Audit: three creates (the deployer's, the standard's, cs-room-b's), four
	// overrides that changed something (the deployer's enabled cleared, the
	// owner's reduce set and cleared, cs-room-b's reduce), two deletes; the
	// refused writes left none.
	for verb, want := range map[string]int{"create": 3, "update": 4, "delete": 2} {
		if got := f.auditCount("system_calc_rule_binding", verb); got != want {
			t.Errorf("%d system_calc_rule_binding %s audit rows, want %d", got, verb, want)
		}
	}
	if got := f.auditCount("system_calc_rule", "create"); got != 2 {
		t.Errorf("%d system_calc_rule create audit rows, want 2", got)
	}
}

// TestCalcBindingReduceReadsVariablesWhereItComputes holds an overriding reduce
// that reads a cascaded variable to the caller's variable read over where it
// computes (#3255, #3256): a binding on one component takes variable:read
// over that component (a caller without it is refused a reduce that reads one,
// and may still set the overrides that read none); a variable no row holds is
// a 422; the owner's override computes with the variable's value.
func TestCalcBindingReduceReadsVariablesWhereItComputes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := seededDSN(t)
	// A role that may update a component and read nothing of variables, in
	// place before the server loads its roles.
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, `insert into role (name, official, permissions, inherits) values ('cv-binder', false, $1, '{}')`,
		[]string{"rule:read", "component:read", "component:update"}); err != nil {
		t.Fatal(err)
	}
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	srv := httptest.NewServer(api.NewHandler(gw))
	t.Cleanup(srv.Close)
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}
	owner := bootstrapOwnerTok(t, ctx, gw)
	f := &staffingFixture{t: t, ctx: ctx, dsn: dsn, gw: gw, c: c, owner: owner}
	c.do(owner, http.MethodPost, "/metric-types", map[string]any{"name": "avg-temp", "data_type": "float"}, http.StatusCreated)
	calcProduct(t, c, owner, "cv-thermo", []string{"builtin/room-temperature"}, nil)
	for _, name := range []string{"cv-1", "cv-2"} {
		c.do(owner, http.MethodPost, "/components", map[string]any{"name": name, "product": "cv-thermo"}, http.StatusCreated)
	}
	c.do(owner, http.MethodPost, "/variables", map[string]any{"name": "cv-offset", "value_type": "float", "owner_kind": "platform", "value": 5}, http.StatusCreated)
	c.do(owner, http.MethodPost, "/calc-rules", map[string]any{"name": "cv-mean", "inputs": []map[string]any{{"alias": "t", "key": "room-temperature"}},
		"reduce": map[string]any{"expr": "avg(t)"}, "output_key": "avg-temp"}, http.StatusCreated)
	const bindings = "/calc-rules/local/cv-mean/bindings"
	reads := map[string]any{"expr": `avg(t) + var["cv-offset"]`}
	// A variable no row holds is a 422 at the expression.
	c.do(owner, http.MethodPost, bindings, map[string]any{"component": "cv-1", "reduce": map[string]any{"expr": `avg(t) + var["cv-nothing"]`}}, http.StatusUnprocessableEntity)
	// The owner reads every variable: its overrides are taken, and the
	// reading is part of the binding it can patch.
	c.do(owner, http.MethodPost, bindings, map[string]any{"component": "cv-1", "reduce": reads}, http.StatusCreated)
	c.do(owner, http.MethodPost, bindings, map[string]any{"product": "cv-thermo"}, http.StatusCreated)
	// A caller who may update cv-1 but holds no variable read there may not
	// aim a reduce at a variable; one that reads none it may set.
	binder := userWithGrants(t, f.ctx, f.dsn, "cv-binder", []grant{{role: "cv-binder", scopeKind: "component", scopeID: entityID(t, c, owner, "/components", "cv-1")}})
	c.do(binder, http.MethodPatch, bindings+"/component:cv-1", map[string]any{"reduce": map[string]any{"expr": `avg(t) + var["cv-offset"] + 1.0`}}, http.StatusForbidden)
	c.do(binder, http.MethodPatch, bindings+"/component:cv-1", map[string]any{"enabled": true}, http.StatusOK)
	c.do(binder, http.MethodPatch, bindings+"/component:cv-1", map[string]any{"enabled": nil}, http.StatusOK)
	f.pushTemps(map[string]float64{"cv-1": 20, "cv-2": 30})
	f.tick()
	if got := getJSON[calcStateResp](t, c, owner, "/calc-rules/local/cv-mean/state", http.StatusOK).values(); got["cv-1"] != "25" || got["cv-2"] != "30" {
		t.Errorf("computes %v, want cv-1 at 25 (its override reads cv-offset) and cv-2 at 30", got)
	}
}

// TestSystemCalcRuleEditComputesAgain holds a system rule's edit to the
// documented effect (#3256): a changed reduce bumps the version and every
// system its bindings reach computes again at it. A failing test is the
// point of this one while markCalcRuleOwners hands a system rule's statement
// the component tier's two extra arguments ("mismatched param and argument
// count", a 500 on every edit of an enabled system rule, and on a calc-window
// write that marks one).
func TestSystemCalcRuleEditComputesAgain(t *testing.T) {
	t.Parallel()
	f := newStaffingFixture(t)
	c, owner, gw := f.c, f.owner, f.gw
	all := scope.Set{All: true}
	c.do(owner, http.MethodPost, "/metric-types", map[string]any{"name": "room-max-temp", "data_type": "float"}, http.StatusCreated)
	if err := gw.UpsertStandard(f.ctx, storage.Standard{Name: "ce-std"}); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.SetSystemSlot(f.ctx, "", "standard", "ce-std", storage.SystemSlotSpec{Name: "sensor", Quorum: new(1)}); err != nil {
		t.Fatal(err)
	}
	std := "ce-std"
	if _, err := gw.CreateSystem(f.ctx, "", storage.SystemSpec{Name: "ce-room", StandardID: &std}, all, all, all); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateComponent(f.ctx, "", storage.ComponentSpec{Name: "ce-sensor"}, all, all, all, all, all); err != nil {
		t.Fatal(err)
	}
	if err := gw.AssignSlot(f.ctx, "", "ce-room", "sensor", "ce-sensor", all, all, all, all); err != nil {
		t.Fatal(err)
	}
	c.do(owner, http.MethodPost, "/system-calc-rules", map[string]any{"name": "ce-max", "inputs": []map[string]any{{"alias": "t", "key": "room-temperature"}},
		"reduce": map[string]any{"expr": "max(t)"}, "output_key": "room-max-temp"}, http.StatusCreated)
	c.do(owner, http.MethodPost, "/system-calc-rules/local/ce-max/bindings", map[string]any{"standard": "ce-std"}, http.StatusCreated)
	f.pushTemps(map[string]float64{"ce-sensor": 20})
	f.tick()
	state := "/system-calc-rules/local/ce-max/state"
	if got := getJSON[calcStateResp](t, c, owner, state, http.StatusOK).values(); got["ce-room"] != "20" {
		t.Fatalf("computes %v, want 20 on ce-room", got)
	}
	c.do(owner, http.MethodPatch, "/system-calc-rules/local/ce-max", map[string]any{"reduce": map[string]any{"expr": "max(t) * 2.0"}}, http.StatusOK)
	f.tick()
	if got := getJSON[calcStateResp](t, c, owner, state, http.StatusOK).values(); got["ce-room"] != "40" {
		t.Errorf("after the edit it computes %v, want 40 on ce-room", got)
	}
}

// An override that evaluates over a system's members (a system calc rule's
// reduce, a system event rule's criteria) is a read of them, held by one
// guard for both kinds (#3256 review): on a standard binding it reaches every
// member of every system built to the standard, now and later, so it takes
// an all-scope component read. A caller who may bind the standard (an
// all-scope standard:update) but reads no component is refused the override
// on both kinds, a 403, and binds without it.
func TestAStandardOverrideTakesAnAllScopeMemberRead(t *testing.T) {
	t.Parallel()
	f := newStaffingFixture(t)
	c, owner, gw := f.c, f.owner, f.gw
	all := scope.Set{All: true}
	// The role goes in before the server's first request, which reads the
	// role index once.
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(f.ctx)
	if _, err := conn.Exec(f.ctx, `insert into role (name, official, permissions, inherits)
		values ('standard-binder', false, '{"rule:read","standard:read,update","system:read,update"}', '{}')`); err != nil {
		t.Fatal(err)
	}
	c.do(owner, http.MethodPost, "/metric-types", map[string]any{"name": "so-max-temp", "data_type": "float"}, http.StatusCreated)
	if err := gw.UpsertStandard(f.ctx, storage.Standard{Name: "so-std"}); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.SetSystemSlot(f.ctx, "", "standard", "so-std", storage.SystemSlotSpec{Name: "sensor", Quorum: new(1)}); err != nil {
		t.Fatal(err)
	}
	std := "so-std"
	if _, err := gw.CreateSystem(f.ctx, "", storage.SystemSpec{Name: "so-room", StandardID: &std}, all, all, all); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateComponent(f.ctx, "", storage.ComponentSpec{Name: "so-sensor"}, all, all, all, all, all); err != nil {
		t.Fatal(err)
	}
	if err := gw.AssignSlot(f.ctx, "", "so-room", "sensor", "so-sensor", all, all, all, all); err != nil {
		t.Fatal(err)
	}
	binder := userWithGrants(t, f.ctx, f.dsn, "so-binder", []grant{{role: "standard-binder", scopeKind: "all"}})

	c.do(owner, http.MethodPost, "/system-calc-rules", map[string]any{"name": "so-max", "inputs": []map[string]any{{"alias": "t", "key": "room-temperature"}},
		"reduce": map[string]any{"expr": "max(t)"}, "output_key": "so-max-temp"}, http.StatusCreated)
	c.do(owner, http.MethodPost, "/system-event-rules", map[string]any{"name": "so-dark", "fire_criteria": map[string]any{"expr": `slot.sensor["signal-state"] == "absent"`},
		"fire_event_type": "rule-fired"}, http.StatusCreated)

	const calcBindings, eventBindings = "/system-calc-rules/local/so-max/bindings", "/system-event-rules/local/so-dark/bindings"
	c.do(binder, http.MethodPost, calcBindings, map[string]any{"standard": "so-std", "reduce": map[string]any{"expr": "avg(t)"}}, http.StatusForbidden)
	c.do(binder, http.MethodPost, eventBindings, map[string]any{"standard": "so-std", "fire_criteria": map[string]any{"expr": `slot.sensor["signal-state"] == "unknown"`}}, http.StatusForbidden)
	// Without the override it binds, and an override patched on later is held the same.
	c.do(binder, http.MethodPost, calcBindings, map[string]any{"standard": "so-std"}, http.StatusCreated)
	c.do(binder, http.MethodPost, eventBindings, map[string]any{"standard": "so-std"}, http.StatusCreated)
	c.do(binder, http.MethodPatch, calcBindings+"/standard:so-std", map[string]any{"reduce": map[string]any{"expr": "avg(t)"}}, http.StatusForbidden)
	c.do(binder, http.MethodPatch, eventBindings+"/standard:so-std", map[string]any{"fire_criteria": map[string]any{"expr": `slot.sensor["signal-state"] == "unknown"`}}, http.StatusForbidden)
	// The owner, with an all-scope component read, sets both.
	c.do(owner, http.MethodPatch, calcBindings+"/standard:so-std", map[string]any{"reduce": map[string]any{"expr": "avg(t)"}}, http.StatusOK)
	c.do(owner, http.MethodPatch, eventBindings+"/standard:so-std", map[string]any{"fire_criteria": map[string]any{"expr": `slot.sensor["signal-state"] == "unknown"`}}, http.StatusOK)
}
