package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// overridesBody is a binding's overrides as the API returns them: each one
// set is the value it holds; an absent one inherits.
type overridesBody struct {
	Enabled       *bool         `json:"enabled,omitempty" required:"false" doc:"Whether the rule evaluates here; absent inherits (the rule's own enabled is still the global switch)"`
	Severity      *string       `json:"severity,omitempty" required:"false" doc:"The severity level the alarm is raised at here, by name; absent inherits"`
	FireCriteria  *criteriaBody `json:"fire_criteria,omitempty" required:"false" doc:"The fire criteria here; absent inherits"`
	ClearCriteria *criteriaBody `json:"clear_criteria,omitempty" required:"false" doc:"The clear criteria here; absent inherits"`
	FireSustain   string        `json:"fire_sustain,omitempty" required:"false" doc:"The fire sustain here, a Go duration; absent inherits"`
	ClearSustain  string        `json:"clear_sustain,omitempty" required:"false" doc:"The clear sustain here, a Go duration; absent inherits"`
}

type eventRuleBindingBody struct {
	ID            string        `json:"id" doc:"The binding's uuid"`
	Rule          string        `json:"rule" doc:"The rule it binds, by name"`
	RuleNamespace string        `json:"rule_namespace" doc:"The rule's namespace"`
	Point         string        `json:"point" enum:"product,component,transport" doc:"What the binding names: a product (every component of it), a component, or a transport (every endpoint on it)"`
	Product       string        `json:"product,omitempty" doc:"The product, by name, when the point is a product"`
	Component     string        `json:"component,omitempty" doc:"The component, by name, when the point is a component"`
	Transport     string        `json:"transport,omitempty" doc:"The transport, when the point is a transport"`
	PointID       string        `json:"point_id,omitempty" doc:"The point's uuid (a product's or a component's); absent for a transport. Two components may share a name, so a client matches a point by this"`
	PointName     string        `json:"point_name" doc:"The point, by name"`
	Address       string        `json:"address" doc:"The binding's address in the bindings routes: its point and name (product:<name>, component:<name>, transport:<name>)"`
	Official      bool          `json:"official" doc:"Shipped with the platform: it takes overrides, and is disabled rather than deleted"`
	Overrides     overridesBody `json:"overrides" doc:"What the binding overrides of its rule; an absent field inherits"`
	CreatedAt     time.Time     `json:"created_at"`
	UpdatedAt     time.Time     `json:"updated_at"`
}

func durationString(d *time.Duration) string {
	if d == nil {
		return ""
	}
	return d.String()
}

func toOverridesBody(o storage.EventRuleOverrides) overridesBody {
	b := overridesBody{Enabled: o.Enabled, Severity: o.Severity, FireSustain: durationString(o.FireSustain), ClearSustain: durationString(o.ClearSustain)}
	if o.Fire != nil {
		c := toCriteriaBody(*o.Fire)
		b.FireCriteria = &c
	}
	if o.Clear != nil {
		c := toCriteriaBody(*o.Clear)
		b.ClearCriteria = &c
	}
	return b
}

func toEventRuleBindingBody(b *storage.EventRuleBinding) eventRuleBindingBody {
	out := eventRuleBindingBody{ID: b.ID, Rule: b.Rule, RuleNamespace: b.RuleNamespace, Point: b.Point, Product: b.Product,
		Component: b.Component, Transport: b.Transport, Official: b.Official, Overrides: toOverridesBody(b.Overrides),
		CreatedAt: b.CreatedAt, UpdatedAt: b.UpdatedAt}
	switch b.Point {
	case "product":
		out.Address, out.PointID, out.PointName = "product:"+b.Product, b.ProductID, b.Product
	case "component":
		out.Address, out.PointID, out.PointName = "component:"+b.Component, b.ComponentID, b.Component
	default:
		out.Address, out.PointName = "transport:"+b.Transport, b.Transport
	}
	return out
}

// eventBindingBodies renders bindings as the routes return them.
func eventBindingBodies(bs []storage.EventRuleBinding) []eventRuleBindingBody {
	out := make([]eventRuleBindingBody, 0, len(bs))
	for i := range bs {
		out = append(out, toEventRuleBindingBody(&bs[i]))
	}
	return out
}

type listEventRuleBindingsOutput struct {
	Body struct {
		Bindings []eventRuleBindingBody `json:"bindings"`
	}
}

type eventRuleBindingOutput struct{ Body eventRuleBindingBody }

