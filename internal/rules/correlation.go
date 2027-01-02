package rules

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/expr-lang/expr/ast"

	"github.com/hyperscaleav/omniglass/internal/expression"
)

// A correlation rule's when (#4197, ADR-4197) narrows what the rule's fields
// picked. It reads the two events, event the one that sets things off and
// related_event the one that follows (#4604, ADR-4604), and the relationship
// between their components:
//
//	event.name                                   the name of the event rule
//	event.component.type, .product               by name
//	event.component.types                        the type and every type above it
//	event.component.value["<key>"]               what it reported, as saved when the event happened
//	event.component.value["<key>"]["<instance>"] one part's value (a port, a battery)
//	event.component.has["<key>"]                 whether it reported one, read the same two ways
//	event.system.types                           the same of an event on a system
//	related_event...                             the same of the related event
//	relationship.protocol                        what the connection carries
//	relationship.event_port                      the port on the event's component, "" when not known
//	relationship.related_event_port              and on the related event's
//
// and what is around each event's component, component.upstream and
// component.downstream (correlation_neighbors.go).
//
// A key is always its exact name in brackets, as in a system event rule. A value
// that is not there is never taken for zero or for an empty text: reading one the
// component did not report fails, and the rule does not fit, unless has turned the
// rule away first. A value nobody saved cannot be asked about at all.

// The two sides a when reads.
const (
	SideEvent        = "event"
	SideRelatedEvent = "related_event"
)

// CorrelationEnvSpec is the catalog a when is compiled against, as
// StandardEnvSpec has it. Several says of a key that a component reports more
// than one value of it, so a when must name which; nil asks nothing, for a rule
// already saved.
type CorrelationEnvSpec struct {
	Property func(key string) (dataType string, ok bool)
	Metric   func(key string) bool
	Several  func(key string) (parts string, several bool)
}

// CorrelationRead is one value a when reads of one side: Instance names the part,
// "" for the key as a whole.
type CorrelationRead struct {
	Side, Key, Instance string
	Metric              bool
}

// Ref is how a saved value is named: the key, with the instance in brackets
// when there is one, as a driver names what it emits.
func (r CorrelationRead) Ref() string {
	if r.Instance == "" {
		return r.Key
	}
	return r.Key + "[" + r.Instance + "]"
}

// CorrelationFacts is what is saved of an alarm's component when its event
// happens, as the alarm row holds it. Name is the event rule's. Types is the
// component's type and every type above it, nil when they were not saved. An
// event on a system has no component: OnSystem is set, and SystemTypes is what
// Types is to a component. Values is every value a rule could read then, by
// CorrelationRead.Ref: nil for one that was looked for and not reported. Several
// lists the keys read as a whole that had more than one value and none of their
// own. A value in neither was never looked for.
type CorrelationFacts struct {
	Name        string             `json:"name,omitempty"`
	Type        string             `json:"type,omitempty"`
	Product     string             `json:"product,omitempty"`
	Types       []string           `json:"types"`
	OnSystem    bool               `json:"on_system,omitempty"`
	SystemTypes []string           `json:"system_types,omitempty"`
	Values      map[string]*string `json:"values,omitempty"`
	Several     []string           `json:"several,omitempty"`
}

// ParseCorrelationFacts reads facts as an alarm row holds them.
func ParseCorrelationFacts(raw string) (*CorrelationFacts, error) {
	var f CorrelationFacts
	if err := json.Unmarshal([]byte(raw), &f); err != nil {
		return nil, fmt.Errorf("rules: saved values: %w", err)
	}
	return &f, nil
}

