package outpost

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"

	"github.com/hyperscaleav/omniglass/internal/collection"
)

// pruneCommandMemory drops outcomes past the redelivery window so the map does
// not grow for the life of a long-running outpost, while keeping entries young
// enough to still be redelivered (idempotence must survive a redelivery).
func TestPruneCommandMemory(t *testing.T) {
	t.Parallel()
	now := time.Now()
	executed := map[int64]commandOutcome{
		1: {outcome: "", at: now.Add(-commandMemoryTTL - time.Minute)}, // stale
		2: {outcome: "boom", at: now.Add(-time.Minute)},                // fresh
		3: {outcome: "", at: now.Add(-commandMemoryTTL + time.Minute)}, // just inside the window
	}
	pruneCommandMemory(executed, now)
	if _, ok := executed[1]; ok {
		t.Fatalf("stale entry 1 survived the prune")
	}
	if _, ok := executed[2]; !ok {
		t.Fatalf("fresh entry 2 was pruned")
	}
	if _, ok := executed[3]; !ok {
		t.Fatalf("in-window entry 3 was pruned (still redeliverable)")
	}
}

// An outpost whose command pull fails says so once, at WARN with its name and
// the error, not on every tick it keeps failing, and says once at INFO when
// a pull succeeds again: an outpost that cannot reach its command queue is
// visible in its own log (#1630).
func TestACommandPullFailureIsLoggedOnTheTransition(t *testing.T) {
	// Serial: it swaps the slog default to count the pull's log lines.
	ns, err := server.NewServer(&server.Options{Host: "127.0.0.1", Port: -1, NoLog: true, NoSigs: true})
	if err != nil {
		t.Fatal(err)
	}
	go ns.Start()
	t.Cleanup(ns.Shutdown)
	if !ns.ReadyForConnections(5 * time.Second) {
		t.Fatal("nats-server not ready")
	}
	nc, err := nats.Connect(ns.ClientURL())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(nc.Close)

	ctx := context.Background()
	state := newCommandState()
	pull := func() []slog.Record {
		return captureLogs(t, func() { runCommands(ctx, nc, "edge-7", "test", nil, nil, nil, state, nil, nil) })
	}
	at := func(recs []slog.Record, level slog.Level) []slog.Record {
		var out []slog.Record
		for _, r := range recs {
			if r.Level == level {
				out = append(out, r)
			}
		}
		return out
	}
	attr := func(r slog.Record, key string) string {
		var v string
		r.Attrs(func(a slog.Attr) bool {
			if a.Key == key {
				v = a.Value.String()
			}
			return true
		})
		return v
	}

	// No command responder: the first failure is one WARN line.
	first := at(pull(), slog.LevelWarn)
	if len(first) != 1 || attr(first[0], "facility") != "command" || attr(first[0], "outpost") != "edge-7" || attr(first[0], "error") == "" {
		t.Fatalf("first failed pull logged %d WARN lines (%v), want one with facility=command, the outpost and the error", len(first), first)
	}
	// Still failing: nothing new.
	if again := pull(); len(at(again, slog.LevelWarn)) != 0 || len(at(again, slog.LevelInfo)) != 0 {
		t.Fatalf("second failed pull logged %v, want nothing", again)
	}

	// The queue answers again: one INFO line, then nothing on the next.
	sub, err := nc.Subscribe(collection.CommandSubject("edge-7"), func(m *nats.Msg) { _ = m.Respond([]byte(`{}`)) })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sub.Unsubscribe() })
	if err := nc.Flush(); err != nil {
		t.Fatal(err)
	}
	recovered := pull()
	if info := at(recovered, slog.LevelInfo); len(info) != 1 || attr(info[0], "outpost") != "edge-7" || len(at(recovered, slog.LevelWarn)) != 0 {
		t.Fatalf("recovered pull logged %v, want one INFO line naming the outpost", recovered)
	}
	if steady := pull(); len(steady) != 0 {
		t.Fatalf("steady pull logged %v, want nothing", steady)
	}
}

// A refusal that follows an outage is still logged: the server was down for
// the upgrade, and the reason it then gives is the news (#3403).
func TestACommandRefusalAfterAnOutageIsLogged(t *testing.T) {
	// Serial: it swaps the slog default to count the pull's log lines.
	ns, err := server.NewServer(&server.Options{Host: "127.0.0.1", Port: -1, NoLog: true, NoSigs: true})
	if err != nil {
		t.Fatal(err)
	}
	go ns.Start()
	t.Cleanup(ns.Shutdown)
	if !ns.ReadyForConnections(5 * time.Second) {
		t.Fatal("nats-server not ready")
	}
	nc, err := nats.Connect(ns.ClientURL())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(nc.Close)
	state := newCommandState()
	pull := func() []slog.Record {
		return captureLogs(t, func() {
			runCommands(context.Background(), nc, "edge-8", "test", nil, nil, nil, state, nil, nil)
		})
	}
	pull() // no responder: the outage
	sub, err := nc.Subscribe(collection.CommandSubject("edge-8"), func(m *nats.Msg) { _ = m.Respond([]byte(`{"refused":"no such protocol"}`)) })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sub.Unsubscribe() })
	if err := nc.Flush(); err != nil {
		t.Fatal(err)
	}
	said := func(recs []slog.Record) (n int) {
		for _, r := range recs {
			if r.Message == "command pull refused" {
				n++
			}
		}
		return n
	}
	if n := said(pull()); n != 1 {
		t.Fatalf("the refusal was logged %d times, want 1", n)
	}
	if n := said(pull()); n != 0 {
		t.Fatalf("the same refusal was logged again")
	}
}

// A run the server pushes from another release is answered with the reason
// and never run (#3403).
func TestARunFromAnotherReleaseIsRefused(t *testing.T) {
	t.Parallel()
	ns, err := server.NewServer(&server.Options{Host: "127.0.0.1", Port: -1, NoLog: true, NoSigs: true})
	if err != nil {
		t.Fatal(err)
	}
	go ns.Start()
	t.Cleanup(ns.Shutdown)
	if !ns.ReadyForConnections(5 * time.Second) {
		t.Fatal("nats-server not ready")
	}
	nc, err := nats.Connect(ns.ClientURL())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(nc.Close)
	// The route has nothing to run with: reaching it would panic.
	sub, err := subscribeRuns(context.Background(), nc, runRoute{outpost: "edge-9", release: "v0.1.0"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sub.Unsubscribe() })

	ask := nats.NewMsg(collection.RunSubject("edge-9"))
	ask.Data = []byte(`{}`)
	ask.Header.Set(collection.ServerReleaseHeader, "v0.2.0")
	msg, err := nc.RequestMsg(ask, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	var reply collection.RunReply
	if err := json.Unmarshal(msg.Data, &reply); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(reply.Error, "upgrade the outpost to v0.2.0") {
		t.Fatalf("reply = %+v, want the release refusal", reply)
	}
}
