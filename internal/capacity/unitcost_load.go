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

// RateEvaluationKind is the kind of the RateRow of one rule kind's share of
// the evaluations a second per system ("evaluation:component_event").
func RateEvaluationKind(kind string) string { return "evaluation:" + kind }

// RateTransitionKind is the kind of the RateRow of one event kind's
// transitions a second per system: its evaluations that open or clear a
// mark ("transition:component_event").
func RateTransitionKind(kind string) string { return "transition:" + kind }

// PipelineRow is the evaluation pipeline's costs split for its formula
// (#3391): each phase's passes a second and fixed time a pass, and each rule
// kind's time an evaluation and more a transition. The bench's steps are
// fitted for them; a figure the bench does not report is missing, its note
// naming the bench output that fills it.
type PipelineRow struct {
	Phases []PipelinePhaseRow `json:"phases"`
	Kinds  []PipelineKindRow  `json:"kinds"`
}

// PipelinePhaseRow is one phase (PipelinePhases): how many passes it runs a
// second, the time a pass takes whatever the fleet, and the time a pass
// takes for each system beyond its evaluations (the sweep's walk; not
// applicable to a phase whose per-system time is its evaluations).
type PipelinePhaseRow struct {
	Phase              string `json:"phase"`
	PassesPerSecond    Figure `json:"passes_per_second"`
	FixedMsPerPass     Figure `json:"fixed_ms_per_pass"`
	PerSystemMsPerPass Figure `json:"per_system_ms_per_pass"`
}

// PipelineKindRow is one rule kind: the time an evaluation that changes
// nothing takes, the time more one that opens or clears a mark takes, and
// the share of its evaluations that do on the bench's fleet (an event
// kind's; not applicable to a calc kind).
type PipelineKindRow struct {
	Kind            string `json:"kind"`
	EvaluationMs    Figure `json:"evaluation_ms"`
	TransitionMs    Figure `json:"transition_ms"`
	TransitionShare Figure `json:"transition_share"`
}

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
	// Pipeline is the evaluation pipeline's costs for its formula; nil on a
	// class the evaluation bench did not run on.
	Pipeline *PipelineRow `json:"pipeline,omitempty"`
	// EvaluatorCPU is the evaluator's CPU priced by sample and by rule kind
	// (#3454); nil on a class the evaluation bench did not run on.
	EvaluatorCPU *EvaluatorCPURow `json:"evaluator_cpu,omitempty"`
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
		if p := c.Pipeline; p != nil {
			for _, ph := range p.Phases {
				for name, fig := range map[string]Figure{"passes_per_second": ph.PassesPerSecond, "fixed_ms_per_pass": ph.FixedMsPerPass, "per_system_ms_per_pass": ph.PerSystemMsPerPass} {
					if err := fig.check(); err != nil {
						return UnitCostFile{}, fmt.Errorf("parse unit costs: %s pipeline %s %s: %w", c.Host.Name, ph.Phase, name, err)
					}
				}
			}
			for _, k := range p.Kinds {
				for name, fig := range map[string]Figure{"evaluation_ms": k.EvaluationMs, "transition_ms": k.TransitionMs, "transition_share": k.TransitionShare} {
					if err := fig.check(); err != nil {
						return UnitCostFile{}, fmt.Errorf("parse unit costs: %s pipeline %s %s: %w", c.Host.Name, k.Kind, name, err)
					}
				}
			}
		}
		if e := c.EvaluatorCPU; e != nil {
			if err := e.PerSampleMs.check(); err != nil {
				return UnitCostFile{}, fmt.Errorf("parse unit costs: %s evaluator_cpu per_sample_ms: %w", c.Host.Name, err)
			}
			for _, k := range e.Kinds {
				for name, fig := range map[string]Figure{"evaluation_ms": k.EvaluationMs, "transition_ms": k.TransitionMs} {
					if err := fig.check(); err != nil {
						return UnitCostFile{}, fmt.Errorf("parse unit costs: %s evaluator_cpu %s %s: %w", c.Host.Name, k.Kind, name, err)
					}
				}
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

// PipelineCosts is the row in the model's types. A phase is measured when
// its passes and its fixed time are, and its time per system is (or is not
// applicable); a kind when its evaluation time is, and its transition time
// is (or is not applicable). A missing figure leaves its phase or kind
// unmeasured, never partly read.
func (p PipelineRow) PipelineCosts() PipelineCosts {
	var out PipelineCosts
	for _, ph := range p.Phases {
		c := PhaseCost{Phase: ph.Phase}
		if ph.PassesPerSecond.State == Calibrated && ph.FixedMsPerPass.State == Calibrated && ph.PerSystemMsPerPass.settled() {
			c.PassesPerSecond, c.FixedMsPerPass, c.PerSystemMsPerPass, c.Measured =
				ph.PassesPerSecond.Value, ph.FixedMsPerPass.Value, ph.PerSystemMsPerPass.Value, true
		}
		out.Phases = append(out.Phases, c)
	}
	var share KindRates
	for _, k := range p.Kinds {
		c := KindCost{Kind: k.Kind}
		if k.EvaluationMs.State == Calibrated && k.TransitionMs.settled() {
			c.EvaluationMs, c.TransitionMs, c.Measured = k.EvaluationMs.Value, k.TransitionMs.Value, true
		}
		out.Kinds = append(out.Kinds, c)
		if k.TransitionShare.State == Calibrated {
			switch k.Kind {
			case KindComponentEvent:
				share.ComponentEvent = k.TransitionShare.Value
			case KindSystemEvent:
				share.SystemEvent = k.TransitionShare.Value
			}
		}
	}
	out.TransitionShare = share
	return out
}
