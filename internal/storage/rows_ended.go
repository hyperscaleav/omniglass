package storage

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/rules"
)

// The rules after a table row ends (#4548, ADR-4411). An ended row is removed
// data, so what only it gave is written down as lost (value_lost, #4369) and
// the calculated values and system rules that read it are evaluated on what is
// left. An event rule on the row itself lets go in releaseEndedInstances. A row
// that is only missing is late, not removed, and changes nothing here.
//
// The end writes value_lost in its own transaction, its time unset, and the
// rules run after it commits (rerunEndedRows), so an evaluation begun before
// the end cannot raise an alarm later than the loss. The unset time is what the
// sweep finds if a server stops in between.

// endedRow is one table row that just ended: its component, the endpoint that
// read it, and its instance.
type endedRow struct {
	component, endpoint, instance string
}

// scanEndedRows collects the rows an ending statement returns.
func scanEndedRows(rows pgx.Rows, err error) ([]endedRow, error) {
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (e endedRow, err error) {
		var component *string
		if err := row.Scan(&component, &e.endpoint, &e.instance); err != nil {
			return e, err
		}
		if component != nil {
			e.component = *component
		}
		return e, nil
	})
}

// noteRowsLost writes down what components lost with the rows that ended: each
// type at an instance that a row's endpoint read and nothing gives now. It is
// written whether or not a rule reads the type, since a rule written later must
// not take the ended row's value for current. A row of another table that is
// not ended still gives it, missing or not, and what is still given runs the
// rules that read it at once.
func (p *PG) noteRowsLost(ctx context.Context, tx pgx.Tx, ended []endedRow) error {
	var comps, endpoints, instances []string
	for _, e := range ended {
		if e.component != "" {
			comps, endpoints, instances = append(comps, e.component), append(endpoints, e.endpoint), append(instances, e.instance)
		}
	}
	if len(comps) == 0 {
		return nil
	}
	// One owner's values are held by its own lock. A table that ends across a
	// fleet would fill Postgres' lock table, so it takes the one lock alone, as
	// the delete of a service does.
	owners := sortedUnique(comps)
	if len(owners) == 1 {
		if err := lockLostValues(ctx, tx, owners...); err != nil {
			return err
		}
	} else if _, err := tx.Exec(ctx, `select pg_advisory_xact_lock(hashtextextended($1, 0))`, lostValuesLock); err != nil {
		return fmt.Errorf("storage: hold the lock on values lost: %w", err)
	}
	days, err := p.metricLaneOf(ctx, tx)
	if err != nil {
		return err
	}
	// As in noteLost: it is priced far above what it costs.
	if err := noJIT(ctx, tx); err != nil {
		return err
	}
	transports, native := textArrayLiteral(transportNames()), textArrayLiteral(nativeKeys())
	const key = `coalesce((select k.name from metric_type k where k.id = g.metric_type_id), (select k.name from property_type k where k.id = g.property_type_id))`
	// unended is whether a row not ended still reads the key at the instance.
	unended := func(key string) string {
		return `exists (select 1 from endpoint e join table_instance ti on ti.endpoint_id = e.id
			where e.component = g.component_id and ti.instance = g.instance and ti.ended_at is null and ` + tableEmitsKeySQL("e", "ti", key) + `)`
	}
	var given dataChange
	if err := tx.QueryRow(ctx, `with x as materialized (
			select distinct * from unnest($1::uuid[], $2::text[], $3::text[]) u(component_id, source, instance)),
		g as (
			select x.component_id, s.metric_type_id, null::uuid as property_type_id, x.instance, max(n.ts) as ts
			from x join metric_series s on s.owner_id = x.component_id and s.owner_kind = 'component' and s.instance = x.instance
				and s.source = x.source and s.provenance = 'observed' and s.upstream_component_id is null
			cross join lateral (`+metricNewestSQL("s.id", days)+`) n
			group by 1, 2, 4
			union all
			select x.component_id, null, o.property_type_id, x.instance, max(o.observed_at)
			from x join property_observed o on o.owner_id = x.component_id and o.instance = x.instance and o.observer = x.source
				and o.provenance = 'observed'
			group by 1, 3, 4)
		, lost as (insert into value_lost (component_id, metric_type_id, property_type_id, instance, said_at)
		select g.component_id, g.metric_type_id, g.property_type_id, g.instance, g.ts from g
		where not `+unended(key)+`
			and not exists (select 1 from metric_series s cross join lateral (`+metricNewestSQL("s.id", days)+`) n
				where s.owner_id = g.component_id and s.metric_type_id = g.metric_type_id and s.instance = g.instance
					and s.provenance in ('observed', 'calculated') and `+seriesStandsSQL("s", "n.ts")+` and `+liveSampleSQL(transports, native)+`)
			and not exists (`+observerWalkSQL("g.component_id", "g.property_type_id", "g.instance")+`
				select 1 from (
					(select p.* from src cross join lateral (`+newestObservedSQL("component_id", "g.component_id", "g.property_type_id", "g.instance", "src.source", "value")+`) n
						join property p on p.id = n.id and p.ts = n.ts)
					union all
					(select c.* from property c where c.component_id = g.component_id and c.property_type_id = g.property_type_id
						and c.instance = g.instance and c.provenance = 'calculated' order by c.ts desc, c.id desc limit 1)) p
				where `+rowStandsSQL("p", rules.OwnerComponent)+` and `+liveRowSQL(transports, native)+`)
		order by 1, 2, 3, 4
		on conflict (owner_id, type_id, instance) do update set said_at = excluded.said_at, lost_at = 'infinity'
		returning component_id, type_id, instance),
		kept as (select g.component_id, coalesce(g.metric_type_id, g.property_type_id) as type_id from g
			where not exists (select 1 from lost l where l.component_id = g.component_id
				and l.type_id = coalesce(g.metric_type_id, g.property_type_id) and l.instance = g.instance))
		select coalesce(array_agg(distinct component_id::text), '{}'), coalesce(array_agg(distinct type_id::text), '{}') from kept`,
		comps, endpoints, instances).Scan(&given.components, &given.types); err != nil {
		return fmt.Errorf("storage: note what was lost with ended rows: %w", err)
	}
	// What something else still gives loses nothing, and the rules go by what
	// that says now (#4598): the ended row's value may have been the newer one.
	if len(given.components) == 0 {
		return nil
	}
	given.kind = changedRows
	return p.rerunRules(ctx, tx, given)
}

