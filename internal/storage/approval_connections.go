package storage

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/relationship"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/jackc/pgx/v5"
)

// The connections a switch proposes, as approvals (#4167). An item is one
// pending row of connection_proposal: a port of the switch (its upstream) and
// the component found on it (its one choice).
//
// Approving one makes the connection, so deciding one, either way, takes edit
// and command rights on both ends (link_rights.go). Someone who may read both
// ends and edit one sees the item and what they are missing. Anyone else is not
// told there is one: it is not listed, not counted, and a decision on it is not
// found.
//
// Approving one that a live connection stands in the way of is a move
// (writeConnection): that one ends and the new one is made, in one transaction.
// The item says which one, its id holds it, and the approver needs the same
// rights on both ends of it.

type connectionApprovals struct{}

func (connectionApprovals) Kinds() []string { return []string{ApprovalProposedConnection} }

// ProposedConnection is what an item for a connection says beside its two
// ends: the kind it would be and the port it comes from, the evidence for it,
// the connections between the same two components approving it ends, and the
// other components proposed on the port when the switch sees one device there.
type ProposedConnection struct {
	Kind, Port string
	Evidence   []ProposalEvidence
	Ends       []EndedConnection
	// AlsoProposed names only components the caller may read.
	AlsoProposed []MatchedThing
}

// EndedConnection is a live connection a move ends.
type EndedConnection struct{ ID, Kind, Port string }

// connectionProposal is one row of connection_proposal, with the live
// connections in its way.
type connectionProposal struct {
	id string
	linkShape
	proposedAt time.Time
	evidence   []ProposalEvidence
	ends       []connectionInWay
}

// connectionInWay is a live connection a proposal cannot stand beside.
type connectionInWay struct {
	EndedConnection
	fromID, toID string
}

// itemID addresses the item: its proposal, and a digest of what the approver is
// shown, which is the connection it makes and those it ends. Once either
// changes, it is another item.
func (c connectionProposal) itemID() string {
	h := sha256.New()
	fmt.Fprintf(h, "%q", []string{c.FromID, c.FromPort, c.ToID, c.Kind})
	for _, e := range c.ends {
		fmt.Fprintf(h, "%q", e.ID)
	}
	return strings.Join([]string{ApprovalProposedConnection, c.id, base64.RawURLEncoding.EncodeToString(h.Sum(nil)[:16])}, string(approvalSep))
}

// links is every link deciding the item touches: the one it makes, and each it
// ends.
func (c connectionProposal) links() []linkEnds {
	out := []linkEnds{{c.FromID, relationship.KindComponent, c.ToID}}
	for _, e := range c.ends {
		if l := (linkEnds{e.fromID, relationship.KindComponent, e.toID}); !slices.Contains(out, l) {
			out = append(out, l)
		}
	}
	return out
}

// List reads the newest proposals the caller may see. The query holds each to
// the whole of their read and update grants, so an item they may not see never
// takes the place of one they may.
func (connectionApprovals) List(ctx context.Context, tx pgx.Tx, f ApprovalFilter, sc ApprovalScopes) ([]Approval, error) {
	readable, err := rootsLeftOut(ctx, tx, sc.ComponentRead)
	if err != nil {
		return nil, err
	}
	editable, err := rootsLeftOut(ctx, tx, sc.ComponentUpdate)
	if err != nil {
		return nil, err
	}
	query, args := pendingConnectionsSQL(f, readable, editable)
	ids, err := queryIDs(ctx, tx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("storage: read the proposed connections: %w", err)
	}
	return describeProposedConnections(ctx, tx, ids, sc)
}

// rootsLeftOut is a component grant with each root it leaves out replaced by
// that root's children. It covers the same components, and a read filter, which
// does not look at excluded roots, then holds to it exactly. A grant that names
// nothing but what it leaves out covers nothing, as inScopeTreeMany says.
func rootsLeftOut(ctx context.Context, tx pgx.Tx, set scope.Set) (scope.Set, error) {
	if set.All || len(set.ExcludeRootIDs) == 0 || len(set.IDs)+len(set.SelfIDs)+len(set.LocationIDs) == 0 {
		return set, nil
	}
	out := uuidRoots(set.ExcludeRootIDs)
	children, err := queryIDs(ctx, tx, `select id::text from component where parent_id = any($1::uuid[])`, out)
	if err != nil {
		return set, fmt.Errorf("storage: read what is under an excluded root: %w", err)
	}
	set.IDs, set.ExcludeRootIDs = append(subtractRoots(uuidRoots(set.IDs), out), children...), nil
	return set, nil
}

