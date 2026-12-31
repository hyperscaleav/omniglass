package api

import (
	"context"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/busca"
	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

type outpostBody struct {
	Name             string            `json:"name"`
	Label            string            `json:"label,omitempty"`
	Description      string            `json:"description,omitempty"`
	Location         *string           `json:"location,omitempty" doc:"The location the outpost sits in (descriptive placement, not scope)"`
	LocationID       *string           `json:"location_id,omitempty" doc:"The location's id; the stable form of location. Absent where the caller may not read the location (location:read)"`
	Above            []fleetAboveBody  `json:"above,omitempty" doc:"Every location above the outpost, outermost first and the one it sits in last. One the caller may not read is its name and label alone, with no id (ADR-3888). Absent when the outpost has no location"`
	Enrolled         bool              `json:"enrolled"`
	LastHeartbeatAt  *time.Time        `json:"last_heartbeat_at,omitempty"`
	EnrolledAt       *time.Time        `json:"enrolled_at,omitempty"`
	ReleaseVersion   *string           `json:"release_version,omitempty" doc:"The release the outpost runs, from its last heartbeat; absent before the first, or when the outpost is too old to say"`
	ReleaseRefusal   string            `json:"release_refusal,omitempty" doc:"Why the outpost needs an upgrade: it runs a version the server does not work with, so the server sends it no work or commands and accepts none of its data, which the outpost holds. Absent when the versions work together, or before its first heartbeat"`
	ReleaseMismatch  bool              `json:"release_mismatch,omitempty" doc:"The outpost works with the server but runs a different version of it (a patch apart). Nothing is paused; put both on the same version when you can"`
	ServerRelease    string            `json:"server_release,omitempty" doc:"The release the server runs, which this outpost should be upgraded to. Present only with release_refusal or release_mismatch"`
	ServerReleaseURL string            `json:"server_release_url,omitempty" doc:"The page to download server_release from. Present only with release_refusal or release_mismatch, and only when the server runs a tagged release, not a development build"`
	OrphanedBatches  int64             `json:"orphaned_batches" doc:"How many of this outpost's telemetry batches the server dropped because their task is not placed on this outpost (moved to another outpost, or unknown): the confinement fence, counted rather than silent. A rising count means the outpost is collecting for a task it no longer holds"`
	LastOrphanedAt   *time.Time        `json:"last_orphaned_at,omitempty" doc:"When the newest orphaned batch arrived"`
	EffectiveTags    map[string]string `json:"effective_tags,omitempty" doc:"The resolved effective tags (key -> winning value) on this outpost: its direct bindings plus propagating platform tags. For the Tags column and the blade pills."`
}

func toOutpostBody(n *storage.Outpost, server string) outpostBody {
	var refusal, updateTo string
	var mismatch bool
	if n.LastHeartbeatAt != nil {
		var release string
		if n.ReleaseVersion != nil {
			release = *n.ReleaseVersion
		}
		refusal = collection.ReleaseRefusal(server, release)
		mismatch = collection.ReleaseDiffers(server, release)
	}
	if refusal != "" || mismatch {
		updateTo = collection.CleanRelease(server)
	}
	return outpostBody{
		ReleaseVersion: n.ReleaseVersion, ReleaseRefusal: refusal, ReleaseMismatch: mismatch,
		ServerRelease: updateTo, ServerReleaseURL: collection.ReleaseURL(updateTo),
		Name: n.Name, Label: n.Label, Description: n.Description, Location: n.LocationName, LocationID: n.LocationID,
		Enrolled: n.Enrolled, LastHeartbeatAt: n.LastHeartbeatAt, EnrolledAt: n.EnrolledAt,
		OrphanedBatches: n.OrphanedBatches, LastOrphanedAt: n.LastOrphanedAt,
	}
}

// locateOutposts says where each outpost sits: the locations above it, and its
// location's id only where the caller may open that location.
func (a *authenticator) locateOutposts(ctx context.Context, gw storage.Gateway, bodies ...*outpostBody) error {
	var at []string
	for _, b := range bodies {
		if b.LocationID != nil {
			at = append(at, *b.LocationID)
		}
	}
	above, err := a.locationsAbove(ctx, gw, at)
	if err != nil {
		return err
	}
	for _, b := range bodies {
		if b.LocationID == nil {
			continue
		}
		if b.Above = above[*b.LocationID]; !mayOpen(b.Above) {
			b.LocationID = nil
		}
	}
	return nil
}

// outpostOut is the single-row response of every outpost route.
func (a *authenticator) outpostOut(ctx context.Context, gw storage.Gateway, n *storage.Outpost, version string) (*outpostOutput, error) {
	out := &outpostOutput{Body: toOutpostBody(n, version)}
	return out, a.locateOutposts(ctx, gw, &out.Body)
}

type listOutpostsOutput struct {
	Body struct {
		Outposts []outpostBody `json:"outposts"`
	}
}

type outpostOutput struct {
	Body outpostBody
}

// outpostReachBody is an endpoint's reachability on an outpost's list.
type outpostReachBody struct {
	Value     string    `json:"value" doc:"The latest reachability: up or down"`
	ChangedAt time.Time `json:"changed_at" doc:"When the reachability last changed. One is stored only on a change, so this is not how fresh it is: last_seen_at is"`
}

// outpostEndpointBody is one endpoint an outpost collects (#3579).
type outpostEndpointBody struct {
	ID             string            `json:"id" doc:"The endpoint's uuid"`
	Name           string            `json:"name" doc:"The endpoint's name on its component"`
	Label          string            `json:"label,omitempty" doc:"The endpoint's label, when it has one"`
	Transport      string            `json:"transport" doc:"How the endpoint is reached (icmp, tcp, http, ...)"`
	Component      *string           `json:"component,omitempty" doc:"The name of the component the endpoint belongs to; absent for one with none"`
	ComponentID    *string           `json:"component_id,omitempty" doc:"The component's uuid"`
	ComponentLabel *string           `json:"component_label,omitempty" doc:"The component's label, else its name"`
	System         *string           `json:"system,omitempty" doc:"The name of the component's primary system, when it is a member of one"`
	SystemID       *string           `json:"system_id,omitempty" doc:"The system's uuid"`
	SystemLabel    *string           `json:"system_label,omitempty" doc:"The system's label, else its name"`
	Location       *string           `json:"location,omitempty" doc:"The name of the component's location, when it is placed"`
	LocationID     *string           `json:"location_id,omitempty" doc:"The location's uuid"`
	LocationLabel  *string           `json:"location_label,omitempty" doc:"The location's label, else its name"`
	TaskEnabled    bool              `json:"task_enabled" doc:"Whether an enabled task collects the endpoint. False means the outpost does not probe it"`
	Reach          *outpostReachBody `json:"reach,omitempty" doc:"The reachability and when it last changed; absent before the first probe lands"`
	LastSeenAt     *time.Time        `json:"last_seen_at,omitempty" doc:"When the endpoint last delivered anything, by the server's clock; absent until it first does. Older than fresh_for_seconds, its reachability is stale"`
}

type listOutpostEndpointsOutput struct {
	Body struct {
		Outpost         string                `json:"outpost" doc:"The outpost's name"`
		FreshForSeconds int                   `json:"fresh_for_seconds" doc:"How long an endpoint stays fresh after last_seen_at. Past it, its reachability is stale: the last one heard, not a live one. The console works this out on its own clock, so time passing needs no request"`
		Endpoints       []outpostEndpointBody `json:"endpoints"`
	}
}

func toOutpostEndpointBody(e storage.OutpostEndpoint) outpostEndpointBody {
	b := outpostEndpointBody{
		ID: e.ID, Name: e.Name, Label: e.Label, Transport: e.Transport,
		Component: e.Component, ComponentID: e.ComponentID, ComponentLabel: e.ComponentLabel,
		System: e.System, SystemID: e.SystemID, SystemLabel: e.SystemLabel,
		Location: e.Location, LocationID: e.LocationID, LocationLabel: e.LocationLabel,
		TaskEnabled: e.TaskEnabled, LastSeenAt: e.LastSeenAt,
	}
	if e.Reach != nil && e.ReachAt != nil {
		b.Reach = &outpostReachBody{Value: *e.Reach, ChangedAt: *e.ReachAt}
	}
	return b
}

type outpostPathInput struct {
	Name string `path:"name" doc:"The outpost's unique name"`
}

type createOutpostInput struct {
	Body struct {
		Name        string  `json:"name" minLength:"1" maxLength:"100" pattern:"^[a-z0-9][a-z0-9-]*$" doc:"Globally unique outpost name (lowercase letters, digits, and hyphens); it is also the outpost's NATS subject token, which is why the rule forbids a dot"`
		Label       string  `json:"label,omitempty" doc:"Operator label; falls back to the name when empty"`
		Description string  `json:"description,omitempty" doc:"Free-form operator notes about the outpost"`
		Location    *string `json:"location,omitempty" doc:"Optional location the outpost sits in, by name or id (descriptive placement, not scope)"`
	}
}

// updateOutpostInput is the PATCH body: a nil field is left unchanged. Name is not
// patchable (the immutable fleet address). A Location of "" clears the placement.
type updateOutpostInput struct {
	Name string `path:"name"`
	Body struct {
		Label       *string `json:"label,omitempty" doc:"A new operator-facing label"`
		Description *string `json:"description,omitempty" doc:"New free-form operator notes"`
		Location    *string `json:"location,omitempty" doc:"Set the outpost's location by name or id, or \"\" to clear it"`
	}
}

type enrollOutput struct {
	Body struct {
		Name  string `json:"name"`
		Token string `json:"token" doc:"The enrollment token, shown once. Start the outpost with it. It holds the outpost's secret and the fingerprint of the certificate authority the outpost is to trust."`
	}
}

type claimOutpostInput struct {
	Body struct {
		Name      string `json:"name" minLength:"1" doc:"The outpost name the enrollment was minted for"`
		TokenHash string `json:"token_hash" minLength:"64" maxLength:"64" doc:"The SHA-256, in hex, of the enrollment token's secret (the part before the dot). The secret itself is never sent here, since this call may not be encrypted"`
	}
}

type claimOutput struct {
	Body struct {
		NatsURL       string `json:"nats_url" doc:"The NATS URL the outpost dials"`
		Username      string `json:"username" doc:"The outpost's NATS username (its outpost name). It signs in with the certificate it trades its enrollment token for on the bus"`
		CACertificate string `json:"ca_certificate" doc:"The certificate, in PEM, of the certificate authority the outpost checks the bus by. The outpost trusts it only if it matches the fingerprint in its enrollment token"`
	}
}

// registerOutpostRoutes wires the outpost surface: AIP CRUD-ish create/list/get plus
// the :enroll custom method (mint a token) and the public :claim exchange (an outpost
// presents its token, learns where the bus is and which CA to check it by). natsURL is the address the claim
// reply hands back so the outpost needs only the server URL.
func registerOutpostRoutes(api huma.API, a *authenticator, gw storage.Gateway, natsURL string, busCA []byte, version string, hub SimHub) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-outposts",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/outposts",
		Summary:     "List outposts",
		Description: "Lists the edge outposts the operator manages; the server's own collection is not an outpost and is never listed. An outpost is fleet-wide, so listing requires an all-scope read. Gated by outpost:read.",
	}, "outpost", "read"), func(ctx context.Context, _ *struct{}) (*listOutpostsOutput, error) {
		outposts, err := gw.ListOutposts(ctx, a.scopeFor(ctx, "outpost", "read"))
		if err != nil {
			return nil, mapOutpostErr(err)
		}
		ids := make([]string, len(outposts))
		for i := range outposts {
			ids[i] = outposts[i].UserID
		}
		effTags, err := gw.EffectiveTags(ctx, "outpost", ids)
		if err != nil {
			return nil, huma.Error500InternalServerError("list outposts")
		}
		out := &listOutpostsOutput{}
		out.Body.Outposts = make([]outpostBody, 0, len(outposts))
		for i := range outposts {
			b := toOutpostBody(&outposts[i], version)
			b.EffectiveTags = effTags[outposts[i].UserID]
			out.Body.Outposts = append(out.Body.Outposts, b)
		}
		rows := make([]*outpostBody, len(out.Body.Outposts))
		for i := range out.Body.Outposts {
			rows[i] = &out.Body.Outposts[i]
		}
		return out, a.locateOutposts(ctx, gw, rows...)
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "get-outpost",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/outposts/{name}",
		Summary:     "Get an outpost",
		Description: "Fetches an outpost by name. Requires an all-scope read. Gated by outpost:read.",
	}, "outpost", "read"), func(ctx context.Context, in *outpostPathInput) (*outpostOutput, error) {
		n, err := gw.GetOutpost(ctx, in.Name, a.scopeFor(ctx, "outpost", "read"))
		if err != nil {
			return nil, mapOutpostErr(err)
		}
		out, err := a.outpostOut(ctx, gw, n, version)
		if err != nil {
			return nil, err
		}
		effTags, err := gw.EffectiveTags(ctx, "outpost", []string{n.UserID})
		if err != nil {
			return nil, huma.Error500InternalServerError("get outpost")
		}
		out.Body.EffectiveTags = effTags[n.UserID]
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-outpost-endpoints",
		Method:      http.MethodGet,
		Path:        "/outposts/{name}/endpoints",
		Summary:     "List an outpost's endpoints",
		Description: "Lists the endpoints the outpost collects, each with its component, system, location, whether a task collects it, its reachability and when it last delivered anything, and how long an endpoint stays fresh. Rows are filtered by the caller's component read scope, as the endpoint list is. An outpost is fleet-wide, so this needs an all-scope outpost read; an outpost out of scope reads as one that does not exist (404). A page follows it live on the outpost:<name> topic of /views:watch. Gated by outpost:read.",
	}, "outpost", "read"), func(ctx context.Context, in *outpostPathInput) (*listOutpostEndpointsOutput, error) {
		list, err := gw.ListOutpostEndpoints(ctx, in.Name, a.scopeFor(ctx, "outpost", "read"), a.scopeFor(ctx, "component", "read"))
		if err != nil {
			return nil, mapOutpostErr(err)
		}
		out := &listOutpostEndpointsOutput{}
		out.Body.Outpost = in.Name
		out.Body.FreshForSeconds = int(storage.EndpointFreshFor.Seconds())
		// A row names its component's system and location only when the
		// caller could open them (#3040): the rows are filtered by component
		// scope, which can be narrower than the system or location tier.
		refs := make([]relatedRef, 0, 2*len(list.Endpoints))
		for _, e := range list.Endpoints {
			refs = append(refs, relatedRef{"system", e.SystemID}, relatedRef{"location", e.LocationID})
		}
		rel, err := a.relatedReadsFor(ctx, gw, refs)
		if err != nil {
			return nil, err
		}
		out.Body.Endpoints = make([]outpostEndpointBody, 0, len(list.Endpoints))
		for _, e := range list.Endpoints {
			if !rel.admits("system", e.SystemID) {
				e.SystemID, e.System, e.SystemLabel = nil, nil, nil
			}
			if !rel.admits("location", e.LocationID) {
				e.LocationID, e.Location, e.LocationLabel = nil, nil, nil
			}
			out.Body.Endpoints = append(out.Body.Endpoints, toOutpostEndpointBody(e))
		}
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID:   "create-outpost",
		Method:        http.MethodPost,
		Path:          "/outposts",
		DefaultStatus: http.StatusCreated,
		Summary:       "Create an outpost",
		Description:   "Registers an edge outpost server-side (day-one enrollment: create, then :enroll to mint its token). Gated by outpost:create.",
	}, "outpost", "create"), func(ctx context.Context, in *createOutpostInput) (*outpostOutput, error) {
		n, err := gw.CreateOutpost(ctx, actorID(ctx), storage.OutpostSpec{
			Name: in.Body.Name, Label: in.Body.Label, Description: in.Body.Description, LocationName: in.Body.Location,
		}, a.scopeFor(ctx, "outpost", "create"), a.scopeFor(ctx, "location", "read"))
		if err != nil {
			return nil, mapOutpostErr(err)
		}
		return a.outpostOut(ctx, gw, n, version)
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "update-outpost",
		Method:      http.MethodPatch,
		Path:        "/outposts/{name}",
		Summary:     "Update an outpost",
		Description: "Patches an outpost's label, description, and location (a nil field is unchanged; a location of \"\" clears it). The name is immutable. Requires an all-scope action. Gated by outpost:update.",
	}, "outpost", "update"), func(ctx context.Context, in *updateOutpostInput) (*outpostOutput, error) {
		n, err := gw.UpdateOutpost(ctx, actorID(ctx), in.Name, storage.OutpostPatch{
			Label: in.Body.Label, Description: in.Body.Description, LocationName: in.Body.Location,
		}, a.scopeFor(ctx, "outpost", "read"), a.scopeFor(ctx, "outpost", "update"), a.scopeFor(ctx, "location", "read"))
		if err != nil {
			return nil, mapOutpostErr(err)
		}
		return a.outpostOut(ctx, gw, n, version)
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "preview-delete-outpost",
		Method:      http.MethodGet,
		Path:        "/outposts/{name}:previewDelete",
		Summary:     "Preview an outpost delete",
		Description: "Says what deleting the outpost would take from others, and deletes nothing. Its platform component goes with it, and with that everything the platform component reported about other components and systems. Counts those that hold some of it, and gives the delete's refusal when any are outside the caller's component:update or system:update scope. Requires an all-scope action, as the delete does. Gated by outpost:delete.",
	}, "outpost", "delete"), func(ctx context.Context, in *outpostPathInput) (*deletePreviewOutput, error) {
		n, err := gw.PreviewDeleteOutpost(ctx, in.Name, a.scopeFor(ctx, "outpost", "read"), a.scopeFor(ctx, "outpost", "delete"), a.edits(ctx))
		if err != nil {
			return nil, mapOutpostErr(err)
		}
		return deletePreviewOf(n), nil
	})

	huma.Register(api, a.gated(removes(removalHard, huma.Operation{
		OperationID:   "delete-outpost",
		Method:        http.MethodDelete,
		Path:          "/outposts/{name}",
		DefaultStatus: http.StatusNoContent,
		Summary:       "Delete an outpost",
		Description:   "Decommissions an outpost: a hard delete that cascades its endpoints, their derived tasks, its outpost-owned tags and self-telemetry, its platform component, and its enrollment credential. Telemetry it collected from a component's own endpoint stays. What its platform component reported about other components and systems goes, from their pages as well: ask GET /outposts/{name}:previewDelete how many that is. It takes component:update on each such component and system:update on each such system: with any outside the caller's scope the delete is refused (403), with a count and no names. Requires an all-scope action. Gated by outpost:delete.",
	}), "outpost", "delete"), func(ctx context.Context, in *outpostPathInput) (*struct{}, error) {
		if err := gw.DeleteOutpost(ctx, actorID(ctx), in.Name, a.scopeFor(ctx, "outpost", "read"), a.scopeFor(ctx, "outpost", "delete"), a.edits(ctx), a.secretBind(ctx)); err != nil {
			return nil, mapOutpostErr(err)
		}
		// The deleted outpost's simulator status goes with it; a nil hub (no bus) has none.
		if hub != nil {
			hub.Forget(in.Name)
		}
		return nil, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "enroll-outpost",
		Extensions:  plaintext(),
		Method:      http.MethodPost,
		Path:        "/outposts/{name}:enroll",
		Summary:     "Mint an outpost's enrollment token",
		Description: "Mints (or re-mints) the outpost's enrollment token and returns it once. The token is stored only as a hash; it is never logged. Gated by outpost:enroll.",
	}, "outpost", "enroll"), func(ctx context.Context, in *outpostPathInput) (*enrollOutput, error) {
		token, hash, _, err := auth.NewBearerToken()
		if err != nil {
			return nil, huma.Error500InternalServerError("mint enrollment token")
		}
		joined, err := busca.EnrollmentToken(token, busCA)
		if err != nil {
			return nil, huma.Error500InternalServerError("mint enrollment token: this server has no bus CA")
		}
		if _, err := gw.SetEnrollmentToken(ctx, actorID(ctx), in.Name, hex.EncodeToString(hash), a.scopeFor(ctx, "outpost", "enroll")); err != nil {
			return nil, mapOutpostErr(err)
		}
		out := &enrollOutput{}
		out.Body.Name = in.Name
		out.Body.Token = joined
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "claim-outpost",
		Method:      http.MethodPost,
		Path:        "/outposts:claim",
		Summary:     "Tell an outpost where the bus is and which certificate authority to check it by",
		Description: "The outpost-facing exchange: an outpost presents the hash of its enrollment token's secret and receives the bus's address and the certificate authority to check it by. Neither side sends a secret, and the reply holds no credential: the outpost gets its certificate over the encrypted bus. A token whose certificate was already issued is still answered here, since the outpost it belongs to asks again when it restarts. Public (the hash is the authentication); one that matches no outpost is a 401.",
		Errors:      []int{http.StatusUnauthorized},
	}, func(ctx context.Context, in *claimOutpostInput) (*claimOutput, error) {
		n, err := gw.ClaimOutpost(ctx, in.Body.Name, strings.ToLower(in.Body.TokenHash))
		if err != nil {
			return nil, mapOutpostErr(err)
		}
		out := &claimOutput{}
		out.Body.NatsURL = natsURL
		out.Body.Username = n.Name
		out.Body.CACertificate = string(busCA)
		return out, nil
	})
}

