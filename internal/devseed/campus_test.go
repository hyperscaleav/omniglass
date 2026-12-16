package devseed_test

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/devseed"
	"github.com/hyperscaleav/omniglass/internal/lab/scenario"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/sim/component"
	"github.com/hyperscaleav/omniglass/sim/impair"
	"github.com/hyperscaleav/omniglass/sim/spec"
)

func universityPlan(t testing.TB, size int) *scenario.Plan {
	t.Helper()
	m, err := scenario.Shipped("university")
	if err != nil {
		t.Fatal(err)
	}
	cat, err := scenario.ShippedCatalog()
	if err != nil {
		t.Fatal(err)
	}
	p, err := scenario.Resolve(m, cat, size)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// The campus scene (#3052) holds whole at the learner's size: the college
// tech's grant lands on the engineering building, the fault on the first
// lecture hall's projector, and nothing is skipped.
func TestCampusSceneResolvesWholeAtTheLearnersSize(t *testing.T) {
	t.Parallel()
	k, err := devseed.ShippedScene("campus", universityPlan(t, 20))
	if err != nil {
		t.Fatal(err)
	}
	if len(k.Skipped) > 0 {
		t.Fatalf("at 20 systems the scene skips %v", k.Skipped)
	}
	scoped := map[string]string{}
	for _, u := range k.Doc.Users {
		for _, g := range u.Grants {
			scoped[u.Username] = g.ScopeKind + ":" + g.ScopeRef
		}
	}
	want := map[string]string{"operator": "all:", "tech-engineering": "location:main-engineering", "viewer": "all:"}
	for u, w := range want {
		if scoped[u] != w {
			t.Errorf("%s is scoped %q, want %q", u, scoped[u], w)
		}
	}
	var faulted []string
	for _, f := range k.Doc.Faults {
		faulted = append(faulted, f.Component)
	}
	if want := []string{"main-lecture-hall-1-projection-1", "main-medium-classroom-1-projection-1", "main-lecture-hall-1-control-system-1",
		"main-medium-classroom-2-projection-1", "main-medium-classroom-3-projection-1", "main-lecture-hall-1-stage-mic-1",
		"main-lecture-hall-1-capture-appliance-1", "main-small-classroom-1-document-camera-1"}; !slices.Equal(faulted, want) {
		t.Fatalf("the scene's faults are on %v, want %v", faulted, want)
	}
}

// seedUniversity seeds the university world at size, with the scene when one
// is named, as of asOf, its endpoints on an outpost a site when endpoints.
func seedUniversity(t *testing.T, size int, scene string, endpoints bool, asOf time.Time) (context.Context, storage.Gateway, *scenario.Plan) {
	t.Helper()
	ctx, gw, _ := openSeededGateway(t)
	p := universityPlan(t, size)
	opts := devseed.PlanOptions{Endpoints: endpoints, Scene: scene, AsOf: asOf}
	if endpoints {
		var outposts []string
		for _, s := range p.Sites {
			outposts = append(outposts, scenario.SiteOutpost(s.Name))
		}
		planOutposts(t, ctx, gw, outposts...)
		opts.OutpostFor = scenario.SiteOutpost
	}
	if _, err := devseed.SeedPlan(ctx, gw, "", p, opts); err != nil {
		t.Fatal(err)
	}
	return ctx, gw, p
}

// lifecycleOf reads a component's lifecycle dates as it reads them: each
// date's effective value, and whether it is set on the component itself
// ("set") or inherited from its product ("product").
func lifecycleOf(t *testing.T, ctx context.Context, gw storage.Gateway, compName string) map[string]string {
	t.Helper()
	all := scope.Set{All: true}
	c, err := gw.GetComponent(ctx, compName, all)
	if err != nil {
		t.Fatal(err)
	}
	props, err := gw.EffectiveProperties(ctx, "component", c.ID, all)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, p := range props {
		switch p.PropertyTypeName {
		case "install-date", "warranty-end", "end-of-support", "end-of-life":
			var v string
			if json.Unmarshal(p.Value, &v) != nil || v == "" {
				continue
			}
			from := "product"
			if p.IsSet {
				from = "set"
			}
			out[p.PropertyTypeName] = v + " (" + from + ")"
		}
	}
	return out
}

// Every component of a university lab is dated (#3052, as ruled): its room's
// install date, set on it; its warranty's end, its product's manufacturer term
// after that install, set on it; and its product's end of support and end of
// life, fixed dates set once on the product and inherited, so every unit of a
// product shares them whatever room it is in. A seed again later leaves the
// dates as the first one wrote them.
func TestUniversitySeedDatesEveryComponentsLifecycle(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("needs Postgres")
	}
	asOf := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	ctx, gw, p := seedUniversity(t, 20, "", false, asOf)
	checked := 0
	eolOf := map[string]map[string]bool{} // product -> the end-of-life its units read
	for _, site := range p.Sites {
		for _, sys := range site.Systems {
			installed := sys.Lifecycle.Installed(asOf)
			in := scenario.LifecycleDate(installed)
			for _, fill := range sys.Slots {
				pl, ok := p.ProductLife(fill.Product)
				if !ok {
					t.Fatalf("the plan has no lifecycle for %s", fill.Product)
				}
				want := map[string]string{
					"install-date": in + " (set)",
					"warranty-end": pl.WarrantyEnd(installed) + " (set)",
				}
				if pl.EndOfLife != "" {
					want["end-of-life"] = pl.EndOfLife + " (product)"
				}
				if pl.EndOfSupport != "" {
					want["end-of-support"] = pl.EndOfSupport + " (product)"
				}
				for n := 1; n <= fill.Count; n++ {
					name := scenario.ComponentName(sys.Name, fill.Slot, n)
					got := lifecycleOf(t, ctx, gw, name)
					for k, v := range want {
						if got[k] != v {
							t.Errorf("%s reads %s %q, want %q", name, k, got[k], v)
						}
					}
					if eolOf[fill.Product] == nil {
						eolOf[fill.Product] = map[string]bool{}
					}
					eolOf[fill.Product][got["end-of-life"]] = true
					checked++
				}
			}
		}
	}
	if checked == 0 {
		t.Fatal("no component checked")
	}
	// Two rooms with the same product share its end of life.
	for prod, eols := range eolOf {
		if len(eols) != 1 {
			t.Errorf("the units of %s read %d ends of life %v, want the product's one", prod, len(eols), eols)
		}
	}
	if _, err := devseed.SeedPlan(ctx, gw, "", p, devseed.PlanOptions{AsOf: asOf.AddDate(0, 2, 0)}); err != nil {
		t.Fatal(err)
	}
	hall := p.Sites[0].Systems[0]
	in := scenario.LifecycleDate(hall.Lifecycle.Installed(asOf))
	if got := lifecycleOf(t, ctx, gw, scenario.ComponentName(hall.Name, hall.Slots[0].Slot, 1)); got["install-date"] != in+" (set)" {
		t.Errorf("a re-seed two months on moved the install date to %s, want %s kept", got["install-date"], in)
	}
}

