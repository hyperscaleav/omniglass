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

// Listing, approving and rejecting relationship proposals through the
// approvals inbox (#3634, #3754).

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

// inbox is a caller's sets for the approvals inbox: the relationship sets, and
// every location readable.
func inbox(sc storage.RelationshipScopes) storage.ApprovalScopes {
	return storage.ApprovalScopes{RelationshipScopes: sc, LocationRead: scope.Set{All: true}}
}

// proposals lists the inbox as one line for each item, and how many are hidden.
func (f relFixture) proposals(t *testing.T, fl storage.ApprovalFilter, sc storage.RelationshipScopes) ([]string, int) {
	t.Helper()
	l, err := f.gw.ListApprovals(f.ctx, fl, inbox(sc))
	if err != nil {
		t.Fatalf("list %+v: %v", fl, err)
	}
	var out []string
	for _, it := range l.Items {
		p := it.Relationship
		out = append(out, fmt.Sprintf("%s %s/%s %s %s", p.Type, p.UpstreamName, p.UpstreamInstance, p.DownstreamName, it.State))
	}
	return out, l.Hidden
}

// decide approves or rejects one id and returns its result.
func (f relFixture) decide(verb, id string, sc storage.RelationshipScopes) storage.ApprovalResult {
	return f.gw.DecideApprovals(f.ctx, f.actor, verb, []string{id}, inbox(sc))[0]
}

func TestApprovingAProposalMakesItsRelationship(t *testing.T) {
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
		r := f.decide(storage.ApprovalApprove, id, allRelScopes())
		if r.Err != nil {
			t.Errorf("approve the %s: %v", spec.Type, r.Err)
			continue
		}
		made := r.Done.Relationship
		if made.Type != spec.Type || made.By != "proposal" || made.UpstreamName != spec.Upstream || made.UpstreamInstance != spec.UpstreamInstance || made.DownstreamName != spec.Downstream ||
			textOr(made.DownstreamInstance) != spec.DownstreamInstance || made.Carries != spec.Carries || made.Key != spec.Key || made.Value != spec.Value || r.Done.Ended != nil {
			t.Errorf("approving made %+v\n from %+v", made, spec)
		}
		if r.Kind != storage.ApprovalKindRelationshipProposal || r.Done.Proposal.State != "approved" || r.Done.Proposal.DecidedAt == nil {
			t.Errorf("the approved proposal = %+v (kind %q)", r.Done.Proposal, r.Kind)
		}
		if a := f.relAudits(t, made.ID); !slices.Equal(a, []string{"relationship:create"}) {
			t.Errorf("the %s's audit rows = %v", spec.Type, a)
		}
		if a := f.relAudits(t, id); !slices.Equal(a, []string{"relationship_proposal:approve"}) {
			t.Errorf("the proposal's audit rows = %v", a)
		}
		if h := f.relHistory(t, made.ID); len(h) != 1 {
			t.Errorf("the %s's history = %v", spec.Type, h)
		}
		for _, verb := range []string{storage.ApprovalApprove, storage.ApprovalReject} {
			var decided *storage.ApprovalDecidedError
			if err := f.decide(verb, id, allRelScopes()).Err; !errors.Is(err, storage.ErrApprovalDecided) || !errors.As(err, &decided) || decided.State != "approved" {
				t.Errorf("%s it again = %v, want already approved", verb, err)
			}
		}
	}
}

