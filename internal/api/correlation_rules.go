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

// correlationEventBody names an event by the value its event rule reads. The
// key a rule may not name yet is read here so that the refusal can say so.
type correlationEventBody struct {
	SampleKey string `json:"sample_key,omitempty" required:"false" doc:"The property or metric the event's rule reads"`
	EventType string `json:"event_type,omitempty" required:"false" hidden:"true"`
}

func (b correlationEventBody) spec() storage.CorrelationEvent {
	return storage.CorrelationEvent{SampleKey: b.SampleKey, EventType: b.EventType}
}

type correlationRelatedBody struct {
	SampleKey   string `json:"sample_key,omitempty" required:"false" doc:"The property or metric the related event's rule reads"`
	EventType   string `json:"event_type,omitempty" required:"false" hidden:"true"`
	AlarmEffect string `json:"alarm_effect,omitempty" required:"false" doc:"What the related event's alarm does to its component: outage or degraded, as its severity level says; absent for either"`
	Caused      *bool  `json:"caused,omitempty" required:"false" doc:"That the related event's alarm must itself have a cause, and one that is not the alarm being explained. Side downstream needs it and side upstream refuses it"`
}

func (b correlationRelatedBody) spec() storage.CorrelationRelated {
	return storage.CorrelationRelated{CorrelationEvent: storage.CorrelationEvent{SampleKey: b.SampleKey, EventType: b.EventType}, AlarmEffect: b.AlarmEffect, Caused: b.Caused}
}

type correlationRelationshipBody struct {
	Side      string   `json:"side" doc:"Where the related event's component is from the event's: upstream, a component the event's depends on, or downstream, a component that depends on it. Downstream needs related_event.caused and same_port"`
	Protocols []string `json:"protocols" doc:"What the connection between the two carries: one or more protocols of the connection catalog, any of which will do"`
	SamePort  bool     `json:"same_port,omitempty" required:"false" doc:"Whether the alarm on the component depended on must be about the very port the connection comes from: the related event's on side upstream, the event's on side downstream. It never fits when either port is not known"`
}

func (b correlationRelationshipBody) spec() storage.CorrelationRelationship {
	return storage.CorrelationRelationship{Side: b.Side, Protocols: b.Protocols, SamePort: b.SamePort}
}

type correlationRuleBody struct {
	ID           string                      `json:"id" doc:"The rule's uuid, the stable form of name"`
	Name         string                      `json:"name"`
	Label        string                      `json:"label,omitempty"`
	Description  string                      `json:"description,omitempty"`
	Event        correlationEventBody        `json:"event" doc:"The event being explained"`
	RelatedEvent correlationRelatedBody      `json:"related_event" doc:"The event that explains it"`
	Relationship correlationRelationshipBody `json:"relationship" doc:"What joins the two events' components"`
	TimeLimit    string                      `json:"time_limit" doc:"The longest time allowed between the two events, such as 10m0s"`
	Cause        bool                        `json:"cause" doc:"Whether the related event caused the event: the alarms are grouped, and whoever can open the root is told about it alone"`
	Enabled      bool                        `json:"enabled" doc:"Whether the rule is on. Switching it changes no open alarm at once: each is evaluated by the rules there are when it is next evaluated"`
	Namespace    string                      `json:"namespace" doc:"The namespace the row lives in: builtin for the platform's shipped rows, local for the operator's (ADR-0318). Its address is /<collection>/{namespace}/{name}"`
	Official     bool                        `json:"official" doc:"Shipped with Omniglass by the boot seed: only its enabled switch is the operator's, and it cannot be deleted"`
	CreatedAt    time.Time                   `json:"created_at"`
	UpdatedAt    time.Time                   `json:"updated_at"`
}

func toCorrelationRuleBody(r *storage.CorrelationRule) correlationRuleBody {
	return correlationRuleBody{ID: r.ID, Name: r.Name, Label: r.Label, Description: r.Description,
		Event:        correlationEventBody{SampleKey: r.Event.SampleKey},
		RelatedEvent: correlationRelatedBody{SampleKey: r.Related.SampleKey, AlarmEffect: r.Related.AlarmEffect, Caused: r.Related.Caused},
		Relationship: correlationRelationshipBody{Side: r.Relationship.Side, Protocols: r.Relationship.Protocols, SamePort: r.Relationship.SamePort},
		TimeLimit:    r.TimeLimit.String(), Cause: r.Cause, Enabled: r.Enabled, Official: r.Official, Namespace: catalogNamespaceOf(r.Official),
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
		Event        correlationEventBody        `json:"event" doc:"The event being explained"`
		RelatedEvent correlationRelatedBody      `json:"related_event" doc:"The event that explains it"`
		Relationship correlationRelationshipBody `json:"relationship" doc:"What joins the two events' components"`
		TimeLimit    string                      `json:"time_limit" minLength:"1" doc:"The longest time allowed between the two events, from 1m to 168h, such as 10m. An event may also be noticed up to five minutes before its cause, and never more than this"`
		Cause        bool                        `json:"cause" doc:"That the related event caused the event. Must be true"`
		Enabled      bool                        `json:"enabled,omitempty" required:"false" doc:"Whether the rule is on (default false)"`
		When         string                      `json:"when,omitempty" required:"false" hidden:"true"`
	}
}

