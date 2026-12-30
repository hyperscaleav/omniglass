package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/lab"
	labscenario "github.com/hyperscaleav/omniglass/internal/lab/scenario"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/secret"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// seed-dev seeds the one world by default (#2933, ADR-2863): the corporate
// scenario at 20 systems with the training scene, its endpoints on an outpost
// per site, against a real database. A re-run changes nothing.
func TestSeedDevSeedsTheCorporateWorldWithTheTrainingScene(t *testing.T) {
	cmd := newSeedDevCmd()
	// The scene's flag has no default of its own: unset, it is the scenario's
	// (lab.SceneFor), training on the default world.
	if lab.SceneFor(lab.DefaultScenario) != "training" {
		t.Fatalf("the default world's scene is %q, want training", lab.SceneFor(lab.DefaultScenario))
	}
	for name, want := range map[string]string{"scenario": "corporate", "systems": "0", "scene": ""} {
		if got := cmd.Flags().Lookup(name).DefValue; got != want {
			t.Fatalf("seed-dev --%s defaults to %q, want %q", name, got, want)
		}
	}
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	t.Setenv("OMNIGLASS_DSN", dsn)
	t.Setenv("OMNIGLASS_DATA_DIR", t.TempDir())
	run := func() string {
		t.Helper()
		var out bytes.Buffer
		if err := runSeedDev(ctx, &out, seedDevFlags{scenario: lab.DefaultScenario, scene: lab.DefaultScene, simFleet: true}); err != nil {
			t.Fatalf("seed-dev: %v\n%s", err, out.String())
		}
		return out.String()
	}
	if out := run(); !strings.Contains(out, "corporate") || !strings.Contains(out, "20 systems") || !strings.Contains(out, "training") {
		t.Errorf("seed-dev says %q, want the world, its size and its scene named", out)
	}
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	all := scope.Set{All: true}
	count := func() (int, int, int) {
		ss, _ := gw.ListSystems(ctx, all)
		cs, _ := gw.ListComponents(ctx, all)
		es, _ := gw.ListEndpoints(ctx, all)
		return len(ss), len(cs), len(es)
	}
	s1, c1, e1 := count()
	// The world's systems, beside the boot seed's platform system.
	if s1 != lab.DefaultSystems+1 || e1 == 0 {
		t.Fatalf("seed-dev seeded %d systems and %d endpoints, want the world's %d and the platform's, with their endpoints", s1, e1, lab.DefaultSystems)
	}
	for _, o := range []string{"edge-hq", "edge-regional-01", "edge-branch-01"} {
		if _, err := gw.GetOutpost(ctx, o, all); err != nil {
			t.Errorf("seed-dev's site outpost %s: %v", o, err)
		}
	}
	// Each site's top location names its outpost (#3514), so the console shows
	// the binding set and every device under the site takes it.
	bindings, err := gw.ListOutpostBindings(ctx, all, all, true)
	if err != nil {
		t.Fatal(err)
	}
	bound := map[string]string{}
	for _, b := range bindings {
		if b.OwnerKind == "location" && b.Outpost != nil {
			bound[b.OwnerName] = *b.Outpost
		}
	}
	for site, outpost := range map[string]string{"hq": "edge-hq", "regional-01": "edge-regional-01", "branch-01": "edge-branch-01"} {
		if bound[site] != outpost {
			t.Errorf("the site location %s is bound to %q, want %q (bindings %v)", site, bound[site], outpost, bound)
		}
	}
	// No seeded endpoint is pinned: the site binding alone places it, so
	// re-binding a location below the site moves its endpoints (#3514). The
	// meeting platform is at no location, so that its driver's match covers the
	// whole fleet (#3760), and no binding can place it: its site's outpost is
	// named on its polled endpoint.
	eps, err := gw.ListEndpoints(ctx, all)
	if err != nil {
		t.Fatal(err)
	}
	var probe *storage.Endpoint
	platform := 0
	for i := range eps {
		e := eps[i]
		if e.Component == nil || e.Placement == nil {
			continue
		}
		if *e.Component == "hq-meeting-1" && e.Outpost != nil && *e.Outpost == "edge-hq" {
			platform++
			continue
		}
		if e.OutpostID != nil || e.PinnedToServer {
			t.Errorf("endpoint %s/%s is pinned (outpost %v, server %v), want the site binding to place it", *e.Component, e.Name, e.Outpost, e.PinnedToServer)
		}
		if *e.Component == "hq-divisible-conference-1-main-display-1" {
			probe = &eps[i]
		}
	}
	if platform != 1 {
		t.Errorf("%d of the platform's endpoints are on its site's outpost, want its one polled endpoint", platform)
	}
	if probe == nil {
		t.Fatal("the lab holds no endpoint on hq-divisible-conference-1-main-display-1")
	}
	if p := probe.Placement; p.Outpost == nil || *p.Outpost != "edge-hq" || p.SourceKind != "location" {
		t.Errorf("the display's endpoint is placed %+v, want edge-hq from a location binding", p)
	}
	regional := "edge-regional-01"
	if _, err := gw.SetOutpostBinding(ctx, "", "location", "hq-tower", &regional, storage.AnyOutpost, all, all, false, storage.SecretUse{Read: all, Bind: all, Admin: scope.Set{All: true}}); err != nil {
		t.Fatal(err)
	}
	moved, err := gw.GetEndpoint(ctx, probe.ID, all)
	if err != nil {
		t.Fatal(err)
	}
	if p := moved.Placement; p == nil || p.Outpost == nil || *p.Outpost != regional || p.SourceKind != "location" || p.SourceName != "hq-tower" {
		t.Errorf("after binding hq-tower the endpoint is placed %+v, want %s from location hq-tower", p, regional)
	}
	if err := gw.DeleteOutpostBinding(ctx, "", "location", "hq-tower", all, all, false, storage.SecretUse{Read: all, Bind: all, Admin: scope.Set{All: true}}); err != nil {
		t.Fatal(err)
	}
	for _, u := range []string{"operator", "viewer-hq", "tech-regional"} {
		if _, err := gw.ResolveUsername(ctx, u); err != nil {
			t.Errorf("the training scene's %s: %v", u, err)
		}
	}
	run()
	if again, err := gw.ListOutpostBindings(ctx, all, all, true); err != nil || len(again) != len(bindings) {
		t.Fatalf("a second seed-dev changed the bindings: %d then %d (%v)", len(bindings), len(again), err)
	}
	if s2, c2, e2 := count(); s2 != s1 || c2 != c1 || e2 != e1 {
		t.Fatalf("a second seed-dev changed the fleet: %d/%d/%d then %d/%d/%d", s1, c1, e1, s2, c2, e2)
	}
}

