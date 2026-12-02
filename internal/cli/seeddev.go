package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/hyperscaleav/omniglass/internal/config"
	"github.com/hyperscaleav/omniglass/internal/devseed"
	"github.com/hyperscaleav/omniglass/internal/lab"
	labscenario "github.com/hyperscaleav/omniglass/internal/lab/scenario"
	"github.com/hyperscaleav/omniglass/internal/migrate"
	"github.com/hyperscaleav/omniglass/internal/secret"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/spf13/cobra"
)

// seedDevFlags are seed-dev's options: the world or seeded fleet, its size
// and scene, and the simulated fleet's wiring.
type seedDevFlags struct {
	scenario string
	// systems sizes a scale lab scenario; 0 is the default size.
	systems int
	// scene layers a scene onto a scale lab scenario's world.
	scene         string
	simFleet      bool
	simPortOffset int
}

func newSeedDevCmd() *cobra.Command {
	var f seedDevFlags
	cmd := &cobra.Command{
		Use:   "seed-dev",
		Short: "Seed a dev database with an example fleet, its people and grants (idempotent; never for production)",
		Long: "Populate a fresh dev database with an example fleet so a dev stack comes up " +
			"with locations, sign-in-able users, and their grants instead of empty. The same " +
			"trusted direct-DB lane as bootstrap, and idempotent, so a re-run changes nothing. " +
			"Not for production: these are operator rows, not ship-with reference data.\n\n" +
			"By default it seeds the lab's one world (ADR-2863): the " + lab.DefaultScenario + " scenario at " +
			strconv.Itoa(lab.DefaultSystems) + " systems with the " + lab.DefaultScene + " scene, its simulated " +
			"endpoints on an outpost per site. --scenario picks a scale lab scenario (" + strings.Join(labscenario.Names(), ", ") +
			", sized by --systems) or a seeded fleet:\n" + scenarioHelp(),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if cmd.Flags().Changed("scene") || cmd.Flags().Changed("systems") {
				if _, err := labscenario.Shipped(f.scenario); err != nil {
					return fmt.Errorf("--scene and --systems shape a scale lab scenario's world (%s); %q is a seeded fleet", strings.Join(labscenario.Names(), ", "), f.scenario)
				}
			}
			return runSeedDev(cmd.Context(), cmd.OutOrStdout(), f)
		},
	}
	cmd.Flags().BoolVar(&f.simFleet, "sim-fleet", true, "wire the simulated fleet: addresses and endpoints for every component the simulator serves, on the outpost that collects it (a lab's outpost collects from them)")
	cmd.Flags().IntVar(&f.simPortOffset, "sim-port-offset", 0, "the lift the simulator applies to ports below 1024, which the simulated fleet's endpoints target: 0 for one that binds the real ports (in a container, as the lab's does), or the --port-offset of a simulator run unprivileged on a host")
	cmd.Flags().StringVar(&f.scenario, "scenario", lab.DefaultScenario, "the world or fleet to seed (see above)")
	cmd.Flags().IntVar(&f.systems, "systems", 0, fmt.Sprintf("the size a scale lab scenario resolves to; 0 is %d", lab.DefaultSystems))
	cmd.Flags().StringVar(&f.scene, "scene", lab.DefaultScene, "the scene to layer onto a scale lab scenario's world ("+strings.Join(labscenario.SceneNames(), ", ")+"); empty for none")
	return cmd
}

// scenarioHelp lists the scenarios from the registry, so the help never drifts
// from what the flag accepts.
func scenarioHelp() string {
	var b strings.Builder
	for _, s := range devseed.Scenarios() {
		fmt.Fprintf(&b, "  %-9s %s\n", s.Name, s.Summary)
	}
	return b.String()
}

