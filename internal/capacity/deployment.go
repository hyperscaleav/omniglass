package capacity

// Lanes retention is configured per (the settings keys retention.metric_days,
// retention.property_days, retention.trend_days).
const (
	LaneMetric   = "metric"
	LaneProperty = "property"
	LaneTrend    = "trend"
)

// Deployment is how a node is configured: the worker counts and retention the
// queues and disk are sized against. Workers are configuration, not host
// cores, so the same costs forecast differently under a different setting.
// A zero field means "no setting known": the figures that need it are listed
// as not yet calibrated rather than guessed.
type Deployment struct {
	// IngestSlots is how many batches the server lands at once.
	IngestSlots int
	// EvaluatorConcurrency is the evaluation pipeline's workers, how many
	// evaluations run at once (0 = unknown): W in the pipeline's formula.
	EvaluatorConcurrency int
	// OutboxWorkers is the outbox and notification worker count (0 = unknown).
	OutboxWorkers int
	// DatabasePoolMax is the most connections the database pool opens.
	DatabasePoolMax int
	// CoresByRole is the cores each role (RoleServer, RoleDatabase,
	// RoleOutpost) has.
	CoresByRole map[string]int
	// RetentionDaysByLane is how long each lane keeps its rows.
	RetentionDaysByLane map[string]int
	// CalcRulesPerSystem is the calc rules bound to each system; calc tick
	// arrival is systems x this / CalcTickSeconds (0 = unknown).
	CalcRulesPerSystem float64
	// RAMBytesByRole is the memory each role's host has, 0 when unknown.
	RAMBytesByRole map[string]int64
	// Speed is one core of this host against one of the bench's (see
	// HostSpeed); zero reads the bench's times as they are.
	Speed HostSpeed
}

// DefaultDeployment is today's configuration of a stock install. Each figure
// cites where it comes from.
//
//   - IngestSlots 4: bus.DefaultIngestSlots, internal/bus/ingest_request.go
//     (the database pool less one connection, capped at 4; #3302).
//   - DatabasePoolMax 4: the floor of pgx's default pool size (the larger of 4
//     and the CPU count) when the DSN has no pool_max_conns; see
//     storage.PG.PoolSize in internal/storage/storage.go.
//   - RetentionDaysByLane: the setting defaults in internal/settings/schema.go
//     (retention.metric_days 14, property_days 90, trend_days 730).
//   - CoresByRole 8: the host class the unit costs were measured on
//     (host_class.cores in docs/src/generated/eval-bench.json); a deployment
//     with other hosts overrides it.
//   - EvaluatorConcurrency, OutboxWorkers: 0 here, because this package
//     cannot import storage or the notifier. The server sets them from
//     storage.PipelineWorkers (the evaluation pipeline's goroutines) and
//     notifier.Workers (the outbox drain's rows at once), as the queue
//     reporter does for the same queues.
//   - CalcRulesPerSystem: 0, a property of the standards in use; callers set
//     it (the worklist pull count, bus.DefaultWorklistWorkers = 8, is a
//     different pool and is not borrowed).
func DefaultDeployment() Deployment {
	return Deployment{
		IngestSlots:     4,
		DatabasePoolMax: 4,
		CoresByRole:     map[string]int{RoleServer: 8, RoleDatabase: 8, RoleOutpost: 8},
		RetentionDaysByLane: map[string]int{
			LaneMetric: 14, LaneProperty: 90, LaneTrend: 730,
		},
	}
}

// DatabaseCosts is the database time one unit of work holds: the bench's
// db_ms per evaluation and per landed sample.
type DatabaseCosts struct {
	// EvaluationDBMs is database milliseconds per evaluation
	// (db_ms_per_evaluation, role evaluation).
	EvaluationDBMs float64
	// LandingDBMs is database milliseconds per landed sample (role landing).
	LandingDBMs float64
	// EventLineDBMs is database milliseconds per event line landed, from the
	// bench's events dial (#3391); EventLineMeasured is false while no dial
	// run has measured it, and a line is then priced as a landed sample.
	EventLineDBMs     float64
	EventLineMeasured bool
	State             CostState
}

// RoleBase is a role's idle footprint, from the unit-cost file's bases (the
// evaluation bench's footprint run).
type RoleBase struct {
	RAMBytes  int64
	DiskBytes int64
}

// SizingCosts is everything the model reads: the unit-cost table, the
// database time per operation and the measured base footprint per role. A
// missing piece is reported as not yet calibrated, never as zero.
type SizingCosts struct {
	UnitCosts
	Database DatabaseCosts
	// Base is the idle footprint per role; a role absent here has no
	// measured base.
	Base map[string]RoleBase
	// Rates is how often evaluations arrive per system on the bench's fleet,
	// what a size reads when the volume brings no rate of its own (see
	// Volume.Rates). Zero is no measured rate.
	Rates EvaluationRates
	// SamplesPerSystem is the samples a second one system lands on the
	// bench's fleet, what a size at the bench's rate polls (see
	// AtBenchRate). Zero is no measured rate.
	SamplesPerSystem float64
	// Queues is each queue the bench measured flat out: its maximum by fleet
	// size and its target. A queue absent here is estimated from its unit
	// costs and sized to its fallback target.
	Queues map[Queue]QueueCapacity
	// SpeedLoopNanos is the bench host's time for the fixed timing work
	// (SpeedLoopNanos), which a server's own is read against; 0 when the
	// table has none.
	SpeedLoopNanos float64
	// MeasuredUpTo is the largest fleet the bench has measured (a capacity
	// step or a flat-out run): the model claims no larger fleet than this.
	// 0 when the table records none.
	MeasuredUpTo int
	// Pipeline is the evaluation pipeline's costs by phase and rule kind,
	// what its formula reads (see PipelineFormula).
	Pipeline PipelineCosts
	// EvaluatorCPU is the evaluator's CPU by sample and by rule kind, what
	// prices the server's CPU for the evaluator once it is measured.
	EvaluatorCPU EvaluatorCPUCosts
}

// PollsAtCadence returns the polls per second of a task run on `instances`
// targets every intervalSeconds (the ruled production basis is 30).
func PollsAtCadence(instances int, intervalSeconds float64) float64 {
	if instances <= 0 || !positive(intervalSeconds) {
		return 0
	}
	return float64(instances) / intervalSeconds
}
