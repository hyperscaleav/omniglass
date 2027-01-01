// Package storage is the Storage Gateway: the single seam over the relational
// backend. The interface exists from day one even though there is exactly one
// implementation, so the rest of the binary depends on the contract and never
// on pgx directly. Swapping or wrapping the backend later (scope injection,
// audit, read replicas) happens behind this interface without rippling into
// call sites.
//
// The walking skeleton's surface is intentionally tiny: open a pool, expose a
// health Ping, and close. Domain reads and writes land on this same interface
// in later slices.
package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/hyperscaleav/omniglass/internal/capacity"
	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/hyperscaleav/omniglass/internal/egress"
	"github.com/hyperscaleav/omniglass/internal/relationship"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/hyperscaleav/omniglass/internal/blob"
	"github.com/hyperscaleav/omniglass/internal/label"
	"github.com/hyperscaleav/omniglass/internal/redact"
	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/secret"
	"github.com/hyperscaleav/omniglass/internal/settings"
	"github.com/hyperscaleav/omniglass/internal/tail"
	"github.com/hyperscaleav/omniglass/sim/calendar"
	"github.com/hyperscaleav/omniglass/sim/impair"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/multitracer"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Gateway is the only path to the database. Every component that needs durable
// state takes a Gateway, not a *pgxpool.Pool, so the seam stays the single
// chokepoint for cross-cutting concerns (scope, audit) as the system grows.
type Gateway interface {
	// Ping verifies the backend is reachable and responsive. The healthz
	// endpoint reports its result; a non-nil error means the database leg is
	// down even if the process is up.
	Ping(ctx context.Context) error
	// ResolveCatalogKey turns a catalog route's {namespace}/{key} into the ref
	// the catalog's reads take for exactly that row: its name where the search
	// path reaches it, else its uuid (#1434). ErrCatalogKeyNotFound when the
	// namespace holds no such row.
	ResolveCatalogKey(ctx context.Context, table, namespace, key string) (string, error)
	// UpsertRole installs or updates an official role by id, the boot-seed
	// phase's write. Idempotent: re-seeding the same role is a no-op update.
	UpsertRole(ctx context.Context, r Role) error
	// BootstrapOwner creates the first owner (a person with a bearer
	// credential and an owner@all grant) directly, in one transaction, idempotent
	// per username. Returns whether a new owner was created (false if the
	// username already exists, so re-running mints no second credential).
	BootstrapOwner(ctx context.Context, spec OwnerSpec) (created bool, err error)
	// IssueBearerCredential mints an additional bearer credential (a web-login session
	// or a CLI/API token) for an existing user, addressed by username, from a
	// BearerIssue spec: the secret hash and prefix, the purpose, the expiry, and the
	// identifying metadata (a token's description, and the user-agent / client-ip that
	// created it). Returns false if no such username.
	IssueBearerCredential(ctx context.Context, spec BearerIssue) (bool, error)
	// AuthenticateBearer resolves a bearer credential by its sha256 hash to the
	// user, its kind profile, and its grants. Returns ErrCredentialNotFound
	// if no credential matches.
	AuthenticateBearer(ctx context.Context, hash []byte) (*User, error)
	// ResolveUserRef maps a user reference (a uuid, a person's username, or
	// a machine user's name, #1133) to the user id: a uuid passes through,
	// a name is looked up, an unknown one is ErrUserNotFound, and one that is
	// both a username and a service name is refused. Backs addressing a user
	// by name.
	ResolveUserRef(ctx context.Context, ref string) (string, error)
	// ResolveUsername maps a person's username, and nothing else, to its user
	// id; an unknown one is ErrUserNotFound. The break-glass set-password
	// uses it so the sessions it revokes are the human's whose password it just
	// rotated, whatever a machine user shares the name.
	ResolveUsername(ctx context.Context, username string) (string, error)
	// The impersonation surface: an admin views/acts as another user, audited
	// with the real actor. BeginImpersonation persists a session (the API enforces
	// the escalation guard first); AuthenticateImpersonation is the authn fallback
	// on a bearer miss, resolving the token to the target user plus the real
	// actor, mode, and session id; EndImpersonation revokes a session.
	BeginImpersonation(ctx context.Context, realActorID, targetID, mode string, ttl time.Duration) (string, *ImpersonationSession, error)
	AuthenticateImpersonation(ctx context.Context, hash []byte) (pr *User, realActorID, mode, sessionID string, err error)
	EndImpersonation(ctx context.Context, sessionID string) error
	// EndImpersonationByToken revokes the live session a token hash names, for a
	// sign-out made with that token.
	EndImpersonationByToken(ctx context.Context, hash []byte) error
	// AuthenticatePassword verifies a human's password against their argon2id
	// credential and resolves the user. Returns ErrBadCredentials for an
	// unknown user, no password set, or a wrong password.
	AuthenticatePassword(ctx context.Context, username, password string) (*User, error)
	// SetPassword installs or replaces a human's password credential (the caller
	// passes the PHC-encoded argon2id hash). Returns false if no such username.
	SetPassword(ctx context.Context, username, encoded string) (bool, error)
	// UpdatePersonProfile applies a partial update to a human's own profile by
	// user id (the authenticated session's own id): a nil patch field is left
	// unchanged, a provided empty string clears the nullable column.
	UpdatePersonProfile(ctx context.Context, userID string, patch PersonProfilePatch) error
	// ListUsers returns every user with its profile and grants (the admin
	// directory). Requires an all-scope read (a user is not scope-tree scoped);
	// a non-all scope is ErrUserForbidden. Archived users are excluded
	// unless includeArchived is set. No credential secret is loaded.
	ListUsers(ctx context.Context, read scope.Set, includeArchived bool) ([]User, error)
	// GetUser resolves one user by id with its profile and grants.
	// Requires an all-scope read; an unknown id is ErrUserNotFound.
	GetUser(ctx context.Context, id string, read scope.Set) (*User, error)
	// CreatePerson creates a person (and its password credential
	// when a hash is given) in one audited transaction. Requires an all-scope
	// create; a duplicate username is ErrUsernameTaken.
	CreatePerson(ctx context.Context, actorID string, spec PersonSpec, create scope.Set) (*User, error)
	// UpdatePerson applies an admin profile update (label, email,
	// username) to a person by id, audited. Requires an all-scope grant; a
	// non-human target is ErrUserNotPerson, an unknown id ErrUserNotFound,
	// a username clash ErrUsernameTaken.
	UpdatePerson(ctx context.Context, actorID, id string, patch AdminPersonPatch, action scope.Set) (*User, error)
	// CreateGrant assigns a role x scope to a user, audited. Requires an
	// all-scope grant. Bad scope / unknown role / unknown user / duplicate map
	// to ErrBadScope / ErrUnknownRole / ErrUserNotFound / ErrGrantExists.
	CreateGrant(ctx context.Context, actorID, userID string, spec GrantSpec, action scope.Set) (*Grant, error)
	// RevokeGrant deletes one grant from a user, audited. Requires an all-scope
	// grant. Unknown grant is ErrGrantNotFound; revoking the last owner grant is
	// ErrLastOwner (the deferred owner-invariant trigger).
	RevokeGrant(ctx context.Context, actorID, userID, grantID string, action scope.Set) error
	// User groups: a group holds role x scope grants its members inherit. All
	// group management is all-scope admin work (like the user directory). A
	// member's effective grants are its direct grants unioned with its groups'
	// grants, resolved in the grant loader, so a group grant scopes and flattens
	// exactly like a direct one. Every group reference is the group's uuid or its
	// name, and a member's is a uuid, username or machine user name (#1133),
	// each resolved after the all-scope check.
	CreateGroup(ctx context.Context, actorID string, spec GroupSpec, action scope.Set) (*Group, error)
	ListGroups(ctx context.Context, read scope.Set) ([]Group, error)
	GetGroup(ctx context.Context, ref string, read scope.Set) (*Group, error)
	UpdateGroup(ctx context.Context, actorID, ref string, patch GroupPatch, action scope.Set) (*Group, error)
	// RenameGroup moves the group's name. Its own function, not a patch field,
	// because a rename breaks the references an operator stored outside this
	// system; the API gates it on user_group:rename.
	RenameGroup(ctx context.Context, actorID, ref, newName string, action scope.Set, validateOnly bool) (*Group, error)
	DeleteGroup(ctx context.Context, actorID, ref string, action scope.Set) error
	AddGroupMember(ctx context.Context, actorID, groupRef, userRef string, action scope.Set, covers RoleCover) error
	RemoveGroupMember(ctx context.Context, actorID, groupRef, userRef string, action scope.Set) error
	ListGroupMembers(ctx context.Context, groupRef string, read scope.Set) ([]GroupMember, error)
	ListGroupsForUser(ctx context.Context, userID string, read scope.Set) ([]Group, error)
	CreateGroupGrant(ctx context.Context, actorID, groupRef string, spec GrantSpec, action scope.Set) (*Grant, error)
	RevokeGroupGrant(ctx context.Context, actorID, groupRef, grantID string, action scope.Set) error
	ListGroupGrants(ctx context.Context, groupRef string, read scope.Set) ([]Grant, error)
	// Identity provider group mappings (#2363, ADR-2361 point 4): a groups
	// claim value from an issuer maps to a group; an empty issuer is the
	// configured provider's.
	ListGroupIdPMappings(ctx context.Context, groupRef string, read scope.Set) ([]GroupIdPMapping, error)
	CreateGroupIdPMapping(ctx context.Context, actorID, groupRef, issuer, claimValue string, action scope.Set, covers RoleCover) (*GroupIdPMapping, error)
	DeleteGroupIdPMapping(ctx context.Context, actorID, groupRef, mappingID string, action scope.Set) error
	// SetUserActive enables or disables a user (soft), audited. Requires
	// an all-scope grant. Disabling the last active owner is ErrLastOwner; a
	// disabled user cannot authenticate.
	SetUserActive(ctx context.Context, actorID, id string, active bool, action scope.Set) error
	// ArchiveUser soft-deletes a user (hidden from the directory, cannot
	// authenticate, reversible); RestoreUser reverses it; PurgeUser
	// hard-deletes an archived one (ErrNotArchived if not archived first, the
	// hard gate). All require an all-scope grant; archiving the last active owner
	// is ErrLastOwner. Purge preserves the audit trail (denormalized actor label).
	ArchiveUser(ctx context.Context, actorID, id string, action scope.Set) error
	RestoreUser(ctx context.Context, actorID, id string, action scope.Set) error
	PurgeUser(ctx context.Context, actorID, id string, action scope.Set) error
	// SetUserPassword resets a person's password by id (an admin action,
	// audited as the admin), requiring an all-scope grant. Unknown id is ErrUserNotFound.
	// It also revokes every one of the target's bearer credentials (force logout).
	SetUserPassword(ctx context.Context, actorID, id, encoded string, action scope.Set) error
	// SetOwnAvatar / ClearOwnAvatar write or clear the caller's own profile picture
	// (a normalized base64 JPEG), audited as the caller. No capability is required;
	// the caller resolves from their session.
	SetOwnAvatar(ctx context.Context, userID, jpegB64 string) error
	ClearOwnAvatar(ctx context.Context, userID string) error
	// SetUserAvatar / ClearUserAvatar write or clear another user's
	// profile picture (an admin action, audited as the actor), requiring an all-scope
	// grant. An unknown id is ErrUserNotFound; a non-all scope is ErrUserForbidden.
	SetUserAvatar(ctx context.Context, actorID, id, jpegB64 string, action scope.Set) error
	ClearUserAvatar(ctx context.Context, actorID, id string, action scope.Set) error
	// GetPersonAvatar returns a human's profile picture as a base64 JPEG. The bool is
	// false (with no error) when the human has no picture; an unknown id is
	// ErrUserNotFound. Unscoped: it backs the self read (the caller's own row).
	GetPersonAvatar(ctx context.Context, id string) (string, bool, error)
	// GetUserAvatar is the admin read of another user's profile picture: it
	// applies the same all-scope invariant as the rest of the directory (a non-all
	// scope is ErrUserForbidden), then delegates to GetPersonAvatar.
	GetUserAvatar(ctx context.Context, id string, action scope.Set) (string, bool, error)
	// RevokeBearer deletes the bearer credential with the given sha256 hash
	// (session logout). A no-op if none matches.
	RevokeBearer(ctx context.Context, hash []byte) error
	// ListBearerCredentials returns a user's own bearer credentials (login
	// sessions and API tokens) with their non-secret metadata (id, prefix,
	// created_at, expires_at), newest first; the secret hash is never returned.
	// currentHash (the sha256 of the request's own token) is compared only in SQL to
	// flag the current credential. It backs a signed-in user viewing their sessions.
	ListBearerCredentials(ctx context.Context, userID string, currentHash []byte) ([]BearerCredential, error)
	// RevokeBearerByID deletes one bearer credential by id, scoped to the owning
	// user (so a caller revokes only their own). Returns false when nothing
	// matched (wrong/already-revoked id, another user's credential, or a
	// malformed id). actorID is who revokes, the actor of the audit row a token's
	// revoke writes (#1162).
	RevokeBearerByID(ctx context.Context, actorID, userID, credentialID string) (bool, error)
	// RevokeBearersByPurpose deletes every one of a user's bearer credentials of
	// the given purpose ('session' or 'token'), scoped to the owning user, and
	// returns the count deleted. It backs the admin "revoke all sessions" / "revoke
	// all tokens" blade actions: end all of one kind at once without touching the other.
	RevokeBearersByPurpose(ctx context.Context, actorID, userID, purpose string) (int, error)
	// RevokeBearersByPurposeExcept is RevokeBearersByPurpose keeping any credential
	// whose sha256 secret hash is in keep (empty keep is the plain bulk revoke). It backs
	// "revoke my OTHER sessions" on a password change and the self-service "revoke all
	// sessions" that keeps the session the caller is on, tokens untouched.
	RevokeBearersByPurposeExcept(ctx context.Context, actorID, userID, purpose string, keep [][]byte) (int, error)
	// RegisterOAuthClient stores a self-registered OAuth client (#2048) and
	// prunes the ones that never reached a token.
	RegisterOAuthClient(ctx context.Context, name string, redirectURIs []string) (OAuthClient, error)
	// GetOAuthClient returns a registered OAuth client, false when there is none.
	GetOAuthClient(ctx context.Context, id string) (OAuthClient, bool, error)
	// GetOAuthClientByURL returns the client a metadata document URL names
	// (#2074), false when its document has not been read.
	GetOAuthClientByURL(ctx context.Context, metadataURL string) (OAuthClient, bool, error)
	// UpsertOAuthMetadataClient stores what a client's metadata document says,
	// keyed by its URL, and marks it fetched now.
	UpsertOAuthMetadataClient(ctx context.Context, metadataURL, name string, redirectURIs []string) (OAuthClient, error)
	// CreateOAuthCode stores the authorization code a person's consent produced.
	CreateOAuthCode(ctx context.Context, c OAuthCode) error
	// ConsumeOAuthCode deletes and returns a live code, false when there is none.
	ConsumeOAuthCode(ctx context.Context, hash []byte) (OAuthCode, bool, error)
	// IssueOAuthToken mints a client's MCP-only agent token for a person,
	// replacing the client's earlier token for them; both audited as theirs.
	IssueOAuthToken(ctx context.Context, spec OAuthTokenIssue) error
	// RefreshOAuthToken spends a client's refresh token and rotates its grant
	// (#2073); a spent token presented again ends the grant.
	RefreshOAuthToken(ctx context.Context, spec OAuthRefresh) (OAuthRefreshOutcome, error)
	// AnyPerson reports whether any person exists (drives the login
	// screen's bootstrap hint).
	AnyPerson(ctx context.Context) (bool, error)
	// EnsurePlatformGuest seeds the platform guest (#3226) when none exists;
	// PlatformGuest loads it for a guest session; GuestEnabled reads whether
	// guest sign-in is on.
	EnsurePlatformGuest(ctx context.Context) error
	PlatformGuest(ctx context.Context) (*User, error)
	GuestEnabled(ctx context.Context) (bool, error)
	// TrimSessions keeps a user's newest keep live sessions (#3226).
	TrimSessions(ctx context.Context, userID string, keep int) error
	// ListRoles returns every role, for building the in-process role index.
	ListRoles(ctx context.Context) ([]Role, error)
	// ListAuditLog returns recent audit rows (newest first) for the audit read
	// surface, resolving actor and real-actor usernames. The log is fleet-wide, so
	// read must be an all-scope set (ErrAuditForbidden otherwise).
	ListAuditLog(ctx context.Context, f AuditFilter, read scope.Set) ([]AuditEntry, error)
	// WriteAuthEventFor records an auth event (login, logout, revoke) in the audit
	// trail with optional target attribution, off the read/no-tx auth paths.
	WriteAuthEventFor(ctx context.Context, actorID, verb, resource, resourceID string) error
	// WriteAuthEvent records an auth event (login, logout) in the audit trail, off
	// the read/no-tx auth paths.
	WriteAuthEvent(ctx context.Context, actorID, verb string) error
	// UpsertLocationType installs or updates a shipped (official) location type
	// by name, the boot-seed phase's write. Idempotent and AUTHORITATIVE, so a
	// value a release withdraws is withdrawn from a fleet that already seeded
	// it (#703); an operator's version of the row lives in catalog_shadow and
	// is resolved over it, never stomped by this.
	UpsertLocationType(ctx context.Context, lt LocationType) error
	// ListLocationTypes returns every location type, alphabetically by label,
	// each resolved over its operator shadow. GetLocationType resolves one.
	ListLocationTypes(ctx context.Context) ([]LocationType, error)
	GetLocationType(ctx context.Context, ref string) (*LocationType, error)
	// The location_type catalog CRUD (capability-only, unscoped). Create writes a
	// custom (official=false) row; an update of a shipped row FORKS it into
	// catalog_shadow (ADR-0095) and RestoreLocationType discards the fork;
	// delete refuses an official row and one still referenced by a location.
	CreateLocationType(ctx context.Context, actorID string, lt LocationType) (*LocationType, error)
	UpdateLocationType(ctx context.Context, actorID, ref string, patch LocationTypePatch) (*LocationType, error)
	RestoreLocationType(ctx context.Context, actorID, ref string) (*LocationType, error)
	DeleteLocationType(ctx context.Context, actorID, ref string) error

	// ResolveActionTarget resolves a mutation's target on a tree tier
	// ("component", "system", "location") with the read-then-action split, and
	// returns the row's id. It is the seam for the routes that resolve their own
	// target at the API layer because the write behind them takes no scope: the
	// alarm verbs and the system-slot declarations. read must be the caller's own
	// <kind>:read, which is what makes the 403 safe to give.
	ResolveActionTarget(ctx context.Context, ownerKind, ref string, read, action scope.Set) (string, error)

	// InScopeIDs reports which of the candidate row ids of a tree resource
	// (location/system/component) are inside a resolved scope, applying the same
	// subtree/exclude-root logic the enforcement uses. It backs per-row UI action
	// gating (one query per action scope answers a whole page).
	InScopeIDs(ctx context.Context, resource string, ids []string, set scope.Set) (map[string]bool, error)
	// SharedBeyondReach reports which of the components are in more than one
	// system, with one of those outside set, the scope of the right to delete or
	// move them: the delete and the move refuse these (ErrSharedComponent).
	SharedBeyondReach(ctx context.Context, components []string, set scope.Set) (map[string]bool, error)
	// ComponentNames answers each component id's current name, for a read that
	// names the component a row came through by id (a log line's managed_by,
	// #3739). It does no scope check: the caller scrubs the id it hands on, as
	// a value's origin does.
	ComponentNames(ctx context.Context, ids []string) (map[string]string, error)
	// UpstreamThroughs answers how each upstream component relates to an owner
	// it reported on (manages, schedules), for a read that names it managed by
	// or scheduled by (#3739). A pair is {upstream component id, owner id}, the
	// owner a component or a system; a pair with no relationship is left out.
	UpstreamThroughs(ctx context.Context, pairs [][2]string) (map[[2]string]string, error)
	// EntityLabels answers the label of each component or system id that has
	// one, for a read that names the other end of a relationship by what an
	// operator reads (#3739). An id with no label, or that is neither, is left
	// out. No scope check: the caller decides what it may show.
	EntityLabels(ctx context.Context, ids []string) (map[string]string, error)
	// RootAlarms answers what each alarm among ids says of itself (its message
	// and times), for a read that names the alarm that caused another. No scope
	// check: the caller passes only the roots its reader may open (#3869).
	RootAlarms(ctx context.Context, ids []string) (map[string]RootAlarm, error)
	ReasonReads(ctx context.Context, alarmIDs []string, read scope.Set) (map[string]bool, error)

	// The location CRUD surface. Every method takes the caller's resolved scope
	// (a required input, so no path queries unscoped), expands it to a row filter,
	// and writes the audit row in the mutating transaction. The read/action split
	// drives the non-disclosing 404 versus the 403.
	ListLocations(ctx context.Context, read scope.Set) ([]Location, error)
	GetLocation(ctx context.Context, name string, read scope.Set) (*Location, error)
	CreateLocation(ctx context.Context, actorID string, spec LocationSpec, read, create scope.Set) (*Location, error)
	UpdateLocation(ctx context.Context, actorID, name string, patch LocationPatch, read, action scope.Set) (*Location, error)
	// RenameLocation moves the location's name, scoped exactly as the update is.
	// Its own function, not a patch field, because a rename breaks the references
	// an operator stored outside this system; the API gates it on location:rename.
	RenameLocation(ctx context.Context, actorID, name, newName string, read, action scope.Set, validateOnly bool) (*Location, error)
	// MoveLocation re-parents the location, scoped exactly as the update is. Its
	// own function, not a patch field (#627 Task 13), because a placement change
	// is an authorization act; the API gates it on location:move. A reparent
	// recomputes health over BOTH ancestor chains, the one it joined and the one
	// it left, inside its own transaction (#642): a location's rollup folds every
	// system in its own subtree, so the move carries that contribution across.
	MoveLocation(ctx context.Context, actorID, name string, move LocationMove, read, action scope.Set) (*Location, error)
	// ResetLocationName is the location's half of the name pen (#686). It
	// refuses today (ErrLocationTypeNoNameRule, a 422): the verb exists on all
	// three trees so the contract is one shape, and a location has no stem
	// source to mint from until #687 gives its type a name rule. The API gates
	// it on location:rename, exactly as the component and system verbs are.
	ResetLocationName(ctx context.Context, actorID, name string, read, action scope.Set) (*Location, error)
	LocationNameTaken(ctx context.Context, name string, parentRef *string, read scope.Set) (bool, error)
	DeleteLocation(ctx context.Context, actorID, name string, read, action scope.Set) error

	// The system tier: the standard catalog (the contract a system is built to,
	// the system-side counterpart of product) and scoped CRUD, mirroring locations.
	UpsertStandard(ctx context.Context, st Standard) error
	// CreateStandardFromTemplate writes a whole standard from a template in one
	// transaction, audited once as a create carrying from_template, the template (#827).
	CreateStandardFromTemplate(ctx context.Context, actorID string, f StandardFromTemplate) (*Standard, error)
	ListStandards(ctx context.Context) ([]Standard, error)
	GetStandard(ctx context.Context, id string) (*Standard, error)
	CreateStandard(ctx context.Context, actorID string, st Standard) (*Standard, error)
	UpdateStandard(ctx context.Context, actorID, id string, patch StandardPatch) (*Standard, error)
	DeleteStandard(ctx context.Context, actorID, id string) error
	ListSystems(ctx context.Context, read scope.Set) ([]System, error)
	GetSystem(ctx context.Context, name string, read scope.Set) (*System, error)
	// CreateSystem takes the caller's location:read scope alongside its create
	// scope: the location it binds is cross-tier, and the label it stamps reads
	// that location's own, so the placement resolves within the scope that says
	// whether this caller may READ it (#700). read is the caller's system:read,
	// which decides only which refusal a parent outside create is owed (#1964).
	// CreateSystem and UpdateSystem honor WithDryRun.
	CreateSystem(ctx context.Context, actorID string, spec SystemSpec, read, create, locationRead scope.Set) (*System, error)
	UpdateSystem(ctx context.Context, actorID, name string, patch SystemPatch, read, action scope.Set) (*System, error)
	// RenameSystem moves the system's name, scoped exactly as the update is. Its
	// own function, not a patch field, because a rename breaks the references an
	// operator stored outside this system; the API gates it on system:rename.
	RenameSystem(ctx context.Context, actorID, name, newName string, read, action scope.Set, validateOnly bool) (*System, error)
	// MoveSystem relocates and/or re-parents the system, scoped exactly as the
	// update is. Its own function, not a patch field (#627 Task 13), because a
	// placement change is an authorization act; the API gates it on system:move.
	// locationRead guards the destination, the same way it guards a create's
	// (#700): a relocate restamps the label from the location it moves to.
	MoveSystem(ctx context.Context, actorID, name string, move SystemMove, read, action, locationRead scope.Set) (*System, error)
	// ResetSystemName hands the pen back to the platform (#686): it regenerates
	// the system's name from its current system_type and placement, the same
	// rule CreateSystem applies when no name is given (the type's stem plus the
	// lowest free ordinal, bare for the first of that stem in the bucket), and
	// marks it name_generated again, whether or not it already was. The API
	// gates it on system:rename, the existing token whose blast radius
	// (changing the name) this is exactly.
	ResetSystemName(ctx context.Context, actorID, name string, read, action scope.Set) (*System, error)
	SystemNameTaken(ctx context.Context, name string, parentRef, locationRef *string, read, locationRead scope.Set) (bool, error)
	DeleteSystem(ctx context.Context, actorID, name string, read, action scope.Set) error

	// The component tier: a type catalog and scoped CRUD, on the same helpers.
	ListComponents(ctx context.Context, read scope.Set) ([]Component, error)
	GetComponent(ctx context.Context, name string, read scope.Set) (*Component, error)
	// ListComponentEndpoints returns a component's interfaces (the reachability
	// panel's rows). Not scope-injected: the caller gates on the component being
	// in read scope first, then reads its interfaces by the verified name.
	ListComponentEndpoints(ctx context.Context, componentName string) ([]ComponentEndpoint, error)
	// ComponentEndpointNames is a component's endpoint names, sorted, by the
	// component's id: one indexed read, for the push route's check that an
	// observation's instance names an endpoint on its owner (ADR-0456). Not
	// scope-injected: the caller has resolved the component through scope.
	ComponentEndpointNames(ctx context.Context, componentID string) ([]string, error)
	// CreateComponent takes the caller's placement scopes alongside its create
	// scope. They are cross-tier and deliberately not the same action: the label
	// it stamps reads the location's label, so naming a location is a read of it
	// (#700), while naming a system INSERTS that system's primary membership, the
	// row the membership route writes under system:update (#707). The system
	// reference takes TWO sets, because the authority the bind needs and the
	// refusal the caller is owed are different questions: system:update decides
	// whether the bind happens, system:read decides whether a refusal may name the
	// row or has to pretend it is absent. read is the caller's component:read,
	// which plays the same part for the parent (#1964).
	CreateComponent(ctx context.Context, actorID string, spec ComponentSpec, read, create, locationRead, systemRead, systemUpdate scope.Set) (*Component, error)
	UpdateComponent(ctx context.Context, actorID, name string, patch ComponentPatch, read, action scope.Set) (*Component, error)
	// RenameComponent moves the component's name, scoped exactly as the update is.
	// Its own function, not a patch field, because a rename breaks the references
	// an operator stored outside this system; the API gates it on component:rename.
	RenameComponent(ctx context.Context, actorID, name, newName string, read, action scope.Set, validateOnly bool) (*Component, error)
	// MoveComponent relocates and/or re-parents the component, scoped exactly as
	// the update is. Its own function, not a patch field (#627 Task 13), because
	// a placement change is an authorization act; the API gates it on
	// component:move.
	// locationRead guards the destination, the same way it guards a create's
	// (#700): a relocate restamps the label from the location it moves to.
	MoveComponent(ctx context.Context, actorID, name string, move ComponentMove, read, action, locationRead scope.Set) (*Component, error)
	// ResetComponentName hands the pen back to the platform (#627 Task 14): it
	// regenerates the component's name from its current type and placement,
	// the same <stem>-<n> rule CreateComponent applies when no name is given,
	// and marks it name_generated again, whether or not it already was. The
	// API gates it on component:rename, the existing token whose blast radius
	// (changing the name) this is exactly.
	ResetComponentName(ctx context.Context, actorID, name string, read, action scope.Set) (*Component, error)
	ComponentNameTaken(ctx context.Context, name string, parentRef, locationRef *string, read, locationRead scope.Set) (bool, error)
	DeleteComponent(ctx context.Context, actorID, name string, read, action scope.Set, edits Edits) error
	// PreviewDeleteComponent and PreviewDeleteOutpost say how many components and
	// systems hold history that goes with the delete (#3820): what a person is
	// warned of before they confirm it. A count, never their names.
	PreviewDeleteComponent(ctx context.Context, name string, read, action scope.Set, edits Edits) (HistoryLost, error)
	PreviewDeleteOutpost(ctx context.Context, name string, read, action scope.Set, edits Edits) (HistoryLost, error)
	// DeleteBlockersOf names what stands in the way of a refused delete of a
	// component, system or location (#2463): the rows the caller may read on
	// each blocker's own kind, and a count of the rest. Read-only.
	DeleteBlockersOf(ctx context.Context, kind, ref string, readOf func(kind string) scope.Set) (*DeleteBlockers, error)

	// The component_make catalog: a flat manufacturer catalog (Cisco,
	// Crestron, ...), same shape and official-read-only guard as the type
	// catalogs above but with no tree and no in-use delete guard in this
	// slice (component_model will reference it later).
	UpsertVendor(ctx context.Context, v Vendor) error
	ListVendors(ctx context.Context) ([]Vendor, error)
	GetVendor(ctx context.Context, id string) (*Vendor, error)
	CreateVendor(ctx context.Context, actorID string, v Vendor) (*Vendor, error)
	UpdateVendor(ctx context.Context, actorID, id string, patch VendorPatch) (*Vendor, error)
	DeleteVendor(ctx context.Context, actorID, id string) error
	UpsertDriver(ctx context.Context, d Driver) error
	ListDrivers(ctx context.Context) ([]Driver, error)
	GetDriver(ctx context.Context, id string) (*Driver, error)
	// DriverKeyLists resolves each driver's stars (#3069) and identity (#4039)
	// along the search path, keyed by driver id: derived from the spec on read,
	// never stored.
	DriverKeyLists(ctx context.Context, drivers []Driver) (map[string]driver.KeyLists, error)
	CreateDriver(ctx context.Context, actorID string, d Driver) (*Driver, error)
	UpdateDriver(ctx context.Context, actorID, id string, patch DriverPatch) (*Driver, error)
	DeleteDriver(ctx context.Context, actorID, id string) error

	// The component_type catalog: the hierarchical taxonomy a product is
	// classified by (mic, camera, wireless-mic under mic). ResolveTypeFacts
	// and TypeIsWithin read the ancestor chain in one recursive query and fold it in Go.
	// ReconcileReservedKeys makes reserved_key exactly names (#1447): the
	// boot seed mirrors writerclass.ReservedNames() into it on every start, so
	// the signal catalogs' search path refuses a reserved key both tiers hold,
	// as ResolveNameLane does. A name no longer reserved is deleted.
	ReconcileReservedKeys(ctx context.Context, names []string) error
	// The global tier of the label rules (#682): one row per entity kind,
	// its shipped default rewritten authoritatively on every boot and an
	// operator's override left alone, which is why they are two columns.
	UpsertLabelRuleDefault(ctx context.Context, kind, rule string) error
	ListLabelRules(ctx context.Context) ([]LabelRule, error)
	GetLabelRule(ctx context.Context, kind string) (*LabelRule, error)
	SetLabelRule(ctx context.Context, actorID, kind, rule string) (*LabelRule, error)

	// The bulk recompute (#685), the verb a rule change is applied through.
	// PreviewLabelRecompute lists exactly the rows an apply would change and
	// leaves the fleet as it found it; RecomputeLabels applies and returns
	// what it changed. Both take the same two scopes, because a preview that
	// selected on a wider one would promise rows the apply then refuses, and a
	// location recompute reports the components and systems its new location
	// labels stale.
	PreviewLabelRecompute(ctx context.Context, kind string, read, action scope.Set) ([]LabelChange, error)
	RecomputeLabels(ctx context.Context, actorID, kind string, read, action scope.Set) ([]LabelChange, error)

	// The draft render (#699, #702): the name and the label a create WOULD
	// stamp, for a form that shows the operator what the platform is about to
	// produce. It allocates nothing (it READS the lowest free ordinal rather
	// than minting one), which is what separates it from the preview ADR-0104
	// refused; see label_draft.go. Each takes the same scopes its own create
	// takes, in the same order, because it resolves the same references: the
	// parent decides the bucket the ordinal is read from, and the location and
	// system decide what the rendered string may contain. read is the tier's
	// own read scope, which decides the parent's refusal as the create's does.
	RenderComponentDraftLabel(ctx context.Context, draft ComponentLabelDraft, read, create, locationRead, systemRead, systemUpdate scope.Set) (DraftLabel, error)
	RenderSystemDraftLabel(ctx context.Context, draft SystemLabelDraft, read, create, locationRead scope.Set) (DraftLabel, error)
	RenderLocationDraftLabel(ctx context.Context, draft LocationLabelDraft, read, create scope.Set) (DraftLabel, error)

	UpsertComponentType(ctx context.Context, ct ComponentType) (uuid.UUID, error)
	ListComponentTypes(ctx context.Context) ([]ComponentType, error)
	GetComponentType(ctx context.Context, ref string) (*ComponentType, error)
	CreateComponentType(ctx context.Context, actorID string, ct ComponentType) (*ComponentType, error)
	// UpdateComponentType forks a shipped (official) row rather than writing
	// it, and RestoreComponentType discards that fork (#655, ADR-0095).
	UpdateComponentType(ctx context.Context, actorID, ref string, patch ComponentTypePatch) (*ComponentType, error)
	RestoreComponentType(ctx context.Context, actorID, ref string) (*ComponentType, error)
	DeleteComponentType(ctx context.Context, actorID, ref string) error
	ResolveTypeFacts(ctx context.Context, id uuid.UUID) (stem, icon, abbrev string, tags []string, err error)
	TypeIsWithin(ctx context.Context, id, ancestor uuid.UUID) (bool, error)

	// The system_type catalog: the taxonomy of what a system is for
	// (meeting, teaching, signage), the system-side
	// counterpart of component_type and a different question from standard,
	// which stays the contract a system is built to.
	// ResolveSystemTypeFacts walks the tree in Go; no DB logic.
	UpsertSystemType(ctx context.Context, st SystemType) (uuid.UUID, error)
	ListSystemTypes(ctx context.Context) ([]SystemType, error)
	GetSystemType(ctx context.Context, ref string) (*SystemType, error)
	CreateSystemType(ctx context.Context, actorID string, st SystemType) (*SystemType, error)
	UpdateSystemType(ctx context.Context, actorID, ref string, patch SystemTypePatch) (*SystemType, error)
	DeleteSystemType(ctx context.Context, actorID, ref string) error
	ResolveSystemTypeFacts(ctx context.Context, id uuid.UUID) (stem, icon, abbrev string, err error)

	UpsertProduct(ctx context.Context, m Product) error
	ListProducts(ctx context.Context) ([]Product, error)
	// ListProductsDeclaring is ListProducts narrowed to the products whose contract
	// declares the named metric (lane "metric") or property (lane "property").
	ListProductsDeclaring(ctx context.Context, lane, name string) ([]Product, error)
	GetProduct(ctx context.Context, id string) (*Product, error)
	CreateProduct(ctx context.Context, actorID string, m Product) (*Product, error)
	// UpdateProduct honors WithDryRun.
	UpdateProduct(ctx context.Context, actorID, id string, patch ProductPatch) (*Product, error)
	DeleteProduct(ctx context.Context, actorID, id string) error

	// RenameCatalog moves a catalog row's name (vendor, driver, product,
	// standard, location_type; #555, ADR-0555), addressed by name or uuid, and
	// returns its uuid. Official rows keep their names; the rename is audited
	// in its transaction and carries any by-value reference along.
	RenameCatalog(ctx context.Context, actorID, table, ref, newName string) (string, error)

	// The interface tier: operator CRUD over placement-bound connections. An
	// interface is not a scope-tree entity of its own; it hangs off a component
	// (endpoint.component), so every method's scope cascades THROUGH that component
	// (a component-tier scope.Set, from applicableKinds). A component-less
	// (server-hosted) endpoint is reachable only under an all scope. The read/action
	// split drives the non-disclosing 404 versus 403. An endpoint reference is its
	// uuid or `<component>/<endpoint name>` (#1133), resolved within the read scope
	// and then checked exactly as a uuid is.
	ListEndpoints(ctx context.Context, read scope.Set) ([]Endpoint, error)
	GetEndpoint(ctx context.Context, ref string, read scope.Set) (*Endpoint, error)
	// CreateEndpoint honors WithDryRun.
	CreateEndpoint(ctx context.Context, actorID string, spec EndpointSpec, create scope.Set) (*Endpoint, error)
	UpdateEndpoint(ctx context.Context, actorID, ref string, patch EndpointPatch, read, action scope.Set) (*Endpoint, error)
	// RetryEndpoint is an operator's retry of the endpoint's held session
	// (#1049): it moves the endpoint's revision, which wakes a rejected
	// session for one attempt, and is audited.
	// pin, when set, is the key the operator now trusts (a replaced
	// component's ssh host key, or a tls certificate's public key),
	// declared as the endpoint's pin.
	RetryEndpoint(ctx context.Context, actorID, ref string, pin RetryPin, read, action scope.Set) (*Endpoint, error)
	DeleteEndpoint(ctx context.Context, actorID, ref string, read, action scope.Set) error
	// DriverSpecFindings checks a spec by the write-time rules and writes
	// nothing (#1163): no findings is a spec a save accepts.
	DriverSpecFindings(ctx context.Context, raw []byte) ([]driver.Finding, error)
	// PlanDriverPreview plans a preview: the tasks an outpost runs to read a
	// spec's polls once against a target, secrets unsealed only where the
	// caller may bind them (#2047), the asking audited (#1163).
	PlanDriverPreview(ctx context.Context, actorID string, in PreviewInput) (*PreviewPlan, error)
	// PlanEndpointRun resolves an attached endpoint's poll for a run now,
	// under the caller's read and run scopes, the asking audited (#1163).
	PlanEndpointRun(ctx context.Context, actorID, ref, poll string, read, action scope.Set) (*EndpointPoll, error)

	// The task tier: read-only over DERIVED collection work. A task is not
	// operator-authored: it is derived when an interface is created (the outpost's
	// unit of work over that connection) and carries no outpost column (its placement
	// projects from the interface). Reads cascade through the interface's owning
	// component, the same component-tier cascade as the interface itself.
	ListTasks(ctx context.Context, read scope.Set) ([]Task, error)
	GetTask(ctx context.Context, id string, read scope.Set) (*Task, error)

	// The collection catalogs: fleet-wide reference data (no scope.Set),
	// seeded official and operator-extensible at org/template scope later.
	UpsertPropertyType(ctx context.Context, prop PropertyType) error
	ListPropertyTypes(ctx context.Context) ([]PropertyType, error)
	GetPropertyType(ctx context.Context, name string) (*PropertyType, error)
	CreatePropertyType(ctx context.Context, actorID string, spec PropertyTypeSpec) (*PropertyType, error)
	UpdatePropertyType(ctx context.Context, actorID, name string, patch PropertyTypePatch) (*PropertyType, error)
	DeletePropertyType(ctx context.Context, actorID, name string) error
	// The metric_type catalog (#587): the numeric lane of the catalog, split
	// from property_type so the numeric facts (unit, precision) live with the
	// series keys they describe.
	UpsertMetricType(ctx context.Context, mt MetricType) error
	ListMetricTypes(ctx context.Context) ([]MetricType, error)
	GetMetricType(ctx context.Context, name string) (*MetricType, error)
	CreateMetricType(ctx context.Context, actorID string, spec MetricTypeSpec) (*MetricType, error)
	UpdateMetricType(ctx context.Context, actorID, name string, patch MetricTypePatch) (*MetricType, error)
	DeleteMetricType(ctx context.Context, actorID, name string) error

	// The event_type catalog (ADR-0063 #395): the occurrence keyspace, the twin of
	// property_type. Seeded official and operator-extensible; a registered event_type
	// name routes an occurrence to the event sink.
	// Event rules (#918): read like a catalog, written with an all-scope
	// grant; official rules read-only. A read's visible set is the caller's
	// component read scope, which fences the live state (counts, open alarms,
	// streaks) to the components it admits.
	ListEventRules(ctx context.Context, visible scope.Set) ([]EventRule, error)
	GetEventRule(ctx context.Context, name string, visible scope.Set) (*EventRule, error)
	CreateEventRule(ctx context.Context, actorID string, spec EventRuleSpec, create scope.Set) (*EventRule, error)
	UpdateEventRule(ctx context.Context, actorID, name string, patch EventRulePatch, action scope.Set) (*EventRule, error)
	// RenameEventRule moves an operator rule's name; every reference holds
	// its uuid, so nothing inside the platform moves with it.
	RenameEventRule(ctx context.Context, actorID, name, newName string, action scope.Set) (*EventRule, error)
	DeleteEventRule(ctx context.Context, actorID, name string, action scope.Set) error
	// Event rule bindings (#3252): a rule applies where a binding reaches,
	// a product, a component or a transport, and a binding
	// may override the rule there. A component binding takes the caller's
	// component update scope (read picks the refusal); a binding is addressed
	// by its uuid or by its point (product:<name>, component:<name>,
	// transport:<name>).
	ListEventRuleBindings(ctx context.Context, rule string, visible scope.Set) ([]EventRuleBinding, error)
	GetEventRuleBinding(ctx context.Context, rule, ref string, visible scope.Set) (*EventRuleBinding, error)
	CreateEventRuleBinding(ctx context.Context, actorID, rule string, spec EventRuleBindingSpec, read, action scope.Set) (*EventRuleBinding, error)
	UpdateEventRuleBinding(ctx context.Context, actorID, rule, binding string, patch EventRuleBindingPatch, read, action scope.Set) (*EventRuleBinding, error)
	DeleteEventRuleBinding(ctx context.Context, actorID, rule, binding string, read, action scope.Set) error
	// EffectiveEventRulesForProduct and EffectiveEventRulesForComponent read
	// the rules bound there as their bindings make them, each field marked
	// with where it came from.
	EffectiveEventRulesForProduct(ctx context.Context, product string) ([]EffectiveEventRule, error)
	EffectiveEventRulesForComponent(ctx context.Context, component string, read scope.Set) ([]EffectiveEventRule, error)
	// BindOfficialEventRules binds each official rule to the products of a
	// namespace reporting its key (nil products: every builtin one; else only
	// those named), or a probe rule to every dialed transport, insert only:
	// the boot seed (builtin) and the lab (its own local products).
	BindOfficialEventRules(ctx context.Context, namespace string, products []string) error
	// UnboundOfficialEventRules names the official rules no binding reaches.
	UnboundOfficialEventRules(ctx context.Context) ([]string, error)
	// Calc rules (#995, #3256): two catalogs by the tier they compute on
	// (kind: component or system), read like a catalog, written with an
	// all-scope grant; official rules read-only. A ref is a rule's name or
	// uuid.
	ListCalcRules(ctx context.Context, kind string) ([]CalcRule, error)
	GetCalcRule(ctx context.Context, kind, ref string) (*CalcRule, error)
	CreateCalcRule(ctx context.Context, actorID string, spec CalcRuleSpec, create scope.Set) (*CalcRule, error)
	UpdateCalcRule(ctx context.Context, actorID, kind, ref string, patch CalcRulePatch, action scope.Set) (*CalcRule, error)
	RenameCalcRule(ctx context.Context, actorID, kind, ref, newName string, action scope.Set) (*CalcRule, error)
	DeleteCalcRule(ctx context.Context, actorID, kind, ref string, action scope.Set) error
	// Calc rule bindings (#3256): where a rule computes, a product or
	// component for a component rule, a standard or system for a system
	// rule, with overrides; and the effective rules at a point or an owner.
	ListCalcRuleBindings(ctx context.Context, kind, rule string, visible scope.Set) ([]CalcRuleBinding, error)
	GetCalcRuleBinding(ctx context.Context, kind, rule, ref string, visible scope.Set) (*CalcRuleBinding, error)
	CreateCalcRuleBinding(ctx context.Context, actorID, kind, rule string, spec CalcRuleBindingSpec, read, action, compRead scope.Set) (*CalcRuleBinding, error)
	UpdateCalcRuleBinding(ctx context.Context, actorID, kind, rule, binding string, patch CalcRuleBindingPatch, read, action, compRead scope.Set) (*CalcRuleBinding, error)
	DeleteCalcRuleBinding(ctx context.Context, actorID, kind, rule, binding string, read, action scope.Set) error
	EffectiveCalcRulesForPoint(ctx context.Context, kind, point string) ([]EffectiveCalcRule, error)
	EffectiveCalcRulesForOwner(ctx context.Context, kind, owner string, read scope.Set) ([]EffectiveCalcRule, error)
	// RuleBindOptions is the points of one kind (product, component,
	// transport, standard, system) a rule of ruleKind (component-event,
	// component-calc, system-event, system-calc) fits, by the fit its bind
	// takes, in id order: every catalog row, every transport by name (an
	// event rule's alone), and the components or systems read admits.
	RuleBindOptions(ctx context.Context, ruleKind, rule, point string, read scope.Set) ([]string, error)
	// DrainCalcPending serves up to limit pending calc rule marks (#996):
	// reduce each rule's inputs on its owner and write the output.
	DrainCalcPending(ctx context.Context, limit int) (CalcDrain, error)
	// CalcTick is one pass of the evaluation pipeline's calc tick (#3249):
	// the server's tick calls it where it called DrainCalcPending.
	CalcTick(ctx context.Context) (CalcDrain, error)
	// CalcRuleCounts counts every calc rule's live state over the owners the
	// read scopes admit (#999), keyed by rule id.
	CalcRuleCounts(ctx context.Context, components, systems scope.Set) (map[string]CalcCounts, error)
	// CalcRuleState reads a calc rule's live state on the owners the
	// component and system read scopes admit (#998).
	CalcRuleState(ctx context.Context, kind, ref string, components, systems scope.Set, limit int) (*CalcRuleLive, error)
	// PreviewCalcRule computes a candidate calc rule on the owners it would
	// compute on in scope, writing nothing (#998).
	PreviewCalcRule(ctx context.Context, spec CalcRuleSpec, components, systems scope.Set) (*CalcPreview, error)
	// SampleKeyType reads which lane a sample key reads and, for a property,
	// its data type: what types an expression's value (#958).
	SampleKeyType(ctx context.Context, key string) (rules.Lane, string, error)
	// ResolveSampleKey finds a sample key by name (a property first, then a
	// metric) or by id, with its lane, data type, id and name (#1018).
	ResolveSampleKey(ctx context.Context, ref string) (SampleKeyRef, error)
	// PreviewEventRule judges a candidate rule over recent samples, writing
	// nothing (#959).
	PreviewEventRule(ctx context.Context, spec RulePreviewSpec, visible scope.Set) (*RulePreview, error)
	// EventRuleState reads a rule's live state: its open alarms and streaks.
	EventRuleState(ctx context.Context, name string, visible scope.Set) (*EventRuleLive, error)
	// UpsertEventRule installs an official rule from the boot seed.
	UpsertEventRule(ctx context.Context, spec EventRuleSpec) error
	// UpsertOfficialSystemEventRules installs the official system event
	// rules from the boot seed and binds each at the platform (#3656).
	UpsertOfficialSystemEventRules(ctx context.Context, specs []SystemEventRuleSpec) error
	// SweepEventRules acts on every rule streak held for its sustain at now.
	SweepEventRules(ctx context.Context, now time.Time) error
	// ReconcileEventRules re-judges the newest sample of every series that
	// took a sample past from, and corrects any rule state that disagrees
	// with it; it returns the mark to read past next.
	ReconcileEventRules(ctx context.Context, st *RuleReconcileState) error
	// The leases the server tier takes (ADR-0419 as amended, #3301): one row per
	// lease, taken, renewed and released by statements judged by the database
	// clock; the epoch is the fencing token. ReadLease reads one, ok false when
	// it was never taken.
	TakeLease(ctx context.Context, name, holder string, lease, every time.Duration) (epoch int64, ranAt time.Time, nextIn time.Duration, taken bool, err error)
	RenewLease(ctx context.Context, name, holder string, epoch int64, lease time.Duration, finished *time.Duration) (bool, error)
	ReleaseLease(ctx context.Context, name, holder string, epoch int64) error
	ReadLease(ctx context.Context, name string) (l Lease, ok bool, err error)
	// EndTableInstances is the table row lifecycle's sweep (#2887, ADR-2877
	// point 4): the missing rows past their table's expiry end at it, and
	// the rows of a table its driver no longer reads end now.
	EndTableInstances(ctx context.Context, now time.Time) (TableInstanceEnds, error)
	// EndInstance ends an instance of a component early, an operator's
	// audited write (#2887): every row of it a table of the component's
	// endpoints holds ends now, or with table, only that table read's row
	// (the architect's ruling of 2026-11-30 on #2910).
	EndInstance(ctx context.Context, actorID, componentRef, instance string, table *InstanceTableRef, read, action scope.Set) (*EndedInstance, error)
	// ComponentInstances is a component's instance read (#2889): each key
	// with more than one live or missing instance, or read from a table,
	// with those instances (ended ones left out); or key alone.
	ComponentInstances(ctx context.Context, componentRef, key string, read scope.Set) ([]KeyInstances, error)
	// The severity level catalog (#917): official levels from the boot seed,
	// operator levels created, renamed, recolored, re-ranked and deleted.
	UpsertSeverityLevel(ctx context.Context, l SeverityLevel) error
	ListSeverityLevels(ctx context.Context) ([]SeverityLevel, error)
	GetSeverityLevel(ctx context.Context, name string) (*SeverityLevel, error)
	// Writing a level takes an all-scope grant (its rank moves health
	// fleet-wide); else ErrSeverityLevelForbidden.
	CreateSeverityLevel(ctx context.Context, actorID string, l SeverityLevel, create scope.Set) (*SeverityLevel, error)
	UpdateSeverityLevel(ctx context.Context, actorID, name string, patch SeverityLevelPatch, action scope.Set) (*SeverityLevel, error)
	DeleteSeverityLevel(ctx context.Context, actorID, name string, action scope.Set) error
	// The schedule catalog (#4172): the hours a place is in service.
	// The built-in "always" comes from the boot seed; operator entries are
	// created, edited and deleted under an all-scope grant (one entry reaches
	// many places), else ErrScheduleForbidden.
	UpsertSchedule(ctx context.Context, s Schedule) error
	ListSchedules(ctx context.Context) ([]Schedule, error)
	GetSchedule(ctx context.Context, ref string) (*Schedule, error)
	CreateSchedule(ctx context.Context, actorID string, s Schedule, create scope.Set) (*Schedule, error)
	UpdateSchedule(ctx context.Context, actorID, ref string, patch SchedulePatch, action scope.Set) (*Schedule, error)
	DeleteSchedule(ctx context.Context, actorID, ref string, action scope.Set) error
	// Assigning one is the owner's own update permission, scoped to that
	// owner: a location, a system, or the platform (platform:update). The
	// closest assignment wins; ResolveServiceHours says which applies to a
	// location, system or component and where it comes from.
	SetServiceHours(ctx context.Context, actorID, kind, owner, schedule string, read, action scope.Set, canPlatform bool) (*ServiceHours, error)
	DeleteServiceHours(ctx context.Context, actorID, kind, owner string, read, action scope.Set) error
	EnsurePlatformServiceHours(ctx context.Context, schedule string) error
	GetPlatformServiceHours(ctx context.Context) (*ServiceHours, error)
	ResolveServiceHours(ctx context.Context, kind, id string, read scope.Set) (*ResolvedServiceHours, error)
	UpsertEventType(ctx context.Context, et EventType) error
	ListEventTypes(ctx context.Context) ([]EventType, error)
	// CatalogFingerprint digests the rows the ingest sample catalog is built
	// from, so the consumer rebuilds its catalog only when it changes (#1279).
	CatalogFingerprint(ctx context.Context) (string, error)
	// CommandTargetedProperties is the property type names some command type
	// targets, for the consumer to keep beside its catalog (#1299).
	CommandTargetedProperties(ctx context.Context) (map[string]bool, error)
	GetEventType(ctx context.Context, name string) (*EventType, error)
	CreateEventType(ctx context.Context, actorID string, spec EventTypeSpec) (*EventType, error)
	UpdateEventType(ctx context.Context, actorID, name string, patch EventTypePatch) (*EventType, error)
	DeleteEventType(ctx context.Context, actorID, name string) error

	// The command_type catalog (ADR-0063 #396): the driver-owned catalog of what a
	// component can be told, the "do" half. Seeded official and operator-extensible.
	UpsertCommandType(ctx context.Context, ct CommandType) error
	ListCommandTypes(ctx context.Context) ([]CommandType, error)
	GetCommandType(ctx context.Context, name string) (*CommandType, error)
	CreateCommandType(ctx context.Context, actorID string, spec CommandTypeSpec) (*CommandType, error)
	UpdateCommandType(ctx context.Context, actorID, name string, patch CommandTypePatch) (*CommandType, error)
	DeleteCommandType(ctx context.Context, actorID, name string) error
	// IssueCommand records an invocation, its caused event, and (for a settleable
	// command) the intended value it opens. CommandSettlement is the computed verdict.
	//
	// Both take the owner's RESOLVED id and no scope of their own (#749). An
	// actuation is fenced by the caller's command:issue scope against their
	// component:read scope, which is a split rather than one set, so it is applied
	// by ResolveActionTarget at the route and these two are bound to what it
	// returned. Passing a name here is a caller error: nothing on this path
	// narrows a resolve by scope any more.
	IssueCommand(ctx context.Context, actorID, ownerKind, ownerID, commandType, instance string, value, params json.RawMessage) (*Command, error)
	// IssueComponentCommand issues a command to a component its own way, or
	// through a component that manages it (#3633). Like IssueCommand it asks
	// nothing of the caller's grants: the route's check on the component is
	// the whole check, whichever way it goes (#3889).
	IssueComponentCommand(ctx context.Context, actorID, componentID, commandType, instance string, value, params json.RawMessage, read scope.Set) (*Command, error)
	// ComponentPower is what feeds a component by power cord or PoE, and why it
	// cannot be power cycled, to a reader whose component:read set is read
	// (#3753).
	ComponentPower(ctx context.Context, ref string, read scope.Set) (*ComponentPower, error)
	// PowerFeeders are the ids of what feeds a component, for the server's own
	// use: never a caller's read.
	PowerFeeders(ctx context.Context, componentID string) ([]string, error)
	CommandSettlement(ctx context.Context, ownerKind, ownerID, commandType, instance string) (Settlement, error)
	// GetComponentCommand and ListComponentCommands read a component's
	// commands back whole (#1155): the state machine with a time per
	// transition, the in-flight phase, the evidence and the reason, and the
	// issuer. Both take the component's RESOLVED id, on ListAlarms's
	// contract: the route resolves it through the caller's read sets, and a
	// command id under another component is ErrCommandNotFound. read is the
	// caller's component:read set: a command sent through a component outside it
	// names that component and says nothing else of it (#3869).
	GetComponentCommand(ctx context.Context, componentID string, id int64, read scope.Set) (*CommandRecord, error)
	ListComponentCommands(ctx context.Context, componentID string, f CommandFilter, read scope.Set) ([]CommandRecord, error)

	// The observed-metric sink, for the writer a batch speaks for (OutpostWriter
	// or PushWriter), held to each key's writer class (ADR-0161).
	// reject-not-project is applied by the caller (collection.Catalog) before
	// the write. The reads serve the observed series only: the outpost's account,
	// never a declared, intended or calculated row beside it.
	InsertMetricSamples(ctx context.Context, w KeyWriter, evs []MetricSampleWrite) error
	LatestMetric(ctx context.Context, componentName, key string) (*MetricSample, error)
	// LatestMetricInstance is the instance-scoped LatestMetric: the reachability
	// layer signals are per-interface, so each interface resolves its own latest.
	LatestMetricInstance(ctx context.Context, componentName, key, instance string) (*MetricSample, error)

	// The observed-property sink: the mirror of the metric sink for categorical
	// verdicts (interface-reachable), held to the same writer check.
	// reject-not-project is applied by the caller before the write.
	// LatestProperty and PropertyTransitions (the ordered flip series the
	// availability strip reads) read the observed series only.
	InsertPropertySamples(ctx context.Context, w KeyWriter, evs []PropertySampleWrite) error
	LatestProperty(ctx context.Context, componentName, key, instance string) (*PropertySample, error)
	// EndpointKeyPin is the key an ssh or tls endpoint pins in force: the
	// operator's declared pin, else the key the outpost trusted on first use.
	// The declared row is the pin's path (ADR-0161), read here as the pin
	// alone, never as the outpost's observation.
	EndpointKeyPin(ctx context.Context, componentName, endpoint, transport string) (string, error)
	PropertyTransitions(ctx context.Context, componentName, key, instance string, window time.Duration) ([]PropertySample, error)
	// LandBatch is the ingest's write (#311, ADR-0311): one batch's every
	// group in one transaction under its one receipt, an id that already
	// landed writing nothing (Landed false), the property lane
	// transition-only (its guard held in the insert, #455). A group a row of
	// which is refused (IsRefusedWrite) is dropped alone and reported in
	// Refused (#1582); any other failure fails the batch, for redelivery.
	// PruneTelemetryReceipts keeps the receipts to their horizon.
	LandBatch(ctx context.Context, b IngestBatch) (LandResult, error)
	// RecordTermedBatch writes the Term receipt of a batch the server Termed
	// whole (#1691): every declared item under the cause, never landed.
	RecordTermedBatch(ctx context.Context, b TermedBatch) error
	PruneTelemetryReceipts(ctx context.Context, before time.Time, batch int) (int64, error)
	// CountTelemetryReceipts and ListClosedLoopPollTargets are the server's
	// closed-loop window reads (ADR-1647): an outpost's receipts around a window,
	// and the poll targets the sim should see hit.
	CountTelemetryReceipts(ctx context.Context, batchPrefix string, from, start, end, next time.Time) (ReceiptWindow, error)
	ListClosedLoopPollTargets(ctx context.Context) ([]ClosedLoopPollTarget, error)
	// StampEndpointsSeen records that something each endpoint delivered
	// outside a telemetry batch landed, by the server's clock, coalesced
	// (#933); a batch stamps its endpoints inside LandBatch.
	StampEndpointsSeen(ctx context.Context, endpointIDs []string) error
	// ResolveWebhook finds the endpoint a webhook token's digest names
	// (#1024): its component, its scheme and credential, its listeners;
	// ErrWebhookNotFound for an unknown or rotated token.
	ResolveWebhook(ctx context.Context, tokenHash []byte) (*WebhookTarget, error)
	// RotateWebhookToken mints a webhook endpoint's token anew, the old one
	// resolving to nothing at once.
	RotateWebhookToken(ctx context.Context, actorID, ref string, read, action scope.Set) (*Endpoint, error)
	// GetEndpointWebhook reads a webhook endpoint's scheme, token secret and
	// refusal counters.
	GetEndpointWebhook(ctx context.Context, endpointID string) (*EndpointWebhook, error)
	// RecordWebhookRefusals adds a listener tally's refusals to their
	// endpoints' counters.
	RecordWebhookRefusals(ctx context.Context, rs []WebhookRefusal) error
	// RecordUnclaimedSources folds a listener tally's unclaimed sources into
	// the bounded inbox; ListUnclaimedSources reads it; ClaimUnclaimedSource
	// lets go of a source once its messages land on an endpoint.
	RecordUnclaimedSources(ctx context.Context, us []UnclaimedSource) error
	ListUnclaimedSources(ctx context.Context) ([]UnclaimedSource, error)
	ClaimUnclaimedSource(ctx context.Context, host, transport, source string) (bool, error)
	// MatchRecords links each record a service reports to the component or
	// system its driver's match lines say it is (#3760), in system mode, over
	// what changed since it last ran.
	MatchRecords(ctx context.Context) (MatchResult, error)
	// SettleRecordValues gives the stored values that a change of link left to
	// move their subject, and has the rules look again (record_fill.go).
	SettleRecordValues(ctx context.Context) error
	// PruneRecords is retention for the records a service reported that were
	// never linked to anything: with all they sent, once silent since before.
	PruneRecords(ctx context.Context, before time.Time, limit int) (int64, error)
	// PruneUnmatchedRecords takes the records not heard since before off their
	// services' unmatched lists, and lets go of those no link ever named that
	// keep nothing, up to limit rows at once.
	PruneUnmatchedRecords(ctx context.Context, before time.Time, limit int) (int64, error)
	// ComparedRecordFields is the fields kept with each record a service
	// reports, for the ingest to keep beside its catalog.
	ComparedRecordFields(ctx context.Context) (map[string]bool, error)
	// ListUnmatchedRecords reads the records a service reported that no
	// relationship names (#1282, #3633), scoped by component read on it.
	ListUnmatchedRecords(ctx context.Context, serviceRef string, read, systemRead scope.Set) ([]UnmatchedRecord, error)
	// The approvals inbox (#3761): every item waiting for an approver that the
	// caller may see, and the decisions on several at once, each item in its
	// own transaction with its audit rows.
	ListApprovals(ctx context.Context, f ApprovalFilter, sc ApprovalScopes) ([]Approval, error)
	ApproveApprovals(ctx context.Context, actorID string, ds []ApprovalDecision, sc ApprovalScopes) ([]ApprovalResult, error)
	RejectApprovals(ctx context.Context, actorID string, ids []string, sc ApprovalScopes) ([]ApprovalResult, error)
	// ResolveRecordOwners resolves the records one ingest batch names on each
	// service against that service's live manages relationships, every
	// service in one read (#1282, #1582, #3633), in system mode.
	ResolveRecordOwners(ctx context.Context, ids map[string][]IdentityKey) (map[string]*IdentityResolution, error)
	// Relationships (#3632, Epic #3624): the relationship type catalog the
	// boot seed reconciles and the API lists, and the relationships made,
	// listed, ended and purged. Phase 0 builds the observation type.
	ReconcileRelationshipTypes(ctx context.Context, types []relationship.Type) error
	ListRelationshipTypes(ctx context.Context) ([]relationship.Type, error)
	CreateRelationship(ctx context.Context, actorID string, spec RelationshipSpec, sc RelationshipScopes) (*Relationship, error)
	ListRelationships(ctx context.Context, f RelationshipFilter, sc RelationshipScopes) (*RelationshipList, error)
	ListSystemRelationships(ctx context.Context, system string, sc RelationshipScopes) (*RelationshipList, error)
	ListComponentRelationships(ctx context.Context, component, relType string, sc RelationshipScopes) (*RelationshipList, error)
	EndRelationship(ctx context.Context, actorID, id string, sc RelationshipScopes) error
	PurgeRelationship(ctx context.Context, actorID, id string, sc RelationshipScopes) error
	// ComponentHealth is one component's own verdict, by its id, from its
	// active alarms: what a component's view reads without the fleet (#934).
	ComponentHealth(ctx context.Context, componentID string) (string, error)

	// The observed-log sink: the mirror of the metric and property sinks for log-kind
	// occurrences. reject-not-project and owner-confinement are applied by the caller
	// before the write. ListComponentEvents backs the component event log panel.
	InsertEvents(ctx context.Context, w KeyWriter, evs []EventWrite) error
	ListComponentEvents(ctx context.Context, componentName string, window HistoryRange, limit int, filter EventFilter) ([]Event, error)
	// ListSystemEvents merges the system's own events with its members',
	// newest first, each row naming its owner (#793).
	ListSystemEvents(ctx context.Context, systemID string, window HistoryRange, limit int, filter EventFilter, compRead scope.Set) ([]Event, error)
	// ListSystemAlarms is the members' alarms in one read (#940): active ones
	// whatever their age and those cleared inside the window, or those raised
	// during an explicit range (#2425), newest first, capped.
	ListSystemAlarms(ctx context.Context, systemID string, rng AlarmRange, limit int, compRead, sysRead scope.Set) ([]Alarm, error)
	// ListFleetAlarms is the active alarms across every component in read, the
	// Gateway injecting the scope (#2025): worst severity first, then newest,
	// capped at limit. Unacknowledged narrows it to the queue nobody has worked;
	// IncludeCleared is ignored, since the fleet read is what is wrong now.
	// The queue's filters (Severities, Location, Acknowledged, Snoozed) narrow
	// it further and PageToken resumes after a prior page; the returned token
	// is empty on the last page (#2333). A row's Systems are only those inside
	// systemRead, so reading a component never names a system the caller may
	// not read.
	ListFleetAlarms(ctx context.Context, read, systemRead scope.Set, filter AlarmFilter, limit int) ([]Alarm, string, error)
	// ListMetricSeries returns one metric series' raw samples newest first,
	// windowed and capped: the rows behind the effective read (#794).
	ListMetricSeries(ctx context.Context, ownerKind, ownerRef, key string, window time.Duration, limit int) ([]MetricSample, error)
	// ListMetricSeriesRange is ListMetricSeries over an explicit [From, To]
	// range with a resume point, so a caller pages newest to oldest through a
	// range of any age within retention (#3111).
	ListMetricSeriesRange(ctx context.Context, ownerKind, ownerRef, key string, r SeriesRange) ([]MetricSample, error)
	// ListPropertySeries mirrors ListMetricSeries over the property lane:
	// the change history behind the effective value (#794).
	ListPropertySeries(ctx context.Context, ownerKind, ownerRef, key string, window time.Duration, limit int) ([]PropertySample, error)
	// ListMetricBuckets and ListPropertyBuckets read one series as regular
	// date_bin buckets over the last window, oldest first, every bucket of the
	// range present (an empty one has count 0), bounded to the type's effective
	// retention (#1269). A bucket aggregates one instance's measured rows
	// (observed and calculated) only; instance nil picks the one instance with
	// measured rows in the window, or answers *AmbiguousInstanceError (#1485).
	ListMetricBuckets(ctx context.Context, ownerKind, ownerRef, key string, instance *string, window, resolution time.Duration) (MetricBuckets, error)
	ListPropertyBuckets(ctx context.Context, ownerKind, ownerRef, key string, instance *string, window, resolution time.Duration) (PropertyBuckets, error)
	// PropertyCarriedIn is the value in force when a raw property read's window
	// opens (#1488), the bucketed read's CarriedIn for a raw step chart: nil
	// when none holds.
	PropertyCarriedIn(ctx context.Context, ownerKind, ownerRef, key string, instance *string, window time.Duration) (*string, error)

	// The raw-log lane (ADR-0066): log lines are untyped arrival, not events, so
	// neither insert has a catalog gate. log_line is component-owned (#589);
	// an outpost's self-logs land on outpost_log via InsertOutpostLogs. ListComponentLogs
	// backs the component log panel; ListOutpostLogs backs the outpost self-log panel.
	InsertLogLines(ctx context.Context, lines []LogLineWrite) error
	InsertOutpostLogs(ctx context.Context, lines []OutpostLogWrite) error
	// The component and system reads take a LogFilter (#1145): a severity
	// threshold and a source, either empty for all; the sources reads list
	// the channels the window carries, the filter's facet.
	ListComponentLogs(ctx context.Context, componentName string, window HistoryRange, limit int, filter LogFilter) ([]LogLine, error)
	ListComponentLogSources(ctx context.Context, componentName string, window HistoryRange, unlinked bool) ([]string, error)
	// ListSystemLogs merges the members' raw log lines newest first, each
	// naming its writer (#793).
	ListSystemLogs(ctx context.Context, systemID string, window HistoryRange, limit int, filter LogFilter, compRead scope.Set) ([]LogLine, error)
	ListSystemLogSources(ctx context.Context, systemID string, window HistoryRange, compRead scope.Set) ([]string, error)
	ListOutpostLogs(ctx context.Context, outpostName string, window HistoryRange, limit int) ([]LogLine, error)

	// What a managing component reported on others (#3739): its current values, events and
	// log lines that landed on the components and systems it manages or
	// schedules, the ended relationships' too. managerID is a resolved component
	// id; compRead and sysRead are the reader's view of each tier. What lands on
	// an owner the reader cannot view is left out, with no count of it.
	ReportedValues(ctx context.Context, managerID string, limit int, compRead, sysRead scope.Set, only ...ReportedOwner) (ReportedValues, error)
	ReportedEvents(ctx context.Context, managerID string, window HistoryRange, limit int, compRead, sysRead scope.Set, only ...ReportedOwner) (ReportedEvents, error)
	ReportedLogs(ctx context.Context, managerID string, window HistoryRange, limit int, filter LogFilter, compRead, sysRead scope.Set, only ...ReportedOwner) (ReportedLogs, error)

	// The outpost tier: the edge runtime's enrollment lifecycle and worklist. An outpost
	// is fleet-wide (all-scope create/enroll/read, like a user). The claim,
	// authenticate, heartbeat, and worklist paths are the outpost's own lane (gated by
	// the enrollment token or the outpost's NATS subject grant, not RBAC scope).
	//
	// locationRead is the PLACEMENT's scope on both write paths, the same set a
	// system and a component create take for the same reference (#700, #705):
	// create says who may write an outpost, this says which locations it may name.
	CreateOutpost(ctx context.Context, actorID string, spec OutpostSpec, create, locationRead scope.Set) (*Outpost, error)
	UpdateOutpost(ctx context.Context, actorID, name string, patch OutpostPatch, read, action, locationRead scope.Set) (*Outpost, error)
	DeleteOutpost(ctx context.Context, actorID, name string, read, action scope.Set, edits Edits, use SecretUse) error
	// EnsurePlatform is the boot seed's platform step (#1625): it creates the
	// reserved platform system if absent and gives every outpost without one its
	// platform component. Idempotent.
	EnsurePlatform(ctx context.Context) error
	// ServerCollectionEnabled reads collection.server_enabled (#3513).
	ServerCollectionEnabled(ctx context.Context) (bool, error)
	// EnsureServerComponent is a server's boot step (#1627): the platform
	// component of the server booting under identity, created the first time
	// that identity boots.
	EnsureServerComponent(ctx context.Context, identity string) (string, error)
	SetEnrollmentToken(ctx context.Context, actorID, name, tokenHashHex string, action scope.Set) (*Outpost, error)
	ClaimOutpost(ctx context.Context, name, tokenHashHex string) (*Outpost, error)
	AuthenticateOutpost(ctx context.Context, name, tokenHashHex string) (bool, error)
	// UseEnrollmentToken, OutpostKeyHolds and OutpostKeys are an outpost's
	// certificate (#1250): the token traded for it, and whether it still holds.
	UseEnrollmentToken(ctx context.Context, name, tokenHashHex, keyHashHex string) error
	OutpostKeyHolds(ctx context.Context, name, keyHashHex string) (bool, error)
	OutpostKeys(ctx context.Context) (map[string]string, error)
	RecordHeartbeat(ctx context.Context, name, release string) error
	// RecordOrphanedBatches counts an outpost's batches the confinement fence
	// orphaned (#1200), once per flush rather than per batch.
	RecordOrphanedBatches(ctx context.Context, name string, batches int64, at time.Time) error
	OutpostWorklist(ctx context.Context, name string) (Worklist, error)
	// The command wire (#815): an outpost's pending queue, resolved and rendered,
	// and its execution reports.
	PendingOutpostCommands(ctx context.Context, name string) ([]CommandDelivery, error)
	RecordCommandExecution(ctx context.Context, name string, commandID int64, execErr, reply string) error
	RecordUnansweredExecution(ctx context.Context, name string, commandID int64, execErr, reply string) error
	RecordListedExecution(ctx context.Context, name string, commandID int64, execErr, reply string, unanswered bool) error
	// OpenCommandRuns is the commands an outpost ran whose settle window is
	// still open, which it asks for once after it starts (#4335).
	OpenCommandRuns(ctx context.Context, name string) ([]CommandRun, error)
	// LinkRelated makes the links the related_to correlation rules ask for among
	// the events written since the last call (#4198).
	LinkRelated(ctx context.Context) error
	// ListRelated reads what alarms and events are related to, as a reader with
	// componentRead and systemRead may see it.
	ListRelated(ctx context.Context, alarmIDs []string, eventIDs []int64, componentRead, systemRead scope.Set) (RelatedTo, error)
	// SweepCommandSettlements judges issued commands whose settle window has passed.
	SweepCommandSettlements(ctx context.Context) error
	// EnsureMachine and SetMachineToken are the trusted lane's
	// (#1370): a service user found or created by name, and its one
	// token, replacing any before it.
	EnsureMachine(ctx context.Context, actorID, name string) (string, error)
	EnsureRole(ctx context.Context, actorID string, r Role) error
	SetMachineToken(ctx context.Context, actorID, name string, hash []byte, prefix string) (bool, error)
	// OutpostSimDevices lists the components a simulator beside the outpost
	// serves that both the caller's component:read and simulation:read reach.
	OutpostSimDevices(ctx context.Context, name string, read, simRead scope.Set) ([]SimDevice, error)
	// OutpostsSimDevices is OutpostSimDevices for many outposts, keyed by name,
	// with the caller's reach checked once for them all.
	OutpostsSimDevices(ctx context.Context, names []string, read, simRead scope.Set) (map[string][]SimDevice, error)
	// ComponentPlaces reads each component's primary system and place names, keyed
	// by id (#1724): the Platform health simulation table's tiebreak between
	// devices that share a name.
	ComponentPlaces(ctx context.Context, ids []string, systemRead, locationRead scope.Set) (map[string]ComponentPlace, error)
	// OutpostSimWebhooks reads the webhook subscription of each simulated
	// component on the outpost (ADR-1370), keyed by component id: only for the
	// simulator's own device list, never an operator's read.
	OutpostSimWebhooks(ctx context.Context, name string) (map[string]SimWebhook, error)
	// PusherSimImpairments reads what an operator has broken on the simulated
	// services named that only push their data (#3633), by name.
	PusherSimImpairments(ctx context.Context, names []string) (map[string]impair.Impairment, error)
	// SimMeetings, StartSimMeeting, SetSimMeetingAttendees and EndSimMeeting read
	// and change the meetings people start in a simulated room (#4301), and
	// ComponentsNamed is what a change to a whole room is checked against. The
	// caller checks scope.
	SimMeetings(ctx context.Context, within time.Duration) ([]SimMeeting, error)
	StartSimMeeting(ctx context.Context, actorID string, room calendar.Room, h calendar.HandMeeting) (SimMeeting, error)
	SetSimMeetingAttendees(ctx context.Context, actorID string, room calendar.Room, at time.Time, attendees int) (SimMeeting, error)
	EndSimMeeting(ctx context.Context, actorID string, room calendar.Room, at time.Time) (SimMeeting, error)
	ComponentsNamed(ctx context.Context, names []string) ([]string, error)
	// WorklistChanges announces each outpost a committed write changed the
	// worklist of (#1945), until ctx ends; the bus nudges that outpost to pull.
	WorklistChanges(ctx context.Context) (<-chan string, error)
	// GetSimImpairment and SetSimImpairment read and record what is broken on
	// a simulated component (by resolved id; the caller checks scope).
	GetSimImpairment(ctx context.Context, componentID string) (impair.Impairment, error)
	SetSimImpairment(ctx context.Context, actorID, componentID string, imp impair.Impairment, also ...SimAlso) (impair.Impairment, error)
	// ComponentSimOutpost, SplitSimDevices, SimAddressesInUse and AuditSimOperation back the
	// console's simulation surfaces: the outpost whose simulator serves a
	// component, what answers for a component on more than one outpost, the
	// addresses a new simulated device must avoid, and the
	// audit row for an operation fired at one.
	ComponentSimOutpost(ctx context.Context, componentID string) (string, error)
	SplitSimDevices(ctx context.Context, ids []string) ([]SimDevice, error)
	SimAddressesInUse(ctx context.Context) (map[string]bool, error)
	AuditSimOperation(ctx context.Context, actorID, componentID string, op any) error
	WithSimAddressLock(ctx context.Context, fn func() error) error
	// WithSystemCountLock runs fn holding the lock every write that adds
	// systems takes around the plan-limit check and the insert (#3434), so
	// two creates at once cannot both be counted below max_systems.
	WithSystemCountLock(ctx context.Context, fn func() error) error
	// CreateSimSystem creates a simulated system whole (the system, its
	// components, their endpoints and slot assignments) in one transaction.
	// It honors WithDryRun, as CreatePlan does.
	CreateSimSystem(ctx context.Context, actorID string, spec SimSystemSpec, sc PlanScopes) (*SimSystem, error)
	// CreatePlan lands a planned set of places, systems and components whole,
	// in one transaction, each piece the ordinary create in the caller's
	// scope with its own audit row (#827). It honors WithDryRun.
	CreatePlan(ctx context.Context, actorID string, plan Plan, sc PlanScopes) (*Planned, error)
	// CheckPlanReach refuses, before CreatePlan or BatchCreatePlannedSystems
	// writes, planned systems the caller's scopes do not reach: a BatchError
	// at the refused one. It writes nothing (#3306).
	CheckPlanReach(ctx context.Context, systems []PlannedSystem, sc PlanScopes) error
	// BatchCreatePlannedSystems lands planned systems (each with the
	// components of its slots) in order, in one transaction (#3289).
	BatchCreatePlannedSystems(ctx context.Context, actorID string, systems []PlannedSystem, sc PlanScopes, validateOnly bool) ([]PlannedSystemResult, error)
	// BatchCreateLocations, BatchCreateSystems and BatchCreateComponents run
	// the single create for each row, in order, in one transaction (#2368): a
	// refused row refuses the batch as a BatchError naming it, and
	// validateOnly rolls the transaction back, as WithDryRun does for them
	// and for BatchCreatePlannedSystems.
	BatchCreateLocations(ctx context.Context, actorID string, specs []LocationSpec, read, create scope.Set, validateOnly bool) ([]*Location, error)
	BatchCreateSystems(ctx context.Context, actorID string, specs []SystemSpec, read, create, locationRead scope.Set, validateOnly bool) ([]*System, error)
	BatchCreateComponents(ctx context.Context, actorID string, specs []ComponentSpec, read, create, locationRead, systemRead, systemUpdate scope.Set, validateOnly bool) ([]*Component, error)
	// ResolveTaskOwner binds a task's owner component and confines the outpost to its
	// own tasks, for the telemetry ingest consumer.
	ResolveTaskOwner(ctx context.Context, taskID, outpostName string) (TaskOwner, bool, error)
	// ResolveTaskOwners is ResolveTaskOwner for every task of one outpost's
	// batch in one read (#1582); a task it refuses is absent from the map.
	ResolveTaskOwners(ctx context.Context, outpostName string, taskIDs []string) (map[string]TaskOwner, error)
	// GoneTasks reports which of the task ids have no task row at all, so a
	// batch for a deleted task reads apart from one for a task another outpost
	// holds. Only the ids ResolveTaskOwners left out need asking about.
	GoneTasks(ctx context.Context, taskIDs []string) (map[string]bool, error)
	GetOutpost(ctx context.Context, name string, read scope.Set) (*Outpost, error)
	ListOutpostEndpoints(ctx context.Context, name string, outpostRead, componentRead scope.Set) (*OutpostEndpoints, error)
	ListOutposts(ctx context.Context, read scope.Set) ([]Outpost, error)

	// The secret tier: a shape catalog, scoped CRUD, an audited reveal, and the
	// cascade resolver. A secret is owned on the exclusive arc (platform or one of
	// the three trees) and encrypted at rest; ResolveSecrets is the per-component
	// effective-value view down the structural cascade.
	UpsertSecretType(ctx context.Context, st SecretType) error
	ListSecretTypes(ctx context.Context) ([]SecretType, error)
	GetSecretType(ctx context.Context, id string) (*SecretType, error)
	// admin is where the caller holds the secret action at the :admin tier (e.g.
	// secret:reveal:admin), which admin/owner reach via secret:> / >: a scope over
	// the secret's owner, beside the scope of the action itself (ADR-4501). An
	// admin-sensitive secret whose owner is outside it is hidden from a list or a
	// resolve, is a non-disclosing not-found to a reveal, update or delete, and
	// cannot be created. A platform secret needs it over everything, as it does
	// the action's scope. A secret reference is its uuid,
	// its name, or `<owner>/<name>` (#1133), resolved among the secrets the caller
	// may see before the read/action split runs on the row it names.
	ListSecrets(ctx context.Context, read, admin scope.Set) ([]Secret, error)
	CreateSecret(ctx context.Context, actorID string, spec SecretSpec, create, admin scope.Set) (*Secret, error)
	UpdateSecret(ctx context.Context, actorID, ref string, patch SecretPatch, read, action, admin scope.Set, canPlatform bool) (*Secret, error)
	DeleteSecret(ctx context.Context, actorID, ref string, read, action, admin scope.Set, canPlatform bool) error
	RevealSecret(ctx context.Context, actorID, ref string, read, action, admin scope.Set) (map[string]string, error)
	CopySecret(ctx context.Context, actorID, ref string, read, action, admin scope.Set) (map[string]string, error)
	ResolveSecrets(ctx context.Context, componentID string, read, admin scope.Set) ([]ResolvedSecret, error)

	// The variable tier: a typed, cascade-resolved plaintext value (a macro),
	// owned on the same exclusive arc as a secret but shown in the clear (no
	// catalog, no crypto, no reveal). ResolveVariables is the per-component
	// effective-value view down the structural cascade. A variable reference is
	// addressed the way a secret's is (#1133).
	ListVariables(ctx context.Context, read scope.Set) ([]Variable, error)
	CreateVariable(ctx context.Context, actorID string, spec VariableSpec, create scope.Set) (*Variable, error)
	UpdateVariable(ctx context.Context, actorID, ref string, patch VariablePatch, read, action scope.Set, canPlatform bool) (*Variable, error)
	DeleteVariable(ctx context.Context, actorID, ref string, read, action scope.Set, canPlatform bool) error
	ResolveVariables(ctx context.Context, componentID string, read scope.Set) ([]ResolvedVariable, error)

	// Placement (#3514): which outpost collects the endpoints under an owner,
	// set once as a cascaded value on the platform, a place or a component (no
	// system band). One binding per owner; a nil outpost means the server.
	// ResolvePlacement is the per-component view down the cascade, the winner
	// and the bindings it shadows.
	SetOutpostBinding(ctx context.Context, actorID, kind, owner string, outpost *string, may OutpostChoice, read, action scope.Set, canPlatform bool, use SecretUse) (*OutpostBinding, error)
	DeleteOutpostBinding(ctx context.Context, actorID, kind, owner string, read, action scope.Set, canPlatform bool, use SecretUse) error
	// ResolveLocationPlacement is a location's effective placement from the
	// same views routing uses (#3514).
	ResolveLocationPlacement(ctx context.Context, locationID string, read scope.Set) (*ResolvedPlacement, error)
	ListOutpostBindings(ctx context.Context, locationRead, componentRead scope.Set, canPlatform bool) ([]OutpostBinding, error)
	ResolvePlacement(ctx context.Context, componentID string, read scope.Set) (*ResolvedPlacement, error)

	// The declared-property tier, the fold of the fields feature onto the fleet
	// model. product_property is the product's contract (which properties it declares
	// and their defaults); property_value is the value store on the shared owner arc.
	// EffectiveProperties resolves a component against its product's contract
	// (default < declared value) and adds the ad-hoc values the contract does not declare.
	ListProductProperties(ctx context.Context, productID string) ([]ProductProperty, error)

	// The standard and location-type contracts: the system-side and place-side
	// counterparts of product_property, resolved by the same owner-generic
	// EffectiveProperties.
	ListStandardProperties(ctx context.Context, standardID string) ([]StandardProperty, error)
	UpsertStandardProperty(ctx context.Context, standardID string, spec StandardPropertySpec) error
	SetStandardProperty(ctx context.Context, actorID, standardID string, spec StandardPropertySpec) (*StandardProperty, error)
	DeleteStandardProperty(ctx context.Context, actorID, standardID, propertyName string) error
	ListLocationTypeProperties(ctx context.Context, locationTypeID string) ([]LocationTypeProperty, error)
	UpsertLocationTypeProperty(ctx context.Context, locationTypeID string, spec LocationTypePropertySpec) error
	SetLocationTypeProperty(ctx context.Context, actorID, locationTypeID string, spec LocationTypePropertySpec) (*LocationTypeProperty, error)
	DeleteLocationTypeProperty(ctx context.Context, actorID, locationTypeID, propertyName string) error
	UpsertProductProperty(ctx context.Context, productID string, spec ProductPropertySpec) error
	SetProductProperty(ctx context.Context, actorID, productID string, spec ProductPropertySpec) (*ProductProperty, error)
	DeleteProductProperty(ctx context.Context, actorID, productID, propertyName string) error
	// The value writes take the read/action pair (#736), resolving the owner once
	// through the same split: out of the read scope is the owner kind's
	// non-disclosing not-found, readable but out of the action scope is its
	// forbidden.
	SetProperty(ctx context.Context, actorID, ownerKind, ownerID, propertyName, instance string, value json.RawMessage, read, action scope.Set) (*Property, error)
	ClearProperty(ctx context.Context, actorID, ownerKind, ownerID, propertyName, instance string, read, action scope.Set) error
	// EffectiveProperties is the owner's properties read (#1297): every property
	// key the owner has (declared, calculated, observed or told), each row
	// carrying its want/told/is reconciliation where one applies.
	EffectiveProperties(ctx context.Context, ownerKind, ownerID string, read scope.Set) ([]EffectiveProperty, error)

	// The declared-metric contracts (#600): the metric siblings of the three
	// property contracts, mirrored function for function. A declared metric's
	// value side is the metric SERIES, not a value store (the #587 split bars
	// declared numerics from the property store), so EffectiveMetrics resolves
	// each contract line against the series' latest observed or calculated
	// sample, defaulting until one arrives.
	ListProductMetrics(ctx context.Context, productID string) ([]ProductMetric, error)
	UpsertProductMetric(ctx context.Context, productID string, spec ProductMetricSpec) error
	SetProductMetric(ctx context.Context, actorID, productID string, spec ProductMetricSpec) (*ProductMetric, error)
	DeleteProductMetric(ctx context.Context, actorID, productID, metricName string) error
	ListStandardMetrics(ctx context.Context, standardID string) ([]StandardMetric, error)
	UpsertStandardMetric(ctx context.Context, standardID string, spec StandardMetricSpec) error
	SetStandardMetric(ctx context.Context, actorID, standardID string, spec StandardMetricSpec) (*StandardMetric, error)
	DeleteStandardMetric(ctx context.Context, actorID, standardID, metricName string) error
	ListLocationTypeMetrics(ctx context.Context, locationTypeID string) ([]LocationTypeMetric, error)
	UpsertLocationTypeMetric(ctx context.Context, locationTypeID string, spec LocationTypeMetricSpec) error
	SetLocationTypeMetric(ctx context.Context, actorID, locationTypeID string, spec LocationTypeMetricSpec) (*LocationTypeMetric, error)
	DeleteLocationTypeMetric(ctx context.Context, actorID, locationTypeID, metricName string) error
	EffectiveMetrics(ctx context.Context, ownerKind, ownerID string, read scope.Set) ([]EffectiveMetric, error)

	// The current value of a series is its latest row per (type, owner arc,
	// instance, provenance); there is no maintained cache (#591). LatestValue is
	// that read, scope-guarded per owner kind.
	LatestValue(ctx context.Context, ownerKind, ownerID, key, instance, provenance string, read scope.Set) (*CurrentValue, error)
	// PruneSamples is the provenance-aware retention primitive over one sample
	// lane (metric or property): delete up to limit samples older than before,
	// never a declared or intended row; on the property lane never the latest
	// row of a series (#591, #417), on the metric lane the latest row within
	// retention (ADR-1275), and there only inside a day a longer type holds:
	// every other day goes whole with DropMetricPartitions (#1957).
	PruneSamples(ctx context.Context, lane string, before time.Time, limit int) (int64, error)
	// EnsureMetricPartitions keeps the metric table partitioned through the
	// day three ahead of the current one, returning what it created, and
	// refuses unless the partitions cover all of it (#420, #1527).
	EnsureMetricPartitions(ctx context.Context) ([]string, error)
	// DropMetricPartitions drops each day of metric wholly past before, past
	// the trend compacted mark, and holding no sample a type's own longer
	// window still reaches, returning what it dropped (#420, #1527).
	DropMetricPartitions(ctx context.Context, before time.Time) ([]string, error)
	// SummarizeMetricPartitions summarizes the block range indexes of each
	// finished day of metric, returning the days it did, past any day that
	// fails (#1929).
	SummarizeMetricPartitions(ctx context.Context) ([]string, error)
	// CompactMetricTrends closes up to maxHours hours of observed metric
	// samples into hourly trends and recomputes the closed hours a late
	// sample dirtied (#1276); laneDays is the metric lane's window.
	CompactMetricTrends(ctx context.Context, maxHours, laneDays int) (TrendCompaction, error)
	// CompactMetricBlocks folds up to f.MaxDays closed UTC days of observed
	// metric samples into lossless blocks sized by each series-day's sample
	// count, folds each closed ISO week's leftover days into a week block,
	// and rebuilds the folded days a late sample dirtied (#1528).
	CompactMetricBlocks(ctx context.Context, f BlockFold) (BlockCompaction, error)
	// PruneMetricTrends deletes up to limit trend rows of hours before before.
	PruneMetricTrends(ctx context.Context, before time.Time, limit int) (int64, error)
	// CompactPropertyStateTrends closes up to maxHours hours of property
	// transitions into the hourly time-in-state rollup and folds again the
	// closed hours a late transition dirtied (#3169); laneDays is the
	// property lane's window.
	CompactPropertyStateTrends(ctx context.Context, maxHours, laneDays int) (TrendCompaction, error)
	// PrunePropertyStateTrends deletes up to limit rollup rows of hours
	// before before.
	PrunePropertyStateTrends(ctx context.Context, before time.Time, limit int) (int64, error)
	// PruneCalcFoldHours deletes up to limit kept calc fold hours before
	// before, then fold generations no kept hour needs any more (no kept
	// row of their owner, key and hour is left) once they are an hour old
	// (#3103).
	PruneCalcFoldHours(ctx context.Context, before time.Time, limit int) (int64, error)
	// MetricPartitions lists the metric table's daily partitions.
	MetricPartitions(ctx context.Context) ([]MetricPartition, error)
	// RetentionStatus is what the retention pass reports of storage after
	// it runs (#1629): the metric partitions and the stored tables' and the
	// database's on-disk bytes.
	RetentionStatus(ctx context.Context) (RetentionStatus, error)
	// PruneSamplesOfType is PruneSamples for one type with a window of its
	// own, which the lane's prune skips (#417).
	PruneSamplesOfType(ctx context.Context, lane, typeID string, days int, before time.Time, limit int) (int64, error)
	// RetentionOverrides is every type with a retention window of its own.
	RetentionOverrides(ctx context.Context) ([]TypeRetention, error)
	// SetMetricTypeRetention and SetPropertyTypeRetention set or clear a type's
	// own retention window, official types included; audited (#417).
	SetMetricTypeRetention(ctx context.Context, actorID, name string, days *int) (*MetricType, error)
	SetPropertyTypeRetention(ctx context.Context, actorID, name string, days *int) (*PropertyType, error)
	// PruneLogs deletes up to limit lines of one log table in one severity band
	// older than before (#417).
	PruneLogs(ctx context.Context, table, band string, before time.Time, limit int) (int64, error)
	// RetentionWindows is the effective retention namespace, the windows the
	// server's retention pass prunes by (#417).
	RetentionWindows(ctx context.Context) (settings.RetentionSettings, error)
	// RecordWebhookCounts lands a window's webhook counts on their endpoints'
	// components, written by the process (#1369).
	RecordWebhookCounts(ctx context.Context, counts []WebhookCount) error
	// CollectionSettings is the effective collection namespace (#1369).
	CollectionSettings(ctx context.Context) (settings.CollectionSettings, error)
	// CapacitySettings is the effective capacity namespace (#3281): the plan
	// limit; empty by default.
	CapacitySettings(ctx context.Context) (settings.CapacitySettings, error)
	// DatabaseSettings is the effective database namespace (#1627).
	DatabaseSettings(ctx context.Context) (settings.DatabaseSettings, error)
	// AgentSettings is the effective agent namespace (#2063): the install's
	// always/ask/never policy for each class of operation an agent calls.
	AgentSettings(ctx context.Context) (settings.AgentSettings, error)
	// RecordPlatformMetrics lands the process's own observations on the
	// platform components, written by the process (#1625).
	RecordPlatformMetrics(ctx context.Context, rows []PlatformMetric) error
	// LandSeededHealth and LandSeededAlarms land a throwaway lab's seeded
	// past (#2727): health transitions and alarms raised and cleared at past times,
	// labelled with the seed's source, each its own sentinel (a second landing
	// writes nothing). A lab's only; the lab plan refuses them outside one.
	LandSeededHealth(ctx context.Context, source string, transitions []SeededHealthTransition) (int, error)
	LandSeededAlarms(ctx context.Context, source string, alarms []SeededAlarm) (int, error)
	// OutpostCheckins reads every claimed outpost's platform component and the time
	// it last spoke, the check-in age's input (#1625).
	OutpostCheckins(ctx context.Context) ([]OutpostCheckin, error)
	// ComponentIsService is whether a component's product is a service, the
	// one kind of component that may push records (#3633).
	ComponentIsService(ctx context.Context, componentID string) (bool, error)
	// RecordHeardAges writes heard-age-ratio for every component whose driver
	// only receives pushes and says how often (#3633), and returns how many.
	RecordHeardAges(ctx context.Context) (int, error)
	// RecordPresencePass marks each record not reported for its record_every as
	// missing, and writes listed-by-service for every record whose presence
	// changed (#3633). It returns how many it marked.
	RecordPresencePass(ctx context.Context) (int, error)
	PlatformMetricInstancesAt(ctx context.Context, componentID, key string, value float64) ([]string, error)
	// QueueForecastInputs reads what the capacity forecast job needs from the
	// platform metric history and the task table (#3281).
	QueueForecastInputs(ctx context.Context, now time.Time) (QueueForecastInputs, error)
	// SeedPlatformVariable ensures a platform-tier variable exists, leaving
	// one that does untouched (#3281).
	SeedPlatformVariable(ctx context.Context, name, label, valueType string, value json.RawMessage) error
	// StampRuleSweep records a completed event rule sweep on the server's
	// platform component, MarkServerSeen that the server is alive,
	// ReleaseRuleSweep clears both on a clean stop, and ServerSweepAges reads
	// the stamp of every server seen within a window as an age, a peer's view
	// of a stalled sweep (#1986).
	StampRuleSweep(ctx context.Context, componentID string) error
	MarkServerSeen(ctx context.Context, componentID string) error
	ReleaseRuleSweep(ctx context.Context, componentID string) error
	ServerSweepAges(ctx context.Context, seenWithin time.Duration) ([]ServerSweepAge, error)
	// The heartbeat's reads and audit (#1986): its settings, the webhook
	// target it names, the open alarms on the platform system, and one
	// outcome recorded.
	HeartbeatSettings(ctx context.Context) (settings.HeartbeatSettings, error)
	HeartbeatTarget(ctx context.Context, name string) (*TargetSend, error)
	PlatformAlarmCount(ctx context.Context) (int, error)
	AuditHeartbeat(ctx context.Context, targetID string, ok bool, status int, reason string) error
	// CommandQueueHealth reads every outpost's command queue (#1626): the
	// pending, oldest and stuck now, and the redelivered and expired since the
	// previous read's Now (none for a zero since).
	CommandQueueHealth(ctx context.Context, since time.Time) (CommandQueueRead, error)

	// Membership: the binding a slot attaches to. Many-valued on purpose, since a
	// shared device belongs to every system it serves, which a single pointer on
	// the component cannot express. Staffing a slot creates the membership, so the
	// two can never disagree.
	// Each read lists every membership, and a far end outside the caller's read
	// on its own tier by name and label alone (ADR-4472): compRead is the
	// component:read set, sysRead the system:read set.
	ListMembers(ctx context.Context, systemName string, read, compRead scope.Set) ([]Member, error)
	ComponentMemberships(ctx context.Context, componentName string, read, sysRead scope.Set) ([]Member, error)
	// The three writes take the read/action pair, not one write set (#736): the
	// system is resolved in the read scope and then required in the action scope,
	// so a system the caller can see but not write is refused as forbidden rather
	// than reported absent. The component END is scoped too (#510), in sets
	// resolved for "component": a bind resolves it in componentRead and requires
	// componentAction (component:update); an unbind or a re-default, whose
	// component is already a member the system's own read names, requires
	// componentAction alone, and tells a non-member apart from a missing name
	// only within componentRead.
	AddMember(ctx context.Context, actorID, systemName, componentName string, read, action, componentRead, componentAction scope.Set) error
	RemoveMember(ctx context.Context, actorID, systemName, componentName string, read, action, componentRead, componentAction scope.Set) error
	// ListMemberSystems, AddMemberSystem and RemoveMemberSystem are systems in
	// another system with no slot (#4569).
	ListMemberSystems(ctx context.Context, systemName string, read scope.Set) ([]MemberSystem, error)
	AddMemberSystem(ctx context.Context, actorID, systemName, memberName string, read, action scope.Set) error
	RemoveMemberSystem(ctx context.Context, actorID, systemName, memberName string, read, action scope.Set) error
	SetPrimaryMember(ctx context.Context, actorID, systemName, componentName string, read, action, componentRead, componentAction scope.Set) error

	// Host links (#1648): a component that runs on another. A write resolves the
	// dependent in read then update and the upstream in read; a loop is refused.
	// Every other link is a connection, made as a relationship.
	CreateComponentDependency(ctx context.Context, actorID, component string, spec ComponentDependencySpec, read, update scope.Set) (*ComponentDependency, error)
	ListComponentDependencies(ctx context.Context, component string, read scope.Set) (*ComponentDependencyList, error)
	// ComponentPorts is a component's ports (#3808): each row of a poll its
	// driver declares as ports, with every value reported under it, the rows
	// mapped to it and what is plugged into it, within read (and a plugged-in
	// component's system within systemRead).
	ComponentPorts(ctx context.Context, componentRef string, read, systemRead scope.Set) ([]Port, error)
	// ReconcilePortTypes holds the port type catalog table to the shipped
	// port types (#3808, boot seed).
	ReconcilePortTypes(ctx context.Context, types []connection.PortType) error
	// SeedConnectionCatalog writes the shipped media, protocols and kinds of
	// connection (#3752, boot seed).
	SeedConnectionCatalog(ctx context.Context, media []connection.Medium, protocols []connection.Protocol, kinds []connection.Kind) error
	DeleteComponentDependency(ctx context.Context, actorID, component, kind, upstream string, read, update scope.Set) error
	// DiscoverSwitchPorts is the server's discovery pass (#2875, ADR-2875): every
	// switch's tables reconciled into the connections it proposes, which are
	// decided in Approvals (#4167).
	DiscoverSwitchPorts(ctx context.Context, now time.Time) (DependencyDiscovery, error)

	// The slot tier: a system's slots resolve from its standard (inherited) and its
	// own ad-hoc declarations; assignment refuses a component whose product's
	// component_type is not one the slot's typed-slot guard accepts (#626).
	// compRead, the component:read set, decides which occupants a slot names (#3032).
	EffectiveSlots(ctx context.Context, systemName string, read, compRead scope.Set) ([]EffectiveSlot, error)
	// Staffing takes the read/action pair for the same reason membership does
	// (#736), and the component end the same way membership does (#510).
	AssignSlot(ctx context.Context, actorID, systemName, slotName, componentName string, read, action, componentRead, componentAction scope.Set) error
	// The connections a standard declares (#3809), and the ones a system has.
	ListStandardConnections(ctx context.Context, standard string) ([]StandardConnection, error)
	CreateStandardConnection(ctx context.Context, actorID, standard string, spec StandardConnectionSpec) (*StandardConnection, error)
	UpdateStandardConnection(ctx context.Context, actorID, standard, id string, fromPort, toPort *string) (*StandardConnection, error)
	DeleteStandardConnection(ctx context.Context, actorID, standard, id string) error
	ListSystemConnections(ctx context.Context, systemName string, read, compRead scope.Set) ([]SystemConnection, error)
	ApplySystemConnections(ctx context.Context, actorID, systemName string, read, action, compRead scope.Set, sc ConnectionScopes) ([]SystemConnection, error)
	// SetSystemConnectionChoice changes what a system decided for one line of
	// its standard (#3809), nil to go back to what the standard says.
	SetSystemConnectionChoice(ctx context.Context, actorID, systemName, lineID string, change *ConnectionChoice, read, action, compRead scope.Set, sc ConnectionScopes) ([]SystemConnection, error)
	// AssignSlotWith is AssignSlot with the assignment's own declarations
	// (#3206): the control processor output feeding the component.
	// AcknowledgeSystemAlarm records a human seeing a system's own alarm
	// (#3204); the system is resolved in scope by the caller.
	AcknowledgeSystemAlarm(ctx context.Context, actorID, systemID, alarmID string) (*Alarm, error)
	// SnoozeSystemAlarm and UnsnoozeSystemAlarm snooze a system's own alarm
	// on its identity (#3211).
	SnoozeSystemAlarm(ctx context.Context, actorID, systemID, alarmID string, d time.Duration) (*Alarm, error)
	UnsnoozeSystemAlarm(ctx context.Context, actorID, systemID, alarmID string) (*Alarm, error)
	// System event rules (#3205, #3253): a catalog of evaluations over a
	// standard's slots, bound to standards and systems. A write needs an
	// all-scope grant (action), as a component event rule's does.
	// ListSystemEventRules lists every rule with its live state counted over
	// the systems visible admits; CountSystemEventRuleState counts one's.
	ListSystemEventRules(ctx context.Context, visible scope.Set) ([]SystemEventRule, error)
	CountSystemEventRuleState(ctx context.Context, r *SystemEventRule, visible scope.Set) error
	GetSystemEventRule(ctx context.Context, ref string) (*SystemEventRule, error)
	CreateSystemEventRule(ctx context.Context, actorID string, spec SystemEventRuleSpec, action scope.Set) (*SystemEventRule, error)
	UpdateSystemEventRule(ctx context.Context, actorID, ref string, spec SystemEventRuleSpec, action scope.Set) (*SystemEventRule, error)
	DeleteSystemEventRule(ctx context.Context, actorID, ref string, action scope.Set) error
	// RenameSystemEventRule moves a rule's name; SystemEventRuleState reads
	// what it holds on the systems visible admits (#3333).
	RenameSystemEventRule(ctx context.Context, actorID, ref, newName string, action scope.Set) (*SystemEventRule, error)
	SystemEventRuleState(ctx context.Context, ref string, visible, compRead scope.Set) (*SystemEventRuleLive, error)
	PreviewSystemEventRule(ctx context.Context, spec SystemEventRulePreviewSpec, read, compRead, varRead scope.Set) (*SystemEventRulePreviewSet, error)
	// System event rule bindings: read and action are the caller's system
	// scopes, compRead its component read (an overriding criteria on a
	// system binding reads the members); a standard binding takes an
	// all-scope grant.
	ListSystemEventRuleBindings(ctx context.Context, rule string, visible scope.Set) ([]SystemEventRuleBinding, error)
	GetSystemEventRuleBinding(ctx context.Context, rule, ref string, visible scope.Set) (*SystemEventRuleBinding, error)
	CreateSystemEventRuleBinding(ctx context.Context, actorID, rule string, spec SystemEventRuleBindingSpec, read, action, compRead scope.Set) (*SystemEventRuleBinding, error)
	UpdateSystemEventRuleBinding(ctx context.Context, actorID, rule, binding string, patch SystemEventRuleBindingPatch, read, action, compRead scope.Set) (*SystemEventRuleBinding, error)
	DeleteSystemEventRuleBinding(ctx context.Context, actorID, rule, binding string, read, action scope.Set) error
	EffectiveSystemEventRulesForStandard(ctx context.Context, standard string) ([]EffectiveSystemEventRule, error)
	EffectiveSystemEventRulesForSystem(ctx context.Context, system string, read scope.Set) ([]EffectiveSystemEventRule, error)
	AssignSlotWith(ctx context.Context, actorID, systemName, slotName, componentName string, opts AssignOptions, read, action, componentRead, componentAction scope.Set) error
	// SetSlotOverride sets or withdraws (nil) a system's override of a
	// slot's expected input (#3206).
	SetSlotOverride(ctx context.Context, actorID, systemName, slotName string, ov SlotOverrideSpec, read, action scope.Set) error
	// SetAssignmentRoute sets or clears ("") an assignment's route instance
	// (#3206).
	SetAssignmentRoute(ctx context.Context, actorID, systemName, slotName, componentName, route string, read, action, componentRead, componentAction scope.Set) error
	UnassignSlot(ctx context.Context, actorID, systemName, slotName, componentName string, read, action, componentRead, componentAction scope.Set) error
	// AssignChildSystem puts a system in a slot of another system that
	// holds systems (#3657), through a membership (#3636); UnassignChildSystem
	// takes it out and ends the membership. Both systems
	// resolve in read and must be inside action; audited.
	AssignChildSystem(ctx context.Context, actorID, systemName, slotName, childName string, read, action scope.Set) error
	UnassignChildSystem(ctx context.Context, actorID, systemName, slotName, childName string, read, action scope.Set) error
	// SwapPositions exchanges two occupants' positions within a slot: an
	// ordering change only, so it takes no read counterpart of its own
	// (EffectiveSlots already reports the ordered result).
	SwapPositions(ctx context.Context, actorID, systemName, slotName string, a, b int, read, action, componentRead scope.Set) error
	// The declaration side of the same tier: what a standard or a system declares
	// it needs filled. ownerKind is "standard" or "system".
	ListSystemSlots(ctx context.Context, ownerKind, ownerID string) ([]SystemSlot, error)
	SetSystemSlot(ctx context.Context, actorID, ownerKind, ownerID string, spec SystemSlotSpec) (*SystemSlot, error)
	DeleteSystemSlot(ctx context.Context, actorID, ownerKind, ownerID, name string) error
	// The choice side of the same tier (#626): a slot can join an
	// exclusive-or group (SystemSlotSpec.AlternateID) instead of
	// contributing unconditionally. A standard's choices arrive with it
	// (CreateStandardFromTemplate); ResolveAlternate turns the operator-facing "choice/alternate" wire
	// reference into the id SystemSlotSpec.AlternateID expects, so the API
	// layer can populate it deliberately instead of leaving it permanently
	// unreachable through every route that declares a slot. DeleteChoice and
	// DeleteAlternate refuse while any slot still names them rather than let
	// alternate_id's ON DELETE RESTRICT surface as a bare constraint
	// violation.
	ResolveAlternate(ctx context.Context, ownerKind, ownerID, ref string) (string, error)
	DeleteChoice(ctx context.Context, actorID, ownerKind, ownerID, name string) error
	DeleteAlternate(ctx context.Context, actorID, ownerKind, ownerID, choiceName, altName string) error

	// The health tier. An alarm impairs its component wholesale (#626); the
	// rollup turns each occupant's own verdict into a system and location verdict
	// and RECORDS every change as a transition, so the history is transitions and only
	// transitions. The recompute itself is not on this interface: it runs inside the
	// transaction of the write that triggered it, never as a call of its own.
	RaiseAlarm(ctx context.Context, actorID, componentName string, spec AlarmSpec) (*Alarm, error)
	ClearAlarm(ctx context.Context, actorID, componentName, alarmID string) error
	// AcknowledgeAlarm records that a human has seen the alarm. It is the one
	// alarm write that does NOT recompute health: acknowledging is not fixing,
	// and the raised state belongs to
	// the problem, not to the person looking.
	AcknowledgeAlarm(ctx context.Context, actorID, componentName, alarmID string) (*Alarm, error)
	// SnoozeAlarm snoozes the alarm (component, dedup_key) for a
	// duration from now, setting or replacing the deadline (#1318); it
	// suppresses the alarm's notifications and moves nothing else.
	// UnsnoozeAlarm ends it early; an alarm that is not snoozed is a no-op.
	SnoozeAlarm(ctx context.Context, actorID, componentName, alarmID string, d time.Duration) (*Alarm, error)
	UnsnoozeAlarm(ctx context.Context, actorID, componentName, alarmID string) (*Alarm, error)
	// EndExpiredSnoozes is the end-of-snooze sweep the notifier's tick runs:
	// it ends up to max snoozes past their deadline, announcing an alarm
	// still raised again, and reports how many it ended.
	EndExpiredSnoozes(ctx context.Context, max int) (int, error)
	// AlarmTimeline reads one alarm's events and audit rows merged by time
	// (#950), on a component by the uuid the caller resolved in scope; an
	// alarm not on the component is ErrAlarmNotFound.
	// A person-addressed notification's recipient is withheld as view says.
	AlarmTimeline(ctx context.Context, componentID, alarmID string, view RecipientView) ([]AlarmTimelineEntry, error)
	ListAlarms(ctx context.Context, componentName string, filter AlarmFilter) ([]Alarm, error)
	// The health reads: the current verdict, why it is what it is, and the
	// recorded transitions inside rng (the zero HealthRange is the whole history).
	// read scopes the system; compRead scopes its member list, so a member the
	// caller may not read is never named (#2459, the fleet dots' rule).
	SystemHealth(ctx context.Context, systemName string, rng HealthRange, read, compRead scope.Set) (*HealthReport, error)
	// SystemHealths is the BULK health read: every system in the read scope with
	// its current verdict, in one statement. The read a LIST paints its health
	// column from, where SystemHealth is the read one system's panel opens (#653).
	SystemHealths(ctx context.Context, read scope.Set) ([]SystemHealthEntry, error)
	// ComponentHealths is the current health of the components named, by uuid, less
	// those outside read (#4036).
	ComponentHealths(ctx context.Context, ids []string, read scope.Set) ([]ComponentHealthEntry, error)
	// LocationHealth is a location's own health over every system beneath it,
	// with the systems sysRead admits as the drill-down: a system the caller
	// may not list or open is never named (#2487). A location outside read is
	// ErrLocationNotFound.
	LocationHealth(ctx context.Context, locationName string, rng HealthRange, read, sysRead scope.Set) (*HealthReport, error)
	// ComponentHealthReport is a component's own current verdict beside its
	// recorded transitions inside rng, in the report shape a system's read
	// serves (no slots, no systems: a component's health is its own alarms).
	// A component outside read is ErrComponentNotFound.
	ComponentHealthReport(ctx context.Context, componentName string, rng HealthRange, read scope.Set) (*HealthReport, error)

	// FleetProjection is the read behind the fleet canvas: the whole in-scope
	// place tree, the systems on it, and one dot per component in each system.
	// Deliberately not a component list (a dot needs an id, a verdict and two
	// flags), and deliberately flat, so the client owns how the fleet is
	// gathered into bands. The three scope sets are separate because they answer
	// three different permissions: a user who may read the place tree but
	// not its components sees the shape of their fleet with no contents.
	FleetProjection(ctx context.Context, locRead, sysRead, compRead scope.Set) (*FleetView, error)

	// LocationPaths answers every location above and including each of ids,
	// outermost first, for a row that says where it is (ADR-3888). One outside
	// read is its name and label with no ID. Two statements at most, however
	// many ids.
	LocationPaths(ctx context.Context, ids []string, read scope.Set) (map[string][]FleetAbove, error)

	// InheritedLocations answers, for components the caller may already read, the
	// uuid of the location of the nearest component above each that has one, for
	// each with none of its own. It never says which component that is. One
	// statement, however many ids.
	InheritedLocations(ctx context.Context, components []string) (map[string]string, error)

	// SearchFleet is the read behind the command palette's name search (#2444):
	// the locations, systems and components whose name or label holds text, at
	// most limit of each kind (capped at SearchMaxLimit), each kind through its
	// own read scope so nothing outside the caller's reach is found. Blank text
	// finds nothing.
	SearchFleet(ctx context.Context, text string, limit int, locRead, sysRead, compRead scope.Set) (*FleetSearchResult, error)

	// PlatformView is the read behind the Platform health page (#1644): the
	// platform system's verdict, each server's identity, and one row per outpost
	// with its platform component's latest figure per PlatformViewGroups key,
	// in a fixed number of statements. The three sets answer three
	// permissions: platform:read for the rows (all-scope, else ErrOutpostForbidden),
	// system:read for the platform verdict, component:read for the figures,
	// verdicts and server identity; short of all-scope, each is omitted.
	PlatformView(ctx context.Context, outpostRead, sysRead, compRead scope.Set) (*PlatformView, error)
	// CapacityInputs reads the deployment's volumes and the servers' latest
	// queue and driver-task figures for the capacity view (#3281). The caller
	// gates it on a fleet-wide read.
	CapacityInputs(ctx context.Context) (*CapacityInputs, error)
	// CatalogStructure reads the catalog as the capacity estimator reads it
	// (#3619): the standards in use and their slots and rules, the component,
	// calc and platform rules, the endpoints, the products' keys and the
	// platform's servers and outposts, every rate zero. The caller gates it on
	// a fleet-wide read.
	CatalogStructure(ctx context.Context) (capacity.CatalogSnapshot, error)
	// CountProductComponents is how many components are of a product, by name
	// or uuid (#3281, the admission of a driver set on a product).
	CountProductComponents(ctx context.Context, product string) (int, error)
	// ReadViews reads view bindings (#1830, ADR-1830) inside one snapshot
	// taken under the tail's mark: each binding's selector resolved in its
	// Read scope (a literal ref outside it is ErrViewEntityNotFound), its
	// history typed by primitive, and the tail cursor the snapshot was taken
	// at.
	ReadViews(ctx context.Context, bindings []ViewBinding) (ViewSnapshot, error)
	// ReadWindowedValue reads one key on one owner period over period (#3173):
	// the value as of the end of a standard window's current and previous
	// spans, from the recorded series, the owner resolved in in.Read.
	ReadWindowedValue(ctx context.Context, in WindowedRead) (*WindowedValue, error)
	// ResolveViewEntities resolves one binding's selector alone, in scope.
	ResolveViewEntities(ctx context.Context, b ViewBinding) ([]ViewEntity, error)
	// ViewTail is the published tail of landed rows a views watch follows;
	// nil when the store keeps none.
	ViewTail() *tail.Hub
	// RecordServerIdentity writes the server's version and boot start time on
	// its platform component (#1644).
	RecordServerIdentity(ctx context.Context, componentID, version string, startedAt time.Time) error

	// The tag tier: the governed key vocabulary and the per-entity value
	// bindings. Minting a key (tag:create) is a tenant-wide governance action;
	// binding a value is the owner's own write, so the binding methods take the
	// owner's read/action scopes. ResolveTags is the per-component effective-tags
	// view (union on key, shadow on value) down the structural cascade.
	ListTags(ctx context.Context) ([]Tag, error)
	DistinctTagValues(ctx context.Context, key string) ([]string, error)
	CreateTag(ctx context.Context, actorID string, spec TagSpec, create scope.Set) (*Tag, error)
	UpdateTag(ctx context.Context, actorID, name string, patch TagPatch, action scope.Set) (*Tag, error)
	DeleteTag(ctx context.Context, actorID, name string, action scope.Set) error
	SetTagBinding(ctx context.Context, actorID, key, ownerKind string, ownerName *string, value string, read, action scope.Set) (*TagBinding, error)
	DeleteTagBinding(ctx context.Context, actorID, key, ownerKind string, ownerName *string, read, action scope.Set) error
	ListEntityTags(ctx context.Context, ownerKind string, ownerName *string, read scope.Set) ([]TagBinding, error)
	ResolveTags(ctx context.Context, componentID, forSystem string, read, systemRead scope.Set) ([]ResolvedTag, error)
	// EffectiveTags batch-resolves the winning effective tags (key -> value) for a
	// set of owners of one kind, feeding the directory Tags column. Scopeless: the
	// caller passes ids already in the read scope (the rowActions batch contract).
	EffectiveTags(ctx context.Context, kind string, ownerIDs []string) (map[string]map[string]string, error)

	// The file tier: a searchable metadata handle over the content-addressed blob
	// store. A file has no fleet placement (tenant-wide), so these methods take no
	// scope; canAdmin gates the per-file sensitive flag (the :admin tier), mirroring
	// the secret sensitivity axis. CreateFile stores the upload as a deduplicated
	// blob and points the handle at it; DeleteFile drops the handle but leaves the
	// blob (GC is a later slice). A file reference is its uuid or its filename
	// (#1133), the filename resolving only where exactly one visible file has it.
	ListFiles(ctx context.Context, canAdmin bool) ([]File, error)
	GetFile(ctx context.Context, ref string, canAdmin bool) (*File, error)
	CreateFile(ctx context.Context, actorID string, spec FileSpec, canAdmin bool) (*File, error)
	DownloadFile(ctx context.Context, ref string, canAdmin bool) (*File, []byte, error)
	DeleteFile(ctx context.Context, actorID, ref string, canAdmin bool) error

	// The settings engine (unscoped: platform config, not fleet data, so no ABAC
	// scope applies; the route gates on settings:<action> only). The single
	// setting_binding table holds only what an operator changed at a cascade level;
	// the base layers (the type's declared defaults, the operator file) live in
	// memory. Slice-0 uses scope "platform" (user_id NULL). Every write is
	// audited.
	GetSettingBindings(ctx context.Context, scope string) ([]SettingBinding, error)
	UpsertSettingBinding(ctx context.Context, actorID, scope, namespace string, doc map[string]any, locks []string) (*SettingBinding, error)
	// MergePatchSettingBinding applies an RFC 7386 merge patch to the (scope,
	// namespace) platform binding as one atomic read-modify-write, serialized against
	// concurrent patches to the same namespace so no update is lost.
	MergePatchSettingBinding(ctx context.Context, actorID, scope, namespace string, patch map[string]any) (*SettingBinding, error)
	DeleteSettingBinding(ctx context.Context, actorID, scope, namespace string) error
	DeleteAllSettingBindings(ctx context.Context, actorID, scope string) error

	// The notification_type catalog (#618): official types from the boot
	// seed, operator types created, patched and deleted; a type addressed by
	// name or uuid. Preview renders against one alarm and writes nothing.
	UpsertNotificationType(ctx context.Context, t NotificationType) error
	ListNotificationTypes(ctx context.Context) ([]NotificationType, error)
	GetNotificationType(ctx context.Context, ref string) (*NotificationType, error)
	CreateNotificationType(ctx context.Context, actorID string, spec NotificationTypeSpec) (*NotificationType, error)
	UpdateNotificationType(ctx context.Context, actorID, ref string, patch NotificationTypePatch) (*NotificationType, error)
	DeleteNotificationType(ctx context.Context, actorID, ref string) error
	PreviewNotificationType(ctx context.Context, ref, componentID, alarmID, transition string, subject, text *string) (*NotificationPreview, error)
	// The dashboard catalog (#1829): shared by the whole install, so a read
	// takes no scope and a write takes an all-scope grant (else
	// ErrDashboardForbidden). The list leaves the document out. edit changes
	// the row under its lock and refuses the write by returning an error.
	ListDashboards(ctx context.Context) ([]Dashboard, error)
	GetDashboard(ctx context.Context, ref string) (*Dashboard, error)
	CreateDashboard(ctx context.Context, actorID string, spec DashboardSpec, create scope.Set) (*Dashboard, error)
	UpdateDashboard(ctx context.Context, actorID, ref string, action scope.Set, edit func(*Dashboard) error) (*Dashboard, error)
	DeleteDashboard(ctx context.Context, actorID, ref string, action scope.Set) error
	// The notification_target (#618): admin-only, every operation an
	// all-scope grant (else ErrNotificationTargetForbidden). The URL is
	// sensitive: reads carry it for the API to mask, the reveal audits it.
	ListNotificationTargets(ctx context.Context, read scope.Set) ([]NotificationTarget, error)
	GetNotificationTarget(ctx context.Context, ref string, read scope.Set) (*NotificationTarget, error)
	// Binding a secret takes the caller's right to bind it (SecretUse, secret:bind);
	// binding a group, a person or a role the directory's read (PeopleUse).
	CreateNotificationTarget(ctx context.Context, actorID string, spec NotificationTargetSpec, create scope.Set, use SecretUse, people PeopleUse) (*NotificationTarget, error)
	UpdateNotificationTarget(ctx context.Context, actorID, ref string, patch NotificationTargetPatch, action scope.Set, use SecretUse) (*NotificationTarget, error)
	DeleteNotificationTarget(ctx context.Context, actorID, ref string, action scope.Set) error
	RevealNotificationTargetURL(ctx context.Context, actorID, ref string, action scope.Set) (string, error)
	// TargetForTest unseals a target's credential for the :test send, and
	// AuditTargetTest records that send's result.
	TargetForTest(ctx context.Context, ref string, action scope.Set) (*TargetSend, error)
	AuditTargetTest(ctx context.Context, actorID, targetID string, status int, ok bool, reason string) error
	// EgressPolicy reads the install's egress allow list.
	EgressPolicy(ctx context.Context) (egress.Policy, error)
	// MailRelay reads the install's mail relay for a :test send (#1317).
	MailRelay(ctx context.Context) (*MailRelay, string, error)
	// MergePatchNotificationSettings patches the notification namespace,
	// judging the mail relay's secret binding on the result (the bind right).
	MergePatchNotificationSettings(ctx context.Context, actorID string, patch map[string]any, use SecretUse) (*SettingBinding, error)
	// OmnibotModel reads the model omnibot runs on, its key unsealed (#2109);
	// nil when none is configured. Never returned by a route.
	OmnibotModel(ctx context.Context) (*OmnibotModelConfig, error)
	// MergePatchAssistantSettings patches the assistant namespace, judging
	// the model key's binding on the result (the bind right).
	MergePatchAssistantSettings(ctx context.Context, actorID string, patch map[string]any, use SecretUse) (*SettingBinding, error)
	// Single sign-on (#2362, ADR-2361): the provider (its client secret
	// unsealed; never returned by a route), the settings patch judging the
	// secret's binding, a sign-in's state, the identity links, the sign-in
	// through one, and the re-check sweep's reads and writes.
	SSOProvider(ctx context.Context, name string) (*SSOProvider, error)
	SSOProviders(ctx context.Context) ([]string, error)
	MergePatchSSOSettings(ctx context.Context, actorID string, patch map[string]any, use SecretUse) (*SettingBinding, error)
	CreateOIDCState(ctx context.Context, s OIDCState) error
	ConsumeOIDCState(ctx context.Context, stateHash []byte) (*OIDCState, error)
	LinkIdentity(ctx context.Context, actorID, userID, identifier string) (*IdentityLink, error)
	UnlinkIdentity(ctx context.Context, actorID, userID, linkID string) error
	ListIdentityLinks(ctx context.Context, userID string) ([]IdentityLink, error)
	SignInByIdentity(ctx context.Context, in SSOSignIn) (*User, time.Time, error)
	LinksToRecheck(ctx context.Context, issuer string) ([]LinkRecheck, error)
	ClaimLinkRecheck(ctx context.Context, linkID string, lease time.Duration) (LinkRecheck, bool, error)
	ReleaseLinkRecheck(ctx context.Context, linkID string, claim time.Time) error
	AcceptLinkRefresh(ctx context.Context, linkID string, claim time.Time, rotated string, grace time.Duration, groups *IdPGroups) error
	RevokeLink(ctx context.Context, linkID string, claim time.Time, reason string) (int, error)
	// The correlation rules (#4174): which alarm can cause which. Reads are open
	// like a catalog's; a write needs an all-scope grant, and a shipped rule takes
	// only its enabled switch. UpsertCorrelationRules is the boot seed's. A change
	// leaves the open alarms as they are unless include takes them in, after
	// PreviewCorrelationRule has shown what would happen; the preview writes nothing.
	// ExplainAlarm reads one alarm of a component and, when it is open and
	// nothing causes it, what each correlation rule says of it, evaluated from what
	// read admits alone.
	ExplainAlarm(ctx context.Context, componentID, alarmID string, read scope.Set) (*Alarm, []CorrelationVerdict, error)
	ListCorrelationRules(ctx context.Context) ([]CorrelationRule, error)
	GetCorrelationRule(ctx context.Context, ref string) (*CorrelationRule, error)
	CreateCorrelationRule(ctx context.Context, actorID string, spec CorrelationRuleSpec, create, read scope.Set) (*CorrelationRule, error)
	UpsertCorrelationRules(ctx context.Context, specs []CorrelationRuleSpec) error
	UpdateCorrelationRule(ctx context.Context, actorID, ref string, patch CorrelationRulePatch, include CorrelationInclude, action scope.Set) (*CorrelationRule, error)
	DeleteCorrelationRule(ctx context.Context, actorID, ref string, include CorrelationInclude, action scope.Set) error
	PreviewCorrelationRule(ctx context.Context, change CorrelationRuleChange, read scope.Set, people *RecipientView) (*CorrelationRulePreview, error)
	CheckCorrelationWhen(ctx context.Context, when string, fleet bool) (*CorrelationWhenCheck, error)
	// The action rule (#618): reads catalog-shaped, writes all-scope.
	ListActionRules(ctx context.Context) ([]ActionRule, error)
	// UpsertNotificationTarget and UpsertActionRule install the shipped
	// routing from the boot seed (#1987), marked official: authoritative on
	// what ships, the enabled switch the operator's.
	UpsertNotificationTarget(ctx context.Context, spec NotificationTargetSpec) error
	UpsertActionRule(ctx context.Context, spec ActionRuleSpec) error
	GetActionRule(ctx context.Context, ref string) (*ActionRule, error)
	CreateActionRule(ctx context.Context, actorID string, spec ActionRuleSpec, create scope.Set) (*ActionRule, error)
	UpdateActionRule(ctx context.Context, actorID, ref string, patch ActionRulePatch, action scope.Set) (*ActionRule, error)
	DeleteActionRule(ctx context.Context, actorID, ref string, action scope.Set) error
	// Personal action rules (#1353): the owner's alone, every query carrying
	// the ownership predicate; another's rule is ErrActionRuleNotFound.
	ListPersonalRules(ctx context.Context, ownerID string) ([]ActionRule, error)
	GetPersonalRule(ctx context.Context, ownerID, ref string) (*ActionRule, error)
	CreatePersonalRule(ctx context.Context, actorID, ownerID string, spec PersonalRuleSpec) (*ActionRule, error)
	UpdatePersonalRule(ctx context.Context, actorID, ownerID, ref string, patch PersonalRulePatch) (*ActionRule, error)
	DeletePersonalRule(ctx context.Context, actorID, ownerID, ref string) error
	TestPersonalRule(ctx context.Context, ownerID, ref string, draft RuleDraft, read scope.Set, limit int) ([]RuleMatch, error)
	// Omnibot conversations (#2113): the owner's alone, every query carrying
	// the ownership predicate; another's is ErrAssistantConversationNotFound.
	CreateAssistantConversation(ctx context.Context, actorID, ownerID, name string) (*AssistantConversation, error)
	ListAssistantConversations(ctx context.Context, ownerID string) ([]AssistantConversation, error)
	GetAssistantConversation(ctx context.Context, ownerID, name string) (*AssistantConversation, []AssistantMessage, error)
	AppendAssistantMessages(ctx context.Context, actorID, ownerID, name string, in AssistantAppend) (*AssistantConversation, error)
	// ClaimAssistantRun and ReleaseAssistantRun hold a conversation for one
	// server run at a time (#2121).
	ClaimAssistantRun(ctx context.Context, ownerID, name string, in AssistantRunClaim) error
	ReleaseAssistantRun(ctx context.Context, ownerID, name, run string) error
	// TakeAssistantCall, under the run's claim, checks that callID is the call
	// the conversation waits on and, with spend, clears it before the run
	// executes the call, so an approved call runs at most once (#2132).
	TakeAssistantCall(ctx context.Context, actorID, ownerID, name, run, callID string, spend bool) error
	DeleteAssistantConversation(ctx context.Context, actorID, ownerID, name string) error
	// PruneAssistantConversations deletes up to limit conversations last
	// changed before before (#2113).
	PruneAssistantConversations(ctx context.Context, before time.Time, limit int) (int64, error)
	// PruneEndedInstances is retention for ended table instances (#2887,
	// ADR-2877 point 7): up to limit rows ended before before, with their
	// series, once no sample of those series is left.
	PruneEndedInstances(ctx context.Context, before time.Time, limit int) (int64, error)
	// AssistantSettings is the effective assistant namespace (#2113).
	AssistantSettings(ctx context.Context) (settings.AssistantSettings, error)
	// Group opt-out (#1354): a person opts out of a platform rule that
	// allows it, or back in.
	SetRuleOptOut(ctx context.Context, actorID, userID, ref string, out bool) (*ActionRule, error)
	// The notification delivery rows (#618): every read scoped by the
	// alarm's component; the drain takes one due row per call.
	// A person-addressed row's recipient is withheld as view says (#1341).
	ListNotifications(ctx context.Context, f NotificationFilter, read, sysRead scope.Set, view RecipientView) ([]Notification, error)
	GetNotification(ctx context.Context, id string, read, sysRead scope.Set, view RecipientView) (*Notification, error)
	RetryNotification(ctx context.Context, actorID, id string, read, sysRead, action scope.Set, view RecipientView) (*Notification, error)
	// The inbox (#1341): the caller's own inbox rows, scoped by their
	// component read scope at read; another's entry is not found.
	ListInbox(ctx context.Context, userID string, f InboxFilter, read, sysRead scope.Set) (*Inbox, error)
	MarkInboxRead(ctx context.Context, actorID, userID, id string, read, sysRead scope.Set) (*Notification, error)
	MarkInboxAllRead(ctx context.Context, actorID, userID string, read, sysRead scope.Set) (int, error)
	DeliverNext(ctx context.Context, send SendFunc) (bool, error)
	NotificationBacklog(ctx context.Context) (int, error)

	// Close releases the underlying connection pool. Idempotent at the pool
	// level; call once on shutdown.
	Close()
}

