package rules

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"unicode"

	"github.com/expr-lang/expr/ast"

	"github.com/hyperscaleav/omniglass/internal/expression"
)

// A standard rule (#3205, ADR-3200) is a evaluation over a standard's slots
// together: an event-rule-shaped fire criteria, an optional clear criteria,
// sustains and a severity, whose environment is generated from the standard
// itself rather than one component's sample. Its expressions read
//
//	slot.<name>["<key>"]                 a member's current value of a property or metric
//	slot.<name>["<key>"][<instance>]     one instance of it (a port, an output)
//	slot.<name>.expected_input           a slot declaration (#3206)
//	slot.<name>.route_instance           the member's assignment's route
//	slot.<name>.member                   the member, by name
//
// with the slot written as slot.<name> or slot["<name>"] and the key always
// as its exact name in brackets (the architect's ruling of 2026-12-05): no
// snake_case mapping. A slot the standard does not declare, or a key the
// catalog does not hold, is refused at save with its line and column.

// Slot declarations a rule reads by field: a small fixed set (#3206).
const (
	DeclExpectedInput = "expected_input"
	DeclRouteInstance = "route_instance"
	DeclMember        = "member"
)

var standardDecls = []string{DeclExpectedInput, DeclMember, DeclRouteInstance}

// StandardEnvSpec is what a standard rule's environment is generated from:
// the standard's slot names and the catalog's keys. Property reports a
// property's data type (string, bool, json) and whether it exists; Metric
// whether a key is a metric (read as its current number).
type StandardEnvSpec struct {
	Slots    []string
	Property func(key string) (dataType string, ok bool)
	Metric   func(key string) bool
}

// SlotRead is one key a rule reads on one slot: the dispatch index's row
// (#3207), and Instanced when the rule indexes it by instance.
type SlotRead struct {
	Slot      string
	Key       string
	Instanced bool
	// Metric is a read of a metric key, its current number; else a
	// property's current value.
	Metric bool
}

// StandardEvaluator is a standard rule's criteria compiled against its
// standard's generated environment: compile once per rule version, then
// decide any number of bindings. Safe for concurrent use.
type StandardEvaluator struct {
	top       reflect.Type
	slotField map[string]int    // slot name -> field index under Slot
	keyField  map[SlotRead]int  // read -> field index within its slot record
	declField map[[2]string]int // (slot, declaration) -> field index
	reads     []SlotRead
	decls     map[string][]string // slot -> declarations read
	slots     []string            // the slots read, sorted
	types     map[string]string   // key -> data type
	// indexes are the instances each instanced read is indexed by: a
	// binding missing one does not apply, so a lookup never reads as "".
	indexes   map[SlotRead][]indexRef
	fireProg  *expression.Program
	clearProg *expression.Program
	// The same two for a fill some of whose values were removed (left.go);
	// clearLeft is nil with no clear criteria.
	fireLeft, clearLeft leftOf
	// vars are the variables the criteria read, sorted (#3255).
	vars []string

	// The reads a list adds (#3655, #3696): keys on one slot's members, on
	// the members of the lists over the whole system, and on the system; the
	// slots read whole by name; and which of the whole-system lists are read.
	listReads, memberReads, systemReads []SlotRead
	listSlots                           []string
	lists                               map[string]bool
	readsAlarms                         bool
	aggField                            map[[2]string]int // (slot, aggregate) -> field index in its slot record
	recField                            map[[2]string]int // (source, field) -> field index in its member record
	recType                             map[string]reflect.Type
	anySlotField                        map[string]int // aggregate -> field index in a record of slots
	anySlotType                         reflect.Type
	systemField                         map[string]int // key -> index
}

// Top-level fields of a standard rule's environment.
const (
	topSlot = iota
	topVar
	topMembers
	topUnslotted
	topSlots
	topSystem
)

var standardCompiles atomic.Int64

// StandardCompileCount is how many standard rules have been compiled, so a
// caller can prove it compiles once per rule version and not per evaluation.
func StandardCompileCount() int64 { return standardCompiles.Load() }

// slotUse is one place an expression reads a slot: the slot, and the field
// it reads off it ("" when the slot itself is the value).
type slotUse struct {
	slot, field string
	indexed     bool // the field is indexed further: an instance
	index       ast.Node
	node        ast.Node
	fieldNode   ast.Node
}

