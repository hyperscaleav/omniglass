package storage

import (
	"context"
	"time"
)

// The evaluation pipeline (#3249, ADR-3359): production's way of evaluating
// rules, one slice at a time. Calc, both tiers, is on it: the tick claims a
// batch of due marks (SKIP LOCKED), serves them rule by rule in one
// transaction (set-based reads, a fingerprint skip for an owner whose inputs
// read as they did when last evaluated, one statement per table to write the
// outcome), and commits synchronously. A component's owner key comes from an
// in-memory map, kept current from the writes that move it. It is the bench's
// owner-map candidate's calc path, the same code (batchEvaluator.serveBatches
// and ownerMap), not a copy of it; the event rule paths are still ingest's
// and the sweep's, and move onto it in later slices.
//
// What it keeps from the evaluators it replaces: a failed evaluation leaves
// its mark, so it is retried (deferCalcMark's backoff); a batch that fails is
// rolled back whole and served again by today's per-mark path; and a
// remembered fingerprint expires (fingerprintTTL), so a steady owner is
// evaluated at least about hourly and a metric output the skip would leave
// stale is rewritten at calcOutputRefresh.

// PipelineOptions are the pipeline's knobs; zero takes the default.
type PipelineOptions struct {
	// BatchSize is the most marks one claim serves in one transaction.
	BatchSize int
	// Now is the clock fingerprints age by: time.Now unless a test sets it.
	Now func() time.Time
}

// Pipeline evaluates rules in set-based batches per rule per tick.
type Pipeline struct{ e *batchEvaluator }

// NewPipeline builds the pipeline on p. It is the one constructor: the
// server's calc tick (PG.CalcTick) and the bench's production candidate both
// come through it.
func NewPipeline(p *PG, o PipelineOptions) *Pipeline {
	eo := EvaluatorOptions{BatchSize: o.BatchSize, Now: o.Now}.withDefaults()
	return &Pipeline{e: newBatchEvaluator(p, "production", eo, batchMode{skip: true, ownerMap: true})}
}

// Start builds the owner map. CalcTick does it on its first pass when it has
// not been, so a caller need not; the bench calls it before the run.
func (pl *Pipeline) Start(ctx context.Context) error {
	if pl.e.owners.isBuilt() {
		return nil
	}
	return pl.e.Start(ctx)
}

// CalcTick is one pass of the calc tick: the folds' marks move, the windows
// that came due are marked, and up to baselineCalcBatch due marks of the keys
// this replica holds are served in batches, the component tier's then the
// system tier's. It reports what it served, deferred and left pending.
func (pl *Pipeline) CalcTick(ctx context.Context) (CalcDrain, error) {
	if err := pl.Start(ctx); err != nil {
		return CalcDrain{}, err
	}
	e := pl.e
	return e.p.drainCalcOwned(ctx, baselineCalcBatch, func() heldKeys { return e.ownedKeys(ctx) }, e.serveBatches)
}

// Stats is the owner map's size and upkeep.
func (pl *Pipeline) Stats() EvaluatorStats { return pl.e.Stats() }

// CalcTick is the server's calc tick: one pass of the gateway's pipeline,
// built on first use.
func (p *PG) CalcTick(ctx context.Context) (CalcDrain, error) {
	p.pipelineOnce.Do(func() { p.pipeline = NewPipeline(p, PipelineOptions{}) })
	return p.pipeline.CalcTick(ctx)
}

// productionEvaluator is the pipeline as the bench drives it: calc on the
// pipeline, a component event rule judged in the landing's transaction and
// the sweep as today's, since those move onto the pipeline in later slices.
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
