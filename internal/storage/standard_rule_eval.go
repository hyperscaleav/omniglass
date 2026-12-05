package storage

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/rules"
)

// Evaluating a standard rule (#3207, ADR-3200). A write that could move a
// system's standard rules marks the system due (system_event_rule_due, one row
// per system): a member's sample of a key a rule reads, found through the
// dispatch index from (component, key) to the systems whose rules read it,
// and a membership or declaration change. The rule sweep, on its tick, evaluates
// each due system once in a transaction of its own, however many samples
// marked it, and evaluates again a system whose streak's sustain has run. A
// component in no conforming system, or a key no rule reads, marks nothing,
// and a fleet is never swept.

var standardRuleMarks, standardRuleEvaluations atomic.Int64

// StandardRuleMarkCount is how many systems a write has marked due, so a test
// can prove a sample no rule reads does no standard-rule work.
func StandardRuleMarkCount() int64 { return standardRuleMarks.Load() }

// StandardRuleEvaluationCount is how many system evaluations the sweep has made.
func StandardRuleEvaluationCount() int64 { return standardRuleEvaluations.Load() }

// markStandardRulesDue marks systems that conform to a standard with rules
// due to have them evaluated.
func (p *PG) markStandardRulesDue(ctx context.Context, q txQuerier, systemIDs ...string) error {
	if len(systemIDs) == 0 {
		return nil
	}
	tag, err := q.Exec(ctx, `insert into system_event_rule_due (system_id)
		select s.id from system s where s.id = any($1::uuid[]) and s.standard_id is not null
		  and exists (select 1 from system_event_rule r where r.standard_id = s.standard_id)
		on conflict (system_id) do nothing`, systemIDs)
	if err != nil {
		return fmt.Errorf("storage: mark standard rules due: %w", err)
	}
	standardRuleMarks.Add(tag.RowsAffected())
	return nil
}

// noteSampledDue marks, once the batch commits, the systems whose standard
// rules read a key a member just reported. The hot path writes nothing: a
// batch with no key any standard rule reads (the process's key set,
// standardKeys) costs no statement at all, and one with such a key costs one
// read, the dispatch index probed per (component, key), the systems it
// finds held in memory until the commit and evaluated on the next sweep tick,
// once however many samples land. A system another process owns (#2617) is
// marked durably for its owner instead.
func (p *PG) noteSampledDue(ctx context.Context, q txQuerier, componentIDs, keys []string) error {
	if len(componentIDs) == 0 {
		return nil
	}
	read := p.standardKeys.reads()
	if read == nil {
		// Not loaded yet (a fresh process): load it once rather than skip,
		// on the batch's own connection (a second pool connection taken
		// inside an open transaction can exhaust the pool).
		if _, err := p.refreshStandardKeys(ctx, q); err != nil {
			return err
		}
		read = p.standardKeys.reads()
	}
	var comps, ks []string
	for i, k := range keys {
		if read[k] {
			comps, ks = append(comps, componentIDs[i]), append(ks, k)
		}
	}
	if len(comps) == 0 {
		return nil
	}
	rows, err := q.Query(ctx, `select distinct a.system_id::text
		from unnest($1::uuid[], $2::text[]) as t(component_id, key)
		join system_slot_assignment a on a.component_id = t.component_id
		join system s on s.id = a.system_id
		join system_slot sl on sl.id = a.slot_id and sl.owner_kind = 'standard' and sl.standard_id = s.standard_id
		join system_event_rule_read rr on rr.standard_id = s.standard_id and rr.slot_name = sl.name and rr.key = t.key`, comps, ks)
	if err != nil {
		return fmt.Errorf("storage: standard rule dispatch: %w", err)
	}
	systems, err := scanNames(rows, "standard rule dispatch")
	if err != nil || len(systems) == 0 {
		return err
	}
	var owned, elsewhere []string
	for _, id := range systems {
		if _, ok := p.evaluationOwner().Owns(id); ok {
			owned = append(owned, id)
		} else {
			elsewhere = append(elsewhere, id)
		}
	}
	if len(elsewhere) > 0 {
		if err := p.markStandardRulesDue(ctx, q, elsewhere...); err != nil {
			return err
		}
	}
	mark := func() {
		if p.dropStandardMarks.Load() {
			return
		}
		standardRuleMarks.Add(int64(len(owned)))
		p.standardDue.add(owned...)
	}
	if c, ok := q.(interface{ Conn() *pgx.Conn }); ok && p.changes != nil {
		p.changes.afterCommit(c.Conn(), mark)
		return nil
	}
	mark()
	return nil
}

