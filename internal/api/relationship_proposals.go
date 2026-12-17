package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// Relationship proposals (#3634, Epic #3624): relationships of any type that a
// source found evidence for, held for an operator to accept or dismiss.
// Nothing here makes a relationship but an accept, which goes through a
// person's create. Reads and writes follow the relationship routes: listed
// when the caller can read both ends, decided by whoever may make the
// relationship.

type relationshipProposalBody struct {
	ID                 string                 `json:"id" doc:"The proposal's uuid, the address its :accept and :dismiss take"`
	Type               string                 `json:"type" doc:"The type of the relationship proposed, such as connection (GET /relationship-types lists them)"`
	Upstream           string                 `json:"upstream" doc:"Name of the component the relationship would start from, such as the switch"`
	UpstreamLabel      string                 `json:"upstream_label,omitempty" doc:"What an operator reads for the upstream; absent when it has no label, and the name stands in"`
	UpstreamID         string                 `json:"upstream_id" doc:"The upstream's uuid, the address to navigate by"`
	UpstreamInstance   string                 `json:"upstream_instance,omitempty" doc:"The row of the upstream it would be on, such as the switch's port; absent when it names none"`
	UpstreamRow        string                 `json:"upstream_row,omitempty" doc:"What the upstream's driver calls that row, such as port; absent when no driver of the upstream reads it"`
	Downstream         string                 `json:"downstream" doc:"Name of the component or system the relationship would point to"`
	DownstreamLabel    string                 `json:"downstream_label,omitempty" doc:"What an operator reads for the downstream; absent when it has no label, and the name stands in"`
	DownstreamKind     string                 `json:"downstream_kind" enum:"component,system" doc:"What kind of thing the downstream is"`
	DownstreamID       string                 `json:"downstream_id" doc:"The downstream's uuid, the address to navigate by"`
	DownstreamInstance string                 `json:"downstream_instance,omitempty" doc:"The row of the downstream it would be on, such as a power supply; absent when it names none"`
	DownstreamRow      string                 `json:"downstream_row,omitempty" doc:"What the downstream's driver calls that row, such as supply; absent when no driver of the downstream reads it"`
	Carries            string                 `json:"carries,omitempty" enum:"media,audio,control" doc:"What a proposed signal carries; absent for every other type"`
	Key                string                 `json:"key,omitempty" doc:"The record's key, when the relationship would be on a record; absent otherwise"`
	Value              string                 `json:"value,omitempty" doc:"The record's value, when the relationship would be on a record; absent otherwise"`
	Source             string                 `json:"source" doc:"What proposed it, such as switch-tables: the upstream's LLDP neighbor and forwarding tables"`
	State              string                 `json:"state" enum:"open,accepted,dismissed" doc:"open (waiting for an operator), accepted (its relationship was made) or dismissed (turned down: this exact relationship is not proposed again)"`
	Evidence           []proposalEvidenceBody `json:"evidence" doc:"The table entries behind the proposal"`
	ProposedAt         time.Time              `json:"proposed_at" doc:"When the source first proposed it"`
	ObservedAt         time.Time              `json:"observed_at" doc:"When the source last found it"`
	DecidedAt          *time.Time             `json:"decided_at,omitempty" doc:"When an operator accepted or dismissed it; absent while open"`
}

func toRelationshipProposalBody(d storage.RelationshipProposal) relationshipProposalBody {
	out := relationshipProposalBody{
		ID: d.ID, Type: d.Type,
		Upstream: d.UpstreamName, UpstreamLabel: d.UpstreamLabel, UpstreamID: d.UpstreamID, UpstreamInstance: d.UpstreamInstance, UpstreamRow: d.UpstreamRow,
		Downstream: d.DownstreamName, DownstreamLabel: d.DownstreamLabel, DownstreamKind: d.DownstreamKind, DownstreamID: d.DownstreamID,
		DownstreamInstance: d.DownstreamInstance, DownstreamRow: d.DownstreamRow, Carries: d.Carries, Key: d.Key, Value: d.Value,
		Source: d.Source, State: d.State, ProposedAt: d.CreatedAt, ObservedAt: d.ObservedAt, DecidedAt: d.DecidedAt,
		Evidence: []proposalEvidenceBody{},
	}
	var ev []storage.ProposalEvidence
	if json.Unmarshal(d.Evidence, &ev) == nil {
		for _, e := range ev {
			out.Evidence = append(out.Evidence, proposalEvidenceBody(e))
		}
	}
	return out
}

type listRelationshipProposalsInput struct {
	State     string `query:"state" required:"false" enum:"open,accepted,dismissed" doc:"Only proposals in this state; absent, every state (open first)" example:"open"`
	Type      string `query:"type" required:"false" doc:"Only proposals of this relationship type" example:"connection"`
	Component string `query:"component" required:"false" doc:"Only proposals with this component at either end, by name, uuid or dotted address; hidden then counts only these" example:"boi-17c-300-sw"`
}

type listRelationshipProposalsOutput struct {
	Body struct {
		Proposals []relationshipProposalBody `json:"proposals" doc:"The proposals whose both ends the caller can read: open first, then by upstream, its row and downstream"`
		Hidden    int                        `json:"hidden" doc:"How many more proposals there are whose other end is outside the caller's read: counted, never named"`
	}
}

type relationshipProposalIDInput struct {
	ID string `path:"id" doc:"The proposal's uuid" example:"01936b52-8c1e-7a4b-9f3d-2a6c8e0b4d17"`
}

