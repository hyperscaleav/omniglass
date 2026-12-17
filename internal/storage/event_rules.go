package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

// EventRule is the authored config that records what happened and raises
// alarms (#918, #819, #948): it reads one sample key on its lane, fires when
// FireCriteria holds for FireSustain, clears when ClearCriteria (or, when
// nil, the negation of FireCriteria) holds for ClearSustain. It names the
// event type it writes when it fires (FireEventType, required)
// and, optionally, when it ends (ClearEventType, "" for none), both by name
// from the event_type catalog. Severity is the level its alarm is raised at,
// by name; "" is an informational rule, which raises no alarm. Version bumps
// on every update. Official rules ship with the boot seed and are read-only.
// It applies on a component where a binding reaches it (EventRuleBinding).
type EventRule struct {
	ID            string
	Name          string
	Label         string
	Description   string
	SampleKey     string
	SampleLane    rules.Lane
	FireCriteria  rules.Criteria
	ClearCriteria *rules.Criteria
	FireSustain   time.Duration
	ClearSustain  time.Duration
	// SampleWindow, when set (a metric rule only), binds window in its
	// criteria: the series' points over that span, oldest first (#1985).
	SampleWindow   time.Duration
	Severity       string
	FireEventType  string
	ClearEventType string
	Message        string
	Enabled        bool
	Official       bool
	Version        int
	CreatedAt      time.Time
	UpdatedAt      time.Time
	// The rule's live state as counts, read beside it (never authored, never
	// audited): the alarms it raised that are still open, and its streaks
	// waiting out a sustain. EventRuleState lists them.
	OpenAlarms     int `json:"-"`
	PendingStreaks int `json:"-"`
	// Firing counts the firings the rule holds
	// (#951), informational or not.
	Firing int `json:"-"`
	// LastJudgedAt is when the rule last evaluated a sample, to within
	// liveStampEvery; nil when it never has. It moves only when the rule
	// evaluates a sample (a changed value, or a streak, a window, an age or a
	// variable it reads), so a key that keeps arriving at the same value
	// leaves it. A fact about the rule, naming no component.
	LastJudgedAt *time.Time `json:"-"`
	// CriteriaError is why the rule's stored criteria do not compile (a
	// property's data type changed under them, a row the backfill left in
	// short form); nil when they compile. Read beside the rule, never stored.
	CriteriaError *CriteriaFault `json:"-"`
	// CriteriaWarnings are the warnings the stored criteria compile with
	// (#1021): notes, never a fault; the rule judges all the same. Read
	// beside the rule, never stored.
	CriteriaWarnings []CriteriaFault `json:"-"`
	// Variables are the variables the stored criteria read, by name, sorted
	// (#3255), from the same compile. Read beside the rule, never stored.
	Variables []string `json:"-"`
	// The event types' ids, resolved from their names on a write.
	fireTypeID, clearTypeID string
	// resolveIn is the one namespace the rule's names resolve in, builtin for a
	// rule the boot seed ships; empty is the search path (#1432).
	resolveIn string
	// dataType is the sample key's property data type (string, bool, json)
	// on the property lane, "" on the metric lane or for a key that is gone:
	// it types the value the criteria read (#957).
	dataType string
	// upstream are the keys the rule, or any of its bindings, reads through a
	// relationship (#3634), each with its lane and type.
	upstream upstreamKeys
	// criteriaFrom, on the copy a binding's override makes (effectiveRule),
	// names the binding versions its criteria came from; "" is the rule's
	// own. It keys the compiled criteria (ruleJudges).
	criteriaFrom string
}

// CriteriaFault is a rule's criteria compile error, or a warning, as a
// reader sees it: which criteria, the 1-based line and column (0 when it has
// none), the message, and the diagnostic's code when a registered rule
// (#1021) gave it.
type CriteriaFault struct {
	Field   string
	Line    int
	Column  int
	Message string
	Code    string
}

// EventRuleSpec is a rule to create. An empty Severity is an informational
// rule; an empty ClearEventType writes no clear event. It applies nowhere
// until it is bound.
type EventRuleSpec struct {
	Name         string
	Label        string
	Description  string
	SampleKey    string
	Fire         rules.Criteria
	Clear        *rules.Criteria
	FireSustain  time.Duration
	ClearSustain time.Duration
	SampleWindow time.Duration
	Severity     string
	Message      string
	Enabled      *bool

	FireEventType, ClearEventType string
	// VariableRead is the caller's variable read scope (#3255): criteria
	// reading a variable need it over every owner they evaluate on
	// (ErrCriteriaVariableForbidden). It grants nothing else.
	VariableRead scope.Set
	// ComponentRead is the caller's component read scope (#3634): criteria
	// reading a value through a relationship need it all-scope
	// (ErrCriteriaUpstreamForbidden). It grants nothing else.
	ComponentRead scope.Set
	// Bind, on a create, binds the new rule at this point (its Product,
	// Component or Transport) in the same transaction, as every rule kind's
	// create may (#3333): a point the rule does not fit refuses the create
	// and leaves no rule. BindRead and BindAction are the caller's component
	// read and update scopes the bind is held to, as CreateEventRuleBinding
	// holds them.
	Bind                 *EventRuleBindingSpec
	BindRead, BindAction scope.Set
}

// EventRulePatch carries an update; nil is unchanged. ClearNegates, when
// true, drops the clear criterion so the rule clears on the negation of its
// fire criterion. An empty Severity makes the rule informational and an empty
// ClearEventType drops the clear event; an empty FireEventType is refused.
type EventRulePatch struct {
	Label        *string
	Description  *string
	SampleKey    *string
	Fire         *rules.Criteria
	Clear        *rules.Criteria
	ClearNegates bool
	FireSustain  *time.Duration
	ClearSustain *time.Duration
	SampleWindow *time.Duration
	Severity     *string
	Message      *string
	Enabled      *bool

	FireEventType, ClearEventType *string
	// VariableRead is the caller's variable read scope (#3255): criteria
	// reading a variable need it over every owner they evaluate on
	// (ErrCriteriaVariableForbidden). It grants nothing else.
	VariableRead scope.Set
	// ComponentRead is EventRuleSpec's.
	ComponentRead scope.Set
}

