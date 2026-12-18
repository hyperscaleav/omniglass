package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/hyperscaleav/omniglass/internal/expression"
	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// criteriaBody is a criterion as the API returns it: always an expression
// (#957).
type criteriaBody struct {
	Expr string `json:"expr" doc:"The criterion, an expression over the sample (value, key, instance, source, component.name, component.type, component.relationship_instances) that yields true or false, e.g. value > 80 && instance != \"aux\""`
}

// criteriaInput is a criterion as a body may give it: an expression, or the
// short form {op, value} (one comparison of value against a threshold),
// which is lowered to its expression (eq "down" is value == "down").
type criteriaInput struct {
	Expr  string `json:"expr,omitempty" required:"false" doc:"The criterion as an expression over the sample (value, key, instance, source, component.name, component.type, component.relationship_instances), yielding true or false; give this or op and value"`
	Op    string `json:"op,omitempty" required:"false" enum:"eq,ne,gt,ge,lt,le" doc:"The short form's comparison: a property compares text with eq or ne; a metric compares numbers with any of them"`
	Value any    `json:"value,omitempty" required:"false" doc:"The short form's threshold: text for a property, a number for a metric"`
}

type eventRuleBody struct {
	ID               string              `json:"id" doc:"The rule's uuid, the stable form of name"`
	Name             string              `json:"name"`
	Label            string              `json:"label,omitempty"`
	Description      string              `json:"description,omitempty"`
	SampleKey        string              `json:"sample_key" doc:"The property or metric the rule reads"`
	SampleLane       string              `json:"sample_lane" enum:"property,metric" doc:"Which lane the key reads, derived from the catalogs"`
	FireCriteria     criteriaBody        `json:"fire_criteria" doc:"When the sample meets this for fire_sustain, the rule fires (and it opens an alarm when it names a severity)"`
	ClearCriteria    *criteriaBody       `json:"clear_criteria,omitempty" doc:"When the sample meets this for clear_sustain, it clears (and the alarm clears); absent, the negation of fire_criteria"`
	FireSustain      string              `json:"fire_sustain" doc:"How long the fire criteria must hold, a Go duration (0s fires at once)"`
	ClearSustain     string              `json:"clear_sustain" doc:"How long the clear criteria must hold, a Go duration"`
	SampleWindow     string              `json:"sample_window" doc:"How far back the criteria's window reads the metric's series, a Go duration; 0s binds no window"`
	Severity         string              `json:"severity,omitempty" doc:"The severity level the alarm is raised at, by name; absent, the rule is informational and raises no alarm"`
	FireEventType    string              `json:"fire_event_type" doc:"The event type the rule writes when it fires, by name"`
	ClearEventType   string              `json:"clear_event_type,omitempty" doc:"The event type the rule writes when it clears, by name; absent, it writes none"`
	Message          string              `json:"message,omitempty" doc:"The alarm's message; empty uses the rule's label or name"`
	Enabled          bool                `json:"enabled"`
	Namespace        string              `json:"namespace" doc:"The namespace the row lives in: builtin for the platform's shipped rows, local for the operator's (ADR-0318). Its address is /<collection>/{namespace}/{name}"`
	Official         bool                `json:"official" doc:"Shipped with the platform and read-only"`
	Version          int                 `json:"version" doc:"Bumps on every update"`
	OpenAlarms       int                 `json:"open_alarms" doc:"How many alarms the rule raised are still open right now (its live state; GET /event-rules/{namespace}/{name}/state lists them)"`
	PendingStreaks   int                 `json:"pending_streaks" doc:"How many of the rule's streaks are waiting out a sustain right now"`
	Firing           int                 `json:"firing" doc:"How many firings the rule holds right now, one per component and instance, whether or not it raises an alarm (GET /event-rules/{namespace}/{name}/state lists them)"`
	LastJudgedAt     *time.Time          `json:"last_judged_at,omitempty" required:"false" doc:"When the rule last evaluated a sample, to within 5s; absent when it never has. It moves only when the rule evaluates a sample: a value that changed, or one a streak, a window, an age or a variable makes it evaluate. A key that keeps arriving at the same value leaves it where it was, so it is not when the key last arrived. A fleet-wide fact about the rule, naming no component"`
	CriteriaError    *criteriaErrorBody  `json:"criteria_error,omitempty" required:"false" doc:"Why the rule's stored criteria do not compile (its key's data type changed under them, a row the backfill left in short form, or an expression a newer diagnostic refuses); absent when they compile. While present the rule holds: it judges nothing"`
	CriteriaWarnings []criteriaErrorBody `json:"criteria_warnings,omitempty" required:"false" doc:"The warnings the stored criteria compile with (a likely mistake, such as == against a decimal), each with its code; notes only, never a fault: the rule judges all the same"`
	Variables        []string            `json:"variables" doc:"The variables the criteria read by name (var[\"<name>\"]), sorted, each resolved for the component evaluated; a write of one evaluates again the components under it"`
}

