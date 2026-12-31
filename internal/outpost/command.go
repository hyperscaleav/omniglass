package outpost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand"
	"strconv"
	"time"

	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/nats-io/nats.go"
)

// The outpost side of the command wire (#815): pull the pending queue (a
// request-reply mirroring the worklist), actuate each delivery over its
// transport, and report the outcome on the status subject. Delivery is
// at-least-once, so execution is idempotent per command id: `executed`
// remembers each command's outcome, and a redelivery repeats the report without
// touching the device again.

// commandMemoryTTL bounds how long a command's remembered outcome is kept. The
// server's delivery window is deliveryTTL (storage.CommandDeliveryWindow, 10
// minutes); once
// a command can no longer be redelivered its remembered outcome is dead weight,
// so the map is pruned past a margin over that window rather than growing for the
// life of the run.
const commandMemoryTTL = 15 * time.Minute

// commandOutcome is a remembered execution: the failure story (empty on success)
// and when it was recorded, so a stale entry can be pruned.
type commandOutcome struct {
	outcome string
	reply   string
	// unanswered is collection.CommandStatus.Unanswered.
	unanswered bool
	at         time.Time
}

// pruneCommandMemory drops outcomes older than commandMemoryTTL: they can no
// longer be redelivered, so keeping them only grows the map over a long run.
func pruneCommandMemory(executed map[int64]commandOutcome, now time.Time) {
	for id, o := range executed {
		if now.Sub(o.at) > commandMemoryTTL {
			delete(executed, id)
		}
	}
}

// commandState is what the command loop carries from one tick to the next:
// each command's remembered outcome (the idempotence a redelivery relies on),
// and whether the last pull failed, so a pull that keeps failing is logged on
// the transition, not on every tick.
type commandState struct {
	executed map[int64]commandOutcome
	// held is each command this process was first handed and has not run
	// yet, so its later delivery is still the first run (#4253).
	held        map[int64]time.Time
	pullFailing bool
	// refused is the reason the last pull was refused, logged when it changes.
	refused string
	// started says a server has handed back what this outpost ran before it
	// started, which it asks for until one answers (#4335).
	started bool
}

func newCommandState() *commandState {
	return &commandState{executed: map[int64]commandOutcome{}, held: map[int64]time.Time{}}
}

// runCommands runs one pull-execute-report cycle. A pull failure is counted
// on the outpost's report (#1626), and logged at WARN on the transition into
// failing and at INFO on the first pull that succeeds after (#1630), never on
// every tick: the next tick re-pulls and the server redelivers, but an outpost
// that cannot reach its queue leaves every command it carries to time out,
// and its log must say why. A pull reply it cannot parse is counted as a
// failed pull and logged at WARN every time, as is a report it cannot encode
// or publish; a lost report is survivable, since the redelivered command
// finds its outcome remembered. Each command waits for its endpoint's lane on
// pool, ahead of the scheduled tasks queued there (#1634), so it never talks
// to a device a poll is talking to; a nil pool runs it at once.
// A delivered command's settle watch (#2891) is armed after it may have run, on the
// dispatcher (watch, nil for none), so the poll that emits its target reads
// fast while it is unsettled; the outpost learns nothing of settlement, so
// each watch reads for the window it carries, counted on this outpost's clock.
func runCommands(ctx context.Context, nc *nats.Conn, name, release string, runner *collection.Runner, sessions *sessionManager, pool *lanePool, st *commandState, self *outpostReport,
	watch func(w collection.SettleWatch)) {
	if cmds, ok := pullCommands(ctx, nc, name, release, sessions, st, self); ok {
		runPulled(ctx, nc, name, cmds, runner, sessions, pool, st, watch)
	}
}

