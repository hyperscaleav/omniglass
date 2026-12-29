package rules

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/hyperscaleav/omniglass/internal/expression"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

// The calc rule's pure core (#995, epic #525): a calc rule reads named
// inputs (sample keys) on an owner, reduces them, and writes one output key.
// This file declares what a rule may say and checks it; the storage gateway
// keeps the rules, and the tick that runs them arrives with #525's second
// slice.

// The owners a calc rule derives for.
const (
	OwnerComponent = "component"
	OwnerSystem    = "system"
)

// HealthKey is the property the health rollup writes, a platform key
// (writerclass.Health, ADR-0161). A calc rule may not read its current value
// (#525 decision 3: an alarm moves it, so a rule reading it could feed back
// through an event rule) or write it (its writer class admits only the
// process). A system rule may fold it over a window (ADR-3171,
// checkFoldOwner).
const HealthKey = writerclass.Health

// MaxCalcInputs is the most inputs one rule may read.
const MaxCalcInputs = 16

// CalcInput is one input as authored and stored (#1018): the alias the
// expression knows it by, and the key it reads, held by id in its lane's
// catalog (KeyID, Lane) so a key rename changes nothing; Key is the key's
// name, resolved when the rule is read (on a write, Key may name the key or
// give its id).
//
// Window, in seconds, reads the key over a time window instead of its current
// values (#1142): the list of its samples in the last Window seconds, oldest
// first, each a record (CalcSample). Zero is the current values.
//
// Instance holds the input to one instance of its key (#2905, ADR-2877):
// outlet 3 of a PDU's outlet-state is instance "3", and the input reads that
// one value (its samples, windowed) on the owner. Empty reads every instance,
// as an input always has.
//
// WindowExpr, Zone and Fold fold the key over a standard window (#3103,
// internal/window) on the server into one number the alias binds: WindowExpr
// is the window (month, last_7d, previous(week)), Zone its IANA zone (UTC
// when absent; a rolling window has none), and Fold the fold
// (time_in_state("healthy"), ParseFold). The three go together, and exclude
// Window.
type CalcInput struct {
	Alias      string `json:"alias"`
	Key        string `json:"key"`
	KeyID      string `json:"key_id,omitempty"`
	Lane       Lane   `json:"lane,omitempty"`
	Window     int    `json:"window_seconds,omitempty"`
	Instance   string `json:"instance,omitempty"`
	WindowExpr string `json:"window,omitempty"`
	Zone       string `json:"zone,omitempty"`
	Fold       string `json:"fold,omitempty"`
}

// MaxCalcInstance is the longest instance an input may hold.
const MaxCalcInstance = 255

// InputName is how an input's key is named where it is told apart from the
// same key read at another instance (a missing input, a skipped member):
// the key, then its instance in brackets when it holds one (outlet-state[3]).
func InputName(key, instance string) string {
	if instance == "" {
		return key
	}
	return key + "[" + instance + "]"
}

// TypedInput is an input with its key's value type resolved from the
// catalogs (ValueTypeFor).
type TypedInput struct {
	Alias, Key, KeyID string
	Lane              Lane
	ValueType         string
	Window            int
	Instance          string
	// WindowExpr, Zone and Fold are a fold input's (CalcInput).
	WindowExpr, Zone, Fold string
}

// Folded reports whether the input is a fold over a window, binding one
// number.
func (x TypedInput) Folded() bool { return x.Fold != "" }

// Name is the input's key as InputName tells it.
func (x TypedInput) Name() string { return InputName(x.Key, x.Instance) }

// MaxCalcWindow is the longest window an input may read over: the staleness
// bound on a current value (an hour), so a window never reaches past what a
// current-value input would still trust.
const MaxCalcWindow = time.Hour

// MaxCalcWindowSamples bounds one window's read: the newest this many samples
// in the window are kept, so a key sampled faster than its window expects
// cannot make one computation unbounded.
const MaxCalcWindowSamples = 1000

