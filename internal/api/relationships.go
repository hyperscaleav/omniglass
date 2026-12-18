package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/hyperscaleav/omniglass/internal/relationship"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// relationshipBody is one relationship on the wire (#3632, Epic #3624): its
// type, each end as a name, a kind and a uuid, and the row of each end it is
// on. A relationship has no name, so it is addressed by its uuid.
type relationshipBody struct {
	ID                 string     `json:"id" doc:"The relationship's uuid, its address: a relationship has no name"`
	Type               string     `json:"type" doc:"The relationship type, such as observation (GET /relationship-types lists them)"`
	UpstreamVerb       string     `json:"upstream_verb" doc:"How the type reads from the upstream end, such as observes"`
	DownstreamVerb     string     `json:"downstream_verb" doc:"How the type reads from the downstream end, such as observed by"`
	Upstream           string     `json:"upstream" doc:"Name of the upstream end, the thing the relationship starts from: the service that observes, or the component that powers, connects, hosts, sends a signal to or manages the other"`
	UpstreamLabel      string     `json:"upstream_label,omitempty" doc:"What an operator reads for the upstream; absent when it has no label, and the name stands in"`
	UpstreamKind       string     `json:"upstream_kind" enum:"component,system" doc:"What kind of thing the upstream is"`
	UpstreamID         string     `json:"upstream_id" doc:"The upstream's uuid, the address to navigate by"`
	UpstreamInstance   string     `json:"upstream_instance,omitempty" doc:"The row of the upstream the relationship is on: a record, named by its value, or an outlet, port, output or card slot; absent when it names none"`
	UpstreamRow        string     `json:"upstream_row,omitempty" doc:"What the upstream's driver calls that row, such as outlet or port; absent when no driver of the upstream reads it"`
	Downstream         string     `json:"downstream" doc:"Name of the downstream end, the thing the relationship points to: the system or component observed, or the component that is powered, connected, hosted, sent a signal or managed"`
	DownstreamLabel    string     `json:"downstream_label,omitempty" doc:"What an operator reads for the downstream; absent when it has no label, and the name stands in"`
	DownstreamKind     string     `json:"downstream_kind" enum:"component,system" doc:"What kind of thing the downstream is"`
	DownstreamID       string     `json:"downstream_id" doc:"The downstream's uuid, the address to navigate by"`
	DownstreamInstance *string    `json:"downstream_instance,omitempty" doc:"The row of the downstream the relationship is on, such as the power supply an outlet feeds; absent when it names none"`
	DownstreamRow      string     `json:"downstream_row,omitempty" doc:"What the downstream's driver calls that row, such as supply or input; absent when no driver of the downstream reads it"`
	Carries            string     `json:"carries,omitempty" enum:"media,audio,control" doc:"What a signal relationship carries; absent for every other type"`
	QuorumGroup        string     `json:"quorum_group,omitempty" doc:"The group of upstreams this one is in. The downstream needs one of a group working, so two power supplies in one group cover for each other. Absent when it is in none"`
	Key                string     `json:"key,omitempty" doc:"The record's key: a registered property type naming what kind of id the value is (e.g. ucc-room-id); absent when the relationship is not on a record"`
	Value              string     `json:"value,omitempty" doc:"The record's value: the service's own id for what it observes or manages; absent when the relationship is not on a record"`
	By                 string     `json:"by" enum:"hand,proposal,match,derived,seed" doc:"How the relationship was made: by hand (a person or a token), an accepted proposal, a match, derived from another, or the lab seed"`
	CreatedAt          time.Time  `json:"created_at" doc:"When the relationship was made"`
	EndedAt            *time.Time `json:"ended_at,omitempty" doc:"When the relationship was ended; absent while it is live"`
	LastReportedAt     *time.Time `json:"last_reported_at,omitempty" doc:"For an observation, when the service last reported the record; absent until it has"`
	Presence           string     `json:"presence,omitempty" enum:"live,missing,ended,never_reported,unknown" doc:"What the upstream says of the row the relationship is on: live while it lists it, missing when a complete read of its list left it out or it was not reported for as long as its driver allows, ended when the relationship has ended, never_reported before the upstream has reported it, unknown while the upstream is not heard. Absent for a live relationship on no row"`
	MissingSince       *time.Time `json:"missing_since,omitempty" doc:"Since when the row has been missing; absent while it is not"`
	UpstreamState      string     `json:"upstream_state,omitempty" doc:"The last word the upstream reported for the row the relationship is on, in its own words (up or down for a port's link, on, off or disabled for an outlet or a PoE port). Only a power or connection relationship on a row has one; absent until the upstream has reported the row (see presence)"`
	UpstreamOff        bool       `json:"upstream_off,omitempty" doc:"Whether upstream_state says the row is off: a link that is down, an outlet or a PoE port that is off. Such a row explains the downstream being dark"`
}