// A database holding another fleet (a lab kept at another size) is refused by
// a bare seed-dev (#2933), naming how to start over, rather than laying the
// world over the fleet it holds, and never naming the retired dev fleet.
func TestSeedDevRefusesADatabaseHoldingAnotherFleet(t *testing.T) {
	ctx := context.Background()
	t.Setenv("OMNIGLASS_DSN", storagetest.NewDSN(t))
	t.Setenv("OMNIGLASS_DATA_DIR", t.TempDir())
	var out bytes.Buffer
	if err := runSeedDev(ctx, &out, seedDevFlags{scenario: lab.DefaultScenario, systems: 3, simFleet: true}); err != nil {
		t.Fatalf("seed-dev at 3 systems: %v", err)
	}
	err := runSeedDev(ctx, &out, seedDevFlags{scenario: lab.DefaultScenario, scene: lab.DefaultScene, simFleet: true})
	if err == nil || strings.Contains(err.Error(), "--scenario dev") || !strings.Contains(err.Error(), "seed an empty database") {
		t.Fatalf("a bare seed-dev over another size's fleet = %v, want a refusal that starts over and does not name --scenario dev", err)
	}
}

// seed-dev refuses the scenario names the hand-seeded dev fleet carried, naming
// the ones that exist (#2935), and seeds the empty install as nothing.
func TestSeedDevRefusesRetiredScenariosAndSeedsEmpty(t *testing.T) {
	for _, name := range []string{"dev", "large", "degraded", "storm"} {
		root := newRoot("test", "")
		var out strings.Builder
		root.SetOut(&out)
		root.SetErr(&out)
		root.SetArgs([]string{"seed-dev", "--scenario", name})
		err := root.Execute()
		if err == nil || !strings.Contains(err.Error(), `unknown scenario "`+name+`" (known: corporate`) || !strings.Contains(err.Error(), "empty") {
			t.Errorf("seed-dev --scenario %s = %v, want a refusal naming the scenarios that exist", name, err)
		}
	}
	ctx := context.Background()
	t.Setenv("OMNIGLASS_DSN", storagetest.NewDSN(t))
	t.Setenv("OMNIGLASS_DATA_DIR", t.TempDir())
	var out bytes.Buffer
	if err := runSeedDev(ctx, &out, seedDevFlags{scenario: lab.EmptyScenario}); err != nil {
		t.Fatalf("seed-dev --scenario empty: %v", err)
	}
}

