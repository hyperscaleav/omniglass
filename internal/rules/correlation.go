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
// picked. It reads the two events and the relationship between their components:
//
//	event.type, event.product               the component's type and product, by name
//	event.value["<key>"]                    what it reported, as saved when the event happened
//	event.value["<key>"]["<instance>"]      one part's value (a port, a battery)
//	event.has["<key>"]                      whether it reported one, read the same two ways
//	related_event...                        the same of the related event
//	relationship.protocol                   what the connection carries
//	relationship.event_port                 the port on the event's component, "" when not known
//	relationship.related_event_port         and on the related event's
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
// happens, as the alarm row holds it. Values is every value a rule could read then,
// by CorrelationRead.Ref: nil for one that was looked for and not reported. Several
// lists the keys read as a whole that had more than one value and none of their
// own. A value in neither was never looked for.
type CorrelationFacts struct {
	Type    string             `json:"type,omitempty"`
	Product string             `json:"product,omitempty"`
	Values  map[string]*string `json:"values,omitempty"`
	Several []string           `json:"several,omitempty"`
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
	// Lists is what the two components power and are on the network with, by
	// side, event and related event. Nil for a side nobody looked at.
	Lists [2]*CorrelationLists
}

// CorrelationLists is the other components a when can read of one side.
type CorrelationLists struct{ Powers, NetworkPeers []CorrelationMember }

// CorrelationMember is one component of a list.
type CorrelationMember struct {
	Down    bool `expr:"down" doc:"its last reading, taken since the outage began, says it does not answer"`
	Answers bool `expr:"answers" doc:"it has answered all along and was checked since the outage began"`
}

// The lists a when can read of a side.
const (
	ListPowers       = "powers"
	ListNetworkPeers = "network_peers"
)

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
)

// CorrelationWhen is a compiled when. Safe for concurrent use.
type CorrelationWhen struct {
	top   reflect.Type
	prog  *expression.Program
	reads []CorrelationRead
	field map[[2]string]int // (side, key) -> field index in the side's value and has records
	types map[string]string // key -> data type
	whole map[[2]string]bool
	// facts is which side, event and related event, it reads anything of, and
	// lists which of each side's lists it reads (powers, then network_peers).
	facts [2]bool
	lists [2][2]bool
	rel   bool // it reads something of the relationship
}

// ReadsListsAlone reports whether the when reads lists and nothing else, so its
// answer is the same for every pair with the same lists.
func (w *CorrelationWhen) ReadsListsAlone() bool {
	return w.ReadsLists() && w.facts == [2]bool{} && !w.rel
}

// Checks is how many things the when reads: each value, and each list of other
// components.
func (w *CorrelationWhen) Checks() int {
	n := len(w.reads)
	for _, side := range w.lists {
		for _, read := range side {
			if read {
				n++
			}
		}
	}
	return n
}

// ListsRead reports which sides' lists the when reads.
func (w *CorrelationWhen) ListsRead() (event, related bool) {
	return w.lists[pairEvent] != [2]bool{}, w.lists[pairRelated] != [2]bool{}
}

// ReadsLists reports whether the when reads a list of either side, which is read
// as the rule is asked and not saved with the alarm.
func (w *CorrelationWhen) ReadsLists() bool { return w.lists != [2][2]bool{} }

// Reads are the values the when reads, by side, then key, then instance.
func (w *CorrelationWhen) Reads() []CorrelationRead { return slices.Clone(w.reads) }

// ReadsFacts reports whether the when reads anything saved of the two
// components: not the relationship or a list alone.
func (w *CorrelationWhen) ReadsFacts() bool { return w.facts[pairEvent] || w.facts[pairRelated] }

