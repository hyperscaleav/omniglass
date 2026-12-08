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
	// Load, when set, is the work the systems make each second, estimated
	// from their standards (EstimateStandard, SystemsOf) (#3391): the model
	// then prices the evaluation and database queues by the unit cost of each
	// kind of work, not by the samples alone.
	Load *SystemLoad
	// SampleShare is, beside a Load, the share (0 to 1) of the polls' samples
	// still priced per sample: the systems the Load does not cover. The rest
	// of the polls are the Load's own datapoints. Zero prices the Load alone.
	SampleShare float64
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
}

// SamplesPerSecond returns the sample arrival this task contributes, and false
// when it was never polled and so contributes an unknown amount.
func (p PollVolume) SamplesPerSecond() (float64, bool) {
	if p.State != PollObserved {
		return 0, false
	}
	return p.SamplesPerPoll * p.PollsPerSecond, true
}
