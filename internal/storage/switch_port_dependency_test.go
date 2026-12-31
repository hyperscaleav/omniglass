package storage_test

import (
	"bytes"
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/relationship"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/secret"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// A switch port is a network link (#2875): a network link names the port of
// the switch the component hangs off, the port's link as the switch reports
// it explains the component, and the switch's LLDP neighbor and forwarding
// tables propose such connections, each pending in Approvals until someone
// decides it (approval_connections_test.go).

// switchRig is a Gantry PoE switch read by the shipped gantry-poe-snmp
// driver, its port, neighbor and forwarding tables complete reads the test
// writes by hand, with three components a neighbor may be: a video bar that
// reports its MAC, a camera and a touch panel known by name.
type switchRig struct {
	*depFixture
	ids      map[string]string
	endpoint string
	at       time.Time
}

func newSwitchRig(t *testing.T) *switchRig {
	t.Helper()
	f := newDepFixture(t)
	ctx := context.Background()
	for _, n := range []string{"sw-r", "bar-r", "cam-r", "tp-r"} {
		f.component(t, n)
	}
	all := scope.Set{All: true}
	gw, err := storage.NewPG(ctx, f.dsn, storage.WithSecretProvider(secret.NewStaticProvider(bytes.Repeat([]byte{0x7}, 32))))
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	if _, err := gw.CreateSecret(ctx, "", storage.SecretSpec{Name: "sw-r-community", SecretType: "snmp-community", OwnerKind: "platform",
		Fields: map[string]string{"community": "public"}}, all, scope.Set{All: true}); err != nil {
		t.Fatal(err)
	}
	drv, comp, outpost := "gantry-poe-snmp", "sw-r", f.outpost
	ep, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Driver: &drv, Component: &comp, Outpost: &outpost, Choice: storage.AnyOutpost,
		Inputs: map[string]string{"host": "10.20.9.40", "community": "sw-r-community"}, SecretRead: all, SecretBind: all, SecretAdmin: scope.Set{All: true}}, all)
	if err != nil {
		t.Fatalf("attach gantry-poe-snmp: %v", err)
	}
	r := &switchRig{depFixture: f, ids: map[string]string{}, endpoint: ep.ID, at: time.Now().UTC().Add(-time.Hour).Truncate(time.Second)}
	rows, err := connectDSN(t, f.dsn).Query(ctx, `select name, id::text from component`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var n, id string
		if err := rows.Scan(&n, &id); err != nil {
			t.Fatal(err)
		}
		r.ids[n] = id
	}
	// The bar reports its MAC as its driver would.
	r.property(t, "bar-r", "mac-address", "", "02:00:00:00:00:01", "http")
	r.ports(t, "ge1", "ge2", "ge3", "ge4")
	return r
}

func (r *switchRig) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	mustExec(t, connectDSN(t, r.dsn), sql, args...)
}

// tick moves the rig's clock on a minute, so each read is newer than the last.
func (r *switchRig) tick() time.Time {
	r.at = r.at.Add(time.Minute)
	return r.at
}

func (r *switchRig) property(t *testing.T, comp, key, instance, value, source string) {
	t.Helper()
	r.exec(t, `insert into property (ts, owner_kind, component_id, property_type_id, instance, value, provenance, source)
		values ($1, 'component', $2::uuid, (select id from property_type where name = $3), $4, to_jsonb($5::text), 'observed', $6)`,
		r.tick(), r.ids[comp], key, instance, value, source)
}

// read lands one complete read of the switch's table fn: each row's values
// by key, the table's rows exactly the ones given.
func (r *switchRig) read(t *testing.T, fn string, rows map[string]map[string]string) {
	t.Helper()
	at := r.tick()
	r.exec(t, `insert into table_read (endpoint_id, function_name, read_at) values ($1::uuid, $2, $3)
		on conflict (endpoint_id, function_name) do update set read_at = excluded.read_at, stale_since = null`, r.endpoint, fn, at)
	for row, values := range rows {
		r.exec(t, `insert into table_instance (endpoint_id, function_name, instance, last_observed_at) values ($1::uuid, $2, $3, $4)
			on conflict (endpoint_id, function_name, instance) do update set last_observed_at = excluded.last_observed_at, missing_since = null`, r.endpoint, fn, row, at)
		for key, v := range values {
			r.exec(t, `insert into property (ts, owner_kind, component_id, property_type_id, instance, value, provenance, source)
				values ($1, 'component', $2::uuid, (select id from property_type where name = $3), $4, to_jsonb($5::text), 'observed', 'snmp')`,
				at, r.ids["sw-r"], key, row, v)
		}
	}
}

// ports reads the port table: each port up, its ifIndex its position.
func (r *switchRig) ports(t *testing.T, names ...string) {
	t.Helper()
	rows := map[string]map[string]string{}
	for i, n := range names {
		rows[n] = map[string]string{"link-state": "up", "port-index": string(rune('1' + i))}
	}
	r.read(t, "ports", rows)
}

// neighbors reads the LLDP table: each local port number's neighbor's
// system name, and its chassis MAC where given as name@mac.
func (r *switchRig) neighbors(t *testing.T, byPort map[string]string) {
	t.Helper()
	rows := map[string]map[string]string{}
	for port, n := range byPort {
		name, mac, _ := strings.Cut(n, "@")
		v := map[string]string{"lldp-neighbor-name": name, "lldp-neighbor-port-id": "eth0"}
		if mac != "" {
			v["lldp-neighbor-chassis-id"] = mac
		}
		rows["0."+port+".1"] = v
	}
	r.read(t, "neighbors", rows)
}

