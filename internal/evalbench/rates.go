package evalbench

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/labload"
	"github.com/hyperscaleav/omniglass/internal/rules"
)

// Product rates (#3618): on a standard run every component reports what its
// product's simulator does, the rates the standard's estimate is read from
// (labload.ProductLoads, labload.ProductLoadOf), not the bench-wide cadence
// and change time. Each key is sampled at its driver's poll and carries a
// new value at its share of the product's changes. A key a driven rule
// reads churns between its clearing value and a second value that fires
// none of its rules, so its rules are evaluated as often as the estimate
// says without an alarm on every change; the scripted faults still come at
// the stream's change time on top. A key no driven rule reads is a filler
// unit: landed at its rate, churning between two values, nothing awaited.

// keyType is what a key's type says about its values: its lane, and for a
// property the values it allows (none for any).
type keyType struct {
	lane rules.Lane
	enum []string
}

// driveAtProductRates sets each unit of f to its product's rates and adds
// a filler unit for each key a component's product reports that no unit
// sends, reading the fleet's components and key types on conn. A unit is
// sampled on its component's phase, so a device's keys land together as
// one poll lands them. A component whose product reports nothing is left as
// it was; what could not be driven is added to f.Undriven, once a key.
func driveAtProductRates(ctx context.Context, conn *pgx.Conn, f *Fleet, products map[string]labload.ProductLoad) error {
	comps, err := componentProducts(ctx, conn)
	if err != nil {
		return err
	}
	types, err := keyTypes(ctx, conn)
	if err != nil {
		return err
	}
	ids := make([]string, 0, len(comps))
	for id := range comps {
		ids = append(ids, id)
	}
	slices.SortFunc(ids, func(a, b string) int {
		if c := compareStrings(comps[a].name, comps[b].name); c != 0 {
			return c
		}
		return compareStrings(a, b)
	})
	place := make(map[string]int, len(ids))
	for i, id := range ids {
		place[id] = i
	}
	rateOf := func(comp, key string) (labload.KeyRate, bool) {
		for _, k := range products[comps[comp].product].Keys {
			if k.Key == key && k.SamplesPerS > 0 {
				return k, true
			}
		}
		return labload.KeyRate{}, false
	}
	// A system calc unit lands its key on the system's first member, which
	// may not be the product that reports it: its rate is the key's, from
	// whichever product does.
	keyRate := func(key string) (labload.KeyRate, bool) {
		for _, id := range ids {
			if k, ok := rateOf(id, key); ok {
				return k, true
			}
		}
		return labload.KeyRate{}, false
	}
	sent := map[[2]string]bool{}
	calcKeys := map[string]bool{}
	unchurned, unreported := map[string]bool{}, map[string]bool{}
	for ui := range f.Units {
		u := &f.Units[ui]
		for _, si := range u.Series {
			sent[[2]string{f.Series[si].Owner, f.Series[si].Key}] = true
		}
		ser := f.Series[u.Series[0]]
		switch u.Kind {
		case unitSystemCalc:
			// Only the keys a product of the fleet reports are landed: a
			// calc rule reading a key none reports (a people count in a room
			// with no counter) has nothing to evaluate on a real system.
			var fastest labload.KeyRate
			var keep []int
			for _, si := range u.Series {
				key := f.Series[si].Key
				calcKeys[key] = true
				k, ok := keyRate(key)
				if !ok {
					unreported[key] = true
					continue
				}
				keep = append(keep, si)
				if k.ChangesPerS > fastest.ChangesPerS {
					fastest = k
				}
			}
			u.Series = keep
			u.Calc = slices.DeleteFunc(u.Calc, func(c calcExpect) bool { return !slices.Contains(keep, c.Series) })
			if len(keep) == 0 {
				u.Levels = 1
				continue
			}
			u.Every, u.Churn, u.Phase = everyOf(fastest), churnOf(fastest), place[ser.Owner]
		case unitSystemPicture:
			churnPicture(f, u, rateOf, types, place)
		case unitComponentKey:
			k, ok := rateOf(ser.Owner, ser.Key)
			if !ok {
				continue
			}
			u.Every, u.Churn, u.Phase = everyOf(k), churnOf(k), place[ser.Owner]
			if u.alt == nil || u.Levels != 2 {
				unchurned[ser.Key] = true
				continue
			}
			s := &f.Series[u.Series[0]]
			if s.Lane == rules.LaneMetric {
				s.Num = append(s.Num, u.alt.(float64))
			} else {
				s.Text = append(s.Text, u.alt.(string))
			}
			u.Levels, u.Healthy = 3, []int{0, 2}
			for i := range u.Firing {
				u.Firing[i].Want = append(u.Firing[i].Want, -1)
			}
		}
	}
	untyped := map[string]bool{}
	for _, id := range ids {
		c := comps[id]
		for _, k := range products[c.product].Keys {
			if sent[[2]string{id, k.Key}] || calcKeys[k.Key] || k.SamplesPerS <= 0 || !collected(k.Key) {
				continue
			}
			t, ok := types[k.Key]
			if !ok || len(t.enum) == 1 {
				untyped[k.Key] = true
				continue
			}
			s := Series{Owner: id, Lane: t.lane, Key: k.Key, Writer: WriterPush}
			switch {
			case t.lane == rules.LaneMetric:
				s.Num = []float64{1, 2}
			case len(t.enum) >= 2:
				s.Text = t.enum[:2]
			default:
				s.Text = []string{"bench-a", "bench-b"}
			}
			f.Series = append(f.Series, s)
			f.Units = append(f.Units, Unit{Kind: unitFiller, Owner: id, OwnerName: c.name, Levels: 2, Series: []int{len(f.Series) - 1},
				Every: everyOf(k), Churn: churnOf(k), Healthy: []int{0, 1}, Phase: place[id]})
			sent[[2]string{id, k.Key}] = true
		}
	}
	for _, k := range sortedKeys(unchurned) {
		f.Undriven = append(f.Undriven, Omission{"Churn of " + k, "no second value of it fires none of the rules that read it, so it changes only with its scripted faults"})
	}
	for _, k := range sortedKeys(unreported) {
		f.Undriven = append(f.Undriven, Omission{"Key " + k, "a system calc rule reads it, but no product of the fleet reports it, so it is not sent"})
	}
	for _, k := range sortedKeys(untyped) {
		f.Undriven = append(f.Undriven, Omission{"Key " + k, "its product reports it, but no key type gives it two values to land, so it is not sent"})
	}
	return nil
}

