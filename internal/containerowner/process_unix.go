//go:build unix

package containerowner

import (
	"errors"
	"os"
	"strings"
	"syscall"
)

// processAlive reports whether pid names a running process. Signal 0 checks
// existence without delivering anything; EPERM means it exists under another
// user, which still counts as alive.
func processAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// pidNamespace identifies this process's pid namespace on this boot of this
// kernel: the boot id (random per boot, so distinct across machines) and the
// namespace link (e.g. "pid:[4026531836]", the same initial value on every
// Linux host, which is why it cannot stand alone). It is empty wherever
// either is unreadable (a restricted /proc, or a unix without /proc such as
// macOS), and an empty key sweeps nothing.
func pidNamespace() string {
	boot, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return ""
	}
	id := strings.TrimSpace(string(boot))
	ns, err := os.Readlink("/proc/self/ns/pid")
	if err != nil || id == "" {
		return ""
	}
	return id + "/" + ns
}
