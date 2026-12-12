package evalbench

import (
	"context"
	"strings"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The accounting: what each phase of the loop and each rule kind cost,
// aggregated in memory (atomic counters, fixed buckets), never written per
// evaluation. The query tracer attributes every statement the gateway's pool
// issues to the phase the bench ran it under and, inside an evaluation, to
// the evaluation's rule kind (storage.EvalKindOf); the account takes each
// evaluation's own report (storage.EvalAccount).

// Phase is one step of the bench loop.
type Phase int

const (
	PhaseIngest Phase = iota // landing a batch, with what is evaluated at ingest
	PhaseCalc                // one calc tick
	PhaseSweep               // one rule sweep
	PhaseDrain               // one pass of the outbox worker (#3354)
	nPhases
)

func (p Phase) String() string {
	return [...]string{"ingest", "calc_tick", "sweep", "outbox_drain"}[p]
}

// kindIndex is a statement's bucket: 0 for none (the phase's own work, a
// landing's writes or a tick's claims), else the rule kind's.
func kindIndex(k storage.EvalKind) int {
	if k == ActionKind {
		return kindAction
	}
	for i, kk := range storage.EvalKinds() {
		if kk == k {
			return i + 1
		}
	}
	return 0
}

// ActionKind is the action rule's bucket and rows (#3354): not one of the
// evaluator's four rule kinds (storage.EvalKinds), it is priced by the outbox
// write an alarm transition makes and the delivery of the row it queued.
const ActionKind storage.EvalKind = "action_rule"

// kindAction is the action bucket's index, after the four rule kinds'.
const kindAction = 5

const nKinds = 6

type phaseKey struct{}

// drainCallKey carries the drainCall one of the outbox worker's calls into
// the store books its statements on.
type drainCallKey struct{}

// drainCall is the statements and database time one call of the outbox
// worker made, counted on the call so the ledger can book them to a delivery
// when the call took a row and to the drain's idle passes when it found none.
type drainCall struct{ statements, nanos atomic.Int64 }

type queryStart struct{}

// stmtStart is what a statement's start leaves on its context for its end:
// when it began, whether it is a commit, and, when it ran inside a pipeline
// phase, the phase (pi) and its shape.
type stmtStart struct {
	at     time.Time
	sh     *shapeInfo
	pi     int
	commit bool
}

// housekeepingSQL is in the statement the system event pass's housekeeping
// opens with (the reload of the keys the rules read): what marks a pass as
// one that housekept.
const housekeepingSQL = "array_agg(distinct variable_name order by variable_name)"

// bucket is one phase and kind's totals.
type bucket struct {
	statements, dbNanos             atomic.Int64
	calls, evaluations, transitions atomic.Int64
	skips, visited                  atomic.Int64
	evalNanos                       atomic.Int64
	// commits and commitNanos are the statements that committed a
	// transaction and their time: where a synchronous standby's wait lands.
	commits, commitNanos atomic.Int64
}

// add adds o's totals to b.
func (b *bucket) add(o *bucket) {
	b.statements.Add(o.statements.Load())
	b.dbNanos.Add(o.dbNanos.Load())
	b.calls.Add(o.calls.Load())
	b.evaluations.Add(o.evaluations.Load())
	b.transitions.Add(o.transitions.Load())
	b.skips.Add(o.skips.Load())
	b.visited.Add(o.visited.Load())
	b.evalNanos.Add(o.evalNanos.Load())
	b.commits.Add(o.commits.Load())
	b.commitNanos.Add(o.commitNanos.Load())
}

// ledger is a run's accounting: a tracer for the gateway's pool and an
// account per phase.
type ledger struct {
	b [nPhases][nKinds]bucket
	// classes is each rule's window class by rule id (Fleet.RuleClasses), and
	// cls the evaluations and wall time of each kind in each class.
	classes map[string]string
	cls     [nKinds][nClasses]classBucket
	// apart is each rule kept apart from a system's work, by rule id: the
	// bench's own (apartBench, Fleet.BenchRules) and the platform's
	// (apartPlatform, Fleet.PlatformRules); apartCls their evaluations by
	// kind and class (#3454). The rest are the shipped rules a system binds.
	apart    map[string]int
	apartCls [nApart][nKinds][nClasses]atomic.Int64
	// pipe is the pipeline's phases' totals (pipeline.go).
	pipe pipeLedger
	// tl is the replica's passes, for the outcome stages (stages.go).
	tl *timeline
	// shapes are the statements' shapes, and active the pipeline phase now
	// running on each loop phase, 1 plus its index in pipePhases and 0 for
	// none (shapes.go).
	shapes shapeTable
	active [nPhases]atomic.Int32
}

// The rules kept apart from a system's work.
const (
	apartNone = iota
	apartBench
	apartPlatform
	nApart
)

// classBucket is one kind's evaluations in one window class.
type classBucket struct{ evaluations, nanos atomic.Int64 }

// classTotals reads l's class buckets into t, added to what t holds.
func (l *ledger) addClassTotals(t *[nKinds][nClasses]classTotals) {
	for k := range nKinds {
		for c := range nClasses {
			t[k][c].evaluations += l.cls[k][c].evaluations.Load()
			t[k][c].nanos += l.cls[k][c].nanos.Load()
		}
	}
}

// addApartTotals adds l's evaluations of the rules kept apart, by kind and
// class, to t.
func (l *ledger) addApartTotals(t *[nApart][nKinds][nClasses]int64) {
	for a := range nApart {
		for k := range nKinds {
			for c := range nClasses {
				t[a][k][c] += l.apartCls[a][k][c].Load()
			}
		}
	}
}

// bookClasses shares one evaluation unit's wall time among its rules by
// evaluations, each booked to its rule's window class; a unit that named no
// rule is booked to the unclassified class whole.
func (l *ledger) bookClasses(c storage.EvalCost) {
	ki := kindIndex(c.Kind)
	if ki == 0 || c.Evaluations == 0 {
		return
	}
	total := 0
	for _, n := range c.Rules {
		total += n
	}
	if total == 0 {
		b := &l.cls[ki][classIndex(WindowUnclassified)]
		b.evaluations.Add(int64(c.Evaluations))
		b.nanos.Add(int64(c.Took))
		return
	}
	for id, n := range c.Rules {
		b := &l.cls[ki][classIndex(l.classes[id])]
		b.evaluations.Add(int64(n))
		if a := l.apart[id]; a != apartNone {
			l.apartCls[a][ki][classIndex(l.classes[id])].Add(int64(n))
		}
		b.nanos.Add(int64(c.Took) * int64(n) / int64(max(total, c.Evaluations)))
	}
	if rest := c.Evaluations - total; rest > 0 {
		b := &l.cls[ki][classIndex(WindowUnclassified)]
		b.evaluations.Add(int64(rest))
		b.nanos.Add(int64(c.Took) * int64(rest) / int64(c.Evaluations))
	}
}

// on puts phase and its account on ctx.
func (l *ledger) on(ctx context.Context, p Phase) context.Context {
	ctx = context.WithValue(ctx, phaseKey{}, p)
	if p == PhaseCalc {
		ctx = storage.WithPipelineObserver(ctx, l)
	}
	return storage.WithEvalAccount(ctx, phaseAccount{l, p})
}

func phaseOf(ctx context.Context) (Phase, bool) {
	p, ok := ctx.Value(phaseKey{}).(Phase)
	return p, ok
}

// TraceQueryStart stamps the statement's start on its context.
func (l *ledger) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	p, ok := phaseOf(ctx)
	if !ok {
		return ctx
	}
	if p == PhaseCalc && l.tl != nil && strings.Contains(d.SQL, housekeepingSQL) {
		l.tl.keep.Store(true)
	}
	var st stmtStart
	if a := l.active[p].Load(); a > 0 {
		st.sh, st.pi = l.shapeOf(d.SQL), int(a)-1
		st.commit = st.sh.commit
	} else {
		st.commit = strings.EqualFold(strings.TrimSpace(d.SQL), "commit")
	}
	st.at = time.Now()
	return context.WithValue(ctx, queryStart{}, st)
}

