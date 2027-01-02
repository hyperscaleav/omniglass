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

// The correlation rule surface (#4174, ADR-4174): which alarm can cause which.
// A rule, so it rides rule:* as an action rule does: read on the viewer floor,
// written on an all-scope grant, since one list serves the whole platform.

// correlationEventBody is one entry of a rule's event: an event named by the
// value its event rule reads, or, for a related_to rule, by its type.
type correlationEventBody struct {
	SampleKey string `json:"sample_key,omitempty" required:"false" doc:"The property or metric the event's rule reads: it names an alarm. Give this or event_type"`
	EventType string `json:"event_type,omitempty" required:"false" doc:"The type of event, by name: any event, whether or not it opened an alarm. Type related_to only"`
	SamePort  bool   `json:"same_port,omitempty" required:"false" doc:"Side downstream only, where this event is on the component depended on: it must be about the very port the connection comes from. It never fits when either port is not known. A caused_by rule needs it on every entry there"`
}

func (b correlationEventBody) spec() storage.CorrelationEvent {
	return storage.CorrelationEvent{SampleKey: b.SampleKey, EventType: b.EventType, SamePort: b.SamePort}
}

// correlationRelatedBody is one entry of a rule's related_event.
type correlationRelatedBody struct {
	SampleKey   string `json:"sample_key,omitempty" required:"false" doc:"The property or metric the related event's rule reads: it names an alarm. Give this or event_type"`
	EventType   string `json:"event_type,omitempty" required:"false" doc:"The type of the related event, by name: any event, whether or not it opened an alarm. Type related_to only"`
	AlarmEffect string `json:"alarm_effect,omitempty" required:"false" doc:"What the related event's alarm does to its component: outage or degraded, as its severity level says; absent for either"`
	Caused      *bool  `json:"caused,omitempty" required:"false" doc:"That the related event's alarm must itself have a cause, and one that is not the alarm being explained. Side downstream needs it and side upstream refuses it"`
	SamePort    bool   `json:"same_port,omitempty" required:"false" doc:"Side upstream only, where this event is on the component depended on: it must be about the very port the connection comes from. It never fits when either port is not known"`
}

func (b correlationRelatedBody) spec() storage.CorrelationRelated {
	return storage.CorrelationRelated{CorrelationEvent: storage.CorrelationEvent{SampleKey: b.SampleKey, EventType: b.EventType, SamePort: b.SamePort}, AlarmEffect: b.AlarmEffect, Caused: b.Caused}
}

type correlationRelationshipBody struct {
	Side      string   `json:"side" doc:"Where the related event's component is from the event's: upstream, a component the event's depends on, or downstream, a component that depends on it. A caused_by rule's downstream needs caused on every related_event and same_port on every event. A related_to rule may also say same_system: one component, or two in one system"`
	Protocols []string `json:"protocols,omitempty" required:"false" doc:"What the connection between the two carries: one or more protocols of the connection catalog, any of which will do. Needed for upstream and downstream, and left out for same_system"`
}

func (b correlationRelationshipBody) spec() storage.CorrelationRelationship {
	return storage.CorrelationRelationship{Side: b.Side, Protocols: b.Protocols}
}

// correlationPairBody is the one entry of each side of a rule that matched.
type correlationPairBody struct {
	Event        correlationPairEventBody `json:"event" doc:"The entry of the rule's event that matched"`
	RelatedEvent correlationPairEventBody `json:"related_event" doc:"The entry of the rule's related_event that matched"`
}

type correlationPairEventBody struct {
	SampleKey string `json:"sample_key" doc:"The property or metric the event's rule reads"`
}

// toPairBody is the pair, nil when it is not known.
func toPairBody(event, related string) *correlationPairBody {
	if event == "" || related == "" {
		return nil
	}
	return &correlationPairBody{Event: correlationPairEventBody{SampleKey: event}, RelatedEvent: correlationPairEventBody{SampleKey: related}}
}

