package heartbeat

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/clock"
	"github.com/hyperscaleav/omniglass/internal/egress"
)

// The heartbeat's liveness gate (#3268, decision 5 of #3218): a beat says "this
// deployment is alive", so it is sent only after a database write, a bus round
// trip and the shared ticks advancing have all passed. A failing check skips
// the beat; the beat's absence is the signal.

func probe(name string, err error) Probe {
	return Probe{Name: name, Check: func(context.Context) error { return err }}
}

func TestLivenessNamesEveryFailingProbe(t *testing.T) {
	t.Parallel()
	err := Liveness(probe("database write", nil), probe("bus round trip", errors.New("no responders")),
		probe("calc tick", errors.New("last ran 3m ago")))(context.Background())
	if err == nil {
		t.Fatal("two failing probes passed the check")
	}
	for _, want := range []string{"bus round trip", "no responders", "calc tick", "last ran 3m ago"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("failure %q does not name %q", err, want)
		}
	}
	if strings.Contains(err.Error(), "database write") {
		t.Errorf("failure %q names a probe that passed", err)
	}
	if err := Liveness(probe("a", nil), probe("b", nil))(context.Background()); err != nil {
		t.Errorf("passing probes failed the check: %v", err)
	}
}

func TestTickProbeReadsTheLastPass(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	started := now.Add(-time.Hour)
	at := func(last time.Time) error {
		return TickProbe("calc tick", func() time.Time { return last }, started, time.Minute, func() time.Time { return now }).
			Check(context.Background())
	}
	if err := at(now.Add(-5 * time.Second)); err != nil {
		t.Errorf("a pass five seconds ago failed: %v", err)
	}
	if err := at(now.Add(-2 * time.Minute)); err == nil {
		t.Error("a pass two minutes ago passed, want the tick read as stalled")
	}
	if err := at(time.Time{}); err == nil {
		t.Error("a tick that never passed in an hour passed, want it stalled")
	}
	// A tick has had its full window since the process began to make a first pass.
	young := TickProbe("calc tick", func() time.Time { return time.Time{} }, now.Add(-10*time.Second), time.Minute, func() time.Time { return now })
	if err := young.Check(context.Background()); err != nil {
		t.Errorf("a tick with no pass in a process ten seconds old failed: %v", err)
	}
}

func TestStepSkipsTheBeatWhenLivenessFails(t *testing.T) {
	t.Parallel()
	r := newReceiver(t)
	st := storeFor(t, r, 60)
	var fail error = errors.New("bus round trip: no responders")
	s := New(st, egress.Options{}, "omniglass-a", "v1").WithLiveness(func(context.Context) error { return fail })

	// The server that failed its own check gives the beat up, so a healthier
	// server takes the heartbeat's lease and beats instead (#3268).
	if wait := s.Step(context.Background()); wait != clock.Release {
		t.Errorf("a skipped beat returned %v, want clock.Release so a healthier server beats", wait)
	}
	if r.count() != 0 {
		t.Fatalf("a beat went out with a failing liveness check (%d requests)", r.count())
	}
	fail = nil
	s.Step(context.Background())
	if r.count() != 1 {
		t.Fatalf("receiver got %d beats after liveness passed, want 1", r.count())
	}
}

func TestStepWithNoTargetReadsTheSettingsAgainSoon(t *testing.T) {
	t.Parallel()
	st := &fakeStore{}
	s := New(st, egress.Options{}, "omniglass-a", "v1").WithLiveness(func(context.Context) error {
		t.Error("liveness ran with no target named")
		return nil
	})
	if wait := s.Step(context.Background()); wait != idleEvery {
		t.Errorf("no target waits %v, want %v", wait, idleEvery)
	}
}

func TestHeartbeatIsAClockJob(t *testing.T) {
	t.Parallel()
	r := newReceiver(t)
	s := New(storeFor(t, r, 60), egress.Options{}, "omniglass-a", "v1")
	j := s.Job()
	if j.Name != "heartbeat" || j.Every != idleEvery {
		t.Fatalf("job = %q every %v, want heartbeat every %v", j.Name, j.Every, idleEvery)
	}
	if wait := j.Run(context.Background(), clock.Fire{Token: 1}); wait != 60*time.Second || r.count() != 1 {
		t.Errorf("run waited %v and sent %d beats, want the interval and one beat", wait, r.count())
	}
}

func TestEnvelopeLeavesTheReplicaCountOut(t *testing.T) {
	t.Parallel()
	// The replica count needs per-replica presence (#3272); until it exists
	// the payload says nothing about it rather than a guess.
	env := Envelope("id-1", "omniglass-a", "v1", 0)
	for k := range env.Facts {
		if strings.Contains(k, "replica") || strings.Contains(k, "member") {
			t.Errorf("payload carries %q before per-replica presence exists", k)
		}
	}
}

// A sender run on its own, with no clock to hand the beat to, waits the idle
// interval after a failed liveness check instead of retrying at once.
func TestRunDoesNotSpinWhenLivenessFails(t *testing.T) {
	t.Parallel()
	r := newReceiver(t)
	st := storeFor(t, r, 60)
	var checks atomic.Int32
	s := New(st, egress.Options{}, "omniglass-a", "v1").WithLiveness(func(context.Context) error {
		checks.Add(1)
		return errors.New("database write failed")
	})
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	s.Run(ctx)
	if n := checks.Load(); n > 2 {
		t.Fatalf("Run checked liveness %d times in 300ms; a failed check must wait, not spin", n)
	}
}
