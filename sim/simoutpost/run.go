package simoutpost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nats-io/nats.go"

	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/outpost"
	"github.com/hyperscaleav/omniglass/sim"
	"github.com/hyperscaleav/omniglass/sim/component"
	"github.com/hyperscaleav/omniglass/sim/impair"
	"github.com/hyperscaleav/omniglass/sim/spec"
	"github.com/hyperscaleav/omniglass/sim/world"
)

// Config is the simulator run mode's configuration. It authenticates as the
// outpost it runs beside, with that outpost's name and enrollment token.
type Config struct {
	ServerURL string
	Name      string
	Token     string
	// PortOffset lifts the profile ports below 1024 by this much, so a
	// simulator without the privilege to bind them can still serve (the
	// outpost's endpoints must target the lifted ports); the rest stay put.
	PortOffset int
	// IdentityDir is the folder the outpost keeps its key and certificate in,
	// which the simulator beside it signs in with too (#1250).
	IdentityDir string
	// Poll is how often the simulator re-pulls its component list; FlushEvery
	// how often it publishes the hits it saw. Zero takes the defaults.
	Poll       time.Duration
	FlushEvery time.Duration
	// Impairments lets the simulator rewrite the firewall and traffic
	// shaping of the network it runs in (it needs NET_ADMIN too). Off by
	// default: run as root on a workstation, it would otherwise reach the
	// host's own network.
	Impairments bool
	// Applier realizes impairments; nil is the kernel's (impair.Netlink).
	Applier applier
	// Pushers are the services on this outpost that send their data themselves
	// (#1743, #3633): each holds the token minted for its user and pushes as its
	// own component, through POST /telemetry:push, a record per system the world
	// says it speaks for. None pushes nothing.
	Pushers []Pusher
	// World is the world this simulator simulates (#2773): the rooms and
	// components the scenario planned, loaded from the world file the lab wrote.
	// With one, the engine holds the lab calendar and the pulled components are
	// placed in rooms; with none there is no calendar and no room, as before.
	World *world.World
	// ClockOffset is how far the simulated world's clock runs ahead of real
	// time (negative: behind), set by a lab test to stand "now" inside a
	// chosen meeting (#2800). Zero is real time. It moves what the simulated
	// world reads, never the cadence this node collects on.
	ClockOffset time.Duration
	// PeerAddr is where this simulator answers the lab's other simulators, and
	// PeerToken the token they share (#3984, PeerAddrEnv). Empty runs alone.
	PeerAddr, PeerToken string
}

// operatorSource is the arbiter source of the impairments an operator set
// through the impairment route, which the pull carries.
const operatorSource = "operator"

// problemBeat is how often the problem executor looks at the calendar between
// pulls: a window opens and closes within it of its time.
const problemBeat = 2 * time.Second

const (
	// DefaultPoll is how often the simulator re-pulls its component list
	// when it is not told otherwise.
	DefaultPoll       = 10 * time.Second
	defaultFlushEvery = time.Second
)

