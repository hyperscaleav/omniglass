package storage_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/expression"
	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// varRig is the health fixture with two campuses, east and west, a product
// with one component in each (e-1, w-1), a platform variable max-rtt at 100,
// and an operator rule rtt-high on icmp-rtt-avg that fires above
// var["max-rtt"], bound to the product (#3255).
type varRig struct {
	f   *healthFixture
	ctx context.Context
	t   *testing.T
	p   storage.Product
}

func newVarRig(t *testing.T) *varRig {
	t.Helper()
	f := newHealthFixture(t)
	r := &varRig{f: f, ctx: context.Background(), t: t}
	r.p = storagetest.MintProduct(t, r.ctx, f.gw, "display")
	for _, l := range []string{"east", "west"} {
		if _, err := f.gw.CreateLocation(r.ctx, "", storage.LocationSpec{Name: l, LocationType: "campus"}, f.all, f.all); err != nil {
			t.Fatal(err)
		}
	}
	for name, loc := range map[string]string{"e-1": "east", "w-1": "west"} {
		p, loc := r.p.Name, loc
		if _, err := f.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: name, ProductName: &p, LocationName: &loc},
			f.all, f.all, f.all, f.all, f.all); err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
	}
	// Each is pinged: icmp-rtt-avg is a key only the icmp probe lands, so a
	// rule on it fits where an icmp endpoint is (#3257).
	mustExec(t, f.conn, `insert into endpoint (name, transport, component, params)
		select 'icmp', 'icmp', id, '{}'::jsonb from component where name in ('e-1', 'w-1')`)
	r.variable("platform", "", "max-rtt", "float", "100")
	if _, err := f.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: "rtt-high", SampleKey: "icmp-rtt-avg",
		Fire: rules.Criteria{Expr: `value > var["max-rtt"]`}, Severity: "high", FireEventType: "rule-fired", ClearEventType: "rule-cleared",
		VariableRead: f.all}, f.all); err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.CreateEventRuleBinding(r.ctx, "", "rtt-high", storage.EventRuleBindingSpec{Product: r.p.Name, VariableRead: f.all}, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	return r
}

// variable creates a variable at an owner ("" for the platform).
func (r *varRig) variable(kind, owner, name, typ, value string) (*storage.Variable, error) {
	r.t.Helper()
	spec := storage.VariableSpec{Name: name, ValueType: typ, OwnerKind: kind, Value: json.RawMessage(value), OwnerRead: r.f.all}
	if owner != "" {
		spec.OwnerName = &owner
	}
	return r.f.gw.CreateVariable(r.ctx, "", spec, r.f.all)
}

func (r *varRig) rtt(component string, v float64) {
	r.t.Helper()
	if err := insertMetrics(r.ctx, r.f.gw, []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: component,
		Key: "icmp-rtt-avg", Instance: "tcp", Source: "tcp", Value: v, TS: time.Now()}}); err != nil {
		r.t.Fatal(err)
	}
}

func (r *varRig) open(component string) int {
	r.t.Helper()
	alarms, err := r.f.gw.ListAlarms(r.ctx, component, storage.AlarmFilter{})
	if err != nil {
		r.t.Fatal(err)
	}
	n := 0
	for _, a := range alarms {
		if a.RaisedByRule != nil && *a.RaisedByRule == "rtt-high" && a.ClearedAt == nil {
			n++
		}
	}
	return n
}

func (r *varRig) expectOpen(component string, want int) {
	r.t.Helper()
	if got := r.open(component); got != want {
		r.t.Errorf("rtt-high on %s: %d open alarms, want %d", component, got, want)
	}
}

// One rule reads the variable as each component resolves it: the west
// campus lowers its own threshold, so the same reading fires there and not
// in the east.
func TestARuleReadsTheVariableResolvedForEachOwner(t *testing.T) {
	t.Parallel()
	r := newVarRig(t)
	if _, err := r.variable("location", "west", "max-rtt", "float", "50"); err != nil {
		t.Fatal(err)
	}
	r.rtt("e-1", 80)
	r.rtt("w-1", 80)
	r.expectOpen("e-1", 0)
	r.expectOpen("w-1", 1)
}