// slotUses walks an expression for every read of the slot binding.
func slotUses(raw string) ([]slotUse, string, *expression.Error) {
	root, source, err := expression.ParseTree(raw, parseEnv)
	if err != nil {
		var ee *expression.Error
		if errors.As(err, &ee) {
			return nil, source, ee
		}
		return nil, source, &expression.Error{Phase: expression.PhaseParse, Line: 1, Column: 1, Message: err.Error()}
	}
	var uses []slotUse
	var bad *expression.Error
	parents := map[ast.Node]ast.Node{}
	var walk func(n ast.Node, parent ast.Node)
	walk = func(n ast.Node, parent ast.Node) {
		if n == nil {
			return
		}
		parents[n] = parent
		for _, c := range children(n) {
			walk(c, n)
		}
	}
	walk(root, nil)
	for n, parent := range parents {
		id, ok := n.(*ast.IdentifierNode)
		if !ok || id.Value != "slot" {
			continue
		}
		m, ok := parent.(*ast.MemberNode)
		if !ok || m.Node != n {
			bad = posError(source, n, "slot is read by name: slot.<name> or slot[\"<name>\"]")
			continue
		}
		name, ok := m.Property.(*ast.StringNode)
		if !ok {
			bad = posError(source, m.Property, "a slot is named by a constant: slot.<name> or slot[\"<name>\"]")
			continue
		}
		u := slotUse{slot: name.Value, node: m}
		if fm, ok := parents[m].(*ast.MemberNode); ok && fm.Node == ast.Node(m) {
			if k, ok := fm.Property.(*ast.StringNode); ok {
				u.field, u.fieldNode = k.Value, fm.Property
				if im, ok := parents[fm].(*ast.MemberNode); ok && im.Node == ast.Node(fm) {
					u.indexed, u.index = true, im.Property
				}
			} else {
				bad = posError(source, fm.Property, "a key is named by its exact name in brackets: %s[\"<key>\"]", slotRef(name.Value))
				continue
			}
		}
		uses = append(uses, u)
	}
	sort.Slice(uses, func(i, j int) bool {
		return uses[i].node.Location().From < uses[j].node.Location().From
	})
	return uses, source, bad
}

// children lists a node's direct children, the walk the standard site needs.
func children(n ast.Node) []ast.Node {
	var out []ast.Node
	add := func(ns ...ast.Node) {
		for _, c := range ns {
			if c != nil && !(reflect.ValueOf(c).Kind() == reflect.Pointer && reflect.ValueOf(c).IsNil()) {
				out = append(out, c)
			}
		}
	}
	switch x := n.(type) {
	case *ast.UnaryNode:
		add(x.Node)
	case *ast.BinaryNode:
		add(x.Left, x.Right)
	case *ast.ChainNode:
		add(x.Node)
	case *ast.MemberNode:
		add(x.Node, x.Property)
	case *ast.SliceNode:
		add(x.Node, x.From, x.To)
	case *ast.CallNode:
		add(x.Callee)
		add(x.Arguments...)
	case *ast.BuiltinNode:
		add(x.Arguments...)
		if x.Map != nil {
			add(x.Map)
		}
	case *ast.PredicateNode:
		add(x.Node)
	case *ast.ConditionalNode:
		add(x.Cond, x.Exp1, x.Exp2)
	case *ast.VariableDeclaratorNode:
		add(x.Value, x.Expr)
	case *ast.SequenceNode:
		add(x.Nodes...)
	case *ast.ArrayNode:
		add(x.Nodes...)
	case *ast.MapNode:
		for _, p := range x.Pairs {
			add(p)
		}
	case *ast.PairNode:
		add(x.Key, x.Value)
	}
	return out
}

// indexRef is how an instance is named: a constant, or the route instance
// of a slot's bound member.
type indexRef struct {
	constant  string
	routeSlot string
}

// of is the instance named, on a binding.
func (x indexRef) of(b map[string]SlotMember) string {
	if x.routeSlot != "" {
		return b[x.routeSlot].RouteInstance
	}
	return x.constant
}

// indexRefOf reads an index node: a string constant, or
// slot.<name>.route_instance (slot["<name>"] too).
func indexRefOf(n ast.Node) (indexRef, bool) {
	switch x := n.(type) {
	case *ast.StringNode:
		return indexRef{constant: x.Value}, true
	case *ast.MemberNode:
		f, ok := x.Property.(*ast.StringNode)
		if !ok || f.Value != DeclRouteInstance {
			return indexRef{}, false
		}
		sm, ok := x.Node.(*ast.MemberNode)
		if !ok {
			return indexRef{}, false
		}
		id, ok := sm.Node.(*ast.IdentifierNode)
		name, ok2 := sm.Property.(*ast.StringNode)
		if !ok || !ok2 || id.Value != "slot" {
			return indexRef{}, false
		}
		return indexRef{routeSlot: name.Value}, true
	}
	return indexRef{}, false
}

// parseEnv is the site's shape for parsing alone: the functions and list
// forms a standard rule compiles with, over no bindings.
var parseEnv = expression.MustEnv[struct{}](expression.Bool, expression.WithBuiltins(expression.CriteriaBuiltins()...),
	expression.WithListFunctions(expression.ListFunctions()...), expression.WithSite("standard"))

// posError is a refusal at a node, its 1-based line and column counted in
// runes from the node's offset in source.
func posError(source string, n ast.Node, format string, args ...any) *expression.Error {
	off := n.Location().From
	line, col := 1, 1
	for i, r := range []rune(source) {
		if i >= off {
			break
		}
		if r == '\n' {
			line, col = line+1, 1
			continue
		}
		col++
	}
	return &expression.Error{Phase: expression.PhaseType, Line: line, Column: col, Message: fmt.Sprintf(format, args...)}
}

