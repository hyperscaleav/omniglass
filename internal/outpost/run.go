package outpost

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/delivery"
	ogv1 "github.com/hyperscaleav/omniglass/proto/og/v1"
	"github.com/nats-io/nats.go"
)

// DefaultHeartbeat is how often an outpost checks in, and runs every task that
// declares no slower schedule, when it is not told otherwise: the product's
// own cadence (the lab's `default` cadence profile runs at it).
const DefaultHeartbeat = 30 * time.Second

// DefaultWorklistEvery is how often an outpost pulls its worklist when it is not
// told otherwise (#1577): on its own interval, not the heartbeat's, so a
// short heartbeat does not mean a worklist rebuild as often.
const DefaultWorklistEvery = 30 * time.Second

// DefaultSessionDials is how many held sessions an outpost lets make their first
// dial and handshake at once when it is not told otherwise (#1636): enough that a restart with
// hundreds of held endpoints comes up in seconds, few enough that it does not
// open them all in one burst against the network and the devices.
const DefaultSessionDials = 16

// worklistTimeout bounds a single worklist request-reply; a var so a test can
// shorten it.
var worklistTimeout = 5 * time.Second

// pullBackoffBase and pullBackoffCap bound the wait after a failed worklist
// pull (#1577); vars so a test can shorten them.
var (
	pullBackoffBase = time.Second
	pullBackoffCap  = 30 * time.Second
)

// onceDrainTimeout bounds how long a one-shot run waits for the stream to ack
// what it collected; shutdownDrainTimeout bounds the same wait when a running
// outpost is stopped.
const (
	onceDrainTimeout     = 15 * time.Second
	shutdownDrainTimeout = 5 * time.Second
)

// Config is the outpost run-mode configuration.
type Config struct {
	ServerURL      string
	Name           string
	Token          string
	HeartbeatEvery time.Duration

	// SkipProcessFigures leaves the process figures out of the engine's report
	// (#3513). The server's embedded engine sets it: it shares the server's
	// process, which the server already reports on its platform component.
	SkipProcessFigures bool

	// ProbeEvery is how often each reachability probe runs (#1273), on the
	// dispatcher's timer, never the heartbeat (#1634). Zero is
	// DefaultProbeEvery.
	ProbeEvery time.Duration
	// LaneWorkers is how many endpoint lanes run at once (#1634, #1249):
	// each runs one request to its endpoint at a time, an operator's ahead
	// of the scheduled. Zero sizes them from the CPU and memory the outpost may
	// use (#1869, AutoLaneWorkers).
	LaneWorkers int
	// WorklistEvery is how often the outpost pulls its worklist, on a goroutine
	// of its own, so a pull never holds the heartbeat (#1577). Zero pulls at
	// the heartbeat's interval; `outpost run` defaults it to DefaultWorklistEvery.
	WorklistEvery time.Duration
	// ReportEvery is the outpost's own collection report window (#1369),
	// overriding the platform's the worklist carries: a test's, or a lab's.
	// Zero takes the worklist's.
	ReportEvery time.Duration
	// Version is the release this outpost runs, sent on its heartbeat and its
	// pulls. A server on another release sends it no work.
	Version string
	// IdentityDir is the folder that keeps the outpost's key and certificate
	// (#1250). Empty keeps them in memory alone.
	IdentityDir string
	// SpoolDir is the folder the outpost keeps the batches it has not sent in,
	// so they survive a restart and an upgrade (#3413). Empty keeps them in
	// memory alone.
	SpoolDir string
	// SpoolMaxBytes and SpoolMaxAge cap what the folder holds; zero takes
	// DefaultSpoolMaxBytes and DefaultSpoolMaxAge.
	SpoolMaxBytes int
	SpoolMaxAge   time.Duration
	// SessionDials bounds how many held sessions make their first dial and
	// handshake at once (#1636); a session waiting for a slot reads
	// establishing, and a redial takes none. Zero takes
	// DefaultSessionDials.
	SessionDials int
	// Once runs a single claim + pull + heartbeat cycle and returns, for tests
	// and one-shot invocations.
	Once bool
	// Credentials, when set, is the bus credential the engine runs with, so it
	// makes no claim: the server's own in-process engine (#3513) is handed the
	// one it minted itself. Nil signs in with ServerURL, Name, Token and
	// IdentityDir, as an outpost process does.
	Credentials *Credentials
	// KeepDefaultLogger leaves the process's default logger as it is. An
	// outpost process owns its process, so by default Run makes its own logger
	// the default, which is what ships any slog call as a self-log (ADR-0066).
	// An embedder with a log of its own (the server) sets this, so the
	// engine's lines go to that log and none is shipped as a self-log.
	KeepDefaultLogger bool
	// Dialer is the tcp probe primitive the outpost runs its tcp tasks with. Nil
	// defaults to the real collection.NewTalliedTCPDialer(Tally); tests inject a fake.
	Dialer collection.TCPDialer
	// Pinger is the icmp probe primitive the outpost runs its icmp tasks with. Nil
	// defaults to the real collection.NewICMPPinger(); tests inject a fake.
	Pinger collection.Pinger
	// HTTP is the layer-7 http probe primitive (#812). Nil defaults to the
	// real collection.NewTalliedHTTPProber(Tally); tests inject a fake.
	HTTP collection.HTTPProber
	// HTTPFetch sends a driver's http and https requests (#902). Nil
	// defaults to the real collection.NewTalliedHTTPFetcher(Tally).
	HTTPFetch collection.HTTPFetcher
	// SSH is the layer-7 ssh probe primitive (#812). Nil defaults to the
	// real collection.NewSSHProber(); tests inject a fake.
	SSH collection.SSHProber
	// SNMP is the driver-poll v2c GET client (#814). Nil defaults to the
	// real collection.NewTalliedSNMPGetter(Tally); tests inject a fake.
	SNMP collection.SNMPGetter
	// SNMPWalk walks an snmp poll's table (#2853). Nil defaults to the real
	// client when SNMP is nil too, and otherwise to SNMP if it walks, so a
	// test's fake getter never sends a real walk.
	SNMPWalk collection.SNMPWalker
	// Line is the driver-poll stateless line-protocol client (#814). Nil
	// defaults to the real collection.NewLineExchanger(); tests inject a fake.
	Line collection.LineExchanger
	// LineSession is the held line-session dialer (#816) an endpoint with a
	// standing listen task over tcp holds its connection with. Nil defaults
	// to the real collection.NewLineSessionDialer(); tests inject a fake.
	LineSession collection.SessionDialer
	// SSHSession is the held ssh dialer (#1032). Nil defaults to the real
	// collection.NewSSHSessionDialer(); tests inject a fake.
	SSHSession collection.SessionDialer
	// TelnetSession is the held telnet dialer (#1033). Nil defaults to the
	// real collection.NewTelnetSessionDialer(); tests inject a fake.
	TelnetSession collection.SessionDialer
	// Telnet is the telnet reachability probe (#1033). Nil defaults to the
	// real collection.NewTelnetProber().
	Telnet collection.TelnetProbe
	// TLS is the tls reachability probe (#1035). Nil defaults to the real
	// collection.NewTLSProber().
	TLS collection.TLSProber
	// TLSSession is the held tls dialer (#1035). Nil defaults to the real
	// collection.NewTLSSessionDialer(); tests inject a fake.
	TLSSession collection.SessionDialer
	// WebSocketSession is the held websocket dialer (#1034), websocket and
	// wss. Nil defaults to the real collection.NewWebSocketDialer(); tests
	// shorten its keepalive.
	WebSocketSession collection.SessionDialer
	// Tally counts what the outpost sends (#1639), read by a scale lab on the
	// outpost's tally subject. Nil defaults to a fresh tally; the transports the
	// outpost builds itself count into it, and an injected transport counts
	// only if it was built with the same tally.
	Tally *collection.RequestTally
	// DialGuard refuses the addresses this engine may not connect to: every
	// dial the real transports make, probes and held sessions alike, goes
	// through the collection dial seam under it. Nil is no guard, which is how
	// an outpost runs; the server's in-process collection sets one. A transport
	// injected above (a fake) dials as it was built.
	DialGuard *collection.Guard
}