// Event rule sentinels.
var (
	ErrEventRuleNotFound  = errors.New("storage: event rule not found")
	ErrEventRuleExists    = errors.New("storage: an event rule already has that name")
	ErrEventRuleOfficial  = errors.New("storage: an official event rule is read-only")
	ErrEventRuleInvalid   = errors.New("storage: event rule is invalid")
	ErrEventRuleForbidden = errors.New("storage: writing an event rule needs an all-scope grant")
)

// ruleCols is the rule read shape, its columns qualified by alias ("" for
// none, "r." in a join).
func ruleCols(a string) string {
	return fmt.Sprintf(`%[1]sid, %[1]sname, coalesce(%[1]slabel, ''), %[1]sdescription, %[1]ssample_key, %[1]ssample_lane,
	%[1]sfire_criteria, %[1]sclear_criteria,
	(extract(epoch from %[1]sfire_sustain) * 1000000)::bigint, (extract(epoch from %[1]sclear_sustain) * 1000000)::bigint,
	(extract(epoch from %[1]ssample_window) * 1000000)::bigint,
	coalesce(%[1]sseverity, ''), (select name from event_type where id = %[1]sfire_event_type_id),
	coalesce((select name from event_type where id = %[1]sclear_event_type_id), ''), %[1]smessage, %[1]senabled, %[1]sofficial, %[1]sversion, %[1]screated_at, %[1]supdated_at,
	coalesce((select data_type from property_type_in_effect() property_type where name = %[1]ssample_key and %[1]ssample_lane = 'property'), ''),
	`+upstreamColumn, a)
}

var eventRuleCols = ruleCols("")

// scanEventRuleAfter scans leading columns into lead, then a rule.
func scanEventRuleAfter(row pgx.Row, lead ...any) (EventRule, error) {
	return scanEventRuleWith(row, lead...)
}

func scanEventRule(row pgx.Row) (EventRule, error) {
	return scanEventRuleWith(row)
}

// scanEventRuleTrailing scans a rule, then trailing columns into trail.
func scanEventRuleTrailing(row pgx.Row, trail ...any) (EventRule, error) {
	return scanEventRuleCols(row, nil, trail)
}

func scanEventRuleWith(row pgx.Row, lead ...any) (EventRule, error) {
	return scanEventRuleCols(row, lead, nil)
}

func scanEventRuleCols(row pgx.Row, lead, trail []any) (EventRule, error) {
	var r EventRule
	var fire, clear, upstream []byte
	var lane string
	var fireUs, clearUs, windowUs int64
	dest := append(lead, &r.ID, &r.Name, &r.Label, &r.Description, &r.SampleKey, &lane, &fire, &clear,
		&fireUs, &clearUs, &windowUs, &r.Severity, &r.FireEventType, &r.ClearEventType, &r.Message, &r.Enabled, &r.Official, &r.Version, &r.CreatedAt, &r.UpdatedAt, &r.dataType, &upstream)
	dest = append(dest, trail...)
	err := row.Scan(dest...)
	if err != nil {
		return r, err
	}
	r.SampleLane = rules.Lane(lane)
	r.FireSustain, r.ClearSustain = time.Duration(fireUs)*time.Microsecond, time.Duration(clearUs)*time.Microsecond
	r.SampleWindow = time.Duration(windowUs) * time.Microsecond
	if r.upstream, err = decodeUpstreamKeys(upstream); err != nil {
		return r, err
	}
	if err := json.Unmarshal(fire, &r.FireCriteria); err != nil {
		return r, fmt.Errorf("storage: event rule %q fire criteria: %w", r.Name, err)
	}
	if len(clear) > 0 {
		var c rules.Criteria
		if err := json.Unmarshal(clear, &c); err != nil {
			return r, fmt.Errorf("storage: event rule %q clear criteria: %w", r.Name, err)
		}
		r.ClearCriteria = &c
	}
	return r, nil
}

func invalidRule(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrEventRuleInvalid, fmt.Sprintf(format, a...))
}

// maxSustain bounds a sustain: a year is past any firing worth holding an
// alarm open for, and well inside what a duration and an interval both hold.
const maxSustain = 365 * 24 * time.Hour

// ruleChecks says which of a rule's references to validate: all of them on
// create; on update only what the patch changed from the stored rule, so a
// rule whose key was deleted can still be edited (relabelled, disabled) by a
// client that restates every field.
type ruleChecks struct {
	key, criteria bool
}

var checkAll = ruleChecks{key: true, criteria: true}

// prepareEventRule validates a rule against the catalogs, setting the lane
// its key reads.
func prepareEventRule(ctx context.Context, q querier, r *EventRule, check ruleChecks) error {
	if err := ValidateName("component_event_rule", r.Name); err != nil {
		return fmt.Errorf("%w: %w", ErrEventRuleInvalid, err)
	}
	for _, d := range []time.Duration{r.FireSustain, r.ClearSustain} {
		if d < 0 || d > maxSustain {
			return invalidRule("a sustain must be between 0s and %s", maxSustain)
		}
		if d%time.Microsecond != 0 {
			return invalidRule("a sustain is kept to the microsecond; %s is finer", d)
		}
	}
	if r.SampleWindow < 0 || r.SampleWindow > rules.MaxSampleWindow {
		return invalidRule("a sample window must be between 0s and %s", rules.MaxSampleWindow)
	}
	if r.SampleWindow%time.Microsecond != 0 {
		return invalidRule("a sample window is kept to the microsecond; %s is finer", r.SampleWindow)
	}
	if check.key {
		if err := resolveRuleLane(ctx, q, r); err != nil {
			return err
		}
	}
	if check.key || check.criteria {
		// Compiled against the key's lane and data type: a criterion that
		// does not compile (an unknown binding, a non-bool result, a bad
		// short form) is refused with its field, line and column, and is
		// never stored. The stored form is always the expression (#957).
		j, upstream, err := compileEventRule(ctx, q, *r, r.FireCriteria, r.ClearCriteria)
		var fault *rules.CriteriaError
		if err != nil && !errors.As(err, &fault) {
			return err
		}
		if err != nil {
			return fmt.Errorf("%w: %w", ErrEventRuleInvalid, err)
		}
		r.upstream = r.upstream.with(upstream)
		r.FireCriteria, r.ClearCriteria = j.Fire(), j.Clear()
		if err := checkSampleWindow(*r, j); err != nil {
			return err
		}
	} else {
		lowerStored(r)
	}
	return resolveRuleEventTypes(ctx, q, r)
}

