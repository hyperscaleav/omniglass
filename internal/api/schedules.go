package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/hyperscaleav/omniglass/internal/schedule"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The schedule surface (#4172): the catalog of named schedules (a time zone,
// weekday hours and exceptions), and the service hours that pick one. Service
// hours are one per owner (the platform, a location or a system), so each owner
// has one route that sets them (PUT) and, except the platform, one that removes
// them (DELETE). Writing the catalog takes the schedule permissions under an
// all-scope grant, since one schedule can serve many uses; setting service hours
// takes the owner's own update permission, scoped to that owner (location:update,
// system:update), and platform:update for the platform. Nothing reads the hours yet.

type scheduleBody struct {
	ID        string               `json:"id" doc:"The schedule's uuid, the stable form of name"`
	Name      string               `json:"name" doc:"The schedule's name"`
	Label     string               `json:"label,omitempty" doc:"A human label"`
	Namespace string               `json:"namespace" doc:"The namespace the row lives in: builtin for the platform's shipped rows, local for the operator's (ADR-0318). Its address is /<collection>/{namespace}/{name}"`
	Official  bool                 `json:"official" doc:"Shipped with the platform and read-only"`
	TimeZone  string               `json:"time_zone" doc:"The IANA time zone the hours are read in"`
	Weekly    schedule.Week        `json:"weekly" doc:"The hours for each weekday"`
	Dates     []schedule.DateHours `json:"dates" doc:"Exceptions to the week, by date"`
}

func toScheduleBody(s *storage.Schedule) scheduleBody {
	dates := s.Definition.Dates
	if dates == nil {
		dates = []schedule.DateHours{}
	}
	return scheduleBody{ID: s.ID, Name: s.Name, Label: s.Label, Namespace: catalogNamespaceOf(s.Official), Official: s.Official,
		TimeZone: s.Definition.TimeZone, Weekly: s.Definition.Weekly, Dates: dates}
}

type scheduleOutput struct{ Body scheduleBody }

type listSchedulesOutput struct {
	Body struct {
		Schedules []scheduleBody `json:"schedules"`
	}
}

type scheduleNameInput struct {
	Name string `path:"name" doc:"The schedule's name" example:"campus-hours"`
}

type createScheduleInput struct {
	Body struct {
		CatalogCreateNamespace
		Name     string               `json:"name" minLength:"1" doc:"The schedule's name (lowercase kebab)" example:"campus-hours"`
		Label    string               `json:"label,omitempty" required:"false" doc:"A human label" example:"Campus hours"`
		TimeZone string               `json:"time_zone" minLength:"1" doc:"An IANA time zone name the hours are read in" example:"America/Denver"`
		Weekly   schedule.Week        `json:"weekly" doc:"The hours for each weekday; a weekday with none has no hours"`
		Dates    []schedule.DateHours `json:"dates,omitempty" required:"false" doc:"Exceptions to the week, by date: no hours on a holiday, or other hours for an event"`
	}
}

type updateScheduleInput struct {
	Name string `path:"name" doc:"The schedule's name" example:"campus-hours"`
	Body struct {
		Name     *string               `json:"name,omitempty" required:"false" doc:"A new name; everything that uses it follows"`
		Label    *string               `json:"label,omitempty" required:"false" doc:"A human label"`
		TimeZone *string               `json:"time_zone,omitempty" required:"false" doc:"A new IANA time zone name"`
		Weekly   *schedule.Week        `json:"weekly,omitempty" required:"false" doc:"The hours for each weekday, replacing the whole week"`
		Dates    *[]schedule.DateHours `json:"dates,omitempty" required:"false" doc:"Exceptions to the week, by date, replacing the whole list"`
	}
}

// scheduleRefBody names a schedule beside the row that uses it.
type scheduleRefBody struct {
	ID    string `json:"id" doc:"The schedule's uuid"`
	Name  string `json:"name" doc:"The schedule's name"`
	Label string `json:"label,omitempty" doc:"The schedule's label"`
}

func toScheduleRefBody(r storage.ScheduleRef) scheduleRefBody {
	return scheduleRefBody{ID: r.ID, Name: r.Name, Label: r.Label}
}

// serviceHoursBody is a stored assignment.
type serviceHoursBody struct {
	ID        string          `json:"id"`
	OwnerKind string          `json:"owner_kind" enum:"platform,location,system" doc:"Which tier owns these service hours"`
	OwnerID   *string         `json:"owner_id,omitempty" doc:"The owning location's or system's id; absent for the platform"`
	OwnerName string          `json:"owner_name,omitempty" doc:"The owning location's or system's name; absent for the platform"`
	Schedule  scheduleRefBody `json:"schedule" doc:"The schedule the service hours use"`
}