// Save records what was found for one read: found is the component's current
// values of the key, by instance.
func (f *CorrelationFacts) Save(r CorrelationRead, found map[string]string) {
	if f.Values == nil {
		f.Values = map[string]*string{}
	}
	ref := r.Ref()
	v, ok := found[r.Instance]
	if !ok && r.Instance == "" {
		// A key read as a whole is the component's own value, or that of the only
		// part that reports one.
		if len(found) > 1 {
			if !slices.Contains(f.Several, r.Key) {
				f.Several = append(f.Several, r.Key)
			}
			return
		}
		for _, only := range found {
			v, ok = only, true
		}
	}
	if ok {
		f.Values[ref] = &v
	} else {
		f.Values[ref] = nil
	}
}

// CorrelationPair is what a when is asked about.
type CorrelationPair struct {
	Event, Related                   *CorrelationFacts
	Protocol, EventPort, RelatedPort string
	// Around is what is upstream and downstream of each of the two components,
	// event and related event. Nil for a side nobody looked at.
	Around [2]*CorrelationAround
}

// Why a when could not answer. Each means the rule does not fit.
var (
	// ErrValueNotSaved is a value nobody looked for when the event happened: the
	// alarm opened before a rule read it.
	ErrValueNotSaved = errors.New("the value was not saved when the event happened")
	// ErrValueSeveral is a key read as a whole that had several values.
	ErrValueSeveral = errors.New("the component reports several values of the key, and the rule names none")
	// ErrValueNotReported is a value the component did not report, read with no
	// has before it.
	ErrValueNotReported = errors.New("the component did not report the value")
	// ErrNoComponent is a component read of an event on a system.
	ErrNoComponent = errors.New("the event is on a system, which has no component: read system")
	// ErrNoSystem is a system read of an event on a component.
	ErrNoSystem = errors.New("the event is on a component, which has no system: a component can be in several. Read component")
)

// CorrelationWhen is a compiled when. Safe for concurrent use.
type CorrelationWhen struct {
	top   reflect.Type
	prog  *expression.Program
	reads []CorrelationRead
	field map[[2]string]int // (side, key) -> field index in the side's value and has records
	types map[string]string // key -> data type
	whole map[[2]string]bool
	// facts is which side, event and related event, it reads anything saved of,
	// paths the lists it reads of each side, and has the keys it asks of a
	// member of one.
	facts [2]bool
	paths [2][]CorrelationPath
	has   []string
	rel   bool // it reads something of the relationship
	// what of each side, beyond its values, the when reads: the rule's name, the
	// component, the types above its type, and the system.
	name, component, above, system [2]bool
}

// ComponentRead and SystemRead report which of the two events the when reads as
// being on a component, and on a system.
func (w *CorrelationWhen) ComponentRead() (event, related bool) {
	return w.component[pairEvent] || len(w.paths[pairEvent]) > 0, w.component[pairRelated] || len(w.paths[pairRelated]) > 0
}

// SystemRead is as ComponentRead, of the system.
func (w *CorrelationWhen) SystemRead() (event, related bool) {
	return w.system[pairEvent], w.system[pairRelated]
}

// ReadsAroundAlone reports whether the when reads lists and nothing else, so its
// answer is the same for every pair with the same lists.
func (w *CorrelationWhen) ReadsAroundAlone() bool {
	return w.ReadsAround() && w.facts == [2]bool{} && !w.rel
}

// Checks is how many things the when reads: each value, and each list of
// components one step from an event's, whatever it reads of them.
func (w *CorrelationWhen) Checks() int {
	n := len(w.reads)
	for _, paths := range w.paths {
		var first []CorrelationStep
		for _, p := range paths {
			if !slices.Contains(first, p.First) {
				first = append(first, p.First)
			}
		}
		n += len(first)
	}
	return n
}

// AroundRead reports which sides' lists the when reads.
func (w *CorrelationWhen) AroundRead() (event, related bool) {
	return len(w.paths[pairEvent]) > 0, len(w.paths[pairRelated]) > 0
}

// ReadsAround reports whether the when reads a list of either side, which is read
// as the rule is asked and not saved with the alarm.
func (w *CorrelationWhen) ReadsAround() bool {
	return len(w.paths[pairEvent]) > 0 || len(w.paths[pairRelated]) > 0
}

