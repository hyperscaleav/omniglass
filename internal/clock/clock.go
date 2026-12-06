// Package clock is the platform's one firing engine for code-declared periodic
// work (ADR-0419, #419). A job registered here runs on one server at a time:
// each job holds a lease, one row in Postgres, taken by a single statement
// judged by the database's own clock (ADR-0419 as amended, #3301). Every taking
// of a lease increments its epoch, which is the job's fencing token. A missed
// interval is coalesced: a job past due runs once, never once per interval
// missed.
//
// Who holds a lease is decided by the database, never by comparing two hosts'
// wall clocks: a contender takes a lease only when its row is released or past
// its expiry by the database's now(). The holder renews at a third of the
// duration and stops acting once it has not renewed for two thirds of it, by
// its own monotonic clock, so the holder lets go before any contender may take
// over.
//
// A pause longer than the lease (a frozen VM, a stopped process) can let a
// resumed holder's run overlap its successor's for a moment. So every job on
// the clock must be idempotent, and a job that must never overlap checks
// Fire.Token against the lease's epoch in its own writes.
package clock

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"sync"
	"time"
)

// DefaultLease is how long a lease lasts without renewal. A held job moves to
// a survivor within about this plus one step after its holder dies.
const DefaultLease = 30 * time.Second

// Release is what a Run returns to give up its lease: the clock releases the
// job's lease, records nothing as finished, and does not seek the lease again
// for one lease duration, so a healthier server takes the job. A job returns it
// when its own precondition fails on this server (the heartbeat's liveness
// gate).
const Release time.Duration = -1

// Leases is the store the clock keeps its leases in: Postgres, through the
// Storage Gateway. Every method is one statement judged by the database's
// clock.
type Leases interface {
	// TakeLease takes the lease name for holder when it is released, expired,
	// or already holder's, incrementing its epoch. It returns the new epoch,
	// when the job last finished (zero when unknown), how long until it is next
	// due (zero or less when due, clamped to every), and whether it was taken.
	TakeLease(ctx context.Context, name, holder string, lease, every time.Duration) (epoch int64, ranAt time.Time, nextIn time.Duration, taken bool, err error)
	// RenewLease extends a lease holder still holds under epoch; a non-nil
	// finished also records the job finished now and next due after that wait.
	// It reports false when the lease is no longer holder's under epoch.
	RenewLease(ctx context.Context, name, holder string, epoch int64, lease time.Duration, finished *time.Duration) (bool, error)
	// ReleaseLease lets go of a lease holder holds under epoch, keeping the
	// epoch and the job's times.
	ReleaseLease(ctx context.Context, name, holder string, epoch int64) error
}

// Fire is what a job's run is told: the fencing token of the lease it runs
// under (the lease's epoch, greater for every later taking of it), and when the
// job's previous run finished, zero when no record of one is kept.
type Fire struct {
	Token    uint64
	Previous time.Time
}

// Job is one code-declared periodic job. Run is called on the lease holder
// only, under a context that is cancelled when the lease is lost or the clock
// stops; it returns the wait until the next run, zero meaning Every, or
// Release to give up the lease.
type Job struct {
	Name  string
	Every time.Duration
	Run   func(ctx context.Context, f Fire) time.Duration
}

// Config is a clock's setting. Holder names this process uniquely among the
// servers sharing the database; Lease is the lease duration, DefaultLease when
// zero.
type Config struct {
	Leases Leases
	Holder string
	Lease  time.Duration
}

// Clock runs registered jobs, each on whichever server holds its lease.
type Clock struct {
	leases Leases
	holder string
	lease  time.Duration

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
	return &Clock{leases: cfg.Leases, holder: cfg.Holder, lease: lease}
}

var jobName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

// Register adds a job. It must be called before Start; a name is a lease's
// name, so it is lowercase letters, digits, '-' and '_', and unique.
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

