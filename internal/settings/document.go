package settings

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// readDocument decodes a settings file's one document, or says what is wrong
// with it. Valid JSON is read as JSON: the YAML parser refuses some of it (\/
// and a surrogate pair). Anything else is read as YAML.
func readDocument(b []byte) (any, string) {
	if j := bytes.TrimPrefix(b, []byte("\ufeff")); json.Valid(j) {
		return readJSON(j)
	}
	dec := yaml.NewDecoder(bytes.NewReader(b))
	var top any
	if err := dec.Decode(&top); err != nil && !errors.Is(err, io.EOF) {
		return nil, yamlProblem(b, err)
	}
	// An empty document after a closing --- is nothing; anything in a later
	// one would be silently left out.
	for {
		var more any
		err := dec.Decode(&more)
		if errors.Is(err, io.EOF) {
			return top, ""
		}
		if err != nil {
			return nil, yamlProblem(b, err)
		}
		if more != nil {
			return nil, "the file holds more than one YAML document, and only the first would be read: remove the --- line"
		}
	}
}

// readJSON decodes valid JSON into the shapes YAML gives: a whole number is an
// int, and a name written twice in one object is refused.
func readJSON(b []byte) (any, string) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var value func() (any, string)
	value = func() (any, string) {
		tok, err := dec.Token()
		if err != nil {
			return nil, "is not valid YAML or JSON"
		}
		switch t := tok.(type) {
		case json.Number:
			return jsonNumber(t.String()), ""
		case json.Delim:
			if t == '[' {
				list := []any{}
				for dec.More() {
					v, problem := value()
					if problem != "" {
						return nil, problem
					}
					list = append(list, v)
				}
				_, _ = dec.Token() // the ]
				return list, ""
			}
			object := map[string]any{}
			for dec.More() {
				key, problem := value()
				if problem != "" {
					return nil, problem
				}
				name, _ := key.(string)
				if _, twice := object[name]; twice {
					line := 1 + bytes.Count(b[:dec.InputOffset()], []byte("\n"))
					return nil, fmt.Sprintf("the same name is written twice (line %d)", line)
				}
				if object[name], problem = value(); problem != "" {
					return nil, problem
				}
			}
			_, _ = dec.Token() // the }
			return object, ""
		}
		return tok, ""
	}
	return value()
}

// jsonNumber is a JSON number as YAML would read it: an int when it is written
// as one and fits, else a float.
func jsonNumber(s string) any {
	if !strings.ContainsAny(s, ".eE") {
		if i, err := strconv.Atoi(s); err == nil {
			return i
		}
	}
	// Out of range gives an infinity, which no setting takes.
	f, _ := strconv.ParseFloat(s, 64)
	return f
}

// jsonOnly are the escapes the YAML parser refuses in a JSON file.
var jsonOnly = regexp.MustCompile(`\\/|\\u[dD][89a-fA-F][0-9a-fA-F]{2}`)

// keyLines gives the line of the name at a path, or 0 when the YAML parser
// cannot say: a name an alias brought, or one written with such an escape.
func keyLines(b []byte) func(...string) int {
	var doc yaml.Node
	if json.Valid(b) {
		b = jsonOnly.ReplaceAll(b, []byte("_"))
	}
	if err := yaml.Unmarshal(b, &doc); err != nil || len(doc.Content) == 0 {
		return func(...string) int { return 0 }
	}
	return func(path ...string) int {
		node, line := doc.Content[0], 0
		for _, name := range path {
			var next *yaml.Node
			for i := 0; node.Kind == yaml.MappingNode && i+1 < len(node.Content); i += 2 {
				if node.Content[i].Value == name {
					line, next = node.Content[i].Line, node.Content[i+1]
					break
				}
			}
			if next == nil {
				return 0
			}
			node = next
		}
		return line
	}
}
