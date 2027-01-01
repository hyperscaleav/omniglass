package cli

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/assistant/provider"
	"github.com/hyperscaleav/omniglass/internal/bus"
	"github.com/hyperscaleav/omniglass/internal/busca"
	"github.com/hyperscaleav/omniglass/internal/capacity"
	"github.com/hyperscaleav/omniglass/internal/clientaddr"
	"github.com/hyperscaleav/omniglass/internal/clock"
	"github.com/hyperscaleav/omniglass/internal/closedloop"
	"github.com/hyperscaleav/omniglass/internal/config"
	"github.com/hyperscaleav/omniglass/internal/egress"
	"github.com/hyperscaleav/omniglass/internal/heartbeat"
	labpkg "github.com/hyperscaleav/omniglass/internal/lab"
	"github.com/hyperscaleav/omniglass/internal/migrate"
	"github.com/hyperscaleav/omniglass/internal/notifier"
	"github.com/hyperscaleav/omniglass/internal/outpost"
	"github.com/hyperscaleav/omniglass/internal/platformmetric"
	"github.com/hyperscaleav/omniglass/internal/secret"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/settings"
	"github.com/hyperscaleav/omniglass/internal/sso"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/sim/simoutpost"
	"github.com/spf13/cobra"
)

func newServerCmd(version string) *cobra.Command {
	var lab bool
	var presentation string
	cmd := &cobra.Command{
		Use:   "server",
		Short: "Run the control-plane server (HTTP API)",
		Long: "Runs the control plane: applies the boot seed, then serves the HTTP " +
			"API on OMNIGLASS_ADDR and hosts the embedded NATS bus outposts connect to on OMNIGLASS_NATS_ADDR. " +
			"Either address may name port 0, which binds whatever free port the kernel hands out; set " +
			"OMNIGLASS_READY_FILE to a path and, once both listeners are bound, the server writes the " +
			"addresses it got there as JSON (addr, nats_addr, and the nats_url it advertises to outposts). " +
			"A file already at that path is cleared first thing at boot, and the server removes its own at a " +
			"graceful shutdown (SIGINT or SIGTERM). A supervisor or a test reads the ports from that file rather " +
			"than picking one and hoping it stays free. The server never changes the schema: run `omniglass " +
			"migrate` first, or it stops and says so. Configured by environment; see the deployment guides.",
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := checkServerPresentation(lab, presentation); err != nil {
				return err
			}
			return runServer(cmd.Context(), version, lab, presentation)
		},
	}
	// Lab mode is a setting only `omniglass lab run` passes (#1195), so it is
	// hidden: it takes the lab's marked database, refuses one that holds data
	// with no mark, and reports lab on /auth/status for the console's banner.
	cmd.Flags().BoolVar(&lab, "lab", false, "run as an omniglass lab (set by omniglass lab run)")
	_ = cmd.Flags().MarkHidden("lab")
	cmd.Flags().StringVar(&presentation, "presentation", "", "a lab's console rendering: lab or showcase (set by omniglass lab run --presentation)")
	_ = cmd.Flags().MarkHidden("presentation")
	return cmd
}

// checkServerPresentation holds the server to what a showcase is: a lab
// rendered without its lab-only surfaces (#3225). A real server has no
// presentation to take.
func checkServerPresentation(lab bool, presentation string) error {
	if err := labpkg.CheckPresentation(presentation); err != nil {
		return err
	}
	if presentation != "" && !lab {
		return fmt.Errorf("--presentation renders a lab's console: it needs --lab")
	}
	return nil
}

// labStater reads the lab mark; *storage.PG is one.
type labStater interface {
	LabState(context.Context) (storage.LabState, error)
}

// labBootGate is the boot check against the lab mark (#1195): a lab and a
// real server refuse each other's database, each saying why.
func labBootGate(ctx context.Context, gw labStater, lab bool) error {
	st, err := gw.LabState(ctx)
	if err != nil {
		return err
	}
	return storage.CheckLabMark(lab, st.Marked, st.HoldsData)
}

// identityRecorder is the gateway's server identity write.
type identityRecorder interface {
	RecordServerIdentity(ctx context.Context, componentID, version string, startedAt time.Time) error
}

// bootServerIdentity writes the build this server runs and the instant it
// started on its platform component (#1644), what the Platform health page
// reads its header from. A failure is logged, not fatal: the identity is a
// reading, never a reason to refuse to serve.
func bootServerIdentity(ctx context.Context, gw identityRecorder, log *slog.Logger, componentID, version string, startedAt time.Time) {
	if err := gw.RecordServerIdentity(ctx, componentID, version, startedAt); err != nil {
		log.Warn("server identity not recorded", "component", componentID, "err", err)
	}
}

