package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/hyperscaleav/omniglass/internal/glance"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// At a glance (#3069): an owner's values worth seeing first, as one view read
// per owner. A value is here when the driver that produced it stars its key,
// worked out on the server from the value's provenance (glance.Select), so
// the console never reads the endpoint list or the driver catalog to decide,
// and a managing component's star shows on the owner it fanned the value out to.
//
// A component's glance also says which component it is (#4039): the values its
// drivers list as identity, off the same reads, so the first lines of its page
// cost no request of their own.

type glanceKeyBody struct {
	Key          string `json:"key" doc:"The starred key"`
	Lane         string `json:"lane" enum:"metric,property" doc:"The lane the key's rows are on"`
	EverySeconds int    `json:"every_seconds" doc:"How often the producing driver polls the key, in seconds (its fastest poll that emits it); 0 when no scheduled poll does. A value is read as stale against it"`
}

type GlanceFields struct {
	Keys       []glanceKeyBody         `json:"keys" doc:"The starred keys the owner holds: ordered by the producing driver's name, then its star order, each key once"`
	Properties []effectivePropertyBody `json:"properties" doc:"The owner's property rows for the starred keys, as its properties read answers them"`
	Metrics    []effectiveMetricBody   `json:"metrics" doc:"The owner's metric rows for the starred keys, as its metrics read answers them"`
	Instances  []keyInstancesBody      `json:"instances" doc:"A component's instance rows for the starred keys read from a table or declared with static instances, as its instances read answers them; empty on a system"`
}

type componentGlanceBody struct {
	Component string `json:"component"`
	GlanceFields
	Identity []identityValueBody `json:"identity" doc:"The values that say which component this is (#4039), in the order the first lines of its page read them: the keys its own drivers list as identity, then the keys the drivers of the components that report on it list, each key once and only with a value. When none of its own drivers lists any, or it has no driver, the default comes first: its serial number, then its hostname, or its IP address when it has no hostname"`
}

// identityValueBody is one value that says which component this is.
type identityValueBody struct {
	Key            string           `json:"key" doc:"The key, such as serial-number"`
	Lane           string           `json:"lane" enum:"metric,property" doc:"The lane the key is on"`
	Label          string           `json:"label,omitempty" required:"false" doc:"The key's label, when its type has one"`
	Unit           string           `json:"unit,omitempty" required:"false" doc:"A metric's display unit"`
	Value          json.RawMessage  `json:"value" doc:"The value: what someone typed, else what is reported"`
	ValueOrigin    *valueOriginBody `json:"value_origin,omitempty" required:"false" doc:"Where the value came from, and the component it came through when that was another one"`
	Reported       json.RawMessage  `json:"reported,omitempty" required:"false" doc:"What is reported, when someone typed a different value"`
	ReportedOrigin *valueOriginBody `json:"reported_origin,omitempty" required:"false" doc:"Where the reported value came from"`
}

func toIdentityBodies(ids []glance.Identifier) []identityValueBody {
	out := make([]identityValueBody, 0, len(ids))
	for _, i := range ids {
		b := identityValueBody{Key: i.Key, Lane: i.Lane, Label: i.Label, Unit: i.Unit, Value: i.Value, ValueOrigin: toValueOriginBody(i.Origin)}
		if i.Reported != nil {
			b.Reported, b.ReportedOrigin = i.Reported, toValueOriginBody(i.ReportedOrigin)
		}
		out = append(out, b)
	}
	return out
}

type glanceMemberBody struct {
	Component string `json:"component" doc:"The member's name"`
	ID        string `json:"id" doc:"The member's uuid"`
	GlanceFields
}

type systemGlanceBody struct {
	System string `json:"system"`
	GlanceFields
	Members []glanceMemberBody `json:"members" doc:"Each member the caller's component:read admits that holds a starred value, by name; a member with none is left out"`
}

type componentGlanceOutput struct{ Body componentGlanceBody }

type systemGlanceOutput struct{ Body systemGlanceBody }

func toGlanceKeyBodies(ks []glance.Key) []glanceKeyBody {
	out := make([]glanceKeyBody, 0, len(ks))
	for _, k := range ks {
		out = append(out, glanceKeyBody{Key: k.Key, Lane: k.Lane, EverySeconds: int(k.Every.Seconds())})
	}
	return out
}

