package devseed_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/devseed"
	"github.com/hyperscaleav/omniglass/internal/lab/scenario"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/sim/impair"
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
	if len(k.Doc.Faults) != 1 || k.Doc.Faults[0].Component != "main-auditorium-1-projection-1" {
		t.Fatalf("the scene's faults are %+v, want the first lecture hall's projector", k.Doc.Faults)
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

// lifecycleOf reads a component's three lifecycle dates as set on it.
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
		case "install-date", "warranty-end", "end-of-life":
			var v string
			if p.IsSet && json.Unmarshal(p.SetValue, &v) == nil {
				out[p.PropertyTypeName] = v
			}
		}
	}
	return out
}

// Every component of a university lab carries its room's place in the refresh
// wave as its install-date, warranty-end and end-of-life (#3052), dated from
// the seed; a seed again later leaves the dates as the first one wrote them.
func TestUniversitySeedDatesEveryComponentsLifecycle(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("needs Postgres")
	}
	asOf := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	ctx, gw, p := seedUniversity(t, 20, "", false, asOf)
	checked := 0
	for _, site := range p.Sites {
		for _, sys := range site.Systems {
			in, wa, eol := sys.Lifecycle.Dates(asOf)
			for _, fill := range sys.Slots {
				for n := 1; n <= fill.Count; n++ {
					name := scenario.ComponentName(sys.Name, fill.Slot, n)
					got := lifecycleOf(t, ctx, gw, name)
					if got["install-date"] != in || got["warranty-end"] != wa || got["end-of-life"] != eol {
						t.Errorf("%s carries %v, want install %s, warranty %s, end of life %s", name, got, in, wa, eol)
					}
					checked++
				}
			}
		}
	}
	if checked == 0 {
		t.Fatal("no component checked")
	}
	if _, err := devseed.SeedPlan(ctx, gw, "", p, devseed.PlanOptions{AsOf: asOf.AddDate(0, 2, 0)}); err != nil {
		t.Fatal(err)
	}
	hall := p.Sites[0].Systems[0]
	in, _, _ := hall.Lifecycle.Dates(asOf)
	if got := lifecycleOf(t, ctx, gw, scenario.ComponentName(hall.Name, hall.Slots[0].Slot, 1)); got["install-date"] != in {
		t.Errorf("a re-seed two months on moved the install date to %s, want %s kept", got["install-date"], in)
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
	for _, prop := range []string{"install-date", "warranty-end", "end-of-life"} {
		if err := gw.ClearProperty(ctx, "", "component", c.ID, prop, "", all, all); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := devseed.SeedPlan(ctx, gw, "", p, devseed.PlanOptions{AsOf: asOf}); err != nil {
		t.Fatal(err)
	}
	in, wa, eol := hall.Lifecycle.Dates(asOf)
	if got := lifecycleOf(t, ctx, gw, name); got["install-date"] != in || got["warranty-end"] != wa || got["end-of-life"] != eol {
		t.Errorf("an undated component after a re-seed carries %v, want %s, %s, %s", got, in, wa, eol)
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
// lecture hall degrades; clearing the fault (the reading an outpost lands
// once the projector answers again) clears the alarm and restores the room.
// Beside a simulator the same fault is the projector unplugged, which the
// Simulation page lifts.
func TestCampusProjectorFaultRaisesItsAlarmAndDegradesItsRoom(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("needs Postgres")
	}
	ctx, gw, _ := seedUniversity(t, 20, "campus", false, time.Time{})
	all := scope.Set{All: true}
	const projector, hall = "main-auditorium-1-projection-1", "main-auditorium-1"
	judge := func() {
		t.Helper()
		if err := gw.SweepEventRules(ctx, time.Now().Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		if err := gw.ReconcileEventRules(ctx, &storage.RuleReconcileState{}); err != nil {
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
	if v := verdict(); v != "degraded" {
		t.Fatalf("the lecture hall reads %q with its projector unreachable, want degraded", v)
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
	if v := verdict(); v != "healthy" {
		t.Errorf("the lecture hall reads %q once its projector answers, want healthy", v)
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
	c, err := gw.GetComponent(ctx, "main-auditorium-1-projection-1", scope.Set{All: true})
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
