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

// calcOverridesBody is a calc rule binding's overrides as the API returns
// them: each one set is the value it holds; an absent one inherits.
type calcOverridesBody struct {
	Enabled *bool           `json:"enabled,omitempty" required:"false" doc:"Whether the rule computes here; absent inherits (the rule's own enabled is still the global switch)"`
	Reduce  *calcReduceBody `json:"reduce,omitempty" required:"false" doc:"The reduce here, the rule's whole expression over its own inputs for these owners; absent inherits"`
}

// calcReduceInput is an overriding reduce as a binding body gives it: {expr},
// or, on a patch, an empty object {} that inherits the rule's again (the
// shape an event rule binding's criteria take).
type calcReduceInput struct {
	Expr string `json:"expr,omitempty" required:"false" doc:"An expression over the rule's inputs by alias yielding its output key's type; absent, on a patch, inherits the rule's reduce again"`
}

type calcRuleBindingBody struct {
	ID            string            `json:"id" doc:"The binding's uuid"`
	Rule          string            `json:"rule" doc:"The rule it binds, by name"`
	RuleNamespace string            `json:"rule_namespace" doc:"The rule's namespace"`
	Point         string            `json:"point" enum:"product,component,standard,system" doc:"What the binding names: a product (every component built from it) or a component for a component rule; a standard (every system built to it) or a system for a system rule"`
	PointName     string            `json:"point_name" doc:"The point, by name"`
	PointID       string            `json:"point_id,omitempty" doc:"The point's uuid (a product's, component's, standard's or system's). Two components or systems may share a name, so a client matches a point by this"`
	Address       string            `json:"address" doc:"The binding's address in the bindings routes: its point and name (product:<name>, component:<name>, standard:<name>, system:<name>)"`
	Official      bool              `json:"official" doc:"Shipped with the platform: it takes overrides, and is disabled rather than deleted"`
	Overrides     calcOverridesBody `json:"overrides" doc:"What the binding overrides of its rule; an absent field inherits"`
	CreatedAt     time.Time         `json:"created_at"`
	UpdatedAt     time.Time         `json:"updated_at"`
}

func toCalcRuleBindingBody(b *storage.CalcRuleBinding) calcRuleBindingBody {
	out := calcRuleBindingBody{ID: b.ID, Rule: b.Rule, RuleNamespace: b.RuleNamespace, Point: b.Point, PointName: b.PointName, PointID: b.PointID, Official: b.Official,
		Address: b.Point + ":" + b.PointName, Overrides: calcOverridesBody{Enabled: b.Overrides.Enabled},
		CreatedAt: b.CreatedAt, UpdatedAt: b.UpdatedAt}
	if r := b.Overrides.Reduce; r != nil {
		out.Overrides.Reduce = &calcReduceBody{Expr: r.Expr}
	}
	return out
}

type listCalcRuleBindingsOutput struct {
	Body struct {
		Bindings []calcRuleBindingBody `json:"bindings"`
	}
}

// calcBindingBodies renders bindings as the routes return them.
func calcBindingBodies(bs []storage.CalcRuleBinding) []calcRuleBindingBody {
	out := make([]calcRuleBindingBody, 0, len(bs))
	for i := range bs {
		out = append(out, toCalcRuleBindingBody(&bs[i]))
	}
	return out
}

// gate is the catalog's binding gate as the shared helpers take it.
func (c calcCatalog) gate(a *authenticator) bindGate {
	return func(ctx context.Context, point string) error { return a.calcBindingGate(ctx, c, point) }
}

type calcRuleBindingOutput struct{ Body calcRuleBindingBody }

type calcRuleBindingPathInput struct {
	Name    string `path:"name" doc:"The rule's name"`
	Binding string `path:"binding" example:"product:generic-device" doc:"The binding, by its point (product:<name>, component:<name>, standard:<name>, system:<name>) or its uuid; a component or system by name resolves among those you can read, and a name two of them share is refused, listing them"`
}

