package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// metricTypeBody is the wire shape of a metric type: the numeric lane of the
// signal catalog (#587), carrying the numeric facts (unit, precision) the
// property lane never holds. official marks a seed-owned, read-only type.
type metricTypeBody struct {
	ID            string          `json:"id" doc:"The metric type's uuid, the stable form the contract and telemetry keys store"`
	Name          string          `json:"name"`
	DataType      string          `json:"data_type"`
	Label         string          `json:"label,omitempty"`
	Description   string          `json:"description,omitempty"`
	Unit          *string         `json:"unit,omitempty" doc:"The display unit of the series (ms, dB, percent)"`
	Precision     *int            `json:"precision,omitempty" doc:"Decimal places a rendered value keeps"`
	Namespace     string          `json:"namespace" doc:"The namespace the row lives in: builtin for the platform's shipped rows, local for the operator's (ADR-0318). Its address is /<collection>/{namespace}/{name}"`
	Official      bool            `json:"official"`
	RetentionDays *int            `json:"retention_days,omitempty" required:"false" doc:"The type's own retention window in days, overriding its lane's; absent when the lane's applies (#417)"`
	WrittenBy     *calcWriterBody `json:"written_by,omitempty" required:"false" doc:"The calc rule that writes this metric, absent when none does (one enabled rule writes a key; a disabled writer is named when no rule is enabled)"`
	WriterClass   string          `json:"writer_class" enum:"outpost-probe,platform,calc,collected" doc:"Who may write this key (ADR-0161): outpost-probe (an outpost's own probe or session machine, under the endpoint it probed), platform (the Omniglass process itself: the health rollup), calc (the calc rule that outputs it), or collected (a driver's emits or a push, and a command's or an operator's value). The Storage Gateway refuses any write whose writer the class does not admit"`
}

// calcWriterBody names the calc rule that writes a key (#1019).
type calcWriterBody struct {
	Rule   string `json:"rule" doc:"The calc rule's name now"`
	RuleID string `json:"rule_id" doc:"The calc rule's uuid"`
}

func toCalcWriterBody(w *storage.CalcWriter) *calcWriterBody {
	if w == nil {
		return nil
	}
	return &calcWriterBody{Rule: w.Rule, RuleID: w.RuleID}
}

func toMetricTypeBody(mt *storage.MetricType) metricTypeBody {
	return metricTypeBody{
		ID: mt.ID, Name: mt.Name, DataType: mt.DataType, Label: mt.Label,
		Description: mt.Description, Unit: mt.Unit, Precision: mt.Precision, Official: mt.Official, Namespace: catalogNamespaceOf(mt.Official),
		RetentionDays: mt.RetentionDays,
		WrittenBy:     toCalcWriterBody(mt.WrittenBy), WriterClass: string(mt.WriterClass),
	}
}

type listMetricTypesOutput struct {
	Body struct {
		MetricTypes []metricTypeBody `json:"metric_types"`
	}
}

type metricTypeOutput struct {
	Body metricTypeBody
}

type createMetricTypeInput struct {
	Body struct {
		CatalogCreateNamespace
		Name        string  `json:"name" minLength:"1" doc:"The metric type name (lowercase kebab)"`
		DataType    string  `json:"data_type" enum:"int,float" doc:"The value type; a metric is always a number"`
		Label       string  `json:"label,omitempty" doc:"A human label"`
		Description string  `json:"description,omitempty" doc:"What the series measures"`
		Unit        *string `json:"unit,omitempty" doc:"The display unit of the series (ms, dB, percent)"`
		Precision   *int    `json:"precision,omitempty" doc:"Decimal places a rendered value keeps"`
	}
}

type metricTypeNameInput struct {
	Name string `path:"name" doc:"The metric type's name"`
}

// setTypeRetentionBody is the setRetention body for a property type
// (#417): a window in days, or an explicit null for the lane's. Required, so an
// empty body is refused rather than read as a clear that would let the next
// pass delete history the override was keeping.
type setTypeRetentionBody struct {
	Days *int `json:"days" required:"true" nullable:"true" minimum:"1" maximum:"36500" doc:"The type's own retention window in whole days, 1 to 36,500; null clears it, so the type is kept for its lane's window (retention.metric_days or retention.property_days). Required: an empty body is refused"`
}

// setMetricTypeRetentionBody is the metric type's body: the same shape, but a
// metric's window floors at 3 days (the storage guard refuses less), so the
// schema says so and Huma refuses 1 and 2 as a 422 before the guard runs.
type setMetricTypeRetentionBody struct {
	Days *int `json:"days" required:"true" nullable:"true" minimum:"3" maximum:"36500" doc:"The type's own retention window in whole days, 3 to 36,500; null clears it, so the type is kept for its lane's window (retention.metric_days). Required: an empty body is refused"`
}

