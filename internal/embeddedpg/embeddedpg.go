//go:generate go run ../../cmd/pgfetch

// Package embeddedpg runs the PostgreSQL that Omniglass brings with it, for an
// install with no database configured (ADR-3946). It unpacks the build bundled
// in the binary, creates a database on first use, starts Postgres on loopback,
// and hands back a DSN. Nothing past that DSN knows the database is embedded.
//
// The part that has to hold is that no Postgres outlives its server. Three
// things carry it: a helper process that is Postgres's parent and stops it when
// the server goes away (helper.go), a lock on the install's folder that says a
// server is using it, and a second lock Postgres itself holds, which tells the
// next start whether an old one is still alive. Both are file locks the kernel
// drops when a process dies, so there is no pid file to go stale.
package embeddedpg

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// user and database are the names initdb makes; the database is Postgres's own
// default, so there is no second one to create.
const (
	user     = "omniglass"
	database = "postgres"
)

const (
	// startTime bounds each wait on another process: Postgres recovering after
	// a crash, or a command that holds the install finishing.
	startTime = 2 * time.Minute
	// orphanGrace is how long a Postgres left by a killed server gets to be
	// stopped by its own helper before this start stops it.
	orphanGrace = 3 * time.Second
	// portTries is how many free ports a start on port 0 tries, since another
	// process can take one between the asking and Postgres binding it.
	portTries = 5
)

// Options says which install to open and how.
type Options struct {
	// Dir is the folder that holds everything: the unpacked Postgres, its data,
	// the password and the locks.
	Dir string
	// Port is the loopback port Postgres listens on; 0 picks a free one.
	Port int
	// Holder names the program in the lock, for the message the next one gets.
	Holder string
	// Shared says this program may use the Postgres a running server started,
	// rather than needing the install to itself.
	Shared bool
	// Create makes the tables of a database this call has just created. It runs
	// once in an install's life.
	Create func(dsn string) error
	Log    *slog.Logger

	// bin finds the Postgres programs; tests put a fake there.
	bin func(dir string) (string, error)
}

// DB is an open embedded database.
type DB struct {
	// DSN is how to connect to it.
	DSN string

	paths paths
	bin   string
	// engine is this process's own hold on the engine lock, kept only while it
	// starts Postgres. Close gives it up first, or it would wait for itself.
	engine *os.File
	pipe   io.Closer
	ended  chan struct{}
	lock   *os.File
	closed sync.Once
	err    error
}

// InUseError is a refusal: another program has the install open.
type InUseError struct {
	Dir, Holder string
}

func (e *InUseError) Error() string {
	return fmt.Sprintf("omniglass %s is already running on the database in %s: stop it first", e.Holder, e.Dir)
}

// serverHolder is the holder that keeps the install for as long as it runs;
// every other one finishes on its own.
const serverHolder = "server"

type paths struct{ dir string }

func (p paths) data() string        { return filepath.Join(p.dir, "data") }
func (p paths) newData() string     { return filepath.Join(p.dir, "data.partial") }
func (p paths) password() string    { return filepath.Join(p.dir, "password") }
func (p paths) installLock() string { return filepath.Join(p.dir, "omniglass.lock") }
func (p paths) engineLock() string  { return filepath.Join(p.dir, "postgres.lock") }
func (p paths) holder() string      { return filepath.Join(p.dir, "holder") }
func (p paths) creating() string    { return filepath.Join(p.dir, "creating") }
func (p paths) log() string         { return filepath.Join(p.dir, "postgres.log") }
func (p paths) pidFile() string     { return filepath.Join(p.data(), "postmaster.pid") }

// Open starts the install's Postgres, or joins the one a running server
// started when o.Shared. The caller closes it.
func Open(ctx context.Context, o Options) (*DB, error) {
	if o.bin == nil {
		if !Bundled() {
			return nil, ErrNotBundled
		}
		o.bin = unpackBundle
	}
	if err := privileged(); err != nil {
		return nil, err
	}
	dir, err := filepath.Abs(o.Dir)
	if err != nil {
		return nil, err
	}
	p := paths{dir}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	lock, err := takeInstall(ctx, p, o)
	if err != nil {
		return nil, err
	}
	if lock == nil {
		return join(ctx, p)
	}
	db, err := start(ctx, p, o)
	if err != nil {
		_ = lock.Close()
		return nil, err
	}
	db.lock = lock
	return db, nil
}

