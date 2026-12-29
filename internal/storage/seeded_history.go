package storage

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/health"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

// Seeded history (#2727): a throwaway lab's seed lands the derived state a
// fleet that had been running would carry, a system's health transitions and the
// alarms that explained them, at past times. The platform derives both itself
// (recordHealth on every change, raiseAlarmTx and the clears), stamping now;
// these writes stamp the past instead, write no audit row, recompute nothing
// and notify no one. Every alarm and every health row on the property lane is
// labelled with the seed's source, so it stays apart from what the platform
// recorded; the same health rows in health_transition (#4170) carry no label, and
// the check that a seed ran already reads property's. They are a lab's, refused
// outside a throwaway lab by the lab plan (lab --health-history needs --ephemeral),
// as --platform-history is (#1790); epic #1796 is to replace them with history the
// real rules derive on a virtual clock.

// SeededHealthTransition is one past health transition for an owner (a component, system or
// location by id): the health it took at TS.
type SeededHealthTransition struct {
	OwnerKind string
	OwnerID   string
	TS        time.Time
	Value     string
}

// SeededAlarm is one past alarm on a component: raised by the named event rule
// (its dedup key is the rule's, with Instance, as a rule's own raise would key
// it) at RaisedAt and cleared at ClearedAt.
type SeededAlarm struct {
	ComponentID string
	Rule        string
	Instance    string
	Severity    string
	Message     string
	RaisedAt    time.Time
	ClearedAt   time.Time
}

var errSeedSource = errors.New("storage: a seeded write names its source")

