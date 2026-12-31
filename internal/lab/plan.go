// Package lab is `omniglass lab run`: one command that brings up a working
// omniglass on Docker, as one compose project of three containers (Postgres,
// the server, and an edge outpost running the simulator in process) serving the
// simulated world, and tears it down on Ctrl-C.
//
// It has two parts. The planner (this file) is pure: it turns the options
// into a project spec, every service, image, network, volume, capability,
// sysctl, environment variable, label and the one publish, so what the lab
// runs and with which privilege is reviewable and testable without Docker,
// and the lab guide's topology table is rendered from it. The runner
// (run.go) realizes a spec through the Docker Engine API, waits on
// readiness, and tears down.
package lab

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"net"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/hyperscaleav/omniglass/internal/lab/scenario"
	"github.com/hyperscaleav/omniglass/internal/outpost"
	"github.com/hyperscaleav/omniglass/internal/secret"
	"github.com/hyperscaleav/omniglass/internal/settings"
	"github.com/hyperscaleav/omniglass/internal/sso"
	"github.com/hyperscaleav/omniglass/sim/simoutpost"
)

// retiredScenarios are the names the hand-seeded dev fleet carried; they were
// removed, not aliased (#2935, ADR-2863).
var retiredScenarios = []string{"dev", "large", "degraded", "storm"}

// Scenarios lists every scenario a lab or seed-dev accepts: the shipped scale
// worlds, then the empty install.
func Scenarios() []string {
	return append(scenario.Names(), EmptyScenario)
}

// CheckScenario refuses a scenario name no lab knows, naming the ones it does.
// The four names of the retired dev fleet say so, so a script that still passes
// one finds what to use instead.
func CheckScenario(name string) error {
	if _, err := scenario.Shipped(name); err == nil || name == EmptyScenario {
		return nil
	}
	msg := fmt.Sprintf("unknown scenario %q (known: %s)", name, strings.Join(Scenarios(), ", "))
	if slices.Contains(retiredScenarios, name) {
		msg += fmt.Sprintf("; %s retired with the hand-seeded dev fleet (ADR-2863): use %s, sized by --systems", strings.Join(retiredScenarios, ", "), DefaultScenario)
	}
	return errors.New(msg)
}

// scenarioScenes is the scene a learner's lab of a scenario carries when the
// run names none (#3052): the one written for that world. A scenario not
// listed carries none.
var scenarioScenes = map[string]string{DefaultScenario: DefaultScene, "university": "campus"}

// SceneFor is the scene a learner's lab of scenario carries unless --scene
// names another: DefaultScene for the default world, campus for the
// university, "" for a scenario with no scene of its own.
func SceneFor(scenario string) string { return scenarioScenes[scenario] }

// SceneDefaults says which scene each scenario's learner's lab carries, as
// help text reads it: "training on corporate, campus on university".
func SceneDefaults() string {
	var out []string
	for _, name := range scenario.Names() {
		if sc := SceneFor(name); sc != "" {
			out = append(out, sc+" on "+name)
		}
	}
	return strings.Join(out, ", ")
}

// Defaults for the options a user does not set.
const (
	DefaultProject = "omniglass-lab"
	DefaultPort    = 8080
	DefaultListen  = "127.0.0.1"
	// The learner's lab (ADR-2863): the one simulated world, the corporate
	// scenario, at the smoke rung's size with the training scene layered on.
	// `lab run`, `make lab`, `seed-dev` and the recorders' lab (web/e2e/lib/lab.sh)
	// all read these, so the default is stated once.
	DefaultScenario = MeasureScenario
	DefaultSystems  = SmokeSystems
	DefaultScene    = "training"
	// EmptyScenario is the one scenario that is no world: a fresh install's
	// first run, nothing beyond the boot seed.
	EmptyScenario = "empty"
	// The outpost the dev seed places every simulated component on.
	OutpostName = "edge-hq"
	// ServerName is the server's fixed identity: a container's hostname is
	// new each run, and this keeps one server platform component across
	// restarts on a kept database, the one a seed writes history onto.
	ServerName = "server"
	// The well-known login of every walkthrough, so a learner's screen
	// matches the lesson's.
	LoginUser     = "dev"
	LoginPassword = "dev"
	// GuestUser is the platform guest every install holds (#3226): a public
	// lab turns guest sign-in on, and it is the only way in there.
	GuestUser = "guest"
	// PostgresImage is the database the lab runs.
	PostgresImage = "postgres:18"
	// DSN is the database's address on the lab network.
	DSN = "postgres://omniglass:omniglass@db:5432/omniglass?sslmode=disable"
	// ServerURL is the server's address on the lab network, where a
	// container that joins it reaches the API and the console.
	ServerURL = "http://server:8080"
)

// In-container paths and ports.
const (
	dataDir = "/var/lib/omniglass"
	// identityDir is where a lab's outpost keeps its certificate: not under
	// dataDir, which a scale lab mounts read-only there. A container made
	// again gets a new token with it.
	identityDir = "/var/spool/omniglass/identity"
	pgDataDir   = "/var/lib/postgresql"
	consolePort = 8080
	busPort     = 4222
	// The unprivileged pinger needs the outpost's groups admitted: root, and
	// distroless nonroot (65532). The range stays inside the groups a standard
	// rootless Docker maps (0 to 65536), since the kernel refuses a range
	// naming an unmapped group and the outpost would never start (#1506).
	pingGroupRange = "0 65535"
)

// Label keys. The compose keys make `docker compose ls`, `ps` and `logs`,
// and Docker Desktop, show the lab as one project; the lab's own keys name
// the owner (host and pid) the reaper checks.
const (
	LabelComposeProject = "com.docker.compose.project"
	LabelComposeService = "com.docker.compose.service"
	LabelComposeNumber  = "com.docker.compose.container-number"
	LabelComposeOneOff  = "com.docker.compose.oneoff"
	LabelComposeNetwork = "com.docker.compose.network"
	LabelComposeVolume  = "com.docker.compose.volume"
	LabelComposeWorkDir = "com.docker.compose.project.working_dir"
	LabelComposeVersion = "com.docker.compose.version"
	LabelComposeHash    = "com.docker.compose.config-hash"
	LabelComposeFiles   = "com.docker.compose.project.config_files"
	LabelLab            = "omniglass.lab"
	LabelLabHost        = "omniglass.lab.host"
	LabelLabPID         = "omniglass.lab.pid"
	LabelLabPIDNS       = "omniglass.lab.pidns"
	LabelLabPIDStart    = "omniglass.lab.pidstart"
	// LabelLabEphemeral marks a throwaway lab (a demo recorder's, #1197):
	// its data goes with it, and the reaper may remove an abandoned one of
	// any project, which it never does to a learner's lab.
	LabelLabEphemeral = "omniglass.lab.ephemeral"
	// LabelLabScenario and LabelLabSystems are the fleet the lab seeded
	// (#1719): its scenario, and a scale lab's size. A measurement of the
	// running lab reads them (FleetOf), so its report names the fleet the
	// lab really runs, never a flag that could disagree with it.
	LabelLabScenario      = "omniglass.lab.scenario"
	LabelLabSystems       = "omniglass.lab.systems"
	composeVersionClaimed = "2.0.0"
)

