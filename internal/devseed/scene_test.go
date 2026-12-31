package devseed_test

import (
	"context"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/devseed"
	"github.com/hyperscaleav/omniglass/internal/lab/scenario"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
	"github.com/hyperscaleav/omniglass/sim/impair"
)

// The corporate scene (#2932) holds whole at the learner's size: every role it
// names is one the plan at 20 systems places, so nothing is skipped, and every
// reference it makes is a world name, never one somebody typed.
func TestTrainingSceneResolvesWholeAtTheLearnersSize(t *testing.T) {
	t.Parallel()
	p := corporatePlan(t, 20)
	k, err := devseed.ShippedScene("training", p)
	if err != nil {
		t.Fatal(err)
	}
	if len(k.Skipped) > 0 {
		t.Fatalf("at 20 systems the scene skips %v", k.Skipped)
	}
	comps := map[string]bool{}
	for _, s := range p.Sites {
		for _, sys := range s.Systems {
			for _, f := range sys.Slots {
				for n := 1; n <= f.Count; n++ {
					comps[scenario.ComponentName(sys.Name, f.Slot, n)] = true
				}
			}
		}
	}
	for _, e := range k.Doc.SimEndpoints {
		if !comps[e.Component] {
			t.Errorf("endpoint %s resolves to %q, no component of the plan", e.Label, e.Component)
		}
	}
	for _, f := range k.Doc.Faults {
		if !comps[f.Component] {
			t.Errorf("a fault resolves to %q, no component of the plan", f.Component)
		}
	}
	faults, err := devseed.ScenePlantedFaults("training", p)
	if err != nil {
		t.Fatal(err)
	}
	var labels []string
	for _, f := range faults {
		labels = append(labels, f.Label)
	}
	slices.Sort(labels)
	if got := strings.Join(labels, ","); got != "Panel SNMP,Panel SSH,Panel console" {
		t.Errorf("the planted faults are %s, want the dev fleet's three", got)
	}
	// Below the size that places the auditorium the scene skips what it names
	// there, and says so.
	small, err := devseed.ShippedScene("training", corporatePlan(t, 3))
	if err != nil {
		t.Fatal(err)
	}
	if len(small.Skipped) == 0 {
		t.Error("at 3 systems the scene skips nothing, though the plan places no auditorium")
	}
}

// seedTrainingScene seeds corporate at 20 with its scene, as a learner's lab does:
// an outpost per site, the simulated fleet's endpoints, the scene.
func seedTrainingScene(t *testing.T, endpoints bool) (context.Context, storage.Gateway, *scenario.Plan) {
	t.Helper()
	ctx, gw, _ := openSeededGateway(t)
	p := corporatePlan(t, 20)
	opts := devseed.PlanOptions{Endpoints: endpoints, Scene: "training"}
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

// The corporate lab at 20 runs every built collection method on a healthy
// simulated component (#2859, #2932), as the dev lab does: the twin of
// TestEveryCollectionMethodRunsOnAHealthyLabComponent on the one world.
func TestEveryCollectionMethodRunsOnAHealthyCorporateComponent(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("needs Postgres")
	}
	ctx, gw, p := seedTrainingScene(t, true)
	faults, err := devseed.ScenePlantedFaults("training", p)
	if err != nil {
		t.Fatal(err)
	}
	everyMethodRunsHealthy(t, ctx, gw, faults, "the corporate lab at 20")
}