// A product's end of life is the product's, and a component inherits it: the
// manufacturer moving the date, set once on the product, moves it for every
// unit, and a component given its own date keeps that one.
func TestAProductsEndOfLifeReachesItsComponentsByInheritance(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("needs Postgres")
	}
	ctx, gw, p := seedUniversity(t, 20, "", false, time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC))
	all := scope.Set{All: true}
	r, err := scenario.ParseRole("main/medium-classroom/projection")
	if err != nil {
		t.Fatal(err)
	}
	display, ok := p.Pick(r)
	if !ok {
		t.Fatal("the plan places no medium classroom projector")
	}
	if err := gw.UpsertProductProperty(ctx, display.Product, storage.ProductPropertySpec{PropertyTypeName: "end-of-life", DefaultValue: json.RawMessage(`"2031-03-31"`)}); err != nil {
		t.Fatal(err)
	}
	one, two := "main-medium-classroom-1-projection-1", "main-medium-classroom-2-projection-1"
	for _, c := range []string{one, two} {
		if got := lifecycleOf(t, ctx, gw, c)["end-of-life"]; got != "2031-03-31 (product)" {
			t.Errorf("%s reads end-of-life %q after the product moved it, want 2031-03-31 (product)", c, got)
		}
	}
	c, err := gw.GetComponent(ctx, two, all)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gw.SetProperty(ctx, "", "component", c.ID, "end-of-life", "", json.RawMessage(`"2028-01-15"`), all, all); err != nil {
		t.Fatal(err)
	}
	if got := lifecycleOf(t, ctx, gw, two)["end-of-life"]; got != "2028-01-15 (set)" {
		t.Errorf("%s with its own end of life reads %q, want 2028-01-15 (set)", two, got)
	}
	if got := lifecycleOf(t, ctx, gw, one)["end-of-life"]; got != "2031-03-31 (product)" {
		t.Errorf("%s reads %q once its neighbour set its own, want the product's", one, got)
	}
}

