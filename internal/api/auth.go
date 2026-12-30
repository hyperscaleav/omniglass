package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/clientaddr"
	"github.com/hyperscaleav/omniglass/internal/rbac"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// ctxKey scopes the request-context values the authn middleware attaches.
type ctxKey int

const (
	userCtxKey ctxKey = iota
	permsCtxKey
	// impModeCtxKey carries "view_as" / "act_as" when the request is impersonated,
	// and impSessionCtxKey the session id (so the caller can end it). The real
	// actor rides storage.RealActorContextKey so the audit writer records it.
	impModeCtxKey
	impSessionCtxKey
	// sessionHashCtxKey carries the sha256 of the bearer token that authenticated the
	// request, so the change-password handler can keep the caller's own session when it
	// signs out their other sessions.
	sessionHashCtxKey
	// clientMetaCtxKey carries the request's User-Agent and client IP (captured by a chi
	// middleware) so login and self-service token creation can stamp a new credential
	// with the device and address that created it.
	clientMetaCtxKey
	// webhookSourceCtxKey carries the webhook sender's source, resolved once by
	// the route's bound middleware under the configured trust, so the handler
	// records the sender the limits counted.
	webhookSourceCtxKey
	// credentialCtxKey carries the token that authenticated the request and
	// which lane resolved it, so a long-lived stream can ask whether its
	// caller still stands (#1830).
	credentialCtxKey
)

// requestCredential is the token hash authn resolved the request with, and
// whether it resolved as an impersonation session rather than a bearer.
type requestCredential struct {
	hash          []byte
	impersonation bool
}

// sessionHashFrom returns the sha256 of the request's bearer token, if one resolved.
func sessionHashFrom(ctx context.Context) ([]byte, bool) {
	h, ok := ctx.Value(sessionHashCtxKey).([]byte)
	return h, ok && len(h) > 0
}

// clientMeta is the request's User-Agent and client IP, for stamping a new credential.
// origin is the scheme and host the caller reached the server at.
type clientMeta struct{ userAgent, clientIP, origin string }

// clientMetaFrom returns the captured User-Agent and client IP, empty when none.
func clientMetaFrom(ctx context.Context) (userAgent, clientIP string) {
	if m, ok := ctx.Value(clientMetaCtxKey).(clientMeta); ok {
		return m.userAgent, m.clientIP
	}
	return "", ""
}

// originFrom returns the captured origin (scheme and host), empty when none.
func originFrom(ctx context.Context) string {
	m, _ := ctx.Value(clientMetaCtxKey).(clientMeta)
	return m.origin
}

// captureClientMeta stashes the request's User-Agent and client IP in the context so
// handlers can stamp a new credential with the device and address that created it. Runs
// on every API request, before Huma, so both the public login and the authn-only token
// creation see it.
func captureClientMeta(trust clientaddr.Trust) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			m := clientMeta{userAgent: r.UserAgent(), clientIP: clientIP(r, trust), origin: requestOrigin(r, trust)}
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), clientMetaCtxKey, m)))
		})
	}
}

// clientIP is the caller's address as the trusted proxies resolve it (#1185):
// the connection's peer, or the client a trusted proxy forwarded. A forwarded
// header from any other peer changes nothing. Empty when the peer does not
// parse.
func clientIP(r *http.Request, trust clientaddr.Trust) string {
	addr, ok := trust.Client(r.RemoteAddr, clientaddr.JoinForwarded(r.Header.Values("X-Forwarded-For")))
	if !ok {
		return ""
	}
	return addr.String()
}

func userFrom(ctx context.Context) (*storage.User, bool) {
	pr, ok := ctx.Value(userCtxKey).(*storage.User)
	return pr, ok
}

func permsFrom(ctx context.Context) (rbac.Set, bool) {
	s, ok := ctx.Value(permsCtxKey).(rbac.Set)
	return s, ok
}

// callerStands reports whether the request's caller still holds what authn
// admitted it with: the credential still resolves, to the same user, with
// the same grants and the same agent bounds. A stream that outlives its
// request asks this on its heartbeat; a lookup that fails reads as no, which
// costs the client only a reconnect.
func (a *authenticator) callerStands(ctx context.Context) bool {
	pr, ok := userFrom(ctx)
	cred, credOK := ctx.Value(credentialCtxKey).(requestCredential)
	if !ok || !credOK {
		return false
	}
	var now *storage.User
	var err error
	if cred.impersonation {
		now, _, _, _, err = a.gw.AuthenticateImpersonation(ctx, cred.hash)
	} else {
		now, err = a.gw.AuthenticateBearer(ctx, cred.hash)
	}
	return err == nil && now.ID == pr.ID && accessKey(now) == accessKey(pr)
}

// accessKey renders what a user's access is made of, its grants and its agent
// bounds, in an order-free form two resolutions of one user compare by.
func accessKey(u *storage.User) string {
	grants := make([]string, 0, len(u.Grants))
	for _, g := range u.Grants {
		grants = append(grants, fmt.Sprintf("%s|%s|%s|%s|%s", g.Role, g.ScopeKind, derefOr(g.ScopeID), g.ScopeOp, derefOr(g.GroupID)))
	}
	sort.Strings(grants)
	key := strings.Join(grants, ";")
	if u.Agent != nil {
		roles, channels := slices.Sorted(slices.Values(u.Agent.Roles)), slices.Sorted(slices.Values(u.Agent.Channels))
		key += fmt.Sprintf("#agent %s %v %v", u.Agent.CredentialID, roles, channels)
	}
	return key
}

// impersonationMode returns the impersonation mode ("view_as"/"act_as") for the
// request, empty when the caller is not impersonating.
func impersonationMode(ctx context.Context) string {
	m, _ := ctx.Value(impModeCtxKey).(string)
	return m
}

// authenticator resolves bearer tokens to users and lazily caches the role
// index. The index is loaded once; CDC-driven invalidation is a later slice
// (this slice's roles change only at boot).
type authenticator struct {
	gw  storage.Gateway
	api huma.API
	// secureCookies marks the session cookie Secure (https only): off for local
	// http dev, on behind TLS. Set from config.
	secureCookies bool
	// lab is reported by /auth/status (#1195).
	lab bool
	// presentation is a lab's render mode (#3225); reported only on a lab.
	presentation string
	// sso dials the identity provider single sign-on goes through (#2362).
	sso *ssoDialer
	// guest bounds guest sign-in (#3226).
	guest *guestLimits

	once   sync.Once
	index  rbac.RoleIndex
	idxErr error

	// ops is every registered operation by ID, built on first use (after
	// registration), for the agent policy's per-tool layer (#2088).
	opsOnce sync.Once
	ops     map[string]*huma.Operation

	// perms is the set of every capability the route surface declares through
	// gated(), keyed by the ":"-joined token string ("location:read",
	// "audit:read:admin"). It is the permission universe: the read side (the roles
	// view) reports it so an operator can see held-vs-missing capabilities, and it
	// is exactly the set stamped onto the OpenAPI operations. Populated once per
	// process during route registration (single-threaded, before the first
	// request), so no mutex; many routes share a permission, so a set dedupes.
	perms map[string]struct{}
}

func (a *authenticator) roleIndex(ctx context.Context) (rbac.RoleIndex, error) {
	a.once.Do(func() {
		roles, err := a.gw.ListRoles(ctx)
		if err != nil {
			a.idxErr = err
			return
		}
		roles = storage.RolesInEffect(roles)
		rr := make([]rbac.Role, 0, len(roles))
		for _, r := range roles {
			rr = append(rr, rbac.Role{ID: r.Name, Permissions: r.Permissions, Inherits: r.Inherits})
		}
		a.index = rbac.NewRoleIndex(rr)
	})
	return a.index, a.idxErr
}