// glanceOf reads one owner's glance: its effective reads (and a component's
// instances), the starred subset and what identifies a component (nothing on a
// system), its origins redacted for the caller. A scope miss is the reads' own
// error, for the caller to map.
func (a *authenticator) glanceOf(ctx context.Context, gw storage.Gateway, kind, ref, readKind string) (GlanceFields, []glance.Identifier, error) {
	sc := a.scopeFor(ctx, readKind, "read")
	props, err := gw.EffectiveProperties(ctx, kind, ref, sc)
	if err != nil {
		return GlanceFields{}, nil, err
	}
	metrics, err := gw.EffectiveMetrics(ctx, kind, ref, sc)
	if err != nil {
		return GlanceFields{}, nil, err
	}
	// A table's keys are also the owner's metric and property rows, so an
	// owner with nothing starred there has no starred instance either, and
	// its instance read is skipped.
	var instances []storage.KeyInstances
	if kind == "component" && len(glance.Select(props, metrics, nil).Keys) > 0 {
		if instances, err = gw.ComponentInstances(ctx, ref, "", sc); err != nil {
			return GlanceFields{}, nil, err
		}
	}
	// Redacted first, so the picker sees only what the caller may: a
	// managing component outside their scope orders by its name and lends no cadence.
	origins := append(append(propertyOriginPtrs(props), metricOriginPtrs(metrics)...), instanceOriginPtrs(instances)...)
	if err := a.redactOrigins(ctx, gw, origins); err != nil {
		return GlanceFields{}, nil, errRedact
	}
	g := glance.Select(props, metrics, instances)
	b := GlanceFields{Keys: toGlanceKeyBodies(g.Keys), Properties: make([]effectivePropertyBody, 0, len(g.Properties)), Metrics: toEffectiveMetricBodies(g.Metrics), Instances: toKeyInstancesBodies(g.Instances)}
	for i := range g.Properties {
		b.Properties = append(b.Properties, toEffectivePropertyBody(&g.Properties[i]))
	}
	if b.Instances == nil {
		b.Instances = []keyInstancesBody{}
	}
	if kind != "component" {
		return b, nil, nil
	}
	return b, glance.Identify(props, metrics), nil
}

var errRedact = errors.New("read value origins")

// registerGlanceViewRoutes wires the two At a glance reads.
func registerGlanceViewRoutes(api huma.API, a *authenticator, gw storage.Gateway, log *slog.Logger) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "get-component-glance-view",
		Method:      http.MethodGet,
		Path:        "/views/components/{name}/glance",
		Summary:     "Read a component's values worth seeing first, and which component it is",
		Description: "The component's At a glance: every key some value of which the driver that produced it stars (its own endpoints' drivers, and a managing component's driver for a value it fanned out here), ordered by that driver's name then its star order, with the component's property, metric and instance rows for those keys exactly as its properties, metrics and instances reads answer them. Beside them, identity is the values that say which component this is, chosen by the same drivers, each with its value and where it came from. Starring is worked out from each value's stored provenance, so the caller needs no driver:read. Gated by component:read; an out-of-scope component is a non-disclosing 404.",
	}, "component", "read"), func(ctx context.Context, in *componentPathInput) (*componentGlanceOutput, error) {
		b, identity, err := a.glanceOf(ctx, gw, "component", in.Name, "component")
		if errors.Is(err, errRedact) {
			return nil, huma.Error500InternalServerError("read value origins")
		}
		if err != nil {
			return nil, mapComponentErr(err)
		}
		out := &componentGlanceOutput{}
		out.Body.Component = in.Name
		out.Body.GlanceFields = b
		out.Body.Identity = toIdentityBodies(identity)
		return out, nil
	})
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "get-system-glance-view",
		Method:      http.MethodGet,
		Path:        "/views/systems/{name}/glance",
		Summary:     "Read a system's values worth seeing first, and each member's",
		Description: "The system's At a glance: its own starred values (a value a managing component's driver stars and fanned out to the system, a system's call state say) and, for each member the caller's component:read admits, that member's, each as the component glance view answers it. A member holding no starred value is left out. Gated by system:read; an out-of-scope system is a non-disclosing 404.",
	}, "system", "read"), func(ctx context.Context, in *systemPathInput) (*systemGlanceOutput, error) {
		own, _, err := a.glanceOf(ctx, gw, "system", in.Name, "system")
		if errors.Is(err, errRedact) {
			return nil, huma.Error500InternalServerError("read value origins")
		}
		if err != nil {
			return nil, mapSystemErr(err)
		}
		ms, err := gw.ListMembers(ctx, in.Name, a.scopeFor(ctx, "system", "read"), a.scopeFor(ctx, "component", "read"))
		if err != nil {
			return nil, mapMemberErr(err)
		}
		out := &systemGlanceOutput{}
		out.Body.System = in.Name
		out.Body.GlanceFields = own
		out.Body.Members = []glanceMemberBody{}
		for _, m := range ms {
			if m.ComponentUUID == "" {
				continue // a member the caller cannot open shows none of its values
			}
			b, _, err := a.glanceOf(ctx, gw, "component", m.ComponentUUID, "component")
			if errors.Is(err, storage.ErrComponentNotFound) {
				continue // left the system, or the caller's scope, since the list
			}
			if err != nil {
				log.ErrorContext(ctx, "read member glance", "member", m.ComponentID, "error", err)
				return nil, huma.Error500InternalServerError("read member glance")
			}
			if len(b.Keys) == 0 {
				continue
			}
			out.Body.Members = append(out.Body.Members, glanceMemberBody{Component: m.ComponentID, ID: m.ComponentUUID, GlanceFields: b})
		}
		return out, nil
	})
}
