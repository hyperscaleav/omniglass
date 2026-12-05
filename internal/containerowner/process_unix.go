//go:build unix

package containerowner

import (
	"errors"
	"os"
	"syscall"
)

// processAlive reports whether pid names a running process. Signal 0 checks
// existence without delivering anything; EPERM means it exists under another
// user, which still counts as alive.
func processAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// pidNamespace identifies this process's pid namespace on Linux (the target
// of /proc/self/ns/pid, e.g. "pid:[4026531836]"). Elsewhere there is no such
// link and the hostname alone is the key.
func pidNamespace() string {
	ns, err := os.Readlink("/proc/self/ns/pid")
	if err != nil {
		return "0"
	}
	return ns
}
