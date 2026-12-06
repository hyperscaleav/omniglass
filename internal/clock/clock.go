// Package clock is the platform's one firing engine for code-declared periodic
// work (ADR-0419, #419). A job registered here runs on one server at a time:
// each job holds a lease, one key in a JetStream key-value bucket, taken by
// create or compare-and-swap on the key's revision (ADR-3216). The revision of
// the write that took a lease is the job's fencing token. A missed interval is
// coalesced: a job past due runs once, never once per interval missed.
//
// Who holds a lease is never decided by comparing two hosts' wall clocks. A
// contender takes a lease only when it has watched the same revision unchanged
// for the lease duration by its own monotonic clock; the holder renews at a
// third of the duration and stops acting once it has not renewed for two
// thirds of it, so the holder lets go before any contender may take over.
//
// The bucket is non-durable coordination state: losing it costs a job one
// early run, never an outcome. A pause longer than the lease (a frozen VM, a
// stopped process) can also let a resumed holder's run overlap its
// successor's for a moment. So every job on the clock must be idempotent, and
// a job that must never overlap checks Fire.Token in its own writes.
package clock

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"sync"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

// Bucket is the key-value bucket the leases live in. Its subjects are
// server-only: the bus grants keep outpost credentials off $JS and $KV.
const Bucket = "OG_CLOCK"

// DefaultLease is how long a lease lasts without renewal. A held job moves to
// a survivor within about this plus one step after its holder dies.
const DefaultLease = 30 * time.Second

// bucket bounds (ADR-3216): one small record per job.
const (
	maxValueSize = 1024
	maxBytes     = 1 << 20
)

// Fire is what a job's run is told: the fencing token of the lease it runs
// under (greater for every later taking of the lease while the bucket lives),
// and when the job's previous run finished, zero when no record of one is
// kept.
type Fire struct {
	Token    uint64
	Previous time.Time
}

// Job is one code-declared periodic job. Run is called on the lease holder
// only, under a context that is cancelled when the lease is lost or the clock
// stops; it returns the wait until the next run, zero meaning Every.
type Job struct {
	Name  string
	Every time.Duration
	Run   func(ctx context.Context, f Fire) time.Duration
}

// Config is a clock's setting. Holder names this process uniquely among the
// servers sharing the bucket; Lease is the lease duration, DefaultLease when
// zero; Replicas is the bucket's replica count, one when zero.
type Config struct {
	JS       jetstream.JetStream
	Holder   string
	Lease    time.Duration
	Replicas int
}

// Clock runs registered jobs, each on whichever server holds its lease.
type Clock struct {
	js       jetstream.JetStream
	holder   string
	lease    time.Duration
	replicas int

	mu      sync.Mutex
	jobs    []Job
	started bool
	cancel  context.CancelFunc
	done    sync.WaitGroup
}

// New returns a clock with no jobs. It touches nothing until Start.
func New(cfg Config) *Clock {
	lease := cfg.Lease
	if lease <= 0 {
		lease = DefaultLease
	}
	replicas := cfg.Replicas
	if replicas <= 0 {
		replicas = 1
	}
	return &Clock{js: cfg.JS, holder: cfg.Holder, lease: lease, replicas: replicas}
}

var jobName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