// CalcReduce is how a rule folds its inputs into its output: always an
// expression over the inputs by alias (#1018 retired the named reducers;
// the list functions avg, max, min, sum, majority, any and all are what they
// were).
type CalcReduce struct {
	Expr string `json:"expr"`
}

// CalcBudget is the calc site's run budget: a reduce runs on the server's
// tick, off the ingest path, and a system rule's expression walks a list per
// input across every member, so it may walk ten times what a criteria may,
// still a tenth of the ceiling. A fresh value each call.
func CalcBudget() expression.Budget {
	return expression.Budget{Iterations: 100_000, Memory: 50_000, Deadline: 25 * time.Millisecond}
}

// calcOptions are the calc site's functions (the criteria builtins and every
// list function, since an input binds as a list), its budget, and its name,
// so the diagnostic rules for calc run on its expressions.
func calcOptions() []expression.Option {
	return []expression.Option{expression.WithBuiltins(expression.CriteriaBuiltins()...),
		expression.WithListFunctions(expression.ListFunctions()...), expression.WithBudget(CalcBudget()), expression.WithSite("calc")}
}

// CalcBuiltins are the functions the calc site admits, sorted, a fresh slice
// each call.
func CalcBuiltins() []string { return calcVariant(ValueNumber, "").Env.Builtins() }

// calcSiteBindings are the names the calc site binds itself, or keeps for
// itself, beside a rule's aliases: members (a system rule's records), the
// record's value and has, var (the owner's cascaded variables, #3256), and the
// owners' own names (component, system), kept so a later binding of them never
// changes what a stored rule means.
var calcSiteBindings = []string{"component", "has", "members", "system", "value", VariableBinding}

// CalcReservedNames is every name an alias may not take: the expression
// language's keywords, builtin and list function names, and the calc site's
// own bindings. Sorted, a fresh slice each call; generated for the console
// (make gen) so the form and editor refuse what the server refuses.
func CalcReservedNames() []string {
	out := slices.Concat(expression.ReservedNames(), calcSiteBindings)
	slices.Sort(out)
	return slices.Compact(out)
}

// CheckAlias reports whether an alias may name a calc rule's input: a name
// the expression can say that means only the input (expression.BindableName:
// an identifier of at most 64, not a keyword, builtin or list function), and
// not one of the site's own bindings.
func CheckAlias(alias string) error {
	if err := expression.BindableName(alias); err != nil {
		return err
	}
	if slices.Contains(calcSiteBindings, alias) {
		return fmt.Errorf("%q is a name the calc site binds itself", alias)
	}
	return nil
}

// CalcError is a rule refused at authoring, naming the field at fault
// (owner_kind, inputs, inputs[i].alias, inputs[i].key, reduce.expr,
// output_key). It wraps an *expression.Error, with its line and
// column, when the reduce's expression is what failed.
type CalcError struct {
	Field string
	Err   error
}

func (e *CalcError) Error() string { return e.Field + ": " + e.Err.Error() }
func (e *CalcError) Unwrap() error { return e.Err }

func calcErr(field, format string, a ...any) error {
	return &CalcError{Field: field, Err: fmt.Errorf(format, a...)}
}

// CalcProgram is a rule's reduce compiled against its inputs and output, and
// the environment it runs on.
type CalcProgram struct {
	Env     expression.Env
	Program *expression.Program

	ownerKind string
	inputs    []TypedInput
	output    string
	envType   reflect.Type // the expression's input struct
	// vars are the variables the reduce reads, sorted (#3256).
	vars []string
	// beyond is whether the reduce reads more than its inputs' values.
	beyond bool
}

// valueGoType is the Go type a value type binds as.
func valueGoType(valueType string) (reflect.Type, bool) {
	switch valueType {
	case ValueNumber:
		return reflect.TypeFor[float64](), true
	case ValueText:
		return reflect.TypeFor[string](), true
	case ValueBool:
		return reflect.TypeFor[bool](), true
	}
	return nil, false
}

func resultFor(valueType string) (expression.Result, bool) {
	switch valueType {
	case ValueNumber:
		return expression.Float, true
	case ValueText:
		return expression.String, true
	case ValueBool:
		return expression.Bool, true
	}
	return 0, false
}

