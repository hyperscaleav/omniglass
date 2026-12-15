package evalbench

import (
	"time"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// PoolFigures are the gateway pools' acquires over the measured window,
// summed over the replicas (each has a pool of its own).
type PoolFigures struct {
	// Acquires are the connections taken; Waited the acquires that found the
	// pool empty and had to wait for one.
	Acquires int64 `json:"acquires"`
	Waited   int64 `json:"waited_acquires"`
	// WaitMs is the time the acquires that waited took together and
	// MeanWaitMs the mean for one of them.
	WaitMs     float64 `json:"wait_ms"`
	MeanWaitMs float64 `json:"mean_wait_ms"`
	// MaxConns is the most connections the pools open.
	MaxConns int `json:"max_conns"`
}

// poolStats reads every replica's gateway pool now.
func poolStats(reps []replica) []storage.PoolStat {
	out := make([]storage.PoolStat, len(reps))
	for i, r := range reps {
		out[i] = r.gw.PoolStat()
	}
	return out
}

// poolFigures are the pools' figures from their stats at the window's start
// and end.
func poolFigures(from, to []storage.PoolStat) *PoolFigures {
	f := &PoolFigures{}
	var wait time.Duration
	for i := range to {
		d := to[i]
		if i < len(from) {
			d.AcquireCount -= from[i].AcquireCount
			d.EmptyAcquireCount -= from[i].EmptyAcquireCount
			d.EmptyAcquireWait -= from[i].EmptyAcquireWait
		}
		f.Acquires += d.AcquireCount
		f.Waited += d.EmptyAcquireCount
		wait += d.EmptyAcquireWait
		f.MaxConns += to[i].Max
	}
	f.WaitMs = millis(wait)
	if f.Waited > 0 {
		f.MeanWaitMs = round4(float64(wait) / float64(time.Millisecond) / float64(f.Waited))
	}
	return f
}
