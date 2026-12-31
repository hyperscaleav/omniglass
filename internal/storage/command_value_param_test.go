package storage_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

const relayStateSchema = `{"type": "object", "required": ["relay", "state"],
	"properties": {"relay": {"type": "integer", "minimum": 1}, "state": {"type": "string", "enum": ["on", "off"]}}}`

// A command type whose intended value is one of its params declares that
// param (#2891, the architect's ruling of 2026-11-29), and every write path
// holds the declaration to the params_schema and the target beside it: the
// create, the patch (on the merged row, so a target or schema patch the param
// no longer fits is refused too) and the seed upsert.
func TestCommandTypeValueParam(t *testing.T) {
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
	for _, p := range []storage.PropertyTypeSpec{
		{Name: "relay-state", DataType: "string", Validation: []byte(`{"enum": ["on", "off"]}`)},
		{Name: "relay-mode", DataType: "string", Validation: []byte(`{"enum": ["latch", "pulse"]}`)},
	} {
		if _, err := gw.CreatePropertyType(ctx, "", p); err != nil {
			t.Fatal(err)
		}
	}

	ct, err := gw.CreateCommandType(ctx, "", storage.CommandTypeSpec{
		Name: "relay-set", ParamsSchema: []byte(relayStateSchema), InstanceParam: "relay", ValueParam: "state",
		TargetPropertyType: "relay-state", SettleWindowSeconds: 30,
	})
	if err != nil {
		t.Fatalf("create with a declared value param: %v", err)
	}
	if ct.ValueParam != "state" {
		t.Fatalf("value_param = %q, want state", ct.ValueParam)
	}
	if got, err := gw.GetCommandType(ctx, "relay-set"); err != nil || got.ValueParam != "state" {
		t.Fatalf("read back = %+v (%v), want value_param state", got, err)
	}

	for _, tc := range []struct {
		name    string
		spec    storage.CommandTypeSpec
		refused string
	}{
		{"no target", storage.CommandTypeSpec{Name: "relay-a", ParamsSchema: []byte(relayStateSchema), ValueParam: "state"}, `value_param "state" needs a target`},
		{"a param the type lacks", storage.CommandTypeSpec{Name: "relay-b", ParamsSchema: []byte(relayStateSchema), ValueParam: "mode",
			TargetPropertyType: "relay-state"}, `value_param "mode" is not a param`},
		{"values the target refuses", storage.CommandTypeSpec{Name: "relay-c", ParamsSchema: []byte(relayStateSchema), ValueParam: "state",
			TargetPropertyType: "relay-mode"}, `may carry "on", which the target refuses`},
	} {
		_, err := gw.CreateCommandType(ctx, "", tc.spec)
		if !errors.Is(err, storage.ErrCommandTypeInvalid) || !strings.Contains(err.Error(), tc.refused) {
			t.Errorf("create, %s: err = %v, want the refusal %q", tc.name, err, tc.refused)
		}
	}

	retarget := "relay-mode"
	_, err = gw.UpdateCommandType(ctx, "", "relay-set", storage.CommandTypePatch{TargetPropertyType: &retarget})
	if !errors.Is(err, storage.ErrCommandTypeInvalid) || !strings.Contains(err.Error(), `which the target refuses`) {
		t.Fatalf("retargeting to a key the param does not fit: err = %v, want refused", err)
	}
	untargeted := ""
	_, err = gw.UpdateCommandType(ctx, "", "relay-set", storage.CommandTypePatch{TargetPropertyType: &untargeted})
	if !errors.Is(err, storage.ErrCommandTypeInvalid) || !strings.Contains(err.Error(), `needs a target`) {
		t.Fatalf("clearing the target under the param: err = %v, want refused", err)
	}
	dropped := `{"type": "object", "required": ["relay"], "properties": {"relay": {"type": "integer"}}}`
	_, err = gw.UpdateCommandType(ctx, "", "relay-set", storage.CommandTypePatch{ParamsSchema: []byte(dropped)})
	if !errors.Is(err, storage.ErrCommandTypeInvalid) || !strings.Contains(err.Error(), `value_param "state" is not a param`) {
		t.Fatalf("patching away the declared param: err = %v, want refused", err)
	}
	if got, _ := gw.GetCommandType(ctx, "relay-set"); got == nil || got.TargetPropertyType != "relay-state" || got.ValueParam != "state" {
		t.Fatalf("after the refused patches: %+v, want it unchanged", got)
	}
	clear := ""
	cleared, err := gw.UpdateCommandType(ctx, "", "relay-set", storage.CommandTypePatch{ValueParam: &clear})
	if err != nil || cleared.ValueParam != "" {
		t.Fatalf("clearing the param = %+v (%v), want none", cleared, err)
	}
	back := "state"
	if got, err := gw.UpdateCommandType(ctx, "", "relay-set", storage.CommandTypePatch{ValueParam: &back}); err != nil || got.ValueParam != "state" {
		t.Fatalf("declaring it again = %+v (%v), want state", got, err)
	}

	err = gw.UpsertCommandType(ctx, storage.CommandType{Name: "relay-seeded", Official: true, ParamsSchema: []byte(relayStateSchema),
		ValueParam: "state"})
	if !errors.Is(err, storage.ErrCommandTypeInvalid) || !strings.Contains(err.Error(), "relay-seeded") {
		t.Fatalf("seeding a value param with no target: err = %v, want the refusal naming the row", err)
	}
}

