package bus_test

import (
	"context"
	"encoding/json"
	"github.com/hyperscaleav/omniglass/internal/outpost/identity/identitytest"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/nats-io/nats.go"

	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/bus"
	"github.com/hyperscaleav/omniglass/internal/busca"
	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// Command status as request and reply (#3303): an outpost's report is answered
// only after the server has recorded it, so a report lost on the way is sent
// again and recorded once. Real Postgres and real NATS.

const (
	statusOutpost = "outpost-status"
	statusToken   = "secret-status"
)

// statusRig is an enrolled outpost with one command dispatched to it: issued,
// then pulled, which is the dispatch, so a report for it has standing.
type statusRig struct {
	ctx   context.Context
	gw    *storage.PG
	conn  *pgx.Conn
	cmdID int64
}

func newStatusRig(t *testing.T) statusRig {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test needs Postgres + nats-server")
	}
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	t.Cleanup(gw.Close)
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("seed: %v", err)
	}
	all := scope.Set{All: true}
	if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: statusOutpost}, all, all); err != nil {
		t.Fatalf("create outpost: %v", err)
	}
	if _, err := gw.SetEnrollmentToken(ctx, "", statusOutpost, hashHex(statusToken), all); err != nil {
		t.Fatalf("mint token: %v", err)
	}
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "switcher-1"}, all, all, all, all, all); err != nil {
		t.Fatalf("create component: %v", err)
	}
	if _, err := gw.CreateCommandType(ctx, "", storage.CommandTypeSpec{
		Name: "set-input-fast", Label: "Set Input (fast)", SettleWindowSeconds: 1, TargetPropertyType: "video-input",
	}); err != nil {
		t.Fatalf("create command type: %v", err)
	}
	if _, err := gw.CreateDriver(ctx, "", storage.Driver{Name: "line-proto", Label: "Line Proto", Version: "1.0.0", Spec: []byte(wireDriverSpec)}); err != nil {
		t.Fatalf("create driver: %v", err)
	}
	comp, drv, op := "switcher-1", "line-proto", statusOutpost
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
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	var actor string
	if err := conn.QueryRow(ctx, `select user_id from person where username = 'root'`).Scan(&actor); err != nil {
		t.Fatalf("resolve actor: %v", err)
	}
	cmd, err := gw.IssueCommand(ctx, actor, "component", "switcher-1", "set-input-fast", "", json.RawMessage(`"hdmi-2"`), nil)
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	return statusRig{ctx: ctx, gw: gw, conn: conn, cmdID: cmd.ID}
}

// connect is the outpost's own connection to srv.
func (r statusRig) connect(t *testing.T, srv *bus.Server) *nats.Conn {
	t.Helper()
	nc, err := nats.Connect(srv.ClientURL(), busca.Trust(srv.CACert()), identitytest.Login(t, srv.ClientURL(), srv.CACert(), statusOutpost, statusToken),
		nats.CustomInboxPrefix(collection.InboxPrefix(statusOutpost)),
		nats.MaxReconnects(-1), nats.ReconnectWait(100*time.Millisecond))
	if err != nil {
		t.Fatalf("outpost connect: %v", err)
	}
	t.Cleanup(nc.Close)
	return nc
}

// dispatch pulls the outpost's command queue, which dispatches the command to it.
func (r statusRig) dispatch(t *testing.T, nc *nats.Conn) {
	t.Helper()
	msg, err := nc.Request(collection.CommandSubject(statusOutpost), nil, 5*time.Second)
	if err != nil {
		t.Fatalf("command pull: %v", err)
	}
	var reply collection.CommandPullReply
	if err := json.Unmarshal(msg.Data, &reply); err != nil || len(reply.Commands) != 1 || reply.Commands[0].ID != r.cmdID {
		t.Fatalf("pulled %s (%v), want the one command %d", msg.Data, err, r.cmdID)
	}
}

// reported reads the command's recorded report: whether it is stamped, and
// what error and reply it holds.
func (r statusRig) reported(t *testing.T) (stamped bool, execErr, reply string) {
	t.Helper()
	var e, rp *string
	var at *time.Time
	if err := r.conn.QueryRow(r.ctx, `select executed_at, exec_error, reply from command where id = $1`, r.cmdID).Scan(&at, &e, &rp); err != nil {
		t.Fatalf("read the command: %v", err)
	}
	if e != nil {
		execErr = *e
	}
	if rp != nil {
		reply = *rp
	}
	return at != nil, execErr, reply
}

// sendStatus is the outpost's report: a request on its status subject, and the
// server's word.
func sendStatus(nc *nats.Conn, id int64, execErr string, timeout time.Duration) (string, error) {
	b, _ := json.Marshal(collection.CommandStatus{ID: id, Error: execErr, Unanswered: new(bool)})
	reply, err := nc.Request(collection.CommandStatusSubject(statusOutpost), b, timeout)
	if err != nil {
		return "", err
	}
	return string(reply.Data), nil
}