// checkSampleWindow refuses a sample window the criteria cannot use (#1985):
// only a metric has a series to read back, criteria that read window need one
// to read (without it the list is always empty, so a trend never moves), and
// a window no criterion reads would be fetched for nothing.
func checkSampleWindow(r EventRule, j *rules.Judge) error {
	reads := j.ReadsWindow()
	switch {
	case r.SampleWindow > 0 && r.SampleLane != rules.LaneMetric:
		return invalidRule("a sample window reads a metric's history; %q is a property", r.SampleKey)
	case reads && r.SampleWindow == 0:
		return invalidRule("the criteria read window, so the rule needs a sample_window to fill it")
	case !reads && r.SampleWindow > 0:
		return invalidRule("a sample_window is set but no criterion reads window")
	}
	return nil
}

// resolveRuleEventTypes resolves a rule's event types by name: the fire type
// is required, the clear type optional, and each must be registered and a key
// an event rule may write (not a reserved one). A type
// a rule names cannot be deleted (the reference restricts it), so a stored
// name always resolves and an unchanged one never blocks an edit.
func resolveRuleEventTypes(ctx context.Context, q querier, r *EventRule) error {
	if r.FireEventType == "" {
		return invalidRule("a rule names the event type it writes when it fires (fire_event_type)")
	}
	resolve := func(field, name string) (string, error) {
		// A rule's event is the rule's: never a key another writer owns
		// (ADR-0161), such as the outpost's collection-failed.
		if c, ok := writerclass.Reserved(name); ok {
			return "", invalidRule("%s %q: %s", field, name, writerclass.Refusal(c, name, writerclass.EventRule, ""))
		}
		var id string
		err := q.QueryRow(ctx, `select t.id::text from `+catalogRows("event_type", r.resolveIn)+` t where t.name = $1`, name).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return "", invalidRule("%s %q is not a registered event type", field, name)
		}
		if err != nil {
			return "", fmt.Errorf("storage: check rule %s: %w", field, err)
		}
		return id, nil
	}
	var err error
	if r.fireTypeID, err = resolve("fire_event_type", r.FireEventType); err != nil {
		return err
	}
	r.clearTypeID = ""
	if r.ClearEventType != "" {
		if r.clearTypeID, err = resolve("clear_event_type", r.ClearEventType); err != nil {
			return err
		}
	}
	return nil
}

// healthInputRefusal is why an event rule may not read health. The calc rules
// say the same (ErrCalcRuleInvalid), so one reason reads the same everywhere.
const healthInputRefusal = healthKey + " may not be an input: it is computed from alarms, so a rule reading it could feed back through its own alarm"

func resolveRuleLane(ctx context.Context, q querier, r *EventRule) error {
	if r.SampleKey == healthKey {
		return invalidRule("sample key %q: %s", r.SampleKey, healthInputRefusal)
	}
	// The lane is the one the ingest catalog resolves the name to (#1307,
	// #1432): the search path, local then builtin. A shipped rule resolves inside builtin
	// (resolveIn), the catalog it shipped against.
	holders, err := nameHolders(ctx, q, r.SampleKey)
	if err != nil {
		return fmt.Errorf("storage: check rule sample key: %w", err)
	}
	h, _, _ := ResolveNameLane(r.SampleKey, holders)
	if r.resolveIn != "" {
		h, _ = ResolveNameIn(r.resolveIn, holders)
	}
	switch h.Lane {
	case "property":
		r.SampleLane = rules.LaneProperty
		if err := q.QueryRow(ctx, `select data_type from property_type where name = $1 and namespace = $2`, r.SampleKey, h.Namespace).Scan(&r.dataType); err != nil {
			return fmt.Errorf("storage: check rule sample key: %w", err)
		}
	case "metric":
		r.SampleLane, r.dataType = rules.LaneMetric, ""
	default:
		return invalidRule("sample key %q is not a registered property or metric", r.SampleKey)
	}
	return nil
}

// ErrSampleKeyNotFound is a sample key that is no registered property or
// metric.
var ErrSampleKeyNotFound = errors.New("storage: sample key is not a registered property or metric")

// SampleKeyType reads which lane a sample key reads and, for a property, its
// data type ("" for a metric): what types the value an expression over its
// samples reads (#958). A catalog read: no scope, like the catalogs.
func (p *PG) SampleKeyType(ctx context.Context, key string) (rules.Lane, string, error) {
	r := EventRule{SampleKey: key}
	if err := resolveRuleLane(ctx, p.pool, &r); err != nil {
		if errors.Is(err, ErrEventRuleInvalid) {
			return "", "", ErrSampleKeyNotFound
		}
		return "", "", err
	}
	return r.SampleLane, r.dataType, nil
}

