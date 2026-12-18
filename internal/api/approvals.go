package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The approvals inbox (#3754, Epic #3624): every change that waits for a
// person, as one list, decided one by one or many at a time. A proposed
// relationship is the first kind. The routes and these bodies do not name a
// kind: an item says what it is, what approving it would do (summary), what it
// is about (subjects) and what the caller needs to decide it (requires), so a
// later kind adds a table and a registry entry in the Gateway and nothing here
// but its own details.

type proposalEvidenceBody struct {
	Table string `json:"table" doc:"The table the entry was read from, in its MIB's name: lldpRemTable (the switch's LLDP neighbors) or dot1qTpFdbTable (the MAC addresses it learned)"`
	Row   string `json:"row" doc:"The entry's row, its index in the table (0.3.1, the LLDP neighbor on local port 3; 1.2.0.0.0.0.1, the address 02:00:00:00:00:01 in filtering database 1)"`
	Field string `json:"field" doc:"The field that matched the component: lldpRemSysName (its name or hostname), lldpRemChassisId or dot1qTpFdbAddress (its MAC address)"`
	Value string `json:"value" doc:"The field's value as the table carries it"`
	Port  string `json:"port,omitempty" doc:"The port this entry puts the component on. An entry whose port differs from the proposal's disagrees with it: LLDP, the neighbor's own word, names the proposed port"`
}

type approvalSubjectBody struct {
	Role  string `json:"role" doc:"What the item calls this end, such as upstream or downstream for a proposed relationship"`
	Kind  string `json:"kind" enum:"component,system" doc:"What kind of thing it is"`
	ID    string `json:"id" doc:"Its uuid, the address to navigate by"`
	Name  string `json:"name" doc:"Its name"`
	Label string `json:"label,omitempty" doc:"What an operator reads for it; absent when it has no label, and the name stands in"`
}

type approvalRequirementBody struct {
	Permission string              `json:"permission" doc:"A permission the item asks of whoever decides it, such as component:update" example:"component:update"`
	Subject    approvalSubjectBody `json:"subject" doc:"The component or system the permission is needed on"`
	Held       bool                `json:"held" doc:"Whether the caller holds it there"`
}

type approvalLocationBody struct {
	ID    string `json:"id" doc:"The location's uuid"`
	Name  string `json:"name" doc:"The location's name"`
	Label string `json:"label,omitempty" doc:"What an operator reads for it; absent when it has no label"`
}

// relationshipProposalDetailsBody is a proposed relationship as an item's own
// details: the relationship it would make, in that relationship's shape. The
// evidence, state and times are the item's.
type relationshipProposalDetailsBody struct {
	Type               string    `json:"type" doc:"The type of the relationship proposed, such as connection (GET /relationship-types lists them)"`
	Upstream           string    `json:"upstream" doc:"Name of the component the relationship would start from, such as the switch"`
	UpstreamLabel      string    `json:"upstream_label,omitempty" doc:"What an operator reads for the upstream; absent when it has no label, and the name stands in"`
	UpstreamID         string    `json:"upstream_id" doc:"The upstream's uuid, the address to navigate by"`
	UpstreamInstance   string    `json:"upstream_instance,omitempty" doc:"The row of the upstream it would be on, such as the switch's port; absent when it names none"`
	UpstreamRow        string    `json:"upstream_row,omitempty" doc:"What the upstream's driver calls that row, such as port; absent when no driver of the upstream reads it"`
	Downstream         string    `json:"downstream" doc:"Name of the component or system the relationship would point to"`
	DownstreamLabel    string    `json:"downstream_label,omitempty" doc:"What an operator reads for the downstream; absent when it has no label, and the name stands in"`
	DownstreamKind     string    `json:"downstream_kind" enum:"component,system" doc:"What kind of thing the downstream is"`
	DownstreamID       string    `json:"downstream_id" doc:"The downstream's uuid, the address to navigate by"`
	DownstreamInstance string    `json:"downstream_instance,omitempty" doc:"The row of the downstream it would be on, such as a power supply; absent when it names none"`
	DownstreamRow      string    `json:"downstream_row,omitempty" doc:"What the downstream's driver calls that row, such as supply; absent when no driver of the downstream reads it"`
	Carries            string    `json:"carries,omitempty" enum:"media,audio,control" doc:"What a proposed signal carries; absent for every other type"`
	Key                string    `json:"key,omitempty" doc:"The record's key, when the relationship would be on a record; absent otherwise"`
	Value              string    `json:"value,omitempty" doc:"The record's value, when the relationship would be on a record; absent otherwise"`
	Source             string    `json:"source" doc:"What proposed it, such as switch-tables: the upstream's LLDP neighbor and forwarding tables"`
	ObservedAt         time.Time `json:"observed_at" doc:"When the source last found it"`
}

// approvalDetailsBody is a kind's own part of an item. One field for each kind
// the inbox holds, set only on an item of that kind.
type approvalDetailsBody struct {
	Relationship *relationshipProposalDetailsBody `json:"relationship,omitempty" doc:"The relationship a proposed-relationship item would make; absent on every other kind"`
}

type approvalBody struct {
	ID         string                    `json:"id" doc:"The item's uuid, the address :approve and :reject take"`
	Kind       string                    `json:"kind" doc:"What kind of item it is, such as relationship_proposal" example:"relationship_proposal"`
	State      string                    `json:"state" enum:"waiting,approved,rejected" doc:"waiting (for a person), approved (what it proposed was made) or rejected (turned down: it is not proposed again)"`
	Summary    string                    `json:"summary" doc:"What approving it would do, in one plain sentence" example:"Switch 1 connects Camera 1 on port ge2"`
	Subjects   []approvalSubjectBody     `json:"subjects" doc:"The components and systems it is about"`
	Location   *approvalLocationBody     `json:"location,omitempty" doc:"Where it is: the location of what it is about. Absent when that has none, or the caller cannot read it"`
	Permission string                    `json:"permission" doc:"The permission on what the item is about that approves it" example:"component:update"`
	Requires   []approvalRequirementBody `json:"requires" doc:"Every permission it asks of whoever decides it, each on its own component or system, and whether the caller holds it"`
	CanApprove bool                      `json:"can_approve" doc:"Whether this caller may approve or reject it now: it is waiting and the caller holds every permission it asks for"`
	Evidence   []proposalEvidenceBody    `json:"evidence" doc:"What the item rests on: for a proposed relationship, the table entries behind it"`
	ProposedAt time.Time                 `json:"proposed_at" doc:"When it was first proposed"`
	DecidedAt  *time.Time                `json:"decided_at,omitempty" doc:"When a person approved or rejected it; absent while waiting"`
	Details    approvalDetailsBody       `json:"details" doc:"The kind's own part of the item"`
}

func toApprovalBody(it storage.ApprovalItem) approvalBody {
	subject := func(s storage.ApprovalSubject) approvalSubjectBody {
		return approvalSubjectBody{Role: s.Role, Kind: s.Kind, ID: s.ID, Name: s.Name, Label: s.Label}
	}
	out := approvalBody{
		ID: it.ID, Kind: it.Kind, State: it.State, Summary: it.Summary, Permission: it.Permission, CanApprove: it.CanApprove,
		ProposedAt: it.ProposedAt, DecidedAt: it.DecidedAt,
		Subjects: []approvalSubjectBody{}, Requires: []approvalRequirementBody{}, Evidence: []proposalEvidenceBody{},
	}
	for _, s := range it.Subjects {
		out.Subjects = append(out.Subjects, subject(s))
	}
	for _, r := range it.Requires {
		out.Requires = append(out.Requires, approvalRequirementBody{Permission: r.Permission, Subject: subject(r.Subject), Held: r.Held})
	}
	if it.Location != nil {
		out.Location = &approvalLocationBody{ID: it.Location.ID, Name: it.Location.Name, Label: it.Location.Label}
	}
	var ev []storage.ProposalEvidence
	if json.Unmarshal(it.Evidence, &ev) == nil {
		for _, e := range ev {
			out.Evidence = append(out.Evidence, proposalEvidenceBody(e))
		}
	}
	if d := it.Relationship; d != nil {
		out.Details.Relationship = &relationshipProposalDetailsBody{
			Type: d.Type, Upstream: d.UpstreamName, UpstreamLabel: d.UpstreamLabel, UpstreamID: d.UpstreamID, UpstreamInstance: d.UpstreamInstance, UpstreamRow: d.UpstreamRow,
			Downstream: d.DownstreamName, DownstreamLabel: d.DownstreamLabel, DownstreamKind: d.DownstreamKind, DownstreamID: d.DownstreamID,
			DownstreamInstance: d.DownstreamInstance, DownstreamRow: d.DownstreamRow, Carries: d.Carries, Key: d.Key, Value: d.Value,
			Source: d.Source, ObservedAt: d.ObservedAt,
		}
	}
	return out
}

type listApprovalsInput struct {
	State     string `query:"state" required:"false" enum:"waiting,approved,rejected" doc:"Only items in this state; absent, every state (waiting first)" example:"waiting"`
	Kind      string `query:"kind" required:"false" doc:"Only items of this kind" example:"relationship_proposal"`
	Location  string `query:"location" required:"false" doc:"Only items in this location or anywhere below it, by name, uuid or dotted address" example:"boise"`
	Component string `query:"component" required:"false" doc:"Only items about this component, as either end of them, by name, uuid or dotted address; hidden then counts only these" example:"boi-17c-300-sw"`
	Limit     int    `query:"limit" required:"false" minimum:"1" maximum:"200" default:"50" doc:"How many items to return"`
	Offset    int    `query:"offset" required:"false" minimum:"0" default:"0" doc:"How many items to skip, in the order the list gives them"`
}

type listApprovalsOutput struct {
	Body struct {
		Items      []approvalBody `json:"items" doc:"The items the caller can read: waiting first, then oldest proposed first"`
		Hidden     int            `json:"hidden" doc:"How many more items match whose other end is outside the caller's read: counted, never named"`
		Waiting    int            `json:"waiting" doc:"How many items wait in all, whatever the filter, among those the caller can read"`
		Approvable int            `json:"approvable" doc:"How many of the waiting items the caller may approve or reject now, whatever the filter: it reads every end of the item and holds the update each end asks for. A reader who can decide nothing sees 0. The console's menu badge shows this"`
		More       bool           `json:"more" doc:"Whether a later page has items"`
	}
}

type decideApprovalsInput struct {
	Body struct {
		IDs []string `json:"ids" minItems:"1" maxItems:"100" doc:"The items to decide, each by its uuid (1 to 100). Each is decided on its own: one that is refused does not stop the rest" example:"[\"01936b52-8c1e-7a4b-9f3d-2a6c8e0b4d17\"]"`
	}
}

type approvalResultBody struct {
	ID           string            `json:"id" doc:"The id as given"`
	Kind         string            `json:"kind,omitempty" doc:"The item's kind; absent when the item was not found"`
	Result       string            `json:"result" enum:"approved,rejected,refused" doc:"What happened to it. refused: nothing changed, and reason says why"`
	Reason       string            `json:"reason,omitempty" doc:"Why it was refused, in plain words; absent otherwise. An item outside the caller's read reads exactly as one that does not exist"`
	Relationship *relationshipBody `json:"relationship,omitempty" doc:"The relationship an approved proposal made"`
	Ended        *relationshipBody `json:"ended,omitempty" doc:"The relationship that ended because the component moved: its one connection or host on another row of the same upstream. Absent when none did"`
}

type decideApprovalsOutput struct {
	Body struct {
		Results  []approvalResultBody `json:"results" doc:"One result for every id given, in the order given"`
		Decided  int                  `json:"decided" doc:"How many were approved or rejected"`
		Refused  int                  `json:"refused" doc:"How many were refused"`
		Approved int                  `json:"approved" doc:"How many were approved"`
		Rejected int                  `json:"rejected" doc:"How many were rejected"`
	}
}

// approvalScopes is the caller's sets for the inbox.
func approvalScopes(ctx context.Context, a *authenticator) storage.ApprovalScopes {
	return storage.ApprovalScopes{RelationshipScopes: relationshipScopes(ctx, a), LocationRead: a.scopeFor(ctx, "location", "read")}
}

// registerApprovalRoutes wires the inbox list and its two decisions.
func registerApprovalRoutes(api huma.API, a *authenticator, gw storage.Gateway) {
	huma.Register(api, a.gatedEither(huma.Operation{
		OperationID: "list-approvals",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/approvals",
		Summary:     "List what waits for approval",
		Description: "Every change that waits for a person to decide, of every kind: today a relationship that discovery found evidence for, such as a component plugged into a switch's port, with the table entries that say so. Nothing is applied on its own: :approve makes what an item proposes, :reject turns it down. Each item says what approving it would do (summary), what it is about (subjects), the permission that approves it, and whether this caller may (can_approve). Filter by state, kind, component and location (a location and everything below it); page with limit and offset. An item is listed when the caller can read everything it is about; one whose subject the caller can read and whose other end it cannot is counted in hidden, never named. A component or location outside the caller's read is a non-disclosing 404. Gated by component:read or system:read.",
	}, []string{"component", "read"}, []string{"system", "read"}), func(ctx context.Context, in *listApprovalsInput) (*listApprovalsOutput, error) {
		l, err := gw.ListApprovals(ctx, storage.ApprovalFilter{State: in.State, Kind: in.Kind, Component: in.Component, Location: in.Location, Limit: in.Limit, Offset: in.Offset}, approvalScopes(ctx, a))
		if err != nil {
			return nil, mapApprovalErr(err)
		}
		out := &listApprovalsOutput{}
		out.Body.Hidden, out.Body.Waiting, out.Body.Approvable, out.Body.More = l.Hidden, l.Waiting, l.Approvable, l.More
		out.Body.Items = make([]approvalBody, 0, len(l.Items))
		for _, it := range l.Items {
			out.Body.Items = append(out.Body.Items, toApprovalBody(it))
		}
		return out, nil
	})

	decide := func(verb string) func(ctx context.Context, in *decideApprovalsInput) (*decideApprovalsOutput, error) {
		return func(ctx context.Context, in *decideApprovalsInput) (*decideApprovalsOutput, error) {
			out := &decideApprovalsOutput{}
			out.Body.Results = []approvalResultBody{}
			for _, r := range gw.DecideApprovals(ctx, actorID(ctx), verb, in.Body.IDs, approvalScopes(ctx, a)) {
				res := approvalResultBody{ID: r.ID, Kind: r.Kind}
				switch {
				case r.Err != nil:
					res.Result, res.Reason = "refused", approvalReason(r.Err)
					out.Body.Refused++
				case verb == storage.ApprovalReject:
					res.Result = "rejected"
					out.Body.Rejected++
				default:
					res.Result = "approved"
					out.Body.Approved++
					if r.Done.Relationship != nil {
						b := toRelationshipBody(*r.Done.Relationship)
						res.Relationship = &b
					}
					if r.Done.Ended != nil {
						b := toRelationshipBody(*r.Done.Ended)
						res.Ended = &b
					}
				}
				out.Body.Results = append(out.Body.Results, res)
			}
			out.Body.Decided = out.Body.Approved + out.Body.Rejected
			return out, nil
		}
	}

	huma.Register(api, a.gatedEither(huma.Operation{
		OperationID: "approve-approvals",
		Extensions:  mcpExposed(),
		Method:      http.MethodPost,
		Path:        "/approvals:approve",
		Summary:     "Approve items, making what they propose",
		Description: "Approves each item in ids (1 to 100), making what it proposes as a person's own create would, held to the same rules and refused for the same reasons, with an audit row for each. For a proposed relationship that is the relationship; a component found on another port of the switch it is connected to has moved, so its one connection there ends and is returned in ended. Each item is decided in its own transaction, so one that is refused does not stop the rest: the answer lists every id as approved or refused, with a plain reason for each refusal. An item the caller may read but lacks the approving permission for is refused with what it needs and where, and one outside the caller's read reads exactly as one that does not exist. A decided item is refused. Gated by component:update or system:update; each item then asks what making its relationship would ask.",
	}, []string{"component", "update"}, []string{"system", "update"}), decide(storage.ApprovalApprove))

	huma.Register(api, a.gatedEither(huma.Operation{
		OperationID: "reject-approvals",
		Extensions:  mcpExposed(),
		Method:      http.MethodPost,
		Path:        "/approvals:reject",
		Summary:     "Reject items",
		Description: "Rejects each item in ids (1 to 100): nothing is made, each stays listed as rejected, and that exact relationship is not proposed again. The same component found on another port is a new proposal. Audited. Each item is decided in its own transaction, so one that is refused does not stop the rest; the answer lists every id as rejected or refused, with a plain reason for each refusal. The same holds as for :approve: deciding an item takes what approving it takes, and an item outside the caller's read reads as not found. Gated by component:update or system:update.",
	}, []string{"component", "update"}, []string{"system", "update"}), decide(storage.ApprovalReject))
}

// approvalReason is a plain reason a decision on one id was refused. An item
// outside the caller's read and one that does not exist read the same.
func approvalReason(err error) string {
	var refusal *storage.ApprovalRefusal
	var decided *storage.ApprovalDecidedError
	switch {
	case errors.Is(err, storage.ErrApprovalNotFound):
		return "Not found"
	case errors.As(err, &refusal):
		return refusal.Reason
	case errors.As(err, &decided):
		return "Already " + decided.State
	}
	var he huma.StatusError
	if errors.As(mapRelationshipErr(err), &he) {
		return he.Error()
	}
	slog.Warn("an approval could not be decided", "facility", "approvals", "error", err.Error())
	return "It could not be decided, try again"
}

// mapApprovalErr translates the inbox's list errors.
func mapApprovalErr(err error) error {
	switch {
	case errors.Is(err, storage.ErrApprovalState):
		return huma.Error422UnprocessableEntity("an approval's state is waiting, approved or rejected")
	case errors.Is(err, storage.ErrLocationNotFound):
		return huma.Error404NotFound("location not found")
	case errors.Is(err, storage.ErrApprovalKind):
		return huma.Error422UnprocessableEntity("unknown approval kind")
	}
	return mapRelationshipErr(err)
}
