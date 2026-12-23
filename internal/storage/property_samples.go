package storage

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/hyperscaleav/omniglass/internal/collection/probekeys"
	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/tail"
	"github.com/hyperscaleav/omniglass/internal/writerclass"

	"github.com/jackc/pgx/v5"
)

// PropertySampleWrite is one observed property verdict to persist. OwnerKind
// picks the arc; OwnerID is the fleet address (component/system/location/outpost
// name); Instance discriminates many verdicts of one key on one owner (the
// interface name for interface-reachable). Value is the categorical text
// (up/down), the mirror of MetricSampleWrite but with a value domain, not a
// number; the column stores it as its jsonb encoding.
type PropertySampleWrite struct {
	OwnerKind string
	OwnerID   string
	// Namespace and BareInEffect are read as MetricSampleWrite's.
	Namespace    string
	BareInEffect bool
	Key          string
	Instance     string
	Value        string
	Source       string
	TS           time.Time
}

// PropertySample is a stored observed/derived property row (read side). Value
// is the text scalar the jsonb column carries for this lane's categorical
// verdicts.
type PropertySample struct {
	TS         time.Time
	OwnerKind  string
	Key        string
	Instance   string
	Value      string
	Provenance string
	Source     string
	// ObservedAt is when the row's series last observed its value (#3091),
	// changed or not; nil when no batch has stamped it (a declared, intended
	// or calculated row, or one written before the stamp began). The latest
	// property read fills it; a series read leaves it nil.
	ObservedAt *time.Time
}

// InsertPropertySamples writes observed property rows in one transaction, for
// w: an outpost's lane (OutpostWriter) or the push lane (PushWriter). Each row sets
// exactly its owner arc column (the CHECK enforces the rest) and provenance
// observed. Callers apply reject-not-project (collection.Catalog) and the
// transition-only guard before calling; this is the durable write, and it
// refuses the whole batch, writing nothing, when a key's writer class does not
// admit w (ADR-0161).
func (p *PG) InsertPropertySamples(ctx context.Context, w KeyWriter, evs []PropertySampleWrite) error {
	if len(evs) == 0 {
		return nil
	}
	return p.sampleWrite(ctx, "insert property samples", func(ctx context.Context, tx pgx.Tx) error { return p.writePropertySamples(ctx, tx, w, evs, false) })
}

// propertySet is one writer's property samples in a multi-set write
// (metricSet).
type propertySet struct {
	w   KeyWriter
	evs []PropertySampleWrite
}

// writePropertySamples is the property lane's sample-write path for one
// writer, in the caller's transaction (writePropertySets).
func (p *PG) writePropertySamples(ctx context.Context, tx pgx.Tx, w KeyWriter, evs []PropertySampleWrite, transitionOnly bool) error {
	_, err := p.writePropertySets(ctx, tx, []propertySet{{w: w, evs: evs}}, transitionOnly)
	return err
}

// propertyOwnerKinds is the order a property batch lands its owner kinds in,
// one statement each (writePropertySets).
var propertyOwnerKinds = []string{"component", "system", "location", "outpost"}

