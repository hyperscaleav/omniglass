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

// systemOverridesBody is a system event rule binding's overrides as the API
// returns them: each one set is the value it holds; an absent one inherits.
type systemOverridesBody struct {
	Enabled       *bool         `json:"enabled,omitempty" required:"false" doc:"Whether the rule evaluates here; absent inherits (the rule's own enabled is still the global switch)"`
	Severity      *string       `json:"severity,omitempty" required:"false" doc:"The severity level the system's alarm opens at here, by name; absent inherits"`
	FireCriteria  *criteriaBody `json:"fire_criteria,omitempty" required:"false" doc:"The fire criteria here, {expr}; absent inherits"`
	ClearCriteria *criteriaBody `json:"clear_criteria,omitempty" required:"false" doc:"The clear criteria here, {expr}; absent inherits"`
	FireSustain   *string       `json:"fire_sustain,omitempty" required:"false" doc:"The fire sustain here, a Go duration; absent inherits"`
	ClearSustain  *string       `json:"clear_sustain,omitempty" required:"false" doc:"The clear sustain here, a Go duration; absent inherits"`
}

// exprBody is an expression as a criteria object, nil for none.
func exprBody(s *string) *criteriaBody {
	if s == nil {
		return nil
	}
	return &criteriaBody{Expr: *s}
}

// exprInput is a criterion as a system event rule's body gives it, {expr}:
// the short form {op, value} compares one sample key, which a rule over
// slots has none of.
type exprInput struct {
	Expr string `json:"expr,omitempty" required:"false" doc:"The criterion, an expression over the standard's slots yielding true or false; an empty object names none"`
}

// exprOf is a criteria object's expression, nil for none: an empty object
// names no expression, which on a binding inherits.
func exprOf(c *exprInput) *string {
	if c == nil || c.Expr == "" {
		return nil
	}
	return &c.Expr
}

// nonEmpty is s, nil when it is empty.
func nonEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// durationText is a duration as the API writes it, nil for none.
func durationText(d *time.Duration) *string {
	if d == nil {
		return nil
	}
	s := d.String()
	return &s
}

// durationFrom parses an optional Go duration for field, nil for none.
func durationFrom(field string, s *string) (*time.Duration, error) {
	if s == nil {
		return nil, nil
	}
	d, err := parseSustain(field, *s)
	if err != nil {
		return nil, err
	}
	return &d, nil
}

type systemEventRuleBindingBody struct {
	ID                string              `json:"id" doc:"The binding's uuid"`
	Rule              string              `json:"rule" doc:"The rule it binds, by name"`
	RuleNamespace     string              `json:"rule_namespace" doc:"The rule's namespace"`
	Point             string              `json:"point" enum:"platform,standard,system" doc:"What the binding names: the platform (every system), a standard (every system built to it) or a system"`
	Standard          string              `json:"standard,omitempty" doc:"The standard, by name, when the point is a standard"`
	StandardNamespace string              `json:"standard_namespace,omitempty" doc:"The standard's namespace, when the point is a standard"`
	System            string              `json:"system,omitempty" doc:"The system, by name, when the point is a system"`
	PointID           string              `json:"point_id" doc:"The point's uuid (a standard's or a system's; empty for the platform). Two systems may share a name, so a client matches a point by this"`
	PointName         string              `json:"point_name" doc:"The point, by name (platform for the platform)"`
	Address           string              `json:"address" doc:"The binding's address in the bindings routes: platform, or its point and name (standard:<name>, system:<name>)"`
	Official          bool                `json:"official" doc:"Shipped with the platform: it takes overrides, and is disabled rather than deleted"`
	Overrides         systemOverridesBody `json:"overrides" doc:"What the binding overrides of its rule; an absent field inherits"`
	CreatedAt         time.Time           `json:"created_at"`
	UpdatedAt         time.Time           `json:"updated_at"`
}