// statusHook holds a recording at a chosen point, before or after its commit.
type statusHook struct {
	*storage.PG
	before func(ctx context.Context) error
	after  func(ctx context.Context)
}

func (s *statusHook) RecordCommandExecution(ctx context.Context, outpost string, id int64, execErr, reply string) error {
	if s.before != nil {
		if err := s.before(ctx); err != nil {
			return err
		}
	}
	err := s.PG.RecordCommandExecution(ctx, outpost, id, execErr, reply)
	if err == nil && s.after != nil {
		s.after(ctx)
	}
	return err
}

// The reply is the record's word: nothing answers while the recording is held
// before its commit, and the command is stamped by the time it arrives.
func TestACommandStatusIsAckedOnlyAfterItIsRecorded(t *testing.T) {
	r := newStatusRig(t)
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	store := &statusHook{PG: r.gw, before: func(ctx context.Context) error {
		once.Do(func() { close(entered) })
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}}
	srv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1}, store)
	if err != nil {
		t.Fatalf("start bus: %v", err)
	}
	defer srv.Shutdown()
	nc := r.connect(t, srv)
	r.dispatch(t, nc)

	type answer struct {
		word string
		err  error
	}
	got := make(chan answer, 1)
	go func() {
		w, err := sendStatus(nc, r.cmdID, "", 10*time.Second)
		got <- answer{w, err}
	}()
	<-entered
	select {
	case a := <-got:
		t.Fatalf("answered %q (%v) before the report was recorded", a.word, a.err)
	case <-time.After(400 * time.Millisecond):
	}
	if stamped, _, _ := r.reported(t); stamped {
		t.Fatal("the command was stamped while the recording was held")
	}
	close(release)
	a := <-got
	if a.err != nil || a.word != collection.AckOK {
		t.Fatalf("answer %q, %v; want %q", a.word, a.err, collection.AckOK)
	}
	if stamped, _, _ := r.reported(t); !stamped {
		t.Fatal("answered before the command was stamped")
	}
}

// A report sent again after it was recorded is acked and changes nothing: the
// first recording stands, the copy's different error is not written over it.
func TestADuplicateCommandStatusChangesNothing(t *testing.T) {
	r := newStatusRig(t)
	srv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1}, r.gw)
	if err != nil {
		t.Fatalf("start bus: %v", err)
	}
	defer srv.Shutdown()
	nc := r.connect(t, srv)
	r.dispatch(t, nc)

	if w, err := sendStatus(nc, r.cmdID, "device said no", 5*time.Second); err != nil || w != collection.AckOK {
		t.Fatalf("first report: %q, %v", w, err)
	}
	if w, err := sendStatus(nc, r.cmdID, "", 5*time.Second); err != nil || w != collection.AckOK {
		t.Fatalf("a copy of the report: %q, %v; want it acked, so the outpost stops sending it", w, err)
	}
	if stamped, e, _ := r.reported(t); !stamped || e != "device said no" {
		t.Fatalf("stamped=%v error=%q, want the first report's", stamped, e)
	}
}

// A report the server cannot read is refused for good, not retried.
func TestAnUnreadableCommandStatusIsRefused(t *testing.T) {
	r := newStatusRig(t)
	srv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1}, r.gw)
	if err != nil {
		t.Fatalf("start bus: %v", err)
	}
	defer srv.Shutdown()
	nc := r.connect(t, srv)
	reply, err := nc.Request(collection.CommandStatusSubject(statusOutpost), []byte("{not json"), 5*time.Second)
	if err != nil || string(reply.Data) != collection.AckRefused {
		t.Fatalf("answer %v, %v; want %q", reply, err, collection.AckRefused)
	}
}

// A store that fails the recording is answered retry, never ok: the report is
// not recorded, and the outpost must send it again.
func TestACommandStatusThatCouldNotBeRecordedIsAnsweredRetry(t *testing.T) {
	r := newStatusRig(t)
	fail := true
	var mu sync.Mutex
	store := &statusHook{PG: r.gw, before: func(context.Context) error {
		mu.Lock()
		defer mu.Unlock()
		if fail {
			return context.DeadlineExceeded
		}
		return nil
	}}
	srv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1}, store)
	if err != nil {
		t.Fatalf("start bus: %v", err)
	}
	defer srv.Shutdown()
	nc := r.connect(t, srv)
	r.dispatch(t, nc)
	if w, err := sendStatus(nc, r.cmdID, "", 5*time.Second); err != nil || w != collection.AckRetry {
		t.Fatalf("with the store failing: %q, %v; want %q", w, err, collection.AckRetry)
	}
	mu.Lock()
	fail = false
	mu.Unlock()
	if w, err := sendStatus(nc, r.cmdID, "", 5*time.Second); err != nil || w != collection.AckOK {
		t.Fatalf("sent again: %q, %v; want %q", w, err, collection.AckOK)
	}
	if stamped, _, _ := r.reported(t); !stamped {
		t.Fatal("the report sent again was not recorded")
	}
}
