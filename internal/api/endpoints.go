package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/hyperscaleav/omniglass/internal/mcp/tooldef"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/transport"
)

// The endpoint CRUD surface: operator authoring of placement-bound connections
// (ADR-0134: the entity renamed from the old noun). Both authz layers
// apply on every route: an endpoint:<action> permission (require middleware)
// AND scope injected by the gateway, cascading through the owning component
// (an out-of-scope component's endpoint is a non-disclosing 404, exactly like
// the component). Params is the address/target jsonb, passed through as raw
// JSON. The transports an endpoint can speak are a code registry
// (internal/transport), served read-only at /transports for the console
// picker.

type endpointBody struct {
	ID               string                `json:"id" doc:"The endpoint's uuid, the stable handle; <component>/<name> is the address an operator types"`
	Name             string                `json:"name" doc:"The derived name (its transport), unique within the owning component"`
	Label            string                `json:"label,omitempty" doc:"The friendly string an operator reads, and the only identity string an operator types here: the name is derived from the transport. Absent when unset, and a surface with none renders the name verbatim"`
	Transport        string                `json:"transport" doc:"The transport name (the wire this endpoint speaks over), from the built-in transports"`
	Component        *string               `json:"component,omitempty" doc:"The owning component name; absent for a server-hosted endpoint"`
	ComponentID      *string               `json:"component_id,omitempty" doc:"The owning component's id; the stable form of component"`
	Outpost          *string               `json:"outpost,omitempty" doc:"The outpost the endpoint is pinned to, by name. Absent for an endpoint with no pin of its own and for one pinned to the server; placement says who collects it"`
	OutpostID        *string               `json:"outpost_id,omitempty" doc:"The pinned outpost's id; the stable form of outpost"`
	Placement        *placementBody        `json:"placement,omitempty" doc:"Who collects the endpoint, and where that came from: its own pin, else the deepest binding up its component tree, else the deepest up its location tree, else the platform binding, else the server by default. Absent for a webhook, which the server receives and no outpost collects"`
	PinnedToServer   bool                  `json:"pinned_to_server" doc:"True when the endpoint is held by the server on purpose (set server on create or update). It stays the server's however placement later resolves; false for an endpoint that is merely unplaced"`
	CollectedBy      string                `json:"collected_by" enum:"outpost,server,none" doc:"Who collects the endpoint: an outpost (its pin, or the one placement resolves to), the server (an endpoint no outpost holds while server collection is on, one pinned to the server, or a webhook the server receives), or none (no outpost and server collection is off, with the reason in collection_note)"`
	CollectionNote   string                `json:"collection_note,omitempty" doc:"Why nothing collects the endpoint, when collected_by is none"`
	Params           json.RawMessage       `json:"params,omitempty" doc:"The address/target settings (jsonb): set target as host[:port] (host and port keys are refused); timeout, count (icmp), tls-mode (tls, https, wss)"`
	Driver           *string               `json:"driver,omitempty" doc:"The driver this endpoint was attached through (#813); absent for a bare probe endpoint"`
	DriverID         *string               `json:"driver_id,omitempty" doc:"The attached driver's id; the stable form of driver"`
	Inputs           json.RawMessage       `json:"inputs,omitempty" doc:"The effective inputs supplied at attach, defaults baked. A secret input is the secret's name, never its value; it is left out when the endpoint cannot use its secret, and secrets says why"`
	Secrets          []endpointSecretBody  `json:"secrets,omitempty" doc:"Each secret input of a driver-attached endpoint, with the secret it holds"`
	OutOfBand        bool                  `json:"out_of_band" doc:"A management path to the device (a BMC, a management port) that answers through a reboot of it: a reboot's hold leaves this endpoint's gate open. A power command on the outlet feeding the device still holds it"`
	Webhook          *endpointWebhookBody  `json:"webhook,omitempty" doc:"A webhook endpoint's own block (#1024): where a sender posts, the scheme that checks it, and what the scheme has refused; absent on every other transport, and on a list"`
	CapacityWarnings []capacityWarningBody `json:"capacity_warnings,omitempty" doc:"On a driver attach: the queues this attach takes to their scale threshold or past it (the queue's scale_at on GET /platform/capacity: its measured target, or with none 80 percent, 60 for the rule evaluation pipeline's queues), from the driver's poll tasks at their cadence, each with its utilization before and after. The attach has landed; this is the cost it adds. Absent when no queue passes the threshold or the unit-cost table does not price one. Refused instead (409) only under a configured plan limit (capacity.plan_limit)"`
}

