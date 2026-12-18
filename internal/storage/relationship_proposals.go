package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/hyperscaleav/omniglass/internal/relationship"
	"github.com/jackc/pgx/v5"
)

// Relationship proposals (#3634, Epic #3624): a relationship a source found
// evidence for, held for an operator to approve or reject and never applied on
// its own. They are the first kind of item in the approvals inbox (#3754,
// approvals.go): this file is that kind's own part, how to load one, approve
// one and reject one. Any type whose catalog row allows proposals can be
// proposed, in its own shape. There is one row for each proposed relationship:
// a rejected one keeps that exact relationship from being proposed again, and
// the same component on another port is a new proposal.
//
// Locks go one way: the source's advisory lock, then the proposal's row, then
// the type's lock. A create takes its relationship's waiting proposals off
// before it locks the type, so it and an approval never wait on each other.

// SourceSwitchTables is the source that proposes a connection on a switch port
// from the switch's LLDP neighbor and forwarding tables.
const SourceSwitchTables = "switch-tables"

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

// RelationshipProposal is one proposed relationship: its type, ends and
// instances as Relationship has them, what proposed it, the evidence (a JSON
// array of ProposalEvidence) and its state.
type RelationshipProposal struct {
	ID                                            string
	Type                                          string
	UpstreamID, UpstreamName, UpstreamLabel       string
	UpstreamInstance, UpstreamRow                 string
	DownstreamKind                                string
	DownstreamID, DownstreamName, DownstreamLabel string
	DownstreamInstance, DownstreamRow             string
	Key, Value, Carries                           string
	Source                                        string
	Evidence                                      json.RawMessage
	State                                         string
	ProposedAt, ObservedAt                        time.Time
	DecidedAt                                     *time.Time
	keyID                                         string
}

type relationshipProposalAudit struct {
	Type               string `json:"relationship_type"`
	Upstream           string `json:"upstream"`
	UpstreamInstance   string `json:"upstream_instance"`
	DownstreamKind     string `json:"downstream_kind"`
	Downstream         string `json:"downstream"`
	DownstreamInstance string `json:"downstream_instance,omitempty"`
	Key                string `json:"key,omitempty"`
	Value              string `json:"value,omitempty"`
	Carries            string `json:"carries,omitempty"`
	Source             string `json:"source"`
	State              string `json:"state"`
}

func (d *RelationshipProposal) audit() relationshipProposalAudit {
	return relationshipProposalAudit{Type: d.Type, Upstream: d.UpstreamName, UpstreamInstance: d.UpstreamInstance, DownstreamKind: d.DownstreamKind,
		Downstream: d.DownstreamName, DownstreamInstance: d.DownstreamInstance, Key: d.Key, Value: d.Value, Carries: d.Carries, Source: d.Source, State: d.State}
}

// relationshipProposalSQL reads proposals with the names of their ends. Each end
// is looked up by its key, row by row, so reading a page of them never reads a
// table whole.
const relationshipProposalSQL = `select p.id::text, p.relationship_type, uc.id::text, uc.name, coalesce(uc.label, ''), coalesce(p.upstream_instance, ''),
		case when p.downstream_system_id is not null then 'system' else 'component' end,
		coalesce(p.downstream_component_id, p.downstream_system_id)::text, coalesce(ds.name, dc.name), coalesce(ds.label, dc.label, ''), coalesce(p.downstream_instance, ''),
		coalesce(pt.name, ''), coalesce(p.key_id::text, ''), coalesce(p.value, ''), coalesce(p.carries, ''),
		p.source, p.evidence, p.state, p.proposed_at, p.observed_at, p.decided_at
	from relationship_proposal p
	join component uc on uc.id = p.upstream_component_id
	left join lateral (select name, label from component where id = p.downstream_component_id) dc on true
	left join lateral (select name, label from system where id = p.downstream_system_id) ds on true
	left join lateral (select name from property_type where id = p.key_id) pt on true`