type eventRuleBindingPathInput struct {
	Name    string `path:"name" doc:"The rule's name"`
	Binding string `path:"binding" example:"product:generic-device" doc:"The binding, by its point (product:<name>, component:<name>, transport:<name>) or its uuid; a component or system by name resolves among those you can read, and a name two of them share is refused, listing them"`
}

type createEventRuleBindingInput struct {
	Name string `path:"name" doc:"The rule's name"`
	Body struct {
		Product       string         `json:"product,omitempty" required:"false" doc:"Bind every component of this product, by name; give exactly one of product, component and transport"`
		Component     string         `json:"component,omitempty" required:"false" doc:"Bind this component, by name"`
		Transport     string         `json:"transport,omitempty" required:"false" doc:"Bind every endpoint on this transport (its probe must land the rule's key)"`
		Enabled       *bool          `json:"enabled,omitempty" required:"false" doc:"Override whether the rule evaluates here"`
		Severity      *string        `json:"severity,omitempty" required:"false" doc:"Override the severity level the alarm is raised at here, by name"`
		FireCriteria  *criteriaInput `json:"fire_criteria,omitempty" required:"false" doc:"Override the fire criteria here: {expr} or {op, value}"`
		ClearCriteria *criteriaInput `json:"clear_criteria,omitempty" required:"false" doc:"Override the clear criteria here: {expr} or {op, value}"`
		FireSustain   *string        `json:"fire_sustain,omitempty" required:"false" doc:"Override the fire sustain here, a Go duration"`
		ClearSustain  *string        `json:"clear_sustain,omitempty" required:"false" doc:"Override the clear sustain here, a Go duration"`
	}
}

type updateEventRuleBindingInput struct {
	Name    string `path:"name" doc:"The rule's name"`
	Binding string `path:"binding" example:"product:generic-device" doc:"The binding, by its point (product:<name>, component:<name>, transport:<name>) or its uuid; a component or system by name resolves among those you can read, and a name two of them share is refused, listing them"`
	Body    struct {
		Enabled       *bool          `json:"enabled,omitempty" required:"false" nullable:"true" doc:"Whether the rule evaluates here; null inherits again"`
		Severity      *string        `json:"severity,omitempty" required:"false" nullable:"true" doc:"The severity level the alarm is raised at here, by name; null inherits again"`
		FireCriteria  *criteriaInput `json:"fire_criteria,omitempty" required:"false" doc:"The fire criteria here, {expr} or {op, value}; an empty object {} inherits again"`
		ClearCriteria *criteriaInput `json:"clear_criteria,omitempty" required:"false" doc:"The clear criteria here, {expr} or {op, value}; an empty object {} inherits again"`
		FireSustain   *string        `json:"fire_sustain,omitempty" required:"false" nullable:"true" doc:"The fire sustain here, a Go duration; null inherits again"`
		ClearSustain  *string        `json:"clear_sustain,omitempty" required:"false" nullable:"true" doc:"The clear sustain here, a Go duration; null inherits again"`
	}
	RawBody []byte
}

// effectiveFieldBody says where one field of an effective rule came from, the
// same for every rule kind (#3257): the rule, or the binding at a point.
type effectiveFieldBody struct {
	From      string `json:"from" enum:"rule,product,component,transport,platform,standard,system" doc:"The rule's own value (rule), or the binding at that point that overrides it"`
	BindingID string `json:"binding_id,omitempty" doc:"The overriding binding's uuid"`
}

type effectiveEventRuleBody struct {
	Rule          string                        `json:"rule" doc:"The rule, by name"`
	RuleNamespace string                        `json:"rule_namespace"`
	SampleKey     string                        `json:"sample_key"`
	Enabled       bool                          `json:"enabled" doc:"Whether the rule evaluates here: the rule enabled and no override disabling it"`
	Severity      string                        `json:"severity,omitempty" doc:"The severity its alarm is raised at here; absent, informational"`
	FireCriteria  criteriaBody                  `json:"fire_criteria"`
	ClearCriteria *criteriaBody                 `json:"clear_criteria,omitempty" doc:"Absent, the negation of fire_criteria"`
	FireSustain   string                        `json:"fire_sustain"`
	ClearSustain  string                        `json:"clear_sustain"`
	Fields        map[string]effectiveFieldBody `json:"fields" doc:"Where each overridable field (enabled, severity, fire_criteria, clear_criteria, fire_sustain, clear_sustain) came from: inherited from the rule, or overridden by a binding"`
	BoundVia      []string                      `json:"bound_via" doc:"The points binding the rule here: component, product, transport:<name>"`
	CriteriaError *criteriaErrorBody            `json:"criteria_error,omitempty" required:"false" doc:"Why the criteria in force here do not compile; absent when they compile. While present the rule holds here: it evaluates nothing"`
	HereBindingID string                        `json:"here_binding_id,omitempty" doc:"The binding at the point read (the product, or the component), when the rule has one there: the binding an override here writes to"`
	HereOfficial  bool                          `json:"here_binding_official,omitempty" doc:"The binding at the point read ships with the platform: overridden, never removed"`
}

