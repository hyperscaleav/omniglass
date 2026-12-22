package storage

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/window"
)

// A fold input (#3168, epic #3103) reads its key over a standard window and
// folds it into one number on the server: one aggregate statement over the
// owner's series of the key, never the samples loaded into Go.

// calcFoldRefresh is how soon a windowed fold is due again with no new
// sample: a share moves as its span's covered part grows, so a fold is
// recomputed each minute (and at a calendar window's boundary, if sooner).
const calcFoldRefresh = time.Minute

// calcFoldSpan is the span one fold read: the window's resolved span, and the
// part of it recorded data covers ([CoveredFrom, CoveredThrough); zero when
// the fold found no value).
type calcFoldSpan struct {
	Window                      window.Span
	CoveredFrom, CoveredThrough time.Time
}

// calcFold is one fold's result on an owner: the number it binds (ok false
// when the key held no value in or carried into the span: the input is
// missing), the span it read, and when it is next due.
type calcFold struct {
	value float64
	ok    bool
	span  calcFoldSpan
	due   *time.Time
}

// foldDue is when a fold over w computed at now is next due: the sooner of
// the window's next boundary (a calendar window's) and now plus
// calcFoldRefresh. A previous(...) calendar window's span is closed, so
// nothing in it moves until the boundary: it is due then alone. A rolling
// window, previous(...) or not, moves continuously.
func foldDue(w window.Window, now time.Time) time.Time {
	if w.Prev && !w.Rolling() {
		return w.NextBoundary(now)
	}
	due := now.Add(calcFoldRefresh)
	if b := w.NextBoundary(now); !b.IsZero() && b.Before(due) {
		due = b
	}
	return due
}

// timeInStateSQL folds a property series into the seconds it held a value
// over a read span [$4, $5): the owner's own rows of the key (on the owner's
// arc column col, a component's or a system's own; $1 owner, $2 type,
// $3 instance), observed and calculated as a current-value read takes them,
// in the span, and the newest row at or before the span's start (the value
// carried in), counted from the start. Each row holds its value until the
// next row (lead(ts)), the last one until the read's end. It returns the
// first instant covered (null when no row is in or carried into the span) and
// the seconds the value equalled $6. One range read of the series index
// (property_series_idx: owner, type, instance, ts), bounded by the span's
// transitions; nothing is loaded into Go but the two figures. A system's
// series is read by property_system_owner_idx (type, system), a health
// series holding its transitions alone.
func timeInStateSQL(col string) string {
	return timeInStateSQLOver(col, "$4::timestamptz", "$5::timestamptz", "$6")
}

// timeInStateSQLOver is timeInStateSQL over the span [from, to) and the value
// value, each an SQL expression (a fold's partial hours read it per hour,
// #3103), with a third column: how many rows it folded.
func timeInStateSQLOver(col, from, to, value string) string {
	from, to = "("+from+")", "("+to+")"
	return `with s as (
		select p.value #>> '{}' as v, p.ts, p.id from property p
		where p.` + col + ` = $1::uuid and p.property_type_id = $2::uuid and p.instance = $3
			and p.provenance in ('observed', 'calculated') and p.ts > ` + from + ` and p.ts < ` + to + `
		union all
		(select p.value #>> '{}', ` + from + `::timestamptz, p.id from property p
		where p.` + col + ` = $1::uuid and p.property_type_id = $2::uuid and p.instance = $3
			and p.provenance in ('observed', 'calculated') and p.ts <= ` + from + `
		order by p.ts desc, p.id desc limit 1)),
	t as (select v, ts, lead(ts, 1, ` + to + `::timestamptz) over (order by ts, id) as until from s)
	select min(ts), coalesce(sum(extract(epoch from until - ts)) filter (where v = ` + value + `), 0)::float8, count(*)::bigint from t`
}

