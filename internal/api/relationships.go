package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/relationship"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// relationshipBody is one relationship on the wire (#3632, Epic #3624): its
// type, each end as a name, a kind and a uuid, and the row of the upstream it
// is on. A relationship has no name, so it is addressed by its uuid.
type relationshipBody struct {
	ID                 string           `json:"id" doc:"The relationship's uuid, its address: a relationship has no name"`
	Type               string           `json:"type" doc:"The relationship type, such as manages (GET /relationship-types lists them)"`
	UpstreamVerb       string           `json:"upstream_verb" doc:"How it reads from the upstream end, such as manages. A connection reads as its kind does, such as powers"`
	DownstreamVerb     string           `json:"downstream_verb" doc:"How it reads from the downstream end, such as managed by, or powered by for a power cord"`
	Upstream           string           `json:"upstream" doc:"Name of the upstream end, the thing the relationship starts from: the component that manages, or the booking service that schedules"`
	UpstreamLabel      string           `json:"upstream_label,omitempty" doc:"What an operator reads for the upstream; absent when it has no label, and the name stands in"`
	UpstreamKind       string           `json:"upstream_kind" enum:"component,system" doc:"What kind of thing the upstream is"`
	UpstreamID         string           `json:"upstream_id,omitempty" doc:"The upstream's uuid, the address to navigate by. Absent where the caller cannot open the upstream, which is its name and label alone"`
	UpstreamInstance   string           `json:"upstream_instance,omitempty" doc:"The row of the upstream the relationship is on: a record, named by its value. Absent for a connection, which says upstream_port, and where the caller cannot open the upstream"`
	Downstream         string           `json:"downstream" doc:"Name of the downstream end, the thing the relationship points to: the system or component managed, or the system scheduled"`
	DownstreamLabel    string           `json:"downstream_label,omitempty" doc:"What an operator reads for the downstream; absent when it has no label, and the name stands in"`
	DownstreamKind     string           `json:"downstream_kind" enum:"component,system" doc:"What kind of thing the downstream is"`
	DownstreamID       string           `json:"downstream_id,omitempty" doc:"The downstream's uuid, the address to navigate by. Absent where the caller cannot open the downstream, which is its name and label alone"`
	DownstreamInstance *string          `json:"downstream_instance,omitempty" doc:"The row of the downstream the relationship is on, when its type names one"`
	Key                string           `json:"key,omitempty" doc:"The record's key: a registered property type naming what kind of id the value is (e.g. ucc-room-id)"`
	Value              string           `json:"value,omitempty" doc:"The record's value: the upstream's own id for what it manages or schedules"`
	Kind               string           `json:"kind,omitempty" enum:"hdmi-cable,network-link,power-cord,rs232-control,speaker-wire" doc:"For a connection, what it is: a power cord, a network link, an HDMI cable, a speaker wire or an RS-232 control cable"`
	UpstreamPort       string           `json:"upstream_port,omitempty" doc:"For a connection, the upstream's port it comes from: a PDU's outlet (3), a switch's port (ge2). Absent when none is named, or the caller cannot open the upstream"`
	DownstreamPort     string           `json:"downstream_port,omitempty" doc:"For a connection, the downstream's port it goes to. Absent when none is named, or the caller cannot open the downstream"`
	Carries            []carriedBody    `json:"carries,omitempty" doc:"For a connection, what it carries. A network link also carries poe while the port it comes from says it is giving power"`
	PortState          string           `json:"port_state,omitempty" enum:"up,down,unknown" doc:"For a network link with an upstream_port, the port's link as the upstream last reported it: down explains the downstream being out of reach. unknown while the upstream reports none. Absent when the caller cannot open the upstream"`
	By                 string           `json:"by" enum:"hand,proposal,match,derived,seed" doc:"How the relationship was made: by hand (a person or a token), an approved proposal, a match (an older version made these by itself), derived from another, or the lab seed"`
	CreatedAt          time.Time        `json:"created_at" doc:"When the relationship starts. That is when it was made, or, for a proposal someone approved, when the match first proposed it"`
	EndedAt            *time.Time       `json:"ended_at,omitempty" doc:"When the relationship was ended; absent while it is live"`
	LastReportedAt     *time.Time       `json:"last_reported_at,omitempty" doc:"For a manages relationship, when the managing component last reported the record; absent until it has"`
	Presence           string           `json:"presence,omitempty" enum:"live,missing,ended,never_reported,unknown" doc:"Absent where the caller cannot open the upstream. What the upstream says of the record: live while it lists it, missing when a complete read of its list left it out or it was not reported for as long as its driver allows, ended when the relationship has ended, never_reported before the upstream has reported it, unknown while the upstream is not heard. A schedules relationship keeps no presence: unknown while it is live"`
	MissingSince       *time.Time       `json:"missing_since,omitempty" doc:"For a manages relationship, since when the record has been missing; absent while it is not"`
	Match              *recordMatchBody `json:"match,omitempty" doc:"What the managing component's driver matches the record to: on a relationship a match made by itself, as an older version did, the line that made it; on any, what the match finds now when it no longer agrees. Absent when the driver's match says nothing of it. The lists answer it"`
	ComesThrough       []string         `json:"comes_through" enum:"values,commands" doc:"What comes through the relationship, from its type's behaviors (#3739): values (what the upstream reports lands on the downstream), commands (the downstream's commands go through the upstream). Empty for a type that passes on neither"`
}