// SlotsNamed lists the slots a rule's criteria read, sorted, each once: what
// a system event rule needs of a standard it binds to (#3253), a declaration
// read (slot.<name>.expected_input) included. A criteria that does not parse,
// or names a slot in a form the compile refuses, is the *CriteriaError the
// compile gives.
func SlotsNamed(fire, clear string) ([]string, error) {
	seen := map[string]bool{}
	for _, s := range []struct{ field, src string }{{"fire_criteria", fire}, {"clear_criteria", clear}} {
		if strings.TrimSpace(s.src) == "" {
			continue
		}
		uses, _, bad := slotUses(s.src)
		if bad != nil {
			return nil, &CriteriaError{Field: s.field, Err: bad}
		}
		for _, u := range uses {
			seen[u.slot] = true
		}
	}
	out := make([]string, 0, len(seen))
	for s := range seen {
		out = append(out, s)
	}
	sort.Strings(out)
	return out, nil
}

// ReadsWholeSystem reports whether criteria read a list over the whole
// system (members, unslotted or slots), so every component in it, without
// compiling them. A criteria that does not parse reads none: SlotsNamed
// reports why.
func ReadsWholeSystem(fire, clear string) bool {
	for _, src := range []string{fire, clear} {
		if strings.TrimSpace(src) == "" {
			continue
		}
		uses, _, _ := extraUses(src)
		if slices.ContainsFunc(uses, func(u extraUse) bool { return u.kind == "list" }) {
			return true
		}
	}
	return false
}

// firesOnListing caches FiresOnListing by the criteria's text: the alarms open
// on a system ask on every evaluation of it.
var firesOnListing sync.Map

// FiresOnListing reports whether a rule fires on what a service lists: it reads
// a member's presence and no member's alarm. A member's alarm is then never why
// it fired. A service that is down reads unknown, so its outage raises nothing
// here, and one that opens later says nothing of the drop (#3756).
func FiresOnListing(fire string) bool {
	if v, ok := firesOnListing.Load(fire); ok {
		return v.(bool)
	}
	uses, _, _ := extraUses(fire)
	reads := func(field string) bool {
		return slices.ContainsFunc(uses, func(u extraUse) bool { return u.kind == "member" && u.field == field })
	}
	is := reads(MemberPresence) && !reads(MemberAlarmEffect)
	firesOnListing.Store(fire, is)
	return is
}

