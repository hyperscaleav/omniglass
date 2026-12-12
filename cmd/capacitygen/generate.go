package main

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"sort"

	"github.com/hyperscaleav/omniglass/internal/capacity"
)

// NamedBytes is an input file and the repo path its figures cite as source.
type NamedBytes struct {
	Path string
	Data []byte
}

// Inputs are the measurements the table is built from.
type Inputs struct {
	EvalBench  NamedBytes
	DriverCost NamedBytes
	Baselines  []NamedBytes
}

// evalKinds are the rule kinds the table prices, in order. action_rule is
// priced per action (#3354): the outbox write of an alarm transition's row and
// the worker's delivery of it, not per evaluation.
var evalKinds = []string{"component_event", "system_event", "component_calc", "system_calc", "action_rule"}

// productionCandidate is the candidate whose costs are the table's: the
// pipeline the server runs. per-mark-serial is the old evaluator, kept only as
// the bench's correctness reference, and is never a fallback.
const productionCandidate = "production"

type evalBench struct {
	HostClass struct {
		CPU       string  `json:"cpu"`
		Cores     int     `json:"cores"`
		MemoryGiB float64 `json:"memory_gib"`
		// SpeedLoopNanos is the bench host's time for the model's timing
		// work, which a server reads its per-core speed against.
		SpeedLoopNanos float64 `json:"speed_loop_ns"`
	} `json:"host_class"`
	Sections []struct {
		ID          string `json:"id"`
		Measurement bool   `json:"measurement"`
		Runs        []struct {
			Date        string `json:"date"`
			Measurement bool   `json:"measurement"`
			// EntityRAM is the heap per entry of each structure the
			// production evaluator holds, built at the fleet's scale.
			EntityRAM []struct {
				Entity        string  `json:"entity"`
				BytesPerEntry float64 `json:"bytes_per_entry"`
			} `json:"entity_ram"`
			Settings struct {
				CalcEvery  int `json:"calc_tick_every_s"`
				SweepEvery int `json:"sweep_every_s"`
				// Scenario and Standard name a run over a fleet other than
				// the corporate mix (#3391).
				Scenario string `json:"scenario"`
				Standard string `json:"standard"`
			} `json:"settings"`
			// Saturation is the saturation mode's maxima: each queue driven
			// flat out at each fleet size.
			Saturation []struct {
				Candidate string `json:"candidate"`
				Replicas  int    `json:"replicas"`
				Fleets    []struct {
					Systems int `json:"systems"`
					Max     []struct {
						Queue   string  `json:"queue"`
						PerS    float64 `json:"per_s"`
						Reached bool    `json:"reached"`
					} `json:"max"`
				} `json:"fleets"`
			} `json:"saturation"`
			// Capacity is the capacity mode's steps: the fleet grown on the
			// wall clock, each step's evaluations a second over its systems.
			Capacity []struct {
				Candidate string `json:"candidate"`
				Replicas  int    `json:"replicas"`
				// Dial is the dial a run over one stepped (#3391), empty
				// for a run over fleet sizes.
				Dial  string `json:"dial"`
				Steps []struct {
					Systems         int     `json:"systems"`
					Held            bool    `json:"held"`
					EvaluationsPerS float64 `json:"evaluations_per_s"`
					SamplesPerS     float64 `json:"samples_per_s"`
					SweepLag        *struct {
						P99Ms float64 `json:"p99_ms"`
					} `json:"sweep_lag"`
					CalcTickLag *struct {
						P99Ms float64 `json:"p99_ms"`
					} `json:"calc_tick_lag"`
					IngestStartLag *struct {
						P99Ms float64 `json:"p99_ms"`
					} `json:"ingest_start_lag"`
					Failed string `json:"failed"`
					// DBMsPerS is each phase's database time a second, and
					// EvaluatorMillicores the evaluator's CPU over the step.
					DBMsPerS            map[string]float64 `json:"db_ms_per_s"`
					EvaluatorMillicores float64            `json:"evaluator_millicores"`
					// Queues are the step as each queue saw it, on runs
					// that record them.
					Queues []struct {
						Queue      string  `json:"queue"`
						Phase      string  `json:"phase"`
						DelayRatio float64 `json:"delay_ratio"`
						Met        bool    `json:"met"`
					} `json:"queues"`
					// Backlogs, on a run that read them (#3454), mark a step
					// whose queues' Met is the backlog-and-lateness verdict,
					// not the p99 delay against a deadline.
					Backlogs []json.RawMessage `json:"backlogs"`
				} `json:"steps"`
			} `json:"capacity"`
			Candidates []struct {
				Name string `json:"name"`
				// Samples are the samples the stream landed, the landing
				// rows' denominator.
				Samples int64 `json:"samples"`
				Phases  []struct {
					Phase  string  `json:"phase"`
					WallMs float64 `json:"wall_ms"`
				} `json:"phases"`
				Footprint *benchFootprint `json:"footprint"`
				Costs     []struct {
					Kind        string   `json:"kind"`
					Role        string   `json:"role"`
					Evaluations float64  `json:"evaluations"`
					Statements  float64  `json:"statements"`
					DBMs        float64  `json:"db_ms"`
					WallMs      float64  `json:"wall_ms"`
					WALBytes    float64  `json:"wal_bytes"`
					CPUMs       *float64 `json:"cpu_ms"`
					PGCPUMs     *float64 `json:"pg_cpu_ms"`
					IOBytes     *float64 `json:"io_bytes"`
				} `json:"costs"`
				// WindowCosts are a kind's costs split by the window class of
				// the rule evaluated, claim overhead folded in.
				WindowCosts []struct {
					Kind        string   `json:"kind"`
					WindowClass string   `json:"window_class"`
					Evaluations float64  `json:"evaluations"`
					Statements  float64  `json:"statements"`
					DBMs        float64  `json:"db_ms"`
					WallMs      float64  `json:"wall_ms"`
					WALBytes    float64  `json:"wal_bytes"`
					CPUMs       *float64 `json:"cpu_ms"`
					PGCPUMs     *float64 `json:"pg_cpu_ms"`
					IOBytes     *float64 `json:"io_bytes"`
				} `json:"window_costs"`
				// Outcome is the fires and clears (and calc outputs) the
				// bench timed, by kind: an event kind's are its transitions.
				Outcome []struct {
					Kind    string `json:"kind"`
					Latency struct {
						N float64 `json:"n"`
					} `json:"latency"`
				} `json:"outcome_latency"`
				Own *struct {
					EvalKeyMap *struct {
						BytesPerEntry float64 `json:"bytes_per_entry"`
					} `json:"eval_key_map"`
				} `json:"own"`
			} `json:"candidates"`
		} `json:"runs"`
	} `json:"sections"`
}

