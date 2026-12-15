package capacity

// Admission (#3281, S7): what a write that adds load does to each queue, and
// whether a configured plan limit refuses it. The check is pure: the current
// volumes, the write's delta, the costs, the deployment and the calibration
// come in, the verdict goes out; the route reads, this decides. It never
// refuses by default: only a limit someone configured can, and a queue the
// model cannot yet forecast (not calibrated) neither warns nor refuses.

// PlanLimit is the ceiling an install is sold at (the instance setting
// capacity.plan_limit). Empty, it limits nothing.
type PlanLimit struct {
	// MaxUtilization is the highest forecast utilization a queue may be
	// pushed to by a write, 1 meaning every worker busy. A queue absent
	// from it has no limit.
	MaxUtilization map[Queue]float64
	// MaxSystems is the most systems the install may hold; 0 is no limit.
	MaxSystems int
}

// Empty reports whether the limit limits nothing.
func (l PlanLimit) Empty() bool {
	return l.MaxSystems <= 0 && len(l.MaxUtilization) == 0
}

// RefusalReason is which part of the plan limit a write exceeds.
type RefusalReason string

const (
	// RefusedUtilization means a queue's forecast would pass its
	// max_utilization.
	RefusedUtilization RefusalReason = "max_utilization"
	// RefusedSystems means the install would hold more than max_systems.
	RefusedSystems RefusalReason = "max_systems"
)

// QueueImpact is one calibrated queue's forecast utilization before and
// after a write.
type QueueImpact struct {
	Queue  Queue
	Before float64
	After  float64
}

// Refusal is the plan limit a write exceeds.
type Refusal struct {
	Reason RefusalReason
	// Queue is the queue past its limit; empty for RefusedSystems.
	Queue Queue
	// Limit is the configured figure and Projected what the write would
	// bring it to (a utilization, or a count of systems).
	Limit     float64
	Projected float64
}

// Admission is the verdict on one write.
type Admission struct {
	// Impacts are the calibrated queues the write moves.
	Impacts []QueueImpact
	// Warnings are the impacts that rise to or past their queue's scale
	// threshold (QueueResult.ScaleAt: its measured target, or the fallback's threshold): the write adds load to a queue the
	// forecast says to scale.
	Warnings []QueueImpact
	// LowerBound is set when part of the write's load is counted at its
	// declared figure, a table poll's rows unknown: the impacts are at least
	// what they say.
	LowerBound bool
	// Refusal is set only when a configured plan limit is exceeded.
	Refusal *Refusal
}

// Admit forecasts the volumes with and without the write's delta and checks
// the change. A queue warns when the write raises it to its scale threshold
// (QueueResult.ScaleAt: its measured target, or the fallback's threshold) or more; a configured limit refuses when the write raises a queue past its
// MaxUtilization, or the systems past MaxSystems. A write that does not
// raise a queue is never held against it, however loaded it already is, and
// an uncalibrated queue, or one whose forecast is hidden until proven
// (the evaluation queue, see Proven), has no forecast to warn or refuse on.
func Admit(volumes, delta Volume, costs SizingCosts, dep Deployment, calibration map[Queue]float64, limit PlanLimit) Admission {
	before := Proven(Model(volumes, costs, dep, calibration))
	after := Proven(WhatIf(volumes, delta, costs, dep, calibration))
	a := Admission{LowerBound: delta.LowerBound}
	prior := map[Queue]QueueResult{}
	for _, r := range before.Queues {
		prior[r.Queue] = r
	}
	for _, r := range after.Queues {
		b := prior[r.Queue]
		if !r.Calibrated || !b.Calibrated || r.Withheld != "" || r.CountedIn != "" || r.Forecast <= b.Forecast {
			continue
		}
		imp := QueueImpact{Queue: r.Queue, Before: b.Forecast, After: r.Forecast}
		a.Impacts = append(a.Impacts, imp)
		if r.Forecast >= r.ScaleAt {
			a.Warnings = append(a.Warnings, imp)
		}
		if max, ok := limit.MaxUtilization[r.Queue]; ok && positive(max) && r.Forecast > max && a.Refusal == nil {
			a.Refusal = &Refusal{Reason: RefusedUtilization, Queue: r.Queue, Limit: max, Projected: r.Forecast}
		}
	}
	if a.Refusal == nil && limit.MaxSystems > 0 {
		added := countSystems(delta)
		if total := countSystems(volumes) + added; added > 0 && total > limit.MaxSystems {
			a.Refusal = &Refusal{Reason: RefusedSystems, Limit: float64(limit.MaxSystems), Projected: float64(total)}
		}
	}
	return a
}

func countSystems(v Volume) int {
	n := 0
	for _, c := range v.SystemsByType {
		if c > 0 {
			n += c
		}
	}
	return n
}