type setMetricTypeRetentionInput struct {
	Name string `path:"name" doc:"The metric type's name"`
	Body setMetricTypeRetentionBody
}

type updateMetricTypeInput struct {
	Name string `path:"name" doc:"The metric type's name"`
	Body struct {
		UpdateMask  []string `json:"update_mask,omitempty" doc:"Which fields this write changes (AIP-134). Omit it and the fields present in the body change and nothing else; name a field here and it is written even when the body leaves it empty, which is how a field is CLEARED (precision back to unset); send [\"*\"] for full replacement. A field this resource does not patch is a 422 naming it"`
		Label       *string  `json:"label,omitempty" doc:"A human label"`
		Description *string  `json:"description,omitempty" doc:"What the series measures"`
		Unit        *string  `json:"unit,omitempty" doc:"The display unit of the series"`
		Precision   *int     `json:"precision,omitempty" doc:"Decimal places a rendered value keeps; omit to leave unchanged, or name precision in update_mask with no value here to CLEAR it back to unset"`
	}
}

// registerMetricTypeRoutes wires the metric_type catalog: the fleet-wide numeric
// signal directory (no scope injection, it is reference data) and its custom-type
// CRUD. Read rides the viewer floor; create/update/delete are gated by
// metric_type:create / metric_type:update / metric_type:delete. Official
// (seed-owned) metric types are read-only. Mirrors the property_type catalog.
func registerMetricTypeRoutes(api huma.API, a *authenticator, gw storage.Gateway) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-metric-type",
		Method:      http.MethodGet,
		Path:        "/metric-types",
		Summary:     "List metric types",
		Description: "Lists every registered metric type (official and custom). The catalog is fleet-wide reference data. Gated by metric_type:read.",
	}, "metric_type", "read"), func(ctx context.Context, _ *struct{}) (*listMetricTypesOutput, error) {
		mts, err := gw.ListMetricTypes(ctx)
		if err != nil {
			return nil, mapMetricTypeErr(err)
		}
		out := &listMetricTypesOutput{}
		out.Body.MetricTypes = make([]metricTypeBody, 0, len(mts))
		for i := range mts {
			out.Body.MetricTypes = append(out.Body.MetricTypes, toMetricTypeBody(&mts[i]))
		}
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "get-metric-type",
		Method:      http.MethodGet,
		Path:        "/metric-types/{namespace}/{name}",
		Summary:     "Get a metric type",
		Description: "Returns one metric type by name. Gated by metric_type:read.",
	}, "metric_type", "read"), func(ctx context.Context, in *metricTypeNameInput) (*metricTypeOutput, error) {
		mt, err := gw.GetMetricType(ctx, in.Name)
		if err != nil {
			return nil, mapMetricTypeErr(err)
		}
		return &metricTypeOutput{Body: toMetricTypeBody(mt)}, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID:   "create-metric-type",
		Method:        http.MethodPost,
		Path:          "/metric-types",
		DefaultStatus: http.StatusCreated,
		Summary:       "Create a metric type",
		Description:   "Registers a custom metric type (official=false). The name must be a valid metric key. Gated by metric_type:create.",
	}, "metric_type", "create"), func(ctx context.Context, in *createMetricTypeInput) (*metricTypeOutput, error) {
		mt, err := gw.CreateMetricType(ctx, actorID(ctx), storage.MetricTypeSpec{
			Name:        in.Body.Name,
			DataType:    in.Body.DataType,
			Label:       in.Body.Label,
			Description: in.Body.Description,
			Unit:        in.Body.Unit,
			Precision:   in.Body.Precision,
		})
		if err != nil {
			return nil, mapMetricTypeErr(err)
		}
		return &metricTypeOutput{Body: toMetricTypeBody(mt)}, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "update-metric-type",
		Method:      http.MethodPatch,
		Path:        "/metric-types/{namespace}/{name}",
		Summary:     "Update a metric type",
		Description: "Patches a custom metric type's label, description, unit, or precision. Partial by default: the fields present in the body change and the rest are left alone. precision is a nullable integer with no empty value, so it clears by being named in update_mask with no value in the body; label, description and unit clear with an explicit empty string. A mask naming a field this resource does not patch is a 422. Data type is fixed at creation. Official metric types are read-only. Gated by metric_type:update.",
	}, "metric_type", "update"), func(ctx context.Context, in *updateMetricTypeInput) (*metricTypeOutput, error) {
		patch := storage.MetricTypePatch{
			Label:       in.Body.Label,
			Description: in.Body.Description,
			Unit:        in.Body.Unit,
			Precision:   in.Body.Precision,
		}
		write, err := resolveUpdateMask(in.Body.UpdateMask, storage.MetricTypePatchFields, patch.Populated())
		if err != nil {
			return nil, err
		}
		patch.Write = write
		mt, err := gw.UpdateMetricType(ctx, actorID(ctx), in.Name, patch)
		if err != nil {
			return nil, mapMetricTypeErr(err)
		}
		return &metricTypeOutput{Body: toMetricTypeBody(mt)}, nil
	})

	huma.Register(api, a.platformGated(a.gated(huma.Operation{
		OperationID: "set-metric-type-retention",
		Method:      http.MethodPost,
		Path:        "/metric-types/{namespace}/{name}:setRetention",
		Summary:     "Set a metric type's retention window",
		Description: "Sets how many days this type's samples are kept, overriding the metric lane's window (retention.metric_days), or with null returns it to the lane's. Works on an official type: a shipped type's definition is read-only, but how long an install keeps its samples is the install's, and the boot seed never resets it. A command's intended values are never removed; a series with no sample inside the window reads as no reading within retention (ADR-1275). 3 to 36,500 days (a metric day folds into blocks 48 hours after it starts, so a shorter window folds nothing). Audited as set_retention. Gated by metric_type:update and platform:update.",
	}, "metric_type", "update"), "update"), func(ctx context.Context, in *setMetricTypeRetentionInput) (*metricTypeOutput, error) {
		// platformGated only publishes the second permission; the handler
		// enforces it, as every platform-tier write does.
		if err := a.requirePlatform(ctx, "update"); err != nil {
			return nil, err
		}
		mt, err := gw.SetMetricTypeRetention(ctx, actorID(ctx), in.Name, in.Body.Days)
		if err != nil {
			return nil, mapMetricTypeErr(err)
		}
		return &metricTypeOutput{Body: toMetricTypeBody(mt)}, nil
	})

	huma.Register(api, a.gated(removes(removalHard, huma.Operation{
		OperationID:   "delete-metric-type",
		Method:        http.MethodDelete,
		Path:          "/metric-types/{namespace}/{name}",
		DefaultStatus: http.StatusNoContent,
		Summary:       "Delete a metric type",
		Description:   "Removes a custom metric type by name. Official metric types are read-only. A metric type with stored values is a 409: history is always kept, so only a type that holds none can be deleted. So is one whose open alarm comes from a rule that reads it. A metric type a calc rule writes is a 409 naming the rule. A metric type that a correlation rule reads in its when is a 409 naming the rule. That holds while the rule is on. After the rule changes, it holds for about twenty minutes more, counted from the change or from when the last open alarm from before it cleared, whichever is later. The answer says which alarms those are. Gated by metric_type:delete.",
	}), "metric_type", "delete"), func(ctx context.Context, in *metricTypeNameInput) (*struct{}, error) {
		if err := gw.DeleteMetricType(ctx, actorID(ctx), in.Name); err != nil {
			return nil, mapMetricTypeErr(err)
		}
		return nil, nil
	})
}

