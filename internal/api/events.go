package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The event read BFF: a per-component log of recent occurrences (the log-kind
// sink, the mirror of the reachability read over the metric/state sinks). A plain
// typed Huma GET, gated by component:read and scope-injected through GetComponent
// (an out-of-scope component is a non-disclosing 404, so the event read below only
// ever runs on a verified, in-scope component). Read-only.

// eventHistoryWindow bounds the occurrences returned; eventReadLimit caps the count.
const (
	eventHistoryWindow = 24 * time.Hour // the default range, when neither since nor until is given
	eventReadLimit     = 200
)

type eventBody struct {
	ID              string           `json:"id,omitempty" doc:"The event's id, as a link from another event names it"`
	Related         []relatedBody    `json:"related,omitempty" doc:"What a related_to correlation rule linked this event to, newest first, at most 50, each with the rule that linked them. An end you may not open is its component's or system's name alone (hidden), after the ends you may, with no count of its events"`
	TS              time.Time        `json:"ts" doc:"When the occurrence happened"`
	Key             string           `json:"key" doc:"The event_type name of the occurrence (e.g. call-started)"`
	EventTypeID     string           `json:"event_type_id" doc:"The event_type's uuid, the stable form of key"`
	Origin          string           `json:"origin" doc:"How the occurrence arrived (caught/caused/derived/scheduled)"`
	Instance        string           `json:"instance,omitempty" doc:"The series discriminator (e.g. the endpoint), when set"`
	Message         string           `json:"message" doc:"The occurrence message"`
	Attributes      json.RawMessage  `json:"attributes,omitempty" doc:"Structured attributes, when the occurrence carried a JSON payload"`
	Provenance      string           `json:"provenance" doc:"The lineage of the occurrence (observed for direct collection)"`
	Source          string           `json:"source,omitempty" doc:"The transport that produced the occurrence"`
	DerivedByRule   string           `json:"derived_by_rule,omitempty" doc:"The event rule that derived the occurrence, by name; absent when no rule did"`
	DerivedByRuleID string           `json:"derived_by_rule_id,omitempty" doc:"The deriving rule's uuid while the rule exists; absent once it is deleted (derived_by_rule keeps its name)"`
	AlarmID         string           `json:"alarm_id,omitempty" doc:"The alarm a rule's fire event opened or its clear event resolved; absent for most events"`
	ValueOrigin     *valueOriginBody `json:"value_origin,omitempty" required:"false" doc:"Where the occurrence came from (#2864): the event rule that derived it, the command that caused it, or the driver, poll or listener and managing component that caught it"`
}

// The event reads take a narrowing (#2437), applied by the read itself so the
// capped window holds only what matches. Spelled out per route rather than
// embedded: Huma does not flatten an embedded input struct's parameters.
type componentEventsInput struct {
	Name   string    `path:"name" doc:"The component's name, or a dotted address (e.g. boi.17c.415a.$comp.display-1)"`
	Key    string    `query:"key" maxLength:"100" doc:"Only occurrences of this event type, by name"`
	Source string    `query:"source" maxLength:"100" doc:"Only occurrences from this transport"`
	Q      string    `query:"q" maxLength:"200" doc:"Only occurrences whose message contains this text, case-insensitively"`
	Since  time.Time `query:"since" doc:"Only the occurrences at or after this RFC 3339 time. Defaults to 24 hours before until, or before now when until is absent" example:"2026-11-23T00:00:00Z"`
	Until  time.Time `query:"until" doc:"Only the occurrences at or before this RFC 3339 time. Defaults to now; must not be earlier than since" example:"2026-11-24T00:00:00Z"`
}

func (in *componentEventsInput) filter() storage.EventFilter {
	return storage.EventFilter{Key: in.Key, Source: in.Source, Text: in.Q}
}

type systemEventsInput struct {
	Name   string    `path:"name" doc:"The system's name, or a dotted address (e.g. boi.17c.$sys.av)"`
	Key    string    `query:"key" maxLength:"100" doc:"Only occurrences of this event type, by name"`
	Source string    `query:"source" maxLength:"100" doc:"Only occurrences from this transport"`
	Q      string    `query:"q" maxLength:"200" doc:"Only occurrences whose message contains this text, case-insensitively"`
	Since  time.Time `query:"since" doc:"Only the occurrences at or after this RFC 3339 time. Defaults to 24 hours before until, or before now when until is absent" example:"2026-11-23T00:00:00Z"`
	Until  time.Time `query:"until" doc:"Only the occurrences at or before this RFC 3339 time. Defaults to now; must not be earlier than since" example:"2026-11-24T00:00:00Z"`
}

func (in *systemEventsInput) filter() storage.EventFilter {
	return storage.EventFilter{Key: in.Key, Source: in.Source, Text: in.Q}
}

type eventsOutput struct {
	Body struct {
		Component string      `json:"component"`
		Events    []eventBody `json:"events"`
	}
}

// registerEventRoutes wires the per-component event log read, the operator-facing
// surface over the collection log data.
func registerEventRoutes(api huma.API, a *authenticator, gw storage.Gateway) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-component-events",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/components/{name}/events",
		Summary:     "List a component's recent events",
		Description: "Returns the component's recent log occurrences (the log-kind sink), newest first, over the since..until range (the last 24 hours when neither is given; since after until is a 400), narrowed by an optional event type (key), source and message text (q). Gated by component:read; an out-of-scope component is a non-disclosing 404.",
	}, "component", "read"), func(ctx context.Context, in *componentEventsInput) (*eventsOutput, error) {
		rng, err := historyRange(in.Since, in.Until, eventHistoryWindow)
		if err != nil {
			return nil, err
		}
		comp, err := gw.GetComponent(ctx, in.Name, a.scopeFor(ctx, "component", "read"))
		if err != nil {
			return nil, mapComponentErr(err)
		}
		rows, err := gw.ListComponentEvents(ctx, comp.ID, rng, eventReadLimit, in.filter())
		if err != nil {
			return nil, huma.Error500InternalServerError("read events")
		}
		if err := a.redactOrigins(ctx, gw, eventOriginPtrs(rows)); err != nil {
			return nil, huma.Error500InternalServerError("read value origins")
		}
		related, err := a.relatedEvents(ctx, gw, rows)
		if err != nil {
			return nil, huma.Error500InternalServerError("read related events")
		}
		out := &eventsOutput{}
		out.Body.Component = comp.Name
		out.Body.Events = make([]eventBody, 0, len(rows))
		for _, e := range rows {
			out.Body.Events = append(out.Body.Events, eventBody{
				ID: strconv.FormatInt(e.ID, 10), Related: toRelatedBodies(related[e.ID]),
				TS:  e.TS,
				Key: e.Key, EventTypeID: e.EventTypeID,
				Origin:        e.Origin,
				Instance:      e.Instance,
				Message:       e.Message,
				Attributes:    json.RawMessage(e.Attributes),
				Provenance:    e.Provenance,
				Source:        e.Source,
				DerivedByRule: e.DerivedByRule, DerivedByRuleID: derefOr(e.DerivedByRuleID), AlarmID: derefOr(e.AlarmID),
				ValueOrigin: toValueOriginBody(e.ValueOrigin),
			})
		}
		return out, nil
	})
}

