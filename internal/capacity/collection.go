package capacity

import (
	"math"
	"strings"
	"time"
)

// Collection pricing: each poll task is priced by what its own transport
// measured, and its cost lands on the machine that collects it. The cost table
// names a poll's CPU "poll/<transport>/<cadence>" and a driver task's memory
// "driver_task/<transport>/<cadence>" (the lab's driver sweeps measure them).

// PollKindPrefix is the prefix of a poll's CPU row in the sizing table.
const PollKindPrefix = "poll/"

// collected is the collection cost one machine carries.
type collected struct {
	// cores is the CPU the polls take, in cores before rounding up.
	cores float64
	// ramBytes is the memory the driver tasks hold.
	ramBytes int64
	// noCPU and noRAM name the transports with no measured row, once each.
	noCPU, noRAM []string
}

// collection is the cost of every poll task by the machine that runs it.
type collection struct {
	outpost, server collected
	// anyCPU and anyRAM say the table has any poll or driver task row.
	anyCPU, anyRAM bool
}

func (c *collection) on(collector string) *collected {
	if collector == CollectorServer {
		return &c.server
	}
	return &c.outpost
}

// collectionOf prices polls from costs. A task with a transport takes that
// transport's row at its cadence, or, with no row at the cadence, the mean of
// the transport's rows (the CPU a run takes does not depend on the interval).
// A transport with no row at all is named and priced at nothing: another
// transport's figure would read as measured. A task with no transport takes
// the mean of every measured row. The tasks held are the polls a second times
// the task's own cadence.
func collectionOf(polls []PollVolume, costs SizingCosts) collection {
	var c collection
	cpu := rows(costs.UnitCosts, func(k string) bool { return k == "poll" || strings.HasPrefix(k, PollKindPrefix) })
	var tasks []EntityCost
	for _, e := range costs.Entities {
		if strings.HasPrefix(e.Entity, DriverTaskEntity) && e.State == Calibrated {
			tasks = append(tasks, e)
		}
	}
	c.anyCPU, c.anyRAM = len(cpu) > 0, len(tasks) > 0
	for _, p := range polls {
		pps := nonNegative(p.PollsPerSecond)
		if pps == 0 {
			continue
		}
		every := p.EverySeconds
		if !positive(every) {
			every = ProductionPollSeconds
		}
		if p.Collector == CollectorNone {
			continue
		}
		m := c.on(p.Collector)
		if c.anyCPU {
			if ms, ok := pollMillicores(cpu, p.Transport, every); ok {
				m.cores += pps * ms / 1000
			} else {
				m.noCPU = addOnce(m.noCPU, p.Transport)
			}
		}
		if c.anyRAM {
			if b, ok := taskBytes(tasks, p.Transport, every); ok {
				m.ramBytes += int64(math.Ceil(math.Round(pps*every*1e6) / 1e6 * b))
			} else {
				m.noRAM = addOnce(m.noRAM, p.Transport)
			}
		}
	}
	return c
}

func addOnce(l []string, s string) []string {
	for _, x := range l {
		if x == s {
			return l
		}
	}
	return append(l, s)
}

// cadenceName is how the cost table spells a cadence: 30s, 1m0s, 5m0s.
func cadenceName(seconds float64) string {
	return time.Duration(math.Round(seconds * float64(time.Second))).String()
}

// pollMillicores is the CPU of one run of a poll of transport at every
// seconds. ok is false when the transport has no measured row.
func pollMillicores(cpu []OperationCost, transport string, every float64) (float64, bool) {
	if transport == "" {
		return mean(cpu, func(o OperationCost) float64 { return o.Millicores }), len(cpu) > 0
	}
	var own []OperationCost
	for _, o := range cpu {
		t, cadence, _ := strings.Cut(strings.TrimPrefix(o.Kind, PollKindPrefix), "/")
		if t != transport {
			continue
		}
		if cadence == cadenceName(every) {
			return o.Millicores, true
		}
		own = append(own, o)
	}
	return mean(own, func(o OperationCost) float64 { return o.Millicores }), len(own) > 0
}

// taskBytes is the memory one driver task of transport at every seconds
// holds, by the same rule as pollMillicores.
func taskBytes(tasks []EntityCost, transport string, every float64) (float64, bool) {
	sum, n := 0.0, 0
	for _, e := range tasks {
		t, cadence, _ := strings.Cut(strings.TrimPrefix(e.Entity, DriverTaskEntity), "/")
		if transport != "" && t != transport {
			continue
		}
		if transport != "" && cadence == cadenceName(every) {
			return e.RAMBytes, true
		}
		sum += e.RAMBytes
		n++
	}
	if n == 0 {
		return 0, false
	}
	return sum / float64(n), true
}
