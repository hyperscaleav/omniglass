package cli

import (
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/hyperscaleav/omniglass/internal/config"
	"github.com/hyperscaleav/omniglass/internal/outpost"
	"github.com/hyperscaleav/omniglass/sim/simoutpost"
	"github.com/spf13/cobra"
)

// identityDirFrom is the folder an outpost keeps its key and certificate in
// (#1250): the flag when given, else OMNIGLASS_OUTPOST_IDENTITY_DIR, else
// identity/<name> under the data folder. The simulator beside an outpost reads
// the same one, so both sign in as that outpost.
func identityDirFrom(flag, name string, env func(string) string) string {
	if flag != "" {
		return flag
	}
	if v := env("OMNIGLASS_OUTPOST_IDENTITY_DIR"); v != "" {
		return v
	}
	dataDir := env("OMNIGLASS_DATA_DIR")
	if dataDir == "" {
		dataDir = config.DefaultDataDir
	}
	return filepath.Join(dataDir, "identity", name)
}

const identityDirUsage = "the folder that keeps this outpost's key and certificate, on a volume that outlives its container: an outpost that loses it is enrolled again (env OMNIGLASS_OUTPOST_IDENTITY_DIR; default identity/<name> under OMNIGLASS_DATA_DIR)"

// newOutpostRunCmd is the edge run mode: enroll (get its certificate), pull
// the worklist, and heartbeat. Outbound-only: the outpost dials the server, never
// the reverse. Flags fall back to the OMNIGLASS_* env so a systemd unit or
// container can supply them without putting the token on the command line.
//
// It is `outpost run`, a leaf under the generated `outpost` group, not a top-level
// `outpost`. As a top-level command it occupied the same name as the generated
// group and swallowed every outpost API command: `omniglass outpost list` resolved to
// the daemon and failed asking for --token. A mode reads as a verb anyway,
// beside `outpost list` and `outpost enroll`.
func newOutpostRunCmd(version string) *cobra.Command {
	var (
		serverURL  string
		name       string
		token      string
		heartbeat  time.Duration
		probeEvery time.Duration
		// laneWorkers is how many endpoint lanes run at once (#1634, #1249):
		// a count, or auto to size them from the outpost's limits (#1869).
		laneWorkers string
		// worklistEvery is the pull interval (#1577), apart from the heartbeat.
		worklistEvery time.Duration
		// sessionDials bounds the held sessions dialing at once (#1636).
		sessionDials int
		once         bool
		// The folder of its key and certificate (#1250).
		identityDir string
		// The spool's folder and caps (#3413).
		spool spoolFlags
		// The simulator in process (--simulate) and its own settings, which
		// mean nothing without it.
		simulate    bool
		impairments bool
		portOffset  int
		poll        time.Duration
	)
	cmd := &cobra.Command{
		Use:   "run",
		Short: "Run the edge outpost: enroll, pull the worklist, and heartbeat over NATS",
		Long: "Runs the edge outpost: trades its enrollment token for a certificate the first time, pulls its worklist, " +
			"collects, and heartbeats until interrupted. Outbound-only: the outpost dials the server, never the reverse.\n\n" +
			"The token works once. The outpost keeps its certificate in --identity-dir, renews it by itself, and signs in " +
			"with it from then on, so a later start needs no token.\n\n" +
			"--simulate also runs the simulator in the same process, serving the simulated components placed on " +
			"this outpost on its own loopback (each on its 127.x address), with this outpost's identity: one process, " +
			"one enrollment, nothing to arrange between them. --impairments, --port-offset and --poll are the " +
			"simulator's and are refused without --simulate. `omniglass sim run` is the same simulator as a " +
			"process of its own, beside an outpost.",
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !simulate {
				for _, f := range []string{"impairments", "port-offset", "poll"} {
					if cmd.Flags().Changed(f) {
						return fmt.Errorf("outpost: --%s is the simulator's and needs --simulate", f)
					}
				}
			} else if once {
				return fmt.Errorf("outpost: --once is one collection cycle and cannot hold a simulator up; drop --once or --simulate")
			}
			if serverURL == "" {
				serverURL = config.Get("OMNIGLASS_SERVER")
			}
			if name == "" {
				name = config.Get("OMNIGLASS_OUTPOST_NAME")
			}
			if token == "" {
				token = config.Get("OMNIGLASS_OUTPOST_TOKEN")
			}
			if serverURL == "" || name == "" {
				return fmt.Errorf("outpost: --server and --name are required (or set OMNIGLASS_SERVER / OMNIGLASS_OUTPOST_NAME), and --token (or OMNIGLASS_OUTPOST_TOKEN) the first time")
			}
			identityDir = identityDirFrom(identityDir, name, config.Get)
			if probeEvery <= 0 {
				return fmt.Errorf("outpost: --probe-every %s: a probe runs on an interval of its own, so it must be positive", probeEvery)
			}
			lanes, err := laneWorkersFrom(laneWorkers, cmd.Flags().Changed("lane-workers"), config.Get("OMNIGLASS_LANE_WORKERS"))
			if err != nil {
				return err
			}
			dials, err := sessionDialsFrom(sessionDials, cmd.Flags().Changed("session-dials"), config.Get("OMNIGLASS_OUTPOST_SESSION_DIALS"))
			if err != nil {
				return err
			}
			sp, err := spoolSettingsFrom(spoolFlags{
				dir: spool.dir, dirSet: cmd.Flags().Changed("spool-dir"),
				mib: spool.mib, mibSet: cmd.Flags().Changed("spool-max-mib"),
				age: spool.age, ageSet: cmd.Flags().Changed("spool-max-age"),
			}, name, config.Get)
			if err != nil {
				return err
			}
			outpostCfg := outpost.Config{
				ServerURL: serverURL, Name: name, Token: token, Version: version, IdentityDir: identityDir,
				SpoolDir: sp.dir, SpoolMaxBytes: sp.maxBytes, SpoolMaxAge: sp.maxAge,
				HeartbeatEvery: heartbeat, ProbeEvery: probeEvery, LaneWorkers: lanes, WorklistEvery: worklistEvery,
				SessionDials: dials, Once: once,
			}
			if simulate {
				// A signal stops both halves gracefully, so the simulator
				// clears any impairment it applied before the process exits.
				pushers, err := simoutpost.ParsePushers(config.Get(simoutpost.PushersEnv))
				if err != nil {
					return err
				}
				world, err := simoutpost.LoadWorld(config.Get(simoutpost.WorldEnv))
				if err != nil {
					return err
				}
				clockOffset, err := simoutpost.LoadClockOffset(config.Get(simoutpost.ClockOffsetEnv))
				if err != nil {
					return err
				}
				ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
				defer stop()
				return simoutpost.RunWithOutpost(ctx, outpostCfg, simoutpost.Config{
					ServerURL: serverURL, Name: name, Token: token, IdentityDir: identityDir,
					PortOffset: portOffset, Poll: poll, Impairments: impairments,
					Pushers: pushers, World: world, ClockOffset: clockOffset,
					PeerAddr: config.Get(simoutpost.PeerAddrEnv), PeerToken: config.Get(simoutpost.PeerTokenEnv),
				})
			}
			wl, err := outpost.Run(cmd.Context(), outpostCfg)
			if err != nil {
				return err
			}
			cmd.Printf("outpost %q: worklist has %d task(s), config generation %d\n", name, len(wl.Tasks), wl.ConfigGeneration)
			return nil
		},
	}
	cmd.Flags().StringVar(&serverURL, "server", "", "Omniglass server base URL (env OMNIGLASS_SERVER)")
	cmd.Flags().StringVar(&name, "name", "", "this outpost's registered name (env OMNIGLASS_OUTPOST_NAME)")
	cmd.Flags().StringVar(&token, "token", "", "enrollment token from POST /outposts/{name}:enroll, needed the first time and works once (env OMNIGLASS_OUTPOST_TOKEN)")
	cmd.Flags().StringVar(&identityDir, "identity-dir", "", identityDirUsage)
	cmd.Flags().DurationVar(&heartbeat, "heartbeat", outpost.DefaultHeartbeat, "heartbeat interval")
	cmd.Flags().DurationVar(&probeEvery, "probe-every", outpost.DefaultProbeEvery, "how often each reachability probe runs, on the outpost's own timer, apart from the heartbeat. Keep it under the console's 150s staleness window, past which a probe-only endpoint reads stale between probes")
	cmd.Flags().StringVar(&laneWorkers, "lane-workers", laneWorkersAuto, "how many endpoint lanes run at once, each sending one request to its endpoint at a time, an operator's ahead of the scheduled; auto sizes them from the CPU and memory the outpost may use (env OMNIGLASS_LANE_WORKERS)")
	cmd.Flags().DurationVar(&worklistEvery, "worklist-every", outpost.DefaultWorklistEvery, "how often the outpost pulls its worklist, apart from the heartbeat; a change to the outpost's worklist nudges it to pull at once, and only a lost nudge waits for this pull")
	cmd.Flags().IntVar(&sessionDials, "session-dials", outpost.DefaultSessionDials, "how many held sessions make their first dial and handshake at once (a redial takes no slot); a session waiting for a slot reads establishing (env OMNIGLASS_OUTPOST_SESSION_DIALS)")
	cmd.Flags().StringVar(&spool.dir, "spool-dir", "", "the folder this outpost keeps the data it has not sent yet in, so it survives a restart or an upgrade; give each outpost its own, on a volume that outlives its container (env OMNIGLASS_OUTPOST_SPOOL_DIR; default spool/<name> under OMNIGLASS_DATA_DIR)")
	cmd.Flags().IntVar(&spool.mib, "spool-max-mib", outpost.DefaultSpoolMaxBytes>>20, "the most data, in MiB, the spool folder keeps; past it the oldest is dropped and counted (env OMNIGLASS_OUTPOST_SPOOL_MAX_MIB)")
	cmd.Flags().DurationVar(&spool.age, "spool-max-age", outpost.DefaultSpoolMaxAge, "how long the spool keeps data no server has taken, at most 20h, so a batch sent again is still known to the server (env OMNIGLASS_OUTPOST_SPOOL_MAX_AGE)")
	cmd.Flags().BoolVar(&once, "once", false, "run a single claim + pull + heartbeat cycle and exit")
	cmd.Flags().BoolVar(&simulate, "simulate", false, "also run the simulator in this process, serving the simulated components placed on this outpost on its own loopback")
	cmd.Flags().BoolVar(&impairments, "impairments", false, "with --simulate: apply impairments (unplug, latency, loss) and truthful ping by rewriting the firewall and traffic shaping of this network namespace; needs NET_ADMIN, and is meant for a namespace of the outpost's own (a container)")
	cmd.Flags().IntVar(&portOffset, "port-offset", 0, "with --simulate: lift the simulated ports below 1024 by this much, to serve without the privilege to bind them")
	cmd.Flags().DurationVar(&poll, "poll", simoutpost.DefaultPoll, "with --simulate: how often the simulator re-pulls its component list")
	return cmd
}

