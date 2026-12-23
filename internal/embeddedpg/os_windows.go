package embeddedpg

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

// tryLock takes the lock file at path, or returns nil when another process
// holds it. Windows drops the lock when its holder dies, however it dies.
func tryLock(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	err = windows.LockFileEx(windows.Handle(f.Fd()),
		windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, new(windows.Overlapped))
	if err != nil {
		_ = f.Close()
		if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
			return nil, nil
		}
		return nil, &os.PathError{Op: "lock", Path: path, Err: err}
	}
	return f, nil
}

// handOver does nothing: Windows has no way to pass a held lock to a child, so
// takeEngineLock asks Postgres's own pg_ctl instead.
func handOver(*exec.Cmd, *os.File) {}

func handedOver() *os.File { return nil }

// detach keeps a Ctrl-C in the console away from Postgres: the server gets it,
// and stops Postgres after itself.
func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP}
}

// takeEngineLock proves no earlier Postgres is running on this folder. On
// Windows pg_ctl can tell: it looks for a signal pipe only a Postgres opens,
// so a pid that now belongs to something else does not fool it. One left
// behind is stopped first.
func takeEngineLock(ctx context.Context, p paths, bin string) (*os.File, error) {
	pgCtl := filepath.Join(bin, "pg_ctl.exe")
	grace := time.Now().Add(orphanGrace)
	for {
		if exec.CommandContext(ctx, pgCtl, "status", "-D", p.data()).Run() != nil {
			return nil, nil
		}
		if time.Now().After(grace) {
			_ = exec.CommandContext(ctx, pgCtl, "stop", "-D", p.data(), "-m", "fast", "-W").Run()
			grace = time.Now().Add(orphanGrace)
		}
		if err := pause(ctx, 100*time.Millisecond); err != nil {
			return nil, err
		}
	}
}

// stopEngine asks the helper's own Postgres to stop, through pg_ctl because
// Windows has no signals to send it.
func stopEngine(_ *exec.Cmd, bin, dataDir string, fast bool) {
	mode := "immediate"
	if fast {
		mode = "fast"
	}
	_ = exec.Command(filepath.Join(bin, "pg_ctl.exe"), "stop", "-D", dataDir, "-m", mode, "-W").Run()
}

// privileged reports a user Postgres refuses to run as, and the way out.
func privileged() error {
	if !windows.GetCurrentProcessToken().IsElevated() {
		return nil
	}
	return errors.New("no database is set, so omniglass would start its own Postgres, and Postgres refuses to run as an administrator. " +
		"Run omniglass from a normal prompt (not \"Run as administrator\"), or set OMNIGLASS_DSN to a PostgreSQL database you run")
}