// mapTypeHeldErr is a type delete refused for what is kept (#4550), on either
// lane.
func mapTypeHeldErr(err error) (error, bool) {
	var held *storage.TypeHeldError
	if errors.As(err, &held) {
		return huma.Error409Conflict(held.Error()), true
	}
	if errors.Is(err, storage.ErrTypeBusy) {
		return huma.Error409Conflict("values are being stored right now, try the delete again"), true
	}
	return nil, false
}

// mapMetricTypeErr translates the gateway's metric-type sentinels into HTTP
// status. mapRefErr runs first: a metric type's name stays a single global
// token (#627 Task 12), so a dotted ref is storage.ErrAddressNotAccepted, a
// 422 naming the kind, rather than falling through to the plain not-found
// below.
func mapMetricTypeErr(err error) error {
	if refErr, ok := mapRefErr(err); ok {
		return refErr
	}
	if e, ok := mapTypeHeldErr(err); ok {
		return e
	}
	var read *storage.KeyReadByWhenError
	if errors.As(err, &read) {
		return huma.Error409Conflict(read.Error())
	}
	var inUse *storage.CalcOutputInUseError
	if errors.As(err, &inUse) {
		return huma.Error409Conflict(inUse.Error())
	}
	switch {
	case errors.Is(err, storage.ErrMetricTypeNotFound):
		return huma.Error404NotFound("metric type not found")
	case errors.Is(err, storage.ErrMetricTypeExists):
		return huma.Error409Conflict("a metric type with this name already exists")
	case errors.Is(err, storage.ErrMetricTypeOfficial):
		return huma.Error409Conflict("an official metric type is read-only")
	case errors.Is(err, storage.ErrMetricTypeInvalid):
		return huma.Error422UnprocessableEntity(err.Error())
	default:
		return huma.Error500InternalServerError("metric type operation failed")
	}
}