func toRelationshipBody(r storage.Relationship) relationshipBody {
	t, _ := relationship.ByName(r.Type)
	return relationshipBody{
		ID: r.ID, Type: r.Type, UpstreamVerb: t.UpstreamVerb, DownstreamVerb: t.DownstreamVerb,
		Upstream: r.UpstreamName, UpstreamLabel: r.UpstreamLabel, UpstreamKind: r.UpstreamKind, UpstreamID: r.UpstreamID, UpstreamInstance: r.UpstreamInstance, UpstreamRow: r.UpstreamRow,
		Downstream: r.DownstreamName, DownstreamLabel: r.DownstreamLabel, DownstreamKind: r.DownstreamKind, DownstreamID: r.DownstreamID, DownstreamInstance: r.DownstreamInstance, DownstreamRow: r.DownstreamRow,
		Carries: r.Carries, QuorumGroup: r.QuorumGroup,
		Key: r.Key, Value: r.Value, By: r.By, CreatedAt: r.CreatedAt, EndedAt: r.EndedAt, LastReportedAt: r.LastReportedAt, Presence: r.Presence, MissingSince: r.MissingSince,
		UpstreamState: r.UpstreamState, UpstreamOff: r.UpstreamOff,
	}
}

// relationshipTypeBody is one row of the relationship type catalog.
type relationshipTypeBody struct {
	Name                     string                     `json:"name" doc:"The type's name, such as observation"`
	UpstreamVerb             string                     `json:"upstream_verb" doc:"How the upstream reads, such as observes"`
	DownstreamVerb           string                     `json:"downstream_verb" doc:"How the downstream reads, such as observed by"`
	UpstreamKinds            []string                   `json:"upstream_kinds" doc:"What the upstream end may be: component, system"`
	DownstreamKinds          []string                   `json:"downstream_kinds" doc:"What the downstream end may be: component, system"`
	UpstreamInstances        []string                   `json:"upstream_instances" doc:"The kinds of row an upstream instance names, such as outlets, ports or records"`
	UpstreamInstanceRequired bool                       `json:"upstream_instance_required" doc:"Whether a relationship of this type must name the row of the upstream it is on"`
	DownstreamInstances      []string                   `json:"downstream_instances" doc:"The kinds of row a downstream instance names; empty when it names none"`
	PerUpstreamInstance      *int                       `json:"per_upstream_instance,omitempty" doc:"How many live downstreams one upstream instance may have; absent when there is no limit"`
	PerDownstream            *int                       `json:"per_downstream,omitempty" doc:"How many live upstreams one downstream may have; absent when there is no limit"`
	ExtraColumns             []string                   `json:"extra_columns" doc:"The type's own fields beyond every relationship's, such as carries on a signal, or key and value on a record"`
	UpstreamPermission       string                     `json:"upstream_permission" enum:"read,update" doc:"What making one needs on the upstream, beyond update on the downstream"`
	OnDelete                 relationshipOnDeleteBody   `json:"on_delete" doc:"What deleting each end does to the relationship"`
	QuorumAllowed            bool                       `json:"quorum_allowed" doc:"Whether a relationship of this type may join a quorum group"`
	FillsSlots               bool                       `json:"fills_slots" doc:"Whether a system slot can be filled through a relationship of this type"`
	Proposals                bool                       `json:"proposals" doc:"Whether discovery may propose a relationship of this type"`
	Freshness                string                     `json:"freshness" doc:"When a downstream counts as fresh again after its upstream recovers"`
	Behaviors                []relationshipBehaviorBody `json:"behaviors" doc:"What the type passes on, each a behavior and its parameters"`
}

type relationshipOnDeleteBody struct {
	Upstream   string `json:"upstream" enum:"removed,refused_while_filling,refused" doc:"What deleting the upstream does"`
	Downstream string `json:"downstream" enum:"removed,refused_while_filling,refused" doc:"What deleting the downstream does"`
}

