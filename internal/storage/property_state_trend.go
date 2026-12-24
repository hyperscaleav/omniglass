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
// properties (ADR-1276), kept sparse: a property series (owner, type,
// instance) has property_state_trend rows only for the closed UTC hours
// something happened to it (a transition, or its end), one per value it held
// in the hour, holding the seconds it held it, kept for retention.trend_days.
// It is folded from the observed and calculated transitions (what calc reads
// as truth), the series' held value at an instant being its newest such
// transition by ts, then id: a value carried into an hour counts from the
// hour's start. Each row says whether its value was the one held as the hour
// ended (held_at_end): an hour with no row holds that value whole, until the
// series' next row (a state holds until it changes), so the rollup grows with
// the transitions, not with the hours. The first hour folded writes a row for
// every series with a value then, the carry every later hour starts from, and
// the prune keeps each series' newest row before its cutoff for the same
// reason. A series whose transitions are all deleted (property_state_trend_end)
// holds nothing from then: the hour it ended in has no held_at_end row.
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
// folded hours (as trendMarks), and the first hour it answers for every series.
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

// stateSeriesTrendSQL is the rollup rows of series s (owner_id,
// property_type_id, instance), alias t, that match where.
func stateSeriesTrendSQL(s, where string) string {
	return `select t.hour, t.value, t.held_at_end from property_state_trend t
		where t.owner_id = ` + s + `.owner_id and t.property_type_id = ` + s + `.property_type_id and t.instance = ` + s + `.instance and ` + where
}

