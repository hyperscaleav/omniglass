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

// inboxOf is the caller's sets for the approvals inbox when it reads (and may
// update) the components in read.
func inboxOf(read scope.Set) storage.ApprovalScopes {
	all := scope.Set{All: true}
	return storage.ApprovalScopes{RelationshipScopes: storage.RelationshipScopes{ComponentRead: read, ComponentUpdate: read, SystemRead: all, SystemUpdate: all}, LocationRead: all}
}

func (r *switchRig) proposals(t *testing.T, state string, read scope.Set) []storage.ApprovalItem {
	t.Helper()
	got, err := r.gw.ListApprovals(context.Background(), storage.ApprovalFilter{State: state}, inboxOf(read))
	if err != nil {
		t.Fatalf("list approvals: %v", err)
	}
	return got.Items
}

// proposed is each proposal as component@port, in the list's order.
func proposed(ps []storage.ApprovalItem) string {
	var out []string
	for _, p := range ps {
		out = append(out, p.Relationship.DownstreamName+"@"+p.Relationship.UpstreamInstance)
	}
	return strings.Join(out, ",")
}

// decide approves or rejects one item as the rig's actor.
func (r *switchRig) decide(verb, id string, read scope.Set) storage.ApprovalResult {
	return r.gw.DecideApprovals(context.Background(), r.actor, verb, []string{id}, inboxOf(read))[0]
}

// connections is the live connections a component has to its upstreams, as
// upstream@port.
func (r *switchRig) connections(t *testing.T, comp string) string {
	t.Helper()
	l, err := r.gw.ListComponentRelationships(context.Background(), comp, "connection", allRelScopes())
	if err != nil {
		t.Fatalf("list connections of %s: %v", comp, err)
	}
	var out []string
	for _, c := range l.Relationships {
		if c.EndedAt == nil && c.DownstreamName == comp {
			out = append(out, c.UpstreamName+"@"+c.UpstreamInstance)
		}
	}
	return strings.Join(out, ",")
}

