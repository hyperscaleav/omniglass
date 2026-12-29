package storage_test

import (
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/db"
	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A value that holds steady is not a stale one (#4268). A property is stored
// only when it changes and a calc output only when it moves, so the age of the
// row says when the value changed; a rule leaves an input out by when the value
// was last observed or, for another rule's output, last worked out.

// propertyAt lands a property sample on a component at a time, as a poll does.
func (r *evalRig) propertyAt(comp, key, v string, at time.Time) {
	r.t.Helper()
	w := storage.PushWriter()
	res, err := r.gw.LandBatch(r.ctx, storage.IngestBatch{BatchID: comp + key + at.String(), Writer: w, Groups: []storage.IngestGroup{{TaskID: "poll", Writer: w,
		Properties: []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: comp, Key: key, Value: v, Source: "test", TS: at}}}}})
	if err != nil || !res.Landed || len(res.Refused) > 0 {
		r.t.Fatalf("land %s: %+v, %v", key, res, err)
	}
}

func (r *evalRig) exec(sql string) {
	r.t.Helper()
	if _, err := r.conn.Exec(r.ctx, sql); err != nil {
		r.t.Fatal(err)
	}
}

// componentState is a component rule's value, missing and stale lists there.
func (r *evalRig) componentState(rule string) string {
	r.t.Helper()
	return scalar(r.t, r.conn, `select coalesce((select coalesce(value::text, 'none') || ' missing ' || missing::text || ' stale ' || jsonb_array_length(stale)::text
		from component_calc_rule_state where rule_id = (select id from component_calc_rule where name = '`+rule+`')), 'no state')`)
}

func (r *evalRig) systemState(rule string) string {
	r.t.Helper()
	return scalar(r.t, r.conn, `select coalesce((select coalesce(value::text, 'none') || ' missing ' || missing::text || ' stale ' || jsonb_array_length(stale)::text
		from system_calc_rule_state where rule_id = (select id from system_calc_rule where name = '`+rule+`')), 'no state')`)
}

// callRules makes a component and a system rule over in-call, each writing the
// key given, on a system sys-1 whose one member is m1.
func callRules(t *testing.T, output string, expr string) *systemRig {
	t.Helper()
	r := newSystemRig(t)
	r.assign("sys-1", "left", "m1")
	in := []rules.CalcInput{{Alias: "call", Key: "in-call"}}
	if _, err := r.create(storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "comp-busy", OwnerKind: rules.OwnerComponent,
		Inputs: in, Reduce: rules.CalcReduce{Expr: expr}, OutputKey: output}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.createAt(storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "sys-busy", OwnerKind: rules.OwnerSystem,
		Inputs: in, Reduce: rules.CalcReduce{Expr: expr}, OutputKey: output}, storage.CalcRulePoint{System: "sys-1"}); err != nil {
		t.Fatal(err)
	}
	return r
}

// The two paths that compute a rule: one mark a transaction, and the
// pipeline's batches with their set-based read of the inputs.
func drains(r *evalRig) map[string]func() {
	return map[string]func(){
		"one mark at a time": func() { r.drain() },
		"in batches": func() {
			r.t.Helper()
			if _, err := storage.NewPipeline(r.gw, storage.PipelineOptions{}).CalcTick(r.ctx); err != nil {
				r.t.Fatal(err)
			}
		},
	}
}

func TestCalcUsesASteadyPropertyObservedJustNow(t *testing.T) {
	t.Parallel()
	for _, path := range []string{"one mark at a time", "in batches"} {
		// A property output is computed owner by owner even in a batch; a
		// metric one goes through the batch's prefetch.
		for output, c := range map[string]struct{ expr, want string }{
			"busy-flag": {"any(call)", "true missing [] stale 0"},
			"avg-temp":  {"any(call) ? 1.0 : 0.0", "1 missing [] stale 0"},
		} {
			t.Run(path+"/"+output, func(t *testing.T) {
				t.Parallel()
				r := callRules(t, output, c.expr)
				r.propertyAt(r.ids["m1"], "in-call", "true", time.Now().Add(-2*time.Hour))
				r.propertyAt(r.ids["m1"], "in-call", "true", time.Now().Add(-time.Second))
				if n := count(t, r.conn, `select count(*) from property where component_id = '`+r.ids["m1"]+`'
					and property_type_id = (select id from property_type where name = 'in-call')`); n != 1 {
					t.Fatalf("%d in-call rows, want the one from two hours ago", n)
				}
				drains(r.evalRig)[path]()
				if got := r.componentState("comp-busy"); got != c.want {
					t.Errorf("component rule: %s, want %s", got, c.want)
				}
				if got := r.systemState("sys-busy"); got != c.want {
					t.Errorf("system rule: %s, want %s", got, c.want)
				}
			})
		}
	}
}