// loadSettings reads and checks the settings file and environment layers,
// reporting the bad values of both together.
func loadSettings(path string, environ []string) (file, env settings.Doc, err error) {
	file, fileErr := settings.LoadFile(path)
	if fileErr != nil {
		fileErr = fmt.Errorf("server: load settings file:\n%w", fileErr)
	}
	env, envErr := settings.LoadEnv(environ)
	if envErr != nil {
		envErr = fmt.Errorf("server: load settings env:\n%w", envErr)
	}
	return file, env, errors.Join(fileErr, envErr)
}

// checkSettingsNames refuses a settings file that names a role or tool the
// install does not have, every one at once, as the console refuses it on a
// save (#4200). Roles are rows, so it runs once the boot seed has written the
// shipped ones; the environment cannot set these maps.
func checkSettingsNames(ctx context.Context, gw storage.Gateway, path string, file settings.Doc) error {
	if len(file["agent"]) == 0 {
		return nil // nothing to check, so no route table to build
	}
	bad, err := api.AgentOverrideProblems(ctx, gw, file["agent"])
	if err != nil {
		return fmt.Errorf("server: check settings file: %w", err)
	}
	if len(bad) == 0 {
		return nil
	}
	line := settings.FileLines(path)
	said := make([]error, len(bad))
	for i, p := range bad {
		at := ""
		if n := line("agent", p.Key, p.Name); n > 0 {
			at = fmt.Sprintf("line %d: ", n)
		}
		said[i] = fmt.Errorf("%s: agent.%s: %s%s", path, p.Key, at, p.Say)
	}
	return fmt.Errorf("server: load settings file:\n%w", errors.Join(said...))
}

