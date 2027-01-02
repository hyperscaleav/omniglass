package rules

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/expr-lang/expr/ast"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/expression"
)

// What a when reads of the components around each event's (#4578, ADR-4578).
// event.component and related_event.component each have upstream and downstream, and under each what
// the relationship carries, by the catalog's protocol names. Each of those is a
// list of components, one entry for each connection, and each member has the
// same once more. Two steps is the most. The names come from the connection
// catalog, and the lists are types, so a misspelt name or a third step is
// refused as the rule is saved. Only the steps a when names are ever read.

// StepPower is the protocols that carry power, together.
const StepPower = "power"

const (
	stepUpstream   = "upstream"
	stepDownstream = "downstream"
	fieldComponent = "component"
	fieldSystem    = "system"
	maxSteps       = 2
)

// CorrelationStep is one step from a component: to what it is upstream of or
// downstream of, by one protocol or StepPower.
type CorrelationStep struct {
	Downstream bool
	Protocol   string
}

func (s CorrelationStep) String() string {
	if s.Downstream {
		return stepDownstream + "." + s.Protocol
	}
	return stepUpstream + "." + s.Protocol
}

// CorrelationPath is the steps to one list a when reads: one or two.
type CorrelationPath struct {
	First, Second CorrelationStep // Second is zero for a path of one step
}

func (p CorrelationPath) String() string {
	if p.Second.Protocol == "" {
		return p.First.String()
	}
	return p.First.String() + "." + p.Second.String()
}

// CorrelationMember is a component two steps out, and what every member has.
type CorrelationMember struct {
	Down    bool            `expr:"down" doc:"its last reading, taken since the outage began, says it does not answer"`
	Answers bool            `expr:"answers" doc:"it has answered all along and was checked since the outage began"`
	Has     map[string]bool `expr:"has" doc:"whether it reports a value of a key, by the key's name"`
}

// CorrelationGraph is what the lists are made from.
type CorrelationGraph interface {
	// Next is the component at the other end of each connection of component:
	// those that depend on it by protocol when downstream, those it depends on
	// when not. A component on two connections is there twice.
	Next(component string, downstream bool, protocol string) []string
	// State is what component shows of an outage that began at since.
	State(component string, since time.Time) (down, answers bool)
	// Reports is the keys component reports a value of, of those asked about.
	Reports(component string) map[string]bool
}

// stepNames is the names a step can be by: every protocol, and power.
var stepNames = sync.OnceValue(func() []string {
	out := []string{StepPower}
	for _, p := range connection.Protocols() {
		out = append(out, p.Name)
	}
	slices.Sort(out)
	return out
})

// powerProtocols is the protocols of the connection catalog that carry power.
func powerProtocols() []string {
	var out []string
	for _, p := range connection.Protocols() {
		if p.Fact == connection.FactPower {
			out = append(out, p.Name)
		}
	}
	slices.Sort(out)
	return out
}

// byStep is a struct with a list of member for each step name.
func byStep(member reflect.Type) reflect.Type {
	var fields []reflect.StructField
	for i, name := range stepNames() {
		doc := "the components on a connection that carries " + name
		if name == StepPower {
			doc = "the components on a connection that carries power: " + strings.Join(powerProtocols(), " and ") + " together"
		}
		fields = append(fields, reflect.StructField{Name: fmt.Sprintf("P%d", i), Type: reflect.SliceOf(member),
			Tag: reflect.StructTag(fmt.Sprintf(`expr:%q doc:%q`, name, doc))})
	}
	return reflect.StructOf(fields)
}

type aroundTypes struct{ far, near, first, component reflect.Type }

// around is the types of the lists: far is the two-step lists of a member, near
// a member one step out, first the one-step lists of an event's component.
var around = sync.OnceValue(func() aroundTypes {
	far := byStep(reflect.TypeFor[CorrelationMember]())
	member := reflect.TypeFor[CorrelationMember]()
	near := reflect.StructOf([]reflect.StructField{
		{Name: "Down", Type: reflect.TypeFor[bool](), Tag: member.Field(0).Tag},
		{Name: "Answers", Type: reflect.TypeFor[bool](), Tag: member.Field(1).Tag},
		{Name: "Has", Type: reflect.TypeFor[map[string]bool](), Tag: member.Field(2).Tag},
		{Name: "Upstream", Type: far, Tag: `expr:"upstream" alike:"carries" each:"the components on a connection that carries this: power, or a protocol of the connection catalog" doc:"what it depends on, by what the relationship carries"`},
		{Name: "Downstream", Type: far, Tag: `expr:"downstream" alike:"carries" each:"the components on a connection that carries this: power, or a protocol of the connection catalog" doc:"what depends on it, by what the relationship carries"`},
	})
	first := byStep(near)
	component := reflect.StructOf([]reflect.StructField{
		{Name: "Upstream", Type: first, Tag: `expr:"upstream" alike:"carries" each:"the components on a connection that carries this: power, or a protocol of the connection catalog" doc:"what the component depends on, by what the relationship carries"`},
		{Name: "Downstream", Type: first, Tag: `expr:"downstream" alike:"carries" each:"the components on a connection that carries this: power, or a protocol of the connection catalog" doc:"what depends on the component, by what the relationship carries"`},
	})
	return aroundTypes{far: far, near: near, first: first, component: component}
})