// Run serves the outpost's simulated components until ctx is cancelled: it pulls
// the list, serves what it can, follows changes on every pull without a
// restart, and publishes hits. A component it cannot serve is logged, not
// fatal.
func Run(ctx context.Context, cfg Config) error {
	if cfg.Poll <= 0 {
		cfg.Poll = DefaultPoll
	}
	if cfg.FlushEvery <= 0 {
		cfg.FlushEvery = defaultFlushEvery
	}
	log := slog.Default().With("sim", cfg.Name)

	cat, err := component.Catalog()
	if err != nil {
		return fmt.Errorf("sim: load catalog: %w", err)
	}
	// The simulator may start before its server (a sidecar beside an outpost
	// whose server is still coming up), so it keeps claiming until it can.
	// A refused claim (a wrong name or token) is final; an unreachable
	// server is retried.
	var creds outpost.Credentials
	var refused error
	if err := retryUntil(ctx, time.Second, 30*time.Second, func() error {
		c, err := outpost.SignIn(ctx, outpost.SignInConfig{ServerURL: cfg.ServerURL, Name: cfg.Name, Token: cfg.Token, IdentityDir: cfg.IdentityDir})
		if errors.Is(err, outpost.ErrClaimRejected) {
			refused = err
			return nil
		}
		if err != nil {
			log.Warn("claim failed, retrying", "error", err)
			return err
		}
		creds = c
		return nil
	}); err != nil {
		return err
	}
	if refused != nil {
		return refused
	}
	// Reconnect for as long as it runs: a server restart must not end it.
	nc, err := nats.Connect(creds.NatsURL, append(creds.Options(),
		nats.ReconnectErrHandler(func(_ *nats.Conn, err error) {
			if errors.Is(err, nats.ErrAuthorization) {
				log.Debug("the server refused the simulator's sign-in, the outpost beside it says why", "error", err.Error())
			}
		}),
		nats.IgnoreAuthErrorAbort(),
		nats.CustomInboxPrefix(collection.InboxPrefix(cfg.Name)),
		nats.Name("omniglass-sim-"+cfg.Name),
		nats.MaxReconnects(-1),
		nats.ReconnectWait(2*time.Second),
	)...)
	if err != nil {
		return fmt.Errorf("sim: connect bus at %s: %w", creds.NatsURL, creds.Refused(err))
	}
	defer nc.Close()
	renewing, stopRenewing := context.WithCancel(ctx)
	defer stopRenewing()
	go outpost.KeepRenewed(renewing, creds.Identity, nc, log)

	caps := detectCapabilities(cfg.PortOffset)
	log.Info("simulator connected", "url", creds.NatsURL, "low_ports", caps.LowPorts,
		"net_admin", caps.NetAdmin, "port_offset", caps.PortOffset)

	engine := sim.NewEngineOver(cat)
	installWorld(engine, cfg.World)
	engine.SetClock(sim.Clock{Offset: cfg.ClockOffset})
	if cfg.PortOffset != 0 {
		engine.SetPortMap(sim.PrivilegedPortShift(cfg.PortOffset))
	}
	defer engine.StopAll()
	if cfg.PeerAddr != "" {
		_, port, err := net.SplitHostPort(cfg.PeerAddr)
		if err != nil || cfg.PeerToken == "" {
			return fmt.Errorf("sim: %s needs host:port and %s a value", PeerAddrEnv, PeerTokenEnv)
		}
		stopPeers, err := servePeers(cfg.PeerAddr, cfg.PeerToken, engine)
		if err != nil {
			return err
		}
		defer stopPeers()
		reachPeers(engine, func(outpost string) string {
			return "http://" + net.JoinHostPort(outpost, port)
		}, cfg.PeerToken, time.Now)
	}
	hits := &hitBuffer{}
	engine.SetHitReporter(hits.add)
	ops, err := subscribeOperations(nc, cfg.Name, engine)
	if err != nil {
		return fmt.Errorf("sim: subscribe operations: %w", err)
	}
	defer func() { _ = ops.Unsubscribe() }()

	ap := cfg.Applier
	if ap == nil {
		ap = impair.NewNetlink()
	}
	// A simulator killed without the chance to clear leaves its table and
	// qdisc behind; holding NET_ADMIN, it sweeps them before it starts,
	// impairing or not.
	if caps.NetAdmin {
		if err := ap.Clear(); err != nil {
			log.Warn("could not clear a previous run's impairments", "error", err)
		}
	}
	impairs := newImpairer(ap, cfg.Impairments && caps.NetAdmin)
	if !cfg.Impairments {
		impairs.st.Reason = "impairments are off; run the simulator with --impairments (and NET_ADMIN) to enable them"
	}
	defer impairs.clear()
	// The lab reads what each endpoint observed on request (#1639). The
	// responder runs on the bus's goroutine, so it reads the impaired count
	// the pull loop stores, never the impairer itself.
	var impairedCount atomic.Int64
	obs, err := subscribeObservation(nc, cfg.Name, engine, func() int { return int(impairedCount.Load()) })
	if err != nil {
		return fmt.Errorf("sim: subscribe observation: %w", err)
	}
	defer func() { _ = obs.Unsubscribe() }()

	profileFor := profileIDFor(cat)
	subs := newSubscriber(cfg.ServerURL, cat)
	push, err := startPushers(cat, cfg.ServerURL, cfg.Pushers, cfg.World, sim.Clock{Offset: cfg.ClockOffset})
	if err != nil {
		return err
	}
	defer push.stop()
	if len(cfg.Pushers) > 0 {
		log.Info("pushers started", "pushers", len(cfg.Pushers))
	}
	// The scripted problems on the lab calendar (#2769) are applied by one
	// executor, settled on every pull and on its own beat, so a window opens
	// and closes on the clock and not on the next pull.
	// The impairment arbiter (#2799) is the only writer to the override seam and
	// the impairer: the operator's impairments and the problems each register
	// their wants with it, and settling applies what they resolve to.
	arb := engine.Arbiter()
	arb.SetNet(impairs)
	problems := newProblemExecutor(cfg.World, engine.Calendar(), arb, engine.Now, log)
	warnedDark := false
	settle := func() {
		devs := engine.Components()
		if problems != nil {
			problems.reconcile(devs, impairs.netAdmin)
		}
		net, errs := arb.Settle(devs)
		cutPushes(devs, net)
		for _, err := range errs {
			log.Warn("an impairment did not apply", "error", err)
		}
		// What the declarations darken (an outlet off, a PoE port cut, a
		// pulled cable, a lock-up, #3831) goes dark through the network, so
		// without NET_ADMIN it keeps answering.
		if !impairs.netAdmin && !warnedDark && slices.Contains(arb.Sources(), sim.DeclaredSource) {
			warnedDark = true
			log.Warn("a component has no power, no cable or has locked up but keeps answering: the simulator lacks NET_ADMIN or --impairments")
		}
		impairedCount.Store(int64(len(impairs.status().Impaired)))
	}
	defer func() { arb.Shutdown(engine.Components()) }()
	// A component fault that holds nothing is logged once until it changes.
	lastRefused := ""
	faultLog := func(errs []error) {
		msg := fmt.Sprint(errs)
		if len(errs) > 0 && msg != lastRefused {
			log.Warn("a component fault holds nothing", "errors", msg)
		}
		lastRefused = msg
	}
	hand := handMeetings{base: cfg.World.Calendar()}
	pull := func() {
		list, err := pullList(nc, cfg.Name, caps, push.names())
		if err != nil {
			log.Warn("component list pull failed", "error", err)
			return
		}
		hand.apply(list.Meetings, engine, push.own)
		components := list.Components
		snaps, skips := plan(components, profileFor, cfg.World)
		for _, s := range skips {
			log.Debug("not simulating", "component", s.Name, "reason", s.Reason)
		}
		stored := map[string]impair.Impairment{}
		for _, d := range components {
			if d.Impairment != nil {
				stored[d.ComponentID] = impairmentOf(*d.Impairment)
			}
		}
		broken := map[string]impair.Impairment{}
		for name, imp := range list.Pushers {
			broken[name] = impairmentOf(imp)
		}
		pushFaults := push.impair(broken)
		if err := serveFleet(engine, arb, snaps, stored, func(errs []error) { faultLog(append(errs, pushFaults...)) }); err != nil {
			log.Warn("some components did not start", "error", err)
		}
		settle()
		push.credential(engine.Components())
		if st := impairs.status(); st.Error != "" {
			log.Warn("impairments did not apply", "error", st.Error)
		}
		failed, recovered := subs.reconcile(components, engine.Components())
		for _, err := range failed {
			log.Warn("a webhook subscription did not apply", "error", err)
		}
		for _, what := range recovered {
			log.Info("a webhook subscription applies again", "what", what)
		}
	}
	pull()
	pollT := time.NewTicker(cfg.Poll)
	defer pollT.Stop()
	flushT := time.NewTicker(cfg.FlushEvery)
	defer flushT.Stop()
	problemT := time.NewTicker(problemBeat)
	defer problemT.Stop()
	for {
		select {
		case <-ctx.Done():
			flush(nc, cfg.Name, engine, hits, impairs)
			return nil
		case <-pollT.C:
			pull()
		case <-problemT.C:
			// The calendar's windows and the outlets' cuts (#2915) both move on
			// the clock, not on the next pull.
			if problems != nil || engine.Powered() || engine.CanHang() {
				settle()
			}
		case <-flushT.C:
			flush(nc, cfg.Name, engine, hits, impairs)
		}
	}
}

