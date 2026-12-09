package capacity

import (
	"math/bits"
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

// speedSink keeps the work's result alive.
var speedSink uint64

// SpeedLoopNanos is the time one core takes for the fixed work, the fastest
// of five tries so a scheduler pause is not counted: the figure the bench
// records and a server compares itself to.
func SpeedLoopNanos() float64 {
	best := time.Duration(1 << 62)
	for range 5 {
		start := time.Now()
		speedSink ^= speedWork(4_000_000)
		best = min(best, time.Since(start))
	}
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