// checkCalcInputs checks an owner kind and its inputs: one to MaxCalcInputs,
// each named by a unique alias CheckAlias accepts, each key read once at each
// instance, each of a known value type.
func checkCalcInputs(ownerKind string, inputs []TypedInput) error {
	if ownerKind != OwnerComponent && ownerKind != OwnerSystem {
		return calcErr("owner_kind", "a calc rule derives for a component or a system, not %q", ownerKind)
	}
	if len(inputs) == 0 || len(inputs) > MaxCalcInputs {
		return calcErr("inputs", "a calc rule reads 1 to %d inputs, not %d", MaxCalcInputs, len(inputs))
	}
	seenAlias, seenKey := map[string]bool{}, map[string]bool{}
	for i, x := range inputs {
		if err := CheckAlias(x.Alias); err != nil {
			return &CalcError{Field: fmt.Sprintf("inputs[%d].alias", i), Err: err}
		}
		if seenAlias[x.Alias] {
			return calcErr(fmt.Sprintf("inputs[%d].alias", i), "%q names two inputs; each input's alias is unique", x.Alias)
		}
		if x.Key == HealthKey && !x.Folded() {
			return calcErr(fmt.Sprintf("inputs[%d].key", i), "%s may not be an input: an alarm moves it, so a rule reading it could feed back through an event rule; a system rule may fold it (time_in_state over a window)", HealthKey)
		}
		key := x.Key
		if x.KeyID != "" {
			key = string(x.Lane) + ":" + x.KeyID
		}
		key += "[" + x.Instance + "]"
		if x.Folded() {
			// A fold reads its key over its window: one key folded two ways,
			// or over two windows, is two inputs.
			key += " " + x.Fold + " over " + x.WindowExpr + " in " + x.Zone
		}
		if seenKey[key] {
			return calcErr(fmt.Sprintf("inputs[%d].key", i), "%q is read twice; read it once and use its alias", x.Name())
		}
		if len(x.Instance) > MaxCalcInstance {
			return calcErr(fmt.Sprintf("inputs[%d].instance", i), "an instance is at most %d characters, not %d", MaxCalcInstance, len(x.Instance))
		}
		if _, ok := valueGoType(x.ValueType); !ok {
			return calcErr(fmt.Sprintf("inputs[%d].key", i), "%q has no value type a calc rule reads (%q)", x.Key, x.ValueType)
		}
		if err := checkFold(ownerKind, i, x); err != nil {
			return err
		}
		if err := checkWindow(ownerKind, x.Window); err != nil {
			return &CalcError{Field: fmt.Sprintf("inputs[%d].window_seconds", i), Err: err}
		}
		seenAlias[x.Alias], seenKey[key] = true, true
	}
	return nil
}

// checkWindow refuses a window outside 1s to MaxCalcWindow, and any window on
// a system rule (a system's windows are #1143's).
func checkWindow(ownerKind string, seconds int) error {
	switch {
	case seconds == 0:
		return nil
	case ownerKind == OwnerSystem:
		return errors.New("a system rule's inputs read current values; a window is a component rule's for now (#1143)")
	case seconds < 0 || time.Duration(seconds)*time.Second > MaxCalcWindow:
		return fmt.Errorf("a window is 1 to %d seconds, not %d", int(MaxCalcWindow/time.Second), seconds)
	}
	return nil
}

// sampleType is the record a windowed input's list holds, of a value type:
// the sample's value, when it was taken (at, unix seconds, since an
// expression environment holds no time.Time) and its instance. A list of
// these folds by value in the list functions.
func sampleType(valueType string) reflect.Type {
	t, _ := valueGoType(valueType)
	return reflect.StructOf([]reflect.StructField{
		{Name: "Value", Type: t, Tag: `expr:"value" doc:"The sample's value"`},
		{Name: "At", Type: reflect.TypeFor[float64](), Tag: `expr:"at" doc:"When the sample was taken, in unix seconds"`},
		{Name: "Instance", Type: reflect.TypeFor[string](), Tag: `expr:"instance" doc:"The sample's instance; empty for the aggregate instance"`},
	})
}

