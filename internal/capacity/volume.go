package capacity

// Volume is what a deployment is asked to carry: the counts the forecast
// multiplies by unit costs. It is an input, read from the running install or
// typed into the what-if form; it carries no cost.
type Volume struct {
	// SystemsByType counts systems by system type key. A system is an
	// integrated whole of any kind (AV, security, fire); no type is special.
	SystemsByType map[string]int
	// Standards counts the standards (rule sets) bound to systems.
	Standards int
	// Drivers counts the distinct drivers in use.
	Drivers int
	// CalcRules is calc rules bound beyond the deployment's calc rules per
	// system: what a write that binds a standard to an existing system adds
	// to the calc tick. Zero for the install's own volumes.
	CalcRules int
	// LowerBound is set on a delta some of whose polls are counted at what
	// their spec declares, a table's rows unknown: the load is at least this.
	LowerBound bool
	// Polls is the measured sampling of each poll task.
	Polls []PollVolume
	// EventLinesPerSecond is the event lines the systems land a second on
	// the events lane, beside their samples: a standard's estimate brings
	// them (#3391). They land through ingest as the samples do.
	EventLinesPerSecond float64
	// Rates is how many rule evaluations a second each system brings, once
	// the pipeline has skipped the rules whose inputs did not change: this
	// install's, measured, when it has them. Left at zero (From empty), the
	// model reads the bench's rate per system from the cost table.
	Rates EvaluationRates
}

// EvaluationSource says where an evaluation rate came from.
type EvaluationSource string

const (
	// EvaluationsMeasured is this install's own rate, read from what its
	// evaluation pipeline ran.
	EvaluationsMeasured EvaluationSource = "measured"
	// EvaluationsBench is the evaluation bench's rate per system, from the
	// generated unit-cost table.
	EvaluationsBench EvaluationSource = "bench"
	// EvaluationsStandard is the rate estimated from each system's standard:
	// the rules its standard binds and how often its products' values change
	// (#3391), for the systems built to one, the rest at this install's rate
	// or the bench's.
	EvaluationsStandard EvaluationSource = "standard"
	// EvaluationsEverySample is the fallback with no rate at all: every
	// sample counted as one evaluation. The pipeline skips unchanged values,
	// so this is an upper bound, and far above what it runs.
	EvaluationsEverySample EvaluationSource = "every_sample"
)

// EvaluationRates is rule evaluations a second per system: all of them, and
// the calc rules' share of them, which the calc tick runs. The platform's own
// rules (a process's heap or goroutines growing, on the server's and the
// outposts' platform components) are held apart: they do not grow with the
// fleet, so they are a fixed load a second, the same at any count of systems.
type EvaluationRates struct {
	PerSystem     float64
	CalcPerSystem float64
	// PlatformPerSecond is the platform's own evaluations a second, its calc
	// rules' among them; PlatformCalcPerSecond is those calc rules' share.
	PlatformPerSecond     float64
	PlatformCalcPerSecond float64
	From                  EvaluationSource
	// ByKind is PerSystem by the rule kind that runs it: each kind runs in
	// its own part of the pipeline at its own cost. All zero when the rate's
	// source does not say; the pipeline is then priced at the plain mean of
	// the kinds and its formula is not complete (see PipelineFormula).
	ByKind KindRates
	// TransitionsByKind is each event kind's evaluations a second per
	// system that open or clear a mark; TransitionsFrom says where they
	// came from (the bench's own fleet, or TransitionsBenchShare), empty
	// when not known.
	TransitionsByKind KindRates
	TransitionsFrom   string
}

// TransitionsBench marks transitions counted on the bench's own fleet.
const TransitionsBench = "bench"

// Known reports whether the rates came from a measurement.
func (r EvaluationRates) Known() bool {
	return r.From == EvaluationsMeasured || r.From == EvaluationsBench || r.From == EvaluationsStandard
}

// PollState says whether a poll task's samples per poll is known.
type PollState string

const (
	// PollObserved means SamplesPerPoll is the task's last observed value.
	PollObserved PollState = "observed"
	// PollNeverPolled means the task has not run yet. SamplesPerPoll is 0 and
	// carries no information; the forecast must say so rather than treat the
	// task as free.
	PollNeverPolled PollState = "never_polled"
)

// PollVolume is one poll task's yield.
type PollVolume struct {
	Driver string
	Task   string
	// SamplesPerPoll is how many samples one run of the task returned, from
	// its most recent run. Meaningful only when State is PollObserved.
	SamplesPerPoll float64
	// PollsPerSecond is how often the task runs across the deployment
	// (instances divided by cadence).
	PollsPerSecond float64
	State          PollState
	// Transport is the transport the task runs on (http, snmp, tcp, ...). It
	// picks the task's measured CPU and memory; empty means the task's
	// transport is not known, and it is priced at the mean of the measured
	// ones.
	Transport string
	// EverySeconds is the task's own cadence. Empty (0) reads as
	// ProductionPollSeconds. The tasks held are PollsPerSecond times it.
	EverySeconds float64
	// Collector is the machine that runs the task: CollectorOutpost (also
	// the empty value) or CollectorServer. Its CPU and memory land on that
	// role.
	Collector string
}

// The machines that collect a poll task.
const (
	CollectorOutpost = "outpost"
	CollectorServer  = "server"
	// CollectorNone marks a task no machine collects (no outpost holds it
	// and server collection is off): it costs nothing.
	CollectorNone = "none"
)

// SamplesPerSecond returns the sample arrival this task contributes, and false
// when it was never polled and so contributes an unknown amount.
func (p PollVolume) SamplesPerSecond() (float64, bool) {
	if p.State != PollObserved {
		return 0, false
	}
	return p.SamplesPerPoll * p.PollsPerSecond, true
}
