package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
)

// CalcRuleBinding binds a calc rule to one point (#3224, #3256), as an event
// rule binding does: a component rule to a product (every component built
// from it) or a component, a system rule to a standard (every system built
// to it) or a system. The rule computes on an owner a binding reaches, and a
// binding may override the rule's enabled and its reduce there; the most
// specific wins, field by field (the owner's own, then its product's or
// standard's, then the rule). An owner reached through both computes once.
type CalcRuleBinding struct {
	ID            string
	RuleID        string
	Rule          string
	RuleNamespace string
	// Point is which of the four the binding names: product or component on
	// a component rule, standard or system on a system rule.
	Point     string
	PointID   string
	PointName string
	// PointNamespace is a product's or standard's namespace; "" otherwise.
	PointNamespace string
	Overrides      CalcRuleOverrides
	// Official is a binding the platform ships (#3329): it takes overrides
	// and is disabled rather than deleted.
	Official  bool
	CreatedAt time.Time
	UpdatedAt time.Time
}

// CalcRuleOverrides are a binding's overrides of its rule; nil inherits. An
// override replaces a field whole: a reduce is the rule's whole expression
// for that owner, over the rule's own inputs, yielding its output's type.
type CalcRuleOverrides struct {
	Enabled *bool
	Reduce  *rules.CalcReduce
}

// CalcRulePoint is a binding point as written: exactly one of Product (a
// name or namespace/name) and Component (a name) for a component rule, of
// Standard (a name or uuid) and System (a name) for a system rule.
type CalcRulePoint struct {
	Product, Component, Standard, System string
}

func (p CalcRulePoint) empty() bool { return p == CalcRulePoint{} }

// CalcRuleBindingSpec is a binding to make: its point and any overrides.
type CalcRuleBindingSpec struct {
	CalcRulePoint
	Overrides CalcRuleOverrides
	// VariableRead is the caller's variable read scope (#3255): a reduce
	// reading a variable needs it over every owner it evaluates on
	// (ErrCriteriaVariableForbidden). It grants nothing else.
	VariableRead scope.Set
}

// CalcRuleBindingPatch carries an override update.
type CalcRuleBindingPatch struct {
	Enabled      PatchField[bool]
	Reduce       PatchField[rules.CalcReduce]
	VariableRead scope.Set
}

// Calc rule binding sentinels. ErrCalcRuleBindingUnfit wraps a message naming
// the input key the point does not report, or the slot it lacks.
var (
	ErrCalcRuleBindingNotFound = errors.New("storage: calc rule binding not found")
	ErrCalcRuleBindingExists   = errors.New("storage: the rule is already bound there")
	ErrCalcRuleBindingInvalid  = errors.New("storage: calc rule binding is invalid")
	ErrCalcRuleBindingUnfit    = errors.New("storage: the rule does not fit there")
	ErrCalcRuleBindingOfficial = errors.New("storage: a shipped binding cannot be deleted; disable it with an override")
	// ErrCalcRuleReduceForbidden is a system rule's reduce written by a
	// caller whose component read does not cover every member it reads: an
	// override on a system binding over the system's members, one on a
	// standard binding or a rule's own over every member (all-scope). The
	// reduce reads them all, so writing one is reading them.
	ErrCalcRuleReduceForbidden = errors.New("storage: the reduce reads members outside your component read")
)

// --- the merge ---------------------------------------------------------------

// calcOverrideFields are the fields a calc rule binding may override.
var calcOverrideFields = []string{"enabled", "reduce"}

// calcBindingRow is one binding as the merge reads it.
type calcBindingRow struct {
	ID, RuleID, Level string
	At                time.Time
	Enabled           *bool
	Reduce            *rules.CalcReduce
	Official          bool
}

// bindingRowCols is a tier's binding (aliased b) as calcBindingRow's columns.
func (t calcTier) bindingRowCols() string {
	return `b.id::text, b.rule_id::text, case when b.` + t.ownerCol + ` is not null then '` + t.narrowPoint + `' else '` + t.broadPoint + `' end,
		b.updated_at, b.enabled, b.reduce, b.official`
}

func scanCalcBindingRow(row pgx.CollectableRow) (calcBindingRow, error) {
	return scanCalcBindingRowAfter(row)
}

// scanCalcBindingRowAfter is scanCalcBindingRow after lead columns.
func scanCalcBindingRowAfter(row pgx.Row, lead ...any) (calcBindingRow, error) {
	var b calcBindingRow
	var reduce []byte
	if err := row.Scan(append(lead, &b.ID, &b.RuleID, &b.Level, &b.At, &b.Enabled, &reduce, &b.Official)...); err != nil {
		return b, err
	}
	if len(reduce) > 0 {
		var r rules.CalcReduce
		if err := json.Unmarshal(reduce, &r); err != nil {
			return b, fmt.Errorf("storage: calc binding %s reduce: %w", b.ID, err)
		}
		b.Reduce = &r
	}
	return b, nil
}

