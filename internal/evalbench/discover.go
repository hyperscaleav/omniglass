package evalbench

import (
	"cmp"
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
	"github.com/hyperscaleav/omniglass/internal/writerclass"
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
	// unitFiller is a key no driven rule reads, landed at its product's rate
	// on a standard run (#3454) so the fleet reports what the product does:
	// it churns between two values and nothing is awaited on it.
	unitFiller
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
	// RuleClasses is each rule's window class by rule id (ClassifyWindow), for
	// the cost of an evaluation by class.
	RuleClasses map[string]string
	// BenchRules are the rules the bench made, by rule id (its peak and
	// windowed calc rules and a load profile's copies), and PlatformRules
	// the rules on the platform's own keys: their evaluations are reported
	// apart from the shipped rules a system binds (#3454).
	BenchRules, PlatformRules map[string]bool
	// Sustains are each event rule's fire and clear sustains in seconds, by
	// rule id, a binding's override where it is longer: an outcome's
	// lateness is its latency less its sustain (#3454).
	Sustains map[string][2]float64
	// Devices are the components a component key unit lands for, each once,
	// in unit order: the devices a profile's event lines land on (#3391).
	Devices []string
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
	// Every is the unit's seconds between samples, 0 for the stream's
	// cadence; Churn is the chance a sample due carries a new healthy value,
	// and Healthy the levels a churn moves between in turn. A standard run
	// sets them from the unit's product (driveAtProductRates, #3454); the
	// rest leave them zero, and their stream is the one it always was.
	Every   int
	Churn   float64
	Healthy []int
	// Phase is, with Every set, the second (modulo Every) the unit is
	// sampled on.
	Phase int
	// alt is a second value of a component key unit that fires none of its
	// rules, nil when none was found: the level a churn moves to.
	alt any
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

// Writer is the writer class a series lands through: the push lane for a
// collected key, an outpost's probe lane for an outpost-probe key (under the
// endpoint the series' instance names), the process's own writer for a
// platform key.
type Writer int

const (
	WriterPush Writer = iota
	WriterProbe
	WriterPlatform
)

// Series is one owner's key, on its lane, and its value at each level.
type Series struct {
	Owner string // component id
	Lane  rules.Lane
	Key   string
	// Instance is the series' instance: the endpoint a probe key lands under
	// (an outpost writes a probe key only under the endpoint of its task);
	// empty for the rest.
	Instance string
	Writer   Writer
	Num      []float64 // metric lane, by level
	Text     []string  // property lane, by level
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
	seen := map[string]bool{}
	for _, u := range f.Units {
		if u.Kind == unitComponentKey && !seen[u.Owner] {
			seen[u.Owner] = true
			f.Devices = append(f.Devices, u.Owner)
		}
	}
	for k, v := range f.Driven {
		slices.Sort(v)
		f.Driven[k] = slices.Compact(v)
	}
	var err error
	if f.RuleClasses, err = readRuleClasses(ctx, conn); err != nil {
		return nil, err
	}
	if f.BenchRules, f.PlatformRules, err = readApartRules(ctx, conn); err != nil {
		return nil, err
	}
	sort.Slice(f.Undriven, func(i, j int) bool { return f.Undriven[i].What < f.Undriven[j].What })
	f.Undriven = slices.CompactFunc(f.Undriven, func(a, b Omission) bool { return a.What == b.What })
	if f.Sustains, err = readSustains(ctx, conn); err != nil {
		return nil, err
	}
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
	instance                      string   // the endpoint a transport binding reaches the component by
	enum                          []string // the values its property key's type allows, nil for any
}

func discoverComponentKeys(ctx context.Context, conn *pgx.Conn, f *Fleet) error {
	// A rule is bound at a component, a product, or a transport (every
	// endpoint on it, #3258): a transport binding reaches each endpoint's
	// component, and the endpoint's name is the instance a probe sample lands
	// under.
	rows, err := conn.Query(ctx, `select distinct r.id::text, r.name, r.sample_lane, r.sample_key,
			coalesce((select t.data_type from property_type t where t.name = r.sample_key order by t.official desc limit 1), ''),
			coalesce((select t.validation -> 'enum' from property_type t where t.name = r.sample_key order by t.official desc limit 1), '[]'::jsonb),
			r.fire_criteria, coalesce(r.clear_criteria, 'null'::jsonb), c.id::text, c.name, inst
		from component_event_rule r
		join component_event_rule_binding b on b.rule_id = r.id and coalesce(b.enabled, true)
		join lateral (
			select c.id, c.name, ''::text as inst from component c where c.id = b.component_id or c.product_id = b.product_id
			union all
			select c.id, c.name, ep.name from endpoint ep join component c on c.id = ep.component where ep.transport = b.transport
		) c on true
		where r.enabled order by c.name, r.sample_key, r.name`)
	if err != nil {
		return fmt.Errorf("evalbench: read the component event rules: %w", err)
	}
	var bound []componentRule
	for rows.Next() {
		var r componentRule
		var enum []byte
		if err := rows.Scan(&r.id, &r.name, &r.lane, &r.key, &r.dataType, &enum, &r.fire, &r.clear, &r.comp, &r.compName, &r.instance); err != nil {
			rows.Close()
			return err
		}
		if err := json.Unmarshal(enum, &r.enum); err != nil {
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
	type ck struct{ comp, key, instance string }
	units := map[ck]int{}
	for _, r := range bound {
		owners[r.comp] = true
		via, why := writerOf(r)
		if why != "" {
			f.Undriven = append(f.Undriven, Omission{r.name, why})
			continue
		}
		vals, want, steady, why := ruleValues(r)
		if why != "" {
			f.Undriven = append(f.Undriven, Omission{r.name, why})
			continue
		}
		k := ck{r.comp, r.key, r.instance}
		ui, ok := units[k]
		if !ok {
			s := Series{Owner: r.comp, Lane: rules.Lane(r.lane), Key: r.key, Instance: r.instance, Writer: via}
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
			if levels == 2 {
				f.Units[len(f.Units)-1].alt = altValue(r, vals[0], vals[1])
			}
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
			f.Undriven = append(f.Undriven, Omission{r.name, cmp.Or(steady, "no value in the palette fires it")})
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
		if u.alt != nil && !altFits(r, u.alt) {
			u.alt = nil // a second rule on the key fires on it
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
func ruleValues(r componentRule) (vals []any, want []int, steady, why string) {
	j, err := compileRule(r)
	if err != nil {
		return nil, nil, "", "its criteria do not compile: " + err.Error()
	}
	if j.ReadsVariables() {
		return nil, nil, "", "it reads a variable, which a constant stream does not move"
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
	if j.ReadsWindow() || j.ReadsAge() {
		// The key is landed steadily, so the rule is evaluated and costed on
		// every sample, but no run is long enough to fire it.
		return []any{palette[0]}, nil, "it fires only on a trend over hours of samples and a process's age, which no run's length reaches; its key is landed steadily, so its evaluation is costed", ""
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
		return nil, nil, "", "no value in the palette clears it"
	}
	if fire == nil {
		return []any{clear}, nil, "", ""
	}
	return []any{clear, fire}, []int{0, 1}, "", ""
}

// altValue is a value of r's key, other than its clearing and firing
// values, that r does not fire on: one it clears on first, else one it
// holds on (decides nothing). It is drawn from the key's allowed values when
// its type names them, else from the palette; nil when none is found.
func altValue(r componentRule, clear, fire any) any {
	var cands []any
	switch {
	case rules.Lane(r.lane) == rules.LaneMetric:
		for _, v := range numberPalette {
			cands = append(cands, v)
		}
	case len(r.enum) > 0:
		for _, v := range r.enum {
			cands = append(cands, v)
		}
	default:
		for _, v := range textPalette {
			cands = append(cands, v)
		}
	}
	j, err := compileRule(r)
	if err != nil {
		return nil
	}
	var held any
	for _, v := range cands {
		if v == clear || v == fire {
			continue
		}
		a, err := j.Decide(rules.Sample{Value: v, Key: r.key})
		switch {
		case err != nil:
		case a == rules.Clear:
			return v
		case a == rules.Hold && held == nil:
			held = v
		}
	}
	return held
}

// altFits is whether r reads v without error and does not fire on it.
func altFits(r componentRule, v any) bool {
	j, err := compileRule(r)
	if err != nil {
		return false
	}
	a, err := j.Decide(rules.Sample{Value: v, Key: r.key})
	return err == nil && a != rules.Fire
}

// writerOf is the writer class that lands r's key: the push lane for a
// collected key, an outpost's probe lane for an outpost-probe key (under the
// endpoint a transport binding names), the process for a platform key. why
// is set when no writer the bench has lands it.
func writerOf(r componentRule) (Writer, string) {
	class, reserved := writerclass.Reserved(r.key)
	switch {
	case !reserved:
		return WriterPush, ""
	case class == writerclass.OutpostProbe && r.instance == "":
		return 0, "its probe key lands only under an endpoint, and the rule is bound where no endpoint names one"
	case class == writerclass.OutpostProbe:
		return WriterProbe, ""
	case class == writerclass.Platform:
		return WriterPlatform, ""
	}
	return 0, "its key is a command's lifecycle event, which no sample lane lands"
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

// readSustains are every event rule's fire and clear sustains, by rule id,
// each the longest of the rule's own and its bindings' overrides.
func readSustains(ctx context.Context, conn *pgx.Conn) (map[string][2]float64, error) {
	out := map[string][2]float64{}
	for _, tier := range []string{"component", "system"} {
		rows, err := conn.Query(ctx, `select r.id::text,
				greatest(extract(epoch from r.fire_sustain), coalesce(max(extract(epoch from b.fire_sustain)), 0))::float8,
				greatest(extract(epoch from r.clear_sustain), coalesce(max(extract(epoch from b.clear_sustain)), 0))::float8
			from `+tier+`_event_rule r left join `+tier+`_event_rule_binding b on b.rule_id = r.id group by r.id`)
		if err != nil {
			return nil, fmt.Errorf("evalbench: read the %s event rules' sustains: %w", tier, err)
		}
		for rows.Next() {
			var id string
			var fire, clear float64
			if err := rows.Scan(&id, &fire, &clear); err != nil {
				rows.Close()
				return nil, err
			}
			out[id] = [2]float64{fire, clear}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return out, nil
}
