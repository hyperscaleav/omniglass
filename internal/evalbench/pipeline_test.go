package evalbench

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A step that fell behind keeps its ticks running through the drain, long
// after the stream ended. The busy share is the time inside the measured
// window over its length, so it never passes 1 (it read 2.2 to 6.8 when the
// whole run's pass time was divided by the stream's seconds); the time the
// passes ran on after the window is reported apart.
func TestBusyShareCountsOnlyTheWindowAndNeverPassesOne(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	at := func(s float64) time.Time { return t0.Add(time.Duration(s * float64(time.Second))) }
	from, to := at(0), at(60)
	// One replica whose tick is never idle: a pass from the window's start to
	// 200 s, 140 s of it in the drain, and the sweep busy 6 s in the window.
	tick := [][]span{{{at(0), at(200)}}}
	sweep := [][]span{{{at(10), at(13)}, {at(20), at(23)}}}
	b := busyOf(tick, sweep, from, to)
	if b.Tick != 1 || b.Sweep != 0.1 {
		t.Errorf("busy %v / %v, want 1 and 0.1", b.Tick, b.Sweep)
	}
	if b.TickAfterS != 140 || b.SweepAfterS != 0 {
		t.Errorf("after the window: %v s / %v s, want 140 and 0", b.TickAfterS, b.SweepAfterS)
	}
	// Passes before the window (a warm-up) do not count, and the share is the
	// busiest replica's.
	b = busyOf([][]span{{{at(-30), at(-10)}, {at(0), at(15)}}, {{at(0), at(30)}}}, nil, from, to)
	if b.Tick != 0.5 || b.Sweep != 0 {
		t.Errorf("busy %v / %v, want 0.5 (the busiest replica) and 0", b.Tick, b.Sweep)
	}
	if b := busyOf(nil, nil, from, from); b.Tick != 0 || b.Sweep != 0 {
		t.Errorf("an empty window is busy %+v", b)
	}
}

// A phase reports what its passes did, read off the loop phase's counters
// before and after: visits, units, skips, statements and the database time,
// commits and the time they took. What happens outside the phase is not in
// it, and a phase with no pass is left out.
func TestPipelinePhaseCountsWhatItsPassesDid(t *testing.T) {
	t.Parallel()
	l := &ledger{}
	k := kindIndex(storage.EvalComponentEvent)
	b := &l.b[PhaseCalc][k]
	b.statements.Add(100) // before the phase: not its own
	b.visited.Add(100)
	done := l.PipelinePhase(storage.PipelineEventPass)
	b.calls.Add(2)
	b.visited.Add(40)
	b.skips.Add(15)
	b.evaluations.Add(25)
	b.transitions.Add(4)
	b.statements.Add(9)
	b.dbNanos.Add(int64(30 * time.Millisecond))
	b.commits.Add(3)
	b.commitNanos.Add(int64(12 * time.Millisecond))
	done()
	b.statements.Add(7) // after the phase: not its own
	b.commits.Add(7)
	ph := pipelinePhases([]*ledger{l})
	if len(ph) != 1 || ph[0].Phase != storage.PipelineEventPass || ph[0].Passes != 1 {
		t.Fatalf("phases %+v, want the event pass alone, one pass", ph)
	}
	p, kind := ph[0], string(storage.EvalComponentEvent)
	if p.Units[kind] != 2 || p.Visited[kind] != 40 || p.Skips[kind] != 15 || p.Evaluations[kind] != 25 || p.Transitions[kind] != 4 {
		t.Errorf("units %v visited %v skips %v evaluations %v transitions %v, want 2, 40, 15, 25, 4", p.Units, p.Visited, p.Skips, p.Evaluations, p.Transitions)
	}
	if p.Statements != 9 || p.DBMs != 30 || p.Commits != 3 || p.CommitMs != 12 {
		t.Errorf("statements %d in %v ms, commits %d in %v ms; want 9 in 30, 3 in 12", p.Statements, p.DBMs, p.Commits, p.CommitMs)
	}
}

// A replica's statements are booked by the ledger's tracer: every statement
// of a phase counts one with its time, and a commit counts as a commit too.
func TestTracerBooksStatementsAndCommits(t *testing.T) {
	t.Parallel()
	l := &ledger{}
	ctx := l.on(context.Background(), PhaseCalc)
	run := func(sql string) {
		c := l.TraceQueryStart(ctx, nil, pgx.TraceQueryStartData{SQL: sql})
		time.Sleep(2 * time.Millisecond)
		l.TraceQueryEnd(c, nil, pgx.TraceQueryEndData{})
	}
	run("select 1")
	run("update t set a = 1")
	run(" COMMIT ")
	var statements, commits, dbNanos, commitNanos int64
	for k := range nKinds {
		b := &l.b[PhaseCalc][k]
		statements += b.statements.Load()
		commits += b.commits.Load()
		dbNanos += b.dbNanos.Load()
		commitNanos += b.commitNanos.Load()
	}
	if statements != 3 || commits != 1 {
		t.Errorf("%d statements and %d commits, want 3 and 1", statements, commits)
	}
	if commitNanos < int64(time.Millisecond) || dbNanos < commitNanos+2*int64(time.Millisecond) {
		t.Errorf("database time %v and commit time %v, want the commit's time inside the whole", time.Duration(dbNanos), time.Duration(commitNanos))
	}
	// A statement outside any phase is nobody's.
	c := l.TraceQueryStart(context.Background(), nil, pgx.TraceQueryStartData{SQL: "commit"})
	l.TraceQueryEnd(c, nil, pgx.TraceQueryEndData{})
	var after int64
	for p := range nPhases {
		for k := range nKinds {
			after += l.b[p][k].commits.Load()
		}
	}
	if after != 1 {
		t.Errorf("%d commits after one outside a phase, want still 1", after)
	}
}

// An evaluation's account books its visits, skips and evaluations on the
// phase and kind it ran in.
func TestAccountBooksVisitsOnItsPhaseAndKind(t *testing.T) {
	t.Parallel()
	l := &ledger{}
	a := phaseAccount{l, PhaseCalc}
	a.Evaluated(storage.EvalCost{Kind: storage.EvalSystemEvent, Evaluations: 3, Transitions: 1, Skips: 4, Visited: 7, Took: time.Millisecond})
	a.Evaluated(storage.EvalCost{Kind: storage.EvalSystemEvent, Evaluations: 1, Visited: 2})
	b := &l.b[PhaseCalc][kindIndex(storage.EvalSystemEvent)]
	if b.visited.Load() != 9 || b.skips.Load() != 4 || b.evaluations.Load() != 4 || b.transitions.Load() != 1 || b.calls.Load() != 2 {
		t.Errorf("visited %d skips %d evaluations %d transitions %d calls %d, want 9, 4, 4, 1, 2",
			b.visited.Load(), b.skips.Load(), b.evaluations.Load(), b.transitions.Load(), b.calls.Load())
	}
}