// LandSeededHealth lands transitions as calculated health rows labelled source, in
// one transaction, and returns how many landed. The source is its own sentinel:
// when any health row already carries it, nothing lands and the count is 0, so
// a second seed writes nothing. A value outside health's vocabulary is refused.
//
// The seed is the past, so it goes BEFORE each owner's own record and never
// rewrites it: a transition at or after the owner's first recorded one is refused.
// Every reader of the live health takes the highest id, and the series holds
// two invariants (no value follows itself; id order is time order, see
// recordHealth). A backdated row inserted after the owner's own rows would break
// both, so each owner's series is rebuilt under its health lock: the seeded
// transitions in time order, then the owner's own rows copied whole (their ts, value
// and lineage kept, new ids), a value equal to the one before it dropped, and
// the originals deleted. The newest row is still the platform's own.
func (p *PG) LandSeededHealth(ctx context.Context, source string, transitions []SeededHealthTransition) (int, error) {
	if source == "" {
		return 0, errSeedSource
	}
	for _, e := range transitions {
		if health.ParseValue(e.Value).String() != e.Value {
			return 0, fmt.Errorf("storage: seeded health %s/%s: %q is not a health value", e.OwnerKind, e.OwnerID, e.Value)
		}
		if _, ok := seededOwnerRank[e.OwnerKind]; !ok {
			return 0, fmt.Errorf("storage: seeded health: owner kind %q is not a component, system or location", e.OwnerKind)
		}
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// Two seeds of one source serialize here, so the sentinel below is read once.
	if err := lockAdvisory(ctx, tx, "seeded/health/"+source); err != nil {
		return 0, err
	}
	var landed bool
	if err := tx.QueryRow(ctx, `select exists (select 1 from property
		where source = $1 and provenance = 'calculated'
		  and property_type_id = (select id from property_type_in_effect() property_type where name = $2))`,
		source, healthKey).Scan(&landed); err != nil {
		return 0, fmt.Errorf("storage: seeded health sentinel: %w", err)
	}
	if landed || len(transitions) == 0 {
		return 0, nil
	}
	cols, err := propertyCopyColumns(ctx, tx)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, o := range seededOwners(transitions) {
		k, err := p.landOwnerHistory(ctx, tx, source, cols, o)
		if err != nil {
			return 0, err
		}
		n += k
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return n, nil
}

// seededOwnerRank orders owners as the health recompute locks them
// (components, then systems, then locations), so a seed never takes two owner
// locks in the opposite order to a recompute.
var seededOwnerRank = map[string]int{"component": 0, "system": 1, "location": 2}

type seededOwner struct {
	kind, id    string
	transitions []SeededHealthTransition // time order
}

// seededOwners groups transitions by owner, in lock order, each owner's in time order.
func seededOwners(transitions []SeededHealthTransition) []seededOwner {
	idx := map[[2]string]int{}
	var out []seededOwner
	for _, e := range transitions {
		k := [2]string{e.OwnerKind, e.OwnerID}
		i, ok := idx[k]
		if !ok {
			i = len(out)
			idx[k] = i
			out = append(out, seededOwner{kind: e.OwnerKind, id: e.OwnerID})
		}
		out[i].transitions = append(out[i].transitions, e)
	}
	for i := range out {
		sort.SliceStable(out[i].transitions, func(a, b int) bool { return out[i].transitions[a].TS.Before(out[i].transitions[b].TS) })
	}
	sort.SliceStable(out, func(a, b int) bool {
		if seededOwnerRank[out[a].kind] != seededOwnerRank[out[b].kind] {
			return seededOwnerRank[out[a].kind] < seededOwnerRank[out[b].kind]
		}
		return out[a].id < out[b].id
	})
	return out
}

// propertyCopyColumns is every property column a copied row carries, all but
// its id (a copy takes a new one) and any generated column, so a column added
// later is carried rather than silently dropped.
func propertyCopyColumns(ctx context.Context, q txQuerier) (string, error) {
	var cols string
	if err := q.QueryRow(ctx, `select string_agg(quote_ident(column_name), ', ' order by ordinal_position)
		from information_schema.columns
		where table_schema = current_schema() and table_name = 'property'
		  and column_name <> 'id' and is_generated = 'NEVER'`).Scan(&cols); err != nil {
		return "", fmt.Errorf("storage: property columns: %w", err)
	}
	return cols, nil
}

// landOwnerHistory rebuilds one owner's health series with the seeded transitions in
// front of its own record (LandSeededHealth), and returns how many seeded transitions
// landed.
func (p *PG) landOwnerHistory(ctx context.Context, tx pgx.Tx, source, cols string, o seededOwner) (int, error) {
	// Health has one writer, the process (ADR-0161); the seed writes as it.
	if err := admitWrites(ctx, tx, writeProperty, gatewayWriter(writerclass.Process), []keyedWrite{{key: healthKey}}); err != nil {
		return 0, err
	}
	if err := lockHealthOwner(ctx, tx, o.kind, o.id); err != nil {
		return 0, err
	}
	col, _ := ownerColumn(o.kind)
	type ownRow struct {
		id    int64
		ts    time.Time
		value string
		// cause is the row's cause and root together (#3102): a change of
		// either at one value is a transition the copy keeps.
		cause string
	}
	rows, err := tx.Query(ctx, fmt.Sprintf(`select id, ts, value #>> '{}', coalesce(cause, '') || '/' || coalesce(root_alarm_id::text, '') from property
		where %s = $1::uuid and property_type_id = (select id from property_type_in_effect() property_type where name = $2)
		  and instance = '' and provenance = 'calculated'
		order by id asc`, col), o.id, healthKey)
	if err != nil {
		return 0, fmt.Errorf("storage: seeded health: read %s/%s: %w", o.kind, o.id, err)
	}
	var own []ownRow
	for rows.Next() {
		var r ownRow
		if err := rows.Scan(&r.id, &r.ts, &r.value, &r.cause); err != nil {
			rows.Close()
			return 0, fmt.Errorf("storage: seeded health: scan %s/%s: %w", o.kind, o.id, err)
		}
		own = append(own, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	if len(own) > 0 {
		for _, e := range o.transitions {
			if !e.TS.Before(own[0].ts) {
				return 0, fmt.Errorf("storage: seeded health %s/%s: a transition at %v is not before its own record, which begins at %v",
					o.kind, o.id, e.TS, own[0].ts)
			}
		}
	}

	batch := &pgx.Batch{}
	last, n := "", 0
	for _, e := range o.transitions {
		if e.Value == last {
			continue
		}
		batch.Queue(fmt.Sprintf(`insert into property (ts, owner_kind, %s, property_type_id, instance, value, provenance, source_rule, source)
			values ($1, $2::text, $3::uuid, (select id from property_type_in_effect() property_type where name = $4::text), '', to_jsonb($5::text), 'calculated', $6::text, $7::text)`, col),
			e.TS, o.kind, o.id, healthKey, e.Value, healthRule, source)
		last, n = e.Value, n+1
	}
	// The owner's own record follows, copied whole with new ids; its first value
	// drops when it only carries on from the seeded last one.
	var ids []int64
	lastCause := "/" // the seeded rows carry no cause
	for _, r := range own {
		ids = append(ids, r.id)
		if r.value == last && r.cause == lastCause {
			continue
		}
		batch.Queue(`insert into property (`+cols+`) select `+cols+` from property where id = $1`, r.id)
		last, lastCause = r.value, r.cause
	}
	if len(ids) > 0 {
		batch.Queue(`delete from property where id = any($1)`, ids)
	}
	if err := tx.SendBatch(ctx, batch).Close(); err != nil {
		return 0, fmt.Errorf("storage: land seeded health %s/%s: %w", o.kind, o.id, err)
	}
	if err := keepSeededHealth(ctx, tx, source, col, o); err != nil {
		return 0, err
	}
	return n, nil
}

// keepSeededHealth puts the past just landed in property in front of the owner's
// own rows in health_transition (#4170) too: the seeded rows, then its own with
// new ids and their times kept, a row the same as the one before it dropped.
func keepSeededHealth(ctx context.Context, tx pgx.Tx, source, col string, o seededOwner) error {
	if !healthKept(o.kind) {
		return nil
	}
	if _, err := tx.Exec(ctx, fmt.Sprintf(`with own as (
			delete from health_transition where %[1]s = $1::uuid returning id, ts, value, cause, root_alarm_id
		), series as (
			select false as is_own, id, ts, value #>> '{}' as value, cause, root_alarm_id from property
			where %[1]s = $1::uuid and property_type_id = (select id from property_type_in_effect() property_type where name = $2)
			  and instance = '' and provenance = 'calculated' and source = $3
			union all
			select true, id, ts, value, cause, root_alarm_id from own
		), ordered as (
			select *, (value, cause, root_alarm_id) is not distinct from (lag(value) over w, lag(cause) over w, lag(root_alarm_id) over w) as same
			from series window w as (order by is_own, id)
		)
		insert into health_transition (ts, owner_kind, %[1]s, value, cause, root_alarm_id)
		select ts, $4::text, $1::uuid, value, cause, root_alarm_id from ordered where not same order by is_own, id`, col),
		o.id, healthKey, source, o.kind); err != nil {
		return fmt.Errorf("storage: land seeded health %s/%s in the kept record: %w", o.kind, o.id, err)
	}
	return nil
}

// LandSeededAlarms lands alarms already raised and cleared, labelled source, in
// one transaction, and returns how many landed. Like LandSeededHealth the
// source is its own sentinel. A rule that does not exist, or a clear that does
// not follow its raise, is refused; the severity must name a level, as any
// alarm's must. Each writes the events its rule would have, at the times it
// opened and cleared (#4196), labelled source as the alarm is.
func (p *PG) LandSeededAlarms(ctx context.Context, source string, alarms []SeededAlarm) (int, error) {
	if source == "" {
		return 0, errSeedSource
	}
	for _, a := range alarms {
		if !a.ClearedAt.After(a.RaisedAt) {
			return 0, fmt.Errorf("storage: seeded alarm on %s: cleared %v is not after raised %v", a.ComponentID, a.ClearedAt, a.RaisedAt)
		}
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := lockAdvisory(ctx, tx, "seeded/alarm/"+source); err != nil {
		return 0, err
	}
	var landed bool
	if err := tx.QueryRow(ctx, `select exists (select 1 from alarm where source = $1)`, source).Scan(&landed); err != nil {
		return 0, fmt.Errorf("storage: seeded alarm sentinel: %w", err)
	}
	if landed || len(alarms) == 0 {
		return 0, nil
	}
	type seedRule struct{ id, name, key, fire, clear string }
	rules := map[string]seedRule{}
	for _, a := range alarms {
		if _, ok := rules[a.Rule]; ok {
			continue
		}
		var r seedRule
		if err := tx.QueryRow(ctx, `select r.id::text, r.name, r.sample_key, (select name from event_type where id = r.fire_event_type_id),
				coalesce((select name from event_type where id = r.clear_event_type_id), '')
			from component_event_rule_in_effect() r where r.name = $1`, a.Rule).Scan(&r.id, &r.name, &r.key, &r.fire, &r.clear); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return 0, fmt.Errorf("storage: seeded alarm: no event rule %q", a.Rule)
			}
			return 0, fmt.Errorf("storage: seeded alarm rule %q: %w", a.Rule, err)
		}
		types := []string{r.fire}
		if r.clear != "" {
			types = append(types, r.clear)
		}
		if err := admitWrites(ctx, tx, writeEvent, gatewayWriter(writerclass.EventRule), admitEventTypes(types)); err != nil {
			return 0, fmt.Errorf("storage: seeded alarm rule %q: %w", a.Rule, err)
		}
		rules[a.Rule] = r
	}
	batch := &pgx.Batch{}
	for _, a := range alarms {
		rule := rules[a.Rule]
		attrs, err := ruleEventAttrs(rule.name, rule.key)
		if err != nil {
			return 0, err
		}
		batch.Queue(`with a as (
				insert into alarm (component_id, severity, message, dedup_key, raised_by_rule_id, raised_at, cleared_at, source, opening_event_id)
				values ($1::uuid, $2, $3, $4, $5::uuid, $6, $7, $8, `+nextEventIDSQL+`)
				returning id, component_id, message, raised_by_rule_id, source, opening_event_id
			)
			insert into event (id, ts, owner_kind, component_id, event_type_id, instance, origin, message, attributes, provenance, source, source_rule, derived_by_rule_id, alarm_id)
			overriding system value
			select coalesce(e.id, `+nextEventIDSQL+`), e.ts, 'component', a.component_id, t.id, $9, 'derived', a.message, $10::jsonb, 'observed', a.source, $11, a.raised_by_rule_id, a.id
			from a cross join lateral (values (a.opening_event_id, $6::timestamptz, $12::text), (null, $7::timestamptz, $13::text)) as e(id, ts, type)
			join event_type_in_effect() t on t.name = e.type`,
			a.ComponentID, a.Severity, a.Message, ruleDedupKey(rule.id, a.Instance), rule.id, a.RaisedAt, a.ClearedAt, source,
			a.Instance, string(attrs), rule.name, rule.fire, rule.clear)
	}
	if err := tx.SendBatch(ctx, batch).Close(); err != nil {
		return 0, fmt.Errorf("storage: land seeded alarms: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return len(alarms), nil
}