// calcBindingsReaching is the bindings of a tier reaching an owner (its own,
// and its product's or standard's), of rule ("" for every rule), by rule.
func calcBindingsReaching(ctx context.Context, q querier, t calcTier, ownerID, rule string) (map[string][]calcBindingRow, error) {
	rows, err := q.Query(ctx, `select `+t.bindingRowCols()+` from `+t.binding+` b join `+string(t.ownerTable)+` o on o.id = $1::uuid
		where (b.`+t.ownerCol+` = o.id or b.`+t.broadCol+` = `+t.ownerBroadSQL("o")+`) and ($2 = '' or b.rule_id::text = $2)
		order by b.rule_id, b.`+t.ownerCol+` is null`, ownerID, rule)
	if err != nil {
		return nil, fmt.Errorf("storage: calc bindings reaching %s: %w", ownerID, err)
	}
	bs, err := pgx.CollectRows(rows, scanCalcBindingRow)
	if err != nil {
		return nil, fmt.Errorf("storage: calc bindings reaching %s: %w", ownerID, err)
	}
	out := map[string][]calcBindingRow{}
	for _, b := range bs {
		out[b.RuleID] = append(out[b.RuleID], b)
	}
	return out, nil
}

// calcLevels is a rule's bindings reaching one owner as the merge's levels,
// most specific first: the owner's own, then its product's or standard's,
// nil when absent.
func calcLevels(rows []calcBindingRow) []*calcBindingRow {
	levels := make([]*calcBindingRow, 2)
	for i := range rows {
		if rows[i].Level == bindComponent || rows[i].Level == bindSystem {
			levels[0] = &rows[i]
		} else {
			levels[1] = &rows[i]
		}
	}
	return levels
}

// calcLevelsOn reads a rule's levels on one owner.
func calcLevelsOn(ctx context.Context, q querier, r CalcRule, ownerID string) ([]*calcBindingRow, error) {
	by, err := calcBindingsReaching(ctx, q, calcTierOf(r.OwnerKind), ownerID, r.ID)
	if err != nil {
		return nil, err
	}
	return calcLevels(by[r.ID]), nil
}