// eventSpecs and relatedSpecs are a list of the body's as the gateway takes it,
// nil for one the body leaves out.
func eventSpecs(list []correlationEventBody) []storage.CorrelationEvent {
	if list == nil {
		return nil
	}
	out := make([]storage.CorrelationEvent, len(list))
	for i, b := range list {
		out[i] = b.spec()
	}
	return out
}

func relatedSpecs(list []correlationRelatedBody) []storage.CorrelationRelated {
	if list == nil {
		return nil
	}
	out := make([]storage.CorrelationRelated, len(list))
	for i, b := range list {
		out[i] = b.spec()
	}
	return out
}

type correlationRuleBody struct {
	ID           string                      `json:"id" doc:"The rule's uuid, the stable form of name"`
	Name         string                      `json:"name"`
	Label        string                      `json:"label,omitempty"`
	Description  string                      `json:"description,omitempty"`
	Event        []correlationEventBody      `json:"event" minItems:"1" nullable:"false" doc:"The events being explained: any one of them pairs with any one related_event. At least one; the order has no meaning"`
	RelatedEvent []correlationRelatedBody    `json:"related_event" minItems:"1" nullable:"false" doc:"The events that explain them: any one of them pairs with any one event. At least one; the order has no meaning"`
	Relationship correlationRelationshipBody `json:"relationship" doc:"What joins the two events' components"`
	TimeLimit    string                      `json:"time_limit" doc:"The longest time allowed between the two events, such as 10m0s"`
	When         string                      `json:"when,omitempty" doc:"An expression that narrows what the other fields picked: the rule fits only where it is true. It reads event and related_event (type, product, value[key] or value[key][instance], and has[key], whether it reported one) and relationship (protocol, event_port and related_event_port), for example event.value[\"battery-charge\"] < 0.1. Those values are the ones saved as each alarm opened. Each of the two also has component.upstream, what its component depends on, and component.downstream, what depends on it. Under each is what the relationship carries (power, or a protocol of the connection catalog; power is every power protocol of the connection catalog together): a list of components, one for each connection, with down, answers, has[key], and the same upstream and downstream once more. Two steps is the most. These lists are read as the rule is checked. A value that is missing, or an expression that fails, never fits"`
	Type         string                      `json:"type" doc:"What the rule says of the two events. caused_by: the related event caused the event, so the alarm is grouped under its cause, and whoever can open the root is told about it alone. related_to: the two are only linked and shown on each other; it groups nothing and holds back no notification"`
	CopyOf       string                      `json:"copy_of,omitempty" doc:"The rule that ships with Omniglass that this one was copied from, by name; absent for a rule written from nothing"`
	Enabled      bool                        `json:"enabled" doc:"Whether the rule is on. A change to it is for the alarms that open after it, unless its writer chose to include the open ones"`
	Namespace    string                      `json:"namespace" doc:"The namespace the row lives in: builtin for the platform's shipped rows, local for the operator's (ADR-0318). Its address is /<collection>/{namespace}/{name}"`
	Official     bool                        `json:"official" doc:"Shipped with Omniglass by the boot seed: only its enabled switch is the operator's, and it cannot be deleted"`
	CreatedAt    time.Time                   `json:"created_at"`
	UpdatedAt    time.Time                   `json:"updated_at"`
}

func toCorrelationRuleBody(r *storage.CorrelationRule) correlationRuleBody {
	event := make([]correlationEventBody, len(r.Event))
	for i, e := range r.Event {
		event[i] = correlationEventBody{SampleKey: e.SampleKey, EventType: e.EventType, SamePort: e.SamePort}
	}
	related := make([]correlationRelatedBody, len(r.Related))
	for i, x := range r.Related {
		related[i] = correlationRelatedBody{SampleKey: x.SampleKey, EventType: x.EventType, AlarmEffect: x.AlarmEffect, Caused: x.Caused, SamePort: x.SamePort}
	}
	return correlationRuleBody{ID: r.ID, Name: r.Name, Label: r.Label, Description: r.Description,
		Event: event, RelatedEvent: related,
		Relationship: correlationRelationshipBody{Side: r.Relationship.Side, Protocols: r.Relationship.Protocols},
		TimeLimit:    r.TimeLimit.String(), When: r.When, Type: r.Type, CopyOf: r.CopyOf, Enabled: r.Enabled, Official: r.Official, Namespace: catalogNamespaceOf(r.Official),
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt}
}