// The corporate scene lands the dev fleet's inventory on the world by role
// (#2932): the people and their scoped grants, the config, the rules, the
// subscriptions, the faults as impairments, the planted faults and the
// three-tier secret cascade.
func TestTrainingSceneLandsTheInventory(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("needs Postgres")
	}
	ctx, gw, _ := seedTrainingScene(t, true)
	all := scope.Set{All: true}
	for _, u := range []string{"operator", "viewer", "viewer-hq", "tech-regional"} {
		if _, err := gw.ResolveUsername(ctx, u); err != nil {
			t.Errorf("user %s: %v", u, err)
		}
	}
	vars, err := gw.ListVariables(ctx, all)
	if err != nil {
		t.Fatal(err)
	}
	have := map[string]bool{}
	for _, v := range vars {
		have[v.Name] = true
	}
	for _, name := range []string{"poll-interval", "base-url", "tls-verify", "retry-policy"} {
		if !have[name] {
			t.Errorf("no variable %s", name)
		}
	}
	for _, name := range []string{"response-slow", "display-powered-off"} {
		if _, err := gw.GetEventRule(ctx, name, all); err != nil {
			t.Errorf("event rule %s: %v", name, err)
		}
	}
	if _, err := gw.GetCalcRule(ctx, "component", "room-temperature-mean"); err != nil {
		t.Errorf("calc rule: %v", err)
	}
	// The scene's rule names no point, so the seed binds it on every product
	// that reports room-temperature and nowhere else (#3256). The scene's
	// products carry no room-temperature of their own (it is a system
	// metric of the occupied-space standards), so there may be none; any
	// binding there is is a product's.
	bs, err := gw.ListCalcRuleBindings(ctx, "component", "room-temperature-mean", all)
	if err != nil {
		t.Errorf("calc rule bindings: %v", err)
	}
	for _, b := range bs {
		if b.Point != "product" {
			t.Errorf("the seed bound room-temperature-mean at %s %s, want products only", b.Point, b.PointName)
		}
	}
	op, err := gw.ResolveUsername(ctx, "operator")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gw.GetPersonalRule(ctx, op, "fleet-alarms"); err != nil {
		t.Errorf("the operator's subscription: %v", err)
	}
	for _, c := range []string{"hq-auditorium-1-dsp-1", "hq-auditorium-1-amplifier-1", "hq-ds55-1-panel-1"} {
		comp, err := gw.GetComponent(ctx, c, all)
		if err != nil {
			t.Fatal(err)
		}
		imp, err := gw.GetSimImpairment(ctx, comp.ID)
		if err != nil || (!imp.Unplugged && imp.LatencyMs == 0) {
			t.Errorf("%s is not impaired: %+v %v", c, imp, err)
		}
	}
	secrets, err := gw.ListSecrets(ctx, all, scope.Set{All: true})
	if err != nil {
		t.Fatal(err)
	}
	tiers := map[string]bool{}
	for _, s := range secrets {
		if s.Name == "sim-panel-login" {
			tiers[s.OwnerKind] = true
		}
	}
	if !tiers["platform"] || !tiers["location"] || !tiers["component"] {
		t.Errorf("sim-panel-login is planted at %v, want the platform, a location and a component", tiers)
	}
	eps, err := gw.ListEndpoints(ctx, all)
	if err != nil {
		t.Fatal(err)
	}
	labels := map[string]bool{}
	byLabel := map[string]storage.Endpoint{}
	for _, e := range eps {
		labels[e.Label] = true
		byLabel[e.Label] = e
	}
	for _, l := range []string{"Panel console", "Panel SSH", "Panel SNMP", "Panel ping", "Panel web", "Display web admin"} {
		if !labels[l] {
			t.Errorf("no endpoint %q", l)
		}
	}
	// The planted credential faults the walkthroughs fix (fix-a-rejected-session,
	// trust-a-changed-host-key, the gated SNMP probe) carry the driver and the
	// input each lesson reads; a typo in the scene would otherwise surface only
	// as a broken recording.
	for label, want := range map[string]struct{ driver, input string }{
		"Panel console": {"newtron-nvp-telnet", "sim-panel-login"},
		"Panel SSH":     {"newtron-nvp-ssh", "sim-panel-login-rotated"},
		"Panel SNMP":    {"snmp-generic", "sim-snmp-revoked"},
	} {
		e, ok := byLabel[label]
		if !ok {
			continue
		}
		if e.Driver == nil || *e.Driver != want.driver {
			t.Errorf("%s: driver %v, want %s", label, e.Driver, want.driver)
		}
		if !strings.Contains(string(e.ShownInputs()), want.input) {
			t.Errorf("%s: inputs %s do not name %s", label, e.ShownInputs(), want.input)
		}
		if e.Outpost == nil || *e.Outpost == "" {
			t.Errorf("%s: placed on no outpost", label)
		}
	}
}

