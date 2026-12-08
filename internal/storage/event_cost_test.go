package storage_test

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// evalStatements counts the statements issued on the account of one rule kind.
type evalStatements struct {
	mu    sync.Mutex
	n     int
	evals int
}

func (e *evalStatements) Evaluated(c storage.EvalCost) {
	if c.Kind != storage.EvalComponentEvent {
		return
	}
	e.mu.Lock()
	e.evals += c.Evaluations
	e.mu.Unlock()
}

func (e *evalStatements) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	if k, ok := storage.EvalKindOf(ctx); ok && k == storage.EvalComponentEvent {
		e.mu.Lock()
		e.n++
		e.mu.Unlock()
	}
	return ctx
}

func (e *evalStatements) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// The tick evaluates a component event rule in no more statements than the
// ingest transaction did (#3355): the batch reads its newest samples, owners,
// firings and streaks once, so a series costs the share of a few statements and
// not a few of its own.
func TestEventStatementsPerEvaluationOnTheTickAreAtMostIngests(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()
	const n = 12
	names := make([]string, 0, 2*n)
	for i := range 2 * n {
		name := fmt.Sprintf("due-c%02d", i)
		if _, err := f.gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: name}, f.all, f.all, f.all, f.all, f.all); err != nil {
			t.Fatal(err)
		}
		names = append(names, name)
	}
	hotRule(t, f, names...)
	measure := func(name string, comps []string, value float64, alarms int) (statements, evals int) {
		t.Helper()
		acct := &evalStatements{}
		gw, err := storage.NewPG(ctx, f.dsn, storage.WithQueryTracer(acct))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(gw.Close)
		ev, err := gw.Evaluator(name)
		if err != nil {
			t.Fatal(err)
		}
		ctx := storage.WithEvalAccount(ctx, acct)
		b := storage.IngestBatch{BatchID: fmt.Sprintf("due-%s-%v", name, value), Writer: storage.OutpostWriter("", "")}
		for _, c := range comps {
			b.Groups = append(b.Groups, storage.IngestGroup{TaskID: "t-" + c, Writer: storage.OutpostWriter(c, "ep-"+c),
				Metrics: []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: c, Key: "room-temperature", Value: value, Source: "poll", TS: time.Now()}}})
		}
		if res, err := ev.Land(ctx, b); err != nil || !res.Landed {
			t.Fatalf("%s land: %+v, %v", name, res, err)
		}
		if _, err := ev.CalcTick(ctx); err != nil {
			t.Fatal(err)
		}
		for _, c := range comps {
			if n := openAlarms(t, f, c); n != alarms {
				t.Fatalf("%s: %s has %d alarms, want %d", name, c, n, alarms)
			}
		}
		acct.mu.Lock()
		defer acct.mu.Unlock()
		return acct.n, acct.evals
	}
	for _, c := range []struct {
		what  string
		value float64
		// alarms is what each component holds once evaluated: the transition
		// raises one, a steady reading holds none.
		alarms int
		// atMost is the tick's cost as a share of ingest's: a transition
		// is the same writes wherever it runs, so only a steady reading
		// shows what the batch's shared reads save.
		atMost float64
	}{{"steady", 20, 0, 0.5}, {"transition", 35, 1, 1}} {
		baseStmts, baseEvals := measure("per-mark-serial", names[:n], c.value, c.alarms)
		tickStmts, tickEvals := measure("production", names[n:], c.value, c.alarms)
		if baseEvals == 0 || tickEvals == 0 {
			t.Fatalf("%s: evaluations: ingest %d, tick %d", c.what, baseEvals, tickEvals)
		}
		base, tick := float64(baseStmts)/float64(baseEvals), float64(tickStmts)/float64(tickEvals)
		t.Logf("%s: component event statements per evaluation: ingest %.1f (%d/%d), tick %.1f (%d/%d)", c.what, base, baseStmts, baseEvals, tick, tickStmts, tickEvals)
		if tick > base*c.atMost {
			t.Fatalf("%s: the tick costs %.1f statements an evaluation, ingest %.1f: want at most %.0f%% of ingest's", c.what, tick, base, c.atMost*100)
		}
	}
}
