package behave

// PortErrorParams are how a switch port's error counter rises.
type PortErrorParams struct {
	// Chance is the odds a tick sees any frame in error; Burst is the most it
	// counts in one tick.
	Chance float64
	Burst  int64
}

// DefaultPortErrors is a clean copper port: a bad tick one in ten, a few frames.
var DefaultPortErrors = PortErrorParams{Chance: 0.1, Burst: 3}

// PortErrors is a port's error counter after a tick: a counter only rises, and
// only while the link is up (a port with no link receives nothing). A tick that
// draws a fault adds between one and Burst frames.
func PortErrors(prev int64, linkUp bool, p PortErrorParams, rng Source) int64 {
	if !linkUp || !rng.Chance(p.Chance) {
		return prev
	}
	return prev + rng.IntN(1, p.Burst)
}
