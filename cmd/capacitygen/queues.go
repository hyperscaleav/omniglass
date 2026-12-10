package main

import (
	"fmt"
	"math"
	"sort"

	"github.com/hyperscaleav/omniglass/internal/capacity"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// tableQueue is a queue the table writes a capacity row for: its model
// name, the unit of one item, and its fallback target.
type tableQueue struct {
	queue    capacity.Queue
	unit     string
	fallback float64
	// deadline says whether the bench's capacity steps read the queue's
	// delay against a deadline, the only way its target is measured.
	deadline bool
}

var tableQueues = []tableQueue{
	{capacity.QueueEvaluation, "evaluations", capacity.FallbackPipelineTarget, true},
	{capacity.QueueIngest, "samples", capacity.FallbackTarget, true},
	{capacity.QueueDatabasePool, "database seconds", capacity.FallbackTarget, false},
	{capacity.QueueServerCPU, "cores of work", capacity.FallbackTarget, false},
}

// capacityNeed names the runs that fill a queue row.
const capacityNeed = "make eval-bench EVAL_BENCH_ARGS=\"-capacity-steps 3000,6000,12000 -candidates production\""

// queueRows are the queues' capacity rows: the maxima the latest one-replica
// saturation run of the production candidate measured, by fleet size (the
// check on the model), and the steps of the latest one-replica capacity run
// with the model's utilization of the queue at each (its busy share against
// the measured maximum), from the table f's own units on the bench's host,
// and whether it kept up: on a run that read the backlogs (#3454), the
// step's verdict for the queue (its backlog held, and for the pipeline every
// outcome came within its limit); on an older run, whether its p99 delay met
// its deadline. The target is the busiest step that kept up, under every
// step that did not (capacity.TargetFromSteps); a queue
// with none, or no deadline the bench reads, is missing with its fallback
// named.
func queueRows(eb evalBench, f capacity.UnitCostFile, source string) []capacity.QueueRow {
	maxima := latestSaturation(eb)
	steps, stepRun := latestSteps(eb)
	var out []capacity.QueueRow
	for _, tq := range tableQueues {
		row := capacity.QueueRow{Queue: string(tq.queue), Unit: tq.unit, FallbackTarget: tq.fallback, Max: []capacity.MaxRow{}, Steps: []capacity.StepRow{}}
		for _, m := range maxima[string(tq.queue)] {
			fig := calibrated(m.perS, source, fmt.Sprintf("%s %d systems", m.run, m.systems))
			row.Max = append(row.Max, capacity.MaxRow{Systems: m.systems, PerSecond: fig, Reached: m.reached})
		}
		if len(row.Max) == 0 {
			row.Note = "no saturation run measured this queue flat out: make eval-bench EVAL_BENCH_ARGS=\"-capacity-steps 3000,6000,12000 -saturate-paces 1,1.5,2,3,4,6,8 -candidates production\""
		}
		out = append(out, row)
	}
	// The model the steps are read with carries the maxima, so a step's
	// utilization is on the scale the model reads.
	fm := f
	fm.Classes = append(append([]capacity.ClassCosts{}, f.Classes...), capacity.ClassCosts{Host: capacity.HostRecord{Name: "maxima"}, Queues: out})
	costs := capacity.SizingFromFile(fm)
	dep := capacity.DefaultDeployment()
	dep.EvaluatorConcurrency = storage.PipelineWorkers
	modelAt := func(systems int) (capacity.Forecast, bool) {
		v, ok := capacity.AtBenchRate(capacity.Volume{SystemsByType: map[string]int{"corporate": systems}}, costs)
		if !ok {
			return capacity.Forecast{}, false
		}
		return capacity.Model(v, costs, dep, nil), true
	}
	utilAt := func(q capacity.Queue, systems int) float64 {
		m, ok := modelAt(systems)
		if !ok {
			return 0
		}
		for _, r := range m.Queues {
			if r.Queue == q && r.Calibrated {
				return r.Forecast
			}
		}
		return 0
	}
	// measuredOver is, for a resource, what a step measured over what the
	// unit costs price at its fleet: the database's time a second, or the
	// server's CPU in cores.
	measuredOver := func(q capacity.Queue, st benchStep) (float64, bool) {
		m, ok := modelAt(st.systems)
		if !ok {
			return 0, false
		}
		switch {
		case q == capacity.QueueDatabasePool && st.dbS > 0 && m.DatabaseSecondsPerSecond > 0:
			return st.dbS / m.DatabaseSecondsPerSecond, true
		case q == capacity.QueueServerCPU && st.cpu > 0 && m.ServerCPUCores > 0:
			return st.cpu / m.ServerCPUCores, true
		}
		return 0, false
	}

	for i, tq := range tableQueues {
		row := &out[i]
		fallback := fmt.Sprintf("the hand-picked fallback of %.0f percent stands", 100*tq.fallback)
		switch {
		case !tq.deadline:
			row.Target = missing("the bench reads no deadline for this queue, so no target is measured: " + fallback)
			for _, st := range steps {
				if f, ok := measuredOver(tq.queue, st); ok {
					u := round4(utilAt(tq.queue, st.systems) * f)
					row.Steps = append(row.Steps, capacity.StepRow{Systems: st.systems, Utilization: u, Met: true, CostFactor: round4(f)})
				}
			}
		case len(steps) == 0:
			row.Target = missing("needs a capacity run of the production candidate on one replica (" + capacityNeed + "): " + fallback)
		default:
			var pts []capacity.StepPoint
			kept := len(steps) > 0
			for _, st := range steps {
				kept = kept && st.kept
				ratio, met, phase := st.delay(string(tq.queue))
				if st.kept {
					// A step read by the backlog verdict did not fall behind
					// because a tick ran long: its delay phase is no cause.
					phase = ""
				}
				u := round4(utilAt(tq.queue, st.systems))
				row.Steps = append(row.Steps, capacity.StepRow{Systems: st.systems, Utilization: u, DelayRatio: round4(ratio), Met: met, Phase: phase})
				pts = append(pts, capacity.StepPoint{Systems: st.systems, Utilization: u, DelayRatio: ratio, Met: met})
			}
			if t, ok := capacity.TargetFromSteps(pts); ok {
				row.Target = calibrated(round4(t), source, stepRun)
				row.Target.Note = "the busiest step whose p99 delay met its deadline, under every step that did not"
				if kept {
					row.Target.Note = "the busiest step at which the queue kept up (its backlog held and, for the pipeline, its outcomes came in time), under every step at which it did not"
				}
			} else {
				row.Target = missing("no capacity step fell late with one that met its deadline under it, so the bench has not found where this queue falls late: " + fallback)
			}
		}
	}
	return out
}

type benchMax struct {
	systems int
	perS    float64
	reached bool
	date    string
	run     string
}

// latestSaturation is the one-replica saturation runs of the production
// candidate's maxima, by queue, by fleet size ascending: each fleet size
// its latest measurement, so a later run at a new size adds a point and a
// later run at a measured size replaces it.
func latestSaturation(eb evalBench) map[string][]benchMax {
	by := map[string]map[int]benchMax{}
	for _, s := range eb.Sections {
		if !s.Measurement {
			continue
		}
		for _, r := range s.Runs {
			if !r.Measurement {
				continue
			}
			for _, sat := range r.Saturation {
				if sat.Candidate != productionCandidate || sat.Replicas > 1 || !systemCurve(r.Settings.Scenario, r.Settings.Standard, "") {
					continue
				}
				run := fmt.Sprintf("%s %s %s saturation", s.ID, r.Date, sat.Candidate)
				for _, fl := range sat.Fleets {
					for _, m := range fl.Max {
						if m.PerS <= 0 {
							continue
						}
						if by[m.Queue] == nil {
							by[m.Queue] = map[int]benchMax{}
						}
						if have, ok := by[m.Queue][fl.Systems]; ok && have.date > r.Date {
							continue
						}
						by[m.Queue][fl.Systems] = benchMax{fl.Systems, m.PerS, m.Reached, r.Date, run}
					}
				}
			}
		}
	}
	out := map[string][]benchMax{}
	for q, pts := range by {
		for _, p := range pts {
			out[q] = append(out[q], p)
		}
		sort.Slice(out[q], func(i, j int) bool { return out[q][i].systems < out[q][j].systems })
	}
	return out
}

// benchStep is one capacity step's delays: by queue when the run recorded
// them, else read from its lags against the run's ticks, else its held.
type benchStep struct {
	systems int
	held    bool
	byQueue map[string][2]float64 // ratio, met (1 or 0)
	phase   map[string]string
	// kept is true when the step's queues say whether each kept up under the
	// backlog-and-lateness verdict (#3454), not whether its p99 delay met a
	// deadline.
	kept bool
	// dbS is the database's time a second the step measured, every phase's
	// together, and cpu the evaluator's CPU in cores; 0 when not read.
	dbS, cpu float64
	calc     *float64
	sweep    *float64
	ingest   *float64
	calcS    float64
	sweepS   float64
}

// delay is the step's p99 delay over its deadline for queue q, whether it
// met it, and the phase it was read from.
func (b benchStep) delay(q string) (float64, bool, string) {
	if v, ok := b.byQueue[q]; ok {
		return v[0], v[1] == 1, b.phase[q]
	}
	var ratio float64
	phase := ""
	switch q {
	case string(capacity.QueueEvaluation):
		if b.calc != nil {
			ratio, phase = *b.calc/(1000*b.calcS), "calc_tick"
		}
		if b.sweep != nil {
			if r := *b.sweep / (1000 * b.sweepS); phase == "" || r > ratio {
				ratio, phase = r, "sweep"
			}
		}
	case string(capacity.QueueIngest):
		if b.ingest != nil {
			ratio, phase = *b.ingest/1000, "ingest"
		}
	}
	if phase == "" {
		return 0, b.held, ""
	}
	return ratio, ratio <= 1, phase
}

// latestSteps are the steps of the latest date's one-replica capacity runs
// of the production candidate, by fleet size ascending: the runs of one date
// add up, a fleet size its last run's.
func latestSteps(eb evalBench) ([]benchStep, string) {
	by := map[int]benchStep{}
	run, best := "", ""
	for _, s := range eb.Sections {
		if !s.Measurement {
			continue
		}
		for _, r := range s.Runs {
			if !r.Measurement || r.Date < best {
				continue
			}
			calcS, sweepS := float64(max(r.Settings.CalcEvery, 1)), 5.0
			if r.Settings.SweepEvery > 0 {
				sweepS = float64(r.Settings.SweepEvery)
			}
			for _, c := range r.Capacity {
				if c.Candidate != productionCandidate || c.Replicas > 1 || len(c.Steps) == 0 || !systemCurve(r.Settings.Scenario, r.Settings.Standard, c.Dial) {
					continue
				}
				if r.Date > best {
					by = map[int]benchStep{}
				}
				best, run = r.Date, fmt.Sprintf("%s %s %s steps", s.ID, r.Date, c.Candidate)
				for _, st := range c.Steps {
					if st.Failed != "" || st.Systems <= 0 {
						continue
					}
					b := benchStep{systems: st.Systems, held: st.Held, calcS: calcS, sweepS: sweepS, kept: len(st.Backlogs) > 0,
						byQueue: map[string][2]float64{}, phase: map[string]string{}, cpu: st.EvaluatorMillicores / 1000}
					for _, v := range st.DBMsPerS {
						b.dbS += v / 1000
					}
					for _, q := range st.Queues {
						met := 0.0
						if q.Met {
							met = 1
						}
						b.byQueue[q.Queue] = [2]float64{q.DelayRatio, met}
						b.phase[q.Queue] = q.Phase
					}
					if st.CalcTickLag != nil {
						b.calc = &st.CalcTickLag.P99Ms
					}
					if st.SweepLag != nil {
						b.sweep = &st.SweepLag.P99Ms
					}
					if st.IngestStartLag != nil {
						b.ingest = &st.IngestStartLag.P99Ms
					}
					by[st.Systems] = b
				}
			}
		}
	}
	var out []benchStep
	for _, b := range by {
		out = append(out, b)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].systems < out[j].systems })
	return out, run
}

func round4(v float64) float64 { return math.Round(v*10000) / 10000 }