// forwarding reads the forwarding table: each learned address (the row
// index's octets) and its port number.
func (r *switchRig) forwarding(t *testing.T, byRow map[string]string) {
	t.Helper()
	rows := map[string]map[string]string{}
	for row, port := range byRow {
		rows[row] = map[string]string{"fdb-port": port}
	}
	r.read(t, "forwarding", rows)
}

func (r *switchRig) discover(t *testing.T) storage.DependencyDiscovery {
	t.Helper()
	n, err := r.gw.DiscoverSwitchPorts(context.Background(), time.Now())
	if err != nil {
		t.Fatalf("discover: %v", err)
	}
	return n
}

// pending is every proposed connection the caller sees in Approvals.
func (r *switchRig) pending(t *testing.T, sc storage.ApprovalScopes) []storage.Approval {
	t.Helper()
	got, err := r.gw.ListApprovals(context.Background(), storage.ApprovalFilter{Kind: storage.ApprovalProposedConnection}, sc)
	if err != nil {
		t.Fatalf("list what is pending: %v", err)
	}
	return got
}

// proposed is each item as component@port, by name.
func proposed(items []storage.Approval) []string {
	out := []string{}
	for _, a := range items {
		out = append(out, a.Choices[0].Name+"@"+a.Subject.Name)
	}
	slices.Sort(out)
	return out
}

// itemOf is the pending item that proposes comp.
func (r *switchRig) itemOf(t *testing.T, comp string) storage.Approval {
	t.Helper()
	items := r.pending(t, allApprovalScopes())
	i := slices.IndexFunc(items, func(a storage.Approval) bool { return a.Choices[0].Name == comp })
	if i < 0 {
		t.Fatalf("%s is not pending: %v", comp, proposed(items))
	}
	return items[i]
}

// decide approves or rejects items in one request.
func (r *switchRig) decide(t *testing.T, approve bool, sc storage.ApprovalScopes, items ...storage.Approval) []storage.ApprovalResult {
	t.Helper()
	ds, ids := make([]storage.ApprovalDecision, len(items)), make([]string, len(items))
	for i, a := range items {
		ds[i].ID, ids[i] = a.ID, a.ID
	}
	var res []storage.ApprovalResult
	var err error
	if approve {
		res, err = r.gw.ApproveApprovals(context.Background(), r.actor, ds, sc)
	} else {
		res, err = r.gw.RejectApprovals(context.Background(), r.actor, ids, sc)
	}
	if err != nil {
		t.Fatalf("decide: %v", err)
	}
	return res
}

// audits is each audit row of a decision or a connection, in order.
func (r *switchRig) audits(t *testing.T) []string {
	t.Helper()
	return textRows(t, connectDSN(t, r.dsn), `select resource || ':' || verb from audit_log where resource in ('relationship', 'approval') order by ts, id`)
}

// feeds is each connection that feeds comp.
func (r *switchRig) feeds(t *testing.T, comp string) []storage.Relationship {
	t.Helper()
	l, err := r.gw.ListRelationships(context.Background(), storage.RelationshipFilter{Type: relationship.TypeConnection,
		DownstreamKind: relationship.KindComponent, Downstream: comp}, storagetest.LinkScopes(scope.Set{All: true}))
	if err != nil {
		t.Fatalf("list what feeds %s: %v", comp, err)
	}
	return l.Relationships
}

func TestANetworkLinkNamesItsPortAndThePortsLinkExplainsIt(t *testing.T) {
	t.Parallel()
	r := newSwitchRig(t)
	ctx := context.Background()
	all := scope.Set{All: true}

	d, err := storagetest.Connect(ctx, r.gw, r.actor, "cam-r", storagetest.Link{Upstream: "sw-r", Kind: connection.KindNetworkLink, Port: "ge2"}, all)
	if err != nil {
		t.Fatalf("declare the camera on ge2: %v", err)
	}
	if d.UpstreamInstance != "ge2" || d.Kind != connection.KindNetworkLink {
		t.Fatalf("created = %+v, want a network link on ge2", d)
	}
	ups := r.feeds(t, "cam-r")
	if len(ups) != 1 || ups[0].UpstreamInstance != "ge2" || ups[0].PortState != storage.PortUp {
		t.Fatalf("the camera's upstream = %+v, want sw-r on ge2, up", ups)
	}

	// The switch reports ge2 down: the camera's upstream port explains it,
	// on its own page and on the switch's.
	r.read(t, "ports", map[string]map[string]string{"ge1": {"link-state": "up"}, "ge2": {"link-state": "down"}})
	ups = r.feeds(t, "cam-r")
	if len(ups) != 1 || ups[0].PortState != storage.PortDown {
		t.Fatalf("ge2 down: the camera's upstream = %+v, want its port down", ups)
	}
	l, err := r.gw.ListComponentRelationships(ctx, "sw-r", relationship.TypeConnection, storagetest.LinkScopes(all))
	if err != nil {
		t.Fatal(err)
	}
	if on := l.Relationships; len(on) != 1 || on[0].DownstreamName != "cam-r" || on[0].UpstreamInstance != "ge2" || on[0].PortState != storage.PortDown {
		t.Fatalf("what is on the switch = %+v, want the camera on ge2, down", on)
	}

	// A port the switch has never reported reads as unknown, not up.
	if _, err := storagetest.Connect(ctx, r.gw, r.actor, "tp-r", storagetest.Link{Upstream: "sw-r", Kind: connection.KindNetworkLink, Port: "ge9"}, all); err != nil {
		t.Fatal(err)
	}
	if ups := r.feeds(t, "tp-r"); len(ups) != 1 || ups[0].PortState != storage.PortUnknown {
		t.Fatalf("an unreported port = %+v, want unknown", ups)
	}
}
