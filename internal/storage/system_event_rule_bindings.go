package storage

import (
	"context"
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

// SystemEventRuleBinding binds a system event rule to one point (#3253): a
// standard (every system built to it) or a system. The rule applies on a
// system a binding reaches, and a binding may override the rule's enabled,
// severity, criteria and sustains there; the most specific wins, field by
// field (the system's own, then its standard's, then the rule). A system
// reached through both evaluates the rule once and raises one alarm.
type SystemEventRuleBinding struct {
	ID            string
	RuleID        string
	Rule          string
	RuleNamespace string
	// Point is which of Standard and System the binding names.
	Point             string
	StandardID        string
	Standard          string
	StandardNamespace string
	SystemID          string
	System            string
	Overrides         SystemEventRuleOverrides
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

// SystemEventRuleOverrides are a binding's overrides of its rule; nil
// inherits.
type SystemEventRuleOverrides struct {
	Enabled       *bool
	Severity      *string
	FireCriteria  *string
	ClearCriteria *string
	FireSustain   *time.Duration
	ClearSustain  *time.Duration
}

// SystemEventRuleBindingSpec is a binding to make: exactly one of Standard
// (a name or uuid) and System (a name), and any overrides.
type SystemEventRuleBindingSpec struct {
	Standard  string
	System    string
	Overrides SystemEventRuleOverrides
	// VariableRead is the caller's variable read scope (#3255): criteria
	// reading a variable need it over every owner they evaluate on
	// (ErrCriteriaVariableForbidden). It grants nothing else.
	VariableRead scope.Set
}

// SystemEventRuleBindingPatch carries an override update.
type SystemEventRuleBindingPatch struct {
	Enabled       PatchField[bool]
	Severity      PatchField[string]
	FireCriteria  PatchField[string]
	ClearCriteria PatchField[string]
	FireSustain   PatchField[time.Duration]
	ClearSustain  PatchField[time.Duration]
	// VariableRead is the caller's variable read scope (#3255): criteria
	// reading a variable need it over every owner they evaluate on
	// (ErrCriteriaVariableForbidden). It grants nothing else.
	VariableRead scope.Set
}

// The points a system event rule is bound at.
const (
	bindStandard = "standard"
	bindSystem   = "system"
)

// System event rule binding sentinels. ErrSystemEventRuleBindingUnfit wraps
// a message naming the slot the standard does not declare.
var (
	ErrSystemEventRuleBindingNotFound = errors.New("storage: system event rule binding not found")
	ErrSystemEventRuleBindingExists   = errors.New("storage: the rule is already bound there")
	ErrSystemEventRuleBindingInvalid  = errors.New("storage: system event rule binding is invalid")
	ErrSystemEventRuleBindingUnfit    = errors.New("storage: the rule does not fit there")
	// ErrSystemEventRuleCriteriaForbidden is an overriding criteria on a
	// system binding written by a caller whose component read does not
	// cover every member filling a slot it reads: it would evaluate them.
	ErrSystemEventRuleCriteriaForbidden = errors.New("storage: an overriding criteria reads members outside your component read")
)

func invalidSystemBinding(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrSystemEventRuleBindingInvalid, fmt.Sprintf(format, a...))
}

// --- the merge ---------------------------------------------------------------

// systemBindingRow is one binding as the evaluator merges it.
type systemBindingRow struct {
	ID, RuleID, Level string
	At                time.Time
	Enabled           *bool
	Severity          *string
	Fire, Clear       *string
	FireSec, ClearSec *int
}

const systemBindingRowCols = `b.id::text, b.rule_id::text, case when b.system_id is not null then 'system' else 'standard' end,
	b.updated_at, b.enabled, b.severity, b.fire_criteria, b.clear_criteria, b.fire_sustain_seconds, b.clear_sustain_seconds`

func scanSystemBindingRow(row pgx.CollectableRow) (systemBindingRow, error) {
	var b systemBindingRow
	return b, row.Scan(&b.ID, &b.RuleID, &b.Level, &b.At, &b.Enabled, &b.Severity, &b.Fire, &b.Clear, &b.FireSec, &b.ClearSec)
}

// systemBindingsReaching is the bindings reaching a system (its own, and its
// standard's), of rule ("" for every rule), by rule, most specific first.
func systemBindingsReaching(ctx context.Context, q querier, systemID, rule string) (map[string][]systemBindingRow, error) {
	rows, err := q.Query(ctx, `select `+systemBindingRowCols+` from system_event_rule_binding b join system s on s.id = $1::uuid
		where (b.system_id = s.id or b.standard_id = s.standard_id) and ($2 = '' or b.rule_id::text = $2)
		order by b.rule_id, b.system_id is null`, systemID, rule)
	if err != nil {
		return nil, fmt.Errorf("storage: bindings reaching system %s: %w", systemID, err)
	}
	bs, err := pgx.CollectRows(rows, scanSystemBindingRow)
	if err != nil {
		return nil, fmt.Errorf("storage: bindings reaching system %s: %w", systemID, err)
	}
	out := map[string][]systemBindingRow{}
	for _, b := range bs {
		out[b.RuleID] = append(out[b.RuleID], b)
	}
	return out, nil
}

// levelsOf is a rule's bindings reaching one system as the merge's levels,
// most specific first: the system's own, then its standard's, nil when
// absent.
func levelsOf(rows []systemBindingRow) []*systemBindingRow {
	levels := make([]*systemBindingRow, 2)
	for i := range rows {
		if rows[i].Level == bindSystem {
			levels[0] = &rows[i]
		} else {
			levels[1] = &rows[i]
		}
	}
	return levels
}

// overridesAt reads one override off each level, nil for an absent level.
func overridesAt[T any](levels []*systemBindingRow, get func(*systemBindingRow) *T) []*T {
	out := make([]*T, len(levels))
	for i, l := range levels {
		if l != nil {
			out[i] = get(l)
		}
	}
	return out
}

// effectiveSystemRule is r as its bindings at levels (most specific first)
// make it, through the merge both tiers share: each field the most specific
// override set, else the rule's own. on is whether the rule evaluates there.
// The copy's criteria name the bindings they came from, so they compile once
// per binding version.
func effectiveSystemRule(r SystemEventRule, levels []*systemBindingRow) (SystemEventRule, bool) {
	e := r
	bound := false
	for _, l := range levels {
		bound = bound || l != nil
	}
	e.Severity = overrideValue(r.Severity, overridesAt(levels, func(b *systemBindingRow) *string { return b.Severity })...)
	e.FireCriteria = overrideValue(r.FireCriteria, overridesAt(levels, func(b *systemBindingRow) *string { return b.Fire })...)
	e.ClearCriteria = overrideValue(r.ClearCriteria, overridesAt(levels, func(b *systemBindingRow) *string { return b.Clear })...)
	sec := func(own time.Duration, get func(*systemBindingRow) *int) time.Duration {
		v := overrideValue(-1, overridesAt(levels, get)...)
		if v < 0 {
			return own
		}
		return time.Duration(v) * time.Second
	}
	e.FireSustain = sec(r.FireSustain, func(b *systemBindingRow) *int { return b.FireSec })
	e.ClearSustain = sec(r.ClearSustain, func(b *systemBindingRow) *int { return b.ClearSec })
	from := func(get func(*systemBindingRow) *string) string {
		for _, l := range levels {
			if l != nil && get(l) != nil {
				return l.ID + "@" + strconv.FormatInt(l.At.UnixMicro(), 10)
			}
		}
		return ""
	}
	fireFrom, clearFrom := from(func(b *systemBindingRow) *string { return b.Fire }), from(func(b *systemBindingRow) *string { return b.Clear })
	if fireFrom != "" || clearFrom != "" {
		e.criteriaFrom = fireFrom + "|" + clearFrom
	}
	e.Enabled = boundOn(bound, r.Enabled, overridesAt(levels, func(b *systemBindingRow) *bool { return b.Enabled })...)
	return e, e.Enabled
}

// systemFields names each overridable field's source at levels.
func systemFields(levels []*systemBindingRow) map[string]EffectiveField {
	bl := make([]*boundLevel, len(levels))
	for i, b := range levels {
		if b == nil {
			continue
		}
		bl[i] = &boundLevel{level: b.Level, bindingID: b.ID, sets: map[string]bool{
			"enabled": b.Enabled != nil, "severity": b.Severity != nil, "fire_criteria": b.Fire != nil,
			"clear_criteria": b.Clear != nil, "fire_sustain": b.FireSec != nil, "clear_sustain": b.ClearSec != nil,
		}}
	}
	return fieldProvenance(overrideFields, bl)
}

// effectiveFingerprint is what a rule's evaluation on a system turns on:
// whether it evaluates there and, if so, its merged criteria, severity and
// sustains. A binding write ends what the rule held where it moved.
func effectiveFingerprint(e SystemEventRule, on bool) string {
	if !on {
		return "off"
	}
	return strings.Join([]string{e.FireCriteria, e.ClearCriteria, e.Severity, e.FireSustain.String(), e.ClearSustain.String()}, "\x00")
}

// --- binding reads -----------------------------------------------------------

const systemBindingSelect = `select b.id::text, b.rule_id::text, r.name, r.namespace,
	coalesce(b.standard_id::text, ''), coalesce(st.name, ''), coalesce(st.namespace, ''),
	coalesce(b.system_id::text, ''), coalesce(sy.name, ''),
	b.enabled, b.severity, b.fire_criteria, b.clear_criteria, b.fire_sustain_seconds, b.clear_sustain_seconds,
	b.created_at, b.updated_at
	from system_event_rule_binding b join system_event_rule r on r.id = b.rule_id
	left join standard st on st.id = b.standard_id left join system sy on sy.id = b.system_id`

func scanSystemBinding(row pgx.Row) (SystemEventRuleBinding, error) {
	var b SystemEventRuleBinding
	var fire, clear *int
	if err := row.Scan(&b.ID, &b.RuleID, &b.Rule, &b.RuleNamespace, &b.StandardID, &b.Standard, &b.StandardNamespace,
		&b.SystemID, &b.System, &b.Overrides.Enabled, &b.Overrides.Severity, &b.Overrides.FireCriteria, &b.Overrides.ClearCriteria,
		&fire, &clear, &b.CreatedAt, &b.UpdatedAt); err != nil {
		return b, err
	}
	b.Point = bindStandard
	if b.SystemID != "" {
		b.Point = bindSystem
	}
	for _, s := range []struct {
		sec *int
		to  **time.Duration
	}{{fire, &b.Overrides.FireSustain}, {clear, &b.Overrides.ClearSustain}} {
		if s.sec != nil {
			d := time.Duration(*s.sec) * time.Second
			*s.to = &d
		}
	}
	return b, nil
}

// resolveSystemBinding finds one of a rule's bindings by ref: its uuid, or
// its point written <point>:<name> (standard:<name or uuid>, system:<name>).
// A system binding on a system outside read reads as not found.
func resolveSystemBinding(ctx context.Context, q querier, ruleID, ref string, read scope.Set) (SystemEventRuleBinding, error) {
	var where string
	var arg any = ref
	kind, name, pointed := strings.Cut(ref, ":")
	switch {
	case !pointed:
		if !isUUID(ref) {
			return SystemEventRuleBinding{}, ErrSystemEventRuleBindingNotFound
		}
		where = `b.id = $2::uuid`
	case kind == bindSystem:
		where, arg = `sy.name = $2`, name
	case kind == bindStandard:
		where, arg = `b.standard_id = (select x.id from `+refRows("standard", name)+` x where x.`+catalogRefCol(name)+` = $2)`, name
	default:
		return SystemEventRuleBinding{}, ErrSystemEventRuleBindingNotFound
	}
	b, err := scanSystemBinding(q.QueryRow(ctx, systemBindingSelect+` where b.rule_id = $1::uuid and `+where, ruleID, arg))
	if errors.Is(err, pgx.ErrNoRows) {
		return b, ErrSystemEventRuleBindingNotFound
	}
	if err != nil {
		return b, fmt.Errorf("storage: read system event rule binding: %w", err)
	}
	if b.Point == bindSystem {
		ok, err := inScopeTree(ctx, q, systemTable, b.SystemID, read)
		if err != nil {
			return b, err
		}
		if !ok {
			return b, ErrSystemEventRuleBindingNotFound
		}
	}
	return b, nil
}

func ruleIDOf(ctx context.Context, q querier, ref string) (string, error) {
	var id string
	err := q.QueryRow(ctx, `select x.id::text from `+refRows("system_event_rule", ref)+` x where x.`+catalogRefCol(ref)+` = $1`, ref).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrSystemEventRuleNotFound
	}
	if err != nil {
		return "", fmt.Errorf("storage: read system event rule %s: %w", ref, err)
	}
	return id, nil
}

