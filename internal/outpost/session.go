package outpost

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/hyperscaleav/omniglass/internal/logline"
	"github.com/hyperscaleav/omniglass/internal/transport"
)

// The outpost's held sessions (#816) and the listeners that live on them
// (#817). An endpoint whose worklist carries a standing listen task over a
// transport with a session dialer gets one held session: the listen tasks
// are what need the connection held, their instantiation commands arm it on
// establish and on every recover, their match rules claim the device's
// pushes, and the endpoint's polls and commands borrow the connection rather
// than dialing. The manager reconciles the held set against every worklist
// pull: a new listen task starts a session, a removed one (or a change to
// what the connection depends on) tears it down, outpost shutdown tears down
// them all. It runs on the run loop's goroutine; what a session's goroutines
// and the dispatcher's workers read back (where to publish, the listeners,
// the held set) sits behind locks.

// sessionHooks is where a session's facts go: its transitions, the samples
// its listeners land, the faults they meet, and the arm conversation.
type sessionHooks struct {
	transition func(taskID, endpoint string, tr collection.SessionTransition)
	auth       func(taskID, endpoint string, v collection.AuthReachability)
	samples    func(taskID string, dps []collection.Sample)
	fault      func(taskID string, err error)
	arm        func(taskID, endpoint, line, reply string, err error)
	// rejection hears an endpoint's endpoint-rejection change (#1056), with
	// the reason the gate holds for (#1110), empty when it knows none.
	rejection func(taskID, endpoint, value, reason string)
	// hostKey hears an ssh host key the session trusted (#1032).
	hostKey func(taskID, endpoint, fingerprint string)
	// certificate hears a tls public key the endpoint trusted on first use
	// (#1035), and republishes it while the server lacks it.
	certificate func(taskID, endpoint, fingerprint string)
	// gateMoved hears a disruptive delivery close its endpoints' gates
	// (#1651), off the run loop: the dispatcher's next pass defers their
	// probes and arms the hold backstop's wake.
	gateMoved func()
}

// sessionConn is what a held connection depends on: the transport, the
// address, the wait, the credentials, the session block (its login and
// terminal replies, #1049), and the arm conversation. A change to any of
// them recycles the session, which is also how a rejected session leaves
// rejected when its credential or address is fixed; anything else (a
// listener's match or emits, re-hashing its task id) keeps the healthy
// connection.
type sessionConn struct {
	transport string
	target    string
	timeout   time.Duration
	arm       string // the instantiation commands, in order, newline-joined
	// identity is a SHA-256 digest over everything the session connects
	// with (#1056 ruling): the transport, address, timeout, the delivered
	// secret values, the driver's session block (its login and terminal
	// declarations) and the arm conversation. A secret rotated in the secret
	// store changes it, so a rejected session leaves rejected on its own; it
	// holds no credential beyond the digest, and is never logged.
	identity string
}

