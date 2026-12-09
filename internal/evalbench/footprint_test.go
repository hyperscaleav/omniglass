package evalbench

import (
	"math"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

func TestRSSIsReadFromProcStatus(t *testing.T) {
	t.Parallel()
	status := "Name:\tevalbench\nVmPeak:\t  900 kB\nVmRSS:\t  12345 kB\nThreads:\t9\n"
	if got, ok := rssFromStatus(status); !ok || got != 12345*1024 {
		t.Fatalf("rss = %d, %v; want 12345 KiB in bytes", got, ok)
	}
	for _, bad := range []string{"", "VmRSS:\t12 MB\n", "VmRSS:\tlots kB\n", "VmRSS:\t0 kB\n"} {
		if got, ok := rssFromStatus(bad); ok {
			t.Errorf("rss of %q = %d, want none read", bad, got)
		}
	}
}

func TestALaneThatDidNotGrowHasNoCost(t *testing.T) {
	t.Parallel()
	if v := perSample(0, 100); v != nil {
		t.Errorf("no growth = %v, want no figure", *v)
	}
	if v := perSample(100, 0); v != nil {
		t.Errorf("no samples = %v, want no figure", *v)
	}
	if v := perSample(1000, 8); v == nil || *v != 125 {
		t.Errorf("1000 bytes over 8 samples = %v, want 125", v)
	}
}

// TestTrendPerSampleIsARowPerSeriesAnHour: 100 series at 10 samples a second
// land 36,000 samples an hour and keep 100 trend rows of it; at 80 bytes a row
// that is 8,000 bytes over 36,000 samples.
func TestTrendPerSampleIsARowPerSeriesAnHour(t *testing.T) {
	t.Parallel()
	got := trendPerSample(storage.TrendFootprint{Rows: 200, Series: 100, Bytes: 16000}, 10)
	if got == nil || math.Abs(*got-8000.0/36000) > 1e-12 {
		t.Fatalf("trend per sample = %v, want %v", got, 8000.0/36000)
	}
	for _, f := range []storage.TrendFootprint{{Rows: 0, Series: 1, Bytes: 1}, {Rows: 1, Series: 0, Bytes: 1}, {Rows: 1, Series: 1, Bytes: 0}} {
		if v := trendPerSample(f, 10); v != nil {
			t.Errorf("trend per sample of %+v = %v, want no figure", f, *v)
		}
	}
	if v := trendPerSample(storage.TrendFootprint{Rows: 1, Series: 1, Bytes: 1}, 0); v != nil {
		t.Errorf("trend per sample with no rate = %v, want no figure", *v)
	}
}

func TestLanesNameEveryLane(t *testing.T) {
	t.Parallel()
	got := lanes(laneSizes{metric: 1000, property: 500}, laneSizes{metric: 5000, property: 500},
		storage.TrendFootprint{Rows: 10, Series: 10, Bytes: 800}, 400, 100)
	if len(got) != 3 || got[0].Lane != LaneMetric || got[1].Lane != LaneProperty || got[2].Lane != LaneTrend {
		t.Fatalf("lanes = %+v, want metric, property and trend", got)
	}
	if got[0].Bytes != 4000 || got[0].BytesPerSample == nil || *got[0].BytesPerSample != 10 {
		t.Errorf("metric lane = %+v, want 4000 bytes, 10 a sample", got[0])
	}
	if got[1].BytesPerSample != nil {
		t.Errorf("property lane = %+v, want no figure: it did not grow", got[1])
	}
	// 10 series a row each an hour at 80 bytes; 4 samples a second land 14,400 an hour.
	if v := got[2].BytesPerSample; v == nil || math.Abs(*v-800.0/14400) > 1e-12 {
		t.Errorf("trend lane = %+v, want %v a sample", got[2], 800.0/14400)
	}
	for _, l := range got {
		if l.How == "" || l.Samples != 400 {
			t.Errorf("lane %s = %+v, want it to say what was read over 400 samples", l.Lane, l)
		}
	}
}
