package evalbench

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The fleet as the stream drives it: every series a rule reads on an owner
// it is bound to, grouped into units that change together. A unit is what
// the script moves: a component's key (its component event rules fire and
// clear, its component calc rule recomputes), a system's no-picture members
// (its system event rules fire and clear), or a system's calc member (its
// system calc rules recompute).

// unitKind is what a unit drives.
type unitKind int

const (
	unitComponentKey unitKind = iota
	unitSystemPicture
	unitSystemCalc
)

// Fleet is the discovered load: units in a fixed order, each with its
// series, and the bound owners of each rule kind.
type Fleet struct {
	Units       []Unit
	Series      []Series
	BoundOwners map[storage.EvalKind]int
	// Driven are the rules the script fires and clears or recomputes, by
	// kind; Undriven the bound rules it lands samples for but cannot drive
	// (no value in the palette fires them, or they read what the stream
	// does not send), each with why.
	Driven   map[storage.EvalKind][]string
	Undriven []Omission
	// LongestSustain is the longest fire or clear sustain, in seconds, of
	// any driven event rule, a binding's override included.
	LongestSustain float64
}

// Unit is one thing the script moves. Levels is how many values its series
// cycle through: 2 for a fault (0 normal, 1 faulted), more for a calc input,
// 1 for a unit the script cannot move.
type Unit struct {
	Kind      unitKind
	Owner     string // a component's id, or a system's
	OwnerName string
	Levels    int
	Series    []int // indexes into Fleet.Series
	// Firing are the event rules the unit drives, each with what it should
	// read at each level: 1 firing, 0 not, -1 no expectation.
	Firing []firingExpect
	// Calc are the calc rules the unit recomputes, each reading one series
	// whose value it should then hold.
	Calc []calcExpect
}

type firingExpect struct {
	Kind  storage.EvalKind
	Rule  string // rule id
	Owner string // the component or system the firing is on
	Want  []int  // by level
}

type calcExpect struct {
	Kind   storage.EvalKind
	Rule   string
	Owner  string
	Series int // the series whose value the output should hold
}

// Series is one owner's key, on its lane, and its value at each level.
type Series struct {
	Owner string // component id
	Lane  rules.Lane
	Key   string
	Num   []float64 // metric lane, by level
	Text  []string  // property lane, by level
}

// Omission names something the run did not do, and why.
type Omission struct {
	What string `json:"what"`
	Why  string `json:"why"`
}

// The palettes the fire and clear values are found in: each rule's
// compiled criteria decide every value, and the first that fires and the
// first that clears are the rule's.
var (
	numberPalette = []float64{0.5, 0.05, 0.99, 0.92, 0, 1, 10, 50, 500}
	textPalette   = []string{"ok", "up", "clean", "present", "on", "idle", "healthy", "down", "due", "failed", "absent", "off"}
)

// identityReduce is a reduce whose output, over one value, is that value:
// what a calc expectation can be written for.
var identityReduce = regexp.MustCompile(`^(max|min|avg|sum)\(\w+\)$`)

// discover reads the fleet's bound rules and owners from the database.
func discover(ctx context.Context, conn *pgx.Conn) (*Fleet, error) {
	f := &Fleet{BoundOwners: map[storage.EvalKind]int{}, Driven: map[storage.EvalKind][]string{}}
	if err := discoverComponentKeys(ctx, conn, f); err != nil {
		return nil, err
	}
	if err := discoverSystemPictures(ctx, conn, f); err != nil {
		return nil, err
	}
	if err := discoverSystemCalc(ctx, conn, f); err != nil {
		return nil, err
	}
	for k, v := range f.Driven {
		slices.Sort(v)
		f.Driven[k] = slices.Compact(v)
	}
	sort.Slice(f.Undriven, func(i, j int) bool { return f.Undriven[i].What < f.Undriven[j].What })
	f.Undriven = slices.CompactFunc(f.Undriven, func(a, b Omission) bool { return a.What == b.What })
	if err := conn.QueryRow(ctx, `select coalesce(max(s), 0)::float8 from (
			select greatest(extract(epoch from r.fire_sustain), extract(epoch from r.clear_sustain),
				coalesce(extract(epoch from b.fire_sustain), 0), coalesce(extract(epoch from b.clear_sustain), 0)) as s
			from component_event_rule r left join component_event_rule_binding b on b.rule_id = r.id
			where r.name = any($1::text[])
			union all
			select greatest(extract(epoch from r.fire_sustain), extract(epoch from r.clear_sustain),
				coalesce(extract(epoch from b.fire_sustain), 0), coalesce(extract(epoch from b.clear_sustain), 0))
			from system_event_rule r left join system_event_rule_binding b on b.rule_id = r.id
			where r.name = any($2::text[])) x`,
		f.Driven[storage.EvalComponentEvent], f.Driven[storage.EvalSystemEvent]).Scan(&f.LongestSustain); err != nil {
		return nil, fmt.Errorf("evalbench: read the driven rules' sustains: %w", err)
	}
	return f, nil
}

