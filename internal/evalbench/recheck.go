package evalbench

import (
	"fmt"
	"strings"
)

// Recheck (#3454): a report's capacity steps held again by the verdict as it
// stands, from what each step recorded (its backlogs, its lateness, its tick's
// busy share, its stream and burst), with no rerun. Each result's steps are
// read in order, each against the busiest step held before it under the same
// rule, and the result's largest held step and bottleneck follow. A step that
// recorded no lateness (a run from before the backlogs were read) keeps the
// verdict it had.

// RecheckRow is one step as Recheck read it: where it is, what it recorded,
// and its verdict before and after.
type RecheckRow struct {
	Scenario, Standard, Candidate string
	Replicas, Systems             int
	Dial                          string
	Value                         float64
	TickBusy, HeldBusy            float64
	// Worst is the kind whose p99 lateness is furthest past its limit, and
	// WorstRatio how far (p99 over limit).
	Worst      string
	WorstRatio float64
	Grew       bool
	Unresolved int
	Recorded   bool
	WasHeld    bool
	Held       bool
	Verdict    string
	// Late and KeptUp are the step's marks on the curve (markStep).
	Late, KeptUp bool
}

// Recheck holds every capacity step of r again (factsOf, stepVerdict), sets
// each result's largest held step and bottleneck again (finishCapacity), and
// returns a row a step.
func Recheck(r *Report) []RecheckRow {
	var out []RecheckRow
	for ri := range r.Capacity {
		res := &r.Capacity[ri]
		for si := range res.Steps {
			st := &res.Steps[si]
			row := RecheckRow{Scenario: orCorporate(r.Settings.Scenario), Standard: r.Settings.Standard, Candidate: res.Candidate, Replicas: res.Replicas,
				Systems: st.Systems, Dial: res.Dial, Value: st.Value, WasHeld: st.Held, Recorded: len(st.Lateness) > 0 && st.Failed == ""}
			if row.Recorded {
				st.BusiestHeldTickShare = busiestHeld(res.Steps[:si])
				f := factsOf(*st)
				held, why := stepVerdict(f)
				st.Held, st.Verdict = held, "held"
				if !held {
					st.Verdict = why.reason
				}
				for qi := range st.Queues {
					st.Queues[qi].Met = queueHeld(st.Queues[qi].Queue, f)
				}
				markStep(st)
			}
			row.Held, row.Verdict, row.TickBusy, row.HeldBusy = st.Held, st.Verdict, st.TickBusyShare, st.BusiestHeldTickShare
			row.Late, row.KeptUp = st.Late, st.KeptUp
			for _, b := range st.Backlogs {
				row.Grew = row.Grew || b.Grew
			}
			for _, l := range st.Lateness {
				row.Unresolved += l.Unresolved
				if l.LimitMs > 0 && l.Lateness.P99Ms/l.LimitMs > row.WorstRatio {
					row.Worst, row.WorstRatio = string(l.Kind), round2(l.Lateness.P99Ms/l.LimitMs)
				}
			}
			out = append(out, row)
		}
		res.LargestHeld, res.HeldValue, res.Next, res.FallsLateAt, res.CannotKeepUpAt = 0, nil, nil, 0, 0
		finishCapacity(res)
	}
	return out
}

func orCorporate(s string) string {
	if s == "" {
		return Scenario
	}
	return s
}

// RecheckTable is rows as a plain-text table, one step a line.
func RecheckTable(rows []RecheckRow) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%-22s %-10s %-7s %8s %6s %6s %-16s %6s %5s %5s %-5s %-5s %-5s %-5s  %s\n",
		"standard", "candidate", "replica", "systems", "busy", "held<", "worst late", "x lim", "grew", "unres", "late", "keeps", "was", "now", "verdict")
	for _, r := range rows {
		std := r.Standard
		if std == "" {
			std = r.Scenario
		}
		if r.Dial != "" {
			std += fmt.Sprintf(" %s=%v", r.Dial, r.Value)
		}
		was, now := yesNo(r.WasHeld), yesNo(r.Held)
		if !r.Recorded {
			now = "kept"
		}
		fmt.Fprintf(&b, "%-22s %-10s %-7d %8d %6.3f %6.3f %-16s %6.2f %5v %5d %-5v %-5v %-5s %-5s  %s\n",
			std, r.Candidate, r.Replicas, r.Systems, r.TickBusy, r.HeldBusy, r.Worst, r.WorstRatio, r.Grew, r.Unresolved, r.Late, r.KeptUp, was, now, r.Verdict)
	}
	return b.String()
}

func yesNo(v bool) string {
	if v {
		return "held"
	}
	return "fail"
}
