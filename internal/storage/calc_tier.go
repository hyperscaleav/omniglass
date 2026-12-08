package storage

import (
	"fmt"

	"github.com/hyperscaleav/omniglass/internal/rules"
)

// Calc rules are two catalogs split by the tier they evaluate (#3224, #3256),
// as event rules are: component_calc_rule computes per component, over its
// own keys, and system_calc_rule per system, over its slot-bound members and
// its own series. The two have the same shape, satellite for satellite, so
// one code path serves both: calcTier names a tier's tables, and every
// statement over a tier is written once and said for the tier at hand.

// calcTier is one tier's tables: the catalog, its inputs, pending marks, last
// outcomes and kept fold hours, its bindings, its variable read index and its
// in-effect function, and the binding table's two points (the broad one, a
// product or standard, then the narrow one, a component or system).
type calcTier struct {
	kind                                        string
	rule, input, pending, state, foldHour       string
	binding, varRead, inEffect                  string
	broadPoint, narrowPoint, broadCol, ownerCol string
	ownerTable                                  scopeTable
}

var (
	componentCalc = calcTier{kind: rules.OwnerComponent,
		rule: "component_calc_rule", input: "component_calc_rule_input", pending: "component_calc_rule_pending",
		state: "component_calc_rule_state", foldHour: "component_calc_rule_fold_hour", binding: "component_calc_rule_binding",
		varRead: "component_calc_rule_variable_read", inEffect: "component_calc_rule_in_effect()",
		broadPoint: bindProduct, narrowPoint: bindComponent, broadCol: "product_id", ownerCol: "component_id", ownerTable: componentTable}
	systemCalc = calcTier{kind: rules.OwnerSystem,
		rule: "system_calc_rule", input: "system_calc_rule_input", pending: "system_calc_rule_pending",
		state: "system_calc_rule_state", foldHour: "system_calc_rule_fold_hour", binding: "system_calc_rule_binding",
		varRead: "system_calc_rule_variable_read", inEffect: "system_calc_rule_in_effect()",
		broadPoint: bindStandard, narrowPoint: bindSystem, broadCol: "standard_id", ownerCol: "system_id", ownerTable: systemTable}
	calcTiers = []calcTier{componentCalc, systemCalc}
)

// calcTierOf is the tier of an owner kind; anything but system is the
// component tier's, which the gateway refuses before it reaches here
// (checkCalcKind).
func calcTierOf(kind string) calcTier {
	if kind == rules.OwnerSystem {
		return systemCalc
	}
	return componentCalc
}

// checkCalcKind refuses an owner kind that names no tier.
func checkCalcKind(kind string) error {
	if kind != rules.OwnerComponent && kind != rules.OwnerSystem {
		return invalidCalc("owner_kind", "a calc rule derives for a component or a system, not %q", kind)
	}
	return nil
}

// keyedMarks is whether the tier's pending marks carry their evaluation key in a
// column (#3322): the component tier's, whose key is a primary-membership or
// location join, so a replica's claim can search the key by index. The system
// tier's mark is keyed by its own system id, which needs no join.
func (t calcTier) keyedMarks() bool { return t.kind == rules.OwnerComponent }

// markKey is the column and value a statement that makes a mark of owner (an
// SQL expression of the owner's id) appends to its insert list, ", eval_key"
// and the evaluation key evalKeySQL says for it; empty for a tier whose marks
// carry none. Every statement that inserts a pending mark says it, so a mark
// is never made without its key (the column is NOT NULL).
func (t calcTier) markKey(owner string) (col, val string) {
	if !t.keyedMarks() {
		return "", ""
	}
	return ", eval_key", ", " + evalKeySQL("'"+t.kind+"'", owner, "null::uuid", "null::uuid")
}

// pendingKeySQL is the evaluation key of a mark of the tier's pending table,
// named by table or alias: the mark's own column where it carries one,
// else calcEvalKeySQL.
func pendingKeySQL(t calcTier, table string) string {
	if t.keyedMarks() {
		return table + ".eval_key"
	}
	return calcEvalKeySQL(t, table)
}

// ownerBroadSQL is the owner row's broad point column, the one a broad
// binding reaches it through: a component's product, a system's standard.
func (t calcTier) ownerBroadSQL(owner string) string {
	return owner + "." + t.broadCol
}

// boundSQL is the predicate that some binding of the rule rule (an SQL
// expression) reaches the owner row owner (an alias of the tier's owner
// table): its own binding, or one on its product or standard. Whether the
// rule evaluates there (the rule's enabled and the bindings' overrides) is
// the merge's to say (effectiveCalc); this is reach alone, which a mark is
// made by and a serve settles.
func (t calcTier) boundSQL(rule, owner string) string {
	return fmt.Sprintf(`exists (select 1 from %s b where b.rule_id = %s and (b.%s = %s.id or b.%s = %s))`,
		t.binding, rule, t.ownerCol, owner, t.broadCol, t.ownerBroadSQL(owner))
}

// allCalcRulesSQL is both catalogs as one row set, each row with its owner
// kind: what a read across the tiers (the key graph, a key's writer, a type's
// delete) reads.
const allCalcRulesSQL = `(select id, name, label, enabled, output_lane, output_property_type_id, output_metric_type_id, 'component'::text as owner_kind
		from component_calc_rule
	union all select id, name, label, enabled, output_lane, output_property_type_id, output_metric_type_id, 'system'::text
		from system_calc_rule)`

// allCalcInputsSQL is both tiers' inputs as one row set.
const allCalcInputsSQL = `(select rule_id, position, lane, property_type_id, metric_type_id, fold from component_calc_rule_input
	union all select rule_id, position, lane, property_type_id, metric_type_id, fold from system_calc_rule_input)`

// allCalcFoldHoursSQL is both tiers' kept fold hours as one row set, the
// columns a fold generation's prune reads.
const allCalcFoldHoursSQL = `(select rule_id, position, owner_id, hour, span_hours from component_calc_rule_fold_hour
	union all select rule_id, position, owner_id, hour, span_hours from system_calc_rule_fold_hour)`
