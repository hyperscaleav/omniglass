package api

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The connections a standard declares, and the ones a system has (#3809). A
// standard's are read and written with the standard's own permissions. A
// system's are read with system:read; applying them takes system:update and,
// on both ends of each one made, component:update and command:issue.

type standardConnectionBody struct {
	ID   string                        `json:"id" doc:"The declared connection's id"`
	Kind string                        `json:"kind" doc:"The kind of connection, such as power-cord or network-link"`
	From storage.StandardConnectionEnd `json:"from" doc:"The end that feeds: a slot of the standard, the position in it, and the port as the driver reports it (4 for an outlet, ge1 for a switch port)"`
	To   storage.StandardConnectionEnd `json:"to" doc:"The end that is fed"`
}

func toStandardConnectionBody(c storage.StandardConnection) standardConnectionBody {
	return standardConnectionBody{ID: c.ID, Kind: c.Kind, From: c.From, To: c.To}
}

type listStandardConnectionsOutput struct {
	Body struct {
		Connections []standardConnectionBody `json:"connections"`
	}
}

type standardConnectionOutput struct {
	Body standardConnectionBody
}

type createStandardConnectionInput struct {
	ID   string `path:"id" doc:"The standard, by name or uuid" example:"meeting-room"`
	Body struct {
		Kind         string `json:"kind" minLength:"1" doc:"The kind of connection, such as power-cord or network-link"`
		FromSlot     string `json:"from_slot" minLength:"1" doc:"The slot that feeds"`
		FromPosition int    `json:"from_position,omitempty" minimum:"1" doc:"Which position of that slot, 1 when absent"`
		FromPort     string `json:"from_port,omitempty" maxLength:"64" doc:"The port it comes from, as the driver reports it. A power cord needs one"`
		ToSlot       string `json:"to_slot" minLength:"1" doc:"The slot that is fed"`
		ToPosition   int    `json:"to_position,omitempty" minimum:"1" doc:"Which position of that slot, 1 when absent"`
		ToPort       string `json:"to_port,omitempty" maxLength:"64" doc:"The port it goes into"`
	}
}

type standardConnectionPathInput struct {
	ID         string `path:"id" doc:"The standard, by name or uuid" example:"meeting-room"`
	Connection string `path:"connection" doc:"The declared connection's id"`
}

type updateStandardConnectionInput struct {
	ID         string `path:"id" doc:"The standard, by name or uuid" example:"meeting-room"`
	Connection string `path:"connection" doc:"The declared connection's id"`
	Body       struct {
		FromPort *string `json:"from_port,omitempty" maxLength:"64" doc:"The port it comes from; an empty string clears it"`
		ToPort   *string `json:"to_port,omitempty" maxLength:"64" doc:"The port it goes into; an empty string clears it"`
	}
}

type connectionComponentBody struct {
	Name  string `json:"name" doc:"The component's name"`
	Label string `json:"label,omitempty" doc:"What an operator reads for it"`
	ID    string `json:"id,omitempty" doc:"Its uuid. Absent where the caller may not read it (component:read), who sees its name and label alone"`
}

type systemConnectionEndBody struct {
	Component connectionComponentBody `json:"component"`
	Slot      string                  `json:"slot,omitempty" doc:"The slot it fills in this system, absent when none"`
	SlotLabel string                  `json:"slot_label,omitempty"`
	Position  int                     `json:"position,omitempty" doc:"Its position in the slot"`
	Port      string                  `json:"port,omitempty"`
}

type systemConnectionBody struct {
	RelationshipID   string                   `json:"relationship_id,omitempty" doc:"The connection, absent while none is made"`
	LineID           string                   `json:"standard_connection_id,omitempty" doc:"The standard's line this row is for, absent on a row for none. A system's choice is made against it"`
	Chosen           bool                     `json:"chosen,omitempty" doc:"This system stored a choice for the line, which deleting the choice goes back on"`
	Kind             string                   `json:"kind"`
	Source           string                   `json:"source" enum:"from_standard,changed_here,not_wired_here,added_here" doc:"Where it comes from: from_standard (the system's standard declares it), changed_here (this system chose another port, or the two are connected for this, not as the standard says), not_wired_here (this system says it has no such connection), added_here (this system's standard does not declare it)"`
	State            string                   `json:"state" enum:"connected,to_apply,blocked,not_wired" doc:"connected, to_apply (applying changes it: see change), blocked (another cable holds its input), or not_wired (this system says it is not wired here)"`
	Change           string                   `json:"change,omitempty" enum:"add,change,remove" doc:"What applying a to_apply row does: add (make or take up the connection), change (move it to what the standard now names), or remove (the standard no longer declares it)"`
	From             systemConnectionEndBody  `json:"from"`
	To               systemConnectionEndBody  `json:"to"`
	ExpectedKind     string                   `json:"expected_kind,omitempty" doc:"The kind the standard names, when this is not as it says"`
	ExpectedFromPort string                   `json:"expected_from_port,omitempty" doc:"The port the standard names, when this is not as it says"`
	ExpectedToPort   string                   `json:"expected_to_port,omitempty" doc:"The input the standard names, when this is not as it says"`
	BlockedBy        *connectionComponentBody `json:"blocked_by,omitempty" doc:"What holds the input, for a blocked one"`
	BlockedByPort    string                   `json:"blocked_by_port,omitempty"`
}

type systemConnectionsOutput struct {
	Body struct {
		Connections []systemConnectionBody `json:"connections"`
	}
}

func toConnectionComponent(c storage.ConnectionComponent) connectionComponentBody {
	return connectionComponentBody{Name: c.Name, Label: c.Label, ID: c.ID}
}

func toSystemConnectionEnd(e storage.SystemConnectionEnd) systemConnectionEndBody {
	return systemConnectionEndBody{Component: toConnectionComponent(e.Component), Slot: e.Slot, SlotLabel: e.SlotLabel, Position: e.Position, Port: e.Port}
}

func systemConnectionsOut(list []storage.SystemConnection) *systemConnectionsOutput {
	out := &systemConnectionsOutput{}
	out.Body.Connections = make([]systemConnectionBody, len(list))
	for i, c := range list {
		b := systemConnectionBody{RelationshipID: c.RelationshipID, LineID: c.LineID, Chosen: c.Chosen, Kind: c.Kind, Source: c.Source, State: c.State, Change: c.Change,
			From: toSystemConnectionEnd(c.From), To: toSystemConnectionEnd(c.To),
			ExpectedKind: c.ExpectedKind, ExpectedFromPort: c.ExpectedFromPort, ExpectedToPort: c.ExpectedToPort, BlockedByPort: c.BlockedByPort}
		if c.BlockedBy != nil {
			by := toConnectionComponent(*c.BlockedBy)
			b.BlockedBy = &by
		}
		out.Body.Connections[i] = b
	}
	return out
}

func mapStandardConnectionErr(err error) error {
	switch {
	case errors.Is(err, storage.ErrUnknownStandard):
		return huma.Error404NotFound("standard not found")
	case errors.Is(err, storage.ErrStandardConnectionNotFound):
		return huma.Error404NotFound("the standard declares no such connection")
	case errors.Is(err, storage.ErrStandardConnectionExists):
		return huma.Error409Conflict("the standard already declares a connection there")
	case errors.Is(err, storage.ErrConnectionInvalid):
		return huma.Error422UnprocessableEntity(strings.TrimPrefix(err.Error(), "storage: "))
	}
	return huma.Error500InternalServerError("standard connection operation failed")
}

// connectionRefusal says which right is missing on which component, by name.
func connectionRefusal(e *storage.ConnectionRightsError) error {
	var parts []string
	for _, m := range e.Missing {
		parts = append(parts, m.Permission+" on "+m.Component)
	}
	return huma.Error403Forbidden("connecting what the standard declares takes component:update and command:issue on both ends: you lack " + strings.Join(parts, ", "))
}

type connectionChoicePathInput struct {
	Name string `path:"name" doc:"The system's name, or a dotted address (e.g. boi.17c.$sys.av)"`
	Line string `path:"line" doc:"The standard's line: standard_connection_id on the system's list"`
}

type setConnectionChoiceInput struct {
	Name string `path:"name" doc:"The system's name, or a dotted address (e.g. boi.17c.$sys.av)"`
	Line string `path:"line" doc:"The standard's line: standard_connection_id on the system's list"`
	Body struct {
		NotWired *bool   `json:"not_wired,omitempty" doc:"true: this system has no such connection. false: it is wired here again"`
		FromPort *string `json:"from_port,omitempty" maxLength:"64" doc:"The port it comes from here; an empty string is the standard's again"`
		ToPort   *string `json:"to_port,omitempty" maxLength:"64" doc:"The port it goes into here; an empty string is the standard's again"`
	}
}

// choiceRefusal says which right a choice is short of, on which component.
func choiceRefusal(err error) error {
	var rights *storage.ConnectionRightsError
	if errors.As(err, &rights) {
		var parts []string
		for _, m := range rights.Missing {
			parts = append(parts, m.Permission+" on "+m.Component)
		}
		return huma.Error403Forbidden("making a connection takes component:update and command:issue on both ends, and letting one go component:update on either end: you lack " + strings.Join(parts, ", "))
	}
	var held *storage.ConnectionHeldError
	switch {
	case errors.As(err, &held):
		return huma.Error409Conflict(held.To + " is already connected from " + held.From + ", by a connection this system cannot move. End that connection first, or choose another port")
	case errors.Is(err, storage.ErrConnectionLoop):
		return huma.Error409Conflict("that connection would close a loop")
	case errors.Is(err, storage.ErrConnectionChoiceInvalid):
		return huma.Error422UnprocessableEntity(strings.TrimPrefix(err.Error(), "storage: "))
	case errors.Is(err, storage.ErrStandardConnectionNotFound):
		return huma.Error404NotFound("the system's standard declares no such connection")
	}
	return mapSlotErr(err)
}

// connectionScopes are what making a connection takes, as the caller holds them.
func connectionScopes(ctx context.Context, a *authenticator) storage.ConnectionScopes {
	return storage.ConnectionScopes{ComponentUpdate: a.scopeFor(ctx, "component", "update"), ComponentCommand: a.scopeFor(ctx, "command", "issue")}
}

func registerStandardConnectionRoutes(api huma.API, a *authenticator, gw storage.Gateway) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-standard-connections",
		Method:      http.MethodGet,
		Path:        "/standards/{namespace}/{id}/connections",
		Summary:     "List the connections a standard declares",
		Description: "The power cords, network links and other connections this standard declares between positions in its slots. An unknown standard is a 404. Gated by standard:read.",
	}, "standard", "read"), func(ctx context.Context, in *standardPathInput) (*listStandardConnectionsOutput, error) {
		list, err := gw.ListStandardConnections(ctx, in.ID)
		if err != nil {
			return nil, mapStandardConnectionErr(err)
		}
		out := &listStandardConnectionsOutput{}
		out.Body.Connections = make([]standardConnectionBody, len(list))
		for i, c := range list {
			out.Body.Connections[i] = toStandardConnectionBody(c)
		}
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID:   "create-standard-connection",
		Method:        http.MethodPost,
		Path:          "/standards/{namespace}/{id}/connections",
		DefaultStatus: http.StatusCreated,
		Summary:       "Declare a connection on a standard",
		Description:   "Declares a connection from a position in one slot to a position in another. It writes nothing to any system built from the standard: a system gets it when a slot is filled, or when it is applied there. A second connection into one input is a 409. Gated by standard:update.",
	}, "standard", "update"), func(ctx context.Context, in *createStandardConnectionInput) (*standardConnectionOutput, error) {
		b := in.Body
		c, err := gw.CreateStandardConnection(ctx, actorID(ctx), in.ID, storage.StandardConnectionSpec{Kind: b.Kind,
			FromSlot: b.FromSlot, FromPosition: b.FromPosition, FromPort: b.FromPort, ToSlot: b.ToSlot, ToPosition: b.ToPosition, ToPort: b.ToPort})
		if err != nil {
			return nil, mapStandardConnectionErr(err)
		}
		return &standardConnectionOutput{Body: toStandardConnectionBody(*c)}, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "update-standard-connection",
		Method:      http.MethodPatch,
		Path:        "/standards/{namespace}/{id}/connections/{connection}",
		Summary:     "Change a declared connection's ports",
		Description: "Changes the port names of a declared connection. Built systems are not changed: each shows the new expected connection, to apply. Gated by standard:update.",
	}, "standard", "update"), func(ctx context.Context, in *updateStandardConnectionInput) (*standardConnectionOutput, error) {
		c, err := gw.UpdateStandardConnection(ctx, actorID(ctx), in.ID, in.Connection, in.Body.FromPort, in.Body.ToPort)
		if err != nil {
			return nil, mapStandardConnectionErr(err)
		}
		return &standardConnectionOutput{Body: toStandardConnectionBody(*c)}, nil
	})

	huma.Register(api, a.gated(removes(removalHard, huma.Operation{
		OperationID:   "delete-standard-connection",
		Method:        http.MethodDelete,
		Path:          "/standards/{namespace}/{id}/connections/{connection}",
		DefaultStatus: http.StatusNoContent,
		Summary:       "Withdraw a declared connection",
		Description:   "Removes the declaration. Systems built from the standard keep the connections they have. Gated by standard:delete.",
	}), "standard", "delete"), func(ctx context.Context, in *standardConnectionPathInput) (*struct{}, error) {
		if err := gw.DeleteStandardConnection(ctx, actorID(ctx), in.ID, in.Connection); err != nil {
			return nil, mapStandardConnectionErr(err)
		}
		return nil, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-system-connections",
		Method:      http.MethodGet,
		Path:        "/systems/{name}/connections",
		Summary:     "List a system's connections",
		Description: "Each connection the system's standard declares between filled slots, then every other connection into one of its components, each with where it comes from and how it stands. A component the caller may not read is named with no id. Gated by system:read.",
	}, "system", "read"), func(ctx context.Context, in *systemPathInput) (*systemConnectionsOutput, error) {
		list, err := gw.ListSystemConnections(ctx, in.Name, a.scopeFor(ctx, "system", "read"), a.scopeFor(ctx, "component", "read"))
		if err != nil {
			return nil, mapSlotErr(err)
		}
		return systemConnectionsOut(list), nil
	})

	huma.Register(api, a.conditionalGated(a.gated(huma.Operation{
		OperationID: "apply-system-connections",
		Method:      http.MethodPost,
		Path:        "/systems/{name}:applyConnections",
		Summary:     "Apply the standard's connections to a system",
		Description: "Applies what the system's standard now declares, in one transaction: makes what the system does not have yet, and gives up what the standard no longer declares, which ends a connection nothing else claims. A connection whose input another cable holds is left as it is and listed as blocked. Gated by system:update. Making a connection also needs component:update and command:issue on both ends, and giving one up component:update on either end, or a 403 that says which right on which component, with nothing written.",
	}, "system", "update"), "component", "update"), func(ctx context.Context, in *systemPathInput) (*systemConnectionsOutput, error) {
		if err := requireComponentEndPermission(ctx, a); err != nil {
			return nil, err
		}
		list, err := gw.ApplySystemConnections(ctx, actorID(ctx), in.Name,
			a.scopeFor(ctx, "system", "read"), a.scopeFor(ctx, "system", "update"), a.scopeFor(ctx, "component", "read"), connectionScopes(ctx, a))
		if err != nil {
			return nil, mapSlotErr(err)
		}
		return systemConnectionsOut(list), nil
	})

	choose := func(ctx context.Context, system, line string, change *storage.ConnectionChoice) (*systemConnectionsOutput, error) {
		list, err := gw.SetSystemConnectionChoice(ctx, actorID(ctx), system, line, change,
			a.scopeFor(ctx, "system", "read"), a.scopeFor(ctx, "system", "update"), a.scopeFor(ctx, "component", "read"), connectionScopes(ctx, a))
		if err != nil {
			return nil, choiceRefusal(err)
		}
		return systemConnectionsOut(list), nil
	}
	const choiceRights = " Gated by system:update. A connection this moves also takes component:update and command:issue on both ends of one it makes, and component:update on either end of one it gives up, or a 403 that says which right on which component, with nothing written."

	huma.Register(api, a.conditionalGated(a.gated(huma.Operation{
		OperationID: "set-system-connection-choice",
		Method:      http.MethodPatch,
		Path:        "/systems/{name}/connection-choices/{line}",
		Summary:     "Change one of the standard's connections on a system",
		Description: "Says how this system differs from one line of its standard: another port, or not wired here. The connection moves at once, by this system's claim alone, so one another system also claims stays. The choice holds through a refill of the slot and through later changes to the standard. A choice that cannot be made beside what is there is a 409, with nothing written." + choiceRights,
	}, "system", "update"), "component", "update"), func(ctx context.Context, in *setConnectionChoiceInput) (*systemConnectionsOutput, error) {
		return choose(ctx, in.Name, in.Line, &storage.ConnectionChoice{NotWired: in.Body.NotWired, FromPort: in.Body.FromPort, ToPort: in.Body.ToPort})
	})

	huma.Register(api, a.conditionalGated(a.gated(removes(removalHard, huma.Operation{
		OperationID: "delete-system-connection-choice",
		Method:      http.MethodDelete,
		Path:        "/systems/{name}/connection-choices/{line}",
		Summary:     "Go back to what the standard says",
		Description: "Removes what this system chose for one line of its standard, and connects it as the standard says. When this system gives nothing up and another cable is in the way, the connection is not made and the system's list shows what is there. When it would give one up for one it cannot make, that is a 409, with nothing written." + choiceRights,
	}), "system", "update"), "component", "update"), func(ctx context.Context, in *connectionChoicePathInput) (*systemConnectionsOutput, error) {
		return choose(ctx, in.Name, in.Line, nil)
	})
}
