package capacity

import "math"

// CostHost is one machine class the cost table was measured on, and whether
// it is the class of the host the model runs on.
type CostHost struct {
	Class          HostClass
	SameAsThisHost bool
}

// CostHosts lists each class a calibrated cost row was measured on, once, in
// the table's order, and says whether it is this host's class: the same cores
// and the same memory to the nearest GiB (the kernel keeps some back). A cost
// per operation (CPU time, statements, WAL bytes for one evaluation) hardly
// moves with the core count, so the model reads a row measured on another
// class rather than refusing it, and this list is how it says so. A host
// whose cores are not known matches no class. Pure.
func CostHosts(costs SizingCosts, this HostClass) []CostHost {
	var out []CostHost
	seen := map[string]bool{}
	add := func(h HostClass, state CostState) {
		if state != Calibrated || seen[h.Name] {
			return
		}
		seen[h.Name] = true
		out = append(out, CostHost{Class: h, SameAsThisHost: sameClass(h, this)})
	}
	for _, o := range costs.Operations {
		add(o.Host, o.State)
	}
	for _, e := range costs.Entities {
		add(e.Host, e.State)
	}
	for _, r := range costs.Retention {
		add(r.Host, r.State)
	}
	return out
}

func sameClass(a, b HostClass) bool {
	if a.Cores <= 0 || b.Cores <= 0 || a.Cores != b.Cores {
		return false
	}
	gib := func(n int64) float64 { return math.Round(float64(n) / (1 << 30)) }
	return gib(a.RAMBytes) == gib(b.RAMBytes)
}
