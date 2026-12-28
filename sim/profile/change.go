package profile

import (
	"maps"
	"slices"

	"github.com/hyperscaleav/omniglass/internal/expression"
	"github.com/hyperscaleav/omniglass/sim/spec"
	"github.com/hyperscaleav/omniglass/sim/surface"
)

// change builds one of the things a component does on its own: its steps, each a
// block, then the events that report them. A block's notes join root, the state
// the component starts with.
func (b *builder) change(c change, root map[string]any) spec.Tick {
	t := spec.Tick{Name: c.Name.s, Interval: c.Every.d, OnStart: c.OnStart}
	if _, ok := b.parts[c.Name.s]; ok {
		b.r.say(c.Name.line, "two changes are named %s", c.Name.s)
	}
	if len(c.Steps) == 0 && len(c.Events) == 0 {
		b.r.say(c.At.line, "change %s does nothing: give it steps or events", c.Name.s)
	}
	b.parts[c.Name.s] = nil
	n := names{state: b.state}
	offers, happens := map[string]func(spec.Component) any{}, []string{}
	var turns []turn
	for _, s := range c.Steps {
		p, ok := use(b.r, b.state, s)
		if !ok || !b.keep(s, p, root) {
			continue
		}
		b.parts[c.Name.s] = append(b.parts[c.Name.s], p)
		turns = append(turns, b.turn(s, p))
		for _, path := range append(slices.Clone(p.writes), notes(p)...) {
			if !slices.Contains(t.Writes, path) {
				t.Writes = append(t.Writes, path)
			}
		}
		for _, h := range p.happens {
			if slices.Contains(happens, h) {
				b.r.say(s.At.line, "two blocks of change %s both say %s", c.Name.s, h)
			}
			happens = append(happens, h)
		}
		maps.Copy(offers, p.offers)
	}
	n.block = slices.Sorted(maps.Keys(offers))
	t.Run = runner(turns)
	if events := b.events(c.Events, n, happens); len(events) > 0 {
		parts := b.parts[c.Name.s]
		t.Emit = func(d spec.Component, _ spec.TickContext) []spec.Event {
			var out []spec.Event
			said := map[string]bool{}
			for _, p := range parts {
				if p.happened != nil {
					said[p.happened(d)] = true
				}
			}
			events.sendOn(scope{d: d, block: offers}, said, func(e spec.Event) { out = append(out, e) })
			return out
		}
	}
	return t
}

// keep adds a block's notes to the state the component starts with, false when
// another block has notes of those names.
func (b *builder) keep(s step, p part, root map[string]any) bool {
	kept := shapeOf(root, "").kinds
	for _, name := range slices.Sorted(maps.Keys(p.keeps)) {
		if kept[note(name)] != kindNone {
			b.r.say(s.At.line, "a second %s block would share the first one's notes (%s)", s.Use.s, name)
			return false
		}
	}
	for name, v := range p.keeps {
		put(root, note(name), v)
	}
	return true
}

// notes are the paths of the notes a block writes, in the order it lists them.
func notes(p part) []string {
	out := make([]string, len(p.keepsOrder))
	for i, name := range p.keepsOrder {
		out[i] = note(name)
	}
	return out
}

// turn is one step as it runs: whether it applies, the block, and what is
// written instead when it does not apply.
type turn struct {
	when      *formula
	run       func(spec.Component, spec.TickContext) []surface.Change
	otherwise []surface.Change
}

func (b *builder) turn(s step, p part) turn {
	t := turn{run: p.run}
	if s.When.s != "" {
		t.when = b.state.formula(b.r, s.When, expression.Bool)
		if len(p.happens) > 0 {
			// A turn it sat out would leave what it said last, to be sent again.
			b.r.say(s.When.line, "the %s block says what happened each turn, so it cannot have a when", s.Use.s)
		}
	}
	if s.Otherwise != nil {
		if s.When.s == "" || len(p.writes) != 1 {
			b.r.say(s.At.on("otherwise"), "otherwise is for a step with a when, whose block writes one value")
			return t
		}
		v := scalar(b.r, s.Otherwise)
		if want := b.state.kinds[p.writes[0]]; v != nil && kindOf(v) != want {
			b.r.say(s.At.on("otherwise"), "%s holds %s, and otherwise gives %s", p.writes[0], want, kindOf(v))
		}
		t.otherwise = changes(p.writes[0], v)
	}
	return t
}

// runner runs a change's steps in order, each reading what the ones before it
// wrote, and gives every write to be made as one.
func runner(turns []turn) func(spec.Component, spec.TickContext) []surface.Change {
	return func(d spec.Component, c spec.TickContext) []surface.Change {
		var out []surface.Change
		view := ahead{Component: d, wrote: map[string]any{}}
		for _, t := range turns {
			did := t.otherwise
			if t.when.holds(view) {
				did = t.run(view, c)
			}
			for _, ch := range did {
				view.wrote[ch.Path] = ch.Value
			}
			out = append(out, did...)
		}
		return out
	}
}

// ahead is a component as a later step sees it: the writes of the steps before
// it are there, though the engine has not made them yet.
type ahead struct {
	spec.Component
	wrote map[string]any
}

func (a ahead) Read(path string) any {
	if v, ok := a.wrote[path]; ok {
		return v
	}
	return a.Component.Read(path)
}