// readTimeInState is the seconds a property series held value over [start,
// end), and the first instant of it covered (nil when the series held no
// value in or carried into it). The span's whole hours the time-in-state
// rollup answers for are read from it (#3169), the rest from transitions
// (timeInStateSQL): the hours after the rollup's mark, and a leading part
// hour before its first. That leading part is read exactly from transitions
// while they carry a value into the span's start; once they no longer do
// (pruned) and the rollup holds the hour, the hour is read from the rollup
// whole, coverage starting where the rollup says the series first held a
// value in it, so the state says exactly what was read.
func readTimeInState(ctx context.Context, tx pgx.Tx, owner calcOwner, typeID, instance, value string, start, end time.Time) (*time.Time, float64, int64, error) {
	var rows int64
	transitions := func(a, b time.Time) (*time.Time, float64, error) {
		var from *time.Time
		var held float64
		var n int64
		if err := tx.QueryRow(ctx, timeInStateSQL(owner.col()), owner.id, typeID, instance, a, b, value).Scan(&from, &held, &n); err != nil {
			return nil, 0, err
		}
		rows += n
		return from, held, nil
	}
	rollup := func(a time.Time) (PropertyStateHeld, error) {
		r, err := propertyStateHeld(ctx, tx, owner.kind, owner.id, typeID, instance, window.Span{Start: a, End: end})
		rows += r.Rows
		return r, err
	}
	r, err := rollup(start)
	if err != nil {
		return nil, 0, rows, err
	}
	if !r.From.Before(r.Through) {
		from, held, err := transitions(start, end)
		return from, held, rows, err
	}
	var edgeFrom *time.Time
	var edgeHeld float64
	if start.Before(r.From) {
		ef, eh, err := transitions(start, r.From)
		if err != nil {
			return nil, 0, rows, err
		}
		edgeFrom, edgeHeld = ef, eh
		if ef == nil || !ef.Equal(start) {
			whole, err := rollup(r.From.Add(-time.Hour))
			if err != nil {
				return nil, 0, rows, err
			}
			if whole.From.Before(r.From) {
				r, edgeFrom, edgeHeld = whole, nil, 0
			}
		}
	}
	held := r.Held[value].Seconds() + edgeHeld
	from := edgeFrom
	if from == nil && !r.CoveredFrom.IsZero() {
		c := r.CoveredFrom
		from = &c
	}
	if r.Through.Before(end) {
		tf, th, err := transitions(r.Through, end)
		if err != nil {
			return nil, 0, rows, err
		}
		held += th
		if from == nil && tf != nil {
			from = tf
		}
	}
	return from, held, rows, nil
}

// readCalcFold folds an input's key on an owner over its window, the span
// resolved at the database clock's now: the read covers [span start, the
// sooner of the span's end and now). The share is the seconds the key held
// the fold's value over the covered seconds, where coverage starts at the
// span's start when a value is carried in, else at the key's first row in
// the span (an owner created mid-window covers less). An input naming an
// instance reads that instance, else the aggregate instance ”.
// The series is the owner's own: a component's, or a system's own (#3171),
// never a system's members'.
//
// A metric fold reads the owner's series of the key the same way
// (foldMetric): plan is the rule's plan, whose days the series read takes and
// whose trend days bound the trends a combinable fold reads.
//
// key names where the fold keeps its closed hours' partials (#3103): the
// rule's input on this owner, nil for a computation that keeps none (a
// preview), which reads the whole span (foldOver).
func (p *PG) readCalcFold(ctx context.Context, tx pgx.Tx, owner calcOwner, in rules.TypedInput, plan calcPlan, key *foldCacheKey) (calcFold, error) {
	w, f, err := rules.FoldInput(in)
	if err != nil {
		// A stored fold the compile check would refuse: the plan never gets
		// here with one.
		return calcFold{}, &calcValueError{msg: fmt.Sprintf("input %s: %v", in.Alias, err)}
	}
	// The tier is checked again here, not only at write: a retention lowered
	// under an enabled fold's reach (the setting, or the type's own) would
	// otherwise read a span whose start is pruned away. The owner's state
	// carries the refusal as its error.
	t, err := p.foldTierOf(ctx, tx, rules.CalcInput{Key: in.Key, KeyID: in.KeyID, Lane: in.Lane}, f)
	if err != nil {
		return calcFold{}, err
	}
	if msg := foldReachRefusal(f, w, t); msg != "" {
		return calcFold{}, &calcValueError{msg: fmt.Sprintf("input %s: %s", in.Alias, msg)}
	}
	var now time.Time
	if err := tx.QueryRow(ctx, `select now()`).Scan(&now); err != nil {
		return calcFold{}, fmt.Errorf("storage: calc fold clock: %w", err)
	}
	span := w.Resolve(now)
	end := span.End
	if now.Before(end) {
		end = now
	}
	// Due whether or not the key held a value: an owner whose values all lie
	// past a previous(...) span, or before a calendar one, holds one once the
	// span moves, and no transition need arrive to say so.
	due := foldDue(w, now)
	out := calcFold{span: calcFoldSpan{Window: span}, due: &due}
	if !end.After(span.Start) {
		return out, nil
	}
	began := time.Now()
	m, err := p.foldOver(ctx, tx, owner, in, f, span.Start, end, plan, key)
	if err != nil {
		return calcFold{}, err
	}
	foldStatsFrom(ctx).add(m.rows, time.Since(began))
	if !m.ok {
		return out, nil
	}
	out.value, out.ok = m.value, true
	out.span.CoveredFrom, out.span.CoveredThrough = m.from, end
	return out, nil
}