// systemCurve is whether a capacity or saturation run is on the
// system-count curve the table is read from: the corporate mix grown by
// systems, not a run over a dial or a fleet of one standard or another
// scenario (#3391), each its own load per system.
func systemCurve(scenario, standard, dial string) bool {
	return (scenario == "" || scenario == "corporate") && standard == "" && dial == ""
}

// workBench is the report as addDials reads it: the capacity runs, a dial's
// among them.
type workBench struct {
	HostClass struct {
		CPU       string  `json:"cpu"`
		Cores     int     `json:"cores"`
		MemoryGiB float64 `json:"memory_gib"`
	} `json:"host_class"`
	Sections []struct {
		ID          string `json:"id"`
		Measurement bool   `json:"measurement"`
		Runs        []struct {
			Date        string           `json:"date"`
			Measurement bool             `json:"measurement"`
			Capacity    []capacityResult `json:"capacity"`
		} `json:"runs"`
	} `json:"sections"`
}

// capacityResult is one candidate's capacity steps on one replica count.
type capacityResult struct {
	Candidate string     `json:"candidate"`
	Replicas  int        `json:"replicas"`
	Dial      string     `json:"dial"`
	Steps     []workStep `json:"steps"`
}

// benchFootprint is a run's idle footprint and its lanes' disk per landed
// sample (internal/evalbench Footprint).
type benchFootprint struct {
	Idle struct {
		ProcessRSSBytes           *int64 `json:"process_rss_bytes"`
		DatabaseBytes             int64  `json:"database_bytes"`
		DatabaseSharedMemoryBytes *int64 `json:"database_shared_memory_bytes"`
		Systems                   int    `json:"systems"`
	} `json:"idle"`
	Lanes []struct {
		Lane           string   `json:"lane"`
		BytesPerSample *float64 `json:"bytes_per_sample"`
		How            string   `json:"how"`
	} `json:"lanes"`
}

type stat struct {
	Median float64 `json:"median"`
	N      int     `json:"n"`
}

type driverCost struct {
	Host struct {
		CPU       string  `json:"cpu"`
		Cores     int     `json:"cores"`
		MemoryGiB float64 `json:"memory_gib"`
	} `json:"host"`
	Date  string `json:"date"`
	Build string `json:"build"`
	Kinds []struct {
		Kind          string `json:"kind"`
		Interval      string `json:"interval"`
		MemoryPerTask *stat  `json:"memory_per_task_kib"`
		CPUPerRunMs   *stat  `json:"cpu_per_run_ms"`
	} `json:"kinds"`
}

type baseline struct {
	Inputs struct {
		Size     string `json:"size"`
		Scenario string `json:"scenario"`
	} `json:"inputs"`
	Host struct {
		CPU       string  `json:"cpu"`
		Cores     int     `json:"cores"`
		MemoryGiB float64 `json:"memory_gib"`
		Build     string  `json:"build"`
	} `json:"host"`
	Figures []struct {
		Name   string  `json:"name"`
		Median float64 `json:"median"`
	} `json:"figures"`
}

// classes collects rows by host class.
type classes struct {
	by map[string]*capacity.ClassCosts
}

// className is a host class's name.
func className(cpu string, cores int, gib float64) string {
	return fmt.Sprintf("%d cores, %d GiB, %s", cores, int(math.Round(gib)), cpu)
}

func (c *classes) of(cpu string, cores int, gib float64) *capacity.ClassCosts {
	g := int(math.Round(gib))
	name := className(cpu, cores, gib)
	if cc, ok := c.by[name]; ok {
		return cc
	}
	// empty slices, not nil, so the file holds [] and a docs table maps it
	cc := &capacity.ClassCosts{Host: capacity.HostRecord{Name: name, Cores: cores, RAMBytes: int64(g) << 30},
		Operations: []capacity.OperationRow{}, Entities: []capacity.EntityRow{}, Retention: []capacity.RetentionRow{}, Bases: []capacity.BaseRow{}}
	c.by[name] = cc
	return cc
}

func calibrated(v float64, source, run string) capacity.Figure {
	return capacity.Figure{Value: v, State: capacity.Calibrated, Source: source, Run: run}
}

func missing(note string) capacity.Figure {
	return capacity.Figure{State: capacity.Missing, Note: note}
}

func notApplicable(note string) capacity.Figure {
	return capacity.Figure{State: capacity.NotApplicable, Note: note}
}

