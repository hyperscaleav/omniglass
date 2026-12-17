package api

import (
	"context"

	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/valueorigin"
)

// valueOriginBody is where one value came from (#2864): the same block on every
// read that returns a value, generated here from the sample and the driver
// catalog (internal/valueorigin), so the console renders it and never re-derives
// it from a source string. A declared value says declared and a calc rule's
// output names its rule; an observed one names the driver and the poll or
// listener that emit the key, the endpoint that read it, and the observing component it was
// fanned out through when it arrived by an observing component.
type valueOriginBody struct {
	Kind       string          `json:"kind" enum:"declared,default,calculated,polled,listened,collected,pushed,probed,platform,derived,commanded,scheduled,seeded" doc:"How the value came to be: declared (an operator set it), default (the contract's default stands in), calculated (a calc rule), polled (a driver's poll read it), listened (a driver's listener heard it), collected (an endpoint observed it but no function of its driver declares the key), pushed (a sender wrote it to the push API), probed (an outpost's own probe), platform (Omniglass itself), derived (an event rule), commanded (a command caused it), scheduled or seeded (a demo scene wrote it)"`
	Label      string          `json:"label" doc:"The compact line the console shows beside the value, such as: ucc-rooms, poll rooms, observed by Meeting Platform"`
	Summary    string          `json:"summary" doc:"One sentence of what collection did to produce the value, the line the console teaches from"`
	Driver     string          `json:"driver,omitempty" required:"false" doc:"The driver of the endpoint that read it, by name"`
	Polls      []string        `json:"polls,omitempty" required:"false" doc:"Every poll of that driver that emits the key. A sample stamps its observer, not the function that produced it, so more than one means the driver has several functions for the key"`
	Listeners  []string        `json:"listeners,omitempty" required:"false" doc:"Every listener of that driver that emits the key"`
	Endpoint   string          `json:"endpoint,omitempty" required:"false" doc:"The endpoint that observed it: the owner's own, or the observing component's when fanned"`
	ObservedBy *observedByBody `json:"observed_by,omitempty" required:"false" doc:"The service the value came through (ADR-1282, #3739), by its current name and id: the component that reported it for the owner. The id is left out when the caller may not view that component. Absent for a value the owner reported itself"`
	Sender     string          `json:"sender,omitempty" required:"false" doc:"For a pushed value, the name the sender gave itself"`
	Rule       string          `json:"rule,omitempty" required:"false" doc:"For a calculated value its calc rule, for a derived event its event rule, by the name it was written under"`
	RuleID     string          `json:"rule_id,omitempty" required:"false" doc:"That rule's uuid while it exists, the stable form of rule"`
	Restricted bool            `json:"restricted,omitempty" required:"false" doc:"True when the value came through an observing component the caller cannot read: the observing component is named and its driver, endpoint and poll are withheld"`
}

func toValueOriginBody(o valueorigin.Origin) *valueOriginBody {
	if o.Kind == "" {
		return nil
	}
	b := &valueOriginBody{Kind: string(o.Kind), Label: o.Label(), Summary: o.Summary(), Driver: o.Driver, Polls: o.Polls, Listeners: o.Listeners,
		Endpoint: o.Endpoint, Sender: o.Sender, Rule: o.Rule, RuleID: o.RuleID, Restricted: o.Restricted}
	if o.ObservedBy != "" {
		b.ObservedBy = &observedByBody{Name: o.ObservedBy, Label: o.ObservedByLabel, ID: o.ObservedByID}
	}
	return b
}

// redactOrigins restricts every origin that names an observing component the caller cannot
// read (component:read, in scope) to the observing component's name: a source names its
// observing component wherever it shows, so the name stays, and the observing component's driver,
// endpoint and poll are withheld as an observing component's own page is. A component the
// caller can read keeps its id, which the console links (#3739). One scope read for the
// whole response.
func (a *authenticator) redactOrigins(ctx context.Context, gw storage.Gateway, origins []*valueorigin.Origin) error {
	seen := map[string]bool{}
	var ids []string
	for _, o := range origins {
		if o.ObservedByID != "" && !seen[o.ObservedByID] {
			seen[o.ObservedByID] = true
			ids = append(ids, o.ObservedByID)
		}
	}
	var visible map[string]bool
	if len(ids) > 0 {
		var err error
		if visible, err = gw.InScopeIDs(ctx, "component", ids, a.scopeFor(ctx, "component", "read")); err != nil {
			return err
		}
	}
	var labels map[string]string
	if len(ids) > 0 {
		var err error
		if labels, err = gw.EntityLabels(ctx, ids); err != nil {
			return err
		}
	}
	for _, o := range origins {
		if o.ObservedByID != "" {
			o.ObservedByLabel = labels[o.ObservedByID]
		}
		if o.ObservedByID != "" && !visible[o.ObservedByID] {
			*o = o.Restrict()
			o.ObservedByID = ""
		}
	}
	return nil
}

func metricOriginPtrs(ms []storage.EffectiveMetric) []*valueorigin.Origin {
	var out []*valueorigin.Origin
	for i := range ms {
		m := &ms[i]
		out = append(out, &m.ValueOrigin)
		for j := range m.Instances {
			out = append(out, &m.Instances[j].ValueOrigin)
		}
		for j := range m.Observers {
			out = append(out, &m.Observers[j].ValueOrigin)
		}
	}
	return out
}

func propertyOriginPtrs(es []storage.EffectiveProperty) []*valueorigin.Origin {
	var out []*valueorigin.Origin
	for i := range es {
		e := &es[i]
		out = append(out, &e.ValueOrigin)
		if r := e.Reconciliation; r != nil {
			out = append(out, &r.IsOrigin)
			for j := range r.Observers {
				out = append(out, &r.Observers[j].ValueOrigin)
			}
		}
	}
	return out
}

func eventOriginPtrs(es []storage.Event) []*valueorigin.Origin {
	out := make([]*valueorigin.Origin, len(es))
	for i := range es {
		out[i] = &es[i].ValueOrigin
	}
	return out
}

func instanceOriginPtrs(ks []storage.KeyInstances) []*valueorigin.Origin {
	var out []*valueorigin.Origin
	for i := range ks {
		for j := range ks[i].Instances {
			out = append(out, &ks[i].Instances[j].ValueOrigin)
		}
	}
	return out
}