// CalcEnv is the environment a rule's expression compiles against: each
// input bound by its alias as the list of its current values, of its key's
// type (#1018), or, for a fold input, one number, the fold over its window
// (#3103: time_in_state's share, 0 to 1), or, for a windowed input, the list
// of its samples in the window, one record each (#1142): on a component owner one per instance (the named instances,
// the aggregate instance ” only when it is the key's one, a stale one left
// out), on a system owner every slot-bound member's, in member order. A
// system owner also binds members, one record per member. It yields the
// output key's type.
func CalcEnv(ownerKind string, inputs []TypedInput, output string) (expression.Env, error) {
	env, _, err := calcEnv(ownerKind, inputs, output)
	return env, err
}

func calcEnv(ownerKind string, inputs []TypedInput, output string) (expression.Env, reflect.Type, error) {
	if err := checkCalcInputs(ownerKind, inputs); err != nil {
		return expression.Env{}, nil, err
	}
	result, ok := resultFor(output)
	if !ok {
		return expression.Env{}, nil, calcErr("output_key", "the output has no value type a calc rule writes (%q)", output)
	}
	lists := make([]reflect.StructField, len(inputs))
	for i, x := range inputs {
		t, _ := valueGoType(x.ValueType)
		doc := x.Key + ": the component's current values, one per instance"
		if ownerKind == OwnerSystem {
			doc = x.Key + ": every member's current values, one per instance, by member name"
		}
		if x.Instance != "" {
			doc = x.Name() + ": the component's current value at instance " + x.Instance
			if ownerKind == OwnerSystem {
				doc = x.Name() + ": every member's current value at instance " + x.Instance + ", by member name"
			}
		}
		if x.Window > 0 {
			t = sampleType(x.ValueType)
			doc = fmt.Sprintf("%s: the component's samples over the last %ds, oldest first, one record each", x.Name(), x.Window)
		}
		bound := reflect.SliceOf(t)
		if x.Folded() {
			// A fold binds one number, the share, never a list (#3103).
			bound, doc = reflect.TypeFor[float64](), foldDoc(ownerKind, x)
		}
		lists[i] = reflect.StructField{Name: fmt.Sprintf("In%d", i), Type: bound,
			Tag: reflect.StructTag(fmt.Sprintf("expr:%q doc:%q", x.Alias, doc))}
	}
	typ := reflect.StructOf(append(slices.Clone(lists), varField))
	if ownerKind == OwnerSystem {
		typ = systemEnvType(inputs, lists)
	}
	aliases := make([]string, len(inputs))
	for i, x := range inputs {
		aliases[i] = x.Alias
	}
	env, err := expression.EnvFor(typ, result, append(calcOptions(), expression.WithInputs(aliases...))...)
	if err != nil {
		return expression.Env{}, nil, calcErr("inputs", "%v", err)
	}
	return env, typ, nil
}

// memberValueDoc says what a member record's value of an input is: its
// aggregate instance's, or the one instance the input holds.
func memberValueDoc(x TypedInput) string {
	if x.Instance != "" {
		return x.Name() + ": the member's current value at instance " + x.Instance + " (the type's zero when it has none, see has)"
	}
	return x.Key + ": the member's own current value (its aggregate instance; the type's zero when it has none, see has)"
}

