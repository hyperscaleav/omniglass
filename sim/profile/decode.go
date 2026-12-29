package profile

import (
	"bytes"
	"errors"
	"io"
	"math"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// This file reads a profile's YAML into the format's types (format.go),
// strictly: a setting the format does not have, a value of the wrong kind and a
// missing one are each a mistake with a line. yaml.v3's own strict decoding
// names Go types and stops at the first mistake, so the walk is ours.

// word is a text setting and the line it is on.
type word struct {
	s    string
	line int
}

// span is a length of time and the line it is on.
type span struct {
	d    time.Duration
	line int
}

// place is where a group of settings starts, and the line of each one given.
type place struct {
	line int
	keys map[string]int
}

// on is the line of a setting, the group's own when it is not given.
func (p place) on(key string) int {
	if l, ok := p.keys[key]; ok {
		return l
	}
	return p.line
}

var (
	wordType  = reflect.TypeFor[word]()
	spanType  = reflect.TypeFor[span]()
	placeType = reflect.TypeFor[place]()
	nodeType  = reflect.TypeFor[*yaml.Node]()
)

// yamlLine is the line yaml.v3 names in an error of its own.
var yamlLine = regexp.MustCompile(`^yaml: line (\d+): (.*)$`)

// oddLineEnd is what YAML also ends a line at, which would hide lines from the
// count.
var oddLineEnd = regexp.MustCompile(`[\r\x{85}\x{2028}\x{2029}]`)

// parse reads the file as one YAML document and refuses the parts of YAML a
// profile does not use. It returns nil when there is nothing to read further.
func parse(r *report, data []byte) *yaml.Node {
	if n := lineCount(data); n > MaxLines {
		r.say(MaxLines+1, "a profile has at most %d lines, and this one has %d: move behavior into a Go block", MaxLines, n)
		return nil
	}
	if at := oddLineEnd.FindIndex(bytes.ReplaceAll(data, []byte("\r\n"), []byte(" \n"))); at != nil {
		r.say(1+bytes.Count(data[:at[0]], []byte("\n")), "a line ends in a line feed here, and this one ends another way")
		return nil
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var doc yaml.Node
	if err := dec.Decode(&doc); err != nil {
		if errors.Is(err, io.EOF) {
			r.say(1, "the file is empty")
			return nil
		}
		named, why := yamlError(err)
		r.say(max(named, mistakeLine(data)), "this is not YAML we can read: %s", why)
		return nil
	}
	var second yaml.Node
	if err := dec.Decode(&second); !errors.Is(err, io.EOF) {
		r.say(max(second.Line, 1), "one file holds one profile: start a new file for the next")
		return nil
	}
	root := doc.Content[0]
	plainYAML(r, root)
	if len(r.found) > 0 {
		return nil
	}
	return root
}

func yamlError(err error) (line int, why string) {
	if m := yamlLine.FindStringSubmatch(err.Error()); m != nil {
		line, _ = strconv.Atoi(m[1])
		return line, m[2]
	}
	return 1, strings.TrimPrefix(err.Error(), "yaml: ")
}

// mistakeLine is the line a file stops being YAML on: the one after the longest
// start of it that reads. yaml.v3 often names the start of the group the mistake
// is in, which can be many lines above.
func mistakeLine(data []byte) int {
	lines := bytes.SplitAfter(data, []byte("\n"))
	for n := len(lines) - 1; n > 0; n-- {
		var doc yaml.Node
		if yaml.Unmarshal(bytes.Join(lines[:n], nil), &doc) == nil {
			return n + 1
		}
	}
	return 1
}

func lineCount(data []byte) int {
	n := bytes.Count(data, []byte("\n"))
	if len(data) > 0 && data[len(data)-1] != '\n' {
		n++
	}
	return n
}

// plainYAML refuses what would let one line stand for many or run something:
// anchors and aliases, merged groups, tags of the author's own (!include), and
// templates. It also refuses a setting given twice.
func plainYAML(r *report, n *yaml.Node) {
	switch {
	case n.Kind == yaml.AliasNode:
		r.say(n.Line, "a profile cannot reuse a part with *%s: write it out", n.Value)
		return
	case n.Anchor != "":
		r.say(n.Line, "a profile cannot name a part with &%s to reuse it: write it out", n.Anchor)
	case strings.HasPrefix(n.Tag, "!") && !strings.HasPrefix(n.Tag, "!!"):
		r.say(n.Line, "a profile cannot use %s: it holds everything it needs, with no includes or tags", n.Tag)
	case n.Kind == yaml.ScalarNode && strings.Contains(n.Value, "{{"):
		r.say(n.Line, "a profile holds no templates: put a value in text as ${status.device.power}")
	}
	if n.Kind == yaml.MappingNode {
		seen := map[string]bool{}
		for i := 0; i+1 < len(n.Content); i += 2 {
			k := n.Content[i]
			if k.Kind != yaml.ScalarNode {
				r.say(k.Line, "a setting's name is text")
				continue
			}
			if k.Tag == "!!merge" {
				r.say(k.Line, "a profile cannot merge one group into another with <<: write it out")
				continue
			}
			if seen[k.Value] {
				r.say(k.Line, "%q is given twice in the same group", k.Value)
			}
			seen[k.Value] = true
		}
	}
	for _, c := range n.Content {
		plainYAML(r, c)
	}
}

// fill reads a node into a value of the format's types. what names the value in
// an error.
func fill(r *report, n *yaml.Node, v reflect.Value, what string) {
	if n.Tag == "!!null" && v.Type() != nodeType {
		r.say(n.Line, "%q has nothing under it", what)
		return
	}
	switch v.Type() {
	case nodeType:
		v.Set(reflect.ValueOf(n))
		return
	case wordType:
		if s, ok := textOf(r, n, what); ok {
			v.Set(reflect.ValueOf(word{s, n.Line}))
		}
		return
	case spanType:
		if s, ok := textOf(r, n, what); ok {
			d, err := time.ParseDuration(s)
			if err != nil || d <= 0 {
				r.say(n.Line, "%q should be a length of time such as 30s or 15m, not %q", what, s)
				return
			}
			v.Set(reflect.ValueOf(span{d, n.Line}))
		}
		return
	}
	switch v.Kind() {
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
		fill(r, n, v.Elem(), what)
	case reflect.Struct:
		fillGroup(r, n, v, what)
	case reflect.Slice:
		if n.Kind != yaml.SequenceNode {
			r.say(n.Line, "%q should be a list", what)
			return
		}
		out := reflect.MakeSlice(v.Type(), len(n.Content), len(n.Content))
		for i, c := range n.Content {
			fill(r, c, out.Index(i), what)
		}
		v.Set(out)
	case reflect.Map:
		if n.Kind != yaml.MappingNode {
			r.say(n.Line, "%q should be a group of names and values", what)
			return
		}
		out := reflect.MakeMap(v.Type())
		for i := 0; i+1 < len(n.Content); i += 2 {
			e := reflect.New(v.Type().Elem()).Elem()
			fill(r, n.Content[i+1], e, n.Content[i].Value)
			out.SetMapIndex(reflect.ValueOf(n.Content[i].Value), e)
		}
		v.Set(out)
	case reflect.Bool:
		if b, ok := scalar(r, n).(bool); ok {
			v.SetBool(b)
			return
		}
		r.say(n.Line, "%q should be true or false", what)
	case reflect.Int:
		if i, ok := scalar(r, n).(int); ok {
			v.SetInt(int64(i))
			return
		}
		r.say(n.Line, "%q should be a whole number", what)
	case reflect.Float64:
		switch x := scalar(r, n).(type) {
		case int:
			v.SetFloat(float64(x))
		case float64:
			v.SetFloat(x)
		default:
			r.say(n.Line, "%q should be a number", what)
		}
	}
}

// fillGroup reads a group of settings into a struct: each field's key tag is
// the setting's name, with ",need" when the format cannot do without it.
func fillGroup(r *report, n *yaml.Node, v reflect.Value, what string) {
	if n.Kind != yaml.MappingNode {
		r.say(n.Line, "%q should be a group of settings", what)
		return
	}
	type setting struct {
		field int
		need  bool
	}
	known, names := map[string]setting{}, []string{}
	at := place{line: n.Line, keys: map[string]int{}}
	t := v.Type()
	for i := range t.NumField() {
		if key := t.Field(i).Tag.Get("key"); key != "" {
			name, need := strings.CutSuffix(key, ",need")
			known[name] = setting{i, need}
			names = append(names, name)
		}
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, c := n.Content[i], n.Content[i+1]
		s, ok := known[k.Value]
		if !ok {
			r.say(k.Line, "%q is not a setting of %s: it takes %s", k.Value, what, list(names))
			continue
		}
		at.keys[k.Value] = k.Line
		fill(r, c, v.Field(s.field), k.Value)
	}
	for _, name := range names {
		if _, given := at.keys[name]; known[name].need && !given {
			r.say(n.Line, "%s needs %q", what, name)
		}
	}
	for i := range t.NumField() {
		if t.Field(i).Type == placeType {
			v.Field(i).Set(reflect.ValueOf(at))
		}
	}
}

func textOf(r *report, n *yaml.Node, what string) (string, bool) {
	switch {
	case n.Kind != yaml.ScalarNode:
		r.say(n.Line, "%q should be text", what)
	case n.Tag != "!!str":
		r.say(n.Line, "%q should be text: put quotes around %s", what, n.Value)
	default:
		return n.Value, true
	}
	return "", false
}

// scalar is a single value as Go holds it: text, a whole number, a number or
// true or false. Anything else is a mistake, and nil.
func scalar(r *report, n *yaml.Node) any {
	switch n.Tag {
	case "!!str":
		return n.Value
	case "!!bool":
		var b bool
		if n.Decode(&b) == nil {
			return b
		}
	case "!!int":
		var i int
		if n.Decode(&i) == nil {
			return i
		}
		r.say(n.Line, "%s is too large a number", n.Value)
		return nil
	case "!!float":
		var f float64
		if n.Decode(&f) == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
			return f
		}
		r.say(n.Line, "%s is not a number a component can report", n.Value)
		return nil
	case "!!null":
		r.say(n.Line, "a value is missing here")
		return nil
	case "!!timestamp":
		r.say(n.Line, "put quotes around the date %s", n.Value)
		return nil
	}
	r.say(n.Line, "%q is not text, a number, or true or false", n.Value)
	return nil
}

// tree is a node as the engine holds state: maps, lists and single values.
func tree(r *report, n *yaml.Node) any {
	switch n.Kind {
	case yaml.MappingNode:
		out := make(map[string]any, len(n.Content)/2)
		for i := 0; i+1 < len(n.Content); i += 2 {
			out[n.Content[i].Value] = tree(r, n.Content[i+1])
		}
		return out
	case yaml.SequenceNode:
		out := make([]any, len(n.Content))
		for i, c := range n.Content {
			out[i] = tree(r, c)
		}
		return out
	}
	return scalar(r, n)
}