// What a person's create refuses, an approval refuses, and the proposal stays
// waiting with nothing written.
func TestAnApprovalIsHeldToTheTypesRules(t *testing.T) {
	t.Parallel()
	f := managedFixture(t, "up-1", "up-2", "down-1")
	f.make(t, join("host", "up-1", "1", "down-1"))
	f.make(t, join("power", "up-1", "1", "down-1"))
	before := f.count(t, `select count(*) from audit_log`)
	hosted := f.propose(t, join("host", "up-2", "1", "down-1"))
	if r := f.decide(storage.ApprovalApprove, hosted, allRelScopes()); r.Err == nil {
		t.Error("a second host was approved")
	} else if why, conflict := refusedWith(r.Err); !conflict || !strings.Contains(why, "already has a live host") {
		t.Errorf("a second host = %v", r.Err)
	}
	loop := f.propose(t, join("power", "down-1", "1", "up-1"))
	if r := f.decide(storage.ApprovalApprove, loop, allRelScopes()); !errors.Is(r.Err, storage.ErrRelationshipCycle) {
		t.Errorf("a loop = %v, want ErrRelationshipCycle", r.Err)
	}
	if waiting, _ := f.proposals(t, storage.ApprovalFilter{State: "waiting"}, allRelScopes()); len(waiting) != 2 {
		t.Errorf("waiting proposals = %v, want both", waiting)
	}
	if n := f.count(t, `select count(*) from audit_log`); n != before {
		t.Errorf("the refusals left %d audit rows", n-before)
	}
	for _, id := range []string{"nope", "00000000-0000-0000-0000-000000000001"} {
		if r := f.decide(storage.ApprovalApprove, id, allRelScopes()); !errors.Is(r.Err, storage.ErrApprovalNotFound) {
			t.Errorf("approve %q = %v, want not found", id, r.Err)
		}
	}
}

// A rejected relationship stays rejected, for that very relationship: the
// same component on another port is a new proposal.
func TestARejectedProposalStaysRejected(t *testing.T) {
	t.Parallel()
	f := managedFixture(t, "up-1", "down-1")
	id := f.propose(t, join("connection", "up-1", "ge1", "down-1"))
	r := f.decide(storage.ApprovalReject, id, allRelScopes())
	if r.Err != nil || r.Done.Proposal.State != "rejected" || r.Done.Proposal.DecidedAt == nil || r.Done.Relationship != nil {
		t.Fatalf("reject = %+v, %v", r.Done, r.Err)
	}
	if a := f.relAudits(t, id); !slices.Equal(a, []string{"relationship_proposal:reject"}) {
		t.Errorf("audit rows = %v", a)
	}
	if n := f.count(t, `select count(*) from connection_relationship`); n != 0 {
		t.Errorf("a reject made %d relationships", n)
	}
	const again = `insert into relationship_proposal (relationship_type, upstream_component_id, upstream_instance, downstream_component_id, source) values ('connection', $1, $2, $3, 's')`
	if c := f.relate(t, again, f.rooms["up-1"], "ge1", f.rooms["down-1"]); c != "relationship_proposal_key" {
		t.Errorf("proposing it again was held by %q, want the one row for each relationship", c)
	}
	f.propose(t, join("connection", "up-1", "ge2", "down-1"))
	got, _ := f.proposals(t, storage.ApprovalFilter{}, allRelScopes())
	if want := []string{"connection up-1/ge2 down-1 waiting", "connection up-1/ge1 down-1 rejected"}; !slices.Equal(got, want) {
		t.Errorf("proposals = %v, want %v", got, want)
	}
}

// A component found on another port of the switch it is plugged into has
// moved: the approval ends the old connection. Two links, or a quorum group,
// are there on purpose and stay, and so does power.
func TestApprovingAMoveEndsWhereTheComponentWas(t *testing.T) {
	t.Parallel()
	f := managedFixture(t, "up-1", "moved", "twice", "grouped", "fed")
	approve := func(spec storage.RelationshipSpec) *storage.ApprovalDone {
		t.Helper()
		r := f.decide(storage.ApprovalApprove, f.propose(t, spec), allRelScopes())
		if r.Err != nil {
			t.Fatalf("approve %+v: %v", spec, r.Err)
		}
		return r.Done
	}
	for _, ty := range []string{"connection", "host"} {
		was := f.make(t, join(ty, "up-1", "1", "moved"))
		got := approve(join(ty, "up-1", "2", "moved"))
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
		if got := approve(spec); got.Ended != nil {
			t.Errorf("approving %+v ended %+v, want nothing", spec, got.Ended)
		}
	}
}

// Making a relationship by hand takes its own waiting proposal off the list,
// and leaves the others.
func TestMakingARelationshipWithdrawsItsProposal(t *testing.T) {
	t.Parallel()
	f := managedFixture(t, "up-1", "down-1")
	for _, port := range []string{"1", "2"} {
		f.propose(t, join("power", "up-1", port, "down-1"))
		f.propose(t, join("management", "up-1", port, "down-1"))
	}
	f.make(t, join("power", "up-1", "1", "down-1"))
	f.make(t, join("management", "up-1", "2", "down-1"))
	got, _ := f.proposals(t, storage.ApprovalFilter{}, allRelScopes())
	if want := []string{"management up-1/1 down-1 waiting", "power up-1/2 down-1 waiting"}; !slices.Equal(got, want) {
		t.Errorf("proposals left = %v, want %v", got, want)
	}
}