// Reads are the values the when reads, by side, then key, then instance.
func (w *CorrelationWhen) Reads() []CorrelationRead { return slices.Clone(w.reads) }

// ReadsFacts reports whether the when reads anything saved of the two
// components: not the relationship or a list alone.
func (w *CorrelationWhen) ReadsFacts() bool { return w.facts[pairEvent] || w.facts[pairRelated] }

// correlationUse is one place an expression reads a value:
// event.component.value["k"] or event.component.has["k"], and by which instance.
type correlationUse struct {
	read  CorrelationRead
	node  *ast.Node // the whole read, for a when to guard
	key   ast.Node
	value bool
}

// readCorrelation parses a when and finds every value it reads, by its type in the
// catalog. root is the slot of the whole expression, which can itself be such a read.
func readCorrelation(spec CorrelationEnvSpec, src string) (w *CorrelationWhen, root *ast.Node, uses []correlationUse, err error) {
	tree, source, err := expression.ParseTree(src, correlationParse)
	if err != nil {
		return nil, nil, nil, err
	}
	w = &CorrelationWhen{field: map[[2]string]int{}, types: map[string]string{}, whole: map[[2]string]bool{}}
	uses, bad := w.uses(&tree, source)
	if bad != nil {
		return nil, nil, nil, bad
	}
	keys, bad := w.trace(tree, source)
	if bad != nil {
		return nil, nil, nil, bad
	}
	for _, key := range w.has {
		if _, ok := spec.Property(key); !ok && (spec.Metric == nil || !spec.Metric(key)) {
			return nil, nil, nil, posError(source, keys[key], "%q is not a property or a metric in the catalog: a key is written by its exact name, for example .has[\"battery-charge\"]", key)
		}
	}
	for _, u := range uses {
		r := &u.read
		dt, ok := spec.Property(r.Key)
		if !ok {
			if spec.Metric == nil || !spec.Metric(r.Key) {
				return nil, nil, nil, posError(source, u.key, "%q is not a property or a metric in the catalog: a key is written by its exact name, for example %s.component.value[\"battery-charge\"]", r.Key, r.Side)
			}
			dt, r.Metric = "number", true
		}
		w.types[r.Key] = dt
		at := [2]string{r.Side, r.Key}
		if whole, known := w.whole[at]; known && whole != (r.Instance == "") {
			return nil, nil, nil, posError(source, u.key, "%s reads %q both as one value and by part; read it one way", r.Side, r.Key)
		}
		w.whole[at] = r.Instance == ""
		if r.Instance == "" && spec.Several != nil {
			if parts, several := spec.Several(r.Key); several {
				return nil, nil, nil, posError(source, u.key, "a component can report several values of %q (%s): name one, for example %s.component.value[%q][\"%s\"]", r.Key, parts, r.Side, r.Key, strings.Split(parts, ", ")[0])
			}
		}
		if !slices.Contains(w.reads, *r) {
			w.reads = append(w.reads, *r)
		}
	}
	slices.SortFunc(w.reads, func(a, b CorrelationRead) int { return strings.Compare(a.Side+"\x00"+a.Ref(), b.Side+"\x00"+b.Ref()) })
	return w, &tree, uses, nil
}

// CheckCorrelation checks a when as CompileCorrelation does and compiles nothing to
// keep (the validate route). It answers the environment the when was checked in, with
// the keys it reads, and the warnings and hints of one that compiles.
func CheckCorrelation(spec CorrelationEnvSpec, src string) (expression.Env, []expression.Diagnostic, error) {
	w, _, _, err := readCorrelation(spec, src)
	if err != nil {
		return correlationSiteEnv, nil, err
	}
	env := w.env(false)
	diags, err := expression.Check(src, env)
	return env, diags, err
}

// correlationSiteEnv is what every when may read, before it names a key.
var correlationSiteEnv = (&CorrelationWhen{}).env(false)

