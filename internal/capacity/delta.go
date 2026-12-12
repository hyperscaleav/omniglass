package capacity

// The volume deltas of the writes that add load (#3281, S7). Each is the
// Volume the write adds, which Admit sums onto the install's current one.

// SystemDelta is one more system of a type. The calc tick prices it through
// the deployment's calc rules per system; a system's components and their
// polls are separate writes, each admitted when it is made.
func SystemDelta(systemType string) Volume { return SystemsDelta(systemType) }

// SystemsDelta is one more system of each type named (a type repeated counts
// once more each time), what a batch of creates adds.
func SystemsDelta(systemTypes ...string) Volume {
	v := Volume{SystemsByType: map[string]int{}}
	for _, t := range systemTypes {
		v.SystemsByType[t]++
	}
	return v
}

// TaskCadence is one poll task of a driver: how many samples a poll of it
// emits and how often it runs.
type TaskCadence struct {
	Task         string
	Samples      float64
	EverySeconds float64
	// LowerBound marks a task whose Samples is only what its spec declares,
	// a table poll's rows not known: the real figure is at least this.
	LowerBound bool
	// Transport and Collector are the driver's: they price the task.
	Transport string
	Collector string
}

// DriverDelta is the load of attaching a driver to one component: each of the
// driver's poll tasks runs once per cadence on the one instance, yielding as
// many samples a poll as the task declares emits. A task with no cadence adds
// nothing.
func DriverDelta(driver string, tasks []TaskCadence) Volume {
	v := Volume{Drivers: 1}
	for _, t := range tasks {
		v.LowerBound = v.LowerBound || (t.LowerBound && t.Samples > 0 && positive(t.EverySeconds))
		if t.Samples <= 0 || !positive(t.EverySeconds) {
			continue
		}
		v.Polls = append(v.Polls, PollVolume{Driver: driver, Task: t.Task, SamplesPerPoll: t.Samples,
			PollsPerSecond: PollsAtCadence(1, t.EverySeconds), State: PollObserved,
			Transport: t.Transport, EverySeconds: t.EverySeconds, Collector: t.Collector})
	}
	return v
}

// BindDelta is the load of binding calc rules to an existing system, as a
// standard's rules reach it: each runs on the calc tick beside the rules the
// deployment already counts per system. A count of zero or less adds nothing.
func BindDelta(rules int) Volume {
	return Volume{CalcRules: max(rules, 0)}
}

// ScaleDelta is a delta repeated for n instances: each poll runs n times as
// often, so a driver attached to a product that n components share loads n
// times one component's polls. n of zero or less adds nothing.
func ScaleDelta(d Volume, n int) Volume {
	out := Volume{LowerBound: d.LowerBound && n > 0}
	if n <= 0 {
		return out
	}
	out.Drivers = d.Drivers
	for _, p := range d.Polls {
		p.PollsPerSecond *= float64(n)
		out.Polls = append(out.Polls, p)
	}
	return out
}