// PG is the Postgres-backed Gateway implementation over a pgx connection pool.
type PG struct {
	// observedRelay carries read-again owners across a server cluster (#4433);
	// nil is this server's tail alone.
	observedRelay atomic.Pointer[func([]ObservedOwner)]
	// systemCountMu queues this process's system-adding writes ahead of the
	// advisory lock (WithSystemCountLock, #3434).
	systemCountMu sync.Mutex
	// settler fills in what links left (record_subject.go).
	settler recordSettler
	// healthSwitched is set once this gateway has seen every system's health
	// come from its alarms (healthSwitchDone, #3656); it never goes back.
	healthSwitched atomic.Bool
	// switchFailAfterRecompute, set only by a test, fails the flip after
	// its recompute and before its commit.
	switchFailAfterRecompute error
	// slotOverrideRead, set only by a test, runs after a slot override write
	// reads the row it will replace.
	slotOverrideRead func()
	// correlation is the correlation rules that are on, kept between rounds
	// (ruleSet, #4174). correlationWait, set only by a test, takes the place of
	// the correlationWait default while it is not zero.
	correlation     atomic.Pointer[ruleSet]
	correlationWait atomic.Int64
	// pastRulesLooked is when this server last looked for earlier forms of
	// correlation rules that no open alarm needs, in unix nanoseconds.
	pastRulesLooked atomic.Int64
	// relatedHorizon is how far the pass that links related events may move its
	// mark (LinkRelated).
	relatedHorizon reconcileHorizon

	// pastRulesSeen is what that look saw (tendPastCorrelationRules).
	pastRulesSeen atomic.Pointer[pastRulesSeen]

	// evaluationWait, set only by a test, takes the place of the
	// evaluationWait default while it is not zero. It is atomic since the
	// filling in reads it from its own goroutine.
	evaluationWait atomic.Int64

	// placementHook, when set, is called by a placement write's secret guard
	// after its snapshots are read and before it commits. Only tests set it.
	placementHook func()

	// pipeline is the evaluation pipeline the server's tick runs (CalcTick,
	// EventTick), built on first use; a pipeline built for the gateway
	// (NewPipeline) takes its place, so the wakes reach the one that evaluates.
	pipeline   *Pipeline
	pipelineMu sync.Mutex

	// waker carries a landing's wakes to the holder's evaluator, the in-process
	// one when nil (WithWaker). eventKick asks the server's tick for an event
	// pass at once; eventsDriven says a caller asked for it, so a landing does
	// not evaluate what it woke itself. dueRows counts the due mark rows landings
	// wrote.
	waker        atomic.Pointer[Waker]
	eventKick    chan struct{}
	eventsDriven atomic.Bool
	dueRows      atomic.Int64

	// evaluateFailed and markFailed count event rule evaluations that failed at
	// ingest, and those whose retry mark could not be written (#3341).
	evaluateFailed, markFailed atomic.Int64

	// held is the gateway pool's connection hold time (#3281).
	held heldTally

	// serverComponent is the platform component of the server this gateway
	// belongs to, set when it boots (EnsureServerComponent). The server's own
	// collection (#3513) reports its figures there, since it is no outpost
	// with a component of its own.
	serverComponent atomic.Pointer[string]

	pool   *pgxpool.Pool
	secret secret.Provider
	blob   blob.Store
	tracer pgx.QueryTracer

	// The settings the gateway itself reads. Today that is the acronym
	// dictionary the label engine titles with (#684); the file and env layers
	// are captured at construction and the platform layer is read live off
	// the pool, so an operator's edit reaches the next render without a
	// restart. labelEngines holds the engine built from whatever the last
	// read resolved.
	settingsFile settings.Doc
	settingsEnv  settings.Doc
	settings     *settings.Service
	labelEngines label.EngineCache
	// envSecrets is the env-backed platform secrets the server declared at
	// boot (InstallEnvSecrets, #2223), by name; memory only, never sealed or
	// written. Installed before the server serves and never changed after.
	envSecrets map[string]*envSecret
	// judges is each event rule's compiled criteria, per rule version.
	judges ruleJudges
	// calcs is each calc rule's reduce compile result, per rule version and
	// key types.
	calcs calcCompiles
	// calcHook is a test seam on the calc drain (calc_export_test.go);
	// nil in production.
	calcHook func(stage string) error
	// foldMarkRetry is when the folds' marks may next try to move after a
	// move failed (UnixNano; zero for now), #3103's backoff.
	foldMarkRetry atomic.Int64
	// strippedEmits remembers each (task, key) emit the worklist dropped for
	// the writer ruling, so the drop is logged once, not on every pull.
	strippedEmits sync.Map
	// tail is the rows each sample-write commit landed, the live edge a view
	// binding reads after its history (ADR-1830); nil in a PG built without
	// NewPG, which publishes nothing.
	tail *tail.Hub
	// changes publishes the change lane's notices on tail when the
	// transaction that noted them commits (#2731).
	changes *changeTracer
	// The standard rule evaluator's process state (#3207): the systems this
	// process marked due, the keys any rule reads, who holds a system's
	// evaluation (nil: this process, soleHolder).
	standardDue  dueSet
	standardKeys keySet
	holder       EvaluationHolder
	// evalWatch is the evaluators listening for the writes that move what
	// they hold in memory (eval_moves.go, #3340).
	evalWatch evalWatch
	// standardWatermark is how far the reconcile has read the property lane
	// (#3207): every row at or below it that will ever commit has been read,
	// so a mark lost to a crash is caught on the next tick. A fresh process
	// starts from the newest row less a margin.
	standardWatermark atomic.Int64
	// standardNoted is the property rows the landings noted, and the rows
	// the reconcile read, above the watermark, which it passes over (#3535).
	standardNoted notedRows
	// standardHorizon is the reconcile passes whose newest id the watermark
	// cannot move to yet: a transaction that may own a row below it is still
	// running (#3650).
	standardHorizon reconcileHorizon
	// dropStandardMarks is a test's injected loss of in-memory marks.
	dropStandardMarks atomic.Bool
	// reconcileReads counts the reconcile's reads of property rows, and
	// reconcileMarks the systems it marked, so a test can prove a pass with
	// nothing lost reads and marks nothing (#3535).
	reconcileReads, reconcileMarks atomic.Int64
	// evaluationHook is a test seam on a system's standard-rule evaluation
	// (system_alarms_export_test.go): an error fails that evaluation.
	evaluationHook func(systemID string) error
	// ruleLockRoundHook is a test seam between the rounds in which an
	// evaluation takes its rules' locks (lockSystemRulesShared): round counts
	// from 1.
	ruleLockRoundHook func(systemID string, round int)
	// bindingWriteHook is a test seam on a system event rule binding's
	// write, once it holds its rule (lockRuleForBindingWrite): an error
	// fails the write.
	bindingWriteHook func(ruleID string) error
	// wideBindingWrites is a test seam: a binding write on a rule bound at
	// the platform takes the rule's evaluating lock exclusive, as every
	// binding write did before #3655, so a test can see that lock hold up
	// other systems' rule rounds.
	wideBindingWrites bool
	// batchHook is a test seam on the pipeline's batches: it is called as a
	// series batch ("series") and a calc batch ("calc") begins, and an error
	// fails the batch (eval_fallback_forget_export_test.go). A series batch
	// calls it again ("read") once it has read its newest samples, before it
	// takes any lock.
	batchHook func(stage string) error
}