// dueSet is the systems this process marked due in memory, drained by its
// sweep.
type dueSet struct {
	mu  sync.Mutex
	ids map[string]bool
}

func (d *dueSet) add(ids ...string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.ids == nil {
		d.ids = map[string]bool{}
	}
	for _, id := range ids {
		d.ids[id] = true
	}
}

func (d *dueSet) drain() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]string, 0, len(d.ids))
	for id := range d.ids {
		out = append(out, id)
	}
	d.ids = nil
	return out
}

// keySet is the keys any standard rule reads, held by the process so a
// batch no rule reads costs nothing. It is refreshed after a rule write in
// this process and on every sweep tick; a key it gained since the last
// refresh (a rule another process wrote) marks every system whose rules read
// it, so a sample landed while the set was stale is evaluated anyway.
type keySet struct {
	mu     sync.RWMutex
	keys   map[string]bool
	loaded bool
}

func (k *keySet) reads() map[string]bool {
	k.mu.RLock()
	defer k.mu.RUnlock()
	if !k.loaded {
		return nil
	}
	return k.keys
}

// refreshStandardKeys reloads the key set, returning the keys it gained.
func (p *PG) refreshStandardKeys(ctx context.Context, q querier) ([]string, error) {
	var keys []string
	if err := q.QueryRow(ctx, `select coalesce(array_agg(distinct key), '{}') from system_event_rule_read`).Scan(&keys); err != nil {
		return nil, fmt.Errorf("storage: standard rule keys: %w", err)
	}
	next := make(map[string]bool, len(keys))
	for _, k := range keys {
		next[k] = true
	}
	p.standardKeys.mu.Lock()
	var gained []string
	if p.standardKeys.loaded {
		for k := range next {
			if !p.standardKeys.keys[k] {
				gained = append(gained, k)
			}
		}
	}
	p.standardKeys.keys, p.standardKeys.loaded = next, true
	p.standardKeys.mu.Unlock()
	return gained, nil
}

// EvaluationOwner decides which process evaluates a system's standard rules (#3207).
// Owns reports whether this process does, and the epoch of that ownership:
// a cache entry is good only within the epoch it was made in, so an
// ownership change makes every entry a miss. Partitioned ownership across
// replicas is #2617; today one server owns every system for its lifetime.
type EvaluationOwner interface {
	Owns(systemID string) (epoch uint64, ok bool)
}

// soleOwner is today's ownership: this process owns every system, its epoch
// fixed when the process started.
type soleOwner struct{ epoch uint64 }

func (o soleOwner) Owns(string) (uint64, bool) { return o.epoch, true }

var processEpoch = uint64(time.Now().UnixNano())

func (p *PG) evaluationOwner() EvaluationOwner {
	if p.owner != nil {
		return p.owner
	}
	return soleOwner{epoch: processEpoch}
}

