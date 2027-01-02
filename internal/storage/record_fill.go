package storage

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

// Moving the stored values a change of link left to move (record_value_move),
// a bounded slice a transaction. record_subject.go says why there are any.

const (
	// subjectSamplesAtOnce is about how many samples one transaction carries,
	// shared by up to subjectSeriesAtOnce series: counted, not timed, so a fast
	// series makes no longer a transaction than a slow one.
	subjectSamplesAtOnce = 10000
	subjectSeriesAtOnce  = 20
	// subjectRowsAtOnce is the most rows of another lane one transaction gives
	// their subject.
	subjectRowsAtOnce = 5000
)

// SettleRecordValues gives the stored values that links made or purged cover
// their subject (record_value_move), a bounded part a transaction, and has the
// rules look at each component and system once its values have moved, until
// nothing is left. It may stop anywhere: what is left stays written down, and
// the next call goes on, on this server or another. Two may run at once: each
// takes what the other has not.
func (p *PG) SettleRecordValues(ctx context.Context) error {
	for {
		more, err := p.moveValues(ctx, "")
		if err != nil {
			return err
		}
		if !more {
			if more, err = p.lookAgain(ctx, "", ""); err != nil || !more {
				return err
			}
		}
	}
}

// settleRecord is SettleRecordValues for the values of one record, waiting for
// whoever else is moving them.
func (p *PG) settleRecord(ctx context.Context, record string) error {
	for {
		if more, err := p.moveValues(ctx, record); err != nil || !more {
			return err
		}
	}
}

// moveValues moves one slice of one lane, of one record when it is set, and
// says whether it found any.
func (p *PG) moveValues(ctx context.Context, record string) (more bool, err error) {
	err = p.sampleWrite(ctx, "give values their subject", func(ctx context.Context, tx pgx.Tx) (err error) {
		if more, err = moveSamples(ctx, tx, record); err != nil || more {
			return err
		}
		for _, lane := range []string{"property", "event", "log_line"} {
			if more, err = moveRows(ctx, tx, lane, record); err != nil || more {
				return err
			}
		}
		return nil
	})
	return more, err
}

// movesTaken is the head of a read of a lane's moves ($1) for this slice: those
// no other server has, or every one of a record ($2) when it is set, waiting for
// them.
func movesTaken(record string) string {
	taken := `from record_value_move m where m.lane = $1 and ($2 = '' or m.record_id = nullif($2, '')::uuid) order by m.id limit $3 for update`
	if record == "" {
		return taken + ` skip locked`
	}
	return taken
}

// recordSettler runs SettleRecordValues beside the writes that make its work:
// one run at a time, and one more when work came while it ran.
type recordSettler struct {
	mu             sync.Mutex
	idle           *sync.Cond
	running, again bool
	stop           context.CancelFunc
	closed         bool
}

// settleRecordValues starts SettleRecordValues for the write that made the
// work, once it has committed, and does not wait for it: what the write
// promised a reader stands already (giveSubject). A failure is said, and the
// matching pass's own call makes it good, as it does when this process ends
// first.
func (p *PG) settleRecordValues() {
	w := &p.settler
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.idle == nil {
		w.idle = sync.NewCond(&w.mu)
	}
	if w.closed {
		return
	}
	if w.running {
		w.again = true
		return
	}
	ctx, stop := context.WithCancel(context.Background())
	w.running, w.stop = true, stop
	go func() {
		defer stop()
		for {
			err := p.SettleRecordValues(ctx)
			if err != nil && ctx.Err() == nil {
				slog.Warn("giving a record's stored values their subject stopped; it goes on later", "facility", "match", "error", err.Error())
			}
			w.mu.Lock()
			if err != nil || !w.again {
				w.running, w.again = false, false
				w.idle.Broadcast()
				w.mu.Unlock()
				return
			}
			w.again = false
			w.mu.Unlock()
		}
	}()
}

// waitRecordValues waits until no settle runs; stopping has the one that runs
// stop where it is, and none start after it.
func (p *PG) waitRecordValues(stopping bool) {
	w := &p.settler
	w.mu.Lock()
	defer w.mu.Unlock()
	if stopping {
		w.closed = true
		if w.running {
			w.stop()
		}
	}
	for w.running {
		w.idle.Wait()
	}
}

