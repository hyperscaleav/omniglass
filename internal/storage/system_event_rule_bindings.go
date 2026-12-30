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

// SystemEventRuleBinding binds a system event rule to one point (#3253): the
// platform (every system, #3655), a standard (every system built to it) or a
// system. The rule applies on a system a binding reaches, and a binding may
// override the rule's enabled, severity, criteria and sustains there; the
// most specific wins, field by field (the system's own, then its standard's,
// then the platform's, then the rule). A system reached through several
// evaluates the rule once and raises one alarm.
type SystemEventRuleBinding struct {
	ID            string
	RuleID        string
	Rule          string
	RuleNamespace string
	// Point is which the binding names: the platform, a standard or a system.
	Point             string
	StandardID        string
	Standard          string
	StandardNamespace string
	SystemID          string
	System            string
	Overrides         SystemEventRuleOverrides
	// Official is a binding the platform ships (#3329): it takes overrides
	// and is disabled rather than deleted.
	Official  bool
	CreatedAt time.Time
	UpdatedAt time.Time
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

// SystemEventRuleBindingSpec is a binding to make: exactly one of Platform,
// Standard (a name or uuid) and System (a name), and any overrides.
type SystemEventRuleBindingSpec struct {
	Platform  bool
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
	bindPlatform = "platform"
	bindStandard = "standard"
	bindSystem   = "system"
)

// bindingReachesSQL is the predicate that a system event rule binding (alias
// b) reaches a system (alias s): bound at the platform, at the system's
// standard, or at the system itself.
func bindingReachesSQL(b, s string) string {
	return fmt.Sprintf(`(%[1]s.platform or %[1]s.system_id = %[2]s.id or %[1]s.standard_id = %[2]s.standard_id)`, b, s)
}

// System event rule binding sentinels. ErrSystemEventRuleBindingUnfit wraps
// a message naming the slot the standard does not declare.
var (
	ErrSystemEventRuleBindingNotFound = errors.New("storage: system event rule binding not found")
	ErrSystemEventRuleBindingExists   = errors.New("storage: the rule is already bound there")
	ErrSystemEventRuleBindingInvalid  = errors.New("storage: system event rule binding is invalid")
	ErrSystemEventRuleBindingUnfit    = errors.New("storage: the rule does not fit there")
	ErrSystemEventRuleBindingOfficial = errors.New("storage: a shipped binding cannot be deleted; disable it with an override")
	// ErrSystemEventRuleCriteriaForbidden is criteria written by a caller
	// whose component read, or system read for a child system in a slot
	// (#3657), does not cover every member they read: an
	// override on a system binding over the members filling a slot it reads,
	// one on a standard binding or a rule's own over every member
	// (all-scope). Writing them would evaluate them.
	ErrSystemEventRuleCriteriaForbidden = errors.New("storage: the criteria read members outside your read scope")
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
	FireUs, ClearUs   *int64
	Official          bool
}

const systemBindingRowCols = `b.id::text, b.rule_id::text,
	case when b.system_id is not null then 'system' when b.standard_id is not null then 'standard' else 'platform' end,
	b.updated_at, b.enabled, b.severity, b.fire_criteria, b.clear_criteria,
	(extract(epoch from b.fire_sustain) * 1000000)::bigint, (extract(epoch from b.clear_sustain) * 1000000)::bigint, b.official`

func scanSystemBindingRow(row pgx.CollectableRow) (systemBindingRow, error) {
	var b systemBindingRow
	return b, row.Scan(&b.ID, &b.RuleID, &b.Level, &b.At, &b.Enabled, &b.Severity, &b.Fire, &b.Clear, &b.FireUs, &b.ClearUs, &b.Official)
}

// systemBindingsReaching is the bindings reaching a system (its own, its
// standard's and the platform's), of rule ("" for every rule), by rule, most
// specific first.
func systemBindingsReaching(ctx context.Context, q querier, systemID, rule string) (map[string][]systemBindingRow, error) {
	rows, err := q.Query(ctx, `select `+systemBindingRowCols+` from system_event_rule_binding b join system s on s.id = $1::uuid
		where (b.platform or b.system_id = s.id or b.standard_id = s.standard_id) and ($2 = '' or b.rule_id::text = $2)
		order by b.rule_id, b.system_id is null, b.standard_id is null`, systemID, rule)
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
// most specific first: the system's own, then its standard's, then the
// platform's, nil when absent.
func levelsOf(rows []systemBindingRow) []*systemBindingRow {
	levels := make([]*systemBindingRow, 3)
	for i := range rows {
		switch rows[i].Level {
		case bindSystem:
			levels[0] = &rows[i]
		case bindStandard:
			levels[1] = &rows[i]
		default:
			levels[2] = &rows[i]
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
	us := func(own time.Duration, get func(*systemBindingRow) *int64) time.Duration {
		v := overrideValue(-1, overridesAt(levels, get)...)
		if v < 0 {
			return own
		}
		return time.Duration(v) * time.Microsecond
	}
	e.FireSustain = us(r.FireSustain, func(b *systemBindingRow) *int64 { return b.FireUs })
	e.ClearSustain = us(r.ClearSustain, func(b *systemBindingRow) *int64 { return b.ClearUs })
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
			"clear_criteria": b.Clear != nil, "fire_sustain": b.FireUs != nil, "clear_sustain": b.ClearUs != nil,
		}}
	}
	return fieldProvenance(overrideFields, bl)
}

// --- binding reads -----------------------------------------------------------

const systemBindingSelect = `select b.id::text, b.rule_id::text, r.name, r.namespace,
	coalesce(b.standard_id::text, ''), coalesce(st.name, ''), coalesce(st.namespace, ''),
	coalesce(b.system_id::text, ''), coalesce(sy.name, ''),
	b.enabled, b.severity, b.fire_criteria, b.clear_criteria,
	(extract(epoch from b.fire_sustain) * 1000000)::bigint, (extract(epoch from b.clear_sustain) * 1000000)::bigint,
	b.official, b.created_at, b.updated_at, b.platform
	from system_event_rule_binding b join system_event_rule r on r.id = b.rule_id
	left join standard st on st.id = b.standard_id left join system sy on sy.id = b.system_id`

func scanSystemBinding(row pgx.Row) (SystemEventRuleBinding, error) {
	var b SystemEventRuleBinding
	var fire, clear *int64
	var platform bool
	if err := row.Scan(&b.ID, &b.RuleID, &b.Rule, &b.RuleNamespace, &b.StandardID, &b.Standard, &b.StandardNamespace,
		&b.SystemID, &b.System, &b.Overrides.Enabled, &b.Overrides.Severity, &b.Overrides.FireCriteria, &b.Overrides.ClearCriteria,
		&fire, &clear, &b.Official, &b.CreatedAt, &b.UpdatedAt, &platform); err != nil {
		return b, err
	}
	switch {
	case platform:
		b.Point = bindPlatform
	case b.SystemID != "":
		b.Point = bindSystem
	default:
		b.Point = bindStandard
	}
	b.Overrides.FireSustain, b.Overrides.ClearSustain = microsDuration(fire), microsDuration(clear)
	return b, nil
}

// resolveSystemBinding finds one of a rule's bindings by ref: its uuid, or
// its point written <point>:<name> (standard:<name or uuid>, system:<name>),
// or platform. A system binding on a system outside read reads as not found.
func resolveSystemBinding(ctx context.Context, q querier, ruleID, ref string, read scope.Set) (SystemEventRuleBinding, error) {
	var where string
	var arg any = ref
	kind, name, pointed := strings.Cut(ref, ":")
	switch {
	case ref == bindPlatform:
		where = `b.platform and $2::text <> ''`
	case !pointed:
		if !isUUID(ref) {
			return SystemEventRuleBinding{}, ErrSystemEventRuleBindingNotFound
		}
		where = `b.id = $2::uuid`
	case kind == bindSystem:
		id, err := resolveBindingOwner(ctx, q, systemTable, name, read, ErrSystemEventRuleBindingNotFound)
		if err != nil {
			return SystemEventRuleBinding{}, err
		}
		where, arg = `b.system_id = $2::uuid`, id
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

// lockEventSystemPoint is lockSystemPoint for a system event rule, which may
// also bind at the platform (#3655): every system, now and later, so it takes
// an all-scope grant (ErrSystemEventRuleForbidden) and locks no point row. A
// system built to no standard is a point too: its rule reads its own slots.
func lockEventSystemPoint(ctx context.Context, tx pgx.Tx, platform bool, standard, system string, read, action scope.Set) (systemPoint, error) {
	if !platform {
		return lockSystemPoint(ctx, tx, standard, system, read, action, systemEventBindingErrs)
	}
	if standard != "" || system != "" {
		return systemPoint{}, invalidSystemBinding("a binding names exactly one of the platform, a standard and a system")
	}
	if !action.All {
		return systemPoint{}, ErrSystemEventRuleForbidden
	}
	return systemPoint{kind: bindPlatform, display: "the platform"}, nil
}

// prepareSystemOverrides checks a binding's overrides on their own: each
// sustain in range and the severity a level that exists.
func prepareSystemOverrides(ctx context.Context, q querier, ov SystemEventRuleOverrides) error {
	for _, d := range []*time.Duration{ov.FireSustain, ov.ClearSustain} {
		if d == nil {
			continue
		}
		if why := sustainProblem(*d); why != "" {
			return invalidSystemBinding("%s", why)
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

// pointEnvSpec is what criteria compile against at a point: a standard's
// slots, a system's (its standard's and its own), or, at the platform, none,
// since no slot is on every system.
func pointEnvSpec(ctx context.Context, q querier, pt systemPoint) (rules.StandardEnvSpec, error) {
	switch pt.kind {
	case bindPlatform:
		return catalogEnvSpec(ctx, q, []string{})
	case bindStandard:
		return standardEnvSpec(ctx, q, pt.standardID)
	}
	return systemEnvSpec(ctx, q, pt.systemID)
}

// fitSystemRule holds criteria to a point: the point must have every slot
// they read (else ErrSystemEventRuleBindingUnfit naming the slot; at the
// platform, any slot, since no slot is on every system), they must compile
// there, and they must read no health. display names the point in a refusal.
func fitSystemRule(ctx context.Context, q querier, pt systemPoint, ruleID, name, fire, clear string) (*rules.StandardEvaluator, error) {
	named, err := rules.SlotsNamed(fire, clear)
	if err != nil {
		return nil, criteriaRefusal(ErrSystemEventRuleBindingInvalid, err)
	}
	if pt.kind == bindPlatform && len(named) > 0 {
		return nil, fmt.Errorf("%w: the rule reads slot %q, and no slot is on every system; criteria in force at the platform read only members, unslotted, slots and system",
			ErrSystemEventRuleBindingUnfit, named[0])
	}
	spec, err := pointEnvSpec(ctx, q, pt)
	if err != nil {
		return nil, err
	}
	if m := missingSlot(named, spec.Slots); m != "" {
		return nil, fmt.Errorf("%w: %s does not declare slot %q, which the rule reads", ErrSystemEventRuleBindingUnfit, pt.display, m)
	}
	j, err := rules.CompileStandard(spec, fire, clear)
	if err != nil {
		return j, criteriaRefusal(ErrSystemEventRuleBindingInvalid, err)
	}
	if err := refuseHealthRead(ErrSystemEventRuleBindingInvalid, j); err != nil {
		return j, err
	}
	return j, refuseHealthFold(ctx, q, ErrSystemEventRuleBindingInvalid, ruleID, name, j)
}

// standardDisplay names the standard a system point is held to.
func standardDisplay(ctx context.Context, q querier, standardID, system string) (string, error) {
	var name string
	if err := q.QueryRow(ctx, `select name from standard where id = $1::uuid`, standardID).Scan(&name); err != nil {
		return "", fmt.Errorf("storage: standard %s: %w", standardID, err)
	}
	return "standard " + name + " (system " + system + "'s)", nil
}

// holdCriteriaToMemberRead holds overriding criteria to the members they read
// (holdOverrideToMemberRead): those filling the slots the criteria name, or,
// for criteria reading a list over the system (members, unslotted, slots),
// every member of it, and every service in a slot of it
// (ErrSystemEventRuleCriteriaForbidden).
func holdCriteriaToMemberRead(ctx context.Context, q querier, pt systemPoint, ov SystemEventRuleOverrides, read memberRead) error {
	if ov.FireCriteria == nil && ov.ClearCriteria == nil {
		return nil
	}
	fire, clear := overrideValue("", ov.FireCriteria), overrideValue("", ov.ClearCriteria)
	slots, err := rules.SlotsNamed(fire, clear)
	if err != nil {
		return criteriaRefusal(ErrSystemEventRuleBindingInvalid, err)
	}
	if slots == nil {
		slots = []string{}
	}
	whole := rules.ReadsWholeSystem(fire, clear)
	if whole {
		slots = nil
	}
	return holdOverrideToMemberRead(ctx, q, pt.kind != bindSystem, pt.systemID, slots, whole, true, read, ErrSystemEventRuleCriteriaForbidden)
}

// systemsReached is the systems a point reaches, in id order.
func systemsReached(ctx context.Context, q querier, pt systemPoint) ([]string, error) {
	if pt.kind == bindSystem {
		return []string{pt.systemID}, nil
	}
	rows, err := q.Query(ctx, `select id::text from system where $1::text = '' or standard_id = $1::uuid order by id`, pt.standardID)
	if err != nil {
		return nil, fmt.Errorf("storage: systems of a standard: %w", err)
	}
	return scanNames(rows, "systems of a standard")
}

// effectiveAt is a rule as the bindings reaching one system make it there,
// and whether it evaluates there at all.
type effectiveAt struct {
	rule SystemEventRule
	on   bool
}

// ruleFingerprints is, per system, the rule as its bindings make it there
// (effectiveSystemRule): a write's before or after picture.
func ruleFingerprints(ctx context.Context, q querier, r SystemEventRule, systems []string) (map[string]effectiveAt, error) {
	out := make(map[string]effectiveAt, len(systems))
	if len(systems) == 0 {
		return out, nil
	}
	rows, err := q.Query(ctx, `select s.id::text, `+systemBindingRowCols+` from system s
		join system_event_rule_binding b on b.rule_id = $1::uuid and (b.platform or b.system_id = s.id or b.standard_id = s.standard_id)
		where s.id = any($2::uuid[]) order by s.id, b.system_id is null`, r.ID, systems)
	if err != nil {
		return nil, fmt.Errorf("storage: a rule's bindings on its systems: %w", err)
	}
	by := map[string][]systemBindingRow{}
	for rows.Next() {
		var sys string
		var b systemBindingRow
		if err := rows.Scan(&sys, &b.ID, &b.RuleID, &b.Level, &b.At, &b.Enabled, &b.Severity, &b.Fire, &b.Clear, &b.FireUs, &b.ClearUs, &b.Official); err != nil {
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
		e, on := effectiveSystemRule(r, levelsOf(by[s]))
		out[s] = effectiveAt{rule: e, on: on}
	}
	return out, nil
}

// settleSystemBindingWrite is a binding write's settle, in its transaction:
// the rule as it now applies on each system it reaches is settled against
// what it held there (settleSystemRule).
func (p *PG) settleSystemBindingWrite(ctx context.Context, tx pgx.Tx, actorID string, r SystemEventRule, systems []string, before map[string]effectiveAt) error {
	after, err := ruleFingerprints(ctx, tx, r, systems)
	if err != nil {
		return err
	}
	return p.settleSystemRule(ctx, tx, actorID, systems, before, after, "its binding changed")
}

// settleSystemRule brings what a rule holds on each of systems in line with
// a write that moved it from before to after there (#3333), as a component
// event rule's write settles (settleRuleWrite), so an edit never ends and
// reopens what still holds: where it stopped evaluating, what it held ends
// (each firing with its clear event, each alarm with reason rule, why
// saying which write); where its criteria or sustains changed, its streaks
// start over, and where they read other slots, what it held ends (reason
// rule: the firings were about other members); where its severity turned
// off, each alarm it holds open resolves and the firing stays, and where it
// turned on, each firing is evaluated first (one no longer held clears) and
// each left opens its alarm, neither writing a transition; a change from one level to another
// leaves an open alarm at the level it was raised at. Every system is then
// marked due, durably, so the next tick evaluates it under the rule as it
// now applies: a firing whose condition still holds is kept, one that no
// longer holds clears as resolved. The caller holds the rule's evaluating
// lock exclusive.
//
// The clears' health recomputes are deferred to one at the end, over every
// system the settle touched, so the health locks are taken once, in the one
// global order, never a later system's after an earlier one's locations
// (#3489): a platform binding reaches every system.
func (p *PG) settleSystemRule(ctx context.Context, tx pgx.Tx, actorID string, systems []string, before, after map[string]effectiveAt, why string) error {
	if len(systems) == 0 {
		return nil
	}
	tag, err := tx.Exec(ctx, `insert into system_event_rule_due (system_id, by_change) select distinct unnest($1::uuid[]), true`, systems)
	if err != nil {
		return fmt.Errorf("storage: mark a rule's systems due: %w", err)
	}
	standardRuleMarks.Add(tag.RowsAffected())
	outer := ctx
	var deferred *healthDeferral
	if d := deferredHealthFrom(ctx); d == nil || d.flushed {
		ctx, deferred = deferHealth(ctx)
	}
	for _, s := range systems {
		b, a := before[s], after[s]
		r := a.rule
		if !a.on {
			if err := p.endSystemRuleFirings(ctx, tx, actorID, &r, []string{s}, why); err != nil {
				return err
			}
			continue
		}
		criteriaMoved := b.rule.FireCriteria != r.FireCriteria || b.rule.ClearCriteria != r.ClearCriteria
		if !b.on || criteriaMoved || b.rule.FireSustain != r.FireSustain || b.rule.ClearSustain != r.ClearSustain {
			if _, err := tx.Exec(ctx, `delete from system_event_rule_state where rule_id = $1::uuid and system_id = $2::uuid`, r.ID, s); err != nil {
				return fmt.Errorf("storage: reset rule %s streaks on %s: %w", r.Name, s, err)
			}
		}
		if b.on && criteriaMoved {
			// A firing is about the members of the slots the rule reads: an
			// edit that reads other slots is about other members, so what
			// the rule held ends as the rule's, not as a member leaving.
			moved, err := slotsReadMoved(ctx, tx, s, b.rule, r)
			if err != nil {
				return err
			}
			if moved {
				if err := p.endSystemRuleFirings(ctx, tx, actorID, &r, []string{s}, "its rule's slots changed"); err != nil {
					return err
				}
				continue
			}
		}
		if b.on && b.rule.Severity == "" && r.Severity != "" {
			// Evaluate before the severity reaches the firings, as a
			// component rule's edit primes first: a firing the edited rule
			// no longer holds ends, and raises no alarm.
			if err := p.evaluateHeldFirings(ctx, tx, b.rule, r, s); err != nil {
				return err
			}
		}
		if b.on && (b.rule.Severity == "") != (r.Severity == "") {
			if err := p.settleSystemSeverity(ctx, tx, actorID, r, s); err != nil {
				return err
			}
		}
	}
	if deferred != nil {
		return deferred.flush(outer, p, tx)
	}
	return nil
}

// compileOn compiles a rule's criteria against a system's slots: nil when
// they do not compile there (the rule evaluates nothing on it).
func compileOn(ctx context.Context, q querier, systemID string, r SystemEventRule) (*rules.StandardEvaluator, error) {
	spec, err := systemEnvSpec(ctx, q, systemID)
	if err != nil {
		return nil, err
	}
	j, err := rules.CompileStandard(spec, r.FireCriteria, r.ClearCriteria)
	if err != nil {
		return nil, nil
	}
	return j, nil
}

// slotsReadMoved reports whether a rule as it applies on a system reads
// other slots after a write than before; false when either does not compile
// there (one that no longer does is the sweep's to release).
func slotsReadMoved(ctx context.Context, q querier, systemID string, before, after SystemEventRule) (bool, error) {
	jb, err := compileOn(ctx, q, systemID, before)
	if err != nil || jb == nil {
		return false, err
	}
	ja, err := compileOn(ctx, q, systemID, after)
	if err != nil || ja == nil {
		return false, err
	}
	return !slices.Equal(jb.SlotsRead(), ja.SlotsRead()), nil
}

// evaluateHeldFirings evaluates, in a write's transaction, each firing a
// rule holds on a system with no alarm, under the rule as the write made it
// but as the informational rule it was (prior's severity): a firing whose
// condition no longer holds clears as resolved, the step a sweep takes. The
// caller holds the rule's evaluating lock exclusive, so no sweep evaluates
// the rule meanwhile.
func (p *PG) evaluateHeldFirings(ctx context.Context, tx pgx.Tx, prior, r SystemEventRule, systemID string) error {
	j, err := compileOn(ctx, tx, systemID, r)
	if err != nil || j == nil {
		return err
	}
	held, err := heldOn(ctx, tx, systemID)
	if err != nil {
		return err
	}
	slots, err := p.systemRuleSlots(ctx, tx, systemID)
	if err != nil {
		return err
	}
	vctx, sink := withManagerSink(ctx)
	values, err := p.memberValues(vctx, tx, componentIDsOf(j, slots), childrenIn(slots), j)
	if err != nil {
		return err
	}
	er := []evaluatedRule{{r, j}}
	if readsAlarms(er) {
		if err := markEffects(ctx, tx, slots); err != nil {
			return err
		}
	}
	props, metrics := systemKeysRead(er)
	own, err := p.systemOwnValues(vctx, tx, []string{systemID}, props, metrics)
	if err != nil {
		return err
	}
	var vars map[string]float64
	if len(j.Variables()) > 0 {
		if vars, err = ownerVariables(ctx, tx, "", systemID); err != nil {
			return err
		}
	}
	now, err := dbNow(ctx, tx)
	if err != nil {
		return err
	}
	informational := r
	informational.Severity = prior.Severity
	held1 := evaluatedRule{informational, j}
	lost, err := p.removedFrom(ctx, tx, []string{systemID}, map[string][]evaluatedRule{systemID: er}, map[string]map[string]*ruleSlot{systemID: slots})
	if err != nil {
		return err
	}
	for _, b := range fillsOf(j, slots, values, own[systemID], lost.on(systemID)) {
		if b.gone || b.missing != "" {
			continue
		}
		b.managers = sink.of(b, j, systemID)
		identity := b.identity(j.SlotsRead())
		h, ok := held[standardRuleDedup(r.ID, identity)]
		if !ok || !h.firing || h.alarmID != "" {
			continue
		}
		action, _, err := j.DecideFill(b.fill, vars)
		if err != nil {
			continue
		}
		if err := p.stepStandardRule(ctx, tx, ownerRef{ID: systemID}, held1, b, identity, h, action, vars, now); err != nil {
			return err
		}
	}
	return nil
}

// settleSystemSeverity carries a rule's severity, turned on or off on one
// system, to what it holds there: turned off, each alarm it holds open
// resolves and its firing stays; turned on, each firing with no open alarm
// opens one at the new severity, naming the event from when the rule fired
// (systemFiringEvent). Neither writes a fire or clear event: the firing did not
// move.
func (p *PG) settleSystemSeverity(ctx context.Context, tx pgx.Tx, actorID string, r SystemEventRule, systemID string) error {
	held, err := heldOn(ctx, tx, systemID)
	if err != nil {
		return err
	}
	keys := make([]string, 0, len(held))
	for k, h := range held {
		if h.ruleID == r.ID {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	sys := ownerRef{ID: systemID}
	for _, k := range keys {
		h := held[k]
		switch {
		case r.Severity == "" && h.alarmID != "":
			if _, err := p.clearSystemAlarmTx(ctx, tx, actorID, sys, h.alarmID, ClearReasonRule, "its rule's severity was turned off"); err != nil {
				return err
			}
		case r.Severity != "" && h.alarmID == "" && h.firing:
			slots := identitySlots(h.identity)
			fired, err := systemFiringEvent(ctx, tx, &r, systemID, h.identity)
			if err != nil {
				return err
			}
			if fired == 0 {
				continue
			}
			id := r.ID
			if _, _, err := p.raiseSystemAlarmTx(ctx, tx, actorID, sys, SystemAlarmSpec{Severity: r.Severity, Message: standardRuleMessage(r),
				DedupKey: standardRuleDedup(r.ID, h.identity), Slots: slots, StandardRuleID: &id,
				ask: &rootAsk{systemID, r.Name, h.identity, r.FireCriteria, slots}}, alarmOpening{eventID: fired}); err != nil {
				return err
			}
		}
	}
	return nil
}

// identitySlots reads a fill's identity (slot=member,...) back into the
// alarm slots it names: none for a rule on the whole system, whose alarm the
// next evaluation names.
func identitySlots(identity string) []AlarmSlot {
	var out []AlarmSlot
	for _, part := range strings.Split(identity, ",") {
		if slot, comp, ok := strings.Cut(part, "="); ok {
			out = append(out, AlarmSlot{Slot: slot, ComponentID: comp})
		}
	}
	return out
}

// systemRuleBindingsLockKey is a rule's bindings lock (#3655): every write
// of one of the rule's bindings takes it exclusive, at level 1 of
// evaluateSystemRules' lock order, right after its point's rows, so whether
// the rule is bound at the platform holds still for the write.
func systemRuleBindingsLockKey(ruleID string) string { return "system-event-rule-bindings:" + ruleID }

// maxSystemLocks is the most systems a binding write locks one by one.
const maxSystemLocks = 1000

// lockRuleForBindingWrite takes a rule for a write of one of its bindings at
// pt, after the point's rows: its bindings lock, then either its evaluating
// lock exclusive and its row FOR UPDATE, or, for a standard or system
// binding of a rule bound at the platform, the evaluating lock of each
// system the binding reaches, in id order, and its row FOR KEY SHARE. A rule
// bound at the platform is held shared by every system's evaluation, so
// taking it exclusive to change one system's or one standard's binding would
// hold up the rule rounds of every system (#3655); the systems' locks keep
// out only the evaluations the write changes. A standard of more than
// maxSystemLocks systems takes the rule's lock after all: one lock a system
// would run Postgres's lock table out (#3697).
func (p *PG) lockRuleForBindingWrite(ctx context.Context, tx pgx.Tx, ruleID string, pt systemPoint) (*SystemEventRule, error) {
	if err := lockAdvisory(ctx, tx, systemRuleBindingsLockKey(ruleID)); err != nil {
		return nil, err
	}
	narrow := false
	if pt.kind != bindPlatform && !p.wideBindingWrites {
		if err := tx.QueryRow(ctx, `select exists (select 1 from system_event_rule_binding where rule_id = $1::uuid and platform)`,
			ruleID).Scan(&narrow); err != nil {
			return nil, fmt.Errorf("storage: is rule %s bound at the platform: %w", ruleID, err)
		}
	}
	var systems []string
	if narrow {
		var err error
		if systems, err = systemsReached(ctx, tx, pt); err != nil {
			return nil, err
		}
	}
	if !narrow || len(systems) > maxSystemLocks {
		r, err := lockSystemEventRule(ctx, tx, ruleID)
		if err == nil && p.bindingWriteHook != nil {
			err = p.bindingWriteHook(ruleID)
		}
		return r, err
	}
	keys := make([]string, len(systems))
	for i, id := range systems {
		keys[i] = standardRulesSystemLockKey(id)
	}
	// The keys sort as the systems' ids do (a common prefix).
	if _, err := tx.Exec(ctx, `select pg_advisory_xact_lock(hashtextextended(k, 0)) from unnest($1::text[]) as k`, keys); err != nil {
		return nil, fmt.Errorf("storage: lock %d systems for a binding write: %w", len(systems), err)
	}
	r, err := getSystemEventRuleLocked(ctx, tx, ruleID, " for key share")
	if err == nil && p.bindingWriteHook != nil {
		err = p.bindingWriteHook(ruleID)
	}
	return r, err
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

// standardBindingOf is the rule's binding to a standard ("" for the
// platform's), nil when none.
func standardBindingOf(ctx context.Context, q querier, ruleID, standardID string) (*systemBindingRow, error) {
	if standardID == "" {
		return nil, nil
	}
	return bindingRowWhere(ctx, q, `b.rule_id = $1::uuid and b.standard_id = $2::uuid`, ruleID, standardID)
}

// platformBindingOf is the rule's binding at the platform, nil when none.
func platformBindingOf(ctx context.Context, q querier, ruleID string) (*systemBindingRow, error) {
	return bindingRowWhere(ctx, q, `b.rule_id = $1::uuid and b.platform`, ruleID)
}

// bindingRowWhere is the one binding where holds, nil when none.
func bindingRowWhere(ctx context.Context, q querier, where string, args ...any) (*systemBindingRow, error) {
	rows, err := q.Query(ctx, `select `+systemBindingRowCols+` from system_event_rule_binding b where `+where, args...)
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
// binds (its own overrides, else those of the levels above it: a system's
// standard's binding, then the platform's, else the rule's) must fit there
// (fitSystemRule). It returns the evaluator of the binding's own overriding
// criteria (nil when it overrides none): its rows in the read index.
func fitBinding(ctx context.Context, q querier, r SystemEventRule, pt systemPoint, bindingID string, ov SystemEventRuleOverrides) (*rules.StandardEvaluator, error) {
	own := &systemBindingRow{ID: bindingID, Level: pt.kind, Fire: ov.FireCriteria, Clear: ov.ClearCriteria}
	levels := []*systemBindingRow{nil, nil, own}
	if pt.kind != bindPlatform {
		plat, err := platformBindingOf(ctx, q, r.ID)
		if err != nil {
			return nil, err
		}
		levels = []*systemBindingRow{nil, own, plat}
		if pt.kind == bindSystem {
			std, err := standardBindingOf(ctx, q, r.ID, pt.standardID)
			if err != nil {
				return nil, err
			}
			levels = []*systemBindingRow{own, std, plat}
		}
	}
	e, _ := effectiveSystemRule(r, levels)
	j, err := fitSystemRule(ctx, q, pt, r.ID, r.Name, e.FireCriteria, e.ClearCriteria)
	if err != nil {
		return nil, err
	}
	if ov.FireCriteria == nil && ov.ClearCriteria == nil {
		return nil, nil
	}
	return j, nil
}

func systemOverrideArgs(ov SystemEventRuleOverrides) []any {
	us := func(d *time.Duration) any {
		if d == nil {
			return nil
		}
		return d.Microseconds()
	}
	return []any{ov.Enabled, ov.Severity, ov.FireCriteria, ov.ClearCriteria, us(ov.FireSustain), us(ov.ClearSustain)}
}

// CreateSystemEventRuleBinding binds a rule to a standard or a system, with
// any overrides, audited. The rule must fit the point: its standard (a
// system's own standard) declares every slot the criteria in force there
// read, else ErrSystemEventRuleBindingUnfit naming the slot. A standard
// binding takes an all-scope grant (ErrSystemEventRuleForbidden); a system
// binding the caller's update scope on the system (read picks the refusal),
// and an overriding criteria on it compRead over every component, and read
// over every child system, filling a slot it reads (ErrSystemEventRuleCriteriaForbidden). Every system it reaches is
// marked due in the same transaction, so a
// condition already holding fires on the next tick without waiting for a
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
	// rows, then the rule (lockRuleForBindingWrite), the lock order
	// evaluateSystemRules documents; bindings are read after.
	if err := lockVariableNames(ctx, tx, overrideValue("", spec.Overrides.FireCriteria), overrideValue("", spec.Overrides.ClearCriteria)); err != nil {
		return nil, err
	}
	pt, err := lockEventSystemPoint(ctx, tx, spec.Platform, spec.Standard, spec.System, read, action)
	if err != nil {
		return nil, err
	}
	// A platform binding reads every member of every system, now and later:
	// an all-scope component read too, and an all-scope system read for the
	// child systems among them (#3657).
	if pt.kind == bindPlatform && !(compRead.All && read.All) {
		return nil, ErrSystemEventRuleCriteriaForbidden
	}
	ruleID, err := ruleIDOf(ctx, tx, rule)
	if err != nil {
		return nil, err
	}
	r, err := p.lockRuleForBindingWrite(ctx, tx, ruleID, pt)
	if err != nil {
		return nil, err
	}
	ov := spec.Overrides
	if err := prepareSystemOverrides(ctx, tx, ov); err != nil {
		return nil, err
	}
	if err := holdCriteriaToMemberRead(ctx, tx, pt, ov, memberRead{compRead, read}); err != nil {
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
	switch pt.kind {
	case bindStandard:
		standardID = pt.standardID
	case bindSystem:
		systemID = pt.systemID
	}
	var id string
	if err := tx.QueryRow(ctx, `insert into system_event_rule_binding (rule_id, standard_id, system_id,
			enabled, severity, fire_criteria, clear_criteria, fire_sustain, clear_sustain, platform)
		values ($1::uuid, $2::uuid, $3::uuid, $4, $5, $6, $7, make_interval(secs => $8::float8 / 1000000), make_interval(secs => $9::float8 / 1000000), $10)
		returning id::text`,
		append(append([]any{r.ID, standardID, systemID}, systemOverrideArgs(ov)...), pt.kind == bindPlatform)...).Scan(&id); err != nil {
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
// rows (read unlocked first to learn which), then the rule
// (lockRuleForBindingWrite), then the binding read again and its row. A
// platform or standard binding takes an all-scope grant; a system binding
// the caller's update scope on the system (ErrSystemForbidden when it is
// readable but not writable).
func (p *PG) lockSystemBindingForWrite(ctx context.Context, tx pgx.Tx, rule, ref string, read, action scope.Set) (*SystemEventRule, SystemEventRuleBinding, systemPoint, error) {
	ruleID, err := ruleIDOf(ctx, tx, rule)
	if err != nil {
		return nil, SystemEventRuleBinding{}, systemPoint{}, err
	}
	pre, err := resolveSystemBinding(ctx, tx, ruleID, ref, read)
	if err != nil {
		return nil, pre, systemPoint{}, err
	}
	if pre.Point != bindSystem && !action.All {
		return nil, pre, systemPoint{}, ErrSystemEventRuleForbidden
	}
	var pt systemPoint
	if pre.Point == bindPlatform {
		pt = systemPoint{kind: bindPlatform, display: "the platform"}
	} else if pre.Point == bindStandard {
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
	r, err := p.lockRuleForBindingWrite(ctx, tx, ruleID, pt)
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
	r, old, pt, err := p.lockSystemBindingForWrite(ctx, tx, rule, binding, read, action)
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
		set := SystemEventRuleOverrides{}
		if patch.FireCriteria.Set {
			set.FireCriteria = ov.FireCriteria
		}
		if patch.ClearCriteria.Set {
			set.ClearCriteria = ov.ClearCriteria
		}
		if err := holdCriteriaToMemberRead(ctx, tx, pt, set, memberRead{compRead, read}); err != nil {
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
			fire_sustain = make_interval(secs => $6::float8 / 1000000), clear_sustain = make_interval(secs => $7::float8 / 1000000),
			updated_at = clock_timestamp()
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

// DeleteSystemEventRuleBinding removes a binding, audited, and settles each
// system it reached in place (settleSystemRule): where the rule no longer
// applies, what it held ends (each firing with its clear event, each alarm
// with reason rule); a system still reached through its other level keeps
// what still holds and is evaluated again under it.
func (p *PG) DeleteSystemEventRuleBinding(ctx context.Context, actorID, rule, binding string, read, action scope.Set) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin delete system event rule binding: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	r, old, pt, err := p.lockSystemBindingForWrite(ctx, tx, rule, binding, read, action)
	if err != nil {
		return err
	}
	if old.Official {
		return ErrSystemEventRuleBindingOfficial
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

// refitSystemRuleBindings holds every binding of r to r as an edit leaves
// it: the criteria in force at each binding (its overrides over r's) must
// fit its standard, so a rule edit never leaves a system evaluating criteria
// that no longer compile there. A refusal is a *RuleBindingsUnfitError naming
// every such binding (ErrSystemEventRuleInvalid), which the API redacts to
// what the caller may read (#3329); the component tiers refit the same way.
func refitSystemRuleBindings(ctx context.Context, tx pgx.Tx, r SystemEventRule) error {
	rows, err := tx.Query(ctx, systemBindingSelect+` where b.rule_id = $1::uuid order by b.id`, r.ID)
	if err != nil {
		return fmt.Errorf("storage: rule %s bindings: %w", r.Name, err)
	}
	bs, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (SystemEventRuleBinding, error) { return scanSystemBinding(row) })
	if err != nil {
		return fmt.Errorf("storage: rule %s bindings: %w", r.Name, err)
	}
	u := unfitBindings{sentinel: ErrSystemEventRuleInvalid}
	for _, b := range bs {
		pt := systemPoint{kind: b.Point, standardID: b.StandardID, systemID: b.SystemID}
		binding, ownerKind := "standard "+b.Standard, ""
		switch b.Point {
		case bindSystem:
			binding, ownerKind = "system "+b.System, "system"
		case bindPlatform:
			binding = "the platform"
		}
		fire := overrideValue(r.FireCriteria, b.Overrides.FireCriteria)
		clear := overrideValue(r.ClearCriteria, b.Overrides.ClearCriteria)
		named, err := rules.SlotsNamed(fire, clear)
		if err != nil {
			u.add(binding, ownerKind, b.SystemID, err)
			continue
		}
		if b.Point == bindPlatform && len(named) > 0 {
			u.add(binding, ownerKind, b.SystemID, fmt.Errorf("the criteria read slot %q, and no slot is on every system", named[0]))
			continue
		}
		spec, err := pointEnvSpec(ctx, tx, pt)
		if err != nil {
			return err
		}
		if m := missingSlot(named, spec.Slots); m != "" {
			u.add(binding, ownerKind, b.SystemID, fmt.Errorf("there is no slot %q there", m))
			continue
		}
		if _, err := rules.CompileStandard(spec, fire, clear); err != nil {
			u.add(binding, ownerKind, b.SystemID, err)
		}
	}
	return u.err()
}

// --- effective reads ---------------------------------------------------------

// EffectiveSystemEventRule is a rule as it applies at a standard or a
// system: Rule carries the merged values (Rule.Enabled is whether it
// evaluates there, Rule.CriteriaError why its merged criteria do not compile
// against the standard there), Fields where each overridable field came
// from, and BoundVia the points binding it there (standard, system).
type EffectiveSystemEventRule struct {
	Rule     SystemEventRule
	Fields   map[string]EffectiveField
	BoundVia []string
	Here     *HereBinding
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
// against the point's slots (spec), naming where each field came from.
func effectiveOn(spec rules.StandardEnvSpec, rs []SystemEventRule, by map[string][]systemBindingRow, here string) ([]EffectiveSystemEventRule, error) {
	out := []EffectiveSystemEventRule{}
	for _, r := range rs {
		levels := levelsOf(by[r.ID])
		e, _ := effectiveSystemRule(r, levels)
		e.CriteriaError = nil
		if _, err := rules.CompileStandard(spec, e.FireCriteria, e.ClearCriteria); err != nil {
			e.CriteriaError = criteriaFault(err)
		}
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
		out = append(out, EffectiveSystemEventRule{Rule: e, Fields: systemFields(levels), BoundVia: via, Here: at})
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

// EffectiveSystemEventRulesForStandard is every rule bound to a standard, or
// at the platform, as those bindings make it, compiled against the standard.
// A catalog read, like the standard: no scope.
func (p *PG) EffectiveSystemEventRulesForStandard(ctx context.Context, standard string) ([]EffectiveSystemEventRule, error) {
	stdID, _, err := standardRef(ctx, p.pool, standard)
	if err != nil {
		return nil, err
	}
	rows, err := p.pool.Query(ctx, `select `+systemBindingRowCols+` from system_event_rule_binding b where b.standard_id = $1::uuid or b.platform
		order by b.rule_id, b.standard_id is null`, stdID)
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
	spec, err := standardEnvSpec(ctx, p.pool, stdID)
	if err != nil {
		return nil, err
	}
	return effectiveOn(spec, rs, by, bindStandard)
}

// EffectiveSystemEventRulesForSystem is every rule bound to a system (its
// own binding, its standard's, or the platform's), as those bindings make
// it, compiled against its slots; the system addressed by name within the
// read scope.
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
	spec, err := systemEnvSpec(ctx, tx, s.ID)
	if err != nil {
		return nil, err
	}
	return effectiveOn(spec, rs, by, bindSystem)
}
