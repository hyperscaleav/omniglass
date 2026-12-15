package storage

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

// A system event rule (#3205, #3253, ADR-3200) evaluates a system's slots
// together. It is a namespaced catalog entry (authored under rule:*), its
// criteria compiled at save against the slots they name and the catalog's
// properties and metrics, and it applies where it is bound: to a standard
// (every system built to it) or to one system (system_event_rule_bindings.go).
// On each system a binding reaches it is compiled against the system's
// standard and evaluated over its slots; when it fires it writes its fire
// event owned by the system, and opens the system's alarm only when it
// carries a severity (#3204).

// SystemEventRule is one rule of the catalog.
type SystemEventRule struct {
	ID            string
	Namespace     string
	Name          string
	Label         string
	Description   string
	FireCriteria  string
	ClearCriteria string // empty: clears on the negation of fire
	FireSustain   time.Duration
	ClearSustain  time.Duration
	// Severity is the level its alarm opens at; "" writes events alone.
	Severity string
	// FireEventType is the event type it writes when it fires (required);
	// ClearEventType when it clears, "" for none.
	FireEventType  string
	ClearEventType string
	Message        string
	Enabled        bool
	// Official is a shipped rule: read-only, overridden per binding.
	Official bool
	// PerSlot is a rule that runs once per slot of a system, reading the slot
	// it checks as each; its firing is about the slot (#3655).
	PerSlot bool
	// Explains names the rules whose alarms this one's alarm explains on a
	// slot both name (#3209).
	Explains []string
	// Reads are the keys the rule reads on each slot, derived from its
	// criteria at save: the dispatch index's rows (#3207).
	Reads []rules.SlotRead
	// Slots are the slots its criteria read: what a standard it binds to
	// must declare.
	Slots []string
	// Variables are the variables its criteria read, by name, sorted (#3255).
	Variables []string
	// CriteriaError is why the rule's criteria no longer compile (a key
	// retired from the catalog), with the criteria, line and column, as a
	// component event rule's (#3329); nil when they do. While set the rule
	// evaluates nothing; it can still be disabled or deleted.
	CriteriaError *CriteriaFault
	// CriteriaWarnings are the warnings the stored criteria compile with (a
	// likely mistake, such as == against a decimal), as a component event
	// rule's (#3333); notes only, never a fault.
	CriteriaWarnings []CriteriaFault
	// Version bumps on every update that changes the rule; a rename is not
	// one (#3333).
	Version   int
	CreatedAt time.Time
	UpdatedAt time.Time
	// The rule's live state as counts, read beside it as a component event
	// rule's are (#3329, one model), never authored: its firings (one per
	// system and fill, a firing or an open alarm it raised), the system
	// alarms it holds open, and its streaks waiting out a sustain, each on
	// a system the reader's system read scope admits.
	Firing         int
	OpenAlarms     int
	PendingStreaks int

	fireTypeID, clearTypeID string
	// criteriaFrom names the bindings an effective copy's criteria came
	// from, so overriding criteria compile once per binding version.
	criteriaFrom string
}

// SystemEventRuleSpec is a rule's write input. A create takes every field
// (Name, FireCriteria and FireEventType required); an update writes the
// non-nil ones, a pointer to "" clearing ClearCriteria (back to the negation
// of fire), Severity (events alone) or ClearEventType (no clear event).
type SystemEventRuleSpec struct {
	Name           string
	Label          *string
	Description    *string
	FireCriteria   *string
	ClearCriteria  *string
	FireSustain    *time.Duration
	ClearSustain   *time.Duration
	Severity       *string
	FireEventType  *string
	ClearEventType *string
	Message        *string
	Enabled        *bool
	// PerSlot runs the rule once per slot (#3655); nil leaves it.
	PerSlot *bool
	// Explains names the rules whose alarms this rule's alarm explains on a
	// slot both name (#3209); nil leaves it.
	Explains []string
	// BindPlatform, BindStandard or BindSystem, on a create, binds the new
	// rule at the platform, to this standard (a name or uuid) or to this
	// system (a name) in the same transaction, so a bind the point refuses
	// leaves no rule behind, as every rule kind's create may (#3333). Ignored
	// on an update.
	BindPlatform             bool
	BindStandard, BindSystem string
	// VariableRead is the caller's variable read scope (#3255): criteria
	// reading a variable need it over every owner they evaluate on
	// (ErrCriteriaVariableForbidden). It grants nothing else.
	VariableRead scope.Set
	// ComponentRead is the caller's component read scope: criteria evaluate
	// over the members of every system the rule is bound to, now and later,
	// so writing them takes an all-scope read (holdRuleToMemberRead,
	// ErrSystemEventRuleCriteriaForbidden).
	ComponentRead scope.Set
	// SystemRead and SystemUpdate are the caller's system read and update
	// scopes, the point scopes the create's bind is held to, as a bind on
	// its own is. Criteria also read the child systems filling slots (#3657),
	// so writing them takes an all-scope system read too.
	SystemRead, SystemUpdate scope.Set
}

// System event rule sentinels.
var (
	ErrSystemEventRuleNotFound = errors.New("storage: system event rule not found")
	ErrSystemEventRuleExists   = errors.New("storage: system event rule already exists")
	// ErrSystemEventRuleInvalid is a rule refused at save: its criteria (a
	// *rules.CriteriaError is wrapped, naming the field, line and column),
	// a missing field, an unknown event type, or a severity level that does
	// not exist.
	ErrSystemEventRuleInvalid = errors.New("storage: system event rule is invalid")
	// ErrSystemEventRuleOfficial is a write to a shipped rule.
	ErrSystemEventRuleOfficial = errors.New("storage: an official system event rule is read-only")
	// ErrSystemEventRuleForbidden is a rule write, or a standard binding,
	// without an all-scope grant: either reaches systems past any one scope.
	ErrSystemEventRuleForbidden = errors.New("storage: writing a system event rule needs an all-scope grant")
	// ErrSystemNotConforming is a preview against a system built to no
	// standard: a system event rule evaluates a standard's slots.
	ErrSystemNotConforming = errors.New("storage: the system conforms to no standard")
)

func invalidSystemRule(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrSystemEventRuleInvalid, fmt.Sprintf(format, a...))
}

const systemEventRuleCols = `r.id::text, r.namespace, r.name, coalesce(r.label, ''), r.description, r.fire_criteria,
	coalesce(r.clear_criteria, ''), (extract(epoch from r.fire_sustain) * 1000000)::bigint,
	(extract(epoch from r.clear_sustain) * 1000000)::bigint, coalesce(r.severity, ''),
	(select t.name from event_type t where t.id = r.fire_event_type_id), coalesce((select t.name from event_type t where t.id = r.clear_event_type_id), ''),
	r.fire_event_type_id::text, coalesce(r.clear_event_type_id::text, ''),
	r.message, r.enabled, r.official, r.explains,
	coalesce((select array_agg(x.slot_name || '/' || x.key order by x.slot_name, x.key) from system_event_rule_read x
		where x.rule_id = r.id and x.binding_id is null and x.reach = 'slot'), '{}'),
	r.version, r.created_at, r.updated_at, r.per_slot`

