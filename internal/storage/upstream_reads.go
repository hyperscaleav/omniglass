package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/relationship"
	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
)

// A component event rule reads a value of another component through a
// relationship (#3634): upstream.power["outlet-current"] on a display is what
// the PDU reports its own outlet draws. The gateway's part:
//
//   - At save, each key read is found in the catalog and recorded in the read
//     index (component_event_rule_upstream_read), the rule's own with binding_id
//     null and a binding's own criteria with its id. The rule's read (ruleCols)
//     brings the index's keys and their types with it, so the criteria compile
//     with no query of their own.
//   - At evaluation, a batch reads the values its rules ask for in one
//     statement (readUpstream), and none when no rule asks.
//   - A new value on the upstream, and a relationship made or ended, mark the
//     series of the components that read it (upstream_wake.go).

// upstreamColumn is, in ruleCols, the keys a rule or any of its bindings reads
// through a relationship, each with its lane and, for a property, its data
// type: a plain column of the rule's row (refreshUpstreamKeys), so reading a
// rule costs nothing more for it. A key a rule reads cannot be deleted from the
// catalog (UpstreamKeyInUseError), and a property's data type is fixed.
const upstreamColumn = `%[1]supstream_keys`

// refreshUpstreamKeys rewrites a rule's upstream_keys from its read index, in
// the transaction that changed the index, and writes nothing when they are as
// they were.
func refreshUpstreamKeys(ctx context.Context, tx pgx.Tx, ruleID string) error {
	if _, err := tx.Exec(ctx, `with k as (select jsonb_object_agg(u.key, jsonb_build_array(u.lane, case u.lane
			when 'metric' then '' else (select pt.data_type from property_type_in_effect() pt where pt.name = u.key) end)) as keys
		from (select distinct key, lane from component_event_rule_upstream_read where rule_id = $1::uuid) u)
		update component_event_rule r set upstream_keys = k.keys from k where r.id = $1::uuid and r.upstream_keys is distinct from k.keys`, ruleID); err != nil {
		return fmt.Errorf("storage: record what a rule reads through relationships: %w", err)
	}
	return nil
}

// UpstreamKeyInUseError is a delete of a metric or property type that rules
// read through a relationship: they would no longer compile.
type UpstreamKeyInUseError struct {
	Key   string
	Rules []string
}

func (e *UpstreamKeyInUseError) Error() string {
	return fmt.Sprintf("event rules %s read %q through a relationship; change them before deleting it", strings.Join(e.Rules, ", "), e.Key)
}

// upstreamKeyInUse refuses a catalog delete of a key rules read through a
// relationship (nil when none do).
func upstreamKeyInUse(ctx context.Context, q querier, lane rules.Lane, key string) error {
	rows, err := q.Query(ctx, `select distinct r.name from component_event_rule_upstream_read u join component_event_rule r on r.id = u.rule_id
		where u.key = $1 and u.lane = $2 order by 1`, key, string(lane))
	if err != nil {
		return fmt.Errorf("storage: rules reading %q through a relationship: %w", key, err)
	}
	names, err := scanNames(rows, "rules reading through a relationship")
	if err != nil || len(names) == 0 {
		return err
	}
	return &UpstreamKeyInUseError{Key: key, Rules: names}
}

// upstreamKeys are the keys a rule reads through relationships, by name.
type upstreamKeys map[string]upstreamKey

type upstreamKey struct {
	lane rules.Lane
	// valueType is the type criteria read the key's values as (ValueTypeFor).
	valueType string
}

func decodeUpstreamKeys(raw []byte) (upstreamKeys, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var rows map[string][2]*string
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, fmt.Errorf("storage: decode what a rule reads through relationships: %w", err)
	}
	out := upstreamKeys{}
	for key, r := range rows {
		if r[0] != nil && r[1] != nil {
			lane := rules.Lane(*r[0])
			out[key] = upstreamKey{lane, rules.ValueTypeFor(lane, *r[1])}
		}
	}
	return out, nil
}

// types is each key's value type, as the compile takes them.
func (k upstreamKeys) types() map[string]string {
	out := make(map[string]string, len(k))
	for name, u := range k {
		out[name] = u.valueType
	}
	return out
}