// takeInstall takes the lock that makes this program the install's one owner.
// It returns nil, with no error, when a server owns it and o may share it.
func takeInstall(ctx context.Context, p paths, o Options) (*os.File, error) {
	ctx, cancel := context.WithTimeout(ctx, startTime)
	defer cancel()
	seen, told := 0, false
	for {
		lock, err := tryLock(p.installLock())
		if err != nil {
			return nil, err
		}
		if lock != nil {
			if err := os.WriteFile(p.holder(), []byte(o.Holder), 0o600); err != nil {
				_ = lock.Close()
				return nil, err
			}
			return lock, nil
		}
		b, _ := os.ReadFile(p.holder())
		holder := string(b)
		// Read twice before it is believed: a program that has just taken the
		// lock has not written its name yet, and the name there is the last one's.
		if holder == serverHolder {
			if seen++; seen > 2 {
				if o.Shared {
					return nil, nil
				}
				return nil, &InUseError{Dir: p.dir, Holder: holder}
			}
		} else {
			seen = 0
			if !told && holder != "" {
				told = true
				o.Log.Info("waiting for another omniglass command to finish", "command", holder)
			}
		}
		if err := pause(ctx, 100*time.Millisecond); err != nil {
			return nil, &InUseError{Dir: p.dir, Holder: holder}
		}
	}
}

// join connects to the Postgres a running server owns, once it is ready.
func join(ctx context.Context, p paths) (*DB, error) {
	ctx, cancel := context.WithTimeout(ctx, startTime)
	defer cancel()
	for {
		if _, err := os.Stat(p.creating()); errors.Is(err, os.ErrNotExist) {
			if s := readPidFile(p.pidFile()); s.ready {
				dsn, err := dsnFor(p, s.port)
				return &DB{DSN: dsn}, err
			}
		}
		if err := pause(ctx, 100*time.Millisecond); err != nil {
			return nil, fmt.Errorf("the running server's database in %s did not become ready", p.dir)
		}
	}
}

// start brings Postgres up on an install this program owns.
func start(ctx context.Context, p paths, o Options) (*DB, error) {
	if err := checkMajor(p); err != nil {
		return nil, err
	}
	bin, err := o.bin(p.dir)
	if err != nil {
		return nil, err
	}
	if err := canRun(ctx, bin); err != nil {
		return nil, err
	}
	lockCtx, cancel := context.WithTimeout(ctx, startTime)
	defer cancel()
	engine, err := takeEngineLock(lockCtx, p, bin)
	if err != nil {
		return nil, fmt.Errorf("an earlier Postgres is still running on %s and did not stop: %w", p.data(), err)
	}
	if engine != nil {
		// Postgres and the helper hold it from here on.
		defer engine.Close()
	}
	// No Postgres is running here, so a pid file is a killed one's leftover. Left
	// in place it would stop the next Postgres if its pid now belongs to anything.
	if err := os.Remove(p.pidFile()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if _, err := os.Stat(p.data()); errors.Is(err, os.ErrNotExist) {
		o.Log.Info("creating the embedded database, first start only", "dir", p.dir)
		if err := create(ctx, p, bin, engine); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}

	db, err := launch(ctx, p, o, bin, engine)
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(p.creating()); err == nil {
		if o.Create != nil {
			if err := o.Create(db.DSN); err != nil {
				return nil, errors.Join(err, db.Close())
			}
		}
		if err := os.Remove(p.creating()); err != nil {
			return nil, errors.Join(err, db.Close())
		}
	}
	return db, nil
}

// canRun asks the unpacked Postgres its version. A Linux system without the
// libraries it was built against answers "no such file or directory" for a
// program that is plainly there, so say what is really missing.
func canRun(ctx context.Context, bin string) error {
	cmd := exec.CommandContext(ctx, filepath.Join(bin, "postgres"+exeSuffix), "--version")
	cmd.Env = childEnv()
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("the Postgres omniglass brings cannot run on this system (%w: %s). On Linux it needs glibc 2.27 or newer and libstdc++, "+
			"which Alpine and minimal container images do not have. Set OMNIGLASS_DSN to a PostgreSQL database you run instead",
			err, bytes.TrimSpace(out))
	}
	return nil
}

