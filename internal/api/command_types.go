package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// commandTypeBody is the wire shape of a command type: an entry in the driver-owned
// catalog of what a component can be told (the "do" half). settle_window_seconds is
// the driver's fact about actuation timing; the target is a two-armed exclusive arc,
// target_property_type or target_metric_type naming the value a settleable command
// sets, at most one set and both empty for a fire-and-forget command; params_schema
// is an optional JSON Schema for the invocation params. official marks a seed-owned,
// read-only type.
type commandTypeBody struct {
	ID                  string          `json:"id" doc:"The command type's uuid, the stable form of name"`
	Name                string          `json:"name"`
	Label               string          `json:"label,omitempty"`
	Description         string          `json:"description,omitempty"`
	ParamsSchema        json.RawMessage `json:"params_schema,omitempty" doc:"A JSON Schema fragment for the invocation params"`
	SettleWindowSeconds int             `json:"settle_window_seconds" doc:"How long the device is given to actuate before a mismatch is a failed command"`
	TargetPropertyType  string          `json:"target_property_type,omitempty" doc:"The property this command sets (one arm of the exclusive target arc; empty for fire-and-forget or a metric target)"`
	TargetMetricType    string          `json:"target_metric_type,omitempty" doc:"The metric this command sets (the other arm of the arc; never set together with target_property_type)"`
	Disruptive          bool            `json:"disruptive" doc:"The command takes its device down (reboot): its delivery closes the gates of the hold set on the delivering outpost until each reads up again. The hold set is the target and what it hosts (its host relationships, followed down), less any out-of-band endpoint of the target"`
	QuietSeconds        int             `json:"quiet_seconds" doc:"A disruptive type's quiet period: how long the outpost runs no poll, probe or session dial against the held endpoints after delivery. 0 on a type that is not disruptive"`
	HoldSeconds         int             `json:"hold_seconds" doc:"A disruptive type's backstop: an endpoint with no up reading this long after delivery reopens anyway, counted as hold-expiry-count. Not the settle window. 0 on a type that is not disruptive"`
	PowerOutletParam    string          `json:"power_outlet_param,omitempty" doc:"Marks a power command: the name of the param that carries the outlet. Its hold set is the components that outlet feeds (its power relationships) and what they host, not the target itself. Only on a disruptive type"`
	Namespace           string          `json:"namespace" doc:"The namespace the row lives in: builtin for the platform's shipped rows, local for the operator's (ADR-0318). Its address is /<collection>/{namespace}/{name}"`
	InstanceParam       string          `json:"instance_param,omitempty" doc:"The param that carries the instance the command acts on (a PDU's outlet): an issue records its intended value at that instance and settles on that instance's observed series, whichever endpoint observes it. A param params_schema declares and requires, typed a string or an integer"`
	ValueParam          string          `json:"value_param,omitempty" doc:"The param that carries the intended value (set-outlet's state): an issue opens that param's value on the target, and a body value beside it is a 422. A param params_schema declares and requires, other than instance_param, whose every value the target accepts (an enum each member of which the target's validation accepts, or a param typed as the target's data type when it has none). Needs a target; exclusive with intended_value"`
	SettleAfterSeconds  *int            `json:"settle_after_seconds,omitempty" doc:"A delay in seconds before an observation settles an issue: it settles only once a complete table read confirms its instance at or after issue plus this, so only on a target some driver reads as a table (an snmp walk or a records poll with no record key), since a property is stored only when it changes. Below the settle window"`
	ValueMap            json.RawMessage `json:"value_map,omitempty" doc:"Maps a value_param value to the value it intends, one it must be observed passing through since issue, and its own delay (set-outlet maps reboot to intended on, through off, after 10 s). A command with a through value never settles on an old matching reading, and times out saying the cycle was not seen. Only beside a value_param"`
	DisruptiveWhen      json.RawMessage `json:"disruptive_when,omitempty" doc:"Makes a disruptive type hold only for some issues: when the issue's param (a param params_schema declares and requires) is one of the values in, each one that param allows (set-outlet holds on off and reboot, never on). Only on a disruptive type; absent, a disruptive type holds on every issue"`
	IntendedValue       json.RawMessage `json:"intended_value,omitempty" doc:"The one value every issue of the type intends (a fixed command): an issue opens it on the target with no body value, and a body value beside it is a 422. A value the target accepts. Needs a target; exclusive with value_param"`
	Official            bool            `json:"official"`
}

