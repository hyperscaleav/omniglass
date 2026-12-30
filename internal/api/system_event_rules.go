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

// System event rules (#3205, #3253, ADR-3200): the catalog of evaluations over
// a standard's slots together. A rule reads like a catalog (rule:read from
// any grant) and is written under rule:create, rule:update and rule:delete
// with an all-scope grant, as a component event rule is, since its bindings
// may reach any system. Where it applies is its bindings
// (registerSystemEventRuleBindingRoutes). A preview against a system also
// needs the system in the caller's system:read, and names its members only
// within component:read.

type systemEventRuleReadBody struct {
	Slot string `json:"slot" doc:"The slot it reads"`
	Key  string `json:"key" doc:"The property or metric it reads there, by its exact name"`
}

type systemEventRuleBody struct {
	ID               string                    `json:"id" doc:"The rule's uuid, the stable form of name"`
	Name             string                    `json:"name" doc:"The rule's name, unique in its namespace"`
	Namespace        string                    `json:"namespace" doc:"The namespace the row lives in: builtin for the platform's shipped rows, local for the operator's (ADR-0318). Its address is /system-event-rules/{namespace}/{name}"`
	Official         bool                      `json:"official" doc:"Shipped with the platform: read-only, overridden per binding"`
	Label            string                    `json:"label,omitempty"`
	Description      string                    `json:"description,omitempty"`
	FireCriteria     criteriaBody              `json:"fire_criteria" doc:"When the rule fires, {expr}: an expression over a system's slots, reading slot.<name>[\"<key>\"] (one member's current value, by the property's exact name, the rule then running once for each member), slot.<name>[\"<key>\"][<instance>] (one instance of it), slot.<name>.expected_input, .route_instance and .member; the slot as a whole as slot.<name>.members, .quorum, .satisfying (members that work: no open alarm that means outage, and, for a service, still listing this system) and .healthy (those of them with no open alarm that means degraded); every slot in use as the list slots, each with .name, .quorum, .satisfying, .healthy and .members; every member of the system as the list members, and the ones in no slot as unslotted, each member with .name, .slot, .alarm_effect (outage, degraded or none, the strongest effect of its open alarms), .product_kind (device, app or service), .presence (for a service in a slot, live, missing once it no longer lists this system, or unknown while it is down; else empty) and its values as m[\"<key>\"]; and the system's own values as system[\"<key>\"]. No rule reads health"`
	ClearCriteria    *criteriaBody             `json:"clear_criteria,omitempty" doc:"When a firing rule clears, {expr}; absent clears on the negation of fire. A rule that gates on what the room's schedule moves (power, occupancy) clears on the fault's own reading, so it holds when the gate falls"`
	FireSustain      string                    `json:"fire_sustain" doc:"How long fire must hold before the rule fires, a Go duration (0s fires at once)"`
	ClearSustain     string                    `json:"clear_sustain" doc:"How long clear must hold before the rule clears, a Go duration"`
	Severity         string                    `json:"severity,omitempty" doc:"The severity level the system's alarm opens at while the rule is fired, by name; absent, the rule writes its events alone and opens no alarm"`
	FireEventType    string                    `json:"fire_event_type" doc:"The event type the rule writes on the system when it fires, by name"`
	ClearEventType   string                    `json:"clear_event_type,omitempty" doc:"The event type the rule writes on the system when it clears, by name; absent, it writes none"`
	Message          string                    `json:"message,omitempty" doc:"The message its events and alarm carry; the rule's label or name when empty"`
	Enabled          bool                      `json:"enabled" doc:"The rule's global switch: off, it evaluates nowhere, whatever its bindings say"`
	Explains         []string                  `json:"explains" doc:"The rules whose alarms this rule's alarm explains on a slot and member both name: a routing mismatch explains the no-picture it causes, so the no-picture alarm is caused by it, and its notifications are suppressed while it is"`
	Slots            []string                  `json:"slots" doc:"The slots its criteria name (slot.<name>): a standard it binds to must declare every one. Empty for a rule that reads only members, unslotted, slots and system"`
	Reads            []systemEventRuleReadBody `json:"reads" doc:"The keys the rule reads on each slot, derived from its criteria: a member's sample of one of them evaluates the rule on its system"`
	Variables        []string                  `json:"variables" doc:"The variables the criteria read by name (var[\"<name>\"]), sorted, each resolved for the system evaluated; a write of one evaluates again the systems under it"`
	CriteriaError    *criteriaErrorBody        `json:"criteria_error,omitempty" required:"false" doc:"Why the rule's criteria no longer compile against the catalog (a key retired), with the criteria, line and column; absent when they do. While present the rule evaluates nothing, and it can still be disabled or deleted"`
	CriteriaWarnings []criteriaErrorBody       `json:"criteria_warnings,omitempty" required:"false" doc:"The warnings the stored criteria compile with (a likely mistake, such as == against a decimal), each with its code; notes only, never a fault: the rule evaluates all the same"`
	Version          int                       `json:"version" doc:"Bumps on every update that changes the rule; a rename is not one"`
	Firing           int                       `json:"firing" doc:"How many firings the rule holds right now, one per system and fill, whether or not it opens an alarm, on the systems the caller's system:read admits"`
	OpenAlarms       int                       `json:"open_alarms" doc:"How many system alarms the rule opened are still open right now, on the systems the caller's system:read admits"`
	PendingStreaks   int                       `json:"pending_streaks" doc:"How many of the rule's streaks are waiting out a sustain right now, on the systems the caller's system:read admits"`
	CreatedAt        time.Time                 `json:"created_at"`
	UpdatedAt        time.Time                 `json:"updated_at"`
}

