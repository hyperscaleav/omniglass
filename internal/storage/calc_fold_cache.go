package storage

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/rules"
)

// Incremental folds (#3103). A combinable metric fold over a long window
// keeps each closed hour's partial per (rule, input, owner) in
// calc_fold_hour, an ordinary logged table, so a computation reads its
// partial edge hour, the kept hours (one small row each), the hours not yet
// kept, and the open tail, rather than every trend row and every raw sample
// of the span. A partial is the
// fold of its hour alone, whatever the window, so a window that slides or
// changes reuses every hour it still covers.
//
// Exactness. A partial is current while its hour has not changed since it was
// read. The trend's mark row carries two fold marks: a sample dated before
// fold_announced_through dirties its owner's key at its hour
// (calc_fold_dirty, a new generation from a sequence, written by the metric
// insert statement), and a fold keeps only hours before fold_closed_through.
// The calc tick moves the announced mark to the current hour, drains the inserts that may have read the old one (the
// trend lock's protocol, drainTrendWrites), then moves the closed mark: every
// change to a kept hour from then on writes a generation. A computation reads
// the generations before it reads any hour's data, in an earlier statement,
// and keeps each partial with the generation it read: a change committed after
// that read carries a newer generation, so the kept partial no longer matches
// and the next computation folds the hour again. An hour's partial depends
// on its own samples alone, and on the key's series existing: a series
// deleted whole writes a generation at -infinity, which every hour reads.
//
// time_in_state keeps nothing: it reads the time-in-state rollup, which is
// sparse (a row only for an hour something happened in), and the transitions
// since its mark, so its read already grows with the series' changes rather
// than the window's hours; a row a closed hour would cost it more for a
// steady series.
//
// Bounds. A computation deletes its kept hours outside the span's whole hours,
// so a (rule, input, owner) keeps at most one row per whole hour of its
// window's span (744 for a month, 8,784 for a year); the rows go with the
// rule's inputs (a rule write rewrites them), its owner, and its owner's
// deselection, and the retention pass removes hours past every fold's reach
// and the generations dirtied before it.

// foldCacheKey is where a fold keeps its hour partials: the rule and the
// input's position (the owner is the computation's).
type foldCacheKey struct {
	rule string
	pos  int
}

// foldKeepsHours is whether a fold keeps hour partials: the combinable metric
// folds, whose hours merge exactly. time_in_state reads the sparse rollup
// (above); a percentile or time_above reads its samples whole (#3166 would
// sketch them).
func foldKeepsHours(f rules.Fold) bool { return f.Reads() == rules.FoldReadsTrends }

// FoldCost is what a calc pass's fold computations cost: how many there
// were, the rows they read (samples, trend rows, rollup rows, transitions and
// kept hour partials), and their wall time.
type FoldCost struct {
	Folds int
	Rows  int64
	Time  time.Duration
}

type foldStatsKey struct{}

// foldStats gathers FoldCost across a pass's computations.
type foldStats struct {
	mu sync.Mutex
	c  FoldCost
}

// withFoldStats is ctx carrying a fresh foldStats every fold read under it
// adds to.
func withFoldStats(ctx context.Context) (context.Context, *foldStats) {
	s := &foldStats{}
	return context.WithValue(ctx, foldStatsKey{}, s), s
}

// foldStatsFrom is the foldStats ctx carries, nil (which adds nothing) for
// none.
func foldStatsFrom(ctx context.Context) *foldStats {
	s, _ := ctx.Value(foldStatsKey{}).(*foldStats)
	return s
}

func (s *foldStats) add(rows int64, took time.Duration) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.c.Folds++
	s.c.Rows += rows
	s.c.Time += took
}

func (s *foldStats) cost() FoldCost {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.c
}

// advanceFoldMarks moves the folds' marks to the current hour once the hour
// has turned: the announced mark first, committed, then the drain (the trend
// lock taken exclusive, waiting out every metric insert that read the old
// mark), then the closed mark, so a fold keeps an hour only once every insert
// that could land in it unmarked has committed. Before the trend compaction
// makes its mark row, no hour is kept. A drain that times out leaves the
// closed mark where it was (the folds read those hours whole meanwhile) for
// the next tick, which tries again: once an hour, it holds the metric inserts
// for at most trendDrainTimeout, as a compaction's announce does.
func (p *PG) advanceFoldMarks(ctx context.Context) error {
	var hour time.Time
	var behind bool
	err := p.pool.QueryRow(ctx, `select date_bin('1 hour', now(), `+trendEpoch+`), fold_closed_through < date_bin('1 hour', now(), `+trendEpoch+`)
		from metric_trend_mark`).Scan(&hour, &behind)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && !behind) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("storage: read the fold marks: %w", err)
	}
	if _, err := p.pool.Exec(ctx, `update metric_trend_mark set fold_announced_through = greatest(fold_announced_through, $1)`, hour); err != nil {
		return fmt.Errorf("storage: announce the fold hours to %s: %w", hour.Format(time.RFC3339), err)
	}
	if err := p.drainTrendWrites(ctx); err != nil {
		return err
	}
	if _, err := p.pool.Exec(ctx, `update metric_trend_mark set fold_closed_through = greatest(fold_closed_through, least($1, fold_announced_through))`, hour); err != nil {
		return fmt.Errorf("storage: close the fold hours to %s: %w", hour.Format(time.RFC3339), err)
	}
	return nil
}

