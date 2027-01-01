package storage

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/hyperscaleav/omniglass/internal/rules"
)

// A value is gone when the endpoint that read it is deleted, or its driver no
// longer reads it (#4547). It is still stored, as all history is. The write only
// writes down whose rules look again (noteEndpointValues), so that a driver of
// thousands of components saves at once. lookAgain then takes a few owners a
// transaction: it writes down what they lost (noteGone), and their rules run
// through rerunRules, as for a link that ended. What a server that stops part
// way left is still written down, and the next pass does it.

// ClearReasonDriverChanged is why an alarm cleared that stood only on a value its
// driver no longer reads.
const ClearReasonDriverChanged = "driver_changed"

// noteEndpointValues has the rules look again at everything the endpoints give
// values to: the components they are on, and what a live record of one of those
// names. endpoints is the predicate over endpoint e, on $1. The caller is about
// to take values away, or give them back, in this transaction.
func (p *PG) noteEndpointValues(ctx context.Context, tx pgx.Tx, endpoints string, arg any, cause clearCause) error {
	tag, err := tx.Exec(ctx, `with on_it as (select distinct e.component from endpoint e where `+endpoints+` and e.component is not null)
		insert into record_value_move (lane, component_id, system_id, gone_reason, gone_detail)
		select 'rules', o.c, o.s, $2, $3 from (
			select component as c, null::uuid as s from on_it
			union select r.downstream_component_id, r.downstream_system_id from `+recordRows+` r join on_it on on_it.component = r.upstream_component_id
				where r.ended_at is null) o
		where num_nonnulls(o.c, o.s) = 1
		order by o.c, o.s`, arg, cause.reason, cause.message)
	if err != nil {
		return fmt.Errorf("storage: note whose values are gone: %w", err)
	}
	if tag.RowsAffected() > 0 {
		p.afterCommit(ctx, tx, p.settleRecordValues, false)
	}
	return nil
}

// noteGone writes down what the components lost: each instance of a type that
// something observed and nothing gives them now (value_lost), so that a calc
// rule takes it for removed and not for late. A value already written down is
// left as it is, and one that something gives again is struck, as foundAgain
// does for a link: the tick would else pass over a calc rule whose inputs are
// as they were before. The caller holds the components' values (lockLostValues).
func (p *PG) noteGone(ctx context.Context, tx pgx.Tx, components []string) error {
	if len(components) == 0 {
		return nil
	}
	days, err := p.metricLaneOf(ctx, tx)
	if err != nil {
		return err
	}
	// As in noteLost.
	if err := noJIT(ctx, tx); err != nil {
		return err
	}
	live, liveRow := liveSampleSQL("$2::text[]", "$3::text[]"), liveRowSQL("$2::text[]", "$3::text[]")
	// given is whether something the component has now gives it a value of the
	// type at the instance d names (owner_id, type ids and instance).
	metricGiven := func(d string) string {
		return `exists (select 1 from metric_series s cross join lateral (` + metricNewestSQL("s.id", days) + `) n
			where s.owner_id = ` + d + `.owner_id and s.metric_type_id = ` + d + `.metric_type_id and s.instance = ` + d + `.instance
				and s.provenance in ('observed', 'calculated') and ` + seriesStandsSQL("s", "n.ts") + ` and ` + live + `)`
	}
	propertyGiven := `exists (` + standingRowSQL(rules.OwnerComponent, "", liveRow) + `)`
	if _, err := tx.Exec(ctx, `delete from value_lost v using (select * from value_lost where component_id = any($1::uuid[]) and ended_through is null
			order by owner_id, type_id, instance for update) d
		where v.owner_id = d.owner_id and v.type_id = d.type_id and v.instance = d.instance
			and (d.metric_type_id is not null and `+metricGiven("d")+` or d.property_type_id is not null and `+propertyGiven+`)`,
		components, transportNames(), nativeKeys()); err != nil {
		return fmt.Errorf("storage: strike the values given again: %w", err)
	}
	if _, err := tx.Exec(ctx, `insert into value_lost (component_id, metric_type_id, property_type_id, instance, said_at)
		select g.owner_id, g.metric_type_id, null::uuid, g.instance, g.ts from (
			select s.owner_id, s.metric_type_id, s.instance, max(n.ts) as ts from metric_series s cross join lateral (`+metricNewestSQL("s.id", days)+`) n
			where s.owner_id = any($1::uuid[]) and s.owner_kind = '`+rules.OwnerComponent+`' and s.provenance = 'observed' and not `+live+`
				and not `+heldRowSQL("s", "(select k.name from metric_type k where k.id = s.metric_type_id)")+`
			group by 1, 2, 3) g
		where not `+metricGiven("g")+`
		union all
		select d.owner_id, null, d.property_type_id, d.instance, n.ts
		from (select distinct o.owner_id, o.property_type_id, o.instance from property_observed o
			where o.owner_id = any($1::uuid[]) and o.provenance = 'observed') d
		cross join lateral (select p.ts, p.source, p.upstream_component_id from property p where p.component_id = d.owner_id and p.property_type_id = d.property_type_id
			and p.instance = d.instance and p.provenance = 'observed' order by p.ts desc, p.id desc limit 1) n
		where not `+propertyGiven+`
			and not exists (select 1 from (select d.owner_id, d.instance, n.source, n.upstream_component_id) x
				where `+heldRowSQL("x", "(select k.name from property_type k where k.id = d.property_type_id)")+`)
		on conflict (owner_id, type_id, instance) do nothing`, components, transportNames(), nativeKeys()); err != nil {
		return fmt.Errorf("storage: note the values that are gone: %w", err)
	}
	return nil
}