type createCalcRuleBindingInput struct {
	Name string `path:"name" doc:"The rule's name"`
	Body struct {
		Product   string           `json:"product,omitempty" required:"false" doc:"A component rule: bind every component built from this product, by name or uuid; give exactly one point"`
		Component string           `json:"component,omitempty" required:"false" doc:"A component rule: bind this component, by name"`
		Standard  string           `json:"standard,omitempty" required:"false" doc:"A system rule: bind every system built to this standard, by name or uuid"`
		System    string           `json:"system,omitempty" required:"false" doc:"A system rule: bind this system, by name"`
		Enabled   *bool            `json:"enabled,omitempty" required:"false" doc:"Override whether the rule computes here"`
		Reduce    *calcReduceInput `json:"reduce,omitempty" required:"false" doc:"Override the reduce here: an expression over the rule's own inputs yielding its output's type"`
	}
}

type updateCalcRuleBindingInput struct {
	Name    string `path:"name" doc:"The rule's name"`
	Binding string `path:"binding" example:"product:generic-device" doc:"The binding, by its point (product:<name>, component:<name>, standard:<name>, system:<name>) or its uuid; a component or system by name resolves among those you can read, and a name two of them share is refused, listing them"`
	Body    struct {
		Enabled *bool            `json:"enabled,omitempty" required:"false" nullable:"true" doc:"Whether the rule computes here; null inherits again"`
		Reduce  *calcReduceInput `json:"reduce,omitempty" required:"false" doc:"The reduce here, {expr}; an empty object {} or null inherits again"`
	}
	RawBody []byte
}

// calcPointPathInput is a product (a component rule's point) or a standard
// (a system rule's), by name or uuid.
type calcPointPathInput struct {
	ID string `path:"id" doc:"The product (for component calc rules) or standard (for system calc rules), by name or uuid" example:"generic-device"`
}

// calcOwnerPathInput is a component or a system, by name.
type calcOwnerPathInput struct {
	Name string `path:"name" doc:"The component (for component calc rules) or system (for system calc rules), by name or dotted address"`
}

type effectiveCalcRuleBody struct {
	Rule          string                        `json:"rule" doc:"The rule, by name"`
	RuleNamespace string                        `json:"rule_namespace"`
	OutputKey     string                        `json:"output_key" doc:"The key the rule writes"`
	Enabled       bool                          `json:"enabled" doc:"Whether the rule computes here: the rule enabled and no override disabling it"`
	Reduce        calcReduceBody                `json:"reduce" doc:"The reduce in force here"`
	Fields        map[string]effectiveFieldBody `json:"fields" doc:"Where each overridable field (enabled, reduce) came from: inherited from the rule, or overridden by a binding"`
	BoundVia      []string                      `json:"bound_via" doc:"The points binding the rule here: product, component, standard, system"`
	CalcError     *calcErrorBody                `json:"calc_error,omitempty" required:"false" doc:"Why the reduce in force here does not compile against the catalogs as they are now; absent when it compiles"`
	HereBindingID string                        `json:"here_binding_id,omitempty" doc:"The binding at the point read, when the rule has one there: the binding an override here writes to"`
	HereOfficial  bool                          `json:"here_binding_official,omitempty" doc:"The binding at the point read ships with the platform: overridden, never removed"`
}

type listEffectiveCalcRulesOutput struct {
	Body struct {
		CalcRules []effectiveCalcRuleBody `json:"calc_rules"`
	}
}

