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

// A switch port is a path dependency (#2875): a path edge names the port of
// the switch the component hangs off, the port's link as the switch reports
// it explains the component, and the switch's LLDP neighbor and forwarding
// tables propose such edges for an operator to accept or dismiss, never
// applying one on their own.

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
		Fields: map[string]string{"community": "public"}}, all, true); err != nil {
		t.Fatal(err)
	}
	drv, comp, outpost := "gantry-poe-snmp", "sw-r", f.outpost
	ep, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Driver: &drv, Component: &comp, Outpost: &outpost,
		Inputs: map[string]string{"host": "10.20.9.40", "community": "sw-r-community"}, SecretRead: all, SecretBind: all, CanAdmin: true}, all)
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
// by key, the table's rows exactly the ones given, a live row it lacks
// missing since it, last observed the read before (ADR-2877 point 4, as
// recordTableReads writes it, #3114).
func (r *switchRig) read(t *testing.T, fn string, rows map[string]map[string]string) {
	t.Helper()
	at := r.tick()
	names := make([]string, 0, len(rows))
	for row := range rows {
		names = append(names, row)
	}
	r.exec(t, `update table_instance ti set missing_since = $4, last_observed_at = tr.read_at from table_read tr
		where tr.endpoint_id = ti.endpoint_id and tr.function_name = ti.function_name
		  and ti.endpoint_id = $1::uuid and ti.function_name = $2 and ti.instance <> all($3::text[])
		  and ti.missing_since is null and ti.ended_at is null`, r.endpoint, fn, names, at)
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

func (r *switchRig) proposals(t *testing.T, state string, read scope.Set) []storage.DependencyProposal {
	t.Helper()
	got, err := r.gw.ListDependencyProposals(context.Background(), storage.DependencyProposalFilter{State: state}, read)
	if err != nil {
		t.Fatalf("list proposals: %v", err)
	}
	return got
}

// proposed is each proposal as component@port, in the list's order.
func proposed(ps []storage.DependencyProposal) string {
	var out []string
	for _, p := range ps {
		out = append(out, p.ComponentName+"@"+p.Port)
	}
	return strings.Join(out, ",")
}

func (r *switchRig) upstreams(t *testing.T, comp string) []storage.ComponentDependency {
	t.Helper()
	l, err := r.gw.ListComponentDependencies(context.Background(), comp, scope.Set{All: true})
	if err != nil {
		t.Fatalf("list dependencies of %s: %v", comp, err)
	}
	return l.Upstreams
}

func TestAPathEdgeNamesItsPortAndThePortsLinkExplainsIt(t *testing.T) {
	t.Parallel()
	r := newSwitchRig(t)
	ctx := context.Background()
	all := scope.Set{All: true}

	if _, err := r.gw.CreateComponentDependency(ctx, r.actor, "cam-r", storage.ComponentDependencySpec{Upstream: "sw-r", Kind: "power", Outlet: "1", Port: "ge2"}, all, all); !errors.Is(err, storage.ErrDependencyInvalid) {
		t.Fatalf("a power edge naming a port = %v, want ErrDependencyInvalid", err)
	}
	d, err := r.gw.CreateComponentDependency(ctx, r.actor, "cam-r", storage.ComponentDependencySpec{Upstream: "sw-r", Kind: "path", Port: "ge2"}, all, all)
	if err != nil {
		t.Fatalf("declare the camera on ge2: %v", err)
	}
	if d.Port != "ge2" || d.Kind != "path" {
		t.Fatalf("created = %+v, want a path edge on ge2", d)
	}
	ups := r.upstreams(t, "cam-r")
	if len(ups) != 1 || ups[0].Port != "ge2" || ups[0].PortState != storage.PortUp {
		t.Fatalf("the camera's upstream = %+v, want sw-r on ge2, up", ups)
	}

	// The switch reports ge2 down: the camera's upstream port explains it,
	// on its own page and on the switch's.
	r.read(t, "ports", map[string]map[string]string{"ge1": {"link-state": "up"}, "ge2": {"link-state": "down"}})
	ups = r.upstreams(t, "cam-r")
	if len(ups) != 1 || ups[0].PortState != storage.PortDown {
		t.Fatalf("ge2 down: the camera's upstream = %+v, want its port down", ups)
	}
	l, err := r.gw.ListComponentDependencies(ctx, "sw-r", all)
	if err != nil {
		t.Fatal(err)
	}
	if len(l.Dependents) != 1 || l.Dependents[0].ComponentName != "cam-r" || l.Dependents[0].Port != "ge2" || l.Dependents[0].PortState != storage.PortDown {
		t.Fatalf("the switch's dependents = %+v, want the camera on ge2, down", l.Dependents)
	}

	// A port the switch has never reported reads as unknown, not up.
	if _, err := r.gw.CreateComponentDependency(ctx, r.actor, "tp-r", storage.ComponentDependencySpec{Upstream: "sw-r", Kind: "path", Port: "ge9"}, all, all); err != nil {
		t.Fatal(err)
	}
	if ups := r.upstreams(t, "tp-r"); len(ups) != 1 || ups[0].PortState != storage.PortUnknown {
		t.Fatalf("an unreported port = %+v, want unknown", ups)
	}
}

func TestTheSwitchTablesProposeEachPluggedComponentWithItsEvidence(t *testing.T) {
	t.Parallel()
	r := newSwitchRig(t)
	all := scope.Set{All: true}
	r.neighbors(t, map[string]string{"1": "bar-r@02:00:00:00:00:01", "2": "CAM-R", "4": "printer-9"})
	r.forwarding(t, map[string]string{"1.2.0.0.0.0.1": "1", "1.2.0.0.0.0.77": "4"})

	n := r.discover(t)
	if n.Switches != 1 || n.Opened != 2 {
		t.Fatalf("pass = %+v, want one switch read and two proposals opened", n)
	}
	open := r.proposals(t, storage.ProposalOpen, all)
	if got := proposed(open); got != "bar-r@ge1,cam-r@ge2" {
		t.Fatalf("open proposals = %s, want bar-r@ge1,cam-r@ge2", got)
	}
	bar := open[0]
	if bar.UpstreamName != "sw-r" || bar.Kind != storage.DependencyPath || bar.Source != storage.SourceSwitchTables {
		t.Fatalf("the bar's proposal = %+v, want a path edge on sw-r from the switch tables", bar)
	}
	var ev []storage.ProposalEvidence
	if err := json.Unmarshal(bar.Evidence, &ev); err != nil {
		t.Fatalf("evidence %s: %v", bar.Evidence, err)
	}
	var tables []string
	for _, e := range ev {
		tables = append(tables, e.Table+"/"+e.Field+"="+e.Value+"@"+e.Port)
	}
	want := "lldpRemTable/lldpRemChassisId=02:00:00:00:00:01@ge1,lldpRemTable/lldpRemSysName=bar-r@ge1,dot1qTpFdbTable/dot1qTpFdbAddress=02:00:00:00:00:01@ge1"
	if strings.Join(tables, ",") != want {
		t.Fatalf("the bar's evidence = %v, want %s", tables, want)
	}

	// Proposed is not applied: nothing depends on the switch yet.
	if ups := r.upstreams(t, "bar-r"); len(ups) != 0 {
		t.Fatalf("an open proposal recorded an edge: %+v", ups)
	}
	// A second pass over the same tables opens nothing new.
	if n := r.discover(t); n.Opened != 0 {
		t.Fatalf("a second pass = %+v, want nothing opened", n)
	}
	if got := proposed(r.proposals(t, storage.ProposalOpen, all)); got != "bar-r@ge1,cam-r@ge2" {
		t.Fatalf("after a second pass = %s", got)
	}
}

func TestAcceptingAProposalDeclaresTheEdgeAndAMoveReproposesNeverRewrites(t *testing.T) {
	t.Parallel()
	r := newSwitchRig(t)
	ctx := context.Background()
	all := scope.Set{All: true}
	r.neighbors(t, map[string]string{"1": "bar-r"})
	r.discover(t)
	open := r.proposals(t, storage.ProposalOpen, all)
	if len(open) != 1 {
		t.Fatalf("open = %+v, want the bar", open)
	}

	p, d, err := r.gw.AcceptDependencyProposal(ctx, r.actor, open[0].ID, all, all)
	if err != nil {
		t.Fatalf("accept: %v", err)
	}
	if p.State != storage.ProposalAccepted || p.DecidedAt == nil || d.Port != "ge1" || d.Kind != storage.DependencyPath {
		t.Fatalf("accepted = %+v, edge %+v; want accepted, a path edge on ge1", p, d)
	}
	if ups := r.upstreams(t, "bar-r"); len(ups) != 1 || ups[0].UpstreamName != "sw-r" || ups[0].Port != "ge1" {
		t.Fatalf("after accept the bar's upstreams = %+v, want sw-r on ge1", ups)
	}
	if _, _, err := r.gw.AcceptDependencyProposal(ctx, r.actor, open[0].ID, all, all); !errors.Is(err, storage.ErrProposalDecided) {
		t.Fatalf("a second accept = %v, want ErrProposalDecided", err)
	}
	// The declared edge is what the tables say: nothing is proposed again.
	r.discover(t)
	if open := r.proposals(t, storage.ProposalOpen, all); len(open) != 0 {
		t.Fatalf("after accepting, open = %s, want none", proposed(open))
	}

	// The bar moves to ge3: the tables propose the move, and the declared
	// edge stays on ge1 until an operator accepts it.
	r.neighbors(t, map[string]string{"3": "bar-r"})
	r.discover(t)
	open = r.proposals(t, storage.ProposalOpen, all)
	if proposed(open) != "bar-r@ge3" {
		t.Fatalf("after the move, open = %s, want bar-r@ge3", proposed(open))
	}
	if ups := r.upstreams(t, "bar-r"); len(ups) != 1 || ups[0].Port != "ge1" {
		t.Fatalf("a re-proposal rewrote the edge: %+v", ups)
	}
	if _, d, err = r.gw.AcceptDependencyProposal(ctx, r.actor, open[0].ID, all, all); err != nil || d.Port != "ge3" {
		t.Fatalf("accept the move = %+v %v, want the edge on ge3", d, err)
	}
	if ups := r.upstreams(t, "bar-r"); len(ups) != 1 || ups[0].Port != "ge3" {
		t.Fatalf("after accepting the move = %+v, want one edge on ge3", ups)
	}
	var verbs []string
	rows, err := connectDSN(t, r.dsn).Query(ctx, `select resource || ':' || verb from audit_log
		where resource in ('component_dependency', 'dependency_proposal') order by ts, id`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			t.Fatal(err)
		}
		verbs = append(verbs, v)
	}
	if got := strings.Join(verbs, ","); got != "component_dependency:create,dependency_proposal:accept,component_dependency:update,dependency_proposal:accept" {
		t.Fatalf("audit = %s", got)
	}
}