// CompileStandard compiles a standard rule's criteria against the
// environment its standard generates. fire is required; clear empty clears
// on the negation of fire, !(fire). A refusal is a *CriteriaError naming the
// field, wrapping an *expression.Error with its line and column.
func CompileStandard(spec StandardEnvSpec, fire, clear string) (*StandardEvaluator, error) {
	standardCompiles.Add(1)
	if strings.TrimSpace(fire) == "" {
		return nil, &CriteriaError{Field: "fire_criteria", Err: &expression.Error{Phase: expression.PhaseParse, Line: 1, Column: 1, Message: "a standard rule needs a fire criteria"}}
	}
	j := &StandardEvaluator{slotField: map[string]int{}, keyField: map[SlotRead]int{}, declField: map[[2]string]int{},
		decls: map[string][]string{}, types: map[string]string{}, indexes: map[SlotRead][]indexRef{},
		aggField: map[[2]string]int{}, recField: map[[2]string]int{}, recType: map[string]reflect.Type{},
		anySlotField: map[string]int{}, lists: map[string]bool{}, systemField: map[string]int{}}
	reads := map[SlotRead]bool{}
	slotsRead := map[string]bool{}
	listSlots := map[string]bool{}
	listKeys := map[[2]string]bool{} // (source, key)
	systemKeys := map[string]bool{}
	known := map[string]bool{}
	for _, s := range spec.Slots {
		known[s] = true
	}
	srcs := []struct{ field, src string }{{"fire_criteria", fire}}
	if strings.TrimSpace(clear) != "" {
		srcs = append(srcs, struct{ field, src string }{"clear_criteria", clear})
	}
	instanced := map[[2]string]bool{}
	scalar := map[[2]string]bool{}
	var varUses [][]variableUse
	// keyType resolves a key in the catalog: its data type, and whether it is
	// a metric (read as its current number).
	keyType := func(key string) (string, bool, bool) {
		if dt, ok := spec.Property(key); ok {
			return dt, false, true
		}
		if spec.Metric != nil && spec.Metric(key) {
			return "number", true, true
		}
		return "", false, false
	}
	for _, s := range srcs {
		uses, src, bad := slotUses(s.src)
		if bad != nil {
			return nil, &CriteriaError{Field: s.field, Err: bad}
		}
		vu, _, bad := variableUses(s.src)
		if bad != nil {
			return nil, &CriteriaError{Field: s.field, Err: bad}
		}
		varUses = append(varUses, vu)
		extra, _, bad := extraUses(s.src)
		if bad != nil {
			return nil, &CriteriaError{Field: s.field, Err: bad}
		}
		for _, u := range uses {
			if !known[u.slot] {
				return nil, &CriteriaError{Field: s.field, Err: posError(src, u.node, "%q is not a slot of this standard (its slots: %s)", u.slot, strings.Join(spec.Slots, ", "))}
			}
			if u.field == "" {
				return nil, &CriteriaError{Field: s.field, Err: posError(src, u.node, "read a slot's key or declaration: %s[\"<key>\"] or %s.expected_input", slotRef(u.slot), slotRef(u.slot))}
			}
			if slices.Contains(slotAggregates, u.field) {
				listSlots[u.slot] = true
				if u.field == SlotSatisfying || u.field == SlotHealthy {
					j.readsAlarms = true
				}
				continue
			}
			slotsRead[u.slot] = true
			if slices.Contains(standardDecls, u.field) {
				if !slices.Contains(j.decls[u.slot], u.field) {
					j.decls[u.slot] = append(j.decls[u.slot], u.field)
				}
				continue
			}
			dt, metric, ok := keyType(u.field)
			if !ok {
				return nil, &CriteriaError{Field: s.field, Err: posError(src, u.fieldNode, "%q is not a property or a metric in the catalog: a key is written by its exact name, for example %s[\"signal-state\"]", u.field, slotRef(u.slot))}
			}
			k := [2]string{u.slot, u.field}
			if u.indexed {
				instanced[k] = true
				ref, ok := indexRefOf(u.index)
				if !ok {
					return nil, &CriteriaError{Field: s.field, Err: posError(src, u.index, "an instance is named by a constant or a slot's route, for example %s[%q][\"out1\"] or [slot.projection.route_instance]", slotRef(u.slot), u.field)}
				}
				rd := SlotRead{Slot: u.slot, Key: u.field, Instanced: true, Metric: metric}
				if !slices.Contains(j.indexes[rd], ref) {
					j.indexes[rd] = append(j.indexes[rd], ref)
				}
			} else {
				scalar[k] = true
			}
			if instanced[k] && scalar[k] {
				return nil, &CriteriaError{Field: s.field, Err: posError(src, u.fieldNode, "%s[%q] is read both as one value and by instance; read it one way", slotRef(u.slot), u.field)}
			}
			reads[SlotRead{Slot: u.slot, Key: u.field, Instanced: u.indexed, Metric: metric}] = true
			j.types[u.field] = dt
		}
		for _, u := range extra {
			switch u.kind {
			case "list":
				j.lists[u.source] = true
			case "slot":
				if u.field == SlotSatisfying || u.field == SlotHealthy {
					j.readsAlarms = true
				} else if !slices.Contains(slotAggregates, u.field) {
					return nil, &CriteriaError{Field: s.field, Err: posError(src, u.node, "a slot of slots reads name, quorum, satisfying, healthy or members, not %q", u.field)}
				}
			case "system":
				dt, metric, ok := keyType(u.field)
				if !ok {
					return nil, &CriteriaError{Field: s.field, Err: posError(src, u.node, "%q is not a property or a metric in the catalog: a key is written by its exact name, for example system[\"room-temperature\"]", u.field)}
				}
				if !systemKeys[u.field] {
					systemKeys[u.field] = true
					j.systemReads = append(j.systemReads, SlotRead{Key: u.field, Metric: metric})
				}
				j.types[u.field] = dt
			case "member":
				if u.field == MemberAlarmEffect || u.field == MemberPresence {
					j.readsAlarms = true
				}
				if slices.Contains(memberFields, u.field) {
					continue
				}
				dt, metric, ok := keyType(u.field)
				if !ok {
					return nil, &CriteriaError{Field: s.field, Err: posError(src, u.node, "%q is not a property or a metric in the catalog: a member's key is written by its exact name, for example #[\"temperature\"], and its fields are name, slot, alarm_effect, product_kind and presence", u.field)}
				}
				k := [2]string{u.source, u.field}
				if !listKeys[k] {
					listKeys[k] = true
					rd := SlotRead{Key: u.field, Metric: metric}
					if name, ok := strings.CutPrefix(u.source, slotSource("")); ok {
						rd.Slot = name
						j.listReads = append(j.listReads, rd)
					} else {
						rd.Slot = u.source
						j.memberReads = append(j.memberReads, rd)
					}
				}
				j.types[u.field] = dt
			}
		}
	}
	if len(slotsRead) == 0 && len(listSlots) == 0 && len(systemKeys) == 0 && len(j.lists) == 0 {
		return nil, &CriteriaError{Field: "fire_criteria", Err: &expression.Error{Phase: expression.PhaseType, Line: 1, Column: 1,
			Message: "the rule reads nothing of its system: it reads members, unslotted, slots, one slot or the system's own values, for example slot.projection[\"signal-state\"]"}}
	}
	for r := range reads {
		j.reads = append(j.reads, r)
	}
	sortReads(j.reads)
	sortReads(j.listReads)
	sortReads(j.memberReads)
	sortReads(j.systemReads)
	for s := range slotsRead {
		j.slots = append(j.slots, s)
	}
	sort.Strings(j.slots)
	for s := range listSlots {
		j.listSlots = append(j.listSlots, s)
	}
	sort.Strings(j.listSlots)
	j.vars = variableNames(varUses...)
	j.top = j.envType(spec.Slots)
	// A list over the whole system can hold thousands of members, and a
	// system's rules run on the tick, off the ingest path: the ceiling budget.
	env, err := expression.EnvFor(j.top, expression.Bool, expression.WithBuiltins(expression.CriteriaBuiltins()...),
		expression.WithListFunctions(expression.ListFunctions()...), expression.WithSite("standard"), expression.WithBudget(expression.CeilingBudget()))
	if err != nil {
		return nil, fmt.Errorf("rules: standard environment: %w", err)
	}
	if j.fireProg, err = expression.Compile(fire, env); err != nil {
		return nil, &CriteriaError{Field: "fire_criteria", Err: err}
	}
	j.fireLeft = newLeft(fire, env, criteriaRead)
	if strings.TrimSpace(clear) != "" {
		j.clearLeft = newLeft(clear, env, criteriaRead)
		if j.clearProg, err = expression.Compile(clear, env); err != nil {
			return nil, &CriteriaError{Field: "clear_criteria", Err: err}
		}
	}
	return j, nil
}