// endedRerunBatch is how many waiting components one transaction takes.
const endedRerunBatch = 100

// rerunEndedRows sets when the rows' values were lost and has the rules that
// read them evaluate, for one component or, with "", for every component whose
// loss has no time yet and no record's look waiting to give it one. It runs
// after the end has committed, and again from the sweep if a server stopped.
// After an upgrade a whole fleet can be waiting, so each transaction takes
// endedRerunBatch components, and what it did stays done.
func (p *PG) rerunEndedRows(ctx context.Context, component string) error {
	for {
		more, err := p.rerunEndedBatch(ctx, component)
		if err != nil || !more {
			return err
		}
	}
}

// rerunEndedBatch is one transaction of rerunEndedRows. more is whether it took
// a whole batch.
func (p *PG) rerunEndedBatch(ctx context.Context, component string) (more bool, err error) {
	err = p.sampleWrite(ctx, "run the rules of ended table rows", func(ctx context.Context, tx pgx.Tx) error {
		var comps []string
		if err := tx.QueryRow(ctx, `select coalesce(array_agg(w.component_id::text), '{}') from (
				select distinct v.component_id from value_lost v where v.lost_at = 'infinity' and v.component_id is not null
					and ($1::uuid is null or v.component_id = $1::uuid) and not `+waitsSQL("v.component_id")+`
				order by v.component_id limit $2) w`, nullIfEmpty(component), endedRerunBatch).Scan(&comps); err != nil {
			return fmt.Errorf("storage: read what ended rows lost: %w", err)
		}
		more = len(comps) == endedRerunBatch
		if len(comps) == 0 {
			return nil
		}
		// A delete of one of them takes its row and then these (Locking).
		if _, err := tx.Exec(ctx, `select 1 from component where id = any($1::uuid[]) order by id for key share`, comps); err != nil {
			return fmt.Errorf("storage: hold the components whose rows ended: %w", err)
		}
		// settleLost, returning what it stamped: a row that ended since the read
		// above is stamped here too, so its rules must run here.
		var types []string
		if err := tx.QueryRow(ctx, `with settled as (update value_lost set lost_at = greatest(clock_timestamp(), said_at)
				where owner_id = any($1::uuid[]) and lost_at = 'infinity' returning type_id)
			select coalesce(array_agg(distinct type_id::text), '{}') from settled`, comps).Scan(&types); err != nil {
			return fmt.Errorf("storage: set when ended rows lost their values: %w", err)
		}
		return p.rerunRules(ctx, tx, dataChange{kind: changedRows, components: comps, types: types})
	})
	return more && err == nil, err
}

