package storage

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

// ruleEvaluator judges one ingest batch's samples against the enabled event
// rules that read their keys (#919), raising and clearing alarms in the same
// transaction as the samples, through the same guarded writes a hand raise
// and clear use. It loads the rules once per batch and each owner's facts
// once, so a batch whose keys no rule reads costs one query and nothing more.
type ruleEvaluator struct {
	// lost is the ports each series' component lost a link on (readLostPorts).
	lost  map[seriesMark][]string
	p     *PG
	byKey map[string][]EventRule
	owner map[string]*ruleOwner
	// now is the transaction's clock: the receipt time a streak starts at.
	now time.Time
	// judged is the rules the batch judged a sample by, stamped once at the
	// end of the batch (stampJudged).
	judged map[string]bool
	// days is the metric lane's days (metricLane), read once a batch, on
	// the first metric sample it judges.
	days string
	// newestKnown is set by a batch that has checked each sample it evaluates
	// against its series' newest already (the tick's, one statement a lane).
	newestKnown bool
	// hand is the values set by hand a batch read for its components, under its
	// series locks: nil when it read none, and each evaluation asks.
	hand map[string]map[string]handValue
	// waited is set when judge passed over a rule that looks back, since the
	// component's values are still changing hands (waitsSQL).
	waited bool
}

// ruleLive is a rule's coalesced last-judged stamp (#929). A batch judges only
// rules its transaction holds FOR SHARE (newRuleEvaluator), so no rule can be
// deleted under it and first sight needs no owner check.
var ruleLive = liveStamp{table: "component_event_rule_live", key: "rule_id", at: "last_judged_at"}

// ruleOwner is what a rule needs to know about a component: what the
// criteria read of it, and the event rule bindings reaching it.
type ruleOwner struct {
	comp Component
	// typeName is the component's type by name, "" when its product names
	// none: the criteria's component.type (#957).
	typeName string
	// ports is the criteria's component.connection_ports (#2895).
	ports []string
	// bindings is every event rule binding reaching the component: its own,
	// its product's, and those of the transports its endpoints are on (#3252).
	bindings []bindingRow
	// vars are the component's number variables down its cascade, what a
	// criteria's var reads (#3255), resolved on the first rule that reads
	// any (variables).
	vars     map[string]float64
	varsRead bool
}

// newRuleEvaluator loads the enabled rules reading any of keys; nil when no
// rule reads them, so the caller skips evaluation entirely. The tick's batch
// calls it (evaluateBatch); a landing does not (ingestRuleEvaluator), except the
// bench's reference that evaluates at ingest (#3309).
//
// It loads them FOR SHARE, holding each rule's row for the rest of the
// ingest transaction, so a rule write (which takes the row FOR UPDATE)
// serializes with every batch that judges by it: a disable, delete or
// narrowing either commits before the load (and the batch judges by what it
// left) or waits for the batch to commit (and its settle sees, and clears,
// whatever the batch raised). The rules a batch judges by are therefore the
// current version for the whole batch, with no re-check needed per sample.
//
// Lock order, the same on every path that acts on a rule's alarms: the
// rule's row first (FOR SHARE here and in the sweep, FOR UPDATE in a rule
// write), then the series lock (ruleSeriesLockKey), then the health locks a
// raise or clear takes. A rule write takes no series lock while its row is
// held: the row alone keeps out every other evaluation of the rule
// (settlingRules, #3701). The row lock is the first lock an ingest takes
// after its receipt and its instance-cap locks (lockInstanceCaps, which only
// a landing takes), so it never waits on a rule while holding a series or
// health lock. A severity
// level write (UpdateSeverityLevel) enters the same order at its top: the
// rules naming the level FOR UPDATE, then the level's row, then health.
//
// Above the rule rows sit the rows a binding's reach turns on (#3252): a
// product binding's write takes its product's row FOR UPDATE, a component
// binding's write its component's row FOR NO KEY UPDATE, and a component's
// product change its own row (FOR NO KEY UPDATE) then its old and new
// products' rows FOR SHARE, each before any rule row, so a move and a
// binding write on the same product or component serialize and neither
// rebinds by bindings the other is changing. Nothing takes a product row
// after a rule row: an ingest and a rule write take none, and an ingest's
// key share on a component passes a no-key-update lock.
//
// Above everything sits a variable's name lock (#3255, rule_variables.go): a
// variable write takes it, then its owner's row FOR KEY SHARE, then its own
// row, then the rules reading the name FOR UPDATE in id order, then the
// series and health locks its prime takes, and marks systems due last; an
// owner's delete takes its variables' names, then its row; a rule or binding
// write whose criteria read a variable takes the name's lock before any
// point or rule row; and a move (a component, system or location, or a
// membership) holds its moved rows before the rules it re-evaluates. No sample
// write takes a name lock or a variable row, so a variable write never holds
// one while waiting on a rule a batch holds that waits on it.
//
// In a landing batch the rules were read and locked once, for every lane,
// before any lane wrote (lockGroups), so a lane judges by those rows rather
// than reading them again (#1928).
func (p *PG) newRuleEvaluator(ctx context.Context, tx pgx.Tx, keys []string) (*ruleEvaluator, error) {
	byKey, held := map[string][]EventRule(nil), false
	if b, ok := tx.(*batchTx); ok {
		byKey, held = b.heldRules(keys)
	}
	if !held {
		var err error
		if byKey, err = loadEventRules(ctx, tx, keys); err != nil {
			return nil, err
		}
	}
	if len(byKey) == 0 {
		return nil, nil
	}
	now, err := dbNow(ctx, tx)
	if err != nil {
		return nil, err
	}
	e := newRuleMatcher(p, byKey)
	e.now = now
	return e, nil
}

// loadEventRules reads the enabled event rules reading keys FOR SHARE, in id
// order (newRuleEvaluator says why the lock), by sample key.
func loadEventRules(ctx context.Context, tx pgx.Tx, keys []string) (map[string][]EventRule, error) {
	rows, err := tx.Query(ctx, `select `+eventRuleCols+` from component_event_rule where enabled and sample_key = any($1)
		order by id for share`, keys)
	if err != nil {
		return nil, fmt.Errorf("storage: load event rules: %w", err)
	}
	defer rows.Close()
	byKey := map[string][]EventRule{}
	for rows.Next() {
		r, err := scanEventRule(rows)
		if err != nil {
			return nil, err
		}
		byKey[r.SampleKey] = append(byKey[r.SampleKey], r)
	}
	return byKey, rows.Err()
}

// newRuleMatcher is an evaluator's binding and selector machinery, usable on
// its own to ask which components a rule is bound to.
func newRuleMatcher(p *PG, byKey map[string][]EventRule) *ruleEvaluator {
	return &ruleEvaluator{p: p, byKey: byKey, owner: map[string]*ruleOwner{},
		judged: map[string]bool{}}
}

func (e *ruleEvaluator) ownerFacts(ctx context.Context, tx pgx.Tx, componentID string) (*ruleOwner, error) {
	if o, ok := e.owner[componentID]; ok {
		return o, nil
	}
	o := &ruleOwner{comp: Component{ID: componentID}}
	var bound []byte
	if err := tx.QueryRow(ctx, `select c.name, coalesce(ct.name, ''), `+networkPortsSQL("c.id")+`,
			`+componentBindingsSQL("c.id", "")+` from component c
		left join product p on p.id = c.product_id left join component_type ct on ct.id = p.component_type_id
		where c.id = $1::uuid`, componentID).Scan(&o.comp.Name, &o.typeName, &o.ports, &bound); err != nil {
		return nil, fmt.Errorf("storage: rule owner %s: %w", componentID, err)
	}
	var err error
	if o.bindings, err = decodeBindings(bound); err != nil {
		return nil, err
	}
	e.owner[componentID] = o
	return o, nil
}

// bound is an event rule as it applies to a sample of instance on a
// component: the copy its bindings make (effectiveRule), and whether it
// evaluates there at all. A component bound at more than one level holds one
// evaluation, so one alarm (#3252).
func (e *ruleEvaluator) bound(r EventRule, o *ruleOwner, instance string) (EventRule, bool) {
	return effectiveRule(r, levelsFor(o.bindings, r, instance))
}

// ruleDedupKey is what a rule's alarm is about on its owner: the
// rule, by its uuid, and the sample's instance when it has one, so a
// per-endpoint input holds one alarm per endpoint (ruling 5 on #819). The
// uuid, not the name, so a rename (#977) leaves every open alarm attached:
// the key is a reference inside the platform, and those hold the id
// (ADR-0062).
//
// The "rule:" prefix keeps a rule's dedup keys out of the namespace a hand
// raise uses (whose key defaults to its message), so an operator's alarm
// never collides with, or is cleared by, a rule's.
func ruleDedupKey(ruleID, instance string) string {
	if instance == "" {
		return "rule:" + ruleID
	}
	return "rule:" + ruleID + ":" + instance
}

// ruleKeyInstance is the instance a rule alarm's dedup key names: the suffix
// after its rule segment, "" when it has none. The rule segment is the uuid
// this binary writes, or the name an older replica still writes during a
// rolling upgrade (rule:<name>[:<instance>]); neither holds a colon, so the
// instance (which may) is everything after the first colon past "rule:".
// A rule's alarm is found by raised_by_rule_id plus this instance, whatever
// key wrote it (#977); a new raise always writes the uuid key.
func ruleKeyInstance(key string) string {
	rest := strings.TrimPrefix(key, "rule:")
	if i := strings.IndexByte(rest, ':'); i >= 0 {
		return rest[i+1:]
	}
	return ""
}

// ruleKeyInstanceSQL is ruleKeyInstance in SQL, over a dedup key column.
func ruleKeyInstanceSQL(col string) string {
	return fmt.Sprintf(`(case when strpos(substr(%[1]s, 6), ':') = 0 then ''
		else substr(substr(%[1]s, 6), strpos(substr(%[1]s, 6), ':') + 1) end)`, col)
}

// ruleAlarmOn is the predicate matching a rule's alarm on an instance, over
// an alarm aliased a: the rule's own (raised_by_rule_id) in the rule key
// namespace, its key naming that instance under either rule segment.
func ruleAlarmOn(ruleID, instance string) string {
	return `a.raised_by_rule_id = ` + ruleID + ` and a.dedup_key like 'rule:%' and ` + ruleKeyInstanceSQL("a.dedup_key") + ` = ` + instance
}

// clearRuleAlarmTx resolves the alarm a rule holds open on a component and
// instance, whatever key wrote it (the uuid key, or an older replica's
// name key), and returns its id ("" when none was open). Should both be open
// (an older replica raised beside this one), both resolve, and the uuid
// key's id is returned.
func (p *PG) clearRuleAlarmTx(ctx context.Context, tx pgx.Tx, actorID string, r EventRule, comp *Component, instance string, cause clearCause) (string, error) {
	rows, err := tx.Query(ctx, `select a.dedup_key from alarm a where a.component_id = $1::uuid and a.cleared_at is null and `+
		ruleAlarmOn("$2::uuid", "$3")+` order by (a.dedup_key = $4) desc, a.raised_at`, comp.ID, r.ID, instance, ruleDedupKey(r.ID, instance))
	if err != nil {
		return "", fmt.Errorf("storage: rule %s open alarm on %s: %w", r.Name, comp.Name, err)
	}
	var keys []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			rows.Close()
			return "", err
		}
		keys = append(keys, k)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return "", err
	}
	id := r.ID
	first := ""
	for _, k := range keys {
		alarmID, err := p.clearAlarmByDedupTx(ctx, tx, actorID, comp, k, &id, cause)
		if err != nil {
			return "", err
		}
		if first == "" {
			first = alarmID
		}
	}
	return first, nil
}

// ruleMessage is the alarm's message: the rule's message, else its label,
// else its name.
func ruleMessage(r EventRule) string {
	switch {
	case r.Message != "":
		return r.Message
	case r.Label != "":
		return r.Label
	}
	return r.Name
}

// observe judges one landed sample, under a savepoint: a rule that fails
// (a deadlock, a recompute fault) is logged and rolled back to the savepoint,
// and the sample itself still lands. An ingest is never refused for a rule's
// sake.
func (e *ruleEvaluator) observe(ctx context.Context, tx pgx.Tx, lane rules.Lane, ownerKind, ownerID, key, instance, source, managedBy string, ts time.Time, value any) error {
	// Event rules judge component-owned samples only; a system-owned sample
	// (a system calc rule's output, #997) is not judged until #1002.
	if e == nil || ownerKind != "component" || len(e.byKey[key]) == 0 {
		return nil
	}
	ctx, done := beginEval(ctx, EvalComponentEvent)
	defer done()
	sp, err := tx.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: rule savepoint: %w", err)
	}
	judged, err := e.evaluateOrFault(ctx, sp, lane, ownerID, key, instance, source, managedBy, ts, value)
	if err != nil {
		_ = sp.Rollback(ctx)
		slog.Warn("event rule evaluation failed; the sample landed, the rule will be evaluated again by the next sweep", "facility", "rules",
			"component", ownerID, "key", key, "instance", instance, "error", err.Error())
		e.p.evaluateFailed.Add(1)
		// The mark is written here, on tx, after the rollback: inside the
		// savepoint it would be rolled back with the evaluation it stands for.
		e.markForReevaluate(ctx, tx, lane, ownerID, key, instance, source, ts, value)
		return nil
	}
	if err := sp.Commit(ctx); err != nil {
		return err
	}
	for _, id := range judged {
		e.judged[id] = true
	}
	return nil
}

// evaluateFault, when set, is asked before each evaluation and fails it with the
// error it returns: a test's way to make an evaluation fail the way a deadlock
// would. Nil in production.
var evaluateFault atomic.Pointer[func(key, instance string) error]

func (e *ruleEvaluator) evaluateOrFault(ctx context.Context, tx pgx.Tx, lane rules.Lane, ownerID, key, instance, source, managedBy string, ts time.Time, value any) ([]string, error) {
	return e.judge(ctx, tx, lane, ownerID, key, instance, source, managedBy, ts, value)
}

