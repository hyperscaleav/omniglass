package cli

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/busca"
	"github.com/hyperscaleav/omniglass/internal/config"
	"github.com/hyperscaleav/omniglass/internal/devseed"
	"github.com/hyperscaleav/omniglass/internal/lab"
	labscenario "github.com/hyperscaleav/omniglass/internal/lab/scenario"
	"github.com/hyperscaleav/omniglass/internal/migrate"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/secret"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/settings"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/sim/calendar"
	"github.com/hyperscaleav/omniglass/sim/world"
)

// newLabCmd is `omniglass lab`: a working omniglass on Docker with one
// command, to learn on (#1193). `lab run` is the run mode (ADR-0058: a run
// mode is a verb under its noun); `lab seed` is its one-off, run inside the
// lab's own image, and hidden.
func newLabCmd(version, imageDigest string) *cobra.Command {
	group := &cobra.Command{
		Use:   "lab",
		Short: "A working omniglass on Docker, to learn on",
	}
	group.AddCommand(newLabRunCmd(version, imageDigest), newLabSandboxCmd(version, imageDigest), newLabMeasureCmd(), newLabPerfCmd(), newLabSoakCmd(), newLabSeedCmd())
	return group
}

func newLabRunCmd(version, imageDigest string) *cobra.Command {
	var (
		port         int
		listen       string
		fresh        bool
		keep         bool
		scenario     string
		image        string
		project      string
		systems      int
		plan         bool
		scene        string
		presentation string
		keyEnv       string
		replay       string
		public       bool
		timeZone     string
		script       labScript
		scale        labScale
	)
	cmd := &cobra.Command{
		Use:   "run",
		Short: "Bring up a lab: omniglass, its database and an outpost collecting from a simulated fleet, until Ctrl-C",
		Long: "Brings up a working omniglass on this machine's Docker as one compose project: Postgres, the server, " +
			"and an edge outpost per site, each running the simulator in its own process, serving the simulated world: " +
			"the " + lab.DefaultScenario + " scenario at " + strconv.Itoa(lab.DefaultSystems) + " systems with the " + lab.DefaultScene +
			" scene (people, rules and faults to find) unless --scenario, --systems or --scene say otherwise. " +
			"The outposts collect from the fleet for real, and impairments work. It prints what it is " +
			"doing while it comes up, then the console's address and the login, and holds until Ctrl-C, which removes " +
			"the containers and the network and keeps the data for the next run.\n\n" +
			"Docker is the only requirement. Only the console is published, on 127.0.0.1 (--listen moves it, and says " +
			"what that exposes). A binary built by make runs the image the same make built; a release binary runs its " +
			"release's image. The lab's database is marked as a lab's, and a lab and a real server refuse each other's " +
			"database.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, stop := labSignals(cmd.Context(), script.whilePID, false)
			defer stop()
			return runLab(ctx, cmd.OutOrStdout(), version, labFlags{
				imageDigest: imageDigest, port: port, listen: listen, fresh: fresh, keep: keep, scenario: scenario, image: image, project: project,
				systems: systems, plan: plan, scene: scene, presentation: namedPresentation(cmd, presentation), script: script, scale: scale, omnibotKeyEnv: keyEnv, omnibotReplay: replay,
				public: public, timeZone: timeZone,
			})
		},
	}
	cmd.Flags().IntVar(&port, "port", lab.DefaultPort, "the console's port on this machine; 0 lets Docker pick a free one, printed when the lab is ready")
	cmd.Flags().StringVar(&listen, "listen", lab.DefaultListen, "the address the console is published on; anything but loopback exposes the lab to your network, and its well-known login with it unless "+lab.OwnerPasswordEnv+" gives the owner a password of your own")
	cmd.Flags().BoolVar(&fresh, "fresh", false, "remove the lab's data first and start over from the seed")
	cmd.Flags().StringVar(&scenario, "scenario", lab.DefaultScenario, "the world the lab seeds on its first run: "+strings.Join(lab.Scenarios(), ", ")+" (empty is a fresh install with no world)")
	// The scale lab (#1357): a scenario manifest resolved at a size, brought
	// up as one outpost per site (#1554), or printed with --plan.
	cmd.Flags().IntVar(&systems, "systems", 0, fmt.Sprintf("how many systems a scale lab scenario resolves to; with none, the learner's lab at %d systems with its scenario's own scene (%s), kept between runs. A size makes a scale lab: no scene unless --scene, throwaway unless --keep", lab.DefaultSystems, lab.SceneDefaults()))
	// A kept scale lab (#1633): a soak runs for days through restarts, so
	// its data outlives a stop the way a learner's lab's does.
	cmd.Flags().BoolVar(&keep, "keep", false, "a scale lab: keep its data when it stops, so the next run with the same scenario, size and --keep picks up where it left off (--fresh starts over); with --public, a kept public lab: it keeps its data and history across restarts and upgrades, and every start still leaves the guest the only way in, with every earlier session and token revoked")
	// The one world's scene (#2932, ADR-2863): a learner's lab carries it, a
	// lab that measures does not.
	cmd.Flags().StringVar(&scene, "scene", "", "layer this scene onto the scenario's world ("+strings.Join(labscenario.SceneNames(), ", ")+"); the learner's lab (no --systems) carries its scenario's own ("+lab.SceneDefaults()+"): the people, rules, faults to find and, on the default world, every collection method and worked telemetry")
	cmd.Flags().StringVar(&timeZone, "time-zone", "", "put every site on this time zone, by IANA name (America/New_York), or local for this computer's (env "+lab.TimeZoneEnv+"). Booked meetings fall in the working day there. With none, each site keeps its own location's time zone")
	cmd.Flags().StringVar(&presentation, "presentation", lab.PresentationLab, "how the lab's console renders: "+lab.PresentationLab+" (the lab banner and the simulator's surfaces show) or "+lab.PresentationShowcase+" (the same world with them hidden, to read as a real install)")
	cmd.Flags().BoolVar(&plan, "plan", false, "print the scale lab scenario's resolved plan (sites, systems per standard, components per product) and exit, starting nothing")
	cmd.Flags().StringVar(&image, "image", "", "run this omniglass image instead of the one this binary was built with (env OMNIGLASS_LAB_IMAGE); one that is not this binary's own build is warned about")
	// A live omnibot (#2109): the key stays in the host's env, named here,
	// and reaches the server as an env secret (#2223), seeded or scale lab (#2298).
	cmd.Flags().StringVar(&keyEnv, "omnibot-key-env", "", "run omnibot on a live model (OpenRouter by default) with the key in this environment variable, e.g. OPENROUTER_API_KEY, handed to the server as its env secret lab-omnibot-key; without it, or the shell's own OMNIGLASS_SETTING__ASSISTANT__ and OMNIGLASS_SECRET__ variables, omnibot plays the recording --omnibot-replay names")
	cmd.Flags().StringVar(&replay, "omnibot-replay", "", "the recording omnibot plays when no live model is configured, by name ("+strings.Join(lab.OmnibotReplays(), ", ")+"); default: the one written for the lab's world (a scene's own for a lab with a scene: training on the learner's, campus on the university's; corporate-outage for the bare corporate world; default, which calls nothing, for the empty install)")
	// A public demo (#3226, ruled under #2145): the lab a visitor signs in to.
	cmd.Flags().BoolVar(&public, "public", false, "a public demo: turn guest sign-in on, so visitors sign in as the read-only guest from the sign-in page, disable every other login, the owner's included, play omnibot's recording whatever model key the shell holds, and start over from the seed (implies --fresh unless --keep, and --presentation showcase unless --presentation is given)")
	cmd.Flags().StringVar(&project, "project", lab.DefaultProject, "the Docker compose project name")
	_ = cmd.Flags().MarkHidden("project")
	// For scripts, not learners (the demo pipeline's recorders and the
	// probe, web/e2e/lib/lab.sh, #1197): a throwaway lab of its own project,
	// held for the script's process, saying how to reach it in a file.
	cmd.Flags().BoolVar(&script.ephemeral, "ephemeral", false, "a throwaway lab: its data goes when it stops (needs its own --project)")
	cmd.Flags().StringVar(&script.readyFile, "ready-file", "", "once ready, write how to reach the lab here, as shell assignments")
	cmd.Flags().IntVar(&script.whilePID, "while-pid", 0, "stop the lab once this process is gone")
	// The docs screenshots (#1267) photograph pages that must hold still: a
	// fleet with no outpost collecting from it.
	cmd.Flags().BoolVar(&script.noOutpost, "no-outpost", false, "run no outpost: seed the fleet without the simulated wiring, so nothing collects (needs --ephemeral)")
	// The docs screenshots (#1790) photograph platform health with full
	// sparklines: an hour of the server's figures, made up, for a capture only.
	cmd.Flags().BoolVar(&script.platformHistory, "platform-history", false, "seed an hour of made-up platform history on the server, so platform health draws full lines in a capture (needs --ephemeral)")
	// The single sign-on walkthrough (#2362) signs in through an identity
	// provider on the lab network, which only a script's browser reaches.
	cmd.Flags().BoolVar(&script.sso, "sso", false, "run Dex beside the lab as its identity provider, with single sign-on configured against it and a demo person linked (needs --ephemeral)")
	// The lab footprint (#1277) measures a lab at a chosen cadence profile.
	cmd.Flags().StringVar(&script.cadence, "cadence", "", "the outpost's cadence profile ("+lab.CadenceNames()+"); empty is lab, or walkthrough for a throwaway lab")
	// The scale lab's knobs for proving it: a forced low memory limit shows
	// the refusal without a small machine, and the bring-up's bound.
	cmd.Flags().StringVar(&scale.hostMemory, "host-memory", "", "a scale lab: plan against this much host memory (e.g. 4g) instead of what Docker reports")
	cmd.Flags().DurationVar(&scale.timeout, "ready-timeout", defaultScaleTimeout, "a scale lab: how long its bring-up may take before it is removed, naming what is not up")
	// The delivery table's proof that a refusal reads as loss (#1698).
	cmd.Flags().BoolVar(&scale.induce, "induce-unregistered", false, "a scale lab: make one simulated device answer a property key no driver registers, so its samples are refused (refused-unregistered)")
	// The marketing captures (#2728) photograph a fleet that has been running.
	cmd.Flags().BoolVar(&scale.healthHistory, "health-history", false, "a throwaway scale lab (not --keep): seed the scenario's health storyline, 30 days of made-up health and the alarms behind it, for a capture")
	// The simulator's clock offset (#2800): a lab test places "now" in a meeting.
	cmd.Flags().DurationVar(&scale.simClockOffset, "sim-clock-offset", 0, "a scale lab: run the simulated world's clock this far ahead of real time (e.g. 36h, -90m), so \"now\" falls inside a chosen meeting of the lab calendar; the outpost's collection cadence and every timestamp omniglass stamps stay real")
	for _, name := range []string{"ephemeral", "ready-file", "while-pid", "no-outpost", "platform-history", "sso", "cadence", "host-memory", "ready-timeout", "induce-unregistered", "health-history", "sim-clock-offset"} {
		_ = cmd.Flags().MarkHidden(name)
	}
	return cmd
}

