package profile

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/hyperscaleav/omniglass/sim/spec"
	"github.com/hyperscaleav/omniglass/sim/surface/httpapi"
)

// A value in a document, an answer or an event is one of three things: itself,
// {from: <path>}, which is what the component holds there, or {text: "..."},
// which is text with values put in it as ${path}. Groups and lists of values
// keep the order they are written in, so a reply's keys do too.

// names is what a value may read beside the state: each source is a prefix and
// the names under it, and is empty where that source does not exist.
type names struct {
	state   state
	request []string // the fields of the request a route has read
	let     []string // the values an event works out
	block   []string // what the change's blocks offer
}

// scope is what a value reads when it is worked out.
type scope struct {
	d       spec.Component
	request map[string]httpapi.Taken
	let     map[string]said
	block   map[string]func(spec.Component) any
}

type value func(scope) any

// ref checks a read and builds it. In text a request's field is written as it
// was sent; on its own it is the value the component kept.
func (n names) ref(r *report, w word, asText bool) value {
	source, name, _ := strings.Cut(w.s, ".")
	from := func(have []string, what string, v value) value {
		if slices.Contains(have, name) {
			return v
		}
		if len(have) == 0 {
			r.say(w.line, "%s cannot be read here: there is no %s", w.s, what)
		} else {
			r.say(w.line, "there is no %s: the %s is %s", w.s, what, list(have))
		}
		return nil
	}
	switch source {
	case "request":
		if len(n.request) == 0 {
			r.say(w.line, "%s cannot be read here: only the events of a route that sets a field read the request", w.s)
			return nil
		}
		return from(n.request, "field this route sets", func(s scope) any {
			if asText {
				return s.request[name].Text
			}
			return s.request[name].Value
		})
	case "let":
		return from(n.let, "value named under let", func(s scope) any { return s.let[name].text(s.d) })
	case "block":
		return from(n.block, "value a block of this change offers", func(s scope) any { return s.block[name](s.d) })
	}
	if !n.state.has(r, w) {
		return nil
	}
	if asText && !n.state.has(r, w, kindText, kindNumber, kindFlag) {
		return nil
	}
	return func(s scope) any { return n.state.read(s.d, w.s) }
}

// value compiles a node of a document. It returns nil when it is wrong, with
// the mistake reported.
func (n names) value(r *report, node *yaml.Node) value {
	switch node.Kind {
	case yaml.MappingNode:
		if len(node.Content) == 2 && node.Content[1].Kind == yaml.ScalarNode {
			w := word{node.Content[1].Value, node.Content[1].Line}
			switch node.Content[0].Value {
			case "from":
				return n.ref(r, w, false)
			case "text":
				return n.text(r, w)
			}
		}
		keys, vals := []string{}, []value{}
		for i := 0; i+1 < len(node.Content); i += 2 {
			keys = append(keys, node.Content[i].Value)
			vals = append(vals, n.value(r, node.Content[i+1]))
		}
		return func(s scope) any {
			out := make(object, len(keys))
			for i := range keys {
				out[i] = member{keys[i], vals[i](s)}
			}
			return out
		}
	case yaml.SequenceNode:
		vals := []value{}
		for _, c := range node.Content {
			vals = append(vals, n.value(r, c))
		}
		return func(s scope) any {
			out := make([]any, len(vals))
			for i := range vals {
				out[i] = vals[i](s)
			}
			return out
		}
	}
	v := scalar(r, node)
	return func(scope) any { return v }
}

// text compiles text with ${path} slots.
func (n names) text(r *report, w word) value {
	var parts []value
	rest := w.s
	for {
		before, after, found := strings.Cut(rest, "${")
		parts = append(parts, func(scope) any { return before })
		if !found {
			break
		}
		name, tail, closed := strings.Cut(after, "}")
		if !closed {
			r.say(w.line, "a ${ in this text is never closed with }")
			return nil
		}
		parts = append(parts, n.ref(r, word{strings.TrimSpace(name), w.line}, true))
		rest = tail
	}
	return func(s scope) any {
		var b strings.Builder
		for _, p := range parts {
			fmt.Fprint(&b, p(s))
		}
		return b.String()
	}
}

// member is one key of an object, and object is a JSON object that keeps the
// order its keys are written in.
type member struct {
	key string
	val any
}

type object []member

// MarshalJSON writes the object's keys in order. Markup is left as written, as
// the rest of a component's documents leave it.
func (o object) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	b.WriteByte('{')
	for i, m := range o {
		if i > 0 {
			b.WriteByte(',')
		}
		if err := enc.Encode(m.key); err != nil {
			return nil, err
		}
		b.WriteByte(':')
		if err := enc.Encode(m.val); err != nil {
			return nil, err
		}
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

// compact is a value as the one line of JSON an event carries.
func compact(v any) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "{}"
	}
	return strings.TrimSuffix(b.String(), "\n")
}
