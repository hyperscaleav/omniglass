package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/lab"
	"github.com/hyperscaleav/omniglass/internal/scope"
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
