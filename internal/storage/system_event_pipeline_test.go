package storage_test

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest/querycount"
)

// The system event rules are on the pipeline's tick (#3356, ADR-3359): a
// member's sample makes its systems due and the tick evaluates them in
// set-based batches; a streak whose hold runs out with no further sample comes
// due by a stored time; and a system whose members read as they did, with a
// streak pending that has not run out, is passed over.

// skipAccount counts what the tick evaluated and what it passed over.
type skipAccount struct {
	kind                        storage.EvalKind // the rule kind counted; system event when unset
	mu                          sync.Mutex
	evaluated, skipped, visited int
}

func (a *skipAccount) Evaluated(c storage.EvalCost) {
	want := a.kind
	if want == "" {
		want = storage.EvalSystemEvent
	}
	if c.Kind != want {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.evaluated += c.Evaluations
	a.skipped += c.Skips
	a.visited += c.Visited
}

func (a *skipAccount) counts() (evaluated, skipped int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.evaluated, a.skipped
}

// sysTickRig is a bench of systems evaluated by a counting gateway's pipeline.
type sysTickRig struct {
	*ruleBench
	counter *querycount.Counter
	pl      *storage.Pipeline
	cg      *storage.PG
	acct    *skipAccount
	ctx     context.Context
}

func newSysTickRig(t *testing.T, systems int, hold time.Duration) *sysTickRig {
	t.Helper()
	return newSysTickRigVar(t, systems, hold, false)
}

func newSysTickRigVar(t *testing.T, systems int, hold time.Duration, readsVariable bool) *sysTickRig {
	t.Helper()
	bf := newRuleBenchFull(t, systems, hold, readsVariable)
	counter := querycount.New()
	cg, err := storage.NewPG(bf.ctx, bf.dsn, storage.WithQueryTracer(counter))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cg.Close)
	acct := &skipAccount{}
	r := &sysTickRig{ruleBench: bf, counter: counter, cg: cg, acct: acct, ctx: storage.WithEvalAccount(bf.ctx, acct)}
	r.pl = storage.NewPipeline(cg, storage.PipelineOptions{})
	// The first ticks drain what building the bench left due.
	for range 3 {
		if err := r.pl.SystemTick(r.ctx); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

// land reports every projector's signal state, through the counting gateway.
func (r *sysTickRig) land(t *testing.T, value string) {
	t.Helper()
	var evs []storage.PropertySampleWrite
	ts := time.Now().UTC()
	for _, c := range r.projectors {
		evs = append(evs, storage.PropertySampleWrite{OwnerKind: "component", OwnerID: c, Key: "signal-state", Value: value, TS: ts})
	}
	if err := r.cg.InsertPropertySamples(r.ctx, storage.PushWriter(), evs); err != nil {
		t.Fatal(err)
	}
}

func (r *sysTickRig) tick(t *testing.T) {
	t.Helper()
	if err := r.pl.SystemTick(r.ctx); err != nil {
		t.Fatal(err)
	}
}

func (r *sysTickRig) openAlarms(t *testing.T) int {
	t.Helper()
	c, err := pgx.Connect(r.ctx, r.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close(r.ctx) }()
	var n int
	if err := c.QueryRow(r.ctx, `select count(*) from alarm where system_event_rule_id is not null and cleared_at is null`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// Each due system a pass reads is counted as visited, once, whether it was
// evaluated or passed over by the skip: the capacity model prices a pass by
// the systems it visits as well as the rules it evaluates (#3454).
func TestASystemPassCountsEachSystemItVisits(t *testing.T) {
	t.Parallel()
	const systems = 5
	r := newSysTickRig(t, systems, 0)
	r.land(t, "lost")
	r.acct.mu.Lock()
	r.acct.visited = 0
	r.acct.mu.Unlock()
	r.tick(t)
	r.acct.mu.Lock()
	defer r.acct.mu.Unlock()
	if r.acct.visited != systems {
		t.Fatalf("a pass over %d due systems counted %d visited", systems, r.acct.visited)
	}
}

// A batch of due systems costs a fixed handful of statements, not a handful a
// system: the slots, values, bindings, held firings and streaks of the whole
// batch are read once each, and its streaks are written once.
func TestSystemEventStatementsPerEvaluationAreAHandfulOnABatch(t *testing.T) {
	t.Parallel()
	for _, readsVariable := range []bool{false, true} {
		t.Run(map[bool]string{false: "no variable", true: "a rule reading a variable"}[readsVariable], func(t *testing.T) {
			t.Parallel()
			statementsPerSystem(t, readsVariable)
		})
	}
}

func statementsPerSystem(t *testing.T, readsVariable bool) {
	const systems = 20
	r := newSysTickRigVar(t, systems, time.Hour, readsVariable)
	r.land(t, "absent")
	before, _ := r.acct.counts()
	r.counter.Reset()
	r.tick(t)
	stmts := r.counter.Summary()
	after, _ := r.acct.counts()
	// Each system's rule is evaluated once per projector in its slot.
	if fills := after - before; fills != systems*2 {
		t.Fatalf("the tick evaluated %d fills, want %d", fills, systems*2)
	}
	per := float64(len(stmts)) / float64(systems)
	t.Logf("%d statements for %d systems (%.2f each)", len(stmts), systems, per)
	if per >= 5 {
		for i, s := range stmts {
			t.Logf("  %02d %s", i, s)
		}
		t.Fatalf("%d statements for %d systems: %.2f each, want under 5", len(stmts), systems, per)
	}
	if got := r.openAlarms(t); got != 0 {
		t.Fatalf("%d alarms open inside the hold, want none", got)
	}
}

// A hold that runs out between samples fires on the first tick after it, with
// no further sample: the outcome lands within the hold plus one tick, and the
// ticks before it evaluate nothing.
func TestASystemHoldFiresOnTheTickAfterItRunsOutWithNoSample(t *testing.T) {
	t.Parallel()
	const hold = 2 * time.Second
	r := newSysTickRig(t, 3, hold)
	r.land(t, "absent")
	r.tick(t)
	if got := r.openAlarms(t); got != 0 {
		t.Fatalf("%d alarms open before the hold ran out, want none", got)
	}
	before, _ := r.acct.counts()
	r.tick(t)
	if after, _ := r.acct.counts(); after != before {
		t.Fatalf("a tick inside the hold evaluated %d systems, want none: a pending streak is read by its due time, not swept", after-before)
	}
	time.Sleep(hold + 200*time.Millisecond)
	r.tick(t)
	if got := r.openAlarms(t); got != 6 {
		t.Fatalf("%d alarms open one tick after the hold ran out with no further sample, want 6 (a projector each of 3 systems)", got)
	}
}

// A system whose members read as they did when it was last evaluated is
// passed over while its streak is pending and has not run out, and evaluated
// again the tick it comes due.
func TestAPendingStreakIsSkippedUntilItsDueTime(t *testing.T) {
	t.Parallel()
	const hold = 2 * time.Second
	r := newSysTickRig(t, 4, hold)
	r.land(t, "absent")
	r.tick(t)
	_, skippedBefore := r.acct.counts()
	evaluatedBefore, _ := r.acct.counts()
	// The same reading again marks the systems due, but nothing they read moved.
	r.land(t, "absent")
	r.tick(t)
	evaluated, skipped := r.acct.counts()
	if skipped-skippedBefore != 4 || evaluated != evaluatedBefore {
		t.Fatalf("a repeated reading under a pending streak evaluated %d fills and skipped %d systems, want 0 and 4", evaluated-evaluatedBefore, skipped-skippedBefore)
	}
	time.Sleep(hold + 200*time.Millisecond)
	r.land(t, "absent")
	r.tick(t)
	if got := r.openAlarms(t); got != 8 {
		t.Fatalf("%d alarms open once the streak came due, want 8: the skip held a due streak back", got)
	}
}

// varRule is the fixture with a rule firing while a projector's light source
// hours exceed the variable max-rtt (100 on the platform), the projector at 80.
func varRule(t *testing.T, hold time.Duration) *sysAlarmFixture {
	t.Helper()
	f := newRuleFixture(t)
	if _, err := f.gw.CreateVariable(f.ctx, "", storage.VariableSpec{Name: "max-rtt", ValueType: "float", OwnerKind: "platform",
		Value: json.RawMessage("100"), OwnerRead: f.all}, f.all); err != nil {
		t.Fatal(err)
	}
	spec := storage.SystemEventRuleSpec{ComponentRead: scope.Set{All: true}, Name: "slow-projector",
		FireCriteria: sp(`slot.projection["light-source-hours"] > var["max-rtt"]`), Severity: sp("high"), VariableRead: f.all}
	if hold > 0 {
		spec.FireSustain = &hold
	}
	if _, err := createBoundRule(f.ctx, f.gw, "classroom-std", spec); err != nil {
		t.Fatal(err)
	}
	if err := insertMetrics(f.ctx, f.gw, []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: f.projectorN,
		Key: "light-source-hours", Value: 80, TS: time.Now()}}); err != nil {
		t.Fatal(err)
	}
	f.sweep(t)
	return f
}

func (f *sysAlarmFixture) setHQVariable(t *testing.T, value string) *storage.Variable {
	t.Helper()
	hq := "hq"
	v, err := f.gw.CreateVariable(f.ctx, "", storage.VariableSpec{Name: "max-rtt", ValueType: "float", OwnerKind: "location",
		OwnerName: &hq, Value: json.RawMessage(value), OwnerRead: f.all}, f.all)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// A variable write that makes a system's rule fire is evaluated on the next
// tick, not passed over by the fingerprint skip (the members' values did not
// move) until its remembered fingerprint expires.
func TestAVariableWriteIsEvaluatedOnTheNextTickNotSkipped(t *testing.T) {
	t.Parallel()
	f := varRule(t, 0)
	f.sweep(t) // a steady system the skip now remembers
	if n := len(f.open(t)); n != 0 {
		t.Fatalf("%d open alarms under 100, want none", n)
	}
	f.setHQVariable(t, "50")
	f.sweep(t)
	if n := len(f.open(t)); n != 1 {
		t.Fatalf("%d open alarms on the tick after a variable made the rule hold, want one", n)
	}
}

// A variable write that makes a pending streak's criteria stop holding ends
// the streak on the next tick, not at its due time.
func TestAVariableWriteEndsAPendingStreakOnTheNextTick(t *testing.T) {
	t.Parallel()
	f := varRule(t, time.Hour)
	v := f.setHQVariable(t, "50")
	f.sweep(t)
	streaks := func() int {
		t.Helper()
		return len(f.rows(t, `select identity from system_event_rule_state where system_id = $1::uuid`, f.sysID))
	}
	if streaks() != 1 {
		t.Fatalf("%d streaks pending under 50, want one", streaks())
	}
	f.sweep(t) // nothing moved: the skip passes it over
	if _, err := f.gw.UpdateVariable(f.ctx, "", v.ID, storage.VariablePatch{Value: json.RawMessage("200")}, f.all, f.all, true); err != nil {
		t.Fatal(err)
	}
	f.sweep(t)
	if n := streaks(); n != 0 {
		t.Fatalf("%d streaks pending after a variable made the criteria stop holding, want none: the skip held it until its due time", n)
	}
}

// The fingerprint holds the variables a rule reads, resolved down each owner's
// cascade (#3356): the same reading with the variables unchanged is passed
// over, and with one changed behind the gateway's back (no variable write, so
// no mark) is evaluated again, on each tier.
func TestTheSystemSkipHoldsTheResolvedVariables(t *testing.T) {
	t.Parallel()
	f := varRule(t, 0)
	acct := &skipAccount{}
	ctx := storage.WithEvalAccount(f.ctx, acct)
	tick := func() {
		t.Helper()
		if _, err := f.gw.CalcTick(ctx); err != nil {
			t.Fatal(err)
		}
	}
	hours := func() {
		t.Helper()
		if err := insertMetrics(f.ctx, f.gw, []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: f.projectorN,
			Key: "light-source-hours", Value: 80, TS: time.Now()}}); err != nil {
			t.Fatal(err)
		}
	}
	hours()
	tick() // evaluated, remembered
	_, skipped := acct.counts()
	hours()
	tick()
	if _, got := acct.counts(); got != skipped+1 {
		t.Fatalf("an unchanged reading under an unchanged variable skipped %d systems, want 1", got-skipped)
	}
	execDirect(t, f.ctx, f.dsn, `update variable set value = '50' where name = 'max-rtt'`)
	hours()
	tick()
	if _, got := acct.counts(); got != skipped+1 {
		t.Fatalf("a changed variable was passed over by the skip")
	}
	if n := len(f.open(t)); n != 1 {
		t.Fatalf("%d open alarms under the lowered variable, want one", n)
	}
}

func TestTheComponentEventSkipHoldsTheResolvedVariables(t *testing.T) {
	t.Parallel()
	r := newVarRig(t)
	acct := &skipAccount{kind: storage.EvalComponentEvent}
	r.ctx = storage.WithEvalAccount(r.ctx, acct)
	r.rtt("e-1", 80)
	_, skipped := acct.counts()
	r.rtt("e-1", 80)
	if _, got := acct.counts(); got != skipped+1 {
		t.Fatalf("an unchanged reading under an unchanged variable skipped %d series, want 1", got-skipped)
	}
	mustExec(t, r.f.conn, `update variable set value = '50' where name = 'max-rtt'`)
	r.rtt("e-1", 80)
	if _, got := acct.counts(); got != skipped+1 {
		t.Fatalf("a changed variable was passed over by the skip")
	}
	r.expectOpen("e-1", 1)
}

func TestTheCalcSkipHoldsTheResolvedVariables(t *testing.T) {
	t.Parallel()
	r := newEvalRig(t)
	if _, err := r.gw.CreateVariable(r.ctx, "", storage.VariableSpec{Name: "offset", ValueType: "float", OwnerKind: "platform", Value: []byte("1")}, r.all); err != nil {
		t.Fatal(err)
	}
	if _, err := r.create(storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, VariableRead: r.all, Name: "temp-offset", OwnerKind: rules.OwnerComponent,
		Inputs: []rules.CalcInput{{Alias: "t", Key: "room-temperature"}}, Reduce: rules.CalcReduce{Expr: `avg(t) + var["offset"]`}, OutputKey: "avg-temp"}); err != nil {
		t.Fatal(err)
	}
	acct := &skipAccount{kind: storage.EvalComponentCalc}
	ctx := storage.WithEvalAccount(r.ctx, acct)
	pl := storage.NewPipeline(r.gw, storage.PipelineOptions{})
	tick := func() {
		t.Helper()
		if _, err := pl.CalcTick(ctx); err != nil {
			t.Fatal(err)
		}
	}
	r.metric("room-temperature", "", 20)
	tick()
	if got := len(r.calculated("avg-temp")); got != 1 {
		t.Fatalf("%d calculated rows, want 1", got)
	}
	_, skipped := acct.counts()
	// An unchanged landing marks nothing (#3358); an owner its rule has not
	// computed on for a while is marked again, and the skip passes it over.
	mustExec(t, r.conn, `update component_calc_rule_state set computed_at = computed_at - interval '3 hours'`)
	r.metric("room-temperature", "", 20)
	tick()
	if _, got := acct.counts(); got != skipped+1 {
		t.Fatalf("an unchanged input under an unchanged variable skipped %d owners, want 1", got-skipped)
	}
	mustExec(t, r.conn, `update variable set value = '5' where name = 'offset'`)
	r.metric("room-temperature", "", 20)
	tick()
	if _, got := acct.counts(); got != skipped+1 {
		t.Fatalf("a changed variable was passed over by the skip")
	}
	if got := len(r.calculated("avg-temp")); got != 2 {
		t.Fatalf("%d calculated rows after the variable moved, want 2", got)
	}
}