// Run signs the outpost in, connects outbound-only to the bus,
// pulls its worklist, and heartbeats until the context is cancelled (or a single
// cycle if Once). It returns the last worklist it pulled.
func Run(ctx context.Context, cfg Config) (collection.WorklistReply, error) {
	// The outpost's own logger: an slog handler that writes to the console and buffers
	// every record for shipment as a self-log (ADR-0066). The run loop drains and
	// publishes the buffer on the outpost's telemetry subject, so the outpost's operational
	// story (enrolled, worklist pulled, a task skipped) reaches the platform.
	//
	// It is installed as the PROCESS DEFAULT, which is what makes this an outpost-wide
	// emitter: any outpost code emits a self-log with a plain `slog.Info(...)`, with no
	// logger threaded down to it. The outpost run mode owns its process, so a global
	// default is the right scope; the default in place before the first Run is restored
	// when the last overlapping Run returns (installDefaultLogger), so a test binary
	// (many Runs in one process) does not leak a dead sink. Emitting a new
	// self-log is one slog call, conventionally carrying a `facility` attr (and
	// optionally `source`), which the mapping lifts into the outpost_log columns.
	var sink *logSink
	if cfg.KeepDefaultLogger {
		// An embedder's engine logs into the embedder's own log and ships
		// nothing as self-logs (#3513).
		sink = newLogSink(slog.Default().Handler())
		sink.passThrough = true
	} else {
		sink = newLogSink(slog.NewTextHandler(os.Stderr, nil))
	}
	logger := slog.New(sink).With("outpost", cfg.Name)
	if !cfg.KeepDefaultLogger {
		defer installDefaultLogger(logger)()
	}

	// The lane pool is sized first, from the outpost's own limits, so the boot
	// log states it even when the server is not there to claim from.
	lanes, lanesFrom := resolveLaneWorkers(cfg.LaneWorkers, AutoLaneWorkers)
	logger.Info("lane workers", "facility", "collection", "workers", lanes, "source", lanesFrom)

	var creds Credentials
	if cfg.Credentials != nil {
		creds = *cfg.Credentials
	} else {
		var err error
		if creds, err = SignIn(ctx, SignInConfig{ServerURL: cfg.ServerURL, Name: cfg.Name, Token: cfg.Token, IdentityDir: cfg.IdentityDir}); err != nil {
			return collection.WorklistReply{}, err
		}
	}
	nc, err := connectBus(creds, cfg.Name)
	if err != nil {
		return collection.WorklistReply{}, fmt.Errorf("outpost: connect bus at %s: %w", creds.NatsURL, creds.Refused(err))
	}
	defer nc.Close()
	logger.Info("connected to bus", "facility", "enrollment", "url", creds.NatsURL)
	if creds.Identity != nil {
		renewing, stop := context.WithCancel(ctx)
		defer stop()
		go KeepRenewed(renewing, creds.Identity, nc, logger)
	}
	// Every telemetry send goes through the spool (#453, #454, #3300): a
	// request a server answers after the Postgres commit, one batch in flight,
	// a batch no server has acked held and sent again, backing off with
	// jitter, under the id it was minted with. A tick's task groups ride one
	// batch (#1582), flushed on the spool's own timer, at its byte threshold,
	// and by every drain below.
	tally := cfg.Tally
	if tally == nil {
		tally = collection.NewRequestTally()
	}
	// What the outpost knows of the server's version (#3403): it holds its
	// data while the two do not work together.
	gate := newReleaseGate(cfg.Version, logger)
	spool := newTelemetrySpool(collection.TelemetrySubject(cfg.Name), cfg.Name, requestPublish(nc, cfg.Version))
	spool.backoff = jitteredAckBackoff
	spool.tally = tally
	spool.flushBytes = flushBytesFor(nc.MaxPayload())
	defer attachDisk(spool, cfg, logger)()

	// Every dial this engine makes goes through the collection dial seam under
	// cfg.DialGuard; nil is no guard, an outpost's own behavior.
	dialOpt := collection.WithGuard(cfg.DialGuard)
	dialer := cfg.Dialer
	if dialer == nil {
		dialer = collection.NewTalliedTCPDialer(tally, dialOpt)
	}
	pinger := cfg.Pinger
	if pinger == nil {
		pinger = collection.NewICMPPinger(dialOpt)
	}
	httpProber := cfg.HTTP
	if httpProber == nil {
		httpProber = collection.NewTalliedHTTPProber(tally, dialOpt)
	}
	sshProber := cfg.SSH
	if sshProber == nil {
		sshProber = collection.NewSSHProber(dialOpt)
	}
	snmpGetter, snmpWalker := cfg.SNMP, cfg.SNMPWalk
	if snmpGetter == nil {
		real := collection.NewTalliedSNMPGetter(tally, dialOpt)
		snmpGetter = real
		if snmpWalker == nil {
			snmpWalker = real
		}
	} else if w, ok := snmpGetter.(collection.SNMPWalker); ok && snmpWalker == nil {
		snmpWalker = w
	}
	lineExchanger := cfg.Line
	if lineExchanger == nil {
		lineExchanger = collection.NewLineExchanger(dialOpt)
	}
	telnetProber := cfg.Telnet
	if telnetProber == nil {
		telnetProber = collection.NewTelnetProber(dialOpt)
	}
	tlsProber := cfg.TLS
	if tlsProber == nil {
		tlsProber = collection.NewTLSProber(dialOpt)
	}
	httpFetcher := cfg.HTTPFetch
	if httpFetcher == nil {
		httpFetcher = collection.NewTalliedHTTPFetcher(tally, dialOpt)
	}
	runner := &collection.Runner{TCP: dialer, Ping: pinger, HTTP: httpProber, SSH: sshProber, SNMP: snmpGetter, SNMPWalk: snmpWalker, Line: lineExchanger, Telnet: telnetProber, TLS: tlsProber, HTTPFetch: httpFetcher}

	// The held sessions (#816): one per endpoint whose worklist carries a
	// standing listen task over a transport with a session dialer (or a
	// poll whose driver declares a session, or over a transport with no
	// stateless line, #1049). A
	// transition lands at once (not on the next tick) as the session-state
	// property under the listen task, and as a self-log carrying the reason;
	// the deferred closeAll is the outpost-shutdown teardown, run before the bus
	// connection closes.
	lineSession := cfg.LineSession
	if lineSession == nil {
		lineSession = collection.NewLineSessionDialer(dialOpt)
	}
	// A listener's claimed push lands the same way, at once and under its
	// listen task (#817); the arm conversation is plumbing, so it is a
	// self-log and never a command row.
	telnetSession := cfg.TelnetSession
	if telnetSession == nil {
		telnetSession = collection.NewTelnetSessionDialer(dialOpt)
	}
	var hostKeyMu sync.Mutex
	hostKeyLogged := map[string]string{}
	sshSession := cfg.SSHSession
	if sshSession == nil {
		sshSession = collection.NewSSHSessionDialer(dialOpt)
	}
	tlsSession := cfg.TLSSession
	if tlsSession == nil {
		tlsSession = collection.NewTLSSessionDialer(dialOpt)
	}
	certLogged := map[string]string{}
	// An http endpoint's server-sent events stream is held as a session
	// (#1038), over plain http or the https handshake.
	streamSession := collection.NewHTTPStreamDialer(dialOpt)
	// A websocket is held as a session (#1034), over plain websocket or the
	// wss handshake.
	wsSession := cfg.WebSocketSession
	if wsSession == nil {
		wsSession = collection.NewWebSocketDialer(dialOpt)
	}
	// d is the dispatcher (#1634), made once the first worklist is in; a
	// session transition may open or close a gate, so it asks for a pass.
	var d *dispatcher
	runs := newCommandRuns()
	sessions := newSessionManager(map[string]collection.SessionDialer{"tcp": lineSession, "tls": tlsSession, "telnet": telnetSession, "ssh": sshSession,
		"http": streamSession, "https": streamSession, "websocket": wsSession, "wss": wsSession}, sessionHooks{
		transition: func(taskID, endpoint string, tr collection.SessionTransition) {
			// A rejection is logged once, at the transition, never per tick
			// (#1049): the rejected session dials no more, so nothing repeats.
			level := slog.LevelInfo
			if tr.State == collection.SessionRejected {
				level = slog.LevelWarn
			}
			logger.Log(ctx, level, "session "+string(tr.State), "facility", "session", "task", taskID, "endpoint", endpoint, "reason", tr.Reason)
			if err := publishBatch(spool, cfg.Name, taskID, sessionSamples(tr)); err != nil {
				logger.Warn("session state not published", "facility", "session", "task", taskID, "error", err.Error())
			}
			if d != nil {
				d.kick()
			}
		},
		gateMoved: func() {
			// A disruptive delivery closed its endpoints' gates (#1651): a
			// pass defers their probes and re-arms the timer for the hold
			// backstop.
			if d != nil {
				d.kick()
			}
		},
		auth: func(taskID, endpoint string, v collection.AuthReachability) {
			// The auth step's verdict is the endpoint-authenticated rung, the
			// ladder's own vocabulary, published when it changes.
			logger.Info("session authenticated", "facility", "session", "task", taskID, "endpoint", endpoint, "authenticated", v.Authenticated, "reason", v.Reason)
			if err := publishBatch(spool, cfg.Name, taskID, []collection.Sample{authSample(v)}); err != nil {
				logger.Warn("auth verdict not published", "facility", "session", "task", taskID, "error", err.Error())
			}
		},
		rejection: func(taskID, endpoint, value, reason string) {
			// The endpoint's gate, published when it changes so the server
			// carries it back to a restarted outpost (ADR-0158). The value holds
			// the connection fingerprint, a digest only.
			if err := publishBatch(spool, cfg.Name, taskID, rejectionSamples(value, reason, time.Now().UTC())); err != nil {
				logger.Warn("endpoint rejection not published", "facility", "session", "task", taskID, "error", err.Error())
			}
		},
		hostKey: func(taskID, endpoint, fp string) {
			// The ssh host key the session trusted: on first use this is the
			// pin the server keeps and delivers back (#1032). It publishes on
			// every authenticated connection; the log says it once per key.
			hostKeyMu.Lock()
			fresh := hostKeyLogged[taskID] != fp
			hostKeyLogged[taskID] = fp
			hostKeyMu.Unlock()
			if fresh {
				logger.Info("session host key trusted", "facility", "session", "task", taskID, "endpoint", endpoint, "fingerprint", fp)
			}
			if err := publishBatch(spool, cfg.Name, taskID, []collection.Sample{{
				Name: collection.SignalSSHHostKey, Text: fp, IsText: true, TS: time.Now().UTC(),
			}}); err != nil {
				logger.Warn("host key not published", "facility", "session", "task", taskID, "error", err.Error())
			}
		},
		certificate: func(taskID, endpoint, fp string) {
			// The tls public key the endpoint trusted on first use: the pin
			// the server keeps and delivers back (#1035), republished while
			// the server lacks it; the log says it once per key.
			hostKeyMu.Lock()
			fresh := certLogged[taskID] != fp
			certLogged[taskID] = fp
			hostKeyMu.Unlock()
			if fresh {
				logger.Info("tls certificate key trusted", "facility", "session", "task", taskID, "endpoint", endpoint, "fingerprint", fp)
			}
			if err := publishBatch(spool, cfg.Name, taskID, []collection.Sample{{
				Name: collection.SignalTLSCertificate, Text: fp, IsText: true, TS: time.Now().UTC(),
			}}); err != nil {
				logger.Warn("certificate key not published", "facility", "session", "task", taskID, "error", err.Error())
			}
		},
		samples: func(taskID string, dps []collection.Sample) {
			if err := publishPushed(spool, taskID, dps, runs.beforePush()); err != nil {
				logger.Warn("pushed samples not published", "facility", "session", "task", taskID, "error", err.Error())
			}
		},
		fault: func(taskID string, cause error) {
			logger.Warn("listener fault", "facility", "collection", "task", taskID, "error", cause.Error())
			_ = publishCollectionFailed(spool, cfg.Name, taskID, cause)
		},
		arm: func(taskID, endpoint, line, reply string, err error) {
			if errors.Is(err, collection.ErrUnacknowledged) {
				logger.Warn("session armed, unacknowledged", "facility", "session", "task", taskID, "endpoint", endpoint, "line", line)
				return
			}
			if err != nil {
				logger.Warn("session arm failed", "facility", "session", "task", taskID, "endpoint", endpoint, "line", line, "error", err.Error())
				return
			}
			logger.Info("session armed", "facility", "session", "task", taskID, "endpoint", endpoint, "line", line, "reply", reply)
		},
	})
	sessions.runs = runs
	sessions.httpFetch = httpFetcher
	sessions.guard = cfg.DialGuard
	sessions.dials = collection.NewDialSlots(sessionDials(cfg.SessionDials))
	defer sessions.closeAll()

	heartbeat := cfg.HeartbeatEvery
	if heartbeat <= 0 {
		heartbeat = DefaultHeartbeat
	}
	// sched remembers what each poll's runs booked on top of its interval: a
	// retry backoff, a refusal, the fingerprint it runs under (#822, #1634).
	sched := newPollSchedule()

	// The server nudges the outpost the moment a committed write changes its
	// worklist (#1945). Subscribed before the first pull, so no change slips
	// between that pull and the subscription: the pull's request rides the
	// same connection, behind the subscribe.
	nudges := make(chan struct{}, 1)
	nudgeSub, err := nc.Subscribe(collection.WorklistChangedSubject(cfg.Name), func(*nats.Msg) { nudge(nudges) })
	if err != nil {
		return collection.WorklistReply{}, fmt.Errorf("outpost: subscribe worklist nudges: %w", err)
	}
	defer func() { _ = nudgeSub.Unsubscribe() }()

	// report accumulates each endpoint's collection telemetry over a report
	// window (#1369), published when the window is due. Both reports close on
	// one grid the outpost's name places (#1779), so each window holds one
	// window's worth however late the housekeep tick takes it.
	reportStart, reportSeed := time.Now(), phaseSeed(cfg.Name)
	report := newCollectionReport(cfg.ReportEvery, reportSeed, reportStart)
	report.requests = tally
	// self is the outpost's account of itself (#1625): its dispatch, schedule,
	// spool, sessions and process, sent as platform metrics in the outpost-self
	// block of the batch each tick publishes, on the same window. It starts
	// before the first pull, so an outpost the server keeps refusing still
	// reports that loss (#1882).
	self := newOutpostReport(cfg.ReportEvery, reportSeed, reportStart)
	self.skipProcess = cfg.SkipProcessFigures
	self.lanes(lanes)
	self.worklist(0, reportStart)

	// Until the first worklist arrives the outpost heartbeats and sends its
	// account of itself each tick, as the run loop does after: an outpost the
	// server refuses reads as alive and refused, not silent (#1882).
	pull := func(ctx context.Context) (collection.WorklistReply, error) {
		return pullWorklist(ctx, nc, cfg.Name, gate)
	}
	wl, ok, err := awaitFirstWorklist(heartbeat, func() (collection.WorklistReply, bool, error) {
		return firstWorklist(ctx, pull, cfg.Once, logger, self)
	}, func() {
		_ = publishHeartbeat(nc, cfg)
		spool.retry()
		publishSelf(spool, cfg.Name, sink, self.account(dispatchWindow{}, spool, sessions))
	})
	if err != nil || !ok {
		// Refused on a one-shot run, or stopped before the server answered:
		// there is nothing to run, but the ticks meanwhile spooled the
		// outpost's account of why.
		drainAtExit(spool, nc, logger)
		return collection.WorklistReply{}, err
	}
	logger.Info("worklist pulled", "facility", "collection", "tasks", len(wl.Tasks))
	// executedCommands remembers each pulled command's outcome across ticks:
	// at-least-once delivery means redelivery, and idempotence per command id
	// lives here (the report repeats, the device is not touched twice). It is
	// pruned past the redelivery window so it does not grow for the life of the run.
	// It also carries whether the last pull failed, so a failing pull is logged
	// on the transition only (#1630).
	executedCommands := newCommandState()
	if cfg.ReportEvery <= 0 {
		report.setEvery(wl.ReportEvery())
		self.setEvery(wl.ReportEvery())
	}
	self.worklist(len(wl.Tasks), time.Now())
	// Each poll and probe runs on its own interval (#1634): the dispatcher
	// keeps every task's next due and hands what is due to a lane per
	// endpoint, on its own timer; the heartbeat below keeps the outpost's
	// housekeeping and sets no task's cadence.
	coll := newCollector(spool, cfg.Name, runner, sessions, sched, report)
	d = newDispatcher(dispatchConfig{workers: lanes, heartbeat: heartbeat, probeEvery: cfg.ProbeEvery,
		sched: sched, sessions: sessions, report: report, work: coll.run})
	coll.every, coll.wake = d.interval, d.kick
	// Shutdown waits for the runs in flight before the sessions close
	// (deferred calls run last first).
	defer d.settle()
	spool.setMasks(wl.Tasks)
	// The first command pull comes before the first session and the first poll:
	// it brings back the commands this outpost ran before it started, so every
	// reading lists them, one a component pushes as it connects too (#4335).
	// What it hands out runs after the pass, as before.
	pulled, _ := pullCommands(ctx, nc, cfg.Name, cfg.Version, sessions, executedCommands, self)
	sessions.reconcile(wl.Tasks)
	d.sync(wl, time.Now())
	d.pass(ctx, time.Now())
	if cfg.Once {
		d.settle()
	}
	runPulled(ctx, nc, cfg.Name, pulled, runner, sessions, d.pool, executedCommands, d.armWatch)
	// A heartbeat the connection cannot take right now (a reconnect in
	// flight, with no reconnect buffer) is retried next tick, as in the loop
	// below; it never ends the outpost (#1577).
	_ = publishHeartbeat(nc, cfg)
	publishSelf(spool, cfg.Name, sink, self.account(d.takeWindow(), spool, sessions))

	if cfg.Once {
		// A one-shot run ends only once the stream has acked what it
		// collected (the drain flushes the groups still pending first): a
		// batch still held is an error, never a quiet exit.
		dctx, cancel := context.WithTimeout(ctx, onceDrainTimeout)
		defer cancel()
		if err := spool.drain(dctx); err != nil {
			return wl, err
		}
		_ = nc.Flush()
		return wl, nil
	}

	// The server's on-demand runs (#1163) are operator work on the endpoint
	// lanes (#1249): a run now on its endpoint's, a preview on the lane of
	// the endpoint it resolves to (off-lane when none), each answered from
	// the worker that ran it.
	runSub, err := subscribeRuns(ctx, nc, runRoute{out: spool, outpost: cfg.Name, runner: runner,
		sessions: sessions, sched: sched, report: report, pool: d.pool})
	if err != nil {
		return wl, fmt.Errorf("outpost: subscribe runs: %w", err)
	}
	defer func() { _ = runSub.Unsubscribe() }()
	tallySub, err := subscribeTally(nc, cfg.Name, tally)
	if err != nil {
		return wl, fmt.Errorf("outpost: subscribe tally: %w", err)
	}
	defer func() { _ = tallySub.Unsubscribe() }()

	// The worklist is pulled on its own goroutine and interval (#1577); the
	// loop takes the latest one pulled and runs the one it has until then.
	pullEvery := cfg.WorklistEvery
	if pullEvery <= 0 {
		pullEvery = heartbeat
	}
	worklists := make(chan collection.WorklistReply, 1)
	pctx, stopPulls := context.WithCancel(ctx)
	var pulls sync.WaitGroup
	pulls.Go(func() { pullWorklists(pctx, nc, cfg.Name, gate, pullEvery, nudges, logger, self, worklists) })
	defer func() { stopPulls(); pulls.Wait() }()

	// Commands are pulled each heartbeat on a goroutine of their own, one
	// pull at a time, so a command waiting for a busy endpoint's lane never
	// holds the loop (#1634); shutdown waits for the pull in flight before
	// the sessions close.
	var commands sync.WaitGroup
	var commandsBusy atomic.Bool
	defer commands.Wait()

	// The run loop (#1636): sessions reconcile the moment a worklist lands
	// and on their own safety-net timer, the dispatcher takes the worklist
	// at once and wakes at its earliest due (#1634), the heartbeat carries
	// only its own work, and session housekeeping runs on a timer at the
	// report window. Every handler runs on the loop's goroutine, the
	// session maps' one writer.
	ticker := time.NewTicker(heartbeat)
	defer ticker.Stop()
	reconciler := time.NewTicker(heartbeat)
	defer reconciler.Stop()
	keepEvery := housekeepEvery(heartbeat, report.every())
	housekeeper := time.NewTicker(keepEvery)
	defer housekeeper.Stop()
	// due wakes the loop at the dispatcher's earliest due (#1634); with
	// nothing booked it waits a heartbeat, and a pass ends early whenever a
	// run ends or a gate moves (d.wake).
	due := time.NewTimer(heartbeat)
	defer due.Stop()
	arm := func() {
		wait := heartbeat
		if at, ok := d.next(); ok {
			wait = max(0, time.Until(at))
		}
		due.Reset(wait)
	}
	arm()
	loop := &runLoop{
		worklists: worklists,
		due:       due.C,
		wake:      d.wake,
		heartbeat: ticker.C,
		reconcile: reconciler.C,
		housekeep: housekeeper.C,
		logs:      sink.flushRequests(),
		onLogs:    func() { publishSelf(spool, cfg.Name, sink, nil) },
		sessions:  sessions,
		spool:     spool,
		onWorklist: func(wl collection.WorklistReply) {
			// The loop has reconciled the sessions; the dispatcher takes the
			// new worklist at once: a new task runs now, one gone stops, the
			// rest keep their dues.
			self.worklist(len(wl.Tasks), time.Now())
			d.sync(wl, time.Now())
			d.pass(ctx, time.Now())
		},
		onDue: func() { d.pass(ctx, time.Now()) },
		onHeartbeat: func(wl collection.WorklistReply) {
			_ = publishHeartbeat(nc, cfg)
			// Ship what the spool held since the last tick, so batches land
			// in the order they were collected (#454).
			spool.retry()
			resendAfterOverflow(spool, coll, sched, sessions)
			if cfg.ReportEvery <= 0 {
				report.setEvery(wl.ReportEvery())
				self.setEvery(wl.ReportEvery())
				if every := housekeepEvery(heartbeat, report.every()); every != keepEvery {
					keepEvery = every
					housekeeper.Reset(every)
				}
			}
			// Pull and actuate the pending command queue (#815).
			if commandsBusy.CompareAndSwap(false, true) {
				commands.Go(func() {
					defer commandsBusy.Store(false)
					runCommands(ctx, nc, cfg.Name, cfg.Version, runner, sessions, d.pool, executedCommands, self, d.armWatch)
				})
			}
			// The dispatcher's account of the heartbeat window just ended
			// (#1634) is said in the log when it passed a due over, and sent as
			// the outpost's account of itself (#1625) beside the self-logs.
			w := d.takeWindow()
			logDispatchWindow(logger, w)
			publishSelf(spool, cfg.Name, sink, self.account(w, spool, sessions))
		},
		onHousekeep: func(wl collection.WorklistReply) {
			// Report the inbound lines no listener claimed since the last pass.
			sessions.flushUnclaimed()
			// Count the pushes since the last pass into the collection report,
			// and publish the report when its window is due (#1369). A publish
			// failure is non-fatal: the spool holds the batch and retries it.
			sessions.reportPushes(report)
			if now := time.Now(); report.due(now) {
				for _, row := range report.take(now.UTC(), publishTasks(wl.Tasks)) {
					_ = publishBatch(spool, cfg.Name, row.task, row.samples)
				}
			}
			// Ship the self-logs captured since the last pass; the outpost's
			// account of itself stays on the heartbeat window (#1625).
			publishSelf(spool, cfg.Name, sink, nil)
		},
		settle: arm,
	}
	wl = loop.run(ctx, wl)
	drainAtExit(spool, nc, logger)
	return wl, nil
}