func TestCalcLeavesOutAPropertyNothingObservesAnyMore(t *testing.T) {
	t.Parallel()
	for _, path := range []string{"one mark at a time", "in batches"} {
		t.Run(path, func(t *testing.T) {
			t.Parallel()
			r := callRules(t, "avg-temp", "any(call) ? 1.0 : 0.0")
			r.propertyAt(r.ids["m1"], "in-call", "true", time.Now().Add(-3*time.Hour))
			r.propertyAt(r.ids["m1"], "in-call", "true", time.Now().Add(-storage.CalcStaleAfter-time.Minute))
			drains(r.evalRig)[path]()
			want := `none missing ["in-call"] stale 1`
			if got := r.componentState("comp-busy"); got != want {
				t.Errorf("component rule: %s, want %s", got, want)
			}
			if got := r.systemState("sys-busy"); got != want {
				t.Errorf("system rule: %s, want %s", got, want)
			}
			// Observed again at the value it held, it counts again.
			r.propertyAt(r.ids["m1"], "in-call", "true", time.Now())
			drains(r.evalRig)[path]()
			if got := r.componentState("comp-busy"); got != "1 missing [] stale 0" {
				t.Errorf("component rule after the value came back: %s", got)
			}
			if got := r.systemState("sys-busy"); got != "1 missing [] stale 0" {
				t.Errorf("system rule after the value came back: %s", got)
			}
		})
	}
}

// age moves every rule's last run, and when it is next due, back in time.
func (r *evalRig) age(by string) {
	r.t.Helper()
	for _, tier := range []string{"component", "system"} {
		r.exec(`update ` + tier + `_calc_rule_state set computed_at = computed_at - interval '` + by + `', window_due_at = window_due_at - interval '` + by + `'`)
	}
}

// chain is a component rule "first" over room-temperature, with a rule that
// reads its output on the component and one on the system it staffs.
func chain(t *testing.T, output, firstExpr, nextExpr string) *systemRig {
	t.Helper()
	r := newSystemRig(t)
	r.assign("sys-1", "left", "m1")
	if _, err := r.create(storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "first", OwnerKind: rules.OwnerComponent,
		Inputs: []rules.CalcInput{{Alias: "t", Key: "room-temperature"}}, Reduce: rules.CalcReduce{Expr: firstExpr}, OutputKey: output}); err != nil {
		t.Fatal(err)
	}
	in := []rules.CalcInput{{Alias: "x", Key: output}}
	if _, err := r.create(storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "next", OwnerKind: rules.OwnerComponent,
		Inputs: in, Reduce: rules.CalcReduce{Expr: nextExpr}, OutputKey: "temp-twice"}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.createAt(storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "sys-next", OwnerKind: rules.OwnerSystem,
		Inputs: in, Reduce: rules.CalcReduce{Expr: nextExpr}, OutputKey: "temp-sum"}, storage.CalcRulePoint{System: "sys-1"}); err != nil {
		t.Fatal(err)
	}
	return r
}