// stopGrace is how long after a sandbox is told to stop another signal is
// taken for the same one.
const stopGrace = 5 * time.Second

// labSignals is a context that ends when the lab is to stop: on Ctrl-C or
// SIGTERM, or on SIGTERM alone when a script holds it.
func labSignals(parent context.Context, whilePID int, sandbox bool) (context.Context, context.CancelFunc) {
	sigs := []os.Signal{os.Interrupt, syscall.SIGTERM}
	if whilePID != 0 {
		// A lab held for a script is the script's to stop, with
		// one SIGTERM from its trap: the terminal's Ctrl-C and
		// hangup, which reach the whole process group, are the
		// script's, a second signal would cut the teardown short,
		// and a reader of its output that went away (the script's
		// prefixer, a tee) must not end it before it tears down.
		signal.Ignore(os.Interrupt, syscall.SIGHUP, syscall.SIGPIPE)
		sigs = sigs[1:]
	}
	var grace time.Duration
	if sandbox {
		// It promises to leave nothing. timeout signals a command and then its
		// whole group, so one stop can arrive as two signals; and a reader of its
		// output that the same signal ended must not end it either.
		grace = stopGrace
		signal.Ignore(syscall.SIGPIPE)
	}
	ctx, stop := signal.NotifyContext(parent, sigs...)
	// A second Ctrl-C during teardown kills the process: the next run
	// reaps what is left.
	go func() { <-ctx.Done(); time.Sleep(grace); stop() }()
	return ctx, stop
}

// runLabScenario resolves a scale lab scenario manifest at --systems and,
// with --plan, prints the plan and starts nothing. Without --plan it brings
// the plan up (#1554): Postgres, the server, and one outpost per site, each
// simulating its site's components, after a check that the host can fit it.
func runLabScenario(ctx context.Context, out io.Writer, m *labscenario.Manifest, f labFlags) error {
	if f.keep && f.script.ephemeral {
		return errors.New("--keep and --ephemeral contradict each other: a kept scale lab keeps its data when it stops, a throwaway one removes it")
	}
	// The learner's lab (#2933, ADR-2863): with no --systems the world runs at
	// the default size with the training scene, and keeps its data unless a
	// script asks for a throwaway one. --systems makes a scale lab, bare and
	// throwaway unless --keep, so its figures measure the fleet.
	learner := f.systems == 0
	if learner {
		f.systems = lab.DefaultSystems
		if f.scene == "" {
			f.scene = lab.SceneFor(m.Name)
		}
	}
	zone, zoneNote, err := labTimeZone(f.timeZone, config.Get(lab.TimeZoneEnv), lab.ThisHost(config.Get("TZ")))
	if err != nil {
		return err
	}
	m = m.InZone(zone)
	cat, err := labscenario.ShippedCatalog()
	if err != nil {
		return err
	}
	plan, err := labscenario.Resolve(m, cat, f.systems)
	if err != nil {
		return err
	}
	// The storyline a lab of this size tells (#2932), refused before anything
	// starts when it names a room the plan has not.
	var storyline string
	if f.scale.healthHistory {
		if storyline, err = storylineAt(m, plan); err != nil && !f.plan {
			return err
		} else if err != nil {
			storyline = err.Error()
		}
	}
	// What the scene breaks on purpose, which the bring-up does not wait on,
	// read before --plan returns, so a scene the plan cannot take is refused
	// there too.
	var planted, faulted []string
	if f.scene != "" {
		faults, err := devseed.ScenePlantedFaults(f.scene, plan)
		if err != nil {
			return err
		}
		planted = plantedLabels(faults)
		if faulted, err = devseed.SceneFaulted(f.scene, plan); err != nil {
			return err
		}
	}
	hostMemory, err := parseByteSize(f.scale.hostMemory)
	if err != nil {
		return fmt.Errorf("--host-memory: %w", err)
	}
	scale := &lab.ScaleRun{
		Shape: func(n int) (int, int, error) {
			p, err := labscenario.Resolve(m, cat, n)
			if err != nil {
				return 0, 0, err
			}
			return len(p.Sites), p.Totals.Components - p.Totals.Passive, nil
		},
		MinSystems: labscenario.MinSystems(m), MaxSystems: labscenario.MaxSystems,
		Cost: lab.MeasuredCost, HostMemory: hostMemory, Timeout: f.scale.timeout,
	}
	if f.plan {
		if err := labscenario.WritePlan(out, plan); err != nil {
			return err
		}
		if storyline != "" {
			fmt.Fprintf(out, "\n%s\n", storyline)
		}
		readHost := f.readHost
		if readHost == nil {
			readHost = scaleHost
		}
		return writeScaleCapacity(ctx, out, scale, plan, readHost)
	}
	// With no outpost (#2932) the lab runs none, and no pusher pushes.
	var outposts []lab.SiteOutpost
	var pushers []lab.Pusher
	if !f.script.noOutpost {
		for _, site := range plan.Sites {
			token, hash, _, err := auth.NewBearerToken()
			if err != nil {
				return err
			}
			outposts = append(outposts, lab.SiteOutpost{Name: labscenario.SiteOutpost(site.Name), Token: token, TokenHash: hex.EncodeToString(hash),
				Components: site.Simulated()})
		}
		if pushers, err = scaleLabPushers(plan, auth.NewBearerToken); err != nil {
			return err
		}
	}
	if f.sandbox {
		outposts, pushers = onOneOutpost(outposts, pushers)
	}
	project := f.project
	if project == lab.DefaultProject && !learner {
		project = lab.ScaleProject
	}
	ephemeral := !f.keep
	if learner {
		ephemeral = f.script.ephemeral
	}
	// A scale lab measures at the lab's own cadence; the learner's lab leaves
	// it to the profile for its kind, so a script's throwaway one runs at the
	// walkthrough cadence its recordings are timed to (#1646), as the dev
	// lab's did.
	cadence := f.script.cadence
	if cadence == "" && !learner {
		cadence = lab.CadenceLab
	}
	if f.omnibotReplay != "" {
		if err := lab.CheckOmnibotReplay(f.omnibotReplay); err != nil {
			return err
		}
	}
	// A sandbox runs code nobody has approved, so it is handed nothing of this
	// shell's: no model key, setting or secret.
	var omnibotKey string
	var settingsEnv []string
	if !f.sandbox {
		if omnibotKey, err = labOmnibotKey(f.omnibotKeyEnv, config.Named); err != nil {
			return err
		}
		if settingsEnv, err = labServerEnv(append(config.Environ(settings.EnvPrefix), config.Environ(secret.EnvPrefix)...)); err != nil {
			return err
		}
		settingsEnv = publicServerEnv(out, f.public, settingsEnv)
	}
	choice, err := lab.SelectImage(f.version, f.imageDigest, labImage(f))
	if err != nil {
		return err
	}
	if f.sandbox {
		// Another image than this binary's is what it is for.
		choice.Warning = ""
		fmt.Fprintf(out, "Starting a sandbox: the %s world at %d systems, %d sites on one outpost, %d simulated components.\n",
			m.Name, plan.Totals.Systems, len(plan.Sites), plan.Simulated())
	} else if learner {
		fmt.Fprintln(out, "Starting your omniglass lab. The first run takes a few minutes; later ones, under one.")
		fmt.Fprintf(out, "The %s world at %d systems, %d sites (an outpost each), with the %s scene.\n", m.Name, plan.Totals.Systems, len(plan.Sites), f.scene)
	} else {
		fmt.Fprintf(out, "Starting a scale lab: scenario %s at %d systems, %d sites (an outpost each), %d simulated components.\n",
			m.Name, plan.Totals.Systems, len(plan.Sites), plan.Simulated())
	}
	if names := labServerEnvNames(settingsEnv); len(names) > 0 {
		fmt.Fprintf(out, "Your server takes %d setting and secret variable(s) from this shell: %s.\n", len(names), strings.Join(names, ", "))
	}
	if zoneNote != "" {
		fmt.Fprintf(out, "Note: %s.\n", zoneNote)
	}
	fmt.Fprintln(out)
	start := f.start
	if start == nil {
		start = startScaleLab
	}
	// A sandbox's database is sized for its container, not for the host.
	var buffers int64
	if f.sandbox {
		buffers = lab.SandboxBuffersMiB
	}
	host, _ := os.Hostname()
	wd, _ := os.Getwd()
	return start(ctx, out, lab.Config{
		Options: lab.Options{
			Project: project, Listen: f.listen, Port: f.port, Image: choice.Ref, Scenario: m.Name,
			Systems: plan.Totals.Systems, SiteOutposts: outposts, Pushers: pushers,
			Owner: lab.CurrentOwner(host), WorkDir: wd,
			Ephemeral: ephemeral, Learner: learner, Cadence: cadence, InduceUnregistered: f.scale.induce, SimClockOffset: f.scale.simClockOffset, TimeZone: zone, TimeZoneNamed: f.timeZone != "", HealthHistory: f.scale.healthHistory,
			NoOutpost: f.script.noOutpost, PlatformHistory: f.script.platformHistory, SSO: f.script.sso, Scene: f.scene, Presentation: f.presentation,
			ServerEnv: settingsEnv, OmnibotKey: omnibotKey, OmnibotReplay: f.omnibotReplay, Public: f.public, PublicKeep: f.public && f.keep, OwnerPassword: f.ownerPassword, OwnerPasswordHash: f.ownerPasswordHash,
			OneOutpost: f.sandbox, SharedBuffersMiB: buffers,
		},
		Sandbox: f.sandbox,
		Image:   choice, Fresh: f.fresh, Hold: true, ReadyFile: f.script.readyFile, WhilePID: f.script.whilePID,
		ScaleRun: scale, PlantedFaults: planted, Faulted: faulted,
	})
}

// labTimeZone is the one zone a run puts every site on (#4301): the one the flag
// names, else the variable's, else none, and each site keeps its own. The note
// says when this computer's, asked for as local, could only be guessed at.
func labTimeZone(flag, env string, host lab.ZoneHost) (zone, note string, err error) {
	named, from := flag, "--time-zone"
	if named == "" {
		named, from = env, lab.TimeZoneEnv
	}
	switch named {
	case "":
		return "", "", nil
	case lab.LocalZone:
		zone, note = host.Zone()
		return zone, note, nil
	}
	if _, err := calendar.LoadZone(named); err != nil {
		return "", "", fmt.Errorf("%s: %w, or %s for this computer's", from, err, lab.LocalZone)
	}
	return named, "", nil
}

