//go:build unix

package evalbench

import (
	"syscall"
	"time"
)

// processCPU is this process's user and system CPU time so far, and whether
// it was read.
func processCPU() (time.Duration, bool) {
	var ru syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &ru); err != nil {
		return 0, false
	}
	return time.Duration(ru.Utime.Nano() + ru.Stime.Nano()), true
}
