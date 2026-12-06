package api

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/hyperscaleav/omniglass/internal/expression"
	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// calcInputBody is an input as written: its alias and its key, by name or
// uuid (#1018).
type calcInputBody struct {
	Alias string `json:"alias" minLength:"1" maxLength:"64" pattern:"^[A-Za-z_][A-Za-z0-9_]*$" doc:"The name the reduce's expression binds the input by: an identifier of at most 64, not a keyword, a builtin or list function's name, or one of the calc site's own bindings (component, has, members, system, value); unique in the rule"`
	Key   string `json:"key" minLength:"1" doc:"The property or metric the input reads, by name or uuid; the rule holds it by uuid, so a rename changes nothing"`
	// The ceiling is rules.MaxCalcWindow, refused by the gateway on this
	// field, so the contract does not restate it.
	WindowSeconds int    `json:"window_seconds,omitempty" required:"false" minimum:"0" doc:"Read the key over the last this many seconds (1 to 3600, a component rule's only) instead of its current values: the alias binds as the list of its samples in the window, oldest first, each a record with value, at (unix seconds) and instance, and the list functions fold it by value, so avg over it is a rolling mean. Absent or 0 reads current values"`
	Instance      string `json:"instance,omitempty" required:"false" maxLength:"255" doc:"Read one instance of the key: outlet 3 of a PDU's outlet-state is instance 3, and the alias binds that instance's current value alone (its samples, for a windowed input). Absent or empty reads every instance, except on a fold input, which folds the named instance, else the aggregate instance alone. A rule reads a key once per instance, so one rule may read outlet-state at 1 and at 3"`
	Window        string `json:"window,omitempty" required:"false" doc:"Fold the key over a standard window instead of reading its current values, with fold: last_<N><m|h|d> (rolling), day, week, week(<weekday>), month, quarter or year (a calendar period in zone), optionally inside over(...) or previous(...) (the period before); or default, the owner's default window, resolved at each computation from the calc-window variable through the variable cascade (platform, location, system, component; the most specific wins), last_30d when none is bound. Stored in its canonical form (over(...) dropped). The alias then binds one number, the fold over the window's span so far"`
	Zone          string `json:"zone,omitempty" required:"false" doc:"The IANA zone a calendar window's boundaries fall in (America/Denver); absent is UTC. A rolling window has none, and neither does default (its variable names its zone)"`
	Fold          string `json:"fold,omitempty" required:"false" doc:"What the input folds its key into over its window, with window. On a property: time_in_state(\"<value>\"), the share (0 to 1) of the span the property held the value, exact, from the hourly time-in-state rollup for the span's whole closed hours and the transitions and the value carried in for the rest. On a metric: avg, sum, count, min, max, first, last or rate (last less first per second), exact, from the hourly trends for the span's whole compacted hours and the samples for the rest; p50, p95, p99 (interpolated) or time_above(<number>) (seconds above it, each sample holding until the next), from the samples alone. Refused when the window reaches further back than the fold's tier keeps: for time_in_state the rollup (retention.trend_days), or a property's transitions when kept longer (retention.property_days, or its type's retention_days); for a combinable metric fold the hourly trends (retention.trend_days), or the samples for a key a calc rule writes; for a percentile or time_above the samples (retention.metric_days, or the type's retention_days)"`
}

// calcInputReadBody is an input as a rule holds it: its alias, and its key
// by uuid on its lane, with the key's name now.
type calcInputReadBody struct {
	Alias         string `json:"alias" doc:"The name the reduce's expression binds the input by"`
	Key           string `json:"key" doc:"The key's name now"`
	KeyID         string `json:"key_id" doc:"The key's uuid, which the rule holds it by"`
	Lane          string `json:"lane" enum:"property,metric" doc:"Which catalog the key is in"`
	WindowSeconds int    `json:"window_seconds,omitempty" required:"false" doc:"The window the input reads its key over, in seconds; absent for an input that reads current values"`
	Instance      string `json:"instance,omitempty" required:"false" doc:"The one instance of the key the input reads; absent for an input that reads every instance (or, on a fold input, folds the aggregate instance alone)"`
	Window        string `json:"window,omitempty" required:"false" doc:"The standard window a fold input folds its key over, canonical, or default for the owner's default window (the state records the span it resolved to); absent for an input that reads current values or window_seconds"`
	Zone          string `json:"zone,omitempty" required:"false" doc:"The IANA zone a fold's calendar window falls in; absent for a rolling window or no fold"`
	Fold          string `json:"fold,omitempty" required:"false" doc:"The fold the input binds, canonical (time_in_state(\"healthy\"), avg, time_above(80)); absent for an input that is not a fold"`
}

