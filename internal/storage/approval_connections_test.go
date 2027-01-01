package storage_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/relationship"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// The connections a switch proposes are items in Approvals (#4167), decided as
// any other is.

// scopes is someone who reads some components, edits some and sends commands to
// some.
func (r *switchRig) scopes(read, update, command []string) storage.ApprovalScopes {
	set := func(names []string) (s scope.Set) {
		for _, n := range names {
			s.IDs = append(s.IDs, r.ids[n])
		}
		return s
	}
	return storage.ApprovalScopes{RelationshipScopes: storage.RelationshipScopes{ComponentRead: set(read), ComponentUpdate: set(update), ComponentCommand: set(command)}}
}

// stored is what the table keeps, in port order.
func (r *switchRig) stored(t *testing.T) []string {
	t.Helper()
	return textRows(t, connectDSN(t, r.dsn), `select concat_ws(' ', c.name, p.from_port, p.state) from connection_proposal p
		join component c on c.id = p.to_component_id order by p.from_port, c.name`)
}

func TestASwitchesConnectionsArePendingWithTheirPortAndEvidence(t *testing.T) {
	t.Parallel()
	r := newSwitchRig(t)
	r.neighbors(t, map[string]string{"1": "bar-r@02:00:00:00:00:01", "2": "CAM-R", "4": "printer-9"})
	r.forwarding(t, map[string]string{"1.2.0.0.0.0.1": "1", "1.2.0.0.0.0.77": "4"})
	if n := r.discover(t); n.Switches != 1 || n.Opened != 2 {
		t.Fatalf("pass = %+v, want one switch read and two proposals opened", n)
	}
	same(t, "pending", proposed(r.pending(t, allApprovalScopes())), "bar-r@ge1", "cam-r@ge2")
	bar := r.itemOf(t, "bar-r")
	if bar.Upstream == nil || bar.Upstream.Name != "sw-r" || bar.Subject.Kind != "port" || bar.Subject.Name != "ge1" || !bar.CanApprove || bar.Found != 1 ||
		len(bar.Permissions) != 4 || len(bar.Missing) != 0 || bar.Connection == nil || bar.Connection.Kind != connection.KindNetworkLink || bar.Connection.Port != "ge1" ||
		len(bar.Connection.Ends) != 0 || len(bar.Connection.AlsoProposed) != 0 {
		t.Fatalf("the bar's item = %+v, connection %+v; want a network link from the switch's ge1", bar, bar.Connection)
	}
	var entries []string
	for _, e := range bar.Connection.Evidence {
		entries = append(entries, e.Table+"/"+e.Field+"="+e.Value+"@"+e.Port)
	}
	same(t, "the bar's evidence", entries, "lldpRemTable/lldpRemChassisId=02:00:00:00:00:01@ge1", "lldpRemTable/lldpRemSysName=bar-r@ge1",
		"dot1qTpFdbTable/dot1qTpFdbAddress=02:00:00:00:00:01@ge1")
	// Proposed is not connected, and a second pass over the same tables opens
	// nothing new.
	if ups := r.feeds(t, "bar-r"); len(ups) != 0 {
		t.Fatalf("a pending proposal made a connection: %+v", ups)
	}
	if n := r.discover(t); n.Opened != 0 || r.itemOf(t, "bar-r").ID != bar.ID {
		t.Fatalf("a second pass = %+v, want nothing opened and the same item", n)
	}
}