// markForReevaluate leaves, for each rule the failed evaluation would have
// stepped, a pending streak on the series holding the action the sample
// decides, so the sweep (dueStreaks) acts on it once due and
// streakStillHolds confirms it against the series' newest sample: a failed
// evaluation is retried, not dropped, even when no later sample arrives. It is
// the reconcile path's drift read made durable per series; it adds no table.
//
// It runs on the batch's transaction, not the evaluation's savepoint, because a
// failed savepoint is rolled back whole and a mark written inside it would go
// with it. It runs under a savepoint of its own so a failure here (the same
// deadlock again) costs the mark and never the batch; the sample has landed
// either way and the loss is logged and counted (RuleEvaluationFailures).
func (e *ruleEvaluator) markForReevaluate(ctx context.Context, tx pgx.Tx, lane rules.Lane, ownerID, key, instance, source string, ts time.Time, value any) {
	lost := func(err error) {
		e.p.markFailed.Add(1)
		slog.Error("event rule evaluation failed and could not be marked for a retry", "facility", "rules", "component", ownerID, "key", key, "instance", instance, "error", err.Error())
	}
	sp, err := tx.Begin(ctx)
	if err != nil {
		lost(err)
		return
	}
	if err := e.mark(ctx, sp, ownerID, key, instance, source, ts, value); err != nil {
		_ = sp.Rollback(ctx)
		lost(err)
		return
	}
	if err := sp.Commit(ctx); err != nil {
		lost(err)
	}
}

func (e *ruleEvaluator) mark(ctx context.Context, tx pgx.Tx, ownerID, key, instance, source string, ts time.Time, value any) error {
	o, err := e.ownerFacts(ctx, tx, ownerID)
	if err != nil {
		return err
	}
	for _, rule := range e.byKey[key] {
		r, on := e.bound(rule, o, instance)
		if !on {
			continue
		}
		// What the retry will read is the value set by hand, when one stands.
		read, from := value, source
		if r.SampleLane == rules.LaneProperty && instance == "" {
			v, set, err := e.handSet(ctx, tx, r.ID, ownerID, key)
			if err != nil {
				return err
			}
			if set {
				read, from = v.value, ""
			}
		}
		history, err := e.p.ruleHistory(ctx, tx, r, o, instance)
		if err != nil {
			return err
		}
		if history.waits {
			continue
		}
		action, ok := e.p.decide(r, o, instance, from, read, history)
		if !ok || action == rules.Hold {
			continue
		}
		if err := lockAdvisory(ctx, tx, ruleSeriesLockKey(r.ID, ownerID, instance)); err != nil {
			return err
		}
		prev, err := loadStreak(ctx, tx, r.ID, ownerID, instance)
		if err != nil {
			return err
		}
		if prev.Pending == action {
			continue
		}
		if err := saveStreak(ctx, tx, r.ID, ownerID, instance, rules.Streak{Pending: action, Since: ts}); err != nil {
			return err
		}
	}
	return nil
}

// stampJudged records, once per batch, that the batch judged a sample by
// each rule it did (#929): one statement, the last the batch runs before it
// commits, the coalesced live stamp (liveStamp, #943). A rule stamped within
// liveStampEvery is left alone, and a row another batch is stamping right now
// is skipped rather than waited on, so batches never queue on a rule's stamp;
// only a rule's very first stamp inserts its row. The stamp is the
// transaction's now(), the same instant as e.now. Every lock a batch holds is
// already taken by then, and a stamp row takes no other lock after it, so it
// adds no edge to the lock order newRuleEvaluator documents.
func (e *ruleEvaluator) stampJudged(ctx context.Context, tx pgx.Tx) error {
	if e == nil || len(e.judged) == 0 {
		return nil
	}
	ids := make([]string, 0, len(e.judged))
	for id := range e.judged {
		ids = append(ids, id)
	}
	if err := ruleLive.stamp(ctx, tx, ids, liveStampEvery); err != nil {
		return fmt.Errorf("storage: stamp rules judged: %w", err)
	}
	return nil
}

// judge is observe's work. Only a component owns an alarm today. A sample
// older than its series' newest is history and decides nothing: a late or
// redelivered down after an up must not reopen an alarm nothing will
// clear. Its series is its observer's (ADR-2877): another observer of the
// instance writing newer is not this one's history. A sample a rule cannot
// evaluate (the wrong type) is logged and breaks any streak it held, since
// nothing it says can continue one.
//
// It returns the ids of the rules that judged the sample.
func (e *ruleEvaluator) judge(ctx context.Context, tx pgx.Tx, lane rules.Lane, ownerID, key, instance, source, managedBy string, ts time.Time, value any) ([]string, error) {
	if f := evaluateFault.Load(); f != nil {
		if err := (*f)(key, instance); err != nil {
			return nil, err
		}
	}
	// The tick's batch has checked every sample it evaluates against the newest
	// in one statement (newestKnown), so it asks no more per sample.
	if !e.newestKnown {
		newer := `select exists (select 1 from property s join property_type_in_effect() t on t.id = s.property_type_id
		where s.component_id = $1::uuid and t.name = $2 and s.instance = $3 and s.source = $5 and s.ts > $4)`
		if lane == rules.LaneMetric {
			// The metric lane's samples are its hot tier: a command's intended
			// row (the declared tier) is not an observation and evaluates nothing
			// (#1275).
			// Newest is the series read's current value (ADR-1530), so a
			// series whose newest day is folded still knows its newest sample.
			if e.days == "" {
				days, err := e.p.metricLane(ctx, tx)
				if err != nil {
					return nil, err
				}
				e.days = days
			}
			newer = `select exists (select 1 from metric_series s join metric_type_in_effect() t on t.id = s.metric_type_id
			cross join lateral (` + metricNewestSQL("s.id", e.days) + `) n
			where s.owner_id = $1::uuid and s.owner_kind = 'component' and t.name = $2 and s.instance = $3 and s.source = $5 and n.ts > $4)`
		}
		var stale bool
		if err := tx.QueryRow(ctx, newer, ownerID, key, instance, ts, source).Scan(&stale); err != nil {
			return nil, fmt.Errorf("storage: rule newest check: %w", err)
		}
		if stale {
			return nil, nil
		}
	}
	o, err := e.ownerFacts(ctx, tx, ownerID)
	if err != nil {
		return nil, err
	}
	var judged []string
	lostOn := seriesMark{lane: lane, component: ownerID, key: key, instance: instance, source: source}
	handRead := lane != rules.LaneProperty || instance != ""
	for _, rule := range e.byKey[key] {
		r, on := e.bound(rule, o, instance)
		if !on {
			continue
		}
		// A value set by hand is what the rule reads, whatever was just
		// reported (#4549). It is read under the series lock, which a set or a
		// clear holds from its evaluation to its commit.
		if !handRead {
			handRead = true
			v, set, err := e.handSet(ctx, tx, r.ID, ownerID, key)
			if err != nil {
				return nil, err
			}
			if set {
				value, source, managedBy = v.value, "", ""
			}
		}
		evalRuleCountedOn(ctx, rule.ID, key)
		history, err := e.p.ruleHistory(ctx, tx, r, o, instance)
		if err != nil {
			return nil, err
		}
		if history.waits {
			e.waited = true
			continue
		}
		if gone := e.lost[lostOn]; len(gone) > 0 {
			closed, err := e.p.closeOnLostPorts(ctx, tx, r, o, instance, gone, history)
			if err != nil {
				return nil, err
			}
			if closed {
				judged = append(judged, r.ID)
				continue
			}
		}
		action, ok := e.p.decide(r, o, instance, source, value, history)
		if ok {
			judged = append(judged, r.ID)
		}
		// The instance's other observers are read only when this one's
		// clear would act on what they may still report: a firing in force
		// or a fire streak pending.
		others := func() (rules.Action, []string, error) {
			obs, err := e.p.newestSamples(ctx, tx, lane, key, ownerID, instance)
			if err != nil {
				return rules.Hold, nil, err
			}
			var rest []observerValue
			for _, s := range obs {
				// The sample's own observer: the same endpoint name on another
				// managing component is another observer (#3633).
				if s.observer != sourceKeyOf(source) || s.managedBy != managedBy {
					rest = append(rest, observerValue{s.source, s.value, s.managedBy})
				}
			}
			a, decided, _, holders := e.p.decideObservers(r, o, instance, rest, history)
			if !decided {
				return rules.Clear, nil, nil
			}
			return a, holders, nil
		}
		s := sampled(value)
		if ok {
			// A sample the rule could not evaluate moves no one's place in
			// the firing's managing components.
			s.by = managedBy
		}
		if err := e.p.stepRule(ctx, tx, r, &o.comp, instance, action, e.now, s, others); err != nil {
			return nil, err
		}
	}
	return judged, nil
}

// stepRule advances a rule's streak on one component and instance by a
// decision received at now (the server's clock) and applies whatever takes
// effect (#920). An action already in force (a fire while
// already firing, a clear with none) has nothing to wait for and breaks
// any contrary streak. In force is the rule's own firing row (#949), for
// every rule, whether or not it raises an alarm.
//
// It holds the series' rule lock for the rest of the transaction before it
// reads the firing or the streak, so it serializes with the sweep and
// any other writer of the same series: a reader never decides from a
// firing a concurrent fire or clear is about to change. The caller already
// holds the rule's row (newRuleEvaluator's FOR SHARE, or a rule write's FOR
// UPDATE), per the lock order newRuleEvaluator documents.
//
// others, when set, is the decision of the instance's other observers
// (ADR-2877): action is one observer's, so a clear that would end a firing
// or break a fire streak first asks whether another observer still fires
// (or holds), and the worse of the two acts. Nil when action already
// reduces every observer (decideObservers).
func (p *PG) stepRule(ctx context.Context, tx pgx.Tx, r EventRule, comp *Component, instance string, action rules.Action, now time.Time, s transitionSample, others func() (rules.Action, []string, error)) error {
	lock := ruleSeriesLockKey(r.ID, comp.ID, instance)
	if w := streakWritesFrom(ctx); w == nil || !w.locked[lock] {
		if err := lockRuleSeries(ctx, tx, r.ID, comp.ID, instance); err != nil {
			return err
		}
	}
	held, err := firingRead(ctx, tx, r, comp.ID, instance)
	if err != nil {
		return err
	}
	inForce := held.inForce
	prev, err := loadStreak(ctx, tx, r.ID, comp.ID, instance)
	if err != nil {
		return err
	}
	// The sample's own decision, before the other observers' are asked: the
	// set of managing components the firing names moves by it (nextManagers).
	own := action
	if action == rules.Clear && others != nil && (inForce || prev.Pending == rules.Fire) {
		rest, holders, err := others()
		if err != nil {
			return err
		}
		if actionRank(rest) > actionRank(action) {
			action = rest
		}
		// The other observers' answer is the whole answer: the sample's own
		// clears, so the set is theirs.
		s.holders, s.full = holders, true
	}
	action = unlessInForce(action, inForce)
	next, effect := rules.Step(prev, action, now, r.FireSustain, r.ClearSustain)
	if effect == rules.Fire {
		// A planned disruption holds a due fire back: the streak waits
		// (heldByPlannedDisruption).
		held, err := heldByPlannedDisruption(ctx, tx, r, comp.ID, instance, now)
		if err != nil {
			return err
		}
		if held {
			next, effect = rules.Continued(prev, action, now), rules.Hold
		}
	}
	stepRecorded(ctx, next)
	if next.Pending != prev.Pending || !next.Since.Equal(prev.Since) {
		if err := saveStreak(ctx, tx, r.ID, comp.ID, instance, next); err != nil {
			return err
		}
	}
	if effect == rules.Fire {
		// The firing opens naming the managing components whose values fire the rule.
		s.managers = nextManagers(nil, own, s)
	}
	if effect != rules.Hold {
		// The firing moves with the effect: what the batch read of it is
		// read again, should another source of the instance evaluate after.
		if transitionsFrom(ctx) != nil {
			// A buffered transition is not in the database yet: the batch's
			// own view of the series' firing moves with it.
			streakWritesFrom(ctx).setFiring(r.ID, comp.ID, instance, firingState{inForce: effect == rules.Fire, row: effect == rules.Fire, managers: s.managers})
		} else {
			streakWritesFrom(ctx).forgetFiring(r.ID, comp.ID, instance)
		}
	} else if held.row {
		// The firing holds: its observers move with the sample, and the row
		// is written only when they did (#3633).
		if next := nextManagers(held.managers, own, s); !slices.Equal(next, held.managers) {
			streakWritesFrom(ctx).setFiring(r.ID, comp.ID, instance, firingState{inForce: true, row: true, managers: next})
			if err := p.setFiringManagers(ctx, tx, r, comp, instance, next); err != nil {
				return err
			}
		}
	}
	return p.applyRule(ctx, tx, r, comp, instance, effect, s)
}

// nextManagers is the set of managing components a firing names after a
// step (#3633). A step that read every observer (full) names those whose
// values fire the rule. One that read only the sample being judged moves the
// set by it: its observer joins when the sample fires the rule and leaves when
// it does not, and every other observer stays as it was, for its own samples
// to move. A sample the owner reported itself has no observer and moves
// nothing.
func nextManagers(stored []string, own rules.Action, s transitionSample) []string {
	if s.full {
		return s.holders
	}
	if own == rules.Fire {
		return addManager(stored, s.by)
	}
	return dropManager(stored, s.by)
}

// firingState is what a rule holds on one series: in force when it has a
// firing row or an open alarm of the rule's, row when it has the firing row,
// and the managing components that row names.
type firingState struct {
	inForce, row bool
	managers     []string
}

// firingRead is firingHeld, from what the tick's batch read of it when it
// has read it.
func firingRead(ctx context.Context, tx pgx.Tx, r EventRule, componentID, instance string) (firingState, error) {
	if w := streakWritesFrom(ctx); w != nil {
		if v, ok := w.firing[streakWriteKey{streakComponent, r.ID, componentID, instance}]; ok {
			return v, nil
		}
	}
	return firingHeld(ctx, tx, r, componentID, instance)
}