// Fleet is the fleet a lab seeded: its scenario, and the size a scale lab
// was resolved at (0 for the empty scenario, which has no size).
type Fleet struct {
	Scenario string
	Systems  int
}

// labels is the fleet as the service labels that carry it.
func (f Fleet) labels() map[string]string {
	l := map[string]string{LabelLabScenario: f.Scenario}
	if f.Systems > 0 {
		l[LabelLabSystems] = strconv.Itoa(f.Systems)
	}
	return l
}

// FleetOf reads the fleet from a lab container's labels. A container with no
// scenario label was brought up by a build before the labels, and one whose
// size is not a count is refused, rather than either read as a guess.
func FleetOf(labels map[string]string) (Fleet, error) {
	f := Fleet{Scenario: labels[LabelLabScenario]}
	if f.Scenario == "" {
		return Fleet{}, fmt.Errorf("the lab's containers name no scenario: it was brought up by a build before the fleet labels, so stop it and bring it up again with this build's `lab run`")
	}
	if v, ok := labels[LabelLabSystems]; ok {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			return Fleet{}, fmt.Errorf("the lab's size label %s=%q is not a count of systems", LabelLabSystems, v)
		}
		f.Systems = n
	}
	return f, nil
}

// Cadence is a cadence profile (#1277): how often the lab's outpost checks in
// and probes reachability. The lab's own profiles keep a change in the
// console visible within seconds; `default` runs the outpost at the product's
// own defaults, so the lab footprint can measure what a real deployment
// costs beside what a lab does.
type Cadence struct {
	Name string
	// Heartbeat is the outpost's check-in interval, and the interval of a
	// driver poll that declares no schedule of its own (#1634).
	Heartbeat string
	// ProbeEvery is the reachability probe interval, on the outpost's own
	// timer, apart from its check-in (#1634).
	ProbeEvery string
	// WorklistEvery is how often the outpost pulls its worklist (#1577), apart
	// from its check-in, so a short check-in does not rebuild every
	// worklist as often.
	WorklistEvery string
	// SimPoll is how often the outpost's simulator re-pulls its component
	// list: a lab's profiles every 2s, so a component added in the console
	// answers within seconds; `default` at the simulator's own default, so a
	// measurement of the product's cadence carries as little of the
	// simulator's own traffic as it can.
	SimPoll string
	// ReportSeconds is the platform's collection report window the lab's
	// seed sets (collection.report_seconds, #1646), so the outpost's delivery
	// and poll figures and the server's land within a walkthrough's minute.
	// Zero leaves the platform's own setting, as a learner's lab and a
	// measurement at the product's defaults do.
	ReportSeconds int
	// ClosedLoopBracket is how often the lab's server brackets its outpost for
	// Platform health's closed loop (#1647), its window ten of them: a
	// learner's lab every 10s, so the window fills in under two minutes; a
	// script's every 1s, so a walkthrough sees an impairment open a gap and
	// clear inside its recorded budget; `default` the server's own minute.
	ClosedLoopBracket string
	// For says who runs at it, in the lab guide's words.
	For string
}

// The cadence profiles, by name.
const (
	CadenceLab         = "lab"
	CadenceWalkthrough = "walkthrough"
	CadenceDefault     = "default"
)

// CadenceProfiles are the profiles a lab runs at, in the order the docs list
// them.
func CadenceProfiles() []Cadence {
	return []Cadence{
		// A learner's lab may run for days, and a probe on every 2s check-in
		// wrote most of its rows (#1273), so it probes every 10s.
		// A console change nudges its outpost to pull at once (#1945, #1997);
		// the lab still pulls every 5s, so a lost nudge costs seconds,
		// without a 1,000-system lab rebuilding every site's worklist
		// every 2s (#1577).
		{Name: CadenceLab, Heartbeat: "2s", ProbeEvery: "10s", WorklistEvery: "5s", SimPoll: "2s", ClosedLoopBracket: "10s",
			For: "a learner's lab: a change in the console shows within seconds"},
		// A script's throwaway lab lives for minutes and probes every 2s, so
		// a walkthrough waiting on a probe's verdict keeps its recorded
		// budget.
		// Its report window is 10s, the setting's floor: at the platform's
		// 60s the first delivery and poll figures land as a minute's
		// recording ends (#1646). Its closed loop brackets every second, a
		// 10s window, so a walkthrough sees an impairment's attribution
		// clear inside its budget (#1647).
		{Name: CadenceWalkthrough, Heartbeat: "2s", ProbeEvery: "2s", WorklistEvery: "2s", SimPoll: "2s", ReportSeconds: 10, ClosedLoopBracket: "1s",
			For: "a script's throwaway lab: a walkthrough waiting on a probe's verdict sees it within seconds"},
		{Name: CadenceDefault, Heartbeat: outpost.DefaultHeartbeat.String(), ProbeEvery: outpost.DefaultProbeEvery.String(), WorklistEvery: outpost.DefaultWorklistEvery.String(), SimPoll: simoutpost.DefaultPoll.String(), ClosedLoopBracket: "1m",
			For: "the product's own defaults: what a deployment's outpost runs at"},
	}
}

// CadenceNames are the profiles' names, for a flag's help.
func CadenceNames() string {
	var names []string
	for _, c := range CadenceProfiles() {
		names = append(names, c.Name)
	}
	return strings.Join(names, ", ")
}

// LookupCadence is the named profile. An empty name is the lab's own: a
// learner's lab runs at `lab`, a throwaway lab at `walkthrough`.
func LookupCadence(name string, ephemeral bool) (Cadence, error) {
	if name == "" {
		name = CadenceLab
		if ephemeral {
			name = CadenceWalkthrough
		}
	}
	for _, c := range CadenceProfiles() {
		if c.Name == name {
			return c, nil
		}
	}
	return Cadence{}, fmt.Errorf("--cadence %q is not a cadence profile; the profiles are %s", name, CadenceNames())
}

// Owner is the process that runs a lab: the reaper removes a lab whose
// owner on this host is gone (killed too hard to tear down).
type Owner struct {
	Host string
	PID  int
	// PIDNS is the owner's PID namespace: a pid means something only inside
	// it, so an owner in another one (a lab run from a container that shares
	// the host's name) is never judged by this namespace's pids.
	PIDNS string
	// Start is when the owner process started, so a pid that a different
	// process now holds (the owner killed hard, its pid reused) is not
	// mistaken for it. Empty where the platform cannot read one.
	Start string
}