func TestADismissedProposalStaysDismissedAndAVanishedOneIsWithdrawn(t *testing.T) {
	t.Parallel()
	r := newSwitchRig(t)
	ctx := context.Background()
	all := scope.Set{All: true}
	r.neighbors(t, map[string]string{"1": "bar-r", "2": "cam-r"})
	r.discover(t)
	open := r.proposals(t, storage.ProposalOpen, all)
	if proposed(open) != "bar-r@ge1,cam-r@ge2" {
		t.Fatalf("open = %s", proposed(open))
	}
	p, err := r.gw.DismissDependencyProposal(ctx, r.actor, open[1].ID, all, all)
	if err != nil || p.State != storage.ProposalDismissed {
		t.Fatalf("dismiss = %+v %v", p, err)
	}
	r.discover(t)
	if got := proposed(r.proposals(t, storage.ProposalOpen, all)); got != "bar-r@ge1" {
		t.Fatalf("after dismissing the camera, open = %s, want the bar alone", got)
	}
	if got := proposed(r.proposals(t, storage.ProposalDismissed, all)); got != "cam-r@ge2" {
		t.Fatalf("dismissed = %s, want the camera", got)
	}
	if ups := r.upstreams(t, "cam-r"); len(ups) != 0 {
		t.Fatalf("a dismissed proposal recorded an edge: %+v", ups)
	}

	// The bar leaves the table: its open proposal goes; the camera moves to
	// ge4, which nobody dismissed, so it is proposed there.
	r.neighbors(t, map[string]string{"4": "cam-r"})
	r.discover(t)
	if got := proposed(r.proposals(t, storage.ProposalOpen, all)); got != "cam-r@ge4" {
		t.Fatalf("after the change, open = %s, want cam-r@ge4", got)
	}
	if _, err := r.gw.DismissDependencyProposal(ctx, r.actor, open[1].ID, all, all); !errors.Is(err, storage.ErrProposalDecided) {
		t.Fatalf("dismissing a dismissed proposal = %v, want ErrProposalDecided", err)
	}
	if _, err := r.gw.DismissDependencyProposal(ctx, r.actor, open[0].ID, all, all); !errors.Is(err, storage.ErrProposalNotFound) {
		t.Fatalf("dismissing a withdrawn proposal = %v, want ErrProposalNotFound", err)
	}
}