// With no outpost (#2932, the docs' captures) a scene's fault lands as the
// reading an outpost would have, through the ingest, so its rule still judges
// it; nothing is impaired and no endpoint is made.
func TestTrainingSceneWithNoOutpostLandsFaultsAsReadings(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("needs Postgres")
	}
	ctx, gw, _ := seedTrainingScene(t, false)
	all := scope.Set{All: true}
	dsp, err := gw.GetComponent(ctx, "hq-auditorium-1-dsp-1", all)
	if err != nil {
		t.Fatal(err)
	}
	got, err := gw.ListPropertySeries(ctx, "component", dsp.ID, "endpoint-reachable", 0, 1)
	if err != nil || len(got) != 1 {
		t.Fatalf("the DSP's fault reading: %v %v", got, err)
	}
	eps, err := gw.ListEndpoints(ctx, all)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range eps {
		if e.ComponentID != nil && *e.ComponentID == dsp.ID {
			t.Errorf("the DSP holds endpoint %s with no outpost to run it", e.Name)
		}
	}
}

// With no outpost (#2934, the docs' captures) the training room's members carry
// the series their outpost would have collected, the room rules' inputs: the
// people counter's head-count and the control processor's sensor temperature,
// a working morning each, so each member's metrics chart a series, and the
// room rules carry the newest up to the room on the server's next calc tick.
// The series is the scene's, the same shape on every run, ending a moment
// before the seed; a seed again lands nothing more.
func TestTrainingSceneWithNoOutpostLandsTheRoomsInputs(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("needs Postgres")
	}
	ctx, gw, _ := seedTrainingScene(t, false)
	all := scope.Set{All: true}
	room, err := gw.GetSystem(ctx, "hq-training-room-1", all)
	if err != nil {
		t.Fatal(err)
	}
	inputs := map[string]string{"hq-training-room-1-people-counter-1": "people-count", "hq-training-room-1-control-system-1": "room-sensor-temperature"}
	newest := map[string]float64{}
	for name, key := range inputs {
		c, err := gw.GetComponent(ctx, name, all)
		if err != nil {
			t.Fatal(err)
		}
		got, err := gw.ListMetricSeries(ctx, "component", c.ID, key, 0, 100)
		if err != nil || len(got) < 8 {
			t.Fatalf("%s carries %d samples of %s (%v), want a morning's series", name, len(got), key, err)
		}
		last := got[0]
		for _, m := range got {
			if m.TS.After(last.TS) {
				last = m
			}
		}
		if age := time.Since(last.TS); age < 0 || age > 10*time.Minute {
			t.Errorf("%s's newest %s is %s old, want a moment before the seed", name, key, age)
		}
		newest[key] = last.Value
	}
	if _, err := gw.DrainCalcPending(ctx, 1000); err != nil {
		t.Fatal(err)
	}
	eff, err := gw.EffectiveMetrics(ctx, "system", room.ID, all)
	if err != nil {
		t.Fatal(err)
	}
	carried := map[string]string{"occupancy-count": "people-count", "room-temperature": "room-sensor-temperature"}
	for _, m := range eff {
		in, ok := carried[m.MetricTypeName]
		if !ok {
			continue
		}
		delete(carried, m.MetricTypeName)
		if !m.IsSampled || string(m.Value) != strconv.FormatFloat(newest[in], 'f', -1, 64) {
			t.Errorf("the training room's %s = %s (sampled %v), want its member's newest %v", m.MetricTypeName, m.Value, m.IsSampled, newest[in])
		}
	}
	if len(carried) > 0 {
		t.Errorf("the training room declares none of %v", carried)
	}
}