// drainAtExit ships what the spool still holds, its pending groups flushed
// first, before the connection closes, within a bound: the spool is memory,
// so a batch left in it at exit is gone.
func drainAtExit(spool *telemetrySpool, nc *nats.Conn, logger *slog.Logger) {
	dctx, cancel := context.WithTimeout(context.Background(), shutdownDrainTimeout)
	defer cancel()
	if err := spool.drain(dctx); err != nil {
		logger.Warn("telemetry left unshipped at shutdown", "facility", "delivery", "error", err.Error())
	}
	_ = nc.Flush()
}

// sessionDials is the outpost's session-dials bound: the configured one, or
// DefaultSessionDials when none is set.
func sessionDials(n int) int {
	if n <= 0 {
		return DefaultSessionDials
	}
	return n
}

// logDispatchWindow self-logs the dispatcher's account of the heartbeat
// window just ended (#1634): the longest pass, the dues that met their run
// still in flight, the dues passed over, the latest dispatch, and the most
// workers busy and dispatches waiting at once, and the operator work offered
// to the lanes against the offers refused at the operator queue's cap
// (#1249). Said only for a window that passed a due over or refused
// operator work, so an outpost keeping its schedule logs nothing.
func logDispatchWindow(logger *slog.Logger, w dispatchWindow) {
	if w.overruns == 0 && w.skips == 0 && w.operatorRefusals == 0 {
		return
	}
	logger.Warn("dispatch window", "facility", "collection",
		"passes", w.passes, "tick-duration-ms", w.passMax.Milliseconds(),
		"tick-overrun-count", w.overruns, "schedule-skip-count", w.skips,
		"dispatch-late-ms", w.lateMax.Milliseconds(),
		"worker-busy-count", w.busyMax, "dispatch-queue-depth", w.queueMax,
		"operator-offer-count", w.operatorOffers, "operator-refused-count", w.operatorRefusals)
}

