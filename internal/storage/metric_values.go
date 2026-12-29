package storage

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/valueorigin"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

// EffectiveMetric is one metric resolved for an instance, the metric twin of
// EffectiveProperty with the set-value side read from the metric SERIES: the
// split migration (#587) bars declared numerics from the property store, so a
// declared metric's "own value" is the latest observed or calculated sample
// (Value = coalesce(sample, contract default), IsSampled marking a live
// series). FromContract distinguishes a metric the instance's classifier
// declares from an ad-hoc series landing directly on the instance. There is no
// ValueID: a sample is telemetry, not an override a surface can clear.
type EffectiveMetric struct {
	MetricTypeName string
	MetricTypeID   string
	Label          string // optional human label; empty when unset
	DataType       string
	Unit           string // the metric type's display unit; empty when it names none
	Required       bool   // from the contract; always false for an ad-hoc metric
	DefaultValue   json.RawMessage
	SampleValue    json.RawMessage // nil when the series holds no sample
	Value          json.RawMessage // coalesce(SampleValue, DefaultValue)
	IsSampled      bool
	FromContract   bool
	// SourceRule and SourceRuleID name the calc rule the latest sample was
	// derived by (its name when written, and its id), "" for any other.
	SourceRule   string
	SourceRuleID string
	// Instance names the instance the shown sample came from (ADR-0456 rule
	// 6, #1020, ADR-2877): the value of the key it is (a driver's authored
	// instance, #1252; a probe key's endpoint), "" for the owner's own value
	// (a plain observed or calculated sample) and when nothing is sampled. InstanceCount is how many live
	// instances of the key hold a sample (0 unsampled), and Instances lists
	// each one's latest, newest first, only when there is more than one: a
	// single-instance key reads as it always did.
	Instance      string
	InstanceCount int
	Instances     []MetricInstanceSample
	// MissingCount is how many of the key's table instances are missing
	// (#2887, ADR-2877 point 4): a complete read of their table no longer
	// saw them and they have not ended. Instances then lists every instance,
	// live, missing and ended, each with its presence, whenever there is more
	// than one or any is not live; InstanceCount and the shown sample stay the
	// live ones'.
	MissingCount int
	// Source names who observed the shown sample (ADR-2877): the endpoint
	// whose task collected it, a push sender, a fanned value's
	// <component>/<endpoint>; "" for a calculated sample and when nothing is
	// sampled. Two observers of one instance read as its newest (#2885).
	Source string
	// ValueOrigin is where the shown value came from (#2864): the calc rule
	// that derived it, the driver poll or listener, the managing component and endpoint
	// that read it, or the contract default standing in; the zero Origin when
	// the metric has no value.
	ValueOrigin valueorigin.Origin
	// Observers lists every live observer's latest of every live instance
	// (ADR-2877: two observers of one instance are two perspectives), newest
	// first, only when some instance has more than one: the shown sample is
	// their reduction, and the list is what each one saw, so a surface can
	// show its own endpoint's reading when it is not the newest.
	Observers []ObserverSample
	// Calc is when the rule last worked the value out and what is wrong with it
	// (#4268); the zero standing for a value no calc rule gives.
	Calc CalcStanding
	// ObservedAt is when the shown sample was taken (#3091): a metric keeps
	// every reading, so its newest stored sample's time is when it was last
	// observed. Nil when nothing is sampled, a contract default standing in.
	ObservedAt *time.Time
	// Identity is the key's place among what identifies a component (#4039).
	Identity valueorigin.IdentityPlace
}

// ObserverSample is one live observer's latest reading of one instance of a
// key on an owner, a line of EffectiveMetric.Observers and of
// PropertyReconciliation.Observers.
type ObserverSample struct {
	Instance string          `json:"instance"`
	Source   string          `json:"source"`
	Value    json.RawMessage `json:"value"`
	TS       time.Time       `json:"ts"`
	// Endpoint is true when the source names an endpoint the owner has
	// itself (not a push sender, not a managing component's fanned value).
	Endpoint bool `json:"endpoint"`
	// ValueOrigin is where that observer's reading came from (#2864).
	ValueOrigin valueorigin.Origin `json:"-"`
}

// MetricInstanceSample is one live instance's latest sample of a metric on an
// owner, a line of EffectiveMetric.Instances.
type MetricInstanceSample struct {
	Instance string          `json:"instance"`
	Source   string          `json:"source"`
	Value    json.RawMessage `json:"value"`
	TS       time.Time       `json:"ts"`
	// Endpoint is true when the instance names an endpoint the owner has
	// now; false for the owner-level series and a push-named instance.
	Endpoint bool `json:"endpoint"`
	// Presence is live, missing or ended (ADR-2877 point 4); a value that is
	// no table's row (the owner's own, a static instance) is live while it is
	// listed. LastObservedAt is when a complete read of its table last saw a
	// table row, MissingSince when one first did not (nil while live); both
	// nil for a value that is no table's row.
	Presence       string     `json:"presence"`
	LastObservedAt *time.Time `json:"last_observed_at"`
	MissingSince   *time.Time `json:"missing_since"`
	// ValueOrigin is where that instance's sample came from (#2864).
	ValueOrigin valueorigin.Origin `json:"-"`
}

