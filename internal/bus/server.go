package bus

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"log/slog"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hyperscaleav/omniglass/internal/busca"
	"github.com/hyperscaleav/omniglass/internal/capacity"
	"github.com/hyperscaleav/omniglass/internal/clock"
	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/delivery"
	"github.com/hyperscaleav/omniglass/internal/platformmetric"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
	ogv1 "github.com/hyperscaleav/omniglass/proto/og/v1"
	"github.com/hyperscaleav/omniglass/sim/impair"
	"github.com/hyperscaleav/omniglass/sim/simhub"
	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"google.golang.org/protobuf/proto"
)

// Config configures the embedded NATS server. Port 0 (or -1) binds an
// ephemeral port, as port 0 does for net.Listen; Addr reports the one the
// kernel handed out. (nats-server alone reads 0 as its default 4222, the one
// port every other bus on the host wants.) StoreDir holds the JetStream
// state, which the bus keeps only for an earlier release's telemetry stream
// to drain (#3302): a store without it runs no JetStream. Empty holds nothing.
type Config struct {
	Host     string
	Port     int
	StoreDir string
	// CA signs the bus's certificate (#1250). Every server of one install is
	// given the same one. Nil makes one for this Server alone: there is no
	// bus without TLS.
	CA *busca.CA
	// Release is the release this server runs. An outpost on another gets no
	// worklist, commands or runs (#3403). Empty checks nothing.
	Release string
	// MaxPayload is the largest message the server accepts, in bytes; zero
	// means DefaultMaxPayload.
	MaxPayload int32
	// WorklistWorkers is how many worklist pulls the server builds at once
	// (#1577); zero means DefaultWorklistWorkers. It is held under DBPoolSize
	// less one, so a pull never takes the whole pool.
	WorklistWorkers int
	// DBPoolSize is the database pool's size: the cap on WorklistWorkers, and
	// the size of the landing pool, which is the pool less one connection, at
	// most DefaultIngestSlots (#3302); zero means no cap on the workers and
	// DefaultIngestSlots landings.
	DBPoolSize int
	// Metrics is the process's platform metric recorder (#1627), which the
	// pipeline records into (#1628); nil means a recorder of the Server's own,
	// which nothing reports.
	Metrics *platformmetric.Recorder
	// PlatformComponentID is the server's own component in the platform
	// system, where its retention figures land (#1629); empty writes none.
	PlatformComponentID string
	// NodeName is the bus node's stable, unique name, so a restarted node
	// rejoins the cluster as the same peer (#3267); required when
	// Cluster is set, and empty on a single node lets NATS pick one.
	NodeName string
	// Cluster is how the node joins the other servers' bus nodes; zero means
	// a single node (#3267).
	Cluster ClusterConfig
	// ClientAdvertise is the client address this node gossips to clients, so
	// an outpost that connected through one node can reconnect to another;
	// empty advertises the bound address, and NoClientAdvertise none, for
	// outposts that reach the bus only through one load-balanced address
	// (#3267).
	ClientAdvertise string
	// ClockJobs, when set, is called once with the server as its clock is
	// set up, and returns the jobs other packages run on the clock beside the
	// bus's own (the single sign-on re-check, the outbound heartbeat). They
	// are registered before the clock starts, so each runs on one server at
	// a time.
	ClockJobs func(*Server) []clock.Job
}

// Server is the embedded NATS server plus the server-side control-plane handlers.
type Server struct {
	// evaluateSeen is the failed rule evaluation totals the last sweep tick reported (#3341).
	evaluateSeen struct {
		sync.Mutex
		evaluated, marked int64
	}
	wake          *wakeHub
	ns            *server.Server
	nc            *nats.Conn
	store         Store
	subs          []*nats.Subscription
	push          *delivery.Publisher // the push lane's ledger, one boot per server process (#1696)
	streamEpoch   string              // OG_TELEMETRY's creation time, keying a batch with no id (batchID)
	ca            *busca.CA           // signs this member's certificate (#1250)
	internalToken string
	// serverSecret is the password the server's own collection engine logs in
	// with (#3513), made at boot and held only here: nothing stores it and
	// nothing logs it.
	serverSecret  string
	sims          *simhub.Registry   // the simulators beside this server's outposts
	stopSweep     chan struct{}      // ends the settlement sweep
	stopReconcile context.CancelFunc // ends the rule reconcile loop
	// stopEndedLogins ends the check of open connections (certificates.go).
	stopEndedLogins func()
	stopInstanceEnd context.CancelFunc        // ends the table row expiry sweep (#2887)
	calcLastPass    atomic.Int64              // unix nanoseconds of the calc tick's last finished pass, zero before the first
	stopCalc        context.CancelFunc        // ends the calc tick
	stopPeerSweep   context.CancelFunc        // ends the peer sweep age timer (#1986)
	sweepClock      *sweepClock               // when the event rule sweep last completed (#1986)
	clock           *clock.Clock              // runs the singleton jobs, one server at a time (ADR-0419)
	extraJobs       func(*Server) []clock.Job // jobs other packages put on the clock (Config.ClockJobs)
	orphans         *orphanTally              // the outpost lane's orphaned batches, warned and counted (#1200)
	unmatchedWarn   unmatchedWarner           // a service's unmatched records, warned once per window (#1282)
	catalog         catalogCache              // the ingest sample catalog, kept until a catalog changes (#1279)
	stopOrphanFlush context.CancelFunc        // ends the orphan count's flush
	lanesMu         sync.Mutex                // guards lanes
	lanes           []*ingestLane             // the legacy drain's durable while it runs (#3300)
	stopLaneLog     context.CancelFunc        // ends the landing pool tally's log line
	sweepStop       sync.Once
	sweepDone       sync.WaitGroup
	worklistSizes   worklistSizes              // each outpost's latest worklist reply size, warned near the limit (#1579)
	worklistCounts  worklistCounts             // how worklist pulls ended (#1577)
	worklistWorkers int                        // how many pulls the pool builds at once (#1577)
	worklistQueue   chan worklistPull          // pulls waiting for a worker
	worklistCtx     context.Context            // the pool's life; a pull's build runs under it
	stopWorklist    context.CancelFunc         // ends the pool and cancels builds in flight
	worklistDone    sync.WaitGroup             // the pool's workers
	ownStoreDir     string                     // non-empty when the Server created (and must clean) it
	metrics         pipelineMetrics            // the pipeline's platform metrics (#1628)
	flow            delivery.Flow              // the server hop's delivery, per window (#1659)
	jetStream       bool                       // whether the member runs JetStream: only to drain an earlier release's stream (#3302)
	heartbeatFail   failOnce                   // the outposts whose heartbeat write is failing, warned once a run
	release         string                     // the release this server runs
	releaseRefused  failOnce                   // the outposts refused for their release, warned once a run
	landSlots       chan struct{}              // the landing pool: one slot per batch being landed (#3300)
	landWG          sync.WaitGroup             // the landings in flight, waited for at shutdown
	landBusy        laneTally                  // the landing pool's batches and busy time (#3300)
	calcBusy        laneTally                  // the calc tick's passes and the time they took (#3281)
	evals           *platformmetric.EvalLedger // what the evaluation pipeline reports of its work (#3281)
	polls           *platformmetric.Costs      // samples per poll by driver task, per window (#3281)
	busyReplies     atomic.Int64               // requests answered busy because the pool was full
	landMu          sync.Mutex                 // orders landClosed with landWG.Add (#3300)
	landClosed      bool                       // set when the server is told to stop: it takes no more batches, guarded by landMu
	// platformComponentID is the server's own platform component, where the
	// retention pass lands its figures (#1629); empty writes none.
	platformComponentID string
	// phaseModel is the cost model the forecast job closes an evaluation
	// forecast alarm by (#3620); nil reads the table embedded in the binary.
	phaseModel func() *capacity.PhaseModel
}