// CompileCorrelation compiles a when. A refusal is an *expression.Error with its
// line and column.
func CompileCorrelation(spec CorrelationEnvSpec, src string) (*CorrelationWhen, error) {
	w, root, uses, err := readCorrelation(spec, src)
	if err != nil {
		return nil, err
	}
	// Compiled twice. First as written, over plain values, so a refusal is in the
	// author's words and at the author's column. Then with each value guarded and
	// held by pointer, so that reading one that is not there fails the run, where
	// the language would compare nothing with it and answer.
	if _, err := expression.Compile(src, w.env(false)); err != nil {
		return nil, err
	}
	w.top = w.envType(true)
	for _, u := range uses {
		if u.value {
			*u.node = guarded(*u.node, w.types[u.read.Key])
		}
	}
	env, err := expression.EnvFor(w.top, expression.Bool, whenOptions(w.ReadsAround())...)
	if err != nil {
		return nil, fmt.Errorf("rules: correlation environment: %w", err)
	}
	if w.prog, err = expression.Compile((*root).String(), env); err != nil {
		return nil, fmt.Errorf("rules: the when could not be made safe to run: %w", err)
	}
	return w, nil
}

// guarded wraps a value read so that it fails when the value is not there: text
// and numbers by adding nothing to them, a true or false by choosing on it.
func guarded(n ast.Node, dataType string) ast.Node {
	switch dataType {
	case "bool":
		return &ast.ConditionalNode{Cond: n, Exp1: &ast.BoolNode{Value: true}, Exp2: &ast.BoolNode{Value: false}}
	case "number":
		return &ast.BinaryNode{Operator: "+", Left: n, Right: &ast.IntegerNode{Value: 0}}
	}
	return &ast.BinaryNode{Operator: "+", Left: n, Right: &ast.StringNode{Value: ""}}
}

// correlationParse is the when's shape for parsing alone.
var correlationParse = expression.MustEnv[struct{}](expression.Bool, expression.WithBuiltins(expression.CriteriaBuiltins()...))

// uses walks a when for every value it reads, and refuses a side, or its value or
// has, read any other way.
func (w *CorrelationWhen) uses(root *ast.Node, source string) (uses []correlationUse, bad *expression.Error) {
	refuse := func(n ast.Node, format string, args ...any) {
		if bad == nil {
			bad = posError(source, n, format, args...)
		}
	}
	// up is the reads around a node: the slot each sits in, the nearest last.
	var walk func(slot *ast.Node, up []*ast.Node)
	walk = func(slot *ast.Node, up []*ast.Node) {
		n := *slot
		if id, ok := n.(*ast.IdentifierNode); ok && id.Value == "relationship" {
			w.rel = true
		}
		if id, ok := n.(*ast.IdentifierNode); ok && (id.Value == SideEvent || id.Value == SideRelatedEvent) {
			side := pairEvent
			if id.Value == SideRelatedEvent {
				side = pairRelated
			}
			// member is the name or key n is read by, where the slot around it reads it.
			member := func(depth int) (ast.Node, *ast.Node, bool) {
				if depth >= len(up) {
					return nil, nil, false
				}
				at := up[len(up)-1-depth]
				inner := slot
				if depth > 0 {
					inner = up[len(up)-depth]
				}
				m, ok := (*at).(*ast.MemberNode)
				if !ok || m.Node != *inner {
					return nil, nil, false
				}
				return m.Property, at, true
			}
			field, _, ok := member(0)
			name, isName := field.(*ast.StringNode)
			if !ok || !isName {
				refuse(n, "%s is read by field: %s.name, %s.component or %s.system", id.Value, id.Value, id.Value, id.Value)
				return
			}
			switch name.Value {
			case "type", "product", "value", "has":
				refuse(n, "%s.%s is now %s.component.%s. event is what sets things off, and related_event what follows", id.Value, name.Value, id.Value, name.Value)
				return
			case "name":
				w.facts[side], w.name[side] = true, true
				return
			case fieldSystem:
				w.facts[side], w.system[side] = true, true
				return
			case fieldComponent:
			default:
				return // trace says there is no such field
			}
			of, _, ok := member(1)
			read, isRead := of.(*ast.StringNode)
			if !ok || !isRead || read.Value == stepUpstream || read.Value == stepDownstream {
				return // what is around it, which trace reads and checks
			}
			switch read.Value {
			case "type", "product":
				w.facts[side], w.component[side] = true, true
				return
			case "types":
				w.facts[side], w.component[side], w.above[side] = true, true, true
				return
			case "value", "has":
				w.facts[side], w.component[side] = true, true
			default:
				return // trace says there is no such field
			}
			key, at, ok := member(2)
			k, isKey := key.(*ast.StringNode)
			if !ok || !isKey {
				refuse(n, "name the key: %s.component.%s[\"<key>\"], by its exact name", id.Value, read.Value)
				return
			}
			u := correlationUse{read: CorrelationRead{Side: id.Value, Key: k.Value}, node: at, key: key, value: read.Value == "value"}
			if part, partAt, ok := member(3); ok {
				p, isPart := part.(*ast.StringNode)
				if !isPart || p.Value == "" {
					refuse(part, "name the part by a constant, for example %s.component.%s[%q][\"1\"]", id.Value, read.Value, k.Value)
					return
				}
				u.read.Instance, u.node = p.Value, partAt
			}
			uses = append(uses, u)
			return
		}
		around := append(slices.Clip(up), slot)
		for _, c := range childSlots(n) {
			walk(c, around)
		}
	}
	walk(root, nil)
	if bad != nil {
		return nil, bad
	}
	return uses, nil
}

