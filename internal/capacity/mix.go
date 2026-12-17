package capacity

// AtFleetMix fills what a what-if leaves empty from the live fleet, so a
// form that says "Same as now" means it: the volumes the request names, with
// the fleet's load per system for the rest.
//
//   - Polls left empty are the fleet's polls, each run as often per system as
//     now: scaled by the systems asked for over the systems there are. A task
//     never polled stays named and adds nothing.
//   - Standards and drivers left at 0 are the fleet's.
//   - Evaluation rates left empty are the fleet's, per system, so the
//     systems asked for evaluate as often each as the fleet's do now.
//
// With no systems in the fleet there is no mix to scale, and with none asked
// for the fleet's own count is used. Pure: neither input is changed.
func AtFleetMix(live, req Volume) Volume {
	out := AddVolumes(Volume{}, req)
	if out.Standards <= 0 {
		out.Standards = live.Standards
	}
	if out.Drivers <= 0 {
		out.Drivers = live.Drivers
	}
	have, want := systemCount(live), systemCount(req)
	if out.Rates.From == "" {
		out.Rates = live.Rates
		// The fleet's rate per system, taken for another size of fleet, is
		// a projection: say so rather than call it measured.
		if out.Rates.From == EvaluationsMeasured && want > 0 && want != have {
			out.Rates.From = EvaluationsProjected
		}
	}
	if len(req.Polls) > 0 {
		return out
	}
	if have == 0 {
		return out
	}
	if want == 0 {
		want = have
	}
	ratio := float64(want) / float64(have)
	for _, p := range live.Polls {
		p.PollsPerSecond = nonNegative(p.PollsPerSecond) * ratio
		out.Polls = append(out.Polls, p)
	}
	return out
}

func systemCount(v Volume) int {
	n := 0
	for _, c := range v.SystemsByType {
		if c > 0 {
			n += c
		}
	}
	return n
}