// laneWorkersAuto sizes the lane pool from the outpost's limits (#1869).
const laneWorkersAuto = "auto"

// laneWorkersFrom is the outpost's lane count: the flag when given, else
// OMNIGLASS_LANE_WORKERS when set, else auto. Zero is auto, which the outpost
// resolves from its limits as it starts.
func laneWorkersFrom(flag string, changed bool, env string) (int, error) {
	v, from := flag, "--lane-workers"
	if !changed && env != "" {
		v, from = env, "OMNIGLASS_LANE_WORKERS"
	}
	v = strings.TrimSpace(v)
	if strings.EqualFold(v, laneWorkersAuto) {
		return 0, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, fmt.Errorf("outpost: %s %q is neither a count of lanes nor auto", from, v)
	}
	if n < 1 {
		return 0, fmt.Errorf("outpost: %s is %d: an outpost needs at least one lane worker to run its tasks (or auto to size them)", from, n)
	}
	return n, nil
}

// sessionDialsFrom is the outpost's session-dials bound: the flag when given,
// else OMNIGLASS_OUTPOST_SESSION_DIALS when set, else the flag's default.
func sessionDialsFrom(flag int, changed bool, env string) (int, error) {
	n, from := flag, "--session-dials"
	if !changed && env != "" {
		parsed, err := strconv.Atoi(env)
		if err != nil {
			return 0, fmt.Errorf("outpost: OMNIGLASS_OUTPOST_SESSION_DIALS %q is not a count of dials", env)
		}
		n, from = parsed, "OMNIGLASS_OUTPOST_SESSION_DIALS"
	}
	if n < 1 {
		return 0, fmt.Errorf("outpost: %s is %d; it must be at least 1", from, n)
	}
	return n, nil
}