// Options are a lab's settings.
type Options struct {
	// Project is the compose project name; every resource is named from it.
	Project string
	// Listen and Port are where the console is published on the host. Port
	// 0 lets Docker pick one, for a second lab beside the first.
	Listen string
	Port   int
	// Image is the omniglass image the server, outpost and seed run.
	Image string
	// Scenario is the fleet the seed lays down: a scale lab scenario's world
	// (the default, ADR-2863) or EmptyScenario.
	Scenario string
	// OutpostToken is the outpost's enrollment token, minted per run: the lab
	// re-enrolls its outpost every time, so it stores no outpost secret.
	OutpostToken     string
	OutpostTokenHash string
	// BusCA is the certificate authority this start's outposts trust the bus
	// by (#1250), as busca writes it to an environment variable. The lab makes
	// it before its database is up, since an outpost's token names it, and the
	// seed stores it. Empty, Run makes one and adds it to the tokens.
	BusCA string
	// Pushers are the services that push their own data (#1743, #3633), each
	// with its token minted per run the same way: the simulator on the
	// service's outpost holds the plaintext, and the seed grants the service's
	// user its one component and sets its credential from the hash and
	// non-secret prefix.
	Pushers []Pusher
	Owner   Owner
	// WorkDir is reported to compose as the project's working directory.
	WorkDir string
	// Ephemeral makes a throwaway lab, for a script (the demo pipeline's
	// recorders and the probe, #1197) rather than a learner: every resource
	// is labeled as such, and its volumes go at teardown.
	Ephemeral bool
	// NoOutpost makes a lab whose pages hold still, for a script that
	// photographs them (the docs screenshots, #1267): the seed lays the scenario's fleet down without the
	// simulated fleet's wiring, so no outpost runs and nothing collects (a
	// scale lab enrolls its first site's outpost, which reads silent, #2934).
	// Only a throwaway lab may run without one.
	NoOutpost bool
	// PlatformHistory seeds an hour of the server's own platform figures
	// before the lab comes up (#1790), so a capture of platform health draws
	// full lines instead of the few minutes a fresh lab has. It is a
	// capture's, never a learner's: those figures are made up, so only a
	// throwaway lab takes it, and never a scale lab, whose figures are the
	// measurement.
	PlatformHistory bool
	// SimClockOffset runs the simulated world's clock this far ahead of real
	// time (#2800): each outpost's simulator reads it, so a lab test can stand
	// the lab calendar's "now" inside a chosen meeting. Zero is real time. It
	// moves what the simulated world reads, never the node's collection
	// cadence or a timestamp Omniglass stamps.
	SimClockOffset time.Duration
	// TimeZone is the one IANA zone every site of a scale lab is put on (#4301),
	// handed to the seed, which writes it into each site's world; empty leaves
	// each site its own. TimeZoneNamed says a flag named it, so the command that
	// brings the lab back names it too.
	TimeZone      string
	TimeZoneNamed bool
	// HealthHistory seeds the scale scenario's health storyline (#2728,
	// ADR-2726): 30 days of health behind every system and the past alarms
	// that explain the showcase rooms' stretches, so a capture reads a fleet
	// that had been running. Made up, so only a throwaway lab takes it, and
	// only a scale lab has a scenario storyline; the perf labs never ask.
	HealthHistory bool
	// SSO runs an identity provider beside the lab (#2362), Dex with the
	// lab's demo client and person (sso.go), and has the seed configure
	// single sign-on against it and link the demo person, so a walkthrough
	// signs in through the provider's own login form. A script's only: the
	// issuer is an address on the lab network, which a learner's browser on
	// the host cannot reach, so it needs Ephemeral.
	SSO bool
	// Public is a public demo's lab (#3226): the seed turns guest sign-in on
	// and gives every person a random password nobody is shown, so guest
	// sign-in is the only way in; the console renders as the showcase unless
	// the run names a presentation. Omnibot plays its recording: a public lab
	// takes no model key and no assistant setting.
	Public bool
	// PublicKeep is a kept public lab (#3577, lab run --public --keep): it
	// starts on the data its last run left instead of from the seed, and the
	// seed locks it down again on every start and revokes every session and
	// token issued before it. Only a public lab takes it.
	PublicKeep bool
	// OwnerPassword is the owner's password the run was given (#4375), empty for
	// the well-known one. The run alone holds it, to prove sign-in; the seed is
	// handed OwnerPasswordHash.
	OwnerPassword     string
	OwnerPasswordHash string
	// OmnibotReplay names the recording the lab's omnibot plays when no live
	// model is configured (#2298); empty is the scenario's own (OmnibotReplayFor).
	OmnibotReplay string
	// Presentation is how the lab's console renders: lab (the default, empty
	// too) or showcase, which hides the lab banner and the simulator's
	// surfaces (#3225). The server is told on its command line.
	Presentation string
	// OmnibotKey is a live model's key (#2109), read from the host's env:
	// the server alone is handed it, as the env-backed platform secret
	// OmnibotKeySecret with the assistant settings naming it (#2223), so
	// nothing seals it. Empty plays the recording.
	OmnibotKey string
	// ServerEnv is the host's OMNIGLASS_SETTING__<NS>__<KEY>=value and
	// OMNIGLASS_SECRET__<NAME>=<json> entries (#2223), forwarded to the server
	// alone so its env settings layer and its env secrets take them: a lab
	// exported with the Bedrock five runs omnibot on Bedrock with no further
	// command. Each entry is checked to carry one of the two prefixes; the
	// server judges the rest at boot.
	ServerEnv []string
	// Cadence names the outpost's cadence profile (CadenceProfiles); empty is
	// the lab's own.
	Cadence string
	// Systems and SiteOutposts make a scale lab (#1554): the scale lab
	// scenario Scenario resolved at Systems systems, with one outpost per site
	// in place of the one dev outpost. The seed lays the plan down and enrolls
	// each site's outpost with its token's hash.
	Systems      int
	SiteOutposts []SiteOutpost
	// OneOutpost has the lab's one site outpost serve every site (#3945), where
	// a lab otherwise runs an outpost per site. The sandbox runs this way: it is
	// one container, and outposts sharing a loopback overwrite each other's fault
	// rules. The seed lays down the same fleet, every site's outpost included, and
	// binds every site to this one, so the other sites' outposts never connect.
	OneOutpost bool
	// Scene names a scene to seed beside a scale lab's plan (#2932, ADR-2863):
	// content layered onto the scenario's world, such as the training scene's
	// people, rules, faults, method zoo and worked telemetry a learner's lab
	// carries. A perf or scale lab names none, so it measures the fleet.
	Scene string
	// Learner marks the learner's lab (ADR-2863): a lab run with no --systems,
	// the default world at the default size, kept unless it is a script's
	// throwaway. It is a scale lab in shape (a plan, an outpost per site), but
	// it comes back with a bare `omniglass lab run` and points at the
	// walkthroughs recorded on it.
	Learner bool
	// InduceUnregistered makes one simulated device of a scale lab answer a
	// property key no driver registers (#1698), so the delivery table reads
	// a property loss caused by refused-unregistered. Off by default; the
	// seed does the work.
	InduceUnregistered bool
	// SharedBuffersMiB is a scale lab's Postgres shared_buffers (#1930),
	// which the runner sizes from the host and the fleet once it has read
	// the host. Zero is a host not read.
	SharedBuffersMiB int64
}

// SiteOutpost is one site's outpost in a scale lab: its name, the enrollment
// token minted for it this run, and how many simulated components the plan
// places on it.
type SiteOutpost struct {
	Name       string
	Token      string
	TokenHash  string
	Components int
}

// A scale lab's shared_buffers (#1930): at most a quarter of the host and
// at most what the fleet leaves spare, no less than Postgres's own default
// and no more than 8 GB, so the outposts beside it keep theirs; a host not read
// gets a size an 8 GB laptop carries.
const (
	sharedBuffersFloorMiB   = 128
	sharedBuffersCeilingMiB = 8 << 10
	sharedBuffersUnreadMiB  = 1 << 10
)