func toSystemEventRuleBindingBody(b *storage.SystemEventRuleBinding) systemEventRuleBindingBody {
	o := b.Overrides
	out := systemEventRuleBindingBody{ID: b.ID, Rule: b.Rule, RuleNamespace: b.RuleNamespace, Point: b.Point,
		Standard: b.Standard, StandardNamespace: b.StandardNamespace, System: b.System, Official: b.Official,
		Overrides: systemOverridesBody{Enabled: o.Enabled, Severity: o.Severity, FireCriteria: exprBody(o.FireCriteria), ClearCriteria: exprBody(o.ClearCriteria),
			FireSustain: durationText(o.FireSustain), ClearSustain: durationText(o.ClearSustain)},
		CreatedAt: b.CreatedAt, UpdatedAt: b.UpdatedAt}
	switch b.Point {
	case "platform":
		out.Address, out.PointName = "platform", "platform"
	case "system":
		out.Address, out.PointID, out.PointName = "system:"+b.System, b.SystemID, b.System
	default:
		out.Address, out.PointID, out.PointName = "standard:"+b.Standard, b.StandardID, b.Standard
	}
	return out
}

// systemBindingBodies renders bindings as the routes return them.
func systemBindingBodies(bs []storage.SystemEventRuleBinding) []systemEventRuleBindingBody {
	out := make([]systemEventRuleBindingBody, 0, len(bs))
	for i := range bs {
		out = append(out, toSystemEventRuleBindingBody(&bs[i]))
	}
	return out
}

type listSystemEventRuleBindingsOutput struct {
	Body struct {
		Bindings []systemEventRuleBindingBody `json:"bindings"`
	}
}

type systemEventRuleBindingOutput struct{ Body systemEventRuleBindingBody }

type systemEventRuleBindingPathInput struct {
	Name    string `path:"name" doc:"The rule's name" example:"no-picture-main-display"`
	Binding string `path:"binding" example:"standard:meeting-room" doc:"The binding, by its point (platform, standard:<name>, system:<name>) or its uuid; a component or system by name resolves among those you can read, and a name two of them share is refused, listing them"`
}

type createSystemEventRuleBindingInput struct {
	Name string `path:"name" doc:"The rule's name" example:"no-picture-main-display"`
	Body struct {
		Platform      bool       `json:"platform,omitempty" required:"false" doc:"Bind every system, now and later; give exactly one of platform, standard and system. Criteria in force at the platform read only each and system, since no slot is on every system"`
		Standard      string     `json:"standard,omitempty" required:"false" doc:"Bind every system built to this standard, by name or uuid; give exactly one of platform, standard and system"`
		System        string     `json:"system,omitempty" required:"false" doc:"Bind this system, by name"`
		Enabled       *bool      `json:"enabled,omitempty" required:"false" doc:"Override whether the rule evaluates here"`
		Severity      *string    `json:"severity,omitempty" required:"false" doc:"Override the severity level the system's alarm opens at here, by name"`
		FireCriteria  *exprInput `json:"fire_criteria,omitempty" required:"false" doc:"Override the fire criteria here, {expr}"`
		ClearCriteria *exprInput `json:"clear_criteria,omitempty" required:"false" doc:"Override the clear criteria here, {expr}"`
		FireSustain   *string    `json:"fire_sustain,omitempty" required:"false" doc:"Override the fire sustain here, a Go duration"`
		ClearSustain  *string    `json:"clear_sustain,omitempty" required:"false" doc:"Override the clear sustain here, a Go duration"`
	}
}

type updateSystemEventRuleBindingInput struct {
	Name    string `path:"name" doc:"The rule's name" example:"no-picture-main-display"`
	Binding string `path:"binding" example:"standard:meeting-room" doc:"The binding, by its point (platform, standard:<name>, system:<name>) or its uuid; a component or system by name resolves among those you can read, and a name two of them share is refused, listing them"`
	Body    struct {
		Enabled       *bool      `json:"enabled,omitempty" required:"false" nullable:"true" doc:"Whether the rule evaluates here; null inherits again"`
		Severity      *string    `json:"severity,omitempty" required:"false" nullable:"true" doc:"The severity level the system's alarm opens at here, by name; null inherits again"`
		FireCriteria  *exprInput `json:"fire_criteria,omitempty" required:"false" doc:"The fire criteria here, {expr}; an empty object {} inherits again"`
		ClearCriteria *exprInput `json:"clear_criteria,omitempty" required:"false" doc:"The clear criteria here, {expr}; an empty object {} inherits again"`
		FireSustain   *string    `json:"fire_sustain,omitempty" required:"false" nullable:"true" doc:"The fire sustain here, a Go duration; null inherits again"`
		ClearSustain  *string    `json:"clear_sustain,omitempty" required:"false" nullable:"true" doc:"The clear sustain here, a Go duration; null inherits again"`
	}
	RawBody []byte
}