// Start starts one loop per job. It does not wait for the database: each loop
// retries every step until it can reach it, so a server that boots while its
// database is briefly unreachable runs no job until then rather than refusing
// to start.
func (c *Clock) Start() error {
	if c.holder == "" {
		return errors.New("clock: no holder name")
	}
	if c.leases == nil {
		return errors.New("clock: no lease store")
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

// loop is one job's lease and schedule, on one goroutine that alone writes the
// job's lease; a run happens on a second goroutine and reports back.
type loop struct {
	c   *Clock
	job Job

	held      bool
	epoch     int64     // the epoch this holder took the lease under
	renewedAt time.Time // when the last successful renewal was sent (monotonic)
	ranAt     time.Time // when the job last finished
	nextAt    time.Time // when the job is next due, by this server's clock
	pending   bool      // a finished run not yet recorded on the lease
	holdUntil time.Time // no seeking before this, after giving the lease up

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
			if until := time.Until(l.nextAt); until < wait {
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
	if l.held {
		l.renew(ctx)
	}
	if !l.held {
		l.seek(ctx)
	}
	if l.held && !l.running && !time.Now().Before(l.nextAt) {
		l.start()
	}
}

// callCtx bounds one database call: a step, and for a holder never past its
// let-go deadline, past which the call's outcome no longer matters since a
// contender may take over.
func (l *loop) callCtx(ctx context.Context) (context.Context, context.CancelFunc) {
	timeout := l.step()
	if l.held {
		timeout = min(timeout, time.Until(l.letGo()))
	}
	return context.WithTimeout(ctx, max(timeout, time.Millisecond))
}

// renew extends the lease under the epoch this holder took it with. A lease
// taken by another server (or another epoch) means this holder lets go.
func (l *loop) renew(ctx context.Context) {
	if l.checkExpiry() {
		return
	}
	var finished *time.Duration
	if l.pending {
		d := max(time.Until(l.nextAt), 0)
		finished = &d
	}
	sent := time.Now()
	cctx, cancel := l.callCtx(ctx)
	defer cancel()
	ok, err := l.c.leases.RenewLease(cctx, l.job.Name, l.c.holder, l.epoch, l.c.lease, finished)
	switch {
	case err != nil:
		l.warn("clock lease not renewed", err)
		l.checkExpiry()
	case !ok:
		l.lose("clock lease taken by another server")
	default:
		l.renewedAt = sent
		if finished != nil {
			l.pending = false
		}
	}
}

// seek takes the lease when it is free, unless this server gave the job up
// within the last lease duration.
func (l *loop) seek(ctx context.Context) {
	if time.Now().Before(l.holdUntil) {
		return
	}
	sent := time.Now()
	cctx, cancel := l.callCtx(ctx)
	defer cancel()
	epoch, ranAt, nextIn, taken, err := l.c.leases.TakeLease(cctx, l.job.Name, l.c.holder, l.c.lease, l.job.Every)
	if err != nil {
		l.warn("clock lease not taken", err)
		return
	}
	if !taken {
		return
	}
	l.held, l.epoch, l.renewedAt, l.pending = true, epoch, sent, false
	l.ranAt, l.nextAt = ranAt, sent.Add(nextIn)
	slog.Info("clock lease taken", "facility", "clock", "job", l.job.Name, "token", epoch)
}

// start runs the job on its own goroutine under a context the loop cancels
// when the lease is lost.
func (l *loop) start() {
	rctx, cancel := context.WithCancel(context.Background())
	l.running, l.cancelRun = true, cancel
	fire := Fire{Token: uint64(l.epoch), Previous: l.ranAt}
	go func() {
		defer cancel()
		next := l.job.Run(rctx, fire)
		l.results <- result{next: next, cancelled: rctx.Err() != nil}
	}()
}

// finished records a run's end and its next due time on the lease, so a holder
// that takes over later, or this one after a restart, coalesces what it missed.
// A run cancelled by a lost lease is not recorded, even when this server has
// taken the lease back since: it runs again when next due. A run that returned
// Release records nothing and gives the lease up.
func (l *loop) finished(ctx context.Context, r result) {
	l.running, l.cancelRun = false, nil
	if !l.held || r.cancelled {
		return
	}
	if r.next == Release {
		l.giveUp()
		return
	}
	next := r.next
	if next <= 0 {
		next = l.job.Every
	}
	now := time.Now()
	l.ranAt, l.nextAt, l.pending = now, now.Add(next), true
	l.renew(ctx)
}

// giveUp releases the lease and holds this server off it for one lease
// duration, so a contender takes it first.
func (l *loop) giveUp() {
	slog.Info("clock lease given up", "facility", "clock", "job", l.job.Name, "token", l.epoch)
	l.releaseLease()
	l.holdUntil = time.Now().Add(l.c.lease)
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

// lose stops acting as holder: the running job's context is cancelled.
func (l *loop) lose(why string) {
	slog.Warn(why, "facility", "clock", "job", l.job.Name, "token", l.epoch)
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
	if l.held {
		l.releaseLease()
	}
}

// releaseLease lets go of the held lease, within a step.
func (l *loop) releaseLease() {
	ctx, cancel := context.WithTimeout(context.Background(), l.step())
	defer cancel()
	if err := l.c.leases.ReleaseLease(ctx, l.job.Name, l.c.holder, l.epoch); err != nil {
		l.warn("clock lease not released", err)
	}
	l.held = false
}

func (l *loop) warn(msg string, err error) {
	slog.Warn(msg, "facility", "clock", "job", l.job.Name, "error", err.Error())
}
