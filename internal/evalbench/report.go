package evalbench

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/hyperscaleav/omniglass/internal/capacity"
	"github.com/hyperscaleav/omniglass/internal/statebench"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// Report is the whole run as the docs page reads it
// (docs/src/generated/eval-bench.json).
type Report struct {
	GeneratedBy string `json:"generated_by"`
	Date        string `json:"date"`
	// Measurement is true only for a run on the wall clock: a report from
	// the simulated clock is a development look, and the docs page refuses
	// to render it.
	Measurement bool `json:"measurement"`
	// DigestVersion is what the candidates' digests cover (DigestVersion);
	// digests of two versions are never compared.
	DigestVersion int         `json:"digest_version"`
	Host          Host        `json:"host"`
	Settings      Settings    `json:"settings"`
	Fleet         FleetReport `json:"fleet"`
	Candidates    []Candidate `json:"candidates"`
	// EntityRAM is the heap per entry of each structure the production
	// evaluator holds, built at the fleet's scale in this process.
	EntityRAM []storage.EntityRAM `json:"entity_ram,omitempty"`
	// Capacity is the capacity mode's result per candidate, set only by a
	// run given -capacity-steps (which holds no Candidates of its own).
	Capacity []CapacityResult `json:"capacity,omitempty"`
	// Saturation is the saturation mode's result per candidate, set only
	// by a run given -saturate-paces.
	Saturation  []SaturationResult `json:"saturation,omitempty"`
	Accounting  Overhead           `json:"accounting_overhead"`
	NotMeasured []Omission         `json:"not_measured"`
}

// Host is the hardware class the figures came from: a cost is exact only
// per class.
type Host struct {
	statebench.Host
	Postgres         string            `json:"postgres"`
	PostgresSettings map[string]string `json:"postgres_settings"`
	// CommitRoundTripMs is one single-row autocommit write's round trip
	// (p50): with a synchronous standby, the replication round trip is in it.
	CommitRoundTripMs float64 `json:"commit_round_trip_ms"`
	// Standby is set when the run named a standby.
	Standby *Standby `json:"standby,omitempty"`
	// SpeedLoopNanos is one core's time for the capacity model's fixed
	// timing work (capacity.SpeedLoopNanos): a server reads its own per-core
	// speed against it.
	SpeedLoopNanos float64 `json:"speed_loop_ns,omitempty"`
}

// Standby is the standby as the run read it.
type Standby struct {
	RoundTripMs float64 `json:"round_trip_ms"`
	InRecovery  bool    `json:"in_recovery"`
}

// Settings are the knobs one run used.
type Settings struct {
	Systems int `json:"systems"`
	// Clock is wall or sim (ClockWall, ClockSim).
	Clock string `json:"clock"`
	// SimSeconds is how long the measured stream ran, in seconds of the run's
	// clock, after WarmupSeconds of warm-up that no figure covers.
	SimSeconds    int `json:"stream_seconds"`
	WarmupSeconds int `json:"warmup_seconds"`
	// LongestSustainS is the longest sustain among the driven rules, which
	// the stream's fault hold is derived from.
	LongestSustainS float64      `json:"longest_sustain_s"`
	Speed           float64      `json:"speed"`
	BatchRows       int          `json:"batch_rows"`
	CalcEvery       int          `json:"calc_tick_every_s"`
	SweepEvery      int          `json:"sweep_every_s"`
	Stream          StreamConfig `json:"stream"`
	// Scenario is the shipped scenario the fleet was resolved from; a run
	// that names none ran the corporate one (#3391).
	Scenario string `json:"scenario,omitempty"`
	// Standard is the one standard every system of the fleet was made of,
	// empty for the scenario's mix (#3391).
	Standard string `json:"standard,omitempty"`
	// Estimate is the standard's estimated work a second per system
	// (capacity.EstimateStandard), the figures each candidate's PerSystem is
	// read beside (#3454); nil on a run of a scenario's mix.
	Estimate *capacity.SystemLoad `json:"standard_estimate,omitempty"`
	// Load is the run's load profile (#3391), every dial, on every run.
	Load      LoadProfile `json:"load_profile"`
	Replicas  int         `json:"replicas"`
	EvalBatch int         `json:"eval_batch"`
	DropWakes float64     `json:"drop_wakes_percent"`
	// Actions is whether the action rules were bound and the outbox worker
	// driven (#3354).
	Actions     bool     `json:"actions"`
	Connection  string   `json:"connection"`
	Candidates  []string `json:"candidates"`
	DrainLimitS int      `json:"drain_limit_s"`
	// CapacitySteps are the fleet sizes a capacity run stepped through.
	CapacitySteps []int `json:"capacity_steps,omitempty"`
	// CapacityDial and CapacityDialSteps are the dial a capacity run stepped
	// and its values (#3391).
	CapacityDial      string    `json:"capacity_dial,omitempty"`
	CapacityDialSteps []float64 `json:"capacity_dial_steps,omitempty"`
	// LandingSlots is how many batches a capacity run landed at once on each
	// replica: the server's count (#3560).
	LandingSlots int `json:"landing_slots,omitempty"`
	// SaturatePaces and SaturateSeconds are a saturation run's levels.
	SaturatePaces   []float64 `json:"saturate_paces,omitempty"`
	SaturateSeconds int       `json:"saturate_seconds,omitempty"`
}

