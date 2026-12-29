package capacity

// ScaleAction is what the model recommends for a queue.
type ScaleAction string

const (
	// ScaleNone means the queue has headroom.
	ScaleNone ScaleAction = "none"
	// ScaleOut means add workers or a node: the queue is the bottleneck and
	// its work can be split.
	ScaleOut ScaleAction = "scale_out"
	// ScaleUp means a bigger host or pool: the queue is the bottleneck and
	// cannot be split.
	ScaleUp ScaleAction = "scale_up"
)

// QueueResult is the model's answer for one queue.
type QueueResult struct {
	Queue Queue
	// Forecast is the utilization predicted for the stated Volume from unit
	// costs. Above 1 means saturated.
	Forecast float64
	// Actual is the utilization measured live, valid only when HasActual.
	Actual    float64
	HasActual bool
	// Headroom is the room before the queue's target, Target - Forecast,
	// floored at 0 (see HeadroomTo).
	Headroom float64
	// Basis says what Forecast is read against: BasisMeasured, the queue's
	// maximum measured flat out on the bench at this fleet's size, or
	// BasisEstimated, a unit cost's service time over the workers.
	Basis QueueBasis
	// MaxPerSecond is the arrival at which Forecast is 1: the most the queue
	// completes a second (measured), or what the estimate says its workers
	// can (estimated). In the queue's own unit: samples, evaluations,
	// passes, or database seconds a second. 0 when not priced.
	MaxPerSecond float64
	// MaxMeasured is true when MaxPerSecond is the most the bench saw the
	// queue complete driven flat out at this fleet's size (by fleet size,
	// see MaxCurve), read on this host by its per-core speed; false when it
	// comes from a unit cost.
	MaxMeasured bool
	// Target is the utilization the queue is sized to: measured
	// (TargetMeasured: the busiest the bench ran it while its p99 delay met
	// its deadline), else the named fallback (FallbackTargetFor). ScaleAt is
	// the forecast at which it gets a scale action: the measured target, or
	// the fallback's threshold.
	Target         float64
	TargetMeasured bool
	ScaleAt        float64
	// FullAtSystems is the systems at which the queue reaches 100 percent
	// (it cannot keep up), and LateAtSystems the systems at which it reaches
	// its target (its work starts to land late). 0 when it cannot be said, -1
	// when the queue never gets there.
	FullAtSystems int
	LateAtSystems int
	// FullAtLeast and LateAtLeast are true when the figure was capped at the
	// largest fleet the bench measured (Result.MeasuredUpTo): the queue
	// keeps up, or is not late, at least that far, and the model does not
	// claim further.
	FullAtLeast bool
	LateAtLeast bool
	// LateCause names what made the bench's first late step late for this
	// queue (calc_tick, sweep, ingest); empty when no step fell late.
	LateCause string
	// CountedIn names the queue whose measured maximum already holds this
	// one's work (the calc tick and the sweep, in the evaluation pipeline's
	// one worker): it is shown, and read through that queue.
	CountedIn Queue
	// Arrival is the arrival a second the forecast prices, in the queue's
	// own unit (see QueueUnit).
	Arrival float64
	// Bottleneck marks the queue with the highest forecast utilization: the
	// one that limits the deployment first.
	Bottleneck bool
	Action     ScaleAction
	// Calibrated is false when the forecast leans on a Missing unit cost.
	Calibrated bool
	// Withheld is the reason this queue's forecast is left out of what a
	// reader sees, empty when it is shown (see Proven and
	// ShowEvaluationRange). The figures that come from the forecast are zero
	// then.
	Withheld string
	// ForecastLow and ForecastHigh are the evaluation queue's forecast as a
	// range (#3619), the install's catalog priced at the low and the high end
	// of the bench's rates (PriceEvaluationRange); HasRange is false on every
	// other queue and when no range was priced. Where the range is shown,
	// Forecast is its high end.
	ForecastLow, ForecastHigh float64
	HasRange                  bool
}

// FigureState says whether a sizing figure can be read as a measurement.
type FigureState string