// calcLevelsOnAll is calcLevelsOn for many owners in one statement: each
// owner's levels of rule r, an owner no binding reaches included.
func calcLevelsOnAll(ctx context.Context, q querier, r CalcRule, owners []string) (map[string][]*calcBindingRow, error) {
	t := calcTierOf(r.OwnerKind)
	rows, err := q.Query(ctx, `select o.id::text, `+t.bindingRowCols()+` from `+t.binding+` b join `+string(t.ownerTable)+` o on o.id = any($1::uuid[])
		where (b.`+t.ownerCol+` = o.id or b.`+t.broadCol+` = `+t.ownerBroadSQL("o")+`) and b.rule_id = $2::uuid
		order by o.id, b.rule_id, b.`+t.ownerCol+` is null`, owners, r.ID)
	if err != nil {
		return nil, fmt.Errorf("storage: calc bindings reaching %d owners: %w", len(owners), err)
	}
	defer rows.Close()
	by := map[string][]calcBindingRow{}
	for rows.Next() {
		var owner string
		b, err := scanCalcBindingRowAfter(rows, &owner)
		if err != nil {
			return nil, fmt.Errorf("storage: calc bindings reaching %d owners: %w", len(owners), err)
		}
		by[owner] = append(by[owner], b)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make(map[string][]*calcBindingRow, len(owners))
	for _, o := range owners {
		out[o] = calcLevels(by[o])
	}
	return out, nil
}

// effectiveCalc is r as its bindings at levels (most specific first) make it,
// through the merge every rule kind shares (overrideValue, boundOn): the
// reduce the most specific override set, else the rule's own; on is whether
// it computes there at all. An overriding reduce names its binding's version
// (reduceFrom), so it compiles once per binding edit.
func effectiveCalc(r CalcRule, levels []*calcBindingRow) (CalcRule, bool) {
	e := r
	bound := false
	reduces := make([]*rules.CalcReduce, len(levels))
	enabled := make([]*bool, len(levels))
	for i, l := range levels {
		if l == nil {
			continue
		}
		bound = true
		reduces[i], enabled[i] = l.Reduce, l.Enabled
		if l.Reduce != nil && e.reduceFrom == "" {
			e.reduceFrom = l.ID + "@" + strconv.FormatInt(l.At.UnixMicro(), 10)
		}
	}
	e.Reduce = overrideValue(r.Reduce, reduces...)
	e.Enabled = boundOn(bound, r.Enabled, enabled...)
	return e, e.Enabled
}

// calcFields names each overridable field's source at levels.
func calcFields(levels []*calcBindingRow) map[string]EffectiveField {
	bl := make([]*boundLevel, len(levels))
	for i, b := range levels {
		if b != nil {
			bl[i] = &boundLevel{level: b.Level, bindingID: b.ID, sets: map[string]bool{"enabled": b.Enabled != nil, "reduce": b.Reduce != nil}}
		}
	}
	return fieldProvenance(calcOverrideFields, bl)
}

// --- binding reads -----------------------------------------------------------

// bindingSelect reads a tier's bindings (aliased b) with their rule's name
// and their point's id, name and namespace.
func (t calcTier) bindingSelect() string {
	broad, narrow := "product", "component"
	if t.kind == rules.OwnerSystem {
		broad, narrow = "standard", "system"
	}
	return `select b.id::text, b.rule_id::text, r.name, r.namespace,
		case when b.` + t.ownerCol + ` is not null then '` + t.narrowPoint + `' else '` + t.broadPoint + `' end,
		coalesce(b.` + t.ownerCol + `, b.` + t.broadCol + `)::text, coalesce(n.name, w.name, ''), coalesce(w.namespace, ''),
		b.enabled, b.reduce, b.official, b.created_at, b.updated_at
		from ` + t.binding + ` b join ` + t.rule + ` r on r.id = b.rule_id
		left join ` + broad + ` w on w.id = b.` + t.broadCol + ` left join ` + narrow + ` n on n.id = b.` + t.ownerCol
}

func scanCalcBinding(row pgx.Row) (CalcRuleBinding, error) {
	var b CalcRuleBinding
	var reduce []byte
	if err := row.Scan(&b.ID, &b.RuleID, &b.Rule, &b.RuleNamespace, &b.Point, &b.PointID, &b.PointName, &b.PointNamespace,
		&b.Overrides.Enabled, &reduce, &b.Official, &b.CreatedAt, &b.UpdatedAt); err != nil {
		return b, err
	}
	if len(reduce) > 0 {
		var r rules.CalcReduce
		if err := json.Unmarshal(reduce, &r); err != nil {
			return b, fmt.Errorf("storage: calc binding %s reduce: %w", b.ID, err)
		}
		b.Overrides.Reduce = &r
	}
	return b, nil
}

// narrow reports whether a binding is on one owner (a component or system).
func (b CalcRuleBinding) narrow() bool { return b.Point == bindComponent || b.Point == bindSystem }

// resolveCalcBinding finds one of a rule's bindings by ref: its uuid, or its
// point written <point>:<name> (product:<name or namespace/name>,
// component:<name>, standard:<name or uuid>, system:<name>). A binding on an
// owner outside read reads as not found.
func resolveCalcBinding(ctx context.Context, q querier, t calcTier, ruleID, ref string, read scope.Set) (CalcRuleBinding, error) {
	var where string
	var arg any = ref
	kind, name, pointed := strings.Cut(ref, ":")
	broadTable := "product"
	if t.kind == rules.OwnerSystem {
		broadTable = "standard"
	}
	switch {
	case !pointed:
		if !isUUID(ref) {
			return CalcRuleBinding{}, ErrCalcRuleBindingNotFound
		}
		where = `b.id = $2::uuid`
	case kind == t.narrowPoint:
		id, err := resolveBindingOwner(ctx, q, t.ownerTable, name, read, ErrCalcRuleBindingNotFound)
		if err != nil {
			return CalcRuleBinding{}, err
		}
		where, arg = `b.`+t.ownerCol+` = $2::uuid`, id
	case kind == t.broadPoint:
		where, arg = `b.`+t.broadCol+` = (select x.id from `+refRows(broadTable, name)+` x where x.`+catalogRefCol(name)+` = $2)`, name
	default:
		return CalcRuleBinding{}, ErrCalcRuleBindingNotFound
	}
	b, err := scanCalcBinding(q.QueryRow(ctx, t.bindingSelect()+` where b.rule_id = $1::uuid and `+where, ruleID, arg))
	if errors.Is(err, pgx.ErrNoRows) {
		return b, ErrCalcRuleBindingNotFound
	}
	if err != nil {
		return b, fmt.Errorf("storage: read calc rule binding: %w", err)
	}
	if b.narrow() {
		ok, err := inScopeTree(ctx, q, t.ownerTable, b.PointID, read)
		if err != nil {
			return b, err
		}
		if !ok {
			return b, ErrCalcRuleBindingNotFound
		}
	}
	return b, nil
}

// calcRuleIDOf resolves a rule of a tier by name or uuid to its id, unlocked.
func calcRuleIDOf(ctx context.Context, q querier, t calcTier, ref string) (string, error) {
	var id string
	err := q.QueryRow(ctx, `select c.id::text from `+t.rule+` c where c.id::text = $1
		or c.id = (select e.id from `+t.inEffect+` e where e.name = $1)`, ref).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrCalcRuleNotFound
	}
	if err != nil {
		return "", fmt.Errorf("storage: read calc rule %q: %w", ref, err)
	}
	return id, nil
}