type serviceHoursOutput struct{ Body serviceHoursBody }

func toServiceHoursBody(a *storage.ServiceHours) serviceHoursBody {
	return serviceHoursBody{ID: a.ID, OwnerKind: a.OwnerKind, OwnerID: a.OwnerID, OwnerName: a.OwnerName,
		Schedule: toScheduleRefBody(a.Schedule)}
}

type setScheduleInput struct {
	Name string `path:"name" doc:"The name, uuid or dotted address"`
	Body setScheduleBody
}

type setPlatformServiceHoursInput struct {
	Body setScheduleBody
}

type setScheduleBody struct {
	Schedule string `json:"schedule" minLength:"1" doc:"The schedule to use, by name or uuid" example:"campus-hours"`
}

// serviceHoursSourceBody says where an applied schedule was assigned.
type serviceHoursSourceBody struct {
	Kind  string  `json:"kind" enum:"platform,location,system" doc:"The tier the service hours sit on"`
	ID    *string `json:"id,omitempty" doc:"The id of the location or system the service hours sit on; absent for the platform, and where the caller may not read that location (the schedule still applies)"`
	Name  string  `json:"name,omitempty" doc:"The name of that location; absent where id is"`
	Label string  `json:"label,omitempty" doc:"The label of that location, falling back to its name; absent where id is"`
}

// serviceHoursCandidateBody is one assignment that reaches a location.
type serviceHoursCandidateBody struct {
	ID         string          `json:"id"`
	OwnerKind  string          `json:"owner_kind" enum:"platform,location,system"`
	OwnerID    *string         `json:"owner_id,omitempty" doc:"The owner's id; absent for the platform, and for a location the caller may not read (the service hours still apply)"`
	OwnerName  string          `json:"owner_name,omitempty" doc:"The owner's name; absent where owner_id is"`
	OwnerLabel string          `json:"owner_label,omitempty" doc:"The owner's label, falling back to its name; absent where owner_id is"`
	Band       int             `json:"band" doc:"Cascade tier: 0 platform, 1 location, 2 system"`
	Depth      int             `json:"depth" doc:"Distance up the tier's tree from the location (0 nearest)"`
	Schedule   scheduleRefBody `json:"schedule"`
	Winner     bool            `json:"winner" doc:"True for the service hours that apply; false for one it shadows"`
}

type effectiveServiceHoursOutput struct {
	Body struct {
		Schedule     scheduleBody                `json:"schedule" doc:"The schedule that applies, with its hours"`
		Source       serviceHoursSourceBody      `json:"source" doc:"Where the service hours were set"`
		AssignedHere bool                        `json:"assigned_here" doc:"True when this location has service hours of its own; false when it inherits"`
		Candidates   []serviceHoursCandidateBody `json:"candidates" doc:"Every service hours setting that reaches the location, the one that applies first and the ones it shadows after"`
	}
}

// effectiveServiceHoursReply builds the reply of an effective read for a
// location, system or component, hiding the name of any location the caller may
// not read (its service hours still apply).
func (a *authenticator) effectiveServiceHoursReply(ctx context.Context, gw storage.Gateway, kind, id string, rs *storage.ResolvedServiceHours) (*effectiveServiceHoursOutput, error) {
	out := &effectiveServiceHoursOutput{}
	out.Body.Schedule = toScheduleBody(&rs.Schedule)
	out.Body.Candidates = make([]serviceHoursCandidateBody, 0, len(rs.Candidates))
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
		b := serviceHoursCandidateBody{ID: c.AssignmentID, OwnerKind: c.OwnerKind, OwnerID: c.OwnerID, OwnerName: c.OwnerName, OwnerLabel: c.OwnerLabel,
			Band: c.Band, Depth: c.Depth, Schedule: toScheduleRefBody(c.Schedule), Winner: c.Winner}
		rel.keepOwner(b.OwnerKind, &b.OwnerID, &b.OwnerName, &b.OwnerLabel)
		out.Body.Candidates = append(out.Body.Candidates, b)
	}
	src := rs.Source()
	out.Body.Source = serviceHoursSourceBody{Kind: src.OwnerKind, ID: src.OwnerID, Name: src.OwnerName, Label: src.OwnerLabel}
	rel.keepOwner(out.Body.Source.Kind, &out.Body.Source.ID, &out.Body.Source.Name, &out.Body.Source.Label)
	out.Body.AssignedHere = src.OwnerKind == kind && src.OwnerID != nil && *src.OwnerID == id && src.Depth == 0
	return out, nil
}

