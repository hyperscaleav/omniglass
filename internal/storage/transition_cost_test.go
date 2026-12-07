package storage_test

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A batch's transitions are written set-based (#3351): a tick that fires or
// clears every rule on a batch of owners writes its firings, alarms, alarm
// slots and events in one statement a table, however many transitions it
// holds, and recomputes health once an owner. Raise and clear each were their
// own dozen statements (firing, alarm, correlation, health, notification
// savepoint, event), so the count grew with the transitions.

// transitionWrites is how many statements wrote what a transition writes: a
// firing, an alarm or its slots, an event. Health records and streaks are an
// owner's and a series', not a transition's.
func transitionWrites(stmts []string) int {
	n := 0
	for _, s := range stmts {
		q := strings.Join(strings.Fields(strings.ToLower(s)), " ")
		for _, w := range []string{"insert into alarm ", "insert into alarm_slot", "insert into event ", "event_rule_firing", "update alarm "} {
			if (strings.HasPrefix(q, "insert") || strings.HasPrefix(q, "delete") || strings.HasPrefix(q, "update")) && strings.Contains(q, w) {
				n++
				break
			}
		}
	}
	return n
}

// fixedWrites fails when the statements writing transitions grow with them, or
// when a transition costs more than perTransition statements in all.
func fixedWrites(t *testing.T, what string, few, many []string, nFew, nMany int, perTransition float64) {
	t.Helper()
	wf, wm := transitionWrites(few), transitionWrites(many)
	t.Logf("%s: %d statements for %d transitions (%.1f each, %d writing them), %d for %d (%.1f each, %d writing them)", what,
		len(few), nFew, float64(len(few))/float64(nFew), wf, len(many), nMany, float64(len(many))/float64(nMany), wm)
	if wm != wf || wm > 8 {
		t.Fatalf("%s: %d statements write %d transitions but %d write %d: want a fixed handful a batch", what, wm, nMany, wf, nFew)
	}
	if got := float64(len(many)) / float64(nMany); got > perTransition {
		t.Fatalf("%s: %.1f statements a transition, want at most %.1f", what, got, perTransition)
	}
}

func TestSystemTransitionsAreWrittenOneStatementPerTablePerBatch(t *testing.T) {
	t.Parallel()
	run := func(systems int) (fire, clear []string) {
		r := newSysTickRig(t, systems, 0)
		r.land(t, "absent")
		r.counter.Reset()
		r.tick(t)
		fire = r.counter.Summary()
		if got := r.openAlarms(t); got != systems*2 {
			t.Fatalf("%d alarms open after the fire tick, want %d", got, systems*2)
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
	fixedWrites(t, "system fire", f1, f2, 10, 80, 7)
	fixedWrites(t, "system clear", c1, c2, 10, 80, 7)
}

// sqlTracer records the statements issued on the account of the component
// event rules.
type sqlTracer struct {
	mu   sync.Mutex
	sqls []string
}

func (s *sqlTracer) Evaluated(storage.EvalCost) {}

func (s *sqlTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	if k, ok := storage.EvalKindOf(ctx); ok && k == storage.EvalComponentEvent {
		s.mu.Lock()
		s.sqls = append(s.sqls, d.SQL)
		s.mu.Unlock()
	}
	return ctx
}

func (s *sqlTracer) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func (s *sqlTracer) take() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.sqls
	s.sqls = nil
	return out
}

func TestComponentTransitionsAreWrittenOneStatementPerTablePerBatch(t *testing.T) {
	t.Parallel()
	run := func(n int) (fire, clear []string) {
		f := newHealthFixture(t)
		ctx := context.Background()
		names := make([]string, n)
		for i := range names {
			names[i] = fmt.Sprintf("tc-%02d", i)
			if _, err := f.gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: names[i]}, f.all, f.all, f.all, f.all, f.all); err != nil {
				t.Fatal(err)
			}
		}
		hotRule(t, f, names...)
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
		ctx = storage.WithEvalAccount(ctx, &evalStatements{})
		land := func(id string, value float64) {
			b := storage.IngestBatch{BatchID: "tc-" + id, Writer: storage.OutpostWriter("", "")}
			for _, c := range names {
				b.Groups = append(b.Groups, storage.IngestGroup{TaskID: "t-" + c + id, Writer: storage.OutpostWriter(c, "ep-"+c),
					Metrics: []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: c, Key: "room-temperature", Value: value, Source: "poll", TS: time.Now()}}})
			}
			if res, err := ev.Land(ctx, b); err != nil || !res.Landed {
				t.Fatalf("land: %+v, %v", res, err)
			}
		}
		land("a", 35)
		tr.take()
		if _, err := ev.CalcTick(ctx); err != nil {
			t.Fatal(err)
		}
		fire = tr.take()
		for _, c := range names {
			if got := openAlarms(t, f, c); got != 1 {
				t.Fatalf("%s has %d alarms after the fire tick, want 1", c, got)
			}
		}
		land("b", 20)
		tr.take()
		if _, err := ev.CalcTick(ctx); err != nil {
			t.Fatal(err)
		}
		clear = tr.take()
		for _, c := range names {
			if got := openAlarms(t, f, c); got != 0 {
				t.Fatalf("%s has %d alarms after the clear tick, want 0", c, got)
			}
		}
		return fire, clear
	}
	f1, c1 := run(4)
	f2, c2 := run(24)
	fixedWrites(t, "component fire", f1, f2, 4, 24, 8)
	fixedWrites(t, "component clear", c1, c2, 4, 24, 10)
}