func scanSystemEventRule(row pgx.Row) (*SystemEventRule, error) {
	var r SystemEventRule
	var fire, clear int64
	var reads []string
	if err := row.Scan(&r.ID, &r.Namespace, &r.Name, &r.Label, &r.Description, &r.FireCriteria, &r.ClearCriteria, &fire, &clear,
		&r.Severity, &r.FireEventType, &r.ClearEventType, &r.fireTypeID, &r.clearTypeID, &r.Message, &r.Enabled, &r.Official,
		&r.Explains, &reads, &r.Version, &r.CreatedAt, &r.UpdatedAt, &r.PerSlot); err != nil {
		return nil, err
	}
	r.FireSustain, r.ClearSustain = time.Duration(fire)*time.Microsecond, time.Duration(clear)*time.Microsecond
	for _, x := range reads {
		slot, key, _ := strings.Cut(x, "/")
		r.Reads = append(r.Reads, rules.SlotRead{Slot: slot, Key: key})
	}
	r.Slots, _ = rules.SlotsNamed(r.FireCriteria, r.ClearCriteria)
	r.Variables = readNames(stringReads(r.FireCriteria, r.ClearCriteria))
	return &r, nil
}

// catalogEnvSpec loads the catalog a rule's keys are checked against, with
// the slots given.
func catalogEnvSpec(ctx context.Context, q querier, slots []string) (rules.StandardEnvSpec, error) {
	props := map[string]string{}
	rows, err := q.Query(ctx, `select name, data_type from property_type_in_effect() property_type`)
	if err != nil {
		return rules.StandardEnvSpec{}, fmt.Errorf("storage: property catalog: %w", err)
	}
	for rows.Next() {
		var n, dt string
		if err := rows.Scan(&n, &dt); err != nil {
			rows.Close()
			return rules.StandardEnvSpec{}, err
		}
		props[n] = dt
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return rules.StandardEnvSpec{}, err
	}
	var metrics []string
	if err := q.QueryRow(ctx, `select coalesce(array_agg(name), '{}') from metric_type_in_effect() metric_type`).Scan(&metrics); err != nil {
		return rules.StandardEnvSpec{}, fmt.Errorf("storage: metric catalog: %w", err)
	}
	return rules.StandardEnvSpec{
		Slots:    slots,
		Property: func(k string) (string, bool) { dt, ok := props[k]; return dt, ok },
		Metric:   func(k string) bool { return slices.Contains(metrics, k) },
	}, nil
}

// standardSlots is a standard's slot names, sorted.
func standardSlots(ctx context.Context, q querier, standardID string) ([]string, error) {
	var slots []string
	if err := q.QueryRow(ctx, `select coalesce(array_agg(name order by name), '{}') from system_slot
		where owner_kind = 'standard' and standard_id = $1::uuid`, standardID).Scan(&slots); err != nil {
		return nil, fmt.Errorf("storage: standard slots %s: %w", standardID, err)
	}
	return slots, nil
}

// standardEnvSpec loads what a rule compiles against on a standard's systems:
// the standard's slot names and the catalog's property and metric names.
func standardEnvSpec(ctx context.Context, q querier, standardID string) (rules.StandardEnvSpec, error) {
	slots, err := standardSlots(ctx, q, standardID)
	if err != nil {
		return rules.StandardEnvSpec{}, err
	}
	return catalogEnvSpec(ctx, q, slots)
}

// systemSlotNames is a system's slot names, sorted: its standard's and its
// own (a system built to no standard has only its own, #3655).
func systemSlotNames(ctx context.Context, q querier, systemID string) ([]string, error) {
	var slots []string
	if err := q.QueryRow(ctx, `select coalesce(array_agg(distinct r.name order by r.name), '{}')
		from system s join system_slot r on `+slotOfSystemSQL("r", "s")+` where s.id = $1::uuid`, systemID).Scan(&slots); err != nil {
		return nil, fmt.Errorf("storage: slots of system %s: %w", systemID, err)
	}
	return slots, nil
}

// systemEnvSpec loads what a rule compiles against on one system: the
// system's slot names (systemSlotNames) and the catalog's property and metric
// names.
func systemEnvSpec(ctx context.Context, q querier, systemID string) (rules.StandardEnvSpec, error) {
	slots, err := systemSlotNames(ctx, q, systemID)
	if err != nil {
		return rules.StandardEnvSpec{}, err
	}
	return catalogEnvSpec(ctx, q, slots)
}

// slotNamesOf is the names of slots, sorted.
func slotNamesOf(slots map[string]*ruleSlot) []string {
	out := make([]string, 0, len(slots))
	for n := range slots {
		out = append(out, n)
	}
	slices.Sort(out)
	return out
}

// criteriaRefusal wraps a compile's *rules.CriteriaError in sentinel.
func criteriaRefusal(sentinel, err error) error {
	var ce *rules.CriteriaError
	if errors.As(err, &ce) {
		return fmt.Errorf("%w: %w", sentinel, err)
	}
	return err
}

// compileSystemRuleAlone compiles criteria against the slots they name and
// the catalog: the save-time check of a rule that belongs to no standard.
func compileSystemRuleAlone(ctx context.Context, q querier, ruleID, name, fire, clear string, perSlot bool) (*rules.StandardEvaluator, error) {
	slots, err := rules.SlotsNamed(fire, clear)
	if err != nil {
		return nil, criteriaRefusal(ErrSystemEventRuleInvalid, err)
	}
	spec, err := catalogEnvSpec(ctx, q, slots)
	if err != nil {
		return nil, err
	}
	spec.PerSlot = perSlot
	j, err := rules.CompileStandard(spec, fire, clear)
	if err != nil {
		return j, criteriaRefusal(ErrSystemEventRuleInvalid, err)
	}
	if err := refuseHealthRead(ErrSystemEventRuleInvalid, j); err != nil {
		return j, err
	}
	return j, refuseHealthFold(ctx, q, ErrSystemEventRuleInvalid, ruleID, name, j)
}

// refuseHealthRead refuses a rule that reads health in any form: from a
// slot's member, through a members list or each, or on the system itself.
// An alarm moves health, so the rule could feed back through its own alarm.
func refuseHealthRead(sentinel error, j *rules.StandardEvaluator) error {
	for _, x := range j.Reads() {
		if x.Key == healthKey && !x.Metric {
			return fmt.Errorf("%w: slot %q: %s", sentinel, x.Slot, healthInputRefusal)
		}
	}
	for _, x := range j.ListReads() {
		if x.Key == healthKey && !x.Metric {
			return fmt.Errorf("%w: slot %q's members: %s", sentinel, x.Slot, healthInputRefusal)
		}
	}
	for _, x := range j.EachReads() {
		if x.Key == healthKey && !x.Metric {
			return fmt.Errorf("%w: each.members: %s", sentinel, healthInputRefusal)
		}
	}
	for _, x := range j.SystemReads() {
		if x.Key == healthKey && !x.Metric {
			return fmt.Errorf("%w: system[%q]: %s", sentinel, x.Key, healthInputRefusal)
		}
	}
	return nil
}

// getSystemEventRule reads one rule by ref (a name along the search path, or
// a uuid), FOR UPDATE when forUpdate.
func getSystemEventRule(ctx context.Context, q querier, ref string, forUpdate bool) (*SystemEventRule, error) {
	lock := ""
	if forUpdate {
		lock = " for update"
	}
	return getSystemEventRuleLocked(ctx, q, ref, lock)
}

// getSystemEventRuleLocked is getSystemEventRule with the row lock given
// ("" for none).
func getSystemEventRuleLocked(ctx context.Context, q querier, ref, lock string) (*SystemEventRule, error) {
	r, err := scanSystemEventRule(q.QueryRow(ctx, `select `+systemEventRuleCols+` from system_event_rule r
		where r.id = (select x.id from `+refRows("system_event_rule", ref)+` x where x.`+catalogRefCol(ref)+` = $1)`+lock, ref))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrSystemEventRuleNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("storage: get system event rule %s: %w", ref, err)
	}
	one := []SystemEventRule{*r}
	if err := markSystemRuleCompileErrors(ctx, q, one); err != nil {
		return nil, err
	}
	return &one[0], nil
}

