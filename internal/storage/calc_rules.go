package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

// CalcRule is the authored config that derives one output key on an owner
// from aliased inputs (#995, epic #525): a sibling of EventRule (ADR-0144
// ruling 1). It reads Inputs (sample keys held by id, each bound by its
// Alias, #1018), reduces them with Reduce (an expression over the aliases),
// and writes OutputKey on each owner a binding of it reaches (#3256): a
// component rule (OwnerKind component, the component_calc_rule catalog) on
// the components of a product it is bound to and the components it is bound
// to, a system rule (system_calc_rule) on the systems of a standard and the
// systems. Version bumps on every update. Official rules would ship with the
// boot seed and are read-only; none ships yet.
type CalcRule struct {
	ID          string
	Name        string
	Label       string
	Description string
	OwnerKind   string
	Inputs      []rules.CalcInput
	Reduce      rules.CalcReduce
	OutputKey   string
	OutputLane  rules.Lane
	Enabled     bool
	Official    bool
	Version     int
	CreatedAt   time.Time
	UpdatedAt   time.Time
	// CalcError is why the stored reduce does not compile against the
	// catalogs as they are now (an input key deleted or retyped, a row
	// written outside the gateway); nil when it compiles. Read beside the
	// rule, never stored or audited.
	CalcError *CalcFault `json:"-"`
	// CalcWarnings are the warnings the stored reduce compiles with
	// (#1021): notes, never a fault; the rule computes all the same.
	CalcWarnings []CalcFault `json:"-"`
	// outputType is the output's value type, from the catalog row the rule
	// holds by id on its recorded lane, never re-resolved by name; outputID
	// is that row's id.
	outputType string
	outputID   string
	// inputTypes are the inputs' value types, in order, from the catalog
	// rows the rule holds them by.
	inputTypes []string
	// candidate is a preview's unsaved rule: compiled each time, never
	// cached under an id and version it does not have.
	candidate bool
	// reduceFrom names the binding an overriding reduce came from (its id and
	// when it was written), so it compiles once per binding version; "" for
	// the rule's own.
	reduceFrom string
}

// CalcFault is a stored rule's compile error, or a warning, as a reader
// sees it: the field at fault, the 1-based line and column when the reduce's
// expression is what failed (0 otherwise), the message, and the diagnostic's
// code when a registered rule (#1021) gave it.
type CalcFault struct {
	Field   string
	Line    int
	Column  int
	Message string
	Code    string
}

// CalcRuleSpec is a rule to create, in the catalog of its OwnerKind.
type CalcRuleSpec struct {
	Name        string
	Label       string
	Description string
	OwnerKind   string
	Inputs      []rules.CalcInput
	Reduce      rules.CalcReduce
	OutputKey   string
	Enabled     *bool
	// VariableRead is the caller's variable read scope (#3255): a reduce
	// reading a variable needs it over every owner the rule evaluates on,
	// which for a catalog rule is all of them (ErrCriteriaVariableForbidden).
	VariableRead scope.Set
	// ComponentRead is the caller's component read scope: a system rule's
	// reduce reads the members of every system it is bound to, now and later,
	// so writing it takes an all-scope read (holdRuleToMemberRead,
	// ErrCalcRuleReduceForbidden). A component rule reads its own owner's keys.
	ComponentRead scope.Set
	// Point is, on a preview, the binding point to compute over (empty: the
	// saved rule's bindings, else every owner in scope); never stored.
	Point CalcRulePoint
	// Bind, on a create, binds the new rule at this point in the same
	// transaction, as every rule kind's create may (#3333): a point the rule
	// does not fit refuses the create and leaves no rule. BindRead and
	// BindAction are the caller's owner read and update scopes the bind is
	// held to, as CreateCalcRuleBinding holds them.
	Bind                 *CalcRuleBindingSpec
	BindRead, BindAction scope.Set
	// ReduceGiven is, on a preview of a saved rule, whether the draft gave
	// the reduce: it then stands in for every owner's binding override;
	// otherwise each owner computes by the reduce its bindings put in force
	// (#3333). Never stored.
	ReduceGiven bool
}

// CalcRulePatch carries an update; nil is unchanged. The owner kind is fixed
// at create: a rule for components and one for systems read their inputs
// differently, so changing it is a new rule.
type CalcRulePatch struct {
	Label       *string
	Description *string
	Inputs      *[]rules.CalcInput
	Reduce      *rules.CalcReduce
	OutputKey   *string
	Enabled     *bool
	// VariableRead is the caller's variable read scope (CalcRuleSpec's).
	VariableRead scope.Set
	// ComponentRead is the caller's component read scope (CalcRuleSpec's).
	ComponentRead scope.Set
}

// Calc rule sentinels.
var (
	ErrCalcRuleNotFound  = errors.New("storage: calc rule not found")
	ErrCalcRuleExists    = errors.New("storage: a calc rule already has that name")
	ErrCalcRuleOfficial  = errors.New("storage: an official calc rule is read-only")
	ErrCalcRuleInvalid   = errors.New("storage: calc rule is invalid")
	ErrCalcRuleForbidden = errors.New("storage: writing a calc rule needs an all-scope grant")
)

// CalcCycleError is a rule refused because it would close a loop in the key
// graph: it is ErrCalcRuleInvalid and rules.ErrCalcCycle, naming the chain.
type CalcCycleError struct {
	Cycle *rules.Cycle
}

func (e *CalcCycleError) Error() string {
	return fmt.Sprintf("%v: the rule closes a cycle in the calc key graph: %s (rules %s)",
		ErrCalcRuleInvalid, e.Cycle, strings.Join(e.Cycle.Rules, ", "))
}

