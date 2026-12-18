package storage

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/relationship"
	"github.com/hyperscaleav/omniglass/internal/rules"
)

// A rule that reads a value through a relationship is evaluated again when that
// value changes (#3634), though nothing new came from the component it is on.
// The landing that brings the PDU's new reading marks the series of what the
// outlet powers (component_event_due.upstream_moved), in its own transaction
// and in the same write as its own marks, so a crash loses none. The event pass
// evaluates those marks with the rest, in batches.
//
// A landing learns whether any rule reads its keys through a relationship from
// the statement that finds the rules on its keys (eventKeysRead), so one whose
// keys no rule reads that way runs no statement more. One whose keys are read
// runs a single read, whatever its size (readersOfLandingSQL).
//
// Making or ending a relationship, and deleting the component at its upstream
// end, change what the rule reads too, and mark the same way.

// readerSeriesSQL is the series to evaluate again, given hit: the downstream
// components, each with a rule, and the binding whose criteria do the reading
// (null for the rule's own). They are the live series of the rule's key on each
// component the rule is bound to.
//
// A component's property series are walked by index, one step each, since the
// table holds every value the series ever had. A calculated property is its
// component's own value, so it is looked for at the empty instance.
const readerSeriesSQL = `select distinct c.id::text, r.sample_lane, r.sample_key, s.instance, s.source
	from hit h
	join component_event_rule r on r.id = h.rule_id and r.enabled
	join component c on c.id = h.downstream
	cross join lateral (
		select ms.instance, ms.source from metric_series ms
			where r.sample_lane = 'metric' and ms.owner_kind = 'component' and ms.owner_id = c.id
				and ms.metric_type_id = (select t.id from metric_type_in_effect() t where t.name = r.sample_key)
				and ms.provenance in ('observed', 'calculated')
		union all
		(with recursive t(id) as (select t.id from property_type_in_effect() t where r.sample_lane = 'property' and t.name = r.sample_key),
			w(source, instance) as (
				(select x.source, x.instance from property x where x.component_id = c.id and x.property_type_id = (select id from t) and x.provenance = 'observed'
					order by x.source, x.instance limit 1)
				union all
				select n.source, n.instance from w cross join lateral (
					select x.source, x.instance from property x where x.component_id = c.id and x.property_type_id = (select id from t) and x.provenance = 'observed'
						and (x.source, x.instance) > (w.source, w.instance)
					order by x.source, x.instance limit 1) n)
			select w.instance, w.source from w
			union
			select n.instance, n.source from (select x.instance, x.source, x.provenance from property x
				where x.component_id = c.id and x.property_type_id = (select id from t) and x.instance = ''
				order by x.ts desc, x.id desc limit 1) n where n.provenance = 'calculated')) s
	where exists (select 1 from component_event_rule_binding b where b.rule_id = h.rule_id and (h.binding_id is null or b.id = h.binding_id)
		and (b.component_id = c.id or b.product_id = c.product_id
			or b.transport in (select ep.transport from endpoint ep where ep.component = c.id)))`

// readersOfLandingSQL is the series that read a value a landing changed ($1
// components, $2 lanes, $3 keys, $4 instances, $5 sources; $6 whether the value
// is known to be new, $7 the value and $8 the time of the series' first sample
// in the landing). A metric lands at every poll, so one whose value is the one
// before it marks nothing, unless the rule or its binding is newer than that
// earlier sample, and so may not have been evaluated on it. The relationships
// are read once for the batch, by their upstream ends.
func readersOfLandingSQL(days string) string {
	return `with landed as materialized (
		select * from unnest($1::uuid[], $2::text[], $3::text[], $4::text[], $5::text[], $6::bool[], $7::float8[], $8::timestamptz[])
			as k(component, lane, key, instance, source, changed, value, first)),
	rel as materialized (
		select r.type, r.upstream, r.upstream_instance, r.downstream from (select distinct component as id from landed) k
		` + joinLiveSQL(rules.ReadableTypes(), "r.upstream = k.id") + `),
	metric_key as materialized (select t.id, t.name from metric_type_in_effect() t where t.name = any($3::text[])),
	hit as (
		select distinct r.downstream, u.rule_id, u.binding_id from landed l
		join rel r on r.upstream = l.component and r.upstream_instance = l.instance
		join component_event_rule_upstream_read u on u.relationship_type = r.type and u.key = l.key and u.lane = l.lane
		join component_event_rule ru on ru.id = u.rule_id
		left join lateral (select x.ts, x.value from metric_series ms cross join lateral (` + metricAsOfSQL("ms.id", "l.first", days) + `) x
			where not l.changed and ms.owner_kind = 'component' and ms.owner_id = l.component and ms.instance = l.instance and ms.source = l.source
				and ms.metric_type_id = (select k.id from metric_key k where k.name = l.key)
			order by x.ts desc limit 1) p on true
		where l.changed or p.ts is null or p.value is distinct from l.value or ru.updated_at >= p.ts
			or exists (select 1 from component_event_rule_binding b where b.rule_id = u.rule_id and b.updated_at >= p.ts))
	` + readerSeriesSQL
}