// Generate builds unitcosts.json from the inputs. The same inputs give the
// same bytes.
func Generate(in Inputs) ([]byte, error) {
	cs := &classes{by: map[string]*capacity.ClassCosts{}}
	if err := addEval(cs, in.EvalBench); err != nil {
		return nil, err
	}
	if err := addDials(cs, in.EvalBench); err != nil {
		return nil, err
	}
	if err := addDrivers(cs, in.DriverCost); err != nil {
		return nil, err
	}
	for _, b := range in.Baselines {
		if err := addBaseline(cs, b); err != nil {
			return nil, err
		}
	}
	names := make([]string, 0, len(cs.by))
	for n := range cs.by {
		names = append(names, n)
	}
	sort.Strings(names)
	f := capacity.UnitCostFile{GeneratedBy: capacity.UnitCostsGeneratedBy}
	evalClass := ""
	if eb, err := readEvalBench(in.EvalBench); err == nil {
		evalClass = className(eb.HostClass.CPU, eb.HostClass.Cores, eb.HostClass.MemoryGiB)
	}
	for _, n := range names {
		c := cs.by[n]
		sort.SliceStable(c.Operations, func(i, j int) bool {
			a, b := c.Operations[i], c.Operations[j]
			if a.Kind != b.Kind {
				return opLess(a.Kind, b.Kind)
			}
			return classIndex(a.WindowClass) < classIndex(b.WindowClass)
		})
		sort.SliceStable(c.Entities, func(i, j int) bool { return c.Entities[i].Entity < c.Entities[j].Entity })
		sort.SliceStable(c.Retention, func(i, j int) bool { return c.Retention[i].Kind < c.Retention[j].Kind })
		f.Classes = append(f.Classes, *c)
	}
	// The queues' rows read the model over the table built so far: a
	// step's utilization is the model's, from these units.
	for i := range f.Classes {
		if f.Classes[i].Host.Name == evalClass {
			eb, _ := readEvalBench(in.EvalBench)
			f.Classes[i].Queues = queueRows(eb, f, in.EvalBench.Path)
		}
	}
	return f.JSON()
}

func readEvalBench(src NamedBytes) (evalBench, error) {
	var eb evalBench
	if err := json.Unmarshal(src.Data, &eb); err != nil {
		return evalBench{}, fmt.Errorf("%s: %w", src.Path, err)
	}
	return eb, nil
}

// opLess keeps the rule kinds in their bench order and the rest by name.
func opLess(a, b string) bool {
	ia, ib := kindIndex(a), kindIndex(b)
	if ia != ib {
		return ia < ib
	}
	return a < b
}

// classIndex puts a kind's whole-evaluation row before its window classes.
func classIndex(c string) int {
	if c == "" {
		return 0
	}
	for i, w := range windowClasses {
		if w == c {
			return i + 1
		}
	}
	return len(windowClasses) + 1
}

func kindIndex(k string) int {
	for i, e := range evalKinds {
		if e == k {
			return i
		}
	}
	return len(evalKinds)
}

