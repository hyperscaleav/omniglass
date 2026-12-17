package storage_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// depFixture is a seeded gateway with an owner to issue commands as and one
// outpost to place endpoints on.
type depFixture struct {
	gw      *storage.PG
	dsn     string
	actor   string
	outpost string
}

func newDepFixture(t *testing.T) *depFixture {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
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
	storagetest.SeedLabCatalog(t, gw)
	all := scope.Set{All: true}
	if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: "edge-dep"}, all, all); err != nil {
		t.Fatalf("create outpost: %v", err)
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
	defer conn.Close(ctx)
	var actor string
	if err := conn.QueryRow(ctx, `select user_id from person where username = 'root'`).Scan(&actor); err != nil {
		t.Fatalf("resolve actor: %v", err)
	}
	return &depFixture{gw: gw, dsn: dsn, actor: actor, outpost: "edge-dep"}
}

func (f *depFixture) component(t *testing.T, name string) {
	t.Helper()
	all := scope.Set{All: true}
	if _, err := f.gw.CreateComponent(context.Background(), "", storage.ComponentSpec{Name: name}, all, all, all, all, all); err != nil {
		t.Fatalf("create component %s: %v", name, err)
	}
}

// endpoint places a bare endpoint of the given transport on the fixture's outpost.
func (f *depFixture) endpoint(t *testing.T, comp, transport string, oob bool) string {
	t.Helper()
	outpost := f.outpost
	it, err := f.gw.CreateEndpoint(context.Background(), "", storage.EndpointSpec{
		Transport: transport, Component: &comp, Outpost: &outpost, OutOfBand: oob, Params: bareTarget(transport),
	}, scope.Set{All: true})
	if err != nil {
		t.Fatalf("create %s endpoint on %s: %v", transport, comp, err)
	}
	return it.ID
}

// attach attaches a driver to comp on the fixture's outpost, the endpoint a
// command is delivered through.
func (f *depFixture) attach(t *testing.T, comp, drv string) string {
	t.Helper()
	outpost := f.outpost
	it, err := f.gw.CreateEndpoint(context.Background(), "", storage.EndpointSpec{
		Driver: &drv, Component: &comp, Outpost: &outpost, Inputs: map[string]string{"host": "10.20.9.10"},
	}, scope.Set{All: true})
	if err != nil {
		t.Fatalf("attach %s to %s: %v", drv, comp, err)
	}
	return it.ID
}

// depend makes a relationship of a type from upstream to comp, on an outlet
// of the upstream ("" for none).
func (f *depFixture) depend(t *testing.T, comp, upstream, relType, outlet string) {
	t.Helper()
	relate(t, f.gw, relType, comp, upstream, outlet)
}

func (f *depFixture) delivery(t *testing.T, commandType string) storage.CommandDelivery {
	t.Helper()
	got, err := f.gw.PendingOutpostCommands(context.Background(), f.outpost)
	if err != nil {
		t.Fatalf("pending: %v", err)
	}
	for _, d := range got {
		if d.CommandType == commandType {
			return d
		}
	}
	t.Fatalf("no %s delivery in %+v", commandType, got)
	return storage.CommandDelivery{}
}

func sorted(ids ...string) []string {
	slices.Sort(ids)
	return ids
}

// TestHostRelationshipWidensRebootHold pins #1648's host relationship end to
// end: a reboot of a codec holds its own in-band endpoints and the in-band
// endpoints of the touch panel it hosts, and leaves both out-of-band
// endpoints (the BMCs, which answer through a reboot) and a contained child
// with no relationship alone. Containment is not a relationship.
func TestHostRelationshipWidensRebootHold(t *testing.T) {
	t.Parallel()
	f := newDepFixture(t)
	ctx := context.Background()
	all := scope.Set{All: true}
	f.component(t, "codec-d")
	f.component(t, "panel-d")
	parent := "codec-d"
	if _, err := f.gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "card-d", ParentName: &parent}, all, all, all, all, all); err != nil {
		t.Fatalf("create contained card: %v", err)
	}
	if _, err := f.gw.CreateDriver(ctx, "", storage.Driver{Name: "reboot-proto", Label: "Reboot Proto", Version: "1.0.0", Spec: []byte(rebootProtoSpec)}); err != nil {
		t.Fatalf("create driver: %v", err)
	}
	codecAPI := f.attach(t, "codec-d", "reboot-proto")
	f.endpoint(t, "codec-d", "http", true) // the codec's BMC
	panelAPI := f.endpoint(t, "panel-d", "icmp", false)
	f.endpoint(t, "panel-d", "http", true)
	f.endpoint(t, "card-d", "icmp", false)
	f.depend(t, "panel-d", "codec-d", "host", "")

	if _, err := f.gw.IssueCommand(ctx, f.actor, "component", "codec-d", "reboot", "", nil, nil); err != nil {
		t.Fatalf("issue reboot: %v", err)
	}
	d := f.delivery(t, "reboot")
	if want := sorted(codecAPI, panelAPI); !slices.Equal(d.HoldEndpoints, want) {
		t.Fatalf("reboot hold set = %v, want the codec's and the hosted panel's in-band endpoints %v", d.HoldEndpoints, want)
	}
}

