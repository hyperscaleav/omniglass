package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The approvals inbox (#3761, ADR-3624): every change that waits for an
// approver, from every source, in one list. Each item says its kind, what it is
// about, what deciding it takes, what the caller is missing, and whether they may.
// Its kinds are first_match, ambiguous_match, link_move and re_point, from the
// driver's match, and proposed_connection, from a switch's own tables (#4167).
// Approving one makes a link, so deciding one, either way, takes edit and command
// rights on both ends (#3889). Someone who may edit one side sees the item and
// what they are missing. The routes are gated by component:update, which every
// link takes on its upstream.

type listApprovalsInput struct {
	Kind      string `query:"kind" required:"false" doc:"Only items of this kind, as an item's kind names it. A kind no item can have is refused with the kinds there are" example:"ambiguous_match"`
	Upstream  string `query:"upstream" required:"false" doc:"Only items on this component, by name, uuid or dotted address: the first matches, moves and the rest that are pending on one service's records, or the connections proposed on one switch's ports" example:"ucc-platform"`
	Component string `query:"component" required:"false" doc:"Only items with this component at either end, by name, uuid or dotted address: those on its own records or ports, and those that would link another service's record, or connect a switch's port, to it" example:"boi-17c-300-codec"`
	System    string `query:"system" required:"false" doc:"Only items that would link a record to this system, by name, uuid or dotted address" example:"boi-17c-300"`
	Location  string `query:"location" required:"false" doc:"Only items whose choices or current link sit at this location or below it, by name, uuid or dotted address" example:"hq"`
}

type approvalSubjectBody struct {
	Kind  string `json:"kind" doc:"What kind of thing it is about: record, a record a service reports, or port, a port of the upstream"`
	Name  string `json:"name" doc:"Its name: for a record, the service's own ID for the thing; for a port, the port's name (ge3)"`
	Label string `json:"label,omitempty" doc:"What the service says it is, its make and model; absent when it says neither"`
	Key   string `json:"key,omitempty" doc:"For a record, its key: the property type naming what kind of ID its name is (e.g. ucc-device-id)"`
}

type approvalPlaceBody struct {
	ID    string `json:"id" doc:"The location's uuid, the address to navigate by"`
	Name  string `json:"name" doc:"Its name"`
	Label string `json:"label,omitempty" doc:"What an operator reads for it; absent when it has no label"`
}

type approvalBody struct {
	ID            string               `json:"id" doc:"The item's address for a decision. It says what was read, so deciding an item that changed since is refused"`
	Kind          string               `json:"kind" doc:"What is pending: first_match is a record with no link that the driver's match found one thing for, which links only on approval; ambiguous_match is a record the driver's match found two or more candidates for, which a person chooses between; link_move is a linked record the match now finds another thing for, which moves only on approval (a link made by a person is pinned, so this is how the match proposes a change to it); re_point is a record with no link that matches what another record of the same service is linked to, as when the service gives a thing a new ID; proposed_connection is a component a switch's own tables put on one of its ports, which is connected only on approval"`
	Subject       approvalSubjectBody  `json:"subject" doc:"What the item is about"`
	Upstream      *matchedThingBody    `json:"upstream,omitempty" doc:"The component the subject is on: for a record, the service that reports it; for a port, the switch"`
	MatchedOn     *matchedOnBody       `json:"matched_on,omitempty" doc:"The field the match compared, and the value both sides have. Absent for a proposed_connection, whose evidence says what the switch saw"`
	Connection    *proposedConnBody    `json:"connection,omitempty" doc:"For a proposed_connection, what approving it makes and ends, and the evidence for it. Absent for any other kind"`
	Current       *matchedThingBody    `json:"current,omitempty" doc:"What the subject is linked to now; absent when nothing is, or when the caller cannot read it"`
	CurrentBy     string               `json:"current_by,omitempty" enum:"hand,proposal,match,derived,seed" doc:"How the current link was made: hand by a person or a token, proposal by a person approving an item here, match by the driver's match, seed by the lab seed"`
	CurrentHidden bool                 `json:"current_hidden" doc:"Whether the subject is linked to something the caller cannot read, so is not named"`
	Replaces      string               `json:"replaces,omitempty" doc:"For a re_point, the record whose link moves to this one; absent when the caller cannot read what it is linked to"`
	Choices       []approvalChoiceBody `json:"choices" doc:"What approving links the subject to: the one for a first_match, a link_move or a re_point, the candidates to choose from for an ambiguous_match, the component found on the port for a proposed_connection, each named by its uuid in an approval. Only those the caller can read are named, and each of those may be chosen. A system the service would also fill a slot of says which"`
	Found         int                  `json:"found" doc:"How many choices there are, those the caller cannot read too. With more, the match stopped counting here"`
	More          bool                 `json:"more" doc:"Whether the match found more things than it names: the choices are the first it found, and found counts one past them"`
	Permissions   []linkRightBody      `json:"permissions" doc:"What approving or rejecting it takes on each end of the link it proposes: component:update and command:issue on both the upstream and the downstream, or, when it links to a system, component:update on the upstream and system:update on the system. A proposed_connection that moves a component takes them on both ends of the connection it ends too"`
	Missing       []missingRightBody   `json:"missing" doc:"Those of them the caller does not have, each with the component or system it is missing on, among those the caller can read. With several choices it says what is missing for each of them. Empty when nothing is missing"`
	CanApprove    bool                 `json:"can_approve" doc:"Whether the caller has every permission for at least one choice it can read, and so may approve or reject it. An item it may not decide is refused"`
	Locations     []approvalPlaceBody  `json:"locations" doc:"Where its choices and current link are, among those the caller can read: what the location filter looks at"`
	ProposedAt    time.Time            `json:"proposed_at" doc:"Since when the driver's match, or the switch, has found this: it moves only when what it found changes"`
}

// proposedConnBody is what a proposed connection says beside its two ends.
type proposedConnBody struct {
	Kind         string                 `json:"kind" enum:"hdmi-cable,network-link,power-cord,rs232-control,speaker-wire" doc:"The kind of connection approving it makes: network-link, for a switch's port"`
	UpstreamPort string                 `json:"upstream_port,omitempty" doc:"The upstream's port it comes from (ge3)"`
	Evidence     []proposalEvidenceBody `json:"evidence" doc:"The entries in the switch's tables that say so, each with the port it puts the component on"`
	Ends         []endedConnectionBody  `json:"ends" doc:"The live connections between the same two components that approving it ends, in the same transaction: what makes it a move. Empty when nothing is in its way"`
	AlsoProposed []matchedThingBody     `json:"also_proposed" doc:"The other components pending on the same port when the switch sees one device there, among those the caller can read. At most one of them is right. Empty for the rest"`
}

type endedConnectionBody struct {
	RelationshipID string `json:"relationship_id" doc:"The connection's uuid, as a relationship"`
	Kind           string `json:"kind" enum:"hdmi-cable,network-link,power-cord,rs232-control,speaker-wire" doc:"What kind of connection it is"`
	UpstreamPort   string `json:"upstream_port,omitempty" doc:"The upstream's port it comes from; absent when none is named"`
}

type proposalEvidenceBody struct {
	Table string `json:"table" doc:"The table the entry was read from, in its MIB's name: lldpRemTable (the switch's LLDP neighbors) or dot1qTpFdbTable (the MAC addresses it learned)"`
	Row   string `json:"row" doc:"The entry's row, its index in the table (0.3.1, the LLDP neighbor on local port 3; 1.2.0.0.0.0.1, the address 02:00:00:00:00:01 in filtering database 1)"`
	Field string `json:"field" doc:"The field that matched the component: lldpRemSysName (its name or hostname), lldpRemChassisId or dot1qTpFdbAddress (its MAC address)"`
	Value string `json:"value" doc:"The field's value as the table carries it"`
	Port  string `json:"port,omitempty" doc:"The port this entry puts the component on. An entry whose port differs from the item's disagrees with it: LLDP, the neighbor's own word, names the item's port"`
}

// approvalChoiceBody is one thing an item can link to, and the slot approving it
// fills (#3756).
type approvalChoiceBody struct {
	Kind  string            `json:"kind" enum:"component,system" doc:"What kind of thing it is"`
	ID    string            `json:"id" doc:"Its uuid, the address to navigate by"`
	Name  string            `json:"name" doc:"Its name"`
	Label string            `json:"label,omitempty" doc:"What an operator reads for it; absent when it has no label, and the name stands in"`
	Slot  *approvalSlotBody `json:"slot,omitempty" doc:"The slot of this system approving the item fills with the service: the one open slot that accepts its component type, or a type above it, or pins its product. Absent when none does or several do, and then approving only links"`
}

type approvalSlotBody struct {
	Name  string `json:"name" doc:"The slot's name"`
	Label string `json:"label" doc:"What an operator reads for it; its name when it has no label"`
}

type linkRightBody struct {
	End        string `json:"end" enum:"upstream,downstream" doc:"The end it is needed on: upstream, the service that reports the record or the switch, or downstream, what it links to"`
	Permission string `json:"permission" enum:"component:update,command:issue,system:update" doc:"The permission"`
}

type missingRightBody struct {
	End        string           `json:"end" enum:"upstream,downstream" doc:"The end it is missing on"`
	Permission string           `json:"permission" enum:"component:update,command:issue,system:update" doc:"The permission"`
	On         matchedThingBody `json:"on" doc:"The component or system it is missing on"`
}

type matchedOnBody struct {
	Field      string             `json:"field" doc:"The field, as an operator reads it, such as Serial number"`
	Value      string             `json:"value" doc:"Its value, such as SN4"`
	Components []matchedThingBody `json:"components" doc:"For a system found through a component in it, the components that have the value, those the caller can read. Empty for the rest"`
}

type listApprovalsOutput struct {
	Body struct {
		Approvals []approvalBody `json:"approvals" doc:"Every item pending for the caller, newest first, at most 1000"`
	}
}

type approvalDecisionBody struct {
	ID     string `json:"id" minLength:"1" doc:"The item's id, as the list gave it"`
	Choice string `json:"choice,omitempty" doc:"The uuid of the choice to link it to, as the list gives it, never its name. Needed for an item with several choices; one with one choice links to it. Anything else, a name or the uuid of something that is not one of the choices the caller can see, is refused"`
}

type approveApprovalsInput struct {
	Body struct {
		Items []approvalDecisionBody `json:"items" minItems:"1" maxItems:"500" doc:"The items to approve, at most 500"`
	}
}

type rejectApprovalsInput struct {
	Body struct {
		IDs []string `json:"ids" minItems:"1" maxItems:"500" doc:"The ids of the items to reject, at most 500"`
	}
}

type approvalResultBody struct {
	ID             string `json:"id" doc:"The item's id"`
	Outcome        string `json:"outcome" enum:"approved,rejected,refused" doc:"What became of it: approved, rejected, or refused with a reason, leaving it as it was"`
	Status         int    `json:"status,omitempty" doc:"For a refused item, the HTTP status the refusal would have on its own: 403 a permission the caller lacks (the reason names it), 404 an item that is gone or outside the caller's read, 409 one that changed since it was read, 422 a choice it needs"`
	Reason         string `json:"reason,omitempty" doc:"For a refused item, why"`
	RelationshipID string `json:"relationship_id,omitempty" doc:"For an approved item, the relationship it made"`
}

type approvalResultsOutput struct {
	Body struct {
		Results []approvalResultBody `json:"results" doc:"One result for each item, in the order asked"`
	}
}

func approvalScopes(ctx context.Context, a *authenticator) storage.ApprovalScopes {
	return storage.ApprovalScopes{RelationshipScopes: relationshipScopes(ctx, a), LocationRead: a.scopeFor(ctx, "location", "read")}
}

func registerApprovalRoutes(api huma.API, a *authenticator, gw storage.Gateway) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-approvals",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/approvals",
		Summary:     "List what is pending approval",
		Description: "The approvals inbox: every change that is pending until someone approves or rejects it, newest first, each with its kind, its subject, what it matched on, what approving it links to, and the permissions that takes. Most items come from the driver's match: a record with no link that fits one thing (first_match; a match never links by itself), a record with two or more candidates (ambiguous_match), a linked record the match now finds another thing for (link_move; nothing moves a link by itself, and a link made by a person is pinned), and a record with no link that matches what another record of the same service is linked to (re_point). The rest come from a switch's own tables: a component it sees on one of its ports (proposed_connection), with the port, the evidence, and the connection approving it would end. An item goes when its record links, its connection is made, or the match or the switch finds something else. Gated by component:update. An item about a record lists when the caller may update the service that reports it, or may read that service and update one of the things it would link to. A proposed_connection lists when the caller may read both of its ends and update one. Its choices and current link are named only within the caller's read. A choice that is a system says which of its slots the service would fill. missing says which of the permissions the caller does not have, and on what, and can_approve whether it may approve or reject the item; POST /approvals:approve and :reject refuse one it may not.",
	}, "component", "update"), func(ctx context.Context, in *listApprovalsInput) (*listApprovalsOutput, error) {
		items, err := gw.ListApprovals(ctx, storage.ApprovalFilter{Kind: in.Kind, Upstream: in.Upstream, Component: in.Component, System: in.System, Location: in.Location}, approvalScopes(ctx, a))
		if err != nil {
			return nil, mapApprovalListErr(err)
		}
		out := &listApprovalsOutput{}
		out.Body.Approvals = make([]approvalBody, 0, len(items))
		for _, it := range items {
			out.Body.Approvals = append(out.Body.Approvals, toApprovalBody(it))
		}
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "approve-approvals",
		Extensions:  mcpExposed(),
		Method:      http.MethodPost,
		Path:        "/approvals:approve",
		Summary:     "Approve several pending items at once",
		Description: "Approves each item, each on its own: one refused leaves the rest to go through, and the results say what became of each. Approving a record's item makes the manages relationship it proposes, made by proposal: a first_match links to its one choice, an ambiguous_match to the choice named, a link_move and a re_point end the link they replace (its row kept as history, and the driver's match never makes it again) and link to their one choice. Linking a service to a system also fills the slot the choice names, in the same transaction; the service does not become a member of the system. A re_point keeps the service in the slot it was in. Each approval writes its audit rows in the same transaction: the approval, and each relationship it ends or makes. Approving a proposed_connection makes the connection, and ends the one the same two components have for the same thing, if any, in the same transaction; one that would close a loop is refused. Approving makes a link, so it takes what a link does: component:update and command:issue on both the service, or the switch, and the component it links to, or, for a system, component:update on the service and system:update on the system. An item that lacks one is refused with a 403 that says which, and on what. Ending the link a link_move or a re_point replaces asks nothing more. A proposed_connection that ends another takes the same permissions on both ends of that one. Gated by component:update. An item that changed since it was read is refused, also when the slot it would fill or the connection it would end changed, and the list read again shows what is pending now.",
	}, "component", "update"), func(ctx context.Context, in *approveApprovalsInput) (*approvalResultsOutput, error) {
		ds := make([]storage.ApprovalDecision, len(in.Body.Items))
		for i, d := range in.Body.Items {
			ds[i] = storage.ApprovalDecision{ID: d.ID, Choice: d.Choice}
		}
		rs, err := gw.ApproveApprovals(ctx, actorID(ctx), ds, approvalScopes(ctx, a))
		if err != nil {
			return nil, err
		}
		return toApprovalResults(rs, "approved")
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "reject-approvals",
		Extensions:  mcpExposed(),
		Method:      http.MethodPost,
		Path:        "/approvals:reject",
		Summary:     "Reject several pending items at once",
		Description: "Rejects each item, each on its own, as :approve approves them. Rejecting changes nothing in the fleet: a record stays as it is, linked or not, and its item stays gone until the driver's match finds something else for it. A rejected proposed_connection is not proposed again; the same component seen on another port is a new item. Each rejection writes an audit row in the same transaction. Rejecting takes what approving does, on both ends of the link the item proposes; for an ambiguous_match, on the service and at least one of its choices. An item that lacks one is refused with a 403 that says which, and on what. Gated by component:update.",
	}, "component", "update"), func(ctx context.Context, in *rejectApprovalsInput) (*approvalResultsOutput, error) {
		rs, err := gw.RejectApprovals(ctx, actorID(ctx), in.Body.IDs, approvalScopes(ctx, a))
		if err != nil {
			return nil, err
		}
		return toApprovalResults(rs, "rejected")
	})
}

