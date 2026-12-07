package storage_test

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The order of resolution (#3101, ADR-2895): when a root alarm clears, its
// consequences are judged again by their own rules. One whose condition
// cleared with the root closes naming it and tells nobody (its raise was
// never told); one still failing once its rule's fire sustain has run since
// the root cleared becomes a root of its own and notifies then.

type resolutionRig struct {
	*corrFixture
	conn *pgx.Conn
	root *storage.Alarm
}

// newResolutionRig is the correlation fixture with a rule on reachability
// (fire sustain 10 s, clear at once) firing on both displays behind a down
// switch, each a consequence of the switch's hand-raised outage.
func newResolutionRig(t *testing.T) *resolutionRig {
	t.Helper()
	f := newCorrFixture(t)
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close(f.ctx) })
	r := &resolutionRig{corrFixture: f, conn: conn}
	if _, err := f.gw.CreateEventRule(f.ctx, "", storage.EventRuleSpec{FireEventType: "rule-fired", Name: "probe-lost", SampleKey: "endpoint-reachable",
		Fire: criteria("eq", "down"), FireSustain: 10 * time.Second, Clear: ptrCriteria(criteria("eq", "up")), Severity: "high"}, f.all); err != nil {
		t.Fatal(err)
	}
	bindEverywhere(t, f.gw, "probe-lost")
	r.root = f.raise(t, "switch-1", "high", "unreachable")
	for _, d := range []string{"display-1", "display-2"} {
		r.probe(t, d, "down")
		r.elapse(t, 12*time.Second)
		r.probe(t, d, "down")
		if a := r.ruleAlarm(t, d); a == nil || a.RootAlarmID != r.root.ID {
			t.Fatalf("%s's probe-lost alarm = %+v, want a consequence of the switch", d, a)
		}
	}
	return r
}

func (r *resolutionRig) probe(t *testing.T, comp, v string) {
	t.Helper()
	if err := insertProperties(r.ctx, r.gw, []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: comp,
		Key: "endpoint-reachable", Instance: "tcp", Value: v, TS: time.Now().UTC()}}); err != nil {
		t.Fatal(err)
	}
}

// elapse stands in for server time passing: every pending streak, and the
// switch's clear if it has one, moves back by d.
func (r *resolutionRig) elapse(t *testing.T, d time.Duration) {
	t.Helper()
	if _, err := r.conn.Exec(r.ctx, `update component_event_rule_state set since = since - make_interval(secs => $1)`, d.Seconds()); err != nil {
		t.Fatal(err)
	}
	if _, err := r.conn.Exec(r.ctx, `update alarm set cleared_at = cleared_at - make_interval(secs => $1) where cleared_at is not null`, d.Seconds()); err != nil {
		t.Fatal(err)
	}
}