// seededScenario is a shipped scenario, every site on the zone lab run handed its
// seed when it named one.
func seededScenario(name string) (*labscenario.Manifest, error) {
	m, err := labscenario.Shipped(name)
	if err != nil {
		return nil, err
	}
	zone := config.Get(lab.TimeZoneEnv)
	if _, err := calendar.LoadZone(zone); err != nil {
		return nil, fmt.Errorf("lab seed: %s: %w", lab.TimeZoneEnv, err)
	}
	return m.InZone(zone), nil
}

// storylineAt says which of the scenario's health storyline a lab of the plan's
// size tells (#2932): how many of its stretches, and the size each other one is
// told from. A storyline that names a room the plan has not is the error.
func storylineAt(m *labscenario.Manifest, plan *labscenario.Plan) (string, error) {
	if m.HealthHistory == nil {
		return "", fmt.Errorf("the %s scenario declares no health storyline for --health-history", m.Name)
	}
	size := plan.Totals.Systems
	told := m.HealthHistory.At(size)
	if missing := plan.MissingStorylineSystems(told); len(missing) > 0 {
		return "", fmt.Errorf("the health storyline names systems a %d-system %s lab has not: %s", size, m.Name, strings.Join(missing, ", "))
	}
	line := fmt.Sprintf("Health storyline (--health-history): %d of %d stretches at %d systems", len(told.Stretches), len(m.HealthHistory.Stretches), size)
	var later []string
	for _, st := range m.HealthHistory.Stretches {
		if st.FromSystems > size {
			later = append(later, fmt.Sprintf("%s from %d systems", st.System.Name, st.FromSystems))
		}
	}
	if len(later) > 0 {
		line += "; " + strings.Join(later, ", ")
	}
	return line + ".", nil
}

// startScaleLab brings a scale lab's config up on this machine's Docker,
// held until it is stopped.
func startScaleLab(ctx context.Context, out io.Writer, cfg lab.Config) error {
	eng, daemon, err := labEngine(ctx, out)
	if err != nil {
		return err
	}
	r := labRunner(eng, daemon, out)
	r.Poll, r.ReadyTimeout = 3*time.Second, cfg.ScaleRun.Timeout
	_, err = r.Run(ctx, cfg)
	return err
}

// writeScaleCapacity follows a plan with its preflight: the estimate from
// the measured costs and, when the Docker host can be read, Postgres's
// shared buffers sized to it and the decision bring-up would make on it. It starts nothing, and a refusal is printed, not
// returned: the plan was asked for, not the lab.
func writeScaleCapacity(ctx context.Context, out io.Writer, scale *lab.ScaleRun, plan *labscenario.Plan, readHost hostReader) error {
	// A passive component (#2932) is placed and simulated by nothing, so it costs no outpost anything.
	simulated := plan.Totals.Components - plan.Totals.Passive
	need := scale.Cost.Estimate(len(plan.Sites), simulated)
	fmt.Fprintf(out, "\nPreflight: about %s of memory and %.1f cores (the server and Postgres, an outpost for each of %d sites, %d simulated components).\n",
		lab.FormatMiB(need.MemMiB), need.CPU, len(plan.Sites), simulated)
	host, err := readHost(ctx, scale.HostMemory)
	if err != nil {
		fmt.Fprintf(out, "No decision: %v\n", err)
		return nil
	}
	c, err := lab.AssessCapacity(*scale, host, plan.Totals.Systems, len(plan.Sites), simulated)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "Postgres's shared buffers, sized to this host and fleet, come to %s: about %s in all.\n",
		lab.FormatMiB(float64(c.BuffersMiB)), lab.FormatMiB(c.Need.MemMiB))
	use := host.Usable()
	fmt.Fprintf(out, "This Docker host can spare %s and %.1f cores (%.0f%% of its %s and %d cores).\n",
		lab.FormatMiB(use.MemMiB), use.CPU, (1-lab.Headroom)*100, lab.FormatMiB(float64(host.MemBytes)/(1<<20)), host.CPUs)
	if err := c.Err(); err != nil {
		fmt.Fprintf(out, "Decision: refused. %v\n", err)
		return nil
	}
	fmt.Fprintln(out, "Decision: fits.")
	return nil
}

// hostReader reads the host a scale lab plans against, with its memory
// forced when forcedMem is set.
type hostReader func(ctx context.Context, forcedMem int64) (lab.HostResources, error)

// scaleHost reads this machine's Docker host for a plan's preflight,
// quietly; a Docker that does not answer is the error.
func scaleHost(ctx context.Context, forcedMem int64) (lab.HostResources, error) {
	eng, _, err := labEngine(ctx, io.Discard)
	if err != nil {
		return lab.HostResources{}, err
	}
	return lab.ScaleHost(ctx, eng, forcedMem)
}

// defaultScaleTimeout bounds a scale lab's bring-up, the seed included.
const defaultScaleTimeout = 20 * time.Minute

// defaultSandboxTimeout bounds a sandbox's start, which does not grow with
// the machine or a kept fleet.
const defaultSandboxTimeout = 10 * time.Minute

// labScale are a scale lab's proving knobs.
type labScale struct {
	hostMemory string
	timeout    time.Duration
	// induce makes one simulated device answer a property key no driver
	// registers (#1698), so the delivery table shows a refusal as loss.
	induce bool
	// healthHistory seeds the scenario's health storyline (#2728) on a
	// throwaway scale lab, for the marketing captures.
	healthHistory bool
	// simClockOffset runs the simulated world's clock this far ahead of real
	// time (#2800), so a lab test stands the calendar's now inside a meeting.
	simClockOffset time.Duration
}

// parseByteSize reads a size like 512m or 4g (binary units; a bare number is
// bytes). Empty is zero.
func parseByteSize(in string) (int64, error) {
	s := strings.ToLower(strings.TrimSpace(in))
	if s == "" {
		return 0, nil
	}
	mult := int64(1)
	switch {
	case strings.HasSuffix(s, "k"):
		mult = 1 << 10
	case strings.HasSuffix(s, "m"):
		mult = 1 << 20
	case strings.HasSuffix(s, "g"):
		mult = 1 << 30
	}
	if mult > 1 {
		s = s[:len(s)-1]
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("%q is not a size like 512m or 4g", in)
	}
	return n * mult, nil
}

// labScript are lab run's script-only settings.
type labScript struct {
	ephemeral       bool
	noOutpost       bool
	platformHistory bool
	sso             bool
	readyFile       string
	whilePID        int
	cadence         string
}

type labFlags struct {
	port                             int
	listen, scenario, image, project string
	fresh, keep                      bool
	systems                          int
	plan                             bool
	// scene seeds a scale lab scenario's scene beside its plan (#2932).
	scene string
	// presentation is how the console renders: lab or showcase (#3225).
	presentation string
	// omnibotKeyEnv names the host env var holding a live model's key.
	omnibotKeyEnv string
	// omnibotReplay names the recording omnibot plays with no live model.
	omnibotReplay string
	// public is a public demo's lab (#3226): guest sign-in alone.
	public bool
	// ownerPassword is the owner's password the environment gave (#4375), and
	// its hash; empty for the well-known login.
	ownerPassword, ownerPasswordHash string
	script                           labScript
	scale                            labScale
	version                          string
	// sandbox runs the lab sealed, in one container (#3945).
	sandbox bool
	// imageDigest is the release image's digest stamped into this binary.
	imageDigest string
	// readHost, when set, stands in for this machine's Docker host in a
	// plan's preflight.
	readHost hostReader
	// timeZone is the zone --time-zone names, "local" for this computer's.
	timeZone string
	// start, when set, stands in for bringing a scale lab's config up on
	// Docker.
	start func(ctx context.Context, out io.Writer, cfg lab.Config) error
}

func runLab(ctx context.Context, out io.Writer, version string, f labFlags) error {
	f.version = version
	if f.public {
		// A public lab renders as the showcase (#3225) unless the run named
		// a presentation: a visitor sees a real install, not the lab's
		// surfaces.
		if f.presentation == "" {
			f.presentation = lab.PresentationShowcase
		}
		// A public lab starts from the seed every run (#2145's nightly
		// reset) unless --keep keeps it (#3577): either way no session,
		// token or password a run before it handed out outlives it, a kept
		// one's seed revoking them all.
		if !f.keep {
			f.fresh = true
		}
		if f.omnibotKeyEnv != "" {
			return errors.New("--public plays omnibot's recording, never a live model: drop --omnibot-key-env")
		}
	}
	// A sandbox is handed nothing of this shell's.
	if password, set := config.Lookup(lab.OwnerPasswordEnv); set && !f.sandbox {
		if f.public {
			return fmt.Errorf("--public leaves the guest the only login, so it takes no owner's password: unset %s", lab.OwnerPasswordEnv)
		}
		hash, err := hashOwnerPassword(password)
		if err != nil {
			return err
		}
		f.ownerPassword, f.ownerPasswordHash = password, hash
	}
	if err := lab.CheckPresentation(f.presentation); err != nil {
		return err
	}
	if f.presentation == "" {
		f.presentation = lab.PresentationLab
	}
	if m, err := labscenario.Shipped(f.scenario); err == nil {
		return runLabScenario(ctx, out, m, f)
	}
	if err := lab.CheckScenario(f.scenario); err != nil {
		return err
	}
	if f.systems != 0 || f.plan {
		return fmt.Errorf("--systems and --plan size a scale lab scenario (%s); %q is an empty install, which has no size",
			strings.Join(labscenario.Names(), ", "), f.scenario)
	}
	if f.scale.induce {
		return fmt.Errorf("--induce-unregistered is a scale lab's (%s); %q is an empty install", strings.Join(labscenario.Names(), ", "), f.scenario)
	}
	if f.scale.simClockOffset != 0 {
		return fmt.Errorf("--sim-clock-offset moves a scale lab's calendar (%s); %q is an empty install", strings.Join(labscenario.Names(), ", "), f.scenario)
	}
	if f.timeZone != "" {
		return fmt.Errorf("--time-zone sets the clock a scale lab's rooms keep (%s); %q is an empty install, which has no rooms", strings.Join(labscenario.Names(), ", "), f.scenario)
	}
	if f.scale.healthHistory {
		return fmt.Errorf("--health-history seeds a scale scenario's storyline (%s); %q is an empty install", strings.Join(labscenario.Names(), ", "), f.scenario)
	}
	if f.scene != "" {
		return fmt.Errorf("--scene layers a scene onto a scale lab scenario's world (%s); %q is an empty install, which has no scene", strings.Join(labscenario.Names(), ", "), f.scenario)
	}
	if f.keep && !f.public {
		return fmt.Errorf("--keep keeps a scale lab scenario's data (%s); %q is an empty install, whose lab keeps its data already",
			strings.Join(labscenario.Names(), ", "), f.scenario)
	}
	if f.omnibotReplay != "" {
		if err := lab.CheckOmnibotReplay(f.omnibotReplay); err != nil {
			return err
		}
	}
	omnibotKey, err := labOmnibotKey(f.omnibotKeyEnv, config.Named)
	if err != nil {
		return err
	}
	settingsEnv, err := labServerEnv(append(config.Environ(settings.EnvPrefix), config.Environ(secret.EnvPrefix)...))
	if err != nil {
		return err
	}
	settingsEnv = publicServerEnv(out, f.public, settingsEnv)
	choice, err := lab.SelectImage(version, f.imageDigest, labImage(f))
	if err != nil {
		return err
	}
	fmt.Fprintln(out, "Starting your omniglass lab. The first run takes a few minutes; later ones, under one.")
	if names := labServerEnvNames(settingsEnv); len(names) > 0 {
		fmt.Fprintf(out, "Your server takes %d setting and secret variable(s) from this shell: %s.\n", len(names), strings.Join(names, ", "))
	}
	fmt.Fprintln(out)

	eng, daemon, err := labEngine(ctx, out)
	if err != nil {
		return err
	}
	token, hash, _, err := auth.NewBearerToken()
	if err != nil {
		return err
	}
	host, _ := os.Hostname()
	wd, _ := os.Getwd()
	r := labRunner(eng, daemon, out)
	_, err = r.Run(ctx, lab.Config{
		Options: lab.Options{
			Project: f.project, Listen: f.listen, Port: f.port, Image: choice.Ref, Scenario: lab.EmptyScenario,
			OutpostToken: token, OutpostTokenHash: hex.EncodeToString(hash),
			Owner: lab.CurrentOwner(host), WorkDir: wd,
			Ephemeral: f.script.ephemeral, NoOutpost: f.script.noOutpost, Cadence: f.script.cadence,
			PlatformHistory: f.script.platformHistory, SSO: f.script.sso, OmnibotKey: omnibotKey, OmnibotReplay: f.omnibotReplay, Presentation: f.presentation,
			ServerEnv: settingsEnv, Public: f.public, PublicKeep: f.public && f.keep, OwnerPassword: f.ownerPassword, OwnerPasswordHash: f.ownerPasswordHash,
		},
		Image: choice, Fresh: f.fresh, Hold: true,
		ReadyFile: f.script.readyFile, WhilePID: f.script.whilePID,
	})
	return err
}