// ListSystemEventRuleBindings lists a rule's bindings, standard bindings
// first, each point by name. A system binding is listed only on a system the
// visible read scope admits.
func (p *PG) ListSystemEventRuleBindings(ctx context.Context, rule string, visible scope.Set) ([]SystemEventRuleBinding, error) {
	id, err := ruleIDOf(ctx, p.pool, rule)
	if err != nil {
		return nil, err
	}
	f := newReadFilter(systemTable, visible, 2)
	rows, err := p.pool.Query(ctx, f.With+systemBindingSelect+` where b.rule_id = $1::uuid and (b.system_id is null or `+f.Pred("b.system_id")+`)
		order by (b.system_id is not null), coalesce(st.name, sy.name), b.id`, append([]any{id}, f.Args...)...)
	if err != nil {
		return nil, fmt.Errorf("storage: list system event rule bindings: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (SystemEventRuleBinding, error) { return scanSystemBinding(row) })
	if err != nil {
		return nil, fmt.Errorf("storage: list system event rule bindings: %w", err)
	}
	if out == nil {
		out = []SystemEventRuleBinding{}
	}
	return out, nil
}

// GetSystemEventRuleBinding reads one of a rule's bindings by ref (its uuid
// or its point), a system binding only on a system the visible read scope
// admits.
func (p *PG) GetSystemEventRuleBinding(ctx context.Context, rule, ref string, visible scope.Set) (*SystemEventRuleBinding, error) {
	id, err := ruleIDOf(ctx, p.pool, rule)
	if err != nil {
		return nil, err
	}
	b, err := resolveSystemBinding(ctx, p.pool, id, ref, visible)
	if err != nil {
		return nil, err
	}
	return &b, nil
}

// --- binding writes ----------------------------------------------------------

// systemPoint is a binding's point, resolved and locked in the write's
// transaction.
type systemPoint struct {
	kind, standardID, systemID, display string
}

// lockStandardRows takes standard rows in id order, each once, in mode
// (share or update): the rows a standard binding's write and a system's
// standard change serialize on (evaluateSystemRules' lock order).
func lockStandardRows(ctx context.Context, tx pgx.Tx, mode string, ids ...string) error {
	var keep []string
	for _, id := range ids {
		if id != "" {
			keep = append(keep, id)
		}
	}
	if len(keep) == 0 {
		return nil
	}
	if _, err := tx.Exec(ctx, `select 1 from standard where id = any($1::uuid[]) order by id for `+mode, keep); err != nil {
		return fmt.Errorf("storage: lock standards: %w", err)
	}
	return nil
}

// lockSystemPoint resolves a binding's point and takes its rows first, in
// the lock order evaluateSystemRules documents: a standard's row FOR UPDATE
// (a system moving on or off it holds it FOR SHARE), or a system's row FOR
// NO KEY UPDATE (its standard change holds the same) and then its standard's
// FOR SHARE. A standard binding takes an all-scope grant
// (ErrSystemEventRuleForbidden), since it reaches every system built to the
// standard wherever it sits; a system binding the caller's update scope on
// the system (read picks the refusal). A system built to no standard has no
// slots for a rule to read (ErrSystemEventRuleBindingUnfit).
func lockSystemPoint(ctx context.Context, tx pgx.Tx, standard, system string, read, action scope.Set) (systemPoint, error) {
	if (standard == "") == (system == "") {
		return systemPoint{}, invalidSystemBinding("a binding names exactly one of standard and system")
	}
	if standard != "" {
		if !action.All {
			return systemPoint{}, ErrSystemEventRuleForbidden
		}
		id, name, err := standardRef(ctx, tx, standard)
		if errors.Is(err, ErrUnknownStandard) {
			return systemPoint{}, invalidSystemBinding("standard %q does not exist", standard)
		}
		if err != nil {
			return systemPoint{}, err
		}
		if err := lockStandardRows(ctx, tx, "update", id); err != nil {
			return systemPoint{}, err
		}
		return systemPoint{kind: bindStandard, standardID: id, display: "standard " + name}, nil
	}
	s, err := resolveScoped(ctx, tx, systemConfig, system, read, action)
	if err != nil {
		return systemPoint{}, err
	}
	var std *string
	if err := tx.QueryRow(ctx, `select standard_id::text from system where id = $1::uuid for no key update`, s.ID).Scan(&std); err != nil {
		return systemPoint{}, fmt.Errorf("storage: lock system %s: %w", s.Name, err)
	}
	if std == nil {
		return systemPoint{}, fmt.Errorf("%w: system %s is built to no standard, so it has no slots for a system event rule to read",
			ErrSystemEventRuleBindingUnfit, s.Name)
	}
	if err := lockStandardRows(ctx, tx, "share", *std); err != nil {
		return systemPoint{}, err
	}
	display, err := standardDisplay(ctx, tx, *std, s.Name)
	if err != nil {
		return systemPoint{}, err
	}
	return systemPoint{kind: bindSystem, standardID: *std, systemID: s.ID, display: display}, nil
}

// prepareSystemOverrides checks a binding's overrides on their own: each
// sustain in range and the severity a level that exists.
func prepareSystemOverrides(ctx context.Context, q querier, ov SystemEventRuleOverrides) error {
	for _, d := range []*time.Duration{ov.FireSustain, ov.ClearSustain} {
		if d != nil && (*d < 0 || *d%time.Second != 0) {
			return invalidSystemBinding("a sustain is a whole number of seconds, never negative")
		}
	}
	if ov.Severity != nil {
		var ok bool
		if err := q.QueryRow(ctx, `select exists (select 1 from severity_level where name = $1)`, *ov.Severity).Scan(&ok); err != nil {
			return fmt.Errorf("storage: check binding severity: %w", err)
		}
		if !ok {
			return invalidSystemBinding("severity level %q does not exist", *ov.Severity)
		}
	}
	for _, c := range []*string{ov.FireCriteria, ov.ClearCriteria} {
		if c != nil && strings.TrimSpace(*c) == "" {
			return invalidSystemBinding("an overriding criteria is an expression; lift the override to inherit the rule's")
		}
	}
	return nil
}

// missingSlot is the first of named a standard's slots do not hold, "" for
// none.
func missingSlot(named, declared []string) string {
	for _, s := range named {
		if !slices.Contains(declared, s) {
			return s
		}
	}
	return ""
}

// fitSystemRule holds criteria to a standard: the standard must declare every
// slot they read (else ErrSystemEventRuleBindingUnfit naming the slot), and
// they must compile against it. display names the standard in a refusal.
func fitSystemRule(ctx context.Context, q querier, standardID, display, fire, clear string) (*rules.StandardEvaluator, error) {
	named, err := rules.SlotsNamed(fire, clear)
	if err != nil {
		return nil, criteriaRefusal(ErrSystemEventRuleBindingInvalid, err)
	}
	spec, err := standardEnvSpec(ctx, q, standardID)
	if err != nil {
		return nil, err
	}
	if m := missingSlot(named, spec.Slots); m != "" {
		return nil, fmt.Errorf("%w: %s does not declare slot %q, which the rule reads", ErrSystemEventRuleBindingUnfit, display, m)
	}
	j, err := rules.CompileStandard(spec, fire, clear)
	return j, criteriaRefusal(ErrSystemEventRuleBindingInvalid, err)
}

// standardDisplay names the standard a system point is held to.
func standardDisplay(ctx context.Context, q querier, standardID, system string) (string, error) {
	var name string
	if err := q.QueryRow(ctx, `select name from standard where id = $1::uuid`, standardID).Scan(&name); err != nil {
		return "", fmt.Errorf("storage: standard %s: %w", standardID, err)
	}
	return "standard " + name + " (system " + system + "'s)", nil
}

// holdCriteriaToMemberRead refuses overriding criteria on a system binding
// unless compRead covers every member filling a slot they read: a criteria
// is an evaluation over those members' keys, so writing one is reading them
// (ErrSystemEventRuleCriteriaForbidden, naming nothing outside the scope).
func holdCriteriaToMemberRead(ctx context.Context, q querier, pt systemPoint, ov SystemEventRuleOverrides, compRead scope.Set) error {
	if pt.kind != bindSystem || (ov.FireCriteria == nil && ov.ClearCriteria == nil) || compRead.All {
		return nil
	}
	slots, err := rules.SlotsNamed(overrideValue("", ov.FireCriteria), overrideValue("", ov.ClearCriteria))
	if err != nil {
		return criteriaRefusal(ErrSystemEventRuleBindingInvalid, err)
	}
	cf := newReadFilter(componentTable, compRead, 3)
	var outside bool
	if err := q.QueryRow(ctx, cf.With+`select exists (select 1 from system_slot_assignment a
		join system_slot sl on sl.id = a.slot_id
		where a.system_id = $1::uuid and sl.name = any($2::text[]) and not `+cf.Pred("a.component_id")+`)`,
		append([]any{pt.systemID, slots}, cf.Args...)...).Scan(&outside); err != nil {
		return fmt.Errorf("storage: members an override reads: %w", err)
	}
	if outside {
		return ErrSystemEventRuleCriteriaForbidden
	}
	return nil
}

// systemsReached is the systems a point reaches, in id order.
func systemsReached(ctx context.Context, q querier, pt systemPoint) ([]string, error) {
	if pt.kind == bindSystem {
		return []string{pt.systemID}, nil
	}
	rows, err := q.Query(ctx, `select id::text from system where standard_id = $1::uuid order by id`, pt.standardID)
	if err != nil {
		return nil, fmt.Errorf("storage: systems of a standard: %w", err)
	}
	return scanNames(rows, "systems of a standard")
}

// ruleFingerprints is, per system, what a rule's evaluation there turns on
// (effectiveFingerprint): a binding write's before or after picture.
func ruleFingerprints(ctx context.Context, q querier, r SystemEventRule, systems []string) (map[string]string, error) {
	out := make(map[string]string, len(systems))
	if len(systems) == 0 {
		return out, nil
	}
	rows, err := q.Query(ctx, `select s.id::text, `+systemBindingRowCols+` from system s
		join system_event_rule_binding b on b.rule_id = $1::uuid and (b.system_id = s.id or b.standard_id = s.standard_id)
		where s.id = any($2::uuid[]) order by s.id, b.system_id is null`, r.ID, systems)
	if err != nil {
		return nil, fmt.Errorf("storage: a rule's bindings on its systems: %w", err)
	}
	by := map[string][]systemBindingRow{}
	for rows.Next() {
		var sys string
		var b systemBindingRow
		if err := rows.Scan(&sys, &b.ID, &b.RuleID, &b.Level, &b.At, &b.Enabled, &b.Severity, &b.Fire, &b.Clear, &b.FireSec, &b.ClearSec); err != nil {
			rows.Close()
			return nil, err
		}
		by[sys] = append(by[sys], b)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, s := range systems {
		out[s] = effectiveFingerprint(effectiveSystemRule(r, levelsOf(by[s])))
	}
	return out, nil
}

// settleSystemBindingWrite is a binding write's settle, in its transaction:
// on each system it reaches where the rule's evaluation moved (it stopped
// evaluating, or its criteria, severity or sustains changed), what the rule
// held ends (each firing with its clear event, each alarm with reason rule);
// every system it reaches is marked due, durably, so the next sweep evaluates
// it under the bindings as they now stand.
func (p *PG) settleSystemBindingWrite(ctx context.Context, tx pgx.Tx, actorID string, r SystemEventRule, systems []string, before map[string]string) error {
	after, err := ruleFingerprints(ctx, tx, r, systems)
	if err != nil {
		return err
	}
	var moved []string
	for _, s := range systems {
		if before[s] != after[s] {
			moved = append(moved, s)
		}
	}
	if len(moved) > 0 {
		if err := p.endSystemRuleFirings(ctx, tx, actorID, &r, moved, "its binding changed"); err != nil {
			return err
		}
	}
	if len(systems) == 0 {
		return nil
	}
	tag, err := tx.Exec(ctx, `insert into system_event_rule_due (system_id) select unnest($1::uuid[]) on conflict (system_id) do nothing`, systems)
	if err != nil {
		return fmt.Errorf("storage: mark a binding's systems due: %w", err)
	}
	standardRuleMarks.Add(tag.RowsAffected())
	return nil
}

func mapSystemBindingWriteErr(err error) error {
	if isUniqueViolation(err) {
		return ErrSystemEventRuleBindingExists
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23503" {
		return invalidSystemBinding("a level or point the binding names does not exist")
	}
	return fmt.Errorf("storage: write system event rule binding: %w", err)
}

// standardBindingOf is the rule's binding to a standard, nil when none.
func standardBindingOf(ctx context.Context, q querier, ruleID, standardID string) (*systemBindingRow, error) {
	rows, err := q.Query(ctx, `select `+systemBindingRowCols+` from system_event_rule_binding b where b.rule_id = $1::uuid and b.standard_id = $2::uuid`,
		ruleID, standardID)
	if err != nil {
		return nil, fmt.Errorf("storage: a rule's standard binding: %w", err)
	}
	bs, err := pgx.CollectRows(rows, scanSystemBindingRow)
	if err != nil || len(bs) == 0 {
		return nil, err
	}
	return &bs[0], nil
}

// fitBinding holds a binding to its point: the criteria in force where it
// binds (its own overrides, else the standard binding's for a system's, else
// the rule's) must fit the standard. It returns the evaluator of the
// binding's own overriding criteria (nil when it overrides none): its rows in
// the read index.
func fitBinding(ctx context.Context, q querier, r SystemEventRule, pt systemPoint, bindingID string, ov SystemEventRuleOverrides) (*rules.StandardEvaluator, error) {
	own := &systemBindingRow{ID: bindingID, Level: pt.kind, Fire: ov.FireCriteria, Clear: ov.ClearCriteria}
	levels := []*systemBindingRow{nil, own}
	if pt.kind == bindSystem {
		std, err := standardBindingOf(ctx, q, r.ID, pt.standardID)
		if err != nil {
			return nil, err
		}
		levels = []*systemBindingRow{own, std}
	}
	e, _ := effectiveSystemRule(r, levels)
	j, err := fitSystemRule(ctx, q, pt.standardID, pt.display, e.FireCriteria, e.ClearCriteria)
	if err != nil {
		return nil, err
	}
	if ov.FireCriteria == nil && ov.ClearCriteria == nil {
		return nil, nil
	}
	return j, nil
}

func systemOverrideArgs(ov SystemEventRuleOverrides) []any {
	sec := func(d *time.Duration) any {
		if d == nil {
			return nil
		}
		return int(*d / time.Second)
	}
	return []any{ov.Enabled, ov.Severity, ov.FireCriteria, ov.ClearCriteria, sec(ov.FireSustain), sec(ov.ClearSustain)}
}

// CreateSystemEventRuleBinding binds a rule to a standard or a system, with
// any overrides, audited. The rule must fit the point: its standard (a
// system's own standard) declares every slot the criteria in force there
// read, else ErrSystemEventRuleBindingUnfit naming the slot. A standard
// binding takes an all-scope grant (ErrSystemEventRuleForbidden); a system
// binding the caller's update scope on the system (read picks the refusal),
// and an overriding criteria on it compRead over every member filling a slot
// it reads (ErrSystemEventRuleCriteriaForbidden). Every system it reaches is
// marked due in the same transaction, so a
// condition already holding fires on the next sweep without waiting for a
// sample.
func (p *PG) CreateSystemEventRuleBinding(ctx context.Context, actorID, rule string, spec SystemEventRuleBindingSpec, read, action, compRead scope.Set) (*SystemEventRuleBinding, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin bind system event rule: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	created, err := p.createSystemBindingTx(ctx, tx, actorID, rule, spec, read, action, compRead)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit bind system event rule: %w", err)
	}
	if _, err := p.refreshStandardKeys(ctx, p.pool); err != nil {
		return nil, err
	}
	return created, nil
}

func (p *PG) createSystemBindingTx(ctx context.Context, tx pgx.Tx, actorID, rule string, spec SystemEventRuleBindingSpec, read, action, compRead scope.Set) (*SystemEventRuleBinding, error) {
	// The names its override reads (rule_variables.go), then the point's
	// rows, then the rule (its evaluating lock, then its row), the lock order
	// evaluateSystemRules documents; bindings are read after.
	if err := lockVariableNames(ctx, tx, overrideValue("", spec.Overrides.FireCriteria), overrideValue("", spec.Overrides.ClearCriteria)); err != nil {
		return nil, err
	}
	pt, err := lockSystemPoint(ctx, tx, spec.Standard, spec.System, read, action)
	if err != nil {
		return nil, err
	}
	r, err := lockSystemEventRule(ctx, tx, rule)
	if err != nil {
		return nil, err
	}
	ov := spec.Overrides
	if err := prepareSystemOverrides(ctx, tx, ov); err != nil {
		return nil, err
	}
	if err := holdCriteriaToMemberRead(ctx, tx, pt, ov, compRead); err != nil {
		return nil, err
	}
	j, err := fitBinding(ctx, tx, *r, pt, "", ov)
	if err != nil {
		return nil, err
	}
	if err := systemBindingVariables(ctx, tx, *r, pt, ov, ov, spec.VariableRead); err != nil {
		return nil, err
	}
	systems, err := systemsReached(ctx, tx, pt)
	if err != nil {
		return nil, err
	}
	before, err := ruleFingerprints(ctx, tx, *r, systems)
	if err != nil {
		return nil, err
	}
	var standardID, systemID any
	if pt.kind == bindStandard {
		standardID = pt.standardID
	} else {
		systemID = pt.systemID
	}
	var id string
	if err := tx.QueryRow(ctx, `insert into system_event_rule_binding (rule_id, standard_id, system_id,
			enabled, severity, fire_criteria, clear_criteria, fire_sustain_seconds, clear_sustain_seconds)
		values ($1::uuid, $2::uuid, $3::uuid, $4, $5, $6, $7, $8, $9) returning id::text`,
		append([]any{r.ID, standardID, systemID}, systemOverrideArgs(ov)...)...).Scan(&id); err != nil {
		return nil, mapSystemBindingWriteErr(err)
	}
	if j != nil {
		if err := writeSystemRuleReads(ctx, tx, r.ID, id, j, ownOverrideVariables(ov)); err != nil {
			return nil, err
		}
	}
	if err := p.settleSystemBindingWrite(ctx, tx, actorID, *r, systems, before); err != nil {
		return nil, err
	}
	created, err := resolveSystemBinding(ctx, tx, r.ID, id, scope.Set{All: true})
	if err != nil {
		return nil, err
	}
	if err := writeAuditRes(ctx, tx, actorID, "create", "system_event_rule_binding", created.ID, nil, created); err != nil {
		return nil, err
	}
	return &created, nil
}

// lockSystemBindingForWrite resolves a binding of a rule (both by ref) for a
// write in the lock order evaluateSystemRules documents: the binding's point
// rows (read unlocked first to learn which), then the rule, then the binding
// read again and its row. A standard binding takes an all-scope grant; a
// system binding the caller's update scope on the system
// (ErrSystemForbidden when it is readable but not writable).
func lockSystemBindingForWrite(ctx context.Context, tx pgx.Tx, rule, ref string, read, action scope.Set) (*SystemEventRule, SystemEventRuleBinding, systemPoint, error) {
	ruleID, err := ruleIDOf(ctx, tx, rule)
	if err != nil {
		return nil, SystemEventRuleBinding{}, systemPoint{}, err
	}
	pre, err := resolveSystemBinding(ctx, tx, ruleID, ref, read)
	if err != nil {
		return nil, pre, systemPoint{}, err
	}
	if pre.Point == bindStandard && !action.All {
		return nil, pre, systemPoint{}, ErrSystemEventRuleForbidden
	}
	var pt systemPoint
	if pre.Point == bindStandard {
		if err := lockStandardRows(ctx, tx, "update", pre.StandardID); err != nil {
			return nil, pre, pt, err
		}
		pt = systemPoint{kind: bindStandard, standardID: pre.StandardID, display: "standard " + pre.Standard}
	} else {
		ok, err := inScopeTree(ctx, tx, systemTable, pre.SystemID, action)
		if err != nil {
			return nil, pre, pt, err
		}
		if !ok {
			return nil, pre, pt, ErrSystemForbidden
		}
		var std *string
		if err := tx.QueryRow(ctx, `select standard_id::text from system where id = $1::uuid for no key update`, pre.SystemID).Scan(&std); err != nil {
			return nil, pre, pt, fmt.Errorf("storage: lock system %s: %w", pre.System, err)
		}
		pt = systemPoint{kind: bindSystem, systemID: pre.SystemID, display: "system " + pre.System}
		if std != nil {
			pt.standardID = *std
			if err := lockStandardRows(ctx, tx, "share", *std); err != nil {
				return nil, pre, pt, err
			}
			if pt.display, err = standardDisplay(ctx, tx, *std, pre.System); err != nil {
				return nil, pre, pt, err
			}
		}
	}
	r, err := lockSystemEventRule(ctx, tx, ruleID)
	if err != nil {
		return nil, pre, pt, err
	}
	b, err := resolveSystemBinding(ctx, tx, r.ID, pre.ID, read)
	if err != nil {
		return r, b, pt, err
	}
	if _, err := tx.Exec(ctx, `select 1 from system_event_rule_binding where id = $1::uuid for update`, b.ID); err != nil {
		return r, b, pt, fmt.Errorf("storage: lock system event rule binding: %w", err)
	}
	return r, b, pt, nil
}

// UpdateSystemEventRuleBinding patches a binding's overrides (an unset field
// is unchanged, a cleared one inherits again), audited. An official rule's
// bindings take overrides: override yes, edit never. Changed criteria are
// held to the binding's standard, as at create. Where the rule's evaluation
// moved on a system the binding reaches, what it held there ends; every
// system it reaches is marked due.
func (p *PG) UpdateSystemEventRuleBinding(ctx context.Context, actorID, rule, binding string, patch SystemEventRuleBindingPatch, read, action, compRead scope.Set) (*SystemEventRuleBinding, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin update system event rule binding: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// The names the patch's criteria read, locked first (rule_variables.go).
	if err := lockVariableNames(ctx, tx, overrideValue("", patch.FireCriteria.Value), overrideValue("", patch.ClearCriteria.Value)); err != nil {
		return nil, err
	}
	r, old, pt, err := lockSystemBindingForWrite(ctx, tx, rule, binding, read, action)
	if err != nil {
		return nil, err
	}
	ov := old.Overrides
	patch.Enabled.apply(&ov.Enabled)
	patch.Severity.apply(&ov.Severity)
	patch.FireCriteria.apply(&ov.FireCriteria)
	patch.ClearCriteria.apply(&ov.ClearCriteria)
	patch.FireSustain.apply(&ov.FireSustain)
	patch.ClearSustain.apply(&ov.ClearSustain)
	if err := prepareSystemOverrides(ctx, tx, ov); err != nil {
		return nil, err
	}
	if sameRuleJSON(ov, old.Overrides) {
		return &old, nil
	}
	criteria := patch.FireCriteria.Set || patch.ClearCriteria.Set
	var j *rules.StandardEvaluator
	if criteria {
		if pt.standardID == "" {
			return nil, fmt.Errorf("%w: %s is built to no standard, so it has no slots for a system event rule to read",
				ErrSystemEventRuleBindingUnfit, pt.display)
		}
		set := SystemEventRuleOverrides{}
		if patch.FireCriteria.Set {
			set.FireCriteria = ov.FireCriteria
		}
		if patch.ClearCriteria.Set {
			set.ClearCriteria = ov.ClearCriteria
		}
		if err := holdCriteriaToMemberRead(ctx, tx, pt, set, compRead); err != nil {
			return nil, err
		}
		if j, err = fitBinding(ctx, tx, *r, pt, old.ID, ov); err != nil {
			return nil, err
		}
		if err := systemBindingVariables(ctx, tx, *r, pt, set, ov, patch.VariableRead); err != nil {
			return nil, err
		}
	}
	systems, err := systemsReached(ctx, tx, pt)
	if err != nil {
		return nil, err
	}
	before, err := ruleFingerprints(ctx, tx, *r, systems)
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `update system_event_rule_binding set enabled = $2, severity = $3, fire_criteria = $4, clear_criteria = $5,
			fire_sustain_seconds = $6, clear_sustain_seconds = $7, updated_at = clock_timestamp()
		where id = $1::uuid`, append([]any{old.ID}, systemOverrideArgs(ov)...)...); err != nil {
		return nil, mapSystemBindingWriteErr(err)
	}
	if criteria {
		if err := writeSystemRuleReads(ctx, tx, r.ID, old.ID, j, ownOverrideVariables(ov)); err != nil {
			return nil, err
		}
	}
	if err := p.settleSystemBindingWrite(ctx, tx, actorID, *r, systems, before); err != nil {
		return nil, err
	}
	updated, err := resolveSystemBinding(ctx, tx, r.ID, old.ID, scope.Set{All: true})
	if err != nil {
		return nil, err
	}
	if err := writeAuditRes(ctx, tx, actorID, "update", "system_event_rule_binding", old.ID, old, updated); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit update system event rule binding: %w", err)
	}
	if _, err := p.refreshStandardKeys(ctx, p.pool); err != nil {
		return nil, err
	}
	return &updated, nil
}

