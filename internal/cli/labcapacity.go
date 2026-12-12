package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/hyperscaleav/omniglass/internal/lab"
	"github.com/hyperscaleav/omniglass/internal/labfootprint"
)

// labCapacityOpts are `lab capacity`'s flags (#3454).
type labCapacityOpts struct {
	systems  int
	scenario string
	// attach is true when --systems was not given: read the lab already
	// running.
	attach   bool
	image    string
	warmup   time.Duration
	window   time.Duration
	every    time.Duration
	jsonPath string
}

func labCapacityOptsFrom(cmd *cobra.Command) labCapacityOpts {
	fs := cmd.Flags()
	o := labCapacityOpts{attach: !fs.Changed("systems")}
	o.systems, _ = fs.GetInt("systems")
	o.scenario, _ = fs.GetString("scenario")
	o.image, _ = fs.GetString("image")
	o.warmup, _ = fs.GetDuration("warmup")
	o.window, _ = fs.GetDuration("window")
	o.every, _ = fs.GetDuration("every")
	o.jsonPath, _ = fs.GetString("json")
	return o
}

// check refuses the flags a capacity measurement cannot run on, before any
// container is touched.
func (o labCapacityOpts) check() error {
	switch {
	case o.systems < 0:
		return fmt.Errorf("--systems %d: want a count of systems, or 0 for an install with none", o.systems)
	case o.warmup < 0:
		return fmt.Errorf("--warmup %s: want zero or more", o.warmup)
	case o.every <= 0:
		return fmt.Errorf("--every %s: want the time between reads of the capacity view, more than zero", o.every)
	case o.window < o.every:
		return fmt.Errorf("--window %s is shorter than --every %s: the window must hold at least one read", o.window, o.every)
	case o.attach && o.image != "":
		return errors.New("--image names the image of a lab this run brings up: add --systems, or drop --image to read the lab already running")
	case !o.attach && o.systems > 0 && o.scenario == "":
		return errors.New("--scenario: name the scenario to bring up")
	}
	return nil
}

// newLabCapacityCmd is `omniglass lab capacity` (#3454): what the platform's
// own capacity view reports for a running lab.
func newLabCapacityCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "capacity",
		Short: "Read the platform's own capacity view across a steady window of a scale lab: each queue's actual utilization, evaluations a second, the pipeline's predicted utilization, and the host's CPU steal and load",
		Long: "Brings up a throwaway lab of --systems systems of --scenario, waits --warmup, then reads GET /platform/capacity (the view " +
			"behind Platform health, Capacity) every --every for --window, signed in as the lab's dev admin, and removes the lab. " +
			"It writes one JSON file: every read, their average, and the lab's conditions (the image version, the size, the scenario, " +
			"the systems per standard, the host's CPU steal share and load average).\n\n" +
			"The figure to read is the evaluation queue's actual utilization: the share of the evaluation pipeline's worker time that was busy, " +
			"the Actual bar on the page. A queue that reported nothing in a read is left out of that read, never counted as zero.\n\n" +
			"--systems 0 is an install with no systems, only the platform's own rules. With no --systems it reads the scale lab already running.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			o := labCapacityOptsFrom(cmd)
			if err := o.check(); err != nil {
				return err
			}
			ctx := cmd.Context()
			_, daemon, err := labEngine(ctx, cmd.ErrOrStderr())
			if err != nil {
				return err
			}
			cfg := labfootprint.CapacityConfig{
				Scenario: o.scenario, Systems: o.systems, Image: o.image, DockerHost: daemon.Host,
				ReadyTimeout: defaultScaleTimeout, Warmup: o.warmup, Window: o.window, Every: o.every,
				Out: cmd.ErrOrStderr(), LabLog: cmd.ErrOrStderr(),
			}
			if !o.attach {
				if cfg.Binary, err = os.Executable(); err != nil {
					return err
				}
			}
			rep, err := labfootprint.MeasureCapacity(ctx, cfg)
			if err != nil {
				return err
			}
			fmt.Fprint(cmd.OutOrStdout(), "\n"+rep.Table())
			if o.jsonPath == "" {
				return nil
			}
			b, err := json.MarshalIndent(rep, "", "  ")
			if err != nil {
				return err
			}
			if err := os.WriteFile(o.jsonPath, append(b, '\n'), 0o644); err != nil {
				return err
			}
			fmt.Fprintf(cmd.ErrOrStderr(), "wrote %s\n", o.jsonPath)
			return nil
		},
	}
	f := cmd.Flags()
	f.Int("systems", 0, "bring up a throwaway lab of this many systems (0 is an install with none), read it and remove it; leave it out to read the scale lab already running")
	f.String("scenario", lab.MeasureScenario, "the scale scenario a --systems lab runs (university for the capacity ladder)")
	f.String("image", "", "the image a --systems lab runs; empty is this binary's own build")
	f.Duration("warmup", 10*time.Minute, "how long the lab runs before the window starts")
	f.Duration("window", 30*time.Minute, "the steady window the view is read across")
	f.Duration("every", labfootprint.DefaultCapacityEvery, "the time between reads of the view in the window")
	f.String("json", "lab-capacity.json", "write the figures here as JSON; empty writes none")
	return cmd
}