// PostgresSharedBuffersMiB is the most shared_buffers a scale lab takes on
// a host of memBytes, in MiB: a quarter of it, bounded.
func PostgresSharedBuffersMiB(memBytes int64) int64 {
	if memBytes <= 0 {
		return sharedBuffersUnreadMiB
	}
	return min(max(memBytes/4>>20, sharedBuffersFloorMiB), sharedBuffersCeilingMiB)
}

// postgresSharedBuffers is a scale lab's shared_buffers setting in
// Postgres's own units (MB is MiB to it): buffersMiB, or the size for a host
// not read when it is zero.
func postgresSharedBuffers(buffersMiB int64) string {
	if buffersMiB <= 0 {
		buffersMiB = PostgresSharedBuffersMiB(0)
	}
	return strconv.FormatInt(buffersMiB, 10) + "MB"
}

// postgresCmd is a scale lab's database command: Postgres sized for the
// fleet it simulates (#1930). The stock 128 MB of shared buffers and 1 GB of
// WAL had the 3,000 soak checkpointing on WAL volume four times as often as
// on time, and a commit stalled behind each one. Larger buffers and WAL with
// a 15 minute timeout space checkpoints out, lz4 shrinks the full-page images
// each checkpoint forces, and I/O timing makes pg_stat_io say where a stall
// went. synchronous_commit stays on: the bus acks a batch once its commit
// returns, and assumes it durable.
func postgresCmd(buffersMiB int64) []string {
	cmd := []string{"postgres"}
	for _, setting := range []string{
		// `lab measure` reads each row's ingest lag from its commit time
		// (#1556), which Postgres keeps only when asked at start.
		"track_commit_timestamp=on",
		"shared_buffers=" + postgresSharedBuffers(buffersMiB),
		"max_wal_size=8GB",
		"checkpoint_timeout=15min",
		"wal_compression=lz4",
		"track_io_timing=on",
		"track_wal_io_timing=on",
	} {
		cmd = append(cmd, "-c", setting)
	}
	return cmd
}

// Scale reports whether the options make a scale lab.
func (o Options) Scale() bool { return o.Systems > 0 || len(o.SiteOutposts) > 0 }

// Mount is a named volume mounted into a container.
type Mount struct {
	Volume   string
	Target   string
	ReadOnly bool
}

// Publish is the one port the lab publishes on the host.
type Publish struct {
	HostIP        string
	HostPort      int
	ContainerPort int
}

// Service is one container of the project.
type Service struct {
	// Name is the compose service name, which is also its address on the
	// lab network.
	Name string
	// Container is the container's name.
	Container string
	Image     string
	// Entrypoint overrides the image's entrypoint; empty keeps it.
	Entrypoint []string
	Cmd        []string
	Env        []string
	// User overrides the image's user; empty keeps it (the omniglass image
	// runs nonroot).
	User    string
	CapAdd  []string
	Sysctls map[string]string
	Mounts  []Mount
	Publish *Publish
	// NetworkOf is the container whose network namespace this one shares,
	// loopback included; empty joins the lab network under Name.
	NetworkOf string
	// Health is a container healthcheck command (exec form), if any.
	Health []string
	// Restart is the restart policy: the outpost restarts if it crashes.
	Restart string
	// OneOff marks a run-once container (compose's oneoff label).
	OneOff bool
	Labels map[string]string
	// Role says what the container is for, in a learner's words: the lab
	// guide's topology table reads it.
	Role string
	// CPUs and MemoryBytes cap the container (#1892); zero is no cap.
	CPUs        float64
	MemoryBytes int64
	// Aliases are more names it answers to on its network, and AlsoOn more
	// networks it joins. The sandbox's (#3945), as Confine is.
	Aliases []string
	AlsoOn  []string
	// Confine takes away what a container is given by default; nil leaves
	// Docker's defaults, as every container of lab run has.
	Confine *Confinement
}

// Volume is a named volume the project keeps across runs.
type Volume struct {
	Key    string
	Name   string
	Labels map[string]string
	Holds  string
}

// Spec is the whole project: what the runner realizes.
type Spec struct {
	Project string
	// Owner is the run that owns what the spec creates; its own teardown
	// removes only what carries this owner.
	Owner Owner
	// Ephemeral is a throwaway lab's (Options.Ephemeral).
	Ephemeral bool
	// Public is a public demo's lab (Options.Public): it signs in as the guest.
	Public bool
	// OwnerPassword is the owner's password when the run was given one
	// (Options.OwnerPassword); no container is handed it.
	OwnerPassword string
	Network       string
	// NetworkLabels label the lab network.
	NetworkLabels map[string]string
	Volumes       []Volume
	DB            Service
	Seed          Service
	Server        Service
	// Outpost is the lab's one outpost; a scale lab has none, and runs Outposts,
	// one per site, instead.
	Outpost  Service
	Outposts []Service
	// IdP is the identity provider a lab with SSO runs (Options.SSO); empty
	// in every other lab.
	IdP Service
	// Sandbox, when set, is the sealed form of this plan (#3945): its processes
	// run in one container, so none of the services above is started.
	Sandbox *Sandbox
}

// Services are the project's containers in start order.
func (s Spec) Services() []Service {
	out := []Service{s.DB}
	if s.IdP.Name != "" {
		out = append(out, s.IdP)
	}
	out = append(out, s.Seed, s.Server)
	if s.Outpost.Name != "" {
		out = append(out, s.Outpost)
	}
	return append(out, s.Outposts...)
}

// WithImage is the spec with the omniglass image's services (the seed, the
// server and every outpost) running image, which a run pins to the image ID its
// preflight checked. Pure: the receiver is unchanged.
func (s Spec) WithImage(image string) Spec {
	s.Seed.Image, s.Server.Image = image, image
	if s.Outpost.Name != "" {
		s.Outpost.Image = image
	}
	outposts := make([]Service, len(s.Outposts))
	for i, n := range s.Outposts {
		n.Image = image
		outposts[i] = n
	}
	s.Outposts = outposts
	return s
}

// ProjectLabels are the labels that select everything a project created.
func ProjectLabels(project string) map[string]string {
	return map[string]string{LabelComposeProject: project, LabelLab: project}
}

// OwnedLabels select what one run of the project created: its teardown
// removes only those, so a run never removes another live lab's (two runs
// racing to one project). A spec with no owner selects the whole project.
func OwnedLabels(s Spec) map[string]string {
	l := ProjectLabels(s.Project)
	if s.Owner.PID != 0 {
		l[LabelLabHost], l[LabelLabPID], l[LabelLabPIDNS] = s.Owner.Host, strconv.Itoa(s.Owner.PID), s.Owner.PIDNS
	}
	if s.Ephemeral {
		l[LabelLabEphemeral] = "true"
	}
	return l
}