type calcReduceBody struct {
	Expr string `json:"expr" minLength:"1" doc:"An expression over the inputs by alias, each bound as the list of its current values (one per instance on a component, every member's on a system), yielding the output key's type: max(tcp), avg(temp), any(call) || max(people) > 0"`
}

type calcRuleBody struct {
	ID           string              `json:"id" doc:"The rule's uuid, the stable form of name"`
	Name         string              `json:"name" doc:"The rule's name, the address an operator types; renameable"`
	Label        string              `json:"label,omitempty" doc:"A human label"`
	Description  string              `json:"description,omitempty" doc:"What the rule derives and why"`
	Inputs       []calcInputReadBody `json:"inputs" doc:"The keys the rule reads, each by the alias its reduce uses"`
	Reduce       calcReduceBody      `json:"reduce" doc:"How the inputs reduce into the output: an expression over their aliases"`
	OutputKey    string              `json:"output_key" doc:"The property or metric the rule writes"`
	OutputLane   string              `json:"output_lane" enum:"property,metric" doc:"Which lane the output key is on, derived from the catalogs"`
	Enabled      bool                `json:"enabled" doc:"Whether the rule runs; an enabled rule is part of the key graph"`
	Namespace    string              `json:"namespace" doc:"The namespace the row lives in: builtin for the platform's shipped rows, local for the operator's (ADR-0318). Its address is /<collection>/{namespace}/{name}"`
	Official     bool                `json:"official" doc:"Shipped with the platform and read-only"`
	Version      int                 `json:"version" doc:"Bumps on every update"`
	CreatedAt    time.Time           `json:"created_at" doc:"When the rule was created"`
	UpdatedAt    time.Time           `json:"updated_at" doc:"When the rule was last written"`
	Computed     int                 `json:"owners_computed" doc:"How many owners the caller may read hold a value the rule computed (on the list; 0 on a single read)"`
	Pending      int                 `json:"owners_pending" doc:"How many owners the caller may read are marked for the next tick (on the list)"`
	Unsupported  int                 `json:"owners_unsupported" doc:"How many owners the caller may read the rule last wrote nothing for: an input missing, a system with no members (on the list)"`
	Errors       int                 `json:"owners_failed" doc:"How many owners the caller may read the rule last failed on (on the list)"`
	CalcError    *calcErrorBody      `json:"calc_error,omitempty" required:"false" doc:"Why the stored reduce does not compile against the catalogs as they are now (an input key deleted or retyped, or an expression a newer diagnostic refuses); absent when it compiles. While present the rule cannot be enabled"`
	CalcWarnings []calcErrorBody     `json:"calc_warnings,omitempty" required:"false" doc:"The warnings the stored reduce compiles with (a likely mistake, such as an input it never names), each with its code; notes only, never a fault: the rule computes all the same"`
	Variables    []string            `json:"variables" doc:"The variables the reduce reads by name (var[\"<name>\"]), sorted, each resolved for the owner computed; a write of one computes again the owners under it, as every rule kind's variables do"`
}

// calcErrorBody is a stored rule's compile error.
type calcErrorBody struct {
	Field   string `json:"field" doc:"The field at fault: an input's key (inputs[0].key), reduce.expr or output_key"`
	Line    int    `json:"line,omitempty" required:"false" doc:"The 1-based line of the fault, when the reduce's expression is what failed"`
	Column  int    `json:"column,omitempty" required:"false" doc:"The 1-based column of the fault, when it has a line"`
	Message string `json:"message" doc:"Why it does not compile, or what it warns of"`
	Code    string `json:"code,omitempty" required:"false" doc:"The registered diagnostic that gave it, when one did (documented on the expressions page)"`
}

