package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// componentDependencyBody is one host link on the wire (#1648): the component
// runs on the upstream. Every other link between two components is a connection,
// a relationship (relationships.go). Containment (a component's parent) is a
// different fact and never appears here. These routes go when a host link is a
// relationship too (#3635).
type componentDependencyBody struct {
	Component      string    `json:"component" doc:"Name of the component that runs on the other, and goes down with it"`
	ComponentLabel string    `json:"component_label,omitempty" doc:"Its label; absent when it has none"`
	ComponentID    string    `json:"component_id,omitempty" doc:"Its uuid. Absent where the caller cannot open it, which is its name and label alone"`
	Upstream       string    `json:"upstream" doc:"Name of the component it runs on"`
	UpstreamLabel  string    `json:"upstream_label,omitempty" doc:"Its label; absent when it has none"`
	UpstreamID     string    `json:"upstream_id,omitempty" doc:"The upstream component's uuid. Absent where the caller cannot open it, which is its name and label alone"`
	Kind           string    `json:"kind" enum:"host" doc:"Always host: the component runs on the upstream (a line card in its chassis, a virtual codec on its server)"`
	CreatedAt      time.Time `json:"created_at" doc:"When the link was recorded"`
}

func toComponentDependencyBody(d storage.ComponentDependency) componentDependencyBody {
	return componentDependencyBody{
		Component: d.ComponentName, ComponentLabel: d.ComponentLabel, ComponentID: d.ComponentID,
		Upstream: d.UpstreamName, UpstreamLabel: d.UpstreamLabel, UpstreamID: d.UpstreamID,
		Kind: d.Kind, CreatedAt: d.CreatedAt,
	}
}

type componentDependenciesInput struct {
	Name string `path:"name" doc:"Name of the component, or a dotted address (e.g. boi.17c.415a.$comp.display-1)" example:"codec-1"`
}

type createComponentDependencyInput struct {
	Name string `path:"name" doc:"Name of the dependent component, or a dotted address (e.g. boi.17c.415a.$comp.display-1)" example:"codec-1"`
	Body struct {
		Upstream string `json:"upstream" minLength:"1" doc:"Name or uuid of the component this one runs on, or a dotted address" example:"chassis-1"`
		Kind     string `json:"kind" enum:"host" doc:"Always host. A power cord, a network link or a cable is a connection: POST /relationships with type connection" example:"host"`
	}
}

type deleteComponentDependencyInput struct {
	Name     string `path:"name" doc:"Name of the dependent component, or a dotted address (e.g. boi.17c.415a.$comp.display-1)" example:"codec-1"`
	Kind     string `path:"kind" enum:"host" doc:"The link's kind, always host" example:"host"`
	Upstream string `path:"upstream" doc:"Name or uuid of the upstream component, or a dotted address" example:"chassis-1"`
}

type listComponentDependenciesOutput struct {
	Body struct {
		Component  string                    `json:"component" doc:"The component, as addressed"`
		Upstreams  []componentDependencyBody `json:"upstreams" doc:"What this component runs on, by name"`
		Dependents []componentDependencyBody `json:"dependents" doc:"What runs on this component, by name"`
	}
}

type componentDependencyOutput struct {
	Body componentDependencyBody
}