// ListCalcRuleBindings lists a rule's bindings, broad points first, each
// point by name. A binding on one owner is listed only on an owner the
// visible read scope admits.
func (p *PG) ListCalcRuleBindings(ctx context.Context, kind, rule string, visible scope.Set) ([]CalcRuleBinding, error) {
	if err := checkCalcKind(kind); err != nil {
		return nil, err
	}
	t := calcTierOf(kind)
	id, err := calcRuleIDOf(ctx, p.pool, t, rule)
	if err != nil {
		return nil, err
	}
	f := newReadFilter(t.ownerTable, visible, 2)
	rows, err := p.pool.Query(ctx, f.With+t.bindingSelect()+` where b.rule_id = $1::uuid and (b.`+t.ownerCol+` is null or `+f.Pred("b."+t.ownerCol)+`)
		order by (b.`+t.ownerCol+` is not null), coalesce(w.name, n.name), b.id`, append([]any{id}, f.Args...)...)
	if err != nil {
		return nil, fmt.Errorf("storage: list calc rule bindings: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (CalcRuleBinding, error) { return scanCalcBinding(row) })
	if err != nil {
		return nil, fmt.Errorf("storage: list calc rule bindings: %w", err)
	}
	if out == nil {
		out = []CalcRuleBinding{}
	}
	return out, nil
}

// GetCalcRuleBinding reads one of a rule's bindings by ref (its uuid or its
// point), one on an owner only when the visible read scope admits it.
func (p *PG) GetCalcRuleBinding(ctx context.Context, kind, rule, ref string, visible scope.Set) (*CalcRuleBinding, error) {
	if err := checkCalcKind(kind); err != nil {
		return nil, err
	}
	t := calcTierOf(kind)
	id, err := calcRuleIDOf(ctx, p.pool, t, rule)
	if err != nil {
		return nil, err
	}
	b, err := resolveCalcBinding(ctx, p.pool, t, id, ref, visible)
	if err != nil {
		return nil, err
	}
	return &b, nil
}

// --- binding writes ----------------------------------------------------------

// calcPoint is a calc rule binding's point, resolved and locked: its kind,
// the broad point's id (a product or standard) or the narrow one's (a
// component or system), and, for a narrow point, the owner's own broad point
// (its product, its standard; "" for a system built to none).
type calcPoint struct {
	kind, broadID, narrowID, ownerBroadID, display string
}

func (pt calcPoint) narrow() bool { return pt.narrowID != "" }

// owners is the owners a point reaches, in id order: the one owner, or every
// component of the product, every system built to the standard.
func (pt calcPoint) owners(ctx context.Context, q querier, t calcTier) ([]string, error) {
	if pt.narrow() {
		return []string{pt.narrowID}, nil
	}
	rows, err := q.Query(ctx, `select id::text from `+string(t.ownerTable)+` where `+t.broadCol+` = $1::uuid order by id`, pt.broadID)
	if err != nil {
		return nil, fmt.Errorf("storage: owners a calc binding reaches: %w", err)
	}
	return scanNames(rows, "owners a calc binding reaches")
}

// lockCalcPoint resolves and locks a spec's point before the rule's row, the
// order every rule binding write takes (calc_eval.go): the shared point
// primitives, lockPoint and resolveComponentPoint for a component rule,
// lockSystemPoint for a system rule. lockRule runs between the point's lock
// and the component point's resolution, as the event rule binding writes do.
func lockCalcPoint(ctx context.Context, tx pgx.Tx, t calcTier, pt CalcRulePoint, read, action scope.Set, lockRule func() error) (calcPoint, error) {
	if t.kind == rules.OwnerSystem {
		if pt.Product != "" || pt.Component != "" {
			return calcPoint{}, calcBindingErrs.refuse("a system calc rule binds to a standard or a system")
		}
		sp, err := lockSystemPoint(ctx, tx, pt.Standard, pt.System, read, action, calcBindingErrs)
		if err != nil {
			return calcPoint{}, err
		}
		if err := lockRule(); err != nil {
			return calcPoint{}, err
		}
		if sp.kind == bindSystem {
			return calcPoint{kind: bindSystem, narrowID: sp.systemID, ownerBroadID: sp.standardID, display: sp.display}, nil
		}
		return calcPoint{kind: bindStandard, broadID: sp.standardID, display: sp.display}, nil
	}
	if pt.Standard != "" || pt.System != "" {
		return calcPoint{}, calcBindingErrs.refuse("a component calc rule binds to a product or a component")
	}
	if err := lockPoint(ctx, tx, pt.Product, pt.Component); err != nil {
		return calcPoint{}, err
	}
	if err := lockRule(); err != nil {
		return calcPoint{}, err
	}
	cp, err := resolveComponentPoint(ctx, tx, pt.Product, pt.Component, read, action, calcBindingErrs)
	if err != nil {
		return calcPoint{}, err
	}
	if cp.kind == bindComponent {
		return calcPoint{kind: bindComponent, narrowID: cp.componentID, ownerBroadID: cp.productID, display: cp.display}, nil
	}
	return calcPoint{kind: bindProduct, broadID: cp.productID, display: cp.display}, nil
}

// fitCalcRule holds a rule to a point: a component rule's every input key is
// one the point reports (pointReports, the fit every component rule kind
// binds by); a system rule reading a member's key (a plain input, not a fold
// of its own series) needs slots for members to fill, declared by the
// standard (or, for a system, on it or its standard). A refusal names the key
// (ErrCalcRuleBindingUnfit).
func fitCalcRule(ctx context.Context, q querier, r CalcRule, pt calcPoint) error {
	if r.OwnerKind == rules.OwnerComponent {
		rp := resolvedPoint{kind: pt.kind, productID: pt.broadID, componentID: pt.narrowID, display: pt.display}
		if pt.narrow() {
			rp.productID = pt.ownerBroadID
		}
		for _, in := range r.Inputs {
			ok, err := pointReports(ctx, q, rp, in.Key)
			if err != nil {
				return err
			}
			if !ok {
				return fmt.Errorf("%w: %s does not report %q, which the rule reads (no contract declares it and no driver of it emits it)",
					ErrCalcRuleBindingUnfit, pt.display, in.Key)
			}
		}
		return nil
	}
	var member string
	for _, in := range r.Inputs {
		if in.Fold == "" {
			member = in.Key
			break
		}
	}
	if member == "" {
		return nil
	}
	var slots bool
	if err := q.QueryRow(ctx, `select exists (select 1 from system_slot sl
		where (sl.owner_kind = 'standard' and sl.standard_id = nullif($1, '')::uuid)
		   or (sl.owner_kind = 'system' and sl.system_id = nullif($2, '')::uuid))`,
		pt.broadID+pt.ownerBroadID, pt.narrowID).Scan(&slots); err != nil {
		return fmt.Errorf("storage: whether a calc binding's point declares slots: %w", err)
	}
	if !slots {
		return fmt.Errorf("%w: %s declares no slot, so no member fills one to report %q, which the rule reads from its members",
			ErrCalcRuleBindingUnfit, pt.display, member)
	}
	return nil
}

// prepareCalcOverrides validates a binding's overrides against its rule: an
// overriding reduce is an expression over the rule's inputs yielding its
// output's type, compiled as the rule's own is.
func prepareCalcOverrides(r CalcRule, ov CalcRuleOverrides) error {
	if ov.Reduce == nil {
		return nil
	}
	if strings.TrimSpace(ov.Reduce.Expr) == "" {
		return calcBindingErrs.refuse("an overriding reduce is an expression; lift the override to inherit the rule's")
	}
	if _, err := rules.CompileCalc(r.OwnerKind, typedInputs(r), *ov.Reduce, r.outputType); err != nil {
		return fmt.Errorf("%w: %w", ErrCalcRuleBindingInvalid, err)
	}
	return nil
}

// holdReduceToMemberRead holds an overriding reduce on a system rule's
// binding to the members it reads (holdOverrideToMemberRead): a reduce reads
// every member's inputs, so every slot (ErrCalcRuleReduceForbidden).
func holdReduceToMemberRead(ctx context.Context, q querier, pt calcPoint, ov CalcRuleOverrides, compRead scope.Set) error {
	if (pt.kind != bindSystem && pt.kind != bindStandard) || ov.Reduce == nil {
		return nil
	}
	return holdOverrideToMemberRead(ctx, q, pt.kind == bindStandard, pt.narrowID, nil, false, false, componentsOnly(compRead), ErrCalcRuleReduceForbidden)
}

// calcBindingVariables holds the variables an overriding reduce reads to the
// caller and the catalog where it evaluates (#3255): the owner's cascade for a
// binding on one owner, the whole catalog for one on a product or standard
// (which takes an all-scope variable read). It returns the names it reads.
func calcBindingVariables(ctx context.Context, q querier, t calcTier, pt calcPoint, ov CalcRuleOverrides, varRead scope.Set) ([]string, error) {
	if ov.Reduce == nil {
		return nil, nil
	}
	reads, err := rules.VariableReads("reduce.expr", ov.Reduce.Expr)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCalcRuleBindingInvalid, err)
	}
	return criteriaVariables(ctx, q, reads, nil, varRead, t.ownerTable, pt.narrowID, ErrCalcRuleBindingInvalid)
}

