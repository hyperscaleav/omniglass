package api_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// Each set of criteria is its own reading, so what a rule does over
// overrideReadings says which criteria it used: the rule's own (1 fires,
// 2 clears), the draft's (3, 4) or an owner's override (5, 6). Every fire
// reading is followed by every clear reading.
var overrideReadings = []float64{1, 2, 1, 4, 1, 6, 3, 2, 3, 4, 3, 6, 5, 2, 5, 4, 5, 6}

const (
	ownFire, ownClear     = 1, 2
	draftFire, draftClear = 3, 4
	overFire, overClear   = 5, 6
)

// overrideShapes is which sides an owner overrides, or a request carries.
var overrideShapes = []shape{{name: "nothing"}, {name: "fire", fire: true}, {name: "clear", clear: true},
	{name: "both", fire: true, clear: true}}

type shape struct {
	name                 string
	fire, clear, negates bool
}

func exprBody(format string, n int) map[string]any {
	return map[string]any{"expr": fmt.Sprintf(format, n)}
}

// requestShapes is what a request carries: each override shape, and a clear set
// back to the opposite of the fire criteria (clear_negates).
var requestShapes = append(overrideShapes[:len(overrideShapes):len(overrideShapes)], shape{name: "a negated clear", negates: true})

// steps renders what a rule did over the readings as "fire@0 clear@3": the
// reading at which it went in or out of force.
func steps(in []bool) string {
	var out []string
	was := false
	for i, now := range in {
		switch {
		case now && !was:
			out = append(out, fmt.Sprintf("fire@%d", i))
		case !now && was:
			out = append(out, fmt.Sprintf("clear@%d", i))
		}
		was = now
	}
	return strings.Join(out, " ")
}

