package settings

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"
)

// LoadFile reads, parses and checks an operator settings file (JSON or YAML;
// YAML is a superset, so one parser covers both). A missing path is not an
// error: many deployments (a laptop) have no file, and the base layer is then
// just the code defaults. A file that does not parse, or that holds any value
// a console save would refuse, is an error: one line per problem, each led by
// the file's path and the setting's name, and never a value, which may be a
// secret.
func LoadFile(path string) (Doc, error) {
	if path == "" {
		return Doc{}, nil
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Doc{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("settings: read file %q: %w", path, err)
	}
	doc, bad := parseFile(b)
	if len(bad) > 0 {
		for i := range bad {
			bad[i] = path + ": " + bad[i]
		}
		return nil, errors.New(strings.Join(bad, "\n"))
	}
	return doc, nil
}

// parseFile is the pure half of LoadFile: the document, or what is wrong.
func parseFile(b []byte) (Doc, []string) {
	top, problem := readDocument(b)
	if problem != "" {
		return nil, []string{problem}
	}
	doc := Doc{}
	if top == nil {
		return doc, nil
	}
	sections, ok := asMap(top)
	if !ok {
		return nil, []string{"the file must be a set of sections, each written as a name and a colon, such as retention:"}
	}
	var bad []string
	for _, ns := range slices.Sorted(maps.Keys(sections)) {
		if _, known := namespaceType[ns]; !known {
			if sections[ns] == nil {
				bad = append(bad, "a name with no value is not a settings section (name not shown)")
				continue
			}
			bad = append(bad, printableName(ns)+": there is no settings section with this name")
			continue
		}
		if sections[ns] == nil {
			continue // a section with every line commented out
		}
		keys, ok := asMap(sections[ns])
		if !ok {
			bad = append(bad, ns+": must be a set of settings, each written as name: value")
			continue
		}
		doc[ns] = keys
		patch := map[string]any{}
		for _, key := range slices.Sorted(maps.Keys(keys)) {
			// A name with no value that is no setting's may be the value
			// itself, typed after a comma where the colon goes.
			if _, known := indexSettingFields()[ns][key]; !known && keys[key] == nil {
				bad = append(bad, ns+": a name with no value is not a setting here (name not shown)")
				continue
			}
			name := ns + "." + printableName(key)
			if hasTime(keys[key]) {
				bad = append(bad, name+": is read as a date: put it in quotes to keep it as text")
				continue
			}
			v, err := jsonShape(keys[key])
			if err != nil {
				bad = append(bad, name+": "+err.Error())
				continue
			}
			// A null is a delete to a console save; in a file it is a line
			// left unfinished, and would shadow the default with nothing.
			field := indexSettingFields()[ns][key]
			bad = append(bad, nulls(name, v, field.Type)...)
			patch[key] = v
		}
		for _, p := range problems(ns, patch) {
			bad = append(bad, ns+"."+printableName(p.Key)+": "+p.Plain)
		}
	}
	return doc, bad
}

// asMap reads a YAML mapping, whose keys are not always strings.
func asMap(v any) (map[string]any, bool) {
	switch m := v.(type) {
	case map[string]any:
		return m, true
	case map[any]any:
		out := make(map[string]any, len(m))
		for k, e := range m {
			out[fmt.Sprint(k)] = e
		}
		return out, true
	}
	return nil, false
}

// nulls reports every null at or under v, a value of type t (nil when the
// name is no setting's). A name with no value is never shown unless it is a
// setting's or a field's own.
func nulls(name string, v any, t reflect.Type) []string {
	const noValue = ": has no value: give it one, or remove the line"
	if v == nil {
		return []string{name + noValue}
	}
	m, _ := v.(map[string]any)
	var out []string
	for _, k := range slices.Sorted(maps.Keys(m)) {
		child, known := childType(t, k)
		if m[k] == nil && !known {
			out = append(out, name+": a name under it has no value (name not shown)")
			continue
		}
		out = append(out, nulls(name+"."+printableName(k), m[k], child)...)
	}
	return out
}

// childType is the type under key in a value of type t, and whether key is a
// field's own name, matched in any capitals as the decoder matches it. A map's
// keys are whatever the operator typed, so none is known.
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

// hasTime reports whether YAML read anything at or under v as a date.
func hasTime(v any) bool {
	switch t := v.(type) {
	case time.Time:
		return true
	case map[string]any:
		return slices.ContainsFunc(slices.Collect(maps.Values(t)), hasTime)
	case []any:
		return slices.ContainsFunc(t, hasTime)
	}
	return false
}

var yamlLine = regexp.MustCompile(`line (\d+)`)

// yamlProblem is a parse failure as its line number alone: the parser's own
// text can quote the file (an alias name, a value under an explicit tag).
func yamlProblem(err error) string {
	said := "is not valid YAML or JSON"
	if strings.Contains(err.Error(), "already defined") {
		said = "the same name is written twice"
	}
	if m := yamlLine.FindStringSubmatch(err.Error()); m != nil {
		said += " (line " + m[1] + ")"
	}
	return said
}
