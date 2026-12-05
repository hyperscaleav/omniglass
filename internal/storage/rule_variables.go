package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
)

// Rule criteria read cascaded variables (#3224, #3255): var["<name>"],
// resolved for the owner being evaluated (a component down its cascade for a
// component event rule, a system down its for a system event rule). The
// gateway's part:
//
//   - At save, each criteria's variables are checked against the variable
//     catalog (a name some variable row holds, every row of it a number) and
//     recorded in the read index (<rule table>_variable_read), the rule's own
//     with binding_id null and a binding's overriding criteria with its id.
//   - At evaluation, an owner's number variables are resolved once per batch
//     (a component) or per evaluation (a system), only for a rule that reads
//     any; the compiled criteria stay cached per rule version, the values
//     being the program's input.
//   - A variable write (create, value change, delete) evaluates again, in its
//     own transaction, the owners under the row's level whose rules read the
//     name: a component's newest samples primed for each such rule, a system
//     marked due. A delete that would leave a rule reading a name no row
//     holds, and a row of a type a rule cannot read, are refused naming the
//     rules (ErrVariableInUse).
//
// Locks. A variable name has a lock of its own (variableNameLockKey), the
// outermost of every path here: a variable write takes it first, then its
// row, then the event rule rows reading it FOR UPDATE in id order, then the
// series and health locks a prime takes, then the system due marks last (the
// order a sample write takes them in, newRuleEvaluator and
// evaluateSystemRules). A rule or binding write whose criteria read a name
// takes its lock before any row or rule lock of its own, so the catalog check
// and the read rows it writes are never raced by a write of that variable.

// Variable read sentinels.
var (
	// ErrVariableInUse is a variable write that would leave a rule reading
	// what no longer resolves: the last row of a name a rule reads, or a row
	// of a type a rule cannot read under it. It wraps a message naming the
	// rules.
	ErrVariableInUse = errors.New("storage: rules read the variable")
	// ErrCriteriaVariableForbidden is criteria reading a variable written by
	// a caller whose variable read does not cover every owner they evaluate
	// on: writing them would read the variable's value back through the
	// rule's outcome.
	ErrCriteriaVariableForbidden = errors.New("storage: criteria reading a variable need variable read over every owner they evaluate on")
)

// numberValueTypes are the variable types criteria read: var binds numbers.
var numberValueTypes = []string{"int", "float"}

// variableNameLockKey is a variable name's lock (the head of the order above).
func variableNameLockKey(name string) string { return "variable-name:" + name }

// lockVariableNames takes the lock of every variable sources read, in name
// order, each once. A source that does not parse locks nothing; its compile
// refuses it after.
func lockVariableNames(ctx context.Context, tx pgx.Tx, sources ...string) error {
	var names []string
	for _, s := range sources {
		reads, _ := rules.VariableReads("", s)
		for _, r := range reads {
			names = append(names, r.Name)
		}
	}
	slices.Sort(names)
	for _, n := range slices.Compact(names) {
		if err := lockAdvisory(ctx, tx, variableNameLockKey(n)); err != nil {
			return err
		}
	}
	return nil
}

// criteriaSources is the expression text of criteria, a nil or short form
// reading nothing: what lockVariableNames parses.
func criteriaSources(cs ...*rules.Criteria) []string {
	var out []string
	for _, c := range cs {
		if c != nil {
			out = append(out, c.Expr)
		}
	}
	return out
}

