package storage

import (
	"context"
	"errors"
	"sync"
	"time"
)

// The evaluation pipeline (#3249, ADR-3359): production's way of evaluating
// rules, one slice at a time. Calc, both tiers, is on it: the tick claims a
// batch of due marks (SKIP LOCKED), serves them rule by rule in one
// transaction (set-based reads, a fingerprint skip for an owner whose inputs
// read as they did when last evaluated, one statement per table to write the
// outcome), and commits synchronously. A component's evaluation key comes from an
// in-memory map, kept current from the writes that move it. So are the
// component event rules (#3309, #3355): a landing writes their series' due
// marks in its own transaction and evaluates nothing (event_due.go), and once it
// commits hands the samples to the owner's evaluator, which the tick evaluates
// in batches: a series whose carried value is the one it was last evaluated at,
// with no streak pending and no rule on its key reading a window, an age or a
// variable, is passed over, and the rest are read, evaluated and their marks
// spent in one transaction a batch. A backstop reads the marks a lost wake
// left. The system event rules are on it too (#3356): the tick evaluates the
// systems that are due in batches (SystemTick), a system a member's sample or
// a streak's due time made due, and the server's five second sweep no longer
// does.
//
// What it keeps from the evaluators it replaces: a failed evaluation leaves
// its mark, so it is retried (deferCalcMark's backoff, a due mark's own); a
// batch that fails is rolled back whole and served again by today's per-mark
// path; and a remembered fingerprint expires (fingerprintTTL), so a steady
// owner is evaluated at least about hourly and a metric output the skip would
// leave stale is rewritten at calcOutputRefresh.

// PipelineOptions are the pipeline's knobs; zero takes the default.
type PipelineOptions struct {
	// BatchSize is the most marks one claim serves in one transaction.
	BatchSize int
	// CalcBudget is how long a tick's calc drain serves batches before it
	// stops for the tick's system event pass (calcPassBudget unless set).
	CalcBudget time.Duration
	// Now is the host's clock, which fingerprints age by and a tick's lateness
	// is measured on: time.Now unless a test sets it.
	Now func() time.Time
}

// Pipeline evaluates rules in set-based batches per rule per tick.
type Pipeline struct {
	e *batchEvaluator
	// evMu serializes event passes: a landing's inline settle, the server's
	// kicked pass and its tick never evaluate one inbox at once.
	evMu sync.Mutex
	// sysMu serializes system event passes, and guards lastKeep and lastPlanned.
	sysMu sync.Mutex
	// lastPlanned is the planned start of the last pass's tick, on the
	// database's clock (plannedStart).
	lastPlanned time.Time
	// lastKeep is when the last pass reloaded the keys the system rules read
	// and reconciled the marks a lost write left.
	lastKeep time.Time
	// keepEvery is how often that is, standardHousekeepingEvery unless a test sets it.
	keepEvery time.Duration
	// calcBudget is how long a tick's calc drain serves batches.
	calcBudget time.Duration
}

// calcPassBudget is how long one tick's calc drain serves batches (#3419):
// half the 1 s tick. The drain serves until no mark is due or the budget is
// spent, so a server serves as many marks a second as it can, and the rest
// of the tick is left to the system event pass and the next tick's start.
// The budget is read between claims, so a drain runs over it by at most one
// claim (one of each tier in its first round, which always runs).
const calcPassBudget = 500 * time.Millisecond

// standardHousekeepingEvery is how often the system event pass reloads the
// keys the rules read and reconciles the marks a lost write left: the sweep's
// old cadence, so the second-by-second pass reads only what is due.
const standardHousekeepingEvery = 5 * time.Second

// NewPipeline builds the pipeline on p and makes it the one p's landings wake:
// the server's tick (PG.CalcTick) and the bench's production candidate both
// come through it.
func NewPipeline(p *PG, o PipelineOptions) *Pipeline {
	pl := newPipeline(p, o)
	p.pipelineMu.Lock()
	p.pipeline = pl
	p.pipelineMu.Unlock()
	return pl
}

func newPipeline(p *PG, o PipelineOptions) *Pipeline {
	eo := EvaluatorOptions{BatchSize: o.BatchSize, Now: o.Now}.withDefaults()
	budget := o.CalcBudget
	if budget <= 0 {
		budget = calcPassBudget
	}
	return &Pipeline{keepEvery: standardHousekeepingEvery, calcBudget: budget, e: newBatchEvaluator(p, eo)}
}

// Start builds the eval-key map. CalcTick does it on its first pass when it has
// not been, so a caller need not; the bench calls it before the run.
func (pl *Pipeline) Start(ctx context.Context) error {
	if pl.e.keyMap.isBuilt() {
		return nil
	}
	return pl.e.Start(ctx)
}

// EventTick is one pass of the component event rules: the wakes the landings
// handed the evaluator, then the due marks no wake served, evaluated in batches
// (evaluateEvents). A pass that fails leaves its marks, which the next one reads.
func (pl *Pipeline) EventTick(ctx context.Context) error {
	pl.evMu.Lock()
	defer pl.evMu.Unlock()
	if err := pl.Start(ctx); err != nil {
		return err
	}
	return pl.e.evaluateEvents(ctx)
}