// foldOver folds an input's key on an owner over [start, end) by f: through
// the kept hour partials when key names where to keep them and the fold is
// one that keeps them (foldCached), else over the whole span, every row read
// (foldWhole, the full recompute the kept path must equal).
func (p *PG) foldOver(ctx context.Context, tx pgx.Tx, owner calcOwner, in rules.TypedInput, f rules.Fold, start, end time.Time, plan calcPlan, key *foldCacheKey) (metricFoldResult, error) {
	if key != nil && foldKeepsHours(f) {
		return foldCached(ctx, tx, *key, owner, in, f, start, end, plan)
	}
	return foldWhole(ctx, tx, owner, in, f, start, end, plan)
}

// foldWhole is a fold over the whole span [start, end), reading every row of
// it: time_in_state as the share of the covered seconds the value was held,
// a metric fold as foldMetric reads it.
func foldWhole(ctx context.Context, tx pgx.Tx, owner calcOwner, in rules.TypedInput, f rules.Fold, start, end time.Time, plan calcPlan) (metricFoldResult, error) {
	if f.Kind != rules.FoldTimeInState {
		return foldMetric(ctx, tx, owner.id, in, f, start, end, plan.days, plan.trendDays)
	}
	from, held, rows, err := readTimeInState(ctx, tx, owner, in.KeyID, in.Instance, f.Value, start, end)
	if err != nil {
		return metricFoldResult{}, fmt.Errorf("storage: calc fold %s %s: %w", in.Name(), f, err)
	}
	return shareOf(from, held, end, rows), nil
}

// shareOf is time_in_state's number: the seconds held over the seconds
// covered from from to end (missing when nothing was covered). It is exactly
// 1 when the state held throughout and exactly 0 when it never held.
func shareOf(from *time.Time, held float64, end time.Time, rows int64) metricFoldResult {
	if from == nil {
		return metricFoldResult{rows: rows}
	}
	// Both spans are whole microseconds (the database's clock grain). Held is
	// a sum of float parts, so round it to microseconds before comparing: a
	// state held throughout then reads exactly 1, not a hair under (#3296).
	covered := end.Sub(*from).Microseconds()
	if covered <= 0 {
		return metricFoldResult{rows: rows}
	}
	heldUS := int64(math.Round(held * 1e6))
	value := 0.0
	switch {
	case heldUS >= covered:
		value = 1
	case heldUS > 0:
		value = float64(heldUS) / float64(covered)
	}
	return metricFoldResult{value: value, ok: true, from: *from, rows: rows}
}

// foldCarryLookback is how far before a span time_above looks for the value
// carried into it: the newest sample in the day before the span's start.
// A metric is sampled on a cadence, so a sample older than a day carries
// nothing a reading would trust.
const foldCarryLookback = 24 * time.Hour

// metricFoldSeries is the owner's series of the key (alias s) a metric fold
// reads ($1 owner, $2 type, $3 instance): observed and calculated, as a
// current-value read takes them, the input's instance, else the aggregate
// instance ”.
const metricFoldSeries = `s.owner_id = $1::uuid and s.metric_type_id = $2::uuid and s.instance = $3
	and s.provenance in ('observed', 'calculated')`