// pullCommands is runCommands' pull: the commands to run now, false when the
// pull failed. An outpost's first pull also brings back the commands it ran
// before it started, which it lists with its readings again.
func pullCommands(ctx context.Context, nc *nats.Conn, name, release string, sessions *sessionManager, st *commandState, self *outpostReport) ([]collection.CommandDelivery, bool) {
	now := time.Now()
	pruneCommandMemory(st.executed, now)
	for id, at := range st.held {
		if now.Sub(at) > commandMemoryTTL {
			delete(st.held, id)
		}
	}
	req := nats.NewMsg(collection.CommandSubject(name))
	req.Header.Set(collection.ReleaseHeader, release)
	if !st.started {
		req.Data, _ = json.Marshal(collection.CommandPull{Started: true})
	}
	msg, err := nc.RequestMsg(req, worklistTimeout)
	if err != nil {
		self.commandPullFailed()
		if !st.pullFailing {
			slog.Warn("command pull failed", "facility", "command", "outpost", name, "error", err.Error())
		}
		st.pullFailing = true
		return nil, false
	}
	var reply collection.CommandPullReply
	if err := json.Unmarshal(msg.Data, &reply); err != nil {
		self.commandPullFailed()
		slog.Warn("command pull reply could not be parsed", "facility", "command", "outpost", name, "error", err.Error())
		return nil, false
	}
	if reply.Refused != "" {
		self.commandPullFailed()
		if st.refused != reply.Refused {
			slog.Warn("command pull refused", "facility", "command", "outpost", name, "reason", reply.Refused)
		}
		st.pullFailing, st.refused = true, reply.Refused
		return nil, false
	}
	if st.pullFailing {
		slog.Info("command pull recovered", "facility", "command", "outpost", name)
		st.pullFailing, st.refused = false, ""
	}
	st.started = !reply.RanUnread
	commandRunsOf(sessions).relist(reply.Ran)
	return reply.Commands, true
}

// runPulled is runCommands' other half: it runs and reports each command a
// pull handed out.
func runPulled(ctx context.Context, nc *nats.Conn, name string, cmds []collection.CommandDelivery, runner *collection.Runner, sessions *sessionManager, pool *lanePool, st *commandState,
	watch func(w collection.SettleWatch)) {
	now := time.Now()
	for _, d := range cmds {
		if commandWaits(d, sessions) {
			if !d.Redelivery {
				st.held[d.ID] = now
			}
			continue
		}
		o, done := st.executed[d.ID]
		outcome, reply, unanswered := o.outcome, o.reply, o.unanswered
		if !done {
			reply, outcome, unanswered = deliverOnLane(ctx, runner, d, sessions, pool)
			// A delivery this process never held may have run before a
			// restart, so failing now proves nothing (#4253).
			if d.Redelivery && st.held[d.ID].IsZero() && outcome != "" {
				unanswered = true
			}
			delete(st.held, d.ID)
			st.executed[d.ID] = commandOutcome{outcome: outcome, reply: reply, unanswered: unanswered, at: now}
			if outcome == "" {
				slog.Info("command actuated", "facility", "command", "command", d.ID, "type", d.CommandType)
			} else {
				slog.Warn("command failed", "facility", "command", "command", d.ID, "type", d.CommandType, "error", outcome)
			}
		}
		// Fast reads start, and readings list it, whenever the command may have
		// run (#4253, #4335).
		if outcome == "" || unanswered {
			commandRunsOf(sessions).ran(d.ID, d.SettleMs)
			if watch != nil {
				for _, w := range d.Watch {
					watch(w)
				}
			}
		}
		report, err := json.Marshal(collection.CommandStatus{ID: d.ID, Error: outcome, Reply: reply, Unanswered: &unanswered, ListsRuns: d.SettleMs > 0})
		if err != nil {
			slog.Warn("command report could not be encoded", "facility", "command", "outpost", name, "command", d.ID, "error", err.Error())
			continue
		}
		if err := reportCommandStatus(ctx, nc, name, report, commandReportTimeout, rand.Float64); err != nil {
			slog.Warn("command report not acknowledged, the command will be reported again when it is redelivered", "facility", "command", "outpost", name, "command", d.ID, "error", err.Error())
		}
	}
}

