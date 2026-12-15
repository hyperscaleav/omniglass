// Package perfab compares two runs of the evaluation bench (#3589): the same
// fixed load on two builds, side by side. The comparison is a pure function
// of the parsed bench reports, so it is tested without a bench or a database;
// cmd/perfab builds the refs, runs the bench and calls it.
//
// Noise. Each ref is run Repeats times. For each figure the difference of the
// two refs' means gets a 99% Welch t interval from the repeats' sample
// variances. A difference whose interval excludes zero is "outside noise";
// otherwise it reads as no change. The interval's half-width is also shown,
// as the smallest change this run could detect. With one repeat on either
// side there is no variance, so no interval and no figure is flagged. At 99%,
// about 1 figure in 100 is flagged by chance when nothing changed, so the
// report states that expected count beside the real one. Few repeats give a
// wide interval: a small change needs more of them to be seen. A difference
// under 1% is never flagged, however closely the repeats agree.
package perfab

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/hyperscaleav/omniglass/internal/evalbench"
)

// Run is one ref's bench reports, one per repeat.
type Run struct {
	Ref     string
	Repeats []evalbench.Report
	// Correctness are the ref's correctness runs (the bench on the simulated
	// clock, each candidate's outcomes held to the reference evaluator's),
	// none when it was not run.
	Correctness []evalbench.Report
}

// RefMatch is whether one ref's outcomes matched the reference evaluator.
type RefMatch struct {
	Ref    string `json:"ref"`
	Result string `json:"result"`
	Reason string `json:"reason,omitempty"`
}

// Stat is one figure across a ref's repeats.
type Stat struct {
	N    int     `json:"n"`
	Mean float64 `json:"mean"`
	Min  float64 `json:"min"`
	Max  float64 `json:"max"`
	// Var is the sample variance across the repeats (0 with one).
	Var float64 `json:"var"`
}

// Figure is one number compared at one point.
type Figure struct {
	Group string `json:"group"`
	Name  string `json:"name"`
	Base  Stat   `json:"base"`
	Head  Stat   `json:"head"`
	// Diff is head minus base, by the means; Pct is Diff over base (0 when
	// base is 0).
	Diff float64 `json:"diff"`
	Pct  float64 `json:"pct"`
	// Detectable is the half-width of the 99% Welch interval on Diff: the
	// smallest change this run could tell from no change. NoiseKnown is
	// false unless both refs had two repeats. Outside is true only when
	// the interval is known and excludes zero.
	Detectable float64 `json:"detectable"`
	NoiseKnown bool    `json:"noise_known"`
	Outside    bool    `json:"outside_noise"`
}

// Point is one fixed fleet size.
type Point struct {
	Systems int      `json:"systems"`
	Figures []Figure `json:"figures"`
	// Held says whether the step held at each ref (every repeat), and
	// Unresolved is the most outcomes any repeat left unresolved.
	BaseHeld       bool     `json:"base_held"`
	HeadHeld       bool     `json:"head_held"`
	BaseUnresolved int      `json:"base_unresolved"`
	HeadUnresolved int      `json:"head_unresolved"`
	Notes          []string `json:"notes,omitempty"`
}

// Result is the whole comparison.
type Result struct {
	Base    string `json:"base"`
	Head    string `json:"head"`
	Repeats int    `json:"repeats"`
	// Compared is how many figures had an interval, and ExpectedByChance
	// how many of them 99% intervals flag by chance when nothing changed.
	Compared         int     `json:"compared"`
	ExpectedByChance float64 `json:"expected_by_chance"`
	Points           []Point `json:"points"`
	// ReferenceCheck says what the bench reports about the outcomes matching
	// the reference evaluator.
	ReferenceCheck string `json:"reference_check"`
	// ReferenceMatch is each ref's production evaluator against the
	// reference evaluator, from its correctness run: match, mismatch, or
	// void with its reason.
	ReferenceMatch []RefMatch `json:"reference_match,omitempty"`
}