// Changing a variable at a location evaluates again the components under it
// whose rules read it, at once and with no new sample, and only those: e-1,
// which would fire under a platform value the test lowered behind the
// gateway's back, is never judged again by the west write.
func TestChangingAVariableAtALocationReevaluatesOnlyTheOwnersUnderIt(t *testing.T) {
	t.Parallel()
	r := newVarRig(t)
	r.rtt("e-1", 80)
	r.rtt("w-1", 80)
	r.expectOpen("e-1", 0)
	r.expectOpen("w-1", 0)
	mustExec(t, r.f.conn, `update variable set value = '50' where name = 'max-rtt' and owner_kind = 'platform'`)
	west, err := r.variable("location", "west", "max-rtt", "float", "60")
	if err != nil {
		t.Fatal(err)
	}
	r.expectOpen("w-1", 1)
	r.expectOpen("e-1", 0)
	// The value moving back up clears it, again with no sample.
	high := json.RawMessage("90")
	if _, err := r.f.gw.UpdateVariable(r.ctx, "", west.ID, storage.VariablePatch{Value: high}, r.f.all, r.f.all, true); err != nil {
		t.Fatal(err)
	}
	r.expectOpen("w-1", 0)
}

// A variable the catalog does not hold is refused at save, naming the
// criteria, the line and the column; so is one that holds no number. A
// binding's overriding criteria are held the same way.
func TestAnUnknownVariableIsRefusedAtSave(t *testing.T) {
	t.Parallel()
	r := newVarRig(t)
	if _, err := r.variable("platform", "", "room-mode", "string", `"lecture"`); err != nil {
		t.Fatal(err)
	}
	check := func(what string, err error, sentinel error, field string, line, col int, says string) {
		t.Helper()
		var ce *rules.CriteriaError
		var ee *expression.Error
		if !errors.Is(err, sentinel) || !errors.As(err, &ce) || !errors.As(err, &ee) {
			t.Fatalf("%s: err = %v, want %v with a criteria fault", what, err, sentinel)
		}
		if ce.Field != field || ee.Line != line || ee.Column != col || !strings.Contains(ee.Message, says) {
			t.Errorf("%s: %s %d:%d %q, want %s %d:%d naming %q", what, ce.Field, ee.Line, ee.Column, ee.Message, field, line, col, says)
		}
	}
	_, err := r.f.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: "typo", SampleKey: "icmp-rtt-avg",
		Fire: rules.Criteria{Expr: "value > 1 &&\n  value > var[\"max-rt\"]"}, FireEventType: "rule-fired", VariableRead: r.f.all}, r.f.all)
	check("an unknown variable", err, storage.ErrEventRuleInvalid, "fire_criteria", 2, 11, "max-rt")
	_, err = r.f.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: "texty", SampleKey: "icmp-rtt-avg",
		Fire: rules.Criteria{Expr: `value > var["room-mode"]`}, FireEventType: "rule-fired", VariableRead: r.f.all}, r.f.all)
	check("a string variable", err, storage.ErrEventRuleInvalid, "fire_criteria", 1, 9, "room-mode")
	clear := rules.Criteria{Expr: `value < var["nope"]`}
	_, err = r.f.gw.UpdateEventRule(r.ctx, "", "rtt-high", storage.EventRulePatch{Clear: &clear, VariableRead: r.f.all}, r.f.all)
	check("an edit", err, storage.ErrEventRuleInvalid, "clear_criteria", 1, 9, "nope")
	fire := rules.Criteria{Expr: `value > var["nope"]`}
	_, err = r.f.gw.CreateEventRuleBinding(r.ctx, "", "rtt-high", storage.EventRuleBindingSpec{Component: "e-1",
		Overrides: storage.EventRuleOverrides{Fire: &fire}, VariableRead: r.f.all}, r.f.all, r.f.all)
	check("a binding override", err, storage.ErrEventRuleBindingInvalid, "fire_criteria", 1, 9, "nope")
	_, err = r.f.gw.CreateSystemEventRule(r.ctx, "", storage.SystemEventRuleSpec{ComponentRead: scope.Set{All: true}, SystemRead: scope.Set{All: true}, Name: "sys-typo", FireEventType: sp("rule-fired"),
		FireCriteria: sp(`slot.projection["power-state"] == "on" && var["nope"] > 1`), VariableRead: r.f.all}, r.f.all)
	check("a system event rule", err, storage.ErrSystemEventRuleInvalid, "fire_criteria", 1, 43, "nope")
}

