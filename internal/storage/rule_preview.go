package storage

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/transport"
)

// The preview's bounds (#959).
const (
	// RulePreviewWindow is how far back a preview judges samples.
	RulePreviewWindow = 24 * time.Hour
	// RulePreviewRowCap bounds the window samples a preview reads, taken a
	// whole series at a time: a series that would pass it is not read, and
	// the preview says how many series it judged of how many.
	RulePreviewRowCap = 5000
	// RulePreviewSeedLookback is how far before the window a series' starting
	// state is looked for: its newest decisive sample (one that fires or
	// clears) within it. A series with none starts unknown.
	RulePreviewSeedLookback = 7 * 24 * time.Hour
	// RulePreviewSeedProbe bounds the samples one series' seed probe reads,
	// newest first, looking for a decisive one.
	RulePreviewSeedProbe = 256
	// RulePreviewOwnerCap bounds the components a preview judges, the bound
	// every rule kind's preview takes (#3329): past it the rest are counted,
	// not judged.
	RulePreviewOwnerCap = 200
)

// rulePreviewRowCap is RulePreviewRowCap; a variable only so a test can
// lower it.
var rulePreviewRowCap = RulePreviewRowCap

// rulePreviewOwnerCap is RulePreviewOwnerCap, a variable for the same reason.
var rulePreviewOwnerCap = RulePreviewOwnerCap

// RulePreviewSpec is a candidate rule: what it reads and its criteria, and
// where it is judged (#3329), as every rule kind's preview chooses: at the
// point given (a product's components, one component, or the components with
// an endpoint on a transport), else where the saved rule RuleID is bound, else
// on every component. Sustains are not part of it: a preview ignores them.
type RulePreviewSpec struct {
	SampleKey string
	Fire      rules.Criteria
	Clear     *rules.Criteria
	// FireGiven and ClearGiven say the draft gave the criteria: they stand
	// in for those in force on every series. A saved rule's criteria the
	// draft leaves alone are read on each series as its bindings make them
	// (each override field by field), as the system tier's preview reads
	// them (#3333). ClearGiven with a nil Clear is a clear given as none:
	// the negation of the fire criteria (clear_negates).
	FireGiven, ClearGiven bool
	// RuleID is the saved rule the candidate edits, "" for a new one: with
	// no point, the preview evaluates on the components its bindings reach.
	RuleID string
	// Product, Component and Transport are the point, by name or uuid (a
	// component by name within the read scope, a transport by name); at most
	// one. A transport point evaluates the series of its endpoints alone, as
	// a binding there reaches them.
	Product, Component, Transport string
	// VariableRead is the caller's variable read scope (#3255): criteria
	// reading a variable need it over every owner they evaluate on
	// (ErrCriteriaVariableForbidden). It grants nothing else.
	VariableRead scope.Set
}

// RulePreviewSeries is a series the candidate holds in force now (since the
// fire transition in the window that brought it in, or nil when it was in force
// before the window began), or one whose starting state is unknown.
type RulePreviewSeries struct {
	ComponentID, ComponentName, Instance string
	Since                                *time.Time
}

// RulePreviewTransition is a transition the candidate would have written: fire or
// clear, on a series, at the sample that moved it.
type RulePreviewTransition struct {
	ComponentID, ComponentName, Instance, Kind string
	At                                         time.Time
}

// RulePreview is what a candidate rule would have done.
type RulePreview struct {
	InForce     []RulePreviewSeries
	Transitions []RulePreviewTransition
	// StateUnknown are the series with no decisive sample within the seed
	// lookback: their first decisive sample in the window set their state
	// without a transition, since whether it moved anything is not known.
	StateUnknown []RulePreviewSeries
	Window       time.Duration
	Since, Until time.Time
	RowCap       int
	// SeriesJudged of SeriesTotal series were judged whole; Truncated when
	// a cap stopped the preview short of the rest.
	SeriesJudged, SeriesTotal int
	Truncated                 bool
	SustainsIgnored           bool
	// Owners are the components holding a series of the key, by id, at most
	// OwnerCap of OwnersTotal; OwnersJudged of them had every series judged.
	Owners                    []RulePreviewOwner
	OwnersJudged, OwnersTotal int
	OwnerCap                  int
}

