//go:build unix

package embeddedpg

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// tryLock takes the lock file at path, or returns nil when another process
// holds it. The kernel drops the lock when its last holder dies, however it
// dies, so there is no stale lock to judge.
func tryLock(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	for {
		err = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if !errors.Is(err, unix.EINTR) {
			break
		}
	}
	if err != nil {
		_ = f.Close()
		if errors.Is(err, unix.EWOULDBLOCK) {
			return nil, nil
		}
		return nil, &os.PathError{Op: "lock", Path: path, Err: err}
	}
	return f, nil
}

// handOver gives cmd the held lock f, so the lock lasts as long as cmd or
// anything cmd hands it to in turn.
func handOver(cmd *exec.Cmd, f *os.File) { cmd.ExtraFiles = []*os.File{f} }

// handedOver is the lock this process was started with (handOver).
func handedOver() *os.File { return os.NewFile(3, "postgres.lock") }

// detach puts cmd in a process group of its own, so a Ctrl-C in the terminal
// reaches the server alone and Postgres is stopped after it, not beside it.
func detach(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }

// takeEngineLock proves no earlier Postgres is running on this folder, by
// taking the lock every Postgres of this install holds. A Postgres left behind
// (its server and its helper both killed) is stopped first. Holding the lock,
// a pid file in the data folder can only be a leftover, whatever process its
// number belongs to now.
func takeEngineLock(ctx context.Context, p paths, _ string) (*os.File, error) {
	grace := time.Now().Add(orphanGrace)
	for {
		f, err := tryLock(p.engineLock())
		if f != nil || err != nil {
			return f, err
		}
		// The dead server's helper is most likely stopping it already.
		if time.Now().After(grace) {
			if pid := readPidFile(p.pidFile()).pid; pid > 0 && runsOn(ctx, pid, p.data()) {
				_ = syscall.Kill(pid, syscall.SIGINT)
			}
			grace = time.Now().Add(orphanGrace)
		}
		if err := pause(ctx, 100*time.Millisecond); err != nil {
			return nil, err
		}
	}
}

// runsOn reports whether pid is a Postgres on this data folder, from its
// command line, so a signal never reaches a process that only took the number.
func runsOn(ctx context.Context, pid int, dataDir string) bool {
	args, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline")
	if err != nil {
		if args, err = exec.CommandContext(ctx, "ps", "-ww", "-o", "args=", "-p", strconv.Itoa(pid)).Output(); err != nil {
			return false
		}
	}
	return strings.Contains(string(args), dataDir)
}

// stopEngine asks the helper's own Postgres to stop: fast ends its sessions
// and writes everything out; otherwise it stops at once and the next start
// recovers from the log.
func stopEngine(cmd *exec.Cmd, _, _ string, fast bool) {
	sig := syscall.SIGQUIT
	if fast {
		sig = syscall.SIGINT
	}
	_ = cmd.Process.Signal(sig)
}

// privileged reports a user Postgres refuses to run as, and the way out.
func privileged() error {
	if os.Geteuid() != 0 {
		return nil
	}
	return errors.New("no database is set, so omniglass would start its own Postgres, and Postgres refuses to run as root. " +
		"Run omniglass as a normal user, or set OMNIGLASS_DSN to a PostgreSQL database you run")
}