// markSystemRuleCompileErrors compiles each rule alone, as at save, and
// records why one no longer compiles, or the warnings it compiles with: one
// catalog read for the lot.
func markSystemRuleCompileErrors(ctx context.Context, q querier, rs []SystemEventRule) error {
	if len(rs) == 0 {
		return nil
	}
	spec, err := catalogEnvSpec(ctx, q, nil)
	if err != nil {
		return err
	}
	for i := range rs {
		spec.Slots, spec.PerSlot = rs[i].Slots, rs[i].PerSlot
		j, err := rules.CompileStandard(spec, rs[i].FireCriteria, rs[i].ClearCriteria)
		if err != nil {
			rs[i].CriteriaError = criteriaFault(err)
			continue
		}
		for _, w := range j.Warnings() {
			rs[i].CriteriaWarnings = append(rs[i].CriteriaWarnings, CriteriaFault{Field: w.Field, Line: w.Line, Column: w.Column, Message: w.Message, Code: w.Code})
		}
	}
	return nil
}

// ListSystemEventRules lists the catalog's system event rules by name: a
// catalog read, every namespace, each with its live state counted over the
// systems the visible scope admits.
func (p *PG) ListSystemEventRules(ctx context.Context, visible scope.Set) ([]SystemEventRule, error) {
	rows, err := p.pool.Query(ctx, `select `+systemEventRuleCols+` from system_event_rule r order by r.name, r.namespace`)
	if err != nil {
		return nil, fmt.Errorf("storage: list system event rules: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (SystemEventRule, error) {
		r, err := scanSystemEventRule(row)
		if err != nil {
			return SystemEventRule{}, err
		}
		return *r, nil
	})
	if err != nil {
		return nil, fmt.Errorf("storage: scan system event rule: %w", err)
	}
	if out == nil {
		out = []SystemEventRule{}
	}
	if err := countSystemRuleStates(ctx, p.pool, out, visible); err != nil {
		return nil, err
	}
	return out, markSystemRuleCompileErrors(ctx, p.pool, out)
}

// CountSystemEventRuleState reads one rule's live state as counts, over the
// systems the visible scope admits.
func (p *PG) CountSystemEventRuleState(ctx context.Context, r *SystemEventRule, visible scope.Set) error {
	one := []SystemEventRule{*r}
	if err := countSystemRuleStates(ctx, p.pool, one, visible); err != nil {
		return err
	}
	r.Firing, r.OpenAlarms, r.PendingStreaks = one[0].Firing, one[0].OpenAlarms, one[0].PendingStreaks
	return nil
}

// countSystemRuleStates fills each rule's live counts in one query: a firing
// is a firing row or an open alarm the rule raised with none beside it (one
// raised before firings were recorded), as heldOn reads them.
func countSystemRuleStates(ctx context.Context, q querier, rs []SystemEventRule, visible scope.Set) error {
	if len(rs) == 0 {
		return nil
	}
	ids := make([]string, len(rs))
	for i := range rs {
		ids[i] = rs[i].ID
	}
	f := newReadFilter(systemTable, visible, 2)
	rows, err := q.Query(ctx, f.With+`select r.id::text,
		(select count(*) from system_event_rule_firing x where x.rule_id = r.id and `+f.Pred("x.system_id")+`)
		+ (select count(*) from alarm a where a.system_event_rule_id = r.id and a.cleared_at is null and a.system_id is not null
			and a.dedup_key like 'standard-rule:%' and `+f.Pred("a.system_id")+`
			and not exists (select 1 from system_event_rule_firing x where x.system_id = a.system_id and x.rule_id = r.id
				and 'standard-rule:' || x.rule_id::text || ':' || x.identity = a.dedup_key)),
		(select count(*) from alarm a where a.system_event_rule_id = r.id and a.cleared_at is null and a.system_id is not null
			and `+f.Pred("a.system_id")+`),
		(select count(*) from system_event_rule_state st where st.rule_id = r.id and `+f.Pred("st.system_id")+`)
		from system_event_rule r where r.id = any($1::uuid[])`, append([]any{ids}, f.Args...)...)
	if err != nil {
		return fmt.Errorf("storage: count system event rule state: %w", err)
	}
	defer rows.Close()
	at := make(map[string]int, len(rs))
	for i := range rs {
		at[rs[i].ID] = i
	}
	for rows.Next() {
		var id string
		var firing, open, pending int
		if err := rows.Scan(&id, &firing, &open, &pending); err != nil {
			return fmt.Errorf("storage: count system event rule state: %w", err)
		}
		r := &rs[at[id]]
		r.Firing, r.OpenAlarms, r.PendingStreaks = firing, open, pending
	}
	return rows.Err()
}

// GetSystemEventRule reads one rule by ref: its name along the search path,
// or its uuid.
func (p *PG) GetSystemEventRule(ctx context.Context, ref string) (*SystemEventRule, error) {
	return getSystemEventRule(ctx, p.pool, ref, false)
}

// CreateSystemEventRule writes a rule into the local namespace, its criteria
// compiled at save against the slots they name and the catalog: a criteria
// that does not compile is ErrSystemEventRuleInvalid wrapping the
// *rules.CriteriaError that names the field, line and column. A new rule is
// bound nowhere, so it evaluates nothing until bound, unless spec.BindStandard
// binds it to a standard in the same transaction. It needs an all-scope
// grant (ErrSystemEventRuleForbidden), since its bindings may reach any
// system. Audited.
func (p *PG) CreateSystemEventRule(ctx context.Context, actorID string, spec SystemEventRuleSpec, action scope.Set) (*SystemEventRule, error) {
	if !action.All {
		return nil, ErrSystemEventRuleForbidden
	}
	return retryDeadlock(ctx, func() (*SystemEventRule, error) { return p.createSystemEventRule(ctx, actorID, spec) })
}

// createSystemEventRule is one attempt of CreateSystemEventRule.
func (p *PG) createSystemEventRule(ctx context.Context, actorID string, spec SystemEventRuleSpec) (*SystemEventRule, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin create system event rule: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// The names its explains names, shared, before any other lock
	// (lockSystemRuleNames).
	if err := lockSystemRuleNames(ctx, tx, false, spec.Explains...); err != nil {
		return nil, err
	}
	bind := spec.BindPlatform || spec.BindStandard != "" || spec.BindSystem != ""
	if bind && spec.FireCriteria != nil {
		// A create that binds takes the bind route's order: the names its
		// criteria read, then the point's rows, before the rule's own rows.
		if err := lockVariableNames(ctx, tx, *spec.FireCriteria, overrideValue("", spec.ClearCriteria)); err != nil {
			return nil, err
		}
		if _, err := lockEventSystemPoint(ctx, tx, spec.BindPlatform, spec.BindStandard, spec.BindSystem, spec.SystemRead, spec.SystemUpdate); err != nil {
			return nil, err
		}
	}
	out, err := p.createSystemEventRuleTx(ctx, tx, actorID, spec)
	if err != nil {
		return nil, err
	}
	if bind {
		// The point's rows and the names are held from the top; taking them
		// again here is a no-op, and the rule is this transaction's alone.
		if _, err := p.createSystemBindingTx(ctx, tx, actorID, out.ID, SystemEventRuleBindingSpec{Platform: spec.BindPlatform, Standard: spec.BindStandard, System: spec.BindSystem, VariableRead: spec.VariableRead},
			spec.SystemRead, spec.SystemUpdate, spec.ComponentRead); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit create system event rule: %w", err)
	}
	// This process's key set follows its own rule writes at once (#3207).
	if _, err := p.refreshStandardKeys(ctx, p.pool); err != nil {
		return nil, err
	}
	return out, nil
}

