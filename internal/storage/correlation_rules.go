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
// related one is from the event's (upstream or downstream), Protocols what the
// connection between them carries, and SamePort whether the related event is
// about the very port the connection comes from.
type CorrelationRelationship struct {
	Side      string   `json:"side"`
	Protocols []string `json:"protocols"`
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
	Cause        bool                    `json:"cause"`
	Enabled      bool                    `json:"enabled"`
	Official     bool                    `json:"official"`
	CreatedAt    time.Time               `json:"created_at"`
	UpdatedAt    time.Time               `json:"updated_at"`
}

// CorrelationRuleSpec is the create input.
type CorrelationRuleSpec struct {
	Name         string
	Label        string
	Description  string
	Event        CorrelationEvent
	Related      CorrelationRelated
	Relationship CorrelationRelationship
	TimeLimit    time.Duration
	Cause        bool
	Enabled      bool
}

// CorrelationRulePatch carries the mutable fields; nil is unchanged.
type CorrelationRulePatch struct {
	Label        *string
	Description  *string
	Event        *CorrelationEvent
	Related      *CorrelationRelated
	Relationship *CorrelationRelationship
	TimeLimit    *time.Duration
	Cause        *bool
	Enabled      *bool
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
)

// The time limits a rule may set. Below a minute two alarms of one outage are
// not noticed together; past a week the limit limits nothing.
const (
	MinCorrelationTimeLimit = time.Minute
	MaxCorrelationTimeLimit = 7 * 24 * time.Hour
)

const correlationRuleCols = `r.id::text, r.name, coalesce(r.label, ''), r.description, r.event_sample_key, r.event_event_type,
	r.related_sample_key, r.related_event_type, r.related_alarm_effect, r.related_caused, r.side, r.protocols, r.same_port,
	r.time_limit, r.cause, r.enabled, r.official, r.created_at, r.updated_at`