type effectiveSystemEventRuleBody struct {
	Rule           string                        `json:"rule" doc:"The rule, by name"`
	RuleID         string                        `json:"rule_id" doc:"The rule's uuid, which stays the same when the rule is renamed"`
	RuleNamespace  string                        `json:"rule_namespace"`
	Official       bool                          `json:"official" doc:"Shipped with the platform: read-only, overridden per binding"`
	Label          string                        `json:"label,omitempty"`
	Description    string                        `json:"description,omitempty"`
	Enabled        bool                          `json:"enabled" doc:"Whether the rule evaluates here: the rule enabled and no override disabling it"`
	Severity       string                        `json:"severity,omitempty" doc:"The severity level the system's alarm opens at here; absent, the rule writes its events alone"`
	FireCriteria   criteriaBody                  `json:"fire_criteria"`
	ClearCriteria  *criteriaBody                 `json:"clear_criteria,omitempty" doc:"Absent, the negation of fire_criteria"`
	FireSustain    string                        `json:"fire_sustain" doc:"How long the fire criteria must hold here, a Go duration"`
	ClearSustain   string                        `json:"clear_sustain" doc:"How long the clear criteria must hold here, a Go duration"`
	FireEventType  string                        `json:"fire_event_type"`
	ClearEventType string                        `json:"clear_event_type,omitempty"`
	Message        string                        `json:"message,omitempty"`
	Explains       []string                      `json:"explains"`
	Reads          []systemEventRuleReadBody     `json:"reads" doc:"The keys the rule's own criteria read on each slot"`
	Fields         map[string]effectiveFieldBody `json:"fields" doc:"Where each overridable field (enabled, severity, fire_criteria, clear_criteria, fire_sustain, clear_sustain) came from: inherited from the rule, or overridden by the binding at that point (platform, standard, system)"`
	BoundVia       []string                      `json:"bound_via" doc:"The points binding the rule here: platform, standard, system"`
	CriteriaError  *criteriaErrorBody            `json:"criteria_error,omitempty" required:"false" doc:"Why the criteria in force here do not compile against the standard (a slot it reads withdrawn), with the criteria, line and column when it has them; absent when they compile. While present the rule evaluates nothing here"`
	HereBindingID  string                        `json:"here_binding_id,omitempty" doc:"The binding at the point read (the standard, or the system), when the rule has one there: the binding an override here writes to"`
	HereOfficial   bool                          `json:"here_binding_official,omitempty" doc:"The binding at the point read ships with the platform: overridden, never removed"`
}

type listEffectiveSystemEventRulesOutput struct {
	Body struct {
		SystemEventRules []effectiveSystemEventRuleBody `json:"system_event_rules"`
	}
}

