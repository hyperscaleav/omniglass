package storage_test

import (
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// TestTrendFootprintFoldsAndRollsBack: measuring the trend tier's footprint
// folds the samples after an id into one trend row per observed series and
// hour, reports the bytes metric_trend grew by, and leaves no row behind; a
// calculated series has no trend and is not counted.
func TestTrendFootprintFoldsAndRollsBack(t *testing.T) {
	t.Parallel()
	f := newTrendRig(t)
	var afterID int64
	if err := f.conn.QueryRow(f.ctx, `select coalesce(max(id), 0) from metric`).Scan(&afterID); err != nil {
		t.Fatal(err)
	}
	h := time.Now().UTC().Add(-3 * time.Hour).Truncate(time.Hour)
	for i := range 4 {
		f.plant(h.Add(time.Duration(i)*20*time.Minute), "observed", float64(i)) // two hours
	}
	f.plant(h.Add(5*time.Minute), "calculated", 7)

	got, err := storage.MeasureMetricTrendFootprint(f.ctx, f.conn, afterID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Rows != 2 || got.Series != 1 || got.Bytes <= 0 {
		t.Fatalf("footprint %+v, want 2 rows of 1 series and the bytes they took", got)
	}
	var left int
	if err := f.conn.QueryRow(f.ctx, `select count(*) from metric_trend`).Scan(&left); err != nil {
		t.Fatal(err)
	}
	if left != 0 {
		t.Fatalf("%d trend rows left behind, want the fold rolled back", left)
	}
}