// DeleteSystemEventRuleBinding removes a binding, audited, and ends what the
// rule held on every system it reached where its evaluation moved (each
// firing with its clear event, each alarm with reason rule); a system still
// reached through its other level is evaluated again under it.
func (p *PG) DeleteSystemEventRuleBinding(ctx context.Context, actorID, rule, binding string, read, action scope.Set) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin delete system event rule binding: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	r, old, pt, err := lockSystemBindingForWrite(ctx, tx, rule, binding, read, action)
	if err != nil {
		return err
	}
	systems, err := systemsReached(ctx, tx, pt)
	if err != nil {
		return err
	}
	before, err := ruleFingerprints(ctx, tx, *r, systems)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `delete from system_event_rule_binding where id = $1::uuid`, old.ID); err != nil {
		return fmt.Errorf("storage: delete system event rule binding: %w", err)
	}
	if err := p.settleSystemBindingWrite(ctx, tx, actorID, *r, systems, before); err != nil {
		return err
	}
	if err := writeAuditRes(ctx, tx, actorID, "delete", "system_event_rule_binding", old.ID, old, nil); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: commit delete system event rule binding: %w", err)
	}
	_, err = p.refreshStandardKeys(ctx, p.pool)
	return err
}

// checkSystemRuleBindings holds every binding of r to r as an edit leaves
// it: the criteria in force at each binding (its overrides over r's) must
// fit its standard, so a rule edit never leaves a system evaluating criteria
// that no longer compile there. A refusal names the binding
// (ErrSystemEventRuleInvalid).
func checkSystemRuleBindings(ctx context.Context, tx pgx.Tx, r SystemEventRule) error {
	rows, err := tx.Query(ctx, systemBindingSelect+` where b.rule_id = $1::uuid order by b.id`, r.ID)
	if err != nil {
		return fmt.Errorf("storage: rule %s bindings: %w", r.Name, err)
	}
	bs, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (SystemEventRuleBinding, error) { return scanSystemBinding(row) })
	if err != nil {
		return fmt.Errorf("storage: rule %s bindings: %w", r.Name, err)
	}
	for _, b := range bs {
		std, binding := b.StandardID, "standard "+b.Standard
		if b.Point == bindSystem {
			binding = "system " + b.System
			if err := tx.QueryRow(ctx, `select coalesce(standard_id::text, '') from system where id = $1::uuid`, b.SystemID).Scan(&std); err != nil {
				return fmt.Errorf("storage: standard of system %s: %w", b.System, err)
			}
			if std == "" {
				continue
			}
		}
		fire := overrideValue(r.FireCriteria, b.Overrides.FireCriteria)
		clear := overrideValue(r.ClearCriteria, b.Overrides.ClearCriteria)
		named, err := rules.SlotsNamed(fire, clear)
		if err != nil {
			return invalidSystemRule("its binding to %s no longer fits the rule: %v; change or lift it first", binding, err)
		}
		declared, err := standardSlots(ctx, tx, std)
		if err != nil {
			return err
		}
		if m := missingSlot(named, declared); m != "" {
			return invalidSystemRule("its binding to %s no longer fits the rule: the standard there does not declare slot %q; change or lift the binding first", binding, m)
		}
		spec, err := catalogEnvSpec(ctx, tx, declared)
		if err != nil {
			return err
		}
		if _, err := rules.CompileStandard(spec, fire, clear); err != nil {
			return invalidSystemRule("its binding to %s no longer fits the rule: %v; change or lift it first", binding, err)
		}
	}
	return nil
}