func mapApprovalListErr(err error) error {
	switch {
	case errors.Is(err, storage.ErrApprovalKind):
		return huma.Error422UnprocessableEntity("no such kind: the kinds are " + strings.Join(storage.ApprovalKinds(), ", "))
	case errors.Is(err, storage.ErrLocationNotFound):
		return huma.Error404NotFound("location not found")
	case errors.Is(err, storage.ErrComponentNotFound):
		return huma.Error404NotFound("component not found")
	case errors.Is(err, storage.ErrSystemNotFound):
		return huma.Error404NotFound("system not found")
	}
	if refErr, ok := mapRefErr(err); ok {
		return refErr
	}
	return err
}

func toApprovalResults(rs []storage.ApprovalResult, done string) (*approvalResultsOutput, error) {
	out := &approvalResultsOutput{}
	out.Body.Results = make([]approvalResultBody, 0, len(rs))
	for _, r := range rs {
		b := approvalResultBody{ID: r.ID, Outcome: done, RelationshipID: r.RelationshipID}
		if r.Err != nil {
			status, reason, ok := approvalRefusal(r.Err)
			if !ok {
				return nil, r.Err
			}
			b = approvalResultBody{ID: r.ID, Outcome: "refused", Status: status, Reason: reason}
		}
		out.Body.Results = append(out.Body.Results, b)
	}
	return out, nil
}

