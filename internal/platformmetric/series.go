package platformmetric

import (
	"context"
	"time"

	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

// SeriesStore reads what the metric series cost on disk.
type SeriesStore interface {
	SeriesStorage(ctx context.Context) (bytes, series int64, err error)
}

// BytesPerSeries is the stored bytes one series costs: the whole of what the
// series lane holds over the series it holds. False for no series, which
// have no cost to average.
func BytesPerSeries(bytes, series int64) (float64, bool) {
	if series <= 0 || bytes < 0 {
		return 0, false
	}
	return float64(bytes) / float64(series), true
}

// seriesReadTimeout bounds the read, so a stalled database costs the window
// its figure and not the loop.
const seriesReadTimeout = 5 * time.Second

// SeriesBytesSampler gauges bytes per series each window (#3281), the
// per-entity storage cost the capacity model sizes disk by. A read that
// fails says nothing that window.
func SeriesBytesSampler(st SeriesStore) Sampler {
	return func(ctx context.Context, r *Recorder) {
		ctx, cancel := context.WithTimeout(ctx, seriesReadTimeout)
		defer cancel()
		bytes, series, err := st.SeriesStorage(ctx)
		if err != nil {
			return
		}
		if v, ok := BytesPerSeries(bytes, series); ok {
			r.Gauge(writerclass.SeriesBytes, "", v)
		}
	}
}