// New starts an in-process NATS server (core NATS; JetStream only to drain an
// earlier release's stream, #3302) with the per-outpost auth callback, then opens the server's own internal client and subscribes the
// worklist and heartbeat handlers. It returns ready to serve outposts.
func New(cfg Config, store Store) (*Server, error) {
	if cfg.CA == nil {
		ca, err := busca.New(time.Now())
		if err != nil {
			return nil, fmt.Errorf("bus: %w", err)
		}
		cfg.CA = ca
	}
	tok := make([]byte, 32)
	if _, err := rand.Read(tok); err != nil {
		return nil, fmt.Errorf("bus: internal token: %w", err)
	}
	sec := make([]byte, 32)
	if _, err := rand.Read(sec); err != nil {
		return nil, fmt.Errorf("bus: server collection secret: %w", err)
	}
	s := &Server{ca: cfg.CA, release: cfg.Release, store: store, internalToken: hex.EncodeToString(tok), serverSecret: hex.EncodeToString(sec), sims: simhub.New(), orphans: newOrphanTally(orphanWindow),
		worklistWorkers: worklistWorkers(cfg.WorklistWorkers, cfg.DBPoolSize), metrics: pipelineMetrics{cfg.Metrics},
		platformComponentID: cfg.PlatformComponentID, extraJobs: cfg.ClockJobs, sweepClock: newSweepClock(time.Now()), push: delivery.NewPublisher(collection.NewBatchID(), time.Now, pushTurnWait)}
	s.evals, s.polls = platformmetric.NewEvalLedger(platformmetric.DefaultCostTop), platformmetric.NewCosts(platformmetric.DefaultCostTop)
	if s.metrics.rec == nil {
		s.metrics.rec = platformmetric.NewRecorder(time.Now)
	}
	s.push.Observe(s.metrics.pushTurn)
	s.landSlots = make(chan struct{}, ingestSlots(cfg.DBPoolSize))
	slog.Info("ingest landing pool", "facility", "ingest", "slots", cap(s.landSlots), "database_pool", cfg.DBPoolSize)

	storeDir := cfg.StoreDir
	storeHoldsStream := holdsLegacyStream(storeDir)

	port := cfg.Port
	if port == 0 {
		port = server.RANDOM_PORT
	}
	maxPayload := cfg.MaxPayload
	if maxPayload == 0 {
		maxPayload = DefaultMaxPayload
	}
	if err := cfg.Cluster.validate(cfg.NodeName); err != nil {
		s.cleanupStoreDir()
		return nil, fmt.Errorf("bus: %w", err)
	}
	// JetStream runs only to drain the stream an earlier release left in the
	// store, and only on a single member: that stream is in the store of the
	// one member that held it, and carrying it into a cluster is #3273's.
	s.jetStream = jetStreamForced || (storeHoldsStream && !cfg.Cluster.Clustered())
	if storeHoldsStream && cfg.Cluster.Clustered() {
		// Booting on would leave the batches in the stream, stranded and warned
		// about on every boot, so a stream with batches in it refuses the boot:
		// drain it first on a single member, which deletes it.
		if dirs, _ := legacyStreamDirs(storeDir); legacyStreamHoldsMessages(dirs) {
			s.cleanupStoreDir()
			return nil, fmt.Errorf("bus: the store %q holds the %s stream of an earlier release with batches in it, and a clustered member runs no JetStream to drain it: "+
				"boot once as a single member (no cluster port) to drain it first, then cluster (#3273)", storeDir, telemetryStream)
		}
		slog.Warn("the store holds an empty telemetry stream from an earlier release, and a clustered bus member runs no JetStream: the stream stays on disk",
			"facility", "ingest", "stream", telemetryStream, "store", storeDir)
	}
	if s.jetStream && storeDir == "" {
		d, err := os.MkdirTemp("", "omniglass-nats-")
		if err != nil {
			return nil, fmt.Errorf("bus: jetstream store dir: %w", err)
		}
		storeDir = d
		s.ownStoreDir = d
	}
	opts := &server.Options{
		ServerName:      cfg.NodeName,
		ClientAdvertise: clientAdvertise(cfg.ClientAdvertise),
		Host:            cfg.Host,
		MaxPayload:      maxPayload,
		Port:            port,
		JetStream:       s.jetStream,
		StoreDir:        storeDir,
		NoLog:           true,
		NoSigs:          true,
		// TLS comes before any NATS message, so not even the server's
		// greeting is sent in the clear, and a client that speaks plaintext
		// gets no answer (#1250).
		TLS:                        true,
		TLSConfig:                  cfg.CA.ServerTLS(time.Now),
		TLSHandshakeFirst:          true,
		TLSTimeout:                 tlsTimeout.Seconds(),
		CustomClientAuthentication: &outpostAuth{store: store, ca: cfg.CA, internalToken: s.internalToken, serverSecret: s.serverSecret},
	}
	if cfg.Cluster.Clustered() {
		cluster, routes, err := cfg.Cluster.options()
		if err != nil {
			s.cleanupStoreDir()
			return nil, fmt.Errorf("bus: %w", err)
		}
		cluster.NoAdvertise = cfg.ClientAdvertise == NoClientAdvertise
		opts.Cluster, opts.Routes = cluster, routes
	}
	ns, err := server.NewServer(opts)
	if err != nil {
		s.cleanupStoreDir()
		return nil, fmt.Errorf("bus: new server: %w", err)
	}
	s.ns = ns
	// The server logs nothing (NoLog), but a listener it cannot open (a client
	// or cluster port another process holds) is reported to its logger as a
	// fatal error and nowhere else: without it the boot waited out the whole
	// window and said only that the server was not ready (#3372). So the boot
	// keeps that one message and checks for it while it waits.
	fatal := &fatalLog{}
	ns.SetLogger(fatal, false, false)
	ns.Start()
	if err := waitReady(ns, fatal, readyWindow); err != nil {
		s.Shutdown()
		return nil, err
	}
	if err := s.subscribe(); err != nil {
		s.Shutdown()
		return nil, err
	}
	return s, nil
}

// controlPlaneQueue is the queue group the control-plane subscriptions share
// (#3266). On a shared bus every server holds each subscription, and a plain
// one delivers every request to every server. The rule for each subject:
//
//   - a handler that writes to Postgres or replies is a queue subscription, so
//     one server takes each request (the worklist, heartbeat and command pulls,
//     the command status, the sim list's reply);
//   - a handler that only fills this server's in-memory state, which the API on
//     every server reads, is a plain subscription, so every server hears it
//     (the sim list's registry record, the sim hits).
const controlPlaneQueue = "omniglass-server"

// callbackDeadline bounds the store work of one control-plane callback (a
// heartbeat, a command pull or report, a sim list). NATS runs one
// subscription's callbacks serially, so a call stuck on a database cut off at
// the network would hold every later message on that subscription; past the
// bound the call fails as any database error does on its path (#3325).
var callbackDeadline = 10 * time.Second

// authDeadline bounds the store call of one outpost authentication: a stuck
// call would hold a connecting client, so past it the client is refused, as
// on a database error (#3325).
var authDeadline = 5 * time.Second

// tlsTimeout is how long a connecting client has to finish the TLS handshake:
// room for a slow link, and for a fleet that reconnects at once.
const tlsTimeout = 10 * time.Second

