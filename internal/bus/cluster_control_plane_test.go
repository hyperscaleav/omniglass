package bus_test

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nats-io/nats.go"

	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/bus"
	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// controlPlaneDriver binds set-input over tcp, so a driver-attached endpoint
// makes an issued command deliverable to the outpost.
const controlPlaneDriver = `{
	"version": 1,
	"transport": "tcp",
	"inputs": [{"name": "host", "kind": "string", "required": true}, {"name": "port", "kind": "number", "default": "4998"}],
	"polls": [{"name": "status", "schedule": {"every": "30s"}, "request": {"line": "GET STATUS"},
		"emits": [{"name": "video-input", "extract": {"regex": "^INPUT (\\S+)$"}}]}],
	"commands": [{"command_type": "set-input", "request": {"line": "SET INPUT ${value}", "reply": {"prefix": "INPUT "}}}]
}`

// countingStore counts the heartbeat writes the servers make.
type countingStore struct {
	*storage.PG
	heartbeats atomic.Int64
}

func (c *countingStore) RecordHeartbeat(ctx context.Context, name, release string) error {
	c.heartbeats.Add(1)
	return c.PG.RecordHeartbeat(ctx, name, release)
}

// replies publishes a request on subject from nc and returns every reply that
// reaches its inbox within window: the requester's own count of how many
// servers answered.
func replies(t *testing.T, nc *nats.Conn, subject string, payload []byte, window time.Duration) []*nats.Msg {
	t.Helper()
	inbox := nc.NewRespInbox()
	sub, err := nc.SubscribeSync(inbox)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sub.Unsubscribe() }()
	if err := nc.Flush(); err != nil {
		t.Fatal(err)
	}
	if err := nc.PublishRequest(subject, inbox, payload); err != nil {
		t.Fatal(err)
	}
	var got []*nats.Msg
	deadline := time.Now().Add(window)
	for {
		m, err := sub.NextMsg(time.Until(deadline))
		if err != nil {
			return got
		}
		got = append(got, m)
	}
}

// controlRig is a three-server cluster with the ledger outpost enrolled and a
// driver attached to its endpoint, and the outpost connected through a server.
type controlRig struct {
	ledgerRig
	srvs  []*bus.Server
	nc    *nats.Conn
	store *countingStore
}

func newControlRig(t *testing.T) controlRig {
	t.Helper()
	r := newLedgerRig(t)
	all := scope.Set{All: true}
	if _, err := r.gw.CreateDriver(r.ctx, "", storage.Driver{Name: "line-proto", Label: "Line Proto", Version: "1.0.0", Spec: []byte(controlPlaneDriver)}); err != nil {
		t.Fatalf("create driver: %v", err)
	}
	comp, drv, outpost := "bar-1", "line-proto", ledgerOutpost
	if _, err := r.gw.CreateEndpoint(r.ctx, "", storage.EndpointSpec{
		Driver: &drv, Component: &comp, Outpost: &outpost, Choice: storage.AnyOutpost, Inputs: map[string]string{"host": "10.20.4.50"},
	}, all); err != nil {
		t.Fatalf("attach: %v", err)
	}
	store := &countingStore{PG: r.gw}
	srvs := startCluster(t, store, 3)
	t.Cleanup(func() {
		for _, s := range srvs {
			s.Shutdown()
		}
	})
	return controlRig{ledgerRig: r, srvs: srvs, nc: r.connect(t, srvs[0]), store: store}
}

// issue issues one set-input command on bar-1.
func (c controlRig) issue(t *testing.T) int64 {
	t.Helper()
	_, hash, prefix, err := auth.NewBearerToken()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.gw.BootstrapOwner(c.ctx, storage.OwnerSpec{Username: "root", SecretHash: hash, Prefix: prefix}); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	var actor string
	if err := c.conn.QueryRow(c.ctx, `select user_id from person where username = 'root'`).Scan(&actor); err != nil {
		t.Fatalf("resolve actor: %v", err)
	}
	cmd, err := c.gw.IssueCommand(c.ctx, actor, "component", "bar-1", "set-input", "", json.RawMessage(`"hdmi-2"`), nil)
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	return cmd.ID
}

const replyWindow = 1500 * time.Millisecond

// An outpost's worklist pull is answered by one of the three servers, not each
// (#3266).
func TestAWorklistPullIsAnsweredOnceOnASharedBus(t *testing.T) {
	c := newControlRig(t)
	got := replies(t, c.nc, collection.WorklistSubject(ledgerOutpost), nil, replyWindow)
	if len(got) != 1 {
		t.Fatalf("worklist pull got %d replies from 3 servers, want 1", len(got))
	}
}

// A command pull is answered by one server, and a command issued once reaches
// the outpost once, on the first pull (#3266).
func TestACommandReachesTheOutpostOnceWithThreeServersAnswering(t *testing.T) {
	c := newControlRig(t)
	id := c.issue(t)

	got := replies(t, c.nc, collection.CommandSubject(ledgerOutpost), nil, replyWindow)
	if len(got) != 1 {
		t.Fatalf("command pull got %d replies from 3 servers, want 1", len(got))
	}
	var reply collection.CommandPullReply
	if err := json.Unmarshal(got[0].Data, &reply); err != nil {
		t.Fatal(err)
	}
	if len(reply.Commands) != 1 || reply.Commands[0].ID != id {
		t.Fatalf("first pull delivered %+v, want command %d once", reply.Commands, id)
	}
	// The next pull has nothing: it was taken.
	got = replies(t, c.nc, collection.CommandSubject(ledgerOutpost), nil, replyWindow)
	if len(got) != 1 {
		t.Fatalf("second pull got %d replies, want 1", len(got))
	}
	reply = collection.CommandPullReply{}
	if err := json.Unmarshal(got[0].Data, &reply); err != nil {
		t.Fatal(err)
	}
	if len(reply.Commands) != 0 {
		t.Fatalf("second pull redelivered %+v", reply.Commands)
	}
}

