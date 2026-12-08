package storage_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A batch that fails is evaluated again one at a time, and that pass moves an
// owner on (clears a firing, writes an output) the way the batch would have.
// What the batch remembered of the owner for the skip is then not what it was
// last evaluated at, so the input coming back to the remembered one must be
// evaluated, not passed over. Each test fails one batch, then flips the input
// and asserts the outcome follows it every time.

// failOnce is a batch hook failing the first batch of stage after arm is set.
type failOnce struct {
	armed  atomic.Bool
	failed atomic.Bool
	stage  string
}

func (f *failOnce) hook(stage string) error {
	if stage == f.stage && f.armed.Load() && f.failed.CompareAndSwap(false, true) {
		return errors.New("injected batch failure")
	}
	return nil
}

func TestTheSeriesSkipForgetsASeriesTheFallbackEvaluated(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()
	if _, err := f.gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "fb-c"}, f.all, f.all, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	hotRule(t, f, "fb-c")
	ev, err := f.gw.Evaluator("production")
	if err != nil {
		t.Fatal(err)
	}
	fail := &failOnce{stage: "series"}
	f.gw.ExportSetBatchHook(fail.hook)
	n := 0
	step := func(value float64, want int) {
		t.Helper()
		n++
		b := storage.IngestBatch{BatchID: fmt.Sprintf("fb-%d", n), Writer: storage.OutpostWriter("", "")}
		b.Groups = append(b.Groups, storage.IngestGroup{TaskID: "t-fb", Writer: storage.OutpostWriter("fb-c", "ep-fb"),
			Metrics: []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: "fb-c", Key: "room-temperature", Value: value, Source: "poll", TS: time.Now()}}})
		if res, err := ev.Land(ctx, b); err != nil || !res.Landed {
			t.Fatalf("land %v: %+v, %v", value, res, err)
		}
		if _, err := ev.CalcTick(ctx); err != nil {
			t.Fatal(err)
		}
		if got := openAlarms(t, f, "fb-c"); got != want {
			t.Fatalf("after %v: %d alarms, want %d (step %d, batch failed: %v)", value, got, want, n, fail.failed.Load())
		}
	}
	step(35, 1)
	step(20, 0)
	step(35, 1)
	fail.armed.Store(true)
	step(20, 0) // this batch fails; the series is evaluated on its own
	if !fail.failed.Load() {
		t.Fatal("the injected failure never hit a series batch")
	}
	step(35, 1)
	step(20, 0)
	step(35, 1)
	step(20, 0)
}

func TestTheSystemTierSkipFollowsTheInputAfterAFallback(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	f.rule(t, "dark", `slot.projection["signal-state"] == "absent"`, `slot.projection["signal-state"] == "present"`)
	pl := storage.NewPipeline(f.gw, storage.PipelineOptions{})
	tick := func() {
		t.Helper()
		if err := pl.SystemTick(f.ctx); err != nil {
			t.Fatal(err)
		}
	}
	set := func(v string, want int) {
		t.Helper()
		f.report(t, f.projectorN, "signal-state", v)
		tick()
		if n := len(f.open(t)); n != want {
			t.Fatalf("open = %d after the signal went %s, want %d", n, v, want)
		}
	}
	set("present", 0)
	set("absent", 1)
	var failed atomic.Bool
	f.gw.ExportSetEvaluationHook(func(string) error {
		if failed.CompareAndSwap(false, true) {
			return errors.New("injected deadlock")
		}
		return nil
	})
	set("present", 0)
	set("absent", 1)
	set("present", 0)
	set("absent", 1)
}

func TestTheCalcSkipForgetsAnOwnerTheFallbackComputed(t *testing.T) {
	t.Parallel()
	r := newEvalRig(t)
	if _, err := r.create(echoSpec("echo", rules.CalcInput{Alias: "t", Key: "room-temperature"})); err != nil {
		t.Fatal(err)
	}
	pl := storage.NewPipeline(r.gw, storage.PipelineOptions{})
	fail := &failOnce{stage: "calc"}
	r.gw.ExportSetBatchHook(fail.hook)
	latest := func() string {
		rows := r.calculated("avg-temp")
		if len(rows) == 0 {
			return ""
		}
		return strings.Fields(rows[len(rows)-1])[0]
	}
	step := func(v float64, want string) {
		t.Helper()
		r.metric("room-temperature", "", v)
		if _, err := pl.CalcTick(r.ctx); err != nil {
			t.Fatal(err)
		}
		if got := latest(); got != want {
			t.Fatalf("after %v: output %q, want %q (batch failed: %v)", v, got, want, fail.failed.Load())
		}
	}
	step(20, "20")
	step(30, "30")
	step(20, "20")
	fail.armed.Store(true)
	step(30, "30") // this batch fails; the mark is served on its own
	if !fail.failed.Load() {
		t.Fatal("the injected failure never hit a calc batch")
	}
	step(20, "20")
	step(30, "30")
	step(20, "20")
}