// authn is Huma operation middleware: resolve the bearer token, attach the
// user and its flattened permission set to the context, or 401. It is the
// capability fast-reject's prerequisite, not the authorization itself.
func (a *authenticator) authn(ctx huma.Context, next func(huma.Context)) {
	// A human session arrives as the httpOnly cookie; a service or the CLI sends an
	// Authorization bearer. Try each candidate token: a stale or invalid bearer
	// must not shadow a valid session cookie (the cookie is the fallback), so 401
	// only when no candidate resolves. The token of a View as or Act as session that
	// has ended is not a stale bearer: it says who the caller meant to be, so the
	// request is refused there and no other candidate is tried (#4251).
	var candidates []string
	if t, ok := bearerToken(ctx.Header("Authorization")); ok {
		candidates = append(candidates, t)
	}
	if t, ok := sessionCookieToken(ctx.Header("Cookie")); ok {
		candidates = append(candidates, t)
	}
	if len(candidates) == 0 {
		_ = huma.WriteErr(a.api, ctx, http.StatusUnauthorized, "unauthenticated")
		return
	}
	var pr *storage.User
	var realActorID, impMode, impSession string
	var sessHash []byte
	var cred requestCredential
	for _, tok := range candidates {
		h := auth.HashToken(tok)
		p, err := a.gw.AuthenticateBearer(ctx.Context(), h)
		if err == nil {
			pr = p
			sessHash = h
			cred = requestCredential{hash: h}
			break
		}
		if !errors.Is(err, storage.ErrCredentialNotFound) {
			_ = huma.WriteErr(a.api, ctx, http.StatusInternalServerError, "authentication failed")
			return
		}
		// Bearer miss: try the impersonation-session fallback for the same token. It
		// resolves to the TARGET user, carrying the real actor and the mode.
		ip, ra, mode, sid, ierr := a.gw.AuthenticateImpersonation(ctx.Context(), h)
		if ierr == nil {
			pr, realActorID, impMode, impSession = ip, ra, mode, sid
			cred = requestCredential{hash: h, impersonation: true}
			break
		}
		if errors.Is(ierr, storage.ErrImpersonationEnded) || (errors.Is(ierr, storage.ErrCredentialNotFound) && auth.IsImpersonationToken(tok)) {
			a.refuseEndedImpersonation(ctx)
			return
		}
		if !errors.Is(ierr, storage.ErrCredentialNotFound) {
			_ = huma.WriteErr(a.api, ctx, http.StatusInternalServerError, "authentication failed")
			return
		}
		// both a bearer and an impersonation miss: try the next candidate token
	}
	if pr == nil {
		_ = huma.WriteErr(a.api, ctx, http.StatusUnauthorized, "unauthenticated")
		return
	}
	idx, err := a.roleIndex(ctx.Context())
	if err != nil {
		_ = huma.WriteErr(a.api, ctx, http.StatusInternalServerError, "authentication failed")
		return
	}
	roleIDs := make([]string, 0, len(pr.Grants))
	for _, g := range pr.Grants {
		roleIDs = append(roleIDs, g.Role)
	}
	opID := ctx.Operation().OperationID
	channel := requestChannel(pr.Agent, storage.AuditChannelOf(ctx.Context()))
	c := huma.WithValue(ctx, userCtxKey, pr)
	if channel != storage.AuditChannelOf(ctx.Context()) {
		c = huma.WithContext(c, storage.ReplaceAuditChannel(c.Context(), channel))
	}
	if pr.Agent != nil {
		// An agent token (#1179): the user is the person who minted it, the
		// agent acts on their behalf. It is accepted only on the channels it was
		// minted for (reading who it is stays open, so the MCP server's bearer
		// probe answers), never reaches the self-service lanes that would let it
		// outlive or out-reach its bounds, and marks every row it writes.
		if !agentChannelAccepted(pr.Agent.Channels, channel) && opID != "get-auth-me" {
			_ = huma.WriteErr(a.api, ctx, http.StatusForbidden, "this agent token is not accepted on this channel")
			return
		}
		if agentRefusedOps[opID] {
			_ = huma.WriteErr(a.api, ctx, http.StatusForbidden, "an agent token cannot do this; its person must")
			return
		}
		c = huma.WithContext(c, storage.WithAgent(c.Context(), pr.Agent.Name))
	}
	// The install's agent policy (#2063): a request under the agent ceiling is
	// refused an operation whose class is set to never, here in authn so a REST
	// call with an agent token and a tool call over MCP are refused alike.
	if agentCeiling(pr, channel) && !a.enforceAgentPolicy(ctx, c.Context(), pr.ID, roleIDs) {
		return
	}
	c = huma.WithContext(c, storage.WithPlaceRights(c.Context(), sync.OnceValues(func() (scope.Rights, error) {
		return scope.RightsOf(scopeGrants(pr), idx, a.registeredPerms()), nil
	})))
	c = huma.WithValue(c, permsCtxKey, constrainPerms(idx.Flatten(roleIDs), idx, pr.Agent, agentCeiling(pr, channel)))
	c = huma.WithValue(c, sessionHashCtxKey, sessHash)
	c = huma.WithValue(c, credentialCtxKey, cred)
	if impMode != "" {
		// Impersonated request: mark the mode and session, and set the real actor so
		// every audited mutation records who is really acting, never just the
		// impersonated user.
		c = huma.WithValue(c, impModeCtxKey, impMode)
		c = huma.WithValue(c, impSessionCtxKey, impSession)
		c = huma.WithValue(c, storage.RealActorContextKey, realActorID)
	}
	// A view-as session is strictly read-only across EVERY route, enforced here in
	// authn (not in require), because the self-scoped routes (update-me,
	// change-password) skip the capability middleware. The HTTP method is the
	// reliable mutation signal; only ending the session (stop-impersonation) is
	// exempt. A read whose query rides in a POST body (/views:run, a preview) still
	// reads, so it is admitted by the same rule as the guest login's (#3239). This is
	// the single choke point a new mutating route cannot forget.
	if impMode == "view_as" && ctx.Operation().OperationID != "stop-impersonation" {
		perm, _ := ctx.Operation().Extensions["x-omniglass-permission"].(string)
		if !guestAdmits(ctx.Method(), ctx.Operation().Path, perm) {
			_ = huma.WriteErr(a.api, ctx, http.StatusForbidden, "read-only while viewing as another user")
			return
		}
	}
	// A user an admin has flagged for a forced password change is gated to the
	// change-password lane on EVERY route until they change it: only reading their own
	// user (so the console can see the flag and render the forced form) and the
	// change itself are allowed. Enforced here in authn (the single choke point) so no
	// route, read or write, can forget it. Not applied while impersonating (the real
	// actor, not the flagged target, is driving). Logout is public and never reaches here.
	if impMode == "" && pr.Person != nil && pr.Person.MustChangePassword &&
		ctx.Operation().OperationID != "get-auth-me" && ctx.Operation().OperationID != "change-auth-me-password" {
		_ = huma.WriteErr(a.api, ctx, http.StatusForbidden, "password change required")
		return
	}
	// A guest-only user (#3226), the login a public demo publishes, is
	// read-only on EVERY route: its role grants reads alone, and this refuses
	// the writes no permission gates (its own profile, password, tokens,
	// avatar, sessions), here in authn for the same reason as view-as, so a
	// new self-service route cannot forget it. Not applied while
	// impersonating: act-as is its real actor's, and view-as is read-only
	// already.
	// The platform guest's sessions live only while guest sign-in is
	// available (#3226), the same rule guest sign-in starts one under: the
	// setting on and the guest guest-only. Turned off, or the guest granted
	// any other role, each ends at its next request, so no visitor's session
	// ever carries more than reads.
	if pr.Person != nil && pr.Person.PlatformGuest {
		if on, err := a.gw.GuestEnabled(c.Context()); err != nil || !on || !rbac.GuestOnly(grantRoles(pr)) {
			if impMode != "" {
				a.refuseEndedImpersonation(ctx)
				return
			}
			_ = huma.WriteErr(a.api, ctx, http.StatusUnauthorized, "guest sign-in is off")
			return
		}
	}
	if impMode == "" && rbac.GuestOnly(grantRoles(pr)) {
		op := ctx.Operation()
		perm, _ := op.Extensions["x-omniglass-permission"].(string)
		if !guestAdmits(ctx.Method(), op.Path, perm) {
			_ = huma.WriteErr(a.api, ctx, http.StatusForbidden, "read-only: the guest login changes nothing")
			return
		}
	}
	next(c)
}

// impersonationEndedType names the 401 of a View as or Act as session that has
// ended, so a client tells it from its own sign-in having ended.
const impersonationEndedType = "urn:omniglass:impersonation-ended"

// refuseEndedImpersonation answers a request made with an ended View as or Act
// as session.
func (a *authenticator) refuseEndedImpersonation(ctx huma.Context) {
	body := &huma.ErrorModel{
		Type: impersonationEndedType, Title: "Impersonation ended", Status: http.StatusUnauthorized,
		Detail: "This View as or Act as session has ended.",
	}
	// Through the API's transformers, which add the $schema mark: without it
	// the console takes this for a lost answer (#4398).
	marked, err := a.api.Transform(ctx, strconv.Itoa(http.StatusUnauthorized), body)
	if err != nil {
		marked = body
	}
	ctx.SetHeader("Content-Type", "application/problem+json")
	ctx.SetStatus(http.StatusUnauthorized)
	_ = a.api.Marshal(ctx.BodyWriter(), "application/json", marked)
}

// guestAdmits reports whether a guest-only user (#3226), or a view-as
// session (#3239), may make a request: one that reads. A GET or a HEAD reads; so does a POST gated by a
// <resource>:read permission, a read whose query rides in a body (/views:run,
// a preview, a validate), unless it acts on the caller's own /auth/me state,
// where a POST writes whatever its gate (marking the inbox read writes the
// read marks and an audit row). Every other request is a write, the
// self-service lanes no permission gates included: a guest's profile,
// password, tokens, avatar, sessions and identity links are not its to change,
// since the login is one every visitor shares.
func guestAdmits(method, path, perm string) bool {
	switch method {
	case http.MethodGet, http.MethodHead:
		return true
	case http.MethodPost:
		tokens := strings.Split(perm, ":")
		return len(tokens) == 2 && tokens[1] == "read" && path != "/auth/me" && !strings.HasPrefix(path, "/auth/me/") && !strings.HasPrefix(path, "/auth/me:")
	}
	return false
}

// grantRoles is the role of each of a user's grants, direct and through
// its groups.
func grantRoles(pr *storage.User) []string {
	roles := make([]string, 0, len(pr.Grants))
	for _, g := range pr.Grants {
		roles = append(roles, g.Role)
	}
	return roles
}

// agentCeilingActions are the actions an agent user never holds, whatever
// its roles (#1179): each puts a credential's plaintext in the caller's hands,
// and an agent's hands are a model's context. reveal (and the copy gated by it)
// returns a secret's plaintext; enroll mints an outpost's enrollment token, itself
// a credential. Everything else the person may do, their agent may do (#2047):
// secret:bind hands a credential to a target without showing it, so an agent
// binds what its person may bind, audited as the agent's and approved on the
// client, and drives a device without ever learning what reaches it.
var agentCeilingActions = []string{"reveal", "enroll"}

