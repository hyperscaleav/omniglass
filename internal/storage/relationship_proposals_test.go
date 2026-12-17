package storage_test

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// Listing, accepting and dismissing relationship proposals (#3634).

// propose writes an open proposal from a join, as a source will.
func (f relFixture) propose(t *testing.T, spec storage.RelationshipSpec) string {
	t.Helper()
	var id string
	if err := f.conn.QueryRow(f.ctx, `insert into relationship_proposal (relationship_type, upstream_component_id, upstream_instance, downstream_component_id,
			downstream_system_id, downstream_instance, key_id, value, carries, source, evidence)
		select $1, u.id, nullif($3, ''), (select id from component where $4 <> 'system' and name = $5), (select id from system where $4 = 'system' and name = $5),
			nullif($6, ''), (select id from property_type where name = nullif($7, '')), nullif($8, ''), nullif($9, ''), 'neighbor-table', '[{"property":"mac-address"}]'
		from component u where u.name = $2 returning id::text`,
		spec.Type, spec.Upstream, spec.UpstreamInstance, spec.DownstreamKind, spec.Downstream, spec.DownstreamInstance, spec.Key, spec.Value, spec.Carries).Scan(&id); err != nil {
		t.Fatalf("propose %+v: %v", spec, err)
	}
	return id
}

func (f relFixture) proposals(t *testing.T, fl storage.RelationshipProposalFilter, sc storage.RelationshipScopes) ([]string, int) {
	t.Helper()
	l, err := f.gw.ListRelationshipProposals(f.ctx, fl, sc)
	if err != nil {
		t.Fatalf("list %+v: %v", fl, err)
	}
	var out []string
	for _, p := range l.Proposals {
		out = append(out, fmt.Sprintf("%s %s/%s %s %s", p.Type, p.UpstreamName, p.UpstreamInstance, p.DownstreamName, p.State))
	}
	return out, l.Hidden
}

func TestAcceptingAProposalMakesItsRelationship(t *testing.T) {
	t.Parallel()
	f := managedFixture(t, "up-1", "down-1")
	power := join("power", "up-1", "3", "down-1")
	power.DownstreamInstance = "psu-1"
	signal := join("signal", "up-1", "out-1", "down-1")
	signal.Carries = "audio"
	record := manage("up-1", "R-9", "down-1")
	record.UpstreamInstance = "R-9"
	observed := observe("R-1", "room-a")
	observed.UpstreamInstance = "R-1"
	for _, spec := range []storage.RelationshipSpec{power, join("connection", "up-1", "ge1", "down-1"), join("host", "up-1", "2", "down-1"),
		signal, join("management", "up-1", "p1", "down-1"), record, observed} {
		id := f.propose(t, spec)
		got, err := f.gw.AcceptRelationshipProposal(f.ctx, f.actor, id, allRelScopes())
		if err != nil {
			t.Errorf("accept the %s: %v", spec.Type, err)
			continue
		}
		r := got.Relationship
		if r.Type != spec.Type || r.By != "proposal" || r.UpstreamName != spec.Upstream || r.UpstreamInstance != spec.UpstreamInstance || r.DownstreamName != spec.Downstream ||
			textOr(r.DownstreamInstance) != spec.DownstreamInstance || r.Carries != spec.Carries || r.Key != spec.Key || r.Value != spec.Value || got.Ended != nil {
			t.Errorf("accepting made %+v\n from %+v", r, spec)
		}
		if got.Proposal.State != "accepted" || got.Proposal.DecidedAt == nil {
			t.Errorf("the accepted proposal = %+v", got.Proposal)
		}
		if a := f.relAudits(t, r.ID); !slices.Equal(a, []string{"relationship:create"}) {
			t.Errorf("the %s's audit rows = %v", spec.Type, a)
		}
		if a := f.relAudits(t, id); !slices.Equal(a, []string{"relationship_proposal:accept"}) {
			t.Errorf("the proposal's audit rows = %v", a)
		}
		if h := f.relHistory(t, r.ID); len(h) != 1 {
			t.Errorf("the %s's history = %v", spec.Type, h)
		}
		for _, again := range []func() error{
			func() error {
				_, err := f.gw.AcceptRelationshipProposal(f.ctx, f.actor, id, allRelScopes())
				return err
			},
			func() error {
				_, err := f.gw.DismissRelationshipProposal(f.ctx, f.actor, id, allRelScopes())
				return err
			},
		} {
			if err := again(); !errors.Is(err, storage.ErrRelationshipProposalDecided) {
				t.Errorf("decide it again = %v, want ErrRelationshipProposalDecided", err)
			}
		}
	}
}