// sessionIdentity digests a session's connection inputs. Map keys marshal
// sorted, so the JSON is canonical.
func sessionIdentity(transport, target string, timeout time.Duration, secrets map[string]map[string]string, ss *driver.SessionSpec, arm, fingerprint string, retry int64) string {
	b, _ := json.Marshal(struct {
		Transport   string                       `json:"transport"`
		Target      string                       `json:"target"`
		Timeout     time.Duration                `json:"timeout"`
		Secrets     map[string]map[string]string `json:"secrets"`
		Session     *driver.SessionSpec          `json:"session"`
		Arm         string                       `json:"arm"`
		Fingerprint string                       `json:"fingerprint"`
		Retry       int64                        `json:"retry"`
	}{transport, target, timeout, secrets, ss, arm, fingerprint, retry})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// routedListener is one listener as the outpost runs it: its listen task and
// its baked function.
type routedListener struct {
	taskID string
	fn     *driver.BakedFunction
}

// sessionWant is one session the worklist asks for: its connection, the
// listen task its transitions publish under (owner and instance bind
// server-side from that task's endpoint, like every other sample), its
// listeners, and the spec's unmatched-line policy.
type sessionWant struct {
	conn      sessionConn
	taskID    string
	endpoint  string
	listeners []routedListener
	policy    string
	// The auth step and the terminal handling (#1049), from the driver's
	// session block with the login rendered against the delivered secrets.
	auth     *collection.SessionAuth
	terminal collection.Classifier
	reprobe  time.Duration
	// retry is the endpoint's :retry counter and fingerprint the server's
	// connection fingerprint (which covers the counter): either moving is
	// a new session identity, so a rejected session dials once more.
	retry       int64
	fingerprint string
	// secrets and session feed the identity digest.
	secrets map[string]map[string]string
	session *driver.SessionSpec
	// hostKey is the ssh pin the worklist delivers; channel shapes the ssh
	// channel (#1032).
	hostKey string
	channel collection.ChannelOptions
	// tls is the handshake a tls endpoint's connections run (#1035): its
	// mode and server name; the pin is the endpoint's own, shared with its
	// probe, and joins at start.
	tls *collection.TLSTrust
}

// holdsSession reports whether a task asks its endpoint's session to be held:
// a standing listen task always does; a driver poll does when its driver
// declares a session (its login cannot run on a throwaway connection) or its
// transport has no stateless line (#1049).
func holdsSession(task collection.TaskSpec) bool {
	if task.Mode == "listen" {
		return true
	}
	return driver.IsBaked(task.Spec) && !driver.IsHTTP(task.Transport) && (task.Session != nil || task.Transport != "tcp")
}

// channelOf reads the line channel the driver declares: the ssh shell or
// exec, and the first ask's banner wait.
func channelOf(ss *driver.SessionSpec) collection.ChannelOptions {
	if ss == nil {
		return collection.ChannelOptions{}
	}
	return collection.ChannelOptions{PTY: ss.PTY, Exec: ss.Exec, ConnectQuiet: ss.ConnectQuietWindow()}
}

// sessionAuthOf renders the driver's session block for one endpoint: the
// login's sends from the delivered secrets. A credential the login needs and
// the worklist did not deliver refuses the session, naming the reference.
func sessionAuthOf(task collection.TaskSpec) (*collection.SessionAuth, error) {
	ss := task.Session
	if driver.IsHTTP(task.Transport) {
		return streamAuthOf(task)
	}
	if driver.IsWebSocket(task.Transport) {
		return upgradeAuthOf(task)
	}
	auth := &collection.SessionAuth{}
	if ss != nil && ss.Login != nil {
		sends, err := ss.Login.Render(task.Secrets)
		if err != nil {
			return nil, err
		}
		d := &collection.LoginDialog{Ready: ss.Login.Ready}
		for i, st := range ss.Login.Steps {
			d.Steps = append(d.Steps, collection.LoginPrompt{Expect: st.Expect, Send: sends[i]})
		}
		auth.Login = d
	}
	if task.Transport == "ssh" {
		// The transport's own credential, from the secret input the driver
		// names: a username with a password or a private key.
		cred := &collection.SSHAuth{}
		if ss != nil && ss.Credential != "" {
			f := task.Secrets[ss.Credential]
			cred.Username, cred.Password, cred.PrivateKey = f["username"], f["password"], f["private_key"]
			if cred.Username == "" || (cred.Password == "" && cred.PrivateKey == "" && auth.Login == nil) {
				return nil, fmt.Errorf("the ssh credential %s needs a username and a password or private_key, and no such credential was delivered", ss.Credential)
			}
		}
		auth.SSH = cred
	}
	if auth.Login == nil && auth.SSH == nil {
		return nil, nil
	}
	return auth, nil
}

// streamAuthOf is an http endpoint's stream as its session's auth step
// (#1038): the stream request, the session block whose scheme or login it
// rides, and the credential resolved from the delivered secrets. The
// endpoint's learned auth, the fetcher, the trust and the resume join at
// start, from the session manager.
func streamAuthOf(task collection.TaskSpec) (*collection.SessionAuth, error) {
	ss := task.Session
	if ss == nil || ss.Stream == nil {
		return nil, fmt.Errorf("an http listener needs the session's stream, and the driver declares none")
	}
	cred, err := driver.ResolveHTTPCredential(ss, task.Secrets)
	if err != nil {
		return nil, err
	}
	return &collection.SessionAuth{HTTP: &collection.HTTPStreamAuth{
		Request: *ss.Stream, Session: ss, Credential: cred, Secrets: task.Secrets,
	}}, nil
}

// upgradeAuthOf is a websocket endpoint's upgrade as its session's auth step
// (#1034): the upgrade request (the root when the driver declares none), the
// session block whose scheme or login it rides, and the credential resolved
// from the delivered secrets. The endpoint's learned auth, the fetcher and
// the trust join at start, as a stream's do.
func upgradeAuthOf(task collection.TaskSpec) (*collection.SessionAuth, error) {
	ss := task.Session
	req := driver.Request{Path: "/"}
	if ss != nil && ss.Upgrade != nil {
		req = *ss.Upgrade
	}
	cred, err := driver.ResolveHTTPCredential(ss, task.Secrets)
	if err != nil {
		return nil, err
	}
	return &collection.SessionAuth{HTTP: &collection.HTTPStreamAuth{
		Request: req, Session: ss, Credential: cred, Secrets: task.Secrets,
	}}, nil
}

// tlsTrustOf reads a tls endpoint's handshake off its params (#1035): the
// mode (empty verifies) and the server name, the target's host. The pin is
// the endpoint's own, joined by the session manager.
func tlsTrustOf(p endpointParams) (collection.TLSTrust, error) {
	mode, err := driver.ParseTLSMode(p.TLSMode)
	if err != nil {
		return collection.TLSTrust{}, fmt.Errorf("tls: %v", err)
	}
	host, _, err := net.SplitHostPort(p.Target)
	if err != nil {
		host = p.Target
	}
	return collection.TLSTrust{Mode: mode, ServerName: host}, nil
}

// desiredSessions derives the held set from a worklist. Pure. A listen task
// over a transport with no session dialer, or carrying no endpoint id (an
// older server), asks for nothing; an endpoint whose params or listen spec
// are unusable is refused by endpoint id with the reason. Every listen task
// on an endpoint shares its one session: transitions publish under the
// lowest task id, the listeners are ordered by function name (the order the
// first claim is offered in, and the arm commands are sent in), and the
// policy is collection-failed when any listener's spec says so.
func desiredSessions(tasks []collection.TaskSpec, dialers map[string]collection.SessionDialer) (map[string]sessionWant, map[string]string) {
	want := map[string]sessionWant{}
	refused := map[string]string{}
	sorted := append([]collection.TaskSpec(nil), tasks...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].ID < sorted[j].ID })
	for _, task := range sorted {
		if !holdsSession(task) || task.EndpointID == "" || dialers[task.Transport] == nil {
			continue
		}
		if _, bad := refused[task.EndpointID]; bad {
			continue
		}
		fn, err := driver.ParseBaked(task.Spec)
		if err != nil {
			refused[task.EndpointID] = fmt.Sprintf("%s task %s: %v", task.Mode, task.ID, err)
			delete(want, task.EndpointID)
			continue
		}
		var listener []routedListener
		if task.Mode == "listen" {
			listener = []routedListener{{taskID: task.ID, fn: fn}}
		}
		if w, held := want[task.EndpointID]; held {
			w.listeners = append(w.listeners, listener...)
			want[task.EndpointID] = w
			continue
		}
		var p endpointParams
		if len(task.EndpointParams) > 0 {
			if err := json.Unmarshal(task.EndpointParams, &p); err != nil {
				refused[task.EndpointID] = fmt.Sprintf("bad endpoint params: %v", err)
				continue
			}
		}
		if p.Target == "" {
			refused[task.EndpointID] = "empty session target"
			continue
		}
		var timeout time.Duration
		if p.Timeout != "" {
			d, err := time.ParseDuration(p.Timeout)
			if err != nil {
				refused[task.EndpointID] = fmt.Sprintf("bad timeout %q: %v", p.Timeout, err)
				continue
			}
			timeout = d
		}
		auth, err := sessionAuthOf(task)
		if err != nil {
			refused[task.EndpointID] = fmt.Sprintf("session auth: %v", err)
			continue
		}
		var trust *collection.TLSTrust
		if transport.UsesTLS(task.Transport) {
			t, err := tlsTrustOf(p)
			if err != nil {
				refused[task.EndpointID] = err.Error()
				continue
			}
			trust = &t
		}
		want[task.EndpointID] = sessionWant{
			conn:        sessionConn{transport: task.Transport, target: p.Target, timeout: timeout},
			secrets:     task.Secrets,
			session:     task.Session,
			taskID:      task.ID,
			endpoint:    task.EndpointName,
			listeners:   listener,
			auth:        auth,
			terminal:    collection.TerminalClassifier(task.Session),
			reprobe:     task.Session.ReprobeInterval(),
			retry:       task.SessionRetry,
			fingerprint: task.Fingerprint,
			hostKey:     task.HostKey,
			channel:     channelOf(task.Session),
			tls:         trust,
		}
	}
	for id, w := range want {
		sort.SliceStable(w.listeners, func(i, j int) bool { return w.listeners[i].fn.Function < w.listeners[j].fn.Function })
		var arm []string
		w.policy = driver.UnmatchedDiscard
		for _, l := range w.listeners {
			arm = append(arm, l.fn.Arm...)
			if l.fn.Unmatched != "" {
				w.policy = l.fn.Unmatched
			}
		}
		w.conn.arm = strings.Join(arm, "\n")
		w.conn.identity = sessionIdentity(w.conn.transport, w.conn.target, w.conn.timeout, w.secrets, w.session, w.conn.arm, w.fingerprint, w.retry)
		w.secrets = nil // the digest is all the identity keeps
		want[id] = w
	}
	return want, refused
}

// listenerRouter is a held connection's Inbound: it offers each inbound line
// to the listeners in order, lands a claimed line's emits as push samples
// under the claiming listen task, and counts what nobody claims.
type listenerRouter struct {
	hooks sessionHooks

	mu        sync.Mutex
	listeners []routedListener
	policy    string
	// logTask is the listen task an unclaimed message lands under when the
	// policy is log (#1145): the endpoint's first listener, so the line is
	// owner-bound to the endpoint's component like any of its samples.
	logTask   string
	faultseen map[string]string // last fault per listen task: one event per change
	// faults is each listen task's current faults, the ones its last claimed
	// line met (none once a line extracts), kept so a resync can say them
	// again (#1213).
	faults    map[string][]error
	unclaimed int
	last      string
	// clamped counts the claimed messages whose payload time was past the
	// clamp window ahead of arrival since the last drain (#1145).
	clamped int
	// windowClaimed and windowUnclaimed count the messages claimed and not
	// since the collection report last drained them (#1369), apart from the
	// per-tick unclaimed count the self-log drains.
	windowClaimed, windowUnclaimed int
}

func newListenerRouter(hooks sessionHooks) *listenerRouter {
	return &listenerRouter{hooks: hooks, faultseen: map[string]string{}, faults: map[string][]error{}, policy: driver.UnmatchedDiscard}
}