// subscribe opens the internal client and wires the two server-side handlers.
func (s *Server) subscribe() error {
	nc, err := nats.Connect(s.LocalURL(), busca.Trust(s.CACert()), nats.Token(s.internalToken), nats.Name("omniglass-server"))
	if err != nil {
		return fmt.Errorf("bus: internal client connect: %w", err)
	}
	s.nc = nc

	// The worklist pull (#1577): the subscription stamps each pull's
	// deadline on arrival and queues it; a bounded pool builds and answers.
	s.startWorklistPool(s.worklistWorkers)
	wl, err := nc.QueueSubscribe(collection.WorklistWildcard, controlPlaneQueue, func(msg *nats.Msg) {
		outpost := collection.OutpostFromSubject(msg.Subject)
		// Confused-deputy guard: the responder answers with the FULL-PERMISSION
		// internal client, and msg.Reply is attacker-controlled, so honor it only
		// when it lands in the requesting outpost's own inbox. Otherwise an outpost could
		// aim the reply at another outpost's subject (heartbeat forge) or, once a
		// stream exists, at $JS.API.*/$SYS.*. The outpost client dials this inbox via
		// nats.CustomInboxPrefix(collection.InboxPrefix(outpost)), so a real reply is
		// InboxPrefix(outpost)+"."+<token>.
		if msg.Reply == "" || !strings.HasPrefix(msg.Reply, collection.InboxPrefix(outpost)+".") {
			return
		}
		now := time.Now()
		s.queueWorklistPull(pullOf(outpost, msg, worklistDeadline(msg.Header, now), s.release))
	})
	if err != nil {
		return fmt.Errorf("bus: subscribe worklist: %w", err)
	}

	hb, err := nc.QueueSubscribe(collection.HeartbeatWildcard, controlPlaneQueue, func(msg *nats.Msg) {
		outpost := collection.OutpostFromSubject(msg.Subject)
		// The subject grant guarantees this outpost published only its own subject,
		// so the extracted name is trusted.
		ctx, cancel := context.WithTimeout(context.Background(), callbackDeadline)
		defer cancel()
		s.recordHeartbeat(ctx, outpost, collection.DecodeHeartbeat(msg.Data))
	})
	if err != nil {
		return fmt.Errorf("bus: subscribe heartbeat: %w", err)
	}

	// The command queue pull (#815): request-reply like the worklist, same
	// reply-inbox confinement, the reply the outpost's rendered pending commands
	// (the pull itself marks them dispatched).
	cq, err := nc.QueueSubscribe(collection.CommandWildcard, controlPlaneQueue, func(msg *nats.Msg) {
		outpost := collection.OutpostFromSubject(msg.Subject)
		if msg.Reply == "" || !strings.HasPrefix(msg.Reply, collection.InboxPrefix(outpost)+".") {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), callbackDeadline)
		defer cancel()
		s.answerCommands(ctx, outpost, msg.Header.Get(collection.ReleaseHeader), msg.Data, msg.Respond)
	})
	if err != nil {
		return fmt.Errorf("bus: subscribe command queue: %w", err)
	}

	// The execution report sink (#3303): a request, answered after the report
	// is recorded, so an outpost whose report was lost sends it again. The
	// subject grant trusts the outpost name, and the store re-checks the
	// placement before stamping.
	cs, err := nc.QueueSubscribe(collection.CommandStatusWildcard, controlPlaneQueue, func(msg *nats.Msg) {
		outpost := collection.OutpostFromSubject(msg.Subject)
		ctx, cancel := context.WithTimeout(context.Background(), callbackDeadline)
		word := s.recordCommandStatus(ctx, outpost, msg.Data)
		cancel()
		// The same confused-deputy guard as the worklist's: the reply is sent
		// by the full-permission client, so it is honored only inside the
		// outpost's own inbox. A report sent with no reply (an outpost from
		// before #3303) is recorded all the same and has no one to tell.
		if msg.Reply == "" || !strings.HasPrefix(msg.Reply, collection.InboxPrefix(outpost)+".") {
			return
		}
		if err := msg.Respond([]byte(word)); err != nil {
			slog.Warn("command report reply could not be sent, the outpost will report it again", "facility", "command", "outpost", outpost, "error", err.Error())
		}
	})
	if err != nil {
		return fmt.Errorf("bus: subscribe command status: %w", err)
	}
	s.subs = append(s.subs, wl, hb, cq, cs)
	if err := s.subscribeCertificates(); err != nil {
		return fmt.Errorf("bus: subscribe certificates: %w", err)
	}
	s.startEndedLogins()

	if err := s.subscribeObserved(); err != nil {
		return err
	}
	if err := s.subscribeSim(); err != nil {
		return err
	}
	s.startSettlementSweep()
	s.startPeerSweepAges()
	s.startInstanceEnd()
	s.startCalcTick()

	// The metric table holds a partition for today and the next three days
	// before anything is ingested (#420, #1527): a sample whose day has none
	// would be retried until one exists, so the boot makes sure, and refuses
	// to start ingest when it cannot, or when the partitions it reads back
	// leave any instant of those days uncovered.
	pctx, pdone := context.WithTimeout(context.Background(), partitionBootTimeout)
	created, err := s.store.EnsureMetricPartitions(pctx)
	pdone()
	if err != nil {
		return fmt.Errorf("bus: metric partitions: %w", err)
	}
	// What it made is told as a log line on the server's platform component
	// too (#1708); a failed write is logged and never refuses the boot.
	tellHousekeeping(context.Background(), s.store, s.platformComponentID, partitionNotes(created), time.Now(), partitionBootTimeout)

	// The telemetry ingest path (#3300): each outpost's batch is a request a
	// server in the queue group lands and answers after the commit. It opens
	// only once the partitions above exist, so no batch is taken that has
	// nowhere to land.
	// An earlier release's telemetry stream is drained and deleted first: left
	// in place it would answer every request on this subject with its own ack
	// ahead of the server's (#3300).
	if err := s.drainLegacyTelemetry(); err != nil {
		return err
	}
	ts, err := s.subscribeTelemetry()
	if err != nil {
		return err
	}
	s.subs = append(s.subs, ts)
	s.startWake()
	if err := s.startClock(); err != nil {
		return err
	}
	s.startOrphanFlush()
	s.startLaneLog()
	return nil
}

// clockLease is the clock's lease duration; zero is the clock's default. A
// test shortens it (export_test.go) to see a lease move quickly.
var clockLease time.Duration

// startClock registers the jobs that run on one server at a time and starts
// the clock that holds their leases in Postgres (ADR-0419).
func (s *Server) startClock() error {
	s.clock = clock.New(clock.Config{Leases: s.store, Holder: clockHolder(), Lease: clockLease})
	for _, start := range []func() error{s.startSampleRetention, s.startReceiptPrune, s.startCheckinAge, s.startHeardAge, s.startRecordPresence, s.startRecordMatch, s.startCommandHealth, s.startRuleReconcile, s.startRelatedLinks, s.startWorklistNudge, s.startDiscovery, s.startCapacityForecast} {
		if err := start(); err != nil {
			return fmt.Errorf("bus: clock: %w", err)
		}
	}
	if s.extraJobs != nil {
		for _, j := range s.extraJobs(s) {
			if err := s.clock.Register(j); err != nil {
				return fmt.Errorf("bus: clock: %w", err)
			}
		}
	}
	if err := s.clock.Start(); err != nil {
		return fmt.Errorf("bus: clock: %w", err)
	}
	return nil
}

// clockHolder names this process among the servers sharing the lease table:
// the host, the process and a random suffix, so a restarted process
// on the same host is a new holder and waits out its predecessor's lease.
func clockHolder() string {
	host, _ := os.Hostname()
	suffix := make([]byte, 4)
	_, _ = rand.Read(suffix)
	return fmt.Sprintf("%s-%d-%s", host, os.Getpid(), hex.EncodeToString(suffix))
}

// relatedLinksJob is the clock's name for the pass that links related events.
const (
	relatedLinksJob     = "related-links"
	relatedLinksEvery   = 5 * time.Second
	relatedLinksTimeout = 30 * time.Second
)

