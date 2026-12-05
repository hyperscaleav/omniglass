package storage

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
)

// A standard rule (#3205, ADR-3200) evaluates a standard's slots together. It is
// catalog reference data on the standard (authored under standard:update),
// compiled against an environment generated from the standard's slots and
// the catalog's properties, and evaluated on each conforming system: the alarm
// it raises is the system's (#3204).

// StandardRule is one rule a standard declares over its slots.
type StandardRule struct {
	ID            string
	StandardID    string
	Standard      string
	Name          string
	Label         string
	Description   string
	FireCriteria  string
	ClearCriteria string // empty: clears on the negation of fire
	FireSustain   time.Duration
	ClearSustain  time.Duration
	Severity      string
	Message       string
	Enabled       bool
	// Explains names the rules of the same standard whose alarms this one's
	// alarm explains on a slot both name (#3209).
	Explains []string
	// Reads are the keys the rule reads on each slot, derived from its
	// criteria at save: the dispatch index's rows (#3207).
	Reads []rules.SlotRead
	// CompileError is why the rule no longer compiles against its standard
	// as it stands (a slot withdrawn, a key retired), "" when it does. While
	// set the rule evaluates nothing; it can still be disabled or deleted.
	CompileError string
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// StandardRuleSpec is a rule's write input. A create takes every field
// (Name, FireCriteria and Severity required); an update writes the non-nil
// ones, a pointer to "" clearing ClearCriteria back to the negation of fire.
type StandardRuleSpec struct {
	Name          string
	Label         *string
	Description   *string
	FireCriteria  *string
	ClearCriteria *string
	FireSustain   *time.Duration
	ClearSustain  *time.Duration
	Severity      *string
	Message       *string
	Enabled       *bool
	// Explains names the rules of the same standard whose alarms this
	// rule's alarm explains on a slot both name (#3209); nil leaves it.
	Explains []string
}

// Standard rule sentinels.
var (
	ErrStandardRuleNotFound = errors.New("storage: standard rule not found")
	ErrStandardRuleExists   = errors.New("storage: standard rule already exists")
	// ErrStandardRuleInvalid is a rule refused at save: its criteria (a
	// *rules.CriteriaError is wrapped, naming the field, line and column),
	// a missing field, or a severity level that does not exist.
	ErrStandardRuleInvalid = errors.New("storage: standard rule is invalid")
	// ErrSystemNotConforming is a preview against a system that does not
	// conform to the standard.
	ErrSystemNotConforming = errors.New("storage: system does not conform to the standard")
)

const standardRuleCols = `r.id::text, r.standard_id::text, s.name, r.name, coalesce(r.label, ''), r.description, r.fire_criteria,
	coalesce(r.clear_criteria, ''), r.fire_sustain_seconds, r.clear_sustain_seconds, r.severity, r.message, r.enabled,
	coalesce((select array_agg(x.slot_name || '/' || x.key order by x.slot_name, x.key) from system_event_rule_read x where x.rule_id = r.id), '{}'),
	r.created_at, r.updated_at, r.explains`

func scanStandardRule(row pgx.Row) (*StandardRule, error) {
	var r StandardRule
	var fire, clear int
	var reads []string
	if err := row.Scan(&r.ID, &r.StandardID, &r.Standard, &r.Name, &r.Label, &r.Description, &r.FireCriteria,
		&r.ClearCriteria, &fire, &clear, &r.Severity, &r.Message, &r.Enabled, &reads, &r.CreatedAt, &r.UpdatedAt, &r.Explains); err != nil {
		return nil, err
	}
	r.FireSustain, r.ClearSustain = time.Duration(fire)*time.Second, time.Duration(clear)*time.Second
	for _, x := range reads {
		slot, key, _ := strings.Cut(x, "/")
		r.Reads = append(r.Reads, rules.SlotRead{Slot: slot, Key: key})
	}
	return &r, nil
}

// standardEnvSpec loads what a standard's rules compile against: its slot
// names and the catalog's property and metric names.
func standardEnvSpec(ctx context.Context, q querier, standardID string) (rules.StandardEnvSpec, error) {
	var slots []string
	if err := q.QueryRow(ctx, `select coalesce(array_agg(name order by name), '{}') from system_slot
		where owner_kind = 'standard' and standard_id = $1::uuid`, standardID).Scan(&slots); err != nil {
		return rules.StandardEnvSpec{}, fmt.Errorf("storage: standard slots %s: %w", standardID, err)
	}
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

// compileStandardRule compiles a rule's criteria against its standard.
func compileStandardRule(ctx context.Context, q querier, standardID, fire, clear string) (*rules.StandardEvaluator, error) {
	spec, err := standardEnvSpec(ctx, q, standardID)
	if err != nil {
		return nil, err
	}
	j, err := rules.CompileStandard(spec, fire, clear)
	var ce *rules.CriteriaError
	if errors.As(err, &ce) {
		return nil, fmt.Errorf("%w: %w", ErrStandardRuleInvalid, err)
	}
	return j, err
}

// ListStandardRules lists a standard's rules by name. An unknown standard is
// ErrUnknownStandard.
func (p *PG) ListStandardRules(ctx context.Context, stdRef string) ([]StandardRule, error) {
	stdID, _, err := standardRef(ctx, p.pool, stdRef)
	if err != nil {
		return nil, err
	}
	rows, err := p.pool.Query(ctx, `select `+standardRuleCols+` from system_event_rule r join standard s on s.id = r.standard_id
		where r.standard_id = $1::uuid order by r.name`, stdID)
	if err != nil {
		return nil, fmt.Errorf("storage: list standard rules: %w", err)
	}
	defer rows.Close()
	out := []StandardRule{}
	for rows.Next() {
		r, err := scanStandardRule(rows)
		if err != nil {
			return nil, fmt.Errorf("storage: scan standard rule: %w", err)
		}
		out = append(out, *r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, markCompileErrors(ctx, p.pool, out)
}

// GetStandardRule reads one rule of a standard by name.
func (p *PG) GetStandardRule(ctx context.Context, stdRef, name string) (*StandardRule, error) {
	stdID, _, err := standardRef(ctx, p.pool, stdRef)
	if err != nil {
		return nil, err
	}
	return getStandardRule(ctx, p.pool, stdID, name, false)
}

// markCompileErrors compiles each rule against its standard as it stands and
// records why one no longer compiles: one catalog read for the lot.
func markCompileErrors(ctx context.Context, q querier, rs []StandardRule) error {
	specs := map[string]rules.StandardEnvSpec{}
	for i := range rs {
		spec, ok := specs[rs[i].StandardID]
		if !ok {
			var err error
			if spec, err = standardEnvSpec(ctx, q, rs[i].StandardID); err != nil {
				return err
			}
			specs[rs[i].StandardID] = spec
		}
		if _, err := rules.CompileStandard(spec, rs[i].FireCriteria, rs[i].ClearCriteria); err != nil {
			rs[i].CompileError = err.Error()
		}
	}
	return nil
}

func getStandardRule(ctx context.Context, q querier, standardID, name string, forUpdate bool) (*StandardRule, error) {
	lock := ""
	if forUpdate {
		lock = " for update of r"
	}
	r, err := scanStandardRule(q.QueryRow(ctx, `select `+standardRuleCols+` from system_event_rule r join standard s on s.id = r.standard_id
		where r.standard_id = $1::uuid and r.name = $2`+lock, standardID, name))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrStandardRuleNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("storage: get standard rule %s: %w", name, err)
	}
	one := []StandardRule{*r}
	if err := markCompileErrors(ctx, q, one); err != nil {
		return nil, err
	}
	return &one[0], nil
}

// CreateStandardRule declares a rule on a standard, compiled against it at
// save: a criteria that does not compile is ErrStandardRuleInvalid wrapping
// the *rules.CriteriaError that names the field, line and column. Audited;
// every conforming system's rules are due to be evaluated.
func (p *PG) CreateStandardRule(ctx context.Context, actorID, stdRef string, spec StandardRuleSpec) (*StandardRule, error) {
	if err := ValidateName("system_event_rule", spec.Name); err != nil {
		return nil, err
	}
	if spec.FireCriteria == nil || strings.TrimSpace(*spec.FireCriteria) == "" {
		return nil, fmt.Errorf("%w: fire_criteria is required", ErrStandardRuleInvalid)
	}
	if spec.Severity == nil || *spec.Severity == "" {
		return nil, fmt.Errorf("%w: severity is required", ErrStandardRuleInvalid)
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin create standard rule: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	stdID, _, err := standardRef(ctx, tx, stdRef)
	if err != nil {
		return nil, err
	}
	r := StandardRule{StandardID: stdID, Name: spec.Name, FireCriteria: *spec.FireCriteria, Severity: *spec.Severity, Enabled: true}
	applyStandardRuleSpec(&r, spec)
	ruleID, err := p.writeStandardRuleTx(ctx, tx, &r, true, true)
	if err != nil {
		return nil, err
	}
	out, err := getStandardRule(ctx, tx, stdID, spec.Name, false)
	if err != nil {
		return nil, err
	}
	if err := writeAuditRes(ctx, tx, actorID, "create", "standard_rule", ruleID, nil, out); err != nil {
		return nil, err
	}
	if err := p.markStandardSystemsDue(ctx, tx, stdID); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit create standard rule: %w", err)
	}
	// This process's key set follows its own rule writes at once (#3207).
	if _, err := p.refreshStandardKeys(ctx, p.pool); err != nil {
		return nil, err
	}
	return out, nil
}

// UpdateStandardRule revises a rule in place: the fields the spec sets.
// Disabling it clears its open alarms (reason rule); a changed criteria is
// evaluated again on every conforming system.
func (p *PG) UpdateStandardRule(ctx context.Context, actorID, stdRef, name string, spec StandardRuleSpec) (*StandardRule, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin update standard rule: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	stdID, _, err := standardRef(ctx, tx, stdRef)
	if err != nil {
		return nil, err
	}
	// No evaluation of this standard's systems is in flight past here, so
	// clearing the rule's alarms cannot deadlock with one (see
	// standardRulesLockKey).
	if err := lockAdvisory(ctx, tx, standardRulesLockKey(stdID)); err != nil {
		return nil, err
	}
	before, err := getStandardRule(ctx, tx, stdID, name, true)
	if err != nil {
		return nil, err
	}
	r := *before
	if spec.Name != "" && spec.Name != name {
		if err := ValidateName("system_event_rule", spec.Name); err != nil {
			return nil, err
		}
		r.Name = spec.Name
	}
	applyStandardRuleSpec(&r, spec)
	// Only a changed criteria is compiled again: a rule a slot withdrawal
	// broke can still be relabeled or disabled.
	compile := r.FireCriteria != before.FireCriteria || r.ClearCriteria != before.ClearCriteria
	if _, err := p.writeStandardRuleTx(ctx, tx, &r, false, compile); err != nil {
		return nil, err
	}
	out, err := getStandardRule(ctx, tx, stdID, r.Name, false)
	if err != nil {
		return nil, err
	}
	if err := writeAuditRes(ctx, tx, actorID, "update", "standard_rule", out.ID, before, out); err != nil {
		return nil, err
	}
	// A rule whose criteria, severity or sustains changed no longer stands
	// behind the alarms it raised before: they close, and the rule evaluates
	// again (a still-failing system raises at once under the new rule).
	if !out.Enabled || criteriaMoved(before, out) {
		if err := p.clearStandardRuleAlarms(ctx, tx, actorID, out.ID, "the rule was "+map[bool]string{true: "changed", false: "disabled"}[out.Enabled]); err != nil {
			return nil, err
		}
	}
	if err := p.markStandardSystemsDue(ctx, tx, stdID); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit update standard rule: %w", err)
	}
	// This process's key set follows its own rule writes at once (#3207).
	if _, err := p.refreshStandardKeys(ctx, p.pool); err != nil {
		return nil, err
	}
	return out, nil
}

// criteriaMoved reports whether a rule's evaluation changed.
func criteriaMoved(a, b *StandardRule) bool {
	return a.FireCriteria != b.FireCriteria || a.ClearCriteria != b.ClearCriteria || a.Severity != b.Severity ||
		a.FireSustain != b.FireSustain || a.ClearSustain != b.ClearSustain
}

// DeleteStandardRule withdraws a rule, clearing its open alarms first (reason
// rule) so none is left open with nothing to clear it.
func (p *PG) DeleteStandardRule(ctx context.Context, actorID, stdRef, name string) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin delete standard rule: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	stdID, _, err := standardRef(ctx, tx, stdRef)
	if err != nil {
		return err
	}
	// No evaluation of this standard's systems is in flight past here, so
	// clearing the rule's alarms cannot deadlock with one (see
	// standardRulesLockKey).
	if err := lockAdvisory(ctx, tx, standardRulesLockKey(stdID)); err != nil {
		return err
	}
	before, err := getStandardRule(ctx, tx, stdID, name, true)
	if err != nil {
		return err
	}
	if err := p.clearStandardRuleAlarms(ctx, tx, actorID, before.ID, "the rule was deleted"); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `delete from system_event_rule where id = $1::uuid`, before.ID); err != nil {
		return fmt.Errorf("storage: delete standard rule %s: %w", name, err)
	}
	if err := writeAuditRes(ctx, tx, actorID, "delete", "standard_rule", before.ID, before, nil); err != nil {
		return err
	}
	// Its cleared alarms may root others' consequences: the next evaluation
	// promotes them, as it does when a root clears on its own.
	if err := p.markStandardSystemsDue(ctx, tx, stdID); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: commit delete standard rule: %w", err)
	}
	// This process's key set follows its own rule writes at once (#3207).
	if _, err := p.refreshStandardKeys(ctx, p.pool); err != nil {
		return err
	}
	return nil
}