func addEval(cs *classes, src NamedBytes) error {
	var eb evalBench
	if err := json.Unmarshal(src.Data, &eb); err != nil {
		return fmt.Errorf("%s: %w", src.Path, err)
	}
	cc := cs.of(eb.HostClass.CPU, eb.HostClass.Cores, eb.HostClass.MemoryGiB)
	cc.Host.SpeedLoopNanos = eb.HostClass.SpeedLoopNanos

	// The production candidate's costs, from the latest single-replica
	// measurement that ran it.
	sums := map[string]*cost{}
	outcomes := map[string]float64{}
	windows := map[windowKey]*cost{}
	var landing *cost
	run := ""
	best := ""
	for _, s := range eb.Sections {
		if s.ID != "single_replica" || !s.Measurement {
			continue
		}
		for _, r := range s.Runs {
			// A run over a fleet of one standard or another scenario is not
			// the cost run (#3391): its costs check an estimate.
			if !r.Measurement || r.Date < best || !systemCurve(r.Settings.Scenario, r.Settings.Standard, "") {
				continue
			}
			for _, c := range r.Candidates {
				if c.Name != productionCandidate {
					continue
				}
				best, run = r.Date, s.ID+" "+r.Date+" "+c.Name
				outcomes = map[string]float64{}
				for _, o := range c.Outcome {
					outcomes[o.Kind] += o.Latency.N
				}
				sums, windows = map[string]*cost{}, map[windowKey]*cost{}
				landing = nil
				for _, k := range c.Costs {
					if k.Role == roleLanding {
						if landing == nil {
							landing = newCost()
						}
						landing.add(k.Statements, k.DBMs, k.WALBytes, k.CPUMs, k.PGCPUMs, k.IOBytes)
						continue
					}
					if k.Kind == "" || !countedRole(k.Kind, k.Role) {
						continue
					}
					x := sums[k.Kind]
					if x == nil {
						x = newCost()
						sums[k.Kind] = x
					}
					// a kind's evaluations are counted on its evaluation rows
					// only: the claim overhead rows repeat them as a denominator.
					// An action's denominator is the rows its outbox write queued
					// (the delivery's rows are the webhook ones among them), and its
					// wall time the delivery's.
					if k.Role == "evaluation" || k.Role == roleOutboxWrite {
						x.evals += k.Evaluations
					}
					if k.Role == "evaluation" || k.Role == roleDelivery {
						x.wall += k.WallMs
					}
					x.add(k.Statements, k.DBMs, k.WALBytes, k.CPUMs, k.PGCPUMs, k.IOBytes)
				}
				if landing != nil {
					landing.evals = float64(c.Samples)
					for _, p := range c.Phases {
						if p.Phase == phaseIngest {
							landing.wall += p.WallMs
						}
					}
				}
				for _, w := range c.WindowCosts {
					key := windowKey{w.Kind, w.WindowClass}
					x := windows[key]
					if x == nil {
						x = newCost()
						windows[key] = x
					}
					x.evals += w.Evaluations
					x.wall += w.WallMs
					x.add(w.Statements, w.DBMs, w.WALBytes, w.CPUMs, w.PGCPUMs, w.IOBytes)
				}
			}
		}
	}
	cc.Operations = append(cc.Operations,
		operationRow(capacity.SampleLandingKind, "", landing, src.Path, run),
		operationRow(capacity.CalcTickKind, "", combine(sums["component_calc"], sums["system_calc"]), src.Path, run))
	for _, kind := range evalKinds {
		cc.Operations = append(cc.Operations, operationRow(kind, "", sums[kind], src.Path, run))
		if kind == "action_rule" {
			continue
		}
		for _, class := range windowClasses {
			cc.Operations = append(cc.Operations, operationRow(kind, class, windows[windowKey{kind, class}], src.Path, run))
		}
	}

	rates := rateRows(eb, sums, src.Path)
	cc.Rates = append(cc.Rates, rates...)
	cc.Rates = append(cc.Rates, kindRateRows(rates[0].PerSystemPerSecond, sums, outcomes, src.Path, run)...)
	cc.Pipeline = pipelineRow(src, sums, outcomes, run)
	cc.EvaluatorCPU = evaluatorCPURow(src)
	cc.Operations = append(cc.Operations, sweepRow(eb, src.Path))

	// The held entities' heap per entry, from the latest run that measured
	// them: the evaluation key map's entry, a fingerprint, and a binding (the
	// owner skip's entry and the evaluated-series entry a bound series holds).
	// An earlier report's evaluation key map figure, from its candidate's own
	// figures, stands in until a run measures the entities.
	entry := missing("no candidate in the bench report holds the evaluation key map")
	entryRAM := missing("")
	fingerprint := missing("no bench run in the report measured the entities' memory (#3353)")
	binding := missing("no bench run in the report measured the entities' memory (#3353)")
	best = ""
	for _, s := range eb.Sections {
		if !s.Measurement {
			continue
		}
		for _, r := range s.Runs {
			if !r.Measurement || r.Date < best {
				continue
			}
			for _, c := range r.Candidates {
				if c.Own != nil && c.Own.EvalKeyMap != nil && c.Own.EvalKeyMap.BytesPerEntry > 0 {
					best = r.Date
					entry = calibrated(c.Own.EvalKeyMap.BytesPerEntry, src.Path, s.ID+" "+r.Date+" "+c.Name)
				}
			}
			if len(r.EntityRAM) == 0 {
				continue
			}
			best = r.Date
			ram := map[string]float64{}
			for _, e := range r.EntityRAM {
				ram[e.Entity] = e.BytesPerEntry
			}
			from := s.ID + " " + r.Date + " entity_ram"
			if v, ok := ram["evaluation_key_map_entry"]; ok && v > 0 {
				entryRAM = calibrated(v, src.Path, from)
			}
			if v, ok := ram["fingerprint"]; ok && v > 0 {
				fingerprint = calibrated(v, src.Path, from)
			}
			if a, b := ram["owner_skip_entry"], ram["series_entry"]; a > 0 && b > 0 {
				binding = calibrated(a+b, src.Path, from+" owner_skip_entry + series_entry")
			}
		}
	}
	if entryRAM.State == capacity.Calibrated {
		entry = entryRAM
	}
	cc.Entities = append(cc.Entities,
		capacity.EntityRow{Entity: "evaluation_key_map_entry", RAMBytes: entry},
		capacity.EntityRow{Entity: "binding", RAMBytes: binding},
		capacity.EntityRow{Entity: "fingerprint", RAMBytes: fingerprint})

	// The roles' bases and the lanes' disk, from the latest measurement whose
	// production candidate read its footprint.
	var fp *benchFootprint
	fpRun := ""
	best = ""
	for _, s := range eb.Sections {
		if !s.Measurement {
			continue
		}
		for _, r := range s.Runs {
			if !r.Measurement || r.Date < best {
				continue
			}
			for _, c := range r.Candidates {
				if c.Name == productionCandidate && c.Footprint != nil {
					best, fp, fpRun = r.Date, c.Footprint, s.ID+" "+r.Date+" "+c.Name+" footprint"
				}
			}
		}
	}
	cc.Bases = append(cc.Bases, bases(fp, src.Path, fpRun)...)
	cc.Retention = append(cc.Retention, laneRows(fp, src.Path, fpRun)...)
	return nil
}

// rateRows are the evaluations a second one system brings on the bench's
// fleet: the production candidate's smallest step that held in the latest
// one-replica capacity run (the run that says how many systems one server
// holds), its
// evaluations a second over its systems. The calc rules' share of them is the
// share the cost run's own evaluations had (sums, by kind). The samples a
// second one system lands are the same step's samples over its systems. A
// report with no such step leaves all three missing, naming the run that
// fills them.
func rateRows(eb evalBench, sums map[string]*cost, source string) []capacity.RateRow {
	const need = "needs a capacity run of the production candidate: make eval-bench EVAL_BENCH_ARGS=\"-capacity-steps 3000,6000,12000 -candidates production\""
	perSystem, samples, run, best := 0.0, 0.0, "", ""
	for _, s := range eb.Sections {
		if !s.Measurement {
			continue
		}
		for _, r := range s.Runs {
			if !r.Measurement || r.Date < best {
				continue
			}
			for _, c := range r.Capacity {
				// A run of two or more replicas is not a rate per system:
				// each server holds every partition today and evaluates every
				// system (#3269), so its evaluations count twice.
				if c.Candidate != productionCandidate || c.Replicas > 1 || !systemCurve(r.Settings.Scenario, r.Settings.Standard, c.Dial) {
					continue
				}
				smallest := 0
				for _, st := range c.Steps {
					if st.Held && st.Systems > 0 && st.EvaluationsPerS > 0 && (smallest == 0 || st.Systems < smallest) {
						smallest = st.Systems
						perSystem = st.EvaluationsPerS / float64(st.Systems)
						samples = st.SamplesPerS / float64(st.Systems)
					}
				}
				if smallest > 0 {
					best, run = r.Date, fmt.Sprintf("%s %s %s %d systems", s.ID, r.Date, c.Candidate, smallest)
				}
			}
		}
	}
	if run == "" {
		return []capacity.RateRow{
			{Kind: capacity.RateEvaluation, PerSystemPerSecond: missing(need)},
			{Kind: capacity.RateCalcEvaluation, PerSystemPerSecond: missing(need)},
			{Kind: capacity.RateSample, PerSystemPerSecond: missing(need)},
		}
	}
	all, calc := 0.0, 0.0
	for _, k := range evalKinds {
		if x := sums[k]; x != nil && k != "action_rule" {
			all += x.evals
			if k == "component_calc" || k == "system_calc" {
				calc += x.evals
			}
		}
	}
	calcRow := missing("the cost run evaluated no rule, so the calc rules' share is unknown")
	if all > 0 {
		calcRow = calibrated(perSystem*calc/all, source, run+", the calc share of the cost run's evaluations")
	}
	sampleRow := missing("the capacity step counted no samples a second")
	if samples > 0 {
		sampleRow = calibrated(samples, source, run+", the samples it landed a second over its systems")
	}
	return []capacity.RateRow{
		{Kind: capacity.RateEvaluation, PerSystemPerSecond: calibrated(perSystem, source, run)},
		{Kind: capacity.RateCalcEvaluation, PerSystemPerSecond: calcRow},
		{Kind: capacity.RateSample, PerSystemPerSecond: sampleRow},
	}
}