// writePropertySets is the property lane's sample-write path, in the
// caller's transaction: the ingest's observed batch or a calc rule's
// calculated output (a calc rule's writer), as writeMetricSets is for
// metrics, each set held to its keys' writer class under its own writer
// first and every set sharing one row identity. An observation may also
// settle a pending command.
//
// transitionOnly is the ingest's transition guard (#455, ADR-0311), held in
// the insert itself: a row whose value equals its series' latest is not
// written, a series being (owner, type, instance, provenance, source): the
// observer is part of it (ADR-2877), so two endpoints observing one row each
// compare against their own latest and never write each other's value as a
// flip, and a row not written settles nothing and is judged by no rule.
// The comparison is a conditional insert, and each series it touches is
// locked first (lockPropertySeries), so the latest it compares against is
// the committed one: two batches carrying one unchanged value, landed at
// once, write it once, however the consumer dispatches.
//
// A series the batch carries once lands with every other such series of its
// owner kind in one statement (#1582), so a tick of many task groups costs
// the statements of one; a series it carries more than once lands one row at
// a time, in order, so each row's guard reads the row before it.
func (p *PG) writePropertySets(ctx context.Context, tx pgx.Tx, sets []propertySet, transitionOnly bool) (coalesced int, err error) {
	ctx, finishDue := p.collectDue(ctx, tx)
	defer func() {
		if err == nil {
			err = finishDue()
		}
	}()
	w, err := sharedWriter(writeProperty, sets, func(s propertySet) KeyWriter { return s.w })
	if err != nil {
		return 0, err
	}
	var evs []PropertySampleWrite
	var arcs []string
	marks := newCalcMarks()
	for _, set := range sets {
		setEvs := cleanPropertyWrites(set.evs)
		rows := make([]keyedWrite, len(setEvs))
		for i, ev := range setEvs {
			if _, err := ownerColumn(ev.OwnerKind); err != nil {
				return 0, fmt.Errorf("storage: property sample %s/%s: %w", ev.OwnerID, ev.Key, err)
			}
			// The arc stores the owner's primary key. Resolving here, once per
			// row (mirrors InsertMetricSamples/InsertEvents/InsertLogLines),
			// rather than through the shared ownerArcExprN's inline subquery,
			// means an unknown owner is this same named error instead of a NULL
			// that trips the arc CHECK opaquely, AND a component/system/location
			// owner whose name now collides with another row (#627) fails
			// cleanly here rather than raising SQLSTATE 21000 on ingest, the
			// collection hot path.
			arc, err := p.ownerArcValue(ctx, tx, ev.OwnerKind, ev.OwnerID)
			if err != nil {
				return 0, fmt.Errorf("storage: property sample %s/%s: %w", ev.OwnerID, ev.Key, err)
			}
			arcs = append(arcs, arc)
			rows[i] = keyedWrite{namespace: ev.Namespace, key: ev.Key, instance: ev.Instance, ownerKind: ev.OwnerKind, owner: arc}
			if ev.judgedBare() {
				marks.add(ev.OwnerKind, arc, rules.LaneProperty, ev.Key)
			}
		}
		// Every row is held to its key's writer class, and to the owner it will
		// land on, before anything lands.
		if err := admitWrites(ctx, tx, writeProperty, set.w, rows); err != nil {
			return 0, err
		}
		evs = append(evs, setEvs...)
	}
	if len(evs) == 0 {
		return 0, nil
	}
	if transitionOnly {
		if err := lockPropertySeries(ctx, tx, evs, arcs); err != nil {
			return 0, err
		}
	}
	// Settlement only cares about properties a command type targets; learn
	// which once per batch, and read the transaction's clock once.
	now, err := dbNow(ctx, tx)
	if err != nil {
		return 0, err
	}
	targeted, err := commandTargetedProperties(ctx, tx)
	if err != nil {
		return 0, err
	}
	// The event rules reading this batch's keys judge each sample as it lands
	// (#919), in this transaction.
	eval, err := p.ingestRuleEvaluator(ctx, tx, sampleKeys(bareWrites(evs), func(e PropertySampleWrite) string { return e.Key }))
	if err != nil {
		return 0, err
	}
	// Marked before any sample lands (writeMetricSets says why).
	if err := p.markCalcPending(ctx, tx, marks, w.rule()); err != nil {
		return 0, err
	}
	provenance, sourceRule, sourceVersion, sourceRuleID := w.provenanceArgs()
	clock := sampleClock{q: tx, now: now}
	stamps := make([]time.Time, len(evs))
	for i, ev := range evs {
		ts := ev.TS
		if ts.IsZero() {
			ts = time.Now().UTC()
		}
		if stamps[i], err = clock.cap(ctx, ev.Key, ts); err != nil {
			return 0, err
		}
	}
	// An outpost's readings take their match values before anything lands
	// (lockMatchValues).
	var polled polledReadings
	if w.Kind == writerclass.Outpost {
		polled = polledReadingsOf(evs, arcs, stamps)
		if err := lockMatchValues(ctx, tx, polled); err != nil {
			return 0, err
		}
	}
	carried := make(map[string]int, len(evs))
	for i, ev := range evs {
		carried[propertySeriesLockKey(ev.OwnerKind, arcs[i], ev.Key, ev.Instance, ev.Source)]++
	}
	// insert lands the rows at idx, all of one owner kind and each of its own
	// series, in one statement, and marks each row it wrote in landed. The
	// transition guard is the insert's own condition: the series' latest row
	// (ts, then id, the latest-value read's order) holding the row's value
	// means it is not written, the series keyed on its source and managing component as
	// the metric lane's series rows are. An unknown type name fails the insert on
	// property_type_id's NOT NULL, as one row's did.
	landed := make([]bool, len(evs))
	// landedID is each landed row's id, which the system rules' reconcile
	// knows the landing noted (#3535).
	landedID := make([]int64, len(evs))
	insert := func(kind string, idx []int) error {
		if len(idx) == 0 {
			return nil
		}
		col, _ := ownerColumn(kind)
		guard := ""
		if transitionOnly {
			// An observed guard names its provenance as a literal, so the
			// observed series index (property_source_series_idx, partial on
			// it) answers the probe under a generic plan as well.
			prov := "$8"
			if provenance == "observed" {
				prov = "'observed'"
			}
			guard = fmt.Sprintf(`
			where not exists (
				select 1 from (
					select value from property
					where owner_kind = $7 and %s = u.owner
					  and property_type_id = u.type_id
					  and instance = u.instance and provenance = %s
					  and %s
					order by ts desc, id desc
					limit 1) latest
				where latest.value = to_jsonb(u.value))`, col, prov, sameObserverSQL(w.managedBy() != nil))
		}
		sql := fmt.Sprintf(`with u as (
				select u.ts, u.owner::uuid as owner, pt.id as type_id, u.instance, u.value, u.source, u.ord
				from unnest($1::timestamptz[], $2::text[], $3::text[], $4::text[], $5::text[], $6::text[], $13::text[])
					with ordinality as u(ts, owner, key, instance, value, source, ns, ord)
				left join property_type_in_effect() it on it.name = u.key and u.ns = ''
				left join property_type qt on qt.namespace = u.ns and qt.name = u.key and u.ns <> ''
				cross join lateral (select coalesce(it.id, qt.id) as id) pt
			),
			ins as (
				insert into property (ts, owner_kind, %[1]s, property_type_id, instance, value, provenance, source, source_rule, source_rule_version, source_rule_id, upstream_component_id)
				select u.ts, $7::text, u.owner, u.type_id, u.instance, to_jsonb(u.value),
					$8::text, u.source, $9::text, $10::bigint, $11::uuid, $12::uuid
				from u%[2]s
				order by u.ord
				returning id, %[1]s as owner, property_type_id, instance, source)
			select u.ord, ins.id from ins join u on u.owner = ins.owner and u.type_id = ins.property_type_id and u.instance = ins.instance and u.source = ins.source`, col, guard)
		ts := make([]time.Time, len(idx))
		owners := make([]string, len(idx))
		keys := make([]string, len(idx))
		instances := make([]string, len(idx))
		values := make([]string, len(idx))
		sources := make([]string, len(idx))
		namespaces := make([]string, len(idx))
		for j, i := range idx {
			ts[j], owners[j], keys[j] = stamps[i], arcs[i], evs[i].Key
			instances[j], values[j], sources[j], namespaces[j] = evs[i].Instance, evs[i].Value, evs[i].Source, evs[i].Namespace
		}
		rows, err := tx.Query(ctx, sql, ts, owners, keys, instances, values, sources, kind, provenance, sourceRule, sourceVersion, sourceRuleID, w.managedBy(), namespaces)
		if err == nil {
			for rows.Next() {
				var ord, id int64
				if err = rows.Scan(&ord, &id); err != nil {
					break
				}
				landed[idx[ord-1]] = true
				landedID[idx[ord-1]] = id
			}
			rows.Close()
			if err == nil {
				err = rows.Err()
			}
		}
		if err != nil {
			named := make([]string, 0, len(idx))
			for _, i := range idx {
				named = append(named, evs[i].OwnerID+"/"+evs[i].Key)
			}
			return fmt.Errorf("storage: insert property samples %s: %w", strings.Join(named, ", "), err)
		}
		return nil
	}
	for _, kind := range propertyOwnerKinds {
		var once []int
		for i, ev := range evs {
			if ev.OwnerKind == kind && carried[propertySeriesLockKey(ev.OwnerKind, arcs[i], ev.Key, ev.Instance, ev.Source)] == 1 {
				once = append(once, i)
			}
		}
		if err := insert(kind, once); err != nil {
			return 0, err
		}
	}
	// An observation may be what a pending command was waiting on: the owners
	// with an issued command, read once for the batch, are the only ones worth
	// settling on.
	settles := map[int]bool{}
	{
		var kinds, owners []string
		var at []int
		for i, ev := range evs {
			if targeted[ev.Key] && ev.judgedBare() {
				kinds, owners, at = append(kinds, ev.OwnerKind), append(owners, arcs[i]), append(at, i)
			}
		}
		if len(at) > 0 {
			rows, err := tx.Query(ctx, `select distinct t.ord from unnest($1::text[], $2::text[]) with ordinality as t(kind, arc, ord)
				where exists (select 1 from command c where c.status = 'issued' and c.owner_kind = t.kind
					and coalesce(c.component_id, c.system_id, c.location_id, c.outpost_id) = t.arc::uuid)`, kinds, owners)
			if err != nil {
				return 0, fmt.Errorf("storage: owners awaiting a command: %w", err)
			}
			for rows.Next() {
				var ord int64
				if err := rows.Scan(&ord); err != nil {
					rows.Close()
					return 0, err
				}
				settles[at[ord-1]] = true
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return 0, fmt.Errorf("storage: owners awaiting a command: %w", err)
			}
		}
	}
	var sampledComps, sampledKeys []string
	var sampledIDs []int64
	var ownSystems, ownKeys []string
	var reachComps, reachNames []string
	for i, ev := range evs {
		if carried[propertySeriesLockKey(ev.OwnerKind, arcs[i], ev.Key, ev.Instance, ev.Source)] > 1 {
			if err := insert(ev.OwnerKind, []int{i}); err != nil {
				return 0, err
			}
		}
		if !landed[i] {
			coalesced++
			continue // an unchanged value: the series is transition-only
		}
		if ev.OwnerKind == "component" && ev.judgedBare() {
			sampledComps, sampledKeys = append(sampledComps, arcs[i]), append(sampledKeys, ev.Key)
			sampledIDs = append(sampledIDs, landedID[i])
		}
		// A calc rule's output is marked by the rule that wrote it
		// (writeCalcOutput, writeCalcOutputs); marking it here too would
		// write a second due row for one value (ADR-3650).
		if ev.OwnerKind == "system" && ev.judgedBare() && w.calc == nil {
			ownSystems, ownKeys = append(ownSystems, arcs[i]), append(ownKeys, ev.Key)
		}
		if ev.OwnerKind == "component" && ev.Key == probekeys.EndpointReachable && ev.judgedBare() {
			reachComps, reachNames = append(reachComps, arcs[i]), append(reachNames, ev.Instance)
		}
		if settles[i] {
			if err := p.settleOnObservation(ctx, tx, ev.OwnerKind, arcs[i], ev.Key, ev.Instance, now); err != nil {
				return 0, err
			}
		}
		// A qualified row is one no rule and no command type addresses: each
		// reads the key by its bare name, which reaches another row (#1433).
		if ev.judgedBare() {
			noteDue(ctx, rules.LaneProperty, ev.OwnerKind, arcs[i], ev.Key, ev.Instance, ev.Source, stamps[i], ev.Value)
			if err := eval.observe(ctx, tx, rules.LaneProperty, ev.OwnerKind, arcs[i], ev.Key, ev.Instance, ev.Source, managedByID(w), stamps[i], ev.Value); err != nil {
				return 0, err
			}
		}
		landedRows(ctx, tail.Row{Lane: tail.LaneProperty, OwnerKind: ev.OwnerKind, OwnerID: arcs[i], Key: ev.Key, Instance: ev.Instance, TS: stamps[i], Text: ev.Value})
	}
	// A reach verdict that moved is a change to the outpost collecting the
	// endpoint (#3579); an unchanged one was not written, so steady ingest
	// notes nothing.
	if err := p.noteReachOutposts(ctx, tx, reachComps, reachNames); err != nil {
		return 0, err
	}
	// A member's changed value of a key a standard rule reads marks its
	// system due (#3207); an unchanged one moves no rule.
	if err := p.noteSystemSampledDue(ctx, tx, ownSystems, ownKeys); err != nil {
		return 0, err
	}
	if err := p.noteSampledDue(ctx, tx, sampledComps, sampledKeys, sampledIDs); err != nil {
		return 0, err
	}
	// Every series the batch observed, its value changed or not, is stamped
	// observed (#3091), under the locks the guard took above: the guard keeps
	// an unchanged value out of the series, so the stamp is what says it was
	// seen. A calc rule's write is no observation and lands every row.
	// The outpost lane's readings mark their match values polled in the same
	// statement, landed or not: an unchanged one the guard dropped is still
	// the component reading it now.
	if transitionOnly {
		managedBy, _ := w.managedBy().(string)
		if err := stampObserved(ctx, tx, observedSeriesOf(evs, arcs, stamps, managedBy), provenance, polled); err != nil {
			return 0, err
		}
	} else if err := markPolled(ctx, tx, polled); err != nil {
		return 0, err
	}
	return coalesced, eval.stampJudged(ctx, tx)
}