// What a person's create refuses, an accept refuses, and the proposal stays
// open with nothing written.
func TestAnAcceptIsHeldToTheTypesRules(t *testing.T) {
	t.Parallel()
	f := managedFixture(t, "up-1", "up-2", "down-1")
	f.make(t, join("host", "up-1", "1", "down-1"))
	f.make(t, join("power", "up-1", "1", "down-1"))
	before := f.count(t, `select count(*) from audit_log`)
	hosted := f.propose(t, join("host", "up-2", "1", "down-1"))
	if _, err := f.gw.AcceptRelationshipProposal(f.ctx, f.actor, hosted, allRelScopes()); err == nil {
		t.Error("a second host was accepted")
	} else if why, conflict := refusedWith(err); !conflict || !strings.Contains(why, "already has a live host") {
		t.Errorf("a second host = %v", err)
	}
	loop := f.propose(t, join("power", "down-1", "1", "up-1"))
	if _, err := f.gw.AcceptRelationshipProposal(f.ctx, f.actor, loop, allRelScopes()); !errors.Is(err, storage.ErrRelationshipCycle) {
		t.Errorf("a loop = %v, want ErrRelationshipCycle", err)
	}
	if open, _ := f.proposals(t, storage.RelationshipProposalFilter{State: "open"}, allRelScopes()); len(open) != 2 {
		t.Errorf("open proposals = %v, want both", open)
	}
	if n := f.count(t, `select count(*) from audit_log`); n != before {
		t.Errorf("the refusals left %d audit rows", n-before)
	}
	for _, id := range []string{"nope", "00000000-0000-0000-0000-000000000001"} {
		if _, err := f.gw.AcceptRelationshipProposal(f.ctx, f.actor, id, allRelScopes()); !errors.Is(err, storage.ErrRelationshipProposalNotFound) {
			t.Errorf("accept %q = %v, want not found", id, err)
		}
	}
}

// A dismissed relationship stays dismissed, for that very relationship: the
// same component on another port is a new proposal.
func TestADismissedProposalStaysDismissed(t *testing.T) {
	t.Parallel()
	f := managedFixture(t, "up-1", "down-1")
	id := f.propose(t, join("connection", "up-1", "ge1", "down-1"))
	d, err := f.gw.DismissRelationshipProposal(f.ctx, f.actor, id, allRelScopes())
	if err != nil || d.State != "dismissed" || d.DecidedAt == nil {
		t.Fatalf("dismiss = %+v, %v", d, err)
	}
	if a := f.relAudits(t, id); !slices.Equal(a, []string{"relationship_proposal:dismiss"}) {
		t.Errorf("audit rows = %v", a)
	}
	if n := f.count(t, `select count(*) from connection_relationship`); n != 0 {
		t.Errorf("a dismiss made %d relationships", n)
	}
	const again = `insert into relationship_proposal (relationship_type, upstream_component_id, upstream_instance, downstream_component_id, source) values ('connection', $1, $2, $3, 's')`
	if c := f.relate(t, again, f.rooms["up-1"], "ge1", f.rooms["down-1"]); c != "relationship_proposal_key" {
		t.Errorf("proposing it again was held by %q, want the one row for each relationship", c)
	}
	f.propose(t, join("connection", "up-1", "ge2", "down-1"))
	got, _ := f.proposals(t, storage.RelationshipProposalFilter{}, allRelScopes())
	if want := []string{"connection up-1/ge2 down-1 open", "connection up-1/ge1 down-1 dismissed"}; !slices.Equal(got, want) {
		t.Errorf("proposals = %v, want %v", got, want)
	}
}