func TestEveryProposalOfASwitchIsApprovedInOneGo(t *testing.T) {
	t.Parallel()
	r := newSwitchRig(t)
	r.neighbors(t, map[string]string{"1": "bar-r", "2": "cam-r", "3": "tp-r"})
	r.discover(t)
	items, err := r.gw.ListApprovals(t.Context(), storage.ApprovalFilter{Kind: storage.ApprovalProposedConnection, Upstream: "sw-r"}, allApprovalScopes())
	if err != nil || len(items) != 3 {
		t.Fatalf("the switch's items = %v, %v; want three", proposed(items), err)
	}
	for _, res := range r.decide(t, true, allApprovalScopes(), items...) {
		if res.Err != nil || res.RelationshipID == "" {
			t.Errorf("approving %s = %v, connection %q", res.ID, res.Err, res.RelationshipID)
		}
	}
	for comp, port := range map[string]string{"bar-r": "ge1", "cam-r": "ge2", "tp-r": "ge3"} {
		if ups := r.feeds(t, comp); len(ups) != 1 || ups[0].UpstreamName != "sw-r" || ups[0].UpstreamInstance != port || ups[0].By != relationship.ByProposal {
			t.Errorf("%s is fed by %+v, want sw-r on %s", comp, ups, port)
		}
	}
	same(t, "what is kept", r.stored(t), "bar-r ge1 approved", "cam-r ge2 approved", "tp-r ge3 approved")
	same(t, "the audit trail", r.audits(t), "relationship:create", "approval:approve", "relationship:create", "approval:approve", "relationship:create", "approval:approve")
	// It is what the tables say, so nothing is proposed again.
	r.discover(t)
	same(t, "pending after", proposed(r.pending(t, allApprovalScopes())))
	if res := r.decide(t, true, allApprovalScopes(), items[0]); !errors.Is(res[0].Err, storage.ErrApprovalChanged) {
		t.Errorf("approving one again = %v, want ErrApprovalChanged", res[0].Err)
	}
}

// Approving a component found on another port ends its old connection and makes
// the new one, in one transaction, with a row in the audit trail for each.
func TestApprovingAMoveEndsTheOldConnectionAndMakesTheNewOne(t *testing.T) {
	t.Parallel()
	r := newSwitchRig(t)
	r.neighbors(t, map[string]string{"1": "bar-r"})
	r.discover(t)
	first := r.decide(t, true, allApprovalScopes(), r.itemOf(t, "bar-r"))[0]
	if first.Err != nil {
		t.Fatal(first.Err)
	}
	r.neighbors(t, map[string]string{"3": "bar-r"})
	r.discover(t)
	move := r.itemOf(t, "bar-r")
	if want := []storage.EndedConnection{{ID: first.RelationshipID, Kind: connection.KindNetworkLink, Port: "ge1"}}; move.Subject.Name != "ge3" || !slices.Equal(move.Connection.Ends, want) {
		t.Fatalf("the move = %+v, ends %+v; want ge3 ending %+v", move, move.Connection.Ends, want)
	}
	if ups := r.feeds(t, "bar-r"); len(ups) != 1 || ups[0].UpstreamInstance != "ge1" {
		t.Fatalf("a pending move changed the connection: %+v", ups)
	}
	second := r.decide(t, true, allApprovalScopes(), move)[0]
	if second.Err != nil {
		t.Fatal(second.Err)
	}
	// One clock for both, which only one transaction has.
	same(t, "the connections", textRows(t, connectDSN(t, r.dsn), `select concat_ws(' ', c.from_port, c.id = $$`+first.RelationshipID+`$$, c.ended_at is null,
			c.ended_at = (select n.created_at from connection_relationship n where n.id = $$`+second.RelationshipID+`$$)) from connection_relationship c order by c.from_port`),
		"ge1 t f t", "ge3 f t")
	same(t, "the audit trail", r.audits(t), "relationship:create", "approval:approve", "relationship:update", "approval:approve")
	same(t, "what the approval says it ended", textRows(t, connectDSN(t, r.dsn),
		`select new->'item'->'ends'->>0 from audit_log where resource = 'approval' order by ts desc, id desc limit 1`), first.RelationshipID)
}

