package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/wholenumber"
)

// variableBody is the wire shape of a stored variable. Value is the polymorphic
// JSON value (a string, number, bool, or object), typed by ValueType; it is shown
// in the clear (a variable is plaintext, unlike a secret).
type variableBody struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	Label     string  `json:"label,omitempty" doc:"The friendly string an operator reads; absent when unset, and a surface with none renders the name verbatim"`
	ValueType string  `json:"value_type"`
	OwnerKind string  `json:"owner_kind"`
	OwnerID   *string `json:"owner_id,omitempty" doc:"The owning entity's id, the canonical handle; absent for a global owner"`
	OwnerName string  `json:"owner_name,omitempty"`
	Value     any     `json:"value" doc:"The value, shape given by value_type"`
}

func toVariableBody(v *storage.Variable) variableBody {
	return variableBody{
		ID: v.ID, Name: v.Name, Label: v.Label, ValueType: v.ValueType,
		OwnerKind: v.OwnerKind, OwnerID: v.OwnerID, OwnerName: v.OwnerName,
		Value: decodeVariableValue(v.Value),
	}
}

// decodeVariableValue turns the stored jsonb bytes into the polymorphic value the
// wire body carries. A malformed value decodes to null rather than failing the
// whole response (the stored value is always valid by the write gate).
func decodeVariableValue(raw json.RawMessage) any {
	v, _ := wholenumber.Decode(raw)
	return v
}

type listVariablesOutput struct {
	Body struct {
		Variables []variableBody `json:"variables"`
	}
}

type variableOutput struct {
	Body variableBody
}

type createVariableInput struct {
	Body struct {
		Name      string  `json:"name" minLength:"1" maxLength:"100" pattern:"^[a-z0-9][a-z0-9-]*$" doc:"The cascade name (lowercase letters, digits, and hyphens); unique per owner"`
		Label     string  `json:"label,omitempty" maxLength:"200" doc:"What an operator reads in lists and pickers (Poll Interval); omit to fall back to the name"`
		ValueType string  `json:"value_type" enum:"string,int,float,bool,json" doc:"The declared value type"`
		OwnerKind string  `json:"owner_kind" enum:"platform,location,system,component" doc:"Which tier owns this variable"`
		Owner     *string `json:"owner,omitempty" doc:"The owning entity's name; omit for a platform variable"`
		Value     any     `json:"value" doc:"The value, validated against value_type"`
	}
}

// variableIDInput is the variable reference every per-variable route takes,
// addressed the way a secret is (#1133, ADR-1133).
type variableIDInput struct {
	Variable string `path:"variable" doc:"The variable: its name, or <owner>/<name> where more than one you can see shares it (the owner by name, dotted address or uuid, or $platform), or its uuid. The slash is percent-encoded in a URL, as the CLI does" example:"poll-interval"`
}

// updateVariableInput is the PATCH body: two independent instructions, either of
// which may be omitted. An omitted `value` leaves the stored one alone, which is
// what makes a label-only edit possible; an omitted `label` likewise, and an
// empty one clears it. A `json`-typed variable cannot be set to JSON null
// through this route, since an explicit null is indistinguishable from an
// omitted field on the wire.
type updateVariableInput struct {
	Variable string `path:"variable" doc:"The variable: its name, or <owner>/<name> where more than one you can see shares it (the owner by name, dotted address or uuid, or $platform), or its uuid. The slash is percent-encoded in a URL, as the CLI does" example:"poll-interval"`
	Body     struct {
		Value any     `json:"value,omitempty" doc:"The new value, validated against the fixed value_type; omit to leave it"`
		Label *string `json:"label,omitempty" maxLength:"200" doc:"A new label; an empty string clears it, and the surface falls back to the name. Omit to leave it alone"`
	}
}