// A rule's output is stored when it moves, so a rule reading it goes by when
// the first rule last worked it out, and is worked out again itself, however
// long the first one's answer has stayed the same.
func TestCalcChainKeepsWorkingOnASteadyOutput(t *testing.T) {
	t.Parallel()
	for _, path := range []string{"one mark at a time", "in batches"} {
		for output, c := range map[string]struct{ first, next string }{
			"avg-temp":  {"max(t)", "max(x)"},
			"busy-flag": {"max(t) > 10", "any(x) ? 20.0 : 0.0"},
		} {
			t.Run(path+"/"+output, func(t *testing.T) {
				t.Parallel()
				r := chain(t, output, c.first, c.next)
				drain := drains(r.evalRig)[path]
				r.temp("m1", "", 20)
				drain()
				drain()
				want := "20 missing [] stale 0"
				if got := r.componentState("next"); got != want {
					t.Fatalf("the chain's first answer: %s, want %s", got, want)
				}
				// Two hours on: every stored output is two hours old, and each
				// rule last ran 40 minutes ago.
				r.exec(`update metric set ts = ts - interval '2 hours' where source_rule is not null`)
				r.exec(`update property set ts = ts - interval '2 hours' where source_rule is not null`)
				r.age("40 minutes")
				r.temp("m1", "", 20)
				// A new pipeline each time remembers no fingerprint, as one
				// whose fingerprints have expired.
				drain()
				drain()
				for name, got := range map[string]string{"next": r.componentState("next"), "sys-next": r.systemState("sys-next")} {
					if got != want {
						t.Errorf("%s: %s, want %s", name, got, want)
					}
				}
				if n := count(t, r.conn, `select (select count(*) from component_calc_rule_state where computed_at < now() - interval '5 minutes')
					+ (select count(*) from system_calc_rule_state where computed_at < now() - interval '5 minutes')`); n != 0 {
					t.Errorf("%d rules of the chain were not worked out again", n)
				}
				if n := r.pending(); n != 0 {
					t.Errorf("%d marks left pending: a steady chain must settle", n)
				}
			})
		}
	}
}

// A rule that stopped working its output out holds nobody up: what reads it
// leaves it out, and takes it back when the rule runs again at the same answer.
func TestCalcChainLeavesOutAnOutputNoLongerWorkedOut(t *testing.T) {
	t.Parallel()
	for name, broken := range map[string]string{
		"it has not run for over an hour": `update component_calc_rule_state set computed_at = now() - interval '61 minutes' where rule_id = (select id from component_calc_rule where name = 'first')`,
		"its last run failed": `update component_calc_rule_state set computed_at = now(), value = null, error = 'divide by zero'
			where rule_id = (select id from component_calc_rule where name = 'first')`,
		"its input is gone": `update component_calc_rule_state set computed_at = now(), value = null, missing = '["room-temperature"]'
			where rule_id = (select id from component_calc_rule where name = 'first')`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := chain(t, "avg-temp", "max(t)", "max(x)")
			r.temp("m1", "", 20)
			r.drain()
			r.drain()
			r.exec(`update metric set ts = ts - interval '2 hours'`)
			r.exec(broken)
			r.exec(`insert into component_calc_rule_pending (rule_id, component_id, eval_key)
				select r.id, '` + r.ids["m1"] + `', '' from component_calc_rule r where r.name = 'next'`)
			r.exec(`insert into system_calc_rule_pending (rule_id, system_id) select r.id, '` + r.ids["sys-1"] + `' from system_calc_rule r`)
			r.drain()
			want := `none missing ["avg-temp"] stale 1`
			if got := r.componentState("next"); got != want {
				t.Fatalf("component reader: %s, want %s", got, want)
			}
			if got := r.systemState("sys-next"); got != want {
				t.Fatalf("system reader: %s, want %s", got, want)
			}
			r.temp("m1", "", 20)
			r.drain()
			// The rule's answer is the one it had, so nothing lands on the
			// readers: they look again by the clock, soon.
			if n := count(t, r.conn, `select (select count(*) from component_calc_rule_state where stale <> '[]' and window_due_at < now() + interval '6 minutes')
				+ (select count(*) from system_calc_rule_state where stale <> '[]' and window_due_at < now() + interval '6 minutes')`); n != 2 {
				t.Fatalf("%d of 2 readers are due again within minutes", n)
			}
			r.age("6 minutes")
			drains(r.evalRig)["in batches"]()
			want = "20 missing [] stale 0"
			if got := r.componentState("next"); got != want {
				t.Errorf("component reader once the rule ran again: %s, want %s", got, want)
			}
			if got := r.systemState("sys-next"); got != want {
				t.Errorf("system reader once the rule ran again: %s, want %s", got, want)
			}
		})
	}
}