// A preview answers what the rule would do after a save (#4458). A save
// changes only the rule's own criteria, so a component that overrides a side
// keeps its override, in the preview as after the save.
func TestAPreviewKeepsAComponentsOverride(t *testing.T) {
	t.Parallel()
	f := newStaffingFixture(t)
	all := scope.Set{All: true}
	const value = "value == %d.0"
	n := 0
	for _, level := range []string{"component", "product"} {
		for _, over := range overrideShapes {
			for _, sent := range requestShapes {
				n++
				comp, rule := fmt.Sprintf("c-%d", n), fmt.Sprintf("r-%d", n)
				t.Run(level+" overrides "+over.name+", request carries "+sent.name, func(t *testing.T) {
					prod := storagetest.MintProduct(t, f.ctx, f.gw, "display").Name
					if _, err := f.gw.CreateComponent(f.ctx, "", storage.ComponentSpec{Name: comp, ProductName: &prod}, all, all, all, all, all); err != nil {
						t.Fatal(err)
					}
					if err := f.gw.UpsertProductMetric(f.ctx, prod, storage.ProductMetricSpec{MetricTypeName: "room-temperature"}); err != nil {
						t.Fatal(err)
					}
					report := func(v float64, ts time.Time) {
						t.Helper()
						if err := insertMetrics(f.ctx, f.gw, []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: comp,
							Key: "room-temperature", Value: v, TS: ts}}); err != nil {
							t.Fatal(err)
						}
					}
					// The history the preview reads, before anything is bound. The
					// clear reading of each set of criteria sits before the
					// window, so every preview starts out of force, and again
					// after the readings, so the replay after the save does too.
					start := time.Now().Add(-time.Hour).Truncate(time.Second)
					for i, v := range []float64{ownClear, draftClear, overClear} {
						report(v, start.Add(-30*time.Hour+time.Duration(i)*time.Second))
					}
					at := map[int64]int{}
					for i, v := range overrideReadings {
						ts := start.Add(time.Duration(i) * time.Second)
						at[ts.Unix()] = i
						report(v, ts)
					}
					for i, v := range []float64{ownClear, draftClear, overClear} {
						report(v, start.Add(time.Duration(len(overrideReadings)+i)*time.Second))
					}

					f.c.do(f.owner, http.MethodPost, "/event-rules", map[string]any{"name": rule, "sample_key": "room-temperature",
						"fire_criteria": exprBody(value, ownFire), "clear_criteria": exprBody(value, ownClear),
						"severity": "high", "fire_event_type": "rule-fired"}, http.StatusCreated)
					binding := map[string]any{level: comp}
					if level == "product" {
						binding = map[string]any{level: prod}
					}
					if over.fire {
						binding["fire_criteria"] = exprBody(value, overFire)
					}
					if over.clear {
						binding["clear_criteria"] = exprBody(value, overClear)
					}
					f.c.do(f.owner, http.MethodPost, "/event-rules/local/"+rule+"/bindings", binding, http.StatusCreated)

					change := map[string]any{}
					if sent.fire {
						change["fire_criteria"] = exprBody(value, draftFire)
					}
					if sent.clear {
						change["clear_criteria"] = exprBody(value, draftClear)
					}
					if sent.negates {
						change["clear_negates"] = true
					}
					preview := func(point map[string]any) string {
						t.Helper()
						body := map[string]any{"name": rule}
						for k, v := range change {
							body[k] = v
						}
						for k, v := range point {
							body[k] = v
						}
						var out previewOut
						raw := f.c.do(f.owner, http.MethodPost, "/event-rules:preview", body, http.StatusOK)
						if err := json.Unmarshal(raw, &out); err != nil {
							t.Fatal(err)
						}
						if len(out.Owners) != 1 || out.Owners[0].Owner != comp {
							t.Fatalf("preview = %s, want %s alone", raw, comp)
						}
						in := make([]bool, len(overrideReadings))
						now, k := false, 0
						moves := out.Owners[0].Transitions
						for i := range in {
							for k < len(moves) && at[moves[k].At.Unix()] == i {
								now, k = moves[k].Kind == "fire", k+1
							}
							in[i] = now
						}
						return steps(in)
					}
					bound := preview(nil)
					pointed := preview(map[string]any{"component": comp})

					if len(change) > 0 {
						f.c.do(f.owner, http.MethodPatch, "/event-rules/local/"+rule, change, http.StatusOK)
					}
					in := make([]bool, len(overrideReadings))
					for i, v := range overrideReadings {
						report(v, time.Now())
						in[i] = f.count(`select count(*) from alarm a join component c on c.id = a.component_id
							where c.name = $1 and a.cleared_at is null`, comp) > 0
					}
					want := steps(in)
					if bound != want || pointed != want {
						t.Errorf("after the save the rule did %q\n preview where bound said %q\n preview at the component said %q", want, bound, pointed)
					}
				})
			}
		}
	}
}