// startRelatedLinks puts the pass that links related events (#4198) on the
// clock, away from the ingest and evaluation paths: a link is only shown, so a
// few seconds late costs nothing.
func (s *Server) startRelatedLinks() error {
	return s.clock.Register(clock.Job{Name: relatedLinksJob, Every: relatedLinksEvery, Run: func(ctx context.Context, _ clock.Fire) time.Duration {
		pass, done := context.WithTimeout(ctx, relatedLinksTimeout)
		defer done()
		if err := s.store.LinkRelated(pass); err != nil && ctx.Err() == nil {
			slog.Warn("related events could not be linked", "facility", "rules", "error", err.Error())
		}
		return 0
	}})
}

// buildWorklistReply maps an outpost's stored worklist to the JSON wire reply.
func (s *Server) buildWorklistReply(ctx context.Context, outpost string) (collection.WorklistReply, error) {
	wl, err := s.store.OutpostWorklist(ctx, outpost)
	if err != nil {
		return collection.WorklistReply{}, err
	}
	reply := collection.WorklistReply{ConfigGeneration: wl.ConfigGeneration, ReportSeconds: wl.ReportSeconds}
	for _, t := range wl.Tasks {
		reply.Tasks = append(reply.Tasks, taskSpecOf(t))
	}
	return reply, nil
}

// CACert is the certificate of the CA a client of this bus is to trust, in PEM.
func (s *Server) CACert() []byte { return s.ca.CertPEM() }

// ClientURL is the URL an outpost dials (tls://host:port).
func (s *Server) ClientURL() string { return s.ns.ClientURL() }

// Addr is the address the bus bound: the port the kernel handed it when it
// was asked for port 0.
func (s *Server) Addr() net.Addr { return s.ns.Addr() }

// ServerCollectionLogin is the login the server's own collection engine uses
// on this bus (#3513): the server token as the user name and a secret made at
// boot as the password. It is no outpost: nothing in the database holds it,
// and the subjects it may use are the ones an outpost named by the server
// token gets, which are the engine's own.
func (s *Server) ServerCollectionLogin() (name, password string) {
	return storage.ServerToken, s.serverSecret
}

// LocalURL is the URL a client on this host dials to reach the bus, the
// default the outpost-claim exchange advertises when no URL is configured.
func (s *Server) LocalURL() string { return localURL(s.Addr()) }

// localURL is the tls:// URL of a bound address, a wildcard host (0.0.0.0,
// ::, or none) read as loopback, since nothing dials a wildcard.
func localURL(a net.Addr) string {
	tcp, ok := a.(*net.TCPAddr)
	if !ok {
		return ""
	}
	ip := tcp.IP
	if ip == nil || ip.IsUnspecified() {
		ip = net.IPv4(127, 0, 0, 1)
	}
	return (&url.URL{Scheme: "tls", Host: net.JoinHostPort(ip.String(), strconv.Itoa(tcp.Port))}).String()
}

// Shutdown drains the internal client and stops the server, then removes an
// owned JetStream store dir. Idempotent enough to defer.
func (s *Server) Shutdown() {
	// Stop the sweep once, and wait for a sweep in flight, before closing
	// what it reads through.
	if s.stopInstanceEnd != nil {
		s.stopInstanceEnd()
	}
	if s.stopEndedLogins != nil {
		s.stopEndedLogins()
	}
	if s.stopCalc != nil {
		s.stopCalc()
	}
	if s.stopPeerSweep != nil {
		s.stopPeerSweep()
	}
	if s.clock != nil {
		s.clock.Stop()
	}
	if s.stopLaneLog != nil {
		s.stopLaneLog()
	}
	if s.stopOrphanFlush != nil {
		s.stopOrphanFlush()
	}
	if s.stopSweep != nil {
		s.sweepStop.Do(func() { close(s.stopSweep) })
		s.sweepDone.Wait()
		// The sweep has stopped for good: release its stamp, so a peer does
		// not alarm on a server that was told to stop (#1986).
		s.releaseRuleSweep()
	}
	if s.wake != nil {
		s.wake.close()
	}
	s.closeLandings()
	for _, sub := range s.subs {
		_ = sub.Unsubscribe()
	}
	// No pull is queued after the unsubscribe; end the pool and the builds
	// in flight before closing the client they answer on.
	if s.stopWorklist != nil {
		s.stopWorklist()
		s.worklistDone.Wait()
	}
	// Stop the telemetry lanes' pull loops, and let the landings in flight
	// finish and reply, before closing the client they run on.
	s.stopLanes()
	s.waitLandings()
	// The lanes have stopped, so no orphan is counted after this: write the
	// last of the counts rather than lose them with the process.
	if s.orphans != nil && s.stopOrphanFlush != nil {
		final, done := context.WithTimeout(context.Background(), orphanFlushTimeout)
		s.flushOrphans(final)
		done()
	}
	if s.nc != nil {
		s.nc.Close()
	}
	if s.ns != nil {
		s.ns.Shutdown()
		s.ns.WaitForShutdown()
	}
	s.cleanupStoreDir()
}

// Abort takes the bus node down as a dying process does: its connections are
// cut where they stand, so a landing in flight can no longer reply, and
// nothing is drained. Shutdown after it only releases what is left. It is the
// tests' crash, for the claim that a server killed between a batch's commit and
// its reply, or before its commit, loses nothing (#3300).
func (s *Server) Abort() {
	s.ns.Shutdown()
	s.ns.WaitForShutdown()
}

func (s *Server) cleanupStoreDir() {
	if s.ownStoreDir != "" {
		_ = os.RemoveAll(s.ownStoreDir)
		s.ownStoreDir = ""
	}
}

// The push path's landing (#3300). The API's push and webhook routes land a
// batch in the request, through the same handler and landing pool an
// outpost's request does, and answer after the commit: a 202 is the word that
// the batch is stored. A landing that fails for a reason a retry may change is
// tried again, up to publishAttempts, publishRetryWait apart (doubling), under
// the batch's one id, so the receipt keeps an attempt that committed but whose
// answer was lost from landing twice; past them the route answers 503.
const (
	publishAttempts  = 3
	publishRetryWait = 100 * time.Millisecond
)

// pushTurnWait bounds a push's wait for its turn on the push ledger (#1696),
// and for a landing slot: a push waits for neither longer than this, and the
// callers behind a stalled landing answer 503 in this time, not in that stall
// times their place in the queue.
const pushTurnWait = 5 * time.Second

// PublishTelemetry lands an already-authorized batch, the API's push lane. It
// satisfies the API's TelemetryPublisher seam, so the HTTP handler never holds a
// NATS connection of its own. The batch lands under the server's own credential
// as the owner the route authorized, which is what makes the consumer's "believe
// the owner on this subject" rule safe: only this call reaches that subject.
//
// It returns only once the batch has committed (#3300): a nil error is the
// transaction's word that the batch is stored, which is what lets the route
// answer 202. A landing that fails, or a pool that stays full, is an error
// after a bounded retry, and the route answers 503. A batch refused for good
// (a malformed owner, a write the gateway refuses) is recorded as refused,
// as it was on the lanes, and is not an error: no retry would land it.
//
// Every batch carries the push lane's ledger (#1696), minted here under the
// server's own boot as an outpost's spool mints its own: a dense seq and each
// kind's running offset, so a batch that was refused reads under its cause.
// Pushes take their turn one at a time, so the seq follows the order they
// committed in, and a push that failed takes its items back off the offsets
// (the pusher was answered 503 and still holds them) while its seq stays
// spent.
func (s *Server) PublishTelemetry(ctx context.Context, b *ogv1.TelemetryBatch) error {
	return s.push.Publish(ctx, delivery.BatchItems(b), func(st delivery.Stamp) error {
		b.Ledger = st.Proto()
		return s.landPush(ctx, b, collection.NewBatchID())
	})
}