func readBodies(rs []rules.SlotRead) []systemEventRuleReadBody {
	out := make([]systemEventRuleReadBody, 0, len(rs))
	for _, x := range rs {
		out = append(out, systemEventRuleReadBody{Slot: x.Slot, Key: x.Key})
	}
	return out
}

func toSystemEventRuleBody(r *storage.SystemEventRule) systemEventRuleBody {
	return systemEventRuleBody{ID: r.ID, Name: r.Name, Namespace: r.Namespace, Official: r.Official, Label: r.Label, Description: r.Description,
		FireCriteria: criteriaBody{Expr: r.FireCriteria}, ClearCriteria: exprBody(nonEmpty(r.ClearCriteria)), FireSustain: r.FireSustain.String(),
		ClearSustain: r.ClearSustain.String(), Severity: r.Severity, FireEventType: r.FireEventType, ClearEventType: r.ClearEventType,
		Message: r.Message, Enabled: r.Enabled, Explains: orEmpty(r.Explains), Slots: orEmpty(r.Slots), Reads: readBodies(r.Reads), Variables: orEmpty(r.Variables),
		CriteriaError: toCriteriaErrorBody(r.CriteriaError), CriteriaWarnings: toCriteriaWarnings(r.CriteriaWarnings), Version: r.Version, Firing: r.Firing, OpenAlarms: r.OpenAlarms, PendingStreaks: r.PendingStreaks,
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt}
}

// SystemEventRuleSpecBody is the rule spec create and update share. It is
// exported because Huma leaves an unexported embedded struct's fields out of
// the generated schema, which then refuses them as unknown properties.
type SystemEventRuleSpecBody struct {
	Label          *string    `json:"label,omitempty" doc:"The rule's label"`
	Description    *string    `json:"description,omitempty" doc:"What the rule says about a room, in a sentence"`
	FireCriteria   *exprInput `json:"fire_criteria,omitempty" doc:"When the rule fires (required on create), {expr}: an expression over a standard's slots. A key the catalog does not hold is refused, naming the line and column"`
	ClearCriteria  *exprInput `json:"clear_criteria,omitempty" doc:"When a firing rule clears, {expr}; absent on create clears on the negation of fire"`
	FireSustain    *string    `json:"fire_sustain,omitempty" doc:"How long fire must hold before the rule fires, a Go duration; empty is 0s"`
	ClearSustain   *string    `json:"clear_sustain,omitempty" doc:"How long clear must hold before the rule clears, a Go duration; empty is 0s"`
	Severity       *string    `json:"severity,omitempty" doc:"The severity level the system's alarm opens at, by name; absent or empty, the rule writes its events alone"`
	FireEventType  *string    `json:"fire_event_type,omitempty" doc:"The event type the rule writes when it fires, by name (required on create; rule-fired is the generic one)"`
	ClearEventType *string    `json:"clear_event_type,omitempty" doc:"The event type the rule writes when it clears, by name (rule-cleared is the generic one); empty writes none"`
	Message        *string    `json:"message,omitempty" doc:"The message its events and alarm carry"`
	Enabled        *bool      `json:"enabled,omitempty" doc:"Whether the rule evaluates where it is bound; true on create. Disabling it ends what it holds"`
	Explains       []string   `json:"explains,omitempty" doc:"The rules (by name) whose alarms this rule's alarm explains on a slot and member both name; replaces the list when given. A name that is not another system event rule is a 422"`
}

