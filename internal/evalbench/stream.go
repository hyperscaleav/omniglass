package evalbench

import (
	"math"
	"math/rand/v2"
)

// The sample stream (pure): the fleet's units sampled at the production
// cadence, each unit on a phase of its own within the cadence so the load
// is spread over it, and a seeded script that faults a unit (and recovers
// it FaultHold seconds later) or moves a calc unit's value. A unit changes
// only on its own phase seconds, so a change lands with the sample that
// carries it and a fault is held, as the samples read it, exactly
// FaultHold; after any change a unit holds for FaultHold before the next,
// so a recovery is held as long as a fault. FaultHold is derived from the
// driven rules (faultHold) so every fault and recovery outlasts its rule's
// sustain and the evaluators' ticks, whatever the clock. Every unit draws
// from the generator once per second whether or not it moves, so the same
// seed and fleet give the same stream whatever the run's pace.

// StreamConfig is the stream's shape, in simulated seconds.
type StreamConfig struct {
	Seed uint64 `json:"seed"`
	// Cadence is how often each series is sampled (the production 30 s).
	Cadence int `json:"cadence_s"`
	// ChangeEvery is a unit's mean seconds between scripted changes, before
	// the hold after each.
	ChangeEvery int `json:"change_every_s"`
	// FaultHold is how long a faulted unit stays faulted, and how long any
	// unit holds after a change: a multiple of Cadence.
	FaultHold int `json:"fault_hold_s"`
	// Burst is the share of units moved together at second BurstAt, each
	// that is free to move (not faulted, not holding after a change),
	// whatever its phase (#3391). Zero is no burst.
	Burst   float64 `json:"burst_share,omitempty"`
	BurstAt int     `json:"burst_at_s,omitempty"`
}

// Sample is one series sampled at one second: its level, and whether that
// level differs from the one the series last carried.
type Sample struct {
	Series  int
	Unit    int
	Level   int
	Changed bool
}

// Stream is the stream over one fleet.
type Stream struct {
	cfg   StreamConfig
	units []Unit
	rng   *rand.Rand
	level []int
	until []int // a faulted unit's recovery second, -1 for none
	next  []int // the first second a unit may change again
	last  []int // each series' last emitted level, -1 for none
}

// NewStream starts the stream over units (whose Series index nSeries
// series) at every unit's level 0.
func NewStream(cfg StreamConfig, units []Unit, nSeries int) *Stream {
	s := &Stream{cfg: cfg, units: units, rng: rand.New(rand.NewPCG(cfg.Seed, cfg.Seed^0x9e3779b97f4a7c15)),
		level: make([]int, len(units)), until: make([]int, len(units)), next: make([]int, len(units)), last: make([]int, nSeries)}
	for i := range s.until {
		s.until[i] = -1
	}
	for i := range s.last {
		s.last[i] = -1
	}
	return s
}

// Prime is every series at its unit's level, once: what the fleet reports
// before the measured run.
func (s *Stream) Prime() []Sample {
	var out []Sample
	for ui, u := range s.units {
		out = s.emit(out, ui, u)
	}
	return out
}

// Step moves the script to second sec and returns the samples due then, in
// unit order, a unit's series together.
func (s *Stream) Step(sec int) []Sample {
	cadence := max(1, s.cfg.Cadence)
	burst := s.cfg.Burst > 0 && sec == s.cfg.BurstAt
	moved := make([]bool, len(s.units))
	for ui, u := range s.units {
		if u.Levels < 2 {
			continue
		}
		// One draw per second, used only on the unit's phase second: a draw
		// there moves it once in ChangeEvery seconds on average.
		draw := s.rng.IntN(max(1, s.cfg.ChangeEvery/cadence))
		// A burst unit moves now, off its phase, as a change would, when it
		// is free to (not faulted, not holding); the draw is spent all the
		// same. One that is not free goes on as any other second.
		if burst && inBurst(ui, s.cfg.Burst) && (s.level[ui] == 0 || u.Kind == unitSystemCalc) && sec >= s.next[ui] {
			s.move(ui, u, sec)
			moved[ui] = true
			continue
		}
		if ui%cadence != sec%cadence {
			continue
		}
		switch {
		case u.Kind != unitSystemCalc && s.level[ui] == 1:
			if sec >= s.until[ui] {
				s.level[ui], s.until[ui], s.next[ui] = 0, -1, sec+s.cfg.FaultHold
			}
		case sec < s.next[ui] || draw != 0:
		default:
			s.move(ui, u, sec)
		}
	}
	var out []Sample
	for ui, u := range s.units {
		if ui%cadence == sec%cadence || moved[ui] {
			out = s.emit(out, ui, u)
		}
	}
	return out
}

// move is one scripted change of unit ui at sec: a calc unit to its next
// level, held FaultHold; any other unit faulted until FaultHold from now.
func (s *Stream) move(ui int, u Unit, sec int) {
	if u.Kind == unitSystemCalc {
		s.level[ui], s.next[ui] = (s.level[ui]+1)%u.Levels, sec+s.cfg.FaultHold
		return
	}
	s.level[ui], s.until[ui] = 1, sec+s.cfg.FaultHold
}

// inBurst is whether unit ui is one of the share of units a burst moves:
// spread evenly over the units, round(share x units) of them in all.
func inBurst(ui int, share float64) bool {
	return math.Floor(float64(ui+1)*share+0.5) > math.Floor(float64(ui)*share+0.5)
}

// EventLines is how many event lines device d lands at second sec, at
// perMinute a minute: exactly perMinute in any 60 seconds, spread over the
// minute and offset by the device so the fleet's lines do not land together.
func EventLines(d, sec, perMinute int) int {
	if perMinute <= 0 {
		return 0
	}
	at := func(t int) int { return t * perMinute / 60 }
	return at(sec+d+1) - at(sec+d)
}

// faultHold is the hold the driven rules need: the longest sustain among
// them, three ticks of each evaluator (the calc tick and the sweep), and a
// margin of two sweeps, rounded up to the cadence, so every fault fires and
// every recovery clears before the unit moves again, on the wall clock.
func faultHold(longestSustain float64, calcEvery, sweepEvery, cadence int) int {
	raw := int(longestSustain+0.999) + 3*calcEvery + 3*sweepEvery + 2*max(calcEvery, sweepEvery)
	cadence = max(1, cadence)
	return (raw + cadence - 1) / cadence * cadence
}

// Level is a unit's level now.
func (s *Stream) Level(unit int) int { return s.level[unit] }

func (s *Stream) emit(out []Sample, ui int, u Unit) []Sample {
	for _, si := range u.Series {
		lvl := s.level[ui]
		out = append(out, Sample{Series: si, Unit: ui, Level: lvl, Changed: s.last[si] != lvl})
		s.last[si] = lvl
	}
	return out
}
