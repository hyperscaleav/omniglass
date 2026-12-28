package spectest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/hyperscaleav/omniglass/sim/behave"
	"github.com/hyperscaleav/omniglass/sim/calendar"
	"github.com/hyperscaleav/omniglass/sim/spec"
	"github.com/hyperscaleav/omniglass/sim/surface"
)

// Replayed is what a side by side run found.
type Replayed struct {
	// Checks counts what was compared, Ticks and Events what happened in the
	// run: a run in which nothing happened proves nothing.
	Checks, Ticks, Events int
	// Differences are the answers, values and events that were not the same.
	Differences []Difference
	// Layouts are the answers with the same values written differently: other
	// spacing, or keys in another order.
	Layouts map[string]int
	// Notes are the state paths under status.sim (a component's own notes,
	// which no interface serves) that only one side keeps, or that differ.
	Notes map[string]int
}

// Difference is one thing the two sides did not agree on.
type Difference struct{ What, Want, Got string }

func (d Difference) String() string {
	return fmt.Sprintf("%s\n    want %s\n    got  %s", d.What, d.Want, d.Got)
}

// Replay runs one product of two specs side by side for four simulated days
// and compares everything they show: how a simulated component that moves from
// a Go family to a profile is proven to answer as it did (ADR-4178). Both sides
// have the same clock, room and random draws. The room has a calendar for three
// days and none on the fourth. Every body in bodies is sent to every route that
// takes one, in and out of a meeting and with every value moved off its start;
// reads are made each hour.
func Replay(want, got spec.Spec, product string, bodies []string) Replayed {
	r := &replay{a: NewFake(want, product), b: NewFake(got, product), product: product, out: Replayed{Layouts: map[string]int{}, Notes: map[string]int{}}}
	r.same("how many routes and ticks", []int{len(want.HTTP), len(want.Ticks)}, []int{len(got.HTTP), len(got.Ticks)})
	r.same("the identity", want.Identity, got.Identity)
	a, b := listed(want), listed(got)
	r.same("how many things the console lists", len(a), len(b))
	for i := range min(len(a), len(b)) {
		r.same(a[i].what, a[i].value, b[i].value)
	}
	if len(r.out.Differences) > 0 {
		return r.out // the rest pairs routes and ticks by place
	}
	r.states("the starting state")

	cal := calendar.New(24, func(calendar.Room) (calendar.Knobs, bool) {
		return calendar.Knobs{BookingRate: 0.5, SlotMix: map[int]float64{15: 1, 30: 2, 60: 2}, NoShowRate: 0.2, EndEarlyRate: 0.2, EndLateRate: 0.15,
			Attendance: calendar.Range{Min: 2, Max: 6}, WalkInRate: 0.25, Hours: calendar.Hours{Start: 8, End: 18}}, true
	})
	room := calendar.Room{Site: "hq", Building: "tower", Room: "r1"}
	drawA, drawB := behave.NewSource(r.a.ID), behave.NewSource(r.b.ID)
	const day, step = 24 * time.Hour, 15 * time.Second
	start := time.Date(2026, 11, 3, 0, 0, 0, 0, time.UTC)
	for at := time.Duration(0); at < 4*day; at += step {
		now := start.Add(at)
		r.a.Clock, r.b.Clock = now, now
		reading := IdleRoom()
		if at < 3*day && slices.ContainsFunc(want.Ticks, func(t spec.Tick) bool { return at%t.Interval == 0 }) {
			reading = cal.StateAt(room, now)
		}
		when := now.Format("Mon 15:04:05")
		for i, t := range want.Ticks {
			if at%t.Interval != 0 {
				continue
			}
			r.out.Ticks++
			r.turn(t, r.a, spec.TickContext{Room: reading, Now: now, Rand: drawA})
			r.turn(got.Ticks[i], r.b, spec.TickContext{Room: reading, Now: now, Rand: drawB})
			r.states(when + " after " + t.Name)
		}
		if at%time.Hour == 0 {
			r.reads(when)
		}
		// Mid-morning of the second day, inside a meeting's hours, then on the
		// day with no calendar.
		if at == day+10*time.Hour+10*time.Minute || at == 3*day+2*time.Hour {
			r.requests(when, bodies)
		}
	}
	r.events()
	r.platform()
	r.moved(bodies)
	return r.out
}

type replay struct {
	a, b    *Fake
	product string
	out     Replayed
}