func mapOutpostErr(err error) error {
	var outside storage.HistoryOutsideError
	if errors.As(err, &outside) {
		return huma.Error403Forbidden(outside.Reason())
	}
	if errors.Is(err, storage.ErrSimAddressTaken) {
		return simAddressTakenByMove(err)
	}
	if errors.Is(err, storage.ErrSecretForbidden) {
		return huma.Error403Forbidden(strings.TrimPrefix(err.Error(), "storage: "))
	}
	if platErr, ok := mapPlatformErr(err); ok {
		return platErr
	}
	if refErr, ok := mapRefErr(err); ok {
		return refErr
	}
	switch {
	case errors.Is(err, storage.ErrOutpostNotFound):
		return huma.Error404NotFound("outpost not found")
	case errors.Is(err, storage.ErrOutpostExists):
		return huma.Error409Conflict("outpost name already exists")
	case errors.Is(err, storage.ErrOutpostForbidden):
		return huma.Error403Forbidden("forbidden")
	case errors.Is(err, storage.ErrEnrollmentInvalid):
		return huma.Error401Unauthorized("invalid enrollment token")
	case errors.Is(err, storage.ErrEntityNameIsUUID):
		return huma.Error422UnprocessableEntity("outpost name may not be a uuid")
	case errors.Is(err, storage.ErrInvalidEntityName):
		return huma.Error422UnprocessableEntity("outpost name must be lowercase letters, digits, and hyphens, starting with a letter or digit")
	case errors.Is(err, storage.ErrLocationNotFound):
		return huma.Error422UnprocessableEntity("location not found")
	default:
		return huma.Error500InternalServerError("outpost operation failed")
	}
}
