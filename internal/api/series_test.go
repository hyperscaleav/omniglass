package api

import (
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A bucketed series request names a range and a resolution (#1269). The grid
// it implies is bounded, so a fine resolution over a wide range is refused
// rather than answered with a truncated grid.
func TestSeriesBucketing(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		hours, res   int
		clamp        bool
		wantBuckets  int
		wantRefusal  bool
		wantWindow   time.Duration
		wantInterval time.Duration
	}{
		{name: "30 days at an hour is 720", hours: 720, res: 3600, wantBuckets: 720, wantWindow: 720 * time.Hour, wantInterval: time.Hour},
		{name: "the default 24h window", hours: 0, res: 300, wantBuckets: 288, wantWindow: 24 * time.Hour, wantInterval: 5 * time.Minute},
		{name: "a range that is not a whole number of buckets rounds up", hours: 1, res: 1500, wantBuckets: 3, wantWindow: time.Hour, wantInterval: 25 * time.Minute},
		{name: "the cap itself is allowed", hours: 500, res: 360, wantBuckets: seriesMaxBuckets, wantWindow: 500 * time.Hour, wantInterval: 6 * time.Minute},
		{name: "one bucket past the cap is refused", hours: 500, res: 359, wantRefusal: true},
		{name: "a second over 30 days of a property is refused", hours: 720, res: 1, wantRefusal: true},
		{name: "a second over 30 days of a metric is clamped to an hour", hours: 720, res: 1, clamp: true, wantBuckets: 720, wantWindow: 720 * time.Hour, wantInterval: time.Hour},
		{name: "five minutes over 30 days of a metric is clamped to an hour", hours: 720, res: 300, clamp: true, wantBuckets: 720, wantWindow: 720 * time.Hour, wantInterval: time.Hour},
		{name: "90 minutes over a week of a metric rounds up to two hours", hours: 168, res: 5400, clamp: true, wantBuckets: 84, wantWindow: 168 * time.Hour, wantInterval: 2 * time.Hour},
		{name: "a metric within the clamp span keeps its resolution", hours: 48, res: 60, clamp: true, wantBuckets: 2880, wantWindow: 48 * time.Hour, wantInterval: time.Minute},
		{name: "a second over the clamp span of a metric is refused", hours: 48, res: 1, clamp: true, wantRefusal: true},
		{name: "an hour past the cap of a metric is refused even clamped", hours: 5001, res: 60, clamp: true, wantRefusal: true},
		{name: "a 30 day bucket is the widest", hours: 720, res: seriesMaxResolution, wantBuckets: 1, wantWindow: 720 * time.Hour, wantInterval: 720 * time.Hour},
		{name: "past 30 days is refused, never an overflowed duration", hours: 24, res: seriesMaxResolution + 1, wantRefusal: true},
		{name: "a resolution that would overflow a Duration is refused", hours: 24, res: 1 << 62, wantRefusal: true},
	} {
		window, interval, n, err := seriesBucketing(tc.hours, tc.res, tc.clamp)
		if tc.wantRefusal {
			if err == nil {
				t.Errorf("%s: want a refusal, got %d buckets", tc.name, n)
			}
			continue
		}
		if err != nil || n != tc.wantBuckets || window != tc.wantWindow || interval != tc.wantInterval {
			t.Errorf("%s: got window %s interval %s n %d err %v, want %s %s %d", tc.name, window, interval, n, err, tc.wantWindow, tc.wantInterval, tc.wantBuckets)
		}
	}
}

// A range read's cursor survives a round trip and refuses what a read never
// made; the range form refuses what contradicts it (#3111).
func TestSeriesCursorAndRange(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 4, 10, 0, 0, 123456000, time.UTC)
	got, err := parseSeriesCursor(seriesCursor(&storage.SeriesAfter{TS: at, Skip: 3}))
	if err != nil || !got.TS.Equal(at) || got.Skip != 3 {
		t.Fatalf("round trip = %+v, %v", got, err)
	}
	if c, err := parseSeriesCursor(""); c != nil || err != nil {
		t.Fatalf("empty cursor = %+v, %v, want none", c, err)
	}
	for _, bad := range []string{"%%%", "bm90LWEtY3Vyc29y", seriesCursor(&storage.SeriesAfter{TS: at, Skip: -1})} {
		if _, err := parseSeriesCursor(bad); err == nil {
			t.Errorf("cursor %q accepted", bad)
		}
	}
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	from := now.Add(-48 * time.Hour)
	if _, ok, err := seriesRange(&seriesInput{Hours: 24}, 10, now); ok || err != nil {
		t.Errorf("hours form = %v, %v, want the hours-back read", ok, err)
	}
	r, ok, err := seriesRange(&seriesInput{From: from}, 10, now)
	if !ok || err != nil || !r.To.Equal(now) || r.Limit != 10 {
		t.Errorf("from alone = %+v, %v, %v, want to defaulted to now", r, ok, err)
	}
	for name, in := range map[string]*seriesInput{
		"hours and from":      {Hours: 1, From: from},
		"to without from":     {To: now},
		"cursor without from": {Cursor: "x"},
		"to before from":      {From: now, To: from},
	} {
		if _, _, err := seriesRange(in, 10, now); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}