// ceilingChannels are the channels whose every request is an agent's, whatever
// the credential: a tool call on the MCP server is made by the model the person
// connected, so it is held to the agent ceiling even on a personal token.
var ceilingChannels = map[storage.AuditChannel]bool{storage.AuditChannelMCP: true, storage.AuditChannelOmnibot: true}

// agentRefusedOps are the self-service lanes an agent token is refused on: it
// cannot mint a token (one that would outlive or out-reach it), change its
// person's password, or impersonate (a session whose grants are another
// user's, not bounded by the agent's own).
var agentRefusedOps = map[string]bool{
	"create-auth-me-token":         true,
	"change-auth-me-password":      true,
	"impersonate-user":             true,
	"authorize-oauth-client":       true,
	"start-auth-me-identity-link":  true,
	"unlink-auth-me-identity-link": true,
}

// agentCeiling reports whether a request is held to the agent ceiling: it
// authenticated with an agent token, or it arrived through an agent channel.
func agentCeiling(pr *storage.User, channel storage.AuditChannel) bool {
	return pr.Agent != nil || ceilingChannels[channel]
}

// agentChannelAPI is the channel name an agent token's allowlist uses for a
// direct API call, which carries no audit channel.
const agentChannelAPI = "api"

// agentChannelOmnibot is the channel an omnibot agent token is minted for:
// alone, never alongside another (#1166).
const agentChannelOmnibot = string(storage.AuditChannelOmnibot)

// requestChannel settles the channel a request arrived through. An MCP tool
// call made with an agent token minted for the omnibot channel alone is
// omnibot's; every other request keeps the channel its transport set. The
// credential decides, so no client obtains the channel by declaring a name.
func requestChannel(agent *storage.AgentCredential, channel storage.AuditChannel) storage.AuditChannel {
	if channel == storage.AuditChannelMCP && agent != nil && len(agent.Channels) == 1 && agent.Channels[0] == agentChannelOmnibot {
		return storage.AuditChannelOmnibot
	}
	return channel
}

// agentChannelAccepted reports whether an agent token minted for the listed
// channels is accepted on the request's channel. No list accepts any channel.
func agentChannelAccepted(allowed []string, channel storage.AuditChannel) bool {
	if len(allowed) == 0 {
		return true
	}
	name := string(channel)
	if name == "" {
		name = agentChannelAPI
	}
	for _, a := range allowed {
		if a == name {
			return true
		}
	}
	return false
}

// constrainPerms bounds a user's flattened permissions for the request:
// an agent token narrowed to roles holds only what those roles AND its person
// hold, and a request under the agent ceiling never holds reveal or use. The
// person's own grants are reloaded on every request, so the intersection is
// re-checked each time: a grant the person loses, the agent loses with it.
func constrainPerms(perms rbac.Set, idx rbac.RoleIndex, agent *storage.AgentCredential, ceiling bool) rbac.Set {
	if agent != nil && len(agent.Roles) > 0 {
		perms = idx.Flatten(agent.Roles).Within(perms)
	}
	if ceiling {
		perms = perms.Without(agentCeilingActions...)
	}
	return perms
}

// constrained reports whether the request's permissions are bounded by an agent
// token or the agent ceiling, so scopeFor gates the scope on them too.
func constrained(ctx context.Context) bool {
	pr, ok := userFrom(ctx)
	return ok && agentCeiling(pr, storage.AuditChannelOf(ctx))
}

// require is Huma operation middleware enforcing a capability. It runs after
// authn; a user whose flattened permissions do not allow the required
// permission is 403. The permission is given as its tokens, so a normal route
// declares require("location", "read") and an admin-sensitive one declares the
// third token, require("audit", "read", "admin"). Scope (which entities) is the
// gateway's job and lands when entities exist.
func (a *authenticator) require(tokens ...string) func(huma.Context, func(huma.Context)) {
	return func(ctx huma.Context, next func(huma.Context)) {
		// view-as read-only is enforced in authn (a method-based choke point over
		// every route, including the capability-less self-scoped ones), not here.
		if !a.allows(ctx.Context(), tokens...) {
			_ = huma.WriteErr(a.api, ctx, http.StatusForbidden, refusalFor(tokens...))
			return
		}
		next(ctx)
	}
}

// gated is the single registration helper for a capability-gated route. It takes
// the operation and the required permission tokens and returns the operation with
// three things set together so they can never drift: the authn+require middleware
// stack (unchanged enforcement), the "x-omniglass-permission" OpenAPI extension so
// the required permission is published per-operation in the generated spec, and a
// record in the permission catalog (a.perms) so the read side can report the full
// universe. Every gated route MUST register through gated(...); the authn-only
// self-scoped routes and the public routes do not, so they carry no stamp and no
// catalog entry (the invariant the spec-contract test asserts).
func (a *authenticator) gated(op huma.Operation, tokens ...string) huma.Operation {
	perm := strings.Join(tokens, ":")
	if a.perms != nil {
		a.perms[perm] = struct{}{}
	}
	if op.Extensions == nil {
		op.Extensions = map[string]any{}
	}
	op.Extensions["x-omniglass-permission"] = perm
	op = wholeInstallReach(op, tokens...)
	// authn then require, ahead of any operation-specific middleware the caller set.
	op.Middlewares = append(huma.Middlewares{a.authn, a.require(tokens...)}, op.Middlewares...)
	// A catalog row's {namespace}/{key} resolves after the gate (#1434).
	return a.catalogKeyed(op)
}

// gatedEither is gated for a route either of two permissions opens (#3200):
// the fleet alarm queue, which lists components' alarms to a component
// reader and systems' own alarms to a system reader, each row filtered by its
// own tier's scope in the Gateway. primary is stamped as the route's
// x-omniglass-permission, so every reader of that stamp is unchanged, and
// alternate as x-omniglass-alternate-permission; both enter the catalog.
func (a *authenticator) gatedEither(op huma.Operation, primary, alternate []string) huma.Operation {
	perm, alt := strings.Join(primary, ":"), strings.Join(alternate, ":")
	if a.perms != nil {
		a.perms[perm] = struct{}{}
		a.perms[alt] = struct{}{}
	}
	if op.Extensions == nil {
		op.Extensions = map[string]any{}
	}
	op.Extensions["x-omniglass-permission"] = perm
	op.Extensions["x-omniglass-alternate-permission"] = alt
	op = wholeInstallReach(wholeInstallReach(op, primary...), alternate...)
	op.Middlewares = append(huma.Middlewares{a.authn, a.requireEither(primary, alternate)}, op.Middlewares...)
	return a.catalogKeyed(op)
}

// requireEither admits a caller holding either permission. A side that changes a
// shared list counts only from a grant over everything, so a refusal names it.
func (a *authenticator) requireEither(primary, alternate []string) func(huma.Context, func(huma.Context)) {
	return func(ctx huma.Context, next func(huma.Context)) {
		if !a.allows(ctx.Context(), primary...) && !a.allows(ctx.Context(), alternate...) {
			refusal := refusalFor(primary...)
			if wholeInstallWrite(alternate...) {
				refusal = refusalFor(alternate...)
			}
			_ = huma.WriteErr(a.api, ctx, http.StatusForbidden, refusal)
			return
		}
		next(ctx)
	}
}

// platformTier is the cascade's least-specific owner kind, the install-wide level
// a write reaches only with platform:<action>.
const platformTier = "platform"

// wholeInstallReach adds the sentence every whole-install write's description
// carries, so the spec, the CLI help and the reference say what allows enforces.
// Any other permission leaves the operation as it is. A removal's own sentence
// stays last, where removes puts it.
func wholeInstallReach(op huma.Operation, tokens ...string) huma.Operation {
	if !wholeInstallWrite(tokens...) {
		return op
	}
	kind, _ := op.Extensions[removalExtension].(string)
	removal := removalSentence[removalKind(kind)]
	body := strings.TrimSpace(strings.TrimSuffix(op.Description, removal))
	op.Description = appendSentence(body, strings.Join(tokens, ":")+" counts only from a grant over the whole install.")
	if removal != "" {
		op.Description = appendSentence(op.Description, removal)
	}
	return op
}

// platformGated declares the SECOND permission a route needs when its write lands
// at the platform tier, the least-specific level of the cascade. The route keeps
// its own resource gate (gated(...) is what enforces admission); this adds
// platform:<action> to the permission catalog and publishes it on the operation
// as "x-omniglass-platform-permission", so the tier gate the handler enforces
// through requirePlatform / canPlatform is in the universe the roles view reports
// and in the spec, exactly like a primary gate. Wrap gated: platformGated(a.gated(op,
// "variable", "create"), "create").
func (a *authenticator) platformGated(op huma.Operation, action string) huma.Operation {
	perm := "platform:" + action
	if a.perms != nil {
		a.perms[perm] = struct{}{}
	}
	if op.Extensions == nil {
		op.Extensions = map[string]any{}
	}
	op.Extensions["x-omniglass-platform-permission"] = perm
	return wholeInstallReach(op, platformTier, action)
}

// allows reports whether the caller may use a permission, given as its tokens. It
// is the one check behind every gate: require and requireEither run it as
// middleware, and a handler asks it for a SECOND permission a route enforces only
// on some requests, because the middleware cannot see the body. Every such site
// pairs with a conditionalGated stamp, so the spec still publishes what the route
// enforces.
//
// A permission that changes something the whole install shares counts only from a
// grant over everything (ADR-4209, ADR-4229). The permission and the reach must
// come from the same grant: a grant over everything whose role lacks the
// permission does not lend its reach to a grant at one location that has it. For
// any other permission the reach is the Gateway's to check, row by row.
func (a *authenticator) allows(ctx context.Context, tokens ...string) bool {
	perms, ok := permsFrom(ctx)
	if !ok || !perms.Allows(tokens...) {
		return false
	}
	return !wholeInstallWrite(tokens...) || a.scopeFor(ctx, tokens[0], tokens[1], tokens[2:]...).All
}

