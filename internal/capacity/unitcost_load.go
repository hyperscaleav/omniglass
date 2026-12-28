package capacity

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
)

// NotApplicable marks a figure that does not exist for a row (a driver poll
// writes nothing itself; its samples are priced by the landing rows). It is a
// third CostState only in the unit-cost file: a figure that is not applicable
// is not missing.
const NotApplicable CostState = "not_applicable"

// UnitCostsGeneratedBy is the generated_by line of the committed file.
const UnitCostsGeneratedBy = "make gen (cmd/capacitygen)"

// Figure is one number of the unit-cost table with where it came from. A
// calibrated figure names its source file and run; a missing figure is 0 with
// a note saying what would fill it. Nothing in the table is a guess.
type Figure struct {
	Value  float64   `json:"value"`
	State  CostState `json:"state"`
	Source string    `json:"source,omitempty"`
	Run    string    `json:"run,omitempty"`
	Note   string    `json:"note,omitempty"`
}

// OperationRow is one priced operation: a rule kind's evaluation, a driver
// poll, a sample landing. DBMs is the bench's database time per evaluation,
// read by SizingFromFile; WallMs the time one holds its worker, a queue's
// service time (UnitCosts carries it when measured).
type OperationRow struct {
	Kind        string `json:"kind"`
	WindowClass string `json:"window_class,omitempty"`
	Millicores  Figure `json:"millicores"`
	Statements  Figure `json:"statements"`
	WALBytes    Figure `json:"wal_bytes"`
	IOBytes     Figure `json:"io_bytes"`
	DBMs        Figure `json:"db_ms"`
	WallMs      Figure `json:"wall_ms"`
}

// EntityRow is the memory one held entity occupies.
type EntityRow struct {
	Entity   string `json:"entity"`
	RAMBytes Figure `json:"ram_bytes"`
}

// RetentionRow is the disk one retained unit of a kind occupies per day.
type RetentionRow struct {
	Kind        string `json:"kind"`
	BytesPerDay Figure `json:"bytes_per_day"`
}

// BaseRow is a role's idle footprint: the memory and disk it holds before any
// load, the base the per-entity and per-sample costs add to.
type BaseRow struct {
	Role      string `json:"role"`
	RAMBytes  Figure `json:"ram_bytes"`
	DiskBytes Figure `json:"disk_bytes"`
}

// HostRecord is the machine a class of costs was measured on.
type HostRecord struct {
	Name     string `json:"name"`
	Cores    int    `json:"cores"`
	RAMBytes int64  `json:"ram_bytes"`
	Storage  string `json:"storage,omitempty"`
	// SpeedLoopNanos is one core's time for the fixed work SpeedLoopNanos
	// times, on this host: a server reads its per-core speed against it.
	SpeedLoopNanos float64 `json:"speed_loop_ns,omitempty"`
}

// RateRow is how often work of one kind arrives per system, measured by the
// bench on its fleet: what a size asks for when the install has no rate of
// its own to read.
type RateRow struct {
	// Kind is RateEvaluation (every rule evaluation the pipeline ran, after
	// it skipped the rules whose inputs had not changed) or
	// RateCalcEvaluation (the calc rules' share of them) or RateSample (the
	// samples a second one system lands).
	Kind               string `json:"kind"`
	PerSystemPerSecond Figure `json:"per_system_per_second"`
}

// The kinds of RateRow.
const (
	RateEvaluation     = "evaluation"
	RateCalcEvaluation = "calc_evaluation"
	RateSample         = "sample"
)

// ClassCosts is the cost table for one host class.
type ClassCosts struct {
	Host       HostRecord     `json:"host"`
	Operations []OperationRow `json:"operations"`
	Entities   []EntityRow    `json:"entities"`
	Retention  []RetentionRow `json:"retention"`
	Bases      []BaseRow      `json:"bases"`
	Rates      []RateRow      `json:"rates,omitempty"`
	// Queues are the queues the bench drives flat out: each one's measured
	// maximum by fleet size and its measured target.
	Queues []QueueRow `json:"queues,omitempty"`
	// PhaseModel is the per-phase cost model fitted on the bench's
	// standards campaign (#3619), with its held-out result. It is absent
	// when the bench has no standards section.
	PhaseModel *PhaseModel `json:"phase_model,omitempty"`
}