// pendingConnectionsSQL reads the ids of the pending proposals the filter
// keeps, newest first and at most approvalsMost: those with both ends in
// readable and one of them in editable.
func pendingConnectionsSQL(f ApprovalFilter, readable, editable scope.Set) (string, []any) {
	read := newNamedReadFilter(componentTable, readable, 1, "vis_comp")
	own := newNamedReadFilter(componentTable, editable, 1+len(read.Args), "own_comp")
	args := slices.Concat(read.Args, own.Args)
	bind := func(v any) string {
		args = append(args, v)
		return "$" + strconv.Itoa(len(args))
	}
	where := `p.state = 'pending' and ` + read.Pred("p.from_component_id") + ` and ` + read.Pred("p.to_component_id") +
		` and (` + own.Pred("p.from_component_id") + ` or ` + own.Pred("p.to_component_id") + `)`
	if f.upstreamID != "" {
		where += ` and p.from_component_id = ` + bind(f.upstreamID) + `::uuid`
	}
	for _, id := range f.ends {
		at := bind(id)
		where += ` and (p.from_component_id = ` + at + `::uuid or p.to_component_id = ` + at + `::uuid)`
	}
	filters := []readFilter{read, own}
	if f.within != nil {
		filters = append(filters, readFilter{cte: placedWithinCTEs(bind(f.within))})
		where += ` and p.to_component_id in (select id from placed_within)`
	}
	return joinReadFilters(filters...) + ` select p.id::text from connection_proposal p where ` + where + ` order by p.proposed_at desc, p.id
		limit ` + strconv.Itoa(approvalsMost), args
}

// placedWithinCTEs ends in placed_within(id): the components with a pending
// proposal whose place is one of the locations bound at arg. It finds the place
// component_place does (their own chain's nearest location, else their primary
// system's), for all of them in one walk up the tree, not one walk each.
func placedWithinCTEs(arg string) string {
	return `comp_up(of, parent_id, location_id, n) as (
			select c.id, c.parent_id, c.location_id, 1 from component c
			where c.id in (select to_component_id from connection_proposal where state = 'pending')
			union all
			select u.of, c.parent_id, c.location_id, u.n + 1 from comp_up u join component c on c.id = u.parent_id
			where u.location_id is null and u.n < 64
		), sys_up(of, parent_id, location_id, n) as (
			select m.upstream_component_id, s.parent_id, s.location_id, 1
			from membership_relationship m join system s on s.id = m.downstream_system_id
			where m.is_primary and m.upstream_component_id in (select of from comp_up group by of having count(location_id) = 0)
			union all
			select u.of, s.parent_id, s.location_id, u.n + 1 from sys_up u join system s on s.id = u.parent_id
			where u.location_id is null and u.n < 64
		), placed_within(id) as (
			select of from comp_up where location_id = any(` + arg + `::uuid[])
			union all
			select of from sys_up where location_id = any(` + arg + `::uuid[])
		)`
}

// describeProposedConnections makes each proposal an item, all of them in the
// same few reads. Both ends of each are within the caller's read.
func describeProposedConnections(ctx context.Context, q querier, ids []string, sc ApprovalScopes) ([]Approval, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	cs, err := readConnectionProposals(ctx, q, ids)
	if err != nil {
		return nil, err
	}
	shared, err := sharedPorts(ctx, q, ids)
	if err != nil {
		return nil, err
	}
	var comps []string
	var links []linkEnds
	for _, c := range cs {
		comps = append(append(comps, c.FromID, c.ToID), shared[c.id]...)
		links = append(links, c.links()...)
	}
	things, err := approvalThings(ctx, q, comps, sc.RelationshipScopes)
	if err != nil {
		return nil, err
	}
	places, err := placeNames(ctx, q, things, sc.LocationRead)
	if err != nil {
		return nil, err
	}
	missing, err := missingLinkRights(ctx, q, links, sc.RelationshipScopes)
	if err != nil {
		return nil, err
	}
	lacks := make(map[linkEnds][]LinkRight, len(links))
	for i, l := range links {
		lacks[l] = missing[i]
	}
	out := make([]Approval, 0, len(cs))
	for _, c := range cs {
		from, fromRead := things[c.FromID]
		to, toRead := things[c.ToID]
		if !fromRead || !toRead {
			continue
		}
		up := from.MatchedThing
		item := &ProposedConnection{Kind: c.Kind, Port: c.FromPort, Evidence: c.evidence}
		a := Approval{ID: c.itemID(), Kind: ApprovalProposedConnection, Subject: ApprovalSubject{Kind: "port", Name: c.FromPort}, Upstream: &up,
			Choices: []MatchedThing{to.MatchedThing}, Found: 1, Permissions: linkRights(relationship.KindComponent), CanApprove: true,
			ProposedAt: c.proposedAt, Connection: item}
		if p, ok := places[to.place]; ok {
			a.Locations = []ApprovalPlace{p}
		}
		for _, e := range c.ends {
			item.Ends = append(item.Ends, e.EndedConnection)
		}
		for _, id := range shared[c.id] {
			if t, ok := things[id]; ok {
				item.AlsoProposed = append(item.AlsoProposed, t.MatchedThing)
			}
		}
		for _, l := range c.links() {
			a.CanApprove = a.CanApprove && len(lacks[l]) == 0
			for _, m := range nameMissing(l, lacks[l], things) {
				if !slices.Contains(a.Missing, m) {
					a.Missing = append(a.Missing, m)
				}
			}
		}
		out = append(out, a)
	}
	return out, nil
}