// ruleSeriesLockKey is the advisory-lock key one rule's series on one
// component and instance serializes on: every path that reads its
// firing or streak and then acts (an ingest, the sweep, a rule write's prime)
// takes it first. Keyed by ids, the only keys guaranteed unique.
func ruleSeriesLockKey(ruleID, componentID, instance string) string {
	return "event_rule/" + ruleID + "/" + componentID + "/" + instance
}

// firingInForce reports whether a rule is firing on a
// component and instance: its firing row, or an alarm the rule holds open
// on the series with no row behind it (one an older binary raised during a
// rolling upgrade). Counting that alarm as in force means a further fire
// neither adopts it nor writes an event, and a recovery ends it through
// endFiring, which resolves it; the alarm is never stranded.
func firingInForce(ctx context.Context, tx pgx.Tx, r EventRule, componentID, instance string) (bool, error) {
	st, err := firingHeld(ctx, tx, r, componentID, instance)
	return st.inForce, err
}

// firingHeld is firingInForce with the firing row's managing components (#3633), in the
// one statement.
func firingHeld(ctx context.Context, tx pgx.Tx, r EventRule, componentID, instance string) (firingState, error) {
	var st firingState
	var managers []string
	var row bool
	if err := tx.QueryRow(ctx, `select f.rule_id is not null, coalesce(f.upstream_component_ids::text[], '{}'),
			f.rule_id is not null or exists (select 1 from alarm a where a.component_id = $2::uuid and a.cleared_at is null
				and `+ruleAlarmOn("$1::uuid", "$3")+`)
		from (select 1) one left join component_event_rule_firing f on f.rule_id = $1::uuid and f.component_id = $2::uuid and f.instance = $3`,
		r.ID, componentID, instance).Scan(&row, &managers, &st.inForce); err != nil {
		return firingState{}, fmt.Errorf("storage: rule %s firing: %w", r.Name, err)
	}
	st.row, st.managers = row, managers
	return st, nil
}

// unlessInForce turns an action already in force (a fire already
// firing, a clear with none) into a hold.
func unlessInForce(action rules.Action, inForce bool) rules.Action {
	if (action == rules.Fire && inForce) || (action == rules.Clear && !inForce) {
		return rules.Hold
	}
	return action
}

// seriesSample is the newest sample of one component's series: one
// observer's (source) of one instance.
type seriesSample struct {
	component, instance, source string
	// observer is the source as two rows of one observer compare it
	// (sourceKeySQL): a fanned row's endpoint, whatever its managing component was
	// called when it was written.
	observer string
	value    any
	// managedBy is the managing component that reported the sample (its
	// id), "" for one the owner reported itself (#3633).
	managedBy string
}

// sourceKeyOf is sourceKeySQL for a sample being judged: a fanned
// sample's source is <component>/<endpoint>, compared by its endpoint.
func sourceKeyOf(source string) string {
	if i := strings.LastIndexByte(source, '/'); i >= 0 {
		return source[i+1:]
	}
	return source
}

// instanceSamples groups the newest samples of each (component, instance)
// in their order, each group one instance's observers.
func instanceSamples(series []seriesSample) [][]seriesSample {
	var out [][]seriesSample
	at := map[[2]string]int{}
	for _, s := range series {
		k := [2]string{s.component, s.instance}
		i, ok := at[k]
		if !ok {
			i = len(out)
			at[k] = i
			out = append(out, nil)
		}
		out[i] = append(out[i], s)
	}
	return out
}

// observerValues is one instance's samples as decideObservers takes them.
func observerValues(series []seriesSample) []observerValue {
	out := make([]observerValue, len(series))
	for i, s := range series {
		out[i] = observerValue{s.source, s.value, s.managedBy}
	}
	return out
}

// laneTables names a lane's sample table, its type catalog, and the
// expression its value reads as.
func laneTables(lane rules.Lane) (table, typeTable, value string) {
	if lane == rules.LaneMetric {
		return "metric", "metric_type", "s.value"
	}
	return "property", "property_type", `s.value #>> '{}'`
}

// seriesNewestSQL reads one instance's newest sample of each of its live
// observers on a lane, as one jsonb array of [source, value] pairs (empty
// when it has none): the component, type id and instance are SQL expressions
// (parameters, or a lateral's columns). An instance's observers are its
// series by source (ADR-2877), so a rule reduces across them
// (decideObservers) rather than taking whichever observer wrote last. An
// observed series is counted while its observer is live (observerLiveSQL:
// an endpoint since deleted, or whose driver no longer emits the key, no
// longer speaks for the instance); a probe key's observer is the endpoint
// its instance names, so its source is not judged. Each observer's newest is an index probe,
// never a scan of the key's history (TestSeriesNewestIsAnIndexProbe): on the
// metric lane each series' own probe; on the property lane each source a
// step of a walk of property_source_series_idx and a probe of its own, and
// a newest row that is not observed (a calculated key's, or an endpoint's
// pin) one probe of property_series_idx. A command's intended value is never
// read as truth. days is the metric lane's days (metricLane), which the series read's
// block fallback needs.
func seriesNewestSQL(lane rules.Lane, component, typeID, instance, days string) string {
	if lane == rules.LaneProperty {
		// A value set by hand is the series' one observer (#4549).
		return `select case when h.value is not null then ` + handObserversSQL + ` else s.value end as value
			from (` + reportedNewestSQL(lane, component, typeID, instance, days) + `) s
			left join lateral (` + handSetSQL("component_id", component, typeID) + `) h on ` + instance + ` = ''`
	}
	return reportedNewestSQL(lane, component, typeID, instance, days)
}

// handObserversSQL is the value set by hand, h, as seriesNewestSQL's array.
const handObserversSQL = `jsonb_build_array(jsonb_build_array(h.source, h.value #>> '{}', h.source, null))`

// reportedNewestSQL is seriesNewestSQL of what was reported or calculated.
func reportedNewestSQL(lane rules.Lane, component, typeID, instance, days string) string {
	transports, native := textArrayLiteral(transportNames()), textArrayLiteral(nativeKeys())
	if lane == rules.LaneMetric {
		key := `(select k.name from metric_type k where k.id = ` + typeID + `)`
		return fmt.Sprintf(`select coalesce(jsonb_agg(jsonb_build_array(o.source, o.value, o.observer, o.upstream_component_id) order by o.observer), '[]'::jsonb) as value from (
			select distinct on (%[6]s, s.upstream_component_id) s.source, n.value, %[6]s as observer, s.upstream_component_id
			from metric_series s cross join lateral (%[4]s) n
			where s.owner_id = %[1]s and s.owner_kind = 'component' and s.metric_type_id = %[2]s and s.instance = %[3]s
			  and (s.provenance <> 'observed' or %[7]s = any(%[8]s) or %[5]s) and %[9]s
			order by %[6]s, s.upstream_component_id, n.ts desc, n.id desc) o`, component, typeID, instance, metricNewestSQL("s.id", days),
			observerLiveSQL("s.instance", "s.source", "s.upstream_component_id", "s.record_id", "n.ts", "'component'", component, transports, key, native),
			sourceKeySQL("s.source", "s.upstream_component_id"), key, native, notOverSQL("s.upstream_component_id", "s.owner_id", "s.metric_type_id", "n.ts"))
	}
	key := `(select k.name from property_type k where k.id = ` + typeID + `)`
	return observerWalkSQL(component, typeID, instance) + fmt.Sprintf(`
		select coalesce(jsonb_agg(jsonb_build_array(o.source, o.value, o.observer, o.upstream_component_id) order by o.observer), '[]'::jsonb) as value from (
			(select distinct on (b.observer, b.upstream_component_id) b.source, b.value, b.observer, b.upstream_component_id from (
				select n.source, n.value, n.ts, n.id, %[5]s as observer, n.upstream_component_id
				from src cross join lateral (%[6]s) n
				where %[3]s = any(%[4]s) or %[2]s) b
			order by b.observer, b.upstream_component_id, b.ts desc, b.id desc)
			union all
			%[1]s) o`, unobservedNewestSQL(component, typeID, instance),
		observerLiveSQL(instance, "n.source", "n.upstream_component_id", "n.record_id", "n.ts", "'component'", component, transports, key, native), key, native,
		sourceKeySQL("n.source", "n.upstream_component_id"),
		newestObservedSQL("component_id", component, typeID, instance, "src.source", "value #>> '{}'"))
}

// observerWalkSQL is the head of a property series' read: src, each source that
// observed it.
func observerWalkSQL(component, typeID, instance string) string {
	return fmt.Sprintf(`with recursive src(source) as (
			(select x.source from property x
				where x.component_id = %[1]s and x.property_type_id = %[2]s and x.provenance = 'observed' and x.instance = %[3]s
				order by x.source limit 1)
			union all
			select nx.source from src cross join lateral (select x.source from property x
				where x.component_id = %[1]s and x.property_type_id = %[2]s and x.provenance = 'observed' and x.instance = %[3]s
				  and x.source > src.source
				order by x.source limit 1) nx)`, component, typeID, instance)
}

// unobservedNewestSQL is a property series' newest row when that is not an
// observed one. It passes over a value set by hand, which the caller reads
// first, and a command's intended value, which is never read as truth.
func unobservedNewestSQL(component, typeID, instance string) string {
	return fmt.Sprintf(`select t.source, t.value, t.source as observer, null::uuid as upstream_component_id from (select x.source, x.value #>> '{}' as value, x.provenance, x.ts from property x
				where x.component_id = %[1]s and x.property_type_id = %[2]s and x.instance = %[3]s
				  and x.provenance <> 'intended' and not (x.provenance = 'declared' and x.instance = '')
				order by x.ts desc, x.id desc limit 1) t
			where t.provenance <> 'observed' and %[4]s`, component, typeID, instance, notOverSQL("null::uuid", component, typeID, "t.ts"))
}

// propertyNewestSQL is seriesNewestSQL on the property lane for one series
// ($1 component, $2 type id, $3 instance), told from each source's newest row
// alone, with whether that was not enough. A source's newest row whose link
// stands is the newest there is of it. One that came through an ended link may
// hide what another record of the service still reports, which takes
// seriesNewestSQL to find. That is rare, and its size costs a millisecond to plan
// each time it is asked, on the path every evaluation takes.
func propertyNewestSQL() string {
	return `select case when h.value is not null then ` + handObserversSQL + ` else s.value end, h.value is null and s.short
		from (` + reportedPropertyNewestSQL() + `) s(value, short)
		left join lateral (` + handSetSQL("component_id", "$1::uuid", "$2::uuid") + `) h on $3 = ''`
}

// reportedPropertyNewestSQL is propertyNewestSQL of what was reported or
// calculated.
func reportedPropertyNewestSQL() string {
	const component, typeID, instance, key = "$1::uuid", "$2::uuid", "$3", `(select k.name from property_type k where k.id = $2::uuid)`
	transports, native := textArrayLiteral(transportNames()), textArrayLiteral(nativeKeys())
	return observerWalkSQL(component, typeID, instance) + fmt.Sprintf(`, b as materialized (
			select n.source, n.value, n.ts, n.id, %[4]s as observer, n.upstream_component_id, n.record_id, (%[2]s = any(%[3]s) or %[1]s) as live
			from src cross join lateral (select x.source, x.value #>> '{}' as value, x.upstream_component_id, x.record_id, x.ts, x.id from property x
				where x.component_id = $1::uuid and x.property_type_id = $2::uuid and x.provenance = 'observed' and x.instance = $3 and x.source = src.source
				order by x.ts desc, x.id desc limit 1) n)
		select coalesce(jsonb_agg(jsonb_build_array(o.source, o.value, o.observer, o.upstream_component_id) order by o.observer), '[]'::jsonb),
			coalesce((select bool_or(not b.live and b.record_id is not null) from b), false)
		from ((select distinct on (b.observer, b.upstream_component_id) b.source, b.value, b.observer, b.upstream_component_id from b
				where b.live order by b.observer, b.upstream_component_id, b.ts desc, b.id desc)
			union all
			%[5]s) o`,
		observerLiveSQL(instance, "n.source", "n.upstream_component_id", "n.record_id", "n.ts", "'component'", component, transports, key, native), key, native,
		sourceKeySQL("n.source", "n.upstream_component_id"), unobservedNewestSQL(component, typeID, instance))
}

// textArrayLiteral is a list of names as a SQL text array literal, for a
// statement whose parameters are already spoken for. The names are the
// platform's own (transport names, probe keys), never an operator's.
func textArrayLiteral(names []string) string {
	quoted := make([]string, len(names))
	for i, n := range names {
		quoted[i] = "'" + strings.ReplaceAll(n, "'", "''") + "'"
	}
	return "array[" + strings.Join(quoted, ", ") + "]::text[]"
}

// decodeObservers reads seriesNewestSQL's array into one instance's samples.
func decodeObservers(component, instance string, raw []byte) ([]seriesSample, error) {
	var triples [][4]any
	if err := json.Unmarshal(raw, &triples); err != nil {
		return nil, fmt.Errorf("storage: decode an instance's observers: %w", err)
	}
	out := make([]seriesSample, 0, len(triples))
	for _, tr := range triples {
		src, _ := tr[0].(string)
		obs, _ := tr[2].(string)
		by, _ := tr[3].(string)
		out = append(out, seriesSample{component: component, instance: instance, source: src, observer: obs, value: tr[1], managedBy: by})
	}
	return out, nil
}

// newestSamples reads the newest sample (by its timestamp, the series'
// order) of every component series of a key on a lane, one per instance and
// observer, or of each live observer of one instance when componentID is
// set.
func (p *PG) newestSamples(ctx context.Context, tx pgx.Tx, lane rules.Lane, key, componentID, instance string) ([]seriesSample, error) {
	days, err := p.laneDays(ctx, tx, lane)
	if err != nil {
		return nil, err
	}
	if componentID != "" {
		return newestOfSeries(ctx, tx, lane, key, componentID, instance, days)
	}
	return newestSamplesOn(ctx, tx, lane, key, "", days)
}

// newestSamplesOfComponent reads the newest sample of every series of a key
// one component holds on a lane, one per instance and observer (#2475): what
// a rule that has just come to select the component judges it by.
func (p *PG) newestSamplesOfComponent(ctx context.Context, tx pgx.Tx, lane rules.Lane, key, componentID string) ([]seriesSample, error) {
	days, err := p.laneDays(ctx, tx, lane)
	if err != nil {
		return nil, err
	}
	return newestSamplesOn(ctx, tx, lane, key, componentID, days)
}