// Option configures a PG at construction. The secret provider is optional so
// the CLI lanes that never touch secrets (token, migrate) need not build a KEK;
// a secret write without a provider fails with ErrNoSecretProvider rather than a
// nil panic.
type Option func(*PG)

// WithSecretProvider installs the envelope-encryption provider the secret writes
// seal with. The server and the dev-seed lanes pass one; a nil provider leaves
// secret writes disabled.
func WithSecretProvider(prov secret.Provider) Option {
	return func(p *PG) { p.secret = prov }
}

// WithBlobStore overrides the default pgblobs backend the file bytes are stored
// behind (an S3-compatible or disk backend implementing the same blob.Store).
// Unset, the gateway uses the pgblobs backend over its own pool.
func WithBlobStore(store blob.Store) Option {
	return func(p *PG) { p.blob = store }
}

// WithSettingsFile installs the operator settings file layer the gateway's own
// settings reads resolve through, the same parsed document the API's settings
// service is built from.
//
// The gateway needs it because it reads a setting itself (the acronym
// dictionary), and it needs it passed IN rather than loaded here because the
// file's path is a bootstrap config the server owns and the other run modes do
// not have. A lane that passes none resolves the declared defaults and the
// database binding, which is every layer that lane HAS; the alternative,
// skipping the file quietly, would render labels from one dictionary while the
// settings read served another.
func WithSettingsFile(doc settings.Doc) Option {
	return func(p *PG) { p.settingsFile = doc }
}