// createSystemEventRuleTx is CreateSystemEventRule in the caller's
// transaction, audited.
func (p *PG) createSystemEventRuleTx(ctx context.Context, tx pgx.Tx, actorID string, spec SystemEventRuleSpec) (*SystemEventRule, error) {
	if err := ValidateName("system_event_rule", spec.Name); err != nil {
		return nil, err
	}
	if spec.FireCriteria == nil || strings.TrimSpace(*spec.FireCriteria) == "" {
		return nil, invalidSystemRule("fire_criteria is required")
	}
	if err := holdRuleToMemberRead(memberRead{spec.ComponentRead, spec.SystemRead}, ErrSystemEventRuleCriteriaForbidden); err != nil {
		return nil, err
	}
	// The names its criteria read, locked before any row (rule_variables.go).
	if err := lockVariableNames(ctx, tx, *spec.FireCriteria, overrideValue("", spec.ClearCriteria)); err != nil {
		return nil, err
	}
	r := SystemEventRule{Namespace: NamespaceLocal, Name: spec.Name, Enabled: true}
	applySystemEventRuleSpec(&r, spec)
	ruleID, err := writeSystemEventRuleTx(ctx, tx, &r, true, true, spec.VariableRead)
	if err != nil {
		return nil, err
	}
	out, err := getSystemEventRule(ctx, tx, ruleID, false)
	if err != nil {
		return nil, err
	}
	if err := writeAuditRes(ctx, tx, actorID, "create", "system_event_rule", ruleID, nil, out); err != nil {
		return nil, err
	}
	return out, nil
}

// systemRuleNameLockKey is a system event rule name's lock: explains names
// rules by name, so a write adding a name to an explains and a rename taking
// that name away serialize on it.
func systemRuleNameLockKey(name string) string { return "system-event-rule-name:" + name }

// lockSystemRuleNames takes the name lock of every name, in name order, each
// once: shared for a write that adds the names to an explains (a create, an
// edit, a template start), exclusive for a rename (its old name and its new).
// Name locks are the shallowest level of evaluateSystemRules' lock order,
// taken before any other lock of the write, so a write waiting on one holds
// nothing a rename holding it waits on. Each write checks the names a
// statement after, so a rename it waited on has committed and is seen.
func lockSystemRuleNames(ctx context.Context, tx pgx.Tx, exclusive bool, names ...string) error {
	sorted := slices.Clone(names)
	slices.Sort(sorted)
	fn := "pg_advisory_xact_lock_shared"
	if exclusive {
		fn = "pg_advisory_xact_lock"
	}
	for _, n := range slices.Compact(sorted) {
		if _, err := tx.Exec(ctx, `select `+fn+`(hashtextextended($1, 0))`, systemRuleNameLockKey(n)); err != nil {
			return fmt.Errorf("storage: lock system event rule name %q: %w", n, err)
		}
	}
	return nil
}

// lockMutableSystemEventRule takes a rule for a write, in the lock order
// evaluateSystemRules documents: the rule's evaluating lock exclusive, then
// its row FOR UPDATE. An official rule is ErrSystemEventRuleOfficial.
func lockMutableSystemEventRule(ctx context.Context, tx pgx.Tx, ref string) (*SystemEventRule, error) {
	r, err := lockSystemEventRule(ctx, tx, ref)
	if err != nil {
		return nil, err
	}
	if r.Official {
		return nil, ErrSystemEventRuleOfficial
	}
	return r, nil
}

// lockSystemEventRule is lockMutableSystemEventRule, official or not: a
// binding write locks an official rule too (override yes, edit never).
func lockSystemEventRule(ctx context.Context, tx pgx.Tx, ref string) (*SystemEventRule, error) {
	var id string
	err := tx.QueryRow(ctx, `select x.id::text from `+refRows("system_event_rule", ref)+` x where x.`+catalogRefCol(ref)+` = $1`, ref).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrSystemEventRuleNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("storage: resolve system event rule %s: %w", ref, err)
	}
	// No evaluation reading this rule is in flight past here, so ending its
	// firings cannot deadlock with one (see systemRuleLockKey).
	if err := lockAdvisory(ctx, tx, systemRuleLockKey(id)); err != nil {
		return nil, err
	}
	return getSystemEventRule(ctx, tx, id, true)
}

// UpdateSystemEventRule revises an operator's rule in place: the fields the
// spec sets. A changed criteria is held to every binding of the rule (each
// standard it reaches must declare the slots it reads, and each binding's
// overriding criteria must still compile beside it), else the edit is refused
// naming the binding. Every system it reaches or holds anything on is
// settled in place (settleSystemRule): disabled, it ends what it held (its
// firings, with their clear events, and its open alarms, reason rule);
// otherwise what still holds under the edit is kept and the system is
// evaluated again.
// It needs an all-scope grant. Audited.
func (p *PG) UpdateSystemEventRule(ctx context.Context, actorID, ref string, spec SystemEventRuleSpec, action scope.Set) (*SystemEventRule, error) {
	if !action.All {
		return nil, ErrSystemEventRuleForbidden
	}
	return retryDeadlock(ctx, func() (*SystemEventRule, error) { return p.updateSystemEventRule(ctx, actorID, ref, spec) })
}

// updateSystemEventRule is one attempt of UpdateSystemEventRule.
func (p *PG) updateSystemEventRule(ctx context.Context, actorID, ref string, spec SystemEventRuleSpec) (*SystemEventRule, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin update system event rule: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// The names a new explains names, shared, before any other lock
	// (lockSystemRuleNames). An edit that keeps its explains adds no name:
	// it writes the list it reads under its row lock, which a rename's
	// rewrite waits on and then rewrites, so it takes none.
	if err := lockSystemRuleNames(ctx, tx, false, spec.Explains...); err != nil {
		return nil, err
	}
	// The names the spec's criteria read, locked before the rule's locks
	// (rule_variables.go).
	if err := lockVariableNames(ctx, tx, overrideValue("", spec.FireCriteria), overrideValue("", spec.ClearCriteria)); err != nil {
		return nil, err
	}
	before, err := lockMutableSystemEventRule(ctx, tx, ref)
	if err != nil {
		return nil, err
	}
	r := *before
	applySystemEventRuleSpec(&r, spec)
	// Only a changed criteria is compiled again: a rule a retired key broke
	// can still be relabeled or disabled.
	compile := r.FireCriteria != before.FireCriteria || r.ClearCriteria != before.ClearCriteria || r.PerSlot != before.PerSlot
	if compile {
		if err := holdRuleToMemberRead(memberRead{spec.ComponentRead, spec.SystemRead}, ErrSystemEventRuleCriteriaForbidden); err != nil {
			return nil, err
		}
	}
	if _, err := writeSystemEventRuleTx(ctx, tx, &r, false, compile, spec.VariableRead); err != nil {
		return nil, err
	}
	if compile {
		if err := refitSystemRuleBindings(ctx, tx, r); err != nil {
			return nil, err
		}
	}
	out, err := getSystemEventRule(ctx, tx, before.ID, false)
	if err != nil {
		return nil, err
	}
	if err := writeAuditRes(ctx, tx, actorID, "update", "system_event_rule", out.ID, before, out); err != nil {
		return nil, err
	}
	// The rule evaluates again in place on every system it reaches or holds
	// anything on (#3333), as a component event rule's edit does: what still
	// holds is kept, what no longer holds clears, a severity turned on or
	// off carries to its firings, and disabled it ends what it held.
	systems, err := ruleSystems(ctx, tx, out.ID)
	if err != nil {
		return nil, err
	}
	was, err := ruleFingerprints(ctx, tx, *before, systems)
	if err != nil {
		return nil, err
	}
	is, err := ruleFingerprints(ctx, tx, *out, systems)
	if err != nil {
		return nil, err
	}
	if err := p.settleSystemRule(ctx, tx, actorID, systems, was, is, map[bool]string{true: "the rule was changed", false: "the rule was disabled"}[out.Enabled]); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit update system event rule: %w", err)
	}
	if _, err := p.refreshStandardKeys(ctx, p.pool); err != nil {
		return nil, err
	}
	return out, nil
}

