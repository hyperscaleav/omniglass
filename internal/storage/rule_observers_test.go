package storage_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// ADR-2877 points 1 and 6 on the rule evaluator (#2885): with a plain value
// at the empty instance, two endpoints observing one component's key are two
// series of one instance. A rule judges each observer's own series and
// reduces across the instance's observers the worst-case way (any observer
// firing holds the instance firing; it clears once none does), so one
// observer's healthy reading never clears, or breaks the streak of, what
// another observer reports. Its criteria bind the observer as source.
func TestARuleJudgesEachObserverOfAnInstance(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("seed: %v", err)
	}
	all := scope.Set{All: true}
	comp, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "lamp-1"}, all, all, all, all, all)
	if err != nil {
		t.Fatalf("create component: %v", err)
	}
	if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: "edge"}, all, all); err != nil {
		t.Fatalf("create outpost: %v", err)
	}
	conn := connectDSN(t, dsn)
	mustExec(t, conn, `insert into endpoint (name, transport, component, outpost_id, params) values
		('tcp', 'tcp', $1::uuid, (select user_id from outpost where name = 'edge'), '{"target":"10.0.0.1:23"}'::jsonb),
		('ssh', 'ssh', $1::uuid, (select user_id from outpost where name = 'edge'), '{"target":"10.0.0.1:22"}'::jsonb)`, comp.ID)
	hot, err := gw.CreateEventRule(ctx, "", storage.EventRuleSpec{FireEventType: "rule-fired", Name: "lamp-hot",
		SampleKey: "temperature", Fire: criteria("gt", 50), Severity: "high"}, all)
	if err != nil {
		t.Fatalf("create lamp-hot: %v", err)
	}
	sshHot, err := gw.CreateEventRule(ctx, "", storage.EventRuleSpec{FireEventType: "rule-fired", Name: "ssh-hot",
		SampleKey: "temperature", Fire: rules.Criteria{Expr: `source == "ssh" && value > 50`}, Severity: "high"}, all)
	if err != nil {
		t.Fatalf("create ssh-hot: %v", err)
	}
	slow, err := gw.CreateEventRule(ctx, "", storage.EventRuleSpec{FireEventType: "rule-fired", Name: "lamp-hot-sustained",
		SampleKey: "temperature", Fire: criteria("gt", 50), FireSustain: time.Hour, Severity: "high"}, all)
	if err != nil {
		t.Fatalf("create lamp-hot-sustained: %v", err)
	}
	for _, rule := range []string{"lamp-hot", "ssh-hot", "lamp-hot-sustained"} {
		bindComponents(t, gw, rule, "lamp-1")
	}
	base := time.Now().UTC().Truncate(time.Second).Add(-10 * time.Minute)
	seq := 0
	observe := func(ep string, v float64) {
		t.Helper()
		seq++
		if _, err := gw.LandBatch(ctx, storage.IngestBatch{BatchID: fmt.Sprintf("obs-%d", seq), Writer: storage.OutpostWriter(comp.ID, ep),
			Metrics: []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: comp.ID, Key: "temperature",
				Source: ep, Value: v, TS: base.Add(time.Duration(seq) * time.Second)}}}); err != nil {
			t.Fatalf("observe %v from %s: %v", v, ep, err)
		}
	}
	openOf := func(r *storage.EventRule) int {
		t.Helper()
		var n int
		if err := conn.QueryRow(ctx, `select count(*) from alarm where component_id = $1::uuid and raised_by_rule_id = $2::uuid
			and cleared_at is null and dedup_key = 'rule:' || $2`, comp.ID, r.ID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	pending := func(r *storage.EventRule) string {
		t.Helper()
		got := snapshotRows(t, conn, `select pending from component_event_rule_state where rule_id = '`+r.ID+`'`, true)
		if len(got) == 0 {
			return ""
		}
		return got[0]
	}

	// tcp reads the lamp hot: the rule fires on the empty instance, and the
	// sustained rule's streak starts.
	observe("tcp", 60)
	if openOf(hot) != 1 || pending(slow) != "fire" {
		t.Fatalf("tcp hot: want lamp-hot open and lamp-hot-sustained pending fire; got %d open, pending %q", openOf(hot), pending(slow))
	}
	// ssh reads it cool: two series of one instance, and tcp's still says hot.
	observe("ssh", 20)
	if got := snapshotRows(t, conn, `select s.instance || '@' || s.source from metric_series s
		join metric_type t on t.id = s.metric_type_id where t.name = 'temperature' and s.owner_id = '`+comp.ID+`'`, true); len(got) != 2 || got[0] != "@ssh" || got[1] != "@tcp" {
		t.Fatalf("two observers of the empty instance: series %v, want one each for ssh and tcp", got)
	}
	if openOf(hot) != 1 {
		t.Errorf("ssh cool while tcp is hot: lamp-hot has %d open, want it held open", openOf(hot))
	}
	if pending(slow) != "fire" {
		t.Errorf("ssh cool while tcp is hot: lamp-hot-sustained pending %q, want its fire streak kept", pending(slow))
	}
	if openOf(sshHot) != 0 {
		t.Errorf("tcp hot names no ssh source: ssh-hot has %d open, want none", openOf(sshHot))
	}
	// The reconcile pass reads the instance's observers the same way: it
	// finds nothing drifted, so the alarm and the streak stand.
	if err := gw.ReconcileEventRules(ctx, &storage.RuleReconcileState{}); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if openOf(hot) != 1 || pending(slow) != "fire" {
		t.Errorf("after a reconcile pass: lamp-hot %d open, lamp-hot-sustained pending %q; want both held", openOf(hot), pending(slow))
	}
	// ssh reads it hot: the source-bound rule fires on its own observer.
	observe("ssh", 55)
	if openOf(sshHot) != 1 {
		t.Errorf("ssh hot: ssh-hot has %d open, want one", openOf(sshHot))
	}
	// Both cool: every observer clears, so the instance clears.
	observe("tcp", 30)
	if openOf(hot) != 1 {
		t.Errorf("tcp cool while ssh is hot: lamp-hot has %d open, want it held open", openOf(hot))
	}
	observe("ssh", 25)
	if openOf(hot) != 0 || openOf(sshHot) != 0 || pending(slow) != "" {
		t.Errorf("both cool: lamp-hot %d open, ssh-hot %d open, lamp-hot-sustained pending %q; want all clear", openOf(hot), openOf(sshHot), pending(slow))
	}
	// The metrics read shows the instance's newest reading and names the
	// observer it came from.
	ms, err := gw.EffectiveMetrics(ctx, "component", comp.ID, all)
	if err != nil {
		t.Fatalf("effective metrics: %v", err)
	}
	for _, m := range ms {
		if m.MetricTypeName == "temperature" && (m.Instance != "" || m.Source != "ssh" || string(m.SampleValue) != "25") {
			t.Errorf("temperature on the metrics read: instance %q from %q = %s, want the empty instance from ssh = 25", m.Instance, m.Source, m.SampleValue)
		}
	}
}

// A rule created over a key primes on each instance's live observers only
// (#2885): a retired observer's frozen reading (an endpoint the component no
// longer has) raises nothing, as the sweep and the reconcile pass leave it
// out.
func TestARulesPrimeLeavesOutARetiredObserver(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("seed: %v", err)
	}
	all := scope.Set{All: true}
	comp, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "lamp-2"}, all, all, all, all, all)
	if err != nil {
		t.Fatalf("create component: %v", err)
	}
	if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: "edge"}, all, all); err != nil {
		t.Fatalf("create outpost: %v", err)
	}
	conn := connectDSN(t, dsn)
	mustExec(t, conn, `insert into endpoint (name, transport, component, outpost_id, params) values
		('tcp', 'tcp', $1::uuid, (select user_id from outpost where name = 'edge'), '{"target":"10.0.0.1:23"}'::jsonb)`, comp.ID)
	base := time.Now().UTC().Truncate(time.Second).Add(-10 * time.Minute)
	for i, o := range []struct{ ep, v string }{{"ssh", "hdmi9"}, {"tcp", "hdmi1"}} {
		if _, err := gw.LandBatch(ctx, storage.IngestBatch{BatchID: fmt.Sprintf("p-%d", i), Writer: storage.OutpostWriter(comp.ID, o.ep),
			Properties: []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: comp.ID, Key: "video-input",
				Source: o.ep, Value: o.v, TS: base.Add(time.Duration(i) * time.Second)}}}); err != nil {
			t.Fatalf("observe from %s: %v", o.ep, err)
		}
	}
	r, err := gw.CreateEventRule(ctx, "", storage.EventRuleSpec{FireEventType: "rule-fired", Name: "on-hdmi9",
		SampleKey: "video-input", Fire: criteria("eq", "hdmi9"), Severity: "high"}, all)
	if err != nil {
		t.Fatalf("create rule: %v", err)
	}
	var n int
	if err := conn.QueryRow(ctx, `select count(*) from alarm where raised_by_rule_id = $1::uuid and cleared_at is null`, r.ID).Scan(&n); err != nil || n != 0 {
		t.Fatalf("a rule primed over a retired observer's reading: %d open (%v), want none", n, err)
	}
}
