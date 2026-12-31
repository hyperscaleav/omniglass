package storage_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/secret"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// gateRig is a PDU read by the shipped ferrite-pdu-snmp walk, its outlet
// table a complete read the test stamps by hand: the confirmation a settle
// delay and a reboot are judged on (#2891).
type gateRig struct {
	*depFixture
	comp, endpoint string
}

func newGateRig(t *testing.T) *gateRig {
	t.Helper()
	f := newDepFixture(t)
	ctx := context.Background()
	f.component(t, "pdu-g")
	all := scope.Set{All: true}
	gw, err := storage.NewPG(ctx, f.dsn, storage.WithSecretProvider(secret.NewStaticProvider(bytes.Repeat([]byte{0x7}, 32))))
	if err != nil {
		t.Fatal(err)
	}
	// The rig's gateway reads the community, so a pull can render the command.
	t.Cleanup(gw.Close)
	f.gw = gw
	if _, err := gw.CreateSecret(ctx, "", storage.SecretSpec{Name: "pdu-g-community", SecretType: "snmp-community", OwnerKind: "platform",
		Fields: map[string]string{"community": "public"}}, all, scope.Set{All: true}); err != nil {
		t.Fatal(err)
	}
	drv, comp, outpost := "ferrite-pdu-snmp", "pdu-g", f.outpost
	ep, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Driver: &drv, Component: &comp, Outpost: &outpost, Choice: storage.AnyOutpost,
		Inputs: map[string]string{"host": "10.20.9.30", "community": "pdu-g-community"}, SecretRead: all, SecretBind: all, SecretAdmin: scope.Set{All: true}}, all)
	if err != nil {
		t.Fatalf("attach ferrite-pdu-snmp: %v", err)
	}
	// The API endpoint carries the commands; the walk above reads them back.
	attachFerritePDUAPI(t, f, "pdu-g")
	var compID string
	conn := connectDSN(t, f.dsn)
	if err := conn.QueryRow(ctx, `select id::text from component where name = 'pdu-g'`).Scan(&compID); err != nil {
		t.Fatal(err)
	}
	return &gateRig{depFixture: f, comp: compID, endpoint: ep.ID}
}

// exec runs SQL on the rig's database.
func (r *gateRig) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	mustExec(t, connectDSN(t, r.dsn), sql, args...)
}

// confirm stamps a complete walk of the outlet table at at that saw outlet.
func (r *gateRig) confirm(t *testing.T, outlet string, at time.Time) {
	t.Helper()
	r.exec(t, `insert into table_read (endpoint_id, function_name, read_at) values ($1::uuid, 'outlets', $2)
		on conflict (endpoint_id, function_name) do update set read_at = excluded.read_at, stale_since = null`, r.endpoint, at)
	r.exec(t, `insert into table_instance (endpoint_id, function_name, instance, last_observed_at) values ($1::uuid, 'outlets', $2, $3)
		on conflict (endpoint_id, function_name, instance) do update set last_observed_at = excluded.last_observed_at, missing_since = null`, r.endpoint, outlet, at)
}

// observe writes the snmp endpoint's reading of outlet at at.
func (r *gateRig) observe(t *testing.T, outlet, value string, at time.Time) {
	t.Helper()
	r.exec(t, `insert into property (ts, owner_kind, component_id, property_type_id, instance, value, provenance, source)
		values ($1, 'component', $2::uuid, (select id from property_type where name = 'outlet-state'), $3, to_jsonb($4::text), 'observed', 'snmp')`,
		at, r.comp, outlet, value)
}

// issue issues a command the outpost has run at once, moved back by ago, so
// the test reads the delay against a clock it controls; it returns the issue
// time.
func (r *gateRig) issue(t *testing.T, commandType, params string, ago time.Duration) (int64, time.Time) {
	t.Helper()
	id, at := r.issueUnsent(t, commandType, params, ago)
	r.ran(t, id, at)
	return id, at
}

// ran stamps the command as the outpost's report of running it at at would.
func (f *depFixture) ran(t *testing.T, id int64, at time.Time) {
	t.Helper()
	mustExec(t, connectDSN(t, f.dsn), `update command set executed_at = $2 where id = $1`, id, at)
}

