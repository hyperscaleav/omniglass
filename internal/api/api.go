// Package api is the HTTP/API surface, built on Huma over chi. It is the single
// integration contract: the future CLI and SPA are both clients of this, never
// of Postgres directly. The Go API (the Huma operation registrations) is the
// source of truth; the OpenAPI 3.1 document is generated from it.
//
// Conventions (held from the first slice):
//   - All operations are served under the version prefix /api/v1.
//   - The OpenAPI doc declares /api/v1 as the server base, so generated clients
//     target the prefixed routes while operation paths stay relative.
package api

import (
	"context"
	"github.com/hyperscaleav/omniglass/internal/egress"
	"log/slog"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/hyperscaleav/omniglass/internal/assistant/provider"
	"github.com/hyperscaleav/omniglass/internal/capacity"
	"github.com/hyperscaleav/omniglass/internal/clientaddr"
	"github.com/hyperscaleav/omniglass/internal/closedloop"
	"github.com/hyperscaleav/omniglass/internal/labcatalog"
	mcpserver "github.com/hyperscaleav/omniglass/internal/mcp"
	"github.com/hyperscaleav/omniglass/internal/platformmetric"
	"github.com/hyperscaleav/omniglass/internal/settings"
	"github.com/hyperscaleav/omniglass/internal/sso"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/template"
	"github.com/hyperscaleav/omniglass/internal/vocab"
	"github.com/hyperscaleav/omniglass/internal/webui"
)

// healthOutput is the body of GET /api/v1/healthz. Status is the overall
// process verdict ("ok" when the database leg is reachable, "degraded" when it
// is not); DB reports the Storage Gateway Ping result ("ok" or "down").
type healthOutput struct {
	Body struct {
		Status string `json:"status" doc:"Overall health: ok when all legs pass, degraded otherwise"`
		DB     string `json:"db" doc:"Database leg via the Storage Gateway: ok or down"`
	}
}

// options are the handler's tunables, set with the Option functions.
type options struct {
	secureCookies bool
	// presentation is a lab's render mode, reported by /auth/status (#3225).
	presentation string
	// egressOpts tunes the outbound client a notification send uses (#618):
	// a test hands it its receiver's certificate roots. The zero value is the
	// production client.
	egressOpts egress.Options
	// metadataPolicy is the allow list a client metadata document fetch
	// runs under (#2074): empty in production, whatever the install's
	// egress_allow says, so an unauthenticated authorize never reaches a
	// private address. A test names its loopback document server here.
	metadataPolicy egress.Policy
	// natsURL is the address the outpost-claim reply hands back, so an outpost needs only
	// the server URL to reach both the API and the bus.
	natsURL     string
	busCA       []byte
	settingsSvc *settings.Service
	// telemetryPub publishes an authorized push batch onto the ingest lane. Nil when
	// the handler runs without a bus, and the push route then answers 503 rather
	// than pretending to accept telemetry nothing will ever consume.
	telemetryPub TelemetryPublisher
	// simStatus reports the simulators beside the server's outposts. Nil reads
	// as no simulator anywhere.
	simStatus SimStatusFunc
	// simHub is the server's line to its simulators: the fleet view and
	// firing operations. Nil reads as no simulator anywhere.
	simHub SimHub
	// version is the server's build version, reported to MCP clients.
	version string
	// outpostRunner reaches the outposts for on-demand runs (#1163); nil answers
	// those routes 503. outpostRuns and outpostRunsPerUser bound the runs in
	// flight, in all and per caller; zero takes the defaults.
	outpostRunner                   OutpostRunner
	outpostRuns, outpostRunsPerUser int
	// commandWaiters and commandWaitersPerUser bound the command issues
	// waiting on their outcome at once, in all and per caller; zero takes the
	// defaults.
	commandWaiters, commandWaitersPerUser int
	// viewWatch bounds the /views:watch streams (#1830); a zero field takes
	// the default.
	viewWatch viewWatchLimits
	// streams is the server's shutdown signal to its open streams (#2731);
	// nil is a handler whose streams end only with their clients.
	streams *StreamShutdown
	// lab marks a server `omniglass lab` started (#1195); /auth/status
	// reports it so the console shows the lab banner.
	lab bool
	// guestRate, guestBurst and guestSessions bound guest sign-in (#3226).
	guestRate                 float64
	guestBurst, guestSessions int
	// labCalendar is what GET /lab/calendar reads (#2770); nil is an empty one.
	labCalendar LabCalendarSource
	// labClockOffset is how far ahead of real time the simulated world runs.
	labClockOffset time.Duration
	// reportEvery is the server's own collection report window (#1369),
	// overriding the platform's: a test's. Zero reads the platform's.
	reportEvery time.Duration
	// trustedProxies are the peers a forwarded header is believed from, for
	// the client address a credential is stamped with and a webhook sender is
	// limited by (#1185). Unset takes clientaddr.Default.
	trustedProxies clientaddr.Trust
	// requestRecorder times every API request into the server's platform
	// metrics (#1627). Nil records nothing: a test's handler.
	requestRecorder *platformmetric.Recorder
	// ring is the server's closed-loop window over each outpost with a
	// simulator (#1647). Nil reads as no outpost measured.
	ring *closedloop.Ring
	// capacityDeployment is the deployment the capacity model sizes (#3281).
	// Nil reads as the stock install.
	capacityDeployment *capacity.Deployment
	// capacityCosts is the cost table the admission check and the capacity
	// routes read. Nil reads the table embedded in the binary.
	capacityCosts *capacity.SizingCosts
	// log is where a route logs a failure it answers without its cause.
	// Unset is slog.Default.
	log *slog.Logger
	// omnibotModel is the model a server-side omnibot run (#2121) asks. Nil
	// answers :run 503: the server has no model to run omnibot with.
	omnibotModel provider.Provider
	// ssoDialer dials the identity provider (#2362); built by NewHandler.
	ssoDialer *ssoDialer
	// self is the handler being built, so a server-side run calls its tools
	// back through the same router a direct call takes. Set at request time
	// only: the spec dump has none.
	self http.Handler
}