// CorrelationAround is the lists of one event's component. The zero value has
// every list empty.
type CorrelationAround struct{ upstream, downstream reflect.Value }

// NeighborCache holds the two-step lists already made, which a large outage asks
// for once for every component on one switch.
type NeighborCache map[neighborKey]reflect.Value

type neighborKey struct {
	component string
	step      CorrelationStep
	since     time.Time
}

// Around makes the lists w reads of side's component (0 the event, 1 the related
// event), against an outage that began at since.
func (w *CorrelationWhen) Around(side int, g CorrelationGraph, component string, since time.Time, cache NeighborCache) *CorrelationAround {
	types := around()
	out := &CorrelationAround{reflect.New(types.first).Elem(), reflect.New(types.first).Elem()}
	second := map[CorrelationStep][]CorrelationStep{}
	for _, p := range w.paths[side] {
		if _, ok := second[p.First]; !ok {
			second[p.First] = nil
		}
		if p.Second.Protocol != "" {
			second[p.First] = append(second[p.First], p.Second)
		}
	}
	at := func(lists reflect.Value, protocol string) reflect.Value {
		i, _ := slices.BinarySearch(stepNames(), protocol)
		return lists.Field(i)
	}
	state := func(m reflect.Value, c string) {
		down, answers := g.State(c, since)
		m.Field(0).SetBool(down)
		m.Field(1).SetBool(answers)
		if has := g.Reports(c); has != nil {
			m.Field(2).Set(reflect.ValueOf(has))
		}
	}
	far := func(c string, step CorrelationStep) reflect.Value {
		key := neighborKey{c, step, since}
		if made, ok := cache[key]; ok {
			return made
		}
		names := g.Next(c, step.Downstream, step.Protocol)
		list := reflect.MakeSlice(reflect.TypeFor[[]CorrelationMember](), len(names), len(names))
		for i, n := range names {
			state(list.Index(i), n)
		}
		cache[key] = list
		return list
	}
	for first, seconds := range second {
		names := g.Next(component, first.Downstream, first.Protocol)
		list := reflect.MakeSlice(reflect.SliceOf(types.near), len(names), len(names))
		for i, c := range names {
			m := list.Index(i)
			state(m, c)
			for _, s := range seconds {
				lists := m.Field(3)
				if s.Downstream {
					lists = m.Field(4)
				}
				at(lists, s.Protocol).Set(far(c, s))
			}
		}
		lists := out.upstream
		if first.Downstream {
			lists = out.downstream
		}
		at(lists, first.Protocol).Set(list)
	}
	return out
}

// Paths are the lists the when reads of a side (0 the event, 1 the related
// event), in the order of their names.
func (w *CorrelationWhen) Paths(side int) []CorrelationPath { return slices.Clone(w.paths[side]) }

// Has are the keys the when asks a component of a list whether it reports.
func (w *CorrelationWhen) Has() []string { return slices.Clone(w.has) }

// neighborRef is a value in a when that stands for an event, or a component
// some steps from its component. component is set between naming an event's
// component and naming what of it, system likewise, dir between that and naming what
// the relationship carries, and has between naming has and its key.
type neighborRef struct {
	side      int
	steps     []CorrelationStep
	component bool
	system    bool
	dir       string
	has       bool
}

// offTheEvent reports whether n is an event's component or system as written:
// event.component, not a name that was given to it.
func offTheEvent(n ast.Node) bool {
	m, ok := n.(*ast.MemberNode)
	if !ok {
		return false
	}
	id, ok := m.Node.(*ast.IdentifierNode)
	return ok && (id.Value == SideEvent || id.Value == SideRelatedEvent)
}