// An item says what it would end. Once that changes, the approver has not been
// shown what approving it does, so it is refused and nothing changes.
func TestAProposalWhoseMoveChangedSinceItWasReadIsRefused(t *testing.T) {
	t.Parallel()
	r := newSwitchRig(t)
	r.neighbors(t, map[string]string{"3": "cam-r"})
	r.discover(t)
	was := r.itemOf(t, "cam-r")
	if _, err := storagetest.Connect(t.Context(), r.gw, r.actor, "cam-r", storagetest.Link{Upstream: "sw-r", Kind: connection.KindNetworkLink, Port: "ge2"}, scope.Set{All: true}); err != nil {
		t.Fatal(err)
	}
	for _, approve := range []bool{true, false} {
		if res := r.decide(t, approve, allApprovalScopes(), was); !errors.Is(res[0].Err, storage.ErrApprovalChanged) {
			t.Errorf("approve %v of what is now a move = %v, want ErrApprovalChanged", approve, res[0].Err)
		}
	}
	if ups := r.feeds(t, "cam-r"); len(ups) != 1 || ups[0].UpstreamInstance != "ge2" {
		t.Fatalf("the camera = %+v, want it still on ge2", ups)
	}
	if res := r.decide(t, true, allApprovalScopes(), r.itemOf(t, "cam-r")); res[0].Err != nil {
		t.Fatalf("approving it as read again: %v", res[0].Err)
	}
}

func TestARejectedConnectionStaysRejectedAndOneNoLongerSeenIsWithdrawn(t *testing.T) {
	t.Parallel()
	r := newSwitchRig(t)
	r.neighbors(t, map[string]string{"1": "bar-r", "2": "cam-r"})
	r.discover(t)
	bar, cam := r.itemOf(t, "bar-r"), r.itemOf(t, "cam-r")
	if res := r.decide(t, false, allApprovalScopes(), cam); res[0].Err != nil || res[0].RelationshipID != "" {
		t.Fatalf("reject = %+v", res[0])
	}
	r.discover(t)
	same(t, "pending after the rejection", proposed(r.pending(t, allApprovalScopes())), "bar-r@ge1")
	if ups := r.feeds(t, "cam-r"); len(ups) != 0 {
		t.Fatalf("a rejected proposal made a connection: %+v", ups)
	}
	same(t, "the audit trail", r.audits(t), "approval:reject")
	// The bar leaves the table, so its item goes. The camera is seen on ge4, which
	// nobody rejected.
	r.neighbors(t, map[string]string{"4": "cam-r"})
	if n := r.discover(t); n.Withdrawn != 1 || n.Opened != 1 {
		t.Fatalf("pass = %+v, want one withdrawn and one opened", n)
	}
	same(t, "pending after the change", proposed(r.pending(t, allApprovalScopes())), "cam-r@ge4")
	if res := r.decide(t, true, allApprovalScopes(), cam, bar); !errors.Is(res[0].Err, storage.ErrApprovalChanged) || !errors.Is(res[1].Err, storage.ErrApprovalNotFound) {
		t.Fatalf("approving a rejected one = %v and a withdrawn one = %v, want changed and not found", res[0].Err, res[1].Err)
	}
	// With nothing left to see, everything pending goes.
	r.neighbors(t, map[string]string{})
	r.discover(t)
	same(t, "what is kept", r.stored(t), "cam-r ge2 rejected")
}