// EffectiveMetrics resolves an instance's declared metrics: every metric its
// classifier's contract declares (value = coalesce(the series' latest sample,
// the contract default)), plus any ad-hoc metric the series holds that the
// contract does not declare. Parameterized over the same ownerContracts table
// as EffectiveProperties, so component, system, location, and outpost resolve
// through one code path and cannot drift apart. The instance must be within the
// read scope; an out-of-scope instance is its non-disclosing not-found.
//
// The sample side is an owner-level read over an instanced key (ADR-0456): the
// newest row per metric across every live instance (ts desc, id desc breaking
// same-instant ties; liveInstanceSQL, so a retired observer's frozen reading
// is left out), confined to the provenances that report reality (observed,
// calculated). An intended row is what a command told the device, not what
// the metric is, so it never satisfies the resolution. The row names the
// instance it shows and counts the live instances (#1020).
func (p *PG) EffectiveMetrics(ctx context.Context, ownerKind, ownerID string, read scope.Set) ([]EffectiveMetric, error) {
	oc, ok := ownerContracts[ownerKind]
	if !ok {
		return nil, ErrUnknownOwnerKind
	}
	inScope, err := p.ownerInScope(ctx, p.pool, ownerKind, ownerID, read)
	if err != nil {
		return nil, err
	}
	if !inScope {
		return nil, oc.notFound
	}
	// Resolved once here via ownerArcValueInScope (see EffectiveProperties,
	// the property-lane twin this mirrors exactly): the inst CTEs below
	// used to look the instance row up by name, a CTE that can hold more
	// than one row once a name is no longer unique (#627), silently joining
	// samples from every same-named row into one answer rather than raising
	// an error. The scope-blind ownerArcValue would still leak an
	// out-of-scope row's uuid here even though ownerInScope just passed.
	arc, err := p.ownerArcValueInScope(ctx, p.pool, ownerKind, ownerID, read)
	if err != nil {
		return nil, err
	}

	// The current sample per metric: the latest series row of each
	// perspective (an instance and the source that observed it, ADR-2877) on
	// this owner's arc (latest), the newest live one of each instance (live:
	// liveness depends on the perspective alone, so it is judged once per
	// perspective after the reduction, never once per history row), then the newest per metric
	// (sampled) beside the count and the per-instance list (spread), values
	// rendered to jsonb so the coalesce against the contract default stays in
	// SQL. Shared by both arms; kindParam and transportsParam are the
	// placeholders each arm binds the owner kind and transport names to.
	lane, err := p.metricLane(ctx, p.pool)
	if err != nil {
		return nil, err
	}
	q, args := effectiveMetricsQuery(oc, ownerKind, arc, lane)
	rows, err := p.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("storage: effective metrics %s/%s: %w", ownerKind, ownerID, err)
	}
	defer rows.Close()

	var out []EffectiveMetric
	for rows.Next() {
		var (
			e                EffectiveMetric
			def, sample, val []byte
			instances        []byte
			observers        []byte
			label            *string // NULL when unset
			unit             *string // NULL when the type names none
		)
		if err := rows.Scan(&e.MetricTypeName, &e.MetricTypeID, &label, &e.DataType, &unit, &e.Required,
			&def, &sample, &val, &e.IsSampled, &e.FromContract, &e.SourceRule, &e.SourceRuleID,
			&e.Instance, &e.InstanceCount, &e.MissingCount, &instances, &e.Source, &observers, &e.ObservedAt); err != nil {
			return nil, fmt.Errorf("storage: scan effective metric: %w", err)
		}
		if instances != nil {
			if err := json.Unmarshal(instances, &e.Instances); err != nil {
				return nil, fmt.Errorf("storage: decode effective metric instances: %w", err)
			}
		}
		if observers != nil {
			if err := json.Unmarshal(observers, &e.Observers); err != nil {
				return nil, fmt.Errorf("storage: decode effective metric observers: %w", err)
			}
		}
		if label != nil {
			e.Label = *label
		}
		if unit != nil {
			e.Unit = *unit
		}
		e.DefaultValue = copyRaw(def)
		e.SampleValue = copyRaw(sample)
		e.Value = copyRaw(val)
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	return out, p.fillMetricOrigins(ctx, ownerKind, arc, out)
}

