package profile

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/sim/behave"
	"github.com/hyperscaleav/omniglass/sim/calendar"
	"github.com/hyperscaleav/omniglass/sim/spec"
	"github.com/hyperscaleav/omniglass/sim/spec/spectest"
)

// bench is a component whose one change, "it", has the steps and events a test
// writes. Its state has a path of each kind.
const bench = `name: bench
label: Bench
spec:
  version: 1
  manufacturer: Acme
  model: Bench
  component_type: bench
  models: [{ product: acme-bench, model: Bench }]
  state:
    status: { n: 0, m: 0, on: false, share: false, word: idle, id: "" }
  faces: [{ name: icmp, protocol: icmp, summary: Ping }]
  changes:
    - name: it
      every: 30s
`

// turns is a bench component and what it draws from.
type turns struct {
	t *testing.T
	*spectest.Fake
	rng behave.Source
}

func benchOf(t *testing.T, change string) *turns {
	t.Helper()
	s, err := Load("bench.yaml", []byte(bench+change))
	if err != nil {
		t.Fatalf("%v\n%s", err, change)
	}
	return &turns{t: t, Fake: spectest.NewFake(s, "acme-bench"), rng: behave.NewSource("bench")}
}

// turn runs the change once in a room, as the engine does, and gives the events
// it sent.
func (b *turns) turn(room calendar.RoomState) []string {
	b.t.Helper()
	tick, c := b.Spec.Ticks[0], spec.TickContext{Room: room, Now: b.Clock, Rand: b.rng}
	if err := b.WriteMany(tick.Run(b, c)...); err != nil {
		b.t.Fatal(err)
	}
	var out []string
	if tick.Emit != nil {
		for _, e := range tick.Emit(b, c) {
			out = append(out, e.Name+" "+e.Data)
		}
	}
	return out
}

func (b *turns) want(path string, want any) {
	b.t.Helper()
	if got := b.Read(path); !reflect.DeepEqual(got, want) {
		b.t.Errorf("%s = %v (%T), want %v (%T)", path, got, got, want, want)
	}
}

func jsonOf(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// refusedBlock checks the reason a block refuses its settings.
func refusedBlock(t *testing.T, change, want string) {
	t.Helper()
	if _, err := Load("bench.yaml", []byte(bench+change)); err == nil || !strings.HasSuffix(err.Error(), want) {
		t.Errorf("%s\ngot %v, want %s", change, err, want)
	}
}

var meeting = calendar.RoomState{HasCalendar: true, Scheduled: true, CallActive: true, Attendees: 4}

// fillText reads a piece of a profile on its own.
func fillText(r *report, text string, into any) {
	if n := parse(r, []byte(text)); n != nil {
		fill(r, n, reflect.ValueOf(into).Elem(), "a piece")
	}
}