// checkMajor refuses data another Postgres major wrote, before anything
// touches it: Postgres cannot read it, and only a backup and restore moves it.
func checkMajor(p paths) error {
	b, err := os.ReadFile(filepath.Join(p.data(), "PG_VERSION"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if have, want := strings.TrimSpace(string(b)), Major(PostgresVersion); have != want {
		return fmt.Errorf("the database in %s was made by Postgres %s, and this omniglass brings Postgres %s, which cannot read it. "+
			"Nothing was changed: run the omniglass release that made it. Moving it to a newer Postgres is not built yet "+
			"(https://github.com/hyperscaleav/omniglass/issues/3946)", p.data(), have, want)
	}
	return nil
}

// create makes an empty database. It is built beside its final name and
// renamed, so a start cut short leaves nothing that looks like a database.
func create(ctx context.Context, p paths, bin string, engine *os.File) error {
	if err := os.RemoveAll(p.newData()); err != nil {
		return err
	}
	secret := make([]byte, 24)
	_, _ = rand.Read(secret)
	if err := writePassword(p.password(), hex.EncodeToString(secret)); err != nil {
		return err
	}
	// The builtin C.UTF-8 order is the same on every system and in every later
	// Postgres, so an index never goes wrong because a library changed.
	cmd := exec.CommandContext(ctx, filepath.Join(bin, "initdb"+exeSuffix), "-D", p.newData(), "-U", user,
		"--pwfile="+p.password(), "--auth=scram-sha-256", "--encoding=UTF8",
		"--locale=C", "--locale-provider=builtin", "--builtin-locale=C.UTF-8")
	cmd.Env = childEnv()
	if engine != nil {
		handOver(cmd, engine)
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("create the embedded database: %w\n%s", err, bytes.TrimSpace(out))
	}
	if err := os.WriteFile(p.creating(), nil, 0o600); err != nil {
		return err
	}
	return os.Rename(p.newData(), p.data())
}

// writePassword puts the password on disk for good before it returns: initdb
// does so for the database, and a power cut that kept one and lost the other
// would lock the install out of its own data.
func writePassword(path, password string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(password)
	return errors.Join(err, f.Sync(), f.Close())
}

// launch starts Postgres under its helper and waits until it takes connections.
func launch(ctx context.Context, p paths, o Options, bin string, engine *os.File) (*DB, error) {
	for try := 1; ; try++ {
		port, err := pickPort(o.Port)
		if err != nil {
			return nil, err
		}
		db, err := launchOn(ctx, p, bin, engine, port)
		if err == nil || o.Port != 0 || try == portTries || portFree(port) {
			return db, err
		}
	}
}

// pickPort is the port to try: the configured one, once it is seen to be free,
// or a free one for port 0.
func pickPort(port int) (int, error) {
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return 0, fmt.Errorf("the embedded database cannot listen on port %d of this machine: "+
			"free it, or set OMNIGLASS_EMBEDDED_PORT to another port (%w)", port, err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port, nil
}

func portFree(port int) bool {
	_, err := pickPort(port)
	return err == nil
}

func launchOn(ctx context.Context, p paths, bin string, engine *os.File, port int) (*DB, error) {
	dsn, err := dsnFor(p, port)
	if err != nil {
		return nil, err
	}
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	// One log per start, and the one before it.
	if err := os.Rename(p.log(), p.log()+".old"); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	logFile, err := os.OpenFile(p.log(), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	defer logFile.Close()

	cmd := exec.Command(self, append([]string{helperArg, bin, p.data()}, engineArgs(port)...)...)
	cmd.Env = childEnv()
	cmd.Dir = p.dir
	cmd.Stdout, cmd.Stderr = logFile, logFile
	detach(cmd)
	if engine != nil {
		handOver(cmd, engine)
	}
	pipe, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start the embedded database: %w", err)
	}
	db := &DB{DSN: dsn, paths: p, bin: bin, engine: engine, pipe: pipe, ended: make(chan struct{})}
	go func() { _ = cmd.Wait(); close(db.ended) }()

	ctx, cancel := context.WithTimeout(ctx, startTime)
	defer cancel()
	for !readPidFile(p.pidFile()).ready {
		select {
		case <-db.ended:
			err := fmt.Errorf("the embedded database did not start; its log (%s) ends:\n%s", p.log(), tail(p.log()))
			return nil, errors.Join(err, db.Close())
		case <-ctx.Done():
			return nil, errors.Join(fmt.Errorf("the embedded database did not become ready; its log is %s: %w", p.log(), ctx.Err()), db.Close())
		case <-time.After(20 * time.Millisecond):
		}
	}
	return db, nil
}

// engineArgs are the settings the server depends on, given on the command line
// so an edited postgresql.conf cannot take them away. Loopback only, and no
// Unix socket. UTC, as every other Omniglass database runs, since a day's edge
// in SQL follows the database's zone.
func engineArgs(port int) []string {
	var args []string
	for _, s := range []string{
		"port=" + strconv.Itoa(port), "listen_addresses=127.0.0.1", "unix_socket_directories=",
		"timezone=UTC", "log_timezone=UTC", "log_checkpoints=off", "logging_collector=off",
	} {
		args = append(args, "-c", s)
	}
	return args
}

func dsnFor(p paths, port int) (string, error) {
	pw, err := os.ReadFile(p.password())
	if err != nil {
		return "", fmt.Errorf("read the embedded database's password: %w", err)
	}
	return fmt.Sprintf("postgres://%s:%s@127.0.0.1:%d/%s?sslmode=disable", user, pw, port, database), nil
}

// pidStatus is what Postgres's own postmaster.pid says of it.
type pidStatus struct {
	pid, port int
	ready     bool
}

// readPidFile reads postmaster.pid: line 1 is the pid, 4 the port, and 8 turns
// to "ready" once Postgres takes connections, which is what pg_ctl waits on
// too. A missing or half-written file reads as not ready.
func readPidFile(path string) pidStatus {
	b, err := os.ReadFile(path)
	if err != nil {
		return pidStatus{}
	}
	lines := strings.Split(string(b), "\n")
	var s pidStatus
	s.pid, _ = strconv.Atoi(strings.TrimSpace(lines[0]))
	if len(lines) >= 8 {
		s.port, _ = strconv.Atoi(strings.TrimSpace(lines[3]))
		s.ready = s.port > 0 && strings.TrimSpace(lines[7]) == "ready"
	}
	return s
}

// Ended is closed when Postgres stops without being asked to. It is nil, which
// never fires, for a database another program owns.
func (d *DB) Ended() <-chan struct{} {
	if d == nil {
		return nil
	}
	return d.ended
}

// Close stops Postgres and waits until it is gone. It leaves a Postgres that
// another program owns alone.
func (d *DB) Close() error {
	if d == nil {
		return nil
	}
	d.closed.Do(func() {
		if d.pipe != nil {
			_ = d.engine.Close()
			_ = d.pipe.Close()
			d.err = d.waitGone()
		}
		if d.lock != nil {
			_ = d.lock.Close()
		}
	})
	return d.err
}

// waitGone returns once no Postgres of this install is running. The helper's end
// is not proof of that: a helper that was itself killed left Postgres behind,
// and taking the engine lock finds and stops it.
func (d *DB) waitGone() error {
	ctx, cancel := context.WithTimeout(context.Background(), fastStopTime+2*immediateStopTime)
	defer cancel()
	select {
	case <-d.ended:
		engine, err := takeEngineLock(ctx, d.paths, d.bin)
		if engine != nil {
			_ = engine.Close()
		}
		if err == nil {
			return nil
		}
	case <-ctx.Done():
	}
	return fmt.Errorf("the embedded database in %s did not stop", d.paths.dir)
}

// pause waits for d, or returns ctx's error if it ends first.
func pause(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

// tail is the last lines of a log, for an error message.
func tail(path string) string {
	b, _ := os.ReadFile(path)
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) > 10 {
		lines = lines[len(lines)-10:]
	}
	return strings.Join(lines, "\n")
}
