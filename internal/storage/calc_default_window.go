package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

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
// platform alone): the winning binding's value and its owner's kind. Not its
// owner's name: the window's source is named in a rule's state and preview,
// read by whoever may read the rule's owner, who may not be able to open the
// location or system the binding sits on (related-row-named-by-its-own-rows-
// scope), so the source is named by its rung alone.
const defaultWindowSQL = variableCascadeCTE + `
select v.value, v.owner_kind
from variable v
join owners o
  on o.owner_kind = v.owner_kind
 and o.owner_id is not distinct from coalesce(v.component_id, v.system_id, v.location_id)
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
	var kind string
	err := q.QueryRow(ctx, defaultWindowSQL, comp, sys, rules.DefaultWindowVariable).Scan(&raw, &kind)
	if errors.Is(err, pgx.ErrNoRows) {
		return defaultWindow{w: rules.FallbackWindow(), from: "the built-in fallback (no " + rules.DefaultWindowVariable + " is bound)"}, nil
	}
	if err != nil {
		return defaultWindow{}, fmt.Errorf("storage: resolve the default window: %w", err)
	}
	from := "the platform's " + rules.DefaultWindowVariable
	if kind != "platform" {
		from = fmt.Sprintf("a %s's %s", kind, rules.DefaultWindowVariable)
	}
	w, err := rules.ParseDefaultWindow(raw)
	if err != nil {
		return defaultWindow{}, &calcValueError{msg: fmt.Sprintf("the default window from %s: %v", from, err)}
	}
	return defaultWindow{w: w, from: from}, nil
}

// readOwnerFold is readCalcFold with an input naming the default window
// resolved first, for the owner it is read on: the fold reads, and its state
// records, the resolved window's span. readCalcFold checks the resolved
// window against the fold's tier, as it does any window; a refusal (a
// shadowing binding the platform check at the rule's write never saw, or a
// retention lowered since) is a calcValueError the rule's state records, and
// for the default it also names where the window came from.
func (p *PG) readOwnerFold(ctx context.Context, tx pgx.Tx, owner calcOwner, in rules.TypedInput, plan calcPlan, key *foldCacheKey) (calcFold, error) {
	if !window.IsDefault(in.WindowExpr) {
		return p.readCalcFold(ctx, tx, owner, in, plan, key)
	}
	dw, err := resolveDefaultWindow(ctx, tx, owner)
	if err != nil {
		var bad *calcValueError
		if errors.As(err, &bad) {
			return calcFold{}, &calcValueError{msg: fmt.Sprintf("input %s: %s", in.Alias, bad.msg)}
		}
		return calcFold{}, err
	}
	fold, err := p.readCalcFold(ctx, tx, owner, rules.ResolveDefault(in, dw.w), plan, key)
	var bad *calcValueError
	if errors.As(err, &bad) {
		return calcFold{}, &calcValueError{msg: bad.msg + "; the window is the default, from " + dw.from}
	}
	if err != nil {
		return calcFold{}, err
	}
	// The resolved default moves without a write of the variable: an owner
	// moved to another location or system, reparented, or a binding deleted
	// with its owner marks no rule. So a fold over the default is due on the
	// refresh, a minute on, whatever its window (a previous(...) span is
	// otherwise due only at its boundary), and such a change reaches its
	// figure within a minute.
	var now time.Time
	if err := tx.QueryRow(ctx, `select now()`).Scan(&now); err != nil {
		return calcFold{}, fmt.Errorf("storage: calc fold clock: %w", err)
	}
	if refresh := now.Add(calcFoldRefresh); fold.due == nil || refresh.Before(*fold.due) {
		fold.due = &refresh
	}
	return fold, nil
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
// enabled rule of a tier with an input naming the default window.
func defaultWindowRulesSQL(t calcTier) string {
	return calcRuleSelect(t) + ` where c.enabled and exists (select 1 from ` + t.input + ` i
	where i.rule_id = c.id and i."window" = 'default') order by c.id for share of c`
}

// defaultWindowWritten brings the rules reading the default window in line
// with a write of the calc-window variable (create, update or delete), in
// the write's transaction: each such enabled rule is marked on every owner its
// bindings reach (markCalcRuleOwners), so its next computation reads the window as
// it now resolves. The rules are taken FOR SHARE in id order before any
// mark, the order a rule write takes its row and then its marks, so this
// write waits on a rule write rather than holding a mark the rule write's
// reset waits on while its marks' foreign key checks wait on the rule
// (fk-check-joins-lock-cycle). A serve holds a rule FOR SHARE too, which
// this does not wait on.
//
// A write at the platform rung (platform true) also refuses, with
// ErrVariableRefused, a window that a
// rule reading the default could not read over its fold's tier
// (checkFoldTiers on the rule's default inputs), as the rule's own write
// would: every rule reading the default was admitted against the platform's
// window, and this keeps it so, a delete (deleted true) included, whose
// window is the built-in fallback. These refusals are best effort (a rule
// written concurrently is not seen); the guarantee is the compute-time check
// (readCalcFold). A lower rung's window is checked where it is
// read, at compute time (readOwnerFold), because which rules read it is
// which owners they select under that rung.
func (p *PG) defaultWindowWritten(ctx context.Context, tx pgx.Tx, platform, deleted bool) error {
	var found []CalcRule
	for _, t := range calcTiers {
		rows, err := tx.Query(ctx, defaultWindowRulesSQL(t))
		if err != nil {
			return fmt.Errorf("storage: find default window rules: %w", err)
		}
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
				if deleted {
					return fmt.Errorf("%w: deleting the platform's %s leaves the default window at the built-in %s, which calc rule %s reads and cannot: %v",
						ErrVariableRefused, rules.DefaultWindowVariable, rules.FallbackWindow(), r.Name, ce.Err)
				}
				return fmt.Errorf("%w: calc rule %s reads the default window and cannot read this one: %v", ErrVariableRefused, r.Name, ce.Err)
			}
		}
		if err := markCalcRuleOwners(ctx, tx, r, nil); err != nil {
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
