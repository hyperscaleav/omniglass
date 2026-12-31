package outpost

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/hyperscaleav/omniglass/internal/outpost/identity/identitytest"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/bus"
	"github.com/hyperscaleav/omniglass/internal/busca"
	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/jackc/pgx/v5"
	"github.com/nats-io/nats.go"
	"google.golang.org/protobuf/proto"
)

// HARig is an outpost's spool over several servers sharing one bus and one
// database (#3300, #3303): the enrolled outpost edge-1 holding the poll task
// t-1, its real spool shipping each batch as a request, and servers a test can
// hold at a point in a landing or kill. Hooks name a server by its index.
type HARig struct {
	Ctx  context.Context
	Conn *pgx.Conn

	f     spoolFixture
	srvs  []*bus.Server
	spool *telemetrySpool
	nc    *nats.Conn

	mu       sync.Mutex
	before   func(server int, seq uint64) error
	after    func(server int, seq uint64, landed bool)
	beforeSt func(server int) error
	landed   []uint64
	cmdID    int64
}

// haStore is one server's store: the shared database, with the rig's hooks
// on the landing and on the recording of a command's report.
type haStore struct {
	*storage.PG
	idx int
	rig *HARig
}

func (s *haStore) LandBatch(ctx context.Context, b storage.IngestBatch) (storage.LandResult, error) {
	var seq uint64
	if b.Ledger != nil {
		seq = b.Ledger.Seq
	}
	s.rig.mu.Lock()
	before := s.rig.before
	s.rig.mu.Unlock()
	if before != nil {
		if err := before(s.idx, seq); err != nil {
			return storage.LandResult{}, err
		}
	}
	res, err := s.PG.LandBatch(ctx, b)
	if err != nil {
		return res, err
	}
	s.rig.mu.Lock()
	if res.Landed && seq != 0 {
		s.rig.landed = append(s.rig.landed, seq)
	}
	after := s.rig.after
	s.rig.mu.Unlock()
	if after != nil {
		after(s.idx, seq, res.Landed)
	}
	return res, nil
}

func (s *haStore) RecordCommandExecution(ctx context.Context, outpost string, id int64, execErr, reply string) error {
	s.rig.mu.Lock()
	before := s.rig.beforeSt
	s.rig.mu.Unlock()
	if before != nil {
		if err := before(s.idx); err != nil {
			return err
		}
	}
	return s.PG.RecordCommandExecution(ctx, outpost, id, execErr, reply)
}

// NewHARig starts servers bus members, clustered when there are more than
// one, each landing at most pool batches at once, and connects the outpost's
// spool through the first. Its spool retries on the production backoff,
// shortened tenfold.
func NewHARig(t *testing.T, servers, pool int) *HARig {
	t.Helper()
	f := newSpoolDB(t)
	r := &HARig{Ctx: f.ctx, Conn: f.conn, f: f}
	ports := haRoutePorts(t, servers)
	var routes []string
	for _, p := range ports {
		routes = append(routes, fmt.Sprintf("127.0.0.1:%d", p))
	}
	name := "og-ha-" + collection.NewBatchID() // a cluster of its own: parallel rigs never route to each other
	r.srvs = make([]*bus.Server, servers)
	errs := make([]error, servers)
	ca, err := busca.New(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := range servers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cfg := bus.Config{Host: "127.0.0.1", Port: -1, CA: ca, StoreDir: t.TempDir(), DBPoolSize: pool + 1}
			if servers > 1 {
				cfg.NodeName = fmt.Sprintf("node-%d", i)
				cfg.Cluster = bus.ClusterConfig{Name: name, Host: "127.0.0.1", Port: ports[i], Routes: routes, Secret: name}
			}
			r.srvs[i], errs[i] = bus.New(cfg, &haStore{PG: f.gw, idx: i, rig: r})
		}()
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			for _, s := range r.srvs {
				if s != nil {
					s.Shutdown()
				}
			}
			t.Fatalf("start server %d: %v", i, err)
		}
	}
	t.Cleanup(func() {
		for _, s := range r.srvs {
			s.Shutdown()
		}
	})
	r.nc = r.connect(t, 0)
	r.waitDiscovered(t, servers-1)
	r.spool = newTelemetrySpool(collection.TelemetrySubject("edge-1"), "edge-1", requestPublish(r.nc, ""))
	r.spool.backoff = func(attempt int) time.Duration { return collection.AckBackoff(attempt, 0.5) / 10 }
	// A request the queue group routed to a server that then died is not
	// answered, and the outpost's own connection is up: it waits this long.
	r.spool.ackTimeout = 2 * time.Second
	return r
}