// sweepRow is one sweep pass's wall time per system: how long the 5 s sweep
// of the component event rules' held streaks takes, for each system it
// covers. It is the largest of the p99 sweep lag over the systems among the
// production candidate's held steps in the latest one-replica capacity run:
// the slowest pass seen while the pipeline kept up, its waits on the
// pipeline's lock included. A two-replica run is not read (#3269). Its CPU
// and database time are the evaluations it runs, priced on their own rows.
func sweepRow(eb evalBench, source string) capacity.OperationRow {
	const na = "a sweep pass's CPU and database time are the evaluations it runs, priced on their own rows"
	row := capacity.OperationRow{Kind: capacity.SweepPassKind,
		Millicores: notApplicable(na), Statements: notApplicable(na), WALBytes: notApplicable(na),
		IOBytes: notApplicable(na), DBMs: notApplicable(na)}
	perSystem, run, best := 0.0, "", ""
	for _, s := range eb.Sections {
		if !s.Measurement {
			continue
		}
		for _, r := range s.Runs {
			if !r.Measurement || r.Date < best {
				continue
			}
			for _, c := range r.Capacity {
				if c.Candidate != productionCandidate || c.Replicas > 1 || !systemCurve(r.Settings.Scenario, r.Settings.Standard, c.Dial) {
					continue
				}
				most, at := 0.0, 0
				for _, st := range c.Steps {
					if st.Held && st.Systems > 0 && st.SweepLag != nil && st.SweepLag.P99Ms/float64(st.Systems) > most {
						most, at = st.SweepLag.P99Ms/float64(st.Systems), st.Systems
					}
				}
				if at > 0 {
					best, perSystem = r.Date, most
					run = fmt.Sprintf("%s %s %s %d systems, p99 sweep lag", s.ID, r.Date, c.Candidate, at)
				}
			}
		}
	}
	if run == "" {
		row.WallMs = missing("needs a capacity run of the production candidate on one replica with its sweep lag: make eval-bench EVAL_BENCH_ARGS=\"-capacity-steps 3000,6000,12000 -candidates production\"")
		return row
	}
	row.WallMs = calibrated(perSystem, source, run)
	row.WallMs.Note = "per system per sweep pass: the slowest pass (p99 lag) among the steps that held, over its systems"
	return row
}

// footprintRun is the bench run that fills the footprint's rows: the
// production candidate at the goal's fleet on one replica, over the default
// stream, so its digest is held to the single_replica section's reference.
const footprintRun = "an eval-bench run that reads the footprint (#3281), merged into single_replica: make eval-bench EVAL_BENCH_ARGS=\"-systems 3000 -candidates production\""

// bases are the roles' idle footprints from a bench footprint, each figure
// missing, naming the run that fills it, when there is none. The bench runs
// no outpost, so the outpost's base is missing either way.
func bases(fp *benchFootprint, source, run string) []capacity.BaseRow {
	need := missing("needs " + footprintRun)
	server := capacity.BaseRow{Role: capacity.RoleServer, RAMBytes: need,
		DiskBytes: notApplicable("the server keeps its rows in the database; its own directory holds its key file, which does not grow with load")}
	database := capacity.BaseRow{Role: capacity.RoleDatabase, RAMBytes: need, DiskBytes: need}
	noOutpost := missing("the bench runs no outpost, and no measurement reads an outpost's idle memory and disk yet")
	outpost := capacity.BaseRow{Role: capacity.RoleOutpost, RAMBytes: noOutpost, DiskBytes: noOutpost}
	if fp != nil {
		idle := fp.Idle
		if v := idle.ProcessRSSBytes; v != nil && *v > 0 {
			server.RAMBytes = calibrated(float64(*v), source, run)
			server.RAMBytes.Note = "the evaluator's process at idle, before its evaluator is built: the Go runtime, the storage code and the fleet the bench drives; the server's API and message bus are not in that process"
		} else {
			server.RAMBytes = missing("the footprint run could not read its process's memory (no /proc)")
		}
		if v := idle.DatabaseSharedMemoryBytes; v != nil && *v > 0 {
			database.RAMBytes = calibrated(float64(*v), source, run)
			database.RAMBytes.Note = "the shared memory Postgres set aside (shared_memory_size): its buffers and shared state, at the bench host's settings; a connection's own memory is not in it"
		} else {
			database.RAMBytes = missing("the footprint run's Postgres reports no shared_memory_size (Postgres 15 and later)")
		}
		if idle.DatabaseBytes > 0 {
			database.DiskBytes = calibrated(float64(idle.DatabaseBytes), source, run)
			database.DiskBytes.Note = fmt.Sprintf("the database's size before the stream, with the bench's %d-system fleet seeded: the schema and the fleet's catalog", idle.Systems)
		}
	}
	return []capacity.BaseRow{server, database, outpost}
}

// lanes are the retention lanes the model prices disk by, the settings'
// retention.<lane>_days.
var lanes = []string{capacity.LaneMetric, capacity.LaneProperty, capacity.LaneTrend}