// TraceQueryEnd counts the statement and its time in its bucket, and in its
// shape when a pipeline phase ran it.
func (l *ledger) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, e pgx.TraceQueryEndData) {
	p, ok := phaseOf(ctx)
	if !ok {
		return
	}
	var took int64
	st, _ := ctx.Value(queryStart{}).(stmtStart)
	if !st.at.IsZero() {
		took = int64(time.Since(st.at))
	}
	if dc, ok := ctx.Value(drainCallKey{}).(*drainCall); ok {
		dc.statements.Add(1)
		dc.nanos.Add(took)
		return
	}
	ki := kindAction
	if !storage.OutboxWriteOf(ctx) {
		k, _ := storage.EvalKindOf(ctx)
		ki = kindIndex(k)
	}
	b := &l.b[p][ki]
	b.statements.Add(1)
	b.dbNanos.Add(took)
	if st.commit {
		b.commits.Add(1)
		b.commitNanos.Add(took)
	}
	if st.sh != nil {
		l.bookShape(st.pi, st.sh, time.Duration(took), e.CommandTag.RowsAffected())
	}
}

// bookDrain books one call of the outbox worker: its statements to a
// delivery when it took a row (ok), else to the drain's idle passes, and the
// call's wall time to the delivery.
func (l *ledger) bookDrain(dc *drainCall, ok bool, wall time.Duration) {
	ki := 0
	if ok {
		ki = kindAction
	}
	b := &l.b[PhaseDrain][ki]
	b.statements.Add(dc.statements.Load())
	b.dbNanos.Add(dc.nanos.Load())
	if ok {
		b.calls.Add(1)
		b.evaluations.Add(1)
		b.evalNanos.Add(int64(wall))
	}
}

