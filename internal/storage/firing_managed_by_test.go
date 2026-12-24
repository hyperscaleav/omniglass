package storage_test

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A firing records the services whose values hold it (#3633): the managing
// components that reported a value that fires the rule. A value a component
// reported itself has no managing service and adds nothing.

// eachPath runs a test on both evaluation paths: the production evaluator,
// which evaluates a batch of marks set-based on its tick, and the per-mark
// reference, which evaluates each sample in the landing's own transaction. Both
// must name the same managing services.
func eachPath(t *testing.T, run func(t *testing.T, r *obsRig)) {
	t.Helper()
	for _, name := range []string{"production", "per-mark-serial"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			run(t, newObsRig(t, name))
		})
	}
}

// obsRig is one component (codec-1) that two services (ucc-a, ucc-b) manage,
// and a rule that fires when a value goes over 30. Values are sent through the
// production evaluator, as a landing does, and evaluated on its tick.
type obsRig struct {
	*healthFixture
	ctx  context.Context
	ev   storage.Evaluator
	ids  map[string]string // name -> id
	rels map[string]string // service name -> relationship id
	recs map[string]string // service name -> the record it is on
	rule *storage.EventRule
	seq  int
}

func newObsRig(t *testing.T, evaluator string) *obsRig {
	t.Helper()
	f := newHealthFixture(t)
	ctx := context.Background()
	r := &obsRig{healthFixture: f, ctx: ctx, ids: map[string]string{}, rels: map[string]string{}, recs: map[string]string{}}
	for _, n := range []string{"codec-1", "ucc-a", "ucc-b"} {
		if _, err := f.gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: n}, f.all, f.all, f.all, f.all, f.all); err != nil {
			t.Fatal(err)
		}
		var id string
		if err := f.conn.QueryRow(ctx, `select id::text from component where name = $1`, n).Scan(&id); err != nil {
			t.Fatal(err)
		}
		r.ids[n] = id
	}
	rule, err := f.gw.CreateEventRule(ctx, "", storage.EventRuleSpec{FireEventType: "rule-fired", Name: "obs-hot",
		SampleKey: "participant-count", Fire: criteria("gt", 30), Clear: ptrCriteria(criteria("le", 30)), Severity: "warning", Message: "Too many"}, f.all)
	if err != nil {
		t.Fatal(err)
	}
	r.rule = rule
	bindComponents(t, f.gw, "obs-hot", "codec-1")
	ev, err := f.gw.Evaluator(evaluator)
	if err != nil {
		t.Fatal(err)
	}
	r.ev = ev
	return r
}

// manage makes service manage codec-1 on a record of its own.
func (r *obsRig) manage(t *testing.T, service, record string) string {
	t.Helper()
	rel, err := r.gw.CreateRelationship(r.ctx, "", storage.RelationshipSpec{Type: "manages", UpstreamKind: "component", Upstream: service,
		DownstreamKind: "component", Downstream: "codec-1", Key: "ucc-room-id", Value: record}, allRelScopes())
	if err != nil {
		t.Fatalf("%s manages codec-1: %v", service, err)
	}
	r.rels[service], r.recs[service] = rel.ID, record
	return rel.ID
}

// send lands one value of the key on codec-1 as service reports it ("" for the
// component's own report) and evaluates it.
func (r *obsRig) send(t *testing.T, service string, value float64) {
	t.Helper()
	r.seq++
	b := storage.IngestBatch{BatchID: "obs-" + service + "-" + time.Now().Format("150405.000000") + string(rune('a'+r.seq)), Writer: storage.OutpostWriter("", "")}
	w := storage.MetricSampleWrite{OwnerKind: "component", OwnerID: "codec-1", Key: "participant-count", Value: value, TS: time.Now()}
	if service == "" {
		w.Source = "poll"
		b.Groups = []storage.IngestGroup{{TaskID: "t-" + b.BatchID, Writer: storage.OutpostWriter("codec-1", "ep-codec"), Metrics: []storage.MetricSampleWrite{w}}}
	} else {
		w.OwnerID = r.ids["codec-1"]
		w.Source = service + "/feed"
		w.Record = &storage.RecordRef{IdentityKey: storage.IdentityKey{Key: "ucc-room-id", Value: r.recs[service]}}
		b.Fanned = &storage.FannedRows{Writer: storage.FanoutWriter(r.ids[service]), Relationships: []string{r.rels[service]}, Metrics: []storage.MetricSampleWrite{w}}
	}
	if res, err := r.ev.Land(r.ctx, b); err != nil || !res.Landed {
		t.Fatalf("land %s %v: %+v, %v", service, value, res, err)
	}
	r.tick(t)
}

func (r *obsRig) tick(t *testing.T) {
	t.Helper()
	if _, err := r.ev.CalcTick(r.ctx); err != nil {
		t.Fatal(err)
	}
}

