package storage_test

import (
	"sync"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// phaseLog records the phases of a tick an observer was told, in order.
type phaseLog struct {
	mu            sync.Mutex
	began, ended  []string
	visitedByKind map[storage.EvalKind]int
}

func (p *phaseLog) PipelinePhase(phase string) func() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.began = append(p.began, phase)
	return func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.ended = append(p.ended, phase)
	}
}

func (p *phaseLog) Evaluated(c storage.EvalCost) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.visitedByKind == nil {
		p.visitedByKind = map[storage.EvalKind]int{}
	}
	p.visitedByKind[c.Kind] += c.Visited
}

// A calc tick tells its observer each phase as it starts and ends, in the
// order it runs them, and each evaluation reports the owners it visited, so a
// bench can read a phase's visits beside its evaluations.
func TestACalcTickTellsItsObserverEachPhaseAndCountsVisits(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	spec := storage.SystemEventRuleSpec{ComponentRead: scope.Set{All: true}, SystemRead: scope.Set{All: true}, Name: "hot-lamp",
		FireCriteria: sp(`slot.projection["light-source-hours"] > 100`), Severity: sp("high")}
	if _, err := createBoundRule(f.ctx, f.gw, "classroom-std", spec); err != nil {
		t.Fatal(err)
	}
	if err := insertMetrics(f.ctx, f.gw, []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: f.projectorN,
		Key: "light-source-hours", Value: 150, TS: time.Now()}}); err != nil {
		t.Fatal(err)
	}
	log := &phaseLog{}
	ctx := storage.WithEvalAccount(storage.WithPipelineObserver(f.ctx, log), log)
	if _, err := f.gw.CalcTick(ctx); err != nil {
		t.Fatal(err)
	}
	want := []string{storage.PipelineEventPass, storage.PipelineCalcDrain, storage.PipelineSystemPass}
	if len(log.began) != 3 || len(log.ended) != 3 {
		t.Fatalf("began %v, ended %v, want the three phases each way", log.began, log.ended)
	}
	for i, p := range want {
		if log.began[i] != p || log.ended[i] != p {
			t.Errorf("phase %d began %q, ended %q, want %q", i, log.began[i], log.ended[i], p)
		}
	}
	if log.visitedByKind[storage.EvalSystemEvent] < 1 {
		t.Errorf("visits by kind %v, want the system event pass to have visited the system", log.visitedByKind)
	}
}
