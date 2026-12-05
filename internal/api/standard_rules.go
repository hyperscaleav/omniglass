package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/hyperscaleav/omniglass/internal/expression"
	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// Standard rules (#3205, ADR-3200): a standard's evaluations over its slots
// together. They are the standard's catalog data, read at standard:read and
// authored at standard:update (the architect's default of 2026-12-05: no
// permission of their own); a preview against a system also needs the
// system in the caller's system:read, and names its members only within
// component:read.

type standardRuleReadBody struct {
	Slot string `json:"slot" doc:"The slot it reads"`
	Key  string `json:"key" doc:"The property it reads there, by its exact name"`
}

type standardRuleBody struct {
	Name          string                 `json:"name" doc:"The rule's name within its standard"`
	Standard      string                 `json:"standard" doc:"The standard it belongs to, by name"`
	Label         string                 `json:"label,omitempty"`
	Description   string                 `json:"description,omitempty"`
	FireCriteria  string                 `json:"fire_criteria" doc:"When the rule fires: an expression over the standard's slots, reading slot.<name>[\"<key>\"] (a member's current value, by the property's exact name), slot.<name>[\"<key>\"][<instance>] (one instance of it), and slot.<name>.expected_input, .route_instance and .member"`
	ClearCriteria string                 `json:"clear_criteria,omitempty" doc:"When a firing rule clears; absent clears on the negation of fire. A rule that gates on what the room's schedule moves (power, occupancy) clears on the fault's own reading, so the alarm holds when the gate falls"`
	FireSustain   int                    `json:"fire_sustain_seconds" doc:"How long fire must hold before the alarm raises"`
	ClearSustain  int                    `json:"clear_sustain_seconds" doc:"How long clear must hold before the alarm clears"`
	Severity      string                 `json:"severity" doc:"The severity level the system's alarm is raised at, by name; its health effect moves the system"`
	Message       string                 `json:"message,omitempty" doc:"The alarm's message; the rule's label or name when empty"`
	Enabled       bool                   `json:"enabled"`
	Explains      []string               `json:"explains" doc:"The rules of this standard whose alarms this rule's alarm explains on a slot and member both name: a routing mismatch explains the no-picture it causes, so the no-picture alarm is its consequence, its notifications suppressed while it is one"`
	Reads         []standardRuleReadBody `json:"reads" doc:"The keys the rule reads on each slot, derived from its criteria: a member's sample of one of them evaluates the rule on its system"`
	CompileError  string                 `json:"compile_error,omitempty" doc:"Why the rule no longer compiles against its standard as it stands (a slot withdrawn, a key retired); absent when it does. While present the rule evaluates nothing, and it can still be disabled or deleted"`
	CreatedAt     time.Time              `json:"created_at"`
	UpdatedAt     time.Time              `json:"updated_at"`
}

func toStandardRuleBody(r *storage.StandardRule) standardRuleBody {
	reads := make([]standardRuleReadBody, 0, len(r.Reads))
	for _, x := range r.Reads {
		reads = append(reads, standardRuleReadBody{Slot: x.Slot, Key: x.Key})
	}
	return standardRuleBody{Name: r.Name, Standard: r.Standard, Label: r.Label, Description: r.Description,
		FireCriteria: r.FireCriteria, ClearCriteria: r.ClearCriteria, FireSustain: int(r.FireSustain / time.Second),
		ClearSustain: int(r.ClearSustain / time.Second), Severity: r.Severity, Message: r.Message, Enabled: r.Enabled, Explains: explainsOr(r.Explains),
		Reads: reads, CompileError: r.CompileError, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt}
}

// StandardRuleSpecBody is the rule spec create and update share. It is
// exported because Huma leaves an unexported embedded struct's fields out of
// the generated schema, which then refuses them as unknown properties.
type StandardRuleSpecBody struct {
	Label         *string  `json:"label,omitempty" doc:"The rule's label"`
	Description   *string  `json:"description,omitempty" doc:"What the rule says about a room, in a sentence"`
	FireCriteria  *string  `json:"fire_criteria,omitempty" doc:"When the rule fires (required on create): an expression over the standard's slots. A slot or key the standard and the catalog do not hold is refused, naming the line and column"`
	ClearCriteria *string  `json:"clear_criteria,omitempty" doc:"When a firing rule clears; empty clears on the negation of fire"`
	FireSustain   *int     `json:"fire_sustain_seconds,omitempty" minimum:"0" doc:"How long fire must hold before the alarm raises; 0 on create"`
	ClearSustain  *int     `json:"clear_sustain_seconds,omitempty" minimum:"0" doc:"How long clear must hold before the alarm clears; 0 on create"`
	Severity      *string  `json:"severity,omitempty" doc:"The severity level the alarm is raised at, by name (required on create)"`
	Message       *string  `json:"message,omitempty" doc:"The alarm's message"`
	Enabled       *bool    `json:"enabled,omitempty" doc:"Whether the rule evaluates; true on create. Disabling it clears its open alarms"`
	Explains      []string `json:"explains,omitempty" doc:"The rules of this standard (by name) whose alarms this rule's alarm explains on a slot and member both name; replaces the list when given. A name that is not another rule of the standard is a 422"`
}

