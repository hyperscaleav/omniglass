package storage

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/hyperscaleav/omniglass/internal/window"
)

// The property time-in-state rollup (#3169), the trend tier's twin for
// properties (ADR-1276): one property_state_trend row per property series
// (owner, type, instance), value and closed UTC hour, holding the seconds the
// series held the value within the hour, kept for retention.trend_days. It is
// folded from the observed and calculated transitions (what calc reads as
// truth), the series' held value at an instant being its newest such
// transition by ts, then id: a value carried into an hour counts from the
// hour's start, and an hour with no transition holds the carried value whole
// (a state holds until it changes). Each row says whether its value was the
// one held as the hour ended (held_at_end), which is the next hour's carry, so
// a fold never needs a transition the property window has already pruned.
//
// The compaction mirrors the metric trend's: it closes hours once they are
// past the same late-data horizon, announcing first and draining the inserts
// that read the old mark, and a transition dated before the announced mark
// dirties its (series, hour) (the property insert's statement trigger, so
// every write path is covered). A dirtied hour folds again together with every
// closed hour after it up to the one the series' next transition lands in:
// the transition changed the held value until then, and no further.

// propertyStateLockKey names the advisory lock between the property insert's
// trigger and the rollup's drain. property_state_trend_announced() (the
// rollup migration) takes it shared, by the same name.
const propertyStateLockKey = "property_state_trend:announce"

// stateDirtyChunk is how many dirty (series, hour) marks one recompute
// transaction takes.
const stateDirtyChunk = 500

// stateMarks is the rollup compaction's marks: how far it has announced and
// folded hours (as trendMarks), and the first hour it holds for every series.
type stateMarks struct {
	announced, compacted, keptFrom time.Time
}

// propertyStateMarks reads the rollup's marks, ok false before its first pass.
func propertyStateMarks(ctx context.Context, q querier) (stateMarks, bool, error) {
	var m stateMarks
	err := q.QueryRow(ctx, `select announced_through, compacted_through, kept_from from property_state_trend_mark`).
		Scan(&m.announced, &m.compacted, &m.keptFrom)
	if errors.Is(err, pgx.ErrNoRows) {
		return m, false, nil
	}
	if err != nil {
		return m, false, fmt.Errorf("storage: read the property state marks: %w", err)
	}
	return m, true, nil
}

// stateSeriesRowsSQL is the observed and calculated transitions of series s
// (a row with owner_kind, owner_id, property_type_id and instance) that match
// where, as (ts, id, value text), each owner arc a branch of its own so each
// reads through its arc's own index; order closes each branch (an order and
// a limit, for a newest or oldest probe).
func stateSeriesRowsSQL(s, where, order string) string {
	out := ""
	for i, arc := range sampleArcs {
		if i > 0 {
			out += " union all "
		}
		out += fmt.Sprintf(`(select x.ts, x.id, x.value #>> '{}' as value from property x
			where %[1]s.owner_kind = '%[2]s' and x.%[2]s_id = %[1]s.owner_id and x.property_type_id = %[1]s.property_type_id
				and x.instance = %[1]s.instance and x.provenance in ('observed', 'calculated') and %[3]s %[4]s)`, s, arc, where, order)
	}
	return out
}

