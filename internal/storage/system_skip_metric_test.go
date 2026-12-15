package storage_test

import (
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A member's metric crossing a rule's threshold is evaluated, not passed over
// by the skip, though no property moved: a metric sample marks the systems
// whose rules read its key the same way a property sample does, and the
// fingerprint must change with it.
func TestASystemWhoseMemberMetricMovedIsNotSkipped(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	spec := storage.SystemEventRuleSpec{ComponentRead: scope.Set{All: true}, SystemRead: scope.Set{All: true}, Name: "hot-lamp",
		FireCriteria: sp(`slot.projection["light-source-hours"] > 100`), Severity: sp("high")}
	if _, err := createBoundRule(f.ctx, f.gw, "classroom-std", spec); err != nil {
		t.Fatal(err)
	}
	acct := &skipAccount{}
	ctx := storage.WithEvalAccount(f.ctx, acct)
	tick := func() {
		t.Helper()
		if _, err := f.gw.CalcTick(ctx); err != nil {
			t.Fatal(err)
		}
	}
	hours := func(v float64) {
		t.Helper()
		if err := insertMetrics(f.ctx, f.gw, []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: f.projectorN,
			Key: "light-source-hours", Value: v, TS: time.Now()}}); err != nil {
			t.Fatal(err)
		}
	}
	// The first evaluation spends the system's durable marks, which keeps
	// it from being fingerprinted; the second is the one the skip remembers.
	hours(80)
	tick()
	hours(80)
	tick()
	hours(80)
	_, skipped := acct.counts()
	tick()
	if _, got := acct.counts(); got != skipped+1 {
		t.Fatalf("a repeated metric reading skipped %d systems, want 1 (the skip must still work)", got-skipped)
	}
	hours(150)
	_, skipped = acct.counts()
	tick()
	if _, got := acct.counts(); got != skipped {
		t.Errorf("a metric that crossed the threshold was passed over by the skip")
	}
	if n := len(f.open(t)); n != 1 {
		t.Fatalf("%d open alarms after the metric crossed the threshold, want one", n)
	}
}
