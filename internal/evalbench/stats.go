package evalbench

import (
	"math"
	"slices"
	"time"

	"github.com/hyperscaleav/omniglass/internal/statebench"
)

// Latency is a distribution of durations, in milliseconds.
type Latency struct {
	N     int     `json:"n"`
	P50Ms float64 `json:"p50_ms"`
	P99Ms float64 `json:"p99_ms"`
	MaxMs float64 `json:"max_ms"`
}

// Summarize reads samples into their p50, p99 and maximum (nearest rank).
// No samples summarize to zero.
func Summarize(samples []time.Duration) Latency {
	if len(samples) == 0 {
		return Latency{}
	}
	s := slices.Clone(samples)
	slices.Sort(s)
	return Latency{
		N:     len(s),
		P50Ms: millis(statebench.Percentile(s, 0.50)),
		P99Ms: millis(statebench.Percentile(s, 0.99)),
		MaxMs: millis(s[len(s)-1]),
	}
}

// rate is n per second over d, zero over no time.
func rate(n int64, d time.Duration) float64 {
	if d <= 0 {
		return 0
	}
	return round2(float64(n) / d.Seconds())
}

// per is total over n, zero for none.
func per(total float64, n int64) float64 {
	if n == 0 {
		return 0
	}
	return round2(total / float64(n))
}

func millis(d time.Duration) float64 { return round2(float64(d) / float64(time.Millisecond)) }

func round2(v float64) float64 { return math.Round(v*100) / 100 }

// per4 is per to four places: CPU per evaluation is a fraction of a
// millisecond.
func per4(total float64, n int64) float64 {
	if n == 0 {
		return 0
	}
	return round4(total / float64(n))
}

func round4(v float64) float64 { return math.Round(v*10000) / 10000 }