// labEngine finds this machine's Docker and connects to it, refusing one on
// another machine, with the cause and the fix for each failure.
func labEngine(ctx context.Context, out io.Writer) (lab.Engine, lab.Daemon, error) {
	home, _ := os.UserHomeDir()
	daemon, err := lab.ResolveDaemon(lab.Env{Getenv: config.Get, ReadFile: os.ReadFile, Home: home, GOOS: runtime.GOOS})
	if err != nil {
		return nil, daemon, &lab.PreflightError{Cause: "Could not tell which Docker to use: " + err.Error(),
			Fix: "check DOCKER_HOST, DOCKER_CONTEXT and `docker context ls`.", Err: err}
	}
	if !lab.IsLocal(daemon.Host) {
		return nil, daemon, lab.RemoteDaemon(daemon)
	}
	if err := dialDaemon(daemon.Host); err != nil {
		return nil, daemon, lab.ClassifyPing(daemon, err)
	}
	eng, err := lab.NewDockerEngine(daemon.Host)
	if err != nil {
		return nil, daemon, lab.ClassifyPing(daemon, err)
	}
	pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	info, err := eng.Ping(pctx)
	cancel()
	if err != nil {
		return nil, daemon, lab.ClassifyPing(daemon, err)
	}
	fmt.Fprintf(out, "  %-10s %s\n", "docker", fmt.Sprintf("running (Engine API %s, %s, from %s)", info.APIVersion, daemon.Host, daemon.Source))
	return eng, daemon, nil
}

// labImage is the image the flags or the environment ask for, empty for
// this binary's own.
func labImage(f labFlags) string {
	if f.image != "" {
		return f.image
	}
	return config.Get("OMNIGLASS_LAB_IMAGE")
}

// labRunner is the runner over this machine's Docker.
func labRunner(eng lab.Engine, daemon lab.Daemon, out io.Writer) *lab.Runner {
	host, _ := os.Hostname()
	return &lab.Runner{
		Engine: eng, Daemon: daemon, Out: out, Host: host,
		Alive: lab.ProcessAlive, PIDNS: lab.CurrentPIDNS(), PortFree: lab.PortFree,
		HTTP: &http.Client{Timeout: 10 * time.Second}, Poll: time.Second, ReadyTimeout: 4 * time.Minute, RestartGrace: 30 * time.Second,
		DropsUnroutable: lab.DropsUnroutable,
	}
}

// dialDaemon reaches a socket daemon directly, so a missing socket, a
// permission refusal and a refused connection keep their cause for the
// preflight message (the client reports all three alike). Other transports
// are left to the ping.
func dialDaemon(host string) error {
	u, err := url.Parse(host)
	if err != nil || u.Scheme != "unix" {
		return nil
	}
	if _, err := os.Stat(u.Path); err != nil {
		return err
	}
	c, err := net.DialTimeout("unix", u.Path, 5*time.Second)
	if err != nil {
		return err
	}
	return c.Close()
}

func newLabSeedCmd() *cobra.Command {
	var scenario, outpost, user, password, replay string
	var noOutpost, induce, keep, platformHistory, ssoDemo, healthHistory, public, oneOutpost bool
	var scene string
	var systems, reportSeconds int
	cmd := &cobra.Command{
		Use:    "seed",
		Short:  "The lab's one-off: migrate, mark the database as a lab's, seed it on the first run, and enroll the outpost",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			pushers, err := lab.ParsePusherTokens(config.Get(lab.PusherTokensEnv))
			if err != nil {
				return err
			}
			if err := lab.CheckOmnibotReplay(replay); err != nil {
				return err
			}
			if err := lab.CheckScenario(scenario); err != nil {
				return err
			}
			// A scale lab scenario with no size is the default size (ADR-2863).
			if _, err := labscenario.Shipped(scenario); err == nil && systems == 0 {
				systems = lab.DefaultSystems
			}
			if systems > 0 {
				err = runLabScaleSeed(cmd.Context(), cmd.OutOrStdout(), scenario, systems, user, password, config.Get(lab.SiteOutpostTokenHashesEnv), pushers, scaleSeedFlags{
					induce: induce, keep: keep, healthHistory: healthHistory, noOutpost: noOutpost, platformHistory: platformHistory, sso: ssoDemo,
					scene: scene, reportSeconds: reportSeconds, public: public, oneOutpost: oneOutpost,
				})
			} else if scene != "" {
				return errors.New("--scene layers a scene onto a scale lab scenario's world: it needs --systems")
			} else if induce {
				return errors.New("--induce-unregistered is a scale lab's: it needs --systems")
			} else if healthHistory {
				return errors.New("--health-history seeds a scale scenario's storyline: it needs --systems")
			} else if oneOutpost {
				return errors.New("--one-outpost has one outpost serve every site of a scenario's world: it needs --systems")
			} else {
				err = runLabSeed(cmd.Context(), cmd.OutOrStdout(), outpost, user, password, config.Get("OMNIGLASS_LAB_OUTPOST_TOKEN_HASH"), noOutpost,
					reportSeconds, platformHistory, ssoDemo, public, keep)
			}
			if err != nil {
				return err
			}
			// The simulators read the world their plan resolves to (#2773): one
			// file per site outpost, beside the omnibot recording in the data
			// volume the outposts mount read-only.
			if systems > 0 {
				if err := writeLabWorlds(scenario, systems, oneOutpost, filepath.Join(cfg().DataDir, filepath.Base(lab.WorldDir))); err != nil {
					return err
				}
			}
			// The server reads the lab's omnibot recording as it starts (#2121),
			// a seeded lab's or a scale lab's (#2298), and plays it whenever no
			// live model is configured.
			return lab.WriteOmnibotReplay(cfg().DataDir, replay)
		},
	}
	cmd.Flags().StringVar(&scenario, "scenario", lab.DefaultScenario, "the world (a scale lab scenario, at --systems or the default size), or empty, to seed on the first run")
	cmd.Flags().StringVar(&outpost, "outpost", lab.OutpostName, "the outpost to enroll")
	cmd.Flags().StringVar(&user, "user", lab.LoginUser, "the owner's username")
	cmd.Flags().StringVar(&password, "password", lab.LoginPassword, "the owner's password")
	cmd.Flags().BoolVar(&noOutpost, "no-outpost", false, "seed the fleet without the simulated wiring and run no outpost (a scale lab enrolls its first site's outpost, which reads silent)")
	cmd.Flags().BoolVar(&platformHistory, "platform-history", false, "on the first run, seed an hour of made-up platform history on the server, for a capture (#1790)")
	cmd.Flags().IntVar(&reportSeconds, "report-seconds", 0, "set the platform's collection report window (collection.report_seconds) to this many seconds; 0 leaves it as it is")
	cmd.Flags().IntVar(&systems, "systems", 0, "seed the scale lab scenario --scenario resolved at this many systems, with an outpost per site")
	cmd.Flags().BoolVar(&induce, "induce-unregistered", false, "with --systems: make one simulated device answer a property key no driver registers, so its samples are refused (refused-unregistered)")
	cmd.Flags().BoolVar(&keep, "keep", false, "a kept lab: keep the fleet a database already holds and re-enroll its outposts; with --public, a kept public lab (#3577), locked down again and every earlier session and token revoked")
	cmd.Flags().StringVar(&scene, "scene", "", "with --systems: layer this scene onto the scenario's world (#2932)")
	cmd.Flags().BoolVar(&healthHistory, "health-history", false, "with --systems: seed the scenario's health storyline, 30 days of made-up health and the alarms behind it (#2728)")
	cmd.Flags().StringVar(&replay, "omnibot-replay", lab.DefaultOmnibotReplay, "the omnibot recording to write for the server to play")
	cmd.Flags().BoolVar(&ssoDemo, "sso", false, "configure single sign-on against the lab's Dex and link its demo person (#2362)")
	cmd.Flags().BoolVar(&oneOutpost, "one-outpost", false, "with --systems: enroll the first site's outpost alone and bind every site to it (#3945), so one outpost serves the whole fleet")
	cmd.Flags().BoolVar(&public, "public", false, "a public lab (#3226): turn guest sign-in on and make every person's password random and unshown; on an empty database only, unless --keep")
	return cmd
}