type relationshipBehaviorBody struct {
	Name     string   `json:"name" doc:"The behavior, such as explains or routes_values"`
	Scopes   []string `json:"scopes,omitempty" doc:"For explains: where a downstream alarm is caused by an upstream one"`
	Mode     string   `json:"mode,omitempty" doc:"For takes_down: whole or in_band"`
	Triggers []string `json:"triggers,omitempty" doc:"For takes_down: what takes the downstream down"`
	Things   []string `json:"things,omitempty" doc:"For inherits: what flows"`
	To       string   `json:"to,omitempty" doc:"For inherits: the end it flows to"`
}

func toRelationshipTypeBody(t relationship.Type) relationshipTypeBody {
	b := relationshipTypeBody{
		Name: t.Name, UpstreamVerb: t.UpstreamVerb, DownstreamVerb: t.DownstreamVerb,
		UpstreamKinds: t.UpstreamKinds, DownstreamKinds: t.DownstreamKinds,
		UpstreamInstances: t.UpstreamInstances, UpstreamInstanceRequired: t.UpstreamInstanceRequired, DownstreamInstances: t.DownstreamInstances,
		PerUpstreamInstance: t.PerUpstreamInstance, PerDownstream: t.PerDownstream, ExtraColumns: t.ExtraColumns,
		UpstreamPermission: t.UpstreamPermission,
		OnDelete:           relationshipOnDeleteBody{Upstream: t.OnDelete.Upstream, Downstream: t.OnDelete.Downstream},
		QuorumAllowed:      t.QuorumAllowed, FillsSlots: t.FillsSlots, Proposals: t.Proposals, Freshness: t.Freshness,
		Behaviors: make([]relationshipBehaviorBody, 0, len(t.Behaviors)),
	}
	for _, x := range t.Behaviors {
		b.Behaviors = append(b.Behaviors, relationshipBehaviorBody{Name: x.Name, Scopes: x.Scopes, Mode: x.Mode, Triggers: x.Triggers, Things: x.Things, To: x.To})
	}
	return b
}

type listRelationshipsInput struct {
	Type           string `query:"type" doc:"Only relationships of this type, such as observation"`
	UpstreamKind   string `query:"upstream_kind" enum:"component,system" doc:"The kind of the upstream named in upstream"`
	Upstream       string `query:"upstream" doc:"Only relationships whose upstream is this component or system (by name, uuid or dotted address; set upstream_kind too)"`
	DownstreamKind string `query:"downstream_kind" enum:"component,system" doc:"The kind of the downstream named in downstream"`
	Downstream     string `query:"downstream" doc:"Only relationships whose downstream is this component or system (by name, uuid or dotted address; set downstream_kind too)"`
}

type listRelationshipsOutput struct {
	Body struct {
		Relationships []relationshipBody `json:"relationships" doc:"The live relationships whose both ends the caller can read"`
		Hidden        int                `json:"hidden" doc:"How many more live relationships there are whose other end is outside the caller's read: counted, never named"`
	}
}

type systemRelationshipsInput struct {
	Name string `path:"name" doc:"Name of the system, or a dotted address (e.g. hq.west.level-2.boardroom-a.$sys.av)" example:"av"`
}

type listSystemRelationshipsOutput struct {
	Body struct {
		System        string             `json:"system" doc:"The system, as addressed"`
		Relationships []relationshipBody `json:"relationships" doc:"The system's live relationships whose other end the caller can read"`
		Hidden        int                `json:"hidden" doc:"How many more live relationships the system has whose other end is outside the caller's read: counted, never named"`
	}
}

type componentRelationshipsInput struct {
	Name string `path:"name" doc:"Name of the component, or a dotted address (e.g. boi.17c.415a.$comp.display-1)" example:"ucc-platform"`
	Type string `query:"type" doc:"Only relationships of this type, such as observation; the hidden counts then count only these"`
}

type listComponentRelationshipsOutput struct {
	Body struct {
		Component     string             `json:"component" doc:"The component, as addressed"`
		Relationships []relationshipBody `json:"relationships" doc:"The component's live relationships, at either end, whose other end the caller can read"`
		// Counted by end, since the two mean different things: what this
		// component observes, and what observes it.
		HiddenDownstreams int `json:"hidden_downstreams" doc:"How many more live relationships this component is the upstream of, such as what it powers or the records it observes, whose downstream is outside the caller's read: counted, never named"`
		HiddenUpstreams   int `json:"hidden_upstreams" doc:"How many more live relationships this component is the downstream of, such as the switch it is connected to or a service that observes it, whose upstream is outside the caller's read: counted, never named"`
	}
}