func applyStandardRuleSpec(r *StandardRule, spec StandardRuleSpec) {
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
	if spec.Explains != nil {
		r.Explains = append([]string{}, spec.Explains...)
	}
}

// writeStandardRuleTx compiles the rule against its standard and writes its
// row and its read index in the caller's transaction, returning its id.
func (p *PG) writeStandardRuleTx(ctx context.Context, tx pgx.Tx, r *StandardRule, create, compile bool) (string, error) {
	if r.FireSustain < 0 || r.ClearSustain < 0 {
		return "", fmt.Errorf("%w: a sustain is never negative", ErrStandardRuleInvalid)
	}
	var j *rules.StandardEvaluator
	if compile {
		var err error
		if j, err = compileStandardRule(ctx, tx, r.StandardID, r.FireCriteria, r.ClearCriteria); err != nil {
			return "", err
		}
	}
	if r.Explains == nil {
		r.Explains = []string{}
	}
	if len(r.Explains) > 0 {
		var missing []string
		if err := tx.QueryRow(ctx, `select coalesce(array_agg(e), '{}') from unnest($2::text[]) e
			where e = $3 or not exists (select 1 from system_event_rule x where x.standard_id = $1::uuid and x.name = e)`,
			r.StandardID, r.Explains, r.Name).Scan(&missing); err != nil {
			return "", fmt.Errorf("storage: check explained rules: %w", err)
		}
		if len(missing) > 0 {
			return "", fmt.Errorf("%w: explains names %s, which is not another rule of this standard", ErrStandardRuleInvalid, strings.Join(missing, ", "))
		}
	}
	var known bool
	if err := tx.QueryRow(ctx, `select exists (select 1 from severity_level where name = $1)`, r.Severity).Scan(&known); err != nil {
		return "", fmt.Errorf("storage: check severity: %w", err)
	}
	if !known {
		return "", fmt.Errorf("%w: severity %q is not a level in the catalog", ErrStandardRuleInvalid, r.Severity)
	}
	var id string
	var err error
	if create {
		err = tx.QueryRow(ctx, `insert into system_event_rule (standard_id, name, label, description, fire_criteria, clear_criteria,
				fire_sustain_seconds, clear_sustain_seconds, severity, message, enabled, explains)
			values ($1::uuid, $2, $3, $4, $5, nullif($6, ''), $7, $8, $9, $10, $11, $12) returning id::text`,
			r.StandardID, r.Name, labelOrNull(r.Label), r.Description, r.FireCriteria, r.ClearCriteria,
			int(r.FireSustain/time.Second), int(r.ClearSustain/time.Second), r.Severity, r.Message, r.Enabled, r.Explains).Scan(&id)
	} else {
		id = r.ID
		_, err = tx.Exec(ctx, `update system_event_rule set name = $2, label = $3, description = $4, fire_criteria = $5,
				clear_criteria = nullif($6, ''), fire_sustain_seconds = $7, clear_sustain_seconds = $8, severity = $9,
				message = $10, enabled = $11, explains = $12, updated_at = now()
			where id = $1::uuid`, r.ID, r.Name, labelOrNull(r.Label), r.Description, r.FireCriteria, r.ClearCriteria,
			int(r.FireSustain/time.Second), int(r.ClearSustain/time.Second), r.Severity, r.Message, r.Enabled, r.Explains)
	}
	if isUniqueViolation(err) {
		return "", ErrStandardRuleExists
	}
	if err != nil {
		return "", fmt.Errorf("storage: write standard rule %s: %w", r.Name, err)
	}
	if j == nil {
		return id, nil
	}
	if _, err := tx.Exec(ctx, `delete from system_event_rule_read where rule_id = $1::uuid`, id); err != nil {
		return "", fmt.Errorf("storage: clear standard rule reads: %w", err)
	}
	reads := j.Reads()
	slots, keys := make([]string, len(reads)), make([]string, len(reads))
	for i, x := range reads {
		slots[i], keys[i] = x.Slot, x.Key
	}
	if _, err := tx.Exec(ctx, `insert into system_event_rule_read (rule_id, standard_id, slot_name, key)
		select $1::uuid, $2::uuid, s, k from unnest($3::text[], $4::text[]) as t(s, k) on conflict do nothing`,
		id, r.StandardID, slots, keys); err != nil {
		return "", fmt.Errorf("storage: write standard rule reads: %w", err)
	}
	return id, nil
}

