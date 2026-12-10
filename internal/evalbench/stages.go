package evalbench

import (
	"cmp"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hyperscaleav/omniglass/internal/capacity"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The outcome stages (#3454): where an awaited outcome's time went, from the
// commit of the batch that carried its change to the read that saw it. The
// bench keeps, in memory, when each pass of the tick's three phases and each
// sweep started and ended (with its evaluations, its database time, and
// whether the system pass did its housekeeping), and for each outcome reached
// when its batch committed, when it was seen and, for a firing or a calc
// value, the start of the transaction that wrote it (the row's since or
// computed_at, now() in that transaction). Nothing is logged per mark and the
// server is not changed: the stages are worked out after the run.
//
// An outcome's time splits into:
//
//   - to_tick: the commit to the start of the tick whose pass took the change
//     (a landing writes its due mark in its own transaction, so the mark is
//     there at the commit; a system's mark is held in memory from it);
//   - before_phase: the tick's start to the start of the phase that evaluates
//     the kind (the system pass runs after the event pass and the calc drain);
//   - sustain: the rule's own hold, not counted late;
//   - mature_wait: the sustain's end to the start of the pass that acted on
//     the matured streak (a later system pass, or the five second sweep);
//   - in_pass: that pass's start to its transaction's start (to the pass's
//     end where the transaction's time is not stored, a clear);
//   - after_txn: the transaction's start to the pass's end;
//   - seen_lag: the pass's end to the read that saw the outcome (negative
//     when another loop's read saw it before the pass ended).
//
// They add up to the outcome's latency.

// passKind is the pass an outcome's time is placed on.
type passKind int

const (
	passEvent passKind = iota
	passCalc
	passSystem
	passSweep
	nPassKinds
)

func (k passKind) String() string {
	return [...]string{storage.PipelineEventPass, storage.PipelineCalcDrain, storage.PipelineSystemPass, capacity.PhaseSweep}[k]
}

// passKindOf is the pass kind of a pipeline phase's name, and false for a
// name that is none.
func passKindOf(name string) (passKind, bool) {
	for k := range nPassKinds {
		if k.String() == name {
			return k, true
		}
	}
	return 0, false
}

// passRec is one pass of one phase.
type passRec struct {
	kind       passKind
	tick       int // the tick it ran in, -1 for a sweep
	start, end time.Time
	evals      int64
	skips      int64
	dbNanos    int64
	// keep is whether a system pass did its housekeeping (reloaded the keys
	// and reconciled the marks a lost write left).
	keep bool
}

// tickRec is one tick of the calc loop: when its ticker fired, when it
// started and ended, the backstop's reads in it and how long the read of
// the outcomes after it took.
type tickRec struct {
	sched, start, end time.Time
	fallbacks         int64
	observe           time.Duration
}

// reachedRec is one outcome reached.
type reachedRec struct {
	kind       storage.EvalKind
	committed  time.Time
	seen       time.Time
	sustain    time.Duration
	wantFiring bool
	// txn is the start of the transaction that wrote it, zero where none
	// is stored (a clear).
	txn   time.Time
	burst bool
}

// timeline is one replica's passes, under mu.
type timeline struct {
	mu     sync.Mutex
	passes [nPassKinds][]passRec
	ticks  []tickRec
	// keep is set when the system pass under way runs its housekeeping.
	keep atomic.Bool
	// observe is how long the reads of the outcomes took, by the loop
	// phase that ran them.
	observe [nPhases][]time.Duration
}

// beginTick opens a tick fired at sched; it returns the tick's index.
func (t *timeline) beginTick(sched, start time.Time) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.ticks = append(t.ticks, tickRec{sched: sched, start: start})
	return len(t.ticks) - 1
}

// endTick closes tick i.
func (t *timeline) endTick(i int, end time.Time, fallbacks int64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.ticks[i].end, t.ticks[i].fallbacks = end, fallbacks
}

// observed records a read of the outcomes on loop phase p, and on tick i
// (-1 for none).
func (t *timeline) observed(p Phase, i int, d time.Duration) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.observe[p] = append(t.observe[p], d)
	if i >= 0 && i < len(t.ticks) {
		t.ticks[i].observe = d
	}
}

