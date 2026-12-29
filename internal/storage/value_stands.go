package storage

import (
	"context"
	"fmt"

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
		and vl.owner_id = %s and vl.type_id = %s and vl.ended_through >= %s)`, managedBy, owner, typeID, at)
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
	return `select p.` + col + ` as owner_id, ` + propertyColumns + ` from property p
		where p.` + col + ` = ` + owner + ` and p.property_type_id = ` + typeID + ` and p.instance = ` + instance + `
			and p.provenance in ('observed', 'calculated') order by p.ts desc, p.id desc limit 1`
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

// noteLost writes down what the owners of a kind lose with a service: each type
// it gave them a value of that nothing gives them now. record is the record whose
// link just ended, or "" for a service about to be deleted, which takes all it
// reported with it. A component's rules pass over what an endpoint it no longer has
// once read (liveInstanceSQL), so that is nothing they are given. The time of the loss is set when the rules look again
// (settleLost), after which no evaluation can still read the value.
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
		liveSample = liveInstanceSQL("s.instance", "s.source", "s.upstream_component_id", "s.record_id", "n.ts", "'component'", "s.owner_id", "$4::text[]",
			"(select k.name from metric_type k where k.id = s.metric_type_id)", "$5::text[]")
		liveRow = "(p.provenance <> 'observed' or " + liveInstanceSQL("p.instance", "p.source", "p.upstream_component_id", "p.record_id", "p.ts", "'component'", "p.component_id", "$4::text[]",
			"(select k.name from property_type k where k.id = p.property_type_id)", "$5::text[]") + ")"
	}
	const said = `upstream_component_id = $2::uuid and (nullif($3, '') is null or x.record_id is null or x.record_id = nullif($3, '')::uuid)`
	if _, err := tx.Exec(ctx, `insert into value_lost (`+kind+`_id, metric_type_id, property_type_id, said_at)
		select g.owner_id, g.metric_type_id, null::uuid, g.ts from (
			select x.owner_id, x.metric_type_id, max(n.ts) as ts from metric_series x cross join lateral (`+metricNewestSQL("x.id", days)+`) n
			where x.owner_id = any($1::uuid[]) and x.owner_kind = '`+kind+`' and x.provenance = 'observed' and x.`+said+`
			group by 1, 2) g
		where not exists (select 1 from metric_series s cross join lateral (`+metricNewestSQL("s.id", days)+`) n
			where s.owner_id = g.owner_id and s.metric_type_id = g.metric_type_id and s.provenance in ('observed', 'calculated')
				and `+others+` and `+seriesStandsSQL("s", "n.ts")+` and `+liveSample+`)
		union all
		select g.owner_id, null, g.property_type_id, g.ts from (
			select k.owner_id, k.property_type_id, max(n.ts) as ts
			from (select distinct o.owner_id, o.property_type_id, o.instance from property_observed o
				where o.owner_id = any($1::uuid[]) and o.provenance = 'observed' and o.observer like $2::text || '/%') k
			cross join lateral (select x.ts from property x where x.`+kind+`_id = k.owner_id and x.property_type_id = k.property_type_id
				and x.instance = k.instance and x.provenance = 'observed' and x.`+said+` order by x.ts desc, x.id desc limit 1) n
			group by 1, 2) g
		where not exists (select 1 from (select g.owner_id, g.property_type_id, i.instance from (
				select distinct o.instance from property_observed o where o.owner_id = g.owner_id and o.property_type_id = g.property_type_id
				union select '') i) d
			cross join lateral (`+standingRowSQL(kind, without, liveRow)+`) n)
		on conflict (owner_id, type_id) do update set said_at = excluded.said_at, lost_at = 'infinity'`, args...); err != nil {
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

// foundAgain takes back what noteLost wrote of the types a record gives its
// owner a value of, as it is linked. A calculated value that is over stays over.
func foundAgain(ctx context.Context, tx pgx.Tx, owner, record string) error {
	if _, err := tx.Exec(ctx, `delete from value_lost v where v.owner_id = $1::uuid and v.ended_through is null
		and (exists (select 1 from metric_series s where s.owner_id = v.owner_id and s.metric_type_id = v.metric_type_id and s.record_id = $2::uuid)
			or exists (select 1 from property p where p.record_id = $2::uuid and p.property_type_id = v.property_type_id
				and coalesce(p.component_id, p.system_id) = v.owner_id))`, owner, record); err != nil {
		return fmt.Errorf("storage: take back what a link gives again: %w", err)
	}
	return nil
}

// lostInput is whether nothing the rule reads has a value or can do without one, so that what it last
// worked out may stand on a link that ended.
func (o calcOutcome) lostInput() bool {
	return len(o.missing) > 0 && !o.held && !o.noMembers && o.err == ""
}

// endCalcValues ends the value a calc rule last worked out on each of the owners
// that lost it: an input it read was lost with a link since it last changed, and
// none has a value now. What a rule holds on it is then let go of as what stood on the
// record's own value is (lookAgain), and what is worked out from it looks again.
// The value stays stored, and shows as the last one there was.
func (p *PG) endCalcValues(ctx context.Context, tx pgx.Tx, r CalcRule, owners []string, days string) error {
	var held []string
	for _, id := range owners {
		current, _, err := currentOutput(ctx, tx, r, calcOwner{kind: r.OwnerKind, id: id}, days)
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
	metrics, properties := inputTypeIDs(currentInputs(r))
	member := `select o.id as owner, o.id as member from unnest($1::uuid[]) o(id)`
	if r.OwnerKind == rules.OwnerSystem {
		member = `select s.id as owner, m.upstream_component_id as member from system s join slot_fill f on f.system_id = s.id
			join membership_relationship m on m.id = f.membership_relationship_id
			join system_slot r on r.id = f.slot_id and ` + slotOfSystemSQL("r", "s") + `
			where s.id = any($1::uuid[]) and m.upstream_component_id is not null`
	}
	newest := `select max(p.ts) from property p where p.` + r.OwnerKind + `_id = l.owner and p.property_type_id = $4::uuid and p.instance = '' and p.provenance = 'calculated'`
	typeCol := "property_type_id"
	if r.OutputLane == rules.LaneMetric {
		newest = `select max(n.ts) from metric_series s cross join lateral (` + metricNewestSQL("s.id", days) + `) n
			where s.owner_id = l.owner and s.metric_type_id = $4::uuid and s.instance = '' and s.provenance = 'calculated'`
		typeCol = "metric_type_id"
	}
	rows, err := tx.Query(ctx, `with read as (`+member+`),
		lost as (select distinct r.owner from read r join value_lost v on v.owner_id = r.member and v.type_id = any($2::uuid[] || $3::uuid[])
			join `+r.OwnerKind+`_calc_rule_state st on st.rule_id = $5::uuid and st.`+r.OwnerKind+`_id = r.owner
			where v.lost_at >= coalesce(st.inputs_changed_at, '-infinity'))
		insert into value_lost as v (`+r.OwnerKind+`_id, `+typeCol+`, said_at, ended_through)
		select l.owner, $4::uuid, n.ts, n.ts from lost l cross join lateral (`+newest+`) n(ts) where n.ts is not null
		order by l.owner
		on conflict (owner_id, type_id) do update set said_at = excluded.said_at, lost_at = 'infinity', ended_through = excluded.ended_through
			where v.ended_through is null or v.ended_through < excluded.ended_through
		returning owner_id::text`, held, metrics, properties, r.outputID, r.ID)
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
	for _, id := range ended {
		if err := noteRules(ctx, tx, "", r.OwnerKind, id); err != nil {
			return err
		}
	}
	p.afterCommit(ctx, tx, p.settleRecordValues, false)
	return nil
}

// currentInputs is a calc rule's inputs but those that fold the past, which a
// link that ends does not take away.
func currentInputs(r CalcRule) []rules.CalcInput {
	var out []rules.CalcInput
	for i, in := range typedInputs(r) {
		if !in.Folded() {
			out = append(out, r.Inputs[i])
		}
	}
	return out
}

// endOnLostLink ends what a system rule holds on a fill when none of the values
// it reads there still counts and one of them was lost with a link after the rule
// took hold (ADR-3820 point 6). While any other value it reads stands, or it reads
// something that needs no value (ReadsBeyondValues), it may not have stood on the
// record alone, and is held as for any value that is missing.
func (p *PG) endOnLostLink(ctx context.Context, tx pgx.Tx, sys ownerRef, r evaluatedRule, f slotFill, identity string, h heldFill) error {
	if f.missing == "" || h.alarmID == "" && !h.firing {
		return nil
	}
	owners, keys, held := f.reads(r.evaluate, sys.ID)
	if held {
		return nil
	}
	var lost bool
	if err := tx.QueryRow(ctx, `select exists (select 1 from unnest($1::uuid[], $2::text[]) k(owner, key)
			join value_lost v on v.owner_id = k.owner and v.type_id in ((select t.id from metric_type_in_effect() t where t.name = k.key),
				(select t.id from property_type_in_effect() t where t.name = k.key))
			where v.lost_at >= coalesce((select f.since from system_event_rule_firing f where f.rule_id = $3::uuid and f.system_id = $4::uuid and f.identity = $5),
				(select a.raised_at from alarm a where a.id = nullif($6, '')::uuid)))`,
		owners, keys, r.ID, sys.ID, identity, h.alarmID).Scan(&lost); err != nil {
		return fmt.Errorf("storage: read whether a system rule's value was lost with a link: %w", err)
	}
	if !lost {
		return nil
	}
	return p.endSystemFiring(ctx, tx, "", &r.SystemEventRule, sys, identity, h.alarmID, h.firing, nil,
		ClearReasonLinkEnded, "the record it stood on is not about this system any more")
}

// reads is every key a fill reads and on what, in step, and whether the rule may
// still stand: one of them has a value, or it reads more than values.
func (b slotFill) reads(j *rules.StandardEvaluator, system string) (owners, keys []string, held bool) {
	held = j.ReadsBeyondValues()
	add := func(owner, key string, has bool) {
		if owner != "" {
			owners, keys = append(owners, owner), append(keys, key)
		}
		held = held || has
	}
	for _, r := range j.SystemReads() {
		_, has := b.fill.System[r.Key]
		add(system, r.Key, has)
	}
	for _, r := range j.Reads() {
		_, has := b.values[r.Slot].Values[r.Key]
		add(b.members[r.Slot].componentID, r.Key, has || len(b.values[r.Slot].Instances[r.Key]) > 0)
	}
	for _, m := range b.listed {
		for _, k := range append(readKeys(j.ListReads(), m.slot), readKeys(j.MemberReads(), "")...) {
			_, has := m.values[k]
			add(m.componentID, k, has)
		}
	}
	return owners, keys, held
}
