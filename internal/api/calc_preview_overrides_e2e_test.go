package api_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// The reading is 10, and each reduce adds its own amount, so the value an
// owner holds says which reduce computed it: the rule's own, the draft's or
// the owner's override.
const (
	calcReading      = 10.0
	calcOwnReduce    = "avg(t) + 100.0"
	calcDraftReduce  = "avg(t) + 200.0"
	calcCustomReduce = "avg(t) + 300.0"
)

// calcOverrides is what an owner's binding sets over the rule.
var calcOverrides = []struct {
	name    string
	reduce  string // the reduce the binding sets, "" for none
	removed bool   // the reduce is taken off the binding again
	off     bool   // the binding switches the rule off
}{
	{name: "nothing"},
	{name: "its own reduce", reduce: calcCustomReduce},
	{name: "the draft's reduce", reduce: calcDraftReduce},
	{name: "a reduce since removed", reduce: calcCustomReduce, removed: true},
	{name: "the rule off", off: true},
}

// A calc rule's preview answers what each owner would hold after a save
// (#4467): a save changes only the rule's own reduce, so a component or system
// with its own reduce keeps it, in the preview as after the save.
func TestACalcPreviewKeepsAnOwnersReduce(t *testing.T) {
	t.Parallel()
	f := newStaffingFixture(t)
	all := scope.Set{All: true}
	n := 0
	for _, tier := range []struct{ path, broad, narrow string }{
		{"/calc-rules", "product", "component"},
		{"/system-calc-rules", "standard", "system"},
	} {
		// owner makes an owner holding the reading, under its own product or
		// standard, and answers the names of the two.
		owner := func(t *testing.T, n int) (broad, narrow string) {
			t.Helper()
			prod := storagetest.MintProduct(t, f.ctx, f.gw, "display").Name
			if err := f.gw.UpsertProductMetric(f.ctx, prod, storage.ProductMetricSpec{MetricTypeName: "room-temperature"}); err != nil {
				t.Fatal(err)
			}
			comp := fmt.Sprintf("c-%d", n)
			if _, err := f.gw.CreateComponent(f.ctx, "", storage.ComponentSpec{Name: comp, ProductName: &prod}, all, all, all, all, all); err != nil {
				t.Fatal(err)
			}
			broad, narrow = prod, comp
			if tier.narrow == "system" {
				broad, narrow = fmt.Sprintf("std-%d", n), fmt.Sprintf("room-%d", n)
				if err := f.gw.UpsertStandard(f.ctx, storage.Standard{Name: broad}); err != nil {
					t.Fatal(err)
				}
				if _, err := f.gw.SetSystemSlot(f.ctx, "", "standard", broad, storage.SystemSlotSpec{Name: "projection", Quorum: new(1)}); err != nil {
					t.Fatal(err)
				}
				if _, err := f.gw.CreateSystem(f.ctx, "", storage.SystemSpec{Name: narrow, StandardID: &broad}, all, all, all); err != nil {
					t.Fatal(err)
				}
				if err := f.gw.AssignSlot(f.ctx, "", narrow, "projection", comp, all, all, all, all); err != nil {
					t.Fatal(err)
				}
			}
			if err := insertMetrics(f.ctx, f.gw, []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: comp,
				Key: "room-temperature", Value: calcReading, TS: time.Now().Add(-time.Minute)}}); err != nil {
				t.Fatal(err)
			}
			return broad, narrow
		}
		ruleBody := func(rule, key, expr string) map[string]any {
			return map[string]any{"name": rule, "inputs": []map[string]any{{"alias": "t", "key": "room-temperature"}},
				"reduce": map[string]any{"expr": expr}, "output_key": key}
		}
		newKey := func(n int) string {
			key := fmt.Sprintf("out-%d", n)
			f.c.do(f.owner, http.MethodPost, "/metric-types", map[string]any{"name": key, "data_type": "float"}, http.StatusCreated)
			return key
		}
		// preview is the value the preview says the owner would hold: "none"
		// when it leaves the owner out.
		preview := func(t *testing.T, narrow string, body map[string]any) string {
			t.Helper()
			var out struct {
				Owners []struct {
					Owner string          `json:"owner"`
					Value json.RawMessage `json:"value"`
					Error string          `json:"error"`
				} `json:"owners"`
			}
			raw := f.c.do(f.owner, http.MethodPost, tier.path+":preview", body, http.StatusOK)
			if err := json.Unmarshal(raw, &out); err != nil {
				t.Fatal(err)
			}
			for _, o := range out.Owners {
				if o.Owner == narrow {
					if o.Error != "" || o.Value == nil {
						t.Fatalf("preview of %s = %s, want a value", narrow, raw)
					}
					return string(o.Value)
				}
			}
			return "none"
		}
		// held is the value the owner holds after the tick.
		held := func(t *testing.T, rule, narrow string) string {
			t.Helper()
			if _, err := f.gw.CalcTick(f.ctx); err != nil {
				t.Fatal(err)
			}
			var out struct {
				Owners []struct {
					Owner string          `json:"owner"`
					Value json.RawMessage `json:"value"`
				} `json:"owners"`
			}
			raw := f.c.do(f.owner, http.MethodGet, tier.path+"/local/"+rule+"/state", nil, http.StatusOK)
			if err := json.Unmarshal(raw, &out); err != nil {
				t.Fatal(err)
			}
			for _, o := range out.Owners {
				if o.Owner == narrow && o.Value != nil {
					return string(o.Value)
				}
			}
			return "none"
		}

		for _, level := range []string{tier.narrow, tier.broad} {
			for _, over := range calcOverrides {
				for _, sends := range []bool{true, false} {
					n++
					id := n
					name := level + " sets " + over.name + ", request carries no reduce"
					if sends {
						name = level + " sets " + over.name + ", request carries a reduce"
					}
					t.Run(name, func(t *testing.T) {
						broad, narrow := owner(t, id)
						point := map[string]any{tier.narrow: narrow}
						if level == tier.broad {
							point = map[string]any{tier.broad: broad}
						}
						rule, key := fmt.Sprintf("r-%d", id), newKey(id)
						f.c.do(f.owner, http.MethodPost, tier.path, ruleBody(rule, key, calcOwnReduce), http.StatusCreated)
						binding := map[string]any{}
						for k, v := range point {
							binding[k] = v
						}
						if over.reduce != "" {
							binding["reduce"] = map[string]any{"expr": over.reduce}
						}
						if over.off {
							binding["enabled"] = false
						}
						bindings := tier.path + "/local/" + rule + "/bindings"
						f.c.do(f.owner, http.MethodPost, bindings, binding, http.StatusCreated)
						if over.removed {
							f.c.do(f.owner, http.MethodPatch, fmt.Sprintf("%s/%s:%s", bindings, level, point[level]),
								map[string]any{"reduce": nil}, http.StatusOK)
						}

						change := map[string]any{}
						if sends {
							change["reduce"] = map[string]any{"expr": calcDraftReduce}
						}
						ask := func(point map[string]any) string {
							body := map[string]any{"name": rule}
							for k, v := range change {
								body[k] = v
							}
							for k, v := range point {
								body[k] = v
							}
							return preview(t, narrow, body)
						}
						bound := ask(nil)
						pointed := ask(map[string]any{tier.narrow: narrow})

						if sends {
							f.c.do(f.owner, http.MethodPatch, tier.path+"/local/"+rule, change, http.StatusOK)
						}
						want := held(t, rule, narrow)
						if over.off != (want == "none") {
							t.Fatalf("after the save the owner holds %s", want)
						}
						if bound != want || pointed != want {
							t.Errorf("after the save the owner holds %s\n preview where bound said %s\n preview at the owner said %s", want, bound, pointed)
						}
					})
				}
			}

			// A rule not saved yet has no override: the preview at a point is
			// the value the owner holds once the rule is saved and bound there.
			n++
			id := n
			t.Run("a new rule at a "+level, func(t *testing.T) {
				broad, narrow := owner(t, id)
				point := narrow
				if level == tier.broad {
					point = broad
				}
				rule, key := fmt.Sprintf("r-%d", id), newKey(id)
				body := ruleBody(rule, key, calcDraftReduce)
				body[level] = point
				said := preview(t, narrow, body)
				f.c.do(f.owner, http.MethodPost, tier.path, body, http.StatusCreated)
				if want := held(t, rule, narrow); said != want || want == "none" {
					t.Errorf("after the save the owner holds %s, preview said %s", want, said)
				}
			})
		}
	}
}