// connect makes a connection by hand, as a person would.
func (r *switchRig) connect(t *testing.T, comp, port string) error {
	t.Helper()
	_, err := r.gw.CreateRelationship(context.Background(), r.actor, storage.RelationshipSpec{Type: "connection", Upstream: "sw-r", UpstreamInstance: port,
		DownstreamKind: "component", Downstream: comp}, allRelScopes())
	return err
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
	waiting := r.proposals(t, storage.ApprovalWaiting, all)
	if got := proposed(waiting); got != "bar-r@ge1,cam-r@ge2" {
		t.Fatalf("waiting proposals = %s, want bar-r@ge1,cam-r@ge2", got)
	}
	bar := waiting[0]
	if bar.Relationship.UpstreamName != "sw-r" || bar.Relationship.Type != "connection" || bar.Relationship.Source != storage.SourceSwitchTables || bar.Kind != storage.ApprovalKindRelationshipProposal {
		t.Fatalf("the bar's proposal = %+v, want a connection on sw-r from the switch tables", bar)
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

	// Proposed is not made: the bar is connected to nothing yet.
	if got := r.connections(t, "bar-r"); got != "" {
		t.Fatalf("a waiting proposal made a connection: %s", got)
	}
	// A second pass over the same tables opens nothing new.
	if n := r.discover(t); n.Opened != 0 {
		t.Fatalf("a second pass = %+v, want nothing opened", n)
	}
	if got := proposed(r.proposals(t, storage.ApprovalWaiting, all)); got != "bar-r@ge1,cam-r@ge2" {
		t.Fatalf("after a second pass = %s", got)
	}
}

func TestApprovingAProposalMakesTheConnectionAndAMoveReproposesNeverRewrites(t *testing.T) {
	t.Parallel()
	r := newSwitchRig(t)
	all := scope.Set{All: true}
	r.neighbors(t, map[string]string{"1": "bar-r"})
	r.discover(t)
	waiting := r.proposals(t, storage.ApprovalWaiting, all)
	if len(waiting) != 1 {
		t.Fatalf("waiting = %+v, want the bar", waiting)
	}

	done := r.decide(storage.ApprovalApprove, waiting[0].ID, all)
	if done.Err != nil {
		t.Fatalf("approve: %v", done.Err)
	}
	if p := done.Done.Proposal; p.State != storage.ApprovalApproved || p.DecidedAt == nil || done.Done.Relationship.UpstreamInstance != "ge1" || done.Done.Relationship.Type != "connection" {
		t.Fatalf("approved = %+v, relationship %+v; want approved, a connection on ge1", p, done.Done.Relationship)
	}
	if got := r.connections(t, "bar-r"); got != "sw-r@ge1" {
		t.Fatalf("after approving, the bar's connections = %s, want sw-r@ge1", got)
	}
	if err := r.decide(storage.ApprovalApprove, waiting[0].ID, all).Err; !errors.Is(err, storage.ErrApprovalDecided) {
		t.Fatalf("a second approve = %v, want ErrApprovalDecided", err)
	}
	// What is made is what the tables say: nothing is proposed again.
	r.discover(t)
	if waiting := r.proposals(t, storage.ApprovalWaiting, all); len(waiting) != 0 {
		t.Fatalf("after approving, waiting = %s, want none", proposed(waiting))
	}

	// The bar moves to ge3: the tables propose the move, and the connection
	// stays on ge1 until a person approves it, which ends it and makes the new one.
	r.neighbors(t, map[string]string{"3": "bar-r"})
	r.discover(t)
	waiting = r.proposals(t, storage.ApprovalWaiting, all)
	if proposed(waiting) != "bar-r@ge3" {
		t.Fatalf("after the move, waiting = %s, want bar-r@ge3", proposed(waiting))
	}
	if got := r.connections(t, "bar-r"); got != "sw-r@ge1" {
		t.Fatalf("a re-proposal rewrote the connection: %s", got)
	}
	moved := r.decide(storage.ApprovalApprove, waiting[0].ID, all)
	if moved.Err != nil || moved.Done.Relationship.UpstreamInstance != "ge3" || moved.Done.Ended == nil || moved.Done.Ended.UpstreamInstance != "ge1" {
		t.Fatalf("approve the move = %+v %v, want ge3 made and ge1 ended", moved.Done, moved.Err)
	}
	if got := r.connections(t, "bar-r"); got != "sw-r@ge3" {
		t.Fatalf("after approving the move = %s, want one connection on ge3", got)
	}
	// The tables still say ge3, which is made: the first approval, on ge1, is
	// not reopened by a pass either, since the bar is no longer found there.
	r.discover(t)
	if waiting := r.proposals(t, storage.ApprovalWaiting, all); len(waiting) != 0 {
		t.Fatalf("after the move, waiting = %s, want none", proposed(waiting))
	}
	conn := connectDSN(t, r.dsn)
	rows, err := conn.Query(context.Background(), `select resource || ':' || verb from audit_log
		where resource in ('relationship', 'relationship_proposal') order by ts, id`)
	if err != nil {
		t.Fatal(err)
	}
	var verbs []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			t.Fatal(err)
		}
		verbs = append(verbs, v)
	}
	rows.Close()
	if got := strings.Join(verbs, ","); got != "relationship:create,relationship_proposal:approve,relationship:delete,relationship:create,relationship_proposal:approve" {
		t.Fatalf("audit = %s", got)
	}
}

// An approved proposal whose connection has since gone is proposed again
// when the tables still say so.
func TestAnApprovedProposalWhoseConnectionEndedWaitsAgain(t *testing.T) {
	t.Parallel()
	r := newSwitchRig(t)
	all := scope.Set{All: true}
	r.neighbors(t, map[string]string{"1": "bar-r"})
	r.discover(t)
	id := r.proposals(t, storage.ApprovalWaiting, all)[0].ID
	made := r.decide(storage.ApprovalApprove, id, all)
	if made.Err != nil {
		t.Fatal(made.Err)
	}
	if err := r.gw.EndRelationship(context.Background(), r.actor, made.Done.Relationship.ID, allRelScopes()); err != nil {
		t.Fatal(err)
	}
	if n := r.discover(t); n.Opened != 1 {
		t.Fatalf("the pass after the connection ended = %+v, want it proposed again", n)
	}
	again := r.proposals(t, storage.ApprovalWaiting, all)
	if len(again) != 1 || again[0].ID != id || again[0].DecidedAt != nil {
		t.Fatalf("waiting again = %+v, want the same item, undecided", again)
	}
}