// OutsideNoise counts the figures whose difference passed their band.
func (r Result) OutsideNoise() int {
	n := 0
	for _, p := range r.Points {
		for _, f := range p.Figures {
			if f.Outside {
				n++
			}
		}
	}
	return n
}

// sample is one named figure read from one step.
type sample struct {
	group, name string
	v           float64
}

// samplesOf reads every figure the comparison covers from one step. The set
// of names depends on the step's content (its queues, phases, kinds), so a
// name missing from one side is simply not compared.
func samplesOf(st evalbench.CapacityStep) []sample {
	var out []sample
	add := func(group, name string, v float64) { out = append(out, sample{group, name, v}) }
	for _, b := range st.Backlogs {
		add("queue depth", b.Queue+" backlog max", b.Max)
		add("queue depth", b.Queue+" backlog end", b.End)
	}
	for _, q := range st.Queues {
		add("queue delay", q.Queue+" delay p99 ms", q.DelayP99Ms)
	}
	lat := func(name string, l evalbench.Latency) {
		add("queue delay", name+" p50 ms", l.P50Ms)
		add("queue delay", name+" p99 ms", l.P99Ms)
	}
	lat("calc tick lag", st.CalcTickLag)
	lat("sweep lag", st.SweepLag)
	lat("ingest start lag", st.IngestStartLag)
	add("busy share", "tick busy share", st.TickBusyShare)
	add("busy share", "sweep busy share", st.SweepBusyShare)
	for _, p := range st.PipelinePhases {
		g := "phase " + p.Phase
		if p.Passes > 0 {
			add(g, p.Phase+" wall ms per pass", p.WallMs/float64(p.Passes))
		}
		add(g, p.Phase+" passes", float64(p.Passes))
		add(g, p.Phase+" statements", float64(p.Statements))
		add(g, p.Phase+" commits", float64(p.Commits))
		add(g, p.Phase+" db_ms", p.DBMs)
		add(g, p.Phase+" commit_ms", p.CommitMs)
	}
	add("process", "evaluator millicores", st.EvaluatorMillicores)
	if st.PostgresMillicores != nil {
		add("process", "postgres millicores", *st.PostgresMillicores)
	}
	// A heap in use is never 0, so 0 is a build that does not record it.
	pos := func(group, name string, v float64) {
		if v > 0 {
			add(group, name, v)
		}
	}
	pos("memory", "bench process heap peak bytes", st.EvaluatorHeapPeakBytes)
	pos("memory", "bench process heap mean bytes", st.EvaluatorHeapMeanBytes)
	opt := func(group, name string, v *float64) {
		if v != nil {
			add(group, name, *v)
		}
	}
	opt("memory", "postgres container memory peak bytes", st.PostgresMemPeakBytes)
	opt("memory", "postgres container memory mean bytes", st.PostgresMemMeanBytes)
	opt("network", "net sent bytes per s", st.NetSentBytesPerS)
	opt("network", "net received bytes per s", st.NetReceivedBytesPerS)
	if p := st.Pool; p != nil {
		add("pool", "pool waited acquires", float64(p.Waited))
		add("pool", "pool wait ms total", p.WaitMs)
		add("pool", "pool mean wait ms", p.MeanWaitMs)
	}
	for _, k := range st.Lateness {
		add("lateness", string(k.Kind)+" lateness p50 ms", k.Lateness.P50Ms)
		add("lateness", string(k.Kind)+" lateness p99 ms", k.Lateness.P99Ms)
		add("lateness", string(k.Kind)+" unresolved", float64(k.Unresolved))
	}
	add("lateness", "unresolved outcomes", float64(st.Unresolved))
	return out
}

