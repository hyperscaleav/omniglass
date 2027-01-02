package storage

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/correlate"
	"github.com/hyperscaleav/omniglass/internal/scope"
)

// CorrelationVerdict is what one correlation rule says of an alarm nothing
// caused (#4174). Failed is the first thing that did not fit, "" when all of it
// does, so the rule would link the alarm if it were asked now. Upstream,
// Protocol and Port are the relationship the rule came closest along, and
// AlarmID the related alarm it found there; each is "" when it found none.
// Upstream is the component at the other end: for a rule that looks downstream
// (#4166), the one plugged into the port.
type CorrelationVerdict struct {
	RuleID, RuleName, RuleLabel             string
	Failed                                  correlate.Miss
	UpstreamID, UpstreamName, UpstreamLabel string
	Protocol, Port                          string
	AlarmID                                 string
	// EventKey and RelatedKey are the pair the rule found AlarmID by.
	EventKey, RelatedKey string
}

// ExplainAlarm reads one alarm of a component and, when it is open and nothing
// causes it, says for each correlation rule by name why the rule does not link
// it, asking the chooser itself. One that is caused names its cause, and one
// that has cleared is not evaluated again. It is evaluated from what
// read admits alone: a component the reader may not open, its relationships and
// its alarms are taken out before anything is asked, so no answer tells one is
// there. It writes nothing. The caller has checked the component's own scope; an
// alarm that is not on it is ErrAlarmNotFound. An alarm the reader may open, under
// a root they may not, is evaluated as a root itself, so no answer tells when the
// one they cannot see opened.
func (p *PG) ExplainAlarm(ctx context.Context, componentID, alarmID string, read scope.Set) (*Alarm, []CorrelationVerdict, error) {
	if len(uuidRoots([]string{alarmID})) == 0 {
		return nil, nil, ErrAlarmNotFound
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("storage: begin explain alarm: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	a, err := scanAlarm(tx.QueryRow(ctx, `select `+alarmCols+` from alarm a where a.id = $1::uuid and a.component_id = $2::uuid`, alarmID, componentID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, ErrAlarmNotFound
	}
	if err != nil {
		return nil, nil, fmt.Errorf("storage: explain alarm %s: %w", alarmID, err)
	}
	if a.Caused() || !a.Active() {
		return a, nil, nil
	}
	verdicts, err := p.explainAloneTx(ctx, tx, alarmID, read)
	return a, verdicts, err
}

// explainAloneTx is ExplainAlarm's rules for an open alarm nothing causes.
func (p *PG) explainAloneTx(ctx context.Context, tx pgx.Tx, alarmID string, read scope.Set) ([]CorrelationVerdict, error) {
	round, _, err := p.readRoundAs(ctx, tx, []string{alarmID}, false, correlationWait, &listsFrom{read: read})
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, e := range round.Edges {
		ids = append(ids, e.Dependent, e.Upstream)
	}
	for _, a := range round.Alarms {
		ids = append(ids, a.Component)
	}
	open, err := inScopeIDs(ctx, tx, componentTable, ids, read)
	if err != nil {
		return nil, err
	}
	hidden, err := rootsNotOpen(ctx, tx, round.Alarms, read)
	if err != nil {
		return nil, err
	}
	seen := correlate.Round{Rules: round.Rules}
	for _, e := range round.Edges {
		if open[e.Dependent] && open[e.Upstream] {
			seen.Edges = append(seen.Edges, e)
		}
	}
	var alarm *correlate.Alarm
	for _, a := range round.Alarms {
		if !open[a.Component] {
			continue
		}
		if a.ID == alarmID {
			alarm = &a
		}
		if hidden[a.Named] || hidden[a.Root] {
			a.Root, a.Named, a.NamedSince, a.Cause = "", "", time.Time{}, correlate.Cause{}
		}
		seen.Alarms = append(seen.Alarms, a)
	}
	if alarm == nil {
		return nil, ErrAlarmNotFound
	}
	said := map[string]correlate.Verdict{}
	var other []string
	for _, v := range correlate.Explain(*alarm, seen) {
		said[v.Rule] = v
		if v.Via != "" {
			other = append(other, v.Via)
		}
	}
	names := map[string]CorrelationVerdict{}
	rows, err := tx.Query(ctx, `select id::text, name, coalesce(label, '') from component where id = any($1::uuid[])`, other)
	if err != nil {
		return nil, fmt.Errorf("storage: name the upstream components: %w", err)
	}
	var n CorrelationVerdict
	if _, err := pgx.ForEachRow(rows, []any{&n.UpstreamID, &n.UpstreamName, &n.UpstreamLabel}, func() error { names[n.UpstreamID] = n; return nil }); err != nil {
		return nil, fmt.Errorf("storage: name the upstream components: %w", err)
	}
	rules, err := listCorrelationRules(ctx, tx)
	if err != nil {
		return nil, err
	}
	// The question is why the alarm is not grouped, and a related_to rule groups
	// nothing. One that was caused_by when the alarm opened still answers.
	rules = slices.DeleteFunc(rules, func(r CorrelationRule) bool {
		_, asked := said[r.ID]
		return r.Type != CorrelationCausedBy && !asked
	})
	out := make([]CorrelationVerdict, 0, len(rules))
	for _, r := range rules {
		v, asked := said[r.ID]
		c := names[v.Via]
		c.RuleID, c.RuleName, c.RuleLabel, c.Failed = r.ID, r.Name, r.Label, v.Miss
		c.Protocol, c.Port, c.AlarmID = v.Edge.Protocol, v.Edge.Port, v.Alarm
		c.EventKey, c.RelatedKey = v.Event, v.Related
		switch {
		case !r.Enabled && !asked:
			// One the alarm opened under still answers for itself, off or not.
			c = CorrelationVerdict{RuleID: r.ID, RuleName: r.Name, RuleLabel: r.Label, Failed: correlate.MissOff}
		case !asked:
			// An operator's own value took the shipped one's name, so nothing
			// reads what this shipped rule speaks of.
			c.Failed = correlate.MissEvent
		}
		out = append(out, c)
	}
	return out, nil
}

// rootsNotOpen is the roots alarms name whose component read does not admit.
func rootsNotOpen(ctx context.Context, tx pgx.Tx, alarms []correlate.Alarm, read scope.Set) (map[string]bool, error) {
	var ids, components []string
	for _, a := range alarms {
		if a.Named != "" {
			ids = append(ids, a.Named)
		}
		if a.Root != "" {
			ids = append(ids, a.Root)
		}
	}
	rows, err := tx.Query(ctx, `select id::text, coalesce(component_id::text, '') from alarm where id = any($1::uuid[])`, ids)
	if err != nil {
		return nil, fmt.Errorf("storage: read the roots' components: %w", err)
	}
	on := map[string]string{}
	var id, component string
	if _, err := pgx.ForEachRow(rows, []any{&id, &component}, func() error {
		on[id] = component
		if component != "" {
			components = append(components, component)
		}
		return nil
	}); err != nil {
		return nil, fmt.Errorf("storage: read the roots' components: %w", err)
	}
	open, err := inScopeIDs(ctx, tx, componentTable, components, read)
	if err != nil {
		return nil, err
	}
	hidden := map[string]bool{}
	for _, id := range ids {
		hidden[id] = !open[on[id]]
	}
	return hidden, nil
}