// stateFoldSQL folds each series of ser (owner_kind, owner_id,
// property_type_id, instance, lo, hi) over the hours of its span [lo, hi)
// into rollup rows. A series' value at lo is the rollup's held_at_end value
// of the hour before, else its newest transition before lo; its transitions
// in the span come from transitions, a select of (owner_kind, owner_id,
// property_type_id, instance, ts, id, value) over s, the series. A value
// held for no time, or unknown (no transition yet, or a JSON null), counts
// for nothing.
func stateFoldSQL(ser, transitions string) string {
	return `with ser as (` + ser + `),
		ev as (
			select s.owner_kind, s.owner_id, s.property_type_id, s.instance, s.hi, s.lo as ts, 0 as ord, 0::bigint as id,
				coalesce(
					(select t.value from property_state_trend t where t.owner_id = s.owner_id and t.property_type_id = s.property_type_id
						and t.instance = s.instance and t.hour = s.lo - interval '1 hour' and t.held_at_end),
					(select b.value from (` + stateSeriesRowsSQL("s", "x.ts < s.lo", "order by x.ts desc, x.id desc limit 1") + `) b
						order by b.ts desc, b.id desc limit 1)) as value
			from ser s
			union all
			select s.owner_kind, s.owner_id, s.property_type_id, s.instance, s.hi, x.ts, 1, x.id, x.value
			from ser s ` + transitions + `),
		seg as (
			select owner_kind, owner_id, property_type_id, instance, value, ts as s,
				lead(ts, 1, hi) over (partition by owner_kind, owner_id, property_type_id, instance order by ts, ord, id) as e
			from ev),
		held as (
			select g.owner_kind, g.owner_id, g.property_type_id, g.instance, hr, g.value,
				sum(extract(epoch from least(g.e, hr + interval '1 hour') - greatest(g.s, hr))) as seconds,
				bool_or(g.e >= hr + interval '1 hour') as held_at_end
			from seg g cross join lateral generate_series(date_bin('1 hour', g.s, ` + trendEpoch + `), g.e - interval '1 microsecond', interval '1 hour') hr
			where g.e > g.s and g.value is not null
			group by g.owner_kind, g.owner_id, g.property_type_id, g.instance, hr, g.value)
		insert into property_state_trend (component_id, system_id, location_id, outpost_id, property_type_id, instance, hour, value, seconds, held_at_end)
		select case when owner_kind = 'component' then owner_id end, case when owner_kind = 'system' then owner_id end,
			case when owner_kind = 'location' then owner_id end, case when owner_kind = 'outpost' then owner_id end,
			property_type_id, instance, hr, value, seconds, held_at_end
		from held where seconds > 0`
}

// stateOwnerKind is the owner kind of a rollup row (alias t), from its arc.
func stateOwnerKind(t string) string {
	return fmt.Sprintf(`case when %[1]s.component_id is not null then 'component' when %[1]s.system_id is not null then 'system'
		when %[1]s.location_id is not null then 'location' else 'outpost' end`, t)
}

// CompactPropertyStateTrends closes up to maxHours hours of property
// transitions into the time-in-state rollup, oldest first, up to the hour that
// ended a horizon (MetricTrendHorizon) ago, then folds again every closed hour
// a late transition has dirtied since, with the hours its change carried into.
// laneDays is the property lane's window, which places the first pass.
//
// It keeps the metric trend's protocol (CompactMetricTrends): the announced
// mark moves and commits first, the drain waits out every property insert
// that may have read the old one, and each hour then folds in a transaction
// of its own that moves the compacted mark past it.
func (p *PG) CompactPropertyStateTrends(ctx context.Context, maxHours, laneDays int) (TrendCompaction, error) {
	var out TrendCompaction
	if maxHours <= 0 {
		return out, fmt.Errorf("storage: compact property states: maxHours %d, want at least 1", maxHours)
	}
	now, err := dbNow(ctx, p.pool)
	if err != nil {
		return out, err
	}
	target := now.Add(-MetricTrendHorizon).UTC().Truncate(time.Hour)
	marks, ok, err := propertyStateMarks(ctx, p.pool)
	if err != nil {
		return out, err
	}
	if !ok {
		if marks, err = p.seedStateMarks(ctx, now, target, laneDays); err != nil {
			return out, err
		}
	}
	from := marks.compacted
	out.Through = from
	if from.Before(target) {
		through := from.Add(time.Duration(maxHours) * time.Hour)
		if through.After(target) {
			through = target
		}
		if _, err := p.pool.Exec(ctx, `update property_state_trend_mark set announced_through = greatest(announced_through, $1)`, through); err != nil {
			return out, fmt.Errorf("storage: announce the property state hours to %s: %w", through.Format(time.RFC3339), err)
		}
		if err := p.drainStateWrites(ctx); err != nil {
			return out, err
		}
		for h := from; h.Before(through); h = h.Add(time.Hour) {
			// The first hour ever folded has no hour before it to carry
			// from: every series with a value then is found from the
			// transitions.
			if err := p.foldStateHour(ctx, h, h.Equal(marks.keptFrom) && marks.compacted.Equal(marks.keptFrom)); err != nil {
				return out, err
			}
			out.Hours++
			out.Through = h.Add(time.Hour)
		}
		out.Behind = through.Before(target)
	}
	n, err := p.recomputeDirtyStates(ctx)
	out.Recomputed = n
	return out, err
}