// registerComponentDependencyRoutes wires a component's host links: the list
// both ways, the create and the delete by kind and upstream. A link is
// a fact about the dependent, so a write costs component:update on it and a
// read on the upstream.
func registerComponentDependencyRoutes(api huma.API, a *authenticator, gw storage.Gateway) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-component-dependencies",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/components/{name}/dependencies",
		Summary:     "List what a component runs on and what runs on it",
		Description: "This component's host links both ways: its upstreams (what it runs on) and its dependents (what runs on it). A command that restarts a component also holds the endpoints of everything that runs on it. How a component is powered, cabled and connected is in GET /components/{name}/relationships. Containment (a component's parent) is a different fact and never appears here. Every link is listed: an end outside the caller's component:read is its name and label alone, with no id. Gated by component:read; a component outside it is a non-disclosing 404.",
	}, "component", "read"), func(ctx context.Context, in *componentDependenciesInput) (*listComponentDependenciesOutput, error) {
		l, err := gw.ListComponentDependencies(ctx, in.Name, a.scopeFor(ctx, "component", "read"))
		if err != nil {
			return nil, mapComponentDependencyErr(err)
		}
		out := &listComponentDependenciesOutput{}
		out.Body.Component = in.Name
		out.Body.Upstreams = make([]componentDependencyBody, 0, len(l.Upstreams))
		for _, d := range l.Upstreams {
			out.Body.Upstreams = append(out.Body.Upstreams, toComponentDependencyBody(d))
		}
		out.Body.Dependents = make([]componentDependencyBody, 0, len(l.Dependents))
		for _, d := range l.Dependents {
			out.Body.Dependents = append(out.Body.Dependents, toComponentDependencyBody(d))
		}
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID:   "create-component-dependency",
		Extensions:    mcpExposed(),
		Method:        http.MethodPost,
		Path:          "/components/{name}/dependencies",
		DefaultStatus: http.StatusCreated,
		Summary:       "Record that a component runs on another",
		Description:   "Records that this component runs on the upstream, so a restart of the upstream holds this component's endpoints too. A component never runs on itself, two components are linked once (a 409 for the second), and a link whose upstream already runs on this component is a 422. A power cord, a network link or a cable is a connection, made with POST /relationships. The link is a fact about the dependent: gated by component:update on it (a dependent the caller reads but cannot write is a 403), with the upstream resolved in the caller's component:read (outside it, a non-disclosing 404).",
	}, "component", "update"), func(ctx context.Context, in *createComponentDependencyInput) (*componentDependencyOutput, error) {
		d, err := gw.CreateComponentDependency(ctx, actorID(ctx), in.Name, storage.ComponentDependencySpec{
			Upstream: in.Body.Upstream, Kind: in.Body.Kind,
		}, a.scopeFor(ctx, "component", "read"), a.scopeFor(ctx, "component", "update"))
		if err != nil {
			return nil, mapComponentDependencyErr(err)
		}
		return &componentDependencyOutput{Body: toComponentDependencyBody(*d)}, nil
	})

	huma.Register(api, a.gated(removes(removalHard, huma.Operation{
		OperationID:   "delete-component-dependency",
		Extensions:    mcpExposed(),
		Method:        http.MethodDelete,
		Path:          "/components/{name}/dependencies/{kind}/{upstream}",
		DefaultStatus: http.StatusNoContent,
		Summary:       "Remove the record that a component runs on another",
		Description:   "Removes this component's host link to the upstream. Gated by component:update on the dependent (read but not writable, a 403). An upstream outside the caller's component:read is a 404, as a link that does not exist is: the list names it, and nothing opens it.",
	}), "component", "update"), func(ctx context.Context, in *deleteComponentDependencyInput) (*struct{}, error) {
		if err := gw.DeleteComponentDependency(ctx, actorID(ctx), in.Name, in.Kind, in.Upstream,
			a.scopeFor(ctx, "component", "read"), a.scopeFor(ctx, "component", "update")); err != nil {
			return nil, mapComponentDependencyErr(err)
		}
		return nil, nil
	})
}

// mapComponentDependencyErr translates the dependency sentinels; a refusal of
// the edge's shape keeps its own reason so the 422 says what to change.
func mapComponentDependencyErr(err error) error {
	switch {
	case errors.Is(err, storage.ErrDependencyNotFound):
		return huma.Error404NotFound("this component does not run on this upstream")
	case errors.Is(err, storage.ErrDependencyUpstreamNotFound):
		return huma.Error404NotFound("upstream component not found")
	case errors.Is(err, storage.ErrDependencyInvalid):
		return huma.Error422UnprocessableEntity(strings.TrimPrefix(err.Error(), "storage: "))
	case errors.Is(err, storage.ErrDependencyCycle):
		return huma.Error422UnprocessableEntity("the upstream already runs on this component, so this link would close a cycle")
	case errors.Is(err, storage.ErrDependencyExists):
		return huma.Error409Conflict("this component already runs on the upstream")
	case errors.Is(err, storage.ErrComponentForbidden):
		return huma.Error403Forbidden("this component is outside the component:update scope your grants resolve to; a host link is a fact about the component that runs on the other, so it costs component:update on it. Ask for a component:update grant covering it.")
	}
	return mapComponentErr(err)
}