// runSeedDev ensures the schema and reference data exist, then installs the
// example fleet idempotently (the same trusted lane as bootstrap): a scale lab
// scenario's world through the plan seeder, or a seeded fleet. The audit actor
// is left empty: these are system-seeded dev rows, not an operator action.
func runSeedDev(ctx context.Context, out io.Writer, f seedDevFlags) error {
	m, scaleErr := labscenario.Shipped(f.scenario)
	var sc devseed.Scenario
	if scaleErr != nil {
		var err error
		if sc, err = devseed.LookupScenario(f.scenario); err != nil {
			return fmt.Errorf("%w; scale lab scenarios: %s", err, strings.Join(labscenario.Names(), ", "))
		}
	}
	c := cfg()
	if err := migrate.Run(c.DSN); err != nil {
		return err
	}
	// The same key the server loads, so the secrets the dev fleet seeds (the
	// simulator's SNMP community) are ones the server can decrypt.
	kek, _, err := secret.LoadKEK(config.Get, c.DataDir, func(msg string) { fmt.Fprintln(os.Stderr, "warning: "+msg) })
	if err != nil {
		return err
	}
	gw, err := storage.NewPG(ctx, c.DSN, storage.WithSecretProvider(secret.NewStaticProvider(kek)))
	if err != nil {
		return err
	}
	defer gw.Close()
	if err := seed.Run(ctx, gw); err != nil {
		return err
	}
	if scaleErr == nil {
		return seedDevPlan(ctx, out, gw, m, f)
	}
	if err := devseed.RunScenario(ctx, gw, "", sc, devseed.Options{SimFleet: f.simFleet, SimPortOffset: f.simPortOffset}); err != nil {
		return err
	}
	// Report the fixture's size so the message never drifts from the data. Roots
	// are the locations with no parent, whatever their type: location types are
	// customer data, so nothing here counts by a type's name. Users all share the
	// 'dev' password.
	doc, err := sc.Doc()
	if err != nil {
		return err
	}
	roots := 0
	for _, l := range doc.Locations {
		if l.Parent == "" {
			roots++
		}
	}
	fmt.Fprintf(out, "dev scenario %q seeded: %d top-level locations, %d locations in all, %d components, %d users (password 'dev').\n",
		sc.Name, roots, len(doc.Locations), len(doc.Components), len(doc.Users))
	return nil
}

// seedDevPlan seeds a scale lab scenario's world at its size (the default
// when none is given) through the plan seeder, with its scene, each site's
// simulated endpoints on that site's outpost, made here when missing. The
// plan seeder reconciles what exists, so a re-run changes nothing.
func seedDevPlan(ctx context.Context, out io.Writer, gw storage.Gateway, m *labscenario.Manifest, f seedDevFlags) error {
	if f.systems == 0 {
		f.systems = lab.DefaultSystems
	}
	cat, err := labscenario.ShippedCatalog()
	if err != nil {
		return err
	}
	plan, err := labscenario.Resolve(m, cat, f.systems)
	if err != nil {
		return err
	}
	// A database holding another fleet (the dev fleet, seeded before the
	// default moved) is refused, not laid over: the same check a kept lab runs.
	worlds, err := labscenario.SiteWorlds(m, cat, plan)
	if err != nil {
		return err
	}
	if err := checkKeptScaleLab(ctx, gw, plan, worlds, storage.LabPlan{}, "seed-dev", "seed an empty database"); err != nil {
		return err
	}
	if f.simFleet {
		if err := ensureSiteOutposts(ctx, gw, plan); err != nil {
			return fmt.Errorf("seed-dev: %w", err)
		}
	}
	res, err := devseed.SeedPlan(ctx, gw, "", plan, devseed.PlanOptions{Endpoints: f.simFleet, OutpostFor: labscenario.SiteOutpost,
		PortOffset: f.simPortOffset, Scene: f.scene})
	if err != nil {
		return err
	}
	if f.simFleet {
		if err := placeSiteOutposts(ctx, gw, plan); err != nil {
			return fmt.Errorf("seed-dev: %w", err)
		}
	}
	line := fmt.Sprintf("seeded scenario %s at %d systems: %d sites, %d components, %d simulated endpoints", m.Name, plan.Totals.Systems, len(plan.Sites), res.Components, res.Endpoints)
	if f.scene != "" {
		line += ", with the " + f.scene + " scene (its people share the password 'dev')"
	}
	fmt.Fprintln(out, line+".")
	return nil
}
