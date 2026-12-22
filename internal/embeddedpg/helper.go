package embeddedpg

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
)

// helperArg is the first argument of the helper process. It is not a command
// of the CLI: no person runs it.
const helperArg = "__embedded-postgres"

// How long the helper gives Postgres to stop cleanly, then to stop at once,
// before it kills it.
const (
	fastStopTime      = 45 * time.Second
	immediateStopTime = 10 * time.Second
)

// RunHelper turns this process into the embedded Postgres's helper when that
// is what it was started as, and then never returns. The program's main calls
// it first. The helper is the parent of Postgres and holds the read end of a
// pipe whose other end only the server has. However the server ends, a SIGKILL
// included, that pipe closes, and the helper stops Postgres. Postgres itself
// has no way to notice, which is how a server that starts it directly leaves
// one behind.
func RunHelper() {
	if len(os.Args) < 5 || os.Args[1] != helperArg {
		return
	}
	// Caught and dropped, not ignored: a child would inherit an ignored signal.
	signal.Notify(make(chan os.Signal, 1), syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	if err := superviseEngine(os.Args[2], os.Args[3], os.Args[4:]); err != nil {
		fmt.Fprintln(os.Stderr, "omniglass embedded postgres:", err)
		os.Exit(1)
	}
	os.Exit(0)
}

func superviseEngine(bin, dataDir string, args []string) error {
	cmd := exec.Command(filepath.Join(bin, "postgres"+exeSuffix), append([]string{"-D", dataDir}, args...)...)
	cmd.Env = os.Environ()
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	if lock := handedOver(); lock != nil {
		handOver(cmd, lock)
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	ended := make(chan error, 1)
	go func() { ended <- cmd.Wait() }()
	serverGone := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, os.Stdin)
		close(serverGone)
	}()

	select {
	case err := <-ended:
		return fmt.Errorf("postgres ended on its own: %v", err)
	case <-serverGone:
	}
	for _, stop := range []struct {
		fast bool
		wait time.Duration
	}{{true, fastStopTime}, {false, immediateStopTime}} {
		stopEngine(cmd, bin, dataDir, stop.fast)
		select {
		case <-ended:
			return nil
		case <-time.After(stop.wait):
		}
	}
	_ = cmd.Process.Kill()
	<-ended
	return nil
}

var exeSuffix = func() string {
	if runtime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}()

// childEnv is the environment Postgres and its tools get: what an operating
// system needs a process to have, and none of the server's own settings, so no
// secret of Omniglass's sits in another program's environment. LC_ALL keeps
// Postgres's messages and sorting the same on every machine.
func childEnv() []string {
	keep := map[string]bool{
		"PATH": true, "HOME": true, "USER": true, "LOGNAME": true, "TMPDIR": true,
		"TEMP": true, "TMP": true, "SYSTEMROOT": true, "SYSTEMDRIVE": true, "WINDIR": true,
		"COMSPEC": true, "PATHEXT": true, "USERPROFILE": true, "USERNAME": true,
		"APPDATA": true, "LOCALAPPDATA": true, "PROGRAMDATA": true,
	}
	env := []string{"LC_ALL=C"}
	for _, kv := range os.Environ() {
		if key, _, _ := strings.Cut(kv, "="); keep[strings.ToUpper(key)] {
			env = append(env, kv)
		}
	}
	return env
}