// Option configures NewHandler.
type Option func(*options)

// WithLab marks the handler as a lab's (#1195): /auth/status reports lab, so
// the console says so on every screen.
func WithLab(b bool) Option { return func(o *options) { o.lab = b } }

// WithGuestSignInLimits bounds guest sign-in (#3226): each client address
// may start burst sessions, refilling at rate a second, and the guest holds
// at most sessions live ones, the oldest ended as a new one starts. Zero
// keeps a default.
func WithGuestSignInLimits(rate float64, burst, sessions int) Option {
	return func(o *options) { o.guestRate, o.guestBurst, o.guestSessions = rate, burst, sessions }
}

// WithPresentation says how a lab's console renders (#3225): "lab" or
// "showcase". /auth/status reports it only on a lab; a server that is not a
// lab reports none, whatever it is handed.
func WithPresentation(p string) Option { return func(o *options) { o.presentation = p } }

// WithEgressOptions tunes the outbound client a notification target's :test
// send uses (a test's certificate roots).
func WithEgressOptions(e egress.Options) Option { return func(o *options) { o.egressOpts = e } }

// WithMetadataFetchPolicy sets the allow list client metadata document
// fetches run under, for a test's loopback document server; production
// leaves it empty.
func WithMetadataFetchPolicy(p egress.Policy) Option {
	return func(o *options) { o.metadataPolicy = p }
}

// WithSecureCookies marks the session cookie Secure (set behind TLS).
func WithSecureCookies(b bool) Option { return func(o *options) { o.secureCookies = b } }

// WithCollectionReportEvery overrides the collection report window the
// webhook receiver counts its posts over (#1369), which otherwise follows the
// platform's collection.report_seconds: a test cannot wait the minute.
func WithCollectionReportEvery(d time.Duration) Option {
	return func(o *options) { o.reportEvery = d }
}

// WithTrustedProxies sets the peers whose X-Forwarded-For is believed
// (OMNIGLASS_TRUSTED_PROXIES); an empty, non-nil Trust believes none.
func WithTrustedProxies(t clientaddr.Trust) Option { return func(o *options) { o.trustedProxies = t } }

// WithRequestRecorder times every API request into rec (#1627): its count,
// mean and max duration per route template and status class, reported on the
// server's platform component each window.
func WithRequestRecorder(rec *platformmetric.Recorder) Option {
	return func(o *options) { o.requestRecorder = rec }
}

// WithLogger sets where a route logs a failure it answers without its cause.
func WithLogger(l *slog.Logger) Option { return func(o *options) { o.log = l } }

// WithVersion sets the build version the MCP server reports to its clients.
func WithVersion(v string) Option { return func(o *options) { o.version = v } }

// WithOmnibotModel is the model a server-side omnibot run asks (#2121): a
// recording in the lab and in tests until a live provider lands.
func WithOmnibotModel(p provider.Provider) Option { return func(o *options) { o.omnibotModel = p } }