// A variable a rule reads cannot leave the catalog: deleting its last row is
// refused naming the rule, and so is a row of another type under its name.
// A row the cascade still covers deletes, and the owners under it evaluate
// again by what now resolves.
func TestAVariableARuleReadsIsProtected(t *testing.T) {
	t.Parallel()
	r := newVarRig(t)
	west, err := r.variable("location", "west", "max-rtt", "float", "50")
	if err != nil {
		t.Fatal(err)
	}
	r.rtt("w-1", 80)
	r.expectOpen("w-1", 1)
	_, err = r.variable("location", "east", "max-rtt", "string", `"fast"`)
	if !errors.Is(err, storage.ErrVariableInUse) || !strings.Contains(err.Error(), "rtt-high") {
		t.Fatalf("a string row under a name a rule reads as a number: err = %v, want ErrVariableInUse naming rtt-high", err)
	}
	if err := r.f.gw.DeleteVariable(r.ctx, "", west.ID, r.f.all, r.f.all, true); err != nil {
		t.Fatal(err)
	}
	r.expectOpen("w-1", 0)
	err = r.f.gw.DeleteVariable(r.ctx, "", "max-rtt", r.f.all, r.f.all, true)
	if !errors.Is(err, storage.ErrVariableInUse) || !strings.Contains(err.Error(), "rtt-high") {
		t.Fatalf("deleting the last row: err = %v, want ErrVariableInUse naming rtt-high", err)
	}
}

// A binding's overriding criteria record the variables they read, so a
// variable only the override reads evaluates that component again.
func TestAnOverrideReadingAVariableIsEvaluatedAgainByIt(t *testing.T) {
	t.Parallel()
	r := newVarRig(t)
	if _, err := r.variable("component", "e-1", "e-limit", "int", "100"); err != nil {
		t.Fatal(err)
	}
	fire := rules.Criteria{Expr: `value > var["e-limit"]`}
	if _, err := r.f.gw.CreateEventRuleBinding(r.ctx, "", "rtt-high", storage.EventRuleBindingSpec{Component: "e-1",
		Overrides: storage.EventRuleOverrides{Fire: &fire}, VariableRead: r.f.all}, r.f.all, r.f.all); err != nil {
		t.Fatal(err)
	}
	r.rtt("e-1", 80)
	r.expectOpen("e-1", 0)
	e1, err := r.f.gw.GetComponent(r.ctx, "e-1", r.f.all)
	if err != nil {
		t.Fatal(err)
	}
	limit, err := r.f.gw.ResolveVariables(r.ctx, e1.ID, r.f.all)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range limit {
		if v.Name == "e-limit" {
			if _, err := r.f.gw.UpdateVariable(r.ctx, "", v.ID, storage.VariablePatch{Value: json.RawMessage("70")}, r.f.all, r.f.all, true); err != nil {
				t.Fatal(err)
			}
		}
	}
	r.expectOpen("e-1", 1)
}

// Writing criteria that read variables makes the evaluator read them for
// every owner the criteria evaluate on, so it takes the variable read there:
// a catalog rule an all-scope variable read, a component binding a variable
// read covering its component.
func TestCriteriaReadingAVariableNeedItsRead(t *testing.T) {
	t.Parallel()
	r := newVarRig(t)
	_, err := r.f.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: "blind", SampleKey: "icmp-rtt-avg",
		Fire: rules.Criteria{Expr: `value > var["max-rtt"]`}, FireEventType: "rule-fired"}, r.f.all)
	if !errors.Is(err, storage.ErrCriteriaVariableForbidden) {
		t.Fatalf("a rule read with no variable read: err = %v, want ErrCriteriaVariableForbidden", err)
	}
	fire := rules.Criteria{Expr: `value > var["max-rtt"] * 2.0`}
	_, err = r.f.gw.CreateEventRuleBinding(r.ctx, "", "rtt-high", storage.EventRuleBindingSpec{Component: "e-1",
		Overrides: storage.EventRuleOverrides{Fire: &fire}, VariableRead: scope.Set{}}, r.f.all, r.f.all)
	if !errors.Is(err, storage.ErrCriteriaVariableForbidden) {
		t.Fatalf("an override read with no variable read: err = %v, want ErrCriteriaVariableForbidden", err)
	}
}