// moveSamples carries one slice of up to subjectSeriesAtOnce series' samples,
// and says whether it found any to carry. A slice's trend hours go with it;
// a block goes whole when all of it goes, and otherwise both sides' blocks
// there are dropped, for the raw rows beside them to answer.
func moveSamples(ctx context.Context, tx pgx.Tx, record string) (bool, error) {
	var ids, from, to []int64
	var starts, stops []time.Time
	rows, err := tx.Query(ctx, `select m.id, m.from_series, m.to_series, m.from_at, m.until_at `+movesTaken(record), "metric", record, subjectSeriesAtOnce)
	if err != nil {
		return false, fmt.Errorf("storage: read the samples to carry: %w", err)
	}
	var id, f, t int64
	var a, b time.Time
	if _, err := pgx.ForEachRow(rows, []any{&id, &f, &t, &a, &b}, func() error {
		ids, from, to, starts, stops = append(ids, id), append(from, f), append(to, t), append(starts, a), append(stops, b)
		return nil
	}); err != nil {
		return false, fmt.Errorf("storage: read the samples to carry: %w", err)
	}
	if len(ids) == 0 {
		return false, nil
	}
	if err := lockBlockFolds(ctx, tx); err != nil {
		return false, err
	}
	const moves = `with u as materialized (select * from unnest($1::bigint[], $2::bigint[], $3::timestamptz[], $4::timestamptz[]) as u(f, t, a, b))`
	for _, stmt := range []string{
		// A block with samples on both sides, or one the other series has its
		// own of, goes from both.
		moves + `, x as (select b.series_id, u.t, b.span_start, ` + blockSpanEnd("b") + ` as span_end,
				b.span_start >= u.a and ` + blockSpanEnd("b") + ` <= u.b as whole
			from u join metric_block b on b.series_id = u.f and b.span_start < u.b and ` + blockSpanEnd("b") + ` > u.a),
		clash as (select x.* from x where not x.whole or exists (select 1 from metric_block o where o.series_id = x.t
				and o.span_start < x.span_end and ` + blockSpanEnd("o") + ` > x.span_start)),
		gone as (delete from metric_block o using clash c where (o.series_id = c.series_id or o.series_id = c.t)
				and o.span_start < c.span_end and ` + blockSpanEnd("o") + ` > c.span_start returning 1)
		update metric_block b set series_id = x.t from x where x.whole and b.series_id = x.series_id and b.span_start = x.span_start
			and not exists (select 1 from clash c where c.series_id = x.series_id and c.span_start < x.span_end and c.span_end > x.span_start)`,
		// The same for a trend hour, folded again where it was split.
		moves + `, x as (select h.series_id, u.t, h.hour, h.hour >= u.a and h.hour + interval '1 hour' <= u.b
				and not exists (select 1 from metric_trend o where o.series_id = u.t and o.hour = h.hour) as whole
			from u join metric_trend h on h.series_id = u.f and h.hour < u.b and h.hour + interval '1 hour' > u.a),
		gone as (delete from metric_trend o using x where not x.whole and o.hour = x.hour and o.series_id in (x.series_id, x.t) returning 1),
		dirty as (insert into metric_trend_dirty (series_id, hour) select s, x.hour from x cross join lateral (values (x.series_id), (x.t)) v(s)
			where not x.whole on conflict do nothing)
		update metric_trend h set series_id = x.t from x where x.whole and h.series_id = x.series_id and h.hour = x.hour`,
	} {
		if _, err := tx.Exec(ctx, stmt, from, to, starts, stops); err != nil {
			return false, fmt.Errorf("storage: carry what the samples were folded into: %w", err)
		}
	}
	// A slice starts at the oldest sample left, so an empty stretch costs
	// nothing.
	if _, err := tx.Exec(ctx, `with u as materialized (select u.*, n.ts as at, case when e.ts is null then u.b else greatest(e.ts, n.ts + interval '1 millisecond') end as stop
			from unnest($1::bigint[], $2::bigint[], $3::timestamptz[], $4::timestamptz[], $5::bigint[]) as u(f, t, a, b, id)
			left join lateral (select m.ts from metric m where m.series_id = u.f and m.ts >= u.a and m.ts < u.b order by m.ts limit 1) n on true
			left join lateral (select m.ts from metric m where m.series_id = u.f and m.ts >= n.ts and m.ts < u.b order by m.ts offset $6::int limit 1) e on true),
		carried as (update metric m set series_id = u.t from u
			where u.at is not null and m.series_id = u.f and m.ts >= u.at and m.ts < u.stop returning 1),
		folds as (insert into calc_fold_dirty (owner_id, type_id, hour, gen)
			select d.owner_id, d.metric_type_id, '-infinity', nextval('calc_fold_dirty_gen')
			from (select distinct s.owner_id, s.metric_type_id from u join metric_series s on s.id in (u.f, u.t) where s.owner_kind <> 'record' order by 1, 2) d
			on conflict (owner_id, type_id, hour) do update set gen = excluded.gen, dirtied_at = excluded.dirtied_at),
		done as (delete from record_value_move m using u where m.id = u.id and (u.at is null or u.stop >= u.b) returning 1)
		update record_value_move m set from_at = u.stop from u where m.id = u.id and u.at is not null and u.stop < u.b`,
		from, to, starts, stops, ids, subjectSamplesAtOnce/len(ids)); err != nil {
		return false, fmt.Errorf("storage: carry the record's samples: %w", err)
	}
	return true, nil
}

// rowLane is how a row lane's rows change subject. owner is which of them do
// (t a row, m the move), change what they take (k the row picked), and after
// what follows from it.
// also is further statements over the rows given, each a step of the same
// statement.
type rowLane struct{ owner, change, returning, after, also string }