func (b SystemEventRuleSpecBody) spec(name string) (storage.SystemEventRuleSpec, error) {
	fire, err := durationFrom("fire_sustain", b.FireSustain)
	if err != nil {
		return storage.SystemEventRuleSpec{}, err
	}
	clear, err := durationFrom("clear_sustain", b.ClearSustain)
	if err != nil {
		return storage.SystemEventRuleSpec{}, err
	}
	var fireExpr, clearExpr *string
	if b.FireCriteria != nil {
		fireExpr = &b.FireCriteria.Expr
	}
	if b.ClearCriteria != nil {
		clearExpr = &b.ClearCriteria.Expr
	}
	return storage.SystemEventRuleSpec{Name: name, Label: b.Label, Description: b.Description, FireCriteria: fireExpr,
		ClearCriteria: clearExpr, FireSustain: fire, ClearSustain: clear, Severity: b.Severity,
		FireEventType: b.FireEventType, ClearEventType: b.ClearEventType, Message: b.Message, Enabled: b.Enabled, Explains: b.Explains}, nil
}

type systemEventRuleNameInput struct {
	Name string `path:"name" doc:"The rule's name" example:"no-picture-main-display"`
}

type createSystemEventRuleInput struct {
	Body struct {
		CatalogCreateNamespace
		Name     string `json:"name" minLength:"1" doc:"The rule's name (lowercase kebab)"`
		Platform bool   `json:"platform,omitempty" required:"false" doc:"Bind the new rule at the platform (every system) in the same write; its criteria then read only members, unslotted, slots and system, and name no slot, since no slot name is common to every system. Takes what a platform binding takes: rule:update, system:update, system:read and component:read on all-scope grants"`
		Standard string `json:"standard,omitempty" required:"false" doc:"Bind the new rule to this standard, by name or uuid, in the same write: a standard that does not declare a slot the rule reads refuses the create (422 naming the slot) and leaves no rule. Takes what a standard binding takes: rule:read and standard:update with an all-scope grant"`
		System   string `json:"system,omitempty" required:"false" doc:"Bind the new rule to this system, by name, in the same write, as standard does; takes what a system binding takes: rule:read and system:update over the system"`
		SystemEventRuleSpecBody
	}
}

type updateSystemEventRuleInput struct {
	Name string `path:"name" doc:"The rule's name" example:"no-picture-main-display"`
	Body struct {
		SystemEventRuleSpecBody
		ClearNegates bool `json:"clear_negates,omitempty" required:"false" doc:"Drop the clear criteria, so the rule clears on the negation of its fire criteria"`
	}
}

type systemEventRuleOutput struct {
	Body systemEventRuleBody
}

type listSystemEventRulesOutput struct {
	Body struct {
		SystemEventRules []systemEventRuleBody `json:"system_event_rules"`
	}
}

// renameSystemEventRuleInput is the :rename body, its name rule in the
// contract as every rule kind's rename has it.
type renameSystemEventRuleInput struct {
	Name string `path:"name" doc:"The rule's current name"`
	Body struct {
		Name string `json:"name" minLength:"1" maxLength:"100" pattern:"^[a-z0-9][a-z0-9-]*$" doc:"The rule's new name, unique among system event rules (lowercase letters, digits, hyphens)"`
	}
}

type systemRuleMemberBody struct {
	Slot        string `json:"slot" doc:"A slot the rule reads or its alarm names; empty for a member in no slot"`
	Component   string `json:"component,omitempty" doc:"The slot's member in the fill, by name; absent when the caller may not read it"`
	ComponentID string `json:"component_id,omitempty" doc:"The member's uuid; absent when the caller may not read it"`
	System      string `json:"system,omitempty" doc:"The slot's member when it is a child system (a slot that holds systems), by name; absent for a component, or when the caller may not read it"`
	SystemID    string `json:"system_id,omitempty" doc:"That child system's uuid"`
}

type systemRuleFiringBody struct {
	System        string                 `json:"system" doc:"The system, by name"`
	SystemID      string                 `json:"system_id" doc:"The system's uuid"`
	Members       []systemRuleMemberBody `json:"members" doc:"The fill: each read slot's member; empty for a rule that reads the whole system, which holds one firing per system"`
	MembersHidden int                    `json:"members_hidden" doc:"How many of the fill's members the caller may not read, listed by slot alone"`
	Since         time.Time              `json:"since" doc:"When the rule fired there"`
}

type systemRuleOpenAlarmBody struct {
	AlarmID       string                 `json:"alarm_id"`
	System        string                 `json:"system" doc:"The system, by name"`
	SystemID      string                 `json:"system_id" doc:"The system's uuid"`
	Members       []systemRuleMemberBody `json:"members" doc:"What the alarm is about: each read slot's member, or, for a rule that reads the whole system, the members and slots the alarm names"`
	MembersHidden int                    `json:"members_hidden" doc:"How many of the fill's members the caller may not read"`
	Severity      string                 `json:"severity"`
	RaisedAt      time.Time              `json:"raised_at"`
}

