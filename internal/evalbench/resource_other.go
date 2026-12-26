//go:build !unix

package evalbench

import "time"

// processCPU reads nothing on a system without getrusage, and says so: the run
// then reports no resources rather than a zero that looks measured.
func processCPU() (time.Duration, bool) { return 0, false }