// clearReplacedTx clears, with reason replaced, the open system alarms of a
// system that name a member leaving one of its slots: the old member's alarm
// is not the new one's (the architect's ruling of 2026-12-05).
func (p *PG) clearReplacedTx(ctx context.Context, tx pgx.Tx, actorID, systemID, componentID string) error {
	// The system's evaluating lock before any alarm row: a evaluation holds it
	// across raises that take the health lock, so taking an alarm row first
	// and the health lock second would deadlock with it.
	if err := lockAdvisory(ctx, tx, standardRulesSystemLockKey(systemID)); err != nil {
		return err
	}
	if err := lockSystemStandardsShared(ctx, tx, systemID); err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `select distinct a.id::text from alarm a join alarm_slot s on s.alarm_id = a.id
		where a.system_id = $1::uuid and a.cleared_at is null and s.component_id = $2::uuid order by 1`, systemID, componentID)
	if err != nil {
		return fmt.Errorf("storage: alarms naming a leaving member: %w", err)
	}
	ids, err := scanNames(rows, "alarms naming a leaving member")
	if err != nil {
		return err
	}
	for _, id := range ids {
		if _, err := p.clearSystemAlarmTx(ctx, tx, actorID, ownerRef{ID: systemID}, id, ClearReasonReplaced, "its member left the slot"); err != nil {
			return err
		}
	}
	return nil
}

// SweepStandardRules evaluates every system marked due, and every system whose
// pending streak's sustain has run by now, each in a transaction of its own.
// A system that fails to evaluate is logged and evaluated again when next marked.
func (p *PG) SweepStandardRules(ctx context.Context, now time.Time) error {
	// The key set first: a key a rule gained elsewhere marks the systems
	// whose rules read it.
	gained, err := p.refreshStandardKeys(ctx, p.pool)
	if err != nil {
		return err
	}
	if len(gained) > 0 {
		if _, err := p.pool.Exec(ctx, `insert into system_event_rule_due (system_id)
			select distinct s.id from system_event_rule_read rr join system s on s.standard_id = rr.standard_id
			where rr.key = any($1::text[]) on conflict (system_id) do nothing`, gained); err != nil {
			return fmt.Errorf("storage: mark systems for gained keys: %w", err)
		}
	}
	// The reconcile: a mark lost between a sample's commit and this process
	// noting it (a crash, a dropped hook) costs a tick, never an alarm. The
	// systems whose members' read keys changed since the watermark are evaluated
	// again; one read over the property rows landed since the last tick.
	if err := p.reconcileStandardMarks(ctx); err != nil {
		return err
	}
	// The durable marks are read here and spent by the evaluation that
	// commits (evaluateSystemRules deletes its own), so a failed evaluation,
	// or a system another process owns, keeps its mark for a later tick.
	rows, err := p.pool.Query(ctx, `
		select system_id::text from system_event_rule_due
		union
		select distinct st.system_id::text from system_event_rule_state st join system_event_rule r on r.id = st.rule_id
		where r.enabled and st.since + make_interval(secs => case when st.pending = 'fire' then r.fire_sustain_seconds else r.clear_sustain_seconds end) <= $1`, now)
	if err != nil {
		return fmt.Errorf("storage: standard rule sweep: %w", err)
	}
	ids, err := scanNames(rows, "standard rule sweep")
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, id := range ids {
		seen[id] = true
	}
	for _, id := range p.standardDue.drain() {
		if !seen[id] {
			ids = append(ids, id)
		}
	}
	for _, id := range ids {
		if _, ok := p.evaluationOwner().Owns(id); !ok {
			continue
		}
		if err := p.evaluateSystemRules(ctx, id, now); err != nil {
			// Its durable mark, if any, was not spent; an in-memory one
			// was drained above, so it is marked again for the next tick.
			p.standardDue.add(id)
			slog.Warn("standard rule evaluation failed; evaluated again on the next tick", "facility", "rules", "system", id, "error", err.Error())
		}
	}
	return nil
}

// standardEvaluators caches a rule's compiled evaluate by its id and version.
var standardEvaluators sync.Map // rule id @ updated_at -> *rules.StandardEvaluator

type evaluatedRule struct {
	StandardRule
	evaluate *rules.StandardEvaluator
}

// standardRulesSystemLockKey serializes one system's evaluations with each
// other and with an unassign clearing its member's alarms.
func standardRulesSystemLockKey(systemID string) string { return "standard-rules:" + systemID }