// stepsOf indexes a report's steps by fleet size, from its first capacity
// result (the bench is run with one candidate on one replica count).
func stepsOf(r evalbench.Report) map[int]evalbench.CapacityStep {
	m := map[int]evalbench.CapacityStep{}
	if len(r.Capacity) == 0 {
		return m
	}
	for _, st := range r.Capacity[0].Steps {
		if st.Failed == "" {
			m[st.Systems] = st
		}
	}
	return m
}

// smallestChange is the relative size below which a difference is never
// flagged. A few repeats can agree exactly by luck, and then their interval is
// zero wide and one pass fewer of 644 would read as a change.
const smallestChange = 0.01

// outsideNoise is whether a difference passes its interval's half-width and
// is at least smallestChange of the larger mean.
func outsideNoise(diff, halfWidth, base, head float64) bool {
	d := math.Abs(diff)
	return d > halfWidth && d > smallestChange*math.Max(math.Abs(base), math.Abs(head))
}

func statOf(vs []float64) Stat {
	s := Stat{N: len(vs), Min: math.Inf(1), Max: math.Inf(-1)}
	for _, v := range vs {
		s.Mean += v
		s.Min = math.Min(s.Min, v)
		s.Max = math.Max(s.Max, v)
	}
	if len(vs) > 0 {
		s.Mean /= float64(len(vs))
	}
	if len(vs) > 1 {
		for _, v := range vs {
			s.Var += (v - s.Mean) * (v - s.Mean)
		}
		s.Var /= float64(len(vs) - 1)
	}
	return s
}

// side is one ref's figures at one point, in first-seen order.
type side struct {
	order  []sample
	values map[string][]float64
	held   bool
	unres  int
	n      int
	// aborted are the repeats whose step was cut short (left out of every
	// mean), heldN the repeats that held.
	aborted, heldN int
}

func gather(run Run, systems int) side {
	s := side{values: map[string][]float64{}, held: true}
	seen := map[string]bool{}
	for _, rep := range run.Repeats {
		st, ok := stepsOf(rep)[systems]
		if !ok {
			continue
		}
		if st.Aborted != "" {
			s.aborted++
			continue
		}
		s.n++
		if st.Held {
			s.heldN++
		}
		s.held = s.held && st.Held
		s.unres = max(s.unres, st.Unresolved)
		for _, sm := range samplesOf(st) {
			if !seen[sm.name] {
				seen[sm.name] = true
				s.order = append(s.order, sm)
			}
			s.values[sm.name] = append(s.values[sm.name], sm.v)
		}
	}
	return s
}

