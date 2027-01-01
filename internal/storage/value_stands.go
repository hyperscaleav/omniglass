package storage

import (
	"context"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/rules"
)

// Whether a stored value still counts as current for a rule (#4369). One a
// service reported does while its link stands (linkStandsSQL). One that was
// worked out does until what it was worked out from is lost with a link:
// value_lost then says up to when the owner's values of the type are over, and
// one that comes later counts.

// notOverSQL is whether a value that names no service is not over. Each argument
// is an SQL expression: the service it names, its owner, its type and its time.
func notOverSQL(managedBy, owner, typeID, at string) string {
	return fmt.Sprintf(`not exists (select 1 from value_lost vl where %s is null
		and vl.owner_id = %s and vl.type_id = %s and vl.instance = '' and vl.ended_through >= %s)`, managedBy, owner, typeID, at)
}

// seriesStandsSQL is whether a metric series' (an alias) sample at a time (an
// SQL expression) still counts.
func seriesStandsSQL(s, at string) string {
	return "(" + linkStandsSQL(s+".upstream_component_id", s+".record_id", at, s+".owner_kind", s+".owner_id") +
		" and " + notOverSQL(s+".upstream_component_id", s+".owner_id", s+".metric_type_id", at) + ")"
}

// rowStandsSQL is whether a property row (an alias) of an owner of a kind
// (component or system) still counts.
func rowStandsSQL(p, kind string) string {
	return standsSQL(p, kind, p+"."+kind+"_id")
}

func standsSQL(p, kind, owner string) string {
	return "(" + linkStandsSQL(p+".upstream_component_id", p+".record_id", p+".ts", "'"+kind+"'", owner) +
		" and " + notOverSQL(p+".upstream_component_id", owner, p+".property_type_id", p+".ts") + ")"
}

// propertyColumns is what newestStandingSQL reads of a property row p, after
// its owner.
const propertyColumns = `p.property_type_id, p.instance, p.value, p.ts, p.id, p.provenance, p.source, p.source_rule_id, p.upstream_component_id, p.record_id`

// newestPropertySQL is one property's newest row at one instance of an owner,
// for newestStandingSQL. Each argument is an SQL expression but col, the
// owner's column.
func newestPropertySQL(col, owner, typeID, instance string) string {
	return newestRowSQL(col, owner, typeID, instance, `p.provenance in ('observed', 'calculated')`)
}

// newestHandPropertySQL is newestPropertySQL for handFirstSQL, which also
// finds a property that holds only a value set by hand.
func newestHandPropertySQL(col, owner, typeID, instance string) string {
	return newestRowSQL(col, owner, typeID, instance, handPropertySQL)
}

func newestRowSQL(col, owner, typeID, instance, among string) string {
	return `select p.` + col + ` as owner_id, ` + propertyColumns + ` from property p
		where p.` + col + ` = ` + owner + ` and p.property_type_id = ` + typeID + ` and p.instance = ` + instance + `
			and ` + among + ` order by p.ts desc, p.id desc limit 1`
}

// newestStandingSQL is the newest property rows that still count, given a read
// of the newest there are (owner_id and propertyColumns), one per type and
// instance of an owner of the kind. A newest row that stands is itself the
// answer. Behind one that does not, the newest of each record still linked to
// the owner is an index probe, and no link is checked for a row that names a
// record: an ended one may have left a long history, read on every evaluation.
func newestStandingSQL(kind, newest string) string {
	return `select n.* from (` + newest + `) d cross join lateral (
		(select d.* where ` + standsSQL("d", kind, "d.owner_id") + `)
		union all
		(` + standingRowSQL(kind, "", "") + `)
		limit 1) n`
}

// standingRowSQL is the newest property row that counts at d, a row with
// owner_id, property_type_id and instance. without, when set, is an SQL
// expression of a service whose rows are passed over; only, when set, is one more
// predicate over the row p.
func standingRowSQL(kind, without, only string) string {
	col := kind + "_id"
	const order = ` order by p.ts desc, p.id desc limit 1`
	from := `select p.` + col + ` as owner_id, ` + propertyColumns + ` from property p
			where p.` + col + ` = d.owner_id and p.property_type_id = d.property_type_id and p.instance = d.instance
				and p.provenance in ('observed', 'calculated')`
	if only != "" {
		from += ` and ` + only
	}
	link := ""
	if without != "" {
		from += ` and p.upstream_component_id is distinct from ` + without
		link = ` and r.upstream_component_id <> ` + without
	}
	return `select p.* from (
			(select l.* from ` + recordRows + ` r
				join service_record sr on sr.service_id = r.upstream_component_id and sr.key_id = r.key_id and sr.value = r.value
				cross join lateral (` + from + ` and p.record_id = sr.id` + order + `) l
				where r.ended_at is null and r.downstream_` + col + ` = d.owner_id` + link + `)
			union all
			(` + from + ` and p.record_id is null and ` + rowStandsSQL("p", kind) + order + `)) p` + order
}

