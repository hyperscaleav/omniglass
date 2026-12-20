package storage_test

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A system rule's firing names the services behind the values its fill read
// (#3633): the values on the system itself, which a service reports through an
// manages relationship, and on the components that fill its slots.

type sysObsRig struct {
	*healthFixture
	ctx   context.Context
	ids   map[string]string
	rels  map[string]string
	rule  *storage.SystemEventRule
	batch bool
}

func newSysObsRig(t *testing.T, batch bool, fire string) *sysObsRig {
	t.Helper()
	f := newHealthFixture(t)
	ctx := context.Background()
	r := &sysObsRig{healthFixture: f, ctx: ctx, ids: map[string]string{}, rels: map[string]string{}, batch: batch}
	for _, n := range []string{"ucc-a", "ucc-b"} {
		if _, err := f.gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: n}, f.all, f.all, f.all, f.all, f.all); err != nil {
			t.Fatal(err)
		}
		var id string
		if err := f.conn.QueryRow(ctx, `select id::text from component where name = $1`, n).Scan(&id); err != nil {
			t.Fatal(err)
		}
		r.ids[n] = id
	}
	var sysID string
	if err := f.conn.QueryRow(ctx, `select id::text from system where name = 'hq-huddle'`).Scan(&sysID); err != nil {
		t.Fatal(err)
	}
	r.ids["hq-huddle"] = sysID
	rule, err := f.gw.CreateSystemEventRule(ctx, "", storage.SystemEventRuleSpec{Name: "obs-sys", FireCriteria: &fire,
		Severity: ptrStr("warning"), FireEventType: ptrStr("rule-fired"), Message: ptrStr("Too many"), BindSystem: "hq-huddle",
		ComponentRead: f.all, SystemRead: f.all, SystemUpdate: f.all, VariableRead: f.all}, f.all)
	if err != nil {
		t.Fatal(err)
	}
	r.rule = rule
	return r
}

func (r *sysObsRig) manage(t *testing.T, service, record string) {
	t.Helper()
	rel, err := r.gw.CreateRelationship(r.ctx, "", storage.RelationshipSpec{Type: "manages", UpstreamKind: "component", Upstream: service,
		DownstreamKind: "system", Downstream: "hq-huddle", Key: "ucc-room-id", Value: record}, allRelScopes())
	if err != nil {
		t.Fatalf("%s manages hq-huddle: %v", service, err)
	}
	r.rels[service] = rel.ID
}

// report has service report one metric value on the system, and evaluates it.
func (r *sysObsRig) report(t *testing.T, service, key string, value float64) {
	t.Helper()
	w := []storage.MetricSampleWrite{{OwnerKind: "system", OwnerID: r.ids["hq-huddle"], Key: key, Value: value, Source: service + "/feed", TS: time.Now()}}
	if err := r.gw.InsertMetricSamples(r.ctx, storage.FanoutWriter(r.ids[service]), w); err != nil {
		t.Fatalf("%s reports %s: %v", service, key, err)
	}
	r.evaluate(t)
}

func (r *sysObsRig) evaluate(t *testing.T) {
	t.Helper()
	var err error
	if r.batch {
		err = r.gw.ExportEvaluateSystemBatch(r.ctx, []string{r.ids["hq-huddle"]}, time.Now())
	} else {
		err = r.gw.ExportEvaluateSystem(r.ctx, r.ids["hq-huddle"])
	}
	if err != nil {
		t.Fatal(err)
	}
}

func (r *sysObsRig) names(ids []string) []string {
	var out []string
	for _, id := range ids {
		n := id
		for name, v := range r.ids {
			if v == id {
				n = name
			}
		}
		out = append(out, n)
	}
	slices.Sort(out)
	return out
}

func (r *sysObsRig) firingSet(t *testing.T) (set []string, firing bool) {
	t.Helper()
	var ids []string
	err := r.conn.QueryRow(r.ctx, `select upstream_component_ids::text[] from system_event_rule_firing where system_id = $1 and rule_id = $2`, r.ids["hq-huddle"], r.rule.ID).Scan(&ids)
	if err == pgx.ErrNoRows {
		return nil, false
	}
	if err != nil {
		t.Fatal(err)
	}
	return r.names(ids), true
}

