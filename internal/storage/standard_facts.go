package storage

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/capacity"
	"github.com/hyperscaleav/omniglass/internal/driver"
)

// StandardFacts reads, for each named standard that exists, the facts its
// load is estimated from (#3391), which capacity.ShapeOf shapes as it shapes
// a lab standard:
//
//   - each slot the standard declares, filled by the product most of its
//     systems hold there; with none assigned, its first pinned product; with
//     none pinned, the first product (by name) of one of its accepted types;
//     a slot none of these fills is left out. It is filled quorum times.
//   - each product's driver polls, read from the driver's stored spec. The
//     database holds no rate of change, so every sample counts as a change
//     (an upper bound), and no event lines.
//   - the enabled component event and calc rules bound to the product, each
//     on its key, with whether it reads a window or an age.
//   - the enabled system event rules bound to the standard, with the keys
//     each reads on each slot, and its system calc rules with their keys.
//
// A name with no standard is left out of the map. The read is
// deployment-wide, like CapacityInputs: the caller gates it on a fleet-wide
// read.
func (p *PG) StandardFacts(ctx context.Context, names []string) (map[string]capacity.StandardFacts, error) {
	out := map[string]capacity.StandardFacts{}
	if len(names) == 0 {
		return out, nil
	}
	rows, err := p.pool.Query(ctx, `select id::text, name from standard_in_effect() where name = any($1::text[])`, names)
	if err != nil {
		return nil, fmt.Errorf("storage: standard facts: %w", err)
	}
	type std struct{ id, name string }
	stds, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (std, error) {
		var s std
		return s, r.Scan(&s.id, &s.name)
	})
	if err != nil {
		return nil, fmt.Errorf("storage: standard facts: %w", err)
	}
	products := map[string]capacity.ProductFacts{}
	productRules := map[string][]capacity.KeyRule{}
	for _, s := range stds {
		f := capacity.StandardFacts{Name: s.name}
		slots, err := p.standardSlotProducts(ctx, s.id)
		if err != nil {
			return nil, err
		}
		for _, sl := range slots {
			pf, ok := products[sl.product]
			if !ok {
				if pf, err = p.productFacts(ctx, sl.product); err != nil {
					return nil, err
				}
				products[sl.product] = pf
				if productRules[sl.product], err = p.productKeyRules(ctx, sl.product); err != nil {
					return nil, err
				}
			}
			f.Slots = append(f.Slots, capacity.SlotFacts{Slot: sl.slot, Product: pf, Count: sl.count, Rules: productRules[sl.product]})
		}
		if f.SystemRules, err = p.standardSystemRules(ctx, s.id); err != nil {
			return nil, err
		}
		if f.CalcRules, err = p.standardCalcRules(ctx, s.id); err != nil {
			return nil, err
		}
		out[s.name] = f
	}
	return out, nil
}

type slotProduct struct {
	slot, product string
	count         int
}

// standardSlotProducts are a standard's slots and the product filling each
// (StandardFacts), in declaration order.
func (p *PG) standardSlotProducts(ctx context.Context, standardID string) ([]slotProduct, error) {
	rows, err := p.pool.Query(ctx, `
		select r.name, greatest(r.quorum, 1), coalesce(
			(select c.product_id::text from system_slot_assignment a join component c on c.id = a.component_id
				join product pr on pr.id = c.product_id
				where a.slot_id = r.id group by c.product_id, pr.name order by count(*) desc, pr.name limit 1),
			(select pr.id::text from system_slot_product rp join product pr on pr.id = rp.product_id
				where rp.slot_id = r.id order by pr.name limit 1),
			(select pr.id::text from system_slot_type rt join product pr on pr.component_type_id = rt.component_type_id
				where rt.slot_id = r.id order by pr.name limit 1))
		from system_slot r
		where r.owner_kind = 'standard' and r.standard_id = $1::uuid
		order by r.created_at, r.id`, standardID)
	if err != nil {
		return nil, fmt.Errorf("storage: standard slots: %w", err)
	}
	defer rows.Close()
	var out []slotProduct
	for rows.Next() {
		var s slotProduct
		var product *string
		if err := rows.Scan(&s.slot, &s.count, &product); err != nil {
			return nil, fmt.Errorf("storage: standard slots: %w", err)
		}
		if product != nil {
			s.product = *product
			out = append(out, s)
		}
	}
	return out, rows.Err()
}

// productFacts is what a product's driver polls, from its stored spec.
func (p *PG) productFacts(ctx context.Context, productID string) (capacity.ProductFacts, error) {
	var name string
	var spec []byte
	if err := p.pool.QueryRow(ctx, `select pr.name, d.spec from product pr left join driver d on d.id = pr.driver_id where pr.id = $1::uuid`,
		productID).Scan(&name, &spec); err != nil {
		return capacity.ProductFacts{}, fmt.Errorf("storage: product facts: %w", err)
	}
	pf := capacity.ProductFacts{Product: name}
	if len(spec) > 0 && string(spec) != "null" {
		sp, err := driver.Parse(spec)
		if err != nil {
			return capacity.ProductFacts{}, fmt.Errorf("storage: product %s's driver spec: %w", name, err)
		}
		pf.Polls = capacity.PollsOfDriver(sp)
	}
	return pf, nil
}

