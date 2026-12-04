package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/variable"
	"github.com/hyperscaleav/omniglass/internal/window"
)

// The default window (#3172, epic #3103): a fold input naming window default
// reads its owner's default window, the calc-window variable resolved
// through the fleet variable cascade (variableCascadeCTE) at compute time.
// With none bound anywhere it reads the built-in fallback, the last 30 days.
// A write of the variable re-marks every rule reading the default.

// defaultWindowSQL resolves the calc-window variable for an owner (a
// component $1 or a system $2, the other null; both null resolves the
// platform alone): the winning binding's value, its owner's kind and name.
const defaultWindowSQL = variableCascadeCTE + `
select v.value, v.owner_kind, coalesce(c.name, sy.name, l.name, '')
from variable v
join owners o
  on o.owner_kind = v.owner_kind
 and o.owner_id is not distinct from coalesce(v.component_id, v.system_id, v.location_id)
left join component c on v.component_id = c.id
left join system    sy on v.system_id = sy.id
left join location  l on v.location_id = l.id
where v.name = $3
order by o.band desc, o.depth asc
limit 1`

// defaultWindow is a resolved default window and where it came from, for a
// refusal or a state error to name.
type defaultWindow struct {
	w    window.Window
	from string
}

// resolveDefaultWindow resolves an owner's default window: the most specific
// calc-window binding in its cascade, or the built-in fallback. An owner with
// no kind resolves the platform's. A bound value that is not a default window
// (a variable written before it meant one) is a calcValueError naming it.
func resolveDefaultWindow(ctx context.Context, q querier, owner calcOwner) (defaultWindow, error) {
	var comp, sys any
	switch owner.kind {
	case rules.OwnerComponent:
		comp = owner.id
	case rules.OwnerSystem:
		sys = owner.id
	}
	var raw []byte
	var kind, name string
	err := q.QueryRow(ctx, defaultWindowSQL, comp, sys, rules.DefaultWindowVariable).Scan(&raw, &kind, &name)
	if errors.Is(err, pgx.ErrNoRows) {
		return defaultWindow{w: rules.FallbackWindow(), from: "the built-in fallback (no " + rules.DefaultWindowVariable + " is bound)"}, nil
	}
	if err != nil {
		return defaultWindow{}, fmt.Errorf("storage: resolve the default window: %w", err)
	}
	from := "the platform's " + rules.DefaultWindowVariable
	if kind != "platform" {
		from = fmt.Sprintf("the %s %s's %s", kind, name, rules.DefaultWindowVariable)
	}
	w, err := rules.ParseDefaultWindow(raw)
	if err != nil {
		return defaultWindow{}, &calcValueError{msg: fmt.Sprintf("the default window from %s: %v", from, err)}
	}
	return defaultWindow{w: w, from: from}, nil
}

// readOwnerFold is readCalcFold with an input naming the default window
// resolved first, for the owner it is read on: the fold reads, and its state
// records, the resolved window's span. A resolved window reaching further
// back than the fold's tier keeps (a shadowing binding the platform check at
// the rule's write never saw) is a calcValueError naming where it came from,
// which the rule's state records.
func (p *PG) readOwnerFold(ctx context.Context, tx pgx.Tx, owner calcOwner, in rules.TypedInput) (calcFold, error) {
	if window.IsDefault(in.WindowExpr) {
		dw, err := resolveDefaultWindow(ctx, tx, owner)
		if err != nil {
			var bad *calcValueError
			if errors.As(err, &bad) {
				return calcFold{}, &calcValueError{msg: fmt.Sprintf("input %s: %s", in.Alias, bad.msg)}
			}
			return calcFold{}, err
		}
		in = rules.ResolveDefault(in, dw.w)
		probe := CalcRule{Inputs: []rules.CalcInput{{Alias: in.Alias, Key: in.Key, KeyID: in.KeyID, Lane: in.Lane,
			Instance: in.Instance, WindowExpr: in.WindowExpr, Zone: in.Zone, Fold: in.Fold}}}
		if err := p.checkFoldTiers(ctx, tx, probe); err != nil {
			var ce *rules.CalcError
			if !errors.As(err, &ce) {
				return calcFold{}, err
			}
			return calcFold{}, &calcValueError{msg: fmt.Sprintf("input %s: the default window from %s: %v", in.Alias, dw.from, ce.Err)}
		}
	}
	return readCalcFold(ctx, tx, owner, in)
}