// criteriaErrorBody is a stored rule's criteria compile error.
type criteriaErrorBody struct {
	Field   string `json:"field,omitempty" required:"false" enum:"fire_criteria,clear_criteria" doc:"Which criteria, when the fault is in one"`
	Line    int    `json:"line,omitempty" required:"false" doc:"The 1-based line of the fault, when it has one"`
	Column  int    `json:"column,omitempty" required:"false" doc:"The 1-based column of the fault, when it has one"`
	Message string `json:"message"`
	Code    string `json:"code,omitempty" required:"false" doc:"The registered diagnostic that gave it, when one did (documented on the expressions page)"`
}

func toCriteriaErrorBody(f *storage.CriteriaFault) *criteriaErrorBody {
	if f == nil {
		return nil
	}
	return &criteriaErrorBody{Field: f.Field, Line: f.Line, Column: f.Column, Message: f.Message, Code: f.Code}
}

func toCriteriaWarnings(ws []storage.CriteriaFault) []criteriaErrorBody {
	var out []criteriaErrorBody
	for i := range ws {
		out = append(out, *toCriteriaErrorBody(&ws[i]))
	}
	return out
}

func toCriteriaBody(c rules.Criteria) criteriaBody {
	return criteriaBody{Expr: c.Expr}
}

func fromCriteriaBody(c criteriaInput) (rules.Criteria, error) {
	out := rules.Criteria{Expr: c.Expr, Op: c.Op}
	if c.Value != nil {
		b, err := json.Marshal(c.Value)
		if err != nil {
			return rules.Criteria{}, huma.Error422UnprocessableEntity("criteria value is not JSON")
		}
		out.Value = b
	}
	return out, nil
}

func toEventRuleBody(r *storage.EventRule) eventRuleBody {
	b := eventRuleBody{ID: r.ID, Name: r.Name, Label: r.Label, Description: r.Description,
		SampleKey: r.SampleKey, SampleLane: string(r.SampleLane), FireCriteria: toCriteriaBody(r.FireCriteria),
		FireSustain: r.FireSustain.String(), ClearSustain: r.ClearSustain.String(), SampleWindow: r.SampleWindow.String(), Severity: r.Severity,
		FireEventType: r.FireEventType, ClearEventType: r.ClearEventType, Message: r.Message, Enabled: r.Enabled, Official: r.Official, Namespace: catalogNamespaceOf(r.Official), Version: r.Version,
		OpenAlarms: r.OpenAlarms, PendingStreaks: r.PendingStreaks, Firing: r.Firing, LastJudgedAt: r.LastJudgedAt,
		CriteriaError: toCriteriaErrorBody(r.CriteriaError), CriteriaWarnings: toCriteriaWarnings(r.CriteriaWarnings), Variables: orEmpty(r.Variables)}
	if r.ClearCriteria != nil {
		c := toCriteriaBody(*r.ClearCriteria)
		b.ClearCriteria = &c
	}
	return b
}

func parseSustain(field, s string) (time.Duration, error) {
	if s == "" {
		return 0, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, huma.Error422UnprocessableEntity(fmt.Sprintf("%s %q is not a duration (e.g. 30s, 5m)", field, s))
	}
	return d, nil
}