func scanCorrelationRule(row pgx.Row) (*CorrelationRule, error) {
	var r CorrelationRule
	if err := row.Scan(&r.ID, &r.Name, &r.Label, &r.Description, &r.Event.SampleKey, &r.Event.EventType,
		&r.Related.SampleKey, &r.Related.EventType, &r.Related.AlarmEffect, &r.Related.Caused, &r.Relationship.Side, &r.Relationship.Protocols, &r.Relationship.SamePort,
		&r.TimeLimit, &r.Cause, &r.Enabled, &r.Official, &r.CreatedAt, &r.UpdatedAt); err != nil {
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
// "" for the search path.
func checkCorrelationRule(ctx context.Context, q querier, r *CorrelationRule, in string) error {
	switch {
	case r.Event.EventType != "", r.Related.EventType != "":
		return invalidCorrelation("event_type is not read yet: name a sample_key")
	case r.Event.SampleKey == "":
		return invalidCorrelation("event: name the sample_key its rule reads")
	case r.Related.SampleKey == "":
		return invalidCorrelation("related_event: name the sample_key its rule reads")
	case r.Related.AlarmEffect != "" && r.Related.AlarmEffect != correlate.EffectOutage && r.Related.AlarmEffect != correlate.EffectDegraded:
		return invalidCorrelation("related_event: alarm_effect %q is not outage or degraded", r.Related.AlarmEffect)
	case r.Relationship.Side != "upstream" && r.Relationship.Side != "downstream":
		return invalidCorrelation("relationship: side %q is not upstream or downstream", r.Relationship.Side)
	case r.Related.Caused != nil && !*r.Related.Caused:
		return invalidCorrelation("related_event: caused false is not read: leave caused out")
	case r.Relationship.Side == "upstream" && r.Related.Caused != nil:
		return invalidCorrelation("related_event: caused is read with side downstream alone: leave it out")
	case r.Relationship.Side == "downstream" && r.Related.Caused == nil:
		return invalidCorrelation("related_event: side downstream needs caused true: a component explains what it depends on only when something else caused its own alarm")
	case r.Relationship.Side == "downstream" && !r.Relationship.SamePort:
		return invalidCorrelation("relationship: side downstream needs same_port true")
	case len(r.Relationship.Protocols) == 0:
		return invalidCorrelation("relationship: name at least one protocol")
	case !r.Cause:
		return invalidCorrelation("cause: set it to true: a rule that only shows two alarms as related is not read yet")
	case r.TimeLimit < MinCorrelationTimeLimit || r.TimeLimit > MaxCorrelationTimeLimit:
		return invalidCorrelation("time_limit: name one from %s to %s", MinCorrelationTimeLimit, MaxCorrelationTimeLimit)
	}
	var protocols []string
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
		if err := resolveRuleLane(ctx, q, &EventRule{SampleKey: key, resolveIn: in}); errors.Is(err, ErrEventRuleInvalid) {
			return invalidCorrelation("sample_key %q is not a registered property or metric", key)
		} else if err != nil {
			return err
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
	return nil
}

func correlationRuleArgs(r *CorrelationRule) []any {
	return []any{r.Name, labelOrNull(r.Label), r.Description, r.Event.SampleKey, r.Related.SampleKey, r.Related.AlarmEffect,
		r.Related.Caused, r.Relationship.Side, r.Relationship.Protocols, r.Relationship.SamePort, r.TimeLimit, r.Cause}
}

// CreateCorrelationRule adds a rule, audited; an all-scope write.
func (p *PG) CreateCorrelationRule(ctx context.Context, actorID string, spec CorrelationRuleSpec, create scope.Set) (*CorrelationRule, error) {
	if !create.All {
		return nil, ErrCorrelationRuleForbidden
	}
	if err := ValidateName("correlation_rule", spec.Name); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCorrelationRuleInvalid, err)
	}
	r := ruleOfSpec(spec)
	return inRuleTx(ctx, p, "create", func(tx pgx.Tx) (*CorrelationRule, error) {
		if err := checkCorrelationRule(ctx, tx, r, ""); err != nil {
			return nil, err
		}
		var id string
		err := tx.QueryRow(ctx, `insert into correlation_rule (name, label, description, event_sample_key, related_sample_key, related_alarm_effect,
				related_caused, side, protocols, same_port, time_limit, cause, enabled)
			values ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13) returning id::text`, append(correlationRuleArgs(r), spec.Enabled)...).Scan(&id)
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
		Relationship: s.Relationship, TimeLimit: s.TimeLimit, Cause: s.Cause, Enabled: s.Enabled}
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

// UpsertCorrelationRule installs a shipped rule from the boot seed, in the
// builtin namespace: authoritative on everything but enabled, which it sets
// once, on the first boot that brings the rule. A rule an operator switched off
// so stays off across restarts and upgrades.
func (p *PG) UpsertCorrelationRule(ctx context.Context, spec CorrelationRuleSpec) error {
	if err := ValidateName("correlation_rule", spec.Name); err != nil {
		return fmt.Errorf("%w: %w", ErrCorrelationRuleInvalid, err)
	}
	r := ruleOfSpec(spec)
	if err := checkCorrelationRule(ctx, p.pool, r, NamespaceBuiltin); err != nil {
		return err
	}
	if _, err := p.pool.Exec(ctx, `insert into correlation_rule as r (namespace, name, label, description, event_sample_key, related_sample_key, related_alarm_effect,
			related_caused, side, protocols, same_port, time_limit, cause, enabled, official)
		values ('builtin', $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, true)
		on conflict (namespace, name) do update set label = excluded.label, description = excluded.description,
			event_sample_key = excluded.event_sample_key, event_event_type = '', related_sample_key = excluded.related_sample_key, related_event_type = '',
			related_alarm_effect = excluded.related_alarm_effect, related_caused = excluded.related_caused, side = excluded.side, protocols = excluded.protocols,
			same_port = excluded.same_port, time_limit = excluded.time_limit, cause = excluded.cause, official = true,
			updated_at = case when (r.label, r.description, r.event_sample_key, r.related_sample_key, r.related_alarm_effect, r.related_caused, r.side, r.protocols, r.same_port, r.time_limit, r.cause)
				is distinct from (excluded.label, excluded.description, excluded.event_sample_key, excluded.related_sample_key, excluded.related_alarm_effect,
					excluded.related_caused, excluded.side, excluded.protocols, excluded.same_port, excluded.time_limit, excluded.cause) then now() else r.updated_at end`,
		append(correlationRuleArgs(r), spec.Enabled)...); err != nil {
		return fmt.Errorf("storage: upsert correlation rule %q: %w", spec.Name, err)
	}
	return nil
}

// UpdateCorrelationRule patches a rule, audited; an all-scope write. A shipped
// rule takes only its enabled switch. No open alarm is touched, by the
// architect's ruling on #4174: a rule is previewed before it changes any open
// alarm, and the preview is #4197. One already grouped keeps its cause until it
// is next asked, and is then evaluated by the rules of that moment.
func (p *PG) UpdateCorrelationRule(ctx context.Context, actorID, ref string, patch CorrelationRulePatch, action scope.Set) (*CorrelationRule, error) {
	if !action.All {
		return nil, ErrCorrelationRuleForbidden
	}
	return inRuleTx(ctx, p, "update", func(tx pgx.Tx) (*CorrelationRule, error) {
		before, err := getCorrelationRule(ctx, tx, ref, true)
		if err != nil {
			return nil, err
		}
		says := patch.Label != nil || patch.Description != nil || patch.Event != nil || patch.Related != nil ||
			patch.Relationship != nil || patch.TimeLimit != nil || patch.Cause != nil
		if before.Official && says {
			return nil, ErrCorrelationRuleOfficial
		}
		now := *before
		setIf(&now.Label, patch.Label)
		setIf(&now.Description, patch.Description)
		setIf(&now.Event, patch.Event)
		setIf(&now.Related, patch.Related)
		setIf(&now.Relationship, patch.Relationship)
		setIf(&now.TimeLimit, patch.TimeLimit)
		setIf(&now.Cause, patch.Cause)
		setIf(&now.Enabled, patch.Enabled)
		// A switch is not held to what the rule says: turning one off must work
		// even when a value it names is gone.
		if says {
			if err := checkCorrelationRule(ctx, tx, &now, ""); err != nil {
				return nil, err
			}
		}
		if _, err := tx.Exec(ctx, `update correlation_rule set label = $1, description = $2, event_sample_key = $3, related_sample_key = $4,
				related_alarm_effect = $5, related_caused = $6, side = $7, protocols = $8, same_port = $9, time_limit = $10, cause = $11, enabled = $12, updated_at = now()
			where id = $13::uuid`, append(correlationRuleArgs(&now)[1:], now.Enabled, before.ID)...); err != nil {
			return nil, fmt.Errorf("storage: update correlation rule %q: %w", ref, err)
		}
		after, err := getCorrelationRule(ctx, tx, before.ID, false)
		if err != nil {
			return nil, err
		}
		return after, writeAuditRes(ctx, tx, actorID, "update", "correlation_rule", before.ID, before, after)
	})
}

func setIf[T any](to *T, from *T) {
	if from != nil {
		*to = *from
	}
}

// DeleteCorrelationRule removes a rule, audited. An alarm it linked keeps its
// cause and root, and names no rule. A shipped rule is refused: the next boot
// would only bring it back.
func (p *PG) DeleteCorrelationRule(ctx context.Context, actorID, ref string, action scope.Set) error {
	if !action.All {
		return ErrCorrelationRuleForbidden
	}
	_, err := inRuleTx(ctx, p, "delete", func(tx pgx.Tx) (*CorrelationRule, error) {
		before, err := getCorrelationRule(ctx, tx, ref, true)
		if err != nil {
			return nil, err
		}
		if before.Official {
			return nil, ErrCorrelationRuleOfficial
		}
		if _, err := tx.Exec(ctx, `delete from correlation_rule where id = $1::uuid`, before.ID); err != nil {
			return nil, fmt.Errorf("storage: delete correlation rule %q: %w", ref, err)
		}
		return nil, writeAuditRes(ctx, tx, actorID, "delete", "correlation_rule", before.ID, before, nil)
	})
	return err
}
