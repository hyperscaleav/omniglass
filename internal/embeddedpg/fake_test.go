//go:build unix

package embeddedpg

import (
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// The tests run this binary as the helper, and, through links named for them,
// as stand-ins for initdb and postgres. The stand-ins are real processes: they
// take the real locks, write the real files and get the real signals, so what
// the lifecycle tests prove about processes is not faked, only the database is.
func TestMain(m *testing.M) {
	RunHelper()
	switch filepath.Base(os.Args[0]) {
	case "initdb":
		fakeInitdb(os.Args[1:])
		return
	case "postgres":
		fakePostgres(os.Args[1:])
		return
	}
	os.Exit(m.Run())
}

// flagValue finds "-D x" or "-c name=x".
func flagValue(args []string, flag, prefix string) string {
	for i, a := range args[:len(args)-1] {
		if a == flag && strings.HasPrefix(args[i+1], prefix) {
			return strings.TrimPrefix(args[i+1], prefix)
		}
	}
	return ""
}

func fakeInitdb(args []string) {
	dir := flagValue(args, "-D", "")
	_ = os.MkdirAll(dir, 0o700)
	if err := os.WriteFile(filepath.Join(dir, "PG_VERSION"), []byte(Major(PostgresVersion)+"\n"), 0o600); err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
}

// fakePostgres behaves as postmaster does where the lifecycle can see it: it
// refuses to start over a pid file whose process is alive, binds its port,
// writes the pid file, and removes it on a clean stop. A file named "stubborn"
// in the data folder makes it shrug off a fast stop.
func fakePostgres(args []string) {
	if args[0] == "--version" {
		fmt.Println("postgres (fake)")
		return
	}
	data, port := flagValue(args, "-D", ""), flagValue(args, "-c", "port=")
	pidFile := filepath.Join(data, "postmaster.pid")
	if s := readPidFile(pidFile); s.pid > 0 && syscall.Kill(s.pid, 0) == nil {
		fmt.Printf("lock file %q already exists\n", pidFile)
		os.Exit(1)
	}
	if _, err := os.Stat(filepath.Join(data, "broken")); err == nil {
		fmt.Println("FATAL: the fake is broken")
		os.Exit(1)
	}
	sigs := make(chan os.Signal, 4)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGQUIT, syscall.SIGTERM)
	ln, err := net.Listen("tcp", "127.0.0.1:"+port)
	if err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
	defer ln.Close()
	_ = os.WriteFile(filepath.Join(data, "env"), []byte(strings.Join(os.Environ(), "\n")), 0o600)
	if err := writeFakePid(pidFile, os.Getpid(), port); err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
	for s := range sigs {
		if _, err := os.Stat(filepath.Join(data, "stubborn")); err == nil && s == syscall.SIGINT {
			continue
		}
		break
	}
	_ = os.Remove(pidFile)
}

func writeFakePid(path string, pid int, port string) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, fmt.Appendf(nil, "%d\n%s\n0\n%s\n\n127.0.0.1\n0 0\nready   \n", pid, filepath.Dir(path), port), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// fakeOptions opens an install under a fresh folder with the fake programs.
func fakeOptions(t *testing.T) Options {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("the embedded database refuses to run as root")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	for _, name := range []string{"initdb", "postgres"} {
		if err := os.Symlink(self, filepath.Join(bin, name)); err != nil {
			t.Fatal(err)
		}
	}
	return Options{
		Dir: t.TempDir(), Holder: serverHolder, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		bin: func(string) (string, error) { return bin, nil },
	}
}