type listCorrelationRulesOutput struct {
	Body struct {
		CorrelationRules []correlationRuleBody `json:"correlation_rules"`
	}
}

type correlationRuleOutput struct{ Body correlationRuleBody }

type correlationRuleRefInput struct {
	Name string `path:"name" doc:"The rule's name or uuid"`
}

type createCorrelationRuleInput struct {
	Body struct {
		CatalogCreateNamespace
		Name         string                      `json:"name" minLength:"1" doc:"The rule's name (lowercase kebab)"`
		Label        string                      `json:"label,omitempty" required:"false" doc:"A human label"`
		Description  string                      `json:"description,omitempty" required:"false" doc:"What it says happened, and why"`
		Event        []correlationEventBody      `json:"event" minItems:"1" nullable:"false" doc:"The events being explained: any one of them pairs with any one related_event. At least one; the order has no meaning"`
		RelatedEvent []correlationRelatedBody    `json:"related_event" minItems:"1" nullable:"false" doc:"The events that explain them: any one of them pairs with any one event. At least one; the order has no meaning"`
		Relationship correlationRelationshipBody `json:"relationship,omitempty" required:"false" doc:"What joins the two events' components. A related_to rule may leave it out, which is side same_system"`
		TimeLimit    string                      `json:"time_limit" minLength:"1" doc:"The longest time allowed between the two events, from 1m to 168h, such as 10m. An event may also be noticed up to five minutes before its cause, and never more than this"`
		Type         string                      `json:"type" minLength:"1" doc:"What the rule says of the two events. caused_by: the related event caused the event, so the alarm is grouped under its cause, and whoever can open the root is told about it alone. related_to: the two are only linked and shown on each other; it groups nothing and holds back no notification"`
		CopyOf       string                      `json:"copy_of,omitempty" required:"false" doc:"The rule that ships with Omniglass that this one is copied from, by name. It is what turn_off_original switches off"`
		Enabled      bool                        `json:"enabled,omitempty" required:"false" doc:"Leave it out: a new rule starts off, and true is a 422. Preview it, then switch it on with an update"`
		When         string                      `json:"when,omitempty" required:"false" doc:"An expression that narrows what the other fields picked: the rule fits only where it is true. It reads event and related_event (type, product, value[key] or value[key][instance], and has[key], whether it reported one) and relationship (protocol, event_port and related_event_port), for example event.value[\"battery-charge\"] < 0.1. Those values are the ones saved as each alarm opened. Each of the two also has component.upstream, what its component depends on, and component.downstream, what depends on it. Under each is what the relationship carries (power, or a protocol of the connection catalog; power is every power protocol of the connection catalog together): a list of components, one for each connection, with down, answers, has[key], and the same upstream and downstream once more. Two steps is the most. These lists are read as the rule is checked. A value that is missing, or an expression that fails, never fits"`
	}
}