// carriedBody is one thing a connection carries, from the connection catalog.
type carriedBody struct {
	Protocol  string `json:"protocol" enum:"ac_power,audio,network,poe,rs232_control,video" doc:"What it carries"`
	Direction string `json:"direction" enum:"forward,reverse,both" doc:"Which way it flows: forward (from the upstream), reverse (to it) or both"`
	Provider  string `json:"provider" enum:"from,to,none" doc:"The end that provides it, which the other end depends on: from (the upstream), to (the downstream) or none"`
}

// portStateWord is a port's state on the wire: up or down as reported,
// unknown while the upstream reports none, and absent where no state is read (a
// connection that carries no network, names no port, or whose upstream the
// caller cannot open).
func portStateWord(r storage.Relationship) string {
	network := slices.ContainsFunc(r.Carries, func(c connection.Carried) bool { return c.Protocol == connection.ProtocolNetwork })
	switch {
	case !network || r.UpstreamInstance == "" || r.UpstreamHidden:
		return ""
	case r.PortState == storage.PortUnknown:
		return "unknown"
	}
	return r.PortState
}

// comesThrough is what a type's relationships pass on, in the words the card
// shows (#3739): values when it routes values, commands when it routes them.
func comesThrough(t relationship.Type) []string {
	out := []string{}
	if t.Has(relationship.BehaviorRoutesValues) {
		out = append(out, "values")
	}
	if t.Has(relationship.BehaviorRoutesCommands) {
		out = append(out, "commands")
	}
	return out
}

func toRelationshipBody(r storage.Relationship) relationshipBody {
	t, _ := relationship.ByName(r.Type)
	b := relationshipBody{
		ID: r.ID, Type: r.Type, UpstreamVerb: t.UpstreamVerb, DownstreamVerb: t.DownstreamVerb,
		Upstream: r.UpstreamName, UpstreamLabel: r.UpstreamLabel, UpstreamKind: r.UpstreamKind, UpstreamID: r.UpstreamID, UpstreamInstance: r.UpstreamInstance,
		Downstream: r.DownstreamName, DownstreamLabel: r.DownstreamLabel, DownstreamKind: r.DownstreamKind, DownstreamID: r.DownstreamID, DownstreamInstance: r.DownstreamInstance,
		Key: r.Key, Value: r.Value, By: r.By, CreatedAt: r.CreatedAt, EndedAt: r.EndedAt, LastReportedAt: r.LastReportedAt, Presence: r.Presence, MissingSince: r.MissingSince,
		ComesThrough: comesThrough(t), Match: toRecordMatchBody(r.Match),
	}
	if r.Type != relationship.TypeConnection {
		return b
	}
	// A connection reads as its kind does, and is on a port.
	if kind, ok := connection.KindByName(r.Kind); ok {
		b.UpstreamVerb, b.DownstreamVerb = kind.UpstreamVerb, kind.DownstreamVerb
	}
	// UpstreamInstance is the port; storage selects none for a hidden end.
	b.Kind, b.UpstreamInstance, b.UpstreamPort, b.PortState = r.Kind, "", r.UpstreamInstance, portStateWord(r)
	if r.DownstreamInstance != nil {
		b.DownstreamInstance, b.DownstreamPort = nil, *r.DownstreamInstance
	}
	for _, c := range r.Carries {
		b.Carries = append(b.Carries, carriedBody(c))
	}
	return b
}