// The command report's retry (#3303): each attempt waits commandReportTimeout
// for a server's word that the report is recorded, and a report no server has
// answered is sent again on a jittered backoff for up to commandReportBudget.
// Vars so a test can shorten them. A report still unacknowledged after the
// budget is not lost: the command stays unstamped on the server, which
// redelivers it within its window, and the outpost, which remembers its
// outcome, reports it again without touching the device.
var (
	commandReportTimeout = 5 * time.Second
	commandReportBudget  = 30 * time.Second
)

// reportCommandStatus sends one command's report as a request and waits,
// attemptTimeout at a time, for the server's word that it recorded it, sending it again, backing off with
// jitter (rnd in [0, 1)), until a server answers, the server refuses it for
// good, the budget is spent or ctx ends. The server's recording is idempotent
// on the command id, so a report that was recorded but whose reply was lost, or
// that reaches a second server, changes nothing the second time.
func reportCommandStatus(ctx context.Context, nc *nats.Conn, name string, report []byte, attemptTimeout time.Duration, rnd func() float64) error {
	deadline := time.Now().Add(commandReportBudget)
	var last error
	for attempt := 1; ; attempt++ {
		actx, cancel := context.WithTimeout(ctx, attemptTimeout)
		msg := nats.NewMsg(collection.CommandStatusSubject(name))
		msg.Data = report
		reply, err := requestUnlessDropped(actx, nc, msg)
		cancel()
		if err == nil {
			err = collection.AckResult(reply.Data)
		}
		if err == nil || errors.Is(err, collection.ErrAckRefused) {
			return err
		}
		last = err
		wait := collection.AckBackoff(attempt, rnd())
		if ctx.Err() != nil || time.Now().Add(wait).After(deadline) {
			return last
		}
		select {
		case <-ctx.Done():
			return last
		case <-time.After(wait):
		}
	}
}

// commandLane is the lane a command runs on: its endpoint's.
func commandLane(d collection.CommandDelivery) string {
	if d.EndpointID != "" {
		return d.EndpointID
	}
	return "command:" + strconv.FormatInt(d.ID, 10)
}

// deliverOnLane actuates one delivery on its endpoint's lane (#1249), as
// operator work ahead of the scheduled tasks queued there and never beside
// another request to the endpoint, and waits for it. With no pool it
// actuates directly.
func deliverOnLane(ctx context.Context, runner *collection.Runner, d collection.CommandDelivery, sessions *sessionManager, pool *lanePool) (reply, outcome string, unanswered bool) {
	// Noted here, on the lane, so the next poll the lane takes lists it.
	runs := commandRunsOf(sessions)
	actuate := func() {
		runs.sending(d.ID, d.SettleMs)
		reply, outcome, unanswered = executeDelivery(ctx, runner, d, sessions)
		if outcome == "" || unanswered {
			runs.ran(d.ID, d.SettleMs)
		} else {
			runs.refused(d.ID)
		}
	}
	if pool == nil {
		actuate()
		return reply, outcome, unanswered
	}
	pool.do(commandLane(d), laneOperator, actuate)
	return reply, outcome, unanswered
}

// commandWaits reports a command that waits a tick: an http command whose
// endpoint's stream is making its first attempt under this fingerprint
// (#1038) waits for the stream's verdict rather than sending the credential
// beside it, and the server redelivers it.
func commandWaits(d collection.CommandDelivery, sessions *sessionManager) bool {
	return driver.IsHTTP(d.Transport) && sessions.streamPending(d.EndpointID)
}

