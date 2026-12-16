package storage_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest/querycount"
)

// The hot path's cost of standard rules (#3207), pinned: a batch carrying a
// key a loaded standard rule reads costs exactly one statement more than the
// same batch with no rule reading it (the dispatch read), and writes nothing
// for the rules: no due row, no streak, no alarm while nothing changes.
func TestABatchCarryingARuleReadKeyCostsOneRead(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	counter := querycount.New()
	gw, err := storage.NewPG(f.ctx, f.dsn, storage.WithQueryTracer(counter))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	land := func(key, value string) []string {
		t.Helper()
		counter.Reset()
		if err := gw.InsertPropertySamples(f.ctx, storage.PushWriter(), []storage.PropertySampleWrite{{OwnerKind: "component",
			OwnerID: f.projector, Key: key, Value: value, TS: time.Now().UTC()}}); err != nil {
			t.Fatal(err)
		}
		return counter.Statements()
	}
	// No rule reads signal-state yet: the baseline, after a first landing.
	land("signal-state", "present")
	without := land("signal-state", "absent")
	if _, err := createBoundRule(f.ctx, f.gw, "classroom-std", storage.SystemEventRuleSpec{ComponentRead: scope.Set{All: true}, SystemRead: scope.Set{All: true}, Name: "no-picture",
		FireCriteria: sp(noPictureFire), ClearCriteria: sp(noPictureClear), Severity: sp("high")}); err != nil {
		t.Fatal(err)
	}
	// The counting gateway is another process: it learns the rule's keys on
	// its sweep tick.
	if err := gw.SweepStandardRules(f.ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	land("signal-state", "present")
	with := land("signal-state", "absent")
	t.Logf("a changed property batch: %d statements with no standard rule reading its key, %d with one", len(without), len(with))
	if len(with) != len(without)+1 {
		for i, s := range with {
			t.Logf("  %02d %.120s", i, strings.Join(strings.Fields(s), " "))
		}
		t.Fatalf("a batch carrying a rule-read key costs %d statements, want %d (one dispatch read)", len(with), len(without)+1)
	}
	for _, s := range with {
		for _, table := range []string{"system_event_rule_due", "system_event_rule_state", "insert into alarm"} {
			if strings.Contains(s, "insert into "+table) || (table == "insert into alarm" && strings.Contains(s, table)) {
				t.Fatalf("the batch wrote %s on the hot path: %.120s", table, s)
			}
		}
	}
}

// BenchmarkStandardRuleDecide is the evaluation alone: one compiled rule
// deciding one binding, no database.
func BenchmarkStandardRuleDecide(b *testing.B) {
	j := mustNoPictureEvaluator(b)
	bind := noPictureBinding()
	b.ReportAllocs()
	for b.Loop() {
		if _, _, err := j.Decide(bind, nil); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkStandardRuleBurst lands one batch changing a key the rules read on
// every member of M systems (two members each), then evaluates them: the cost
// per system of a burst, the batch and the sweep timed apart.
func BenchmarkStandardRuleBurst(b *testing.B) {
	for _, systems := range []int{1, 10, 50} {
		b.Run(fmt.Sprintf("systems=%d", systems), func(b *testing.B) {
			bf := newRuleBench(b, systems)
			value := []string{"absent", "present"}
			var landNs, sweepNs time.Duration
			i := 0
			for b.Loop() {
				v := value[i%2]
				i++
				var evs []storage.PropertySampleWrite
				ts := time.Now().UTC()
				for _, c := range bf.projectors {
					evs = append(evs, storage.PropertySampleWrite{OwnerKind: "component", OwnerID: c, Key: "signal-state", Value: v, TS: ts})
				}
				t0 := time.Now()
				if err := bf.gw.InsertPropertySamples(bf.ctx, storage.PushWriter(), evs); err != nil {
					b.Fatal(err)
				}
				t1 := time.Now()
				if err := bf.gw.SweepStandardRules(bf.ctx, time.Now()); err != nil {
					b.Fatal(err)
				}
				landNs += t1.Sub(t0)
				sweepNs += time.Since(t1)
			}
			n := time.Duration(i)
			b.ReportMetric(float64(landNs/n)/1e6, "batch-ms")
			b.ReportMetric(float64(sweepNs/n)/1e6/float64(systems), "evaluate-ms/system")
		})
	}
}

func mustNoPictureEvaluator(tb testing.TB) *rules.StandardEvaluator {
	tb.Helper()
	j, err := rules.CompileStandard(rules.StandardEnvSpec{Slots: []string{"projection"},
		Property: func(string) (string, bool) { return "string", true }}, noPictureFire, noPictureClear)
	if err != nil {
		tb.Fatal(err)
	}
	return j
}

func noPictureBinding() map[string]rules.SlotMember {
	return map[string]rules.SlotMember{"projection": {Member: "proj-1", ExpectedInput: "hdmi1",
		Values: map[string]string{"power-state": "on", "video-input": "hdmi1", "signal-state": "absent"}}}
}

type ruleBench struct {
	gw         *storage.PG
	ctx        context.Context
	dsn        string
	projectors []string
}

// newRuleBench is M systems conforming to one standard whose projection
// slot holds two projectors, each on its expected input, the no-picture
// rule loaded.
func newRuleBench(tb testing.TB, systems int) *ruleBench {
	tb.Helper()
	return newRuleBenchHeld(tb, systems, 0)
}

// newRuleBenchHeld is newRuleBench with the rule's fire sustain, the time its
// criteria must hold before it fires (none for 0).
func newRuleBenchHeld(tb testing.TB, systems int, hold time.Duration) *ruleBench {
	tb.Helper()
	return newRuleBenchFull(tb, systems, hold, false)
}

// newRuleBenchFull is newRuleBenchHeld with the rule also reading a variable
// (var["floor"], 0 on the platform) when readsVariable.
func newRuleBenchFull(tb testing.TB, systems int, hold time.Duration, readsVariable bool) *ruleBench {
	tb.Helper()
	ctx := context.Background()
	dsn := storagetest.NewDSN(tb)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(gw.Close)
	if err := seed.Run(ctx, gw); err != nil {
		tb.Fatal(err)
	}
	all := scope.Set{All: true}
	if err := gw.UpsertStandard(ctx, storage.Standard{Name: "bench-std"}); err != nil {
		tb.Fatal(err)
	}
	two := 2
	if _, err := gw.SetSystemSlot(ctx, "", "standard", "bench-std", storage.SystemSlotSpec{Name: "projection", Quorum: new(2), Capacity: &two,
		AcceptedTypes: []string{"projector"}, ExpectedInput: "hdmi1"}); err != nil {
		tb.Fatal(err)
	}
	prod := storagetest.MintProduct(tb, ctx, gw, "projector").Name
	std := "bench-std"
	bf := &ruleBench{gw: gw, ctx: ctx, dsn: dsn}
	var evs []storage.PropertySampleWrite
	ts := time.Now().UTC().Add(-time.Minute)
	for s := range systems {
		sys := fmt.Sprintf("bench-room-%d", s)
		if _, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: sys, StandardID: &std}, all, all, all); err != nil {
			tb.Fatal(err)
		}
		for m := range 2 {
			name := fmt.Sprintf("bench-proj-%d-%d", s, m)
			c, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: name, ProductName: &prod}, all, all, all, all, all)
			if err != nil {
				tb.Fatal(err)
			}
			if err := gw.AssignSlot(ctx, "", sys, "projection", name, all, all, all, all); err != nil {
				tb.Fatal(err)
			}
			bf.projectors = append(bf.projectors, c.ID)
			for _, kv := range [][2]string{{"power-state", "on"}, {"video-input", "hdmi1"}, {"signal-state", "present"}} {
				evs = append(evs, storage.PropertySampleWrite{OwnerKind: "component", OwnerID: c.ID, Key: kv[0], Value: kv[1], TS: ts})
			}
		}
	}
	if err := gw.InsertPropertySamples(ctx, storage.PushWriter(), evs); err != nil {
		tb.Fatal(err)
	}
	fire, clear, sev := noPictureFire, noPictureClear, "high"
	spec := storage.SystemEventRuleSpec{ComponentRead: scope.Set{All: true}, SystemRead: scope.Set{All: true}, Name: "no-picture", FireCriteria: &fire, ClearCriteria: &clear, Severity: &sev, FireSustain: &hold}
	if readsVariable {
		if _, err := gw.CreateVariable(ctx, "", storage.VariableSpec{Name: "floor", ValueType: "float", OwnerKind: "platform", Value: []byte("0"), OwnerRead: all}, all); err != nil {
			tb.Fatal(err)
		}
		fire = "(" + noPictureFire + ") && var[\"floor\"] >= 0"
		spec.VariableRead = all
	}
	if _, err := createBoundRule(ctx, gw, "bench-std", spec); err != nil {
		tb.Fatal(err)
	}
	if err := gw.SweepStandardRules(ctx, time.Now()); err != nil {
		tb.Fatal(err)
	}
	return bf
}

// BenchmarkEvaluateUnchangedSystem is one system evaluated with nothing changed
// since its last evaluation: the reads alone, the steady cost a fingerprint
// cache would save at best beside the evaluation.
func BenchmarkEvaluateUnchangedSystem(b *testing.B) {
	bf := newRuleBench(b, 1)
	var sysID string
	if err := bf.gw.ExportSystemIDByName(bf.ctx, "bench-room-0", &sysID); err != nil {
		b.Fatal(err)
	}
	for b.Loop() {
		if err := bf.gw.ExportEvaluateSystem(bf.ctx, sysID); err != nil {
			b.Fatal(err)
		}
	}
}