// relationshipTypeBody is one row of the relationship type catalog.
type relationshipTypeBody struct {
	Name                string                     `json:"name" doc:"The type's name, such as manages"`
	UpstreamVerb        string                     `json:"upstream_verb" doc:"How the upstream reads, such as manages"`
	DownstreamVerb      string                     `json:"downstream_verb" doc:"How the downstream reads, such as managed by"`
	UpstreamKinds       []string                   `json:"upstream_kinds" doc:"What the upstream end may be: component, system"`
	DownstreamKinds     []string                   `json:"downstream_kinds" doc:"What the downstream end may be: component, system"`
	UpstreamInstances   []string                   `json:"upstream_instances" doc:"The kinds of row an upstream instance names, such as records"`
	DownstreamInstances []string                   `json:"downstream_instances" doc:"The kinds of row a downstream instance names; empty when it names none"`
	PerUpstreamInstance *int                       `json:"per_upstream_instance,omitempty" doc:"How many live downstreams one upstream instance may have; absent when there is no limit"`
	PerDownstream       *int                       `json:"per_downstream,omitempty" doc:"How many live upstreams one downstream may have; absent when there is no limit"`
	ExtraColumns        []string                   `json:"extra_columns" doc:"The type's own fields beyond every relationship's, such as key and value"`
	UpstreamPermission  string                     `json:"upstream_permission" enum:"read,update" doc:"Whether making or purging one needs update or only read on the upstream. Making a manages or a schedules relationship needs rights on both ends: POST /relationships says which"`
	OnDelete            relationshipOnDeleteBody   `json:"on_delete" doc:"What deleting each end does to the relationship"`
	QuorumAllowed       bool                       `json:"quorum_allowed" doc:"Whether a relationship of this type may join a quorum group"`
	FillsSlots          bool                       `json:"fills_slots" doc:"Whether a system slot can be filled through a relationship of this type"`
	Proposals           bool                       `json:"proposals" doc:"Whether discovery may propose a relationship of this type"`
	Freshness           string                     `json:"freshness" doc:"When a downstream counts as fresh again after its upstream recovers"`
	Behaviors           []relationshipBehaviorBody `json:"behaviors" doc:"What the type passes on, each a behavior and its parameters"`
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
		UpstreamInstances: t.UpstreamInstances, DownstreamInstances: t.DownstreamInstances,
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
	Type           string `query:"type" doc:"Only relationships of this type, such as manages. The membership and connection types need an end named too (upstream or downstream): there is at least one of them for most components"`
	UpstreamKind   string `query:"upstream_kind" enum:"component,system" doc:"The kind of the upstream named in upstream"`
	Upstream       string `query:"upstream" doc:"Only relationships whose upstream is this component or system (by name, uuid or dotted address; set upstream_kind too)"`
	DownstreamKind string `query:"downstream_kind" enum:"component,system" doc:"The kind of the downstream named in downstream"`
	Downstream     string `query:"downstream" doc:"Only relationships whose downstream is this component or system (by name, uuid or dotted address; set downstream_kind too)"`
}

type listRelationshipsOutput struct {
	Body struct {
		Relationships []relationshipBody `json:"relationships" doc:"The live relationships with an end the caller can read. The other end, where the caller cannot open it, is its name and label alone"`
	}
}