// trace walks a when for the lists and keys it names, following them into the
// predicates and the let names that read them. keys is where each key is named.
func (w *CorrelationWhen) trace(root ast.Node, source string) (keys map[string]ast.Node, bad *expression.Error) {
	refuse := func(n ast.Node, format string, args ...any) {
		if bad == nil {
			bad = posError(source, n, format, args...)
		}
	}
	keys = map[string]ast.Node{}
	var seen [2]map[CorrelationPath]bool
	seen[0], seen[1] = map[CorrelationPath]bool{}, map[CorrelationPath]bool{}
	var walk func(n ast.Node, element []neighborRef, vars map[string][]neighborRef) []neighborRef
	walk = func(n ast.Node, element []neighborRef, vars map[string][]neighborRef) []neighborRef {
		// child is a part of n that has no use for has but by a key.
		child := func(c ast.Node, element []neighborRef, vars map[string][]neighborRef) []neighborRef {
			out := walk(c, element, vars)
			for _, r := range out {
				switch {
				case r.has:
					refuse(c, `read has by its key, for example .has["battery-charge"]`)
				case r.dir != "":
					refuse(c, "name what the connection carries after %s, for example %s.network", r.dir, r.dir)
				case r.component:
					refuse(c, "name what of the component you mean: type, product, types, value, has, upstream or downstream")
				case r.system:
					refuse(c, "name what of the system you mean: types")
				}
			}
			return out
		}
		switch x := n.(type) {
		case *ast.IdentifierNode:
			switch x.Value {
			case SideEvent:
				return []neighborRef{{side: pairEvent}}
			case SideRelatedEvent:
				return []neighborRef{{side: pairRelated}}
			}
			return vars[x.Value]
		case *ast.PointerNode:
			if x.Name == "" {
				return element
			}
			return nil
		case *ast.ChainNode:
			return walk(x.Node, element, vars)
		case *ast.MemberNode:
			base := walk(x.Node, element, vars)
			name, isName := x.Property.(*ast.StringNode)
			if !isName {
				child(x.Property, element, vars)
			}
			var out []neighborRef
			for _, r := range base {
				switch {
				case r.has:
					if !isName {
						refuse(x.Property, `name the key by a constant, for example .has["battery-charge"]`)
						continue
					}
					keys[name.Value] = name
				case r.dir != "":
					if !isName || !slices.Contains(stepNames(), name.Value) {
						refuse(x.Property, "%s is not something a connection carries: name one of %s", x.Property.String(), strings.Join(stepNames(), ", "))
						continue
					}
					steps := append(slices.Clip(r.steps), CorrelationStep{r.dir == stepDownstream, name.Value})
					p := CorrelationPath{First: steps[0]}
					if len(steps) > 1 {
						p.Second = steps[1]
					}
					seen[r.side][p] = true
					out = append(out, neighborRef{side: r.side, steps: steps})
				case !isName:
					out = append(out, r) // one of a list, by its place
				case r.component:
					switch name.Value {
					case stepUpstream, stepDownstream:
						out = append(out, neighborRef{side: r.side, dir: name.Value})
					case "type", "product", "types", "value", "has":
						// uses reads these, and only as written straight off the event.
						if !offTheEvent(x.Node) {
							refuse(x.Property, "read %s straight from event.component or related_event.component", name.Value)
						}
					default:
						refuse(x.Property, "an event's component has no %s: it has type, product, types, value, has, upstream and downstream", name.Value)
					}
				case r.system:
					if name.Value != "types" {
						refuse(x.Property, "an event's system has no %s: it has types", name.Value)
					} else if !offTheEvent(x.Node) {
						refuse(x.Property, "read %s straight from event.system or related_event.system", name.Value)
					}
				case len(r.steps) == 0:
					// An event itself.
					switch name.Value {
					case fieldComponent:
						out = append(out, neighborRef{side: r.side, component: true})
					case fieldSystem:
						out = append(out, neighborRef{side: r.side, system: true})
					case "name", "type", "product", "value", "has": // uses reads or refuses these
					default:
						refuse(x.Property, "an event has no %s: it has name, component and system", name.Value)
					}
				case name.Value == stepUpstream || name.Value == stepDownstream:
					if len(r.steps) == maxSteps {
						refuse(x.Property, "two steps is the most a when reads from an event's component")
						continue
					}
					out = append(out, neighborRef{side: r.side, steps: r.steps, dir: name.Value})
				case name.Value == "has":
					out = append(out, neighborRef{side: r.side, steps: r.steps, has: true})
				case name.Value != "down" && name.Value != "answers":
					refuse(x.Property, "a connected component has no %s: it has down, answers, has, upstream and downstream", name.Value)
				}
			}
			return out
		case *ast.BuiltinNode:
			if len(x.Arguments) == 0 {
				return nil
			}
			list := child(x.Arguments[0], element, vars)
			for _, a := range x.Arguments[1:] {
				if p, ok := a.(*ast.PredicateNode); ok {
					child(p.Node, list, vars)
				} else {
					child(a, element, vars)
				}
			}
			if x.Name == "filter" {
				return list
			}
			return nil
		case *ast.MapNode:
			// A list read back out of a map is not followed, and one nobody
			// follows is never read from the database: it would be empty.
			for _, p := range x.Pairs {
				pair, ok := p.(*ast.PairNode)
				if !ok {
					continue
				}
				child(pair.Key, element, vars)
				if len(child(pair.Value, element, vars)) > 0 {
					refuse(pair.Value, "do not put an event or its connected components into a map: read them where you use them")
				}
			}
			return nil
		case *ast.VariableDeclaratorNode:
			inner := maps.Clone(vars)
			inner[x.Name] = walk(x.Value, element, vars)
			return walk(x.Expr, element, inner)
		}
		var out []neighborRef
		for _, c := range childSlots(n) {
			out = append(out, child(*c, element, vars)...)
		}
		return out
	}
	walk(root, nil, map[string][]neighborRef{})
	if bad != nil {
		return nil, bad
	}
	for side := range seen {
		w.paths[side] = slices.SortedFunc(maps.Keys(seen[side]), func(a, b CorrelationPath) int { return strings.Compare(a.String(), b.String()) })
	}
	w.has = slices.Sorted(maps.Keys(keys))
	return keys, nil
}