// outletProtoSpec is a PDU's driver: one binding for the outlet-cycle power
// command, whose params name the outlet.
const outletProtoSpec = `{
	"version": 1,
	"transport": "tcp",
	"inputs": [{"name": "host", "kind": "string", "required": true}],
	"commands": [{"command_type": "outlet-cycle", "request": {"line": "CYCLE"}}]
}`

// TestPowerCommandHoldsTheComponentItsOutletPowers pins the power relationship:
// a command type marked with power_outlet_param, issued on a PDU with the
// outlet in its params, holds every endpoint of the component fed from that
// outlet (its BMC loses power too), never the PDU's own and never a
// component on another outlet.
func TestPowerCommandHoldsTheComponentItsOutletPowers(t *testing.T) {
	t.Parallel()
	f := newDepFixture(t)
	ctx := context.Background()
	if _, err := f.gw.CreateCommandType(ctx, "", storage.CommandTypeSpec{
		Name: "outlet-cycle", Label: "Cycle an outlet",
		ParamsSchema: []byte(`{"type":"object","properties":{"outlet":{"type":"string"}},"required":["outlet"]}`),
		Disruptive:   true, QuietSeconds: 10, HoldSeconds: 120, PowerOutletParam: "outlet",
	}); err != nil {
		t.Fatalf("create power command type: %v", err)
	}
	if _, err := f.gw.CreateDriver(ctx, "", storage.Driver{Name: "outlet-proto", Label: "Outlet Proto", Version: "1.0.0", Spec: []byte(outletProtoSpec)}); err != nil {
		t.Fatalf("create driver: %v", err)
	}
	for _, c := range []string{"pdu-d", "amp-d", "dsp-d"} {
		f.component(t, c)
	}
	f.attach(t, "pdu-d", "outlet-proto")
	ampAPI := f.endpoint(t, "amp-d", "icmp", false)
	ampBMC := f.endpoint(t, "amp-d", "http", true)
	f.endpoint(t, "dsp-d", "icmp", false)
	f.depend(t, "amp-d", "pdu-d", "power", "2")
	f.depend(t, "dsp-d", "pdu-d", "power", "3")

	if _, err := f.gw.IssueCommand(ctx, f.actor, "component", "pdu-d", "outlet-cycle", "", nil, json.RawMessage(`{"outlet":"2"}`)); err != nil {
		t.Fatalf("issue outlet-cycle: %v", err)
	}
	d := f.delivery(t, "outlet-cycle")
	if !d.Disruptive || d.QuietSeconds != 10 || d.HoldSeconds != 120 {
		t.Errorf("delivery = %+v, want disruptive with quiet 10 and hold 120", d)
	}
	if want := sorted(ampAPI, ampBMC); !slices.Equal(d.HoldEndpoints, want) {
		t.Fatalf("power hold set = %v, want every endpoint of the amp on outlet 2 %v", d.HoldEndpoints, want)
	}
}

// TestPowerOutletParamNeedsDisruptive pins the marker's
// rule: only a disruptive type is a power command.
func TestPowerOutletParamNeedsDisruptive(t *testing.T) {
	t.Parallel()
	f := newDepFixture(t)
	_, err := f.gw.CreateCommandType(context.Background(), "", storage.CommandTypeSpec{
		Name: "outlet-label", Label: "Label an outlet", PowerOutletParam: "outlet",
	})
	if !errors.Is(err, storage.ErrCommandTypeInvalid) {
		t.Fatalf("create = %v, want ErrCommandTypeInvalid", err)
	}
}