// landPush lands one push under id, retrying a failed landing up to
// publishAttempts.
func (s *Server) landPush(ctx context.Context, b *ogv1.TelemetryBatch, id string) error {
	raw, err := proto.Marshal(b)
	if err != nil {
		return fmt.Errorf("bus: marshal telemetry batch: %w", err)
	}
	wait := publishRetryWait
	for attempt := 1; ; attempt++ {
		err := s.landPushOnce(ctx, raw, id, attempt)
		if err == nil {
			return nil
		}
		if attempt == publishAttempts || ctx.Err() != nil {
			return fmt.Errorf("bus: land telemetry: %w", err)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("bus: land telemetry: %w", ctx.Err())
		case <-time.After(wait):
		}
		wait *= 2
	}
}

// landPushOnce is one attempt: a landing slot, the handler, and its word.
func (s *Server) landPushOnce(ctx context.Context, raw []byte, id string, attempt int) error {
	sctx, cancel := context.WithTimeout(ctx, pushTurnWait)
	release, err := s.awaitLandSlot(sctx)
	cancel()
	if err != nil {
		return fmt.Errorf("no landing slot: %w", err)
	}
	defer release()
	start := time.Now()
	defer func() { s.landBusy.observe(time.Since(start)) }()
	var word string
	m := newAckMsg(collection.APITelemetrySubject, raw, nats.Header{jetstream.MsgIDHeader: []string{id}}, uint64(attempt),
		func(w string) error { word = w; return nil })
	s.handleTelemetry(m)
	m.finish()
	if word != collection.AckOK {
		return ErrIngestRetry
	}
	return nil
}

// ErrIngestRetry is a push whose landing failed for a reason a retry may
// change.
var ErrIngestRetry = errors.New("bus: telemetry could not be landed, retry")

// partitionBootTimeout bounds the boot's check of the metric partitions.
const partitionBootTimeout = time.Minute

// receiptPruneEvery is how often the server deletes telemetry receipts past
// ReceiptHorizon; receiptPruneTimeout bounds one pass.
const (
	receiptPruneEvery   = time.Hour
	receiptPruneTimeout = 5 * time.Minute
)

// receiptPruneJob is the clock's name for the telemetry receipt prune.
const receiptPruneJob = "receipt-prune"

// startReceiptPrune puts the telemetry receipt prune (#311) on the clock
// (ADR-0419): the table is kept to its horizon by whichever server holds the
// job's lease, once when first due and every receiptPruneEvery after. A failed
// pass is logged and retried at the next; a receipt kept a little longer only
// holds a batch that will not come again, and a pass run twice deletes nothing
// twice.
func (s *Server) startReceiptPrune() error {
	return s.clock.Register(clock.Job{Name: receiptPruneJob, Every: receiptPruneEvery, Run: func(ctx context.Context, _ clock.Fire) time.Duration {
		pass, done := context.WithTimeout(ctx, receiptPruneTimeout)
		n, err := s.store.PruneTelemetryReceipts(pass, time.Now().Add(-ReceiptHorizon), 0)
		done()
		if err != nil && ctx.Err() == nil {
			slog.Warn("telemetry receipt prune failed", "facility", "ingest", "error", err.Error())
		} else if n > 0 {
			slog.Debug("telemetry receipts pruned", "facility", "ingest", "deleted", n)
		}
		return 0
	}})
}

// SimStatus is the server's view of one outpost's simulator.
type SimStatus = simhub.Status

// SimStatus reports the simulator beside an outpost, or false when none has
// pulled since this server started.
func (s *Server) SimStatus(outpost string) (SimStatus, bool) { return s.sims.Status(outpost) }

// ErrNoSimulator is FireSimOperation's answer when no simulator beside the
// outpost is listening (or none answered in time).
var ErrNoSimulator = collection.ErrNoSimulator

// Outposts lists the outposts whose simulator has pulled since the server
// started.
func (s *Server) Outposts() []string { return s.sims.Outposts() }

// Forget drops an outpost's simulator status, for an outpost that was deleted.
func (s *Server) Forget(outpost string) { s.sims.Forget(outpost) }

// FireSimOperation asks the simulator beside outpost to run op against one of
// its devices and returns the device's answer.
func (s *Server) FireSimOperation(ctx context.Context, outpost string, op collection.SimOperation) (collection.SimOperationResult, error) {
	var res collection.SimOperationResult
	b, err := json.Marshal(op)
	if err != nil {
		return res, err
	}
	ctx, cancel := context.WithTimeout(ctx, simopTimeout)
	defer cancel()
	msg, err := s.nc.RequestWithContext(ctx, collection.SimopSubject(outpost), b)
	if errors.Is(err, nats.ErrNoResponders) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, nats.ErrTimeout) {
		return res, ErrNoSimulator
	}
	if err != nil {
		return res, fmt.Errorf("bus: sim operation: %w", err)
	}
	if err := json.Unmarshal(msg.Data, &res); err != nil {
		return res, fmt.Errorf("bus: sim operation reply: %w", err)
	}
	return res, nil
}

// subscribeSim answers simulators' device-list pulls and records their hits.
// Both ride the outpost's subject grant, so the outpost name taken from the
// subject is the simulator's own.
func (s *Server) subscribeSim() error {
	// The sim list is two subscriptions (#3266). Its handler both fills this
	// server's registry (s.sims, which the API on every server reads) and
	// replies, so one subscription cannot serve both on a shared bus: the
	// plain one runs on every server and records, the queue one runs on one
	// server per request and replies (recording again before it does, so the
	// answering server's registry is set by the time the simulator has its list).
	record, err := s.nc.Subscribe(collection.SimlistWildcard, func(msg *nats.Msg) {
		outpost := collection.OutpostFromSubject(msg.Subject)
		var req collection.SimlistRequest
		_ = json.Unmarshal(msg.Data, &req) // an empty request states no capabilities
		ctx, cancel := context.WithTimeout(context.Background(), callbackDeadline)
		defer cancel()
		devices, err := s.store.OutpostSimDevices(ctx, outpost, scope.Set{All: true}, scope.Set{All: true})
		if err != nil {
			return // read failed; the simulator re-pulls
		}
		ids := make([]string, 0, len(devices))
		for _, d := range devices {
			ids = append(ids, d.ComponentID)
		}
		s.sims.Pulled(outpost, req.Capabilities, ids)
	})
	if err != nil {
		return fmt.Errorf("bus: subscribe simlist record: %w", err)
	}
	list, err := s.nc.QueueSubscribe(collection.SimlistWildcard, controlPlaneQueue, func(msg *nats.Msg) {
		outpost := collection.OutpostFromSubject(msg.Subject)
		// The same confused-deputy guard as the worklist: reply only into
		// the requesting outpost's own inbox.
		if msg.Reply == "" || !strings.HasPrefix(msg.Reply, collection.InboxPrefix(outpost)+".") {
			return
		}
		// The outpost's own simulator sees everything placed on its outpost.
		ctx, cancel := context.WithTimeout(context.Background(), callbackDeadline)
		defer cancel()
		devices, err := s.store.OutpostSimDevices(ctx, outpost, scope.Set{All: true}, scope.Set{All: true})
		if err != nil {
			return // read failed; drop, the simulator re-pulls
		}
		// The webhook subscriptions of the components it simulates
		// (ADR-1370): only here, and only from a lab-marked database for a
		// component in the simulated block (the gateway's fence).
		hooks, err := s.store.OutpostSimWebhooks(ctx, outpost)
		if err != nil {
			return // read failed; drop, the simulator re-pulls
		}
		reply := collection.SimlistReply{Components: make([]collection.SimComponent, 0, len(devices))}
		ids := make([]string, 0, len(devices))
		for _, d := range devices {
			sd := collection.SimComponent{ComponentID: d.ComponentID, Name: d.Name, Product: d.Product, Address: d.Address}
			if d.Impairment != nil {
				imp := simImpairment(*d.Impairment)
				sd.Impairment = &imp
			}
			if h, ok := hooks[d.ComponentID]; ok {
				sd.Webhook = &collection.SimWebhook{Path: h.Path, Scheme: h.Scheme, Secret: h.Secret, Identities: h.Identities}
			}
			for _, f := range d.PoweredBy {
				sd.PoweredBy = append(sd.PoweredBy, collection.SimPowerFeed{Source: f.Source, Outlet: f.Outlet})
			}
			reply.Components = append(reply.Components, sd)
			ids = append(ids, d.ComponentID)
		}
		// Recorded before the reply, as on a single server, so a hit the
		// simulator sends on getting it is accepted; the recording
		// subscription records the same list, which is idempotent.
		var req collection.SimlistRequest
		_ = json.Unmarshal(msg.Data, &req)
		s.sims.Pulled(outpost, req.Capabilities, ids)
		broken, err := s.store.PusherSimImpairments(ctx, req.Pushers)
		if err != nil {
			return // read failed; drop, the simulator re-pulls
		}
		for name, imp := range broken {
			if reply.Pushers == nil {
				reply.Pushers = map[string]collection.SimImpairment{}
			}
			reply.Pushers[name] = simImpairment(imp)
		}
		// Every room's, not the outpost's alone: a meeting platform here reads
		// rooms at other sites.
		meetings, err := s.store.SimMeetings(ctx, collection.SimMeetingWindow)
		if err != nil {
			return // read failed; drop, the simulator re-pulls
		}
		for _, m := range meetings {
			reply.Meetings = append(reply.Meetings, collection.SimMeeting{Site: m.Room.Site, Building: m.Room.Building, Room: m.Room.Room,
				Origin: string(m.Origin), Attendees: m.Attendees, Start: m.Start, End: m.End})
		}
		b, err := json.Marshal(reply)
		if err != nil {
			return
		}
		_ = msg.Respond(b)
	})
	if err != nil {
		return fmt.Errorf("bus: subscribe simlist: %w", err)
	}
	// A sim hit writes nothing and replies to nothing: it only fills the
	// registry the API on every server reads. So it is a plain subscription
	// (every server must hear it); a queue group would leave all but one
	// server's registry without the hits (#3266).
	hits, err := s.nc.Subscribe(collection.SimHitWildcard, func(msg *nats.Msg) {
		var b collection.SimHitBatch
		if err := json.Unmarshal(msg.Data, &b); err != nil {
			return
		}
		s.sims.Report(collection.OutpostFromSubject(msg.Subject), b)
	})
	if err != nil {
		return fmt.Errorf("bus: subscribe simhit: %w", err)
	}
	s.subs = append(s.subs, record, list, hits)
	return nil
}