// --- effective reads ---------------------------------------------------------

// EffectiveSystemEventRule is a rule as it applies at a standard or a
// system: Rule carries the merged values (Rule.Enabled is whether it
// evaluates there, Rule.CompileError why its merged criteria do not compile
// against the standard there), Fields where each overridable field came
// from, and BoundVia the points binding it there (standard, system).
type EffectiveSystemEventRule struct {
	Rule     SystemEventRule
	Fields   map[string]EffectiveField
	BoundVia []string
}

// systemRulesByID reads rules by id, in name order.
func systemRulesByID(ctx context.Context, q querier, ids []string) ([]SystemEventRule, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := q.Query(ctx, `select `+systemEventRuleCols+` from system_event_rule r where r.id = any($1::uuid[]) order by r.name, r.namespace`, ids)
	if err != nil {
		return nil, fmt.Errorf("storage: read bound rules: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (SystemEventRule, error) {
		r, err := scanSystemEventRule(row)
		if err != nil {
			return SystemEventRule{}, err
		}
		return *r, nil
	})
}

// effectiveOn merges each rule's levels and compiles the merged criteria
// against the standard (none when standardID is ""), naming where each field
// came from.
func effectiveOn(ctx context.Context, q querier, standardID string, rs []SystemEventRule, by map[string][]systemBindingRow) ([]EffectiveSystemEventRule, error) {
	out := []EffectiveSystemEventRule{}
	var spec *rules.StandardEnvSpec
	if standardID != "" {
		s, err := standardEnvSpec(ctx, q, standardID)
		if err != nil {
			return nil, err
		}
		spec = &s
	}
	for _, r := range rs {
		levels := levelsOf(by[r.ID])
		e, _ := effectiveSystemRule(r, levels)
		e.CompileError = ""
		if spec == nil {
			e.CompileError = "the system is built to no standard, so the rule has no slots to read"
		} else if _, err := rules.CompileStandard(*spec, e.FireCriteria, e.ClearCriteria); err != nil {
			e.CompileError = err.Error()
		}
		var via []string
		for _, l := range levels {
			if l != nil {
				via = append(via, l.Level)
			}
		}
		slices.Sort(via)
		out = append(out, EffectiveSystemEventRule{Rule: e, Fields: systemFields(levels), BoundVia: via})
	}
	return out, nil
}

