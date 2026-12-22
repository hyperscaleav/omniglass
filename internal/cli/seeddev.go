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

// seedDevFlags are seed-dev's options: the world, its size and scene, and the
// simulated fleet's wiring.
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
		Short: "Seed a dev database with the simulated world, its people and grants (idempotent; never for production)",
		Long: "Populate a fresh dev database with the simulated world so a dev stack comes up " +
			"with locations, sign-in-able users, and their grants instead of empty. The same " +
			"trusted direct-DB lane as bootstrap, and idempotent, so a re-run changes nothing. " +
			"Not for production: these are operator rows, not ship-with reference data.\n\n" +
			"By default it seeds the lab's one world (ADR-2863): the " + lab.DefaultScenario + " scenario at " +
			strconv.Itoa(lab.DefaultSystems) + " systems with the " + lab.DefaultScene + " scene, its simulated " +
			"endpoints on an outpost per site. It marks the database a lab, so a server started with --lab takes it and serves the lab's templates. --scenario picks another scale lab scenario (" + strings.Join(labscenario.Names(), ", ") +
			", sized by --systems), or " + lab.EmptyScenario + " for nothing beyond the boot seed: a fresh install's first run.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := lab.CheckScenario(f.scenario); err != nil {
				return err
			}
			if cmd.Flags().Changed("scene") || cmd.Flags().Changed("systems") {
				if _, err := labscenario.Shipped(f.scenario); err != nil {
					return fmt.Errorf("--scene and --systems shape a scale lab scenario's world (%s); %q is an empty install", strings.Join(labscenario.Names(), ", "), f.scenario)
				}
			}
			// The scene defaults to the one written for the scenario's world
			// (lab.SceneFor), so another scenario does not take the default's.
			if !cmd.Flags().Changed("scene") {
				f.scene = lab.SceneFor(f.scenario)
			}
			return runSeedDev(cmd.Context(), cmd.OutOrStdout(), f)
		},
	}
	cmd.Flags().BoolVar(&f.simFleet, "sim-fleet", true, "wire the simulated fleet: addresses and endpoints for every component the simulator serves, on the outpost that collects it (a lab's outpost collects from them)")
	cmd.Flags().IntVar(&f.simPortOffset, "sim-port-offset", 0, "the lift the simulator applies to ports below 1024, which the simulated fleet's endpoints target: 0 for one that binds the real ports (in a container, as the lab's does), or the --port-offset of a simulator run unprivileged on a host")
	cmd.Flags().StringVar(&f.scenario, "scenario", lab.DefaultScenario, "the scenario to seed: a scale lab scenario, or empty")
	cmd.Flags().IntVar(&f.systems, "systems", 0, fmt.Sprintf("the size a scale lab scenario resolves to; 0 is %d", lab.DefaultSystems))
	cmd.Flags().StringVar(&f.scene, "scene", "", "the scene to layer onto a scale lab scenario's world ("+strings.Join(labscenario.SceneNames(), ", ")+"); empty for none; unset, the scenario's own ("+lab.SceneDefaults()+")")
	return cmd
}

// runSeedDev checks the schema, ensures the reference data exists, then installs
// the world idempotently (the same trusted lane as bootstrap): a scale lab
// scenario's world through the plan seeder, or nothing more for the empty
// install. The audit actor is left empty: these are system-seeded dev rows,
// not an operator action.
func runSeedDev(ctx context.Context, out io.Writer, f seedDevFlags) (err error) {
	if err := lab.CheckScenario(f.scenario); err != nil {
		return err
	}
	m, scaleErr := labscenario.Shipped(f.scenario)
	c := cfg()
	db, err := openDatabase(ctx, &c, "seed-dev", commandLogger())
	if err != nil {
		return err
	}
	defer closeDatabase(db, &err)
	if err := migrate.Check(c.DSN); err != nil {
		return err
	}
	// The same key the server loads, so the secrets the world seeds (the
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
	if err := refuseRetiredDevFleet(ctx, gw, "seed-dev", "seed an empty database"); err != nil {
		return err
	}
	if scaleErr != nil {
		fmt.Fprintln(out, "empty install: nothing beyond the boot seed.")
		return nil
	}
	if err := seedDevPlan(ctx, out, gw, m, f); err != nil {
		return err
	}
	// The world is the lab's, so the database is marked a lab: a server started
	// with --lab takes it and serves the lab's templates (#3285). Marked only
	// after the seed passed its refusals, so a database holding another fleet
	// stays unmarked.
	if err := gw.MarkLab(ctx); err != nil {
		return fmt.Errorf("seed-dev: %w", err)
	}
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
	// A database holding another fleet is refused, not laid over: the same
	// check a kept lab runs.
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
	res, err := devseed.SeedPlan(ctx, gw, "", plan, devseed.PlanOptions{Endpoints: f.simFleet, OutpostFor: labscenario.SiteOutpost, Unpinned: true,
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