// Many commands pulled at once through three servers are each delivered once
// across every reply, with or without the queue group: the claim is the
// backstop (#3266).
func TestCommandsPulledByManyRequestsAreEachDeliveredOnce(t *testing.T) {
	c := newControlRig(t)
	want := map[int64]bool{c.issue(t): true}
	for range 9 {
		cmd, err := c.gw.IssueCommand(c.ctx, c.actor(t), "component", "bar-1", "set-input", "", json.RawMessage(`"hdmi-1"`), nil)
		if err != nil {
			t.Fatal(err)
		}
		want[cmd.ID] = true
	}
	seen := map[int64]int{}
	for _, m := range replies(t, c.nc, collection.CommandSubject(ledgerOutpost), nil, replyWindow) {
		var reply collection.CommandPullReply
		if err := json.Unmarshal(m.Data, &reply); err != nil {
			t.Fatal(err)
		}
		for _, d := range reply.Commands {
			seen[d.ID]++
		}
	}
	for id := range want {
		if seen[id] != 1 {
			t.Fatalf("command %d delivered %d times, want once", id, seen[id])
		}
	}
}

func (c controlRig) actor(t *testing.T) string {
	t.Helper()
	var actor string
	if err := c.conn.QueryRow(c.ctx, `select user_id from person where username = 'root'`).Scan(&actor); err != nil {
		t.Fatalf("resolve actor: %v", err)
	}
	return actor
}

// A heartbeat is written once, however many servers share the bus (#3266).
func TestAHeartbeatIsRecordedOnceOnASharedBus(t *testing.T) {
	c := newControlRig(t)
	const beats = 10
	for range beats {
		if err := c.nc.Publish(collection.HeartbeatSubject(ledgerOutpost), nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.nc.Flush(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for c.store.heartbeats.Load() < beats && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(500 * time.Millisecond) // a duplicate write would land by now
	if got := c.store.heartbeats.Load(); got != beats {
		t.Fatalf("%d heartbeats published, %d writes made, want one each", beats, got)
	}
	var seen *time.Time
	if err := c.conn.QueryRow(c.ctx, `select last_heartbeat_at from outpost where name = $1`, ledgerOutpost).Scan(&seen); err != nil || seen == nil {
		t.Fatalf("last_heartbeat_at = %v (err %v), want stamped", seen, err)
	}
}

// A simulator's list is answered once, yet every server's registry learns the
// simulator, and a hit it reports lands in every registry (#3266).
func TestASimulatorIsKnownToEveryServerAndAnsweredOnce(t *testing.T) {
	c := newControlRig(t)
	// A message goes only where interest has already reached. Wait until every
	// server knows every server's simulator subscriptions, or one server can
	// miss the list or the hit (#3405). A real simulator repeats both, so only
	// this one-shot test needs the wait.
	waitForInterest(t, c.srvs, collection.SimlistSubject(ledgerOutpost), 6) // a plain and a queue subscription on each server
	waitForInterest(t, c.srvs, collection.SimHitSubject(ledgerOutpost), 3)
	req, _ := json.Marshal(collection.SimlistRequest{Capabilities: collection.SimCapabilities{NetAdmin: true}})
	got := replies(t, c.nc, collection.SimlistSubject(ledgerOutpost), req, replyWindow)
	if len(got) != 1 {
		t.Fatalf("sim list got %d replies from 3 servers, want 1", len(got))
	}
	var list collection.SimlistReply
	if err := json.Unmarshal(got[0].Data, &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Components) != 1 {
		t.Fatalf("sim list = %+v, want bar-1", list.Components)
	}
	id := list.Components[0].ComponentID

	batch, _ := json.Marshal(collection.SimHitBatch{
		Serving: []string{id},
		Hits:    []collection.SimHit{{ComponentID: id, Protocol: "http", Path: "/", Status: 200, At: time.Now()}},
	})
	if err := c.nc.Publish(collection.SimHitSubject(ledgerOutpost), batch); err != nil {
		t.Fatal(err)
	}
	_ = c.nc.Flush()

	for i, s := range c.srvs {
		deadline := time.Now().Add(5 * time.Second)
		var st bus.SimStatus
		var ok bool
		for time.Now().Before(deadline) {
			if st, ok = s.SimStatus(ledgerOutpost); ok && st.Components[id].Count > 0 {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		if !ok || !st.Capabilities.NetAdmin || st.Components[id].Count != 1 {
			t.Fatalf("server %d registry = %+v (known %v), want the simulator with one hit", i, st, ok)
		}
	}
}

// waitForInterest waits until every server knows at least want subscriptions
// for subject: its own and its peers', carried over the routes.
func waitForInterest(t *testing.T, srvs []*bus.Server, subject string, want int) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		ready := true
		for _, s := range srvs {
			if s.Interest(subject) < want {
				ready = false
				break
			}
		}
		if ready {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	for i, s := range srvs {
		t.Logf("server %d knows %d subscriptions for %s", i, s.Interest(subject), subject)
	}
	t.Fatalf("the cluster never learned %d subscriptions for %s", want, subject)
}