// An item is listed, and may be decided, only inside the caller's scope of
// both ends. One with an end outside its read is counted and not named, and
// one the caller reads but may not write says so (can_approve, requires),
// also inside a bulk decision.
func TestApprovalsKeepToTheCallersScope(t *testing.T) {
	t.Parallel()
	f := managedFixture(t, "up-1", "up-2", "down-1", "down-2")
	mustExec(t, f.conn, `update component set label = name`) // the sentence reads labels
	power := f.propose(t, join("power", "up-1", "10", "down-1"))
	host := f.propose(t, join("host", "up-1", "2", "down-1"))
	f.propose(t, join("power", "up-2", "1", "down-1"))
	f.propose(t, join("power", "up-2", "2", "down-2"))
	observed := observe("R-1", "room-a")
	observed.UpstreamInstance = "R-1"
	seen := f.propose(t, observed)

	for name, c := range map[string]struct {
		f    storage.ApprovalFilter
		want []string
	}{
		"all": {storage.ApprovalFilter{}, []string{"power up-1/10 down-1 waiting", "host up-1/2 down-1 waiting", "power up-2/1 down-1 waiting",
			"power up-2/2 down-2 waiting", "observation ucc-cloud/R-1 room-a waiting"}},
		"one kind":      {storage.ApprovalFilter{Kind: "relationship_proposal", Component: "down-2"}, []string{"power up-2/2 down-2 waiting"}},
		"one component": {storage.ApprovalFilter{Component: "up-2"}, []string{"power up-2/1 down-1 waiting", "power up-2/2 down-2 waiting"}},
		"one state":     {storage.ApprovalFilter{State: "rejected"}, nil},
	} {
		if got, hidden := f.proposals(t, c.f, allRelScopes()); !slices.Equal(got, c.want) || hidden != 0 {
			t.Errorf("%s = %v and %d hidden, want %v", name, got, hidden, c.want)
		}
	}
	for want, fl := range map[error]storage.ApprovalFilter{
		storage.ErrApprovalState:     {State: "maybe"},
		storage.ErrApprovalKind:      {Kind: "teleports"},
		storage.ErrComponentNotFound: {Component: "nobody"},
	} {
		if _, err := f.gw.ListApprovals(f.ctx, fl, inbox(allRelScopes())); !errors.Is(err, want) {
			t.Errorf("list %+v = %v, want %v", fl, err, want)
		}
	}

	// Reads up-1 and down-1, updates down-1 alone.
	down := scope.Set{IDs: []string{f.rooms["down-1"]}}
	some := storage.RelationshipScopes{ComponentRead: scope.Set{IDs: []string{f.rooms["up-1"], f.rooms["down-1"]}}, ComponentUpdate: down}
	got, hidden := f.proposals(t, storage.ApprovalFilter{}, some)
	if want := []string{"power up-1/10 down-1 waiting", "host up-1/2 down-1 waiting"}; !slices.Equal(got, want) || hidden != 1 {
		t.Errorf("in scope = %v and %d hidden, want %v and the one from up-2 to down-1", got, hidden, want)
	}
	l, err := f.gw.ListApprovals(f.ctx, storage.ApprovalFilter{}, inbox(some))
	if err != nil || l.Waiting != 2 {
		t.Fatalf("list in scope = %+v, %v; want 2 waiting", l, err)
	}
	// The power proposal needs update on up-1, which the caller only reads. The
	// host proposal needs only read on its upstream, so it may be approved.
	byID := map[string]storage.ApprovalItem{}
	for _, it := range l.Items {
		byID[it.ID] = it
	}
	if p := byID[power]; p.CanApprove || p.Permission != "component:update" || len(p.Requires) != 2 || !p.Requires[0].Held || p.Requires[1].Held ||
		p.Requires[1].Subject.Name != "up-1" || p.Requires[1].Permission != "component:update" || p.Summary != "up-1 powers down-1 on outlet 10" {
		t.Errorf("the power item = %+v", p)
	}
	if h := byID[host]; !h.CanApprove || h.Requires[1].Permission != "component:read" {
		t.Errorf("the host item = %+v, want it approvable", h)
	}
	// Reads up-2 and neither downstream: nothing is said unasked, and its own
	// list counts both.
	upOnly := storage.RelationshipScopes{ComponentRead: scope.Set{IDs: []string{f.rooms["up-2"]}}}
	if got, hidden := f.proposals(t, storage.ApprovalFilter{}, upOnly); len(got) != 0 || hidden != 0 {
		t.Errorf("with no downstream in read = %v and %d hidden", got, hidden)
	}
	if got, hidden := f.proposals(t, storage.ApprovalFilter{Component: "up-2"}, upOnly); len(got) != 0 || hidden != 2 {
		t.Errorf("up-2's own = %v and %d hidden, want 2 hidden", got, hidden)
	}
	if _, err := f.gw.ListApprovals(f.ctx, storage.ApprovalFilter{Component: "up-1"}, inbox(upOnly)); !errors.Is(err, storage.ErrComponentNotFound) {
		t.Errorf("by a component outside read = %v, want not found", err)
	}

	for _, verb := range []string{storage.ApprovalApprove, storage.ApprovalReject} {
		var refusal *storage.ApprovalRefusal
		if err := f.decide(verb, power, some).Err; !errors.As(err, &refusal) || refusal.Reason != "You need update access to up-1" {
			t.Errorf("%s power with read on the upstream = %v, want it to need update on up-1", verb, err)
		}
		if err := f.decide(verb, power, upOnly).Err; !errors.Is(err, storage.ErrApprovalNotFound) {
			t.Errorf("%s outside read = %v, want not found", verb, err)
		}
		if err := f.decide(verb, seen, some).Err; !errors.Is(err, storage.ErrApprovalNotFound) {
			t.Errorf("%s one on a system outside read = %v, want not found", verb, err)
		}
	}
	if r := f.decide(storage.ApprovalApprove, host, some); r.Err != nil {
		t.Errorf("approve a host with read on the upstream: %v", r.Err)
	}
}