func toEffectiveCalcBodies(es []storage.EffectiveCalcRule) []effectiveCalcRuleBody {
	out := make([]effectiveCalcRuleBody, 0, len(es))
	for _, e := range es {
		b := effectiveCalcRuleBody{Rule: e.Rule.Name, RuleNamespace: catalogNamespaceOf(e.Rule.Official), OutputKey: e.Rule.OutputKey,
			Enabled: e.Rule.Enabled, Reduce: calcReduceBody{Expr: e.Rule.Reduce.Expr}, Fields: map[string]effectiveFieldBody{}, BoundVia: e.BoundVia}
		if f := e.Rule.CalcError; f != nil {
			b.CalcError = &calcErrorBody{Field: f.Field, Line: f.Line, Column: f.Column, Message: f.Message, Code: f.Code}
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

// calcBindingGate is the permission a calc rule binding write takes beyond
// rule:read, by its point: the point's own write permission (product:update,
// component:update scoped to the component, standard:update, system:update
// scoped to the system); a product or standard binding also takes an
// all-scope grant, since it reaches owners past any one scope (the Gateway
// holds the same line).
func (a *authenticator) calcBindingGate(ctx context.Context, c calcCatalog, point string) error {
	if !a.allows(ctx, "rule", "read") {
		return huma.Error403Forbidden("binding a calc rule takes rule:read")
	}
	if !a.allows(ctx, point, "update") {
		return huma.Error403Forbidden("binding a calc rule to a " + point + " takes " + point + ":update")
	}
	if point == c.broad && !a.scopeFor(ctx, c.owner, "update").All {
		return huma.Error403Forbidden("binding a calc rule to a " + point + " reaches every " + c.owner + " of it, so it takes an all-scope grant")
	}
	return nil
}

// registerCalcRuleBindingRoutes wires calc rule bindings (#3256), one set per
// tier, the shape event rule bindings have: a rule computes on the owners a
// binding reaches, and a binding may override the rule there. Reading a
// rule's bindings takes rule:read, a point's or an owner's effective rules
// the read of that point or owner (the owner's scoped); writing a binding
// takes rule:read plus the point's own write permission.
func registerCalcRuleBindingRoutes(api huma.API, a *authenticator, gw storage.Gateway) {
	for _, c := range calcCatalogs {
		c.registerBindings(api, a, gw)
	}
}

func (c calcCatalog) registerBindings(api huma.API, a *authenticator, gw storage.Gateway) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-" + c.op + "-binding",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        c.path + "/{namespace}/{name}/bindings",
		Summary:     "List a " + c.noun + "'s bindings",
		Description: "Lists where a rule is bound: its " + c.broad + " bindings (every " + c.owner + " of the " + c.broad + ") and its " + c.narrow + " bindings on " + c.narrow + "s the caller may read, each with its overrides. Gated by rule:read.",
	}, "rule", "read"), func(ctx context.Context, in *calcRuleNameInput) (*listCalcRuleBindingsOutput, error) {
		bs, err := gw.ListCalcRuleBindings(ctx, c.kind, in.Name, a.scopeFor(ctx, c.owner, "read"))
		if err != nil {
			return nil, mapCalcRuleBindingErr(err)
		}
		out := &listCalcRuleBindingsOutput{}
		out.Body.Bindings = calcBindingBodies(bs)
		return out, nil
	})

	fit := "every input key must be one the " + c.broad + " reports (its contract declares it, its driver emits it, a component calc rule derives it, or a probe lands it on its components' endpoints: a key only some transports' probes land, such as tcp-connect-time, needs an endpoint on such a transport), as must a component's product or its own endpoints' drivers"
	reduceRead := ""
	if c.kind == rules.OwnerSystem {
		fit = "a rule reading its members' keys needs slots for members to fill, declared by the standard (for a system, on it or its standard)"
		reduceRead = " An overriding reduce reads every member's keys, so it also takes component:read over the members it reads, else a 403: every member of the system on a system binding, an all-scope grant on a standard binding (every member of every system built to it, now and later)."
	}
	huma.Register(api, a.gatedEither(huma.Operation{
		OperationID:   "create-" + c.op + "-binding",
		Method:        http.MethodPost,
		Path:          c.path + "/{namespace}/{name}/bindings",
		DefaultStatus: http.StatusCreated,
		Summary:       "Bind a " + c.noun,
		Description:   "Binds a rule to exactly one point: a " + c.broad + " (every " + c.owner + " of it) or a " + c.narrow + ", with any overrides of its enabled and its reduce there. The rule must fit the point: " + fit + ", else a 422 naming the key. An enabled rule may not share its output key with another enabled rule where their bindings could meet on one " + c.owner + ": two rules writing one key split it by " + c.broad + " or by " + c.narrow + ", never both (a 422 naming the other rule). A second binding of the rule to one point is a 409. Every " + c.owner + " the binding reaches computes on the next tick over the values already stored; one reached through both its " + c.broad + " and its own binding computes once. An overriding reduce compiles as the rule's own does (a 422 at body.reduce.expr), and one reading a variable takes variable:read over where it computes." + reduceRead + " Audited. Gated by rule:read plus " + c.broad + ":update for a " + c.broad + " or " + c.narrow + ":update (scoped to the " + c.narrow + ") for a " + c.narrow + "; a " + c.broad + " binding also takes " + c.owner + ":update on an all-scope grant.",
	}, []string{c.narrow, "update"}, []string{c.broad, "update"}), func(ctx context.Context, in *createCalcRuleBindingInput) (*calcRuleBindingOutput, error) {
		b := in.Body
		point := c.broad
		if b.Component != "" || b.System != "" {
			point = c.narrow
		}
		if err := a.calcBindingGate(ctx, c, point); err != nil {
			return nil, err
		}
		spec := storage.CalcRuleBindingSpec{
			CalcRulePoint: storage.CalcRulePoint{Product: b.Product, Component: b.Component, Standard: b.Standard, System: b.System},
			Overrides:     storage.CalcRuleOverrides{Enabled: b.Enabled},
			VariableRead:  a.scopeFor(ctx, "variable", "read"),
		}
		if b.Reduce != nil {
			spec.Overrides.Reduce = &rules.CalcReduce{Expr: b.Reduce.Expr}
		}
		created, err := gw.CreateCalcRuleBinding(ctx, actorID(ctx), c.kind, in.Name, spec,
			a.scopeFor(ctx, c.owner, "read"), a.scopeFor(ctx, c.owner, "update"), a.scopeFor(ctx, "component", "read"))
		if err != nil {
			return nil, mapCalcRuleBindingCreateErr(err)
		}
		return &calcRuleBindingOutput{Body: toCalcRuleBindingBody(created)}, nil
	})

	huma.Register(api, a.gatedEither(huma.Operation{
		OperationID: "update-" + c.op + "-binding",
		Method:      http.MethodPatch,
		Path:        c.path + "/{namespace}/{name}/bindings/{binding}",
		Summary:     "Override a " + c.noun + " where it is bound",
		Description: "Patches a binding's overrides: an absent field is unchanged, null (for the reduce, null or an empty object {}) inherits the rule's value again, and a value overrides it. A reduce compiles on the rule's inputs and output (a 422 at body.reduce.expr with its line and column). Every " + c.owner + " the binding reaches computes again on the next tick; one an override turns the rule off on drops the rule's state there." + reduceRead + " An official rule's bindings take overrides like any other. Audited. Gated by rule:read plus the binding point's write permission: " + c.broad + ":update with " + c.owner + ":update on an all-scope grant for a " + c.broad + " binding, " + c.narrow + ":update (scoped to the " + c.narrow + ") for a " + c.narrow + " binding.",
	}, []string{c.narrow, "update"}, []string{c.broad, "update"}), func(ctx context.Context, in *updateCalcRuleBindingInput) (*calcRuleBindingOutput, error) {
		cur, err := gw.GetCalcRuleBinding(ctx, c.kind, in.Name, in.Binding, a.scopeFor(ctx, c.owner, "read"))
		if err != nil {
			return nil, mapCalcRuleBindingErr(err)
		}
		if err := a.calcBindingGate(ctx, c, cur.Point); err != nil {
			return nil, err
		}
		patch, err := calcBindingPatchFrom(in)
		if err != nil {
			return nil, err
		}
		patch.VariableRead = a.scopeFor(ctx, "variable", "read")
		updated, err := gw.UpdateCalcRuleBinding(ctx, actorID(ctx), c.kind, in.Name, in.Binding, patch,
			a.scopeFor(ctx, c.owner, "read"), a.scopeFor(ctx, c.owner, "update"), a.scopeFor(ctx, "component", "read"))
		if err != nil {
			return nil, mapCalcRuleBindingErr(err)
		}
		return &calcRuleBindingOutput{Body: toCalcRuleBindingBody(updated)}, nil
	})

	huma.Register(api, a.gatedEither(removes(removalHard, huma.Operation{
		OperationID:   "delete-" + c.op + "-binding",
		Method:        http.MethodDelete,
		Path:          c.path + "/{namespace}/{name}/bindings/{binding}",
		DefaultStatus: http.StatusNoContent,
		Summary:       "Unbind a " + c.noun,
		Description:   "Removes a binding: the rule no longer computes where only it reached, and its state and pending work there go; a " + c.owner + " still reached through its other point computes again under it. A shipped binding cannot be deleted (409): disable it with an override instead. Audited. Gated by rule:read plus the binding point's write permission: " + c.broad + ":update with " + c.owner + ":update on an all-scope grant for a " + c.broad + " binding, " + c.narrow + ":update (scoped to the " + c.narrow + ") for a " + c.narrow + " binding.",
	}), []string{c.narrow, "update"}, []string{c.broad, "update"}), func(ctx context.Context, in *calcRuleBindingPathInput) (*struct{}, error) {
		cur, err := gw.GetCalcRuleBinding(ctx, c.kind, in.Name, in.Binding, a.scopeFor(ctx, c.owner, "read"))
		if err != nil {
			return nil, mapCalcRuleBindingErr(err)
		}
		if err := a.calcBindingGate(ctx, c, cur.Point); err != nil {
			return nil, err
		}
		if err := gw.DeleteCalcRuleBinding(ctx, actorID(ctx), c.kind, in.Name, in.Binding,
			a.scopeFor(ctx, c.owner, "read"), a.scopeFor(ctx, c.owner, "update")); err != nil {
			return nil, mapCalcRuleBindingErr(err)
		}
		return nil, nil
	})

	collection := "/" + c.op + "s"
	broadPath, broadOp := "/products/{namespace}/{id}"+collection, "list-product-"+c.op+"s"
	narrowPath, narrowOp := "/components/{name}"+collection, "list-component-"+c.op+"s"
	if c.kind == rules.OwnerSystem {
		broadPath, broadOp = "/standards/{namespace}/{id}"+collection, "list-standard-"+c.op+"s"
		narrowPath, narrowOp = "/systems/{name}"+collection, "list-system-"+c.op+"s"
	}
	huma.Register(api, a.gated(huma.Operation{
		OperationID: broadOp,
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        broadPath,
		Summary:     "List the " + c.noun + "s bound to a " + c.broad,
		Description: "Lists every rule bound to the " + c.broad + " as its " + c.broad + " binding makes it: each overridable field's value (enabled, reduce), and whether it is inherited from the rule or overridden by the binding. Gated by " + c.broad + ":read.",
	}, c.broad, "read"), func(ctx context.Context, in *calcPointPathInput) (*listEffectiveCalcRulesOutput, error) {
		es, err := gw.EffectiveCalcRulesForPoint(ctx, c.kind, in.ID)
		if err != nil {
			return nil, mapCalcRuleBindingErr(err)
		}
		out := &listEffectiveCalcRulesOutput{}
		out.Body.CalcRules = toEffectiveCalcBodies(es)
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: narrowOp,
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        narrowPath,
		Summary:     "List the " + c.noun + "s bound to a " + c.narrow,
		Description: "Lists every rule bound to the " + c.narrow + " (through its own binding or its " + c.broad + "'s) as those bindings make it: each overridable field's value, and whether it is inherited from the rule or overridden by a binding, and which. The " + c.narrow + " is read within the caller's " + c.narrow + " read scope (out of scope is a 404). Gated by " + c.narrow + ":read.",
	}, c.narrow, "read"), func(ctx context.Context, in *calcOwnerPathInput) (*listEffectiveCalcRulesOutput, error) {
		es, err := gw.EffectiveCalcRulesForOwner(ctx, c.kind, in.Name, a.scopeFor(ctx, c.narrow, "read"))
		if err != nil {
			return nil, mapCalcRuleBindingErr(err)
		}
		out := &listEffectiveCalcRulesOutput{}
		out.Body.CalcRules = toEffectiveCalcBodies(es)
		return out, nil
	})
}