// standardRulesLockKey is a standard's evaluating lock: every evaluation of a
// system built to it holds it shared, and a rule edit or delete holds it
// exclusive before it locks the rule row or any alarm. A raise's foreign key
// takes a share lock on its rule's row, so an edit holding that row while a
// evaluation waits for it, and waiting itself for the evaluation's health lock,
// is the other half of the deadlock this lock rules out.
func standardRulesLockKey(standardID string) string { return "standard-rules-of:" + standardID }

func lockStandardRulesShared(ctx context.Context, tx pgx.Tx, standardID string) error {
	if _, err := tx.Exec(ctx, `select pg_advisory_xact_lock_shared(hashtextextended($1, 0))`, standardRulesLockKey(standardID)); err != nil {
		return fmt.Errorf("storage: share the evaluating lock of standard %s: %w", standardID, err)
	}
	return nil
}

// lockSystemStandardsShared takes, shared and in id order, the evaluation
// lock of every standard whose rules can have an alarm open on a system: its
// current standard, and the standard of any open alarm's rule (an alarm left
// by a standard the system no longer conforms to). A writer that clears a
// system's standard-rule alarms takes it right after the system's lock, so it
// serializes with a rule edit or delete (which holds one standard's lock
// exclusive before any alarm row) instead of taking alarm rows and the health
// lock in the edit's opposite order.
func lockSystemStandardsShared(ctx context.Context, tx pgx.Tx, systemID string) error {
	rows, err := tx.Query(ctx, `select standard_id::text from system where id = $1::uuid and standard_id is not null
		union
		select r.standard_id::text from alarm a join system_event_rule r on r.id = a.system_event_rule_id
		where a.system_id = $1::uuid and a.cleared_at is null
		order by 1`, systemID)
	if err != nil {
		return fmt.Errorf("storage: standards of system %s: %w", systemID, err)
	}
	ids, err := scanNames(rows, "standards of a system")
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := lockStandardRulesShared(ctx, tx, id); err != nil {
			return err
		}
	}
	return nil
}

// standardRuleDedup is a binding's alarm identity: the rule and each read
// slot's member.
func standardRuleDedup(ruleID, identity string) string {
	return "standard-rule:" + ruleID + ":" + identity
}