// A batch that serves a rule before the rule it reads keeps the mark the second
// one's answer makes: one landing marks both, the reader is worked out on the
// old answer, and the new answer marks it again in the same batch.
func TestCalcBatchKeepsAMarkMadeWhileItServes(t *testing.T) {
	t.Parallel()
	r := newEvalRig(t)
	// Marks are served by time, then by rule id, and ids sort by creation: the
	// reader is created first, off until the output it reads has a writer.
	if _, err := r.create(storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "reader", OwnerKind: rules.OwnerComponent,
		Inputs: []rules.CalcInput{{Alias: "a", Key: "avg-temp"}, {Alias: "t", Key: "room-temperature"}}, Reduce: rules.CalcReduce{Expr: "max(a) + max(t)"},
		OutputKey: "temp-twice", Enabled: ptrBool(false)}); err != nil {
		t.Fatal(err)
	}
	r.avgRule("writer", "room-temperature", "avg-temp")
	on := true
	if _, err := r.gw.UpdateCalcRule(r.ctx, "", rules.OwnerComponent, "reader", storage.CalcRulePatch{ComponentRead: scope.Set{All: true}, Enabled: &on}, r.all); err != nil {
		t.Fatal(err)
	}
	pl := storage.NewPipeline(r.gw, storage.PipelineOptions{})
	for _, c := range []struct {
		temp float64
		want string
	}{{10, "20"}, {11, "22"}} {
		r.metric("room-temperature", "", c.temp)
		if _, err := pl.CalcTick(r.ctx); err != nil {
			t.Fatal(err)
		}
		if got := r.latest("temp-twice"); got != c.want {
			t.Fatalf("temp-twice %q at %v degrees, want %s", got, c.temp, c.want)
		}
	}
}