func registerScheduleRoutes(api huma.API, a *authenticator, gw storage.Gateway) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-schedule",
		Method:      http.MethodGet,
		Path:        "/schedules",
		Summary:     "List schedules",
		Description: "Lists the schedules: a time zone, the hours of each weekday and exceptions by date, named so a use can pick one. The built-in always has hours around the clock in UTC. Gated by schedule:read.",
	}, "schedule", "read"), func(ctx context.Context, _ *struct{}) (*listSchedulesOutput, error) {
		list, err := gw.ListSchedules(ctx)
		if err != nil {
			return nil, mapScheduleErr(err)
		}
		out := &listSchedulesOutput{}
		out.Body.Schedules = make([]scheduleBody, 0, len(list))
		for i := range list {
			out.Body.Schedules = append(out.Body.Schedules, toScheduleBody(&list[i]))
		}
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "get-schedule",
		Method:      http.MethodGet,
		Path:        "/schedules/{namespace}/{name}",
		Summary:     "Get a schedule",
		Description: "Returns one schedule by name. Gated by schedule:read.",
	}, "schedule", "read"), func(ctx context.Context, in *scheduleNameInput) (*scheduleOutput, error) {
		s, err := gw.GetSchedule(ctx, in.Name)
		if err != nil {
			return nil, mapScheduleErr(err)
		}
		return &scheduleOutput{Body: toScheduleBody(s)}, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID:   "create-schedule",
		Method:        http.MethodPost,
		Path:          "/schedules",
		DefaultStatus: http.StatusCreated,
		Summary:       "Create a schedule",
		Description:   "Adds an operator schedule: a time zone, the hours for each weekday (a set of hours is a from and a to, 24-hour HH:MM, with 24:00 the end of the day, and none on a day means no hours), and exceptions by date (a date with no hours has none all day). A name already taken is a 409; an unknown time zone or hours that do not make sense is a 422. Audited. Gated by schedule:create, with an all-scope grant: one schedule can serve many uses.",
	}, "schedule", "create"), func(ctx context.Context, in *createScheduleInput) (*scheduleOutput, error) {
		s, err := gw.CreateSchedule(ctx, actorID(ctx), storage.Schedule{
			Name: in.Body.Name, Label: in.Body.Label,
			Definition: schedule.Definition{TimeZone: in.Body.TimeZone, Weekly: in.Body.Weekly, Dates: in.Body.Dates},
		}, a.scopeFor(ctx, "schedule", "create"))
		if err != nil {
			return nil, mapScheduleErr(err)
		}
		return &scheduleOutput{Body: toScheduleBody(s)}, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "update-schedule",
		Method:      http.MethodPatch,
		Path:        "/schedules/{namespace}/{name}",
		Summary:     "Update a schedule",
		Description: "Patches an operator schedule's name, label, time zone, weekly hours or dates (an absent field is unchanged; weekly and dates replace the whole value). Everything that uses it follows at once. The built-in is read-only (409). Audited. Gated by schedule:update, with an all-scope grant.",
	}, "schedule", "update"), func(ctx context.Context, in *updateScheduleInput) (*scheduleOutput, error) {
		s, err := gw.UpdateSchedule(ctx, actorID(ctx), in.Name, storage.SchedulePatch{
			Name: in.Body.Name, Label: in.Body.Label, TimeZone: in.Body.TimeZone, Weekly: in.Body.Weekly, Dates: in.Body.Dates,
		}, a.scopeFor(ctx, "schedule", "update"))
		if err != nil {
			return nil, mapScheduleErr(err)
		}
		return &scheduleOutput{Body: toScheduleBody(s)}, nil
	})

	huma.Register(api, a.gated(removes(removalHard, huma.Operation{
		OperationID:   "delete-schedule",
		Method:        http.MethodDelete,
		Path:          "/schedules/{namespace}/{name}",
		DefaultStatus: http.StatusNoContent,
		Summary:       "Delete a schedule",
		Description:   "Removes an operator schedule nothing uses. The built-in, or one the platform's, a location's or a system's service hours use, is a 409. Audited. Gated by schedule:delete, with an all-scope grant.",
	}), "schedule", "delete"), func(ctx context.Context, in *scheduleNameInput) (*struct{}, error) {
		if err := gw.DeleteSchedule(ctx, actorID(ctx), in.Name, a.scopeFor(ctx, "schedule", "delete")); err != nil {
			return nil, mapScheduleErr(err)
		}
		return nil, nil
	})

	registerServiceHoursOwnerRoutes(api, a, gw, "location", "/locations/{name}")
	registerServiceHoursOwnerRoutes(api, a, gw, "system", "/systems/{name}")

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "effective-component-service-hours",
		Method:      http.MethodGet,
		Path:        "/components/{name}/effective-service-hours",
		Summary:     "Effective service hours for a component",
		Description: "Resolves the service hours that apply to a component. A component has none of its own: it follows its primary system (that system's own, else the systems around it, else the location the system is at and the locations above), and only a component with no primary system uses the location it is placed at. Last comes the platform's. The one that applies, where it was set, and every setting it shadows. A location the caller may not read is left unnamed; its service hours still apply. Gated by component:read; the component must be in the caller's component read scope.",
	}, "component", "read"), func(ctx context.Context, in *componentPathInput) (*effectiveServiceHoursOutput, error) {
		comp, err := gw.GetComponent(ctx, in.Name, a.scopeFor(ctx, "component", "read"))
		if err != nil {
			return nil, mapComponentErr(err)
		}
		rs, err := gw.ResolveServiceHours(ctx, "component", comp.ID, a.scopeFor(ctx, "component", "read"))
		if err != nil {
			return nil, mapComponentErr(err)
		}
		return a.effectiveServiceHoursReply(ctx, gw, "component", comp.ID, rs)
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "get-platform-service-hours",
		Method:      http.MethodGet,
		Path:        "/platform/service-hours",
		Summary:     "Get the platform's service hours",
		Description: "Returns the schedule the platform's service hours use, the floor every location without nearer service hours inherits. A new install starts on the built-in always. Gated by platform:read.",
	}, "platform", "read"), func(ctx context.Context, _ *struct{}) (*serviceHoursOutput, error) {
		as, err := gw.GetPlatformServiceHours(ctx)
		if err != nil {
			return nil, mapScheduleErr(err)
		}
		return &serviceHoursOutput{Body: toServiceHoursBody(as)}, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "set-platform-service-hours",
		Method:      http.MethodPut,
		Path:        "/platform/service-hours",
		Summary:     "Set the platform's service hours",
		Description: "Sets the schedule the service hours of every location use when no location or system above it names one. The platform always has one, so it is replaced and never removed. Audited. Gated by platform:update held with an all-scope grant: a grant at one location does not reach it.",
	}, "platform", "update"), func(ctx context.Context, in *setPlatformServiceHoursInput) (*serviceHoursOutput, error) {
		as, err := gw.SetServiceHours(ctx, actorID(ctx), "platform", "", in.Body.Schedule, scope.Set{}, scope.Set{}, a.canPlatform(ctx, "update") && a.scopeFor(ctx, "platform", "update").All)
		if err != nil {
			return nil, mapServiceHoursErr(err)
		}
		return &serviceHoursOutput{Body: toServiceHoursBody(as)}, nil
	})
}