// pass records one pass, in the tick under way for a tick phase.
func (t *timeline) pass(r passRec) {
	t.mu.Lock()
	defer t.mu.Unlock()
	r.tick = -1
	if r.kind != passSweep && len(t.ticks) > 0 {
		r.tick = len(t.ticks) - 1
	}
	if r.kind == passSystem {
		r.keep = t.keep.Swap(false)
	}
	t.passes[r.kind] = append(t.passes[r.kind], r)
}

// StageNames are the stages an outcome's time splits into, in order.
var StageNames = []string{"to_tick", "before_phase", "sustain", "mature_wait", "in_pass", "after_txn", "seen_lag"}

// OutcomeStages are one kind's outcomes split into stages.
type OutcomeStages struct {
	Kind storage.EvalKind `json:"kind"`
	// Want is what the outcome was: a fire, a clear or a value.
	Want string `json:"want"`
	// N is the outcomes placed; Exact those whose acting pass was found by
	// their transaction's time, and Agree those of them the rule-based
	// placement (the one a clear gets) put on the same pass.
	N        int     `json:"n"`
	Exact    int     `json:"exact"`
	Agree    int     `json:"agree"`
	Lateness Latency `json:"lateness"`
	// Stages are each stage's distribution, by StageNames.
	Stages map[string]Latency `json:"stages"`
	Tail   *StageTail         `json:"tail,omitempty"`
}

// StageTail is the slowest one percent of a kind's outcomes by lateness: the
// stage that held each the longest, and how often each condition was true
// of them against how often of all the kind's outcomes.
type StageTail struct {
	N           int                  `json:"n"`
	FromMs      float64              `json:"lateness_from_ms"`
	HeldBy      map[string]int       `json:"held_by"`
	HeldByMeans map[string]float64   `json:"held_by_mean_ms"`
	Conditions  map[string]TailShare `json:"conditions"`
	Slowest     []string             `json:"slowest"`
}

// TailShare is how many of the tail, and of all, a condition was true of.
type TailShare struct {
	Tail int `json:"tail"`
	All  int `json:"all"`
}

// StageReport is a run's outcomes split into stages, with what the passes
// were doing: each pass kind's durations, the system passes with and without
// housekeeping, and the reads of the outcomes by loop phase.
type StageReport struct {
	Kinds  []OutcomeStages    `json:"kinds"`
	Passes map[string]Latency `json:"passes"`
	// PassEvaluations is the mean evaluations and skips a pass, by the
	// names Passes uses.
	PassEvaluations map[string]float64 `json:"pass_evaluations"`
	// TickStartLate is how far after its ticker's tick each tick started.
	TickStartLate Latency `json:"tick_start_late"`
	// Observe is how long a read of the awaited outcomes took, by the loop
	// phase that ran it: bench work, not the server's.
	Observe map[string]Latency `json:"observe"`
	// Unplaced is the outcomes no pass could be found for.
	Unplaced int `json:"unplaced"`
}

// stagesInput is what the stages are worked out from.
type stagesInput struct {
	passes             [nPassKinds][]passRec
	ticks              []tickRec
	observe            [nPhases][]time.Duration
	reached            []reachedRec
	tick, sweep        time.Duration
	burstFrom, burstTo time.Time
	// waiters is the sessions waiting on a lock at t, from the run's probes;
	// nil without them.
	waiters func(t time.Time) float64
}

// evalPass is the pass kind that first evaluates a kind's changed sample. A
// component event rule's is the tick's event pass: the bench's production
// candidate wakes the evaluator but, unlike the server, does not run the
// event pass on the landing's kick, so the wake waits for the next tick.
func evalPass(k storage.EvalKind) passKind {
	switch k {
	case storage.EvalComponentEvent:
		return passEvent
	case storage.EvalSystemEvent:
		return passSystem
	}
	return passCalc
}

// actingPasses are the pass kinds that can write a kind's outcome once its
// sustain runs out: a component event rule's streak on the sweep (or a later
// sample's evaluation, which is not placed), the rest on the pass that
// evaluates them.
func actingPasses(k storage.EvalKind) []passKind {
	if k == storage.EvalComponentEvent {
		return []passKind{passEvent, passSweep}
	}
	return []passKind{evalPass(k)}
}

// firstFrom is the index of the first pass in ps starting at or after t, or
// len(ps).
func firstFrom(ps []passRec, t time.Time) int {
	return sort.Search(len(ps), func(i int) bool { return !ps[i].start.Before(t) })
}