// SystemTick is one pass of the system event rules (#3356): the systems that
// are due, a mark a member's sample or a rule write left (held in memory by
// the landing that wrote it, or durable) or a pending streak whose sustain has
// run (read from its stored due time), are evaluated in set-based batches, one
// transaction a batch. A streak is started at, and checked against, the time
// the pass's tick was due to start (plannedStart, #3534), not when the pass ran.
// A streak whose hold runs out between samples fires on the first tick due at or
// after it, so an outcome lands within its hold plus one tick.
// A failed evaluation leaves its mark, which the next pass reads.
func (pl *Pipeline) SystemTick(ctx context.Context) error {
	pl.sysMu.Lock()
	defer pl.sysMu.Unlock()
	if err := pl.Start(ctx); err != nil {
		return err
	}
	p := pl.e.p
	at, err := pl.readTickTimes(ctx)
	if err != nil {
		return err
	}
	keep := pl.lastKeep.IsZero() || at.now.Sub(pl.lastKeep) >= pl.keepEvery
	ids, err := p.dueStandardSystems(ctx, at, keep)
	if err != nil {
		return err
	}
	if keep {
		pl.lastKeep = at.now
	}
	pl.e.evaluateSystems(ctx, ids, at.planned)
	// An upgraded install flips to health from alarms once the marks its
	// upgrade made have drained (#3656).
	if err := p.SwitchHealthWhenDrained(ctx); err != nil {
		return err
	}
	return p.recountNestedHealth(ctx)
}

// CalcTick is one pass of the server's tick: the component event rules, then
// the folds' marks move, the windows that came due are marked, and the due
// calc marks of the keys this replica holds are served in batches, the
// component tier's then the system tier's, until none is due or the pass's
// calc budget is spent (#3419), and last the system event rules (SystemTick).
// It reports what it served, deferred and left pending. A failed event pass
// does not hold the calc drain back, nor a failed calc drain the system event
// pass; each is reported after.
func (pl *Pipeline) CalcTick(ctx context.Context) (CalcDrain, error) {
	done := pipelinePhase(ctx, PipelineEventPass)
	evErr := pl.EventTick(ctx)
	done()
	e := pl.e
	done = pipelinePhase(ctx, PipelineCalcDrain)
	until := time.Now().Add(pl.calcBudget)
	d, err := e.p.drainCalcHeld(ctx, calcWindowMarks, func() heldKeys { return e.heldForPass(ctx) },
		func(ctx context.Context, holding heldKeys) (int, int, error) {
			return e.serveBatches(ctx, holding, until)
		})
	done()
	done = pipelinePhase(ctx, PipelineSystemPass)
	sysErr := pl.SystemTick(ctx)
	done()
	// A pass that completed cleanly stamps the partitions it holds, whether
	// it evaluated anything or only skipped (#3363).
	var stampErr error
	if err == nil && evErr == nil && sysErr == nil {
		stampErr = e.p.StampPass(ctx)
	}
	return d, errors.Join(err, evErr, sysErr, stampErr)
}

// Stats is the eval-key map's size and upkeep.
func (pl *Pipeline) Stats() EvaluatorStats { return pl.e.Stats() }

// CalcTick is the server's tick: one pass of the gateway's pipeline, built on
// first use.
func (p *PG) CalcTick(ctx context.Context) (CalcDrain, error) {
	return p.eventPipeline().CalcTick(ctx)
}

// productionEvaluator is the pipeline as the bench drives it: a landing that
// writes the due marks and evaluates nothing, the component event rules and calc
// on the pipeline, the system event rules on its tick too, and the sweep only
// acting on the component event rules' streaks.
type productionEvaluator struct {
	p  *PG
	pl *Pipeline
}

func (productionEvaluator) Name() string { return "production" }

func (e productionEvaluator) Land(ctx context.Context, b IngestBatch) (LandResult, error) {
	return e.p.LandBatch(ctx, b)
}

func (e productionEvaluator) CalcTick(ctx context.Context) (CalcDrain, error) {
	return e.pl.CalcTick(ctx)
}

func (e productionEvaluator) Sweep(ctx context.Context, now time.Time) error {
	return e.p.SweepEventRules(ctx, now)
}

func (e productionEvaluator) Start(ctx context.Context) error { return e.pl.Start(ctx) }

func (e productionEvaluator) Stats() EvaluatorStats { return e.pl.Stats() }

// PipelineWorkers is how many goroutines serve the evaluation pipeline at
// once (#3281): one. The tick's event, calc and system passes run in turn on
// the server's calc tick goroutine, and a landing's inline settle takes the
// same lock (evMu). It is the worker count of every rule kind's queue.
const PipelineWorkers = 1

// The phases of the pipeline's tick, by the names the bench reports them
// by: the component event pass, the calc drain and the system
// event pass. The sweep is the server's own loop beside the tick.
const (
	PipelineEventPass  = "event_pass"
	PipelineCalcDrain  = "calc_drain"
	PipelineSystemPass = "system_pass"
)

// PipelineObserver is told when each phase of a tick starts, and calls the
// func it returns when the phase ends: the bench times the phases with it
// and reads each one's evaluations from its own account. Nothing is
// measured here.
type PipelineObserver interface {
	PipelinePhase(phase string) (done func())
}

type pipelineObserverKey struct{}

// WithPipelineObserver puts o on ctx, for the pipeline's tick to tell.
func WithPipelineObserver(ctx context.Context, o PipelineObserver) context.Context {
	return context.WithValue(ctx, pipelineObserverKey{}, o)
}

// pipelinePhase tells ctx's observer phase starts, and returns what ends it;
// a no-op with none.
func pipelinePhase(ctx context.Context, phase string) func() {
	if o, ok := ctx.Value(pipelineObserverKey{}).(PipelineObserver); ok {
		return o.PipelinePhase(phase)
	}
	return func() {}
}