// readersOfComponentsSQL is the series whose rules read through a type of
// relationship on a component ($1 components, $2 types, paired).
const readersOfComponentsSQL = `with hit as (
		select distinct k.component as downstream, u.rule_id, u.binding_id from unnest($1::uuid[], $2::text[]) as k(component, type)
		join component_event_rule_upstream_read u on u.relationship_type = k.type)
	` + readerSeriesSQL

// readersOfUpstreamSQL is the series whose rules read through any relationship
// of which the component $1 is the upstream.
func readersOfUpstreamSQL() string {
	return `with hit as (
		select distinct r.downstream, u.rule_id, u.binding_id from (select $1::uuid as id) k
		` + joinLiveSQL(rules.ReadableTypes(), "r.upstream = k.id") + `
		join component_event_rule_upstream_read u on u.relationship_type = r.type)
	` + readerSeriesSQL
}

func scanReaders(rows pgx.Rows, err error) ([]seriesMark, error) {
	if err != nil {
		return nil, fmt.Errorf("storage: series reading through a relationship: %w", err)
	}
	marks, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (seriesMark, error) {
		var m seriesMark
		var lane string
		err := row.Scan(&m.component, &lane, &m.key, &m.instance, &m.source)
		m.lane = rules.Lane(lane)
		return m, err
	})
	if err != nil {
		return nil, fmt.Errorf("storage: series reading through a relationship: %w", err)
	}
	return marks, nil
}

// readersOfLanding is readersOfLandingSQL over the landed series whose key a
// rule reads through a relationship (read).
func (p *PG) readersOfLanding(ctx context.Context, tx pgx.Tx, landed map[seriesMark]newestSample, read map[string]bool) ([]seriesMark, error) {
	var marks []seriesMark
	for m := range landed {
		if read[m.key] {
			marks = append(marks, m)
		}
	}
	if len(marks) == 0 {
		return nil, nil
	}
	slices.SortFunc(marks, compareMarks)
	days, err := p.metricLaneOf(ctx, tx)
	if err != nil {
		return nil, err
	}
	// Postgres would compile these short reads, which takes longer than they do.
	if _, err := tx.Exec(ctx, `set local jit = off`); err != nil {
		return nil, fmt.Errorf("storage: turn jit off: %w", err)
	}
	changed, values := make([]bool, len(marks)), make([]float64, len(marks))
	comps, lanes, keys, insts, srcs, first := markColumns(marks, func(m seriesMark) time.Time { return landed[m].all()[0].ts })
	for i, m := range marks {
		// A property lands only when it changes.
		v, same := landed[m].steady()
		changed[i], values[i] = m.lane != rules.LaneMetric || !same, v
	}
	return scanReaders(tx.Query(ctx, readersOfLandingSQL(days), comps, lanes, keys, insts, srcs, changed, values, first))
}

// steady is the one number every sample a landing carried of a series has, and
// whether they have one.
func (n newestSample) steady() (float64, bool) {
	v, ok := n.value.(float64)
	for _, s := range n.prior {
		if f, isF := s.value.(float64); !isF || f != v {
			return 0, false
		}
	}
	return v, ok
}

// relationshipsMoving marks, in the transaction that makes or ends the
// relationships, the series whose rules read through them. A nil relationship
// is skipped, and one of a type no rule reads through asks nothing.
func (p *PG) relationshipsMoving(ctx context.Context, tx pgx.Tx, rels ...*Relationship) error {
	var comps, types []string
	for _, r := range rels {
		if readsThrough(r) {
			comps, types = append(comps, r.DownstreamID), append(types, r.Type)
		}
	}
	if len(comps) == 0 {
		return nil
	}
	marks, err := scanReaders(tx.Query(ctx, readersOfComponentsSQL, comps, types))
	if err != nil {
		return err
	}
	return p.markReaders(ctx, tx, marks)
}

// readsThrough reports whether rules read values through a relationship.
func readsThrough(r *Relationship) bool {
	return r != nil && r.DownstreamKind == relationship.KindComponent && slices.Contains(rules.ReadableTypes(), r.Type)
}

