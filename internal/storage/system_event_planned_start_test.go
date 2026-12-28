package storage_test

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// A system event rule's wait is timed from tick to tick (#3534): it starts at
// the time the tick that saw the failure was due to start, and is over at the
// first tick due at or after it. These run on two stopped clocks, the
// database's and each server's, so how late a pass runs is exact.

// plannedRig is one system whose rule waits hold, on a database whose clock
// the test sets.
type plannedRig struct {
	*ruleBench
	t  *testing.T
	t0 time.Time
}

// plannedServer is a server evaluating the rig's rules: its ticks are due each
// second from phase after t0, and its own clock is off the database's by skew.
type plannedServer struct {
	r     *plannedRig
	gw    *storage.PG
	pl    *storage.Pipeline
	phase time.Duration
	skew  time.Duration
	host  time.Time
}

func newPlannedRig(t *testing.T, hold time.Duration) *plannedRig {
	t.Helper()
	bf := newRuleBenchHeld(t, 1, hold)
	r := &plannedRig{ruleBench: bf, t: t, t0: time.Now().UTC().Truncate(time.Second).Add(time.Minute)}
	storagetest.StopClock(t, bf.dsn, r.t0)
	return r
}

func (r *plannedRig) server(phase, skew time.Duration) *plannedServer {
	r.t.Helper()
	gw, err := storage.NewPG(r.ctx, r.dsn) // opened after the clock was set, so it reads it
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(gw.Close)
	s := &plannedServer{r: r, gw: gw, phase: phase, skew: skew}
	s.pl = storage.NewPipeline(gw, storage.PipelineOptions{Now: func() time.Time { return s.host }})
	return s
}

// tick runs the system pass of the tick due sec seconds after the server's
// first, late after it was due.
func (s *plannedServer) tick(sec int, late time.Duration) {
	s.r.t.Helper()
	at := s.r.t0.Add(s.phase + time.Duration(sec)*time.Second + late)
	storagetest.StopClock(s.r.t, s.r.dsn, at)
	s.host = at.Add(s.skew)
	ctx := storage.WithTickSchedule(s.r.ctx, s.r.t0.Add(s.phase+s.skew), time.Second)
	if err := s.pl.SystemTick(ctx); err != nil {
		s.r.t.Fatal(err)
	}
}

// fail reports every projector dark, landing on s.
func (s *plannedServer) fail() {
	r := s.r
	r.t.Helper()
	var evs []storage.PropertySampleWrite
	for _, c := range r.projectors {
		evs = append(evs, storage.PropertySampleWrite{OwnerKind: "component", OwnerID: c, Key: "signal-state", Value: "absent", TS: time.Now().UTC()})
	}
	if err := s.gw.InsertPropertySamples(r.ctx, storage.PushWriter(), evs); err != nil {
		r.t.Fatal(err)
	}
}

// mark has the next pass evaluate the system, with nothing new reported.
func (r *plannedRig) mark() {
	r.t.Helper()
	c, err := pgx.Connect(r.ctx, r.dsn)
	if err != nil {
		r.t.Fatal(err)
	}
	defer func() { _ = c.Close(context.Background()) }()
	if _, err := c.Exec(r.ctx, `insert into system_event_rule_due (system_id) select distinct system_id from system_event_rule_state`); err != nil {
		r.t.Fatal(err)
	}
}

// fired is how many times the rule has fired, whatever is open now.
func (r *plannedRig) fired() int {
	r.t.Helper()
	c, err := pgx.Connect(r.ctx, r.dsn)
	if err != nil {
		r.t.Fatal(err)
	}
	defer func() { _ = c.Close(context.Background()) }()
	var n int
	if err := c.QueryRow(r.ctx, `select count(*) from alarm where system_event_rule_id is not null`).Scan(&n); err != nil {
		r.t.Fatal(err)
	}
	return n
}

func (r *plannedRig) wantFired(want int, when string) {
	r.t.Helper()
	if got := r.fired(); got != want {
		r.t.Fatalf("the rule has fired %d times %s, want %d", got, when, want)
	}
}

// The tick that sees the failure does the most work, so its pass runs later
// after its tick was due than the pass one wait on. The rule acts on that
// tick, not the one after, never on the tick before, and once.
func TestASystemRuleActsOnTheFirstTickAtOrAfterItsWait(t *testing.T) {
	t.Parallel()
	r := newPlannedRig(t, 5*time.Second)
	s := r.server(0, 0)
	s.tick(0, 5*time.Millisecond)
	s.fail()
	s.tick(1, 180*time.Millisecond)
	for sec := 2; sec <= 5; sec++ {
		s.tick(sec, 900*time.Millisecond)
	}
	r.wantFired(0, "before its wait was over")
	s.tick(6, 5*time.Millisecond)
	r.wantFired(2, "on the first tick at its due time (a projector each)")
	s.tick(7, 5*time.Millisecond)
	s.tick(8, 700*time.Millisecond)
	r.wantFired(2, "after two more ticks")
}

// The host's clock may be wrong by any amount: a tick is planned on the
// database's.
func TestAPlannedStartIsOnTheDatabasesClock(t *testing.T) {
	t.Parallel()
	for name, skew := range map[string]time.Duration{"an hour behind": -time.Hour, "ahead": 90*time.Minute + 370*time.Millisecond} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newPlannedRig(t, 3*time.Second)
			s := r.server(0, skew)
			s.tick(0, 0)
			s.fail()
			s.tick(1, 180*time.Millisecond)
			s.tick(3, 900*time.Millisecond)
			r.wantFired(0, "before its wait was over")
			s.tick(4, 5*time.Millisecond)
			r.wantFired(2, "on the first tick at its due time")
		})
	}
}

