package storage

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/discovery"
	"github.com/hyperscaleav/omniglass/internal/relationship"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/jackc/pgx/v5"
)

// Dependency proposals (#2875, ADR-2875): a connection a discovery source found
// evidence for, held for an operator to accept or dismiss. A source never
// makes one. It reconciles its own open proposals on an upstream against
// what it found (reconcileProposals): a new finding opens a proposal, one it
// still finds keeps its evidence fresh, one it no longer finds is withdrawn.
// A proposal names its two components, the kind of connection and the port it
// comes from, so any source proposes any kind the way the switch's tables
// propose a port. Its table keeps the older words (storedShape) until #4167
// moves proposals to Approvals.
//
// An edge already declared exactly as found is not proposed. A dismissed
// proposal keeps that exact edge from being proposed again; a different
// shape (the component on another port) is a new proposal. Accepting one
// records its edge, or moves the declared edge of the same kind between the
// same two components onto the proposed outlet or port: re-proposed, never
// silently rewritten.

// The states of a proposal.
const (
	ProposalOpen      = "open"
	ProposalAccepted  = "accepted"
	ProposalDismissed = "dismissed"
)

// SourceSwitchTables is the source that proposes a network link on a switch port
// from the switch's LLDP neighbor and forwarding tables.
const SourceSwitchTables = "switch-tables"

// Proposal sentinels.
var (
	// ErrProposalNotFound is a proposal that does not exist, or one whose
	// dependent or upstream is outside the caller's read: the same answer
	// for both.
	ErrProposalNotFound = errors.New("storage: dependency proposal not found")
	// ErrProposalDecided is an accept or a dismiss of a proposal already
	// accepted or dismissed.
	ErrProposalDecided = errors.New("storage: dependency proposal already decided")
)

// storedShape is how dependency_proposal's columns name a kind of connection and
// the port it comes from: a power cord is power with an outlet, a network link
// is path with a port, and a host link is host.
func storedShape(kind, port string) (stored, outlet, storedPort string, err error) {
	switch kind {
	case connection.KindPowerCord:
		return "power", port, "", nil
	case connection.KindNetworkLink:
		return "path", "", port, nil
	case DependencyHost:
		return DependencyHost, "", "", nil
	}
	return "", "", "", fmt.Errorf("%w: a %q is not proposed", ErrDependencyInvalid, kind)
}

// proposalKindSQL is a stored proposal p's kind as the reads name it.
const proposalKindSQL = `case p.kind when 'power' then '` + connection.KindPowerCord + `' when 'path' then '` + connection.KindNetworkLink + `' else p.kind end`

// linkShape is what makes two proposals, or a proposal and a link, the same:
// the two components, the kind and the port it comes from.
type linkShape struct{ ComponentID, UpstreamID, Kind, Port string }

func connectionShape(r *Relationship) linkShape {
	return linkShape{ComponentID: r.DownstreamID, UpstreamID: r.UpstreamID, Kind: r.Kind, Port: r.UpstreamInstance}
}

// ProposalEvidence is one entry behind a proposal: the table it was read
// from, its row, the field that matched and its value, and the port (or
// other instance) that entry puts the component on.
type ProposalEvidence struct {
	Table string `json:"table"`
	Row   string `json:"row"`
	Field string `json:"field"`
	Value string `json:"value"`
	Port  string `json:"port,omitempty"`
}

// DependencyProposal is one proposed connection, each end as uuid and name, its
// Kind a kind of connection (or host) and Port what it comes from, with its
// source, evidence (a JSON array of ProposalEvidence) and state.
type DependencyProposal struct {
	ID            string
	ComponentID   string
	ComponentName string
	UpstreamID    string
	UpstreamName  string
	Kind          string
	Port          string
	Source        string
	Evidence      json.RawMessage
	State         string
	ProposedAt    time.Time
	ObservedAt    time.Time
	DecidedAt     *time.Time
}

