package storage_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/migrate"
	"github.com/hyperscaleav/omniglass/internal/relationship"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// A connection is a relationship type (#4165): made, read, ended and purged
// with the others.

// cable is a connection to make from up to down.
func cable(kind, up, port, down string) storage.RelationshipSpec {
	return storage.RelationshipSpec{Type: relationship.TypeConnection, Kind: kind, Upstream: up, UpstreamInstance: port,
		DownstreamKind: relationship.KindComponent, Downstream: down, By: relationship.ByHand}
}

// only is every right over the components named and no other.
func (r *connRig) only(names ...string) scope.Set {
	s := scope.Set{}
	for _, n := range names {
		s.IDs = append(s.IDs, r.ids[n])
	}
	return s
}

func TestAConnectionIsMadeListedEndedAndPurgedAsARelationship(t *testing.T) {
	t.Parallel()
	r := newConnRig(t, "pdu", "tv")
	sc := storagetest.LinkScopes(r.all)
	made, err := r.gw.CreateRelationship(r.ctx, r.actor, cable(connection.KindPowerCord, "pdu", "3", "tv"), sc)
	if err != nil {
		t.Fatal(err)
	}
	if made.Type != "connection" || made.Kind != connection.KindPowerCord || made.UpstreamName != "pdu" || made.UpstreamInstance != "3" ||
		made.DownstreamName != "tv" || made.By != "hand" || len(made.Carries) != 1 || made.Carries[0].Protocol != "ac_power" {
		t.Fatalf("made = %+v, want a power cord from pdu's outlet 3 to tv, carrying AC power", made)
	}
	for _, comp := range []string{"pdu", "tv"} {
		l, err := r.gw.ListComponentRelationships(r.ctx, comp, "", sc)
		if err != nil {
			t.Fatal(err)
		}
		if len(l.Relationships) != 1 || l.Relationships[0].ID != made.ID || l.Relationships[0].Kind != connection.KindPowerCord || len(l.Relationships[0].Carries) != 1 {
			t.Errorf("%s lists %+v, want the power cord with what it carries", comp, l.Relationships)
		}
	}
	if err := r.gw.PurgeRelationship(r.ctx, r.actor, made.ID, sc); !errors.Is(err, storage.ErrRelationshipNotEnded) {
		t.Errorf("a purge while it is live = %v, want ErrRelationshipNotEnded", err)
	}
	if err := r.gw.EndRelationship(r.ctx, r.actor, made.ID, sc); err != nil {
		t.Fatal(err)
	}
	if err := r.gw.EndRelationship(r.ctx, r.actor, made.ID, sc); !errors.Is(err, storage.ErrRelationshipEnded) {
		t.Errorf("a second end = %v, want ErrRelationshipEnded", err)
	}
	history := `select concat_ws(' ', change, upstream_name, upstream_instance, downstream_name, by, extra->>'kind') from relationship_history where relationship_id = '` + made.ID + `' order by id`
	same(t, "its history", textRows(t, r.conn, history), "created pdu 3 tv hand power-cord", "ended pdu 3 tv hand power-cord")
	same(t, "its audit", textRows(t, r.conn, `select verb || ' ' || coalesce(new->>'kind', '') from audit_log where resource = 'relationship' and resource_id = '`+made.ID+`' order by ts, id`),
		"create power-cord", "end power-cord")
	if err := r.gw.PurgeRelationship(r.ctx, r.actor, made.ID, sc); err != nil {
		t.Fatal(err)
	}
	same(t, "its history once purged", textRows(t, r.conn, history))
	same(t, "connections once purged", textRows(t, r.conn, `select id::text from connection_relationship`))
	checkEdges(t, r.conn)
}