// A lab seeded without its scene and seeded again with it (a kept lab first run
// bare, #2932) gets the scene's faults, though its components were wired by the
// first seed; a third seed sets nothing again, so a lifted fault stays lifted.
func TestSceneFaultsLandOnALabWiredBeforeIt(t *testing.T) {
	t.Parallel()
	ctx, gw, _ := openSeededGateway(t)
	p := corporatePlan(t, 20)
	var outposts []string
	for _, s := range p.Sites {
		outposts = append(outposts, scenario.SiteOutpost(s.Name))
	}
	planOutposts(t, ctx, gw, outposts...)
	opts := devseed.PlanOptions{Endpoints: true, OutpostFor: scenario.SiteOutpost}
	if _, err := devseed.SeedPlan(ctx, gw, "", p, opts); err != nil {
		t.Fatal(err)
	}
	opts.Scene = "training"
	if _, err := devseed.SeedPlan(ctx, gw, "", p, opts); err != nil {
		t.Fatal(err)
	}
	all := scope.Set{All: true}
	dsp, err := gw.GetComponent(ctx, "hq-auditorium-1-dsp-1", all)
	if err != nil {
		t.Fatal(err)
	}
	if imp, err := gw.GetSimImpairment(ctx, dsp.ID); err != nil || !imp.Unplugged {
		t.Fatalf("the DSP after the scene landed on a wired lab: %+v %v, want it unplugged", imp, err)
	}
	if _, err := gw.SetSimImpairment(ctx, "", dsp.ID, impair.Impairment{}); err != nil {
		t.Fatal(err)
	}
	if _, err := devseed.SeedPlan(ctx, gw, "", p, opts); err != nil {
		t.Fatal(err)
	}
	if imp, err := gw.GetSimImpairment(ctx, dsp.ID); err != nil || imp.Unplugged {
		t.Fatalf("a lifted fault after a re-seed: %+v %v, want it still lifted", imp, err)
	}
}

// A scene layers onto the scenario it names (#2932): asked of another
// scenario's plan, it is refused.
func TestASceneRefusesAnotherScenariosPlan(t *testing.T) {
	t.Parallel()
	p := corporatePlan(t, 20)
	p.Scenario = "elsewhere"
	if _, err := devseed.ShippedScene("training", p); err == nil || !strings.Contains(err.Error(), "layers onto the corporate scenario") {
		t.Fatalf("the training scene on another scenario: %v, want a refusal", err)
	}
}

// The training scene plants one secret name at the platform, on the conference
// room, and on that room's touch panel (the retired dev fleet's
// TestDevFleetPlantsASecretCascade, on the one world, #2935): the panel sees its
// own copy win over the room's over the platform's, a sibling in the room sees
// the room's win over the platform's, and anywhere else the platform's stands
// alone. The resolver orders the copies winner first.
func TestTrainingSceneSecretCascadeResolvesWinnerFirst(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("needs Postgres")
	}
	ctx, gw, _ := seedTrainingScene(t, true)
	all := scope.Set{All: true}
	copies := func(name string) []storage.ResolvedSecret {
		t.Helper()
		c, err := gw.GetComponent(ctx, name, all)
		if err != nil {
			t.Fatal(err)
		}
		rs, err := gw.ResolveSecrets(ctx, c.ID, all, scope.Set{All: true})
		if err != nil {
			t.Fatalf("resolve secrets: %v", err)
		}
		var out []storage.ResolvedSecret
		for _, r := range rs {
			if r.Name == "sim-panel-login" {
				out = append(out, r)
			}
		}
		return out
	}
	want := func(what string, got []storage.ResolvedSecret, kinds ...string) {
		t.Helper()
		if len(got) != len(kinds) {
			t.Fatalf("%s: %d copies of sim-panel-login, want %d (%v)", what, len(got), len(kinds), got)
		}
		for i, k := range kinds {
			if got[i].OwnerKind != k {
				t.Errorf("%s: copy %d is owned at %q, want %q", what, i, got[i].OwnerKind, k)
			}
			if got[i].Winner != (i == 0) {
				t.Errorf("%s: copy %d (%s) winner = %v, want %v", what, i, got[i].OwnerKind, got[i].Winner, i == 0)
			}
		}
	}
	field := func(r storage.ResolvedSecret, name string) string {
		for _, f := range r.Fields {
			if f.Name == name {
				return f.Value
			}
		}
		return ""
	}
	panel := copies("hq-divisible-conference-1-touch-control-1")
	want("the conference room's touch panel", panel, "component", "location", "platform")
	if panel[0].OwnerName != "hq-divisible-conference-1-touch-control-1" {
		t.Errorf("the component copy is owned by %q, want the panel", panel[0].OwnerName)
	}
	if a, b := field(panel[0], "username"), field(panel[1], "username"); a == "" || a == b {
		t.Errorf("the panel's copy username %q is not distinguishable from the room's %q", a, b)
	}
	want("a sibling in the conference room", copies("hq-divisible-conference-1-camera-1"), "location", "platform")
	want("a component in another room", copies("hq-auditorium-1-camera-1"), "platform")
}