// print is the keys and their types in one string: part of what a compiled rule
// is cached by, since a key's type is part of what its criteria mean.
func (k upstreamKeys) print() string {
	if len(k) == 0 {
		return ""
	}
	var b strings.Builder
	for _, name := range slices.Sorted(maps.Keys(k)) {
		b.WriteString(name + ":" + k[name].valueType + ";")
	}
	return b.String()
}

// with is both sets of keys.
func (k upstreamKeys) with(more upstreamKeys) upstreamKeys {
	if len(more) == 0 {
		return k
	}
	out := maps.Clone(more)
	for name, u := range k {
		if _, ok := out[name]; !ok {
			out[name] = u
		}
	}
	return out
}

// compileEventRule compiles criteria on a rule's key, having found each key
// they read through a relationship in the catalog. It returns those keys. A
// refusal is a *rules.CriteriaError, its line and column where the read is.
func compileEventRule(ctx context.Context, q querier, r EventRule, fire rules.Criteria, clear *rules.Criteria) (*rules.Judge, upstreamKeys, error) {
	reads, err := rules.CriteriaUpstreamReads(fire, clear)
	if err != nil {
		return nil, nil, err
	}
	keys := upstreamKeys{}
	for _, read := range reads {
		if _, ok := keys[read.Key]; ok {
			continue
		}
		if read.Key == healthKey {
			return nil, nil, rules.UpstreamFault(read, "key %q: %s", read.Key, healthInputRefusal)
		}
		k := EventRule{SampleKey: read.Key, resolveIn: r.resolveIn}
		err := resolveRuleLane(ctx, q, &k)
		if errors.Is(err, ErrEventRuleInvalid) {
			continue // the compile refuses it, where it is read
		}
		if err != nil {
			return nil, nil, err
		}
		keys[read.Key] = upstreamKey{k.SampleLane, rules.ValueTypeFor(k.SampleLane, k.dataType)}
	}
	j, err := rules.CompileReading(r.SampleLane, r.dataType, fire, clear, keys.types())
	return j, keys, err
}

// writeUpstreamReads replaces what a rule's own criteria (bindingID "") or one
// binding's own criteria read through relationships. keys are the lanes of the
// keys they read (compileEventRule).
func writeUpstreamReads(ctx context.Context, tx pgx.Tx, ruleID, bindingID string, fire rules.Criteria, clear *rules.Criteria, keys upstreamKeys) error {
	if _, err := tx.Exec(ctx, `delete from component_event_rule_upstream_read
		where rule_id = $1::uuid and binding_id is not distinct from nullif($2, '')::uuid`, ruleID, bindingID); err != nil {
		return fmt.Errorf("storage: clear what a rule reads through relationships: %w", err)
	}
	reads, err := rules.CriteriaUpstreamReads(fire, clear)
	if err != nil {
		return err
	}
	if len(reads) == 0 {
		return refreshUpstreamKeys(ctx, tx, ruleID)
	}
	var types, names, lanes []string
	for _, k := range rules.UpstreamKeysOf(reads) {
		types, names, lanes = append(types, k.Type), append(names, k.Key), append(lanes, string(keys[k.Key].lane))
	}
	if _, err := tx.Exec(ctx, `insert into component_event_rule_upstream_read (rule_id, binding_id, relationship_type, key, lane)
		select $1::uuid, nullif($2, '')::uuid, k.t, k.k, k.l from unnest($3::text[], $4::text[], $5::text[]) as k(t, k, l)`,
		ruleID, bindingID, types, names, lanes); err != nil {
		return fmt.Errorf("storage: record what a rule reads through relationships: %w", err)
	}
	return refreshUpstreamKeys(ctx, tx, ruleID)
}

// requireUpstreamRead refuses criteria that read a value through a relationship
// unless the caller's component read is all-scope (ErrCriteriaUpstreamForbidden).
// It is not held to today's upstream: a relationship made later would pass it by.
func requireUpstreamRead(fire rules.Criteria, clear *rules.Criteria, componentRead scope.Set) error {
	if componentRead.All {
		return nil
	}
	reads, err := rules.CriteriaUpstreamReads(fire, clear)
	if err == nil && len(reads) > 0 {
		return ErrCriteriaUpstreamForbidden
	}
	return nil
}

