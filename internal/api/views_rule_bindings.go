package api

import (
	"context"
	"errors"
	"net/http"
	"slices"

	"github.com/danielgtaylor/huma/v2"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The console's rule binding surfaces (#3257), read as views: a rule's
// bindings and an entity's effective rules, each exactly as its public read
// answers it, plus what the caller may do there, computed on the server by
// the helpers the writes and the other views share (rowactions.go). The
// public routes stay plain resource reads; a write still goes through them.

type eventBindingViewRow struct {
	Binding eventRuleBindingBody `json:"binding" doc:"The binding, exactly as the bindings list answers it"`
	Actions []string             `json:"actions" doc:"What the caller may do to this binding: update (its overrides) and delete (never a shipped binding), by the checks the writes take; a UI hint, the server still enforces"`
}

type systemBindingViewRow struct {
	Binding systemEventRuleBindingBody `json:"binding" doc:"The binding, exactly as the bindings list answers it"`
	Actions []string                   `json:"actions" doc:"What the caller may do to this binding: update (its overrides) and delete, by the checks the writes take; a UI hint, the server still enforces"`
}

type calcBindingViewRow struct {
	Binding calcRuleBindingBody `json:"binding" doc:"The binding, exactly as the bindings list answers it"`
	Actions []string            `json:"actions" doc:"What the caller may do to this binding: update (its overrides) and delete, by the checks the writes take; a UI hint, the server still enforces"`
}

type eventBindingsViewOutput struct {
	Body struct {
		Bindings   []eventBindingViewRow `json:"bindings"`
		BindPoints []string              `json:"bind_points" doc:"The points the caller may bind the rule at; at one component or system, only a row the caller may update, as that row's own actions say. A UI hint, the server still enforces"`
	}
}

type systemBindingsViewOutput struct {
	Body struct {
		Bindings   []systemBindingViewRow `json:"bindings"`
		BindPoints []string               `json:"bind_points" doc:"The points the caller may bind the rule at; at one component or system, only a row the caller may update, as that row's own actions say. A UI hint, the server still enforces"`
	}
}

type calcBindingsViewOutput struct {
	Body struct {
		Bindings   []calcBindingViewRow `json:"bindings"`
		BindPoints []string             `json:"bind_points" doc:"The points the caller may bind the rule at; at one component or system, only a row the caller may update, as that row's own actions say. A UI hint, the server still enforces"`
	}
}

type effectiveEventRulesViewOutput struct {
	Body struct {
		EventRules []effectiveEventRuleBody `json:"event_rules"`
		Actions    []string                 `json:"actions" doc:"What the caller may do to rules of this kind here: bind (make, override and remove a binding here), by the checks the writes take; a UI hint, the server still enforces"`
	}
}

type effectiveSystemEventRulesViewOutput struct {
	Body struct {
		SystemEventRules []effectiveSystemEventRuleBody `json:"system_event_rules"`
		Actions          []string                       `json:"actions" doc:"What the caller may do to rules of this kind here: bind (make, override and remove a binding here), by the checks the writes take; a UI hint, the server still enforces"`
	}
}

type effectiveCalcRulesViewOutput struct {
	Body struct {
		CalcRules []effectiveCalcRuleBody `json:"calc_rules"`
		Actions   []string                `json:"actions" doc:"What the caller may do to rules of this kind here: bind (make, override and remove a binding here), by the checks the writes take; a UI hint, the server still enforces"`
	}
}

type bindOptionsInput struct {
	Name  string `path:"name" doc:"The rule's name"`
	Point string `query:"point" required:"true" enum:"product,component,transport,standard,system" doc:"The point kind a bind is offered at: product or component for a component rule (or transport, for a component event rule), standard or system for a system rule"`
}

type bindOptionsViewOutput struct {
	Body struct {
		Point string   `json:"point" doc:"The point kind asked for"`
		IDs   []string `json:"ids" doc:"The uuids of the points of that kind the rule fits (a transport's name), by the fit its bind takes, and the caller may bind it at; a UI hint, the server still enforces"`
	}
}

// bindOptions is the points of one kind a bind is offered at: the ones the
// rule fits (the Gateway's RuleBindOptions, the bind's own fit) and the
// caller may bind at (the kind's gate, and at one component or system that
// row's update from rowActions).
func (a *authenticator) bindOptions(ctx context.Context, gw storage.Gateway, gate bindGate, ruleKind, rule, point, owner string) (*bindOptionsViewOutput, error) {
	out := &bindOptionsViewOutput{}
	out.Body.Point, out.Body.IDs = point, []string{}
	if gate(ctx, point) != nil {
		return out, nil
	}
	ids, err := gw.RuleBindOptions(ctx, ruleKind, rule, point, a.scopeFor(ctx, owner, "read"))
	if errors.Is(err, storage.ErrInvalidRuleBindPoint) {
		return nil, huma.Error422UnprocessableEntity(err.Error())
	}
	if err != nil {
		return nil, err
	}
	if r := narrowResource(point); r != "" {
		acts, err := a.rowActions(ctx, gw, r, ids)
		if err != nil {
			return nil, err
		}
		ids = slices.DeleteFunc(ids, func(id string) bool { return !slices.Contains(acts[id], "update") })
	}
	out.Body.IDs = append(out.Body.IDs, ids...)
	return out, nil
}

// registerRuleBindingViewRoutes wires the rule binding views, one pair per
// rule kind: the rule's bindings, and each point's effective rules.
func registerRuleBindingViewRoutes(api huma.API, a *authenticator, gw storage.Gateway) {
	registerEventRuleBindingViews(api, a, gw)
	registerSystemEventRuleBindingViews(api, a, gw)
	for _, c := range calcCatalogs {
		c.registerBindingViews(api, a, gw)
	}
	type optionKind struct {
		path, op, ruleKind, owner string
		gate                      bindGate
		notFound                  func(error) error
	}
	kinds := []optionKind{
		{"/event-rules", "event-rule", "component-event", "component", a.bindingGate, mapEventRuleBindingErr},
		{"/system-event-rules", "system-event-rule", "system-event", "system", a.systemBindingGate, mapSystemEventRuleBindingErr},
	}
	for _, c := range calcCatalogs {
		rk := "component-calc"
		if c.kind == rules.OwnerSystem {
			rk = "system-calc"
		}
		kinds = append(kinds, optionKind{c.path, c.op, rk, c.owner, c.gate(a), mapCalcRuleBindingErr})
	}
	for _, k := range kinds {
		huma.Register(api, a.gated(huma.Operation{
			OperationID: "get-" + k.op + "-bind-options-view",
			Method:      http.MethodGet,
			Path:        "/views" + k.path + "/{namespace}/{name}/bind-options",
			Summary:     "Read where a rule may be offered a bind",
			Description: "The points of one kind (the point query) a bind of the rule is offered at: those the rule fits, by the same fit its bind takes (a key a product reports, a probe key only where an endpoint is on a transport whose probe lands it, a slot the standard declares), and the caller may bind it at, by the checks the write takes. Gated by rule:read.",
		}, "rule", "read"), func(ctx context.Context, in *bindOptionsInput) (*bindOptionsViewOutput, error) {
			out, err := a.bindOptions(ctx, gw, k.gate, k.ruleKind, in.Name, in.Point, k.owner)
			if err != nil {
				if _, ok := err.(huma.StatusError); ok {
					return nil, err
				}
				return nil, k.notFound(err)
			}
			return out, nil
		})
	}
}

func registerEventRuleBindingViews(api huma.API, a *authenticator, gw storage.Gateway) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "get-event-rule-bindings-view",
		Method:      http.MethodGet,
		Path:        "/views/event-rules/{namespace}/{name}/bindings",
		Summary:     "Read an event rule's bindings, with what the caller may do",
		Description: "An event rule's bindings exactly as its bindings list answers them, each with what the caller may do to it, and the points the caller may bind it at. Gated by rule:read.",
	}, "rule", "read"), func(ctx context.Context, in *eventRuleNameInput) (*eventBindingsViewOutput, error) {
		bs, err := gw.ListEventRuleBindings(ctx, in.Name, a.scopeFor(ctx, "component", "read"))
		if err != nil {
			return nil, mapEventRuleBindingErr(err)
		}
		bodies := eventBindingBodies(bs)
		pts, ids, off := make([]string, len(bodies)), make([]string, len(bodies)), make([]bool, len(bodies))
		for i, b := range bodies {
			pts[i], ids[i], off[i] = b.Point, b.PointID, b.Official
		}
		acts, err := a.bindingActionsFor(ctx, gw, a.bindingGate, pts, ids, off)
		if err != nil {
			return nil, err
		}
		out := &eventBindingsViewOutput{}
		out.Body.Bindings = make([]eventBindingViewRow, 0, len(bodies))
		for i, b := range bodies {
			out.Body.Bindings = append(out.Body.Bindings, eventBindingViewRow{Binding: b, Actions: acts[i]})
		}
		out.Body.BindPoints = a.bindPointsFor(ctx, a.bindingGate, "product", "component", "transport")
		return out, nil
	})
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "get-product-event-rules-view",
		Method:      http.MethodGet,
		Path:        "/views/products/{namespace}/{id}/event-rules",
		Summary:     "Read the event rules bound to a product, with what the caller may do",
		Description: "The product's event rules exactly as its event rules list answers them, and whether the caller may bind, override and unbind there. Gated by product:read.",
	}, "product", "read"), func(ctx context.Context, in *productEventRulesInput) (*effectiveEventRulesViewOutput, error) {
		es, err := gw.EffectiveEventRulesForProduct(ctx, in.ID)
		if err != nil {
			return nil, mapEventRuleBindingErr(err)
		}
		out := &effectiveEventRulesViewOutput{}
		out.Body.EventRules = toEffectiveBodies(es)
		if out.Body.Actions, err = a.entityActions(ctx, gw, a.bindingGate, "product", ""); err != nil {
			return nil, err
		}
		return out, nil
	})
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "get-component-event-rules-view",
		Method:      http.MethodGet,
		Path:        "/views/components/{name}/event-rules",
		Summary:     "Read the event rules bound to a component, with what the caller may do",
		Description: "The component's event rules exactly as its event rules list answers them, and whether the caller may bind, override and unbind there. Out of the caller's component read scope is a 404. Gated by component:read.",
	}, "component", "read"), func(ctx context.Context, in *componentPathInput) (*effectiveEventRulesViewOutput, error) {
		es, err := gw.EffectiveEventRulesForComponent(ctx, in.Name, a.scopeFor(ctx, "component", "read"))
		if err != nil {
			return nil, mapEventRuleBindingErr(err)
		}
		out := &effectiveEventRulesViewOutput{}
		out.Body.EventRules = toEffectiveBodies(es)
		id, err := a.ownerID(ctx, gw, "component", in.Name)
		if err != nil {
			return nil, mapEventRuleBindingErr(err)
		}
		if out.Body.Actions, err = a.entityActions(ctx, gw, a.bindingGate, "component", id); err != nil {
			return nil, err
		}
		return out, nil
	})
}