func TestAConnectionOfTheWrongShapeIsRefused(t *testing.T) {
	t.Parallel()
	r := newConnRig(t, "pdu", "tv")
	sc := storagetest.LinkScopes(r.all)
	with := func(s storage.RelationshipSpec, change func(*storage.RelationshipSpec)) storage.RelationshipSpec {
		change(&s)
		return s
	}
	cord := cable(connection.KindPowerCord, "pdu", "3", "tv")
	for what, c := range map[string]struct {
		spec storage.RelationshipSpec
		want error
		says string
	}{
		"a power cord with no outlet": {cable(connection.KindPowerCord, "pdu", "", "tv"), storage.ErrConnectionInvalid, "outlet"},
		"no kind":                     {cable("", "pdu", "3", "tv"), storage.ErrConnectionInvalid, "kind"},
		"a kind nobody ships":         {cable("not-a-connection-kind", "pdu", "3", "tv"), storage.ErrConnectionInvalid, `"not-a-connection-kind"`},
		"a component to itself":       {cable(connection.KindNetworkLink, "tv", "", "tv"), storage.ErrConnectionInvalid, "itself"},
		"a port too long":             {cable(connection.KindNetworkLink, "pdu", strings.Repeat("p", 65), "tv"), storage.ErrConnectionInvalid, "64"},
		"a record":                    {with(cord, func(s *storage.RelationshipSpec) { s.Key, s.Value = "ucc-room-id", "r1" }), storage.ErrConnectionInvalid, "key"},
		"a system at one end":         {with(cord, func(s *storage.RelationshipSpec) { s.DownstreamKind = "system" }), storage.ErrRelationshipEndKind, ""},
		"a kind on another type":      {with(manageRoom("r1", "tv"), func(s *storage.RelationshipSpec) { s.Kind = connection.KindPowerCord }), storage.ErrRelationshipKind, ""},
	} {
		if _, err := r.gw.CreateRelationship(r.ctx, r.actor, c.spec, sc); !errors.Is(err, c.want) || !strings.Contains(fmt.Sprint(err), c.says) {
			t.Errorf("%s = %v, want %v naming %q", what, err, c.want, c.says)
		}
	}
	if _, err := r.gw.CreateRelationship(r.ctx, r.actor, cable(connection.KindNetworkLink, "pdu", strings.Repeat("é", 64), "tv"), sc); err != nil {
		t.Errorf("a port of 64 characters = %v, want it made", err)
	}
	if _, err := r.gw.ListRelationships(r.ctx, storage.RelationshipFilter{Type: relationship.TypeConnection}, sc); !errors.Is(err, storage.ErrConnectionListNeedsEnd) {
		t.Errorf("every connection of the fleet = %v, want ErrConnectionListNeedsEnd", err)
	}
	all, err := r.gw.ListRelationships(r.ctx, storage.RelationshipFilter{}, sc)
	if err != nil || len(all.Relationships) != 0 {
		t.Errorf("the fleet's list of every type = %+v, %v; want it to leave connections out", all, err)
	}
}

// Making one takes update and command on both ends. Ending one takes update on
// either.
func TestAConnectionTakesRightsOnBothEndsToMakeAndEitherToEnd(t *testing.T) {
	t.Parallel()
	r := newConnRig(t, "pdu", "tv")
	full := storagetest.LinkScopes(r.all)
	cord := cable(connection.KindPowerCord, "pdu", "3", "tv")
	for missing, sc := range map[string]storage.RelationshipScopes{
		"command:issue on the downstream component tv":    {ComponentRead: r.all, ComponentUpdate: r.all, ComponentCommand: r.only("pdu")},
		"command:issue on the upstream component pdu":     {ComponentRead: r.all, ComponentUpdate: r.all, ComponentCommand: r.only("tv")},
		"component:update on the upstream component pdu":  {ComponentRead: r.all, ComponentUpdate: r.only("tv"), ComponentCommand: r.all},
		"component:update on the downstream component tv": {ComponentRead: r.all, ComponentUpdate: r.only("pdu"), ComponentCommand: r.all},
	} {
		_, err := r.gw.CreateRelationship(r.ctx, r.actor, cord, sc)
		var rights *storage.LinkRightsError
		if !errors.As(err, &rights) || err.Error() != "storage: a link needs "+missing {
			t.Errorf("without %s = %v, want it refused for that alone", missing, err)
		}
	}
	for _, end := range []string{"pdu", "tv"} {
		made, err := r.gw.CreateRelationship(r.ctx, r.actor, cord, full)
		if err != nil {
			t.Fatal(err)
		}
		neither := storage.RelationshipScopes{ComponentRead: r.all, ComponentCommand: r.all}
		if err := r.gw.EndRelationship(r.ctx, r.actor, made.ID, neither); !errors.Is(err, storage.ErrRelationshipForbidden) {
			t.Errorf("ending it with update on neither end = %v, want ErrRelationshipForbidden", err)
		}
		// Update on one end is enough, with no command and no read of the other.
		if err := r.gw.EndRelationship(r.ctx, r.actor, made.ID, storage.RelationshipScopes{ComponentRead: r.only(end), ComponentUpdate: r.only(end)}); err != nil {
			t.Errorf("ending it with update on %s alone = %v, want it ended", end, err)
		}
	}
}