// laneRows are the lanes' disk per landed sample from a bench footprint, each
// missing, naming the run that fills it, when the run has none.
func laneRows(fp *benchFootprint, source, run string) []capacity.RetentionRow {
	var out []capacity.RetentionRow
	for _, lane := range lanes {
		fig := missing("needs " + footprintRun)
		if fp != nil {
			fig = missing("the footprint run's " + lane + " lane did not grow, so it has no figure")
			for _, l := range fp.Lanes {
				if l.Lane == lane && l.BytesPerSample != nil && *l.BytesPerSample > 0 {
					fig = calibrated(*l.BytesPerSample, source, run)
					fig.Note = "bytes one landed sample keeps in the lane for a day of its retention: " + l.How
				}
			}
		}
		out = append(out, capacity.RetentionRow{Kind: lane, BytesPerDay: fig})
	}
	return out
}

// The roles of an action rule's cost rows in the bench report. A drain_idle
// row (the worker's passes outside any delivery) is time-based, not per
// action, and is never in the table.
const (
	roleLanding     = "landing"
	phaseIngest     = "ingest"
	roleOutboxWrite = "outbox_write"
	roleDelivery    = "delivery"
	actionKind      = "action_rule"
)

// countedRole is whether a cost row of kind and role is in the kind's price.
func countedRole(kind, role string) bool {
	if kind == actionKind {
		return role == roleOutboxWrite || role == roleDelivery
	}
	return role == "evaluation" || role == "claim_overhead"
}

// windowClasses are the classes of a rule's window the table prices a kind by.
var windowClasses = []string{"none", "short", "long"}

type windowKey struct{ kind, class string }

// cost is the sum of a kind's (or a kind in a window class's) rows. The server's CPU and the
// I/O are summed only while every row carries them: one missing makes the
// sum missing, never a partial figure.
type cost struct {
	evals, stmts, db, wall, wal, cpu, pgCPU, io float64
	hasCPU, hasPG, hasIO                        bool
	rows                                        int
	allCPU, allPG, allIO                        bool
}

func newCost() *cost { return &cost{allCPU: true, allPG: true, allIO: true} }

// combine is the sum of the costs given, nil when none is: the calc tick's
// row is its two calc kinds' together, a rule evaluated on the tick whatever
// its owner.
func combine(xs ...*cost) *cost {
	var out *cost
	for _, x := range xs {
		if x == nil {
			continue
		}
		if out == nil {
			out = newCost()
		}
		out.evals += x.evals
		out.stmts += x.stmts
		out.db += x.db
		out.wall += x.wall
		out.wal += x.wal
		out.cpu += x.cpu
		out.pgCPU += x.pgCPU
		out.io += x.io
		out.rows += x.rows
		out.hasCPU, out.hasPG, out.hasIO = out.hasCPU || x.hasCPU, out.hasPG || x.hasPG, out.hasIO || x.hasIO
		out.allCPU, out.allPG, out.allIO = out.allCPU && x.allCPU, out.allPG && x.allPG, out.allIO && x.allIO
	}
	return out
}

func (x *cost) add(stmts, db, wal float64, cpu, pgCPU, io *float64) {
	x.stmts += stmts
	x.db += db
	x.wal += wal
	x.rows++
	if cpu != nil {
		x.cpu += *cpu
		x.hasCPU = true
	} else {
		x.allCPU = false
	}
	if pgCPU != nil {
		x.pgCPU += *pgCPU
		x.hasPG = true
	} else {
		x.allPG = false
	}
	if io != nil {
		x.io += *io
		x.hasIO = true
	} else {
		x.allIO = false
	}
}

// operationRow is one row of the table for a kind (and window class, when
// set) from its summed costs, every figure missing with the reason when the
// bench did not produce it.
func operationRow(kind, class string, x *cost, source, run string) capacity.OperationRow {
	row := capacity.OperationRow{Kind: kind, WindowClass: class}
	if x == nil || x.evals == 0 {
		why := "no evaluation row for this kind in the bench report"
		if class != "" {
			why = "no evaluation of a rule of the " + class + " window class in the bench report"
		}
		if run == "" {
			why = "needs a bench run of the production pipeline"
		}
		if kind == actionKind {
			why = "no action rows in the bench report; rerun the bench with action rules bound (#3354)"
		}
		if kind == capacity.SampleLandingKind {
			why = "no landing row, or no samples counted, in the bench report's production run"
			if run == "" {
				why = "needs a bench run of the production pipeline"
			}
		}
		row.Statements, row.WALBytes, row.DBMs, row.WallMs = missing(why), missing(why), missing(why), missing(why)
		row.Millicores, row.IOBytes = missing(why), missing(why)
		return row
	}
	row.Statements = calibrated(x.stmts/x.evals, source, run)
	switch kind {
	case capacity.SampleLandingKind:
		row.Statements.Note = "per landed sample: the landing rows over the samples the stream landed"
		row.WallMs.Note = "the ingest phase's wall time over the samples it landed"
	case capacity.CalcTickKind:
		row.Statements.Note = "per calc rule evaluated on the calc tick, its claim included: the component and system calc rows together"
	}
	if kind == actionKind {
		row.Statements.Note = "per action row queued: the alarm transition's outbox write and, for a row that is delivered by a send (a webhook), the worker's delivery of it; the worker's idle passes are not per action"
	}
	row.WALBytes = calibrated(x.wal/x.evals, source, run)
	row.DBMs = calibrated(x.db/x.evals, source, run)
	row.WallMs = calibrated(x.wall/x.evals, source, run)
	// Millicores are CPU milliseconds an evaluation takes (one a second is
	// that many thousandths of a core): the evaluator's and the server's.
	switch {
	case !x.hasCPU || !x.allCPU:
		row.Millicores = missing("the bench run measured no CPU per evaluation for this kind; rerun the bench (#3353)")
	case x.hasPG && x.allPG:
		row.Millicores = calibrated((x.cpu+x.pgCPU)/x.evals, source, run)
	default:
		row.Millicores = calibrated(x.cpu/x.evals, source, run)
		row.Millicores.Note = "the evaluator process only: the server's processes were not visible to the bench host (a container or another host), so its CPU is not in this figure"
	}
	if x.hasIO && x.allIO {
		row.IOBytes = calibrated(x.io/x.evals, source, run)
	} else {
		row.IOBytes = missing("the bench run read no pg_stat_io for this kind; rerun the bench (#3353)")
	}
	return row
}