// A seed that stopped before it dated every component (a Ctrl-C, an error part
// way) is completed by the next: a component the seed finds with no
// install-date is dated, one holding its dates keeps them.
func TestAReseedDatesAComponentAnEarlierSeedLeftUndated(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("needs Postgres")
	}
	asOf := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	ctx, gw, p := seedUniversity(t, 20, "", false, asOf)
	all := scope.Set{All: true}
	hall := p.Sites[0].Systems[0]
	name := scenario.ComponentName(hall.Name, hall.Slots[0].Slot, 1)
	c, err := gw.GetComponent(ctx, name, all)
	if err != nil {
		t.Fatal(err)
	}
	for _, prop := range []string{"install-date", "warranty-end"} {
		if err := gw.ClearProperty(ctx, "", "component", c.ID, prop, "", all, all); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := devseed.SeedPlan(ctx, gw, "", p, devseed.PlanOptions{AsOf: asOf}); err != nil {
		t.Fatal(err)
	}
	installed := hall.Lifecycle.Installed(asOf)
	pl, _ := p.ProductLife(hall.Slots[0].Product)
	got := lifecycleOf(t, ctx, gw, name)
	if got["install-date"] != scenario.LifecycleDate(installed)+" (set)" || got["warranty-end"] != pl.WarrantyEnd(installed)+" (set)" {
		t.Errorf("an undated component after a re-seed carries %v", got)
	}
}

// A corporate lab declares no refresh wave, so its components carry no
// lifecycle dates the seed made up.
func TestCorporateSeedDatesNoLifecycle(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("needs Postgres")
	}
	ctx, gw, _ := openSeededGateway(t)
	if _, err := devseed.SeedPlan(ctx, gw, "", corporatePlan(t, 3), devseed.PlanOptions{}); err != nil {
		t.Fatal(err)
	}
	if got := lifecycleOf(t, ctx, gw, "hq-huddle-room-1-main-display-1"); len(got) != 0 {
		t.Errorf("a corporate display carries lifecycle dates %v", got)
	}
}

// The campus scene's fault (#3052): the first lecture hall's projector reads
// unreachable, so the official reachability rule raises its alarm and the
// lecture hall, which has no spare, is down with it; clearing the fault (the reading an outpost lands
// once the projector answers again) clears the alarm and the room is no longer down.
// Beside a simulator the same fault is the projector unplugged, which the
// Simulation page lifts.
func TestCampusProjectorFaultRaisesItsAlarmAndTakesItsRoomDown(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("needs Postgres")
	}
	ctx, gw, _ := seedUniversity(t, 20, "campus", false, time.Time{})
	all := scope.Set{All: true}
	const projector, hall = "main-lecture-hall-1-projection-1", "main-lecture-hall-1"
	judge := func() {
		t.Helper()
		if err := gw.SweepEventRules(ctx, time.Now().Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		if err := gw.ReconcileEventRules(ctx, &storage.RuleReconcileState{}); err != nil {
			t.Fatal(err)
		}
		// The shipped rules raise the hall's alarm on the system tick (#3697).
		if _, err := gw.CalcTick(ctx); err != nil {
			t.Fatal(err)
		}
	}
	verdict := func() string {
		t.Helper()
		h, err := gw.SystemHealth(ctx, hall, storage.HealthRange{}, all, all)
		if err != nil {
			t.Fatal(err)
		}
		return h.Verdict
	}
	judge()
	open, err := gw.ListAlarms(ctx, projector, storage.AlarmFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(open) != 1 || open[0].RaisedByRule == nil || *open[0].RaisedByRule != "reachability-lost" {
		t.Fatalf("the projector's open alarms are %+v, want reachability-lost's", open)
	}
	if v := verdict(); v != "outage" {
		t.Fatalf("the lecture hall reads %q with its projector unreachable, want outage", v)
	}
	c, err := gw.GetComponent(ctx, projector, all)
	if err != nil {
		t.Fatal(err)
	}
	if err := gw.InsertPropertySamples(ctx, storage.OutpostWriter(c.ID, "snmp"), []storage.PropertySampleWrite{
		{OwnerKind: "component", OwnerID: c.ID, Key: "endpoint-reachable", Instance: "snmp", Value: "up", Source: "reachability", TS: time.Now().UTC()}}); err != nil {
		t.Fatal(err)
	}
	judge()
	if open, err := gw.ListAlarms(ctx, projector, storage.AlarmFilter{}); err != nil || len(open) != 0 {
		t.Fatalf("the projector's open alarms after it answers again: %+v %v, want none", open, err)
	}
	// What is left is the scene's other fault there, the capture appliance's
	// storage full, an Average alarm.
	if v := verdict(); v != "degraded" {
		t.Errorf("the lecture hall reads %q once its projector answers, want degraded", v)
	}
}

// Beside the simulator the campus fault is the projector unplugged, and lifting
// it on the Simulation page clears it.
func TestCampusProjectorFaultIsTheSimulatorsImpairment(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("needs Postgres")
	}
	ctx, gw, _ := seedUniversity(t, 20, "campus", true, time.Time{})
	c, err := gw.GetComponent(ctx, "main-lecture-hall-1-projection-1", scope.Set{All: true})
	if err != nil {
		t.Fatal(err)
	}
	if imp, err := gw.GetSimImpairment(ctx, c.ID); err != nil || !imp.Unplugged {
		t.Fatalf("the projector's impairment: %+v %v, want it unplugged", imp, err)
	}
	if _, err := gw.SetSimImpairment(ctx, "", c.ID, impair.Impairment{}); err != nil {
		t.Fatal(err)
	}
	if imp, err := gw.GetSimImpairment(ctx, c.ID); err != nil || imp.Unplugged {
		t.Fatalf("the lifted impairment: %+v %v", imp, err)
	}
}

