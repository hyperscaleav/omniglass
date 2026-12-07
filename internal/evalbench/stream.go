package evalbench

import "math/rand/v2"

// The sample stream (pure): the fleet's units sampled at the production
// cadence, each unit on a phase of its own within the cadence so the load
// is spread over it, and a seeded script that faults a unit (and recovers
// it FaultHold seconds later) or moves a calc unit's value. Every unit draws
// from the generator once per second whether or not it moves, so the same
// seed and fleet give the same stream whatever the run's pace.

// StreamConfig is the stream's shape, in simulated seconds.
type StreamConfig struct {
	Seed uint64 `json:"seed"`
	// Cadence is how often each series is sampled (the production 30 s).
	Cadence int `json:"cadence_s"`
	// ChangeEvery is a unit's mean seconds between scripted changes.
	ChangeEvery int `json:"change_every_s"`
	// FaultHold is how long a faulted unit stays faulted.
	FaultHold int `json:"fault_hold_s"`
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
	last  []int // each series' last emitted level, -1 for none
}

// NewStream starts the stream over units (whose Series index nSeries
// series) at every unit's level 0.
func NewStream(cfg StreamConfig, units []Unit, nSeries int) *Stream {
	s := &Stream{cfg: cfg, units: units, rng: rand.New(rand.NewPCG(cfg.Seed, cfg.Seed^0x9e3779b97f4a7c15)),
		level: make([]int, len(units)), until: make([]int, len(units)), last: make([]int, nSeries)}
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
	for ui, u := range s.units {
		if u.Levels < 2 {
			continue
		}
		draw := s.rng.IntN(max(1, s.cfg.ChangeEvery))
		switch {
		case u.Kind != unitSystemCalc && s.level[ui] == 1:
			if sec >= s.until[ui] {
				s.level[ui], s.until[ui] = 0, -1
			}
		case draw == 0 && u.Kind == unitSystemCalc:
			s.level[ui] = (s.level[ui] + 1) % u.Levels
		case draw == 0:
			s.level[ui], s.until[ui] = 1, sec+s.cfg.FaultHold
		}
	}
	var out []Sample
	cadence := max(1, s.cfg.Cadence)
	for ui, u := range s.units {
		if ui%cadence == sec%cadence {
			out = s.emit(out, ui, u)
		}
	}
	return out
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