// simImpairment is an impairment as the simulator is told it.
func simImpairment(i impair.Impairment) collection.SimImpairment {
	imp := collection.SimImpairment{Unplugged: i.Unplugged, LatencyMs: i.LatencyMs, JitterMs: i.JitterMs, LossPct: i.LossPct, RateKbit: i.RateKbit}
	for _, f := range i.Faults {
		imp.Faults = append(imp.Faults, collection.SimComponentFault{Name: f.Name, Input: f.Input})
	}
	return imp
}

// settlementSweepEvery is how often the server judges commands whose settle
// window has passed: often enough that a timed-out command reads timed-out
// within seconds of its window.
const settlementSweepEvery = 5 * time.Second

// settlementSweepTimeout bounds one settlement and rule sweep pass, so a
// database that stops answering ends the pass instead of holding it.
const settlementSweepTimeout = 30 * time.Second

// ruleReconcileEvery is how often the server reconciles event rule state
// with the newest samples (#928): a slower cadence than the sweep, since it
// heals only rare races. ruleReconcileTimeout bounds one pass, short of the
// interval, so a pass stuck on the database gives up before the next.
const (
	ruleReconcileEvery   = time.Minute
	ruleReconcileTimeout = 50 * time.Second
)

// startSettlementSweep judges past-window commands on an interval, so a
// command no reply and no observation settles still reaches a terminal
// status (ADR-0141), and acts on event rule streaks held for their sustain
// (#920).
func (s *Server) startSettlementSweep() {
	s.stopSweep = make(chan struct{})
	stop := s.stopSweep
	s.sweepDone.Add(1)
	go func() {
		defer s.sweepDone.Done()
		// Shutdown waits for this goroutine, so a pass in flight is cut when
		// the sweep is told to stop, and each pass is bounded on its own: a
		// database cut off at the network never answers (#3302).
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go func() {
			select {
			case <-stop:
				cancel()
			case <-ctx.Done():
			}
		}()
		t := time.NewTicker(settlementSweepEvery)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				pass, done := context.WithTimeout(ctx, settlementSweepTimeout)
				err := s.sweep(writerclass.SweepCommandSettlement, func() error {
					return s.store.SweepCommandSettlements(pass)
				})
				done()
				if err != nil {
					slog.Warn("settlement sweep failed", "facility", "command", "error", err.Error())
				}
				// The same tick acts on event rule streaks held for their
				// sustain (#920): the clock for an input that sends no
				// further sample.
				rules, rdone := context.WithTimeout(ctx, settlementSweepTimeout)
				s.ruleSweepTick(rules)
				rdone()
			}
		}
	}()
}

// ruleReconcileJob is the clock's name for the event rule reconcile.
const ruleReconcileJob = "rule-reconcile"

// startRuleReconcile puts the event rule reconcile (#928) on the clock
// (ADR-0419): it runs on whichever server holds the job's lease, once when
// first due (a restart heals what it inherited) and every ruleReconcileEvery
// after, each pass under ruleReconcileTimeout, beside the settlement sweep so
// a slow pass never delays a sustain's fire or a command's settlement. The
// pass keeps its marks in Postgres (#3268), so a server that takes the lease
// from a dead one resumes where that one stopped rather than from a lookback.
// Its state is dropped each time this server takes the lease anew, since
// another server's passes may have moved the stored marks on. The retry set
// is not stored: a series whose correction failed and was left by a lost
// lease is judged again at its next sample.
func (s *Server) startRuleReconcile() error {
	var st *storage.RuleReconcileState
	var heldUnder uint64
	return s.clock.Register(clock.Job{Name: ruleReconcileJob, Every: ruleReconcileEvery, Run: func(ctx context.Context, f clock.Fire) time.Duration {
		if st == nil || f.Token != heldUnder {
			st, heldUnder = &storage.RuleReconcileState{Durable: true}, f.Token
		}
		pass, done := context.WithTimeout(ctx, ruleReconcileTimeout)
		err := s.store.ReconcileEventRules(pass, st)
		done()
		if err != nil && ctx.Err() == nil {
			slog.Warn("event rule reconcile failed", "facility", "rules", "error", err.Error())
		}
		return 0
	}})
}

// The table row expiry sweep (#2887, ADR-2877 point 4): how often the
// server ends the missing table rows past their table's expiry and the rows
// of tables no longer read, and the deadline on one pass. An expiry is days
// by default, so a minute's lag is noise; the end is stamped at the
// expiry's own instant whenever the pass runs.
const (
	tableInstanceSweepEvery   = time.Minute
	tableInstanceSweepTimeout = 50 * time.Second
)