// The same for a system event rule: a system that overrides a side keeps its
// override in the preview (#4458).
func TestAPreviewKeepsASystemsOverride(t *testing.T) {
	t.Parallel()
	f := newStaffingFixture(t)
	all := scope.Set{All: true}
	proj := storagetest.MintProduct(t, f.ctx, f.gw, "projector").Name
	const value = `slot.projection["room-temperature"] == %d.0`
	n := 0
	for _, level := range []string{"system", "standard"} {
		for _, over := range overrideShapes {
			for _, sent := range requestShapes {
				n++
				std, room, comp, rule := fmt.Sprintf("std-%d", n), fmt.Sprintf("room-%d", n), fmt.Sprintf("p-%d", n), fmt.Sprintf("r-%d", n)
				t.Run(level+" overrides "+over.name+", request carries "+sent.name, func(t *testing.T) {
					if err := f.gw.UpsertStandard(f.ctx, storage.Standard{Name: std}); err != nil {
						t.Fatal(err)
					}
					if _, err := f.gw.SetSystemSlot(f.ctx, "", "standard", std, storage.SystemSlotSpec{Name: "projection", Quorum: new(1)}); err != nil {
						t.Fatal(err)
					}
					if _, err := f.gw.CreateSystem(f.ctx, "", storage.SystemSpec{Name: room, StandardID: &std}, all, all, all); err != nil {
						t.Fatal(err)
					}
					if _, err := f.gw.CreateComponent(f.ctx, "", storage.ComponentSpec{Name: comp, ProductName: &proj}, all, all, all, all, all); err != nil {
						t.Fatal(err)
					}
					if err := f.gw.AssignSlot(f.ctx, "", room, "projection", comp, all, all, all, all); err != nil {
						t.Fatal(err)
					}
					report := func(v float64) {
						t.Helper()
						if err := insertMetrics(f.ctx, f.gw, []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: comp,
							Key: "room-temperature", Value: v, TS: time.Now()}}); err != nil {
							t.Fatal(err)
						}
					}
					f.c.do(f.owner, http.MethodPost, "/system-event-rules", map[string]any{"name": rule,
						"fire_criteria": exprBody(value, ownFire), "clear_criteria": exprBody(value, ownClear),
						"severity": "high", "fire_event_type": "rule-fired"}, http.StatusCreated)
					binding := map[string]any{level: room}
					if level == "standard" {
						binding = map[string]any{level: std}
					}
					if over.fire {
						binding["fire_criteria"] = exprBody(value, overFire)
					}
					if over.clear {
						binding["clear_criteria"] = exprBody(value, overClear)
					}
					f.c.do(f.owner, http.MethodPost, "/system-event-rules/local/"+rule+"/bindings", binding, http.StatusCreated)

					change := map[string]any{}
					if sent.fire {
						change["fire_criteria"] = exprBody(value, draftFire)
					}
					if sent.clear {
						change["clear_criteria"] = exprBody(value, draftClear)
					}
					if sent.negates {
						change["clear_negates"] = true
					}
					// A system preview reads the values as they are now, so it is
					// asked once per reading.
					preview := func(point map[string]any) string {
						t.Helper()
						body := map[string]any{"name": rule}
						for k, v := range change {
							body[k] = v
						}
						for k, v := range point {
							body[k] = v
						}
						var out struct {
							Owners []struct {
								Owner string `json:"owner"`
								Fills []struct {
									Would string `json:"would"`
								} `json:"fills"`
							} `json:"owners"`
						}
						raw := f.c.do(f.owner, http.MethodPost, "/system-event-rules:preview", body, http.StatusOK)
						if err := json.Unmarshal(raw, &out); err != nil {
							t.Fatal(err)
						}
						if len(out.Owners) != 1 || out.Owners[0].Owner != room || len(out.Owners[0].Fills) != 1 {
							t.Fatalf("preview = %s, want %s alone with one fill", raw, room)
						}
						return out.Owners[0].Fills[0].Would
					}
					bound, pointed := make([]bool, len(overrideReadings)), make([]bool, len(overrideReadings))
					wouldBe := func(in []bool, i int, would string) {
						in[i] = would == "fire" || (would == "hold" && i > 0 && in[i-1])
					}
					for i, v := range overrideReadings {
						report(v)
						wouldBe(bound, i, preview(nil))
						wouldBe(pointed, i, preview(map[string]any{"system": room}))
					}

					if len(change) > 0 {
						f.c.do(f.owner, http.MethodPatch, "/system-event-rules/local/"+rule, change, http.StatusOK)
					}
					in := make([]bool, len(overrideReadings))
					for i, v := range overrideReadings {
						report(v)
						if _, err := f.gw.CalcTick(f.ctx); err != nil {
							t.Fatal(err)
						}
						in[i] = f.count(`select count(*) from alarm a join system s on s.id = a.system_id
							where s.name = $1 and a.cleared_at is null and a.system_event_rule_id is not null`, room) > 0
					}
					want := steps(in)
					if got, at := steps(bound), steps(pointed); got != want || at != want {
						t.Errorf("after the save the rule did %q\n preview where bound said %q\n preview at the system said %q", want, got, at)
					}
				})
			}
		}
	}
}

