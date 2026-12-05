package statebench

import (
	"fmt"
	"time"
)

// call is one timed operation; i counts from 0 across warmup and the timed run,
// so each call can pick its own key.
type call func(i int) error

// counter reads a monotonic byte count (WAL position, disk writes); nil where
// the home has none to read.
type counter func() (int64, error)

// timed runs warmup untimed calls, then n timed ones, and returns the result
// for one row: per-call latency, throughput counting perCall rows a call, and
// bytes per row from bytes' delta over the timed calls.
func timed(home, op string, size, perCall, warmup, n int, bytes counter, kind string, fn call) (Result, error) {
	for i := 0; i < warmup; i++ {
		if err := fn(i); err != nil {
			return Result{}, fmt.Errorf("%s %s %d B warmup: %w", home, op, size, err)
		}
	}
	var before int64
	if bytes != nil {
		b, err := bytes()
		if err != nil {
			bytes = nil
		}
		before = b
	}
	samples := make([]time.Duration, n)
	start := time.Now()
	for i := 0; i < n; i++ {
		t0 := time.Now()
		if err := fn(warmup + i); err != nil {
			return Result{}, fmt.Errorf("%s %s %d B: %w", home, op, size, err)
		}
		samples[i] = time.Since(t0)
	}
	elapsed := time.Since(start)
	r := Result{Home: home, Op: op, ValueBytes: size, Batch: perCall, Summary: Summarize(samples, elapsed, perCall)}
	if bytes != nil {
		if after, err := bytes(); err == nil {
			v := round2(float64(after-before) / float64(n*perCall))
			r.BytesPerOp, r.BytesKind = &v, kind
		}
	}
	return r, nil
}

// value is a size-byte payload that differs by i, so no store can elide a
// write as unchanged.
func value(size, i int) []byte {
	b := make([]byte, size)
	x := uint64(i)*0x9E3779B97F4A7C15 + 1
	for j := range b {
		x ^= x << 13
		x ^= x >> 7
		x ^= x << 17
		b[j] = byte(x)
	}
	return b
}

func key(i, keys int) string { return fmt.Sprintf("k%06d", i%keys) }