// endpointSecretBody is one secret input of an endpoint, with the secret it
// holds: the secret's name now, and whether the endpoint can use it.
type endpointSecretBody struct {
	Input string `json:"input" doc:"The driver input the secret fills"`
	Name  string `json:"name,omitempty" doc:"The secret's name; absent once the secret is deleted"`
	State string `json:"state" enum:"ready,deleted,does_not_apply,pick_again" doc:"ready: the endpoint uses it. deleted: the secret was deleted. does_not_apply: the component, its parents, its location and the platform do not hold it, as after a move. pick_again: the endpoint holds a name and no secret. In every state but ready no secret is sent, and the input takes a new one"`
}

// endpointWebhookBody is a webhook endpoint's block: the URL path a sender
// posts to (its token masked; reveal it through the secret), the scheme its
// driver declares, whether it is signed (none reads unsigned), and the
// refusals its scheme has counted.
type endpointWebhookBody struct {
	Path     string              `json:"path" doc:"The path a sender posts to, under the server's /api/v1 base, its token masked: reveal the token through secret (gated by secret:reveal, audited)"`
	Scheme   string              `json:"scheme" doc:"The scheme the driver declares: hmac, token, basic, or none for a bare endpoint or a driver that checks nothing"`
	Signed   bool                `json:"signed" doc:"False when the scheme is none: the endpoint reads unsigned, anyone holding its URL can post, and there is no replay protection"`
	Secret   string              `json:"secret,omitempty" doc:"The secret holding the token, <component id>/webhook-token; absent once deleted (rotate to mint another)"`
	MintedAt *time.Time          `json:"minted_at,omitempty" doc:"When the token was minted or last rotated"`
	Refused  *webhookRefusedBody `json:"refused,omitempty" doc:"What the scheme has refused: the count, and the latest one's time, source and reason (never the credential); absent until one is"`
}

type webhookRefusedBody struct {
	Count  int64     `json:"count" doc:"Posts the scheme refused, each answered 401"`
	At     time.Time `json:"at" doc:"When the latest was refused, flushed once per tick"`
	Reason string    `json:"reason" doc:"Why the latest was refused: a missing or mismatched signature, a timestamp outside the window, a mismatched token or login"`
	Source string    `json:"source" doc:"The latest refused sender's address"`
}

// webhookBodyOf reads a webhook endpoint's block; nil for any other
// transport.
func webhookBodyOf(ctx context.Context, gw storage.Gateway, it *storage.Endpoint) (*endpointWebhookBody, error) {
	if !transport.IsPush(it.Transport) {
		return nil, nil
	}
	w, err := gw.GetEndpointWebhook(ctx, it.ID)
	if err != nil {
		return nil, err
	}
	return webhookBody(w), nil
}

func webhookBody(w *storage.EndpointWebhook) *endpointWebhookBody {
	b := &endpointWebhookBody{Path: "/webhooks/" + strings.Repeat("•", 8), Scheme: w.Scheme, Signed: w.Scheme != driver.WebhookNone,
		Secret: w.Secret, MintedAt: w.MintedAt}
	if w.RefusedCount > 0 && w.RefusedAt != nil {
		b.Refused = &webhookRefusedBody{Count: w.RefusedCount, At: *w.RefusedAt, Reason: w.RefusedReason, Source: w.RefusedSource}
	}
	return b
}

// endpointWithWebhook is an endpoint's single read: its body, and a webhook
// endpoint's block.
func (a *authenticator) endpointWithWebhook(ctx context.Context, gw storage.Gateway, it *storage.Endpoint) (*endpointOutput, error) {
	on, err := gw.ServerCollectionEnabled(ctx)
	if err != nil {
		return nil, huma.Error500InternalServerError("read the collection settings")
	}
	out := &endpointOutput{Body: toEndpointBody(it, on)}
	if err := a.scrubPlacements(ctx, gw, out.Body.Placement); err != nil {
		return nil, err
	}
	w, err := webhookBodyOf(ctx, gw, it)
	if err != nil {
		return nil, mapEndpointErr(err)
	}
	out.Body.Webhook = w
	return out, nil
}