// registerServiceHoursOwnerRoutes wires the assignment and the effective read
// for one tree tier: a location or a system.
func registerServiceHoursOwnerRoutes(api huma.API, a *authenticator, gw storage.Gateway, kind, base string) {
	resource := kind
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "set-" + kind + "-service-hours",
		Method:      http.MethodPut,
		Path:        base + "/service-hours",
		Summary:     "Set a " + kind + "'s service hours",
		Description: "Sets the service hours of this " + kind + " to a schedule, and everything beneath it follows unless nearer service hours name another. One per " + kind + ": this creates them or changes them. The schedule is named by name or uuid; one that is not in the catalog is a 422. Audited. Gated by " + resource + ":update; the read and update scopes drive the 404 versus 403 split.",
	}, resource, "update"), func(ctx context.Context, in *setScheduleInput) (*serviceHoursOutput, error) {
		as, err := gw.SetServiceHours(ctx, actorID(ctx), kind, in.Name, in.Body.Schedule,
			a.scopeFor(ctx, resource, "read"), a.scopeFor(ctx, resource, "update"), false)
		if err != nil {
			return nil, mapServiceHoursErr(err)
		}
		return &serviceHoursOutput{Body: toServiceHoursBody(as)}, nil
	})

	huma.Register(api, a.gated(removes(removalHard, huma.Operation{
		OperationID:   "delete-" + kind + "-service-hours",
		Method:        http.MethodDelete,
		Path:          base + "/service-hours",
		DefaultStatus: http.StatusNoContent,
		Summary:       "Remove a " + kind + "'s service hours",
		Description:   "Removes this " + kind + "'s own service hours, so it uses what resolves above. A " + kind + " with none of its own is a 404. Audited. Gated by " + resource + ":update; the read and update scopes drive the 404 versus 403 split.",
	}), resource, "update"), func(ctx context.Context, in *struct {
		Name string `path:"name" doc:"The name, uuid or dotted address"`
	}) (*struct{}, error) {
		if err := gw.DeleteServiceHours(ctx, actorID(ctx), kind, in.Name,
			a.scopeFor(ctx, resource, "read"), a.scopeFor(ctx, resource, "update")); err != nil {
			return nil, mapServiceHoursErr(err)
		}
		return nil, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "effective-" + kind + "-service-hours",
		Method:      http.MethodGet,
		Path:        base + "/effective-service-hours",
		Summary:     "Effective service hours for a " + kind,
		Description: "Resolves the service hours that apply to this " + kind + " and where the service hours were set: its own service hours, else the nearest above it (a system: the systems it sits inside, then the location it is at and the locations above), else the platform's. Also every service hours setting it shadows, and whether this " + kind + " has one of its own. A location the caller may not read is left unnamed; its service hours still apply. Gated by " + resource + ":read; the " + kind + " must be in the caller's read scope.",
	}, resource, "read"), func(ctx context.Context, in *struct {
		Name string `path:"name" doc:"The name, uuid or dotted address"`
	}) (*effectiveServiceHoursOutput, error) {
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
		rs, err := gw.ResolveServiceHours(ctx, kind, id, read)
		if err != nil {
			return nil, mapServiceHoursErr(err)
		}
		return a.effectiveServiceHoursReply(ctx, gw, kind, id, rs)
	})
}