// ruleSystems is every system a rule's bindings reach, and every system it
// holds a firing or an open alarm on, by id.
func ruleSystems(ctx context.Context, q querier, ruleID string) ([]string, error) {
	rows, err := q.Query(ctx, `select s.id::text from system s join system_event_rule_binding b on b.rule_id = $1::uuid
			and (b.platform or b.system_id = s.id or b.standard_id = s.standard_id)
		union
		select system_id::text from system_event_rule_firing where rule_id = $1::uuid
		union
		select system_id::text from alarm where system_event_rule_id = $1::uuid and cleared_at is null and system_id is not null
		order by 1`, ruleID)
	if err != nil {
		return nil, fmt.Errorf("storage: a rule's systems: %w", err)
	}
	return scanNames(rows, "a rule's systems")
}

// DeleteSystemEventRule withdraws an operator's rule and its bindings,
// ending what it held first (its firings and open alarms, reason rule) so
// nothing is left open with nothing to clear it. It needs an all-scope
// grant. Audited.
func (p *PG) DeleteSystemEventRule(ctx context.Context, actorID, ref string, action scope.Set) error {
	if !action.All {
		return ErrSystemEventRuleForbidden
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin delete system event rule: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	before, err := lockMutableSystemEventRule(ctx, tx, ref)
	if err != nil {
		return err
	}
	// Its cleared alarms may root others' consequences: the next evaluation
	// promotes them, as it does when a root clears on its own. The marks go
	// first, before any clear takes a health lock, the order a member going
	// into outage takes them in (#3655 review).
	if err := markRuleSystemsDue(ctx, tx, before.ID); err != nil {
		return err
	}
	// One recompute at the end, over every system it held on, so the health
	// locks are taken once in the global order (#3489).
	hctx, deferred := deferHealth(ctx)
	if err := p.endSystemRuleFirings(hctx, tx, actorID, before, nil, "the rule was deleted"); err != nil {
		return err
	}
	if err := deferred.flush(ctx, p, tx); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `delete from system_event_rule where id = $1::uuid`, before.ID); err != nil {
		return fmt.Errorf("storage: delete system event rule %s: %w", before.Name, err)
	}
	if err := writeAuditRes(ctx, tx, actorID, "delete", "system_event_rule", before.ID, before, nil); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: commit delete system event rule: %w", err)
	}
	_, err = p.refreshStandardKeys(ctx, p.pool)
	return err
}

func applySystemEventRuleSpec(r *SystemEventRule, spec SystemEventRuleSpec) {
	set := func(dst *string, v *string) {
		if v != nil {
			*dst = *v
		}
	}
	set(&r.Label, spec.Label)
	set(&r.Description, spec.Description)
	set(&r.FireCriteria, spec.FireCriteria)
	set(&r.ClearCriteria, spec.ClearCriteria)
	set(&r.Severity, spec.Severity)
	set(&r.FireEventType, spec.FireEventType)
	set(&r.ClearEventType, spec.ClearEventType)
	set(&r.Message, spec.Message)
	if spec.FireSustain != nil {
		r.FireSustain = *spec.FireSustain
	}
	if spec.ClearSustain != nil {
		r.ClearSustain = *spec.ClearSustain
	}
	if spec.Enabled != nil {
		r.Enabled = *spec.Enabled
	}
	if spec.PerSlot != nil {
		r.PerSlot = *spec.PerSlot
	}
	if spec.Explains != nil {
		r.Explains = append([]string{}, spec.Explains...)
	}
}

// ruleEventType resolves an event type a rule writes, by name along the
// search path: registered, and a key an event rule may write (not one
// another writer owns, ADR-0161). refusal is why not, "" when it resolves.
func ruleEventType(ctx context.Context, q querier, field, name string) (id, refusal string, err error) {
	if c, ok := writerclass.Reserved(name); ok {
		return "", fmt.Sprintf("%s %q: %s", field, name, writerclass.Refusal(c, name, writerclass.EventRule, "")), nil
	}
	err = q.QueryRow(ctx, `select t.id::text from event_type_in_effect() t where t.name = $1`, name).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", fmt.Sprintf("%s %q is not a registered event type", field, name), nil
	}
	if err != nil {
		return "", "", fmt.Errorf("storage: check rule %s: %w", field, err)
	}
	return id, "", nil
}

// sustainProblem is why a sustain is refused, "" when it is not: the bounds
// and the precision a component event rule's sustain is held to (#3329), so
// every rule kind takes the same durations.
func sustainProblem(d time.Duration) string {
	if d < 0 || d > maxSustain {
		return fmt.Sprintf("a sustain must be between 0s and %s", maxSustain)
	}
	if d%time.Microsecond != 0 {
		return fmt.Sprintf("a sustain is kept to the microsecond; %s is finer", d)
	}
	return ""
}

// microsDuration is a stored interval read as whole microseconds, as a
// duration; nil stays nil.
func microsDuration(us *int64) *time.Duration {
	if us == nil {
		return nil
	}
	d := time.Duration(*us) * time.Microsecond
	return &d
}