// calcBindingPatchFrom reads a PATCH body three ways per field: absent leaves
// it, JSON null (an empty object for the reduce) clears it, a value sets it.
func calcBindingPatchFrom(in *updateCalcRuleBindingInput) (storage.CalcRuleBindingPatch, error) {
	var named map[string]json.RawMessage
	if len(in.RawBody) > 0 {
		if err := json.Unmarshal(in.RawBody, &named); err != nil {
			return storage.CalcRuleBindingPatch{}, huma.Error422UnprocessableEntity("the body is not a JSON object")
		}
	}
	_, hasEnabled := named["enabled"]
	_, hasReduce := named["reduce"]
	p := storage.CalcRuleBindingPatch{Enabled: storage.PatchField[bool]{Set: hasEnabled, Value: in.Body.Enabled}}
	p.Reduce.Set = hasReduce
	if r := in.Body.Reduce; r != nil && r.Expr != "" {
		p.Reduce.Value = &rules.CalcReduce{Expr: r.Expr}
	}
	return p, nil
}

// mapCalcRuleBindingCreateErr is mapCalcRuleBindingErr for a create, whose
// owner is named in the body: an unknown one is a 422, as an unknown body
// reference always is.
func mapCalcRuleBindingCreateErr(err error) error {
	if errors.Is(err, storage.ErrComponentNotFound) {
		return huma.Error422UnprocessableEntity("component not found")
	}
	if errors.Is(err, storage.ErrSystemNotFound) {
		return huma.Error422UnprocessableEntity("system not found")
	}
	return mapCalcRuleBindingErr(err)
}