type listEffectiveEventRulesOutput struct {
	Body struct {
		EventRules []effectiveEventRuleBody `json:"event_rules"`
	}
}

func toEffectiveBodies(es []storage.EffectiveEventRule) []effectiveEventRuleBody {
	out := make([]effectiveEventRuleBody, 0, len(es))
	for _, e := range es {
		b := effectiveEventRuleBody{Rule: e.Rule.Name, RuleNamespace: catalogNamespaceOf(e.Rule.Official), SampleKey: e.Rule.SampleKey,
			Enabled: e.Rule.Enabled, Severity: e.Rule.Severity, FireCriteria: toCriteriaBody(e.Rule.FireCriteria),
			FireSustain: e.Rule.FireSustain.String(), ClearSustain: e.Rule.ClearSustain.String(),
			Fields: map[string]effectiveFieldBody{}, BoundVia: e.BoundVia, CriteriaError: toCriteriaErrorBody(e.Rule.CriteriaError)}
		if e.Rule.ClearCriteria != nil {
			c := toCriteriaBody(*e.Rule.ClearCriteria)
			b.ClearCriteria = &c
		}
		for k, f := range e.Fields {
			b.Fields[k] = effectiveFieldBody{From: f.From, BindingID: f.BindingID}
		}
		if e.Here != nil {
			b.HereBindingID, b.HereOfficial = e.Here.ID, e.Here.Official
		}
		out = append(out, b)
	}
	return out
}

type productEventRulesInput struct {
	ID string `path:"id" doc:"The product's name or uuid" example:"generic-device"`
}

// bindingGate is the permission a binding write takes beyond rule:read, by
// its point: product:update on a product, component:update on a component
// (scoped there by the Gateway), rule:update on a transport; a product or
// transport binding also takes an all-scope grant.
func (a *authenticator) bindingGate(ctx context.Context, point string) error {
	if !a.allows(ctx, "rule", "read") {
		return huma.Error403Forbidden("binding an event rule takes rule:read")
	}
	resource, action := point, "update"
	if point == "transport" {
		resource = "rule"
	}
	if !a.allows(ctx, resource, action) {
		return huma.Error403Forbidden("binding an event rule to a " + point + " takes " + resource + ":" + action)
	}
	// A product or transport binding reaches components past any one scope,
	// so it takes an all-scope grant, as a rule write does (the Gateway holds
	// the same line).
	if point != "component" && !a.scopeFor(ctx, "component", "update").All {
		return huma.Error403Forbidden("binding an event rule to a " + point + " reaches the whole fleet, so it takes an all-scope grant")
	}
	return nil
}

// overridesFromInput reads a create body's overrides.
func overridesFromInput(enabled *bool, severity *string, fire, clear *criteriaInput, fireSustain, clearSustain *string) (storage.EventRuleOverrides, error) {
	ov := storage.EventRuleOverrides{Enabled: enabled, Severity: severity}
	for _, c := range []struct {
		in *criteriaInput
		to **rules.Criteria
	}{{fire, &ov.Fire}, {clear, &ov.Clear}} {
		if c.in == nil {
			continue
		}
		v, err := fromCriteriaBody(*c.in)
		if err != nil {
			return ov, err
		}
		*c.to = &v
	}
	for _, d := range []struct {
		field string
		in    *string
		to    **time.Duration
	}{{"fire_sustain", fireSustain, &ov.FireSustain}, {"clear_sustain", clearSustain, &ov.ClearSustain}} {
		if d.in == nil {
			continue
		}
		v, err := parseSustain(d.field, *d.in)
		if err != nil {
			return ov, err
		}
		*d.to = &v
	}
	return ov, nil
}