// CorrelationRuleChanges is what may change of a rule: what an update takes, and
// what a preview takes to show one. Exported so Huma lists an embedded copy's fields.
type CorrelationRuleChanges struct {
	Label        *string                      `json:"label,omitempty" required:"false" doc:"A human label (empty clears it)"`
	Description  *string                      `json:"description,omitempty" required:"false" doc:"What it says happened, and why"`
	Event        []correlationEventBody       `json:"event,omitempty" required:"false" minItems:"1" nullable:"false" doc:"The events being explained (replaces the whole list)"`
	RelatedEvent []correlationRelatedBody     `json:"related_event,omitempty" required:"false" minItems:"1" nullable:"false" doc:"The events that explain them (replaces the whole list)"`
	Relationship *correlationRelationshipBody `json:"relationship,omitempty" required:"false" doc:"What joins the two events' components (replaces it)"`
	TimeLimit    *string                      `json:"time_limit,omitempty" required:"false" doc:"The longest time allowed between the two events, from 1m to 168h, such as 10m"`
	Type         *string                      `json:"type,omitempty" required:"false" doc:"What the rule says of the two events. caused_by: the related event caused the event, so the alarm is grouped under its cause, and whoever can open the root is told about it alone. related_to: the two are only linked and shown on each other; it groups nothing and holds back no notification"`
	Enabled      *bool                        `json:"enabled,omitempty" required:"false" doc:"Whether the rule is on"`
	When         *string                      `json:"when,omitempty" required:"false" doc:"The expression that narrows what the other fields picked (empty clears it)"`
	// TurnOffOriginal is no field of the rule: it is the second half of switching a copy on.
	TurnOffOriginal bool `json:"turn_off_original,omitempty" required:"false" doc:"Also switch off the shipped rule this one was copied from (copy_of), in the same write, so that both are never on or off by a failure between two. It goes with a change that leaves this rule on, on a rule that is a copy (a 422 otherwise)"`
}

func (b CorrelationRuleChanges) patch() (storage.CorrelationRulePatch, error) {
	patch := storage.CorrelationRulePatch{Label: b.Label, Description: b.Description, When: b.When, Type: b.Type, Enabled: b.Enabled, TurnOffOriginal: b.TurnOffOriginal,
		Event: eventSpecs(b.Event), Related: relatedSpecs(b.RelatedEvent)}
	if b.Relationship != nil {
		patch.Relationship = new(b.Relationship.spec())
	}
	if b.TimeLimit != nil {
		limit, err := parseSustain("time_limit", *b.TimeLimit)
		if err != nil {
			return patch, err
		}
		patch.TimeLimit = &limit
	}
	return patch, nil
}

type updateCorrelationRuleInput struct {
	Name string `path:"name" doc:"The rule's name or uuid"`
	Body struct {
		CorrelationRuleChanges
		CorrelationIncludeBody
	}
}

// CorrelationIncludeBody is the choice every change to a rule offers: whether it
// takes in the alarms already open, which only somebody who has seen a preview
// makes. Exported as CorrelationRuleChanges is.
type CorrelationIncludeBody struct {
	IncludeOpenAlarms bool   `json:"include_open_alarms,omitempty" required:"false" doc:"Apply the change to the alarms already open too, as the preview listed. Left out, they stay exactly as they are, also when they are evaluated again. It needs preview, and the right to read every component"`
	Preview           string `json:"preview,omitempty" required:"false" doc:"With include_open_alarms, the preview field of the answer to :preview for this very change. When the open alarms have changed since, the change is refused with a 409: preview it again"`
}

func (b CorrelationIncludeBody) include(ctx context.Context, a *authenticator) (storage.CorrelationInclude, error) {
	switch {
	case b.IncludeOpenAlarms && b.Preview == "":
		return storage.CorrelationInclude{}, huma.Error422UnprocessableEntity("include_open_alarms needs the preview field of a preview of this change", &huma.ErrorDetail{Location: "body.preview", Message: "required with include_open_alarms"})
	case !b.IncludeOpenAlarms && b.Preview != "":
		return storage.CorrelationInclude{}, huma.Error422UnprocessableEntity("preview is read with include_open_alarms alone: set that too, or leave preview out", &huma.ErrorDetail{Location: "body.preview", Message: "read with include_open_alarms alone"})
	}
	return storage.CorrelationInclude{OpenAlarms: b.IncludeOpenAlarms, Preview: b.Preview, Read: a.scopeFor(ctx, "component", "read")}, nil
}

type deleteCorrelationRuleInput struct {
	Name              string `path:"name" doc:"The rule's name or uuid"`
	IncludeOpenAlarms bool   `query:"include_open_alarms" doc:"Apply the delete to the alarms already open too, as the preview listed. Left out, those the rule grouped stay grouped. It needs preview, and the right to read every component"`
	Preview           string `query:"preview" doc:"With include_open_alarms, the preview field of the answer to :preview for this delete"`
}