// canPlatform reports whether the caller holds platform:<action> from a grant
// over the whole install, the authority a write at the platform tier needs on top
// of the resource permission. Full-fleet SCOPE alone does not imply it: a senior
// operator may hold an all-scoped grant over every entity without being able to
// change the one value that applies to the whole install. A read asks for the
// same reach here, which allows does not. Handlers that know the target tier from
// the request use requirePlatform; the Gateway takes this as a flag where only
// the stored row knows its tier (update and delete by id).
func (a *authenticator) canPlatform(ctx context.Context, action string) bool {
	return a.scopeFor(ctx, platformTier, action).All
}

// wholeInstallRefusal names the permission a change to the whole install is
// missing, and the grant it has to come from.
func wholeInstallRefusal(resource, action string) string {
	what := "the whole install"
	if sharedLists[resource] {
		what = "a shared list"
	}
	return "a change to " + what + " needs " + resource + ":" + action + " from a grant over the whole install"
}

// refusalFor is what a caller reads when allows says no at a route's gate.
func refusalFor(tokens ...string) string {
	if !wholeInstallWrite(tokens...) {
		return "forbidden"
	}
	return wholeInstallRefusal(tokens[0], tokens[1])
}

// requireAt is allows for a handler's second permission, as the 403 to return:
// the whole-install refusal for a permission held to that rule, else otherwise.
func (a *authenticator) requireAt(ctx context.Context, otherwise, resource, action string) error {
	switch {
	case a.allows(ctx, resource, action):
		return nil
	case wholeInstallWrite(resource, action):
		return huma.Error403Forbidden(wholeInstallRefusal(resource, action))
	}
	return huma.Error403Forbidden(otherwise)
}

// platformRowForbidden is the 403 for a refused change to a platform row of a
// resource (a variable, a secret), naming whichever right falls short. Nil when
// the Gateway refused for another reason.
func platformRowForbidden(err error, resource, action string) error {
	switch {
	case errors.Is(err, storage.ErrPlatformForbidden):
		return platformForbidden(action)
	case errors.Is(err, storage.ErrPlatformReach):
		return huma.Error403Forbidden(wholeInstallRefusal(resource, action))
	}
	return nil
}

// platformForbidden is the 403 for a caller canPlatform says no to.
func platformForbidden(action string) error {
	return huma.Error403Forbidden(wholeInstallRefusal(platformTier, action))
}

// readsPlatformFleetWide reports whether the caller holds platform:read across
// the whole install, the gate of the deployment-wide reads (GET
// /platform/capacity, the Platform health page). A location-scoped
// platform:read, which every viewer grant at a location carries, is not enough:
// what these reads show is about every location at once.
func (a *authenticator) readsPlatformFleetWide(ctx context.Context) bool {
	return a.canPlatform(ctx, "read")
}

// requirePlatform is the tier gate for a handler whose request already says the
// write lands at the platform tier: nil when canPlatform says yes, a 403 that
// says what is missing otherwise.
func (a *authenticator) requirePlatform(ctx context.Context, action string) error {
	if !a.canPlatform(ctx, action) {
		return platformForbidden(action)
	}
	return nil
}

// conditionalGated declares a SECOND permission a route enforces because of a
// reference the request carries, the way platformGated declares the one a
// platform-tier write enforces: a component create naming a system (ADR-0107),
// or a membership or slot-assignment route naming a component in its path, which
// always carries one (ADR-0510). The route keeps its own gate (gated(...) is
// what admits the request at all); this adds the conditional permission to the
// catalog so the roles view can report it, and publishes it on the operation as
// "x-omniglass-conditional-permission" so the spec stays a faithful map of what
// the route enforces rather than only of what it always enforces. The handler
// runs the check itself through allows(...), because the middleware cannot see
// the body the condition is about. Wrap gated: conditionalGated(a.gated(op,
// "component", "create"), "system", "update").
func (a *authenticator) conditionalGated(op huma.Operation, tokens ...string) huma.Operation {
	perm := strings.Join(tokens, ":")
	if a.perms != nil {
		a.perms[perm] = struct{}{}
	}
	if op.Extensions == nil {
		op.Extensions = map[string]any{}
	}
	op.Extensions["x-omniglass-conditional-permission"] = perm
	return wholeInstallReach(op, tokens...)
}