// productKeyRules are the enabled component event and calc rules bound to a
// product, each on the key it reads.
func (p *PG) productKeyRules(ctx context.Context, productID string) ([]capacity.KeyRule, error) {
	rows, err := p.pool.Query(ctx, `
		select r.sample_key, false, coalesce(r.sample_window > interval '0', false), coalesce(r.fire_criteria ->> 'expr', ''), coalesce(r.clear_criteria ->> 'expr', '')
		from component_event_rule r join component_event_rule_binding b on b.rule_id = r.id and coalesce(b.enabled, true)
		where r.enabled and b.product_id = $1::uuid
		union all
		select coalesce(m.name, t.name), true, i.window_seconds is not null or i."window" is not null, '', ''
		from component_calc_rule r join component_calc_rule_binding b on b.rule_id = r.id and coalesce(b.enabled, true)
		join component_calc_rule_input i on i.rule_id = r.id
		left join metric_type m on m.id = i.metric_type_id left join property_type t on t.id = i.property_type_id
		where r.enabled and b.product_id = $1::uuid
		order by 1, 2`, productID)
	if err != nil {
		return nil, fmt.Errorf("storage: product rules: %w", err)
	}
	defer rows.Close()
	var out []capacity.KeyRule
	for rows.Next() {
		var k capacity.KeyRule
		var fire, clear string
		if err := rows.Scan(&k.Key, &k.Calc, &k.Window, &fire, &clear); err != nil {
			return nil, fmt.Errorf("storage: product rules: %w", err)
		}
		k.Window = k.Window || capacity.ReadsWindowOrAge(fire, clear)
		out = append(out, k)
	}
	return out, rows.Err()
}

// standardSystemRules are the enabled system event rules bound to a
// standard, each with the keys it reads on each slot.
func (p *PG) standardSystemRules(ctx context.Context, standardID string) ([]capacity.SystemRule, error) {
	rows, err := p.pool.Query(ctx, `
		select r.name, r.fire_criteria || ' ' || coalesce(r.clear_criteria, ''), rd.slot_name, rd.key
		from system_event_rule r join system_event_rule_binding b on b.rule_id = r.id and coalesce(b.enabled, true)
		join system_event_rule_read rd on rd.rule_id = r.id and (rd.binding_id is null or rd.binding_id = b.id)
		where r.enabled and b.standard_id = $1::uuid
		order by r.name, rd.slot_name, rd.key`, standardID)
	if err != nil {
		return nil, fmt.Errorf("storage: standard system rules: %w", err)
	}
	defer rows.Close()
	var out []capacity.SystemRule
	for rows.Next() {
		var name, criteria string
		var rd capacity.SlotRead
		if err := rows.Scan(&name, &criteria, &rd.Slot, &rd.Key); err != nil {
			return nil, fmt.Errorf("storage: standard system rules: %w", err)
		}
		if len(out) == 0 || out[len(out)-1].Name != name {
			out = append(out, capacity.SystemRule{Name: name, Window: capacity.ReadsWindowOrAge(criteria)})
		}
		out[len(out)-1].Reads = append(out[len(out)-1].Reads, rd)
	}
	return out, rows.Err()
}

// standardCalcRules are the enabled system calc rules bound to a standard,
// each with the keys it reads.
func (p *PG) standardCalcRules(ctx context.Context, standardID string) ([]capacity.KeyCalcRule, error) {
	rows, err := p.pool.Query(ctx, `
		select r.name, coalesce(m.name, t.name), i.window_seconds is not null or i."window" is not null
		from system_calc_rule r join system_calc_rule_binding b on b.rule_id = r.id and coalesce(b.enabled, true)
		join system_calc_rule_input i on i.rule_id = r.id
		left join metric_type m on m.id = i.metric_type_id left join property_type t on t.id = i.property_type_id
		where r.enabled and b.standard_id = $1::uuid
		order by r.name, i."position"`, standardID)
	if err != nil {
		return nil, fmt.Errorf("storage: standard calc rules: %w", err)
	}
	defer rows.Close()
	var out []capacity.KeyCalcRule
	for rows.Next() {
		var name, key string
		var window bool
		if err := rows.Scan(&name, &key, &window); err != nil {
			return nil, fmt.Errorf("storage: standard calc rules: %w", err)
		}
		if len(out) == 0 || out[len(out)-1].Name != name {
			out = append(out, capacity.KeyCalcRule{Name: name})
		}
		out[len(out)-1].Keys = append(out[len(out)-1].Keys, key)
		out[len(out)-1].Window = out[len(out)-1].Window || window
	}
	return out, rows.Err()
}