// rowsBackSQL strikes what was lost of the rows a complete read lists again,
// part of the statement that records the read (t is the table read, $2 its
// instances). It gives back each component and type the rules go by again.
// Most components have lost nothing, and it is one probe.
var rowsBackSQL = `delete from value_lost v using t join endpoint e on e.id = t.endpoint_id
	where v.component_id = e.component and v.instance = any($2::text[]) and ` + tableEmitsKeySQL("e", "t",
	"coalesce((select k.name from metric_type k where k.id = v.metric_type_id), (select k.name from property_type k where k.id = v.property_type_id))") + `
	returning v.component_id, v.type_id`

// rowsRevivedSQL is the same components and types for an ended row the read
// lists again with nothing written as lost, because another endpoint gave its
// values all along: the value that came back may be the newer one (#4598). It
// reads the rows as they were before the statement recorded the read.
var rowsRevivedSQL = `select r.component, k.id from (select distinct e.component, t.endpoint_id, t.function_name from t
		join endpoint e on e.id = t.endpoint_id
		join table_instance ti on ti.endpoint_id = t.endpoint_id and ti.function_name = t.function_name
		where ti.instance = any($2::text[]) and ti.ended_at is not null) r
	join endpoint e on e.id = r.endpoint_id
	cross join lateral (select m.id from metric_type m where ` + tableEmitsKeySQL("e", "r", "m.name") + `
		union all select p.id from property_type p where ` + tableEmitsKeySQL("e", "r", "p.name") + `) k`

// rerunRowsBack has the rules that read what came back run again: a row that
// returns saying what it said before moves no value, so nothing else marks them.
func (p *PG) rerunRowsBack(ctx context.Context, tx pgx.Tx, rows pgx.Rows, err error) error {
	if err != nil {
		return err
	}
	c := dataChange{kind: changedRows}
	var component, typeID string
	if _, err := pgx.ForEachRow(rows, []any{&component, &typeID}, func() error {
		c.components, c.types = append(c.components, component), append(c.types, typeID)
		return nil
	}); err != nil {
		return err
	}
	if len(c.components) == 0 {
		return nil
	}
	c.components, c.types = sortedUnique(c.components), sortedUnique(c.types)
	return p.rerunRules(ctx, tx, c)
}