// reconnectWait and reconnectJitter space the outpost's reconnect attempts
// (nats.go's own defaults); vars so a test can shorten an outage.
var (
	reconnectWait      = 2 * time.Second
	reconnectJitter    = 100 * time.Millisecond
	reconnectJitterTLS = time.Second
)

// connectBus opens the outpost's outbound connection to the bus under its own
// credential and inbox, over TLS that trusts the server's CA alone (#1250),
// reconnecting without limit.
func connectBus(creds Credentials, name string) (*nats.Conn, error) {
	// A CA or a certificate replaced while the outpost runs is said once per
	// outage: it keeps trying, but only a new token brings it back.
	var said atomic.Bool
	return nats.Connect(creds.NatsURL, append(creds.Options(),
		nats.ReconnectErrHandler(func(_ *nats.Conn, err error) {
			switch {
			case errors.As(err, new(x509.UnknownAuthorityError)):
				if said.CompareAndSwap(false, true) {
					slog.Error("the server's bus certificate is not from the CA this outpost trusts: if the CA was replaced, enroll the outpost again and start it with the new token", "outpost", name, "error", err)
				}
			case errors.Is(err, nats.ErrAuthorization):
				if creds.Identity != nil && !creds.Identity.Usable(time.Now()) {
					if said.CompareAndSwap(false, true) {
						slog.Error("this outpost's certificate has ended: it asks for another with its enrollment token, or, started without one, has to be enrolled again", "outpost", name, "error", err)
					}
				} else if said.CompareAndSwap(false, true) {
					slog.Error("the server refused this outpost's certificate, and the outpost keeps trying: "+replacedAdvice, "outpost", name, "error", err)
				}
			}
		}),
		nats.ReconnectHandler(func(*nats.Conn) { said.Store(false) }),
		// A server that cannot reach its database refuses every sign-in, so a
		// refusal is tried again like any other outage, not taken as final.
		nats.IgnoreAuthErrorAbort(),
		nats.CustomInboxPrefix(collection.InboxPrefix(name)),
		nats.Name("omniglass-outpost-"+name),
		nats.ReconnectWait(reconnectWait),
		nats.ReconnectJitter(reconnectJitter, reconnectJitterTLS),
		// An outpost behind a WAN outage keeps trying for as long as it runs:
		// a connection that gave up would leave the outpost running and its
		// spool never shipping again until a restart lost it (#454).
		nats.MaxReconnects(-1),
		// Nothing sent during an outage is buffered to send after it: such a
		// request fails at once and the spool holds it. With no buffer
		// across a reconnect a batch is never sent behind one that failed
		// (the spool has one in flight in any case, so a transition-only
		// property series sees its batches in order). The heartbeat is
		// loss-tolerant by design.
		nats.ReconnectBufSize(-1),
	)...)
}