// executeDelivery actuates one rendered command over its transport, returning
// the device's reply, the failure story (empty on success), and whether that
// failure is an answer that never came (collection.AnswerLost). A command on
// an endpoint the outpost holds a session for rides that session (#817), its
// answer picked by the binding's reply shape; with none held it falls back
// to a throwaway connection, unless the command is session-only (#1049), when
// it fails rather than skip the auth step. Any answer from the device counts as an
// actuation; whether the device DID it is settlement's judgment, made on the
// server from the reply (when the binding settles from the response) or from
// what is observed next.
func executeDelivery(ctx context.Context, runner *collection.Runner, d collection.CommandDelivery, sessions *sessionManager) (reply, outcome string, unanswered bool) {
	if c, closed := sessions.consult(d.EndpointID, rungResponsive, true); closed {
		// A closed gate (#1056 ruling, #1650, #1651) fails the command fast
		// with its most causal reason on every path, never a dial the gate
		// says will not land. Asked here, as the endpoint's lane takes the
		// command, so a command queued behind a reboot reads the reboot.
		return "", commandRefusal(c), false
	}
	if d.Disruptive {
		// A disruptive command (#1651) closes the gate of every endpoint of
		// its component on this outpost before it goes out, so nothing the
		// dispatcher starts meanwhile reads the device going down as a
		// failure. A send that fails leaves the gates closed: the device may
		// still have acted, and each reopens on its first up verdict after
		// the quiet period, or at the hold backstop.
		sessions.disrupt(d)
	}
	switch {
	case driver.IsHTTP(d.Transport):
		return executeHTTP(ctx, runner, d, sessions)
	case d.Transport == "udp":
		// A datagram from the endpoint's own socket (#1037), re-sent only
		// as often as the binding declares: a command sent twice may act
		// twice, so by default a lost reply fails it.
		sock := sessions.datagramOf(d.EndpointID)
		if sock == nil {
			return "", "outpost: no udp socket is bound for endpoint " + d.EndpointID + ": " + sessions.datagramRefusal(d.EndpointID), false
		}
		ans, err := sock.Exchange(ctx, d.Line, d.Reply, sessions.datagramTimeout(d.EndpointID), d.Retries)
		if terr, ok := collection.AsTerminal(err); ok {
			sessions.refuseOver(d.Transport, d.EndpointID, sessions.currentFingerprint(d.EndpointID), terr)
			return "", err.Error(), collection.AnswerLost(err)
		}
		var refused *collection.RefusedError
		if errors.As(err, &refused) {
			return refused.Line, err.Error(), collection.AnswerLost(err)
		}
		if err != nil {
			return "", err.Error(), collection.AnswerLost(err)
		}
		return ans.Line, "", false
	case collection.IsLineTransport(d.Transport):
		if held := sessions.lookup(d.EndpointID); held != nil {
			line, shape := d.Line, d.Reply
			if driver.IsWebSocket(d.Transport) {
				// The frame takes a fresh id when its reply correlates
				// (#1034): minted here, at execute, so a redelivery never
				// reuses one.
				var err error
				if line, shape, err = d.Reply.Correlated(d.Line, driver.MintCorrelation()); err != nil {
					return "", err.Error(), false
				}
			}
			reply, err := held.Exchange(ctx, line, shape, 0)
			var refused *collection.RefusedError
			if errors.As(err, &refused) {
				// The device answered with its refusal: the execution error
				// carries its text, and the reply carries it too. One that
				// may answer an earlier line proves nothing (#4253).
				return refused.Line, err.Error(), collection.AnswerLost(err)
			}
			if err != nil {
				return "", err.Error(), collection.AnswerLost(err)
			}
			return reply, "", false
		}
		if d.SessionOnly || d.Transport != "tcp" {
			// The command rides the held session or fails: a throwaway
			// connection would skip the auth step (#1049).
			return "", "outpost: no session is held for endpoint " + d.EndpointID + ", and its commands ride only a held session", false
		}
		if runner.Line == nil {
			return "", "outpost: no line actuator wired", false
		}
		if d.Target == "" {
			return "", "outpost: command delivery carries no target", false
		}
		reply, err := runner.Line.Exchange(ctx, d.Target, d.Line, 0)
		if err != nil {
			return "", err.Error(), collection.AnswerLost(err)
		}
		if d.Reply.Fails(reply) {
			return reply, (&collection.RefusedError{Request: d.Line, Line: reply}).Error(), false
		}
		return reply, "", false
	default:
		return "", "outpost: no actuator for transport " + d.Transport, false
	}
}