// checkCriteriaVariables refuses the first read of a variable the catalog
// does not hold, or holds as anything but a number, at its line and column:
// a *rules.CriteriaError the caller wraps in its sentinel.
func checkCriteriaVariables(ctx context.Context, q querier, reads []rules.VariableRead) error {
	if len(reads) == 0 {
		return nil
	}
	names := make([]string, 0, len(reads))
	for _, r := range reads {
		names = append(names, r.Name)
	}
	rows, err := q.Query(ctx, `select name, string_agg(distinct value_type, ', ' order by value_type) filter (where value_type <> all($2::text[]))
		from variable where name = any($1::text[]) group by name`, names, numberValueTypes)
	if err != nil {
		return fmt.Errorf("storage: check criteria variables: %w", err)
	}
	other := map[string]*string{}
	for rows.Next() {
		var n string
		var types *string
		if err := rows.Scan(&n, &types); err != nil {
			rows.Close()
			return err
		}
		other[n] = types
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, r := range reads {
		types, ok := other[r.Name]
		switch {
		case !ok:
			return rules.VariableFault(r, "variable %q does not exist: create it (at the platform, or where it applies) before a rule reads it", r.Name)
		case types != nil:
			return rules.VariableFault(r, "variable %q holds a %s value; criteria read number variables (int or float)", r.Name, *types)
		}
	}
	return nil
}

// requireVariableRead refuses criteria reading variables (reads) unless
// varRead covers the owner they evaluate on: tbl and ownerID name one
// component or system, an empty ownerID every owner (a catalog rule, or a
// binding on a product, transport or standard), which takes an all-scope
// read.
func requireVariableRead(ctx context.Context, q querier, reads bool, varRead scope.Set, tbl scopeTable, ownerID string) error {
	if !reads || varRead.All {
		return nil
	}
	if ownerID == "" {
		return ErrCriteriaVariableForbidden
	}
	ok, err := inScopeTree(ctx, q, tbl, ownerID, varRead)
	if err != nil {
		return err
	}
	if !ok {
		return ErrCriteriaVariableForbidden
	}
	return nil
}

// variableReadTables are the read index tables, by tier, each with its
// statements written out whole (no table spliced into SQL).
const (
	componentVariableReads = "component_event_rule_variable_read"
	systemVariableReads    = "system_event_rule_variable_read"
)

var variableReadSQL = map[string][2]string{
	componentVariableReads: {
		`delete from component_event_rule_variable_read where rule_id = $1::uuid and binding_id is not distinct from nullif($2, '')::uuid`,
		`insert into component_event_rule_variable_read (rule_id, binding_id, variable_name)
			select $1::uuid, nullif($2, '')::uuid, n from unnest($3::text[]) n on conflict do nothing`,
	},
	systemVariableReads: {
		`delete from system_event_rule_variable_read where rule_id = $1::uuid and binding_id is not distinct from nullif($2, '')::uuid`,
		`insert into system_event_rule_variable_read (rule_id, binding_id, variable_name)
			select $1::uuid, nullif($2, '')::uuid, n from unnest($3::text[]) n on conflict do nothing`,
	},
}

// writeVariableReads replaces the variables a rule's own criteria (bindingID
// "") or one binding's overriding criteria read, in table.
func writeVariableReads(ctx context.Context, tx pgx.Tx, table, ruleID, bindingID string, names []string) error {
	q, ok := variableReadSQL[table]
	if !ok {
		return fmt.Errorf("storage: %s is no variable read index", table)
	}
	if _, err := tx.Exec(ctx, q[0], ruleID, bindingID); err != nil {
		return fmt.Errorf("storage: clear %s: %w", table, err)
	}
	if len(names) == 0 {
		return nil
	}
	if _, err := tx.Exec(ctx, q[1], ruleID, bindingID, names); err != nil {
		return fmt.Errorf("storage: write %s: %w", table, err)
	}
	return nil
}

// ownerNumberVariablesSQL resolves an owner's variables down the cascade
// (variableCascadeCTE, a component $1 or a system $2) and keeps each name's
// winner when it is a number: what var binds.
const ownerNumberVariablesSQL = variableCascadeCTE + `,
ranked as (
    select v.name, v.value_type, v.value,
           row_number() over (partition by v.name order by o.band desc, o.depth asc) as rnk
    from variable v
    join owners o
      on o.owner_kind = v.owner_kind
     and o.owner_id is not distinct from coalesce(v.component_id, v.system_id, v.location_id)
)
select name, value from ranked where rnk = 1 and value_type in ('int', 'float')`

// ownerVariables is an owner's number variables by name, resolved down its
// cascade: a component's (componentID) or a system's (systemID), the other
// "". A name whose winner is no number is absent, so a rule reading it holds.
func ownerVariables(ctx context.Context, q querier, componentID, systemID string) (map[string]float64, error) {
	rows, err := q.Query(ctx, ownerNumberVariablesSQL, nullIfEmpty(componentID), nullIfEmpty(systemID))
	if err != nil {
		return nil, fmt.Errorf("storage: resolve owner variables: %w", err)
	}
	defer rows.Close()
	out := map[string]float64{}
	for rows.Next() {
		var name string
		var raw []byte
		if err := rows.Scan(&name, &raw); err != nil {
			return nil, err
		}
		var f float64
		if err := json.Unmarshal(raw, &f); err != nil {
			continue
		}
		out[name] = f
	}
	return out, rows.Err()
}

// variables is the component's number variables, resolved once per
// evaluator (a batch, a prime, a sweep) on the first rule that reads any.
func (o *ruleOwner) variables(ctx context.Context, q querier) (map[string]float64, error) {
	if !o.varsRead {
		vars, err := ownerVariables(ctx, q, o.comp.ID, "")
		if err != nil {
			return nil, err
		}
		o.vars, o.varsRead = vars, true
	}
	return o.vars, nil
}

// variableReaders names every rule reading a variable, its own criteria or a
// binding's, sorted: what a refusal names.
func variableReaders(ctx context.Context, q querier, name string) ([]string, error) {
	rows, err := q.Query(ctx, `select 'component event rule ' || r.name from component_event_rule r
		where r.id in (select rule_id from component_event_rule_variable_read where variable_name = $1)
		union
		select 'system event rule ' || r.name from system_event_rule r
		where r.id in (select rule_id from system_event_rule_variable_read where variable_name = $1)
		order by 1`, name)
	if err != nil {
		return nil, fmt.Errorf("storage: rules reading variable %s: %w", name, err)
	}
	return scanNames(rows, "rules reading a variable")
}

// variableWrite is one written variable row, as variableWritten acts on it.
type variableWrite struct {
	name, valueType, ownerKind string
	ownerID                    *string
	deleted                    bool
}

// variableWritten brings the rules reading a variable in line with a write of
// one of its rows, in the write's transaction, which holds the name's lock
// and the row: a row no rule could read under a name one reads, and the
// delete of the name's last row, are refused (ErrVariableInUse naming the
// rules); otherwise the owners under the row's level are evaluated again by
// each rule reading it (component rules primed there, systems marked due).
func (p *PG) variableWritten(ctx context.Context, tx pgx.Tx, w variableWrite) error {
	readers, err := variableReaders(ctx, tx, w.name)
	if err != nil || len(readers) == 0 {
		return err
	}
	if !w.deleted && !slices.Contains(numberValueTypes, w.valueType) {
		return fmt.Errorf("%w: %s read variable %q as a number, so it holds no %s value; change the rules first",
			ErrVariableInUse, strings.Join(readers, ", "), w.name, w.valueType)
	}
	if w.deleted {
		var left bool
		if err := tx.QueryRow(ctx, `select exists (select 1 from variable where name = $1)`, w.name).Scan(&left); err != nil {
			return fmt.Errorf("storage: rows left of variable %s: %w", w.name, err)
		}
		if !left {
			return fmt.Errorf("%w: %s read variable %q, so its last row cannot be deleted; change the rules first",
				ErrVariableInUse, strings.Join(readers, ", "), w.name)
		}
	}
	owner := ""
	if w.ownerID != nil {
		owner = *w.ownerID
	}
	if err := p.reprimeVariableRules(ctx, tx, w.name, w.ownerKind, owner); err != nil {
		return err
	}
	return p.markVariableSystemsDue(ctx, tx, w.name, w.ownerKind, owner)
}

// subtreeSQL is the ids of a tree's row $2 and every row beneath it.
func subtreeSQL(table string) string {
	return `(with recursive sub(id) as (select $2::uuid union all select t.id from ` + table + ` t join sub on t.parent_id = sub.id)
		cycle id set cyc using path select id from sub)`
}

// componentsUnderSQL is whether component c sits under the level a variable
// row is owned at ($2 its owner), as the cascade reaches it: everything under
// the platform, a location's subtree by the component's own location, a
// system's subtree by its primary membership, and a component's subtree.
func componentsUnderSQL(kind string) string {
	switch kind {
	case "location":
		return `c.location_id in ` + subtreeSQL("location")
	case "system":
		return `exists (select 1 from system_member m where m.component_id = c.id and m.is_primary and m.system_id in ` + subtreeSQL("system") + `)`
	case "component":
		return `c.id in ` + subtreeSQL("component")
	}
	return `$2::uuid is null`
}

// systemsUnderSQL is whether system s sits under the level a variable row is
// owned at ($2): everything under the platform, a location's subtree by the
// system's location, a system's subtree.
func systemsUnderSQL(kind string) string {
	switch kind {
	case "location":
		return `s.location_id in ` + subtreeSQL("location")
	case "system":
		return `s.id in ` + subtreeSQL("system")
	}
	return `$2::uuid is null`
}

// reprimeVariableRules evaluates again, by each enabled event rule reading
// name (its own criteria or a binding's), the components under the written
// row's level that the rule is bound to: each instance's newest samples are
// judged as primeRule judges them, where the rule as its bindings make it
// there reads the name. The rules are taken FOR UPDATE in id order, as a
// rule write takes its row, so a batch judging by one finishes first (and is
// primed after) or waits and judges by the new value; the bindings and the
// components are read after the locks.
func (p *PG) reprimeVariableRules(ctx context.Context, tx pgx.Tx, name, kind, ownerID string) error {
	rows, err := tx.Query(ctx, `select `+eventRuleCols+` from component_event_rule
		where enabled and id in (select rule_id from component_event_rule_variable_read where variable_name = $1)
		order by id for update`, name)
	if err != nil {
		return fmt.Errorf("storage: rules reading variable %s: %w", name, err)
	}
	rs, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (EventRule, error) { return scanEventRule(row) })
	if err != nil {
		return fmt.Errorf("storage: rules reading variable %s: %w", name, err)
	}
	if len(rs) == 0 {
		return nil
	}
	now, err := dbNow(ctx, tx)
	if err != nil {
		return err
	}
	m := newRuleMatcher(p, nil)
	for _, r := range rs {
		crows, err := tx.Query(ctx, `select c.id::text from component c
			where `+componentsUnderSQL(kind)+`
			  and exists (select 1 from component_event_rule_binding b where b.rule_id = $1::uuid
				and (b.component_id = c.id or b.product_id = c.product_id
				  or (b.transport is not null and exists (select 1 from endpoint e where e.component = c.id and e.transport = b.transport))))
			order by c.id`, r.ID, nullIfEmpty(ownerID))
		if err != nil {
			return fmt.Errorf("storage: components rule %s reads variable %s on: %w", r.Name, name, err)
		}
		comps, err := scanNames(crows, "components under a variable")
		if err != nil {
			return err
		}
		for _, c := range comps {
			o, err := m.ownerFacts(ctx, tx, c)
			if err != nil {
				return err
			}
			series, err := p.newestSamplesOfComponent(ctx, tx, r.SampleLane, r.SampleKey, c)
			if err != nil {
				return err
			}
			for _, inst := range instanceSamples(series) {
				er, on := m.bound(r, o, inst[0].instance)
				if !on {
					continue
				}
				if j, err := p.judges.judge(er); err != nil || !j.ReadsVariable(name) {
					continue
				}
				if err := p.primeSeries(ctx, tx, er, o, inst, now); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// markVariableSystemsDue marks due, durably in the write's transaction, the
// systems under the written row's level that a binding of a system event
// rule reading name reaches.
func (p *PG) markVariableSystemsDue(ctx context.Context, tx pgx.Tx, name, kind, ownerID string) error {
	if kind == "component" {
		return nil // a system's cascade holds no component
	}
	rows, err := tx.Query(ctx, `select distinct s.id::text from system s
		join system_event_rule_binding b on b.system_id = s.id or b.standard_id = s.standard_id
		where `+systemsUnderSQL(kind)+`
		  and b.rule_id in (select rule_id from system_event_rule_variable_read where variable_name = $1)
		order by 1`, name, nullIfEmpty(ownerID))
	if err != nil {
		return fmt.Errorf("storage: systems reading variable %s: %w", name, err)
	}
	ids, err := scanNames(rows, "systems reading a variable")
	if err != nil {
		return err
	}
	return p.markStandardRulesDue(ctx, tx, ids...)
}

// criteriaVariables holds the variables a write's criteria read to the
// caller and the catalog: the caller's variable read (varRead) must cover the
// owner the criteria evaluate on (requireVariableRead, before the catalog is
// consulted, so a caller without it learns nothing of the catalog), then each
// read must name a number variable the catalog holds (a refusal is sentinel
// wrapping the *rules.CriteriaError at its line and column). reads are the
// written criteria's own; evaluated, when they differ, the criteria in force
// where they evaluate (a binding's override over its rule's), which the read
// check covers. It returns the names reads read, sorted, each once.
func criteriaVariables(ctx context.Context, q querier, reads, evaluated []rules.VariableRead, varRead scope.Set, tbl scopeTable, ownerID string, sentinel error) ([]string, error) {
	if err := requireVariableRead(ctx, q, len(reads)+len(evaluated) > 0, varRead, tbl, ownerID); err != nil {
		return nil, err
	}
	if err := checkCriteriaVariables(ctx, q, reads); err != nil {
		return nil, fmt.Errorf("%w: %w", sentinel, err)
	}
	return readNames(reads), nil
}

// readNames is the names reads read, sorted, each once.
func readNames(reads []rules.VariableRead) []string {
	var out []string
	for _, r := range reads {
		out = append(out, r.Name)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// stringReads is VariableReads over a system event rule's criteria, the
// fire criteria's first; a criteria that does not parse reads nothing here
// (its compile refuses it).
func stringReads(fire, clear string) []rules.VariableRead {
	out, _ := rules.VariableReads("fire_criteria", fire)
	more, _ := rules.VariableReads("clear_criteria", clear)
	return append(out, more...)
}

// eventRuleVariables is criteriaVariables for a component event rule's own
// criteria (lowered by prepareEventRule): a catalog rule evaluates wherever it
// is bound, so it takes an all-scope variable read.
func eventRuleVariables(ctx context.Context, q querier, r EventRule, varRead scope.Set) ([]string, error) {
	reads, err := rules.CriteriaVariableReads(r.FireCriteria, r.ClearCriteria)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrEventRuleInvalid, err)
	}
	return criteriaVariables(ctx, q, reads, nil, varRead, componentTable, "", ErrEventRuleInvalid)
}

// bindingVariables is criteriaVariables for a component event rule binding:
// its overriding criteria (lowered by prepareOverrides) are held to the
// catalog, and the criteria in force where it binds (the override over the
// rule's) to the caller's variable read over its component (componentID; ""
// for a product or transport binding, which reaches past any one scope).
func bindingVariables(ctx context.Context, q querier, r EventRule, ov EventRuleOverrides, varRead scope.Set, componentID string) ([]string, error) {
	var own []rules.VariableRead
	for _, c := range []struct {
		field string
		c     *rules.Criteria
	}{{"fire_criteria", ov.Fire}, {"clear_criteria", ov.Clear}} {
		if c.c == nil {
			continue
		}
		reads, err := rules.VariableReads(c.field, c.c.Expr)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrEventRuleBindingInvalid, err)
		}
		own = append(own, reads...)
	}
	fire, clear := r.FireCriteria, r.ClearCriteria
	if ov.Fire != nil {
		fire = *ov.Fire
	}
	if ov.Clear != nil {
		clear = ov.Clear
	}
	evaluated, _ := rules.CriteriaVariableReads(fire, clear)
	return criteriaVariables(ctx, q, own, evaluated, varRead, componentTable, componentID, ErrEventRuleBindingInvalid)
}

// systemBindingVariables is criteriaVariables for a system event rule
// binding: the overriding criteria it writes (set's) are held to the
// catalog, and the criteria in force where it binds (ov's over the rule's) to the
// caller's variable read over its system (a standard binding reaches past
// any one scope). The read rows are written beside its slot reads
// (writeSystemRuleReads).
func systemBindingVariables(ctx context.Context, q querier, r SystemEventRule, pt systemPoint, set, ov SystemEventRuleOverrides, varRead scope.Set) error {
	own := stringReads(overrideValue("", set.FireCriteria), overrideValue("", set.ClearCriteria))
	evaluated := stringReads(overrideValue(r.FireCriteria, ov.FireCriteria), overrideValue(r.ClearCriteria, ov.ClearCriteria))
	owner := ""
	if pt.kind == bindSystem {
		owner = pt.systemID
	}
	_, err := criteriaVariables(ctx, q, own, evaluated, varRead, systemTable, owner, ErrSystemEventRuleBindingInvalid)
	return err
}
