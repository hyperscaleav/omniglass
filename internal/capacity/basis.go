package capacity

// Basis is the load per system a what-if sizes at: this install's own, or
// the evaluation bench's corporate fleet's. A lab or an install with busy
// systems can run many times the bench's load per system, so a size names
// which it read.
type Basis string

const (
	// BasisInstall is this install's own load per system: its polls and its
	// measured evaluations, scaled to the systems asked for.
	BasisInstall Basis = "install"
	// BasisBench is the evaluation bench's corporate fleet's load per
	// system: its samples and evaluations a second over its systems.
	BasisBench Basis = "bench"
)

// The words the page shows for each basis.
const (
	BasisInstallLabel = "at this install's load per system"
	BasisBenchLabel   = "at the bench's corporate load per system"
)

// Label is the basis in plain words.
func (b Basis) Label() string {
	if b == BasisBench {
		return BasisBenchLabel
	}
	return BasisInstallLabel
}

// AtBenchRate fills what a what-if leaves empty from the bench's corporate
// fleet instead of this install: its evaluations a second per system, and,
// with no polls named, one poll per system every ProductionPollSeconds that
// lands the bench's samples a second per system. ok is false when the cost
// table has no measured rate for either, so the caller can say the basis is
// not there rather than size from nothing. Pure: req is not changed.
func AtBenchRate(req Volume, costs SizingCosts) (Volume, bool) {
	if costs.Rates.From != EvaluationsBench || !positive(costs.SamplesPerSystem) {
		return req, false
	}
	out := AddVolumes(Volume{}, req)
	out.Rates = costs.Rates
	if len(req.Polls) == 0 {
		if n := systemCount(req); n > 0 {
			out.Polls = []PollVolume{{Driver: "bench", Task: "corporate", State: PollObserved,
				SamplesPerPoll: costs.SamplesPerSystem * ProductionPollSeconds,
				PollsPerSecond: PollsAtCadence(n, ProductionPollSeconds)}}
		}
	}
	return out, true
}
