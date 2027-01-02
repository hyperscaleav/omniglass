package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/correlate"
	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
)

// The preview of a change to a correlation rule, and the change to the open alarms
// itself (#4197, ADR-4197). Both ask correlate.Change over the same reading of the
// open alarms (openWorld), so what a preview lists is what happens. A preview
// writes nothing. It is worked out from what its reader may open alone: the rest is
// taken out before a rule is asked, so nothing in it, not even a count, tells of an
// alarm or a component they may not see.

// Limits on what one preview reads and lists.
const (
	// maxPreviewMoves is how many alarms a preview lists. Every one is counted.
	maxPreviewMoves = 200
	// maxPreviewClosed is how many closed alarms a preview evaluates, the newest,
	// of those that cleared in the last previewClosedFor.
	maxPreviewClosed = 200
	previewClosedFor = 7 * 24 * time.Hour
	// maxPreviewReach is how many components it follows the connections of those to.
	maxPreviewReach = 5000
)

// CorrelationRuleChange is a change to preview: a saved rule (Ref) with Patch
// applied, or deleted, or a new one (New), taken as switched on.
type CorrelationRuleChange struct {
	Ref    string
	Patch  CorrelationRulePatch
	Delete bool
	New    *CorrelationRuleSpec
}

// CorrelationEnd is an alarm another is grouped under, and its component.
type CorrelationEnd struct{ AlarmID, ComponentID, ComponentName, ComponentLabel string }

// CorrelationThrough is how a rule other than the one previewed links an alarm.
type CorrelationThrough struct {
	RuleName, RuleLabel string
	Cause               CorrelationEnd
}

// CorrelationTold is one place an alarm's raise goes: a target, or a person when
// Personal. A person the reader may not see is not named.
type CorrelationTold struct {
	Target, Channel        string
	Personal               bool
	Recipient, RecipientID string
}

// What a change does to one alarm.
const (
	CorrelationGrouped  = "grouped"  // it stood alone and goes under a root
	CorrelationApart    = "apart"    // it was under one and stands alone
	CorrelationMoved    = "moved"    // it goes under another root
	CorrelationRelinked = "relinked" // it stays under its root, by another cause
)

// CorrelationMove is what a change does to one alarm. Told is who its raise goes
// to when it stands alone, less the people told before of one that comes apart
// (queuePromotedTx), and AlreadyTold whether it has gone out to anyone.
type CorrelationMove struct {
	AlarmID, ComponentID, ComponentName, ComponentLabel string
	Severity, Message, Instance                         string
	RaisedAt                                            time.Time
	Change                                              string
	From, To                                            *CorrelationEnd
	// EventKey and RelatedKey are the pair a rule would link it by, "" when it
	// comes to stand alone.
	EventKey, RelatedKey string
	// Through is the other rule that links it, and the alarm that rule has as its
	// direct cause; nil where the rule previewed does, or it comes to stand alone.
	Through     *CorrelationThrough
	Told        []CorrelationTold
	AlreadyTold bool
}

// CorrelationOutcome is what a change does to one set of alarms. Evaluated is how
// many were asked, NotSaved how many could not be asked by the rule because a value
// it reads was not saved when they opened, and Moves the first of them by when they
// opened, newest first, Total being all.
type CorrelationOutcome struct {
	Evaluated, NotSaved, Total int
	By                         map[string]int
	Moves                      []CorrelationMove
}

// CorrelationRulePreview is what a change would do. Closed is what it would have
// done to alarms that have cleared since ClosedFrom, by the connections there were
// then. HostLinksUnknown says a host link removed since is missing from that: they
// keep no history. ClosedPartly says there were more than a preview reads. Mark is
// what an apply must send, "" for a reader who may not read every component. Failed
// is why the rule could not be run on some alarm.
type CorrelationRulePreview struct {
	Rule             string
	On, WasOn        bool
	Open, Closed     CorrelationOutcome
	ClosedFrom       time.Time
	ClosedPartly     bool
	HostLinksUnknown bool
	TellsPeople      bool
	Mark             string
	Failed           string
}

// ruleChange is one rule as a write finds it and as it leaves it: before nil for a
// new rule, after nil for a deleted one.
type ruleChange struct{ before, after *CorrelationRule }

