package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// ungated is the explicit allow-list of operations that carry NO capability
// gate, by design: the public liveness probe, and the authn-only identity
// endpoint (any authenticated user may read its own /auth/me). Every other
// operation MUST reject a no-permission user. Keep this list short and
// justified; a new entry is a security decision.
var ungated = map[string]bool{
	"POST /outposts:claim":                       true, // public by necessity: the outpost is not yet a user; the enrollment token is the authentication, exchanged for its NATS credential
	"POST /webhooks/{token}":                     true, // public by necessity (ADR-1024): the sender is not a user; the endpoint's declared scheme is the authentication, and the write is bound to the token's one endpoint
	"GET /webhooks/{token}":                      true, // public by necessity (ADR-1024): a sender verifying its URL before it posts; an unknown token is the receiver's identical 404
	"HEAD /webhooks/{token}":                     true, // public by necessity (ADR-1024): the same verification, headers only
	"GET /healthz":                               true, // public, no auth
	"GET /auth/status":                           true, // public: drives the login screen's bootstrap hint
	"GET /auth/me":                               true, // authn-only: returns the caller's own user
	"GET /auth/me/agent-policy":                  true, // authn-only: the install's agent policy and whether it governs the caller; refusing it would hide why an agent is refused
	"GET /auth/me/avatar":                        true, // authn-only, self-scoped: reads only the caller's own profile picture
	"PATCH /auth/me":                             true, // authn-only, self-scoped: edits only the caller's own profile
	"POST /auth/login":                           true, // public by necessity: it establishes a session
	"POST /auth/guest":                           true, // public by necessity (#3226): guest sign-in establishes a session for the read-only platform guest, and only while the auth setting guest_enabled is on
	"POST /auth/logout":                          true, // public: clearing a session must always succeed
	"POST /auth/me:changePassword":               true, // authn-only, self-scoped: changes only the caller's own password
	"POST /auth/me:setAvatar":                    true, // authn-only, self-scoped: sets only the caller's own profile picture
	"POST /auth/me:removeAvatar":                 true, // authn-only, self-scoped: clears only the caller's own profile picture
	"GET /auth/me/identity-links":                true, // authn-only, self-scoped: lists only the caller's own identity links
	"POST /auth/me/identity-links:start":         true, // authn-only, self-scoped: confirms the caller's password and links only to the caller, bound to their session
	"POST /auth/me/identity-links/{link}:unlink": true, // authn-only, self-scoped: confirms the caller's password; a foreign link id is a 404
	"GET /auth/me/sessions":                      true, // authn-only, self-scoped: lists only the caller's own sessions
	"POST /auth/me/sessions/{id}:revoke":         true, // authn-only, self-scoped: revokes only the caller's own (a foreign id is a 404)
	"POST /auth/me/sessions:revokeAll":           true, // authn-only, self-scoped: bulk-revokes only the caller's own, keeping the current one
	"GET /auth/oauth-clients/{id}":               true, // authn-only, self-scoped: a client's public registration and the roles the caller holds
	"POST /auth/oauth-clients/{id}:authorize":    true, // authn-only, self-scoped: issues a code for the caller only, each role one the caller covers
	"POST /auth/me/tokens":                       true, // authn-only, self-scoped: mints a token only for the caller
	"POST /auth/me:stopImpersonation":            true, // authn-only, self-scoped: ends only the caller's own impersonation session (identified by the request token)
	"GET /settings/me":                           true, // authn-only: the caller's own client-visible effective settings (feeds the SPA at boot)
}

// TestEveryRouteIsGated is the no-unguarded-route guard. It enumerates every
// operation in the generated OpenAPI and drives it with an AUTHENTICATED but
// zero-permission user: a capability-gated route must answer 403. A new
// route that forgets its `require(...)` gate would answer something else and
// fail here, so authorization coverage scales with the surface automatically
// instead of relying on per-route discipline.
func TestEveryRouteIsGated(t *testing.T) {
	t.Parallel()
	dsn := seededDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()

	// An authenticated user with NO grants: authn passes, every capability
	// check fails.
	noGrant := userWithGrants(t, ctx, dsn, "no-grant", nil)

	srv := httptest.NewServer(api.NewHandler(gw))
	defer srv.Close()

	for _, op := range operations(t, gw) {
		key := op.method + " " + op.path
		if ungated[key] {
			continue
		}
		t.Run(key, func(t *testing.T) {
			// Substitute any path params with a placeholder; the capability gate
			// runs before the handler, so the target need not exist.
			reqPath := op.path
			for _, p := range op.pathParams {
				reqPath = strings.ReplaceAll(reqPath, "{"+p+"}", "x")
			}
			// A minimal body for writes; capability runs before body validation,
			// so its contents do not matter.
			c := &apiClient{t: t, ctx: ctx, base: srv.URL}
			var body any
			if op.method == http.MethodPost || op.method == http.MethodPatch || op.method == http.MethodPut {
				body = map[string]any{}
			}
			code, _ := c.send(noGrant, op.method, reqPath, body)
			if code != http.StatusForbidden {
				t.Errorf("%s with a no-permission user = %d, want 403 (route appears ungated)", key, code)
			}
		})
	}
}

