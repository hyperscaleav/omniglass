package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
)

// Rule criteria read cascaded variables (#3224, #3255): var["<name>"],
// resolved for the owner being evaluated (a component down its cascade for a
// component rule, a system down its for a system rule), and so does a calc
// rule's reduce (#3256), through the same index, checks and re-evaluation.
// The gateway's part:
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
//   - A write that moves what an owner resolves (a component or system
//     moving location, parent or primary system, a location reparented, an
//     owner deleted with its variables) evaluates the owners it moved again
//     the same way, by every rule reading any variable (ownersMoved).
//
// Locks. A variable name has a lock of its own (variableNameLockKey), the
// outermost of every path here: a variable write takes it first, then its
// owner's row FOR KEY SHARE, then its own row, then the event rule rows
// reading it FOR UPDATE in id order (enabled or not), then the system due
// marks and the calc marks, then the series and health locks a prime takes
// last (the order a sample write takes them in, newRuleEvaluator,
// evaluateSystemRules and calc_eval.go; #3333). An
// owner's delete takes the names of its variables first, then its row, then
// (by the cascade) the variables: the same order. A rule or binding write
// whose criteria read a name takes its lock before any row or rule lock of
// its own, so the check and the read rows it writes are never raced by a
// write of that variable. A move holds its moved row before the rule rows.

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
	// ErrCriteriaUpstreamForbidden is criteria reading a value through a
	// relationship (#3634) written by a caller without an all-scope component
	// read: moving the line would tell them a value of a component they may not
	// read, and which component that is changes whenever the relationship does.
	ErrCriteriaUpstreamForbidden = errors.New("storage: criteria reading a value through a relationship need an all-scope component read")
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

// checkCriteriaVariables refuses the first read of a variable that does not
// resolve to a number where the criteria evaluate, at its line and column: a
// *rules.CriteriaError the caller wraps in its sentinel. Where is one owner
// (tbl and ownerID: a component or a system), whose cascade is what it
// resolves down; or, for ownerID "", every owner (a catalog rule, or a binding
// on a product, transport or standard), whose catalog is every variable row,
// each of a name a number. One rule either way: the caller's variable read
// covers the place (requireVariableRead ran first), and a name is checked
// only against that place, so a name outside it answers as one that exists
// nowhere.
func checkCriteriaVariables(ctx context.Context, q querier, reads []rules.VariableRead, tbl scopeTable, ownerID string) error {
	if len(reads) == 0 {
		return nil
	}
	names := make([]string, 0, len(reads))
	for _, r := range reads {
		names = append(names, r.Name)
	}
	var rows pgx.Rows
	var err error
	if ownerID == "" {
		rows, err = q.Query(ctx, `select name, string_agg(distinct value_type, ', ' order by value_type) filter (where value_type <> all($2::text[]))
			from variable where name = any($1::text[]) group by name`, names, numberValueTypes)
	} else {
		comp, sys := ownerID, ""
		if tbl == systemTable {
			comp, sys = "", ownerID
		}
		rows, err = q.Query(ctx, ownerVariableTypesSQL, nullIfEmpty(comp), nullIfEmpty(sys), names, numberValueTypes)
	}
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
			return rules.VariableFault(r, "variable %q does not resolve here: create it (at the platform, or where it applies) before a rule reads it", r.Name)
		case types != nil:
			return rules.VariableFault(r, "variable %q holds a %s value here; criteria read number variables (int or float)", r.Name, *types)
		}
	}
	return nil
}

// ownerVariableTypesSQL is, for each name of $3 that resolves on an owner (a
// component $1 or a system $2, down variableCascadeCTE), the winner's type
// when it is no number of $4 (null when it is one).
const ownerVariableTypesSQL = variableCascadeCTE + `,
ranked as (
    select v.name, v.value_type,
           row_number() over (partition by v.name order by o.band desc, o.depth asc) as rnk
    from variable v
    join owners o
      on o.owner_kind = v.owner_kind
     and o.owner_id is not distinct from coalesce(v.component_id, v.system_id, v.location_id)
    where v.name = any($3::text[])
)
select name, case when value_type = any($4::text[]) then null else value_type end from ranked where rnk = 1`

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