// set swaps the listeners and the policy in place (a listener re-hash keeps
// its connection).
func (r *listenerRouter) set(ls []routedListener, policy string) {
	r.mu.Lock()
	r.listeners, r.policy, r.logTask = ls, policy, ""
	if len(ls) > 0 {
		r.logTask = ls[0].taskID
	}
	r.mu.Unlock()
}

// Claim offers a line to the listeners: the first whose match rule picks it
// claims it, and its emits are interpreted at once and published (push, not
// poll). A claimed line whose emits do not extract is a collection-failed
// fault, landed once per change so a repeating push cannot flood the lane.
func (r *listenerRouter) Claim(msg driver.Message) bool {
	r.mu.Lock()
	var claimer *routedListener
	for i := range r.listeners {
		if m := r.listeners[i].fn.Match; m != nil && m.MatchesMessage(msg) {
			claimer = &r.listeners[i]
			break
		}
	}
	if claimer != nil {
		r.windowClaimed++
	}
	r.mu.Unlock()
	if claimer == nil {
		return false
	}
	emitted, faults := claimer.fn.Interpret(msg.Payload(), time.Now().UTC())
	if len(emitted) > 0 && r.hooks.samples != nil {
		dps := samplesOf(emitted)
		if n := clampedCount(dps); n > 0 {
			r.mu.Lock()
			r.clamped += n
			r.mu.Unlock()
		}
		r.hooks.samples(claimer.taskID, dps)
	}
	current := ""
	for _, f := range faults {
		current += f.Error() + "\n"
	}
	r.mu.Lock()
	changed := current != r.faultseen[claimer.taskID]
	r.faultseen[claimer.taskID] = current
	if len(faults) > 0 {
		r.faults[claimer.taskID] = faults
	} else {
		delete(r.faults, claimer.taskID)
	}
	r.mu.Unlock()
	if changed && r.hooks.fault != nil {
		for _, f := range faults {
			r.hooks.fault(claimer.taskID, f)
		}
	}
	return true
}

// resendFaults says each listen task's current faults again (#1213), the
// answer to a spool overflow that may have dropped the batch that carried
// them: Claim says a fault once per change, so without this the server would
// not hear it until the fault changed.
func (r *listenerRouter) resendFaults() {
	if r.hooks.fault == nil {
		return
	}
	r.mu.Lock()
	current := make(map[string][]error, len(r.faults))
	for task, faults := range r.faults {
		current[task] = faults
	}
	r.mu.Unlock()
	for task, faults := range current {
		for _, f := range faults {
			r.hooks.fault(task, f)
		}
	}
}

// Unclaimed counts a message no listener claimed and no exchange was owed:
// a line, or an event named by its event name.
func (r *listenerRouter) Unclaimed(msg driver.Message) {
	last := msg.Data
	if msg.Event != "" {
		last = msg.Event + ": " + msg.Data
	}
	if len(last) > maxUnclaimedShown {
		last = strings.ToValidUTF8(last[:maxUnclaimedShown], "") + "..."
	}
	r.mu.Lock()
	r.unclaimed++
	r.windowUnclaimed++
	r.last = last
	policy, task := r.policy, r.logTask
	r.mu.Unlock()
	if policy == driver.UnmatchedLog && task != "" && r.hooks.samples != nil {
		r.hooks.samples(task, []collection.Sample{unclaimedLogLine(msg, time.Now().UTC())})
	}
}

// unclaimedLogLine is a message no listener claimed, as the log line the log
// policy lands (#1145): the whole message, raw arrival, an event's name kept
// as an attribute, held to the log line's caps.
func unclaimedLogLine(msg driver.Message, at time.Time) collection.Sample {
	var attrs json.RawMessage
	if msg.Event != "" {
		attrs, _ = json.Marshal(map[string]string{"event": msg.Event})
	}
	text, attrs := logline.Cap(logline.Clean(msg.Data), attrs)
	return collection.Sample{Lane: driver.LaneLog, Text: text, IsText: true, Attributes: attrs, TS: at}
}

// maxUnclaimedShown bounds the unclaimed message a log line or a fault names:
// an event's data may be a whole document.
const maxUnclaimedShown = 256

// drainWindow returns and resets the messages claimed and not since the
// collection report last asked (#1369), and whether any listener is armed:
// an endpoint with none receives no pushes to count.
func (r *listenerRouter) drainWindow() (claimed, unclaimed int, listening bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	claimed, unclaimed, listening = r.windowClaimed, r.windowUnclaimed, len(r.listeners) > 0
	r.windowClaimed, r.windowUnclaimed = 0, 0
	return claimed, unclaimed, listening
}

// drain returns and resets the unclaimed count since the last drain, with
// the last such line and the policy that decides what becomes of them.
func (r *listenerRouter) drain() (n int, last, policy string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	n, last, policy = r.unclaimed, r.last, r.policy
	r.unclaimed, r.last = 0, ""
	return n, last, policy
}

// drainClamped returns and resets the count of clamped payload times since
// the last drain.
func (r *listenerRouter) drainClamped() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := r.clamped
	r.clamped = 0
	return n
}

// samplesOf maps interpreted emits to the samples a batch carries.
func samplesOf(emitted []driver.Emitted) []collection.Sample {
	out := make([]collection.Sample, 0, len(emitted))
	for _, e := range emitted {
		out = append(out, collection.FromEmitted(e))
	}
	return out
}

// heldSession is one running session, the connection it was started for,
// its listeners, and where its transitions publish now (updated in place by
// a re-hash).
type heldSession struct {
	conn   sessionConn
	sess   *collection.Session
	router *listenerRouter
	pin    *collection.HostKeyPin
	// certPin is the tls pin the session was started with (#1035): the
	// endpoint's own, which the probe shares.
	certPin *collection.HostKeyPin

	mu       sync.Mutex
	taskID   string
	endpoint string

	// repMu orders the session's publishes: a transition or an auth verdict
	// is recorded and published under it, and a resync (#1213) republishes
	// what was recorded under it, so the older state never follows the newer.
	repMu      sync.Mutex
	transition *collection.SessionTransition // the last transition published
	verdict    *collection.AuthReachability  // the last auth verdict published
}

// report records tr as the session's current state and publishes it.
func (h *heldSession) report(hooks sessionHooks, tr collection.SessionTransition) {
	h.repMu.Lock()
	defer h.repMu.Unlock()
	h.transition = &tr
	if hooks.transition != nil {
		taskID, endpoint := h.publishTo()
		hooks.transition(taskID, endpoint, tr)
	}
}

// reportAuth records v as the session's current auth verdict and publishes it.
func (h *heldSession) reportAuth(hooks sessionHooks, v collection.AuthReachability) {
	h.repMu.Lock()
	defer h.repMu.Unlock()
	h.verdict = &v
	if hooks.auth != nil {
		taskID, endpoint := h.publishTo()
		hooks.auth(taskID, endpoint, v)
	}
}

// resend publishes the state and the auth verdict the session last reported,
// nothing it has not reported yet.
func (h *heldSession) resend(hooks sessionHooks) {
	h.repMu.Lock()
	defer h.repMu.Unlock()
	taskID, endpoint := h.publishTo()
	if h.transition != nil && hooks.transition != nil {
		hooks.transition(taskID, endpoint, *h.transition)
	}
	if h.verdict != nil && hooks.auth != nil {
		hooks.auth(taskID, endpoint, *h.verdict)
	}
}

func (h *heldSession) publishTo() (string, string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.taskID, h.endpoint
}

