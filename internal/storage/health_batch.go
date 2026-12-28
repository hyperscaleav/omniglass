package storage

import (
	"context"
	"fmt"
	"time"

	"github.com/hyperscaleav/omniglass/internal/health"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

// Recomputing the health of many components or systems at once (#3447): a
// recompute names its owners of one kind together, so their health locks are
// taken in one statement (in id order, the lock order recomputeChain
// documents), what their verdicts read is read once for all of them, and
// their transitions are recorded in one statement. One owner is a batch of
// one: there is no second path to drift from this one.

// healthFleetLock is the one lock over every owner's health (#3697). A
// recompute shares it, in the same statement as its owners' own locks and
// before them, and a write over more owners than maxHealthLocks holds it alone
// and takes no owner's: Postgres keeps every lock in one table of a fixed
// size, about 6,400 at the settings it ships with, so a lock for each owner of
// a large fleet fails each time it is tried.
const healthFleetLock = healthKey + "/fleet"

// maxHealthLocks is the most owners a recompute locks one by one. An
// evaluation batch (defaultBatchSize) stays well under it.
const maxHealthLocks = 1000

// healthFleetHeldKey carries on a ctx that its transaction holds
// healthFleetLock alone, so no owner's lock is taken.
type healthFleetHeldKey struct{}

func healthFleetHeld(ctx context.Context) bool { return ctx.Value(healthFleetHeldKey{}) != nil }

// lockHealthFleet takes every owner's health lock at once, for the rest of the
// transaction, and returns the ctx its recompute runs on. It waits for every
// recompute in progress, and every later one waits for it.
func lockHealthFleet(ctx context.Context, q txQuerier) (context.Context, error) {
	if healthFleetHeld(ctx) {
		return ctx, nil
	}
	if err := lockAdvisory(ctx, q, healthFleetLock); err != nil {
		return ctx, err
	}
	return context.WithValue(ctx, healthFleetHeldKey{}, true), nil
}

// lockHealthOwners takes the health locks of ids, of one kind, in the order
// given (the caller's id order), in one statement.
func lockHealthOwners(ctx context.Context, q txQuerier, ownerKind string, ids []string) error {
	if len(ids) == 0 || healthFleetHeld(ctx) {
		return nil
	}
	keys := make([]string, len(ids))
	for i, id := range ids {
		keys[i] = healthLockKey(ownerKind, id)
	}
	if _, err := q.Exec(ctx, `select pg_advisory_xact_lock_shared(hashtextextended($2, 0)), pg_advisory_xact_lock(hashtextextended(k, 0))
		from unnest($1::text[]) as k`, keys, healthFleetLock); err != nil {
		return fmt.Errorf("storage: lock health of %d %ss: %w", len(ids), ownerKind, err)
	}
	return nil
}

// lockHealthComponents takes the health locks of the components ids, as
// lockHealthOwners does, unless the recompute would move more than
// maxHealthLocks owners: the systems the components are members of, and the
// others it names. Then it takes healthFleetLock alone and no owner's, and the
// ctx it returns says so. The systems are counted before any lock is taken,
// because a write that shares the fleet's lock and then asks for it alone
// deadlocks with one that shares it and waits for a lock the first holds. It is
// one statement, so the count costs no round trip.
func lockHealthComponents(ctx context.Context, q txQuerier, ids []string, others int) (context.Context, error) {
	if len(ids) == 0 || healthFleetHeld(ctx) {
		return ctx, nil
	}
	keys := make([]string, len(ids))
	for i, id := range ids {
		keys[i] = healthLockKey("component", id)
	}
	var alone bool
	var locked int
	if err := q.QueryRow(ctx, `
		with n as materialized (
			select count(*) + $4::int + cardinality($1::uuid[]) > $5::int as alone
			from (select distinct downstream_system_id from membership_relationship where upstream_component_id = any($1::uuid[]) limit $5::int + 1) m),
		fleet as materialized (
			select n.alone, case when n.alone then pg_advisory_xact_lock(hashtextextended($3, 0))::text
				else pg_advisory_xact_lock_shared(hashtextextended($3, 0))::text end as taken from n),
		owners as materialized (
			select fleet.alone, case when not fleet.alone then pg_advisory_xact_lock(hashtextextended(k, 0))::text end as own
			from fleet cross join unnest($2::text[]) as k)
		select bool_or(alone), count(own) from owners`,
		ids, keys, healthFleetLock, others, maxHealthLocks).Scan(&alone, &locked); err != nil {
		return ctx, fmt.Errorf("storage: lock health of %d components: %w", len(ids), err)
	}
	if !alone && locked != len(ids) {
		return ctx, fmt.Errorf("storage: lock health of %d components: took %d", len(ids), locked)
	}
	if alone {
		ctx = context.WithValue(ctx, healthFleetHeldKey{}, true)
	}
	return ctx, nil
}

// healthRecord is one owner's computed verdict, to record.
type healthRecord struct {
	id    string
	value health.Value
	cause health.Cause
}

// recordHealthMany is recordHealth for many owners of one kind, each named
// once: one statement records each owner whose verdict differs from the last
// one recorded for it, and writes nothing for the rest. It takes their locks
// again, as recordHealth does, which costs nothing when the caller holds them.
//
// The same statement writes a component's or a system's row to health_transition
// too (#4170), the record that is kept for good, so the two never part. Every
// reader still reads property. A location's goes to property alone: it is to
// have no health of its own (#4173).
func recordHealthMany(ctx context.Context, q txQuerier, ownerKind string, recs []healthRecord) error {
	if len(recs) == 0 {
		return nil
	}
	col, err := ownerColumn(ownerKind)
	if err != nil {
		return fmt.Errorf("storage: record health of %d %ss: %w", len(recs), ownerKind, err)
	}
	// The rollup is health's one writer (ADR-0161): the process itself.
	if err := admitWrites(ctx, q, writeProperty, gatewayWriter(writerclass.Process), []keyedWrite{{key: healthKey}}); err != nil {
		return err
	}
	ids := make([]string, len(recs))
	values := make([]string, len(recs))
	words := make([]*string, len(recs))
	roots := make([]*string, len(recs))
	for i, r := range recs {
		ids[i], values[i] = r.id, r.value.String()
		if r.value != health.Healthy {
			w := r.cause.Word()
			words[i] = &w
			if r.cause.Root != "" {
				root := r.cause.Root
				roots[i] = &root
			}
		}
	}
	if err := lockHealthOwners(ctx, q, ownerKind, ids); err != nil {
		return err
	}
	owner := ownerArcColumn(ownerKind, "x.o")
	// A row in the kept record is never earlier than its owner's last one there,
	// so a server clock that steps back leaves no stretch of negative length. The
	// row in property takes the same time. It is looked up for a changed owner
	// alone, one index probe.
	ts, keep := "clock_timestamp()", ""
	if healthKept(ownerKind) {
		ts = fmt.Sprintf(`greatest(clock_timestamp(), (select max(h.ts) from health_transition h where h.%s = %s))`, col, owner)
		keep = fmt.Sprintf(`, kept as (
			insert into health_transition (ts, owner_kind, %s, value, cause, root_alarm_id)
			select ts, $1::text, owner, v, c, r from moved order by n)`, col)
	}
	// The same transition rule recordHealth states, per row: no previous row
	// or a different one writes; the same value, cause and root write nothing.
	sql := fmt.Sprintf(`with moved as materialized (
			select x.n, %[2]s as owner, x.v, x.c, x.r::uuid as r, %[3]s as ts
			from unnest($4::text[], $5::text[], $6::text[], $7::text[]) with ordinality as x(o, v, c, r, n)
			where not exists (select 1 from (
				select value #>> '{}' as v, cause as c, root_alarm_id as r from property
				where %[1]s = %[2]s and property_type_id = (select id from property_type_in_effect() property_type where name = $2::text) and instance = ''
				  and provenance = 'calculated'
				order by id desc
				limit 1) last
				where (last.v, last.c, last.r) is not distinct from (x.v, x.c, x.r::uuid)))%[4]s
		insert into property (ts, owner_kind, %[1]s, property_type_id, instance, value, provenance, source_rule, cause, root_alarm_id)
		select ts, $1::text, owner, (select id from property_type_in_effect() property_type where name = $2::text), '', to_jsonb(v), 'calculated', $3::text, c, r
		from moved order by n`, col, owner, ts, keep)
	if _, err := q.Exec(ctx, sql, ownerKind, healthKey, healthRule, ids, values, words, roots); err != nil {
		return fmt.Errorf("storage: record health of %d %ss: %w", len(recs), ownerKind, err)
	}
	return nil
}

// healthKept says whether an owner of this kind has its health changes written
// to health_transition: a component and a system do.
func healthKept(ownerKind string) bool { return ownerKind == "component" || ownerKind == "system" }

// ownerArcColumn is ownerArcExprN over a column of owner references rather
// than a parameter: an id for a component, system or location, a name for an
// outpost.
func ownerArcColumn(ownerKind, ref string) string {
	switch ownerKind {
	case "component", "system", "location":
		return ref + "::uuid"
	case "outpost":
		return "(select user_id from outpost where name = " + ref + ")"
	}
	return ref + "::text"
}

// componentHealthCauses is componentHealthCause for many components: each
// one's verdict and cause from its open alarms, read in one statement. A
// component with none is Healthy.
func componentHealthCauses(ctx context.Context, q txQuerier, ids []string) (map[string]health.Value, map[string]health.Cause, error) {
	values := make(map[string]health.Value, len(ids))
	causes := make(map[string]health.Cause, len(ids))
	if len(ids) == 0 {
		return values, causes, nil
	}
	rows, err := q.Query(ctx, `
		select a.component_id::text, l.health_effect, coalesce(case when a.promoted_at is null then a.root_alarm_id::text end, ''), r.raised_at
		from alarm a join severity_level l on l.name = a.severity
		left join alarm r on r.id = a.root_alarm_id and a.promoted_at is null
		where a.component_id = any($1::uuid[]) and a.cleared_at is null`, ids)
	if err != nil {
		return nil, nil, fmt.Errorf("storage: causes of %d components: %w", len(ids), err)
	}
	effects := map[string][]string{}
	alarms := map[string][]health.CauseAlarm{}
	for rows.Next() {
		var id string
		var a health.CauseAlarm
		var since *time.Time
		if err := rows.Scan(&id, &a.Effect, &a.Root, &since); err != nil {
			rows.Close()
			return nil, nil, fmt.Errorf("storage: component causes: %w", err)
		}
		if since != nil {
			a.RootSince = *since
		} else {
			a.Root = ""
		}
		effects[id] = append(effects[id], a.Effect)
		alarms[id] = append(alarms[id], a)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, fmt.Errorf("storage: component causes: %w", err)
	}
	for _, id := range ids {
		values[id], causes[id] = health.ComponentValue(effects[id]), health.ComponentCause(alarms[id])
	}
	return values, causes, nil
}

// systemAlarmInputsMany is systemAlarmInputs for many systems, in one
// statement: each one's open alarms as its health reads them, oldest first,
// each saying whether its root is outside the system (#3656).
func systemAlarmInputsMany(ctx context.Context, q txQuerier, ids []string) (map[string][]health.SystemAlarm, error) {
	out := make(map[string][]health.SystemAlarm, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := q.Query(ctx, `
		with recursive inside(top, id) as (
			select s, s from unnest($1::uuid[]) as s
			union
			select i.top, c.id from inside i join system c on c.parent_id = i.id
		)
		select a.system_id::text, a.id::text, a.raised_at, l.health_effect, a.message,
			coalesce(case when a.promoted_at is null then a.root_alarm_id::text end, ''), r.raised_at,
			r.id is not null and not exists (select 1 from inside i where i.top = a.system_id
				and (r.system_id = i.id or r.component_id in (select m.upstream_component_id from membership_relationship m
					where m.downstream_system_id = i.id and m.upstream_component_id is not null))),
			coalesce((select array_agg(distinct x.slot_name order by x.slot_name) from alarm_slot x where x.alarm_id = a.id and x.slot_name <> ''), '{}')
		from alarm a join severity_level l on l.name = a.severity
		left join alarm r on r.id = a.root_alarm_id and a.promoted_at is null
		where a.system_id = any($1::uuid[]) and a.cleared_at is null
		order by a.system_id, a.raised_at, a.id`, ids)
	if err != nil {
		return nil, fmt.Errorf("storage: alarms of %d systems: %w", len(ids), err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var a health.SystemAlarm
		var since *time.Time
		if err := rows.Scan(&id, &a.ID, &a.Since, &a.Effect, &a.Message, &a.Root, &since, &a.RootOutside, &a.Slots); err != nil {
			return nil, fmt.Errorf("storage: scan system alarms: %w", err)
		}
		if since != nil {
			a.RootSince = *since
		} else {
			a.Root = ""
		}
		out[id] = append(out[id], a)
	}
	return out, rows.Err()
}

// systemsToRecord is which of the systems this recompute writes health for
// (#3697). On a fresh install, and on an upgraded one that has finished its
// switch, all of them. Until the switch every system keeps the health the
// upgrade found it with, and after a late switch (SwitchHealthWhenDrained) so
// does each system the upgrade marked that is not evaluated yet, so none reads
// healthy before the shipped rules have run on it. A system with no health
// written yet, such as one created since the upgrade, is always written.
func (p *PG) systemsToRecord(ctx context.Context, q txQuerier, ids []string) ([]string, error) {
	// Never cached here: inside the flip's own transaction this reads its
	// uncommitted switch, so only a committed answer is held (NewPG,
	// SwitchHealthWhenDrained).
	if p.healthSwitched.Load() {
		return ids, nil
	}
	rows, err := q.Query(ctx, `select t.s::text from unnest($1::uuid[]) with ordinality as t(s, n)
		where not exists (select 1 from system_health_switch w where w.mode = 'slots'
				or exists (select 1 from system_event_rule_due d where d.system_id = t.s and `+upgradeMarkSQL+`))
		   or not exists (select 1 from property p where p.system_id = t.s and p.instance = '' and p.provenance = 'calculated'
				and p.property_type_id = (select id from property_type_in_effect() property_type where name = $2::text))
		order by n`, ids, healthKey)
	if err != nil {
		return nil, fmt.Errorf("storage: systems whose health comes from their alarms: %w", err)
	}
	return scanNames(rows, "systems whose health comes from their alarms")
}

// keptHealthReason says why a system's health is not worked out from its
// alarms yet, "" when it is.
func (p *PG) keptHealthReason(ctx context.Context, q querier, systemID string) (string, error) {
	if p.healthSwitched.Load() {
		return "", nil
	}
	var waiting, marked bool
	if err := q.QueryRow(ctx, `select exists (select 1 from system_health_switch w where w.mode = 'slots'),
		exists (select 1 from system_health_switch w join system_event_rule_due d on `+upgradeMarkSQL+` where d.system_id = $1::uuid)`, systemID).Scan(&waiting, &marked); err != nil {
		return "", fmt.Errorf("storage: read the health switch: %w", err)
	}
	switch {
	case waiting:
		return "kept from before the upgrade until the system rules have run on every system", nil
	case marked:
		return "kept from before the upgrade until the system rules have run on this system", nil
	}
	return "", nil
}

// learnHealthSwitch holds health as coming from alarms when the committed
// switch says so, so a fresh or switched install skips the read from its
// first recompute. A database not migrated yet holds nothing.
func (p *PG) learnHealthSwitch(ctx context.Context) {
	if done, err := healthSwitchDone(ctx, p.pool); err == nil && done {
		p.healthSwitched.Store(true)
	}
}

// A location is rolled up from the RECORDED health of its direct children, the
// systems placed in it and the locations under it. That is the same answer as
// folding every system in its subtree, because the rollup is worst-wins
// (health.RollUp) and a child location's recorded verdict is already the fold
// of its own subtree. So a recompute costs what it touches: one latest row a
// child, by the owner indexes, however large the subtree. It depends on the
// children being current, which the recompute guarantees: every write that
// moves a system's recorded verdict recomputes every location above it in the
// same transaction (locationsOver), children before parents (bottomUp), and a
// concurrent recompute that touched one of those children held this
// location's lock until it committed. A child with no recorded row has never
// been unhealthy and is skipped, which is health.RollUp's own reading of
// nothing.

// locationChild is one direct child of a location as last recorded: a system
// placed in it or a location under it, with the verdict and cause its health
// row holds (#3366). A child with no recorded row has never been unhealthy
// and is not read.
type locationChild struct {
	loc, id string
	isLoc   bool
	valued  health.Valued
}

// locationChildren reads, in one statement, the recorded health of every direct
// child of the locations ids: the systems placed in each and the locations
// under each, one latest row a child, by the owner indexes. A location is a
// batch of one when it is read alone (locationHealthCause).
func locationChildren(ctx context.Context, q querier, ids []string) ([]locationChild, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := q.Query(ctx, `
		with health as (
			select id from property_type_in_effect() property_type where name = $2
		), children as (
			select s.location_id as loc, s.id as child_id, false as is_loc,
			       (select sd.id from property sd
			         where sd.property_type_id = (select id from health) and sd.system_id = s.id
			           and sd.instance = '' and sd.provenance = 'calculated'
			         order by sd.id desc limit 1) as row_id
			from system s where s.location_id = any($1::uuid[])
			union all
			select c.parent_id, c.id, true,
			       (select ld.id from property ld
			         where ld.property_type_id = (select id from health) and ld.location_id = c.id
			           and ld.instance = '' and ld.provenance = 'calculated'
			         order by ld.id desc limit 1)
			from location c where c.parent_id = any($1::uuid[])
		)
		select children.loc::text, children.child_id::text, children.is_loc, pr.value #>> '{}', coalesce(pr.cause, ''), coalesce(pr.root_alarm_id::text, ''), r.raised_at
		from children join property pr on pr.id = children.row_id
		left join alarm r on r.id = pr.root_alarm_id
		order by children.loc, children.is_loc, children.child_id`, ids, healthKey)
	if err != nil {
		return nil, fmt.Errorf("storage: recorded health of the children of %d locations: %w", len(ids), err)
	}
	defer rows.Close()
	var out []locationChild
	for rows.Next() {
		var k locationChild
		var value, cause, root string
		var since *time.Time
		if err := rows.Scan(&k.loc, &k.id, &k.isLoc, &value, &cause, &root, &since); err != nil {
			return nil, fmt.Errorf("storage: scan recorded health of location children: %w", err)
		}
		k.valued = recordedValued(health.ParseValue(value), cause == "impacted", root, since)
		out = append(out, k)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: iterate recorded health of location children: %w", err)
	}
	return out, nil
}

// recordedValued is a child's health as a reader of its recorded row sees it:
// impacted by its cause word, and naming a root only while the root's alarm
// has a start to name. Pure.
func recordedValued(v health.Value, impacted bool, root string, since *time.Time) health.Valued {
	k := health.Valued{Value: v, Cause: health.Cause{Impacted: impacted}}
	if root != "" && since != nil {
		k.Cause.Root, k.Cause.RootSince = root, *since
	}
	return k
}

// rollUpLocations is each location's verdict and cause over its direct
// children, for a set of locations at once, in the order given. order must
// have every location after each of its children in the set (bottomUp), and
// parents maps a location to its parent, as locationsOver returns them. A
// child that is itself in the set is read from the verdict this fold just
// made for it, as the recorded row it would have been read from, so a chain
// of locations costs no read between its levels. Every other child is read
// as it was recorded (recorded). Pure.
func rollUpLocations(order []ownerRef, parents map[string]string, recorded []locationChild) []healthRecord {
	inSet := make(map[string]bool, len(order))
	for _, l := range order {
		inSet[l.ID] = true
	}
	under := make(map[string][]health.Valued, len(order))
	for _, k := range recorded {
		if k.isLoc && inSet[k.id] {
			continue
		}
		under[k.loc] = append(under[k.loc], k.valued)
	}
	recs := make([]healthRecord, 0, len(order))
	for _, l := range order {
		children := under[l.ID]
		values := make([]health.Value, len(children))
		for i, c := range children {
			values[i] = c.Value
		}
		rec := healthRecord{id: l.ID, value: health.RollUp(values), cause: health.RollUpCause(children)}
		recs = append(recs, rec)
		if parent, ok := parents[l.ID]; ok {
			// What recordHealthMany writes, read back as locationChildren reads it.
			impacted, root, since := false, "", (*time.Time)(nil)
			if rec.value != health.Healthy {
				impacted = rec.cause.Word() == "impacted"
				if rec.cause.Root != "" {
					root, since = rec.cause.Root, &rec.cause.RootSince
				}
			}
			under[parent] = append(under[parent], recordedValued(rec.value, impacted, root, since))
		}
	}
	return recs
}

// recomputeLocations recomputes the health of the locations in order, bottom
// up, as one batch (#3366): their health locks in id order in one statement,
// the recorded health of all their children in one, and their transitions
// recorded in one, however many locations and however deep. The caller passes
// them in the order recomputeChain's lock order sorts them (by id) and in the
// order the rollup needs (ordered, from bottomUp).
func (p *PG) recomputeLocations(ctx context.Context, q txQuerier, byID, ordered []ownerRef, parents map[string]string) error {
	if len(byID) == 0 {
		return nil
	}
	// Every lock is taken first, in the lock order, and only then is the chain
	// computed bottom-up: the visit order the rollup needs is not the order
	// the locks must be taken in.
	if err := lockHealthOwners(ctx, q, "location", refIDs(byID)); err != nil {
		return err
	}
	recorded, err := locationChildren(ctx, q, refIDs(byID))
	if err != nil {
		return err
	}
	return recordHealthMany(ctx, q, "location", rollUpLocations(ordered, parents, recorded))
}