func toCalcRuleBody(r *storage.CalcRule) calcRuleBody {
	b := calcRuleBody{ID: r.ID, Name: r.Name, Label: r.Label, Description: r.Description,
		Reduce:    calcReduceBody{Expr: r.Reduce.Expr},
		OutputKey: r.OutputKey, OutputLane: string(r.OutputLane), Enabled: r.Enabled, Official: r.Official, Namespace: catalogNamespaceOf(r.Official), Version: r.Version,
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt, Variables: reduceVariables(r.Reduce.Expr)}
	if f := r.CalcError; f != nil {
		b.CalcError = &calcErrorBody{Field: f.Field, Line: f.Line, Column: f.Column, Message: f.Message, Code: f.Code}
	}
	for _, w := range r.CalcWarnings {
		b.CalcWarnings = append(b.CalcWarnings, calcErrorBody{Field: w.Field, Line: w.Line, Column: w.Column, Message: w.Message, Code: w.Code})
	}
	b.Inputs = make([]calcInputReadBody, len(r.Inputs))
	for i, in := range r.Inputs {
		b.Inputs[i] = calcInputReadBody{Alias: in.Alias, Key: in.Key, KeyID: in.KeyID, Lane: string(in.Lane), WindowSeconds: in.Window, Instance: in.Instance,
			Window: in.WindowExpr, Zone: in.Zone, Fold: in.Fold}
	}
	return b
}

func fromCalcInputs(in []calcInputBody) []rules.CalcInput {
	out := make([]rules.CalcInput, len(in))
	for i, x := range in {
		out[i] = rules.CalcInput{Alias: x.Alias, Key: x.Key, Window: x.WindowSeconds, Instance: x.Instance,
			WindowExpr: x.Window, Zone: x.Zone, Fold: x.Fold}
	}
	return out
}

type listCalcRulesOutput struct {
	Body struct {
		CalcRules []calcRuleBody `json:"calc_rules" doc:"Every calc rule of the catalog, by name"`
	}
}

type calcRuleOutput struct{ Body calcRuleBody }

type calcRuleNameInput struct {
	Name string `path:"name" doc:"The rule's name (its uuid is accepted too)"`
}

// CalcRuleCreateBody is the rule both tiers' create takes. Exported so Huma
// lists an embedded copy's fields in the schema.
type CalcRuleCreateBody struct {
	CatalogCreateNamespace
	Name        string          `json:"name" minLength:"1" maxLength:"100" pattern:"^[a-z0-9][a-z0-9-]*$" doc:"The rule's name (lowercase letters, digits, hyphens)"`
	Label       string          `json:"label,omitempty" required:"false" doc:"A human label"`
	Description string          `json:"description,omitempty" required:"false" doc:"What the rule derives and why"`
	Inputs      []calcInputBody `json:"inputs" minItems:"1" maxItems:"16" doc:"The keys the rule reads, each by a unique alias its reduce uses; health may not be one"`
	Reduce      calcReduceBody  `json:"reduce" doc:"An expression over the inputs by alias"`
	OutputKey   string          `json:"output_key" minLength:"1" doc:"The property or metric the rule writes: its type pins the reduce's result. Not a reserved key (a native probe key, health), and not a key a driver's emits or a command type write"`
	Enabled     *bool           `json:"enabled,omitempty" required:"false" doc:"Defaults to true"`
}

// createCalcRuleInput and createSystemCalcRuleInput are a create's body on
// each tier: the rule, and optionally one point of the tier to bind it at in
// the same write, as every rule kind's create takes it (#3333).
type createCalcRuleInput struct {
	Body struct {
		CalcRuleCreateBody
		Product   string `json:"product,omitempty" required:"false" doc:"Bind the new rule to this product, by name or uuid, in the same write; a point the rule does not fit refuses the create and leaves no rule. Takes what the bind takes"`
		Component string `json:"component,omitempty" required:"false" doc:"Bind the new rule to this component, by name, in the same write"`
	}
}

type createSystemCalcRuleInput struct {
	Body struct {
		CalcRuleCreateBody
		Standard string `json:"standard,omitempty" required:"false" doc:"Bind the new rule to this standard, by name or uuid, in the same write; a point the rule does not fit refuses the create and leaves no rule. Takes what the bind takes"`
		System   string `json:"system,omitempty" required:"false" doc:"Bind the new rule to this system, by name, in the same write"`
	}
}