// effectiveMetricsQuery is EffectiveMetrics' statement and its arguments for
// one owner kind's contract tables, its owner's arc and the metric lane.
func effectiveMetricsQuery(oc ownerContract, ownerKind, arc, lane string) (string, []any) {
	kindParam, transportsParam, nativeParam := "$2", "$3", "$4"
	if oc.metricContractTable != "" {
		kindParam, transportsParam, nativeParam = "$3", "$4", "$5"
	}
	sampled := fmt.Sprintf(`
		latest as (
			select distinct on (s.metric_type_id, s.instance, s.record_id, s.upstream_component_id, `+sourceKeySQL("s.source", "s.upstream_component_id")+`)
			       s.metric_type_id, s.instance, s.source, s.upstream_component_id, s.record_id, n.ts, n.id,
			       to_jsonb(n.value) as value,
			       case when s.provenance = 'calculated' and n.source_rule_id is not null then n.source_rule end as source_rule,
			       n.source_rule_id::text as source_rule_id
			from inst
			join metric_series s on s.owner_id = inst.arc and s.owner_kind = %[3]s
			cross join lateral (%[1]s) n
			where s.provenance in ('observed', 'calculated')
			order by s.metric_type_id, s.instance, s.record_id, s.upstream_component_id, `+sourceKeySQL("s.source", "s.upstream_component_id")+`, n.ts desc, n.id desc
		),
		classified as materialized (
			select l.metric_type_id, l.instance, l.source, l.upstream_component_id, l.ts, l.id, l.value, l.source_rule, l.source_rule_id,
			       `+sourceRendered("l")+` as observer,
			       exists (select 1 from endpoint e where %[3]s = 'component' and e.component = inst.arc and e.name = l.instance) as is_endpoint,
			       (%[2]s) as is_live,
			       t.presence as row_presence, t.last_observed_at, t.missing_since
			from latest l cross join inst
			left join lateral (
				select `+presenceSQL("ti", "tr")+` as presence, ti.last_observed_at, ti.missing_since
				from endpoint e
				join table_instance ti on ti.endpoint_id = e.id
				join table_read tr on tr.endpoint_id = ti.endpoint_id and tr.function_name = ti.function_name
				where %[3]s = 'component' and l.upstream_component_id is null and l.instance <> ''
				  and e.component = inst.arc and e.name = l.source and ti.instance = l.instance
				order by (ti.ended_at is null) desc, ti.last_observed_at desc limit 1) t on true
		),
		live as materialized (
			select distinct on (c.metric_type_id, c.instance)
			       c.metric_type_id, c.instance, c.ts, c.id, c.value, c.source_rule, c.source_rule_id, c.observer, c.is_endpoint,
			       '`+PresenceLive+`' as presence, c.last_observed_at, null::timestamptz as missing_since
			from classified c where c.is_live
			order by c.metric_type_id, c.instance, c.ts desc, c.id desc
		),
		held as (
			select distinct on (c.metric_type_id, c.instance)
			       c.metric_type_id, c.instance, c.ts, c.id, c.value, c.source_rule, c.source_rule_id, c.observer, c.is_endpoint,
			       c.row_presence as presence, c.last_observed_at, c.missing_since
			from classified c
			left join live v on v.metric_type_id = c.metric_type_id and v.instance = c.instance
			where not c.is_live and c.row_presence in ('`+PresenceMissing+`', '`+PresenceEnded+`') and v.instance is null
			order by c.metric_type_id, c.instance, (c.row_presence = '`+PresenceMissing+`') desc, c.ts desc, c.id desc
		),
		spread as materialized (
			select metric_type_id,
			       (count(*) filter (where presence = '`+PresenceLive+`'))::int as instance_count,
			       (count(*) filter (where presence = '`+PresenceMissing+`'))::int as missing_count,
			       case when count(*) > 1 or bool_or(presence <> '`+PresenceLive+`') then jsonb_agg(jsonb_build_object('instance', instance, 'source', observer, 'value', value, 'ts', ts,
			           'endpoint', is_endpoint, 'presence', presence, 'last_observed_at', last_observed_at, 'missing_since', missing_since)
			         order by (presence = '`+PresenceLive+`') desc, (presence = '`+PresenceMissing+`') desc, ts desc, id desc) end as instances
			from (select * from live union all select * from held) x group by metric_type_id
		),
		observers as (
			select c.metric_type_id,
			       case when count(*) > count(distinct c.instance) then jsonb_agg(jsonb_build_object('instance', c.instance, 'source', c.observer, 'value', c.value, 'ts', c.ts,
			           'endpoint', c.upstream_component_id is null and exists (select 1 from endpoint e where %[3]s = 'component' and e.component = inst.arc and e.name = c.source))
			         order by c.ts desc, c.id desc) end as observers
			from (select distinct on (l.metric_type_id, l.instance, l.upstream_component_id, `+sourceKeySQL("l.source", "l.upstream_component_id")+`) l.* from classified l
				where l.is_live order by l.metric_type_id, l.instance, l.upstream_component_id, `+sourceKeySQL("l.source", "l.upstream_component_id")+`, l.ts desc, l.id desc) c
			cross join inst group by c.metric_type_id
		),
		sampled as (
			select sp.metric_type_id, n.value, n.ts, n.source_rule, n.source_rule_id, n.instance, n.observer,
			       sp.instance_count, sp.missing_count, sp.instances, ob.observers
			from spread sp
			left join observers ob on ob.metric_type_id = sp.metric_type_id
			left join (select distinct on (l.metric_type_id)
			       l.metric_type_id, l.value, l.ts, l.source_rule, l.source_rule_id, l.instance, l.observer
			from live l
			order by l.metric_type_id, l.ts desc, l.id desc) n on n.metric_type_id = sp.metric_type_id
		)`, metricNewestSQL("s.id", lane), liveInstanceSQL("l.instance", "l.source", "l.upstream_component_id", "l.record_id", "l.ts", kindParam, "inst.arc", transportsParam, "(select mt.name from metric_type mt where mt.id = l.metric_type_id)", nativeParam), kindParam)

	var q string
	if oc.metricContractTable == "" {
		// The ad-hoc arm alone when the owner kind has no classifier to inherit
		// from: every series the instance's arc holds.
		q = fmt.Sprintf(`
		with inst as (select %[3]s as arc from %[1]s where %[3]s = $1), %[2]s
		select mt.name as metric_type_name, mt.id as metric_type_id, mt.label, mt.data_type, mt.unit, false as required,
		       null::jsonb as default_value,
		       s.value as sample_value,
		       s.value as effective_value,
		       (s.value is not null) as is_sampled,
		       false as from_contract,
		       coalesce(s.source_rule, ''), coalesce(s.source_rule_id, ''),
		       coalesce(s.instance, ''), coalesce(s.instance_count, 0), coalesce(s.missing_count, 0), s.instances, coalesce(s.observer, ''), s.observers, s.ts
		from sampled s
		join metric_type mt on mt.id = s.metric_type_id
		order by 1`,
			oc.instanceTable, sampled, oc.arcMatch)
	} else {
		q = fmt.Sprintf(`
		with inst as (
			select %[6]s as arc, %[2]s as classifier from %[1]s where %[6]s = $1
		), %[5]s
		-- The contract arm: what the instance's classifier declares, resolved
		-- against the series' latest sample.
		select mt.name as metric_type_name, mt.id as metric_type_id, mt.label, mt.data_type, mt.unit, c.required,
		       `+contractDefaultSQL("mt")+`,
		       s.value as sample_value,
		       coalesce(s.value, `+contractDefaultSQL("mt")+`) as effective_value,
		       (s.value is not null) as is_sampled,
		       true as from_contract,
		       coalesce(s.source_rule, ''), coalesce(s.source_rule_id, ''),
		       coalesce(s.instance, ''), coalesce(s.instance_count, 0), coalesce(s.missing_count, 0), s.instances, coalesce(s.observer, ''), s.observers, s.ts
		from inst
		join %[3]s c on c.%[4]s = inst.classifier
		join metric_type mt on mt.id = c.metric_type_id
		left join sampled s on s.metric_type_id = c.metric_type_id
		union all
		-- The ad-hoc arm: series landing directly on the instance for metrics the
		-- contract does not declare.
		select mt.name, mt.id, mt.label, mt.data_type, mt.unit, false,
		       null::jsonb,
		       s.value, s.value, (s.value is not null), false, coalesce(s.source_rule, ''), coalesce(s.source_rule_id, ''),
		       coalesce(s.instance, ''), coalesce(s.instance_count, 0), coalesce(s.missing_count, 0), s.instances, coalesce(s.observer, ''), s.observers, s.ts
		from inst
		cross join sampled s
		join metric_type mt on mt.id = s.metric_type_id
		where not exists (
			select 1 from %[3]s c
			where c.%[4]s = inst.classifier and c.metric_type_id = s.metric_type_id
		)
		order by 1`,
			oc.instanceTable, oc.classifierCol, oc.metricContractTable, oc.contractKeyCol, sampled, oc.arcMatch)
	}

	args := []any{arc}
	if oc.metricContractTable != "" {
		args = append(args, writerclass.ReservedNames())
	}
	args = append(args, ownerKind, transportNames(), nativeKeys())
	return q, args
}