func registerCorrelationRuleRoutes(api huma.API, a *authenticator, gw storage.Gateway) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-correlation-rule",
		Method:      http.MethodGet,
		Path:        "/correlation-rules",
		Summary:     "List correlation rules",
		Description: "Lists every correlation rule, by name: which event can cause which, over what relationship, and within what time. Gated by rule:read.",
	}, "rule", "read"), func(ctx context.Context, _ *struct{}) (*listCorrelationRulesOutput, error) {
		rs, err := gw.ListCorrelationRules(ctx)
		if err != nil {
			return nil, mapCorrelationRuleErr(err)
		}
		out := &listCorrelationRulesOutput{}
		out.Body.CorrelationRules = make([]correlationRuleBody, 0, len(rs))
		for i := range rs {
			out.Body.CorrelationRules = append(out.Body.CorrelationRules, toCorrelationRuleBody(&rs[i]))
		}
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "get-correlation-rule",
		Method:      http.MethodGet,
		Path:        "/correlation-rules/{namespace}/{name}",
		Summary:     "Get a correlation rule",
		Description: "Returns one correlation rule by name or uuid. Gated by rule:read.",
	}, "rule", "read"), func(ctx context.Context, in *correlationRuleRefInput) (*correlationRuleOutput, error) {
		r, err := gw.GetCorrelationRule(ctx, in.Name)
		if err != nil {
			return nil, mapCorrelationRuleErr(err)
		}
		return &correlationRuleOutput{Body: toCorrelationRuleBody(r)}, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID:   "create-correlation-rule",
		Method:        http.MethodPost,
		Path:          "/correlation-rules",
		DefaultStatus: http.StatusCreated,
		Summary:       "Create a correlation rule",
		Description:   "Adds a rule that says one event caused another, on a component joined to its own by a connection. When both events opened alarms the two are grouped, and whoever can open the root is told about it alone. It starts off: preview it, then switch it on. An unknown value or protocol, a when that does not compile or that reads a value reported by several parts without naming one, or a key nothing reads yet, is a 422; a taken name a 409. Audited. Gated by rule:create on an all-scope grant: one list serves the whole platform.",
	}, "rule", "create"), func(ctx context.Context, in *createCorrelationRuleInput) (*correlationRuleOutput, error) {
		limit, err := parseSustain("time_limit", in.Body.TimeLimit)
		if err != nil {
			return nil, err
		}
		r, err := gw.CreateCorrelationRule(ctx, actorID(ctx), storage.CorrelationRuleSpec{
			Name: in.Body.Name, Label: in.Body.Label, Description: in.Body.Description,
			Event: eventSpecs(in.Body.Event), Related: relatedSpecs(in.Body.RelatedEvent), Relationship: in.Body.Relationship.spec(),
			TimeLimit: limit, When: in.Body.When, Type: in.Body.Type, Enabled: in.Body.Enabled, CopyOf: in.Body.CopyOf,
		}, a.scopeFor(ctx, "rule", "create"), a.scopeFor(ctx, "component", "read"))
		if err != nil {
			return nil, mapCorrelationRuleErr(err)
		}
		return &correlationRuleOutput{Body: toCorrelationRuleBody(r)}, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "update-correlation-rule",
		Method:      http.MethodPatch,
		Path:        "/correlation-rules/{namespace}/{name}",
		Summary:     "Update a correlation rule",
		Description: "Patches a rule (an absent field is unchanged; event, related_event and relationship are replaced whole). Every change is for the alarms that open after it: those already open stay as they are, also when they are evaluated again. With include_open_alarms and the preview field of a preview of the same change, it is applied to them too, exactly as previewed or not at all (a 409 when they have changed since); that needs component:read on every component (a 403). A shipped (official) rule takes only enabled; anything else is a 409. Audited. Gated by rule:update on an all-scope grant.",
	}, "rule", "update"), func(ctx context.Context, in *updateCorrelationRuleInput) (*correlationRuleOutput, error) {
		include, err := in.Body.include(ctx, a)
		if err != nil {
			return nil, err
		}
		patch, err := in.Body.patch()
		if err != nil {
			return nil, err
		}
		r, err := gw.UpdateCorrelationRule(ctx, actorID(ctx), in.Name, patch, include, a.scopeFor(ctx, "rule", "update"))
		if err != nil {
			return nil, mapCorrelationRuleErr(err)
		}
		return &correlationRuleOutput{Body: toCorrelationRuleBody(r)}, nil
	})

	huma.Register(api, a.gated(removes(removalHard, huma.Operation{
		OperationID:   "delete-correlation-rule",
		Method:        http.MethodDelete,
		Path:          "/correlation-rules/{namespace}/{name}",
		DefaultStatus: http.StatusNoContent,
		Summary:       "Delete a correlation rule",
		Description:   "Removes a rule. An alarm it linked keeps its cause and root, also when it is evaluated again, and no longer names the rule. With include_open_alarms and the preview field of a preview of this delete, the open alarms are evaluated without the rule, exactly as previewed or not at all (a 409 when they have changed since); that needs component:read on every component (a 403). A shipped (official) rule is a 409: disable it instead. Audited. Gated by rule:delete on an all-scope grant.",
	}), "rule", "delete"), func(ctx context.Context, in *deleteCorrelationRuleInput) (*struct{}, error) {
		include, err := CorrelationIncludeBody{IncludeOpenAlarms: in.IncludeOpenAlarms, Preview: in.Preview}.include(ctx, a)
		if err != nil {
			return nil, err
		}
		if err := gw.DeleteCorrelationRule(ctx, actorID(ctx), in.Name, include, a.scopeFor(ctx, "rule", "delete")); err != nil {
			return nil, mapCorrelationRuleErr(err)
		}
		return nil, nil
	})
}