// toEndpointBody is an endpoint's body. serverOn is the collection setting
// server_enabled, which decides who collects an endpoint with no outpost.
func toEndpointBody(it *storage.Endpoint, serverOn bool) endpointBody {
	b := endpointBody{
		ID: it.ID, Name: it.Name, Label: it.Label, Transport: it.Transport,
		Component: it.Component, ComponentID: it.ComponentID,
		Outpost: it.Outpost, OutpostID: it.OutpostID, OutOfBand: it.OutOfBand,
		PinnedToServer: it.PinnedToServer,
	}
	b.CollectedBy, b.CollectionNote = storage.CollectorOf(it, serverOn)
	if !transport.IsPush(it.Transport) {
		b.Placement = toPlacementBody(it.Placement)
	}
	if len(it.Params) > 0 {
		b.Params = json.RawMessage(it.Params)
	}
	b.Driver, b.DriverID = it.Driver, it.DriverID
	// Inputs render for an attachment (a driver-authored endpoint), keyed off the
	// fact the row actually carries rather than the byte length of its jsonb.
	if it.DriverID != nil && len(it.Inputs) > 0 {
		b.Inputs = json.RawMessage(it.ShownInputs())
	}
	for _, s := range it.Secrets {
		b.Secrets = append(b.Secrets, endpointSecretBody{Input: s.Input, Name: s.Name, State: s.State})
	}
	return b
}

type listEndpointsOutput struct {
	Body struct {
		Endpoints []endpointBody `json:"endpoints"`
	}
}

type endpointOutput struct {
	Body endpointBody
}

// endpointPathInput is the endpoint reference every per-endpoint route takes
// (#1133, ADR-1133): the component's address and the endpoint's name, unique on
// that component, or the endpoint's uuid. The collection stays top-level rather
// than nesting under /components/{name}, because a server-hosted endpoint has
// no component to nest under.
type endpointPathInput struct {
	Endpoint string `path:"endpoint" doc:"The endpoint, as <component>/<endpoint name> (the component by name, dotted address or uuid) or by its uuid. The slash is percent-encoded in a URL, as the CLI does" example:"boi.17c.415a.$comp.display-1/https"`
}

type createEndpointInput struct {
	Body struct {
		Transport string          `json:"transport,omitempty" doc:"A transport name from the built-in transports (GET /transports); the endpoint is named by it, unique within the component. Exactly one of transport (a bare probe endpoint) or driver (an attach) is set"`
		Label     string          `json:"label,omitempty" maxLength:"200" doc:"What an operator reads in lists (Control processor). Settable here because the name is derived from the transport, so it says how the device is reached and never what the connection is for"`
		Component *string         `json:"component,omitempty" doc:"Owning component, by name or id; omit for a server-hosted endpoint (needs an all-scoped grant)"`
		Outpost   *string         `json:"outpost,omitempty" doc:"Outpost placement, by name or id. Omit it to leave the endpoint to the outpost bound above it, or to the server when nothing is bound there. Without a fleet-wide outpost:read it must be one that already serves a location or component you can read"`
		Server    bool            `json:"pinned_to_server,omitempty" doc:"Pin the endpoint to the server: it is collected there on purpose, whatever is placed later. Not with outpost, and not on a webhook"`
		Params    json.RawMessage `json:"params,omitempty" doc:"Address/target settings (jsonb): set target as host[:port] (host and port keys are refused); timeout, count (icmp), tls-mode (tls, https, wss); an attach derives them from the inputs instead"`
		Driver    *string         `json:"driver,omitempty" doc:"Attach this driver (by name or id): the spec derives the transport and params, and the endpoint's tasks derive from the spec's functions"`
		Inputs    inputScalars    `json:"inputs,omitempty" doc:"The inputs the driver's spec declares (host, port, a secret by name or id); required ones must be supplied, defaults fill the rest. A secret must apply to the component: it is owned by the component, one of its parents, its location or the platform. A name takes the nearest one, and the endpoint keeps that exact secret"`
		OutOfBand bool            `json:"out_of_band,omitempty" doc:"Mark the endpoint a management path (a BMC, a management port) that answers through a reboot of its device, so a reboot's hold leaves its gate open"`
	}
}