// polledReadings is what a batch from a component's own outpost read on the
// component itself (the empty instance): each reading's owner, key, namespace,
// value and time. Its match values are the component's own word (#3889,
// ADR-3889.2).
type polledReadings struct {
	owners, keys, namespaces, values []string
	ats                              []time.Time
}

// args is the readings as markPolledCTEs takes them, never null.
func (r polledReadings) args() []any {
	if r.owners == nil {
		none := []string{}
		return []any{none, none, none, none, []time.Time{}}
	}
	return []any{r.owners, r.keys, r.namespaces, r.values, r.ats}
}

// polledReadingsOf picks a batch's readings on its components themselves,
// landed or not. Pure.
func polledReadingsOf(evs []PropertySampleWrite, arcs []string, stamps []time.Time) polledReadings {
	var out polledReadings
	for i, ev := range evs {
		if ev.OwnerKind == "component" && ev.Instance == "" {
			out.owners, out.keys = append(out.owners, arcs[i]), append(out.keys, ev.Key)
			out.namespaces, out.values = append(out.namespaces, ev.Namespace), append(out.values, ev.Value)
			out.ats = append(out.ats, stamps[i])
		}
	}
	return out
}

// markPolledCTEs is the WITH parts that make each match value what an outpost
// read last, and mark it polled. A value that is not polled was pushed, or is
// from before the mark: a reading takes its place, even one that says what the
// outpost's last one did and so lands no row, unless it is older than that
// value and says another. Each takes who sets up the component's endpoints now
// (polled_through, #3889), since the reading is their word. A value already
// polled is left to match_value_keep, unless the reading says it again through
// endpoints someone else set up, so a steady reading writes nothing. Its
// placeholders start at the one named.
func markPolledCTEs(first int) string {
	return readNowCTE(first) + `, unpolled as materialized (
			-- Each found by its key. lockMatchValues took them already.
			select v.owner_id, v.key_id, r.value, case when v.polled then v.seen_ts else least(greatest(r.at, v.seen_ts), now()) end as seen_ts, st.by
			from read_now r cross join lateral (select v.owner_id, v.key_id, v.value, v.seen_ts, v.polled, v.polled_through from match_value v
				where v.owner_id = r.owner_id and v.key_id = r.key_id and not v.declared for update) v
			cross join lateral (select array_agg(distinct e.set_by order by e.set_by) as by from endpoint e
				where e.component = v.owner_id and e.set_by is not null) st
			where (not v.polled and (r.at >= v.seen_ts or r.value is not distinct from v.value))
			   or (v.polled and r.value is not distinct from v.value and v.polled_through is distinct from st.by)
		), marked as (
			update match_value v set value = u.value, seen_ts = u.seen_ts, polled = true, polled_through = u.by
			from unpolled u where v.owner_id = u.owner_id and v.key_id = u.key_id and not v.declared
		)`
}