type listEventRulesOutput struct {
	Body struct {
		EventRules []eventRuleBody `json:"event_rules"`
	}
}

type eventRuleOutput struct{ Body eventRuleBody }

type eventRuleNameInput struct {
	Name string `path:"name" doc:"The rule's name"`
}

type createEventRuleInput struct {
	Body struct {
		CatalogCreateNamespace
		Name           string         `json:"name" minLength:"1" doc:"The rule's name (lowercase kebab)"`
		Label          string         `json:"label,omitempty" required:"false" doc:"A human label; also the alarm message when message is empty"`
		Description    string         `json:"description,omitempty" required:"false" doc:"What the rule watches for and why"`
		SampleKey      string         `json:"sample_key" minLength:"1" doc:"The property or metric the rule reads"`
		FireCriteria   criteriaInput  `json:"fire_criteria" doc:"The criteria the rule fires on: {expr}, or the short form {op, value}"`
		ClearCriteria  *criteriaInput `json:"clear_criteria,omitempty" required:"false" doc:"The criteria that ends it: {expr} or {op, value}; absent clears on the negation of fire_criteria, !(fire)"`
		FireSustain    string         `json:"fire_sustain,omitempty" required:"false" doc:"A Go duration; empty is 0s"`
		ClearSustain   string         `json:"clear_sustain,omitempty" required:"false" doc:"A Go duration; empty is 0s"`
		SampleWindow   string         `json:"sample_window,omitempty" required:"false" doc:"A metric rule's trend window, a Go duration up to 168h: the criteria read window, the series' points over it, oldest first; empty is 0s, no window"`
		Severity       string         `json:"severity,omitempty" required:"false" doc:"The severity level the alarm is raised at, by name; absent or empty, the rule is informational and raises no alarm"`
		FireEventType  string         `json:"fire_event_type" minLength:"1" doc:"The event type the rule writes when it fires, by name (rule-fired is the generic one)"`
		ClearEventType string         `json:"clear_event_type,omitempty" required:"false" doc:"The event type the rule writes when it clears, by name (rule-cleared is the generic one); absent, it writes none"`
		Message        string         `json:"message,omitempty" required:"false" doc:"The alarm message; empty uses the label or the name"`
		Enabled        *bool          `json:"enabled,omitempty" required:"false" doc:"Defaults to true"`
		Product        string         `json:"product,omitempty" required:"false" doc:"Bind the new rule to this product, by name or uuid, in the same write; a point the rule does not fit refuses the create and leaves no rule. Takes what the bind takes"`
		Component      string         `json:"component,omitempty" required:"false" doc:"Bind the new rule to this component, by name, in the same write"`
		Transport      string         `json:"transport,omitempty" required:"false" doc:"Bind the new rule to this transport, by name, in the same write"`
	}
}

// renameEventRuleInput is the :rename body. The name rule lives here, in the
// contract, as well as in the gateway's shared validator: the pattern and the
// ceiling are what the generated client, CLI, and JSONSchema enforce.
type renameEventRuleInput struct {
	Name string `path:"name" doc:"The rule's current name"`
	Body struct {
		Name string `json:"name" minLength:"1" maxLength:"100" pattern:"^[a-z0-9][a-z0-9-]*$" doc:"The rule's new name, unique among rules (lowercase letters, digits, hyphens)"`
	}
}