// queued is whether the outpost's pull hands it the command.
func (f *depFixture) queued(t *testing.T, id int64) bool {
	t.Helper()
	got, err := f.gw.PendingOutpostCommands(context.Background(), f.outpost)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range got {
		if d.ID == id {
			return true
		}
	}
	return false
}

// issueUnsent issues a command the outpost has not pulled yet.
func (r *gateRig) issueUnsent(t *testing.T, commandType, params string, ago time.Duration) (int64, time.Time) {
	t.Helper()
	cmd, err := r.gw.IssueCommand(context.Background(), r.actor, "component", "pdu-g", commandType, "", nil, json.RawMessage(params))
	if err != nil {
		t.Fatalf("issue %s %s: %v", commandType, params, err)
	}
	r.exec(t, `update command set ts = ts - $2::interval where id = $1`, cmd.ID, ago.String())
	r.exec(t, `update property set ts = ts - $2::interval where command_id = $1`, cmd.ID, ago.String())
	var at time.Time
	if err := connectDSN(t, r.dsn).QueryRow(context.Background(), `select ts from command where id = $1`, cmd.ID).Scan(&at); err != nil {
		t.Fatal(err)
	}
	return cmd.ID, at
}

func (r *gateRig) status(t *testing.T, commandType, outlet string, id int64) (string, string) {
	t.Helper()
	if _, err := r.gw.CommandSettlement(context.Background(), "component", r.comp, commandType, outlet); err != nil {
		t.Fatal(err)
	}
	var status, reason string
	if err := connectDSN(t, r.dsn).QueryRow(context.Background(), `select status, coalesce(reason, '') from command where id = $1`, id).Scan(&status, &reason); err != nil {
		t.Fatal(err)
	}
	return status, reason
}

// TestASettleDelayCountsOnlyAConfirmationAfterIt: a type with a settle delay
// settles on its value only once a complete read confirms the instance at or
// after issue plus the delay, whenever the value's own row was written; a
// delay at or past the window, or on a target no driver reads as a table, is
// refused.
func TestASettleDelayCountsOnlyAConfirmationAfterIt(t *testing.T) {
	t.Parallel()
	r := newGateRig(t)
	ctx := context.Background()
	schema := []byte(`{"type": "object", "required": ["outlet", "state"], "properties": {"outlet": {"type": "integer"}, "state": {"enum": ["on", "off"]}}}`)
	five := 5
	spec := storage.CommandTypeSpec{Name: "outlet-hold", ParamsSchema: schema, InstanceParam: "outlet", ValueParam: "state",
		TargetPropertyType: "outlet-state", SettleWindowSeconds: 60, SettleAfterSeconds: &five}
	if _, err := r.gw.CreateCommandType(ctx, "", spec); err != nil {
		t.Fatalf("create a type with a settle delay: %v", err)
	}
	sixty := 60
	late := spec
	late.Name, late.SettleAfterSeconds = "outlet-late", &sixty
	if _, err := r.gw.CreateCommandType(ctx, "", late); !errors.Is(err, storage.ErrCommandTypeInvalid) || !strings.Contains(err.Error(), "below the settle window") {
		t.Errorf("a delay at the window: err = %v, want refused", err)
	}
	if _, err := r.gw.CreateCommandType(ctx, "", storage.CommandTypeSpec{Name: "power-hold", TargetPropertyType: "power-state",
		ParamsSchema: []byte(`{"type": "object", "required": ["unit"], "properties": {"unit": {"type": "integer"}}}`), InstanceParam: "unit",
		IntendedValue: json.RawMessage(`"on"`), SettleWindowSeconds: 60, SettleAfterSeconds: &five}); !errors.Is(err, storage.ErrCommandTypeInvalid) ||
		!strings.Contains(err.Error(), "read as a table") {
		t.Errorf("a delay on a key no driver reads as a table: err = %v, want refused", err)
	}

	// A delay judges a named instance, so it needs the param naming one.
	unnamed := spec
	unnamed.Name, unnamed.InstanceParam = "outlet-any", ""
	if _, err := r.gw.CreateCommandType(ctx, "", unnamed); !errors.Is(err, storage.ErrCommandTypeInvalid) || !strings.Contains(err.Error(), "needs an instance_param") {
		t.Errorf("a delay with no instance param: err = %v, want refused", err)
	}

	id, issued := r.issue(t, "outlet-hold", `{"outlet": 3, "state": "off"}`, 20*time.Second)
	r.observe(t, "3", "off", issued.Add(time.Second))
	r.confirm(t, "3", issued.Add(3*time.Second))
	// Another table on the endpoint with a row of the same name confirms
	// nothing about the outlets.
	r.exec(t, `insert into table_read (endpoint_id, function_name, read_at) values ($1::uuid, 'phases', $2)`, r.endpoint, issued.Add(10*time.Second))
	r.exec(t, `insert into table_instance (endpoint_id, function_name, instance, last_observed_at) values ($1::uuid, 'phases', '3', $2)`,
		r.endpoint, issued.Add(10*time.Second))
	if status, _ := r.status(t, "outlet-hold", "3", id); status != "issued" {
		t.Fatalf("confirmed only inside the delay: status %s, want still issued", status)
	}
	r.confirm(t, "3", issued.Add(6*time.Second))
	if status, reason := r.status(t, "outlet-hold", "3", id); status != "settled" {
		t.Fatalf("confirmed after the delay: status %s (%s), want settled on the reading written inside it", status, reason)
	}
}