// readNowCTE is the WITH part read_now: the latest of the readings for each
// match value they say, by its owner and key. Its placeholders start at the
// one named.
func readNowCTE(first int) string {
	return fmt.Sprintf(`read_now as materialized (
			select distinct on (u.owner, k.id) u.owner::uuid as owner_id, k.id as key_id, u.at,
				case when char_length(u.value) between 1 and %d then u.value end as value
			from unnest($%d::text[], $%d::text[], $%d::text[], $%d::text[], $%d::timestamptz[]) with ordinality as u(owner, key, ns, value, at, ord)
			left join property_type_in_effect() it on it.name = u.key and u.ns = ''
			left join property_type qt on qt.namespace = u.ns and qt.name = u.key and u.ns <> ''
			join match_key k on k.id = coalesce(it.id, qt.id)
			order by u.owner, k.id, u.at desc, u.ord desc
		)`, recordFieldMax, first, first+1, first+2, first+3, first+4)
}

// lockMatchValues takes the match values an outpost's readings say, in one
// statement sorted by owner and key, before the batch lands anything. A push
// takes them in that order too (match_value_keep), so the two never hold each
// other's rows: without it, a reading that lands takes its row in the insert,
// and one that does not lands takes its row later, in markPolled. It takes
// every one the readings name, a steady one too, since markPolled reads each
// to see whether who set up its endpoints changed: a steady tick writes no
// match value, but holds a row lock on each one it reads until the batch
// commits, so a person's write of one waits for the batch.
func lockMatchValues(ctx context.Context, tx pgx.Tx, r polledReadings) error {
	if len(r.owners) == 0 {
		return nil
	}
	if _, err := tx.Exec(ctx, `with `+readNowCTE(1)+`
		select 1 from match_value v where (v.owner_id, v.key_id) in (select owner_id, key_id from read_now) and not v.declared
		order by v.owner_id, v.key_id for update`, r.args()...); err != nil {
		return fmt.Errorf("storage: take the match values an outpost read: %w", err)
	}
	return nil
}