// WithSettingsEnv installs the env settings layer the gateway's settings
// reads resolve through (#2223), the layer between the operator file and the
// platform binding. Like the file layer it is captured once at boot, because
// the process environment is the interface and rotation is a restart; the
// gateway needs it for the same reason it needs the file, so its own reads
// cannot answer differently from the API's.
func WithSettingsEnv(doc settings.Doc) Option {
	return func(p *PG) { p.settingsEnv = doc }
}

// WithQueryTracer installs a pgx query tracer on every connection the pool
// opens: pgx calls it at the start and end of each Query, QueryRow and Exec, so
// it observes every statement the gateway issues, whichever gateway method
// issued it. That whole-pool reach is the point. The read paths query p.pool
// directly rather than a querier a caller injected, so a wrapper around some
// argument cannot see them, and this is the only seam that can. Production
// observability first (an OpenTelemetry pgx tracer attaches here); the test
// harness uses it to count round trips, which is how this repo asserts a LIST
// has not regressed into an N+1 (storagetest.NewCountingDB).
//
// Unlike the other options, this one has to reach the CONNECTION config rather
// than the gateway struct, which is why NewPG parses the DSN into a config and
// builds the pool from that.
func WithQueryTracer(tracer pgx.QueryTracer) Option {
	return func(p *PG) { p.tracer = tracer }
}