// sortReads orders reads by slot, then key.
func sortReads(rs []SlotRead) {
	sort.Slice(rs, func(a, b int) bool {
		if rs[a].Slot != rs[b].Slot {
			return rs[a].Slot < rs[b].Slot
		}
		return rs[a].Key < rs[b].Key
	})
}

// goType is a key's type in the environment: a bool property's truth, any
// other property's text; a map from instance to it when read by instance.
func goType(dataType string, instanced bool) reflect.Type {
	t := reflect.TypeFor[string]()
	switch dataType {
	case "bool":
		t = reflect.TypeFor[bool]()
	case "number":
		t = reflect.TypeFor[float64]()
	}
	if instanced {
		return reflect.MapOf(reflect.TypeFor[string](), t)
	}
	return t
}

// envType generates the environment: a slot record per standard slot (so an
// unknown slot reads as no field of the standard's), each carrying the
// declarations, the keys the rule reads on it one member at a time, and the
// slot read whole (slotAggregates); the lists over the whole system; and the
// system's own keys.
func (j *StandardEvaluator) envType(slots []string) reflect.Type {
	field := func(name string, t reflect.Type, tag string) reflect.StructField {
		return reflect.StructField{Name: name, Type: t, Tag: reflect.StructTag(fmt.Sprintf("expr:%q", tag))}
	}
	// A member record: its own fields, and the keys read on its list.
	record := func(source string, rs []SlotRead, slot string) reflect.Type {
		var fs []reflect.StructField
		add := func(name string, t reflect.Type) {
			j.recField[[2]string{source, name}] = len(fs)
			fs = append(fs, field(fmt.Sprintf("K%d", len(fs)), t, name))
		}
		for _, f := range memberFields {
			add(f, reflect.TypeFor[string]())
		}
		for _, r := range rs {
			if r.Slot == slot {
				add(r.Key, goType(j.types[r.Key], false))
			}
		}
		t := reflect.StructOf(fs)
		j.recType[source] = t
		return t
	}
	// The fields of a slot read whole, at fs's end; at[agg] is each one's index.
	whole := func(fs []reflect.StructField, rec reflect.Type, at func(agg string, i int)) []reflect.StructField {
		for _, a := range slotAggregates {
			t := reflect.TypeFor[int]()
			switch a {
			case SlotMembers:
				t = reflect.SliceOf(rec)
			case SlotName:
				t = reflect.TypeFor[string]()
			}
			at(a, len(fs))
			fs = append(fs, field(fmt.Sprintf("A%d", len(fs)), t, a))
		}
		return fs
	}
	var slotFields []reflect.StructField
	for i, s := range slots {
		var fs []reflect.StructField
		for _, d := range standardDecls {
			j.declField[[2]string{s, d}] = len(fs)
			fs = append(fs, field(fmt.Sprintf("D%d", len(fs)), reflect.TypeFor[string](), d))
		}
		for _, r := range j.reads {
			if r.Slot != s {
				continue
			}
			j.keyField[r] = len(fs)
			fs = append(fs, field(fmt.Sprintf("K%d", len(fs)), goType(j.types[r.Key], r.Instanced), r.Key))
		}
		fs = whole(fs, record(slotSource(s), j.listReads, s), func(agg string, at int) { j.aggField[[2]string{s, agg}] = at })
		j.slotField[s] = i
		slotFields = append(slotFields, field(fmt.Sprintf("S%d", i), reflect.StructOf(fs), s))
	}
	j.anySlotType = reflect.StructOf(whole(nil, record(slotsMembersSource, j.memberReads, slotsMembersSource),
		func(agg string, at int) { j.anySlotField[agg] = at }))
	var sysFields []reflect.StructField
	for _, r := range j.systemReads {
		j.systemField[r.Key] = len(sysFields)
		sysFields = append(sysFields, field(fmt.Sprintf("K%d", len(sysFields)), goType(j.types[r.Key], false), r.Key))
	}
	return reflect.StructOf([]reflect.StructField{
		{Name: "Slot", Type: reflect.StructOf(slotFields), Tag: `expr:"slot"`},
		{Name: "Var", Type: reflect.TypeFor[map[string]float64](), Tag: `expr:"var"`},
		{Name: "Members", Type: reflect.SliceOf(record(ListMembers, j.memberReads, ListMembers)), Tag: `expr:"members"`},
		{Name: "Unslotted", Type: reflect.SliceOf(record(ListUnslotted, j.memberReads, ListUnslotted)), Tag: `expr:"unslotted"`},
		{Name: "Slots", Type: reflect.SliceOf(j.anySlotType), Tag: `expr:"slots"`},
		{Name: "System", Type: reflect.StructOf(sysFields), Tag: `expr:"system"`},
	})
}

