package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The table instance surface (#2887, ADR-2877 point 4): an operator ends an
// instance of a component early. An instance is a row of a table one of the
// component's endpoints reads (a port, an outlet), named the same whichever
// observer reads it, so the end addresses the component and the instance.
// Gated as the component's update and scope-injected on it, as a property
// write is, so an out-of-scope component is a non-disclosing 404 and one
// readable but not updatable a 403. The reads are the metric read's
// per-instance entries (effective_metrics.go).

type endInstanceInput struct {
	Name     string `path:"name" doc:"The component's name, or a dotted address (e.g. boi.17c.415a.$comp.display-1)" example:"core-switch"`
	Instance string `path:"instance" doc:"The instance to end, as a row of a table the component's endpoints read names it (a port, an outlet); percent-encode a slash" example:"ge-0/0/2"`
}

type endedInstanceBody struct {
	Component      string    `json:"component" doc:"The component's name, as the request addressed it"`
	Instance       string    `json:"instance" doc:"The instance ended"`
	Presence       string    `json:"presence" doc:"The instance's presence now: ended" enum:"ended"`
	EndedAt        time.Time `json:"ended_at" doc:"When the instance ended: now, or, for one already ended, when it did"`
	EndReason      string    `json:"end_reason" doc:"Why it ended: operator for this end; for one already ended, its reason (expired, operator, table_gone)" enum:"expired,operator,table_gone"`
	LastObservedAt time.Time `json:"last_observed_at" doc:"When a complete read of its table last saw it"`
}

type endedInstanceOutput struct {
	Body endedInstanceBody
}

func registerTableInstanceRoutes(api huma.API, a *authenticator, gw storage.Gateway) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "end-component-instance",
		Method:      http.MethodPost,
		Path:        "/components/{name}/instances/{instance}:end",
		Summary:     "End an instance of a component early",
		Description: "Ends an instance a table of the component's endpoints reads (a port, an outlet) now, rather than at its table's expiry: a missing row an operator knows is gone for good, or one to retire. Every row of the instance, whichever endpoint's table reads it, ends with the reason operator, and the end is audited on the component. A later complete read that sees the row makes it live again, its series the one it had. Ending an instance already ended changes nothing and returns it as it is; an instance no table of the component holds is a 404. Gated by component:update; read and update scopes drive the 404 versus 403 split.",
	}, "component", "update"), func(ctx context.Context, in *endInstanceInput) (*endedInstanceOutput, error) {
		e, err := gw.EndInstance(ctx, actorID(ctx), in.Name, in.Instance,
			a.scopeFor(ctx, "component", "read"), a.scopeFor(ctx, "component", "update"))
		if err != nil {
			if errors.Is(err, storage.ErrTableInstanceNotFound) {
				return nil, huma.Error404NotFound("no table of the component holds that instance")
			}
			return nil, mapComponentErr(err)
		}
		return &endedInstanceOutput{Body: endedInstanceBody{Component: in.Name, Instance: e.Instance, Presence: storage.PresenceEnded,
			EndedAt: e.EndedAt, EndReason: e.EndReason, LastObservedAt: e.LastObservedAt}}, nil
	})
}