// commandBodyCap bounds an http command's answer: a reply is read to settle
// the command and travels back on the status subject, so it is a small
// document, never a page.
const commandBodyCap = 64 << 10

// executeHTTP actuates an http command (#902): its rendered request, the
// endpoint's credential applied by the scheme its worklist delivered (the
// delivery never carries one), over plain http or the https trust its probe
// and polls share. The answer is judged by the same status table a poll is:
// a refused credential or certificate gates the endpoint, and the reply (the
// answer's body, scrubbed of the credential) goes back for the server to
// settle from.
func executeHTTP(ctx context.Context, runner *collection.Runner, d collection.CommandDelivery, sessions *sessionManager) (reply, outcome string, unanswered bool) {
	if d.Request == nil {
		return "", "outpost: the http command delivery carries no request", false
	}
	if runner.HTTPFetch == nil {
		return "", "outpost: no http actuator wired", false
	}
	if gt, gated := sessions.refusedAt(d.EndpointID, rungAuthenticated); gated {
		// Every http request carries the credential, so a refused one holds
		// the command too (#1056 ruling), as it holds the poll.
		return "", "outpost: the endpoint is gated: " + gt.refusal().Error(), false
	}
	ep, ok := sessions.httpEndpointOf(d.EndpointID)
	if !ok {
		return "", "outpost: endpoint " + d.EndpointID + " carries no task on this outpost, so no credential or trust for its command", false
	}
	cred, err := driver.ResolveHTTPCredential(ep.session, ep.secrets)
	if err != nil {
		return "", err.Error(), false
	}
	// The credential, the session and the trust are the worklist's, so the
	// address is too: a delivery naming another (the endpoint moved since
	// this outpost last read its worklist) is not sent, so a session opened
	// with one component never rides a request to another.
	target := ep.params.Target
	if d.Target != "" && target != "" && d.Target != target {
		return "", "outpost: the endpoint's address moved since this outpost last read its worklist, so the command was not sent to it", false
	}
	if target == "" {
		target = d.Target
	}
	x := collection.HTTPExchange{Target: target, Request: *d.Request, Credential: cred, Session: ep.session, Timeout: ep.timeout, BodyCap: commandBodyCap,
		State: sessions.httpAuthOf(d.EndpointID, ep.task.Fingerprint)}
	if d.Transport == "https" {
		trust, err := tlsTrustOf(ep.params)
		if err != nil {
			return "", fmt.Sprintf("outpost: %v", err), false
		}
		if trust.Mode == driver.TLSModePin {
			trust.Pin = sessions.certPinOf(ep.task)
		}
		x.TLS = &trust
	}
	// Over a login session (#1114) the command logs in when no session is
	// held, and once more on a lapse, sharing the session the polls keep.
	ans, sx, err := runner.DoHTTP(ctx, x, ep.secrets)
	if err != nil {
		if terr, ok := collection.AsTerminal(err); ok {
			sessions.refuseOver(d.Transport, d.EndpointID, sessions.currentFingerprint(d.EndpointID), terr)
		}
		return "", err.Error(), collection.AnswerLost(err)
	}
	body := collection.Scrub(string(ans.Body), cred, sx.Redact...)
	if judged := collection.JudgeHTTPAnswer(ans, sx); judged != nil {
		if terr, ok := collection.AsTerminal(judged); ok {
			sessions.refuseOver(d.Transport, d.EndpointID, sessions.currentFingerprint(d.EndpointID), terr)
		}
		return body, judged.Error(), collection.AnswerLost(judged)
	}
	return body, "", false
}