// containing is the index of the pass in ps whose span holds t, or -1.
func containing(ps []passRec, t time.Time) int {
	i := sort.Search(len(ps), func(i int) bool { return ps[i].start.After(t) }) - 1
	if i >= 0 && !t.After(ps[i].end) {
		return i
	}
	return -1
}

// placed is one outcome with the passes it was placed on and its stages.
type placed struct {
	r          reachedRec
	eval, act  passRec
	exact      bool
	agree      bool
	stages     map[string]time.Duration
	lateness   time.Duration
	extraTicks int
}

// place finds the pass that evaluated r's change and the pass that acted on
// it, and splits its latency into stages; false when no pass fits.
func place(in *stagesInput, r reachedRec) (placed, bool) {
	ek := evalPass(r.kind)
	eps := in.passes[ek]
	ei := firstFrom(eps, r.committed)
	// The rule-based placement: the first evaluating pass after the
	// commit, and with a sustain the first acting pass after it ran out.
	var act passRec
	ruleAct := func(eval passRec) (passRec, bool) {
		if r.sustain <= 0 {
			return eval, true
		}
		ak := ek
		if r.kind == storage.EvalComponentEvent {
			ak = passSweep
		}
		ps := in.passes[ak]
		i := firstFrom(ps, eval.start.Add(r.sustain))
		if i >= len(ps) {
			return passRec{}, false
		}
		return ps[i], true
	}
	var eval passRec
	haveEval := ei < len(eps)
	if haveEval {
		eval = eps[ei]
	}
	ruled, ruledOK := passRec{}, false
	if haveEval {
		ruled, ruledOK = ruleAct(eval)
	}
	exact := false
	if !r.txn.IsZero() {
		for _, ak := range actingPasses(r.kind) {
			if i := containing(in.passes[ak], r.txn); i >= 0 {
				act, exact = in.passes[ak][i], true
				break
			}
		}
	}
	if exact && r.sustain <= 0 && act.kind == ek {
		// Evaluated and acted on in one pass: the one its transaction ran in,
		// whichever the rule-based placement found.
		eval, haveEval = act, true
		ruled, ruledOK = act, true
	}
	if !haveEval {
		return placed{}, false
	}
	if !exact {
		if !ruledOK {
			return placed{}, false
		}
		act = ruled
	}
	p := placed{r: r, eval: eval, act: act, exact: exact, agree: exact && ruledOK && ruled.start.Equal(act.start) && ruled.kind == act.kind}
	st := map[string]time.Duration{}
	tickStart := eval.start
	if eval.tick >= 0 && eval.tick < len(in.ticks) {
		tickStart = in.ticks[eval.tick].start
	}
	st["to_tick"] = tickStart.Sub(r.committed)
	st["before_phase"] = eval.start.Sub(tickStart)
	st["sustain"] = r.sustain
	if !act.start.Equal(eval.start) || act.kind != eval.kind {
		st["mature_wait"] = act.start.Sub(eval.start.Add(r.sustain))
	}
	if exact {
		st["in_pass"] = r.txn.Sub(act.start)
		st["after_txn"] = act.end.Sub(r.txn)
	} else {
		st["in_pass"] = act.end.Sub(act.start)
	}
	st["seen_lag"] = r.seen.Sub(act.end)
	p.stages = st
	p.lateness = r.seen.Sub(r.committed) - r.sustain
	if act.tick >= 0 && eval.tick >= 0 && in.tick > 0 {
		p.extraTicks = act.tick - eval.tick - int(r.sustain/in.tick)
	}
	return p, true
}

