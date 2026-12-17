package evalbench

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/egress"
	"github.com/hyperscaleav/omniglass/internal/notifier"
	"github.com/hyperscaleav/omniglass/internal/notify"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The action rules (#3354). An action rule reacts to the alarms the event
// rules raise and clear: in the transition's own transaction it writes one
// outbox row (a notification) per target, and the outbox worker
// (internal/notifier) later takes each due row and delivers it. The bench
// binds two rules on every alarm transition, so the scripted faults trigger
// them: one to a webhook target whose receiver the bench starts in process,
// and one to a person's inbox, which the transition's own commit delivers
// (the row is written sent). It drives the worker as the server does, a pass
// on its tick, and prices the outbox write (booked apart from the evaluation
// whose transaction it runs in) and the delivery per action; times each
// webhook row from its alarm transition to the receiver; samples the queue's
// depth, with a scripted burst of faults to fill it; and counts the
// deliveries into the correctness digest.
//
// An action rule's only step is notify: there is no command step to bind, so
// a command to a simulated target is not benched (the report says so).

// The names the bench binds the action rules under.
const (
	actionWebhookTarget = "evalbench-webhook"
	actionInboxTarget   = "evalbench-inbox"
	actionPerson        = "evalbench-oncall"
	// ActionRuleWebhook and ActionRuleInbox are the two action rules.
	ActionRuleWebhook = "evalbench-webhook"
	ActionRuleInbox   = "evalbench-inbox"
)

// The roles an action row plays.
const (
	// RoleOutboxWrite is the outbox write of the alarm transitions: the
	// action rules read, and the notification rows inserted, in the
	// transition's transaction. Evaluations is the rows queued.
	RoleOutboxWrite = "outbox_write"
	// RoleDelivery is the outbox worker taking a due row, sending it and
	// recording the outcome. Evaluations is the rows taken.
	RoleDelivery = "delivery"
	// RoleDrainIdle is the worker's statements outside any delivery: its
	// passes' sweep, policy read and the take that finds nothing due. It is
	// time-based, not per action.
	RoleDrainIdle = "drain_idle"
)

// bindActions binds the action rules in the database at dsn: the egress
// allow list naming the loopback receiver, a webhook target at hookURL and
// an inbox target for a person who reads the whole fleet, and a rule to each
// on both alarm transitions.
func bindActions(ctx context.Context, dsn, hookURL string) error {
	gw, err := storage.NewPG(ctx, dsn, secretOption())
	if err != nil {
		return err
	}
	defer gw.Close()
	all := scope.Set{All: true}
	if _, err := gw.MergePatchNotificationSettings(ctx, "", map[string]any{"egress_allow": []any{"127.0.0.1"}}, storage.SecretUse{}); err != nil {
		return fmt.Errorf("evalbench: allow the receiver's address: %w", err)
	}
	if _, err := gw.CreateNotificationTarget(ctx, "", storage.NotificationTargetSpec{Name: actionWebhookTarget, Kind: storage.ChannelWebhook, URL: hookURL},
		all, storage.SecretUse{}, storage.PeopleUse{}); err != nil {
		return fmt.Errorf("evalbench: the webhook target: %w", err)
	}
	u, err := gw.CreatePerson(ctx, "", storage.PersonSpec{Username: actionPerson, Email: actionPerson + "@example.com"}, all)
	if err != nil {
		return fmt.Errorf("evalbench: the person the inbox target reaches: %w", err)
	}
	if _, err := gw.CreateGrant(ctx, "", u.ID, storage.GrantSpec{Role: "viewer", ScopeKind: "all"}, all); err != nil {
		return fmt.Errorf("evalbench: the person's grant: %w", err)
	}
	if _, err := gw.CreateNotificationTarget(ctx, "", storage.NotificationTargetSpec{Name: actionInboxTarget, Kind: storage.TargetUser, User: actionPerson,
		Channels: []string{storage.DeliveryInbox}}, all, storage.SecretUse{}, storage.PeopleUse{Users: true}); err != nil {
		return fmt.Errorf("evalbench: the inbox target: %w", err)
	}
	for _, r := range []struct{ name, target string }{{ActionRuleWebhook, actionWebhookTarget}, {ActionRuleInbox, actionInboxTarget}} {
		if _, err := gw.CreateActionRule(ctx, "", storage.ActionRuleSpec{Name: r.name, On: []string{storage.TransitionRaised, storage.TransitionCleared},
			Targets: []string{r.target}}, all); err != nil {
			return fmt.Errorf("evalbench: action rule %s: %w", r.name, err)
		}
	}
	return nil
}

// receiver is the in-process webhook receiver: it records when each
// notification first arrived, by the notification's idempotency key, and
// answers 204.
type receiver struct {
	srv *http.Server
	ln  net.Listener
	mu  sync.Mutex
	got map[string]time.Time
	n   atomic.Int64
}

// startReceiver listens on a free loopback port and serves until stop.
func startReceiver() (*receiver, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("evalbench: start the webhook receiver: %w", err)
	}
	r := &receiver{ln: ln, got: map[string]time.Time{}}
	r.srv = &http.Server{Handler: http.HandlerFunc(r.handle), ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = r.srv.Serve(ln) }()
	return r, nil
}

