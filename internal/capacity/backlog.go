package capacity

// The live overflow signal (#3281): a queue whose backlog keeps growing is
// over 100 percent on this machine, whatever the forecast says. The server
// reports each backlog's depth (the calc pipeline's pending marks, the
// outbox's queued rows); a depth that rose across the window read is the
// ground truth the view puts first.

// BacklogGrowthFloor is how many items a backlog must have grown by before
// it reads as growing: a few items in flight between two readings are not
// a queue falling behind.
const BacklogGrowthFloor = 10

// Backlog is one queue's backlog read twice: Then, Seconds before Now.
type Backlog struct {
	Queue   Queue
	Then    float64
	Now     float64
	Seconds float64
}

// PerSecond is how fast the backlog grew, items a second; 0 with one
// reading.
func (b Backlog) PerSecond() float64 {
	if !positive(b.Seconds) {
		return 0
	}
	return (b.Now - b.Then) / b.Seconds
}

// Growing reports whether the backlog grew by more than BacklogGrowthFloor
// over its window: the queue is not keeping up.
func (b Backlog) Growing() bool {
	return positive(b.Seconds) && b.Now-b.Then > BacklogGrowthFloor
}