func TestAProposalIsVisibleAndDecidableOnlyWithinScope(t *testing.T) {
	t.Parallel()
	r := newSwitchRig(t)
	ctx := context.Background()
	all := scope.Set{All: true}
	r.neighbors(t, map[string]string{"1": "bar-r", "2": "cam-r"})
	r.discover(t)
	open := r.proposals(t, storage.ProposalOpen, all)

	// A viewer of the bar and the switch sees the bar's proposal alone; one
	// who reads the camera but not the switch sees neither end's.
	barAndSwitch := scope.Set{IDs: []string{r.ids["bar-r"], r.ids["sw-r"]}}
	if got := proposed(r.proposals(t, storage.ProposalOpen, barAndSwitch)); got != "bar-r@ge1" {
		t.Fatalf("scoped to the bar and the switch = %s, want the bar alone", got)
	}
	camOnly := scope.Set{IDs: []string{r.ids["cam-r"]}}
	if got := proposed(r.proposals(t, storage.ProposalOpen, camOnly)); got != "" {
		t.Fatalf("scoped to the camera without the switch = %s, want none", got)
	}
	if _, _, err := r.gw.AcceptDependencyProposal(ctx, r.actor, open[1].ID, camOnly, camOnly); !errors.Is(err, storage.ErrProposalNotFound) {
		t.Fatalf("accept outside read = %v, want the non-disclosing ErrProposalNotFound", err)
	}
	if _, err := r.gw.DismissDependencyProposal(ctx, r.actor, open[0].ID, barAndSwitch, scope.Set{}); !errors.Is(err, storage.ErrComponentForbidden) {
		t.Fatalf("dismiss without update on the bar = %v, want ErrComponentForbidden", err)
	}
	if got := proposed(r.proposals(t, storage.ProposalOpen, all)); got != "bar-r@ge1,cam-r@ge2" {
		t.Fatalf("a refused decision changed the proposals: %s", got)
	}
}