// Plan turns the options into the project spec. Pure.
func Plan(o Options) (Spec, error) {
	if o.Project == "" {
		o.Project = DefaultProject
	}
	if o.Listen == "" {
		o.Listen = DefaultListen
	}
	if o.Scenario == "" {
		o.Scenario = DefaultScenario
	}
	if net.ParseIP(o.Listen) == nil {
		return Spec{}, fmt.Errorf("--listen %q is not an IP address", o.Listen)
	}
	if o.Port < 0 || o.Port > 65535 {
		return Spec{}, fmt.Errorf("--port %d is not a port", o.Port)
	}
	if o.Image == "" {
		return Spec{}, fmt.Errorf("lab: no image to run")
	}
	if o.Ephemeral && o.Project == DefaultProject {
		return Spec{}, fmt.Errorf("a throwaway lab removes its data when it stops, so it needs a --project of its own, never %s", DefaultProject)
	}
	if o.OmnibotReplay != "" {
		if err := CheckOmnibotReplay(o.OmnibotReplay); err != nil {
			return Spec{}, err
		}
	}
	if err := CheckPresentation(o.Presentation); err != nil {
		return Spec{}, err
	}
	cadence, err := LookupCadence(o.Cadence, o.Ephemeral)
	if err != nil {
		return Spec{}, err
	}
	switch {
	case o.Scale() && o.Systems <= 0:
		return Spec{}, fmt.Errorf("a scale lab runs at a size: it needs --systems")
	case o.Scale() && o.NoOutpost && len(o.SiteOutposts) > 0:
		return Spec{}, fmt.Errorf("a scale lab with --no-outpost runs no outpost, so it plans none per site")
	case o.Scale() && !o.NoOutpost && len(o.SiteOutposts) == 0:
		return Spec{}, fmt.Errorf("a scale lab runs an outpost per site: plan them, or run with --no-outpost")
	case o.Scene != "" && !o.Scale():
		return Spec{}, fmt.Errorf("--scene layers a scene onto a scale lab scenario's world: it needs --systems")
	}
	if o.OneOutpost && (len(o.SiteOutposts) != 1 || !o.Ephemeral) {
		return Spec{}, fmt.Errorf("lab: one outpost for every site is a throwaway lab's, planned with that one outpost")
	}
	if err := checkPusherOutposts(o); err != nil {
		return Spec{}, err
	}
	if o.InduceUnregistered && !o.Scale() {
		return Spec{}, fmt.Errorf("--induce-unregistered is a scale lab's: it needs --systems")
	}
	if o.HealthHistory && !o.Scale() {
		return Spec{}, fmt.Errorf("--health-history seeds a scale scenario's storyline, so it needs --systems")
	}
	if o.HealthHistory && !o.Ephemeral {
		return Spec{}, fmt.Errorf("--health-history seeds made-up health history for a capture, so it needs a throwaway (--ephemeral) lab: a lab you keep reads its own")
	}
	for _, e := range o.ServerEnv {
		if name, _, _ := strings.Cut(e, "="); !strings.HasPrefix(name, settings.EnvPrefix) && !strings.HasPrefix(name, secret.EnvPrefix) {
			return Spec{}, fmt.Errorf("lab: %s is not a server setting or secret variable (%s<NAMESPACE>__<KEY> or %s<NAME>)", name, settings.EnvPrefix, secret.EnvPrefix)
		}
	}
	if o.PlatformHistory && !o.Ephemeral {
		return Spec{}, fmt.Errorf("--platform-history seeds made-up platform figures for a capture, so it needs --ephemeral: a learner's lab reads its own")
	}
	if o.SSO && !o.Ephemeral {
		return Spec{}, fmt.Errorf("--sso runs an identity provider on the lab network, which a browser on this machine cannot reach, so it needs --ephemeral: a script's lab, whose browser joins that network")
	}
	if err := checkPublic(o); err != nil {
		return Spec{}, err
	}
	if o.NoOutpost && !o.Ephemeral {
		return Spec{}, fmt.Errorf("a lab with no outpost is a script's, so it needs --ephemeral: a learner's lab keeps its fleet, and one seeded without the simulated wiring would never collect")
	}
	owner := map[string]string{
		LabelLab: o.Project, LabelLabHost: o.Owner.Host, LabelLabPID: strconv.Itoa(o.Owner.PID), LabelLabPIDNS: o.Owner.PIDNS,
		LabelLabPIDStart: o.Owner.Start, LabelComposeProject: o.Project,
	}
	if o.Ephemeral {
		owner[LabelLabEphemeral] = "true"
	}
	with := func(extra map[string]string) map[string]string {
		m := map[string]string{}
		for k, v := range owner {
			m[k] = v
		}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}
	fleet := Fleet{Scenario: o.Scenario}
	if o.Scale() {
		fleet.Systems = o.Systems
	}
	fleetLabels := fleet.labels()
	volDB, volData := o.Project+"_db", o.Project+"_data"
	spec := Spec{
		Project:       o.Project,
		Owner:         o.Owner,
		Ephemeral:     o.Ephemeral,
		Public:        o.Public,
		OwnerPassword: o.OwnerPassword,
		Network:       o.Project + "_default",
		NetworkLabels: with(map[string]string{LabelComposeNetwork: "default", LabelComposeVersion: composeVersionClaimed}),
		Volumes: []Volume{
			{Key: "db", Name: volDB, Holds: "the database",
				Labels: with(map[string]string{LabelComposeVolume: "db", LabelComposeVersion: composeVersionClaimed})},
			{Key: "data", Name: volData, Holds: "the server's data directory: the lab's own encryption key and the bus's store",
				Labels: with(map[string]string{LabelComposeVolume: "data", LabelComposeVersion: composeVersionClaimed})},
		},
	}
	svc := func(name string, oneOff bool) map[string]string {
		of := "False"
		if oneOff {
			of = "True"
		}
		l := with(map[string]string{
			LabelComposeService: name, LabelComposeNumber: "1", LabelComposeOneOff: of,
			LabelComposeWorkDir: o.WorkDir, LabelComposeVersion: composeVersionClaimed,
		})
		maps.Copy(l, fleetLabels)
		return l
	}
	dsn := DSN
	appEnv := []string{
		"OMNIGLASS_DSN=" + dsn,
		"OMNIGLASS_DATA_DIR=" + dataDir,
	}
	spec.DB = Service{
		Name: "db", Container: o.Project + "-db-1", Image: PostgresImage,
		Env:    []string{"POSTGRES_USER=omniglass", "POSTGRES_PASSWORD=omniglass", "POSTGRES_DB=omniglass"},
		Mounts: []Mount{{Volume: volDB, Target: pgDataDir}},
		Health: []string{"CMD-SHELL", "pg_isready -U omniglass -d omniglass"},
		Labels: svc("db", false),
		Role:   "Postgres, the lab's own database. On the lab network only, never published.",
	}
	seedCmd := []string{"lab", "seed", "--scenario", o.Scenario, "--outpost", OutpostName,
		"--user", LoginUser}
	if o.NoOutpost {
		seedCmd = append(seedCmd, "--no-outpost")
	} else if cadence.ReportSeconds > 0 {
		// A lab with no outpost has no collection to report, and its pages
		// hold still for the docs shots, so only a lab with its outpost sets
		// the window.
		seedCmd = append(seedCmd, "--report-seconds", strconv.Itoa(cadence.ReportSeconds))
	}
	if o.PlatformHistory {
		seedCmd = append(seedCmd, "--platform-history")
	}
	if o.SSO {
		seedCmd = append(seedCmd, "--sso")
	}
	replay := o.OmnibotReplay
	if replay == "" {
		replay = OmnibotReplayFor(o.Scenario, o.Scene)
	}
	if o.Public {
		seedCmd = append(seedCmd, "--public")
		if o.PublicKeep {
			seedCmd = append(seedCmd, "--keep")
		}
	}
	seedCmd = append(seedCmd, "--omnibot-replay", replay)
	pusherTokens := PusherTokensEnv + "=" + FormatPusherTokens(o.Pushers)
	seedEnv := append(append([]string{}, appEnv...), "OMNIGLASS_LAB_OUTPOST_TOKEN_HASH="+o.OutpostTokenHash, pusherTokens)
	if o.Scale() {
		seedCmd = []string{"lab", "seed", "--scenario", o.Scenario, "--systems", strconv.Itoa(o.Systems),
			"--user", LoginUser}
		if o.InduceUnregistered {
			seedCmd = append(seedCmd, "--induce-unregistered")
		}
		if o.HealthHistory {
			seedCmd = append(seedCmd, "--health-history")
		}
		// The dev lab's options, on the one world (#2932).
		if o.NoOutpost {
			seedCmd = append(seedCmd, "--no-outpost")
		} else if cadence.ReportSeconds > 0 {
			seedCmd = append(seedCmd, "--report-seconds", strconv.Itoa(cadence.ReportSeconds))
		}
		if o.PlatformHistory {
			seedCmd = append(seedCmd, "--platform-history")
		}
		if o.SSO {
			seedCmd = append(seedCmd, "--sso")
		}
		if o.Scene != "" {
			seedCmd = append(seedCmd, "--scene", o.Scene)
		}
		if o.OneOutpost {
			seedCmd = append(seedCmd, "--one-outpost")
		}
		if o.Public {
			seedCmd = append(seedCmd, "--public")
		}
		seedCmd = append(seedCmd, "--omnibot-replay", replay)
		if !o.Ephemeral && (!o.Public || o.PublicKeep) {
			// A kept scale lab (#1633): the seed keeps the fleet its
			// database already holds and re-enrolls the site outposts. A
			// public lab keeps only with --keep (#3577): without it the
			// seed refuses a database that holds data.
			seedCmd = append(seedCmd, "--keep")
		}
		seedEnv = append(append([]string{}, appEnv...), SiteOutpostTokenHashesEnv+"="+FormatSiteOutpostTokenHashes(o.SiteOutposts), pusherTokens)
	}
	if o.BusCA != "" {
		seedEnv = append(seedEnv, BusCAEnv+"="+o.BusCA)
	}
	if o.TimeZone != "" {
		seedEnv = append(seedEnv, TimeZoneEnv+"="+o.TimeZone)
	}
	if o.OwnerPasswordHash != "" {
		seedEnv = append(seedEnv, OwnerPasswordHashEnv+"="+o.OwnerPasswordHash)
	}
	spec.Seed = Service{
		Name: "seed", Container: o.Project + "-seed-run-1", Image: o.Image,
		Cmd:    seedCmd,
		Env:    seedEnv,
		Mounts: []Mount{{Volume: volData, Target: dataDir}},
		OneOff: true,
		Labels: svc("seed", true),
		Role: "Runs once per lab start: migrates, marks the database as a lab's, seeds the fleet and the " +
			"login on the first run, and enrolls the outpost afresh.",
	}
	if o.Scale() {
		spec.DB.Cmd = postgresCmd(o.SharedBuffersMiB)
	}
	serverCmd := []string{"server", "--lab"}
	spec.Server = Service{
		Name: "server", Container: o.Project + "-server-1", Image: o.Image,
		Cmd: serverCmd,
		Env: append(append([]string{}, appEnv...),
			"OMNIGLASS_ADDR=0.0.0.0:"+strconv.Itoa(consolePort),
			"OMNIGLASS_NATS_ADDR=0.0.0.0:"+strconv.Itoa(busPort),
			"OMNIGLASS_NATS_URL=tls://server:"+strconv.Itoa(busPort),
			"OMNIGLASS_NATS_STORE_DIR="+dataDir+"/nats",
			"OMNIGLASS_SERVER_NAME="+ServerName,
			// The closed loop's bracket, and the cadence the outpost runs at,
			// which a server is otherwise not told (#1647).
			"OMNIGLASS_CLOSED_LOOP_BRACKET="+cadence.ClosedLoopBracket,
			"OMNIGLASS_CLOSED_LOOP_HEARTBEAT="+cadence.Heartbeat,
			"OMNIGLASS_CLOSED_LOOP_PROBE_EVERY="+cadence.ProbeEvery),
		Mounts:  []Mount{{Volume: volData, Target: dataDir}},
		Publish: &Publish{HostIP: o.Listen, HostPort: o.Port, ContainerPort: consolePort},
		Restart: "on-failure",
		Labels:  svc("server", false),
		Role: "The control plane and the console, in lab mode. Its console is the one published port; " +
			"its bus listens on the lab network for the outpost.",
	}
	if o.Presentation != "" {
		spec.Server.Cmd = append(spec.Server.Cmd, "--presentation", o.Presentation)
	}
	// The server starts and ends meetings on the clock the simulators keep (#4301).
	if o.SimClockOffset != 0 {
		spec.Server.Env = append(spec.Server.Env, simoutpost.ClockOffsetEnv+"="+o.SimClockOffset.String())
	}
	// The seed writes the lab's omnibot recording (#2121), a scale lab's
	// too (#2298), and the server plays it when no live model is configured.
	spec.Server.Env = append(spec.Server.Env, "OMNIGLASS_OMNIBOT_REPLAY="+OmnibotReplayPath)
	// The host's settings and secret variables (#2223) reach the server
	// alone, after the lab's own, so the server's env layer and env secrets
	// resolve them; --omnibot-key-env adds its own beneath the shell's.
	spec.Server.Env = append(spec.Server.Env, o.ServerEnv...)
	if o.OmnibotKey != "" {
		spec.Server.Env = append(spec.Server.Env, OmnibotKeyServerEnv(o.OmnibotKey, o.ServerEnv)...)
	}
	outpostCmd := []string{"outpost", "run", "--simulate", "--impairments", "--heartbeat", cadence.Heartbeat,
		"--probe-every", cadence.ProbeEvery, "--worklist-every", cadence.WorklistEvery, "--poll", cadence.SimPoll}
	sysctls, err := OutpostSysctls()
	if err != nil {
		return Spec{}, err
	}
	// A scale lab's simulator holds the world its plan resolves to (#2773):
	// the seed writes one world file per site outpost into the data volume,
	// and each outpost reads its own through a read-only mount of it. The
	// lab without a plan has no world: its simulator holds no calendar and
	// no rooms.
	outpostService := func(service, name, token string, components int, role string) Service {
		var worldEnv []string
		var worldMounts []Mount
		if o.Scale() {
			worldEnv = []string{simoutpost.WorldEnv + "=" + WorldFile(name)}
			worldMounts = []Mount{{Volume: volData, Target: dataDir, ReadOnly: true}}
		}
		if o.SimClockOffset != 0 {
			worldEnv = append(worldEnv, simoutpost.ClockOffsetEnv+"="+o.SimClockOffset.String())
		}
		// An outpost per site means a simulator per site, and the meeting
		// platform at one manages the components of all of them, so each
		// answers the others on the lab network (#3984). The address is the
		// outpost's own name there, and no port is published.
		if len(o.SiteOutposts) > 1 {
			worldEnv = append(worldEnv, simoutpost.PeerAddrEnv+"="+name+":"+strconv.Itoa(peerPort),
				simoutpost.PeerTokenEnv+"="+peerToken(o.SiteOutposts))
		}
		memory := OutpostMemoryLimit(components)
		return Service{
			Name: service, Container: o.Project + "-" + service + "-1", Image: o.Image,
			Cmd: outpostCmd,
			Env: append([]string{
				"OMNIGLASS_SERVER=http://server:" + strconv.Itoa(consolePort),
				"OMNIGLASS_OUTPOST_NAME=" + name,
				"OMNIGLASS_OUTPOST_TOKEN=" + token,
				"OMNIGLASS_OUTPOST_IDENTITY_DIR=" + identityDir,
				simoutpost.PushersEnv + "=" + simoutpost.FormatPushers(outpostPushers(o.Pushers, name)),
				GoMemLimitEnv(memory),
			}, worldEnv...),
			Mounts: worldMounts,
			// Distroless grants an added capability to root only, so the outpost
			// runs as root inside its own container, to hold NET_ADMIN for the
			// impairments; it reaches that container's namespace, never the
			// host's.
			User:    "0:0",
			CapAdd:  []string{"NET_ADMIN"},
			Sysctls: sysctls,
			Restart: "on-failure",
			Labels:  svc(service, false),
			Role:    role,
			// CPU and memory for the site it serves, an edge box's at least.
			CPUs:        OutpostCPULimit(components),
			MemoryBytes: memory,
		}
	}
	services := []*Service{&spec.DB, &spec.Seed, &spec.Server}
	if o.SSO {
		// Dex writes its configuration from its env, where Dex reads it, and
		// serves it; the issuer and the callback are both addresses on the
		// lab network.
		spec.IdP = Service{
			Name: DexService, Container: o.Project + "-" + DexService + "-1", Image: DexImage,
			Entrypoint: []string{"sh", "-c", `printf '%s' "$` + dexConfigEnv + `" > /tmp/dex.yaml && exec dex serve /tmp/dex.yaml`},
			Env:        []string{dexConfigEnv + "=" + DexConfig(DexIssuer, ServerURL+sso.CallbackPath)},
			Health:     []string{"CMD", "wget", "-q", "-O", "/dev/null", "http://127.0.0.1:" + strconv.Itoa(DexPort) + "/dex/.well-known/openid-configuration"},
			Restart:    "on-failure",
			Labels:     svc(DexService, false),
			Role: "Dex, the identity provider a script's lab signs in through with single sign-on: one demo " +
				"client (the server) and one demo person, on the lab network only.",
		}
		services = append(services, &spec.IdP)
	}
	switch {
	case o.Scale() && o.NoOutpost:
		// A scale lab with no outpost runs none (#2932): its fleet holds still.
	case o.Scale():
		// One outpost per site, each its own container with its own loopback,
		// where its simulator serves that site's components.
		spec.Outposts = make([]Service, len(o.SiteOutposts))
		for i, n := range o.SiteOutposts {
			spec.Outposts[i] = outpostService(n.Name, n.Name, n.Token, n.Components, fmt.Sprintf(
				"The edge outpost %s with the simulator in its own process, serving its site's %d simulated components on its loopback.",
				n.Name, n.Components))
			services = append(services, &spec.Outposts[i])
		}
	default:
		spec.Outpost = outpostService("outpost", OutpostName, o.OutpostToken, 0,
			"The edge outpost "+OutpostName+" with the simulator in its own process: the simulated components "+
				"sit on its loopback, and it collects from them for real. NET_ADMIN, for the impairments, "+
				"reaches only this container's network.")
		services = append(services, &spec.Outpost)
	}
	// compose lists a container as its project's only when it carries a
	// config hash (and warns without a config-files label), so each service
	// gets the hash of what it runs, as compose's own would be.
	for _, p := range services {
		p.Labels[LabelComposeHash] = configHash(*p)
		p.Labels[LabelComposeFiles] = ""
	}
	return spec, nil
}