// lowerStored rewrites a stored short-form criterion (one a row written
// outside the gateway still holds) to its expression where it lowers; one
// that does not is left for the judge to refuse, holding the rule.
func lowerStored(r *EventRule) {
	if low, err := rules.Lower(r.FireCriteria, r.SampleLane, r.dataType); err == nil {
		r.FireCriteria = low
	}
	if r.ClearCriteria != nil {
		if low, err := rules.Lower(*r.ClearCriteria, r.SampleLane, r.dataType); err == nil {
			r.ClearCriteria = &low
		}
	}
}

// mapRuleWriteErr turns a write's constraint violation into a sentinel.
func mapRuleWriteErr(err error, name string) error {
	if isUniqueViolation(err) {
		return ErrEventRuleExists
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23503" {
		if pgErr.ConstraintName == "component_event_rule_severity_fkey" {
			return invalidRule("severity level does not exist")
		}
		return invalidRule("event type does not exist")
	}
	return fmt.Errorf("storage: write event rule %q: %w", name, err)
}

// nullIfEmpty writes "" as SQL NULL: an informational rule's severity, a
// rule's absent clear event type.
func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func ruleArgs(r EventRule) ([]byte, any, error) {
	fire, err := json.Marshal(r.FireCriteria)
	if err != nil {
		return nil, nil, err
	}
	var clear any
	if r.ClearCriteria != nil {
		b, err := json.Marshal(r.ClearCriteria)
		if err != nil {
			return nil, nil, err
		}
		clear = b
	}
	return fire, clear, nil
}

// ruleInForceSQL is every firing a rule holds, as the evaluator
// judges it (firingInForce): its firing row, and an alarm it holds
// open on a series with no row behind it (an older binary's, mid-upgrade),
// since the alarm opened, its instance parsed from its key under either rule
// segment (ruleKeyInstance: the uuid, or an older replica's name). Columns:
// rule_id, component_id, instance, since. The live state reads it, so open alarms never outnumber firings.
var ruleInForceSQL = `(select rule_id, component_id, instance, since from component_event_rule_firing
	union all
	select o.rule_id, o.component_id, o.instance, o.since from (
		select a.raised_by_rule_id as rule_id, a.component_id, a.raised_at as since,
			` + ruleKeyInstanceSQL("a.dedup_key") + ` as instance
		from alarm a
		where a.cleared_at is null and a.raised_by_rule_id is not null and a.dedup_key like 'rule:%'
	) o
	where not exists (select 1 from component_event_rule_firing c where c.rule_id = o.rule_id and c.component_id = o.component_id
		and c.instance = o.instance))`

// ruleCountsJoin aggregates every rule's live state once, joined to the rule
// rows by id: open alarms it raised, its pending streaks, and its firings, each counted only on a component the filter admits.
func ruleCountsJoin(f readFilter) string {
	return ` left join (select raised_by_rule_id as rule_id, count(*) as n from alarm
		where cleared_at is null and raised_by_rule_id is not null and ` + f.Pred("component_id") + `
		group by raised_by_rule_id) oa on oa.rule_id = r.id
	left join (select rule_id, count(*) as n from component_event_rule_state where ` + f.Pred("component_id") + `
		group by rule_id) ps on ps.rule_id = r.id
	left join (select k.rule_id, count(*) as n from ` + ruleInForceSQL + ` k where ` + f.Pred("k.component_id") + `
		group by k.rule_id) ci on ci.rule_id = r.id`
}

// ListEventRules lists every rule, by name, each with its live state as
// counts in the same query. Rules read like a catalog, so every rule is
// listed whatever the caller's scope; the counts are scoped, counting only
// the alarms and streaks on components the visible component read scope
// admits.
func (p *PG) ListEventRules(ctx context.Context, visible scope.Set) ([]EventRule, error) {
	f := newReadFilter(componentTable, visible, 1)
	rows, err := p.pool.Query(ctx, f.With+`select `+ruleCols("r.")+`, coalesce(oa.n, 0), coalesce(ps.n, 0), coalesce(ci.n, 0), lj.last_judged_at
		from component_event_rule r`+ruleCountsJoin(f)+` left join component_event_rule_live lj on lj.rule_id = r.id order by r.name`, f.Args...)
	if err != nil {
		return nil, fmt.Errorf("storage: list event rules: %w", err)
	}
	defer rows.Close()
	var out []EventRule
	for rows.Next() {
		var open, pending, inForce int
		var judged *time.Time
		r, err := scanEventRuleTrailing(rows, &open, &pending, &inForce, &judged)
		if err != nil {
			return nil, err
		}
		r.OpenAlarms, r.PendingStreaks, r.Firing, r.LastJudgedAt = open, pending, inForce, judged
		p.withCriteriaNotes(&r)
		out = append(out, r)
	}
	return out, rows.Err()
}

// countRuleState reads one rule's live state as counts, over the components
// the visible scope admits.
func countRuleState(ctx context.Context, q querier, r *EventRule, visible scope.Set) error {
	f := newReadFilter(componentTable, visible, 2)
	args := append([]any{r.ID}, f.Args...)
	if err := q.QueryRow(ctx, f.With+`select (select count(*) from alarm where raised_by_rule_id = $1 and cleared_at is null
			and `+f.Pred("component_id")+`),
		(select count(*) from component_event_rule_state where rule_id = $1 and `+f.Pred("component_id")+`),
		(select count(*) from `+ruleInForceSQL+` k where k.rule_id = $1 and `+f.Pred("k.component_id")+`)`,
		args...).Scan(&r.OpenAlarms, &r.PendingStreaks, &r.Firing); err != nil {
		return fmt.Errorf("storage: count event rule %q state: %w", r.Name, err)
	}
	return nil
}