func (r *sysObsRig) alarmSet(t *testing.T) []string {
	t.Helper()
	var ids []string
	if err := r.conn.QueryRow(r.ctx, `select upstream_component_ids::text[] from alarm where system_id = $1 and system_event_rule_id = $2 order by raised_at desc limit 1`,
		r.ids["hq-huddle"], r.rule.ID).Scan(&ids); err != nil {
		t.Fatal(err)
	}
	return r.names(ids)
}

func eachSystemPath(t *testing.T, fire string, run func(t *testing.T, r *sysObsRig)) {
	t.Helper()
	for name, batch := range map[string]bool{"single": false, "batch": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			run(t, newSysObsRig(t, batch, fire))
		})
	}
}

func TestASystemFiringNamesTheServiceThatReportedItsValue(t *testing.T) {
	t.Parallel()
	eachSystemPath(t, `system["participant-count"] > 30`, func(t *testing.T, r *sysObsRig) {
		r.manage(t, "ucc-a", "rec-a")
		r.report(t, "ucc-a", "participant-count", 40)
		set, ok := r.firingSet(t)
		if !ok || !slices.Equal(set, []string{"ucc-a"}) {
			t.Fatalf("system firing managed_by = %v (firing %v), want [ucc-a]", set, ok)
		}
		if got := r.alarmSet(t); !slices.Equal(got, []string{"ucc-a"}) {
			t.Fatalf("the system alarm's copy = %v, want [ucc-a]", got)
		}
	})
}

// A rule that reads two values names the service behind each, and one leaves
// when its relationship ends.
func TestASystemFiringNamesEveryServiceBehindTheValuesItRead(t *testing.T) {
	t.Parallel()
	eachSystemPath(t, `system["participant-count"] > 30 || system["booking-count"] > 30`, func(t *testing.T, r *sysObsRig) {
		r.manage(t, "ucc-a", "rec-a")
		r.manage(t, "ucc-b", "rec-b")
		r.report(t, "ucc-b", "booking-count", 10)
		r.report(t, "ucc-a", "participant-count", 40)
		set, ok := r.firingSet(t)
		if !ok || !slices.Equal(set, []string{"ucc-a", "ucc-b"}) {
			t.Fatalf("system firing managed_by = %v (firing %v), want both", set, ok)
		}
		if err := r.gw.EndRelationship(r.ctx, "", r.rels["ucc-b"], allRelScopes()); err != nil {
			t.Fatal(err)
		}
		if err := r.gw.SweepEventRules(r.ctx, time.Now()); err != nil {
			t.Fatal(err)
		}
		set, _ = r.firingSet(t)
		if !slices.Equal(set, []string{"ucc-a"}) {
			t.Fatalf("after b's relationship ended: %v, want [ucc-a]", set)
		}
		if got := r.alarmSet(t); !slices.Equal(got, []string{"ucc-a"}) {
			t.Fatalf("the alarm's copy after b left = %v, want [ucc-a]", got)
		}
		// Its last value still counts, but the next evaluation does not name it again.
		r.evaluate(t)
		if set, _ = r.firingSet(t); !slices.Equal(set, []string{"ucc-a"}) {
			t.Fatalf("evaluated again after b left: %v, want [ucc-a]", set)
		}
	})
}

// A second service that starts reporting a value the fill reads joins the
// firing already open, on the next evaluation.
func TestASystemFiringTakesInAServiceThatStartsReporting(t *testing.T) {
	t.Parallel()
	eachSystemPath(t, `system["participant-count"] > 30 || system["booking-count"] > 30`, func(t *testing.T, r *sysObsRig) {
		r.manage(t, "ucc-a", "rec-a")
		r.manage(t, "ucc-b", "rec-b")
		r.report(t, "ucc-a", "booking-count", 5)
		r.report(t, "ucc-a", "participant-count", 40)
		if set, _ := r.firingSet(t); !slices.Equal(set, []string{"ucc-a"}) {
			t.Fatalf("one service: %v", set)
		}
		r.report(t, "ucc-b", "booking-count", 50)
		if set, _ := r.firingSet(t); !slices.Equal(set, []string{"ucc-a", "ucc-b"}) {
			t.Fatalf("a second joins: %v, want both", set)
		}
	})
}