// registerVariableRoutes wires the variable surface: the scoped list and
// scoped create/update/delete. Read rides the viewer floor; create
// and update are gated by variable:create / variable:update (granted to
// operators), delete by variable:delete (admin, owner). A write at the platform
// tier needs platform:<action> on top: an all-scoped operator reaches every
// entity's variable without reaching the install-wide one.
// resolvedVariableBody is one entry in a component's effective-variables cascade:
// the variable, where in the chain its owner sits, and whether it is the winner or
// a shadowed candidate. It mirrors resolvedTagBody, because it is the same cascade.
type resolvedVariableBody struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	Label     string  `json:"label,omitempty" doc:"The friendly string an operator reads; absent when unset"`
	ValueType string  `json:"value_type"`
	OwnerKind string  `json:"owner_kind"`
	OwnerID   *string `json:"owner_id,omitempty" doc:"The owning entity's id, the canonical handle; absent for a platform owner, and for an owner the caller may not read (its tier's read scope): the value still cascades"`
	OwnerName string  `json:"owner_name,omitempty" doc:"The owning entity's name; absent where owner_id is"`
	Band      int     `json:"band" doc:"Cascade tier: 0 platform, 1 location, 2 system, 3 component"`
	Depth     int     `json:"depth" doc:"Distance up the tier's tree from the component (0 nearest)"`
	Winner    bool    `json:"winner" doc:"True for the resolved value; false for a shadowed candidate"`
	Value     any     `json:"value" doc:"The value, shape given by value_type"`
}

type effectiveVariablesInput struct {
	Name string `path:"name" doc:"The component's name, or a dotted address (e.g. boi.17c.415a.$comp.display-1)"`
}

type effectiveVariablesOutput struct {
	Body struct {
		Variables []resolvedVariableBody `json:"variables"`
	}
}