// A system event rule reads the variable resolved for the system; a write at
// the system's location marks it due at once, and a write at another
// location marks nothing.
func TestASystemRuleReadsTheSystemsVariable(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	all := f.all
	mk := func(kind, owner, value string) error {
		spec := storage.VariableSpec{Name: "max-rtt", ValueType: "float", OwnerKind: kind, Value: json.RawMessage(value), OwnerRead: all}
		if owner != "" {
			spec.OwnerName = &owner
		}
		_, err := f.gw.CreateVariable(f.ctx, "", spec, all)
		return err
	}
	if err := mk("platform", "", "100"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.CreateLocation(f.ctx, "", storage.LocationSpec{Name: "far", LocationType: "campus"}, all, all); err != nil {
		t.Fatal(err)
	}
	if _, err := createBoundRule(f.ctx, f.gw, "classroom-std", storage.SystemEventRuleSpec{ComponentRead: scope.Set{All: true}, SystemRead: scope.Set{All: true}, Name: "slow-projector",
		FireCriteria: sp(`slot.projection["light-source-hours"] > var["max-rtt"]`), Severity: sp("high"), VariableRead: all}); err != nil {
		t.Fatal(err)
	}
	if err := insertMetrics(f.ctx, f.gw, []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: f.projectorN,
		Key: "light-source-hours", Value: 80, TS: time.Now()}}); err != nil {
		t.Fatal(err)
	}
	f.sweep(t)
	if n := len(f.open(t)); n != 0 {
		t.Fatalf("%d open alarms under the platform's 100, want none", n)
	}
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(f.ctx)
	due := func() int {
		t.Helper()
		var n int
		if err := conn.QueryRow(f.ctx, `select count(*) from system_event_rule_due where system_id = $1::uuid`, f.sysID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if err := mk("location", "far", "10"); err != nil {
		t.Fatal(err)
	}
	if due() != 0 {
		t.Fatal("a variable at another location marked room-101 due")
	}
	if err := mk("location", "hq", "50"); err != nil {
		t.Fatal(err)
	}
	if due() != 1 {
		t.Fatal("a variable at room-101's location did not mark it due")
	}
	f.sweep(t)
	if n := len(f.open(t)); n != 1 {
		t.Fatalf("%d open alarms under hq's 50, want one", n)
	}
}

// A variable write takes the rules reading it FOR UPDATE, as a rule write
// does, after its name and row and before any series or health lock, the
// order a sample write takes them in; so a write and a batch judging by the
// same rule never deadlock, whichever reaches the rule first, and the
// component ends judged by the value the write left (#3255). The race is made
// deterministic by holding w-1's health lock from a third transaction: the
// first writer blocks there holding the rule, the second queues on the rule,
// then the lock is let go.
func TestAVariableWriteAndABatchJudgingByItsRuleNeverDeadlock(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name       string
		first      string // "batch" or "variable"
		seed, next float64
		west       string
		want       int
	}{
		// The batch fires at 120 under 100 and waits; the write to 200,
		// queued on the rule, primes after it and clears.
		{"the batch first", "batch", 80, 120, "200", 0},
		// The write to 50 fires on 80 and waits; the batch's 70, queued on
		// the rule, is judged by 50 and holds the alarm (by 100 it would
		// clear).
		{"the variable write first", "variable", 80, 70, "50", 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r := newVarRig(t)
			r.rtt("w-1", c.seed)
			w1, err := r.f.gw.GetComponent(r.ctx, "w-1", r.f.all)
			if err != nil {
				t.Fatal(err)
			}
			conn, err := pgx.Connect(r.ctx, r.f.dsn)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close(r.ctx)
			blocker, err := conn.Begin(r.ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = blocker.Rollback(r.ctx) }()
			if _, err := blocker.Exec(r.ctx, `select pg_advisory_xact_lock(hashtextextended($1, 0))`, storage.ExportHealthLockKey("component", w1.ID)); err != nil {
				t.Fatal(err)
			}
			probe, err := pgx.Connect(r.ctx, r.f.dsn)
			if err != nil {
				t.Fatal(err)
			}
			defer probe.Close(r.ctx)
			waitFor := func(n int, what string) {
				t.Helper()
				deadline := time.Now().Add(10 * time.Second)
				for {
					var got int
					if err := probe.QueryRow(r.ctx, `select count(*) from pg_stat_activity where datname = current_database()
						and wait_event_type = 'Lock'`).Scan(&got); err != nil {
						t.Fatal(err)
					}
					if got >= n {
						return
					}
					if time.Now().After(deadline) {
						t.Fatalf("%s never waited on a lock", what)
					}
					time.Sleep(20 * time.Millisecond)
				}
			}
			batch := func() error {
				return insertMetrics(r.ctx, r.f.gw, []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: "w-1",
					Key: "icmp-rtt-avg", Instance: "tcp", Source: "tcp", Value: c.next, TS: time.Now()}})
			}
			write := func() error {
				_, err := r.variable("location", "west", "max-rtt", "float", c.west)
				return err
			}
			first, second := batch, write
			if c.first == "variable" {
				first, second = write, batch
			}
			done1, done2 := make(chan error, 1), make(chan error, 1)
			go func() { done1 <- first() }()
			waitFor(1, "the first writer")
			go func() { done2 <- second() }()
			waitFor(2, "the second writer")
			if err := blocker.Rollback(r.ctx); err != nil {
				t.Fatal(err)
			}
			for what, ch := range map[string]chan error{"the first writer": done1, "the second writer": done2} {
				select {
				case err := <-ch:
					if err != nil {
						t.Fatalf("%s failed: %v", what, err)
					}
				case <-time.After(20 * time.Second):
					t.Fatalf("%s never finished", what)
				}
			}
			r.expectOpen("w-1", c.want)
		})
	}
}