func registerSystemEventRuleBindingViews(api huma.API, a *authenticator, gw storage.Gateway) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "get-system-event-rule-bindings-view",
		Method:      http.MethodGet,
		Path:        "/views/system-event-rules/{namespace}/{name}/bindings",
		Summary:     "Read a system event rule's bindings, with what the caller may do",
		Description: "A system event rule's bindings exactly as its bindings list answers them, each with what the caller may do to it, and the points the caller may bind it at. Gated by rule:read.",
	}, "rule", "read"), func(ctx context.Context, in *systemEventRuleNameInput) (*systemBindingsViewOutput, error) {
		bs, err := gw.ListSystemEventRuleBindings(ctx, in.Name, a.scopeFor(ctx, "system", "read"))
		if err != nil {
			return nil, mapSystemEventRuleBindingErr(err)
		}
		bodies := systemBindingBodies(bs)
		pts, ids, off := make([]string, len(bodies)), make([]string, len(bodies)), make([]bool, len(bodies))
		for i, b := range bodies {
			pts[i], ids[i], off[i] = b.Point, b.PointID, b.Official
		}
		acts, err := a.bindingActionsFor(ctx, gw, a.systemBindingGate, pts, ids, off)
		if err != nil {
			return nil, err
		}
		out := &systemBindingsViewOutput{}
		out.Body.Bindings = make([]systemBindingViewRow, 0, len(bodies))
		for i, b := range bodies {
			out.Body.Bindings = append(out.Body.Bindings, systemBindingViewRow{Binding: b, Actions: acts[i]})
		}
		out.Body.BindPoints = a.bindPointsFor(ctx, a.systemBindingGate, "standard", "system")
		return out, nil
	})
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "get-standard-system-event-rules-view",
		Method:      http.MethodGet,
		Path:        "/views/standards/{namespace}/{id}/system-event-rules",
		Summary:     "Read the system event rules bound to a standard, with what the caller may do",
		Description: "The standard's system event rules exactly as its system event rules list answers them, and whether the caller may bind, override and unbind there. Gated by standard:read.",
	}, "standard", "read"), func(ctx context.Context, in *standardPathInput) (*effectiveSystemEventRulesViewOutput, error) {
		es, err := gw.EffectiveSystemEventRulesForStandard(ctx, in.ID)
		if err != nil {
			return nil, mapSystemEventRuleBindingErr(err)
		}
		out := &effectiveSystemEventRulesViewOutput{}
		out.Body.SystemEventRules = toEffectiveSystemBodies(es)
		if out.Body.Actions, err = a.entityActions(ctx, gw, a.systemBindingGate, "standard", ""); err != nil {
			return nil, err
		}
		return out, nil
	})
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "get-system-system-event-rules-view",
		Method:      http.MethodGet,
		Path:        "/views/systems/{name}/system-event-rules",
		Summary:     "Read the system event rules bound to a system, with what the caller may do",
		Description: "The system's system event rules exactly as its system event rules list answers them, and whether the caller may bind, override and unbind there. Out of the caller's system read scope is a 404. Gated by system:read.",
	}, "system", "read"), func(ctx context.Context, in *systemPathInput) (*effectiveSystemEventRulesViewOutput, error) {
		es, err := gw.EffectiveSystemEventRulesForSystem(ctx, in.Name, a.scopeFor(ctx, "system", "read"))
		if err != nil {
			return nil, mapSystemEventRuleBindingErr(err)
		}
		out := &effectiveSystemEventRulesViewOutput{}
		out.Body.SystemEventRules = toEffectiveSystemBodies(es)
		id, err := a.ownerID(ctx, gw, "system", in.Name)
		if err != nil {
			return nil, mapSystemEventRuleBindingErr(err)
		}
		if out.Body.Actions, err = a.entityActions(ctx, gw, a.systemBindingGate, "system", id); err != nil {
			return nil, err
		}
		return out, nil
	})
}