// readConnectionProposals reads proposals by id, newest first, each with the
// live connections in its way.
func readConnectionProposals(ctx context.Context, q querier, ids []string) ([]connectionProposal, error) {
	rows, err := q.Query(ctx, `select p.id::text, p.from_component_id::text, coalesce(p.from_port, ''), p.to_component_id::text, p.kind, p.proposed_at, p.evidence
		from connection_proposal p where p.id = any($1::uuid[]) order by p.proposed_at desc, p.id`, ids)
	if err != nil {
		return nil, fmt.Errorf("storage: read a proposed connection: %w", err)
	}
	cs, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (c connectionProposal, err error) {
		var ev []byte
		if err := row.Scan(&c.id, &c.FromID, &c.FromPort, &c.ToID, &c.Kind, &c.proposedAt, &ev); err != nil {
			return c, err
		}
		return c, json.Unmarshal(ev, &c.evidence)
	})
	if err != nil {
		return nil, fmt.Errorf("storage: read a proposed connection: %w", err)
	}
	at := make(map[string]int, len(cs))
	for i, c := range cs {
		at[c.id] = i
	}
	// A proposal names no port on the component it leads to.
	rows, err = q.Query(ctx, `select p.id::text, c.id::text, c.kind, coalesce(c.from_port, ''), c.from_component_id::text, c.to_component_id::text
		from connection_proposal p join connection_relationship c on `+inTheWaySQL("p.from_component_id", "p.to_component_id", "''",
		"array(select k.protocol from connection_kind_protocol k where k.kind = p.kind)")+`
		where p.id = any($1::uuid[]) order by c.id`, ids)
	if err != nil {
		return nil, fmt.Errorf("storage: read what a proposed connection moves: %w", err)
	}
	var id string
	var w connectionInWay
	if _, err := pgx.ForEachRow(rows, []any{&id, &w.ID, &w.Kind, &w.Port, &w.fromID, &w.toID}, func() error {
		cs[at[id]].ends = append(cs[at[id]].ends, w)
		return nil
	}); err != nil {
		return nil, fmt.Errorf("storage: read what a proposed connection moves: %w", err)
	}
	return cs, nil
}

// sharedPorts is, for each proposal on a port where the switch sees one device,
// the other components pending on the same port.
func sharedPorts(ctx context.Context, q querier, ids []string) (map[string][]string, error) {
	rows, err := q.Query(ctx, `select p.id::text, o.to_component_id::text from connection_proposal p
		join connection_proposal o on o.from_component_id = p.from_component_id and o.from_port = p.from_port and o.kind = p.kind
			and o.to_component_id <> p.to_component_id and o.state = 'pending'
		join component c on c.id = o.to_component_id
		where p.id = any($1::uuid[]) and p.port_neighbors = 1 order by c.name, c.id`, ids)
	if err != nil {
		return nil, fmt.Errorf("storage: read what else is proposed on a port: %w", err)
	}
	out := map[string][]string{}
	var id, other string
	if _, err := pgx.ForEachRow(rows, []any{&id, &other}, func() error { out[id] = append(out[id], other); return nil }); err != nil {
		return nil, fmt.Errorf("storage: read what else is proposed on a port: %w", err)
	}
	return out, nil
}

// connectionApprovalAudit is what an audit row says of a proposed connection.
type connectionApprovalAudit struct {
	Upstream   string   `json:"upstream"`
	Port       string   `json:"port,omitempty"`
	Downstream string   `json:"downstream"`
	Kind       string   `json:"kind"`
	Source     string   `json:"source"`
	Ends       []string `json:"ends,omitempty"`
}

