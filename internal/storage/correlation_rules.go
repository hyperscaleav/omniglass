package storage

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/correlate"
	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
)

// The correlation rule (#4174, ADR-4174): a related event, on a component the
// event's component is connected to, caused the event. One small list for the
// whole platform, never bound to a product, a component or a system. The boot
// seed writes the shipped ones, which an operator can switch off and no more,
// as a shipped action rule. Authorized as a rule (rule:*), and a write takes an
// all-scope grant: a rule watches the whole fleet.
//
// A field that nothing reads yet is refused, never kept and ignored
// (checkCorrelationRule). What the evaluator does with a rule is in
// alarm_correlation.go.

// CorrelationEvent is the event a rule is about: the value a rule fired on, or,
// where no value stands behind it, the kind of event.
type CorrelationEvent struct {
	SampleKey string `json:"sample_key,omitempty"`
	EventType string `json:"event_type,omitempty"`
}

// CorrelationRelated is the related event: AlarmEffect is what its alarm does
// to its component (outage or degraded, "" for anything), and Caused whether its
// alarm is itself caused by another.
type CorrelationRelated struct {
	CorrelationEvent
	AlarmEffect string `json:"alarm_effect,omitempty"`
	Caused      *bool  `json:"caused,omitempty"`
}

// CorrelationRelationship is what joins the two components: Side is where the
// related one is from the event's (upstream or downstream, or same_system for a
// related_to rule), Protocols what the connection between them carries, and
// SamePort whether the related event is about the very port the connection comes
// from.
type CorrelationRelationship struct {
	Side      string   `json:"side"`
	Protocols []string `json:"protocols,omitempty"`
	SamePort  bool     `json:"same_port,omitempty"`
}