type acceptRelationshipProposalOutput struct {
	Body struct {
		Proposal     relationshipProposalBody `json:"proposal" doc:"The proposal, now accepted"`
		Relationship relationshipBody         `json:"relationship" doc:"The relationship it made"`
		Ended        *relationshipBody        `json:"ended,omitempty" doc:"The relationship that ended because the component moved: its one connection or host on another row of the same upstream. Absent when none did"`
	}
}

type relationshipProposalOutput struct {
	Body relationshipProposalBody
}

// registerRelationshipProposalRoutes wires the proposal list and its two
// decisions.
func registerRelationshipProposalRoutes(api huma.API, a *authenticator, gw storage.Gateway) {
	huma.Register(api, a.gatedEither(huma.Operation{
		OperationID: "list-relationship-proposals",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/relationship-proposals",
		Summary:     "List proposed relationships",
		Description: "The relationships a source found evidence for, waiting for an operator or already decided, such as a component plugged into a switch's port, with the table entries that say so. A proposal is never applied on its own: :accept makes its relationship, :dismiss turns it down. A proposal is listed when the caller can read both its ends; one whose downstream it can read and whose upstream it cannot is counted in hidden, never named. A component outside the caller's read is a non-disclosing 404. Gated by component:read or system:read.",
	}, []string{"component", "read"}, []string{"system", "read"}), func(ctx context.Context, in *listRelationshipProposalsInput) (*listRelationshipProposalsOutput, error) {
		l, err := gw.ListRelationshipProposals(ctx, storage.RelationshipProposalFilter{State: in.State, Type: in.Type, Component: in.Component}, relationshipScopes(ctx, a))
		if err != nil {
			return nil, mapRelationshipProposalErr(err)
		}
		out := &listRelationshipProposalsOutput{}
		out.Body.Hidden = l.Hidden
		out.Body.Proposals = make([]relationshipProposalBody, 0, len(l.Proposals))
		for _, p := range l.Proposals {
			out.Body.Proposals = append(out.Body.Proposals, toRelationshipProposalBody(p))
		}
		return out, nil
	})

	huma.Register(api, a.gatedEither(huma.Operation{
		OperationID: "accept-relationship-proposal",
		Extensions:  mcpExposed(),
		Method:      http.MethodPost,
		Path:        "/relationship-proposals/{id}:accept",
		Summary:     "Accept a proposed relationship, making it",
		Description: "Makes the proposal's relationship as POST /relationships would, held to the same rules and refused for the same reasons, and marks the proposal accepted, with an audit row for each. A component found on another port of the switch it is connected to has moved, so its one connection there ends and is returned in ended; a host works the same way. When the component has two there, or its one is in a quorum group, nothing ends. A decided proposal is a 409. Gated by component:update or system:update, and it needs on the downstream and the upstream what making the relationship does. A proposal with an end outside the caller's read is a non-disclosing 404.",
	}, []string{"component", "update"}, []string{"system", "update"}), func(ctx context.Context, in *relationshipProposalIDInput) (*acceptRelationshipProposalOutput, error) {
		done, err := gw.AcceptRelationshipProposal(ctx, actorID(ctx), in.ID, relationshipScopes(ctx, a))
		if err != nil {
			return nil, mapRelationshipProposalErr(err)
		}
		out := &acceptRelationshipProposalOutput{}
		out.Body.Proposal = toRelationshipProposalBody(*done.Proposal)
		out.Body.Relationship = toRelationshipBody(*done.Relationship)
		if done.Ended != nil {
			ended := toRelationshipBody(*done.Ended)
			out.Body.Ended = &ended
		}
		return out, nil
	})

	huma.Register(api, a.gatedEither(huma.Operation{
		OperationID: "dismiss-relationship-proposal",
		Extensions:  mcpExposed(),
		Method:      http.MethodPost,
		Path:        "/relationship-proposals/{id}:dismiss",
		Summary:     "Dismiss a proposed relationship",
		Description: "Turns the proposal down: nothing is made, the proposal stays listed as dismissed, and that exact relationship is not proposed again. The same component found on another port is a new proposal. Audited. A decided proposal is a 409. Gated by component:update or system:update, and it needs on the downstream and the upstream what making the relationship does. A proposal with an end outside the caller's read is a non-disclosing 404.",
	}, []string{"component", "update"}, []string{"system", "update"}), func(ctx context.Context, in *relationshipProposalIDInput) (*relationshipProposalOutput, error) {
		p, err := gw.DismissRelationshipProposal(ctx, actorID(ctx), in.ID, relationshipScopes(ctx, a))
		if err != nil {
			return nil, mapRelationshipProposalErr(err)
		}
		return &relationshipProposalOutput{Body: toRelationshipProposalBody(*p)}, nil
	})
}

// mapRelationshipProposalErr translates the proposal sentinels, then the
// relationship ones an accept can meet.
func mapRelationshipProposalErr(err error) error {
	switch {
	case errors.Is(err, storage.ErrRelationshipProposalNotFound):
		return huma.Error404NotFound("relationship proposal not found")
	case errors.Is(err, storage.ErrRelationshipProposalDecided):
		return huma.Error409Conflict("this proposal is already accepted or dismissed")
	case errors.Is(err, storage.ErrRelationshipProposalState):
		return huma.Error422UnprocessableEntity("a proposal's state is open, accepted or dismissed")
	}
	return mapRelationshipErr(err)
}