func toCommandTypeBody(ct *storage.CommandType) commandTypeBody {
	b := commandTypeBody{
		ID: ct.ID, Name: ct.Name, Label: ct.Label, Description: ct.Description,
		SettleWindowSeconds: ct.SettleWindowSeconds, TargetPropertyType: ct.TargetPropertyType,
		TargetMetricType: ct.TargetMetricType, Official: ct.Official, Namespace: catalogNamespaceOf(ct.Official),
		Disruptive: ct.Disruptive, QuietSeconds: ct.QuietSeconds, HoldSeconds: ct.HoldSeconds,
		PowerOutletParam: ct.PowerOutletParam, InstanceParam: ct.InstanceParam, ValueParam: ct.ValueParam,
	}
	if len(ct.IntendedValue) > 0 {
		b.IntendedValue = ct.IntendedValue
	}
	if len(ct.DisruptiveWhen) > 0 {
		b.DisruptiveWhen = ct.DisruptiveWhen
	}
	b.SettleAfterSeconds = ct.SettleAfterSeconds
	if len(ct.ValueMap) > 0 {
		b.ValueMap = ct.ValueMap
	}
	if len(ct.ParamsSchema) > 0 {
		b.ParamsSchema = json.RawMessage(ct.ParamsSchema)
	}
	return b
}

type listCommandTypesOutput struct {
	Body struct {
		CommandTypes []commandTypeBody `json:"command_types"`
	}
}

type commandTypeOutput struct{ Body commandTypeBody }

type commandTypeNameInput struct {
	Name string `path:"name" doc:"The command type's name"`
}