func scanRelationshipProposal(row pgx.Row) (*RelationshipProposal, error) {
	var d RelationshipProposal
	var ev []byte
	if err := row.Scan(&d.ID, &d.Type, &d.UpstreamID, &d.UpstreamName, &d.UpstreamLabel, &d.UpstreamInstance,
		&d.DownstreamKind, &d.DownstreamID, &d.DownstreamName, &d.DownstreamLabel, &d.DownstreamInstance,
		&d.Key, &d.keyID, &d.Value, &d.Carries, &d.Source, &ev, &d.State, &d.ProposedAt, &d.ObservedAt, &d.DecidedAt); err != nil {
		return nil, err
	}
	d.Evidence = copyRaw(ev)
	return &d, nil
}

// readProposalRows fills the word for the row at each end of the proposals,
// all in one read.
func readProposalRows(ctx context.Context, q querier, ps []*RelationshipProposal) error {
	var asks []rowAsk
	var into []*string
	for _, d := range ps {
		t, _ := relationship.ByName(d.Type)
		if d.UpstreamInstance != "" && d.Key == "" {
			asks, into = append(asks, rowAsk{d.UpstreamID, d.UpstreamInstance, relationship.RowNouns(t.UpstreamInstances)}), append(into, &d.UpstreamRow)
		}
		if d.DownstreamInstance != "" && d.DownstreamKind == relationship.KindComponent {
			asks, into = append(asks, rowAsk{d.DownstreamID, d.DownstreamInstance, relationship.RowNouns(t.DownstreamInstances)}), append(into, &d.DownstreamRow)
		}
	}
	rows, err := readRows(ctx, q, asks)
	if err != nil {
		return err
	}
	for i, r := range rows {
		*into[i] = r.noun
	}
	return nil
}

// lockRelationshipProposal reads and locks a proposal for a decision, and holds
// the caller to both its ends as a write of the relationship does. An end
// outside the caller's read is not found, the same answer as no proposal at
// all; an end read but not writable is the end's refusal, named as the
// approvals inbox words it (needs).
func lockRelationshipProposal(ctx context.Context, tx pgx.Tx, id string, sc ApprovalScopes) (*RelationshipProposal, error) {
	if !isUUID(id) {
		return nil, ErrApprovalNotFound
	}
	// A decision goes one way with its source's pass: the source's lock first,
	// so a pass that read the relationship undeclared cannot reopen a proposal
	// an approval closed between its read and its write.
	var source string
	if err := tx.QueryRow(ctx, `select source from relationship_proposal where id = $1`, id).Scan(&source); errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrApprovalNotFound
	} else if err != nil {
		return nil, fmt.Errorf("storage: read relationship proposal: %w", err)
	}
	if err := lockAdvisory(ctx, tx, proposalSourceLock(source)); err != nil {
		return nil, err
	}
	d, err := scanRelationshipProposal(tx.QueryRow(ctx, relationshipProposalSQL+` where p.id = $1 for update of p`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrApprovalNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("storage: read relationship proposal: %w", err)
	}
	ends := relationshipEnds{relationship.KindComponent, d.UpstreamID, d.DownstreamKind, d.DownstreamID}
	if err := ends.checkWrite(ctx, tx, d.Type, sc.RelationshipScopes, ErrApprovalNotFound); err != nil {
		var end *RelationshipEndError
		if errors.As(err, &end) {
			return nil, d.needs(end)
		}
		return nil, err
	}
	if d.State != ApprovalWaiting {
		return nil, &ApprovalDecidedError{State: d.State}
	}
	if err := readProposalRows(ctx, tx, []*RelationshipProposal{d}); err != nil {
		return nil, err
	}
	return d, nil
}

// proposalSourceLock is the advisory lock a source's pass and a decision on
// one of its proposals share.
func proposalSourceLock(source string) string { return "relationship_proposal:" + source }

