package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/servicehours"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The service schedule surface (#4172): the catalog of named hours a location is
// in service, and where each is assigned. An assignment is one per owner (the
// platform, a location or a system), so each owner has one route that sets it
// (PUT) and, except the platform, one that removes it (DELETE). Writing the
// catalog takes the service_schedule permissions under an all-scope grant, since
// one entry reaches many locations; assigning one takes the owner's own update
// permission, scoped to that owner (location:update, system:update), and
// platform:update for the platform. Nothing reads the hours yet.

type serviceScheduleBody struct {
	ID        string                   `json:"id" doc:"The schedule's uuid, the stable form of name"`
	Name      string                   `json:"name" doc:"The schedule's name"`
	Label     string                   `json:"label,omitempty" doc:"A human label"`
	Namespace string                   `json:"namespace" doc:"The namespace the row lives in: builtin for the platform's shipped rows, local for the operator's (ADR-0318). Its address is /<collection>/{namespace}/{name}"`
	Official  bool                     `json:"official" doc:"Shipped with the platform and read-only"`
	TimeZone  string                   `json:"time_zone" doc:"The IANA time zone the hours are read in"`
	Weekly    servicehours.Week        `json:"weekly" doc:"The open hours for each weekday"`
	Dates     []servicehours.DateHours `json:"dates" doc:"Dates that differ from the week"`
}

func toServiceScheduleBody(s *storage.ServiceSchedule) serviceScheduleBody {
	dates := s.Definition.Dates
	if dates == nil {
		dates = []servicehours.DateHours{}
	}
	return serviceScheduleBody{ID: s.ID, Name: s.Name, Label: s.Label, Namespace: catalogNamespaceOf(s.Official), Official: s.Official,
		TimeZone: s.Definition.TimeZone, Weekly: s.Definition.Weekly, Dates: dates}
}

type serviceScheduleOutput struct{ Body serviceScheduleBody }

type listServiceSchedulesOutput struct {
	Body struct {
		ServiceSchedules []serviceScheduleBody `json:"service_schedules"`
	}
}

type serviceScheduleNameInput struct {
	Name string `path:"name" doc:"The schedule's name" example:"campus-hours"`
}

type createServiceScheduleInput struct {
	Body struct {
		CatalogCreateNamespace
		Name     string                   `json:"name" minLength:"1" doc:"The schedule's name (lowercase kebab)" example:"campus-hours"`
		Label    string                   `json:"label,omitempty" required:"false" doc:"A human label" example:"Campus hours"`
		TimeZone string                   `json:"time_zone" minLength:"1" doc:"An IANA time zone name the hours are read in" example:"America/Denver"`
		Weekly   servicehours.Week        `json:"weekly" doc:"The open hours for each weekday; a weekday with none is closed"`
		Dates    []servicehours.DateHours `json:"dates,omitempty" required:"false" doc:"Dates that differ from the week: closed on a holiday (no hours), or open late for an event"`
	}
}

type updateServiceScheduleInput struct {
	Name string `path:"name" doc:"The schedule's name" example:"campus-hours"`
	Body struct {
		Name     *string                   `json:"name,omitempty" required:"false" doc:"A new name; every location assigned it follows"`
		Label    *string                   `json:"label,omitempty" required:"false" doc:"A human label"`
		TimeZone *string                   `json:"time_zone,omitempty" required:"false" doc:"A new IANA time zone name"`
		Weekly   *servicehours.Week        `json:"weekly,omitempty" required:"false" doc:"The open hours for each weekday, replacing the whole week"`
		Dates    *[]servicehours.DateHours `json:"dates,omitempty" required:"false" doc:"Dates that differ from the week, replacing the whole list"`
	}
}

// serviceScheduleRefBody names a schedule beside the row that uses it.
type serviceScheduleRefBody struct {
	ID    string `json:"id" doc:"The schedule's uuid"`
	Name  string `json:"name" doc:"The schedule's name"`
	Label string `json:"label,omitempty" doc:"The schedule's label"`
}