type systemRuleStreakBody struct {
	System           string                 `json:"system" doc:"The system, by name"`
	SystemID         string                 `json:"system_id" doc:"The system's uuid"`
	Members          []systemRuleMemberBody `json:"members" doc:"The fill: each read slot's member; empty for a rule that reads the whole system, which holds one firing per system"`
	MembersHidden    int                    `json:"members_hidden" doc:"How many of the fill's members the caller may not read"`
	Pending          string                 `json:"pending" enum:"fire,clear" doc:"The action the fill's readings point at, waiting out its sustain"`
	Since            time.Time              `json:"since" doc:"When the streak began"`
	InputsCapturedAt *time.Time             `json:"inputs_captured_at,omitempty" required:"false" doc:"The time of the newest member sample the streak was last written on; absent on a streak written before it was kept"`
	InputsChangedAt  *time.Time             `json:"inputs_changed_at,omitempty" required:"false" doc:"When an input last moved: the time of the newest member sample when it was newer than the one before it"`
}

type systemEventRuleStateOutput struct {
	Body struct {
		Firings       []systemRuleFiringBody    `json:"firings" doc:"The rule's firings, one per system and fill, with or without an alarm"`
		Open          []systemRuleOpenAlarmBody `json:"open" doc:"The alarms the rule raised that are still open"`
		Pending       []systemRuleStreakBody    `json:"pending" doc:"The rule's streaks waiting out a sustain"`
		CriteriaError *criteriaErrorBody        `json:"criteria_error,omitempty" required:"false" doc:"Why the rule's stored criteria do not compile; absent when they compile. While present the rule evaluates nothing"`
	}
}

func toSystemRuleMembers(ms []storage.SystemRuleMember) []systemRuleMemberBody {
	out := make([]systemRuleMemberBody, 0, len(ms))
	for _, m := range ms {
		out = append(out, systemRuleMemberBody{Slot: m.Slot, Component: m.ComponentName, ComponentID: m.ComponentID, System: m.SystemName, SystemID: m.SystemID})
	}
	return out
}

type previewSystemEventRuleInput struct {
	Body struct {
		Name          string     `json:"name,omitempty" required:"false" doc:"A saved rule to preview, by name: evaluated where its bindings reach unless a point is given, as those bindings make it on each system; absent for a new rule"`
		Standard      string     `json:"standard,omitempty" required:"false" doc:"Evaluate it on the systems built to this standard, by name or uuid"`
		System        string     `json:"system,omitempty" required:"false" doc:"Evaluate it on this system, by name or dotted address"`
		FireCriteria  *exprInput `json:"fire_criteria,omitempty" required:"false" doc:"Draft fire criteria, {expr}, previewed unsaved in place of the rule's own; a system that overrides them keeps its override; required for a new rule"`
		ClearCriteria *exprInput `json:"clear_criteria,omitempty" required:"false" doc:"Draft clear criteria, {expr}, previewed unsaved"`
		ClearNegates  bool       `json:"clear_negates,omitempty" required:"false" doc:"Preview it clearing on the negation of its fire criteria, as an update's clear_negates saves it, in place of the rule's own clear criteria; a system's override stays"`
	}
}

type systemEventRuleSlotReadingBody struct {
	Slot          string                       `json:"slot"`
	Component     string                       `json:"component,omitempty" doc:"The member the fill evaluates, by name; absent when the slot has none, or when the caller may not read it (and then nothing it reports is shown)"`
	ComponentID   string                       `json:"component_id,omitempty"`
	System        string                       `json:"system,omitempty" doc:"The member when it is a child system (a slot that holds systems), by name; absent for a component, or when the caller may not read it"`
	SystemID      string                       `json:"system_id,omitempty" doc:"That child system's uuid"`
	ExpectedInput string                       `json:"expected_input,omitempty"`
	RouteInstance string                       `json:"route_instance,omitempty"`
	Values        map[string]string            `json:"values,omitempty" doc:"The member's current value of each key the rule reads as one value"`
	Instances     map[string]map[string]string `json:"instances,omitempty" doc:"The member's current values of each key the rule reads by instance, by instance"`
}

type systemEventRuleFillBody struct {
	Slots   []systemEventRuleSlotReadingBody `json:"slots"`
	Applies bool                             `json:"applies" doc:"Whether the rule applies to this fill: a slot it reads with no member, or on the choice not taken, a declaration it reads left unset, or a key the member has not reported makes it neither fire nor clear"`
	Missing string                           `json:"missing,omitempty" doc:"Why it does not apply"`
	Would   string                           `json:"would" enum:"fire,clear,hold" doc:"What the rule would do on this reading"`
	Error   string                           `json:"error,omitempty"`
}