// A calculated value says when its rule last worked it out and what is wrong
// with it, on the component and the system reads, for a property and a metric.
func TestACalculatedValueSaysWhereItStands(t *testing.T) {
	t.Parallel()
	for output, expr := range map[string]string{"busy-flag": "any(call)", "avg-temp": "any(call) ? 1.0 : 0.0"} {
		t.Run(output, func(t *testing.T) {
			t.Parallel()
			r := callRules(t, output, expr)
			all := scope.Set{All: true}
			standing := func(kind, id string) storage.CalcStanding {
				t.Helper()
				ps, err := r.gw.EffectiveProperties(r.ctx, kind, id, all)
				if err != nil {
					t.Fatal(err)
				}
				for _, p := range ps {
					if p.PropertyTypeName == output {
						return p.Calc
					}
				}
				ms, err := r.gw.EffectiveMetrics(r.ctx, kind, id, all)
				if err != nil {
					t.Fatal(err)
				}
				for _, m := range ms {
					if m.MetricTypeName == output {
						return m.Calc
					}
				}
				t.Fatalf("no %s on the %s", output, kind)
				return storage.CalcStanding{}
			}
			sys := scalar(t, r.conn, `select id::text from system where name = 'sys-1'`)
			check := func(when, problem string, dated bool) {
				t.Helper()
				for kind, id := range map[string]string{"component": r.ids["m1"], "system": sys} {
					s := standing(kind, id)
					if s.Problem != problem || (s.At != nil) != dated {
						t.Errorf("%s, %s: %+v, want problem %q, dated %v", when, kind, s, problem, dated)
					}
					if s.At != nil && time.Since(*s.At) > time.Minute {
						t.Errorf("%s, %s: worked out at %v, want just now", when, kind, s.At)
					}
				}
			}
			r.propertyAt(r.ids["m1"], "in-call", "true", time.Now())
			r.drain()
			check("working", "", true)
			for _, tier := range []string{"component", "system"} {
				r.exec(`update ` + tier + `_calc_rule_state set computed_at = now() - interval '2 hours'`)
			}
			for kind, id := range map[string]string{"component": r.ids["m1"], "system": sys} {
				if s := standing(kind, id); s.Problem != storage.CalcProblemOverdue || s.At == nil {
					t.Errorf("two hours on, %s: %+v, want overdue and dated", kind, s)
				}
			}
			// A closed window's figure stands until the window rolls over.
			for _, tier := range []string{"component", "system"} {
				r.exec(`update ` + tier + `_calc_rule_state set window_due_at = now() + interval '9 days'`)
				if s := standing(tier, map[string]string{"component": r.ids["m1"], "system": sys}[tier]); s.Problem != storage.CalcProblemOverdue {
					t.Errorf("%s reading a plain input too: %+v, want overdue", tier, s)
				}
				r.exec(`update ` + tier + `_calc_rule_input set fold = 'avg', "window" = 'previous(month)'`)
				if s := standing(tier, map[string]string{"component": r.ids["m1"], "system": sys}[tier]); s.Problem != "" || s.At == nil {
					t.Errorf("%s over a closed window: %+v, want no problem", tier, s)
				}
				// Just past the rollover it is waiting its turn, not overdue.
				r.exec(`update ` + tier + `_calc_rule_state set window_due_at = now() - interval '5 seconds'`)
				if s := standing(tier, map[string]string{"component": r.ids["m1"], "system": sys}[tier]); s.Problem != "" {
					t.Errorf("%s seconds after the rollover: %+v, want no problem", tier, s)
				}
				r.exec(`update ` + tier + `_calc_rule_state set window_due_at = now() - interval '61 minutes'`)
				if s := standing(tier, map[string]string{"component": r.ids["m1"], "system": sys}[tier]); s.Problem != storage.CalcProblemOverdue {
					t.Errorf("%s an hour after the rollover: %+v, want overdue", tier, s)
				}
			}
			r.exec(`update component_calc_rule_state set error = 'boom'`)
			r.exec(`update system_calc_rule_state set error = 'boom'`)
			check("failing", storage.CalcProblemFailing, false)
			r.exec(`update component_calc_rule_state set error = '', value = null, missing = '["in-call"]', stale = '[{"key":"in-call"}]'`)
			r.exec(`update system_calc_rule_state set error = '', value = null, missing = '["in-call"]', stale = '[{"key":"in-call"}]'`)
			check("stale input", storage.CalcProblemStaleInput, false)
			r.exec(`delete from component_calc_rule_state`)
			r.exec(`delete from system_calc_rule_state`)
			check("not running", storage.CalcProblemNotRunning, false)
		})
	}
}

// A rule over a closed window (yesterday's, last month's) runs again only when
// the window rolls over. What reads it keeps running by the clock meanwhile, so
// neither its value nor one read from that goes stale.
func TestCalcChainOverAClosedWindowKeepsWorking(t *testing.T) {
	t.Parallel()
	r := chain(t, "avg-temp", "max(t)", "max(x)")
	r.temp("m1", "", 20)
	r.drain()
	r.drain()
	// The first rule now stands for one over a closed window, as its state
	// would after the boundary: due next at the coming one.
	r.exec(`update component_calc_rule_input set fold = 'max', "window" = 'previous(month)' where rule_id = (select id from component_calc_rule where name = 'first')`)
	r.exec(`update metric set ts = ts - interval '2 hours'`)
	r.age("30 minutes")
	r.exec(`update component_calc_rule_state set computed_at = now() - interval '9 days', window_due_at = now() + interval '9 days'
		where rule_id = (select id from component_calc_rule where name = 'first')`)
	drains(r.evalRig)["in batches"]()
	want := "20 missing [] stale 0"
	if got := r.componentState("next"); got != want {
		t.Errorf("component reader: %s, want %s", got, want)
	}
	if got := r.systemState("sys-next"); got != want {
		t.Errorf("system reader: %s, want %s", got, want)
	}
	if n := count(t, r.conn, `select (select count(*) from component_calc_rule_state where rule_id = (select id from component_calc_rule where name = 'next') and computed_at < now() - interval '5 minutes')
		+ (select count(*) from system_calc_rule_state where computed_at < now() - interval '5 minutes')`); n != 0 {
		t.Errorf("%d readers were not worked out again", n)
	}
}