type createCommandTypeInput struct {
	Body struct {
		CatalogCreateNamespace
		Name                string                       `json:"name" minLength:"1" doc:"The command type name (lowercase kebab)"`
		Label               string                       `json:"label,omitempty" doc:"A human label"`
		Description         string                       `json:"description,omitempty" doc:"What the command does"`
		ParamsSchema        any                          `json:"params_schema,omitempty" doc:"A JSON Schema fragment for the params"`
		SettleWindowSeconds int                          `json:"settle_window_seconds,omitempty" minimum:"0" doc:"The actuation window in seconds: how long the device is given to actuate before a mismatch is a failed command. 0 means settle immediately (a fire-and-forget command, or a settleable one judged at the moment of issue). A duration has no negative, so the schema floors it at 0 rather than accepting a value that behaves as 0 with no refusal to say so."`
		TargetPropertyType  string                       `json:"target_property_type,omitempty" doc:"The property this command sets, for settlement (at most one target arm)"`
		TargetMetricType    string                       `json:"target_metric_type,omitempty" doc:"The metric this command sets, for settlement (at most one target arm)"`
		Disruptive          bool                         `json:"disruptive,omitempty" doc:"The command takes its device down (reboot): its delivery closes the gates of the hold set (the target and what it hosts) on the delivering outpost until each reads up again"`
		QuietSeconds        int                          `json:"quiet_seconds,omitempty" minimum:"0" doc:"A disruptive type's quiet period in seconds: no poll, probe or session dial runs against the held endpoints. Only on a disruptive type"`
		HoldSeconds         int                          `json:"hold_seconds,omitempty" minimum:"0" doc:"A disruptive type's backstop in seconds, greater than quiet_seconds: an endpoint with no up reading by then reopens anyway, counted. Not the settle window. Only on a disruptive type"`
		PowerOutletParam    string                       `json:"power_outlet_param,omitempty" maxLength:"64" doc:"Marks a power command: the name of the param that carries the outlet, so its hold set is what that outlet feeds. Only on a disruptive type"`
		InstanceParam       string                       `json:"instance_param,omitempty" maxLength:"64" doc:"The param that carries the instance the command acts on (a PDU's outlet), so an issue's intended value and its settlement are that instance's. One params_schema declares and requires, typed a string or an integer"`
		ValueParam          string                       `json:"value_param,omitempty" maxLength:"64" doc:"The param that carries the intended value (set-outlet's state): an issue opens that param's value on the target, and a body value beside it is a 422. A param params_schema declares and requires, other than instance_param, whose every value the target accepts (an enum each member of which the target's validation accepts, or a param typed as the target's data type when it has none). Needs a target; exclusive with intended_value"`
		SettleAfterSeconds  *int                         `json:"settle_after_seconds,omitempty" minimum:"0" doc:"A delay in seconds before an observation settles an issue: it settles only once a complete table read confirms its instance at or after issue plus this, so only on a target some driver reads as a table (an snmp walk or a records poll with no record key), since a property is stored only when it changes. Below the settle window"`
		ValueMap            map[string]valueMapEntryBody `json:"value_map,omitempty" doc:"Maps a value_param value to the value it intends, one it must be observed passing through since issue, and its own delay (set-outlet maps reboot to intended on, through off, after 10 s). A command with a through value never settles on an old matching reading, and times out saying the cycle was not seen. Only beside a value_param"`
		DisruptiveWhen      *disruptiveWhenBody          `json:"disruptive_when,omitempty" doc:"Makes a disruptive type hold only for some issues: when the issue's param (a param params_schema declares and requires) is one of the values in, each one that param allows (set-outlet holds on off and reboot, never on). Only on a disruptive type; absent, a disruptive type holds on every issue"`
		IntendedValue       any                          `json:"intended_value,omitempty" doc:"The one value every issue of the type intends (a fixed command): an issue opens it on the target with no body value, and a body value beside it is a 422. A value the target accepts. Needs a target; exclusive with value_param"`
	}
}

type updateCommandTypeInput struct {
	Name string `path:"name" doc:"The command type's name"`
	Body struct {
		UpdateMask          []string                     `json:"update_mask,omitempty" doc:"Which fields this write changes (AIP-134). Omit it and the fields present in the body change and nothing else; name a field here and it is written even when the body leaves it empty, which is how a field is CLEARED (params_schema back to unset); send [\"*\"] for full replacement. A field this resource does not patch is a 422 naming it"`
		Label               *string                      `json:"label,omitempty" doc:"A human label"`
		Description         *string                      `json:"description,omitempty" doc:"What the command does"`
		ParamsSchema        any                          `json:"params_schema,omitempty" doc:"A JSON Schema fragment (replaces wholesale); omit to leave unchanged, or name params_schema in update_mask with no value here to CLEAR it"`
		SettleWindowSeconds *int                         `json:"settle_window_seconds,omitempty" minimum:"0" doc:"The actuation window in seconds, floored at 0 (a duration has no negative; 0 means settle immediately)"`
		TargetPropertyType  *string                      `json:"target_property_type,omitempty" doc:"The property this command sets (empty clears it; a non-empty arm clears the other)"`
		TargetMetricType    *string                      `json:"target_metric_type,omitempty" doc:"The metric this command sets (empty clears it; a non-empty arm clears the other)"`
		Disruptive          *bool                        `json:"disruptive,omitempty" doc:"Whether the command takes its device down; checked with quiet_seconds and hold_seconds on the merged row"`
		QuietSeconds        *int                         `json:"quiet_seconds,omitempty" minimum:"0" doc:"A disruptive type's quiet period in seconds"`
		HoldSeconds         *int                         `json:"hold_seconds,omitempty" minimum:"0" doc:"A disruptive type's backstop in seconds, greater than quiet_seconds; not the settle window"`
		PowerOutletParam    *string                      `json:"power_outlet_param,omitempty" maxLength:"64" doc:"The param that carries a power command's outlet (empty clears it); only on a disruptive type, checked on the merged row"`
		InstanceParam       *string                      `json:"instance_param,omitempty" maxLength:"64" doc:"The param that carries the instance the command acts on (empty clears it); checked against params_schema on the merged row"`
		ValueParam          *string                      `json:"value_param,omitempty" maxLength:"64" doc:"The param that carries the intended value (empty clears it); checked against params_schema, the target and intended_value on the merged row"`
		SettleAfterSeconds  *int                         `json:"settle_after_seconds,omitempty" minimum:"0" doc:"The settle delay; omit to leave unchanged, or name settle_after_seconds in update_mask with no value here to CLEAR it. Checked against the window and the target on the merged row"`
		ValueMap            map[string]valueMapEntryBody `json:"value_map,omitempty" doc:"The value map (replaces wholesale); omit to leave unchanged, or name value_map in update_mask with no value here to CLEAR it. Checked against value_param, the target and the window on the merged row"`
		DisruptiveWhen      *disruptiveWhenBody          `json:"disruptive_when,omitempty" doc:"The hold condition; omit to leave unchanged, or name disruptive_when in update_mask with no value here to CLEAR it. Checked against params_schema and disruptive on the merged row"`
		IntendedValue       any                          `json:"intended_value,omitempty" doc:"The one value every issue intends; omit to leave unchanged, or name intended_value in update_mask with no value here to CLEAR it. Checked against the target and value_param on the merged row"`
	}
}

