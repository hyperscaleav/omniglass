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
	line := keyLines(b)
	sections, ok := asMap(top)
	if !ok {
		return nil, []string{"the file must be a set of sections, each written as a name and a colon, such as retention:"}
	}
	var bad []string
	for _, ns := range slices.Sorted(maps.Keys(sections)) {
		if _, known := namespaceType[ns]; !known {
			if sections[ns] == nil {
				bad = append(bad, "a name with no value is not a settings section (name not shown)"+line(ns))
				continue
			}
			bad = append(bad, shownName(ns, sections[ns])+": there is no settings section with this name")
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
			field, known := childType(namespaceType[ns], key)
			if !known && keys[key] == nil {
				bad = append(bad, ns+": a name with no value is not a setting here (name not shown)"+line(ns, key))
				continue
			}
			name := ns + "." + shownName(key, keys[key])
			if known {
				name = ns + "." + key
				if found, text := dateAt(keys[key], field); found {
					say := "is read as a date, which this setting does not take"
					if text {
						say = "is read as a date: put it in quotes to keep it as text"
					}
					bad = append(bad, name+": "+say)
					continue
				}
			}
			v, err := jsonShape(keys[key])
			if err != nil {
				bad = append(bad, name+": "+err.Error())
				continue
			}
			// A null is a delete to a console save; in a file it is a line
			// left unfinished, and would shadow the default with nothing.
			bad = append(bad, nulls(ns, map[string]any{key: v}, namespaceType[ns], line, ns)...)
			patch[key] = v
		}
		for _, p := range problems(ns, patch) {
			name := p.Key
			if _, known := childType(namespaceType[ns], name); !known {
				name = shownName(name, keys[name])
			}
			bad = append(bad, ns+"."+name+": "+p.Plain)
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

// nulls reports every null under v, a value of type t at path. The message's
// name stops at the last setting's or field's own name, so a name the operator
// typed beside no value is not shown.
func nulls(name string, v any, t reflect.Type, line func(...string) string, path ...string) []string {
	m, _ := v.(map[string]any)
	var out []string
	for _, k := range slices.Sorted(maps.Keys(m)) {
		child, known := childType(t, k)
		at := append(slices.Clip(path), k)
		switch {
		case known && m[k] == nil:
			out = append(out, name+"."+k+": has no value: give it one, or remove the line"+line(at...))
		case known:
			out = append(out, nulls(name+"."+k, m[k], child, line, at...)...)
		default:
			for _, under := range nullPaths(m[k], at) {
				out = append(out, name+": a name under it has no value (name not shown)"+line(under...))
			}
		}
	}
	return out
}

// nullPaths is the path of every null at or under v, which is at path.
func nullPaths(v any, path []string) [][]string {
	if v == nil {
		return [][]string{path}
	}
	m, _ := v.(map[string]any)
	var out [][]string
	for _, k := range slices.Sorted(maps.Keys(m)) {
		out = append(out, nullPaths(m[k], append(slices.Clip(path), k))...)
	}
	return out
}

// dateAt reports whether YAML read anything at or under v, a value of type t,
// as a date, and whether text goes where it is, so that quoting it would help.
func dateAt(v any, t reflect.Type) (found, text bool) {
	switch d := v.(type) {
	case time.Time:
		return true, t != nil && t.Kind() == reflect.String
	case map[string]any:
		for _, k := range slices.Sorted(maps.Keys(d)) {
			child, _ := childType(t, k)
			if found, text = dateAt(d[k], child); found {
				return found, text
			}
		}
	case []any:
		var elem reflect.Type
		if t != nil && t.Kind() == reflect.Slice {
			elem = t.Elem()
		}
		for _, e := range d {
			if found, text = dateAt(e, elem); found {
				return found, text
			}
		}
	}
	return false, false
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
