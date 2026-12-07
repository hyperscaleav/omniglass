package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/template"
)

type createStandardFromTemplateInput struct {
	Body struct {
		Template string `json:"template" minLength:"1" doc:"The standard template to create from, by name" example:"meeting-room"`
		Name     string `json:"name,omitempty" doc:"The name the standard takes; omitted takes the template's"`
		Label    string `json:"label,omitempty" doc:"The standard's label; omitted takes the template's"`
		Parent   string `json:"parent,omitempty" doc:"For a variant, the standard it hangs off, by name or uuid; omitted takes your standard named for the template's parent"`
	}
}

// registerStandardFromTemplate wires POST /standards:createFromTemplate over cat: one standard of
// the caller's own, written whole from a standard template in one
// transaction (#827, ADR-0827). Beside the standard it writes the template's
// system event rules into the catalog (one a template already wrote is
// reused) and binds each to the new standard, so it writes what the rule and
// binding routes would too, and a template that carries rules takes what
// those writes take (#3333): rule:create on an all-scope grant and the
// standard binding's permissions, checked here and in the Gateway. The
// template's name is recorded in the audit detail and nowhere else.
func registerStandardFromTemplate(api huma.API, a *authenticator, gw storage.Gateway, cat *template.Catalog) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID:   "create-standard-from-template",
		Extensions:    mcpExposed(),
		Method:        http.MethodPost,
		Path:          "/standards:createFromTemplate",
		DefaultStatus: http.StatusCreated,
		Summary:       "Create a standard from a template",
		Description: "Writes one standard of your own (official false) from a standard template in the catalog: its slots, choices, property and metric contract lines and map, in one transaction, audited once as a create carrying the template it came from (from_template). " +
			"In the same transaction it writes the template's system event rules into the system event rule catalog (a rule an earlier template already wrote, the same in every field, is reused; one that differs gets its own name, <standard>-<rule>) and binds each to the new standard, each write audited: what POST /system-event-rules and its bindings route would write, so a template that carries rules also takes what they take, rule:create on an all-scope grant and the standard binding's rule:read, standard:update and all-scope system:update (else a 403 and nothing is written); a template with none takes standard:create alone. " +
			"Nothing points back at the template, so a later release can change the template without touching your standard, and your standard renames, edits and deletes like any you created. " +
			"The name is the template's unless you give one; a taken name is a 409, so creating from the same template again needs a second name. " +
			"A variant is created only once you hold the standard it hangs off (the parent you name, or yours named for the template's parent), else a 422 naming the template to create from first. " +
			"An unknown template is a 404. Gated by standard:create, and by the rule writes when the template carries rules.",
	}, "standard", "create"), func(ctx context.Context, in *createStandardFromTemplateInput) (*standardOutput, error) {
		t, err := cat.GetKind(in.Body.Template, template.KindStandard)
		if err != nil {
			return nil, huma.Error404NotFound(fmt.Sprintf("standard template %s is not in the catalog", in.Body.Template))
		}
		if t.Standard != nil && len(t.Standard.Rules) > 0 {
			if !a.scopeFor(ctx, "rule", "create").All {
				return nil, huma.Error403Forbidden(fmt.Sprintf("template %s carries system event rules, so creating from it takes rule:create on an all-scope grant", t.Name))
			}
			if err := a.systemBindingGate(ctx, "standard"); err != nil {
				return nil, err
			}
		}
		st, err := template.CreateStandardFromTemplate(ctx, gw, cat, actorID(ctx), t.Name, template.StandardOptions{
			Name: in.Body.Name, Label: in.Body.Label, Parent: in.Body.Parent,
			RuleCreate: a.scopeFor(ctx, "rule", "create"), SystemUpdate: a.scopeFor(ctx, "system", "update"),
		})
		if err != nil {
			return nil, mapStandardFromTemplateErr(err, t, in.Body.Parent)
		}
		return &standardOutput{Body: toStandardBody(st)}, nil
	})
}

func mapStandardFromTemplateErr(err error, t *template.Template, parent string) error {
	switch {
	case errors.Is(err, storage.ErrTemplateParentMissing):
		if parent != "" {
			return huma.Error422UnprocessableEntity(fmt.Sprintf("%s is a variant, and the standard %s it would hang off does not exist", t.Name, parent))
		}
		return huma.Error422UnprocessableEntity(fmt.Sprintf("%s is a variant of %s: create a standard from %s first, or name the standard it hangs off as parent", t.Name, t.Standard.Parent, t.Standard.Parent))
	case errors.Is(err, storage.ErrSystemEventRuleForbidden):
		return huma.Error403Forbidden(fmt.Sprintf("template %s carries system event rules, which take rule:create and system:update on an all-scope grant", t.Name))
	case errors.Is(err, storage.ErrTypeExists):
		return huma.Error409Conflict("a standard of that name already exists; create from the template under another name")
	case errors.Is(err, storage.ErrSlotRefNotFound), errors.Is(err, storage.ErrPropertyTypeNotFound), errors.Is(err, storage.ErrMetricTypeNotFound):
		return huma.Error422UnprocessableEntity(fmt.Sprintf("template %s names a component type, product, property or metric this fleet's catalogs do not hold", t.Name))
	}
	return mapStandardErr(err)
}