// ceilHour is the first UTC hour boundary at or after t.
func ceilHour(t time.Time) time.Time {
	h := t.UTC().Truncate(time.Hour)
	if h.Before(t) {
		h = h.Add(time.Hour)
	}
	return h
}

// foldCached folds over [start, end) from four disjoint pieces: the leading
// part hour [start, the first whole hour), read as the whole fold reads it
// (an old edge past raw retention read whole from its hour's trend or
// rollup); the closed whole hours, each from its kept partial when current,
// else folded now and kept; and the tail from the last closed hour to end.
// With no closed whole hour in the span it is foldWhole.
func foldCached(ctx context.Context, tx pgx.Tx, key foldCacheKey, owner calcOwner, in rules.TypedInput, f rules.Fold, start, end time.Time, plan calcPlan) (metricFoldResult, error) {
	a, e := ceilHour(start), end.UTC().Truncate(time.Hour)
	if !a.Before(e) {
		return foldWhole(ctx, tx, owner, in, f, start, end, plan)
	}
	kept, err := readKeptHours(ctx, tx, key, owner, in.KeyID, a, e)
	if err != nil {
		return metricFoldResult{}, fmt.Errorf("storage: calc fold %s %s: %w", in.Name(), f, err)
	}
	if !a.Before(kept.closed) {
		return foldWhole(ctx, tx, owner, in, f, start, end, plan)
	}
	return metricCached(ctx, tx, key, owner, in, f, start, end, a, kept, plan)
}

// keptHours is what a fold keeps over the span's whole hours [a, e): closed,
// the end of the hours it may keep (the sooner of e and the lane's closed
// mark); the parts of the current kept hours, merged; and the hours to fold
// now (missing or out of date), with the generation each was read at.
type keptHours struct {
	closed time.Time
	parts  foldParts
	hours  []time.Time
	gens   []int64
}

// readKeptHours reads, in one statement, the lane's closed mark, the
// generations of the owner's key, and the kept partials over [a, e) that
// still match them, and deletes the partials outside [a, e) (an hour the span
// has left, or that a changed window no longer covers). It runs before any
// statement that reads an hour's data, which is what makes a generation read
// here older than whatever it was kept against.
func readKeptHours(ctx context.Context, tx pgx.Tx, key foldCacheKey, owner calcOwner, typeID string, a, e time.Time) (keptHours, error) {
	var out keptHours
	var n, rows int64
	var sum, lo, hi, first, last *float64
	var firstAt, lastAt, covered *time.Time
	err := tx.QueryRow(ctx, `with m as (select coalesce((select least($4::timestamptz, fold_closed_through) from metric_trend_mark), '-infinity'::timestamptz) as b),
			pruned as (
				delete from calc_fold_hour x where x.rule_id = $5::uuid and x.position = $6 and x.owner_id = $1::uuid
					and (x.hour < $3::timestamptz or x.hour >= $4::timestamptz)),
			g as (select d.hour, d.gen from calc_fold_dirty d where d.owner_id = $1::uuid and d.type_id = $2::uuid and d.hour < (select b from m)),
			h as (select h.h, coalesce((select max(g.gen) from g where g.hour = h.h or g.hour = '-infinity'), 0) as gen
				from m, generate_series($3::timestamptz, m.b - interval '1 hour', interval '1 hour') as h(h)
				where m.b > $3::timestamptz),
			k as (select h.h, h.gen, x.hour as kept, x.n, x.sm, x.mn, x.mx, x.fv, x.first_at, x.lv, x.last_at, x.covered_from
				from h left join calc_fold_hour x on x.rule_id = $5::uuid and x.position = $6 and x.owner_id = $1::uuid
					and x.hour = h.h and x.gen = h.gen)
		select greatest((select b from m), $3::timestamptz), coalesce(sum(k.n), 0)::bigint, sum(k.sm), min(k.mn), max(k.mx),
			(array_agg(k.fv order by k.first_at) filter (where k.n > 0))[1], min(k.first_at),
			(array_agg(k.lv order by k.last_at desc) filter (where k.n > 0))[1], max(k.last_at),
			min(k.covered_from), count(k.kept)::bigint,
			coalesce(array_agg(k.h order by k.h) filter (where k.kept is null), '{}'),
			coalesce(array_agg(k.gen order by k.h) filter (where k.kept is null), '{}')
		from k`, owner.id, typeID, a, e, key.rule, key.pos).Scan(&out.closed, &n, &sum, &lo, &hi, &first, &firstAt, &last, &lastAt,
		&covered, &rows, &out.hours, &out.gens)
	if err != nil {
		return out, err
	}
	if n > 0 && sum != nil && lo != nil && hi != nil && first != nil && last != nil && firstAt != nil && lastAt != nil && covered != nil {
		out.parts = foldParts{n: n, sum: *sum, lo: *lo, hi: *hi, first: *first, last: *last, firstAt: *firstAt, lastAt: *lastAt, covered: *covered}
	}
	out.parts.rows = rows
	return out, nil
}