// mapScheduleErr translates the catalog's sentinels into HTTP status.
func mapScheduleErr(err error) error {
	if refErr, ok := mapRefErr(err); ok {
		return refErr
	}
	switch {
	case errors.Is(err, storage.ErrScheduleForbidden):
		return huma.Error403Forbidden("writing a schedule needs an all-scope grant: one schedule can serve many uses")
	case errors.Is(err, storage.ErrScheduleNotFound):
		return huma.Error404NotFound("schedule not found")
	case errors.Is(err, storage.ErrServiceHoursNotFound):
		return huma.Error404NotFound("no service hours set")
	case errors.Is(err, storage.ErrScheduleOfficial):
		return huma.Error409Conflict("an official schedule is read-only")
	case errors.Is(err, storage.ErrScheduleExists):
		return huma.Error409Conflict("a schedule already has that name")
	case errors.Is(err, storage.ErrScheduleInUse):
		return huma.Error409Conflict("a schedule that service hours use cannot be deleted")
	case errors.Is(err, storage.ErrScheduleInvalid):
		return huma.Error422UnprocessableEntity(err.Error())
	}
	return huma.Error500InternalServerError("schedule operation failed")
}

// mapServiceHoursErr translates the assignment sentinels. The
// owner's own tier answers its not-found and forbidden; a schedule the body
// names that is not in the catalog is a 422, as a body's unknown reference is.
func mapServiceHoursErr(err error) error {
	switch {
	case errors.Is(err, storage.ErrScheduleNotFound):
		return huma.Error422UnprocessableEntity("schedule not found")
	case errors.Is(err, storage.ErrServiceHoursNotFound):
		return huma.Error404NotFound("no service hours set here")
	case errors.Is(err, storage.ErrServiceHoursForbidden):
		return huma.Error403Forbidden("setting the platform's service hours needs platform:update with an all-scope grant")
	case errors.Is(err, storage.ErrLocationNotFound), errors.Is(err, storage.ErrLocationForbidden):
		return mapLocationErr(err)
	case errors.Is(err, storage.ErrSystemNotFound), errors.Is(err, storage.ErrSystemForbidden):
		return mapSystemErr(err)
	}
	if refErr, ok := mapRefErr(err); ok {
		return refErr
	}
	return huma.Error500InternalServerError("schedule operation failed")
}