func addDrivers(cs *classes, src NamedBytes) error {
	var dc driverCost
	if err := json.Unmarshal(src.Data, &dc); err != nil {
		return fmt.Errorf("%s: %w", src.Path, err)
	}
	cc := cs.of(dc.Host.CPU, dc.Host.Cores, dc.Host.MemoryGiB)
	run := "build " + dc.Build + " " + dc.Date
	for _, k := range dc.Kinds {
		name := k.Kind
		if k.Interval != "" {
			name += "/" + k.Interval
		}
		op := capacity.OperationRow{Kind: "driver_poll/" + name}
		const dbNA = "a poll writes nothing itself; its samples are priced by the landing rows"
		op.Statements, op.WALBytes, op.IOBytes = notApplicable(dbNA), notApplicable(dbNA), notApplicable(dbNA)
		op.DBMs, op.WallMs = notApplicable(dbNA), notApplicable(dbNA)
		ent := capacity.EntityRow{Entity: "driver_task/" + name}
		if k.CPUPerRunMs != nil && k.CPUPerRunMs.N > 0 {
			op.Millicores = calibrated(k.CPUPerRunMs.Median, src.Path, run)
		} else {
			op.Millicores = missing("the driver sweep has no CPU figure for this kind")
		}
		if k.MemoryPerTask != nil && k.MemoryPerTask.N > 0 {
			ent.RAMBytes = calibrated(k.MemoryPerTask.Median*1024, src.Path, run)
		} else {
			ent.RAMBytes = missing("the driver sweep has no memory figure for this kind")
		}
		cc.Operations = append(cc.Operations, op)
		cc.Entities = append(cc.Entities, ent)
	}
	return nil
}

func addBaseline(cs *classes, src NamedBytes) error {
	var b baseline
	if err := json.Unmarshal(src.Data, &b); err != nil {
		return fmt.Errorf("%s: %w", src.Path, err)
	}
	cc := cs.of(b.Host.CPU, b.Host.Cores, b.Host.MemoryGiB)
	tag := b.Inputs.Scenario + "-" + b.Inputs.Size
	run := tag + " build " + b.Host.Build
	fig := func(name string) (float64, bool) {
		for _, f := range b.Figures {
			if f.Name == name {
				return f.Median, true
			}
		}
		return 0, false
	}
	growth := missing("the baseline holds no database growth figure")
	if v, ok := fig("database_bytes_per_day_per_system"); ok {
		growth = calibrated(v, src.Path, run)
	}
	landing := capacity.OperationRow{Kind: "sample_landing/" + tag,
		Millicores: missing("the baseline reports server CPU for the whole fleet, not per sample"),
		Statements: missing("the baseline holds no statements per sample"),
		IOBytes:    missing("the baseline holds no I/O per sample"),
		DBMs:       notApplicable("not reported per sample"), WallMs: notApplicable("not reported per sample"),
		WALBytes: missing("the baseline holds no WAL per sample")}
	if v, ok := fig("wal_bytes_per_sample"); ok {
		landing.WALBytes = calibrated(v, src.Path, run)
	}
	cc.Operations = append(cc.Operations, landing)
	cc.Retention = append(cc.Retention, capacity.RetentionRow{Kind: "database_growth_per_system/" + tag, BytesPerDay: growth})
	return nil
}

// dialRows are the operations the bench's dials price (#3391), each read as
// the slope of the server's cost against the dial's rate over its steps: a
// line landed on the events lane (event_line), which the model prices beside
// the samples, and one more sample that changes (value_change), which it
// does not price on its own, since a change costs its landing and the
// evaluations it sets off, priced by their own rows already. The other dials
// (cadence, rules_per_key, window_share, system_rules, burst) add work the
// cost run's rows price already; their steps say where the bench breaks, not
// a second price.
var dialRows = []struct {
	kind, dial string
	rate       func(s workStep) float64
}{
	{capacity.EventLineKind, "events", func(s workStep) float64 { return s.EventLinesPerS }},
	{capacity.ValueChangeKind, "change_every", func(s workStep) float64 { return s.ChangesPerS }},
}

type workStep = struct {
	Held                bool               `json:"held"`
	Failed              string             `json:"failed"`
	ChangesPerS         float64            `json:"changes_per_s"`
	EventLinesPerS      float64            `json:"event_lines_per_s"`
	DBMsPerS            map[string]float64 `json:"db_ms_per_s"`
	EvaluatorMillicores float64            `json:"evaluator_millicores"`
}