type updateEndpointInput struct {
	Endpoint string `path:"endpoint" doc:"The endpoint, as <component>/<endpoint name> (the component by name, dotted address or uuid) or by its uuid. The slash is percent-encoded in a URL, as the CLI does" example:"boi.17c.415a.$comp.display-1/https"`
	Body     struct {
		Outpost   *string         `json:"outpost,omitempty" doc:"Pin the endpoint to an outpost, by name or id. An empty string clears the endpoint's own outpost pin, so it follows its location, component and platform bindings again. Not with pinned_to_server true. Without a fleet-wide outpost:read it must be one that already serves a location or component you can read"`
		Server    *bool           `json:"pinned_to_server,omitempty" doc:"true pins the endpoint to the server; false takes the server pin off, so the endpoint follows its bindings again. Not true together with outpost"`
		Label     *string         `json:"label,omitempty" maxLength:"200" doc:"A new label; an empty string clears it, and the surface falls back to the derived name. Omit to leave it alone"`
		Params    json.RawMessage `json:"params,omitempty" doc:"Replace the address/target settings (jsonb): set target as host[:port] (host and port keys are refused); timeout, count (icmp), tls-mode (tls, https, wss). On a driver-attached endpoint only the timeout is set here: its address derives from its host and port inputs"`
		Inputs    inputScalars    `json:"inputs,omitempty" doc:"A driver-attached endpoint's inputs, edited in place (#1061): the host, the port, an attached secret by name or id, any input the driver declares. Merged over the stored inputs and validated against the driver; a secret left out, or sent as the name the endpoint shows, stays the same secret, and an id moves it to another of that name; a value it refuses is a 400 naming the input. Changing where a credential is sent needs the caller to hold secret:bind on it, a 403 naming secret:bind without it"`
		Transport *string         `json:"transport,omitempty" doc:"The transport: a driver-attached endpoint takes only one its driver speaks"`
		OutOfBand *bool           `json:"out_of_band,omitempty" doc:"Mark the endpoint a management path that answers through a reboot of its device (true), or an ordinary one (false). Omit to leave it alone"`
	}
}

type retryEndpointInput struct {
	Endpoint string `path:"endpoint" doc:"The endpoint, as <component>/<endpoint name> (the component by name, dotted address or uuid) or by its uuid. The slash is percent-encoded in a URL, as the CLI does" example:"boi.17c.415a.$comp.display-1/https"`
	Body     *struct {
		HostKey     string `json:"host_key,omitempty" doc:"The SHA256 fingerprint of a changed key the operator now trusts, the key the endpoint's transport pins (the offered_key a key refusal names on the component's reachability read): an ssh endpoint's host key, which becomes its declared ssh-host-key, or a tls or https endpoint's certificate public key, which becomes its declared tls-certificate. The session redials onto it. While a key refusal holds, it must be that exact offered key: any other is a 409 that changes nothing (the refusal on record is the outpost's last word, so to trust a key the component presents since, retry without a key first). With no key refusal held it declares a pin ahead of time. Omit to retry with the pin unchanged"`
		Certificate string `json:"certificate,omitempty" doc:"A tls or https endpoint only: the same as host_key, named for the certificate (the offered_key a certificate refusal names). It becomes the endpoint's declared tls-certificate pin, held to the same rule (the exact offered key while a key refusal holds), and the session redials onto it. Omit to retry with the pin unchanged"`
	}
}

type listTransportsOutput struct {
	Body struct {
		Transports []transport.Transport `json:"transports"`
	}
}

