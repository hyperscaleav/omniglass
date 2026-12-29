package storage

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// testOpening is the fire event of a rule no test stood up.
func testOpening(ctx context.Context, tx pgx.Tx, systemID string) alarmOpening {
	return alarmOpening{write: func(alarmID string, eventID int64) error {
		return writeSystemRuleEvent(ctx, tx, &SystemEventRule{Name: "test-rule"}, genericFireEvent, systemID, alarmID, nil, "", eventMark{id: eventID})
	}}
}

// ExportRaiseSystemAlarm raises a system's own alarm through the raise seam a
// standard rule uses (#3204), so a test of the owner arc, its health and its
// notifications need not stand a rule up. created is false when it landed on
// an open alarm of the same identity.
func (p *PG) ExportRaiseSystemAlarm(ctx context.Context, systemID string, spec SystemAlarmSpec) (*Alarm, bool, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	a, created, err := p.raiseSystemAlarmTx(ctx, tx, "", ownerRef{ID: systemID}, spec, testOpening(ctx, tx, systemID))
	if err != nil {
		return nil, false, err
	}
	return a, created, tx.Commit(ctx)
}

// ExportClearSystemAlarm clears a system's own alarm with a reason.
func (p *PG) ExportClearSystemAlarm(ctx context.Context, systemID, alarmID, reason string) (bool, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	ok, err := p.clearSystemAlarmTx(ctx, tx, "", ownerRef{ID: systemID}, alarmID, reason, reason)
	if err != nil {
		return false, err
	}
	return ok, tx.Commit(ctx)
}

// ExportDropStandardMarks makes this process lose its in-memory standard
// rule marks, as a crash between a commit and the mark would.
func (p *PG) ExportDropStandardMarks(drop bool) { p.dropStandardMarks.Store(drop) }

// ExportReconcileCounts is how many times this process's reconcile has read
// property rows, and how many systems it has marked.
func (p *PG) ExportReconcileCounts() (reads, marks int64) {
	return p.reconcileReads.Load(), p.reconcileMarks.Load()
}

// ExportSetEvaluationHook fails a system's standard-rule evaluation while h
// returns an error.
func (p *PG) ExportSetEvaluationHook(h func(systemID string) error) { p.evaluationHook = h }

// ExportEvaluateSystem evaluates one system's standard rules now.
func (p *PG) ExportEvaluateSystem(ctx context.Context, systemID string) error {
	return p.evaluateSystemRules(ctx, systemID, time.Now())
}

// ExportSystemIDByName resolves a system's id.
func (p *PG) ExportSystemIDByName(ctx context.Context, name string, id *string) error {
	return p.pool.QueryRow(ctx, `select id::text from system where name = $1`, name).Scan(id)
}

// ExportEvaluateSystemRules evaluates one system's rules now, as the sweep
// does, returning its error rather than logging it.
func (p *PG) ExportEvaluateSystemRules(ctx context.Context, systemID string, now time.Time) error {
	return p.evaluateSystemRules(ctx, systemID, now)
}

// ExportEvaluateSystemBatch evaluates systems' rules now as one set-based
// batch (evaluateSystemRulesBatchIn), as the batch evaluator does, returning
// its error.
func (p *PG) ExportEvaluateSystemBatch(ctx context.Context, systemIDs []string, now time.Time) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	writes := &streakWrites{}
	ctx = context.WithValue(ctx, streakWritesKey{}, writes)
	if err := p.evaluateSystemRulesBatchIn(ctx, tx, systemIDs, now); err != nil {
		return err
	}
	if err := writes.flushStreaks(ctx, tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// ExportSetRuleLockRoundHook runs h between the rounds in which an evaluation
// takes its rules' locks.
func (p *PG) ExportSetRuleLockRoundHook(h func(systemID string, round int)) { p.ruleLockRoundHook = h }

// ExportSystemRuleLockKey is the string a system event rule's evaluating lock
// hashes.
func ExportSystemRuleLockKey(ruleID string) string { return systemRuleLockKey(ruleID) }

// ExportSystemRuleNameLockKey is the string a system event rule name's lock
// hashes.
func ExportSystemRuleNameLockKey(name string) string { return systemRuleNameLockKey(name) }

// ExportSetEvaluationHolder makes o the process's evaluation holder (#3311), nil
// for soleHolder again.
func (p *PG) ExportSetEvaluationHolder(o EvaluationHolder) { p.holder = o }

// ExportEvalKeyOf is the evaluation key of an owner (#3311), as every evaluator
// resolves it.
func (p *PG) ExportEvalKeyOf(ctx context.Context, kind, id string) (EvalKey, error) {
	return evalKeyOf(ctx, p.pool, kind, id)
}

// ExportEvalKeySQL renders the evaluation key of an owner row through
// evalKeySQL, the form a claim filters on (#3311): kind, then the row's
// component, system and location ids ("" for none).
func (p *PG) ExportEvalKeySQL(ctx context.Context, kind, componentID, systemID, locationID string) (EvalKey, error) {
	var s string
	if err := p.pool.QueryRow(ctx, `select `+evalKeySQL("$1::text", "nullif($2, '')::uuid", "nullif($3, '')::uuid", "nullif($4, '')::uuid"),
		kind, componentID, systemID, locationID).Scan(&s); err != nil {
		return EvalKey{}, err
	}
	return parseEvalKey(s)
}

// ExportRaiseSystemAlarmAs raises a system alarm as a person, the way a rule
// edit's severity-on pass does (#3357).
func (p *PG) ExportRaiseSystemAlarmAs(ctx context.Context, actorID, systemID string, spec SystemAlarmSpec) (*Alarm, bool, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	a, created, err := p.raiseSystemAlarmTx(ctx, tx, actorID, ownerRef{ID: systemID}, spec, testOpening(ctx, tx, systemID))
	if err != nil {
		return nil, false, err
	}
	return a, created, tx.Commit(ctx)
}

// ExportClearSystemAlarmAs clears a system alarm as a person, the way a rule
// edit's severity-off pass does (#3357).
func (p *PG) ExportClearSystemAlarmAs(ctx context.Context, actorID, systemID, alarmID, reason string) (bool, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	ok, err := p.clearSystemAlarmTx(ctx, tx, actorID, ownerRef{ID: systemID}, alarmID, reason, reason)
	if err != nil {
		return false, err
	}
	return ok, tx.Commit(ctx)
}

// ExportSetHousekeepingEvery sets how often the pipeline's system pass reloads
// the rules' keys and reconciles lost marks.
func (p *PG) ExportSetHousekeepingEvery(d time.Duration) { p.eventPipeline().keepEvery = d }

// ExportFallbackAfterClaim claims every pending system calc mark in a
// transaction, as a batch does, then fails it into the per-mark fallback. It
// returns what the fallback served: marks the batch still locked would be
// passed over and serve nothing.
func (p *PG) ExportFallbackAfterClaim(ctx context.Context) (int, error) {
	e := newBatchEvaluator(p, EvaluatorOptions{}.withDefaults())
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `select 1 from `+systemCalc.pending+` for update`); err != nil {
		return 0, err
	}
	s, _, _, err := e.fallback(ctx, tx, heldKeys{all: true}, make([]calcClaim, 10), errors.New("poisoned batch"))
	return s, err
}