// liveSampleSQL is whether a component's metric series s, newest sample n, is one
// that something it has now reports (liveInstanceSQL). transports and native are the
// transportNames and nativeKeys.
func liveSampleSQL(transports, native string) string {
	return "(s.provenance <> 'observed' or " + liveInstanceSQL("s.instance", "s.source", "s.upstream_component_id", "s.record_id", "n.ts", "'component'", "s.owner_id", transports,
		"(select k.name from metric_type k where k.id = s.metric_type_id)", native) + ")"
}

// liveRowSQL is liveSampleSQL of a component's property row p.
func liveRowSQL(transports, native string) string {
	return "(p.provenance <> 'observed' or " + liveInstanceSQL("p.instance", "p.source", "p.upstream_component_id", "p.record_id", "p.ts", "'component'", "p.component_id", transports,
		"(select k.name from property_type k where k.id = p.property_type_id)", native) + ")"
}

// lostValuesLock is the lock every write shares that ends or makes a link, and that
// a delete of a service with live links takes alone (Locking). Whether a link's end
// leaves its owner without a value turns on the owner's other links, so two such
// writes on one owner go one after the other. A delete can end the links of
// thousands of owners at once, where a lock for each would fill Postgres' lock table.
const lostValuesLock = "value_lost"

// lockLostValues holds what the owners have and lose still, for a write that ends or
// makes a link of theirs: no other write does until this one commits.
func lockLostValues(ctx context.Context, tx pgx.Tx, owners ...string) error {
	if _, err := tx.Exec(ctx, `select pg_advisory_xact_lock_shared(hashtextextended($1, 0))`, lostValuesLock); err != nil {
		return fmt.Errorf("storage: share the lock on values lost: %w", err)
	}
	for _, owner := range slices.Compact(slices.Sorted(slices.Values(owners))) {
		if err := lockAdvisory(ctx, tx, lostValuesLock+"/"+owner); err != nil {
			return err
		}
	}
	return nil
}

// lockLostWithService is lockLostValues for a delete of a service. One with no live
// link, as most components are, takes nothing. The caller holds the service's
// records, so no link of it is made meanwhile.
func lockLostWithService(ctx context.Context, tx pgx.Tx, service string) error {
	if _, err := tx.Exec(ctx, `select pg_advisory_xact_lock(hashtextextended($1, 0))
		where exists (select 1 from `+recordRows+` r where r.upstream_component_id = $2::uuid and r.ended_at is null)`, lostValuesLock, service); err != nil {
		return fmt.Errorf("storage: hold the lock on values lost: %w", err)
	}
	return nil
}

// noteLost writes down what the owners of a kind lose with a service: each instance of
// a type it gave them a value of that nothing gives them now. record is the record whose
// link just ended, or "" for a service about to be deleted, which takes all it
// reported with it. A component's rules pass over what an endpoint it no longer has
// once read (liveInstanceSQL), so that is nothing they are given. The time of the loss is set when the rules look again
// (settleLost), after which no evaluation can still read the value. The caller holds
// the owners' values (lockLostValues, lockLostWithService).
func (p *PG) noteLost(ctx context.Context, tx pgx.Tx, kind string, owners []string, service, record string) error {
	if len(owners) == 0 {
		return nil
	}
	days, err := p.metricLaneOf(ctx, tx)
	if err != nil {
		return err
	}
	// Whether an endpoint still reads a key is priced far above what it costs, and
	// Postgres would spend longer compiling the statement than running it.
	if err := noJIT(ctx, tx); err != nil {
		return err
	}
	without, others := "", "true"
	if record == "" {
		without, others = "$2::uuid", "s.upstream_component_id is distinct from $2::uuid"
	}
	args := []any{owners, service, record}
	liveSample, liveRow := "true", ""
	if kind == rules.OwnerComponent {
		args = append(args, transportNames(), nativeKeys())
		liveSample, liveRow = liveSampleSQL("$4::text[]", "$5::text[]"), liveRowSQL("$4::text[]", "$5::text[]")
	}
	const said = `upstream_component_id = $2::uuid and (nullif($3, '') is null or x.record_id is null or x.record_id = nullif($3, '')::uuid)`
	if _, err := tx.Exec(ctx, `insert into value_lost (`+kind+`_id, metric_type_id, property_type_id, instance, said_at)
		select g.owner_id, g.metric_type_id, null::uuid, g.instance, g.ts from (
			select x.owner_id, x.metric_type_id, x.instance, max(n.ts) as ts from metric_series x cross join lateral (`+metricNewestSQL("x.id", days)+`) n
			where x.owner_id = any($1::uuid[]) and x.owner_kind = '`+kind+`' and x.provenance = 'observed' and x.`+said+`
			group by 1, 2, 3) g
		where not exists (select 1 from metric_series s cross join lateral (`+metricNewestSQL("s.id", days)+`) n
			where s.owner_id = g.owner_id and s.metric_type_id = g.metric_type_id and s.instance = g.instance and s.provenance in ('observed', 'calculated')
				and `+others+` and `+seriesStandsSQL("s", "n.ts")+` and `+liveSample+`)
		union all
		select d.owner_id, null, d.property_type_id, d.instance, d.ts from (
			select k.owner_id, k.property_type_id, k.instance, n.ts
			from (select distinct o.owner_id, o.property_type_id, o.instance from property_observed o
				where o.owner_id = any($1::uuid[]) and o.provenance = 'observed' and o.observer like $2::text || '/%') k
			cross join lateral (select x.ts from property x where x.`+kind+`_id = k.owner_id and x.property_type_id = k.property_type_id
				and x.instance = k.instance and x.provenance = 'observed' and x.`+said+` order by x.ts desc, x.id desc limit 1) n) d
		where not exists (`+standingRowSQL(kind, without, liveRow)+`)
		on conflict (owner_id, type_id, instance) do update set said_at = excluded.said_at, lost_at = 'infinity'`, args...); err != nil {
		return fmt.Errorf("storage: note what was lost with a link: %w", err)
	}
	return nil
}