// componentRule is one enabled component event rule bound to one component.
type componentRule struct {
	id, name, lane, key, dataType string
	fire, clear                   []byte
	comp, compName                string
}

func discoverComponentKeys(ctx context.Context, conn *pgx.Conn, f *Fleet) error {
	rows, err := conn.Query(ctx, `select distinct r.id::text, r.name, r.sample_lane, r.sample_key,
			coalesce((select t.data_type from property_type t where t.name = r.sample_key order by t.official desc limit 1), ''),
			r.fire_criteria, coalesce(r.clear_criteria, 'null'::jsonb), c.id::text, c.name
		from component_event_rule r
		join component_event_rule_binding b on b.rule_id = r.id and coalesce(b.enabled, true)
		join component c on c.id = b.component_id or c.product_id = b.product_id
		where r.enabled order by c.name, r.sample_key, r.name`)
	if err != nil {
		return fmt.Errorf("evalbench: read the component event rules: %w", err)
	}
	var bound []componentRule
	for rows.Next() {
		var r componentRule
		if err := rows.Scan(&r.id, &r.name, &r.lane, &r.key, &r.dataType, &r.fire, &r.clear, &r.comp, &r.compName); err != nil {
			rows.Close()
			return err
		}
		bound = append(bound, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	calc, err := benchCalcBindings(ctx, conn)
	if err != nil {
		return err
	}
	owners := map[string]bool{}
	calcOwners := map[string]bool{}
	type ck struct{ comp, key string }
	units := map[ck]int{}
	for _, r := range bound {
		owners[r.comp] = true
		if !collected(r.key) {
			f.Undriven = append(f.Undriven, Omission{r.name, "its key is reserved to another writer (an outpost's probe or the platform), so the push lane cannot land it"})
			continue
		}
		vals, want, why := ruleValues(r)
		if why != "" {
			f.Undriven = append(f.Undriven, Omission{r.name, why})
			continue
		}
		k := ck{r.comp, r.key}
		ui, ok := units[k]
		if !ok {
			s := Series{Owner: r.comp, Lane: rules.Lane(r.lane), Key: r.key}
			levels := 2
			if want == nil {
				levels = 1
			}
			for _, v := range vals[:levels] {
				if s.Lane == rules.LaneMetric {
					s.Num = append(s.Num, v.(float64))
				} else {
					s.Text = append(s.Text, v.(string))
				}
			}
			f.Series = append(f.Series, s)
			f.Units = append(f.Units, Unit{Kind: unitComponentKey, Owner: r.comp, OwnerName: r.compName, Levels: levels, Series: []int{len(f.Series) - 1}})
			ui = len(f.Units) - 1
			units[k] = ui
			if rule, ok := calc[k.comp+"|"+k.key]; ok && s.Lane == rules.LaneMetric {
				f.Units[ui].Calc = append(f.Units[ui].Calc, calcExpect{Kind: storage.EvalComponentCalc, Rule: rule.id, Owner: r.comp, Series: len(f.Series) - 1})
				f.Driven[storage.EvalComponentCalc] = append(f.Driven[storage.EvalComponentCalc], rule.name)
				calcOwners[r.comp] = true
			}
		}
		u := &f.Units[ui]
		if want == nil || u.Levels < 2 {
			f.Undriven = append(f.Undriven, Omission{r.name, "no value in the palette fires it"})
			continue
		}
		// The unit's values are the first rule's; a second rule on the key
		// is evaluated against them.
		w := make([]int, u.Levels)
		s := f.Series[u.Series[0]]
		for lvl := range w {
			var v any
			if s.Lane == rules.LaneMetric {
				v = s.Num[lvl]
			} else {
				v = s.Text[lvl]
			}
			w[lvl] = decideWant(r, v)
		}
		u.Firing = append(u.Firing, firingExpect{Kind: storage.EvalComponentEvent, Rule: r.id, Owner: r.comp, Want: w})
		f.Driven[storage.EvalComponentEvent] = append(f.Driven[storage.EvalComponentEvent], r.name)
	}
	f.BoundOwners[storage.EvalComponentEvent] = len(owners)
	for _, b := range calc {
		calcOwners[b.comp] = true
	}
	f.BoundOwners[storage.EvalComponentCalc] = len(calcOwners)
	return nil
}

type benchCalc struct{ id, name, comp string }

// benchCalcBindings are the bench's component calc rules by the component
// and input key they read.
func benchCalcBindings(ctx context.Context, conn *pgx.Conn) (map[string]benchCalc, error) {
	rows, err := conn.Query(ctx, `select distinct r.id::text, r.name, k.name, c.id::text
		from component_calc_rule r
		join component_calc_rule_input i on i.rule_id = r.id
		join metric_type k on k.id = i.metric_type_id
		join component_calc_rule_binding b on b.rule_id = r.id and coalesce(b.enabled, true)
		join component c on c.id = b.component_id or c.product_id = b.product_id
		where r.enabled and r.name like $1 || '%'
		order by 2, 4`, benchCalcPrefix)
	if err != nil {
		return nil, fmt.Errorf("evalbench: read the bench's calc rules: %w", err)
	}
	defer rows.Close()
	out := map[string]benchCalc{}
	for rows.Next() {
		var b benchCalc
		var key string
		if err := rows.Scan(&b.id, &b.name, &key, &b.comp); err != nil {
			return nil, err
		}
		out[b.comp+"|"+key] = b
	}
	return out, rows.Err()
}

// ruleValues finds a rule's normal (clearing) value and its fault (firing)
// value in the palette. want is nil when nothing fires it; why is set when
// the rule cannot be landed for at all.
func ruleValues(r componentRule) (vals []any, want []int, why string) {
	j, err := compileRule(r)
	if err != nil {
		return nil, nil, "its criteria do not compile: " + err.Error()
	}
	if j.ReadsWindow() || j.ReadsAge() || j.ReadsVariables() {
		return nil, nil, "it reads a series window, an age or a variable, which a constant stream does not move"
	}
	var palette []any
	if rules.Lane(r.lane) == rules.LaneMetric {
		for _, v := range numberPalette {
			palette = append(palette, v)
		}
	} else {
		for _, v := range textPalette {
			palette = append(palette, v)
		}
	}
	var clear, fire any
	for _, v := range palette {
		a, err := j.Decide(rules.Sample{Value: v, Key: r.key})
		if err != nil {
			continue
		}
		if a == rules.Clear && clear == nil {
			clear = v
		}
		if a == rules.Fire && fire == nil {
			fire = v
		}
	}
	if clear == nil {
		return nil, nil, "no value in the palette clears it"
	}
	if fire == nil {
		return []any{clear}, nil, ""
	}
	return []any{clear, fire}, []int{0, 1}, ""
}

// decideWant is what r should read after v: 1 firing, 0 not, -1 held.
func decideWant(r componentRule, v any) int {
	j, err := compileRule(r)
	if err != nil {
		return -1
	}
	a, err := j.Decide(rules.Sample{Value: v, Key: r.key})
	switch {
	case err != nil:
		return -1
	case a == rules.Fire:
		return 1
	case a == rules.Clear:
		return 0
	}
	return -1
}

func compileRule(r componentRule) (*rules.Judge, error) {
	var fire rules.Criteria
	if err := json.Unmarshal(r.fire, &fire); err != nil {
		return nil, err
	}
	var clear *rules.Criteria
	if string(r.clear) != "null" {
		clear = &rules.Criteria{}
		if err := json.Unmarshal(r.clear, clear); err != nil {
			return nil, err
		}
	}
	return rules.Compile(rules.Lane(r.lane), r.dataType, fire, clear)
}

// The no-picture shape: a system event rule reading these three keys of one
// slot, every shipped standard's. The stream holds the member on and on its
// slot's expected input and moves its signal between present and absent.
var pictureKeys = []string{"power-state", "signal-state", "video-input"}

func discoverSystemPictures(ctx context.Context, conn *pgx.Conn, f *Fleet) error {
	rows, err := conn.Query(ctx, `select s.id::text, s.name, r.id::text, r.name, rd.slot_name, rd.key,
			a.component_id::text, coalesce(sl.expected_input, '')
		from system s
		join system_event_rule_binding b on (b.system_id = s.id or b.standard_id = s.standard_id) and coalesce(b.enabled, true)
		join system_event_rule r on r.id = b.rule_id and r.enabled
		join system_event_rule_read rd on rd.rule_id = r.id and (rd.binding_id is null or rd.binding_id = b.id)
		left join system_slot sl on sl.name = rd.slot_name and (sl.system_id = s.id or (sl.system_id is null and sl.standard_id = s.standard_id))
		left join system_slot_assignment a on a.slot_id = sl.id and a.system_id = s.id
		order by s.name, r.name, rd.slot_name, rd.key, a.component_id`)
	if err != nil {
		return fmt.Errorf("evalbench: read the system event rules: %w", err)
	}
	type read struct {
		sys, sysName, rule, ruleName, slot, key, member, expected string
	}
	var reads []read
	for rows.Next() {
		var r read
		var member *string
		if err := rows.Scan(&r.sys, &r.sysName, &r.rule, &r.ruleName, &r.slot, &r.key, &member, &r.expected); err != nil {
			rows.Close()
			return err
		}
		if member != nil {
			r.member = *member
		}
		reads = append(reads, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	type ruleAt struct{ sys, rule string }
	type ruleReads struct {
		sysName, name string
		slots, keys   map[string]bool
		members       map[string]string // member -> expected input
	}
	byRule := map[ruleAt]*ruleReads{}
	var order []ruleAt
	systems := map[string]bool{}
	for _, r := range reads {
		systems[r.sys] = true
		k := ruleAt{r.sys, r.rule}
		rr := byRule[k]
		if rr == nil {
			rr = &ruleReads{sysName: r.sysName, name: r.ruleName, slots: map[string]bool{}, keys: map[string]bool{}, members: map[string]string{}}
			byRule[k] = rr
			order = append(order, k)
		}
		rr.slots[r.slot], rr.keys[r.key] = true, true
		if r.member != "" {
			rr.members[r.member] = r.expected
		}
	}
	f.BoundOwners[storage.EvalSystemEvent] = len(systems)
	// One unit per system: its no-picture rules and their members.
	unitOf := map[string]int{}
	for _, k := range order {
		rr := byRule[k]
		keys := make([]string, 0, len(rr.keys))
		for key := range rr.keys {
			keys = append(keys, key)
		}
		slices.Sort(keys)
		if len(rr.slots) != 1 || !slices.Equal(keys, pictureKeys) {
			f.Undriven = append(f.Undriven, Omission{rr.name, "it reads " + strings.Join(keys, ", ") + ", not the no-picture shape the stream moves"})
			continue
		}
		members := make([]string, 0, len(rr.members))
		for m, exp := range rr.members {
			if exp != "" {
				members = append(members, m)
			}
		}
		if len(members) == 0 {
			continue // its slot is empty here, or expects no input: nothing to evaluate
		}
		slices.Sort(members)
		ui, ok := unitOf[k.sys]
		if !ok {
			f.Units = append(f.Units, Unit{Kind: unitSystemPicture, Owner: k.sys, OwnerName: rr.sysName, Levels: 2})
			ui = len(f.Units) - 1
			unitOf[k.sys] = ui
		}
		u := &f.Units[ui]
		for _, m := range members {
			if u.hasMember(f, m) {
				continue
			}
			exp := rr.members[m]
			for _, s := range []Series{
				{Owner: m, Lane: rules.LaneProperty, Key: "power-state", Text: []string{"on", "on"}},
				{Owner: m, Lane: rules.LaneProperty, Key: "video-input", Text: []string{exp, exp}},
				{Owner: m, Lane: rules.LaneProperty, Key: "signal-state", Text: []string{"present", "absent"}},
			} {
				f.Series = append(f.Series, s)
				u.Series = append(u.Series, len(f.Series)-1)
			}
		}
		u.Firing = append(u.Firing, firingExpect{Kind: storage.EvalSystemEvent, Rule: k.rule, Owner: k.sys, Want: []int{0, 1}})
		f.Driven[storage.EvalSystemEvent] = append(f.Driven[storage.EvalSystemEvent], rr.name)
	}
	return nil
}

// hasMember is whether the unit already sends a member's series.
func (u *Unit) hasMember(f *Fleet, member string) bool {
	for _, i := range u.Series {
		if f.Series[i].Owner == member {
			return true
		}
	}
	return false
}

// calcLevels is how many values a system calc unit cycles through.
const calcLevels = 4

func discoverSystemCalc(ctx context.Context, conn *pgx.Conn, f *Fleet) error {
	rows, err := conn.Query(ctx, `select s.id::text, s.name, r.id::text, r.name, coalesce(r.reduce ->> 'expr', ''), k.name, k.data_type,
			(select count(*) from system_calc_rule_input i2 where i2.rule_id = r.id),
			(select a.component_id::text from system_slot_assignment a join component c on c.id = a.component_id
				where a.system_id = s.id order by c.name limit 1)
		from system s
		join system_calc_rule_binding b on (b.system_id = s.id or b.standard_id = s.standard_id) and coalesce(b.enabled, true)
		join system_calc_rule r on r.id = b.rule_id and r.enabled
		join system_calc_rule_input i on i.rule_id = r.id
		join metric_type k on k.id = i.metric_type_id
		order by s.name, r.name`)
	if err != nil {
		return fmt.Errorf("evalbench: read the system calc rules: %w", err)
	}
	type bound struct {
		sys, sysName, rule, name, reduce, key, dataType string
		inputs                                          int
		member                                          *string
	}
	var bs []bound
	for rows.Next() {
		var b bound
		if err := rows.Scan(&b.sys, &b.sysName, &b.rule, &b.name, &b.reduce, &b.key, &b.dataType, &b.inputs, &b.member); err != nil {
			rows.Close()
			return err
		}
		bs = append(bs, b)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	systems := map[string]bool{}
	unitOf := map[string]int{}
	for _, b := range bs {
		systems[b.sys] = true
		if b.inputs != 1 || !identityReduce.MatchString(b.reduce) {
			f.Undriven = append(f.Undriven, Omission{b.name, "its reduce is not one input's max, min, avg or sum, so its output cannot be foretold"})
			continue
		}
		if b.member == nil || !collected(b.key) {
			continue // no member to read, or a key the push lane cannot land
		}
		ui, ok := unitOf[b.sys]
		if !ok {
			f.Units = append(f.Units, Unit{Kind: unitSystemCalc, Owner: b.sys, OwnerName: b.sysName, Levels: calcLevels})
			ui = len(f.Units) - 1
			unitOf[b.sys] = ui
		}
		u := &f.Units[ui]
		si := -1
		for _, i := range u.Series {
			if f.Series[i].Key == b.key {
				si = i
			}
		}
		if si < 0 {
			s := Series{Owner: *b.member, Lane: rules.LaneMetric, Key: b.key}
			for lvl := range calcLevels {
				if b.dataType == "int" {
					s.Num = append(s.Num, float64(lvl+1))
				} else {
					s.Num = append(s.Num, 20+0.5*float64(lvl))
				}
			}
			f.Series = append(f.Series, s)
			si = len(f.Series) - 1
			u.Series = append(u.Series, si)
		}
		u.Calc = append(u.Calc, calcExpect{Kind: storage.EvalSystemCalc, Rule: b.rule, Owner: b.sys, Series: si})
		f.Driven[storage.EvalSystemCalc] = append(f.Driven[storage.EvalSystemCalc], b.name)
	}
	f.BoundOwners[storage.EvalSystemCalc] = len(systems)
	return nil
}