// WithNatsURL sets the advertised NATS URL returned by the outpost-claim exchange.
func WithNatsURL(u string) Option { return func(o *options) { o.natsURL = u } }

// WithBusCA sets the certificate of the CA outposts trust the bus by (#1250),
// in PEM: the claim hands it back, and an enrollment token carries its
// fingerprint.
func WithBusCA(certPEM []byte) Option { return func(o *options) { o.busCA = certPEM } }

// WithCommandWaitLimits bounds how many command issues may wait on their
// outcome at once, in all and per user (a wait past either is a 429,
// refused before anything is issued). Zero keeps a default.
func WithCommandWaitLimits(total, perUser int) Option {
	return func(o *options) { o.commandWaiters, o.commandWaitersPerUser = total, perUser }
}

// WithViewWatchLimits bounds the /views:watch streams (#1830): how many one
// user may hold open (past it, a 429), how long one runs before the server
// ends it for the client to reconnect, and how often an idle one sends its
// position and rechecks its caller. Zero keeps a default.
func WithViewWatchLimits(perUser int, lifetime, heartbeat time.Duration) Option {
	return func(o *options) {
		o.viewWatch = viewWatchLimits{perUser: perUser, lifetime: lifetime, heartbeat: heartbeat}
	}
}

// WithStreamShutdown hands the handler the server's shutdown signal: its
// streams end with a final mark when it closes (#2731).
func WithStreamShutdown(s *StreamShutdown) Option {
	return func(o *options) { o.streams = s }
}

// WithTelemetryPublisher supplies the bus seam the push-ingest route publishes
// through. Without it the route is unavailable, so a handler built for a test or a
// bus-less deployment cannot silently accept telemetry into a void.
func WithTelemetryPublisher(p TelemetryPublisher) Option {
	return func(o *options) { o.telemetryPub = p }
}

// WithSettingsService supplies the settings engine service that backs the
// settings routes. When unset, NewHandler builds a code-defaults-only service so
// the handler always resolves settings (the boot path passes the real one, wired
// over the Storage Gateway).
func WithSettingsService(svc *settings.Service) Option {
	return func(o *options) { o.settingsSvc = svc }
}

// NewHandler builds the routed HTTP handler. The gateway backs data routes and
// healthz; the settings service backs the settings engine routes. Later slices
// pass more collaborators here behind the same constructor.
func NewHandler(gw storage.Gateway, opts ...Option) http.Handler {
	var o options
	for _, f := range opts {
		f(&o)
	}
	if o.settingsSvc == nil {
		o.settingsSvc = defaultSettingsService(gw)
	}
	if o.trustedProxies == nil {
		o.trustedProxies = clientaddr.Default
	}
	if o.log == nil {
		o.log = slog.Default()
	}
	// One dialer for the API's self-link and the browser endpoints, so they
	// share the dialed provider.
	o.ssoDialer = &ssoDialer{gw: gw, eo: o.egressOpts, cache: sso.NewCache(ssoClientTTL)}
	r := chi.NewRouter()
	o.self = r
	r.Route("/api/v1", func(sub chi.Router) {
		// Time every request first, so its duration covers the whole API
		// stack; the route template it records is read after the router ran.
		if o.requestRecorder != nil {
			sub.Use(recordRequests(o.requestRecorder, time.Now))
		}
		// Capture the User-Agent and client IP before Huma, so login and self-service
		// token creation can stamp a credential with the device and address behind it.
		sub.Use(captureClientMeta(o.trustedProxies))
		api := humachi.New(sub, apiConfig())
		registerRoutes(api, gw, o.settingsSvc, o)
		// The router's own refusals are problem answers too: the console takes
		// any other error as not the server's (#4398).
		refuse := func(status int, detail string) http.HandlerFunc {
			return func(w http.ResponseWriter, req *http.Request) {
				_ = huma.WriteErr(api, humachi.NewContext(&huma.Operation{}, req, w), status, detail)
			}
		}
		sub.NotFound(refuse(http.StatusNotFound, "no such route"))
		sub.MethodNotAllowed(refuse(http.StatusMethodNotAllowed, "this route does not take that method"))
	})

	// The operator console SPA is nested under /web/* (namespaces stay explicit:
	// /api/v1 = data, /web = console). StripPrefix lets the SPA handler resolve
	// assets (/web/assets/* -> dist/assets/*) and fall back to the shell for the
	// SPA's own client routes (/web/locations -> index.html, resolved by the
	// Solid router whose base is /web). The console is embedded only in
	// `-tags web` builds; otherwise a build-the-console placeholder is served.
	spa := http.StripPrefix("/web", webui.SPA())
	r.Get("/web", func(w http.ResponseWriter, req *http.Request) {
		http.Redirect(w, req, "/web/", http.StatusMovedPermanently)
	})
	r.Handle("/web/*", spa)
	// The bare address opens the console (#3386): it is the URL a person types.
	// A 302, so a later landing page can take / without a cached permanent redirect.
	r.Get("/", func(w http.ResponseWriter, req *http.Request) {
		http.Redirect(w, req, "/web/", http.StatusFound)
	})

	// The MCP server (#1162, ADR-1162) at /mcp, beside the API rather than in it:
	// a protocol endpoint, not an operation. Every tool call is dispatched back
	// through this same router with the caller's bearer token, so it takes the
	// route's gate, scope and audit exactly as a direct call does.
	version := o.version
	if version == "" {
		version = "dev"
	}
	r.Handle("/mcp", mcpserver.NewHandler(r, version, mcpserver.WithResourceMetadata(MCPResourceMetadata(o.trustedProxies))))

	// OAuth 2.1 sign-in for MCP clients (#2048, ADR-2048): the metadata,
	// registration, authorization and token endpoints, at the root beside /mcp.
	mountOAuth(r, gw, o.trustedProxies, o.egressOpts, o.metadataPolicy)

	// Single sign-on (#2362, ADR-2361): the start and callback a browser
	// passes through, at the root beside /oauth.
	mountOIDC(r, &authenticator{gw: gw, secureCookies: o.secureCookies, sso: o.ssoDialer}, o)

	return r
}