// combinableFoldSQL folds the owner's series of a key over [$4, $5) into the
// parts every combinable fold is made of: the count, sum, least and greatest,
// the first sample and when it fell, the last and when it fell. lane is the
// metric lane's days (the series read's), $6 the trend tier's days.
//
// A series with hourly trends (an observed one) reads its trends for the
// span's whole hours from lo, the first whole hour in the span the trends
// still hold, to hi, the sooner of the span's last whole hour and the
// compacted mark, each hour but one a late sample has dirtied and the
// recompute has not yet folded again (the series' dirty hours read once, by
// one probe of their key, and held as a list); and the series read for
// [span start, lo) and [hi, span end) (the partial hours at each edge and
// the hours past the mark) and for each dirty hour alone (#3103: an hour's
// trend is good whatever an earlier hour holds, so one pending dirty hour
// costs its own samples, not every sample after it). A dirty hour past the
// series' raw retention (its type's retention_days, else the lane's) reads
// its trend, as the recompute does (recomputeDirtyChunk's intact rule): its
// samples are pruned or about to be, and the recompute keeps the trend it
// has. The old edge's hour, past raw retention by its own test, likewise. Each hour is read once, from one of them, so the fold equals the
// fold of the samples. A series without trends (a calculated one) reads the
// series read for the whole span.
//
// The old edge: when the span starts inside an hour whose samples are past
// the series' raw retention (its type's retention_days, else the lane's),
// the samples of [span start, lo) are pruned or about to be, so the read
// starts at that hour's start instead (read_from) and takes the hour whole
// from its trend, provided the trend holds it (closed, not dirty, inside
// the trend window). The fold is then the fold of the samples from that
// hour's start, and the coverage (the last column, c0 of each piece: a
// sample's instant, a trend hour's first sample, the edge hour's start)
// says so: it starts at that hour's start, before the span's. The newest
// edge is never past raw retention, so it is always read from its samples.
//
// A trend hour's first and last are placed by when they fell (first_ts and
// last_ts, #3170; the hour's start and end for a row folded before them), so
// first and last are the span's first and last samples across every series:
// ordered by instant, then series, then lineage and landing order, as the
// series read orders one instant's samples (metricLineageOrder).
func combinableFoldSQL(lane string) string {
	return combinableFoldSQLOver(lane, "$4::timestamptz", "$5::timestamptz", "$6::int")
}

// combinableFoldSQLOver is combinableFoldSQL over the span [from, to) with
// the trend tier's days trendDays, each an SQL expression (a fold's partial
// hours read it per hour, #3103), with a last column: how many rows it folded
// (samples and trend rows).
func combinableFoldSQLOver(lane, from, to, trendDays string) string {
	return combinableFoldOver(combinableFoldTemplate(lane, false), from, to, trendDays)
}

// combinableHoursSQLOver is combinableFoldSQLOver's parts per UTC hour of
// [from, to) that holds a sample, each row led by its hour (#3103): one read
// of the span's trends and one of its samples, grouped, never a read per
// hour. An hour is read from the tier the whole span's read takes it from, so
// each hour's parts are what the whole read folds of that hour.
func combinableHoursSQLOver(lane, from, to, trendDays string) string {
	return combinableFoldOver(combinableFoldTemplate(lane, true), from, to, trendDays)
}

func combinableFoldOver(sql, from, to, trendDays string) string {
	sql = strings.ReplaceAll(sql, "$4::timestamptz", "("+from+")::timestamptz")
	sql = strings.ReplaceAll(sql, "$5::timestamptz", "("+to+")::timestamptz")
	return strings.ReplaceAll(sql, "$6::int", "("+trendDays+")::int")
}