// heldRowSQL is whether the value a row x gave is a table's row that is still
// held: missing from the latest read, or not read yet, and not ended, on an
// endpoint whose driver still reads it from that table. Such a value is missing,
// not gone. x names an alias with owner_id, instance, source and
// upstream_component_id, and key is the SQL for the value's key.
func heldRowSQL(x, key string) string {
	return `exists (select 1 from endpoint e join table_instance ti on ti.endpoint_id = e.id
			join driver dr on dr.id = e.driver_id
		where e.component = coalesce(` + x + `.upstream_component_id, ` + x + `.owner_id) and e.name = regexp_replace(` + x + `.source, '^.*/', '')
			and ti.instance = ` + x + `.instance and ti.ended_at is null
			and jsonb_path_exists(dr.spec, '$.polls[*] ? (@.name == $f && ` + pollReadsTable + `).emits[*] ? (@.name == $k)',
				jsonb_build_object('f', ti.function_name, 'k', ` + key + `)))`
}

// valuesRead is what a driver spec reads, as far as it decides which values are
// live (driverEmitsSQL): each emit by name, and for a poll that reads a table,
// which kind. Two specs with equal lists keep and give the same values. ok is
// false for a spec that does not read as one.
func valuesRead(spec []byte) (read []string, ok bool) {
	var s driver.Spec
	if len(spec) > 0 {
		if err := json.Unmarshal(spec, &s); err != nil {
			return nil, false
		}
	}
	for _, poll := range s.Polls {
		table := ""
		switch {
		case poll.ReadsIdentifiedTable():
			table = poll.Name + " identified"
		case poll.ReadsTable():
			table = poll.Name + " table"
		}
		for _, e := range poll.Emits {
			read = append(read, e.Name+"|"+table)
		}
	}
	for _, l := range s.Listeners {
		for _, e := range l.Emits {
			read = append(read, e.Name+"|")
		}
	}
	slices.Sort(read)
	return slices.Compact(read), true
}

// noteDriverValues has the rules look again at what a driver's endpoints give
// values to, when a spec write changes which values it reads. A value it reads
// again is looked at too: it is live once more.
func (p *PG) noteDriverValues(ctx context.Context, tx pgx.Tx, driverID, name string, before, after []byte) error {
	had, wasRead := valuesRead(before)
	has, isRead := valuesRead(after)
	if wasRead && isRead && slices.Equal(had, has) {
		return nil
	}
	return p.noteEndpointValues(ctx, tx, `e.driver_id = $1::uuid`, driverID,
		clearCause{ClearReasonDriverChanged, "driver " + name + " no longer reads it"})
}