type updateEventRuleInput struct {
	Name string `path:"name" doc:"The rule's name"`
	Body struct {
		Label          *string        `json:"label,omitempty" required:"false" doc:"A human label; also the alarm message when message is empty"`
		Description    *string        `json:"description,omitempty" required:"false" doc:"What the rule watches for and why"`
		SampleKey      *string        `json:"sample_key,omitempty" required:"false" doc:"The property or metric the rule reads"`
		FireCriteria   *criteriaInput `json:"fire_criteria,omitempty" required:"false" doc:"The criteria the rule fires on: {expr}, or the short form {op, value}"`
		ClearCriteria  *criteriaInput `json:"clear_criteria,omitempty" required:"false" doc:"The criteria that ends it: {expr} or {op, value}; absent clears on the negation of fire_criteria, !(fire)"`
		ClearNegates   bool           `json:"clear_negates,omitempty" required:"false" doc:"Drop the clear criteria, so the rule clears on the negation of its fire criteria"`
		FireSustain    *string        `json:"fire_sustain,omitempty" required:"false" doc:"How long the fire criteria must hold, a Go duration (e.g. 30s); empty is 0s"`
		ClearSustain   *string        `json:"clear_sustain,omitempty" required:"false" doc:"How long the clear criteria must hold, a Go duration; empty is 0s"`
		SampleWindow   *string        `json:"sample_window,omitempty" required:"false" doc:"How far back the criteria's window reads the metric's series, a Go duration up to 168h; empty is 0s, no window"`
		Severity       *string        `json:"severity,omitempty" required:"false" doc:"The severity level the alarm is raised at, by name; empty makes the rule informational (no alarm)"`
		FireEventType  *string        `json:"fire_event_type,omitempty" required:"false" doc:"The event type the rule writes when it fires, by name; it cannot be emptied"`
		ClearEventType *string        `json:"clear_event_type,omitempty" required:"false" doc:"The event type the rule writes when it clears, by name; empty writes none"`
		Message        *string        `json:"message,omitempty" required:"false" doc:"The alarm message; empty uses the label or the name"`
		Enabled        *bool          `json:"enabled,omitempty" required:"false" doc:"Whether the rule evaluates; defaults to true on create"`
	}
}