func combinableFoldTemplate(lane string, hourly bool) string {
	read := func(from, to string) string { return metricReadSQL("b.id", from, to, lane) }
	const sample = `r.ts as k0, r.ts as k1, r.ts as c0, 1::bigint as n, r.value as sm, r.value as mn, r.value as mx, r.value as fv, r.value as lv,
			b.id as sid, r.source_rule, r.source_rule_version, r.source_rule_id, r.ord, date_bin('1 hour', r.ts, ` + trendEpoch + `) as hr`
	head, tail := "", ""
	if hourly {
		head, tail = "p.hr, ", " group by p.hr"
	}
	edge := `date_bin('1 hour', $4::timestamptz, ` + trendEpoch + `)`
	return `with e as (
			select s.id, s.provenance, case when ` + trendedSeries("s") + ` and $4::timestamptz > ` + edge + `
					and $4::timestamptz < now() - make_interval(days => coalesce(mt.retention_days, ` + lane + `::int))
					and ` + edge + ` >= now() - make_interval(days => $6::int)
					and ` + edge + ` + interval '1 hour' <= coalesce((select tm.compacted_through from metric_trend_mark tm), '-infinity')
				then ` + edge + ` else $4::timestamptz end as read_from,
				now() - make_interval(days => coalesce(mt.retention_days, ` + lane + `::int)) as raw_from
			from metric_series s join metric_type mt on mt.id = s.metric_type_id
			where ` + metricFoldSeries + `),
		b as (
			select e.id, e.read_from, x.lo, greatest(x.lo, least(date_bin('1 hour', $5::timestamptz, ` + trendEpoch + `),
				coalesce((select tm.compacted_through from metric_trend_mark tm), '-infinity'))) as hi,
				array(select td.hour from metric_trend_dirty td where td.series_id = e.id and td.hour >= x.lo
					and td.hour >= e.raw_from and td.hour < least(date_bin('1 hour', $5::timestamptz, ` + trendEpoch + `),
						coalesce((select tm.compacted_through from metric_trend_mark tm), '-infinity'))) as dh
			from e
			cross join lateral (select case when ` + trendedSeries("e") + ` then least($5::timestamptz,
				date_bin('1 hour', greatest(e.read_from, now() - make_interval(days => $6::int)) - interval '1 microsecond', ` + trendEpoch + `)
					+ interval '1 hour')
				else $5::timestamptz end as lo) x),
		p as (
			select ` + sample + ` from b cross join lateral (` + read("b.read_from", "b.lo") + `) r
			union all
			select ` + sample + ` from b cross join lateral (` + read("b.hi", "$5::timestamptz") + `) r
			union all
			select ` + sample + ` from b cross join lateral unnest(b.dh) as td(hour)
				cross join lateral (` + read("td.hour", "td.hour + interval '1 hour'") + `) r
			where td.hour < b.hi
			union all
			select coalesce(t.first_ts, t.hour), coalesce(t.last_ts, t.hour + interval '1 hour' - interval '1 microsecond'),
				case when t.hour < $4::timestamptz then t.hour else coalesce(t.first_ts, t.hour) end,
				t.count::bigint, t.sum, t.min, t.max, t.first, t.last,
				b.id, null::text, null::bigint, null::uuid, null::bigint, t.hour
			from b join metric_trend t on t.series_id = b.id and t.hour >= b.lo and t.hour < b.hi
			where t.hour <> all(b.dh))
		select ` + head + `coalesce(sum(p.n), 0)::bigint, sum(p.sm)::float8, min(p.mn)::float8, max(p.mx)::float8,
			(array_agg(p.fv order by p.k0, p.sid, ` + metricLineageOrder("p", false) + `))[1]::float8, min(p.k0),
			(array_agg(p.lv order by p.k1 desc, p.sid desc, ` + metricLineageOrder("p", true) + `))[1]::float8, max(p.k1), min(p.c0),
			count(*)::bigint
		from p` + tail
}

// percentileFoldSQL is the percentile $4 (a fraction) of the owner's
// samples of a key over [$5, $6) (percentile_cont, interpolating between the
// two nearest), read from the samples alone (the trends cannot rebuild it),
// and the first sample's instant. lane is the metric lane's days.
func percentileFoldSQL(lane string) string {
	return `select percentile_cont($4::float8) within group (order by r.value)::float8, min(r.ts), count(*)::bigint
		from metric_series s cross join lateral (` + metricReadSQL("s.id", "$5::timestamptz", "$6::timestamptz", lane) + `) r
		where ` + metricFoldSeries
}