// needs words an end's refusal for the inbox: what the caller lacks and on
// which component or system.
func (d *RelationshipProposal) needs(end *RelationshipEndError) error {
	t, _ := relationship.ByName(d.Type)
	name, perm := d.DownstreamName, relationship.PermissionUpdate
	if end.End == "upstream" {
		name, perm = d.UpstreamName, t.UpstreamPermission
	}
	return &ApprovalRefusal{Reason: fmt.Sprintf("You need %s access to %s", perm, name)}
}

// decideRelationshipProposal stamps the decision on a locked proposal, with
// its audit row.
func decideRelationshipProposal(ctx context.Context, tx pgx.Tx, actorID string, d *RelationshipProposal, state, verb string) error {
	before := d.audit()
	if err := tx.QueryRow(ctx, `update relationship_proposal set state = $2, decided_at = now(), decided_by = nullif($3, '')::uuid
		where id = $1 returning decided_at`, d.ID, state, actorID).Scan(&d.DecidedAt); err != nil {
		return fmt.Errorf("storage: decide relationship proposal: %w", err)
	}
	d.State = state
	return writeAuditRes(ctx, tx, actorID, verb, "relationship_proposal", d.ID, before, d.audit())
}

// approveRelationshipProposal makes a waiting proposal's relationship, in the
// caller's transaction with its audit rows. It goes through a person's create,
// so the type refuses the same things. The component found on another port of
// the same switch has moved, so the relationship it had there ends first
// (movedFrom).
func approveRelationshipProposal(ctx context.Context, tx pgx.Tx, actorID, id string, sc ApprovalScopes) (*ApprovalDone, error) {
	d, err := lockRelationshipProposal(ctx, tx, id, sc)
	if err != nil {
		return nil, err
	}
	t, _ := relationship.ByName(d.Type)
	// The key goes by its id: the proposal names one property type, and its
	// name may have come to reach another since.
	spec := RelationshipSpec{Type: d.Type, UpstreamKind: relationship.KindComponent, Upstream: d.UpstreamID, UpstreamInstance: d.UpstreamInstance,
		DownstreamKind: d.DownstreamKind, Downstream: d.DownstreamID, DownstreamInstance: d.DownstreamInstance,
		Key: d.keyID, Value: d.Value, Carries: d.Carries, By: relationship.ByProposal}
	if err := spec.check(t); err != nil {
		return nil, err
	}
	out := &ApprovalDone{Proposal: d}
	from, err := movedFrom(ctx, tx, t, d)
	if err != nil {
		return nil, err
	}
	if from != nil {
		if out.Ended, err = endRelationship(ctx, tx, actorID, from); err != nil {
			return nil, err
		}
	}
	if out.Relationship, err = insertRelationship(ctx, tx, actorID, t, d.UpstreamID, d.DownstreamID, spec); err != nil {
		return nil, err
	}
	if err := decideRelationshipProposal(ctx, tx, actorID, d, ApprovalApproved, "approve"); err != nil {
		return nil, err
	}
	return out, nil
}

// rejectRelationshipProposal turns a waiting proposal down, in the caller's
// transaction with its audit row. Nothing is made, and that exact relationship
// is not proposed again.
func rejectRelationshipProposal(ctx context.Context, tx pgx.Tx, actorID, id string, sc ApprovalScopes) (*ApprovalDone, error) {
	d, err := lockRelationshipProposal(ctx, tx, id, sc)
	if err != nil {
		return nil, err
	}
	if err := decideRelationshipProposal(ctx, tx, actorID, d, ApprovalRejected, "reject"); err != nil {
		return nil, err
	}
	return &ApprovalDone{Proposal: d}, nil
}