func toServiceScheduleRefBody(r storage.ServiceScheduleRef) serviceScheduleRefBody {
	return serviceScheduleRefBody{ID: r.ID, Name: r.Name, Label: r.Label}
}

// serviceScheduleAssignmentBody is a stored assignment.
type serviceScheduleAssignmentBody struct {
	ID              string                 `json:"id"`
	OwnerKind       string                 `json:"owner_kind" enum:"platform,location,system" doc:"Which tier owns the assignment"`
	OwnerID         *string                `json:"owner_id,omitempty" doc:"The owning location's or system's id; absent for the platform"`
	OwnerName       string                 `json:"owner_name,omitempty" doc:"The owning location's or system's name; absent for the platform"`
	ServiceSchedule serviceScheduleRefBody `json:"service_schedule" doc:"The schedule assigned"`
}

type serviceScheduleAssignmentOutput struct{ Body serviceScheduleAssignmentBody }

func toServiceScheduleAssignmentBody(a *storage.ServiceScheduleAssignment) serviceScheduleAssignmentBody {
	return serviceScheduleAssignmentBody{ID: a.ID, OwnerKind: a.OwnerKind, OwnerID: a.OwnerID, OwnerName: a.OwnerName,
		ServiceSchedule: toServiceScheduleRefBody(a.ServiceSchedule)}
}

type setServiceScheduleInput struct {
	Name string `path:"name" doc:"The name, uuid or dotted address"`
	Body setServiceScheduleBody
}

type setPlatformServiceScheduleInput struct {
	Body setServiceScheduleBody
}

type setServiceScheduleBody struct {
	ServiceSchedule string `json:"service_schedule" minLength:"1" doc:"The schedule to assign, by name or uuid" example:"campus-hours"`
}

// serviceScheduleSourceBody says where an applied schedule was assigned.
type serviceScheduleSourceBody struct {
	Kind  string  `json:"kind" enum:"platform,location,system" doc:"The tier the assignment sits on"`
	ID    *string `json:"id,omitempty" doc:"The id of the location or system the assignment sits on; absent for the platform, and where the caller may not read that location (the schedule still applies)"`
	Name  string  `json:"name,omitempty" doc:"The name of that location; absent where id is"`
	Label string  `json:"label,omitempty" doc:"The label of that location, falling back to its name; absent where id is"`
}

// serviceScheduleCandidateBody is one assignment that reaches a location.
type serviceScheduleCandidateBody struct {
	ID              string                 `json:"id"`
	OwnerKind       string                 `json:"owner_kind" enum:"platform,location,system"`
	OwnerID         *string                `json:"owner_id,omitempty" doc:"The owner's id; absent for the platform, and for a location the caller may not read (the assignment still cascades)"`
	OwnerName       string                 `json:"owner_name,omitempty" doc:"The owner's name; absent where owner_id is"`
	OwnerLabel      string                 `json:"owner_label,omitempty" doc:"The owner's label, falling back to its name; absent where owner_id is"`
	Band            int                    `json:"band" doc:"Cascade tier: 0 platform, 1 location, 2 system"`
	Depth           int                    `json:"depth" doc:"Distance up the tier's tree from the location (0 nearest)"`
	ServiceSchedule serviceScheduleRefBody `json:"service_schedule"`
	Winner          bool                   `json:"winner" doc:"True for the assignment that applies; false for one it shadows"`
}

type effectiveServiceScheduleOutput struct {
	Body struct {
		ServiceSchedule serviceScheduleBody            `json:"service_schedule" doc:"The schedule that applies, with its hours"`
		Source          serviceScheduleSourceBody      `json:"source" doc:"Where it was assigned"`
		AssignedHere    bool                           `json:"assigned_here" doc:"True when this location has an assignment of its own; false when it inherits"`
		Candidates      []serviceScheduleCandidateBody `json:"candidates" doc:"Every assignment that reaches the location, the one that applies first and the ones it shadows after"`
	}
}

