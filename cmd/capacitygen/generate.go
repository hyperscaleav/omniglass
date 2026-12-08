package main

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"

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

// evalKinds are the rule kinds the table prices, in order. action_rule has no
// bench row yet (#3354) and reads missing until it does.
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
			// Capacity are the capacity mode's results, a dial's steps among
			// them (#3391).
			Capacity   []capacityResult `json:"capacity"`
			Candidates []struct {
				Name  string `json:"name"`
				Costs []struct {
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
				Own *struct {
					EvalKeyMap *struct {
						BytesPerEntry float64 `json:"bytes_per_entry"`
					} `json:"eval_key_map"`
				} `json:"own"`
			} `json:"candidates"`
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

func (c *classes) of(cpu string, cores int, gib float64) *capacity.ClassCosts {
	g := int(math.Round(gib))
	name := fmt.Sprintf("%d cores, %d GiB, %s", cores, g, cpu)
	if cc, ok := c.by[name]; ok {
		return cc
	}
	// empty slices, not nil, so the file holds [] and a docs table maps it
	cc := &capacity.ClassCosts{Host: capacity.HostRecord{Name: name, Cores: cores, RAMBytes: int64(g) << 30},
		Operations: []capacity.OperationRow{}, Entities: []capacity.EntityRow{}, Retention: []capacity.RetentionRow{}, Work: []capacity.WorkRow{}}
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
	if err := addWork(cs, in.EvalBench); err != nil {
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
	return f.JSON()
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

	// The production candidate's costs, from the latest single-replica
	// measurement that ran it.
	sums := map[string]*cost{}
	windows := map[windowKey]*cost{}
	run := ""
	best := ""
	for _, s := range eb.Sections {
		if s.ID != "single_replica" || !s.Measurement {
			continue
		}
		for _, r := range s.Runs {
			if !r.Measurement || r.Date < best {
				continue
			}
			for _, c := range r.Candidates {
				if c.Name != productionCandidate {
					continue
				}
				best, run = r.Date, s.ID+" "+r.Date+" "+c.Name
				sums, windows = map[string]*cost{}, map[windowKey]*cost{}
				for _, k := range c.Costs {
					if k.Kind == "" || (k.Role != "evaluation" && k.Role != "claim_overhead") {
						continue
					}
					x := sums[k.Kind]
					if x == nil {
						x = newCost()
						sums[k.Kind] = x
					}
					// a kind's evaluations are counted on its evaluation rows
					// only: the claim overhead rows repeat them as a denominator.
					if k.Role == "evaluation" {
						x.evals += k.Evaluations
						x.wall += k.WallMs
					}
					x.add(k.Statements, k.DBMs, k.WALBytes, k.CPUMs, k.PGCPUMs, k.IOBytes)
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
	for _, kind := range evalKinds {
		cc.Operations = append(cc.Operations, operationRow(kind, "", sums[kind], src.Path, run))
		if kind == "action_rule" {
			continue
		}
		for _, class := range windowClasses {
			cc.Operations = append(cc.Operations, operationRow(kind, class, windows[windowKey{kind, class}], src.Path, run))
		}
	}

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
	return nil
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
		if kind == "action_rule" {
			why = "action rules are not benched yet (#3354)"
		}
		row.Statements, row.WALBytes, row.DBMs, row.WallMs = missing(why), missing(why), missing(why), missing(why)
		row.Millicores, row.IOBytes = missing(why), missing(why)
		return row
	}
	row.Statements = calibrated(x.stmts/x.evals, source, run)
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
	for _, k := range []string{"metric_sample", "property_sample"} {
		if !hasRetention(cc, k) {
			cc.Retention = append(cc.Retention, capacity.RetentionRow{Kind: k,
				BytesPerDay: missing("no bench prices one " + strings.TrimSuffix(k, "_sample") + " sample's disk per day")})
		}
	}
	return nil
}

func hasRetention(c *capacity.ClassCosts, kind string) bool {
	for _, r := range c.Retention {
		if r.Kind == kind {
			return true
		}
	}
	return false
}

// workDials are the bench dial each kind of work's unit cost is read from
// (#3391), with the step rate it is the slope against. A calc evaluation has
// no dial of its own (rules per key copies event and calc rules together), so
// it is read from the per-evaluation cost rows of the calc kinds instead.
var workDials = []struct {
	kind, dial string
	rate       func(s workStep) float64
}{
	{capacity.WorkSample, "cadence", func(s workStep) float64 { return s.SamplesPerS }},
	{capacity.WorkChange, "change_every", func(s workStep) float64 { return s.ChangesPerS }},
	{capacity.WorkEventRuleEval, "system_rules", func(s workStep) float64 { return s.EvalsPerS }},
	{capacity.WorkCalcEval, "", nil},
	{capacity.WorkWindowEval, "window_share", func(s workStep) float64 { return s.WindowEvalsPerS }},
	{capacity.WorkEventLine, "events", func(s workStep) float64 { return s.EventLinesPerS }},
}

type workStep = struct {
	Held                bool               `json:"held"`
	Failed              string             `json:"failed"`
	SamplesPerS         float64            `json:"samples_per_s"`
	EvalsPerS           float64            `json:"evaluations_per_s"`
	ChangesPerS         float64            `json:"changes_per_s"`
	WindowEvalsPerS     float64            `json:"window_evaluations_per_s"`
	EventLinesPerS      float64            `json:"event_lines_per_s"`
	DBMsPerS            map[string]float64 `json:"db_ms_per_s"`
	EvaluatorMillicores float64            `json:"evaluator_millicores"`
	PostgresMillicores  *float64           `json:"postgres_millicores"`
}

// addWork adds the cost per unit of each kind of work (after addEval, whose
// calc rows it reads): the slope of the
// production candidate's CPU and database time against the kind's rate over
// its dial's steps that held, on one replica, from the latest capacity run
// that stepped the dial. A report with no dial run yet leaves every kind
// missing with what would fill it.
func addWork(cs *classes, src NamedBytes) error {
	var eb evalBench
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
				latest[res.Dial] = found{r.Date, s.ID + " " + r.Date + " " + res.Candidate + " " + res.Dial, res}
			}
		}
	}
	calc := calcWork(cc)
	for _, w := range workDials {
		if w.dial == "" {
			cc.Work = append(cc.Work, calc)
			continue
		}
		row := capacity.WorkRow{Kind: w.kind, Dial: w.dial}
		f, ok := latest[w.dial]
		if !ok {
			why := "needs a capacity run over the " + w.dial + " dial (-capacity-dial " + w.dial + "=...) (#3391)"
			row.Millicores, row.DBMs = missing(why), missing(why)
			cc.Work = append(cc.Work, row)
			continue
		}
		var cpu, db []capacity.RatePoint
		for _, st := range f.res.Steps {
			if !st.Held || st.Failed != "" {
				continue
			}
			mc := st.EvaluatorMillicores
			if st.PostgresMillicores != nil {
				mc += *st.PostgresMillicores
			}
			var dbms float64
			for _, v := range st.DBMsPerS {
				dbms += v
			}
			cpu = append(cpu, capacity.RatePoint{Rate: w.rate(st), Cost: mc})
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
		cc.Work = append(cc.Work, row)
	}
	return nil
}

// calcWork is a calc evaluation's cost from the operations rows addEval put
// on the class (component_calc and system_calc, whole), each measured per
// evaluation: the mean of the two.
func calcWork(cc *capacity.ClassCosts) capacity.WorkRow {
	row := capacity.WorkRow{Kind: capacity.WorkCalcEval}
	var mc, db []capacity.Figure
	for _, o := range cc.Operations {
		if o.WindowClass == "" && (o.Kind == "component_calc" || o.Kind == "system_calc") {
			mc, db = append(mc, o.Millicores), append(db, o.DBMs)
		}
	}
	row.Millicores, row.DBMs = meanFigure(mc), meanFigure(db)
	return row
}

// meanFigure is the mean of calibrated figures, citing the first's source
// and run; missing when any is.
func meanFigure(fs []capacity.Figure) capacity.Figure {
	if len(fs) == 0 {
		return missing("no calc evaluation row in the bench report")
	}
	var sum float64
	for _, f := range fs {
		if f.State != capacity.Calibrated {
			return missing("a calc kind's cost per evaluation is missing: " + f.Note)
		}
		sum += f.Value
	}
	out := calibrated(sum/float64(len(fs)), fs[0].Source, fs[0].Run+" component_calc and system_calc, per evaluation")
	return out
}

// GenerateStandardLoads builds standardloads.json: each standard's estimated
// load (capacity.EstimateStandard), named as the variant variants says it is,
// the references marked. A reference names a standard or its variant. The
// same shapes give the same bytes.
func GenerateStandardLoads(scenario string, shapes []capacity.StandardShape, variants map[string]string, references []string) ([]byte, error) {
	f := capacity.StandardLoadFile{GeneratedBy: capacity.StandardLoadsGeneratedBy, Scenario: scenario, Standards: []capacity.StandardLoad{}}
	names := func(s capacity.StandardLoad) []string { return []string{s.Name, s.Variant} }
	for _, s := range shapes {
		l := capacity.StandardLoad{Name: s.Name, Slots: len(s.Slots), Load: roundLoad(capacity.EstimateStandard(s))}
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

// roundLoad rounds each rate to a millionth, so the file does not carry the
// float noise of summing thirtieths.
func roundLoad(l capacity.SystemLoad) capacity.SystemLoad {
	r := func(v float64) float64 { return math.Round(v*1e6) / 1e6 }
	return capacity.SystemLoad{SamplesPerS: r(l.SamplesPerS), ChangesPerS: r(l.ChangesPerS), EventRuleEvalsPerS: r(l.EventRuleEvalsPerS),
		CalcEvalsPerS: r(l.CalcEvalsPerS), WindowEvalsPerS: r(l.WindowEvalsPerS), EventLinesPerS: r(l.EventLinesPerS)}
}