// GetEventRule reads one rule by name, whatever the caller's scope, with its
// live state as counts over the components the visible scope admits.
func (p *PG) GetEventRule(ctx context.Context, name string, visible scope.Set) (*EventRule, error) {
	var judged *time.Time
	r, err := scanEventRuleTrailing(p.pool.QueryRow(ctx, `select `+ruleCols("r.")+`, lj.last_judged_at from `+refRows("component_event_rule", name)+` r
		left join component_event_rule_live lj on lj.rule_id = r.id where r.`+catalogRefCol(name)+` = $1`, name), &judged)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrEventRuleNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("storage: get event rule %q: %w", name, err)
	}
	r.LastJudgedAt = judged
	p.withCriteriaNotes(&r)
	if err := countRuleState(ctx, p.pool, &r, visible); err != nil {
		return nil, err
	}
	return &r, nil
}

// CreateEventRule authors an operator rule, audited; it needs an all-scope
// create grant, since a rule's bindings may reach the whole fleet. It is
// bound nowhere until a binding is made. The counts
// it returns are fleet-wide; a caller narrower than that re-reads the rule.
func (p *PG) CreateEventRule(ctx context.Context, actorID string, spec EventRuleSpec, create scope.Set) (*EventRule, error) {
	if !create.All {
		return nil, ErrEventRuleForbidden
	}
	r := EventRule{Name: spec.Name, Label: spec.Label, Description: spec.Description,
		SampleKey: spec.SampleKey, FireCriteria: spec.Fire, ClearCriteria: spec.Clear, FireSustain: spec.FireSustain,
		ClearSustain: spec.ClearSustain, SampleWindow: spec.SampleWindow, Severity: spec.Severity, FireEventType: spec.FireEventType,
		ClearEventType: spec.ClearEventType, Message: spec.Message, Enabled: true}
	if spec.Enabled != nil {
		r.Enabled = *spec.Enabled
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin create event rule: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// The names its criteria read, locked first (rule_variables.go). A create
	// that binds takes the bind route's order: the names its criteria and the
	// binding's overrides read, then the point's rows, before any other row.
	srcs := criteriaSources(&r.FireCriteria, r.ClearCriteria)
	if spec.Bind != nil {
		srcs = append(srcs, criteriaSources(spec.Bind.Overrides.Fire, spec.Bind.Overrides.Clear)...)
	}
	if err := lockVariableNames(ctx, tx, srcs...); err != nil {
		return nil, err
	}
	if spec.Bind != nil {
		if err := lockPoint(ctx, tx, spec.Bind.Product, spec.Bind.Component); err != nil {
			return nil, err
		}
	}
	if err := prepareEventRule(ctx, tx, &r, checkAll); err != nil {
		return nil, err
	}
	vars, err := eventRuleVariables(ctx, tx, r, spec.VariableRead)
	if err != nil {
		return nil, err
	}
	if err := requireUpstreamRead(r.FireCriteria, r.ClearCriteria, spec.ComponentRead); err != nil {
		return nil, err
	}
	fire, clear, err := ruleArgs(r)
	if err != nil {
		return nil, err
	}
	created, err := scanEventRule(tx.QueryRow(ctx, `insert into component_event_rule (name, label, description,
		sample_key, sample_lane, fire_criteria, clear_criteria, fire_sustain, clear_sustain, severity, message, enabled, official,
		fire_event_type_id, clear_event_type_id, sample_window)
		values ($1, $2, $3, $4, $5, $6, $7, make_interval(secs => $8::float8 / 1000000), make_interval(secs => $9::float8 / 1000000), $10, $11, $12, false,
		$13::uuid, $14::uuid, make_interval(secs => $15::float8 / 1000000))
		returning `+eventRuleCols,
		r.Name, labelOrNull(r.Label), r.Description, r.SampleKey, string(r.SampleLane), fire, clear,
		r.FireSustain.Microseconds(), r.ClearSustain.Microseconds(), nullIfEmpty(r.Severity), r.Message, r.Enabled,
		r.fireTypeID, nullIfEmpty(r.clearTypeID), r.SampleWindow.Microseconds()))
	if err != nil {
		return nil, mapRuleWriteErr(err, r.Name)
	}
	if err := writeVariableReads(ctx, tx, componentVariableReads, created.ID, "", vars); err != nil {
		return nil, err
	}
	if err := writeUpstreamReads(ctx, tx, created.ID, "", r.FireCriteria, r.ClearCriteria, r.upstream); err != nil {
		return nil, err
	}
	created.upstream = r.upstream
	if err := p.settleRuleWrite(ctx, tx, actorID, nil, created); err != nil {
		return nil, err
	}
	if err := writeAuditRes(ctx, tx, actorID, "create", "component_event_rule", created.ID, nil, created); err != nil {
		return nil, err
	}
	if spec.Bind != nil {
		// The point's rows and the names are held from the top; taking them
		// again here is a no-op, and the rule is this transaction's alone.
		if _, err := p.createBindingTx(ctx, tx, actorID, created.ID, *spec.Bind, spec.BindRead, spec.BindAction, true); err != nil {
			return nil, err
		}
	}
	if err := countRuleState(ctx, tx, &created, scope.Set{All: true}); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit create event rule: %w", err)
	}
	p.withCriteriaNotes(&created)
	return &created, nil
}

func lockMutableEventRule(ctx context.Context, tx pgx.Tx, name string) (EventRule, error) {
	r, err := scanEventRule(tx.QueryRow(ctx, `select `+eventRuleCols+` from component_event_rule where id = (select r.id from `+refRows("component_event_rule", name)+` r where r.`+catalogRefCol(name)+` = $1) for update`, name))
	if errors.Is(err, pgx.ErrNoRows) {
		return r, ErrEventRuleNotFound
	}
	if err != nil {
		return r, fmt.Errorf("storage: read event rule %q: %w", name, err)
	}
	if r.Official {
		return r, ErrEventRuleOfficial
	}
	return r, nil
}