type createRelationshipInput struct {
	Body struct {
		Type               string `json:"type" minLength:"1" doc:"The relationship type: power, connection, host, signal, observation or management (GET /relationship-types says what each allows)" example:"power"`
		UpstreamKind       string `json:"upstream_kind,omitempty" enum:"component,system" doc:"What kind of thing the upstream is; component when omitted"`
		Upstream           string `json:"upstream" minLength:"1" doc:"Name, uuid or dotted address of the upstream: the PDU, switch, frame or source, the service that reports the record, or the component that manages" example:"pdu-1"`
		UpstreamInstance   string `json:"upstream_instance,omitempty" doc:"The row of the upstream it is on: an outlet, port, output or card slot. A power relationship must name one. On a record it is the value (the default when omitted); for a management relationship on a port it is the port, sent without key and value" example:"3"`
		DownstreamKind     string `json:"downstream_kind" enum:"component,system" doc:"What kind of thing the downstream is: a component, or for an observation a system or a component"`
		Downstream         string `json:"downstream" minLength:"1" doc:"Name, uuid or dotted address of the downstream: the component that is powered, connected, hosted, sent a signal or managed, or the system or component the record describes" example:"display-1"`
		DownstreamInstance string `json:"downstream_instance,omitempty" doc:"The row of the downstream it is on: the power supply an outlet feeds, or the input a signal goes to. Only power and signal have one" example:"psu-1"`
		Carries            string `json:"carries,omitempty" doc:"What a signal relationship carries: media, audio or control. A signal must say, and no other type does"`
		QuorumGroup        string `json:"quorum_group,omitempty" doc:"A name for upstreams that cover for each other: the downstream needs one of the group working. Power, connection and signal only, 1 to 64 characters" example:"supplies"`
		Key                string `json:"key,omitempty" doc:"The record's key, for an observation or a management relationship: a registered property type naming what kind of id the value is, such as ucc-room-id"`
		Value              string `json:"value,omitempty" maxLength:"256" doc:"The record's value, for an observation or a management relationship: the service's own id for the system or component, 1 to 256 characters"`
	}
}

type relationshipOutput struct {
	Body relationshipBody
}

type relationshipIDInput struct {
	ID string `path:"id" doc:"The relationship's uuid, as its create or a list answered it"`
}

type listRelationshipTypesOutput struct {
	Body struct {
		RelationshipTypes []relationshipTypeBody `json:"relationship_types" doc:"Every relationship type, by name"`
	}
}