// An issue of a type that declares its value param opens its intended value
// from that param (#2891): relay-set {relay: 3, state: off} intends off at
// relay-state[3], and an observation of off there settles it. The param is the
// one way to say the value, so an issue sending a value beside it is refused
// and records nothing.
func TestIssuingAValueParamCommandIntendsTheParamAndSettlesOnIt(t *testing.T) {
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
	comp, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "relay-box"}, all, all, all, all, all)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreatePropertyType(ctx, "", storage.PropertyTypeSpec{Name: "relay-state", DataType: "string",
		Validation: []byte(`{"enum": ["on", "off"]}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateCommandType(ctx, "", storage.CommandTypeSpec{
		Name: "relay-set", ParamsSchema: []byte(relayStateSchema), InstanceParam: "relay", ValueParam: "state",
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

	cmd, err := gw.IssueCommand(ctx, actor, "component", "relay-box", "relay-set", "", nil, json.RawMessage(`{"relay": 3, "state": "off"}`))
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	var intendedAt, intended string
	if err := conn.QueryRow(ctx, `select p.instance, p.value #>> '{}' from property p
		where p.command_id = $1 and p.provenance = 'intended'`, cmd.ID).Scan(&intendedAt, &intended); err != nil {
		t.Fatalf("read the intended value: %v", err)
	}
	if intendedAt != "3" || intended != "off" {
		t.Fatalf("intended %q at %q, want off at relay 3, the state param", intended, intendedAt)
	}
	if v, err := gw.CommandSettlement(ctx, "component", comp.ID, "relay-set", "3"); err != nil || v != storage.SettlementPending {
		t.Fatalf("before any reading: settlement %+v (%v), want pending", v, err)
	}

	count := func() int {
		var n int
		if err := conn.QueryRow(ctx, `select count(*) from command`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := count()
	_, err = gw.IssueCommand(ctx, actor, "component", "relay-box", "relay-set", "", json.RawMessage(`"on"`), json.RawMessage(`{"relay": 3, "state": "off"}`))
	if !errors.Is(err, storage.ErrCommandValueNamedTwice) || !strings.Contains(err.Error(), `"state"`) {
		t.Fatalf("a value beside the param: err = %v, want refused naming the param", err)
	}
	_, err = gw.IssueCommand(ctx, actor, "component", "relay-box", "relay-set", "", nil, json.RawMessage(`{"relay": 3, "state": "cycle"}`))
	if !errors.Is(err, storage.ErrCommandParamsInvalid) {
		t.Fatalf("a state outside the schema: err = %v, want a params refusal", err)
	}
	if after := count(); after != before {
		t.Fatalf("refused issues recorded %d commands", after-before)
	}

	// The relay reads off at instance 3 (its observer an endpoint of the
	// component), and the command settles on it.
	if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: "edge"}, all, all); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `insert into endpoint (name, transport, component, outpost_id, params) values
		('snmp', 'snmp', $1::uuid, (select user_id from outpost where name = 'edge'), '{"target":"10.0.0.1:161"}'::jsonb)`, comp.ID); err != nil {
		t.Fatal(err)
	}
	mustExec(t, conn, `update command set executed_at = now() where id = $1`, cmd.ID) // its run is reported
	if _, err := gw.LandBatch(ctx, storage.IngestBatch{BatchID: "relay-off", Writer: storage.OutpostWriter(comp.ID, "snmp"),
		Properties: []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: comp.ID, Key: "relay-state",
			Instance: "3", Source: "snmp", Value: "off", TS: time.Now().UTC()}}}); err != nil {
		t.Fatalf("land the reading: %v", err)
	}
	if v, err := gw.CommandSettlement(ctx, "component", comp.ID, "relay-set", "3"); err != nil || v != storage.SettlementSettled {
		t.Fatalf("after relay 3 reads off: settlement %+v (%v), want settled", v, err)
	}
}

// A command type that always intends one value carries it (#2891, the
// architect's addition of 2026-11-29): every issue opens it with no body
// value and settles on it, a body value beside it is refused, and the write
// paths refuse it beside a value_param or outside the target's schema.
func TestAFixedValueCommandTypeIntendsItsValue(t *testing.T) {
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
	comp, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "lamp-1"}, all, all, all, all, all)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreatePropertyType(ctx, "", storage.PropertyTypeSpec{Name: "fixture-lamp-state", DataType: "string",
		Validation: []byte(`{"enum": ["on", "off"]}`)}); err != nil {
		t.Fatal(err)
	}
	ct, err := gw.CreateCommandType(ctx, "", storage.CommandTypeSpec{Name: "lamp-off", TargetPropertyType: "fixture-lamp-state",
		IntendedValue: json.RawMessage(`"off"`), SettleWindowSeconds: 30})
	if err != nil {
		t.Fatalf("create a fixed-value type: %v", err)
	}
	if string(ct.IntendedValue) != `"off"` {
		t.Fatalf("intended_value = %s, want \"off\"", ct.IntendedValue)
	}
	for _, tc := range []struct {
		name    string
		spec    storage.CommandTypeSpec
		refused string
	}{
		{"beside a value param", storage.CommandTypeSpec{Name: "lamp-a", TargetPropertyType: "fixture-lamp-state", IntendedValue: json.RawMessage(`"off"`),
			ParamsSchema: []byte(`{"type": "object", "required": ["state"], "properties": {"state": {"enum": ["on", "off"]}}}`), ValueParam: "state"},
			"intended_value and value_param are exclusive"},
		{"outside the target's enum", storage.CommandTypeSpec{Name: "lamp-b", TargetPropertyType: "fixture-lamp-state", IntendedValue: json.RawMessage(`"dim"`)},
			`intended_value "dim" is not a value the target accepts`},
		{"no target", storage.CommandTypeSpec{Name: "lamp-c", IntendedValue: json.RawMessage(`"off"`)}, "intended_value needs a target"},
	} {
		_, err := gw.CreateCommandType(ctx, "", tc.spec)
		if !errors.Is(err, storage.ErrCommandTypeInvalid) || !strings.Contains(err.Error(), tc.refused) {
			t.Errorf("create, %s: err = %v, want the refusal %q", tc.name, err, tc.refused)
		}
	}
	// The merged row: a value param patched in beside the fixed value, or a
	// fixed value patched in beside a value param, is refused.
	schema := []byte(`{"type": "object", "required": ["state"], "properties": {"state": {"enum": ["on", "off"]}}}`)
	state := "state"
	if _, err := gw.UpdateCommandType(ctx, "", "lamp-off", storage.CommandTypePatch{ParamsSchema: schema, ValueParam: &state}); !errors.Is(err, storage.ErrCommandTypeInvalid) {
		t.Fatalf("patching a value param beside the fixed value: err = %v, want refused", err)
	}
	if _, err := gw.CreateCommandType(ctx, "", storage.CommandTypeSpec{Name: "lamp-set", TargetPropertyType: "fixture-lamp-state",
		ParamsSchema: schema, ValueParam: "state"}); err != nil {
		t.Fatal(err)
	}
	fixed := json.RawMessage(`"on"`)
	if _, err := gw.UpdateCommandType(ctx, "", "lamp-set", storage.CommandTypePatch{IntendedValue: fixed}); !errors.Is(err, storage.ErrCommandTypeInvalid) {
		t.Fatalf("patching a fixed value beside the value param: err = %v, want refused", err)
	}
	if err := gw.UpsertCommandType(ctx, storage.CommandType{Name: "lamp-seeded", Official: true, TargetPropertyType: "power-state",
		IntendedValue: json.RawMessage(`"dim"`)}); !errors.Is(err, storage.ErrCommandTypeInvalid) || !strings.Contains(err.Error(), "lamp-seeded") {
		t.Fatalf("seeding a fixed value the target refuses: err = %v, want the refusal naming the row", err)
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
	if _, err := gw.IssueCommand(ctx, actor, "component", "lamp-1", "lamp-off", "", json.RawMessage(`"off"`), nil); !errors.Is(err, storage.ErrCommandValueNamedTwice) {
		t.Fatalf("a body value beside the fixed one: err = %v, want refused", err)
	}
	cmd, err := gw.IssueCommand(ctx, actor, "component", "lamp-1", "lamp-off", "", nil, nil)
	if err != nil {
		t.Fatalf("issue with no body value: %v", err)
	}
	var intended string
	if err := conn.QueryRow(ctx, `select value #>> '{}' from property where command_id = $1 and provenance = 'intended'`, cmd.ID).Scan(&intended); err != nil || intended != "off" {
		t.Fatalf("intended %q (%v), want off, the type's own", intended, err)
	}
	if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: "edge"}, all, all); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `insert into endpoint (name, transport, component, outpost_id, params) values
		('http', 'http', $1::uuid, (select user_id from outpost where name = 'edge'), '{"target":"10.0.0.1:80"}'::jsonb)`, comp.ID); err != nil {
		t.Fatal(err)
	}
	mustExec(t, conn, `update command set executed_at = now() where id = $1`, cmd.ID) // its run is reported
	if _, err := gw.LandBatch(ctx, storage.IngestBatch{BatchID: "lamp-off", Writer: storage.OutpostWriter(comp.ID, "http"),
		Properties: []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: comp.ID, Key: "fixture-lamp-state",
			Source: "http", Value: "off", TS: time.Now().UTC()}}}); err != nil {
		t.Fatalf("land the reading: %v", err)
	}
	if v, err := gw.CommandSettlement(ctx, "component", comp.ID, "lamp-off", ""); err != nil || v != storage.SettlementSettled {
		t.Fatalf("after the lamp reads off: settlement %v (%v), want settled", v, err)
	}
}

