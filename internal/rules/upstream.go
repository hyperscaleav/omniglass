package rules

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/expr-lang/expr/ast"

	"github.com/hyperscaleav/omniglass/internal/expression"
	"github.com/hyperscaleav/omniglass/internal/relationship"
)

// Criteria read a value of another component through a relationship (#3634) as
// upstream.<type>["<key>"]: upstream.power["outlet-current"] is the current
// the outlet that powers this component draws, though the PDU reports it. The
// type is one whose catalog row reads through (reads_through), and the value
// is the key's newest on the upstream, at the instance the relationship is on.
// Both names are constants, so what a rule reads is known when it is saved:
// the save checks them and records them, and a new value on the upstream finds
// the rules to evaluate by them.

// UpstreamBinding is the name criteria read through relationships by.
const UpstreamBinding = "upstream"

// UpstreamKey is one value criteria read through a relationship: the type of
// the relationship, and the key read on its upstream.
type UpstreamKey struct{ Type, Key string }

func (k UpstreamKey) String() string { return fmt.Sprintf("%s.%s[%q]", UpstreamBinding, k.Type, k.Key) }

// UpstreamRead is one read of an UpstreamKey in criteria: which criteria, and
// the 1-based line and column of the key.
type UpstreamRead struct {
	UpstreamKey
	Field  string
	Line   int
	Column int
}

// UpstreamValues is what a component's relationships give a rule: the types of
// which it has exactly one live relationship, and the values read through
// them. A component with two power supplies has no one outlet to read, so
// power is not among its types; a key with no value yet is absent.
type UpstreamValues struct {
	Related []string
	Values  map[UpstreamKey]any
}

// ErrNoUpstreamValue is a rule that cannot be evaluated yet because the
// upstream has no value of a key it reads. The rule waits, as it does for any
// input that is not there; it is no fault of the rule's.
var ErrNoUpstreamValue = errors.New("the upstream has no value of it yet")

// upstreamShape is how criteria read through a relationship, for a refusal.
const upstreamShape = `upstream.<type>["<key>"]`

// ReadableTypes are the relationship types criteria read values through,
// sorted by name.
func ReadableTypes() []string {
	var out []string
	for _, t := range relationship.Catalog() {
		if t.Has(relationship.BehaviorReadsThrough) {
			out = append(out, t.Name)
		}
	}
	slices.Sort(out)
	return out
}

// UpstreamBindings are the names the criteria site lists for them: the keys
// are the catalog's, so each stands for every key its upstream reports.
func UpstreamBindings() []expression.Binding {
	var out []expression.Binding
	for _, n := range ReadableTypes() {
		t, _ := relationship.ByName(n)
		out = append(out, expression.Binding{Name: UpstreamBinding + "." + n, Type: "record",
			Doc: fmt.Sprintf(`The newest values of the component this one is %s, read by key: %s. The value is read at the `+
				`instance the relationship names (the outlet, the port) and typed by its key. The rule is not evaluated while that `+
				`key has no value there. It never fires on a component with no such relationship, or with more than one`,
				t.DownstreamVerb, UpstreamKey{n, upstreamExample[n]})})
	}
	return out
}

// upstreamExample is a key to show for each type.
var upstreamExample = map[string]string{relationship.TypePower: "outlet-current", relationship.TypeConnection: "link-state"}

// upstreamUse is one read as the walk finds it, and the node its key is at.
type upstreamUse struct {
	UpstreamKey
	node ast.Node
}