// Variables are the variables the criteria read, sorted, each once (#3255).
func (j *StandardEvaluator) Variables() []string { return slices.Clone(j.vars) }

// Reads are the keys the rule reads, by slot: the dispatch index's rows.
func (j *StandardEvaluator) Reads() []SlotRead { return slices.Clone(j.reads) }

// SlotsRead are the slots the rule reads, sorted: a rule that reads a slot
// with no member does not apply.
func (j *StandardEvaluator) SlotsRead() []string { return slices.Clone(j.slots) }

// Warnings are the warnings the criteria compiled with, fire's first.
func (j *StandardEvaluator) Warnings() []FieldDiagnostic {
	return append(warningsOf("fire_criteria", j.fireProg), warningsOf("clear_criteria", j.clearProg)...)
}

// HasClear reports whether the rule declares its own clear criteria.
func (j *StandardEvaluator) HasClear() bool { return j.clearProg != nil }

// SlotMember is one slot's member as a evaluation binds it: who it is, the
// declarations in force for it, and its current values of the keys the rule
// reads: Values at the empty instance, Instances by instance. Lost is what was
// removed, by key and instance (left.go).
type SlotMember struct {
	Member        string
	ExpectedInput string
	RouteInstance string
	Values        map[string]string
	Instances     map[string]map[string]string
	Lost          map[string]map[string]bool
}

// Missing names why a binding does not apply: a slot the rule reads with no
// member, a declaration it reads left unset, or a key with no current value
// on the member. Empty when the binding applies.
func (j *StandardEvaluator) Missing(b map[string]SlotMember) string {
	return j.MissingFill(Fill{Members: b})
}

// MissingFill names why a fill does not apply: Missing for the members read
// one at a time, a slot read whole that is empty or not active, a member of
// a list that reports no value of a key the rule reads on it, and a system
// key the system has no value of. A value that was removed is not missing: the
// rule is evaluated on what is left. Empty when the fill applies.
func (j *StandardEvaluator) MissingFill(f Fill) string {
	b := f.Members
	for _, s := range j.slots {
		m, ok := b[s]
		if !ok {
			return "slot " + s + " has no member"
		}
		for _, d := range j.decls[s] {
			switch d {
			case DeclExpectedInput:
				if m.ExpectedInput == "" {
					return "slot " + s + " declares no expected_input"
				}
			case DeclRouteInstance:
				if m.RouteInstance == "" {
					return "slot " + s + "'s member has no route_instance"
				}
			}
		}
	}
	for _, r := range j.reads {
		m := b[r.Slot]
		if r.Instanced {
			for _, ix := range j.indexes[r] {
				inst := ix.of(b)
				if _, ok := m.Instances[r.Key][inst]; !ok && !m.Lost[r.Key][inst] {
					if len(m.Instances[r.Key]) == 0 {
						return fmt.Sprintf("slot %s's member reports no %s", r.Slot, r.Key)
					}
					return fmt.Sprintf("slot %s's member reports no %s for %s", r.Slot, r.Key, inst)
				}
			}
			continue
		}
		if _, ok := m.Values[r.Key]; !ok && !m.Lost[r.Key][""] {
			return fmt.Sprintf("slot %s's member reports no %s", r.Slot, r.Key)
		}
	}
	quiet := func(st SlotState, rs []SlotRead, slot string) string {
		for _, r := range rs {
			if r.Slot != slot {
				continue
			}
			for _, m := range st.Members {
				if _, ok := m.Values[r.Key]; !ok && !m.leavesOut(r.Key) {
					return fmt.Sprintf("slot %s's member %s reports no %s", st.Name, m.Member, r.Key)
				}
			}
		}
		return ""
	}
	for _, s := range j.listSlots {
		st, ok := f.Slots[s]
		if !ok || len(st.Members) == 0 {
			return "slot " + s + " has no member, or is on the choice not taken"
		}
		if why := quiet(st, j.listReads, s); why != "" {
			return why
		}
	}
	for _, r := range j.systemReads {
		if _, ok := f.System[r.Key]; !ok && !f.SystemLost[r.Key] {
			return "the system reports no " + r.Key
		}
	}
	return ""
}