// laneDays is the metric lane's days (metricLane), "" on the property lane.
func (p *PG) laneDays(ctx context.Context, tx pgx.Tx, lane rules.Lane) (string, error) {
	if lane != rules.LaneMetric {
		return "", nil
	}
	return p.metricLane(ctx, tx)
}

// newestSamplesOn reads the newest sample of every component series of a
// key on a lane, one per instance and observer (source, ADR-2877), in
// (component, instance) order, of one component's series when componentID
// is set ("" for every component).
func newestSamplesOn(ctx context.Context, tx pgx.Tx, lane rules.Lane, key, componentID, days string) ([]seriesSample, error) {
	table, typeTable, value := laneTables(lane)
	transports, native := textArrayLiteral(transportNames()), textArrayLiteral(nativeKeys())
	observer := sourceKeySQL("s.source", "s.upstream_component_id")
	// Only a live observer's newest counts, as seriesNewestSQL counts it
	// (a probe key's observer is its instance's endpoint).
	live := func(owner string) string {
		return "(s.provenance <> 'observed' or $1 = any(" + native + ") or " +
			observerLiveSQL("s.instance", "s.source", "s.upstream_component_id", "s.record_id", "n.ts", "'component'", owner, transports, "$1", native) + ")"
	}
	q := fmt.Sprintf(`select distinct on (x.component_id, x.instance, x.observer, x.upstream_component_id)
			x.component_id, x.instance, x.source, x.observer, x.value, coalesce(x.upstream_component_id::text, '') from (
			select distinct on (s.component_id, s.instance, %[5]s, s.upstream_component_id, s.record_id) s.component_id::text as component_id, s.instance, s.source,
				%[5]s as observer, %[1]s as value, s.provenance, s.upstream_component_id, s.record_id, s.ts, s.id, s.%[4]s_id as type_id
			from %[2]s s join `+catalogRows(typeTable, "")+` t on t.id = s.%[4]s_id
			where t.name = $1 and s.component_id is not null and ($2::uuid is null or s.component_id = $2::uuid)
				and s.provenance <> 'intended' and not (s.provenance = 'declared' and s.instance = '')
			order by s.component_id, s.instance, %[5]s, s.upstream_component_id, s.record_id, s.ts desc, s.id desc) x
		where (x.provenance <> 'observed' or $1 = any(%[6]s) or %[7]s) and %[8]s
		order by x.component_id, x.instance, x.observer, x.upstream_component_id, x.ts desc, x.id desc`, value, table, typeTable, typeTable, observer, native,
		observerLiveSQL("x.instance", "x.source", "x.upstream_component_id", "x.record_id", "x.ts", "'component'", "x.component_id::uuid", transports, "$1", native),
		notOverSQL("x.upstream_component_id", "x.component_id::uuid", "x.type_id", "x.ts"))
	if lane == rules.LaneMetric {
		// Each component series' newest sample, one probe a series rather
		// than a read of the key's history.
		q = `select distinct on (s.owner_id, s.instance, ` + observer + `, s.upstream_component_id) s.owner_id::text, s.instance, s.source, ` + observer + `, n.value, coalesce(s.upstream_component_id::text, '')
			from metric_series s join metric_type_in_effect() t on t.id = s.metric_type_id
			cross join lateral (` + metricNewestSQL("s.id", days) + `) n
			where t.name = $1 and s.owner_kind = 'component' and ($2::uuid is null or s.owner_id = $2::uuid) and ` + live("s.owner_id") + `
				and ` + notOverSQL("s.upstream_component_id", "s.owner_id", "s.metric_type_id", "n.ts") + `
			order by s.owner_id, s.instance, ` + observer + `, s.upstream_component_id, n.ts desc, n.id desc`
	}
	args := []any{key, nullIfEmpty(componentID)}
	rows, err := tx.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("storage: newest samples of %s: %w", key, err)
	}
	defer rows.Close()
	var out []seriesSample
	for rows.Next() {
		var s seriesSample
		if err := rows.Scan(&s.component, &s.instance, &s.source, &s.observer, &s.value, &s.managedBy); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if lane != rules.LaneProperty {
		return out, nil
	}
	return withHandSet(ctx, tx, out, key, componentID)
}

// newestOfSeries reads one series' newest sample: an index probe
// (seriesNewestSQL), none when the series has no sample or the key is gone.
func newestOfSeries(ctx context.Context, tx pgx.Tx, lane rules.Lane, key, componentID, instance, days string) ([]seriesSample, error) {
	_, typeTable, _ := laneTables(lane)
	var typeID string
	err := tx.QueryRow(ctx, `select t.id::text from `+catalogRows(typeTable, "")+` t where t.name = $1`, key).Scan(&typeID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("storage: newest sample of %s: %w", key, err)
	}
	var raw []byte
	if lane == rules.LaneProperty {
		var short bool
		if err := tx.QueryRow(ctx, propertyNewestSQL(), componentID, typeID, instance).Scan(&raw, &short); err != nil {
			return nil, fmt.Errorf("storage: newest sample of %s: %w", key, err)
		}
		if !short {
			return decodeObservers(componentID, instance, raw)
		}
	}
	if err := tx.QueryRow(ctx, seriesNewestSQL(lane, "$1::uuid", "$2::uuid", "$3", days), componentID, typeID, instance).Scan(&raw); err != nil {
		return nil, fmt.Errorf("storage: newest sample of %s: %w", key, err)
	}
	return decodeObservers(componentID, instance, raw)
}

// primeRule judges the newest sample of every series a rule is bound to, at the
// transaction's clock, as though each had just arrived: a rule created,
// enabled, or materially changed while it is already firing starts
// its streak (or acts, with no sustain) rather than waiting on a sample a
// transition-only input will never send. It runs in the rule write's
// transaction, after the rule's streaks are reset.
func (p *PG) primeRule(ctx context.Context, tx pgx.Tx, r EventRule) error {
	now, err := dbNow(ctx, tx)
	if err != nil {
		return err
	}
	series, err := p.newestSamples(ctx, tx, r.SampleLane, r.SampleKey, "", "")
	if err != nil {
		return err
	}
	m := newRuleMatcher(p, nil)
	for _, inst := range instanceSamples(series) {
		o, err := m.ownerFacts(ctx, tx, inst[0].component)
		if err != nil {
			return err
		}
		er, on := m.bound(r, o, inst[0].instance)
		if !on {
			continue
		}
		if err := p.primeSeries(ctx, tx, er, o, inst, now); err != nil {
			return err
		}
	}
	return nil
}

// primeSeries judges one instance's newest samples, one per observer, by a
// rule that selects its owner, at now, as though they had just arrived
// (decideObservers reduces them): the step primeRule takes for each
// instance it selects, and reselectComponentRules for a rule a component
// came into.
func (p *PG) primeSeries(ctx context.Context, tx pgx.Tx, r EventRule, o *ruleOwner, inst []seriesSample, now time.Time) error {
	instance := inst[0].instance
	history, err := p.ruleHistory(ctx, tx, r, o, instance)
	if err != nil {
		return err
	}
	action, ok, value, holders := p.decideObservers(r, o, instance, observerValues(inst), history)
	if !ok || history.waits {
		return nil
	}
	return p.stepRule(ctx, tx, r, &o.comp, instance, action, now, sampledBy(value, holders), nil)
}

// transitionSample is the sample that moved a rule across a transition, which its
// event records; a settle path (a disable, a narrowing) moves one with no
// sample, and its event carries none.
type transitionSample struct {
	value any
	ok    bool
	// by is the managing component (its id) that reported the sample, "" for
	// one the owner reported itself, and holders are the managing components
	// whose samples fire the rule, which are every observer's when full
	// (#3633). managers is the set a firing that opens names, set by stepRule.
	by       string
	holders  []string
	full     bool
	managers []string
}

func sampled(v any) transitionSample { return transitionSample{value: v, ok: true} }

// sampledBy is a sample that every observer of its series was read for: the
// managing components whose values fire the rule are holders (#3633).
func sampledBy(v any, holders []string) transitionSample {
	return transitionSample{value: v, ok: true, holders: holders, full: true}
}

// applyRule acts on a transition that took effect: a fire starts the rule's
// firing, a clear ends it.
func (p *PG) applyRule(ctx context.Context, tx pgx.Tx, r EventRule, comp *Component, instance string, effect rules.Action, s transitionSample) error {
	switch effect {
	case rules.Fire:
		return p.startFiring(ctx, tx, r, comp, instance, s)
	case rules.Clear:
		return p.endFiring(ctx, tx, "", r, comp, instance, s, clearCause{})
	}
	return nil
}

// startFiring fires a rule on a component and
// instance (#949): the firing row, the alarm when the rule raises one,
// and the fire event carrying it, all in the caller's transaction. A
// firing already there writes nothing, so a transition writes its event
// once whatever path reaches it.
func (p *PG) startFiring(ctx context.Context, tx pgx.Tx, r EventRule, comp *Component, instance string, s transitionSample) error {
	if tb := transitionsFrom(ctx); tb != nil {
		tb.comp = append(tb.comp, compTransition{fire: true, r: r, compID: comp.ID, name: comp.Name, instance: instance, s: s})
		return nil
	}
	var eventID int64
	err := tx.QueryRow(ctx, `insert into component_event_rule_firing (rule_id, component_id, instance, since, upstream_component_ids, fire_event_id)
		values ($1::uuid, $2::uuid, $3, now(), $4::uuid[], `+nextEventIDSQL+`) on conflict (rule_id, component_id, instance) do nothing
		returning fire_event_id`, r.ID, comp.ID, instance, managerArray(s.managers)).Scan(&eventID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("storage: rule %s firing on %s: %w", r.Name, comp.Name, err)
	}
	evalTransitioned(ctx)
	write := func(alarmID string, id int64) error {
		return writeRuleEvent(ctx, tx, r, r.FireEventType, comp, instance, alarmID, s, clearCause{}, eventMark{id: id})
	}
	if r.Severity == "" {
		return write("", eventID)
	}
	alarmID, opened, err := p.raiseRuleAlarm(ctx, tx, "", r, comp, instance, alarmOpening{eventID: eventID, write: write})
	if err != nil {
		return err
	}
	// The alarm keeps a copy of the firing's managing components (#3633), written only
	// when it names one: this path raises through the shared alarm raise.
	if len(s.managers) > 0 {
		if _, err := tx.Exec(ctx, `update alarm set upstream_component_ids = $2::uuid[] where id = $1::uuid`, alarmID, managerArray(s.managers)); err != nil {
			return fmt.Errorf("storage: rule %s alarm managing components on %s: %w", r.Name, comp.Name, err)
		}
	}
	if opened {
		return nil // the raise wrote its event
	}
	return write(alarmID, eventID)
}

// raiseRuleAlarm opens a rule's alarm on a component and instance, audited
// as actorID ("" is the system, the evaluator's actor; a rule edit's raise
// names the editor), and returns its id, and whether this raise opened it.
// The rule has a severity: an informational one raises none. opening is the
// rule's fire event.
func (p *PG) raiseRuleAlarm(ctx context.Context, tx pgx.Tx, actorID string, r EventRule, comp *Component, instance string, opening alarmOpening) (string, bool, error) {
	id := r.ID
	a, opened, err := p.raiseAlarmTx(ctx, tx, actorID, comp, AlarmSpec{Severity: r.Severity, Message: ruleMessage(r), DedupKey: ruleDedupKey(r.ID, instance)}, &id, opening)
	if err != nil {
		return "", false, fmt.Errorf("storage: rule %s raise on %s: %w", r.Name, comp.Name, err)
	}
	return a.ID, opened, nil
}

// endFiring clears a rule on a component and
// instance (#949), the alarm's clear carrying cause when it has one (an
// instance that ended, #2888): it deletes the firing row, resolves the alarm the rule
// holds there, and writes the clear event carrying it when the rule has a
// clear type. The clear event is written only when a firing row was
// deleted: an alarm open with no row (raised by an older binary, which wrote
// no fire event either; firingInForce counts it as in force) is resolved
// with no event, so its episode never has an end without a start.
func (p *PG) endFiring(ctx context.Context, tx pgx.Tx, actorID string, r EventRule, comp *Component, instance string, s transitionSample, cause clearCause) error {
	if tb := transitionsFrom(ctx); tb != nil && actorID == "" {
		tb.comp = append(tb.comp, compTransition{r: r, compID: comp.ID, name: comp.Name, instance: instance, s: s, cause: cause})
		return nil
	}
	tag, err := tx.Exec(ctx, `delete from component_event_rule_firing where rule_id = $1::uuid and component_id = $2::uuid and instance = $3`,
		r.ID, comp.ID, instance)
	if err != nil {
		return fmt.Errorf("storage: rule %s clear on %s: %w", r.Name, comp.Name, err)
	}
	alarmID, err := p.clearRuleAlarmTx(ctx, tx, actorID, r, comp, instance, cause)
	if err != nil {
		return fmt.Errorf("storage: rule %s clear on %s: %w", r.Name, comp.Name, err)
	}
	if tag.RowsAffected() > 0 {
		evalTransitioned(ctx)
	}
	if tag.RowsAffected() == 0 || r.ClearEventType == "" {
		return nil
	}
	err = writeRuleEvent(ctx, tx, r, r.ClearEventType, comp, instance, alarmID, s, cause, eventMark{})
	if errors.Is(err, ErrKeyWriterRefused) {
		// A rule stored with a clear event type the writer ruling now
		// refuses (ADR-1100) still lets its firing go: the firing
		// ends and its alarm clears, writing no event, so the rule can be
		// released or deleted; the boot audit names it.
		return nil
	}
	return err
}