// stateFoldSQL folds each series of ser (owner_kind, owner_id,
// property_type_id, instance, lo, hi) over the hours of its span [lo, hi)
// into rollup rows, for each hour of the span something happened in (a
// transition or the series' end) and for lo. Only those hours are expanded:
// each segment meets the event hours it overlaps, so a backdated transition
// on a series steady for months costs its event hours, not every hour of
// the span, under the announce lock. A series' value at lo is the
// one its newest rollup hour before lo held at its end (none when that hour
// ended it), else, with no rollup hour before lo, its newest transition
// before lo. Its transitions in the span come from transitions, a join of
// (ts, id, value) onto s, the series; its ends from property_state_trend_end.
// A value held for no time, or unknown (no transition yet, an end, or a JSON
// null), counts for nothing.
func stateFoldSQL(ser, transitions string) string {
	return `with ser as (` + ser + `),
		ev as (
			select s.owner_kind, s.owner_id, s.property_type_id, s.instance, s.lo, s.hi, s.lo as ts, 0 as ord, 0::bigint as id,
				case when exists (` + stateSeriesTrendSQL("s", "t.hour < s.lo") + `)
					then (select c.value from (` + stateSeriesTrendSQL("s", `t.held_at_end and t.hour = (
						select max(t2.hour) from property_state_trend t2 where t2.owner_id = s.owner_id
							and t2.property_type_id = s.property_type_id and t2.instance = s.instance and t2.hour < s.lo)`) + `) c)
					else (select b.value from (` + stateSeriesRowsSQL("s", "x.ts < s.lo", "order by x.ts desc, x.id desc limit 1") + `) b
						order by b.ts desc, b.id desc limit 1) end as value
			from ser s
			union all
			select s.owner_kind, s.owner_id, s.property_type_id, s.instance, s.lo, s.hi, x.ts, 1, x.id, x.value
			from ser s ` + transitions + `
			union all
			select s.owner_kind, s.owner_id, s.property_type_id, s.instance, s.lo, s.hi,
				case when e.ended_at = date_bin('1 hour', e.ended_at, ` + trendEpoch + `)
					then e.ended_at + interval '1 microsecond' else e.ended_at end, 1, 9223372036854775807, null
			from ser s join property_state_trend_end e on e.owner_id = s.owner_id and e.property_type_id = s.property_type_id
				and e.instance = s.instance and e.ended_at >= s.lo and e.ended_at < s.hi),
		evh as (
			select distinct owner_id, property_type_id, instance,
				case when ord = 0 then lo else date_bin('1 hour', ts, ` + trendEpoch + `) end as hr
			from ev),
		seg as (
			select owner_kind, owner_id, property_type_id, instance, value, ts as s,
				lead(ts, 1, hi) over (partition by owner_kind, owner_id, property_type_id, instance order by ts, ord, id) as e
			from ev),
		held as (
			select g.owner_kind, g.owner_id, g.property_type_id, g.instance, v.hr, g.value,
				sum(extract(epoch from least(g.e, v.hr + interval '1 hour') - greatest(g.s, v.hr))) as seconds,
				bool_or(g.e >= v.hr + interval '1 hour') as held_at_end
			from seg g join evh v on v.owner_id = g.owner_id and v.property_type_id = g.property_type_id and v.instance = g.instance
				and g.s < v.hr + interval '1 hour' and g.e > v.hr
			where g.e > g.s and g.value is not null
			group by g.owner_kind, g.owner_id, g.property_type_id, g.instance, v.hr, g.value)
		insert into property_state_trend (component_id, system_id, location_id, outpost_id, property_type_id, instance, hour, value, value_hash, seconds, held_at_end)
		select case when h.owner_kind = 'component' then h.owner_id end, case when h.owner_kind = 'system' then h.owner_id end,
			case when h.owner_kind = 'location' then h.owner_id end, case when h.owner_kind = 'outpost' then h.owner_id end,
			h.property_type_id, h.instance, h.hr, h.value, sha256(convert_to(h.value, 'UTF8')), h.seconds, h.held_at_end
		from held h
		where h.seconds > 0`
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

// foldStateHour folds the hour from h for every series with a transition or
// an end in it, and moves the compacted mark past it, in one transaction: a
// series with neither has no row for the hour, which holds its value whole.
// first adds every series with a transition before h: the first hour folded
// writes the carry every later hour starts from.
func (p *PG) foldStateHour(ctx context.Context, h time.Time, first bool) error {
	tx, err := p.pool.BeginTx(ctx, trendTxOptions)
	if err != nil {
		return fmt.Errorf("storage: fold the property states of the hour from %s: %w", h.Format(time.RFC3339), err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	series := `select owner_kind, coalesce(component_id, system_id, location_id, outpost_id) as owner_id, property_type_id, instance
			from property where ts >= $1 and ts < $1 + interval '1 hour' and provenance in ('observed', 'calculated') and owner_kind <> 'record'
		union
		select owner_kind, owner_id, property_type_id, instance
			from property_state_trend_end where ended_at >= $1 and ended_at < $1 + interval '1 hour'`
	if first {
		series += `
		union
		select owner_kind, coalesce(component_id, system_id, location_id, outpost_id), property_type_id, instance
			from property where ts < $1 and provenance in ('observed', 'calculated') and owner_kind <> 'record'`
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
// or to the compacted mark when no transition (or end) follows: past that
// transition the held value is the one it set, whatever came before. A span
// starts no earlier than the first hour the rollup answers for.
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
					from (`+stateSeriesRowsSQL("s", "x.ts >= s.last + interval '1 hour'", "order by x.ts limit 1")+`
						union all select e.ended_at, 0, null from property_state_trend_end e where e.owner_id = s.owner_id
							and e.property_type_id = s.property_type_id and e.instance = s.instance and e.ended_at >= s.last + interval '1 hour') n),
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

// pruneStateTrendsSQL deletes at most $1 rollup rows of hours before the
// first hour the rollup answers for (kept_from), oldest first, sparing each
// series' newest hour before it (its carry). Whether a row has a newer hour
// before kept_from is a per-row probe of the series' primary key, a scalar
// subquery with an order and a limit rather than an EXISTS a planner may
// flatten into a hash join over the table (as pruneSamplesSQL's), and the
// outer delete finds the chosen rows by ctid.
const pruneStateTrendsSQL = `delete from property_state_trend where ctid = any(array(
		select r.ctid from property_state_trend r
		where r.hour < (select kept_from from property_state_trend_mark)
			and (select 1 from property_state_trend n
				where n.owner_id = r.owner_id and n.property_type_id = r.property_type_id and n.instance = r.instance
					and n.hour > r.hour and n.hour < (select kept_from from property_state_trend_mark)
				order by n.hour limit 1) is not null
		order by r.hour limit $1))`

// PrunePropertyStateTrends deletes up to limit rollup rows of hours before
// before (the trend window), and returns how many, and the series ends
// before it. It first moves the first hour the rollup answers for (kept_from)
// up to the first whole hour past before (never past the compacted mark), so
// a read never counts an hour the prune is taking. Each series keeps its
// newest hour before the cutoff: its held_at_end row is the value carried into
// the first hour kept.
func (p *PG) PrunePropertyStateTrends(ctx context.Context, before time.Time, limit int) (int64, error) {
	if limit <= 0 {
		return 0, fmt.Errorf("storage: prune property states: limit %d, want at least 1", limit)
	}
	if _, err := p.pool.Exec(ctx, `update property_state_trend_mark
		set kept_from = greatest(kept_from, least(date_bin('1 hour', $1::timestamptz - interval '1 microsecond', `+trendEpoch+`) + interval '1 hour',
			compacted_through))`, before); err != nil {
		return 0, fmt.Errorf("storage: prune property states: %w", err)
	}
	tag, err := p.pool.Exec(ctx, pruneStateTrendsSQL, limit)
	if err != nil {
		return 0, fmt.Errorf("storage: prune property states: %w", err)
	}
	n := tag.RowsAffected()
	if left := int64(limit) - n; left > 0 {
		ends, err := p.pool.Exec(ctx, `delete from property_state_trend_end where ctid = any(array(
			select ctid from property_state_trend_end where ended_at < (select kept_from from property_state_trend_mark) limit $1))`, left)
		if err != nil {
			return n, fmt.Errorf("storage: prune property state ends: %w", err)
		}
		n += ends.RowsAffected()
	}
	return n, nil
}

// stateHoldMax bounds how far the rollup's compacted mark may hold the
// property prune back: a rollup stuck on an hour (a fold that fails every
// pass) delays property retention by at most this, never for good. Its
// lagging compaction reads behind on every pass meanwhile.
const stateHoldMax = 7 * 24 * time.Hour

// propertyPruneHorizon caps a property prune's cutoff at the rollup's
// compacted mark, so no transition of an hour the rollup has not closed is
// removed, but never more than stateHoldMax before the cutoff. Before the
// rollup's first pass the cutoff stands: the first pass starts at the oldest
// transition kept, past what such a prune removes.
func propertyPruneHorizon(ctx context.Context, q querier, before time.Time) (time.Time, error) {
	marks, ok, err := propertyStateMarks(ctx, q)
	if err != nil || !ok {
		return before, err
	}
	if floor := before.Add(-stateHoldMax); marks.compacted.Before(floor) {
		return floor, nil
	}
	if marks.compacted.Before(before) {
		return marks.compacted, nil
	}
	return before, nil
}

// PropertyStateHeld is what the rollup answers of a span: per value, the time
// the series held it over the span's whole hours the rollup answers for, which are
// [From, Through). The caller reads transitions for the rest, [span start,
// From) and [Through, span end); a span the rollup answers no whole hour of
// answers nothing, with From and Through both the span's start. CoveredFrom
// is the first instant in [From, Through) the series held a value (zero when
// it held none): From when a value was carried into it, else within the first
// hour with a row, its end less the seconds the hour held any value.
type PropertyStateHeld struct {
	Held          map[string]time.Duration
	From, Through time.Time
	CoveredFrom   time.Time
	// Rows is how many rollup rows the read took (#3103's cost figure): the
	// span's and the one carried in.
	Rows int64
}

// PropertyStateHeld reads the rollup for one property series (ownerKind
// component, system, location or outpost; ownerID; the property type's id;
// the instance) over span. See propertyStateHeld.
func (p *PG) PropertyStateHeld(ctx context.Context, ownerKind, ownerID, propertyTypeID, instance string, span window.Span) (PropertyStateHeld, error) {
	return propertyStateHeld(ctx, p.pool, ownerKind, ownerID, propertyTypeID, instance, span)
}

// propertyStateHeld is PropertyStateHeld through q, so a fold reads it in its
// own transaction: the whole hours of span from its first hour start to its
// last hour end, within [kept_from, compacted_through), summed per value. An
// hour with a row counts its rows; an hour without one counts whole for the
// value the series' newest row hour before it held at its end (none when that
// hour ended the series), the newest before the span read too.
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
	// The series' rows over [the newest row hour before from, through): the
	// hours read and the one carried in, one range of the primary key, rather
	// than every row the series has kept (#3103: a fold reads this each
	// minute, so its cost is the span's rows, not the trend window's).
	key := `owner_id = $1::uuid and ` + ownerKind + `_id is not null and property_type_id = $2::uuid and instance = $3`
	series := `with series as (
			select owner_id, property_type_id, instance, hour, value, seconds, held_at_end from property_state_trend
			where ` + key + ` and hour < $5
				and hour >= coalesce((select max(hour) from property_state_trend where ` + key + ` and hour < $4), $4))`
	rows, err := q.Query(ctx, series+`,
		hrs as (
			select distinct hour from series where hour >= $4 and hour < $5
			union
			select max(hour) from series where hour < $4),
		gaps as (
			select (select c.value from series c where c.hour = h.hour and c.held_at_end) as carried,
				greatest(h.hour + interval '1 hour', $4) as gs, coalesce(lead(h.hour) over (order by h.hour), $5) as ge
			from hrs h where h.hour is not null)
		select value, (sum(seconds) * 1000000)::bigint from series where hour >= $4 and hour < $5 group by value
		union all
		select carried, (sum(extract(epoch from ge - gs)) * 1000000)::bigint from gaps where carried is not null and ge > gs group by carried`,
		ownerID, propertyTypeID, instance, from, through)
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
		out.Held[v] += time.Duration(us) * time.Microsecond
	}
	if err := rows.Err(); err != nil {
		return out, fmt.Errorf("storage: read property states: %w", err)
	}
	var covered *time.Time
	if err := q.QueryRow(ctx, series+`
		select case when (select c.value from series c where c.held_at_end and c.hour = (select max(hour) from series where hour < $4)) is not null
			then $4::timestamptz
			else (select f.hour + interval '1 hour' - sum(f.seconds)::float8 * interval '1 second' from series f
				where f.hour = (select min(hour) from series where hour >= $4 and hour < $5) group by f.hour) end,
			(select count(*) from series)`,
		ownerID, propertyTypeID, instance, from, through).Scan(&covered, &out.Rows); err != nil {
		return out, fmt.Errorf("storage: read property states: %w", err)
	}
	if covered != nil {
		out.CoveredFrom = covered.UTC()
	}
	out.From, out.Through = from, through
	return out, nil
}
