package settings

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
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
	dec := yaml.NewDecoder(bytes.NewReader(b))
	var top any
	if err := dec.Decode(&top); err != nil && !errors.Is(err, io.EOF) {
		return nil, []string{yamlProblem(err)}
	}
	// An empty document after a closing --- is nothing; anything in a later
	// one would be silently left out.
	for {
		var more any
		err := dec.Decode(&more)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, []string{yamlProblem(err)}
		}
		if more != nil {
			return nil, []string{"the file holds more than one YAML document, and only the first would be read: remove the --- line"}
		}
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
			v, err := jsonShape(keys[key])
			if err != nil {
				bad = append(bad, name+": "+err.Error())
				continue
			}
			// A null is a delete to a console save; in a file it is a line
			// left unfinished, and would shadow the default with nothing.
			for _, at := range nulls(name, v) {
				bad = append(bad, at+": has no value: give it one, or remove the line")
			}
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

// nulls names every null at or under v.
func nulls(name string, v any) []string {
	if v == nil {
		return []string{name}
	}
	m, _ := v.(map[string]any)
	var out []string
	for _, k := range slices.Sorted(maps.Keys(m)) {
		out = append(out, nulls(name+"."+printableName(k), m[k])...)
	}
	return out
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