// sessionManager owns the outpost's held sessions, keyed by endpoint id.
type sessionManager struct {
	dialers map[string]collection.SessionDialer
	hooks   sessionHooks
	// runs is the commands the outpost ran, listed with each reading (#4335).
	runs *commandRuns
	// dials bounds how many of the outpost's sessions dial and handshake at
	// once (#1636), shared by every session it starts; nil is unbounded.
	dials collection.DialSlots
	// mapsMu guards held, certPins, datagrams, datagramRefused and
	// httpEndpoints (#1634): the run loop alone writes them, under the write
	// lock, and the dispatcher's workers read them, under the read lock, while
	// a task runs. The run loop's own reads take no lock.
	mapsMu  sync.RWMutex
	held    map[string]*heldSession
	refused map[string]string // last refusal per endpoint, so it logs once
	// pins carries each ssh endpoint's trusted host key across a session's
	// recycle (a credential edit, a revision), so a key trusted on first use
	// stays the pin while the server does not yet hold it (#1032).
	pins map[string]string
	// gates is the layered gate per endpoint (#1056 ruling); published is
	// the endpoint-rejection each endpoint last published, reasonSent the
	// endpoint-rejection-reason (#1110), and pubTask the task (and endpoint
	// name) it publishes under. The worklist reflects the gate, never its
	// reason, so reasonSent outlives the reflection.
	gates      *gates
	pubMu      sync.Mutex
	published  map[string]string
	reasonSent map[string]string
	pubTask    map[string][2]string
	// certPins is each tls endpoint's public key pin (#1035), one per
	// endpoint and shared by its held session and its probe, so neither
	// trusts a key the other refused. It outlives a session's recycle (a key
	// trusted on first use stays the pin while the server does not yet hold
	// it) and is replaced only when the worklist delivers another pin (an
	// operator's :retry with certificate). Behind mapsMu; the pin itself is
	// safe across goroutines.
	certPins map[string]*collection.HostKeyPin
	// datagrams is each udp endpoint's bound socket (#1037), and
	// datagramRefused the last reason each endpoint has none, so it logs
	// once. Behind mapsMu.
	datagrams       map[string]*heldDatagram
	datagramRefused map[string]string
	// datagramGuarded holds the guard's refusal for an endpoint whose socket
	// the address guard refused, so its request rung reads down with the
	// guard's sentence instead of failing every tick (#3513). Behind mapsMu.
	datagramGuarded map[string]*collection.GuardError
	// datagramResolve resolves a udp endpoint's named target (nil: the
	// system resolver); a seam for tests.
	datagramResolve func(ctx context.Context, network, target string) (*net.UDPAddr, error)
	// leftPushes is the claimed and unclaimed counts of the routers torn
	// down since the collection report last drained them (#1369), by
	// endpoint. Touched on the run loop only.
	leftPushes map[string][2]int
	// httpEndpoints is each http or https endpoint's credential and trust,
	// read off its worklist tasks (#902): what an http command, which the
	// delivery carries without either, actuates with. Behind mapsMu.
	httpEndpoints map[string]httpEndpoint
	// httpAuth is each http endpoint's learned auth (#1114): its cookie
	// jar, its digest challenge and its login session, under the
	// fingerprint it was learned with. Memory only (decision 3 of #1113):
	// dropped when the fingerprint moves, on a terminal refusal, when the
	// endpoint leaves the worklist, and with the process. Behind authMu: a
	// held session's refusal drops it from the session's own goroutine.
	authMu   sync.Mutex
	httpAuth map[string]heldHTTPAuth
	// streamResumes is each http endpoint's stream resume (#1038): the last
	// event id and the ids it landed, carried across a session's recycle
	// (a fingerprint move) so a stream resumes where it left off, dropped
	// when the endpoint leaves the worklist. Touched on the run loop only.
	streamResumes map[string]heldResume
	// httpFetch sends a stream login's steps; nil is the real fetcher.
	httpFetch collection.HTTPFetcher
	// guard is the collection dial guard (nil: none) the manager's own dials
	// run under: a udp socket's target and a stream login's fetcher.
	guard *collection.Guard
	// now is the outpost's clock for a disruption's quiet and hold (#1651):
	// when a disruptive delivery adds disrupted, and what a held session's
	// dial waits on. The wall clock unless a test sets it.
	now func() time.Time
}

// heldResume is an endpoint's stream resume and the target it was learned
// from.
type heldResume struct {
	target string
	resume *collection.StreamResume
}

// heldHTTPAuth is an endpoint's http auth state and the fingerprint it was
// learned under.
type heldHTTPAuth struct {
	fingerprint string
	state       *collection.HTTPAuthState
}

// httpEndpoint is what an http command needs of its endpoint: a task to key
// its pin by, its params (the target, the timeout, the tls mode), and the
// session block and secrets its driver tasks carry.
type httpEndpoint struct {
	task    collection.TaskSpec
	params  endpointParams
	timeout time.Duration
	session *driver.SessionSpec
	secrets map[string]map[string]string
}

// syncHTTPEndpoints reads each http endpoint's credential and trust off the
// worklist: the params any of its tasks carries, the session and secrets its
// driver tasks carry (a probe carries neither).
func (m *sessionManager) syncHTTPEndpoints(tasks []collection.TaskSpec) {
	eps := map[string]httpEndpoint{}
	for _, t := range tasks {
		if !driver.IsHTTP(t.Transport) || t.EndpointID == "" {
			continue
		}
		ep, seen := eps[t.EndpointID]
		if !seen {
			ep.task = t
			_ = json.Unmarshal(t.EndpointParams, &ep.params)
			if d, err := time.ParseDuration(ep.params.Timeout); err == nil {
				ep.timeout = d
			}
		}
		if t.Session != nil {
			ep.session = t.Session
		}
		if len(t.Secrets) > 0 {
			ep.secrets = t.Secrets
		}
		eps[t.EndpointID] = ep
	}
	m.mapsMu.Lock()
	m.httpEndpoints = eps
	m.mapsMu.Unlock()
	// A websocket's upgrade keeps its learned auth too (#1034): its login's
	// session and cookies, under the fingerprint they were learned with.
	authed := map[string]string{}
	for id, ep := range eps {
		authed[id] = ep.task.Fingerprint
	}
	for _, t := range tasks {
		if driver.IsWebSocket(t.Transport) && t.EndpointID != "" {
			authed[t.EndpointID] = t.Fingerprint
		}
	}
	m.authMu.Lock()
	defer m.authMu.Unlock()
	for id, held := range m.httpAuth {
		if fp, ok := authed[id]; !ok || fp != held.fingerprint {
			delete(m.httpAuth, id)
		}
	}
}

// httpAuthOf is the endpoint's http auth state under fingerprint: the one
// held, or a fresh one when none is or the fingerprint moved (a rotated
// secret, a changed login, an operator's :retry), so nothing learned under
// one fingerprint is sent under another. Nil without a session manager.
func (m *sessionManager) httpAuthOf(endpointID, fingerprint string) *collection.HTTPAuthState {
	if m == nil {
		return nil
	}
	m.authMu.Lock()
	defer m.authMu.Unlock()
	if held, ok := m.httpAuth[endpointID]; ok && held.fingerprint == fingerprint {
		return held.state
	}
	s := collection.NewHTTPAuthState()
	s.OnLogin = func(why string) {
		slog.Info("http login", "facility", "session", "endpoint_id", endpointID, "why", why)
	}
	m.httpAuth[endpointID] = heldHTTPAuth{fingerprint: fingerprint, state: s}
	return s
}

// httpEndpointOf is an http endpoint's credential and trust, as the worklist
// last delivered them.
func (m *sessionManager) httpEndpointOf(endpointID string) (httpEndpoint, bool) {
	if m == nil {
		return httpEndpoint{}, false
	}
	m.mapsMu.RLock()
	defer m.mapsMu.RUnlock()
	ep, ok := m.httpEndpoints[endpointID]
	return ep, ok
}