// peerPort is where each site's simulator answers the others.
const peerPort = 9970

// peerToken is the token the simulators of one start share: from the outpost
// tokens minted for it, so it changes when they do and nothing else holds it.
func peerToken(outposts []SiteOutpost) string {
	h := sha256.New()
	for _, n := range outposts {
		fmt.Fprintf(h, "%s\x00", n.Token)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// OwnerPasswordEnv is the variable a run takes the lab owner's password from
// (#4375): an environment variable and never a flag, so it is in no list of
// running programs. OwnerPasswordHashEnv hands the seed its hash.
const (
	OwnerPasswordEnv     = "OMNIGLASS_LAB_OWNER_PASSWORD"
	OwnerPasswordHashEnv = "OMNIGLASS_LAB_OWNER_PASSWORD_HASH"
)

// SiteOutpostTokenHashesEnv carries a scale lab's outpost enrollment token hashes
// to its seed, as FormatSiteOutpostTokenHashes writes them.
const SiteOutpostTokenHashesEnv = "OMNIGLASS_LAB_SITE_OUTPOST_TOKEN_HASHES"

// FormatSiteOutpostTokenHashes writes each site outpost's token hash as
// name=hash, comma separated; ParseSiteOutpostTokenHashes reads it back.
func FormatSiteOutpostTokenHashes(outposts []SiteOutpost) string {
	parts := make([]string, len(outposts))
	for i, n := range outposts {
		parts[i] = n.Name + "=" + n.TokenHash
	}
	return strings.Join(parts, ",")
}

// ParseSiteOutpostTokenHashes reads FormatSiteOutpostTokenHashes back, by outpost
// name.
func ParseSiteOutpostTokenHashes(s string) (map[string]string, error) {
	out := map[string]string{}
	if s == "" {
		return out, nil
	}
	for _, part := range strings.Split(s, ",") {
		name, hash, ok := strings.Cut(part, "=")
		if !ok || name == "" || hash == "" {
			return nil, fmt.Errorf("lab: %s: %q is not name=hash", SiteOutpostTokenHashesEnv, part)
		}
		out[name] = hash
	}
	return out, nil
}

// Pusher is one service a lab runs that pushes its own data (#1743, #3633):
// its component's name, the profile its simulator runs, the outpost whose
// simulator runs it, and the token minted for its user this run. Token reaches
// that outpost's env alone; TokenHash and TokenPrefix reach the seed.
type Pusher struct {
	Name, Profile, Outpost string
	Token                  string
	TokenHash, TokenPrefix string
}

// outpostPushers is the pushers the named outpost's emulator runs. Pure.
func outpostPushers(ps []Pusher, outpost string) []simoutpost.Pusher {
	var out []simoutpost.Pusher
	for _, p := range ps {
		if p.Outpost == outpost {
			out = append(out, simoutpost.Pusher{Name: p.Name, Profile: p.Profile, Token: p.Token})
		}
	}
	return out
}

// checkPusherOutposts refuses a pusher planned onto an outpost the lab does not
// run: its user would be seeded and nothing would ever push for it.
func checkPusherOutposts(o Options) error {
	outposts := map[string]bool{}
	switch {
	case o.Scale():
		for _, n := range o.SiteOutposts {
			outposts[n.Name] = true
		}
	case !o.NoOutpost:
		outposts[OutpostName] = true
	}
	for _, p := range o.Pushers {
		if !outposts[p.Outpost] {
			return fmt.Errorf("lab: pusher %s is planned onto outpost %s, which this lab does not run", p.Name, p.Outpost)
		}
	}
	return nil
}

// PusherTokensEnv carries every pusher's token hash and non-secret prefix
// to the seed, as FormatPusherTokens writes them; never a plaintext token.
const PusherTokensEnv = "OMNIGLASS_LAB_PUSHER_TOKENS"

// PusherToken is what the seed sets a pusher's credential from.
type PusherToken struct {
	Hash, Prefix string
}

// FormatPusherTokens writes each pusher as name=hash:prefix, comma
// separated; ParsePusherTokens reads it back.
func FormatPusherTokens(ps []Pusher) string {
	parts := make([]string, len(ps))
	for i, p := range ps {
		parts[i] = p.Name + "=" + p.TokenHash + ":" + p.TokenPrefix
	}
	return strings.Join(parts, ",")
}

// ParsePusherTokens reads FormatPusherTokens back, by pusher name. A part
// missing a field, or a pusher given twice, is refused. Pure.
func ParsePusherTokens(s string) (map[string]PusherToken, error) {
	out := map[string]PusherToken{}
	if s == "" {
		return out, nil
	}
	for _, part := range strings.Split(s, ",") {
		name, rest, ok := strings.Cut(part, "=")
		hash, prefix, ok2 := strings.Cut(rest, ":")
		if !ok || !ok2 || name == "" || hash == "" || prefix == "" {
			return nil, fmt.Errorf("lab: %s: %q is not name=hash:prefix", PusherTokensEnv, part)
		}
		if _, dup := out[name]; dup {
			return nil, fmt.Errorf("lab: %s: pusher %q is given twice", PusherTokensEnv, name)
		}
		out[name] = PusherToken{Hash: hash, Prefix: prefix}
	}
	return out, nil
}

// configHash is a service's compose config hash: the sha256 of what it runs
// (its image, command, user, capabilities, sysctls and caps; never its env,
// which carries the outpost's token). An uncapped service hashes as it did
// before caps existed.
func configHash(s Service) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00%q\x00%s\x00%q", s.Image, s.Cmd, s.User, s.CapAdd)
	if len(s.Entrypoint) > 0 {
		fmt.Fprintf(h, "\x00entrypoint=%q", s.Entrypoint)
	}
	for _, k := range SortedKeys(s.Sysctls) {
		fmt.Fprintf(h, "\x00%s=%s", k, s.Sysctls[k])
	}
	if s.CPUs != 0 || s.MemoryBytes != 0 {
		fmt.Fprintf(h, "\x00cpus=%g\x00memory=%d", s.CPUs, s.MemoryBytes)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// SortedKeys is a map's keys in order, for stable rendering.
func SortedKeys[V any](m map[string]V) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

// RestartCommand is the command that brings this lab back with its data, for
// the stop line's hint. A learner's lab comes back with a bare lab run; a
// kept scale lab (#1633) needs its own scenario, size and --keep (and its
// cadence, when not the lab's own, and its project, when not the scale lab's
// own, since the data lives in that project's volumes), or a bare run would
// start the learner's lab (ADR-2863), which names only what it changed of
// the default. A public lab's names --public --keep (#3577).
func RestartCommand(o Options) string {
	cmd := restartCommand(o)
	if o.TimeZoneNamed {
		cmd += " --time-zone " + o.TimeZone
	}
	return cmd
}

func restartCommand(o Options) string {
	cmd := "omniglass lab run"
	if !o.Scale() {
		// The empty install's lab names its scenario, or a bare run would start
		// the default world on its volumes.
		if o.Scenario != "" && o.Scenario != DefaultScenario {
			cmd += " --scenario " + o.Scenario
		}
		return cmd + publicRestart(o)
	}
	if o.Learner {
		if o.Scenario != DefaultScenario {
			cmd += " --scenario " + o.Scenario
		}
		if o.Scene != "" && o.Scene != SceneFor(o.Scenario) {
			cmd += " --scene " + o.Scene
		}
		if o.Project != "" && o.Project != DefaultProject {
			cmd += " --project " + o.Project
		}
		return cmd + publicRestart(o)
	}
	cmd += " --scenario " + o.Scenario + " --systems " + strconv.Itoa(o.Systems)
	if o.Cadence != "" && o.Cadence != CadenceLab {
		cmd += " --cadence " + o.Cadence
	}
	if o.Project != "" && o.Project != ScaleProject {
		cmd += " --project " + o.Project
	}
	if o.Scene != "" {
		cmd += " --scene " + o.Scene
	}
	if o.Public {
		return cmd + publicRestart(o)
	}
	if !o.Ephemeral {
		cmd += " --keep"
	}
	return cmd
}

// publicRestart is what a public lab's restart adds (#3577): --public, so it
// comes back locked down to guest sign-in, and --keep, so it comes back on its
// data rather than starting over. A public lab brought back without --public
// would sign its owner in again.
func publicRestart(o Options) string {
	if !o.Public {
		return ""
	}
	return " --public --keep"
}

// assistantEnvPrefix is the prefix of the environment settings that point
// omnibot at a live model.
const assistantEnvPrefix = settings.EnvPrefix + "ASSISTANT__"

// isAssistantEnv reports whether a variable is an assistant setting, in any
// case: the settings layer reads the namespace and key case-insensitively.
func isAssistantEnv(name string) bool {
	return strings.HasPrefix(strings.ToUpper(name), assistantEnvPrefix)
}

// checkPublic refuses what a public lab (#3226) must not run: omnibot on a
// live model (a model's key, or an assistant setting that names one), and
// single sign-on through the script's identity provider, whose demo person
// signs in with a password of its own.
func checkPublic(o Options) error {
	if !o.Public {
		if o.PublicKeep {
			return fmt.Errorf("a kept public lab is a public one: --keep keeps a public lab's data only with --public")
		}
		return nil
	}
	if o.PublicKeep && o.Ephemeral {
		return fmt.Errorf("--keep and --ephemeral contradict each other: a kept public lab keeps its data when it stops, a throwaway one removes it")
	}
	if o.OmnibotKey != "" {
		return fmt.Errorf("--public plays omnibot's recording, never a live model: drop --omnibot-key-env")
	}
	for _, e := range o.ServerEnv {
		if name, _, _ := strings.Cut(e, "="); isAssistantEnv(name) {
			return fmt.Errorf("--public plays omnibot's recording, never a live model: %s would point it at one", name)
		}
	}
	if o.SSO {
		return fmt.Errorf("--public signs visitors in as the guest alone: drop --sso, whose demo person signs in too")
	}
	return nil
}

// PublicServerEnv is what a public lab's server takes from the shell (#3226):
// every setting and secret variable but the assistant settings, which would
// run omnibot on a live model, and the names of those it dropped, so the lab
// can say so. Omnibot plays its recording on a public lab whatever the shell
// or its .env.local holds.
func PublicServerEnv(env []string) (kept, dropped []string) {
	for _, e := range env {
		name, _, _ := strings.Cut(e, "=")
		if isAssistantEnv(name) {
			dropped = append(dropped, name)
			continue
		}
		kept = append(kept, e)
	}
	return kept, dropped
}