// evaluateSystemRules evaluates one system's standard rules in a transaction of
// its own: each enabled rule's bindings (one per member of a multi-member
// slot), each binding's streak stepped by its decision, alarms raised and
// cleared as streaks take effect. Open alarms whose binding is gone (a
// member left its slot) clear as replaced; those whose rule no longer evaluates
// the system (disabled, deleted, the system's standard changed) as rule.
// Lock order: the system's evaluating lock, then its standard's evaluating lock
// shared, then alarm rows and the health locks a raise or clear takes, in
// whatever order the rules interleave them. Every other writer that clears a
// standard rule's alarm therefore takes one of the evaluating locks before any
// alarm row: a rule edit takes its standard's exclusive, an unassign the
// system's (#3200 review, blocking finding 1).
func (p *PG) evaluateSystemRules(ctx context.Context, systemID string, now time.Time) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin standard rule evaluation: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := lockAdvisory(ctx, tx, standardRulesSystemLockKey(systemID)); err != nil {
		return err
	}
	if err := lockSystemStandardsShared(ctx, tx, systemID); err != nil {
		return err
	}
	if p.evaluationHook != nil {
		if err := p.evaluationHook(systemID); err != nil {
			return err
		}
	}
	// This evaluation spends the system's durable mark; it commits with it,
	// so a failure leaves the mark for the next tick.
	if _, err := tx.Exec(ctx, `delete from system_event_rule_due where system_id = $1::uuid`, systemID); err != nil {
		return fmt.Errorf("storage: spend the standard rule mark of %s: %w", systemID, err)
	}
	standardRuleEvaluations.Add(1)
	sys := ownerRef{ID: systemID}
	var stdID *string
	if err := tx.QueryRow(ctx, `select standard_id::text from system where id = $1::uuid`, systemID).Scan(&stdID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return fmt.Errorf("storage: standard of %s: %w", systemID, err)
	}
	var evaluated []evaluatedRule
	if stdID != nil {
		if evaluated, err = p.enabledEvaluators(ctx, tx, *stdID); err != nil {
			return err
		}
	}
	type openAlarm struct{ id, ruleID string }
	opens := map[string]openAlarm{}
	rows, err := tx.Query(ctx, `select id::text, coalesce(system_event_rule_id::text, ''), dedup_key from alarm
		where system_id = $1::uuid and cleared_at is null and dedup_key like 'standard-rule:%'`, systemID)
	if err != nil {
		return fmt.Errorf("storage: open standard rule alarms of %s: %w", systemID, err)
	}
	for rows.Next() {
		var a openAlarm
		var key string
		if err := rows.Scan(&a.id, &a.ruleID, &key); err != nil {
			rows.Close()
			return err
		}
		opens[key] = a
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	// A rule that explains others is evaluated first, so its alarm is open
	// when the alarms it explains raise.
	sort.SliceStable(evaluated, func(i, j int) bool { return len(evaluated[i].Explains) > 0 && len(evaluated[j].Explains) == 0 })
	seen := map[string]bool{}
	evaluating := map[string]bool{}
	if len(evaluated) > 0 {
		slots, err := p.systemRuleSlots(ctx, tx, systemID)
		if err != nil {
			return err
		}
		for _, r := range evaluated {
			evaluating[r.ID] = true
			values, err := p.memberValues(ctx, tx, componentIDsOf(r.evaluate, slots), r.evaluate)
			if err != nil {
				return err
			}
			for _, b := range bindingsOf(r.evaluate, slots, values) {
				if len(b.members) < len(r.evaluate.SlotsRead()) {
					continue // a read slot with no member: no binding, nothing to evaluate
				}
				identity := b.identity(r.evaluate.SlotsRead())
				key := standardRuleDedup(r.ID, identity)
				seen[key] = true
				action := rules.Hold
				if b.missing == "" {
					a, _, err := r.evaluate.Decide(b.values)
					if err != nil {
						slog.Warn("standard rule could not evaluate a binding", "facility", "rules", "rule", r.Name, "system", systemID, "error", err.Error())
					} else {
						action = a
					}
				}
				if err := p.stepStandardRule(ctx, tx, sys, r, b, identity, opens[key].id, action, now); err != nil {
					return err
				}
			}
		}
	}
	for key, a := range opens {
		switch {
		case seen[key]:
		case evaluating[a.ruleID]:
			if _, err := p.clearSystemAlarmTx(ctx, tx, "", sys, a.id, ClearReasonReplaced, "its member left the slot"); err != nil {
				return err
			}
		default:
			if _, err := p.clearSystemAlarmTx(ctx, tx, "", sys, a.id, ClearReasonRule, "its rule no longer evaluates this system"); err != nil {
				return err
			}
		}
	}
	if err := p.correlateSystemAlarms(ctx, tx, sys); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `delete from system_event_rule_state where system_id = $1::uuid
		and not ('standard-rule:' || rule_id::text || ':' || identity = any($2::text[]))`, systemID, keysOfSet(seen)); err != nil {
		return fmt.Errorf("storage: drop stale standard rule streaks: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: commit standard rule evaluation: %w", err)
	}
	return nil
}