// Decide is what a binding of members to slots means for the rule: Fire
// when it meets the fire criteria, else Clear when it meets the clear
// criteria (absent: the negation of fire), else Hold. A binding that does
// not apply (Missing) is Hold with applies false: it neither fires nor
// clears. vars are the system's number variables, resolved down its
// cascade, by name; one the criteria read that vars does not hold is an
// error, the rule unable to evaluate. Pure.
func (j *StandardEvaluator) Decide(b map[string]SlotMember, vars map[string]float64) (action Action, applies bool, err error) {
	return j.DecideFill(Fill{Members: b}, vars)
}

// DecideFill is Decide over everything a fill reads (Fill). Pure.
func (j *StandardEvaluator) DecideFill(f Fill, vars map[string]float64) (action Action, applies bool, err error) {
	action, _, applies, err = j.DecideLeft(f, vars)
	return action, applies, err
}

// DecideLeft is DecideFill, and whether a Clear is for want of a value that was
// removed: the rule could not be shown to fire without it, or a list it reads went
// on without the member. Pure, but for Fill.Missing.
func (j *StandardEvaluator) DecideLeft(f Fill, vars map[string]float64) (action Action, needed, applies bool, err error) {
	if j.MissingFill(f) != "" {
		return Hold, false, false, nil
	}
	in, err := j.input(f, vars)
	if err != nil {
		return Hold, false, true, err
	}
	lost := j.lostReads(f)
	if len(lost) == 0 {
		action, err = j.decide(in)
	}
	if len(lost) > 0 || err != nil && j.shortened(f) {
		action, needed, err = j.decideLeft(in, lost, whyItFails(j.shortened(f), f.Missing))
	}
	return action, needed || action == Clear && err == nil && j.shortened(f), true, err
}

// input is a fill as the criteria's environment. A value that was removed is left
// at its type's zero, which nothing reads.
func (j *StandardEvaluator) input(f Fill, vars map[string]float64) (any, error) {
	if n := missingVariable(j.vars, vars); n != "" {
		return nil, fmt.Errorf("variable %q does not resolve to a number on this system", n)
	}
	in := reflect.New(j.top).Elem()
	in.Field(topVar).Set(reflect.ValueOf(vars))
	slots := in.Field(topSlot)
	b := f.Members
	for s, m := range b {
		i, ok := j.slotField[s]
		if !ok {
			continue
		}
		rec := slots.Field(i)
		rec.Field(j.declField[[2]string{s, DeclExpectedInput}]).SetString(m.ExpectedInput)
		rec.Field(j.declField[[2]string{s, DeclRouteInstance}]).SetString(m.RouteInstance)
		rec.Field(j.declField[[2]string{s, DeclMember}]).SetString(m.Member)
	}
	for _, r := range j.reads {
		m := b[r.Slot]
		if _, ok := m.Values[r.Key]; !ok && !r.Instanced {
			continue // removed, so nothing reads it
		}
		fv := slots.Field(j.slotField[r.Slot]).Field(j.keyField[r])
		if r.Instanced {
			mv := reflect.MakeMapWithSize(fv.Type(), len(m.Instances[r.Key]))
			for inst, v := range m.Instances[r.Key] {
				ev, err := typed(j.types[r.Key], v)
				if err != nil {
					return nil, fmt.Errorf("slot %s %s[%s]: %w", r.Slot, r.Key, inst, err)
				}
				mv.SetMapIndex(reflect.ValueOf(inst), ev)
			}
			fv.Set(mv)
			continue
		}
		ev, err := typed(j.types[r.Key], m.Values[r.Key])
		if err != nil {
			return nil, fmt.Errorf("slot %s %s: %w", r.Slot, r.Key, err)
		}
		fv.Set(ev)
	}
	for _, s := range j.listSlots {
		i, ok := j.slotField[s]
		if !ok {
			continue
		}
		st := f.Slots[s]
		at := func(agg string) int { return j.aggField[[2]string{s, agg}] }
		if err := j.setWhole(slots.Field(i), st, slotSource(s), j.listReads, s, false, at); err != nil {
			return nil, err
		}
	}
	if err := j.setLists(in, f); err != nil {
		return nil, err
	}
	sys := in.Field(topSystem)
	for _, r := range j.systemReads {
		if _, ok := f.System[r.Key]; !ok {
			continue
		}
		ev, err := typed(j.types[r.Key], f.System[r.Key])
		if err != nil {
			return nil, fmt.Errorf("system %s: %w", r.Key, err)
		}
		sys.Field(j.systemField[r.Key]).Set(ev)
	}
	return in.Interface(), nil
}