func (r *receiver) handle(w http.ResponseWriter, req *http.Request) {
	at := time.Now()
	_, _ = io.Copy(io.Discard, req.Body)
	r.n.Add(1)
	if id := req.Header.Get(notify.HeaderIdempotency); id != "" {
		r.mu.Lock()
		if _, seen := r.got[id]; !seen {
			r.got[id] = at
		}
		r.mu.Unlock()
	}
	w.WriteHeader(http.StatusNoContent)
}

// URL is the receiver's webhook address.
func (r *receiver) URL() string { return "http://" + r.ln.Addr().String() + "/hook" }

// arrivals copies when each notification first arrived.
func (r *receiver) arrivals() map[string]time.Time {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make(map[string]time.Time, len(r.got))
	for k, v := range r.got {
		out[k] = v
	}
	return out
}

func (r *receiver) stop() {
	ctx, done := context.WithTimeout(context.Background(), 2*time.Second)
	defer done()
	_ = r.srv.Shutdown(ctx)
}

// benchStore is the Storage Gateway as the outbox worker uses it, with every
// call counted on its own so the ledger can tell a delivery from an idle
// pass.
type benchStore struct {
	*storage.PG
	led *ledger
}

func (s benchStore) DeliverNext(ctx context.Context, send storage.SendFunc) (bool, error) {
	dc := &drainCall{}
	start := time.Now()
	ok, err := s.PG.DeliverNext(context.WithValue(ctx, drainCallKey{}, dc), send)
	s.led.bookDrain(dc, ok && err == nil, time.Since(start))
	return ok, err
}

func (s benchStore) EndExpiredSnoozes(ctx context.Context, max int) (int, error) {
	dc := &drainCall{}
	n, err := s.PG.EndExpiredSnoozes(context.WithValue(ctx, drainCallKey{}, dc), max)
	s.led.bookDrain(dc, false, 0)
	return n, err
}

func (s benchStore) EgressPolicy(ctx context.Context) (egress.Policy, error) {
	dc := &drainCall{}
	p, err := s.PG.EgressPolicy(context.WithValue(ctx, drainCallKey{}, dc))
	s.led.bookDrain(dc, false, 0)
	return p, err
}

// backlogSample is the outbox's queued rows at one instant.
type backlogSample struct {
	at    time.Time
	depth int
}

// Backlog is the outbox's queue during the run, from its samples: the depth
// before the burst (the steady queue), the peak after it and when, and how
// long the queue took to empty again.
type Backlog struct {
	Samples int `json:"samples"`
	// SteadyMax is the deepest the queue got before the burst (the whole run
	// when no burst was scripted).
	SteadyMax int `json:"steady_max_depth"`
	// PeakDepth is the deepest the queue got from the burst on, PeakAtS
	// when, in seconds after the burst began.
	PeakDepth int     `json:"peak_depth"`
	PeakAtS   float64 `json:"peak_at_s"`
	// Drained is whether the queue was empty again after its peak, and
	// DrainS the seconds from the peak to the first empty sample (from the
	// run's last sample to the peak when it never emptied, so a lower bound).
	Drained bool    `json:"drained"`
	DrainS  float64 `json:"drain_s"`
}