// effectiveServiceScheduleReply builds the reply of an effective read for a
// location, system or component, hiding the name of any location the caller may
// not read (its schedule still applies).
func (a *authenticator) effectiveServiceScheduleReply(ctx context.Context, gw storage.Gateway, kind, id string, rs *storage.ResolvedServiceSchedule) (*effectiveServiceScheduleOutput, error) {
	out := &effectiveServiceScheduleOutput{}
	out.Body.ServiceSchedule = toServiceScheduleBody(&rs.Schedule)
	out.Body.Candidates = make([]serviceScheduleCandidateBody, 0, len(rs.Candidates))
	kinds, ids := make([]string, len(rs.Candidates)), make([]*string, len(rs.Candidates))
	for i := range rs.Candidates {
		kinds[i], ids[i] = rs.Candidates[i].OwnerKind, rs.Candidates[i].OwnerID
	}
	rel, err := a.relatedReadsFor(ctx, gw, ownerRefs(kinds, ids))
	if err != nil {
		return nil, err
	}
	for i := range rs.Candidates {
		c := &rs.Candidates[i]
		b := serviceScheduleCandidateBody{ID: c.AssignmentID, OwnerKind: c.OwnerKind, OwnerID: c.OwnerID, OwnerName: c.OwnerName, OwnerLabel: c.OwnerLabel,
			Band: c.Band, Depth: c.Depth, ServiceSchedule: toServiceScheduleRefBody(c.ServiceSchedule), Winner: c.Winner}
		rel.keepOwner(b.OwnerKind, &b.OwnerID, &b.OwnerName, &b.OwnerLabel)
		out.Body.Candidates = append(out.Body.Candidates, b)
	}
	src := rs.Source()
	out.Body.Source = serviceScheduleSourceBody{Kind: src.OwnerKind, ID: src.OwnerID, Name: src.OwnerName, Label: src.OwnerLabel}
	rel.keepOwner(out.Body.Source.Kind, &out.Body.Source.ID, &out.Body.Source.Name, &out.Body.Source.Label)
	out.Body.AssignedHere = src.OwnerKind == kind && src.OwnerID != nil && *src.OwnerID == id && src.Depth == 0
	return out, nil
}

