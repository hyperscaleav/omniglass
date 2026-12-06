package bus

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	"github.com/hyperscaleav/omniglass/internal/clock"
	"github.com/hyperscaleav/omniglass/internal/collection"
)

// TestOutpostPermissionsScoped proves an outpost's grant covers only its own subjects
// and never another outpost's, the core isolation contract expressed as permissions.
func TestOutpostPermissionsScoped(t *testing.T) {
	perms := outpostPermissions("outpost-a")

	wantPub := []string{
		collection.WorklistSubject("outpost-a"),
		collection.HeartbeatSubject("outpost-a"),
		collection.TelemetrySubject("outpost-a"),
		collection.CommandSubject("outpost-a"),
		collection.CommandStatusSubject("outpost-a"),
		collection.SimlistSubject("outpost-a"),
		collection.SimHitSubject("outpost-a"),
	}
	if got := perms.Publish.Allow; !equal(got, wantPub) {
		t.Errorf("publish allow = %v, want %v", got, wantPub)
	}
	wantSub := []string{
		collection.WorklistChangedSubject("outpost-a"),
		collection.InboxPrefix("outpost-a") + ".>",
		collection.SimopSubject("outpost-a"),
		collection.RunSubject("outpost-a"),
		collection.SimobsSubject("outpost-a"),
		collection.RequestTallySubject("outpost-a"),
	}
	if got := perms.Subscribe.Allow; !equal(got, wantSub) {
		t.Errorf("subscribe allow = %v, want %v", got, wantSub)
	}
	// The simulator answers the server's operation requests: one reply per
	// request it received, and nothing else outside its grant.
	if perms.Response == nil || perms.Response.MaxMsgs != 1 {
		t.Errorf("response = %+v, want one reply per request", perms.Response)
	}
	// A run on demand (#1163) may take as long as its polls: the one reply
	// stays permitted for the run's whole budget, not only a simulator's.
	if perms.Response.Expires < runTimeout {
		t.Errorf("response expires %v, want at least the run budget %v", perms.Response.Expires, runTimeout)
	}

	// No grant may reference another outpost's name.
	for _, s := range append(perms.Publish.Allow, perms.Subscribe.Allow...) {
		if strings.Contains(s, "outpost-b") {
			t.Errorf("outpost-a grant leaks outpost-b: %q", s)
		}
	}
}

func TestFullPermissionsWildcard(t *testing.T) {
	full := fullPermissions()
	if len(full.Publish.Allow) != 1 || full.Publish.Allow[0] != ">" {
		t.Errorf("full publish = %v, want [>]", full.Publish.Allow)
	}
	if len(full.Subscribe.Allow) != 1 || full.Subscribe.Allow[0] != ">" {
		t.Errorf("full subscribe = %v, want [>]", full.Subscribe.Allow)
	}
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// TestOutpostCannotReachTheClockBucket proves the clock's leases are
// server-only (ADR-3216, ADR-0419): on a real NATS server holding the bucket,
// an outpost's grant can neither read the bucket through the JetStream API nor
// write a lease key directly.
func TestOutpostCannotReachTheClockBucket(t *testing.T) {
	ns, err := server.NewServer(&server.Options{Port: server.RANDOM_PORT, JetStream: true, StoreDir: t.TempDir(), NoLog: true, NoSigs: true,
		Users: []*server.User{
			{Username: "srv", Password: "srv", Permissions: fullPermissions()},
			{Username: "outpost-a", Password: "pw", Permissions: outpostPermissions("outpost-a")},
		}})
	if err != nil {
		t.Fatal(err)
	}
	ns.Start()
	defer ns.Shutdown()
	if !ns.ReadyForConnections(10 * time.Second) {
		t.Fatal("nats not ready")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	srv, err := nats.Connect(ns.ClientURL(), nats.UserInfo("srv", "srv"))
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	sjs, _ := jetstream.New(srv)
	kv, err := sjs.CreateKeyValue(ctx, jetstream.KeyValueConfig{Bucket: clock.Bucket, History: 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := kv.Put(ctx, "sample-retention", []byte(`{"holder":"srv"}`)); err != nil {
		t.Fatal(err)
	}

	violations := make(chan error, 8)
	op, err := nats.Connect(ns.ClientURL(), nats.UserInfo("outpost-a", "pw"),
		nats.ErrorHandler(func(_ *nats.Conn, _ *nats.Subscription, e error) { violations <- e }))
	if err != nil {
		t.Fatal(err)
	}
	defer op.Close()
	ojs, _ := jetstream.New(op)
	short, done := context.WithTimeout(ctx, 2*time.Second)
	defer done()
	if okv, err := ojs.KeyValue(short, clock.Bucket); err == nil {
		if e, err := okv.Get(short, "sample-retention"); err == nil {
			t.Fatalf("an outpost read the clock's lease: %s", e.Value())
		}
	}
	if err := op.Publish("$KV."+clock.Bucket+".sample-retention", []byte(`{"holder":"outpost-a"}`)); err != nil {
		t.Fatal(err)
	}
	_ = op.Flush()
	denied := false
	for wait := time.After(3 * time.Second); !denied; {
		select {
		case e := <-violations:
			denied = strings.Contains(strings.ToLower(e.Error()), "permissions violation")
		case <-wait:
			t.Fatal("an outpost wrote a clock lease key without a permissions violation")
		}
	}
	if e, err := kv.Get(ctx, "sample-retention"); err != nil || string(e.Value()) != `{"holder":"srv"}` {
		t.Fatalf("the lease changed under an outpost's write: %v %v", e, err)
	}
}
