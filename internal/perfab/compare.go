// Package perfab compares two runs of the evaluation bench (#3589): the same
// fixed load on two builds, side by side. The comparison is a pure function
// of the parsed bench reports, so it is tested without a bench or a database;
// cmd/perfab builds the refs, runs the bench and calls it.
//
// Noise. Each ref is run Repeats times. The spread of a figure across one
// ref's repeats (largest minus smallest) is that ref's run-to-run noise, and
// the band beside a difference is the larger of the two refs' spreads. A
// difference larger than its band is "outside noise"; a smaller one reads as
// no change. With one repeat there is no spread, so no band is known and no
// figure is called outside noise: the report says so. Two repeats is a coarse
// band, not a confidence interval; raise Repeats for a tighter read.
package perfab

import (
	"fmt"
	"math"
	"sort"

	"github.com/hyperscaleav/omniglass/internal/evalbench"
)

// Run is one ref's bench reports, one per repeat.
type Run struct {
	Ref     string
	Repeats []evalbench.Report
}

// Stat is one figure across a ref's repeats.
type Stat struct {
	N    int     `json:"n"`
	Mean float64 `json:"mean"`
	Min  float64 `json:"min"`
	Max  float64 `json:"max"`
}

// Spread is the largest repeat minus the smallest.
func (s Stat) Spread() float64 { return s.Max - s.Min }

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
	// Noise is the band: the larger of the two refs' spreads. NoiseKnown is
	// false when no ref had two repeats. Outside is true only when the band
	// is known and Diff is larger than it.
	Noise      float64 `json:"noise"`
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
	Base    string  `json:"base"`
	Head    string  `json:"head"`
	Repeats int     `json:"repeats"`
	Points  []Point `json:"points"`
	// ReferenceCheck says what the bench reports about the outcomes matching
	// the reference evaluator.
	ReferenceCheck string `json:"reference_check"`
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
	if p := st.Pool; p != nil {
		add("pool", "pool waited acquires", float64(p.Waited))
		add("pool", "pool wait ms total", p.WaitMs)
		add("pool", "pool mean wait ms", p.MeanWaitMs)
		add("pool", "pool mean acquire ms", p.MeanAcquireMs)
		add("pool", "pool max acquired conns", float64(p.MaxAcquired))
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
	return s
}

// side is one ref's figures at one point, in first-seen order.
type side struct {
	order  []sample
	values map[string][]float64
	held   bool
	unres  int
	n      int
}

func gather(run Run, systems int) side {
	s := side{values: map[string][]float64{}, held: true}
	seen := map[string]bool{}
	for _, rep := range run.Repeats {
		st, ok := stepsOf(rep)[systems]
		if !ok {
			continue
		}
		s.n++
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
			f.NoiseKnown = f.Base.N > 1 || f.Head.N > 1
			f.Noise = math.Max(f.Base.Spread(), f.Head.Spread())
			f.Outside = f.NoiseKnown && math.Abs(f.Diff) > f.Noise
			p.Figures = append(p.Figures, f)
		}
		res.Points = append(res.Points, p)
	}
	res.ReferenceCheck = referenceCheck(base, head)
	return res, nil
}

// referenceCheck reports what the bench results say about outcomes matching
// the reference evaluator. A capacity run carries no such comparison (the
// digest check lives in the candidate runs), so the report says that instead
// of inventing a match.
func referenceCheck(runs ...Run) string {
	var found []string
	for _, run := range runs {
		for _, rep := range run.Repeats {
			for _, c := range rep.Candidates {
				if c.DigestCheck.Result != "" {
					found = append(found, run.Ref+" "+c.Name+": "+c.DigestCheck.Result)
				}
			}
		}
	}
	if len(found) == 0 {
		return "The capacity results carry no comparison with the reference evaluator, so this report does not claim one. Run the correctness section of the bench for that; the unresolved-outcome counts above are the nearest figure these results hold."
	}
	return fmt.Sprint(found)
}