// approvalRefusal is the status and reason of one item refused, as the route
// would answer it alone; false for an error that is no refusal.
func approvalRefusal(err error) (int, string, bool) {
	switch {
	case errors.Is(err, storage.ErrApprovalNotFound):
		return http.StatusNotFound, "it is gone, or outside what you can see", true
	case errors.Is(err, storage.ErrApprovalChanged):
		return http.StatusConflict, "it changed since it was read: read the list again", true
	case errors.Is(err, storage.ErrApprovalChoice):
		return http.StatusUnprocessableEntity, "choose one of its choices by the uuid the list gives it; a name is not taken", true
	}
	mapped := mapRelationshipErr(err)
	var m *huma.ErrorModel
	if mapped == err || !errors.As(mapped, &m) {
		return 0, "", false
	}
	return m.Status, m.Detail, true
}

func toApprovalBody(it storage.Approval) approvalBody {
	b := approvalBody{ID: it.ID, Kind: it.Kind, CurrentBy: it.CurrentBy, CurrentHidden: it.CurrentHidden, Replaces: it.Replaces,
		Found: it.Found, More: it.More, CanApprove: it.CanApprove, ProposedAt: it.ProposedAt,
		Subject:     approvalSubjectBody{Kind: it.Subject.Kind, Name: it.Subject.Name, Label: it.Subject.Label, Key: it.Subject.Key},
		Choices:     make([]approvalChoiceBody, 0, len(it.Choices)),
		Permissions: make([]linkRightBody, 0, len(it.Permissions)),
		Missing:     make([]missingRightBody, 0, len(it.Missing)),
		Locations:   make([]approvalPlaceBody, 0, len(it.Locations))}
	if it.Upstream != nil {
		up := matchedThingBody(*it.Upstream)
		b.Upstream = &up
	}
	if it.Current != nil {
		cur := matchedThingBody(*it.Current)
		b.Current = &cur
	}
	for _, p := range it.Permissions {
		b.Permissions = append(b.Permissions, linkRightBody(p))
	}
	for _, m := range it.Missing {
		b.Missing = append(b.Missing, missingRightBody{End: m.End, Permission: m.Permission, On: matchedThingBody(m.On)})
	}
	if c := it.Connection; c != nil {
		b.Connection = &proposedConnBody{Kind: c.Kind, UpstreamPort: c.Port, Evidence: make([]proposalEvidenceBody, 0, len(c.Evidence)),
			Ends: make([]endedConnectionBody, 0, len(c.Ends)), AlsoProposed: make([]matchedThingBody, 0, len(c.AlsoProposed))}
		for _, e := range c.Evidence {
			b.Connection.Evidence = append(b.Connection.Evidence, proposalEvidenceBody(e))
		}
		for _, e := range c.Ends {
			b.Connection.Ends = append(b.Connection.Ends, endedConnectionBody{RelationshipID: e.ID, Kind: e.Kind, UpstreamPort: e.Port})
		}
		for _, o := range c.AlsoProposed {
			b.Connection.AlsoProposed = append(b.Connection.AlsoProposed, matchedThingBody(o))
		}
	} else {
		b.MatchedOn = &matchedOnBody{Field: it.MatchedOn.Field, Value: it.MatchedOn.Value, Components: make([]matchedThingBody, 0, len(it.MatchedOn.Components))}
		for _, m := range it.MatchedOn.Components {
			b.MatchedOn.Components = append(b.MatchedOn.Components, matchedThingBody(m))
		}
	}
	for _, c := range it.Choices {
		choice := approvalChoiceBody{Kind: c.Kind, ID: c.ID, Name: c.Name, Label: c.Label}
		if s := it.Slots[c.ID]; s != nil {
			choice.Slot = &approvalSlotBody{Name: s.Name, Label: s.Label}
		}
		b.Choices = append(b.Choices, choice)
	}
	for _, l := range it.Locations {
		b.Locations = append(b.Locations, approvalPlaceBody(l))
	}
	return b
}