// registeredPerms returns the permission universe (every capability declared via
// gated()) as a sorted, deduped slice, for the roles view's held-vs-missing report.
func (a *authenticator) registeredPerms() []string {
	out := make([]string, 0, len(a.perms))
	for p := range a.perms {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// ownerReadFor is the caller's read scope on the tier a body-named owner sits
// at (location, system or component), the set a create uses to pick its
// refusal for an owner outside its create scope (#3040); the empty set for the
// platform tier, which names no row.
func (a *authenticator) ownerReadFor(ctx context.Context, ownerKind string) scope.Set {
	switch ownerKind {
	case "location", "system", "component":
		return a.scopeFor(ctx, ownerKind, "read")
	}
	return scope.Set{}
}

// scopeFor resolves visible_set(P, action) for a resource from the request
// user's grants and the cached role index. It is the API's half of the ABAC
// model: the gateway requires a resolved scope on every query, and this is where
// the handler composes it (cheap: cached grants plus the role map). An
// unauthenticated context or an index failure resolves to the empty scope, which
// admits nothing.
func (a *authenticator) scopeFor(ctx context.Context, resource, action string, tier ...string) scope.Set {
	pr, ok := userFrom(ctx)
	if !ok {
		return scope.Set{}
	}
	// An agent or a request under the agent ceiling (#1179) reaches only what
	// its bounded permissions allow: a reveal resolves to the empty scope, and
	// so does any action the agent's roles do not name, whatever its person may.
	// Within an allowed action the scope is the person's.
	if constrained(ctx) {
		if perms, ok := permsFrom(ctx); !ok || !perms.Allows(append([]string{resource, action}, tier...)...) {
			return scope.Set{}
		}
	}
	idx, err := a.roleIndex(ctx)
	if err != nil {
		return scope.Set{}
	}
	return scope.Resolve(scopeGrants(pr), idx, resource, action, tier...)
}

// scopeGrants is a person's grants as the scope resolver takes them. A move
// compares these alone, never an agent's narrower permissions: what the move
// leaves within reach is the person's, and lasts past the request.
func scopeGrants(pr *storage.User) []scope.Grant {
	grants := make([]scope.Grant, 0, len(pr.Grants))
	for _, g := range pr.Grants {
		sg := scope.Grant{Role: g.Role, ScopeKind: g.ScopeKind, ScopeOp: g.ScopeOp}
		if g.ScopeID != nil {
			sg.ScopeID = *g.ScopeID
		}
		grants = append(grants, sg)
	}
	return grants
}

func bearerToken(header string) (string, bool) {
	const prefix = "Bearer "
	if len(header) > len(prefix) && strings.EqualFold(header[:len(prefix)], prefix) {
		if tok := strings.TrimSpace(header[len(prefix):]); tok != "" {
			return tok, true
		}
	}
	return "", false
}

// sessionCookieLifetime is the absolute lifetime of a login session: the bearer
// credential and the cookie both expire after it, so a stolen session cookie is not
// valid forever. Fixed for this slice (a sliding idle timeout is a later refinement).
// A CLI/API token (omniglass token) has its own, much longer default (auth.DefaultTokenLifetime).
const sessionCookieLifetime = 12 * time.Hour

// sessionCookieName is the httpOnly cookie carrying a human's session bearer
// token; the SPA never reads it (it sends with credentials: 'include').
const sessionCookieName = "og-session"

// sessionCookieToken extracts the session token from a raw Cookie header.
func sessionCookieToken(cookieHeader string) (string, bool) {
	if cookieHeader == "" {
		return "", false
	}
	r := http.Request{Header: http.Header{"Cookie": {cookieHeader}}}
	c, err := r.Cookie(sessionCookieName)
	if err != nil || c.Value == "" {
		return "", false
	}
	return c.Value, true
}

func (a *authenticator) sessionCookie(token string) http.Cookie {
	return http.Cookie{
		Name: sessionCookieName, Value: token, Path: "/",
		HttpOnly: true, Secure: a.secureCookies, SameSite: http.SameSiteLaxMode,
		// The browser drops the cookie at the same absolute lifetime the server
		// bounds the credential to, so a closed session cannot linger client-side.
		MaxAge: int(sessionCookieLifetime.Seconds()),
	}
}

func (a *authenticator) clearedCookie() http.Cookie {
	return http.Cookie{
		Name: sessionCookieName, Value: "", Path: "/",
		HttpOnly: true, Secure: a.secureCookies, SameSite: http.SameSiteLaxMode, MaxAge: -1,
	}
}

// authStatusOutput is the body of GET /api/v1/auth/status: whether the system has
// an owner yet. Public, so the login screen can hide the bootstrap hint.
type authStatusOutput struct {
	Body struct {
		Bootstrapped bool     `json:"bootstrapped"`
		Lab          bool     `json:"lab" doc:"Whether this server is a lab started by omniglass lab run: disposable data and a well-known login, never a real deployment"`
		Presentation string   `json:"presentation,omitempty" enum:"lab,showcase" doc:"How a lab's console renders: lab shows the lab banner and the simulator surfaces, showcase hides them. Present only on a lab, never on a real deployment"`
		SSOProviders []string `json:"sso_providers" nullable:"false" doc:"The identity providers a person may sign in through, by the name /auth/oidc/start/{provider} takes; empty when single sign-on is not configured"`
		GuestEnabled bool     `json:"guest_enabled" doc:"Whether guest sign-in is on (the auth setting guest_enabled): the sign-in page offers Sign in as guest, which POST /auth/guest answers with a read-only session"`
	}
}

func (a *authenticator) statusHandler(ctx context.Context, _ *struct{}) (*authStatusOutput, error) {
	exists, err := a.gw.AnyPerson(ctx)
	if err != nil {
		return nil, huma.Error500InternalServerError("status")
	}
	out := &authStatusOutput{}
	out.Body.Bootstrapped = exists
	out.Body.Lab = a.lab
	if a.lab {
		out.Body.Presentation = a.presentation
		if out.Body.Presentation == "" {
			out.Body.Presentation = "lab"
		}
	}
	guest, err := a.gw.GuestEnabled(ctx)
	if err != nil {
		return nil, huma.Error500InternalServerError("status")
	}
	out.Body.GuestEnabled = guest
	providers, err := a.gw.SSOProviders(ctx)
	if err != nil {
		return nil, huma.Error500InternalServerError("status")
	}
	out.Body.SSOProviders = append([]string{}, providers...)
	return out, nil
}

// loginInput is the body of POST /api/v1/auth/login.
type loginInput struct {
	Body struct {
		Username string `json:"username" doc:"The sign-in username"`
		Password string `json:"password" doc:"The account password; exchanged for a session cookie, never stored"`
	}
}

// sessionOutput sets (or clears) the session cookie. No body: the SPA reads the
// user from /auth/me after a successful login.
type sessionOutput struct {
	SetCookie http.Cookie `header:"Set-Cookie"`
}

// loginHandler verifies a username and password, mints a session bearer token,
// and returns it as the httpOnly session cookie. A bad credential is a flat 401
// that does not say which of user / password was wrong.
func (a *authenticator) loginHandler(ctx context.Context, in *loginInput) (*sessionOutput, error) {
	pr, err := a.gw.AuthenticatePassword(ctx, in.Body.Username, in.Body.Password)
	switch {
	case errors.Is(err, storage.ErrBadCredentials):
		// A wrong password on a REAL account is audited (attributed to that
		// user), a brute-force signal; an unknown username returns a nil
		// user and is not audited, so scanning cannot flood the log. Best
		// effort: the login already failed, so an audit error does not change it.
		if pr != nil {
			_ = a.gw.WriteAuthEvent(ctx, pr.ID, "login_failed")
		}
		return nil, huma.Error401Unauthorized("invalid username or password")
	case errors.Is(err, storage.ErrAccountLocked):
		// Too many failed attempts: the account is in its lockout window. Return the
		// SAME generic 401 as a bad credential so the lock is not an enumeration
		// oracle; only the audit (attributed to the locked user) records it.
		if pr != nil {
			_ = a.gw.WriteAuthEvent(ctx, pr.ID, "login_locked")
		}
		return nil, huma.Error401Unauthorized("invalid username or password")
	case errors.Is(err, storage.ErrAccountDisabled):
		// The password was correct but the account is disabled. A distinct 403 (not
		// the generic 401) so the sign-in screen can explain it; only reachable with
		// the right password, so it discloses nothing to an attacker without it. The
		// denied attempt is audited (attributed to the disabled user).
		if pr != nil {
			_ = a.gw.WriteAuthEvent(ctx, pr.ID, "login_denied")
		}
		return nil, huma.Error403Forbidden("account disabled")
	case err != nil:
		return nil, huma.Error500InternalServerError("login failed")
	}
	token, hash, prefix, err := auth.NewBearerToken()
	if err != nil {
		return nil, huma.Error500InternalServerError("login failed")
	}
	expiresAt := time.Now().Add(sessionCookieLifetime)
	ua, ip := clientMetaFrom(ctx)
	if _, err := a.gw.IssueBearerCredential(ctx, storage.BearerIssue{
		Username: pr.Person.Username, SecretHash: hash, Prefix: prefix, Purpose: "session",
		ExpiresAt: &expiresAt, UserAgent: ua, ClientIP: ip,
	}); err != nil {
		return nil, huma.Error500InternalServerError("login failed")
	}
	if err := a.gw.WriteAuthEvent(ctx, pr.ID, "login"); err != nil {
		return nil, huma.Error500InternalServerError("login failed")
	}
	return &sessionOutput{SetCookie: a.sessionCookie(token)}, nil
}

// guestSignInOutput sets the guest's new session cookie and carries the same
// token for a client with no cookie jar.
type guestSignInOutput struct {
	SetCookie http.Cookie `header:"Set-Cookie"`
	Body      struct {
		Token     string    `json:"token" doc:"The guest session's bearer token, the same the cookie carries: send it as Authorization: Bearer on a client with no cookie jar"`
		ExpiresAt time.Time `json:"expires_at" doc:"When the session ends"`
	}
}

// guestSignInHandler starts a session of its own for the platform guest
// (#3226): only while guest sign-in is on, and only for a guest-only person,
// so it never hands a visitor more than reads. Off, or with no guest, it is
// the same 404 either way.
func (a *authenticator) guestSignInHandler(ctx context.Context, _ *struct{}) (*guestSignInOutput, error) {
	_, ip := clientMetaFrom(ctx)
	if ok, wait := a.guest.Admit(ip, time.Now()); !ok {
		return nil, tooManyErr(wait)
	}
	on, err := a.gw.GuestEnabled(ctx)
	if err != nil {
		return nil, huma.Error500InternalServerError("guest sign-in failed")
	}
	if !on {
		return nil, huma.Error404NotFound("guest sign-in is off")
	}
	g, err := a.gw.PlatformGuest(ctx)
	if errors.Is(err, storage.ErrGuestUnavailable) {
		return nil, huma.Error404NotFound("guest sign-in is off")
	}
	if err != nil {
		return nil, huma.Error500InternalServerError("guest sign-in failed")
	}
	token, hash, prefix, err := auth.NewBearerToken()
	if err != nil {
		return nil, huma.Error500InternalServerError("guest sign-in failed")
	}
	expiresAt := time.Now().Add(sessionCookieLifetime)
	ua, ip := clientMetaFrom(ctx)
	if _, err := a.gw.IssueBearerCredential(ctx, storage.BearerIssue{
		Username: g.Person.Username, SecretHash: hash, Prefix: prefix, Purpose: "session",
		ExpiresAt: &expiresAt, UserAgent: ua, ClientIP: ip,
	}); err != nil {
		return nil, huma.Error500InternalServerError("guest sign-in failed")
	}
	if err := a.gw.WriteAuthEvent(ctx, g.ID, "login"); err != nil {
		return nil, huma.Error500InternalServerError("guest sign-in failed")
	}
	if err := a.gw.TrimSessions(ctx, g.ID, a.guest.sessions); err != nil {
		return nil, huma.Error500InternalServerError("guest sign-in failed")
	}
	out := &guestSignInOutput{SetCookie: a.sessionCookie(token)}
	out.Body.Token, out.Body.ExpiresAt = token, expiresAt
	return out, nil
}

// logoutInput reads the session cookie so the token can be revoked, and the
// bearer, which names the View as or Act as session the page was in.
type logoutInput struct {
	Cookie        string `header:"Cookie"`
	Authorization string `header:"Authorization" hidden:"true"`
}

// logoutHandler revokes the session token (if a valid one is presented) and
// clears the cookie, and ends the View as and Act as sessions the person
// started: the one the bearer names, and with the session every one of theirs.
// Public: signing out of an already-invalid session succeeds. When the server
// cannot end them it says so and keeps the cookie, so the person can try again.
func (a *authenticator) logoutHandler(ctx context.Context, in *logoutInput) (*sessionOutput, error) {
	if tok, ok := bearerToken(in.Authorization); ok {
		if err := a.gw.EndImpersonationByToken(ctx, auth.HashToken(tok)); err != nil {
			return nil, huma.Error500InternalServerError("sign out")
		}
	}
	if tok, ok := sessionCookieToken(in.Cookie); ok {
		hash := auth.HashToken(tok)
		// Resolve the user before revoking so the logout is attributed; a
		// best-effort audit (logout must clear the cookie regardless).
		if pr, err := a.gw.AuthenticateBearer(ctx, hash); err == nil {
			_ = a.gw.WriteAuthEvent(ctx, pr.ID, "logout")
		}
		if err := a.gw.RevokeBearer(ctx, hash); err != nil {
			return nil, huma.Error500InternalServerError("sign out")
		}
	}
	return &sessionOutput{SetCookie: a.clearedCookie()}, nil
}

// meOutput is the body of GET /api/v1/auth/me: the resolved user, its
// flattened permissions (a UI hint and the fast-reject set), and its grants.
type meOutput struct {
	Body struct {
		User struct {
			ID   string `json:"id"`
			Kind string `json:"kind"`
		} `json:"user"`
		Person      *personBody  `json:"person,omitempty"`
		Machine     *machineBody `json:"machine,omitempty"`
		Permissions []string     `json:"permissions"`
		// FleetPermissions narrows Permissions to the grants over the whole
		// fleet: what the caller may write to fleet-wide config (an event rule,
		// whose selector reaches every component), which a grant bounded to a
		// location or system never reaches.
		FleetPermissions []string    `json:"fleet_permissions" doc:"The permissions the caller holds on an all-scope grant, flattened like permissions. Writing fleet-wide config (an event rule) needs its permission here; a grant bounded to a location or system does not reach it. A UI hint; the server is the authority."`
		Grants           []grantBody `json:"grants"`
		ReadOnly         bool        `json:"read_only" doc:"True when this session can change nothing, its own profile, password, avatar and tokens included: a guest sign-in, or a View as session. False for Act as. The console greys every button that would change something then. A UI hint; the server refuses each write itself."`
		Agent            string      `json:"agent,omitempty" doc:"Set when the request authenticated with an agent token: the agent acting on this user's behalf. Permissions and fleet_permissions are then the agent's, bounded by its roles and the agent ceiling."`
	}
}

type personBody struct {
	Username           string `json:"username"`
	Email              string `json:"email,omitempty"`
	Label              string `json:"label,omitempty"`
	MustChangePassword bool   `json:"must_change_password,omitempty" doc:"True when an admin reset the password and the user must change it before doing anything else; the console gates every route to the change-password form until it clears."`
	HasAvatar          bool   `json:"has_avatar,omitempty" doc:"True when the user has a profile picture; fetch it from the avatar endpoint."`
}

// machineBody is a machine user's profile on the wire. `name` is its
// identifier, the username analogue for kind=machine and unique like one
// (#563); it was called `label` for as long as the column was, three lines from
// the person body's label, which made two different concepts read as one.
type machineBody struct {
	Name string `json:"name" doc:"The machine user's identifier, unique across machine users"`
}

type grantBody struct {
	ID         string `json:"id,omitempty"`
	Role       string `json:"role"`
	ScopeKind  string `json:"scope_kind"`
	ScopeID    string `json:"scope_id,omitempty"`
	ScopeOp    string `json:"scope_op,omitempty" enum:"subtree,subtree_excl_root,self" doc:"How the scope root matches the tree: subtree (root + descendants), subtree_excl_root (descendants only for update/delete, root kept for read/create), or self (the root row only). Empty means subtree. Moot for the all scope."`
	GroupID    string `json:"group_id,omitempty" doc:"Set when this grant is inherited from a group the user belongs to (the group's id); absent for a direct grant, which is the only kind revocable from the user."`
	Group      string `json:"group,omitempty" doc:"The source group's name, the identifier /user-groups/{group} takes; present when the grant is inherited."`
	GroupLabel string `json:"group_label,omitempty" doc:"The source group's friendly label, present when the grant is inherited and the group has one."`
}

func (a *authenticator) meHandler(ctx context.Context, _ *struct{}) (*meOutput, error) {
	pr, ok := userFrom(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("unauthenticated")
	}
	perms, _ := permsFrom(ctx)

	out := &meOutput{}
	out.Body.User.ID = pr.ID
	out.Body.User.Kind = pr.Kind
	if pr.Person != nil {
		out.Body.Person = &personBody{
			Username:           pr.Person.Username,
			Email:              pr.Person.Email,
			Label:              pr.Person.Label,
			MustChangePassword: pr.Person.MustChangePassword,
			HasAvatar:          pr.Person.HasAvatar,
		}
	}
	if pr.Machine != nil {
		out.Body.Machine = &machineBody{Name: pr.Machine.Name}
	}
	out.Body.Permissions = perms.Strings()
	// The same two tests authn applies before it refuses a session's writes: a
	// view-as session, or a guest signed in as itself.
	mode := impersonationMode(ctx)
	out.Body.ReadOnly = mode == "view_as" || (mode == "" && rbac.GuestOnly(grantRoles(pr)))
	idx, err := a.roleIndex(ctx)
	if err != nil {
		return nil, huma.Error500InternalServerError("resolve roles")
	}
	var fleetRoles []string
	for _, g := range pr.Grants {
		if g.ScopeKind == "all" {
			fleetRoles = append(fleetRoles, g.Role)
		}
	}
	out.Body.FleetPermissions = constrainPerms(idx.Flatten(fleetRoles), idx, pr.Agent, agentCeiling(pr, storage.AuditChannelOf(ctx))).Strings()
	if pr.Agent != nil {
		out.Body.Agent = pr.Agent.Name
	}
	out.Body.Grants = make([]grantBody, 0, len(pr.Grants))
	for i := range pr.Grants {
		out.Body.Grants = append(out.Body.Grants, toGrantBody(&pr.Grants[i]))
	}
	return out, nil
}

// updateMeInput is the body of PATCH /api/v1/auth/me. Only the label is
// self-editable; email is set by an administrator (a later slice), so it is not
// on the self-service patch. The field is optional (a pointer): absent leaves it
// unchanged, a provided empty string clears it.
type updateMeInput struct {
	Body struct {
		Label *string `json:"label,omitempty" maxLength:"200" doc:"Your label; empty clears it"`
	}
}

// profileOutput is the updated human profile returned by PATCH /auth/me.
type profileOutput struct {
	Body personBody
}

// updateMeHandler updates the caller's own profile. Self-scoped: it edits the
// user resolved from the session, never another. Authentication is the only
// gate (in the ungated allow-list, like GET /auth/me). Email is deliberately not
// self-editable here; only the label moves.
func (a *authenticator) updateMeHandler(ctx context.Context, in *updateMeInput) (*profileOutput, error) {
	pr, ok := userFrom(ctx)
	if !ok || pr.Person == nil {
		return nil, huma.Error401Unauthorized("unauthenticated")
	}
	patch := storage.PersonProfilePatch{Label: in.Body.Label}
	if err := a.gw.UpdatePersonProfile(ctx, pr.ID, patch); err != nil {
		return nil, huma.Error500InternalServerError("update profile")
	}
	// Return the merged result: exactly what was written (the session profile plus
	// the applied field), so the client need not re-read.
	h := *pr.Person
	if in.Body.Label != nil {
		h.Label = *in.Body.Label
	}
	return &profileOutput{Body: personBody{Username: h.Username, Email: h.Email, Label: h.Label}}, nil
}

// changePasswordInput is the body of POST /api/v1/auth/me:changePassword. The new
// password has a minimum length; the current password is verified in the handler.
type changePasswordInput struct {
	Body struct {
		CurrentPassword string `json:"current_password" doc:"Your current password"`
		NewPassword     string `json:"new_password" minLength:"12" maxLength:"256" doc:"The new password (at least 12 characters, not a common password, not containing the username)"`
	}
}

// changePasswordHandler verifies the caller's current password and sets a new one.
// Self-scoped and authn-only. A wrong current password is a 403 (the request is
// authenticated, but not permitted to rotate without the current secret). Changing
// the password signs out the caller's OTHER sessions and tokens (every bearer except
// the one making this request), so a changed password takes effect everywhere at once.
func (a *authenticator) changePasswordHandler(ctx context.Context, in *changePasswordInput) (*struct{}, error) {
	pr, ok := userFrom(ctx)
	if !ok || pr.Person == nil {
		return nil, huma.Error401Unauthorized("unauthenticated")
	}
	if _, err := a.gw.AuthenticatePassword(ctx, pr.Person.Username, in.Body.CurrentPassword); err != nil {
		if errors.Is(err, storage.ErrBadCredentials) {
			return nil, huma.Error403Forbidden("current password is incorrect")
		}
		return nil, huma.Error500InternalServerError("change password")
	}
	if err := mapPasswordErr(auth.ValidatePassword(in.Body.NewPassword, pr.Person.Username)); err != nil {
		return nil, err
	}
	encoded, err := auth.HashPassword(in.Body.NewPassword)
	if err != nil {
		return nil, huma.Error500InternalServerError("change password")
	}
	if _, err := a.gw.SetPassword(ctx, pr.Person.Username, encoded); err != nil {
		return nil, huma.Error500InternalServerError("change password")
	}
	// Force logout of the caller's other SESSIONS, keeping the current one so the change
	// does not sign the caller out of the session they just used. Tokens are left intact:
	// a token is its own bearer secret, not tied to the password (issue #194).
	keep := [][]byte{}
	if h, ok := sessionHashFrom(ctx); ok {
		keep = append(keep, h)
	}
	if _, err := a.gw.RevokeBearersByPurposeExcept(ctx, actorID(ctx), pr.ID, "session", keep); err != nil {
		return nil, huma.Error500InternalServerError("change password")
	}
	return nil, nil
}

// sessionBody is one of the caller's own bearer credentials in the self-service
// session list. It carries only non-secret metadata: the secret hash is never
// returned. Kind is the credential's purpose: a web-login "session" or a CLI/API
// "token"; both now carry an expiry, so the discriminator is the stored purpose, not
// whether expires_at is set. Current marks the credential that authenticated this very
// request, so the console can mark it and read its revoke as a sign-out.
type sessionBody struct {
	ID            string   `json:"id"`
	Kind          string   `json:"kind" enum:"session,token" doc:"session for a web login, token for a CLI/API credential (omniglass token)"`
	Prefix        string   `json:"prefix" doc:"The non-secret ogp locator, so a credential is recognizable without exposing the token"`
	Description   string   `json:"description,omitempty" doc:"What a token is for (a token carries a description; a session does not)"`
	UserAgent     string   `json:"user_agent,omitempty" doc:"The User-Agent that created the credential, so the console can show a device label"`
	ClientIP      string   `json:"client_ip,omitempty" doc:"The IP address the credential was created from"`
	CreatedAt     string   `json:"created_at" doc:"When the credential was issued (RFC 3339)"`
	LastUsedAt    *string  `json:"last_used_at,omitempty" doc:"When the credential last authenticated a request (RFC 3339), throttled to the minute"`
	ExpiresAt     *string  `json:"expires_at,omitempty" doc:"When the credential expires (RFC 3339); every credential is now time-bounded"`
	Current       bool     `json:"current" doc:"True for the credential that authenticated this request; revoking it signs out the current session"`
	Agent         string   `json:"agent,omitempty" doc:"Set on an agent token: the agent acting on the person's behalf"`
	AgentRoles    []string `json:"agent_roles,omitempty" doc:"An agent token's own roles, intersected with its person's on every request"`
	AgentChannels []string `json:"agent_channels,omitempty" doc:"The channels an agent token is accepted on"`
	OAuthClient   string   `json:"oauth_client,omitempty" doc:"Set on a token an OAuth client signed in for: the client's registered name"`
}

// listMeSessionsOutput is the body of GET /api/v1/auth/me/sessions.
type listMeSessionsOutput struct {
	Body struct {
		Sessions []sessionBody `json:"sessions"`
	}
}

// toSessionBodies renders stored bearer credentials as the session wire shape,
// newest first, never leaking the secret. The kind is the stored purpose (a web-login
// "session" or a CLI/API "token"); both now carry an expiry, so a legacy row with no
// purpose falls back to its expiry shape. Shared by the self-service list and the admin
// per-user list, so both expose the same shape.
func toSessionBodies(creds []storage.BearerCredential) []sessionBody {
	out := make([]sessionBody, 0, len(creds))
	for _, c := range creds {
		// The kind is the stored purpose (session vs token); a legacy row with no
		// purpose falls back to its expiry shape (a session had one, a token did not).
		kind := c.Purpose
		if kind == "" {
			kind = "token"
			if c.ExpiresAt != nil {
				kind = "session"
			}
		}
		s := sessionBody{
			ID:            c.ID,
			Kind:          kind,
			Prefix:        c.Prefix,
			Description:   c.Description,
			UserAgent:     c.UserAgent,
			ClientIP:      c.ClientIP,
			CreatedAt:     c.CreatedAt.Format(time.RFC3339),
			Current:       c.Current,
			Agent:         c.Agent,
			AgentRoles:    c.AgentRoles,
			AgentChannels: c.AgentChannels,
			OAuthClient:   c.OAuthClient,
		}
		if c.LastUsedAt != nil {
			lu := c.LastUsedAt.Format(time.RFC3339)
			s.LastUsedAt = &lu
		}
		if c.ExpiresAt != nil {
			exp := c.ExpiresAt.Format(time.RFC3339)
			s.ExpiresAt = &exp
		}
		out = append(out, s)
	}
	return out
}

// listMeSessionsHandler returns the caller's own active bearer credentials (login
// sessions and API tokens) with their non-secret metadata, newest first. Self-scoped
// and authn-only: it lists only the user resolved from the request, never
// another. The current credential is flagged so the console can mark it.
func (a *authenticator) listMeSessionsHandler(ctx context.Context, _ *struct{}) (*listMeSessionsOutput, error) {
	pr, ok := userFrom(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("unauthenticated")
	}
	currentHash, _ := sessionHashFrom(ctx)
	creds, err := a.gw.ListBearerCredentials(ctx, pr.ID, currentHash)
	if err != nil {
		return nil, huma.Error500InternalServerError("list sessions")
	}
	// Every visitor to a public lab is the one guest user (#3226): its list
	// would show each visitor every other one's address and browser, so a
	// guest-only user sees its own session alone.
	if rbac.GuestOnly(grantRoles(pr)) {
		own := creds[:0]
		for _, c := range creds {
			if c.Current {
				own = append(own, c)
			}
		}
		creds = own
	}
	out := &listMeSessionsOutput{}
	out.Body.Sessions = toSessionBodies(creds)
	return out, nil
}

// revokeMeSessionInput is the path input of POST /auth/me/sessions/{id}:revoke.
type revokeMeSessionInput struct {
	ID string `path:"id" doc:"The credential id to revoke (from the session list)"`
}

// revokeMeSessionHandler revokes one of the caller's own bearer credentials by id.
// Self-scoped and authn-only: the revoke is bounded to the caller's user, so a
// credential id that is not theirs (or does not exist) is a non-disclosing 404, never
// a cross-user revoke. Revoking the current credential is permitted (it is a
// logout of this session).
func (a *authenticator) revokeMeSessionHandler(ctx context.Context, in *revokeMeSessionInput) (*struct{}, error) {
	pr, ok := userFrom(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("unauthenticated")
	}
	revoked, err := a.gw.RevokeBearerByID(ctx, actorID(ctx), pr.ID, in.ID)
	if err != nil {
		return nil, huma.Error500InternalServerError("revoke session")
	}
	if !revoked {
		return nil, huma.Error404NotFound("no such session")
	}
	return nil, nil
}

// revokeAllMeSessionsInput is the body of POST /auth/me/sessions:revokeAll: which of
// the caller's own credentials to end, all sessions or all tokens.
type revokeAllMeSessionsInput struct {
	Body struct {
		Purpose string `json:"purpose" enum:"session,token" doc:"Which of your own credentials to revoke: all your web-login sessions, or all your CLI/API tokens"`
	}
}

// revokeAllMeSessionsOutput reports how many of the caller's credentials were revoked.
type revokeAllMeSessionsOutput struct {
	Body struct {
		Revoked int `json:"revoked" doc:"How many credentials were revoked"`
	}
}

// revokeAllMeSessionsHandler bulk-revokes all of the caller's own sessions or all its
// tokens by purpose. Self-scoped and authn-only: it always keeps the credential that
// authenticated this request (whatever its purpose), so a user ending all their sessions
// or tokens is never signed out of the one they are on. Tokens and sessions never cross.
func (a *authenticator) revokeAllMeSessionsHandler(ctx context.Context, in *revokeAllMeSessionsInput) (*revokeAllMeSessionsOutput, error) {
	pr, ok := userFrom(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("unauthenticated")
	}
	keep := [][]byte{}
	if h, ok := sessionHashFrom(ctx); ok {
		keep = append(keep, h)
	}
	n, err := a.gw.RevokeBearersByPurposeExcept(ctx, actorID(ctx), pr.ID, in.Body.Purpose, keep)
	if err != nil {
		return nil, huma.Error500InternalServerError("revoke sessions")
	}
	out := &revokeAllMeSessionsOutput{}
	out.Body.Revoked = n
	return out, nil
}

// createMeTokenInput is the body of POST /auth/me/tokens: mint the caller its own API
// token. The description is required (a token must say what it is for); the ttl is
// optional (default 90 days, hard-capped at 365 by validation).
type createMeTokenInput struct {
	Body struct {
		Description string   `json:"description" minLength:"1" maxLength:"200" doc:"What the token is for (required)"`
		TTLDays     int      `json:"ttl_days,omitempty" minimum:"1" maximum:"365" doc:"Days until the token expires (default 90, maximum 365; required for an agent token)"`
		Agent       string   `json:"agent,omitempty" maxLength:"100" pattern:"^[A-Za-z0-9][A-Za-z0-9 ._-]*$" doc:"Mint an agent token: the name of the agent that will act on your behalf. Every row it writes is marked with this name; it can never reveal or use a credential, mint a token, change your password, or impersonate."`
		Roles       []string `json:"roles,omitempty" maxItems:"20" doc:"An agent token's own roles: it holds only what these roles AND you hold, re-checked on every request. Each must be a role you cover. Omit for your own grants, still under the agent ceiling."`
		Channels    []string `json:"channels,omitempty" maxItems:"3" uniqueItems:"true" enum:"api,mcp,omnibot" doc:"The channels an agent token is accepted on: api (direct calls), mcp (the MCP server), or omnibot alone (the built-in assistant, which reaches the MCP server and audits as omnibot). Omit to accept api and mcp."`
	}
}

// createMeTokenOutput returns the newly minted token ONCE, plus its non-secret metadata.
type createMeTokenOutput struct {
	Body struct {
		Token       string   `json:"token" doc:"The bearer token, shown once. Store it now: it cannot be retrieved again."`
		Prefix      string   `json:"prefix" doc:"The non-secret ogp locator for the new token"`
		Description string   `json:"description" doc:"What the token is for"`
		ExpiresAt   string   `json:"expires_at" doc:"When the token expires (RFC 3339)"`
		Agent       string   `json:"agent,omitempty" doc:"The agent the token was minted for, when it is an agent token"`
		Roles       []string `json:"roles,omitempty" doc:"The agent token's own roles, when narrowed"`
		Channels    []string `json:"channels,omitempty" doc:"The channels the agent token is accepted on, when restricted"`
	}
}

// validateAgentMint checks an agent token's request before it is minted
// (#1179): expiry is explicit, roles and channels belong to an agent token only,
// and every role is one that exists and the minting caller covers, so the
// token's own roles never name more than its person could grant.
func (a *authenticator) validateAgentMint(ctx context.Context, in *createMeTokenInput) error {
	b := in.Body
	if b.Agent == "" {
		if len(b.Roles) > 0 || len(b.Channels) > 0 {
			return huma.Error422UnprocessableEntity("roles and channels bound an agent token; name the agent")
		}
		return nil
	}
	if b.TTLDays == 0 {
		return huma.Error422UnprocessableEntity("an agent token needs an explicit ttl_days")
	}
	if len(b.Channels) > 1 && slices.Contains(b.Channels, agentChannelOmnibot) {
		return huma.Error422UnprocessableEntity("an omnibot token is minted for the omnibot channel alone")
	}
	if slices.Contains(b.Channels, agentChannelOmnibot) && b.Agent != agentChannelOmnibot {
		return huma.Error422UnprocessableEntity("the omnibot channel is minted for the omnibot agent alone")
	}
	if b.Agent == agentChannelOmnibot && b.TTLDays > 1 {
		return huma.Error422UnprocessableEntity("an omnibot token lasts one day at most")
	}
	if len(b.Roles) == 0 {
		return nil
	}
	idx, err := a.roleIndex(ctx)
	if err != nil {
		return huma.Error500InternalServerError("create token")
	}
	perms, _ := permsFrom(ctx)
	for _, r := range b.Roles {
		if _, ok := idx[r]; !ok {
			return huma.Error422UnprocessableEntity("unknown role: " + r)
		}
		if !perms.Covers(idx.Flatten([]string{r})) {
			return huma.Error403Forbidden("the agent's role " + r + " grants a capability you do not hold")
		}
	}
	return nil
}

// createMeTokenHandler mints an API token for the caller and returns its secret once.
// Authn-only and self-scoped: it always issues for the user resolved from the
// session, never another. The token is a bounded 'token' credential stamped with the
// caller's description and the device/address that created it.
func (a *authenticator) createMeTokenHandler(ctx context.Context, in *createMeTokenInput) (*createMeTokenOutput, error) {
	pr, ok := userFrom(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("unauthenticated")
	}
	if pr.Person == nil {
		return nil, huma.Error422UnprocessableEntity("only people can mint API tokens")
	}
	if err := a.validateAgentMint(ctx, in); err != nil {
		return nil, err
	}
	// A session through an identity link whose provider issued no refresh
	// token is never re-checked, so it mints nothing that would outlive it
	// (ADR-2361 point 9). One that is re-checked mints a token through the
	// same link, so the re-check that revokes the link revokes it too.
	viaLink := ""
	if pr.ViaLink != nil {
		if !pr.ViaLink.Refreshable {
			return nil, huma.Error403Forbidden("your identity provider issued no refresh token, so nothing would re-check an API token minted from this sign-in; sign in with a password, or ask an administrator to enable offline_access at the provider")
		}
		viaLink = pr.ViaLink.ID
	}
	ttl := auth.DefaultTokenLifetime
	if in.Body.TTLDays > 0 {
		ttl = time.Duration(in.Body.TTLDays) * 24 * time.Hour
	}
	token, hash, prefix, err := auth.NewBearerToken()
	if err != nil {
		return nil, huma.Error500InternalServerError("create token")
	}
	expiresAt := time.Now().Add(ttl)
	ua, ip := clientMetaFrom(ctx)
	issued, err := a.gw.IssueBearerCredential(ctx, storage.BearerIssue{
		ActorID: actorID(ctx), Username: pr.Person.Username, SecretHash: hash, Prefix: prefix, Purpose: "token",
		ExpiresAt: &expiresAt, Description: in.Body.Description, UserAgent: ua, ClientIP: ip,
		Agent: in.Body.Agent, AgentRoles: in.Body.Roles, AgentChannels: in.Body.Channels, ViaLink: viaLink,
	})
	if err != nil || !issued {
		return nil, huma.Error500InternalServerError("create token")
	}
	out := &createMeTokenOutput{}
	out.Body.Token = token
	out.Body.Prefix = prefix
	out.Body.Description = in.Body.Description
	out.Body.ExpiresAt = expiresAt.Format(time.RFC3339)
	out.Body.Agent = in.Body.Agent
	out.Body.Roles = in.Body.Roles
	out.Body.Channels = in.Body.Channels
	return out, nil
}

// setAvatarMeInput is the body of POST /api/v1/auth/me:setAvatar: the image to
// use as the caller's own profile picture, base64-encoded.
type setAvatarMeInput struct {
	Body struct {
		ImageBase64 string `json:"image_base64" doc:"The image (JPEG, PNG, or WebP), base64-encoded; normalized server-side to a 256x256 JPEG"`
	}
}

// setMeAvatarHandler sets the caller's own profile picture. Self-scoped and
// authn-only: it writes the user resolved from the session, never another. A
// bad or oversize image is a 422 (from normalizeAvatar).
func (a *authenticator) setMeAvatarHandler(ctx context.Context, in *setAvatarMeInput) (*struct{}, error) {
	pr, ok := userFrom(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("unauthenticated")
	}
	if pr.Person == nil {
		return nil, huma.Error422UnprocessableEntity("only people have a profile picture")
	}
	b64, err := normalizeAvatar(in.Body.ImageBase64)
	if err != nil {
		return nil, err
	}
	if err := a.gw.SetOwnAvatar(ctx, pr.ID, b64); err != nil {
		return nil, huma.Error500InternalServerError("set avatar")
	}
	return nil, nil
}

// removeMeAvatarHandler clears the caller's own profile picture. Self-scoped and
// authn-only; clearing an absent picture is a no-op.
func (a *authenticator) removeMeAvatarHandler(ctx context.Context, _ *struct{}) (*struct{}, error) {
	pr, ok := userFrom(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("unauthenticated")
	}
	if pr.Person == nil {
		return nil, huma.Error422UnprocessableEntity("only people have a profile picture")
	}
	if err := a.gw.ClearOwnAvatar(ctx, pr.ID); err != nil {
		return nil, huma.Error500InternalServerError("remove avatar")
	}
	return nil, nil
}

// meAvatarHandler returns the caller's own profile picture as base64. Self-scoped
// and authn-only: it reads the user resolved from the session, never another.
// No picture is a 404 (not an empty 200).
func (a *authenticator) meAvatarHandler(ctx context.Context, _ *struct{}) (*avatarOutput, error) {
	pr, ok := userFrom(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("unauthenticated")
	}
	if pr.Person == nil {
		return nil, huma.Error422UnprocessableEntity("only people have a profile picture")
	}
	b64, has, err := a.gw.GetPersonAvatar(ctx, pr.ID)
	if err != nil {
		return nil, huma.Error500InternalServerError("get avatar")
	}
	if !has {
		return nil, huma.Error404NotFound("no profile picture")
	}
	out := &avatarOutput{}
	out.Body.ImageBase64 = b64
	return out, nil
}

// mapPasswordErr translates the auth password-policy sentinels into a 422 with a
// specific message, or nil when the password is acceptable. Shared by the create and
// change-password handlers so both enforce the same policy the same way.
func mapPasswordErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, auth.ErrPasswordTooShort):
		return huma.Error422UnprocessableEntity(fmt.Sprintf("password must be at least %d characters", auth.MinPasswordLength))
	case errors.Is(err, auth.ErrPasswordTooLong):
		return huma.Error422UnprocessableEntity(fmt.Sprintf("password must be at most %d characters", auth.MaxPasswordLength))
	case errors.Is(err, auth.ErrPasswordCommon):
		return huma.Error422UnprocessableEntity("password is too common; choose a less predictable one")
	case errors.Is(err, auth.ErrPasswordContainsIdentifier):
		return huma.Error422UnprocessableEntity("password must not contain the username")
	default:
		return huma.Error422UnprocessableEntity("password does not meet the policy")
	}
}

