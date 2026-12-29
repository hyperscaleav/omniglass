package storage

import (
	"context"
	"fmt"
	"strings"

	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/valueorigin"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

// Value origins (#2864): every read that returns a value (a metric's or a
// property's current sample, an instance, an event) says where it came from,
// worked out here from the sample's source and the catalog, never re-derived by
// a client. The pure answer is internal/valueorigin; this file loads what it
// reads: the owner's own endpoints and the managing components its values name, each with
// the driver spec that says which poll or listener emits a key.

// keyClassOf is a key's writer class as the origin reads it: a reserved key's
// class by name, else collected (a calc rule's output is told apart by its
// sample's rule, not here).
func keyClassOf(key string) writerclass.Class {
	if c, ok := writerclass.Reserved(key); ok {
		return c
	}
	return writerclass.Collected
}

// observerSources is the managing component names the rendered sources of a read name
// ("<component>/<endpoint>"), each once.
func observerSources(sources []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range sources {
		if name, _, ok := strings.Cut(s, "/"); ok && name != "" && !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	return out
}

// parseEndpointSpec is a driver spec as an endpoint's origin reads it; a
// spec that does not parse reads as none, since the origin then names the
// endpoint and no function.
func parseEndpointSpec(raw []byte) *driver.Spec {
	if len(raw) == 0 {
		return nil
	}
	s, err := driver.Parse(raw)
	if err != nil {
		return nil
	}
	return s
}

// originLookup loads what an owner's values can name: its own endpoints
// (a component's) and the managing components among sources, with theirs. A metrics,
// properties or instances owner is a resolved, scope-checked arc; a system's
// events list also loads its members', whose driver and function names then
// ride beside the source and message the route already shows (system:read);
// a managing component is named whatever its scope, and the API withholds its detail
// from a caller who cannot read it (valueorigin.Origin.Restrict).
func (p *PG) originLookup(ctx context.Context, q querier, ownerKind, arc string, sources []string) (valueorigin.Lookup, error) {
	lk := valueorigin.Lookup{Endpoints: map[string]valueorigin.Endpoint{}, Managers: map[string]valueorigin.Manager{}, Transports: transportNames()}
	if ownerKind == "component" {
		rows, err := q.Query(ctx, `select e.name, e.transport, coalesce(d.name, ''), d.spec
			from endpoint e left join driver d on d.id = e.driver_id where e.component = $1::uuid`, arc)
		if err != nil {
			return lk, fmt.Errorf("storage: origin endpoints of %s: %w", arc, err)
		}
		for rows.Next() {
			var name, transport, drv string
			var spec []byte
			if err := rows.Scan(&name, &transport, &drv, &spec); err != nil {
				rows.Close()
				return lk, fmt.Errorf("storage: scan origin endpoint: %w", err)
			}
			lk.Endpoints[name] = valueorigin.Endpoint{Name: name, Transport: transport, Driver: drv, Spec: parseEndpointSpec(spec)}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return lk, err
		}
	}
	names := observerSources(sources)
	if len(names) == 0 {
		return lk, nil
	}
	// Of two components that share a name, the one related to this owner
	// wins, then one that was before: a past value keeps naming it after the
	// relationship ends. How it relates (#3633) is the type of that row, a
	// live one first; a component with no row to this owner (a system's
	// value read off a member it manages) reads by the rows it has anywhere,
	// and one with none by managed by (valueorigin.Origin.Through). Of two
	// types on one pair, manages wins: the row a value came through is not
	// kept on the value.
	rows, err := q.Query(ctx, `select c.id::text, c.name, coalesce(c.label, ''), coalesce(e.name, ''), coalesce(e.transport, ''), coalesce(d.name, ''), d.spec,
			coalesce(own.rank, 0) as related, coalesce(own.relationship_type, `+upstreamTypeSQL("c.id")+`, '')
		from component c
		left join lateral (select case when r.ended_at is null then 2 else 1 end as rank, r.relationship_type from `+recordRows+` r
			where r.upstream_component_id = c.id and (r.downstream_component_id = $2::uuid or r.downstream_system_id = $2::uuid)
			order by r.ended_at is null desc, r.relationship_type limit 1) own on true
		left join endpoint e on e.component = c.id
		left join driver d on d.id = e.driver_id
		where c.name = any($1::text[])
		order by related desc, c.id`, names, arc)
	if err != nil {
		return lk, fmt.Errorf("storage: origin upstream components of %s: %w", arc, err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, name, label, epName, transport, drv, through string
		var spec []byte
		var related int
		if err := rows.Scan(&id, &name, &label, &epName, &transport, &drv, &spec, &related, &through); err != nil {
			return lk, fmt.Errorf("storage: scan origin upstream component: %w", err)
		}
		c, ok := lk.Managers[name]
		if !ok {
			c = valueorigin.Manager{ID: id, Name: name, Label: label, Through: through, Endpoints: map[string]valueorigin.Endpoint{}}
		}
		if c.ID != id {
			continue // the one related to this owner came first
		}
		if epName != "" {
			c.Endpoints[epName] = valueorigin.Endpoint{Name: epName, Transport: transport, Driver: drv, Spec: parseEndpointSpec(spec)}
		}
		lk.Managers[name] = c
	}
	return lk, rows.Err()
}

// eventOrigin is where an occurrence came from: a rule that derived it, a
// command that caused it, a schedule that raised it, else the observer that
// caught it. An event names its observer in source (the endpoint, or
// <component>/<endpoint> when fanned); a source that is no endpoint of the owner
// falls back to the instance, the series discriminator an endpoint's own
// events carry.
func eventOrigin(lk valueorigin.Lookup, e Event) valueorigin.Origin {
	switch e.Origin {
	case "derived":
		id := ""
		if e.DerivedByRuleID != nil {
			id = *e.DerivedByRuleID
		}
		return valueorigin.DerivedByRule(e.DerivedByRule, id)
	case "caused":
		if e.Source == handAlarmSource {
			return valueorigin.OfKind(valueorigin.KindByHand)
		}
		return valueorigin.OfKind(valueorigin.KindCommanded)
	case "scheduled":
		return valueorigin.OfKind(valueorigin.KindScheduled)
	}
	src := e.Source
	if _, ok := lk.Endpoints[src]; !ok && !strings.Contains(src, "/") && e.Instance != "" {
		if _, ok := lk.Endpoints[e.Instance]; ok {
			src = e.Instance
		}
	}
	return lk.Observed(e.Key, src, e.Instance, keyClassOf(e.Key))
}

// fillMetricOrigins stamps each effective metric, and each of its instances
// and observers, with where its sample came from. A calculated sample names
// its rule and so does every instance of that key (a calc rule is its key's
// only writer); an observed one is read against the owner's endpoints and
// managing components; a contract default standing in says so; a metric with no value
// says nothing.
func (p *PG) fillMetricOrigins(ctx context.Context, ownerKind, arc string, ms []EffectiveMetric) error {
	var sources []string
	for _, m := range ms {
		sources = append(sources, m.Source)
		for _, i := range m.Instances {
			sources = append(sources, i.Source)
		}
		for _, o := range m.Observers {
			sources = append(sources, o.Source)
		}
	}
	lk, err := p.originLookup(ctx, p.pool, ownerKind, arc, sources)
	if err != nil {
		return err
	}
	for i := range ms {
		m := &ms[i]
		if ownerKind == "component" {
			m.Identity = lk.IdentityPlace(m.MetricTypeName)
		}
		class := keyClassOf(m.MetricTypeName)
		observed := func(source, instance string) valueorigin.Origin {
			if m.SourceRuleID != "" {
				return valueorigin.Calculated(m.SourceRule, m.SourceRuleID)
			}
			return lk.Observed(m.MetricTypeName, source, instance, class)
		}
		switch {
		case m.IsSampled:
			m.ValueOrigin = observed(m.Source, m.Instance)
		case len(m.Value) > 0:
			m.ValueOrigin = valueorigin.Default()
		}
		for j := range m.Instances {
			m.Instances[j].ValueOrigin = observed(m.Instances[j].Source, m.Instances[j].Instance)
		}
		for j := range m.Observers {
			m.Observers[j].ValueOrigin = observed(m.Observers[j].Source, m.Observers[j].Instance)
		}
	}
	var refs []calcValueRef
	for _, x := range ms {
		if x.SourceRuleID != "" {
			refs = append(refs, calcValueRef{x.SourceRuleID, x.MetricTypeID})
		}
	}
	standing, err := p.calcStandings(ctx, ownerKind, arc, rules.LaneMetric, refs)
	if err != nil {
		return err
	}
	for i := range ms {
		ms[i].Calc = standing[calcValueRef{ms[i].SourceRuleID, ms[i].MetricTypeID}]
	}
	return nil
}

// fillPropertyOrigins stamps each effective property with where its standing
// value came from (declared, calculated, observed or the contract default), and
// its reconciliation's observed value (and each of that value's observers) with
// where it was observed. A contract property the owner has not set takes the
// observed value as its standing value, in front of the default (#3343), so
// nothing says it was never reported once a poll has read it. A property no
// contract declares keeps no standing value when it is only observed: its value
// and origin sit on the reconciliation (#2864).
func (p *PG) fillPropertyOrigins(ctx context.Context, ownerKind, arc string, es []EffectiveProperty) error {
	var sources []string
	for _, e := range es {
		if r := e.Reconciliation; r != nil {
			sources = append(sources, r.IsSource)
			if r.Whole != nil {
				sources = append(sources, r.Whole.source)
			}
			for _, o := range r.Observers {
				sources = append(sources, o.Source)
			}
		}
	}
	lk, err := p.originLookup(ctx, p.pool, ownerKind, arc, sources)
	if err != nil {
		return err
	}
	for i := range es {
		e := &es[i]
		if ownerKind == "component" {
			e.Identity = lk.IdentityPlace(e.PropertyTypeName)
		}
		class := keyClassOf(e.PropertyTypeName)
		if r := e.Reconciliation; r != nil {
			if r.Is != nil {
				r.IsOrigin = lk.Observed(e.PropertyTypeName, r.IsSource, r.IsInstance, class)
			}
			if w := r.Whole; w != nil {
				w.Origin = lk.Observed(e.PropertyTypeName, w.source, w.instance, class)
			}
			for j := range r.Observers {
				r.Observers[j].ValueOrigin = lk.Observed(e.PropertyTypeName, r.Observers[j].Source, r.Observers[j].Instance, class)
			}
		}
		if r := e.Reconciliation; r != nil && r.Is != nil {
			e.ObservedAt = r.IsObservedAt // #3091
		}
		switch {
		case e.IsSet:
			e.ValueOrigin = valueorigin.Declared()
		case e.SourceRuleID != "":
			e.ValueOrigin = valueorigin.Calculated(e.SourceRule, e.SourceRuleID)
		case e.FromContract && e.Reconciliation != nil && e.Reconciliation.Is != nil:
			e.Value, e.ValueOrigin = e.Reconciliation.Is, e.Reconciliation.IsOrigin
		case len(e.DefaultValue) > 0 && string(e.DefaultValue) != "null":
			e.ValueOrigin = valueorigin.Default()
		}
	}
	var refs []calcValueRef
	for _, x := range es {
		if x.SourceRuleID != "" {
			refs = append(refs, calcValueRef{x.SourceRuleID, x.PropertyTypeID})
		}
	}
	standing, err := p.calcStandings(ctx, ownerKind, arc, rules.LaneProperty, refs)
	if err != nil {
		return err
	}
	for i := range es {
		es[i].Calc = standing[calcValueRef{es[i].SourceRuleID, es[i].PropertyTypeID}]
	}
	return nil
}

// fillEventOrigins stamps each occurrence with where it came from, one lookup
// per owner the list names (a system's list mixes its members').
func (p *PG) fillEventOrigins(ctx context.Context, defaultKind, defaultArc string, evs []Event) error {
	type owner struct{ kind, arc string }
	byOwner := map[owner][]int{}
	for i, e := range evs {
		o := owner{kind: e.OwnerKind, arc: e.OwnerID}
		if o.arc == "" {
			o = owner{kind: defaultKind, arc: defaultArc}
		}
		byOwner[o] = append(byOwner[o], i)
	}
	for o, idx := range byOwner {
		sources := make([]string, 0, len(idx))
		for _, i := range idx {
			sources = append(sources, evs[i].Source)
		}
		lk, err := p.originLookup(ctx, p.pool, o.kind, o.arc, sources)
		if err != nil {
			return err
		}
		for _, i := range idx {
			evs[i].ValueOrigin = eventOrigin(lk, evs[i])
		}
	}
	return nil
}

// fillInstanceOrigins stamps each instance of a component's keys with where
// its shown value came from. A table's row names the poll that read its table
// exactly; any other instance is read against the driver's emits.
func (p *PG) fillInstanceOrigins(ctx context.Context, arc string, keys []KeyInstances) error {
	var sources []string
	for _, k := range keys {
		for _, in := range k.Instances {
			sources = append(sources, in.Source)
		}
	}
	lk, err := p.originLookup(ctx, p.pool, "component", arc, sources)
	if err != nil {
		return err
	}
	for i := range keys {
		k := &keys[i]
		class := keyClassOf(k.Key)
		for j := range k.Instances {
			in := &k.Instances[j]
			o := lk.Observed(k.Key, in.Source, in.Instance, class)
			if in.TablePoll != "" && (o.Kind == valueorigin.KindPolled || o.Kind == valueorigin.KindCollected) {
				o.Kind, o.Polls = valueorigin.KindPolled, []string{in.TablePoll}
			}
			in.ValueOrigin = o
		}
	}
	return nil
}