func newSessionManager(dialers map[string]collection.SessionDialer, hooks sessionHooks) *sessionManager {
	m := &sessionManager{dialers: dialers, hooks: hooks, runs: newCommandRuns(), held: map[string]*heldSession{}, refused: map[string]string{}, pins: map[string]string{},
		gates: newGates(), published: map[string]string{}, reasonSent: map[string]string{}, pubTask: map[string][2]string{}, certPins: map[string]*collection.HostKeyPin{},
		datagrams: map[string]*heldDatagram{}, datagramRefused: map[string]string{}, datagramGuarded: map[string]*collection.GuardError{}, httpAuth: map[string]heldHTTPAuth{},
		streamResumes: map[string]heldResume{}, now: time.Now}
	// A new upstream reason is since the manager's clock, so a test that
	// moves the clock moves it too.
	m.gates.clock = func() time.Time { return m.now() }
	return m
}

// settle publishes every endpoint whose upstream reason moved (#1652) and
// wakes the dispatcher, which holds or releases their probes and polls: one
// endpoint's gate moving can close or open every endpoint reached through it.
func (m *sessionManager) settle() {
	moved := m.gates.takeMoved()
	for _, ep := range moved {
		m.syncRejection(ep)
	}
	if len(moved) > 0 && m.hooks.gateMoved != nil {
		m.hooks.gateMoved()
	}
}

// upstreamHeld is whether the endpoint is held by a path upstream (#1652):
// its probes are not run.
func (m *sessionManager) upstreamHeld(endpointID string) bool {
	if m == nil {
		return false
	}
	return m.gates.upstreamHeld(endpointID)
}

// syncCertPins brings each tls endpoint's pin to what the worklist
// delivers: a new endpoint takes the delivered pin (empty before first use),
// a different delivered pin replaces it, a key the outpost learned on first use
// that the worklist does not deliver (a lost publish) is published again, and
// a delivered pin the worklist stops delivering (withdrawn) is forgotten. An
// endpoint that left the worklist forgets its pin.
func (m *sessionManager) syncCertPins(tasks []collection.TaskSpec) {
	delivered := map[string]string{}
	for _, t := range tasks {
		if !transport.UsesTLS(t.Transport) || t.EndpointID == "" {
			continue
		}
		if _, seen := delivered[t.EndpointID]; !seen || t.CertificatePin != "" {
			delivered[t.EndpointID] = t.CertificatePin
		}
	}
	m.mapsMu.Lock()
	for id := range m.certPins {
		if _, ok := delivered[id]; !ok {
			delete(m.certPins, id)
		}
	}
	m.mapsMu.Unlock()
	setPin := func(id string, pin *collection.HostKeyPin) {
		m.mapsMu.Lock()
		m.certPins[id] = pin
		m.mapsMu.Unlock()
	}
	for id, pin := range delivered {
		held := m.certPins[id]
		switch {
		case held == nil, pin != "" && pin != held.Get():
			setPin(id, m.newCertPin(id, pin))
		case pin == "" && held.Get() != "" && !held.Learned():
			// A pin the server delivered and now withdraws (a declared pin
			// the writer ruling retired, ADR-0161): forgotten, so the next
			// connection trusts on first use; a session held under it
			// redials, its pin no longer the endpoint's.
			setPin(id, m.newCertPin(id, ""))
		case pin == "" && held.Get() != "":
			m.publishCertificate(id, held.Get())
		}
	}
}

// newCertPin makes an endpoint's pin; a key it trusts on first use is
// published as tls-certificate under the endpoint's publishing task.
func (m *sessionManager) newCertPin(endpointID, fp string) *collection.HostKeyPin {
	pin := collection.NewHostKeyPin(fp)
	pin.OnTrust = func(fp string) { m.publishCertificate(endpointID, fp) }
	return pin
}

func (m *sessionManager) publishCertificate(endpointID, fp string) {
	if m.hooks.certificate == nil {
		return
	}
	m.pubMu.Lock()
	task := m.pubTask[endpointID]
	m.pubMu.Unlock()
	if task[0] != "" {
		m.hooks.certificate(task[0], task[1], fp)
	}
}

// certPinOf is the tls endpoint's pin the probe shares, or a pin of the
// delivered key alone when the outpost holds none (no session manager).
func (m *sessionManager) certPinOf(task collection.TaskSpec) *collection.HostKeyPin {
	if m != nil {
		m.mapsMu.RLock()
		pin, ok := m.certPins[task.EndpointID]
		m.mapsMu.RUnlock()
		if ok {
			return pin
		}
	}
	return collection.NewHostKeyPin(task.CertificatePin)
}

// syncRejection publishes the endpoint's endpoint-rejection when it differs
// from what it last published (none once its gate lifts), with the reason the
// gate holds for (#1110); and the gate again when only its reason moved (a
// re-probe meeting other words under the same fingerprint, or an adopted
// gate's first refusal of its own), since the worklist never reflects it.
func (m *sessionManager) syncRejection(endpointID string) {
	if m == nil {
		return
	}
	want, reason := m.gates.rejectionOf(endpointID)
	m.pubMu.Lock()
	last, seen := m.published[endpointID]
	moved := !(seen && last == want) && !(!seen && want == rejectionNone)
	if !moved && (reason == "" || reason == m.reasonSent[endpointID]) {
		m.pubMu.Unlock()
		return
	}
	m.published[endpointID] = want
	task := m.pubTask[endpointID]
	if m.hooks.rejection == nil || task[0] == "" {
		m.pubMu.Unlock()
		return
	}
	if want == rejectionNone {
		delete(m.reasonSent, endpointID)
	} else if reason != "" {
		m.reasonSent[endpointID] = reason
	}
	m.pubMu.Unlock()
	m.hooks.rejection(task[0], task[1], want, reason)
}

// dropHTTPAuth forgets what an endpoint's http auth learned.
func (m *sessionManager) dropHTTPAuth(endpointID string) {
	m.authMu.Lock()
	delete(m.httpAuth, endpointID)
	m.authMu.Unlock()
}

// refuse gates an endpoint for a terminal refusal and publishes it.
// fingerprint is the one the refused attempt was made under; a refusal
// from an older one gates nothing.
func (m *sessionManager) refuse(endpointID, fingerprint string, terr *collection.TerminalError) {
	if m == nil {
		return
	}
	m.dropHTTPAuth(endpointID)
	if m.gates.record(endpointID, fingerprint, terr) {
		m.syncRejection(endpointID)
	}
	m.settle()
}

// refuseOver gates an endpoint for a terminal refusal met over a transport,
// at the rung the refusal holds there: over a transport whose rung is a
// request (udp), nothing logs in, so every refusal holds the transport rung.
func (m *sessionManager) refuseOver(transportName, endpointID, fingerprint string, terr *collection.TerminalError) {
	if m == nil {
		return
	}
	// A terminal refusal drops what the endpoint's http auth learned
	// (decision 3 of #1113): the gate holds every request until the
	// fingerprint moves, and the next login starts clean.
	m.dropHTTPAuth(endpointID)
	if m.gates.recordAt(endpointID, fingerprint, terr, rungIn(transportName, terr.Class)) {
		m.syncRejection(endpointID)
	}
	m.settle()
}

// currentFingerprint is the fingerprint the endpoint is connected with now.
func (m *sessionManager) currentFingerprint(endpointID string) string {
	if m == nil {
		return ""
	}
	return m.gates.fingerprintOf(endpointID)
}

// pass lifts an endpoint's gate (its rung passed) and publishes none.
func (m *sessionManager) pass(endpointID string) {
	if m == nil {
		return
	}
	m.gates.clear(endpointID)
	m.syncRejection(endpointID)
	m.settle()
}

