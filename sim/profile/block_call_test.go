package profile

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/sim/calendar"
	"github.com/hyperscaleav/omniglass/sim/spec"
	"github.com/hyperscaleav/omniglass/sim/spec/spectest"
)

const callStep = `      steps:
        - use: call
          with: { active: status.on, id: status.id, participants: status.n, sharing: status.share%s }
      events:
        - { name: started, on: [start, turn], data: { id: { from: status.id } } }
        - { name: ended, on: [end, turn], data: { id: { from: block.last_id }, peers: { from: block.last_participants } } }
`

func callBench(t *testing.T, more string) *turns { return benchOf(t, fmt.Sprintf(callStep, more)) }

// act runs what a route may ask of the block.
func (b *turns) act(name string) {
	b.t.Helper()
	p, ok := use(&report{}, shapeOf(map[string]any{"status": map[string]any{"n": 0, "on": false, "share": false, "id": ""}}, ""), callOf(b.t))
	if !ok || p.actions[name] == nil {
		b.t.Fatalf("the call block cannot %s", name)
	}
	_ = b.WriteMany(p.actions[name](b)...)
}

// callOf is the block as the bench uses it.
func callOf(t *testing.T) step {
	t.Helper()
	r := &report{file: "step.yaml"}
	var steps []step
	fillText(r, fmt.Sprintf("[{ use: call, with: { active: status.on, id: status.id, participants: status.n, sharing: status.share%s } }]", ""), &steps)
	if err := r.err(); err != nil {
		t.Fatal(err)
	}
	return steps[0]
}

// meetingAt is a room in a meeting that began then.
func meetingAt(t *testing.T, at time.Time) (calendar.RoomState, time.Time) {
	t.Helper()
	cal := calendar.New(24, func(calendar.Room) (calendar.Knobs, bool) {
		return calendar.Knobs{BookingRate: 1, SlotMix: map[int]float64{30: 1}, Attendance: calendar.Range{Min: 4, Max: 4}, Hours: calendar.Hours{Start: 8, End: 18}}, true
	})
	for ; ; at = at.Add(time.Minute) {
		if s := cal.StateAt(calendar.Room{Site: "a", Building: "b", Room: "c"}, at); s.CallActive {
			return s, at
		}
	}
}

func TestACallIsTheMeetingTheRoomHolds(t *testing.T) {
	b := callBench(t, "")
	room, at := meetingAt(t, b.Clock)
	b.Clock = at
	said := b.turn(room)
	b.want("status.on", true)
	if id := spec.String(b, "status.id"); id == "" || len(said) != 1 || said[0] != `started {"id":"`+id+`"}` {
		t.Fatalf("a meeting began: call %q, said %q", id, said)
	}
	id, peers := spec.String(b, "status.id"), spec.Int(b, "status.n")
	said = b.turn(calendar.RoomState{HasCalendar: true})
	b.want("status.on", false)
	if want := fmt.Sprintf(`ended {"id":"%s","peers":%d}`, id, peers); len(said) != 1 || said[0] != want {
		t.Errorf("the meeting ended: said %q, want %q", said, want)
	}
	if said = b.turn(calendar.RoomState{HasCalendar: true}); len(said) != 0 {
		t.Errorf("a turn later: said %q again", said)
	}
}

func TestACallThatIsHungUpIsNotRejoinedAndADroppedOneIs(t *testing.T) {
	for action, rejoins := range map[string]bool{"hang_up": false, "drop": true} {
		b := callBench(t, "")
		room, at := meetingAt(t, b.Clock)
		b.Clock = at
		b.turn(room)
		b.act(action)
		b.want("status.on", false)
		b.want("status.n", 0)
		b.turn(room)
		if got := b.Read("status.on"); got != rejoins {
			t.Errorf("after %s the call is %v, want %v", action, got, rejoins)
		}
	}
}

// A dialed call runs until it is hung up, or with dial_ends for its length.
func TestADialedCallEndsByItselfOnlyWhenToldTo(t *testing.T) {
	for more, ends := range map[string]bool{"": false, ", dial_ends: true, own_schedule: true": true} {
		b := callBench(t, more)
		b.act("dial")
		_ = b.Write("status.id", "c1")
		_ = b.Write("status.n", 2)
		over := false
		for range 60 {
			b.turn(spectest.IdleRoom())
			over = over || spec.String(b, "status.id") != "c1" || !spec.Bool(b, "status.on")
		}
		if over != ends {
			t.Errorf("with %q a dialed call ended: %v, want %v", more, over, ends)
		}
	}
}

func TestACallKeepsItsOwnScheduleOnlyWhenToldTo(t *testing.T) {
	for more, calls := range map[string]bool{"": false, ", own_schedule: true": true} {
		b := callBench(t, more)
		had := false
		for range 24 * 60 {
			b.Clock = b.Clock.Add(time.Minute)
			b.turn(spectest.IdleRoom())
			had = had || spec.Bool(b, "status.on")
		}
		if had != calls {
			t.Errorf("with %q a day with no calendar held a call: %v, want %v", more, had, calls)
		}
	}
}

// What a block remembers is its own: it is under status.sim, no interface lists
// it, and a profile that reads it is refused.
func TestABlocksNotesAreItsOwn(t *testing.T) {
	b := callBench(t, "")
	mine := 0
	for _, w := range b.Spec.Ticks[0].Writes {
		if strings.HasPrefix(w, blockRoot+".") {
			mine++
		}
	}
	if mine != 19 {
		t.Errorf("the tick lists %d of its notes, want the 19 it writes", mine)
	}
	for _, read := range []string{"status.sim.hungup", "status.sim", "status.sim.nothing"} {
		change := strings.Replace(fmt.Sprintf(callStep, ""), "from: status.id", "from: "+read, 1)
		if _, err := Load("bench.yaml", []byte(bench+change)); err == nil || !strings.HasSuffix(err.Error(), read+" is where a block keeps its own notes: a profile cannot use it") {
			t.Errorf("a profile that reads %s: %v", read, err)
		}
	}
	if _, err := Load("bench.yaml", []byte(bench+strings.Replace(fmt.Sprintf(callStep, ""), "- { name: started, on", "- { name: started, when: status.sim.hungup, on", 1))); err == nil {
		t.Error("an expression that reads a block's notes loaded")
	}
	refusedBlock(t, strings.Replace(fmt.Sprintf(callStep, ""), "      events:", "        - use: call\n          with: { active: status.on, id: status.id, participants: status.n, sharing: status.share }\n      events:", 1),
		"a second call block would share the first one's notes (booked)")
}
