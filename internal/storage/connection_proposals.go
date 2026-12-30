package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// Proposed connections (#2875, ADR-2875; #4167): a connection a discovery
// source found evidence for, pending until someone approves or rejects it in
// Approvals (approval_connections.go). A source never makes one. It reconciles
// its own pending proposals on a component against what it found
// (reconcileProposals): a new finding opens a proposal, one it still finds
// keeps its evidence fresh, and one it no longer finds is withdrawn.
//
// A connection already there exactly as found is not proposed. A rejected
// proposal keeps that exact connection from being proposed again. The same
// component on another port is another proposal.

// The states of a proposed connection.
const (
	proposalPending  = "pending"
	proposalApproved = "approved"
	proposalRejected = "rejected"
)

// SourceSwitchTables is the source that proposes a network link on a switch port
// from the switch's LLDP neighbor and forwarding tables.
const SourceSwitchTables = "switch-tables"

// lockProposals takes a source's lock. Its pass, a decision on what it
// proposed, and a connection made by hand all take it first, so a pass never
// proposes what another is making, and none of them deadlock.
func lockProposals(ctx context.Context, tx pgx.Tx, source string) error {
	return lockAdvisory(ctx, tx, "connection_proposal:"+source)
}

// linkShape is what makes two proposals, or a proposal and a connection, the
// same: the two components, the kind and the port it comes from.
type linkShape struct{ FromID, FromPort, ToID, Kind string }

func connectionShape(r *Relationship) linkShape {
	return linkShape{FromID: r.UpstreamID, FromPort: r.UpstreamInstance, ToID: r.DownstreamID, Kind: r.Kind}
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

// foundConnection is a connection a source found, the evidence for it, and how
// many devices the switch itself says are on the port.
type foundConnection struct {
	linkShape
	Evidence      []ProposalEvidence
	PortNeighbors int
}

// withdrawDeclaredProposals deletes, in tx, the pending proposal of exactly the
// connection just made (#2875), so the list stops offering it at once rather
// than at the source's next pass. A proposal of another shape (the same
// component on another port) stays, and so does keep, the proposal an approval
// is deciding. A pending proposal is its source's state, never an operator's,
// so its withdrawal is not audited apart from the connection's own write.
func withdrawDeclaredProposals(ctx context.Context, tx pgx.Tx, l linkShape, keep string) error {
	if _, err := tx.Exec(ctx, `delete from connection_proposal
		where from_component_id = $1 and from_port is not distinct from nullif($2, '') and to_component_id = $3 and kind = $4
		  and state = 'pending' and id::text <> $5`, l.FromID, l.FromPort, l.ToID, l.Kind, keep); err != nil {
		return fmt.Errorf("storage: withdraw the proposals of a connection made: %w", err)
	}
	return nil
}

// reconcileProposals brings source's pending proposals on fromID to what it
// found, in tx, and returns how many it opened and withdrew. A finding that is
// connected already is skipped. Any other opens a proposal, or refreshes the
// one it already is (an approved one whose connection has since ended or moved
// is pending again; a rejected one stays rejected). Every pending proposal of
// the source there that it did not find is withdrawn (deleted: a pending
// proposal is the source's state, never an operator's).
func reconcileProposals(ctx context.Context, tx pgx.Tx, source, fromID string, found []foundConnection, now time.Time) (opened, withdrawn int, err error) {
	// Never nil: pgx sends a nil slice as NULL, and "not (id = any(NULL))"
	// is NULL, which would withdraw nothing when nothing is found.
	kept := []string{}
	for _, f := range found {
		ev, err := json.Marshal(f.Evidence)
		if err != nil {
			return 0, 0, fmt.Errorf("storage: proposal evidence: %w", err)
		}
		var id string
		var isNew bool
		err = tx.QueryRow(ctx, `
			insert into connection_proposal as p (from_component_id, from_port, to_component_id, kind, source, evidence, port_neighbors, proposed_at, observed_at)
			select $1::uuid, nullif($2::text, ''), $3::uuid, $4::text, $5, $6, $7, $8, $8
			where not exists (select 1 from connection_relationship c where c.to_component_id = $3 and c.from_component_id = $1
				and c.kind = $4 and c.from_port is not distinct from nullif($2, '') and c.ended_at is null)
			on conflict on constraint connection_proposal_key do update set
				evidence = excluded.evidence, observed_at = excluded.observed_at, source = excluded.source, port_neighbors = excluded.port_neighbors,
				state = case when p.state = 'rejected' then 'rejected' else 'pending' end,
				proposed_at = case when p.state = 'approved' then excluded.proposed_at else p.proposed_at end,
				decided_at = case when p.state = 'rejected' then p.decided_at end,
				decided_by = case when p.state = 'rejected' then p.decided_by end
			returning id::text, (xmax = 0) or (proposed_at = $8 and state = 'pending')`,
			f.FromID, f.FromPort, f.ToID, f.Kind, source, ev, f.PortNeighbors, now).Scan(&id, &isNew)
		if errors.Is(err, pgx.ErrNoRows) {
			continue // connected already
		}
		if err != nil {
			return 0, 0, fmt.Errorf("storage: write a proposed connection: %w", err)
		}
		if isNew {
			opened++
		}
		kept = append(kept, id)
	}
	tag, err := tx.Exec(ctx, `delete from connection_proposal
		where from_component_id = $1 and source = $2 and state = 'pending' and not (id = any($3::uuid[]))`, fromID, source, kept)
	if err != nil {
		return 0, 0, fmt.Errorf("storage: withdraw proposed connections: %w", err)
	}
	return opened, int(tag.RowsAffected()), nil
}