// A rule that takes over a key at the value it already held writes it once under
// its own name: the row says which rule stands behind it.
func TestCalcOutputTakenOverByAnotherRuleIsItsOwn(t *testing.T) {
	t.Parallel()
	for _, path := range []string{"one mark at a time", "in batches"} {
		for output, expr := range map[string]string{"avg-temp": "max(t)", "busy-flag": "max(t) > 10"} {
			t.Run(path+"/"+output, func(t *testing.T) {
				t.Parallel()
				r := newEvalRig(t)
				drain := drains(r)[path]
				spec := storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "old", OwnerKind: rules.OwnerComponent,
					Inputs: []rules.CalcInput{{Alias: "t", Key: "room-temperature"}}, Reduce: rules.CalcReduce{Expr: expr}, OutputKey: output}
				if _, err := r.create(spec); err != nil {
					t.Fatal(err)
				}
				r.metric("room-temperature", "", 20)
				drain()
				off := false
				if _, err := r.gw.UpdateCalcRule(r.ctx, "", rules.OwnerComponent, "old", storage.CalcRulePatch{ComponentRead: scope.Set{All: true}, Enabled: &off}, r.all); err != nil {
					t.Fatal(err)
				}
				spec.Name = "new"
				if _, err := r.create(spec); err != nil {
					t.Fatal(err)
				}
				drain()
				rule, calc := r.valueOf(output)
				if rule != "new" || calc.Problem != "" || calc.At == nil {
					t.Errorf("the value is by %q, %+v, want by new with no problem", rule, calc)
				}
			})
		}
	}
}

// A rule moved to another output key stands behind that one alone: what it left
// on the old key is no longer worked out by anything.
func TestCalcOutputLeftBehindIsNotKeptFresh(t *testing.T) {
	t.Parallel()
	r := chain(t, "avg-temp", "max(t)", "max(x)")
	r.temp("m1", "", 20)
	r.drain()
	r.drain()
	moved := "busy-level"
	r.exec(`insert into metric_type (name, data_type, namespace) select 'busy-level', data_type, namespace from metric_type where name = 'avg-temp'`)
	if _, err := r.gw.UpdateCalcRule(r.ctx, "", rules.OwnerComponent, "first", storage.CalcRulePatch{ComponentRead: scope.Set{All: true}, OutputKey: &moved}, r.all); err != nil {
		t.Fatal(err)
	}
	r.drain()
	r.exec(`update metric set ts = ts - interval '2 hours' where series_id in (select id from metric_series where metric_type_id = (select id from metric_type where name = 'avg-temp'))`)
	r.age("30 minutes")
	r.drain()
	if got, want := r.componentState("next"), `none missing ["avg-temp"] stale 1`; got != want {
		t.Errorf("a reader of the old key: %s, want %s", got, want)
	}
	r.comp = r.ids["m1"]
	if _, calc := r.valueOf("avg-temp"); calc.Problem != storage.CalcProblemNotRunning {
		t.Errorf("the old key's value: %+v, want not running", calc)
	}
}

// A binding taken away and given back within a fingerprint's life is worked out
// again, though its inputs read as they did.
func TestCalcRuleBoundAgainIsWorkedOut(t *testing.T) {
	t.Parallel()
	r := newEvalRig(t)
	r.avgRule("rule", "room-temperature", "avg-temp")
	r.metric("room-temperature", "", 20)
	pl := storage.NewPipeline(r.gw, storage.PipelineOptions{})
	tick := func() {
		t.Helper()
		if _, err := pl.CalcTick(r.ctx); err != nil {
			t.Fatal(err)
		}
	}
	tick()
	r.exec(`delete from component_calc_rule_state`)
	r.exec(`insert into component_calc_rule_pending (rule_id, component_id, eval_key) select id, '` + r.comp + `', '' from component_calc_rule`)
	tick()
	if got := r.componentState("rule"); got != "20 missing [] stale 0" {
		t.Errorf("state after the rule came back: %s", got)
	}
}