// startInstanceEnd runs the table row expiry sweep on a goroutine of its
// own (it also lets go of what the rules hold on an ended instance, #2888): once at start (a restart ends what came due while it was down) and
// every tableInstanceSweepEvery after. A failed pass is logged and the next
// retries it; a row ended a minute late costs nothing.
func (s *Server) startInstanceEnd() {
	ctx, cancel := context.WithCancel(context.Background())
	s.stopInstanceEnd = cancel
	s.sweepDone.Add(1)
	go func() {
		defer s.sweepDone.Done()
		t := time.NewTicker(tableInstanceSweepEvery)
		defer t.Stop()
		for {
			pass, done := context.WithTimeout(ctx, tableInstanceSweepTimeout)
			n, err := s.store.EndTableInstances(pass, time.Now())
			done()
			if err != nil && ctx.Err() == nil {
				slog.Warn("table row expiry sweep failed", "facility", "collection", "error", err.Error())
			} else if n.Expired+n.TableGone+n.Released > 0 {
				slog.Info("table rows ended", "facility", "collection", "expired", n.Expired, "table_gone", n.TableGone,
					"rules_released", n.Released)
			}
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
}

// The switch port discovery pass (#2875, ADR-2875): how often the server
// reconciles every switch's LLDP neighbor and forwarding tables into its
// proposed connections, and the deadline on one pass. The tables are read
// every few minutes, so a proposal a minute behind its read costs nothing.
const (
	discoveryEvery   = time.Minute
	discoveryTimeout = 50 * time.Second
)

// switchPortDiscoveryJob is the clock's name for the switch port discovery
// pass.
const switchPortDiscoveryJob = "switch-port-discovery"

// startDiscovery puts the switch port discovery pass (#2875) on the clock
// (ADR-0419, #3268): every discoveryEvery, on whichever server holds the
// job's lease, since the pass opens and withdraws proposals in Postgres. A
// failed pass is logged and the next one runs afresh; a pass run twice finds
// the proposals the first one opened.
func (s *Server) startDiscovery() error {
	return s.clock.Register(clock.Job{Name: switchPortDiscoveryJob, Every: discoveryEvery, Run: func(ctx context.Context, _ clock.Fire) time.Duration {
		pass, done := context.WithTimeout(ctx, discoveryTimeout)
		n, err := s.store.DiscoverSwitchPorts(pass, time.Now())
		done()
		if err != nil && ctx.Err() == nil {
			slog.Warn("switch port discovery failed", "facility", "collection", "error", err.Error())
		} else if n.Opened+n.Withdrawn > 0 {
			slog.Info("switch port proposals", "facility", "collection", "switches", n.Switches, "opened", n.Opened, "withdrawn", n.Withdrawn)
		}
		return 0
	}})
}

// The calc tick (#996, ADR-0148, #3249): how often the server runs a pass of
// the evaluation pipeline over the pending calc rule marks, and the deadline
// on a pass, short of the next tick's work piling up. A pass serves marks in
// set-based batches until none is due or its calc budget is spent
// (storage.Pipeline, #3419); a backlog larger than one pass drains over
// successive ticks, oldest first.
const (
	calcTickEvery   = storage.TickEvery
	calcTickTimeout = 10 * time.Second
)

// startCalcTick runs the calc tick on a goroutine of its own, so a
// slow pass never delays the sweep or the reconcile: every calcTickEvery,
// each pass under calcTickTimeout. Marks are rows, so replicas drain one
// queue (SKIP LOCKED) and a restart resumes where the last pass stopped.
// Shutdown cancels a pass in flight; its mark in progress rolls back and
// stays pending. A panicking pass is recovered (calcPass).
func (s *Server) startCalcTick() {
	ctx, cancel := context.WithCancel(context.Background())
	s.stopCalc = cancel
	s.sweepDone.Add(1)
	go func() {
		defer s.sweepDone.Done()
		// When the ticks are due, so a rule's wait is timed from them (#3534).
		// Read before the ticker starts, so no tick comes before it is due.
		ticks := storage.WithTickSchedule(ctx, time.Now(), calcTickEvery)
		t := time.NewTicker(calcTickEvery)
		defer t.Stop()
		// A landing that woke an evaluator asks for the component event pass at
		// once (#3309), not at the next tick; a store with no event pass has no
		// kicks, and a nil channel never fires.
		var kicks <-chan struct{}
		et, hasEvents := s.store.(eventTicker)
		if hasEvents {
			kicks = et.EventKicks()
		}
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			case <-kicks:
				s.eventPass(ctx, et)
				continue
			}
			s.calcPass(ticks)
		}
	}()
}

// CalcLastPass is when the calc tick last finished a pass on this server,
// failed or not, zero before its first: how far a shared tick has advanced,
// for the heartbeat's liveness gate (#3268).
func (s *Server) CalcLastPass() time.Time {
	ns := s.calcLastPass.Load()
	if ns == 0 {
		return time.Time{}
	}
	return time.Unix(0, ns)
}

// BusRoundTrip is a core NATS round trip on the server's own connection to its
// bus member: a PING the member must answer with a PONG, so it fails when the
// connection is closed or cut, or the member does not answer in time. The
// heartbeat's liveness gate runs it (#3268). A ctx with no deadline is given
// busRoundTripWait.
func (s *Server) BusRoundTrip(ctx context.Context) error {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, busRoundTripWait)
		defer cancel()
	}
	if err := s.nc.FlushWithContext(ctx); err != nil {
		return fmt.Errorf("bus round trip: %w", err)
	}
	return nil
}

// busRoundTripWait bounds a round trip whose caller gave no deadline.
const busRoundTripWait = 5 * time.Second

// calcBacklogInfo is the pending depth at which a pass that served nothing
// still logs at Info: a backlog that large is news, a mark waiting out its
// backoff is not.
const calcBacklogInfo = 1000

// eventTicker is a store whose component event rules are evaluated by an event
// pass the server runs when a landing kicks it (storage.PG).
type eventTicker interface {
	EventKicks() <-chan struct{}
	EventTick(ctx context.Context) error
}

// eventPass runs one event pass under the calc tick's deadline. A failed pass
// leaves its marks, which the next kick or tick reads; a panic is recovered.
func (s *Server) eventPass(ctx context.Context, et eventTicker) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("event pass panicked", "facility", "rules", "panic", fmt.Sprint(r))
		}
	}()
	pass, done := context.WithTimeout(ctx, calcTickTimeout)
	defer done()
	if err := et.EventTick(storage.WithEvalAccount(pass, s.evals)); err != nil && ctx.Err() == nil {
		slog.Warn("event pass failed", "facility", "rules", "error", err.Error())
	}
}

// calcPass runs one pass of the pipeline's calc tick under its deadline. A panic in it is recovered
// and logged, so one bad pass never ends the tick. A pass that served marks,
// or saw a backlog of calcBacklogInfo or more, logs at Info what it did and
// the queue's depth (there is no metrics surface yet, so the log is the
// gauge); a pass that only deferred, or saw a smaller backlog, logs at Debug.
func (s *Server) calcPass(ctx context.Context) {
	defer func() { s.calcLastPass.Store(time.Now().UnixNano()) }()
	defer func() {
		if r := recover(); r != nil {
			slog.Error("calc tick panicked", "facility", "rules", "panic", fmt.Sprint(r))
		}
	}()
	pass, done := context.WithTimeout(ctx, calcTickTimeout)
	defer done()
	start := time.Now()
	defer func() { s.calcBusy.observe(time.Since(start)) }()
	acct := &passAccount{fwd: s.evals}
	d, err := s.store.CalcTick(storage.WithEvalAccount(pass, acct))
	if err != nil && ctx.Err() == nil {
		slog.Warn("calc tick failed", "facility", "rules", "error", err.Error())
	}
	if err == nil {
		s.metrics.max(writerclass.CalcPendingDepth, "", float64(d.Depth))
		s.metrics.count(writerclass.CalcServedCount, "", float64(d.Served))
		s.metrics.mean(writerclass.CalcPassDuration, "", float64(time.Since(start))/float64(time.Millisecond))
		acct.record(s.metrics)
	}
	// What the pass's folds cost (#3103), even when it ended on its deadline,
	// which is when the drain is saturated: rows over folds is one fold's
	// read, the scale lab's per-owner figure.
	if f := d.Folds; f.Folds > 0 {
		s.metrics.count(writerclass.CalcFoldCount, "", float64(f.Folds))
		s.metrics.count(writerclass.CalcFoldRows, "", float64(f.Rows))
		s.metrics.mean(writerclass.CalcFoldDuration, "", float64(f.Time)/float64(f.Folds)/float64(time.Millisecond))
	}
	attrs := []any{"facility", "rules", "served", d.Served, "deferred", d.Deferred, "pending", d.Depth}
	switch {
	case d.Served > 0 || d.Depth >= calcBacklogInfo:
		slog.Info("calc tick", attrs...)
	case d.Deferred > 0 || d.Depth > 0:
		// A mark waiting out its backoff: every pass sees it, so it is not news.
		slog.Debug("calc tick", attrs...)
	}
}

