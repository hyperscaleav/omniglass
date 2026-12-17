package storage

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/hyperscaleav/omniglass/internal/discovery"
	"github.com/hyperscaleav/omniglass/internal/relationship"
	"github.com/jackc/pgx/v5"
)

// Relationship proposals (#3634, Epic #3624): a relationship a source found
// evidence for, held for an operator to accept or dismiss and never applied on
// its own. Any type whose catalog row allows proposals can be proposed, in its
// own shape. There is one row for each proposed relationship: a dismissed one
// keeps that exact relationship from being proposed again, and the same
// component on another port is a new proposal.
//
// Locks go one way: the proposal's row, then the type's lock. A create takes
// its relationship's open proposals off before it locks the type, so it and an
// accept never wait on each other.

// Relationship proposal sentinels.
var (
	// ErrRelationshipProposalNotFound is a proposal that does not exist, or
	// one with an end outside the caller's read: the same answer for both.
	ErrRelationshipProposalNotFound = errors.New("storage: relationship proposal not found")
	// ErrRelationshipProposalDecided is an accept or a dismiss of a proposal
	// already accepted or dismissed.
	ErrRelationshipProposalDecided = errors.New("storage: relationship proposal already decided")
	// ErrRelationshipProposalState is a list asked for a state no proposal has.
	ErrRelationshipProposalState = errors.New("storage: a proposal's state is open, accepted or dismissed")
)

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
	CreatedAt, ObservedAt                         time.Time
	DecidedAt                                     *time.Time
	keyID                                         string
}

// RelationshipProposalFilter narrows a list: by state, by type, and to the
// proposals with a component at either end (name, uuid or dotted address).
type RelationshipProposalFilter struct{ State, Type, Component string }

// RelationshipProposalList is the proposals whose both ends the caller can
// read, and how many more there are.
type RelationshipProposalList struct {
	Proposals []RelationshipProposal
	Hidden    int
}

