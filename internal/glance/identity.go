package glance

import (
	"cmp"
	"encoding/json"
	"slices"

	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/valueorigin"
)

// Identifier is one value that says which component this is (#4039).
type Identifier struct {
	Key, Lane, Label, Unit string
	Value                  json.RawMessage
	Origin                 valueorigin.Origin
	// Reported is what the component reports when someone typed another value;
	// nil when the two agree, and when nothing was typed.
	Reported       json.RawMessage
	ReportedOrigin valueorigin.Origin
}

// standIn is what identifies a component when no driver's list gives it a
// value: a component with no driver still has a label on its back.
var standIn = []string{"serial-number", "mac-address"}

// Identify is what identifies a component, in the order its drivers list it
// (valueorigin.Lookup.IdentityPlace), each key once and only with a value. When
// that is nothing, it is its serial number and MAC address. Never nil.
func Identify(props []storage.EffectiveProperty, metrics []storage.EffectiveMetric) []Identifier {
	type placed struct {
		Identifier
		at valueorigin.IdentityPlace
	}
	var listed []placed
	standing := make([]*Identifier, len(standIn))
	for i := range props {
		id, ok := propertyIdentifier(&props[i])
		if !ok {
			continue
		}
		if props[i].Identity.Listed() {
			listed = append(listed, placed{id, props[i].Identity})
		}
		if at := slices.Index(standIn, id.Key); at >= 0 {
			standing[at] = &id
		}
	}
	for i := range metrics {
		if id, ok := metricIdentifier(&metrics[i]); ok && metrics[i].Identity.Listed() {
			listed = append(listed, placed{id, metrics[i].Identity})
		}
	}
	slices.SortStableFunc(listed, func(a, b placed) int { return cmp.Or(a.at.Compare(b.at), cmp.Compare(a.Key, b.Key)) })
	out := make([]Identifier, 0, max(len(listed), len(standIn)))
	for _, l := range listed {
		out = append(out, l.Identifier)
	}
	if len(out) == 0 {
		for _, id := range standing {
			if id != nil {
				out = append(out, *id)
			}
		}
	}
	return out
}

// propertyIdentifier reads a property as an identifier: what someone typed
// (with what is reported beside it when that differs), else what a calc rule
// made, else what is reported. A contract default is the same on every
// component of a product, so it is none.
func propertyIdentifier(p *storage.EffectiveProperty) (Identifier, bool) {
	id := Identifier{Key: p.PropertyTypeName, Lane: "property", Label: p.Label}
	var reported *storage.WholeReading
	if p.Reconciliation != nil {
		reported = p.Reconciliation.Whole
	}
	switch {
	case p.IsSet || p.SourceRuleID != "":
		id.Value, id.Origin = p.Value, p.ValueOrigin
		if p.IsSet && reported != nil && reported.Drift {
			id.Reported, id.ReportedOrigin = reported.Value, reported.Origin
		}
	case reported != nil:
		id.Value, id.Origin = reported.Value, reported.Origin
	}
	return id, says(id.Value)
}

// metricIdentifier reads a metric as an identifier: its own sample, or its only
// instance's.
func metricIdentifier(m *storage.EffectiveMetric) (Identifier, bool) {
	id := Identifier{Key: m.MetricTypeName, Lane: "metric", Label: m.Label, Unit: m.Unit}
	if !m.IsSampled {
		return id, false
	}
	id.Value, id.Origin = m.Value, m.ValueOrigin
	if m.InstanceCount > 1 && m.Instance != "" {
		i := slices.IndexFunc(m.Instances, func(s storage.MetricInstanceSample) bool { return s.Instance == "" })
		if i < 0 {
			return id, false
		}
		id.Value, id.Origin = m.Instances[i].Value, m.Instances[i].ValueOrigin
	}
	return id, says(id.Value)
}

// says is whether a value holds anything to read.
func says(v json.RawMessage) bool {
	return len(v) > 0 && string(v) != "null" && string(v) != `""`
}