// settleLost sets when what the owners lost was lost, as their rules look again:
// the link's end has committed, so an evaluation that starts now reads without
// it, and what one raises later never stood on it.
func settleLost(ctx context.Context, tx pgx.Tx, owners []string) error {
	if _, err := tx.Exec(ctx, `update value_lost set lost_at = greatest(clock_timestamp(), said_at)
		where owner_id = any($1::uuid[]) and lost_at = 'infinity'`, owners); err != nil {
		return fmt.Errorf("storage: set when values were lost: %w", err)
	}
	return nil
}

// foundAgain takes back what noteLost wrote of what a record gives its
// owner a value of, as it is linked. A calculated value that is over stays over.
func foundAgain(ctx context.Context, tx pgx.Tx, owner, record string) error {
	if _, err := tx.Exec(ctx, `delete from value_lost v where v.owner_id = $1::uuid and v.ended_through is null
		and (exists (select 1 from metric_series s where s.owner_id = v.owner_id and s.metric_type_id = v.metric_type_id and s.instance = v.instance and s.record_id = $2::uuid)
			or exists (select 1 from property p where p.record_id = $2::uuid and p.property_type_id = v.property_type_id and p.instance = v.instance
				and coalesce(p.component_id, p.system_id) = v.owner_id))`, owner, record); err != nil {
		return fmt.Errorf("storage: take back what a link gives again: %w", err)
	}
	return nil
}

// endCalcValues ends the value a calc rule last worked out on each of the owners it
// can't be worked out on any more, an input having been lost with a link. What a rule
// holds on it is then let go of as what stood on the record's own value is
// (lookAgain), and what is worked out from it looks again. The value stays stored,
// and shows as the last one there was.
func (p *PG) endCalcValues(ctx context.Context, tx pgx.Tx, r CalcRule, owners []string, days string) error {
	t := calcTierOf(r.OwnerKind)
	pf := &calcPrefetch{inputs: map[calcInputKey][]calcInputRow{}}
	if err := prefetchInput(ctx, tx, pf, t, owners, r.OutputLane, r.outputID, "", true, true, days); err != nil {
		return err
	}
	var held []string
	for _, id := range owners {
		current, _, err := currentOutput(context.WithValue(ctx, calcPrefetchKey{}, pf), tx, r, calcOwner{kind: r.OwnerKind, id: id}, days)
		if err != nil {
			return err
		}
		if current != nil {
			held = append(held, id)
		}
	}
	if len(held) == 0 {
		return nil
	}
	newest := `select max(p.ts) from property p where p.` + r.OwnerKind + `_id = l.owner and p.property_type_id = $2::uuid and p.instance = '' and p.provenance = 'calculated'`
	typeCol := "property_type_id"
	if r.OutputLane == rules.LaneMetric {
		newest = `select max(n.ts) from metric_series s cross join lateral (` + metricNewestSQL("s.id", days) + `) n
			where s.owner_id = l.owner and s.metric_type_id = $2::uuid and s.instance = '' and s.provenance = 'calculated'`
		typeCol = "metric_type_id"
	}
	rows, err := tx.Query(ctx, `insert into value_lost as v (`+r.OwnerKind+`_id, `+typeCol+`, said_at, ended_through)
		select l.owner, $2::uuid, n.ts, n.ts from unnest($1::uuid[]) l(owner) cross join lateral (`+newest+`) n(ts) where n.ts is not null
		order by l.owner
		on conflict (owner_id, type_id, instance) do update set said_at = excluded.said_at, lost_at = 'infinity', ended_through = excluded.ended_through
			where v.ended_through is null or v.ended_through < excluded.ended_through
		returning owner_id::text`, held, r.outputID)
	if err != nil {
		return fmt.Errorf("storage: end calculated values: %w", err)
	}
	ended, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return fmt.Errorf("storage: end calculated values: %w", err)
	}
	if len(ended) == 0 {
		return nil
	}
	if _, err := tx.Exec(ctx, `insert into record_value_move (lane, `+r.OwnerKind+`_id) select 'rules', l.id from unnest($1::uuid[]) l(id)`, ended); err != nil {
		return fmt.Errorf("storage: note whose rules look again: %w", err)
	}
	p.afterCommit(ctx, tx, p.settleRecordValues, false)
	return nil
}