// TestARebootSettlesOnlyAfterItsOffThenOn: set-outlet reboot intends on
// through off (#2891): the pre-reboot on never settles it, not even confirmed
// after the delay and past the window, where it times out saying no off was
// seen; an off then an on written since issue, the on confirmed after the
// delay, settles it, as does an on after the off an outlet already held.
func TestARebootSettlesOnlyAfterItsOffThenOn(t *testing.T) {
	t.Parallel()
	r := newGateRig(t)
	r.exec(t, `update command_type set settle_window_seconds = 60 where name = 'set-outlet'`)
	// The walk has seen the PDU's four outlets: an issue names a row it holds
	// (the architect's ruling of 2026-11-30 on #2910).
	for _, o := range []string{"1", "2", "3", "4"} {
		r.confirm(t, o, time.Now().Add(-2*time.Hour))
		// Each row has a reading, as a real walk gives it: a row with none
		// takes no command (#4177).
		r.observe(t, o, "on", time.Now().Add(-2*time.Hour))
	}

	// Outlet 2 reads on before the reboot, and the walk never sees it off.
	missed, issued := r.issue(t, "set-outlet", `{"outlet": 2, "state": "reboot"}`, 30*time.Second)
	r.observe(t, "2", "on", issued.Add(-time.Hour))
	r.confirm(t, "2", issued.Add(25*time.Second))
	if status, reason := r.status(t, "set-outlet", "2", missed); status != "issued" {
		t.Fatalf("a reboot on the pre-reboot on: status %s (%s), want still issued", status, reason)
	}
	r.exec(t, `update command set ts = ts - interval '60 seconds' where id = $1`, missed)
	r.exec(t, `update property set ts = ts - interval '60 seconds' where command_id = $1`, missed)
	if status, reason := r.status(t, "set-outlet", "2", missed); status != "timed-out" || !strings.Contains(reason, `no "off" observed`) {
		t.Fatalf("a reboot whose off was missed, past its window: %s (%s), want timed out saying no off was seen", status, reason)
	}

	// Outlet 3 is seen off, then on, the on confirmed after the delay. The
	// outpost's clock runs 3 s behind the database's, so the off it saw just
	// after the issue is stamped before it: written after the issue, it counts.
	seen, issued := r.issue(t, "set-outlet", `{"outlet": 3, "state": "reboot"}`, 30*time.Second)
	r.observe(t, "3", "on", issued.Add(-time.Hour))
	r.observe(t, "3", "off", issued.Add(-time.Second))
	r.observe(t, "3", "on", issued.Add(7*time.Second))
	r.confirm(t, "3", issued.Add(8*time.Second))
	if status, reason := r.status(t, "set-outlet", "3", seen); status != "issued" {
		t.Fatalf("a reboot seen off then on, confirmed inside its delay: status %s (%s), want still issued", status, reason)
	}
	r.confirm(t, "3", issued.Add(20*time.Second))
	if status, reason := r.status(t, "set-outlet", "3", seen); status != "settled" {
		t.Fatalf("a reboot seen off then on, confirmed after its delay: status %s (%s), want settled", status, reason)
	}

	// Outlet 4 is already off when the reboot is issued (the review of PR 2):
	// the PDU leaves it off and turns it on after the delay, and a property is
	// stored only when it changes, so no off is written after the issue. The
	// off it held at issue is the off the cycle passes through.
	r.observe(t, "4", "off", time.Now().Add(-time.Hour))
	fromOff, issued := r.issue(t, "set-outlet", `{"outlet": 4, "state": "reboot"}`, 30*time.Second)
	r.observe(t, "4", "on", issued.Add(7*time.Second))
	r.confirm(t, "4", issued.Add(20*time.Second))
	if status, reason := r.status(t, "set-outlet", "4", fromOff); status != "settled" {
		t.Fatalf("a reboot of an outlet already off, seen on after its delay: status %s (%s), want settled", status, reason)
	}
}