func registerServiceScheduleRoutes(api huma.API, a *authenticator, gw storage.Gateway) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-service-schedule",
		Method:      http.MethodGet,
		Path:        "/service-schedules",
		Summary:     "List service schedules",
		Description: "Lists the service schedules: named hours a location or a system is in service, each with its time zone, weekly hours and the dates that differ. The built-in always is open around the clock in UTC. Gated by service_schedule:read.",
	}, "service_schedule", "read"), func(ctx context.Context, _ *struct{}) (*listServiceSchedulesOutput, error) {
		list, err := gw.ListServiceSchedules(ctx)
		if err != nil {
			return nil, mapServiceScheduleErr(err)
		}
		out := &listServiceSchedulesOutput{}
		out.Body.ServiceSchedules = make([]serviceScheduleBody, 0, len(list))
		for i := range list {
			out.Body.ServiceSchedules = append(out.Body.ServiceSchedules, toServiceScheduleBody(&list[i]))
		}
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "get-service-schedule",
		Method:      http.MethodGet,
		Path:        "/service-schedules/{namespace}/{name}",
		Summary:     "Get a service schedule",
		Description: "Returns one service schedule by name. Gated by service_schedule:read.",
	}, "service_schedule", "read"), func(ctx context.Context, in *serviceScheduleNameInput) (*serviceScheduleOutput, error) {
		s, err := gw.GetServiceSchedule(ctx, in.Name)
		if err != nil {
			return nil, mapServiceScheduleErr(err)
		}
		return &serviceScheduleOutput{Body: toServiceScheduleBody(s)}, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID:   "create-service-schedule",
		Method:        http.MethodPost,
		Path:          "/service-schedules",
		DefaultStatus: http.StatusCreated,
		Summary:       "Create a service schedule",
		Description:   "Adds an operator service schedule: a time zone, the open hours for each weekday (a stretch is a from and a to, 24-hour HH:MM, with 24:00 the end of the day, and none on a day means closed), and dates that differ from the week (a date with no hours is closed). A name already taken is a 409; an unknown time zone or a stretch that does not make sense is a 422. Audited. Gated by service_schedule:create, with an all-scope grant: one entry reaches many locations.",
	}, "service_schedule", "create"), func(ctx context.Context, in *createServiceScheduleInput) (*serviceScheduleOutput, error) {
		s, err := gw.CreateServiceSchedule(ctx, actorID(ctx), storage.ServiceSchedule{
			Name: in.Body.Name, Label: in.Body.Label,
			Definition: servicehours.Definition{TimeZone: in.Body.TimeZone, Weekly: in.Body.Weekly, Dates: in.Body.Dates},
		}, a.scopeFor(ctx, "service_schedule", "create"))
		if err != nil {
			return nil, mapServiceScheduleErr(err)
		}
		return &serviceScheduleOutput{Body: toServiceScheduleBody(s)}, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "update-service-schedule",
		Method:      http.MethodPatch,
		Path:        "/service-schedules/{namespace}/{name}",
		Summary:     "Update a service schedule",
		Description: "Patches an operator schedule's name, label, time zone, weekly hours or dates (an absent field is unchanged; weekly and dates replace the whole value). Every location assigned it follows at once. The built-in is read-only (409). Audited. Gated by service_schedule:update, with an all-scope grant.",
	}, "service_schedule", "update"), func(ctx context.Context, in *updateServiceScheduleInput) (*serviceScheduleOutput, error) {
		s, err := gw.UpdateServiceSchedule(ctx, actorID(ctx), in.Name, storage.ServiceSchedulePatch{
			Name: in.Body.Name, Label: in.Body.Label, TimeZone: in.Body.TimeZone, Weekly: in.Body.Weekly, Dates: in.Body.Dates,
		}, a.scopeFor(ctx, "service_schedule", "update"))
		if err != nil {
			return nil, mapServiceScheduleErr(err)
		}
		return &serviceScheduleOutput{Body: toServiceScheduleBody(s)}, nil
	})

	huma.Register(api, a.gated(removes(removalHard, huma.Operation{
		OperationID:   "delete-service-schedule",
		Method:        http.MethodDelete,
		Path:          "/service-schedules/{namespace}/{name}",
		DefaultStatus: http.StatusNoContent,
		Summary:       "Delete a service schedule",
		Description:   "Removes an operator schedule nothing is assigned. The built-in, or one assigned to the platform, a location or a system, is a 409. Audited. Gated by service_schedule:delete, with an all-scope grant.",
	}), "service_schedule", "delete"), func(ctx context.Context, in *serviceScheduleNameInput) (*struct{}, error) {
		if err := gw.DeleteServiceSchedule(ctx, actorID(ctx), in.Name, a.scopeFor(ctx, "service_schedule", "delete")); err != nil {
			return nil, mapServiceScheduleErr(err)
		}
		return nil, nil
	})

	registerServiceScheduleOwnerRoutes(api, a, gw, "location", "/locations/{name}")
	registerServiceScheduleOwnerRoutes(api, a, gw, "system", "/systems/{name}")

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "effective-component-service-schedule",
		Method:      http.MethodGet,
		Path:        "/components/{name}/effective-service-schedule",
		Summary:     "Effective service schedule for a component",
		Description: "Resolves the service schedule that applies to a component. A component has none of its own: it follows its primary system (that system's own, else the systems around it, else the location it is at and the locations above), else the location it is placed at, else the platform's. The one that applies, where it was assigned, and every assignment it shadows. A location the caller may not read is left unnamed; its schedule still applies. Gated by component:read; the component must be in the caller's component read scope.",
	}, "component", "read"), func(ctx context.Context, in *componentPathInput) (*effectiveServiceScheduleOutput, error) {
		comp, err := gw.GetComponent(ctx, in.Name, a.scopeFor(ctx, "component", "read"))
		if err != nil {
			return nil, mapComponentErr(err)
		}
		rs, err := gw.ResolveServiceSchedule(ctx, "component", comp.ID, a.scopeFor(ctx, "component", "read"))
		if err != nil {
			return nil, mapComponentErr(err)
		}
		return a.effectiveServiceScheduleReply(ctx, gw, "component", comp.ID, rs)
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "get-platform-service-schedule",
		Method:      http.MethodGet,
		Path:        "/platform/service-schedule",
		Summary:     "Get the platform's service schedule",
		Description: "Returns the schedule the platform is on, the floor every location without a nearer assignment inherits. A new install starts on the built-in always. Gated by platform:read.",
	}, "platform", "read"), func(ctx context.Context, _ *struct{}) (*serviceScheduleAssignmentOutput, error) {
		as, err := gw.GetPlatformServiceSchedule(ctx)
		if err != nil {
			return nil, mapServiceScheduleErr(err)
		}
		return &serviceScheduleAssignmentOutput{Body: toServiceScheduleAssignmentBody(as)}, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "set-platform-service-schedule",
		Method:      http.MethodPut,
		Path:        "/platform/service-schedule",
		Summary:     "Set the platform's service schedule",
		Description: "Sets the schedule every location inherits when no location or system above it names one. The platform always has one, so it is replaced and never removed. Audited. Gated by platform:update, the install-wide authority, held over the whole install: a grant at one location does not reach it, and a fleet-wide scope does not stand in for the permission.",
	}, "platform", "update"), func(ctx context.Context, in *setPlatformServiceScheduleInput) (*serviceScheduleAssignmentOutput, error) {
		as, err := gw.SetServiceScheduleAssignment(ctx, actorID(ctx), "platform", "", in.Body.ServiceSchedule, scope.Set{}, scope.Set{}, a.canPlatform(ctx, "update") && a.scopeFor(ctx, "platform", "update").All)
		if err != nil {
			return nil, mapServiceScheduleAssignmentErr(err)
		}
		return &serviceScheduleAssignmentOutput{Body: toServiceScheduleAssignmentBody(as)}, nil
	})
}

