package storage

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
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
	// Source names who observed the shown sample (ADR-2877): the endpoint
	// whose task collected it, a push sender, a fanned value's
	// <conduit>/<endpoint>; "" for a calculated sample and when nothing is
	// sampled. Two observers of one instance read as its newest (#2885).
	Source string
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
			label            *string // NULL when unset
			unit             *string // NULL when the type names none
		)
		if err := rows.Scan(&e.MetricTypeName, &e.MetricTypeID, &label, &e.DataType, &unit, &e.Required,
			&def, &sample, &val, &e.IsSampled, &e.FromContract, &e.SourceRule, &e.SourceRuleID,
			&e.Instance, &e.InstanceCount, &instances, &e.Source); err != nil {
			return nil, fmt.Errorf("storage: scan effective metric: %w", err)
		}
		if instances != nil {
			if err := json.Unmarshal(instances, &e.Instances); err != nil {
				return nil, fmt.Errorf("storage: decode effective metric instances: %w", err)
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
	return out, rows.Err()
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
			select distinct on (s.metric_type_id, s.instance, s.source_conduit_id, `+observerKeySQL("s.source", "s.source_conduit_id")+`)
			       s.metric_type_id, s.instance, s.source, s.source_conduit_id, n.ts, n.id,
			       to_jsonb(n.value) as value,
			       case when s.provenance = 'calculated' and n.source_rule_id is not null then n.source_rule end as source_rule,
			       n.source_rule_id::text as source_rule_id
			from inst
			join metric_series s on s.owner_id = inst.arc and s.owner_kind = %[3]s
			cross join lateral (%[1]s) n
			where s.provenance in ('observed', 'calculated')
			order by s.metric_type_id, s.instance, s.source_conduit_id, `+observerKeySQL("s.source", "s.source_conduit_id")+`, n.ts desc, n.id desc
		),
		live as (
			select distinct on (l.metric_type_id, l.instance) l.*, `+sourceRendered("l")+` as observer,
			       exists (select 1 from endpoint e where %[3]s = 'component' and e.component = inst.arc and e.name = l.instance) as is_endpoint
			from latest l cross join inst
			where %[2]s
			order by l.metric_type_id, l.instance, l.ts desc, l.id desc
		),
		spread as materialized (
			select metric_type_id, count(*)::int as instance_count,
			       case when count(*) > 1 then jsonb_agg(jsonb_build_object('instance', instance, 'source', observer, 'value', value, 'ts', ts, 'endpoint', is_endpoint) order by ts desc, id desc) end as instances
			from live group by metric_type_id
		),
		sampled as (
			select n.metric_type_id, n.value, n.source_rule, n.source_rule_id, n.instance, n.observer,
			       sp.instance_count, sp.instances
			from (select distinct on (l.metric_type_id)
			       l.metric_type_id, l.value, l.source_rule, l.source_rule_id, l.instance, l.observer
			from live l
			order by l.metric_type_id, l.ts desc, l.id desc) n
			join spread sp on sp.metric_type_id = n.metric_type_id
		)`, metricNewestSQL("s.id", lane), liveInstanceSQL("l.instance", "l.source", "l.source_conduit_id", kindParam, "inst.arc", transportsParam, "(select mt.name from metric_type mt where mt.id = l.metric_type_id)", nativeParam), kindParam)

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
		       true as is_sampled,
		       false as from_contract,
		       coalesce(s.source_rule, ''), coalesce(s.source_rule_id, ''),
		       coalesce(s.instance, ''), coalesce(s.instance_count, 0), s.instances, coalesce(s.observer, '')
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
		       coalesce(s.instance, ''), coalesce(s.instance_count, 0), s.instances, coalesce(s.observer, '')
		from inst
		join %[3]s c on c.%[4]s = inst.classifier
		join metric_type mt on mt.id = c.metric_type_id
		left join sampled s on s.metric_type_id = c.metric_type_id
		union all
		-- The ad-hoc arm: series landing directly on the instance for metrics the
		-- contract does not declare.
		select mt.name, mt.id, mt.label, mt.data_type, mt.unit, false,
		       null::jsonb,
		       s.value, s.value, true, false, coalesce(s.source_rule, ''), coalesce(s.source_rule_id, ''),
		       coalesce(s.instance, ''), coalesce(s.instance_count, 0), s.instances, coalesce(s.observer, '')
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
