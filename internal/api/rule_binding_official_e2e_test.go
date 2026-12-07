package api_test

import (
	"net/http"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// Every binding table carries the official flag (#3329): a binding the
// platform ships says so on every kind's bindings list, and deleting it is a
// 409 (it is disabled with an override instead), whichever catalog its rule
// is in. The bindings view offers no delete on it.
func TestAnOfficialBindingIsKeptOnEveryRuleKind(t *testing.T) {
	t.Parallel()
	f := newStaffingFixture(t)
	c, owner, gw := f.c, f.owner, f.gw
	if err := gw.UpsertStandard(f.ctx, storage.Standard{Name: "of-std"}); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.SetSystemSlot(f.ctx, "", "standard", "of-std", storage.SystemSlotSpec{Name: "sensor", Quorum: 1}); err != nil {
		t.Fatal(err)
	}
	calcProduct(t, c, owner, "of-dev", []string{"builtin/room-temperature"}, nil)
	for _, m := range []string{"of-comp-out", "of-sys-out"} {
		c.do(owner, http.MethodPost, "/metric-types", map[string]any{"name": m, "data_type": "float"}, http.StatusCreated)
	}
	c.do(owner, http.MethodPost, "/event-rules", map[string]any{"name": "of-ce", "sample_key": "room-temperature",
		"fire_criteria": map[string]any{"expr": "value > 30"}, "fire_event_type": "rule-fired"}, http.StatusCreated)
	c.do(owner, http.MethodPost, "/system-event-rules", map[string]any{"name": "of-se", "fire_criteria": map[string]any{"expr": `slot.sensor["signal-state"] == "absent"`},
		"fire_event_type": "rule-fired"}, http.StatusCreated)
	c.do(owner, http.MethodPost, "/calc-rules", map[string]any{"name": "of-cc", "inputs": []map[string]any{{"alias": "t", "key": "room-temperature"}},
		"reduce": map[string]any{"expr": "max(t)"}, "output_key": "of-comp-out"}, http.StatusCreated)
	c.do(owner, http.MethodPost, "/system-calc-rules", map[string]any{"name": "of-sc", "inputs": []map[string]any{{"alias": "t", "key": "room-temperature"}},
		"reduce": map[string]any{"expr": "max(t)"}, "output_key": "of-sys-out"}, http.StatusCreated)

	kinds := []struct{ route, table, rule, point, address string }{
		{"/event-rules", "component_event_rule_binding", "of-ce", "product", "product:of-dev"},
		{"/system-event-rules", "system_event_rule_binding", "of-se", "standard", "standard:of-std"},
		{"/calc-rules", "component_calc_rule_binding", "of-cc", "product", "product:of-dev"},
		{"/system-calc-rules", "system_calc_rule_binding", "of-sc", "standard", "standard:of-std"},
	}
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(f.ctx)
	for _, k := range kinds {
		bindings := k.route + "/local/" + k.rule + "/bindings"
		target := "of-dev"
		if k.point == "standard" {
			target = "of-std"
		}
		c.do(owner, http.MethodPost, bindings, map[string]any{k.point: target}, http.StatusCreated)
		// The boot seed is what writes an official binding; none of these
		// kinds ships one today, so the test marks it as the seed would.
		if _, err := conn.Exec(f.ctx, `update `+k.table+` set official = true`); err != nil {
			t.Fatalf("%s: mark official: %v", k.route, err)
		}
		list := getJSON[struct {
			Bindings []struct {
				Official bool `json:"official"`
			} `json:"bindings"`
		}](t, c, owner, bindings, http.StatusOK)
		if len(list.Bindings) != 1 || !list.Bindings[0].Official {
			t.Errorf("%s bindings = %+v, want the one binding official", k.route, list.Bindings)
		}
		view := getJSON[struct {
			Bindings []struct {
				Actions []string `json:"actions"`
			} `json:"bindings"`
		}](t, c, owner, "/views"+bindings, http.StatusOK)
		for _, b := range view.Bindings {
			for _, a := range b.Actions {
				if a == "delete" {
					t.Errorf("%s: the view offers delete on an official binding", k.route)
				}
			}
		}
		c.do(owner, http.MethodDelete, bindings+"/"+k.address, nil, http.StatusConflict)
		// It takes an override like any other: disabled, not deleted.
		c.do(owner, http.MethodPatch, bindings+"/"+k.address, map[string]any{"enabled": false}, http.StatusOK)
	}
}