func explainsOr(e []string) []string {
	if e == nil {
		return []string{}
	}
	return e
}

func (b StandardRuleSpecBody) spec(name string) storage.StandardRuleSpec {
	sec := func(v *int) *time.Duration {
		if v == nil {
			return nil
		}
		d := time.Duration(*v) * time.Second
		return &d
	}
	return storage.StandardRuleSpec{Name: name, Label: b.Label, Description: b.Description, FireCriteria: b.FireCriteria,
		ClearCriteria: b.ClearCriteria, FireSustain: sec(b.FireSustain), ClearSustain: sec(b.ClearSustain),
		Severity: b.Severity, Message: b.Message, Enabled: b.Enabled, Explains: b.Explains}
}

type standardRulePathInput struct {
	ID   string `path:"id" doc:"The standard, by name or uuid" example:"medium-classroom"`
	Rule string `path:"rule" doc:"The rule's name within the standard"`
}

type createStandardRuleInput struct {
	ID   string `path:"id" doc:"The standard, by name or uuid" example:"medium-classroom"`
	Body struct {
		Name string `json:"name" doc:"The rule's name within the standard"`
		StandardRuleSpecBody
	}
}

type updateStandardRuleInput struct {
	ID   string `path:"id" doc:"The standard, by name or uuid" example:"medium-classroom"`
	Rule string `path:"rule" doc:"The rule's name within the standard"`
	Body struct {
		Name string `json:"name,omitempty" doc:"A new name for the rule"`
		StandardRuleSpecBody
	}
}

type standardRuleOutput struct {
	Body standardRuleBody
}

type listStandardRulesOutput struct {
	Body struct {
		Rules []standardRuleBody `json:"rules"`
	}
}

type previewStandardRulesInput struct {
	ID   string `path:"id" doc:"The standard, by name or uuid" example:"medium-classroom"`
	Body struct {
		System        string  `json:"system" doc:"The conforming system to evaluate against, by name or dotted address"`
		Rule          string  `json:"rule,omitempty" doc:"One saved rule to preview, by name; absent previews every rule, or the draft when fire_criteria is given"`
		FireCriteria  *string `json:"fire_criteria,omitempty" doc:"A draft rule's fire criteria, previewed unsaved"`
		ClearCriteria *string `json:"clear_criteria,omitempty" doc:"A draft rule's clear criteria"`
	}
}

type standardRuleSlotReadingBody struct {
	Slot          string                       `json:"slot"`
	Component     string                       `json:"component,omitempty" doc:"The member the binding evaluates, by name; absent when the slot has none, or when the caller may not read it (and then nothing it reports is shown)"`
	ComponentID   string                       `json:"component_id,omitempty"`
	ExpectedInput string                       `json:"expected_input,omitempty"`
	RouteInstance string                       `json:"route_instance,omitempty"`
	Values        map[string]string            `json:"values,omitempty" doc:"The member's current value of each key the rule reads as one value"`
	Instances     map[string]map[string]string `json:"instances,omitempty" doc:"The member's current values of each key the rule reads by instance, by instance"`
}

type standardRuleBindingBody struct {
	Slots   []standardRuleSlotReadingBody `json:"slots"`
	Applies bool                          `json:"applies" doc:"Whether the rule applies to this binding: a slot it reads with no member, or on the choice not taken, a declaration it reads left unset, or a key the member has not reported makes it neither fire nor clear"`
	Missing string                        `json:"missing,omitempty" doc:"Why it does not apply"`
	Would   string                        `json:"would" enum:"fire,clear,hold" doc:"What the rule would do on this reading"`
	Error   string                        `json:"error,omitempty"`
}

type standardRulePreviewBody struct {
	Rule     string                    `json:"rule"`
	Error    string                    `json:"error,omitempty" doc:"Why a saved rule does not compile against the standard as it stands"`
	Bindings []standardRuleBindingBody `json:"bindings" doc:"One per member of a multi-member slot the rule reads"`
}