// Register adds a job. It must be called before Start; a name is a key in the
// bucket, so it is lowercase letters, digits, '-' and '_', and unique.
func (c *Clock) Register(j Job) error {
	if !jobName.MatchString(j.Name) {
		return fmt.Errorf("clock: job name %q: lowercase letters, digits, '-' and '_' only", j.Name)
	}
	if j.Every <= 0 || j.Run == nil {
		return fmt.Errorf("clock: job %q needs an interval and a run", j.Name)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.started {
		return fmt.Errorf("clock: job %q registered after start", j.Name)
	}
	for _, have := range c.jobs {
		if have.Name == j.Name {
			return fmt.Errorf("clock: job %q registered twice", j.Name)
		}
	}
	c.jobs = append(c.jobs, j)
	return nil
}

// Start starts one loop per job. It does not wait for the bus: each loop
// opens or creates the bucket itself and retries every step until it can, so
// a server that boots while its bus is not yet ready (a cluster still forming
// quorum) runs no job until then rather than refusing to start.
func (c *Clock) Start() error {
	if c.holder == "" {
		return errors.New("clock: no holder name")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.started {
		return errors.New("clock: started twice")
	}
	c.started = true
	runCtx, cancel := context.WithCancel(context.Background())
	c.cancel = cancel
	for _, j := range c.jobs {
		c.done.Add(1)
		go func() {
			defer c.done.Done()
			(&loop{c: c, job: j}).run(runCtx)
		}()
	}
	return nil
}

// Stop ends every loop, waits for a running job to return, and releases each
// lease this clock holds so a survivor takes it at once.
func (c *Clock) Stop() {
	c.mu.Lock()
	cancel := c.cancel
	c.mu.Unlock()
	if cancel == nil {
		return
	}
	cancel()
	c.done.Wait()
}

// bucket opens the lease bucket, creating it when it is missing (at start, or
// after it was deleted under a running clock).
func (c *Clock) bucket(ctx context.Context) (jetstream.KeyValue, error) {
	kv, err := c.js.CreateOrUpdateKeyValue(ctx, jetstream.KeyValueConfig{
		Bucket:       Bucket,
		Description:  "clock leases (ADR-0419): which server runs each periodic job, and when it last ran",
		History:      1,
		MaxValueSize: maxValueSize,
		MaxBytes:     maxBytes,
		Storage:      jetstream.FileStorage,
		Replicas:     c.replicas,
	})
	if err != nil {
		return nil, fmt.Errorf("clock: bucket %s: %w", Bucket, err)
	}
	return kv, nil
}

// record is a job's key: who holds its lease (empty once released), how long
// the lease lasts, and when the job last finished and is next due, by the
// holder's wall clock. Skew between hosts only shifts a run by the skew.
type record struct {
	Holder  string    `json:"holder"`
	LeaseMS int64     `json:"lease_ms"`
	RanAt   time.Time `json:"ran_at,omitzero"`
	NextAt  time.Time `json:"next_at,omitzero"`
}

// loop is one job's lease and schedule, on one goroutine that alone writes the
// job's key; a run happens on a second goroutine and reports back.
type loop struct {
	c   *Clock
	job Job
	kv  jetstream.KeyValue

	held      bool
	token     uint64    // the revision that took the lease
	rev       uint64    // the key's revision as last written by this holder
	renewedAt time.Time // when the last successful renewal was sent (monotonic)
	rec       record    // the key as this holder last wrote it

	seenRev   uint64    // a contender's view: the revision it is watching
	seenSince time.Time // since when it has watched it unchanged (monotonic)

	running   bool
	cancelRun context.CancelFunc
	results   chan result
}

// result is how a run ended: the wait it asked for, and whether its context
// was cancelled first (a lost lease or a stop), when it is not recorded.
type result struct {
	next      time.Duration
	cancelled bool
}

func (l *loop) step() time.Duration { return l.c.lease / 3 }

func (l *loop) run(ctx context.Context) {
	l.results = make(chan result, 1)
	defer l.stop()
	for {
		l.tick(ctx)
		wait := l.step()
		if l.held && !l.running {
			if until := time.Until(l.rec.NextAt); until < wait {
				wait = max(until, 0)
			}
		}
		if l.held {
			// Wake by the let-go deadline, so a holder whose renewals stall
			// stops acting on time rather than a step late.
			wait = min(wait, max(time.Until(l.letGo()), 0))
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case r := <-l.results:
			t.Stop()
			l.finished(ctx, r)
		case <-t.C:
		}
	}
}

// tick keeps or seeks the lease, then starts a run when one is due.
func (l *loop) tick(ctx context.Context) {
	if l.kv == nil {
		kv, err := l.c.bucket(ctx)
		if err != nil {
			l.warn("clock bucket not reachable", err)
			l.checkExpiry()
			return
		}
		l.kv = kv
	}
	if l.held {
		l.renew(ctx)
	}
	if !l.held {
		l.seek(ctx)
	}
	if l.held && !l.running && !time.Now().Before(l.rec.NextAt) {
		l.start()
	}
}

// renew rewrites the key on the revision this holder last wrote. Any other
// revision means someone else took the lease, so this holder lets go.
func (l *loop) renew(ctx context.Context) {
	if l.checkExpiry() {
		return
	}
	sent := time.Now()
	rev, err := l.write(ctx, l.rec, l.rev)
	switch {
	case err == nil:
		l.rev, l.renewedAt = rev, sent
	case isLost(err):
		l.lose("clock lease taken by another server")
	default:
		l.readFailed(err)
		l.checkExpiry()
	}
}

// seek reads the key and takes the lease when it is free: no key, a released
// key, or a revision left unchanged for the lease duration.
func (l *loop) seek(ctx context.Context) {
	entry, err := l.kv.Get(ctx, l.job.Name)
	switch {
	case errors.Is(err, jetstream.ErrKeyNotFound):
		l.take(ctx, record{}, 0)
		return
	case err != nil:
		l.readFailed(err)
		return
	}
	var prev record
	if err := json.Unmarshal(entry.Value(), &prev); err != nil {
		// A key this version cannot read is treated as a stale holder's.
		prev = record{Holder: "?"}
	}
	now := time.Now()
	if entry.Revision() != l.seenRev {
		l.seenRev, l.seenSince = entry.Revision(), now
	}
	lease := max(l.c.lease, time.Duration(prev.LeaseMS)*time.Millisecond)
	if prev.Holder == "" || now.Sub(l.seenSince) >= lease {
		l.take(ctx, prev, entry.Revision())
	}
}

// take writes this holder into the key: create when there was none, else a
// compare-and-swap on the revision it read. Losing the race is not an error.
func (l *loop) take(ctx context.Context, prev record, rev uint64) {
	// The due time is the previous holder's wall clock: a host far ahead
	// could otherwise hold the job off for as long as its skew, so it is never
	// trusted past one interval from now.
	now := time.Now()
	rec := record{Holder: l.c.holder, LeaseMS: l.c.lease.Milliseconds(), RanAt: prev.RanAt, NextAt: prev.NextAt}
	if limit := now.Add(l.job.Every); rec.NextAt.After(limit) {
		rec.NextAt = limit
	}
	if rec.RanAt.After(now) {
		rec.RanAt = now
	}
	sent := now
	got, err := l.write(ctx, rec, rev)
	if err != nil {
		if !isLost(err) {
			l.readFailed(err)
		}
		return
	}
	l.held, l.token, l.rev, l.renewedAt, l.rec = true, got, got, sent, rec
	slog.Info("clock lease taken", "facility", "clock", "job", l.job.Name, "token", got)
}

// write puts rec on the key at revision rev; rev zero creates the key.
func (l *loop) write(ctx context.Context, rec record, rev uint64) (uint64, error) {
	b, err := json.Marshal(rec)
	if err != nil {
		return 0, err
	}
	timeout := l.step()
	if l.held {
		// A holder's write never outlives its let-go deadline: past it, the
		// write's outcome no longer matters, since a contender may take over.
		timeout = min(timeout, time.Until(l.letGo()))
	}
	wctx, cancel := context.WithTimeout(ctx, max(timeout, time.Millisecond))
	defer cancel()
	if rev == 0 {
		return l.kv.Create(wctx, l.job.Name, b)
	}
	return l.kv.Update(wctx, l.job.Name, b, rev)
}

// start runs the job on its own goroutine under a context the loop cancels
// when the lease is lost.
func (l *loop) start() {
	rctx, cancel := context.WithCancel(context.Background())
	l.running, l.cancelRun = true, cancel
	fire := Fire{Token: l.token, Previous: l.rec.RanAt}
	go func() {
		defer cancel()
		next := l.job.Run(rctx, fire)
		l.results <- result{next: next, cancelled: rctx.Err() != nil}
	}()
}

// finished records a run's end and its next due time on the key, so a holder
// that takes over later, or this one after a restart, coalesces what it missed.
// A run cancelled by a lost lease is not recorded, even when this server has
// taken the lease back since: it runs again when next due.
func (l *loop) finished(ctx context.Context, r result) {
	l.running, l.cancelRun = false, nil
	if !l.held || r.cancelled {
		return
	}
	next := r.next
	if next <= 0 {
		next = l.job.Every
	}
	now := time.Now()
	l.rec.RanAt, l.rec.NextAt = now, now.Add(next)
	l.renew(ctx)
}

// letGo is when this holder stops acting without a renewal: two thirds of the
// lease after the last one was sent, before any contender may take over.
func (l *loop) letGo() time.Time { return l.renewedAt.Add(2 * l.c.lease / 3) }

// checkExpiry lets go of a lease past its let-go deadline, and says whether
// it did.
func (l *loop) checkExpiry() bool {
	if l.held && !time.Now().Before(l.letGo()) {
		l.lose("clock lease expired unrenewed")
		return true
	}
	return false
}

func (l *loop) readFailed(err error) {
	// A bucket deleted under the clock answers as missing, or not at all; the
	// next tick recreates it.
	if errors.Is(err, jetstream.ErrBucketNotFound) || errors.Is(err, jetstream.ErrStreamNotFound) ||
		errors.Is(err, jetstream.ErrNoStreamResponse) || errors.Is(err, nats.ErrNoResponders) {
		l.kv = nil
	}
	l.warn("clock lease not read or written", err)
}

// lose stops acting as holder: the running job's context is cancelled.
func (l *loop) lose(why string) {
	slog.Warn(why, "facility", "clock", "job", l.job.Name, "token", l.token)
	l.held = false
	if l.cancelRun != nil {
		l.cancelRun()
	}
}

// stop cancels a running job, waits for it, and releases a held lease.
func (l *loop) stop() {
	if l.cancelRun != nil {
		l.cancelRun()
	}
	if l.running {
		// A run cut short by the stop is not recorded as finished: the next
		// holder runs it again, which an idempotent job allows.
		<-l.results
		l.running = false
	}
	if l.held && l.kv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), l.step())
		defer cancel()
		rec := l.rec
		rec.Holder = ""
		if _, err := l.write(ctx, rec, l.rev); err != nil {
			l.warn("clock lease not released", err)
		}
		l.held = false
	}
}

func (l *loop) warn(msg string, err error) {
	slog.Warn(msg, "facility", "clock", "job", l.job.Name, "error", err.Error())
}

// isLost is a write refused because the key moved on: another server wrote it
// first.
func isLost(err error) bool {
	if errors.Is(err, jetstream.ErrKeyRevisionMismatch) || errors.Is(err, jetstream.ErrKeyExists) {
		return true
	}
	var apiErr *jetstream.APIError
	return errors.As(err, &apiErr) && (apiErr.ErrorCode == jetstream.JSErrCodeStreamWrongLastSequence ||
		apiErr.ErrorCode == jetstream.JSErrCodeStreamWrongLastSequenceConstant)
}