// A bulk decision decides each id in its own transaction: a refusal, a missing
// id and a decided one leave the others done, in the order given, and the
// audit holds a row for each decision made and none for the rest.
func TestABulkDecisionDecidesEachIdOnItsOwn(t *testing.T) {
	t.Parallel()
	f := managedFixture(t, "up-1", "up-2", "down-1", "down-2", "down-3")
	ok1 := f.propose(t, join("connection", "up-1", "ge1", "down-1"))
	ok2 := f.propose(t, join("connection", "up-1", "ge2", "down-2"))
	secret := f.propose(t, join("connection", "up-2", "ge1", "down-3"))
	decided := f.propose(t, join("connection", "up-1", "ge3", "down-3"))
	if r := f.decide(storage.ApprovalReject, decided, allRelScopes()); r.Err != nil {
		t.Fatal(r.Err)
	}
	f.make(t, join("host", "up-2", "1", "down-1"))
	// A rule refusal: a second host.
	hosted := f.propose(t, join("host", "up-1", "1", "down-1"))
	// The caller updates everything but up-2.
	sc := storage.RelationshipScopes{ComponentRead: scope.Set{All: true},
		ComponentUpdate: scope.Set{IDs: []string{f.rooms["up-1"], f.rooms["down-1"], f.rooms["down-2"], f.rooms["down-3"]}}}
	missing := "00000000-0000-0000-0000-0000000000aa"
	ids := []string{ok1, secret, missing, decided, hosted, ok2, ok1}
	before := f.count(t, `select count(*) from audit_log where resource = 'relationship_proposal'`)
	got := f.gw.DecideApprovals(f.ctx, f.actor, storage.ApprovalApprove, ids, inbox(sc))
	if len(got) != len(ids) {
		t.Fatalf("%d results for %d ids", len(got), len(ids))
	}
	var refusal *storage.ApprovalRefusal
	var done *storage.ApprovalDecidedError
	for i, want := range []string{"approved", "you need update access to up-2", "not found", "already rejected", "already has a live host", "approved", "already approved"} {
		r := got[i]
		if r.ID != ids[i] {
			t.Errorf("result %d is for %s, want %s", i, r.ID, ids[i])
		}
		switch want {
		case "approved":
			if r.Err != nil || r.Done.Relationship == nil {
				t.Errorf("result %d = %+v, want approved", i, r)
			}
		case "you need update access to up-2":
			if !errors.As(r.Err, &refusal) || !strings.EqualFold(refusal.Reason, "You need update access to up-2") {
				t.Errorf("result %d = %v, want %q", i, r.Err, want)
			}
		case "not found":
			if !errors.Is(r.Err, storage.ErrApprovalNotFound) {
				t.Errorf("result %d = %v, want not found", i, r.Err)
			}
		case "already rejected", "already approved":
			if !errors.As(r.Err, &done) || "already "+done.State != want {
				t.Errorf("result %d = %v, want %q", i, r.Err, want)
			}
		default:
			if why, _ := refusedWith(r.Err); !strings.Contains(why, want) {
				t.Errorf("result %d = %v, want %q", i, r.Err, want)
			}
		}
	}
	if n := f.count(t, `select count(*) from audit_log where resource = 'relationship_proposal'`) - before; n != 2 {
		t.Errorf("%d proposal audit rows, want 2: one for each decision made", n)
	}
	if n := f.count(t, `select count(*) from connection_relationship where by = 'proposal'`); n != 2 {
		t.Errorf("%d relationships made, want 2", n)
	}
	if waiting, _ := f.proposals(t, storage.ApprovalFilter{State: "waiting"}, allRelScopes()); len(waiting) != 2 {
		t.Errorf("waiting = %v, want the two that were refused", waiting)
	}
}