// A component found on another port of the switch it is plugged into has
// moved: the accept ends the old connection. Two links, or a quorum group, are
// there on purpose and stay, and so does power.
func TestAcceptingAMoveEndsWhereTheComponentWas(t *testing.T) {
	t.Parallel()
	f := managedFixture(t, "up-1", "moved", "twice", "grouped", "fed")
	accept := func(spec storage.RelationshipSpec) *storage.AcceptedProposal {
		t.Helper()
		got, err := f.gw.AcceptRelationshipProposal(f.ctx, f.actor, f.propose(t, spec), allRelScopes())
		if err != nil {
			t.Fatalf("accept %+v: %v", spec, err)
		}
		return got
	}
	for _, ty := range []string{"connection", "host"} {
		was := f.make(t, join(ty, "up-1", "1", "moved"))
		got := accept(join(ty, "up-1", "2", "moved"))
		if got.Ended == nil || got.Ended.ID != was.ID || got.Ended.EndedAt == nil {
			t.Errorf("the %s move ended %+v, want %s", ty, got.Ended, was.ID)
		}
		if a := f.relAudits(t, was.ID); !slices.Equal(a, []string{"relationship:create", "relationship:delete"}) {
			t.Errorf("the old %s's audit rows = %v", ty, a)
		}
	}
	f.make(t, join("connection", "up-1", "11", "twice"))
	f.make(t, join("connection", "up-1", "12", "twice"))
	group := join("connection", "up-1", "21", "grouped")
	group.QuorumGroup = "uplinks"
	f.make(t, group)
	f.make(t, join("power", "up-1", "1", "fed"))
	for _, spec := range []storage.RelationshipSpec{join("connection", "up-1", "13", "twice"), join("connection", "up-1", "22", "grouped"), join("power", "up-1", "2", "fed")} {
		if got := accept(spec); got.Ended != nil {
			t.Errorf("accepting %+v ended %+v, want nothing", spec, got.Ended)
		}
	}
}

// Making a relationship by hand takes its own open proposal off the list, and
// leaves the others.
func TestMakingARelationshipWithdrawsItsProposal(t *testing.T) {
	t.Parallel()
	f := managedFixture(t, "up-1", "down-1")
	for _, port := range []string{"1", "2"} {
		f.propose(t, join("power", "up-1", port, "down-1"))
		f.propose(t, join("management", "up-1", port, "down-1"))
	}
	f.make(t, join("power", "up-1", "1", "down-1"))
	f.make(t, join("management", "up-1", "2", "down-1"))
	got, _ := f.proposals(t, storage.RelationshipProposalFilter{}, allRelScopes())
	if want := []string{"management up-1/1 down-1 open", "power up-1/2 down-1 open"}; !slices.Equal(got, want) {
		t.Errorf("proposals left = %v, want %v", got, want)
	}
}