// The training scene plants a fault inside the training room's presenter mic
// (#3220): beside the simulator its impairment holds battery-low, one its
// family declares; with no outpost the reading an outpost would have landed,
// which the shipped battery-low rule raises.
func TestTrainingScenePresenterMicBatteryRunsLow(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("needs Postgres")
	}
	const mic = "hq-training-room-1-presenter-mic-1"
	all := scope.Set{All: true}
	ctx, gw, _ := seedTrainingScene(t, true)
	c, err := gw.GetComponent(ctx, mic, all)
	if err != nil {
		t.Fatal(err)
	}
	if imp, err := gw.GetSimImpairment(ctx, c.ID); err != nil || len(imp.Faults) != 1 || imp.Faults[0].Name != "battery-low" {
		t.Fatalf("the presenter mic's impairment: %+v %v, want battery-low", imp, err)
	}
	ctx, gw, _ = seedTrainingScene(t, false)
	as, err := gw.ListAlarms(ctx, mic, storage.AlarmFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(as) != 1 || as[0].RaisedByRule == nil || *as[0].RaisedByRule != "battery-low" {
		t.Fatalf("the presenter mic's alarms: %+v, want battery-low's", as)
	}
}

// The docs capture (#3501) waits for the lab's standing alarms before any shot,
// on a lab with no outpost. It may only wait on a rule that lab can raise: a
// rule on a probe key binds only where an endpoint probes that key (#3334), and
// a lab with no outpost plants no endpoints, so a rule the capture names that
// binds nowhere would never open and the wait would run out. This runs the real
// alarm evaluation on the no-outpost training seed, with the silent outpost the
// lab holds (its check-in age past 90 s), and asserts an alarm is open for each
// rule the capture's wait names.
func TestCaptureWaitsOnlyForAlarmsANoOutpostLabCanRaise(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("needs Postgres")
	}
	script, err := os.ReadFile("../../docs/screenshots/capture.sh")
	if err != nil {
		t.Fatal(err)
	}
	// The wait names its rules as .name == "rule", the quotes escaped inside
	// the jq program that checks the silent outpost.
	var rules []string
	for _, m := range regexp.MustCompile(`\.name == \\?"([a-z-]+)\\?"`).FindAllSubmatch(script, -1) {
		rules = append(rules, string(m[1]))
	}
	if len(rules) == 0 {
		t.Fatal("capture.sh names no rule to wait for")
	}

	ctx, gw, conn := openSeededGateway(t)
	if _, err := devseed.SeedPlan(ctx, gw, "", corporatePlan(t, 20), devseed.PlanOptions{Scene: "training"}); err != nil {
		t.Fatal(err)
	}
	all := scope.Set{All: true}
	// The silent outpost: claimed, with nothing behind it, so its check-in age
	// passes 90 s (the lab's seedSilentOutpost; the server's timer writes the age).
	planOutposts(t, ctx, gw, "edge-hq")
	if _, err := conn.Exec(ctx, `update outpost set enrolled_at = now() where name = 'edge-hq'`); err != nil {
		t.Fatal(err)
	}
	checkins, err := gw.OutpostCheckins(ctx)
	if err != nil || len(checkins) != 1 {
		t.Fatalf("outpost checkins = %+v, %v, want the one claimed outpost", checkins, err)
	}
	now := time.Now().UTC()
	if err := gw.RecordPlatformMetrics(ctx, []storage.PlatformMetric{{ComponentID: checkins[0].ComponentID, Key: writerclass.CheckinAge, Value: 120, TS: now}}); err != nil {
		t.Fatal(err)
	}
	// Judge as the server's sweep does once every sustain has passed.
	if err := gw.SweepEventRules(ctx, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := gw.ReconcileEventRules(ctx, &storage.RuleReconcileState{}); err != nil {
		t.Fatal(err)
	}

	list, err := gw.ListEventRules(ctx, all)
	if err != nil {
		t.Fatal(err)
	}
	open := map[string]int{}
	for _, r := range list {
		open[r.Name] = r.OpenAlarms
	}
	for _, rule := range rules {
		if open[rule] == 0 {
			t.Errorf("the capture waits for %s to open an alarm, but the no-outpost lab holds none open", rule)
		}
	}
}