type previewStandardRulesOutput struct {
	Body struct {
		System string                    `json:"system"`
		Rules  []standardRulePreviewBody `json:"rules"`
	}
}

func registerStandardRuleRoutes(api huma.API, a *authenticator, gw storage.Gateway) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-standard-rules",
		Method:      http.MethodGet,
		Path:        "/standards/{namespace}/{id}/rules",
		Summary:     "List a standard's rules",
		Description: "The rules this standard declares over its slots, by name, each with the keys it reads on each slot. A rule evaluates every conforming system's slots together and raises its alarm on the system. An unknown standard is a 404. Gated by standard:read.",
	}, "standard", "read"), func(ctx context.Context, in *standardPathInput) (*listStandardRulesOutput, error) {
		rs, err := gw.ListStandardRules(ctx, in.ID)
		if err != nil {
			return nil, mapStandardRuleErr(err)
		}
		out := &listStandardRulesOutput{}
		out.Body.Rules = make([]standardRuleBody, 0, len(rs))
		for i := range rs {
			out.Body.Rules = append(out.Body.Rules, toStandardRuleBody(&rs[i]))
		}
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "get-standard-rule",
		Method:      http.MethodGet,
		Path:        "/standards/{namespace}/{id}/rules/{rule}",
		Summary:     "Read a standard rule",
		Description: "One rule of a standard, by name. Gated by standard:read.",
	}, "standard", "read"), func(ctx context.Context, in *standardRulePathInput) (*standardRuleOutput, error) {
		r, err := gw.GetStandardRule(ctx, in.ID, in.Rule)
		if err != nil {
			return nil, mapStandardRuleErr(err)
		}
		return &standardRuleOutput{Body: toStandardRuleBody(r)}, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID:   "create-standard-rule",
		Method:        http.MethodPost,
		Path:          "/standards/{namespace}/{id}/rules",
		DefaultStatus: http.StatusCreated,
		Summary:       "Declare a rule on a standard",
		Description:   "Declares a evaluation over the standard's slots together, compiled at save against an environment generated from the standard: slot.<name>[\"<key>\"] reads a member's current value of a property by its exact name, slot.<name>[\"<key>\"][<instance>] one instance of it, and slot.<name>.expected_input, .route_instance and .member the slot's declarations. A slot the standard does not declare, a key the catalog does not hold, or an expression that does not compile is a 422 naming the field, line and column. Every conforming system is evaluated at once, and the alarm it raises is the system's. Gated by standard:update.",
	}, "standard", "update"), func(ctx context.Context, in *createStandardRuleInput) (*standardRuleOutput, error) {
		r, err := gw.CreateStandardRule(ctx, actorID(ctx), in.ID, in.Body.spec(in.Body.Name))
		if err != nil {
			return nil, mapStandardRuleErr(err)
		}
		return &standardRuleOutput{Body: toStandardRuleBody(r)}, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "update-standard-rule",
		Method:      http.MethodPatch,
		Path:        "/standards/{namespace}/{id}/rules/{rule}",
		Summary:     "Revise a standard rule",
		Description: "Changes the fields the body carries. A changed criteria, severity or sustain closes the alarms the rule raised before (reason: rule) and evaluates every conforming system again; disabling it closes them too. Refused as create is, naming the field, line and column. Gated by standard:update.",
	}, "standard", "update"), func(ctx context.Context, in *updateStandardRuleInput) (*standardRuleOutput, error) {
		r, err := gw.UpdateStandardRule(ctx, actorID(ctx), in.ID, in.Rule, in.Body.spec(in.Body.Name))
		if err != nil {
			return nil, mapStandardRuleErr(err)
		}
		return &standardRuleOutput{Body: toStandardRuleBody(r)}, nil
	})

	huma.Register(api, a.gated(removes(removalHard, huma.Operation{
		OperationID:   "delete-standard-rule",
		Method:        http.MethodDelete,
		Path:          "/standards/{namespace}/{id}/rules/{rule}",
		DefaultStatus: http.StatusNoContent,
		Summary:       "Withdraw a standard rule",
		Description:   "Removes the rule, clearing the alarms it raised first (reason: rule). Gated by standard:update, as authoring is.",
	}), "standard", "update"), func(ctx context.Context, in *standardRulePathInput) (*struct{}, error) {
		if err := gw.DeleteStandardRule(ctx, actorID(ctx), in.ID, in.Rule); err != nil {
			return nil, mapStandardRuleErr(err)
		}
		return nil, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "preview-standard-rules",
		Method:      http.MethodPost,
		Path:        "/standards/{namespace}/{id}/rules:preview",
		Summary:     "Preview a standard's rules against a system",
		Description: "Evaluates the standard's rules (one by name, or an unsaved draft) against a conforming system as it reads now, writing nothing: for each binding (one per member of a multi-member slot), what each read slot's member reports, whether the rule applies and whether it would fire, clear or hold. The system must be in the caller's system:read (else a 404) and conform to the standard (else a 422); a member outside component:read is not named, nor anything it reports, and a binding holding one is not evaluated for the caller (applies false, would hold, the same reason whatever the member reports), so a draft over its keys reads nothing back. A draft that does not compile is a 422 naming the field, line and column. Gated by standard:read.",
	}, "standard", "read"), func(ctx context.Context, in *previewStandardRulesInput) (*previewStandardRulesOutput, error) {
		var draft *storage.StandardRuleSpec
		if in.Body.FireCriteria != nil {
			name := in.Body.Rule
			if name == "" {
				name = "draft"
			}
			draft = &storage.StandardRuleSpec{Name: name, FireCriteria: in.Body.FireCriteria, ClearCriteria: in.Body.ClearCriteria}
		}
		pvs, err := gw.PreviewStandardRules(ctx, in.ID, in.Body.System, draft, a.scopeFor(ctx, "system", "read"), a.scopeFor(ctx, "component", "read"))
		if err != nil {
			return nil, mapStandardRuleErr(err)
		}
		out := &previewStandardRulesOutput{}
		out.Body.System = in.Body.System
		out.Body.Rules = []standardRulePreviewBody{}
		for _, pv := range pvs {
			if in.Body.Rule != "" && draft == nil && pv.Rule != in.Body.Rule {
				continue
			}
			pb := standardRulePreviewBody{Rule: pv.Rule, Error: pv.Error, Bindings: []standardRuleBindingBody{}}
			for _, b := range pv.Bindings {
				bb := standardRuleBindingBody{Applies: b.Applies, Missing: b.Missing, Would: b.Would, Error: b.Error, Slots: []standardRuleSlotReadingBody{}}
				for _, s := range b.Slots {
					bb.Slots = append(bb.Slots, standardRuleSlotReadingBody{Slot: s.Slot, Component: s.Component, ComponentID: s.ComponentID,
						ExpectedInput: s.ExpectedInput, RouteInstance: s.RouteInstance, Values: s.Values, Instances: s.Instances})
				}
				pb.Bindings = append(pb.Bindings, bb)
			}
			out.Body.Rules = append(out.Body.Rules, pb)
		}
		return out, nil
	})
}

