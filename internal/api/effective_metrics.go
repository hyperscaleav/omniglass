package api

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The effective-metric reads: the metric twin of the per-owner effective
// property lists, one GET per owner kind over the owner-generic
// EffectiveMetrics resolver. Only the read exists on this surface: a metric's
// values are telemetry (the series), not something a detail page sets, so the
// property side's PUT/DELETE have no metric twin here. Each read is gated and
// scope-injected exactly like its property sibling, so an out-of-scope owner is
// a non-disclosing 404.

type effectiveMetricBody struct {
	MetricTypeName     string               `json:"metric_type_name" doc:"The catalog metric name"`
	MetricTypeID       string               `json:"metric_type_id" doc:"The catalog metric's uuid, the stable form of metric_type_name"`
	Label              string               `json:"label,omitempty" doc:"The metric's human label; omitted when unset"`
	DataType           string               `json:"data_type" doc:"The numeric value type, from the metric catalog"`
	Unit               *string              `json:"unit,omitempty" doc:"The display unit of the series (ms, dB, percent), from the metric catalog; omitted when the type names none"`
	Required           bool                 `json:"required" doc:"Whether the contract requires the metric; always false off-contract"`
	IsSampled          bool                 `json:"is_sampled" doc:"True when the series holds an observed or calculated sample"`
	FromContract       bool                 `json:"from_contract" doc:"True when the owner's classifier declares the metric; false for a series landing directly on the owner"`
	DefaultValue       json.RawMessage      `json:"default_value,omitempty" doc:"The contract default; omitted when the contract sets none"`
	SampleValue        json.RawMessage      `json:"sample_value,omitempty" doc:"The series' latest sample; omitted when none has arrived"`
	Value              json.RawMessage      `json:"value,omitempty" doc:"The effective value: the latest sample, or the contract default until one arrives"`
	SourceRule         string               `json:"source_rule,omitempty" required:"false" doc:"The calc rule the latest sample was derived by, by the name it was written under; absent for any other sample"`
	SourceRuleID       string               `json:"source_rule_id,omitempty" required:"false" doc:"That calc rule's uuid, the stable form of source_rule"`
	CalculatedAt       *time.Time           `json:"calculated_at,omitempty" required:"false" doc:"When the calc rule last worked out the shown value (#4268). A calculated value is stored only when it moves, so this advances while the value stands still, about every 25 minutes or sooner; a rule over a closed window (previous month) runs again only when the window rolls over. Absent when no calc rule gives the shown value, and when the rule's last run gave no value"`
	CalculationProblem string               `json:"calculation_problem,omitempty" required:"false" enum:"failing,no_members,stale_input,missing_input,overdue,not_running" doc:"Why the calculated shown value may no longer be true (#4268): its rule's last run failed (failing), the system has no member to read (no_members), an input was not seen for an hour and was left out (stale_input), an input has no value (missing_input), the rule has not run for an hour though it was due (overdue), or the rule is off, unbound or deleted (not_running). Absent when nothing is wrong. The rule's state says which input"`
	Instance           string               `json:"instance" doc:"The instance the shown sample came from: which value of the metric it is (a port, a channel), empty for the owner's own value and when nothing is sampled"`
	Source             string               `json:"source" doc:"Who observed the shown sample (ADR-2877): the endpoint whose task collected it, the sender a push named, or <component>/<endpoint> for a fanned value; empty for a calculated sample and when nothing is sampled"`
	InstanceCount      int                  `json:"instance_count" doc:"How many live instances of the metric hold a sample on this owner (a deleted endpoint's frozen reading, a missing or ended table row are not counted); the shown sample is the newest of them. 0 when nothing live is sampled"`
	MissingCount       int                  `json:"missing_count" doc:"How many of the metric's table rows on this owner are missing: a complete read of their table no longer saw them, and they have not yet ended (ADR-2877). Not counted in instance_count, and never the shown sample"`
	ValueOrigin        *valueOriginBody     `json:"value_origin,omitempty" required:"false" doc:"Where the shown value came from (#2864): the calc rule that derived it, the driver, poll and endpoint that read it, the managing component it was fanned out through, or the contract default standing in; absent when the metric has no value"`
	Instances          []metricInstanceBody `json:"instances,omitempty" required:"false" doc:"Each instance's latest sample with its presence: the live ones newest first, then the missing, then the ended; present when there is more than one or any is not live, so a metric with one live instance carries none"`
	Observers          []observerBody       `json:"observers,omitempty" required:"false" doc:"Each live observer's latest sample of each live instance, newest first (ADR-2877: two endpoints reading one value are two observers of one instance, and the shown sample is the newest of them); present only when some instance has more than one live observer"`
	ObservedAt         *time.Time           `json:"observed_at,omitempty" required:"false" doc:"When the shown value was last observed: the time of the shown sample, since a metric stores every reading. Absent when nothing is sampled, so a contract default standing in carries none"`
}