// conditions are what was true of a placed outcome's passes, by name.
func conditions(in *stagesInput, p placed) []string {
	var out []string
	tickOf := func(i int) (tickRec, bool) {
		if i >= 0 && i < len(in.ticks) {
			return in.ticks[i], true
		}
		return tickRec{}, false
	}
	if t, ok := tickOf(p.eval.tick); ok {
		if t.start.Sub(t.sched) > in.tick/10 {
			out = append(out, "eval tick started late")
		}
		if prev, ok := tickOf(p.eval.tick - 1); ok && prev.end.Sub(prev.start) > in.tick {
			out = append(out, "tick before eval overran")
		}
		if t.fallbacks > 0 {
			out = append(out, "eval tick read the backstop")
		}
		if t.observe > in.tick/4 {
			out = append(out, "read after eval tick slow")
		}
	}
	if k := in.passes[passSystem]; p.eval.tick >= 0 {
		for _, sp := range k[max(0, firstFrom(k, p.eval.start.Add(-2*in.tick))):] {
			if sp.tick == p.eval.tick && sp.keep {
				out = append(out, "eval tick housekept")
			}
			if sp.tick > p.eval.tick {
				break
			}
		}
	}
	if p.act.kind == passSystem && p.act.keep {
		out = append(out, "acting pass housekept")
	}
	if p.act.end.Sub(p.act.start) > in.tick {
		out = append(out, "acting pass over a tick")
	}
	if p.extraTicks > 0 {
		out = append(out, "acted a tick after it was due")
	}
	if p.act.kind == passSweep && in.sweep > 0 && p.stages["mature_wait"] > in.sweep*4/5 {
		out = append(out, "waited most of a sweep to mature")
	}
	if t, ok := tickOf(p.act.tick); ok && p.act.tick != p.eval.tick && t.start.Sub(t.sched) > in.tick/10 {
		out = append(out, "acting tick started late")
	}
	if !in.burstFrom.IsZero() && !p.act.start.Before(in.burstFrom) && p.act.start.Before(in.burstTo) {
		out = append(out, "acting pass in the burst")
	}
	if in.waiters != nil && in.waiters(p.act.start) > 0 {
		out = append(out, "lock waiters at acting pass")
	}
	if p.stages["seen_lag"] > in.tick/4 {
		out = append(out, "seen over a quarter tick after")
	}
	return out
}

// stageReport works the stages out.
func stageReport(in *stagesInput) *StageReport {
	rep := &StageReport{Passes: map[string]Latency{}, Observe: map[string]Latency{}, PassEvaluations: map[string]float64{}}
	type group struct {
		kind storage.EvalKind
		want string
	}
	by := map[group][]placed{}
	for _, r := range in.reached {
		if r.burst {
			continue // a burst's outcomes are timed by its drain
		}
		p, ok := place(in, r)
		if !ok {
			rep.Unplaced++
			continue
		}
		g := group{r.kind, wantOf(r)}
		by[g] = append(by[g], p)
	}
	for _, g := range [...]group{{storage.EvalComponentEvent, "fire"}, {storage.EvalComponentEvent, "clear"}, {storage.EvalSystemEvent, "fire"},
		{storage.EvalSystemEvent, "clear"}, {storage.EvalComponentCalc, "value"}, {storage.EvalSystemCalc, "value"}} {
		k, ps := g.kind, by[g]
		if len(ps) == 0 {
			continue
		}
		os := OutcomeStages{Kind: k, Want: g.want, N: len(ps), Stages: map[string]Latency{}}
		late := make([]time.Duration, len(ps))
		for i, p := range ps {
			late[i] = p.lateness
			if p.exact {
				os.Exact++
				if p.agree {
					os.Agree++
				}
			}
		}
		os.Lateness = Summarize(late)
		for _, s := range StageNames {
			var v []time.Duration
			for _, p := range ps {
				// The sustain's stages are read over the outcomes that hold one.
				if (s == "sustain" || s == "mature_wait") && p.r.sustain <= 0 {
					continue
				}
				v = append(v, p.stages[s])
			}
			os.Stages[s] = Summarize(v)
		}
		os.Tail = tailOf(in, ps)
		rep.Kinds = append(rep.Kinds, os)
	}
	for k := range nPassKinds {
		var d []time.Duration
		var keep, plain []time.Duration
		var n, nKeep [2]int64
		for _, p := range in.passes[k] {
			took := p.end.Sub(p.start)
			d = append(d, took)
			n[0], n[1] = n[0]+1, n[1]+p.evals+p.skips
			if k == passSystem {
				if p.keep {
					keep = append(keep, took)
					nKeep[0], nKeep[1] = nKeep[0]+1, nKeep[1]+p.evals+p.skips
				} else {
					plain = append(plain, took)
				}
			}
		}
		if n[0] > 0 {
			rep.PassEvaluations[k.String()] = round2(float64(n[1]) / float64(n[0]))
		}
		if nKeep[0] > 0 {
			rep.PassEvaluations[k.String()+"_housekeeping"] = round2(float64(nKeep[1]) / float64(nKeep[0]))
			if m := n[0] - nKeep[0]; m > 0 {
				rep.PassEvaluations[k.String()+"_plain"] = round2(float64(n[1]-nKeep[1]) / float64(m))
			}
		}
		if len(d) > 0 {
			rep.Passes[k.String()] = Summarize(d)
		}
		if k == passSystem && len(d) > 0 {
			rep.Passes[k.String()+"_housekeeping"] = Summarize(keep)
			rep.Passes[k.String()+"_plain"] = Summarize(plain)
		}
	}
	var ticks, late []time.Duration
	for _, t := range in.ticks {
		if !t.end.IsZero() {
			ticks = append(ticks, t.end.Sub(t.start))
		}
		late = append(late, max(0, t.start.Sub(t.sched)))
	}
	rep.Passes["tick"] = Summarize(ticks)
	rep.TickStartLate = Summarize(late)
	for p := range nPhases {
		if len(in.observe[p]) > 0 {
			rep.Observe[p.String()] = Summarize(in.observe[p])
		}
	}
	return rep
}