func (r *replay) same(what string, want, got any) {
	r.out.Checks++
	if !reflect.DeepEqual(want, got) {
		r.out.Differences = append(r.out.Differences, Difference{what, fmt.Sprintf("%+v", want), fmt.Sprintf("%+v", got)})
	}
}

func (r *replay) turn(t spec.Tick, f *Fake, c spec.TickContext) {
	_ = f.WriteMany(t.Run(f, c)...)
	if t.Emit != nil {
		for _, e := range t.Emit(f, c) {
			f.Publish(e)
		}
	}
}

// states compares what the two components hold, their notes apart.
func (r *replay) states(what string) {
	a, b := r.a.State(), r.b.State()
	notesA, notesB := takeNotes(a), takeNotes(b)
	r.same(what+": state", string(rawOf(a)), string(rawOf(b)))
	for k := range notesA {
		if v, ok := notesB[k]; !ok || !bytes.Equal(rawOf(notesA[k]), rawOf(v)) {
			r.out.Notes[k]++
		}
	}
	for k := range notesB {
		if _, ok := notesA[k]; !ok {
			r.out.Notes[k]++
		}
	}
}

func takeNotes(state map[string]any) map[string]any {
	status, _ := state["status"].(map[string]any)
	notes, _ := status["sim"].(map[string]any)
	delete(status, "sim")
	return maps.Clone(notes)
}

func (r *replay) answers(what, match string, a, b spec.HTTPResponse) {
	r.same(what+": status", max(a.Status, 200), max(b.Status, 200))
	r.same(what+": content type", a.ContentType, b.ContentType)
	va, vb := valuesOf(a.Body), valuesOf(b.Body)
	r.same(what, va, vb)
	if reflect.DeepEqual(va, vb) && !bytes.Equal(rawOf(a.Body), rawOf(b.Body)) {
		r.out.Layouts[match]++
	}
}

// reads asks every route that takes no body and every OID.
func (r *replay) reads(when string) {
	// The engine works out an uptime each time it is read; a Fake does not.
	for _, e := range r.a.Spec.Elapsed {
		for _, f := range []*Fake{r.a, r.b} {
			_ = f.Write(e.Path, e.At(spec.Int64(f, e.Since), f.Now()))
		}
	}
	for i, route := range r.a.Spec.HTTP {
		if method, path, _ := strings.Cut(route.Match, " "); method == "GET" && !spec.Templated(path) {
			r.answers(when+" "+route.Match, route.Match, route.Handle(r.a, spec.HTTPRequest{}), r.b.Spec.HTTP[i].Handle(r.b, spec.HTTPRequest{}))
		}
	}
	a, b := oidsOf(r.a), oidsOf(r.b)
	r.same(when+" how many OIDs", len(a), len(b))
	for i := range min(len(a), len(b)) {
		r.same(when+" OID "+a[i].OID, []any{a[i].OID, a[i].Kind, a[i].Path, a[i].Get()}, []any{b[i].OID, b[i].Kind, b[i].Path, b[i].Get()})
	}
}

func oidsOf(f *Fake) []surface.OID {
	if f.Spec.Surface == nil {
		return nil
	}
	return f.Spec.Surface(f).OIDs
}

func (r *replay) requests(when string, bodies []string) {
	for i, route := range r.a.Spec.HTTP {
		if strings.HasPrefix(route.Match, "GET ") {
			continue
		}
		for _, body := range bodies {
			r.request(when, i, body)
		}
	}
}

// request sends one body to the i-th route of both.
func (r *replay) request(when string, i int, body string) {
	route := r.a.Spec.HTTP[i]
	req := spec.HTTPRequest{Raw: []byte(body)}
	_ = json.Unmarshal([]byte(body), &req.Body)
	what := when + " " + route.Match + " " + body
	r.answers(what, route.Match, route.Handle(r.a, req), r.b.Spec.HTTP[i].Handle(r.b, req))
	r.states(what)
}

// moved asks everything again of a component whose every value is off its start
// and unlike the next one. In a normal run many values sit where they began, or
// match another, so a reset that misses one or a reply that reads the wrong one
// would not show.
func (r *replay) moved(bodies []string) {
	r.move()
	r.reads("with every value moved")
	for _, body := range bodies {
		for i, route := range r.a.Spec.HTTP {
			if !strings.HasPrefix(route.Match, "GET ") {
				r.move()
				r.request("with every value moved", i, body)
			}
		}
	}
}