// ExportSetBindingWriteHook runs h in a system event rule binding's write
// once it holds its rule (#3655); an error fails the write.
func (p *PG) ExportSetBindingWriteHook(h func(ruleID string) error) { p.bindingWriteHook = h }

// ExportSetWideBindingWrites makes a binding write on a rule bound at the
// platform take the rule's evaluating lock exclusive, as before #3655.
func (p *PG) ExportSetWideBindingWrites(wide bool) { p.wideBindingWrites = wide }

// ExportForgetHealthSwitch has the gateway read the health switch again, for
// a test that sets it back to slots.
func (p *PG) ExportForgetHealthSwitch() { p.healthSwitched.Store(false) }

// ExportHealthSwitched reports whether the gateway holds health as coming
// from alarms alone, without reading the switch.
func (p *PG) ExportHealthSwitched() bool { return p.healthSwitched.Load() }

// ExportFailTheSwitchAfterItsRecompute makes the next flips fail after their
// recompute, before their commit, until called again with nil.
func (p *PG) ExportFailTheSwitchAfterItsRecompute(err error) { p.switchFailAfterRecompute = err }

// ExportRaiseSystemAlarmLate raises a system's own alarm in a transaction
// that starts, runs meanwhile, and only then raises: a batch that waited on
// a lock after it began.
func (p *PG) ExportRaiseSystemAlarmLate(ctx context.Context, systemID string, meanwhile func() SystemAlarmSpec) (*Alarm, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `select now()`); err != nil {
		return nil, err
	}
	a, _, err := p.raiseSystemAlarmTx(ctx, tx, "", ownerRef{ID: systemID}, meanwhile(), testOpening(ctx, tx, systemID))
	if err != nil {
		return nil, err
	}
	return a, tx.Commit(ctx)
}

// ExportOnSlotOverrideRead runs fn in every slot override write, after it
// reads the row it will replace.
func (p *PG) ExportOnSlotOverrideRead(fn func()) { p.slotOverrideRead = fn }

// ExportDueSystems is the systems a tick at now would evaluate.
func (p *PG) ExportDueSystems(ctx context.Context, now time.Time) ([]string, error) {
	return p.dueStandardSystems(ctx, tickTimes{planned: now, now: now}, false)
}

// ExportMarkStandardRulesDue writes systems' durable due marks in q, the
// caller's transaction, as a landing on a server that does not hold them does.
func (p *PG) ExportMarkStandardRulesDue(ctx context.Context, q txQuerier, systemIDs ...string) error {
	return p.markStandardRulesDue(ctx, q, systemIDs...)
}

// ExportLockHealthComponents takes the health locks of components on q, as the
// recompute that starts from them does.
func (p *PG) ExportLockHealthComponents(ctx context.Context, q txQuerier, ids ...string) error {
	_, err := lockHealthComponents(ctx, q, ids, 0)
	return err
}

// ExportLockHealth takes one owner's health lock on q, as a recompute does.
func (p *PG) ExportLockHealth(ctx context.Context, q txQuerier, kind, id string) error {
	return lockHealthOwner(ctx, q, kind, id)
}