// correlationUse is one place an expression reads a value: event.value["k"] or
// event.has["k"], and by which instance.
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
	for _, u := range uses {
		r := &u.read
		dt, ok := spec.Property(r.Key)
		if !ok {
			if spec.Metric == nil || !spec.Metric(r.Key) {
				return nil, nil, nil, posError(source, u.key, "%q is not a property or a metric in the catalog: a key is written by its exact name, for example %s.value[\"battery-charge\"]", r.Key, r.Side)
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
				return nil, nil, nil, posError(source, u.key, "a component can report several values of %q (%s): name one, for example %s.value[%q][\"%s\"]", r.Key, parts, r.Side, r.Key, strings.Split(parts, ", ")[0])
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
	allNeedsOne(root)
	env, err := expression.EnvFor(w.top, expression.Bool, expression.WithBuiltins(expression.CriteriaBuiltins()...))
	if err != nil {
		return nil, fmt.Errorf("rules: correlation environment: %w", err)
	}
	if w.prog, err = expression.Compile((*root).String(), env); err != nil {
		return nil, fmt.Errorf("rules: the when could not be made safe to run: %w", err)
	}
	return w, nil
}

// allNeedsOne makes all() over a list of components false when the list is
// empty: nothing to compare proves nothing.
func allNeedsOne(slot *ast.Node) {
	for _, c := range childSlots(*slot) {
		allNeedsOne(c)
	}
	b, ok := (*slot).(*ast.BuiltinNode)
	if !ok || b.Name != "all" || len(b.Arguments) == 0 {
		return
	}
	m, ok := b.Arguments[0].(*ast.MemberNode)
	if !ok {
		return
	}
	if name, ok := m.Property.(*ast.StringNode); !ok || name.Value != ListPowers && name.Value != ListNetworkPeers {
		return
	}
	*slot = &ast.BinaryNode{Operator: "and", Left: &ast.BinaryNode{Operator: ">",
		Left: &ast.BuiltinNode{Name: "len", Arguments: []ast.Node{b.Arguments[0]}}, Right: &ast.IntegerNode{Value: 0}}, Right: b}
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
				refuse(n, "%s is read by field: %s.type, %s.product, %s.value[\"<key>\"] or %s.has[\"<key>\"]", id.Value, id.Value, id.Value, id.Value, id.Value)
				return
			}
			switch name.Value {
			case ListPowers:
				w.lists[side][0] = true
				return
			case ListNetworkPeers:
				w.lists[side][1] = true
				return
			}
			w.facts[side] = true
			if name.Value != "value" && name.Value != "has" {
				return // the type and the product are the checker's to know
			}
			key, at, ok := member(1)
			k, isKey := key.(*ast.StringNode)
			if !ok || !isKey {
				refuse(n, "name the key: %s.%s[\"<key>\"], by its exact name", id.Value, name.Value)
				return
			}
			u := correlationUse{read: CorrelationRead{Side: id.Value, Key: k.Value}, node: at, key: key, value: name.Value == "value"}
			if part, partAt, ok := member(2); ok {
				p, isPart := part.(*ast.StringNode)
				if !isPart || p.Value == "" {
					refuse(part, "name the part by a constant, for example %s.%s[%q][\"1\"]", id.Value, name.Value, k.Value)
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
	return expression.MustEnvFor(w.envType(safe), expression.Bool, expression.WithBuiltins(expression.CriteriaBuiltins()...), expression.WithSite(SiteCorrelation))
}

// Fields of a when's environment, and of each side's record.
const (
	pairEvent = iota
	pairRelated
	pairRelationship
)

const (
	sideType = iota
	sideProduct
	sideValue
	sideHas
	sidePowers
	sideNetworkPeers
)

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
		return reflect.StructOf([]reflect.StructField{
			{Name: "Type", Type: reflect.TypeFor[string](), Tag: `expr:"type" doc:"the component's type, by name"`},
			{Name: "Product", Type: reflect.TypeFor[string](), Tag: `expr:"product" doc:"the component's product, by name"`},
			field("Value", reflect.StructOf(values), "value"), field("Has", reflect.StructOf(has), "has"),
			{Name: "Powers", Type: reflect.TypeFor[[]CorrelationMember](), Tag: `expr:"powers" doc:"the components that run on this one's power alone: none with a second feed or a battery"`},
			{Name: "NetworkPeers", Type: reflect.TypeFor[[]CorrelationMember](), Tag: `expr:"network_peers" doc:"the other components on the same switch or other network component as this one"`},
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
	for i, facts := range []*CorrelationFacts{pairEvent: p.Event, pairRelated: p.Related} {
		if facts != nil {
			in.Field(i).Field(sideType).SetString(facts.Type)
			in.Field(i).Field(sideProduct).SetString(facts.Product)
		} else if w.facts[i] {
			return false, fmt.Errorf("%s: %w", [...]string{pairEvent: SideEvent, pairRelated: SideRelatedEvent}[i], ErrValueNotSaved)
		}
		if l := p.Lists[i]; l != nil {
			in.Field(i).Field(sidePowers).Set(reflect.ValueOf(l.Powers))
			in.Field(i).Field(sideNetworkPeers).Set(reflect.ValueOf(l.NetworkPeers))
		} else if w.lists[i] != [2]bool{} {
			return false, fmt.Errorf("%s: %w", [...]string{pairEvent: SideEvent, pairRelated: SideRelatedEvent}[i], ErrValueNotSaved)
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
		value, has := in.Field(i).Field(sideValue).Field(at), in.Field(i).Field(sideHas).Field(at)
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