const (
	// FigureCalibrated: every cost the figure leans on is measured.
	FigureCalibrated FigureState = "calibrated"
	// FigureNotYetCalibrated: a cost it leans on has no measurement, so the
	// number beside it is not a size.
	FigureNotYetCalibrated FigureState = "not_yet_calibrated"
	// FigureNotProven: the figure leans on a forecast that has not passed its
	// accuracy check, so it is left out (see Proven).
	FigureNotProven FigureState = "not_proven"
	// FigureNotUsed: the role never needs this figure (its base is zero and
	// nothing the model counts lands on it).
	FigureNotUsed FigureState = "not_used"
)

// RoleSize is the host a role needs, with the state of each figure.
type RoleSize struct {
	// Role is the deployment role, for example server or database.
	Role       string
	Cores      int
	RAMBytes   int64
	DiskBytes  int64
	CoresState FigureState
	// CoresReason says why the cores are left out, when CoresState is
	// FigureNotProven.
	CoresReason string
	RAMState    FigureState
	DiskState   FigureState
	// DiskLanes is the database's disk lane by lane: the days each keeps
	// and the bytes it holds once full. Empty for a role with no lanes.
	DiskLanes []LaneDisk
}

// LaneDisk is one retention lane's disk: the bytes it grows by a day at the
// forecast's samples, and the bytes it holds once it keeps Days of them.
// A lane stops growing once it is full, so the database's disk reaches its
// total once the longest lane is full.
type LaneDisk struct {
	Lane        string
	Days        int
	BytesPerDay int64
	Bytes       int64
}

// DiskFullAfterDays is the days until every lane of a role is full, when
// its disk reaches DiskBytes: the longest lane's retention. 0 with no lanes.
func (r RoleSize) DiskFullAfterDays() int {
	n := 0
	for _, l := range r.DiskLanes {
		n = max(n, l.Days)
	}
	return n
}

// DiskBytesPerDay is how fast a role's disk grows at first, every lane
// filling: the sum of the lanes' bytes a day. 0 with no lanes.
func (r RoleSize) DiskBytesPerDay() int64 {
	var n int64
	for _, l := range r.DiskLanes {
		n += l.BytesPerDay
	}
	return n
}

// Result is what the capacity model returns for one Volume.
type Result struct {
	Queues []QueueResult
	Roles  []RoleSize
	// EvaluationsPerSecond is the rule evaluations a second the volumes
	// bring: what the pipeline runs once it has skipped unchanged inputs.
	EvaluationsPerSecond float64
	// EvaluationsPerSecondCeiling is the evaluations a second at which the
	// bottleneck fills: the rate now over the bottleneck's forecast. It
	// assumes the costs hold as load rises, which is why it is a reference,
	// not a promise.
	EvaluationsPerSecondCeiling float64
	// ReferencePerSecond is the arrival a second at which the bottleneck
	// fills, in the bottleneck queue's own unit (ReferenceUnit): the stand-in
	// for the live ceiling, so it counts what that queue counts. 0 with no
	// bottleneck.
	ReferencePerSecond float64
	ReferenceUnit      string
	// ServerCPUCores is the server's CPU the load takes, in cores: landing
	// the samples, running the evaluations and the calc tick.
	ServerCPUCores float64
	// DatabaseSecondsPerSecond is the database time the load takes, in
	// seconds a second; 0 while the database costs are not measured.
	DatabaseSecondsPerSecond float64
	// SystemsPerServer is how many systems one server holds before its
	// busiest queue reaches the sizing target (see systemsPerServer); 0 when
	// it cannot be said.
	SystemsPerServer int
	// SystemsPerServerAtLeast is true when SystemsPerServer was capped at
	// MeasuredUpTo: one server holds at least that many, and the model does
	// not claim more than the bench measured.
	SystemsPerServerAtLeast bool
	// MeasuredUpTo is the largest fleet the bench measured, 0 when unknown,
	// and BeyondMeasured is true when the forecast's own fleet is larger:
	// its utilizations are extrapolated past anything measured.
	MeasuredUpTo   int
	BeyondMeasured bool
	// Plan is the deployment that brings every calibrated queue under its
	// target, or names the queue it cannot (see PlanFor).
	Plan Plan
}