// writeLabWorlds resolves a scale lab's scenario at its size to each site's
// world and writes them under dir (#2773): the sim is, and a world file is how
// the simulator beside each outpost learns it, not from the server. With
// oneOutpost it writes one file, the whole fleet's, for the outpost that serves
// every site (#3945).
func writeLabWorlds(scenario string, systems int, oneOutpost bool, dir string) error {
	m, err := seededScenario(scenario)
	if err != nil {
		return err
	}
	cat, err := labscenario.ShippedCatalog()
	if err != nil {
		return err
	}
	plan, err := labscenario.Resolve(m, cat, systems)
	if err != nil {
		return err
	}
	if oneOutpost {
		outpost := servingOutposts(plan, true)[0]
		w, err := labscenario.OneWorld(m, cat, plan, outpost)
		if err != nil {
			return err
		}
		_, err = lab.WriteWorlds(dir, map[string]*world.World{outpost: w})
		return err
	}
	worlds, err := labscenario.SiteWorlds(m, cat, plan)
	if err != nil {
		return err
	}
	_, err = lab.WriteWorlds(dir, worlds)
	return err
}

// runLabSeed is the empty lab's seed one-off, in the trusted direct-DB lane
// like bootstrap and seed-dev: a lab with no world (EmptyScenario), a fresh
// install's first run. It refuses a database that holds data and no lab
// mark, marks a fresh one, makes the owner on the first run (a later run keeps
// the estate), makes sure the login works, and enrolls the outpost, when the
// database holds one, with the hash of the token the lab minted for this run.
// A world's lab seeds through runLabScaleSeed.
// reportSeconds, when above zero, sets the platform's collection report
// window (#1646) before the server and the outpost start, so both read it for
// their first window: a walkthrough lab's 10s, where the platform's 60s would
// land the first figures as its recording ends.
// platformHistory seeds, on the first run only, an hour of made-up figures on
// the server's platform component (#1790), so a capture of platform health
// draws full lines. Only a capture asks for it: a learner's lab reads what
// its own server measured.
// ssoDemo configures single sign-on against the lab's Dex (#2362, the lab's
// --sso): see seedLabSSO.
// public locks the lab down to guest sign-in (#3226); with keep, a public lab
// kept from its last run (#3577) is locked down again rather than refused.
func runLabSeed(ctx context.Context, out io.Writer, outpost, user, password, outpostTokenHash string, noOutpost bool, reportSeconds int, platformHistory, ssoDemo, public, keep bool) error {
	gw, st, err := openLabDB(ctx)
	if err != nil {
		return err
	}
	defer gw.Close()
	if password, err = publicOwnerPassword(public, keep, st.HoldsData, password); err != nil {
		return err
	}
	if err := revokeKeptPublicBearers(ctx, gw, public, st.HoldsData); err != nil {
		return err
	}
	if err := endSharedLogins(ctx, gw, st.HoldsData); err != nil {
		return err
	}
	pwHash, err := ownerPasswordHash(public, password)
	if err != nil {
		return err
	}
	summary := "kept this lab's install from its last run"
	if !st.HoldsData {
		if err := bootstrapLabOwner(ctx, gw, user, pwHash); err != nil {
			return err
		}
		summary = "an empty install, seeded on this lab's first run"
		if platformHistory {
			if err := devseed.SeedPlatformHistory(ctx, gw, lab.ServerName, time.Now()); err != nil {
				return err
			}
			summary += ", with an hour of platform history"
		}
	} else if err := refuseRetiredDevFleet(ctx, gw, "lab seed", "start over with omniglass lab run --fresh"); err != nil {
		return err
	} else if ok, err := gw.SetPassword(ctx, user, pwHash); err != nil {
		return err
	} else if !ok {
		return fmt.Errorf("this lab has no user %q to sign in as; start over with omniglass lab run --fresh", user)
	}
	if reportSeconds > 0 {
		if _, err := gw.MergePatchSettingBinding(ctx, "", "platform", "collection", map[string]any{"report_seconds": reportSeconds}); err != nil {
			return err
		}
	}
	if ssoDemo {
		if err := seedLabSSO(ctx, gw); err != nil {
			return err
		}
		summary += ", with single sign-on through the lab's Dex"
	}
	all := scope.Set{All: true}
	// With no outpost to run, none is enrolled.
	present := false
	if !noOutpost {
		present = true
		if _, err := gw.GetOutpost(ctx, outpost, all); errors.Is(err, storage.ErrOutpostNotFound) {
			present = false
		} else if err != nil {
			return err
		}
	}
	if present {
		if outpostTokenHash == "" {
			return errors.New("lab seed: OMNIGLASS_LAB_OUTPOST_TOKEN_HASH is not set")
		}
		if _, err := gw.SetEnrollmentToken(ctx, "", outpost, outpostTokenHash, all); err != nil {
			return err
		}
	}
	if err := dropStoredLabOmnibotKey(ctx, gw); err != nil {
		return err
	}
	if public {
		if err := seedPublicGuest(ctx, gw); err != nil {
			return err
		}
		summary += ", public: guest sign-in alone"
	}
	if err := replaceSharedPasswords(ctx, gw); err != nil {
		return err
	}
	fmt.Fprintln(out, lab.FormatSeedResult(lab.SeedResult{Outpost: present, Summary: summary}))
	return nil
}

// publicOwnerPassword is the owner's password a lab seeds: the well-known
// one, or on a public lab (#3226) a random one nobody is shown, so the
// owner's account exists (the seed acts as it) and cannot sign in. A public
// lab seeds an empty database unless it is kept (#3577): a kept one has every
// earlier session and token revoked (revokeKeptPublicBearers), so nothing a
// run before it handed out survives into it either way.
func publicOwnerPassword(public, keep, holdsData bool, password string) (string, error) {
	if !public {
		return password, nil
	}
	if holdsData && !keep {
		return "", errors.New("lab seed: a public lab starts from an empty database unless it is kept, and this one holds data; start it with --keep to keep that data, or with --fresh to start over")
	}
	return randomPassword()
}

// hashOwnerPassword is the hash of the password OMNIGLASS_LAB_OWNER_PASSWORD
// holds (#4375), refused by the rules every password on the platform meets.
// Set but empty is refused too, so a blank line in a service's settings never
// puts the well-known login on a network. No refusal carries the value.
func hashOwnerPassword(password string) (string, error) {
	if password == "" {
		return "", fmt.Errorf("%s is set but empty: give it the owner's password, or unset it for the well-known login", lab.OwnerPasswordEnv)
	}
	if err := auth.ValidatePassword(password, lab.LoginUser); err != nil {
		return "", fmt.Errorf("%s: %s (at least %d characters, not a common password, and without the username %q in it)",
			lab.OwnerPasswordEnv, strings.TrimPrefix(err.Error(), "auth: "), auth.MinPasswordLength, lab.LoginUser)
	}
	return auth.HashPassword(password)
}

// ownerPasswordHash is the hash of the password the seed gives the owner: the
// one lab run handed it (#4375), or the given password's own.
func ownerPasswordHash(public bool, password string) (string, error) {
	hash := config.Get(lab.OwnerPasswordHashEnv)
	if hash == "" || public {
		return auth.HashPassword(password)
	}
	if _, err := auth.VerifyPassword("", hash); err != nil {
		return "", fmt.Errorf("lab seed: %s: %w", lab.OwnerPasswordHashEnv, err)
	}
	return hash, nil
}

// ownerPasswordMark is the file on the lab's data volume that says its last
// start gave the owner a password of their own (#4375). It is a file and not a
// row so that nobody signed in to the lab, its owner included, can write it.
func ownerPasswordMark() string { return filepath.Join(cfg().DataDir, "lab-owner-password-set") }

// endSharedLogins ends, on a kept lab given its owner's password for the first
// time (#4375), every earlier session and token, and turns guest sign-in off:
// until now anyone who could reach the lab could have been its owner, made a
// token for anyone and covered it by changing the password, so who has the
// shared password now does not tell. A start that finds the last one's mark
// ends nothing. Like revokeKeptPublicBearers it runs before the seed enrolls
// the outposts and pushers. A start with no password set clears the mark.
func endSharedLogins(ctx context.Context, gw *storage.PG, holdsData bool) error {
	if config.Get(lab.OwnerPasswordHashEnv) == "" {
		if err := os.Remove(ownerPasswordMark()); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("lab seed: %w", err)
		}
		return nil
	}
	if !holdsData {
		return nil
	}
	if _, err := os.Stat(ownerPasswordMark()); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("lab seed: %w", err)
	}
	if _, err := gw.RevokeAllBearers(ctx, ""); err != nil {
		return fmt.Errorf("lab seed: revoke the earlier sessions and tokens: %w", err)
	}
	if _, err := gw.MergePatchSettingBinding(ctx, "", "platform", "auth", map[string]any{"guest_enabled": false}); err != nil {
		return fmt.Errorf("lab seed: turn guest sign-in off: %w", err)
	}
	return nil
}

// replaceSharedPasswords gives everyone who still has the shared password a
// random one nobody is shown, on a lab whose owner has a password of their own
// (#4375), and leaves the mark that says so. Someone given a password of their
// own keeps it. Run last, after the seed has made the scene's people.
func replaceSharedPasswords(ctx context.Context, gw *storage.PG) error {
	if config.Get(lab.OwnerPasswordHashEnv) == "" {
		return nil
	}
	people, err := gw.PeopleWithPassword(ctx, lab.LoginPassword)
	if err != nil {
		return err
	}
	for _, username := range people {
		if err := setRandomPassword(ctx, gw, username); err != nil {
			return err
		}
	}
	if err := os.WriteFile(ownerPasswordMark(), nil, 0o600); err != nil {
		return fmt.Errorf("lab seed: %w", err)
	}
	return nil
}

// setRandomPassword gives a person a random password nobody is shown.
func setRandomPassword(ctx context.Context, gw *storage.PG, username string) error {
	pw, err := randomPassword()
	if err != nil {
		return err
	}
	hash, err := auth.HashPassword(pw)
	if err != nil {
		return err
	}
	if _, err := gw.SetPassword(ctx, username, hash); err != nil {
		return fmt.Errorf("lab seed: disable %s's login: %w", username, err)
	}
	return nil
}

// revokeKeptPublicBearers ends, on a kept public lab (#3577), every session
// and token a run before this one handed out, the outposts' and pushers' too,
// so the reason a public lab used to start fresh still holds: a visitor's
// session, a token minted while the lab was someone's own, nothing outlives
// the start. It runs before the seed enrolls the outposts and gives the
// pushers this run's tokens, so those survive it. A fresh database has none.
func revokeKeptPublicBearers(ctx context.Context, gw *storage.PG, public, holdsData bool) error {
	if !public || !holdsData {
		return nil
	}
	if _, err := gw.RevokeAllBearers(ctx, ""); err != nil {
		return fmt.Errorf("lab seed: revoke the earlier sessions and tokens: %w", err)
	}
	return nil
}