func pullList(nc *nats.Conn, name string, caps collection.SimCapabilities, pushers []string) (collection.SimlistReply, error) {
	var reply collection.SimlistReply
	req, err := json.Marshal(collection.SimlistRequest{Capabilities: caps, Pushers: pushers})
	if err != nil {
		return reply, err
	}
	msg, err := nc.Request(collection.SimlistSubject(name), req, 5*time.Second)
	if err != nil {
		return reply, err
	}
	return reply, json.Unmarshal(msg.Data, &reply)
}

// flush publishes the hits seen since the last flush with the components being
// served now. It publishes even with no hits, so the server's view of what
// is serving stays current.
func flush(nc *nats.Conn, name string, engine *sim.Engine, hits *hitBuffer, impairs *impairer) {
	drained, dropped := hits.drain()
	if dropped > 0 {
		slog.Warn("hits dropped between flushes", "sim", name, "dropped", dropped)
	}
	st := impairs.status()
	batch := collection.SimHitBatch{Hits: drained, Impairments: &st}
	components := engine.Components()
	for _, d := range components {
		batch.Serving = append(batch.Serving, d.ComponentID)
	}
	batch.Faults = faultsOf(components)
	b, err := json.Marshal(batch)
	if err != nil {
		return
	}
	_ = nc.Publish(collection.SimHitSubject(name), b)
}