func boundSystemRuleIDs(by map[string][]systemBindingRow) []string {
	ids := make([]string, 0, len(by))
	for id := range by {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

// EffectiveSystemEventRulesForStandard is every rule bound to a standard, as
// its standard binding makes it, compiled against the standard. A catalog
// read, like the standard: no scope.
func (p *PG) EffectiveSystemEventRulesForStandard(ctx context.Context, standard string) ([]EffectiveSystemEventRule, error) {
	stdID, _, err := standardRef(ctx, p.pool, standard)
	if err != nil {
		return nil, err
	}
	rows, err := p.pool.Query(ctx, `select `+systemBindingRowCols+` from system_event_rule_binding b where b.standard_id = $1::uuid`, stdID)
	if err != nil {
		return nil, fmt.Errorf("storage: standard %s bindings: %w", standard, err)
	}
	bs, err := pgx.CollectRows(rows, scanSystemBindingRow)
	if err != nil {
		return nil, fmt.Errorf("storage: standard %s bindings: %w", standard, err)
	}
	by := map[string][]systemBindingRow{}
	for _, b := range bs {
		by[b.RuleID] = append(by[b.RuleID], b)
	}
	rs, err := systemRulesByID(ctx, p.pool, boundSystemRuleIDs(by))
	if err != nil {
		return nil, err
	}
	return effectiveOn(ctx, p.pool, stdID, rs, by)
}

// EffectiveSystemEventRulesForSystem is every rule bound to a system (its
// own binding, or its standard's), as those bindings make it, compiled
// against its standard; the system addressed by name within the read scope.
func (p *PG) EffectiveSystemEventRulesForSystem(ctx context.Context, system string, read scope.Set) ([]EffectiveSystemEventRule, error) {
	tx, err := p.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, fmt.Errorf("storage: begin effective system rules: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	s, err := scopedByNameInScope(ctx, tx, systemConfig, system, "system", read)
	if err != nil {
		return nil, err
	}
	by, err := systemBindingsReaching(ctx, tx, s.ID, "")
	if err != nil {
		return nil, err
	}
	rs, err := systemRulesByID(ctx, tx, boundSystemRuleIDs(by))
	if err != nil {
		return nil, err
	}
	std := ""
	if s.StandardID != nil {
		std = *s.StandardID
	}
	return effectiveOn(ctx, tx, std, rs, by)
}