// registerEndpointRoutes wires the endpoint CRUD surface, gated by
// endpoint:<action> and scope-injected through the owning component, plus the
// read-only transport registry the console picker consumes.
func registerEndpointRoutes(api huma.API, a *authenticator, gw storage.Gateway, adm *admission) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-transports",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/transports",
		Summary:     "List the transports the platform speaks",
		Description: "Lists the built-in transports: the wires an endpoint can speak over, a build-time fact of the binary (ADR-0073). Gated by endpoint:read, the surface that consumes it.",
	}, "endpoint", "read"), func(ctx context.Context, _ *struct{}) (*listTransportsOutput, error) {
		out := &listTransportsOutput{}
		out.Body.Transports = transport.All()
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-endpoints",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/endpoints",
		Summary:     "List endpoints in scope",
		Description: "Lists the endpoints whose owning component the caller may read (the component cascade). Gated by endpoint:read.",
	}, "endpoint", "read"), func(ctx context.Context, _ *struct{}) (*listEndpointsOutput, error) {
		eps, err := gw.ListEndpoints(ctx, a.scopeFor(ctx, "endpoint", "read"))
		if err != nil {
			return nil, mapEndpointErr(err)
		}
		on, err := gw.ServerCollectionEnabled(ctx)
		if err != nil {
			return nil, huma.Error500InternalServerError("read the collection settings")
		}
		out := &listEndpointsOutput{}
		out.Body.Endpoints = make([]endpointBody, 0, len(eps))
		placements := make([]*placementBody, 0, len(eps))
		for i := range eps {
			out.Body.Endpoints = append(out.Body.Endpoints, toEndpointBody(&eps[i], on))
			placements = append(placements, out.Body.Endpoints[i].Placement)
		}
		if err := a.scrubPlacements(ctx, gw, placements...); err != nil {
			return nil, err
		}
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "get-endpoint",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/endpoints/{endpoint}",
		Summary:     "Get an endpoint",
		Description: "Fetches an endpoint by its address (<component>/<endpoint name>) or uuid. An endpoint whose component is out of the caller's read scope is a non-disclosing 404, and a name no endpoint the caller can see answers to is a 404 naming what was looked up, and a name more than one answers to is a 409 listing each match. Gated by endpoint:read.",
	}, "endpoint", "read"), func(ctx context.Context, in *endpointPathInput) (*endpointOutput, error) {
		it, err := gw.GetEndpoint(ctx, in.Endpoint, a.scopeFor(ctx, "endpoint", "read"))
		if err != nil {
			return nil, mapEndpointErr(err)
		}
		return a.endpointWithWebhook(ctx, gw, it)
	})

	huma.Register(api, a.conditionalGated(a.gated(withPlanLimitRefusal(api, huma.Operation{
		OperationID:   "create-endpoint",
		Extensions:    mcpExposed(tooldef.Hints{OpenWorld: true}),
		Method:        http.MethodPost,
		Path:          "/endpoints",
		DefaultStatus: http.StatusCreated,
		Summary:       "Create an endpoint",
		Description:   "Creates an endpoint owned by a component (or a server-hosted one, which needs an all-scoped grant), named by its transport; the optional label is the only identity string an operator types, and is where what the connection is FOR goes. A secret input hands that credential to the endpoint's host, so it takes secret:bind on the secret. The endpoint keeps the exact secret picked, and it must be one that applies to the component: one that does not, one that does not exist and one the caller cannot read are the same 422, and one it can read but not bind a 403. The create scope cascades through the owning component: a component the caller cannot read answers the 422 a component that does not exist gets, and one it can read but not attach to is a 403 naming endpoint:create. The server checks who may use a simulated address (127.60.0.0/16): one that is not available to the caller is a 403, for a bare probe too, and says no more than that. A driver attach can aim at a simulated address the caller may use. If another component's attach on the same outpost already targets it, the answer is a 409 naming the address. It names the holder only when the caller can read that component. So two adds at once never land one simulated address twice. Sharing an address with another component takes endpoint:create on that component, and simulation:update on it when the caller holds that on the one the endpoint is for. Admission: a driver attach adds its poll tasks' samples at their cadence, so when that takes a queue to its scale threshold or past it (the queue's scale_at on GET /platform/capacity: its measured target, or with none 80 percent, 60 for the rule evaluation pipeline's queues) the response carries capacity_warnings naming each queue with its utilization before and after; it is refused with a 409 (plan-limit-exceeded) only when the instance setting capacity.plan_limit is set and the attach would exceed it. A bare probe endpoint is not admitted. Gated by endpoint:create.",
	}), "endpoint", "create"), "secret", "bind"), func(ctx context.Context, in *createEndpointInput) (*endpointOutput, error) {
		if in.Body.Transport == "" && in.Body.Driver == nil {
			return nil, huma.Error422UnprocessableEntity("set a transport (a bare probe endpoint) or a driver (an attach)")
		}
		use := a.secretBind(ctx)
		create := func(ctx context.Context) (*storage.Endpoint, error) {
			it, err := gw.CreateEndpoint(ctx, actorID(ctx), storage.EndpointSpec{
				Transport: in.Body.Transport,
				Label:     in.Body.Label,
				Component: in.Body.Component,
				Outpost:   in.Body.Outpost,
				Server:    in.Body.Server,
				Params:    []byte(in.Body.Params),
				Driver:    in.Body.Driver,
				Inputs:    in.Body.Inputs.strings(),
				OutOfBand: in.Body.OutOfBand,
				// An attach resolves its secret references under the caller's own
				// secret read scope and binds them under its secret:bind scope and
				// admin tier, so it can only bind a secret the caller may itself
				// bind (never another tenant's, never an admin-sensitive one without
				// the tier, #2047).
				SecretRead: use.Read,
				SecretBind: use.Bind,
				CanAdmin:   use.CanAdmin,
				// component:read picks the refusal for a component outside the
				// create scope: one the caller cannot read answers as a missing one
				// does (#3022).
				ComponentRead:    a.scopeFor(ctx, "component", "read"),
				SimulationUpdate: a.scopeFor(ctx, "simulation", "update"),
				Choice:           a.outpostChoice(ctx),
			}, a.scopeFor(ctx, "endpoint", "create"))
			if err != nil {
				return nil, a.mapEndpointWriteErr(ctx, gw, err)
			}
			return it, nil
		}
		var (
			it       *storage.Endpoint
			warnings []capacityWarningBody
			err      error
		)
		if in.Body.Driver != nil {
			// A driver attach is admitted, after a dry run of the attach so
			// its scope answers first (#3433). A bare probe endpoint is not.
			it, warnings, err = admitted(ctx, adm, create, func(ctx context.Context) ([]capacityWarningBody, error) {
				return adm.checkDriverAttach(ctx, *in.Body.Driver)
			})
		} else {
			it, err = create(ctx)
		}
		if err != nil {
			return nil, err
		}
		out, err := a.endpointWithWebhook(ctx, gw, it)
		if err != nil {
			return nil, err
		}
		out.Body.CapacityWarnings = warnings
		return out, nil
	})

	huma.Register(api, a.conditionalGated(a.gated(huma.Operation{
		OperationID: "update-endpoint",
		Extensions:  mcpExposed(tooldef.Hints{OpenWorld: true}),
		Method:      http.MethodPatch,
		Path:        "/endpoints/{endpoint}",
		Summary:     "Update an endpoint",
		Description: "Patches an endpoint's outpost placement, params, label, out-of-band mark, or (driver-attached) its connection inputs in place: the host, port and attached secret references (a secret taking secret:bind, as on create), validated against the driver's declared inputs, the endpoint's tasks re-derived in the same transaction. A value the driver refuses is a 400 naming the field. An edit that moves a driver attach onto a simulated address the caller may use, but that another component's attach on the same outpost holds, is a 409, as on create, and one that gives it a simulated address that is not available to the caller is a 403, as on create, read over endpoint:update. An empty label clears it and the surface falls back to the derived name. An empty outpost clears the endpoint's outpost pin, and pinned_to_server false clears the server pin, so the endpoint follows its bindings again. Any edit that changes the collector an endpoint resolves to takes secret:bind over its attached secrets. Gated by endpoint:update; read and update scopes (through the component) drive the 404 versus 403 split.",
	}, "endpoint", "update"), "secret", "bind"), func(ctx context.Context, in *updateEndpointInput) (*endpointOutput, error) {
		use := a.secretBind(ctx)
		it, err := gw.UpdateEndpoint(ctx, actorID(ctx), in.Endpoint, storage.EndpointPatch{
			Outpost:   in.Body.Outpost,
			Server:    in.Body.Server,
			Params:    []byte(in.Body.Params),
			Label:     in.Body.Label,
			Inputs:    in.Body.Inputs.strings(),
			Transport: in.Body.Transport,
			OutOfBand: in.Body.OutOfBand,
			// An edit re-resolves every attached secret under the caller's own
			// secret scopes and admin tier, as an attach does, so an edit cannot
			// move a secret-bound endpoint's address without secret:bind.
			SecretRead: use.Read,
			SecretBind: use.Bind,
			CanAdmin:   use.CanAdmin,

			SimulationUpdate: a.scopeFor(ctx, "simulation", "update"),

			Choice: a.outpostChoice(ctx),
		}, a.scopeFor(ctx, "endpoint", "read"), a.scopeFor(ctx, "endpoint", "update"))
		if err != nil {
			return nil, a.mapEndpointWriteErr(ctx, gw, err)
		}
		on, err := gw.ServerCollectionEnabled(ctx)
		if err != nil {
			return nil, huma.Error500InternalServerError("read the collection settings")
		}
		out := &endpointOutput{Body: toEndpointBody(it, on)}
		if err := a.scrubPlacements(ctx, gw, out.Body.Placement); err != nil {
			return nil, err
		}
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "retry-endpoint",
		Extensions:  mcpExposed(tooldef.Hints{Destructive: true, OpenWorld: true}),
		Method:      http.MethodPost,
		Path:        "/endpoints/{endpoint}:retry",
		Summary:     "Retry an endpoint's gated connections",
		Description: "Moves the endpoint's retry counter, which is part of its connection fingerprint: a gate a refusal retrying cannot fix holds (a wrong credential, a changed host key or certificate, a reply its driver declares terminal) lifts, the outpost recycles the endpoint's held session, and every connection to it is attempted again. Fixing the secret, the address, the transport, the tls mode or the driver's login needs no retry: the change moves the fingerprint itself. An unrelated edit (a label) moves nothing. host_key names a key to trust, the one the endpoint's transport pins (the offered key a key refusal names): an ssh host key, or a tls or https endpoint's certificate public key, which such an endpoint also takes as certificate. It becomes the declared pin and recycles the session onto it whatever its state, an audited acceptance of the change. While the endpoint's gate names an offered key, the key must be that key, so a trust confirmed against a refusal the record has since moved past is a 409 and changes nothing. Audited, a trusted key with the pin it replaced (old) and the pin it set (new). Gated by endpoint:retry; read and retry scopes (through the component) drive the 404 versus 403 split.",
	}, "endpoint", "retry"), func(ctx context.Context, in *retryEndpointInput) (*endpointOutput, error) {
		var pin storage.RetryPin
		if in.Body != nil {
			pin = storage.RetryPin{HostKey: in.Body.HostKey, Certificate: in.Body.Certificate}
		}
		it, err := gw.RetryEndpoint(ctx, actorID(ctx), in.Endpoint, pin,
			a.scopeFor(ctx, "endpoint", "read"), a.scopeFor(ctx, "endpoint", "retry"))
		if err != nil {
			return nil, mapEndpointErr(err)
		}
		on, err := gw.ServerCollectionEnabled(ctx)
		if err != nil {
			return nil, huma.Error500InternalServerError("read the collection settings")
		}
		out := &endpointOutput{Body: toEndpointBody(it, on)}
		if err := a.scrubPlacements(ctx, gw, out.Body.Placement); err != nil {
			return nil, err
		}
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "rotate-endpoint-token",
		Extensions:  mcpExposed(tooldef.Hints{Destructive: true}),
		Method:      http.MethodPost,
		Path:        "/endpoints/{endpoint}:rotateToken",
		Summary:     "Rotate a webhook endpoint's token",
		Description: "Mints a webhook endpoint's token anew (#1024): a post bearing the old one answers 404 at once, exactly as a token that never existed, and the new one is revealed through the endpoint's secret, to give the sender. A token deleted with its secret is minted again. A dialed endpoint has no token, a 422. Audited on the endpoint and the secret. Gated by endpoint:update; read and update scopes (through the component) drive the 404 versus 403 split.",
	}, "endpoint", "update"), func(ctx context.Context, in *endpointPathInput) (*endpointOutput, error) {
		it, err := gw.RotateWebhookToken(ctx, actorID(ctx), in.Endpoint, a.scopeFor(ctx, "endpoint", "read"), a.scopeFor(ctx, "endpoint", "update"))
		if err != nil {
			return nil, mapEndpointErr(err)
		}
		return a.endpointWithWebhook(ctx, gw, it)
	})

	huma.Register(api, a.gated(removes(removalHard, huma.Operation{
		OperationID:   "delete-endpoint",
		Extensions:    mcpExposed(),
		Method:        http.MethodDelete,
		Path:          "/endpoints/{endpoint}",
		DefaultStatus: http.StatusNoContent,
		Summary:       "Delete an endpoint",
		Description:   "Deletes an endpoint, refused while a task still references it. Gated by endpoint:delete; read and delete scopes (through the component) drive the 404 versus 403 split.",
	}), "endpoint", "delete"), func(ctx context.Context, in *endpointPathInput) (*struct{}, error) {
		if err := gw.DeleteEndpoint(ctx, actorID(ctx), in.Endpoint,
			a.scopeFor(ctx, "endpoint", "read"), a.scopeFor(ctx, "endpoint", "delete")); err != nil {
			return nil, mapEndpointErr(err)
		}
		return nil, nil
	})
}