// hearPing takes a check's ping into the refusal holding the endpoint's rung.
func (m *sessionManager) hearPing(endpointID string, was gate, p heldPing) (gate, bool) {
	return m.gates.hearPing(endpointID, was, p)
}

// refusedAt is the refused reason that holds rung r for the endpoint, if any.
func (m *sessionManager) refusedAt(endpointID string, r rung) (gate, bool) {
	if m == nil {
		return gate{}, false
	}
	return m.gates.refusedAt(endpointID, r)
}

// holding is the most causal reason that holds the whole endpoint, if any
// (#1650): every reason but a rung-scoped refusal.
func (m *sessionManager) holding(endpointID string) (reason, bool) {
	if m == nil {
		return reason{}, false
	}
	return m.gates.holding(endpointID)
}

// verdict feeds the endpoint's probe verdict to its gate and publishes the
// gate when the verdict moved it.
func (m *sessionManager) verdict(endpointID, taskID string, up bool, at time.Time) {
	if m == nil || endpointID == "" {
		return
	}
	if m.gates.verdict(endpointID, taskID, up, at) {
		m.syncRejection(endpointID)
	}
	m.settle()
}

// disrupt closes the gate of every endpoint a disruptive delivery holds
// (#1651), before the command is sent: disrupted since now, naming the
// command, with the delivery's quiet period and hold backstop. Each is
// published, and the dispatcher is woken to defer their probes.
func (m *sessionManager) disrupt(d collection.CommandDelivery) {
	if m == nil || !d.Disruptive || len(d.HoldEndpoints) == 0 {
		return
	}
	m.gates.disrupt(d.HoldEndpoints, d.CommandType, d.ID, m.now(),
		time.Duration(d.QuietSeconds)*time.Second, time.Duration(d.HoldSeconds)*time.Second)
	for _, ep := range d.HoldEndpoints {
		m.syncRejection(ep)
	}
	slog.Info("disruptive command closed its endpoints' gates", "facility", "command", "command", d.ID,
		"command_type", d.CommandType, "reason", d.HoldReason, "endpoints", d.HoldEndpoints, "quiet_seconds", d.QuietSeconds, "hold_seconds", d.HoldSeconds)
	m.settle()
	if m.hooks.gateMoved != nil {
		m.hooks.gateMoved()
	}
}

// quietUntil is when the endpoint's quiet period ends; false when it is not
// in one at now.
func (m *sessionManager) quietUntil(endpointID string, now time.Time) (time.Time, bool) {
	if m == nil {
		return time.Time{}, false
	}
	return m.gates.quietUntil(endpointID, now)
}

// expireHolds releases every disrupted endpoint whose hold backstop came
// with no up verdict, publishes each, and returns them for the report to
// count (hold-expiry-count).
func (m *sessionManager) expireHolds(now time.Time) []string {
	if m == nil {
		return nil
	}
	var expired []string
	for _, x := range m.gates.expire(now) {
		m.syncRejection(x.endpoint)
		slog.Warn("disrupted endpoint released at its hold backstop with no up verdict", "facility", "command",
			"command", x.source, "endpoint", x.endpoint)
		expired = append(expired, x.endpoint)
	}
	m.settle()
	return expired
}

// nextHoldExpiry is the earliest hold backstop held, for the dispatcher's
// wake.
func (m *sessionManager) nextHoldExpiry() (time.Time, bool) {
	if m == nil {
		return time.Time{}, false
	}
	return m.gates.nextExpiry()
}

// observe takes each endpoint's fingerprint and published rejection off the
// worklist: a gate under another fingerprint lifts, one carried back from
// before a restart is adopted. The network links it carries (#1652) are
// the gates' topology, taken before the endpoints that left are dropped, so an
// adopted upstream reason is derived against them.
func (m *sessionManager) observe(tasks []collection.TaskSpec) {
	// The publishing task is chosen afresh from this worklist (a re-derived
	// driver deletes old task ids, and a sample under one is an orphan).
	pubTask := map[string][2]string{}
	reflected := map[string]string{}
	endpoints, taskIDs := map[string]bool{}, map[string]bool{}
	for _, t := range tasks {
		if t.EndpointID == "" {
			continue
		}
		endpoints[t.EndpointID], taskIDs[t.ID] = true, true
		if cur, ok := pubTask[t.EndpointID]; !ok || t.ID < cur[0] {
			pubTask[t.EndpointID] = [2]string{t.ID, t.EndpointName}
		}
		if _, ok := reflected[t.EndpointID]; !ok {
			reflected[t.EndpointID] = t.Rejection
			m.gates.observe(t.EndpointID, t.Fingerprint, t.Rejection)
			var p endpointParams
			_ = json.Unmarshal(t.EndpointParams, &p)
			m.gates.place(t.EndpointID, p.Target)
		}
	}
	m.gates.topology(topologyOf(tasks), m.now())
	m.gates.retain(endpoints, taskIDs)
	m.gates.route(tasks)
	m.pubMu.Lock()
	m.pubTask = pubTask
	// What the server reflects back is what is published: a gate the outpost
	// holds that the worklist does not reflect (a lost publish) goes out
	// again on every pull until it does, as the trusted host key does.
	m.published = map[string]string{}
	for id, r := range reflected {
		if r != "" {
			m.published[id] = r
		}
	}
	m.pubMu.Unlock()
	for id := range reflected {
		m.syncRejection(id)
	}
	m.settle()
}

// topologyOf is the network links a worklist carries (#1652): each
// endpoint's component, its path upstreams, and whether it has a probe (a
// task that is not a baked poll) to wait for once its upstream opens. Only a
// dependent's task carries its component; an upstream's is read off the edge
// that names it.
func topologyOf(tasks []collection.TaskSpec) upstreamTopology {
	t := upstreamTopology{componentOf: map[string]string{}, edges: map[string][]pathUpstream{}, probed: map[string]bool{}}
	for _, task := range tasks {
		ep := task.EndpointID
		if ep == "" {
			continue
		}
		if task.ComponentID != "" {
			t.componentOf[ep] = task.ComponentID
		}
		if !driver.IsBaked(task.Spec) {
			t.probed[ep] = true
		}
		if _, ok := t.edges[ep]; ok || len(task.PathUpstreams) == 0 {
			continue
		}
		ups := make([]pathUpstream, len(task.PathUpstreams))
		for i, pu := range task.PathUpstreams {
			ups[i] = pathUpstream{component: pu.ComponentID, name: pu.ComponentName, endpoints: pu.EndpointIDs}
			for _, u := range pu.EndpointIDs {
				if _, ok := t.componentOf[u]; !ok {
					t.componentOf[u] = pu.ComponentID
				}
			}
		}
		t.edges[ep] = ups
	}
	return t
}