// markPolled marks the readings' match values polled on its own, for a write
// that stamps nothing observed.
func markPolled(ctx context.Context, tx pgx.Tx, r polledReadings) error {
	if len(r.owners) == 0 {
		return nil
	}
	if _, err := tx.Exec(ctx, `with `+markPolledCTEs(1)+` select 1`, r.args()...); err != nil {
		return fmt.Errorf("storage: mark polled match values: %w", err)
	}
	return nil
}

// sameObserverSQL is the transition guard's test that a stored row (its
// source and upstream_component_id unqualified) has the observer of the row
// being written (u.source, the batch's managing component $12). With a
// managing component set, the same one and the same endpoint of it: its
// source's name prefix is whatever that component was called when the row was
// written, so only what follows the last slash is compared (sourceKeySQL).
// With none, the same source, on a row that names no upstream component. It
// states the component as an equality, never "is not distinct from", so an
// index on upstream_component_id answers it as a condition.
func sameObserverSQL(managed bool) string {
	if managed {
		return `upstream_component_id = $12::uuid and regexp_replace(source, '^.*/', '') = regexp_replace(u.source, '^.*/', '')`
	}
	return `upstream_component_id is null and source = u.source`
}

// lockPropertySeries takes the transition lock of every property series the
// batch writes, for the rest of the caller's transaction, in sorted order (so
// two batches over overlapping series never deadlock on each other), after
// the batch's rule rows and marks (LandBatch takes them first) and before any
// series or health lock its judging takes, in one statement however many
// series. It is what makes the guard's compare-then-insert atomic per series
// (lockAdvisory): a second batch writing the series waits here, and its
// conditional insert then reads the first one's committed row rather than a
// snapshot that predates it. Only the ingest's guarded write takes it, and a
// landing batch that already holds every one of the locks (lockGroups) takes
// none again (#1928).
func lockPropertySeries(ctx context.Context, tx pgx.Tx, evs []PropertySampleWrite, arcs []string) error {
	keys := propertySeriesLockKeys(evs, arcs)
	if len(keys) == 0 {
		return nil
	}
	if b, ok := tx.(*batchTx); ok && b.heldSeries(keys) {
		return nil
	}
	if _, err := tx.Exec(ctx, `select pg_advisory_xact_lock(hashtextextended(t.k, 0))
		from unnest($1::text[]) with ordinality as t(k, ord) order by t.ord`, keys); err != nil {
		return fmt.Errorf("storage: lock property series: %w", err)
	}
	return nil
}