// churnPicture gives a no-picture unit a healthy level beside its normal
// one, every member's series changed at once (standby, another input, no
// signal: the rule fires only on an expected input with the power on), and
// its members' fastest rate: a churn is one poll of the slot that changes
// its three keys. A member whose product reports none of them, or whose
// input type names no other input, leaves the unit as it was.
func churnPicture(f *Fleet, u *Unit, rateOf func(comp, key string) (labload.KeyRate, bool), types map[string]keyType, place map[string]int) {
	var fastest labload.KeyRate
	alt := map[int]string{}
	for _, si := range u.Series {
		s := f.Series[si]
		k, ok := rateOf(s.Owner, s.Key)
		if !ok {
			return
		}
		if k.ChangesPerS > fastest.ChangesPerS {
			fastest = k
		}
		switch s.Key {
		case "power-state":
			alt[si] = "standby"
		case "signal-state":
			alt[si] = "absent"
		case "video-input":
			for _, v := range types[s.Key].enum {
				if v != s.Text[0] {
					alt[si] = v
					break
				}
			}
		}
		if alt[si] == "" {
			return
		}
	}
	if fastest.SamplesPerS <= 0 {
		return
	}
	for _, si := range u.Series {
		f.Series[si].Text = append(f.Series[si].Text, alt[si])
	}
	u.Levels, u.Healthy = 3, []int{0, 2}
	u.Every, u.Churn, u.Phase = everyOf(fastest), churnOf(fastest), place[f.Series[u.Series[0]].Owner]
	for i := range u.Firing {
		u.Firing[i].Want = append(u.Firing[i].Want, -1)
	}
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func compareStrings(a, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// everyOf is a key's seconds between samples, its poll rounded to a whole
// second.
func everyOf(k labload.KeyRate) int {
	return max(1, int(math.Round(1/k.SamplesPerS)))
}

// churnOf is the chance a sample of k carries a new value: its changes over
// its samples, at the poll everyOf rounds it to.
func churnOf(k labload.KeyRate) float64 {
	return min(1, k.ChangesPerS*float64(everyOf(k)))
}

// compProduct is a fleet component's name and its product's.
type compProduct struct{ name, product string }

// componentProducts are the fleet's components, by id, with their
// products' names.
func componentProducts(ctx context.Context, conn *pgx.Conn) (map[string]compProduct, error) {
	rows, err := conn.Query(ctx, `select c.id::text, c.name, p.name from component c join product p on p.id = c.product_id`)
	if err != nil {
		return nil, fmt.Errorf("evalbench: read the fleet's components: %w", err)
	}
	defer rows.Close()
	out := map[string]compProduct{}
	for rows.Next() {
		var id string
		var c compProduct
		if err := rows.Scan(&id, &c.name, &c.product); err != nil {
			return nil, err
		}
		out[id] = c
	}
	return out, rows.Err()
}

// keyTypes are the key types by name: a metric type's lane, a property
// type's lane and allowed values (the official type where two share a name).
func keyTypes(ctx context.Context, conn *pgx.Conn) (map[string]keyType, error) {
	rows, err := conn.Query(ctx, `select name, 'metric', '[]'::jsonb, official from metric_type
		union all select name, 'property', coalesce(validation -> 'enum', '[]'::jsonb), official from property_type
		order by 4`)
	if err != nil {
		return nil, fmt.Errorf("evalbench: read the key types: %w", err)
	}
	defer rows.Close()
	out := map[string]keyType{}
	for rows.Next() {
		var name, lane string
		var enum []byte
		var official bool
		if err := rows.Scan(&name, &lane, &enum, &official); err != nil {
			return nil, err
		}
		t := keyType{lane: rules.Lane(lane)}
		if err := json.Unmarshal(enum, &t.enum); err != nil {
			return nil, fmt.Errorf("evalbench: key type %s: %w", name, err)
		}
		out[name] = t // official rows sort last, so they win
	}
	return out, rows.Err()
}

// standardProducts are the lab's products' rates for a standard run, nil for
// a run of a scenario's mix, which keeps the stream's cadence and change
// time.
func standardProducts(cfg Config) (map[string]labload.ProductLoad, error) {
	if cfg.Standard == "" {
		return nil, nil
	}
	products, err := labload.ProductLoads()
	if err != nil {
		return nil, err
	}
	return scaleChurn(products, cfg.ChurnRate), nil
}

// scaleChurn is products with each key's value changes multiplied by rate
// (the churn dial, #3618), 0 and 1 meaning no change. A key is sampled at
// least as often as it changes, so a key that already changed on every
// sample is polled faster, to rate times as often, rather than capped: the
// churn dial moves the changes, and a sample of a key that changes is
// the cheapest way to carry one.
func scaleChurn(products map[string]labload.ProductLoad, rate float64) map[string]labload.ProductLoad {
	if rate <= 0 || rate == 1 {
		return products
	}
	out := make(map[string]labload.ProductLoad, len(products))
	for name, p := range products {
		keys := make([]labload.KeyRate, len(p.Keys))
		for i, k := range p.Keys {
			k.ChangesPerS *= rate
			k.SamplesPerS = max(k.SamplesPerS, k.ChangesPerS)
			keys[i] = k
		}
		p.Keys = keys
		out[name] = p
	}
	return out
}