// foldHourColumns is calc_fold_hour's partial columns, in the order the
// per-hour folds yield them.
const foldHourColumns = `n, sm, mn, mx, fv, first_at, lv, last_at, covered_from, rows_read`

// metricCached is foldCached for a combinable metric fold.
func metricCached(ctx context.Context, tx pgx.Tx, key foldCacheKey, owner calcOwner, in rules.TypedInput, f rules.Fold, start, end, a time.Time, kept keptHours, plan calcPlan) (metricFoldResult, error) {
	wrap := func(err error) (metricFoldResult, error) {
		return metricFoldResult{}, fmt.Errorf("storage: calc fold %s %s: %w", in.Name(), f, err)
	}
	parts := kept.parts
	if start.Before(a) {
		edge, err := combinableParts(ctx, tx, combinableFoldSQL(plan.days), owner.id, in.KeyID, in.Instance, start, a, plan.trendDays)
		if err != nil {
			return wrap(err)
		}
		parts.merge(edge)
	}
	if len(kept.hours) > 0 {
		// Each hour folded as the whole span's read folds it (the same
		// statement over the hour), kept with the generation read before.
		now, err := combinableParts(ctx, tx, `with u as (select * from unnest($5::timestamptz[], $6::bigint[]) as u(h, gen)),
				x as (select u.h, u.gen, f.* from u cross join lateral (`+
			combinableFoldSQLOver(plan.days, "u.h", "u.h + interval '1 hour'", "$4")+`) as f(`+foldHourColumns+`)),
				ins as (insert into calc_fold_hour (rule_id, position, `+owner.col()+`, hour, gen, `+foldHourColumns+`)
					select $7::uuid, $8, $1::uuid, x.h, x.gen, `+foldHourColumns+` from x order by x.h
					on conflict (rule_id, position, owner_id, hour) do update set gen = excluded.gen, n = excluded.n, sm = excluded.sm,
						mn = excluded.mn, mx = excluded.mx, fv = excluded.fv, first_at = excluded.first_at, lv = excluded.lv,
						last_at = excluded.last_at, covered_from = excluded.covered_from, rows_read = excluded.rows_read)
			select coalesce(sum(x.n), 0)::bigint, sum(x.sm), min(x.mn), max(x.mx),
				(array_agg(x.fv order by x.first_at) filter (where x.n > 0))[1], min(x.first_at),
				(array_agg(x.lv order by x.last_at desc) filter (where x.n > 0))[1], max(x.last_at), min(x.covered_from),
				coalesce(sum(x.rows_read), 0)::bigint
			from x`, owner.id, in.KeyID, in.Instance, plan.trendDays, kept.hours, kept.gens, key.rule, key.pos)
		if err != nil {
			return wrap(err)
		}
		parts.merge(now)
	}
	if kept.closed.Before(end) {
		tail, err := combinableParts(ctx, tx, combinableFoldSQL(plan.days), owner.id, in.KeyID, in.Instance, kept.closed, end, plan.trendDays)
		if err != nil {
			return wrap(err)
		}
		parts.merge(tail)
	}
	return parts.result(in, f)
}

// PruneCalcFoldHours deletes up to limit kept fold hours before before (past
// every fold's reach: the retention pass's longest window), and then the
// fold generations dirtied before it, and returns how many rows it deleted.
// The hours go first: a generation is pruned only once every partial kept
// before it was dirtied (an hour before its dirtied_at) is gone, so no
// partial outlives the generation that outdated it.
func (p *PG) PruneCalcFoldHours(ctx context.Context, before time.Time, limit int) (int64, error) {
	if limit <= 0 {
		return 0, fmt.Errorf("storage: prune calc fold hours: limit %d, want at least 1", limit)
	}
	tag, err := p.pool.Exec(ctx, `delete from calc_fold_hour where ctid = any(array(
		select ctid from calc_fold_hour where hour < $1 limit $2))`, before, limit)
	if err != nil {
		return 0, fmt.Errorf("storage: prune calc fold hours: %w", err)
	}
	n := tag.RowsAffected()
	if left := int64(limit) - n; left > 0 {
		gens, err := p.pool.Exec(ctx, `delete from calc_fold_dirty where ctid = any(array(
			select ctid from calc_fold_dirty where dirtied_at < $1
				and not exists (select 1 from calc_fold_hour where hour < $1 limit 1) limit $2))`, before, left)
		if err != nil {
			return n, fmt.Errorf("storage: prune calc fold generations: %w", err)
		}
		n += gens.RowsAffected()
	}
	return n, nil
}