// NewPG opens a pgx pool against dsn and verifies connectivity once before
// returning, so a bad DSN or an unreachable database fails fast at boot rather
// than on the first query.
//
// The options are applied BEFORE the pool is built, because a query tracer
// belongs to the connection config pgxpool reads as it opens each connection:
// an option applied afterwards could never install one. Nothing an option sets
// reads the pool, so the earlier application is invisible to the other two, and
// the pool-derived default (the pgblobs store) is filled in afterwards only
// where WithBlobStore left none.
func NewPG(ctx context.Context, dsn string, opts ...Option) (*PG, error) {
	p := &PG{tail: tail.New(tailCommits, tailBytes, tail.MaxAge(tailMaxAge)), eventKick: make(chan struct{}, 1)}
	for _, opt := range opts {
		opt(p)
	}
	// A URL-form DSN is checked through redact first: pgx masks the password
	// it quotes, but its parse detail still quotes the piece of a password
	// with a reserved character that it misread as a port or an escape.
	if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
		if _, err := redact.ParseURL(dsn, "the database DSN ($OMNIGLASS_DSN or $DATABASE_URL)"); err != nil {
			return nil, fmt.Errorf("storage: %w", err)
		}
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("storage: the database DSN ($OMNIGLASS_DSN or $DATABASE_URL) does not parse: %s", pgParseReason(err))
	}
	p.changes = newChangeTracer(p.tail)
	cfg.ConnConfig.Tracer = p.changes
	if p.tracer != nil {
		cfg.ConnConfig.Tracer = multitracer.New(p.tracer, p.changes)
	}
	p.held.install(cfg)
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("storage: open pool: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("storage: ping: %w", err)
	}
	p.pool = pool
	if p.blob == nil {
		p.blob = NewPGBlobStore(pool)
	}
	// The gateway's own settings resolver. It is built here rather than injected
	// because the only thing it needs beyond the file layer is a reader for the
	// platform binding, which is this gateway: injecting a service that closes
	// over the gateway would make the two mutually constructing, and the settings
	// package deliberately does not import storage.
	p.settings = settings.NewService(p.settingsFile, p.settingsEnv, func(ctx context.Context, scope string) (settings.Doc, map[string][]string, error) {
		return p.settingLevel(ctx, p.pool, scope)
	})
	p.learnHealthSwitch(ctx)
	return p, nil
}