// A property type a command type's value source is held to cannot move out
// from under it (#2891): narrowing the target's validation so the value param
// or the fixed value no longer fits is refused, naming the command type.
func TestATargetsValidationCannotLeaveItsCommandTypesBehind(t *testing.T) {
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
	if _, err := gw.CreatePropertyType(ctx, "", storage.PropertyTypeSpec{Name: "relay-state", DataType: "string",
		Validation: []byte(`{"enum": ["on", "off"]}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateCommandType(ctx, "", storage.CommandTypeSpec{
		Name: "relay-set", ParamsSchema: []byte(relayStateSchema), InstanceParam: "relay", ValueParam: "state",
		TargetPropertyType: "relay-state", SettleWindowSeconds: 30,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateCommandType(ctx, "", storage.CommandTypeSpec{Name: "relay-off", TargetPropertyType: "relay-state",
		IntendedValue: json.RawMessage(`"off"`), SettleWindowSeconds: 30}); err != nil {
		t.Fatal(err)
	}
	_, err = gw.UpdatePropertyType(ctx, "", "relay-state", storage.PropertyTypePatch{Validation: []byte(`{"enum": ["on"]}`)})
	if !errors.Is(err, storage.ErrPropertyTypeInvalid) || !strings.Contains(err.Error(), "relay-") {
		t.Fatalf("narrowing the target under its command types: err = %v, want refused naming a command type", err)
	}
	if got, err := gw.GetPropertyType(ctx, "relay-state"); err != nil || !strings.Contains(string(got.Validation), "off") {
		t.Fatalf("after the refused patch: %+v (%v), want its validation unchanged", got, err)
	}
	if _, err := gw.UpdatePropertyType(ctx, "", "relay-state", storage.PropertyTypePatch{Validation: []byte(`{"enum": ["on", "off", "fault"]}`)}); err != nil {
		t.Fatalf("widening the target: %v", err)
	}
}