func (r *resolutionRig) sweep(t *testing.T) {
	t.Helper()
	if err := r.gw.SweepEventRules(r.ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
}

// ruleAlarm is the probe-lost alarm on comp, the newest, open or not.
func (r *resolutionRig) ruleAlarm(t *testing.T, comp string) *storage.Alarm {
	t.Helper()
	as, err := r.gw.ListAlarms(r.ctx, comp, storage.AlarmFilter{IncludeCleared: true})
	if err != nil {
		t.Fatal(err)
	}
	for i := range as {
		if as[i].RaisedByRule != nil && *as[i].RaisedByRule == "probe-lost" {
			return &as[i]
		}
	}
	return nil
}

func (r *resolutionRig) live(t *testing.T, alarmID, transition string) int {
	t.Helper()
	n := 0
	for _, row := range r.rows(t, alarmID) {
		if row.Transition == transition && row.Status != storage.NotificationSuppressed {
			n++
		}
	}
	return n
}

// The root clears: the display that recovers with it closes naming it and
// tells nobody; the one still down past its rule's sustain since the clear
// is promoted, a root of its own, and notifies once.
func TestARootsClearClosesItsRecoveredConsequencesAndPromotesTheRest(t *testing.T) {
	t.Parallel()
	r := newResolutionRig(t)
	if err := r.gw.ClearAlarm(r.ctx, "", "switch-1", r.root.ID); err != nil {
		t.Fatal(err)
	}
	r.probe(t, "display-2", "up")
	recovered := r.ruleAlarm(t, "display-2")
	if recovered.Active() {
		t.Fatalf("display-2 read up after the root cleared and stayed open: %+v", recovered)
	}
	if n := r.live(t, recovered.ID, "cleared") + r.live(t, recovered.ID, "raised"); n != 0 {
		t.Errorf("display-2's recovery told %d rows; a consequence nobody was told of closes quietly", n)
	}

	// Still down, under its sustain since the root cleared: not yet.
	r.probe(t, "display-1", "down")
	r.sweep(t)
	still := r.ruleAlarm(t, "display-1")
	if !still.Consequential() || r.live(t, still.ID, "raised") != 0 {
		t.Fatalf("display-1 under its 10 s sustain since the root cleared = %+v, %d told; want still a consequence", still, r.live(t, still.ID, "raised"))
	}
	r.elapse(t, 11*time.Second)
	r.sweep(t)
	promoted := r.ruleAlarm(t, "display-1")
	if promoted.Consequential() || promoted.PromotedAt == nil || promoted.RootAlarmID != r.root.ID {
		t.Fatalf("display-1 still down past its sustain since the root cleared = %+v, want promoted, its old root kept", promoted)
	}
	if n := r.live(t, promoted.ID, "raised"); n != 1 {
		t.Errorf("the promoted alarm told %d raised rows, want 1", n)
	}
	if n := auditRows(t, r.dsn, "promote", promoted.ID); n != 0 {
		t.Errorf("the platform's promotion wrote %d audit rows, want none (#3357)", n)
	}
	r.sweep(t)
	if n := r.live(t, promoted.ID, "raised"); n != 1 {
		t.Errorf("a second sweep told the promotion again: %d rows", n)
	}
	// A promoted alarm is a root: its clear is told.
	r.probe(t, "display-1", "up")
	if n := r.live(t, promoted.ID, "cleared"); n != 1 {
		t.Errorf("the promoted alarm's clear told %d rows, want 1", n)
	}
}

// A hand-raised consequence, which no rule judges again, is promoted by the
// first sweep after its root clears.
func TestAHandRaisedConsequenceIsPromotedWhenItsRootClears(t *testing.T) {
	t.Parallel()
	r := newResolutionRig(t)
	hand := r.raise(t, "decoder-1", "high", "no-signal")
	if a := r.alarm(t, "decoder-1", hand.ID); !a.Consequential() {
		t.Fatalf("decoder alarm = %+v, want a consequence", a)
	}
	r.sweep(t)
	if a := r.alarm(t, "decoder-1", hand.ID); !a.Consequential() {
		t.Fatalf("decoder alarm promoted while its root is open: %+v", a)
	}
	if err := r.gw.ClearAlarm(r.ctx, "", "switch-1", r.root.ID); err != nil {
		t.Fatal(err)
	}
	r.sweep(t)
	if a := r.alarm(t, "decoder-1", hand.ID); a.Consequential() || a.PromotedAt == nil {
		t.Errorf("decoder alarm after its root cleared = %+v, want promoted", a)
	}
}

// A promotion that waits on a clear holding the alarm's row reads the clear
// once it commits: it promotes nothing and tells nothing, so nobody is paged
// raised for an alarm already closed (#3101).
func TestAPromotionWaitingOnAClearPromotesNothing(t *testing.T) {
	t.Parallel()
	r := newResolutionRig(t)
	hand := r.raise(t, "decoder-1", "high", "no-signal")
	if err := r.gw.ClearAlarm(r.ctx, "", "switch-1", r.root.ID); err != nil {
		t.Fatal(err)
	}
	tx, err := r.conn.Begin(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(r.ctx, `update alarm set cleared_at = now() where id = $1`, hand.ID); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- r.gw.SweepEventRules(r.ctx, time.Now()) }()
	time.Sleep(500 * time.Millisecond)
	if err := tx.Commit(r.ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if a := r.alarm(t, "decoder-1", hand.ID); a.PromotedAt != nil {
		t.Errorf("a cleared consequence was promoted: %+v", a)
	}
	if n := r.live(t, hand.ID, "raised"); n != 0 {
		t.Errorf("a cleared consequence was told raised %d times", n)
	}
}