// firingSet is the firing's managed_by as service names, sorted; nil when
// there is no firing, so a test tells "no firing" from "an empty set".
func (r *obsRig) firingSet(t *testing.T) (set []string, firing bool) {
	t.Helper()
	return r.firingSetOf(t, r.rule.ID)
}

func (r *obsRig) firingSetOf(t *testing.T, rule string) (set []string, firing bool) {
	t.Helper()
	var ids []string
	err := r.conn.QueryRow(r.ctx, `select upstream_component_ids::text[] from component_event_rule_firing where component_id = $1 and rule_id = $2`, r.ids["codec-1"], rule).Scan(&ids)
	if err == pgx.ErrNoRows {
		return nil, false
	}
	if err != nil {
		t.Fatal(err)
	}
	return r.names(ids), true
}

// alarmSet is the managed_by of codec-1's newest alarm, open or not.
func (r *obsRig) alarmSet(t *testing.T) []string {
	t.Helper()
	var ids []string
	if err := r.conn.QueryRow(r.ctx, `select upstream_component_ids::text[] from alarm where component_id = $1 order by raised_at desc, id desc limit 1`, r.ids["codec-1"]).Scan(&ids); err != nil {
		t.Fatal(err)
	}
	return r.names(ids)
}

func (r *obsRig) names(ids []string) []string {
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

func want(t *testing.T, what string, got []string, firing bool, w ...string) {
	t.Helper()
	if !firing {
		t.Fatalf("%s: no firing", what)
	}
	if !slices.Equal(got, w) {
		t.Fatalf("%s: managed_by = %v, want %v", what, got, w)
	}
}

func TestAFiringNamesTheServiceThatReportedTheValue(t *testing.T) {
	t.Parallel()
	eachPath(t, func(t *testing.T, r *obsRig) {
		r.manage(t, "ucc-a", "rec-a")
		r.send(t, "ucc-a", 35)
		set, ok := r.firingSet(t)
		want(t, "one service fires", set, ok, "ucc-a")
		if got := r.alarmSet(t); !slices.Equal(got, []string{"ucc-a"}) {
			t.Fatalf("the alarm's copy = %v, want [ucc-a]", got)
		}
	})
}

func TestAFiringOnTheComponentsOwnValueHasNoManagingService(t *testing.T) {
	t.Parallel()
	eachPath(t, func(t *testing.T, r *obsRig) {
		r.send(t, "", 35)
		set, ok := r.firingSet(t)
		want(t, "own value fires", set, ok)
	})
}

func TestASecondServiceJoinsAndLeavesAsItsValueChanges(t *testing.T) {
	t.Parallel()
	eachPath(t, func(t *testing.T, r *obsRig) {
		r.manage(t, "ucc-a", "rec-a")
		r.manage(t, "ucc-b", "rec-b")
		r.send(t, "ucc-a", 35)
		set, ok := r.firingSet(t)
		want(t, "a fires", set, ok, "ucc-a")
		r.send(t, "ucc-b", 40)
		set, ok = r.firingSet(t)
		want(t, "b joins", set, ok, "ucc-a", "ucc-b")
		if got := r.alarmSet(t); !slices.Equal(got, []string{"ucc-a", "ucc-b"}) {
			t.Fatalf("the alarm's copy = %v, want both", got)
		}
		// a's value falls back, b still fires: the firing holds and only b is named.
		r.send(t, "ucc-a", 10)
		set, ok = r.firingSet(t)
		want(t, "a leaves by its value", set, ok, "ucc-b")
		if got := r.alarmSet(t); !slices.Equal(got, []string{"ucc-b"}) {
			t.Fatalf("the alarm's copy = %v, want [ucc-b]", got)
		}
		// b clears too: the firing ends and the alarm keeps the last set.
		r.send(t, "ucc-b", 10)
		if _, ok := r.firingSet(t); ok {
			t.Fatal("the firing is still there after every service cleared")
		}
		if got := r.alarmSet(t); !slices.Equal(got, []string{"ucc-b"}) {
			t.Fatalf("the cleared alarm's copy = %v, want [ucc-b], the last set", got)
		}
	})
}

func TestAnOwnValueAndAServiceShareOneFiring(t *testing.T) {
	t.Parallel()
	eachPath(t, func(t *testing.T, r *obsRig) {
		r.manage(t, "ucc-a", "rec-a")
		r.send(t, "", 35)
		set, ok := r.firingSet(t)
		want(t, "own fires", set, ok)
		r.send(t, "ucc-a", 36)
		set, ok = r.firingSet(t)
		want(t, "a joins an own firing", set, ok, "ucc-a")
	})
}

func TestAServiceLeavesWhenItsRelationshipEnds(t *testing.T) {
	t.Parallel()
	eachPath(t, func(t *testing.T, r *obsRig) {
		r.manage(t, "ucc-a", "rec-a")
		r.manage(t, "ucc-b", "rec-b")
		r.send(t, "ucc-a", 35)
		r.send(t, "ucc-b", 40)
		if err := r.gw.EndRelationship(r.ctx, "", r.rels["ucc-a"], allRelScopes()); err != nil {
			t.Fatal(err)
		}
		if err := r.gw.SweepEventRules(r.ctx, time.Now()); err != nil {
			t.Fatal(err)
		}
		set, ok := r.firingSet(t)
		want(t, "a's relationship ended", set, ok, "ucc-b")
		if got := r.alarmSet(t); !slices.Equal(got, []string{"ucc-b"}) {
			t.Fatalf("the alarm's copy = %v, want [ucc-b]", got)
		}
		// The firing and its alarm stay: ending a relationship does not clear.
		if n := openAlarms(t, r.healthFixture, "codec-1"); n != 1 {
			t.Fatalf("%d open alarms after a relationship ended, want the one", n)
		}
	})
}

func TestADeletedServiceLeavesNoDanglingId(t *testing.T) {
	t.Parallel()
	eachPath(t, func(t *testing.T, r *obsRig) {
		r.manage(t, "ucc-a", "rec-a")
		r.manage(t, "ucc-b", "rec-b")
		r.send(t, "ucc-a", 35)
		r.send(t, "ucc-b", 40)
		if _, err := r.conn.Exec(r.ctx, `delete from component where name = 'ucc-a'`); err != nil {
			t.Fatal(err)
		}
		if err := r.gw.SweepEventRules(r.ctx, time.Now()); err != nil {
			t.Fatal(err)
		}
		set, ok := r.firingSet(t)
		want(t, "a deleted", set, ok, "ucc-b")
		alarms, err := r.gw.ListAlarms(r.ctx, "codec-1", storage.AlarmFilter{})
		if err != nil || len(alarms) != 1 {
			t.Fatalf("read the alarm after its managing service was deleted: %v, %v", alarms, err)
		}
	})
}

// A set that does not change writes nothing: a value that still fires, sent
// again, is evaluated and no statement writes a firing or an alarm.
func TestASetThatDoesNotChangeWritesNothing(t *testing.T) {
	t.Parallel()
	eachPath(t, func(t *testing.T, r *obsRig) {
		r.manage(t, "ucc-a", "rec-a")
		r.send(t, "ucc-a", 35)
		tr := &sqlTracer{}
		gw, err := storage.NewPG(r.ctx, r.dsn, storage.WithQueryTracer(tr))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(gw.Close)
		ev, err := gw.Evaluator("production")
		if err != nil {
			t.Fatal(err)
		}
		ctx := storage.WithEvalAccount(r.ctx, &evalStatements{})
		b := storage.IngestBatch{BatchID: "obs-again", Writer: storage.OutpostWriter("", "")}
		b.Fanned = &storage.FannedRows{Writer: storage.FanoutWriter(r.ids["ucc-a"]), Relationships: []string{r.rels["ucc-a"]},
			Metrics: []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: r.ids["codec-1"], Key: "participant-count", Value: 36, Source: "ucc-a/feed", TS: time.Now(),
				Record: &storage.RecordRef{IdentityKey: storage.IdentityKey{Key: "ucc-room-id", Value: "rec-a"}}}}}
		if res, err := ev.Land(ctx, b); err != nil || !res.Landed {
			t.Fatalf("land: %+v, %v", res, err)
		}
		tr.take()
		if _, err := ev.CalcTick(ctx); err != nil {
			t.Fatal(err)
		}
		for _, s := range tr.take() {
			q := strings.Join(strings.Fields(strings.ToLower(s)), " ")
			if (strings.HasPrefix(q, "update") || strings.HasPrefix(q, "insert") || strings.HasPrefix(q, "delete") || strings.HasPrefix(q, "with")) &&
				(strings.Contains(q, "event_rule_firing") || strings.Contains(q, " alarm ")) {
				t.Fatalf("an unchanged set wrote: %s", s)
			}
		}
	})
}

// A rule made while two services already report values over its line opens its
// firing from every service's newest value, not from one sample: the prime
// reads them all.
func TestARuleMadeOverTwoFiringValuesNamesBothServices(t *testing.T) {
	t.Parallel()
	eachPath(t, func(t *testing.T, r *obsRig) {
		r.manage(t, "ucc-a", "rec-a")
		r.manage(t, "ucc-b", "rec-b")
		r.send(t, "ucc-a", 50)
		r.send(t, "ucc-b", 60)
		late, err := r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{FireEventType: "rule-fired", Name: "obs-late",
			SampleKey: "participant-count", Fire: criteria("gt", 45), Clear: ptrCriteria(criteria("le", 45)), Severity: "warning", Message: "Way too many"}, r.all)
		if err != nil {
			t.Fatal(err)
		}
		bindComponents(t, r.gw, "obs-late", "codec-1")
		set, ok := r.firingSetOf(t, late.ID)
		want(t, "the prime names both", set, ok, "ucc-a", "ucc-b")
	})
}
