package storage_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/collection/probekeys"
	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest/querycount"
)

// The transitions that still cost a handful each (#3366), measured together:
// a fire on a component with a dependency edge, a system fire of a rule
// another rule explains, an alarm an action rule notifies for, and the health
// recompute of the owners they move. The batch of N owners and the batch of M
// owners must cost the same number of statements, whatever N and M are. These
// tests count every statement the tick issues, not only the ones that write a
// transition, so a per-owner read or a per-location lock shows up as growth.

// statementShape is the shape of a tick's statements, one line each, for a
// failure message that names what grew.
func statementShape(stmts []string) map[string]int {
	m := map[string]int{}
	for _, s := range stmts {
		q := strings.Join(strings.Fields(s), " ")
		if len(q) > 120 {
			q = q[:120]
		}
		m[q]++
	}
	return m
}

// evaluationReads are the statements the rule evaluator makes to read a
// series again on a clear (newestOfSeries: the key's type, the series'
// newest sample, the settings its observer is judged by), one set a series.
// They read what is being judged, they write no transition and move no
// owner's health, so this file does not hold them to a fixed count: it
// measures what #3366 moves, the transitions and the health they cause. The
// property lane reads a series again with statements of its own. The last one
// is the check for a planned reboot, read once for each component that stops
// answering, which #3462 is to make one read.
var evaluationReads = []string{
	"select t.id::text from metric_type_in_effect()",
	"select coalesce(jsonb_agg(jsonb_build_array(o.source",
	"select namespace, doc, locks from setting_binding",
	"select t.id::text from property_type_in_effect()",
	"with recursive src(source) as (",
	"select case when h.value is not null then jsonb_build_array(",
	"select coalesce((select value #>> '{}' from property where owner_kind = 'component'",
}

// withoutEvaluationReads is stmts less the evaluator's own reads of a series,
// and how many that was.
func withoutEvaluationReads(stmts []string) (rest []string, reads int) {
	for _, s := range stmts {
		q := strings.Join(strings.Fields(s), " ")
		read := false
		for _, p := range evaluationReads {
			if strings.HasPrefix(q, p) {
				read = true
				break
			}
		}
		if read {
			reads++
			continue
		}
		rest = append(rest, s)
	}
	return rest, reads
}

// grew lists the statements whose count differs between two runs.
func grew(few, many []string) []string {
	a, b := statementShape(few), statementShape(many)
	var out []string
	for q, n := range b {
		if a[q] != n {
			out = append(out, fmt.Sprintf("%d -> %d: %s", a[q], n, q))
		}
	}
	return out
}

// countedComponentRig is a fleet of rooms, each holding a system with one
// component, every component depending on one upstream that is down, with an
// action rule that notifies on every raise and clear.
type countedComponentRig struct {
	f     *healthFixture
	ev    storage.Evaluator
	tr    *sqlTracer
	names []string
	ctx   context.Context
}

func newCountedComponentRig(t *testing.T, rooms int) *countedComponentRig {
	t.Helper()
	f := newHealthFixture(t)
	ctx := context.Background()
	all := f.all
	if _, err := f.gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "up-core"}, all, all, all, all, all); err != nil {
		t.Fatal(err)
	}
	names := make([]string, rooms)
	for i := range names {
		room, sys, comp := fmt.Sprintf("sc-room-%02d", i), fmt.Sprintf("sc-sys-%02d", i), fmt.Sprintf("sc-comp-%02d", i)
		names[i] = comp
		f.mustLocation(t, ctx, room, "room", ptrStr("hq-b1"))
		std := "health-huddle"
		if _, err := f.gw.CreateSystem(ctx, "", storage.SystemSpec{Name: sys, StandardID: &std, LocationName: &room}, all, all, all); err != nil {
			t.Fatal(err)
		}
		if _, err := f.gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: comp, ProductName: &f.bar.Name}, all, all, all, all, all); err != nil {
			t.Fatal(err)
		}
		if err := f.gw.AssignSlot(ctx, "", sys, "table-mic", comp, all, all, all, all); err != nil {
			t.Fatal(err)
		}
		if _, err := storagetest.Connect(ctx, f.gw, "", comp, storagetest.Link{Upstream: "up-core", Kind: connection.KindNetworkLink}, all); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range names {
		if err := storage.ExportBindRule(ctx, f.gw, "reachability-lost", storage.EventRuleBindingSpec{Component: c,
			Overrides: storage.EventRuleOverrides{FireSustain: new(time.Duration(0)), ClearSustain: new(time.Duration(0))}}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.gw.CreateNotificationTarget(ctx, "", storage.NotificationTargetSpec{Name: "sc-chat", Kind: storage.ChannelWebhook,
		URL: "https://hooks.example.com/sc"}, all, storage.SecretUse{}, storage.PeopleUse{}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.CreateActionRule(ctx, "", storage.ActionRuleSpec{Name: "sc-page", On: []string{"raised", "cleared"}, Targets: []string{"sc-chat"}}, all); err != nil {
		t.Fatal(err)
	}
	// The upstream stopped answering, so each dependent that stops answering is
	// an alarm it caused (ADR-3737).
	stopAnswering(t, ctx, f.gw, "up-core")
	tr := &sqlTracer{}
	gw, err := storage.NewPG(ctx, f.dsn, storage.WithQueryTracer(tr))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	ev, err := gw.Evaluator("production")
	if err != nil {
		t.Fatal(err)
	}
	return &countedComponentRig{f: f, ev: ev, tr: tr, names: names, ctx: storage.WithEvalAccount(ctx, &evalStatements{})}
}

// land lands one reading of every dependent's probe, up or down.
func (r *countedComponentRig) land(t *testing.T, id, value string) {
	t.Helper()
	b := storage.IngestBatch{BatchID: "sc-" + id, Writer: storage.OutpostWriter("", "")}
	for _, c := range r.names {
		b.Groups = append(b.Groups, storage.IngestGroup{TaskID: "t-" + c + id, Writer: storage.OutpostWriter(c, "tcp"),
			Properties: []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: c, Key: probekeys.EndpointReachable, Instance: "tcp", Value: value, TS: time.Now()}}})
	}
	if res, err := r.ev.Land(r.ctx, b); err != nil || !res.Landed || len(res.Refused) != 0 {
		t.Fatalf("land: %+v, %v", res, err)
	}
}