// jitteredAckBackoff is the spool's wait before the attempt-th retry of a send
// no server acked: collection.AckBackoff, jittered so outposts that failed
// together do not retry together.
func jitteredAckBackoff(attempt int) time.Duration {
	return collection.AckBackoff(attempt, rand.Float64())
}

// pullWorklist runs the worklist request-reply and decodes the reply. The
// request states the outpost's budget, so the server drops a pull it reaches only
// after the outpost stopped waiting (#1577); a reply the server refused is an
// error, never an empty worklist.
func pullWorklist(ctx context.Context, nc *nats.Conn, name string, gate *releaseGate) (collection.WorklistReply, error) {
	rctx, cancel := context.WithTimeout(ctx, worklistTimeout)
	defer cancel()
	req := nats.NewMsg(collection.WorklistSubject(name))
	req.Header.Set(collection.WorklistTimeoutHeader, worklistTimeout.String())
	req.Header.Set(collection.ReleaseHeader, gate.own)
	msg, err := nc.RequestMsgWithContext(rctx, req)
	if err != nil {
		return collection.WorklistReply{}, fmt.Errorf("outpost: pull worklist: %w", err)
	}
	gate.observe(msg.Header.Get(collection.ServerReleaseHeader))
	reply, err := collection.DecodeWorklistReply(msg.Header, msg.Data)
	if err != nil {
		return collection.WorklistReply{}, fmt.Errorf("outpost: pull worklist: %w", err)
	}
	return reply, nil
}