// A switch whose tables no longer name anyone keeps no open proposal: with
// nothing left to keep, the withdraw still runs (an empty finding is not a
// NULL list), and an edge declared by hand as proposed is not reopened.
func TestAnOpenProposalIsWithdrawnWhenNothingIsLeftToPropose(t *testing.T) {
	t.Parallel()
	r := newSwitchRig(t)
	ctx := context.Background()
	all := scope.Set{All: true}
	r.neighbors(t, map[string]string{"1": "bar-r"})
	r.discover(t)
	if got := proposed(r.proposals(t, storage.ProposalOpen, all)); got != "bar-r@ge1" {
		t.Fatalf("open = %s", got)
	}
	r.neighbors(t, map[string]string{})
	if n := r.discover(t); n.Withdrawn != 1 {
		t.Fatalf("an emptied table = %+v, want the bar's proposal withdrawn", n)
	}
	if got := r.proposals(t, storage.ProposalOpen, all); len(got) != 0 {
		t.Fatalf("after the table emptied, open = %s", proposed(got))
	}

	r.neighbors(t, map[string]string{"1": "bar-r"})
	r.discover(t)
	if _, err := r.gw.CreateComponentDependency(ctx, r.actor, "bar-r", storage.ComponentDependencySpec{Upstream: "sw-r", Kind: "path", Port: "ge1"}, all, all); err != nil {
		t.Fatal(err)
	}
	// The declare withdrew it at once (TestDeclaringAnEdgeWithdrawsItsOpenProposalAtOnce),
	// and the next pass does not open it again.
	if n := r.discover(t); n.Opened != 0 {
		t.Fatalf("the pass after the edge declared by hand = %+v, want nothing opened", n)
	}
	if got := r.proposals(t, storage.ProposalOpen, all); len(got) != 0 {
		t.Fatalf("after declaring it by hand, open = %s", proposed(got))
	}
}