func (r *countedComponentRig) tick(t *testing.T) []string {
	t.Helper()
	r.tr.take()
	if _, err := r.ev.CalcTick(r.ctx); err != nil {
		t.Fatal(err)
	}
	return r.tr.take()
}

func TestAComponentBatchWithEdgesAndNotificationsCostsAFixedNumberOfStatements(t *testing.T) {
	t.Parallel()
	run := func(rooms int) (fire, clear []string) {
		r := newCountedComponentRig(t, rooms)
		r.land(t, "a", "down")
		r.tr.take()
		fire = r.tick(t)
		for _, c := range r.names {
			if got := openAlarms(t, r.f, c); got != 1 {
				t.Fatalf("%s has %d alarms after the fire tick, want 1", c, got)
			}
		}
		// Not vacuous: every dependent's alarm sits under the downed core's, and
		// the action rule wrote rows for the raises.
		var rooted, notified int
		if err := r.f.conn.QueryRow(r.ctx, `select count(*) from alarm where root_alarm_id is not null and cleared_at is null and component_id is not null`).Scan(&rooted); err != nil {
			t.Fatal(err)
		}
		if err := r.f.conn.QueryRow(r.ctx, `select count(*) from notification`).Scan(&notified); err != nil {
			t.Fatal(err)
		}
		if rooted != rooms || notified == 0 {
			t.Fatalf("%d of %d alarms are rooted and %d notification rows were written: the scenario does not hold edges or notifications", rooted, rooms, notified)
		}
		r.land(t, "b", "up")
		r.tr.take()
		clear = r.tick(t)
		for _, c := range r.names {
			if got := openAlarms(t, r.f, c); got != 0 {
				t.Fatalf("%s has %d alarms after the clear tick, want 0", c, got)
			}
		}
		return fire, clear
	}
	f1, c1 := run(3)
	f2, c2 := run(12)
	t.Logf("component fire: %d statements for 3 rooms, %d for 12", len(f1), len(f2))
	t.Logf("component clear: %d statements for 3 rooms, %d for 12", len(c1), len(c2))
	f1, r1 := withoutEvaluationReads(f1)
	f2, r2 := withoutEvaluationReads(f2)
	t.Logf("component fire, less the evaluator's own %d and %d reads: %d statements for 3 rooms, %d for 12", r1, r2, len(f1), len(f2))
	c1, r1 = withoutEvaluationReads(c1)
	c2, r2 = withoutEvaluationReads(c2)
	t.Logf("component clear, less the evaluator's own %d and %d reads of its series: %d statements for 3 rooms, %d for 12", r1, r2, len(c1), len(c2))
	if len(f1) != len(f2) {
		t.Errorf("a fire tick cost %d statements over 3 rooms and %d over 12, want the same number:\n  %s", len(f1), len(f2), strings.Join(grew(f1, f2), "\n  "))
	}
	if len(c1) != len(c2) {
		t.Errorf("a clear tick cost %d statements over 3 rooms and %d over 12, want the same number:\n  %s", len(c1), len(c2), strings.Join(grew(c1, c2), "\n  "))
	}
}