// answerCommands answers an outpost's command pull with its rendered pending
// commands (the read itself marks them dispatched). Every way the answer
// fails to reach the outpost is logged at WARN with the outpost and the error
// (#1630): the outpost re-pulls next tick, but a pull that keeps failing is a
// fleet whose commands time out, and the operator needs to see why.
func (s *Server) answerCommands(ctx context.Context, outpost, release string, asked []byte, respond func([]byte) error) {
	if reason := collection.ReleaseRefusal(s.release, release); reason != "" {
		// Refused before the queue is read: the read marks commands dispatched.
		s.warnRelease(outpost, reason)
		b, err := json.Marshal(collection.CommandPullReply{Refused: reason})
		if err == nil {
			err = respond(b)
		}
		if err != nil {
			slog.Warn("command pull refusal could not be sent", "facility", "command", "outpost", outpost, "error", err.Error())
		}
		return
	}
	pending, err := s.store.PendingOutpostCommands(ctx, outpost)
	s.request(requestCommandPull, err)
	if err != nil {
		slog.Warn("command pull could not read the queue", "facility", "command", "outpost", outpost, "error", err.Error())
		return
	}
	reply := collection.CommandPullReply{}
	var pull collection.CommandPull
	if len(asked) > 0 && json.Unmarshal(asked, &pull) == nil && pull.Started {
		ran, err := s.store.OpenCommandRuns(ctx, outpost)
		if err != nil {
			// The commands still go out: they are marked dispatched. The
			// outpost asks again on its next pull.
			reply.RanUnread = true
			slog.Warn("command pull could not read what the outpost ran before it started", "facility", "command", "outpost", outpost, "error", err.Error())
		}
		for _, r := range ran {
			reply.Ran = append(reply.Ran, collection.CommandRun{ID: r.ID, SettleMs: r.SettleMs})
		}
	}
	for _, d := range pending {
		reply.Commands = append(reply.Commands, collection.CommandDelivery{
			ID: d.ID, CommandType: d.CommandType, Transport: d.Transport, Target: d.Target, Line: d.Line,
			EndpointID: d.EndpointID, Reply: d.Reply, SessionOnly: d.SessionOnly, Retries: d.Retries, Request: d.Request,
			Redelivery: d.Redelivery,
			Disruptive: d.Disruptive, QuietSeconds: d.QuietSeconds, HoldSeconds: d.HoldSeconds, HoldReason: d.HoldReason, HoldEndpoints: d.HoldEndpoints,
			Watch: settleWatches(d.Watch), SettleMs: d.SettleMs,
		})
	}
	b, err := json.Marshal(reply)
	if err != nil {
		slog.Warn("command pull reply could not be encoded", "facility", "command", "outpost", outpost, "error", err.Error())
		return
	}
	if err := respond(b); err != nil {
		slog.Warn("command pull reply could not be sent", "facility", "command", "outpost", outpost, "error", err.Error())
	}
}

// recordCommandStatus records an outpost's execution report and returns the
// word the outpost is answered with, after the record committed (#3303): AckOK
// for a report that was recorded, or that no retry changes (a command already
// stamped, which is what a copy of a recorded report finds; or one the outpost
// had no standing to report), AckRefused for one the server cannot parse, and
// AckRetry for a store that failed, so the outpost sends it again. A report
// the store refuses as data is not retried: its failure is recorded on the
// command and answered AckOK, or AckRefused when even that cannot be stored. A report the
// server cannot parse, or that the outpost had no standing to make (a command
// dispatched to a different outpost, or already stamped), is logged at WARN,
// never silently dropped: it is a race or a misbehaving outpost, and both want
// a trail.
func (s *Server) recordCommandStatus(ctx context.Context, outpost string, data []byte) string {
	var st collection.CommandStatus
	if err := json.Unmarshal(data, &st); err != nil {
		slog.Warn("command execution report could not be parsed", "facility", "command", "outpost", outpost, "error", err.Error())
		return collection.AckRefused
	}
	// A report that does not say is from an outpost that cannot tell, so an
	// error on it proves nothing (#4253). A patch release apart still works
	// with this server.
	unanswered := st.Error != ""
	if st.Unanswered != nil {
		unanswered = *st.Unanswered
	}
	store := func(execErr, reply string, unanswered bool) error {
		switch {
		case st.ListsRuns:
			return s.store.RecordListedExecution(ctx, outpost, st.ID, execErr, reply, unanswered)
		case unanswered:
			return s.store.RecordUnansweredExecution(ctx, outpost, st.ID, execErr, reply)
		}
		return s.store.RecordCommandExecution(ctx, outpost, st.ID, execErr, reply)
	}
	err := store(st.Error, st.Reply, unanswered)
	s.request(requestCommandReport, err)
	if err != nil {
		slog.Warn("command execution report rejected", "facility", "command", "outpost", outpost, "command", st.ID, "error", err.Error())
		switch {
		case errors.Is(err, storage.ErrCommandNotDispatchedHere):
			// No standing to report it: nothing a resend changes.
		case storage.IsRefusedWrite(err):
			// The store refuses the report as data (an unstorable reply): a
			// resend would repeat for ever, so the outpost is told to stop,
			// and the failure is recorded on the command in text that
			// stores, so the operator sees why it has no reply.
			failure := fmt.Sprintf("the execution report could not be stored: %v", err)
			// A run the outpost reported clean, or unanswered, did not
			// fail because its report could not be stored: what is
			// observed still decides it (#4253).
			if rerr := store(failure, "", st.Error == "" || unanswered); rerr != nil && !errors.Is(rerr, storage.ErrCommandNotDispatchedHere) {
				slog.Warn("command execution failure could not be recorded", "facility", "command", "outpost", outpost, "command", st.ID, "error", rerr.Error())
				return collection.AckRefused
			}
		default:
			return collection.AckRetry
		}
	}
	return collection.AckOK
}

// settleWatches is a delivery's settle watch on the wire (#2891).
func settleWatches(ws []storage.CommandWatch) []collection.SettleWatch {
	var out []collection.SettleWatch
	for _, w := range ws {
		out = append(out, collection.SettleWatch{TaskID: w.TaskID, EveryMs: w.EveryMs, ForMs: w.ForMs})
	}
	return out
}

// readyWindow is how long a boot waits for the server's listeners to open.
const readyWindow = 10 * time.Second

// waitReady waits up to window for ns to accept connections, in short steps,
// returning at once with the server's own words when it reports a fatal error
// (a port it cannot listen on) instead of waiting out the window.
func waitReady(ns *server.Server, fatal *fatalLog, window time.Duration) error {
	deadline := time.Now().Add(window)
	for {
		if ns.ReadyForConnections(100 * time.Millisecond) {
			return nil
		}
		if msg := fatal.message(); msg != "" {
			return fmt.Errorf("bus: nats-server could not start: %s", msg)
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("bus: nats-server not ready for connections after %s", window)
		}
	}
}

// fatalLog is the server's logger during a boot: it drops everything but the
// first fatal error, which waitReady reports.
type fatalLog struct {
	mu    sync.Mutex
	fatal string
}

func (l *fatalLog) message() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.fatal
}

func (l *fatalLog) Fatalf(format string, v ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.fatal == "" {
		l.fatal = fmt.Sprintf(format, v...)
	}
}

func (*fatalLog) Noticef(string, ...any) {}
func (*fatalLog) Warnf(string, ...any)   {}
func (*fatalLog) Errorf(string, ...any)  {}
func (*fatalLog) Debugf(string, ...any)  {}
func (*fatalLog) Tracef(string, ...any)  {}
