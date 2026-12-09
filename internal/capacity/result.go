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
	// Headroom is 1 - Forecast, floored at 0 (see Headroom).
	Headroom float64
	// Bottleneck marks the queue with the highest forecast utilization: the
	// one that limits the deployment first.
	Bottleneck bool
	Action     ScaleAction
	// Calibrated is false when the forecast leans on a Missing unit cost.
	Calibrated bool
}

// FigureState says whether a sizing figure can be read as a measurement.
type FigureState string

const (
	// FigureCalibrated: every cost the figure leans on is measured.
	FigureCalibrated FigureState = "calibrated"
	// FigureNotYetCalibrated: a cost it leans on has no measurement, so the
	// number beside it is not a size.
	FigureNotYetCalibrated FigureState = "not_yet_calibrated"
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
	RAMState   FigureState
	DiskState  FigureState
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
}
