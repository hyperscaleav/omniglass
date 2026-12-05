// Package statebench is `make state-bench` (#3216): it measures what one
// operation costs in each of the three homes state can have (Postgres through
// a transaction, a NATS JetStream key-value bucket or stream, and a
// mutex-guarded map in process memory) on one host, at the same value sizes,
// and writes the figures and the host they came from as JSON for the docs'
// "Where state lives" page. A diagnostic, never a gate (ADR-0094): nothing
// asserts a duration.
package statebench

import (
	"math"
	"slices"
	"time"
)

// Summary is the latency distribution and throughput of one timed run.
type Summary struct {
	P50Micros float64 `json:"p50_us"`
	P99Micros float64 `json:"p99_us"`
	OpsPerSec float64 `json:"ops_per_sec"`
}

// Summarize reads samples (one per timed call) and the wall time the whole
// run took; perCall is how many operations each sample covers, so a batched
// call's throughput counts its rows. Latencies are per call.
func Summarize(samples []time.Duration, elapsed time.Duration, perCall int) Summary {
	if len(samples) == 0 || elapsed <= 0 {
		return Summary{}
	}
	s := slices.Clone(samples)
	slices.Sort(s)
	return Summary{
		P50Micros: round2(micros(Percentile(s, 0.50))),
		P99Micros: round2(micros(Percentile(s, 0.99))),
		OpsPerSec: math.Round(float64(len(samples)*perCall) / elapsed.Seconds()),
	}
}

// Percentile is the nearest-rank percentile of sorted, which must be sorted
// ascending and non-empty.
func Percentile(sorted []time.Duration, p float64) time.Duration {
	rank := int(math.Ceil(p*float64(len(sorted)))) - 1
	rank = max(0, min(rank, len(sorted)-1))
	return sorted[rank]
}

func micros(d time.Duration) float64 { return float64(d) / float64(time.Microsecond) }

func round2(v float64) float64 { return math.Round(v*100) / 100 }
