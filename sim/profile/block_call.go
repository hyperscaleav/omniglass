package profile

import (
	"slices"

	"github.com/hyperscaleav/omniglass/sim/behave"
	"github.com/hyperscaleav/omniglass/sim/spec"
	"github.com/hyperscaleav/omniglass/sim/surface"
)

// callBlock is a conferencing component's call (behave.FollowsCall): it follows
// the meetings of its room's calendar, one call for each meeting someone came
// to, with people joining and leaving inside it and content shared now and
// then. With own_schedule it keeps a day of its own in a room with no calendar.
// A dialed call runs until it is hung up, or with dial_ends for its length, and
// a hang-up leaves the meeting it ended.
var callBlock = block{
	takes: []setting{
		{name: "active", is: pathOfFlag}, {name: "id", is: pathOfText}, {name: "participants", is: pathOfNumber}, {name: "sharing", is: pathOfFlag},
		{name: "own_schedule", is: aFlag, optional: true}, {name: "dial_ends", is: aFlag, optional: true},
	},
	make: func(s settings) part {
		c := call{active: s.text("active"), id: s.text("id"), peers: s.text("participants"), sharing: s.text("sharing"),
			own: s.flag("own_schedule"), rules: behave.DefaultCall}
		c.rules.DialEnds = s.flag("dial_ends")
		if c.own {
			c.rules.Standalone = &behave.DefaultStandalone
		}
		return part{
			// dial_length is read and never written.
			writes: slices.Concat(notes("participants_prev", "id_prev", "cal", "skip", "hungup", "want", "want_n", "event", "dial_ticks", "dialed"),
				[]string{c.active, note("call_seq"), c.id, c.peers, c.sharing},
				notes("share_prev", "start_at", "plan", "slot", "boundary", "booked", "end_at", "plan_at")),
			keeps: map[string]any{
				"event": "", "cal": false, "share_prev": false, "want": "", "want_n": 0, "skip": 0, "hungup": false,
				"plan": false, "slot": 30, "boundary": 0, "booked": false, "start_at": 0, "end_at": 0, "plan_at": 0,
				"call_seq": 0, "dialed": false, "dial_ticks": 0, "dial_length": 30, "id_prev": "", "participants_prev": 0,
			},
			run: c.run,
			happens: []string{string(behave.EventStart), string(behave.EventEnd), string(behave.EventTurn), string(behave.EventJoin),
				string(behave.EventLeave)},
			happened: func(d spec.Component) string { return spec.String(d, note("event")) },
			offers: map[string]func(spec.Component) any{
				"last_id":           func(d spec.Component) any { return spec.String(d, note("id_prev")) },
				"last_participants": func(d spec.Component) any { return spec.Int64(d, note("participants_prev")) },
			},
			actions: map[string]func(spec.Component) []surface.Change{
				// dial places a call over whatever the room's calendar holds. The
				// route sets who is in it.
				"dial": func(spec.Component) []surface.Change {
					return changes(c.active, true, note("dialed"), true, note("dial_ticks"), 0)
				},
				// hang_up ends the call now, and the next turn marks the meeting it
				// ended as one not to rejoin.
				"hang_up": func(spec.Component) []surface.Change {
					return changes(c.active, false, c.peers, 0, note("dialed"), false, note("dial_ticks"), 0, note("hungup"), true,
						note("start_at"), 0, note("end_at"), 0, note("plan_at"), 0)
				},
				// drop ends the call as a restart does: the component joins its
				// meeting again.
				"drop": func(spec.Component) []surface.Change {
					return changes(c.active, false, c.peers, 0, note("dialed"), false)
				},
			},
		}
	},
}

type call struct {
	active, id, peers, sharing string
	own                        bool
	rules                      behave.CallParams
}

// held is the call as the component's state holds it.
func (c call) held(d spec.Component) behave.CallState {
	return behave.CallState{
		Active: spec.Bool(d, c.active), ID: spec.String(d, c.id), Participants: spec.Int(d, c.peers),
		Event: behave.CallEvent(spec.String(d, note("event"))), IDPrev: spec.String(d, note("id_prev")), ParticipantsPrev: spec.Int(d, note("participants_prev")),
		Cal: spec.Bool(d, note("cal")), Skip: spec.Int64(d, note("skip")), Want: spec.String(d, note("want")), WantN: spec.Int(d, note("want_n")),
		Hungup: spec.Bool(d, note("hungup")), Dialed: spec.Bool(d, note("dialed")),
		DialTicks: spec.Int(d, note("dial_ticks")), DialLength: spec.Int(d, note("dial_length")), CallSeq: spec.Int(d, note("call_seq")),
		Plan: spec.Bool(d, note("plan")), Slot: spec.Int(d, note("slot")), Boundary: spec.Int64(d, note("boundary")), Booked: spec.Bool(d, note("booked")),
		StartAt: spec.Int64(d, note("start_at")), EndAt: spec.Int64(d, note("end_at")), PlanAt: spec.Int64(d, note("plan_at")),
	}
}

func (c call) run(d spec.Component, tc spec.TickContext) []surface.Change {
	n := behave.FollowsCall(c.held(d), tc.Room, tc.Now, c.rules, tc.Rand)
	share := behave.ContentSharing(behave.ShareState{Sharing: spec.Bool(d, c.sharing), Prev: spec.Bool(d, note("share_prev"))}, tc.Room,
		behave.CallSignals{Active: n.Active, Dialed: n.Dialed, Ended: n.Event == behave.EventEnd}, behave.DefaultShare, tc.Rand)
	if c.own {
		n = behave.PlanOwnSchedule(n, tc.Now, behave.DefaultStandalone, tc.Rand)
	}
	return changes(
		note("participants_prev"), int64(n.ParticipantsPrev), note("id_prev"), n.IDPrev, note("cal"), n.Cal, note("skip"), n.Skip,
		note("hungup"), n.Hungup, note("want"), n.Want, note("want_n"), int64(n.WantN), note("event"), string(n.Event),
		note("dial_ticks"), int64(n.DialTicks), note("dialed"), n.Dialed, c.active, n.Active, note("call_seq"), int64(n.CallSeq),
		c.id, n.ID, c.peers, int64(n.Participants), c.sharing, share.Sharing, note("share_prev"), share.Prev,
		note("start_at"), n.StartAt, note("plan"), n.Plan, note("slot"), int64(n.Slot), note("boundary"), n.Boundary,
		note("booked"), n.Booked, note("end_at"), n.EndAt, note("plan_at"), n.PlanAt,
	)
}
