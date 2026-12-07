package platformmetric_test

import (
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/platformmetric"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

func TestBytesPerSeriesIsTheLaneOverItsSeries(t *testing.T) {
	t.Parallel()
	if v, ok := platformmetric.BytesPerSeries(1_000_000, 400); !ok || v != 2500 {
		t.Fatalf("bytes per series = %v (%v), want 2500", v, ok)
	}
	if _, ok := platformmetric.BytesPerSeries(1_000_000, 0); ok {
		t.Fatal("no series read as a cost")
	}
}

// A series reports bytes per entity: the real database's series, with a
// sample on each, read through the gateway.
func TestASeriesReportsItsBytesAgainstARealDatabase(t *testing.T) {
	ctx := t.Context()
	gw, err := storage.NewPG(ctx, seededDSN(t))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer gw.Close()
	if _, err := gw.EnsureServerComponent(ctx, "series-bytes"); err != nil {
		t.Fatalf("ensure the server component: %v", err)
	}
	id, err := gw.EnsureServerComponent(ctx, "series-bytes")
	if err != nil {
		t.Fatalf("ensure: %v", err)
	}
	// The platform recorder's own windows are metrics on series: write two.
	rec := platformmetric.NewRecorder(time.Now)
	rec.Gauge(writerclass.DBPoolMax, "", 10)
	rec.Gauge(writerclass.DBPoolIdle, "", 3)
	if err := gw.RecordPlatformMetrics(ctx, rec.Flush(id)); err != nil {
		t.Fatalf("record: %v", err)
	}
	bytes, series, err := gw.SeriesStorage(ctx)
	if err != nil || series < 2 || bytes <= 0 {
		t.Fatalf("series storage = %d bytes over %d series (%v), want both positive", bytes, series, err)
	}
	r2 := platformmetric.NewRecorder(time.Now)
	platformmetric.SeriesBytesSampler(gw)(ctx, r2)
	got := flushed(r2)[writerclass.SeriesBytes][""]
	if got < 100 {
		t.Fatalf("series-bytes = %v, want at least the hundred bytes a series' row and sample cost", got)
	}
}
