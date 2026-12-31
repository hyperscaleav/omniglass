package bus_test

import (
	"context"
	"encoding/json"
	"github.com/hyperscaleav/omniglass/internal/outpost/identity/identitytest"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/nats-io/nats.go"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/bus"
	"github.com/hyperscaleav/omniglass/internal/busca"
	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	ogv1 "github.com/hyperscaleav/omniglass/proto/og/v1"
)

// relaySwitchSpec switches one relay over http, the relay a param of the
// command, and reads nothing: another endpoint reads the relays.
const relaySwitchSpec = `{"version": 1, "transport": "http",
	"inputs": [{"name": "host", "kind": "string", "required": true}, {"name": "port", "kind": "number", "default": "80"}],
	"polls": [{"name": "identity", "schedule": {"every": "5m"}, "request": {"path": "/relay.json"},
		"emits": [{"name": "model-number", "extract": {"jsonpath": "model"}}]}],
	"commands": [{"command_type": "relay-set",
		"request": {"method": "POST", "path": "/relays/state", "body": {"relay": "${arg.relay}", "state": "${value}"}}}]}`

// relayReadSpec reads relays 2 and 3 over a line protocol, each a static
// instance of relay-state (#1252), and switches nothing.
const relayReadSpec = `{"version": 1, "transport": "tcp",
	"inputs": [{"name": "host", "kind": "string", "required": true}, {"name": "port", "kind": "number", "default": "4998"}],
	"polls": [{"name": "status", "schedule": {"every": "30s"}, "request": {"line": "GET RELAYS"},
		"emits": [{"name": "relay-state[2]", "extract": {"regex": "^R2 (\\S+)"}},
			{"name": "relay-state[3]", "extract": {"regex": "R3 (\\S+)$"}}]}]}`

