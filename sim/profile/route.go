package profile

import (
	"encoding/json"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/hyperscaleav/omniglass/sim/profile/page/kestrelvroom"
	"github.com/hyperscaleav/omniglass/sim/spec"
	"github.com/hyperscaleav/omniglass/sim/surface"
	"github.com/hyperscaleav/omniglass/sim/surface/httpapi"
)

// pages are the web pages a route may name, each a Go package of its own.
var pages = map[string]spec.HTTPHandler{
	"kestrel-vroom": kestrelvroom.Render,
}

// route builds one route: a document, a page, or a change and its answer.
func (b *builder) route(rt route) spec.HTTPRoute {
	out := spec.HTTPRoute{Match: rt.Match.s, Summary: rt.Summary.s, Example: rt.Example.s, Private: rt.Private, Handle: refused}
	if rt.Example.s != "" && !json.Valid([]byte(rt.Example.s)) {
		b.r.say(rt.Example.line, "the example should be the JSON a request sends")
	}
	kinds := 0
	for _, given := range []bool{rt.Document != nil, rt.Page.s != "", rt.Answer != nil} {
		if given {
			kinds++
		}
	}
	if kinds != 1 {
		b.r.say(rt.At.line, "route %s needs exactly one of document, page or answer", rt.Match.s)
		return out
	}
	if rt.Answer == nil {
		for _, key := range []string{"set", "restart_uptime", "do", "reset", "events"} {
			if _, ok := rt.At.keys[key]; ok {
				b.r.say(rt.At.on(key), "a route that changes something gives an answer, not a document or a page")
			}
		}
	}
	switch {
	case rt.Page.s != "":
		h, ok := pages[rt.Page.s]
		if !ok {
			b.r.say(rt.Page.line, "there is no page named %q: the pages are %s", rt.Page.s, list(slices.Sorted(maps.Keys(pages))))
			return out
		}
		out.Handle = h
	case rt.Document != nil:
		doc := names{state: b.state}.value(b.r, rt.Document)
		out.Handle = func(d spec.Component, _ spec.HTTPRequest) spec.HTTPResponse {
			return reply(httpapi.Document(doc(scope{d: d})))
		}
	default:
		b.action(rt, &out)
	}
	return out
}

func refused(spec.Component, spec.HTTPRequest) spec.HTTPResponse {
	return spec.Failure(500, "this route is not built")
}

func reply(body []byte) spec.HTTPResponse {
	return spec.HTTPResponse{ContentType: "application/json", Body: body}
}

// action builds a route that changes the component. The fields a request sets
// go through httpapi.Control, the one reader of a control request every family
// uses, so a profile's refusals read as theirs do.
func (b *builder) action(rt route, out *spec.HTTPRoute) {
	writes := b.writes(rt)
	n := names{state: b.state}
	var fields []httpapi.Field
	for _, f := range rt.Set {
		if slices.Contains(n.request, f.Field.s) {
			b.r.say(f.Field.line, "field %s is read twice: give it two paths", f.Field.s)
		}
		n.request = append(n.request, f.Field.s)
		fields = append(fields, b.field(f)...)
	}
	events := b.events(rt.Events, n, nil)
	answer := names{state: b.state}.value(b.r, rt.Answer)
	if len(rt.Set) == 0 {
		b.fixed[rt.Match.s] = writes
		out.Handle = func(d spec.Component, _ spec.HTTPRequest) spec.HTTPResponse {
			if err := d.WriteMany(writes(d)...); err != nil {
				return spec.Failure(500, err.Error())
			}
			s := scope{d: d}
			events.send(s, d.Publish)
			return reply(httpapi.Spaced(answer(s)))
		}
		return
	}
	if len(b.r.found) > 0 {
		return // a pattern that does not compile is not handed to Control
	}
	sent := func(d spec.Component, taken map[string]httpapi.Taken) {
		events.send(scope{d: d, request: taken}, d.Publish)
	}
	*out = httpapi.Control{
		Match: out.Match, Summary: out.Summary, Example: out.Example, Fields: fields,
		Also: func(d spec.Component, _ map[string]any) []surface.Change { return writes(d) },
		Done: sent, Ack: func(d spec.Component) any { return answer(scope{d: d}) },
	}.Route()
	out.Private = rt.Private
}