// UpdateEventRule patches an operator rule, bumping its version, audited; it
// needs an all-scope update grant. Its counts are fleet-wide, as on create.
func (p *PG) UpdateEventRule(ctx context.Context, actorID, name string, patch EventRulePatch, action scope.Set) (*EventRule, error) {
	if !action.All {
		return nil, ErrEventRuleForbidden
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin update event rule: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// The names the patch's criteria read, locked before the rule's row
	// (rule_variables.go); a name the stored criteria keep reading is
	// already held to the catalog by the read index.
	if err := lockVariableNames(ctx, tx, criteriaSources(patch.Fire, patch.Clear)...); err != nil {
		return nil, err
	}
	old, err := lockMutableEventRule(ctx, tx, name)
	if err != nil {
		return nil, err
	}
	r := old
	if patch.Label != nil {
		r.Label = *patch.Label
	}
	if patch.Description != nil {
		r.Description = *patch.Description
	}
	if patch.SampleKey != nil {
		r.SampleKey = *patch.SampleKey
	}
	if patch.Fire != nil {
		r.FireCriteria = *patch.Fire
	}
	if patch.Clear != nil && patch.ClearNegates {
		return nil, invalidRule("set a clear criterion or clear_negates, not both")
	}
	if patch.Clear != nil {
		c := *patch.Clear
		r.ClearCriteria = &c
	}
	if patch.ClearNegates {
		r.ClearCriteria = nil
	}
	if patch.FireSustain != nil {
		r.FireSustain = *patch.FireSustain
	}
	if patch.ClearSustain != nil {
		r.ClearSustain = *patch.ClearSustain
	}
	if patch.SampleWindow != nil {
		r.SampleWindow = *patch.SampleWindow
	}
	if patch.Severity != nil {
		r.Severity = *patch.Severity
	}
	if patch.FireEventType != nil {
		r.FireEventType = *patch.FireEventType
	}
	if patch.ClearEventType != nil {
		r.ClearEventType = *patch.ClearEventType
	}
	if patch.Message != nil {
		r.Message = *patch.Message
	}
	if patch.Enabled != nil {
		r.Enabled = *patch.Enabled
	}
	// Judged on what changed from the stored rule, not on what the patch
	// restates: an unchanged key keeps its lane, and unchanged criteria were
	// valid on it.
	keyChanged := r.SampleKey != old.SampleKey
	check := ruleChecks{
		key: keyChanged,
		criteria: keyChanged || r.SampleWindow != old.SampleWindow ||
			!sameRuleJSON(r.FireCriteria, old.FireCriteria) || !sameRuleJSON(r.ClearCriteria, old.ClearCriteria),
	}
	if err := prepareEventRule(ctx, tx, &r, check); err != nil {
		return nil, err
	}
	// What the rule judges moved: its bindings are refit to it (#3252,
	// #3329: each point to a changed key, each override's criteria to the
	// criteria), and the variables it reads held to the catalog and the
	// caller's read of them (#3255) when the criteria changed.
	if err := refitEventRuleBindings(ctx, tx, r, check.key, check.criteria); err != nil {
		return nil, err
	}
	var vars []string
	if check.criteria {
		varRead := patch.VariableRead
		if sameRuleJSON(r.FireCriteria, old.FireCriteria) && sameRuleJSON(r.ClearCriteria, old.ClearCriteria) {
			varRead = scope.Set{All: true}
		}
		if vars, err = eventRuleVariables(ctx, tx, r, varRead); err != nil {
			return nil, err
		}
		if !sameRuleJSON(r.FireCriteria, old.FireCriteria) || !sameRuleJSON(r.ClearCriteria, old.ClearCriteria) {
			if err := requireUpstreamRead(r.FireCriteria, r.ClearCriteria, patch.ComponentRead); err != nil {
				return nil, err
			}
		}
	}
	// A patch that changes nothing writes nothing: no version bump, no audit.
	if sameAuthoredRule(old, r) {
		if err := countRuleState(ctx, tx, &old, scope.Set{All: true}); err != nil {
			return nil, err
		}
		return &old, nil
	}
	fire, clear, err := ruleArgs(r)
	if err != nil {
		return nil, err
	}
	updated, err := scanEventRule(tx.QueryRow(ctx, `update component_event_rule set label = $2, description = $3,
		sample_key = $4, sample_lane = $5, fire_criteria = $6, clear_criteria = $7,
		fire_sustain = make_interval(secs => $8::float8 / 1000000), clear_sustain = make_interval(secs => $9::float8 / 1000000),
		severity = $10, message = $11, enabled = $12, fire_event_type_id = $13::uuid, clear_event_type_id = $14::uuid,
		sample_window = make_interval(secs => $15::float8 / 1000000), version = version + 1, updated_at = now()
		where id = $1 returning `+eventRuleCols,
		old.ID, labelOrNull(r.Label), r.Description, r.SampleKey, string(r.SampleLane), fire, clear,
		r.FireSustain.Microseconds(), r.ClearSustain.Microseconds(), nullIfEmpty(r.Severity), r.Message, r.Enabled,
		r.fireTypeID, nullIfEmpty(r.clearTypeID), r.SampleWindow.Microseconds()))
	if err != nil {
		return nil, mapRuleWriteErr(err, name)
	}
	if check.criteria {
		if err := writeVariableReads(ctx, tx, componentVariableReads, old.ID, "", vars); err != nil {
			return nil, err
		}
		if err := writeUpstreamReads(ctx, tx, old.ID, "", r.FireCriteria, r.ClearCriteria, r.upstream); err != nil {
			return nil, err
		}
		updated.upstream = r.upstream
	}
	if err := p.settleRuleWrite(ctx, tx, actorID, &old, updated); err != nil {
		return nil, err
	}
	if err := writeAuditRes(ctx, tx, actorID, "update", "component_event_rule", old.ID, old, updated); err != nil {
		return nil, err
	}
	if err := countRuleState(ctx, tx, &updated, scope.Set{All: true}); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit update event rule: %w", err)
	}
	p.withCriteriaNotes(&updated)
	return &updated, nil
}