// registerServiceScheduleOwnerRoutes wires the assignment and the effective read
// for one tree tier: a location or a system.
func registerServiceScheduleOwnerRoutes(api huma.API, a *authenticator, gw storage.Gateway, kind, base string) {
	resource := kind
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "set-" + kind + "-service-schedule",
		Method:      http.MethodPut,
		Path:        base + "/service-schedule",
		Summary:     "Set a " + kind + "'s service schedule",
		Description: "Assigns a service schedule to this " + kind + ", and everything beneath it inherits it unless a nearer assignment names another. One assignment per " + kind + ": this creates it or changes it. The schedule is named by name or uuid; one that is not in the catalog is a 422. Audited. Gated by " + resource + ":update; the read and update scopes drive the 404 versus 403 split.",
	}, resource, "update"), func(ctx context.Context, in *setServiceScheduleInput) (*serviceScheduleAssignmentOutput, error) {
		as, err := gw.SetServiceScheduleAssignment(ctx, actorID(ctx), kind, in.Name, in.Body.ServiceSchedule,
			a.scopeFor(ctx, resource, "read"), a.scopeFor(ctx, resource, "update"), false)
		if err != nil {
			return nil, mapServiceScheduleAssignmentErr(err)
		}
		return &serviceScheduleAssignmentOutput{Body: toServiceScheduleAssignmentBody(as)}, nil
	})

	huma.Register(api, a.gated(removes(removalHard, huma.Operation{
		OperationID:   "delete-" + kind + "-service-schedule",
		Method:        http.MethodDelete,
		Path:          base + "/service-schedule",
		DefaultStatus: http.StatusNoContent,
		Summary:       "Remove a " + kind + "'s service schedule",
		Description:   "Removes this " + kind + "'s own assignment, so it uses what resolves above. A " + kind + " with no assignment of its own is a 404. Audited. Gated by " + resource + ":update; the read and update scopes drive the 404 versus 403 split.",
	}), resource, "update"), func(ctx context.Context, in *struct {
		Name string `path:"name" doc:"The name, uuid or dotted address"`
	}) (*struct{}, error) {
		if err := gw.DeleteServiceScheduleAssignment(ctx, actorID(ctx), kind, in.Name,
			a.scopeFor(ctx, resource, "read"), a.scopeFor(ctx, resource, "update")); err != nil {
			return nil, mapServiceScheduleAssignmentErr(err)
		}
		return nil, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "effective-" + kind + "-service-schedule",
		Method:      http.MethodGet,
		Path:        base + "/effective-service-schedule",
		Summary:     "Effective service schedule for a " + kind,
		Description: "Resolves the service schedule that applies to this " + kind + " and where it was assigned: its own assignment, else the nearest one above it (a system: the systems it sits inside, then the location it is at and the locations above), else the platform's. Also every assignment it shadows, and whether this " + kind + " has one of its own. A location the caller may not read is left unnamed; its schedule still applies. Gated by " + resource + ":read; the " + kind + " must be in the caller's read scope.",
	}, resource, "read"), func(ctx context.Context, in *struct {
		Name string `path:"name" doc:"The name, uuid or dotted address"`
	}) (*effectiveServiceScheduleOutput, error) {
		read := a.scopeFor(ctx, resource, "read")
		var id string
		switch kind {
		case "location":
			l, err := gw.GetLocation(ctx, in.Name, read)
			if err != nil {
				return nil, mapLocationErr(err)
			}
			id = l.ID
		default:
			s, err := gw.GetSystem(ctx, in.Name, read)
			if err != nil {
				return nil, mapSystemErr(err)
			}
			id = s.ID
		}
		rs, err := gw.ResolveServiceSchedule(ctx, kind, id, read)
		if err != nil {
			return nil, mapServiceScheduleAssignmentErr(err)
		}
		return a.effectiveServiceScheduleReply(ctx, gw, kind, id, rs)
	})
}