// waitDiscovered waits until the outpost's connection has learned n other
// servers from the cluster's gossip, so a server's death leaves it one to
// reconnect to. A server's boot does not wait for the cluster to form, so an
// outpost that connects at once may know no peer yet.
func (r *HARig) waitDiscovered(t *testing.T, n int) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for len(r.nc.DiscoveredServers()) < n {
		if time.Now().After(deadline) {
			t.Fatalf("the outpost learned %v, want %d other servers", r.nc.DiscoveredServers(), n)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// connect is the outpost's connection through server i, which reconnects to
// any other server it learned from the cluster.
func (r *HARig) connect(t *testing.T, i int) *nats.Conn {
	t.Helper()
	nc, err := nats.Connect(r.srvs[i].ClientURL(), busca.Trust(r.srvs[i].CACert()), identitytest.Login(t, r.srvs[i].ClientURL(), r.srvs[i].CACert(), "edge-1", "token-1"),
		nats.CustomInboxPrefix(collection.InboxPrefix("edge-1")),
		nats.MaxReconnects(-1), nats.ReconnectWait(20*time.Millisecond), nats.ReconnectBufSize(-1))
	if err != nil {
		t.Fatalf("connect as the outpost: %v", err)
	}
	t.Cleanup(nc.Close)
	return nc
}

func haRoutePorts(t *testing.T, n int) []int {
	t.Helper()
	ports := make([]int, n)
	for i := range ports {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		ports[i] = l.Addr().(*net.TCPAddr).Port
		_ = l.Close()
	}
	return ports
}

// SetBefore sets what runs as server i begins landing the batch of ledger
// seq (0 for a batch with none), before its transaction: it may block, and an
// error it returns fails the landing with nothing written.
func (r *HARig) SetBefore(f func(server int, seq uint64) error) {
	r.mu.Lock()
	r.before = f
	r.mu.Unlock()
}

// SetAfter sets what runs once server i's landing of seq has committed (landed
// is false for a copy the receipt held to a no-op), before the server answers.
func (r *HARig) SetAfter(f func(server int, seq uint64, landed bool)) {
	r.mu.Lock()
	r.after = f
	r.mu.Unlock()
}

// SetBeforeStatus sets what runs as server i begins recording a command's report.
func (r *HARig) SetBeforeStatus(f func(server int) error) {
	r.mu.Lock()
	r.beforeSt = f
	r.mu.Unlock()
}

// Kill takes server i down as a dying process does.
func (r *HARig) Kill(i int) { r.srvs[i].Abort() }

// Landed is the ledger seq of each batch as it committed, in commit order.
func (r *HARig) Landed() []uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]uint64(nil), r.landed...)
}

// Busy is how many requests server i answered busy.
func (r *HARig) Busy(i int) int64 { return r.srvs[i].IngestBusy() }

// SendLog queues one self-log batch.
func (r *HARig) SendLog(t *testing.T, message string) {
	t.Helper()
	if err := r.spool.send(selfLog(message)); err != nil {
		t.Fatalf("send %q: %v", message, err)
	}
}

// Tick queues one tick of t-1, one tcp-connect-time sample of value at ts.
func (r *HARig) Tick(t *testing.T, value float64, ts time.Time) {
	t.Helper()
	if err := r.spool.add(groupFor("t-1", []collection.Sample{{Name: "tcp-connect-time", Value: value, TS: ts}})); err != nil {
		t.Fatalf("add the sample: %v", err)
	}
	r.spool.flush()
}

// Pending is the batches the spool still holds.
func (r *HARig) Pending() int { return r.spool.pending() }