func toEffectiveSystemBodies(es []storage.EffectiveSystemEventRule) []effectiveSystemEventRuleBody {
	out := make([]effectiveSystemEventRuleBody, 0, len(es))
	for _, e := range es {
		r := e.Rule
		b := effectiveSystemEventRuleBody{Rule: r.Name, RuleID: r.ID, RuleNamespace: r.Namespace, Official: r.Official, Label: r.Label, Description: r.Description,
			Enabled: r.Enabled, Severity: r.Severity, FireCriteria: criteriaBody{Expr: r.FireCriteria}, ClearCriteria: exprBody(nonEmpty(r.ClearCriteria)),
			FireSustain: r.FireSustain.String(), ClearSustain: r.ClearSustain.String(),
			FireEventType: r.FireEventType, ClearEventType: r.ClearEventType, Message: r.Message, Explains: orEmpty(r.Explains),
			Reads: readBodies(r.Reads), Fields: map[string]effectiveFieldBody{}, BoundVia: orEmpty(e.BoundVia), CriteriaError: toCriteriaErrorBody(r.CriteriaError)}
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

// systemBindingGate is the permission a binding write takes beyond rule:read,
// by its point: standard:update on a standard, system:update on a system
// (scoped there by the Gateway), rule:update beside system:update at the
// platform; a standard or platform binding also takes an all-scope grant.
func (a *authenticator) systemBindingGate(ctx context.Context, point string) error {
	if !a.allows(ctx, "rule", "read") {
		return huma.Error403Forbidden("binding a system event rule takes rule:read")
	}
	// A platform binding applies the rule, or a change to it, to every system,
	// now and later: rule:update (#4250) and system:update, each on an
	// all-scope grant (the Gateway also holds it to an all-scope
	// component:read).
	if point == "platform" {
		if err := a.requireAt(ctx, "binding a system event rule at the platform takes rule:update", "rule", "update"); err != nil {
			return err
		}
		if !a.scopeFor(ctx, "system", "update").All {
			return huma.Error403Forbidden("binding a system event rule at the platform reaches every system, so it takes system:update on an all-scope grant")
		}
		return nil
	}
	if err := a.requireAt(ctx, "binding a system event rule to a "+point+" takes "+point+":update", point, "update"); err != nil {
		return err
	}
	// A standard binding reaches every system built to it, wherever it
	// sits, so it takes an all-scope grant (the Gateway holds the same line).
	if point == "standard" && !a.scopeFor(ctx, "system", "update").All {
		return huma.Error403Forbidden("binding a system event rule to a standard reaches every system built to it, so it takes an all-scope grant")
	}
	return nil
}

// registerSystemEventRuleBindingRoutes wires system event rule bindings
// (#3253): a rule applies on the systems a binding reaches (a standard's, or
// one system), and a binding may override the rule there. Reading a rule's
// bindings takes rule:read, a standard's or a system's effective rules the
// read of that standard or system (the system's scoped); writing a binding
// takes rule:read plus the point's own write permission, standard:update or
// system:update (scoped to the system), and at the platform system:update and
// rule:update, each on an all-scope grant.
func registerSystemEventRuleBindingRoutes(api huma.API, a *authenticator, gw storage.Gateway) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-system-event-rule-binding",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/system-event-rules/{namespace}/{name}/bindings",
		Summary:     "List a system event rule's bindings",
		Description: "Lists where a rule is bound: its platform binding (every system), its standard bindings (every system built to the standard) and its system bindings on systems the caller may read, each with its overrides. Gated by rule:read.",
	}, "rule", "read"), func(ctx context.Context, in *systemEventRuleNameInput) (*listSystemEventRuleBindingsOutput, error) {
		bs, err := gw.ListSystemEventRuleBindings(ctx, in.Name, a.scopeFor(ctx, "system", "read"))
		if err != nil {
			return nil, mapSystemEventRuleBindingErr(err)
		}
		out := &listSystemEventRuleBindingsOutput{}
		out.Body.Bindings = systemBindingBodies(bs)
		return out, nil
	})

	huma.Register(api, a.conditionalGated(a.gatedEither(huma.Operation{
		OperationID:   "create-system-event-rule-binding",
		Method:        http.MethodPost,
		Path:          "/system-event-rules/{namespace}/{name}/bindings",
		DefaultStatus: http.StatusCreated,
		Summary:       "Bind a system event rule",
		Description:   "Binds a rule to exactly one point: the platform (every system, now and later), a standard (every system built to it) or a system, with any overrides of its enabled, severity, criteria and sustains there. The rule must fit the point: the standard (a system's own slots, its standard's and its own) must declare every slot the criteria in force there read, else a 422 naming the slot; criteria in force at the platform may name no slot (they read each and system), else a 422. A platform binding takes rule:update, system:update, system:read and component:read on all-scope grants. A second binding of the rule to one point is a 409. Every system the binding reaches is evaluated on the next tick, so a condition that already holds fires without waiting for a sample; a system reached through its standard and its own binding evaluates the rule once. An official rule takes bindings and overrides; it is never edited. Audited. Gated by rule:read plus standard:update for a standard or system:update (scoped to the system) for a system; a standard binding also takes system:update on an all-scope grant, since it reaches systems past any one scope. An overriding criteria is an evaluation over the members it reads, so it also takes component:read over the components and system:read over the child systems among them, else a 403: on a system binding over every one filling a slot it reads, on a standard binding (every member of every system built to it, now and later) all-scope grants.",
	}, []string{"system", "update"}, []string{"standard", "update"}), "rule", "update"), func(ctx context.Context, in *createSystemEventRuleBindingInput) (*systemEventRuleBindingOutput, error) {
		b := in.Body
		point := "standard"
		switch {
		case b.Platform:
			point = "platform"
		case b.System != "":
			point = "system"
		}
		if err := a.systemBindingGate(ctx, point); err != nil {
			return nil, err
		}
		fire, err := durationFrom("fire_sustain", b.FireSustain)
		if err != nil {
			return nil, err
		}
		clear, err := durationFrom("clear_sustain", b.ClearSustain)
		if err != nil {
			return nil, err
		}
		created, err := gw.CreateSystemEventRuleBinding(ctx, actorID(ctx), in.Name, storage.SystemEventRuleBindingSpec{
			Platform: b.Platform, Standard: b.Standard, System: b.System,
			Overrides: storage.SystemEventRuleOverrides{Enabled: b.Enabled, Severity: b.Severity, FireCriteria: exprOf(b.FireCriteria),
				ClearCriteria: exprOf(b.ClearCriteria), FireSustain: fire, ClearSustain: clear},
			VariableRead: a.scopeFor(ctx, "variable", "read"),
		}, a.scopeFor(ctx, "system", "read"), a.scopeFor(ctx, "system", "update"), a.scopeFor(ctx, "component", "read"))
		if err != nil {
			return nil, mapSystemEventRuleBindingCreateErr(err)
		}
		return &systemEventRuleBindingOutput{Body: toSystemEventRuleBindingBody(created)}, nil
	})

	huma.Register(api, a.conditionalGated(a.gatedEither(huma.Operation{
		OperationID: "update-system-event-rule-binding",
		Method:      http.MethodPatch,
		Path:        "/system-event-rules/{namespace}/{name}/bindings/{binding}",
		Summary:     "Override a system event rule where it is bound",
		Description: "Patches a binding's overrides: an absent field is unchanged, null inherits the rule's value again, and a value overrides it. Overriding criteria are held to the binding's standard, as at bind (a 422 names the slot, or the criteria, line and column). Every system the binding reaches is evaluated again in place, as the rule's own edit is: where an override disables the rule, what it held there ends (each firing with its clear event, each alarm with reason rule); otherwise a firing whose condition still holds keeps its open alarm, one that no longer holds clears as resolved, and a severity turned off or on carries to the firings without an event. An official rule's binding takes overrides like any other. Audited. Gated by rule:read plus the binding point's write permission: standard:update with system:update on an all-scope grant, system:update scoped to the system, or, for the platform binding, rule:update and system:update on all-scope grants; an overriding criteria also takes component:read over the components and system:read over the child systems it reads, else a 403: on a system binding every one filling a slot it reads, on a standard binding all-scope grants.",
	}, []string{"system", "update"}, []string{"standard", "update"}), "rule", "update"), func(ctx context.Context, in *updateSystemEventRuleBindingInput) (*systemEventRuleBindingOutput, error) {
		cur, err := gw.GetSystemEventRuleBinding(ctx, in.Name, in.Binding, a.scopeFor(ctx, "system", "read"))
		if err != nil {
			return nil, mapSystemEventRuleBindingErr(err)
		}
		if err := a.systemBindingGate(ctx, cur.Point); err != nil {
			return nil, err
		}
		patch, err := systemBindingPatchFrom(in)
		if err != nil {
			return nil, err
		}
		patch.VariableRead = a.scopeFor(ctx, "variable", "read")
		updated, err := gw.UpdateSystemEventRuleBinding(ctx, actorID(ctx), in.Name, in.Binding, patch,
			a.scopeFor(ctx, "system", "read"), a.scopeFor(ctx, "system", "update"), a.scopeFor(ctx, "component", "read"))
		if err != nil {
			return nil, mapSystemEventRuleBindingErr(err)
		}
		return &systemEventRuleBindingOutput{Body: toSystemEventRuleBindingBody(updated)}, nil
	})

	huma.Register(api, a.conditionalGated(a.gatedEither(removes(removalHard, huma.Operation{
		OperationID:   "delete-system-event-rule-binding",
		Method:        http.MethodDelete,
		Path:          "/system-event-rules/{namespace}/{name}/bindings/{binding}",
		DefaultStatus: http.StatusNoContent,
		Summary:       "Unbind a system event rule",
		Description:   "Removes a binding: the rule no longer applies where only it reached, and what the rule held there ends (each firing with its clear event, each alarm with reason rule); a system still reached through its other level is evaluated again under it. A shipped binding cannot be deleted (409): disable it with an override instead. Audited. Gated by rule:read plus the binding point's write permission: standard:update with system:update on an all-scope grant, system:update scoped to the system, or, for the platform binding, rule:update and system:update on all-scope grants.",
	}), []string{"system", "update"}, []string{"standard", "update"}), "rule", "update"), func(ctx context.Context, in *systemEventRuleBindingPathInput) (*struct{}, error) {
		cur, err := gw.GetSystemEventRuleBinding(ctx, in.Name, in.Binding, a.scopeFor(ctx, "system", "read"))
		if err != nil {
			return nil, mapSystemEventRuleBindingErr(err)
		}
		if err := a.systemBindingGate(ctx, cur.Point); err != nil {
			return nil, err
		}
		if err := gw.DeleteSystemEventRuleBinding(ctx, actorID(ctx), in.Name, in.Binding,
			a.scopeFor(ctx, "system", "read"), a.scopeFor(ctx, "system", "update")); err != nil {
			return nil, mapSystemEventRuleBindingErr(err)
		}
		return nil, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-standard-system-event-rules",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/standards/{namespace}/{id}/system-event-rules",
		Summary:     "List the system event rules bound to a standard",
		Description: "Lists every rule bound to the standard as its standard binding makes it, compiled against the standard: each overridable field's value, whether it is inherited from the rule or overridden by the binding, and why the criteria do not compile there when they do not. Gated by standard:read.",
	}, "standard", "read"), func(ctx context.Context, in *standardPathInput) (*listEffectiveSystemEventRulesOutput, error) {
		es, err := gw.EffectiveSystemEventRulesForStandard(ctx, in.ID)
		if err != nil {
			return nil, mapSystemEventRuleBindingErr(err)
		}
		out := &listEffectiveSystemEventRulesOutput{}
		out.Body.SystemEventRules = toEffectiveSystemBodies(es)
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-system-system-event-rules",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/systems/{name}/system-event-rules",
		Summary:     "List the system event rules bound to a system",
		Description: "Lists every rule bound to the system (through its own binding or its standard's) as those bindings make it, compiled against its standard: each overridable field's value, and whether it is inherited from the rule or overridden by a binding, and which. The system is read within the caller's system read scope (out of scope is a 404). Gated by system:read.",
	}, "system", "read"), func(ctx context.Context, in *systemPathInput) (*listEffectiveSystemEventRulesOutput, error) {
		es, err := gw.EffectiveSystemEventRulesForSystem(ctx, in.Name, a.scopeFor(ctx, "system", "read"))
		if err != nil {
			return nil, mapSystemEventRuleBindingErr(err)
		}
		out := &listEffectiveSystemEventRulesOutput{}
		out.Body.SystemEventRules = toEffectiveSystemBodies(es)
		return out, nil
	})
}