// PoolSize is the most connections the gateway's pool opens: the DSN's
// pool_max_conns, or pgx's default. The bus holds its worklist workers under
// it (#1577).
func (p *PG) PoolSize() int { return int(p.pool.Config().MaxConns) }

// PoolStat is the gateway pool at a moment (#1627): its connections in use,
// idle and open against its most, and its running totals of acquires, of the
// acquires that found it exhausted and of the time they waited. The acquires
// are the denominator the waits are a share of (#1980).
type PoolStat struct {
	Acquired          int
	Idle              int
	Total             int
	Max               int
	AcquireCount      int64
	EmptyAcquireCount int64
	EmptyAcquireWait  time.Duration
	// Releases and Held are the connections handed back and the time they
	// were held, a running total: what the pool as a queue (#3281) reads
	// its service time from. pgx counts acquires and the time they waited,
	// not how long a connection was kept.
	Releases int64
	Held     time.Duration
}

// PoolStat reads the gateway pool now.
func (p *PG) PoolStat() PoolStat {
	s := p.pool.Stat()
	return PoolStat{
		Acquired:          int(s.AcquiredConns()),
		Idle:              int(s.IdleConns()),
		Total:             int(s.TotalConns()),
		Max:               int(s.MaxConns()),
		AcquireCount:      s.AcquireCount(),
		EmptyAcquireCount: s.EmptyAcquireCount(),
		EmptyAcquireWait:  s.EmptyAcquireWaitTime(),
		Releases:          p.held.releases.Load(),
		Held:              time.Duration(p.held.nanos.Load()),
	}
}