// registerEventRuleBindingRoutes wires event rule bindings (#3252, #3254): a
// rule applies on the components a binding reaches (a product's, one
// component, a transport's endpoints), and a binding may override the rule
// there. Reading a rule's bindings takes rule:read, a product's or a
// component's effective rules the read of that product or component (the
// component's scoped); writing a binding takes rule:read plus the point's own
// write permission, product:update or component:update (scoped to the
// component), and rule:update for a transport.
func registerEventRuleBindingRoutes(api huma.API, a *authenticator, gw storage.Gateway) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-event-rule-binding",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/event-rules/{namespace}/{name}/bindings",
		Summary:     "List an event rule's bindings",
		Description: "Lists where a rule is bound: its product bindings (every component of the product), its transport bindings (every endpoint on the transport), and its component bindings on components the caller may read, each with its overrides. Gated by rule:read.",
	}, "rule", "read"), func(ctx context.Context, in *eventRuleNameInput) (*listEventRuleBindingsOutput, error) {
		bs, err := gw.ListEventRuleBindings(ctx, in.Name, a.scopeFor(ctx, "component", "read"))
		if err != nil {
			return nil, mapEventRuleBindingErr(err)
		}
		out := &listEventRuleBindingsOutput{}
		out.Body.Bindings = eventBindingBodies(bs)
		return out, nil
	})

	huma.Register(api, a.conditionalGated(a.gatedEither(huma.Operation{
		OperationID:   "create-event-rule-binding",
		Method:        http.MethodPost,
		Path:          "/event-rules/{namespace}/{name}/bindings",
		DefaultStatus: http.StatusCreated,
		Summary:       "Bind an event rule",
		Description:   "Binds a rule to exactly one point: a product (every component of it), a component, or a transport (every endpoint on it), with any overrides of its enabled, severity, criteria and sustains there. The rule must fit the point: a product must report the rule's key (its contract declares it, its driver emits it, a component calc rule derives it, or a probe lands it on its components' endpoints: a key only some transports' probes land, such as tcp-connect-time, needs an endpoint on such a transport), as must a component's product, and a transport's probe must land the key, else a 422 naming the key. A second binding of the rule to one point is a 409. Every component the binding reaches is evaluated at once, so a condition that already holds opens without waiting for a sample. An official rule takes bindings and overrides; it is never edited. Audited. Gated by rule:read plus product:update for a product, component:update (scoped to the component) for a component, or rule:update for a transport; a product or transport binding also takes component:update on an all-scope grant, since it reaches components past any one scope.",
	}, []string{"component", "update"}, []string{"product", "update"}), "rule", "update"), func(ctx context.Context, in *createEventRuleBindingInput) (*eventRuleBindingOutput, error) {
		b := in.Body
		point := "product"
		switch {
		case b.Component != "":
			point = "component"
		case b.Transport != "":
			point = "transport"
		}
		if err := a.bindingGate(ctx, point); err != nil {
			return nil, err
		}
		ov, err := overridesFromInput(b.Enabled, b.Severity, b.FireCriteria, b.ClearCriteria, b.FireSustain, b.ClearSustain)
		if err != nil {
			return nil, err
		}
		created, err := gw.CreateEventRuleBinding(ctx, actorID(ctx), in.Name, storage.EventRuleBindingSpec{
			Product: b.Product, Component: b.Component, Transport: b.Transport, Overrides: ov, VariableRead: a.scopeFor(ctx, "variable", "read"),
		}, a.scopeFor(ctx, "component", "read"), a.scopeFor(ctx, "component", "update"))
		if err != nil {
			return nil, mapEventRuleBindingCreateErr(err)
		}
		return &eventRuleBindingOutput{Body: toEventRuleBindingBody(created)}, nil
	})

	huma.Register(api, a.conditionalGated(a.gatedEither(huma.Operation{
		OperationID: "update-event-rule-binding",
		Method:      http.MethodPatch,
		Path:        "/event-rules/{namespace}/{name}/bindings/{binding}",
		Summary:     "Override an event rule where it is bound",
		Description: "Patches a binding's overrides: an absent field is unchanged, null (an empty object {} for criteria) inherits the rule's value again, and a value overrides it. Criteria take {expr} or {op, value} and compile on the rule's key (a 422 names the criteria, line and column). Every component the binding reaches is evaluated again: an override changing the criteria, the severity or a sustain re-evaluates there, and one disabling the rule ends what it held. A shipped binding takes overrides like any other. Audited. Gated by rule:read plus the binding point's write permission: product:update, component:update (scoped to the component) or rule:update for a transport, a product or transport binding also with component:update on an all-scope grant.",
	}, []string{"component", "update"}, []string{"product", "update"}), "rule", "update"), func(ctx context.Context, in *updateEventRuleBindingInput) (*eventRuleBindingOutput, error) {
		cur, err := gw.GetEventRuleBinding(ctx, in.Name, in.Binding, a.scopeFor(ctx, "component", "read"))
		if err != nil {
			return nil, mapEventRuleBindingErr(err)
		}
		if err := a.bindingGate(ctx, cur.Point); err != nil {
			return nil, err
		}
		patch, err := bindingPatchFrom(in)
		if err != nil {
			return nil, err
		}
		patch.VariableRead = a.scopeFor(ctx, "variable", "read")
		updated, err := gw.UpdateEventRuleBinding(ctx, actorID(ctx), in.Name, in.Binding, patch,
			a.scopeFor(ctx, "component", "read"), a.scopeFor(ctx, "component", "update"))
		if err != nil {
			return nil, mapEventRuleBindingErr(err)
		}
		return &eventRuleBindingOutput{Body: toEventRuleBindingBody(updated)}, nil
	})

	huma.Register(api, a.conditionalGated(a.gatedEither(removes(removalHard, huma.Operation{
		OperationID:   "delete-event-rule-binding",
		Method:        http.MethodDelete,
		Path:          "/event-rules/{namespace}/{name}/bindings/{binding}",
		DefaultStatus: http.StatusNoContent,
		Summary:       "Unbind an event rule",
		Description:   "Removes a binding: the rule no longer applies where only it reached, and what the rule held there ends (each firing with its clear event and the alarm it resolves). A shipped binding cannot be deleted (409): disable it with an override instead. Audited. Gated by rule:read plus the binding point's write permission: product:update, component:update (scoped to the component) or rule:update for a transport, a product or transport binding also with component:update on an all-scope grant.",
	}), []string{"component", "update"}, []string{"product", "update"}), "rule", "update"), func(ctx context.Context, in *eventRuleBindingPathInput) (*struct{}, error) {
		cur, err := gw.GetEventRuleBinding(ctx, in.Name, in.Binding, a.scopeFor(ctx, "component", "read"))
		if err != nil {
			return nil, mapEventRuleBindingErr(err)
		}
		if err := a.bindingGate(ctx, cur.Point); err != nil {
			return nil, err
		}
		if err := gw.DeleteEventRuleBinding(ctx, actorID(ctx), in.Name, in.Binding,
			a.scopeFor(ctx, "component", "read"), a.scopeFor(ctx, "component", "update")); err != nil {
			return nil, mapEventRuleBindingErr(err)
		}
		return nil, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-product-event-rules",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/products/{namespace}/{id}/event-rules",
		Summary:     "List the event rules bound to a product",
		Description: "Lists every rule bound to the product as its product binding makes it: each overridable field's value, and whether it is inherited from the rule or overridden by the binding. Gated by product:read.",
	}, "product", "read"), func(ctx context.Context, in *productEventRulesInput) (*listEffectiveEventRulesOutput, error) {
		es, err := gw.EffectiveEventRulesForProduct(ctx, in.ID)
		if err != nil {
			return nil, mapEventRuleBindingErr(err)
		}
		out := &listEffectiveEventRulesOutput{}
		out.Body.EventRules = toEffectiveBodies(es)
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-component-event-rules",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/components/{name}/event-rules",
		Summary:     "List the event rules bound to a component",
		Description: "Lists every rule bound to the component (through its own binding, its product's, or the transport of one of its endpoints) as those bindings make it: each overridable field's value, and whether it is inherited from the rule or overridden by a binding, and which. The component is read within the caller's component read scope (out of scope is a 404). Gated by component:read.",
	}, "component", "read"), func(ctx context.Context, in *componentPathInput) (*listEffectiveEventRulesOutput, error) {
		es, err := gw.EffectiveEventRulesForComponent(ctx, in.Name, a.scopeFor(ctx, "component", "read"))
		if err != nil {
			return nil, mapEventRuleBindingErr(err)
		}
		out := &listEffectiveEventRulesOutput{}
		out.Body.EventRules = toEffectiveBodies(es)
		return out, nil
	})
}