func mapCalcRuleBindingErr(err error) error {
	if refErr, ok := mapRefErr(err); ok {
		return refErr
	}
	switch {
	case errors.Is(err, storage.ErrCalcRuleBindingOfficial):
		return huma.Error409Conflict("a shipped binding cannot be deleted; disable it with an override")
	case errors.Is(err, storage.ErrCalcRuleNotFound):
		return huma.Error404NotFound("calc rule not found")
	case errors.Is(err, storage.ErrCalcRuleBindingNotFound):
		return huma.Error404NotFound("calc rule binding not found")
	case errors.Is(err, storage.ErrComponentNotFound):
		return huma.Error404NotFound("component not found")
	case errors.Is(err, storage.ErrSystemNotFound):
		return huma.Error404NotFound("system not found")
	case errors.Is(err, storage.ErrTypeNotFound), errors.Is(err, storage.ErrUnknownStandard):
		return huma.Error404NotFound("binding point not found")
	case errors.Is(err, storage.ErrCalcRuleForbidden):
		return huma.Error403Forbidden("a product or standard binding reaches past any one scope, so it takes an all-scope grant")
	case errors.Is(err, storage.ErrComponentForbidden):
		return huma.Error403Forbidden("binding a calc rule to this component takes component:update over it")
	case errors.Is(err, storage.ErrSystemForbidden):
		return huma.Error403Forbidden("binding a calc rule to this system takes system:update over it")
	case errors.Is(err, storage.ErrCalcRuleReduceForbidden):
		return huma.Error403Forbidden("an overriding reduce reads every member's keys, so it takes component:read over every member: an all-scope grant on a standard binding")
	case errors.Is(err, storage.ErrCriteriaVariableForbidden):
		return huma.Error403Forbidden("a reduce that reads a variable takes variable:read over every owner it computes on: all-scope for a product or standard binding")
	case errors.Is(err, storage.ErrCalcRuleBindingExists):
		return huma.Error409Conflict("the rule is already bound there")
	case errors.Is(err, storage.ErrCalcRuleBindingUnfit):
		return huma.Error422UnprocessableEntity(err.Error())
	case errors.Is(err, storage.ErrCalcRuleBindingInvalid), errors.Is(err, storage.ErrCalcRuleInvalid):
		var ce *rules.CalcError
		if errors.As(err, &ce) {
			return calcProblem(ce)
		}
		var cr *rules.CriteriaError
		if errors.As(err, &cr) {
			return criteriaProblem(cr)
		}
		return huma.Error422UnprocessableEntity(err.Error())
	}
	return huma.Error500InternalServerError("calc rule binding operation failed")
}