// seed-dev marks its database a lab (#3285), so a server started with --lab
// takes it and serves the lab's templates. A re-run keeps the same mark, and
// the empty install, which is no lab, stays unmarked.
func TestSeedDevMarksItsDatabaseALab(t *testing.T) {
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	t.Setenv("OMNIGLASS_DSN", dsn)
	t.Setenv("OMNIGLASS_DATA_DIR", t.TempDir())
	seed := func(f seedDevFlags) {
		t.Helper()
		var out bytes.Buffer
		if err := runSeedDev(ctx, &out, f); err != nil {
			t.Fatalf("seed-dev: %v\n%s", err, out.String())
		}
	}
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()

	seed(seedDevFlags{scenario: lab.EmptyScenario})
	if st, err := gw.LabState(ctx); err != nil || st.Marked {
		t.Fatalf("after the empty install the lab state is %+v (err %v), want no mark", st, err)
	}

	seed(seedDevFlags{scenario: lab.DefaultScenario, scene: lab.DefaultScene, simFleet: true})
	first, err := gw.LabState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !first.Marked {
		t.Fatal("seed-dev left its database unmarked, so server --lab refuses it")
	}
	if err := storage.CheckLabMark(true, first.Marked, first.HoldsData); err != nil {
		t.Errorf("a lab server refuses the seed-dev database: %v", err)
	}

	seed(seedDevFlags{scenario: lab.DefaultScenario, scene: lab.DefaultScene, simFleet: true})
	again, err := gw.LabState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !again.Marked || !again.MarkedAt.Equal(first.MarkedAt) {
		t.Errorf("a second seed-dev changed the mark: %+v then %+v", first, again)
	}
}

// A refused seed-dev leaves the database unmarked (#3285): the mark is what
// lets server --lab take a database, so a refusal must not grant it.
func TestSeedDevRefusalLeavesTheDatabaseUnmarked(t *testing.T) {
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	t.Setenv("OMNIGLASS_DSN", dsn)
	t.Setenv("OMNIGLASS_DATA_DIR", t.TempDir())
	gw, err := storage.NewPG(ctx, dsn, storage.WithSecretProvider(secret.NewStaticProvider(bytes.Repeat([]byte{0x7}, 32))))
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	m, err := labscenario.Shipped(lab.DefaultScenario)
	if err != nil {
		t.Fatal(err)
	}
	// A fleet at another size, laid without the mark.
	var out bytes.Buffer
	if err := seedDevPlan(ctx, &out, gw, m, seedDevFlags{systems: 3, simFleet: true}); err != nil {
		t.Fatalf("seed the other fleet: %v", err)
	}
	err = runSeedDev(ctx, &out, seedDevFlags{scenario: lab.DefaultScenario, simFleet: true})
	if err == nil || !strings.Contains(err.Error(), "seed an empty database") {
		t.Fatalf("seed-dev over another fleet = %v, want a refusal", err)
	}
	if st, err := gw.LabState(ctx); err != nil || st.Marked {
		t.Fatalf("after a refused seed-dev the lab state is %+v (err %v), want no mark", st, err)
	}
}