// PhaseModel is the per-phase cost model as fitted (#3619): each phase's
// terms and their cost, where the costs came from, and how well they
// forecast standards they were not fitted on. A reader prices a fleet with
// it instead of fitting again.
type PhaseModel struct {
	Source  PhaseModelSource  `json:"source"`
	Phases  []PhaseModelPhase `json:"phases"`
	HeldOut PhaseModelHeldOut `json:"held_out"`
	// RateBounds are the lowest and highest rates of each kind of key in the
	// benched catalog (RateBoundsOf): the range an install's estimate reads
	// until its own rates are measured. Absent when the catalog was not read.
	RateBounds []RateBound `json:"rate_bounds,omitempty"`
	// CurrentEvaluatorHash is the hash of the evaluator's code in the tree
	// the table was generated in (#3620), empty when it could not be read.
	CurrentEvaluatorHash string `json:"current_evaluator_hash"`
	// MeasuredOnCurrentEvaluator is whether the runs the model was fitted on
	// measured that same code. When it is false the costs are of older code,
	// so the forecast they price is hidden as stale (EvaluationGate) until
	// the runs are measured again; make gen and CI still run.
	MeasuredOnCurrentEvaluator bool `json:"measured_on_current_evaluator"`
}

// PhaseModelSource is what the model was fitted on: a bench file's section,
// its runs' dates, the builds they ran, the standards they were built to and
// the one left out of every fit.
type PhaseModelSource struct {
	File                string       `json:"file"`
	Section             string       `json:"section"`
	Runs                int          `json:"runs"`
	Dates               []string     `json:"dates"`
	Builds              []BenchBuild `json:"builds"`
	Standards           []string     `json:"standards"`
	NeverFittedStandard string       `json:"never_fitted_standard"`
}

// BenchBuild is the build a bench run measured: its commit and the hash and
// file count of the evaluator's code.
type BenchBuild struct {
	Commit         string `json:"commit"`
	EvaluatorHash  string `json:"evaluator_hash"`
	EvaluatorFiles int    `json:"evaluator_files"`
}

// PhaseModelPhase is one phase's cost: a pass with nothing to do, and each
// term of its form with its fitted cost.
type PhaseModelPhase struct {
	Phase         string  `json:"phase"`
	IdleMsPerPass float64 `json:"idle_ms_per_pass"`
	// PassesPerS is the fewest and most passes a second the phase ran on
	// the steps fitted (PassBounds): a price reads the fewest at the low end
	// of its range and the most at the high.
	PassesPerS PhaseModelPasses `json:"passes_per_s"`
	Terms      []PhaseModelTerm `json:"terms"`
}

// PhaseModelTerm is one term (named as Term.String names it) and its cost in
// milliseconds per unit.
type PhaseModelTerm struct {
	Term      string  `json:"term"`
	MsPerUnit float64 `json:"ms_per_unit"`
}

// PhaseModelHeldOut is the held-out test's result and its verdict: proven,
// or unproven with the first reason why.
type PhaseModelHeldOut struct {
	Verdict      string         `json:"verdict"`
	Reason       string         `json:"reason,omitempty"`
	BandSteps    int            `json:"band_steps"`
	BandPassed   int            `json:"band_passed"`
	BelowSteps   int            `json:"below_steps"`
	BelowPassed  int            `json:"below_passed"`
	MinBandRatio float64        `json:"min_band_ratio"`
	MaxBandRatio float64        `json:"max_band_ratio"`
	Gate         PhaseModelGate `json:"gate"`
}

// PhaseModelGate is the gate the verdict was reached by, so a reader can
// tell when the gate in the code has moved since.
type PhaseModelGate struct {
	BandLowBusy             float64 `json:"band_low_busy"`
	BandHighBusy            float64 `json:"band_high_busy"`
	LowRatio                float64 `json:"low_ratio"`
	HighRatio               float64 `json:"high_ratio"`
	BelowPoints             float64 `json:"below_points"`
	MinBandStepsPerStandard int     `json:"min_band_steps_per_standard"`
}