// faultsOf is each component's settable state paths held off their defaults, by
// component id; a healthy component is left out (#2462).
func faultsOf(components []*sim.Component) map[string][]collection.SimFault {
	var out map[string][]collection.SimFault
	for _, d := range components {
		fs := d.Faults()
		if len(fs) == 0 {
			continue
		}
		if out == nil {
			out = map[string][]collection.SimFault{}
		}
		for _, f := range fs {
			out[d.ComponentID] = append(out[d.ComponentID], collection.SimFault{Path: f.Path, Value: f.Value, Default: f.Default})
		}
	}
	return out
}

// maxBufferedHits bounds the hits held between flushes: below the server's
// per-batch cap, and at roughly 200 bytes a hit, well inside NATS's default
// 1 MB message limit (a batch over it would be dropped whole).
const maxBufferedHits = 2_000

// hitBuffer collects engine hits between flushes, mapped to the wire shape
// (a component's id is its component id). Beyond maxBufferedHits it counts
// rather than keeps.
type hitBuffer struct {
	mu      sync.Mutex
	hits    []collection.SimHit
	dropped int
}

func (b *hitBuffer) add(h sim.Hit) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.hits) >= maxBufferedHits {
		b.dropped++
		return
	}
	b.hits = append(b.hits, collection.SimHit{
		ComponentID: h.ComponentID, Protocol: h.Protocol, Method: h.Method,
		Path: h.Path, Port: h.Port, Status: h.Status, At: h.At,
	})
}

func (b *hitBuffer) drain() (hits []collection.SimHit, dropped int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	hits, dropped = b.hits, b.dropped
	b.hits, b.dropped = nil, 0
	return hits, dropped
}

// retryUntil calls try until it succeeds or ctx ends, waiting first wait and
// doubling to at most max between attempts.
func retryUntil(ctx context.Context, wait, max time.Duration, try func() error) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if try() == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
		if wait *= 2; wait > max {
			wait = max
		}
	}
}

// detectCapabilities reads what this process may do from the kernel. Where
// the files do not exist (not Linux), it states nothing beyond the offset.
func detectCapabilities(portOffset int) collection.SimCapabilities {
	var capEff uint64
	if b, err := os.ReadFile("/proc/self/status"); err == nil {
		capEff, _ = parseCapEff(string(b))
	}
	unpriv := 1024
	if b, err := os.ReadFile("/proc/sys/net/ipv4/ip_unprivileged_port_start"); err == nil {
		if n, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
			unpriv = n
		}
	}
	return capabilitiesFrom(capEff, unpriv, portOffset)
}

// profileIDFor is the id of the definition that simulates a product, YAML
// profile or Go family: the profile name a snapshot of it carries.
func profileIDFor(cat *spec.Catalog) func(product string) (string, bool) {
	return func(p string) (string, bool) {
		r, ok := cat.ForProduct(p)
		if !ok {
			return "", false
		}
		return r.Definition.ID(), true
	}
}

// serveFleet makes the engine serve snaps under the operator's stored wants. The
// network those wants resolve to goes in before the engine starts a component's
// listeners, so the outpost's first probe after a restart already meets a
// standing impairment and never reads the component healthy once (#2469). Pins and
// the derived wants settle after, on the live components.
//
// The operator's component faults (#3175) are pins, resolved on the live
// components (a fault on the selected input reads which one that is), so they
// join the operator's wants once the engine serves them; refused is told each
// fault that holds nothing and why.
func serveFleet(engine *sim.Engine, arb *sim.Arbiter, snaps []sim.ComponentSnapshot, stored map[string]impair.Impairment, refused func([]error)) error {
	// The components served already keep their fault pins through this first
	// registration, so a pull never makes them newer than a pin another source
	// took since (the arbiter's newest-pin-wins); a new component has its link
	// alone until it is served.
	before, _ := operatorWants(engine.Components(), stored)
	arb.Set(operatorSource, before)
	arb.Admit(snaps)
	err := engine.Sync(snaps)
	wants, errs := operatorWants(engine.Components(), stored)
	arb.Set(operatorSource, wants)
	if refused != nil {
		refused(errs)
	}
	return err
}