// A caller whose variable read covers one component checks a criteria's
// variables against what resolves there, and only there: a name that exists
// outside their read answers exactly as a name that exists nowhere (#3255
// review: the catalog check was an existence and type oracle).
func TestAScopedCallerLearnsNothingOfVariablesOutsideItsRead(t *testing.T) {
	t.Parallel()
	r := newVarRig(t)
	if _, err := r.variable("location", "west", "secret-limit", "string", `"x"`); err != nil {
		t.Fatal(err)
	}
	e1, err := r.f.gw.GetComponent(r.ctx, "e-1", r.f.all)
	if err != nil {
		t.Fatal(err)
	}
	read := scope.Set{IDs: []string{e1.ID}}
	probe := func(name string) string {
		fire := rules.Criteria{Expr: `value > var["` + name + `"]`}
		_, err := r.f.gw.CreateEventRuleBinding(r.ctx, "", "rtt-high", storage.EventRuleBindingSpec{Component: "e-1",
			Overrides: storage.EventRuleOverrides{Fire: &fire}, VariableRead: read}, r.f.all, r.f.all)
		if err == nil {
			t.Fatalf("%s: the override was bound", name)
		}
		return strings.ReplaceAll(err.Error(), name, "NAME")
	}
	if outside, nowhere := probe("secret-limit"), probe("never-made"); outside != nowhere {
		t.Errorf("a name outside the read answers %q, one nowhere %q", outside, nowhere)
	}
	// A name resolving on e-1 binds.
	fire := rules.Criteria{Expr: `value > var["max-rtt"] * 2.0`}
	if _, err := r.f.gw.CreateEventRuleBinding(r.ctx, "", "rtt-high", storage.EventRuleBindingSpec{Component: "e-1",
		Overrides: storage.EventRuleOverrides{Fire: &fire}, VariableRead: read}, r.f.all, r.f.all); err != nil {
		t.Fatalf("a name resolving on e-1: %v", err)
	}
}