func calcOverrideArgs(ov CalcRuleOverrides) ([]any, error) {
	var reduce any
	if ov.Reduce != nil {
		b, err := json.Marshal(ov.Reduce)
		if err != nil {
			return nil, err
		}
		reduce = b
	}
	return []any{ov.Enabled, reduce}, nil
}

func mapCalcBindingWriteErr(err error) error {
	if isUniqueViolation(err) {
		return ErrCalcRuleBindingExists
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23503" {
		return calcBindingErrs.refuse("a point the binding names does not exist")
	}
	return fmt.Errorf("storage: write calc rule binding: %w", err)
}

// settleCalcBinding brings a binding write's owners in line, in its
// transaction (settleCalcOwners for the one rule): each owner it reaches that
// the rule's bindings still reach is marked, so the next tick computes it as
// the bindings now make the rule there (or drops its work where an override
// turned it off), and one they no longer reach drops its marks and work now.
func settleCalcBinding(ctx context.Context, tx pgx.Tx, t calcTier, ruleID string, owners []string) error {
	return settleCalcOwnersOf(ctx, tx, t, owners, ruleID)
}

// CreateCalcRuleBinding binds a calc rule to a point, with any overrides,
// audited. The rule must fit the point (fitCalcRule) and, enabled, share its
// output key with no other enabled rule its bindings could meet on an owner
// (checkCalcWriters). A product or standard binding takes an all-scope grant
// (ErrCalcRuleForbidden); a component or system binding the caller's update
// scope on it (read picks the refusal), and an overriding reduce on a system
// compRead over its every member (ErrCalcRuleReduceForbidden). Every owner it
// reaches is marked in the same transaction, so the rule computes over the
// values already stored.
func (p *PG) CreateCalcRuleBinding(ctx context.Context, actorID, kind, rule string, spec CalcRuleBindingSpec, read, action, compRead scope.Set) (*CalcRuleBinding, error) {
	return p.createCalcBinding(ctx, actorID, kind, rule, spec, read, action, compRead, true)
}

// createCalcBinding is CreateCalcRuleBinding, its fit check skipped when fit
// is false (a test binding a rule on a key no catalog row declares).
func (p *PG) createCalcBinding(ctx context.Context, actorID, kind, rule string, spec CalcRuleBindingSpec, read, action, compRead scope.Set, fit bool) (*CalcRuleBinding, error) {
	if err := checkCalcKind(kind); err != nil {
		return nil, err
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin bind calc rule: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	created, err := p.createCalcBindingTx(ctx, tx, actorID, kind, rule, spec, read, action, compRead, fit)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit bind calc rule: %w", err)
	}
	return created, nil
}