func (e *CalcCycleError) Unwrap() []error { return []error{ErrCalcRuleInvalid, rules.ErrCalcCycle} }

// invalidCalc is a refusal naming the field at fault.
func invalidCalc(field, format string, a ...any) error {
	return fmt.Errorf("%w: %w", ErrCalcRuleInvalid, &rules.CalcError{Field: field, Err: fmt.Errorf(format, a...)})
}

// calcRuleSelect reads a tier's rule (aliased c) with its inputs (each key's
// name, id, lane and data type, read now from the row the input holds by id)
// and its output key's name and id, from whichever catalog its lane names.
func calcRuleSelect(t calcTier) string {
	return `select c.id, c.name, coalesce(c.label, ''), c.description, '` + t.kind + `',
	(select coalesce(jsonb_agg(jsonb_build_object('alias', i.alias, 'key', coalesce(ipt.name, imt.name),
			'key_id', coalesce(i.property_type_id, i.metric_type_id), 'lane', i.lane, 'data_type', coalesce(ipt.data_type, ''),
			'window_seconds', i.window_seconds, 'instance', i.instance,
			'window', i."window", 'zone', i.window_zone, 'fold', i.fold)
			order by i.position), '[]'::jsonb)
		from ` + t.input + ` i left join property_type ipt on ipt.id = i.property_type_id
		left join metric_type imt on imt.id = i.metric_type_id where i.rule_id = c.id),
	c.reduce, c.output_lane, coalesce(pt.name, mt.name, ''), coalesce(c.output_property_type_id, c.output_metric_type_id)::text,
	c.enabled, c.official, c.version, c.created_at, c.updated_at,
	case when c.output_lane = 'metric' then 'number' when pt.data_type = 'bool' then 'bool' else 'text' end
	from ` + t.rule + ` c
	left join property_type pt on pt.id = c.output_property_type_id
	left join metric_type mt on mt.id = c.output_metric_type_id`
}

func scanCalcRule(row pgx.Row) (CalcRule, error) {
	var r CalcRule
	var inputs, reduce []byte
	var lane string
	if err := row.Scan(&r.ID, &r.Name, &r.Label, &r.Description, &r.OwnerKind, &inputs, &reduce, &lane, &r.OutputKey, &r.outputID,
		&r.Enabled, &r.Official, &r.Version, &r.CreatedAt, &r.UpdatedAt, &r.outputType); err != nil {
		return r, err
	}
	r.OutputLane = rules.Lane(lane)
	var stored []struct {
		rules.CalcInput
		DataType string `json:"data_type"`
	}
	if err := json.Unmarshal(inputs, &stored); err != nil {
		return r, fmt.Errorf("storage: calc rule %q inputs: %w", r.Name, err)
	}
	r.Inputs = make([]rules.CalcInput, len(stored))
	r.inputTypes = make([]string, len(stored))
	for i, in := range stored {
		r.Inputs[i] = in.CalcInput
		r.inputTypes[i] = rules.ValueTypeFor(in.Lane, in.DataType)
	}
	if err := json.Unmarshal(reduce, &r.Reduce); err != nil {
		return r, fmt.Errorf("storage: calc rule %q reduce: %w", r.Name, err)
	}
	return r, nil
}

// readCalcRule reads one rule of a tier by name or uuid (a name is never
// uuid-shaped), optionally locking it FOR UPDATE (a rule write).
func readCalcRule(ctx context.Context, q querier, kind, ref string, lock bool) (CalcRule, error) {
	mode := ""
	if lock {
		mode = "update"
	}
	return readCalcRuleLocked(ctx, q, kind, ref, mode)
}

// readCalcRuleForBinding reads one rule of a tier for a binding write, its
// row FOR KEY SHARE: that waits on a rule write (FOR UPDATE), so a binding
// write and a rule edit or delete queue, but not on a serve, which holds the
// row FOR SHARE (calc_eval.go): a binding write never waits on a serve.
func readCalcRuleForBinding(ctx context.Context, q querier, kind, ref string) (CalcRule, error) {
	return readCalcRuleLocked(ctx, q, kind, ref, "key share")
}

func readCalcRuleLocked(ctx context.Context, q querier, kind, ref, mode string) (CalcRule, error) {
	t := calcTierOf(kind)
	sql := calcRuleSelect(t) + ` where c.id::text = $1 or c.id = (select e.id from ` + t.inEffect + ` e where e.name = $1)`
	if mode != "" {
		sql += ` for ` + mode + ` of c`
	}
	return readCalcRuleSQL(ctx, q, sql, ref)
}

func readCalcRuleSQL(ctx context.Context, q querier, sql, ref string) (CalcRule, error) {
	r, err := scanCalcRule(q.QueryRow(ctx, sql, ref))
	if errors.Is(err, pgx.ErrNoRows) {
		return r, ErrCalcRuleNotFound
	}
	if err != nil {
		return r, fmt.Errorf("storage: read calc rule %q: %w", ref, err)
	}
	return r, nil
}