func rowLaneOf(lane string) rowLane {
	l := rowLane{"(t.component_id is distinct from m.component_id or t.system_id is distinct from m.system_id) and (m.was_id is null or m.was_id in (t.component_id, t.system_id))",
		"component_id = k.component_id, system_id = k.system_id", "t.id", "select 1", ""}
	// A log line's owner is its arc alone: it has no owner kind.
	if lane == "log_line" {
		return l
	}
	l.change = "owner_kind = case when k.component_id is not null then 'component' when k.system_id is not null then 'system' else 'record' end, " + l.change
	if lane == "event" {
		// A related_to link keeps where each end is, and the pass that makes
		// links keeps a copy of the events it matches (#4198).
		l.returning = "t.id, t.component_id, t.system_id"
		l.also = relatedFollowsSQL
	}
	if lane == "property" {
		// The hours whose time in state changes, on both sides.
		l.returning = "t.id, t.ts, t.property_type_id, t.instance, old.component_id as was_component, old.system_id as was_system, t.component_id, t.system_id"
		l.after = `insert into property_state_trend_dirty (owner_kind, owner_id, property_type_id, instance, hour)
			select distinct v.kind, v.id, g.property_type_id, g.instance, date_bin('1 hour', g.ts, ` + trendEpoch + `)
			from given g cross join lateral (values ('component', g.was_component), ('system', g.was_system), ('component', g.component_id), ('system', g.system_id)) v(kind, id)
			where v.id is not null and g.ts < (select property_state_trend_announced()) on conflict do nothing`
	}
	return l
}

// rowsLeftSQL is the rows a move (m) still has to give their subject, in the
// order of the lane's record index and from where the last slice stopped, so no
// slice reads what one before it did.
func rowsLeftSQL(lane string, l rowLane) string {
	const in = `t.record_id = m.record_id and t.ts >= m.from_at and t.ts < m.until_at and `
	if lane != "property" {
		return `select t.id, null::uuid as type, '' as instance, t.ts from ` + lane + ` t
			where ` + in + `t.ts <= coalesce(m.at_ts, 'infinity') and ` + l.owner + ` order by t.ts desc limit $2`
	}
	const cols, order = `select t.id, t.property_type_id as type, t.instance, t.ts from property t where ` + in, ` order by t.property_type_id, t.instance, t.ts desc, t.id desc limit $2)`
	return `(` + cols + `t.property_type_id = m.at_type and t.instance = m.at_instance and (t.ts, t.id) < (m.at_ts, m.at_id) and ` + l.owner + order + `
		union all
		(` + cols + `(t.property_type_id, t.instance) > (coalesce(m.at_type, '00000000-0000-0000-0000-000000000000'), coalesce(m.at_instance, '')) and ` + l.owner + order
}

// moveRows gives up to subjectRowsAtOnce rows of a lane their subject, and
// says whether it found a move to work on.
func moveRows(ctx context.Context, tx pgx.Tx, lane, record string) (bool, error) {
	l := rowLaneOf(lane)
	rows, err := tx.Query(ctx, `select m.id `+movesTaken(record), lane, record, subjectSeriesAtOnce)
	if err != nil {
		return false, fmt.Errorf("storage: read the %s rows to give a subject: %w", lane, err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return false, fmt.Errorf("storage: read the %s rows to give a subject: %w", lane, err)
	}
	if len(ids) == 0 {
		return false, nil
	}
	// The last row picked is where the next slice starts: the moves before its
	// own are done.
	var found, last int64
	if err := tx.QueryRow(ctx, `with m as materialized (select * from record_value_move where id = any($1::bigint[]) order by id),
		k as materialized (
			select x.*, row_number() over () as n from (
				select m.id as move, m.component_id, m.system_id, t.* from m cross join lateral (`+rowsLeftSQL(lane, l)+`) t limit $2) x),
		given as (update `+lane+` t set `+l.change+` from k where t.id = k.id returning `+l.returning+`),
		after as (`+l.after+`),`+l.also+`
		stop as (select * from k order by n desc limit 1),
		kept as (update record_value_move v set at_type = s.type, at_instance = s.instance, at_ts = s.ts, at_id = s.id from stop s
			where v.id = s.move and s.n = $2 returning 1)
		select coalesce((select n from stop), 0), coalesce((select move from stop), 0)`, ids, subjectRowsAtOnce).Scan(&found, &last); err != nil {
		return false, fmt.Errorf("storage: give %s rows their subject: %w", lane, err)
	}
	if found >= subjectRowsAtOnce {
		ids = slices.DeleteFunc(ids, func(id int64) bool { return id >= last })
	}
	if len(ids) == 0 {
		return true, nil
	}
	if _, err := tx.Exec(ctx, `delete from record_value_move where id = any($1::bigint[])`, ids); err != nil {
		return false, fmt.Errorf("storage: let go of the %s rows given a subject: %w", lane, err)
	}
	return true, nil
}

// endMoves has the values still moving for a link stop at its end, as the link
// does.
func endMoves(ctx context.Context, tx pgx.Tx, record string, at time.Time) error {
	if _, err := tx.Exec(ctx, `update record_value_move set until_at = least(until_at, $2::timestamptz) where record_id = nullif($1, '')::uuid and lane <> 'rules'`, record, at); err != nil {
		return fmt.Errorf("storage: end the values still moving: %w", err)
	}
	return nil
}