// DependencyProposalFilter narrows a list: a state (empty for every state)
// and a component at either end (name or uuid; empty for every component).
type DependencyProposalFilter struct {
	State     string
	Component string
}

// ProposedEdge is what a source found: an edge in the edge's shape and the
// evidence for it.
type ProposedEdge struct {
	ComponentID string
	UpstreamID  string
	Kind        string
	Port        string
	Evidence    []ProposalEvidence
}

type dependencyProposalAudit struct {
	Component string `json:"component"`
	Upstream  string `json:"upstream"`
	Kind      string `json:"kind"`
	Port      string `json:"port,omitempty"`
	Source    string `json:"source"`
	State     string `json:"state"`
}

func (d *DependencyProposal) audit() dependencyProposalAudit {
	return dependencyProposalAudit{Component: d.ComponentName, Upstream: d.UpstreamName, Kind: d.Kind, Port: d.Port, Source: d.Source, State: d.State}
}

const proposalCols = `p.id, p.component_id, pc.name, p.upstream_id, pu.name, ` + proposalKindSQL + `, coalesce(nullif(p.outlet, ''), p.port), p.source, p.evidence,
	p.state, p.proposed_at, p.observed_at, p.decided_at`

const proposalFrom = ` from dependency_proposal p
	join component pc on pc.id = p.component_id
	join component pu on pu.id = p.upstream_id`

func scanProposal(row pgx.Row) (*DependencyProposal, error) {
	var d DependencyProposal
	var ev []byte
	if err := row.Scan(&d.ID, &d.ComponentID, &d.ComponentName, &d.UpstreamID, &d.UpstreamName, &d.Kind, &d.Port,
		&d.Source, &ev, &d.State, &d.ProposedAt, &d.ObservedAt, &d.DecidedAt); err != nil {
		return nil, err
	}
	d.Evidence = copyRaw(ev)
	return &d, nil
}

// ListDependencyProposals lists the proposals whose dependent and upstream
// are both within the caller's component read (sortProposals' order). A
// proposal with an end outside read is not listed, nor counted.
func (p *PG) ListDependencyProposals(ctx context.Context, f DependencyProposalFilter, read scope.Set) ([]DependencyProposal, error) {
	switch f.State {
	case "", ProposalOpen, ProposalAccepted, ProposalDismissed:
	default:
		return nil, fmt.Errorf("%w: state %q is not open, accepted or dismissed", ErrDependencyInvalid, f.State)
	}
	var compID string
	if f.Component != "" {
		c, err := scopedByNameInScope(ctx, p.pool, componentConfig, f.Component, componentConfig.resource, read)
		if err != nil {
			return nil, err
		}
		compID = c.ID
	}
	cf := newNamedReadFilter(componentTable, read, 3, "vis_comp")
	args := append([]any{f.State, compID}, cf.Args...)
	rows, err := p.pool.Query(ctx, joinReadFilters(cf)+`select `+proposalCols+proposalFrom+`
		where ($1 = '' or p.state = $1)
		  and ($2 = '' or p.component_id = nullif($2, '')::uuid or p.upstream_id = nullif($2, '')::uuid)
		  and `+cf.Pred("p.component_id")+` and `+cf.Pred("p.upstream_id")+`
		order by p.id`, args...)
	if err != nil {
		return nil, fmt.Errorf("storage: list dependency proposals: %w", err)
	}
	defer rows.Close()
	out := []DependencyProposal{}
	for rows.Next() {
		d, err := scanProposal(rows)
		if err != nil {
			return nil, fmt.Errorf("storage: scan dependency proposal: %w", err)
		}
		out = append(out, *d)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: list dependency proposals: %w", err)
	}
	sortProposals(out)
	return out, nil
}