// childSlots is where a node holds its children, so that a walk can replace one.
func childSlots(n ast.Node) []*ast.Node {
	var out []*ast.Node
	list := func(ns []ast.Node) {
		for i := range ns {
			out = append(out, &ns[i])
		}
	}
	switch x := n.(type) {
	case *ast.UnaryNode:
		out = append(out, &x.Node)
	case *ast.BinaryNode:
		out = append(out, &x.Left, &x.Right)
	case *ast.ChainNode:
		out = append(out, &x.Node)
	case *ast.MemberNode:
		out = append(out, &x.Node, &x.Property)
	case *ast.SliceNode:
		out = append(out, &x.Node)
		if x.From != nil {
			out = append(out, &x.From)
		}
		if x.To != nil {
			out = append(out, &x.To)
		}
	case *ast.CallNode:
		out = append(out, &x.Callee)
		list(x.Arguments)
	case *ast.BuiltinNode:
		list(x.Arguments)
	case *ast.PredicateNode:
		out = append(out, &x.Node)
	case *ast.ConditionalNode:
		out = append(out, &x.Cond, &x.Exp1, &x.Exp2)
	case *ast.VariableDeclaratorNode:
		out = append(out, &x.Value, &x.Expr)
	case *ast.SequenceNode:
		list(x.Nodes)
	case *ast.ArrayNode:
		list(x.Nodes)
	case *ast.MapNode:
		list(x.Pairs)
	case *ast.PairNode:
		out = append(out, &x.Key, &x.Value)
	}
	return out
}

func (w *CorrelationWhen) env(safe bool) expression.Env {
	return expression.MustEnvFor(w.envType(safe), expression.Bool, append(whenOptions(w.ReadsAround()), expression.WithSite(SiteCorrelation))...)
}

// whenOptions is what a when may use and spend. One that reads lists walks as
// many components as a large switch has on it, so it has the most a run may
// spend; one round's whens share a budget of their own besides.
func whenOptions(lists bool) []expression.Option {
	out := []expression.Option{expression.WithBuiltins(expression.CriteriaBuiltins()...)}
	if lists {
		out = append(out, expression.WithBudget(expression.CeilingBudget()))
	}
	return out
}

