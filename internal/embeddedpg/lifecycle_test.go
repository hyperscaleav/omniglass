//go:build unix

package embeddedpg

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func open(t *testing.T, o Options) *DB {
	t.Helper()
	db, err := Open(context.Background(), o)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func enginePid(t *testing.T, o Options) int {
	t.Helper()
	pid := readPidFile(paths{o.Dir}.pidFile()).pid
	if pid == 0 {
		t.Fatal("no Postgres pid on file")
	}
	return pid
}

func alive(pid int) bool { return syscall.Kill(pid, 0) == nil }

func waitDead(t *testing.T, pid int, within time.Duration) {
	t.Helper()
	for deadline := time.Now().Add(within); alive(pid); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("process %d is still running after %s", pid, within)
		}
	}
}

// helperOf is the pid of the helper that started Postgres.
func helperOf(t *testing.T, pid int) int {
	t.Helper()
	out, err := exec.Command("ps", "-o", "ppid=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		t.Fatal(err)
	}
	ppid, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		t.Fatal(err)
	}
	return ppid
}

func TestStartMakesTheDatabaseOnceAndCloseStopsIt(t *testing.T) {
	t.Setenv("OMNIGLASS_ENCRYPTION_KEY", "not for another program")
	o := fakeOptions(t)
	created := 0
	o.Create = func(dsn string) error {
		created++
		if !strings.HasPrefix(dsn, "postgres://omniglass:") {
			t.Errorf("create got DSN %q", dsn)
		}
		return nil
	}
	db := open(t, o)
	pid := enginePid(t, o)
	env, err := os.ReadFile(filepath.Join(o.Dir, "data", "env"))
	if err != nil || strings.Contains(string(env), "OMNIGLASS_") {
		t.Errorf("Postgres was given the server's own settings (%v):\n%s", err, env)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if alive(pid) {
		t.Fatal("Close returned with Postgres still running")
	}

	again := open(t, o)
	if created != 1 {
		t.Errorf("the tables were made %d times, want once", created)
	}
	if pw := func(dsn string) string { return strings.SplitN(dsn, "@", 2)[0] }; pw(again.DSN) != pw(db.DSN) {
		t.Error("the second start has another password, so it is not the same install")
	}
}

func TestAFailedCreateStopsPostgresAndIsTriedAgain(t *testing.T) {
	o := fakeOptions(t)
	pid, boom := 0, errors.New("boom")
	o.Create = func(string) error { pid = enginePid(t, o); return boom }
	began := time.Now()
	if _, err := Open(context.Background(), o); !errors.Is(err, boom) || strings.Contains(err.Error(), "did not stop") {
		t.Fatalf("open = %v, want the create error alone", err)
	}
	if took := time.Since(began); took > 30*time.Second {
		t.Errorf("a failed start took %s to clean up after itself", took)
	}
	if alive(pid) {
		t.Fatal("a failed start left Postgres running")
	}
	ran := false
	o.Create = func(string) error { ran = true; return nil }
	open(t, o)
	if !ran {
		t.Error("the next start did not finish making the tables")
	}
}

func TestAPostgresThatWillNotStartSaysWhy(t *testing.T) {
	o := fakeOptions(t)
	if err := open(t, o).Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(o.Dir, "data", "broken"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(context.Background(), o); err == nil || !strings.Contains(err.Error(), "the fake is broken") {
		t.Fatalf("open = %v, want Postgres's own message", err)
	}
}

// Alpine and distroless: the program is there and its loader is not.
func TestASystemThatCannotRunPostgresIsToldWhatIsMissing(t *testing.T) {
	o := fakeOptions(t)
	bin, _ := o.bin("")
	if err := os.Remove(filepath.Join(bin, "postgres")); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(context.Background(), o); err == nil || !strings.Contains(err.Error(), "glibc") || !strings.Contains(err.Error(), "OMNIGLASS_DSN") {
		t.Fatalf("open = %v, want what is missing and the way out", err)
	}
}

func TestASecondServerIsRefused(t *testing.T) {
	o := fakeOptions(t)
	open(t, o)
	pid := enginePid(t, o)
	_, err := Open(context.Background(), o)
	var inUse *InUseError
	if !errors.As(err, &inUse) || inUse.Holder != serverHolder {
		t.Fatalf("second open = %v, want InUseError", err)
	}
	if !alive(pid) || enginePid(t, o) != pid {
		t.Error("the refused start disturbed the running Postgres")
	}
}

func TestACommandSharesARunningServersPostgres(t *testing.T) {
	o := fakeOptions(t)
	server := open(t, o)
	pid := enginePid(t, o)
	o.Holder, o.Shared = "token", true
	cmd := open(t, o)
	if cmd.DSN != server.DSN {
		t.Errorf("the command got %q, want the server's %q", cmd.DSN, server.DSN)
	}
	if err := cmd.Close(); err != nil {
		t.Fatal(err)
	}
	if !alive(pid) {
		t.Fatal("closing the command stopped the server's Postgres")
	}
}

func TestAStartWaitsForACommandToFinish(t *testing.T) {
	o := fakeOptions(t)
	first := o
	first.Holder = "migrate"
	cmd := open(t, first)
	pid := enginePid(t, o)
	go func() { time.Sleep(500 * time.Millisecond); _ = cmd.Close() }()
	open(t, o)
	if alive(pid) {
		t.Error("the server opened beside the command's Postgres")
	}
}

// The pid file of a killed Postgres names a process that is now something else.
func TestAStalePidOfAnotherProcessIsLeftAlone(t *testing.T) {
	o := fakeOptions(t)
	if err := open(t, o).Close(); err != nil {
		t.Fatal(err)
	}
	bystander := exec.Command("sleep", "60")
	if err := bystander.Start(); err != nil {
		t.Fatal(err)
	}
	died := make(chan struct{})
	go func() { _ = bystander.Wait(); close(died) }()
	t.Cleanup(func() { _ = bystander.Process.Kill(); <-died })
	if err := writeFakePid(paths{o.Dir}.pidFile(), bystander.Process.Pid, "1"); err != nil {
		t.Fatal(err)
	}

	open(t, o)
	if pid := enginePid(t, o); pid == bystander.Process.Pid {
		t.Error("the stale pid file is still there")
	}
	select {
	case <-died:
		t.Error("the start killed a process that is not Postgres")
	default:
	}
}

// Server and helper both killed: nothing is left to stop Postgres but the next
// start.
func TestAPostgresLeftBehindIsStoppedByTheNextStart(t *testing.T) {
	o := fakeOptions(t)
	db := open(t, o)
	pid := enginePid(t, o)
	if err := syscall.Kill(helperOf(t, pid), syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	<-db.Ended()
	if !alive(pid) {
		t.Fatal("Postgres went with its helper, so this proves nothing")
	}
	_ = db.lock.Close() // what the kernel does when the server is killed

	open(t, o)
	waitDead(t, pid, time.Second)
}

// The helper alone killed: the server hears of it and its Close still leaves
// nothing behind.
func TestCloseStopsPostgresWithoutItsHelper(t *testing.T) {
	o := fakeOptions(t)
	db := open(t, o)
	pid := enginePid(t, o)
	if err := syscall.Kill(helperOf(t, pid), syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	<-db.Ended()
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	waitDead(t, pid, time.Second)
}

func TestTheHelperOutlastsTheSignalsAServerGets(t *testing.T) {
	o := fakeOptions(t)
	db := open(t, o)
	pid := enginePid(t, o)
	for _, s := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP} {
		if err := syscall.Kill(helperOf(t, pid), s); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case <-db.Ended():
		t.Fatal("a signal ended the helper")
	case <-time.After(300 * time.Millisecond):
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestDataFromAnotherMajorIsRefusedUntouched(t *testing.T) {
	o := fakeOptions(t)
	if err := open(t, o).Close(); err != nil {
		t.Fatal(err)
	}
	version := filepath.Join(o.Dir, "data", "PG_VERSION")
	if err := os.WriteFile(version, []byte("17\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Open(context.Background(), o)
	if err == nil || !strings.Contains(err.Error(), "Postgres 17") || !strings.Contains(err.Error(), "issues/3946") {
		t.Fatalf("open = %v, want a refusal naming both majors and the way across", err)
	}
	if b, _ := os.ReadFile(version); string(b) != "17\n" {
		t.Errorf("the data was touched: PG_VERSION is %q", b)
	}
}

func TestABusyPortNamesTheSetting(t *testing.T) {
	o := fakeOptions(t)
	open(t, o)
	other := fakeOptions(t)
	other.Port = readPidFile(paths{o.Dir}.pidFile()).port
	if _, err := Open(context.Background(), other); err == nil || !strings.Contains(err.Error(), "OMNIGLASS_EMBEDDED_PORT") {
		t.Fatalf("open on a busy port = %v, want it to name OMNIGLASS_EMBEDDED_PORT", err)
	}
}