// pullBackoff is the wait before the attempt-th retry of a failed pull: the
// base doubled each attempt up to the cap, jittered by rnd (in [0, 1)) over
// its upper half, so a fleet that failed together does not retry together.
func pullBackoff(attempt int, rnd float64) time.Duration {
	d := pullBackoffCap
	if attempt >= 1 && attempt <= 32 {
		d = min(pullBackoffBase<<(attempt-1), pullBackoffCap)
	}
	return d/2 + time.Duration(rnd*float64(d/2))
}

// jitterInterval is every spread by rnd (in [0, 1)) across ten percent either
// side, so outposts started together do not pull together.
func jitterInterval(every time.Duration, rnd float64) time.Duration {
	return time.Duration(float64(every) * (0.9 + 0.2*rnd))
}

// firstWorklist pulls the outpost's first worklist, retrying a failure on
// backoff until one arrives or ctx ends (false, nil), so a server that is
// still starting, or busy with the rest of the fleet, never ends the outpost
// (#1577). once tries one pull and returns its error: a one-shot run reports
// its failure rather than waiting on it. Each pull, served or refused, is
// tallied on self toward the window's worklist pull loss, as every later pull
// is (#1868, #1882).
func firstWorklist(ctx context.Context, pull func(context.Context) (collection.WorklistReply, error), once bool, logger *slog.Logger, self *outpostReport) (collection.WorklistReply, bool, error) {
	for attempt := 1; ; attempt++ {
		wl, err := pull(ctx)
		if err == nil {
			self.worklistPulled(false)
			return wl, true, nil
		}
		if once {
			return collection.WorklistReply{}, false, err
		}
		if ctx.Err() != nil {
			return collection.WorklistReply{}, false, nil
		}
		self.worklistPulled(true)
		wait := pullBackoff(attempt, rand.Float64())
		logger.Warn("first worklist pull failed, retrying", "facility", "collection",
			"attempt", attempt, "retry_in", wait.String(), "error", err.Error())
		if !sleepCtx(ctx, wait) {
			return collection.WorklistReply{}, false, nil
		}
	}
}

