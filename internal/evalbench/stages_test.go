package evalbench

import (
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// tickedInput is a run of n one-second ticks from t0, each with an event
// pass, a calc drain and a system pass; sysAt is each tick's system pass
// offset from its tick's start, 300 ms long.
func tickedInput(t0 time.Time, n int, sysAt func(i int) time.Duration) *stagesInput {
	in := &stagesInput{tick: time.Second}
	ms := time.Millisecond
	for i := range n {
		s := t0.Add(time.Duration(i) * time.Second)
		so := sysAt(i)
		in.ticks = append(in.ticks, tickRec{sched: s, start: s, end: s.Add(so + 300*ms)})
		in.passes[passEvent] = append(in.passes[passEvent], passRec{kind: passEvent, tick: i, start: s, end: s.Add(10 * ms)})
		in.passes[passCalc] = append(in.passes[passCalc], passRec{kind: passCalc, tick: i, start: s.Add(10 * ms), end: s.Add(so)})
		in.passes[passSystem] = append(in.passes[passSystem], passRec{kind: passSystem, tick: i, start: s.Add(so), end: s.Add(so + 300*ms), keep: i%5 == 0})
	}
	for i := 0; i < n; i += 5 {
		s := t0.Add(time.Duration(i) * time.Second)
		in.passes[passSweep] = append(in.passes[passSweep], passRec{kind: passSweep, tick: -1, start: s.Add(500 * ms), end: s.Add(700 * ms)})
	}
	return in
}

// A system event fire with a sustain, evaluated in one tick's system pass:
// a later tick whose system pass starts earlier in its tick than the
// evaluating one did reaches the due time a tick late, and the stages add up
// to the latency either way.
func TestPlaceSystemFireMissesATickOnJitter(t *testing.T) {
	t0 := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	ms := time.Millisecond
	// Tick 1's system pass starts 200 ms in, every other tick's 100 ms in.
	in := tickedInput(t0, 10, func(i int) time.Duration {
		if i == 1 {
			return 200 * ms
		}
		return 100 * ms
	})
	committed := t0.Add(500 * ms)
	// Due at tick 1's pass start plus 2 s: 3.2 s; tick 3's pass starts at
	// 3.1 s, so tick 4's (4.1 s) acts.
	txn := t0.Add(4*time.Second + 100*ms + 5*ms)
	r := reachedRec{kind: storage.EvalSystemEvent, committed: committed, seen: t0.Add(4*time.Second + 450*ms), sustain: 2 * time.Second, wantFiring: true, txn: txn}
	p, ok := place(in, r)
	if !ok {
		t.Fatal("not placed")
	}
	if !p.exact || !p.agree {
		t.Fatalf("exact %v agree %v, want both", p.exact, p.agree)
	}
	if p.eval.tick != 1 || p.act.tick != 4 || p.extraTicks != 1 {
		t.Fatalf("eval tick %d act tick %d extra %d, want 1, 4, 1", p.eval.tick, p.act.tick, p.extraTicks)
	}
	want := map[string]time.Duration{"to_tick": 500 * ms, "before_phase": 200 * ms, "sustain": 2 * time.Second, "mature_wait": 900 * ms,
		"in_pass": 5 * ms, "after_txn": 295 * ms, "seen_lag": 50 * ms}
	var sum time.Duration
	for s, d := range want {
		if p.stages[s] != d {
			t.Errorf("%s %v, want %v", s, p.stages[s], d)
		}
		sum += p.stages[s]
	}
	if sum != r.seen.Sub(r.committed) {
		t.Fatalf("stages add to %v, latency %v", sum, r.seen.Sub(r.committed))
	}
	if p.lateness != r.seen.Sub(r.committed)-r.sustain {
		t.Fatalf("lateness %v", p.lateness)
	}
	cs := conditions(in, p)
	if !contains(cs, "acted a tick after it was due") {
		t.Fatalf("conditions %v, want the late tick named", cs)
	}
}

// A clear (no transaction time stored) of a component event rule with a
// sustain is placed by rule: evaluated in the next tick's event pass, acted
// on by the first sweep after its sustain ran out.
func TestPlaceComponentClearOnTheSweep(t *testing.T) {
	t0 := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	ms := time.Millisecond
	in := tickedInput(t0, 12, func(int) time.Duration { return 100 * ms })
	r := reachedRec{kind: storage.EvalComponentEvent, committed: t0.Add(1200 * ms), seen: t0.Add(5*time.Second + 800*ms), sustain: 3 * time.Second}
	p, ok := place(in, r)
	if !ok {
		t.Fatal("not placed")
	}
	if p.exact || p.eval.kind != passEvent || p.eval.tick != 2 || p.act.kind != passSweep || !p.act.start.Equal(t0.Add(5*time.Second+500*ms)) {
		t.Fatalf("placed %+v", p)
	}
	if got := p.stages["mature_wait"]; got != 500*ms {
		t.Fatalf("mature_wait %v, want 500 ms (evaluated in the tick at 2 s, sustain ran out at 5 s, the sweep after it at 5.5 s)", got)
	}
	rep := stageReport(&stagesInput{passes: in.passes, ticks: in.ticks, tick: time.Second, reached: []reachedRec{r}})
	if len(rep.Kinds) != 1 || rep.Kinds[0].Tail == nil || rep.Kinds[0].Tail.HeldBy["to_tick"] != 1 {
		t.Fatalf("report %+v", rep.Kinds)
	}
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}