// WaitPending waits until the spool holds no more than n batches.
func (r *HARig) WaitPending(t *testing.T, n int, within time.Duration) {
	t.Helper()
	deadline := time.Now().Add(within)
	for r.spool.pending() > n {
		if time.Now().After(deadline) {
			t.Fatalf("the spool still holds %d batches, want %d or fewer", r.spool.pending(), n)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Count runs a count query.
func (r *HARig) Count(t *testing.T, query string, args ...any) int {
	t.Helper()
	var n int
	if err := r.Conn.QueryRow(r.Ctx, query, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return n
}

// Hold sends a batch of its own, as a second sender on the outpost's
// credential, under id, and returns what the server answered once it did. A
// test holds a landing slot with it by blocking SetBefore on its seq 0.
func (r *HARig) Hold(t *testing.T, id, message string) <-chan string {
	t.Helper()
	nc := r.connect(t, 0)
	b, err := proto.Marshal(selfLog(message))
	if err != nil {
		t.Fatal(err)
	}
	msg := nats.NewMsg(collection.TelemetrySubject("edge-1"))
	msg.Data = b
	msg.Header.Set("Nats-Msg-Id", id)
	out := make(chan string, 1)
	go func() {
		reply, err := nc.RequestMsg(msg, 30*time.Second)
		if err != nil {
			out <- err.Error()
			return
		}
		out <- string(reply.Data)
	}()
	return out
}

// WithCommand dispatches one command to edge-1 for the report tests: a
// component, a driver and endpoint on edge-1, a command issued and then
// pulled, which is the dispatch.
func (r *HARig) WithCommand(t *testing.T) {
	t.Helper()
	ctx, gw := r.Ctx, r.f.gw
	all := scope.Set{All: true}
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "switcher-1"}, all, all, all, all, all); err != nil {
		t.Fatalf("create component: %v", err)
	}
	if _, err := gw.CreateCommandType(ctx, "", storage.CommandTypeSpec{
		Name: "set-input-fast", Label: "Set Input (fast)", SettleWindowSeconds: 1, TargetPropertyType: "video-input",
	}); err != nil {
		t.Fatalf("create command type: %v", err)
	}
	const spec = `{"version": 1, "transport": "tcp",
		"inputs": [{"name": "host", "kind": "string", "required": true}, {"name": "port", "kind": "number", "required": true}],
		"polls": [{"name": "status", "schedule": {"every": "30s"}, "request": {"line": "GET INPUT"},
			"emits": [{"name": "video-input", "extract": {"regex": "^INPUT (\\S+)$"}}]}],
		"commands": [{"command_type": "set-input-fast", "request": {"line": "SET INPUT ${value}"}}]}`
	if _, err := gw.CreateDriver(ctx, "", storage.Driver{Name: "line-proto", Label: "Line Proto", Version: "1.0.0", Spec: []byte(spec)}); err != nil {
		t.Fatalf("create driver: %v", err)
	}
	comp, drv, op := "switcher-1", "line-proto", "edge-1"
	if _, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{
		Driver: &drv, Component: &comp, Outpost: &op, Choice: storage.AnyOutpost, Inputs: map[string]string{"host": "127.0.0.1", "port": "1"},
	}, all); err != nil {
		t.Fatalf("attach: %v", err)
	}
	_, hash, prefix, err := auth.NewBearerToken()
	if err != nil {
		t.Fatalf("mint owner: %v", err)
	}
	if _, err := gw.BootstrapOwner(ctx, storage.OwnerSpec{Username: "root", SecretHash: hash, Prefix: prefix}); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	var actor string
	if err := r.Conn.QueryRow(ctx, `select user_id from person where username = 'root'`).Scan(&actor); err != nil {
		t.Fatalf("resolve actor: %v", err)
	}
	cmd, err := gw.IssueCommand(ctx, actor, "component", "switcher-1", "set-input-fast", "", json.RawMessage(`"hdmi-2"`), nil)
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	r.cmdID = cmd.ID
	if _, err := r.nc.Request(collection.CommandSubject("edge-1"), nil, 5*time.Second); err != nil {
		t.Fatalf("command pull: %v", err)
	}
}

// ReportStatus is the outpost's report of the command's outcome, sent as the
// run loop sends it: a request, sent again until a server records it.
func (r *HARig) ReportStatus(execErr string) error {
	b, _ := json.Marshal(collection.CommandStatus{ID: r.cmdID, Error: execErr, Unanswered: new(bool)})
	return reportCommandStatus(r.Ctx, r.nc, "edge-1", b, 2*time.Second, func() float64 { return 0.5 })
}

// CommandStamp is whether the command is stamped executed, and its recorded
// error.
func (r *HARig) CommandStamp(t *testing.T) (stamped bool, execErr string) {
	t.Helper()
	var e *string
	var at *time.Time
	if err := r.Conn.QueryRow(r.Ctx, `select executed_at, exec_error from command where id = $1`, r.cmdID).Scan(&at, &e); err != nil {
		t.Fatalf("read the command: %v", err)
	}
	if e != nil {
		execErr = *e
	}
	return at != nil, execErr
}