type updateCorrelationRuleInput struct {
	Name string `path:"name" doc:"The rule's name or uuid"`
	Body struct {
		Label        *string                      `json:"label,omitempty" required:"false" doc:"A human label (empty clears it)"`
		Description  *string                      `json:"description,omitempty" required:"false" doc:"What it says happened, and why"`
		Event        *correlationEventBody        `json:"event,omitempty" required:"false" doc:"The event being explained (replaces it)"`
		RelatedEvent *correlationRelatedBody      `json:"related_event,omitempty" required:"false" doc:"The event that explains it (replaces it)"`
		Relationship *correlationRelationshipBody `json:"relationship,omitempty" required:"false" doc:"What joins the two events' components (replaces it)"`
		TimeLimit    *string                      `json:"time_limit,omitempty" required:"false" doc:"The longest time allowed between the two events, from 1m to 168h, such as 10m"`
		Cause        *bool                        `json:"cause,omitempty" required:"false" doc:"That the related event caused the event. Must be true"`
		Enabled      *bool                        `json:"enabled,omitempty" required:"false" doc:"Whether the rule is on. Switching it changes no open alarm at once"`
		When         string                       `json:"when,omitempty" required:"false" hidden:"true"`
	}
}

// refuseWhen refuses the key a correlation rule does not read yet: one that was
// taken and ignored would link alarms its writer meant to keep apart.
func refuseWhen(when string) error {
	if when != "" {
		return huma.Error422UnprocessableEntity("when is not read yet: leave it out", &huma.ErrorDetail{Location: "body.when", Message: "not read yet"})
	}
	return nil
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
		Description:   "Adds a rule that says one event caused another, on a component joined to its own by a connection. When both events opened alarms the two are grouped, and whoever can open the root is told about it alone. It is off until enabled. An unknown value or protocol, or a key nothing reads yet, is a 422; a taken name a 409. Audited. Gated by rule:create on an all-scope grant: one list serves the whole platform.",
	}, "rule", "create"), func(ctx context.Context, in *createCorrelationRuleInput) (*correlationRuleOutput, error) {
		if err := refuseWhen(in.Body.When); err != nil {
			return nil, err
		}
		limit, err := parseSustain("time_limit", in.Body.TimeLimit)
		if err != nil {
			return nil, err
		}
		r, err := gw.CreateCorrelationRule(ctx, actorID(ctx), storage.CorrelationRuleSpec{
			Name: in.Body.Name, Label: in.Body.Label, Description: in.Body.Description,
			Event: in.Body.Event.spec(), Related: in.Body.RelatedEvent.spec(), Relationship: in.Body.Relationship.spec(),
			TimeLimit: limit, Cause: in.Body.Cause, Enabled: in.Body.Enabled,
		}, a.scopeFor(ctx, "rule", "create"))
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
		Description: "Patches a rule (an absent field is unchanged; event, related_event and relationship are replaced whole). It moves no open alarm at once: each is evaluated by the rules there are when it is next evaluated. A shipped (official) rule takes only enabled; anything else is a 409. Audited. Gated by rule:update on an all-scope grant.",
	}, "rule", "update"), func(ctx context.Context, in *updateCorrelationRuleInput) (*correlationRuleOutput, error) {
		if err := refuseWhen(in.Body.When); err != nil {
			return nil, err
		}
		patch := storage.CorrelationRulePatch{Label: in.Body.Label, Description: in.Body.Description, Cause: in.Body.Cause, Enabled: in.Body.Enabled}
		if in.Body.Event != nil {
			patch.Event = new(in.Body.Event.spec())
		}
		if in.Body.RelatedEvent != nil {
			patch.Related = new(in.Body.RelatedEvent.spec())
		}
		if in.Body.Relationship != nil {
			patch.Relationship = new(in.Body.Relationship.spec())
		}
		if in.Body.TimeLimit != nil {
			limit, err := parseSustain("time_limit", *in.Body.TimeLimit)
			if err != nil {
				return nil, err
			}
			patch.TimeLimit = &limit
		}
		r, err := gw.UpdateCorrelationRule(ctx, actorID(ctx), in.Name, patch, a.scopeFor(ctx, "rule", "update"))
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
		Description:   "Removes a rule. An alarm it linked keeps its cause and no longer names the rule. A shipped (official) rule is a 409: disable it instead. Audited. Gated by rule:delete on an all-scope grant.",
	}), "rule", "delete"), func(ctx context.Context, in *correlationRuleRefInput) (*struct{}, error) {
		if err := gw.DeleteCorrelationRule(ctx, actorID(ctx), in.Name, a.scopeFor(ctx, "rule", "delete")); err != nil {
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
	Failed       string                 `json:"failed,omitempty" enum:"off,event,relationship,related_event,alarm_effect,caused,same_port,time_limit,loop" doc:"The first thing that did not fit, checked in this order. off: the rule is switched off. event: the alarm is about another event. relationship: no such connection joins its component to another on the side the rule names. related_event: no such alarm is open there. alarm_effect: the alarm there does less to its component. caused: the alarm there has no cause of its own, or its cause is a power feed that failed while another feed of its component shows no outage. same_port: it is about another port, or a port is not known. time_limit: the two events are too far apart. loop: this alarm is what caused that one. Absent when all of it fits, as far as the caller may read, so the rule links the alarm if it is evaluated again"`
	Relationship *alarmRelationshipBody `json:"relationship,omitempty" doc:"The relationship the rule came closest along; absent when it found none"`
	AlarmID      string                 `json:"alarm_id,omitempty" doc:"The related alarm the rule found there; absent when it found none"`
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
			x := correlationVerdictBody{Rule: v.RuleName, RuleLabel: v.RuleLabel, RuleID: v.RuleID, Failed: string(v.Failed), AlarmID: v.AlarmID}
			if v.UpstreamID != "" {
				x.Relationship = &alarmRelationshipBody{NameRef: NameRef{Name: v.UpstreamName, Label: v.UpstreamLabel}, ID: v.UpstreamID, Protocol: v.Protocol, Port: v.Port}
			}
			out.Body.Rules = append(out.Body.Rules, x)
		}
		return out, nil
	})
}