// RulePreviewOwner is a component the preview judged, or would have judged
// but for a cap.
type RulePreviewOwner struct {
	ComponentID, ComponentName string
	Judged                     bool
}

// previewCandidate is a component the candidate selects, in scope.
type previewCandidate struct {
	id, name, typeName string
	// transportEndpoints names the component's endpoints on a transport
	// point: the instances a binding there reaches.
	transportEndpoints []string
}

// previewUnjudgeable is criteria a preview cannot evaluate: each sample is
// evaluated alone, so a window would always be empty and an age always 0.
func previewUnjudgeable(j *rules.Judge) bool { return j.ReadsWindow() || j.ReadsAge() }

// previewJudges compiles each pair of criteria a preview meets once, and
// reads each component's bindings of the rule once.
type previewJudges struct {
	rule EventRule
	// keys are the keys any of them reads through a relationship.
	keys     upstreamKeys
	base     *rules.Judge
	fire     rules.Criteria
	clear    *rules.Criteria
	compiled map[string]*rules.Judge
	bound    map[string][]bindingRow
}

func (pj *previewJudges) of(ctx context.Context, q querier, fire rules.Criteria, clear *rules.Criteria) (*rules.Judge, error) {
	key, _ := json.Marshal([]any{fire, clear})
	if string(key) == mustJSON([]any{pj.fire, pj.clear}) {
		return pj.base, nil
	}
	if j, ok := pj.compiled[string(key)]; ok {
		return j, nil
	}
	j, keys, err := compileEventRule(ctx, q, pj.rule, fire, clear)
	if err != nil {
		return nil, err
	}
	pj.keys = pj.keys.with(keys)
	if pj.compiled == nil {
		pj.compiled = map[string]*rules.Judge{}
	}
	pj.compiled[string(key)] = j
	return j, nil
}

