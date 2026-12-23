//go:build unix

package e2e

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/testcontainers/testcontainers-go"
	tcexec "github.com/testcontainers/testcontainers-go/exec"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/hyperscaleav/omniglass/internal/containerowner"
	"github.com/hyperscaleav/omniglass/internal/embeddedpg"
)

// The real binary with the real Postgres it brings, and no database set. The
// fakes in internal/embeddedpg prove the rules of the lifecycle; this proves
// them of a Postgres, on every way a server can end.
func TestEmbeddedPostgres(t *testing.T) {
	if testing.Short() {
		t.Skip("embedded Postgres e2e: skipped under -short (go build, a real Postgres)")
	}
	if !embeddedpg.Bundled() {
		t.Skip("this build carries no Postgres: run go generate ./internal/embeddedpg (make test does)")
	}
	bin := filepath.Join(t.TempDir(), "omniglass")
	build := exec.Command("go", "build", "-o", bin, "./cmd/omniglass")
	build.Dir = repoRoot(t)
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	t.Run("without a network", func(t *testing.T) { embeddedWithoutNetwork(t, bin) })
	if os.Geteuid() == 0 {
		t.Skip("Postgres refuses to run as root")
	}

	t.Run("a start, a stop, and the same data again", func(t *testing.T) {
		in := newInstall(t, bin)
		srv := startServer(t, bin, in.env...)
		if body := pollHealthz(t, srv.URL+"/api/v1/healthz"); !strings.Contains(string(body), `"db":"ok"`) {
			t.Fatalf("healthz = %s", body)
		}
		// A command beside the running server uses the server's Postgres.
		if out, code := in.run("bootstrap", "root"); code != 0 || !strings.Contains(out, "ogp_") {
			t.Fatalf("bootstrap beside the server: exit %d\n%s", code, out)
		}
		// The helper and Postgres at least, or finding none after the stop is no proof.
		if n := len(in.processes()); n < 2 {
			t.Fatalf("found %d processes of a running install", n)
		}
		in.stop(srv, syscall.SIGTERM)

		again := startServer(t, bin, in.env...)
		if out, code := in.run("bootstrap", "root"); code != 0 || !strings.Contains(out, "already exists") {
			t.Fatalf("the second start lost the owner: exit %d\n%s", code, out)
		}
		in.stop(again, syscall.SIGINT)

		// With no server, a command starts Postgres, does its work and stops it.
		if out, code := in.run("token", "root", "--description", "test"); code != 0 {
			t.Fatalf("token with no server: exit %d\n%s", code, out)
		}
		in.wantNoPostgres(0)
	})

	t.Run("a second server and migrate are refused", func(t *testing.T) {
		in := newInstall(t, bin)
		srv := startServer(t, bin, in.env...)
		if out := in.failToServe(); !strings.Contains(out, "already running") {
			t.Errorf("the second server said:\n%s", out)
		}
		if out, code := in.run("migrate"); code == 0 || !strings.Contains(out, "stop it first") {
			t.Errorf("migrate under a running server: exit %d\n%s", code, out)
		}
		if body := pollHealthz(t, srv.URL+"/api/v1/healthz"); !strings.Contains(string(body), `"db":"ok"`) {
			t.Errorf("the first server suffered: healthz = %s", body)
		}
		in.stop(srv, syscall.SIGTERM)
	})

	t.Run("a boot that fails after Postgres started", func(t *testing.T) {
		in := newInstall(t, bin)
		if out := in.failToServe("OMNIGLASS_TRUSTED_PROXIES=not an address"); !strings.Contains(out, "boot seed applied") {
			t.Fatalf("the boot failed before Postgres was in use, so this proves nothing:\n%s", out)
		}
		in.wantNoPostgres(0)
	})

	t.Run("a killed server", func(t *testing.T) {
		in := newInstall(t, bin)
		srv := startServer(t, bin, in.env...)
		in.kill(srv.cmd.Process.Pid)
		<-srv.proc.done
		in.wantNoPostgres(20 * time.Second)
		in.stop(startServer(t, bin, in.env...), syscall.SIGTERM)
	})

	t.Run("a killed server and helper, then a start", func(t *testing.T) {
		in := newInstall(t, bin)
		srv := startServer(t, bin, in.env...)
		if out, code := in.run("bootstrap", "root"); code != 0 {
			t.Fatalf("bootstrap: exit %d\n%s", code, out)
		}
		left := in.postmaster()
		in.kill(in.helper())
		in.kill(srv.cmd.Process.Pid)
		<-srv.proc.done
		if syscall.Kill(left, 0) != nil {
			t.Fatal("Postgres went with its helper, so this proves nothing")
		}
		again := startServer(t, bin, in.env...)
		if syscall.Kill(left, 0) == nil {
			t.Error("the Postgres left behind still runs beside the new one")
		}
		if out, _ := in.run("bootstrap", "root"); !strings.Contains(out, "already exists") {
			t.Errorf("the owner was lost:\n%s", out)
		}
		in.stop(again, syscall.SIGTERM)
	})

	t.Run("a pid file naming another process", func(t *testing.T) {
		in := newInstall(t, bin)
		in.stop(startServer(t, bin, in.env...), syscall.SIGTERM)
		// Postgres left to itself refuses this start: the pid is alive and ours.
		pidFile := filepath.Join(in.dir, "postgres", "data", "postmaster.pid")
		if err := os.WriteFile(pidFile, []byte(strconv.Itoa(os.Getpid())+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		in.stop(startServer(t, bin, in.env...), syscall.SIGTERM)
	})

	t.Run("Postgres dies under the server", func(t *testing.T) {
		in := newInstall(t, bin)
		srv := startServer(t, bin, in.env...)
		in.kill(in.postmaster())
		select {
		case <-srv.proc.done:
			if srv.proc.err == nil {
				t.Error("the server ended as if all was well")
			}
		case <-time.After(30 * time.Second):
			t.Fatal("the server went on with no database")
		}
		in.wantNoPostgres(0)
	})
}

// install is one embedded install and the ways a test drives it.
type install struct {
	t   *testing.T
	bin string
	dir string
	env []string
}

func newInstall(t *testing.T, bin string) install {
	dir := t.TempDir()
	in := install{t: t, bin: bin, dir: dir, env: []string{
		"OMNIGLASS_DSN=", "DATABASE_URL=", "OMNIGLASS_EMBEDDED_DATA_DIR=", "OMNIGLASS_EMBEDDED_PORT=0", "OMNIGLASS_DATA_DIR=" + dir,
	}}
	// Whatever a failed test leaves, this machine keeps none of it.
	t.Cleanup(func() {
		for _, pid := range in.processes() {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	})
	return in
}

func (in install) run(args ...string) (string, int) {
	return runCLI(in.t, in.dir, in.bin, append(os.Environ(), in.env...))(args...)
}

// failToServe runs a server that must not come up and returns what it said.
func (in install) failToServe(env ...string) string {
	in.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	out, err := serverCommand(ctx, in.t, in.bin, filepath.Join(in.t.TempDir(), "ready"), append(in.env, env...)...).CombinedOutput()
	if err == nil || ctx.Err() != nil {
		in.t.Fatalf("the server did not fail to start (%v):\n%s", err, out)
	}
	return string(out)
}

// stop ends the server with a signal and wants it gone with its Postgres: by
// the time the server's own process has ended, not a moment later.
func (in install) stop(srv runningServer, sig syscall.Signal) {
	in.t.Helper()
	if err := srv.cmd.Process.Signal(sig); err != nil {
		in.t.Fatal(err)
	}
	select {
	case <-srv.proc.done:
	case <-time.After(60 * time.Second):
		in.t.Fatalf("the server did not stop on %s", sig)
	}
	if srv.proc.err != nil {
		in.t.Errorf("the server ended on %s with %v", sig, srv.proc.err)
	}
	in.wantNoPostgres(0)
}

func (in install) kill(pid int) {
	in.t.Helper()
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		in.t.Fatal(err)
	}
}

// processes is every process running on the install: the helper, Postgres and
// its children all carry the data folder, or sit under one that does.
func (in install) processes() []int {
	out, _ := exec.Command("ps", "-eww", "-o", "pid=,ppid=,args=").Output()
	var pids []int
	mine := map[string]bool{}
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 3 || !(strings.Contains(line, filepath.Join(in.dir, "postgres")) || mine[f[1]]) {
			continue
		}
		mine[f[0]] = true
		pid, _ := strconv.Atoi(f[0])
		pids = append(pids, pid)
	}
	return pids
}

func (in install) wantNoPostgres(within time.Duration) {
	in.t.Helper()
	for deadline := time.Now().Add(within); ; time.Sleep(100 * time.Millisecond) {
		left := in.processes()
		if len(left) == 0 {
			return
		}
		if time.Now().After(deadline) {
			in.t.Fatalf("still running after %s: %v", within, left)
		}
	}
}

func (in install) postmaster() int {
	in.t.Helper()
	b, err := os.ReadFile(filepath.Join(in.dir, "postgres", "data", "postmaster.pid"))
	if err != nil {
		in.t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.SplitN(string(b), "\n", 2)[0])
	if err != nil {
		in.t.Fatal(err)
	}
	return pid
}

func (in install) helper() int {
	in.t.Helper()
	out, err := exec.Command("ps", "-o", "ppid=", "-p", strconv.Itoa(in.postmaster())).Output()
	if err != nil {
		in.t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		in.t.Fatal(err)
	}
	return pid
}

// embeddedWithoutNetwork is a first start on a plain Debian with no network at
// all, so nothing can have been fetched, and with none of this machine's
// libraries. As root in the same container the start is refused.
func embeddedWithoutNetwork(t *testing.T, bin string) {
	ctx := context.Background()
	containerowner.SweepLogged(ctx)
	c, err := testcontainers.Run(ctx, "debian:12-slim",
		containerowner.WithOwner(),
		testcontainers.WithFiles(testcontainers.ContainerFile{HostFilePath: bin, ContainerFilePath: "/omniglass", FileMode: 0o755}),
		testcontainers.WithEnv(map[string]string{"HOME": "/tmp/home"}),
		testcontainers.WithEntrypoint("/omniglass", "server"),
		testcontainers.WithConfigModifier(func(c *container.Config) { c.User = "nobody" }),
		testcontainers.WithHostConfigModifier(func(h *container.HostConfig) { h.NetworkMode = "none" }),
		testcontainers.WithWaitStrategyAndDeadline(2*time.Minute, wait.ForLog("http api listening")),
	)
	testcontainers.CleanupContainer(t, c)
	if err != nil {
		t.Fatalf("no first start without a network: %v\n%s", err, containerLogs(ctx, c))
	}
	run := func(user string, args ...string) (int, string) {
		t.Helper()
		code, r, err := c.Exec(ctx, append([]string{"/omniglass"}, args...), tcexec.WithUser(user), tcexec.Multiplexed())
		if err != nil {
			t.Fatal(err)
		}
		out, _ := io.ReadAll(r)
		return code, string(out)
	}
	if code, out := run("nobody", "bootstrap", "root"); code != 0 {
		t.Errorf("bootstrap: exit %d\n%s", code, out)
	}
	if code, out := run("root", "bootstrap", "root"); code == 0 || !strings.Contains(out, "as root") || !strings.Contains(out, "OMNIGLASS_DSN") {
		t.Errorf("as root: exit %d, want a refusal naming the way out\n%s", code, out)
	}
	if err := c.Stop(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if st, err := c.State(ctx); err != nil || st.ExitCode != 0 {
		t.Errorf("the server did not stop cleanly (%v):\n%s", err, containerLogs(ctx, c))
	}
}

func containerLogs(ctx context.Context, c testcontainers.Container) string {
	if c == nil {
		return ""
	}
	r, err := c.Logs(ctx)
	if err != nil {
		return err.Error()
	}
	defer r.Close()
	var b bytes.Buffer
	_, _ = b.ReadFrom(r)
	return b.String()
}