// checkDefaultWindowValue refuses a write of the calc-window variable that is
// not a default window: its type is json and its value parses
// (rules.ParseDefaultWindow). Any other variable passes.
func checkDefaultWindowValue(name, valueType string, value json.RawMessage) error {
	if name != rules.DefaultWindowVariable {
		return nil
	}
	if valueType != string(variable.TypeJSON) {
		return fmt.Errorf("%w: %s is the default window, a json value, not %s", ErrVariableValueInvalid, name, valueType)
	}
	if _, err := rules.ParseDefaultWindow(value); err != nil {
		return fmt.Errorf("%w: %s: %v", ErrVariableValueInvalid, name, err)
	}
	return nil
}

// defaultWindowRulesSQL reads, and takes FOR SHARE in id order, every
// enabled rule with an input naming the default window.
const defaultWindowRulesSQL = calcRuleSelect + ` where c.enabled and exists (select 1 from calc_rule_input i
	where i.rule_id = c.id and i."window" = 'default') order by c.id for share of c`

// defaultWindowWritten brings the rules reading the default window in line
// with a write of the calc-window variable (create, update or delete), in
// the write's transaction: each such enabled rule is marked on every owner it
// selects (markCalcRuleOwners), so its next computation reads the window as
// it now resolves. The rules are taken FOR SHARE in id order before any
// mark, the order a rule write takes its row and then its marks, so this
// write waits on a rule write rather than holding a mark the rule write's
// reset waits on while its marks' foreign key checks wait on the rule
// (fk-check-joins-lock-cycle). A serve holds a rule FOR SHARE too, which
// this does not wait on.
//
// A write at the platform rung (platform true) also refuses a window that a
// rule reading the default could not read over its fold's tier
// (checkFoldTiers on the rule's default inputs), as the rule's own write
// would: every rule reading the default was admitted against the platform's
// window, and this keeps it so. A lower rung's window is checked where it is
// read, at compute time (readOwnerFold), because which rules read it is
// which owners they select under that rung.
func (p *PG) defaultWindowWritten(ctx context.Context, tx pgx.Tx, platform bool) error {
	rows, err := tx.Query(ctx, defaultWindowRulesSQL)
	if err != nil {
		return fmt.Errorf("storage: find default window rules: %w", err)
	}
	var found []CalcRule
	for rows.Next() {
		r, err := scanCalcRule(rows)
		if err != nil {
			rows.Close()
			return fmt.Errorf("storage: find default window rules: %w", err)
		}
		found = append(found, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("storage: find default window rules: %w", err)
	}
	for _, r := range found {
		if platform {
			defaults := r
			defaults.Inputs = nil
			for _, in := range r.Inputs {
				if window.IsDefault(in.WindowExpr) {
					defaults.Inputs = append(defaults.Inputs, in)
				}
			}
			if err := p.checkFoldTiers(ctx, tx, defaults); err != nil {
				var ce *rules.CalcError
				if !errors.As(err, &ce) {
					return err
				}
				return fmt.Errorf("%w: calc rule %s reads the default window: %v", ErrVariableValueInvalid, r.Name, ce.Err)
			}
		}
		if err := markCalcRuleOwners(ctx, tx, r); err != nil {
			return err
		}
	}
	return nil
}

// platformDefaultWindow is the default window an owner with no shadowing
// binding reads: the platform's calc-window, or the built-in fallback.
func platformDefaultWindow(ctx context.Context, q querier) (defaultWindow, error) {
	return resolveDefaultWindow(ctx, q, calcOwner{})
}
