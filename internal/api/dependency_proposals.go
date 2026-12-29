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

// Dependency proposals (#2875, ADR-2875): a connection a discovery source found
// evidence for (a switch's LLDP neighbor and forwarding tables, for the port
// a component is plugged into), held for an operator to accept or dismiss.
// Nothing here makes a connection but an accept, which takes the rights making
// one does. A proposal is listed within the caller's component:read on both its
// ends, and dismissed at component:update on the dependent. #4167 moves these
// to Approvals.

type proposalEvidenceBody struct {
	Table string `json:"table" doc:"The table the entry was read from, in its MIB's name: lldpRemTable (the switch's LLDP neighbors) or dot1qTpFdbTable (the MAC addresses it learned)"`
	Row   string `json:"row" doc:"The entry's row, its index in the table (0.3.1, the LLDP neighbor on local port 3; 1.2.0.0.0.0.1, the address 02:00:00:00:00:01 in filtering database 1)"`
	Field string `json:"field" doc:"The field that matched the component: lldpRemSysName (its name or hostname), lldpRemChassisId or dot1qTpFdbAddress (its MAC address)"`
	Value string `json:"value" doc:"The field's value as the table carries it"`
	Port  string `json:"port,omitempty" doc:"The port this entry puts the component on. An entry whose port differs from the proposal's disagrees with it: LLDP, the neighbor's own word, names the proposed port"`
}

type dependencyProposalBody struct {
	ID           string                 `json:"id" doc:"The proposal's uuid, the address its :accept and :dismiss take"`
	Component    string                 `json:"component" doc:"Name of the component that would be connected to the upstream"`
	ComponentID  string                 `json:"component_id" doc:"Its uuid"`
	Upstream     string                 `json:"upstream" doc:"Name of the component it would be connected to (the switch)"`
	UpstreamID   string                 `json:"upstream_id" doc:"The upstream component's uuid"`
	Kind         string                 `json:"kind" enum:"power-cord,network-link,host" doc:"The kind of connection proposed: network-link, for a switch port"`
	UpstreamPort string                 `json:"upstream_port,omitempty" doc:"The upstream's port it would come from (ge3)"`
	Source       string                 `json:"source" doc:"What proposed it: switch-tables, the upstream's LLDP neighbor and forwarding tables"`
	State        string                 `json:"state" enum:"open,accepted,dismissed" doc:"open (pending: an operator has not decided it; its source withdraws it once it no longer finds it), accepted (the connection was made) or dismissed (turned down: the same connection is not proposed again)"`
	Evidence     []proposalEvidenceBody `json:"evidence" doc:"The table entries behind the proposal, each with the port it puts the component on"`
	ProposedAt   time.Time              `json:"proposed_at" doc:"When the source first proposed it"`
	ObservedAt   time.Time              `json:"observed_at" doc:"When the source last found it in the tables"`
	DecidedAt    *time.Time             `json:"decided_at,omitempty" doc:"When an operator accepted or dismissed it; absent while open"`
}