func (r *replay) move() {
	n := 0
	var walk func(under string, m map[string]any)
	walk = func(under string, m map[string]any) {
		for _, k := range slices.Sorted(maps.Keys(m)) {
			n++
			var v any
			switch was := m[k].(type) {
			case map[string]any:
				walk(under+k+".", was)
				continue
			case bool:
				v = !was
			case string:
				v = fmt.Sprintf("moved %d", n)
			case int, int64, float64:
				v = 1000 + n
			default:
				continue
			}
			_, _ = r.a.Write(under+k, v), r.b.Write(under+k, v)
		}
	}
	start := NewFake(r.a.Spec, r.product).State()
	takeNotes(start)
	walk("", start)
}

func (r *replay) events() {
	r.out.Events = len(r.a.Events)
	r.same("how many events", len(r.a.Events), len(r.b.Events))
	for i := range min(len(r.a.Events), len(r.b.Events)) {
		a, b := r.a.Events[i], r.b.Events[i]
		r.same(fmt.Sprintf("event %d", i), a, b)
	}
}

// platform compares what a platform that manages the component can do to it.
func (r *replay) platform() {
	a, b := r.a.Spec.Managed, r.b.Spec.Managed
	r.same("whether a platform manages it", a != nil, b != nil)
	if a == nil || b == nil {
		return
	}
	r.same("whether it reads a volume, sets one, and reboots", []bool{a.Volume != nil, a.SetVolume != nil, a.Reboot != nil}, []bool{b.Volume != nil, b.SetVolume != nil, b.Reboot != nil})
	if a.SetVolume != nil && b.SetVolume != nil {
		_ = r.a.WriteMany(a.SetVolume(r.a, 0.414)...)
		_ = r.b.WriteMany(b.SetVolume(r.b, 0.414)...)
		r.states("after a platform sets the volume")
	}
	if a.Volume != nil && b.Volume != nil {
		va, _ := a.Volume(r.a)
		vb, _ := b.Volume(r.b)
		r.same("the volume a platform reads", va, vb)
	}
	if a.Reboot != nil && b.Reboot != nil {
		_ = r.a.WriteMany(a.Reboot(r.a)...)
		_ = r.b.WriteMany(b.Reboot(r.b)...)
		r.states("after a platform reboots it")
	}
}

// item is one thing the console lists.
type item struct {
	what  string
	value any
}

// listed is what the console lists of a spec: its interfaces, their routes, its
// products and each thing it does by itself. A component's own notes and the
// line end after an example request are left out.
func listed(s spec.Spec) []item {
	f, err := spec.NewFamily(s)
	if err != nil {
		return []item{{"whether the catalog takes it", err.Error()}}
	}
	var out []item
	for _, i := range f.Surfaces() {
		for _, route := range i.Routes {
			route.Example = strings.TrimSpace(route.Example)
			out = append(out, item{"route " + route.Match, valuesOf(route)})
		}
		i.Routes, i.Subjects = nil, nil
		out = append(out, item{"interface " + i.Name, valuesOf(i)})
	}
	for _, m := range s.Models {
		out = append(out, item{"product " + m.Product, valuesOf([]any{m.Product, m.Manufacturer, m.Model, m.ComponentType, m.Summary, m.BootDelay, m.State})})
	}
	for _, t := range s.Ticks {
		writes := map[string]bool{}
		for _, w := range t.Writes {
			if !strings.HasPrefix(w, "status.sim.") {
				writes[w] = true
			}
		}
		out = append(out, item{"tick " + t.Name, valuesOf([]any{t.Name, t.Interval, t.OnStart, writes})})
	}
	return append(out, item{"uptime", valuesOf(s.Elapsed)})
}

// rawOf is an answer's body as it is sent.
func rawOf(body any) []byte {
	switch x := body.(type) {
	case []byte:
		return x
	case string:
		return []byte(x)
	}
	b, err := json.Marshal(body)
	if err != nil {
		return []byte(err.Error())
	}
	return b
}

// valuesOf is what a value says once JSON has been read: no layout, no key
// order, one kind of number. A body that is not JSON is its text.
func valuesOf(v any) any {
	raw := rawOf(v)
	var out any
	if json.Unmarshal(raw, &out) != nil {
		return string(raw)
	}
	return out
}
