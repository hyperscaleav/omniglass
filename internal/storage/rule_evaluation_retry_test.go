package storage_test

import (
	"context"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// An evaluation that fails (a deadlock, a recompute fault) is retried, not
// dropped (#3341): the sample lands, nothing further changes the series, its
// due mark stays, and the next pass over the marks still fires, then still
// clears, the rule.
func TestFailedEvaluationIsRetriedBySweep(t *testing.T) {
	t.Parallel()
	r := newStreakRig(t, "retry-3341", 0)
	const inst = "fault-3341"
	now := time.Now().UTC().Add(-time.Minute)

	release := storage.ExportFailEvaluation(inst)
	defer release()
	r.observe(t, inst, "down", now)
	if failed, lost := r.f.gw.RuleEvaluationFailures(); failed != 1 || lost != 0 {
		t.Fatalf("a failed evaluation counts once with its mark kept: failed %d, lost marks %d", failed, lost)
	}
	if n := r.open(t); n != 0 {
		t.Fatalf("setup: the evaluation was meant to fail, yet %d alarms are open", n)
	}
	if n := samplesOf(t, r.f, inst); n != 1 {
		t.Fatalf("the sample must land when its evaluation fails: %d rows", n)
	}
	release()
	retry(t, r)
	if n := r.open(t); n != 1 {
		t.Fatalf("the failed down evaluation was never retried: %d alarms open after the sweep, want 1", n)
	}

	release = storage.ExportFailEvaluation(inst)
	defer release()
	r.observe(t, inst, "up", now.Add(time.Second))
	if n := r.open(t); n != 1 {
		t.Fatalf("setup: the clear evaluation was meant to fail, yet %d alarms are open", n)
	}
	if n := samplesOf(t, r.f, inst); n != 2 {
		t.Fatalf("the clearing sample must land when its evaluation fails: %d rows", n)
	}
	release()
	retry(t, r)
	if n := r.open(t); n != 0 {
		t.Fatalf("the failed up evaluation was never retried: %d alarms open after the sweep, want 0", n)
	}
}

// retry is the backstop's pass: the marks a failed evaluation left are read
// once they are older than a tick.
func retry(t *testing.T, r *streakRig) {
	t.Helper()
	time.Sleep(1100 * time.Millisecond)
	if err := r.f.gw.EventTick(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func samplesOf(t *testing.T, f *healthFixture, instance string) int {
	t.Helper()
	var n int
	if err := f.conn.QueryRow(context.Background(), `select count(*) from property p join property_type t on t.id = p.property_type_id
		where t.name = 'endpoint-reachable' and p.instance = $1`, instance).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}