type phaseAccount struct {
	l *ledger
	p Phase
}

// Evaluated adds one evaluation's report to its phase and kind.
func (a phaseAccount) Evaluated(c storage.EvalCost) {
	b := &a.l.b[a.p][kindIndex(c.Kind)]
	b.calls.Add(1)
	b.evaluations.Add(int64(c.Evaluations))
	b.transitions.Add(int64(c.Transitions))
	b.skips.Add(int64(c.Skips))
	b.visited.Add(int64(c.Visited))
	b.evalNanos.Add(int64(c.Took))
	a.l.bookClasses(c)
}

// Overhead is what the accounting itself costs, measured in process: one
// evaluation's report and one statement's count.
type Overhead struct {
	NanosPerEvaluation float64 `json:"ns_per_evaluation"`
	NanosPerStatement  float64 `json:"ns_per_statement"`
}

// measureOverhead times n reports and n statement counts on a scratch
// ledger.
func measureOverhead(n int) Overhead {
	var l ledger
	acc := phaseAccount{&l, PhaseCalc}
	start := time.Now()
	for range n {
		acc.Evaluated(storage.EvalCost{Kind: storage.EvalSystemCalc, Evaluations: 1, Took: time.Microsecond})
	}
	perEval := time.Since(start)
	ctx := l.on(context.Background(), PhaseCalc)
	start = time.Now()
	for range n {
		l.TraceQueryEnd(l.TraceQueryStart(ctx, nil, pgx.TraceQueryStartData{}), nil, pgx.TraceQueryEndData{})
	}
	perStmt := time.Since(start)
	return Overhead{NanosPerEvaluation: round2(float64(perEval) / float64(n)), NanosPerStatement: round2(float64(perStmt) / float64(n))}
}