type updateCalcRuleInput struct {
	Name string `path:"name" doc:"The rule's name (its uuid is accepted too)"`
	Body struct {
		Label       *string          `json:"label,omitempty" required:"false" doc:"A human label"`
		Description *string          `json:"description,omitempty" required:"false" doc:"What the rule derives and why"`
		Inputs      *[]calcInputBody `json:"inputs,omitempty" required:"false" minItems:"1" maxItems:"16" doc:"Replace the keys the rule reads"`
		Reduce      *calcReduceBody  `json:"reduce,omitempty" required:"false" doc:"Replace the reduce's expression"`
		OutputKey   *string          `json:"output_key,omitempty" required:"false" doc:"The property or metric the rule writes"`
		Enabled     *bool            `json:"enabled,omitempty" required:"false" doc:"Whether the rule runs; an enabled rule is part of the key graph"`
	}
}

// renameCalcRuleInput is the :rename body, its name rule in the contract as
// well as in the gateway's validator (as for event rules).
type renameCalcRuleInput struct {
	Name string `path:"name" doc:"The rule's current name (its uuid is accepted too)"`
	Body struct {
		Name string `json:"name" minLength:"1" maxLength:"100" pattern:"^[a-z0-9][a-z0-9-]*$" doc:"The rule's new name, unique among calc rules (lowercase letters, digits, hyphens)"`
	}
}

// calcCatalog is one tier's calc rule catalog as the API serves it (#3256):
// component rules at /calc-rules, system rules at /system-calc-rules, the
// shape /event-rules and /system-event-rules have. One registration serves
// both, so the two catalogs never drift apart.
type calcCatalog struct {
	kind, path, op, noun, owner, broad, narrow string
}

var calcCatalogs = []calcCatalog{
	{kind: rules.OwnerComponent, path: "/calc-rules", op: "calc-rule", noun: "calc rule", owner: "component", broad: "product", narrow: "component"},
	{kind: rules.OwnerSystem, path: "/system-calc-rules", op: "system-calc-rule", noun: "system calc rule", owner: "system", broad: "standard", narrow: "system"},
}

// registerCalcRuleRoutes wires calc rule authoring (#995, epic #525), one
// catalog per tier (#3256): rules that derive an output key on each owner a
// binding reaches from aliased inputs, gated rule:* like event rules
// (ADR-0144 ruling 2). A rule reads like a catalog (rule:read from any
// grant); writing one takes an all-scope grant, since a catalog rule may be
// bound across the fleet. Official rules are read-only.
func registerCalcRuleRoutes(api huma.API, a *authenticator, gw storage.Gateway) {
	for _, c := range calcCatalogs {
		c.register(api, a, gw)
	}
}