// TestAnInstanceCommandSettlesOnItsInstanceFromAnotherEndpoint (#2890,
// ADR-2877 point 9): a command whose type carries its instance in a param is
// switched over the endpoint whose driver binds it (http) and settles on the
// named instance's observation from whichever endpoint reads it (tcp here,
// snmp on the PDU), through the real bus: an outpost pulls the command and
// reports it executed, and the reading endpoint's telemetry settles it. Relay
// 2 reporting the intended value is another instance and leaves it issued;
// relay 3 reporting it settles it.
func TestAnInstanceCommandSettlesOnItsInstanceFromAnotherEndpoint(t *testing.T) {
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
	if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: "outpost-a"}, all, all); err != nil {
		t.Fatal(err)
	}
	token := "secret-a"
	if _, err := gw.SetEnrollmentToken(ctx, "", "outpost-a", hashHex(token), all); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "relay-box"}, all, all, all, all, all); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreatePropertyType(ctx, "", storage.PropertyTypeSpec{Name: "relay-state", DataType: "string",
		Validation: []byte(`{"enum": ["on", "off"]}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateCommandType(ctx, "", storage.CommandTypeSpec{
		Name:          "relay-set",
		ParamsSchema:  []byte(`{"type": "object", "required": ["relay"], "properties": {"relay": {"type": "integer", "minimum": 1}}}`),
		InstanceParam: "relay", TargetPropertyType: "relay-state", SettleWindowSeconds: 30,
	}); err != nil {
		t.Fatalf("create command type: %v", err)
	}
	comp, outpost := "relay-box", "outpost-a"
	for _, d := range []struct{ name, spec, host string }{
		{"relay-switch", relaySwitchSpec, "10.20.4.70"},
		{"relay-read", relayReadSpec, "10.20.4.70"},
	} {
		if _, err := gw.CreateDriver(ctx, "", storage.Driver{Name: d.name, Label: d.name, Version: "1.0.0", Spec: []byte(d.spec)}); err != nil {
			t.Fatalf("create driver %s: %v", d.name, err)
		}
		drv := d.name
		if _, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Driver: &drv, Component: &comp, Outpost: &outpost, Choice: storage.AnyOutpost,
			Inputs: map[string]string{"host": d.host}}, all); err != nil {
			t.Fatalf("attach %s: %v", d.name, err)
		}
	}
	_, hash, prefix, err := auth.NewBearerToken()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gw.BootstrapOwner(ctx, storage.OwnerSpec{Username: "root", SecretHash: hash, Prefix: prefix}); err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	var actor, readTask string
	if err := conn.QueryRow(ctx, `select user_id from person where username = 'root'`).Scan(&actor); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRow(ctx, `select t.id from task t join endpoint e on e.id = t.endpoint_id where e.name = 'tcp'`).Scan(&readTask); err != nil {
		t.Fatalf("the reading endpoint's task: %v", err)
	}

	cmd, err := gw.IssueCommand(ctx, actor, "component", "relay-box", "relay-set", "", json.RawMessage(`"off"`), json.RawMessage(`{"relay": 3}`))
	if err != nil {
		t.Fatalf("issue: %v", err)
	}

	srv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1}, gw)
	if err != nil {
		t.Fatalf("start bus: %v", err)
	}
	defer srv.Shutdown()
	nc, err := nats.Connect(srv.ClientURL(), busca.Trust(srv.CACert()), identitytest.Login(t, srv.ClientURL(), srv.CACert(), "outpost-a", token),
		nats.CustomInboxPrefix(collection.InboxPrefix("outpost-a")))
	if err != nil {
		t.Fatalf("connect outpost: %v", err)
	}
	defer nc.Close()

	// The switch: the outpost pulls the command over the http endpoint, the
	// one whose driver binds it, rendered for relay 3, and reports it run.
	msg, err := nc.Request(collection.CommandSubject("outpost-a"), nil, 3*time.Second)
	if err != nil {
		t.Fatalf("command pull: %v", err)
	}
	var pulled collection.CommandPullReply
	if err := json.Unmarshal(msg.Data, &pulled); err != nil {
		t.Fatal(err)
	}
	if len(pulled.Commands) != 1 || pulled.Commands[0].ID != cmd.ID || pulled.Commands[0].Transport != "http" {
		t.Fatalf("queue = %+v, want command %d over http", pulled.Commands, cmd.ID)
	}
	st, _ := json.Marshal(collection.CommandStatus{ID: cmd.ID})
	if ack, err := nc.Request(collection.CommandStatusSubject("outpost-a"), st, 5*time.Second); err != nil || string(ack.Data) != collection.AckOK {
		t.Fatalf("report: answer %v, %v; want %q", ack, err, collection.AckOK)
	}
	status := func() (string, *time.Time) {
		var s string
		var executed *time.Time
		if err := conn.QueryRow(ctx, `select status, executed_at from command where id = $1`, cmd.ID).Scan(&s, &executed); err != nil {
			t.Fatal(err)
		}
		return s, executed
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, executed := status(); executed != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the execution report never stamped")
		}
		time.Sleep(50 * time.Millisecond)
	}

	// The read: the tcp endpoint's poll reports the relays.
	read := func(instance string) {
		t.Helper()
		publishEvent(t, nc, "outpost-a", &ogv1.TelemetryBatch{
			OutpostId: "outpost-a",
			Groups: []*ogv1.TaskGroup{{
				TaskId: readTask, Ts: timestamppb.New(time.Now().UTC()),
				Properties: []*ogv1.PropertySample{{Name: "relay-state", Instance: instance, ValueJson: `"off"`}},
			}},
		})
		waitProperty(t, ctx, gw, "relay-box", "relay-state", instance, func(p *storage.PropertySample) bool { return p != nil })
	}
	read("2")
	if s, _ := status(); s != "issued" {
		t.Fatalf("after relay 2 read off: status = %q, want issued (another instance)", s)
	}
	read("3")
	deadline = time.Now().Add(5 * time.Second)
	for {
		s, _ := status()
		if s == "settled" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("after relay 3 read off over tcp: status = %q, want settled", s)
		}
		time.Sleep(50 * time.Millisecond)
	}
	var by, observed string
	if err := conn.QueryRow(ctx, `select settled_by, observed_value::text from command where id = $1`, cmd.ID).Scan(&by, &observed); err != nil {
		t.Fatal(err)
	}
	if by != "observation" || observed != `"off"` {
		t.Fatalf("settled by %q on %s, want the observation of off", by, observed)
	}
}