func (pj *previewJudges) bindings(ctx context.Context, q querier, ruleID, comp string) ([]bindingRow, error) {
	if rows, ok := pj.bound[comp]; ok {
		return rows, nil
	}
	var raw []byte
	if err := q.QueryRow(ctx, `select `+componentBindingsSQL("$1::uuid", "$2::uuid"), comp, ruleID).Scan(&raw); err != nil {
		return nil, fmt.Errorf("storage: rule preview bindings: %w", err)
	}
	rows, err := decodeBindings(raw)
	if err != nil {
		return nil, err
	}
	if pj.bound == nil {
		pj.bound = map[string][]bindingRow{}
	}
	pj.bound[comp] = rows
	return rows, nil
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// previewSample is one sample a preview judges: id its arrival order, unless
// folded, a sample a block gave the metric lane's series read, whose arrival
// order its block did not keep (ADR-1530).
type previewSample struct {
	id     int64
	ts     time.Time
	value  any
	folded bool
}

// PreviewEventRule judges a candidate rule without writing anything (#959),
// in a read-only transaction, the way the ingest would have judged its
// samples with no sustains. Its reads are driven from the components the
// candidate selects within the visible scope (the selection is SQL, so an
// unselected row costs nothing): each one's instances of the key by a
// loose index skip, then per series an index probe for its starting state
// (the newest decisive sample within RulePreviewSeedLookback before the
// window; none, and the series is reported unknown) and a bounded probe of
// its window. A window sample older than one that arrived before it is
// history, as the ingest's stale check makes it, and decides nothing. A fire
// out of force is a fire transition, a clear in force a clear transition; the series in
// force at the end are in force now. The criteria compile once and every
// sample runs under the criteria budget (a sample it cannot judge holds).
// The window reads stop, a whole series at a time, at the row cap. Criteria that
// read a value through a relationship follow that value's history too
// (upstream_preview.go).
func (p *PG) PreviewEventRule(ctx context.Context, spec RulePreviewSpec, visible scope.Set) (*RulePreview, error) {
	tx, err := p.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, fmt.Errorf("storage: begin rule preview: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	r := EventRule{SampleKey: spec.SampleKey, FireCriteria: spec.Fire, ClearCriteria: spec.Clear}
	if err := resolveRuleLane(ctx, tx, &r); err != nil {
		return nil, err
	}
	judge, keys, err := compileEventRule(ctx, tx, r, spec.Fire, spec.Clear)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrEventRuleInvalid, err)
	}
	if previewUnjudgeable(judge) {
		// A preview evaluates each sample alone, so a window would always be
		// empty, an age always 0, and a trend never move: refused, not
		// answered wrong (#1985).
		return nil, invalidRule("a preview evaluates each sample alone, so criteria that read window or age cannot be previewed")
	}
	reach, err := previewEventReach(ctx, tx, spec, visible)
	if err != nil {
		return nil, err
	}
	typeID, err := previewTypeID(ctx, tx, r.SampleLane, r.SampleKey)
	if err != nil {
		return nil, err
	}
	until, err := dbNow(ctx, tx)
	if err != nil {
		return nil, err
	}
	days, err := p.metricLane(ctx, tx)
	if err != nil {
		return nil, err
	}
	since := until.Add(-RulePreviewWindow)
	out := &RulePreview{Window: RulePreviewWindow, Since: since, Until: until, RowCap: rulePreviewRowCap, SustainsIgnored: true,
		InForce: []RulePreviewSeries{}, Transitions: []RulePreviewTransition{}, StateUnknown: []RulePreviewSeries{}, Owners: []RulePreviewOwner{},
		OwnerCap: rulePreviewOwnerCap}

	cands, err := previewCandidates(ctx, tx, reach, visible)
	if err != nil {
		return nil, err
	}
	byID := map[string]previewCandidate{}
	candIDs := make([]string, 0, len(cands))
	for _, c := range cands {
		byID[c.id] = c
		candIDs = append(candIDs, c.id)
	}
	type series struct{ component, instance string }
	var found []series
	if len(candIDs) > 0 {
		rows, err := tx.Query(ctx, previewInstancesSQL(r.SampleLane, days), typeID, candIDs)
		if err != nil {
			return nil, fmt.Errorf("storage: rule preview series: %w", err)
		}
		for rows.Next() {
			var k series
			if err := rows.Scan(&k.component, &k.instance); err != nil {
				rows.Close()
				return nil, err
			}
			found = append(found, k)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	// Each series is evaluated by the criteria in force on it (#3333): a
	// saved rule as the bindings reaching its component and instance make
	// it, the draft's criteria standing in for those it gives; a series its
	// bindings switch the rule off on is not evaluated, nor one whose
	// criteria in force read window or age. Criteria reading variables
	// evaluate each component by its own (#3255), and only a component the
	// caller may read them on: the outcome would read their values back.
	judges := previewJudges{rule: r, keys: keys, base: judge, fire: spec.Fire, clear: spec.Clear}
	judgeOf := map[series]*rules.Judge{}
	vars := map[string]map[string]float64{}
	var covered map[string]bool
	var ends upstreamEnds
	var all []series
	for _, k := range found {
		if spec.Transport != "" && !slices.Contains(byID[k.component].transportEndpoints, k.instance) {
			continue
		}
		j := judge
		if spec.RuleID != "" {
			bound, err := judges.bindings(ctx, tx, spec.RuleID, k.component)
			if err != nil {
				return nil, err
			}
			levels := levelsFor(bound, EventRule{ID: spec.RuleID}, k.instance)
			e, on := effectiveRule(EventRule{ID: spec.RuleID, FireCriteria: spec.Fire, ClearCriteria: spec.Clear, Enabled: true}, levels)
			reached := slices.ContainsFunc(levels, func(b *bindingRow) bool { return b != nil })
			// Switched off by its bindings, or, with no point, reached by
			// none (a transport binding reaches its endpoints' series, not
			// the component's others): not evaluated, as ingest never does.
			if (!on && reached) || (!reached && !previewHasPoint(spec)) {
				continue
			}
			fire, clear := e.FireCriteria, e.ClearCriteria
			if spec.FireGiven {
				fire = spec.Fire
			}
			if spec.ClearGiven {
				clear = spec.Clear
			}
			if j, err = judges.of(ctx, tx, fire, clear); err != nil || previewUnjudgeable(j) {
				continue
			}
		}
		if j.ReadsVariables() {
			if covered == nil {
				keep, err := previewVariableCandidates(ctx, tx, cands, spec.VariableRead)
				if err != nil {
					return nil, err
				}
				covered = map[string]bool{}
				for _, c := range keep {
					covered[c.id] = true
				}
			}
			if !covered[k.component] {
				continue
			}
			if _, ok := vars[k.component]; !ok {
				if vars[k.component], err = ownerVariables(ctx, tx, k.component, ""); err != nil {
					return nil, err
				}
			}
		}
		if reads := j.UpstreamReads(); len(reads) > 0 {
			if ends == nil {
				if ends, err = previewUpstreamEnds(ctx, tx, candIDs, visible); err != nil {
					return nil, err
				}
			}
			if ends.hides(k.component, reads) {
				continue
			}
		}
		judgeOf[k] = j
		all = append(all, k)
	}
	out.SeriesTotal = len(all)
	reading := map[string]bool{}
	for _, k := range all {
		if judgeOf[k].ReadsRelationshipInstances() {
			reading[k.component] = true
		}
	}
	instances, err := relationshipInstances(ctx, tx, slices.Sorted(maps.Keys(reading)))
	if err != nil {
		return nil, err
	}
	// Components in id order, each with its series: the owner cap takes the
	// first OwnerCap whole, so a component is judged with all its series or
	// not at all.
	slices.SortFunc(all, func(a, b series) int {
		if a.component != b.component {
			return strings.Compare(a.component, b.component)
		}
		return strings.Compare(a.instance, b.instance)
	})
	ownerAt := map[string]int{}
	for _, k := range all {
		if _, ok := ownerAt[k.component]; !ok {
			ownerAt[k.component] = len(out.Owners)
			out.Owners = append(out.Owners, RulePreviewOwner{ComponentID: k.component, ComponentName: byID[k.component].name})
		}
	}
	out.OwnersTotal = len(out.Owners)
	pending := map[string]int{}
	for _, k := range all {
		pending[k.component]++
	}

	typeIDs := map[string]string{}
	read := 0
	for _, k := range all {
		if ownerAt[k.component] >= rulePreviewOwnerCap {
			out.Truncated = true
			break
		}
		c := byID[k.component]
		j := judgeOf[k]
		decide := func(s previewStep) rules.Action {
			a, err := j.Decide(rules.Sample{Value: s.value, Key: r.SampleKey, Instance: k.instance,
				Component: rules.Component{Name: c.name, Type: c.typeName, RelationshipInstances: instances[c.id]},
				Variables: vars[c.id], Upstream: s.upstream})
			if err != nil {
				return rules.Hold
			}
			return a
		}
		own, n, more, err := previewSeries(ctx, tx, r.SampleLane, days, k.component, typeID, k.instance, since, rulePreviewRowCap-read, j.ReadsUpstream(), false)
		if err != nil {
			return nil, err
		}
		// What the rule reads through relationships has samples of its own to
		// follow, which count toward the cap with the series'.
		ups := map[rules.UpstreamKey][]previewSample{}
		for _, u := range j.UpstreamReads() {
			end, ok := ends[k.component][u.Type]
			if !ok || more {
				continue
			}
			lane := judges.keys[u.Key].lane
			if typeIDs[u.Key] == "" {
				if typeIDs[u.Key], err = previewTypeID(ctx, tx, lane, u.Key); err != nil {
					return nil, err
				}
			}
			var m int
			if ups[u], m, more, err = previewSeries(ctx, tx, lane, days, end.component, typeIDs[u.Key], end.instance, since, rulePreviewRowCap-read-n, true, true); err != nil {
				return nil, err
			}
			n += m
		}
		if more {
			out.Truncated = true
			break
		}
		read += n
		steps := previewSteps(own, ups, ends.related(k.component))
		begins, _ := slices.BinarySearchFunc(steps, since, func(s previewStep, at time.Time) int { return s.ts.Compare(at) })
		known, inForce := false, false
		for _, s := range slices.Backward(steps[:begins]) {
			switch decide(s) {
			case rules.Fire:
				known, inForce = true, true
			case rules.Clear:
				known = true
			default:
				continue
			}
			break
		}
		if !known {
			out.StateUnknown = append(out.StateUnknown, RulePreviewSeries{ComponentID: k.component, ComponentName: c.name, Instance: k.instance})
		}
		var firedAt *time.Time
		for _, s := range steps[begins:] {
			a := decide(s)
			switch {
			case a == rules.Hold:
				continue
			case !known:
				known, inForce = true, a == rules.Fire
				continue
			case a == rules.Fire && !inForce:
				inForce = true
				at := s.ts
				firedAt = &at
				out.Transitions = append(out.Transitions, RulePreviewTransition{ComponentID: k.component, ComponentName: c.name, Instance: k.instance, Kind: "fire", At: s.ts})
			case a == rules.Clear && inForce:
				inForce, firedAt = false, nil
				out.Transitions = append(out.Transitions, RulePreviewTransition{ComponentID: k.component, ComponentName: c.name, Instance: k.instance, Kind: "clear", At: s.ts})
			}
		}
		if inForce {
			out.InForce = append(out.InForce, RulePreviewSeries{ComponentID: k.component, ComponentName: c.name, Instance: k.instance, Since: firedAt})
		}
		out.SeriesJudged++
		if pending[k.component]--; pending[k.component] == 0 {
			out.Owners[ownerAt[k.component]].Judged = true
			out.OwnersJudged++
		}
	}
	if len(out.Owners) > rulePreviewOwnerCap {
		out.Owners = out.Owners[:rulePreviewOwnerCap]
	}
	return out, nil
}

// previewTypeID is the catalog id of a key on a lane.
func previewTypeID(ctx context.Context, q querier, lane rules.Lane, key string) (string, error) {
	_, typeTable, _ := laneTables(lane)
	var id string
	if err := q.QueryRow(ctx, `select t.id::text from `+catalogRows(typeTable, "")+` t where t.name = $1`, key).Scan(&id); err != nil {
		return "", fmt.Errorf("storage: rule preview key: %w", err)
	}
	return id, nil
}

// judgedInArrival is the window samples the ingest would have judged, in the
// order it judged them: a sample is history (decides nothing) when one that
// arrived before it (a lower id) is newer (a later ts), which is the ingest's
// stale check. The rest arrive in time order, so they are returned by time.
// A folded sample (a block's, ADR-1530) has no arrival order to compare: it
// is taken as arriving in time order, so it is never history and makes no
// other sample history, and one instant's folded samples keep the order the
// window, newest first, read them in.
func judgedInArrival(window []previewSample) []previewSample {
	sorted := slices.Clone(window)
	sort.SliceStable(sorted, func(i, j int) bool {
		a, b := sorted[i], sorted[j]
		if !a.ts.Equal(b.ts) {
			return a.ts.Before(b.ts)
		}
		if a.folded != b.folded {
			return a.folded
		}
		return !a.folded && a.id < b.id
	})
	keep := make([]bool, len(sorted))
	minAbove := int64(math.MaxInt64) // the lowest id among strictly newer raw samples
	for i := len(sorted) - 1; i >= 0; {
		j := i
		groupMin := int64(math.MaxInt64)
		for j >= 0 && sorted[j].ts.Equal(sorted[i].ts) {
			keep[j] = sorted[j].folded || sorted[j].id < minAbove
			if !sorted[j].folded {
				groupMin = min(groupMin, sorted[j].id)
			}
			j--
		}
		minAbove = min(minAbove, groupMin)
		i = j
	}
	out := make([]previewSample, 0, len(sorted))
	for i, s := range sorted {
		if keep[i] {
			out = append(out, s)
		}
	}
	return out
}

// eventReach is where a component event rule's preview judges it: a
// predicate over the component row c, with its one argument.
type eventReach struct {
	pred      string
	arg       any
	transport string
}

// countSet is how many of vs are set.
func countSet(vs ...string) int {
	n := 0
	for _, v := range vs {
		if v != "" {
			n++
		}
	}
	return n
}

// previewHasPoint reports whether a preview names a point to evaluate at.
func previewHasPoint(spec RulePreviewSpec) bool {
	return spec.Product != "" || spec.Component != "" || spec.Transport != ""
}

// previewEventReach resolves a preview's point within the caller's read
// scope (#3329), as every rule kind's preview does: a product by name or
// uuid (a catalog read), a component by name within the read scope, so one
// that does not exist and one the caller may not read are refused alike.
// With no point, the saved rule's bindings (its products, components and
// transports), else every component.
func previewEventReach(ctx context.Context, q querier, spec RulePreviewSpec, visible scope.Set) (eventReach, error) {
	switch {
	case countSet(spec.Product, spec.Component, spec.Transport) > 1:
		return eventReach{}, invalidRule("a preview evaluates at one point at most: a product, a component or a transport")
	case spec.Transport != "":
		tr, ok := transport.ByName(spec.Transport)
		if !ok {
			return eventReach{}, invalidRule("transport %q is not one this server speaks", spec.Transport)
		}
		return eventReach{pred: "exists (select 1 from endpoint e where e.component = c.id and e.transport = $1)", arg: tr.Name, transport: tr.Name}, nil
	case spec.Component != "":
		c, err := scopedByNameInScope(ctx, q, componentConfig, spec.Component, "component", visible)
		if err != nil {
			return eventReach{}, invalidRule("component %q: %v", spec.Component, ErrComponentNotFound)
		}
		return eventReach{pred: "c.id = $1::uuid", arg: c.ID}, nil
	case spec.Product != "":
		var id string
		if err := q.QueryRow(ctx, `select x.id::text from `+refRows("product", spec.Product)+` x where x.`+catalogRefCol(spec.Product)+` = $1`,
			spec.Product).Scan(&id); err != nil {
			return eventReach{}, invalidRule("product %q does not exist", spec.Product)
		}
		return eventReach{pred: "c.product_id = $1::uuid", arg: id}, nil
	case spec.RuleID != "":
		return eventReach{pred: `exists (select 1 from component_event_rule_binding b where b.rule_id = $1::uuid
			and (b.component_id = c.id or b.product_id = c.product_id
				or (b.transport is not null and exists (select 1 from endpoint e where e.component = c.id and e.transport = b.transport))))`,
			arg: spec.RuleID}, nil
	}
	return eventReach{pred: "$1::bool", arg: true}, nil
}

// previewCandidates is the components a preview's reach selects within the
// visible scope, in one statement.
func previewCandidates(ctx context.Context, q querier, reach eventReach, visible scope.Set) ([]previewCandidate, error) {
	f := newReadFilter(componentTable, visible, 3)
	rows, err := q.Query(ctx, f.With+` select c.id::text, c.name, coalesce(ct.name, ''),
			coalesce((select array_agg(ep.name order by ep.name) from endpoint ep where ep.component = c.id and ep.transport = $2), '{}')
		from component c left join product pr on pr.id = c.product_id left join component_type ct on ct.id = pr.component_type_id
		where `+f.Pred("c.id")+` and `+reach.pred+`
		order by c.id`, append([]any{reach.arg, reach.transport}, f.Args...)...)
	if err != nil {
		return nil, fmt.Errorf("storage: rule preview selection: %w", err)
	}
	defer rows.Close()
	var out []previewCandidate
	for rows.Next() {
		var c previewCandidate
		if err := rows.Scan(&c.id, &c.name, &c.typeName, &c.transportEndpoints); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// previewInstancesSQL lists each candidate component's instances of a key
// ($1 the type id, $2 the component ids) by a loose index skip on the
// series index: one probe per instance, never a scan of the key's samples.
// days is the metric lane's days (metricLane); the other lanes take none.
func previewInstancesSQL(lane rules.Lane, _ string) string {
	if lane == rules.LaneMetric {
		// The candidates' component series of the key that hold a sample,
		// in a raw row or a block (metricStoredSQL).
		return `select distinct s.owner_id::text, s.instance from metric_series s
			where s.owner_id = any($2::uuid[]) and s.owner_kind = 'component' and s.metric_type_id = $1::uuid
			  and s.provenance in ('observed', 'calculated') and ` + metricStoredSQL("s.id") + `
			order by 1, 2`
	}
	table, typeTable, _ := laneTables(lane)
	return fmt.Sprintf(`with recursive inst(component_id, instance) as (
			select c.id, (select s.instance from %[1]s s where s.component_id = c.id and s.%[2]s_id = $1::uuid
				order by s.instance limit 1)
			from unnest($2::uuid[]) as c(id)
			union all
			select i.component_id, (select s.instance from %[1]s s where s.component_id = i.component_id and s.%[2]s_id = $1::uuid
				and s.instance > i.instance order by s.instance limit 1)
			from inst i where i.instance is not null
		)
		select component_id::text, instance from inst where instance is not null order by component_id, instance`, table, typeTable)
}

// previewSeedSQL reads a series' samples before the window, newest first,
// within the lookback ($1 component, $2 type id, $3 instance, $4 since, $5
// the lookback's start, $6 the probe's bound): an index probe. days is the
// metric lane's days (metricLane): the metric lane reads through the series
// read (ADR-1530), so a folded day seeds as its raw rows did.
func previewSeedSQL(lane rules.Lane, days string) string { return previewSeedWhereSQL(lane, days, "") }

// previewSeedWhereSQL is previewSeedSQL over the property lane's samples that
// also meet where, an SQL condition on s ("" for all).
func previewSeedWhereSQL(lane rules.Lane, days, where string) string {
	if lane == rules.LaneMetric {
		return `select r.ord, r.ts, r.value, r.folded from metric_series s
		cross join lateral (` + metricReadSQL("s.id", "$5", "$4", days) + `) r
		where s.owner_id = $1::uuid and s.owner_kind = 'component' and s.metric_type_id = $2::uuid and s.instance = $3
		  and s.provenance in ('observed', 'calculated')
		order by r.ts desc, s.id desc, ` + metricLineageOrder("r", true) + ` limit $6`
	}
	table, typeTable, value := laneTables(lane)
	return fmt.Sprintf(`select s.id, s.ts, %[3]s, false from %[1]s s
		where s.component_id = $1::uuid and s.%[2]s_id = $2::uuid and s.instance = $3 and s.ts < $4 and s.ts >= $5%[4]s
		order by s.ts desc limit $6`, table, typeTable, value, andWhere(where))
}

// previewWindowSQL reads a series' samples in the window ($1 component, $2
// type id, $3 instance, $4 since, $5 the bound): an index probe. days is the
// metric lane's days, as previewSeedSQL takes it.
func previewWindowSQL(lane rules.Lane, days string) string {
	return previewWindowWhereSQL(lane, days, "")
}

// previewWindowWhereSQL is previewWindowSQL as previewSeedWhereSQL is
// previewSeedSQL.
func previewWindowWhereSQL(lane rules.Lane, days, where string) string {
	if lane == rules.LaneMetric {
		return `select r.ord, r.ts, r.value, r.folded from metric_series s
		cross join lateral (` + metricReadSQL("s.id", "$4", "'infinity'::timestamptz", days) + `) r
		where s.owner_id = $1::uuid and s.owner_kind = 'component' and s.metric_type_id = $2::uuid and s.instance = $3
		  and s.provenance in ('observed', 'calculated')
		order by r.ts desc, s.id desc, ` + metricLineageOrder("r", true) + ` limit $5`
	}
	table, typeTable, value := laneTables(lane)
	return fmt.Sprintf(`select s.id, s.ts, %[3]s, false from %[1]s s
		where s.component_id = $1::uuid and s.%[2]s_id = $2::uuid and s.instance = $3 and s.ts >= $4%[4]s
		order by s.ts desc limit $5`, table, typeTable, value, andWhere(where))
}

func andWhere(where string) string {
	if where == "" {
		return ""
	}
	return " and " + where
}

// previewProbe runs one per-series probe.
func previewProbe(ctx context.Context, tx pgx.Tx, sql string, args ...any) ([]previewSample, error) {
	rows, err := tx.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("storage: rule preview probe: %w", err)
	}
	defer rows.Close()
	var out []previewSample
	for rows.Next() {
		var s previewSample
		if err := rows.Scan(&s.id, &s.ts, &s.value, &s.folded); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// previewVariableCandidates keeps the candidates the caller's variable read
// covers: a preview of criteria reading variables judges no other.
func previewVariableCandidates(ctx context.Context, tx pgx.Tx, cands []previewCandidate, varRead scope.Set) ([]previewCandidate, error) {
	if varRead.All || len(cands) == 0 {
		return cands, nil
	}
	ids := make([]string, 0, len(cands))
	for _, c := range cands {
		ids = append(ids, c.id)
	}
	vf := newReadFilter(componentTable, varRead, 2)
	rows, err := tx.Query(ctx, vf.With+`select id::text from component where id = any($1::uuid[]) and `+vf.Pred("id"), append([]any{ids}, vf.Args...)...)
	if err != nil {
		return nil, fmt.Errorf("storage: preview variable read: %w", err)
	}
	keep, err := scanNames(rows, "preview variable read")
	if err != nil {
		return nil, err
	}
	out := cands[:0:0]
	for _, c := range cands {
		if slices.Contains(keep, c.id) {
			out = append(out, c)
		}
	}
	return out, nil
}