// mapServiceScheduleErr translates the catalog's sentinels into HTTP status.
func mapServiceScheduleErr(err error) error {
	if refErr, ok := mapRefErr(err); ok {
		return refErr
	}
	switch {
	case errors.Is(err, storage.ErrServiceScheduleForbidden):
		return huma.Error403Forbidden("writing a service schedule needs an all-scope grant: one entry reaches many locations")
	case errors.Is(err, storage.ErrServiceScheduleNotFound):
		return huma.Error404NotFound("service schedule not found")
	case errors.Is(err, storage.ErrServiceScheduleAssignmentNotFound):
		return huma.Error404NotFound("no service schedule assigned")
	case errors.Is(err, storage.ErrServiceScheduleOfficial):
		return huma.Error409Conflict("an official service schedule is read-only")
	case errors.Is(err, storage.ErrServiceScheduleExists):
		return huma.Error409Conflict("a service schedule already has that name")
	case errors.Is(err, storage.ErrServiceScheduleInUse):
		return huma.Error409Conflict("a service schedule that is assigned to the platform, a location or a system cannot be deleted")
	case errors.Is(err, storage.ErrServiceScheduleInvalid):
		return huma.Error422UnprocessableEntity(err.Error())
	}
	return huma.Error500InternalServerError("service schedule operation failed")
}

// mapServiceScheduleAssignmentErr translates the assignment sentinels. The
// owner's own tier answers its not-found and forbidden; a schedule the body
// names that is not in the catalog is a 422, as a body's unknown reference is.
func mapServiceScheduleAssignmentErr(err error) error {
	switch {
	case errors.Is(err, storage.ErrServiceScheduleNotFound):
		return huma.Error422UnprocessableEntity("service schedule not found")
	case errors.Is(err, storage.ErrServiceScheduleAssignmentNotFound):
		return huma.Error404NotFound("no service schedule assigned here")
	case errors.Is(err, storage.ErrServiceScheduleAssignmentForbidden):
		return huma.Error403Forbidden("writing at the platform tier requires platform:update")
	case errors.Is(err, storage.ErrLocationNotFound), errors.Is(err, storage.ErrLocationForbidden):
		return mapLocationErr(err)
	case errors.Is(err, storage.ErrSystemNotFound), errors.Is(err, storage.ErrSystemForbidden):
		return mapSystemErr(err)
	}
	if refErr, ok := mapRefErr(err); ok {
		return refErr
	}
	return huma.Error500InternalServerError("service schedule operation failed")
}