// registerCommandTypeRoutes wires the command_type catalog: the fleet-wide "do"
// catalog (no scope injection, reference data) and its custom-type CRUD, gated by
// command_type:read / :create / :update / :delete. Official types are read-only.
// Mirrors the property_type and event_type catalogs.
func registerCommandTypeRoutes(api huma.API, a *authenticator, gw storage.Gateway) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-command-type",
		Method:      http.MethodGet,
		Path:        "/command-types",
		Summary:     "List command types",
		Description: "Lists every registered command type (official and custom). Fleet-wide reference data. Gated by command_type:read.",
	}, "command_type", "read"), func(ctx context.Context, _ *struct{}) (*listCommandTypesOutput, error) {
		cts, err := gw.ListCommandTypes(ctx)
		if err != nil {
			return nil, mapCommandTypeErr(err)
		}
		out := &listCommandTypesOutput{}
		out.Body.CommandTypes = make([]commandTypeBody, 0, len(cts))
		for i := range cts {
			out.Body.CommandTypes = append(out.Body.CommandTypes, toCommandTypeBody(&cts[i]))
		}
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "get-command-type",
		Method:      http.MethodGet,
		Path:        "/command-types/{namespace}/{name}",
		Summary:     "Get a command type",
		Description: "Returns one command type by name. Gated by command_type:read.",
	}, "command_type", "read"), func(ctx context.Context, in *commandTypeNameInput) (*commandTypeOutput, error) {
		ct, err := gw.GetCommandType(ctx, in.Name)
		if err != nil {
			return nil, mapCommandTypeErr(err)
		}
		return &commandTypeOutput{Body: toCommandTypeBody(ct)}, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID:   "create-command-type",
		Method:        http.MethodPost,
		Path:          "/command-types",
		DefaultStatus: http.StatusCreated,
		Summary:       "Create a command type",
		Description:   "Registers a custom command type (official=false). The name must be a single kebab token; a target, when set, must be a registered property or metric type. Gated by command_type:create.",
	}, "command_type", "create"), func(ctx context.Context, in *createCommandTypeInput) (*commandTypeOutput, error) {
		schema, err := marshalValidation(in.Body.ParamsSchema)
		if err != nil {
			return nil, err
		}
		intended, err := marshalIntendedValue(in.Body.IntendedValue)
		if err != nil {
			return nil, err
		}
		when, err := marshalDisruptiveWhen(in.Body.DisruptiveWhen)
		if err != nil {
			return nil, err
		}
		valueMap, err := marshalValueMap(in.Body.ValueMap)
		if err != nil {
			return nil, err
		}
		ct, err := gw.CreateCommandType(ctx, actorID(ctx), storage.CommandTypeSpec{
			Name:                in.Body.Name,
			Label:               in.Body.Label,
			Description:         in.Body.Description,
			ParamsSchema:        schema,
			SettleWindowSeconds: in.Body.SettleWindowSeconds,
			TargetPropertyType:  in.Body.TargetPropertyType,
			TargetMetricType:    in.Body.TargetMetricType,
			Disruptive:          in.Body.Disruptive,
			QuietSeconds:        in.Body.QuietSeconds,
			HoldSeconds:         in.Body.HoldSeconds,
			PowerOutletParam:    in.Body.PowerOutletParam,
			InstanceParam:       in.Body.InstanceParam,
			ValueParam:          in.Body.ValueParam,
			IntendedValue:       intended,
			DisruptiveWhen:      when,
			SettleAfterSeconds:  in.Body.SettleAfterSeconds,
			ValueMap:            valueMap,
		})
		if err != nil {
			return nil, mapCommandTypeErr(err)
		}
		return &commandTypeOutput{Body: toCommandTypeBody(ct)}, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "update-command-type",
		Method:      http.MethodPatch,
		Path:        "/command-types/{namespace}/{name}",
		Summary:     "Update a command type",
		Description: "Patches a custom command type's label, description, params schema, settle window, disruption (disruptive, quiet_seconds, hold_seconds, power_outlet_param, disruptive_when, checked together on the merged row), instance_param (checked against params_schema on the merged row), value_param or intended_value (each checked against params_schema, the target and the other on the merged row), or target on either arm. Partial by default: the fields present in the body change and the rest are left alone (an empty target clears it; a non-empty arm clears the other). params_schema is a nullable object with no empty value, so it clears by being named in update_mask with no value in the body; a mask naming a field this resource does not patch is a 422. The name is fixed at creation. Official types are read-only. Gated by command_type:update.",
	}, "command_type", "update"), func(ctx context.Context, in *updateCommandTypeInput) (*commandTypeOutput, error) {
		schema, err := marshalValidation(in.Body.ParamsSchema)
		if err != nil {
			return nil, err
		}
		intended, err := marshalIntendedValue(in.Body.IntendedValue)
		if err != nil {
			return nil, err
		}
		when, err := marshalDisruptiveWhen(in.Body.DisruptiveWhen)
		if err != nil {
			return nil, err
		}
		valueMap, err := marshalValueMap(in.Body.ValueMap)
		if err != nil {
			return nil, err
		}
		patch := storage.CommandTypePatch{
			Label:               in.Body.Label,
			Description:         in.Body.Description,
			ParamsSchema:        schema,
			SettleWindowSeconds: in.Body.SettleWindowSeconds,
			TargetPropertyType:  in.Body.TargetPropertyType,
			TargetMetricType:    in.Body.TargetMetricType,
			Disruptive:          in.Body.Disruptive,
			QuietSeconds:        in.Body.QuietSeconds,
			HoldSeconds:         in.Body.HoldSeconds,
			PowerOutletParam:    in.Body.PowerOutletParam,
			InstanceParam:       in.Body.InstanceParam,
			ValueParam:          in.Body.ValueParam,
			IntendedValue:       intended,
			DisruptiveWhen:      when,
			SettleAfterSeconds:  in.Body.SettleAfterSeconds,
			ValueMap:            valueMap,
		}
		write, err := resolveUpdateMask(in.Body.UpdateMask, storage.CommandTypePatchFields, patch.Populated())
		if err != nil {
			return nil, err
		}
		patch.Write = write
		ct, err := gw.UpdateCommandType(ctx, actorID(ctx), in.Name, patch)
		if err != nil {
			return nil, mapCommandTypeErr(err)
		}
		return &commandTypeOutput{Body: toCommandTypeBody(ct)}, nil
	})

	huma.Register(api, a.gated(removes(removalHard, huma.Operation{
		OperationID:   "delete-command-type",
		Method:        http.MethodDelete,
		Path:          "/command-types/{namespace}/{name}",
		DefaultStatus: http.StatusNoContent,
		Summary:       "Delete a command type",
		Description:   "Removes a custom command type by name. Official types are read-only. Gated by command_type:delete.",
	}), "command_type", "delete"), func(ctx context.Context, in *commandTypeNameInput) (*struct{}, error) {
		if err := gw.DeleteCommandType(ctx, actorID(ctx), in.Name); err != nil {
			return nil, mapCommandTypeErr(err)
		}
		return nil, nil
	})
}