// decide evaluates the criteria on a fill with every value it reads.
func (j *StandardEvaluator) decide(in any) (Action, error) {
	fires, err := run(j.fireProg, in)
	if err != nil {
		return Hold, err
	}
	if fires {
		return Fire, nil
	}
	if j.clearProg == nil {
		return Clear, nil
	}
	clears, err := run(j.clearProg, in)
	if err != nil {
		return Hold, err
	}
	if clears {
		return Clear, nil
	}
	return Hold, nil
}

// setLists sets the lists over the whole system the rule reads: members,
// unslotted and slots. A member that reports no value of a key the rule
// reads on a list is left out of that list for this rule, since a list over
// the whole system holds components of every kind.
func (j *StandardEvaluator) setLists(in reflect.Value, f Fill) error {
	for _, l := range []struct {
		source string
		at     int
		ms     []ListMember
	}{{ListMembers, topMembers, f.All}, {ListUnslotted, topUnslotted, f.Unslotted}} {
		if !j.lists[l.source] {
			continue
		}
		v, err := j.memberList(l.source, j.memberReads, l.source, l.ms, true)
		if err != nil {
			return err
		}
		in.Field(l.at).Set(v)
	}
	if !j.lists[ListSlots] {
		return nil
	}
	out := reflect.MakeSlice(reflect.SliceOf(j.anySlotType), len(f.InUse), len(f.InUse))
	for i, st := range f.InUse {
		if err := j.setWhole(out.Index(i), st, slotsMembersSource, j.memberReads, slotsMembersSource, true,
			func(agg string) int { return j.anySlotField[agg] }); err != nil {
			return err
		}
	}
	in.Field(topSlots).Set(out)
	return nil
}

// memberList is members as the records of a list: each one's own fields and
// the keys rs reads on it (those whose Slot is slot). skipQuiet leaves out a
// member with no value of one of them, whatever became of it.
func (j *StandardEvaluator) memberList(source string, rs []SlotRead, slot string, ms []ListMember, skipQuiet bool) (reflect.Value, error) {
	rt := j.recType[source]
	list := reflect.MakeSlice(reflect.SliceOf(rt), 0, len(ms))
members:
	for _, m := range ms {
		mr := reflect.New(rt).Elem()
		for f, v := range map[string]string{MemberName: m.Member, MemberSlot: m.Slot, MemberAlarmEffect: m.effect(), MemberProductKind: m.Kind, MemberPresence: m.presence()} {
			mr.Field(j.recField[[2]string{source, f}]).SetString(v)
		}
		for _, r := range rs {
			if r.Slot != slot {
				continue
			}
			v, ok := m.Values[r.Key]
			if !ok && (skipQuiet || m.leavesOut(r.Key)) {
				continue members
			}
			ev, err := typed(j.types[r.Key], v)
			if err != nil {
				return list, fmt.Errorf("member %s %s: %w", m.Member, r.Key, err)
			}
			mr.Field(j.recField[[2]string{source, r.Key}]).Set(ev)
		}
		list = reflect.Append(list, mr)
	}
	return list, nil
}

// setWhole sets a slot read whole into its record: its name, its quorum, how
// many of its members are satisfying and healthy (every member counted,
// whatever keys it reports), and its members list.
func (j *StandardEvaluator) setWhole(rec reflect.Value, st SlotState, source string, rs []SlotRead, slot string, skipQuiet bool, at func(string) int) error {
	list, err := j.memberList(source, rs, slot, st.Members, skipQuiet)
	if err != nil {
		return fmt.Errorf("slot %s: %w", st.Name, err)
	}
	rec.Field(at(SlotMembers)).Set(list)
	rec.Field(at(SlotName)).SetString(st.Name)
	rec.Field(at(SlotSatisfying)).SetInt(int64(st.Satisfying()))
	rec.Field(at(SlotHealthy)).SetInt(int64(st.Healthy()))
	rec.Field(at(SlotQuorum)).SetInt(int64(st.Quorum))
	return nil
}

// typed is a current value as its key's type reads it.
func typed(dataType, v string) (reflect.Value, error) {
	if dataType == "number" {
		f, err := number(v)
		if err != nil {
			return reflect.Value{}, err
		}
		return reflect.ValueOf(f), nil
	}
	if dataType != "bool" {
		return reflect.ValueOf(v), nil
	}
	switch v {
	case "true":
		return reflect.ValueOf(true), nil
	case "false":
		return reflect.ValueOf(false), nil
	}
	return reflect.Value{}, fmt.Errorf("value %q is not a bool (true or false)", v)
}

// slotRef is how a criteria reads a slot by name: slot.<name> where the name
// is an identifier, slot["<name>"] where it is not (a hyphenated slot such as
// main-display, which slot.main-display would read as a subtraction).
func slotRef(name string) string {
	for i, r := range name {
		if !(r == '_' || unicode.IsLetter(r) || (i > 0 && unicode.IsDigit(r))) {
			return fmt.Sprintf("slot[%q]", name)
		}
	}
	if name == "" {
		return `slot[""]`
	}
	return "slot." + name
}