// Fields of a when's environment, and of each side's record.
const (
	pairEvent = iota
	pairRelated
	pairRelationship
)

const (
	sideName = iota
	sideComponent
	sideSystem
)

// Fields of a side's component record. The lists come first: Around fills them.
const (
	componentUpstream = iota
	componentDownstream
	componentType
	componentProduct
	componentTypes
	componentValue
	componentHas
)

type correlationSystem struct {
	Types []string `expr:"types" doc:"the system's type and every type above it, by name"`
}

type correlationRelationship struct {
	Protocol         string `expr:"protocol" doc:"what the connection between the two components carries, for example ac_power"`
	EventPort        string `expr:"event_port" doc:"the port on the event's component, empty when not known"`
	RelatedEventPort string `expr:"related_event_port" doc:"the port on the related event's component, empty when not known"`
}

// envType generates the environment: a record for each side, holding the keys the
// when reads of it, each by its data type, or a map from part to it. With safe a
// value is held by pointer, nil when it is not there.
func (w *CorrelationWhen) envType(safe bool) reflect.Type {
	field := func(name string, t reflect.Type, tag string) reflect.StructField {
		return reflect.StructField{Name: name, Type: t, Tag: reflect.StructTag(`expr:` + strconv.Quote(tag))}
	}
	side := func(name string) reflect.Type {
		var values, has []reflect.StructField
		for _, r := range w.reads {
			at := [2]string{name, r.Key}
			if r.Side != name {
				continue
			}
			if len(values) > 0 && values[len(values)-1].Tag == field("", nil, r.Key).Tag {
				continue // another part of the key before it
			}
			t, h := goType(w.types[r.Key], false), reflect.TypeFor[bool]()
			if safe {
				t = reflect.PointerTo(t)
			}
			if !w.whole[at] {
				t, h = reflect.MapOf(reflect.TypeFor[string](), t), reflect.MapOf(reflect.TypeFor[string](), h)
			}
			w.field[at] = len(values)
			values = append(values, field(fmt.Sprintf("V%d", len(values)), t, r.Key))
			has = append(has, field(fmt.Sprintf("H%d", len(has)), h, r.Key))
		}
		lists := around().component
		component := reflect.StructOf([]reflect.StructField{
			lists.Field(componentUpstream), lists.Field(componentDownstream),
			{Name: "Type", Type: reflect.TypeFor[string](), Tag: `expr:"type" doc:"the component's type, by name"`},
			{Name: "Product", Type: reflect.TypeFor[string](), Tag: `expr:"product" doc:"the component's product, by name"`},
			{Name: "Types", Type: reflect.TypeFor[[]string](), Tag: `expr:"types" doc:"the component's type and every type above it, by name"`},
			field("Value", reflect.StructOf(values), "value"), field("Has", reflect.StructOf(has), "has"),
		})
		return reflect.StructOf([]reflect.StructField{
			{Name: "Name", Type: reflect.TypeFor[string](), Tag: `expr:"name" doc:"the name of the event rule"`},
			{Name: "Component", Type: component, Tag: `expr:"component" doc:"the component the event is on, and what is upstream and downstream of it"`},
			{Name: "System", Type: reflect.TypeFor[correlationSystem](), Tag: `expr:"system" doc:"the system the event is on, for an event on a system"`},
		})
	}
	return reflect.StructOf([]reflect.StructField{
		field("Event", side(SideEvent), SideEvent), field("RelatedEvent", side(SideRelatedEvent), SideRelatedEvent),
		field("Relationship", reflect.TypeFor[correlationRelationship](), "relationship"),
	})
}