// settingLevel reads the binding rows at a scope and adapts them into a
// settings level. The querier is a parameter because a gateway path resolving a
// setting inside its own transaction must read it there.
func (p *PG) settingLevel(ctx context.Context, q querier, scope string) (settings.Doc, map[string][]string, error) {
	rows, err := settingBindingsOn(ctx, q, scope)
	if err != nil {
		return nil, nil, err
	}
	doc, locks := SettingLevel(rows)
	return doc, locks, nil
}

// SettingLevel adapts binding rows into the shape the settings resolver takes:
// one document per namespace, plus the locked key-paths. Pure, and exported
// because every caller building a settings.Service over this gateway needs the
// same adaptation and there is no reason for each to spell it out.
func SettingLevel(rows []SettingBinding) (settings.Doc, map[string][]string) {
	doc := settings.Doc{}
	locks := map[string][]string{}
	for _, r := range rows {
		doc[r.Namespace] = r.Doc
		if len(r.Locks) > 0 {
			locks[r.Namespace] = r.Locks
		}
	}
	return doc, locks
}

// Settings is the gateway's settings resolver: the declared defaults, the
// operator file captured at construction, and the platform override read live
// off the pool. It is exported so the server wires ONE resolver into the API
// rather than building a second one over the same rows.
func (p *PG) Settings() *settings.Service { return p.settings }