// withAll is the set as it would be once every change is made.
func (s *ruleSet) withAll(ctx context.Context, q querier, changes []ruleChange) (*ruleSet, error) {
	next := s
	for _, c := range changes {
		var err error
		if next, err = next.with(ctx, q, c.before, c.after); err != nil {
			return nil, err
		}
	}
	return next, nil
}

// newRuleID stands for a rule not saved yet. It sorts after every saved id, as the
// id the rule gets will, since the id settles a tie between two rules.
const newRuleID = "ffffffff-ffff-ffff-ffff-ffffffffffff"

// with is the set as it would be with the rule before replaced by after, nil for
// gone, for every alarm.
func (s *ruleSet) with(ctx context.Context, q querier, before, after *CorrelationRule) (*ruleSet, error) {
	var out []correlate.Rule
	texts := maps.Clone(s.texts)
	if texts == nil {
		texts = map[correlationForm]string{}
	}
	for _, r := range s.rules {
		if before == nil || r.ID != before.ID {
			out = append(out, r)
		} else {
			delete(texts, formOf(r))
		}
	}
	if after.groups() {
		pairs := chooserRules(after)
		out = append(out, pairs...)
		if after.When != "" {
			texts[formOf(pairs[0])] = after.When
		}
	}
	whens, err := newCorrelationWhens(ctx, q, out, texts)
	if err != nil {
		return nil, err
	}
	next := newRuleSet(s.version, out, whens)
	next.texts = texts
	return next, nil
}

// now is the rules as they stand, for every alarm: no earlier form.
func (s *ruleSet) now() *ruleSet {
	out, texts := []correlate.Rule{}, map[correlationForm]string{}
	whens := &correlationWhens{of: map[correlationForm]*rules.CorrelationWhen{}}
	for _, r := range s.rules {
		if r.Until != 0 {
			continue
		}
		was := formOf(r)
		r.Since = 0
		out = append(out, r)
		if text, has := s.texts[was]; has {
			texts[formOf(r)] = text
			whens.of[formOf(r)] = s.whens.of[was]
		}
	}
	next := newRuleSet(s.version, out, whens)
	next.texts = texts
	return next
}

// chooserRules is a saved rule as the chooser reads it, for every alarm: one for
// each of its pairs, in the order readRuleSet has them.
func chooserRules(r *CorrelationRule) []correlate.Rule {
	var out []correlate.Rule
	for _, e := range sortedEvents(r.Event) {
		for _, x := range sortedRelated(r.Related) {
			out = append(out, correlate.Rule{ID: r.ID, Name: r.Name, Shipped: r.Official, Event: e.SampleKey, Related: x.SampleKey, Effect: x.AlarmEffect,
				Protocols: r.Relationship.Protocols, SamePort: e.SamePort || x.SamePort, Downstream: r.Relationship.Side == "downstream",
				Caused: x.Caused != nil && *x.Caused, TimeLimit: r.TimeLimit})
		}
	}
	return out
}

// openWorldSQL reads every open alarm of a component that one of rules can read,
// and every connection they go along, as a round's rows, as far as seen admits.
func openWorldSQL(rules []correlate.Rule, whens bool, seen readFilter) string {
	facts, port := "''", "''"
	if whens {
		facts, port = factsSQL, "coalesce(d.dependent_port, '')"
	}
	protocols := ruleKeys(rules, func(r correlate.Rule) []string {
		if r.Downstream {
			return append(slices.Clone(r.Protocols), correlate.PowerProtocols()...)
		}
		return r.Protocols
	})
	return withFilter(seen, `named_rule(id, key) as materialized (`+namedRulesSQL(rules)+`)`) + `
	select distinct 'edge', d.dependent_component_id::text, d.provider_component_id::text, d.protocol, coalesce(d.provider_port, ''),
		null::timestamptz, '', '', false, '', null::timestamptz, '', '', '', '', '', '', '', '', ` + port + `, 0::bigint
	from connection_edge d where ` + anyOfSQL("d.protocol", protocols) + ` and ` + seen.Pred("d.dependent_component_id") + ` and ` + seen.Pred("d.provider_component_id") + `
	union all
	` + alarmRowsSQL(portSQL(rules), facts, "a.promoted_at is null") + `
	where a.component_id is not null and a.cleared_at is null and k.id is not null and ` + seen.Pred("a.component_id") + `
	union all
	` + takenRowsSQL(rules)
}

