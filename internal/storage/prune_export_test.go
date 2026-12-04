package storage

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// ExportPruneSamplesSQL is one lane's prune statements by owner arc, for the
// external test that plans each and holds its probe to an index (#417).
func ExportPruneSamplesSQL(lane string) map[string]string {
	out := map[string]string{}
	for _, arc := range sampleArcs {
		out[arc] = pruneSamplesSQL(lane, arc, false)
	}
	return out
}

// ExportPruneLogsSQL is one log table's prune statements, "rated" (by the
// levels in $3) and "unrated", for the external access-path test (#417).
func ExportPruneLogsSQL(table string) map[string]string {
	return map[string]string{"rated": pruneLogsSQL(table, "rated"), "unrated": pruneLogsSQL(table, "unrated")}
}

// ExportPruneSamplesOfTypeSQL is one lane's typed prune statements by owner
// arc ($3 one type's id), for the same access-path test (#417).
func ExportPruneSamplesOfTypeSQL(lane string) map[string]string {
	out := map[string]string{}
	for _, arc := range sampleArcs {
		out[arc] = pruneSamplesSQL(lane, arc, true)
	}
	return out
}

// ExportPruneMetricSampleSQL is the metric lane's prune statement over one
// partition (a sanitized name), the lane's or a typed one, for the
// access-path test (#1275).
func ExportPruneMetricSampleSQL(part string, typed bool) string {
	return pruneMetricSampleSQL(part, typed)
}

// MakeMetricDays makes the metric partition of each instant's day, as the
// ingest does for a sample whose day has none, so a test that plants rows
// in the past through SQL has somewhere to land them.
func (p *PG) MakeMetricDays(ctx context.Context, at ...time.Time) error {
	_, err := p.ensureMetricDays(ctx, at)
	return err
}

// ExportMetricNewestSQL is one metric series' newest raw row read ($1 the
// series id), for the test that plans it (#1275).
func ExportMetricNewestSQL() string { return metricNewestRawSQL("$1::bigint") }

// ExportMetricAsOfRawSQL is one metric series' newest raw row before an
// instant ($1 the series id, $2 the instant), for the test that plans it.
func ExportMetricAsOfRawSQL() string { return metricAsOfRawSQL("$1::bigint", "$2::timestamptz") }

// ExportMetricAsOfSQL is the series' newest sample before an instant ($1 the
// series id, $2 the instant) over the metric lane's days, and
// ExportMetricReadBeforeSQL the series read of the same, newest first: the
// two a test holds equal.
func ExportMetricAsOfSQL(lane string) string {
	return metricAsOfSQL("$1::bigint", "$2::timestamptz", lane) + ""
}

func ExportMetricReadBeforeSQL(lane string) string {
	return `select r.ts, r.value from (` + metricReadSQL("$1::bigint", "'-infinity'::timestamptz", "$2::timestamptz", lane) + `) r order by ` + metricSampleOrder("r", true) + ` limit 1`
}

// ExportMetricCoverageGap is the check the roll refuses an uncovered day by
// (#1527).
func ExportMetricCoverageGap(parts []MetricPartition, from, to time.Time) (time.Time, bool) {
	return metricCoverageGap(parts, from, to)
}

// ExportMetricRollDays is the days the roll keeps a partition for at a
// given now (#1567).
func ExportMetricRollDays(now time.Time) []time.Time { return metricRollDays(now) }

// ExportIsPartitionRoutingMiss is the classifier the ingest retries a write by
// when no metric partition covers a row (#420).
func ExportIsPartitionRoutingMiss(err error) bool { return isPartitionRoutingMiss(err) }

// SetMetricTrendMark stands both of the trend compaction's marks (#1276) at
// through, so a test of the metric prune, which never passes the compacted
// mark, can stand it where it wants it.
func (p *PG) SetMetricTrendMark(ctx context.Context, through time.Time) error {
	return setMetricTrendMarks(ctx, p.pool, through)
}

// MetricTrendMarks reads the trend compaction's announced and compacted marks
// (#1276), ok false before its first pass.
func (p *PG) MetricTrendMarks(ctx context.Context) (announced, compacted time.Time, ok bool, err error) {
	m, ok, err := metricTrendMarks(ctx, p.pool)
	return m.announced, m.compacted, ok, err
}

// TrendLockKey is the advisory lock the metric insert holds shared and the
// compaction's drain takes exclusive (#1276).
const TrendLockKey = trendLockKey

// WriteMetricSamplesIn runs the ingest's metric write (writeMetricSamples, the
// production insert) in tx and leaves it open, so a test can hold a batch
// uncommitted against a trend compaction (#1276).
func (p *PG) WriteMetricSamplesIn(ctx context.Context, tx pgx.Tx, w KeyWriter, evs []MetricSampleWrite) error {
	return p.writeMetricSamples(ctx, tx, w, evs)
}