func TestARejectedProposalStaysRejectedAndAVanishedOneIsWithdrawn(t *testing.T) {
	t.Parallel()
	r := newSwitchRig(t)
	all := scope.Set{All: true}
	r.neighbors(t, map[string]string{"1": "bar-r", "2": "cam-r"})
	r.discover(t)
	waiting := r.proposals(t, storage.ApprovalWaiting, all)
	if proposed(waiting) != "bar-r@ge1,cam-r@ge2" {
		t.Fatalf("waiting = %s", proposed(waiting))
	}
	p := r.decide(storage.ApprovalReject, waiting[1].ID, all)
	if p.Err != nil || p.Done.Proposal.State != storage.ApprovalRejected {
		t.Fatalf("reject = %+v %v", p.Done, p.Err)
	}
	r.discover(t)
	if got := proposed(r.proposals(t, storage.ApprovalWaiting, all)); got != "bar-r@ge1" {
		t.Fatalf("after rejecting the camera, waiting = %s, want the bar alone", got)
	}
	if got := proposed(r.proposals(t, storage.ApprovalRejected, all)); got != "cam-r@ge2" {
		t.Fatalf("rejected = %s, want the camera", got)
	}
	if got := r.connections(t, "cam-r"); got != "" {
		t.Fatalf("a rejected proposal made a connection: %s", got)
	}

	// The bar leaves the table: its waiting proposal goes; the camera moves to
	// ge4, which nobody rejected, so it is proposed there.
	r.neighbors(t, map[string]string{"4": "cam-r"})
	r.discover(t)
	if got := proposed(r.proposals(t, storage.ApprovalWaiting, all)); got != "cam-r@ge4" {
		t.Fatalf("after the change, waiting = %s, want cam-r@ge4", got)
	}
	if err := r.decide(storage.ApprovalReject, waiting[1].ID, all).Err; !errors.Is(err, storage.ErrApprovalDecided) {
		t.Fatalf("rejecting a rejected proposal = %v, want ErrApprovalDecided", err)
	}
	if err := r.decide(storage.ApprovalReject, waiting[0].ID, all).Err; !errors.Is(err, storage.ErrApprovalNotFound) {
		t.Fatalf("rejecting a withdrawn proposal = %v, want ErrApprovalNotFound", err)
	}
}

func TestAProposalIsVisibleAndDecidableOnlyWithinScope(t *testing.T) {
	t.Parallel()
	r := newSwitchRig(t)
	all := scope.Set{All: true}
	r.neighbors(t, map[string]string{"1": "bar-r", "2": "cam-r"})
	r.discover(t)
	waiting := r.proposals(t, storage.ApprovalWaiting, all)

	// A viewer of the bar and the switch sees the bar's proposal alone; one
	// who reads the camera but not the switch sees neither end's.
	barAndSwitch := scope.Set{IDs: []string{r.ids["bar-r"], r.ids["sw-r"]}}
	if got := proposed(r.proposals(t, storage.ApprovalWaiting, barAndSwitch)); got != "bar-r@ge1" {
		t.Fatalf("scoped to the bar and the switch = %s, want the bar alone", got)
	}
	camOnly := scope.Set{IDs: []string{r.ids["cam-r"]}}
	if got := proposed(r.proposals(t, storage.ApprovalWaiting, camOnly)); got != "" {
		t.Fatalf("scoped to the camera without the switch = %s, want none", got)
	}
	if err := r.decide(storage.ApprovalApprove, waiting[1].ID, camOnly).Err; !errors.Is(err, storage.ErrApprovalNotFound) {
		t.Fatalf("approve outside read = %v, want the non-disclosing ErrApprovalNotFound", err)
	}
	// Reads the bar and the switch but may update neither the bar: held at
	// the downstream, named with its permission.
	readOnly := inboxOf(barAndSwitch)
	readOnly.ComponentUpdate = scope.Set{}
	var refusal *storage.ApprovalRefusal
	if err := r.gw.DecideApprovals(context.Background(), r.actor, storage.ApprovalReject, []string{waiting[0].ID}, readOnly)[0].Err; !errors.As(err, &refusal) || refusal.Reason != "You need update access to bar-r" {
		t.Fatalf("reject without update on the bar = %v, want it to need update on bar-r", err)
	}
	if got := proposed(r.proposals(t, storage.ApprovalWaiting, all)); got != "bar-r@ge1,cam-r@ge2" {
		t.Fatalf("a refused decision changed the proposals: %s", got)
	}
}

