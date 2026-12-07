package capacity

// The volume deltas of the writes that add load (#3281, S7). Each is the
// Volume the write adds, which Admit sums onto the install's current one.

// SystemDelta is one more system of a type. The calc tick prices it through
// the deployment's calc rules per system; a system's components and their
// polls are separate writes, each admitted when it is made.
func SystemDelta(systemType string) Volume {
	return Volume{SystemsByType: map[string]int{systemType: 1}}
}

// TaskCadence is one poll task of a driver: how many samples a poll of it
// emits and how often it runs.
type TaskCadence struct {
	Task         string
	Samples      int
	EverySeconds float64
}

// DriverDelta is the load of attaching a driver to one component: each of the
// driver's poll tasks runs once per cadence on the one instance, yielding as
// many samples a poll as the task declares emits. A task with no cadence adds
// nothing.
func DriverDelta(driver string, tasks []TaskCadence) Volume {
	v := Volume{Drivers: 1}
	for _, t := range tasks {
		if t.Samples <= 0 || !positive(t.EverySeconds) {
			continue
		}
		v.Polls = append(v.Polls, PollVolume{Driver: driver, Task: t.Task, SamplesPerPoll: float64(t.Samples),
			PollsPerSecond: PollsAtCadence(1, t.EverySeconds), State: PollObserved})
	}
	return v
}

// BindDelta is the load of binding calc rules to an existing system, as a
// standard's rules reach it: each runs on the calc tick beside the rules the
// deployment already counts per system. A count of zero or less adds nothing.
func BindDelta(rules int) Volume {
	return Volume{CalcRules: max(rules, 0)}
}