// upstreamUses walks an expression for every read through a relationship. One
// that names no type or key by a constant, or a type rules cannot read
// through, is the refusal, at its position.
func upstreamUses(raw string) ([]upstreamUse, string, *expression.Error) {
	root, source, err := expression.ParseTree(raw, parseEnv)
	if err != nil {
		return nil, source, nil // the compile reports a parse error
	}
	var uses []upstreamUse
	var bad *expression.Error
	// The nodes above the one being walked, the nearest last.
	var above []ast.Node
	member := func(n ast.Node, up int) (*ast.MemberNode, *ast.StringNode) {
		if len(above) < up {
			return nil, nil
		}
		m, ok := above[len(above)-up].(*ast.MemberNode)
		if !ok || m.Node != n {
			return nil, nil
		}
		name, _ := m.Property.(*ast.StringNode)
		return m, name
	}
	var walk func(n ast.Node)
	walk = func(n ast.Node) {
		if n == nil || bad != nil {
			return
		}
		if id, ok := n.(*ast.IdentifierNode); ok && id.Value == UpstreamBinding {
			m, typ := member(n, 1)
			if typ == nil {
				bad = posError(source, n, "a value of an upstream is read as %s", upstreamShape)
				return
			}
			if types := ReadableTypes(); !slices.Contains(types, typ.Value) {
				bad = posError(source, typ, "%q is no type of relationship a rule reads values through: name %s", typ.Value, orList(types))
				return
			}
			_, key := member(m, 2)
			if key == nil {
				bad = posError(source, n, "a value of an upstream is read as %s", upstreamShape)
				return
			}
			for _, up := range above[:len(above)-1] {
				if why := notJoinedByAnd(up); why != "" {
					bad = posError(source, n, "a value read through a relationship must be joined to the rest of the criteria by && alone, "+
						"not read %s: on a component with no single %s upstream the rule clears, which is right only when nothing else could fire it", why, typ.Value)
					return
				}
			}
			uses = append(uses, upstreamUse{UpstreamKey{typ.Value, key.Value}, key})
		}
		above = append(above, n)
		for _, c := range children(n) {
			walk(c)
		}
		above = above[:len(above)-1]
	}
	walk(root)
	return uses, source, bad
}

// notJoinedByAnd says how a node above a read through a relationship lets the
// rest of the criteria decide without it, "" when it does not.
func notJoinedByAnd(n ast.Node) string {
	switch n := n.(type) {
	case *ast.BinaryNode:
		switch n.Operator {
		case "||", "or":
			return "under " + n.Operator
		case "??":
			return "under ??"
		}
	case *ast.UnaryNode:
		if n.Operator == "!" || n.Operator == "not" {
			return "under " + n.Operator
		}
	case *ast.ConditionalNode:
		return "under ? :"
	case *ast.PredicateNode:
		return "inside a list function"
	}
	return ""
}

// orList is names as a sentence offers them: "connection or power".
func orList(names []string) string {
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	return strings.Join(names[:len(names)-1], ", ") + " or " + names[len(names)-1]
}

// UpstreamReads lists what a criteria's expression reads through
// relationships, in source order, each with its position. A read that is
// written wrong is the *CriteriaError the compile gives; a source that does
// not parse reads nothing, and its compile says why.
func UpstreamReads(field, source string) ([]UpstreamRead, error) {
	if strings.TrimSpace(source) == "" {
		return nil, nil
	}
	uses, src, bad := upstreamUses(source)
	if bad != nil {
		return nil, &CriteriaError{Field: field, Err: bad}
	}
	out := make([]UpstreamRead, 0, len(uses))
	for _, u := range uses {
		e := posError(src, u.node, "")
		out = append(out, UpstreamRead{UpstreamKey: u.UpstreamKey, Field: field, Line: e.Line, Column: e.Column})
	}
	return out, nil
}

// CriteriaUpstreamReads is UpstreamReads over a rule's criteria (a short form
// reads no upstream), the fire criteria's first.
func CriteriaUpstreamReads(fire Criteria, clear *Criteria) ([]UpstreamRead, error) {
	out, err := UpstreamReads("fire_criteria", fire.Expr)
	if err != nil || clear == nil {
		return out, err
	}
	more, err := UpstreamReads("clear_criteria", clear.Expr)
	return append(out, more...), err
}

// UpstreamKeysOf are the distinct values reads name, sorted.
func UpstreamKeysOf(reads []UpstreamRead) []UpstreamKey {
	out := make([]UpstreamKey, len(reads))
	for i, r := range reads {
		out[i] = r.UpstreamKey
	}
	slices.SortFunc(out, compareUpstreamKeys)
	return slices.Compact(out)
}

func compareUpstreamKeys(a, b UpstreamKey) int {
	if c := strings.Compare(a.Type, b.Type); c != 0 {
		return c
	}
	return strings.Compare(a.Key, b.Key)
}

// upstreamEnv is what one rule's reads through relationships add to the
// criteria site's environment: a record for each type it reads, holding the
// keys it reads there, each typed by its key.
type upstreamEnv struct {
	env   expression.Env
	input reflect.Type
	keys  []UpstreamKey
	// types is each key's value type, by its name.
	types map[string]string
}

// CriteriaEnvReading is the environment criteria that read keys through
// relationships compile against: CriteriaEnv's bindings, and upstream with
// exactly those keys. types is each key's value type (ValueTypeFor), by name;
// a key it does not hold is no registered one, and is refused where it is
// read. Criteria that read none get CriteriaEnv as it is.
func CriteriaEnvReading(lane Lane, dataType string, reads []UpstreamRead, types map[string]string) (expression.Env, error) {
	u, err := newUpstreamEnv(lane, dataType, reads, types)
	if err != nil {
		return expression.Env{}, err
	}
	return u.env, nil
}