// The system-scoped read (#793): the system's own events and its members',
// one list, each row labeled by owner. The workspace's Events tab.
// Spelled out rather than embedding eventBody: Huma's schema generator does
// not flatten an embedded struct, so the embed would serve flattened JSON
// while the published schema hid the fields, which is drift by construction.
type systemEventBody struct {
	ID              string           `json:"id,omitempty" doc:"The event's id, as a link from another event names it"`
	Related         []relatedBody    `json:"related,omitempty" doc:"What a related_to correlation rule linked this event to, newest first, at most 50, each with the rule that linked them. An end you may not open is its component's or system's name alone (hidden), after the ends you may, with no count of its events"`
	TS              time.Time        `json:"ts" doc:"When the occurrence happened"`
	Key             string           `json:"key" doc:"The event_type name of the occurrence (e.g. call-started)"`
	EventTypeID     string           `json:"event_type_id" doc:"The event_type's uuid, the stable form of key"`
	Origin          string           `json:"origin" doc:"How the occurrence arrived (caught/caused/derived/scheduled)"`
	Instance        string           `json:"instance,omitempty" doc:"The series discriminator (e.g. the endpoint), when set"`
	Message         string           `json:"message" doc:"The occurrence message"`
	Attributes      json.RawMessage  `json:"attributes,omitempty" doc:"Structured attributes, when the occurrence carried a JSON payload"`
	Provenance      string           `json:"provenance" doc:"The lineage of the occurrence (observed for direct collection)"`
	Source          string           `json:"source,omitempty" doc:"The transport that produced the occurrence"`
	OwnerKind       string           `json:"owner_kind" doc:"Which arc raised the occurrence: system or component"`
	Owner           string           `json:"owner" doc:"The owning row's name (the system's, or the member component's)"`
	OwnerID         string           `json:"owner_id" doc:"The owning row's uuid, the stable form of owner (names repeat across members)"`
	DerivedByRule   string           `json:"derived_by_rule,omitempty" doc:"The event rule that derived the occurrence, by name; absent when no rule did"`
	DerivedByRuleID string           `json:"derived_by_rule_id,omitempty" doc:"The deriving rule's uuid while the rule exists; absent once it is deleted (derived_by_rule keeps its name)"`
	AlarmID         string           `json:"alarm_id,omitempty" doc:"The alarm a rule's fire event opened or its clear event resolved; absent for most events"`
	ValueOrigin     *valueOriginBody `json:"value_origin,omitempty" required:"false" doc:"Where the occurrence came from (#2864): the event rule that derived it, the command that caused it, or the driver, poll or listener and managing component that caught it"`
}