// awaitFirstWorklist runs first on its own goroutine and calls tick every
// interval until it returns, then returns what it did. first must return once
// its context ends; tick runs on the caller's goroutine, never beside another
// tick.
func awaitFirstWorklist(every time.Duration, first func() (collection.WorklistReply, bool, error), tick func()) (collection.WorklistReply, bool, error) {
	type result struct {
		wl  collection.WorklistReply
		ok  bool
		err error
	}
	done := make(chan result, 1)
	go func() {
		wl, ok, err := first()
		done <- result{wl, ok, err}
	}()
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		select {
		case r := <-done:
			return r.wl, r.ok, r.err
		case <-ticker.C:
			tick()
		}
	}
}

// pullWorklists pulls the outpost's worklist every interval, jittered, until ctx
// ends, handing each one to out in place of any the loop has not taken. A
// nudge (#1945) pulls at once, but never sooner than nudgeGap after the last
// pull, so a burst of changes costs at most one pull per gap. A failed pull
// is logged with the running count and retried on backoff, which a nudge does
// not cut short; the outpost runs the worklist it has meanwhile (#1577). Each
// pull, served or refused, is tallied on self toward the window's worklist
// pull loss (#1868).
func pullWorklists(ctx context.Context, nc *nats.Conn, name string, gate *releaseGate, every time.Duration, nudges <-chan struct{}, logger *slog.Logger, self *outpostReport, out chan collection.WorklistReply) {
	attempt, failures := 0, 0
	var earliest time.Time
	for wait := jitterInterval(every, rand.Float64()); ; {
		woken := nudges
		if attempt > 0 {
			woken = nil
		}
		if !waitPull(ctx, wait, woken, earliest) {
			return
		}
		earliest = time.Now().Add(nudgeGap)
		next, err := pullWorklist(ctx, nc, name, gate)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			self.worklistPulled(true)
			attempt++
			failures++
			wait = pullBackoff(attempt, rand.Float64())
			logger.Warn("worklist pull failed, the outpost keeps its last worklist", "facility", "collection",
				"attempt", attempt, "retry_in", wait.String(), "failures", failures, "error", err.Error())
			continue
		}
		self.worklistPulled(false)
		attempt = 0
		wait = jitterInterval(every, rand.Float64())
		// Only this goroutine sends, so once a stale worklist is taken back
		// the send cannot block.
		select {
		case <-out:
		default:
		}
		out <- next
	}
}

