package cli

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/outpost"
)

type fakeMinter struct {
	name, token string
	err         error
	minted      int
}

func (f *fakeMinter) BuiltinOutpostCredential(context.Context) (string, string, error) {
	f.minted++
	return f.name, f.token, f.err
}

// The in-process engine runs as the built-in outpost with the credential the
// server minted for itself, keeps the server's own logger, and runs until the
// clock cancels it (#3513).
func TestTheServerRunsTheEngineAsTheBuiltInOutpost(t *testing.T) {
	m := &fakeMinter{name: "_server", token: "secret-token"}
	var got outpost.Config
	run := func(ctx context.Context, cfg outpost.Config) (collection.WorklistReply, error) {
		got = cfg
		<-ctx.Done()
		return collection.WorklistReply{}, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan time.Duration, 1)
	var logs strings.Builder
	log := slog.New(slog.NewTextHandler(&logs, nil))
	go func() {
		done <- runServerCollection(ctx, m, "nats://127.0.0.1:4222", "v9", t.TempDir(), log, run)
	}()
	deadline := time.Now().Add(5 * time.Second)
	for got.Name == "" && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got.Name != "_server" || got.Version != "v9" || !got.KeepDefaultLogger {
		t.Fatalf("engine config = %+v, want the built-in name, the server's version and its own logger kept", got)
	}
	if got.Credentials == nil || got.Credentials.Username != "_server" || got.Credentials.Password != "secret-token" || got.Credentials.NatsURL != "nats://127.0.0.1:4222" {
		t.Fatalf("engine credentials = %+v, want the minted ones on the server's own bus", got.Credentials)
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

// A failed mint or a failed run waits and tries again; neither is logged with
// the credential.
func TestAFailedServerCollectionRunRetriesLater(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	bad := &fakeMinter{err: errors.New("no database")}
	if d := runServerCollection(context.Background(), bad, "nats://x", "v", t.TempDir(), log, nil); d != serverCollectionRetry {
		t.Fatalf("after a failed mint it waits %v, want %v", d, serverCollectionRetry)
	}
	ok := &fakeMinter{name: "_server", token: "t"}
	failing := func(context.Context, outpost.Config) (collection.WorklistReply, error) {
		return collection.WorklistReply{}, errors.New("bus refused")
	}
	if d := runServerCollection(context.Background(), ok, "nats://x", "v", t.TempDir(), log, failing); d != serverCollectionRetry {
		t.Fatalf("after a failed run it waits %v, want %v", d, serverCollectionRetry)
	}
}