// TestADriverCannotLeaveADelayedCommandTypeBehind (#2891): a custom command
// type's delay was accepted because a driver reads its target as a table, so
// editing that driver to stop, or deleting it, is refused naming the type.
func TestADriverCannotLeaveADelayedCommandTypeBehind(t *testing.T) {
	t.Parallel()
	r := newGateRig(t)
	ctx := context.Background()
	if _, err := r.gw.CreatePropertyType(ctx, "", storage.PropertyTypeSpec{Name: "fan-mode", DataType: "string",
		Validation: []byte(`{"enum": ["auto", "full"]}`)}); err != nil {
		t.Fatal(err)
	}
	walk := `{"version": 1, "transport": "snmp", "inputs": [{"name": "host", "kind": "string", "required": true},
		{"name": "port", "kind": "number", "default": "161"}, {"name": "community", "kind": "secret", "secret_type": "snmp-community", "required": true}],
		"polls": [{"name": "fans", "schedule": {"every": "30s"}, "row": "fan", "request": {"walk": {"columns": ["1.3.6.1.4.1.9.1.2"]}},
			"emits": [{"name": "fan-mode", "extract": {"oid": "1.3.6.1.4.1.9.1.2"}}]}]}`
	drv, err := r.gw.CreateDriver(ctx, "", storage.Driver{Name: "fan-snmp", Label: "Fans", Version: "1.0.0", Spec: []byte(walk)})
	if err != nil {
		t.Fatalf("create the walking driver: %v", err)
	}
	five := 5
	if _, err := r.gw.CreateCommandType(ctx, "", storage.CommandTypeSpec{Name: "fan-set", TargetPropertyType: "fan-mode",
		ParamsSchema:  []byte(`{"type": "object", "required": ["fan", "mode"], "properties": {"fan": {"type": "integer"}, "mode": {"enum": ["auto", "full"]}}}`),
		InstanceParam: "fan", ValueParam: "mode", SettleWindowSeconds: 60, SettleAfterSeconds: &five}); err != nil {
		t.Fatalf("create a delayed type on the walked key: %v", err)
	}
	get := strings.Replace(walk, `"request": {"walk": {"columns": ["1.3.6.1.4.1.9.1.2"]}}`, `"request": {"get": ["1.3.6.1.4.1.9.1.2.1"]}`, 1)
	get = strings.Replace(get, `"row": "fan", `, "", 1)
	get = strings.Replace(get, `"oid": "1.3.6.1.4.1.9.1.2"`, `"oid": "1.3.6.1.4.1.9.1.2.1"`, 1)
	if _, err := r.gw.UpdateDriver(ctx, "", drv.ID, storage.DriverPatch{Spec: []byte(get)}); !errors.Is(err, storage.ErrSpecInvalid) || !strings.Contains(err.Error(), "fan-set") {
		t.Errorf("editing the driver to stop walking the key: err = %v, want refused naming fan-set", err)
	}
	if err := r.gw.DeleteDriver(ctx, "", drv.ID); !errors.Is(err, storage.ErrTypeInUse) || !strings.Contains(err.Error(), "fan-set") {
		t.Errorf("deleting the driver: err = %v, want refused naming fan-set", err)
	}
}