// backlogOf reads the samples against the burst's start (zero: no burst, the
// whole run is after it). The samples are in time order.
func backlogOf(samples []backlogSample, burst time.Time) Backlog {
	b := Backlog{Samples: len(samples)}
	peak := -1
	for i, s := range samples {
		if !burst.IsZero() && s.at.Before(burst) {
			b.SteadyMax = max(b.SteadyMax, s.depth)
			continue
		}
		if s.depth > b.PeakDepth || peak < 0 {
			b.PeakDepth, peak = s.depth, i
		}
	}
	if peak < 0 {
		return b
	}
	origin := burst
	if origin.IsZero() {
		origin = samples[0].at
	}
	b.PeakAtS = round2(max(0, samples[peak].at.Sub(origin).Seconds()))
	end := samples[len(samples)-1].at
	b.DrainS = round2(end.Sub(samples[peak].at).Seconds())
	if b.PeakDepth == 0 {
		b.Drained, b.DrainS = true, 0
		return b
	}
	for _, s := range samples[peak:] {
		if s.depth == 0 {
			b.Drained, b.DrainS = true, round2(s.at.Sub(samples[peak].at).Seconds())
			break
		}
	}
	return b
}

// queuedRow is one webhook row as the database holds it: its id and when its
// alarm transition began.
type queuedRowAt struct {
	id      string
	created time.Time
}

// deliveryLatencies are, for each row the receiver got, the time from the
// row's alarm transition (the row is written in its transaction, stamped at
// the transaction's start, on the database's clock) to the receiver's
// arrival (this process's clock). skew is the database's clock less this
// process's, so the two are on one. A row not delivered has no latency; a
// negative reading (the stamp's own jitter) reads as zero.
func deliveryLatencies(rows []queuedRowAt, arrived map[string]time.Time, skew time.Duration) []time.Duration {
	var out []time.Duration
	for _, r := range rows {
		at, ok := arrived[r.id]
		if !ok {
			continue
		}
		out = append(out, max(0, at.Sub(r.created.Add(-skew))))
	}
	return out
}

// clockSkew is the database's clock less this process's, from the sample of
// several round trips whose own round trip was shortest, taken at its middle.
func clockSkew(ctx context.Context, c *pgx.Conn) (time.Duration, error) {
	best, skew := time.Duration(1<<62), time.Duration(0)
	for range 9 {
		t0 := time.Now()
		var db time.Time
		if err := c.QueryRow(ctx, `select clock_timestamp()`).Scan(&db); err != nil {
			return 0, err
		}
		t1 := time.Now()
		if rtt := t1.Sub(t0); rtt < best {
			best, skew = rtt, db.Sub(t0.Add(rtt/2))
		}
	}
	return skew, nil
}

// ActionCount is the notification rows of one action rule on one channel in
// one status at the run's end.
type ActionCount struct {
	Rule    string `json:"rule"`
	Channel string `json:"channel"`
	Status  string `json:"status"`
	Rows    int64  `json:"rows"`
}

// ActionReport is a candidate's action rules: what was bound, the rows the
// run queued and delivered, the latency to the receiver, the queue's depth
// and what the worker did. The costs per action are among the candidate's
// Costs (kind action_rule), and the deliveries in its digest.
type ActionReport struct {
	// Rules are the action rules bound.
	Rules []string `json:"rules"`
	// Queued is the notification rows the measured run wrote (webhook and
	// inbox), Taken the rows the outbox worker took (the webhook rows; an
	// inbox row is written sent), Received what the receiver got (more than
	// the rows when a delivery was retried).
	Queued   int64 `json:"rows_queued"`
	Taken    int64 `json:"rows_taken"`
	Received int64 `json:"requests_received"`
	// Counts are every row by rule, channel and status at the run's end.
	Counts []ActionCount `json:"rows_by_status"`
	// Latency is the webhook rows' time from the alarm transition to the
	// receiver (empty on the simulated clock, whose database stamps are not
	// this process's time).
	Latency Latency `json:"delivery_latency"`
	// Backlog is the queue's depth over the run and the scripted burst.
	Backlog Backlog `json:"backlog"`
	// BurstUnits and BurstAtS are the scripted burst: units faulted at once,
	// and the second of the stream they were.
	BurstUnits int `json:"burst_units"`
	BurstAtS   int `json:"burst_at_s"`
	// Passes are the worker's passes, TickS its cadence.
	Passes int     `json:"worker_passes"`
	TickS  float64 `json:"worker_tick_s"`
}