// A pass that starts after later ticks were due stands in for the newest of
// them: a wait it starts is counted from that one, not from the tick it
// missed, which would end the wait seconds early.
func TestAWaitStartedByAnOverdueTickIsNotCutShort(t *testing.T) {
	t.Parallel()
	r := newPlannedRig(t, 5*time.Second)
	s := r.server(0, 0)
	s.tick(0, 0)
	s.fail()
	s.tick(1, 3200*time.Millisecond) // runs 4.2 s in: ticks 2 and 3 never ran, 4 is due
	s.tick(6, 5*time.Millisecond)
	s.tick(8, 900*time.Millisecond)
	r.wantFired(0, "before the wait from the tick at 4 s was over")
	s.tick(9, 5*time.Millisecond)
	r.wantFired(2, "on the first tick at its due time")
}

// A tick skipped at the due time does not lose the fire: the next one acts.
func TestATickMissedAtTheDueTimeFiresOnTheNext(t *testing.T) {
	t.Parallel()
	r := newPlannedRig(t, 3*time.Second)
	s := r.server(0, 0)
	s.tick(0, 0)
	s.fail()
	s.tick(1, 100*time.Millisecond)
	s.tick(6, 5*time.Millisecond)
	s.tick(7, 5*time.Millisecond)
	r.wantFired(2, "once the ticks ran again")
}

// Another server takes the system over inside the wait. Its ticks fall at
// another moment of the second and its clock is off: the wait goes on from
// where it began, ends on the new server's first tick at or after it, and the
// first server's next pass does not fire it again.
func TestASystemRuleWaitSurvivesATakeover(t *testing.T) {
	t.Parallel()
	r := newPlannedRig(t, 3*time.Second)
	a := r.server(600*time.Millisecond, 0)
	b := r.server(400*time.Millisecond, 10*time.Minute)
	a.tick(0, 0)
	b.tick(0, 0)
	a.fail()
	a.tick(1, 10*time.Millisecond) // the wait starts at 1.6 s
	b.fail()                       // the same reading again: b evaluates it at once
	b.tick(1, 300*time.Millisecond)
	b.tick(4, 100*time.Millisecond) // due 4.4 s, before the wait ends at 4.6 s
	r.wantFired(0, "before its wait was over")
	b.tick(5, 5*time.Millisecond)
	r.wantFired(2, "on the new server's first tick at or after its due time")
	a.tick(5, 5*time.Millisecond)
	r.wantFired(2, "after the first server's next pass")
}

// A long pass is planned, then waits for a system whose wait another writer
// starts meanwhile, more than a tick after the pass's own planned start. The
// wait keeps its start, so it still ends on time and not early.
func TestAWaitStartedWhileAPassRunsIsNotCutShort(t *testing.T) {
	t.Parallel()
	r := newPlannedRig(t, 3*time.Second)
	s := r.server(0, 0)
	s.tick(0, 0)
	s.fail()
	s.tick(1, 10*time.Millisecond) // a wait, which the write below starts again
	r.mark()
	hold, err := pgx.Connect(r.ctx, r.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = hold.Close(context.Background()) }()
	tx, err := hold.Begin(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(r.ctx, `select pg_advisory_xact_lock(hashtextextended('standard-rules:' || system_id::text, 0))
		from (select distinct system_id from system_event_rule_state) s`); err != nil {
		t.Fatal(err)
	}
	waitFor := lockWaiters(t, r.ctx, r.dsn)
	passed := make(chan struct{})
	go func() { defer close(passed); s.tick(2, 900*time.Millisecond) }() // planned for 2 s
	waitFor(1, "the pass")
	storagetest.StopClock(t, r.dsn, r.t0.Add(3600*time.Millisecond))
	since := r.t0.Add(3500 * time.Millisecond)
	if tag, err := tx.Exec(r.ctx, `update system_event_rule_state set since = $1, due_at = $2`, since, since.Add(3*time.Second)); err != nil || tag.RowsAffected() != 2 {
		t.Fatalf("start the waits again: %v, %d rows, want 2", err, tag.RowsAffected())
	}
	if err := tx.Commit(r.ctx); err != nil {
		t.Fatal(err)
	}
	<-passed
	s.tick(5, 5*time.Millisecond)
	s.tick(6, 5*time.Millisecond)
	r.wantFired(0, "before the wait from 3.5 s was over")
	s.tick(7, 5*time.Millisecond)
	r.wantFired(2, "on the first tick at or after its due time")
}

// The database's clock is set back an hour inside a wait. The wait starts again
// at the new time, and does not go on for the hour too.
func TestAWaitStartsAgainWhenTheDatabasesClockIsSetBack(t *testing.T) {
	t.Parallel()
	r := newPlannedRig(t, 3*time.Second)
	s := r.server(0, 0)
	s.tick(0, 0)
	s.fail()
	s.tick(1, 0)
	r.mark()
	s.tick(-3600, 0)
	r.wantFired(0, "before its wait was over")
	s.tick(-3597, 0)
	r.wantFired(2, "one wait after the clock was set")
}