func registerVariableRoutes(api huma.API, a *authenticator, gw storage.Gateway) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "effective-variables",
		Method:      http.MethodGet,
		Path:        "/components/{name}/effective-variables",
		Summary:     "Effective variables for a component",
		Description: "Resolves the variables that cascade onto a component (platform -> location -> system -> component): names union and the most specific binding shadows the rest, with the winner and the shadowed candidates. The system band comes from the component's PRIMARY membership; resolving against a named system is not offered here yet, unlike effective-tags. Gated by variable:read; the component must be in the caller's component read scope.",
	}, "variable", "read"), func(ctx context.Context, in *effectiveVariablesInput) (*effectiveVariablesOutput, error) {
		comp, err := gw.GetComponent(ctx, in.Name, a.scopeFor(ctx, "component", "read"))
		if err != nil {
			return nil, mapComponentErr(err)
		}
		resolved, err := gw.ResolveVariables(ctx, comp.ID, a.scopeFor(ctx, "variable", "read"))
		if err != nil {
			return nil, mapVariableErr(err)
		}
		kinds, ids := make([]string, len(resolved)), make([]*string, len(resolved))
		for i := range resolved {
			kinds[i], ids[i] = resolved[i].OwnerKind, resolved[i].OwnerID
		}
		rel, err := a.relatedReadsFor(ctx, gw, ownerRefs(kinds, ids))
		if err != nil {
			return nil, mapVariableErr(err)
		}
		out := &effectiveVariablesOutput{}
		out.Body.Variables = make([]resolvedVariableBody, 0, len(resolved))
		for i := range resolved {
			r := &resolved[i]
			b := resolvedVariableBody{
				ID: r.ID, Name: r.Name, Label: r.Label, ValueType: r.ValueType,
				OwnerKind: r.OwnerKind, OwnerID: r.OwnerID, OwnerName: r.OwnerName,
				Band: r.Band, Depth: r.Depth, Winner: r.Winner,
				Value: decodeVariableValue(r.Value),
			}
			rel.keepOwner(b.OwnerKind, &b.OwnerID, &b.OwnerName)
			out.Body.Variables = append(out.Body.Variables, b)
		}
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-variables",
		Method:      http.MethodGet,
		Path:        "/variables",
		Summary:     "List variables",
		Description: "Lists the variables whose owner is in the caller's variable read scope, the way the secrets list does: a location, system or component grant reaches the variables set on that tier at and below it, and a platform variable shows only to a read over everything. A row never names an owner the caller may not read (its tier's read scope). Gated by variable:read.",
	}, "variable", "read"), func(ctx context.Context, _ *struct{}) (*listVariablesOutput, error) {
		vars, err := gw.ListVariables(ctx, a.scopeFor(ctx, "variable", "read"))
		if err != nil {
			return nil, mapVariableErr(err)
		}
		kinds, ids := make([]string, len(vars)), make([]*string, len(vars))
		for i := range vars {
			kinds[i], ids[i] = vars[i].OwnerKind, vars[i].OwnerID
		}
		rel, err := a.relatedReadsFor(ctx, gw, ownerRefs(kinds, ids))
		if err != nil {
			return nil, err
		}
		out := &listVariablesOutput{}
		out.Body.Variables = make([]variableBody, 0, len(vars))
		for i := range vars {
			b := toVariableBody(&vars[i])
			rel.keepOwner(b.OwnerKind, &b.OwnerID, &b.OwnerName)
			out.Body.Variables = append(out.Body.Variables, b)
		}
		return out, nil
	})

	huma.Register(api, a.platformGated(a.gated(huma.Operation{
		OperationID:   "create-variable",
		Method:        http.MethodPost,
		Path:          "/variables",
		DefaultStatus: http.StatusCreated,
		Summary:       "Create a variable",
		Description:   "Sets a variable at an owner scope. The value is validated against value_type; the optional label is what an operator reads instead of the name. An owner the caller cannot read (its read on the owner's tier) answers the 422 an owner that does not exist gets, and one it can read but may not create a variable on is a 403. Gated by variable:create, plus platform:create when owner_kind is platform (the install-wide tier).",
	}, "variable", "create"), "create"), func(ctx context.Context, in *createVariableInput) (*variableOutput, error) {
		// The body says which tier the write lands at, so the tier gate runs here.
		if in.Body.OwnerKind == platformTier {
			if err := a.requirePlatform(ctx, "create"); err != nil {
				return nil, err
			}
		}
		raw, err := json.Marshal(in.Body.Value)
		if err != nil {
			return nil, huma.Error422UnprocessableEntity("value is not encodable")
		}
		v, err := gw.CreateVariable(ctx, actorID(ctx), storage.VariableSpec{
			Name:      in.Body.Name,
			Label:     in.Body.Label,
			ValueType: in.Body.ValueType,
			OwnerKind: in.Body.OwnerKind,
			OwnerName: in.Body.Owner,
			Value:     raw,
			OwnerRead: a.ownerReadFor(ctx, in.Body.OwnerKind),
		}, a.scopeFor(ctx, "variable", "create"))
		if e := a.variableInUse(ctx, gw, err); e != nil {
			return nil, e
		}
		if err != nil {
			if e := platformRowForbidden(err, "variable", "create"); e != nil {
				return nil, e
			}
			return nil, mapVariableErr(err)
		}
		return &variableOutput{Body: toVariableBody(v)}, nil
	})

	huma.Register(api, a.platformGated(a.gated(huma.Operation{
		OperationID: "update-variable",
		Method:      http.MethodPatch,
		Path:        "/variables/{variable}",
		Summary:     "Update a variable",
		Description: "Replaces a variable's value (validated against its fixed value_type) and patches its label; either may be omitted, and an empty label clears it. Name, type, and owner are fixed at creation. Gated by variable:update, plus platform:update when the variable sits at the platform tier.",
	}, "variable", "update"), "update"), func(ctx context.Context, in *updateVariableInput) (*variableOutput, error) {
		var raw json.RawMessage
		if in.Body.Value != nil {
			encoded, err := json.Marshal(in.Body.Value)
			if err != nil {
				return nil, huma.Error422UnprocessableEntity("value is not encodable")
			}
			raw = encoded
		}
		// Only the stored row knows its tier, so the resolved permission rides with
		// the call and the Gateway applies it beside the scope split.
		v, err := gw.UpdateVariable(ctx, actorID(ctx), in.Variable, storage.VariablePatch{Value: raw, Label: in.Body.Label},
			a.scopeFor(ctx, "variable", "read"), a.scopeFor(ctx, "variable", "update"),
			a.canPlatform(ctx, "update"))
		if e := a.variableInUse(ctx, gw, err); e != nil {
			return nil, e
		}
		if err != nil {
			if e := platformRowForbidden(err, "variable", "update"); e != nil {
				return nil, e
			}
			return nil, mapVariableErr(err)
		}
		return &variableOutput{Body: toVariableBody(v)}, nil
	})

	huma.Register(api, a.platformGated(a.gated(removes(removalHard, huma.Operation{
		OperationID:   "delete-variable",
		Method:        http.MethodDelete,
		Path:          "/variables/{variable}",
		DefaultStatus: http.StatusNoContent,
		Summary:       "Delete a variable",
		Description:   "Removes a variable, by name or uuid. Gated by variable:delete, plus platform:delete when the variable sits at the platform tier; read and delete scopes on the owner drive the 404 versus 403 split.",
	}), "variable", "delete"), "delete"), func(ctx context.Context, in *variableIDInput) (*struct{}, error) {
		if err := gw.DeleteVariable(ctx, actorID(ctx), in.Variable,
			a.scopeFor(ctx, "variable", "read"), a.scopeFor(ctx, "variable", "delete"),
			a.canPlatform(ctx, "delete")); err != nil {
			if e := a.variableInUse(ctx, gw, err); e != nil {
				return nil, e
			}
			if e := platformRowForbidden(err, "variable", "delete"); e != nil {
				return nil, e
			}
			return nil, mapVariableErr(err)
		}
		return nil, nil
	})
}