// actionRun is a candidate's action state: the receiver, the worker on each
// replica, the queue's samples and the figures read at the end.
type actionRun struct {
	recv      *receiver
	workers   []*notifier.Notifier
	skew      time.Duration
	base      int64 // notification rows before the measured run
	recv0     int64 // requests the receiver had when the window began
	mu        sync.Mutex
	samples   []backlogSample
	burstWall time.Time
	passes    int
	depthNow  atomic.Int64
}

// pending is whether the queue still holds rows.
func (a *actionRun) pending() bool { return a != nil && a.depthNow.Load() > 0 }

// markBurst notes the wall time the burst began.
func (a *actionRun) markBurst() {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.burstWall.IsZero() {
		a.burstWall = time.Now()
	}
}

// queued is the queue's depth now, read on conn.
func queued(ctx context.Context, conn *pgx.Conn) (int, error) {
	var n int
	err := conn.QueryRow(ctx, `select count(*) from notification where status = 'queued'`).Scan(&n)
	return n, err
}

// systemsDue is whether a system is still marked for its rules. An alarm on a
// component marks its systems, whose own alarms follow a tick later (#3697),
// so a run that ended on the component's outcome alone would leave them out of
// the digest.
func systemsDue(ctx context.Context, conn *pgx.Conn) (bool, error) {
	var due bool
	if err := conn.QueryRow(ctx, `select exists (select 1 from system_event_rule_due)`).Scan(&due); err != nil {
		return false, fmt.Errorf("evalbench: the systems due: %w", err)
	}
	return due, nil
}

// settled is whether no system is marked for its rules and the queue is empty
// by a fresh count on conn, not the last sample (which is up to sampleEvery
// old); it files the count as the depth now.
func (a *actionRun) settled(ctx context.Context, conn *pgx.Conn) (bool, error) {
	if a == nil {
		return true, nil
	}
	// The marks first: the write that spends one queues what it tells.
	if due, err := systemsDue(ctx, conn); err != nil || due {
		return false, err
	}
	n, err := queued(ctx, conn)
	if err != nil {
		return false, fmt.Errorf("evalbench: the outbox's depth: %w", err)
	}
	a.depthNow.Store(int64(n))
	return n == 0, nil
}

// sample reads the queue's depth on conn and files it.
func (a *actionRun) sample(ctx context.Context, conn *pgx.Conn) error {
	n, err := queued(ctx, conn)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return fmt.Errorf("evalbench: the outbox's depth: %w", err)
	}
	a.depthNow.Store(int64(n))
	a.mu.Lock()
	a.samples = append(a.samples, backlogSample{time.Now(), n})
	a.mu.Unlock()
	return nil
}

// sampleEvery is how often the concurrent run reads the queue's depth.
const sampleEvery = 250 * time.Millisecond

