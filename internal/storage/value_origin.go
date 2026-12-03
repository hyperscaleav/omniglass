package storage

import (
	"context"
	"fmt"
	"strings"

	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/hyperscaleav/omniglass/internal/valueorigin"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

// Value origins (#2864): every read that returns a value (a metric's or a
// property's current sample, an instance, an event) says where it came from,
// worked out here from the sample's source and the catalog, never re-derived by
// a client. The pure answer is internal/valueorigin; this file loads what it
// reads: the owner's own endpoints and the conduits its values name, each with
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

// conduitSources is the conduit names the rendered sources of a read name
// ("<conduit>/<endpoint>"), each once.
func conduitSources(sources []string) []string {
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
// (a component's) and the conduits among sources, with theirs. A metrics,
// properties or instances owner is a resolved, scope-checked arc; a system's
// events list also loads its members', whose driver and function names then
// ride beside the source and message the route already shows (system:read);
// a conduit is named whatever its scope, and the API withholds its detail
// from a caller who cannot read it (valueorigin.Origin.Restrict).
func (p *PG) originLookup(ctx context.Context, q querier, ownerKind, arc string, sources []string) (valueorigin.Lookup, error) {
	lk := valueorigin.Lookup{Endpoints: map[string]valueorigin.Endpoint{}, Conduits: map[string]valueorigin.Conduit{}, Transports: transportNames()}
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
	names := conduitSources(sources)
	if len(names) == 0 {
		return lk, nil
	}
	// A conduit this owner is bound to wins a name two components share.
	rows, err := q.Query(ctx, `select c.id::text, c.name, coalesce(e.name, ''), coalesce(e.transport, ''), coalesce(d.name, ''), d.spec,
			exists (select 1 from identity_binding b where b.conduit_id = c.id and (b.component_id = $2::uuid or b.system_id = $2::uuid)) as bound
		from component c
		left join endpoint e on e.component = c.id
		left join driver d on d.id = e.driver_id
		where c.name = any($1::text[])
		order by bound desc, c.id`, names, arc)
	if err != nil {
		return lk, fmt.Errorf("storage: origin conduits of %s: %w", arc, err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, name, epName, transport, drv string
		var spec []byte
		var bound bool
		if err := rows.Scan(&id, &name, &epName, &transport, &drv, &spec, &bound); err != nil {
			return lk, fmt.Errorf("storage: scan origin conduit: %w", err)
		}
		c, ok := lk.Conduits[name]
		if !ok {
			c = valueorigin.Conduit{ID: id, Name: name, Endpoints: map[string]valueorigin.Endpoint{}}
		}
		if c.ID != id {
			continue // the bound conduit of that name came first
		}
		if epName != "" {
			c.Endpoints[epName] = valueorigin.Endpoint{Name: epName, Transport: transport, Driver: drv, Spec: parseEndpointSpec(spec)}
		}
		lk.Conduits[name] = c
	}
	return lk, rows.Err()
}

// eventOrigin is where an occurrence came from: a rule that derived it, a
// command that caused it, a schedule that raised it, else the observer that
// caught it. An event names its observer in source (the endpoint, or
// <conduit>/<endpoint> when fanned); a source that is no endpoint of the owner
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
// conduits; a contract default standing in says so; a metric with no value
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
	return nil
}

// fillPropertyOrigins stamps each effective property with where its standing
// value came from (declared, calculated or the contract default), and its
// reconciliation's observed value (and each of that value's observers) with
// where it was observed. A property with no standing value carries no origin of
// its own: an observed value's origin sits on the reconciliation, where the
// value is (#2864).
func (p *PG) fillPropertyOrigins(ctx context.Context, ownerKind, arc string, es []EffectiveProperty) error {
	var sources []string
	for _, e := range es {
		if r := e.Reconciliation; r != nil {
			sources = append(sources, r.IsSource)
			for _, o := range r.Observers {
				sources = append(sources, o.Source)
			}
		}
	}
	lk, err := p.originLookup(ctx, p.pool, ownerKind, arc, sources)
	if err != nil {
		return err
	}
	var timed []string // the components whose polls time an observed value
	for i := range es {
		e := &es[i]
		class := keyClassOf(e.PropertyTypeName)
		if r := e.Reconciliation; r != nil {
			if r.Is != nil {
				r.IsOrigin = lk.Observed(e.PropertyTypeName, r.IsSource, r.IsInstance, class)
			}
			for j := range r.Observers {
				r.Observers[j].ValueOrigin = lk.Observed(e.PropertyTypeName, r.Observers[j].Source, r.Observers[j].Instance, class)
			}
		}
		if r := e.Reconciliation; r != nil && r.Is != nil {
			if c := readComponent(r.IsOrigin, ownerKind, arc); c != "" {
				timed = append(timed, c)
			}
		}
		switch {
		case e.IsSet:
			e.ValueOrigin = valueorigin.Declared()
		case e.SourceRuleID != "":
			e.ValueOrigin = valueorigin.Calculated(e.SourceRule, e.SourceRuleID)
		case len(e.DefaultValue) > 0 && string(e.DefaultValue) != "null":
			e.ValueOrigin = valueorigin.Default()
		}
	}
	return p.fillPropertyObserved(ctx, ownerKind, arc, es, timed)
}

// fillPropertyObserved stamps each property whose observed value a poll or a
// probe read with when that poll last completed a read (#3091): the property
// is stored only on a change, so its sample's time is when it last changed,
// and this is when it was last seen. One read, and none when no observed
// value is a poll's or a probe's.
func (p *PG) fillPropertyObserved(ctx context.Context, ownerKind, arc string, es []EffectiveProperty, components []string) error {
	if len(components) == 0 {
		return nil
	}
	rs, err := loadPollReads(ctx, p.pool, components)
	if err != nil {
		return err
	}
	reads := readsOf(rs)
	for i := range es {
		if r := es[i].Reconciliation; r != nil && r.Is != nil {
			es[i].ObservedAt = reads.observedAt(r.IsOrigin, readComponent(r.IsOrigin, ownerKind, arc), r.IsInstance)
		}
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
