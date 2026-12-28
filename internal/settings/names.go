package settings

import (
	"reflect"
	"regexp"
	"strings"
)

// The names a start-up message may show. A name with no value is never shown,
// at any depth, unless it is a setting's or a field's own.

var plainName = regexp.MustCompile(`^[A-Za-z0-9_.\[\]-]{1,64}$`)

const hiddenName = "(a name not shown)"

// printableName is a name the operator typed, cut at the first colon
// (key_secret:abc with no space is one name to YAML), or left out when it is
// not shaped like a name.
func printableName(s string) string {
	s, _, _ = strings.Cut(s, ":")
	if !plainName.MatchString(s) {
		return hiddenName
	}
	return s
}

// shownName is a typed name that is not known to be a setting's: hidden when
// nothing is beside it.
func shownName(name string, value any) string {
	if holdsNothing(value) {
		return hiddenName
	}
	return printableName(name)
}

// holdsNothing reports whether v is no value: a null, or a mapping with no
// value anywhere under it.
func holdsNothing(v any) bool {
	if v == nil {
		return true
	}
	m, ok := asMap(v)
	if !ok {
		return false
	}
	for _, e := range m {
		if !holdsNothing(e) {
			return false
		}
	}
	return true
}

// childType is the type under key in a value of type t (nil when unknown), and
// whether key is a field's own name, matched in any capitals as the decoder
// matches it. A map's keys are whatever the operator typed, so none is known.
func childType(t reflect.Type, key string) (reflect.Type, bool) {
	switch {
	case t == nil:
	case t.Kind() == reflect.Map:
		return t.Elem(), false
	case t.Kind() == reflect.Struct:
		for i := range t.NumField() {
			if f := t.Field(i); strings.EqualFold(jsonName(f), key) {
				return f.Type, true
			}
		}
	}
	return nil, false
}

// shownPath is a dotted path inside v, a value of type t, as far as it may be
// shown: it stops at a name that is not a field's own and has nothing beside it.
func shownPath(path string, v any, t reflect.Type) string {
	var shown []string
	for _, seg := range strings.Split(path, ".") {
		name, _, _ := strings.Cut(seg, "[")
		if name != "" {
			child, known := childType(t, name)
			m, _ := asMap(v)
			v, t = m[name], child
			if !known && holdsNothing(v) {
				return strings.Join(append(shown, "a name under it"), ".")
			}
		}
		shown = append(shown, seg)
	}
	return printableName(strings.Join(shown, "."))
}