// tailOf is the slowest one percent of ps by lateness (at least one).
func tailOf(in *stagesInput, ps []placed) *StageTail {
	ps = slices.Clone(ps)
	slices.SortFunc(ps, func(a, b placed) int { return cmp.Compare(b.lateness, a.lateness) })
	n := max(1, len(ps)/100)
	t := &StageTail{N: n, FromMs: millis(ps[n-1].lateness), HeldBy: map[string]int{}, HeldByMeans: map[string]float64{}, Conditions: map[string]TailShare{}}
	sums := map[string]time.Duration{}
	for i, p := range ps {
		cs := conditions(in, p)
		for _, c := range cs {
			s := t.Conditions[c]
			s.All++
			if i < n {
				s.Tail++
			}
			t.Conditions[c] = s
		}
		if i >= n {
			continue
		}
		held, longest := "", time.Duration(-1<<62)
		for _, s := range StageNames {
			if s == "sustain" {
				continue
			}
			if p.stages[s] > longest {
				held, longest = s, p.stages[s]
			}
		}
		t.HeldBy[held]++
		sums[held] += longest
		if i < 10 {
			t.Slowest = append(t.Slowest, describe(in, p, cs))
		}
	}
	for s, d := range sums {
		t.HeldByMeans[s] = millis(d / time.Duration(t.HeldBy[s]))
	}
	return t
}

// describe is one placed outcome in a line.
func describe(in *stagesInput, p placed, cs []string) string {
	var b strings.Builder
	want := wantOf(p.r)
	fmt.Fprintf(&b, "%s %s late %.0f ms:", p.r.kind, want, millis(p.lateness))
	for _, s := range StageNames {
		if d, ok := p.stages[s]; ok {
			fmt.Fprintf(&b, " %s %.0f", s, millis(d))
		}
	}
	passOf := func(name string, r passRec) {
		fmt.Fprintf(&b, "; %s %s took %.0f ms (db %.0f ms), %d evaluations, %d skips", name, r.kind, millis(r.end.Sub(r.start)), millis(time.Duration(r.dbNanos)), r.evals, r.skips)
		if r.keep {
			b.WriteString(", housekeeping")
		}
		if r.tick >= 0 && r.tick < len(in.ticks) {
			t := in.ticks[r.tick]
			fmt.Fprintf(&b, ", its tick took %.0f ms, started %.0f ms after its ticker", millis(t.end.Sub(t.start)), millis(t.start.Sub(t.sched)))
		}
	}
	passOf("evaluated in", p.eval)
	if !p.act.start.Equal(p.eval.start) || p.act.kind != p.eval.kind {
		passOf("acted in", p.act)
	}
	if !p.exact {
		b.WriteString(" (placed by rule)")
	}
	if len(cs) > 0 {
		fmt.Fprintf(&b, " [%s]", strings.Join(cs, "; "))
	}
	return b.String()
}