func mapCorrelationRuleErr(err error) error {
	if refErr, ok := mapRefErr(err); ok {
		return refErr
	}
	switch {
	case errors.Is(err, storage.ErrCorrelationRuleNotFound):
		return huma.Error404NotFound("correlation rule not found")
	case errors.Is(err, storage.ErrCorrelationRuleExists):
		return huma.Error409Conflict("a correlation rule with this name already exists")
	case errors.Is(err, storage.ErrCorrelationRuleOfficial):
		return huma.Error409Conflict("a shipped correlation rule is read-only but for its enabled switch, and cannot be deleted; disable it instead")
	case errors.Is(err, storage.ErrCorrelationRuleForbidden):
		return huma.Error403Forbidden("writing a correlation rule needs an all-scope grant: one list serves the whole platform")
	case errors.Is(err, storage.ErrCorrelationRuleWholeFleet):
		return huma.Error403Forbidden("including the open alarms needs the right to read every component: the change can move alarms anywhere. Leave include_open_alarms out to change the rule for new alarms alone")
	case errors.Is(err, storage.ErrCorrelationRulePreview):
		return huma.Error409Conflict("the open alarms are not as they were when this change was previewed, or it is another change. Nothing was changed: preview it again")
	case errors.Is(err, storage.ErrCorrelationRuleInvalid):
		return huma.Error422UnprocessableEntity(strings.TrimPrefix(err.Error(), "storage: correlation rule is invalid: "))
	}
	return mapTypeErr(err, "correlation rule")
}

// correlationVerdictBody is what one rule says of an alarm nothing caused.
type correlationVerdictBody struct {
	Rule         string                 `json:"rule" doc:"The correlation rule, by name"`
	RuleLabel    string                 `json:"rule_label,omitempty" doc:"The rule's label"`
	RuleID       string                 `json:"rule_id" doc:"The rule's uuid"`
	Failed       string                 `json:"failed,omitempty" enum:"off,newer,event,relationship,related_event,alarm_effect,caused,same_port,time_limit,loop,when" doc:"The first thing that did not fit, checked in this order. off: the rule is switched off. newer: the rule was switched on, or changed, after the alarm opened. event: the alarm is about another event. relationship: no such connection joins its component to another on the side the rule names. related_event: no such alarm is open there. alarm_effect: the alarm there does less to its component. caused: the alarm there has no cause of its own, or its cause is a power feed that failed while another feed of its component shows no outage. same_port: it is about another port, or a port is not known. time_limit: the two events are too far apart. loop: this alarm is what caused that one. when: the rule's expression is not true, reads a value that was not saved, or failed. Absent when all of it fits, as far as the caller may read, so the rule links the alarm if it is evaluated again"`
	Relationship *alarmRelationshipBody `json:"relationship,omitempty" doc:"The relationship the rule came closest along; absent when it found none"`
	AlarmID      string                 `json:"alarm_id,omitempty" doc:"The related alarm the rule found there; absent when it found none"`
	Pair         *correlationPairBody   `json:"pair,omitempty" doc:"The entry of each side of the rule that found that alarm; absent when the rule found none"`
}