// registerRoutes wires every Huma operation onto the API. Shared by NewHandler
// (the live server) and OpenAPIJSON (the server-less spec dump), so the routed
// surface and the generated spec can never drift.
func registerRoutes(api huma.API, gw storage.Gateway, svc *settings.Service, o options) {
	// Ahead of every registration, so each route with a JSON body takes it.
	api.OpenAPI().OnAddOperation = append(api.OpenAPI().OnAddOperation, refuseZeroBytes(api), refuseLargeNumbers(api))

	a := &authenticator{gw: gw, api: api, secureCookies: o.secureCookies, lab: o.lab, presentation: o.presentation, perms: map[string]struct{}{}, sso: o.ssoDialer, guest: newGuestLimits(o.guestRate, o.guestBurst, o.guestSessions)}
	if a.sso == nil {
		a.sso = &ssoDialer{gw: gw, eo: o.egressOpts, cache: sso.NewCache(ssoClientTTL)}
	}

	huma.Register(api, huma.Operation{
		OperationID: "get-healthz",
		Method:      http.MethodGet,
		Path:        "/healthz",
		Summary:     "Liveness and database-reachability probe",
		Description: "Reports process health and the database leg, pinged through the Storage Gateway. Public: the liveness probe carries no operator data.",
	}, func(ctx context.Context, _ *struct{}) (*healthOutput, error) {
		out := &healthOutput{}
		if err := gw.Ping(ctx); err != nil {
			out.Body.Status = "degraded"
			out.Body.DB = "down"
			return out, nil
		}
		out.Body.Status = "ok"
		out.Body.DB = "ok"
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-auth-status",
		Method:      http.MethodGet,
		Path:        "/auth/status",
		Summary:     "Whether the system has an owner yet, and whether it is a lab",
		Description: "Public: reports whether any owner has been bootstrapped, so the login screen can hide the bootstrap hint, whether this server is a lab (`omniglass lab run`), so the console can say so before anyone signs in, and whether guest sign-in is on, so the sign-in page offers Sign in as guest.",
	}, a.statusHandler)

	huma.Register(api, huma.Operation{
		OperationID:   "login",
		Extensions:    plaintext(),
		Method:        http.MethodPost,
		Path:          "/auth/login",
		Summary:       "Log in with a username and password",
		Description:   "Verifies a human's password and sets an httpOnly session cookie. Public; a bad credential is a flat 401, and a correct password against a disabled account is a distinct 403 so the screen can explain it.",
		DefaultStatus: http.StatusNoContent,
		Errors:        []int{http.StatusUnauthorized, http.StatusForbidden},
	}, a.loginHandler)

	huma.Register(api, huma.Operation{
		OperationID:   "logout",
		Method:        http.MethodPost,
		Path:          "/auth/logout",
		Summary:       "Log out the current session",
		Description:   "Revokes the session token and clears the cookie, and ends every View as or Act as session the person started. Public.",
		DefaultStatus: http.StatusNoContent,
	}, a.logoutHandler)

	huma.Register(api, huma.Operation{
		OperationID:   "guest-sign-in",
		Extensions:    plaintext(),
		Method:        http.MethodPost,
		Path:          "/auth/guest",
		Summary:       "Sign in as the guest",
		Description:   "Starts a session of its own for the platform guest, read-only on every route, with no password, and sets it as the httpOnly session cookie; the answer carries the same session token for a client with no cookie jar (the CLI). Public, and only while guest sign-in is on (the auth setting guest_enabled, off by default): off, or with no platform guest to sign in as, it is a 404. Each call is a new session, so every visitor holds their own. Bounded: each client address (an IPv6 caller by its /64) starts a few sessions at once and then one a minute (past it a 429 with Retry-After), and the guest holds at most 1000 live sessions, the oldest ended as a new one starts.",
		DefaultStatus: http.StatusOK,
		Errors:        []int{http.StatusNotFound, http.StatusTooManyRequests},
	}, a.guestSignInHandler)

	huma.Register(api, huma.Operation{
		OperationID: "get-auth-me",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/auth/me",
		Summary:     "The authenticated user, its permissions, and grants",
		Description: "Returns the caller's user, flattened permissions (a UI hint and the fast-reject set), the permissions held on an all-scope grant (fleet_permissions), and grants. Requires authentication.",
		Middlewares: huma.Middlewares{a.authn},
	}, a.meHandler)

	huma.Register(api, huma.Operation{
		OperationID: "get-auth-me-agent-policy",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/auth/me/agent-policy",
		Summary:     "What the install lets an agent do",
		Description: "Returns the install's resolved agent policy, always, ask or never for each operation class (read, write, destructive, credential_destination), and whether this request is an agent's (an agent token, or any request over MCP) and so governed by it. Each class names the layer that set it (platform, role, or tool), and an overridden tool is listed with its own policy; the strictest layer wins. The server refuses an agent a never class on every route; ask is the client's to confirm. Requires authentication; answers even when the policy refuses every read.",
		Middlewares: huma.Middlewares{a.authn},
	}, a.agentPolicyHandler)

	huma.Register(api, huma.Operation{
		OperationID: "update-auth-me",
		Method:      http.MethodPatch,
		Path:        "/auth/me",
		Summary:     "Update your own profile",
		Description: "Updates the caller's own label (email is administrator-set). Requires authentication; self-scoped (edits only your own user).",
		Middlewares: huma.Middlewares{a.authn},
	}, a.updateMeHandler)

	huma.Register(api, huma.Operation{
		OperationID:   "change-auth-me-password",
		Method:        http.MethodPost,
		Path:          "/auth/me:changePassword",
		Summary:       "Change your own password",
		Description:   "Verifies the current password and sets a new one. Requires authentication; self-scoped. Refused (403) to an agent token.",
		DefaultStatus: http.StatusNoContent,
		Middlewares:   huma.Middlewares{a.authn},
	}, a.changePasswordHandler)

	huma.Register(api, huma.Operation{
		OperationID: "list-auth-me-sessions",
		Method:      http.MethodGet,
		Path:        "/auth/me/sessions",
		Summary:     "List your own sessions and tokens",
		Description: "Lists the caller's own active bearer credentials (time-bounded web-login sessions and CLI/API tokens) with their non-secret metadata; the current one is flagged. Requires authentication; self-scoped (never another user's). The token secret is never returned.",
		Middlewares: huma.Middlewares{a.authn},
	}, a.listMeSessionsHandler)

	huma.Register(api, huma.Operation{
		OperationID:   "revoke-auth-me-session",
		Method:        http.MethodPost,
		Path:          "/auth/me/sessions/{id}:revoke",
		Summary:       "Revoke one of your own sessions",
		Description:   "Revokes one of the caller's own sessions or tokens by id (from the session list); revoking the current one signs it out. Requires authentication; self-scoped, so a credential id that is not yours is a 404.",
		DefaultStatus: http.StatusNoContent,
		Errors:        []int{http.StatusNotFound},
		Middlewares:   huma.Middlewares{a.authn},
	}, a.revokeMeSessionHandler)

	huma.Register(api, huma.Operation{
		OperationID: "revoke-all-auth-me-sessions",
		Method:      http.MethodPost,
		Path:        "/auth/me/sessions:revokeAll",
		Summary:     "Revoke all of your own sessions or tokens",
		Description: "Revokes every one of the caller's own web-login sessions, or every one of its CLI/API tokens (chosen by purpose), returning how many were ended. Requires authentication; self-scoped. Always keeps the credential that made this request, so you are never signed out of the one you are on; sessions and tokens never cross.",
		Middlewares: huma.Middlewares{a.authn},
	}, a.revokeAllMeSessionsHandler)

	huma.Register(api, huma.Operation{
		OperationID:   "create-auth-me-token",
		Extensions:    plaintext(),
		Method:        http.MethodPost,
		Path:          "/auth/me/tokens",
		DefaultStatus: http.StatusCreated,
		Summary:       "Create one of your own API tokens",
		Description:   "Mints a CLI/API token for the caller and returns it once (store it now; it cannot be retrieved again). A description is required (what the token is for); an optional ttl_days bounds its lifetime (default 90, maximum 365). Requires authentication; self-scoped (always issued for you). The token is stamped with the device and address that created it. Naming an agent mints an agent token instead: it acts on your behalf, holds only what its optional roles AND you hold (each role must be one you cover, else 403), is accepted only on its optional channels, needs an explicit ttl_days, never holds a reveal or use action, cannot mint a token, change your password or impersonate, and every row it writes names the agent. An agent token cannot call this route.",
		Errors:        []int{http.StatusForbidden, http.StatusUnprocessableEntity},
		Middlewares:   huma.Middlewares{a.authn},
	}, a.createMeTokenHandler)

	a.registerOAuthConsent(api)

	huma.Register(api, huma.Operation{
		OperationID:   "set-auth-me-avatar",
		Method:        http.MethodPost,
		Path:          "/auth/me:setAvatar",
		DefaultStatus: http.StatusNoContent,
		Summary:       "Set your own profile picture",
		Description:   "Sets the caller's profile picture (JPEG, PNG, or WebP, base64-encoded), normalized server-side to a 256x256 JPEG. Requires authentication; self-scoped. A bad or oversize image is a 422.",
		Middlewares:   huma.Middlewares{a.authn},
	}, a.setMeAvatarHandler)

	huma.Register(api, huma.Operation{
		OperationID:   "remove-auth-me-avatar",
		Method:        http.MethodPost,
		Path:          "/auth/me:removeAvatar",
		DefaultStatus: http.StatusNoContent,
		Summary:       "Remove your own profile picture",
		Description:   "Clears the caller's profile picture. Requires authentication; self-scoped.",
		Middlewares:   huma.Middlewares{a.authn},
	}, a.removeMeAvatarHandler)

	huma.Register(api, huma.Operation{
		OperationID: "get-auth-me-avatar",
		Method:      http.MethodGet,
		Path:        "/auth/me/avatar",
		Summary:     "Get your own profile picture",
		Description: "Returns the caller's profile picture as a base64-encoded JPEG. Requires authentication; self-scoped. No picture is a 404.",
		Middlewares: huma.Middlewares{a.authn},
	}, a.meAvatarHandler)

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-roles",
		Method:      http.MethodGet,
		Path:        "/roles",
		Summary:     "List roles",
		Description: "Lists the roles with their metadata and effective (flattened) permissions. Gated by the role:read:admin capability.",
	}, "role", "read", "admin"), a.rolesHandler(gw))

	registerLocationRoutes(api, a, gw)
	admitLog := o.log
	if admitLog == nil {
		admitLog = slog.Default()
	}
	capCosts, capCostErr := capacityCostsOf(o.capacityCosts)
	capDep, capSpeed := withThisHost(capacityDeployment(o.capacityDeployment), capCosts, capacity.SpeedLoopNanos, time.Now)
	adm := &admission{gw: gw, costs: capCosts, costErr: capCostErr, dep: capDep, speed: capSpeed, log: admitLog, figures: a.readsPlatformFleetWide}
	registerSystemRoutes(api, a, gw, adm)
	registerStandardRoutes(api, a, gw)
	// A lab offers its own templates beside the shipped ones (ADR-3250): the
	// ones that pin or fill with a lab product, which any other install lacks.
	templates := template.Shipped()
	if o.lab {
		templates = labcatalog.Templates()
	}
	registerTemplateRoutes(api, a, templates)
	registerStandardFromTemplate(api, a, gw, templates)
	registerComponentRoutes(api, a, gw)
	registerBatchCreateRoutes(api, a, gw, adm)
	registerVendorRoutes(api, a, gw)
	registerDriverRoutes(api, a, gw)
	registerComponentTypeRoutes(api, a, gw)
	registerSystemTypeRoutes(api, a, gw)
	registerProductRoutes(api, a, gw, adm)
	registerCatalogRenames(api, a, gw)
	registerEndpointRoutes(api, a, gw, adm)
	registerTaskRoutes(api, a, gw)
	registerReachabilityRoutes(api, a, gw)
	registerEventRoutes(api, a, gw)
	registerSystemEventRoutes(api, a, gw)
	registerLogRoutes(api, a, gw)
	registerReportedRoutes(api, a, gw)
	registerUnmatchedRecordRoutes(api, a, gw)
	registerApprovalRoutes(api, a, gw)
	registerSystemLogRoutes(api, a, gw)
	registerSeriesRoutes(api, a, gw)
	registerTelemetryRoutes(api, a, gw, o.telemetryPub)
	registerWebhookRoutes(api, gw, o.telemetryPub, o.trustedProxies, o.reportEvery)
	registerUnclaimedRoutes(api, a, gw)
	registerSimulationRoutes(api, a, gw, o.simStatus)
	registerSimFleetRoutes(api, a, gw, o.simHub, newRunLimiter(o.outpostRuns, o.outpostRunsPerUser))
	registerSimSystemRoutes(api, a, gw, o.simHub, adm)
	registerImpairmentRoutes(api, a, gw)
	registerLabCalendarRoutes(api, a, gw, o.labCalendar)
	registerSimMeetingRoutes(api, a, gw, o.labCalendar, o.labClockOffset)
	registerEventTypeRoutes(api, a, gw)
	registerSeverityLevelRoutes(api, a, gw)
	registerScheduleRoutes(api, a, gw)
	registerEventRuleRoutes(api, a, gw)
	registerEventRuleBindingRoutes(api, a, gw)
	registerCalcRuleRoutes(api, a, gw)
	registerCalcRuleStateRoutes(api, a, gw)
	registerCalcRuleBindingRoutes(api, a, gw)
	registerEventRuleStateRoute(api, a, gw)
	registerEventRulePreviewRoute(api, a, gw)
	registerExpressionRoutes(api, a, gw)
	registerCommandTypeRoutes(api, a, gw)
	registerNotificationTypeRoutes(api, a, gw)
	registerDashboardRoutes(api, a, gw)
	registerNotificationTargetRoutes(api, a, gw, o.egressOpts)
	registerActionRuleRoutes(api, a, gw)
	registerCorrelationRuleRoutes(api, a, gw)
	registerCorrelationRulePreviewRoute(api, a, gw)
	registerAlarmCorrelationRoute(api, a, gw)
	registerNotificationRoutes(api, a, gw)
	registerInboxRoutes(api, a, gw)
	registerPersonalRuleRoutes(api, a, gw)
	registerAssistantRoutes(api, a, gw, o)
	registerOptOutRoutes(api, a, gw)
	registerDraftTestRoute(api, a, gw)
	registerCommandRoutes(api, a, gw, newWaitLimiter(o.commandWaiters, o.commandWaitersPerUser))
	registerOutpostRunRoutes(api, a, gw, o.outpostRunner, newRunLimiter(o.outpostRuns, o.outpostRunsPerUser))
	registerProductPropertyRoutes(api, a, gw)
	registerComponentPropertyRoutes(api, a, gw)
	registerStandardPropertyRoutes(api, a, gw)
	registerLocationTypePropertyRoutes(api, a, gw)
	registerSystemPropertyRoutes(api, a, gw)
	registerLocationPropertyRoutes(api, a, gw)
	registerProductMetricRoutes(api, a, gw)
	registerStandardMetricRoutes(api, a, gw)
	registerLocationTypeMetricRoutes(api, a, gw)
	registerEffectiveMetricRoutes(api, a, gw)
	registerTableInstanceRoutes(api, a, gw)
	registerComponentPortRoutes(api, a, gw)
	registerComponentPowerRoutes(api, a, gw)
	registerSlotRoutes(api, a, gw)
	registerStandardConnectionRoutes(api, a, gw)
	registerSystemEventRuleRoutes(api, a, gw)
	registerSystemEventRuleBindingRoutes(api, a, gw)
	registerMemberRoutes(api, a, gw)
	registerMemberSystemRoutes(api, a, gw)
	registerRelationshipRoutes(api, a, gw)
	registerComponentDependencyRoutes(api, a, gw)
	registerAlarmRoutes(api, a, gw)
	registerAlarmTimelineRoute(api, a, gw)
	registerHealthRoutes(api, a, gw)
	viewLog := o.log
	if viewLog == nil {
		viewLog = slog.Default()
	}
	registerViewRoutes(api, a, gw, viewLog)
	registerWindowedValueView(api, a, gw, viewLog)
	registerGlanceViewRoutes(api, a, gw, viewLog)
	registerRuleBindingViewRoutes(api, a, gw)
	registerSearchRoutes(api, a, gw, viewLog)
	watch := o.viewWatch
	watch.shutdown = o.streams
	registerViewRunRoutes(api, a, gw, viewLog, watch)
	registerPlatformSimulationView(api, a, gw, o.ring, viewLog)
	registerCapacityRoutes(api, a, gw, adm, viewLog)
	registerOutpostRoutes(api, a, gw, o.natsURL, o.busCA, o.version, o.simHub)
	registerSecretRoutes(api, a, gw)
	registerVariableRoutes(api, a, gw)
	registerOutpostBindingRoutes(api, a, gw)
	registerPropertyRoutes(api, a, gw)
	registerMetricTypeRoutes(api, a, gw)
	registerTagRoutes(api, a, gw)
	registerFileRoutes(api, a, gw)
	registerUserRoutes(api, a, gw)
	registerIdentityLinkRoutes(api, a, gw)
	registerUserGroupRoutes(api, a, gw)
	registerImpersonationRoutes(api, a, gw)
	registerAuditRoutes(api, a, gw)
	registerSettingsRoutes(api, a, gw, svc)
	describeEntitySchemas(api)
}