// seedStateMarks stands the marks where the first pass starts: the hour of
// the oldest observed or calculated transition, or the longest property
// window (the lane's, or a type's own) back from now when that is later, so
// an upgraded install folds the transitions it still keeps and a new one has
// no empty months to fold; never past target, and at target with no
// transition at all. A second server seeding at once keeps the first's.
func (p *PG) seedStateMarks(ctx context.Context, now, target time.Time, laneDays int) (stateMarks, error) {
	var days int
	var oldest *time.Time
	if err := p.pool.QueryRow(ctx, `select greatest($1::int, coalesce(max(retention_days), 0)),
			(select min(ts) from property where provenance in ('observed', 'calculated'))
		from property_type`, laneDays).Scan(&days, &oldest); err != nil {
		return stateMarks{}, fmt.Errorf("storage: seed the property state marks: %w", err)
	}
	from := now.Add(-time.Duration(days) * 24 * time.Hour).UTC().Truncate(time.Hour)
	if oldest == nil {
		from = target
	} else if o := oldest.UTC().Truncate(time.Hour); o.After(from) {
		from = o
	}
	if from.After(target) {
		from = target
	}
	if _, err := p.pool.Exec(ctx, `insert into property_state_trend_mark (id, announced_through, compacted_through, kept_from)
		values (true, $1, $1, $1) on conflict (id) do nothing`, from); err != nil {
		return stateMarks{}, fmt.Errorf("storage: seed the property state marks: %w", err)
	}
	marks, _, err := propertyStateMarks(ctx, p.pool)
	return marks, err
}

// drainStateWrites is drainTrendWrites for the property inserts.
func (p *PG) drainStateWrites(ctx context.Context) error {
	tx, err := p.pool.BeginTx(ctx, trendTxOptions)
	if err != nil {
		return fmt.Errorf("storage: drain the property inserts: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if err := lockStateWrites(ctx, tx, "the hours stay open"); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: drain the property inserts: %w", err)
	}
	return nil
}

// lockStateWrites is lockTrendWrites on the rollup's lock: it takes it
// exclusive in tx, waiting for every property insert holding it shared.
func lockStateWrites(ctx context.Context, tx pgx.Tx, undone string) error {
	if _, err := tx.Exec(ctx, fmt.Sprintf(`set local lock_timeout = %d`, trendDrainTimeout.Milliseconds())); err != nil {
		return fmt.Errorf("storage: drain the property inserts: %w", err)
	}
	if _, err := tx.Exec(ctx, `select pg_advisory_xact_lock(hashtextextended($1, 0))`, propertyStateLockKey); err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "55P03" {
			return fmt.Errorf("storage: compact property states: a property insert in flight outlasted %s; %s", trendDrainTimeout, undone)
		}
		return fmt.Errorf("storage: drain the property inserts: %w", err)
	}
	return nil
}

