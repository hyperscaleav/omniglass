package storage_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/jackc/pgx/v5"
)

// checkEdges works the derived table out again from the connections and the
// host links, and compares.
func checkEdges(t *testing.T, conn *pgx.Conn) {
	t.Helper()
	want := textRows(t, conn, `select concat_ws(' ', 'connection', c.id, p.protocol,
			case p.provider when 'from' then c.from_component_id else c.to_component_id end, coalesce(case p.provider when 'from' then c.from_port else c.to_port end, '-'),
			case p.provider when 'from' then c.to_component_id else c.from_component_id end, coalesce(case p.provider when 'from' then c.to_port else c.from_port end, '-'),
			c.reached_through)
		from connection_relationship c join connection_relationship_protocol p on p.connection_id = c.id where c.ended_at is null and p.provider <> 'none'
		union all select concat_ws(' ', 'host', d.id, 'host', d.upstream_id, '-', d.component_id, '-', false) from component_dependency d order by 1`)
	got := textRows(t, conn, `select concat_ws(' ', case when connection_id is null then 'host' else 'connection' end, coalesce(connection_id, host_dependency_id), protocol,
			provider_component_id, coalesce(provider_port, '-'), dependent_component_id, coalesce(dependent_port, '-'), reached_through) from connection_edge order by 1`)
	if !slices.Equal(got, want) {
		t.Errorf("connection_edge =\n%s\nwant, from what it is derived from\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// connRig is a depFixture with its own connection and its components' ids.
type connRig struct {
	*depFixture
	conn *pgx.Conn
	ids  map[string]string
	all  scope.Set
	ctx  context.Context
}

func newConnRig(t *testing.T, names ...string) *connRig {
	t.Helper()
	r := &connRig{depFixture: newDepFixture(t), ids: map[string]string{}, all: scope.Set{All: true}, ctx: context.Background()}
	r.conn = connectDSN(t, r.dsn)
	for _, n := range names {
		r.component(t, n)
		r.ids[n] = scalar(t, r.conn, `select id::text from component where name = '`+n+`'`)
	}
	return r
}

func (r *connRig) create(comp string, spec storagetest.Link) error {
	_, err := storagetest.Connect(r.ctx, r.gw, r.actor, comp, spec, r.all)
	return err
}

// live is each live connection, as "from>to kind fromport>toport claims".
func (r *connRig) live(t *testing.T) []string {
	t.Helper()
	return textRows(t, r.conn, `select f.name || '>' || d.name || ' ' || c.kind || ' ' || coalesce(c.from_port, '') || '>' || coalesce(c.to_port, '') || ' '
			|| (select string_agg(source, ',' order by source) from connection_claim where connection_id = c.id)
		from connection_relationship c join component f on f.id = c.from_component_id join component d on d.id = c.to_component_id
		where c.ended_at is null order by 1`)
}

func same(t *testing.T, what string, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s =\n%s\nwant\n%s", what, strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// A connection is stored as the kind it is, claimed by the hand that made it,
// and a host link stays in its own table. Ending one keeps its row.
func TestAConnectionIsStoredAsItsKind(t *testing.T) {
	t.Parallel()
	r := newConnRig(t, "sw", "pdu", "codec", "dsp", "tv", "box", "cs")
	for comp, spec := range map[string]storagetest.Link{
		"codec": {Upstream: "sw", Kind: connection.KindNetworkLink, Port: "ge1"}, "dsp": {Upstream: "pdu", Kind: connection.KindPowerCord, Port: "3"},
	} {
		if err := r.create(comp, spec); err != nil {
			t.Fatal(err)
		}
	}
	for up, kind := range map[string]string{"codec": connection.KindHDMICable, "dsp": connection.KindSpeakerWire, "cs": connection.KindRS232Control} {
		if err := r.create("tv", storagetest.Link{Upstream: up, Kind: kind}); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.create("tv", storagetest.Link{Upstream: "box", Kind: storage.DependencyHost}); err != nil {
		t.Fatal(err)
	}
	same(t, "connections", r.live(t), "codec>tv hdmi-cable > hand", "cs>tv rs232-control > hand", "dsp>tv speaker-wire > hand",
		"pdu>dsp power-cord 3> hand", "sw>codec network-link ge1> hand")
	same(t, "what the network link carries", textRows(t, r.conn, `select p.protocol || ' ' || p.direction || ' ' || p.provider
		from connection_relationship_protocol p join connection_relationship c on c.id = p.connection_id where c.kind = 'network-link'`), "network both from")
	same(t, "the old table", textRows(t, r.conn, `select kind from component_dependency`), "host")
	checkEdges(t, r.conn)

	list, err := r.gw.ListComponentDependencies(r.ctx, "tv", r.all)
	if err != nil {
		t.Fatal(err)
	}
	var ups []string
	for _, d := range list.Upstreams {
		ups = append(ups, d.UpstreamName+" "+d.Kind)
	}
	same(t, "what the tv runs on", ups, "box host")

	if err := storagetest.Disconnect(r.ctx, r.gw, r.actor, "codec", connection.KindNetworkLink, "sw", r.all); err != nil {
		t.Fatal(err)
	}
	if err := storagetest.Disconnect(r.ctx, r.gw, r.actor, "tv", storage.DependencyHost, "box", r.all); err != nil {
		t.Fatal(err)
	}
	same(t, "ended", textRows(t, r.conn, `select kind || ' ' || (select count(*) from connection_claim where connection_id = c.id) from connection_relationship c where ended_at is not null`), "network-link 0")
	same(t, "the old table", textRows(t, r.conn, `select kind from component_dependency`))
	checkEdges(t, r.conn)
	// The ends are free again.
	if err := r.create("codec", storagetest.Link{Upstream: "sw", Kind: connection.KindNetworkLink, Port: "ge2"}); err != nil {
		t.Errorf("the same link after its delete = %v, want it made", err)
	}
}

// The write rule makes, moves or refuses, by the input port when it is known
// and by the pair when it is not.
func TestTheWriteRuleMakesMovesOrRefuses(t *testing.T) {
	t.Parallel()
	r := newConnRig(t, "a", "b", "tv")
	write := func(from, port, by string) (string, []string, error) {
		return r.gw.ExportWriteConnection(r.ctx, r.actor, storage.ExportConnection{Kind: connection.KindHDMICable, From: r.ids[from], To: r.ids["tv"], ToPort: port, By: by})
	}
	first, _, err := write("a", "hdmi1", "hand")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := write("b", "hdmi1", "hand"); !errors.Is(err, storage.ErrConnectionExists) {
		t.Errorf("a second cable in one input = %v, want ErrConnectionExists", err)
	}
	if _, _, err := write("a", "", "hand"); !errors.Is(err, storage.ErrConnectionExists) {
		t.Errorf("the same pair with no input named = %v, want ErrConnectionExists", err)
	}
	if _, _, err := write("a", "hdmi2", "hand"); err != nil {
		t.Errorf("a second cable between the two, in another input = %v, want it made", err)
	}
	made, ended, err := write("b", "hdmi1", "proposal")
	if err != nil || !slices.Equal(ended, []string{first}) || made == first {
		t.Fatalf("an accepted proposal on a taken input made %s and ended %v, %v; want a new one, and %s ended", made, ended, err, first)
	}
	same(t, "connections", r.live(t), "a>tv hdmi-cable >hdmi2 hand", "b>tv hdmi-cable >hdmi1 proposal")
	same(t, "audit", textRows(t, r.conn, `select verb from audit_log where resource = 'relationship' order by ts, id`), "create", "create", "end", "create")
	checkEdges(t, r.conn)

	// The table refuses what a write past the rule would do.
	const raw = `insert into connection_relationship (from_component_id, to_component_id, to_port, kind, medium, reached_through, by) values ($1::uuid, $2::uuid, $3, 'hdmi-cable', 'hdmi', false, 'hand')`
	if _, err := r.conn.Exec(r.ctx, raw, r.ids["a"], r.ids["tv"], "hdmi1"); err == nil || !strings.Contains(err.Error(), "connection_relationship_input_key") {
		t.Errorf("a second live row on an input = %v, want refused by connection_relationship_input_key", err)
	}
	if _, err := r.conn.Exec(r.ctx, raw, r.ids["tv"], r.ids["tv"], "hdmi9"); err == nil || !strings.Contains(err.Error(), "connection_relationship_not_itself_check") {
		t.Errorf("a connection to itself = %v, want refused", err)
	}
}

// A move names the connection that took the old one's place in the audit log.
func TestAMoveIsAuditedAsOneUpdateNamingTheNewConnection(t *testing.T) {
	t.Parallel()
	r := newConnRig(t, "sw", "cam")
	write := func(port, by string) string {
		id, _, err := r.gw.ExportWriteConnection(r.ctx, r.actor, storage.ExportConnection{Kind: connection.KindNetworkLink, From: r.ids["sw"], FromPort: port, To: r.ids["cam"], By: by})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	old, made := write("ge1", "hand"), ""
	made = write("ge3", "proposal")
	same(t, "audit", textRows(t, r.conn, `select concat_ws(' ', verb, resource_id, old->>'upstream_instance', new->>'upstream_instance', new->>'moved_to') from audit_log where resource = 'relationship' order by ts, id`),
		"create "+old+" ge1", "update "+old+" ge1 ge3 "+made)
	same(t, "marked to check again", textRows(t, r.conn, `select distinct c.name from alarm_root_recheck_due d join component c on c.id = d.component_id`), "cam")
}

// Two writers race for one input port. One is made and the other refused,
// and nothing is left of the loser.
func TestTwoWritersForOneInputPortMakeOneConnection(t *testing.T) {
	t.Parallel()
	names := []string{"tv"}
	for i := range 8 {
		names = append(names, fmt.Sprintf("src-%d", i))
	}
	r := newConnRig(t, names...)
	errs := make([]error, 8)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Go(func() {
			_, _, errs[i] = r.gw.ExportWriteConnection(r.ctx, r.actor, storage.ExportConnection{Kind: connection.KindHDMICable, From: r.ids[names[i+1]], To: r.ids["tv"], ToPort: "hdmi1", By: "hand"})
		})
	}
	wg.Wait()
	made := 0
	for _, err := range errs {
		if err == nil {
			made++
		} else if !errors.Is(err, storage.ErrConnectionExists) {
			t.Errorf("a losing writer = %v, want ErrConnectionExists", err)
		}
	}
	if live := r.live(t); made != 1 || len(live) != 1 {
		t.Errorf("%d writers won and %v is live, want one", made, live)
	}
	same(t, "audit rows", textRows(t, r.conn, `select count(*)::text from audit_log where resource = 'relationship'`), "1")
	checkEdges(t, r.conn)
}

// A ring of switches carries the network and nobody provides it, so none of
// them depends on another: nothing waits on a neighbor, and nothing is held.
func TestARingOfSwitchesHoldsNothing(t *testing.T) {
	t.Parallel()
	ring := []string{"sw-1", "sw-2", "sw-3"}
	r := newConnRig(t, append(ring, "cam")...)
	var held []string
	for _, n := range append(ring, "cam") {
		held = append(held, r.endpoint(t, n, "icmp", false))
	}
	trunk := []connection.Carried{{Protocol: connection.ProtocolNetwork, Direction: "both", Provider: connection.EndNone}}
	write := func(from, to string) error {
		_, _, err := r.gw.ExportWriteConnection(r.ctx, r.actor, storage.ExportConnection{Kind: connection.KindNetworkLink, From: r.ids[from], To: r.ids[to], By: "hand", Carries: trunk})
		return err
	}
	for i, n := range ring {
		if err := write(n, ring[(i+1)%3]); err != nil {
			t.Fatalf("link %s on: %v", n, err)
		}
	}
	if err := r.create("cam", storagetest.Link{Upstream: "sw-2", Kind: connection.KindNetworkLink, Port: "ge1"}); err != nil {
		t.Fatal(err)
	}
	if err := write("sw-1", "sw-2"); !errors.Is(err, storage.ErrConnectionExists) {
		t.Errorf("the same trunk again = %v, want ErrConnectionExists", err)
	}
	same(t, "derived rows", textRows(t, r.conn, `select u.name || '>' || c.name from connection_edge e join component u on u.id = e.provider_component_id join component c on c.id = e.dependent_component_id`), "sw-2>cam")
	checkEdges(t, r.conn)
	gates, err := r.gw.ExportPathUpstreams(r.ctx, held, r.outpost)
	if err != nil {
		t.Fatal(err)
	}
	if cam := held[3]; len(gates) != 1 || len(gates[cam]) != 1 || gates[cam][0].ComponentName != "sw-2" {
		t.Errorf("gates = %+v, want the camera's on sw-2 alone", gates)
	}
	for _, n := range ring {
		l, err := r.gw.ListComponentDependencies(r.ctx, n, r.all)
		if err != nil || len(l.Upstreams) != 0 {
			t.Errorf("%s depends on %+v (%v), want nothing", n, l.Upstreams, err)
		}
	}
}

// Through the routes, a dependency is refused when the other way round is
// there already, one step or three away.
func TestTheRoutesRefuseARingAndBothWays(t *testing.T) {
	t.Parallel()
	r := newConnRig(t, "sw-1", "sw-2", "sw-3")
	path := func(comp, up string) error {
		return r.create(comp, storagetest.Link{Upstream: up, Kind: connection.KindNetworkLink})
	}
	if err := errors.Join(path("sw-2", "sw-1"), path("sw-3", "sw-2")); err != nil {
		t.Fatal(err)
	}
	for _, ends := range [][2]string{{"sw-1", "sw-2"}, {"sw-1", "sw-3"}} {
		if err := path(ends[0], ends[1]); !errors.Is(err, storage.ErrConnectionLoop) {
			t.Errorf("%s on %s = %v, want ErrConnectionLoop", ends[0], ends[1], err)
		}
	}
	if err := path("sw-2", "sw-1"); !errors.Is(err, storage.ErrConnectionExists) {
		t.Errorf("the same link again = %v, want ErrConnectionExists", err)
	}
	// A signal loops through any role, as it did when one table held them all.
	if err := r.create("sw-2", storagetest.Link{Upstream: "sw-1", Kind: connection.KindHDMICable}); err != nil {
		t.Fatal(err)
	}
	if err := r.create("sw-1", storagetest.Link{Upstream: "sw-2", Kind: connection.KindRS232Control}); !errors.Is(err, storage.ErrConnectionLoop) {
		t.Errorf("a control link back = %v, want ErrConnectionLoop", err)
	}
	// Two cables between one pair stand side by side when they carry different
	// things, and not when they share one.
	if err := r.create("sw-2", storagetest.Link{Upstream: "sw-1", Kind: connection.KindRS232Control}); err != nil {
		t.Errorf("a control cable beside the HDMI one = %v, want it made", err)
	}
	if err := r.create("sw-2", storagetest.Link{Upstream: "sw-1", Kind: connection.KindSpeakerWire}); !errors.Is(err, storage.ErrConnectionExists) {
		t.Errorf("a second cable for the sound = %v, want ErrConnectionExists", err)
	}
}

// Deleting a component takes its connections and their derived rows with it,
// and marks what depended on it, and what it was plugged into a port of, to be
// checked again.
func TestADeletedComponentTakesItsConnections(t *testing.T) {
	t.Parallel()
	r := newConnRig(t, "sw", "pdu", "codec", "tv", "card")
	for comp, spec := range map[string]storagetest.Link{
		"codec": {Upstream: "sw", Kind: connection.KindNetworkLink, Port: "ge1"}, "sw": {Upstream: "pdu", Kind: connection.KindPowerCord, Port: "1"},
		"tv": {Upstream: "codec", Kind: connection.KindHDMICable}, "card": {Upstream: "sw", Kind: storage.DependencyHost},
	} {
		if err := r.create(comp, spec); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.gw.DeleteComponent(r.ctx, r.actor, "sw", r.all, r.all, storage.Edits{Components: r.all, Systems: r.all}); err != nil {
		t.Fatal(err)
	}
	same(t, "connections", r.live(t), "codec>tv hdmi-cable > hand")
	same(t, "rows of a connection that is gone", textRows(t, r.conn, `select count(*)::text from connection_relationship`), "1")
	same(t, "marked to check again", textRows(t, r.conn, `select distinct c.name from alarm_root_recheck_due d join component c on c.id = d.component_id order by 1`), "card", "codec", "pdu")
	checkEdges(t, r.conn)
}

// The audit row and the write are one transaction: when the row cannot be
// written, nothing else is.
func TestAConnectionIsNotWrittenWithoutItsAuditRow(t *testing.T) {
	t.Parallel()
	r := newConnRig(t, "sw", "box", "cam", "tv")
	path, host := storagetest.Link{Upstream: "sw", Kind: connection.KindNetworkLink}, storagetest.Link{Upstream: "box", Kind: storage.DependencyHost}
	if err := errors.Join(r.create("cam", path), r.create("cam", host)); err != nil {
		t.Fatal(err)
	}
	image := func() []string {
		return textRows(t, r.conn, `select r::text from connection_relationship r union all select r::text from connection_claim r
			union all select r::text from connection_edge r union all select r::text from component_dependency r order by 1`)
	}
	before := image()
	mustExec(t, r.conn, `create function no_audit() returns trigger language plpgsql as $$ begin raise exception 'no audit today'; end $$`)
	mustExec(t, r.conn, `create trigger no_audit before insert on audit_log for each row execute function no_audit()`)
	_, _, move := r.gw.ExportWriteConnection(r.ctx, r.actor, storage.ExportConnection{Kind: connection.KindNetworkLink, From: r.ids["sw"], FromPort: "ge9", To: r.ids["cam"], By: "proposal"})
	for what, err := range map[string]error{
		"make": r.create("tv", path), "make a host link": r.create("tv", host), "move": move,
		"end":             storagetest.Disconnect(r.ctx, r.gw, r.actor, "cam", connection.KindNetworkLink, "sw", r.all),
		"end a host link": storagetest.Disconnect(r.ctx, r.gw, r.actor, "cam", storage.DependencyHost, "box", r.all),
	} {
		if err == nil || !strings.Contains(err.Error(), "no audit today") {
			t.Errorf("%s with no audit row = %v, want it refused", what, err)
		}
	}
	same(t, "rows", image(), before...)
}

// The catalog tables hold what the code declares, after a second boot too, and
// a row someone changed by hand is put back.
func TestTheBootSeedOwnsTheConnectionCatalog(t *testing.T) {
	t.Parallel()
	r := newConnRig(t)
	mustExec(t, r.conn, `update connection_kind set reached_through = true where name = 'power-cord'`)
	mustExec(t, r.conn, `insert into connection_kind_protocol (kind, protocol, direction, provider) values ('network-link', 'poe', 'forward', 'from')`)
	if err := seed.Run(r.ctx, r.gw); err != nil {
		t.Fatal(err)
	}
	var kinds, carried, media, protocols []string
	for _, k := range connection.Kinds() {
		kinds = append(kinds, fmt.Sprintf("%s %s %t", k.Name, k.Medium, k.ReachedThrough))
		for _, c := range k.Carries {
			carried = append(carried, strings.Join([]string{k.Name, c.Protocol, c.Direction, c.Provider}, " "))
		}
	}
	for _, m := range connection.Media() {
		media = append(media, m.Name)
	}
	for _, p := range connection.Protocols() {
		protocols = append(protocols, p.Name)
	}
	for _, c := range []struct {
		table, sql string
		want       []string
	}{
		{"media", `select name from connection_medium`, media},
		{"protocols", `select name from connection_protocol`, protocols},
		{"kinds", `select name || ' ' || medium || ' ' || reached_through from connection_kind`, kinds},
		{"what a kind carries", `select kind || ' ' || protocol || ' ' || direction || ' ' || provider from connection_kind_protocol`, carried},
	} {
		got := textRows(t, r.conn, c.sql)
		slices.Sort(got)
		slices.Sort(c.want)
		same(t, c.table, got, c.want...)
	}
}

// The reads of connection_edge that run with every alarm, command, poll and
// simulator pull find their few rows by an index, in a fleet of 20,000 links.
func TestTheHotReadsNeverScanEveryConnection(t *testing.T) {
	t.Parallel()
	r := newConnRig(t, "core")
	for _, sql := range []string{
		`insert into component (name, product_id) select 'hub-' || i, (select id from product where name = 'generic-device') from generate_series(1, 400) i`,
		`insert into component (name, product_id) select 'leaf-' || i, (select id from product where name = 'generic-device') from generate_series(1, 9600) i`,
		networkLinksSQL(`from component c join component u on u.name = 'core' where c.name like 'hub-%'`),
		networkLinksSQL(`from component c join component u on u.name = 'hub-' || (substr(c.name, 6)::int % 400 + 1) where c.name like 'leaf-%'`),
		networkLinksSQL(`from component c join component u on u.name = 'hub-' || ((substr(c.name, 6)::int + 7) % 400 + 1) where c.name like 'leaf-%'`),
		`update connection_edge e set provider_port = 'ge' || n from (select ctid, row_number() over (partition by provider_component_id) n from connection_edge) x where x.ctid = e.ctid`,
		`delete from alarm_root_recheck_due`,
		`analyze component, connection_edge`,
	} {
		mustExec(t, r.conn, sql)
	}
	mustExec(t, r.conn, unreachableSQL, "hub-9")
	alarm := scalar(t, r.conn, `select id::text from alarm`)
	hub := scalar(t, r.conn, `select id::text from component where name = 'hub-9'`)
	r.ids["hub-9"], r.ids["leaf-8"] = hub, scalar(t, r.conn, `select id::text from component where name = 'leaf-8'`)
	r.endpoint(t, "hub-9", "icmp", false)
	leaf := r.endpoint(t, "leaf-8", "icmp", false)
	// Every other component is polled too, or the planner starts from the two
	// endpoints there are and no read looks wrong.
	mustExec(t, r.conn, `insert into endpoint select (jsonb_populate_record(e, jsonb_build_object('id', uuidv7(), 'component', c.id))).*
		from endpoint e, component c where e.id = '`+leaf+`' and not exists (select 1 from endpoint x where x.component = c.id)`)
	mustExec(t, r.conn, `analyze endpoint`)
	scans, err := r.gw.ExportEdgeScans(r.ctx, hub, "ge3", leaf, r.outpost, alarm)
	if err != nil {
		t.Fatal(err)
	}
	for read, n := range scans {
		if n != 0 {
			t.Errorf("%s read all of connection_edge %d times, want its index", read, n)
		}
	}
}