// writeSystemEventRuleTx checks the rule (its criteria compiled alone when
// compile, the variables they read held to the catalog and to varRead, its
// explains, its severity and event types) and writes its row and its own read
// index in the caller's transaction, returning its id.
func writeSystemEventRuleTx(ctx context.Context, tx pgx.Tx, r *SystemEventRule, create, compile bool, varRead scope.Set) (string, error) {
	for _, d := range []time.Duration{r.FireSustain, r.ClearSustain} {
		if why := sustainProblem(d); why != "" {
			return "", invalidSystemRule("%s", why)
		}
	}
	var j *rules.StandardEvaluator
	if compile {
		var err error
		if j, err = compileSystemRuleAlone(ctx, tx, r.ID, r.Name, r.FireCriteria, r.ClearCriteria, r.PerSlot); err != nil {
			return "", err
		}
		// A catalog rule evaluates wherever it is bound: an all-scope read.
		if _, err := criteriaVariables(ctx, tx, stringReads(r.FireCriteria, r.ClearCriteria), nil, varRead, systemTable, "",
			ErrSystemEventRuleInvalid); err != nil {
			return "", err
		}
	}
	if r.Explains == nil {
		r.Explains = []string{}
	}
	if len(r.Explains) > 0 {
		// The caller holds the name lock of every name it adds, shared
		// (lockSystemRuleNames), so a rename of one in flight has committed:
		// this check, a statement after, sees the new name and refuses, and
		// the write never commits a name the rename's rewrite missed.
		var missing []string
		if err := tx.QueryRow(ctx, `select coalesce(array_agg(e), '{}') from unnest($1::text[]) e
			where e = $2 or not exists (select 1 from system_event_rule_in_effect() x where x.name = e)`,
			r.Explains, r.Name).Scan(&missing); err != nil {
			return "", fmt.Errorf("storage: check explained rules: %w", err)
		}
		if len(missing) > 0 {
			return "", invalidSystemRule("explains names %s, which is not another system event rule", strings.Join(missing, ", "))
		}
	}
	if r.Severity != "" {
		var known bool
		if err := tx.QueryRow(ctx, `select exists (select 1 from severity_level where name = $1)`, r.Severity).Scan(&known); err != nil {
			return "", fmt.Errorf("storage: check severity: %w", err)
		}
		if !known {
			return "", invalidSystemRule("severity %q is not a level in the catalog", r.Severity)
		}
	}
	if r.FireEventType == "" {
		return "", invalidSystemRule("a rule names the event type it writes when it fires (fire_event_type)")
	}
	for _, t := range []struct {
		field, name string
		id          *string
	}{{"fire_event_type", r.FireEventType, &r.fireTypeID}, {"clear_event_type", r.ClearEventType, &r.clearTypeID}} {
		*t.id = ""
		if t.name == "" {
			continue
		}
		id, refusal, err := ruleEventType(ctx, tx, t.field, t.name)
		if err != nil {
			return "", err
		}
		if refusal != "" {
			return "", invalidSystemRule("%s", refusal)
		}
		*t.id = id
	}
	var id string
	var err error
	if create {
		err = tx.QueryRow(ctx, `insert into system_event_rule (namespace, name, label, description, fire_criteria, clear_criteria,
				fire_sustain, clear_sustain, severity, fire_event_type_id, clear_event_type_id, message, enabled, explains, official, per_slot)
			values ($1, $2, $3, $4, $5, nullif($6, ''), make_interval(secs => $7::float8 / 1000000), make_interval(secs => $8::float8 / 1000000), nullif($9, ''), $10::uuid, nullif($11, '')::uuid, $12, $13, $14, $15, $16) returning id::text`,
			r.Namespace, r.Name, labelOrNull(r.Label), r.Description, r.FireCriteria, r.ClearCriteria,
			r.FireSustain.Microseconds(), r.ClearSustain.Microseconds(), r.Severity, r.fireTypeID, r.clearTypeID,
			r.Message, r.Enabled, r.Explains, r.Official, r.PerSlot).Scan(&id)
	} else {
		id = r.ID
		_, err = tx.Exec(ctx, `update system_event_rule set label = $2, description = $3, fire_criteria = $4,
				clear_criteria = nullif($5, ''), fire_sustain = make_interval(secs => $6::float8 / 1000000),
				clear_sustain = make_interval(secs => $7::float8 / 1000000), severity = nullif($8, ''),
				fire_event_type_id = $9::uuid, clear_event_type_id = nullif($10, '')::uuid,
				message = $11, enabled = $12, explains = $13, per_slot = $14, updated_at = clock_timestamp(),
				version = version + case when (label, description, fire_criteria, clear_criteria, fire_sustain, clear_sustain, severity,
					fire_event_type_id, clear_event_type_id, message, enabled, explains, per_slot) is distinct from
					($2, $3, $4, nullif($5, ''), make_interval(secs => $6::float8 / 1000000), make_interval(secs => $7::float8 / 1000000),
					nullif($8, ''), $9::uuid, nullif($10, '')::uuid, $11, $12, $13, $14) then 1 else 0 end
			where id = $1::uuid`, r.ID, labelOrNull(r.Label), r.Description, r.FireCriteria, r.ClearCriteria,
			r.FireSustain.Microseconds(), r.ClearSustain.Microseconds(), r.Severity, r.fireTypeID, r.clearTypeID,
			r.Message, r.Enabled, r.Explains, r.PerSlot)
	}
	if isUniqueViolation(err) {
		return "", ErrSystemEventRuleExists
	}
	if err != nil {
		return "", fmt.Errorf("storage: write system event rule %s: %w", r.Name, err)
	}
	if j == nil {
		return id, nil
	}
	return id, writeSystemRuleReads(ctx, tx, id, "", j, j.Variables())
}

// What a read index row reaches (#3655): a key on a named slot's members, on
// the members of any slot a per-slot rule checks, or on the system itself.
const (
	readSlot   = "slot"
	readEach   = "each"
	readSystem = "system"
)

// writeSystemRuleReads replaces the read index rows of a rule's own criteria
// (bindingID "") or of one binding's overriding criteria: the slots and keys
// j reads, and vars, the variables the criteria themselves read (#3255; a
// binding's own override's, never the rule's it inherits).
func writeSystemRuleReads(ctx context.Context, tx pgx.Tx, ruleID, bindingID string, j *rules.StandardEvaluator, vars []string) error {
	if _, err := tx.Exec(ctx, `delete from system_event_rule_read where rule_id = $1::uuid and binding_id is not distinct from nullif($2, '')::uuid`,
		ruleID, bindingID); err != nil {
		return fmt.Errorf("storage: clear system event rule reads: %w", err)
	}
	if j == nil {
		return writeVariableReads(ctx, tx, systemVariableReads, ruleID, bindingID, vars)
	}
	var reaches, slots, keys []string
	add := func(reach string, rs []rules.SlotRead) {
		for _, x := range rs {
			reaches, slots, keys = append(reaches, reach), append(slots, x.Slot), append(keys, x.Key)
		}
	}
	add(readSlot, j.Reads())
	add(readSlot, j.ListReads())
	add(readEach, j.EachReads())
	add(readSystem, j.SystemReads())
	if _, err := tx.Exec(ctx, `insert into system_event_rule_read (rule_id, binding_id, reach, slot_name, key)
		select $1::uuid, nullif($2, '')::uuid, r, s, k from unnest($3::text[], $4::text[], $5::text[]) as t(r, s, k) on conflict do nothing`,
		ruleID, bindingID, reaches, slots, keys); err != nil {
		return fmt.Errorf("storage: write system event rule reads: %w", err)
	}
	return writeVariableReads(ctx, tx, systemVariableReads, ruleID, bindingID, vars)
}

// endSystemRuleFirings ends what a rule holds, on the systems given (nil for
// every one), in the caller's transaction, which holds the rule's evaluating
// lock: each firing deleted with its clear event, and each open alarm the
// rule raised cleared with reason rule.
func (p *PG) endSystemRuleFirings(ctx context.Context, tx pgx.Tx, actorID string, r *SystemEventRule, systemIDs []string, why string) error {
	rows, err := tx.Query(ctx, `
		select k.system_id::text, k.identity, coalesce(a.id::text, ''), f.rule_id is not null
		from (select system_id, identity from system_event_rule_firing where rule_id = $1::uuid
		      union
		      select system_id, substr(dedup_key, length($2) + 1) from alarm
		       where system_event_rule_id = $1::uuid and cleared_at is null and dedup_key like $2 || '%') k
		left join system_event_rule_firing f on f.rule_id = $1::uuid and f.system_id = k.system_id and f.identity = k.identity
		left join alarm a on a.system_id = k.system_id and a.dedup_key = $2 || k.identity and a.cleared_at is null
		where $3::uuid[] is null or k.system_id = any($3::uuid[])
		order by 1, 2`, r.ID, systemRuleDedupPrefix(r.ID), systemIDs)
	if err != nil {
		return fmt.Errorf("storage: what system event rule %s holds: %w", r.Name, err)
	}
	type held struct {
		sys, identity, alarm string
		firing               bool
	}
	hs, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (held, error) {
		var h held
		return h, row.Scan(&h.sys, &h.identity, &h.alarm, &h.firing)
	})
	if err != nil {
		return fmt.Errorf("storage: what system event rule %s holds: %w", r.Name, err)
	}
	for _, h := range hs {
		if err := p.endSystemFiring(ctx, tx, actorID, r, ownerRef{ID: h.sys}, h.identity, h.alarm, h.firing, nil, ClearReasonRule, why); err != nil {
			return err
		}
	}
	return nil
}