type systemEventsOutput struct {
	Body struct {
		System string            `json:"system"`
		Events []systemEventBody `json:"events"`
	}
}

func registerSystemEventRoutes(api huma.API, a *authenticator, gw storage.Gateway) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-system-events",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/systems/{name}/events",
		Summary:     "List a system's recent events, members included",
		Description: "Returns the system's own events and its members' (only those members the caller's component:read admits), newest first, over the since..until range (the last 24 hours when neither is given; since after until is a 400), each row labeled by the owner that raised it, narrowed by an optional event type (key), source and message text (q). A component shared with another system appears in both systems' lists. Gated by system:read; an out-of-scope system is a non-disclosing 404.",
	}, "system", "read"), func(ctx context.Context, in *systemEventsInput) (*systemEventsOutput, error) {
		rng, err := historyRange(in.Since, in.Until, eventHistoryWindow)
		if err != nil {
			return nil, err
		}
		sys, err := gw.GetSystem(ctx, in.Name, a.scopeFor(ctx, "system", "read"))
		if err != nil {
			return nil, mapSystemErr(err)
		}
		rows, err := gw.ListSystemEvents(ctx, sys.ID, rng, eventReadLimit, in.filter(), a.scopeFor(ctx, "component", "read"))
		if err != nil {
			return nil, huma.Error500InternalServerError("read system events")
		}
		if err := a.redactOrigins(ctx, gw, eventOriginPtrs(rows)); err != nil {
			return nil, huma.Error500InternalServerError("read value origins")
		}
		related, err := a.relatedEvents(ctx, gw, rows)
		if err != nil {
			return nil, huma.Error500InternalServerError("read related events")
		}
		out := &systemEventsOutput{}
		out.Body.System = sys.Name
		out.Body.Events = make([]systemEventBody, 0, len(rows))
		for _, e := range rows {
			out.Body.Events = append(out.Body.Events, systemEventBody{
				ID: strconv.FormatInt(e.ID, 10), Related: toRelatedBodies(related[e.ID]),
				TS: e.TS, Key: e.Key, EventTypeID: e.EventTypeID, Origin: e.Origin, Instance: e.Instance,
				Message: e.Message, Attributes: e.Attributes, Provenance: e.Provenance, Source: e.Source,
				OwnerKind: e.OwnerKind, Owner: e.Owner, OwnerID: e.OwnerID, DerivedByRule: e.DerivedByRule, DerivedByRuleID: derefOr(e.DerivedByRuleID), AlarmID: derefOr(e.AlarmID),
				ValueOrigin: toValueOriginBody(e.ValueOrigin),
			})
		}
		return out, nil
	})
}

// derefOr reads an optional id as the wire's omitempty string.
func derefOr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
