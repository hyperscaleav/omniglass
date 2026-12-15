package evalbench

import (
	"os"
	"strconv"
	"strings"
)

// The host's isolation (#3454): how much of the machine the bench ran on was
// the bench's own. A step records the CPU the host's hypervisor took from it
// (the steal share) and the 1-minute load average at the start and the end of
// the measured window, read from /proc on Linux. Where /proc cannot be read
// the fields are left out.

// hostCPU is the host's CPU jiffies: the total over every state but guest
// (already in user) and the part the hypervisor stole.
type hostCPU struct{ steal, total uint64 }

// parseCPUStat reads the aggregate "cpu" line of /proc/stat.
func parseCPUStat(content string) (hostCPU, bool) {
	for _, line := range strings.Split(content, "\n") {
		f := strings.Fields(line)
		if len(f) < 9 || f[0] != "cpu" {
			continue
		}
		var c hostCPU
		for i, s := range f[1:9] {
			v, err := strconv.ParseUint(s, 10, 64)
			if err != nil {
				return hostCPU{}, false
			}
			c.total += v
			if i == 7 {
				c.steal = v
			}
		}
		return c, true
	}
	return hostCPU{}, false
}

// parseLoad1 reads the 1-minute load average from /proc/loadavg.
func parseLoad1(content string) (float64, bool) {
	f := strings.Fields(content)
	if len(f) < 1 {
		return 0, false
	}
	v, err := strconv.ParseFloat(f[0], 64)
	return v, err == nil
}

// hostSample is one reading of the host.
type hostSample struct {
	cpu    hostCPU
	load1  float64
	cpuOK  bool
	loadOK bool
}

// readHost reads the host now; each part is marked read or not.
func readHost() hostSample {
	var s hostSample
	if b, err := os.ReadFile("/proc/stat"); err == nil {
		s.cpu, s.cpuOK = parseCPUStat(string(b))
	}
	if b, err := os.ReadFile("/proc/loadavg"); err == nil {
		s.load1, s.loadOK = parseLoad1(string(b))
	}
	return s
}

// HostIsolation is the host's figures over a step's measured window; a field
// is nil when it could not be read.
type HostIsolation struct {
	// StealShare is the CPU the hypervisor stole over the window: steal
	// jiffies over total jiffies, 0 to 1.
	StealShare *float64 `json:"host_steal_share,omitempty"`
	// Load1Start and Load1End are the 1-minute load average at the start and
	// the end of the window.
	Load1Start *float64 `json:"host_load1_start,omitempty"`
	Load1End   *float64 `json:"host_load1_end,omitempty"`
}

// isolationOf is the host's isolation between two readings.
func isolationOf(a, b hostSample) HostIsolation {
	var h HostIsolation
	if a.cpuOK && b.cpuOK && b.cpu.total > a.cpu.total && b.cpu.steal >= a.cpu.steal {
		v := round4(float64(b.cpu.steal-a.cpu.steal) / float64(b.cpu.total-a.cpu.total))
		h.StealShare = &v
	}
	if a.loadOK {
		v := a.load1
		h.Load1Start = &v
	}
	if b.loadOK {
		v := b.load1
		h.Load1End = &v
	}
	return h
}