// resendAfterOverflow answers a spool overflow: a batch dropped at its cap may
// have carried a transition the outpost remembers as sent, so it sends current
// state again (ADR-0453, point 4). The polls forget what they landed, and their
// next run says it (the property lane's transition guard keeps an unchanged
// value from landing twice); the held sessions, which say a change only when
// it happens, republish their state, auth verdict and listener faults now
// (#1213). Without an overflow nothing is resent.
func resendAfterOverflow(spool *telemetrySpool, coll *collector, sched *pollSchedule, sessions *sessionManager) {
	if !spool.takeOverflow() {
		return
	}
	coll.forgetTransitions()
	sched.forgetOccurrences()
	sessions.resync()
}

// nudgeGap is the least time between two worklist pulls a nudge starts
// (#1945): a burst of changes is answered by one pull per gap, the last
// change in it never later than a gap behind.
const nudgeGap = 200 * time.Millisecond

// nudge records that the worklist changed, without blocking: nudges is
// buffered to one, so any number arriving before the pull loop looks leave
// one pending.
func nudge(nudges chan<- struct{}) {
	select {
	case nudges <- struct{}{}:
	default:
	}
}

// waitPull waits for the next worklist pull: d elapsing, or a nudge, which
// then waits until earliest if that is still ahead. A nil nudges waits out d.
// It reports false when ctx ends first.
func waitPull(ctx context.Context, d time.Duration, nudges <-chan struct{}, earliest time.Time) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	case <-nudges:
		if gap := time.Until(earliest); gap > 0 {
			return sleepCtx(ctx, gap)
		}
		return ctx.Err() == nil
	}
}

// sleepCtx waits d, or until ctx ends, and reports whether d elapsed.
func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// publishSelf drains the outpost's captured log records and hands them to the
// spool, with the outpost's self-report samples, as one task-less telemetry
// batch on the outpost's own subject: the ingest consumer lands the lines in
// outpost_log (ADR-0066, #589) and the samples on the outpost's platform component
// (#1625). The spool holds a batch the stream has not acked, so a drained
// line survives a publish outage up to the spool's cap (#454). It
// deliberately does not log its own failure, since emitting from the drain
// path would feed the buffer it just emptied.
func publishSelf(out *telemetrySpool, name string, sink *logSink, self []*ogv1.MetricSample) {
	recs, dropped := sink.drainCounted()
	if dropped > 0 {
		// The lines the buffer dropped are the outpost hop's loss (#1692): the
		// batch below is the first to carry the count.
		out.lost(delivery.SelfLogOverflow, map[delivery.Kind]int{delivery.Log: dropped})
	}
	ev := selfLogBatch(name, recs)
	if len(self) > 0 {
		if ev == nil {
			ev = &ogv1.TelemetryBatch{OutpostId: name}
		}
		ev.OutpostSelf = &ogv1.OutpostSelf{Metrics: self}
	}
	if ev == nil {
		return
	}
	_ = out.send(ev)
}

// publishHeartbeat sends one liveness heartbeat on the outpost's own subject.
func publishHeartbeat(nc *nats.Conn, cfg Config) error {
	name := cfg.Name
	b, err := json.Marshal(collection.Heartbeat{Outpost: name, At: time.Now().UTC(), Version: cfg.Version})
	if err != nil {
		return fmt.Errorf("outpost: encode heartbeat: %w", err)
	}
	if err := nc.Publish(collection.HeartbeatSubject(name), b); err != nil {
		return fmt.Errorf("outpost: publish heartbeat: %w", err)
	}
	return nil
}