// mapVariableErr translates the gateway's variable sentinels into HTTP status.
func mapVariableErr(err error) error {
	if refErr, ok := mapRefErr(err); ok {
		return refErr
	}
	switch {
	case errors.Is(err, storage.ErrVariableNotFound):
		return huma.Error404NotFound("variable not found")
	case errors.Is(err, storage.ErrComponentNotFound):
		return huma.Error404NotFound("component not found")
	case errors.Is(err, storage.ErrVariableForbidden):
		return huma.Error403Forbidden("forbidden")
	case errors.Is(err, storage.ErrVariableExists):
		return huma.Error409Conflict("a variable with this name already exists at this scope")
	case errors.Is(err, storage.ErrVariableInUse):
		return huma.Error409Conflict("rules read this variable; change them first")
	case errors.Is(err, storage.ErrUnknownValueType):
		return huma.Error422UnprocessableEntity("unknown value_type")
	case errors.Is(err, storage.ErrVariableOwnerNotFound):
		return huma.Error422UnprocessableEntity("variable owner not found")
	case errors.Is(err, storage.ErrEntityNameIsUUID):
		return huma.Error422UnprocessableEntity("variable name may not be a uuid")
	case errors.Is(err, storage.ErrInvalidEntityName):
		return huma.Error422UnprocessableEntity("variable name must be lowercase letters, digits, and hyphens, starting with a letter or digit")
	case errors.Is(err, storage.ErrVariableValueInvalid):
		return huma.Error422UnprocessableEntity(err.Error())
	case errors.Is(err, storage.ErrVariableRefused):
		return huma.Error422UnprocessableEntity(err.Error())
	default:
		return huma.Error500InternalServerError("variable operation failed")
	}
}

// variableInUse is the 409 for a variable write (or an owner's delete taking
// its variables) refused because rules read the name (#3255), naming only
// the rules the caller may read (refusal-names-unreadable-row): a rule needs
// rule:read, and a read only a binding's override makes needs the caller's
// read of that binding's component or system too. A failed scope check fails
// closed. nil when err is no such refusal.
func (a *authenticator) variableInUse(ctx context.Context, gw storage.Gateway, err error) error {
	var in *storage.VariableInUseError
	if !errors.As(err, &in) {
		return nil
	}
	var named []string
	if a.allows(ctx, "rule", "read") {
		ids := map[string][]string{}
		for _, r := range in.Readers {
			if r.OwnerID != "" {
				ids[r.OwnerKind] = append(ids[r.OwnerKind], r.OwnerID)
			}
		}
		readable := map[string]bool{}
		for kind, list := range ids {
			ok, serr := gw.InScopeIDs(ctx, kind, list, a.scopeFor(ctx, kind, "read"))
			if serr != nil {
				return huma.Error500InternalServerError("variable operation failed")
			}
			for id, yes := range ok {
				readable[id] = readable[id] || yes
			}
		}
		for _, r := range in.Readers {
			if (r.OwnerID == "" || readable[r.OwnerID]) && !slices.Contains(named, r.Rule) {
				named = append(named, r.Rule)
			}
		}
	}
	if len(named) == 0 {
		return huma.Error409Conflict(fmt.Sprintf("rules read variable %q, so %s; change them first", in.Name, in.Why))
	}
	return huma.Error409Conflict(fmt.Sprintf("%s read variable %q, so %s; change them first", strings.Join(named, ", "), in.Name, in.Why))
}