// runServer boots the control plane: check the schema, open the Storage
// Gateway, serve the HTTP API, and shut down gracefully on SIGINT/SIGTERM.
func runServer(ctx context.Context, version string, lab bool, presentation string) error {
	c := cfg()
	log := serverLogger(os.Stdout)

	if err := clearReadyFile(c.ReadyFile); err != nil {
		return err
	}
	// Settings engine: the operator file and environment layers are captured
	// once at boot, the declared defaults are reflected from the type, and the
	// platform DB override is read live per call. The gateway builds the
	// resolver (it IS the override reader) and the API is handed the same
	// one, so the labels the gateway renders and the settings the console
	// reads cannot come from two documents. The file and env are loaded
	// BEFORE the gateway because the gateway captures them, and before the
	// database is touched, so a bad value stops the server at once (#4193).
	settingsFile, settingsEnv, err := loadSettings(c.SettingsFile, config.Environ(settings.EnvPrefix))
	if err != nil {
		return err
	}
	if err := migrate.Check(c.DSN); err != nil {
		return err
	}

	kek, source, err := secret.LoadKEK(config.Get, c.DataDir, func(msg string) { log.Warn(msg) })
	if err != nil {
		return err
	}
	log.Info("encryption key loaded", "source", source)

	envSecrets, err := secret.ParseEnv(config.Environ(secret.EnvPrefix))
	if err != nil {
		return fmt.Errorf("server: load env secrets: %w", err)
	}

	// The server's measure of itself (#1627): its slow-query tracer is
	// installed on the pool the gateway opens, so it is built first.
	self := newServerMetrics(log, time.Now)
	gw, err := storage.NewPG(ctx, c.DSN,
		storage.WithSecretProvider(secret.NewStaticProvider(kek)),
		storage.WithSettingsFile(settingsFile),
		storage.WithSettingsEnv(settingsEnv),
		storage.WithQueryTracer(self.tracer))
	if err != nil {
		return err
	}
	defer gw.Close()

	if err := labBootGate(ctx, gw, lab); err != nil {
		return err
	}
	if lab {
		log.Info("running as an omniglass lab: disposable data, well-known login")
	}

	if err := seed.Run(ctx, gw); err != nil {
		return err
	}
	log.Info("boot seed applied")
	if err := checkSettingsNames(ctx, gw, c.SettingsFile, settingsFile); err != nil {
		return err
	}
	// Env-backed platform secrets (#2223) are checked against the seeded
	// type catalog, so they install after the seed; their JSON was judged
	// before the gateway opened. Memory only: nothing is sealed or written.
	if err := gw.InstallEnvSecrets(ctx, envSecrets); err != nil {
		return fmt.Errorf("server: load env secrets: %w", err)
	}
	if len(envSecrets) > 0 {
		names := make([]string, len(envSecrets))
		for i, e := range envSecrets {
			names[i] = e.Name
		}
		log.Info("env secrets declared", "names", names)
	}
	auditWriterRuling(ctx, log, gw)
	self.applySlowQuery(ctx, gw)

	// The server's own platform component, named by its identity, carries
	// its request, query and pool figures and its retention pass's; a restart
	// finds the one it had. It is ensured before the bus starts, so the pass
	// the bus runs at boot already reports (#1671).
	serverComponentID := serverComponent(ctx, gw, c.ServerName, log)
	if serverComponentID != "" {
		bootServerIdentity(ctx, gw, log, serverComponentID, version, time.Now())
	}

	// The embedded NATS server carries the outpost-server protocol (worklist,
	// heartbeat and the telemetry request path). It is hosted in-process and
	// shut down with the server.
	warnIgnoredIngestPartitions(c, log)
	notif := notifier.New(gw, egress.Options{})
	ca, err := gw.EnsureBusCA(ctx)
	if err != nil {
		return err
	}
	busSrv, err := startBus(c, gw, ca, serverComponentID, self.rec, log, version, notif)
	if err != nil {
		return err
	}
	defer busSrv.Shutdown()
	log.Info("embedded nats-server listening", "addr", busSrv.Addr().String())
	// Unset, the advertised URL is the bus's own bound address, so a bus
	// asked for port 0 tells outposts the port it got.
	natsURL := c.NatsURL
	if natsURL == "" {
		natsURL = busSrv.LocalURL()
	}

	trust, err := clientaddr.Parse(c.TrustedProxies)
	if err != nil {
		return fmt.Errorf("server: %w", err)
	}
	log.Info("trusted proxies", "networks", trust.String())
	loop, err := closedloop.ParseSettings(closedloop.RawSettings{
		Bracket: c.ClosedLoopBracket, Heartbeat: c.ClosedLoopHeartbeat, ProbeEvery: c.ClosedLoopProbeEvery,
	}, outpost.DefaultHeartbeat)
	if err != nil {
		return fmt.Errorf("server: %w", err)
	}

	// Bind before serving, so the address the listener got (the kernel's
	// pick, for port 0) is known and can be reported.
	ln, err := net.Listen("tcp", c.Addr)
	if err != nil {
		return err
	}
	// The closed loop over each outpost with a connected simulator (#1647,
	// ADR-1647): a bracket a minute (a lab's faster), read as a sliding
	// window on the Platform health page.
	ring := closedloop.NewRing(api.NewSimLoopSource(busSrv, gw, loop.Cadence), time.Now, closedloop.RingSpan, loop.Every)
	apiOpts := []api.Option{api.WithClosedLoopRing(ring), api.WithVersion(version), api.WithSecureCookies(c.SecureCookies), api.WithTrustedProxies(trust), api.WithNatsURL(natsURL), api.WithBusCA(busSrv.CACert()), api.WithSettingsService(gw.Settings()), api.WithTelemetryPublisher(busSrv), api.WithSimHub(busSrv), api.WithOutpostRunner(busSrv), api.WithLab(lab), api.WithPresentation(presentation), api.WithRequestRecorder(self.rec)}
	// The deployment the capacity model sizes (#3281): what this server runs
	// with, so the forecast reads the pool and the workers it has.
	capDep := capacity.DefaultDeployment()
	capDep.IngestSlots = busSrv.IngestSlots()
	capDep.DatabasePoolMax = gw.PoolSize()
	capDep.EvaluatorConcurrency = storage.PipelineWorkers
	capDep.OutboxWorkers = notifier.Workers
	apiOpts = append(apiOpts, api.WithCapacityDeployment(capDep))
	if lab {
		// The lab calendar the simulators act out (#2770): the world files the
		// lab's seed wrote into the data volume this server shares.
		// The simulators' clock comes with it, so a meeting started by hand
		// (#4301) starts at their now.
		clockOffset, err := simoutpost.LoadClockOffset(config.Get(simoutpost.ClockOffsetEnv))
		if err != nil {
			return err
		}
		apiOpts = append(apiOpts, api.WithLabCalendar(api.WorldDirCalendar(filepath.Join(c.DataDir, filepath.Base(labpkg.WorldDir)))), api.WithLabClockOffset(clockOffset))
	}
	// A recorded model, when one is named, is the omnibot a run plays
	// (#2121); a live provider is its own slice.
	if c.OmnibotReplay != "" {
		r, err := provider.LoadReplay(c.OmnibotReplay)
		if err != nil {
			return fmt.Errorf("server: OMNIGLASS_OMNIBOT_REPLAY: %w", err)
		}
		apiOpts = append(apiOpts, api.WithOmnibotModel(r.Positioned()))
		log.Info("omnibot plays a recording", "path", c.OmnibotReplay)
	}
	// The open streams end with their position when the server shuts down,
	// rather than holding Shutdown until its grace runs out (#2731).
	streams := api.NewStreamShutdown()
	apiOpts = append(apiOpts, api.WithStreamShutdown(streams))
	srv := &http.Server{
		Handler:           api.NewHandler(gw, apiOpts...),
		ReadHeaderTimeout: 5 * time.Second,
	}
	srv.RegisterOnShutdown(streams.Close)
	log.Info("http api listening", "addr", ln.Addr().String())

	// Catch the stop signals before reporting ready: a supervisor that stops
	// the server the moment the ready file lands gets a graceful shutdown.
	// The stop is the boot's context ending or one of them; the handler is
	// released on return, so a process that outlives the server (a test)
	// keeps its own signal handling.
	stopCtx, releaseSignals := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer releaseSignals()

	removeReady, err := writeReadyFile(c.ReadyFile, readyReport{
		Addr: ln.Addr().String(), NatsAddr: busSrv.Addr().String(), NatsURL: natsURL,
	})
	if err != nil {
		_ = ln.Close()
		return err
	}
	defer removeReady()

	// The notification tick (#618, ADR-0618): delivers what the alarm
	// transitions queued, until shutdown cancels it (a send in flight rolls
	// back and stays queued for the next boot or replica).
	notifyCtx, stopNotify := context.WithCancel(ctx)
	defer stopNotify()
	go notif.Run(notifyCtx)
	// The server's self-report, once a collection report window, until
	// shutdown cancels it. A server with no component writes nothing, and
	// still re-reads its slow-query setting each window.
	go self.reporter(gw, serverComponentID, c.DataDir, log, busSrv.Sampler(), queueSampler(gw, busSrv, notif),
		platformmetric.SeriesBytesSampler(gw)).Run(notifyCtx)
	go ring.Run(notifyCtx, api.SimLoopOutposts(busSrv, time.Now))

	errc := make(chan error, 1)
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errc <- err
		}
	}()

	select {
	case err := <-errc:
		return err
	case <-stopCtx.Done():
		log.Info("shutting down")
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return srv.Shutdown(sctx)
	}
}

