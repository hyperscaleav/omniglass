package storage

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"slices"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/capacity"
	"github.com/hyperscaleav/omniglass/internal/capacity/catalogread"
	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/transport"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

// CatalogStructure reads the install's catalog as the capacity estimator
// reads it (#3619), every rate left zero: an install's products declare
// none, and its rates are read from what it measures or from the bench's
// bounds (capacity.FillRates).
//
//   - Standards are those at least one system is built to, the platform's
//     own left out. A slot's count of a product is how many of it fill the
//     slot per system, on average, rounded; a member in no slot is a slot
//     with no name. Quorums are the standard's.
//   - A standard's rules are the rules bound to it, each with the standard
//     binding's overrides, compiled against its slots.
//   - Component rules are the enabled rules, each naming the products and
//     transports it is bound to and not switched off for, with each
//     binding's overrides (boundComponentRules). A binding on one component
//     is not read.
//   - Calc rules are the enabled system calc rules that are bound.
//   - Platform rules are the enabled rules bound at the platform.
//   - Endpoints are the probe keys a component rule bound to a transport
//     reads, each with the share of the standards' members that carry an
//     endpoint on a bound transport that lands it.
//   - Products are those that fill the standards, with the keys their
//     drivers' polls report, and the server and outpost products with the
//     keys the platform lands on them. Platform counts the servers and
//     outposts.
//
// The read is deployment-wide, like CapacityInputs: the route checks the
// caller before it asks.
func (p *PG) CatalogStructure(ctx context.Context) (capacity.CatalogSnapshot, error) {
	var snap capacity.CatalogSnapshot
	props, metrics, err := keyCatalog(ctx, p.pool)
	if err != nil {
		return snap, err
	}
	lane := func(k string) string { _, ok := props[k]; return catalogread.Lane(ok, metrics[k]) }

	stds, err := p.catalogStandards(ctx)
	if err != nil {
		return snap, err
	}
	if snap.ComponentRules, err = p.catalogComponentRules(ctx); err != nil {
		return snap, err
	}
	all := scope.Set{All: true}
	srules, err := p.ListSystemEventRules(ctx, all)
	if err != nil {
		return snap, err
	}
	byID := map[string]SystemEventRule{}
	for _, r := range srules {
		byID[r.ID] = r
	}
	binds, err := p.catalogSystemBindings(ctx)
	if err != nil {
		return snap, err
	}
	spec := rules.StandardEnvSpec{Property: func(k string) (string, bool) { dt, ok := props[k]; return dt, ok }, Metric: func(k string) bool { return metrics[k] }}
	for i := range stds {
		st := &stds[i]
		sp := spec
		sp.Slots = st.slotNames
		for _, b := range binds {
			r, ok := byID[b.RuleID]
			if !ok || b.Point != bindStandard || b.StandardID != st.id {
				continue
			}
			e, on := withStandardOverrides(r, b.Overrides)
			if !on {
				continue
			}
			sr, err := catalogread.StandardRule(sp, e.Name, e.FireCriteria, e.ClearCriteria, e.FireSustain.Seconds(), e.ClearSustain.Seconds(),
				func(slot string) string { return st.expected[slot] })
			if err != nil {
				// The evaluator skips a rule that does not compile on the
				// standard's slots; so does the estimate.
				continue
			}
			st.snap.Rules = append(st.snap.Rules, sr)
		}
		snap.Standards = append(snap.Standards, st.snap)
	}
	seen := map[string]bool{}
	for _, b := range binds {
		r, ok := byID[b.RuleID]
		if !ok || b.Point != bindPlatform || seen[r.ID] {
			continue
		}
		e, on := withStandardOverrides(r, b.Overrides)
		if !on {
			continue
		}
		seen[r.ID] = true
		snap.PlatformRules = append(snap.PlatformRules, catalogread.PlatformRule(e.Name, e.FireCriteria))
	}
	if snap.CalcRules, err = p.catalogCalcRules(ctx); err != nil {
		return snap, err
	}
	if snap.Endpoints, err = p.catalogEndpoints(ctx, snap.ComponentRules, lane); err != nil {
		return snap, err
	}

	var names []string
	for _, s := range snap.Standards {
		for _, sl := range s.Slots {
			if !slices.Contains(names, sl.Product) {
				names = append(names, sl.Product)
			}
		}
	}
	if snap.Products, err = p.catalogProducts(ctx, names, lane); err != nil {
		return snap, err
	}
	keys := func(name string, ks []string) capacity.SnapshotProduct {
		sp := capacity.SnapshotProduct{Name: name}
		for _, k := range ks {
			sp.Keys = append(sp.Keys, capacity.SnapshotKey{Key: k, Lane: lane(k)})
		}
		return sp
	}
	snap.Products = append(snap.Products, keys(ServerProductName, writerclass.ServerComponentKeys()), keys(OutpostProductName, writerclass.OutpostComponentKeys()))
	var servers, outposts int
	if err := p.pool.QueryRow(ctx, `select
		(select count(*) from component c join product_in_effect() p on p.id = c.product_id where p.name = $1),
		(select count(*) from outpost)`, ServerProductName).Scan(&servers, &outposts); err != nil {
		return snap, fmt.Errorf("storage: catalog platform: %w", err)
	}
	snap.Platform = capacity.SnapshotStandard{Name: "platform", Slots: []capacity.SnapshotSlot{
		{Product: ServerProductName, Count: servers}, {Product: OutpostProductName, Count: outposts}}}
	return snap, nil
}

