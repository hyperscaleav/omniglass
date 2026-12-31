package outpost

import (
	"github.com/hyperscaleav/omniglass/internal/outpost/identity/identitytest"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/bus"
	"github.com/hyperscaleav/omniglass/internal/busca"
	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/nats-io/nats.go"
)

// An outpost paused for an incompatible version keeps what it collected on
// disk, and once it is upgraded, sends it, each line landing once (#3413).
// Over a real bus and Postgres: the server runs v0.2.0, the outpost first
// runs v0.1.0, stops, and starts again on v0.2.0 over the same folder. A
// batch the server committed but whose answer was lost before the stop is
// sent again after it and still lands once.
func TestAPausedOutpostSendsWhatItHeldOnceUpgraded(t *testing.T) {
	t.Parallel()
	f := newSpoolDB(t)
	srv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1, Release: "v0.2.0"}, f.gw)
	if err != nil {
		t.Fatalf("start bus: %v", err)
	}
	t.Cleanup(srv.Shutdown)
	connect := func() *nats.Conn {
		nc, err := nats.Connect(srv.ClientURL(), busca.Trust(srv.CACert()), identitytest.Login(t, srv.ClientURL(), srv.CACert(), "edge-1", "token-1"), nats.CustomInboxPrefix(collection.InboxPrefix("edge-1")))
		if err != nil {
			t.Fatalf("connect as the outpost: %v", err)
		}
		t.Cleanup(nc.Close)
		return nc
	}
	dir := t.TempDir()
	start := func(publish publishFunc) *telemetrySpool {
		st, carried, problems, err := openDiskStore(dir)
		if err != nil || len(problems) != 0 {
			t.Fatalf("open the folder: %v %v", err, problems)
		}
		s := newTelemetrySpool(collection.TelemetrySubject("edge-1"), "edge-1", publish)
		s.useStore(st, carried)
		return s
	}

	// A compatible run whose server answer is lost: committed, but held.
	lossy := &lossyAck{real: requestPublish(connect(), "v0.2.0"), n: 1, attempts: map[string][]string{}}
	before := start(lossy.publish)
	if err := before.send(selfLog("committed, answer lost")); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, before)
	f.waitOutpostLog(t, "committed, answer lost", 15*time.Second)
	before.store.close()

	// The old version: paused, so its line is held on disk, not saved.
	old := start(requestPublish(connect(), "v0.1.0"))
	if err := old.send(selfLog("held while paused")); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, old)
	if old.pending() != 2 {
		t.Fatalf("the paused outpost holds %d batches, want both", old.pending())
	}
	if n := f.outpostLogs(t, "held while paused"); n != 0 {
		t.Fatalf("the server saved %d lines from a paused outpost", n)
	}
	old.store.close() // the upgrade stops it without draining

	upgraded := start(requestPublish(connect(), "v0.2.0"))
	if upgraded.pending() != 2 {
		t.Fatalf("the upgraded outpost carried %d batches, want 2", upgraded.pending())
	}
	tick(t, upgraded)
	if upgraded.pending() != 0 {
		t.Fatalf("%d batches still held after the upgrade", upgraded.pending())
	}
	f.waitOutpostLog(t, "held while paused", 15*time.Second)
	for _, m := range []string{"committed, answer lost", "held while paused"} {
		if n := f.outpostLogs(t, m); n != 1 {
			t.Errorf("%q landed %d times, want once", m, n)
		}
	}
}