// CorrelationRule is one rule.
type CorrelationRule struct {
	ID           string                  `json:"id"`
	Name         string                  `json:"name"`
	Label        string                  `json:"label"`
	Description  string                  `json:"description"`
	Event        CorrelationEvent        `json:"event"`
	Related      CorrelationRelated      `json:"related_event"`
	Relationship CorrelationRelationship `json:"relationship"`
	TimeLimit    time.Duration           `json:"time_limit"`
	// When narrows what the fields picked, "" for nothing more to ask (#4197).
	When string `json:"when,omitempty"`
	Type string `json:"type"`
	// CopyOf is the shipped rule this one was copied from, by name, "" for a rule
	// written from nothing and for one whose original is gone (#3759).
	CopyOf    string    `json:"copy_of,omitempty"`
	Enabled   bool      `json:"enabled"`
	Official  bool      `json:"official"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	// since is the version of the rules from which this form of the rule applies.
	since int64
}

// CorrelationRuleSpec is the create input. Enabled is the boot seed's: a rule
// somebody writes starts off.
type CorrelationRuleSpec struct {
	Name         string
	Label        string
	Description  string
	Event        CorrelationEvent
	Related      CorrelationRelated
	Relationship CorrelationRelationship
	TimeLimit    time.Duration
	When         string
	Type         string
	Enabled      bool
	// CopyOf names the shipped rule this one is copied from, "" for none.
	CopyOf string
}

// CorrelationRulePatch carries the mutable fields; nil is unchanged.
type CorrelationRulePatch struct {
	Label        *string
	Description  *string
	Event        *CorrelationEvent
	Related      *CorrelationRelated
	Relationship *CorrelationRelationship
	TimeLimit    *time.Duration
	When         *string
	Type         *string
	Enabled      *bool
	// TurnOffOriginal switches off the shipped rule this one was copied from, in
	// the same write. It is read with a change that leaves this one on.
	TurnOffOriginal bool
}

// Correlation rule sentinels.
var (
	ErrCorrelationRuleNotFound  = errors.New("storage: correlation rule not found")
	ErrCorrelationRuleExists    = errors.New("storage: a correlation rule with this name already exists")
	ErrCorrelationRuleInvalid   = errors.New("storage: correlation rule is invalid")
	ErrCorrelationRuleForbidden = errors.New("storage: writing a correlation rule needs an all-scope grant")
	// ErrCorrelationRuleOfficial is changing or deleting a shipped rule: only
	// its enabled switch is the operator's.
	ErrCorrelationRuleOfficial = errors.New("storage: a shipped correlation rule is read-only but for its enabled switch")
	// ErrCorrelationRuleWholeFleet is a change that takes in the open alarms asked
	// for by someone who may not read every component.
	ErrCorrelationRuleWholeFleet = errors.New("storage: a change to open alarms needs the right to read every component")
	// ErrCorrelationRulePreview is such a change with no preview, or with one that
	// no longer says what would happen.
	ErrCorrelationRulePreview = errors.New("storage: the change to open alarms is not the one previewed")
)

// The types of rule: what a fit says of the two events. caused_by says the
// related event caused the event, so the alarm is grouped under its cause.
// related_to only links the two and shows each on the other (#4198,
// related.go): it never groups, never holds back or adds a notification, and
// never touches a root or health.
const (
	CorrelationCausedBy  = "caused_by"
	CorrelationRelatedTo = "related_to"
)

// CorrelationSameSystem is the side of a related_to rule that joins two events
// of one component, or of two components (or a component and a system) in one
// system.
const CorrelationSameSystem = "same_system"

// The time limits a rule may set. Below a minute two alarms of one outage are
// not noticed together; past a week the limit limits nothing.
const (
	MinCorrelationTimeLimit = time.Minute
	MaxCorrelationTimeLimit = 7 * 24 * time.Hour
)

const correlationRuleCols = `r.id::text, r.name, coalesce(r.label, ''), r.description, r.event_sample_key, r.event_event_type,
	r.related_sample_key, r.related_event_type, r.related_alarm_effect, r.related_caused, r.side, r.protocols, r.same_port,
	r.time_limit, r."when", r.type, r.enabled, r.official, r.created_at, r.updated_at, r.since,
	coalesce((select o.name from correlation_rule o where o.id = r.copied_from), '')`

func scanCorrelationRule(row pgx.Row) (*CorrelationRule, error) {
	var r CorrelationRule
	if err := row.Scan(&r.ID, &r.Name, &r.Label, &r.Description, &r.Event.SampleKey, &r.Event.EventType,
		&r.Related.SampleKey, &r.Related.EventType, &r.Related.AlarmEffect, &r.Related.Caused, &r.Relationship.Side, &r.Relationship.Protocols, &r.Relationship.SamePort,
		&r.TimeLimit, &r.When, &r.Type, &r.Enabled, &r.Official, &r.CreatedAt, &r.UpdatedAt, &r.since, &r.CopyOf); err != nil {
		return nil, err
	}
	return &r, nil
}

// ListCorrelationRules lists every rule, by name.
func (p *PG) ListCorrelationRules(ctx context.Context) ([]CorrelationRule, error) {
	return listCorrelationRules(ctx, p.pool)
}

func listCorrelationRules(ctx context.Context, q querier) ([]CorrelationRule, error) {
	rows, err := q.Query(ctx, `select `+correlationRuleCols+` from correlation_rule r order by r.name, r.namespace`)
	if err != nil {
		return nil, fmt.Errorf("storage: list correlation rules: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (CorrelationRule, error) {
		r, err := scanCorrelationRule(row)
		if err != nil {
			return CorrelationRule{}, err
		}
		return *r, nil
	})
	if err != nil {
		return nil, fmt.Errorf("storage: list correlation rules: %w", err)
	}
	return out, nil
}

// GetCorrelationRule reads one rule by name or uuid.
func (p *PG) GetCorrelationRule(ctx context.Context, ref string) (*CorrelationRule, error) {
	return getCorrelationRule(ctx, p.pool, ref, false)
}

func getCorrelationRule(ctx context.Context, q querier, ref string, forUpdate bool) (*CorrelationRule, error) {
	if err := RejectAddressForm("correlation_rule", ref); err != nil {
		return nil, err
	}
	lock := ""
	if forUpdate {
		lock = " for update of r"
	}
	r, err := scanCorrelationRule(q.QueryRow(ctx, `select `+correlationRuleCols+` from correlation_rule r
		where r.id = (select x.id from `+refRows("correlation_rule", ref)+` x where x.`+catalogRefCol(ref)+` = $1)`+lock, ref))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrCorrelationRuleNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("storage: get correlation rule %q: %w", ref, err)
	}
	return r, nil
}

func invalidCorrelation(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrCorrelationRuleInvalid, fmt.Sprintf(format, args...))
}

// portFactKeys are the values a port reports about itself, each with the port
// as its instance: the only ones an alarm on names a port.
func portFactKeys() []string {
	var out []string
	for _, p := range connection.Protocols() {
		if p.FactKey != "" && !slices.Contains(out, p.FactKey) {
			out = append(out, p.FactKey)
		}
	}
	return out
}

// protocolNames is every protocol a connection can carry.
func protocolNames() []string {
	var out []string
	for _, p := range connection.Protocols() {
		out = append(out, p.Name)
	}
	return out
}

// checkCorrelationRule refuses a rule the evaluator would not go by whole: a
// field nothing reads yet, a value that is no registered property or metric, a
// protocol the connection catalog does not hold. It drops a protocol named
// twice. in is the namespace the values resolve in: builtin for a shipped rule,
// "" for the search path. fleet is whether it may look at what every component
// reports (severalValues).
func checkCorrelationRule(ctx context.Context, q querier, r *CorrelationRule, in string, fleet bool) error {
	switch {
	case r.Type == "":
		return invalidCorrelation("type: name one: %s or %s", CorrelationCausedBy, CorrelationRelatedTo)
	case r.Type != CorrelationCausedBy && r.Type != CorrelationRelatedTo:
		return invalidCorrelation("type: %q is not a type of rule: name %s or %s", r.Type, CorrelationCausedBy, CorrelationRelatedTo)
	}
	related := r.Type == CorrelationRelatedTo
	if related && r.Relationship.Side == "" && len(r.Relationship.Protocols) == 0 && !r.Relationship.SamePort {
		r.Relationship.Side = CorrelationSameSystem
	}
	switch {
	case !related && (r.Event.EventType != "" || r.Related.EventType != ""):
		return invalidCorrelation("event_type: a %s rule groups one alarm under another, so both events name the sample_key their rule reads. Use type %s to link events that opened no alarm", CorrelationCausedBy, CorrelationRelatedTo)
	case !related && r.Relationship.Side == CorrelationSameSystem:
		return invalidCorrelation("relationship: side %s is for %s alone: %s says one component brought the other down, which takes a connection between them", CorrelationSameSystem, CorrelationRelatedTo, CorrelationCausedBy)
	case (r.Event.SampleKey == "") == (r.Event.EventType == ""):
		return invalidCorrelation("event: name %s", eventNamed(related))
	case (r.Related.SampleKey == "") == (r.Related.EventType == ""):
		return invalidCorrelation("related_event: name %s", eventNamed(related))
	case r.Related.AlarmEffect != "" && r.Related.AlarmEffect != correlate.EffectOutage && r.Related.AlarmEffect != correlate.EffectDegraded:
		return invalidCorrelation("related_event: alarm_effect %q is not outage or degraded", r.Related.AlarmEffect)
	case r.Related.AlarmEffect != "" && r.Related.SampleKey == "":
		return invalidCorrelation("related_event: alarm_effect is about an alarm, so name a sample_key with it")
	case r.Relationship.Side != "upstream" && r.Relationship.Side != "downstream" && r.Relationship.Side != CorrelationSameSystem:
		return invalidCorrelation("relationship: side %q is not upstream, downstream or %s", r.Relationship.Side, CorrelationSameSystem)
	case related && r.Related.Caused != nil:
		return invalidCorrelation("related_event: caused is read by a %s rule alone: leave it out", CorrelationCausedBy)
	case !related && r.Related.Caused != nil && !*r.Related.Caused:
		return invalidCorrelation("related_event: caused false is not read: leave caused out")
	case !related && r.Relationship.Side == "upstream" && r.Related.Caused != nil:
		return invalidCorrelation("related_event: caused is read with side downstream alone: leave it out")
	case !related && r.Relationship.Side == "downstream" && r.Related.Caused == nil:
		return invalidCorrelation("related_event: side downstream needs caused true: a component explains what it depends on only when something else caused its own alarm")
	case !related && r.Relationship.Side == "downstream" && !r.Relationship.SamePort:
		return invalidCorrelation("relationship: side downstream needs same_port true")
	case r.Relationship.Side == CorrelationSameSystem && (len(r.Relationship.Protocols) > 0 || r.Relationship.SamePort):
		return invalidCorrelation("relationship: side %s takes no protocols and no same_port", CorrelationSameSystem)
	case r.Relationship.Side != CorrelationSameSystem && len(r.Relationship.Protocols) == 0:
		return invalidCorrelation("relationship: name at least one protocol")
	case r.TimeLimit < MinCorrelationTimeLimit || r.TimeLimit > MaxCorrelationTimeLimit:
		return invalidCorrelation("time_limit: name one from %s to %s", MinCorrelationTimeLimit, MaxCorrelationTimeLimit)
	}
	protocols := []string{}
	for _, p := range r.Relationship.Protocols {
		if _, ok := connection.ProtocolByName(p); !ok {
			return invalidCorrelation("relationship: protocol %q is not one a connection carries (%s)", p, strings.Join(protocolNames(), ", "))
		}
		if !slices.Contains(protocols, p) {
			protocols = append(protocols, p)
		}
	}
	r.Relationship.Protocols = protocols
	for _, key := range []string{r.Event.SampleKey, r.Related.SampleKey} {
		if key == "" {
			continue
		}
		if err := resolveRuleLane(ctx, q, &EventRule{SampleKey: key, resolveIn: in}); errors.Is(err, ErrEventRuleInvalid) {
			return invalidCorrelation("sample_key %q is not a registered property or metric", key)
		} else if err != nil {
			return err
		}
	}
	for _, typ := range []string{r.Event.EventType, r.Related.EventType} {
		if typ == "" {
			continue
		}
		var found bool
		if err := q.QueryRow(ctx, `select exists (select 1 from event_type_in_effect() t where t.name = $1)`, typ).Scan(&found); err != nil {
			return fmt.Errorf("storage: read event type %q: %w", typ, err)
		}
		if !found {
			return invalidCorrelation("event_type %q is not a registered event type", typ)
		}
	}
	// The port is always one of the component depended on.
	about, key := "a related_event", r.Related.SampleKey
	if r.Relationship.Side == "downstream" {
		about, key = "an event", r.Event.SampleKey
	}
	if keys := portFactKeys(); r.Relationship.SamePort && !slices.Contains(keys, key) {
		return invalidCorrelation("relationship: same_port needs %s about a port (%s)", about, strings.Join(keys, ", "))
	}
	r.When = strings.TrimSpace(r.When)
	if err := checkCorrelationWhen(ctx, q, r.When, fleet); err != nil {
		return err
	}
	return checkRelatedWhen(ctx, q, r)
}

func eventNamed(related bool) string {
	if related {
		return "a sample_key or an event_type, one of the two"
	}
	return "the sample_key its rule reads"
}

// checkRelatedWhen refuses a when that reads a value of an event named by its
// type: values are saved as an alarm opens, so no such value could ever be read.
func checkRelatedWhen(ctx context.Context, q querier, r *CorrelationRule) error {
	if r.Type != CorrelationRelatedTo || r.When == "" {
		return nil
	}
	w, err := compiledWhen(ctx, q, r.When)
	if err != nil {
		return err
	}
	for _, read := range w.Reads() {
		if read.Side == rules.SideEvent && r.Event.EventType != "" || read.Side == rules.SideRelatedEvent && r.Related.EventType != "" {
			return invalidCorrelation("when: %s.value is saved as an alarm opens, and %s names an event_type: read its type or product, or name a sample_key", read.Side, read.Side)
		}
	}
	return nil
}

func compiledWhen(ctx context.Context, q querier, when string) (*rules.CorrelationWhen, error) {
	catalog, err := catalogEnvSpec(ctx, q, nil)
	if err != nil {
		return nil, err
	}
	return rules.CompileCorrelation(rules.CorrelationEnvSpec{Property: catalog.Property, Metric: catalog.Metric}, when)
}

func correlationRuleArgs(r *CorrelationRule) []any {
	protocols := r.Relationship.Protocols
	if protocols == nil {
		protocols = []string{}
	}
	return []any{r.Name, labelOrNull(r.Label), r.Description, r.Event.SampleKey, r.Related.SampleKey, r.Related.AlarmEffect,
		r.Related.Caused, r.Relationship.Side, protocols, r.Relationship.SamePort, r.TimeLimit, r.Type, r.When,
		r.Event.EventType, r.Related.EventType}
}

// CreateCorrelationRule adds a rule, audited; an all-scope write. It starts off,
// so it changes nothing until it is switched on. read is the components the writer
// may open: what the others report is no reason to refuse it, since a refusal would
// tell of them.
func (p *PG) CreateCorrelationRule(ctx context.Context, actorID string, spec CorrelationRuleSpec, create, read scope.Set) (*CorrelationRule, error) {
	if !create.All {
		return nil, ErrCorrelationRuleForbidden
	}
	if err := ValidateName("correlation_rule", spec.Name); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCorrelationRuleInvalid, err)
	}
	if spec.Enabled {
		return nil, invalidCorrelation("enabled: a new rule starts off: preview it, then switch it on")
	}
	r := ruleOfSpec(spec)
	return inRuleTx(ctx, p, "create", func(tx pgx.Tx) (*CorrelationRule, error) {
		if err := checkCorrelationRule(ctx, tx, r, "", read.All); err != nil {
			return nil, err
		}
		var from *string
		if spec.CopyOf != "" {
			original, err := copyOriginal(ctx, tx, spec.CopyOf, false)
			if err != nil {
				return nil, err
			}
			from = &original.ID
		}
		var id string
		err := tx.QueryRow(ctx, `insert into correlation_rule (name, label, description, event_sample_key, related_sample_key, related_alarm_effect,
				related_caused, side, protocols, same_port, time_limit, type, "when", event_event_type, related_event_type, copied_from)
			values ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16) returning id::text`, append(correlationRuleArgs(r), from)...).Scan(&id)
		if isUniqueViolation(err) {
			return nil, ErrCorrelationRuleExists
		}
		if err != nil {
			return nil, fmt.Errorf("storage: insert correlation rule %q: %w", spec.Name, err)
		}
		made, err := getCorrelationRule(ctx, tx, id, false)
		if err != nil {
			return nil, err
		}
		return made, writeAuditRes(ctx, tx, actorID, "create", "correlation_rule", made.ID, nil, made)
	})
}

func ruleOfSpec(s CorrelationRuleSpec) *CorrelationRule {
	return &CorrelationRule{Name: s.Name, Label: s.Label, Description: s.Description, Event: s.Event, Related: s.Related,
		Relationship: s.Relationship, TimeLimit: s.TimeLimit, When: s.When, Type: s.Type, Enabled: s.Enabled, CopyOf: s.CopyOf}
}

// copyOriginal reads the shipped rule named as the one a rule is copied from.
func copyOriginal(ctx context.Context, q querier, name string, forUpdate bool) (*CorrelationRule, error) {
	var id string
	err := q.QueryRow(ctx, `select id::text from correlation_rule where namespace = $1 and name = $2 and official`, NamespaceBuiltin, name).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, invalidCorrelation("copy_of: %q is not a rule that ships with Omniglass", name)
	}
	if err != nil {
		return nil, fmt.Errorf("storage: read the rule %q is a copy of: %w", name, err)
	}
	return getCorrelationRule(ctx, q, id, forUpdate)
}

// originalTurnedOff is the two forms of the original as a change that turns it off
// leaves it, nil for one that is off already. now is the copy as the change leaves
// it, nil for deleted.
func originalTurnedOff(ctx context.Context, q querier, now *CorrelationRule, forUpdate bool) (*ruleChange, error) {
	switch {
	case now == nil || !now.Enabled:
		return nil, invalidCorrelation("turn_off_original: it goes with a change that leaves this rule on")
	case now.CopyOf == "":
		return nil, invalidCorrelation("turn_off_original: this rule is not a copy of a rule that ships with Omniglass")
	}
	original, err := copyOriginal(ctx, q, now.CopyOf, forUpdate)
	if err != nil || !original.Enabled {
		return nil, err
	}
	off := *original
	off.Enabled = false
	return &ruleChange{original, &off}, nil
}

// inRuleTx runs one rule write in a transaction of its own.
func inRuleTx(ctx context.Context, p *PG, verb string, write func(pgx.Tx) (*CorrelationRule, error)) (*CorrelationRule, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin %s correlation rule: %w", verb, err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	r, err := write(tx)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit %s correlation rule: %w", verb, err)
	}
	return r, nil
}

// UpsertCorrelationRules installs the shipped rules from the boot seed, in the
// builtin namespace: authoritative on everything but enabled, which it sets once,
// on the first boot that brings the rule. A rule an operator switched off so stays
// off across restarts and upgrades. A release that brings a rule, or changes one,
// leaves the open alarms as they are, as any other change does; the very first
// ones apply to all of them. A boot that changes nothing writes nothing.
func (p *PG) UpsertCorrelationRules(ctx context.Context, specs []CorrelationRuleSpec) error {
	var rules []*CorrelationRule
	for _, spec := range specs {
		if err := ValidateName("correlation_rule", spec.Name); err != nil {
			return fmt.Errorf("%w: %w", ErrCorrelationRuleInvalid, err)
		}
		r := ruleOfSpec(spec)
		r.Official = true
		if err := checkCorrelationRule(ctx, p.pool, r, NamespaceBuiltin, true); err != nil {
			return fmt.Errorf("storage: correlation rule %q: %w", spec.Name, err)
		}
		rules = append(rules, r)
	}
	_, err := inRuleTx(ctx, p, "seed", func(tx pgx.Tx) (*CorrelationRule, error) {
		there, err := shippedCorrelationRules(ctx, tx)
		if err != nil {
			return nil, err
		}
		if !slices.ContainsFunc(rules, func(r *CorrelationRule) bool { return !r.sameShipped(there[r.Name]) }) {
			return nil, nil
		}
		version, err := nextCorrelationVersion(ctx, tx)
		if err != nil {
			return nil, err
		}
		// Read again under the lock: another server may have written them meanwhile.
		if there, err = shippedCorrelationRules(ctx, tx); err != nil {
			return nil, err
		}
		for _, r := range rules {
			was := there[r.Name]
			switch {
			case r.sameShipped(was):
				continue
			case was != nil:
				r.ID, r.Enabled = was.ID, was.Enabled
				if err := keepPastRule(ctx, tx, was, r, version, false); err != nil {
					return nil, err
				}
			case len(there) > 0:
				r.since = version
			}
			if _, err := tx.Exec(ctx, `insert into correlation_rule as r (namespace, name, label, description, event_sample_key, related_sample_key, related_alarm_effect,
					related_caused, side, protocols, same_port, time_limit, type, "when", event_event_type, related_event_type, enabled, official, since)
				values ('builtin', $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, true, $17)
				on conflict (namespace, name) do update set label = excluded.label, description = excluded.description,
					event_sample_key = excluded.event_sample_key, event_event_type = excluded.event_event_type, related_sample_key = excluded.related_sample_key, related_event_type = excluded.related_event_type,
					related_alarm_effect = excluded.related_alarm_effect, related_caused = excluded.related_caused, side = excluded.side, protocols = excluded.protocols,
					same_port = excluded.same_port, time_limit = excluded.time_limit, type = excluded.type, "when" = excluded."when", official = true,
					since = excluded.since, updated_at = now()`, append(correlationRuleArgs(r), r.Enabled, r.since)...); err != nil {
				return nil, fmt.Errorf("storage: upsert correlation rule %q: %w", r.Name, err)
			}
		}
		return nil, nil
	})
	return err
}

// shippedCorrelationRules is the shipped rules in the database, by name.
func shippedCorrelationRules(ctx context.Context, q querier) (map[string]*CorrelationRule, error) {
	all, err := listCorrelationRules(ctx, q)
	if err != nil {
		return nil, err
	}
	out := map[string]*CorrelationRule{}
	for i := range all {
		if all[i].Official {
			out[all[i].Name] = &all[i]
		}
	}
	return out, nil
}

// sameShipped reports whether the shipped rule r is in the database as was already.
func (r *CorrelationRule) sameShipped(was *CorrelationRule) bool {
	return was != nil && r.Label == was.Label && r.Description == was.Description && r.sameForm(was)
}

// sameForm reports whether two rules pick the same alarms. The name and the words
// about a rule are no part of it.
func (r *CorrelationRule) sameForm(o *CorrelationRule) bool {
	caused := func(b *bool) bool { return b != nil && *b }
	return r.Event == o.Event && r.Related.CorrelationEvent == o.Related.CorrelationEvent && r.Related.AlarmEffect == o.Related.AlarmEffect &&
		caused(r.Related.Caused) == caused(o.Related.Caused) && r.Relationship.Side == o.Relationship.Side && r.Relationship.SamePort == o.Relationship.SamePort &&
		slices.Equal(r.Relationship.Protocols, o.Relationship.Protocols) && r.TimeLimit == o.TimeLimit && r.When == o.When && r.Type == o.Type
}

// nextCorrelationVersion begins a write to the rules: it takes the next version,
// which every alarm opened before has less than, and holds off any other write
// until this one commits.
func nextCorrelationVersion(ctx context.Context, tx pgx.Tx) (int64, error) {
	var v int64
	if err := tx.QueryRow(ctx, `insert into correlation_rule_version as v (version) values (1)
		on conflict (only_row) do update set version = v.version + 1 returning version`).Scan(&v); err != nil {
		return 0, fmt.Errorf("storage: take the next version of the correlation rules: %w", err)
	}
	return v, nil
}

// keepPastRule settles which alarms each form of a rule is for as before becomes
// after, nil for deleted, at version. The open alarms go on under the form they
// opened under, which is kept for them, and after is for the alarms from version
// on. With everyOpen, after is for every open alarm and no earlier form is kept, but
// for a trace of what was on until now (askIncludedAgain).
func keepPastRule(ctx context.Context, tx pgx.Tx, before, after *CorrelationRule, version int64, everyOpen bool) error {
	// Only a caused_by rule that is on groups anything, so only such a form is
	// kept for the open alarms.
	on, was := after.groups(), before.groups()
	if everyOpen {
		if after != nil {
			after.since = 0
		}
		if _, err := tx.Exec(ctx, `delete from past_correlation_rule where rule_id = $1::uuid and not included`, before.ID); err != nil {
			return fmt.Errorf("storage: drop the earlier forms of correlation rule %q: %w", before.Name, err)
		}
		if !was {
			return nil
		}
		return insertPastRule(ctx, tx, before, version, true)
	}
	if after != nil {
		after.since = before.since
	}
	if was == on && (!on || before.sameForm(after)) {
		return nil
	}
	if on {
		after.since = version
	}
	if !was {
		return nil
	}
	return insertPastRule(ctx, tx, before, version, false)
}

// groups reports whether r, nil for gone, groups alarms as it stands.
func (r *CorrelationRule) groups() bool {
	return r != nil && r.Enabled && r.Type == CorrelationCausedBy
}

// insertPastRule keeps r, as the database has it, as the form in force until version.
func insertPastRule(ctx context.Context, tx pgx.Tx, r *CorrelationRule, version int64, included bool) error {
	if _, err := tx.Exec(ctx, `insert into past_correlation_rule (rule_id, rule_name, event_sample_key, related_sample_key, related_alarm_effect, related_caused, side,
			protocols, same_port, time_limit, "when", rule_official, since, until, included)
		select id, name, event_sample_key, related_sample_key, related_alarm_effect, related_caused, side, protocols, same_port, time_limit, "when", official, since, $2, $3
		from correlation_rule where id = $1::uuid`, r.ID, version, included); err != nil {
		return fmt.Errorf("storage: keep correlation rule %q for the open alarms: %w", r.Name, err)
	}
	return nil
}

// tendPastCorrelationRules asks again what a change that took in the open alarms may
// have missed, and removes the earlier forms of rules that no open alarm goes by.
// One replaced a moment ago stays, and so does one that a transaction still open may
// have read as a rule in force: an alarm may have opened under it and not have
// committed. So a form goes only when the look before this one saw it, and every
// transaction from before that look has ended (pastRulesSeen). It goes by the
// database: this server may not have read the rules since.
// The sweep calls it. It asks at every sweep, and looks for what may go only once in
// pastRulesEvery, since that reads every open alarm.
func (p *PG) tendPastCorrelationRules(ctx context.Context) error {
	// The versions open alarms opened at are read once, however many forms are kept. A form
	// is for the alarms about its own event alone.
	const (
		held = `with held as materialized (select distinct coalesce(a.correlation_version, 0) as version, r.sample_key as key from alarm a join component_event_rule r on r.id = a.raised_by_rule_id where a.cleared_at is null and a.component_id is not null) `
		done = `p.replaced_at < now() - interval '10 minutes' and p.id = any($1::uuid[]) and ` + oldestRunningSQL + ` >= $2 and (p.included or not exists (select 1 from held where held.key = p.event_sample_key and held.version >= p.since and held.version < p.until))`
	)
	now := time.Now()
	look := now.Sub(time.Unix(0, p.pastRulesLooked.Load())) >= pastRulesEvery
	due, seen := `select exists (select 1 from past_correlation_rule p where `+askIncludedDue+`)`, []any(nil)
	if look {
		last := p.pastRulesSeen.Load()
		if last == nil {
			last = &pastRulesSeen{}
		}
		seen = []any{last.ids, last.before}
		due = held + `select exists (select 1 from past_correlation_rule p where ` + askIncludedDue + ` or ` + done + `)`
	}
	var some bool
	if err := p.pool.QueryRow(ctx, due, seen...).Scan(&some); err != nil {
		return err
	}
	if !some {
		if look {
			return p.sawPastRules(ctx, now)
		}
		return nil
	}
	_, err := inRuleTx(ctx, p, "clean up after", func(tx pgx.Tx) (*CorrelationRule, error) {
		// The version first, as every write to the rules takes it.
		if _, err := nextCorrelationVersion(ctx, tx); err != nil {
			return nil, err
		}
		if err := askIncludedAgain(ctx, tx); err != nil {
			return nil, err
		}
		if !look {
			return nil, nil
		}
		// What committed since the last ask by the clock is asked as the trace goes.
		if _, err := tx.Exec(ctx, held+`, due as (delete from past_correlation_rule p where `+done+` returning p.included, p.until, p.replaced_at)
			`+markLateSQL+` and due.included`, seen...); err != nil {
			return nil, fmt.Errorf("storage: remove the earlier forms of correlation rules: %w", err)
		}
		return nil, nil
	})
	if err == nil && look {
		return p.sawPastRules(ctx, now)
	}
	return err
}

// pastRulesSeen is the earlier forms of rules a look saw, and a transaction id taken
// after it saw them. A transaction that read one of them as a rule in force had read
// the rules by then, and one that writes an alarm has its id at that write, so it is
// below before. Once the oldest transaction still running is at or past before, all of
// those have ended.
type pastRulesSeen struct {
	ids    []string
	before int64
}

// sawPastRules records a look at now, for the next one to go by. It takes no
// transaction id while no form is kept.
func (p *PG) sawPastRules(ctx context.Context, now time.Time) error {
	seen := &pastRulesSeen{}
	var err error
	if seen.ids, err = collectStrings(ctx, p.pool, `select id::text from past_correlation_rule`); err != nil {
		return fmt.Errorf("storage: read the earlier forms of the correlation rules: %w", err)
	}
	if len(seen.ids) > 0 {
		own, err := p.passTransaction(ctx)
		if err != nil {
			return err
		}
		seen.before = int64(own)
	}
	p.pastRulesSeen.Store(seen)
	p.pastRulesLooked.Store(now.UnixNano())
	return nil
}

// whenReader is a correlation rule with a when, or an earlier form of one that is kept
// for the alarms that opened under it: alarms says which, "" for a rule that is on.
type whenReader struct{ rule, alarms string }

// brokenWhens is the correlation rules whose when does not compile against the catalog
// of values as it is: of those that are on, and of the earlier forms open alarms are
// asked by.
func brokenWhens(ctx context.Context, q querier) (map[whenReader]bool, error) {
	rows, err := q.Query(ctx, `select name, '', "when" from correlation_rule where enabled and "when" <> ''
		union
		select rule_name, 'alarms about ' || event_sample_key || ' from before ' || to_char(max(replaced_at) over (partition by rule_name, event_sample_key) at time zone 'UTC', 'YYYY-MM-DD HH24:MI "UTC"'), "when" from past_correlation_rule where not included and "when" <> ''`)
	if err != nil {
		return nil, fmt.Errorf("storage: read the correlation rules with a when: %w", err)
	}
	whens := map[whenReader][]string{}
	var by whenReader
	var when string
	if _, err := pgx.ForEachRow(rows, []any{&by.rule, &by.alarms, &when}, func() error { whens[by] = append(whens[by], when); return nil }); err != nil {
		return nil, fmt.Errorf("storage: read the correlation rules with a when: %w", err)
	}
	broken := map[whenReader]bool{}
	if len(whens) == 0 {
		return broken, nil
	}
	catalog, err := catalogEnvSpec(ctx, q, nil)
	if err != nil {
		return nil, err
	}
	for by, texts := range whens {
		for _, text := range texts {
			if _, _, err := rules.CheckCorrelation(rules.CorrelationEnvSpec{Property: catalog.Property, Metric: catalog.Metric}, text); err != nil {
				broken[by] = true
			}
		}
	}
	return broken, nil
}

// keepsWhens runs remove, which takes key out of the catalog, and refuses it when a
// correlation rule reads key: the rule would go on showing as on and link nothing, and
// an open alarm would lose the rule it opened under. It holds the version of the rules,
// as every write to them does, so none is written beside it.
func keepsWhens(ctx context.Context, tx pgx.Tx, key string, remove func() error) error {
	// A statement of its own: what is read next must see the write it waited for.
	if _, err := tx.Exec(ctx, `select 1 from correlation_rule_version for update`); err != nil {
		return fmt.Errorf("storage: hold the correlation rules: %w", err)
	}
	before, err := brokenWhens(ctx, tx)
	if err != nil {
		return err
	}
	if err := remove(); err != nil {
		return err
	}
	after, err := brokenWhens(ctx, tx)
	if err != nil {
		return err
	}
	held := &KeyReadByWhenError{Key: key}
	for by := range after {
		switch {
		case before[by]:
		case by.alarms != "":
			held.Earlier = append(held.Earlier, by.rule+" ("+by.alarms+")")
		default:
			held.Rules = append(held.Rules, by.rule)
		}
	}
	if len(held.Rules)+len(held.Earlier) == 0 {
		return nil
	}
	slices.Sort(held.Rules)
	slices.Sort(held.Earlier)
	return held
}

// KeyReadByWhenError is a delete of a property or metric type that the when of a
// correlation rule reads: Rules are on, and Earlier are rules as they were before a
// change or a delete, each with the open alarms that still go by it.
type KeyReadByWhenError struct {
	Key            string
	Rules, Earlier []string
}

func (e *KeyReadByWhenError) Error() string {
	if len(e.Rules) == 0 {
		return fmt.Sprintf("%s can't be deleted yet: open alarms may still be checked by an older version of a correlation rule that reads it: %s. Try again about twenty minutes after the rule was changed, or after the last of those alarms cleared, whichever is later", e.Key, strings.Join(e.Earlier, ", "))
	}
	return fmt.Sprintf("%s is read by the when of a correlation rule that is on: %s. Switch the rule off or change it first. If that change includes the open alarms, the key can be deleted at once. If not, wait about twenty minutes after the change, or after the last alarm from before it has cleared, whichever is later", e.Key, strings.Join(e.Rules, ", "))
}

// pastRulesEvery is how often a server looks for earlier forms that may go. It is the
// age a form must have before it can.
const pastRulesEvery = 10 * time.Minute

// The alarms a change could not see are asked again four times: at the next sweep, then
// 15 seconds, a minute and ten minutes after the change. A round waits 5 seconds for
// what it reads (correlationWait), so the second finds all but the odd one.
// One that commits later still is asked as the trace of the change goes, once every
// transaction of its time has ended.
const (
	askIncludedTimes = `case when p.replaced_at > now() - interval '15 seconds' then 1 when p.replaced_at > now() - interval '1 minute' then 2
		when p.replaced_at >= now() - interval '10 minutes' then 3 else 4 end`
	askIncludedDue = `(p.included and p.asked < ` + askIncludedTimes + `)`
	// Of the changes in due, the alarms to ask again.
	markLateSQL = `insert into alarm_root_recheck_due (component_id)
		select distinct a.component_id from due join alarm a on coalesce(a.correlation_version, 0) < due.until
			and a.updated_at > due.replaced_at - interval '10 minutes' and a.updated_at <> due.replaced_at
		where a.cleared_at is null and a.promoted_at is null and a.root_alarm_id is not null and a.component_id is not null`
)

// askIncludedAgain marks, for the sweep's root check, the alarms that were put under a
// root by the rules of before a change that took in the open alarms, by a round that
// had read the rules just before and committed just after. The change could not see
// them. What the change itself wrote has its very moment, and is left alone.
func askIncludedAgain(ctx context.Context, tx pgx.Tx) error {
	if _, err := tx.Exec(ctx, `with due as (
			update past_correlation_rule p set asked = `+askIncludedTimes+` where `+askIncludedDue+` returning p.until, p.replaced_at)
		`+markLateSQL); err != nil {
		return fmt.Errorf("storage: mark the alarms a changed correlation rule left: %w", err)
	}
	return nil
}

// CorrelationInclude is whether a change to a rule takes in the alarms already
// open. It never does unless the person says so, with Preview, the mark of the
// preview that showed them what would happen, and Read over every component: they
// change alarms all over the fleet, so they must be able to see them all. Read is the
// components they may open, set or not.
type CorrelationInclude struct {
	OpenAlarms bool
	Preview    string
	Read       scope.Set
}

func (inc CorrelationInclude) check() error {
	switch {
	case !inc.OpenAlarms:
		return nil
	case !inc.Read.All:
		return ErrCorrelationRuleWholeFleet
	case inc.Preview == "":
		return fmt.Errorf("%w: preview it first, and send the preview's mark", ErrCorrelationRulePreview)
	}
	return nil
}

// patched is before with patch applied.
func (patch CorrelationRulePatch) patched(before *CorrelationRule) (*CorrelationRule, bool) {
	now := *before
	setIf(&now.Label, patch.Label)
	setIf(&now.Description, patch.Description)
	setIf(&now.Event, patch.Event)
	setIf(&now.Related, patch.Related)
	setIf(&now.Relationship, patch.Relationship)
	setIf(&now.TimeLimit, patch.TimeLimit)
	setIf(&now.When, patch.When)
	setIf(&now.Type, patch.Type)
	setIf(&now.Enabled, patch.Enabled)
	return &now, patch.Label != nil || patch.Description != nil || patch.Event != nil || patch.Related != nil ||
		patch.Relationship != nil || patch.TimeLimit != nil || patch.When != nil || patch.Type != nil
}

// switchedOn is whether a change switches an operator's rule on, which checks what
// it says once more: a value it names may be gone since it was saved. Switching one
// off checks nothing, since that must always work.
func switchedOn(before, now *CorrelationRule) bool {
	return now.Enabled && !before.Enabled && !before.Official
}

// UpdateCorrelationRule patches a rule, audited; an all-scope write. A shipped
// rule takes only its enabled switch. The alarms already open stay as they are,
// also when they are asked again, unless include says to take them in (#4197).
func (p *PG) UpdateCorrelationRule(ctx context.Context, actorID, ref string, patch CorrelationRulePatch, include CorrelationInclude, action scope.Set) (*CorrelationRule, error) {
	if !action.All {
		return nil, ErrCorrelationRuleForbidden
	}
	if err := include.check(); err != nil {
		return nil, err
	}
	return inRuleTx(ctx, p, "update", func(tx pgx.Tx) (*CorrelationRule, error) {
		version, err := nextCorrelationVersion(ctx, tx)
		if err != nil {
			return nil, err
		}
		before, err := getCorrelationRule(ctx, tx, ref, true)
		if err != nil {
			return nil, err
		}
		now, says := patch.patched(before)
		if before.Official && says {
			return nil, ErrCorrelationRuleOfficial
		}
		if says || switchedOn(before, now) {
			if err := checkCorrelationRule(ctx, tx, now, "", include.Read.All); err != nil {
				return nil, err
			}
		}
		changes := []ruleChange{{before, now}}
		var original *ruleChange
		if patch.TurnOffOriginal {
			if original, err = originalTurnedOff(ctx, tx, now, true); err != nil {
				return nil, err
			}
			if original != nil {
				changes = append(changes, *original)
			}
		}
		finish, err := p.includeOpenAlarms(ctx, tx, changes, include)
		if err != nil {
			return nil, err
		}
		for _, c := range changes {
			if err := keepPastRule(ctx, tx, c.before, c.after, version, include.OpenAlarms); err != nil {
				return nil, err
			}
		}
		if original != nil {
			if _, err := tx.Exec(ctx, `update correlation_rule set enabled = false, since = $1, updated_at = now() where id = $2::uuid`,
				original.after.since, original.before.ID); err != nil {
				return nil, fmt.Errorf("storage: turn off correlation rule %q: %w", original.before.Name, err)
			}
		}
		if _, err := tx.Exec(ctx, `update correlation_rule set label = $1, description = $2, event_sample_key = $3, related_sample_key = $4,
				related_alarm_effect = $5, related_caused = $6, side = $7, protocols = $8, same_port = $9, time_limit = $10, type = $11, "when" = $12,
				event_event_type = $13, related_event_type = $14, enabled = $15, since = $16, updated_at = now(),
				linked_since = case when $17 then now() else linked_since end
			where id = $18::uuid`, append(correlationRuleArgs(now)[1:], now.Enabled, now.since,
			now.Enabled && (!before.Enabled || !before.sameForm(now)), before.ID)...); err != nil {
			return nil, fmt.Errorf("storage: update correlation rule %q: %w", ref, err)
		}
		included, err := finish()
		if err != nil {
			return nil, err
		}
		after, err := getCorrelationRule(ctx, tx, before.ID, false)
		if err != nil {
			return nil, err
		}
		if original != nil {
			off, err := getCorrelationRule(ctx, tx, original.before.ID, false)
			if err != nil {
				return nil, err
			}
			if err := writeAuditRes(ctx, tx, actorID, "update", "correlation_rule", off.ID, original.before, off); err != nil {
				return nil, err
			}
		}
		return after, writeAuditRes(ctx, tx, actorID, "update", "correlation_rule", before.ID, before, auditedChange(after, included))
	})
}

// auditedChange is what the audit keeps of a rule after a write: the rule, nil for
// deleted, and what the write did to the open alarms when it took them in.
func auditedChange(after *CorrelationRule, included *openAlarmsIncluded) any {
	switch {
	case included != nil:
		return struct {
			*CorrelationRule
			OpenAlarms *openAlarmsIncluded `json:"open_alarms_included"`
		}{after, included}
	case after != nil:
		return after
	}
	return nil
}

func setIf[T any](to *T, from *T) {
	if from != nil {
		*to = *from
	}
}

// DeleteCorrelationRule removes a rule, audited. An alarm it linked keeps its
// cause and root and goes on under the rule as it was, unless include says to take
// the open alarms in. A shipped rule is refused: the next boot would only bring it
// back.
func (p *PG) DeleteCorrelationRule(ctx context.Context, actorID, ref string, include CorrelationInclude, action scope.Set) error {
	if !action.All {
		return ErrCorrelationRuleForbidden
	}
	if err := include.check(); err != nil {
		return err
	}
	_, err := inRuleTx(ctx, p, "delete", func(tx pgx.Tx) (*CorrelationRule, error) {
		version, err := nextCorrelationVersion(ctx, tx)
		if err != nil {
			return nil, err
		}
		before, err := getCorrelationRule(ctx, tx, ref, true)
		if err != nil {
			return nil, err
		}
		if before.Official {
			return nil, ErrCorrelationRuleOfficial
		}
		finish, err := p.includeOpenAlarms(ctx, tx, []ruleChange{{before, nil}}, include)
		if err != nil {
			return nil, err
		}
		if err := keepPastRule(ctx, tx, before, nil, version, include.OpenAlarms); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, `delete from correlation_rule where id = $1::uuid`, before.ID); err != nil {
			return nil, fmt.Errorf("storage: delete correlation rule %q: %w", ref, err)
		}
		included, err := finish()
		if err != nil {
			return nil, err
		}
		return nil, writeAuditRes(ctx, tx, actorID, "delete", "correlation_rule", before.ID, before, auditedChange(nil, included))
	})
	return err
}
