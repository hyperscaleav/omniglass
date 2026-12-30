package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/wholenumber"
)

// The audit read surface: GET /audit-log lists recent audit-trail events, each
// with the actor and, for an impersonated action, the real actor behind it. The
// write side lives in the gateway (writeAuditRes for fleet mutations,
// WriteAuthEvent for auth events); this is read-only and gated by audit:read.

type auditListInput struct {
	Limit    int    `query:"limit" doc:"Max rows to return, newest first (default 100, capped at 500)"`
	Resource string `query:"resource" doc:"Filter to one resource kind (e.g. auth, user_grant), by its current name or a retired one: either matches the kind's rows written under both"`
	Verb     string `query:"verb" doc:"Filter to one verb (e.g. login, create)"`
	Before   string `query:"before" doc:"Only events strictly older than this RFC3339 timestamp (paging backward)"`
	Agent    string `query:"agent" doc:"Filter to the events one agent took on its person's behalf (the name its agent token was minted with)"`
	Channel  string `query:"channel" enum:"direct,mcp,omnibot" doc:"Filter to the events that arrived through one channel; direct is a plain API call, with no channel"`
	Client   string `query:"client" doc:"Filter to the events whose declared MCP client contains this term, case-insensitively"`
}

type auditEventBody struct {
	ID            string `json:"id"`
	TS            string `json:"ts"`
	Actor         string `json:"actor,omitempty"`
	ActorName     string `json:"actor_name,omitempty"`
	RealActor     string `json:"real_actor,omitempty"`
	RealActorName string `json:"real_actor_name,omitempty"`
	Verb          string `json:"verb"`
	Resource      string `json:"resource"`
	// CurrentResource is the name the resource's kind goes by now; it
	// differs from Resource only on a row written under a retired name.
	CurrentResource string `json:"current_resource" doc:"The name the resource's kind goes by now: resource itself, unless the row was written under a name since retired"`
	ResourceID      string `json:"resource_id,omitempty"`
	// The row images the write recorded: the "to what?" half of the trail. A
	// create carries only new, a delete only old, an update both. The write
	// side owns redaction (sealed secret material and credential hashes are
	// never written), so the read passes them through verbatim.
	Old any `json:"old,omitempty" doc:"The row image before the write, absent on a create"`
	New any `json:"new,omitempty" doc:"The row image after the write, absent on a delete"`
	// How the action arrived (#1162): set by the server, never by a caller.
	Channel string `json:"channel,omitempty" doc:"How the action arrived: mcp for a tool call on the MCP server, omnibot for one omnibot made; absent for a direct API call. Set by the server, never by the caller"`
	Client  string `json:"client,omitempty" doc:"The name and version the MCP client declared about itself, recorded as asserted; absent when there is none"`
	// Who acted on the actor's behalf (#1179): set from the agent token that
	// authenticated the write, never by a caller.
	Agent string `json:"agent,omitempty" doc:"The agent that took the action on the actor's behalf, from the agent token it authenticated with; absent when the person acted directly"`
}

type auditListOutput struct {
	Body struct {
		Events []auditEventBody `json:"events"`
		// RetiredResources resolves an old spelling the way the resource
		// filter does (#3329), so a client filtering rows itself agrees.
		RetiredResources map[string][]string `json:"retired_resources" doc:"Each retired resource name with the names a resource filter typed with it matches now (current_resource): rows written before a kind took its catalog's name read under the new one"`
	}
}

// auditImage decodes a stored jsonb image for the wire, or nil when the write
// had no image on that side (SQL NULL scans as a nil slice).
func auditImage(raw []byte) any {
	if len(raw) == 0 {
		return nil
	}
	v, err := wholenumber.Decode(raw)
	if err != nil {
		// A malformed image should never happen (the write marshaled it); fall
		// back to the raw text rather than dropping the evidence.
		return string(raw)
	}
	return v
}

func registerAuditRoutes(api huma.API, a *authenticator, gw storage.Gateway) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-audit-log",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/audit-log",
		Summary:     "List audit-trail events",
		Description: "Recent audit-trail events, newest first, each with the actor and, for an impersonated action, the real actor behind it. Read-only; gated by audit:read:admin (admin/owner only, since the audit trail is admin-sensitive), held over the whole fleet: the log is fleet-wide, so a grant at one location, system or component is a 403.",
	}, "audit", "read", "admin"), func(ctx context.Context, in *auditListInput) (*auditListOutput, error) {
		entries, err := gw.ListAuditLog(ctx, storage.AuditFilter{Limit: in.Limit, Resource: in.Resource, Verb: in.Verb, Before: in.Before, Agent: in.Agent, Channel: in.Channel, Client: in.Client}, a.scopeFor(ctx, "audit", "read", "admin"))
		if errors.Is(err, storage.ErrAuditForbidden) {
			return nil, huma.Error403Forbidden("reading the audit log requires an all-scope grant")
		}
		if err != nil {
			return nil, huma.Error500InternalServerError("list audit log")
		}
		out := &auditListOutput{}
		out.Body.RetiredResources = storage.RetiredAuditResourceNames()
		out.Body.Events = make([]auditEventBody, 0, len(entries))
		for _, e := range entries {
			out.Body.Events = append(out.Body.Events, auditEventBody{
				ID: e.ID, TS: e.TS,
				Actor: e.ActorID, ActorName: e.ActorName,
				RealActor: e.RealActorID, RealActorName: e.RealActorName,
				Verb: e.Verb, Resource: e.Resource, CurrentResource: e.CurrentResource, ResourceID: e.ResourceID,
				Old: auditImage(e.Old), New: auditImage(e.New),
				Channel: e.Channel, Client: e.Client, Agent: e.Agent,
			})
		}
		return out, nil
	})
}