// valueOf is the rule a calculated value on the component names, and where it stands.
func (r *evalRig) valueOf(key string) (string, storage.CalcStanding) {
	r.t.Helper()
	all := scope.Set{All: true}
	ps, err := r.gw.EffectiveProperties(r.ctx, "component", r.comp, all)
	if err != nil {
		r.t.Fatal(err)
	}
	for _, p := range ps {
		if p.PropertyTypeName == key {
			return p.SourceRule, p.Calc
		}
	}
	ms, err := r.gw.EffectiveMetrics(r.ctx, "component", r.comp, all)
	if err != nil {
		r.t.Fatal(err)
	}
	for _, m := range ms {
		if m.MetricTypeName == key {
			return m.SourceRule, m.Calc
		}
	}
	r.t.Fatalf("no %s on the component", key)
	return "", storage.CalcStanding{}
}

// A key that was pushed and is now another rule's output, at the same value, is
// a new thing to its reader: it runs, and from then on by the clock.
func TestCalcReaderOfAKeyARuleTookOverComesDue(t *testing.T) {
	t.Parallel()
	r := newEvalRig(t)
	r.avgRule("reader", "avg-temp", "temp-twice")
	r.metric("avg-temp", "", 20)
	pl := storage.NewPipeline(r.gw, storage.PipelineOptions{})
	tick := func() {
		t.Helper()
		if _, err := pl.CalcTick(r.ctx); err != nil {
			t.Fatal(err)
		}
	}
	due := func() int {
		return count(t, r.conn, `select count(*) from component_calc_rule_state where rule_id = (select id from component_calc_rule where name = 'reader')
			and window_due_at between now() + interval '20 minutes' and now() + interval '30 minutes'`)
	}
	tick()
	if got := r.componentState("reader"); got != "20 missing [] stale 0" || due() != 0 {
		t.Fatalf("over a pushed value: %s, %d due by the clock, want 20 and none", got, due())
	}
	r.avgRule("writer", "room-temperature", "avg-temp")
	r.metric("room-temperature", "", 20)
	tick()
	tick()
	if due() != 1 {
		t.Error("the reader of another rule's output is not due again by the clock")
	}
}

// State an earlier release left on a rule that reads another's output is made
// due once by the upgrade, and no other rule's is.
func TestTheUpgradeMakesSteadyChainsDue(t *testing.T) {
	t.Parallel()
	r := chain(t, "avg-temp", "max(t)", "max(x)")
	r.temp("m1", "", 20)
	r.drain()
	r.drain()
	r.exec(`update component_calc_rule_state set window_due_at = null`)
	r.exec(`update system_calc_rule_state set window_due_at = null`)
	raw, err := db.FS.ReadFile("migrations/20261229185500_calc_chain_due.sql")
	if err != nil {
		t.Fatal(err)
	}
	up, _, _ := strings.Cut(string(raw), "-- migrate:down")
	r.exec(up)
	if got := scalar(t, r.conn, `select string_agg(name, ',' order by name) from (
		select r.name from component_calc_rule_state s join component_calc_rule r on r.id = s.rule_id where s.window_due_at is not null
		union all select r.name from system_calc_rule_state s join system_calc_rule r on r.id = s.rule_id where s.window_due_at is not null) x`); got != "next,sys-next" {
		t.Errorf("due after the upgrade: %q, want the two readers", got)
	}
}