// FleetReport is the fleet the run seeded and what it drives.
type FleetReport struct {
	Seed   FleetSeed `json:"seed"`
	Units  int       `json:"units"`
	Series int       `json:"series"`
	// Devices are the components the fleet's event lines land on (#3391).
	Devices     int                           `json:"devices"`
	BoundOwners map[storage.EvalKind]int      `json:"bound_owners"`
	Driven      map[storage.EvalKind][]string `json:"driven_rules"`
	Undriven    []Omission                    `json:"undriven_rules"`
}

// Candidate is one evaluator's run.
type Candidate struct {
	// Pool and DBWaits are the gateway pools' and the database sessions'
	// figures over the measured window (dbwindow.go); StatementTexts the
	// whole text of each statement shape the pipeline phases report, by hash.
	Pool           *PoolFigures      `json:"pool,omitempty"`
	DBWaits        *DBWaits          `json:"db_waits,omitempty"`
	StatementTexts map[string]string `json:"statement_texts,omitempty"`
	// probes are the saturation mode's readings a second, not reported.
	probes      []probePoint
	Name        string  `json:"name"`
	Replicas    int     `json:"replicas"`
	WallSeconds float64 `json:"wall_seconds"`
	// DrainSeconds is the wall time the ticks ran on after the stream,
	// waiting for the awaited outcomes.
	DrainSeconds float64 `json:"drain_seconds"`
	// SimulatedSeconds is, on the simulated clock, how many simulated
	// seconds the stream and the drain spanned: one a loop step, however
	// long the step took on the wall.
	SimulatedSeconds float64 `json:"simulated_seconds,omitempty"`
	// BehindPhases is, for each phase that started late, the furthest
	// behind its own schedule it started: ingest against its second, a tick
	// against its ticker's tick. BehindMaxS is the largest of them.
	BehindMaxS   float64            `json:"behind_max_s"`
	BehindPhases map[string]float64 `json:"behind_phases_s,omitempty"`
	Samples      int64              `json:"samples"`
	Batches      int                `json:"batches"`
	Refused      int                `json:"refused_groups"`
	SamplesPerS  float64            `json:"samples_per_s"`
	// Changes are the samples that carried a new value; EventLines the event
	// lines landed on the events lane (#3391). Each per second of the stream.
	Changes         int64   `json:"changes"`
	ChangesPerS     float64 `json:"changes_per_s"`
	EventLines      int64   `json:"event_lines,omitempty"`
	EventLinesPerS  float64 `json:"event_lines_per_s,omitempty"`
	WindowEvalsPerS float64 `json:"window_evaluations_per_s"`
	// Burst is a scripted burst as the outcomes saw it, on a run with one.
	Burst     *BurstFigures `json:"burst,omitempty"`
	EvalsPerS float64       `json:"evaluations_per_s"`
	// PerSystem is the run's work a second per system, by the kinds a
	// standard's estimate counts (#3454).
	PerSystem *SystemRates `json:"per_system,omitempty"`
	// PipelinePhases are the pipeline's phases and the sweep over the run
	// (#3391): passes, wall time and evaluations and transitions by kind.
	PipelinePhases []PipelinePhase `json:"pipeline_phases,omitempty"`
	// TickBusyShare and SweepBusyShare are the share of the measured window
	// (WallSeconds) the tick's phases and the sweep were busy, on the busiest
	// replica: never over 1. TickBusyAfterS and SweepBusyAfterS are the
	// seconds the same passes ran on after the window, in the drain.
	TickBusyShare   float64 `json:"tick_busy_share"`
	SweepBusyShare  float64 `json:"sweep_busy_share"`
	TickBusyAfterS  float64 `json:"tick_busy_after_s"`
	SweepBusyAfterS float64 `json:"sweep_busy_after_s"`
	// HostIsolation is the host's steal share and load over the window.
	HostIsolation
	// Backlogs are the pipeline's and ingest's backlogs over the stream,
	// read once a second on a capacity step, the burst left out; Lateness
	// is each kind's outcomes past their rules' sustains, against their
	// limits (#3454). Both are what a capacity step's verdict reads.
	Backlogs []StepBacklog  `json:"backlogs,omitempty"`
	Lateness []KindLateness `json:"lateness,omitempty"`
	// Stages are the outcomes' latencies split into stages, on a one-replica
	// run on the wall clock (stages.go).
	Stages      *StageReport `json:"stages,omitempty"`
	Ingest      Latency      `json:"ingest_latency"`
	CalcTickLag Latency      `json:"calc_tick_lag"`
	SweepLag    Latency      `json:"sweep_lag"`
	// SteadySweepLag is the sweeps outside a scripted burst (from its start
	// until its queue drained), and SweepBurst the burst's own; both nil
	// with no burst. The capacity verdict reads the steady state.
	SteadySweepLag *Latency    `json:"steady_sweep_lag,omitempty"`
	SweepBurst     *SweepBurst `json:"sweep_burst,omitempty"`
	// OverBudget and SweepOverBudget are the calc and sweep passes that took
	// longer than their cadence.
	OverBudget      int `json:"ticks_over_budget"`
	SweepOverBudget int `json:"sweeps_over_budget"`
	// WALBytes is the WAL the whole run wrote, from the stream's start to the
	// drain's end, by the insert position's delta.
	WALBytes     int64 `json:"wal_bytes"`
	CalcDepthMax int   `json:"calc_pending_depth_max"`
	// Outcome is sample commit to rule outcome, per kind.
	Outcome []KindOutcome `json:"outcome_latency"`
	// Costs are per phase and rule kind: what one evaluation cost.
	Costs  []KindCost  `json:"costs"`
	Phases []PhaseCost `json:"phases"`
	// WindowCosts are the same costs split by the window class of the rule
	// evaluated (none, short, long): wall time as measured per rule, the rest
	// by each class's share of its kind's wall time.
	WindowCosts []WindowCost `json:"window_costs,omitempty"`
	// Resources are the run's CPU and I/O, whole.
	Resources *Resources `json:"resources,omitempty"`
	// IngestStartLag is how late each second's ingest started against its
	// schedule, the lag the capacity mode holds to one tick.
	IngestStartLag Latency `json:"ingest_start_lag"`
	// Aborted says why a capacity step's stream was cut short (ingest
	// further behind than the abort limit); empty for a run that finished.
	Aborted string `json:"aborted,omitempty"`
	Digest  Digest `json:"digest"`
	// Actions are the action rules' figures, nil with actions off.
	Actions *ActionReport `json:"actions,omitempty"`
	// PerReplica are each replica's own figures on a run of more than one;
	// the candidate's figures are the replicas' combined.
	PerReplica []ReplicaFigures `json:"per_replica,omitempty"`
	// Own is the candidate's own figures beyond its costs (the eval-key map,
	// the wake-ups), its replicas' combined; nil when it has
	// none.
	Own *OwnFigures `json:"own,omitempty"`
	// Footprint is the idle footprint and the retention lanes' disk per
	// landed sample (#3281); nil on a report from before it was measured.
	Footprint *Footprint `json:"footprint,omitempty"`
	// DigestCheck is the digest held to the baseline's: the run's first
	// candidate in a run's report (digestCheck), per-mark-serial in a merged
	// file (holdBaselines, which recomputes it).
	DigestCheck DigestCheck      `json:"digest_check"`
	Replication []map[string]any `json:"replication,omitempty"`
	StatStmts   *StatStatements  `json:"pg_stat_statements,omitempty"`
}

