package capacity

import (
	"math/bits"
	"sync"
	"sync/atomic"
	"time"
)

// The per-core speed of a host (#3281): a serial limit (the evaluation
// pipeline's one worker) does not grow with the cores, only with how fast one
// core is. The bench times a fixed piece of work on one core and records it
// with its costs; a server times the same work when it starts. The ratio
// reads the bench's wall times on this host.

// speedWork is the fixed work: a few million rounds of integer mixing the
// compiler cannot fold away.
func speedWork(rounds int) uint64 {
	x := uint64(0x9e3779b97f4a7c15)
	for i := range rounds {
		hi, lo := bits.Mul64(x^uint64(i), 0xbf58476d1ce4e5b9)
		x = hi ^ lo
	}
	return x
}

// speedSink keeps the work's result alive. It is an atomic, written once
// after the timed loop, so servers that start together do not race on it.
var speedSink atomic.Uint64

// SpeedLoopNanos is the time one core takes for the fixed work, the fastest
// of five tries so a scheduler pause is not counted: the figure the bench
// records and a server compares itself to.
func SpeedLoopNanos() float64 {
	best := time.Duration(1 << 62)
	var keep uint64
	for range 5 {
		start := time.Now()
		keep ^= speedWork(4_000_000)
		best = min(best, time.Since(start))
	}
	speedSink.Add(keep)
	return float64(best)
}

// SpeedFromLoop is this host's speed against the bench's from the two
// timings of the same work: this host's over the bench's. Either missing
// gives no ratio (the bench's times are read as they are).
func SpeedFromLoop(thisNanos, benchNanos float64) HostSpeed {
	if !positive(thisNanos) || !positive(benchNanos) {
		return HostSpeed{}
	}
	return HostSpeed{Ratio: thisNanos / benchNanos, From: SpeedFromCalibrationLoop}
}

// SpeedFromCalibrationLoop names a ratio read from the timing loop.
const SpeedFromCalibrationLoop = "a timing loop on this host against the bench's"

// A busy host times slow, and never faster than it is: a server that starts
// (migrations, the boot seed, outposts reconnecting) reads its speed at its
// busiest. So the speed is the fastest timing seen, and the server times
// again from time to time. The tracker is the rule, free of the clock and of
// the timer: the caller says when and what it read.

// SpeedResampleMax is the longest wait between timings, once the early ones
// are done.
const SpeedResampleMax = 10 * time.Minute

// SpeedResampleAfter is how long to wait for the next timing after n have
// been taken: 30 seconds, then doubling, up to SpeedResampleMax. The early
// timings come soon, since the first is the likeliest to be slow.
func SpeedResampleAfter(n int) time.Duration {
	d := SpeedResampleMax
	if n < 1 {
		n = 1
	}
	if n <= 6 {
		d = min(d, 30*time.Second<<(n-1))
	}
	return d
}

// SpeedTracker holds the fastest timing of the fixed work and when the next
// is due. Safe for concurrent use.
type SpeedTracker struct {
	mu      sync.Mutex
	best    float64
	n       int
	next    time.Time
	running bool
}

// NewSpeedTracker starts from the first timing, taken at now.
func NewSpeedTracker(first float64, now time.Time) *SpeedTracker {
	t := &SpeedTracker{}
	t.observe(first, now)
	return t
}

func (t *SpeedTracker) observe(nanos float64, now time.Time) {
	if positive(nanos) && (t.best == 0 || nanos < t.best) {
		t.best = nanos
	}
	t.n++
	t.next = now.Add(SpeedResampleAfter(t.n))
	t.running = false
}

// Observe records a timing taken at now: the fastest stands, and the next is
// due after the wait for the count so far. A timing that is not a positive
// number is counted but never kept.
func (t *SpeedTracker) Observe(nanos float64, now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.observe(nanos, now)
}

// Best is the fastest timing seen, 0 when none was usable.
func (t *SpeedTracker) Best() float64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.best
}

// TryStart says whether the caller should take a timing now: one is due and
// none is running. It marks one running until Observe.
func (t *SpeedTracker) TryStart(now time.Time) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.running || now.Before(t.next) {
		return false
	}
	t.running = true
	return true
}