// keyCatalog is the property types in effect, by name to data type, and the
// metric types in effect.
func keyCatalog(ctx context.Context, q querier) (map[string]string, map[string]bool, error) {
	props, metrics := map[string]string{}, map[string]bool{}
	rows, err := q.Query(ctx, `select name, data_type from property_type_in_effect() property_type`)
	if err != nil {
		return nil, nil, fmt.Errorf("storage: property catalog: %w", err)
	}
	for rows.Next() {
		var n, dt string
		if err := rows.Scan(&n, &dt); err != nil {
			rows.Close()
			return nil, nil, err
		}
		props[n] = dt
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	rows, err = q.Query(ctx, `select name from metric_type_in_effect() metric_type`)
	if err != nil {
		return nil, nil, fmt.Errorf("storage: metric catalog: %w", err)
	}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			rows.Close()
			return nil, nil, err
		}
		metrics[n] = true
	}
	rows.Close()
	return props, metrics, rows.Err()
}

// catalogStandard is a standard in use as it is read: its id, its slots'
// names and expected inputs, and the snapshot so far.
type catalogStandard struct {
	id        string
	slotNames []string
	expected  map[string]string
	snap      capacity.SnapshotStandard
}

// catalogStandards are the standards in use, by name, each with its slots
// filled as its systems fill them on average.
func (p *PG) catalogStandards(ctx context.Context) ([]catalogStandard, error) {
	rows, err := p.pool.Query(ctx, `
		select st.id::text, st.name, count(s.id)
		from standard st join system s on s.standard_id = st.id
		left join system_type t on t.id = s.system_type_id
		where t.id is null or not (t.namespace = 'builtin' and t.name = $1)
		group by st.id, st.name order by st.name`, platformTypeName)
	if err != nil {
		return nil, fmt.Errorf("storage: catalog standards: %w", err)
	}
	type in struct {
		id, name string
		systems  int
	}
	ins, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (in, error) {
		var v in
		return v, r.Scan(&v.id, &v.name, &v.systems)
	})
	if err != nil {
		return nil, fmt.Errorf("storage: catalog standards: %w", err)
	}
	out := make([]catalogStandard, 0, len(ins))
	for _, st := range ins {
		cs := catalogStandard{id: st.id, expected: map[string]string{}, snap: capacity.SnapshotStandard{Name: st.name}}
		quorum := map[string]int{}
		rows, err := p.pool.Query(ctx, `select name, quorum, coalesce(expected_input, '') from system_slot
			where owner_kind = 'standard' and standard_id = $1::uuid order by name`, st.id)
		if err != nil {
			return nil, fmt.Errorf("storage: catalog slots of %s: %w", st.name, err)
		}
		for rows.Next() {
			var name, exp string
			var q int
			if err := rows.Scan(&name, &q, &exp); err != nil {
				rows.Close()
				return nil, err
			}
			cs.slotNames = append(cs.slotNames, name)
			quorum[name], cs.expected[name] = q, exp
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
		// Each system's components by the slot they fill ("" for a member in
		// none) and product.
		rows, err = p.pool.Query(ctx, `
			select coalesce(r.name, ''), p.name, count(*)
			from system s
			join membership_relationship m on m.downstream_system_id = s.id and m.ended_at is null and m.upstream_component_id is not null
			join component c on c.id = m.upstream_component_id
			join product p on p.id = c.product_id
			left join slot_fill f on f.membership_relationship_id = m.id and f.system_id = s.id
			left join system_slot r on r.id = f.slot_id
			where s.standard_id = $1::uuid
			group by 1, 2 order by 1, 2`, st.id)
		if err != nil {
			return nil, fmt.Errorf("storage: catalog fills of %s: %w", st.name, err)
		}
		for rows.Next() {
			var slot, product string
			var n int
			if err := rows.Scan(&slot, &product, &n); err != nil {
				rows.Close()
				return nil, err
			}
			count := int(math.Round(float64(n) / float64(st.systems)))
			if count == 0 {
				continue
			}
			cs.snap.Slots = append(cs.snap.Slots, capacity.SnapshotSlot{Name: slot, Product: product, Count: count, Quorum: quorum[slot]})
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
		out = append(out, cs)
	}
	return out, nil
}

// catalogSystemBinding is a system event rule's binding at the platform or a
// standard, with its overrides.
type catalogSystemBinding struct {
	RuleID     string
	Point      string
	StandardID string
	Overrides  SystemEventRuleOverrides
}

// catalogSystemBindings are the system event rules' bindings at the platform
// or a standard. A binding to one system (system_id set), and so its
// overrides, is not read: a system rule bound to one system is not priced
// yet (#4221).
func (p *PG) catalogSystemBindings(ctx context.Context) ([]catalogSystemBinding, error) {
	rows, err := p.pool.Query(ctx, `select rule_id::text, case when platform then 'platform' else 'standard' end, coalesce(standard_id::text, ''),
		enabled, fire_criteria, clear_criteria, fire_sustain, clear_sustain
		from system_event_rule_binding where platform or standard_id is not null order by id`)
	if err != nil {
		return nil, fmt.Errorf("storage: catalog system bindings: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (catalogSystemBinding, error) {
		var b catalogSystemBinding
		o := &b.Overrides
		return b, r.Scan(&b.RuleID, &b.Point, &b.StandardID, &o.Enabled, &o.FireCriteria, &o.ClearCriteria, &o.FireSustain, &o.ClearSustain)
	})
	if err != nil {
		return nil, fmt.Errorf("storage: catalog system bindings: %w", err)
	}
	return out, nil
}

// withStandardOverrides is r with a platform or standard binding's overrides
// applied, and whether it is on there.
func withStandardOverrides(r SystemEventRule, o SystemEventRuleOverrides) (SystemEventRule, bool) {
	on := r.Enabled
	if o.Enabled != nil {
		on = *o.Enabled
	}
	if o.FireCriteria != nil {
		r.FireCriteria = *o.FireCriteria
	}
	if o.ClearCriteria != nil {
		r.ClearCriteria = *o.ClearCriteria
	}
	if o.FireSustain != nil {
		r.FireSustain = *o.FireSustain
	}
	if o.ClearSustain != nil {
		r.ClearSustain = *o.ClearSustain
	}
	return r, on
}

// catalogComponentRules are the component event rules as their bindings at
// products and transports make them (boundComponentRules).
func (p *PG) catalogComponentRules(ctx context.Context) ([]capacity.SnapshotComponentRule, error) {
	all := scope.Set{All: true}
	rs, err := p.ListEventRules(ctx, all)
	if err != nil {
		return nil, err
	}
	rows, err := p.pool.Query(ctx, `select b.rule_id::text, coalesce(pr.name, ''), coalesce(b.transport, ''),
		b.enabled, b.severity, b.fire_criteria, b.clear_criteria,
		(extract(epoch from b.fire_sustain) * 1000000)::bigint, (extract(epoch from b.clear_sustain) * 1000000)::bigint
		from component_event_rule_binding b left join product pr on pr.id = b.product_id
		where b.component_id is null order by b.id`)
	if err != nil {
		return nil, fmt.Errorf("storage: catalog event bindings: %w", err)
	}
	binds, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (catalogEventBinding, error) {
		var b catalogEventBinding
		return b, r.Scan(&b.RuleID, &b.Product, &b.Transport, &b.Enabled, &b.Severity, &b.Fire, &b.Clear, &b.FireUs, &b.ClearUs)
	})
	if err != nil {
		return nil, fmt.Errorf("storage: catalog event bindings: %w", err)
	}
	effects := map[string]string{}
	rows, err = p.pool.Query(ctx, `select name, health_effect from severity_level where health_effect <> 'none'`)
	if err != nil {
		return nil, fmt.Errorf("storage: catalog severities: %w", err)
	}
	for rows.Next() {
		var n, e string
		if err := rows.Scan(&n, &e); err != nil {
			rows.Close()
			return nil, err
		}
		effects[n] = e
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return boundComponentRules(rs, binds, effects), nil
}

// catalogEventBinding is a component event rule's binding at a product (by
// name) or a transport, with its overrides (nil inherits the rule's).
type catalogEventBinding struct {
	RuleID, Product, Transport string
	Enabled                    *bool
	Severity                   *string
	Fire, Clear                *rules.Criteria
	FireUs, ClearUs            *int64
}

// boundComponentRules are the rules as their product and transport bindings
// make them, each read through catalogread with effects naming the health
// each severity moves a component to.
//
//   - A rule applies to each product and transport it is bound to, the rule
//     switched on and the binding not switched off: the evaluator's own merge
//     (effectiveRule), at the product or transport level alone.
//   - A binding's overrides are honored: its severity, criteria and sustains
//     replace the rule's there. The bindings that make the rule the same are
//     one entry naming their products and transports; a binding that makes
//     it differ is another entry of the same name. No binding names another
//     key: the key is the rule's.
//   - A binding on one component is not read. The snapshot prices a product,
//     not a component, so a rule switched on or off for a single component is
//     priced as its product's binding says.
//
// Pure: rules in rs order, and each entry's products and transports sorted.
func boundComponentRules(rs []EventRule, binds []catalogEventBinding, effects map[string]string) []capacity.SnapshotComponentRule {
	var out []capacity.SnapshotComponentRule
	for _, r := range rs {
		first := len(out)
		for _, b := range binds {
			if b.RuleID != r.ID || (b.Product == "" && b.Transport == "") {
				continue
			}
			level := bindProduct
			if b.Product == "" {
				level = bindTransport
			}
			row := bindingRow{Rule: r.ID, Level: level, Enabled: b.Enabled, Severity: b.Severity, Fire: b.Fire, Clear: b.Clear, FireUs: b.FireUs, ClearUs: b.ClearUs}
			e, on := effectiveRule(r, []*bindingRow{nil, &row, nil})
			if !on {
				continue
			}
			clear := ""
			if e.ClearCriteria != nil {
				clear = e.ClearCriteria.Expr
			}
			cr := catalogread.ComponentRule(catalogread.ComponentRuleText{
				Name: e.Name, Key: e.SampleKey, Fire: e.FireCriteria.Expr, Clear: clear,
				FireSustainS: e.FireSustain.Seconds(), ClearSustainS: e.ClearSustain.Seconds(),
				Windowed: e.SampleWindow > 0, Effect: effects[e.Severity],
			})
			i := slices.IndexFunc(out[first:], func(o capacity.SnapshotComponentRule) bool { return sameRuleRead(o, cr) })
			if i < 0 {
				out = append(out, cr)
				i = len(out) - 1
			} else {
				i += first
			}
			if b.Product != "" {
				out[i].Products = append(out[i].Products, b.Product)
			} else {
				out[i].Transports = append(out[i].Transports, b.Transport)
			}
		}
		for i := first; i < len(out); i++ {
			slices.Sort(out[i].Products)
			out[i].Products = slices.Compact(out[i].Products)
			slices.Sort(out[i].Transports)
			out[i].Transports = slices.Compact(out[i].Transports)
		}
	}
	return out
}

// sameRuleRead is whether two entries read a rule the same way, wherever
// they are bound.
func sameRuleRead(a, b capacity.SnapshotComponentRule) bool {
	a.Products, a.Transports, b.Products, b.Transports = nil, nil, nil, nil
	return reflect.DeepEqual(a, b)
}

// catalogCalcRules are the enabled system calc rules with a binding not
// switched off, each with the keys it reads.
func (p *PG) catalogCalcRules(ctx context.Context) ([]capacity.SnapshotCalcRule, error) {
	rs, err := p.ListCalcRules(ctx, "system")
	if err != nil {
		return nil, err
	}
	var bound []string
	if err := p.pool.QueryRow(ctx, `select coalesce(array_agg(distinct rule_id::text), '{}') from system_calc_rule_binding
		where coalesce(enabled, true)`).Scan(&bound); err != nil {
		return nil, fmt.Errorf("storage: catalog calc bindings: %w", err)
	}
	var out []capacity.SnapshotCalcRule
	for _, r := range rs {
		if !r.Enabled || !slices.Contains(bound, r.ID) {
			continue
		}
		cr := capacity.SnapshotCalcRule{Name: r.Name}
		for _, in := range r.Inputs {
			cr.Keys = append(cr.Keys, in.Key)
		}
		out = append(out, cr)
	}
	return out, nil
}

// catalogEndpoints are the probe keys a component rule bound to a transport
// reads, each with the share of the standards' members that carry an
// endpoint on a bound transport landing it.
func (p *PG) catalogEndpoints(ctx context.Context, rs []capacity.SnapshotComponentRule, lane func(string) string) ([]capacity.SnapshotEndpoint, error) {
	var members int
	if err := p.pool.QueryRow(ctx, `select count(distinct m.upstream_component_id)
		from membership_relationship m join system s on s.id = m.downstream_system_id
		where m.ended_at is null and m.upstream_component_id is not null and s.standard_id is not null`).Scan(&members); err != nil {
		return nil, fmt.Errorf("storage: catalog members: %w", err)
	}
	if members == 0 {
		return nil, nil
	}
	rows, err := p.pool.Query(ctx, `select e.transport, count(distinct e.component)
		from endpoint e where e.component in (
			select m.upstream_component_id from membership_relationship m join system s on s.id = m.downstream_system_id
			where m.ended_at is null and s.standard_id is not null)
		group by 1`)
	if err != nil {
		return nil, fmt.Errorf("storage: catalog endpoints: %w", err)
	}
	carried := map[string]int{}
	for rows.Next() {
		var t string
		var n int
		if err := rows.Scan(&t, &n); err != nil {
			rows.Close()
			return nil, err
		}
		carried[t] = n
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// A component on several transports that land one key carries it once;
	// the share is read per key, over the components on any transport that
	// lands it and that a rule of the key is bound to. Two rules of one key
	// bound to different transports share that one share: the snapshot holds
	// one endpoint check per key.
	var out []capacity.SnapshotEndpoint
	var keys []string
	bound := map[string][]string{}
	for _, r := range rs {
		if len(r.Transports) == 0 {
			continue
		}
		if !slices.Contains(keys, r.Key) {
			keys = append(keys, r.Key)
		}
		bound[r.Key] = append(bound[r.Key], r.Transports...)
	}
	for _, key := range keys {
		var ts []string
		for _, t := range transport.All() {
			if carried[t.Name] > 0 && slices.Contains(t.ProbeKeys, key) && slices.Contains(bound[key], t.Name) {
				ts = append(ts, t.Name)
			}
		}
		if len(ts) == 0 {
			continue
		}
		var n int
		if err := p.pool.QueryRow(ctx, `select count(distinct e.component) from endpoint e where e.transport = any($1) and e.component in (
			select m.upstream_component_id from membership_relationship m join system s on s.id = m.downstream_system_id
			where m.ended_at is null and s.standard_id is not null)`, ts).Scan(&n); err != nil {
			return nil, fmt.Errorf("storage: catalog endpoint %s: %w", key, err)
		}
		out = append(out, capacity.SnapshotEndpoint{Key: key, Lane: lane(key), Share: float64(n) / float64(members)})
	}
	return out, nil
}

// catalogProducts are the named products, each with the keys its driver's
// polls report, in name order.
func (p *PG) catalogProducts(ctx context.Context, names []string, lane func(string) string) ([]capacity.SnapshotProduct, error) {
	rows, err := p.pool.Query(ctx, `select distinct on (p.name) p.name, d.spec from product p left join driver d on d.id = p.driver_id
		where p.name = any($1) order by p.name, p.namespace = 'local' desc`, names)
	if err != nil {
		return nil, fmt.Errorf("storage: catalog products: %w", err)
	}
	defer rows.Close()
	var out []capacity.SnapshotProduct
	for rows.Next() {
		var name string
		var raw []byte
		if err := rows.Scan(&name, &raw); err != nil {
			return nil, err
		}
		sp := capacity.SnapshotProduct{Name: name}
		if len(raw) > 0 {
			var spec driver.Spec
			if err := json.Unmarshal(raw, &spec); err != nil {
				return nil, fmt.Errorf("storage: catalog product %s: driver spec: %w", name, err)
			}
			for _, k := range catalogread.PolledKeys(spec.Polls) {
				sp.Keys = append(sp.Keys, capacity.SnapshotKey{Key: k.Key, Lane: lane(k.Key)})
			}
		}
		out = append(out, sp)
	}
	return out, rows.Err()
}