// reconcile brings the held set to what the worklist asks for.
func (m *sessionManager) reconcile(tasks []collection.TaskSpec) {
	m.observe(tasks)
	m.syncCertPins(tasks)
	m.syncHTTPEndpoints(tasks)
	m.reconcileDatagrams(tasks)
	want, refused := desiredSessions(tasks, m.dialers)
	for id := range m.pins {
		if _, ok := want[id]; !ok {
			delete(m.pins, id)
		}
	}
	for id := range m.streamResumes {
		if _, ok := want[id]; !ok {
			delete(m.streamResumes, id)
		}
	}
	for id, h := range m.held {
		w, ok := want[id]
		// Only a key this outpost learned on first use is carried across a
		// recycle; a delivered pin is the server's, delivered again or not.
		if h.pin != nil && h.pin.Learned() {
			if fp := h.pin.Get(); fp != "" {
				m.pins[id] = fp
			}
		}
		switch {
		case !ok:
			m.teardown(id, h, "its listen task left the worklist")
		case w.conn != h.conn:
			m.teardown(id, h, "its endpoint changed")
		case h.pin != nil && w.hostKey != "" && w.hostKey != h.pin.Get():
			// The operator pinned a different key (a replaced component's,
			// accepted with :retry): the session redials onto it.
			m.teardown(id, h, "its host key pin changed")
		case h.pin != nil && w.hostKey == "" && h.pin.Get() != "" && !h.pin.Learned():
			// The server delivered this pin and now delivers none: it was
			// withdrawn (a declared pin the writer ruling retired, ADR-0161).
			// The outpost forgets it, and the session redials trusting on first
			// use rather than holding a key nobody vouches for.
			delete(m.pins, id)
			m.teardown(id, h, "its host key pin was withdrawn")
		case h.certPin != nil && h.certPin != m.certPins[id]:
			// The endpoint's tls pin was replaced (an operator's :retry with
			// certificate): the session redials onto the new one.
			m.teardown(id, h, "its certificate pin changed")
		case driver.IsHTTP(w.conn.transport) && m.authGated(id) && !h.rejected():
			// A poll or a command met the refusal (#1038): the stream sends
			// the same credential, so it stops too, and restarts rejected
			// under the gate rather than trying once more.
			m.teardown(id, h, "its endpoint's credential was refused")
		default:
			h.mu.Lock()
			h.taskID, h.endpoint = w.taskID, w.endpoint
			h.mu.Unlock()
			h.router.set(w.listeners, w.policy)
			if h.pin != nil && w.hostKey == "" && h.pin.Get() != "" && h.pin.Learned() && m.hooks.hostKey != nil {
				// The worklist delivers no pin: the server never got the key
				// this session trusted on first use (a lost publish). Publish
				// it again; the property lane's transition guard collapses
				// repeats. A delivered pin is never republished as learned.
				m.hooks.hostKey(w.taskID, w.endpoint, h.pin.Get())
			}
		}
	}
	for id, w := range want {
		if _, ok := m.held[id]; ok {
			continue
		}
		m.start(id, w)
	}
	for id, reason := range refused {
		if m.refused[id] != reason {
			slog.Warn("session refused", "facility", "session", "endpoint_id", id, "reason", reason)
		}
	}
	m.refused = refused
}

func (m *sessionManager) start(id string, w sessionWant) {
	hooks := m.hooks
	h := &heldSession{conn: w.conn, taskID: w.taskID, endpoint: w.endpoint, router: newListenerRouter(hooks)}
	h.router.set(w.listeners, w.policy)
	var arm []string
	if w.conn.arm != "" {
		arm = strings.Split(w.conn.arm, "\n")
	}
	if w.auth != nil && w.auth.SSH != nil {
		h.pin = collection.NewHostKeyPin(w.hostKey)
		if w.hostKey == "" {
			// The key this outpost trusted on first use, carried across a recycle.
			h.pin = collection.NewLearnedHostKeyPin(m.pins[id])
		}
		// Every authenticated connection publishes its key: one lost publish
		// must not leave the server without the pin.
		h.pin.OnTrust = func(fp string) {
			if hooks.hostKey == nil {
				return
			}
			taskID, endpoint := h.publishTo()
			hooks.hostKey(taskID, endpoint, fp)
		}
		w.auth.SSH.Pin = h.pin
	}
	var trust *collection.TLSTrust
	if w.tls != nil {
		t := *w.tls
		if t.Mode == driver.TLSModePin {
			t.Pin = m.certPins[id]
			if t.Pin == nil {
				t.Pin = m.newCertPin(id, "")
				m.mapsMu.Lock()
				m.certPins[id] = t.Pin
				m.mapsMu.Unlock()
			}
			h.certPin = t.Pin
		}
		trust = &t
	}
	if w.auth != nil && w.auth.HTTP != nil {
		// The stream shares the endpoint's learned auth with its polls and
		// commands (one login serves all), runs a login's steps over the
		// same trust, and resumes where the endpoint's last stream left off.
		a := *w.auth.HTTP
		a.State = m.httpAuthOf(id, w.fingerprint)
		a.Fetcher = m.httpFetch
		if a.Fetcher == nil {
			a.Fetcher = collection.NewHTTPFetcher(collection.WithGuard(m.guard))
		}
		a.TLS = trust
		// The resume is the endpoint's while it reaches the same component:
		// a new target is another component, whose ids mean nothing here.
		if held, ok := m.streamResumes[id]; !ok || held.target != w.conn.target {
			m.streamResumes[id] = heldResume{target: w.conn.target, resume: collection.NewStreamResume()}
		}
		a.Resume = m.streamResumes[id].resume
		// A refusal a poll or a command met holds the stream's reconnects
		// too, under the same fingerprint.
		a.Gate = func() *collection.TerminalError {
			if gt, ok := m.gates.refusedAt(id, rungAuthenticated); ok {
				return gt.refusal()
			}
			return nil
		}
		w.auth = &collection.SessionAuth{HTTP: &a}
	}
	var rejected *collection.TerminalError
	if gt, ok := m.gates.refusedAt(id, rungAuthenticated); ok {
		// A gate this outpost holds for this fingerprint, or carried back from
		// before a restart: the session starts rejected and dials nothing.
		rejected = gt.refusal()
	}
	h.sess = collection.StartSession(collection.SessionConfig{
		// A disruptive command's quiet period (#1651) holds the dial: a
		// recover after the device drops waits it out.
		Quiet: func() time.Time {
			until, _ := m.gates.quietUntil(id, m.now())
			return until
		},
		Rejected: rejected,
		Target:   w.conn.target,
		Timeout:  w.conn.timeout,
		Dialer:   m.dialers[w.conn.transport],
		Dials:    m.dials,
		Inbound:  h.router,
		Arm:      arm,
		Auth:     w.auth,
		Terminal: w.terminal,
		Reprobe:  w.reprobe,
		Channel:  w.channel,
		TLS:      trust,
		OnAuth: func(v collection.AuthReachability) {
			h.reportAuth(hooks, v)
		},
		OnArm: func(line, reply string, err error) {
			if hooks.arm != nil {
				taskID, endpoint := h.publishTo()
				hooks.arm(taskID, endpoint, line, reply, err)
			}
		},
		OnTransition: func(tr collection.SessionTransition) {
			h.report(hooks, tr)
			switch {
			case tr.State == collection.SessionRejected && tr.Refusal != nil && tr.Refusal != rejected:
				// Not the replay of the refusal the session was started
				// with (that gate is already held, and an adopted one's
				// refusal is the outpost's placeholder, #1110): a refusal met,
				// a re-probe's under the same fingerprint included.
				m.refuse(id, w.fingerprint, tr.Refusal)
			case tr.State == collection.SessionUp && !driver.IsHTTP(w.conn.transport):
				// An http stream coming up proves its own request only; a
				// gate its endpoint's poll or command met stands (#1038).
				m.pass(id)
			}
		},
	})
	m.mapsMu.Lock()
	m.held[id] = h
	m.mapsMu.Unlock()
}

// resync publishes again what each held session last said (#1213): its
// state, its auth verdict, and its listeners' current faults. These go out
// only on a change, so a batch the spool dropped at its cap would leave the
// server showing a session up that went down meanwhile; the run loop calls
// this after an overflow and nowhere else. The batches ride the spool, which
// raises the overflow again if it drops them, so the resend repeats until one
// lands.
func (m *sessionManager) resync() {
	m.mapsMu.RLock()
	held := make([]*heldSession, 0, len(m.held))
	for _, h := range m.held {
		held = append(held, h)
	}
	m.mapsMu.RUnlock()
	for _, h := range held {
		h.resend(m.hooks)
		h.router.resendFaults()
	}
}