// BurstFigures are a burst's second (#3391): the samples that changed in it,
// the outcomes those changes set that came, the longest they took (the time
// the burst took to drain) and those that never came.
type BurstFigures struct {
	AtS        int     `json:"at_s"`
	Changes    int     `json:"changes"`
	Outcomes   int     `json:"outcomes"`
	DrainMs    float64 `json:"drain_ms"`
	Unresolved int     `json:"unresolved"`
}

// KindOutcome is one kind's commit-to-outcome latency and the outcomes
// that never came (Unresolved) or were overtaken by a later change first.
type KindOutcome struct {
	Kind       storage.EvalKind `json:"kind"`
	Latency    Latency          `json:"latency"`
	Unresolved int              `json:"unresolved"`
	Superseded int              `json:"superseded"`
}

// KindCost is one rule kind's evaluations in one phase, or the overhead a
// phase spends claiming for a kind, or a batch's landing: totals and the
// cost of one evaluation (one rule at one owner). WAL is the run's,
// apportioned to the rows by their share of the run's statements.
type KindCost struct {
	Phase string           `json:"phase"`
	Kind  storage.EvalKind `json:"kind"`
	// Role is RoleEvaluation, RoleClaimOverhead (Evaluations is then the
	// kind's evaluations in the phase, the denominator of the per-evaluation
	// figures) or RoleLanding (no kind: the samples' own writes).
	Role        string `json:"role"`
	Calls       int64  `json:"calls"`
	Evaluations int64  `json:"evaluations"`
	Transitions int64  `json:"transitions"`
	// Skips are the evaluations the fingerprint skip passed over (not in
	// Evaluations).
	Skips         int64   `json:"skips"`
	Statements    int64   `json:"statements"`
	DBMs          float64 `json:"db_ms"`
	WallMs        float64 `json:"wall_ms"`
	WALBytes      float64 `json:"wal_bytes"`
	WallMsPerEval float64 `json:"wall_ms_per_evaluation"`
	DBMsPerEval   float64 `json:"db_ms_per_evaluation"`
	StmtsPerEval  float64 `json:"statements_per_evaluation"`
	WALPerEval    float64 `json:"wal_bytes_per_evaluation"`
	// CPUMs is the evaluator process's CPU, PGCPUMs the Postgres server's
	// (when its processes are visible to the bench) and IOBytes the database's
	// block reads and writes (pg_stat_io, WAL excluded), each the run's
	// apportioned to the row by its share of the run's statements, as the WAL
	// is. CPUMsPerEval is CPU milliseconds per evaluation, which is
	// millicores at one evaluation a second.
	CPUMs          float64  `json:"cpu_ms"`
	PGCPUMs        *float64 `json:"pg_cpu_ms,omitempty"`
	IOBytes        *float64 `json:"io_bytes,omitempty"`
	CPUMsPerEval   float64  `json:"cpu_ms_per_evaluation"`
	PGCPUMsPerEval *float64 `json:"pg_cpu_ms_per_evaluation,omitempty"`
	IOPerEval      *float64 `json:"io_bytes_per_evaluation,omitempty"`
}