// describeEntitySchemas stamps each vocabulary term's definition on the OpenAPI
// entity schema it names (#2029), after every route has registered its types.
// Huma derives schemas from Go structs and has no struct-level description tag,
// so the catalog is edited in place (ADR-2029); a term naming a schema no route
// registered is caught by TestAPISpeaksTheVocabulary.
func describeEntitySchemas(api huma.API) {
	schemas := api.OpenAPI().Components.Schemas.Map()
	for name, def := range vocab.MustLoad().SchemaDescriptions() {
		if s, ok := schemas[name]; ok {
			s.Description = def
		}
	}
}

// apiConfig is the shared Huma config for the live server and the spec dump. It
// declares /api/v1 as the OpenAPI server base so generated clients target the
// version-prefixed routes (the prefix is applied to the live router by the
// /api/v1 chi subrouter in NewHandler; operation paths stay relative).
func apiConfig() huma.Config {
	c := huma.DefaultConfig("Omniglass", "0.0.1-skeleton")
	c.Servers = []*huma.Server{{URL: "/api/v1"}}
	return c
}

// specAPI builds the API surface server-less so the OpenAPI document can be
// emitted without a running server. The gateway is only used to register
// handlers (never invoked here), so a nil-backed stub is fine.
func specAPI(gw storage.Gateway) huma.API {
	api := humachi.New(chi.NewRouter(), apiConfig())
	registerRoutes(api, gw, defaultSettingsService(gw), options{})
	return api
}