// randomPassword is a password nobody is shown: 32 random bytes, hex.
func randomPassword() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// seedPublicGuest opens a public lab to visitors (#3226): it turns guest
// sign-in on, so the sign-in page offers Sign in as guest and each visitor
// gets a read-only session of their own, and leaves that the only way in:
// every person the seed made (the owner, the scene's people, who share a
// well-known password) gets a random password nobody is shown. The platform
// guest has none to change. It also puts omnibot back on its recording: a
// kept lab (#3577) may hold a model its owner configured before it went
// public. Run last, after everything else the seed makes.
func seedPublicGuest(ctx context.Context, gw *storage.PG) error {
	if _, err := gw.MergePatchSettingBinding(ctx, "", "platform", "auth", map[string]any{"guest_enabled": true}); err != nil {
		return fmt.Errorf("lab seed: turn guest sign-in on: %w", err)
	}
	if err := dropStoredAssistantModel(ctx, gw); err != nil {
		return fmt.Errorf("lab seed: put omnibot on its recording: %w", err)
	}
	if _, err := gw.PlatformGuest(ctx); err != nil {
		return fmt.Errorf("lab seed: a public lab needs the platform guest: %w", err)
	}
	users, err := gw.ListUsers(ctx, scope.Set{All: true}, true)
	if err != nil {
		return err
	}
	for _, p := range users {
		if p.Person == nil || p.Person.PlatformGuest {
			continue
		}
		if err := setRandomPassword(ctx, gw, p.Person.Username); err != nil {
			return err
		}
	}
	return nil
}

// seedLabSSO configures single sign-on against the lab's Dex (#2362): the
// platform oauth2-client secret holding the lab's demo client, the sso
// settings naming the issuer and that secret (offline_access among the
// scopes, so the re-check has a refresh token to redeem), Dex's host in the
// egress allow list (it answers plain http on the lab network), and the demo
// person, a viewer, with their identity at Dex linked. The seed's trusted
// lane writes the settings directly, as the settings file would. Idempotent:
// what is already there is kept.
func seedLabSSO(ctx context.Context, gw *storage.PG) error {
	all := scope.Set{All: true}
	if _, err := gw.CreateSecret(ctx, "", storage.SecretSpec{Name: lab.SSOClientSecret, SecretType: "oauth2-client", OwnerKind: "platform",
		Label:  "The lab's demo client at its Dex",
		Fields: map[string]string{"client_id": lab.DexClientID, "client_secret": lab.DexClientSecret}}, all, scope.Set{All: true}); err != nil && !errors.Is(err, storage.ErrSecretExists) {
		return fmt.Errorf("lab seed: the sso client secret: %w", err)
	}
	bindings, err := gw.GetSettingBindings(ctx, "platform")
	if err != nil {
		return err
	}
	allow := []any{}
	for _, b := range bindings {
		if b.Namespace == "notification" {
			if l, ok := b.Doc["egress_allow"].([]any); ok {
				allow = l
			}
		}
	}
	if !slices.Contains(allow, any(lab.DexService)) {
		allow = append(allow, lab.DexService)
		if _, err := gw.MergePatchSettingBinding(ctx, "", "platform", "notification", map[string]any{"egress_allow": allow}); err != nil {
			return err
		}
	}
	if _, err := gw.MergePatchSettingBinding(ctx, "", "platform", "sso", map[string]any{
		"issuer": lab.DexIssuer, "client_secret": lab.SSOClientSecret, "scopes": "openid email profile offline_access",
	}); err != nil {
		return err
	}
	u, err := gw.CreatePerson(ctx, "", storage.PersonSpec{Username: lab.SSODemoUser, Email: lab.SSODemoEmail, Label: lab.SSODemoLabel}, all)
	if errors.Is(err, storage.ErrUsernameTaken) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("lab seed: the sso demo person: %w", err)
	}
	if _, err := gw.CreateGrant(ctx, "", u.ID, storage.GrantSpec{Role: lab.SSODemoRole, ScopeKind: "all"}, all); err != nil {
		return fmt.Errorf("lab seed: the sso demo person's grant: %w", err)
	}
	if _, err := gw.LinkIdentity(ctx, "", u.ID, lab.SSODemoIdentity()); err != nil {
		return fmt.Errorf("lab seed: link the sso demo person: %w", err)
	}
	return nil
}

// labServerEnv is the host's OMNIGLASS_SETTING__ and OMNIGLASS_SECRET__
// variables (#2223), in name order, for the lab's server: the env settings
// layer and the env secrets the server reads at boot. They are judged here as
// the server will judge them (the secrets' JSON; their fields meet the type
// catalog at the server's boot), so a typo or a value that does not parse
// stops the run before anything is created, naming the variable and never
// its value.
func labServerEnv(environ []string) ([]string, error) {
	var out, sets []string
	for _, e := range environ {
		switch {
		case strings.HasPrefix(e, settings.EnvPrefix):
			sets = append(sets, e)
			out = append(out, e)
		case strings.HasPrefix(e, secret.EnvPrefix):
			out = append(out, e)
		}
	}
	if _, err := settings.LoadEnv(sets); err != nil {
		return nil, fmt.Errorf("lab: your shell's %w", err)
	}
	if _, err := secret.ParseEnv(out); err != nil {
		return nil, fmt.Errorf("lab: your shell's %w", err)
	}
	sort.Strings(out)
	return out, nil
}

// labServerEnvNames is the variables' names alone, for the start line: a
// value may be a URL, a secret's name or the secret itself, so the line names
// only the keys.
func labServerEnvNames(env []string) []string {
	names := make([]string, 0, len(env))
	for _, e := range env {
		name, _, _ := strings.Cut(e, "=")
		names = append(names, name)
	}
	return names
}

// publicServerEnv is the server env a lab passes on: all of it, or on a
// public lab (#3226) all but the assistant settings, which would run omnibot
// on a live model, each one dropped named (never its value).
func publicServerEnv(out io.Writer, public bool, env []string) []string {
	if !public {
		return env
	}
	kept, dropped := lab.PublicServerEnv(env)
	if len(dropped) > 0 {
		fmt.Fprintf(out, "A public lab plays omnibot's recording, so its server does not take %s from this shell.\n", strings.Join(dropped, ", "))
	}
	return kept
}

// labOmnibotKey reads the live model key from the host env var name names;
// no name is no key. A name that is unset or empty is refused, so a typo
// never quietly falls back to the recording.
func labOmnibotKey(name string, getenv func(string) string) (string, error) {
	if name == "" {
		return "", nil
	}
	key := getenv(name)
	if key == "" {
		return "", fmt.Errorf("--omnibot-key-env: %s is not set (or is empty) in this shell, so there is no key to run omnibot on", name)
	}
	return key, nil
}

// dropStoredLabOmnibotKey undoes what a lab seeded before #2223 left: the
// model key sealed as the platform secret lab.OmnibotKeySecret and the
// assistant settings naming it. --omnibot-key-env now declares that name as
// the server's env secret, which a stored one of the same name would fail at
// boot, and the binding would shadow the env layer the alias sets. An
// assistant setting an operator made with a key of their own is left alone.
func dropStoredLabOmnibotKey(ctx context.Context, gw *storage.PG) error {
	all := scope.Set{All: true}
	bindings, err := gw.GetSettingBindings(ctx, "platform")
	if err != nil {
		return err
	}
	for _, b := range bindings {
		if b.Namespace != "assistant" || b.Doc["key_secret"] != lab.OmnibotKeySecret {
			continue
		}
		if _, err := gw.MergePatchSettingBinding(ctx, "", "platform", "assistant", map[string]any{"provider": nil, "key_secret": nil}); err != nil {
			return err
		}
	}
	if err := gw.DeleteSecret(ctx, "", lab.OmnibotKeySecret, all, all, scope.Set{All: true}, true); err != nil && !errors.Is(err, storage.ErrSecretNotFound) {
		return err
	}
	return nil
}

// dropStoredAssistantModel clears a model the platform's assistant settings
// name (#3577), so omnibot plays the server's recording: a public lab never
// runs a live model, and a kept one may have been configured with one while
// it was its owner's. Settings with no model are left as they are.
func dropStoredAssistantModel(ctx context.Context, gw *storage.PG) error {
	bindings, err := gw.GetSettingBindings(ctx, "platform")
	if err != nil {
		return err
	}
	for _, b := range bindings {
		if b.Namespace != "assistant" {
			continue
		}
		if p, _ := b.Doc["provider"].(string); (p == "" || p == "none") && b.Doc["key_secret"] == nil {
			continue
		}
		if _, err := gw.MergePatchSettingBinding(ctx, "", "platform", "assistant", map[string]any{"provider": nil, "key_secret": nil}); err != nil {
			return err
		}
	}
	return nil
}

// setLabBusCA stores the bus CA this start's outposts were given (#1250). A
// seed run by hand carries none, and the server makes its own.
func setLabBusCA(ctx context.Context, gw *storage.PG, encoded string) error {
	if encoded == "" {
		return nil
	}
	ca, err := busca.Decode(encoded)
	if err != nil {
		return fmt.Errorf("lab seed: %s: %w", lab.BusCAEnv, err)
	}
	return gw.SetBusCA(ctx, ca)
}

// openLabDB is the lab seed's way into its database: it refuses one that
// holds data and no lab mark (before migrating it), migrates, opens the
// Gateway, marks the database as a lab's and seeds the reference data. It
// reports the state found, so a first run is told from a later one.
func openLabDB(ctx context.Context) (*storage.PG, storage.LabState, error) {
	c := cfg()
	// Judge the database before migrating it: a real database is refused as
	// it is, never first moved to the lab's schema.
	if err := labSeedGate(ctx, c.DSN); err != nil {
		return nil, storage.LabState{}, err
	}
	if err := migrate.Run(c.DSN); err != nil {
		return nil, storage.LabState{}, err
	}
	kek, _, err := secret.LoadKEK(config.Get, c.DataDir, func(msg string) { fmt.Fprintln(os.Stderr, "warning: "+msg) })
	if err != nil {
		return nil, storage.LabState{}, err
	}
	gw, err := storage.NewPG(ctx, c.DSN, storage.WithSecretProvider(secret.NewStaticProvider(kek)))
	if err != nil {
		return nil, storage.LabState{}, err
	}
	st, err := gw.LabState(ctx)
	if err == nil {
		err = storage.CheckLabMark(true, st.Marked, st.HoldsData)
	}
	if err == nil {
		err = gw.MarkLab(ctx)
	}
	if err == nil {
		err = seed.Run(ctx, gw)
	}
	if err == nil {
		err = setLabBusCA(ctx, gw, config.Get(lab.BusCAEnv))
	}
	if err != nil {
		gw.Close()
		return nil, storage.LabState{}, err
	}
	return gw, st, nil
}