// Compare lines two runs up point by point. A point either ref did not
// reach (the step failed or the run stopped before it) is listed with a
// note and no figures.
func Compare(base, head Run) (Result, error) {
	if len(base.Repeats) == 0 || len(head.Repeats) == 0 {
		return Result{}, fmt.Errorf("perfab: both refs need at least one bench report (base %d, head %d)", len(base.Repeats), len(head.Repeats))
	}
	res := Result{Base: base.Ref, Head: head.Ref, Repeats: min(len(base.Repeats), len(head.Repeats))}
	sizes := map[int]bool{}
	for _, run := range []Run{base, head} {
		for _, rep := range run.Repeats {
			for n := range stepsOf(rep) {
				sizes[n] = true
			}
		}
	}
	var order []int
	for n := range sizes {
		order = append(order, n)
	}
	sort.Ints(order)
	for _, n := range order {
		b, h := gather(base, n), gather(head, n)
		p := Point{Systems: n, BaseHeld: b.n > 0 && b.held, HeadHeld: h.n > 0 && h.held, BaseUnresolved: b.unres, HeadUnresolved: h.unres}
		if b.n == 0 || h.n == 0 {
			p.Notes = append(p.Notes, fmt.Sprintf("not compared: base has %d and head has %d repeats that ran this point", b.n, h.n))
			res.Points = append(res.Points, p)
			continue
		}
		if b.n != len(base.Repeats) || h.n != len(head.Repeats) {
			p.Notes = append(p.Notes, fmt.Sprintf("some repeats did not reach this point: base %d of %d, head %d of %d", b.n, len(base.Repeats), h.n, len(head.Repeats)))
		}
		for _, sd := range []struct {
			name string
			s    side
		}{{"base", b}, {"head", h}} {
			if sd.s.aborted > 0 {
				p.Notes = append(p.Notes, fmt.Sprintf("%s: %d repeat(s) of this point were cut short and are left out of every figure", sd.name, sd.s.aborted))
			}
			if sd.s.heldN != 0 && sd.s.heldN != sd.s.n {
				p.Notes = append(p.Notes, fmt.Sprintf("%s: the point held in %d of %d repeats, so its figures mix held and not held runs", sd.name, sd.s.heldN, sd.s.n))
			}
		}
		if n := oneSided(b, h); n != "" {
			p.Notes = append(p.Notes, n)
		}
		for _, sm := range b.order {
			hv, ok := h.values[sm.name]
			if !ok {
				continue
			}
			f := Figure{Group: sm.group, Name: sm.name, Base: statOf(b.values[sm.name]), Head: statOf(hv)}
			f.Diff = f.Head.Mean - f.Base.Mean
			if f.Base.Mean != 0 {
				f.Pct = f.Diff / f.Base.Mean * 100
			}
			f.Detectable, f.NoiseKnown = welchHalfWidth(f.Base, f.Head)
			f.Outside = f.NoiseKnown && outsideNoise(f.Diff, f.Detectable, f.Base.Mean, f.Head.Mean)
			if f.NoiseKnown {
				res.Compared++
			}
			p.Figures = append(p.Figures, f)
		}
		res.Points = append(res.Points, p)
	}
	res.ExpectedByChance = float64(res.Compared) * ChanceShare
	res.ReferenceMatch = append(referenceMatches(base), referenceMatches(head)...)
	res.ReferenceCheck = referenceCheck(res.ReferenceMatch)
	return res, nil
}

// oneSided is the note for figures only one ref recorded (an older build
// lacks some readings): they are left out of the table, never read as 0.
// Empty when both refs recorded the same figures.
func oneSided(b, h side) string {
	var only []string
	for _, x := range []struct {
		who      string
		have, no side
	}{{"base", b, h}, {"head", h, b}} {
		var names []string
		for _, sm := range x.have.order {
			if _, ok := x.no.values[sm.name]; !ok {
				names = append(names, sm.name+" ("+sm.group+")")
			}
		}
		if len(names) > 0 {
			only = append(only, "only "+x.who+" records "+strings.Join(names, ", "))
		}
	}
	if len(only) == 0 {
		return ""
	}
	return "figures left out because only one build records them: " + strings.Join(only, "; ")
}

// referenceMatches reads a ref's correctness runs: the production
// evaluator's digest check against the reference's, one a run.
func referenceMatches(run Run) []RefMatch {
	var out []RefMatch
	for _, rep := range run.Correctness {
		for _, c := range rep.Candidates {
			if c.Name == "production" && c.DigestCheck.Result != "" {
				out = append(out, RefMatch{Ref: run.Ref, Result: c.DigestCheck.Result, Reason: c.DigestCheck.Reason})
			}
		}
	}
	return out
}

// referenceCheck says what is known about outcomes matching the reference
// evaluator. A capacity run carries no such comparison (the check lives in
// the correctness run), so with no correctness run the report says that
// instead of inventing a match.
func referenceCheck(m []RefMatch) string {
	if len(m) == 0 {
		return "No correctness run was made, and the capacity results carry no comparison with the reference evaluator, so this report does not claim one. The unresolved-outcome counts are the nearest figure these results hold."
	}
	bad := 0
	for _, r := range m {
		if r.Result != "match" {
			bad++
		}
	}
	if bad == 0 {
		return "every outcome matched the reference evaluator at both refs."
	}
	return "NOT every outcome matched the reference evaluator at both refs; see the table."
}