// A row a deleted endpoint read is gone for good, as an ended one is: neither
// makes the values worked out from the rest look wrong.
func TestAGoneRowIsNoProblemOfACalculatedValue(t *testing.T) {
	t.Parallel()
	r := newEvalRig(t)
	r.avgRule("rule", "room-temperature", "avg-temp")
	r.metric("room-temperature", "a", 20)
	r.drain()
	r.exec(`update component_calc_rule_state set stale = jsonb_build_array(jsonb_build_object('key', 'room-temperature', 'component', component_id, 'instance', 'b'))`)
	if _, calc := r.valueOf("avg-temp"); calc.Problem != storage.CalcProblemStaleInput {
		t.Fatalf("a row that may come back: %+v, want a stale input", calc)
	}
	r.exec(`insert into deleted_endpoint_instance (component_id, instance, source, ended_at) values ('` + r.comp + `', 'b', 'old', now())`)
	if _, calc := r.valueOf("avg-temp"); calc.Problem != "" {
		t.Errorf("a row of a deleted endpoint: %+v, want no problem", calc)
	}
}

// A system rule that asks each member for its own value (.has, .value) leaves
// out a member's old one like a list does: a device that went quiet days ago
// does not still count as in a call.
func TestCalcMemberRecordLeavesOutAStaleValue(t *testing.T) {
	t.Parallel()
	const old = 72 * time.Hour
	for _, path := range []string{"one mark at a time", "in batches"} {
		for name, c := range map[string]struct {
			input rules.CalcInput
			expr  string
			land  func(r *systemRig)
			want  string
		}{
			"property": {rules.CalcInput{Alias: "call", Key: "in-call"}, "count(members, .has.call && .value.call) * 1.0", func(r *systemRig) {
				r.propertyAt(r.ids["m1"], "in-call", "true", time.Now().Add(-old))
				r.propertyAt(r.ids["m2"], "in-call", "false", time.Now())
			}, "0 missing [] stale 1"},
			"metric": {rules.CalcInput{Alias: "t", Key: "room-temperature"}, "count(members, .has.t && .value.t > 25) * 1.0", func(r *systemRig) {
				r.tempAt("m1", "", 30, time.Now().Add(-old))
				r.temp("m2", "", 20)
			}, "0 missing [] stale 1"},
			// Its named value is current, so it is the one the lists carry; the
			// member's own is still an old one.
			"beside a named value": {rules.CalcInput{Alias: "t", Key: "room-temperature"}, "count(members, .has.t && .value.t > 25) * 1.0", func(r *systemRig) {
				r.tempAt("m1", "", 30, time.Now().Add(-old))
				r.temp("m1", "rack", 21)
				r.temp("m2", "", 20)
			}, "0 missing [] stale 0"},
			"an input that names the instance": {rules.CalcInput{Alias: "t", Key: "room-temperature", Instance: "rack"}, "count(members, .has.t && .value.t > 25) * 1.0", func(r *systemRig) {
				r.tempAt("m1", "rack", 30, time.Now().Add(-old))
				r.temp("m2", "rack", 20)
			}, "0 missing [] stale 1"},
			"current values still count": {rules.CalcInput{Alias: "t", Key: "room-temperature"}, "count(members, .has.t && .value.t > 25) * 1.0", func(r *systemRig) {
				r.temp("m1", "", 30)
				r.temp("m1", "rack", 21)
				r.temp("m2", "", 20)
			}, "1 missing [] stale 0"},
		} {
			t.Run(path+"/"+name, func(t *testing.T) {
				t.Parallel()
				r := newSystemRig(t)
				r.assign("sys-1", "left", "m1")
				r.assign("sys-1", "right", "m2")
				if _, err := r.createAt(storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "calls", OwnerKind: rules.OwnerSystem,
					Inputs: []rules.CalcInput{c.input}, Reduce: rules.CalcReduce{Expr: c.expr}, OutputKey: "avg-temp"}, storage.CalcRulePoint{System: "sys-1"}); err != nil {
					t.Fatal(err)
				}
				c.land(r)
				drains(r.evalRig)[path]()
				if got := r.systemState("calls"); got != c.want {
					t.Errorf("%s, want %s", got, c.want)
				}
			})
		}
	}
}

func (r *systemRig) tempAt(comp, instance string, v float64, at time.Time) {
	r.t.Helper()
	if err := r.gw.InsertMetricSamples(r.ctx, storage.PushWriter(), []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: r.ids[comp],
		Key: "room-temperature", Instance: instance, Value: v, TS: at}}); err != nil {
		r.t.Fatal(err)
	}
}