// ListCalcRules lists every rule of a tier (kind), by name. Rules read like a
// catalog, so every rule is listed whatever the caller's scope.
func (p *PG) ListCalcRules(ctx context.Context, kind string) ([]CalcRule, error) {
	if err := checkCalcKind(kind); err != nil {
		return nil, err
	}
	rows, err := p.pool.Query(ctx, calcRuleSelect(calcTierOf(kind))+` order by c.name`)
	if err != nil {
		return nil, fmt.Errorf("storage: list calc rules: %w", err)
	}
	defer rows.Close()
	out := []CalcRule{}
	for rows.Next() {
		r, err := scanCalcRule(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		p.withCalcNotes(&out[i])
	}
	return out, nil
}

// withCalcFault sets r's CalcError from the catalogs as they are now (the
// key types its read resolved).
func (p *PG) withCalcFault(_ context.Context, r *CalcRule) (*CalcRule, error) {
	p.withCalcNotes(r)
	return r, nil
}

// GetCalcRule reads one rule of a tier by name or uuid, whatever the
// caller's scope.
func (p *PG) GetCalcRule(ctx context.Context, kind, ref string) (*CalcRule, error) {
	if err := checkCalcKind(kind); err != nil {
		return nil, err
	}
	r, err := readCalcRule(ctx, p.pool, kind, ref, false)
	if err != nil {
		return nil, err
	}
	return p.withCalcFault(ctx, &r)
}

// sampleKey is a key resolved in the catalogs: its lane, its value type,
// its id in its lane's catalog, and its name now.
type sampleKey struct {
	lane      rules.Lane
	valueType string
	dataType  string
	id        string
	name      string
}

// resolveSampleKey finds a key by name, in the catalog the ingest catalog
// resolves the name to (the same rule resolveRuleLane takes: an operator's row
// shadows an official one, #1307), or by id in either.
func resolveSampleKey(ctx context.Context, q querier, ref string) (sampleKey, bool, error) {
	// By id, either catalog; by name, the one row the search path resolves
	// the name to (namespace and catalog both).
	where, args := `id::text = $1`, []any{ref}
	var k sampleKey
	inProperty, inMetric := true, true
	if !isUUID(ref) {
		holders, err := nameHolders(ctx, q, ref)
		if err != nil {
			return k, false, err
		}
		h, _, _ := ResolveNameLane(ref, holders)
		inProperty, inMetric = h.Lane == "property", h.Lane == "metric"
		where, args = `name = $1 and namespace = $2`, []any{ref, h.Namespace}
	}
	if !inProperty && !inMetric {
		return k, false, nil
	}
	err := pgx.ErrNoRows
	if inProperty {
		err = q.QueryRow(ctx, `select id::text, name, data_type from property_type where `+where, args...).Scan(&k.id, &k.name, &k.dataType)
	}
	if err == nil {
		k.lane = rules.LaneProperty
		k.valueType = rules.ValueTypeFor(k.lane, k.dataType)
		return k, true, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return k, false, fmt.Errorf("storage: resolve sample key %q: %w", ref, err)
	}
	if inMetric {
		err = q.QueryRow(ctx, `select id::text, name from metric_type where `+where, args...).Scan(&k.id, &k.name)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return k, false, nil
	}
	if err != nil {
		return k, false, fmt.Errorf("storage: resolve sample key %q: %w", ref, err)
	}
	k.lane, k.valueType = rules.LaneMetric, rules.ValueNumber
	return k, true, nil
}

// SampleKeyRef is a sample key as the catalogs hold it: its lane, data
// type (a property's), id and name.
type SampleKeyRef struct {
	Lane         rules.Lane
	DataType, ID string
	Name         string
}

// ResolveSampleKey finds a key by name (a property first, then a metric) or
// by id; ErrSampleKeyNotFound when neither catalog holds it.
func (p *PG) ResolveSampleKey(ctx context.Context, ref string) (SampleKeyRef, error) {
	k, ok, err := resolveSampleKey(ctx, p.pool, ref)
	if err != nil {
		return SampleKeyRef{}, err
	}
	if !ok {
		return SampleKeyRef{}, ErrSampleKeyNotFound
	}
	return SampleKeyRef{Lane: k.lane, DataType: k.dataType, ID: k.id, Name: k.name}, nil
}

// resolveCalcInputs resolves each input's key (by its id once held, else by
// the name or id the author gave) to the catalog row it reads, setting its
// name, id and lane and the rule's input value types. health is refused by
// its name as a plain input (a fold of it is the compile check's to judge:
// a system rule's, ADR-3171); a key neither catalog holds is refused on its
// field.
func resolveCalcInputs(ctx context.Context, q querier, r *CalcRule) error {
	r.inputTypes = make([]string, len(r.Inputs))
	for i, in := range r.Inputs {
		ref := in.Key
		if in.KeyID != "" {
			ref = in.KeyID
		}
		k, ok, err := resolveSampleKey(ctx, q, ref)
		if err != nil {
			return err
		}
		if !ok {
			return invalidCalc(fmt.Sprintf("inputs[%d].key", i), "%q is not a registered property or metric", in.Key)
		}
		if k.name == healthKey && in.Fold == "" {
			return invalidCalc(fmt.Sprintf("inputs[%d].key", i), "%s may not be an input: an alarm moves it, so a rule reading it could feed back through an event rule; a system rule may fold it (time_in_state over a window)", healthKey)
		}
		r.Inputs[i] = rules.CanonicalFoldInput(rules.CalcInput{Alias: in.Alias, Key: k.name, KeyID: k.id, Lane: k.lane, Window: in.Window,
			Instance: in.Instance, WindowExpr: in.WindowExpr, Zone: in.Zone, Fold: in.Fold})
		r.inputTypes[i] = k.valueType
	}
	return nil
}

// calcChecks says which of a rule's parts to validate: all of them on
// create; on update only what changed from the stored rule, so a rule whose
// input key was since deleted can still be relabelled or disabled.
type calcChecks struct {
	compile, output bool
}

var calcCheckAll = calcChecks{compile: true, output: true}

// prepareCalcRule validates a rule, resolving its output key's id and lane.
// The checks, in order:
//
//   - the name and the owner kind (the tier);
//   - every input key is registered, resolved to the row it reads by id
//     (resolveCalcInputs), and health is neither an input nor the output
//     (#525 decision 3: an alarm moves health, so a rule reading it could
//     feed back through an event rule, and health has its own producer, the
//     rollup);
//   - the reduce compiles against the inputs and yields the output key's
//     type (rules.CompileCalc), and every fold's window reaches no further
//     back than its tier keeps (checkFoldTiers);
//   - an enabled rule closes no loop in the graph of every enabled rule's
//     input keys to its output key, both tiers' (rules.CalcCycle), and
//     shares its output key with no other enabled rule of its tier where
//     their bindings could reach one owner (checkCalcWriters), both read
//     under a transaction lock so two writes cannot each close half of a
//     loop or both take a key on one owner (checkCalcGraph);
//   - the output key is one no collection writes (collectedBy).
func (p *PG) prepareCalcRule(ctx context.Context, q txQuerier, r *CalcRule, check calcChecks, outIDs *[2]any) error {
	if err := checkCalcKind(r.OwnerKind); err != nil {
		return err
	}
	if err := ValidateName(calcTierOf(r.OwnerKind).rule, r.Name); err != nil {
		return fmt.Errorf("%w: %w", ErrCalcRuleInvalid, err)
	}
	if err := resolveCalcInputs(ctx, q, r); err != nil {
		return err
	}
	// A calc rule's output is a key it owns, never one of the reserved
	// family's (ADR-0161): a native probe key is the outpost's observation, and
	// health is the rollup's (#525 decision 3).
	if c, ok := writerclass.Reserved(r.OutputKey); ok {
		return invalidCalc("output_key", "%s", writerclass.Refusal(c, strings.TrimSpace(r.OutputKey), writerclass.CalcRule, ""))
	}
	out, ok, err := resolveSampleKey(ctx, q, r.OutputKey)
	if err != nil {
		return err
	}
	if !ok {
		return invalidCalc("output_key", "%q is not a registered property or metric", r.OutputKey)
	}
	r.OutputLane, r.OutputKey, r.outputID, r.outputType = out.lane, out.name, out.id, out.valueType
	*outIDs = [2]any{nil, nil}
	if out.lane == rules.LaneProperty {
		outIDs[0] = out.id
	} else {
		outIDs[1] = out.id
	}
	if check.compile {
		if _, err := rules.CompileCalc(r.OwnerKind, typedInputs(*r), r.Reduce, out.valueType); err != nil {
			return fmt.Errorf("%w: %w", ErrCalcRuleInvalid, err)
		}
		if err := p.checkFoldTiers(ctx, q, *r); err != nil {
			return err
		}
	}
	if r.Enabled {
		if err := checkCalcGraph(ctx, q, *r, *outIDs); err != nil {
			return err
		}
	}
	if check.output {
		if err := collectedBy(ctx, q, r.OutputKey); err != nil {
			return err
		}
	}
	return nil
}

// calcGraphLock serializes the writes that read and change the key graph.
const calcGraphLock = "calc_rule/graph"

// checkCalcGraph reads every other enabled rule, under the graph lock, and
// refuses a rule that closes a loop or that writes an output key another
// enabled rule writes (one writer per key: two would mix their values on an
// owner by newest ts, the same reason a collected key is refused). The loop
// is judged first, so a rule that does both is told about the loop.
func checkCalcGraph(ctx context.Context, q txQuerier, r CalcRule, outIDs [2]any) error {
	// A preview's candidate reads the graph from its own snapshot and takes
	// no lock: it saves nothing, so it must not hold up a save that does.
	if !r.candidate {
		if err := lockAdvisory(ctx, q, calcGraphLock); err != nil {
			return err
		}
	}
	rows, err := q.Query(ctx, `select c.id::text, c.name,
			c.output_lane || ':' || coalesce(c.output_property_type_id, c.output_metric_type_id)::text, coalesce(pt.name, mt.name, ''),
			(select coalesce(jsonb_agg(jsonb_build_object('outpost', i.lane || ':' || coalesce(i.property_type_id, i.metric_type_id)::text,
				'name', coalesce(ipt.name, imt.name)) order by i.position), '[]'::jsonb)
				from `+allCalcInputsSQL+` i left join property_type ipt on ipt.id = i.property_type_id
				left join metric_type imt on imt.id = i.metric_type_id where i.rule_id = c.id)
		from `+allCalcRulesSQL+` c
		left join property_type pt on pt.id = c.output_property_type_id
		left join metric_type mt on mt.id = c.output_metric_type_id
		where c.enabled`)
	if err != nil {
		return fmt.Errorf("storage: read the calc graph: %w", err)
	}
	defer rows.Close()
	// The graph's outposts are keys by lane and id, so a rename moves nothing
	// and a property and a metric of one name are two keys; names says each
	// outpost's name now, for the chain a refusal reads.
	names := map[string]string{}
	var graph []rules.CalcEdge
	for rows.Next() {
		var id, name, output, outputName string
		var raw []byte
		if err := rows.Scan(&id, &name, &output, &outputName, &raw); err != nil {
			return fmt.Errorf("storage: read the calc graph: %w", err)
		}
		if id == r.ID {
			continue
		}
		var inputs []struct{ Outpost, Name string }
		if err := json.Unmarshal(raw, &inputs); err != nil {
			return fmt.Errorf("storage: calc rule %q inputs: %w", name, err)
		}
		e := rules.CalcEdge{Rule: name, Output: output}
		for _, in := range inputs {
			e.Inputs = append(e.Inputs, in.Outpost)
			names[in.Outpost] = in.Name
		}
		names[output] = outputName
		graph = append(graph, e)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("storage: read the calc graph: %w", err)
	}
	rows.Close()
	// A system event rule reading a value on its system leads that value to
	// health (#3655): an alarm moves health, so a calc rule making that value
	// from health closes a loop through the rule's own alarm.
	health, err := healthOutpost(ctx, q)
	if err != nil {
		return err
	}
	if health != "" {
		names[health] = healthKey
		ev, err := eventRuleEdges(ctx, q, "", health, names)
		if err != nil {
			return err
		}
		graph = append(graph, ev...)
	}
	candidate := rules.CalcEdge{Rule: r.Name, Output: string(r.OutputLane) + ":" + r.outputID}
	names[candidate.Output] = r.OutputKey
	for _, in := range r.Inputs {
		outpost := string(in.Lane) + ":" + in.KeyID
		candidate.Inputs = append(candidate.Inputs, outpost)
		names[outpost] = in.Key
	}
	if c := rules.CalcCycle(graph, candidate); c != nil {
		for i, k := range c.Keys {
			c.Keys[i] = names[k]
		}
		return &CalcCycleError{Cycle: c}
	}
	return checkCalcWriters(ctx, q, r, outIDs, "", "")
}

// checkCalcWriters holds one writer per key on an owner (ADR-0161; two would
// mix their values there by newest ts): an enabled rule may share its output
// key with another enabled rule of its tier only where no owner can be reached
// by both. Reach is judged on the bindings alone, so it never goes stale as an
// owner moves: two rules writing one key may split it by product (or
// standard), or by component (or system), but one bound at a broad point and
// the other at a narrow one could meet on a component that moves (or a system
// re-standarded), so that is refused too. A binding's own overrides do not
// widen or narrow it: to compute one owner differently, override the rule's
// reduce there. The rule's bindings are read, plus, for a binding being
// written, its point (broad or narrow id); a refusal names the other rule.
func checkCalcWriters(ctx context.Context, q querier, r CalcRule, outIDs [2]any, broadID, narrowID string) error {
	t := calcTierOf(r.OwnerKind)
	var writer string
	err := q.QueryRow(ctx, `with mine(broad, narrow) as (
			select b.`+t.broadCol+`, b.`+t.ownerCol+` from `+t.binding+` b where b.rule_id::text = $1
			union all select nullif($4, '')::uuid, nullif($5, '')::uuid where $4 <> '' or $5 <> '')
		select x.name from `+t.rule+` x join `+t.binding+` o on o.rule_id = x.id
		where x.enabled and x.id::text <> $1
		  and (x.output_property_type_id = $2::uuid or x.output_metric_type_id = $3::uuid)
		  and exists (select 1 from mine m where m.broad = o.`+t.broadCol+` or m.narrow = o.`+t.ownerCol+`
			or (m.broad is not null and o.`+t.ownerCol+` is not null) or (m.narrow is not null and o.`+t.broadCol+` is not null))
		order by x.name limit 1`,
		r.ID, outIDs[0], outIDs[1], broadID, narrowID).Scan(&writer)
	switch {
	case err == nil:
		return invalidCalc("output_key", "%q is written by the enabled calc rule %s on owners this rule's bindings could reach; one enabled rule writes a key on an owner (split a key by %s or by %s, or override the reduce on a binding instead)",
			r.OutputKey, writer, t.broadPoint, t.narrowPoint)
	case !errors.Is(err, pgx.ErrNoRows):
		return fmt.Errorf("storage: check calc output %q writers: %w", r.OutputKey, err)
	}
	return nil
}

// inputKeys are a rule's inputs' keys as rules.InputName tells them, so two
// inputs on one key at two instances are told apart.
// inputFit is what of a rule's inputs its fit at a point reads (fitCalcRule):
// each input's key and whether it folds its own series, sorted. An edit
// moving neither (a window, an instance, an alias) fits where it did.
func inputFit(inputs []rules.CalcInput) []string {
	out := make([]string, len(inputs))
	for i, in := range inputs {
		out[i] = fmt.Sprintf("%s/%t", in.Key, in.Fold != "")
	}
	slices.Sort(out)
	return out
}

func inputKeys(inputs []rules.CalcInput) []string {
	out := make([]string, len(inputs))
	for i, in := range inputs {
		out[i] = rules.InputName(in.Key, in.Instance)
	}
	return out
}

// inputTypeIDs splits a rule's inputs' key ids by lane.
func inputTypeIDs(inputs []rules.CalcInput) (metrics, properties []string) {
	metrics, properties = []string{}, []string{}
	for _, in := range inputs {
		if in.Lane == rules.LaneMetric {
			metrics = append(metrics, in.KeyID)
		} else {
			properties = append(properties, in.KeyID)
		}
	}
	return metrics, properties
}

// typedInputs are a rule's inputs with the value types its read or its
// resolution found.
func typedInputs(r CalcRule) []rules.TypedInput {
	typed := make([]rules.TypedInput, len(r.Inputs))
	for i, in := range r.Inputs {
		vt := ""
		if i < len(r.inputTypes) {
			vt = r.inputTypes[i]
		}
		typed[i] = rules.TypedInput{Alias: in.Alias, Key: in.Key, KeyID: in.KeyID, Lane: in.Lane, ValueType: vt, Window: in.Window, Instance: in.Instance,
			WindowExpr: in.WindowExpr, Zone: in.Zone, Fold: in.Fold}
	}
	return typed
}

// writeCalcInputs replaces a rule's input rows with its inputs, in order.
func writeCalcInputs(ctx context.Context, tx pgx.Tx, r CalcRule) error {
	t := calcTierOf(r.OwnerKind)
	if _, err := tx.Exec(ctx, `delete from `+t.input+` where rule_id = $1::uuid`, r.ID); err != nil {
		return fmt.Errorf("storage: clear calc rule %q inputs: %w", r.Name, err)
	}
	pos, windows := make([]int, len(r.Inputs)), make([]int, len(r.Inputs))
	aliases, lanes, ids := make([]string, len(r.Inputs)), make([]string, len(r.Inputs)), make([]string, len(r.Inputs))
	instances := make([]string, len(r.Inputs))
	spans, zones, folds := make([]string, len(r.Inputs)), make([]string, len(r.Inputs)), make([]string, len(r.Inputs))
	for i, in := range r.Inputs {
		pos[i], aliases[i], lanes[i], ids[i], windows[i], instances[i] = i, in.Alias, string(in.Lane), in.KeyID, in.Window, in.Instance
		spans[i], zones[i], folds[i] = in.WindowExpr, in.Zone, in.Fold
	}
	if _, err := tx.Exec(ctx, `insert into `+t.input+` (rule_id, position, alias, lane, property_type_id, metric_type_id, window_seconds, instance,
			"window", window_zone, fold)
		select $1::uuid, p, a, l, case when l = 'property' then k end, case when l = 'metric' then k end, nullif(w, 0), n,
			nullif(sp, ''), nullif(z, ''), nullif(f, '')
		from unnest($2::int[], $3::text[], $4::text[], $5::uuid[], $6::int[], $7::text[], $8::text[], $9::text[], $10::text[])
			as x(p, a, l, k, w, n, sp, z, f)`,
		r.ID, pos, aliases, lanes, ids, windows, instances, spans, zones, folds); err != nil {
		return mapCalcWriteErr(err, r.Name)
	}
	return nil
}

// collectedBy refuses an output key a collection writes (#525 decision 6):
// a current value would mix a collected producer with a calculated one by
// newest ts. The reserved family (a native probe key, a platform key) is
// refused before it, by name (prepareCalcRule); this reads the one remaining
// declaration, never sample history (one hand-posted or simulated sample would
// otherwise block a key forever): a stored driver whose spec declares the key
// among a poll's or a listener's emits, bare or at an instance (`key[intake]`,
// #1252).
//
// A key a command type targets is refused the same way: a command writes its
// intended value and its reply. The reverse order is held too (ADR-0161): a
// driver created or edited to emit a key a rule already outputs is refused at
// its spec write, a command type targeting one at its target (the key is of
// the calc class), and an outpost lane or a push carrying one at the gateway.
func collectedBy(ctx context.Context, q querier, key string) error {
	var driver string
	err := q.QueryRow(ctx, `select d.name from driver d
		cross join lateral jsonb_array_elements(coalesce(d.spec->'polls', '[]'::jsonb) || coalesce(d.spec->'listeners', '[]'::jsonb)) f
		cross join lateral jsonb_array_elements(coalesce(f->'emits', '[]'::jsonb)) e
		where e->>'name' = $1 or left(e->>'name', length($1) + 1) = $1 || '[' order by d.name limit 1`, key).Scan(&driver)
	switch {
	case err == nil:
		return invalidCalc("output_key", "%q is collected: the driver %s emits it, and a calc rule may not write a key a collection writes", key, driver)
	case !errors.Is(err, pgx.ErrNoRows):
		return fmt.Errorf("storage: check calc output %q against the drivers: %w", key, err)
	}
	// A command type targeting the key writes its intended value and reads
	// its reply back as an observation, neither of which a calc key admits
	// (ADR-0161); the target refuses a calc key, and this is the other order.
	var command string
	err = q.QueryRow(ctx, `select c.name from command_type c
		left join property_type p on p.id = c.target_property_type_id
		left join metric_type m on m.id = c.target_metric_type_id
		where p.name = $1 or m.name = $1 order by c.name limit 1`, key).Scan(&command)
	switch {
	case err == nil:
		return invalidCalc("output_key", "%q is a command's target: the command type %s writes it, and a calc rule owns its output alone", key, command)
	case !errors.Is(err, pgx.ErrNoRows):
		return fmt.Errorf("storage: check calc output %q against the command types: %w", key, err)
	}
	return nil
}

// mapCalcWriteErr turns a write's constraint violation into a sentinel.
func mapCalcWriteErr(err error, name string) error {
	if isUniqueViolation(err) {
		return ErrCalcRuleExists
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23503" {
		if strings.Contains(pgErr.ConstraintName, "calc_rule_input_") {
			return invalidCalc("inputs", "a key the rule reads no longer exists")
		}
		return invalidCalc("output_key", "the output key does not exist")
	}
	return fmt.Errorf("storage: write calc rule %q: %w", name, err)
}

func calcArgs(r CalcRule) (reduce []byte, err error) {
	return json.Marshal(r.Reduce)
}

// calcRuleVariables holds the variables a rule's own reduce reads to the
// caller and the catalog (#3255, #3256): a catalog rule evaluates wherever it
// is bound, so the check is the whole catalog's and takes an all-scope
// variable read. It returns the names, sorted, each once.
func calcRuleVariables(ctx context.Context, q querier, r CalcRule, varRead scope.Set) ([]string, error) {
	reads, err := rules.VariableReads("reduce.expr", r.Reduce.Expr)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCalcRuleInvalid, err)
	}
	return criteriaVariables(ctx, q, reads, nil, varRead, calcTierOf(r.OwnerKind).ownerTable, "", ErrCalcRuleInvalid)
}