// timeAboveFoldSQL is the seconds the owner's samples of a key were above $4
// over [$5, $6), read from the samples alone: each sample holds its value
// until the next (across the owner's series of the key, in the series read's
// order), the last until the span's end, and the newest sample in the
// lookback before the span ($7, foldCarryLookback) is carried in and counts
// from the span's start, as time_in_state carries a transition. It returns
// the first instant covered (the span's start when a value was carried in)
// and the seconds. lane is the metric lane's days.
func timeAboveFoldSQL(lane string) string {
	read := func(from, to string) string { return metricReadSQL("s.id", from, to, lane) }
	return `with x as (
			select r.ts, 1 as o, r.value, s.id as sid, r.source_rule, r.source_rule_version, r.source_rule_id, r.ord
			from metric_series s cross join lateral (` + read("$5::timestamptz", "$6::timestamptz") + `) r
			where ` + metricFoldSeries + `
			union all
			(select $5::timestamptz, 0, c.value, c.sid, c.source_rule, c.source_rule_version, c.source_rule_id, c.ord
			from (select r.ts, r.value, s.id as sid, r.source_rule, r.source_rule_version, r.source_rule_id, r.ord
				from metric_series s cross join lateral (` + read("$5::timestamptz - $7::interval", "$5::timestamptz") + `) r
				where ` + metricFoldSeries + `) c
			order by c.ts desc, c.sid desc, ` + metricLineageOrder("c", true) + ` limit 1)),
		t as (select x.ts, x.value, lead(x.ts, 1, $6::timestamptz) over (order by x.ts, x.o, x.sid, ` + metricLineageOrder("x", false) + `) as until
			from x)
		select min(t.ts), coalesce(sum(extract(epoch from t.until - t.ts)) filter (where t.value > $4), 0)::float8, count(*)::bigint from t`
}

// metricFoldResult is a metric fold's number (ok false when the span holds no
// sample, or, for rate, no two instants) and the first instant it covers.
type metricFoldResult struct {
	value float64
	ok    bool
	from  time.Time
	// rows is how many rows the fold read (samples, trend rows, kept hours).
	rows int64
}

// foldMetric folds an input's metric key on an owner over [from, to) by f:
// a combinable fold from the trends and the samples (combinableFoldSQL), a
// percentile or time_above from the samples alone. lane is the metric lane's
// days, trendDays the trend tier's.
func foldMetric(ctx context.Context, tx pgx.Tx, ownerID string, in rules.TypedInput, f rules.Fold, from, to time.Time, lane string, trendDays int) (metricFoldResult, error) {
	var out metricFoldResult
	wrap := func(err error) error { return fmt.Errorf("storage: calc fold %s %s: %w", in.Name(), f, err) }
	switch {
	case f.Percentile() > 0:
		var v *float64
		var first *time.Time
		if err := tx.QueryRow(ctx, percentileFoldSQL(lane), ownerID, in.KeyID, in.Instance, f.Percentile(), from, to).Scan(&v, &first, &out.rows); err != nil {
			return out, wrap(err)
		}
		if v == nil || first == nil {
			return out, nil
		}
		return metricFoldResult{value: *v, ok: true, from: *first, rows: out.rows}, nil
	case f.Kind == rules.FoldTimeAbove:
		var first *time.Time
		var secs float64
		if err := tx.QueryRow(ctx, timeAboveFoldSQL(lane), ownerID, in.KeyID, in.Instance, f.Threshold, from, to, foldCarryLookback).Scan(&first, &secs, &out.rows); err != nil {
			return out, wrap(err)
		}
		if first == nil {
			return out, nil
		}
		return metricFoldResult{value: secs, ok: true, from: *first, rows: out.rows}, nil
	}
	parts, err := combinableParts(ctx, tx, combinableFoldSQL(lane), ownerID, in.KeyID, in.Instance, from, to, trendDays)
	if err != nil {
		return out, wrap(err)
	}
	return parts.result(in, f)
}

// foldParts is what every combinable fold is made of over a span (or a piece
// of one): the count, sum, least and greatest, the first sample and when it
// fell, the last and when, the first instant covered, and how many rows were
// folded to find them. A span's parts merge from its pieces' (merge), each
// piece a disjoint run of time, so no two pieces hold one instant.
type foldParts struct {
	n               int64
	sum, lo, hi     float64
	first, last     float64
	firstAt, lastAt time.Time
	covered         time.Time
	rows            int64
}