func (m PhaseModel) check() error {
	switch m.HeldOut.Verdict {
	case VerdictProven:
		if m.HeldOut.Reason != "" {
			return errors.New("a proven model has no reason")
		}
	case VerdictUnproven:
		if m.HeldOut.Reason == "" {
			return errors.New("an unproven model says why")
		}
	default:
		return fmt.Errorf("unknown verdict %q", m.HeldOut.Verdict)
	}
	for _, p := range m.Phases {
		if p.PassesPerS.Low < 0 || p.PassesPerS.Low > p.PassesPerS.High {
			return fmt.Errorf("phase %s: passes a second low %v above high %v", p.Phase, p.PassesPerS.Low, p.PassesPerS.High)
		}
	}
	for _, b := range m.RateBounds {
		lo, hi := b.Low, b.High
		if lo.SamplesPerS > hi.SamplesPerS || lo.ChangesPerS > hi.ChangesPerS || lo.FaultsPerS > hi.FaultsPerS || lo.FaultS > hi.FaultS {
			return fmt.Errorf("rate bound %s (faulted %v): a low above its high", b.Lane, b.Faulted)
		}
	}
	return nil
}

// QueueRow is one queue's measured capacity (#3281, #3353): the most it
// completes a second, flat out, at each fleet size the bench ran, and its
// target, the busiest the bench's capacity steps ran it while its p99 delay
// met its deadline. A queue with no target measured reads FallbackTarget, a
// hand-picked figure, and its Target is missing with the reason.
type QueueRow struct {
	// Queue is the model's queue: evaluation (the evaluation pipeline as a
	// whole, its calc tick and sweep included), ingest or database_pool.
	Queue string `json:"queue"`
	// Unit is what one item is: evaluations, samples or database seconds.
	Unit string `json:"unit"`
	// Max is the most the bench saw the queue complete a second when it
	// drove it flat out, by fleet size: the check the model's 100 percent,
	// from its units, is held to.
	Max []MaxRow `json:"max_per_second"`
	// Steps are the bench's capacity steps as this queue saw them: its
	// utilization there and whether its delay met its deadline. Target is
	// read from them.
	Steps          []StepRow `json:"steps"`
	Target         Figure    `json:"target"`
	FallbackTarget float64   `json:"fallback_target"`
	// Note says, when nothing is measured, which bench run fills the row.
	Note string `json:"note,omitempty"`
}

// StepRow is one capacity step as a queue saw it: the model's utilization
// at the step's fleet on the bench's host, its p99 delay over its deadline
// (0 when the step did not record it), and whether it met it.
type StepRow struct {
	Systems     int     `json:"systems"`
	Utilization float64 `json:"utilization"`
	DelayRatio  float64 `json:"delay_ratio"`
	Met         bool    `json:"met"`
	// Phase is what the step's delay was read from (calc_tick, sweep,
	// ingest): for a step that fell late, what made it late.
	Phase string `json:"phase,omitempty"`
	// CostFactor is, for a resource (the database's time, the server's
	// CPU), what the step measured over what the unit costs price at its
	// fleet; 0 when not read.
	CostFactor float64 `json:"cost_factor,omitempty"`
}

// MaxRow is a queue's maximum at one fleet size. Reached is false when no
// level of the drive made its backlog grow: the queue does at least this.
type MaxRow struct {
	Systems   int    `json:"systems"`
	PerSecond Figure `json:"per_second"`
	Reached   bool   `json:"reached"`
}

// UnitCostFile is docs/src/generated/unitcosts.json.
type UnitCostFile struct {
	GeneratedBy string       `json:"generated_by"`
	Classes     []ClassCosts `json:"classes"`
}