// The list pages in the order proposed, and filters to a location and
// everything below it, by where its subject is: its own location, or its
// primary system's.
func TestApprovalsFilterByLocationAndPage(t *testing.T) {
	t.Parallel()
	f := managedFixture(t, "sw", "cam-a", "cam-b", "cam-c")
	place := func(name string, parent any) string {
		t.Helper()
		var id string
		if err := f.conn.QueryRow(f.ctx, `insert into location (name, location_type, parent_id)
			values ($1, (select id from location_type limit 1), $2) returning id::text`, name, parent).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	site := place("site", nil)
	wing, other := place("wing", site), place("other", nil)
	mustExec(t, f.conn, `update component set location_id = $1 where name = 'cam-a'`, wing)
	mustExec(t, f.conn, `update component set location_id = $1 where name = 'cam-b'`, site)
	mustExec(t, f.conn, `update component set location_id = $1 where name = 'cam-c'`, other)
	for i, cam := range []string{"cam-a", "cam-b", "cam-c"} {
		f.propose(t, join("connection", "sw", fmt.Sprintf("ge%d", i+1), cam))
	}
	got, _ := f.proposals(t, storage.ApprovalFilter{Location: "site"}, allRelScopes())
	if want := []string{"connection sw/ge1 cam-a waiting", "connection sw/ge2 cam-b waiting"}; !slices.Equal(got, want) {
		t.Errorf("under site = %v, want %v", got, want)
	}
	if got, _ := f.proposals(t, storage.ApprovalFilter{Location: "wing"}, allRelScopes()); len(got) != 1 {
		t.Errorf("under wing = %v, want cam-a's", got)
	}
	l, err := f.gw.ListApprovals(f.ctx, storage.ApprovalFilter{Limit: 2}, inbox(allRelScopes()))
	if err != nil || len(l.Items) != 2 || !l.More || l.Waiting != 3 {
		t.Fatalf("first page = %d items, more %v, waiting %d, %v", len(l.Items), l.More, l.Waiting, err)
	}
	if l.Items[0].Location == nil || l.Items[0].Location.Name != "wing" {
		t.Errorf("the first item's location = %+v, want wing", l.Items[0].Location)
	}
	l2, err := f.gw.ListApprovals(f.ctx, storage.ApprovalFilter{Limit: 2, Offset: 2}, inbox(allRelScopes()))
	if err != nil || len(l2.Items) != 1 || l2.More || l2.Items[0].ID == l.Items[0].ID {
		t.Errorf("second page = %+v, %v", l2, err)
	}
	// Asking by a component and a location together must not show where a
	// component the caller cannot read is: the count leaves that item out.
	part := allRelScopes()
	part.ComponentRead = scope.Set{IDs: []string{f.rooms["sw"], f.rooms["cam-a"]}}
	if _, hidden := f.proposals(t, storage.ApprovalFilter{Component: "sw"}, part); hidden != 2 {
		t.Errorf("hidden by component alone = %d, want 2 (cam-b and cam-c)", hidden)
	}
	if _, hidden := f.proposals(t, storage.ApprovalFilter{Component: "sw", Location: "site"}, part); hidden != 0 {
		t.Errorf("hidden by component and location = %d, want 0: it would show where an unreadable component is", hidden)
	}
	// A caller who cannot read locations sees the items without their place.
	none := inbox(allRelScopes())
	none.LocationRead = scope.Set{}
	l3, err := f.gw.ListApprovals(f.ctx, storage.ApprovalFilter{}, none)
	if err != nil || len(l3.Items) != 3 || l3.Items[0].Location != nil {
		t.Errorf("without location read = %+v, %v; want items with no location", l3, err)
	}
	if _, err := f.gw.ListApprovals(f.ctx, storage.ApprovalFilter{Location: "site"}, none); err == nil {
		t.Error("filtering by a location outside read was allowed")
	}
}

// A proposal reads with the words its components' drivers count rows by, and
// the sentence says what approving would do.
func TestAProposalReadsItsRowNouns(t *testing.T) {
	t.Parallel()
	f := managedFixture(t, "pdu-1", "down-1")
	mustExec(t, f.conn, `update component set label = name`) // the sentence reads labels
	mustExec(t, f.conn, `insert into driver (name, label, version, spec) values ('a-pdu', 'a-pdu', '1.0.0',
		'{"version":1,"transport":"snmp","polls":[{"name":"outlets","row":"outlet","schedule":{"every":"30s"},"request":{"walk":{"columns":["1.2"]}},"emits":[{"name":"outlet-state","extract":{"oid":"1.2"}}]}]}')`)
	mustExec(t, f.conn, `insert into endpoint (component, name, transport, driver_id) select $1::uuid, 'snmp', 'snmp', id from driver where name = 'a-pdu'`, f.rooms["pdu-1"])
	f.propose(t, join("power", "pdu-1", "1", "down-1"))
	l, err := f.gw.ListApprovals(f.ctx, storage.ApprovalFilter{}, inbox(allRelScopes()))
	if err != nil || len(l.Items) != 1 {
		t.Fatalf("list = %+v, %v", l, err)
	}
	p := l.Items[0]
	if p.Relationship.UpstreamRow != "outlet" || p.Relationship.DownstreamRow != "" || string(p.Evidence) != `[{"property": "mac-address"}]` || p.Summary != "pdu-1 powers down-1 on outlet 1" {
		t.Errorf("item = %+v; want outlet 1 with its evidence and its sentence", p)
	}
}

// Approvable counts the waiting items the caller may decide now: it reads
// every end and holds the update each end asks for. A reader who can decide
// nothing counts 0 though they still see every item.
func TestApprovableCountsOnlyWhatTheCallerMayDecide(t *testing.T) {
	t.Parallel()
	f := managedFixture(t, "sw", "cam-a", "cam-b")
	f.propose(t, join("connection", "sw", "ge1", "cam-a"))
	f.propose(t, join("connection", "sw", "ge2", "cam-b"))
	count := func(update ...string) (waiting, approvable int) {
		t.Helper()
		sc := allRelScopes()
		var ids []string
		for _, n := range update {
			ids = append(ids, f.rooms[n])
		}
		sc.ComponentUpdate = scope.Set{IDs: ids}
		l, err := f.gw.ListApprovals(f.ctx, storage.ApprovalFilter{State: "approved"}, inbox(sc))
		if err != nil {
			t.Fatal(err)
		}
		return l.Waiting, l.Approvable
	}
	for _, c := range []struct {
		update     []string
		approvable int
	}{
		{nil, 0},
		{[]string{"cam-a"}, 0}, // a connection also needs update on the switch
		{[]string{"sw", "cam-a"}, 1},
		{[]string{"sw", "cam-a", "cam-b"}, 2},
	} {
		if waiting, got := count(c.update...); waiting != 2 || got != c.approvable {
			t.Errorf("update on %v: waiting %d, approvable %d; want 2 and %d", c.update, waiting, got, c.approvable)
		}
	}
}