func (m *sessionManager) teardown(id string, h *heldSession, why string) {
	h.sess.Close()
	m.mapsMu.Lock()
	delete(m.held, id)
	m.mapsMu.Unlock()
	m.keepPushes(id, h.router)
	taskID, endpoint := h.publishTo()
	slog.Info("session torn down", "facility", "session", "task", taskID, "endpoint", endpoint, "target", h.conn.target, "reason", why)
}

// flushUnclaimed reports, once per housekeeping pass, the inbound lines no
// listener claimed: a self-log with the count and the last, and, when the
// spec's policy is collection-failed, one collection-failed under the
// session's listen task.
func (m *sessionManager) flushUnclaimed() {
	if m == nil {
		return
	}
	m.flushDatagrams()
	for _, h := range m.held {
		taskID, endpoint := h.publishTo()
		if c := h.router.drainClamped(); c > 0 {
			slog.Info("payload time ahead of arrival, landed at arrival", "facility", "collection", "task", taskID, "endpoint", endpoint, "count", c, "window", driver.ClampWindow.String())
		}
		n, last, policy := h.router.drain()
		if n == 0 {
			continue
		}
		slog.Info("unclaimed lines", "facility", "session", "task", taskID, "endpoint", endpoint, "count", n, "last", last, "policy", policy)
		if policy == driver.UnmatchedCollectionFailed && m.hooks.fault != nil {
			m.hooks.fault(taskID, fmt.Errorf("%d inbound lines no listener claimed since the last flush, last: %q", n, last))
		}
	}
}

// reportPushes hands the collection report each held session's and udp
// socket's messages since the last call (#1369): what its listeners claimed
// and did not. An endpoint with no listener armed and nothing unclaimed
// receives no pushes, so it reports none rather than a zero.
func (m *sessionManager) reportPushes(report *collectionReport) {
	if m == nil || report == nil {
		return
	}
	add := func(endpointID string, router *listenerRouter) {
		if router == nil {
			return
		}
		claimed, unclaimed, listening := router.drainWindow()
		if !listening && claimed == 0 && unclaimed == 0 {
			return
		}
		report.pushes(endpointID, claimed, unclaimed)
	}
	for id, h := range m.held {
		add(id, h.router)
	}
	for id, h := range m.datagrams {
		add(id, h.router)
	}
	for id, n := range m.leftPushes {
		report.pushes(id, n[0], n[1])
	}
	clear(m.leftPushes)
}

// keepPushes holds what a router counted that the report has not drained,
// when its session or socket goes (a recycle, a rebind, a removal), so the
// next report still counts it: the counts are the endpoint's, not the
// connection's. A removed endpoint's are dropped when the report finds no
// task for it.
func (m *sessionManager) keepPushes(endpointID string, router *listenerRouter) {
	if router == nil {
		return
	}
	claimed, unclaimed, _ := router.drainWindow()
	if claimed == 0 && unclaimed == 0 {
		return
	}
	if m.leftPushes == nil {
		m.leftPushes = map[string][2]int{}
	}
	n := m.leftPushes[endpointID]
	m.leftPushes[endpointID] = [2]int{n[0] + claimed, n[1] + unclaimed}
}

// streamPending reports an http endpoint whose held stream has made its
// first attempt yet to decide (#1038): its polls wait for the stream's
// verdict, so a credential the stream is about to have refused is not sent
// a second time beside it.
func (m *sessionManager) streamPending(endpointID string) bool {
	if m == nil || endpointID == "" {
		return false
	}
	m.mapsMu.RLock()
	h, ok := m.held[endpointID]
	m.mapsMu.RUnlock()
	if !ok || !driver.IsHTTP(h.conn.transport) {
		return false
	}
	switch st, _ := h.sess.State(); st {
	case "", collection.SessionEstablishing:
		// "" is a session started and not yet running its machine.
		return true
	case collection.SessionRejected:
		// Rejected and its gate not yet recorded: the session reads its
		// state before it reports the refusal that gates the endpoint.
		return !m.authGated(endpointID)
	}
	return false
}

// authGated reports an endpoint gated at the session rung.
func (m *sessionManager) authGated(endpointID string) bool {
	_, ok := m.gates.refusedAt(endpointID, rungAuthenticated)
	return ok
}

// rejected reports a held session that reads rejected.
func (h *heldSession) rejected() bool {
	st, _ := h.sess.State()
	return st == collection.SessionRejected
}

// lookup is the session a poll or a command on endpointID borrows, or nil (a
// nil interface, never a typed nil) when the outpost holds none for it.
func (m *sessionManager) lookup(endpointID string) collection.HeldExchanger {
	if m == nil || endpointID == "" {
		return nil
	}
	m.mapsMu.RLock()
	defer m.mapsMu.RUnlock()
	if h, ok := m.held[endpointID]; ok {
		return h.sess
	}
	return nil
}

// isUp reports whether the outpost holds a session for endpointID that reads up.
func (m *sessionManager) isUp(endpointID string) bool {
	if m == nil || endpointID == "" {
		return false
	}
	m.mapsMu.RLock()
	h, ok := m.held[endpointID]
	m.mapsMu.RUnlock()
	if !ok {
		return false
	}
	st, _ := h.sess.State()
	return st == collection.SessionUp
}

// closeAll tears down every held session: outpost shutdown.
func (m *sessionManager) closeAll() {
	for id, h := range m.held {
		m.teardown(id, h, "outpost shutdown")
	}
	for id, h := range m.datagrams {
		m.closeDatagram(id, h, "outpost shutdown")
	}
}

// sessionSample renders a transition as the session-state property sample:
// the state as the value, the reason as a label, stamped at the transition.
func sessionSample(tr collection.SessionTransition) collection.Sample {
	return collection.Sample{
		Name:   collection.SignalSessionState,
		Text:   string(tr.State),
		IsText: true,
		TS:     tr.At,
		Labels: map[string]string{collection.ReasonLabel: tr.Reason},
	}
}

// sessionSamples renders a transition as what it publishes: session-state,
// and session-reason (#1049), the reason as a property an event rule can
// read (`auth: <device text>` when rejected), since labels do not persist.
func sessionSamples(tr collection.SessionTransition) []collection.Sample {
	return []collection.Sample{sessionSample(tr), {
		Name:   collection.SignalSessionReason,
		Text:   tr.Reason,
		IsText: true,
		TS:     tr.At,
	}}
}

// rejectionSamples renders a gate as what it publishes: endpoint-rejection,
// and endpoint-rejection-reason beside it in the same batch and at the same
// time when the gate knows why it holds (#1110), so an endpoint with no held
// session still says why it was refused. A gate that knows no reason (none,
// or one adopted after a restart) lands alone, leaving the reason on record.
func rejectionSamples(value, reason string, at time.Time) []collection.Sample {
	out := []collection.Sample{{Name: collection.SignalEndpointRejection, Text: value, IsText: true, TS: at}}
	if reason != "" {
		out = append(out, collection.Sample{Name: collection.SignalEndpointRejectionReason, Text: reason, IsText: true, TS: at})
	}
	return out
}

// authSample renders the session's auth verdict as the endpoint-authenticated
// rung (#1049), the ladder's own vocabulary: yes or no, the reason a label.
func authSample(v collection.AuthReachability) collection.Sample {
	verdict := "no"
	if v.Authenticated {
		verdict = "yes"
	}
	return collection.Sample{
		Name:   collection.SignalEndpointAuthenticated,
		Text:   verdict,
		IsText: true,
		TS:     v.At,
		Labels: map[string]string{collection.ReasonLabel: v.Reason},
	}
}