// The health recompute of N owners is a fixed number of statements: the
// owners a batch of alarms moves, however many rooms they sit in.
func TestHealthRecomputeOfManyOwnersCostsAFixedNumberOfStatements(t *testing.T) {
	t.Parallel()
	run := func(rooms int) []string {
		f := newHealthFixture(t)
		ctx := context.Background()
		all := f.all
		var systems []string
		for i := range rooms {
			room, sys := fmt.Sprintf("hr-room-%02d", i), fmt.Sprintf("hr-sys-%02d", i)
			f.mustLocation(t, ctx, room, "room", ptrStr("hq-b1"))
			std := "health-huddle"
			if _, err := f.gw.CreateSystem(ctx, "", storage.SystemSpec{Name: sys, StandardID: &std, LocationName: &room}, all, all, all); err != nil {
				t.Fatal(err)
			}
			var id string
			if err := f.conn.QueryRow(ctx, `select id::text from system where name = $1`, sys).Scan(&id); err != nil {
				t.Fatal(err)
			}
			systems = append(systems, id)
		}
		counter := querycount.New()
		gw, err := storage.NewPG(ctx, f.dsn, storage.WithQueryTracer(counter))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(gw.Close)
		counter.Reset()
		if err := gw.ExportRecompute(ctx, systems, nil); err != nil {
			t.Fatal(err)
		}
		return counter.Summary()
	}
	few, many := run(3), run(12)
	t.Logf("health recompute: %d statements for 3 rooms, %d for 12", len(few), len(many))
	if len(few) != len(many) {
		t.Errorf("a health recompute cost %d statements over 3 rooms and %d over 12, want the same number:\n  %s", len(few), len(many), strings.Join(grew(few, many), "\n  "))
	}
}

// A batch of system fires where one rule explains another, with an action rule
// notifying on every raise and clear, costs the same number of statements over
// 5 systems and over 40: each system's explained alarm finds its root in the
// round's one read, and the batch's notifications are queued in one batch
// (#3447, #3632, #3366).
func TestASystemBatchWithAnExplainedRuleCostsAFixedNumberOfStatements(t *testing.T) {
	t.Parallel()
	run := func(systems int) (fire, clear []string) {
		r := newSysTickRig(t, systems, 0)
		all := scope.Set{All: true}
		// The bench's rule is the explained one; this one explains it, on the
		// same slot and members, so every raise looks for its root.
		sev := "high"
		fireC, clearC := noPictureFire, noPictureClear
		if _, err := createBoundRule(r.ctx, r.cg, "bench-std", storage.SystemEventRuleSpec{ComponentRead: all, SystemRead: all,
			Name: "no-picture-root", FireCriteria: &fireC, ClearCriteria: &clearC, Severity: &sev, Explains: []string{"no-picture"}}); err != nil {
			t.Fatal(err)
		}
		if _, err := r.cg.CreateNotificationTarget(r.ctx, "", storage.NotificationTargetSpec{Name: "ops-chat", Kind: storage.ChannelWebhook,
			URL: "https://hooks.example.com/ops"}, all, storage.SecretUse{}, storage.PeopleUse{}); err != nil {
			t.Fatal(err)
		}
		if _, err := r.cg.CreateActionRule(r.ctx, "", storage.ActionRuleSpec{Name: "page-all", On: []string{"raised", "cleared"}, Targets: []string{"ops-chat"}}, all); err != nil {
			t.Fatal(err)
		}
		for range 3 {
			r.tick(t)
		}
		r.land(t, "absent")
		r.counter.Reset()
		r.tick(t)
		fire = r.counter.Summary()
		if got := r.openAlarms(t); got != systems*4 {
			t.Fatalf("%d alarms open after the fire tick, want %d", got, systems*4)
		}
		conn, err := pgx.Connect(r.ctx, r.dsn)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = conn.Close(r.ctx) }()
		var rooted, notified int
		if err := conn.QueryRow(r.ctx, `select count(*) from alarm where root_alarm_id is not null and cleared_at is null and system_id is not null`).Scan(&rooted); err != nil {
			t.Fatal(err)
		}
		if err := conn.QueryRow(r.ctx, `select count(*) from notification`).Scan(&notified); err != nil {
			t.Fatal(err)
		}
		if rooted != systems*2 || notified == 0 {
			t.Fatalf("%d of %d system alarms are rooted and %d notification rows were written: the scenario does not hold an explained rule or notifications", rooted, systems*2, notified)
		}
		r.land(t, "present")
		r.counter.Reset()
		r.tick(t)
		clear = r.counter.Summary()
		if got := r.openAlarms(t); got != 0 {
			t.Fatalf("%d alarms open after the clear tick, want none", got)
		}
		return fire, clear
	}
	f1, c1 := run(5)
	f2, c2 := run(40)
	t.Logf("system fire: %d statements for 5 systems, %d for 40", len(f1), len(f2))
	t.Logf("system clear: %d statements for 5 systems, %d for 40", len(c1), len(c2))
	if len(f1) != len(f2) {
		t.Errorf("a fire tick cost %d statements over 5 systems and %d over 40, want the same number:\n  %s", len(f1), len(f2), strings.Join(grew(f1, f2), "\n  "))
	}
	if len(c1) != len(c2) {
		t.Errorf("a clear tick cost %d statements over 5 systems and %d over 40, want the same number:\n  %s", len(c1), len(c2), strings.Join(grew(c1, c2), "\n  "))
	}
}