// serverComponenter ensures the platform component a server reports on.
type serverComponenter interface {
	EnsureServerComponent(ctx context.Context, identity string) (string, error)
}

// serverComponent is the platform component the server booting under
// identity reports on. A failed ensure is a warning, never a refused boot:
// the server serves and prunes as before and lands no platform figure until a
// boot whose ensure succeeds (#1671).
func serverComponent(ctx context.Context, gw serverComponenter, identity string, log *slog.Logger) string {
	id, err := gw.EnsureServerComponent(ctx, identity)
	if err != nil {
		log.Warn("server platform component not ensured; the server reports no platform metrics",
			"server", identity, "error", err.Error())
		return ""
	}
	log.Info("server platform component", "server", identity, "component", id)
	return id
}

// startBus parses the configured NATS listen address and starts the embedded
// server, its retention pass reporting on componentID (empty, it reports
// nothing) and its pipeline figures recorded on rec. A "host:" or bare port
// resolves through net.SplitHostPort; a parse failure is a config error
// surfaced at boot.
func startBus(c config.Config, gw *storage.PG, ca *busca.CA, componentID string, rec *platformmetric.Recorder, log *slog.Logger, version string, notif *notifier.Notifier) (*bus.Server, error) {
	host, portStr, err := net.SplitHostPort(c.NatsAddr)
	if err != nil {
		return nil, err
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		return nil, err
	}
	cluster, err := busClusterFromConfig(c)
	if err != nil {
		return nil, err
	}
	// The server's name is the bus node's name only in a cluster, where a
	// restarted node must rejoin as the same peer; a single node lets NATS pick
	// one, so a name NATS refuses (one with a space) does not stop it (#3267).
	nodeName := ""
	if cluster.Clustered() {
		nodeName = c.ServerName
	}
	// The worklist pool and the landing pool are held under the database
	// pool, keeping one connection spare (#1577, #3302).
	return bus.New(bus.Config{
		Host: host, Port: port, StoreDir: c.NatsStoreDir, CA: ca,
		Release: version, DBPoolSize: gw.PoolSize(), PlatformComponentID: componentID, Metrics: rec,
		NodeName: nodeName, Cluster: cluster, ClientAdvertise: c.BusClientAdvertise,
		ClockJobs: clockJobs(gw, log, c.ServerName, version, c.DataDir, notif),
	}, gw)
}