// A person sees an item when they may read both of its ends and edit one, and
// is told which rights they lack. To anyone else it does not exist: not in the
// list, and not in the answer to a decision, pending or not.
func TestAProposedConnectionIsToldOnlyToThoseWhoMaySeeBothEnds(t *testing.T) {
	t.Parallel()
	r := newSwitchRig(t)
	r.neighbors(t, map[string]string{"1": "bar-r", "2": "cam-r", "3": "tp-r"})
	r.discover(t)
	items := []storage.Approval{r.itemOf(t, "bar-r"), r.itemOf(t, "cam-r"), r.itemOf(t, "tp-r")}
	// The panel's is decided, which someone who may not see it is not told either.
	r.decide(t, false, allApprovalScopes(), items[2])

	names := func(ms []storage.MissingRight) []string {
		out := []string{}
		for _, m := range ms {
			out = append(out, m.Permission+" on "+m.On.Name)
		}
		return out
	}
	both, one := []string{"sw-r", "bar-r"}, []string{"bar-r"}
	for name, c := range map[string]struct {
		sc      storage.ApprovalScopes
		listed  []string
		lacks   []string
		refused error // of the bar's, nil for one that names rights
	}{
		"edits the bar and reads the switch":      {r.scopes(both, one, one), []string{"bar-r@ge1"}, []string{"component:update on sw-r", "command:issue on sw-r"}, nil},
		"edits both and commands the bar":         {r.scopes(both, both, one), []string{"bar-r@ge1"}, []string{"command:issue on sw-r"}, nil},
		"edits the switch and reads the bar":      {r.scopes(both, []string{"sw-r"}, []string{"sw-r"}), []string{"bar-r@ge1"}, []string{"component:update on bar-r", "command:issue on bar-r"}, nil},
		"edits the bar and cannot see the switch": {r.scopes(one, one, one), nil, nil, storage.ErrApprovalNotFound},
		"edits the switch and cannot see the bar": {r.scopes([]string{"sw-r"}, []string{"sw-r"}, []string{"sw-r"}), nil, nil, storage.ErrApprovalNotFound},
		"reads both and edits neither":            {r.scopes(both, []string{"tp-r"}, both), nil, nil, storage.ErrApprovalNotFound},
	} {
		t.Run(name, func(t *testing.T) {
			listed := r.pending(t, c.sc)
			same(t, "listed", proposed(listed), slices.Concat([]string{}, c.listed)...)
			if len(listed) == 1 {
				same(t, "missing", names(listed[0].Missing), c.lacks...)
				if listed[0].CanApprove {
					t.Error("it may be approved")
				}
			}
			for _, approve := range []bool{true, false} {
				res := r.decide(t, approve, c.sc, items...)
				var rights *storage.LinkRightsError
				if c.refused == nil && errors.As(res[0].Err, &rights) {
					same(t, "the refusal names", names(rights.Missing), c.lacks...)
				} else if c.refused == nil || !errors.Is(res[0].Err, c.refused) {
					t.Errorf("deciding the bar's = %v", res[0].Err)
				}
				for _, res := range res[1:] {
					if !errors.Is(res.Err, storage.ErrApprovalNotFound) {
						t.Errorf("deciding one outside their view = %v, want ErrApprovalNotFound", res.Err)
					}
				}
			}
		})
	}
	same(t, "what is kept", r.stored(t), "bar-r ge1 pending", "cam-r ge2 pending", "tp-r ge3 rejected")
	if ups := r.feeds(t, "bar-r"); len(ups) != 0 {
		t.Errorf("a refused approval made a connection: %+v", ups)
	}
	if res := r.decide(t, true, r.scopes(both, both, both), items...); res[0].Err != nil || !errors.Is(res[1].Err, storage.ErrApprovalNotFound) {
		t.Errorf("with every right on the bar's ends alone: %v and %v, want the first done and the second not found", res[0].Err, res[1].Err)
	}
}

// An update grant can leave out the thing it is given on. The list holds to
// that as a decision does, so an item never shows that can only be refused as
// not found.
func TestTheListHoldsToAnUpdateGrantThatLeavesItsRootOut(t *testing.T) {
	t.Parallel()
	r := newSwitchRig(t)
	r.neighbors(t, map[string]string{"1": "bar-r"})
	r.discover(t)
	sc := r.scopes([]string{"sw-r", "bar-r"}, []string{"bar-r"}, []string{"bar-r"})
	sc.ComponentUpdate.ExcludeRootIDs = []string{r.ids["bar-r"]}
	same(t, "listed", proposed(r.pending(t, sc)))
}

func TestTheFiltersFindAProposedConnectionByEitherEnd(t *testing.T) {
	t.Parallel()
	r := newSwitchRig(t)
	ctx := context.Background()
	conn := connectDSN(t, r.dsn)
	mustExec(t, conn, `insert into location (name, location_type) select 'room-r', id from location_type limit 1`)
	mustExec(t, conn, `update component set location_id = (select id from location where name = 'room-r') where name = 'bar-r'`)
	r.neighbors(t, map[string]string{"1": "bar-r", "2": "cam-r"})
	r.discover(t)
	for _, c := range []struct {
		f    storage.ApprovalFilter
		want []string
	}{
		{storage.ApprovalFilter{}, []string{"bar-r@ge1", "cam-r@ge2"}},
		{storage.ApprovalFilter{Kind: storage.ApprovalFirstMatch}, nil},
		{storage.ApprovalFilter{Upstream: "sw-r"}, []string{"bar-r@ge1", "cam-r@ge2"}},
		{storage.ApprovalFilter{Upstream: "bar-r"}, nil},
		{storage.ApprovalFilter{Component: "sw-r"}, []string{"bar-r@ge1", "cam-r@ge2"}},
		{storage.ApprovalFilter{Component: "cam-r"}, []string{"cam-r@ge2"}},
		{storage.ApprovalFilter{Component: "tp-r"}, nil},
		{storage.ApprovalFilter{Location: "room-r"}, []string{"bar-r@ge1"}},
	} {
		items, err := r.gw.ListApprovals(ctx, c.f, allApprovalScopes())
		if err != nil {
			t.Fatalf("%+v: %v", c.f, err)
		}
		same(t, fmt.Sprintf("%+v", c.f), proposed(items), slices.Concat([]string{}, c.want)...)
	}
}