func (c calcCatalog) register(api huma.API, a *authenticator, gw storage.Gateway) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-" + c.op,
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        c.path,
		Summary:     "List " + c.noun + "s",
		Description: "Lists the " + c.noun + "s, by name: the authored config that derives an output key on each " + c.owner + " a binding of it reaches from aliased inputs, each with its live state as counts (owners_computed, owners_pending, owners_unsupported, owners_failed) over the owners the caller may read. Rules read like a catalog, so every rule is listed whatever the caller's scope. Gated by rule:read.",
	}, "rule", "read"), func(ctx context.Context, _ *struct{}) (*listCalcRulesOutput, error) {
		rs, err := gw.ListCalcRules(ctx, c.kind)
		if err != nil {
			return nil, mapCalcRuleErr(err)
		}
		counts, err := gw.CalcRuleCounts(ctx, a.scopeFor(ctx, "component", "read"), a.scopeFor(ctx, "system", "read"))
		if err != nil {
			return nil, mapCalcRuleErr(err)
		}
		out := &listCalcRulesOutput{}
		out.Body.CalcRules = make([]calcRuleBody, 0, len(rs))
		for i := range rs {
			b := toCalcRuleBody(&rs[i])
			n := counts[rs[i].ID]
			b.Computed, b.Pending, b.Unsupported, b.Errors = n.Computed, n.Pending, n.Unsupported, n.Errors
			out.Body.CalcRules = append(out.Body.CalcRules, b)
		}
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "get-" + c.op,
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        c.path + "/{namespace}/{name}",
		Summary:     "Get a " + c.noun,
		Description: "Returns one " + c.noun + " by name (or uuid). Gated by rule:read.",
	}, "rule", "read"), func(ctx context.Context, in *calcRuleNameInput) (*calcRuleOutput, error) {
		r, err := gw.GetCalcRule(ctx, c.kind, in.Name)
		if err != nil {
			return nil, mapCalcRuleErr(err)
		}
		return &calcRuleOutput{Body: toCalcRuleBody(r)}, nil
	})

	reduceDoc, memberRead := "each bound as the list of its current values (one per instance)", ""
	if c.kind == rules.OwnerSystem {
		reduceDoc = "each bound as every slot-bound member's current values, with members records beside them"
		memberRead = " Its reduce reads the members of every system it is bound to, now and later, so writing its inputs or reduce also takes component:read on an all-scope grant (else a 403), as an overriding reduce on a standard binding does."
	}
	createOp := huma.Operation{
		OperationID:   "create-" + c.op,
		Method:        http.MethodPost,
		Path:          c.path,
		DefaultStatus: http.StatusCreated,
		Summary:       "Create a " + c.noun,
		Description:   "Authors a catalog rule that derives its output key on each " + c.owner + " a binding of it reaches (bind it at " + c.path + "/{namespace}/{name}/bindings: a new rule is bound nowhere and computes nothing) from its aliased inputs, reduced by an expression over the aliases, " + reduceDoc + ". Every input key must be registered (by name or uuid; the rule holds it by uuid) and health may not be one; each alias is an identifier of at most 64, not a keyword, a builtin or list function's name, or a site binding (component, has, members, system, value, var), and unique; the reduce must compile and yield the output key's type (a 422 placed at body.reduce.expr with its line and column, and the name when it is one no alias binds); it may read the owner's cascaded number variables as var[\"<name>\"], each of which must resolve somewhere as a number (a 422 at its line and column), which takes variable:read over every owner (all-scope); the output must be a registered key that is not health and that no collection writes (a native probe's key, or one a driver declares among its emits); an enabled rule may not close a cycle in the graph from every enabled rule's input keys to its output key, across both tiers (a 422 naming the chain of keys). A list or get carries calc_error when a stored reduce no longer compiles. A name already taken in the catalog is a 409." + memberRead + " A " + c.broad + " or " + c.narrow + " in the body binds the new rule there in the same write, as every rule kind's create may: it takes what the bind takes (rule:read and the point's update permission, a " + c.broad + " binding an all-scope grant), and a point the rule does not fit refuses the create with the bind's status and leaves no rule. Returns the rule with its uuid. Audited. Gated by rule:create, with an all-scope grant.",
	}
	create := func(ctx context.Context, b CalcRuleCreateBody, point storage.CalcRulePoint) (*calcRuleOutput, error) {
		spec := storage.CalcRuleSpec{Name: b.Name, Label: b.Label, Description: b.Description, OwnerKind: c.kind,
			Inputs: fromCalcInputs(b.Inputs), Reduce: rules.CalcReduce{Expr: b.Reduce.Expr},
			OutputKey: b.OutputKey, Enabled: b.Enabled, VariableRead: a.scopeFor(ctx, "variable", "read"),
			ComponentRead: a.scopeFor(ctx, "component", "read")}
		if point != (storage.CalcRulePoint{}) {
			at := c.broad
			if point.Component != "" || point.System != "" {
				at = c.narrow
			}
			if err := a.calcBindingGate(ctx, c, at); err != nil {
				return nil, err
			}
			spec.Bind = &storage.CalcRuleBindingSpec{CalcRulePoint: point, VariableRead: spec.VariableRead}
			spec.BindRead, spec.BindAction = a.scopeFor(ctx, c.owner, "read"), a.scopeFor(ctx, c.owner, "update")
		}
		r, err := gw.CreateCalcRule(ctx, actorID(ctx), spec, a.scopeFor(ctx, "rule", "create"))
		if err != nil {
			if isCalcBindingRefusal(err) {
				return nil, mapCalcRuleBindingCreateErr(err)
			}
			return nil, mapCalcRuleErr(err)
		}
		return &calcRuleOutput{Body: toCalcRuleBody(r)}, nil
	}
	if c.kind == rules.OwnerSystem {
		huma.Register(api, a.gated(createOp, "rule", "create"), func(ctx context.Context, in *createSystemCalcRuleInput) (*calcRuleOutput, error) {
			return create(ctx, in.Body.CalcRuleCreateBody, storage.CalcRulePoint{Standard: in.Body.Standard, System: in.Body.System})
		})
	} else {
		huma.Register(api, a.gated(createOp, "rule", "create"), func(ctx context.Context, in *createCalcRuleInput) (*calcRuleOutput, error) {
			return create(ctx, in.Body.CalcRuleCreateBody, storage.CalcRulePoint{Product: in.Body.Product, Component: in.Body.Component})
		})
	}

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "update-" + c.op,
		Method:      http.MethodPatch,
		Path:        c.path + "/{namespace}/{name}",
		Summary:     "Update a " + c.noun,
		Description: "Patches a rule (an absent field is unchanged), bumping its version; a patch that changes nothing writes nothing. What changed is checked as on create: changed inputs, reduce or output recompile, a changed output must be one no collection writes, and an enabled rule may not close a cycle, nor share its output key with another enabled rule where their bindings could meet on one " + c.owner + " (a 422 naming that rule). A changed rule must still fit every binding: changed inputs a binding's point does not report, or an override whose reduce no longer compiles, is a 422 naming the binding when the caller reads the " + c.owner + " it is on, and no binding otherwise. Enabling a disabled rule recompiles it and checks both, so a rule carrying calc_error cannot be enabled (422). Every " + c.owner + " its bindings reach computes again at the new version." + memberRead + " Official rules are read-only (409). Audited. Gated by rule:update, with an all-scope grant.",
	}, "rule", "update"), func(ctx context.Context, in *updateCalcRuleInput) (*calcRuleOutput, error) {
		b := in.Body
		patch := storage.CalcRulePatch{Label: b.Label, Description: b.Description, OutputKey: b.OutputKey, Enabled: b.Enabled,
			VariableRead: a.scopeFor(ctx, "variable", "read"), ComponentRead: a.scopeFor(ctx, "component", "read")}
		if b.Inputs != nil {
			inputs := fromCalcInputs(*b.Inputs)
			patch.Inputs = &inputs
		}
		if b.Reduce != nil {
			patch.Reduce = &rules.CalcReduce{Expr: b.Reduce.Expr}
		}
		r, err := gw.UpdateCalcRule(ctx, actorID(ctx), c.kind, in.Name, patch, a.scopeFor(ctx, "rule", "update"))
		if err != nil {
			if e := a.unfitBindings(ctx, gw, err); e != nil {
				return nil, e
			}
			return nil, mapCalcRuleErr(err)
		}
		return &calcRuleOutput{Body: toCalcRuleBody(r)}, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "rename-" + c.op,
		Method:      http.MethodPost,
		Path:        c.path + "/{namespace}/{name}:rename",
		Summary:     "Rename a " + c.noun,
		Description: "Moves an operator rule's name, the address an operator types. A separate act from an update, because it breaks bookmarks and integration config outside this system; inside it nothing breaks, since the audit rows and the bindings hold the rule's uuid and the key graph is of keys, not rule names. Not a material change: no version bump. An official rule keeps its name (409), a taken name is a 409, an illegal or uuid-shaped one a 422. Returns the rule with its uuid. Audited. Gated by rule:update, with an all-scope grant.",
	}, "rule", "update"), func(ctx context.Context, in *renameCalcRuleInput) (*calcRuleOutput, error) {
		r, err := gw.RenameCalcRule(ctx, actorID(ctx), c.kind, in.Name, in.Body.Name, a.scopeFor(ctx, "rule", "update"))
		if err != nil {
			return nil, mapCalcRuleErr(err)
		}
		return &calcRuleOutput{Body: toCalcRuleBody(r)}, nil
	})

	huma.Register(api, a.gated(removes(removalHard, huma.Operation{
		OperationID:   "delete-" + c.op,
		Method:        http.MethodDelete,
		Path:          c.path + "/{namespace}/{name}",
		DefaultStatus: http.StatusNoContent,
		Summary:       "Delete a " + c.noun,
		Description:   "Removes an operator rule with its bindings and its pending work; the samples it wrote keep its name and version in their lineage. An official rule is read-only (409). Audited. Gated by rule:delete, with an all-scope grant.",
	}), "rule", "delete"), func(ctx context.Context, in *calcRuleNameInput) (*struct{}, error) {
		if err := gw.DeleteCalcRule(ctx, actorID(ctx), c.kind, in.Name, a.scopeFor(ctx, "rule", "delete")); err != nil {
			return nil, mapCalcRuleErr(err)
		}
		return nil, nil
	})
}

