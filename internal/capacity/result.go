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

// RoleSize is the host a role needs.
type RoleSize struct {
	// Role is the deployment role, for example server or database.
	Role      string
	Cores     int
	RAMBytes  int64
	DiskBytes int64
}

// Result is what the capacity model returns for one Volume.
type Result struct {
	Queues []QueueResult
	Roles  []RoleSize
	// EvaluationsPerSecondUpperBound is the most evaluations per second the
	// bottleneck permits. It is an upper bound, not a promise: it assumes the
	// measured service time holds as load rises, and the page labels it so.
	EvaluationsPerSecondUpperBound float64
}
