package api

import (
	"context"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// One preview for every rule kind (#3329): POST /<catalog>:preview takes a
// rule (a saved one by name, edited by any fields the body gives, or a new
// one the body spells) and where to evaluate it: at the point given (a
// product, a component or a transport for a component event rule, a product
// or a component for a component calc rule, a standard or a system for a
// system rule), else where the saved rule's bindings reach, else on every
// owner of the kind. On each owner a saved rule reads as its bindings there
// make it, field by field, the body's fields standing in for those it gives,
// and an owner its bindings switch the rule off on is not evaluated. It
// answers one owner row per component or system evaluated, by the
// owner's name and uuid, under one envelope: how many owners were evaluated of
// how many, the cap and whether it bit. A row's other fields are what the
// kind's evaluation says: an event rule's transitions and firings, a calc rule's
// value.

// PreviewEnvelope is the part of every kind's preview answer that is the
// same: the rule and the owner counts. Exported so Huma lists an embedded
// copy's fields in the schema.
type PreviewEnvelope struct {
	Rule         string `json:"rule,omitempty" doc:"The saved rule previewed, by name; absent for a new rule"`
	OwnersJudged int    `json:"owners_judged" doc:"How many owners were evaluated whole"`
	OwnersTotal  int    `json:"owners_total" doc:"How many owners the preview reaches that the caller may read"`
	OwnerCap     int    `json:"owner_cap" doc:"The most owners one preview evaluates"`
	Truncated    bool   `json:"truncated" doc:"A cap stopped the preview short of every owner: owners_judged of owners_total were evaluated"`
}

type previewEventRuleInput struct {
	Body struct {
		Name          string         `json:"name,omitempty" required:"false" doc:"A saved rule to preview, by name or uuid: evaluated where its bindings reach unless a point is given, its own fields standing in for any the body leaves out; absent for a new rule"`
		Product       string         `json:"product,omitempty" required:"false" doc:"Evaluate it on the components of this product, by name or uuid"`
		Component     string         `json:"component,omitempty" required:"false" doc:"Evaluate it on this component, by name"`
		Transport     string         `json:"transport,omitempty" required:"false" doc:"Evaluate it on the series of the endpoints on this transport, as a binding there reaches them, by name"`
		SampleKey     string         `json:"sample_key,omitempty" required:"false" doc:"The property or metric the candidate reads; required for a new rule"`
		FireCriteria  *criteriaInput `json:"fire_criteria,omitempty" required:"false" doc:"The criteria it fires on: {expr}, or the short form {op, value}; required for a new rule"`
		ClearCriteria *criteriaInput `json:"clear_criteria,omitempty" required:"false" doc:"The criteria it clears on; absent, the saved rule's, or the negation of fire_criteria"`
		ClearNegates  bool           `json:"clear_negates,omitempty" required:"false" doc:"Preview it clearing on the negation of its fire criteria, as an update's clear_negates saves it, in place of the saved rule's clear criteria"`
	}
}

type previewSeriesBody struct {
	Instance string     `json:"instance,omitempty" doc:"The sample instance (an endpoint); absent for the component's own series"`
	Since    *time.Time `json:"since,omitempty" required:"false" doc:"When the window's fire transition brought it into force; absent when it was in force before the window"`
}

type previewTransitionBody struct {
	Instance string    `json:"instance,omitempty" doc:"The sample instance (an endpoint)"`
	At       time.Time `json:"at" doc:"The sample that moved it"`
	Kind     string    `json:"kind" enum:"fire,clear" doc:"Which transition"`
}

type previewEventOwnerBody struct {
	Owner        string                  `json:"owner" doc:"The component, by name"`
	OwnerID      string                  `json:"owner_id" doc:"The component's uuid"`
	Judged       bool                    `json:"evaluated" doc:"Whether every series of the component was evaluated; false when a cap stopped the preview first"`
	InForce      []previewSeriesBody     `json:"in_force" doc:"Its series the candidate would hold in force now"`
	Transitions  []previewTransitionBody `json:"transitions" doc:"The transitions it would have written on them over the last 24 hours, in series and time order"`
	StateUnknown []previewSeriesBody     `json:"state_unknown" doc:"Its series with no sample that fires or clears in the 7 days before the window: their first such sample in the window set their state without a transition"`
}

type previewEventRuleOutput struct {
	Body struct {
		PreviewEnvelope
		Owners []previewEventOwnerBody `json:"owners" doc:"The components holding a series of the key, by id, at most owner_cap of them"`
	}
}

func registerEventRulePreviewRoute(api huma.API, a *authenticator, gw storage.Gateway) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "preview-event-rule",
		Extensions:  mcpExposed(),
		Method:      http.MethodPost,
		Path:        "/event-rules:preview",
		Summary:     "Preview an event rule",
		Description: "Evaluates a rule without writing anything, as the ingest would have with no sustains (each sample alone): a saved rule (name), any field the body gives standing in for its own, or a new one (sample_key and fire_criteria). It is evaluated at the point given (product, component, or transport: the series of the endpoints on it, as a binding there reaches them), else on the components the saved rule's bindings reach, else on every component, within the caller's component read. A saved rule is evaluated on each series by the criteria its bindings there put in force (each override field by field over the rule's own), the body's criteria standing in for those it gives; a series its bindings switch the rule off on is not evaluated, nor one whose criteria in force read window or age. Over each series of the key on those components, from the state its newest deciding sample in the 7 days before the window set (state_unknown when there is none), through every sample in the last 24 hours that the ingest would have evaluated (a late sample older than one before it decides nothing), it answers per component the transitions it would have written and the series it would hold in force now. Criteria that read a value through a relationship (upstream.<type>[\"<key>\"]) are evaluated at each sample of that value too, through the relationships live now, and a component whose upstream the caller cannot read is left out, since the answer would tell what that upstream reported. At most owner_cap components are evaluated, in id order, and a bound on the samples read stops it early a whole series at a time (owners_judged of owners_total, truncated past either). A point naming a component the caller cannot read is the same 422 as one that does not exist. Criteria take {expr} or {op, value}; one that does not compile is a 422 naming the criteria, line and column, and criteria that read window or age (a trend rule's) are a 422, since each sample is evaluated alone. Gated by rule:read.",
	}, "rule", "read"), func(ctx context.Context, in *previewEventRuleInput) (*previewEventRuleOutput, error) {
		b := in.Body
		if b.ClearNegates && b.ClearCriteria != nil {
			return nil, huma.Error422UnprocessableEntity("give clear_criteria or clear_negates, not both")
		}
		spec := storage.RulePreviewSpec{SampleKey: b.SampleKey, Product: b.Product, Component: b.Component, Transport: b.Transport,
			FireGiven: b.FireCriteria != nil, ClearGiven: b.ClearCriteria != nil || b.ClearNegates, VariableRead: a.scopeFor(ctx, "variable", "read")}
		out := &previewEventRuleOutput{}
		if b.Name != "" {
			saved, err := gw.GetEventRule(ctx, b.Name, a.scopeFor(ctx, "component", "read"))
			if err != nil {
				return nil, mapEventRuleErr(err)
			}
			out.Body.Rule, spec.RuleID = saved.Name, saved.ID
			spec.Fire, spec.Clear = saved.FireCriteria, saved.ClearCriteria
			if spec.SampleKey == "" {
				spec.SampleKey = saved.SampleKey
			}
		}
		if spec.SampleKey == "" || (b.Name == "" && b.FireCriteria == nil) {
			return nil, huma.Error422UnprocessableEntity("a new rule's preview needs a sample_key and fire_criteria")
		}
		if b.FireCriteria != nil {
			fire, err := fromCriteriaBody(*b.FireCriteria)
			if err != nil {
				return nil, err
			}
			spec.Fire = fire
		}
		if b.ClearCriteria != nil {
			c, err := fromCriteriaBody(*b.ClearCriteria)
			if err != nil {
				return nil, err
			}
			spec.Clear = &c
		}
		if b.ClearNegates {
			// Given as none: the negation of the fire criteria.
			spec.Clear = nil
		}
		p, err := gw.PreviewEventRule(ctx, spec, a.scopeFor(ctx, "component", "read"))
		if err != nil {
			return nil, mapEventRuleErr(err)
		}
		out.Body.OwnersJudged, out.Body.OwnersTotal, out.Body.OwnerCap, out.Body.Truncated = p.OwnersJudged, p.OwnersTotal, p.OwnerCap, p.Truncated
		out.Body.Owners = make([]previewEventOwnerBody, 0, len(p.Owners))
		at := map[string]int{}
		for i, o := range p.Owners {
			at[o.ComponentID] = i
			out.Body.Owners = append(out.Body.Owners, previewEventOwnerBody{Owner: o.ComponentName, OwnerID: o.ComponentID, Judged: o.Judged,
				InForce: []previewSeriesBody{}, Transitions: []previewTransitionBody{}, StateUnknown: []previewSeriesBody{}})
		}
		row := func(id string) *previewEventOwnerBody {
			i, ok := at[id]
			if !ok {
				return nil
			}
			return &out.Body.Owners[i]
		}
		for _, s := range p.StateUnknown {
			if r := row(s.ComponentID); r != nil {
				r.StateUnknown = append(r.StateUnknown, previewSeriesBody{Instance: s.Instance})
			}
		}
		for _, s := range p.InForce {
			if r := row(s.ComponentID); r != nil {
				r.InForce = append(r.InForce, previewSeriesBody{Instance: s.Instance, Since: s.Since})
			}
		}
		for _, e := range p.Transitions {
			if r := row(e.ComponentID); r != nil {
				r.Transitions = append(r.Transitions, previewTransitionBody{Instance: e.Instance, At: e.At, Kind: e.Kind})
			}
		}
		return out, nil
	})
}