// CreateCalcRule authors an operator rule in its tier's catalog, audited; it
// needs an all-scope create grant, since a catalog rule may be bound across
// the fleet. A new rule is bound nowhere, so it computes nothing until a
// binding reaches an owner.
func (p *PG) CreateCalcRule(ctx context.Context, actorID string, spec CalcRuleSpec, create scope.Set) (*CalcRule, error) {
	if !create.All {
		return nil, ErrCalcRuleForbidden
	}
	if err := checkCalcKind(spec.OwnerKind); err != nil {
		return nil, err
	}
	if spec.OwnerKind == rules.OwnerSystem {
		if err := holdRuleToMemberRead(componentsOnly(spec.ComponentRead), ErrCalcRuleReduceForbidden); err != nil {
			return nil, err
		}
	}
	t := calcTierOf(spec.OwnerKind)
	r := CalcRule{Name: spec.Name, Label: spec.Label, Description: spec.Description, OwnerKind: spec.OwnerKind,
		Inputs: spec.Inputs, Reduce: spec.Reduce, OutputKey: spec.OutputKey, Enabled: true}
	if spec.Enabled != nil {
		r.Enabled = *spec.Enabled
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin create calc rule: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// The names its reduce reads, locked first (rule_variables.go). A create
	// that binds takes the bind route's order: the names its reduce and the
	// binding's override read, then the point's rows, and only then the key
	// graph's lock prepareCalcRule takes; the graph before the point crosses a
	// bind and deadlocks.
	srcs := []string{r.Reduce.Expr}
	if spec.Bind != nil && spec.Bind.Overrides.Reduce != nil {
		srcs = append(srcs, spec.Bind.Overrides.Reduce.Expr)
	}
	if err := lockVariableNames(ctx, tx, srcs...); err != nil {
		return nil, err
	}
	if spec.Bind != nil {
		if _, err := lockCalcPoint(ctx, tx, t, spec.Bind.CalcRulePoint, spec.BindRead, spec.BindAction, func() error { return nil }); err != nil {
			return nil, err
		}
	}
	var out [2]any
	if err := p.prepareCalcRule(ctx, tx, &r, calcCheckAll, &out); err != nil {
		return nil, err
	}
	vars, err := calcRuleVariables(ctx, tx, r, spec.VariableRead)
	if err != nil {
		return nil, err
	}
	reduce, err := calcArgs(r)
	if err != nil {
		return nil, err
	}
	if err := tx.QueryRow(ctx, `insert into `+t.rule+` (name, label, description, reduce,
		output_lane, output_property_type_id, output_metric_type_id, enabled)
		values ($1, $2, $3, $4, $5, $6::uuid, $7::uuid, $8) returning id::text`,
		r.Name, labelOrNull(r.Label), r.Description, reduce, string(r.OutputLane), out[0], out[1], r.Enabled).Scan(&r.ID); err != nil {
		return nil, mapCalcWriteErr(err, r.Name)
	}
	if err := writeCalcInputs(ctx, tx, r); err != nil {
		return nil, err
	}
	if err := writeVariableReads(ctx, tx, t.varRead, r.ID, "", vars); err != nil {
		return nil, err
	}
	created, err := readCalcRule(ctx, tx, r.OwnerKind, r.ID, false)
	if err != nil {
		return nil, err
	}
	if err := writeAuditRes(ctx, tx, actorID, "create", t.rule, created.ID, nil, created); err != nil {
		return nil, err
	}
	if spec.Bind != nil {
		// The point's rows and the names are held from the top; taking them
		// again here is a no-op, and the rule is this transaction's alone.
		if _, err := p.createCalcBindingTx(ctx, tx, actorID, created.OwnerKind, created.ID, *spec.Bind, spec.BindRead, spec.BindAction, spec.ComponentRead, true); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit create calc rule: %w", err)
	}
	return p.withCalcFault(ctx, &created)
}

func lockMutableCalcRule(ctx context.Context, tx pgx.Tx, kind, ref string) (CalcRule, error) {
	r, err := readCalcRule(ctx, tx, kind, ref, true)
	if err != nil {
		return r, err
	}
	if r.Official {
		return r, ErrCalcRuleOfficial
	}
	return r, nil
}

// sameAuthoredCalc reports whether two versions of a rule say the same thing.
func sameAuthoredCalc(a, b CalcRule) bool {
	type authored struct {
		Label, Description, OwnerKind, OutputKey string
		Inputs                                   []rules.CalcInput
		Reduce                                   rules.CalcReduce
		Enabled                                  bool
	}
	pick := func(r CalcRule) authored {
		return authored{r.Label, r.Description, r.OwnerKind, r.OutputKey, r.Inputs, r.Reduce, r.Enabled}
	}
	return sameRuleJSON(pick(a), pick(b))
}

// UpdateCalcRule patches an operator rule of a tier, bumping its version,
// audited; it needs an all-scope update grant. A patch that changes nothing
// writes nothing. Every binding is refit to the rule as the patch leaves it
// (refitCalcRuleBindings), so an edit never leaves an owner the rule no longer
// fits, or computing a reduce that no longer compiles.
func (p *PG) UpdateCalcRule(ctx context.Context, actorID, kind, ref string, patch CalcRulePatch, action scope.Set) (*CalcRule, error) {
	if !action.All {
		return nil, ErrCalcRuleForbidden
	}
	if err := checkCalcKind(kind); err != nil {
		return nil, err
	}
	t := calcTierOf(kind)
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin update calc rule: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if patch.Reduce != nil {
		if err := lockVariableNames(ctx, tx, patch.Reduce.Expr); err != nil {
			return nil, err
		}
	}
	old, err := lockMutableCalcRule(ctx, tx, kind, ref)
	if err != nil {
		return nil, err
	}
	r := old
	r.Inputs = slices.Clone(old.Inputs)
	if patch.Label != nil {
		r.Label = *patch.Label
	}
	if patch.Description != nil {
		r.Description = *patch.Description
	}
	if patch.Inputs != nil {
		r.Inputs = slices.Clone(*patch.Inputs)
		// Resolved now, so an unchanged input given by name compares equal
		// to the stored one held by id.
		if err := resolveCalcInputs(ctx, tx, &r); err != nil {
			return nil, err
		}
	}
	if patch.Reduce != nil {
		r.Reduce = *patch.Reduce
	}
	if patch.OutputKey != nil {
		r.OutputKey = *patch.OutputKey
	}
	if patch.Enabled != nil {
		r.Enabled = *patch.Enabled
	}
	// Judged on what changed from the stored rule: unchanged inputs, reduce
	// and output compiled when they were written.
	outputChanged := r.OutputKey != old.OutputKey
	shapeChanged := outputChanged || !sameRuleJSON(r.Inputs, old.Inputs) || !sameRuleJSON(r.Reduce, old.Reduce)
	check := calcChecks{compile: shapeChanged || (r.Enabled && !old.Enabled), output: outputChanged}
	var out [2]any
	if err := p.prepareCalcRule(ctx, tx, &r, check, &out); err != nil {
		return nil, err
	}
	if sameAuthoredCalc(old, r) {
		return p.withCalcFault(ctx, &old)
	}
	if kind == rules.OwnerSystem && (!sameRuleJSON(r.Inputs, old.Inputs) || !sameRuleJSON(r.Reduce, old.Reduce)) {
		if err := holdRuleToMemberRead(componentsOnly(patch.ComponentRead), ErrCalcRuleReduceForbidden); err != nil {
			return nil, err
		}
	}
	var vars []string
	if patch.Reduce != nil {
		if vars, err = calcRuleVariables(ctx, tx, r, patch.VariableRead); err != nil {
			return nil, err
		}
	}
	if err := refitCalcRuleBindings(ctx, tx, r, !slices.Equal(inputFit(r.Inputs), inputFit(old.Inputs)), shapeChanged); err != nil {
		return nil, err
	}
	reduce, err := calcArgs(r)
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `update `+t.rule+` set label = $2, description = $3, reduce = $4,
		output_lane = $5, output_property_type_id = $6::uuid, output_metric_type_id = $7::uuid, enabled = $8,
		version = version + 1, updated_at = now() where id = $1`,
		old.ID, labelOrNull(r.Label), r.Description, reduce, string(r.OutputLane), out[0], out[1], r.Enabled); err != nil {
		return nil, mapCalcWriteErr(err, old.Name)
	}
	if !sameRuleJSON(r.Inputs, old.Inputs) {
		if err := writeCalcInputs(ctx, tx, r); err != nil {
			return nil, err
		}
	}
	if patch.Reduce != nil {
		if err := writeVariableReads(ctx, tx, t.varRead, old.ID, "", vars); err != nil {
			return nil, err
		}
	}
	updated, err := readCalcRule(ctx, tx, kind, old.ID, false)
	if err != nil {
		return nil, err
	}
	if err := resetCalcRuleWork(ctx, tx, updated); err != nil {
		return nil, err
	}
	if err := writeAuditRes(ctx, tx, actorID, "update", t.rule, old.ID, old, updated); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit update calc rule: %w", err)
	}
	return p.withCalcFault(ctx, &updated)
}