// registerEventRuleRoutes wires event rule authoring (#918), and the rule's
// live state (#921): the rules that raise alarms, gated rule:*. A rule reads
// like a catalog (rule:read from any grant), its live state fenced to the
// caller's component read scope; writing one takes an all-scope grant, since
// its bindings may reach the whole fleet (ruling 2 on #819, amended #921).
// Official rules are read-only; where a rule applies is its bindings
// (registerEventRuleBindingRoutes).
func registerEventRuleRoutes(api huma.API, a *authenticator, gw storage.Gateway) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-event-rule",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/event-rules",
		Summary:     "List event rules",
		Description: "Lists the event rules, the authored config that raises alarms, each with its live state as counts (firing, open_alarms, pending_streaks) read in the same query. Rules read like a catalog: every rule is listed whatever the caller's scope, while the counts cover only components the caller may read. Gated by rule:read.",
	}, "rule", "read"), func(ctx context.Context, _ *struct{}) (*listEventRulesOutput, error) {
		rs, err := gw.ListEventRules(ctx, a.scopeFor(ctx, "component", "read"))
		if err != nil {
			return nil, mapEventRuleErr(err)
		}
		out := &listEventRulesOutput{}
		out.Body.EventRules = make([]eventRuleBody, 0, len(rs))
		for i := range rs {
			out.Body.EventRules = append(out.Body.EventRules, toEventRuleBody(&rs[i]))
		}
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "get-event-rule",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/event-rules/{namespace}/{name}",
		Summary:     "Get an event rule",
		Description: "Returns one event rule by name, with its live state as counts over the components the caller may read. Gated by rule:read.",
	}, "rule", "read"), func(ctx context.Context, in *eventRuleNameInput) (*eventRuleOutput, error) {
		r, err := gw.GetEventRule(ctx, in.Name, a.scopeFor(ctx, "component", "read"))
		if err != nil {
			return nil, mapEventRuleErr(err)
		}
		return &eventRuleOutput{Body: toEventRuleBody(r)}, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID:   "create-event-rule",
		Method:        http.MethodPost,
		Path:          "/event-rules",
		DefaultStatus: http.StatusCreated,
		Summary:       "Create an event rule",
		Description:   "Authors a rule that fires on each component it is bound to (POST /event-rules/{namespace}/{name}/bindings; a new rule is bound nowhere) when its sample key meets the fire criteria for the fire sustain, and clears when the clear criteria (or the negation of fire) holds for the clear sustain. It names the event type it writes when it fires (required) and, optionally, when it clears; with a severity it also raises an alarm while it is firing, and without one it is informational. Criteria are expressions over the sample (value, key, instance, source, component.name, component.type, component.relationship_instances) yielding true or false; a metric rule with a sample_window also reads window, the series' points over that span, oldest first, so slope, growth and span can fire it on a sustained trend (criteria that read window need a sample_window, and a sample_window needs criteria that read it), and any metric rule may read age, how long the series has run in seconds (a process's own key, since the process started), to hold a trend until a fill or a restart's refill is past; a body may give {expr} or the short form {op, value}, and the answer is always {expr}. The key must be a registered property or metric, the criteria must compile against its lane (an unknown name or a result that is not a bool is a 422 naming the criteria, line and column), the event types registered and the severity, when given, a level that exists (else 422); a name already taken is a 409. A product, component or transport in the body binds the new rule there in the same write, as every rule kind's create may: it takes what the bind takes (rule:read and the point's write permission, a product or transport binding an all-scope grant), and a point the rule does not fit refuses the create with the bind's status and leaves no rule. Audited. Gated by rule:create, with an all-scope grant.",
	}, "rule", "create"), func(ctx context.Context, in *createEventRuleInput) (*eventRuleOutput, error) {
		b := in.Body
		fire, err := fromCriteriaBody(b.FireCriteria)
		if err != nil {
			return nil, err
		}
		spec := storage.EventRuleSpec{Name: b.Name, Label: b.Label, Description: b.Description, SampleKey: b.SampleKey,
			Fire: fire, Severity: b.Severity, Message: b.Message, Enabled: b.Enabled,
			FireEventType: b.FireEventType, ClearEventType: b.ClearEventType, VariableRead: a.scopeFor(ctx, "variable", "read"),
			ComponentRead: a.scopeFor(ctx, "component", "read")}
		if b.ClearCriteria != nil {
			c, err := fromCriteriaBody(*b.ClearCriteria)
			if err != nil {
				return nil, err
			}
			spec.Clear = &c
		}
		if spec.FireSustain, err = parseSustain("fire_sustain", b.FireSustain); err != nil {
			return nil, err
		}
		if spec.ClearSustain, err = parseSustain("clear_sustain", b.ClearSustain); err != nil {
			return nil, err
		}
		if spec.SampleWindow, err = parseSustain("sample_window", b.SampleWindow); err != nil {
			return nil, err
		}
		if b.Product != "" || b.Component != "" || b.Transport != "" {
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
			spec.Bind = &storage.EventRuleBindingSpec{Product: b.Product, Component: b.Component, Transport: b.Transport, VariableRead: spec.VariableRead}
			spec.BindRead, spec.BindAction = a.scopeFor(ctx, "component", "read"), a.scopeFor(ctx, "component", "update")
		}
		r, err := gw.CreateEventRule(ctx, actorID(ctx), spec, a.scopeFor(ctx, "rule", "create"))
		if err != nil {
			if isEventBindingRefusal(err) {
				return nil, mapEventRuleBindingCreateErr(err)
			}
			return nil, mapEventRuleErr(err)
		}
		return rereadEventRule(ctx, a, gw, r.Name)
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "update-event-rule",
		Method:      http.MethodPatch,
		Path:        "/event-rules/{namespace}/{name}",
		Summary:     "Update an event rule",
		Description: "Patches a rule (an absent field is unchanged), bumping its version; disabling it stops new opens. Criteria take {expr} or the short form {op, value}, compiled as on create (a 422 names the criteria, line and column). An empty severity makes the rule informational and an empty clear_event_type drops its clear event; the fire event type cannot be emptied (422). A changed key or criteria is held to every binding of the rule: a point that does not report a changed key, or an override whose criteria no longer compile beside the rule's, refuses the edit with a 422 naming the binding when the caller reads the component it is on, and no binding otherwise. Official rules are read-only (409). Audited. Gated by rule:update, with an all-scope grant.",
	}, "rule", "update"), func(ctx context.Context, in *updateEventRuleInput) (*eventRuleOutput, error) {
		b := in.Body
		patch := storage.EventRulePatch{Label: b.Label, Description: b.Description, SampleKey: b.SampleKey,
			ClearNegates: b.ClearNegates, Severity: b.Severity, Message: b.Message, Enabled: b.Enabled,
			FireEventType: b.FireEventType, ClearEventType: b.ClearEventType, VariableRead: a.scopeFor(ctx, "variable", "read"),
			ComponentRead: a.scopeFor(ctx, "component", "read")}
		if b.FireCriteria != nil {
			c, err := fromCriteriaBody(*b.FireCriteria)
			if err != nil {
				return nil, err
			}
			patch.Fire = &c
		}
		if b.ClearCriteria != nil {
			c, err := fromCriteriaBody(*b.ClearCriteria)
			if err != nil {
				return nil, err
			}
			patch.Clear = &c
		}
		if b.FireSustain != nil {
			d, err := parseSustain("fire_sustain", *b.FireSustain)
			if err != nil {
				return nil, err
			}
			patch.FireSustain = &d
		}
		if b.ClearSustain != nil {
			d, err := parseSustain("clear_sustain", *b.ClearSustain)
			if err != nil {
				return nil, err
			}
			patch.ClearSustain = &d
		}
		if b.SampleWindow != nil {
			d, err := parseSustain("sample_window", *b.SampleWindow)
			if err != nil {
				return nil, err
			}
			patch.SampleWindow = &d
		}
		r, err := gw.UpdateEventRule(ctx, actorID(ctx), in.Name, patch, a.scopeFor(ctx, "rule", "update"))
		if err != nil {
			if e := a.unfitBindings(ctx, gw, err); e != nil {
				return nil, e
			}
			return nil, mapEventRuleErr(err)
		}
		return rereadEventRule(ctx, a, gw, r.Name)
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "rename-event-rule",
		Method:      http.MethodPost,
		Path:        "/event-rules/{namespace}/{name}:rename",
		Summary:     "Rename an event rule",
		Description: "Moves an operator rule's name, the address an operator types. A separate act from an update, because it breaks bookmarks and integration config outside this system; inside it nothing breaks, since every reference holds the rule's uuid (an alarm's raised_by_rule_id and dedup key, a firing, a streak, an event's derived_by_rule_id). Not a material change: no version bump, streaks keep running and firings stay. An event keeps the name it was written under (derived_by_rule); the rule's next events carry the new one. An official rule keeps its name (409), a taken name is a 409, an illegal or uuid-shaped one a 422. Returns the rule with its uuid. Audited. Gated by rule:update, with an all-scope grant.",
	}, "rule", "update"), func(ctx context.Context, in *renameEventRuleInput) (*eventRuleOutput, error) {
		r, err := gw.RenameEventRule(ctx, actorID(ctx), in.Name, in.Body.Name, a.scopeFor(ctx, "rule", "update"))
		if err != nil {
			return nil, mapEventRuleErr(err)
		}
		return rereadEventRule(ctx, a, gw, r.Name)
	})

	huma.Register(api, a.gated(removes(removalHard, huma.Operation{
		OperationID:   "delete-event-rule",
		Method:        http.MethodDelete,
		Path:          "/event-rules/{namespace}/{name}",
		DefaultStatus: http.StatusNoContent,
		Summary:       "Delete an event rule",
		Description:   "Removes an operator rule; an official rule is read-only (409). Audited. Gated by rule:delete, with an all-scope grant.",
	}), "rule", "delete"), func(ctx context.Context, in *eventRuleNameInput) (*struct{}, error) {
		if err := gw.DeleteEventRule(ctx, actorID(ctx), in.Name, a.scopeFor(ctx, "rule", "delete")); err != nil {
			return nil, mapEventRuleErr(err)
		}
		return nil, nil
	})
}

