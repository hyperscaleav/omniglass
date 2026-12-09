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
	// BurstUnits is how many faultable units the script faults at once, at
	// second BurstAt, whatever their phase (#3354): many faults, and so many
	// alarms and action rows, in one second. Zero scripts no burst. Their
	// samples land that second, and each recovers as any fault does.
	// BurstShare, when set, sizes the same burst as a share of the faultable
	// units instead (0 to 1), the load profile's burst dial (#3391).
	BurstUnits int     `json:"burst_units,omitempty"`
	BurstShare float64 `json:"burst_share,omitempty"`
	BurstAt    int     `json:"burst_at_s,omitempty"`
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
	// burst marks the units the burst faulted this step, so their samples are
	// emitted off their phase second.
	burst map[int]bool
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
	for ui, u := range s.units {
		if u.Levels < 2 {
			continue
		}
		// One draw per second, used only on the unit's phase second: a draw
		// there moves it once in ChangeEvery seconds on average.
		draw := s.rng.IntN(max(1, s.cfg.ChangeEvery/cadence))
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
	s.burst = s.burstAt(sec)
	var out []Sample
	for ui, u := range s.units {
		if ui%cadence == sec%cadence || s.burst[ui] {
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

// burstAt faults, at second sec == BurstAt, the first units that may fault
// (an event unit at level 0 past its hold), by index, so the same seed and
// fleet script the same burst: BurstUnits of them, or BurstShare of the
// faultable units. It returns them, nil at any other second.
func (s *Stream) burstAt(sec int) map[int]bool {
	n := s.cfg.burstUnits(s.units)
	if n < 1 || sec != s.cfg.BurstAt {
		return nil
	}
	hit := map[int]bool{}
	for ui, u := range s.units {
		if len(hit) >= n {
			break
		}
		if !faultable(u) || s.level[ui] != 0 || sec < s.next[ui] {
			continue
		}
		s.level[ui], s.until[ui], s.next[ui] = 1, sec+s.cfg.FaultHold, sec+s.cfg.FaultHold
		hit[ui] = true
	}
	return hit
}

// faultable is whether the script can fault unit u: an event unit of two
// levels or more.
func faultable(u Unit) bool { return u.Kind != unitSystemCalc && u.Levels >= 2 }

// bursts is whether the stream scripts a burst.
func (c StreamConfig) bursts() bool { return c.BurstUnits > 0 || c.BurstShare > 0 }

// burstUnits is how many units the burst faults: BurstUnits, or BurstShare
// of the faultable units among units, rounded.
func (c StreamConfig) burstUnits(units []Unit) int {
	if c.BurstShare <= 0 {
		return c.BurstUnits
	}
	n := 0
	for _, u := range units {
		if faultable(u) {
			n++
		}
	}
	return int(math.Round(c.BurstShare * float64(n)))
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
