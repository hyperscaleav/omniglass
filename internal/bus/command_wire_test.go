package bus_test

import (
	"bufio"
	"context"
	"encoding/json"
	"github.com/hyperscaleav/omniglass/internal/outpost/identity/identitytest"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/bus"
	"github.com/hyperscaleav/omniglass/internal/busca"
	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/jackc/pgx/v5"
	"github.com/nats-io/nats.go"
)

// The actuation loop end to end (#815): an issued settleable command reaches
// its outpost over the per-outpost queue, actuates a real device over a real socket,
// the execution report stamps once, and the settle loop closes with a real
// observed value. Outpost isolation covers the queue exactly as it covers the
// worklist: outpost B pulling outpost A's queue is a permissions violation.

// wireDriverSpec is the line-protocol driver the loop actuates through.
const wireDriverSpec = `{
	"version": 1,
	"transport": "tcp",
	"inputs": [
		{"name": "host", "kind": "string", "required": true},
		{"name": "port", "kind": "number", "required": true}
	],
	"polls": [{
		"name": "status",
		"schedule": {"every": "30s"},
		"request": {"line": "GET INPUT"},
		"emits": [{"name": "video-input", "extract": {"regex": "^INPUT (\\S+)$"}}]
	}],
	"commands": [
		{"command_type": "set-input-fast", "request": {"line": "SET INPUT ${value}"}}
	]
}`

