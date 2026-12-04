package storage

import (
	"context"
	"strconv"
	"time"

	"github.com/hyperscaleav/omniglass/internal/rules"
)

// SetCalcServeHook installs a hook the calc drain calls at each stage of
// serving a mark ("taken": the mark is deleted in the serving transaction,
// before the compute), so a test can hold a serve mid-transaction or fail
// it. Declared in a _test.go file: it exists only in the test binary.
func (p *PG) SetCalcServeHook(h func(stage string) error) { p.calcHook = h }

// WriteMetricHeld is InsertMetricSamples with a pause before the commit: the
// batch has marked and written, and holds its locks until hold returns.
func (p *PG) WriteMetricHeld(ctx context.Context, w KeyWriter, evs []MetricSampleWrite, hold func()) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := p.writeMetricSamples(ctx, tx, w, evs); err != nil {
		return err
	}
	hold()
	return tx.Commit(ctx)
}

// ExportCalcProbeSQL is the sample write's calc rule probe, for the EXPLAIN
// guard (TestCalcProbeUsesTheInputIndexes), and the lanes and names it binds
// for keys given as lane:name.
func ExportCalcProbeSQL(keys []string) (string, []string, []string) {
	lanes, names := calcProbeArgs(keys)
	return calcProbeSQL, lanes, names
}

// SetCalcPreviewOwnerCap lowers the calc preview's owner cap for a test,
// returning the restore.
func SetCalcPreviewOwnerCap(n int) func() {
	was := calcPreviewOwnerCap
	calcPreviewOwnerCap = n
	return func() { calcPreviewOwnerCap = was }
}

// SetCalcPreviewWorkCap lowers the calc preview's work cap for a test,
// returning the restore.
func SetCalcPreviewWorkCap(n int) func() {
	was := calcPreviewWorkCap
	calcPreviewWorkCap = n
	return func() { calcPreviewWorkCap = was }
}

// ExportFoldDue is when a fold over a window computed at now is next due
// (#3168): the sooner of the window's boundary and a minute on.
var ExportFoldDue = foldDue

// FoldMetricOver folds a metric key on a component over [from, to) by fold
// (#3170), as a fold input reads it on the calc tick, in a transaction it
// rolls back: the number, whether there was one, and the first instant
// covered.
func (p *PG) FoldMetricOver(ctx context.Context, componentID, key, instance, fold string, from, to time.Time) (float64, bool, time.Time, error) {
	f, err := rules.ParseFold(fold)
	if err != nil {
		return 0, false, time.Time{}, err
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return 0, false, time.Time{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var keyID string
	if err := tx.QueryRow(ctx, `select id::text from metric_type where name = $1`, key).Scan(&keyID); err != nil {
		return 0, false, time.Time{}, err
	}
	s, err := p.platformSettings(ctx, tx)
	if err != nil {
		return 0, false, time.Time{}, err
	}
	in := rules.TypedInput{Alias: "x", Key: key, KeyID: keyID, Lane: rules.LaneMetric, Instance: instance}
	m, err := foldMetric(ctx, tx, componentID, in, f, from, to, strconv.Itoa(s.Retention.MetricDays), s.Retention.TrendDays)
	return m.value, m.ok, m.from, err
}