// RenameEventRule moves an operator rule's name (#977), audited; it needs
// an all-scope update grant, as every rule write does. An official rule keeps
// its name, since the boot seed matches it by name (ErrEventRuleOfficial).
//
// Separate from the patch because a rename is a separate act (ADR-0076): it
// breaks only the references held outside the platform. Inside, nothing
// moves: an alarm's raised_by_rule_id and dedup key, a firing, a streak,
// an event's derived_by_rule_id and the audit rows all hold the uuid. So a
// rename is not a material change and bumps no version: streaks keep running
// and firings stay. An event keeps the name it was written under
// in source_rule; the rule's next events carry the new one.
func (p *PG) RenameEventRule(ctx context.Context, actorID, name, newName string, action scope.Set) (*EventRule, error) {
	if !action.All {
		return nil, ErrEventRuleForbidden
	}
	if err := ValidateName("component_event_rule", newName); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrEventRuleInvalid, err)
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin rename event rule: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	old, err := lockMutableEventRule(ctx, tx, name)
	if err != nil {
		return nil, err
	}
	renamed, err := scanEventRule(tx.QueryRow(ctx, `update component_event_rule set name = $2, updated_at = now()
		where id = $1 returning `+eventRuleCols, old.ID, newName))
	if err != nil {
		return nil, mapRuleWriteErr(err, name)
	}
	if err := writeAuditRes(ctx, tx, actorID, "rename", "component_event_rule", old.ID, old, renamed); err != nil {
		return nil, err
	}
	if err := countRuleState(ctx, tx, &renamed, scope.Set{All: true}); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit rename event rule: %w", err)
	}
	return &renamed, nil
}