type ruleOpenAlarmBody struct {
	AlarmID     string    `json:"alarm_id"`
	Component   string    `json:"component" doc:"The component, by name"`
	ComponentID string    `json:"component_id" doc:"The component's uuid"`
	Instance    string    `json:"instance,omitempty" doc:"The sample instance (an endpoint) the alarm is about"`
	Severity    string    `json:"severity"`
	RaisedAt    time.Time `json:"raised_at"`
}

type ruleStreakBody struct {
	Component        string     `json:"component" doc:"The component, by name"`
	ComponentID      string     `json:"component_id" doc:"The component's uuid"`
	Instance         string     `json:"instance,omitempty"`
	Pending          string     `json:"pending" enum:"fire,clear" doc:"The action the rule's samples point at, waiting out its sustain"`
	Since            time.Time  `json:"since" doc:"When the streak began"`
	InputsCapturedAt *time.Time `json:"inputs_captured_at,omitempty" required:"false" doc:"The time of the newest sample the streak was last written on; absent on a streak written before it was kept"`
	InputsChangedAt  *time.Time `json:"inputs_changed_at,omitempty" required:"false" doc:"When an input last moved: the time of the newest sample when it was newer than the one before it"`
}

type ruleFiringBody struct {
	Component   string    `json:"component" doc:"The component, by name"`
	ComponentID string    `json:"component_id" doc:"The component's uuid"`
	Instance    string    `json:"instance,omitempty" doc:"The sample instance (an endpoint) it fired on"`
	Since       time.Time `json:"since" doc:"When the rule fired there"`
}

