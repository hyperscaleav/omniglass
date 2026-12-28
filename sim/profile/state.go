package profile

import (
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/hyperscaleav/omniglass/sim/spec"
)

// blockRoot is where a block keeps its own notes. A profile neither declares
// nor reads anything under it.
const blockRoot = "status.sim"

// kind is what a state path holds.
type kind int

const (
	kindNone kind = iota
	kindGroup
	kindText
	kindNumber
	kindFlag
	kindList
)

func (k kind) String() string {
	return [...]string{"nothing", "a group", "text", "a number", "true or false", "a list"}[k]
}

func kindOf(v any) kind {
	switch v.(type) {
	case map[string]any:
		return kindGroup
	case string:
		return kindText
	case int, int64, float64:
		return kindNumber
	case bool:
		return kindFlag
	case []any:
		return kindList
	}
	return kindNone
}

// state is the paths a profile declares, each with what it holds, and the same
// paths as the environment its expressions read.
type state struct {
	kinds map[string]kind
	// whole are the numbers that count something: the uptime, and the paths a
	// block keeps a head count in. One held at a fraction reads as whole.
	whole map[string]bool
	env   reflect.Type
	index map[string][]int // where each path's field is in env
}

// shapeOf is the shape of a state tree, with the uptime the component works out
// beside it.
func shapeOf(root map[string]any, uptimePath string) state {
	s := state{kinds: map[string]kind{}, whole: map[string]bool{uptimePath: true}, index: map[string][]int{}}
	full := clone(root)
	if uptimePath != "" {
		put(full, uptimePath, 0)
	}
	s.walk(full, "")
	s.env = s.envOf(full, "", nil)
	return s
}

func (s state) walk(m map[string]any, under string) {
	for k, v := range m {
		path := under + k
		s.kinds[path] = kindOf(v)
		if sub, ok := v.(map[string]any); ok {
			s.walk(sub, path+".")
		}
	}
}

// identifier is a name an expression can read a path segment by.
var identifier = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// envOf builds the struct type an expression reads the state through: one
// field a path segment, named by its expr tag. Lists are left out, so an
// expression cannot walk one.
func (s state) envOf(m map[string]any, under string, at []int) reflect.Type {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var fields []reflect.StructField
	for _, k := range keys {
		if !identifier.MatchString(k) {
			continue
		}
		here := append(slices.Clone(at), len(fields))
		var t reflect.Type
		switch kindOf(m[k]) {
		case kindGroup:
			t = s.envOf(m[k].(map[string]any), under+k+".", here)
		case kindText:
			t = reflect.TypeFor[string]()
		case kindNumber:
			t = reflect.TypeFor[float64]()
		case kindFlag:
			t = reflect.TypeFor[bool]()
		default:
			continue
		}
		s.index[under+k] = here
		fields = append(fields, reflect.StructField{Name: fmt.Sprintf("F%d", len(fields)), Type: t, Tag: reflect.StructTag(`expr:"` + k + `"`)})
	}
	return reflect.StructOf(fields)
}

// read is a path as a component reports it: the kind the profile gave it,
// whoever wrote it last, so a number is never answered as text.
func (s state) read(d spec.Component, path string) any {
	switch s.kinds[path] {
	case kindText:
		return spec.String(d, path)
	case kindFlag:
		return spec.Bool(d, path)
	case kindNumber:
		if s.whole[path] {
			return spec.Int64(d, path)
		}
		switch v := d.Read(path).(type) {
		case int, int64, float64:
			return v
		}
		return spec.Float(d, path)
	}
	return d.Read(path)
}

// has checks a path is in the state and holds one of the kinds wanted (any,
// when none is named).
func (s state) has(r *report, w word, want ...kind) bool {
	got, ok := s.kinds[w.s]
	switch {
	case !ok && (w.s == blockRoot || strings.HasPrefix(w.s, blockRoot+".")):
		r.say(w.line, "%s is where a block keeps its own notes: a profile cannot use it", w.s)
		return false
	case !ok:
		r.say(w.line, "there is no %s in this profile's state", w.s)
		return false
	case len(want) > 0 && !slices.Contains(want, got):
		names := make([]string, len(want))
		for i, k := range want {
			names[i] = k.String()
		}
		r.say(w.line, "%s holds %s, and this needs %s", w.s, got, strings.Join(names, " or "))
		return false
	}
	return true
}

// put writes a dotted path in a tree, making the groups on the way.
func put(root map[string]any, path string, v any) {
	segs := strings.Split(path, ".")
	for _, seg := range segs[:len(segs)-1] {
		next, ok := root[seg].(map[string]any)
		if !ok {
			next = map[string]any{}
			root[seg] = next
		}
		root = next
	}
	root[segs[len(segs)-1]] = v
}

func clone(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		if sub, ok := v.(map[string]any); ok {
			v = clone(sub)
		}
		out[k] = v
	}
	return out
}
