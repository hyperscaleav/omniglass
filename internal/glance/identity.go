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

// Identify is what identifies a component, in the order its drivers list it, or
// the default when none does (valueorigin.Lookup.IdentityPlace): each key once,
// only with a value, and a stand-in only when the key it stands in for has none.
// Never nil.
func Identify(props []storage.EffectiveProperty, metrics []storage.EffectiveMetric) []Identifier {
	type placed struct {
		Identifier
		at valueorigin.IdentityPlace
	}
	var listed []placed
	has := map[string]bool{}
	add := func(id Identifier, ok bool, at valueorigin.IdentityPlace) {
		if ok && at.Listed() {
			listed, has[id.Key] = append(listed, placed{id, at}), true
		}
	}
	for i := range props {
		id, ok := propertyIdentifier(&props[i])
		add(id, ok, props[i].Identity)
	}
	for i := range metrics {
		id, ok := metricIdentifier(&metrics[i])
		add(id, ok, metrics[i].Identity)
	}
	slices.SortStableFunc(listed, func(a, b placed) int { return cmp.Or(a.at.Compare(b.at), cmp.Compare(a.Key, b.Key)) })
	out := make([]Identifier, 0, len(listed))
	for _, l := range listed {
		if !has[l.at.InsteadOf] {
			out = append(out, l.Identifier)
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