// rolesOutput is the body of GET /api/v1/roles.
type rolesOutput struct {
	Body struct {
		// PermissionUniverse is every capability the route surface enforces (the same
		// set stamped onto the OpenAPI operations), sorted. It is the denominator for
		// the net view: a role's Held is a subset of it, and the missing set is the
		// remainder. Sent once, identical for every role.
		PermissionUniverse []string   `json:"permission_universe"`
		Roles              []roleBody `json:"roles"`
	}
}

type roleBody struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Label       string   `json:"label,omitempty"`
	Description string   `json:"description,omitempty"`
	Namespace   string   `json:"namespace" doc:"The namespace the row lives in: builtin for the platform's shipped rows, local for the operator's (ADR-0318). Its address is /<collection>/{namespace}/{name}"`
	Official    bool     `json:"official"`
	Permissions []string `json:"permissions"`
	Inherits    []string `json:"inherits"`
	// EffectivePermissions is what the role actually confers, flattened through the
	// role index (inheritance, wildcard, and the :read floor resolved), so the UI
	// shows a role's real reach without re-implementing the resolution.
	EffectivePermissions []string `json:"effective_permissions"`
	// Held is the subset of permission_universe this role covers, resolved with the
	// same rbac matcher as EffectivePermissions (so wildcard, the :read floor, and
	// the > tail are honoured). The UI renders the universe with these lit and the
	// remainder dimmed; missing = universe - held is computed client-side.
	Held []string `json:"held"`
}