// withFilter is a statement's leading with: what seen needs, then ctes. It is
// recursive whatever seen needs, since ctes may walk: a reader who may open every
// component, or none, needs no with of their own.
func withFilter(seen readFilter, ctes string) string {
	if seen.With == "" {
		return `with recursive ` + ctes
	}
	return seen.With + `, ` + ctes
}

// readOpenWorld reads the open alarms and the connections of rules that read admits,
// and which shipped values an operator's own type took the name of.
func readOpenWorld(ctx context.Context, tx pgx.Tx, rules []correlate.Rule, whens bool, read scope.Set) (correlate.Round, map[string]bool, error) {
	seen := newReadFilter(componentTable, read, 1)
	round, taken, _, err := scanRound(ctx, tx, openWorldSQL(rules, whens, seen), seen.Args...)
	if err != nil {
		return round, nil, fmt.Errorf("storage: read the open alarms: %w", err)
	}
	round, err = rootsAdmitted(ctx, tx, round, read)
	return round, taken, err
}

// changeOutcome is what a change does to the open alarms read admits.
type changeOutcome struct {
	round correlate.Round
	set   *ruleSet // the rules as they would be
	move  map[string]correlate.Rooting
	run   *whenRun
}

// openOutcome works out what changes do to the open alarms.
func (p *PG) openOutcome(ctx context.Context, tx pgx.Tx, now *ruleSet, changes []ruleChange, read scope.Set) (*changeOutcome, error) {
	next, err := now.withAll(ctx, tx, changes)
	if err != nil {
		return nil, err
	}
	both := append(slices.Clone(now.rules), next.rules...)
	round, taken, err := readOpenWorld(ctx, tx, both, now.whens.any() || next.whens.any(), read)
	if err != nil {
		return nil, err
	}
	asked := map[string]bool{}
	for _, id := range round.Adopt {
		asked[id] = true
	}
	round.Adopt = nil
	for _, a := range round.Alarms {
		// One told as raised is a root for good, and one whose root has cleared is
		// about to be: neither is asked again.
		if asked[a.ID] && a.Named == a.Root {
			round.Raised = append(round.Raised, a.ID)
		}
	}
	would := round
	was := now.rulesFor(&round, taken)
	run := next.rulesFor(&would, taken)
	if err := now.loadLists(ctx, tx, round, was, listsFrom{read: read}); err != nil {
		return nil, err
	}
	if err := next.loadLists(ctx, tx, would, run, listsFrom{read: read}); err != nil {
		return nil, err
	}
	return &changeOutcome{round: round, set: next, move: correlate.Change(round, would.Rules), run: run}, nil
}

// rootsAdmitted is round without the roots read does not admit, whose alarms then
// stand as roots themselves.
func rootsAdmitted(ctx context.Context, tx pgx.Tx, round correlate.Round, read scope.Set) (correlate.Round, error) {
	if read.All {
		return round, nil
	}
	hidden, err := rootsNotOpen(ctx, tx, round.Alarms, read)
	if err != nil {
		return round, err
	}
	for i := range round.Alarms {
		if a := &round.Alarms[i]; hidden[a.Named] || hidden[a.Root] {
			a.Root, a.Named, a.NamedSince, a.Cause = "", "", time.Time{}, correlate.Cause{}
		}
	}
	return round, nil
}

// mark names what a change does, so that an apply can tell it is still what the
// person was shown: the rule as it would be, and every alarm it moves.
func (o *changeOutcome) mark(changes []ruleChange) (string, error) {
	type row struct{ Alarm, Root, Cause, Via, Protocol, Port, Event, Related string }
	var rows []row
	for _, id := range slices.Sorted(maps.Keys(o.move)) {
		x := o.move[id]
		rows = append(rows, row{id, x.Root, x.Alarm, x.Via, x.Protocol, x.Port, x.Event, x.Related})
	}
	forms := make([]any, len(changes))
	for i, c := range changes {
		if c.after != nil {
			r := *c.after
			r.ID, r.Label, r.Description, r.CreatedAt, r.UpdatedAt = "", "", "", time.Time{}, time.Time{}
			forms[i] = r
		}
	}
	text, err := json.Marshal([]any{forms, rows})
	if err != nil {
		return "", fmt.Errorf("storage: mark a preview: %w", err)
	}
	sum := sha256.Sum256(text)
	return hex.EncodeToString(sum[:16]), nil
}

// openAlarmsIncluded is what the audit keeps of a change that took in the open
// alarms: how many it moved.
type openAlarmsIncluded struct {
	Moved int `json:"moved"`
}