// rerunRowCalcs marks the calc rules that read a type ended rows took away, on
// the components and on the systems they are in.
func rerunRowCalcs(p *PG, ctx context.Context, tx pgx.Tx, c dataChange) error {
	for _, t := range []calcTier{componentCalc, systemCalc} {
		rows, err := tx.Query(ctx, `select distinct rule_id::text from `+t.rule+`_input
			where metric_type_id = any($1::uuid[]) or property_type_id = any($1::uuid[]) order by 1`, c.types)
		if err != nil {
			return fmt.Errorf("storage: read the calc rules of ended rows: %w", err)
		}
		ruleIDs, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return fmt.Errorf("storage: read the calc rules of ended rows: %w", err)
		}
		if len(ruleIDs) == 0 {
			continue
		}
		owners := c.components
		if t.kind == rules.OwnerSystem {
			if owners, err = systemsOfComponents(ctx, tx, c.components); err != nil {
				return err
			}
		}
		for _, rule := range ruleIDs {
			if err := settleCalcOwnersOf(ctx, tx, t, owners, rule); err != nil {
				return err
			}
		}
	}
	return nil
}

// rerunRowSystemRules marks the systems of the components that a rule reaching
// them reads a lost key on, and no other.
func rerunRowSystemRules(p *PG, ctx context.Context, tx pgx.Tx, c dataChange) error {
	systems, err := systemsOfComponents(ctx, tx, c.components)
	if err != nil || len(systems) == 0 {
		return err
	}
	rows, err := tx.Query(ctx, `select s.id::text from system s where s.id = any($1::uuid[]) and exists (
			select 1 from system_event_rule_read r
			join system_event_rule_binding b on b.rule_id = r.rule_id and (r.binding_id is null or r.binding_id = b.id)
				and `+bindingReachesSQL("b", "s")+`
			where r.reach <> 'system' and r.key in (select name from metric_type where id = any($2::uuid[])
				union all select name from property_type where id = any($2::uuid[])))
		order by 1`, systems, c.types)
	if err != nil {
		return fmt.Errorf("storage: the systems that read what ended rows gave: %w", err)
	}
	readers, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return fmt.Errorf("storage: the systems that read what ended rows gave: %w", err)
	}
	return p.markSystemsChanged(ctx, tx, readers...)
}

func systemsOfComponents(ctx context.Context, tx pgx.Tx, components []string) ([]string, error) {
	rows, err := tx.Query(ctx, `select distinct downstream_system_id::text from membership_relationship
		where upstream_component_id = any($1::uuid[]) order by 1`, components)
	if err != nil {
		return nil, fmt.Errorf("storage: read the systems of components: %w", err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("storage: read the systems of components: %w", err)
	}
	return out, nil
}

// dropLostSQL is retention's delete of what was written down as lost of the
// instances it drops (gone, whose owner column is named). A loss is kept while
// a series or property the same statement does not drop still stores that type
// at that instance, from another source, or a rule would read it as current.
// gone is every row going, so two sources dropped at once do not hold it for
// each other.
func dropLostSQL(component string) string {
	// An uncorrelated list, so Postgres hashes it once for the whole pass.
	dropped := func(x string) string {
		return x + `.provenance = 'observed' and (v.component_id, v.instance, coalesce(` + x + `.source, ''))
			in (select o.` + component + `, o.instance, o.source from gone o)`
	}
	return `delete from value_lost v using gone g
		where v.component_id = g.` + component + ` and v.instance = g.instance
			and not exists (select 1 from metric_series s where s.owner_id = v.component_id and s.metric_type_id = v.metric_type_id
				and s.instance = v.instance and s.provenance in ('observed', 'calculated') and not (` + dropped("s") + `))
			and not exists (select 1 from property p where p.component_id = v.component_id and p.property_type_id = v.property_type_id
				and p.instance = v.instance and p.provenance in ('observed', 'calculated') and not (` + dropped("p") + `))`
}

// heldByRowSQL is whether a component's value at a source and instance is on a
// table row not ended: a late row, which still counts where removed values are
// left out. Each argument is an SQL expression.
func heldByRowSQL(component, source, instance, key string) string {
	return `exists (select 1 from endpoint e join table_instance ti on ti.endpoint_id = e.id
		where e.component = ` + component + ` and e.name = ` + source + ` and ti.instance = ` + instance + ` and ti.ended_at is null
			and ` + tableEmitsKeySQL("e", "ti", key) + `)`
}