// RenameCalcRule moves an operator rule's name (ADR-0062, ADR-0076),
// audited; it needs an all-scope update grant. A separate act from the patch:
// it breaks only references held outside the platform. Inside, the audit rows
// hold the uuid, and the key graph is keyed by keys, not names, so a rename
// is not a material change and bumps no version. An official rule keeps its
// name.
func (p *PG) RenameCalcRule(ctx context.Context, actorID, kind, ref, newName string, action scope.Set) (*CalcRule, error) {
	if !action.All {
		return nil, ErrCalcRuleForbidden
	}
	if err := checkCalcKind(kind); err != nil {
		return nil, err
	}
	t := calcTierOf(kind)
	if err := ValidateName(t.rule, newName); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCalcRuleInvalid, err)
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin rename calc rule: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	old, err := lockMutableCalcRule(ctx, tx, kind, ref)
	if err != nil {
		return nil, err
	}
	if old.Name == newName {
		return p.withCalcFault(ctx, &old)
	}
	if _, err := tx.Exec(ctx, `update `+t.rule+` set name = $2, updated_at = now() where id = $1`, old.ID, newName); err != nil {
		return nil, mapCalcWriteErr(err, old.Name)
	}
	renamed, err := readCalcRule(ctx, tx, kind, old.ID, false)
	if err != nil {
		return nil, err
	}
	if err := writeAuditRes(ctx, tx, actorID, "rename", t.rule, old.ID, old, renamed); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit rename calc rule: %w", err)
	}
	return p.withCalcFault(ctx, &renamed)
}

// DeleteCalcRule removes an operator rule of a tier, audited, its bindings
// and pending work with it; it needs an all-scope delete grant. The samples
// it wrote keep its name and version in their lineage (source_rule,
// source_rule_version), so its history outlives it.
func (p *PG) DeleteCalcRule(ctx context.Context, actorID, kind, ref string, action scope.Set) error {
	if !action.All {
		return ErrCalcRuleForbidden
	}
	if err := checkCalcKind(kind); err != nil {
		return err
	}
	t := calcTierOf(kind)
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin delete calc rule: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	old, err := lockMutableCalcRule(ctx, tx, kind, ref)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `delete from `+t.rule+` where id = $1`, old.ID); err != nil {
		return fmt.Errorf("storage: delete calc rule %q: %w", old.Name, err)
	}
	if err := writeAuditRes(ctx, tx, actorID, "delete", t.rule, old.ID, old, nil); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