// --- a system's slots as a standard rule binds them -------------------------

// ruleMember is one member of a slot as a rule binds it.
type ruleMember struct {
	componentID, name, route string
}

// ruleSlot is one of a system's slots as its standard's rules read it:
// whether it counts (an unconditional slot, or a slot of its choice's active
// alternate), its expected input in force, and its members in position order.
type ruleSlot struct {
	name     string
	active   bool
	expected string
	members  []ruleMember
}

// systemRuleSlots resolves a conforming system's slots for its standard's
// rules: the standard's slots only (a rule names its standard's slots), each
// with the system's override of its expected input, its members and their
// routes, and whether it is active (the choice not taken is not).
func (p *PG) systemRuleSlots(ctx context.Context, q txQuerier, systemID string) (map[string]*ruleSlot, error) {
	rows, err := q.Query(ctx, `
		select r.name, coalesce(o.expected_input, r.expected_input, ''),
			coalesce(array_agg(c.id::text order by ra.position) filter (where c.id is not null), '{}'),
			coalesce(array_agg(c.name order by ra.position) filter (where c.id is not null), '{}'),
			coalesce(array_agg(coalesce(ra.route_instance, '') order by ra.position) filter (where c.id is not null), '{}')
		from system s
		join system_slot r on r.owner_kind = 'standard' and r.standard_id = s.standard_id
		left join system_slot_override o on o.system_id = s.id and o.slot_id = r.id
		left join system_slot_assignment ra on ra.system_id = s.id and ra.slot_id = r.id
		left join component c on c.id = ra.component_id
		where s.id = $1::uuid
		group by r.id, r.name, o.expected_input, r.expected_input`, systemID)
	if err != nil {
		return nil, fmt.Errorf("storage: rule slots of %s: %w", systemID, err)
	}
	out := map[string]*ruleSlot{}
	for rows.Next() {
		var s ruleSlot
		var ids, names, routes []string
		if err := rows.Scan(&s.name, &s.expected, &ids, &names, &routes); err != nil {
			rows.Close()
			return nil, fmt.Errorf("storage: scan rule slot: %w", err)
		}
		for i := range ids {
			s.members = append(s.members, ruleMember{componentID: ids[i], name: names[i], route: routes[i]})
		}
		s.active = true
		out[s.name] = &s
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// A slot on the choice not taken does not count (#626): the same fold
	// the system's health makes decides which alternate is active.
	resolved, err := p.resolveHealthSlots(ctx, q, systemID)
	if err != nil {
		return nil, err
	}
	_, _, byID := splitHealthSlots(resolved)
	active := map[string]string{}
	for cid, c := range byID {
		if alt, ok := c.Active(); ok {
			active[cid] = alt.Name
		}
	}
	for _, r := range resolved {
		if r.ChoiceID == nil {
			continue
		}
		if s, ok := out[r.Name]; ok && active[*r.ChoiceID] != *r.AlternateName {
			s.active = false
		}
	}
	return out, nil
}

// memberValues reads members' current values of the keys a rule reads:
// each property series' newest observed or calculated value, and each
// metric series' newest sample, across its observers, by component, key and
// instance.
func (p *PG) memberValues(ctx context.Context, q txQuerier, componentIDs []string, j *rules.StandardEvaluator) (map[string]map[string]map[string]string, error) {
	var props, metrics []string
	for _, r := range j.Reads() {
		if r.Metric {
			metrics = append(metrics, r.Key)
		} else {
			props = append(props, r.Key)
		}
	}
	out, err := propertyMemberValues(ctx, q, componentIDs, props)
	if err != nil || len(metrics) == 0 || len(componentIDs) == 0 {
		return out, err
	}
	days, err := p.metricLane(ctx, q)
	if err != nil {
		return nil, err
	}
	rows, err := q.Query(ctx, `
		select distinct on (s.owner_id, t.name, s.instance) s.owner_id::text, t.name, s.instance, n.value::text
		from metric_series s join metric_type_in_effect() t on t.id = s.metric_type_id
		cross join lateral (`+metricNewestSQL("s.id", days)+`) n
		where s.owner_kind = 'component' and s.owner_id = any($1::uuid[]) and t.name = any($2::text[])
		  and `+liveInstanceSQL("s.instance", "s.source", "s.source_conduit_id", "'component'", "s.owner_id", "$3::text[]", "t.name", "$4::text[]")+`
		order by s.owner_id, t.name, s.instance, n.ts desc`, componentIDs, metrics, transportNames(), nativeKeys())
	if err != nil {
		return nil, fmt.Errorf("storage: member metric values: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var comp, key, inst, v string
		if err := rows.Scan(&comp, &key, &inst, &v); err != nil {
			return nil, fmt.Errorf("storage: scan member metric value: %w", err)
		}
		if out[comp] == nil {
			out[comp] = map[string]map[string]string{}
		}
		if out[comp][key] == nil {
			out[comp][key] = map[string]string{}
		}
		out[comp][key][inst] = v
	}
	return out, rows.Err()
}

func propertyMemberValues(ctx context.Context, q txQuerier, componentIDs, keys []string) (map[string]map[string]map[string]string, error) {
	out := map[string]map[string]map[string]string{}
	if len(componentIDs) == 0 || len(keys) == 0 {
		return out, nil
	}
	rows, err := q.Query(ctx, `
		select distinct on (p.component_id, t.name, p.instance) p.component_id::text, t.name, p.instance, p.value #>> '{}'
		from property p join property_type_in_effect() t on t.id = p.property_type_id
		where p.component_id = any($1::uuid[]) and t.name = any($2::text[]) and p.provenance in ('observed', 'calculated')
		  -- a live observer and instance only (ADR-2877): a retired endpoint's
		  -- last reading is no current value
		  and (p.provenance <> 'observed' or `+liveInstanceSQL("p.instance", "p.source", "p.source_conduit_id", "'component'", "p.component_id", "$3::text[]", "t.name", "$4::text[]")+`)
		order by p.component_id, t.name, p.instance, p.ts desc, p.id desc`, componentIDs, keys, transportNames(), nativeKeys())
	if err != nil {
		return nil, fmt.Errorf("storage: member values: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var comp, key, inst string
		var v *string
		if err := rows.Scan(&comp, &key, &inst, &v); err != nil {
			return nil, fmt.Errorf("storage: scan member value: %w", err)
		}
		if v == nil {
			continue
		}
		if out[comp] == nil {
			out[comp] = map[string]map[string]string{}
		}
		if out[comp][key] == nil {
			out[comp][key] = map[string]string{}
		}
		out[comp][key][inst] = *v
	}
	return out, rows.Err()
}

// ruleBinding is one way a rule's read slots are filled on a system: a
// member per slot. A multi-member slot is evaluated once per member, so a rule
// reading it has one binding per member (the architect's ruling of
// 2026-12-05), and the member is part of the alarm's identity.
type ruleBinding struct {
	members map[string]ruleMember // slot -> member
	values  map[string]rules.SlotMember
	// missing is why the binding does not apply ("" when it does).
	missing string
}

// identity is the binding's part of its alarm's dedup key: each read slot's
// member, by id, in slot order.
func (b ruleBinding) identity(slots []string) string {
	parts := make([]string, 0, len(slots))
	for _, s := range slots {
		if m, ok := b.members[s]; ok {
			parts = append(parts, s+"="+m.componentID)
		}
	}
	return strings.Join(parts, ",")
}

// bindingsOf enumerates a rule's bindings on a system: the product of its
// read slots' members. A read slot that is empty, or inactive (on the choice
// not taken), makes one binding that does not apply.
func bindingsOf(j *rules.StandardEvaluator, slots map[string]*ruleSlot, values map[string]map[string]map[string]string) []ruleBinding {
	read := j.SlotsRead()
	out := []ruleBinding{{members: map[string]ruleMember{}}}
	for _, s := range read {
		rs, ok := slots[s]
		if !ok || !rs.active || len(rs.members) == 0 {
			reason := "slot " + s + " has no member"
			if ok && !rs.active {
				reason = "slot " + s + " is on the choice not taken"
			}
			for i := range out {
				if out[i].missing == "" {
					out[i].missing = reason
				}
			}
			continue
		}
		var next []ruleBinding
		for _, b := range out {
			for _, m := range rs.members {
				nb := ruleBinding{members: map[string]ruleMember{}, missing: b.missing}
				for k, v := range b.members {
					nb.members[k] = v
				}
				nb.members[s] = m
				next = append(next, nb)
			}
		}
		out = next
	}
	for i := range out {
		b := &out[i]
		b.values = map[string]rules.SlotMember{}
		for s, m := range b.members {
			sm := rules.SlotMember{Member: m.name, ExpectedInput: slots[s].expected, RouteInstance: m.route,
				Values: map[string]string{}, Instances: map[string]map[string]string{}}
			for _, r := range j.Reads() {
				if r.Slot != s {
					continue
				}
				series := values[m.componentID][r.Key]
				if r.Instanced {
					if len(series) > 0 {
						sm.Instances[r.Key] = series
					}
				} else if v, ok := series[""]; ok {
					sm.Values[r.Key] = v
				}
			}
			b.values[s] = sm
		}
		if b.missing == "" {
			b.missing = j.Missing(b.values)
		}
	}
	return out
}

// componentIDsOf lists the members of every slot a rule reads.
func componentIDsOf(j *rules.StandardEvaluator, slots map[string]*ruleSlot) []string {
	var ids []string
	for _, s := range j.SlotsRead() {
		if rs, ok := slots[s]; ok {
			for _, m := range rs.members {
				ids = append(ids, m.componentID)
			}
		}
	}
	sort.Strings(ids)
	return slices.Compact(ids)
}

// --- preview -----------------------------------------------------------------

// StandardRulePreview is what one rule reads on a system now and what it
// would do: one binding per member of a multi-member slot.
type StandardRulePreview struct {
	Rule     string
	Error    string
	Bindings []StandardRuleBinding
}

// StandardRuleBinding is one binding's reading: each read slot's member
// (named only within the reader's component read), the values the rule
// reads off it, whether the binding applies, and what it would do.
type StandardRuleBinding struct {
	Slots   []StandardRuleSlotReading
	Applies bool
	Missing string
	Would   string // fire, clear, hold
	Error   string
}

// PreviewMemberHidden is why a preview binding is not evaluated for a caller
// who may not read one of its members: the same words whatever the member
// reports.
const PreviewMemberHidden = "a member of this binding is outside your component read"

// StandardRuleSlotReading is one slot of a binding as a preview shows it.
type StandardRuleSlotReading struct {
	Slot          string
	Component     string // empty when the reader may not read it
	ComponentID   string
	ExpectedInput string
	RouteInstance string
	Values        map[string]string
	Instances     map[string]map[string]string
}

// PreviewStandardRules evaluates a standard's rules (or, with draft set, one
// unsaved rule) against a conforming system as it reads now, writing
// nothing: what each reads and whether it would fire. The system resolves in
// read (system:read; out of scope ErrSystemNotFound); its members are named
// only within compRead. A system not conforming to the standard is
// ErrSystemNotConforming; a draft that does not compile is
// ErrStandardRuleInvalid.
func (p *PG) PreviewStandardRules(ctx context.Context, stdRef, systemName string, draft *StandardRuleSpec, read, compRead scope.Set) ([]StandardRulePreview, error) {
	stdID, _, err := standardRef(ctx, p.pool, stdRef)
	if err != nil {
		return nil, err
	}
	sys, err := scopedByNameInScope(ctx, p.pool, systemConfig, systemName, "system", read)
	if err != nil {
		return nil, err
	}
	var conforms bool
	if err := p.pool.QueryRow(ctx, `select standard_id = $2::uuid from system where id = $1::uuid`, sys.ID, stdID).Scan(&conforms); err != nil {
		return nil, fmt.Errorf("storage: preview conformance: %w", err)
	}
	if !conforms {
		return nil, ErrSystemNotConforming
	}
	type candidate struct {
		name, fire, clear string
	}
	var cands []candidate
	if draft != nil {
		c := candidate{name: draft.Name}
		if draft.FireCriteria != nil {
			c.fire = *draft.FireCriteria
		}
		if draft.ClearCriteria != nil {
			c.clear = *draft.ClearCriteria
		}
		cands = append(cands, c)
	} else {
		rs, err := p.ListStandardRules(ctx, stdID)
		if err != nil {
			return nil, err
		}
		for _, r := range rs {
			cands = append(cands, candidate{r.Name, r.FireCriteria, r.ClearCriteria})
		}
	}
	slots, err := p.systemRuleSlots(ctx, p.pool, sys.ID)
	if err != nil {
		return nil, err
	}
	readable := map[string]bool{}
	var all []string
	for _, s := range slots {
		for _, m := range s.members {
			all = append(all, m.componentID)
		}
	}
	if len(all) > 0 {
		cf := newReadFilter(componentTable, compRead, 2)
		rows, err := p.pool.Query(ctx, cf.With+`select id::text from component where id = any($1::uuid[]) and `+cf.Pred("id"), append([]any{all}, cf.Args...)...)
		if err != nil {
			return nil, fmt.Errorf("storage: preview readable members: %w", err)
		}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return nil, err
			}
			readable[id] = true
		}
		rows.Close()
	}
	out := []StandardRulePreview{}
	for _, c := range cands {
		pv := StandardRulePreview{Rule: c.name, Bindings: []StandardRuleBinding{}}
		j, err := compileStandardRule(ctx, p.pool, stdID, c.fire, c.clear)
		if err != nil {
			if draft != nil {
				return nil, err
			}
			pv.Error = err.Error()
			out = append(out, pv)
			continue
		}
		values, err := p.memberValues(ctx, p.pool, componentIDsOf(j, slots), j)
		if err != nil {
			return nil, err
		}
		for _, b := range bindingsOf(j, slots, values) {
			pb := StandardRuleBinding{Applies: b.missing == "", Missing: b.missing, Would: "hold"}
			// A binding naming a member outside compRead is never evaluated
			// for this caller: its outcome, its reason and its error are
			// all functions of what that member reports, so any of them
			// would read the hidden values back (a draft criteria over
			// them is an oracle). It reads the same whatever they are.
			hidden := false
			for _, m := range b.members {
				if !readable[m.componentID] {
					hidden = true
				}
			}
			if hidden {
				pb.Applies, pb.Missing = false, PreviewMemberHidden
			}
			for _, s := range j.SlotsRead() {
				m, ok := b.members[s]
				if !ok {
					pb.Slots = append(pb.Slots, StandardRuleSlotReading{Slot: s})
					continue
				}
				sm := b.values[s]
				rd := StandardRuleSlotReading{Slot: s, ExpectedInput: sm.ExpectedInput, RouteInstance: sm.RouteInstance,
					Values: sm.Values, Instances: sm.Instances}
				if readable[m.componentID] {
					rd.Component, rd.ComponentID = m.name, m.componentID
				} else {
					// A member the reader may not read is not named, and
					// neither is anything it reports.
					rd.Values, rd.Instances, rd.RouteInstance = nil, nil, ""
				}
				pb.Slots = append(pb.Slots, rd)
			}
			if pb.Applies && !hidden {
				action, _, err := j.Decide(b.values)
				switch {
				case err != nil:
					pb.Error = err.Error()
				case action == rules.Fire:
					pb.Would = "fire"
				case action == rules.Clear:
					pb.Would = "clear"
				}
			}
			pv.Bindings = append(pv.Bindings, pb)
		}
		out = append(out, pv)
	}
	return out, nil
}

// clearStandardRuleAlarms clears every open alarm a standard rule raised,
// with reason rule, each in the caller's transaction.
func (p *PG) clearStandardRuleAlarms(ctx context.Context, tx pgx.Tx, actorID, ruleID, message string) error {
	rows, err := tx.Query(ctx, `select id::text, system_id::text from alarm where system_event_rule_id = $1::uuid and cleared_at is null
		order by system_id, id for update`, ruleID)
	if err != nil {
		return fmt.Errorf("storage: open alarms of standard rule %s: %w", ruleID, err)
	}
	type open struct{ id, sys string }
	var opens []open
	for rows.Next() {
		var o open
		if err := rows.Scan(&o.id, &o.sys); err != nil {
			rows.Close()
			return err
		}
		opens = append(opens, o)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, o := range opens {
		if _, err := p.clearSystemAlarmTx(ctx, tx, actorID, ownerRef{ID: o.sys}, o.id, ClearReasonRule, message); err != nil {
			return err
		}
	}
	return nil
}

// markStandardSystemsDue marks every system conforming to a standard due to
// have its standard rules evaluated (#3207).
func (p *PG) markStandardSystemsDue(ctx context.Context, q txQuerier, standardID string) error {
	rows, err := q.Query(ctx, `select id::text from system where standard_id = $1::uuid`, standardID)
	if err != nil {
		return fmt.Errorf("storage: conforming systems of %s: %w", standardID, err)
	}
	ids, err := scanNames(rows, "conforming systems")
	if err != nil {
		return err
	}
	return p.markStandardRulesDue(ctx, q, ids...)
}