// systemBindingPatchFrom reads a PATCH body three ways per field: absent
// leaves it, JSON null clears it, a value sets it.
func systemBindingPatchFrom(in *updateSystemEventRuleBindingInput) (storage.SystemEventRuleBindingPatch, error) {
	var named map[string]json.RawMessage
	if len(in.RawBody) > 0 {
		if err := json.Unmarshal(in.RawBody, &named); err != nil {
			return storage.SystemEventRuleBindingPatch{}, huma.Error422UnprocessableEntity("the body is not a JSON object")
		}
	}
	has := func(k string) bool { _, ok := named[k]; return ok }
	b := in.Body
	fire, err := durationFrom("fire_sustain", b.FireSustain)
	if err != nil {
		return storage.SystemEventRuleBindingPatch{}, err
	}
	clear, err := durationFrom("clear_sustain", b.ClearSustain)
	if err != nil {
		return storage.SystemEventRuleBindingPatch{}, err
	}
	// A criteria object naming no expression inherits again, as on every
	// rule kind: the schema carries no null for an object.
	return storage.SystemEventRuleBindingPatch{
		Enabled:       storage.PatchField[bool]{Set: has("enabled"), Value: b.Enabled},
		Severity:      storage.PatchField[string]{Set: has("severity"), Value: b.Severity},
		FireCriteria:  storage.PatchField[string]{Set: has("fire_criteria"), Value: exprOf(b.FireCriteria)},
		ClearCriteria: storage.PatchField[string]{Set: has("clear_criteria"), Value: exprOf(b.ClearCriteria)},
		FireSustain:   storage.PatchField[time.Duration]{Set: has("fire_sustain"), Value: fire},
		ClearSustain:  storage.PatchField[time.Duration]{Set: has("clear_sustain"), Value: clear},
	}, nil
}