// The list finds what a person may see in its own query, and a decision looks
// again. The two agree for every kind of grant: an item is listed exactly when
// deciding it is not answered "not found".
func TestTheListAndADecisionAgreeOnWhoMaySeeAnItem(t *testing.T) {
	t.Parallel()
	r := newSwitchRig(t)
	conn := connectDSN(t, r.dsn)
	mustExec(t, conn, `insert into location (name, location_type) select 'room-r', id from location_type limit 1`)
	mustExec(t, conn, `update component set location_id = (select id from location where name = 'room-r') where name in ('bar-r', 'sw-r')`)
	mustExec(t, conn, `update component set parent_id = $1 where name = 'cam-r'`, r.ids["bar-r"])
	mustExec(t, conn, `insert into connection_proposal (from_component_id, from_port, to_component_id, kind, source, port_neighbors)
		select sw.id, c.name, c.id, 'network-link', 'switch-tables', 1 from component c, component sw where sw.name = 'sw-r' and c.name in ('bar-r', 'cam-r', 'tp-r')`)
	room := textRows(t, conn, `select id::text from location where name = 'room-r'`)
	bar, sw, tp := r.ids["bar-r"], r.ids["sw-r"], r.ids["tp-r"]
	grants := map[string]scope.Set{
		"everything":                           {All: true},
		"nothing":                              {},
		"the switch and the bar":               {IDs: []string{sw, bar}},
		"the switch and the bar, bar left out": {IDs: []string{sw, bar}, ExcludeRootIDs: []string{bar}},
		"the switch, switch left out":          {IDs: []string{sw}, ExcludeRootIDs: []string{sw}},
		"only what is left out is named":       {ExcludeRootIDs: []string{bar}},
		"the bar alone and the panel":          {SelfIDs: []string{bar}, IDs: []string{tp}},
		"the bar alone, and left out":          {SelfIDs: []string{bar}, IDs: []string{bar}, ExcludeRootIDs: []string{bar}},
		"the room":                             {LocationIDs: room},
		"the room, bar left out":               {LocationIDs: room, ExcludeRootIDs: []string{bar}},
	}
	all := r.pending(t, allApprovalScopes())
	if len(all) != 3 {
		t.Fatalf("%d items, want 3", len(all))
	}
	seen := 0
	for readName, read := range grants {
		for updateName, update := range grants {
			sc := storage.ApprovalScopes{RelationshipScopes: storage.RelationshipScopes{ComponentRead: read, ComponentUpdate: update}}
			var listed, found []string
			for _, a := range r.pending(t, sc) {
				listed = append(listed, a.ID)
			}
			// No one here may send commands, so nothing is ever decided.
			for i, res := range r.decide(t, false, sc, all...) {
				if res.Err == nil {
					t.Fatalf("reads %s, edits %s: %s was decided", readName, updateName, all[i].ID)
				}
				if !errors.Is(res.Err, storage.ErrApprovalNotFound) {
					found = append(found, all[i].ID)
				}
			}
			slices.Sort(listed)
			slices.Sort(found)
			seen += len(found)
			if !slices.Equal(listed, found) {
				t.Errorf("reads %s, edits %s: %d listed, and a decision finds %d", readName, updateName, len(listed), len(found))
			}
		}
	}
	if seen == 0 {
		t.Error("no grant sees anything, so this compared nothing")
	}
}