// defaultSettingsService builds a settings service with no operator file, reading
// the platform binding live from the Gateway (the same seam the boot path uses,
// minus the operator file). It is the fallback when no service is wired via
// WithSettingsService, so NewHandler(gw) resolves real bindings; the boot path
// supplies a file-aware service instead. The binding reader is never invoked
// during the server-less spec dump (handlers are only registered, not called), so
// specAPI's stub gateway is fine.
func defaultSettingsService(gw storage.Gateway) *settings.Service {
	return settings.NewService(nil, nil, func(ctx context.Context, scope string) (settings.Doc, map[string][]string, error) {
		rows, err := gw.GetSettingBindings(ctx, scope)
		if err != nil {
			return nil, nil, err
		}
		doc, locks := storage.SettingLevel(rows)
		return doc, locks, nil
	})
}

// OpenAPIJSON returns the OpenAPI 3.1 document as JSON, the source downstream
// clients are generated from (`make gen` -> cmd/openapigen).
func OpenAPIJSON(gw storage.Gateway) ([]byte, error) {
	return specAPI(gw).OpenAPI().MarshalJSON()
}

// OpenAPIYAML returns the same document as YAML.
func OpenAPIYAML(gw storage.Gateway) ([]byte, error) {
	return specAPI(gw).OpenAPI().YAML()
}