func (a *authenticator) rolesHandler(gw storage.Gateway) func(context.Context, *struct{}) (*rolesOutput, error) {
	return func(ctx context.Context, _ *struct{}) (*rolesOutput, error) {
		roles, err := gw.ListRoles(ctx)
		if err != nil {
			return nil, huma.Error500InternalServerError("list roles")
		}
		idx, err := a.roleIndex(ctx)
		if err != nil {
			return nil, huma.Error500InternalServerError("list roles")
		}
		universe := a.registeredPerms()
		out := &rolesOutput{}
		out.Body.PermissionUniverse = universe
		out.Body.Roles = make([]roleBody, 0, len(roles))
		for _, r := range roles {
			eff := idx.Flatten([]string{r.Name})
			held := make([]string, 0, len(universe))
			for _, p := range universe {
				if eff.Allows(strings.Split(p, ":")...) {
					held = append(held, p)
				}
			}
			out.Body.Roles = append(out.Body.Roles, roleBody{
				ID: r.ID, Name: r.Name, Label: r.Label, Description: r.Description,
				Official: r.Official, Namespace: catalogNamespaceOf(r.Official), Permissions: r.Permissions, Inherits: r.Inherits,
				EffectivePermissions: eff.Strings(),
				Held:                 held,
			})
		}
		return out, nil
	}
}