func newUpstreamEnv(lane Lane, dataType string, reads []UpstreamRead, types map[string]string) (*upstreamEnv, error) {
	base := CriteriaEnv(lane, dataType)
	u := &upstreamEnv{env: base, keys: UpstreamKeysOf(reads), types: types}
	if len(reads) == 0 {
		return u, nil
	}
	for _, r := range reads {
		if types[r.Key] == "" {
			return nil, UpstreamFault(r, "key %q is not a registered property or metric", r.Key)
		}
	}
	field := func(name string, t reflect.Type, tag string) reflect.StructField {
		return reflect.StructField{Name: name, Type: t, Tag: reflect.StructTag(fmt.Sprintf("expr:%q", tag))}
	}
	// The keys are sorted by type, so each type's are together and a key's
	// place is its order.
	var records []reflect.StructField
	for i := 0; i < len(u.keys); {
		var fs []reflect.StructField
		t := u.keys[i].Type
		for ; i < len(u.keys) && u.keys[i].Type == t; i++ {
			fs = append(fs, field(fmt.Sprintf("K%d", len(fs)), goType(types[u.keys[i].Key], false), u.keys[i].Key))
		}
		records = append(records, field(fmt.Sprintf("T%d", len(records)), reflect.StructOf(fs), t))
	}
	in := inputType(lane, dataType)
	fields := make([]reflect.StructField, 0, in.NumField()+1)
	for i := range in.NumField() {
		f := in.Field(i)
		fields = append(fields, reflect.StructField{Name: f.Name, Type: f.Type, Tag: f.Tag})
	}
	u.input = reflect.StructOf(append(fields, field("Upstream", reflect.StructOf(records), UpstreamBinding)))
	var err error
	u.env, err = expression.EnvFor(u.input, expression.Bool, criteriaOptions()...)
	if err != nil {
		return nil, fmt.Errorf("the environment of criteria reading %v: %w", u.keys, err)
	}
	return u, nil
}

// inputType is the prepared input's type for a lane and data type.
func inputType(lane Lane, dataType string) reflect.Type {
	switch ValueTypeFor(lane, dataType) {
	case ValueNumber:
		return reflect.TypeFor[MetricInput]()
	case ValueBool:
		return reflect.TypeFor[BoolInput]()
	}
	return reflect.TypeFor[TextInput]()
}

// with is a prepared input with the upstreams' values beside it.
func (u *upstreamEnv) with(in any, v UpstreamValues) (any, error) {
	if len(u.keys) == 0 {
		return in, nil
	}
	out, from := reflect.New(u.input).Elem(), reflect.ValueOf(in)
	for i := range from.NumField() {
		out.Field(i).Set(from.Field(i))
	}
	records := out.Field(from.NumField())
	record, at := -1, 0
	for i, k := range u.keys {
		if i == 0 || u.keys[i-1].Type != k.Type {
			record, at = record+1, 0
		}
		val, ok := v.Values[k]
		if !ok {
			return nil, fmt.Errorf("%s: %w", k, ErrNoUpstreamValue)
		}
		x, err := typedValue(u.types[k.Key], val)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", k, err)
		}
		records.Field(record).Field(at).Set(x)
		at++
	}
	return out.Interface(), nil
}

// typedValue is a stored value as a key's value type reads it.
func typedValue(valueType string, v any) (reflect.Value, error) {
	if valueType == ValueNumber {
		f, err := number(v)
		return reflect.ValueOf(f), err
	}
	if b, ok := v.(bool); ok && valueType == ValueBool {
		return reflect.ValueOf(b), nil
	}
	return typed(valueType, fmt.Sprint(v))
}

// unrelated reports whether the component lacks the one live relationship some
// value the rule reads comes through.
func (u *upstreamEnv) unrelated(v UpstreamValues) bool {
	return slices.ContainsFunc(u.keys, func(k UpstreamKey) bool { return !slices.Contains(v.Related, k.Type) })
}

// UpstreamFault is a refusal of one read through a relationship, in the
// criteria fault shape: the field, and the read's line and column.
func UpstreamFault(r UpstreamRead, format string, args ...any) error {
	return &CriteriaError{Field: r.Field, Err: &expression.Error{Phase: expression.PhaseType, Line: r.Line, Column: r.Column,
		Message: fmt.Sprintf(format, args...)}}
}