// includeOpenAlarms works out, before a rule is written, what the change does to
// the open alarms, and returns what writes it once the rule is and how many alarms it
// moves, nil for none asked. It is all of what
// the preview showed or nothing: when something moved since, or an alarm is held
// by another transaction, the change is refused and the person previews again.
func (p *PG) includeOpenAlarms(ctx context.Context, tx pgx.Tx, changes []ruleChange, include CorrelationInclude) (func() (*openAlarmsIncluded, error), error) {
	if !include.OpenAlarms {
		return func() (*openAlarmsIncluded, error) { return nil, nil }, nil
	}
	if err := noJIT(ctx, tx); err != nil {
		return nil, err
	}
	now, err := readRuleSet(ctx, tx)
	if err != nil {
		return nil, err
	}
	o, err := p.openOutcome(ctx, tx, now, changes, include.Read)
	if err != nil {
		return nil, err
	}
	mark, err := o.mark(changes)
	if err != nil {
		return nil, err
	}
	if mark != include.Preview {
		return nil, fmt.Errorf("%w: something has changed since. Preview it again", ErrCorrelationRulePreview)
	}
	return func() (*openAlarmsIncluded, error) {
		left, err := writeRoots(ctx, tx, o.round, o.move)
		if err != nil {
			return nil, err
		}
		if len(left) > 0 {
			return nil, fmt.Errorf("%w: %d alarms changed at the same moment. Preview it again", ErrCorrelationRulePreview, len(left))
		}
		var changed []string
		for _, a := range o.round.Alarms {
			if to, moves := o.move[a.ID]; moves && to.Root != a.Root && to.Root != "" {
				changed = append(changed, a.ID)
			}
		}
		if err := markBelowMoved(ctx, tx, changed); err != nil {
			return nil, err
		}
		return &openAlarmsIncluded{Moved: len(o.move)}, markMovedRoots(ctx, tx, o.set, changed, true)
	}, nil
}

// PreviewCorrelationRule says what a change to a correlation rule would do, as far
// as read admits, and writes nothing. people is who it may name of those told, nil
// for a reader who may not read notifications: it then says nothing of them.
func (p *PG) PreviewCorrelationRule(ctx context.Context, change CorrelationRuleChange, read scope.Set, people *RecipientView) (*CorrelationRulePreview, error) {
	// Read-only, so Postgres itself refuses any write, and one moment for every read.
	tx, err := p.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, fmt.Errorf("storage: begin preview: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := noJIT(ctx, tx); err != nil {
		return nil, err
	}
	var before, after *CorrelationRule
	if change.New != nil {
		after = ruleOfSpec(*change.New)
		after.ID, after.Enabled = newRuleID, true
		if err := checkCorrelationRule(ctx, tx, after, "", read.All); err != nil {
			return nil, err
		}
	} else {
		if before, err = getCorrelationRule(ctx, tx, change.Ref, false); err != nil {
			return nil, err
		}
		var says bool
		after, says = change.Patch.patched(before)
		if before.Official && (says || change.Delete) {
			return nil, ErrCorrelationRuleOfficial
		}
		if change.Delete {
			after = nil
		} else {
			if says || switchedOn(before, after) {
				if err := checkCorrelationRule(ctx, tx, after, "", read.All); err != nil {
					return nil, err
				}
			}
		}
	}
	changes := []ruleChange{{before, after}}
	if change.Patch.TurnOffOriginal {
		original, err := originalTurnedOff(ctx, tx, after, false)
		if err != nil {
			return nil, err
		}
		if original != nil {
			changes = append(changes, *original)
		}
	}
	now, err := readRuleSet(ctx, tx)
	if err != nil {
		return nil, err
	}
	o, err := p.openOutcome(ctx, tx, now, changes, read)
	if err != nil {
		return nil, err
	}
	out := &CorrelationRulePreview{On: after != nil && after.Enabled, ClosedFrom: time.Now().Add(-previewClosedFor).UTC(), TellsPeople: people != nil}
	id := newRuleID
	if before != nil {
		out.Rule, out.WasOn, id = before.Name, before.Enabled, before.ID
	}
	name := out.Rule
	if after != nil {
		name = after.Name
	}
	if read.All && change.New == nil {
		if out.Mark, err = o.mark(changes); err != nil {
			return nil, err
		}
	}
	from := map[string]string{}
	for _, a := range o.round.Alarms {
		from[a.ID] = a.Root
	}
	out.Open = CorrelationOutcome{Evaluated: len(o.round.Raised), NotSaved: len(o.run.unsaved[id])}
	if err := p.describeMoves(ctx, tx, &out.Open, from, o.move, people, id); err != nil {
		return nil, err
	}
	closed := newWhenRun()
	if err := p.closedOutcome(ctx, tx, out, now.now(), changes, read, closed); err != nil {
		return nil, err
	}
	if err := errors.Join(o.run.failed[name], closed.failed[name]); err != nil {
		out.Failed = strings.Split(err.Error(), "\n")[0]
	}
	return out, nil
}

