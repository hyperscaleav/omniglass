package storage_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

const cycleSchema = `{"type": "object", "required": ["outlet", "state"], "properties": {
	"outlet": {"type": "integer", "minimum": 1}, "state": {"type": "string", "enum": ["on", "off", "reboot"]}}}`

// A power command type that holds only for the values of its state param
// that cut the outlet (#2891, disruptive_when): switching an outlet off or
// rebooting it holds what the outlet feeds, switching it on holds nothing,
// and the write paths refuse a condition the type cannot meet.
func TestDisruptiveWhenHoldsOnlyForItsValues(t *testing.T) {
	t.Parallel()
	f := newDepFixture(t)
	ctx := context.Background()
	when := json.RawMessage(`{"param": "state", "in": ["off", "reboot"]}`)
	if _, err := f.gw.CreateCommandType(ctx, "", storage.CommandTypeSpec{Name: "relay-cycle", ParamsSchema: []byte(cycleSchema),
		Disruptive: true, QuietSeconds: 15, HoldSeconds: 300, PowerOutletParam: "outlet", DisruptiveWhen: when}); err != nil {
		t.Fatalf("create a conditionally disruptive type: %v", err)
	}
	got, err := f.gw.GetCommandType(ctx, "relay-cycle")
	if err != nil || !jsonEqual(got.DisruptiveWhen, when) {
		t.Fatalf("read back = %s (%v), want %s", got.DisruptiveWhen, err, when)
	}
	for _, tc := range []struct {
		name    string
		spec    storage.CommandTypeSpec
		refused string
	}{
		{"not disruptive", storage.CommandTypeSpec{Name: "relay-a", ParamsSchema: []byte(cycleSchema), DisruptiveWhen: when},
			"disruptive_when is only for a disruptive type"},
		{"a value the param refuses", storage.CommandTypeSpec{Name: "relay-b", ParamsSchema: []byte(cycleSchema), Disruptive: true,
			QuietSeconds: 15, HoldSeconds: 300, DisruptiveWhen: json.RawMessage(`{"param": "state", "in": ["cycle"]}`)},
			`disruptive_when value "cycle" is not one param "state" allows`},
	} {
		if _, err := f.gw.CreateCommandType(ctx, "", tc.spec); !errors.Is(err, storage.ErrCommandTypeInvalid) || !strings.Contains(err.Error(), tc.refused) {
			t.Errorf("create, %s: err = %v, want the refusal %q", tc.name, err, tc.refused)
		}
	}
	notDisruptive := false
	if _, err := f.gw.UpdateCommandType(ctx, "", "relay-cycle", storage.CommandTypePatch{Disruptive: &notDisruptive}); !errors.Is(err, storage.ErrCommandTypeInvalid) {
		t.Errorf("patching the type not disruptive under its condition: err = %v, want refused", err)
	}
	dropped := []byte(`{"type": "object", "required": ["outlet"], "properties": {"outlet": {"type": "integer"}}}`)
	if _, err := f.gw.UpdateCommandType(ctx, "", "relay-cycle", storage.CommandTypePatch{ParamsSchema: dropped}); !errors.Is(err, storage.ErrCommandTypeInvalid) {
		t.Errorf("patching away the condition's param: err = %v, want refused", err)
	}
	if err := f.gw.UpsertCommandType(ctx, storage.CommandType{Name: "relay-seeded", Official: true, ParamsSchema: []byte(cycleSchema),
		DisruptiveWhen: when}); !errors.Is(err, storage.ErrCommandTypeInvalid) || !strings.Contains(err.Error(), "relay-seeded") {
		t.Errorf("seeding a condition on a type that is not disruptive: err = %v, want the refusal naming the row", err)
	}

	drv, err := f.gw.CreateDriver(ctx, "", storage.Driver{Name: "relay-api", Label: "Relay API", Version: "1.0.0", Spec: []byte(`{"version": 1, "transport": "http",
		"inputs": [{"name": "host", "kind": "string", "required": true}, {"name": "port", "kind": "number", "default": "80"}],
		"commands": [{"command_type": "relay-cycle", "request": {"method": "POST", "path": "/relay", "body": {"outlet": "${arg.outlet}", "state": "${arg.state}"}}}]}`)})
	if err != nil {
		t.Fatalf("create a driver binding the type: %v", err)
	}
	for _, c := range []string{"pdu-c", "codec-c"} {
		f.component(t, c)
	}
	f.attach(t, "pdu-c", drv.Name)
	codec := f.endpoint(t, "codec-c", "http", false)
	f.depend(t, "codec-c", "pdu-c", connection.KindPowerCord, "2")

	for _, tc := range []struct {
		state string
		holds bool
	}{{"off", true}, {"on", false}, {"reboot", true}} {
		cmd, err := f.gw.IssueCommand(ctx, f.actor, "component", "pdu-c", "relay-cycle", "", nil, json.RawMessage(`{"outlet": 2, "state": "`+tc.state+`"}`))
		if err != nil {
			t.Fatalf("issue state %s: %v", tc.state, err)
		}
		d := f.deliveryOf(t, cmd.ID)
		switch {
		case tc.holds && (!d.Disruptive || !slices.Equal(d.HoldEndpoints, []string{codec}) || d.QuietSeconds != 15):
			t.Errorf("state %s delivery = %+v, want disruptive holding the codec on outlet 2", tc.state, d)
		case !tc.holds && (d.Disruptive || len(d.HoldEndpoints) != 0):
			t.Errorf("state %s delivery = %+v, want not disruptive and holding nothing", tc.state, d)
		}
	}
}

// deliveryOf is the pending delivery of one command.
func (f *depFixture) deliveryOf(t *testing.T, id int64) storage.CommandDelivery {
	t.Helper()
	got, err := f.gw.PendingOutpostCommands(context.Background(), f.outpost)
	if err != nil {
		t.Fatalf("pending: %v", err)
	}
	for _, d := range got {
		if d.ID == id {
			return d
		}
	}
	t.Fatalf("no delivery of command %d in %+v", id, got)
	return storage.CommandDelivery{}
}

func jsonEqual(a, b json.RawMessage) bool {
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	xb, _ := json.Marshal(x)
	yb, _ := json.Marshal(y)
	return string(xb) == string(yb)
}
