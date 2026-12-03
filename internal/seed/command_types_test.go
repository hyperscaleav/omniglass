package seed_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// TestSeedCommandTypesShipSetOutlet pins the outlet command's seed side
// (#1653, #2891): set-outlet is the one shipped power command, disruptive
// with its quiet and hold only when its state cuts the outlet (off), naming
// the outlet as its power param and its instance and the state as its value
// param, settling on outlet-state within a window; outlet-off and outlet-on
// are no longer shipped; no other shipped type names an outlet; and it
// refuses params naming no whole outlet from 1 or no state at the issue door,
// with no fixed upper bound (the architect's ruling of 2026-11-30 on #2910:
// the table's rows say which outlets a PDU has, not the schema).
func TestSeedCommandTypesShipSetOutlet(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test needs Postgres")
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
	types, err := gw.ListCommandTypes(ctx)
	if err != nil {
		t.Fatalf("list command types: %v", err)
	}
	byName := map[string]storage.CommandType{}
	for _, ct := range types {
		byName[ct.Name] = ct
		outlet := ct.Name == "set-outlet"
		if !outlet && (ct.PowerOutletParam != "" || ct.InstanceParam != "") {
			t.Errorf("seeded command type %q names power_outlet_param %q, instance_param %q, want only set-outlet to name an outlet",
				ct.Name, ct.PowerOutletParam, ct.InstanceParam)
		}
	}
	for _, gone := range []string{"outlet-off", "outlet-on"} {
		if _, ok := byName[gone]; ok {
			t.Errorf("the seed still ships %s, retired for set-outlet", gone)
		}
	}
	so, ok := byName["set-outlet"]
	if !ok {
		t.Fatal("the seed shipped no set-outlet")
	}
	if !so.Disruptive || so.QuietSeconds <= 0 || so.HoldSeconds <= so.QuietSeconds || so.PowerOutletParam != "outlet" {
		t.Errorf("set-outlet disruptive=%v quiet=%d hold=%d outlet param=%q, want a power command with a quiet and a longer hold",
			so.Disruptive, so.QuietSeconds, so.HoldSeconds, so.PowerOutletParam)
	}
	var when struct {
		Param string   `json:"param"`
		In    []string `json:"in"`
	}
	if err := json.Unmarshal(so.DisruptiveWhen, &when); err != nil || when.Param != "state" || !slices.Contains(when.In, "off") || slices.Contains(when.In, "on") {
		t.Errorf("set-outlet disruptive_when = %s, want it to hold on off and never on", so.DisruptiveWhen)
	}
	if so.InstanceParam != "outlet" || so.ValueParam != "state" || so.TargetPropertyType != "outlet-state" || so.SettleWindowSeconds <= 30 {
		t.Errorf("set-outlet = %+v, want outlet its instance, state its value, settling on outlet-state past a 30 s walk", so)
	}

	all := scope.Set{All: true}
	if _, err := gw.BootstrapOwner(ctx, storage.OwnerSpec{Username: "root", SecretHash: make([]byte, 32), Prefix: "root0000"}); err != nil {
		t.Fatalf("bootstrap owner: %v", err)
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
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "pdu-1"}, all, all, all, all, all); err != nil {
		t.Fatalf("create component: %v", err)
	}
	for _, params := range []string{``, `{}`, `{"outlet":2}`, `{"state":"off"}`, `{"outlet":0,"state":"off"}`,
		`{"outlet":2.5,"state":"off"}`, `{"outlet":"two","state":"off"}`, `{"outlet":2,"state":"cycle"}`} {
		_, err := gw.IssueCommand(ctx, actor, "component", "pdu-1", "set-outlet", "", nil, json.RawMessage(params))
		if !errors.Is(err, storage.ErrCommandParamsInvalid) {
			t.Errorf("set-outlet with params %q = %v, want ErrCommandParamsInvalid", params, err)
		}
	}
	for _, state := range []string{"off", "on"} {
		if _, err := gw.IssueCommand(ctx, actor, "component", "pdu-1", "set-outlet", "", nil, json.RawMessage(`{"outlet":2,"state":"`+state+`"}`)); err != nil {
			t.Errorf("set-outlet %s on outlet 2: %v", state, err)
		}
	}
	// An outlet past 4 (a larger PDU's): the schema no longer refuses it.
	if _, err := gw.IssueCommand(ctx, actor, "component", "pdu-1", "set-outlet", "", nil, json.RawMessage(`{"outlet":5,"state":"off"}`)); err != nil {
		t.Errorf("set-outlet off on outlet 5: %v", err)
	}
}