// bootstrapLabOwner creates the lab's owner, whose password is the lab's
// login.
func bootstrapLabOwner(ctx context.Context, gw storage.Gateway, user string, pwHash string) error {
	_, tokHash, prefix, err := auth.NewBearerToken()
	if err != nil {
		return err
	}
	_, err = gw.BootstrapOwner(ctx, storage.OwnerSpec{Username: user, SecretHash: tokHash, Prefix: prefix, PasswordHash: pwHash})
	return err
}

// scaleSeedFlags are a scale lab seed's options.
type scaleSeedFlags struct {
	// induce makes one device answer a property key no driver registers (#1698).
	induce bool
	// keep is a kept scale lab (#1633): a database holding this plan's fleet
	// is reconciled with the plan rather than refused (#2932).
	keep bool
	// healthHistory lands the scenario's storyline (#2728).
	healthHistory bool
	// The dev lab's options on the one world (#2932): no outpost (the fleet
	// laid down unwired, its scene's faults as readings), an hour of platform
	// history, single sign-on against the lab's Dex, the collection report
	// window, and the scenario's scene.
	noOutpost, platformHistory, sso bool
	// scene names the scene to layer onto the plan, "" for none.
	scene         string
	reportSeconds int
	// public is a public lab's seed (#3226): guest sign-in alone.
	public bool
	// oneOutpost has the first site's outpost serve every site (#3945).
	oneOutpost bool
}

// servingOutposts is the outpost that serves each of the plan's sites, in the
// plan's order: the site's own, or with one outpost the first site's for all.
func servingOutposts(plan *labscenario.Plan, one bool) []string {
	out := make([]string, len(plan.Sites))
	for i, site := range plan.Sites {
		if one {
			site = plan.Sites[0]
		}
		out[i] = labscenario.SiteOutpost(site.Name)
	}
	return out
}

// runLabScaleSeed is a scale lab's seed (#1554): the scale lab scenario
// resolved at systems, laid down by devseed.SeedPlan on the database, each
// site's outpost enrolled with the hash of the token the lab minted for it,
// and each declared pusher (#1743) given the token the lab minted for it.
// With induce (#1698), one device answers a property key no driver
// registers, named in the summary. A kept scale lab's later run (#1633)
// reconciles (#2932, ADR-2863): a database holding this plan's fleet is
// checked to be this plan's, then seeded again, the seed creating only what
// is missing, so a run stopped part way finishes and a re-run changes
// nothing; a throwaway lab seeds an empty database only. With noOutpost
// nothing is wired and only the first site's outpost is made, enrolled and
// claimed, with no process behind it (seedSilentOutpost); with scene the
// scenario's scene is seeded beside the plan.
func runLabScaleSeed(ctx context.Context, out io.Writer, scenario string, systems int, user, password, tokenHashes string, pushers map[string]lab.PusherToken, f scaleSeedFlags) error {
	m, err := seededScenario(scenario)
	if err != nil {
		return err
	}
	cat, err := labscenario.ShippedCatalog()
	if err != nil {
		return err
	}
	plan, err := labscenario.Resolve(m, cat, systems)
	if err != nil {
		return err
	}
	if f.healthHistory {
		if _, err := storylineAt(m, plan); err != nil {
			return fmt.Errorf("lab seed: %w", err)
		}
	}
	hashes, err := lab.ParseSiteOutpostTokenHashes(tokenHashes)
	if err != nil {
		return err
	}
	// Every outpost that serves a site needs its hash, checked before the database
	// is touched.
	serving := servingOutposts(plan, f.oneOutpost)
	servedBy := make(map[string]string, len(serving))
	for i, site := range plan.Sites {
		servedBy[site.Name] = serving[i]
	}
	for _, site := range plan.Sites {
		if f.noOutpost {
			break
		}
		if outpost := servedBy[site.Name]; hashes[outpost] == "" {
			return fmt.Errorf("lab seed: %s carries no token hash for the outpost %s", lab.SiteOutpostTokenHashesEnv, outpost)
		}
		for _, p := range site.Pushers {
			if !p.Pushes {
				continue // a webhook sender signs its posts, a polled service is read: neither needs a bearer token
			}
			if _, ok := pushers[p.Name]; !ok {
				return fmt.Errorf("lab seed: %s carries no token for the pusher %s", lab.PusherTokensEnv, p.Name)
			}
		}
	}
	gw, st, err := openLabDB(ctx)
	if err != nil {
		return err
	}
	defer gw.Close()
	if password, err = publicOwnerPassword(f.public, f.keep, st.HoldsData, password); err != nil {
		return err
	}
	if err := revokeKeptPublicBearers(ctx, gw, f.public, st.HoldsData); err != nil {
		return err
	}
	if err := endSharedLogins(ctx, gw, st.HoldsData); err != nil {
		return err
	}
	pwHash, err := ownerPasswordHash(f.public, password)
	if err != nil {
		return err
	}
	kept := st.HoldsData
	if kept {
		if !f.keep {
			return errors.New("lab seed: a throwaway scale lab seeds an empty database, and this one holds data; start it again with --keep to keep that data, or with --fresh to start over")
		}
		worlds, err := labscenario.SiteWorlds(m, cat, plan)
		if err != nil {
			return err
		}
		recorded, err := gw.LabPlan(ctx)
		if err != nil {
			return err
		}
		if err := refuseRetiredDevFleet(ctx, gw, "lab seed", "start over with --fresh"); err != nil {
			return err
		}
		if err := checkKeptScaleLab(ctx, gw, plan, worlds, recorded, "lab seed", "start over with --fresh"); err != nil {
			return err
		}
		if ok, err := gw.SetPassword(ctx, user, pwHash); err != nil {
			return err
		} else if !ok {
			return fmt.Errorf("this kept scale lab has no user %q to sign in as; start over with --fresh", user)
		}
	} else if err := bootstrapLabOwner(ctx, gw, user, pwHash); err != nil {
		return err
	}
	start := time.Now()
	all := scope.Set{All: true}
	if !f.noOutpost {
		if err := ensureSiteOutposts(ctx, gw, plan); err != nil {
			return fmt.Errorf("lab seed: %w", err)
		}
	}
	seeded, err := devseed.SeedPlan(ctx, gw, "", plan, devseed.PlanOptions{Endpoints: !f.noOutpost, OutpostFor: func(site string) string { return servedBy[site] }, Unpinned: true,
		InduceUnregistered: f.induce && !kept, Scene: f.scene})
	if err != nil {
		return err
	}
	// The plan this lab was seeded with, kept on the lab itself (#2938): a
	// later run compares it, so a learner's own moves survive a re-run.
	digest, err := lab.PerfPlanDigest(plan.Scenario, plan.Totals.Systems)
	if err != nil {
		return fmt.Errorf("lab seed: %w", err)
	}
	if err := gw.RecordLabPlan(ctx, storage.LabPlan{Scenario: plan.Scenario, Systems: plan.Totals.Systems, Scene: f.scene, Digest: digest}); err != nil {
		return err
	}
	if f.noOutpost {
		if err := seedSilentOutpost(ctx, gw, plan); err != nil {
			return fmt.Errorf("lab seed: %w", err)
		}
	} else {
		if err := placeSiteOutposts(ctx, gw, plan); err != nil {
			return fmt.Errorf("lab seed: %w", err)
		}
		for _, outpost := range slices.Compact(serving) {
			if _, err := gw.SetEnrollmentToken(ctx, "", outpost, hashes[outpost], all); err != nil {
				return err
			}
		}
	}
	if err := setPusherTokens(ctx, out, gw, pushers); err != nil {
		return err
	}
	if f.reportSeconds > 0 {
		if _, err := gw.MergePatchSettingBinding(ctx, "", "platform", "collection", map[string]any{"report_seconds": f.reportSeconds}); err != nil {
			return err
		}
	}
	summary := fmt.Sprintf("scenario %s at %d systems: %d sites, %d components, %d pushers, %d webhook senders, seeded in %s",
		m.Name, plan.Totals.Systems, len(plan.Sites), plan.Totals.Components, seeded.Pushers, seeded.Senders, time.Since(start).Round(time.Second))
	if kept {
		summary = fmt.Sprintf("kept this lab's fleet from its last run and reconciled it with the plan: scenario %s at %d systems, %d sites, %d components",
			plan.Scenario, plan.Totals.Systems, len(plan.Sites), plan.Totals.Components)
	}
	if f.scene != "" {
		summary += ", with the " + f.scene + " scene"
		if n := len(seeded.SceneSkipped); n > 0 {
			summary += fmt.Sprintf(" (%d of its items name rooms this size has not)", n)
		}
	}
	if in := seeded.Induced; in != nil {
		summary += fmt.Sprintf("; %s answers %s through %s, refused-unregistered", in.Component, in.Key, in.Driver)
	}
	if f.platformHistory && !kept {
		if err := devseed.SeedPlatformHistory(ctx, gw, lab.ServerName, time.Now()); err != nil {
			return err
		}
		summary += ", with an hour of platform history"
	}
	if f.sso {
		if err := seedLabSSO(ctx, gw); err != nil {
			return err
		}
		summary += ", with single sign-on through the lab's Dex"
	}
	// The storyline ends a moment before the seed began, so every system's
	// own record (created, staffed) follows the seeded past (ADR-2726).
	if f.healthHistory {
		if err := devseed.SeedHealthHistory(ctx, gw, m.HealthHistory.At(plan.Totals.Systems), start.Add(-time.Minute)); err != nil {
			return fmt.Errorf("lab seed: %w", err)
		}
	}
	if f.public {
		if err := seedPublicGuest(ctx, gw); err != nil {
			return err
		}
		summary += ", public: guest sign-in alone"
	}
	if err := replaceSharedPasswords(ctx, gw); err != nil {
		return err
	}
	fmt.Fprintln(out, lab.FormatSeedResult(lab.SeedResult{Outpost: !f.noOutpost, Summary: summary}))
	return nil
}

// devFleetMarkerUser is a user only the retired hand-seeded dev fleet seeded
// (#2935): the field tech scoped to its East campus. No world or scene seeds it.
const devFleetMarkerUser = "tech-east"