// execDirect runs a statement on a connection of its own, behind the gateway's
// back: no write path, so no mark.
func execDirect(t *testing.T, ctx context.Context, dsn, sql string) {
	t.Helper()
	c, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close(ctx) }()
	if _, err := c.Exec(ctx, sql); err != nil {
		t.Fatal(err)
	}
}

// A calc drain that spends its time budget does not hold the tick's system
// event pass back (#3419): with more calc marks due than the budget serves,
// the tick still evaluates the systems a sample made due, and the marks left
// are served, none lost, by the ticks after. The component event pass runs
// before the drain, so no drain can starve it.
func TestTheSystemEventPassRunsOnATickWhoseCalcDrainSpendsItsBudget(t *testing.T) {
	t.Parallel()
	r := newSysTickRig(t, 3, 0)
	all := scope.Set{All: true}
	if _, err := r.gw.CreateMetricType(r.ctx, "", storage.MetricTypeSpec{Name: "avg-temp", DataType: "float"}); err != nil {
		t.Fatal(err)
	}
	spec := storage.CalcRuleSpec{ComponentRead: all, Name: "temp-mean", OwnerKind: rules.OwnerComponent,
		Inputs: []rules.CalcInput{{Alias: "t", Key: "room-temperature"}}, Reduce: rules.CalcReduce{Expr: "avg(t)"}, OutputKey: "avg-temp"}
	if _, err := r.gw.CreateCalcRule(r.ctx, "", spec, all); err != nil {
		t.Fatal(err)
	}
	if err := r.gw.BindCalcRuleEverywhere(r.ctx, rules.OwnerComponent, "temp-mean"); err != nil {
		t.Fatal(err)
	}
	// A budget no claim fits in: each tick computes one claim (#3419).
	pl := storage.NewPipeline(r.cg, storage.PipelineOptions{BatchSize: 2, CalcBudget: time.Nanosecond})
	var ws []storage.MetricSampleWrite
	for i, c := range r.projectors {
		ws = append(ws, storage.MetricSampleWrite{OwnerKind: "component", OwnerID: c, Key: "room-temperature", Value: float64(i), Source: "test", TS: time.Now()})
	}
	if err := r.cg.InsertMetricSamples(r.ctx, storage.PushWriter(), ws); err != nil {
		t.Fatal(err)
	}
	r.land(t, "absent")
	sys := &skipAccount{}
	ctx := storage.WithEvalAccount(r.ctx, sys)
	d, err := pl.CalcTick(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if d.Served != 1 || d.Depth != 5 {
		t.Fatalf("the first tick served %d calc marks and left %d, want 1 and 5: the budget did not end the drain", d.Served, d.Depth)
	}
	if got, _ := sys.counts(); got != 6 {
		t.Fatalf("the tick evaluated %d system fills, want 6: the calc drain held the system event pass back", got)
	}
	if got := r.openAlarms(t); got != 6 {
		t.Fatalf("%d alarms open after the tick, want 6", got)
	}
	for _, left := range []int{4, 3, 2, 1, 0} {
		d, err := pl.CalcTick(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if d.Served != 1 || d.Depth != left {
			t.Fatalf("a later tick served %d and left %d, want 1 and %d", d.Served, d.Depth, left)
		}
	}
	c, err := pgx.Connect(r.ctx, r.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close(r.ctx) }()
	var n int
	if err := c.QueryRow(r.ctx, `select count(*) from component_calc_rule_state where error = ''`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != len(r.projectors) {
		t.Fatalf("%d owners computed, want %d", n, len(r.projectors))
	}
}

// A batch whose fires belong to a rule another rule explains writes them as a
// batch, not one transition at a time (#3447): forty no-picture alarms raised
// at once cost what they cost with no rule explaining them, plus a fixed
// handful for the batch (the reads that find their roots, and a second round
// of writes for each system's second raise), never a handful a raise.
func TestFiresOfAnExplainedRuleAreWrittenAsABatch(t *testing.T) {
	t.Parallel()
	const systems = 20
	plain := statementsRaising(t, systems, false)
	explained := statementsRaising(t, systems, true)
	t.Logf("%d statements raising %d alarms, %d with a rule explaining them", plain, systems*2, explained)
	if explained > plain+10 {
		t.Fatalf("%d statements raising %d alarms of an explained rule, against %d of a rule nothing explains: the fires were written one at a time", explained, systems*2, plain)
	}
}

// statementsRaising is how many statements the tick that raises a no-picture
// alarm on each projector of systems systems takes, with a rule bound that
// explains no-picture (and does not fire) when explains is set.
func statementsRaising(t *testing.T, systems int, explains bool) int {
	t.Helper()
	r := newSysTickRig(t, systems, 0)
	if explains {
		if _, err := createBoundRule(r.ctx, r.gw, "bench-std", storage.SystemEventRuleSpec{ComponentRead: scope.Set{All: true}, Name: "input-nine",
			FireCriteria: sp(`slot.projection["video-input"] == "hdmi9"`), ClearCriteria: sp(`slot.projection["video-input"] != "hdmi9"`),
			Severity: sp("high"), Explains: []string{"no-picture"}}); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		r.tick(t)
	}
	r.land(t, "absent")
	r.counter.Reset()
	r.tick(t)
	n := len(r.counter.Summary())
	if got := r.openAlarms(t); got != systems*2 {
		t.Fatalf("%d alarms open, want %d", got, systems*2)
	}
	return n
}