// foldStateHour folds the hour from h for every series with a transition in
// it or a value held as the hour before ended (while it still has a
// transition: an instance whose transitions have all gone, its table row
// ended and pruned, stops carrying), and moves the compacted mark past it, in
// one transaction. first adds every series with a transition before h: the
// first hour folded has no hour before it to carry from.
func (p *PG) foldStateHour(ctx context.Context, h time.Time, first bool) error {
	tx, err := p.pool.BeginTx(ctx, trendTxOptions)
	if err != nil {
		return fmt.Errorf("storage: fold the property states of the hour from %s: %w", h.Format(time.RFC3339), err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	series := `select owner_kind, coalesce(component_id, system_id, location_id, outpost_id) as owner_id, property_type_id, instance
			from property where ts >= $1 and ts < $1 + interval '1 hour' and provenance in ('observed', 'calculated')
		union
		select t2.owner_kind, t2.owner_id, t2.property_type_id, t2.instance
			from property_state_trend t
			cross join lateral (select ` + stateOwnerKind("t") + ` as owner_kind, t.owner_id, t.property_type_id, t.instance) t2
			where t.hour = $1 - interval '1 hour' and t.held_at_end
				and exists (select 1 from (` + stateSeriesRowsSQL("t2", "true", "limit 1") + `) e)`
	if first {
		series += `
		union
		select owner_kind, coalesce(component_id, system_id, location_id, outpost_id), property_type_id, instance
			from property where ts < $1 and provenance in ('observed', 'calculated')`
	}
	ser := `select k.owner_kind, k.owner_id, k.property_type_id, k.instance, $1::timestamptz as lo, $1 + interval '1 hour' as hi
		from (` + series + `) k`
	// The hour's transitions are read once, through the ts range, and
	// matched to their series, rather than probed series by series.
	transitions := `join (select x.ts, x.id, x.value #>> '{}' as value, x.owner_kind,
				coalesce(x.component_id, x.system_id, x.location_id, x.outpost_id) as owner_id, x.property_type_id, x.instance
			from property x
			where x.ts >= $1 and x.ts < $1 + interval '1 hour' and x.provenance in ('observed', 'calculated')) x
		on x.owner_kind = s.owner_kind and x.owner_id = s.owner_id and x.property_type_id = s.property_type_id and x.instance = s.instance`
	if _, err := tx.Exec(ctx, `delete from property_state_trend where hour = $1`, h); err != nil {
		return fmt.Errorf("storage: fold the property states of the hour from %s: %w", h.Format(time.RFC3339), err)
	}
	if _, err := tx.Exec(ctx, stateFoldSQL(ser, transitions), h); err != nil {
		return fmt.Errorf("storage: fold the property states of the hour from %s: %w", h.Format(time.RFC3339), err)
	}
	if _, err := tx.Exec(ctx, `update property_state_trend_mark set compacted_through = greatest(compacted_through, $1)`, h.Add(time.Hour)); err != nil {
		return fmt.Errorf("storage: fold the property states of the hour from %s: %w", h.Format(time.RFC3339), err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: fold the property states of the hour from %s: %w", h.Format(time.RFC3339), err)
	}
	return nil
}

// recomputeDirtyStates folds again every closed (series, hour) a late
// transition dirtied, a chunk a transaction, with the closed hours the change
// carried into, and returns how many rollup rows it wrote.
func (p *PG) recomputeDirtyStates(ctx context.Context) (int64, error) {
	var total int64
	for {
		var left bool
		if err := p.pool.QueryRow(ctx, `select exists (select 1 from property_state_trend_dirty
			where hour < (select compacted_through from property_state_trend_mark))`).Scan(&left); err != nil {
			return total, fmt.Errorf("storage: recompute dirtied property state hours: %w", err)
		}
		if !left {
			return total, nil
		}
		n, err := p.recomputeDirtyStateChunk(ctx)
		total += n
		if err != nil {
			return total, err
		}
	}
}

// recomputeDirtyStateChunk takes up to stateDirtyChunk dirty marks under the
// rollup's lock held exclusive (as recomputeDirtyChunk does, so an insert
// either committed before the fold reads or marks its hour again after) and
// folds each marked series again over [its earliest marked hour, the hour
// after the one its first transition past its latest marked hour lands in),
// or to the compacted mark when no transition follows: past that transition
// the held value is the one it set, whatever came before. A span starts no
// earlier than the first hour the rollup holds.
func (p *PG) recomputeDirtyStateChunk(ctx context.Context) (int64, error) {
	tx, err := p.pool.BeginTx(ctx, trendTxOptions)
	if err != nil {
		return 0, fmt.Errorf("storage: recompute dirtied property state hours: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if err := lockStateWrites(ctx, tx, "the dirtied hours stay marked"); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(ctx, `create temporary table state_refold on commit drop as
		with d as (
			delete from property_state_trend_dirty x using (
				select owner_id, property_type_id, instance, hour from property_state_trend_dirty
				where hour < (select compacted_through from property_state_trend_mark)
				order by hour limit $1 for update skip locked) y
			where x.owner_id = y.owner_id and x.property_type_id = y.property_type_id and x.instance = y.instance and x.hour = y.hour
			returning x.owner_kind, x.owner_id, x.property_type_id, x.instance, x.hour),
		m as (select compacted_through, kept_from from property_state_trend_mark),
		g as (
			select owner_kind, owner_id, property_type_id, instance, min(hour) as lo, max(hour) as last
			from d group by owner_kind, owner_id, property_type_id, instance)
		select s.owner_kind, s.owner_id, s.property_type_id, s.instance, greatest(s.lo, m.kept_from) as lo,
			least(m.compacted_through, coalesce(
				(select date_bin('1 hour', min(n.ts), `+trendEpoch+`) + interval '1 hour'
					from (`+stateSeriesRowsSQL("s", "x.ts >= s.last + interval '1 hour'", "order by x.ts limit 1")+`) n),
				m.compacted_through)) as hi
		from g s, m`, stateDirtyChunk); err != nil {
		return 0, fmt.Errorf("storage: recompute dirtied property state hours: %w", err)
	}
	if _, err := tx.Exec(ctx, `delete from property_state_trend t using state_refold r
		where r.lo < r.hi and t.owner_id = r.owner_id and t.property_type_id = r.property_type_id and t.instance = r.instance
			and t.hour >= r.lo and t.hour < r.hi`); err != nil {
		return 0, fmt.Errorf("storage: recompute dirtied property state hours: %w", err)
	}
	transitions := `cross join lateral (` + stateSeriesRowsSQL("s", "x.ts >= s.lo and x.ts < s.hi", "") + `) x`
	tag, err := tx.Exec(ctx, stateFoldSQL(`select * from state_refold where lo < hi`, transitions))
	if err != nil {
		return 0, fmt.Errorf("storage: recompute dirtied property state hours: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("storage: recompute dirtied property state hours: %w", err)
	}
	return tag.RowsAffected(), nil
}

// PrunePropertyStateTrends deletes up to limit rollup rows of hours before
// before (the trend window), and returns how many. It first moves the first
// hour the rollup holds (kept_from) up to the first whole hour past before,
// so a read never counts an hour the prune is taking, and never past the
// newest closed hour, which carries into the next fold.
func (p *PG) PrunePropertyStateTrends(ctx context.Context, before time.Time, limit int) (int64, error) {
	if limit <= 0 {
		return 0, fmt.Errorf("storage: prune property states: limit %d, want at least 1", limit)
	}
	if _, err := p.pool.Exec(ctx, `update property_state_trend_mark
		set kept_from = greatest(kept_from, least(date_bin('1 hour', $1::timestamptz - interval '1 microsecond', `+trendEpoch+`) + interval '1 hour',
			compacted_through - interval '1 hour'))`, before); err != nil {
		return 0, fmt.Errorf("storage: prune property states: %w", err)
	}
	tag, err := p.pool.Exec(ctx, `delete from property_state_trend where ctid = any(array(
		select ctid from property_state_trend where hour < (select kept_from from property_state_trend_mark) limit $1))`, limit)
	if err != nil {
		return 0, fmt.Errorf("storage: prune property states: %w", err)
	}
	return tag.RowsAffected(), nil
}

// propertyPruneHorizon caps a property prune's cutoff at the rollup's
// compacted mark, so no transition of an hour the rollup has not closed is
// removed. Before the rollup's first pass the cutoff stands: the first pass
// starts a window back, past what such a prune removes.
func propertyPruneHorizon(ctx context.Context, q querier, before time.Time) (time.Time, error) {
	marks, ok, err := propertyStateMarks(ctx, q)
	if err != nil || !ok {
		return before, err
	}
	if marks.compacted.Before(before) {
		return marks.compacted, nil
	}
	return before, nil
}

// PropertyStateHeld is what the rollup answers of a span: per value, the time
// the series held it over the span's whole hours the rollup holds, which are
// [From, Through). The caller reads transitions for the rest, [span start,
// From) and [Through, span end); a span the rollup holds no whole hour of
// answers nothing, with From and Through both the span's start.
type PropertyStateHeld struct {
	Held          map[string]time.Duration
	From, Through time.Time
}

// PropertyStateHeld reads the rollup for one property series (ownerKind
// component, system, location or outpost; ownerID; the property type's id;
// the instance) over span. See propertyStateHeld.
func (p *PG) PropertyStateHeld(ctx context.Context, ownerKind, ownerID, propertyTypeID, instance string, span window.Span) (PropertyStateHeld, error) {
	return propertyStateHeld(ctx, p.pool, ownerKind, ownerID, propertyTypeID, instance, span)
}

// propertyStateHeld is PropertyStateHeld through q, so a fold reads it in its
// own transaction: the whole hours of span from its first hour start to its
// last hour end, within [kept_from, compacted_through), summed per value.
func propertyStateHeld(ctx context.Context, q querier, ownerKind, ownerID, propertyTypeID, instance string, span window.Span) (PropertyStateHeld, error) {
	out := PropertyStateHeld{Held: map[string]time.Duration{}, From: span.Start, Through: span.Start}
	known := false
	for _, arc := range sampleArcs {
		known = known || arc == ownerKind
	}
	if !known {
		return out, fmt.Errorf("storage: read property states: unknown owner kind %q", ownerKind)
	}
	marks, ok, err := propertyStateMarks(ctx, q)
	if err != nil || !ok {
		return out, err
	}
	from := span.Start.UTC().Truncate(time.Hour)
	if from.Before(span.Start) {
		from = from.Add(time.Hour)
	}
	through := span.End.UTC().Truncate(time.Hour)
	if from.Before(marks.keptFrom) {
		from = marks.keptFrom
	}
	if through.After(marks.compacted) {
		through = marks.compacted
	}
	if !from.Before(through) {
		return out, nil
	}
	rows, err := q.Query(ctx, `select value, (sum(seconds) * 1000000)::bigint from property_state_trend
		where owner_id = $1::uuid and `+ownerKind+`_id is not null and property_type_id = $2::uuid and instance = $3
			and hour >= $4 and hour < $5
		group by value`, ownerID, propertyTypeID, instance, from, through)
	if err != nil {
		return out, fmt.Errorf("storage: read property states: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var v string
		var us int64
		if err := rows.Scan(&v, &us); err != nil {
			return out, fmt.Errorf("storage: read property states: %w", err)
		}
		out.Held[v] = time.Duration(us) * time.Microsecond
	}
	if err := rows.Err(); err != nil {
		return out, fmt.Errorf("storage: read property states: %w", err)
	}
	out.From, out.Through = from, through
	return out, nil
}
