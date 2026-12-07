package storage_test

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A membership write moves its component's cascade (ownersMoved) and takes the
// rule rows reading a variable FOR UPDATE before it marks a calc rule reading
// one, the order a sample batch takes them in (the event rule FOR SHARE, then
// its calc marks) and the order a variable write takes them in. A batch holding
// the rule while the bind waits on it marks freely and commits, then the bind
// finishes; the database counts no deadlock (#3329: the calc marks came first,
// and the two closed a cycle).
func TestABindAndABatchJudgingByItsRuleNeverDeadlock(t *testing.T) {
	t.Parallel()
	r := newVarRig(t)
	if _, err := r.f.gw.CreateMetricType(r.ctx, "", storage.MetricTypeSpec{Name: "rtt-margin", DataType: "float"}); err != nil {
		t.Fatal(err)
	}
	calc, err := r.f.gw.CreateCalcRule(r.ctx, "", storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "rtt-margin", OwnerKind: rules.OwnerComponent,
		Inputs: []rules.CalcInput{{Alias: "r", Key: "icmp-rtt-avg"}}, Reduce: rules.CalcReduce{Expr: `avg(r) - var["max-rtt"]`},
		OutputKey: "rtt-margin", VariableRead: r.f.all}, r.f.all)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.f.gw.CreateCalcRuleBinding(r.ctx, "", "component", "rtt-margin",
		storage.CalcRuleBindingSpec{CalcRulePoint: storage.CalcRulePoint{Product: r.p.Name}}, r.f.all, r.f.all, r.f.all); err != nil {
		t.Fatal(err)
	}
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
	deadlocks := func() int64 {
		var n int64
		if err := r.f.conn.QueryRow(r.ctx, `select deadlocks from pg_stat_database where datname = current_database()`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := deadlocks()
	batch, err := conn.Begin(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = batch.Rollback(r.ctx) }()
	if _, err := batch.Exec(r.ctx, `select 1 from component_event_rule where id = $1::uuid for share`, rule.ID); err != nil {
		t.Fatal(err)
	}
	waitFor := lockWaiters(t, r.ctx, r.f.dsn)
	bound := make(chan error, 1)
	go func() {
		bound <- r.f.gw.AddMember(r.ctx, "", "hq-huddle", "w-1", r.f.all, r.f.all, r.f.all, r.f.all)
	}()
	waitFor(1, "the bind")
	_, berr := batch.Exec(r.ctx, `insert into component_calc_rule_pending (rule_id, component_id, owner_key)
		values ($1::uuid, $2::uuid, 'fleet')
		on conflict on constraint component_calc_rule_pending_key do update set marked_at = component_calc_rule_pending.marked_at`,
		calc.ID, w1.ID)
	if berr == nil {
		berr = batch.Commit(r.ctx)
	}
	select {
	case err := <-bound:
		if err != nil {
			t.Fatalf("the bind failed: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the bind never finished")
	}
	if berr != nil {
		t.Fatalf("the batch failed: %v", berr)
	}
	if n := deadlocks() - before; n != 0 {
		t.Fatalf("the database counted %d deadlocks", n)
	}
}

// Staffing a slot makes it the component's first membership, so its primary
// system, and the variables it resolves there: a component reporting 80 under
// the platform's 100 fires at once when staffed into a system holding 50, as
// AddMember's bind would fire it (#3329).
func TestStaffingASlotUnderALowerThresholdFiresAtOnce(t *testing.T) {
	t.Parallel()
	r := newVarRig(t)
	r.f.mustBar(t, r.ctx, "staffed")
	mustExec(t, r.f.conn, `insert into endpoint (name, transport, component, params)
		select 'icmp', 'icmp', id, '{}'::jsonb from component where name = 'staffed'`)
	if _, err := r.f.gw.CreateEventRuleBinding(r.ctx, "", "rtt-high", storage.EventRuleBindingSpec{Component: "staffed", VariableRead: r.f.all},
		r.f.all, r.f.all); err != nil {
		t.Fatal(err)
	}
	if _, err := r.variable("system", "hq-huddle", "max-rtt", "float", "50"); err != nil {
		t.Fatal(err)
	}
	r.rtt("staffed", 80)
	r.expectOpen("staffed", 0)
	if err := r.f.gw.AssignSlot(r.ctx, "", "hq-huddle", "table-mic", "staffed", r.f.all, r.f.all, r.f.all, r.f.all); err != nil {
		t.Fatal(err)
	}
	r.expectOpen("staffed", 1)
}

// Creating a system from a standard staffs each slot inside the plan's one
// transaction, and staffing moves the component's cascade (ownersMoved),
// which takes every event rule reading a variable FOR UPDATE. Done per
// component it held the rule while the next component's insert waited on its
// product's row, which a product binding write holds FOR UPDATE before it
// takes the rule: the two closed a cycle (#3333). The move now runs once, at
// the end of the plan, so the binding write takes the rule, commits, and the
// plan finishes; the database counts no deadlock.
func TestCreatingASystemFromAStandardNeverDeadlocksABindingWrite(t *testing.T) {
	t.Parallel()
	r := newVarRig(t)
	std, sysType := "rig-room", "meeting"
	holdStandard(t, r.f.gw, storage.StandardFromTemplate{Name: std, Label: "Rig Room", Slots: []storage.TemplateSlot{
		{SystemSlotSpec: storage.SystemSlotSpec{Name: "bar", AcceptedTypes: []string{"video-bar"}}},
		{SystemSlotSpec: storage.SystemSlotSpec{Name: "screen", AcceptedTypes: []string{"display"}}},
	}})
	rule, err := r.f.gw.GetEventRule(r.ctx, "rtt-high", r.f.all)
	if err != nil {
		t.Fatal(err)
	}
	room := "east"
	plan := storage.Plan{Systems: []storage.PlannedSystem{{System: storage.SystemSpec{SystemTypeID: &sysType, StandardID: &std, LocationName: &room},
		Components: []storage.PlannedComponent{
			{Slot: "bar", Component: storage.ComponentSpec{ProductName: &r.f.bar.Name}},
			{Slot: "screen", Component: storage.ComponentSpec{ProductName: &r.p.Name}},
		}}}}
	conn, err := pgx.Connect(r.ctx, r.f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(r.ctx)
	deadlocks := func() int64 {
		var n int64
		if err := r.f.conn.QueryRow(r.ctx, `select deadlocks from pg_stat_database where datname = current_database()`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := deadlocks()
	binding, err := conn.Begin(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = binding.Rollback(r.ctx) }()
	if _, err := binding.Exec(r.ctx, `select 1 from product where name = $1 for update`, r.p.Name); err != nil {
		t.Fatal(err)
	}
	waitFor := lockWaiters(t, r.ctx, r.f.dsn)
	planned := make(chan error, 1)
	go func() {
		_, err := r.f.gw.CreatePlan(r.ctx, "", plan, allScopes())
		planned <- err
	}()
	waitFor(1, "the plan")
	_, berr := binding.Exec(r.ctx, `select 1 from component_event_rule where id = $1::uuid for update`, rule.ID)
	if berr == nil {
		berr = binding.Commit(r.ctx)
	}
	select {
	case err := <-planned:
		if err != nil {
			t.Fatalf("the plan failed: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the plan never finished")
	}
	if berr != nil {
		t.Fatalf("the binding write failed: %v", berr)
	}
	if n := deadlocks() - before; n != 0 {
		t.Fatalf("the database counted %d deadlocks", n)
	}
}

// A variable write and a move re-evaluate in a sample write's order: the
// event rule rows, then the system and calc marks, then the series and health
// locks a prime takes. A writer holding a calc mark of a component while it
// waits on the component's health lock (a sample write's marks, then its
// health) is waited for at the mark, before the re-evaluation takes the
// health lock, so the two never close a cycle (#3333: the prime came first).
func TestAReEvaluationTakesItsMarksBeforeItsPrime(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		write func(r *varRig) error
	}{
		{"a variable write", func(r *varRig) error {
			_, err := r.variable("location", "west", "max-rtt", "float", "50")
			return err
		}},
		{"a move", func(r *varRig) error {
			return r.f.gw.AddMember(r.ctx, "", "hq-huddle", "w-1", r.f.all, r.f.all, r.f.all, r.f.all)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r := newVarRig(t)
			if _, err := r.f.gw.CreateMetricType(r.ctx, "", storage.MetricTypeSpec{Name: "rtt-margin", DataType: "float"}); err != nil {
				t.Fatal(err)
			}
			calc, err := r.f.gw.CreateCalcRule(r.ctx, "", storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "rtt-margin", OwnerKind: rules.OwnerComponent,
				Inputs: []rules.CalcInput{{Alias: "r", Key: "icmp-rtt-avg"}}, Reduce: rules.CalcReduce{Expr: `avg(r) - var["max-rtt"]`},
				OutputKey: "rtt-margin", VariableRead: r.f.all}, r.f.all)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := r.f.gw.CreateCalcRuleBinding(r.ctx, "", "component", "rtt-margin",
				storage.CalcRuleBindingSpec{CalcRulePoint: storage.CalcRulePoint{Product: r.p.Name}}, r.f.all, r.f.all, r.f.all); err != nil {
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
				if err := r.f.conn.QueryRow(r.ctx, `select deadlocks from pg_stat_database where datname = current_database()`).Scan(&n); err != nil {
					t.Fatal(err)
				}
				return n
			}
			before := deadlocks()
			sample, err := conn.Begin(r.ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = sample.Rollback(r.ctx) }()
			if _, err := sample.Exec(r.ctx, `insert into component_calc_rule_pending (rule_id, component_id, owner_key)
				values ($1::uuid, $2::uuid, 'fleet')
				on conflict on constraint component_calc_rule_pending_key do update set marked_at = component_calc_rule_pending.marked_at`,
				calc.ID, w1.ID); err != nil {
				t.Fatal(err)
			}
			waitFor := lockWaiters(t, r.ctx, r.f.dsn)
			wrote := make(chan error, 1)
			go func() { wrote <- c.write(r) }()
			waitFor(1, c.name)
			_, serr := sample.Exec(r.ctx, `select pg_advisory_xact_lock(hashtextextended($1, 0))`, storage.ExportHealthLockKey("component", w1.ID))
			if serr == nil {
				serr = sample.Commit(r.ctx)
			}
			select {
			case err := <-wrote:
				if err != nil {
					t.Fatalf("%s failed: %v", c.name, err)
				}
			case <-time.After(20 * time.Second):
				t.Fatalf("%s never finished", c.name)
			}
			if serr != nil {
				t.Fatalf("the sample write failed: %v", serr)
			}
			if n := deadlocks() - before; n != 0 {
				t.Fatalf("the database counted %d deadlocks", n)
			}
		})
	}
}