// JSON renders the file the way the generator writes it: indented, with a
// trailing newline.
func (f UnitCostFile) JSON() ([]byte, error) {
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// ParseUnitCosts reads the generated file, refusing an unknown field and a
// figure that breaks the table's rules: a calibrated figure names its source
// and run, a missing or not-applicable figure is 0.
func ParseUnitCosts(b []byte) (UnitCostFile, error) {
	var f UnitCostFile
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&f); err != nil {
		return UnitCostFile{}, fmt.Errorf("parse unit costs: %w", err)
	}
	if len(f.Classes) == 0 {
		return UnitCostFile{}, errors.New("parse unit costs: no host class")
	}
	for _, c := range f.Classes {
		for _, o := range c.Operations {
			for name, fig := range map[string]Figure{"millicores": o.Millicores, "statements": o.Statements,
				"wal_bytes": o.WALBytes, "io_bytes": o.IOBytes, "db_ms": o.DBMs, "wall_ms": o.WallMs} {
				if err := fig.check(); err != nil {
					return UnitCostFile{}, fmt.Errorf("parse unit costs: %s %s %s: %w", c.Host.Name, o.Kind, name, err)
				}
			}
		}
		for _, e := range c.Entities {
			if err := e.RAMBytes.check(); err != nil {
				return UnitCostFile{}, fmt.Errorf("parse unit costs: %s %s: %w", c.Host.Name, e.Entity, err)
			}
		}
		for _, r := range c.Retention {
			if err := r.BytesPerDay.check(); err != nil {
				return UnitCostFile{}, fmt.Errorf("parse unit costs: %s %s: %w", c.Host.Name, r.Kind, err)
			}
		}
		for _, r := range c.Rates {
			if err := r.PerSystemPerSecond.check(); err != nil {
				return UnitCostFile{}, fmt.Errorf("parse unit costs: %s rate %s: %w", c.Host.Name, r.Kind, err)
			}
		}
		for _, qr := range c.Queues {
			if err := qr.Target.check(); err != nil {
				return UnitCostFile{}, fmt.Errorf("parse unit costs: %s queue %s target: %w", c.Host.Name, qr.Queue, err)
			}
			for _, m := range qr.Max {
				if err := m.PerSecond.check(); err != nil {
					return UnitCostFile{}, fmt.Errorf("parse unit costs: %s queue %s at %d systems: %w", c.Host.Name, qr.Queue, m.Systems, err)
				}
			}
		}
		if c.PhaseModel != nil {
			if err := c.PhaseModel.check(); err != nil {
				return UnitCostFile{}, fmt.Errorf("parse unit costs: %s phase model: %w", c.Host.Name, err)
			}
		}
		for _, b := range c.Bases {
			for name, fig := range map[string]Figure{"ram_bytes": b.RAMBytes, "disk_bytes": b.DiskBytes} {
				if err := fig.check(); err != nil {
					return UnitCostFile{}, fmt.Errorf("parse unit costs: %s base %s %s: %w", c.Host.Name, b.Role, name, err)
				}
			}
		}
	}
	return f, nil
}

func (f Figure) check() error {
	switch f.State {
	case Calibrated:
		if f.Source == "" || f.Run == "" {
			return errors.New("a calibrated figure names its source and run")
		}
	case Missing, NotApplicable:
		if f.Value != 0 {
			return fmt.Errorf("a %s figure is 0, not %v", f.State, f.Value)
		}
	default:
		return fmt.Errorf("unknown state %q", f.State)
	}
	return nil
}

// settled is whether a figure leaves a row usable: calibrated, or not a
// figure the row has.
func (f Figure) settled() bool { return f.State == Calibrated || f.State == NotApplicable }

// UnitCosts is the class's table in the model's types. A row is Calibrated
// only when every figure the row has is calibrated; otherwise it is Missing
// and its numbers are 0, never partial. The per-figure states stay on the
// file's rows for a reader that wants the figures that do exist.
func (c ClassCosts) UnitCosts() UnitCosts {
	host := HostClass{Name: c.Host.Name, Cores: c.Host.Cores, RAMBytes: c.Host.RAMBytes, Storage: c.Host.Storage}
	var out UnitCosts
	for _, o := range c.Operations {
		row := OperationCost{Kind: o.Kind, WindowClass: o.WindowClass, State: Missing, Host: host}
		if o.Millicores.settled() && o.Statements.settled() && o.WALBytes.settled() && o.IOBytes.settled() {
			row.State = Calibrated
			row.Millicores, row.Statements, row.WALBytes, row.IOBytes =
				o.Millicores.Value, o.Statements.Value, o.WALBytes.Value, o.IOBytes.Value
			if o.WallMs.State == Calibrated {
				row.WallMs = o.WallMs.Value
			}
		}
		out.Operations = append(out.Operations, row)
	}
	for _, e := range c.Entities {
		row := EntityCost{Entity: e.Entity, State: Missing, Host: host}
		if e.RAMBytes.State == Calibrated {
			row.State, row.RAMBytes = Calibrated, e.RAMBytes.Value
		}
		out.Entities = append(out.Entities, row)
	}
	for _, r := range c.Retention {
		row := RetentionCost{Kind: r.Kind, State: Missing, Host: host}
		if r.BytesPerDay.State == Calibrated {
			row.State, row.BytesPerDay = Calibrated, r.BytesPerDay.Value
		}
		out.Retention = append(out.Retention, row)
	}
	return out
}