// markRuleSystemsDue marks every system a rule's bindings reach, and every
// system it holds anything on, due to be evaluated (#3207), durably in the
// caller's transaction.
func markRuleSystemsDue(ctx context.Context, q txQuerier, ruleID string) error {
	tag, err := q.Exec(ctx, `insert into system_event_rule_due (system_id)
		select s.id from system s join system_event_rule_binding b on b.rule_id = $1::uuid
			and (b.platform or b.system_id = s.id or b.standard_id = s.standard_id)
		union
		select system_id from system_event_rule_firing where rule_id = $1::uuid
		on conflict (system_id) do nothing`, ruleID)
	if err != nil {
		return fmt.Errorf("storage: mark a rule's systems due: %w", err)
	}
	standardRuleMarks.Add(tag.RowsAffected())
	return nil
}

// --- preview -----------------------------------------------------------------

// SystemEventRulePreview is what one rule reads on one system now and what
// it would do there: one fill per member of a multi-member slot.
type SystemEventRulePreview struct {
	SystemID, System string
	// Bound is whether a binding of the saved rule reaches the system; when
	// none does, the preview evaluates the rule's own fields there.
	Bound bool
	Error string
	Fills []SystemEventRuleFill
}

// SystemEventRulePreviewSpec is a preview's rule and where it is judged
// (#3329), as every rule kind's preview chooses: at the point given (a
// standard's systems or one system), else where the saved rule Name is
// bound, else on every system built to a standard.
type SystemEventRulePreviewSpec struct {
	// Name is the saved rule the preview edits, "" for a new rule.
	Name string
	// Standard and System are the point, by name or uuid (a system by name
	// or dotted address within the read scope); at most one.
	Standard, System string
	// FireCriteria and ClearCriteria are draft criteria, previewed in place
	// of those in force; a new rule must give fire criteria. A ClearCriteria
	// of "" is a clear given as none: the negation of the fire criteria.
	FireCriteria, ClearCriteria *string
	// PerSlot previews the rule run once per slot (#3655) in place of the
	// saved rule's setting; nil leaves it.
	PerSlot *bool
}

// SystemEventRulePreviewSet is a preview over every system it judges, by
// name: at most OwnerCap of OwnersTotal (Truncated past it).
type SystemEventRulePreviewSet struct {
	Rule                      string
	Owners                    []SystemEventRulePreview
	OwnersJudged, OwnersTotal int
	OwnerCap                  int
	Truncated                 bool
}

// SystemEventRuleFill is one fill's reading: each read slot's member (named
// only within the reader's component read), the values the rule reads off
// it, whether the rule applies and what it would do.
type SystemEventRuleFill struct {
	Slots   []SystemEventRuleSlotReading
	Applies bool
	Missing string
	Would   string // fire, clear, hold
	Error   string
}

// PreviewMemberHidden is why a preview fill is not evaluated for a caller who
// may not read one of its members: the same words whatever the member
// reports.
const PreviewMemberHidden = "a member of this fill is outside your read scope"

// SystemEventRuleSlotReading is one slot of a fill as a preview shows it.
type SystemEventRuleSlotReading struct {
	Slot        string
	Component   string // empty when the reader may not read it
	ComponentID string
	// System and SystemID are the member when it is a child system (#3657),
	// empty when the reader may not read it.
	System        string
	SystemID      string
	ExpectedInput string
	RouteInstance string
	Values        map[string]string
	Instances     map[string]map[string]string
}

// PreviewSystemEventRule evaluates a rule against the systems it reaches as
// they read now, writing nothing (#3329): the saved rule as the bindings
// reaching each system make it (its own fields where none does), or a new
// rule, with the draft's criteria in place of those in force. The draft
// compiles alone against the catalog first (ErrSystemEventRuleInvalid, with
// its position); against a system's standard it may still not compile
// there, which that system's Error says. Systems resolve in read (a system
// point that does not exist or is out of scope is ErrSystemEventRuleInvalid
// naming it, one built to no standard ErrSystemNotConforming); members are named only within compRead, child systems within read; criteria
// reading variables evaluate only on a system varRead covers (its Error says
// so on another).
func (p *PG) PreviewSystemEventRule(ctx context.Context, spec SystemEventRulePreviewSpec, read, compRead, varRead scope.Set) (*SystemEventRulePreviewSet, error) {
	var r *SystemEventRule
	if spec.Name != "" {
		var err error
		if r, err = getSystemEventRule(ctx, p.pool, spec.Name, false); err != nil {
			return nil, err
		}
	} else {
		if spec.FireCriteria == nil || *spec.FireCriteria == "" {
			return nil, invalidSystemRule("a new rule's preview needs fire criteria")
		}
		r = &SystemEventRule{}
	}
	draft := spec.FireCriteria != nil || spec.ClearCriteria != nil || spec.PerSlot != nil
	if draft {
		fire, clear := r.FireCriteria, r.ClearCriteria
		if spec.FireCriteria != nil {
			fire = *spec.FireCriteria
		}
		if spec.ClearCriteria != nil {
			clear = *spec.ClearCriteria
		}
		perSlot := r.PerSlot
		if spec.PerSlot != nil {
			perSlot = *spec.PerSlot
		}
		if _, err := compileSystemRuleAlone(ctx, p.pool, r.ID, r.Name, fire, clear, perSlot); err != nil {
			return nil, err
		}
	}
	systems, err := previewSystems(ctx, p.pool, r.ID, spec, read)
	if err != nil {
		return nil, err
	}
	set := &SystemEventRulePreviewSet{Rule: r.Name, Owners: []SystemEventRulePreview{}, OwnersTotal: len(systems), OwnerCap: rulePreviewOwnerCap}
	skipped := 0
	for i, sys := range systems {
		if i-skipped >= rulePreviewOwnerCap {
			set.Truncated = true
			break
		}
		pv, err := p.previewOnSystem(ctx, r, sys.id, sys.name, sys.standardID, spec, read, compRead, varRead)
		if err != nil {
			return nil, err
		}
		if pv == nil {
			skipped++
			set.OwnersTotal--
			continue
		}
		set.Owners = append(set.Owners, *pv)
		set.OwnersJudged++
	}
	return set, nil
}

type previewSystem struct{ id, name, standardID string }