// simAddressTakenDetail is the 409's text: the address, and the holder when
// the caller was shown it. With no holder it says no more than that the address
// cannot be used.
func simAddressTakenDetail(address, holder string) string {
	if holder == "" {
		return "simulated address " + address + " is not available; choose another"
	}
	return "simulated address " + address + " is already taken by component " + holder
}

// ErrEndpointComponentOutOfScope is the endpoint create's 403 for a component
// the caller may read but not attach an endpoint to (#3022). It is only ever
// returned once the component resolved inside the caller's own component:read:
// one the caller cannot read gets the 422 a component that does not exist gets,
// word for word (ADR-1964).
const ErrEndpointComponentOutOfScope = "you can read this component, but it is outside the scope your grants let you attach an endpoint to (endpoint:create). Name a component inside that scope, or ask for a grant covering this one."

// mapEndpointWriteErr is mapEndpointErr for a create or an edit, which can
// be refused for a held simulated address. It names the holder only when the
// caller's component read scope reaches it (a scoped read through the Storage
// Gateway); otherwise the refusal says the address is not available, so it never
// discloses a component outside the caller's scope.
func (a *authenticator) mapEndpointWriteErr(ctx context.Context, gw storage.Gateway, err error) error {
	var taken *storage.SimAddressTakenError
	if errors.As(err, &taken) {
		if c, gerr := gw.GetComponent(ctx, taken.HolderID, a.scopeFor(ctx, "component", "read")); gerr == nil && c != nil {
			return huma.Error409Conflict(simAddressTakenDetail(taken.Address, c.Name))
		}
	}
	return mapEndpointErr(err)
}