// bindingPatchFrom reads a PATCH body three ways per field: absent leaves
// it, JSON null clears it, a value sets it. The typed body cannot tell absent
// from null, so the raw body says which fields were named.
func bindingPatchFrom(in *updateEventRuleBindingInput) (storage.EventRuleBindingPatch, error) {
	var named map[string]json.RawMessage
	if len(in.RawBody) > 0 {
		if err := json.Unmarshal(in.RawBody, &named); err != nil {
			return storage.EventRuleBindingPatch{}, huma.Error422UnprocessableEntity("the body is not a JSON object")
		}
	}
	_, hasEnabled := named["enabled"]
	_, hasSeverity := named["severity"]
	_, hasFire := named["fire_criteria"]
	_, hasClear := named["clear_criteria"]
	_, hasFireSustain := named["fire_sustain"]
	_, hasClearSustain := named["clear_sustain"]
	b := in.Body
	// A criteria object naming neither an expression nor a comparison
	// inherits again: the schema carries no null for an object.
	for _, c := range []**criteriaInput{&b.FireCriteria, &b.ClearCriteria} {
		if *c != nil && (*c).Expr == "" && (*c).Op == "" {
			*c = nil
		}
	}
	p := storage.EventRuleBindingPatch{
		Enabled:  storage.PatchField[bool]{Set: hasEnabled, Value: b.Enabled},
		Severity: storage.PatchField[string]{Set: hasSeverity, Value: b.Severity},
	}
	ov, err := overridesFromInput(nil, nil, b.FireCriteria, b.ClearCriteria, b.FireSustain, b.ClearSustain)
	if err != nil {
		return p, err
	}
	p.Fire = storage.PatchField[rules.Criteria]{Set: hasFire, Value: ov.Fire}
	p.Clear = storage.PatchField[rules.Criteria]{Set: hasClear, Value: ov.Clear}
	p.FireSustain = storage.PatchField[time.Duration]{Set: hasFireSustain, Value: ov.FireSustain}
	p.ClearSustain = storage.PatchField[time.Duration]{Set: hasClearSustain, Value: ov.ClearSustain}
	return p, nil
}