// PhaseCost is one phase of the loop in total.
type PhaseCost struct {
	Phase      string  `json:"phase"`
	Calls      int     `json:"calls"`
	WallMs     float64 `json:"wall_ms"`
	Statements int64   `json:"statements"`
	DBMs       float64 `json:"db_ms"`
}

// StatStatements is pg_stat_statements over the candidate's database, when
// the server has it.
type StatStatements struct {
	Calls    int64   `json:"calls"`
	ExecMs   float64 `json:"exec_ms"`
	WALBytes int64   `json:"wal_bytes"`
}

// WriteJSON writes r to path, indented, with a trailing newline.
func WriteJSON(path string, r Report) error {
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o644)
}

// ReplicaFigures are one replica's costs and phases on a run of more than
// one, with how many evaluation keys it held.
type ReplicaFigures struct {
	Replica  int         `json:"replica"`
	HeldKeys int         `json:"held_keys"`
	Costs    []KindCost  `json:"costs"`
	Phases   []PhaseCost `json:"phases"`
}

// OwnFigures are a candidate's own figures (storage.EvaluatorStats), its
// replicas' combined: the eval-key map's are the first replica's (every replica
// builds the whole map), the wake counts are summed. DurableWritesPerLanding
// is the due mark rows the landings wrote, per landing: the durable writes a
// candidate adds to the hot path.
type OwnFigures struct {
	EvalKeyMap              *storage.EvalKeyMapStats `json:"eval_key_map,omitempty"`
	Wakes                   *storage.WakeStats       `json:"wakes,omitempty"`
	DurableWritesPerLanding float64                  `json:"durable_writes_per_landing"`
	// Recovery is what the candidate's durable work record for component
	// event rules does after a crash, when it has one of its own.
	Recovery string `json:"crash_recovery,omitempty"`
}