// overridingCriteria are the criteria a binding gives in place of its rule's,
// the fire criteria empty when it gives none.
func overridingCriteria(ov EventRuleOverrides) (rules.Criteria, *rules.Criteria) {
	if ov.Fire == nil {
		return rules.Criteria{}, ov.Clear
	}
	return *ov.Fire, ov.Clear
}

// upstreamLane is one key read through a type of relationship, and its lane.
type upstreamLane struct {
	rules.UpstreamKey
	lane rules.Lane
}

// upstreamLanes is what a rule's criteria, as they are in force on a series,
// read through relationships: nil for nearly every rule.
func (p *PG) upstreamLanes(r EventRule) []upstreamLane {
	j, err := p.judges.judge(r)
	if err != nil || !j.ReadsUpstream() {
		return nil
	}
	var out []upstreamLane
	for _, k := range j.UpstreamReads() {
		out = append(out, upstreamLane{k, r.upstream[k.Key].lane})
	}
	return out
}

// upstreamValueSQL is the newest value, as text with its time, of the key k
// (its name and lane) on the component l.upstream at l.instance: the newest of
// its live observers, observed or calculated. A value an operator declared or
// a command intended is not a reading.
func upstreamValueSQL(days string) string {
	transports, native := textArrayLiteral(transportNames()), textArrayLiteral(nativeKeys())
	live := func(s string) string {
		return `(` + s + `.provenance = 'calculated' or k.key = any(` + native + `) or ` +
			observerLiveSQL(s+".instance", s+".source", s+".observed_by_id", "'component'", "l.upstream", transports, "k.key", native) + `)`
	}
	return `select v.value, v.ts from (
			(select n.value::text as value, n.ts from metric_series s cross join lateral (` + metricNewestSQL("s.id", days) + `) n
				where k.lane = 'metric' and s.owner_kind = 'component' and s.owner_id = l.upstream and s.instance = l.instance
					and s.metric_type_id = (select t.id from metric_type_in_effect() t where t.name = k.key)
					and s.provenance in ('observed', 'calculated') and ` + live("s") + `
				order by n.ts desc, n.id desc limit 1)
			union all
			(select s.value #>> '{}', s.ts from property s
				where k.lane = 'property' and s.component_id = l.upstream and s.instance = l.instance
					and s.property_type_id = (select t.id from property_type_in_effect() t where t.name = k.key)
					and s.provenance in ('observed', 'calculated') and ` + live("s") + `
				order by s.ts desc, s.id desc limit 1)) v`
}

// onlyUpstreamSQL is, for the components $1, each type of relationship of which
// a component has exactly one live: the upstream and the instance it is on. A
// component with two power supplies has no one outlet to read, and none is
// picked for it.
func onlyUpstreamSQL() string {
	return `select r.downstream, r.type, (array_agg(r.upstream))[1] as upstream, min(r.upstream_instance) as instance
		from unnest($1::uuid[]) as c(id) ` + joinLiveSQL(rules.ReadableTypes(), "r.downstream = c.id") + `
		group by r.downstream, r.type having count(*) = 1`
}