type previewSystemEventOwnerBody struct {
	Owner   string                    `json:"owner" doc:"The system, by name"`
	OwnerID string                    `json:"owner_id" doc:"The system's uuid"`
	Bound   bool                      `json:"bound" doc:"Whether a binding of the saved rule reaches the system; when none does, the rule's own fields are previewed there"`
	Error   string                    `json:"error,omitempty" doc:"Why the criteria in force there do not compile against the system's standard, or read a variable the caller may not read there"`
	Fills   []systemEventRuleFillBody `json:"fills" doc:"One per way the rule's read slots are filled: a slot read one member at a time gives one per member, and a rule that reads only lists gives one for the whole system"`
}

type previewSystemEventRuleOutput struct {
	Body struct {
		PreviewEnvelope
		Owners []previewSystemEventOwnerBody `json:"owners" doc:"The systems evaluated, by name, at most owner_cap of them"`
	}
}

func registerSystemEventRuleRoutes(api huma.API, a *authenticator, gw storage.Gateway) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-system-event-rule",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/system-event-rules",
		Summary:     "List system event rules",
		Description: "Lists the system event rules, the catalog of evaluations over a standard's slots together, by name, each with its live state (firing, open_alarms, pending_streaks) counted on the systems the caller's system:read admits. A rule applies where it is bound (GET /system-event-rules/{namespace}/{name}/bindings). Rules read like a catalog: every rule is listed whatever the caller's scope. Gated by rule:read.",
	}, "rule", "read"), func(ctx context.Context, _ *struct{}) (*listSystemEventRulesOutput, error) {
		rs, err := gw.ListSystemEventRules(ctx, a.scopeFor(ctx, "system", "read"))
		if err != nil {
			return nil, mapSystemEventRuleErr(err)
		}
		out := &listSystemEventRulesOutput{}
		out.Body.SystemEventRules = make([]systemEventRuleBody, 0, len(rs))
		for i := range rs {
			out.Body.SystemEventRules = append(out.Body.SystemEventRules, toSystemEventRuleBody(&rs[i]))
		}
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "get-system-event-rule",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/system-event-rules/{namespace}/{name}",
		Summary:     "Get a system event rule",
		Description: "Returns one system event rule by name, with the slots and keys it reads. Gated by rule:read.",
	}, "rule", "read"), func(ctx context.Context, in *systemEventRuleNameInput) (*systemEventRuleOutput, error) {
		r, err := gw.GetSystemEventRule(ctx, in.Name)
		if err != nil {
			return nil, mapSystemEventRuleErr(err)
		}
		if err := gw.CountSystemEventRuleState(ctx, r, a.scopeFor(ctx, "system", "read")); err != nil {
			return nil, err
		}
		return &systemEventRuleOutput{Body: toSystemEventRuleBody(r)}, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID:   "create-system-event-rule",
		Method:        http.MethodPost,
		Path:          "/system-event-rules",
		DefaultStatus: http.StatusCreated,
		Summary:       "Create a system event rule",
		Description:   "Authors an evaluation over a standard's slots together, compiled at save against the slots it names and the catalog: slot.<name>[\"<key>\"] reads a member's current value of a property or metric by its exact name, slot.<name>[\"<key>\"][<instance>] one instance of it, and slot.<name>.expected_input, .route_instance and .member the slot's declarations. A key the catalog does not hold, or an expression that does not compile, is a 422 naming the field, line and column. It names the event type it writes on the system when it fires (required) and, optionally, when it clears; with a severity it also opens the system's alarm while it is fired, and without one it writes its events alone. A new rule is bound nowhere unless the body names a standard or a system to bind it to in the same write, as every rule kind's create may: bind it to a standard or a system (POST /system-event-rules/{namespace}/{name}/bindings) for it to evaluate. A name already taken is a 409. Its criteria evaluate over the members of every system it is bound to, now and later, so writing them also takes component:read and, for the child systems that fill slots, system:read, each on an all-scope grant (else a 403), as an override on a standard binding does; the same-write bind takes what the bind takes (at the platform, rule:update and system:update on all-scope grants). Audited. Gated by rule:create.",
	}, "rule", "create"), func(ctx context.Context, in *createSystemEventRuleInput) (*systemEventRuleOutput, error) {
		spec, err := in.Body.spec(in.Body.Name)
		if err != nil {
			return nil, err
		}
		spec.VariableRead = a.scopeFor(ctx, "variable", "read")
		spec.ComponentRead = a.scopeFor(ctx, "component", "read")
		spec.SystemRead, spec.SystemUpdate = a.scopeFor(ctx, "system", "read"), a.scopeFor(ctx, "system", "update")
		if in.Body.Platform || in.Body.Standard != "" || in.Body.System != "" {
			point := "standard"
			switch {
			case in.Body.Platform:
				point = "platform"
			case in.Body.System != "":
				point = "system"
			}
			if err := a.systemBindingGate(ctx, point); err != nil {
				return nil, err
			}
			spec.BindPlatform, spec.BindStandard, spec.BindSystem = in.Body.Platform, in.Body.Standard, in.Body.System
		}
		r, err := gw.CreateSystemEventRule(ctx, actorID(ctx), spec, a.scopeFor(ctx, "rule", "create"))
		if err != nil {
			if errors.Is(err, storage.ErrSystemEventRuleBindingUnfit) || errors.Is(err, storage.ErrSystemEventRuleBindingInvalid) ||
				errors.Is(err, storage.ErrSystemEventRuleBindingExists) || errors.Is(err, storage.ErrSystemNotFound) ||
				errors.Is(err, storage.ErrSystemForbidden) {
				return nil, mapSystemEventRuleBindingCreateErr(err)
			}
			return nil, mapSystemEventRuleErr(err)
		}
		return &systemEventRuleOutput{Body: toSystemEventRuleBody(r)}, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "update-system-event-rule",
		Method:      http.MethodPatch,
		Path:        "/system-event-rules/{namespace}/{name}",
		Summary:     "Update a system event rule",
		Description: "Changes the fields the body carries. A changed criteria is held to every binding of the rule: a standard it is bound to (or a bound system's standard) that does not declare a slot the criteria read, or a binding whose overriding criteria no longer compile beside it, refuses the edit with a 422 naming the binding when the caller reads the system it is on (a standard's to any rule editor), and no binding otherwise. Every system the rule reaches or holds anything on is evaluated again in place, as a component event rule's edit is: a firing whose condition still holds under the edit keeps its open alarm, one that no longer holds clears as resolved on the next evaluation, a severity turned off resolves the open alarms and keeps the firings, one turned on opens an alarm for each firing (neither writes an event), and a change from one level to another leaves an open alarm at the level it was raised at. Disabling it ends what it holds (its firings, each with its clear event, and its open alarms, reason rule). A changed criteria also takes component:read and system:read on all-scope grants (else a 403), as on create. An official rule is read-only (409). Audited. Gated by rule:update.",
	}, "rule", "update"), func(ctx context.Context, in *updateSystemEventRuleInput) (*systemEventRuleOutput, error) {
		spec, err := in.Body.spec("")
		if err != nil {
			return nil, err
		}
		if in.Body.ClearNegates {
			if in.Body.ClearCriteria != nil {
				return nil, huma.Error422UnprocessableEntity("give clear_criteria or clear_negates, not both")
			}
			none := ""
			spec.ClearCriteria = &none
		}
		spec.VariableRead = a.scopeFor(ctx, "variable", "read")
		spec.ComponentRead, spec.SystemRead = a.scopeFor(ctx, "component", "read"), a.scopeFor(ctx, "system", "read")
		r, err := gw.UpdateSystemEventRule(ctx, actorID(ctx), in.Name, spec, a.scopeFor(ctx, "rule", "update"))
		if err != nil {
			if e := a.unfitBindings(ctx, gw, err); e != nil {
				return nil, e
			}
			return nil, mapSystemEventRuleErr(err)
		}
		return &systemEventRuleOutput{Body: toSystemEventRuleBody(r)}, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "rename-system-event-rule",
		Method:      http.MethodPost,
		Path:        "/system-event-rules/{namespace}/{name}:rename",
		Summary:     "Rename a system event rule",
		Description: "Moves an operator rule's name, the address an operator types, as every rule kind's rename does. A separate act from an update, because it breaks bookmarks and integration config outside this system; inside it nothing breaks, since every reference holds the rule's uuid (its bindings, firings, streaks and alarms), and another rule's explains, which names rules by name, follows the new one. Not an edit of what the rule evaluates: no version bump, streaks keep running and firings and alarms stay. An event keeps the name it was written under; the rule's next events carry the new one. An official rule keeps its name (409), a taken name is a 409, an illegal or uuid-shaped one a 422. Returns the rule with its uuid. Audited. Gated by rule:update.",
	}, "rule", "update"), func(ctx context.Context, in *renameSystemEventRuleInput) (*systemEventRuleOutput, error) {
		r, err := gw.RenameSystemEventRule(ctx, actorID(ctx), in.Name, in.Body.Name, a.scopeFor(ctx, "rule", "update"))
		if err != nil {
			return nil, mapSystemEventRuleErr(err)
		}
		if err := gw.CountSystemEventRuleState(ctx, r, a.scopeFor(ctx, "system", "read")); err != nil {
			return nil, err
		}
		return &systemEventRuleOutput{Body: toSystemEventRuleBody(r)}, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "get-system-event-rule-state",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/system-event-rules/{namespace}/{name}/state",
		Summary:     "Get a system event rule's live state",
		Description: "What a rule holds right now, as every rule kind's state answers it: its firings (one per system and fill, whether or not it opens an alarm), the alarms it raised that are still open, and its streaks waiting out a sustain, each on a system with the fill's members by slot. Only those on systems the caller's system:read admits are listed, and a member outside component:read is listed by its slot alone (members_hidden counts them). Gated by rule:read.",
	}, "rule", "read"), func(ctx context.Context, in *systemEventRuleNameInput) (*systemEventRuleStateOutput, error) {
		st, err := gw.SystemEventRuleState(ctx, in.Name, a.scopeFor(ctx, "system", "read"), a.scopeFor(ctx, "component", "read"))
		if err != nil {
			return nil, mapSystemEventRuleErr(err)
		}
		out := &systemEventRuleStateOutput{}
		out.Body.CriteriaError = toCriteriaErrorBody(st.CriteriaError)
		out.Body.Firings = make([]systemRuleFiringBody, 0, len(st.Firings))
		for _, k := range st.Firings {
			out.Body.Firings = append(out.Body.Firings, systemRuleFiringBody{System: k.SystemName, SystemID: k.SystemID,
				Members: toSystemRuleMembers(k.Members), MembersHidden: k.MembersHidden, Since: k.Since})
		}
		out.Body.Open = make([]systemRuleOpenAlarmBody, 0, len(st.Open))
		for _, o := range st.Open {
			out.Body.Open = append(out.Body.Open, systemRuleOpenAlarmBody{AlarmID: o.AlarmID, System: o.SystemName, SystemID: o.SystemID,
				Members: toSystemRuleMembers(o.Members), MembersHidden: o.MembersHidden, Severity: o.Severity, RaisedAt: o.RaisedAt})
		}
		out.Body.Pending = make([]systemRuleStreakBody, 0, len(st.Pending))
		for _, k := range st.Pending {
			out.Body.Pending = append(out.Body.Pending, systemRuleStreakBody{System: k.SystemName, SystemID: k.SystemID,
				Members: toSystemRuleMembers(k.Members), MembersHidden: k.MembersHidden, Pending: k.Pending, Since: k.Since,
				InputsCapturedAt: k.InputsCapturedAt, InputsChangedAt: k.InputsChangedAt})
		}
		return out, nil
	})

	huma.Register(api, a.gated(removes(removalHard, huma.Operation{
		OperationID:   "delete-system-event-rule",
		Method:        http.MethodDelete,
		Path:          "/system-event-rules/{namespace}/{name}",
		DefaultStatus: http.StatusNoContent,
		Summary:       "Delete a system event rule",
		Description:   "Removes an operator's rule and its bindings, ending what it holds first (its firings and its open alarms, reason rule). An official rule is read-only (409). Audited. Gated by rule:delete.",
	}), "rule", "delete"), func(ctx context.Context, in *systemEventRuleNameInput) (*struct{}, error) {
		if err := gw.DeleteSystemEventRule(ctx, actorID(ctx), in.Name, a.scopeFor(ctx, "rule", "delete")); err != nil {
			return nil, mapSystemEventRuleErr(err)
		}
		return nil, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "preview-system-event-rule",
		Extensions:  mcpExposed(),
		Method:      http.MethodPost,
		Path:        "/system-event-rules:preview",
		Summary:     "Preview a system event rule",
		Description: "Evaluates a rule as the systems read now, writing nothing: a saved rule (name), as the bindings reaching each system make it (its own fields where none does), with any draft criteria in place of the rule's own as a save would leave them (a system whose bindings override a side keeps its override), or a new rule (fire_criteria). It is evaluated at the point given (standard, system), else on the systems the saved rule's bindings reach, else on every system, within the caller's system:read (a system point that does not exist and one out of it are the same 422, as on every rule kind's preview). Per system, compiled against its slots (its standard's and its own), for each fill (one per member of a slot the rule reads one member at a time, else one for the whole system) it shows what each read slot's member reports, whether the rule applies and whether it would fire, clear or hold. A member outside component:read, or a child system outside system:read, is not named, nor anything it reports, and a fill holding one is not evaluated for the caller (applies false, would hold, the same reason whatever the member reports), so a draft over its keys reads nothing back. At most owner_cap systems are evaluated, by name (owners_judged of owners_total, truncated past it). A draft that does not compile on its own is a 422 naming the field, line and column; one a system's standard does not fit says so on that system. Gated by rule:read.",
	}, "rule", "read"), func(ctx context.Context, in *previewSystemEventRuleInput) (*previewSystemEventRuleOutput, error) {
		b := in.Body
		spec := storage.SystemEventRulePreviewSpec{Name: b.Name, Standard: b.Standard, System: b.System}
		if b.FireCriteria != nil {
			spec.FireCriteria = &b.FireCriteria.Expr
		}
		if b.ClearCriteria != nil {
			spec.ClearCriteria = &b.ClearCriteria.Expr
		}
		if b.ClearNegates {
			if b.ClearCriteria != nil {
				return nil, huma.Error422UnprocessableEntity("give clear_criteria or clear_negates, not both")
			}
			none := ""
			spec.ClearCriteria = &none
		}
		set, err := gw.PreviewSystemEventRule(ctx, spec, a.scopeFor(ctx, "system", "read"), a.scopeFor(ctx, "component", "read"),
			a.scopeFor(ctx, "variable", "read"))
		if err != nil {
			return nil, mapSystemEventRuleErr(err)
		}
		out := &previewSystemEventRuleOutput{}
		out.Body.Rule, out.Body.OwnersJudged, out.Body.OwnersTotal, out.Body.OwnerCap, out.Body.Truncated = set.Rule, set.OwnersJudged, set.OwnersTotal, set.OwnerCap, set.Truncated
		out.Body.Owners = make([]previewSystemEventOwnerBody, 0, len(set.Owners))
		for _, pv := range set.Owners {
			ob := previewSystemEventOwnerBody{Owner: pv.System, OwnerID: pv.SystemID, Bound: pv.Bound, Error: pv.Error, Fills: []systemEventRuleFillBody{}}
			for _, fl := range pv.Fills {
				fb := systemEventRuleFillBody{Applies: fl.Applies, Missing: fl.Missing, Would: fl.Would, Error: fl.Error, Slots: []systemEventRuleSlotReadingBody{}}
				for _, sl := range fl.Slots {
					fb.Slots = append(fb.Slots, systemEventRuleSlotReadingBody{Slot: sl.Slot, Component: sl.Component, ComponentID: sl.ComponentID, System: sl.System, SystemID: sl.SystemID,
						ExpectedInput: sl.ExpectedInput, RouteInstance: sl.RouteInstance, Values: sl.Values, Instances: sl.Instances})
				}
				ob.Fills = append(ob.Fills, fb)
			}
			out.Body.Owners = append(out.Body.Owners, ob)
		}
		return out, nil
	})
}