// variableReadTables are the read index tables, by rule kind and tier, each
// with its statements written out whole (no table spliced into SQL).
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
	componentCalc.varRead: {
		`delete from component_calc_rule_variable_read where rule_id = $1::uuid and binding_id is not distinct from nullif($2, '')::uuid`,
		`insert into component_calc_rule_variable_read (rule_id, binding_id, variable_name)
			select $1::uuid, nullif($2, '')::uuid, n from unnest($3::text[]) n on conflict do nothing`,
	},
	systemCalc.varRead: {
		`delete from system_calc_rule_variable_read where rule_id = $1::uuid and binding_id is not distinct from nullif($2, '')::uuid`,
		`insert into system_calc_rule_variable_read (rule_id, binding_id, variable_name)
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

// VariableReader is one rule reading a variable: the rule ("component event
// rule <name>" or "system event rule <name>"), and, for a read only a
// binding's override makes, the component or system that binding is on
// (OwnerKind and OwnerID; both "" for a rule's own criteria or a binding on
// a product, transport or standard). A refusal shown to a caller names only
// the readers it may read (the API redacts the rest).
type VariableReader struct {
	Rule      string
	OwnerKind string
	OwnerID   string
}

// VariableInUseError is a variable write refused because rules read the name
// (ErrVariableInUse): the name, why, and every reader, unredacted.
type VariableInUseError struct {
	Name    string
	Why     string
	Readers []VariableReader
}

func (e *VariableInUseError) Error() string {
	names := make([]string, 0, len(e.Readers))
	for _, r := range e.Readers {
		names = append(names, r.Rule)
	}
	return fmt.Sprintf("%s: %s read variable %q, so %s; change the rules first", ErrVariableInUse, strings.Join(slices.Compact(names), ", "), e.Name, e.Why)
}

func (e *VariableInUseError) Unwrap() error { return ErrVariableInUse }

// variableReaders is every rule reading a variable, its own criteria or a
// binding's, sorted by rule.
func variableReaders(ctx context.Context, q querier, name string) ([]VariableReader, error) {
	rows, err := q.Query(ctx, `select distinct 'component event rule ' || r.name,
			case when b.component_id is not null then 'component' else '' end, coalesce(b.component_id::text, '')
		from component_event_rule_variable_read x join component_event_rule r on r.id = x.rule_id
		left join component_event_rule_binding b on b.id = x.binding_id
		where x.variable_name = $1
		union
		select distinct 'system event rule ' || r.name,
			case when b.system_id is not null then 'system' else '' end, coalesce(b.system_id::text, '')
		from system_event_rule_variable_read x join system_event_rule r on r.id = x.rule_id
		left join system_event_rule_binding b on b.id = x.binding_id
		where x.variable_name = $1
		union
		select distinct 'component calc rule ' || r.name,
			case when b.component_id is not null then 'component' else '' end, coalesce(b.component_id::text, '')
		from component_calc_rule_variable_read x join component_calc_rule r on r.id = x.rule_id
		left join component_calc_rule_binding b on b.id = x.binding_id
		where x.variable_name = $1
		union
		select distinct 'system calc rule ' || r.name,
			case when b.system_id is not null then 'system' else '' end, coalesce(b.system_id::text, '')
		from system_calc_rule_variable_read x join system_calc_rule r on r.id = x.rule_id
		left join system_calc_rule_binding b on b.id = x.binding_id
		where x.variable_name = $1
		order by 1, 2, 3`, name)
	if err != nil {
		return nil, fmt.Errorf("storage: rules reading variable %s: %w", name, err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (VariableReader, error) {
		var v VariableReader
		return v, row.Scan(&v.Rule, &v.OwnerKind, &v.OwnerID)
	})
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
// delete of the name's last row, are refused (a *VariableInUseError naming
// the rules); otherwise the owners under the row's level are evaluated again
// by each rule reading it (component rules primed there, systems marked due).
func (p *PG) variableWritten(ctx context.Context, tx pgx.Tx, w variableWrite) error {
	readers, err := variableReaders(ctx, tx, w.name)
	if err != nil || len(readers) == 0 {
		return err
	}
	p.evalMoved(tx, evalMove{variables: true})
	if !w.deleted && !slices.Contains(numberValueTypes, w.valueType) {
		return &VariableInUseError{Name: w.name, Readers: readers, Why: fmt.Sprintf("as a number, it holds no %s value", w.valueType)}
	}
	if w.deleted {
		var left bool
		if err := tx.QueryRow(ctx, `select exists (select 1 from variable where name = $1)`, w.name).Scan(&left); err != nil {
			return fmt.Errorf("storage: rows left of variable %s: %w", w.name, err)
		}
		if !left {
			return &VariableInUseError{Name: w.name, Readers: readers, Why: "its last row cannot be deleted"}
		}
	}
	owner := ""
	if w.ownerID != nil {
		owner = *w.ownerID
	}
	under := func(ruleID string) ([]string, error) {
		rows, err := tx.Query(ctx, `select c.id::text from component c where `+componentsUnderSQL(w.ownerKind)+` and `+boundToRuleSQL+`
			order by c.id`, ruleID, nullIfEmpty(owner))
		if err != nil {
			return nil, fmt.Errorf("storage: components under variable %s: %w", w.name, err)
		}
		return scanNames(rows, "components under a variable")
	}
	o := []any{nullIfEmpty(owner)}
	return p.reprimeReaders(ctx, tx, w.name, under, func() error {
		if err := p.markVariableSystemsDue(ctx, tx, w.name, w.ownerKind, owner); err != nil {
			return err
		}
		return markCalcVariableReaders(ctx, tx, w.name, componentsUnderSQL(w.ownerKind), o, systemsUnderSQL(w.ownerKind), o)
	})
}

// markCalcVariableReaders marks, durably in the write's transaction, every
// enabled calc rule reading name ("" any variable; its own reduce or a
// binding's) on each owner a binding of it reaches that the tier's predicate
// admits: comps over a component c, systems over a system s, each reading
// $2 onward from its args. The serve computes it there under the variables
// as they now resolve.
func markCalcVariableReaders(ctx context.Context, tx pgx.Tx, name, comps string, compArgs []any, systems string, sysArgs []any) error {
	for _, t := range calcTiers {
		alias, where, args := "c", comps, compArgs
		if t.kind == rules.OwnerSystem {
			alias, where, args = "s", systems, sysArgs
		}
		keyCol, keyVal := t.markKey(alias + ".id")
		if _, err := tx.Exec(ctx, `insert into `+t.pending+` (rule_id, `+t.ownerCol+keyCol+`)
			select distinct r.id, `+alias+`.id`+keyVal+` from `+t.rule+` r, `+string(t.ownerTable)+` `+alias+`
			where r.enabled and r.id in (select rule_id from `+t.varRead+` where $1 = '' or variable_name = $1)
			  and `+where+` and `+t.boundSQL("r.id", alias)+`
			order by 1, 2
			on conflict on constraint `+t.pending+`_key do update set marked_at = `+t.pending+`.marked_at`,
			append([]any{name}, args...)...); err != nil {
			return fmt.Errorf("storage: mark calc rules reading variable %s: %w", name, err)
		}
	}
	return nil
}

// boundToRuleSQL is whether component c is bound to rule $1: through its own
// binding, its product's, or a transport one of its endpoints is on.
const boundToRuleSQL = `exists (select 1 from component_event_rule_binding b where b.rule_id = $1::uuid
	and (b.component_id = c.id or b.product_id = c.product_id
	  or (b.transport is not null and exists (select 1 from endpoint e where e.component = c.id and e.transport = b.transport))))`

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

// reprimeReaders evaluates again, by each enabled event rule reading name
// ("" any variable; its own criteria or a binding's), the components comps
// gives for it: each instance's newest samples are judged as primeRule judges
// them, where the rule as its bindings make it there reads the name. Every
// rule reading it is taken FOR UPDATE in id order, enabled or not (a rule
// whose enable is in flight is waited for and judged once it lands), as a
// rule write takes its row: a batch judging by one finishes first (and is
// primed after) or waits and judges by the new value. The components are read
// after the locks. marks, run once the rule rows are held and before any
// prime, takes the caller's system due marks and calc marks: a sample write's
// order (the rule rows, the marks, then the series and health locks a prime
// takes), so the two never cross (#3333).
func (p *PG) reprimeReaders(ctx context.Context, tx pgx.Tx, name string, comps func(ruleID string) ([]string, error), marks func() error) error {
	rows, err := tx.Query(ctx, `select `+eventRuleCols+` from component_event_rule
		where id in (select rule_id from component_event_rule_variable_read where $1 = '' or variable_name = $1)
		order by id for update`, name)
	if err != nil {
		return fmt.Errorf("storage: rules reading variable %s: %w", name, err)
	}
	rs, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (EventRule, error) { return scanEventRule(row) })
	if err != nil {
		return fmt.Errorf("storage: rules reading variable %s: %w", name, err)
	}
	if err := marks(); err != nil {
		return err
	}
	ids := make([]string, len(rs))
	for i, r := range rs {
		ids[i] = r.ID
	}
	return p.settlingRules(ctx, tx, ids, func(ctx context.Context) error { return p.reprime(ctx, tx, rs, name, comps) })
}

// reprime is reprimeReaders' evaluation, of the rules rs it holds.
func (p *PG) reprime(ctx context.Context, tx pgx.Tx, rs []EventRule, name string, comps func(ruleID string) ([]string, error)) error {
	var now time.Time
	m := newRuleMatcher(p, nil)
	for _, r := range rs {
		if !r.Enabled {
			continue
		}
		cs, err := comps(r.ID)
		if err != nil {
			return err
		}
		if len(cs) > 0 && now.IsZero() {
			if now, err = dbNow(ctx, tx); err != nil {
				return err
			}
		}
		for _, c := range cs {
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
				j, err := p.judges.judge(er)
				if err != nil || (name == "" && !j.ReadsVariables()) || (name != "" && !j.ReadsVariable(name)) {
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
		join system_event_rule_binding b on (b.platform or b.system_id = s.id or b.standard_id = s.standard_id)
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
	return p.markSystemsChanged(ctx, tx, ids...)
}

// criteriaVariables holds the variables a write's criteria read to the
// caller and the catalog: the caller's variable read (varRead) must cover the
// owner the criteria evaluate on (requireVariableRead, before any variable is
// consulted, so a caller without it learns nothing), then each read must
// resolve to a number there (checkCriteriaVariables; a refusal is sentinel
// wrapping the *rules.CriteriaError at its line and column). reads are the
// written criteria's own; evaluated, when they differ, the criteria in force
// where they evaluate (a binding's override over its rule's), which the read
// check covers. It returns the names reads read, sorted, each once.
func criteriaVariables(ctx context.Context, q querier, reads, evaluated []rules.VariableRead, varRead scope.Set, tbl scopeTable, ownerID string, sentinel error) ([]string, error) {
	if err := requireVariableRead(ctx, q, len(reads)+len(evaluated) > 0, varRead, tbl, ownerID); err != nil {
		return nil, err
	}
	if err := checkCriteriaVariables(ctx, q, reads, tbl, ownerID); err != nil {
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

// ownersMoved evaluates again, as a variable write does, the owners a write
// moved in the cascade (a new location, parent or primary system, or a
// variable owner gone with its rows): comps, each with every component beneath
// it, and systems, each with every system beneath it and the components whose
// primary system is among them, by every rule reading any variable (#3255).
// What they resolve changed, whichever names it changed, so there is no second
// rule for a move: the same prime, the same due mark, in the moving write's
// transaction, which holds the moved rows before any rule row (the order
// newRuleEvaluator documents).
func (p *PG) ownersMoved(ctx context.Context, tx pgx.Tx, comps, systems []string) error {
	if len(comps)+len(systems) == 0 {
		return nil
	}
	rows, err := tx.Query(ctx, `with recursive
		sys(id) as (
			select unnest($2::uuid[])
			union all
			select s.id from system s join sys on s.parent_id = sys.id
		) cycle id set sys_cyc using sys_path,
		seed(id) as (
			select unnest($1::uuid[])
			union
			select m.component_id from system_member m join sys on sys.id = m.system_id where m.is_primary
		),
		comp(id) as (
			select id from seed
			union all
			select c.id from component c join comp on c.parent_id = comp.id
		) cycle id set comp_cyc using comp_path
		select distinct 'component', id::text from comp
		union
		select distinct 'system', id::text from sys`, comps, systems)
	if err != nil {
		return fmt.Errorf("storage: owners a move reaches: %w", err)
	}
	var movedComps, movedSystems []string
	for rows.Next() {
		var kind, id string
		if err := rows.Scan(&kind, &id); err != nil {
			rows.Close()
			return err
		}
		if kind == "component" {
			movedComps = append(movedComps, id)
		} else {
			movedSystems = append(movedSystems, id)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	p.evalMoved(tx, evalMove{comps: movedComps, systems: movedSystems})
	// The event rule rows first (FOR UPDATE, in reprimeReaders), then the
	// marks (the calc marks, the components' event due marks, the systems'
	// due marks), then the primes' series and health locks, and a caller's
	// health recompute after: variableWritten's order, a sample batch's (the
	// rule FOR SHARE, then its marks, then its health) and the event
	// pipeline's (the rules FOR SHARE, then the due marks it spends, locked
	// before any transition: lockDue, then its health), so a move never
	// closes a cycle with any of them (#3329, #3333, #3249).
	marks := func() error {
		if err := rekeyComponentMarks(ctx, tx, movedComps); err != nil {
			return err
		}
		if len(movedSystems) > 0 {
			srows, err := tx.Query(ctx, `select distinct s.id::text from system s
				join system_event_rule_binding b on (b.platform or b.system_id = s.id or b.standard_id = s.standard_id)
				where s.id = any($1::uuid[]) and b.rule_id in (select rule_id from system_event_rule_variable_read)
				order by 1`, movedSystems)
			if err != nil {
				return fmt.Errorf("storage: moved systems reading variables: %w", err)
			}
			ids, err := scanNames(srows, "moved systems reading variables")
			if err != nil {
				return err
			}
			if err := p.markSystemsChanged(ctx, tx, ids...); err != nil {
				return err
			}
		}
		return markCalcVariableReaders(ctx, tx, "", `c.id = any($2::uuid[])`, []any{movedComps}, `s.id = any($2::uuid[])`, []any{movedSystems})
	}
	if len(movedComps) == 0 {
		return marks()
	}
	return p.reprimeReaders(ctx, tx, "", func(ruleID string) ([]string, error) {
		rows, err := tx.Query(ctx, `select c.id::text from component c where c.id = any($2::uuid[]) and `+boundToRuleSQL+` order by c.id`,
			ruleID, movedComps)
		if err != nil {
			return nil, fmt.Errorf("storage: moved components a rule is bound on: %w", err)
		}
		return scanNames(rows, "moved components")
	}, marks)
}

// rekeyComponentMarks sets the evaluation key of the pending calc marks of the
// moved components to the one they resolve now (#3322): the marks carry it in
// a column a claim searches by index, and a move is what changes it. It runs
// in the moving write's transaction, after the moved rows and the rule rows
// and before any mark of the move's own, locking the marks it changes in
// (rule, component) order, the order every statement that makes marks takes
// them in. A mark a serve holds is waited on: the serve either spends it or
// puts it back keyed as the component resolves by then.
func rekeyComponentMarks(ctx context.Context, tx pgx.Tx, comps []string) error {
	if len(comps) == 0 {
		return nil
	}
	key := evalKeySQL("'"+componentCalc.kind+"'", "p.component_id", "null::uuid", "null::uuid")
	if _, err := tx.Exec(ctx, `update component_calc_rule_pending m set eval_key = k.eval_key
		from (select p.rule_id, p.component_id, `+key+` as eval_key from component_calc_rule_pending p
			where p.component_id = any($1::uuid[]) order by p.rule_id, p.component_id for update of p) k
		where m.rule_id = k.rule_id and m.component_id = k.component_id and m.eval_key is distinct from k.eval_key`, comps); err != nil {
		return fmt.Errorf("storage: rekey moved components' calc marks: %w", err)
	}
	// The due marks of their event rules carry the key too (#3309).
	return rekeyDueMarks(ctx, tx, comps)
}

// ownOverrideVariables is the variables a system binding's own overriding
// criteria read, sorted: its rows in the read index, as a component binding's
// are its override's alone (the rule's own criteria hold theirs).
func ownOverrideVariables(ov SystemEventRuleOverrides) []string {
	return readNames(stringReads(overrideValue("", ov.FireCriteria), overrideValue("", ov.ClearCriteria)))
}

// ownerGone is what deleting a variable owner takes with it: the names its
// variable rows hold, and the owners those rows reached beside it (a system's
// primary members, a location's components and systems), captured before the
// delete.
type ownerGone struct {
	names         []string
	comps, system []string
}

// lockOwnerVariables locks, in name order, the names of the variables an
// owner about to be deleted holds (table is the scoped table, an owner kind
// or none), and captures the owners whose cascade runs through it (a system's
// primary members lose it and its ancestors, a location's components and
// systems lose it); nil when there is neither.
func (p *PG) lockOwnerVariables(ctx context.Context, tx pgx.Tx, table, id string) (*ownerGone, error) {
	var col string
	switch table {
	case "component":
		col = "component_id"
	case "system":
		col = "system_id"
	case "location":
		col = "location_id"
	default:
		return nil, nil
	}
	var names []string
	if err := tx.QueryRow(ctx, `select coalesce(array_agg(distinct name order by name), '{}') from variable where `+col+` = $1::uuid`, id).
		Scan(&names); err != nil {
		return nil, fmt.Errorf("storage: variables of %s %s: %w", table, id, err)
	}
	for _, n := range names {
		if err := lockAdvisory(ctx, tx, variableNameLockKey(n)); err != nil {
			return nil, err
		}
	}
	g := &ownerGone{names: names}
	var err error
	switch table {
	case "system":
		g.comps, err = queryIDs(ctx, tx, `select component_id::text from system_member where system_id = $1::uuid and is_primary`, id)
	case "location":
		if g.comps, err = queryIDs(ctx, tx, `select id::text from component where location_id = $1::uuid`, id); err == nil {
			g.system, err = queryIDs(ctx, tx, `select id::text from system where location_id = $1::uuid`, id)
		}
	}
	if err != nil || (len(g.names) == 0 && len(g.comps) == 0 && len(g.system) == 0) {
		return nil, err
	}
	return g, nil
}

func queryIDs(ctx context.Context, tx pgx.Tx, sql string, args ...any) ([]string, error) {
	rows, err := tx.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("storage: read ids: %w", err)
	}
	return scanNames(rows, "ids")
}

// ownerVariablesGone is a variable delete for every row an owner's delete
// took with it, once it has (the cascade ran): a name a rule reads whose last
// row it was is refused (a *VariableInUseError), and the owners the rows
// reached are evaluated again (ownersMoved). A deleted component reached
// nothing beside itself, its children having refused its delete.
func (p *PG) ownerVariablesGone(ctx context.Context, tx pgx.Tx, g *ownerGone) error {
	if g == nil {
		return nil
	}
	for _, n := range g.names {
		readers, err := variableReaders(ctx, tx, n)
		if err != nil {
			return err
		}
		if len(readers) == 0 {
			continue
		}
		var left bool
		if err := tx.QueryRow(ctx, `select exists (select 1 from variable where name = $1)`, n).Scan(&left); err != nil {
			return fmt.Errorf("storage: rows left of variable %s: %w", n, err)
		}
		if !left {
			return &VariableInUseError{Name: n, Readers: readers, Why: "its last row cannot be deleted with its owner"}
		}
	}
	return p.ownersMoved(ctx, tx, g.comps, g.system)
}

// lockVariableOwner takes a variable owner's row FOR KEY SHARE (nothing for
// the platform), before the variable's own row: the order deleting the owner
// takes them in (its row, then the variables its delete cascades to), so a
// variable write and that delete queue, never deadlock.
func lockVariableOwner(ctx context.Context, tx pgx.Tx, kind string, id *string) error {
	if id == nil {
		return nil
	}
	var sql string
	switch kind {
	case "component":
		sql = `select 1 from component where id = $1::uuid for key share`
	case "system":
		sql = `select 1 from system where id = $1::uuid for key share`
	case "location":
		sql = `select 1 from location where id = $1::uuid for key share`
	default:
		return nil
	}
	if _, err := tx.Exec(ctx, sql, *id); err != nil {
		return fmt.Errorf("storage: lock variable owner: %w", err)
	}
	return nil
}

// ownersVariablesSQL resolves the variables of names for many owners at once,
// down the same cascade as variableCascadeCTE does for one: components $1 and
// systems $2, each seeding the system and location trees as the single-owner
// form does. It returns each owner's winner of each name, with its type.
const ownersVariablesSQL = `
with recursive
tgt as (
    select c.id as owner, c.id as comp_id, null::uuid as sys_id, c.location_id from component c where c.id = any($1::uuid[])
    union all
    select s.id, null::uuid, s.id, s.location_id from system s where s.id = any($2::uuid[])
),
seed_sys as (
    select t.owner, m.system_id as id from tgt t join system_member m on m.component_id = t.comp_id where m.is_primary
    union all
    select owner, sys_id from tgt where sys_id is not null
),
comp_chain(owner, id, depth) as (
    select owner, comp_id, 0 from tgt where comp_id is not null
    union all
    select cc.owner, c.parent_id, cc.depth + 1 from component c join comp_chain cc on c.id = cc.id where c.parent_id is not null
) cycle id set comp_cyc using comp_path,
sys_chain(owner, id, depth) as (
    select owner, id, 0 from seed_sys
    union all
    select sc.owner, s.parent_id, sc.depth + 1 from system s join sys_chain sc on s.id = sc.id where s.parent_id is not null
) cycle id set sys_cyc using sys_path,
loc_chain(owner, id, depth) as (
    select owner, location_id, 0 from tgt where location_id is not null
    union all
    select lc.owner, l.parent_id, lc.depth + 1 from location l join loc_chain lc on l.id = lc.id where l.parent_id is not null
) cycle id set loc_cyc using loc_path,
owners(owner, owner_kind, owner_id, band, depth) as (
                select owner, 'platform', null::uuid, 0, 0 from tgt
    union all   select owner, 'location', id, 1, depth from loc_chain
    union all   select owner, 'system', id, 2, depth from sys_chain
    union all   select owner, 'component', id, 3, depth from comp_chain
),
ranked as (
    select o.owner, v.name, v.value_type, coalesce(v.value::text, '') as value,
           row_number() over (partition by o.owner, v.name order by o.band desc, o.depth asc) as rnk
    from variable v
    join owners o
      on o.owner_kind = v.owner_kind
     and o.owner_id is not distinct from coalesce(v.component_id, v.system_id, v.location_id)
    where v.name = any($3::text[])
)
select owner::text, name, value_type, value from ranked where rnk = 1 order by owner, name`

// resolvedVariable is one owner's winner of one variable name.
type resolvedVariable struct{ owner, name, typ, value string }

// resolveVariables is each owner's (a component of comps or a system of
// systems) winner of each of names down its cascade, in one statement.
func resolveVariables(ctx context.Context, q querier, comps, systems, names []string) ([]resolvedVariable, error) {
	if len(names) == 0 || len(comps)+len(systems) == 0 {
		return nil, nil
	}
	rows, err := q.Query(ctx, ownersVariablesSQL, comps, systems, names)
	if err != nil {
		return nil, fmt.Errorf("storage: resolve variables of %d owners: %w", len(comps)+len(systems), err)
	}
	defer rows.Close()
	var out []resolvedVariable
	for rows.Next() {
		var r resolvedVariable
		if err := rows.Scan(&r.owner, &r.name, &r.typ, &r.value); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// variablePrints is, for each owner, a string of the winners of names
// resolved down its cascade, for a fingerprint to hold: an owner none of them
// resolves on reads "". One statement for the batch, and none at all when no
// rule reads a variable.
func variablePrints(ctx context.Context, q querier, comps, systems, names []string) (map[string]string, error) {
	rows, err := resolveVariables(ctx, q, comps, systems, names)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, r := range rows {
		out[r.owner] += r.name + "=" + r.typ + ":" + r.value + ";"
	}
	return out, nil
}

// systemsNumberVariables is ownerVariables for a batch of systems: each
// one's number variables by name, in one statement.
func systemsNumberVariables(ctx context.Context, q querier, systems, names []string) (map[string]map[string]float64, error) {
	rows, err := resolveVariables(ctx, q, nil, systems, names)
	if err != nil {
		return nil, err
	}
	out := map[string]map[string]float64{}
	for _, r := range rows {
		if r.typ != "int" && r.typ != "float" {
			continue
		}
		var f float64
		if err := json.Unmarshal([]byte(r.value), &f); err != nil {
			continue
		}
		if out[r.owner] == nil {
			out[r.owner] = map[string]float64{}
		}
		out[r.owner][r.name] = f
	}
	return out, nil
}