// registerRelationshipRoutes wires the relationships (#3632, Epic #3624):
// the fleet list and a system's or a component's list, made with POST, ended with DELETE (the
// row and its history stay) and, once ended, purged; and the type catalog.
// Reads filter each end by its own kind's read scope and count what they
// hide. Writes are stamped component:update or system:update; the gateway
// then holds the downstream to its own kind's update scope and the upstream
// to the type's upstream_permission, an end outside read being a
// non-disclosing 404.
func registerRelationshipRoutes(api huma.API, a *authenticator, gw storage.Gateway) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-relationship-types",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/relationship-types",
		Summary:     "List relationship types",
		Description: "Lists every relationship type: its verbs, which kinds its ends may be, the rows it can be on and whether it must name one, its own fields, what making one needs on the upstream, what deleting an end does, and what it passes on. Fleet-wide reference data, shipped with Omniglass and not editable. Gated by relationship_type:read.",
	}, "relationship_type", "read"), func(ctx context.Context, _ *struct{}) (*listRelationshipTypesOutput, error) {
		ts, err := gw.ListRelationshipTypes(ctx)
		if err != nil {
			return nil, err
		}
		out := &listRelationshipTypesOutput{}
		out.Body.RelationshipTypes = make([]relationshipTypeBody, 0, len(ts))
		for _, t := range ts {
			out.Body.RelationshipTypes = append(out.Body.RelationshipTypes, toRelationshipTypeBody(t))
		}
		return out, nil
	})

	huma.Register(api, a.gatedEither(huma.Operation{
		OperationID: "list-relationships",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/relationships",
		Summary:     "List relationships",
		Description: "The fleet's live relationships, such as a PDU that powers a display or a UCC platform that observes a system, narrowed by type and by either end (name the end and its kind). A row is kept only when the caller can read its downstream; one whose upstream the caller cannot read is counted in hidden, never named. A filter naming an end outside the caller's read is a non-disclosing 404. Gated by component:read or system:read.",
	}, []string{"component", "read"}, []string{"system", "read"}), func(ctx context.Context, in *listRelationshipsInput) (*listRelationshipsOutput, error) {
		if (in.Upstream != "") != (in.UpstreamKind != "") || (in.Downstream != "") != (in.DownstreamKind != "") {
			return nil, huma.Error422UnprocessableEntity("name an end with its kind: upstream with upstream_kind, downstream with downstream_kind")
		}
		l, err := gw.ListRelationships(ctx, storage.RelationshipFilter{Type: in.Type, UpstreamKind: in.UpstreamKind, Upstream: in.Upstream,
			DownstreamKind: in.DownstreamKind, Downstream: in.Downstream}, relationshipScopes(ctx, a))
		if err != nil {
			return nil, mapRelationshipErr(err)
		}
		out := &listRelationshipsOutput{}
		out.Body.Relationships = toRelationshipBodies(l.Relationships)
		out.Body.Hidden = l.Hidden
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-system-relationships",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/systems/{name}/relationships",
		Summary:     "List a system's relationships",
		Description: "This system's live relationships, such as the services that observe it, each read as its type's verb, its other end and the row it is on. A relationship whose other end the caller cannot read is counted in hidden, never named. Gated by system:read; a system outside it is a non-disclosing 404.",
	}, "system", "read"), func(ctx context.Context, in *systemRelationshipsInput) (*listSystemRelationshipsOutput, error) {
		l, err := gw.ListSystemRelationships(ctx, in.Name, relationshipScopes(ctx, a))
		if err != nil {
			return nil, mapRelationshipErr(err)
		}
		out := &listSystemRelationshipsOutput{}
		out.Body.System = in.Name
		out.Body.Relationships = toRelationshipBodies(l.Relationships)
		out.Body.Hidden = l.Hidden
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-component-relationships",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/components/{name}/relationships",
		Summary:     "List a component's relationships",
		Description: "This component's live relationships of every type, at either end: what it powers, connects, hosts, sends a signal to, observes and manages, and what does so to it. Each reads as its type's verb, its other end and the row it is on. A relationship whose other end the caller cannot read is counted, never named: in hidden_downstreams when this component is its upstream, in hidden_upstreams when it is its downstream. Gated by component:read; a component outside it is a non-disclosing 404.",
	}, "component", "read"), func(ctx context.Context, in *componentRelationshipsInput) (*listComponentRelationshipsOutput, error) {
		l, err := gw.ListComponentRelationships(ctx, in.Name, in.Type, relationshipScopes(ctx, a))
		if err != nil {
			return nil, mapRelationshipErr(err)
		}
		out := &listComponentRelationshipsOutput{}
		out.Body.Component = in.Name
		out.Body.Relationships = toRelationshipBodies(l.Relationships)
		out.Body.HiddenDownstreams = l.HiddenDownstreams
		out.Body.HiddenUpstreams = l.Hidden - l.HiddenDownstreams
		return out, nil
	})

	huma.Register(api, a.gatedEither(huma.Operation{
		OperationID:   "create-relationship",
		Extensions:    mcpExposed(),
		Method:        http.MethodPost,
		Path:          "/relationships",
		DefaultStatus: http.StatusCreated,
		Summary:       "Make a relationship",
		Description:   "Makes one relationship. Power, connection, host and signal join two components: a PDU powers a display on one of its outlets, a switch connects a codec on a port, a frame hosts a card in a slot, a source sends its signal to a display. An observation: a service component (such as a UCC platform) observes a system or another component on one record it reports, named by its key (a registered property type) and value, so the service's values for that record land on that system or component. A management relationship: a component manages another on one record it lists, or on one of its ports (upstream_instance alone), so the managed component's commands can be sent through it. The type's row in GET /relationship-types decides what is allowed, and each refusal says which part to change. A part the type does not take, or one it needs and did not get, is a 422. What a live relationship already holds is a 409: the same two ends on the same rows, a second host for one component, a second card in one slot, a record or port that already has its one subject. One that would close a loop of its own type is a 409; a loop across two types is allowed. Gated by component:update or system:update; it also needs update on the downstream, and on the upstream what its type says (upstream_permission): update for power, connection, observation and management, read for host and signal. An end outside the caller's read is a non-disclosing 404, one readable but not writable a 403 naming that end. A new observation takes its record off the service's unmatched records, and a new relationship takes its own waiting proposal off GET /approvals.",
	}, []string{"component", "update"}, []string{"system", "update"}), func(ctx context.Context, in *createRelationshipInput) (*relationshipOutput, error) {
		r, err := gw.CreateRelationship(ctx, actorID(ctx), storage.RelationshipSpec{
			Type: in.Body.Type, UpstreamKind: in.Body.UpstreamKind, Upstream: in.Body.Upstream, UpstreamInstance: in.Body.UpstreamInstance,
			DownstreamKind: in.Body.DownstreamKind, Downstream: in.Body.Downstream, DownstreamInstance: in.Body.DownstreamInstance,
			Carries: in.Body.Carries, QuorumGroup: in.Body.QuorumGroup, Key: in.Body.Key, Value: in.Body.Value,
			By: relationship.ByHand,
		}, relationshipScopes(ctx, a))
		if err != nil {
			return nil, mapRelationshipErr(err)
		}
		return &relationshipOutput{Body: toRelationshipBody(*r)}, nil
	})

	huma.Register(api, a.gatedEither(removes(removalSoft, huma.Operation{
		OperationID:   "delete-relationship",
		Extensions:    mcpExposed(),
		Method:        http.MethodDelete,
		Path:          "/relationships/{id}",
		DefaultStatus: http.StatusNoContent,
		Summary:       "End a relationship",
		Description:   "Ends a live relationship: it was true until now, so its row and its history stay, and it stops routing (an ended observation lands no more of its record's values, and no command goes through an ended management relationship). A relationship that was never true is removed with :purge once ended. Gated by component:update or system:update, and it needs the same on the downstream and the upstream as making one does. One whose end the caller cannot read is a 404, as one that does not exist is; one already ended is a 409.",
	}), []string{"component", "update"}, []string{"system", "update"}), func(ctx context.Context, in *relationshipIDInput) (*struct{}, error) {
		if err := gw.EndRelationship(ctx, actorID(ctx), in.ID, relationshipScopes(ctx, a)); err != nil {
			return nil, mapRelationshipErr(err)
		}
		return nil, nil
	})

	huma.Register(api, a.gatedEither(removes(removalPurge, huma.Operation{
		OperationID:   "purge-relationship",
		Extensions:    mcpExposed(),
		Method:        http.MethodPost,
		Path:          "/relationships/{id}:purge",
		DefaultStatus: http.StatusNoContent,
		Summary:       "Purge an ended relationship",
		Description:   "Removes an ended relationship and its whole history, for one that was never true (made by mistake). An audit row records who purged it. A live relationship is a 409: end it with DELETE first. One that a command not settled yet was sent through is a 409 naming the command. Gated by component:update or system:update, with the same checks on both ends as ending it.",
	}), []string{"component", "update"}, []string{"system", "update"}), func(ctx context.Context, in *relationshipIDInput) (*struct{}, error) {
		if err := gw.PurgeRelationship(ctx, actorID(ctx), in.ID, relationshipScopes(ctx, a)); err != nil {
			return nil, mapRelationshipErr(err)
		}
		return nil, nil
	})
}