// tickMaxAge is how long a shared tick may go without finishing a pass before
// the heartbeat's liveness gate reads it as stalled: far past the calc tick's
// one second and the notification tick's two, and several times a pass's own
// deadline (a notifier pass may run its full 60 s).
const tickMaxAge = 3 * time.Minute

// writeProber is a database that can prove it accepts writes.
type writeProber interface {
	ProbeWrite(ctx context.Context) error
}

// databaseWriteProbe is the liveness gate's database probe: a write the
// database must be a writable primary to accept, depending on no row and no
// server component, so a boot that warned and went on without one still
// passes a healthy database (#3268).
func databaseWriteProbe(db writeProber) heartbeat.Probe {
	return heartbeat.Probe{Name: "database write", Check: db.ProbeWrite}
}

// clockJobs is the periodic jobs outside the bus that run on one server at a
// time, on the clock the bus holds (ADR-0419, #3268).
func clockJobs(gw *storage.PG, log *slog.Logger, serverName, version, dataDir string, notif *notifier.Notifier) func(*bus.Server) []clock.Job {
	return func(b *bus.Server) []clock.Job {
		started := time.Now()
		// The heartbeat (#1986): off until the heartbeat settings name a
		// target, then one signed request per deployment every interval,
		// through the egress contract, from the server holding its lease and
		// only while this server can write its database, reach its bus and
		// see the shared ticks advance.
		hb := heartbeat.New(gw, egress.Options{}, serverName, version).WithLiveness(heartbeat.Liveness(
			databaseWriteProbe(gw),
			heartbeat.Probe{Name: "bus round trip", Check: b.BusRoundTrip},
			heartbeat.TickProbe("calc tick", b.CalcLastPass, started, tickMaxAge, time.Now),
			heartbeat.TickProbe("notification tick", notif.LastPass, started, tickMaxAge, time.Now),
		))
		return []clock.Job{
			// The single sign-on re-check (#2362, ADR-2361 point 9): idle
			// until the sso settings name an issuer, then every
			// recheck_minutes each link's refresh token is redeemed and a
			// refusal revokes what came through it.
			sso.NewSweeper(gw, egress.Options{}, log).Job(),
			hb.Job(),
			// The server's own collection (#3513): the outpost engine, run
			// under the server token (no outpost row), on the one server holding the lease.
			serverCollectionJob(gw, b, version, dataDir, log),
		}
	}
}

// warnIgnoredIngestPartitions says, on every boot it is set, that
// OMNIGLASS_INGEST_PARTITIONS does nothing (#3302). It sized the ingest lanes,
// which are gone: a server now lands as many batches at once as its database
// pool holds less one connection, so the pool (pool_max_conns in the DSN) is
// the knob. A value is not parsed, so one that once failed the boot is ignored
// too.
func warnIgnoredIngestPartitions(c config.Config, log *slog.Logger) {
	v := strings.TrimSpace(c.IngestPartitions)
	if v == "" {
		return
	}
	log.Warn(fmt.Sprintf("OMNIGLASS_INGEST_PARTITIONS=%s is deprecated and ignored: the server lands as many batches at once as its database pool holds less one connection; size the pool with pool_max_conns in the DSN and remove the variable", v))
}

