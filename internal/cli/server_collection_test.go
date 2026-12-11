package cli

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/outpost"
)

// fakeSettings stands in for the gateway's guard setting. The engine's login
// is held in the test, as the bus holds it in production.
type fakeSettings struct {
	// private is the private-ranges setting; it is read under mu so a test
	// can flip it while the job runs.
	mu         sync.Mutex
	private    bool
	privateErr error
}

func (f *fakeSettings) ServerPrivateRangesAllowed(context.Context) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.private, f.privateErr
}

func (f *fakeSettings) setPrivate(v bool) {
	f.mu.Lock()
	f.private = v
	f.mu.Unlock()
}

// serverLogin is the login the bus gives the engine in these tests.
var serverLogin = outpost.Credentials{NatsURL: "nats://127.0.0.1:4222", Username: "_server", Password: "secret-token"}

// The in-process engine logs in to the server's own bus as the server, with the
// secret the bus made, keeps the server's own logger, and runs until the clock
// cancels it (#3513).
func TestTheServerRunsTheEngineUnderTheServerToken(t *testing.T) {
	m := &fakeSettings{}
	var got outpost.Config
	started := make(chan struct{})
	run := func(ctx context.Context, cfg outpost.Config) (collection.WorklistReply, error) {
		got = cfg
		close(started)
		<-ctx.Done()
		return collection.WorklistReply{}, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan time.Duration, 1)
	var logs strings.Builder
	log := slog.New(slog.NewTextHandler(&logs, nil))
	go func() {
		done <- runServerCollection(ctx, m, serverLogin, "v9", t.TempDir(), log, run)
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the engine did not start")
	}
	if got.Name != "_server" || got.Version != "v9" || !got.KeepDefaultLogger {
		t.Fatalf("engine config = %+v, want the server token, the server's version and its own logger kept", got)
	}
	if got.Credentials == nil || got.Credentials.Username != "_server" || got.Credentials.Password != "secret-token" || got.Credentials.NatsURL != "nats://127.0.0.1:4222" {
		t.Fatalf("engine credentials = %+v, want the bus's login on the server's own bus", got.Credentials)
	}
	if got.Token != "" || got.ServerURL != "" {
		t.Fatalf("engine config names a token or server URL: %+v; it must claim nothing", got)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the engine did not stop with its context")
	}
	if strings.Contains(logs.String(), "secret-token") {
		t.Fatalf("the credential was logged: %s", logs.String())
	}
}

// A failed run waits and tries again, and is not logged with the credential.
func TestAFailedServerCollectionRunRetriesLater(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	ok := &fakeSettings{}
	failing := func(context.Context, outpost.Config) (collection.WorklistReply, error) {
		return collection.WorklistReply{}, errors.New("bus refused")
	}
	if d := runServerCollection(context.Background(), ok, serverLogin, "v", t.TempDir(), log, failing); d != serverCollectionRetry {
		t.Fatalf("after a failed run it waits %v, want %v", d, serverCollectionRetry)
	}
}

// The server never collects unguarded: the config always carries a guard, and
// the guard follows the setting (#3513).
func TestServerCollectionConfigAlwaysHasAGuard(t *testing.T) {
	for _, allow := range []bool{true, false} {
		cfg := serverCollectionConfig(outpost.Credentials{}, "v", t.TempDir(), allow)
		if cfg.DialGuard == nil {
			t.Fatalf("allow=%v: the config has no guard", allow)
		}
		if cfg.DialGuard.AllowPrivate != allow {
			t.Fatalf("allow=%v: guard AllowPrivate = %v", allow, cfg.DialGuard.AllowPrivate)
		}
	}
}

// If the setting cannot be read the engine does not start.
func TestServerCollectionDoesNotStartWithoutTheSetting(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	m := &fakeSettings{privateErr: errors.New("no database")}
	ran := false
	run := func(context.Context, outpost.Config) (collection.WorklistReply, error) {
		ran = true
		return collection.WorklistReply{}, nil
	}
	if d := runServerCollection(context.Background(), m, serverLogin, "v", t.TempDir(), log, run); d != serverCollectionRetry {
		t.Fatalf("waits %v, want %v", d, serverCollectionRetry)
	}
	if ran {
		t.Fatal("the engine started without the setting")
	}
}

// A changed setting restarts the engine with the new guard, and the watcher
// ends with the run.
func TestAChangedPrivateRangesSettingRestartsTheEngine(t *testing.T) {
	old := serverCollectionWatch
	serverCollectionWatch = 10 * time.Millisecond
	defer func() { serverCollectionWatch = old }()

	m := &fakeSettings{private: true}
	var mu sync.Mutex
	var guards []bool
	run := func(ctx context.Context, cfg outpost.Config) (collection.WorklistReply, error) {
		mu.Lock()
		guards = append(guards, cfg.DialGuard.AllowPrivate)
		mu.Unlock()
		<-ctx.Done()
		return collection.WorklistReply{}, nil
	}
	count := func() int { mu.Lock(); defer mu.Unlock(); return len(guards) }
	waitCount := func(n int) {
		deadline := time.Now().Add(5 * time.Second)
		for count() < n && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		if count() < n {
			t.Fatalf("engine started %d times, want %d", count(), n)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan time.Duration, 1)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	go func() { done <- runServerCollection(ctx, m, serverLogin, "v", t.TempDir(), log, run) }()
	waitCount(1)
	m.setPrivate(false)
	waitCount(2)
	m.setPrivate(true)
	waitCount(3)
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the job did not stop with its context")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(guards) < 3 || !guards[0] || guards[1] || !guards[2] {
		t.Fatalf("guards across starts = %v, want true, false, true", guards)
	}
}

// The embedded engine shares the server's process, which the server reports on
// its own platform component, so it skips the process figures (#3513).
func TestServerCollectionConfigSkipsTheProcessFigures(t *testing.T) {
	if cfg := serverCollectionConfig(outpost.Credentials{}, "v", t.TempDir(), false); !cfg.SkipProcessFigures {
		t.Fatal("the engine would write process figures the server already writes")
	}
}