// propertySeriesLockKeys is the distinct series lock keys of evs, whose owner
// primary keys are arcs, sorted.
func propertySeriesLockKeys(evs []PropertySampleWrite, arcs []string) []string {
	keys := make([]string, 0, len(evs))
	seen := make(map[string]bool, len(evs))
	for i, ev := range evs {
		k := propertySeriesLockKey(ev.OwnerKind, arcs[i], ev.Key, ev.Instance, ev.Source)
		if !seen[k] {
			seen[k] = true
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	return keys
}

// propertySeriesLockKey is the string one property series' transition lock
// hashes: `property/<kind>/<owner id>/<type>/<instance>/<source>`. The owner
// is its id, never its name, so two owners sharing a name never share a lock
// (#627), and the source is the series' observer (ADR-2877), so two observers
// of one row take two locks as they are two series. An instance or a source
// holding a slash (a fanned row's `<component>/<endpoint>`) can make two series
// share a key, which only serializes them.
func propertySeriesLockKey(ownerKind, ownerID, key, instance, source string) string {
	return "property/" + ownerKind + "/" + ownerID + "/" + key + "/" + instance + "/" + source
}

// LatestProperty returns the most recent observed property row for a component
// series (key + instance), or nil if none: the newest across the instance's
// live observers (ADR-2877, the display reduction), so a retired observer's
// last reading never stands in for a live one's. It backs the reachability panel and
// session pill, and tests. Observed only (ADR-0161): the panel reads each
// value as the outpost's own observation, so a declared, intended or calculated
// row beside it never stands in for the outpost's. (The ingest's transition guard
// is the insert's own condition, writePropertySamples, and reads no row here.)
//
// ts orders it, because an observed series carries the OBSERVATION time and a
// late arrival must not displace a newer reading. id breaks the tie: a poll cycle
// stamping several rows in the same instant would otherwise resolve to an
// arbitrary one, a row that is not the current value (the guard's own order).
// componentRef is resolved once (name or uuid, ADR-0062). An unknown
// component folds into the same nil-no-error "nothing yet" result the old
// inline subquery gave: a panel asking about a component with no readings
// shows none rather than an error. ErrAmbiguousName, which could not have
// occurred before scoped uniqueness exists (#627), is not folded in.
func (p *PG) LatestProperty(ctx context.Context, componentRef, key, instance string) (*PropertySample, error) {
	c, err := scopedByName(ctx, p.pool, componentConfig, componentRef)
	if errors.Is(err, ErrComponentNotFound) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	var dp PropertySample
	err = p.pool.QueryRow(ctx, `
		select ts, owner_kind,
			(select p.name from property_type p where p.id = property.property_type_id), instance, value #>> '{}', provenance, `+sourceRendered("property")+`,
			`+observedStampSQL("property", "$1::uuid")+`
		from property
		where component_id = $1::uuid
		  and property_type_id = (select id from property_type_in_effect() property_type where name = $2) and instance = $3
		  and provenance = 'observed' and `+liveObserverOfSQL("property", "$1::uuid", "$2", "$4", "$5")+`
		order by ts desc, id desc
		limit 1`, c.ID, key, instance, transportNames(), nativeKeys()).Scan(&dp.TS, &dp.OwnerKind, &dp.Key, &dp.Instance, &dp.Value, &dp.Provenance, &dp.Source, &dp.ObservedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	} else if err != nil {
		return nil, fmt.Errorf("storage: latest property %s/%s[%s]: %w", componentRef, key, instance, err)
	}
	dp.ObservedAt = observedSince(dp.ObservedAt, dp.TS)
	return &dp, nil
}

// PropertyTransitions returns a component series' observed property rows
// inside window, ordered oldest-first, from the instance's live observers
// only (ADR-2877; each row carries its source, so two live observers'
// transitions can be told apart): the ordered flip sequence the
// availability strip reads (each row is one transition, since the write path is
// transition-only), the outpost's observations alone (ADR-0161). The
// window is counted back from the DATABASE's clock (tsSince, #719); a zero
// window returns the whole series.
// componentRef is resolved once, and an unknown component folds into a
// nil-no-error empty result (see LatestProperty's comment: this backs the
// same ingest path in spirit, and the old inline subquery's silent no-match
// is worth preserving exactly here too).
func (p *PG) PropertyTransitions(ctx context.Context, componentRef, key, instance string, window time.Duration) ([]PropertySample, error) {
	c, err := scopedByName(ctx, p.pool, componentConfig, componentRef)
	if errors.Is(err, ErrComponentNotFound) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	bound, args := tsSince("ts", window, c.ID, key, instance, transportNames(), nativeKeys())
	rows, err := p.pool.Query(ctx, fmt.Sprintf(`
		select ts, owner_kind,
			(select p.name from property_type p where p.id = property.property_type_id), instance, value #>> '{}', provenance, `+sourceRendered("property")+`
		from property
		where component_id = $1::uuid
		  and property_type_id = (select id from property_type_in_effect() property_type where name = $2) and instance = $3
		  and provenance = 'observed' and `+liveObserverOfSQL("property", "$1::uuid", "$2", "$4", "$5")+` and %s
		order by ts asc`, bound), args...)
	if err != nil {
		return nil, fmt.Errorf("storage: property transitions %s/%s[%s]: %w", componentRef, key, instance, err)
	}
	defer rows.Close()
	var out []PropertySample
	for rows.Next() {
		var dp PropertySample
		if err := rows.Scan(&dp.TS, &dp.OwnerKind, &dp.Key, &dp.Instance, &dp.Value, &dp.Provenance, &dp.Source); err != nil {
			return nil, fmt.Errorf("storage: scan property transition %s/%s[%s]: %w", componentRef, key, instance, err)
		}
		out = append(out, dp)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: iterate property transitions %s/%s[%s]: %w", componentRef, key, instance, err)
	}
	return out, nil
}

// liveObserverOfSQL is whether a property row (table, unqualified) of a
// component (arc an SQL expression) is a live observer's, its key a name
// expression, the transports and native keys parameters: observerLiveSQL,
// but a probe key's observer is the endpoint its instance names (ADR-2877
// point 1), which the caller reading that instance already holds, so its
// source is not judged.
func liveObserverOfSQL(table, arc, key, transports, native string) string {
	return "(" + key + " = any(" + native + "::text[]) or " +
		observerLiveSQL(table+".instance", table+".source", table+".upstream_component_id", "'component'", arc, transports, key, native) + ")"
}

// ListPropertySeries returns one property series' change history newest
// first: the samples behind the effective value (#794). Mirrors
// ListMetricSeries over the property lane.
func (p *PG) ListPropertySeries(ctx context.Context, ownerKind, ownerRef, key string, window time.Duration, limit int) ([]PropertySample, error) {
	col, err := ownerColumn(ownerKind)
	if err != nil {
		return nil, err
	}
	arc, err := p.ownerArcValue(ctx, p.pool, ownerKind, ownerRef)
	if err != nil {
		return nil, err
	}
	bound, args := tsSince("ts", window, arc, key, limit)
	rows, err := p.pool.Query(ctx, fmt.Sprintf(`
		select ts, owner_kind,
			(select pt.name from property_type pt where pt.id = property.property_type_id), instance, value #>> '{}', provenance, `+sourceRendered("property")+`
		from property
		where %s = $1::uuid
		  and property_type_id = (select id from property_type_in_effect() property_type where name = $2)
		  and %s
		order by ts desc
		limit $3`, col, bound), args...)
	if err != nil {
		return nil, fmt.Errorf("storage: list property series %s/%s: %w", ownerRef, key, err)
	}
	defer rows.Close()
	var out []PropertySample
	for rows.Next() {
		var dp PropertySample
		if err := rows.Scan(&dp.TS, &dp.OwnerKind, &dp.Key, &dp.Instance, &dp.Value, &dp.Provenance, &dp.Source); err != nil {
			return nil, fmt.Errorf("storage: scan property series: %w", err)
		}
		out = append(out, dp)
	}
	return out, rows.Err()
}

// judgedBare is MetricSampleWrite.judgedBare on the property lane.
func (w PropertySampleWrite) judgedBare() bool { return w.Namespace == "" || w.BareInEffect }

// noteReachOutposts notes, as changed, the outpost collecting each endpoint
// whose reach verdict just moved: the endpoint is the verdict's instance on
// its component (#3579). An endpoint the server collects names no outpost.
func (p *PG) noteReachOutposts(ctx context.Context, tx pgx.Tx, comps, names []string) error {
	if len(comps) == 0 {
		return nil
	}
	const moved = `select e2.id from endpoint e2
		join unnest($1::uuid[], $2::text[]) u(component, name) on e2.component = u.component and e2.name = u.name`
	ids, err := queryIDs(ctx, tx, `select distinct pl.outpost_id::text from endpoint e `+placementForSQL("e", "pl", moved)+`
		where pl.outpost_id is not null`, comps, names)
	if err != nil {
		return fmt.Errorf("storage: outposts of moved verdicts: %w", err)
	}
	for _, id := range ids {
		p.noteChange(tx, "outpost", id)
	}
	return nil
}
