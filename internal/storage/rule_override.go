package storage

// The override merge both rule tiers share (#3224, #3252, #3253): a rule
// applies where a binding reaches, and each binding reaching an owner may
// override some of the rule's fields there. The bindings are read most
// specific first (a component's own before its product's, a system's own
// before its standard's); each field takes the most specific value set,
// else the rule's own, and names where it came from.

// EffectiveField says where one field of an effective rule came from: the
// rule itself (From "rule", BindingID ""), or the binding at From (a
// component, product or transport; a system or standard) that overrides it.
type EffectiveField struct {
	From      string
	BindingID string
}

// HereBinding is the binding at the point an effective read is made at (the
// product, component, standard or system read), when the rule has one there
// (#3257): the one a console writes an override to, found by its id, never by
// a point name another placement may share.
type HereBinding struct {
	ID       string
	Official bool
}

// boundLevel is one binding reaching an owner as the merge reads it: the
// point it binds at, its id, and which overridable fields it sets.
type boundLevel struct {
	level, bindingID string
	sets             map[string]bool
}

// overrideValue is the most specific value set among overrides (most
// specific first, nil for a level that sets none), else own.
func overrideValue[T any](own T, overrides ...*T) T {
	for _, v := range overrides {
		if v != nil {
			return *v
		}
	}
	return own
}

// boundOn is whether a rule evaluates where levels bind it: some level binds
// it, the rule's own enabled (its global switch) is on, and the most
// specific enabled override set, if any, is true. enabled is each level's
// override, most specific first.
func boundOn(bound, ruleEnabled bool, enabled ...*bool) bool {
	return bound && ruleEnabled && overrideValue(true, enabled...)
}

// fieldProvenance names each of fields' source at levels (most specific
// first, a nil level skipped): the first level that sets it, else the rule.
func fieldProvenance(fields []string, levels []*boundLevel) map[string]EffectiveField {
	out := make(map[string]EffectiveField, len(fields))
	for _, f := range fields {
		out[f] = EffectiveField{From: "rule"}
		for _, l := range levels {
			if l != nil && l.sets[f] {
				out[f] = EffectiveField{From: l.level, BindingID: l.bindingID}
				break
			}
		}
	}
	return out
}

// overrideFields are the fields a binding may override, at either tier.
var overrideFields = []string{"enabled", "severity", "fire_criteria", "clear_criteria", "fire_sustain", "clear_sustain"}