// A switch whose tables no longer name anyone keeps no waiting proposal: with
// nothing left to keep, the withdraw still runs (an empty finding is not a
// NULL list), and a connection made by hand as proposed is not reopened.
func TestAWaitingProposalIsWithdrawnWhenNothingIsLeftToPropose(t *testing.T) {
	t.Parallel()
	r := newSwitchRig(t)
	all := scope.Set{All: true}
	r.neighbors(t, map[string]string{"1": "bar-r"})
	r.discover(t)
	if got := proposed(r.proposals(t, storage.ApprovalWaiting, all)); got != "bar-r@ge1" {
		t.Fatalf("waiting = %s", got)
	}
	r.neighbors(t, map[string]string{})
	if n := r.discover(t); n.Withdrawn != 1 {
		t.Fatalf("an emptied table = %+v, want the bar's proposal withdrawn", n)
	}
	if got := r.proposals(t, storage.ApprovalWaiting, all); len(got) != 0 {
		t.Fatalf("after the table emptied, waiting = %s", proposed(got))
	}

	r.neighbors(t, map[string]string{"1": "bar-r"})
	r.discover(t)
	if err := r.connect(t, "bar-r", "ge1"); err != nil {
		t.Fatal(err)
	}
	// Making it withdrew the proposal at once, and the next pass does not
	// open it again: it reads the connection table.
	if got := r.proposals(t, storage.ApprovalWaiting, all); len(got) != 0 {
		t.Fatalf("after making it by hand, waiting = %s", proposed(got))
	}
	if n := r.discover(t); n.Opened != 0 {
		t.Fatalf("the pass after the connection made by hand = %+v, want nothing opened", n)
	}
}

// Making a connection by hand withdraws the waiting proposal of exactly that
// connection in the same transaction, not on the next pass; a proposal of
// another shape (the same component on another port) stays.
func TestMakingAConnectionWithdrawsItsWaitingProposalAtOnce(t *testing.T) {
	t.Parallel()
	r := newSwitchRig(t)
	ctx := context.Background()
	all := scope.Set{All: true}
	r.neighbors(t, map[string]string{"1": "bar-r", "2": "cam-r"})
	r.discover(t)
	if _, err := connectDSN(t, r.dsn).Exec(ctx, `insert into relationship_proposal (relationship_type, upstream_component_id, upstream_instance, downstream_component_id, source)
		values ('connection', $1::uuid, 'ge9', $2::uuid, 'switch-tables')`, r.ids["sw-r"], r.ids["cam-r"]); err != nil {
		t.Fatal(err)
	}
	if got := proposed(r.proposals(t, storage.ApprovalWaiting, all)); got != "bar-r@ge1,cam-r@ge2,cam-r@ge9" {
		t.Fatalf("waiting = %s", got)
	}
	if err := r.connect(t, "cam-r", "ge2"); err != nil {
		t.Fatal(err)
	}
	if got := proposed(r.proposals(t, storage.ApprovalWaiting, all)); got != "bar-r@ge1,cam-r@ge9" {
		t.Fatalf("after connecting the camera on ge2, waiting = %s, want its ge2 proposal gone and ge9 kept", got)
	}
}

// An approval and a create of the same connection, racing, never deadlock:
// one makes it and the other is refused, never a database deadlock.
func TestARacingApprovalAndCreateOfOneConnectionNeverDeadlock(t *testing.T) {
	t.Parallel()
	r := newSwitchRig(t)
	ctx := context.Background()
	all := scope.Set{All: true}
	for i := range 15 {
		r.neighbors(t, map[string]string{"2": "cam-r"})
		r.discover(t)
		waiting := r.proposals(t, storage.ApprovalWaiting, all)
		if len(waiting) != 1 {
			t.Fatalf("round %d: waiting = %s", i, proposed(waiting))
		}
		errs := make(chan error, 2)
		go func() { errs <- r.decide(storage.ApprovalApprove, waiting[0].ID, all).Err }()
		go func() { errs <- r.connect(t, "cam-r", "ge2") }()
		for range 2 {
			err := <-errs
			var refused *storage.RelationshipRefusal
			if err != nil && !errors.As(err, &refused) && !errors.Is(err, storage.ErrApprovalNotFound) && !errors.Is(err, storage.ErrApprovalDecided) {
				t.Fatalf("round %d: %v", i, err)
			}
		}
		l, err := r.gw.ListComponentRelationships(ctx, "cam-r", "connection", allRelScopes())
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range l.Relationships {
			if c.EndedAt == nil {
				if err := r.gw.EndRelationship(ctx, r.actor, c.ID, allRelScopes()); err != nil {
					t.Fatalf("round %d: reset: %v", i, err)
				}
			}
		}
	}
}