// sampler reads the queue's depth every sampleEvery until stop.
func (a *actionRun) sampler(ctx context.Context, conn *pgx.Conn, stop <-chan struct{}) error {
	t := time.NewTicker(sampleEvery)
	defer t.Stop()
	for {
		if err := a.sample(ctx, conn); err != nil {
			return err
		}
		select {
		case <-stop:
			return nil
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
	}
}

// pass is one pass of replica r's outbox worker, timed as a phase.
func (l *loop) drainPass(ctx context.Context, r int) error {
	_, _, err := l.phaseOn(ctx, r, PhaseDrain, func(ctx context.Context) error {
		p, done := context.WithTimeout(ctx, notifier.PassTimeout)
		defer done()
		_, err := l.act.workers[r].Pass(p, notifier.PassBatch)
		if err != nil && ctx.Err() == nil && !errors.Is(err, context.Canceled) {
			return err
		}
		return nil
	})
	l.act.mu.Lock()
	l.act.passes++
	l.act.mu.Unlock()
	return err
}

// openActions starts the receiver, binds the action rules in the run's
// database and builds each replica's outbox worker. It returns nil with
// actions off.
func openActions(ctx context.Context, cfg Config, dsn string, obs *pgx.Conn) (*actionRun, func(), error) {
	if !cfg.Actions {
		return nil, func() {}, nil
	}
	rcv, err := startReceiver()
	if err != nil {
		return nil, nil, err
	}
	if err := bindActions(ctx, dsn, rcv.URL()); err != nil {
		rcv.stop()
		return nil, nil, err
	}
	skew, err := clockSkew(ctx, obs)
	if err != nil {
		rcv.stop()
		return nil, nil, err
	}
	return &actionRun{recv: rcv, skew: skew}, rcv.stop, nil
}

// startWorkers builds the outbox workers over the replicas' gateways, so each
// statement is on its replica's ledger.
func (a *actionRun) startWorkers(reps []replica) {
	for _, r := range reps {
		a.workers = append(a.workers, notifier.New(benchStore{r.gw, r.led}, egress.Options{}))
	}
}

// finish reads the action figures at the run's end on conn. wall is whether
// the run was on the wall clock.
func (a *actionRun) finish(ctx context.Context, conn *pgx.Conn, cfg Config, wall bool) (*ActionReport, int64, error) {
	if a == nil {
		return nil, 0, nil
	}
	rep := &ActionReport{Rules: []string{ActionRuleWebhook, ActionRuleInbox}, Received: a.recv.n.Load() - a.recv0,
		BurstUnits: cfg.Stream.BurstUnits, BurstAtS: cfg.Stream.BurstAt, TickS: notifier.TickEvery.Seconds()}
	a.mu.Lock()
	rep.Passes = a.passes
	rep.Backlog = backlogOf(slices.Clone(a.samples), a.burstWall)
	a.mu.Unlock()
	var total int64
	if err := conn.QueryRow(ctx, `select count(*) from notification`).Scan(&total); err != nil {
		return nil, 0, err
	}
	rep.Queued = total - a.base
	rows, err := conn.Query(ctx, `select rule_name, channel, status, count(*) from notification group by 1, 2, 3 order by 1, 2, 3`)
	if err != nil {
		return nil, 0, err
	}
	for rows.Next() {
		var c ActionCount
		if err := rows.Scan(&c.Rule, &c.Channel, &c.Status, &c.Rows); err != nil {
			rows.Close()
			return nil, 0, err
		}
		rep.Counts = append(rep.Counts, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	if wall {
		hooks, err := conn.Query(ctx, `select id::text, created_at from notification where channel = 'webhook'`)
		if err != nil {
			return nil, 0, err
		}
		var qs []queuedRowAt
		for hooks.Next() {
			var q queuedRowAt
			if err := hooks.Scan(&q.id, &q.created); err != nil {
				hooks.Close()
				return nil, 0, err
			}
			qs = append(qs, q)
		}
		hooks.Close()
		if err := hooks.Err(); err != nil {
			return nil, 0, err
		}
		rep.Latency = Summarize(deliveryLatencies(qs, a.recv.arrivals(), a.skew))
	}
	return rep, rep.Queued, nil
}

// readBase notes the notification rows already in the run's database.
func (a *actionRun) readBase(ctx context.Context, conn *pgx.Conn) error {
	if a == nil {
		return nil
	}
	return conn.QueryRow(ctx, `select count(*) from notification`).Scan(&a.base)
}

// beginSteady starts the measured window: the rows queued and the requests
// received so far, the queue's samples and its passes are the warm-up's.
func (a *actionRun) beginSteady(ctx context.Context, conn *pgx.Conn) error {
	a.mu.Lock()
	a.samples, a.passes = nil, 0
	a.recv0 = a.recv.n.Load()
	a.mu.Unlock()
	return a.readBase(ctx, conn)
}