// Holds reports whether the when holds for a pair. An error means it could not
// say, and the rule does not fit: a value that was not saved, several values where
// one was asked, one the component did not report, or a run past its budget.
func (w *CorrelationWhen) Holds(p CorrelationPair) (bool, error) {
	in := reflect.New(w.top).Elem()
	rel := correlationRelationship{p.Protocol, p.EventPort, p.RelatedPort}
	in.Field(pairRelationship).Set(reflect.ValueOf(rel))
	missing := false
	sides := [...]string{pairEvent: SideEvent, pairRelated: SideRelatedEvent}
	for i, facts := range []*CorrelationFacts{pairEvent: p.Event, pairRelated: p.Related} {
		component := in.Field(i).Field(sideComponent)
		if facts != nil {
			switch {
			case w.name[i] && facts.Name == "":
				return false, fmt.Errorf("%s.name: %w", sides[i], ErrValueNotSaved)
			case (w.component[i] || len(w.paths[i]) > 0) && facts.OnSystem:
				return false, fmt.Errorf("%s.component: %w", sides[i], ErrNoComponent)
			case w.system[i] && !facts.OnSystem:
				return false, fmt.Errorf("%s.system: %w", sides[i], ErrNoSystem)
			case w.above[i] && facts.Types == nil:
				return false, fmt.Errorf("%s.component.types: %w", sides[i], ErrValueNotSaved)
			case w.system[i] && facts.SystemTypes == nil:
				return false, fmt.Errorf("%s.system.types: %w", sides[i], ErrValueNotSaved)
			}
			in.Field(i).Field(sideName).SetString(facts.Name)
			component.Field(componentType).SetString(facts.Type)
			component.Field(componentProduct).SetString(facts.Product)
			component.Field(componentTypes).Set(reflect.ValueOf(facts.Types))
			in.Field(i).Field(sideSystem).Set(reflect.ValueOf(correlationSystem{facts.SystemTypes}))
		} else if w.facts[i] {
			return false, fmt.Errorf("%s: %w", sides[i], ErrValueNotSaved)
		}
		if a := p.Around[i]; a != nil {
			if a.upstream.IsValid() {
				component.Field(componentUpstream).Set(a.upstream)
				component.Field(componentDownstream).Set(a.downstream)
			}
		} else if len(w.paths[i]) > 0 {
			return false, fmt.Errorf("%s: %w", sides[i], ErrValueNotSaved)
		}
	}
	for _, r := range w.reads {
		i, facts := pairEvent, p.Event
		if r.Side == SideRelatedEvent {
			i, facts = pairRelated, p.Related
		}
		if r.Instance == "" && slices.Contains(facts.Several, r.Key) {
			return false, fmt.Errorf("%s: %w", r.Ref(), ErrValueSeveral)
		}
		saved, looked := facts.Values[r.Ref()]
		if !looked {
			return false, fmt.Errorf("%s: %w", r.Ref(), ErrValueNotSaved)
		}
		if saved == nil {
			missing = true
		}
		at := w.field[[2]string{r.Side, r.Key}]
		component := in.Field(i).Field(sideComponent)
		value, has := component.Field(componentValue).Field(at), component.Field(componentHas).Field(at)
		held := reflect.Zero(reflect.PointerTo(goType(w.types[r.Key], false)))
		if saved != nil {
			v, err := typed(w.types[r.Key], *saved)
			if err != nil {
				return false, fmt.Errorf("%s: %w", r.Ref(), err)
			}
			held = reflect.New(v.Type())
			held.Elem().Set(v)
		}
		if r.Instance == "" {
			value.Set(held)
			has.SetBool(saved != nil)
			continue
		}
		if value.IsNil() {
			value.Set(reflect.MakeMap(value.Type()))
			has.Set(reflect.MakeMap(has.Type()))
		}
		value.SetMapIndex(reflect.ValueOf(r.Instance), held)
		has.SetMapIndex(reflect.ValueOf(r.Instance), reflect.ValueOf(saved != nil))
	}
	out, err := w.prog.Run(in.Interface())
	if err != nil {
		if missing && !errors.Is(err, expression.ErrRunBudget) {
			return false, ErrValueNotReported
		}
		return false, err
	}
	return out.(bool), nil
}