// mapSystemEventRuleBindingCreateErr is mapSystemEventRuleBindingErr for a
// create, whose point is named in the body: an unknown system is a 422, as an
// unknown body reference always is.
func mapSystemEventRuleBindingCreateErr(err error) error {
	if errors.Is(err, storage.ErrSystemNotFound) {
		return huma.Error422UnprocessableEntity("system not found")
	}
	return mapSystemEventRuleBindingErr(err)
}

func mapSystemEventRuleBindingErr(err error) error {
	if refErr, ok := mapRefErr(err); ok {
		return refErr
	}
	switch {
	case errors.Is(err, storage.ErrSystemEventRuleBindingOfficial):
		return huma.Error409Conflict("a shipped binding cannot be deleted; disable it with an override")
	case errors.Is(err, storage.ErrSystemEventRuleNotFound):
		return huma.Error404NotFound("system event rule not found")
	case errors.Is(err, storage.ErrSystemEventRuleBindingNotFound):
		return huma.Error404NotFound("system event rule binding not found")
	case errors.Is(err, storage.ErrSystemNotFound):
		return huma.Error404NotFound("system not found")
	case errors.Is(err, storage.ErrUnknownStandard):
		return huma.Error404NotFound("standard not found")
	case errors.Is(err, storage.ErrSystemEventRuleForbidden):
		return huma.Error403Forbidden("a standard binding reaches every system built to it, so it takes an all-scope grant")
	case errors.Is(err, storage.ErrSystemForbidden):
		return huma.Error403Forbidden("binding a system event rule to this system takes system:update over it")
	case errors.Is(err, storage.ErrCriteriaVariableForbidden):
		return huma.Error403Forbidden("criteria that read a variable take variable:read over every component or system they evaluate on: all-scope for a rule or a product, transport or standard binding")
	case errors.Is(err, storage.ErrSystemEventRuleCriteriaForbidden):
		return huma.Error403Forbidden("an overriding criteria reads the members filling the slots it names, so it takes your component:read over every component there and your system:read over every child system: all-scope grants on a standard binding")
	case errors.Is(err, storage.ErrSystemEventRuleBindingExists):
		return huma.Error409Conflict("the rule is already bound there")
	case errors.Is(err, storage.ErrSystemEventRuleBindingUnfit):
		return huma.Error422UnprocessableEntity(err.Error())
	case errors.Is(err, storage.ErrSystemEventRuleBindingInvalid):
		var ce *rules.CriteriaError
		if errors.As(err, &ce) {
			return systemCriteriaProblem(ce)
		}
		return huma.Error422UnprocessableEntity(err.Error())
	}
	return huma.Error500InternalServerError("system event rule binding operation failed")
}