// observerBody is one live observer's latest reading of one instance of a
// key, a line of a read's observers list.
type observerBody struct {
	Instance    string           `json:"instance" doc:"The instance observed: which value of the key it is, empty for the owner's own value"`
	Source      string           `json:"source" doc:"The observer: the endpoint whose task collected it, the sender a push named, or <component>/<endpoint> for a fanned value"`
	Value       json.RawMessage  `json:"value" doc:"That observer's latest reading of the instance"`
	TS          time.Time        `json:"ts" doc:"When that reading was taken"`
	Endpoint    bool             `json:"endpoint" doc:"True when the source names an endpoint the owner has itself; false for a push sender and a managing component's fanned value"`
	ValueOrigin *valueOriginBody `json:"value_origin,omitempty" required:"false" doc:"Where that observer's reading came from (#2864)"`
}

func toObserverBodies(in []storage.ObserverSample) []observerBody {
	if len(in) == 0 {
		return nil
	}
	out := make([]observerBody, len(in))
	for i, o := range in {
		out[i] = observerBody{Instance: o.Instance, Source: o.Source, Value: o.Value, TS: o.TS, Endpoint: o.Endpoint, ValueOrigin: toValueOriginBody(o.ValueOrigin)}
	}
	return out
}

// metricInstanceBody is one live instance's latest sample of a metric.
type metricInstanceBody struct {
	Instance       string           `json:"instance" doc:"The instance: which value of the metric it is, empty for the owner's own value"`
	Source         string           `json:"source" doc:"Who observed that instance's latest sample: the endpoint that collected it, a push sender, or <component>/<endpoint>"`
	Value          json.RawMessage  `json:"value" doc:"That instance's latest sample"`
	TS             time.Time        `json:"ts" doc:"When that sample was taken"`
	Endpoint       bool             `json:"endpoint" doc:"True when the instance names an endpoint the owner has (a probe key's instance); false for the owner's own value and a value of the key"`
	Presence       string           `json:"presence" enum:"live,missing,ended" doc:"live while the latest complete read of its table saw it (and always for a value that is no table's row), missing once one did not, ended after its table's expiry, an operator's end, or its table no longer read"`
	LastObservedAt *time.Time       `json:"last_observed_at,omitempty" required:"false" doc:"When a complete read of its table last saw the row; absent for a value that is no table's row"`
	MissingSince   *time.Time       `json:"missing_since,omitempty" required:"false" doc:"When the first complete read of its table without the row arrived; absent while it is live and for a value that is no table's row"`
	ValueOrigin    *valueOriginBody `json:"value_origin,omitempty" required:"false" doc:"Where that instance's sample came from (#2864)"`
}

func toEffectiveMetricBody(e *storage.EffectiveMetric) effectiveMetricBody {
	return effectiveMetricBody{
		MetricTypeName:     e.MetricTypeName,
		MetricTypeID:       e.MetricTypeID,
		Label:              e.Label,
		DataType:           e.DataType,
		Unit:               ptrOrNil(e.Unit),
		Required:           e.Required,
		IsSampled:          e.IsSampled,
		FromContract:       e.FromContract,
		DefaultValue:       json.RawMessage(e.DefaultValue),
		SampleValue:        json.RawMessage(e.SampleValue),
		Value:              json.RawMessage(e.Value),
		SourceRule:         e.SourceRule,
		SourceRuleID:       e.SourceRuleID,
		Instance:           e.Instance,
		Source:             e.Source,
		InstanceCount:      e.InstanceCount,
		MissingCount:       e.MissingCount,
		Instances:          toMetricInstanceBodies(e.Instances),
		Observers:          toObserverBodies(e.Observers),
		ValueOrigin:        toValueOriginBody(e.ValueOrigin),
		ObservedAt:         e.ObservedAt,
		CalculatedAt:       e.Calc.At,
		CalculationProblem: e.Calc.Problem,
	}
}