func TestCommandWireActuates(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test needs Postgres + nats-server")
	}
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("seed: %v", err)
	}
	all := scope.Set{All: true}

	// The device: a real line server recording what it is told.
	deviceLines := make(chan string, 4)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("device listen: %v", err)
	}
	defer func() { _ = ln.Close() }()
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer func() { _ = c.Close() }()
				line, err := bufio.NewReader(c).ReadString('\n')
				if err != nil {
					return
				}
				deviceLines <- strings.TrimRight(line, "\r\n")
				_, _ = c.Write([]byte("OK\r\n"))
			}(conn)
		}
	}()
	host, port, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatalf("device addr: %v", err)
	}

	// Two enrolled outposts, a component, and the driver attached with its
	// endpoint placed on outpost-a.
	for _, name := range []string{"outpost-a", "outpost-b"} {
		if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: name}, all, all); err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
	}
	tokenA, tokenB := "secret-a", "secret-b"
	if _, err := gw.SetEnrollmentToken(ctx, "", "outpost-a", hashHex(tokenA), all); err != nil {
		t.Fatalf("mint a: %v", err)
	}
	if _, err := gw.SetEnrollmentToken(ctx, "", "outpost-b", hashHex(tokenB), all); err != nil {
		t.Fatalf("mint b: %v", err)
	}
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "switcher-1"}, all, all, all, all, all); err != nil {
		t.Fatalf("create component: %v", err)
	}
	// A short-window twin of set-input, so the loop can wait out the window
	// (settlement is pending WITHIN the window by design) in test time.
	if _, err := gw.CreateCommandType(ctx, "", storage.CommandTypeSpec{
		Name: "set-input-fast", Label: "Set Input (fast)",
		SettleWindowSeconds: 1, TargetPropertyType: "video-input",
	}); err != nil {
		t.Fatalf("create command type: %v", err)
	}
	if _, err := gw.CreateDriver(ctx, "", storage.Driver{Name: "line-proto", Label: "Line Proto", Version: "1.0.0", Spec: []byte(wireDriverSpec)}); err != nil {
		t.Fatalf("create driver: %v", err)
	}
	comp, drv, outpostA := "switcher-1", "line-proto", "outpost-a"
	if _, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{
		Driver: &drv, Component: &comp, Outpost: &outpostA, Choice: storage.AnyOutpost,
		Inputs: map[string]string{"host": host, "port": port},
	}, all); err != nil {
		t.Fatalf("attach: %v", err)
	}

	// The issuing operator.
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
	defer conn.Close(ctx)
	var actor string
	if err := conn.QueryRow(ctx, `select user_id from person where username = 'root'`).Scan(&actor); err != nil {
		t.Fatalf("resolve actor: %v", err)
	}

	cmd, err := gw.IssueCommand(ctx, actor, "component", "switcher-1", "set-input-fast", "", json.RawMessage(`"hdmi-2"`), nil)
	if err != nil {
		t.Fatalf("issue: %v", err)
	}

	srv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1}, gw)
	if err != nil {
		t.Fatalf("start bus: %v", err)
	}
	defer srv.Shutdown()
	url := srv.ClientURL()

	// Outpost A pulls its queue, actuates the device, reports the outcome:
	// exactly what the run loop does, hand-rolled so each stage asserts.
	ncA, err := nats.Connect(url, busca.Trust(srv.CACert()),
		identitytest.Login(t, url, srv.CACert(), "outpost-a", tokenA),
		nats.CustomInboxPrefix(collection.InboxPrefix("outpost-a")),
	)
	if err != nil {
		t.Fatalf("outpost-a connect: %v", err)
	}
	defer ncA.Close()

	msg, err := ncA.Request(collection.CommandSubject("outpost-a"), nil, 3*time.Second)
	if err != nil {
		t.Fatalf("outpost-a command pull: %v", err)
	}
	var reply collection.CommandPullReply
	if err := json.Unmarshal(msg.Data, &reply); err != nil {
		t.Fatalf("decode queue: %v", err)
	}
	if len(reply.Commands) != 1 {
		t.Fatalf("queue = %+v, want the one command", reply.Commands)
	}
	d := reply.Commands[0]
	if d.ID != cmd.ID || d.Line != "SET INPUT hdmi-2" || d.Transport != "tcp" {
		t.Fatalf("delivery = %+v", d)
	}
	if d.EndpointID == "" {
		t.Fatalf("delivery carries no endpoint id; an outpost holding a session there actuates over it (#817)")
	}

	// Actuate over the real socket.
	exchanger := collection.NewLineExchanger()
	answer, err := exchanger.Exchange(ctx, d.Target, d.Line, 3*time.Second)
	if err != nil {
		t.Fatalf("actuate: %v", err)
	}
	if answer != "OK" {
		t.Fatalf("device answered %q", answer)
	}
	select {
	case got := <-deviceLines:
		if got != "SET INPUT hdmi-2" {
			t.Fatalf("device was told %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the device never heard the command")
	}

	// Report the execution; the row stamps once, and the server's word comes
	// after it has (#3303).
	st, _ := json.Marshal(collection.CommandStatus{ID: d.ID})
	ack, err := ncA.Request(collection.CommandStatusSubject("outpost-a"), st, 5*time.Second)
	if err != nil || string(ack.Data) != collection.AckOK {
		t.Fatalf("report: answer %v, %v; want %q", ack, err, collection.AckOK)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		var executed *time.Time
		if err := conn.QueryRow(ctx, `select executed_at from command where id = $1`, cmd.ID).Scan(&executed); err != nil {
			t.Fatalf("read executed_at: %v", err)
		}
		if executed != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the execution report never stamped")
		}
		time.Sleep(50 * time.Millisecond)
	}

	// The device now reports the input it was told: the observed value lands
	// (the poll path's write, hand-driven here: the component's own value
	// observed by the endpoint the command was dispatched over, what an
	// un-instanced dispatched command is judged on, ADR-2877) and the command
	// settles.
	if err := gw.InsertPropertySamples(ctx, storage.OutpostWriter("switcher-1", "tcp"), []storage.PropertySampleWrite{{
		OwnerKind: "component", OwnerID: "switcher-1", Key: "video-input", Instance: "",
		Value: "hdmi-2", Source: "tcp", TS: time.Now().UTC(),
	}}); err != nil {
		t.Fatalf("observed sample: %v", err)
	}
	// Past the window with the observed matching the intended, the loop closes.
	settleDeadline := time.Now().Add(5 * time.Second)
	for {
		verdict, err := gw.CommandSettlement(ctx, "component", "switcher-1", "set-input-fast", "")
		if err != nil {
			t.Fatalf("settlement: %v", err)
		}
		if string(verdict) == "settled" {
			break
		}
		if time.Now().After(settleDeadline) {
			t.Fatalf("verdict = %q, want settled", verdict)
		}
		time.Sleep(200 * time.Millisecond)
	}
	// The recorded outcome read the same observation the verdict did.
	var status string
	if err := conn.QueryRow(ctx, `select status from command where id = $1`, cmd.ID).Scan(&status); err != nil {
		t.Fatalf("read status: %v", err)
	}
	if status != "settled" {
		t.Fatalf("recorded status = %q, want settled, as the verdict says", status)
	}

	// Isolation: outpost B cannot pull outpost A's queue; the request dies inside
	// the denied publish, never reaching the responder.
	ncB, err := nats.Connect(url, busca.Trust(srv.CACert()),
		identitytest.Login(t, url, srv.CACert(), "outpost-b", tokenB),
		nats.CustomInboxPrefix(collection.InboxPrefix("outpost-b")),
	)
	if err != nil {
		t.Fatalf("outpost-b connect: %v", err)
	}
	defer ncB.Close()
	if _, err := ncB.Request(collection.CommandSubject("outpost-a"), nil, 700*time.Millisecond); err == nil {
		t.Fatal("outpost-b pulled outpost-a's command queue")
	}
}