// DeleteEventRule removes an operator rule, audited; it needs an all-scope
// delete grant.
func (p *PG) DeleteEventRule(ctx context.Context, actorID, name string, action scope.Set) error {
	if !action.All {
		return ErrEventRuleForbidden
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin delete event rule: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	old, err := lockMutableEventRule(ctx, tx, name)
	if err != nil {
		return err
	}
	// A rule deleted ends every firing it holds first, each with
	// its clear event and the alarm it resolves: once it is gone nothing
	// would ever end them. The events keep the rule's name once its id is set
	// null by the delete, and the notifications its alarms queue read it too.
	if err := p.settlingRules(ctx, tx, []string{old.ID}, func(ctx context.Context) error {
		return p.endRuleFirings(ctx, tx, actorID, old, nil)
	}); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `delete from component_event_rule where id = $1`, old.ID); err != nil {
		return fmt.Errorf("storage: delete event rule %q: %w", name, err)
	}
	if err := writeAuditRes(ctx, tx, actorID, "delete", "component_event_rule", old.ID, old, nil); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// settleRuleWrite brings a rule's live state in line with a write, in the
// write's transaction; old is nil for a rule just inserted. A rule disabled
// ends every firing it holds (each with its clear event and the
// alarm it resolves) and drops every streak. A rule created, enabled, or
// materially changed (what it reads, how it judges, how long) starts its
// streaks over and primes, on every component it is bound to, from each
// series' newest sample, so a
// firing that already holds is not lost on an input that sends nothing
// further. A cosmetic edit (label, description, message, severity, event
// types) leaves streaks and firings alone: a sustain measured against the
// same judgment is still one. A severity turned on or off carries to the
// firings (settleSeverity), on a cosmetic or a material edit.
//
// The caller holds the rule's row (FOR UPDATE, or the insert's own lock)
// before settle takes any series or health lock, the lock order
// newRuleEvaluator documents; an ingest judging by the rule holds the row
// FOR SHARE, so the write waits for it and then sees what it raised.
func (p *PG) settleRuleWrite(ctx context.Context, tx pgx.Tx, actorID string, old *EventRule, updated EventRule) error {
	return p.settlingRules(ctx, tx, []string{updated.ID}, func(ctx context.Context) error {
		return p.settleRule(ctx, tx, actorID, old, updated)
	})
}

// settleRule is settleRuleWrite's work.
func (p *PG) settleRule(ctx context.Context, tx pgx.Tx, actorID string, old *EventRule, updated EventRule) error {
	wasOn := old != nil && old.Enabled
	if !updated.Enabled {
		if !wasOn {
			return nil
		}
		if err := p.endRuleFirings(ctx, tx, actorID, updated, nil); err != nil {
			return err
		}
		return resetRuleStreaks(ctx, tx, updated.ID)
	}
	if wasOn && !materialRuleChange(*old, updated) {
		return p.settleSeverity(ctx, tx, actorID, *old, updated)
	}
	if old != nil {
		if err := resetRuleStreaks(ctx, tx, updated.ID); err != nil {
			return err
		}
	}
	// Prime before a severity turned on reaches the firings: a
	// firing the edited rule no longer holds ends first, so the edit never
	// raises and resolves the same alarm in one transaction.
	if err := p.primeRule(ctx, tx, updated); err != nil {
		return err
	}
	if wasOn {
		return p.settleSeverity(ctx, tx, actorID, *old, updated)
	}
	return nil
}

func resetRuleStreaks(ctx context.Context, tx pgx.Tx, ruleID string) error {
	if _, err := tx.Exec(ctx, `delete from component_event_rule_state where rule_id = $1`, ruleID); err != nil {
		return fmt.Errorf("storage: reset rule streaks: %w", err)
	}
	return nil
}

// materialRuleChange reports whether a write changed how a rule judges:
// its key or lane, its criteria, or its sustains. Its event
// types are not material (#948): they change what the rule writes at an
// transition, not when the transition falls, so a streak measured against the same
// judgment keeps running.
func materialRuleChange(a, b EventRule) bool {
	type judgment struct {
		SampleKey                 string
		SampleLane                rules.Lane
		Fire                      rules.Criteria
		Clear                     *rules.Criteria
		FireSustain, ClearSustain time.Duration
		SampleWindow              time.Duration
	}
	pick := func(r EventRule) judgment {
		return judgment{r.SampleKey, r.SampleLane, r.FireCriteria, r.ClearCriteria, r.FireSustain, r.ClearSustain, r.SampleWindow}
	}
	return !sameRuleJSON(pick(a), pick(b))
}

func sameRuleJSON(a, b any) bool {
	ja, _ := json.Marshal(a)
	jb, _ := json.Marshal(b)
	return string(ja) == string(jb)
}

// sameAuthoredRule reports whether two versions of a rule say the same thing.
func sameAuthoredRule(a, b EventRule) bool {
	type authored struct {
		Label, Description, SampleKey, Severity, Message string
		FireEventType, ClearEventType                    string
		Fire                                             rules.Criteria
		Clear                                            *rules.Criteria
		FireSustain, ClearSustain, SampleWindow          time.Duration
		Enabled                                          bool
	}
	pick := func(r EventRule) string {
		j, _ := json.Marshal(authored{r.Label, r.Description, r.SampleKey, r.Severity, r.Message, r.FireEventType, r.ClearEventType,
			r.FireCriteria, r.ClearCriteria, r.FireSustain, r.ClearSustain, r.SampleWindow, r.Enabled})
		return string(j)
	}
	return pick(a) == pick(b)
}

// UpsertEventRule installs an official rule from the boot seed, in the builtin
// namespace and authoritative over its own row only (#1431): an operator's
// rule of the same name is left exactly as it is, and the shipped rule is
// neither compiled nor written. A re-seed that changes
// nothing writes nothing (no version bump); one that inserts or changes the
// rule settles its live state as an operator's create or edit does. The
// spec's Enabled (nil is on) is the shipped state, authoritative like the
// rest: an operator runs a rule that ships off by authoring their own (#1985).
func (p *PG) UpsertEventRule(ctx context.Context, spec EventRuleSpec) error {
	r := EventRule{Name: spec.Name, Label: spec.Label, Description: spec.Description,
		SampleKey: spec.SampleKey, FireCriteria: spec.Fire, ClearCriteria: spec.Clear, FireSustain: spec.FireSustain,
		ClearSustain: spec.ClearSustain, SampleWindow: spec.SampleWindow, Severity: spec.Severity, FireEventType: spec.FireEventType,
		ClearEventType: spec.ClearEventType, Message: spec.Message, Enabled: true, resolveIn: NamespaceBuiltin}
	if spec.Enabled != nil {
		r.Enabled = *spec.Enabled
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin upsert event rule: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := lockVariableNames(ctx, tx, criteriaSources(&r.FireCriteria, r.ClearCriteria)...); err != nil {
		return err
	}
	if err := prepareEventRule(ctx, tx, &r, checkAll); err != nil {
		return fmt.Errorf("storage: official event rule %q: %w", r.Name, err)
	}
	vars, err := eventRuleVariables(ctx, tx, r, scope.Set{All: true})
	if err != nil {
		return fmt.Errorf("storage: official event rule %q: %w", r.Name, err)
	}
	// The shipped rule's own builtin row; an operator's rule of the same name is a
	// different row and is never read or written here (#1432).
	existing, err := scanEventRule(tx.QueryRow(ctx, `select `+eventRuleCols+` from component_event_rule where namespace = 'builtin' and name = $1 for update`, r.Name))
	var old *EventRule
	switch {
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		return fmt.Errorf("storage: read event rule %q: %w", r.Name, err)
	default:
		if sameAuthoredRule(existing, r) {
			return nil
		}
		old = &existing
	}
	fire, clear, err := ruleArgs(r)
	if err != nil {
		return err
	}
	upserted, err := scanEventRule(tx.QueryRow(ctx, `insert into component_event_rule (namespace, name, label, description, sample_key, sample_lane,
		fire_criteria, clear_criteria, fire_sustain, clear_sustain, severity, message, enabled, official,
		fire_event_type_id, clear_event_type_id, sample_window)
		values ('builtin', $1, $2, $3, $4, $5, $6, $7, make_interval(secs => $8::float8 / 1000000), make_interval(secs => $9::float8 / 1000000), $10, $11, $15, true,
		$12::uuid, $13::uuid, make_interval(secs => $14::float8 / 1000000))
		on conflict (namespace, name) do update set label = excluded.label, description = excluded.description,
			sample_key = excluded.sample_key, sample_lane = excluded.sample_lane, fire_criteria = excluded.fire_criteria,
			clear_criteria = excluded.clear_criteria, fire_sustain = excluded.fire_sustain, clear_sustain = excluded.clear_sustain,
			severity = excluded.severity, message = excluded.message, fire_event_type_id = excluded.fire_event_type_id,
			clear_event_type_id = excluded.clear_event_type_id, sample_window = excluded.sample_window, enabled = excluded.enabled,
			version = component_event_rule.version + 1, updated_at = now()
		returning `+eventRuleCols,
		r.Name, labelOrNull(r.Label), r.Description, r.SampleKey, string(r.SampleLane), fire, clear,
		r.FireSustain.Microseconds(), r.ClearSustain.Microseconds(), nullIfEmpty(r.Severity), r.Message,
		r.fireTypeID, nullIfEmpty(r.clearTypeID), r.SampleWindow.Microseconds(), r.Enabled))
	if err != nil {
		return mapRuleWriteErr(err, r.Name)
	}
	if err := writeVariableReads(ctx, tx, componentVariableReads, upserted.ID, "", vars); err != nil {
		return err
	}
	if err := writeUpstreamReads(ctx, tx, upserted.ID, "", r.FireCriteria, r.ClearCriteria, r.upstream); err != nil {
		return err
	}
	upserted.upstream = upserted.upstream.with(r.upstream)
	if err := p.settleRuleWrite(ctx, tx, "", old, upserted); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
