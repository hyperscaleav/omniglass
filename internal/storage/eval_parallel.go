package storage

import (
	"context"
	"sync"
	"time"
)

// Candidate 2 (#3340, #3249): per mark, in parallel. The same per-mark work
// as today's evaluators, each mark, streak or system in a transaction of its
// own, by workers goroutines at once: the calc marks claimed with SKIP
// LOCKED (serveCalcMark), so no two workers serve one, and the sweep's due
// streaks and due systems split among the workers. Ingest is today's.
type parallelEvaluator struct {
	p       *PG
	workers int
}

func (e parallelEvaluator) Name() string { return "per-mark-parallel" }

func (e parallelEvaluator) Land(ctx context.Context, b IngestBatch) (LandResult, error) {
	return e.p.LandBatch(withIngestEvents(ctx, eventsJudged), b)
}

func (e parallelEvaluator) CalcTick(ctx context.Context) (CalcDrain, error) {
	return e.p.drainCalcWith(withIngestEvents(ctx, eventsJudged), baselineCalcBatch, e.serveMarks)
}

func (e parallelEvaluator) Sweep(ctx context.Context, now time.Time) error {
	return e.p.sweepEventRulesWith(ctx, now, e.sweepStreaks, e.evaluateSystems)
}

// serveMarks runs serveMarksSerially on every worker at once, the limit
// shared: each worker stops when the queue has nothing due for it or the
// pass has served limit marks between them.
func (e parallelEvaluator) serveMarks(ctx context.Context, owned heldKeys, limit int) (int, int, error) {
	var (
		mu               sync.Mutex
		served, deferred int
		firstErr         error
		wg               sync.WaitGroup
	)
	take := func() bool {
		mu.Lock()
		defer mu.Unlock()
		return firstErr == nil && served+deferred < limit
	}
	for range e.workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			held := []string{}
			for take() {
				res, err := e.p.serveCalcMark(ctx, owned, held)
				mu.Lock()
				switch {
				case err != nil:
					if firstErr == nil {
						firstErr = err
					}
				case res.outcome == markHeld:
					held = append(held, res.ruleID)
				case res.outcome == markServed:
					served++
				case res.outcome == markDeferred:
					deferred++
				}
				mu.Unlock()
				if err != nil || res.outcome == markNone {
					return
				}
			}
		}()
	}
	wg.Wait()
	return served, deferred, firstErr
}

// eachOn runs fn over items on the workers, each item once.
func eachOn[T any](workers int, items []T, fn func(T)) {
	next := make(chan T)
	var wg sync.WaitGroup
	for range min(workers, len(items)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for it := range next {
				fn(it)
			}
		}()
	}
	for _, it := range items {
		next <- it
	}
	close(next)
	wg.Wait()
}

// sweepStreaks acts on the due streaks on the workers, each in a
// transaction of its own (sweepStreak).
func (e parallelEvaluator) sweepStreaks(ctx context.Context, dues []dueStreak) {
	eachOn(e.workers, dues, func(d dueStreak) {
		if err := e.p.sweepStreak(ctx, d); err != nil {
			e.p.streakSweepFailed(d, err)
		}
	})
}

// evaluateSystems evaluates the due systems on the workers, each in a
// transaction of its own (evaluateSystemRules).
func (e parallelEvaluator) evaluateSystems(ctx context.Context, ids []string, now time.Time) {
	eachOn(e.workers, ids, func(id string) {
		if err := e.p.evaluateSystemRules(ctx, id, now); err != nil {
			e.p.systemEvaluationFailed(id, err)
		}
	})
}
