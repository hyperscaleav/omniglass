package api

import (
	"context"

	"github.com/hyperscaleav/omniglass/internal/relationship"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/valueorigin"
)

// valueOriginBody is where one value came from (#2864): the same block on every
// read that returns a value, generated here from the sample and the driver
// catalog (internal/valueorigin), so the console renders it and never re-derives
// it from a source string. A declared value says declared and a calc rule's
// output names its rule; an observed one names the driver and the poll or
// listener that emit the key, the endpoint that read it, and, when it came
// through a component that manages or schedules the owner, that component and
// the word for how it relates (#3633).
type valueOriginBody struct {
	Kind        string                 `json:"kind" enum:"declared,default,calculated,polled,listened,collected,pushed,probed,platform,derived,commanded,by-hand,scheduled,seeded" doc:"How the value came to be: declared (an operator set it), default (the contract's default stands in), calculated (a calc rule), polled (a driver's poll read it), listened (a driver's listener heard it), collected (an endpoint observed it but no function of its driver declares the key), pushed (a sender wrote it to the push API), probed (an outpost's own probe), platform (Omniglass itself), derived (an event rule), commanded (a command caused it), by-hand (a person did it), scheduled or seeded (a demo scene wrote it)"`
	Label       string                 `json:"label" doc:"The compact line the console shows beside the value, such as: ucc-rooms, poll rooms, managed by Meeting Platform"`
	Summary     string                 `json:"summary" doc:"One sentence of what collection did to produce the value, the line the console teaches from"`
	Driver      string                 `json:"driver,omitempty" required:"false" doc:"The driver of the endpoint that read it, by name"`
	Polls       []string               `json:"polls,omitempty" required:"false" doc:"Every poll of that driver that emits the key. A sample stamps its observer, not the function that produced it, so more than one means the driver has several functions for the key"`
	Listeners   []string               `json:"listeners,omitempty" required:"false" doc:"Every listener of that driver that emits the key"`
	Endpoint    string                 `json:"endpoint,omitempty" required:"false" doc:"The endpoint that observed it: the owner's own, or the managing component's when fanned"`
	ManagedBy   *upstreamComponentBody `json:"managed_by,omitempty" required:"false" doc:"The component that manages the owner, when the value came through that manages relationship (ADR-1282, #3633, #3739), by its current name, label and id. The id is left out when the caller may not read that component. Absent for a value read on the owner's own endpoint, and when scheduled_by is set: one of the two names the component, by the relationship the value came through"`
	ScheduledBy *upstreamComponentBody `json:"scheduled_by,omitempty" required:"false" doc:"The component that schedules the owner, when the value came through that schedules relationship (#3633, #3739), named as managed_by names its component. Absent otherwise"`
	Sender      string                 `json:"sender,omitempty" required:"false" doc:"For a pushed value, the name the sender gave itself"`
	Rule        string                 `json:"rule,omitempty" required:"false" doc:"For a calculated value its calc rule, for a derived event its event rule, by the name it was written under"`
	RuleID      string                 `json:"rule_id,omitempty" required:"false" doc:"That rule's uuid while it exists, the stable form of rule"`
	Restricted  bool                   `json:"restricted,omitempty" required:"false" doc:"True when the value came through a component the caller cannot read: that component is named and its driver, endpoint and poll are withheld"`
}

func toValueOriginBody(o valueorigin.Origin) *valueOriginBody {
	if o.Kind == "" {
		return nil
	}
	b := &valueOriginBody{Kind: string(o.Kind), Label: o.Label(), Summary: o.Summary(), Driver: o.Driver, Polls: o.Polls, Listeners: o.Listeners,
		Endpoint: o.Endpoint, Sender: o.Sender, Rule: o.Rule, RuleID: o.RuleID, Restricted: o.Restricted}
	if o.Upstream != "" {
		ref := &upstreamComponentBody{NameRef: NameRef{Name: o.UpstreamName, Label: o.UpstreamLabel}, ID: o.UpstreamID}
		if ref.Name == "" {
			ref.Name = o.Upstream
		}
		b.ManagedBy, b.ScheduledBy = upstreamFields(ref, o.Through)
	}
	return b
}

// upstreamFields puts the component a row came through in the field its
// relationship says, as the console's words do (#3633, #3739): scheduled_by
// for a schedules relationship, managed_by for any other, the word a
// component related by before schedules routed values. A nil ref fills
// neither.
func upstreamFields(ref *upstreamComponentBody, through string) (managed, scheduled *upstreamComponentBody) {
	if ref == nil {
		return nil, nil
	}
	if through == relationship.TypeSchedules {
		return nil, ref
	}
	return ref, nil
}

// redactOrigins restricts every origin that names an upstream component the
// caller cannot read (component:read, in scope) to that component's name: a
// source names it wherever it shows, so the name stays, and its driver,
// endpoint and poll are withheld as its own page is. A component the caller
// can read keeps its id, which the console links (#3739). One scope read for
// the whole response.
func (a *authenticator) redactOrigins(ctx context.Context, gw storage.Gateway, origins []*valueorigin.Origin) error {
	seen := map[string]bool{}
	var ids []string
	for _, o := range origins {
		if o.UpstreamID != "" && !seen[o.UpstreamID] {
			seen[o.UpstreamID] = true
			ids = append(ids, o.UpstreamID)
		}
	}
	var visible map[string]bool
	if len(ids) > 0 {
		var err error
		if visible, err = gw.InScopeIDs(ctx, "component", ids, a.scopeFor(ctx, "component", "read")); err != nil {
			return err
		}
	}
	for _, o := range origins {
		if o.UpstreamID != "" && !visible[o.UpstreamID] {
			*o = o.Restrict()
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
			if r.Whole != nil {
				out = append(out, &r.Whole.Origin)
			}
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