type eventRuleStateOutput struct {
	Body struct {
		Firings []ruleFiringBody    `json:"firings" doc:"The rule's firings, informational or not"`
		Open    []ruleOpenAlarmBody `json:"open" doc:"The alarms the rule raised that are still open"`
		Pending []ruleStreakBody    `json:"pending" doc:"The rule's streaks waiting out a sustain"`
		// LastJudgedAt names no component, so it is not fenced by the read scope.
		LastJudgedAt *time.Time `json:"last_judged_at,omitempty" required:"false" doc:"When the rule last evaluated a sample, to within 5s; absent when it never has. It moves only when the rule evaluates a sample: a value that changed, or one a streak, a window, an age or a variable makes it evaluate. A key that keeps arriving at the same value leaves it where it was, so it is not when the key last arrived"`
		// CriteriaError names no component either.
		CriteriaError *criteriaErrorBody `json:"criteria_error,omitempty" required:"false" doc:"Why the rule's stored criteria do not compile; absent when they compile. While present the rule holds"`
	}
}

func registerEventRuleStateRoute(api huma.API, a *authenticator, gw storage.Gateway) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "get-event-rule-state",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/event-rules/{namespace}/{name}/state",
		Summary:     "Get an event rule's live state",
		Description: "What a rule holds right now: its firings (one per component and instance, whether or not it raises an alarm), the alarms it raised that are still open, each on a component and instance, its streaks waiting out a sustain, and when it last evaluated a sample. Only firings, alarms and streaks on components the caller may read are listed. Gated by rule:read.",
	}, "rule", "read"), func(ctx context.Context, in *eventRuleNameInput) (*eventRuleStateOutput, error) {
		st, err := gw.EventRuleState(ctx, in.Name, a.scopeFor(ctx, "component", "read"))
		if err != nil {
			return nil, mapEventRuleErr(err)
		}
		out := &eventRuleStateOutput{}
		out.Body.LastJudgedAt = st.LastJudgedAt
		out.Body.CriteriaError = toCriteriaErrorBody(st.CriteriaError)
		out.Body.Firings = make([]ruleFiringBody, 0, len(st.Firings))
		for _, k := range st.Firings {
			out.Body.Firings = append(out.Body.Firings, ruleFiringBody{Component: k.ComponentName, ComponentID: k.ComponentID,
				Instance: k.Instance, Since: k.Since})
		}
		out.Body.Open = make([]ruleOpenAlarmBody, 0, len(st.Open))
		for _, o := range st.Open {
			out.Body.Open = append(out.Body.Open, ruleOpenAlarmBody{AlarmID: o.AlarmID, Component: o.ComponentName,
				ComponentID: o.ComponentID, Instance: o.Instance, Severity: o.Severity, RaisedAt: o.RaisedAt})
		}
		out.Body.Pending = make([]ruleStreakBody, 0, len(st.Pending))
		for _, s := range st.Pending {
			out.Body.Pending = append(out.Body.Pending, ruleStreakBody{Component: s.ComponentName, ComponentID: s.ComponentID,
				Instance: s.Instance, Pending: s.Pending, Since: s.Since,
				InputsCapturedAt: s.InputsCapturedAt, InputsChangedAt: s.InputsChangedAt})
		}
		return out, nil
	})
}