type alarmCorrelationOutput struct {
	Body struct {
		Component string                   `json:"component"`
		AlarmID   string                   `json:"alarm_id"`
		Caused    bool                     `json:"caused" doc:"Whether another alarm caused this one now"`
		Cause     *alarmCauseBody          `json:"cause,omitempty" doc:"Why it is grouped: its direct cause, the rule that linked it and the relationship. On an alarm that stands on its own again, what once caused it"`
		RootAlarm *alarmRootBody           `json:"root_alarm,omitempty" doc:"The root it is grouped under, as the alarm's own read names it"`
		Rules     []correlationVerdictBody `json:"rules" doc:"Why it is not grouped: each correlation rule, by name, and the first thing that did not fit. Evaluated now, from the components the caller may read alone. Empty for a caused alarm and for a cleared one"`
	}
}

// registerAlarmCorrelationRoute wires the read that says why an alarm is
// grouped, or why it is not (#4174). Gated as the alarm's timeline is.
func registerAlarmCorrelationRoute(api huma.API, a *authenticator, gw storage.Gateway) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "get-component-alarm-correlation",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/components/{name}/alarms/{id}:correlation",
		Summary:     "Read why an alarm is grouped, or why it is not",
		Description: "For an alarm another caused: its direct cause, the correlation rule that linked the two and the relationship it went through. For an open alarm that stands alone: each correlation rule and the first thing about it that did not fit, evaluated now. A component the caller may not read is left out before the rules are asked, so a rule whose only fit is on one reads as finding no relationship. Gated by alarm:read; a component outside the caller's component read scope, and an alarm not on the component, are a non-disclosing 404.",
	}, "alarm", "read"), func(ctx context.Context, in *clearAlarmInput) (*alarmCorrelationOutput, error) {
		compID, err := requireComponentInScope(ctx, a, gw, in.Name, "read")
		if err != nil {
			return nil, err
		}
		al, verdicts, err := gw.ExplainAlarm(ctx, compID, in.ID, a.scopeFor(ctx, "component", "read"))
		if err != nil {
			return nil, mapAlarmErr(err)
		}
		b, err := a.alarmOut(ctx, gw, al)
		if err != nil {
			return nil, err
		}
		out := &alarmCorrelationOutput{}
		out.Body.Component, out.Body.AlarmID = in.Name, al.ID
		out.Body.Caused, out.Body.Cause, out.Body.RootAlarm = b.Body.Caused, b.Body.Cause, b.Body.RootAlarm
		out.Body.Rules = make([]correlationVerdictBody, 0, len(verdicts))
		for _, v := range verdicts {
			x := correlationVerdictBody{Rule: v.RuleName, RuleLabel: v.RuleLabel, RuleID: v.RuleID, Failed: string(v.Failed), AlarmID: v.AlarmID,
				Pair: toPairBody(v.EventKey, v.RelatedKey)}
			if v.UpstreamID != "" {
				x.Relationship = &alarmRelationshipBody{NameRef: NameRef{Name: v.UpstreamName, Label: v.UpstreamLabel}, ID: v.UpstreamID, Protocol: v.Protocol, Port: v.Port}
			}
			out.Body.Rules = append(out.Body.Rules, x)
		}
		return out, nil
	})
}