func toRelationshipBodies(rs []storage.Relationship) []relationshipBody {
	out := make([]relationshipBody, 0, len(rs))
	for _, r := range rs {
		out = append(out, toRelationshipBody(r))
	}
	return out
}

func relationshipScopes(ctx context.Context, a *authenticator) storage.RelationshipScopes {
	return storage.RelationshipScopes{
		ComponentRead: a.scopeFor(ctx, "component", "read"), ComponentUpdate: a.scopeFor(ctx, "component", "update"),
		SystemRead: a.scopeFor(ctx, "system", "read"), SystemUpdate: a.scopeFor(ctx, "system", "update"),
	}
}

// ErrRelationshipEndOutOfScope is the 403 for an end the caller reads but
// holds no update over. Reached only for an end the caller can read, so
// naming it discloses nothing.
const ErrRelationshipEndOutOfScope = "the %s %s is outside the %s:update scope your grants resolve to; a relationship writes onto both its ends, so both must be in scope. Ask for a %s:update grant covering it."

func mapRelationshipErr(err error) error {
	var inUse *storage.RelationshipInUseError
	if errors.As(err, &inUse) {
		return huma.Error409Conflict("a command sent through this relationship is not settled yet: " + strings.Join(inUse.Commands, ", ") + "; purge it once each has settled, failed or timed out")
	}
	var end *storage.RelationshipEndError
	if errors.As(err, &end) {
		if errors.Is(end.Err, storage.ErrComponentForbidden) || errors.Is(end.Err, storage.ErrSystemForbidden) {
			return huma.Error403Forbidden(fmt.Sprintf(ErrRelationshipEndOutOfScope, end.End, end.Kind, end.Kind, end.Kind))
		}
		if refErr, ok := mapRefErr(end.Err); ok {
			return refErr
		}
		return huma.Error404NotFound(end.End + " " + end.Kind + " not found")
	}
	var refused *storage.RelationshipRefusal
	if errors.As(err, &refused) {
		if refused.Conflict {
			return huma.Error409Conflict(refused.Reason)
		}
		return huma.Error422UnprocessableEntity(refused.Reason)
	}
	if refErr, ok := mapRefErr(err); ok {
		return refErr
	}
	switch {
	case errors.Is(err, storage.ErrRelationshipNotFound):
		return huma.Error404NotFound("relationship not found")
	case errors.Is(err, storage.ErrRelationshipTypeUnknown):
		return huma.Error422UnprocessableEntity("unknown relationship type: GET /relationship-types lists them")
	case errors.Is(err, storage.ErrRelationshipEndKind):
		return huma.Error422UnprocessableEntity("this relationship type does not allow that kind at that end: every upstream is a component, and only an observation may have a system as its downstream")
	case errors.Is(err, storage.ErrRelationshipItself):
		return huma.Error422UnprocessableEntity("a service does not observe itself: a value it reports about itself already lands on it, so name the system or the other component it describes")
	case errors.Is(err, storage.ErrRelationshipInstance):
		return huma.Error422UnprocessableEntity("an observation is on the record its value names: leave upstream_instance out, or set it to the value")
	case errors.Is(err, storage.ErrRelationshipManagesComponents):
		return huma.Error422UnprocessableEntity("a management relationship reaches components only: it sends commands, and a system takes none. Manage the component itself")
	case errors.Is(err, storage.ErrRelationshipManagementInstance):
		return huma.Error422UnprocessableEntity("say what the upstream manages it on: a record (key and value, with upstream_instance left out or set to the value), or a port (upstream_instance alone)")
	case errors.Is(err, storage.ErrRelationshipManaged):
		return huma.Error409Conflict("something is already managed under this ID or port on this upstream; end that relationship first")
	case errors.Is(err, storage.ErrRelationshipCycle):
		return huma.Error409Conflict("this would close a loop: the two ends are one component, or the upstream is already below the downstream in relationships of this type, directly or through others")
	case errors.Is(err, storage.ErrRecordKeyUnregistered):
		return huma.Error422UnprocessableEntity("the key is not a registered property type; register it, or use one that is (e.g. ucc-room-id)")
	case errors.Is(err, storage.ErrRecordKeyNotInEffect):
		return huma.Error422UnprocessableEntity("another property type of the same name is used instead of this one; give the key by its name")
	case errors.Is(err, storage.ErrRecordValue):
		return huma.Error422UnprocessableEntity("a record's value is 1 to 256 characters")
	case errors.Is(err, storage.ErrRelationshipRecordTaken):
		return huma.Error409Conflict("this service already reports on something else under this ID; end that relationship first")
	case errors.Is(err, storage.ErrRelationshipEnded):
		return huma.Error409Conflict("this relationship has already ended")
	case errors.Is(err, storage.ErrRelationshipNotEnded):
		return huma.Error409Conflict("a live relationship is not purged: end it with DELETE first, then purge it if it was never true")
	case errors.Is(err, storage.ErrSystemNotFound):
		return huma.Error404NotFound("system not found")
	case errors.Is(err, storage.ErrComponentNotFound):
		return huma.Error404NotFound("component not found")
	default:
		return err
	}
}