type apiOp struct {
	method     string
	path       string // base-relative (the apiClient prepends /api/v1)
	pathParams []string
	perm       string // the x-omniglass-permission stamp, empty when unstamped
	// platformPerm is the x-omniglass-platform-permission stamp: the SECOND
	// permission a route enforces when its write lands at the platform tier (the
	// install-wide cascade level). Empty for a route that never writes there.
	platformPerm string
	// condPerm is the x-omniglass-conditional-permission stamp: the SECOND
	// permission a route enforces because of a reference the request carries (a
	// component create naming a system, which writes that system's membership; a
	// membership or slot-assignment route naming a component, which writes onto
	// it). Empty for a route with no such condition.
	condPerm string
}

// operations parses the generated OpenAPI for the live operation set, so the
// guard tracks the surface exactly (a new route appears here automatically).
func operations(t *testing.T, gw storage.Gateway) []apiOp {
	t.Helper()
	raw, err := api.OpenAPIJSON(gw)
	if err != nil {
		t.Fatalf("openapi: %v", err)
	}
	var doc struct {
		Paths map[string]map[string]struct {
			Parameters []struct {
				Name string `json:"name"`
				In   string `json:"in"`
			} `json:"parameters"`
			Permission            string `json:"x-omniglass-permission"`
			PlatformPermission    string `json:"x-omniglass-platform-permission"`
			ConditionalPermission string `json:"x-omniglass-conditional-permission"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("parse openapi: %v", err)
	}
	var out []apiOp
	for p, methods := range doc.Paths {
		for m, op := range methods {
			var params []string
			for _, pa := range op.Parameters {
				if pa.In == "path" {
					params = append(params, pa.Name)
				}
			}
			out = append(out, apiOp{
				method: strings.ToUpper(m), path: p, pathParams: params,
				perm: op.Permission, platformPerm: op.PlatformPermission, condPerm: op.ConditionalPermission,
			})
		}
	}
	return out
}

// TestEveryGateIsPublished is the companion to TestEveryRouteIsGated: that guard
// proves every route enforces a permission (403 for a no-grant user); this
// one proves every enforced permission is PUBLISHED in the generated OpenAPI as
// the x-omniglass-permission extension, and that the ungated routes carry no such
// stamp. Together they make "gated" and "stamped" the same set, so the spec is a
// faithful, machine-readable map of the authz contract (goal 1 of the slice).
func TestEveryGateIsPublished(t *testing.T) {
	t.Parallel()
	// Spec generation only registers routes; it never queries the gateway, so a
	// stub keeps this a fast no-DB unit test.
	var gw storage.Gateway = storage.UnimplementedGateway{}
	for _, op := range operations(t, gw) {
		key := op.method + " " + op.path
		if ungated[key] {
			if op.perm != "" {
				t.Errorf("%s is in the ungated allow-list but carries x-omniglass-permission %q; an ungated route must not be stamped", key, op.perm)
			}
			if op.platformPerm != "" {
				t.Errorf("%s is in the ungated allow-list but carries x-omniglass-platform-permission %q; an ungated route must not be stamped", key, op.platformPerm)
			}
			if op.condPerm != "" {
				t.Errorf("%s is in the ungated allow-list but carries x-omniglass-conditional-permission %q; an ungated route must not be stamped", key, op.condPerm)
			}
			continue
		}
		if op.perm == "" {
			t.Errorf("%s carries no x-omniglass-permission; every gated route must register through gated(...) so its required permission is published in the spec", key)
			continue
		}
		// The stamp must be a well-formed <resource>:<action>[:tier] permission.
		if n := len(strings.Split(op.perm, ":")); n < 2 || n > 3 {
			t.Errorf("%s has malformed x-omniglass-permission %q (want <resource>:<action>[:tier])", key, op.perm)
		}
		// A platform-tier stamp is published the same way, and is always a
		// platform:<action> permission (the install-wide second gate).
		if pp := op.platformPerm; pp != "" {
			if !strings.HasPrefix(pp, "platform:") || len(strings.Split(pp, ":")) != 2 {
				t.Errorf("%s has malformed x-omniglass-platform-permission %q (want platform:<action>)", key, pp)
			}
		}
	}
}