func toDependencyProposalBody(d storage.DependencyProposal) dependencyProposalBody {
	out := dependencyProposalBody{
		ID: d.ID, Component: d.ComponentName, ComponentID: d.ComponentID, Upstream: d.UpstreamName, UpstreamID: d.UpstreamID,
		Kind: d.Kind, UpstreamPort: d.Port, Source: d.Source, State: d.State,
		ProposedAt: d.ProposedAt, ObservedAt: d.ObservedAt, DecidedAt: d.DecidedAt,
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

type listDependencyProposalsInput struct {
	State     string `query:"state" required:"false" enum:"open,accepted,dismissed" doc:"Only proposals in this state; absent, every state (open first)" example:"open"`
	Component string `query:"component" required:"false" doc:"Only proposals with this component at either end (the dependent or the upstream), by name, uuid or dotted address" example:"boi-17c-300-sw"`
}

type listDependencyProposalsOutput struct {
	Body struct {
		Proposals []dependencyProposalBody `json:"proposals" doc:"The proposals whose both ends the caller may read: open first, then by upstream, port and dependent"`
	}
}

type dependencyProposalInput struct {
	ID string `path:"id" doc:"The proposal's uuid" example:"01936b52-8c1e-7a4b-9f3d-2a6c8e0b4d17"`
}

type acceptDependencyProposalOutput struct {
	Body struct {
		Proposal     dependencyProposalBody `json:"proposal" doc:"The proposal, now accepted"`
		Relationship *relationshipBody      `json:"relationship,omitempty" doc:"The connection as it now stands: made, or in place of the one the two components had for the same thing. Absent for a host link, which is not a relationship yet"`
	}
}

type dependencyProposalOutput struct {
	Body dependencyProposalBody
}

// registerDependencyProposalRoutes wires the proposal list and its two
// decisions.
func registerDependencyProposalRoutes(api huma.API, a *authenticator, gw storage.Gateway) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-dependency-proposals",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/dependency-proposals",
		Summary:     "List the connections discovery proposes",
		Description: "The connections a discovery source found evidence for, pending or already decided: today, a component plugged into a network switch's port, proposed as a network link from the switch at that port from the switch's LLDP neighbor table and forwarding table, with the table entries that say so. A proposal is never applied on its own: :accept makes its connection, :dismiss turns it down. Gated by component:read; a proposal is listed only when the caller reads both its ends.",
	}, "component", "read"), func(ctx context.Context, in *listDependencyProposalsInput) (*listDependencyProposalsOutput, error) {
		ps, err := gw.ListDependencyProposals(ctx, storage.DependencyProposalFilter{State: in.State, Component: in.Component},
			a.scopeFor(ctx, "component", "read"))
		if err != nil {
			return nil, mapDependencyProposalErr(err)
		}
		out := &listDependencyProposalsOutput{}
		out.Body.Proposals = make([]dependencyProposalBody, 0, len(ps))
		for _, p := range ps {
			out.Body.Proposals = append(out.Body.Proposals, toDependencyProposalBody(p))
		}
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "accept-dependency-proposal",
		Extensions:  mcpExposed(),
		Method:      http.MethodPost,
		Path:        "/dependency-proposals/{id}:accept",
		Summary:     "Accept a proposed connection, and make it",
		Description: "Makes the proposal's connection as POST /relationships would (a loop is refused), or, when the two components already have one for the same thing, ends that one and makes this in its place; the proposal is marked accepted. All of it is audited. A decided proposal is a 409. Accepting takes what making the connection takes: component:update and command:issue on both components. A right the caller lacks is a 403 that names each one and what it is missing on. Gated by component:update; a proposal with either end outside the caller's component:read is a non-disclosing 404.",
	}, "component", "update"), func(ctx context.Context, in *dependencyProposalInput) (*acceptDependencyProposalOutput, error) {
		p, made, err := gw.AcceptDependencyProposal(ctx, actorID(ctx), in.ID, relationshipScopes(ctx, a))
		if err != nil {
			return nil, mapDependencyProposalErr(err)
		}
		out := &acceptDependencyProposalOutput{}
		out.Body.Proposal = toDependencyProposalBody(*p)
		if made != nil {
			b := toRelationshipBody(*made)
			out.Body.Relationship = &b
		}
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "dismiss-dependency-proposal",
		Extensions:  mcpExposed(),
		Method:      http.MethodPost,
		Path:        "/dependency-proposals/{id}:dismiss",
		Summary:     "Dismiss a proposed connection",
		Description: "Turns the proposal down: no connection is made, the proposal stays listed as dismissed, and its source does not propose the same connection again (the component found on another port is a new proposal). Audited. A decided proposal is a 409. Gated by component:update on the dependent (read but not writable, a 403); a proposal with either end outside the caller's component:read is a non-disclosing 404.",
	}, "component", "update"), func(ctx context.Context, in *dependencyProposalInput) (*dependencyProposalOutput, error) {
		p, err := gw.DismissDependencyProposal(ctx, actorID(ctx), in.ID, a.scopeFor(ctx, "component", "read"), a.scopeFor(ctx, "component", "update"))
		if err != nil {
			return nil, mapDependencyProposalErr(err)
		}
		return &dependencyProposalOutput{Body: toDependencyProposalBody(*p)}, nil
	})
}

// mapDependencyProposalErr translates the proposal sentinels, then what making
// a connection or a host link can meet (a missing right, a loop, a refused
// shape).
func mapDependencyProposalErr(err error) error {
	switch {
	case errors.Is(err, storage.ErrProposalNotFound):
		return huma.Error404NotFound("dependency proposal not found")
	case errors.Is(err, storage.ErrProposalDecided):
		return huma.Error409Conflict("this proposal is already accepted or dismissed")
	}
	if mapped := mapRelationshipErr(err); mapped != err {
		return mapped
	}
	return mapComponentDependencyErr(err)
}