// movedFrom is the live relationship an accepted proposal takes the place of,
// locked, or nil. A component is plugged into a switch at one port and sits in
// a frame in one card slot, so a connection or a host between the same two
// components on another instance is where it was before. Two of them, or one in
// a quorum group, were put there on purpose and stay. The other types keep
// what they have: a component can take power from two outlets of one PDU.
func movedFrom(ctx context.Context, tx pgx.Tx, t relationship.Type, d *RelationshipProposal) (*Relationship, error) {
	if t.Name != relationship.TypeConnection && t.Name != relationship.TypeHost {
		return nil, nil
	}
	if err := lockRelationshipType(ctx, tx, t.Name); err != nil {
		return nil, err
	}
	rows, err := tx.Query(ctx, `select id::text from `+t.Table()+` where upstream_component_id = $1 and downstream_component_id = $2 and ended_at is null for update`, d.UpstreamID, d.DownstreamID)
	if err != nil {
		return nil, fmt.Errorf("storage: where the component was: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("storage: where the component was: %w", err)
	}
	if len(ids) != 1 {
		return nil, nil
	}
	r, err := readRelationship(ctx, tx, t.Name, ids[0])
	if err != nil {
		return nil, fmt.Errorf("storage: where the component was: %w", err)
	}
	if r.QuorumGroup != "" || r.UpstreamInstance == d.UpstreamInstance {
		return nil, nil
	}
	return r, nil
}

// withdrawRelationshipProposals deletes, in tx, the waiting proposal of the very
// relationship being made: what is there is not proposed, so the list stops
// offering it at once. A proposal of another shape stays. A waiting proposal is
// its source's and never an operator's, so this is not audited apart from the
// create.
func withdrawRelationshipProposals(ctx context.Context, tx pgx.Tx, upID, downID, keyID string, spec RelationshipSpec) error {
	componentID, systemID := relationshipEndArc(spec.DownstreamKind, downID)
	if _, err := tx.Exec(ctx, `delete from relationship_proposal where state = 'waiting' and relationship_type = $1 and upstream_component_id = $2
			and downstream_component_id is not distinct from $3::uuid and downstream_system_id is not distinct from $4::uuid
			and upstream_instance is not distinct from nullif($5, '') and downstream_instance is not distinct from nullif($6, '')
			and key_id is not distinct from nullif($7, '')::uuid`,
		spec.Type, upID, componentID, systemID, spec.UpstreamInstance, spec.DownstreamInstance, keyID); err != nil {
		return fmt.Errorf("storage: withdraw the relationship's proposal: %w", err)
	}
	return nil
}

// approvableRelationshipProposals counts the waiting proposals the caller may
// decide: every end inside its read, update on the downstream, and update on
// the upstream when the type asks for it (a type that asks only for read there
// is held by the read). It reads the waiting rows by their index.
func approvableRelationshipProposals(ctx context.Context, q querier, sc ApprovalScopes) (int, error) {
	rc := newNamedReadFilter(componentTable, sc.ComponentRead, 1, "rd_comp")
	rs := newNamedReadFilter(systemTable, sc.SystemRead, 1+len(rc.Args), "rd_sys")
	uc := newNamedReadFilter(componentTable, sc.ComponentUpdate, 1+len(rc.Args)+len(rs.Args), "upd_comp")
	us := newNamedReadFilter(systemTable, sc.SystemUpdate, 1+len(rc.Args)+len(rs.Args)+len(uc.Args), "upd_sys")
	args := append(append(append(append([]any{}, rc.Args...), rs.Args...), uc.Args...), us.Args...)
	var n int
	err := q.QueryRow(ctx, joinReadFilters(rc, rs, uc, us)+` select count(*) from relationship_proposal p
		join relationship_type t on t.name = p.relationship_type
		where p.state = 'waiting'
		  and `+rc.Pred("p.upstream_component_id")+`
		  and (p.downstream_component_id is null or `+rc.Pred("p.downstream_component_id")+`)
		  and (p.downstream_system_id is null or `+rs.Pred("p.downstream_system_id")+`)
		  and (p.downstream_component_id is null or `+uc.Pred("p.downstream_component_id")+`)
		  and (p.downstream_system_id is null or `+us.Pred("p.downstream_system_id")+`)
		  and (t.upstream_permission = 'read' or `+uc.Pred("p.upstream_component_id")+`)`, args...).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("storage: count approvable proposals: %w", err)
	}
	return n, nil
}
