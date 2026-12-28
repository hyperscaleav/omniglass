package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/updatemask"
)

// The dashboard catalog (#1829, ADR-1829). A dashboard is one document
// (dashboard_document.go) shared by the whole install: anybody with
// dashboard:read may open it, and changing it takes an all-scope grant. It
// stores each widget's query and never runs one, so no route here returns a
// reading. A widget's data comes from /views:run, as the person looking.

type dashboardSummaryBody struct {
	ID            string    `json:"id" doc:"The dashboard's uuid, the stable form of its name"`
	Namespace     string    `json:"namespace" doc:"builtin for a dashboard Omniglass ships, local for one made here (ADR-0318). Its address is /dashboards/{namespace}/{name}"`
	Name          string    `json:"name"`
	Label         string    `json:"label,omitempty"`
	Description   string    `json:"description,omitempty"`
	SchemaVersion int       `json:"schema_version" doc:"The version of the document format it is written in"`
	Revision      int       `json:"revision" doc:"Goes up by one with every change to the dashboard"`
	Official      bool      `json:"official" doc:"Shipped with Omniglass and read-only"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

type dashboardBody struct {
	ID            string                `json:"id" doc:"The dashboard's uuid, the stable form of its name"`
	Namespace     string                `json:"namespace" doc:"builtin for a dashboard Omniglass ships, local for one made here (ADR-0318). Its address is /dashboards/{namespace}/{name}"`
	Name          string                `json:"name"`
	Label         string                `json:"label,omitempty"`
	Description   string                `json:"description,omitempty"`
	SchemaVersion int                   `json:"schema_version" doc:"The version of the document format it is written in"`
	TemplateRef   *dashboardTemplateRef `json:"template_ref,omitempty" doc:"The template it was copied from, for the record"`
	Variables     []dashboardVariable   `json:"variables" doc:"What a person picks to point the dashboard at something"`
	Widgets       []dashboardWidget     `json:"widgets" doc:"What the dashboard shows, each with the query it reads by and never its data"`
	Revision      int                   `json:"revision" doc:"Goes up by one with every change to the dashboard. Send back the one you read when you replace its widgets or variables"`
	Official      bool                  `json:"official" doc:"Shipped with Omniglass and read-only"`
	CreatedAt     time.Time             `json:"created_at"`
	UpdatedAt     time.Time             `json:"updated_at"`
}

// dashboardParts reads a stored dashboard's variables and widgets, each an
// empty list rather than null when it has none.
func dashboardParts(d *storage.Dashboard) ([]dashboardVariable, []dashboardWidget, error) {
	variables, widgets := []dashboardVariable{}, []dashboardWidget{}
	if err := json.Unmarshal(d.Variables, &variables); err != nil {
		return nil, nil, fmt.Errorf("read the variables of dashboard %s: %w", d.ID, err)
	}
	if err := json.Unmarshal(d.Widgets, &widgets); err != nil {
		return nil, nil, fmt.Errorf("read the widgets of dashboard %s: %w", d.ID, err)
	}
	return variables, widgets, nil
}

func toDashboardBody(d *storage.Dashboard) (*dashboardOutput, error) {
	variables, widgets, err := dashboardParts(d)
	if err != nil {
		return nil, err
	}
	out := dashboardBody{ID: d.ID, Namespace: catalogNamespaceOf(d.Official), Name: d.Name, Label: d.Label, Description: d.Description,
		SchemaVersion: d.SchemaVersion, Variables: variables, Widgets: widgets, Revision: d.Revision, Official: d.Official, CreatedAt: d.CreatedAt, UpdatedAt: d.UpdatedAt}
	if len(d.TemplateRef) > 0 {
		if err := json.Unmarshal(d.TemplateRef, &out.TemplateRef); err != nil {
			return nil, fmt.Errorf("read the template of dashboard %s: %w", d.ID, err)
		}
	}
	return &dashboardOutput{Body: out}, nil
}

// dashboardSizeLimit bounds a dashboard's variables and widgets together,
// however they came to be there. It is what one request body may hold.
const dashboardSizeLimit = yamlBodyLimit

// storedParts is a dashboard's variables and widgets as they are stored. Every
// write goes through it, so one limit holds for all of them.
func storedParts(variables []dashboardVariable, widgets []dashboardWidget) (v, w json.RawMessage, err error) {
	if v, err = marshalList(variables); err != nil {
		return nil, nil, err
	}
	if w, err = marshalList(widgets); err != nil {
		return nil, nil, err
	}
	grows, err := exponentLength(w)
	if err != nil {
		return nil, nil, err
	}
	if len(v)+len(w)+grows > dashboardSizeLimit {
		return nil, nil, huma.Error422UnprocessableEntity("the dashboard's variables and widgets together would be larger than 1 MiB")
	}
	return v, w, nil
}

// marshalList is a list as it is stored, never null.
func marshalList[T any](list []T) (json.RawMessage, error) {
	if len(list) == 0 {
		return json.RawMessage("[]"), nil
	}
	return marshalPlain(list)
}

type dashboardOutput struct{ Body dashboardBody }

type listDashboardsOutput struct {
	Body struct {
		Dashboards []dashboardSummaryBody `json:"dashboards"`
	}
}

type dashboardRefInput struct {
	Name string `path:"name" example:"system-health" doc:"The dashboard's name or uuid"`
}

type createDashboardInput struct{ Body DashboardDocument }

type updateDashboardInput struct {
	Name string `path:"name" example:"system-health" doc:"The dashboard's name or uuid"`
	Body struct {
		UpdateMask    []string            `json:"update_mask,omitempty" doc:"Which fields this write changes (AIP-134). Omit it and the fields present in the body change and nothing else; name a field here and it is written even when the body leaves it empty, which is how a field is CLEARED; send [\"*\"] for full replacement. A field this resource does not patch is a 422 naming it"`
		SchemaVersion int                 `json:"schema_version,omitempty" enum:"1" doc:"The version of the document format variables and widgets are written in. Required to change either"`
		Revision      int                 `json:"revision,omitempty" minimum:"1" doc:"The dashboard's revision when you read it. Required to change variables or widgets, since a list replaces the whole one stored. If the dashboard has changed since, nothing is written and the answer is a 409"`
		Label         *string             `json:"label,omitempty" maxLength:"200" doc:"What people see in place of the name (empty clears it)"`
		Description   *string             `json:"description,omitempty" maxLength:"2000" doc:"What the dashboard is for (empty clears it)"`
		Variables     []dashboardVariable `json:"variables,omitempty" maxItems:"20" doc:"The whole list of variables, replacing the one stored; an empty list clears it"`
		Widgets       []dashboardWidget   `json:"widgets,omitempty" maxItems:"100" doc:"The whole list of widgets, replacing the one stored; an empty list clears it. To change one widget, patch it by its id"`
	}
}

// dashboardPatchFields are what a dashboard's PATCH writes.
var dashboardPatchFields = []string{"label", "description", "variables", "widgets"}

type updateDashboardWidgetInput struct {
	Name   string `path:"name" example:"system-health" doc:"The dashboard's name or uuid"`
	Widget string `path:"widget" maxLength:"100" example:"temperature" doc:"The widget's id in the dashboard"`
	Body   struct {
		UpdateMask []string         `json:"update_mask,omitempty" doc:"Which fields this write changes (AIP-134). Omit it and the fields present in the body change and nothing else; name a field here and it is written even when the body leaves it empty, which is how a field is CLEARED (binding or stack_order back to unset); send [\"*\"] for full replacement. A field this resource does not patch is a 422 naming it"`
		Type       *string          `json:"type,omitempty" minLength:"1" maxLength:"64" pattern:"^[a-z0-9][a-z0-9-]*$" doc:"The kind of widget that draws it"`
		Label      *string          `json:"label,omitempty" maxLength:"200" doc:"The heading over the widget (empty clears it)"`
		Grid       *dashboardGrid   `json:"grid,omitempty" doc:"Where it sits, all four numbers"`
		StackOrder *int             `json:"stack_order,omitempty" minimum:"0" maximum:"10000" doc:"Where it comes when the widgets stack in one column, lowest first. Name stack_order in update_mask with no value here to CLEAR it back to reading order"`
		Variable   *string          `json:"variable,omitempty" maxLength:"100" doc:"The dashboard variable whose picks the binding reads (empty clears it)"`
		Binding    *viewBindingBody `json:"binding,omitempty" doc:"The query the widget reads by, replacing the one stored. Name binding in update_mask with no value here to CLEAR it"`
		Options    dashboardOptions `json:"options,omitempty" doc:"Settings for this type of widget, replacing all of the ones stored; an empty object clears them"`
	}
}

// dashboardWidgetPatchFields are what a widget's PATCH writes. Its id is not
// one: the id is how everything else finds the widget.
var dashboardWidgetPatchFields = []string{"type", "label", "grid", "stack_order", "variable", "binding", "options"}

func registerDashboardRoutes(api huma.API, a *authenticator, gw storage.Gateway) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-dashboard",
		Method:      http.MethodGet,
		Path:        "/dashboards",
		Summary:     "List dashboards",
		Description: "Lists every dashboard, by name, without its variables and widgets: read one to get its whole document. Dashboards are shared by the whole install, so every reader gets the same list. Gated by dashboard:read.",
	}, "dashboard", "read"), func(ctx context.Context, _ *struct{}) (*listDashboardsOutput, error) {
		ds, err := gw.ListDashboards(ctx)
		if err != nil {
			return nil, mapDashboardErr(err)
		}
		out := &listDashboardsOutput{}
		out.Body.Dashboards = make([]dashboardSummaryBody, 0, len(ds))
		for _, d := range ds {
			out.Body.Dashboards = append(out.Body.Dashboards, dashboardSummaryBody{ID: d.ID, Namespace: catalogNamespaceOf(d.Official), Name: d.Name,
				Label: d.Label, Description: d.Description, SchemaVersion: d.SchemaVersion, Revision: d.Revision, Official: d.Official, CreatedAt: d.CreatedAt, UpdatedAt: d.UpdatedAt})
		}
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "get-dashboard",
		Method:      http.MethodGet,
		Path:        "/dashboards/{namespace}/{name}",
		Summary:     "Get a dashboard",
		Description: "Returns one dashboard, whole. It holds each widget's query and none of its data, so every reader gets the same document: run a widget's binding through POST /views:run to read what your own scope reaches. Gated by dashboard:read.",
	}, "dashboard", "read"), func(ctx context.Context, in *dashboardRefInput) (*dashboardOutput, error) {
		d, err := gw.GetDashboard(ctx, in.Name)
		if err != nil {
			return nil, mapDashboardErr(err)
		}
		return toDashboardBody(d)
	})

	registerYAML(api, a.gated(huma.Operation{
		OperationID:   "create-dashboard",
		Method:        http.MethodPost,
		Path:          "/dashboards",
		DefaultStatus: http.StatusCreated,
		Summary:       "Create a dashboard",
		Description: "Stores a new dashboard, sent whole as JSON or as YAML (Content-Type application/yaml); the answer is always JSON. " +
			"A document that is not valid is a 422 that names the field of each problem. The shape is checked first and what it says second, so fixing one round can bring out another. " +
			"A schema_version this server does not know is refused before anything else is read. " +
			"What a binding or a variable names is not looked up, so a dashboard may name a component that does not exist yet, or one you cannot see. " +
			"A taken name is a 409. Audited. Gated by dashboard:create on an all-scope grant, since everybody sees what you make.",
	}, "dashboard", "create"), checkDashboardVersion, func(ctx context.Context, in *createDashboardInput) (*dashboardOutput, error) {
		if problems := dashboardProblems(in.Body.Variables, in.Body.Widgets); len(problems) > 0 {
			return nil, huma.Error422UnprocessableEntity("validation failed", problems...)
		}
		spec := storage.DashboardSpec{Name: in.Body.Name, Label: in.Body.Label, Description: in.Body.Description, SchemaVersion: in.Body.SchemaVersion}
		var err error
		if spec.Variables, spec.Widgets, err = storedParts(in.Body.Variables, in.Body.Widgets); err != nil {
			return nil, err
		}
		if in.Body.TemplateRef != nil {
			if spec.TemplateRef, err = json.Marshal(in.Body.TemplateRef); err != nil {
				return nil, err
			}
		}
		d, err := gw.CreateDashboard(ctx, actorID(ctx), spec, a.scopeFor(ctx, "dashboard", "create"))
		if err != nil {
			return nil, mapDashboardErr(err)
		}
		return toDashboardBody(d)
	})

	registerYAML(api, a.gated(huma.Operation{
		OperationID: "update-dashboard",
		Method:      http.MethodPatch,
		Path:        "/dashboards/{namespace}/{name}",
		Summary:     "Update a dashboard",
		Description: "Changes a dashboard's label, description, variables or widgets, sent as JSON or as YAML. A field left out stays as it is; a list you send replaces the whole list. " +
			"To replace a list, send the revision you read and the schema_version it is written in: if somebody has changed the dashboard since, nothing is written and the answer is a 409. " +
			"The dashboard is checked as it would be after the change, and one that would not be valid is a 422 that names the field of each problem. " +
			"Its name and template_ref are fixed at creation. One Omniglass ships is read-only (409). Audited. Gated by dashboard:update on an all-scope grant.",
	}, "dashboard", "update"), checkDashboardVersion, func(ctx context.Context, in *updateDashboardInput) (*dashboardOutput, error) {
		b := in.Body
		write, err := resolveUpdateMask(b.UpdateMask, dashboardPatchFields, updatemask.Fields{
			"label": b.Label != nil, "description": b.Description != nil, "variables": b.Variables != nil, "widgets": b.Widgets != nil})
		if err != nil {
			return nil, err
		}
		if write.Has("variables") || write.Has("widgets") {
			if err := listNeeds(b.SchemaVersion, b.Revision); err != nil {
				return nil, err
			}
		}
		d, err := gw.UpdateDashboard(ctx, actorID(ctx), in.Name, a.scopeFor(ctx, "dashboard", "update"), func(d *storage.Dashboard) error {
			variables, widgets, err := editableParts(d)
			if err != nil {
				return err
			}
			if b.Revision != 0 && b.Revision != d.Revision {
				return huma.Error409Conflict(fmt.Sprintf("the dashboard has changed since you read it: it is at revision %d and you read %d. Read it again and make your change to that", d.Revision, b.Revision))
			}
			if write.Has("label") {
				d.Label = derefOr(b.Label)
			}
			if write.Has("description") {
				d.Description = derefOr(b.Description)
			}
			if write.Has("variables") {
				variables = b.Variables
			}
			if write.Has("widgets") {
				widgets = b.Widgets
			}
			if problems := dashboardProblems(variables, widgets); len(problems) > 0 {
				return huma.Error422UnprocessableEntity("validation failed", problems...)
			}
			return setDashboardParts(d, variables, widgets)
		})
		if err != nil {
			return nil, mapDashboardErr(err)
		}
		return toDashboardBody(d)
	})

	registerYAML(api, a.gated(huma.Operation{
		OperationID: "update-dashboard-widget",
		Method:      http.MethodPatch,
		Path:        "/dashboards/{namespace}/{name}/widgets/{widget}",
		Summary:     "Update one widget",
		Description: "Changes one widget of a dashboard by its id, sent as JSON or as YAML, and leaves every other widget alone. A field left out stays as it is, so moving a widget takes only its grid. " +
			"Two people changing two widgets at once both keep their change. The answer is the whole dashboard. " +
			"It needs no revision, since it replaces nothing it does not name. To add or remove a widget, send the dashboard's whole widget list. An id the dashboard does not have is a 404. " +
			"One Omniglass ships is read-only (409). Audited. Gated by dashboard:update on an all-scope grant.",
	}, "dashboard", "update"), nil, func(ctx context.Context, in *updateDashboardWidgetInput) (*dashboardOutput, error) {
		b := in.Body
		write, err := resolveUpdateMask(b.UpdateMask, dashboardWidgetPatchFields, updatemask.Fields{
			"type": b.Type != nil, "label": b.Label != nil, "grid": b.Grid != nil, "stack_order": b.StackOrder != nil,
			"variable": b.Variable != nil, "binding": b.Binding != nil, "options": b.Options != nil})
		if err != nil {
			return nil, err
		}
		// A widget always has a type and a grid position, so neither can be cleared.
		if write.Has("type") && b.Type == nil {
			return nil, dashboardRequired("type")
		}
		if write.Has("grid") && b.Grid == nil {
			return nil, dashboardRequired("grid")
		}
		d, err := gw.UpdateDashboard(ctx, actorID(ctx), in.Name, a.scopeFor(ctx, "dashboard", "update"), func(d *storage.Dashboard) error {
			variables, widgets, err := editableParts(d)
			if err != nil {
				return err
			}
			i := slices.IndexFunc(widgets, func(w dashboardWidget) bool { return w.ID == in.Widget })
			if i < 0 {
				return huma.Error404NotFound(fmt.Sprintf("the dashboard has no widget with the id %s", in.Widget))
			}
			w := &widgets[i]
			if write.Has("type") {
				w.Type = *b.Type
			}
			if write.Has("label") {
				w.Label = derefOr(b.Label)
			}
			if write.Has("grid") {
				w.Grid = *b.Grid
			}
			if write.Has("stack_order") {
				w.StackOrder = b.StackOrder
			}
			if write.Has("variable") {
				w.Variable = derefOr(b.Variable)
			}
			if write.Has("binding") {
				w.Binding = b.Binding
			}
			if write.Has("options") {
				w.Options = b.Options
			}
			if problems := dashboardProblems(variables, widgets); len(problems) > 0 {
				return huma.Error422UnprocessableEntity("validation failed", inWidget(problems, i)...)
			}
			return setDashboardParts(d, variables, widgets)
		})
		if err != nil {
			return nil, mapDashboardErr(err)
		}
		return toDashboardBody(d)
	})

	huma.Register(api, a.gated(removes(removalHard, huma.Operation{
		OperationID:   "delete-dashboard",
		Method:        http.MethodDelete,
		Path:          "/dashboards/{namespace}/{name}",
		DefaultStatus: http.StatusNoContent,
		Summary:       "Delete a dashboard",
		Description:   "Removes a dashboard. One Omniglass ships is read-only (409). Audited. Gated by dashboard:delete on an all-scope grant.",
	}), "dashboard", "delete"), func(ctx context.Context, in *dashboardRefInput) (*struct{}, error) {
		if err := gw.DeleteDashboard(ctx, actorID(ctx), in.Name, a.scopeFor(ctx, "dashboard", "delete")); err != nil {
			return nil, mapDashboardErr(err)
		}
		return nil, nil
	})
}

func dashboardRequired(field string) error {
	return huma.Error422UnprocessableEntity("validation failed",
		&huma.ErrorDetail{Location: "body." + field, Message: "a widget always has a " + field + ", so it cannot be cleared"})
}

// setDashboardParts writes a dashboard's variables and widgets back as they
// are stored, in the version this server writes.
func setDashboardParts(d *storage.Dashboard, variables []dashboardVariable, widgets []dashboardWidget) error {
	var err error
	if d.Variables, d.Widgets, err = storedParts(variables, widgets); err != nil {
		return err
	}
	d.SchemaVersion = dashboardSchemaVersion
	return nil
}

// editableParts is dashboardParts for a change. A row in a version this server
// does not know is refused: what it would write back is only what it could
// read.
func editableParts(d *storage.Dashboard) ([]dashboardVariable, []dashboardWidget, error) {
	if d.SchemaVersion != dashboardSchemaVersion {
		return nil, nil, huma.Error409Conflict(fmt.Sprintf("the dashboard is written in version %d of the format and this server reads version %d, so it cannot change it", d.SchemaVersion, dashboardSchemaVersion))
	}
	return dashboardParts(d)
}

// listNeeds asks for what a write that replaces a whole list has to say: the
// version the list is written in, and the revision it was made from.
func listNeeds(schemaVersion, revision int) error {
	var missing []error
	if schemaVersion == 0 {
		missing = append(missing, &huma.ErrorDetail{Location: "body.schema_version", Message: "say which version of the format the variables or widgets are written in"})
	}
	if revision == 0 {
		missing = append(missing, &huma.ErrorDetail{Location: "body.revision", Message: "send the revision you read: variables and widgets replace the whole list, which somebody else may have changed"})
	}
	if len(missing) > 0 {
		return huma.Error422UnprocessableEntity("validation failed", missing...)
	}
	return nil
}

// inWidget renames the fields of the widget at i to where the request put
// them: body.widgets[2].grid is body.grid to a caller who sent one widget.
func inWidget(problems []error, i int) []error {
	prefix := fmt.Sprintf("body.widgets[%d].", i)
	for _, p := range problems {
		var d *huma.ErrorDetail
		if errors.As(p, &d) {
			if rest, ok := strings.CutPrefix(d.Location, prefix); ok {
				d.Location = "body." + rest
			}
		}
	}
	return problems
}

func mapDashboardErr(err error) error {
	// An edit's own refusal, made under the row's lock.
	var status huma.StatusError
	if errors.As(err, &status) {
		return err
	}
	if refErr, ok := mapRefErr(err); ok {
		return refErr
	}
	switch {
	case errors.Is(err, storage.ErrDashboardNotFound):
		return huma.Error404NotFound("dashboard not found")
	case errors.Is(err, storage.ErrDashboardExists):
		return huma.Error409Conflict("a dashboard with this name already exists")
	case errors.Is(err, storage.ErrDashboardOfficial):
		return huma.Error409Conflict("a dashboard Omniglass ships is read-only")
	case errors.Is(err, storage.ErrDashboardForbidden):
		return huma.Error403Forbidden("changing a dashboard needs an all-scope grant: everybody sees it")
	case errors.Is(err, storage.ErrDashboardInvalid):
		return huma.Error422UnprocessableEntity(strings.TrimPrefix(err.Error(), "storage: "))
	}
	return mapTypeErr(err, "dashboard")
}