func keysOfSet(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// enabledEvaluators loads a standard's enabled rules with their evaluates, compiled
// once per rule version; a rule that no longer compiles evaluates nothing.
func (p *PG) enabledEvaluators(ctx context.Context, tx pgx.Tx, standardID string) ([]evaluatedRule, error) {
	rows, err := tx.Query(ctx, `select `+standardRuleCols+` from system_event_rule r join standard s on s.id = r.standard_id
		where r.standard_id = $1::uuid and r.enabled order by r.name`, standardID)
	if err != nil {
		return nil, fmt.Errorf("storage: enabled standard rules: %w", err)
	}
	var rs []StandardRule
	for rows.Next() {
		r, err := scanStandardRule(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		rs = append(rs, *r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var spec *rules.StandardEnvSpec
	var out []evaluatedRule
	for _, r := range rs {
		cacheKey := r.ID + "@" + r.UpdatedAt.String()
		if j, ok := standardEvaluators.Load(cacheKey); ok {
			out = append(out, evaluatedRule{r, j.(*rules.StandardEvaluator)})
			continue
		}
		if spec == nil {
			s, err := standardEnvSpec(ctx, tx, standardID)
			if err != nil {
				return nil, err
			}
			spec = &s
		}
		j, err := rules.CompileStandard(*spec, r.FireCriteria, r.ClearCriteria)
		if err != nil {
			slog.Warn("standard rule does not compile; it evaluates nothing", "facility", "rules", "rule", r.Name, "error", err.Error())
			continue
		}
		standardEvaluators.Store(cacheKey, j)
		out = append(out, evaluatedRule{r, j})
	}
	return out, nil
}

// stepStandardRule advances one binding's streak by a decision and applies
// whatever takes effect: an action already in force (fire while open, clear
// while not) breaks any contrary streak and does nothing.
func (p *PG) stepStandardRule(ctx context.Context, tx pgx.Tx, sys ownerRef, r evaluatedRule, b ruleBinding, identity, openID string, action rules.Action, now time.Time) error {
	var prev rules.Streak
	var pending string
	var since time.Time
	err := tx.QueryRow(ctx, `select pending, since from system_event_rule_state where rule_id = $1::uuid and system_id = $2::uuid and identity = $3`,
		r.ID, sys.ID, identity).Scan(&pending, &since)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		return fmt.Errorf("storage: read standard rule streak: %w", err)
	default:
		prev = rules.Streak{Pending: rules.Clear, Since: since}
		if pending == "fire" {
			prev.Pending = rules.Fire
		}
	}
	inForce := openID != ""
	if (action == rules.Fire && inForce) || (action == rules.Clear && !inForce) {
		action = rules.Hold
	}
	next, effect := rules.Step(prev, action, now, r.FireSustain, r.ClearSustain)
	if next.Pending != prev.Pending || !next.Since.Equal(prev.Since) {
		if next.Pending == rules.Hold {
			if _, err := tx.Exec(ctx, `delete from system_event_rule_state where rule_id = $1::uuid and system_id = $2::uuid and identity = $3`,
				r.ID, sys.ID, identity); err != nil {
				return fmt.Errorf("storage: end standard rule streak: %w", err)
			}
		} else if _, err := tx.Exec(ctx, `insert into system_event_rule_state (rule_id, system_id, identity, pending, since)
			values ($1::uuid, $2::uuid, $3, $4, $5)
			on conflict (rule_id, system_id, identity) do update set pending = excluded.pending, since = excluded.since`,
			r.ID, sys.ID, identity, pendingWord(next.Pending), next.Since); err != nil {
			return fmt.Errorf("storage: save standard rule streak: %w", err)
		}
	}
	switch effect {
	case rules.Fire:
		slots := make([]AlarmSlot, 0, len(b.members))
		for _, s := range r.evaluate.SlotsRead() {
			slots = append(slots, AlarmSlot{Slot: s, ComponentID: b.members[s].componentID})
		}
		id := r.ID
		// An open alarm of a rule that explains this one, on a slot and
		// member both name, is its root (#3209), set before the raise's
		// notifications so they are written suppressed.
		root, err := explainingRoot(ctx, tx, sys.ID, r.Name, slots)
		if err != nil {
			return err
		}
		_, _, err = p.raiseSystemAlarmTx(ctx, tx, "", sys, SystemAlarmSpec{Severity: r.Severity, Message: standardRuleMessage(r.StandardRule),
			DedupKey: standardRuleDedup(r.ID, identity), Slots: slots, StandardRuleID: &id, RootAlarmID: root})
		return err
	case rules.Clear:
		_, err := p.clearSystemAlarmTx(ctx, tx, "", sys, openID, ClearReasonResolved, "its rule's clear held")
		return err
	}
	return nil
}

// standardRuleMessage is a rule's alarm message: its message, else its label,
// else its name.
func standardRuleMessage(r StandardRule) string {
	for _, m := range []string{r.Message, r.Label, r.Name} {
		if strings.TrimSpace(m) != "" {
			return m
		}
	}
	return r.Name
}

// reconcileStandardMarks marks every system whose standard rules read a
// property a member reported since the watermark, and moves the watermark.
// A fresh process starts from the newest row less a margin, so a mark the
// process before it lost is caught too.
func (p *PG) reconcileStandardMarks(ctx context.Context) error {
	wm := p.standardWatermark.Load()
	if wm == 0 {
		// A fresh process: start from the newest row less a margin, which
		// a mark the process before it lost falls inside.
		if err := p.pool.QueryRow(ctx, `select coalesce(max(id), 0) - 100000 from property`).Scan(&wm); err != nil {
			return fmt.Errorf("storage: reconcile watermark: %w", err)
		}
		if wm < 0 {
			wm = 0
		}
	}
	var next int64
	var systems []string
	if err := p.pool.QueryRow(ctx, `
		with fresh as (
			select p.id, p.component_id, t.name as key from property p join property_type t on t.id = p.property_type_id
			where p.id > $1 and p.component_id is not null and p.provenance = 'observed'
		)
		select coalesce((select max(id) from fresh), $1),
			coalesce((select array_agg(distinct a.system_id::text) from fresh f
				join system_slot_assignment a on a.component_id = f.component_id
				join system s on s.id = a.system_id
				join system_slot sl on sl.id = a.slot_id and sl.owner_kind = 'standard' and sl.standard_id = s.standard_id
				join system_event_rule_read rr on rr.standard_id = s.standard_id and rr.slot_name = sl.name and rr.key = f.key), '{}')`,
		wm).Scan(&next, &systems); err != nil {
		return fmt.Errorf("storage: standard rule reconcile: %w", err)
	}
	p.standardWatermark.Store(next)
	p.standardDue.add(systems...)
	return nil
}

// explainingRoot is the root the open alarm on the system whose rule
// explains the rule named, on a slot and member the new alarm names too,
// stands under: that alarm itself, or, when it is an unpromoted consequence
// in a chain (root explains mid explains leaf), its own root while that root
// is open; a cleared root leaves the explainer itself as the root. The
// earliest explainer; "" for none.
func explainingRoot(ctx context.Context, q querier, systemID, rule string, slots []AlarmSlot) (string, error) {
	names, comps := make([]string, len(slots)), make([]string, len(slots))
	for i, s := range slots {
		names[i], comps[i] = s.Slot, s.ComponentID
	}
	var root string
	err := q.QueryRow(ctx, `select (case when a.promoted_at is null and ra.cleared_at is null and ra.id is not null then ra.id else a.id end)::text
		from alarm a
		left join alarm ra on ra.id = a.root_alarm_id
		join system_event_rule sr on sr.id = a.system_event_rule_id
		join alarm_slot x on x.alarm_id = a.id
		join unnest($3::text[], $4::uuid[]) as t(slot, comp) on t.slot = x.slot_name and t.comp = x.component_id
		where a.system_id = $1::uuid and a.cleared_at is null and $2 = any(sr.explains)
		order by a.raised_at, a.id limit 1`, systemID, rule, names, comps).Scan(&root)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("storage: explaining root: %w", err)
	}
	return root, nil
}

// correlateSystemAlarms keeps the system's alarms' roots true (#3209, onto
// ADR-2895's model): an open alarm a rule explains, with no root, is adopted
// by the explaining alarm that opened after it; one whose root cleared is
// re-rooted under another explaining alarm still open, or else promoted, a
// root of its own, audited and announced as raised. Health is recomputed when
// a cause moved.
func (p *PG) correlateSystemAlarms(ctx context.Context, tx pgx.Tx, sys ownerRef) error {
	rows, err := tx.Query(ctx, `select a.id::text, sr.name, coalesce(r.cleared_at is not null, false), a.root_alarm_id is not null,
			coalesce(array_agg(x.slot_name) filter (where x.slot_name is not null), '{}'),
			coalesce(array_agg(coalesce(x.component_id::text, '')) filter (where x.slot_name is not null), '{}')
		from alarm a join system_event_rule sr on sr.id = a.system_event_rule_id
		left join alarm r on r.id = a.root_alarm_id
		left join alarm_slot x on x.alarm_id = a.id
		where a.system_id = $1::uuid and a.cleared_at is null and a.promoted_at is null
		group by a.id, sr.name, r.cleared_at
		order by a.raised_at, a.id`, sys.ID)
	if err != nil {
		return fmt.Errorf("storage: system alarms to correlate: %w", err)
	}
	type cand struct {
		id, rule     string
		rootCleared  bool
		rooted       bool
		slots, comps []string
	}
	var cs []cand
	for rows.Next() {
		var c cand
		if err := rows.Scan(&c.id, &c.rule, &c.rootCleared, &c.rooted, &c.slots, &c.comps); err != nil {
			rows.Close()
			return err
		}
		cs = append(cs, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	moved := false
	for _, c := range cs {
		if c.rooted && !c.rootCleared {
			continue
		}
		slots := make([]AlarmSlot, len(c.slots))
		for i := range c.slots {
			slots[i] = AlarmSlot{Slot: c.slots[i], ComponentID: c.comps[i]}
		}
		root, err := explainingRoot(ctx, tx, sys.ID, c.rule, slots)
		if err != nil {
			return err
		}
		if root == c.id {
			root = ""
		}
		switch {
		case root != "":
			if _, err := tx.Exec(ctx, `update alarm set root_alarm_id = $2::uuid, updated_at = now() where id = $1::uuid`, c.id, root); err != nil {
				return fmt.Errorf("storage: root system alarm %s: %w", c.id, err)
			}
			moved = true
		case c.rooted:
			// Its root cleared and nothing else explains it: a root of its own.
			if _, err := tx.Exec(ctx, `update alarm set promoted_at = now(), updated_at = now() where id = $1::uuid`, c.id); err != nil {
				return fmt.Errorf("storage: promote system alarm %s: %w", c.id, err)
			}
			alarmID := c.id
			if err := writeAuditRes(ctx, tx, "", "promote", "alarm", alarmID, map[string]any{"promoted_at": nil},
				map[string]any{"system": sys.ID, "Message": ConsequencePromoted}); err != nil {
				return err
			}
			if err := p.queueSystemNotificationsTx(ctx, tx, sys.ID, c.id, TransitionRaised); err != nil {
				return err
			}
			moved = true
		}
	}
	// A mid rule evaluated before its own explainer raised unrooted and its
	// consequences were rooted under it; rooting it since leaves them two
	// levels deep. Lift each onto its root's root until none is (a root is
	// never itself rooted, so a chain lifts in as many passes as it is long).
	for range 8 {
		tag, err := tx.Exec(ctx, `update alarm c set root_alarm_id = r.root_alarm_id, updated_at = now()
			from alarm r join alarm rr on rr.id = r.root_alarm_id and rr.cleared_at is null
			where c.root_alarm_id = r.id and r.promoted_at is null
			and c.system_id = $1::uuid and c.cleared_at is null and c.promoted_at is null and r.root_alarm_id <> c.id`, sys.ID)
		if err != nil {
			return fmt.Errorf("storage: lift chained system alarms: %w", err)
		}
		if tag.RowsAffected() == 0 {
			break
		}
		moved = true
	}
	if moved {
		return p.recomputeChain(ctx, tx, nil, []ownerRef{sys}, nil)
	}
	return nil
}
