package profile

import (
	"maps"
	"slices"

	"github.com/hyperscaleav/omniglass/internal/expression"
	"github.com/hyperscaleav/omniglass/sim/spec"
)

// report line of a component's live feed, ready to send.
type message struct {
	name string
	on   []string
	when *formula
	let  map[string]said
	data value
}

type messages []message

// events compiles a list of events. happens are what the change's blocks may
// say happened, which an event is sent on.
func (b *builder) events(in []event, n names, happens []string) messages {
	var out messages
	for _, e := range in {
		m := message{name: e.Name.s, let: map[string]said{}}
		if _, given := e.At.keys["on"]; given && len(e.On) == 0 {
			b.r.say(e.At.on("on"), "on names what the event is sent for: list one, or leave it out")
		}
		for _, w := range e.On {
			if !slices.Contains(happens, w.s) {
				if len(happens) == 0 {
					b.r.say(w.line, "nothing here says %q happened: on is for a change whose block says so", w.s)
				} else {
					b.r.say(w.line, "no block of this change says %q happened: it says %s", w.s, list(happens))
				}
			}
			m.on = append(m.on, w.s)
		}
		if e.When.s != "" {
			m.when = b.state.formula(b.r, e.When, expression.Bool)
		}
		for _, name := range slices.Sorted(maps.Keys(e.Let)) {
			v := e.Let[name]
			want := expression.String
			if v.Decimals != nil {
				want = expression.Float
				if *v.Decimals < 0 || *v.Decimals > 9 {
					b.r.say(v.At.on("decimals"), "decimals should be from 0 to 9")
				}
			}
			m.let[name] = said{b.state.formula(b.r, v.Value, want), v.Decimals}
		}
		with := n
		with.let = slices.Sorted(maps.Keys(e.Let))
		m.data = with.value(b.r, e.Data)
		out = append(out, m)
	}
	return out
}

// send publishes a route's events.
func (ms messages) send(s scope, publish func(spec.Event)) { ms.sendOn(s, nil, publish) }

// sendOn publishes, in order, the events that apply: one with an on only when
// one of the things it names happened.
func (ms messages) sendOn(s scope, happened map[string]bool, publish func(spec.Event)) {
	for _, m := range ms {
		if m.on != nil && !slices.ContainsFunc(m.on, func(name string) bool { return happened[name] }) {
			continue
		}
		if !m.when.holds(s.d) {
			continue
		}
		s.let = m.let
		publish(spec.Event{Name: m.name, Data: compact(m.data(s))})
	}
}