// mapCommandTypeErr translates the gateway's command-type sentinels into HTTP
// status. mapRefErr runs first: a command type's name stays a single global
// token (#627 Task 12), so a dotted ref is storage.ErrAddressNotAccepted, a
// 422 naming the kind, rather than falling through to the plain not-found
// below.
func mapCommandTypeErr(err error) error {
	if refErr, ok := mapRefErr(err); ok {
		return refErr
	}
	switch {
	case errors.Is(err, storage.ErrCommandTypeNotFound):
		return huma.Error404NotFound("command type not found")
	case errors.Is(err, storage.ErrCommandTypeExists):
		return huma.Error409Conflict("a command type with this name already exists")
	case errors.Is(err, storage.ErrCommandTypeOfficial):
		return huma.Error409Conflict("an official command type is read-only")
	// The arc refusal keeps its own message so the 422 names the exclusive arc.
	case errors.Is(err, storage.ErrCommandTypeTargetArc):
		return huma.Error422UnprocessableEntity(err.Error())
	case errors.Is(err, storage.ErrCommandTypeInvalid):
		return huma.Error422UnprocessableEntity(err.Error())
	default:
		return huma.Error500InternalServerError("command type operation failed")
	}
}

// marshalIntendedValue is a command type's intended_value as it is stored:
// the JSON of the value given, nil when none was.
func marshalIntendedValue(v any) (json.RawMessage, error) {
	if v == nil {
		return nil, nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity("intended_value: " + err.Error())
	}
	return b, nil
}