// rereadEventRule answers a write with the rule as the caller reads it: the
// write's own counts are fleet-wide, and the caller's component read scope may
// be narrower than its all-scope rule grant.
func rereadEventRule(ctx context.Context, a *authenticator, gw storage.Gateway, name string) (*eventRuleOutput, error) {
	r, err := gw.GetEventRule(ctx, name, a.scopeFor(ctx, "component", "read"))
	if err != nil {
		return nil, mapEventRuleErr(err)
	}
	return &eventRuleOutput{Body: toEventRuleBody(r)}, nil
}

// criteriaProblem is a 422 for a criterion that did not compile, located at
// the criteria's expression (or at the criteria, when the body gave the short
// form), carrying the line and column of the fault when it has one.
func criteriaProblem(ce *rules.CriteriaError) error {
	loc := "body." + ce.Field
	if !ce.Short {
		loc += ".expr"
	}
	d := &huma.ErrorDetail{Location: loc, Message: ce.Err.Error()}
	var ee *expression.Error
	if errors.As(ce, &ee) {
		d.Message = ee.Message
		if ee.Line > 0 {
			v := map[string]any{"line": ee.Line, "column": ee.Column, "phase": string(ee.Phase)}
			if ee.Code != "" {
				v["code"] = ee.Code
			}
			d.Value = v
		}
	}
	return huma.Error422UnprocessableEntity(ce.Field+": "+d.Message, d)
}

func mapEventRuleErr(err error) error {
	if refErr, ok := mapRefErr(err); ok {
		return refErr
	}
	switch {
	case errors.Is(err, storage.ErrEventRuleNotFound):
		return huma.Error404NotFound("event rule not found")
	case errors.Is(err, storage.ErrEventRuleOfficial):
		return huma.Error409Conflict("an official event rule is read-only")
	case errors.Is(err, storage.ErrEventRuleExists):
		return huma.Error409Conflict("an event rule already has that name")
	case errors.Is(err, storage.ErrEventRuleForbidden):
		return huma.Error403Forbidden("writing an event rule needs an all-scope grant: its bindings may reach the whole fleet")
	case errors.Is(err, storage.ErrCriteriaUpstreamForbidden):
		return huma.Error403Forbidden("criteria that read a value through a relationship (upstream) take component:read on an all-scope grant: the upstream they read can be any component, and changes whenever the relationship does")
	case errors.Is(err, storage.ErrCriteriaVariableForbidden):
		return huma.Error403Forbidden("criteria that read a variable take variable:read over every component or system they evaluate on: all-scope for a rule or a product, transport or standard binding")
	case errors.Is(err, storage.ErrEventRuleInvalid):
		var ce *rules.CriteriaError
		if errors.As(err, &ce) {
			return criteriaProblem(ce)
		}
		return huma.Error422UnprocessableEntity(err.Error())
	}
	return huma.Error500InternalServerError("event rule operation failed")
}

// isEventBindingRefusal is a create's same-write bind refused as a bind is.
func isEventBindingRefusal(err error) bool {
	return errors.Is(err, storage.ErrEventRuleBindingUnfit) || errors.Is(err, storage.ErrEventRuleBindingInvalid) ||
		errors.Is(err, storage.ErrEventRuleBindingExists) || errors.Is(err, storage.ErrComponentNotFound) ||
		errors.Is(err, storage.ErrComponentForbidden)
}