// readUpstream reads, in one statement, the values of keys through the live
// relationships of comps. Every component asked for is in the answer. Given
// a time (cutAt), it also reads, for each component on one outlet, whether a
// planned command has that outlet cut then (outletHoldExpr), so a batch that
// fires a rule reading the outlet asks no more (powerUpstreamHeld); cut holds
// only the components it was read for.
func (p *PG) readUpstream(ctx context.Context, q querier, comps []string, keys []upstreamLane, cutAt *time.Time) (map[string]rules.UpstreamValues, map[string]bool, error) {
	if len(comps) == 0 || len(keys) == 0 {
		return nil, nil, nil
	}
	days, err := p.metricLane(ctx, q)
	if err != nil {
		return nil, nil, err
	}
	out := make(map[string]rules.UpstreamValues, len(comps))
	for _, c := range comps {
		out[c] = rules.UpstreamValues{Values: map[rules.UpstreamKey]any{}}
	}
	cut := map[string]bool{}
	types, names, lanes := upstreamColumns(keys)
	rows, err := q.Query(ctx, `select l.downstream::text, l.type, coalesce(k.key, ''), v.value,
			case when l.type = '`+relationship.TypePower+`' and $5::timestamptz is not null
				then `+outletHoldExpr("l.upstream", "l.instance", "$5::timestamptz")+` end
		from (`+onlyUpstreamSQL()+`) l
		left join unnest($2::text[], $3::text[], $4::text[]) as k(type, key, lane) on k.type = l.type
		left join lateral (`+upstreamValueSQL(days)+`) v on true`, comps, types, names, lanes, cutAt)
	if err != nil {
		return nil, nil, fmt.Errorf("storage: values read through relationships: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var comp, typ, key string
		var value *string
		var held *bool
		if err := rows.Scan(&comp, &typ, &key, &value, &held); err != nil {
			return nil, nil, fmt.Errorf("storage: values read through relationships: %w", err)
		}
		if held != nil {
			cut[comp] = *held
		}
		v := out[comp]
		if !slices.Contains(v.Related, typ) {
			v.Related = append(v.Related, typ)
		}
		if value != nil {
			v.Values[rules.UpstreamKey{Type: typ, Key: key}] = *value
		}
		out[comp] = v
	}
	return out, cut, rows.Err()
}

func upstreamColumns(keys []upstreamLane) (types, names, lanes []string) {
	for _, k := range keys {
		types, names, lanes = append(types, k.Type), append(names, k.Key), append(lanes, string(k.lane))
	}
	return
}

// upstreamValues are the component's values of keys, read once for each
// evaluator (a batch, a prime, a sweep). A batch has read them for all its
// components together (prefetchUpstream).
func (o *ruleOwner) upstreamValues(ctx context.Context, p *PG, q querier, keys []upstreamLane) (rules.UpstreamValues, error) {
	if slices.ContainsFunc(keys, func(k upstreamLane) bool { return !o.upstreamRead[k] }) {
		read, _, err := p.readUpstream(ctx, q, []string{o.comp.ID}, keys, nil)
		if err != nil {
			return rules.UpstreamValues{}, err
		}
		o.tookUpstream(read[o.comp.ID], keys)
	}
	return o.upstream, nil
}

// tookUpstream adds what one read of keys found to what the owner holds.
func (o *ruleOwner) tookUpstream(v rules.UpstreamValues, keys []upstreamLane) {
	if o.upstreamRead == nil {
		o.upstreamRead, o.upstream = map[upstreamLane]bool{}, rules.UpstreamValues{Values: map[rules.UpstreamKey]any{}}
	}
	for _, k := range keys {
		o.upstreamRead[k] = true
	}
	for _, t := range v.Related {
		if !slices.Contains(o.upstream.Related, t) {
			o.upstream.Related = append(o.upstream.Related, t)
		}
	}
	maps.Copy(o.upstream.Values, v.Values)
}

// prefetchUpstream reads every value the rules of a batch's marks read through
// relationships, in one statement, or none when no such rule is bound to them.
func (e *ruleEvaluator) prefetchUpstream(ctx context.Context, q querier, marks []seriesMark) error {
	var comps []string
	var keys []upstreamLane
	for _, m := range marks {
		o, ok := e.owner[m.component]
		if !ok {
			continue
		}
		for _, rule := range e.byKey[m.key] {
			if len(rule.upstream) == 0 {
				continue
			}
			if r, on := e.bound(rule, o, m.instance); on {
				if read := e.p.upstreamLanes(r); len(read) > 0 {
					comps, keys = append(comps, m.component), append(keys, read...)
				}
			}
		}
	}
	if len(comps) == 0 {
		return nil
	}
	slices.Sort(comps)
	comps = slices.Compact(comps)
	slices.SortFunc(keys, func(a, b upstreamLane) int { return strings.Compare(a.String(), b.String()) })
	keys = slices.Compact(keys)
	read, cut, err := e.p.readUpstream(ctx, q, comps, keys, &e.now)
	if err != nil {
		return err
	}
	for id, v := range read {
		o := e.owner[id]
		o.tookUpstream(v, keys)
		held := cut[id] // a component on no one outlet has none cut
		o.outletCut = &held
	}
	return nil
}
