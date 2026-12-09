package storage

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// TrendFootprint is what folding some metric samples into hourly trends adds
// to disk (#3281): the trend rows the fold wrote, the distinct series among
// them, and how many bytes metric_trend grew by, its indexes included.
type TrendFootprint struct {
	Rows   int64
	Series int64
	Bytes  int64
}

// txBeginner is a connection a transaction can be begun on.
type txBeginner interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

// MeasureMetricTrendFootprint folds every observed metric sample with an id
// after afterID into metric_trend, one row per series and hour, with the
// compaction's own fold (trendAggregates), reads what the table grew by, and
// rolls the fold back. It is a measurement, not a compaction: a short bench
// run closes no hour (the compaction waits MetricTrendHorizon), so the trend
// tier's bytes a row can be read only this way. Nothing it writes commits.
func MeasureMetricTrendFootprint(ctx context.Context, conn txBeginner, afterID int64) (TrendFootprint, error) {
	var out TrendFootprint
	tx, err := conn.Begin(ctx)
	if err != nil {
		return out, fmt.Errorf("storage: measure the trend footprint: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	size := func() (int64, error) {
		var n int64
		err := tx.QueryRow(ctx, `select pg_total_relation_size('metric_trend')`).Scan(&n)
		return n, err
	}
	before, err := size()
	if err != nil {
		return out, fmt.Errorf("storage: measure the trend footprint: %w", err)
	}
	hour := `date_bin('1 hour', m.ts, ` + trendEpoch + `)`
	if err := tx.QueryRow(ctx, `with ins as (
			insert into metric_trend `+trendColumns+`
			select `+trendAggregates(hour)+`
			from metric m join metric_series s on s.id = m.series_id and `+trendedSeries("s")+`
			where m.id > $1
			group by m.series_id, `+hour+` `+trendUpsert+`
			returning series_id)
		select count(*), count(distinct series_id) from ins`, afterID).Scan(&out.Rows, &out.Series); err != nil {
		return out, fmt.Errorf("storage: measure the trend footprint: %w", err)
	}
	after, err := size()
	if err != nil {
		return out, fmt.Errorf("storage: measure the trend footprint: %w", err)
	}
	out.Bytes = after - before
	return out, nil
}