// describeMoves counts the moves and reads what a person needs to know of the
// first of them. from is the root each alarm is under today. With people it says
// who is told of each when it stands alone.
func (p *PG) describeMoves(ctx context.Context, tx pgx.Tx, out *CorrelationOutcome, from map[string]string, move map[string]correlate.Rooting, people *RecipientView, previewed string) error {
	out.Total, out.By = len(move), map[string]int{}
	what := func(id string) string {
		switch was, to := from[id], move[id].Root; {
		case was == to:
			return CorrelationRelinked
		case was == "":
			return CorrelationGrouped
		case to == "":
			return CorrelationApart
		}
		return CorrelationMoved
	}
	ids := slices.Sorted(maps.Keys(move))
	var roots, others []string
	for _, id := range ids {
		out.By[what(id)]++
		roots = append(roots, from[id], move[id].Root)
		if by := move[id].Rule; by != "" && by != previewed {
			others = append(others, by)
			roots = append(roots, move[id].Alarm)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := tx.Query(ctx, `select a.id::text, c.id::text, c.name, coalesce(c.label, ''), a.severity, a.message, `+ruleKeyInstanceSQL("a.dedup_key")+`, a.raised_at,
			exists (select 1 from notification n where n.alarm_id = a.id and n.transition = 'raised' and n.status = 'sent')
		from alarm a join component c on c.id = a.component_id where a.id = any($1::uuid[])
		order by coalesce(a.event_at, a.raised_at) desc, a.id limit $2`, ids, maxPreviewMoves)
	if err != nil {
		return fmt.Errorf("storage: read the alarms a change moves: %w", err)
	}
	var m CorrelationMove
	if _, err := pgx.ForEachRow(rows, []any{&m.AlarmID, &m.ComponentID, &m.ComponentName, &m.ComponentLabel, &m.Severity, &m.Message, &m.Instance, &m.RaisedAt, &m.AlreadyTold}, func() error {
		out.Moves = append(out.Moves, m)
		return nil
	}); err != nil {
		return fmt.Errorf("storage: read the alarms a change moves: %w", err)
	}
	// The join needs no read scope of its own. A move's cause is an alarm of the
	// round, which holds only what the reader may open, whatever cause the alarm
	// records today, and rootsAdmitted took out the roots they may not open.
	ends := map[string]*CorrelationEnd{}
	rows, err = tx.Query(ctx, `select a.id::text, c.id::text, c.name, coalesce(c.label, '') from alarm a join component c on c.id = a.component_id where a.id = any($1::uuid[])`,
		uuidRoots(distinctIDs(roots)))
	if err != nil {
		return fmt.Errorf("storage: read the roots a change names: %w", err)
	}
	var e CorrelationEnd
	if _, err := pgx.ForEachRow(rows, []any{&e.AlarmID, &e.ComponentID, &e.ComponentName, &e.ComponentLabel}, func() error {
		end := e
		ends[e.AlarmID] = &end
		return nil
	}); err != nil {
		return fmt.Errorf("storage: read the roots a change names: %w", err)
	}
	through := map[string]CorrelationThrough{}
	rows, err = tx.Query(ctx, `select id::text, name, coalesce(label, '') from correlation_rule where id = any($1::uuid[])`, distinctIDs(others))
	if err != nil {
		return fmt.Errorf("storage: read the rules a change goes through: %w", err)
	}
	var ruleID string
	var t CorrelationThrough
	if _, err := pgx.ForEachRow(rows, []any{&ruleID, &t.RuleName, &t.RuleLabel}, func() error {
		through[ruleID] = t
		return nil
	}); err != nil {
		return fmt.Errorf("storage: read the rules a change goes through: %w", err)
	}
	var asks []notifyAsk
	for i := range out.Moves {
		x := &out.Moves[i]
		x.Change, x.From, x.To = what(x.AlarmID), ends[from[x.AlarmID]], ends[move[x.AlarmID].Root]
		x.EventKey, x.RelatedKey = move[x.AlarmID].Event, move[x.AlarmID].Related
		if by, ok := through[move[x.AlarmID].Rule]; ok {
			if cause := ends[move[x.AlarmID].Alarm]; cause != nil {
				by.Cause = *cause
				x.Through = &by
			}
		}
		if people == nil {
			x.AlreadyTold = false
		} else if x.Change == CorrelationGrouped || x.Change == CorrelationApart {
			asks = append(asks, notifyAsk{owner: x.ComponentID, alarm: x.AlarmID, promoted: x.Change == CorrelationApart})
		}
	}
	if len(asks) == 0 {
		return nil
	}
	plan, err := p.planNotifications(ctx, tx, "component", TransitionRaised, asks, true)
	if err != nil {
		return err
	}
	told := map[string][]CorrelationTold{}
	for _, row := range plan {
		if row.status != NotificationQueued && row.status != NotificationSent {
			continue
		}
		n := Notification{Target: row.targetName, Channel: row.channel}
		if row.recipientID != nil {
			n.Personal, n.RecipientID = true, *row.recipientID
			if row.recipientName != nil {
				n.Recipient = *row.recipientName
			}
		}
		people.withhold(&n)
		told[row.ask.alarm] = append(told[row.ask.alarm], CorrelationTold{Target: n.Target, Channel: n.Channel, Personal: n.Personal, Recipient: n.Recipient, RecipientID: n.RecipientID})
	}
	for i := range out.Moves {
		out.Moves[i].Told = told[out.Moves[i].AlarmID]
	}
	return nil
}

// edgeSpan is a connection for as long as there was one.
type edgeSpan struct {
	correlate.Edge
	from time.Time
	to   *time.Time
}

func (e edgeSpan) at(t time.Time) bool { return !e.from.After(t) && (e.to == nil || e.to.After(t)) }

// closedAlarm is an alarm for as long as it was open.
type closedAlarm struct {
	correlate.Alarm
	cleared *time.Time
}

// closedOutcome is what the change would have done to the alarms that cleared
// lately, each asked over the alarms that were open when it happened and the
// connections there were then, by the rules as they stand and as they would be.
func (p *PG) closedOutcome(ctx context.Context, tx pgx.Tx, out *CorrelationRulePreview, now *ruleSet, changes []ruleChange, read scope.Set, run *whenRun) error {
	next, err := now.withAll(ctx, tx, changes)
	if err != nil {
		return err
	}
	// The first change is the rule previewed; the rest turn an original off.
	id := newRuleID
	if before := changes[0].before; before != nil {
		id = before.ID
	}
	changed := []string{id}
	for _, c := range changes[1:] {
		changed = append(changed, c.before.ID)
	}
	both := append(slices.Clone(now.rules), next.rules...)
	keys := map[string]bool{}
	for key, at := range asked(both) {
		if slices.ContainsFunc(at.event, func(f correlationForm) bool { return slices.Contains(changed, f.rule) }) {
			keys[key] = true
		}
	}
	for _, r := range both {
		if slices.Contains(changed, r.ID) && slices.Contains(r.Protocols, connection.ProtocolHost) {
			out.HostLinksUnknown = true
		}
	}
	out.Closed.By = map[string]int{}
	if len(keys) == 0 {
		return nil
	}
	const recent = ` from alarm a join component_event_rule r on r.id = a.raised_by_rule_id
		where a.component_id is not null and a.cleared_at > $1 and r.sample_key = any($2::text[])`
	about := slices.Sorted(maps.Keys(keys))
	seen := newReadFilter(componentTable, read, 3)
	on, err := collectStrings(ctx, tx, seen.With+`select distinct a.component_id::text`+recent+` and `+seen.Pred("a.component_id"), append([]any{out.ClosedFrom, about}, seen.Args...)...)
	if err != nil {
		return fmt.Errorf("storage: read the closed alarms: %w", err)
	}
	asks, err := collectStrings(ctx, tx, `select a.id::text`+recent+` and a.component_id = any($3::uuid[])
		order by coalesce(a.event_at, a.raised_at) desc, a.id limit $4`, out.ClosedFrom, about, on, maxPreviewClosed+1)
	if err != nil {
		return fmt.Errorf("storage: read the closed alarms: %w", err)
	}
	if len(asks) > maxPreviewClosed {
		asks, out.ClosedPartly = asks[:maxPreviewClosed], true
	}
	if len(asks) == 0 {
		return nil
	}
	ports := slices.ContainsFunc(both, func(r correlate.Rule) bool { return r.Downstream })
	first, err := collectStrings(ctx, tx, `select distinct component_id::text from alarm where id = any($1::uuid[])`, asks)
	if err != nil {
		return fmt.Errorf("storage: read the closed alarms' components: %w", err)
	}
	spans, err := pastEdges(ctx, tx, out.ClosedFrom.Add(-MaxCorrelationTimeLimit), first, ports, read)
	if err != nil {
		return err
	}
	// The components the asked alarms' own can reach, whenever the connection was.
	reach, order := map[string]bool{}, []string{}
	add := func(c string) {
		if !reach[c] && len(order) < maxPreviewReach {
			reach[c] = true
			order = append(order, c)
		} else if !reach[c] {
			out.ClosedPartly = true
		}
	}
	for _, c := range first {
		add(c)
	}
	up, down := map[string][]edgeSpan{}, map[string][]edgeSpan{}
	for _, e := range spans {
		up[e.Dependent], down[e.Upstream] = append(up[e.Dependent], e), append(down[e.Upstream], e)
	}
	if ports {
		for _, c := range first {
			for _, e := range down[c] {
				add(e.Dependent)
			}
		}
	}
	for i := 0; i < len(order); i++ {
		for _, e := range up[order[i]] {
			add(e.Upstream)
		}
	}
	alarms, taken, err := pastAlarms(ctx, tx, both, now.whens.any() || next.whens.any(), order, out.ClosedFrom.Add(-MaxCorrelationTimeLimit))
	if err != nil {
		return err
	}
	at := map[string]int{}
	for i, a := range alarms {
		at[a.ID] = i
	}
	was, would := correlate.Round{}, correlate.Round{}
	now.rulesFor(&was, taken)
	next.rulesIn(run, &would, taken)
	move, from := map[string]correlate.Rooting{}, map[string]string{}
	for _, ask := range asks {
		i, there := at[ask]
		if !there {
			continue
		}
		x := alarms[i]
		round := correlate.Round{}
		// What it could have been grouped with: near is every component up from its own.
		near, walk := map[string]bool{x.Component: true}, []string{x.Component}
		if ports {
			for _, e := range down[x.Component] {
				if e.at(x.Since) && !near[e.Dependent] {
					near[e.Dependent], walk = true, append(walk, e.Dependent)
				}
			}
		}
		for i := 0; i < len(walk); i++ {
			for _, e := range up[walk[i]] {
				if !near[e.Upstream] {
					near[e.Upstream], walk = true, append(walk, e.Upstream)
				}
				if e.at(x.Since) {
					round.Edges = append(round.Edges, e.Edge)
				}
			}
		}
		for _, a := range alarms {
			if !near[a.Component] || a.Since.After(x.Since.Add(correlate.NoticeGap)) || x.cleared != nil && a.Since.After(*x.cleared) || a.cleared != nil && !a.cleared.After(x.Since) {
				continue
			}
			round.Alarms = append(round.Alarms, a.Alarm)
			round.Raised = append(round.Raised, a.ID)
		}
		out.Closed.Evaluated++
		round.Rules = was.Rules
		then := correlate.Replay(round)[ask]
		round.Rules = would.Rules
		if to := correlate.Replay(round)[ask]; to != then {
			move[ask], from[ask] = to, then.Root
		}
	}
	for alarm := range run.unsaved[id] {
		if slices.Contains(asks, alarm) {
			out.Closed.NotSaved++
		}
	}
	return p.describeMoves(ctx, tx, &out.Closed, from, move, nil, id)
}

// pastEdges is the connections there were at some moment since from, and the host
// links there are now (one removed leaves no trace), above the components of. With
// ports it is also those of what is plugged into one of them, and all above that. It
// follows and reads only what read admits, both ends of it.
func pastEdges(ctx context.Context, tx pgx.Tx, from time.Time, of []string, ports bool, read scope.Set) ([]edgeSpan, error) {
	// ends is the connections with component id at the dependent end, or at the other.
	ends := func(id string, dependent bool) string {
		side, dep := [2]string{"to", "from"}, "component_id"
		if !dependent {
			side, dep = [2]string{"from", "to"}, "upstream_id"
		}
		one := func(provider, column string) string {
			return `select case p.provider when 'from' then c.to_component_id else c.from_component_id end as dependent,
				case p.provider when 'from' then c.from_component_id else c.to_component_id end as upstream, p.protocol,
				coalesce(case p.provider when 'from' then c.from_port else c.to_port end, '') as port, coalesce(case p.provider when 'from' then c.to_port else c.from_port end, '') as dependent_port,
				c.created_at, c.ended_at
			from connection_relationship c join connection_relationship_protocol p on p.connection_id = c.id and p.provider ` + provider + `
			where c.` + column + `_component_id = ` + id + ` and (c.ended_at is null or c.ended_at > $1)`
		}
		return one(`= 'from'`, side[0]) + ` union all ` + one(`not in ('from', 'none')`, side[1]) + ` union all
			select d.component_id, d.upstream_id, $2, '', '', d.created_at, null::timestamptz from component_dependency d where d.` + dep + ` = ` + id
	}
	seen := newReadFilter(componentTable, read, 5)
	with := seen.With + `, `
	if seen.With == "" {
		with = `with recursive `
	}
	rows, err := tx.Query(ctx, with+`reach(id) as (
			select id from (select unnest($3::uuid[]) as id
				union select e.dependent from unnest($3::uuid[]) s(id) cross join lateral (`+ends("s.id", false)+`) e where $4 and `+seen.Pred("e.dependent")+`) s
			union
			select e.upstream from reach r cross join lateral (`+ends("r.id", true)+`) e where `+seen.Pred("e.upstream")+`
		)
		select distinct e.dependent::text, e.upstream::text, e.protocol, e.port, e.dependent_port, e.created_at, e.ended_at
		from reach r cross join lateral (`+ends("r.id", true)+`) e where `+seen.Pred("e.dependent")+` and `+seen.Pred("e.upstream"),
		append([]any{from, connection.ProtocolHost, of, ports}, seen.Args...)...)
	if err != nil {
		return nil, fmt.Errorf("storage: read the connections there were: %w", err)
	}
	var out []edgeSpan
	var e edgeSpan
	if _, err := pgx.ForEachRow(rows, []any{&e.Dependent, &e.Upstream, &e.Protocol, &e.Port, &e.DependentPort, &e.from, &e.to}, func() error {
		out = append(out, e)
		e.to = nil
		return nil
	}); err != nil {
		return nil, fmt.Errorf("storage: read the connections there were: %w", err)
	}
	return out, nil
}

// pastAlarms is the alarms of components that were open at some moment since from,
// each as it opened, with no root.
func pastAlarms(ctx context.Context, tx pgx.Tx, rules []correlate.Rule, whens bool, components []string, from time.Time) ([]closedAlarm, map[string]bool, error) {
	facts := "''"
	if whens {
		facts = factsSQL
	}
	round, taken, _, err := scanRound(ctx, tx, `with named_rule(id, key) as materialized (`+namedRulesSQL(rules)+`)
		`+alarmRowsSQL(portSQL(rules), facts, "false")+`
		where a.component_id = any($1::uuid[]) and k.id is not null and (a.cleared_at is null or a.cleared_at > $2)
		union all
		`+takenRowsSQL(rules), components, from)
	if err != nil {
		return nil, nil, fmt.Errorf("storage: read the alarms there were: %w", err)
	}
	ids := make([]string, len(round.Alarms))
	for i, a := range round.Alarms {
		ids[i] = a.ID
	}
	cleared := map[string]*time.Time{}
	rows, err := tx.Query(ctx, `select id::text, cleared_at from alarm where id = any($1::uuid[])`, ids)
	if err != nil {
		return nil, nil, fmt.Errorf("storage: read when the alarms cleared: %w", err)
	}
	var id string
	var at *time.Time
	if _, err := pgx.ForEachRow(rows, []any{&id, &at}, func() error { cleared[id], at = at, nil; return nil }); err != nil {
		return nil, nil, fmt.Errorf("storage: read when the alarms cleared: %w", err)
	}
	out := make([]closedAlarm, len(round.Alarms))
	for i, a := range round.Alarms {
		a.Root, a.Named, a.NamedSince, a.Cause = "", "", time.Time{}, correlate.Cause{}
		out[i] = closedAlarm{a, cleared[a.ID]}
	}
	return out, taken, nil
}