// standardCriteriaProblem is a 422 for a standard rule's criteria that did
// not compile, located at the field, with the line and column.
func standardCriteriaProblem(ce *rules.CriteriaError) error {
	d := &huma.ErrorDetail{Location: "body." + ce.Field, Message: ce.Err.Error()}
	var ee *expression.Error
	if errors.As(ce, &ee) {
		d.Message = ee.Message
		if ee.Line > 0 {
			d.Value = map[string]any{"line": ee.Line, "column": ee.Column, "phase": string(ee.Phase)}
		}
	}
	return huma.Error422UnprocessableEntity(ce.Field+": "+d.Message, d)
}

func mapStandardRuleErr(err error) error {
	if refErr, ok := mapRefErr(err); ok {
		return refErr
	}
	switch {
	case errors.Is(err, storage.ErrUnknownStandard):
		return huma.Error404NotFound("standard not found")
	case errors.Is(err, storage.ErrStandardRuleNotFound):
		return huma.Error404NotFound("standard rule not found")
	case errors.Is(err, storage.ErrSystemNotFound):
		return huma.Error404NotFound("system not found")
	case errors.Is(err, storage.ErrStandardRuleExists):
		return huma.Error409Conflict("the standard already has a rule with that name")
	case errors.Is(err, storage.ErrSystemNotConforming):
		return huma.Error422UnprocessableEntity("the system does not conform to this standard")
	case errors.Is(err, storage.ErrEntityNameIsUUID):
		return huma.Error422UnprocessableEntity("rule name may not be a uuid")
	case errors.Is(err, storage.ErrInvalidEntityName):
		return huma.Error422UnprocessableEntity("rule name must be lowercase letters, digits, and hyphens, starting with a letter or digit")
	case errors.Is(err, storage.ErrStandardRuleInvalid):
		var ce *rules.CriteriaError
		if errors.As(err, &ce) {
			return standardCriteriaProblem(ce)
		}
		return huma.Error422UnprocessableEntity(err.Error())
	}
	return huma.Error500InternalServerError("standard rule operation failed")
}