// combinableParts reads a combinableFoldSQL-shaped statement's row into
// parts.
func combinableParts(ctx context.Context, q querier, sql string, args ...any) (foldParts, error) {
	var out foldParts
	var n int64
	var sum, lo, hi, first, last *float64
	var firstAt, lastAt, coveredFrom *time.Time
	if err := q.QueryRow(ctx, sql, args...).Scan(&n, &sum, &lo, &hi, &first, &firstAt, &last, &lastAt, &coveredFrom, &out.rows); err != nil {
		return out, err
	}
	if n == 0 || sum == nil || lo == nil || hi == nil || first == nil || last == nil || firstAt == nil || lastAt == nil || coveredFrom == nil {
		return out, nil
	}
	out.n, out.sum, out.lo, out.hi, out.first, out.last = n, *sum, *lo, *hi, *first, *last
	out.firstAt, out.lastAt, out.covered = *firstAt, *lastAt, *coveredFrom
	return out, nil
}

// merge folds b's parts into a's: b is a piece disjoint in time from every
// piece a holds.
func (a *foldParts) merge(b foldParts) {
	a.rows += b.rows
	if b.n == 0 {
		return
	}
	if a.n == 0 {
		rows := a.rows
		*a = b
		a.rows = rows
		return
	}
	a.n += b.n
	a.sum += b.sum
	a.lo, a.hi = math.Min(a.lo, b.lo), math.Max(a.hi, b.hi)
	if b.firstAt.Before(a.firstAt) {
		a.first, a.firstAt = b.first, b.firstAt
	}
	if b.lastAt.After(a.lastAt) {
		a.last, a.lastAt = b.last, b.lastAt
	}
	if b.covered.Before(a.covered) {
		a.covered = b.covered
	}
}

// result is the fold f of the parts: its number, ok false when the parts
// hold no sample (or, for rate, one instant).
func (a foldParts) result(in rules.TypedInput, f rules.Fold) (metricFoldResult, error) {
	if a.n == 0 {
		return metricFoldResult{rows: a.rows}, nil
	}
	out := metricFoldResult{ok: true, from: a.covered, rows: a.rows}
	switch f.Kind {
	case rules.FoldAvg:
		out.value = a.sum / float64(a.n)
	case rules.FoldSum:
		out.value = a.sum
	case rules.FoldCount:
		out.value = float64(a.n)
	case rules.FoldMin:
		out.value = a.lo
	case rules.FoldMax:
		out.value = a.hi
	case rules.FoldFirst:
		out.value = a.first
	case rules.FoldLast:
		out.value = a.last
	case rules.FoldRate:
		secs := a.lastAt.Sub(a.firstAt).Seconds()
		if secs <= 0 {
			// One instant: no change over time to take.
			return metricFoldResult{rows: a.rows}, nil
		}
		out.value = (a.last - a.first) / secs
	default:
		return metricFoldResult{}, &calcValueError{msg: fmt.Sprintf("input %s: %s is not a fold this server reads", in.Alias, f.Kind)}
	}
	return out, nil
}

// foldTier is the tier a fold reads and how long it keeps it: what is kept,
// for how many days, and which setting says so.
type foldTier struct {
	what    string
	days    int
	setting string
}