func (c calcCatalog) registerBindingViews(api huma.API, a *authenticator, gw storage.Gateway) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "get-" + c.op + "-bindings-view",
		Method:      http.MethodGet,
		Path:        "/views" + c.path + "/{namespace}/{name}/bindings",
		Summary:     "Read a " + c.noun + "'s bindings, with what the caller may do",
		Description: "A " + c.noun + "'s bindings exactly as its bindings list answers them, each with what the caller may do to it, and the points the caller may bind it at. Gated by rule:read.",
	}, "rule", "read"), func(ctx context.Context, in *calcRuleNameInput) (*calcBindingsViewOutput, error) {
		bs, err := gw.ListCalcRuleBindings(ctx, c.kind, in.Name, a.scopeFor(ctx, c.owner, "read"))
		if err != nil {
			return nil, mapCalcRuleBindingErr(err)
		}
		bodies := calcBindingBodies(bs)
		pts, ids, off := make([]string, len(bodies)), make([]string, len(bodies)), make([]bool, len(bodies))
		for i, b := range bodies {
			pts[i], ids[i], off[i] = b.Point, b.PointID, b.Official
		}
		acts, err := a.bindingActionsFor(ctx, gw, c.gate(a), pts, ids, off)
		if err != nil {
			return nil, err
		}
		out := &calcBindingsViewOutput{}
		out.Body.Bindings = make([]calcBindingViewRow, 0, len(bodies))
		for i, b := range bodies {
			out.Body.Bindings = append(out.Body.Bindings, calcBindingViewRow{Binding: b, Actions: acts[i]})
		}
		out.Body.BindPoints = a.bindPointsFor(ctx, c.gate(a), c.broad, c.narrow)
		return out, nil
	})

	collection := "/" + c.op + "s"
	broadPath, narrowPath := "/views/products/{namespace}/{id}"+collection, "/views/components/{name}"+collection
	if c.kind == rules.OwnerSystem {
		broadPath, narrowPath = "/views/standards/{namespace}/{id}"+collection, "/views/systems/{name}"+collection
	}
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "get-" + c.broad + "-" + c.op + "s-view",
		Method:      http.MethodGet,
		Path:        broadPath,
		Summary:     "Read the " + c.noun + "s bound to a " + c.broad + ", with what the caller may do",
		Description: "The " + c.broad + "'s " + c.noun + "s exactly as its " + c.noun + "s list answers them, and whether the caller may bind, override and unbind there. Gated by " + c.broad + ":read.",
	}, c.broad, "read"), func(ctx context.Context, in *calcPointPathInput) (*effectiveCalcRulesViewOutput, error) {
		es, err := gw.EffectiveCalcRulesForPoint(ctx, c.kind, in.ID)
		if err != nil {
			return nil, mapCalcRuleBindingErr(err)
		}
		out := &effectiveCalcRulesViewOutput{}
		out.Body.CalcRules = toEffectiveCalcBodies(es)
		if out.Body.Actions, err = a.entityActions(ctx, gw, c.gate(a), c.broad, ""); err != nil {
			return nil, err
		}
		return out, nil
	})
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "get-" + c.narrow + "-" + c.op + "s-view",
		Method:      http.MethodGet,
		Path:        narrowPath,
		Summary:     "Read the " + c.noun + "s bound to a " + c.narrow + ", with what the caller may do",
		Description: "The " + c.narrow + "'s " + c.noun + "s exactly as its " + c.noun + "s list answers them, and whether the caller may bind, override and unbind there. Out of the caller's " + c.narrow + " read scope is a 404. Gated by " + c.narrow + ":read.",
	}, c.narrow, "read"), func(ctx context.Context, in *calcOwnerPathInput) (*effectiveCalcRulesViewOutput, error) {
		es, err := gw.EffectiveCalcRulesForOwner(ctx, c.kind, in.Name, a.scopeFor(ctx, c.narrow, "read"))
		if err != nil {
			return nil, mapCalcRuleBindingErr(err)
		}
		out := &effectiveCalcRulesViewOutput{}
		out.Body.CalcRules = toEffectiveCalcBodies(es)
		id, err := a.ownerID(ctx, gw, c.narrow, in.Name)
		if err != nil {
			return nil, mapCalcRuleBindingErr(err)
		}
		if out.Body.Actions, err = a.entityActions(ctx, gw, c.gate(a), c.narrow, id); err != nil {
			return nil, err
		}
		return out, nil
	})
}