// Ping checks backend reachability through the pool.
func (p *PG) Ping(ctx context.Context) error {
	if err := p.pool.Ping(ctx); err != nil {
		return fmt.Errorf("storage: ping: %w", err)
	}
	return nil
}

// Close releases the pool.
func (p *PG) Close() {
	p.waitRecordValues(true)
	p.pool.Close()
}

// pgParseReason is pgx's reason a DSN does not parse, without the DSN. pgx
// quotes the DSN in its error with the user:password masked, but not a
// `?password=` query parameter, so a parameter pgx refuses (one lib/pq, and so
// the migrations, accepts) printed the password (#979's review). Its message is
// "cannot parse `<dsn>`: <reason>", and the reason (the parameter at fault and
// why) is the part an operator acts on. Taking what follows the LAST "`: "
// keeps only the reason, however the DSN itself is spelled, since the
// separator after the DSN is always at or before it.
func pgParseReason(err error) string {
	var pce *pgconn.ParseConfigError
	if !errors.As(err, &pce) {
		return "the parse error is withheld, since it can quote the DSN"
	}
	msg := pce.Error()
	if i := strings.LastIndex(msg, "`: "); i >= 0 {
		return msg[i+len("`: "):]
	}
	return "the parse error is withheld, since it can quote the DSN"
}

// tailCommits is how many sample-write commits the tail keeps for a view
// watch to resume through, and tailBytes the most their rows may hold (a
// burst of long log lines fills it before the commit count does); a cursor
// older than the ring re-reads history.
//
// tailMaxAge is the resume window (#2873): how long a commit is held for a
// stream that dropped to come back to. The console's hub reconnects in at
// most 30 s of backoff and a watch re-opens at once when its 15 minute
// lifetime ends, so two minutes carries a stream through a few failed
// attempts or a server's proxy restart; a tab hidden for longer closes its
// stream and re-reads history on return, as it does past any ring.
const (
	tailCommits = 4096
	tailBytes   = 64 << 20
	tailMaxAge  = 2 * time.Minute
)