func TestASystemSetThatDoesNotChangeWritesNothing(t *testing.T) {
	t.Parallel()
	r := newSysObsRig(t, true, `system["participant-count"] > 30`)
	r.manage(t, "ucc-a", "rec-a")
	r.report(t, "ucc-a", "participant-count", 40)
	tr := &allSQL{}
	gw, err := storage.NewPG(r.ctx, r.dsn, storage.WithQueryTracer(tr))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	if err := gw.ExportEvaluateSystemBatch(r.ctx, []string{r.ids["hq-huddle"]}, time.Now()); err != nil {
		t.Fatal(err)
	}
	stmts := tr.take()
	if len(stmts) == 0 {
		t.Fatal("nothing was traced, so the test proves nothing")
	}
	for _, s := range stmts {
		q := strings.Join(strings.Fields(strings.ToLower(s)), " ")
		if (strings.HasPrefix(q, "update") || strings.HasPrefix(q, "insert") || strings.HasPrefix(q, "delete")) &&
			(strings.Contains(q, "event_rule_firing") || strings.Contains(q, "update alarm ") || strings.Contains(q, "insert into alarm ")) {
			t.Fatalf("an unchanged set wrote: %s", s)
		}
	}
}

// allSQL records every statement, whatever evaluation it belongs to.
type allSQL struct {
	mu   sync.Mutex
	sqls []string
}

func (a *allSQL) Evaluated(storage.EvalCost) {}

func (a *allSQL) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	a.mu.Lock()
	a.sqls = append(a.sqls, d.SQL)
	a.mu.Unlock()
	return ctx
}

func (a *allSQL) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func (a *allSQL) take() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := a.sqls
	a.sqls = nil
	return out
}

// A system rule that reads a slot member's value names the service that
// manages the member, which has no relationship to the system itself. The
// sweep keeps it: it still manages what the firing read, so dropping it would
// only have the next evaluation write it back.
func TestTheSweepKeepsTheServiceOfASlotMembersValue(t *testing.T) {
	t.Parallel()
	eachSystemPath(t, `any(slot["table-mic"].members, #["participant-count"] > 30)`, func(t *testing.T, r *sysObsRig) {
		var bar string
		if err := r.conn.QueryRow(r.ctx, `select id::text from component where name = 'bar-1'`).Scan(&bar); err != nil {
			t.Fatal(err)
		}
		r.ids["bar-1"] = bar
		rel, err := r.gw.CreateRelationship(r.ctx, "", storage.RelationshipSpec{Type: "manages", UpstreamKind: "component", Upstream: "ucc-a",
			DownstreamKind: "component", Downstream: "bar-1", Key: "ucc-room-id", Value: "rec-bar"}, allRelScopes())
		if err != nil {
			t.Fatalf("ucc-a manages bar-1: %v", err)
		}
		w := []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: bar, Key: "participant-count", Value: 40, Source: "ucc-a/feed", TS: time.Now()}}
		if err := r.gw.InsertMetricSamples(r.ctx, storage.FanoutWriter(r.ids["ucc-a"]), w); err != nil {
			t.Fatalf("ucc-a reports on bar-1: %v", err)
		}
		r.evaluate(t)
		if set, ok := r.firingSet(t); !ok || !slices.Equal(set, []string{"ucc-a"}) {
			t.Fatalf("system firing managed_by = %v (firing %v), want [ucc-a]", set, ok)
		}
		if err := r.gw.SweepEventRules(r.ctx, time.Now()); err != nil {
			t.Fatal(err)
		}
		if set, _ := r.firingSet(t); !slices.Equal(set, []string{"ucc-a"}) {
			t.Fatalf("after the sweep the firing names %v, want [ucc-a]: it still manages the member", set)
		}
		if got := r.alarmSet(t); !slices.Equal(got, []string{"ucc-a"}) {
			t.Fatalf("after the sweep the alarm names %v, want [ucc-a]", got)
		}
		// Once it stops managing the member, the sweep drops it.
		if err := r.gw.EndRelationship(r.ctx, "", rel.ID, allRelScopes()); err != nil {
			t.Fatal(err)
		}
		if err := r.gw.SweepEventRules(r.ctx, time.Now()); err != nil {
			t.Fatal(err)
		}
		if set, _ := r.firingSet(t); len(set) != 0 {
			t.Fatalf("after its relationship to the member ended the firing names %v, want none", set)
		}
	})
}