// Someone who may read part of the fleet previews no more owners for keeping
// overrides: one component in scope is the one row, and an override reading a
// variable the caller may not read leaves its component out rather than
// answering with what the variable holds.
func TestAPreviewWithOverridesStaysInTheCallersScope(t *testing.T) {
	t.Parallel()
	f := newStaffingFixture(t)
	// The roles go in before the first request reads them.
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(f.ctx, `insert into role (name, official, permissions, inherits) values ('rule-only', false, '{"rule:read"}', '{}'), ('component-only', false, '{"component:read"}', '{}')`); err != nil {
		t.Fatal(err)
	}
	conn.Close(f.ctx)
	all := scope.Set{All: true}
	prod := storagetest.MintProduct(t, f.ctx, f.gw, "display").Name
	if err := f.gw.UpsertProductMetric(f.ctx, prod, storage.ProductMetricSpec{MetricTypeName: "room-temperature"}); err != nil {
		t.Fatal(err)
	}
	ids := map[string]string{}
	for _, name := range []string{"mine", "theirs"} {
		c, err := f.gw.CreateComponent(f.ctx, "", storage.ComponentSpec{Name: name, ProductName: &prod}, all, all, all, all, all)
		if err != nil {
			t.Fatal(err)
		}
		ids[name] = c.ID
		if err := insertMetrics(f.ctx, f.gw, []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: name,
			Key: "room-temperature", Value: 40, TS: time.Now().Add(-time.Minute)}}); err != nil {
			t.Fatal(err)
		}
	}
	f.c.do(f.owner, http.MethodPost, "/variables", varReq("max-temperature", "float", "platform", "", 30), http.StatusCreated)
	f.c.do(f.owner, http.MethodPost, "/event-rules", map[string]any{"name": "hot", "sample_key": "room-temperature",
		"fire_criteria": map[string]any{"expr": "value > 50.0"}, "severity": "high", "fire_event_type": "rule-fired"}, http.StatusCreated)
	for _, name := range []string{"mine", "theirs"} {
		f.c.do(f.owner, http.MethodPost, "/event-rules/local/hot/bindings", map[string]any{"component": name,
			"fire_criteria": map[string]any{"expr": `value > var["max-temperature"]`}}, http.StatusCreated)
	}
	viewer := userWithGrants(t, f.ctx, f.dsn, "mine-viewer", []grant{{role: "viewer", scopeKind: "component", scopeID: ids["mine"]}})
	noVariables := userWithGrants(t, f.ctx, f.dsn, "mine-no-variables", []grant{{role: "rule-only", scopeKind: "all"}, {role: "component-only", scopeKind: "component", scopeID: ids["mine"]}})
	body := map[string]any{"name": "hot", "fire_criteria": map[string]any{"expr": "value > 60.0"}}
	ask := func(tok string) (previewOut, string) {
		t.Helper()
		var out previewOut
		raw := f.c.do(tok, http.MethodPost, "/event-rules:preview", body, http.StatusOK)
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		return out, string(raw)
	}
	out, raw := ask(viewer)
	if len(out.Owners) != 1 || out.Owners[0].Owner != "mine" || out.OwnersTotal != 1 || len(out.Owners[0].InForce) != 1 || strings.Contains(raw, "theirs") {
		t.Fatalf("a viewer of one component sees %s, want it alone, in force by its own override", raw)
	}
	if out, raw := ask(noVariables); len(out.Owners) != 0 || out.OwnersTotal != 0 || strings.Contains(raw, "max-temperature") || strings.Contains(raw, "theirs") {
		t.Fatalf("a caller without variable read sees %s, want no component and no setting", raw)
	}
}