// decideProposal opens an accept's or a dismiss's transaction on an open
// proposal: the row locked, both its ends resolved in read, and its dependent in
// update (a decision is a fact about the dependent). An end outside read is
// ErrProposalNotFound; a dependent read but not writable is
// ErrComponentForbidden; a decided proposal is ErrProposalDecided. An accept
// passes its read as update: what it takes is what making the connection does,
// on both ends (acceptProposalOnce).
func (p *PG) decideProposal(ctx context.Context, id string, read, update scope.Set) (pgx.Tx, *DependencyProposal, error) {
	if !isUUID(id) {
		return nil, nil, ErrProposalNotFound
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("storage: begin decide dependency proposal: %w", err)
	}
	fail := func(err error) (pgx.Tx, *DependencyProposal, error) {
		_ = tx.Rollback(ctx)
		return nil, nil, err
	}
	// A decision serializes with its source's pass (DiscoverSwitchPorts holds
	// the same lock): a pass that read the edge undeclared must not reopen a
	// proposal an accept closed between its read and its write.
	var source string
	if err := tx.QueryRow(ctx, `select source from dependency_proposal where id = $1`, id).Scan(&source); errors.Is(err, pgx.ErrNoRows) {
		return fail(ErrProposalNotFound)
	} else if err != nil {
		return fail(fmt.Errorf("storage: read dependency proposal: %w", err))
	}
	if err := lockAdvisory(ctx, tx, "dependency_proposal:"+source); err != nil {
		return fail(err)
	}
	d, err := scanProposal(tx.QueryRow(ctx, `select `+proposalCols+proposalFrom+` where p.id = $1 for update of p`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return fail(ErrProposalNotFound)
	}
	if err != nil {
		return fail(fmt.Errorf("storage: read dependency proposal: %w", err))
	}
	if _, err := resolveUpstream(ctx, tx, d.UpstreamID, read); err != nil {
		if errors.Is(err, ErrDependencyUpstreamNotFound) {
			return fail(ErrProposalNotFound)
		}
		return fail(err)
	}
	if _, err := resolveScoped(ctx, tx, componentConfig, d.ComponentID, read, update); err != nil {
		if errors.Is(err, ErrComponentNotFound) {
			return fail(ErrProposalNotFound)
		}
		return fail(err)
	}
	if d.State != ProposalOpen {
		return fail(ErrProposalDecided)
	}
	return tx, d, nil
}

// markDecided stamps the proposal's decision and its audit row in tx.
func markDecided(ctx context.Context, tx pgx.Tx, actorID string, d *DependencyProposal, state, verb string) error {
	before := *d
	if err := tx.QueryRow(ctx, `update dependency_proposal set state = $2, decided_at = now(), decided_by = nullif($3, '')::uuid
		where id = $1 returning decided_at`, d.ID, state, actorID).Scan(&d.DecidedAt); err != nil {
		return fmt.Errorf("storage: decide dependency proposal: %w", err)
	}
	d.State = state
	return writeAuditRes(ctx, tx, actorID, verb, "dependency_proposal", d.ID, before.audit(), d.audit())
}

// AcceptDependencyProposal makes an open proposal a connection, in one
// transaction with its audit rows. It takes what making one by hand takes, edit
// and command rights on both components (holdToLink). The connection is made as
// a create would (the loop check included), or, when the two components already
// have one for the same thing, that one ends and a new one takes its place
// (writeConnection). It returns the accepted proposal and the connection made,
// nil for a host link, which is none.
func (p *PG) AcceptDependencyProposal(ctx context.Context, actorID, id string, sc RelationshipScopes) (*DependencyProposal, *Relationship, error) {
	// The delete of either component takes the proposal and the link from the
	// other end, so the two can cross.
	a, err := retryDeadlock(ctx, func() (acceptedProposal, error) { return p.acceptProposalOnce(ctx, actorID, id, sc) })
	if err != nil {
		return nil, nil, err
	}
	for i := range a.ended {
		p.rejudgePortRules(ctx, &a.ended[i])
	}
	p.rejudgePortRules(ctx, a.made)
	return a.proposal, a.made, nil
}

// acceptedProposal is what one accept did: the connections that made way, and
// the one made.
type acceptedProposal struct {
	proposal *DependencyProposal
	ended    []Relationship
	made     *Relationship
}

func (p *PG) acceptProposalOnce(ctx context.Context, actorID, id string, sc RelationshipScopes) (acceptedProposal, error) {
	var none acceptedProposal
	tx, d, err := p.decideProposal(ctx, id, sc.ComponentRead, sc.ComponentRead)
	if err != nil {
		return none, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := holdToLink(ctx, tx, []linkEnds{{d.UpstreamID, relationship.KindComponent, d.ComponentID}}, sc); err != nil {
		return none, err
	}
	// decideProposal holds the source's lock, so no pass and no create of the
	// same connection runs beside this.
	out := acceptedProposal{proposal: d}
	if d.Kind == DependencyHost {
		// A host link already there is the one proposed: it has no port.
		var there bool
		if err := tx.QueryRow(ctx, `select exists (select 1 from component_dependency where component_id = $1 and upstream_id = $2)`,
			d.ComponentID, d.UpstreamID).Scan(&there); err != nil {
			return none, fmt.Errorf("storage: read component dependency: %w", err)
		}
		if !there {
			if _, err := insertHostLink(ctx, tx, actorID, d.ComponentID, d.UpstreamID); err != nil {
				return none, err
			}
		}
	} else {
		spec := RelationshipSpec{Kind: d.Kind, UpstreamInstance: d.Port}
		if err := spec.validConnection(); err != nil {
			return none, err
		}
		if out.ended, out.made, err = writeConnection(ctx, tx, actorID, connectionSpec{Kind: d.Kind, FromID: d.UpstreamID, FromPort: d.Port,
			ToID: d.ComponentID, By: relationship.ByProposal}); err != nil {
			return none, err
		}
	}
	if err := withdrawDeclaredProposals(ctx, tx, linkShape{ComponentID: d.ComponentID, UpstreamID: d.UpstreamID, Kind: d.Kind, Port: d.Port}, d.ID); err != nil {
		return none, err
	}
	if err := markDecided(ctx, tx, actorID, d, ProposalAccepted, "accept"); err != nil {
		return none, err
	}
	if out.made != nil {
		if err := p.fillConnections(ctx, tx, []*Relationship{out.made}); err != nil {
			return none, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return none, fmt.Errorf("storage: commit accept dependency proposal: %w", err)
	}
	return out, nil
}

// withdrawDeclaredProposals deletes, in tx, every open proposal of exactly the
// link just made (#2875): declared is not proposed, so the list stops offering
// it at once rather than at the source's next pass. A proposal of another shape
// (the same component on another port) stays, and so does keep, the proposal an
// accept is deciding. An open proposal is its source's state, never an
// operator's, so its withdrawal is not audited apart from the link's own write.
func withdrawDeclaredProposals(ctx context.Context, tx pgx.Tx, l linkShape, keep string) error {
	kind, outlet, port, err := storedShape(l.Kind, l.Port)
	if err != nil {
		return nil // no source proposes this kind
	}
	if _, err := tx.Exec(ctx, `delete from dependency_proposal
		where component_id = $1 and upstream_id = $2 and kind = $3 and outlet = $4 and port = $5
		  and state = 'open' and id::text <> $6`, l.ComponentID, l.UpstreamID, kind, outlet, port, keep); err != nil {
		return fmt.Errorf("storage: withdraw the declared edge's proposals: %w", err)
	}
	return nil
}

// DismissDependencyProposal turns an open proposal down, in one transaction
// with its audit row: no edge is written, and its source does not propose the
// same edge again.
func (p *PG) DismissDependencyProposal(ctx context.Context, actorID, id string, read, update scope.Set) (*DependencyProposal, error) {
	tx, d, err := p.decideProposal(ctx, id, read, update)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := markDecided(ctx, tx, actorID, d, ProposalDismissed, "dismiss"); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit dismiss dependency proposal: %w", err)
	}
	return d, nil
}

// reconcileProposals brings source's open proposals on upstream to what it
// found, in tx, and returns how many it opened and withdrew. A finding
// already declared exactly is skipped; any other opens a proposal, or
// refreshes the one it already is (an accepted one whose edge has since
// moved opens again; a dismissed one stays dismissed). Every open proposal
// of the source on the upstream it did not find is withdrawn (deleted: an
// open proposal is the source's state, never an operator's).
func reconcileProposals(ctx context.Context, tx pgx.Tx, source, upstreamID string, found []ProposedEdge, now time.Time) (opened, withdrawn int, err error) {
	// Never nil: pgx sends a nil slice as NULL, and "not (id = any(NULL))"
	// is NULL, which would withdraw nothing when nothing is found.
	kept := []string{}
	for _, e := range found {
		kind, outlet, port, err := storedShape(e.Kind, e.Port)
		if err != nil {
			return 0, 0, err
		}
		var declared bool
		if err := tx.QueryRow(ctx, `select exists(select 1 from connection_relationship c where c.to_component_id = $1 and c.from_component_id = $2
				and c.kind = $3 and coalesce(c.from_port, '') = $4 and c.ended_at is null)
			or ($3 = 'host' and exists(select 1 from component_dependency h where h.component_id = $1 and h.upstream_id = $2))`,
			e.ComponentID, e.UpstreamID, e.Kind, e.Port).Scan(&declared); err != nil {
			return 0, 0, fmt.Errorf("storage: read declared edge: %w", err)
		}
		if declared {
			continue
		}
		ev, err := json.Marshal(e.Evidence)
		if err != nil {
			return 0, 0, fmt.Errorf("storage: proposal evidence: %w", err)
		}
		var id string
		var inserted bool
		if err := tx.QueryRow(ctx, `
			insert into dependency_proposal (component_id, upstream_id, kind, outlet, port, source, evidence, proposed_at, observed_at)
			values ($1, $2, $3, $4, $5, $6, $7, $8, $8)
			on conflict on constraint dependency_proposal_edge_key do update set
				evidence = excluded.evidence, observed_at = excluded.observed_at, source = excluded.source,
				state = case when dependency_proposal.state = 'dismissed' then 'dismissed' else 'open' end,
				proposed_at = case when dependency_proposal.state = 'accepted' then excluded.proposed_at else dependency_proposal.proposed_at end,
				decided_at = case when dependency_proposal.state = 'dismissed' then dependency_proposal.decided_at end,
				decided_by = case when dependency_proposal.state = 'dismissed' then dependency_proposal.decided_by end
			returning id, (xmax = 0) or (proposed_at = $8 and state = 'open')`,
			e.ComponentID, e.UpstreamID, kind, outlet, port, source, ev, now).Scan(&id, &inserted); err != nil {
			return 0, 0, fmt.Errorf("storage: write dependency proposal: %w", err)
		}
		if inserted {
			opened++
		}
		kept = append(kept, id)
	}
	tag, err := tx.Exec(ctx, `delete from dependency_proposal
		where upstream_id = $1 and source = $2 and state = 'open' and not (id = any($3::uuid[]))`, upstreamID, source, kept)
	if err != nil {
		return 0, 0, fmt.Errorf("storage: withdraw dependency proposals: %w", err)
	}
	return opened, int(tag.RowsAffected()), nil
}

// sortProposals orders a list: open proposals first, then by upstream, its
// port as people count them (ge2 before ge10) and dependent. Pure.
func sortProposals(ps []DependencyProposal) {
	slices.SortStableFunc(ps, func(a, b DependencyProposal) int {
		return cmp.Or(cmp.Compare(btoi(a.State != ProposalOpen), btoi(b.State != ProposalOpen)),
			cmp.Compare(a.UpstreamName, b.UpstreamName), discovery.NaturalCompare(a.Port, b.Port),
			cmp.Compare(a.ComponentName, b.ComponentName))
	})
}