// writeRuleEvent records one of a rule's transitions as an event (#949): derived,
// naming the rule (by id, and by name and version, which outlive it), on the
// series' component and instance, carrying the alarm the same transaction
// opened or resolved ("" for none), with the rule's message and the sample's
// key and value as attributes. A clear with a cause (an instance that ended,
// #2888) carries the cause's reason as an attribute and its sentence as the
// message: the evaluator's clear writes no audit row (#3357), so the event is
// where the alarm's timeline reads why it ended. mark is the event's id and
// time when they are already decided (#4196).
func writeRuleEvent(ctx context.Context, tx pgx.Tx, r EventRule, eventType string, comp *Component, instance, alarmID string, s transitionSample, cause clearCause, mark eventMark) error {
	// An event rule's event, held to the event type's writer class
	// (ADR-0161): a rule stored before its fire type was refused at write
	// still cannot write an outpost's collection-failed.
	if err := admitWrites(ctx, tx, writeEvent, gatewayWriter(writerclass.EventRule), []keyedWrite{{key: eventType, instance: instance}}); err != nil {
		return err
	}
	attrs := map[string]any{"rule": r.Name, "key": r.SampleKey}
	if s.ok {
		attrs["value"] = s.value
	}
	message := ruleMessage(r)
	if cause.reason != "" {
		attrs["reason"], message = cause.reason, cause.message
	}
	b, err := json.Marshal(attrs)
	if err != nil {
		return fmt.Errorf("storage: rule %s event attributes: %w", r.Name, err)
	}
	if _, err := tx.Exec(ctx, `insert into event (id, ts, owner_kind, component_id, event_type_id, instance, origin, message, attributes,
			provenance, source, source_rule, source_rule_version, derived_by_rule_id, alarm_id)
		overriding system value
		values (coalesce(nullif($10::bigint, 0), `+nextEventIDSQL+`), coalesce($11::timestamptz, now()),
			'component', $1::uuid, (select id from event_type_in_effect() event_type where name = $2), $3, 'derived', $4, $5::jsonb,
			'observed', 'rule', $6, $7, $8::uuid, $9::uuid)`,
		comp.ID, eventType, instance, message, string(b), r.Name, r.Version, r.ID, nullIfEmpty(alarmID), mark.id, inputTime(mark.at)); err != nil {
		return fmt.Errorf("storage: rule %s event %s on %s: %w", r.Name, eventType, comp.Name, err)
	}
	return nil
}

func pendingWord(a rules.Action) string {
	if a == rules.Fire {
		return "fire"
	}
	return "clear"
}

func loadStreak(ctx context.Context, tx pgx.Tx, ruleID, componentID, instance string) (rules.Streak, error) {
	if s, ok := streakWritesFrom(ctx).read(streakComponent, ruleID, componentID, instance); ok {
		return s, nil
	}
	var pending string
	var since time.Time
	err := tx.QueryRow(ctx, `select pending, since from component_event_rule_state
		where rule_id = $1::uuid and component_id = $2::uuid and instance = $3`, ruleID, componentID, instance).Scan(&pending, &since)
	if errors.Is(err, pgx.ErrNoRows) {
		return rules.Streak{}, nil
	}
	if err != nil {
		return rules.Streak{}, fmt.Errorf("storage: rule streak: %w", err)
	}
	s := rules.Streak{Pending: rules.Clear, Since: since}
	if pending == "fire" {
		s.Pending = rules.Fire
	}
	return s, nil
}

// saveStreak writes a pending streak, or removes the row when none is.
func saveStreak(ctx context.Context, tx pgx.Tx, ruleID, componentID, instance string, s rules.Streak) error {
	if w := streakWritesFrom(ctx); w != nil {
		w.put(streakComponent, ruleID, componentID, instance, s)
		return nil
	}
	if s.Pending == rules.Hold {
		_, err := tx.Exec(ctx, `delete from component_event_rule_state where rule_id = $1::uuid and component_id = $2::uuid and instance = $3`,
			ruleID, componentID, instance)
		return err
	}
	_, err := tx.Exec(ctx, `insert into component_event_rule_state (rule_id, component_id, instance, pending, since)
		values ($1::uuid, $2::uuid, $3, $4, $5)
		on conflict (rule_id, component_id, instance) do update set pending = excluded.pending, since = excluded.since`,
		ruleID, componentID, instance, pendingWord(s.Pending), s.Since)
	return err
}

// SweepEventRules acts on every pending streak that has held for its rule's
// sustain at now (#920): the clock for an input that sends no further sample
// (a transition-only verdict that went down and stays down). Each due
// streak acts in a transaction of its own, in component order, so one
// outage never holds a lock set per streak at once and a failure (a
// deadlock included) costs that one streak, retried on the next tick.
//
// A disabled rule has no streaks to sweep: its disable deletes them, and an
// ingest judging by the rule holds its row, so the disable waits for that
// batch's streaks to land before deleting them (newRuleEvaluator).
//
// It does not evaluate system event rules: the server evaluates them on the
// pipeline's one-second tick (Pipeline.SystemTick, #3356), where a due system
// is read and evaluated in batches and a streak whose sustain has run comes
// due by its stored time. sweepEventRulesAndSystems is the sweep that also
// evaluates them, the per-mark-serial reference's.
func (p *PG) SweepEventRules(ctx context.Context, now time.Time) error {
	return p.sweepEventRulesWith(ctx, now, p.sweepStreaksBatched, nil)
}

// sweepEventRulesAndSystems is the sweep as it was before the system event
// rules moved onto the pipeline: the due streaks, then the systems whose
// rules are due, each in a transaction of its own.
func (p *PG) sweepEventRulesAndSystems(ctx context.Context, now time.Time) error {
	return p.sweepEventRulesWith(ctx, now, p.sweepStreaksSerially, p.evaluateSystemsSerially)
}

// sweepEventRulesWith is the sweep with its two evaluations given: acting on
// the due streaks, and evaluating the systems whose standard rules are due.
// SweepEventRules gives today's, one transaction each in order; an
// evaluation strategy (#3340) gives its own.
func (p *PG) sweepEventRulesWith(ctx context.Context, now time.Time, streaks func(context.Context, []dueStreak), systems func(context.Context, []string, time.Time)) error {
	dues, err := p.dueStreaks(ctx, now)
	if err != nil {
		return err
	}
	streaks(ctx, dues)
	// The caused alarms whose root may no longer cause them (a relationship
	// removed, #3663; an upgrade to the defined causes, #3737; a root that
	// got one of its own, #3741), before the
	// promotions, which tell the ones nothing causes now. A
	// failure keeps its marks for the next sweep and holds up nothing else.
	retry, err := p.recheckRoots(ctx, now)
	if err != nil {
		slog.Warn("the alarms whose cause may have gone could not be checked; the next sweep tries again", "facility", "rules", "error", err.Error())
	}
	// The alarms grouped by a rule that reads what other components show, which
	// is read again (#4578). Before the promotions too, which tell of one that
	// comes apart.
	if err := p.sharpenReasons(ctx, now); err != nil {
		slog.Warn("the reasons alarms are grouped by could not be checked again; the next sweep tries again", "facility", "rules", "error", err.Error())
	}
	// The services whose manages relationship ended, dropped from the
	// firings and alarms that name them (#3633).
	if err := p.dropManagersWithoutRelationship(ctx); err != nil {
		slog.Warn("the managing components of open firings could not be checked; the next sweep tries again", "facility", "rules", "error", err.Error())
	}
	// The order of resolution (#3101): caused alarms whose root cleared and
	// which are still failing past their sustain become roots. Then the
	// health of components a correlation marked (#3102).
	if err := p.promoteDue(ctx, now); err != nil {
		return err
	}
	if err := p.recomputeHealthDue(ctx); err != nil {
		return err
	}
	if err := p.tendPastCorrelationRules(ctx); err != nil {
		slog.Warn("the earlier forms of the correlation rules could not be cleaned up; the next sweep tries again", "facility", "rules", "error", err.Error())
	}
	// The same tick evaluates the systems whose standard rules a write moved
	// (#3207), and those whose streak's sustain has run, where the sweep
	// evaluates them at all (nil: the pipeline's tick does).
	if systems != nil {
		if err := p.sweepStandardRulesWith(ctx, now, systems); err != nil {
			return err
		}
	}
	// The checks for a cause that failed as alarms opened (#4413). Last, since
	// one may take as long as retryWait, and nothing above waits on it.
	if retry {
		if err := p.retryCauseChecks(ctx, now); err != nil {
			slog.Warn("alarms could not be checked for a cause again; a later sweep tries", "facility", "rules", "error", err.Error())
		}
	}
	return nil
}

// sweepStreaksSerially acts on each due streak in a transaction of its own,
// in order; a failure costs that streak, retried on the next tick.
func (p *PG) sweepStreaksSerially(ctx context.Context, dues []dueStreak) {
	for _, d := range dues {
		if err := p.sweepStreak(ctx, d); err != nil {
			p.streakSweepFailed(d, err)
		}
	}
}

// sweepStreaksBatched acts on the due streaks a batch a transaction
// (#3440): the batch's rule rows FOR SHARE in id order, then its series locks
// in key order, each in one statement (the order the pipeline's batches take
// them in), then each streak claimed and judged, and the batch's transitions
// written set-based (flushComponentTransitions), their health and notifications
// once for the batch, before one commit. A batch Postgres aborts as a
// deadlock is run again whole (retryDeadlock): its adoption can cross an
// ingest batch adopting the same alarms in the other order, and the abort
// comes before anything commits. A batch that still fails is rolled back
// whole and its streaks acted on one transaction each, as before.
func (p *PG) sweepStreaksBatched(ctx context.Context, dues []dueStreak) {
	for batch := range slices.Chunk(dues, defaultBatchSize) {
		if _, err := retryDeadlock(ctx, func() (struct{}, error) { return struct{}{}, p.sweepStreakBatch(ctx, batch) }); err != nil {
			if ctx.Err() != nil {
				return
			}
			slog.Warn("a sweep batch failed; its streaks are acted on one at a time", "facility", "rules", "streaks", len(batch), "error", err.Error())
			p.sweepStreaksSerially(ctx, batch)
		}
	}
}