// disruptiveWhenBody is a disruptive command type's hold condition: the param
// and the values of it that hold.
type disruptiveWhenBody struct {
	Param string `json:"param" minLength:"1" maxLength:"64" doc:"The param whose value decides whether an issue holds"`
	In    []any  `json:"in" minItems:"1" doc:"The values of the param that hold"`
}

// marshalDisruptiveWhen is a hold condition as it is stored, nil when none.
func marshalDisruptiveWhen(w *disruptiveWhenBody) (json.RawMessage, error) {
	if w == nil {
		return nil, nil
	}
	b, err := json.Marshal(w)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity("disruptive_when: " + err.Error())
	}
	return b, nil
}

// valueMapEntryBody is what one value of a value param maps to.
type valueMapEntryBody struct {
	Intended           any  `json:"intended" doc:"The value the issue intends on the target"`
	Through            any  `json:"through,omitempty" doc:"A value the target must be observed passing through since issue before the intended one settles it"`
	SettleAfterSeconds *int `json:"settle_after_seconds,omitempty" minimum:"0" doc:"This value's own settle delay, in place of the type's"`
}

// marshalValueMap is a value map as it is stored, nil when none.
func marshalValueMap(m map[string]valueMapEntryBody) (json.RawMessage, error) {
	if m == nil {
		return nil, nil
	}
	b, err := json.Marshal(m)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity("value_map: " + err.Error())
	}
	return b, nil
}