// upstreamGoing marks the series whose rules read a component that is about to
// be deleted, and its relationships with it.
func (p *PG) upstreamGoing(ctx context.Context, tx pgx.Tx, componentID string) error {
	marks, err := scanReaders(tx.Query(ctx, readersOfUpstreamSQL(), componentID))
	if err != nil {
		return err
	}
	return p.markReaders(ctx, tx, marks)
}

// markReaders writes the marks of series that must be evaluated though none of
// their own samples is new. Its caller asks for the event pass once tx commits
// (readersMarked); a pass that is not asked for finds them a tick later.
func (p *PG) markReaders(ctx context.Context, tx pgx.Tx, marks []seriesMark) error {
	if len(marks) == 0 {
		return nil
	}
	_, err := p.writeDueMarksOnChange(ctx, tx, nil, nil, marks)
	return err
}

// readersMarked has the event pass run now, for the marks a write just left.
func (p *PG) readersMarked(ctx context.Context) {
	p.kickEvents()
	p.settleEvents(ctx)
}

// readersOfSamplesSQL is the series whose rules read, through a relationship,
// a value on lane $1 with a sample whose id is in ($2, $3]: the reconcile
// pass's window. It is how a lost mark heals (ReconcileEventRules), the same
// way a series' own samples in the window do. A metric's samples are found
// through the id block range index, as the pass's own read finds them. A key is
// the name in effect, as the landing's wake reads it (readersOfLandingSQL).
func readersOfSamplesSQL(lane rules.Lane) string {
	touched := `select distinct s.component_id as component, s.instance, t.name as key
			from property s join property_type_in_effect() t on t.id = s.property_type_id
			where s.id > $2 and s.id <= $3 and s.component_id is not null
				and t.name in (select u.key from component_event_rule_upstream_read u where u.lane = $1)`
	if lane == rules.LaneMetric {
		touched = `select distinct s.owner_id as component, s.instance, t.name as key
			from (select distinct series_id from metric where id > $2 and id <= $3) m
			join metric_series s on s.id = m.series_id
			join metric_type_in_effect() t on t.id = s.metric_type_id
			where s.owner_kind = 'component'
				and t.name in (select u.key from component_event_rule_upstream_read u where u.lane = $1)`
	}
	return `with touched as materialized (` + touched + `),
	rel as materialized (
		select r.type, r.upstream, r.upstream_instance, r.downstream from (select distinct component as id from touched) k
		` + joinLiveSQL(rules.ReadableTypes(), "r.upstream = k.id") + `),
	hit as (
		select distinct r.downstream, u.rule_id, u.binding_id from touched l
		join rel r on r.upstream = l.component and r.upstream_instance = l.instance
		join component_event_rule_upstream_read u on u.relationship_type = r.type and u.key = l.key and u.lane = $1)
	` + readerSeriesSQL
}

// lanesReadThrough is the lanes on which an enabled rule reads a value through
// a relationship: none on most installs, where the reconcile pass then reads
// nothing more.
func (p *PG) lanesReadThrough(ctx context.Context) (map[rules.Lane]bool, error) {
	rows, err := p.pool.Query(ctx, `select distinct u.lane from component_event_rule_upstream_read u
		join component_event_rule r on r.id = u.rule_id and r.enabled`)
	if err != nil {
		return nil, fmt.Errorf("storage: lanes read through a relationship: %w", err)
	}
	lanes, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("storage: lanes read through a relationship: %w", err)
	}
	out := make(map[rules.Lane]bool, len(lanes))
	for _, l := range lanes {
		out[rules.Lane(l)] = true
	}
	return out, nil
}

// reconcileReaders marks the series whose rules read a value with a sample in
// the reconcile pass's window on a lane, and has the event pass evaluate them.
// A value that changed at no landing (a metric polled the same) is evaluated
// again too: the pass cannot tell a lost mark from one never written, and an
// evaluation that agrees changes nothing.
func (p *PG) reconcileReaders(ctx context.Context, lane rules.Lane, from, to int64) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin reconcile readers: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// Postgres would compile this short read, which takes longer than it does.
	if _, err := tx.Exec(ctx, `set local jit = off`); err != nil {
		return fmt.Errorf("storage: turn jit off: %w", err)
	}
	marks, err := scanReaders(tx.Query(ctx, readersOfSamplesSQL(lane), string(lane), from, to))
	if err != nil {
		return err
	}
	if len(marks) == 0 {
		return nil
	}
	if err := p.markReaders(ctx, tx, marks); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: commit reconcile readers: %w", err)
	}
	p.readersMarked(ctx)
	return nil
}