// The location filter finds a component where the console says it is: at its own
// location, else its parent's, else where its primary system is. It works that
// out for every pending component at once: nothing runs for each of them, or a
// large fleet's first discovery would slow every refresh of the page.
func TestTheLocationFilterFindsAComponentWhereItIs(t *testing.T) {
	t.Parallel()
	r := newSwitchRig(t)
	conn := connectDSN(t, r.dsn)
	mustExec(t, conn, `insert into location (name, location_type) select n, (select id from location_type limit 1) from unnest(array['floor-r', 'other-r', 'empty-r']) n`)
	mustExec(t, conn, `insert into location (name, location_type, parent_id) select 'room-r', location_type, id from location where name = 'floor-r'`)
	mustExec(t, conn, `insert into system (name, location_id) select 'above-r', id from location where name = 'room-r'`)
	mustExec(t, conn, `insert into system (name, location_id) select 'inside-r', location_id from system where name = 'above-r'`)
	mustExec(t, conn, `insert into membership_relationship (downstream_system_id, upstream_system_id, by)
		select o.id, i.id, 'hand' from system o, system i where o.name = 'above-r' and i.name = 'inside-r'`)
	mustExec(t, conn, `insert into component (name, product_id, location_id) select n, (select id from product limit 1), (select id from location where name = l)
		from (values ('own', 'room-r'), ('elsewhere', 'other-r'), ('nowhere', null), ('in-system', null), ('not-primary', null), ('own-first', 'other-r')) x(n, l)`)
	mustExec(t, conn, `insert into component (name, product_id, parent_id) select 'child', product_id, id from component where name = 'own'`)
	mustExec(t, conn, `insert into component (name, product_id, parent_id) select 'grandchild', product_id, id from component where name = 'child'`)
	mustExec(t, conn, `insert into component (name, product_id, parent_id) select 'child-of-member', product_id, id from component where name = 'in-system'`)
	mustExec(t, conn, `insert into membership_relationship (upstream_component_id, downstream_system_id, is_primary, by)
		select c.id, s.id, c.name <> 'not-primary', 'hand' from component c, system s where s.name = 'inside-r' and c.name in ('in-system', 'not-primary', 'own-first')`)
	mustExec(t, conn, `insert into connection_proposal (from_component_id, from_port, to_component_id, kind, source, port_neighbors)
		select sw.id, 'p-' || c.name, c.id, 'network-link', 'switch-tables', 1 from component c, component sw where sw.name = 'sw-r' and c.name !~ '-r$'`)

	at := func(location string) []string {
		t.Helper()
		items, err := r.gw.ListApprovals(context.Background(), storage.ApprovalFilter{Location: location}, allApprovalScopes())
		if err != nil {
			t.Fatalf("at %s: %v", location, err)
		}
		out := []string{}
		for _, a := range items {
			out = append(out, a.Choices[0].Name)
		}
		slices.Sort(out)
		return out
	}
	for _, location := range []string{"floor-r", "room-r"} {
		same(t, "at "+location, at(location), "child", "grandchild", "in-system", "own")
		same(t, "component_place at "+location, textRows(t, conn, `select c.name from component c join location l on l.id = component_place(c.id)
			where l.name = 'room-r' order by c.name`), at(location)...)
	}
	same(t, "at other-r", at("other-r"), "elsewhere", "own-first")

	mustExec(t, conn, `create or replace function public.component_place(of uuid) returns uuid language plpgsql as $f$ begin raise exception 'run for one component'; end $f$`)
	same(t, "at empty-r", at("empty-r"))
}