// createCalcBindingTx is createCalcBinding in the caller's transaction.
func (p *PG) createCalcBindingTx(ctx context.Context, tx pgx.Tx, actorID, kind, rule string, spec CalcRuleBindingSpec, read, action, compRead scope.Set, fit bool) (*CalcRuleBinding, error) {
	t := calcTierOf(kind)
	var src string
	if spec.Overrides.Reduce != nil {
		src = spec.Overrides.Reduce.Expr
	}
	// The names its override reads, then the point's rows, then the rule.
	if err := lockVariableNames(ctx, tx, src); err != nil {
		return nil, err
	}
	var r CalcRule
	pt, err := lockCalcPoint(ctx, tx, t, spec.CalcRulePoint, read, action, func() error {
		var err error
		r, err = readCalcRuleForBinding(ctx, tx, kind, rule)
		return err
	})
	if err != nil {
		return nil, err
	}
	if fit {
		if err := fitCalcRule(ctx, tx, r, pt); err != nil {
			return nil, err
		}
	}
	ov := spec.Overrides
	if err := prepareCalcOverrides(r, ov); err != nil {
		return nil, err
	}
	if err := holdReduceToMemberRead(ctx, tx, pt, ov, compRead); err != nil {
		return nil, err
	}
	vars, err := calcBindingVariables(ctx, tx, t, pt, ov, spec.VariableRead)
	if err != nil {
		return nil, err
	}
	if r.Enabled {
		if err := lockAdvisory(ctx, tx, calcGraphLock); err != nil {
			return nil, err
		}
		if err := checkCalcWriters(ctx, tx, r, calcOutputIDs(r), pt.broadID, pt.narrowID); err != nil {
			return nil, err
		}
	}
	args, err := calcOverrideArgs(ov)
	if err != nil {
		return nil, err
	}
	var id string
	if err := tx.QueryRow(ctx, `insert into `+t.binding+` (rule_id, `+t.broadCol+`, `+t.ownerCol+`, enabled, reduce)
		values ($1::uuid, nullif($2, '')::uuid, nullif($3, '')::uuid, $4, $5) returning id::text`,
		append([]any{r.ID, pt.broadID, pt.narrowID}, args...)...).Scan(&id); err != nil {
		return nil, mapCalcBindingWriteErr(err)
	}
	if err := writeVariableReads(ctx, tx, t.varRead, r.ID, id, vars); err != nil {
		return nil, err
	}
	owners, err := pt.owners(ctx, tx, t)
	if err != nil {
		return nil, err
	}
	if r.Enabled {
		if err := settleCalcBinding(ctx, tx, t, r.ID, owners); err != nil {
			return nil, err
		}
	}
	created, err := resolveCalcBinding(ctx, tx, t, r.ID, id, scope.Set{All: true})
	if err != nil {
		return nil, err
	}
	if err := writeAuditRes(ctx, tx, actorID, "create", t.binding, created.ID, nil, created); err != nil {
		return nil, err
	}
	return &created, nil
}

// calcOutputIDs is a rule's output key id on its lane's slot of the pair a
// writer check reads ([property, metric]).
func calcOutputIDs(r CalcRule) [2]any {
	if r.OutputLane == rules.LaneProperty {
		return [2]any{r.outputID, nil}
	}
	return [2]any{nil, r.outputID}
}

// lockCalcBindingForWrite resolves a binding of a rule (both by ref) for a
// write in the binding lock order: its point's rows (read unlocked first to
// learn which), then the rule, then the binding read again and its row. A
// product or standard binding takes an all-scope grant; one on an owner the
// caller's update scope on it.
func lockCalcBindingForWrite(ctx context.Context, tx pgx.Tx, t calcTier, rule, ref string, read, action scope.Set) (CalcRule, CalcRuleBinding, calcPoint, error) {
	ruleID, err := calcRuleIDOf(ctx, tx, t, rule)
	if err != nil {
		return CalcRule{}, CalcRuleBinding{}, calcPoint{}, err
	}
	pre, err := resolveCalcBinding(ctx, tx, t, ruleID, ref, read)
	if err != nil {
		return CalcRule{}, pre, calcPoint{}, err
	}
	var point CalcRulePoint
	switch pre.Point {
	case bindProduct:
		point.Product = pre.PointID
	case bindComponent:
		point.Component = pre.PointName
	case bindStandard:
		point.Standard = pre.PointID
	case bindSystem:
		point.System = pre.PointName
	}
	var r CalcRule
	pt, err := lockCalcPoint(ctx, tx, t, point, read, action, func() error {
		var err error
		r, err = readCalcRuleForBinding(ctx, tx, t.kind, ruleID)
		return err
	})
	if err != nil {
		return r, pre, pt, err
	}
	b, err := resolveCalcBinding(ctx, tx, t, r.ID, pre.ID, read)
	if err != nil {
		return r, b, pt, err
	}
	if _, err := tx.Exec(ctx, `select 1 from `+t.binding+` where id = $1::uuid for update`, b.ID); err != nil {
		return r, b, pt, fmt.Errorf("storage: lock calc rule binding: %w", err)
	}
	return r, b, pt, nil
}