// mapEventRuleBindingCreateErr is mapEventRuleBindingErr for a create, whose
// component is named in the body: an unknown one is a 422, as an unknown body
// reference always is.
func mapEventRuleBindingCreateErr(err error) error {
	if errors.Is(err, storage.ErrComponentNotFound) {
		return huma.Error422UnprocessableEntity("component not found")
	}
	return mapEventRuleBindingErr(err)
}

func mapEventRuleBindingErr(err error) error {
	if refErr, ok := mapRefErr(err); ok {
		return refErr
	}
	switch {
	case errors.Is(err, storage.ErrEventRuleNotFound):
		return huma.Error404NotFound("event rule not found")
	case errors.Is(err, storage.ErrEventRuleBindingNotFound):
		return huma.Error404NotFound("event rule binding not found")
	case errors.Is(err, storage.ErrComponentNotFound):
		return huma.Error404NotFound("component not found")
	case errors.Is(err, storage.ErrTypeNotFound):
		return huma.Error404NotFound("product not found")
	case errors.Is(err, storage.ErrEventRuleForbidden):
		return huma.Error403Forbidden("a product or transport binding reaches the whole fleet, so it takes an all-scope grant")
	case errors.Is(err, storage.ErrComponentForbidden):
		return huma.Error403Forbidden("binding an event rule to this component takes component:update over it")
	case errors.Is(err, storage.ErrCriteriaUpstreamForbidden):
		return huma.Error403Forbidden("criteria that read a value through a relationship (upstream) take component:read on an all-scope grant: the upstream they read can be any component, and changes whenever the relationship does")
	case errors.Is(err, storage.ErrCriteriaVariableForbidden):
		return huma.Error403Forbidden("criteria that read a variable take variable:read over every component or system they evaluate on: all-scope for a rule or a product, transport or standard binding")
	case errors.Is(err, storage.ErrEventRuleBindingExists):
		return huma.Error409Conflict("the rule is already bound there")
	case errors.Is(err, storage.ErrEventRuleBindingOfficial):
		return huma.Error409Conflict("a shipped binding cannot be deleted; disable it with an override")
	case errors.Is(err, storage.ErrEventRuleBindingUnfit):
		return huma.Error422UnprocessableEntity(err.Error())
	case errors.Is(err, storage.ErrEventRuleBindingInvalid):
		var ce *rules.CriteriaError
		if errors.As(err, &ce) {
			return criteriaProblem(ce)
		}
		return huma.Error422UnprocessableEntity(err.Error())
	}
	return huma.Error500InternalServerError("event rule binding operation failed")
}
