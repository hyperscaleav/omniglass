package storage_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

const relaySchema = `{"type": "object", "required": ["relay"], "properties": {"relay": {"type": "integer", "minimum": 1}}}`

// A command type that acts on one instance declares the param carrying it
// (ADR-2877 point 9), and every write path holds the declaration to the
// params_schema it sits beside: the create, the patch (on the merged row, so
// a schema patch that drops the param is refused too) and the seed upsert.
func TestCommandTypeInstanceParam(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, storagetest.NewDSN(t))
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}

	ct, err := gw.CreateCommandType(ctx, "", storage.CommandTypeSpec{
		Name: "relay-pulse", ParamsSchema: []byte(relaySchema), InstanceParam: "relay",
	})
	if err != nil {
		t.Fatalf("create with a declared instance param: %v", err)
	}
	if ct.InstanceParam != "relay" {
		t.Fatalf("instance_param = %q, want relay", ct.InstanceParam)
	}

	_, err = gw.CreateCommandType(ctx, "", storage.CommandTypeSpec{
		Name: "relay-latch", ParamsSchema: []byte(relaySchema), InstanceParam: "channel",
	})
	if !errors.Is(err, storage.ErrCommandTypeInvalid) || !strings.Contains(err.Error(), `instance_param "channel" is not a param`) {
		t.Fatalf("create naming a param the type lacks: err = %v, want the refusal naming it", err)
	}

	other := `{"type": "object", "required": ["port"], "properties": {"port": {"type": "string"}}}`
	_, err = gw.UpdateCommandType(ctx, "", "relay-pulse", storage.CommandTypePatch{ParamsSchema: []byte(other)})
	if !errors.Is(err, storage.ErrCommandTypeInvalid) || !strings.Contains(err.Error(), `instance_param "relay" is not a param`) {
		t.Fatalf("patching away the declared param: err = %v, want the refusal naming it", err)
	}
	missing := "port"
	_, err = gw.UpdateCommandType(ctx, "", "relay-pulse", storage.CommandTypePatch{InstanceParam: &missing})
	if !errors.Is(err, storage.ErrCommandTypeInvalid) {
		t.Fatalf("patching in a param the schema lacks: err = %v, want refused", err)
	}
	moved, err := gw.UpdateCommandType(ctx, "", "relay-pulse", storage.CommandTypePatch{ParamsSchema: []byte(other), InstanceParam: &missing})
	if err != nil || moved.InstanceParam != "port" {
		t.Fatalf("patching schema and param together = %+v (%v), want instance_param port", moved, err)
	}
	clear := ""
	cleared, err := gw.UpdateCommandType(ctx, "", "relay-pulse", storage.CommandTypePatch{InstanceParam: &clear})
	if err != nil || cleared.InstanceParam != "" {
		t.Fatalf("clearing the param = %+v (%v), want none", cleared, err)
	}

	err = gw.UpsertCommandType(ctx, storage.CommandType{Name: "relay-seeded", Official: true, InstanceParam: "relay"})
	if !errors.Is(err, storage.ErrCommandTypeInvalid) || !strings.Contains(err.Error(), "relay-seeded") {
		t.Fatalf("seeding a param with no schema: err = %v, want the refusal naming the row", err)
	}
}

// An issue of a command type that declares its instance param records the
// command, its caused event and its intended value at the instance the param
// names (ADR-2877 point 9): relay 3 is instance "3". The param is the one way
// to name it, so an issue naming an instance beside it is refused, as is one
// whose param names no instance, and neither records anything.
func TestIssuingAnInstanceCommandRecordsItsIntentAtTheNamedInstance(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	all := scope.Set{All: true}
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "relay-box"}, all, all, all, all, all); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreatePropertyType(ctx, "", storage.PropertyTypeSpec{Name: "relay-state", DataType: "string",
		Validation: []byte(`{"enum": ["on", "off"]}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateCommandType(ctx, "", storage.CommandTypeSpec{
		Name: "relay-set", ParamsSchema: []byte(relaySchema), InstanceParam: "relay",
		TargetPropertyType: "relay-state", SettleWindowSeconds: 30,
	}); err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	_, hash, prefix, err := auth.NewBearerToken()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gw.BootstrapOwner(ctx, storage.OwnerSpec{Username: "root", SecretHash: hash, Prefix: prefix}); err != nil {
		t.Fatal(err)
	}
	var actor string
	if err := conn.QueryRow(ctx, `select user_id from person where username = 'root'`).Scan(&actor); err != nil {
		t.Fatal(err)
	}

	cmd, err := gw.IssueCommand(ctx, actor, "component", "relay-box", "relay-set", "", json.RawMessage(`"off"`), json.RawMessage(`{"relay": 3}`))
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	if cmd.Instance != "3" {
		t.Fatalf("issued instance = %q, want 3, the relay param", cmd.Instance)
	}
	var cmdAt, eventAt, intendedAt, intended string
	if err := conn.QueryRow(ctx, `select c.instance, e.instance, p.instance, p.value #>> '{}'
		from command c join event e on e.id = c.caused_event_id join property p on p.command_id = c.id
		where c.id = $1`, cmd.ID).Scan(&cmdAt, &eventAt, &intendedAt, &intended); err != nil {
		t.Fatalf("read the issue: %v", err)
	}
	if cmdAt != "3" || eventAt != "3" || intendedAt != "3" || intended != "off" {
		t.Fatalf("command at %q, caused event at %q, intended %q at %q; want all at instance 3, intending off", cmdAt, eventAt, intended, intendedAt)
	}

	count := func() int {
		var n int
		if err := conn.QueryRow(ctx, `select count(*) from command`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := count()
	_, err = gw.IssueCommand(ctx, actor, "component", "relay-box", "relay-set", "3", json.RawMessage(`"on"`), json.RawMessage(`{"relay": 3}`))
	if !errors.Is(err, storage.ErrCommandInstanceNamedTwice) || !strings.Contains(err.Error(), `"relay"`) {
		t.Fatalf("an instance beside the param: err = %v, want refused naming the param", err)
	}
	_, err = gw.IssueCommand(ctx, actor, "component", "relay-box", "relay-set", "", json.RawMessage(`"on"`), json.RawMessage(`{}`))
	if !errors.Is(err, storage.ErrCommandParamsInvalid) {
		t.Fatalf("no relay param: err = %v, want a params refusal", err)
	}
	if after := count(); after != before {
		t.Fatalf("refused issues recorded %d commands", after-before)
	}
}