// Approving a proposed connection makes it, so it takes the same rights.
func TestAcceptingAProposalTakesTheRightsOfMakingTheConnection(t *testing.T) {
	t.Parallel()
	r := newConnRig(t, "sw", "cam")
	id := scalar(t, r.conn, `insert into dependency_proposal (component_id, upstream_id, kind, port, source)
		values ('`+r.ids["cam"]+`', '`+r.ids["sw"]+`', 'path', 'ge1', 'switch-tables') returning id::text`)
	sc := storage.RelationshipScopes{ComponentRead: r.all, ComponentUpdate: r.only("cam"), ComponentCommand: r.only("cam")}
	_, _, err := r.gw.AcceptDependencyProposal(r.ctx, r.actor, id, sc)
	var rights *storage.LinkRightsError
	if !errors.As(err, &rights) || len(rights.Missing) != 2 {
		t.Fatalf("accept with no rights on the switch = %v, want both of them named", err)
	}
	same(t, "connections", r.live(t))
	p, made, err := r.gw.AcceptDependencyProposal(r.ctx, r.actor, id, storagetest.LinkScopes(r.all))
	if err != nil || p.State != storage.ProposalAccepted || made.By != relationship.ByProposal || made.Kind != connection.KindNetworkLink {
		t.Fatalf("accept = %+v, %+v, %v; want a network link made by a proposal", p, made, err)
	}
}

// A reader sees the name and the port of what feeds a component they can open,
// and nothing else of it. What a component feeds that they cannot open is left
// out.
func TestWhatFeedsAComponentIsNamedToAReaderWhoCannotOpenIt(t *testing.T) {
	t.Parallel()
	r := newConnRig(t, "pdu", "tv", "lamp", "sw")
	mustExec(t, r.conn, `update component set label = 'Rack PDU' where name = 'pdu'`)
	full := storagetest.LinkScopes(r.all)
	for _, c := range []storage.RelationshipSpec{cable(connection.KindPowerCord, "pdu", "3", "tv"), cable(connection.KindPowerCord, "pdu", "4", "lamp"),
		cable(connection.KindNetworkLink, "sw", "ge2", "tv"), cable(connection.KindHDMICable, "tv", "", "lamp")} {
		if _, err := r.gw.CreateRelationship(r.ctx, r.actor, c, full); err != nil {
			t.Fatal(err)
		}
	}
	say := func(l *storage.RelationshipList) []string {
		var out []string
		for _, x := range l.Relationships {
			out = append(out, fmt.Sprintf("%s(%s) %s %s id=%t hidden=%t > %s", x.UpstreamName, x.UpstreamLabel, x.Kind, x.UpstreamInstance, x.UpstreamID != "", x.UpstreamHidden, x.DownstreamName))
		}
		slices.Sort(out)
		return out
	}
	tvOnly := storage.RelationshipScopes{ComponentRead: r.only("tv")}
	list, err := r.gw.ListComponentRelationships(r.ctx, "tv", "", tvOnly)
	if err != nil {
		t.Fatal(err)
	}
	same(t, "the tv, to a reader of the tv alone", say(list), "pdu(Rack PDU) power-cord 3 id=false hidden=true > tv", "sw(Generic Device) network-link ge2 id=false hidden=true > tv")
	list, err = r.gw.ListRelationships(r.ctx, storage.RelationshipFilter{Type: relationship.TypeConnection, DownstreamKind: "component", Downstream: "tv"}, tvOnly)
	if err != nil {
		t.Fatal(err)
	}
	same(t, "the same through the fleet's list", say(list), "pdu(Rack PDU) power-cord 3 id=false hidden=true > tv", "sw(Generic Device) network-link ge2 id=false hidden=true > tv")

	pduAndTV := storage.RelationshipScopes{ComponentRead: r.only("pdu", "tv")}
	list, err = r.gw.ListComponentRelationships(r.ctx, "pdu", "", pduAndTV)
	if err != nil {
		t.Fatal(err)
	}
	same(t, "the pdu, to a reader who cannot open the lamp", say(list), "pdu(Rack PDU) power-cord 3 id=true hidden=false > tv")
	// Naming the hidden end does not find it.
	if _, err := r.gw.ListRelationships(r.ctx, storage.RelationshipFilter{Type: relationship.TypeConnection, UpstreamKind: "component", Upstream: "pdu"}, tvOnly); err == nil {
		t.Error("a list by an upstream the reader cannot open answered, want it not found")
	}
}

// A connection that carries something nobody provides feeds neither end, so its
// upstream is not named to a reader who cannot open it.
func TestATrunkDoesNotNameItsHiddenEnd(t *testing.T) {
	t.Parallel()
	r := newConnRig(t, "sw-1", "sw-2")
	if _, _, err := r.gw.ExportWriteConnection(r.ctx, r.actor, storage.ExportConnection{Kind: connection.KindNetworkLink, From: r.ids["sw-1"], To: r.ids["sw-2"], By: "hand",
		Carries: []connection.Carried{{Protocol: connection.ProtocolNetwork, Direction: "both", Provider: connection.EndNone}}}); err != nil {
		t.Fatal(err)
	}
	l, err := r.gw.ListComponentRelationships(r.ctx, "sw-2", "", storage.RelationshipScopes{ComponentRead: r.only("sw-2")})
	if err != nil || len(l.Relationships) != 0 {
		t.Errorf("the far switch's list = %+v, %v; want nothing", l, err)
	}
}