// sweepStreakBatch is one batch of sweepStreaksBatched, in one transaction.
func (p *PG) sweepStreakBatch(ctx context.Context, dues []dueStreak) error {
	ctx, done := beginEval(ctx, EvalComponentEvent)
	evalVisited(ctx, len(dues))
	defer done()
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin rule sweep: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := p.sweepStreaksIn(ctx, tx, dues); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// sweepStreaksIn is sweepStreakBatch's work in the caller's transaction, which
// commits it.
func (p *PG) sweepStreaksIn(ctx context.Context, tx pgx.Tx, dues []dueStreak) error {
	ruleIDs := make([]string, 0, len(dues))
	locks := make([]string, 0, len(dues))
	for _, d := range dues {
		ruleIDs = append(ruleIDs, d.rule.ID)
		locks = append(locks, ruleSeriesLockKey(d.rule.ID, d.component, d.instance))
	}
	slices.Sort(ruleIDs)
	if _, err := tx.Exec(ctx, `select 1 from component_event_rule where id = any($1::uuid[]) order by id for share`, slices.Compact(ruleIDs)); err != nil {
		return fmt.Errorf("storage: rule sweep lock %d rules: %w", len(ruleIDs), err)
	}
	if _, err := tx.Exec(ctx, `select pg_advisory_xact_lock(hashtextextended(k, 0)) from (select k from unnest($1::text[]) as t(k) order by k) s`, locks); err != nil {
		return fmt.Errorf("storage: rule sweep lock %d series: %w", len(locks), err)
	}
	// Every transition's recompute waits for the one below, so the batch
	// takes its health locks once, last, in their order, as the event batch
	// does (#3489).
	hctx, deferred := deferHealth(ctx)
	jctx, tb := withTransitions(hctx)
	for _, d := range dues {
		evalRuleCountedOn(ctx, d.rule.ID, d.rule.SampleKey)
		if err := p.sweepStreakIn(jctx, tx, d); err != nil {
			return err
		}
	}
	if err := p.flushComponentTransitions(hctx, tx, tb); err != nil {
		return err
	}
	return deferred.flush(ctx, p, tx)
}

// streakSweepFailed logs a streak the sweep could not act on.
func (p *PG) streakSweepFailed(d dueStreak, err error) {
	slog.Warn("event rule sweep could not act on a streak", "facility", "rules", "rule", d.rule.Name, "component", d.component, "error", err.Error())
}

// dueStreaks are the pending streaks held past their sustain at now.
func (p *PG) dueStreaks(ctx context.Context, now time.Time) ([]dueStreak, error) {
	return dueStreaksOn(ctx, p.pool, now, "")
}

// dueStreaksOn is dueStreaks on one component, or on every one when it is "".
func dueStreaksOn(ctx context.Context, q querier, now time.Time, component string) ([]dueStreak, error) {
	// Each streak is due by its effective sustains: an override on a binding
	// reaching the component holds it to its own (#3252).
	rows, err := q.Query(ctx, `select s.component_id::text, s.instance, s.pending, s.since, `+componentBindingsSQL("s.component_id", "r.id")+`, `+ruleCols("r.")+`
		from component_event_rule_state s join component_event_rule r on r.id = s.rule_id
		where r.enabled and ($1 = '' or s.component_id = nullif($1, '')::uuid) order by s.component_id, s.rule_id, s.instance`, component)
	if err != nil {
		return nil, fmt.Errorf("storage: rule sweep: %w", err)
	}
	var dues []dueStreak
	for rows.Next() {
		var d dueStreak
		var pending string
		var since time.Time
		var bound []byte
		rule, err := scanEventRuleAfter(rows, &d.component, &d.instance, &pending, &since, &bound)
		if err != nil {
			rows.Close()
			return nil, err
		}
		bs, err := decodeBindings(bound)
		if err != nil {
			rows.Close()
			return nil, err
		}
		r, _ := effectiveRule(rule, levelsFor(bs, rule, d.instance))
		d.rule, d.now = rule, now
		d.streak = rules.Streak{Pending: rules.Clear, Since: since}
		if pending == "fire" {
			d.streak.Pending = rules.Fire
		}
		if d.streak.Due(now, r.FireSustain, r.ClearSustain) {
			dues = append(dues, d)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return dues, nil
}

// dueStreak is a streak the sweep found held past its sustain.
type dueStreak struct {
	component, instance string
	streak              rules.Streak
	rule                EventRule
	now                 time.Time // the sweep's clock
}

// sweepStreak acts on one due streak, in its own transaction, holding the
// rule's row FOR SHARE and then the series' rule lock (the lock order
// newRuleEvaluator documents), so it serializes with a rule write and with
// an arriving sample. It claims the streak by deleting exactly the row it
// read (same pending, same since): a row a sample, an edit, or another
// sweep moved in the meantime comes back empty and the sweep does nothing.
// It then acts only when the act still holds: the rule is still enabled and
// still bound to the component, and the series' newest sample still decides
// the streak's action; otherwise the claimed streak is simply dropped. A fire
// a planned disruption holds back (#2927) is not claimed: its streak stays,
// due, for the first sweep after the hold ends.
func (p *PG) sweepStreak(ctx context.Context, d dueStreak) error {
	ctx, done := beginEval(ctx, EvalComponentEvent)
	evalVisited(ctx, 1)
	defer done()
	evalRuleCountedOn(ctx, d.rule.ID, d.rule.SampleKey)
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin rule sweep: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := p.sweepStreakIn(ctx, tx, d); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// sweepStreakIn is sweepStreak's work in the caller's transaction, which
// commits it: a streak no longer due, or one a disruption holds, writes
// nothing.
func (p *PG) sweepStreakIn(ctx context.Context, tx pgx.Tx, d dueStreak) error {
	r, err := scanEventRule(tx.QueryRow(ctx, `select `+eventRuleCols+` from component_event_rule where id = $1 for share`, d.rule.ID))
	live := err == nil && r.Enabled
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("storage: rule sweep reread %s: %w", d.rule.Name, err)
	}
	if err := lockAdvisory(ctx, tx, ruleSeriesLockKey(d.rule.ID, d.component, d.instance)); err != nil {
		return err
	}
	if live && d.streak.Pending == rules.Fire {
		// A fire a planned disruption holds back keeps its streak unclaimed
		// for a later sweep (heldByPlannedDisruption).
		held, err := heldByPlannedDisruption(ctx, tx, r, d.component, d.instance, d.now)
		if err != nil || held {
			return err
		}
	}
	var claimed int
	err = tx.QueryRow(ctx, `delete from component_event_rule_state where rule_id = $1::uuid and component_id = $2::uuid and instance = $3
		and pending = $4 and since = $5 returning 1`,
		d.rule.ID, d.component, d.instance, pendingWord(d.streak.Pending), d.streak.Since).Scan(&claimed)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("storage: claim rule streak: %w", err)
	}
	if !live {
		return nil
	}
	act, comp, s, err := p.streakStillHolds(ctx, tx, r, d)
	if err != nil {
		return err
	}
	if act != nil {
		if err := p.applyRule(ctx, tx, *act, comp, d.instance, d.streak.Pending, s); err != nil {
			return err
		}
	}
	return nil
}

// streakStillHolds re-reads what a claimed streak's act depends on, judged
// by r (the rule as the sweep locked it), and returns the rule to act as
// and the component to act on, with the newest sample's value, or a nil
// rule when the act no longer holds.
func (p *PG) streakStillHolds(ctx context.Context, tx pgx.Tx, r EventRule, d dueStreak) (*EventRule, *Component, transitionSample, error) {
	m := newRuleMatcher(p, nil)
	o, err := m.ownerFacts(ctx, tx, d.component)
	if err != nil {
		return nil, nil, transitionSample{}, err
	}
	r, on := m.bound(r, o, d.instance)
	if !on {
		return nil, nil, transitionSample{}, nil
	}
	newest, err := p.newestSamples(ctx, tx, r.SampleLane, r.SampleKey, d.component, d.instance)
	if err != nil || len(newest) == 0 {
		return nil, nil, transitionSample{}, err
	}
	history, err := p.ruleHistory(ctx, tx, r, o, d.instance)
	if err != nil {
		return nil, nil, transitionSample{}, err
	}
	if history.waits {
		// The streak stays for the sweep after the wait.
		return nil, nil, transitionSample{}, saveStreak(ctx, tx, r.ID, d.component, d.instance, d.streak)
	}
	action, ok, value, holders := p.decideObservers(r, o, d.instance, observerValues(newest), history)
	if !ok || action != d.streak.Pending {
		return nil, nil, transitionSample{}, nil
	}
	inForce, err := firingInForce(ctx, tx, r, d.component, d.instance)
	if err != nil {
		return nil, nil, transitionSample{}, err
	}
	if unlessInForce(action, inForce) == rules.Hold {
		return nil, nil, transitionSample{}, nil
	}
	s := sampledBy(value, holders)
	s.managers = holders
	return &r, &o.comp, s, nil
}

// clearRuleAlarms clears a rule's open alarms on every component keep
// refuses (nil keeps none), on one component when on is set ("" for every
// component): a rule disabled or deleted lets go of what it holds, one
// narrowed lets go of what it no longer watches, and a component that left
// a rule's selection lets go of what the rule held on it.
func (p *PG) clearRuleAlarms(ctx context.Context, tx pgx.Tx, actorID string, r EventRule, on string, keep func(*ruleOwner, string) (bool, error)) error {
	return p.clearRuleAlarmsWith(ctx, tx, actorID, r, on, keep, clearCause{})
}

// clearRuleAlarmsWith is clearRuleAlarms with the cause each clear carries.
func (p *PG) clearRuleAlarmsWith(ctx context.Context, tx pgx.Tx, actorID string, r EventRule, on string, keep func(*ruleOwner, string) (bool, error), cause clearCause) error {
	rows, err := tx.Query(ctx, `select component_id::text, dedup_key from alarm where raised_by_rule_id = $1 and cleared_at is null
		and ($2::uuid is null or component_id = $2::uuid)`, r.ID, nullIfEmpty(on))
	if err != nil {
		return fmt.Errorf("storage: rule %s open alarms: %w", r.Name, err)
	}
	type open struct{ component, dedup string }
	var opens []open
	for rows.Next() {
		var o open
		if err := rows.Scan(&o.component, &o.dedup); err != nil {
			rows.Close()
			return err
		}
		opens = append(opens, o)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	m := newRuleMatcher(p, nil)
	id := r.ID
	for _, a := range opens {
		o, err := m.ownerFacts(ctx, tx, a.component)
		if err != nil {
			return err
		}
		if keep != nil {
			kept, err := keep(o, ruleKeyInstance(a.dedup))
			if err != nil {
				return err
			}
			if kept {
				continue
			}
		}
		if _, err := p.clearAlarmByDedupTx(ctx, tx, actorID, &o.comp, a.dedup, &id, cause); err != nil {
			return err
		}
	}
	return nil
}

// endRuleFirings clears a rule's firings on every component keep
// refuses (nil keeps none), each with its clear event and the alarm it
// resolves (#949): a rule disabled or deleted lets go of what it holds in
// force, and one narrowed lets go of what it no longer watches. Any alarm
// the rule still holds open with no firing behind it (an upgrade the
// backfill did not reach) is resolved after, by clearRuleAlarms.
func (p *PG) endRuleFirings(ctx context.Context, tx pgx.Tx, actorID string, r EventRule, keep func(*ruleOwner, string) (bool, error)) error {
	return p.endFiringsOn(ctx, tx, actorID, r, "", keep)
}

// endFiringsOn is endRuleFirings on one component when on is set ("" for
// every component).
func (p *PG) endFiringsOn(ctx context.Context, tx pgx.Tx, actorID string, r EventRule, on string, keep func(*ruleOwner, string) (bool, error)) error {
	return p.endFiringsWith(ctx, tx, actorID, r, on, keep, clearCause{})
}

// endFiringsWith is endFiringsOn with the cause each end carries: its reason
// is kept on the cleared alarm and its sentence on the clear event.
func (p *PG) endFiringsWith(ctx context.Context, tx pgx.Tx, actorID string, r EventRule, on string, keep func(*ruleOwner, string) (bool, error), cause clearCause) error {
	conds, err := ruleFirings(ctx, tx, r, on)
	if err != nil {
		return err
	}
	m := newRuleMatcher(p, nil)
	for _, c := range conds {
		o, err := m.ownerFacts(ctx, tx, c.component)
		if err != nil {
			return err
		}
		if keep != nil {
			kept, err := keep(o, c.instance)
			if err != nil {
				return err
			}
			if kept {
				continue
			}
		}
		if err := lockRuleSeries(ctx, tx, r.ID, c.component, c.instance); err != nil {
			return err
		}
		if err := p.endFiring(ctx, tx, actorID, r, &o.comp, c.instance, transitionSample{}, cause); err != nil {
			return err
		}
	}
	return p.clearRuleAlarmsWith(ctx, tx, actorID, r, on, keep, cause)
}

// ruleFiring is one firing a rule holds.
type ruleFiring struct{ component, instance string }

// ruleFirings lists the firings a rule holds, on one component when on is
// set ("" for every component).
func ruleFirings(ctx context.Context, tx pgx.Tx, r EventRule, on string) ([]ruleFiring, error) {
	rows, err := tx.Query(ctx, `select component_id::text, instance from component_event_rule_firing where rule_id = $1::uuid
		and ($2::uuid is null or component_id = $2::uuid)
		order by component_id, instance`, r.ID, nullIfEmpty(on))
	if err != nil {
		return nil, fmt.Errorf("storage: rule %s firings: %w", r.Name, err)
	}
	defer rows.Close()
	var out []ruleFiring
	for rows.Next() {
		var c ruleFiring
		if err := rows.Scan(&c.component, &c.instance); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// settleSeverity carries a severity turned on or off to the firings a
// rule holds (#949), each judged by its effective severity (a binding's
// override stands over the rule's, #3252). Turned on, each firing opens its
// alarm; turned off, each alarm the rule holds open resolves, and its
// firing stays. Neither writes a fire or clear event: the firing
// did not move, so an episode keeps exactly one fire and one clear event. The
// alarm opened late names the event from when the rule fired (firingEvent), and
// its open or resolve is recorded in its audit row, naming the editor. A change
// from one level to another leaves open alarms at the level
// they were raised at.
func (p *PG) settleSeverity(ctx context.Context, tx pgx.Tx, actorID string, old, r EventRule) error {
	if (old.Severity == "") == (r.Severity == "") {
		return nil
	}
	conds, err := ruleFirings(ctx, tx, r, "")
	if err != nil {
		return err
	}
	m := newRuleMatcher(p, nil)
	for _, c := range conds {
		o, err := m.ownerFacts(ctx, tx, c.component)
		if err != nil {
			return err
		}
		was, _ := m.bound(old, o, c.instance)
		is, _ := m.bound(r, o, c.instance)
		if err := p.settleFiringSeverity(ctx, tx, actorID, was, is, o, c.instance); err != nil {
			return err
		}
	}
	if r.Severity != "" {
		return nil
	}
	// An alarm open with no firing behind it has nothing left to hold it,
	// unless an override still raises one there.
	return p.clearRuleAlarms(ctx, tx, actorID, r, "", func(o *ruleOwner, instance string) (bool, error) {
		is, _ := m.bound(r, o, instance)
		return is.Severity != "", nil
	})
}

// settleFiringSeverity carries one firing's effective severity from was to
// is: an alarm opened when it turns on, resolved when it turns off, under the
// series lock.
func (p *PG) settleFiringSeverity(ctx context.Context, tx pgx.Tx, actorID string, was, is EventRule, o *ruleOwner, instance string) error {
	if (was.Severity == "") == (is.Severity == "") {
		return nil
	}
	if err := lockRuleSeries(ctx, tx, is.ID, o.comp.ID, instance); err != nil {
		return err
	}
	if is.Severity != "" {
		id, since, err := firingEvent(ctx, tx, is, &o.comp, instance)
		if err != nil || id == 0 {
			return err
		}
		_, _, err = p.raiseRuleAlarm(ctx, tx, actorID, is, &o.comp, instance, alarmOpening{eventID: id, at: &since})
		return err
	}
	_, err := p.clearRuleAlarmTx(ctx, tx, actorID, is, &o.comp, instance, clearCause{})
	return err
}

// sampleKeys lists a batch's distinct keys.
func sampleKeys[T any](evs []T, key func(T) string) []string {
	seen := map[string]bool{}
	var out []string
	for _, ev := range evs {
		k := key(ev)
		if !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	return out
}

// bareWrites is the writes of evs a rule addressing a key by its bare name
// judges (#1433, #1457): those whose key walks the search path, and those
// written in a namespace the caller found to be the one the bare name reaches.
func bareWrites[T interface{ judgedBare() bool }](evs []T) []T {
	out := make([]T, 0, len(evs))
	for _, ev := range evs {
		if ev.judgedBare() {
			out = append(out, ev)
		}
	}
	return out
}

// RuleOpenAlarm is an open alarm a rule raised, on one component and
// instance.
type RuleOpenAlarm struct {
	AlarmID       string
	ComponentID   string
	ComponentName string
	Instance      string
	Severity      string
	RaisedAt      time.Time
}

// RuleStreak is a rule's pending streak on one component and instance.
type RuleStreak struct {
	ComponentID   string
	ComponentName string
	Instance      string
	Pending       string // fire, clear
	Since         time.Time
	// InputsCapturedAt is the time of the newest sample the streak was written
	// on, and InputsChangedAt when an input last moved (#3363); nil on a
	// streak written before they were kept or by the per-sample path.
	InputsCapturedAt, InputsChangedAt *time.Time
}

// RuleFiring is one place a rule is firing: one component and
// instance, since it fired there (#951).
type RuleFiring struct {
	ComponentID   string
	ComponentName string
	Instance      string
	Since         time.Time
}

// EventRuleLive is a rule's live state: its firings,
// the alarms it holds open, and what it is waiting on.
type EventRuleLive struct {
	Firings []RuleFiring
	Open    []RuleOpenAlarm
	Pending []RuleStreak
	// LastJudgedAt is when the rule last evaluated a sample, to within
	// liveStampEvery; nil when it never has (EventRule.LastJudgedAt).
	LastJudgedAt *time.Time
	// CriteriaError is why the rule's criteria do not compile; nil when
	// they do.
	CriteriaError *CriteriaFault
}

// EventRuleState reads a rule's live state by name. The rule reads like a
// catalog, but its open alarms and streaks name components, so only those on
// a component the visible component read scope admits are listed.
func (p *PG) EventRuleState(ctx context.Context, name string, visible scope.Set) (*EventRuleLive, error) {
	r, err := p.GetEventRule(ctx, name, visible)
	if err != nil {
		return nil, err
	}
	out := &EventRuleLive{Firings: []RuleFiring{}, Open: []RuleOpenAlarm{}, Pending: []RuleStreak{}, LastJudgedAt: r.LastJudgedAt,
		CriteriaError: r.CriteriaError}
	f := newReadFilter(componentTable, visible, 2)
	args := append([]any{r.ID}, f.Args...)
	rows, err := p.pool.Query(ctx, f.With+`select a.id::text, a.component_id::text, c.name, a.dedup_key, a.severity, a.raised_at
		from alarm a join component c on c.id = a.component_id
		where a.raised_by_rule_id = $1 and a.cleared_at is null and `+f.Pred("a.component_id")+` order by a.raised_at`, args...)
	if err != nil {
		return nil, fmt.Errorf("storage: rule %s open alarms: %w", name, err)
	}
	for rows.Next() {
		var o RuleOpenAlarm
		var dedup string
		if err := rows.Scan(&o.AlarmID, &o.ComponentID, &o.ComponentName, &dedup, &o.Severity, &o.RaisedAt); err != nil {
			rows.Close()
			return nil, err
		}
		o.Instance = ruleKeyInstance(dedup)
		out.Open = append(out.Open, o)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows, err = p.pool.Query(ctx, f.With+`select k.component_id::text, c.name, k.instance, k.since
		from `+ruleInForceSQL+` k join component c on c.id = k.component_id
		where k.rule_id = $1 and `+f.Pred("k.component_id")+` order by k.since`, args...)
	if err != nil {
		return nil, fmt.Errorf("storage: rule %s firings: %w", name, err)
	}
	for rows.Next() {
		var k RuleFiring
		if err := rows.Scan(&k.ComponentID, &k.ComponentName, &k.Instance, &k.Since); err != nil {
			rows.Close()
			return nil, err
		}
		out.Firings = append(out.Firings, k)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows, err = p.pool.Query(ctx, f.With+`select s.component_id::text, c.name, s.instance, s.pending, s.since, s.inputs_captured_at, s.inputs_changed_at
		from component_event_rule_state s join component c on c.id = s.component_id
		where s.rule_id = $1 and `+f.Pred("s.component_id")+` order by s.since`, args...)
	if err != nil {
		return nil, fmt.Errorf("storage: rule %s streaks: %w", name, err)
	}
	defer rows.Close()
	for rows.Next() {
		var s RuleStreak
		if err := rows.Scan(&s.ComponentID, &s.ComponentName, &s.Instance, &s.Pending, &s.Since, &s.InputsCapturedAt, &s.InputsChangedAt); err != nil {
			return nil, err
		}
		out.Pending = append(out.Pending, s)
	}
	return out, rows.Err()
}

// RuleMark is an id on each sample lane: how far a reconcile pass has read
// (the highest sample id on each that it could see when it began), or the
// floor a pass reads past.
type RuleMark struct{ Property, Metric int64 }

// Min is the lower of two marks, lane by lane: the mark that rereads
// whatever either one would.
func (m RuleMark) Min(o RuleMark) RuleMark {
	return RuleMark{Property: min(m.Property, o.Property), Metric: min(m.Metric, o.Metric)}
}

// ruleCandidate is one rule's series a reconcile pass found touched, with
// what its newest sample says and the rule state it holds.
type ruleCandidate struct {
	rule                EventRule
	component, instance string
	// observers is the newest sample of each of the instance's live
	// observers (seriesNewestSQL).
	observers []observerValue
	inForce   bool
	pending   *string
	// The component's name and type, which the criteria may read.
	componentName, componentType string
	componentPorts               []string
}

// drifted reports whether the rule's state on the series disagrees with
// its newest sample. Every path that judges a sample leaves the series in
// one shape: the streak pending is the newest sample's decision, unless that
// decision is already in force (or decides nothing), and then no streak at
// all. No query, so the scan pays nothing for a series that agrees; the
// rule's compiled criteria come from the gateway's per-version cache. A rule
// that reads its series' history cannot be judged here (readsHistory).
func (p *PG) drifted(c ruleCandidate) bool {
	// The instance's observers reduce as decideObservers reduces them; a
	// sample the rule cannot evaluate decides nothing, and an instance none
	// of whose samples can be judged holds (judge breaks a streak on it).
	action, rank := rules.Hold, -1
	for _, ov := range c.observers {
		a, err := p.decideSample(c.rule, rules.Sample{Value: ov.value, Key: c.rule.SampleKey, Instance: c.instance, Source: ov.source,
			Component: rules.Component{Name: c.componentName, Type: c.componentType, Ports: rules.NetworkPorts(c.componentPorts)}})
		if err != nil {
			continue
		}
		if n := actionRank(a); n > rank {
			rank, action = n, a
		}
	}
	want := unlessInForce(action, c.inForce)
	have := rules.Hold
	if c.pending != nil {
		have = rules.Clear
		if *c.pending == "fire" {
			have = rules.Fire
		}
	}
	return want != have
}

// readsHistory reports whether a rule's criteria read its series' window
// or age (#1985), or its owner's variables (#3255), which only a query
// reads: drifted cannot judge its series in memory, so a pass rejudges each
// one it touched (rejudgeSeries reads the history and leaves an agreeing
// series as it found it).
func (p *PG) readsHistory(r EventRule) bool {
	j, err := p.judges.judge(r)
	return err == nil && ((r.SampleWindow > 0 && j.ReadsWindow()) || j.ReadsAge() || j.ReadsVariables())
}

// ruleWork is one series a reconcile pass works, and what the scan read of it.
type ruleWork struct {
	key ruleSeries
	c   ruleCandidate
}

// reconcileWork orders a pass's work: the series that drifted first (each a
// disagreement found in memory), then the series held for a retry (in key
// order), then at most limit of the history readers' touched series. A
// history reader's rejudge mostly finds its series agreeing (the ingest
// judged the sample with its history when it landed), so it runs after the
// drift and the retries, and capped, so a fleet of windowed series cannot
// spend the pass's deadline first; one past the cap is rejudged by its next
// sample. A series in more than one list is worked once, at its first.
func reconcileWork(drifted []ruleCandidate, retry map[ruleSeries]int, rejudge []ruleCandidate, limit int) []ruleWork {
	var out []ruleWork
	seen := map[ruleSeries]bool{}
	add := func(k ruleSeries, c ruleCandidate) bool {
		if seen[k] {
			return false
		}
		seen[k] = true
		out = append(out, ruleWork{k, c})
		return true
	}
	keyOf := func(c ruleCandidate) ruleSeries { return ruleSeries{c.rule.ID, c.rule.Name, c.component, c.instance} }
	for _, c := range drifted {
		add(keyOf(c), c)
	}
	held := slices.SortedFunc(maps.Keys(retry), func(a, b ruleSeries) int {
		return cmp.Or(cmp.Compare(a.ruleID, b.ruleID), cmp.Compare(a.component, b.component), cmp.Compare(a.instance, b.instance))
	})
	for _, k := range held {
		add(k, ruleCandidate{rule: EventRule{ID: k.ruleID, Name: k.rule}, component: k.component, instance: k.instance})
	}
	for _, c := range rejudge {
		if limit <= 0 {
			break
		}
		if add(keyOf(c), c) {
			limit--
		}
	}
	return out
}

// Reconcile bounds (#928).
const (
	// RuleReconcileLookback is how many sample ids per lane a fresh state's
	// first pass reads back from the newest, rather than the whole history: a
	// restarted server can only have lost a race inside work that was in
	// flight around its start, which is far fewer samples than this.
	RuleReconcileLookback = 10_000
	// RuleReconcileRetries is how many passes a series whose correction keeps
	// failing is tried before it is dropped (and logged at error).
	RuleReconcileRetries = 3
	// ruleReconcileRetryCap bounds the series held for a retry at once; past
	// it, a new failure is logged and not held.
	ruleReconcileRetryCap = 1_000
	// ruleReconcileRejudgeCap bounds the history readers' touched series a
	// pass rejudges (#1985), each a transaction with its window read.
	ruleReconcileRejudgeCap = 200
)

// ruleSeries names one rule's series on one component and instance.
type ruleSeries struct{ ruleID, rule, component, instance string }

// RuleReconcileState is a reconcile loop's memory across passes: two marks,
// the floor a pass reads past and the newest ids the last pass read up to, and
// the series whose correction failed, with their failed tries. The floor
// trails the newest ids: a sample's id is taken when its insert runs but the
// sample is seen only at its commit, so the floor moves past an id only once
// every transaction that could own a sample at or below it has ended (the
// reconcile horizon, #3652). The zero value is a fresh loop. Not safe for
// concurrent passes; one loop owns it.
type RuleReconcileState struct {
	// Durable keeps the marks in Postgres (#3268): a fresh state resumes from
	// the marks the last completed pass stored, and a pass that completes
	// stores its own, so a server taking over the loop from a dead one reads
	// what that one had not. A state that is not durable starts from a
	// lookback from the newest sample, as a restarted server does.
	Durable bool
	// marks is the floor, then the newest ids the last pass read up to.
	marks   [2]RuleMark
	started bool
	retry   map[ruleSeries]int
	// horizon is each lane's passes whose newest id the floor cannot move to
	// yet, the property lane's then the metric lane's.
	horizon [2]reconcileHorizon
}

// lookback is the mark a fresh state's first pass reads past.
func lookback(to RuleMark) RuleMark {
	return RuleMark{Property: max(0, to.Property-RuleReconcileLookback), Metric: max(0, to.Metric-RuleReconcileLookback)}
}

// settle records one series' outcome: a success forgets it, a failure counts
// a try and drops the series (reported) once it has failed every retry or
// the retry set is full.
func (st *RuleReconcileState) settle(k ruleSeries, err error) (dropped bool) {
	if err == nil {
		delete(st.retry, k)
		return false
	}
	if st.retry == nil {
		st.retry = map[ruleSeries]int{}
	}
	tries := st.retry[k] + 1
	if tries >= RuleReconcileRetries || (st.retry[k] == 0 && len(st.retry) >= ruleReconcileRetryCap) {
		delete(st.retry, k)
		return true
	}
	st.retry[k] = tries
	return false
}

// ReconcileEventRules heals rule decisions lost to a race (#928): a rule
// enabled while a batch carrying its key was uncommitted (the prime cannot
// see the batch's sample, and the batch loaded its rules before the
// enable), or a judgment rolled back by a deadlock (the sample lands, the
// rule's action does not). Both leave a series whose newest sample landed
// past the last pass and whose rule state disagrees with it, so a pass reads
// only the series that took a sample past its mark, judges each enabled
// rule's state against its newest sample in memory, and opens a transaction
// only for one that drifted, plus any series held for a retry. When nothing
// drifted it costs two statements per lane with an enabled rule; a series no
// binding of the rule reaches is not drift.
//
// A pass reads every sample past the floor, so a sample whose transaction
// stays open while later passes read past higher ids is read once it commits
// (#3652). The floor moves to a pass's newest id once the reconcile horizon
// shows every transaction that could own a sample below it has ended, and it
// never trails the newest id by more than reconcileSpan.
//
// A fresh state starts RuleReconcileLookback ids back from the newest
// sample, not at the start of history. The marks always advance: a series
// whose correction fails is held in a bounded retry set and tried on its own
// for RuleReconcileRetries passes, never by rereading its range, so one
// series that keeps failing cannot widen every later pass.
func (p *PG) ReconcileEventRules(ctx context.Context, st *RuleReconcileState) error {
	// The newest metric id past the last pass's, found through the id block
	// range index (the metric table has no id btree, #1275); a fresh state
	// starts from the id sequence's last value, past which nothing can be.
	since := st.marks[1].Metric
	var resumed bool
	if !st.started && st.Durable {
		var err error
		if resumed, err = p.loadRuleMarks(ctx, st); err != nil {
			return err
		}
		if resumed {
			// A stored metric mark beyond the newest id (a restored database,
			// a reset sequence) is clamped to the sequence's last value, past
			// which no id can be: the marks read below returns the mark it
			// is given when nothing is newer, so it cannot clamp it itself.
			newest, err := p.metricSeqLast(ctx)
			if err != nil {
				return err
			}
			for i := range st.marks {
				st.marks[i].Metric = min(st.marks[i].Metric, newest)
			}
		}
		since = st.marks[1].Metric
	}
	if !st.started && !resumed {
		var err error
		if since, err = p.metricSeqLast(ctx); err != nil {
			return err
		}
		since = max(0, since-RuleReconcileLookback)
	}
	own, err := p.passTransaction(ctx)
	if err != nil {
		return err
	}
	var to RuleMark
	var xmin uint64
	if err := p.pool.QueryRow(ctx, ruleMarksSQL, since).Scan(&to.Property, &to.Metric, &xmin); err != nil {
		return fmt.Errorf("storage: rule reconcile marks: %w", err)
	}
	if !st.started {
		start := lookback(to)
		st.marks = [2]RuleMark{start, start}
		st.started = true
	}
	if resumed {
		// Marks stored past the newest id (a restored database, a reset
		// sequence) would hide every sample until the ids caught up.
		for i := range st.marks {
			st.marks[i] = RuleMark{Property: min(st.marks[i].Property, to.Property), Metric: min(st.marks[i].Metric, to.Metric)}
		}
	}
	// A pass reads at most one lookback span past the newer mark, so a long
	// outage cannot make it scan the whole range under its deadline (a
	// timeout saves nothing and the next pass would rescan it): the mark it
	// reaches is saved and successive passes catch up.
	to = RuleMark{Property: min(to.Property, st.marks[1].Property+RuleReconcileLookback), Metric: min(to.Metric, st.marks[1].Metric+RuleReconcileLookback)}
	from := st.marks[0].Min(st.marks[1])
	from = RuleMark{Property: max(from.Property, to.Property-reconcileSpan), Metric: max(from.Metric, to.Metric-reconcileSpan)}
	// The floor this pass moves to: the newest ids every transaction that
	// could own a sample at or below them has ended by, read from this pass's
	// snapshot, at most reconcileSpan behind. The pass reads from the floor
	// before it, so a sample that committed since the last pass, below this
	// floor, is read now.
	floor := RuleMark{
		Property: max(from.Property, st.horizon[0].pass(to.Property, xmin, own)),
		Metric:   max(from.Metric, st.horizon[1].pass(to.Metric, xmin, own)),
	}
	st.horizon[0].forget(floor.Property)
	st.horizon[1].forget(floor.Metric)
	days, err := p.metricLane(ctx, p.pool)
	if err != nil {
		return err
	}
	var drifted, rejudge []ruleCandidate
	for _, lane := range []struct {
		lane     rules.Lane
		from, to int64
	}{{rules.LaneProperty, from.Property, to.Property}, {rules.LaneMetric, from.Metric, to.Metric}} {
		if lane.to <= lane.from {
			continue
		}
		cands, err := ruleCandidates(ctx, p.pool, lane.lane, lane.from, lane.to, days)
		if err != nil {
			return err
		}
		for _, c := range cands {
			switch {
			case p.readsHistory(c.rule):
				rejudge = append(rejudge, c)
			case p.drifted(c):
				drifted = append(drifted, c)
			}
		}
	}
	for _, w := range reconcileWork(drifted, st.retry, rejudge, ruleReconcileRejudgeCap) {
		if ctx.Err() != nil {
			break // the pass's deadline: the retry set and the marks keep what is left
		}
		k, c := w.key, w.c
		err := p.reconcileSeries(ctx, c)
		if err != nil {
			slog.Warn("event rule reconcile could not correct a series; it will be retried", "facility", "rules", "rule", k.rule,
				"component", k.component, "instance", k.instance, "error", err.Error())
		}
		if st.settle(k, err) {
			slog.Error("event rule reconcile gave up on a series after its retries", "facility", "rules", "rule", k.rule,
				"component", k.component, "instance", k.instance, "tries", RuleReconcileRetries)
		}
	}
	st.marks = [2]RuleMark{floor, to}
	if st.Durable && ctx.Err() == nil {
		if err := p.saveRuleMarks(ctx, st); err != nil {
			return err
		}
	}
	return nil
}

// metricSeqLast is the metric id sequence's last value, the newest id a
// sample can have (0 before any).
func (p *PG) metricSeqLast(ctx context.Context) (int64, error) {
	var n int64
	if err := p.pool.QueryRow(ctx, `select coalesce(pg_sequence_last_value(pg_get_serial_sequence('public.metric', 'id')), 0)`).Scan(&n); err != nil {
		return 0, fmt.Errorf("storage: rule reconcile marks: %w", err)
	}
	return n, nil
}

// loadRuleMarks sets st's marks from the stored row and says whether there was
// one; a deployment's first pass finds none and starts from a lookback.
func (p *PG) loadRuleMarks(ctx context.Context, st *RuleReconcileState) (bool, error) {
	var m [2]RuleMark
	err := p.pool.QueryRow(ctx, `select older_property_id, older_metric_id, newer_property_id, newer_metric_id
		from rule_reconcile_mark`).Scan(&m[0].Property, &m[0].Metric, &m[1].Property, &m[1].Metric)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("storage: rule reconcile marks: %w", err)
	}
	st.marks, st.started = m, true
	return true, nil
}

// saveRuleMarks stores st's marks, for the pass that just completed: the
// floor in the older columns and the newest ids read in the newer (#3652). A
// server that resumes from them has no horizon, so it reads from the floor. A
// pass the context cut short stores nothing, so its marks are read again. Each
// mark only moves forward, so a lagging former holder's save cannot undo the
// survivor's.
func (p *PG) saveRuleMarks(ctx context.Context, st *RuleReconcileState) error {
	_, err := p.pool.Exec(ctx, `insert into rule_reconcile_mark (older_property_id, older_metric_id, newer_property_id, newer_metric_id)
		values ($1, $2, $3, $4)
		on conflict (only_row) do update set
			older_property_id = greatest(rule_reconcile_mark.older_property_id, excluded.older_property_id),
			older_metric_id = greatest(rule_reconcile_mark.older_metric_id, excluded.older_metric_id),
			newer_property_id = greatest(rule_reconcile_mark.newer_property_id, excluded.newer_property_id),
			newer_metric_id = greatest(rule_reconcile_mark.newer_metric_id, excluded.newer_metric_id), updated_at = now()`,
		st.marks[0].Property, st.marks[0].Metric, st.marks[1].Property, st.marks[1].Metric)
	if err != nil {
		return fmt.Errorf("storage: rule reconcile marks: %w", err)
	}
	return nil
}

// ruleMarksSQL reads a pass's upper marks ($1 the metric lane's lower one):
// the newest committed sample id on each lane, and the oldest transaction still
// running then, for the reconcile horizon.
const ruleMarksSQL = `select coalesce((select max(id) from property), 0),
			coalesce((select max(id) from metric where id > $1), $1), ` + oldestRunningSQL

// ruleCandidates reads, in one statement, every enabled rule's series on a
// lane that took a sample with an id in (from, to]: the newest sample of the
// series, whether the rule is firing there, and its
// streak.
func ruleCandidates(ctx context.Context, q querier, lane rules.Lane, from, to int64, days string) ([]ruleCandidate, error) {
	rows, err := q.Query(ctx, ruleCandidatesSQL(lane, days), string(lane), from, to)
	if err != nil {
		return nil, fmt.Errorf("storage: rule reconcile scan: %w", err)
	}
	defer rows.Close()
	var out []ruleCandidate
	for rows.Next() {
		var c ruleCandidate
		var raw, bound []byte
		rule, err := scanEventRuleTrailing(rows, &c.component, &c.instance, &raw, &c.inForce, &c.pending, &c.componentName, &c.componentType, &c.componentPorts, &bound)
		if err != nil {
			return nil, err
		}
		bs, err := decodeBindings(bound)
		if err != nil {
			return nil, err
		}
		// A series no binding reaches, or one an override disables, is not
		// the rule's to judge: not drift (#3252).
		r, on := effectiveRule(rule, levelsFor(bs, rule, c.instance))
		if !on {
			continue
		}
		obs, err := decodeObservers(c.component, c.instance, raw)
		if err != nil {
			return nil, err
		}
		c.rule, c.observers = r, observerValues(obs)
		out = append(out, c)
	}
	return out, rows.Err()
}

// ruleCandidatesSQL is ruleCandidates' statement on a lane ($1 the lane, $2
// and $3 the id window), days the metric lane's days (metricLane).
func ruleCandidatesSQL(lane rules.Lane, days string) string {
	table, typeTable, _ := laneTables(lane)
	touched := fmt.Sprintf(`select distinct s.component_id, s.%[2]s_id as type_id, s.instance
			from %[1]s s
			where s.id > $2 and s.id <= $3 and s.component_id is not null
			and s.%[2]s_id in (select t.id from %[2]s t join component_event_rule r on r.sample_key = t.name
				where r.enabled and r.sample_lane = $1)`, table, typeTable)
	if lane == rules.LaneMetric {
		// The series of the samples past the mark, read first and on their
		// own, so each day is reached through its id block range index,
		// which a finished day answers from its summaries alone (#1929),
		// and never through a series' whole day; then the component series
		// among them.
		touched = `select distinct s.owner_id as component_id, s.metric_type_id as type_id, s.instance
			from (select distinct series_id from metric where id > $2 and id <= $3) m
			join metric_series s on s.id = m.series_id
			where s.owner_kind = 'component'
			and s.metric_type_id in (select t.id from metric_type t join component_event_rule r on r.sample_key = t.name
				where r.enabled and r.sample_lane = $1)`
	}
	return fmt.Sprintf(`with touched as (
			%[6]s
		)
		select %[3]s, tc.component_id::text, tc.instance, n.value,
			(exists (select 1 from component_event_rule_firing c where c.rule_id = r.id and c.component_id = tc.component_id
				and c.instance = tc.instance)
			or exists (select 1 from alarm a where a.component_id = tc.component_id and a.cleared_at is null
				and %[5]s)),
			st.pending, comp.name, coalesce(ct.name, ''), `+networkPortsSQL("comp.id")+`, `+componentBindingsSQL("tc.component_id", "r.id")+`
		from touched tc
		join component comp on comp.id = tc.component_id
		left join product pr on pr.id = comp.product_id
		left join component_type ct on ct.id = pr.component_type_id
		join %[2]s t on t.id = tc.type_id
		join component_event_rule r on r.enabled and r.sample_lane = $1 and r.sample_key = t.name
		cross join lateral (%[4]s) n
		left join component_event_rule_state st on st.rule_id = r.id and st.component_id = tc.component_id and st.instance = tc.instance`,
		table, typeTable, ruleCols("r."), seriesNewestSQL(lane, "tc.component_id", "tc.type_id", "tc.instance", days),
		ruleAlarmOn("r.id", "tc.instance"), touched)
}

// reconcileSeries re-judges one drifted series in its own transaction,
// under the lock order newRuleEvaluator documents: the rule's row FOR SHARE,
// then the series lock, then (in stepRule) the health locks a raise or clear
// takes. It re-reads everything under those locks, since a sample, an edit
// or a sweep may have moved the series since the scan, and judges the newest
// sample as though it had just arrived; on a series that already agrees,
// that changes nothing.
func (p *PG) reconcileSeries(ctx context.Context, c ruleCandidate) error {
	return p.rejudgeSeries(ctx, c, false)
}

// rejudgeSeries is reconcileSeries, and with releaseEmpty a series left with
// no sample at all lets go of what the rule holds on it (its firing, the
// alarm with it, its streak): the boot heal's case, where a retirement took
// the only samples a firing stood on (ADR-1100).
func (p *PG) rejudgeSeries(ctx context.Context, c ruleCandidate, releaseEmpty bool) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin rule reconcile: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `set local lock_timeout = '2s'`); err != nil {
		return err
	}
	r, err := scanEventRule(tx.QueryRow(ctx, `select `+eventRuleCols+` from component_event_rule where id = $1 for share`, c.rule.ID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("storage: rule reconcile reread %s: %w", c.rule.Name, err)
	}
	if !r.Enabled {
		return nil
	}
	// A release may park the series' marks: they come before the series lock
	// (lockReleaseDue).
	if releaseEmpty {
		if err := lockReleaseDue(ctx, tx, c.component, []EventRule{r}, [][]string{{c.instance}}); err != nil {
			return err
		}
	}
	if err := lockAdvisory(ctx, tx, ruleSeriesLockKey(r.ID, c.component, c.instance)); err != nil {
		return err
	}
	m := newRuleMatcher(p, nil)
	o, err := m.ownerFacts(ctx, tx, c.component)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // the component is gone, and its series with it
	}
	if err != nil {
		return err
	}
	r, on := m.bound(r, o, c.instance)
	if !on {
		return nil
	}
	if _, err := p.judgeSeriesTx(ctx, tx, "", r, o, c.instance, releaseEmpty, clearCause{}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// judgeSeriesTx judges one series of a rule on a component as though its
// newest samples had just arrived, under the series lock the caller holds:
// on a series that already agrees that changes nothing. With release, a
// series left with no live sample lets go of what the rule holds on it (its
// firing, the alarm with it, carrying cause, and its streak), audited as
// actorID, and it reports that it did; but never while its instance is
// missing (instanceHeld), since a missing row holds its alarm (#2888,
// ADR-2877 point 5).
func (p *PG) judgeSeriesTx(ctx context.Context, tx pgx.Tx, actorID string, r EventRule, o *ruleOwner, instance string, release bool, cause clearCause) (bool, error) {
	newest, err := p.newestSamples(ctx, tx, r.SampleLane, r.SampleKey, o.comp.ID, instance)
	if err != nil {
		return false, err
	}
	if len(newest) == 0 {
		if !release {
			return false, nil
		}
		if held, err := instanceHeld(ctx, tx, o.comp.ID, instance, r.SampleKey); err != nil || held {
			return false, err
		}
		// The series' stored value outlives what the rule held on it: park a
		// due mark so the next landing evaluates it whatever its value, and
		// forget what the skip remembers of it. The mark before the
		// firing's end, whose health lock comes after the marks.
		if r.SampleLane == rules.LaneMetric {
			if _, err := tx.Exec(ctx, parkReleasedSQL, o.comp.ID, instance, r.SampleKey); err != nil {
				return false, fmt.Errorf("storage: rule %s park the released series on %s: %w", r.Name, o.comp.Name, err)
			}
		}
		p.evalMoved(tx, evalMove{released: []seriesMark{{lane: r.SampleLane, component: o.comp.ID, key: r.SampleKey, instance: instance}}})
		if err := p.endFiring(ctx, tx, actorID, r, &o.comp, instance, transitionSample{}, cause); err != nil {
			return false, err
		}
		if _, err := tx.Exec(ctx, `delete from component_event_rule_state where rule_id = $1::uuid and component_id = $2::uuid and instance = $3`,
			r.ID, o.comp.ID, instance); err != nil {
			return false, fmt.Errorf("storage: rule %s release streak on %s: %w", r.Name, o.comp.Name, err)
		}
		return true, nil
	}
	history, err := p.ruleHistory(ctx, tx, r, o, instance)
	if err != nil || history.waits {
		return false, err
	}
	action, _, value, holders := p.decideObservers(r, o, instance, observerValues(newest), history)
	now, err := dbNow(ctx, tx)
	if err != nil {
		return false, err
	}
	return false, p.stepRule(ctx, tx, r, &o.comp, instance, action, now, sampledBy(value, holders), nil)
}

// RuleEvaluationFailures are the running totals of event rule evaluations that
// failed at ingest and of those whose retry mark could not be written
// either (#3341); the server reports each window's difference.
func (p *PG) RuleEvaluationFailures() (evaluated, marked int64) {
	return p.evaluateFailed.Load(), p.markFailed.Load()
}