// The list keeps the newest. Items the caller may not see, however many, never
// hide an older one they may. A grant that leaves its root out still covers what
// is under the root.
func TestItemsTheCallerMayNotSeeHideNoOlderOne(t *testing.T) {
	t.Parallel()
	r := newSwitchRig(t)
	conn := connectDSN(t, r.dsn)
	mustExec(t, conn, `insert into component (name, product_id) select 'n-' || g, (select id from product limit 1) from generate_series(1, $1::int) g`, storage.ApprovalsMost+1)
	mustExec(t, conn, `insert into connection_proposal (from_component_id, from_port, to_component_id, kind, source, port_neighbors, proposed_at)
		select sw.id, c.name, c.id, 'network-link', 'switch-tables', 1, now() - case when c.name = 'bar-r' then interval '1 day' else interval '0' end
		from component c, component sw where sw.name = 'sw-r' and (c.name = 'bar-r' or c.name like 'n-%')`)
	sc := allApprovalScopes()
	sc.ComponentUpdate = scope.Set{IDs: []string{r.ids["sw-r"], r.ids["bar-r"]}, ExcludeRootIDs: []string{r.ids["sw-r"]}}
	same(t, "listed", proposed(r.pending(t, sc)), "bar-r@bar-r")
	mustExec(t, conn, `update component set parent_id = (select id from component where name = 'n-2') where name = 'bar-r'`)
	mustExec(t, conn, `update component set parent_id = $1 where name = 'n-2'`, r.ids["cam-r"])
	sc.ComponentUpdate = scope.Set{IDs: []string{r.ids["cam-r"]}, ExcludeRootIDs: []string{r.ids["cam-r"]}}
	same(t, "listed under the root left out", proposed(r.pending(t, sc)), "bar-r@bar-r", "n-2@n-2")
}

// A switch that sees one device on a port can propose two components there, when
// the device gives two names. At most one is right, so each item says so, to
// someone who may see the other.
func TestTwoComponentsOnAPortWithOneNeighborSaySo(t *testing.T) {
	t.Parallel()
	r := newSwitchRig(t)
	two := func(chassis string) {
		t.Helper()
		r.read(t, "neighbors", map[string]map[string]string{
			"0.2.1": {"lldp-neighbor-name": "cam-r", "lldp-neighbor-chassis-id": "02:00:00:00:00:44"},
			"0.2.2": {"lldp-neighbor-name": "tp-r", "lldp-neighbor-chassis-id": chassis}})
		r.discover(t)
		same(t, "pending", proposed(r.pending(t, allApprovalScopes())), "cam-r@ge2", "tp-r@ge2")
	}
	also := func(sc storage.ApprovalScopes) []string {
		var out []string
		for _, a := range r.pending(t, sc) {
			for _, o := range a.Connection.AlsoProposed {
				out = append(out, a.Choices[0].Name+" with "+o.Name)
			}
		}
		slices.Sort(out)
		return out
	}
	two("02:00:00:00:00:45")
	same(t, "with two neighbors on the port", also(allApprovalScopes()))
	two("02:00:00:00:00:44")
	same(t, "with one neighbor on the port", also(allApprovalScopes()), "cam-r with tp-r", "tp-r with cam-r")
	camOnly := []string{"sw-r", "cam-r"}
	same(t, "to someone who cannot see the panel", also(r.scopes(camOnly, camOnly, camOnly)))
	r.decide(t, false, allApprovalScopes(), r.itemOf(t, "tp-r"))
	same(t, "once one is rejected", also(allApprovalScopes()))
}

// Making a connection by hand withdraws the pending proposal of exactly that one
// at once. The same component on another port stays pending.
func TestAConnectionMadeByHandWithdrawsItsProposalAtOnce(t *testing.T) {
	t.Parallel()
	r := newSwitchRig(t)
	ctx := context.Background()
	r.neighbors(t, map[string]string{"1": "bar-r", "2": "cam-r"})
	r.discover(t)
	if err := storagetest.ProposeNetworkLink(ctx, connectDSN(t, r.dsn), r.ids["sw-r"], "ge9", r.ids["cam-r"]); err != nil {
		t.Fatal(err)
	}
	if _, err := storagetest.Connect(ctx, r.gw, r.actor, "cam-r", storagetest.Link{Upstream: "sw-r", Kind: connection.KindNetworkLink, Port: "ge2"}, scope.Set{All: true}); err != nil {
		t.Fatal(err)
	}
	same(t, "pending", proposed(r.pending(t, allApprovalScopes())), "bar-r@ge1", "cam-r@ge9")
	if n := r.discover(t); n.Opened != 0 {
		t.Errorf("the next pass = %+v, want nothing opened", n)
	}
}

