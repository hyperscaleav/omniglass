package storage

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/hyperscaleav/omniglass/internal/rules"
)

// The points a component event rule is bound at (#3252, #3254): a component,
// a product (every component of it), or a transport (every endpoint of it, an
// official rule only).
const (
	bindComponent = "component"
	bindProduct   = "product"
	bindTransport = "transport"
)

// bindingRow is one binding as the evaluator merges it: its point, and each
// override (nil inherits). Endpoints, on a transport binding read for one
// component, names that component's endpoints on the transport: the
// instances it reaches (an endpoint is named by its transport, ADR-1133, and
// a probe sample's instance is its endpoint's name).
type bindingRow struct {
	ID        string          `json:"id"`
	Rule      string          `json:"rule"`
	Level     string          `json:"level"`
	Transport string          `json:"transport"`
	Endpoints []string        `json:"endpoints"`
	AtUs      int64           `json:"at_us"`
	Enabled   *bool           `json:"enabled"`
	Severity  *string         `json:"severity"`
	Fire      *rules.Criteria `json:"fire"`
	Clear     *rules.Criteria `json:"clear"`
	FireUs    *int64          `json:"fire_us"`
	ClearUs   *int64          `json:"clear_us"`
	Official  bool            `json:"official"`
}

// bindingJSONSQL is one binding row (aliased b) as bindingRow's JSON, its
// endpoints those of the component comp (an SQL expression) on its transport.
func bindingJSONSQL(comp string) string {
	return `jsonb_build_object('id', b.id, 'rule', b.rule_id,
		'level', case when b.component_id is not null then 'component' when b.product_id is not null then 'product' else 'transport' end,
		'transport', b.transport,
		'endpoints', case when b.transport is null then '[]'::jsonb
			else coalesce((select jsonb_agg(ep.name order by ep.name) from endpoint ep where ep.component = ` + comp + ` and ep.transport = b.transport), '[]'::jsonb) end,
		'at_us', (extract(epoch from b.updated_at) * 1000000)::bigint,
		'enabled', b.enabled, 'severity', b.severity, 'fire', b.fire_criteria, 'clear', b.clear_criteria,
		'fire_us', (extract(epoch from b.fire_sustain) * 1000000)::bigint,
		'clear_us', (extract(epoch from b.clear_sustain) * 1000000)::bigint,
		'official', b.official)`
}

// componentBindingsSQL is every binding reaching the component comp, of rule
// when rule is set ("" for every rule), as one JSON array of bindingRow.
func componentBindingsSQL(comp, rule string) string {
	return componentBindingsOnSQL(comp, `(select cc.product_id from component cc where cc.id = `+comp+`)`, rule)
}

// componentBindingsOnSQL is componentBindingsSQL as the component would read
// on the product product (an SQL expression): what reached it on a product it
// has just left.
func componentBindingsOnSQL(comp, product, rule string) string {
	ofRule := ""
	if rule != "" {
		ofRule = `b.rule_id = ` + rule + ` and `
	}
	return `(select coalesce(jsonb_agg(` + bindingJSONSQL(comp) + ` order by b.id), '[]'::jsonb)
		from component_event_rule_binding b where ` + ofRule + `(b.component_id = ` + comp + ` or b.product_id = ` + product + `
		or b.transport in (select ep.transport from endpoint ep where ep.component = ` + comp + `)))`
}

// decodeBindings reads componentBindingsSQL's array.
func decodeBindings(raw []byte) ([]bindingRow, error) {
	var out []bindingRow
	if len(raw) == 0 {
		return nil, nil
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("storage: decode rule bindings: %w", err)
	}
	return out, nil
}

// levelsFor picks, from the bindings reaching one component, those binding r
// on a sample of instance, most specific first: the component's own, its
// product's, then the transport of the endpoint the instance names (an
// official rule's only). A missing level is nil.
func levelsFor(rows []bindingRow, r EventRule, instance string) []*bindingRow {
	var comp, prod, tr *bindingRow
	for i := range rows {
		b := &rows[i]
		if b.Rule != r.ID {
			continue
		}
		switch b.Level {
		case bindComponent:
			comp = b
		case bindProduct:
			prod = b
		case bindTransport:
			if r.Official && instance != "" && slices.Contains(b.Endpoints, instance) {
				tr = b
			}
		}
	}
	return []*bindingRow{comp, prod, tr}
}

// effectiveRule is r as its bindings at levels make it (most specific first):
// each override merges field by field, the most specific set one winning,
// else the rule's own. on is whether the rule evaluates there at all: some
// level binds it, the rule is enabled (its global switch), and the most
// specific enabled override set, if any, is true. The copy's criteria name
// the bindings they came from, so they compile once per binding version
// (ruleJudges).
func effectiveRule(r EventRule, levels []*bindingRow) (EventRule, bool) {
	e := r
	bound := false
	var enabled *bool
	var fireFrom, clearFrom string
	for i := len(levels) - 1; i >= 0; i-- {
		b := levels[i]
		if b == nil {
			continue
		}
		bound = true
		if b.Enabled != nil {
			enabled = b.Enabled
		}
		if b.Severity != nil {
			e.Severity = *b.Severity
		}
		if b.Fire != nil {
			e.FireCriteria = *b.Fire
			fireFrom = b.source()
		}
		if b.Clear != nil {
			c := *b.Clear
			e.ClearCriteria = &c
			clearFrom = b.source()
		}
		if b.FireUs != nil {
			e.FireSustain = time.Duration(*b.FireUs) * time.Microsecond
		}
		if b.ClearUs != nil {
			e.ClearSustain = time.Duration(*b.ClearUs) * time.Microsecond
		}
	}
	if fireFrom != "" || clearFrom != "" {
		e.criteriaFrom = fireFrom + "|" + clearFrom
	}
	on := bound && r.Enabled && (enabled == nil || *enabled)
	e.Enabled = on
	return e, on
}

// source names a binding's version: its id and when it was last written.
func (b *bindingRow) source() string { return b.ID + "@" + strconv.FormatInt(b.AtUs, 10) }

// boundRuleIDs is the rules any of rows bind, sorted, each once.
func boundRuleIDs(rows []bindingRow) []string {
	var ids []string
	for _, b := range rows {
		ids = append(ids, b.Rule)
	}
	slices.Sort(ids)
	return slices.Compact(ids)
}

// sameBindings reports whether two reads of the bindings reaching a
// component say the same of rule.
func sameBindings(a, b []bindingRow, rule string) bool {
	pick := func(rows []bindingRow) []bindingRow {
		var out []bindingRow
		for _, r := range rows {
			if r.Rule == rule {
				out = append(out, r)
			}
		}
		return out
	}
	return sameRuleJSON(pick(a), pick(b))
}