// busClusterFromConfig reads the bus cluster settings (#3267): the route
// listen address split to host and port, and the comma-separated routes. Each
// parse failure names its variable. It judges only the shape; the bus refuses
// an inconsistent set (a cluster with no secret) when it starts.
func busClusterFromConfig(c config.Config) (bus.ClusterConfig, error) {
	cc := bus.ClusterConfig{
		Name:      strings.TrimSpace(c.BusClusterName),
		Advertise: strings.TrimSpace(c.BusClusterAdvertise),
		Secret:    c.BusClusterSecret,
	}
	for _, r := range strings.Split(c.BusRoutes, ",") {
		if r = strings.TrimSpace(r); r != "" {
			cc.Routes = append(cc.Routes, r)
		}
	}
	if addr := strings.TrimSpace(c.BusClusterAddr); addr != "" {
		host, portStr, err := net.SplitHostPort(addr)
		if err != nil {
			return bus.ClusterConfig{}, fmt.Errorf("OMNIGLASS_BUS_CLUSTER_ADDR %q: want host:port", addr)
		}
		port, err := strconv.Atoi(portStr)
		if err != nil || port < 1 || port > 65535 {
			return bus.ClusterConfig{}, fmt.Errorf("OMNIGLASS_BUS_CLUSTER_ADDR %q: port must be 1 to 65535", addr)
		}
		cc.Host, cc.Port = host, port
	}
	if !cc.Clustered() {
		var set []string
		if len(cc.Routes) > 0 {
			set = append(set, "OMNIGLASS_BUS_ROUTES")
		}
		if cc.Secret != "" {
			set = append(set, "OMNIGLASS_BUS_CLUSTER_SECRET")
		}
		if cc.Advertise != "" {
			set = append(set, "OMNIGLASS_BUS_CLUSTER_ADVERTISE")
		}
		if len(set) > 0 {
			return bus.ClusterConfig{}, fmt.Errorf("OMNIGLASS_BUS_CLUSTER_ADDR is empty but %s set: without it this server would boot as its own bus beside the others; set the route listen address (host:port) or unset them", strings.Join(set, ", "))
		}
	}
	return cc, nil
}

// auditWriterRuling holds, once at boot, what was stored before the
// one-writer ruling to it (ADR-1100). It re-judges every event rule series a
// retirement took rows from, so a firing a retired row raised clears, and
// flags every stored declaration the ruling now refuses (a driver spec or a
// derived task emitting a key the outpost lane may not carry, a contract line on
// a reserved key, an event rule's event or a command type's target its writer
// may not write). Each declaration is already inert where it would act; the
// warning names it so an operator can mend it. A failure is logged, never
// fatal.
func auditWriterRuling(ctx context.Context, log *slog.Logger, gw *storage.PG) {
	if n, err := gw.HealRetiredSeries(ctx); err != nil {
		log.Warn("retired series heal failed", "error", err.Error())
	} else if n > 0 {
		log.Info("re-judged the event rule series a retirement touched", "series", n)
	}
	if n, err := gw.HealRekeyedHealth(ctx); err != nil {
		log.Warn("re-keyed health heal failed", "error", err.Error())
	} else if n > 0 {
		log.Info("recomputed the health of the components a re-key closed an alarm on", "components", n)
	}
	if n, err := gw.HealNestedSystemHealth(ctx); err != nil {
		log.Warn("inner system location health heal failed", "error", err.Error())
	} else if n > 0 {
		log.Info("put right the health of the locations that counted an inner system twice", "locations", n)
	}
	vs, err := gw.WriterRulingViolations(ctx)
	if err != nil {
		log.Warn("writer ruling audit failed", "error", err.Error())
		return
	}
	for _, v := range vs {
		log.Warn("a stored declaration names a key its writer class refuses; it is held inert",
			"where", v.Where, "key", v.Key, "writer_class", string(v.Class))
	}
	evs, err := gw.StoredEndpointTargetViolations(ctx)
	if err != nil {
		log.Warn("endpoint target audit failed", "error", err.Error())
		return
	}
	for _, v := range evs {
		log.Warn("a stored endpoint has no target its outpost can dial, so its reachability never reads; edit its params",
			"endpoint", v.Endpoint, "transport", v.Transport, "fix", v.Problem)
	}
	named, err := gw.StoredEndpointSecretsByName(ctx)
	if err != nil {
		log.Warn("endpoint secret audit failed", "error", err.Error())
		return
	}
	if len(named) > 0 {
		log.Warn("stored endpoints hold only the name of their secret, so they are not sent it; pick each secret again",
			"inputs", len(named), "first", firstNamedSecrets(named))
	}
}

// namedSecretsShown is how many of them the start-up warning names.
const namedSecretsShown = 5

// firstNamedSecrets writes the first few endpoint inputs that hold a secret by
// name, so one warning covers them all however many there are.
func firstNamedSecrets(named []storage.EndpointSecretByName) string {
	var out []string
	for _, s := range named[:min(len(named), namedSecretsShown)] {
		out = append(out, fmt.Sprintf("%s %s=%s", s.Endpoint, s.Input, s.Name))
	}
	if more := len(named) - len(out); more > 0 {
		out = append(out, fmt.Sprintf("and %d more", more))
	}
	return strings.Join(out, ", ")
}