// addDials adds the dials' operation rows (dialRows): the slope of the
// production candidate's CPU (the bench process's, the server's share) and
// database time against the kind's rate over its dial's steps that held, on
// one replica, from the latest capacity run that stepped the dial. A row is
// the unit the cost run's rows are in: CPU milliseconds and database
// milliseconds per item. A dial with no run yet leaves its row missing with
// the run that fills it; a dial measures no statements, WAL or I/O per item,
// nor one item's wall time.
func addDials(cs *classes, src NamedBytes) error {
	var eb workBench
	if err := json.Unmarshal(src.Data, &eb); err != nil {
		return fmt.Errorf("%s: %w", src.Path, err)
	}
	cc := cs.of(eb.HostClass.CPU, eb.HostClass.Cores, eb.HostClass.MemoryGiB)
	type found struct {
		date string
		run  string
		res  capacityResult
	}
	latest := map[string]found{}
	for _, s := range eb.Sections {
		if !s.Measurement {
			continue
		}
		for _, r := range s.Runs {
			if !r.Measurement {
				continue
			}
			for _, res := range r.Capacity {
				if res.Dial == "" || res.Candidate != productionCandidate || res.Replicas != 1 || r.Date < latest[res.Dial].date {
					continue
				}
				latest[res.Dial] = found{r.Date, s.ID + " " + r.Date + " " + res.Candidate + " " + res.Dial + " dial", res}
			}
		}
	}
	const na = "a dial measures CPU and database time a second, not per-item statements, WAL, I/O or wall time"
	for _, w := range dialRows {
		row := capacity.OperationRow{Kind: w.kind, Statements: notApplicable(na), WALBytes: notApplicable(na),
			IOBytes: notApplicable(na), WallMs: notApplicable(na)}
		f, ok := latest[w.dial]
		if !ok {
			why := "needs a capacity run over the " + w.dial + " dial (-capacity-dial " + w.dial + "=...) (#3391)"
			row.Millicores, row.DBMs = missing(why), missing(why)
			cc.Operations = append(cc.Operations, row)
			continue
		}
		var cpu, db []capacity.RatePoint
		for _, st := range f.res.Steps {
			if !st.Held || st.Failed != "" {
				continue
			}
			var dbms float64
			for _, v := range st.DBMsPerS {
				dbms += v
			}
			cpu = append(cpu, capacity.RatePoint{Rate: w.rate(st), Cost: st.EvaluatorMillicores})
			db = append(db, capacity.RatePoint{Rate: w.rate(st), Cost: dbms})
		}
		const flat = "the dial's steps that held show no rise in cost against the rate"
		if v, ok := capacity.SlopeOf(cpu); ok {
			row.Millicores = calibrated(v, src.Path, f.run)
		} else {
			row.Millicores = missing(flat)
		}
		if v, ok := capacity.SlopeOf(db); ok {
			row.DBMs = calibrated(v, src.Path, f.run)
		} else {
			row.DBMs = missing(flat)
		}
		cc.Operations = append(cc.Operations, row)
	}
	return nil
}

// GenerateStandardLoads builds standardloads.json: each standard's estimated
// load (capacity.EstimateStandard), named as the variant variants says it is,
// the references marked. A reference names a standard or its variant. A
// standard's facts do not say how often its rules open or clear a mark, so
// its transitions are share (each event kind's transitions per evaluation,
// measured on the bench) times its evaluations, marked so (#3391); a zero
// share leaves them unknown. A standard own names (the bench ran a fleet of
// it) takes its own share instead, marked as counted on the bench (#3454):
// how often a rule changes a mark is the standard's, not the synthetic
// fleet's. The same shapes give the same bytes.
func GenerateStandardLoads(scenario string, shapes []capacity.StandardShape, variants map[string]string, references []string, share capacity.KindRates, own map[string]capacity.KindRates, polls map[string][]capacity.PollLoad) ([]byte, error) {
	f := capacity.StandardLoadFile{GeneratedBy: capacity.StandardLoadsGeneratedBy, Scenario: scenario, Standards: []capacity.StandardLoad{}}
	names := func(s capacity.StandardLoad) []string { return []string{s.Name, s.Variant} }
	for _, s := range shapes {
		load := capacity.EstimateStandard(s)
		if o, ok := own[s.Name]; ok && o.Total() > 0 {
			load = load.WithTransitionShare(o)
			load.TransitionsFrom = capacity.TransitionsBench
		} else if share.Total() > 0 {
			load = load.WithTransitionShare(share)
		}
		l := capacity.StandardLoad{Name: s.Name, Slots: len(s.Slots), Load: roundLoad(load), Polls: roundPolls(polls[s.Name])}
		if v := variants[s.Name]; v != s.Name {
			l.Variant = v
		}
		l.Reference = slices.ContainsFunc(references, func(r string) bool { return r != "" && slices.Contains(names(l), r) })
		f.Standards = append(f.Standards, l)
	}
	for _, r := range references {
		if !slices.ContainsFunc(f.Standards, func(s capacity.StandardLoad) bool { return slices.Contains(names(s), r) }) {
			return nil, fmt.Errorf("capacitygen: reference standard %q has no shape", r)
		}
	}
	return f.JSON()
}

// roundPolls rounds each poll's rates to a millionth, as roundLoad does.
func roundPolls(in []capacity.PollLoad) []capacity.PollLoad {
	var out []capacity.PollLoad
	for _, p := range in {
		p.PollsPerS, p.SamplesPerS = math.Round(p.PollsPerS*1e6)/1e6, math.Round(p.SamplesPerS*1e6)/1e6
		out = append(out, p)
	}
	return out
}

// roundLoad rounds each rate to a millionth, so the file does not carry the
// float noise of summing thirtieths.
func roundLoad(l capacity.SystemLoad) capacity.SystemLoad {
	r := func(v float64) float64 { return math.Round(v*1e6) / 1e6 }
	k := func(x capacity.KindRates) capacity.KindRates {
		return capacity.KindRates{ComponentEvent: r(x.ComponentEvent), SystemEvent: r(x.SystemEvent), ComponentCalc: r(x.ComponentCalc), SystemCalc: r(x.SystemCalc)}
	}
	return capacity.SystemLoad{SamplesPerS: r(l.SamplesPerS), ChangesPerS: r(l.ChangesPerS), EventRuleEvalsPerS: r(l.EventRuleEvalsPerS),
		CalcEvalsPerS: r(l.CalcEvalsPerS), WindowEvalsPerS: r(l.WindowEvalsPerS), EventLinesPerS: r(l.EventLinesPerS),
		EvaluationsByKind: k(l.EvaluationsByKind), TransitionsByKind: k(l.TransitionsByKind), TransitionsFrom: l.TransitionsFrom}
}