// UpdateCalcRuleBinding patches a binding's overrides (an unset field is
// unchanged, a cleared one inherits again), audited. An official rule's
// bindings take overrides: override yes, edit never. A changed reduce is
// held to the rule and the caller as at create. Every owner it reaches is
// marked, so each computes as the bindings now make the rule there.
func (p *PG) UpdateCalcRuleBinding(ctx context.Context, actorID, kind, rule, binding string, patch CalcRuleBindingPatch, read, action, compRead scope.Set) (*CalcRuleBinding, error) {
	if err := checkCalcKind(kind); err != nil {
		return nil, err
	}
	t := calcTierOf(kind)
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin update calc rule binding: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if patch.Reduce.Value != nil {
		if err := lockVariableNames(ctx, tx, patch.Reduce.Value.Expr); err != nil {
			return nil, err
		}
	}
	r, old, pt, err := lockCalcBindingForWrite(ctx, tx, t, rule, binding, read, action)
	if err != nil {
		return nil, err
	}
	ov := old.Overrides
	patch.Enabled.apply(&ov.Enabled)
	patch.Reduce.apply(&ov.Reduce)
	if sameRuleJSON(ov, old.Overrides) {
		return &old, nil
	}
	var vars []string
	if patch.Reduce.Set {
		set := CalcRuleOverrides{Reduce: ov.Reduce}
		if err := prepareCalcOverrides(r, set); err != nil {
			return nil, err
		}
		if err := holdReduceToMemberRead(ctx, tx, pt, set, compRead); err != nil {
			return nil, err
		}
		if vars, err = calcBindingVariables(ctx, tx, t, pt, set, patch.VariableRead); err != nil {
			return nil, err
		}
	}
	args, err := calcOverrideArgs(ov)
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `update `+t.binding+` set enabled = $2, reduce = $3, updated_at = clock_timestamp() where id = $1::uuid`,
		append([]any{old.ID}, args...)...); err != nil {
		return nil, mapCalcBindingWriteErr(err)
	}
	if patch.Reduce.Set {
		if err := writeVariableReads(ctx, tx, t.varRead, r.ID, old.ID, vars); err != nil {
			return nil, err
		}
	}
	owners, err := pt.owners(ctx, tx, t)
	if err != nil {
		return nil, err
	}
	if r.Enabled {
		if err := settleCalcBinding(ctx, tx, t, r.ID, owners); err != nil {
			return nil, err
		}
	}
	updated, err := resolveCalcBinding(ctx, tx, t, r.ID, old.ID, scope.Set{All: true})
	if err != nil {
		return nil, err
	}
	if err := writeAuditRes(ctx, tx, actorID, "update", t.binding, old.ID, old, updated); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit update calc rule binding: %w", err)
	}
	return &updated, nil
}

// DeleteCalcRuleBinding removes a binding, audited; on every owner it reached
// that no other binding of the rule reaches, the rule's marks, kept fold
// hours and state go, and one still reached through its other level computes
// again under it.
func (p *PG) DeleteCalcRuleBinding(ctx context.Context, actorID, kind, rule, binding string, read, action scope.Set) error {
	if err := checkCalcKind(kind); err != nil {
		return err
	}
	t := calcTierOf(kind)
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin delete calc rule binding: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	r, old, pt, err := lockCalcBindingForWrite(ctx, tx, t, rule, binding, read, action)
	if err != nil {
		return err
	}
	if old.Official {
		return ErrCalcRuleBindingOfficial
	}
	owners, err := pt.owners(ctx, tx, t)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `delete from `+t.binding+` where id = $1::uuid`, old.ID); err != nil {
		return fmt.Errorf("storage: delete calc rule binding: %w", err)
	}
	if err := settleCalcBinding(ctx, tx, t, r.ID, owners); err != nil {
		return err
	}
	if err := writeAuditRes(ctx, tx, actorID, "delete", t.binding, old.ID, old, nil); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// refitCalcRuleBindings holds every binding of r to r as an edit leaves it,
// by the fit a bind takes (#3329), as the event tiers refit theirs: on
// changed inputs (inputs), each binding's point must fit them (fitCalcRule);
// on a changed shape (inputs, reduce or output), each overriding reduce must
// compile on r's inputs and output. So an edit never leaves an owner a rule no
// longer fits, or computing a reduce that no longer compiles. A refusal is a
// *RuleBindingsUnfitError naming every such binding (ErrCalcRuleInvalid),
// which the API redacts to what the caller may read.
func refitCalcRuleBindings(ctx context.Context, tx pgx.Tx, r CalcRule, inputs, shape bool) error {
	if !inputs && !shape {
		return nil
	}
	t := calcTierOf(r.OwnerKind)
	rows, err := tx.Query(ctx, t.bindingSelect()+` where b.rule_id = $1::uuid order by b.id`, r.ID)
	if err != nil {
		return fmt.Errorf("storage: calc rule %s bindings: %w", r.Name, err)
	}
	bs, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (CalcRuleBinding, error) { return scanCalcBinding(row) })
	if err != nil {
		return fmt.Errorf("storage: calc rule %s bindings: %w", r.Name, err)
	}
	u := unfitBindings{sentinel: ErrCalcRuleInvalid}
	for _, b := range bs {
		pt := calcPoint{kind: b.Point, display: b.Point + " " + b.PointName}
		ownerKind, ownerID := "", ""
		if b.narrow() {
			pt.narrowID, ownerKind, ownerID = b.PointID, string(t.ownerTable), b.PointID
			var broad *string
			if err := tx.QueryRow(ctx, `select `+t.broadCol+`::text from `+string(t.ownerTable)+` where id = $1::uuid`, b.PointID).Scan(&broad); err != nil {
				return fmt.Errorf("storage: the broad point of %s: %w", pt.display, err)
			}
			if broad != nil {
				pt.ownerBroadID = *broad
			}
		} else {
			pt.broadID = b.PointID
		}
		if inputs {
			if err := fitCalcRule(ctx, tx, r, pt); errors.Is(err, ErrCalcRuleBindingUnfit) {
				u.add(pt.display, ownerKind, ownerID, err, ErrCalcRuleBindingUnfit)
				continue
			} else if err != nil {
				return err
			}
		}
		if b.Overrides.Reduce == nil {
			continue
		}
		if _, err := rules.CompileCalc(r.OwnerKind, typedInputs(r), *b.Overrides.Reduce, r.outputType); err != nil {
			u.add(pt.display, ownerKind, ownerID, fmt.Errorf("the reduce it overrides no longer compiles against the rule: %w", err))
		}
	}
	return u.err()
}