// foldTierOf is the one place a fold's read tier is looked up.
//
// time_in_state reads the hourly time-in-state rollup (#3169), kept
// retention.trend_days, and transitions for the hours the rollup has not
// closed; a property's transitions, kept retention.property_days or the
// property type's own retention_days (#417), reach further when that is
// longer.
//
// A metric fold that reads the samples alone (a percentile, time_above)
// reaches as far as the samples are kept: retention.metric_days, or the
// metric type's own retention_days. A combinable fold reads the hourly trends
// for whole hours, kept retention.trend_days, and the samples for the rest:
// it reaches as far as the longer of the two keeps. A key a calc rule writes
// is calculated, and a calculated series has no trends (ADR-1276), so a
// combinable fold over it reaches as far as its samples are kept. (A key both
// observed on some owners and written by a rule on others is judged by the
// rule: the shorter reach, so no owner's read falls short.)
func (p *PG) foldTierOf(ctx context.Context, q querier, in rules.CalcInput, f rules.Fold) (foldTier, error) {
	s, err := p.platformSettings(ctx, q)
	if err != nil {
		return foldTier{}, err
	}
	if in.Lane == rules.LaneMetric {
		raw := foldTier{what: "metric samples", days: s.Retention.MetricDays, setting: "retention.metric_days"}
		var own *int
		var calculated bool
		err := q.QueryRow(ctx, `select t.retention_days, exists (select 1 from `+allCalcRulesSQL+` c where c.output_metric_type_id = t.id)
			from metric_type t where t.id = $1::uuid`, in.KeyID).Scan(&own, &calculated)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return foldTier{}, fmt.Errorf("storage: fold tier of %s: %w", in.Key, err)
		}
		if own != nil {
			raw.days, raw.setting = *own, "the metric type "+in.Key+"'s retention_days"
		}
		if f.Reads() == rules.FoldReadsRaw {
			return raw, nil
		}
		if calculated {
			raw.what = "calculated metric samples (a calc rule writes " + in.Key + ", and calculated series have no hourly trends)"
			return raw, nil
		}
		trend := foldTier{what: "hourly metric trends", days: s.Retention.TrendDays, setting: "retention.trend_days"}
		if raw.days > trend.days {
			return raw, nil
		}
		return trend, nil
	}
	t := foldTier{what: "property transitions", days: s.Retention.PropertyDays, setting: "retention.property_days"}
	var own *int
	err = q.QueryRow(ctx, `select retention_days from property_type where id = $1::uuid`, in.KeyID).Scan(&own)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return foldTier{}, fmt.Errorf("storage: fold tier of %s: %w", in.Key, err)
	}
	if own != nil {
		t.days, t.setting = *own, "the property type "+in.Key+"'s retention_days"
	}
	if s.Retention.TrendDays >= t.days {
		t = foldTier{what: "property time-in-state hours", days: s.Retention.TrendDays, setting: "retention.trend_days"}
	}
	return t, nil
}

// checkFoldTiers refuses a fold whose window reaches further back than its
// tier keeps (the window's Reach against the tier's days), on the input's
// window field, naming the fold, the reach and the limit. A rule's inputs
// have compiled before this runs, so every fold parses.
func (p *PG) checkFoldTiers(ctx context.Context, q querier, r CalcRule) error {
	for i, in := range r.Inputs {
		if in.Fold == "" {
			continue
		}
		via := ""
		if window.IsDefault(in.WindowExpr) {
			// The default window is checked as the platform resolves it, the
			// window an owner reads with no shadowing binding (#3172).
			dw, err := platformDefaultWindow(ctx, q)
			if err != nil {
				return invalidCalc(fmt.Sprintf("inputs[%d].window", i), "%v", err)
			}
			in.WindowExpr, in.Zone, via = dw.w.String(), dw.w.Zone(), "; the window is the default, from "+dw.from
		}
		w, f, err := rules.FoldInput(rules.TypedInput{WindowExpr: in.WindowExpr, Zone: in.Zone, Fold: in.Fold})
		if err != nil {
			return invalidCalc(fmt.Sprintf("inputs[%d].window", i), "%v", err)
		}
		t, err := p.foldTierOf(ctx, q, in, f)
		if err != nil {
			return err
		}
		if msg := foldReachRefusal(f, w, t); msg != "" {
			return invalidCalc(fmt.Sprintf("inputs[%d].window", i), "%s%s", msg, via)
		}
	}
	return nil
}

// foldReachRefusal says why a fold over a window cannot be read from its
// tier (the window's Reach past the tier's days), naming the fold, the reach
// and the limit; empty when the tier keeps enough. The one statement of the
// refusal the write and the computation both make.
func foldReachRefusal(f rules.Fold, w window.Window, t foldTier) string {
	reach := w.Reach()
	if reach <= time.Duration(t.days)*24*time.Hour {
		return ""
	}
	days := int(math.Ceil(reach.Hours() / 24))
	return fmt.Sprintf("%s over %s reaches %d days; %s are kept %d days (%s)", f.Kind, w, days, t.what, t.days, t.setting)
}