func TestAnItemIDThatNamesNoProposalIsNotFound(t *testing.T) {
	t.Parallel()
	r := newSwitchRig(t)
	r.neighbors(t, map[string]string{"1": "bar-r"})
	r.discover(t)
	id := r.itemOf(t, "bar-r").ID
	parts := strings.Split(id, "~")
	for given, want := range map[string]error{
		"proposed_connection": storage.ErrApprovalNotFound, "proposed_connection~": storage.ErrApprovalNotFound, "proposed_connection~x~y": storage.ErrApprovalNotFound,
		strings.Replace(id, parts[1], "01936b52-8c1e-7a4b-9f3d-2a6c8e0b4d17", 1): storage.ErrApprovalNotFound,
		parts[0] + "~" + parts[1] + "~":                                          storage.ErrApprovalChanged, id + "~x": storage.ErrApprovalNotFound,
	} {
		if res := r.decide(t, true, allApprovalScopes(), storage.Approval{ID: given}); !errors.Is(res[0].Err, want) {
			t.Errorf("%q = %v, want %v", given, res[0].Err, want)
		}
	}
	res, err := r.gw.ApproveApprovals(t.Context(), r.actor, []storage.ApprovalDecision{{ID: id, Choice: r.ids["cam-r"]}}, allApprovalScopes())
	if err != nil || !errors.Is(res[0].Err, storage.ErrApprovalChoice) {
		t.Errorf("a choice it does not offer = %+v, %v; want ErrApprovalChoice", res, err)
	}
}

// An approval and a create of one connection, racing, never deadlock: one makes
// it and the other is told so.
func TestARacingApprovalAndCreateOfOneConnectionNeverDeadlock(t *testing.T) {
	t.Parallel()
	r := newSwitchRig(t)
	ctx := context.Background()
	every := scope.Set{All: true}
	for i := range 15 {
		r.neighbors(t, map[string]string{"2": "cam-r"})
		r.discover(t)
		item := r.itemOf(t, "cam-r")
		errs := make(chan error, 2)
		go func() {
			res, err := r.gw.ApproveApprovals(ctx, r.actor, []storage.ApprovalDecision{{ID: item.ID}}, allApprovalScopes())
			if err == nil {
				err = res[0].Err
			}
			errs <- err
		}()
		go func() {
			_, err := storagetest.Connect(ctx, r.gw, r.actor, "cam-r", storagetest.Link{Upstream: "sw-r", Kind: connection.KindNetworkLink, Port: "ge2"}, every)
			errs <- err
		}()
		for range 2 {
			if err := <-errs; err != nil && !errors.Is(err, storage.ErrConnectionExists) && !errors.Is(err, storage.ErrApprovalNotFound) {
				t.Fatalf("round %d: %v", i, err)
			}
		}
		if err := storagetest.Disconnect(ctx, r.gw, r.actor, "cam-r", connection.KindNetworkLink, "sw-r", every); err != nil {
			t.Fatalf("round %d: reset: %v", i, err)
		}
	}
}

// A connection that would close a loop is refused, and stays pending: nothing
// half made is left.
func TestApprovingAConnectionThatClosesALoopIsRefusedAndStaysPending(t *testing.T) {
	t.Parallel()
	r := newSwitchRig(t)
	if _, err := storagetest.Connect(t.Context(), r.gw, r.actor, "sw-r", storagetest.Link{Upstream: "cam-r", Kind: connection.KindNetworkLink, Port: "1"}, scope.Set{All: true}); err != nil {
		t.Fatal(err)
	}
	r.neighbors(t, map[string]string{"1": "bar-r", "2": "cam-r"})
	r.discover(t)
	res := r.decide(t, true, allApprovalScopes(), r.itemOf(t, "cam-r"), r.itemOf(t, "bar-r"))
	if !errors.Is(res[0].Err, storage.ErrConnectionLoop) || res[1].Err != nil {
		t.Fatalf("the loop = %v and the other = %v, want the loop refused and the other done", res[0].Err, res[1].Err)
	}
	same(t, "pending", proposed(r.pending(t, allApprovalScopes())), "cam-r@ge2")
}