// previewSystems is the systems a preview judges, by name, in read: the point
// given, else those the saved rule ruleID is bound to, else every system
// built to a standard.
func previewSystems(ctx context.Context, q querier, ruleID string, spec SystemEventRulePreviewSpec, read scope.Set) ([]previewSystem, error) {
	pred, arg := "$1::bool", any(true)
	switch {
	case spec.Standard != "" && spec.System != "":
		return nil, invalidSystemRule("a preview evaluates at one point at most: a standard or a system")
	case spec.System != "":
		// A name that does not exist and one the caller may not read are the
		// same refusal, a 422 as on every rule kind's preview (#3333).
		sys, err := scopedByNameInScope(ctx, q, systemConfig, spec.System, "system", read)
		if err != nil {
			return nil, invalidSystemRule("system %q: %v", spec.System, ErrSystemNotFound)
		}
		pred, arg = "s.id = $1::uuid", sys.ID
	case spec.Standard != "":
		id, _, err := standardRef(ctx, q, spec.Standard)
		if err != nil {
			return nil, invalidSystemRule("standard %q does not exist", spec.Standard)
		}
		pred, arg = "s.standard_id = $1::uuid", id
	case ruleID != "":
		pred, arg = `exists (select 1 from system_event_rule_binding b where b.rule_id = $1::uuid
			and (b.platform or b.system_id = s.id or b.standard_id = s.standard_id))`, ruleID
	}
	f := newReadFilter(systemTable, read, 2)
	rows, err := q.Query(ctx, f.With+` select s.id::text, s.name, coalesce(s.standard_id::text, '') from system s
		where `+pred+` and `+f.Pred("s.id")+` order by s.name, s.id`, append([]any{arg}, f.Args...)...)
	if err != nil {
		return nil, fmt.Errorf("storage: systems a preview judges: %w", err)
	}
	defer rows.Close()
	var out []previewSystem
	for rows.Next() {
		var s previewSystem
		if err := rows.Scan(&s.id, &s.name, &s.standardID); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// previewOnSystem is one system's reading of the preview's rule.
func (p *PG) previewOnSystem(ctx context.Context, r *SystemEventRule, sysID, sysName, standardID string, draft SystemEventRulePreviewSpec,
	read, compRead, varRead scope.Set) (*SystemEventRulePreview, error) {
	pv := &SystemEventRulePreview{SystemID: sysID, System: sysName, Fills: []SystemEventRuleFill{}}
	e := *r
	if r.ID != "" {
		reaching, err := systemBindingsReaching(ctx, p.pool, sysID, r.ID)
		if err != nil {
			return nil, err
		}
		var on bool
		e, on = effectiveSystemRule(*r, levelsOf(reaching[r.ID]))
		pv.Bound = len(reaching[r.ID]) > 0
		if pv.Bound && !on && r.Enabled {
			// Its bindings switch the rule off here: not evaluated, as on
			// every rule kind's preview (#3333).
			return nil, nil
		}
	}
	fire, clear := e.FireCriteria, e.ClearCriteria
	if draft.FireCriteria != nil {
		fire = *draft.FireCriteria
	}
	if draft.ClearCriteria != nil {
		clear = *draft.ClearCriteria
	}
	spec, err := systemEnvSpec(ctx, p.pool, sysID)
	if err != nil {
		return nil, err
	}
	spec.PerSlot = e.PerSlot
	if draft.PerSlot != nil {
		spec.PerSlot = *draft.PerSlot
	}
	j, err := rules.CompileStandard(spec, fire, clear)
	if err != nil {
		pv.Error = err.Error()
		return pv, nil
	}
	if err := refuseHealthRead(ErrSystemEventRuleInvalid, j); err != nil {
		pv.Error = err.Error()
		return pv, nil
	}
	// Criteria reading variables preview only for a caller who may read
	// them on the system: the outcome would read their values back (#3255).
	var vars map[string]float64
	if len(j.Variables()) > 0 {
		if err := requireVariableRead(ctx, p.pool, true, varRead, systemTable, sysID); err != nil {
			if errors.Is(err, ErrCriteriaVariableForbidden) {
				pv.Error = "the criteria read a variable outside your variable read here"
				return pv, nil
			}
			return nil, err
		}
		if vars, err = ownerVariables(ctx, p.pool, "", sysID); err != nil {
			return nil, err
		}
	}
	slots, err := p.systemRuleSlots(ctx, p.pool, sysID)
	if err != nil {
		return nil, err
	}
	readable, err := readableMembers(ctx, p.pool, slots, memberRead{compRead, read})
	if err != nil {
		return nil, err
	}
	values, err := p.memberValues(ctx, p.pool, componentIDsOf(j, slots), childrenIn(slots), j)
	if err != nil {
		return nil, err
	}
	er := []evaluatedRule{{e, j}}
	if readsWhole(er) {
		if err := markSatisfying(ctx, p.pool, slots); err != nil {
			return nil, err
		}
	}
	props, metrics := systemKeysRead(er)
	own, err := p.systemOwnValues(ctx, p.pool, []string{sysID}, props, metrics)
	if err != nil {
		return nil, err
	}
	for _, b := range fillsOf(j, slots, values, own[sysID]) {
		pb := SystemEventRuleFill{Applies: b.missing == "", Missing: b.missing, Would: "hold"}
		// A fill naming a member the caller may not read is never evaluated for
		// this caller: its outcome, its reason and its error are all
		// functions of what that member reports, so any of them would read
		// the hidden values back (a draft criteria over them is an oracle).
		// It reads the same whatever they are.
		hidden := false
		for _, id := range b.componentIDs() {
			if !readable[id] {
				hidden = true
			}
		}
		if hidden {
			pb.Applies, pb.Missing = false, PreviewMemberHidden
		}
		for _, s := range j.SlotsRead() {
			m, ok := b.members[s]
			if !ok {
				pb.Slots = append(pb.Slots, SystemEventRuleSlotReading{Slot: s})
				continue
			}
			sm := b.values[s]
			rd := SystemEventRuleSlotReading{Slot: s, ExpectedInput: sm.ExpectedInput, RouteInstance: sm.RouteInstance,
				Values: sm.Values, Instances: sm.Instances}
			if readable[m.componentID] {
				rd.name(m)
			} else {
				// A member the reader may not read is not named, and
				// neither is anything it reports.
				rd.Values, rd.Instances, rd.RouteInstance = nil, nil, ""
			}
			pb.Slots = append(pb.Slots, rd)
		}
		// A slot read whole, or the slot a per-slot fill checks: each
		// member, with what the rule reads on it.
		for _, ws := range b.whole {
			listed := b.fill.Slots[ws.name]
			if b.slot == ws.name && b.fill.Each != nil {
				listed = *b.fill.Each
			}
			for i, m := range ws.members {
				rd := SystemEventRuleSlotReading{Slot: ws.name, RouteInstance: m.route}
				if readable[m.componentID] {
					rd.name(m)
					if i < len(listed.Members) {
						rd.Values = listed.Members[i].Values
					}
				}
				pb.Slots = append(pb.Slots, rd)
			}
		}
		if pb.Applies && !hidden {
			action, _, err := j.DecideFill(b.fill, vars)
			switch {
			case err != nil:
				pb.Error = err.Error()
			case action == rules.Fire:
				pb.Would = "fire"
			case action == rules.Clear:
				pb.Would = "clear"
			}
		}
		pv.Fills = append(pv.Fills, pb)
	}
	return pv, nil
}

// name puts the member in the reading, as a component or as a child system.
func (rd *SystemEventRuleSlotReading) name(m ruleMember) {
	if m.child {
		rd.System, rd.SystemID = m.name, m.componentID
		return
	}
	rd.Component, rd.ComponentID = m.name, m.componentID
}

// readableMembers is which of a system's members the caller may read: the
// components by their component read, the child systems by their system read.
func readableMembers(ctx context.Context, q querier, slots map[string]*ruleSlot, read memberRead) (map[string]bool, error) {
	var comps, children []string
	for _, s := range slots {
		for _, m := range s.members {
			if m.child {
				children = append(children, m.componentID)
			} else {
				comps = append(comps, m.componentID)
			}
		}
	}
	return read.admits(ctx, q, comps, children)
}