// systemEnvType is a system expression's environment: each input's list
// (lists), then members, one record per slot-bound member in a stable order
// (name, then id), each with the member's id and name, its own value of each
// plain input under value (its aggregate instance's), and whether it holds
// one under has. One record per member keeps a member's inputs together,
// which the per-input lists cannot once a member lacks one of them. A fold
// input is the system's own (#3171): its one number is in lists, and no
// member's record holds it.
func systemEnvType(inputs []TypedInput, lists []reflect.StructField) reflect.Type {
	var has, values []reflect.StructField
	for i, x := range inputs {
		if x.Folded() {
			continue
		}
		t, _ := valueGoType(x.ValueType)
		values = append(values, reflect.StructField{Name: fmt.Sprintf("In%d", i), Type: t,
			Tag: reflect.StructTag(fmt.Sprintf("expr:%q doc:%q", x.Alias, memberValueDoc(x)))})
		has = append(has, reflect.StructField{Name: fmt.Sprintf("In%d", i), Type: reflect.TypeFor[bool](),
			Tag: reflect.StructTag(fmt.Sprintf("expr:%q doc:%q", x.Alias, "whether the member holds its own value of "+x.Name()))})
	}
	member := reflect.StructOf([]reflect.StructField{
		{Name: "ID", Type: reflect.TypeFor[string](), Tag: `expr:"id" doc:"The member component's uuid"`},
		{Name: "Name", Type: reflect.TypeFor[string](), Tag: `expr:"name" doc:"The member component's name"`},
		{Name: "Value", Type: reflect.StructOf(values), Tag: `expr:"value" doc:"The member's own value of each plain input, by its alias"`},
		{Name: "Has", Type: reflect.StructOf(has), Tag: `expr:"has" doc:"Whether the member holds its own value of each plain input, by its alias"`},
	})
	return reflect.StructOf(append(slices.Clone(lists), reflect.StructField{Name: "Members", Type: reflect.SliceOf(member),
		Tag: `expr:"members" doc:"The system's slot-bound members, one record each, by name then id"`}, varField))
}

// varField binds the owner's number variables (#3256), last in the env, after
// the inputs (and a system's members).
var varField = reflect.StructField{Name: "Var", Type: reflect.TypeFor[map[string]float64](),
	Tag: `expr:"var" doc:"The owner's number variables (int and float), resolved down its cascade (platform, location, system, component), read by name: var[\"max-temperature\"]. A variable that resolves to nothing for the owner holds the rule there"`}

// CompileCalc checks a rule's reduce against its owner kind, its inputs and
// its output key's value type: the expression compiles against CalcEnv.
// Every refusal is a *CalcError naming its field; an expression's carries the
// positioned *expression.Error (with Unbound set for a name no alias binds).
func CompileCalc(ownerKind string, inputs []TypedInput, reduce CalcReduce, output string) (*CalcProgram, error) {
	env, typ, err := calcEnv(ownerKind, inputs, output)
	if err != nil {
		return nil, err
	}
	if reduce.Expr == "" {
		return nil, calcErr("reduce.expr", "a reduce is an expression over the inputs by alias, e.g. max(%s)", inputs[0].Alias)
	}
	uses, _, bad := variableUses(reduce.Expr)
	if bad != nil {
		return nil, &CalcError{Field: "reduce.expr", Err: bad}
	}
	p, err := expression.Compile(reduce.Expr, env)
	if err != nil {
		return nil, &CalcError{Field: "reduce.expr", Err: calcDiagnostic(err)}
	}
	return &CalcProgram{Env: env, Program: p, ownerKind: ownerKind, inputs: slices.Clone(inputs), output: output, envType: typ,
		vars: variableNames(uses), beyond: ownerKind == OwnerSystem && calcReadsBeyond(reduce.Expr)}, nil
}

// ReadsBeyondValues reports whether the reduce reads anything that can be known
// with no value of any input (readBeyond): which members there are, or which of
// them have no value.
func (c *CalcProgram) ReadsBeyondValues() bool { return c.beyond }

// Variables are the variables the reduce reads, sorted, each once (#3256).
func (c *CalcProgram) Variables() []string { return slices.Clone(c.vars) }

// ReadsVariables reports whether the reduce reads any variable.
func (c *CalcProgram) ReadsVariables() bool { return len(c.vars) > 0 }

// ReadsVariable reports whether the reduce reads the variable name.
func (c *CalcProgram) ReadsVariable(name string) bool { return slices.Contains(c.vars, name) }

// Warnings are the warnings the reduce compiled with: notes on a rule that
// computes all the same.
func (c *CalcProgram) Warnings() []FieldDiagnostic { return warningsOf("reduce.expr", c.Program) }