// Beside the simulator the campus's faults inside a projector (#3175) are the
// simulator's impairment too: each projector holds its named fault, one its
// product's simulated family declares, and none of them is unplugged.
func TestCampusComponentFaultsAreTheSimulatorsImpairments(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("needs Postgres")
	}
	ctx, gw, _ := seedUniversity(t, 20, "campus", true, time.Time{})
	cat, err := component.Catalog()
	if err != nil {
		t.Fatal(err)
	}
	for name, fault := range map[string]string{
		"main-medium-classroom-1-projection-1": "no-sync",
		"main-medium-classroom-2-projection-1": "lamp-near-end",
		"main-medium-classroom-3-projection-1": "filter-due",
		// The rest of a teaching space's gear (#3220): the lecture hall's
		// stage mic and capture appliance, a small classroom's document camera.
		"main-lecture-hall-1-stage-mic-1":          "battery-low",
		"main-lecture-hall-1-capture-appliance-1":  "storage-full",
		"main-small-classroom-1-document-camera-1": "lamp-out",
	} {
		c, err := gw.GetComponent(ctx, name, scope.Set{All: true})
		if err != nil {
			t.Fatal(err)
		}
		imp, err := gw.GetSimImpairment(ctx, c.ID)
		if err != nil || imp.Unplugged || len(imp.Faults) != 1 || imp.Faults[0].Name != fault {
			t.Errorf("%s's impairment: %+v %v, want %s alone", name, imp, err, fault)
			continue
		}
		r, ok := cat.ForProduct(*c.ProductHandle)
		if !ok {
			t.Fatalf("%s's product %s is not simulated", name, *c.ProductHandle)
		}
		if err := spec.CheckFault(r.Definition, fault, imp.Faults[0].Input); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// With no simulator the campus's faults inside a projector land the reading an
// outpost would have (#3175), and the shipped rules judge them: the lamp near
// its end and the filter due raise their alarms. The no-sync reading raises
// nothing: no picture on an input is a reading, not one box's alarm (ADR-3175).
func TestCampusComponentFaultReadingsRaiseTheShippedRules(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("needs Postgres")
	}
	ctx, gw, _ := seedUniversity(t, 20, "campus", false, time.Time{})
	rulesOn := func(name string) []string {
		t.Helper()
		as, err := gw.ListAlarms(ctx, name, storage.AlarmFilter{})
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, a := range as {
			if a.RaisedByRule != nil {
				out = append(out, *a.RaisedByRule)
			}
		}
		return out
	}
	for name, want := range map[string][]string{
		"main-medium-classroom-1-projection-1": nil,
		"main-medium-classroom-2-projection-1": {"light-source-worn"},
		"main-medium-classroom-3-projection-1": {"filter-due"},
		// The rest of a teaching space's gear (#3220), each one box's truth.
		"main-lecture-hall-1-stage-mic-1":          {"battery-low"},
		"main-lecture-hall-1-capture-appliance-1":  {"storage-full"},
		"main-small-classroom-1-document-camera-1": {"lamp-out"},
	} {
		if got := rulesOn(name); !slices.Equal(got, want) {
			t.Errorf("%s's alarms are raised by %v, want %v", name, got, want)
		}
	}
}