type systemRelationshipsInput struct {
	Name string `path:"name" doc:"Name of the system, or a dotted address (e.g. hq.west.level-2.boardroom-a.$sys.av)" example:"av"`
}

type listSystemRelationshipsOutput struct {
	Body struct {
		System        string             `json:"system" doc:"The system, as addressed"`
		Relationships []relationshipBody `json:"relationships" doc:"The system's live relationships. An end the caller cannot open is its name and label alone"`
	}
}

type componentRelationshipsInput struct {
	Name string `path:"name" doc:"Name of the component, or a dotted address (e.g. boi.17c.415a.$comp.display-1)" example:"ucc-platform"`
	Type string `query:"type" doc:"Only relationships of this type, such as manages"`
}

type listComponentRelationshipsOutput struct {
	Body struct {
		Component     string             `json:"component" doc:"The component, as addressed"`
		Relationships []relationshipBody `json:"relationships" doc:"The component's live relationships, at either end. An end the caller cannot open is its name and label alone"`
	}
}

type createRelationshipInput struct {
	Body struct {
		Type             string `json:"type" minLength:"1" doc:"The relationship type: manages (a component manages a system or another component: its values come in, and commands go out) or schedules (a booking service schedules a system) or connection (a cable or a link between two components)" example:"manages"`
		UpstreamKind     string `json:"upstream_kind,omitempty" enum:"component,system" doc:"What kind of thing the upstream is; component when omitted"`
		Upstream         string `json:"upstream" minLength:"1" doc:"Name, uuid or dotted address of the upstream: the component that reports the record and manages or schedules what it describes, or, for a connection, the one that feeds the other: the PDU, the switch, the video source" example:"ucc-platform"`
		UpstreamInstance string `json:"upstream_instance,omitempty" doc:"The row of the upstream it is on: a record, named by its value (the default when omitted)"`
		DownstreamKind   string `json:"downstream_kind" enum:"component,system" doc:"What kind of thing the downstream is: a system or a component for manages, a system for schedules, a component for connection"`
		Downstream       string `json:"downstream" minLength:"1" doc:"Name, uuid or dotted address of the downstream: the system or component the record describes, or the component a connection feeds" example:"hq.west.level-2.boardroom-a.$sys.av"`
		Kind             string `json:"kind,omitempty" enum:"hdmi-cable,network-link,power-cord,rs232-control,speaker-wire" doc:"For a connection, and required on one: what it is"`
		UpstreamPort     string `json:"upstream_port,omitempty" maxLength:"64" doc:"For a connection: the upstream's port it comes from, as the upstream names it. Required for a power cord (the outlet), optional for any other kind"`
		Key              string `json:"key,omitempty" doc:"For manages and schedules, and required on them: the record's key: a registered property type naming what kind of id the value is" example:"ucc-room-id"`
		Value            string `json:"value,omitempty" maxLength:"256" doc:"For manages and schedules, and required on them: the record's value: the upstream's own id for the system or component, 1 to 256 characters" example:"room-17c-415a"`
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
// Reads filter each end by its own kind's read scope and leave out, without
// a count, what they hide. Making one takes rights on both ends (#3889): it is
// gated by component:update, and the gateway then holds the caller to edit and
// command rights on both components, or to update on both ends when the
// downstream is a system. Ending one is gated by component:update or
// system:update, on either end. A purge takes update on both ends.
// An end outside read is a non-disclosing 404.
func registerRelationshipRoutes(api huma.API, a *authenticator, gw storage.Gateway) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-relationship-types",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/relationship-types",
		Summary:     "List relationship types",
		Description: "Lists every relationship type: its verbs, which kinds its ends may be, its instances, its own fields, what making one needs on the upstream, what deleting an end does, and what it passes on. Fleet-wide reference data, shipped with Omniglass and not editable. Gated by relationship_type:read.",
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
		Description: "The fleet's live relationships, such as a UCC platform that manages a system, narrowed by type and by either end (name the end and its kind). Memberships are listed only when an end is named, since every component is a member of some system: type=membership with no end is refused (422), so name a system or a component. Connections are the same: most components have several. A row is listed when the caller can read at least one of its ends. The other, where they cannot open it, is its name and label alone: no id, port, record or presence (ADR-4472). A filter naming an end outside the caller's read is a non-disclosing 404. Gated by component:read or system:read.",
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
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-system-relationships",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/systems/{name}/relationships",
		Summary:     "List a system's relationships",
		Description: "This system's live relationships at either end, such as the components that manage it, the booking service that schedules it, the system it is a member of and its own members, each read as its type's verb, its other end and the row it is on. Every one is listed: an end the caller cannot open is its name and label alone, with no id, port, record or presence. Gated by system:read; a system outside it is a non-disclosing 404.",
	}, "system", "read"), func(ctx context.Context, in *systemRelationshipsInput) (*listSystemRelationshipsOutput, error) {
		l, err := gw.ListSystemRelationships(ctx, in.Name, relationshipScopes(ctx, a))
		if err != nil {
			return nil, mapRelationshipErr(err)
		}
		out := &listSystemRelationshipsOutput{}
		out.Body.System = in.Name
		out.Body.Relationships = toRelationshipBodies(l.Relationships)
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-component-relationships",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/components/{name}/relationships",
		Summary:     "List a component's relationships",
		Description: "This component's live relationships at either end: the records it reports about the systems and components it manages or schedules, the components that manage it, the systems it is a member of, and its connections: what powers it, the network switch it is on, what feeds it a picture or sound, and what it feeds. Each reads as its type's verb, its other end and the row it is on. A connection also says its kind, its ports and what it carries. Every one is listed: an end the caller cannot open is its name and label alone, with no id, port, record or presence. Gated by component:read; a component outside it is a non-disclosing 404.",
	}, "component", "read"), func(ctx context.Context, in *componentRelationshipsInput) (*listComponentRelationshipsOutput, error) {
		l, err := gw.ListComponentRelationships(ctx, in.Name, in.Type, relationshipScopes(ctx, a))
		if err != nil {
			return nil, mapRelationshipErr(err)
		}
		out := &listComponentRelationshipsOutput{}
		out.Body.Component = in.Name
		out.Body.Relationships = toRelationshipBodies(l.Relationships)
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID:   "create-relationship",
		Extensions:    mcpExposed(),
		Method:        http.MethodPost,
		Path:          "/relationships",
		DefaultStatus: http.StatusCreated,
		Summary:       "Make a relationship",
		Description:   "Makes one relationship. A manages or a schedules relationship is on one record the upstream reports, named by its key (a registered property type) and value, so the upstream's values for that record land on the downstream. manages: a component (such as a UCC platform) manages a system or another component; a managed component's commands and declared values can also be sent through it, as its driver allows. schedules: a booking service schedules a system, the value its calendar resource ID. connection: a cable or a link from the upstream, which feeds, to the downstream, which is fed; it takes a kind and the upstream's port in place of a key and a value. Two components already connected for the same thing are a 409, and so is a connection that would close a loop. A component does not manage itself (422): its own values already land on it. A record has one subject: one that already has a live relationship of either type on this upstream is a 409. A manages relationship that would close a loop of managing components is a 409. A relationship lets the upstream write about the downstream, and lets commands go through the upstream, so making one takes rights on both ends: component:update and command:issue on both components, or, when the downstream is a system, component:update on the upstream and system:update on the system. An end outside the caller's read is a non-disclosing 404. A right the caller lacks on an end it can read is a 403 that names each one and what it is missing on. Gated by component:update. A new relationship takes its record off the upstream's unmatched records. A manages relationship from a service to a system also fills the one open slot of the system that accepts the service's component type, or a type above it, or pins its product; with none or several that fit it only links.",
	}, "component", "update"), func(ctx context.Context, in *createRelationshipInput) (*relationshipOutput, error) {
		// A connection's port is its row of the upstream, under its own word.
		instance := in.Body.UpstreamInstance
		if in.Body.Type == relationship.TypeConnection {
			if instance != "" {
				return nil, huma.Error422UnprocessableEntity("a connection names its port in upstream_port, not in upstream_instance")
			}
			instance = in.Body.UpstreamPort
		} else if in.Body.UpstreamPort != "" {
			return nil, huma.Error422UnprocessableEntity("only a connection has an upstream_port")
		}
		r, err := gw.CreateRelationship(ctx, actorID(ctx), storage.RelationshipSpec{
			Type: in.Body.Type, UpstreamKind: in.Body.UpstreamKind, Upstream: in.Body.Upstream, UpstreamInstance: instance,
			DownstreamKind: in.Body.DownstreamKind, Downstream: in.Body.Downstream, Key: in.Body.Key, Value: in.Body.Value, Kind: in.Body.Kind,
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
		Description:   "Ends a live relationship: it was true until now, so its row and its history stay, and it stops routing (an ended relationship lands no more of its record's values, and no command goes through an ended manages relationship). Ending a connection says the two are no longer wired together. A slot it fills is left empty, and audited. A relationship that was never true is removed with :purge once ended. Either side may end it: gated by component:update or system:update, it needs that on the upstream or on the downstream, whichever the caller holds, even when it cannot read the other end. One the caller can read at both ends and update at neither is a 403; any other is a 404, as one that does not exist is; one already ended is a 409. The driver's match never proposes a manages relationship a person ended again.",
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
		Description:   "Removes an ended relationship and its whole history, for one that was never true (made by mistake). The values that came through it leave the system or component and go back to the record, for the right relationship to show. Alarms already closed stay. An audit row records who purged it. A live relationship is a 409: end it with DELETE first. One that a command not settled yet was sent through is a 409 naming the command. Gated by component:update or system:update, and it needs update on both ends, since it removes history either side may need.",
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
		ComponentCommand: a.scopeFor(ctx, "command", "issue"),
	}
}

// ErrRelationshipEndOutOfScope is the 403 for an end the caller reads but
// holds no update over, such as on a purge. A link refused for the rights
// it needs says them all (linkRefusal). Reached only for an end the caller can read, so
// naming it discloses nothing.
const ErrRelationshipEndOutOfScope = "the %s %s is outside the %s:update scope your grants resolve to. Ask for a %s:update grant covering it."

// linkRefusal is the 403 for a link whose maker lacks some of its rights: each
// one, and the component or system it is missing on, among those the caller can
// read. Each is named once. A link takes its rights on both ends, and a record
// with several matches takes them on any one of the matches.
func linkRefusal(e *storage.LinkRightsError) error {
	var ends []string
	names, rights := map[string][]string{}, map[string][]string{}
	for _, m := range e.Missing {
		name := m.On.Name
		if m.On.Kind != relationship.KindComponent {
			name = "the " + m.On.Kind + " " + name
		}
		if !slices.Contains(ends, m.End) {
			ends = append(ends, m.End)
		}
		if !slices.Contains(names[m.End], name) {
			names[m.End] = append(names[m.End], name)
		}
		if !slices.Contains(rights[name], m.Permission) {
			rights[name] = append(rights[name], m.Permission)
		}
	}
	var needs []string
	for _, end := range ends {
		needs = append(needs, anyOf(names[end], rights))
	}
	need := strings.Join(needs, ", and ")
	switch {
	case len(ends) == 1 && len(names[ends[0]]) == 1:
		need += " too"
	case len(ends) == 2 && len(names[ends[0]]) == 1 && len(names[ends[1]]) == 1:
		one, two := names[ends[0]][0], names[ends[1]][0]
		if slices.Equal(rights[one], rights[two]) {
			need = strings.Join(rights[one], " and ") + " on both " + one + " and " + two
		}
	}
	return huma.Error403Forbidden("you need " + need + ". Ask for a grant that covers it.")
}

// anyOf says what is needed on one of these names: "r on a or b" where they
// lack the same rights, "r on a or s on b" where they do not.
func anyOf(names []string, rights map[string][]string) string {
	var out string
	for i, name := range names {
		list := strings.Join(rights[name], " and ")
		switch {
		case i == 0:
			out = list + " on " + name
		case slices.Equal(rights[name], rights[names[i-1]]):
			out += " or " + name
		default:
			out += " or " + list + " on " + name
		}
	}
	return out
}

func mapRelationshipErr(err error) error {
	var rights *storage.LinkRightsError
	if errors.As(err, &rights) {
		return linkRefusal(rights)
	}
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
	if refErr, ok := mapRefErr(err); ok {
		return refErr
	}
	switch {
	case errors.Is(err, storage.ErrRelationshipNotFound):
		return huma.Error404NotFound("relationship not found")
	case errors.Is(err, storage.ErrRelationshipForbidden):
		return huma.Error403Forbidden("ending a relationship takes update on one of its ends, and both are outside the scope your grants resolve to. Ask for a component:update or system:update grant covering either one.")
	case errors.Is(err, storage.ErrRelationshipTypeUnknown):
		return huma.Error422UnprocessableEntity("unknown relationship type: GET /relationship-types lists them")
	case errors.Is(err, storage.ErrMembershipListNeedsEnd):
		return huma.Error422UnprocessableEntity("a list of memberships is one row per component, so name a system or a component: set upstream with upstream_kind, or downstream with downstream_kind")
	case errors.Is(err, storage.ErrConnectionListNeedsEnd):
		return huma.Error422UnprocessableEntity("a list of connections is several rows per component, so name a component: set upstream or downstream, with its kind")
	case errors.Is(err, storage.ErrConnectionInvalid):
		return huma.Error422UnprocessableEntity(strings.TrimPrefix(err.Error(), "storage: "))
	case errors.Is(err, storage.ErrConnectionExists):
		return huma.Error409Conflict("these two components already have a connection that carries the same thing; end that one first")
	case errors.Is(err, storage.ErrConnectionLoop):
		return huma.Error409Conflict("this would close a loop: the upstream is already fed by the downstream, directly or through others")
	case errors.Is(err, storage.ErrRelationshipKind):
		return huma.Error422UnprocessableEntity("only a connection has a kind")
	case errors.Is(err, storage.ErrRelationshipEndKind):
		return huma.Error422UnprocessableEntity("this relationship type does not allow that kind at that end: an upstream is a component; a manages relationship's downstream is a system or a component, a schedules relationship's a system, and a connection's a component")
	case errors.Is(err, storage.ErrRelationshipItself):
		return huma.Error422UnprocessableEntity("a component does not manage itself: a value it reports about itself already lands on it, so name the system or the other component it describes")
	case errors.Is(err, storage.ErrRelationshipInstance):
		return huma.Error422UnprocessableEntity("a relationship is on the record its value names: leave upstream_instance out, or set it to the value")
	case errors.Is(err, storage.ErrRelationshipRecord):
		return huma.Error422UnprocessableEntity("say which record of the upstream it is on: its key and its value")
	case errors.Is(err, storage.ErrRelationshipMembership):
		return huma.Error422UnprocessableEntity("a membership is made and removed through the system's members and slots: PUT or DELETE /systems/{name}/members/{component}")
	case errors.Is(err, storage.ErrRelationshipCycle):
		return huma.Error409Conflict("this would close a loop: the upstream is already managed by the downstream, directly or through others")
	case errors.Is(err, storage.ErrRecordKeyUnregistered):
		return huma.Error422UnprocessableEntity("the key is not a registered property type; register it, or use one that is (e.g. ucc-room-id)")
	case errors.Is(err, storage.ErrRecordKeyNotInEffect):
		return huma.Error422UnprocessableEntity("another property type of the same name is used instead of this one; give the key by its name")
	case errors.Is(err, storage.ErrRecordValue):
		return huma.Error422UnprocessableEntity("a record's value is 1 to 256 characters")
	case errors.Is(err, storage.ErrRelationshipRecordTaken):
		return huma.Error409Conflict("the upstream already places this record on something else; end that relationship first")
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