// Aggregate reports whether the reduce reads every input, and a system's
// members, only as a whole list folded into one value (avg(t), max(t),
// len(members)), never one element by position or through a predicate: its
// result is an aggregate over the owner's values, as a named reducer's was,
// rather than one member's own.
func (c *CalcProgram) Aggregate() bool {
	names := []string{"members"}
	for _, in := range c.inputs {
		names = append(names, in.Alias)
	}
	return c.Program.WholeListsOnly(names...)
}

// CheckCalc is CompileCalc's check of a source against a built env without
// the program cache (the validate route), its refusal said the same way,
// with the warnings and hints of one that compiles.
func CheckCalc(source string, env expression.Env) ([]expression.Diagnostic, error) {
	diags, err := expression.Check(source, env)
	return diags, calcDiagnostic(err)
}

// calcDiagnostic says an unbound name in a calc rule's terms: a name no
// input's alias binds, which the author binds by giving a key that alias.
func calcDiagnostic(err error) error {
	var ee *expression.Error
	if errors.As(err, &ee) && ee.Unbound != "" {
		ee.Message = fmt.Sprintf("%s is not an input of this rule: no input has the alias %s; bind it to a key", ee.Unbound, ee.Unbound)
	}
	return err
}

// CalcEdge is one enabled rule in the key graph: its input keys lead to its
// output key.
type CalcEdge struct {
	Rule   string
	Inputs []string
	Output string
}

// Cycle is a loop in the key graph: Keys runs from the candidate's input,
// through its output and on, back to that input; Rules are the rules along
// it, in order, the candidate first.
type Cycle struct {
	Keys  []string
	Rules []string
}

func (c *Cycle) String() string { return strings.Join(c.Keys, " -> ") }

// ErrCalcCycle is a rule that would close a loop in the key graph.
var ErrCalcCycle = errors.New("the rule closes a cycle in the calc key graph")

// CalcCycle reports whether adding the candidate rule to the graph closes a
// cycle, the shortest such loop, or nil. The candidate replaces any stored
// edge of the same rule (an update). The graph is acyclic before the
// candidate (every write is checked), so any new loop runs through it: from
// its output, a path back to one of its inputs. Deterministic: neighbours are
// visited in key order.
func CalcCycle(graph []CalcEdge, candidate CalcEdge) *Cycle {
	type step struct{ to, rule string }
	next := map[string][]step{}
	add := func(e CalcEdge) {
		for _, k := range e.Inputs {
			next[k] = append(next[k], step{to: e.Output, rule: e.Rule})
		}
	}
	for _, e := range graph {
		if e.Rule != candidate.Rule {
			add(e)
		}
	}
	add(candidate)
	for k := range next {
		slices.SortFunc(next[k], func(a, b step) int {
			return strings.Compare(a.to+"\x00"+a.rule, b.to+"\x00"+b.rule)
		})
	}
	inputs := map[string]bool{}
	for _, k := range candidate.Inputs {
		inputs[k] = true
	}
	// Breadth first from the candidate's output, so the loop found is the
	// shortest.
	type visit struct {
		key  string
		prev *visit
		rule string
	}
	start := &visit{key: candidate.Output, rule: candidate.Rule}
	queue := []*visit{start}
	seen := map[string]bool{candidate.Output: true}
	for len(queue) > 0 {
		v := queue[0]
		queue = queue[1:]
		if inputs[v.key] {
			var keys, rules []string
			for p := v; p != nil; p = p.prev {
				keys = append(keys, p.key)
				rules = append(rules, p.rule)
			}
			slices.Reverse(keys)
			slices.Reverse(rules)
			return &Cycle{Keys: append([]string{v.key}, keys...), Rules: rules}
		}
		for _, s := range next[v.key] {
			if !seen[s.to] {
				seen[s.to] = true
				queue = append(queue, &visit{key: s.to, prev: v, rule: s.rule})
			}
		}
	}
	return nil
}