// AcceptedProposal is what an accept did: the proposal, the relationship it
// made and, when the component had moved, the relationship that ended.
type AcceptedProposal struct {
	Proposal     *RelationshipProposal
	Relationship *Relationship
	Ended        *Relationship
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

const relationshipProposalSQL = `select p.id::text, p.relationship_type, uc.id::text, uc.name, coalesce(uc.label, ''), coalesce(p.upstream_instance, ''),
		case when p.downstream_system_id is not null then 'system' else 'component' end,
		coalesce(p.downstream_component_id, p.downstream_system_id)::text, coalesce(ds.name, dc.name), coalesce(ds.label, dc.label, ''), coalesce(p.downstream_instance, ''),
		coalesce(pt.name, ''), coalesce(p.key_id::text, ''), coalesce(p.value, ''), coalesce(p.carries, ''),
		p.source, p.evidence, p.state, p.created_at, p.observed_at, p.decided_at
	from relationship_proposal p
	join component uc on uc.id = p.upstream_component_id
	left join component dc on dc.id = p.downstream_component_id
	left join system ds on ds.id = p.downstream_system_id
	left join property_type pt on pt.id = p.key_id`

func scanRelationshipProposal(row pgx.Row) (*RelationshipProposal, error) {
	var d RelationshipProposal
	var ev []byte
	if err := row.Scan(&d.ID, &d.Type, &d.UpstreamID, &d.UpstreamName, &d.UpstreamLabel, &d.UpstreamInstance,
		&d.DownstreamKind, &d.DownstreamID, &d.DownstreamName, &d.DownstreamLabel, &d.DownstreamInstance,
		&d.Key, &d.keyID, &d.Value, &d.Carries, &d.Source, &ev, &d.State, &d.CreatedAt, &d.ObservedAt, &d.DecidedAt); err != nil {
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

// ListRelationshipProposals lists the proposals whose both ends the caller can
// read: open first, then by upstream, its instance as people count them, and
// downstream. One with an end it cannot read is counted, as the relationship
// lists count theirs: with a component named, the other end; else the
// upstream of a downstream it can read.
func (p *PG) ListRelationshipProposals(ctx context.Context, f RelationshipProposalFilter, sc RelationshipScopes) (*RelationshipProposalList, error) {
	if !slices.Contains([]string{"", ProposalOpen, ProposalAccepted, ProposalDismissed}, f.State) {
		return nil, ErrRelationshipProposalState
	}
	if !knownRelationshipType(f.Type) {
		return nil, ErrRelationshipTypeUnknown
	}
	component := ""
	if f.Component != "" {
		c, err := scopedByNameInScope(ctx, p.pool, componentConfig, f.Component, "component", sc.ComponentRead)
		if err != nil {
			return nil, err
		}
		component = c.ID
	}
	args := []any{f.State, f.Type, component}
	cf := newNamedReadFilter(componentTable, sc.ComponentRead, len(args)+1, "vis_comp")
	args = append(args, cf.Args...)
	sf := newNamedReadFilter(systemTable, sc.SystemRead, len(args)+1, "vis_sys")
	args = append(args, sf.Args...)
	with := joinReadFilters(cf, sf)
	asked := ` where ($1 = '' or p.state = $1) and ($2 = '' or p.relationship_type = $2)
		and ($3 = '' or p.upstream_component_id = nullif($3, '')::uuid or p.downstream_component_id = nullif($3, '')::uuid)`
	down := `(case when p.downstream_system_id is not null then ` + sf.Pred("p.downstream_system_id") + ` else ` + cf.Pred("p.downstream_component_id") + ` end)`
	both := `(` + cf.Pred("p.upstream_component_id") + ` and ` + down + `)`

	b := &pgx.Batch{}
	b.Queue(with+` select count(*) from relationship_proposal p`+asked+` and not `+both+` and ($3 <> '' or `+down+`)`, args...)
	b.Queue(with+relationshipProposalSQL+asked+` and `+both+` order by p.id`, args...)
	br := p.pool.SendBatch(ctx, b)
	defer func() { _ = br.Close() }()
	out := &RelationshipProposalList{Proposals: []RelationshipProposal{}}
	if err := br.QueryRow().Scan(&out.Hidden); err != nil {
		return nil, fmt.Errorf("storage: count hidden relationship proposals: %w", err)
	}
	rows, err := br.Query()
	if err != nil {
		return nil, fmt.Errorf("storage: list relationship proposals: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		d, err := scanRelationshipProposal(rows)
		if err != nil {
			return nil, fmt.Errorf("storage: scan relationship proposal: %w", err)
		}
		out.Proposals = append(out.Proposals, *d)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: list relationship proposals: %w", err)
	}
	rows.Close()
	slices.SortStableFunc(out.Proposals, func(a, b RelationshipProposal) int {
		return cmp.Or(cmp.Compare(btoi(a.State != ProposalOpen), btoi(b.State != ProposalOpen)), cmp.Compare(a.UpstreamName, b.UpstreamName),
			discovery.NaturalCompare(a.UpstreamInstance, b.UpstreamInstance), cmp.Compare(a.DownstreamName, b.DownstreamName), cmp.Compare(a.Type, b.Type))
	})
	ptrs := make([]*RelationshipProposal, len(out.Proposals))
	for i := range out.Proposals {
		ptrs[i] = &out.Proposals[i]
	}
	if err := readProposalRows(ctx, p.pool, ptrs); err != nil {
		return nil, err
	}
	return out, nil
}

// lockRelationshipProposal reads and locks an open proposal for a decision,
// and holds the caller to both its ends as a write of the relationship does.
func lockRelationshipProposal(ctx context.Context, tx pgx.Tx, id string, sc RelationshipScopes) (*RelationshipProposal, error) {
	if !isUUID(id) {
		return nil, ErrRelationshipProposalNotFound
	}
	d, err := scanRelationshipProposal(tx.QueryRow(ctx, relationshipProposalSQL+` where p.id = $1 for update of p`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrRelationshipProposalNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("storage: read relationship proposal: %w", err)
	}
	ends := relationshipEnds{relationship.KindComponent, d.UpstreamID, d.DownstreamKind, d.DownstreamID}
	if err := ends.checkWrite(ctx, tx, d.Type, sc, ErrRelationshipProposalNotFound); err != nil {
		return nil, err
	}
	if d.State != ProposalOpen {
		return nil, ErrRelationshipProposalDecided
	}
	if err := readProposalRows(ctx, tx, []*RelationshipProposal{d}); err != nil {
		return nil, err
	}
	return d, nil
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

// AcceptRelationshipProposal makes an open proposal's relationship, in one
// transaction with its audit rows. It goes through a person's create, so the
// type refuses the same things. The component found on another port of the
// same switch has moved, so the relationship it had there ends first
// (movedFrom).
func (p *PG) AcceptRelationshipProposal(ctx context.Context, actorID, id string, sc RelationshipScopes) (*AcceptedProposal, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin accept relationship proposal: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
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
	out := &AcceptedProposal{Proposal: d}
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
	if err := decideRelationshipProposal(ctx, tx, actorID, d, ProposalAccepted, "accept"); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit accept relationship proposal: %w", err)
	}
	p.relationshipsMoved(ctx, out.Ended, out.Relationship)
	return out, nil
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

// DismissRelationshipProposal turns an open proposal down, in one transaction
// with its audit row. Nothing is made, and that exact relationship is not
// proposed again.
func (p *PG) DismissRelationshipProposal(ctx context.Context, actorID, id string, sc RelationshipScopes) (*RelationshipProposal, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin dismiss relationship proposal: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	d, err := lockRelationshipProposal(ctx, tx, id, sc)
	if err != nil {
		return nil, err
	}
	if err := decideRelationshipProposal(ctx, tx, actorID, d, ProposalDismissed, "dismiss"); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit dismiss relationship proposal: %w", err)
	}
	return d, nil
}

// withdrawRelationshipProposals deletes, in tx, the open proposal of the very
// relationship being made: what is there is not proposed, so the list stops
// offering it at once. A proposal of another shape stays. An open proposal is
// its source's and never an operator's, so this is not audited apart from the
// create.
func withdrawRelationshipProposals(ctx context.Context, tx pgx.Tx, upID, downID, keyID string, spec RelationshipSpec) error {
	componentID, systemID := relationshipEndArc(spec.DownstreamKind, downID)
	if _, err := tx.Exec(ctx, `delete from relationship_proposal where state = 'open' and relationship_type = $1 and upstream_component_id = $2
			and downstream_component_id is not distinct from $3::uuid and downstream_system_id is not distinct from $4::uuid
			and upstream_instance is not distinct from nullif($5, '') and downstream_instance is not distinct from nullif($6, '')
			and key_id is not distinct from nullif($7, '')::uuid`,
		spec.Type, upID, componentID, systemID, spec.UpstreamInstance, spec.DownstreamInstance, keyID); err != nil {
		return fmt.Errorf("storage: withdraw the relationship's proposal: %w", err)
	}
	return nil
}