// refuseRetiredDevFleet refuses a database kept with the hand-seeded dev fleet
// (#2935): no scenario seeds it any more and it left no plan record, so a world
// laid over it, or an "empty" lab running on it, would be neither. The fleet is
// told by its marker user together with a fleet (a system beside the reserved
// platform one) and no recorded plan, so a person who merely made a user of that
// name in a lab of their own is not taken for it. startOver says how to discard
// the database in the caller's terms.
func refuseRetiredDevFleet(ctx context.Context, gw *storage.PG, prefix, startOver string) error {
	if _, err := gw.ResolveUsername(ctx, devFleetMarkerUser); errors.Is(err, storage.ErrUserNotFound) {
		return nil
	} else if err != nil {
		return err
	}
	if recorded, err := gw.LabPlan(ctx); err != nil {
		return err
	} else if recorded.Recorded() {
		return nil
	}
	systems, err := gw.ListSystems(ctx, scope.Set{All: true})
	if err != nil {
		return err
	}
	for _, s := range systems {
		if s.Name != "platform" {
			return fmt.Errorf("%s: this database was kept with the hand-seeded dev fleet (it holds the dev-only user %s and a fleet with no recorded plan), which no scenario seeds any more (ADR-2863); %s",
				prefix, devFleetMarkerUser, startOver)
		}
	}
	return nil
}

// checkKeptScaleLab is a kept scale lab's check on a later run (#1633, #2932):
// the database must hold this plan's fleet, so far as it holds one, or the lab
// was kept at another size or scenario and is refused, naming --fresh. Each
// site outpost it holds simulates only components the plan's world names. A
// lab that recorded the plan it was seeded with (#2938) is judged by that
// record alone, so a system its learner moved stays moved; a lab with no
// record (kept before it existed) is judged by where its systems sit: each of
// the plan's systems it holds sits in the plan's room, and a system named as
// the plan names a site's systems but not in this plan is another size's.
// What the plan has and the database lacks (a run stopped part way, a room
// a newer release adds) is no refusal: the seed reconciles it.
// prefix names the caller in the refusal, and startOver says how to discard
// the database in its terms.
func checkKeptScaleLab(ctx context.Context, gw storage.Gateway, plan *labscenario.Plan, worlds map[string]*world.World, recorded storage.LabPlan, prefix, startOver string) error {
	all := scope.Set{All: true}
	keptAs := "run it at the scenario and size it was kept at"
	if recorded.Recorded() {
		keptAs = fmt.Sprintf("run it with --scenario %s --systems %d", recorded.Scenario, recorded.Systems)
	}
	notThisPlan := func(why string) error {
		return fmt.Errorf("%s: this kept lab's fleet is not scenario %s at %d systems (%s); %s, or %s",
			prefix, plan.Scenario, plan.Totals.Systems, why, keptAs, startOver)
	}
	// A lab that remembers the plan it was seeded with is judged by that
	// record alone, not by where its systems sit now (#2938): a learner who
	// moved a system is not mistaken for another size.
	if recorded.Recorded() {
		if recorded.Scenario != plan.Scenario || recorded.Systems != plan.Totals.Systems {
			return notThisPlan(fmt.Sprintf("it was kept at scenario %s at %d systems", recorded.Scenario, recorded.Systems))
		}
		return checkKeptOutposts(ctx, gw, plan, worlds, notThisPlan)
	}
	room := map[string]string{}
	standards := map[string]bool{}
	for _, site := range plan.Sites {
		for _, sys := range site.Systems {
			room[sys.Name] = sys.Room
			standards[sys.Standard] = true
		}
	}
	systems, err := gw.ListSystems(ctx, all)
	if err != nil {
		return err
	}
	for _, s := range systems {
		want, planned := room[s.Name]
		if planned {
			if s.LocationName == nil || *s.LocationName != want {
				return notThisPlan(fmt.Sprintf("its system %s is not in the plan's room %s", s.Name, want))
			}
			continue
		}
		for _, site := range plan.Sites {
			rest, ok := strings.CutPrefix(s.Name, site.Name+"-")
			if !ok {
				continue
			}
			if i := strings.LastIndex(rest, "-"); i > 0 && standards[rest[:i]] {
				if _, err := strconv.Atoi(rest[i+1:]); err == nil {
					return notThisPlan("it has the system " + s.Name + ", which the plan does not place")
				}
			}
		}
	}
	return checkKeptOutposts(ctx, gw, plan, worlds, notThisPlan)
}

// checkKeptOutposts is the half of the kept-lab check that does not depend on
// where a learner put things: each site outpost the database holds simulates
// only components the plan's world names.
func checkKeptOutposts(ctx context.Context, gw storage.Gateway, plan *labscenario.Plan, worlds map[string]*world.World, notThisPlan func(string) error) error {
	all := scope.Set{All: true}
	for _, site := range plan.Sites {
		outpost := labscenario.SiteOutpost(site.Name)
		devices, err := gw.OutpostSimDevices(ctx, outpost, all, all)
		if errors.Is(err, storage.ErrOutpostNotFound) {
			continue
		} else if err != nil {
			return err
		}
		// The world names every component (#2773): a fleet kept from before
		// that holds names the world does not, and its simulator would place
		// none of them in a room.
		w := worlds[outpost]
		for _, d := range devices {
			if _, placed := w.PlaceComponent(d.Name); !placed && w.Covered(d.Name) == nil {
				return notThisPlan(fmt.Sprintf("%s simulates %s, which the plan's world does not name", outpost, d.Name))
			}
		}
	}
	return nil
}

// ensureSiteOutposts makes each site's outpost the plan's endpoints name, one
// a kept database already holds kept: an outpost must exist before an
// endpoint names it, and the site it sits at does not until the plan is
// seeded, so placeSiteOutposts places them after.
func ensureSiteOutposts(ctx context.Context, gw storage.Gateway, plan *labscenario.Plan) error {
	all := scope.Set{All: true}
	for _, site := range plan.Sites {
		outpost := labscenario.SiteOutpost(site.Name)
		if _, err := gw.GetOutpost(ctx, outpost, all); err == nil {
			continue
		} else if !errors.Is(err, storage.ErrOutpostNotFound) {
			return err
		}
		if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{
			Name: outpost, Label: siteOutpostLabel(site) + " Edge Outpost", Description: "the scale lab's outpost for " + site.Name,
		}, all, all); err != nil {
			return fmt.Errorf("create site outpost %s: %w", outpost, err)
		}
	}
	return nil
}

// placeSiteOutposts places each site's outpost at its site, once the plan has
// seeded the site, and binds the site's location to it (#3514), so every device
// under the site takes that outpost and the console shows the binding set. A
// site that already holds a binding is left as it is: a kept lab keeps what a
// learner changed.
func placeSiteOutposts(ctx context.Context, gw storage.Gateway, plan *labscenario.Plan) error {
	all := scope.Set{All: true}
	for _, site := range plan.Sites {
		outpost, at := labscenario.SiteOutpost(site.Name), site.Name
		if _, err := gw.UpdateOutpost(ctx, "", outpost, storage.OutpostPatch{LocationName: &at}, all, all, all); err != nil {
			return fmt.Errorf("place %s at %s: %w", outpost, site.Name, err)
		}
	}
	bound, err := gw.ListOutpostBindings(ctx, all, all, true)
	if err != nil {
		return fmt.Errorf("read the placement bindings: %w", err)
	}
	have := map[string]bool{}
	for _, b := range bound {
		if b.OwnerKind == "location" {
			have[b.OwnerName] = true
		}
	}
	for _, site := range plan.Sites {
		if have[site.Name] {
			continue
		}
		outpost := labscenario.SiteOutpost(site.Name)
		if _, err := gw.SetOutpostBinding(ctx, "", "location", site.Name, &outpost, storage.AnyOutpost, all, all, false, storage.SecretUse{Read: all, Bind: all, Admin: scope.Set{All: true}}); err != nil {
			return fmt.Errorf("bind %s to %s: %w", site.Name, outpost, err)
		}
	}
	return nil
}

// seedSilentOutpost gives a lab with no outpost process one outpost that has
// gone quiet (#2934): the first site's, created, placed at its site, enrolled
// and claimed with a token minted and dropped here, and no process behind it,
// as the retired dev fleet's --no-outpost lab held its edge-hq. The server's
// check-in timer ages it from the claim, so outpost-silent raises on it once
// three heartbeats are missed, and a capture has a silent outpost to read. It
// holds no endpoint. A kept lab's outpost is left as it is.
func seedSilentOutpost(ctx context.Context, gw storage.Gateway, plan *labscenario.Plan) error {
	if len(plan.Sites) == 0 {
		return nil
	}
	all := scope.Set{All: true}
	site := plan.Sites[0]
	outpost := labscenario.SiteOutpost(site.Name)
	if _, err := gw.GetOutpost(ctx, outpost, all); err == nil {
		return nil
	} else if !errors.Is(err, storage.ErrOutpostNotFound) {
		return err
	}
	at := site.Name
	if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{
		Name: outpost, Label: siteOutpostLabel(site) + " Edge Outpost", Description: "the scale lab's outpost for " + site.Name + ", silent: no process runs it",
		LocationName: &at,
	}, all, all); err != nil {
		return fmt.Errorf("create the silent outpost %s: %w", outpost, err)
	}
	token, hash, _, err := auth.NewBearerToken()
	if err != nil {
		return fmt.Errorf("mint the silent outpost's token: %w", err)
	}
	if _, err := gw.SetEnrollmentToken(ctx, "", outpost, hex.EncodeToString(hash), all); err != nil {
		return fmt.Errorf("enroll the silent outpost %s: %w", outpost, err)
	}
	if _, err := gw.ClaimOutpost(ctx, outpost, hex.EncodeToString(auth.HashToken(token))); err != nil {
		return fmt.Errorf("claim the silent outpost %s: %w", outpost, err)
	}
	return nil
}

// siteOutpostLabel is what a site is called on its outpost: its label, else its name.
func siteOutpostLabel(site labscenario.SitePlan) string {
	if site.Label != "" {
		return site.Label
	}
	return site.Name
}

func plantedLabels(fs []devseed.PlantedFault) []string {
	out := make([]string, 0, len(fs))
	for _, f := range fs {
		out = append(out, f.Label)
	}
	return out
}

// labSeedGate is the seed's refusal of a database that holds data and no lab
// mark, read before any migration.
func labSeedGate(ctx context.Context, dsn string) error {
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		return err
	}
	defer gw.Close()
	st, err := gw.LabState(ctx)
	if err != nil {
		return err
	}
	return storage.CheckLabMark(true, st.Marked, st.HoldsData)
}

// namedPresentation is the --presentation a run named, or none when it left
// the flag at its default, so a public lab can tell "showcase by default" from
// a lab presentation asked for outright.
func namedPresentation(cmd *cobra.Command, value string) string {
	if !cmd.Flags().Changed("presentation") {
		return ""
	}
	return value
}