// A proposal is listed, and may be decided, only inside the caller's scope of
// both ends. One with an end outside its read is counted and not named.
func TestProposalsKeepToTheCallersScope(t *testing.T) {
	t.Parallel()
	f := managedFixture(t, "up-1", "up-2", "down-1", "down-2")
	power := f.propose(t, join("power", "up-1", "10", "down-1"))
	host := f.propose(t, join("host", "up-1", "2", "down-1"))
	f.propose(t, join("power", "up-2", "1", "down-1"))
	f.propose(t, join("power", "up-2", "2", "down-2"))
	observed := observe("R-1", "room-a")
	observed.UpstreamInstance = "R-1"
	seen := f.propose(t, observed)

	for name, c := range map[string]struct {
		f    storage.RelationshipProposalFilter
		want []string
	}{
		"all": {storage.RelationshipProposalFilter{}, []string{"observation ucc-cloud/R-1 room-a open", "host up-1/2 down-1 open", "power up-1/10 down-1 open",
			"power up-2/1 down-1 open", "power up-2/2 down-2 open"}},
		"one type":      {storage.RelationshipProposalFilter{Type: "host"}, []string{"host up-1/2 down-1 open"}},
		"one component": {storage.RelationshipProposalFilter{Component: "down-2"}, []string{"power up-2/2 down-2 open"}},
		"one state":     {storage.RelationshipProposalFilter{State: "dismissed"}, nil},
	} {
		if got, hidden := f.proposals(t, c.f, allRelScopes()); !slices.Equal(got, c.want) || hidden != 0 {
			t.Errorf("%s = %v and %d hidden, want %v", name, got, hidden, c.want)
		}
	}
	for want, fl := range map[error]storage.RelationshipProposalFilter{
		storage.ErrRelationshipProposalState: {State: "maybe"},
		storage.ErrRelationshipTypeUnknown:   {Type: "teleports"},
		storage.ErrComponentNotFound:         {Component: "nobody"},
	} {
		if _, err := f.gw.ListRelationshipProposals(f.ctx, fl, allRelScopes()); !errors.Is(err, want) {
			t.Errorf("list %+v = %v, want %v", fl, err, want)
		}
	}

	// Reads up-1 and down-1, updates down-1 alone.
	down := scope.Set{IDs: []string{f.rooms["down-1"]}}
	some := storage.RelationshipScopes{ComponentRead: scope.Set{IDs: []string{f.rooms["up-1"], f.rooms["down-1"]}}, ComponentUpdate: down}
	got, hidden := f.proposals(t, storage.RelationshipProposalFilter{}, some)
	if want := []string{"host up-1/2 down-1 open", "power up-1/10 down-1 open"}; !slices.Equal(got, want) || hidden != 1 {
		t.Errorf("in scope = %v and %d hidden, want %v and the one from up-2 to down-1", got, hidden, want)
	}
	// Reads up-2 and neither downstream: nothing is said unasked, and its own
	// list counts both.
	upOnly := storage.RelationshipScopes{ComponentRead: scope.Set{IDs: []string{f.rooms["up-2"]}}}
	if got, hidden := f.proposals(t, storage.RelationshipProposalFilter{}, upOnly); len(got) != 0 || hidden != 0 {
		t.Errorf("with no downstream in read = %v and %d hidden", got, hidden)
	}
	if got, hidden := f.proposals(t, storage.RelationshipProposalFilter{Component: "up-2"}, upOnly); len(got) != 0 || hidden != 2 {
		t.Errorf("up-2's own = %v and %d hidden, want 2 hidden", got, hidden)
	}
	if _, err := f.gw.ListRelationshipProposals(f.ctx, storage.RelationshipProposalFilter{Component: "up-1"}, upOnly); !errors.Is(err, storage.ErrComponentNotFound) {
		t.Errorf("by a component outside read = %v, want not found", err)
	}

	for name, decide := range map[string]func(string, storage.RelationshipScopes) error{
		"accept": func(id string, sc storage.RelationshipScopes) error {
			_, err := f.gw.AcceptRelationshipProposal(f.ctx, f.actor, id, sc)
			return err
		},
		"dismiss": func(id string, sc storage.RelationshipScopes) error {
			_, err := f.gw.DismissRelationshipProposal(f.ctx, f.actor, id, sc)
			return err
		},
	} {
		var end *storage.RelationshipEndError
		if err := decide(power, some); !errors.As(err, &end) || end.End != "upstream" || !errors.Is(err, storage.ErrComponentForbidden) {
			t.Errorf("%s power with read on the upstream = %v, want the upstream forbidden", name, err)
		}
		if err := decide(power, upOnly); !errors.Is(err, storage.ErrRelationshipProposalNotFound) {
			t.Errorf("%s outside read = %v, want not found", name, err)
		}
		if err := decide(seen, some); !errors.Is(err, storage.ErrRelationshipProposalNotFound) {
			t.Errorf("%s one on a system outside read = %v, want not found", name, err)
		}
	}
	if _, err := f.gw.AcceptRelationshipProposal(f.ctx, f.actor, host, some); err != nil {
		t.Errorf("accept a host with read on the upstream: %v", err)
	}
}

// A proposal reads with the words its components' drivers count rows by.
func TestAProposalReadsItsRowNouns(t *testing.T) {
	t.Parallel()
	f := managedFixture(t, "pdu-1", "down-1")
	mustExec(t, f.conn, `insert into driver (name, label, version, spec) values ('a-pdu', 'a-pdu', '1.0.0',
		'{"version":1,"transport":"snmp","polls":[{"name":"outlets","row":"outlet","schedule":{"every":"30s"},"request":{"walk":{"columns":["1.2"]}},"emits":[{"name":"outlet-state","extract":{"oid":"1.2"}}]}]}')`)
	mustExec(t, f.conn, `insert into endpoint (component, name, transport, driver_id) select $1::uuid, 'snmp', 'snmp', id from driver where name = 'a-pdu'`, f.rooms["pdu-1"])
	f.propose(t, join("power", "pdu-1", "1", "down-1"))
	l, err := f.gw.ListRelationshipProposals(f.ctx, storage.RelationshipProposalFilter{}, allRelScopes())
	if err != nil || len(l.Proposals) != 1 || l.Proposals[0].UpstreamRow != "outlet" || l.Proposals[0].DownstreamRow != "" || string(l.Proposals[0].Evidence) != `[{"property": "mac-address"}]` {
		t.Errorf("list = %+v, %v; want outlet 1 with its evidence", l, err)
	}
}