func toMetricInstanceBodies(in []storage.MetricInstanceSample) []metricInstanceBody {
	if len(in) == 0 {
		return nil
	}
	out := make([]metricInstanceBody, len(in))
	for i, s := range in {
		out[i] = metricInstanceBody{Instance: s.Instance, Source: s.Source, Value: s.Value, TS: s.TS, Endpoint: s.Endpoint,
			Presence: s.Presence, LastObservedAt: s.LastObservedAt, MissingSince: s.MissingSince, ValueOrigin: toValueOriginBody(s.ValueOrigin)}
	}
	return out
}

type componentMetricsOutput struct {
	Body struct {
		Component string                `json:"component"`
		Metrics   []effectiveMetricBody `json:"metrics"`
	}
}

type systemMetricsOutput struct {
	Body struct {
		System  string                `json:"system"`
		Metrics []effectiveMetricBody `json:"metrics"`
	}
}

type locationMetricsOutput struct {
	Body struct {
		Location string                `json:"location"`
		Metrics  []effectiveMetricBody `json:"metrics"`
	}
}

// registerEffectiveMetricRoutes wires the three per-owner effective-metric
// reads, each gated by its owner's :read and carrying the matching scope so the
// gateway resolves the owner within it.
func registerEffectiveMetricRoutes(api huma.API, a *authenticator, gw storage.Gateway) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-component-metrics",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/components/{name}/metrics",
		Summary:     "List a component's effective metrics",
		Description: "Every metric the component's product declares, resolved to the newest observed or calculated sample across its live instances (instance names the one shown, instance_count counts them) or the contract default until one arrives (is_sampled marks a live series), plus any metric sampled directly on the component (from_contract false). Gated by component:read; an out-of-scope component is a non-disclosing 404.",
	}, "component", "read"), func(ctx context.Context, in *componentPathInput) (*componentMetricsOutput, error) {
		eff, err := gw.EffectiveMetrics(ctx, "component", in.Name, a.scopeFor(ctx, "component", "read"))
		if err != nil {
			return nil, mapComponentErr(err)
		}
		if err := a.redactOrigins(ctx, gw, metricOriginPtrs(eff)); err != nil {
			return nil, huma.Error500InternalServerError("read value origins")
		}
		out := &componentMetricsOutput{}
		out.Body.Component = in.Name
		out.Body.Metrics = toEffectiveMetricBodies(eff)
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-system-metrics",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/systems/{name}/metrics",
		Summary:     "List a system's effective metrics",
		Description: "Every metric the system's standard declares, resolved to the newest observed or calculated sample across its live instances (instance names the one shown, instance_count counts them) or the contract default until one arrives (is_sampled marks a live series), plus any metric sampled directly on the system (from_contract false). Gated by system:read; an out-of-scope system is a non-disclosing 404.",
	}, "system", "read"), func(ctx context.Context, in *systemPathInput) (*systemMetricsOutput, error) {
		eff, err := gw.EffectiveMetrics(ctx, "system", in.Name, a.scopeFor(ctx, "system", "read"))
		if err != nil {
			return nil, mapSystemErr(err)
		}
		if err := a.redactOrigins(ctx, gw, metricOriginPtrs(eff)); err != nil {
			return nil, huma.Error500InternalServerError("read value origins")
		}
		out := &systemMetricsOutput{}
		out.Body.System = in.Name
		out.Body.Metrics = toEffectiveMetricBodies(eff)
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-location-metrics",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/locations/{name}/metrics",
		Summary:     "List a location's effective metrics",
		Description: "Every metric the location's type declares, resolved to the newest observed or calculated sample across its live instances (instance names the one shown, instance_count counts them) or the contract default until one arrives (is_sampled marks a live series), plus any metric sampled directly on the location (from_contract false). Gated by location:read; an out-of-scope location is a non-disclosing 404.",
	}, "location", "read"), func(ctx context.Context, in *locationPathInput) (*locationMetricsOutput, error) {
		eff, err := gw.EffectiveMetrics(ctx, "location", in.Name, a.scopeFor(ctx, "location", "read"))
		if err != nil {
			return nil, mapLocationErr(err)
		}
		if err := a.redactOrigins(ctx, gw, metricOriginPtrs(eff)); err != nil {
			return nil, huma.Error500InternalServerError("read value origins")
		}
		out := &locationMetricsOutput{}
		out.Body.Location = in.Name
		out.Body.Metrics = toEffectiveMetricBodies(eff)
		return out, nil
	})
}

func toEffectiveMetricBodies(eff []storage.EffectiveMetric) []effectiveMetricBody {
	out := make([]effectiveMetricBody, 0, len(eff))
	for i := range eff {
		out = append(out, toEffectiveMetricBody(&eff[i]))
	}
	return out
}