// A variable write takes every rule reading the name, enabled or not, so a
// rule enabled while the write is in flight is primed by the new value once
// the enable commits, not missed (#3255 review). The enable's prime is held
// at its series lock after reading the old value; the write must queue on
// the rule, then prime it.
func TestARuleEnabledDuringAVariableWriteIsPrimedByTheNewValue(t *testing.T) {
	t.Parallel()
	r := newVarRig(t)
	off, on := false, true
	if _, err := r.f.gw.UpdateEventRule(r.ctx, "", "rtt-high", storage.EventRulePatch{Enabled: &off}, r.f.all); err != nil {
		t.Fatal(err)
	}
	r.rtt("w-1", 80)
	rule, err := r.f.gw.GetEventRule(r.ctx, "rtt-high", r.f.all)
	if err != nil {
		t.Fatal(err)
	}
	w1, err := r.f.gw.GetComponent(r.ctx, "w-1", r.f.all)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(r.ctx, r.f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(r.ctx)
	blocker, err := conn.Begin(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = blocker.Rollback(r.ctx) }()
	if _, err := blocker.Exec(r.ctx, `select pg_advisory_xact_lock(hashtextextended($1, 0))`,
		storage.ExportRuleSeriesLockKey(rule.ID, w1.ID, "tcp")); err != nil {
		t.Fatal(err)
	}
	waitFor := lockWaiters(t, r.ctx, r.f.dsn)
	enabled := make(chan error, 1)
	go func() {
		_, err := r.f.gw.UpdateEventRule(r.ctx, "", "rtt-high", storage.EventRulePatch{Enabled: &on}, r.f.all)
		enabled <- err
	}()
	waitFor(1, "the enable")
	written := make(chan error, 1)
	go func() {
		_, err := r.variable("location", "west", "max-rtt", "float", "50")
		written <- err
	}()
	waitFor(2, "the variable write")
	if err := blocker.Rollback(r.ctx); err != nil {
		t.Fatal(err)
	}
	for what, ch := range map[string]chan error{"the enable": enabled, "the variable write": written} {
		select {
		case err := <-ch:
			if err != nil {
				t.Fatalf("%s failed: %v", what, err)
			}
		case <-time.After(20 * time.Second):
			t.Fatalf("%s never finished", what)
		}
	}
	r.expectOpen("w-1", 1)
}

// lockWaiters is a wait for at least n sessions of the test database to be
// waiting on a lock, read on a connection of its own.
func lockWaiters(t *testing.T, ctx context.Context, dsn string) func(n int, what string) {
	t.Helper()
	probe, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { probe.Close(ctx) })
	return func(n int, what string) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for {
			var got int
			if err := probe.QueryRow(ctx, `select count(*) from pg_stat_activity where datname = current_database()
				and wait_event_type = 'Lock'`).Scan(&got); err != nil {
				t.Fatal(err)
			}
			if got >= n {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s never waited on a lock", what)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
}

// A binding records only the variables its own overriding criteria read, at
// both tiers, so a rule edit that stops reading a variable frees it: no stale
// binding row keeps refusing its delete (#3255 review).
func TestABindingRecordsOnlyItsOwnOverridesVariables(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	if _, err := f.gw.CreateVariable(f.ctx, "", storage.VariableSpec{Name: "lamp-hours", ValueType: "int", OwnerKind: "platform",
		Value: json.RawMessage("1000"), OwnerRead: f.all}, f.all); err != nil {
		t.Fatal(err)
	}
	if _, err := createBoundRule(f.ctx, f.gw, "classroom-std", storage.SystemEventRuleSpec{ComponentRead: scope.Set{All: true}, SystemRead: scope.Set{All: true}, Name: "lamp-old",
		FireCriteria: sp(`slot.projection["light-source-hours"] > var["lamp-hours"]`), VariableRead: f.all}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.CreateSystemEventRuleBinding(f.ctx, "", "lamp-old", storage.SystemEventRuleBindingSpec{System: "room-101",
		Overrides: storage.SystemEventRuleOverrides{ClearCriteria: sp(`slot.projection["light-source-hours"] < 1`)}, VariableRead: f.all},
		f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.UpdateSystemEventRule(f.ctx, "", "lamp-old", storage.SystemEventRuleSpec{ComponentRead: scope.Set{All: true}, SystemRead: scope.Set{All: true},
		FireCriteria: sp(`slot.projection["light-source-hours"] > 20000`), VariableRead: f.all}, f.all); err != nil {
		t.Fatal(err)
	}
	if err := f.gw.DeleteVariable(f.ctx, "", "lamp-hours", f.all, f.all, true); err != nil {
		t.Fatalf("no rule reads lamp-hours any more, yet its delete: %v", err)
	}
}

// A variable write takes its owner's row before its own, the order deleting
// the owner takes them (the owner, then the variables its delete cascades
// to), so the two never deadlock: the write held at w-1's health lock while
// a delete of w-1 queues behind it (the write held at w-1's series lock,
// its variable row taken, its firing's insert still to come), then both
// finish, and the database counted no deadlock (#3255 review).
func TestAVariableWriteAndDeletingItsOwnerNeverDeadlock(t *testing.T) {
	t.Parallel()
	r := newVarRig(t)
	v, err := r.variable("component", "w-1", "max-rtt", "float", "100")
	if err != nil {
		t.Fatal(err)
	}
	r.rtt("w-1", 80)
	w1, err := r.f.gw.GetComponent(r.ctx, "w-1", r.f.all)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(r.ctx, r.f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(r.ctx)
	deadlocks := func() int64 {
		var n int64
		if err := conn.QueryRow(r.ctx, `select deadlocks from pg_stat_database where datname = current_database()`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	rule, err := r.f.gw.GetEventRule(r.ctx, "rtt-high", r.f.all)
	if err != nil {
		t.Fatal(err)
	}
	before := deadlocks()
	blocker, err := conn.Begin(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = blocker.Rollback(r.ctx) }()
	if _, err := blocker.Exec(r.ctx, `select pg_advisory_xact_lock(hashtextextended($1, 0))`, storage.ExportRuleSeriesLockKey(rule.ID, w1.ID, "tcp")); err != nil {
		t.Fatal(err)
	}
	// w-1's ping endpoint goes first: a component owning endpoints is not
	// deleted, and the delete is what this exercises.
	mustExec(t, r.f.conn, `delete from endpoint where component = (select id from component where name = 'w-1')`)
	waitFor := lockWaiters(t, r.ctx, r.f.dsn)
	written := make(chan error, 1)
	go func() {
		_, err := r.f.gw.UpdateVariable(r.ctx, "", v.ID, storage.VariablePatch{Value: json.RawMessage("50")}, r.f.all, r.f.all, true)
		written <- err
	}()
	waitFor(1, "the variable write")
	deleted := make(chan error, 1)
	go func() { deleted <- r.f.gw.DeleteComponent(r.ctx, "", "w-1", r.f.all, r.f.all) }()
	waitFor(2, "the delete")
	if _, err := blocker.Exec(r.ctx, `select 1`); err != nil {
		t.Fatal(err)
	}
	if err := blocker.Rollback(r.ctx); err != nil {
		t.Fatal(err)
	}
	for what, ch := range map[string]chan error{"the variable write": written, "the delete": deleted} {
		select {
		case err := <-ch:
			if err != nil {
				t.Fatalf("%s failed: %v", what, err)
			}
		case <-time.After(20 * time.Second):
			t.Fatalf("%s never finished", what)
		}
	}
	if n := deadlocks() - before; n != 0 {
		t.Fatalf("the database counted %d deadlocks", n)
	}
}

// A component moved to a location whose variable lowers its threshold is
// judged at once by it, as a write of the variable there would judge it: a
// move is the same re-evaluation (#3255 review).
func TestAComponentMovedUnderALowerThresholdFiresAtOnce(t *testing.T) {
	t.Parallel()
	r := newVarRig(t)
	if _, err := r.variable("location", "west", "max-rtt", "float", "50"); err != nil {
		t.Fatal(err)
	}
	r.rtt("e-1", 80)
	r.expectOpen("e-1", 0)
	west := "west"
	if _, err := r.f.gw.MoveComponent(r.ctx, "", "e-1", storage.ComponentMove{LocationName: &west}, r.f.all, r.f.all, r.f.all); err != nil {
		t.Fatal(err)
	}
	r.expectOpen("e-1", 1)
}

// A system moved to a location whose variable changes what its rule reads is
// marked due at once, and its next evaluation fires.
func TestASystemMovedUnderALowerThresholdIsMarkedDue(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	all := f.all
	for _, v := range []struct{ kind, owner, value string }{{"platform", "", "100"}, {"location", "cold", "50"}} {
		if v.owner != "" {
			if _, err := f.gw.CreateLocation(f.ctx, "", storage.LocationSpec{Name: v.owner, LocationType: "campus"}, all, all); err != nil {
				t.Fatal(err)
			}
		}
		spec := storage.VariableSpec{Name: "max-hours", ValueType: "float", OwnerKind: v.kind, Value: json.RawMessage(v.value), OwnerRead: all}
		if v.owner != "" {
			o := v.owner
			spec.OwnerName = &o
		}
		if _, err := f.gw.CreateVariable(f.ctx, "", spec, all); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := createBoundRule(f.ctx, f.gw, "classroom-std", storage.SystemEventRuleSpec{ComponentRead: scope.Set{All: true}, SystemRead: scope.Set{All: true}, Name: "old-lamp",
		FireCriteria: sp(`slot.projection["light-source-hours"] > var["max-hours"]`), Severity: sp("high"), VariableRead: all}); err != nil {
		t.Fatal(err)
	}
	if err := insertMetrics(f.ctx, f.gw, []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: f.projectorN,
		Key: "light-source-hours", Value: 80, TS: time.Now()}}); err != nil {
		t.Fatal(err)
	}
	f.sweep(t)
	if n := len(f.open(t)); n != 0 {
		t.Fatalf("%d open alarms under 100, want none", n)
	}
	cold := "cold"
	if _, err := f.gw.MoveSystem(f.ctx, "", "room-101", storage.SystemMove{LocationName: &cold}, all, all, all); err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(f.ctx)
	var due int
	if err := conn.QueryRow(f.ctx, `select count(*) from system_event_rule_due where system_id = $1::uuid`, f.sysID).Scan(&due); err != nil {
		t.Fatal(err)
	}
	if due != 1 {
		t.Fatal("the moved system was not marked due")
	}
	f.sweep(t)
	if n := len(f.open(t)); n != 1 {
		t.Fatalf("%d open alarms under cold's 50, want one", n)
	}
}

// Deleting an owner deletes its variables the way a variable delete does: the
// last row of a name a rule reads cannot go with it (#3255 review).
func TestDeletingTheOwnerOfAVariablesLastRowIsRefused(t *testing.T) {
	t.Parallel()
	r := newVarRig(t)
	if _, err := r.variable("component", "w-1", "w-limit", "float", "10"); err != nil {
		t.Fatal(err)
	}
	fire := rules.Criteria{Expr: `value > var["w-limit"]`}
	if _, err := r.f.gw.CreateEventRuleBinding(r.ctx, "", "rtt-high", storage.EventRuleBindingSpec{Component: "w-1",
		Overrides: storage.EventRuleOverrides{Fire: &fire}, VariableRead: r.f.all}, r.f.all, r.f.all); err != nil {
		t.Fatal(err)
	}
	// The binding goes with w-1, so only another reader keeps the name in use.
	if _, err := r.f.gw.CreateEventRuleBinding(r.ctx, "", "rtt-high", storage.EventRuleBindingSpec{Component: "e-1",
		Overrides: storage.EventRuleOverrides{Fire: &fire}, VariableRead: r.f.all}, r.f.all, r.f.all); err == nil {
		t.Fatal("e-1 bound a name that does not resolve on it")
	}
	if _, err := r.f.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: "w-limit-reader", SampleKey: "icmp-rtt-avg",
		Fire: rules.Criteria{Expr: `value > var["w-limit"]`}, FireEventType: "rule-fired", VariableRead: r.f.all}, r.f.all); err != nil {
		t.Fatal(err)
	}
	// w-1's ping endpoint goes first: a component owning endpoints is not
	// deleted, and the delete is what this exercises.
	mustExec(t, r.f.conn, `delete from endpoint where component = (select id from component where name = 'w-1')`)
	err := r.f.gw.DeleteComponent(r.ctx, "", "w-1", r.f.all, r.f.all)
	if !errors.Is(err, storage.ErrVariableInUse) {
		t.Fatalf("deleting the owner of w-limit's last row: err = %v, want ErrVariableInUse", err)
	}
}