// calcProblem is a 422 for a rule refused on one field, located at that
// field in the body, carrying the line and column when a reduce's expression
// is what failed.
func calcProblem(ce *rules.CalcError) error {
	d := &huma.ErrorDetail{Location: "body." + ce.Field, Message: ce.Err.Error()}
	var ee *expression.Error
	if errors.As(ce, &ee) {
		d.Message = ee.Message
		if ee.Line > 0 {
			v := map[string]any{"line": ee.Line, "column": ee.Column, "phase": string(ee.Phase)}
			if ee.Unbound != "" {
				v["unbound"] = ee.Unbound
			}
			if ee.Code != "" {
				v["code"] = ee.Code
			}
			d.Value = v
		}
	}
	return huma.Error422UnprocessableEntity(ce.Field+": "+d.Message, d)
}

func mapCalcRuleErr(err error) error {
	if refErr, ok := mapRefErr(err); ok {
		return refErr
	}
	var cyc *storage.CalcCycleError
	switch {
	case errors.Is(err, storage.ErrCalcRuleNotFound):
		return huma.Error404NotFound("calc rule not found")
	case errors.Is(err, storage.ErrCalcRuleOfficial):
		return huma.Error409Conflict("an official calc rule is read-only")
	case errors.Is(err, storage.ErrCalcRuleExists):
		return huma.Error409Conflict("a calc rule already has that name")
	case errors.Is(err, storage.ErrCalcRuleForbidden):
		return huma.Error403Forbidden("writing a calc rule, or binding one to a product or standard, needs an all-scope grant: it reaches past any one scope")
	case errors.As(err, &cyc):
		return huma.Error422UnprocessableEntity("the rule closes a cycle in the calc key graph: "+cyc.Cycle.String(),
			&huma.ErrorDetail{Location: "body.inputs", Message: "closes the cycle " + cyc.Cycle.String(),
				Value: map[string]any{"keys": cyc.Cycle.Keys, "rules": cyc.Cycle.Rules}})
	case errors.Is(err, storage.ErrCalcRuleReduceForbidden):
		return huma.Error403Forbidden("a system rule's reduce reads the members of every system it is bound to, now and later, so writing it takes component:read on an all-scope grant")
	case errors.Is(err, storage.ErrCriteriaVariableForbidden):
		return huma.Error403Forbidden("a reduce that reads a variable takes variable:read over every owner it computes on: all-scope for a rule or a product or standard binding")
	case errors.Is(err, storage.ErrCalcRuleInvalid):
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
	return huma.Error500InternalServerError("calc rule operation failed")
}

// isCalcBindingRefusal is a create's same-write bind refused as a bind is.
func isCalcBindingRefusal(err error) bool {
	return errors.Is(err, storage.ErrCalcRuleBindingUnfit) || errors.Is(err, storage.ErrCalcRuleBindingInvalid) ||
		errors.Is(err, storage.ErrCalcRuleBindingExists) || errors.Is(err, storage.ErrComponentNotFound) ||
		errors.Is(err, storage.ErrComponentForbidden) || errors.Is(err, storage.ErrSystemNotFound) ||
		errors.Is(err, storage.ErrSystemForbidden)
}

// reduceVariables is the variables a reduce reads, by name, sorted, each once.
func reduceVariables(expr string) []string {
	reads, _ := rules.VariableReads("", expr)
	out := make([]string, 0, len(reads))
	for _, r := range reads {
		out = append(out, r.Name)
	}
	slices.Sort(out)
	return slices.Compact(out)
}