// String is the report in lines, for the run's log.
func (r *StageReport) String() string {
	var b strings.Builder
	for _, k := range r.Kinds {
		fmt.Fprintf(&b, "  stages %-16s %-5s n %5d (exact %d, rule agrees %d)  lateness p50 %6.0f p99 %6.0f max %6.0f ms\n",
			k.Kind, k.Want, k.N, k.Exact, k.Agree, k.Lateness.P50Ms, k.Lateness.P99Ms, k.Lateness.MaxMs)
		for _, s := range StageNames {
			l := k.Stages[s]
			fmt.Fprintf(&b, "    %-12s p50 %7.0f p99 %7.0f max %7.0f ms\n", s, l.P50Ms, l.P99Ms, l.MaxMs)
		}
		if t := k.Tail; t != nil {
			fmt.Fprintf(&b, "    slowest %d (lateness from %.0f ms), held longest by:", t.N, t.FromMs)
			for _, s := range StageNames {
				if n := t.HeldBy[s]; n > 0 {
					fmt.Fprintf(&b, " %s %d (mean %.0f ms)", s, n, t.HeldByMeans[s])
				}
			}
			b.WriteString("\n")
			names := make([]string, 0, len(t.Conditions))
			for c := range t.Conditions {
				names = append(names, c)
			}
			slices.Sort(names)
			for _, c := range names {
				s := t.Conditions[c]
				fmt.Fprintf(&b, "      %-34s tail %4d of %4d (%3.0f%%)  all %6d of %6d (%3.0f%%)\n", c, s.Tail, t.N, 100*float64(s.Tail)/float64(t.N), s.All, k.N, 100*float64(s.All)/float64(k.N))
			}
			for _, line := range t.Slowest {
				fmt.Fprintf(&b, "      %s\n", line)
			}
		}
	}
	names := make([]string, 0, len(r.Passes))
	for n := range r.Passes {
		names = append(names, n)
	}
	slices.Sort(names)
	for _, n := range names {
		l := r.Passes[n]
		fmt.Fprintf(&b, "  pass %-26s n %5d p50 %7.0f p99 %7.0f max %7.0f ms, %.1f evaluations and skips a pass\n", n, l.N, l.P50Ms, l.P99Ms, l.MaxMs, r.PassEvaluations[n])
	}
	fmt.Fprintf(&b, "  tick start after its ticker p50 %.0f p99 %.0f max %.0f ms\n", r.TickStartLate.P50Ms, r.TickStartLate.P99Ms, r.TickStartLate.MaxMs)
	for n, l := range r.Observe {
		fmt.Fprintf(&b, "  outcome read on %-10s n %6d p50 %6.1f p99 %6.1f max %6.1f ms\n", n, l.N, l.P50Ms, l.P99Ms, l.MaxMs)
	}
	if r.Unplaced > 0 {
		fmt.Fprintf(&b, "  %d outcomes placed on no pass\n", r.Unplaced)
	}
	return b.String()
}

// stages works out the run's outcome stages from replica 0's timeline; nil
// for a candidate whose tick reports no phases (the reference's).
func (l *loop) stages(c *Candidate) *StageReport {
	tl := l.reps[0].led.tl
	tl.mu.Lock()
	none := len(tl.passes[passSystem]) == 0 && len(tl.passes[passEvent]) == 0
	tl.mu.Unlock()
	if none {
		return nil
	}
	l.out.mu.Lock()
	reached := slices.Clone(l.out.log)
	l.out.mu.Unlock()
	tl.mu.Lock()
	in := &stagesInput{passes: tl.passes, ticks: slices.Clone(tl.ticks), observe: tl.observe, reached: reached,
		tick: time.Duration(l.cfg.CalcEvery) * time.Second, sweep: time.Duration(l.cfg.SweepEvery) * time.Second}
	tl.mu.Unlock()
	if from, to := burstSpan(l.cfg.Stream, c.Burst, c.SweepBurst); to > from {
		in.burstFrom, in.burstTo = l.start.Add(time.Duration(from*float64(time.Second))), l.start.Add(time.Duration(to*float64(time.Second)))
	}
	if len(l.probes) > 0 {
		probes := slices.Clone(l.probes)
		in.waiters = func(t time.Time) float64 {
			at := t.Sub(l.start).Seconds()
			i := sort.Search(len(probes), func(i int) bool { return probes[i].at >= at })
			if i >= len(probes) {
				return 0
			}
			return probes[i].backlogs[QueueDatabase]
		}
	}
	return stageReport(in)
}

// wantOf is what r was: a fire, a clear or a calc value.
func wantOf(r reachedRec) string {
	switch {
	case r.kind != storage.EvalComponentEvent && r.kind != storage.EvalSystemEvent:
		return "value"
	case r.wantFiring:
		return "fire"
	}
	return "clear"
}