// systemCriteriaProblem is a 422 for a system event rule's criteria that did
// not compile, located at the field, with the line and column.
func systemCriteriaProblem(ce *rules.CriteriaError) error {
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

func mapSystemEventRuleErr(err error) error {
	if refErr, ok := mapRefErr(err); ok {
		return refErr
	}
	switch {
	case errors.Is(err, storage.ErrSystemEventRuleNotFound):
		return huma.Error404NotFound("system event rule not found")
	case errors.Is(err, storage.ErrSystemNotFound):
		return huma.Error404NotFound("system not found")
	case errors.Is(err, storage.ErrSystemEventRuleExists):
		return huma.Error409Conflict("a system event rule with that name already exists")
	case errors.Is(err, storage.ErrSystemEventRuleOfficial):
		return huma.Error409Conflict("an official system event rule is read-only; override it on a binding")
	case errors.Is(err, storage.ErrSystemEventRuleForbidden):
		return huma.Error403Forbidden("writing a system event rule reaches every system it is bound to, so it takes an all-scope grant")
	case errors.Is(err, storage.ErrCriteriaVariableForbidden):
		return huma.Error403Forbidden("criteria that read a variable take variable:read over every component or system they evaluate on: all-scope for a rule or a product, transport or standard binding")
	case errors.Is(err, storage.ErrSystemEventRuleCriteriaForbidden):
		return huma.Error403Forbidden("a rule's criteria evaluate over the members of every system it is bound to, now and later, so writing them takes component:read and system:read on all-scope grants")
	case errors.Is(err, storage.ErrSystemNotConforming):
		return huma.Error422UnprocessableEntity("the system is built to no standard, so it has no slots for a system event rule to read")
	case errors.Is(err, storage.ErrEntityNameIsUUID):
		return huma.Error422UnprocessableEntity("rule name may not be a uuid")
	case errors.Is(err, storage.ErrInvalidEntityName):
		return huma.Error422UnprocessableEntity("rule name must be lowercase letters, digits, and hyphens, starting with a letter or digit")
	case errors.Is(err, storage.ErrSystemEventRuleInvalid):
		var ce *rules.CriteriaError
		if errors.As(err, &ce) {
			return systemCriteriaProblem(ce)
		}
		return huma.Error422UnprocessableEntity(err.Error())
	}
	return huma.Error500InternalServerError("system event rule operation failed")
}