func mapEndpointErr(err error) error {
	if refErr, ok := mapRefErr(err); ok {
		return refErr
	}
	if refused, ok := mapKeyWriterErr(err); ok {
		return refused
	}
	switch {
	case errors.Is(err, storage.ErrAttachInvalid), errors.Is(err, storage.ErrSpecInvalid):
		// The attach gate names the fault (a missing input, a secret reference
		// that resolves to nothing); surface it so the author can fix the call.
		return huma.Error422UnprocessableEntity(strings.TrimPrefix(err.Error(), "storage: "))
	case errors.Is(err, storage.ErrTypeNotFound):
		return huma.Error422UnprocessableEntity("driver not found")
	case errors.Is(err, storage.ErrEndpointNotFound):
		return huma.Error404NotFound("endpoint not found")
	// Wraps ErrEndpointForbidden, so it is matched first (#3022).
	case errors.Is(err, storage.ErrEndpointComponentOutOfScope):
		return huma.Error403Forbidden(ErrEndpointComponentOutOfScope)
	case errors.Is(err, storage.ErrEndpointForbidden):
		return huma.Error403Forbidden("forbidden")
	case errors.Is(err, storage.ErrSecretForbidden):
		return huma.Error403Forbidden(strings.TrimPrefix(err.Error(), "storage: "))
	case errors.Is(err, storage.ErrEndpointExists):
		return huma.Error409Conflict("an endpoint of that transport already exists on this component")
	case errors.Is(err, storage.ErrSimAddressTaken):
		// No holder named here: only a scoped read of it may (simAddressTaken).
		var taken *storage.SimAddressTakenError
		if errors.As(err, &taken) {
			return huma.Error409Conflict(simAddressTakenDetail(taken.Address, ""))
		}
		return huma.Error409Conflict("simulated address not available")
	case errors.Is(err, storage.ErrSimAddressOutOfReach):
		var out *storage.SimAddressOutOfReachError
		if errors.As(err, &out) {
			return huma.Error403Forbidden("simulated address " + out.Address + " is not available to you; choose another")
		}
		return huma.Error403Forbidden("forbidden")
	case errors.Is(err, storage.ErrUnknownTransport):
		return huma.Error422UnprocessableEntity("unknown transport")
	case errors.Is(err, storage.ErrEndpointComponentNotFound):
		return huma.Error422UnprocessableEntity("component not found")
	case errors.Is(err, storage.ErrEndpointOutpostNotFound), errors.Is(err, storage.ErrOutpostNotFound):
		return huma.Error422UnprocessableEntity("outpost not found")
	case errors.Is(err, storage.ErrRetryHostKey):
		return huma.Error422UnprocessableEntity(strings.TrimPrefix(err.Error(), "storage: retry host key: "))
	case errors.Is(err, storage.ErrRetryHostKeyStale):
		return huma.Error409Conflict(strings.TrimPrefix(err.Error(), "storage: retry host key stale: "))
	case errors.Is(err, storage.ErrEndpointPatchInvalid):
		return huma.Error400BadRequest(strings.TrimPrefix(err.Error(), "storage: endpoint patch invalid: "))
	case errors.Is(err, storage.ErrNotPushEndpoint):
		return huma.Error422UnprocessableEntity("only a push endpoint (a webhook) has a token")
	case errors.Is(err, storage.ErrSecretExists):
		return huma.Error409Conflict("the component already holds a secret named webhook-token, which a webhook endpoint's token takes")
	case errors.Is(err, storage.ErrEndpointParamsInvalid):
		return huma.Error422UnprocessableEntity(strings.TrimPrefix(err.Error(), "storage: endpoint params invalid: "))
	default:
		return huma.Error500InternalServerError("endpoint operation failed")
	}
}