// A network link shows PoE while the port it comes from says it is giving
// power, though it was made before the switch had reported anything.
func TestALinkShowsPoEOnceThePortSaysItGivesPower(t *testing.T) {
	t.Parallel()
	r := newSwitchRig(t)
	all := scope.Set{All: true}
	if _, err := storagetest.Connect(context.Background(), r.gw, r.actor, "cam-r", storagetest.Link{Upstream: "sw-r", Kind: connection.KindNetworkLink, Port: "ge2"}, all); err != nil {
		t.Fatal(err)
	}
	carries := func(read scope.Set) []string {
		t.Helper()
		l, err := r.gw.ListComponentRelationships(context.Background(), "cam-r", relationship.TypeConnection, storagetest.LinkScopes(read))
		if err != nil || len(l.Relationships) != 1 {
			t.Fatalf("the camera's connections = %+v, %v; want one", l, err)
		}
		var out []string
		for _, c := range l.Relationships[0].Carries {
			out = append(out, strings.Join([]string{c.Protocol, c.Direction, c.Provider}, " "))
		}
		return out
	}
	same(t, "before the first PoE reading", carries(all), "network both from")
	power := func(watts float64) {
		t.Helper()
		r.land(t, "sw-r", "ports", map[string]map[string]any{"ge2": {"link-state": "up", "port-poe-power": watts}, "ge3": {"link-state": "up", "port-poe-power": 9.5}}, []string{"ge2", "ge3"})
	}
	power(0)
	same(t, "while the port gives none", carries(all), "network both from")
	power(4.5)
	same(t, "once it gives power", carries(all), "network both from", "poe forward from")
	same(t, "to a reader who cannot open the switch", carries(scope.Set{IDs: []string{r.ids["cam-r"]}}), "network both from")
	power(0)
	same(t, "once it stops", carries(all), "network both from")
	power(4.5)
	same(t, "once it gives power again", carries(all), "network both from", "poe forward from")
	r.exec(t, `delete from endpoint where component = $1::uuid`, r.ids["sw-r"])
	same(t, "once nothing reads the switch", carries(all), "network both from")
	same(t, "what is stored", textRows(t, connectDSN(t, r.dsn), `select protocol from connection_relationship_protocol`), "network")
}

const (
	connectionTypeVersion = "20261229202910"
)

// A connection made before the upgrade says how it was made and has its
// history, and one that had ended keeps both.
func TestConnectionsThatWereThereGainTheirHistory(t *testing.T) {
	t.Parallel()
	r := newConnRig(t, "sw", "cam", "bar", "pdu")
	for _, c := range []storage.RelationshipSpec{cable(connection.KindNetworkLink, "sw", "ge1", "cam"), cable(connection.KindNetworkLink, "sw", "ge2", "bar"), cable(connection.KindPowerCord, "pdu", "1", "bar")} {
		if _, err := r.gw.CreateRelationship(r.ctx, r.actor, c, storagetest.LinkScopes(r.all)); err != nil {
			t.Fatal(err)
		}
	}
	mustExec(t, r.conn, `insert into dependency_proposal (component_id, upstream_id, kind, port, source, state, decided_at) values ($1::uuid, $2::uuid, 'path', 'ge2', 'switch-tables', 'accepted', now())`, r.ids["bar"], r.ids["sw"])
	if err := storagetest.Disconnect(r.ctx, r.gw, r.actor, "bar", connection.KindPowerCord, "pdu", r.all); err != nil {
		t.Fatal(err)
	}
	connections := func() []string {
		return textRows(t, r.conn, `select (to_jsonb(c) - 'by')::text from connection_relationship c order by id`)
	}
	before := connections()
	if err := migrate.RollbackBelow(r.dsn, connectionTypeVersion); err != nil {
		t.Fatalf("migrate down: %v", err)
	}
	same(t, "history once down", textRows(t, r.conn, `select change from relationship_history where relationship_type = 'connection'`))
	if err := migrate.Run(r.dsn); err != nil {
		t.Fatalf("migrate up: %v", err)
	}
	same(t, "connections", connections(), before...)
	same(t, "history", textRows(t, r.conn, `select concat_ws(' ', h.change, h.upstream_name, h.upstream_instance, h.downstream_name, h.by, h.extra->>'kind',
			case h.change when 'created' then h.at = c.created_at else h.at = c.ended_at end)
		from relationship_history h join connection_relationship c on c.id = h.relationship_id order by 1`),
		"created pdu 1 bar hand power-cord t", "created sw ge1 cam hand network-link t", "created sw ge2 bar proposal network-link t", "ended pdu 1 bar hand power-cord t")
}