// writes are a route's changes that no field gives, in the order they are made:
// the uptime starts over, then the block acts, then paths go back to how the
// component was built.
func (b *builder) writes(rt route) func(spec.Component) []surface.Change {
	if rt.RestartUptime && b.since == "" {
		b.r.say(rt.At.on("restart_uptime"), "this profile has no uptime to restart")
	}
	for _, w := range rt.Reset {
		b.state.has(b.r, w)
	}
	var act func(spec.Component) []surface.Change
	if rt.Do.s != "" {
		act = b.doing(rt.Do)
	}
	since := b.since
	return func(d spec.Component) []surface.Change {
		var out []surface.Change
		if rt.RestartUptime {
			out = append(out, surface.Change{Path: since, Value: d.Now().Unix()})
		}
		if act != nil {
			out = append(out, act(d)...)
		}
		for _, w := range rt.Reset {
			out = append(out, httpapi.Reset(d, w.s)...)
		}
		return out
	}
}

// doing is what a route asks of a block: <change>.<action>.
func (b *builder) doing(w word) func(spec.Component) []surface.Change {
	have := []string{}
	for _, name := range slices.Sorted(maps.Keys(b.parts)) {
		for _, p := range b.parts[name] {
			for _, action := range slices.Sorted(maps.Keys(p.actions)) {
				if w.s == name+"."+action {
					return p.actions[action]
				}
				have = append(have, name+"."+action)
			}
		}
	}
	if len(have) == 0 {
		b.r.say(w.line, "no block of this profile can do %q", w.s)
	} else {
		b.r.say(w.line, "no block of this profile can do %q: it can do %s", w.s, list(have))
	}
	return nil
}

// fieldKinds are the kinds of value a request may set.
var fieldKinds = map[string]httpapi.FieldKind{"number": httpapi.Number, "flag": httpapi.Flag, "choice": httpapi.Choice, "pattern": httpapi.Matched}

func (b *builder) field(f field) []httpapi.Field {
	k, ok := fieldKinds[f.Kind.s]
	if !ok {
		b.r.say(f.Kind.line, "there is no kind of field %q: the kinds are %s", f.Kind.s, list(slices.Sorted(maps.Keys(fieldKinds))))
		return nil
	}
	if _, given := f.At.keys["values"]; given != (k == httpapi.Choice) {
		b.r.say(f.At.on("values"), "a choice lists its values, and no other kind does")
	}
	if _, given := f.At.keys["pattern"]; given != (k == httpapi.Matched) {
		b.r.say(f.At.on("pattern"), "a field of kind pattern gives the pattern, and no other kind does")
	}
	re, err := regexp.Compile(f.Pattern.s)
	if err != nil {
		b.r.say(f.Pattern.line, "this pattern does not work: %s", strings.TrimPrefix(err.Error(), "error parsing regexp: "))
	}
	out := httpapi.Field{Name: f.Field.s, Kind: k, Pattern: f.Pattern.s}
	for _, v := range f.Values {
		out.Values = append(out.Values, v.s)
	}
	if f.Default != nil {
		out.Default = scalar(b.r, f.Default)
		switch {
		case k != httpapi.Matched:
			b.r.say(f.At.on("default"), "only a field of kind pattern has a default")
		case err == nil && !re.MatchString(httpapi.FieldText(out.Default)):
			b.r.say(f.At.on("default"), "the default %s does not fit the field's own pattern", httpapi.FieldText(out.Default))
		}
	}
	want := map[httpapi.FieldKind][]kind{httpapi.Number: {kindNumber}, httpapi.Flag: {kindFlag}, httpapi.Choice: {kindText}, httpapi.Matched: {kindText, kindNumber}}[k]
	if len(f.Paths) == 0 {
		b.r.say(f.At.on("paths"), "field %s sets nothing: give it a path", f.Field.s)
	}
	var all []httpapi.Field
	for _, w := range f.Paths {
		b.state.has(b.r, w, want...)
		one := out
		one.Path = w.s
		all = append(all, one)
	}
	return all
}