// Declaring an edge by hand withdraws the open proposal of exactly that edge
// in the same transaction, not on the next pass; a proposal of another shape
// (the same component on another port) stays.
func TestDeclaringAnEdgeWithdrawsItsOpenProposalAtOnce(t *testing.T) {
	t.Parallel()
	r := newSwitchRig(t)
	ctx := context.Background()
	all := scope.Set{All: true}
	r.neighbors(t, map[string]string{"1": "bar-r", "2": "cam-r"})
	r.discover(t)
	conn := connectDSN(t, r.dsn)
	if _, err := conn.Exec(ctx, `insert into dependency_proposal (component_id, upstream_id, kind, port, source)
		values ($1::uuid, $2::uuid, 'path', 'ge9', 'switch-tables')`, r.ids["cam-r"], r.ids["sw-r"]); err != nil {
		t.Fatal(err)
	}
	if got := proposed(r.proposals(t, storage.ProposalOpen, all)); got != "bar-r@ge1,cam-r@ge2,cam-r@ge9" {
		t.Fatalf("open = %s", got)
	}
	if _, err := r.gw.CreateComponentDependency(ctx, r.actor, "cam-r", storage.ComponentDependencySpec{Upstream: "sw-r", Kind: "path", Port: "ge2"}, all, all); err != nil {
		t.Fatal(err)
	}
	if got := proposed(r.proposals(t, storage.ProposalOpen, all)); got != "bar-r@ge1,cam-r@ge9" {
		t.Fatalf("after declaring the camera on ge2, open = %s, want its ge2 proposal gone and ge9 kept", got)
	}
}

// An accept and a create of the same edge, racing, never deadlock: one
// records the edge and the other is told it exists (or the proposal is
// already decided), never a database deadlock.
func TestARacingAcceptAndCreateOfOneEdgeNeverDeadlock(t *testing.T) {
	t.Parallel()
	r := newSwitchRig(t)
	ctx := context.Background()
	all := scope.Set{All: true}
	for i := range 15 {
		r.neighbors(t, map[string]string{"2": "cam-r"})
		r.discover(t)
		open := r.proposals(t, storage.ProposalOpen, all)
		if len(open) != 1 {
			t.Fatalf("round %d: open = %s", i, proposed(open))
		}
		errs := make(chan error, 2)
		go func() {
			_, _, err := r.gw.AcceptDependencyProposal(ctx, r.actor, open[0].ID, all, all)
			errs <- err
		}()
		go func() {
			_, err := r.gw.CreateComponentDependency(ctx, r.actor, "cam-r", storage.ComponentDependencySpec{Upstream: "sw-r", Kind: "path", Port: "ge2"}, all, all)
			errs <- err
		}()
		for range 2 {
			if err := <-errs; err != nil && !errors.Is(err, storage.ErrDependencyExists) && !errors.Is(err, storage.ErrProposalNotFound) && !errors.Is(err, storage.ErrProposalDecided) {
				t.Fatalf("round %d: %v", i, err)
			}
		}
		if err := r.gw.DeleteComponentDependency(ctx, r.actor, "cam-r", "path", "sw-r", all, all); err != nil {
			t.Fatalf("round %d: reset: %v", i, err)
		}
	}
}
