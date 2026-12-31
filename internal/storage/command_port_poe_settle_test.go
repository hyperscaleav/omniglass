package storage_test

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/secret"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// portRig is a switch read by the shipped gantry-poe-snmp walk, its port
// table a complete read the test stamps by hand (#4168).
type portRig struct {
	*depFixture
	comp, endpoint string
}

func newPortRig(t *testing.T) *portRig {
	t.Helper()
	f := newDepFixture(t)
	ctx := context.Background()
	f.component(t, "sw-g")
	all := scope.Set{All: true}
	gw, err := storage.NewPG(ctx, f.dsn, storage.WithSecretProvider(secret.NewStaticProvider(bytes.Repeat([]byte{0x7}, 32))))
	if err != nil {
		t.Fatal(err)
	}
	// The rig's gateway reads the community, so a pull can render the command.
	t.Cleanup(gw.Close)
	f.gw = gw
	if _, err := gw.CreateSecret(ctx, "", storage.SecretSpec{Name: "sw-g-community", SecretType: "snmp-community", OwnerKind: "platform",
		Fields: map[string]string{"community": "public"}}, all, scope.Set{All: true}); err != nil {
		t.Fatal(err)
	}
	drv, comp, outpost := "gantry-poe-snmp", "sw-g", f.outpost
	ep, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Driver: &drv, Component: &comp, Outpost: &outpost, Choice: storage.AnyOutpost,
		Inputs: map[string]string{"host": "10.20.9.31", "community": "sw-g-community"}, SecretRead: all, SecretBind: all, SecretAdmin: scope.Set{All: true}}, all)
	if err != nil {
		t.Fatalf("attach gantry-poe-snmp: %v", err)
	}
	// The API endpoint carries the commands; the walk above reads them back.
	if _, err := gw.CreateSecret(ctx, "", storage.SecretSpec{Name: "sw-g-login", SecretType: "basic-auth", OwnerKind: "platform",
		Fields: map[string]string{"username": "admin", "password": "admin"}}, all, scope.Set{All: true}); err != nil {
		t.Fatal(err)
	}
	api := "gantry-poe-api"
	if _, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Driver: &api, Component: &comp, Outpost: &outpost, Choice: storage.AnyOutpost,
		Inputs: map[string]string{"host": "10.20.9.31", "login": "sw-g-login"}, SecretRead: all, SecretBind: all, SecretAdmin: scope.Set{All: true}}, all); err != nil {
		t.Fatalf("attach gantry-poe-api: %v", err)
	}
	var compID string
	if err := connectDSN(t, f.dsn).QueryRow(ctx, `select id::text from component where name = 'sw-g'`).Scan(&compID); err != nil {
		t.Fatal(err)
	}
	return &portRig{depFixture: f, comp: compID, endpoint: ep.ID}
}

func (r *portRig) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	mustExec(t, connectDSN(t, r.dsn), sql, args...)
}

// confirm stamps a complete walk of the port table at at that saw port.
func (r *portRig) confirm(t *testing.T, port string, at time.Time) {
	t.Helper()
	r.exec(t, `insert into table_read (endpoint_id, function_name, read_at) values ($1::uuid, 'ports', $2)
		on conflict (endpoint_id, function_name) do update set read_at = excluded.read_at, stale_since = null`, r.endpoint, at)
	r.exec(t, `insert into table_instance (endpoint_id, function_name, instance, last_observed_at) values ($1::uuid, 'ports', $2, $3)
		on conflict (endpoint_id, function_name, instance) do update set last_observed_at = excluded.last_observed_at, missing_since = null`, r.endpoint, port, at)
}

// observe writes the snmp endpoint's reading of port's PoE setting at at.
func (r *portRig) observe(t *testing.T, port, value string, at time.Time) {
	t.Helper()
	r.exec(t, `insert into property (ts, owner_kind, component_id, property_type_id, instance, value, provenance, source)
		values ($1, 'component', $2::uuid, (select id from property_type where name = 'poe-state'), $3, to_jsonb($4::text), 'observed', 'snmp')`,
		at, r.comp, port, value)
}

// issue issues set-port-poe, run by the outpost at once, moved back by ago.
func (r *portRig) issue(t *testing.T, params string, ago time.Duration) (int64, time.Time) {
	t.Helper()
	id, at := r.issueUnsent(t, params, ago)
	r.ran(t, id, at)
	return id, at
}

// issueUnsent issues set-port-poe, not yet pulled by the outpost.
func (r *portRig) issueUnsent(t *testing.T, params string, ago time.Duration) (int64, time.Time) {
	t.Helper()
	cmd, err := r.gw.IssueCommand(context.Background(), r.actor, "component", "sw-g", "set-port-poe", "", nil, json.RawMessage(params))
	if err != nil {
		t.Fatalf("issue set-port-poe %s: %v", params, err)
	}
	r.exec(t, `update command set ts = ts - $2::interval where id = $1`, cmd.ID, ago.String())
	r.exec(t, `update property set ts = ts - $2::interval where command_id = $1`, cmd.ID, ago.String())
	var at time.Time
	if err := connectDSN(t, r.dsn).QueryRow(context.Background(), `select ts from command where id = $1`, cmd.ID).Scan(&at); err != nil {
		t.Fatal(err)
	}
	return cmd.ID, at
}

func (r *portRig) status(t *testing.T, port string, id int64) (string, string) {
	t.Helper()
	if _, err := r.gw.CommandSettlement(context.Background(), "component", r.comp, "set-port-poe", port); err != nil {
		t.Fatal(err)
	}
	var status, reason string
	if err := connectDSN(t, r.dsn).QueryRow(context.Background(), `select status, coalesce(reason, '') from command where id = $1`, id).Scan(&status, &reason); err != nil {
		t.Fatal(err)
	}
	return status, reason
}

// TestAPlainPortPoeSettlesOnlyOnAReadAfterIssue (#4168): ge2 was last read
// on, and a property is stored only when it changes, so a plain on sent to it
// is matched by the old reading. It must not settle on that reading: it
// settles on the next complete read of the port table after issue, and with
// no read after it times out.
func TestAPlainPortPoeSettlesOnlyOnAReadAfterIssue(t *testing.T) {
	t.Parallel()
	r := newPortRig(t)
	before := time.Now().Add(-time.Hour)
	r.confirm(t, "ge2", before)
	r.observe(t, "ge2", "on", before)

	id, issued := r.issue(t, `{"port": "ge2", "state": "on"}`, 20*time.Second)
	if status, reason := r.status(t, "ge2", id); status != "issued" {
		t.Fatalf("on sent to a port last read on, no read since: status %s (%s), want still issued, not settled on the reading from before it", status, reason)
	}
	r.confirm(t, "ge2", issued.Add(5*time.Second))
	if status, reason := r.status(t, "ge2", id); status != "settled" {
		t.Fatalf("on sent to a port last read on, a complete read after issue: status %s (%s), want settled", status, reason)
	}

	// With no read after the command, it times out, never settles.
	lone, _ := r.issue(t, `{"port": "ge2", "state": "off"}`, 100*time.Second)
	r.observe(t, "ge2", "off", before)
	r.confirm(t, "ge2", before)
	if status, reason := r.status(t, "ge2", lone); status != "timed-out" || !strings.Contains(reason, "not confirmed by a complete read") {
		t.Fatalf("off with no read after it, past its window: %s (%s), want timed out saying no complete read confirmed it", status, reason)
	}
}