func (connectionApprovals) Decide(ctx context.Context, p *PG, tx pgx.Tx, actorID string, d ApprovalDecision, approve bool, sc ApprovalScopes) (ApprovalDone, error) {
	var none ApprovalDone
	parts := strings.Split(d.ID, string(approvalSep))
	if len(parts) != 3 || !isUUID(parts[1]) {
		return none, ErrApprovalNotFound
	}
	id := parts[1]
	// The source's lock comes first, so no pass and no other write of a
	// connection runs beside this.
	img := connectionApprovalAudit{}
	err := tx.QueryRow(ctx, `select source from connection_proposal where id = $1`, id).Scan(&img.Source)
	if errors.Is(err, pgx.ErrNoRows) {
		return none, ErrApprovalNotFound
	}
	if err != nil {
		return none, fmt.Errorf("storage: read a proposed connection: %w", err)
	}
	if err := lockProposals(ctx, tx, img.Source); err != nil {
		return none, err
	}
	var c connectionProposal
	var state string
	err = tx.QueryRow(ctx, `select p.id::text, p.from_component_id::text, coalesce(p.from_port, ''), p.to_component_id::text, p.kind, p.state, f.name, t.name
		from connection_proposal p join component f on f.id = p.from_component_id join component t on t.id = p.to_component_id
		where p.id = $1 for update of p`, id).Scan(&c.id, &c.FromID, &c.FromPort, &c.ToID, &c.Kind, &state, &img.Upstream, &img.Downstream)
	if errors.Is(err, pgx.ErrNoRows) {
		return none, ErrApprovalNotFound
	}
	if err != nil {
		return none, fmt.Errorf("storage: read a proposed connection: %w", err)
	}
	img.Port, img.Kind = c.FromPort, c.Kind
	// Someone the list does not show the item to is told nothing, whatever its
	// state.
	ends := []string{c.FromID, c.ToID}
	reads, err := inScopeTreeMany(ctx, tx, componentTable, ends, sc.ComponentRead)
	if err != nil {
		return none, err
	}
	edits, err := inScopeTreeMany(ctx, tx, componentTable, ends, sc.ComponentUpdate)
	if err != nil {
		return none, err
	}
	if !reads[c.FromID] || !reads[c.ToID] || (!edits[c.FromID] && !edits[c.ToID]) {
		return none, ErrApprovalNotFound
	}
	// What is in its way is held from here on, so what ends is what was shown.
	kind, ok := connection.KindByName(c.Kind)
	if !ok {
		return none, fmt.Errorf("%w: %q is no kind of connection", ErrConnectionInvalid, c.Kind)
	}
	spec := connectionSpec{Kind: c.Kind, FromID: c.FromID, FromPort: c.FromPort, ToID: c.ToID, By: relationship.ByProposal}
	protocols := make([]string, len(kind.Carries))
	for i, k := range kind.Carries {
		protocols[i] = k.Protocol
	}
	if err := lockLinks(ctx, tx, protocols); err != nil {
		return none, err
	}
	there, err := connectionsInTheWay(ctx, tx, spec, protocols)
	if err != nil {
		return none, err
	}
	for _, r := range there {
		c.ends = append(c.ends, connectionInWay{EndedConnection{ID: r.ID, Kind: r.Kind, Port: r.UpstreamInstance}, r.UpstreamID, r.DownstreamID})
		img.Ends = append(img.Ends, r.ID)
	}
	if state != proposalPending || c.itemID() != d.ID {
		return none, ErrApprovalChanged
	}
	if d.Choice != "" && d.Choice != c.ToID {
		return none, ErrApprovalChoice
	}
	for _, l := range c.links() {
		if err := holdToLink(ctx, tx, []linkEnds{l}, sc.RelationshipScopes); err != nil {
			return none, err
		}
	}
	done := ApprovalDone{Name: strings.TrimSpace(img.Upstream+" "+img.Port) + " to " + img.Downstream, Audit: img}
	state = proposalRejected
	if approve {
		state = proposalApproved
		check := RelationshipSpec{Kind: c.Kind, UpstreamInstance: c.FromPort}
		if err := check.validConnection(); err != nil {
			return none, err
		}
		ended, made, err := writeConnection(ctx, tx, actorID, spec)
		if err != nil {
			return none, err
		}
		done.RelationshipID, done.Start = made.ID, &made.CreatedAt
		done.after = func(ctx context.Context) {
			for i := range ended {
				p.rejudgePortRules(ctx, &ended[i])
			}
			p.rejudgePortRules(ctx, made)
		}
	}
	if _, err := tx.Exec(ctx, `update connection_proposal set state = $2, decided_at = now(), decided_by = nullif($3, '')::uuid where id = $1`,
		c.id, state, actorID); err != nil {
		return none, fmt.Errorf("storage: decide a proposed connection: %w", err)
	}
	return done, nil
}