// spoolFlags is the spool's flags as given, and whether each was.
type spoolFlags struct {
	dir    string
	dirSet bool
	mib    int
	mibSet bool
	age    time.Duration
	ageSet bool
}

// spoolSettings is the folder and caps the outpost's spool runs with.
type spoolSettings struct {
	dir      string
	maxBytes int
	maxAge   time.Duration
}

// spoolSettingsFrom resolves the spool's folder and caps (#3413): each flag
// when given, else its env, else the default. The default folder is
// spool/<name> under the data folder, so outposts on one machine each have
// their own. A cap that cannot work is refused with the reason.
func spoolSettingsFrom(f spoolFlags, name string, env func(string) string) (spoolSettings, error) {
	dataDir := env("OMNIGLASS_DATA_DIR")
	if dataDir == "" {
		dataDir = config.DefaultDataDir
	}
	out := spoolSettings{dir: filepath.Join(dataDir, "spool", name), maxBytes: outpost.DefaultSpoolMaxBytes, maxAge: outpost.DefaultSpoolMaxAge}
	if f.dirSet {
		out.dir = f.dir
	} else if v := env("OMNIGLASS_OUTPOST_SPOOL_DIR"); v != "" {
		out.dir = v
	}

	mib, from := outpost.DefaultSpoolMaxBytes>>20, "--spool-max-mib"
	if f.mibSet {
		mib = f.mib
	} else if v := env("OMNIGLASS_OUTPOST_SPOOL_MAX_MIB"); v != "" {
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil {
			return out, fmt.Errorf("outpost: OMNIGLASS_OUTPOST_SPOOL_MAX_MIB %q is not a whole number of MiB", v)
		}
		mib, from = n, "OMNIGLASS_OUTPOST_SPOOL_MAX_MIB"
	}
	if mib < 1 {
		return out, fmt.Errorf("outpost: %s is %d: the spool needs at least 1 MiB to hold anything", from, mib)
	}
	out.maxBytes = mib << 20

	age, from := outpost.DefaultSpoolMaxAge, "--spool-max-age"
	if f.ageSet {
		age = f.age
	} else if v := env("OMNIGLASS_OUTPOST_SPOOL_MAX_AGE"); v != "" {
		d, err := time.ParseDuration(strings.TrimSpace(v))
		if err != nil {
			return out, fmt.Errorf("outpost: OMNIGLASS_OUTPOST_SPOOL_MAX_AGE %q is not a duration such as 12h", v)
		}
		age, from = d, "OMNIGLASS_OUTPOST_SPOOL_MAX_AGE"
	}
	if age <= 0 {
		return out, fmt.Errorf("outpost: %s is %s: the spool must keep data longer than zero", from, age)
	}
	if age > outpost.MaxSpoolAge {
		return out, fmt.Errorf("outpost: %s is %s, and may be at most %dh: the server remembers the batches it saved for 24 hours, so one kept longer could land twice", from, age, int(outpost.MaxSpoolAge.Hours()))
	}
	out.maxAge = age
	return out, nil
}