// --- effective reads ---------------------------------------------------------

// EffectiveCalcRule is a rule as it applies at a point: Rule carries the
// merged values (Rule.Enabled is whether it computes there, Rule.CalcError
// why its merged reduce does not compile, when it does not), Fields where
// each overridable field came from, and BoundVia the points binding it there.
type EffectiveCalcRule struct {
	Rule     CalcRule
	Fields   map[string]EffectiveField
	BoundVia []string
	Here     *HereBinding
}

// effectiveCalcRules merges each bound rule's levels.
func (p *PG) effectiveCalcRules(ctx context.Context, q querier, t calcTier, by map[string][]calcBindingRow, here string) ([]EffectiveCalcRule, error) {
	ids := make([]string, 0, len(by))
	for id := range by {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	out := []EffectiveCalcRule{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := q.Query(ctx, calcRuleSelect(t)+` where c.id = any($1::uuid[]) order by c.name, c.namespace`, ids)
	if err != nil {
		return nil, fmt.Errorf("storage: read bound calc rules: %w", err)
	}
	rs, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (CalcRule, error) { return scanCalcRule(row) })
	if err != nil {
		return nil, fmt.Errorf("storage: read bound calc rules: %w", err)
	}
	for _, r := range rs {
		levels := calcLevels(by[r.ID])
		e, _ := effectiveCalc(r, levels)
		p.withCalcNotes(&e)
		var via []string
		var at *HereBinding
		for _, l := range levels {
			if l != nil {
				via = append(via, l.Level)
				if l.Level == here {
					at = &HereBinding{ID: l.ID, Official: l.Official}
				}
			}
		}
		slices.Sort(via)
		out = append(out, EffectiveCalcRule{Rule: e, Fields: calcFields(levels), BoundVia: via, Here: at})
	}
	return out, nil
}

// EffectiveCalcRulesForPoint is every calc rule bound at a broad point (a
// product, for a component rule; a standard, for a system rule), as its
// binding there makes it. A catalog read, like the point: no scope.
func (p *PG) EffectiveCalcRulesForPoint(ctx context.Context, kind, point string) ([]EffectiveCalcRule, error) {
	if err := checkCalcKind(kind); err != nil {
		return nil, err
	}
	t := calcTierOf(kind)
	var id string
	if kind == rules.OwnerSystem {
		sid, _, err := standardRef(ctx, p.pool, point)
		if err != nil {
			return nil, err
		}
		id = sid
	} else {
		err := p.pool.QueryRow(ctx, `select x.id::text from `+refRows("product", point)+` x where x.`+catalogRefCol(point)+` = $1`, point).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrTypeNotFound
		}
		if err != nil {
			return nil, fmt.Errorf("storage: read product %q: %w", point, err)
		}
	}
	rows, err := p.pool.Query(ctx, `select `+t.bindingRowCols()+` from `+t.binding+` b where b.`+t.broadCol+` = $1::uuid`, id)
	if err != nil {
		return nil, fmt.Errorf("storage: %s bindings: %w", point, err)
	}
	bs, err := pgx.CollectRows(rows, scanCalcBindingRow)
	if err != nil {
		return nil, fmt.Errorf("storage: %s bindings: %w", point, err)
	}
	by := map[string][]calcBindingRow{}
	for _, b := range bs {
		by[b.RuleID] = append(by[b.RuleID], b)
	}
	return p.effectiveCalcRules(ctx, p.pool, t, by, t.broadPoint)
}

// EffectiveCalcRulesForOwner is every calc rule bound to an owner (its own
// binding, or its product's or standard's), as those bindings make it, the
// owner (a component or system, by kind) addressed by name within the read
// scope.
func (p *PG) EffectiveCalcRulesForOwner(ctx context.Context, kind, owner string, read scope.Set) ([]EffectiveCalcRule, error) {
	if err := checkCalcKind(kind); err != nil {
		return nil, err
	}
	t := calcTierOf(kind)
	tx, err := p.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, fmt.Errorf("storage: begin effective calc rules: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var id string
	if kind == rules.OwnerSystem {
		s, err := scopedByNameInScope(ctx, tx, systemConfig, owner, "system", read)
		if err != nil {
			return nil, err
		}
		id = s.ID
	} else {
		c, err := scopedByNameInScope(ctx, tx, componentConfig, owner, componentConfig.resource, read)
		if err != nil {
			return nil, err
		}
		id = c.ID
	}
	by, err := calcBindingsReaching(ctx, tx, t, id, "")
	if err != nil {
		return nil, err
	}
	return p.effectiveCalcRules(ctx, tx, t, by, t.narrowPoint)
}
