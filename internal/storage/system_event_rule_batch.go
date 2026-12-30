package storage

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/rules"
)

// Evaluating a batch of systems' event rules in one transaction (#3356,
// ADR-3359). evaluateSystemRulesIn's work, with each read it makes of one
// system made once for the batch: the systems' standards, the bindings
// reaching them, what their rules hold, their slots with members, the values
// of the keys the bound rules read, and their streaks. The locks are taken
// per statement rather than per system (the systems' evaluating locks, then
// every rule's shared, each in id order), the due marks are spent in one
// statement before anything is read, and the alarm correlation reads
// and lifts once for the batch. A transition (a rule firing or ending on a fill) still writes its own rows,
// as the set-based writes of #3351 will batch. Lock order is the one
// evaluateSystemRules documents: a batch never waits for a lock of a level
// above one it holds, and takes a rule's evaluating lock only in the one
// sorted round, so a rule a binding added meanwhile is evaluated on the next
// tick (its system kept due).

// systemBatch is what a batch of systems reads before it evaluates any.
type systemBatch struct {
	standards map[string]string                        // system -> standard id ("" for none)
	by        map[string]map[string][]systemBindingRow // system -> rule -> bindings reaching it
	held      map[string]map[string]heldFill           // system -> alarm identity -> what a rule holds
	rules     map[string]SystemEventRule               // rule id -> rule
	slots     map[string]map[string]*ruleSlot          // system -> slot name -> slot
	values    map[string]map[string]map[string]string  // component -> key -> instance -> value
	own       map[string]map[string]string             // system -> key -> its own value the rules read
	vars      map[string]map[string]float64            // system -> number variables the rules read
	lost      removedValues                            // the values of those that were removed
	managers  *managerSink                             // the managing component behind each value read (#3633)
}

// evaluateSystemRulesBatchIn evaluates the rules of systems (sorted, no
// repeats) in tx, as evaluateSystemRulesIn does each one. The caller has put
// a streakWrites on ctx and flushes it before it commits.
func (p *PG) evaluateSystemRulesBatchIn(ctx context.Context, tx pgx.Tx, systems []string, now time.Time) error {
	if len(systems) == 0 {
		return nil
	}
	writes := streakWritesFrom(ctx)
	if writes == nil {
		return fmt.Errorf("storage: a system batch is evaluated with its streak writes held")
	}
	// Level 2: every system's evaluating lock, in id order, one statement.
	keys := make([]string, len(systems))
	for i, id := range systems {
		keys[i] = standardRulesSystemLockKey(id)
	}
	if _, err := tx.Exec(ctx, `select pg_advisory_xact_lock(hashtextextended(k, 0)) from unnest($1::text[]) as k`, keys); err != nil {
		return fmt.Errorf("storage: lock %d systems' rules: %w", len(systems), err)
	}
	// Ownership again, under the locks (#3311): a system handed off since the
	// tick read it is its new holder's, marked due for that holder, durably.
	var mine, elsewhere []string
	for _, id := range systems {
		if _, ok := p.evaluationHolder().Holds(SystemKey(id)); ok {
			mine = append(mine, id)
		} else {
			elsewhere = append(elsewhere, id)
		}
	}
	if p.evaluationHook != nil {
		for _, id := range mine {
			if err := p.evaluationHook(id); err != nil {
				return err
			}
		}
	}
	if len(mine) == 0 {
		// Nothing here to evaluate.
		return p.markStandardRulesDue(ctx, tx, elsewhere...)
	}
	b := &systemBatch{}
	var err error
	// This evaluation spends the systems' durable marks; it commits with them,
	// so a failure leaves the marks for the next tick. It deletes only the
	// marks it sees, before it reads anything else of the systems, so a mark
	// from a write not yet committed outlives it and the next tick reads that
	// write's values (evaluateSystemRulesIn, #3650). A mark waits on no one, so
	// spending them before the rules' locks holds up no writer.
	kept, changes, err := spendSystemMarks(ctx, tx, mine)
	if err != nil {
		return err
	}
	if b.standards, err = systemStandards(ctx, tx, mine); err != nil {
		return err
	}
	live := make([]string, 0, len(mine))
	for _, id := range mine {
		if _, ok := b.standards[id]; ok {
			live = append(live, id) // a system gone since it was marked has nothing to evaluate
		}
	}
	// Level 3: the rules' shared locks, before the batch writes any mark, as
	// evaluateSystemRulesIn takes them. A binding write holds its rule
	// exclusive and then marks the systems it reaches due.
	var unlocked []string
	if len(live) > 0 {
		if unlocked, err = p.lockBatchRules(ctx, tx, live, b); err != nil {
			return err
		}
	}
	if err := p.markStandardRulesDue(ctx, tx, elsewhere...); err != nil {
		return err
	}
	if len(live) == 0 {
		return nil
	}
	standardRuleEvaluations.Add(int64(len(live)))
	if len(unlocked) > 0 {
		// A rule a binding added after the locks were taken is not evaluated
		// here; its system stays due, so the next tick evaluates it.
		if _, err := tx.Exec(ctx, `insert into system_event_rule_due (system_id) select distinct unnest($1::uuid[])`, unlocked); err != nil {
			return fmt.Errorf("storage: keep %d systems due: %w", len(unlocked), err)
		}
	}
	if err := p.readBatchSlots(ctx, tx, live, b); err != nil {
		return err
	}
	evaluated, err := b.compile(ctx, tx, live, unlocked)
	if err != nil {
		return err
	}
	// The values the rules read name the managers behind them (#3633).
	vctx, sink := withManagerSink(ctx)
	b.managers = sink
	if err := p.readBatchValues(vctx, tx, live, evaluated, b); err != nil {
		return err
	}
	if err := readSystemStreaks(ctx, tx, live, writes); err != nil {
		return err
	}
	seenBy := map[string]map[string]bool{}
	// Every transition's recompute, and the correlation's, waits for the one
	// below, so the batch takes its health locks once, in their order: a
	// fire written on its own recomputed its system's chain at once, and the
	// next system's lock came after the first one's locations (#3489).
	hctx, deferred := deferHealth(ctx)
	deferred.systems.add(kept...)
	ctx, tb := withTransitions(hctx)
	for _, id := range live {
		seen, err := p.evaluateOneOfBatch(ctx, tx, id, evaluated[id], b, now)
		if err != nil {
			return err
		}
		seenBy[id] = seen
	}
	if err := recordSystemChanges(ctx, tx, changes); err != nil {
		return err
	}
	if err := p.flushSystemTransitions(ctx, tx, tb); err != nil {
		return err
	}
	if err := p.correlateSystemAlarmsMany(immediate(ctx), tx, live, now); err != nil {
		return err
	}
	if err := deferred.flush(ctx, p, tx); err != nil {
		return err
	}
	return dropStaleStreaks(ctx, tx, seenBy, writes)
}

// systemStandards reads each system's standard ("" for none); a system not
// found is absent.
func systemStandards(ctx context.Context, tx pgx.Tx, systems []string) (map[string]string, error) {
	rows, err := tx.Query(ctx, `select id::text, coalesce(standard_id::text, '') from system where id = any($1::uuid[])`, systems)
	if err != nil {
		return nil, fmt.Errorf("storage: standards of %d systems: %w", len(systems), err)
	}
	defer rows.Close()
	out := make(map[string]string, len(systems))
	for rows.Next() {
		var id, std string
		if err := rows.Scan(&id, &std); err != nil {
			return nil, err
		}
		out[id] = std
	}
	return out, rows.Err()
}

// systemsBindingsReaching is systemBindingsReaching for a batch: each
// system's bindings by rule, most specific first.
func systemsBindingsReaching(ctx context.Context, tx pgx.Tx, systems []string) (map[string]map[string][]systemBindingRow, error) {
	rows, err := tx.Query(ctx, `select s.id::text, `+systemBindingRowCols+` from system_event_rule_binding b
		join system s on s.id = any($1::uuid[]) and (b.platform or b.system_id = s.id or b.standard_id = s.standard_id)
		order by s.id, b.rule_id, b.system_id is null, b.standard_id is null`, systems)
	if err != nil {
		return nil, fmt.Errorf("storage: bindings reaching %d systems: %w", len(systems), err)
	}
	defer rows.Close()
	out := map[string]map[string][]systemBindingRow{}
	for rows.Next() {
		var sys string
		var b systemBindingRow
		if err := rows.Scan(&sys, &b.ID, &b.RuleID, &b.Level, &b.At, &b.Enabled, &b.Severity, &b.Fire, &b.Clear, &b.FireUs, &b.ClearUs, &b.Official); err != nil {
			return nil, err
		}
		if out[sys] == nil {
			out[sys] = map[string][]systemBindingRow{}
		}
		out[sys][b.RuleID] = append(out[sys][b.RuleID], b)
	}
	return out, rows.Err()
}

// heldOnSystems is heldOn for a batch: what every rule holds on each system,
// by alarm identity.
func heldOnSystems(ctx context.Context, tx pgx.Tx, systems []string) (map[string]map[string]heldFill, error) {
	rows, err := tx.Query(ctx, `
		select f.system_id::text, f.rule_id::text, f.identity, coalesce(a.id::text, ''), true, `+heldSlotsSQL+`, f.upstream_component_ids::text[], greatest(f.since, f.kept_at)
		from system_event_rule_firing f
		left join alarm a on a.system_id = f.system_id and a.cleared_at is null
			and a.dedup_key = 'standard-rule:' || f.rule_id::text || ':' || f.identity
		where f.system_id = any($1::uuid[])
		union all
		select a.system_id::text, a.system_event_rule_id::text, substr(a.dedup_key, length('standard-rule:' || a.system_event_rule_id::text || ':') + 1), a.id::text, false, `+heldSlotsSQL+`, '{}'::text[], a.raised_at
		from alarm a
		where a.system_id = any($1::uuid[]) and a.cleared_at is null and a.system_event_rule_id is not null
		  and a.dedup_key like 'standard-rule:%'
		  and not exists (select 1 from system_event_rule_firing f where f.system_id = a.system_id and f.rule_id = a.system_event_rule_id
			and 'standard-rule:' || f.rule_id::text || ':' || f.identity = a.dedup_key)`, systems)
	if err != nil {
		return nil, fmt.Errorf("storage: what rules hold on %d systems: %w", len(systems), err)
	}
	defer rows.Close()
	out := map[string]map[string]heldFill{}
	for rows.Next() {
		var sys string
		var h heldFill
		if err := rows.Scan(&sys, &h.ruleID, &h.identity, &h.alarmID, &h.firing, &h.slots, &h.managers, &h.stoodAt); err != nil {
			return nil, err
		}
		if out[sys] == nil {
			out[sys] = map[string]heldFill{}
		}
		out[sys][standardRuleDedup(h.ruleID, h.identity)] = h
	}
	return out, rows.Err()
}

// ruleIDsActing is the rules that can act on a system: each a binding
// reaching it binds, and each holding a firing or an open alarm on it.
func ruleIDsActing(by map[string][]systemBindingRow, held map[string]heldFill) []string {
	set := map[string]bool{}
	for id := range by {
		set[id] = true
	}
	for _, h := range held {
		set[h.ruleID] = true
	}
	out := make([]string, 0, len(set))
	for id := range set {
		out = append(out, id)
	}
	return out
}

// lockBatchRules reads the batch's bindings and holdings, takes shared the
// evaluating lock of every rule acting on any system in one sorted statement,
// then reads them again: a rule that appeared meanwhile (a binding committed)
// is not locked, and its systems are returned as unlocked, to be kept due.
// What the batch evaluates is the second read, taken under the locks.
func (p *PG) lockBatchRules(ctx context.Context, tx pgx.Tx, systems []string, b *systemBatch) ([]string, error) {
	var err error
	if b.by, err = systemsBindingsReaching(ctx, tx, systems); err != nil {
		return nil, err
	}
	if b.held, err = heldOnSystems(ctx, tx, systems); err != nil {
		return nil, err
	}
	locked := map[string]bool{}
	for _, id := range systems {
		for _, r := range ruleIDsActing(b.by[id], b.held[id]) {
			locked[r] = true
		}
	}
	if len(locked) == 0 {
		return nil, nil
	}
	ids := make([]string, 0, len(locked))
	for r := range locked {
		ids = append(ids, systemRuleLockKey(r))
	}
	sort.Strings(ids)
	// The keys sort as the rules' ids do (a common prefix).
	if _, err := tx.Exec(ctx, `select pg_advisory_xact_lock_shared(hashtextextended(k, 0)) from unnest($1::text[]) as k`, ids); err != nil {
		return nil, fmt.Errorf("storage: share the evaluating locks of %d rules: %w", len(ids), err)
	}
	if b.by, err = systemsBindingsReaching(ctx, tx, systems); err != nil {
		return nil, err
	}
	if b.held, err = heldOnSystems(ctx, tx, systems); err != nil {
		return nil, err
	}
	var unlocked []string
	for _, id := range systems {
		for _, r := range ruleIDsActing(b.by[id], b.held[id]) {
			if !locked[r] {
				unlocked = append(unlocked, id)
				break
			}
		}
		if p.ruleLockRoundHook != nil {
			p.ruleLockRoundHook(id, 1)
		}
	}
	// A rule not locked is not evaluated: drop its bindings from the read.
	for _, id := range unlocked {
		for r := range b.by[id] {
			if !locked[r] {
				delete(b.by[id], r)
			}
		}
	}
	return unlocked, nil
}

// compile reads the rules the batch's systems bind (one statement), and
// merges and compiles each system's, in the order its rules evaluate: by
// name, a rule that explains others first.
func (b *systemBatch) compile(ctx context.Context, tx pgx.Tx, systems, unlocked []string) (map[string][]evaluatedRule, error) {
	bound := map[string]bool{}
	for _, id := range systems {
		for r := range b.by[id] {
			bound[r] = true
		}
	}
	ids := make([]string, 0, len(bound))
	for r := range bound {
		ids = append(ids, r)
	}
	slices.Sort(ids)
	rs, err := systemRulesByID(ctx, tx, ids)
	if err != nil {
		return nil, err
	}
	b.rules = make(map[string]SystemEventRule, len(rs))
	for _, r := range rs {
		b.rules[r.ID] = r
	}
	out := make(map[string][]evaluatedRule, len(systems))
	for _, id := range systems {
		var mine []SystemEventRule
		for _, r := range rs {
			if _, ok := b.by[id][r.ID]; ok {
				mine = append(mine, r)
			}
		}
		if len(mine) == 0 {
			continue
		}
		ev, err := compileBound(ctx, tx, id, slotNamesOf(b.slots[id]), b.by[id], mine)
		if err != nil {
			return nil, err
		}
		// A rule that explains others is evaluated first, so its alarm is open
		// when the alarms it explains raise.
		sort.SliceStable(ev, func(i, j int) bool { return len(ev[i].Explains) > 0 && len(ev[j].Explains) == 0 })
		out[id] = ev
	}
	return out, nil
}

// readBatchSlots reads the slots of the systems a rule is bound to, which its
// rules compile against: one statement (and the choice a slot is on, for the
// rare system with one).
func (p *PG) readBatchSlots(ctx context.Context, tx pgx.Tx, systems []string, b *systemBatch) error {
	var withRules []string
	for _, id := range systems {
		if len(b.by[id]) > 0 {
			withRules = append(withRules, id)
		}
	}
	b.slots = map[string]map[string]*ruleSlot{}
	if len(withRules) == 0 {
		return nil
	}
	slots, choices, err := systemRuleSlotsMany(ctx, tx, withRules)
	if err != nil {
		return err
	}
	for _, id := range withRules {
		if slots[id] == nil {
			slots[id] = map[string]*ruleSlot{}
		}
		if choices[id] {
			if err := p.applyChoiceActivity(ctx, tx, id, slots[id]); err != nil {
				return err
			}
		}
	}
	b.slots = slots
	return nil
}

// readBatchValues reads, for the systems that have a rule to evaluate, the
// values of the keys those rules read, of every member they read them on,
// and of the systems themselves, and the strongest health effect among each
// member's open alarms when a rule reads those: one statement each.
func (p *PG) readBatchValues(ctx context.Context, tx pgx.Tx, systems []string, evaluated map[string][]evaluatedRule, b *systemBatch) error {
	var withRules []string
	for _, id := range systems {
		if len(evaluated[id]) > 0 {
			withRules = append(withRules, id)
		}
	}
	b.values = map[string]map[string]map[string]string{}
	b.own = map[string]map[string]string{}
	if len(withRules) == 0 {
		return nil
	}
	slots := b.slots
	comps, props, metrics := map[string]bool{}, map[string]bool{}, map[string]bool{}
	var whole []map[string]*ruleSlot
	var all []evaluatedRule
	for _, id := range withRules {
		for _, r := range evaluated[id] {
			for _, c := range componentIDsOf(r.evaluate, slots[id]) {
				comps[c] = true
			}
			ps, ms := memberKeysRead(r.evaluate)
			for _, k := range ps {
				props[k] = true
			}
			for _, k := range ms {
				metrics[k] = true
			}
		}
		if readsAlarms(evaluated[id]) {
			whole = append(whole, slots[id])
		}
		all = append(all, evaluated[id]...)
	}
	var bySystem []map[string]*ruleSlot
	for _, id := range withRules {
		bySystem = append(bySystem, slots[id])
	}
	values, err := p.memberValuesOf(ctx, tx, sortedKeys(comps), childrenIn(bySystem...), sortedKeys(props), sortedKeys(metrics))
	if err != nil {
		return err
	}
	b.values = values
	if err := markEffects(ctx, tx, whole...); err != nil {
		return err
	}
	if sp, sm := systemKeysRead(all); len(sp)+len(sm) > 0 {
		if b.own, err = p.systemOwnValues(ctx, tx, withRules, sp, sm); err != nil {
			return err
		}
	}
	if b.lost, err = p.removedFrom(ctx, tx, withRules, evaluated, slots); err != nil {
		return err
	}
	has := map[string]map[string]map[string]string{}
	addValues(has, values)
	for id, own := range b.own {
		addValues(has, map[string]map[string]map[string]string{id: ownInstances(own)})
	}
	if err := takeBack(ctx, tx, b.lost, has); err != nil {
		return err
	}
	// The number variables the rules read, resolved down each system's
	// cascade (#3255), one statement for the batch (#3356).
	names := map[string]bool{}
	var readers []string
	for _, id := range withRules {
		reads := false
		for _, r := range evaluated[id] {
			for _, n := range r.evaluate.Variables() {
				names[n], reads = true, true
			}
		}
		if reads {
			readers = append(readers, id)
		}
	}
	b.vars, err = systemsNumberVariables(ctx, tx, readers, sortedKeys(names))
	return err
}

// readSystemStreaks reads every pending streak of the systems in one
// statement into the batch's writes, so stepping a fill reads none of its
// own; a system's streak not read is none.
func readSystemStreaks(ctx context.Context, tx pgx.Tx, systems []string, w *streakWrites) error {
	rows, err := tx.Query(ctx, `select rule_id::text, system_id::text, identity, pending, since, due_at
		from system_event_rule_state where system_id = any($1::uuid[])`, systems)
	if err != nil {
		return fmt.Errorf("storage: streaks of %d systems: %w", len(systems), err)
	}
	defer rows.Close()
	if w.scanned == nil {
		w.scanned = map[streakWriteKey]rules.Streak{}
	}
	if w.dues == nil {
		w.dues = map[streakWriteKey]time.Time{}
	}
	if w.complete == nil {
		w.complete = map[string]bool{}
	}
	for rows.Next() {
		var rule, sys, identity, pending string
		var since time.Time
		var due *time.Time
		if err := rows.Scan(&rule, &sys, &identity, &pending, &since, &due); err != nil {
			return err
		}
		k := streakWriteKey{streakSystem, rule, sys, identity}
		s := rules.Streak{Pending: rules.Clear, Since: since}
		if pending == "fire" {
			s.Pending = rules.Fire
		}
		w.scanned[k] = s
		if due != nil {
			w.dues[k] = *due
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range systems {
		w.complete[id] = true
	}
	return nil
}

// evaluateOneOfBatch is the evaluation of one system of the batch from what
// the batch read: each of its rules' fills decided and its streak stepped,
// and whatever a rule no longer holds on released. It returns the alarm
// identities of the fills it saw.
func (p *PG) evaluateOneOfBatch(ctx context.Context, tx pgx.Tx, systemID string, evaluated []evaluatedRule, b *systemBatch, now time.Time) (map[string]bool, error) {
	sys := ownerRef{ID: systemID}
	held := b.held[systemID]
	seen := map[string]bool{}
	evaluating, offChoice := map[string]bool{}, map[string]bool{}
	if len(evaluated) > 0 {
		slots := b.slots[systemID]
		// The system's number variables, as the batch resolved them (#3255).
		vars := b.vars[systemID]
		for _, r := range evaluated {
			evaluating[r.ID] = true
			for _, f := range fillsOf(r.evaluate, slots, b.values, b.own[systemID], b.lost.on(systemID)) {
				if f.gone {
					offChoice[r.ID] = f.offChoice
					continue // a named slot with no member, or not in use: nothing to evaluate
				}
				identity := f.identity(r.evaluate.SlotsRead())
				key := standardRuleDedup(r.ID, identity)
				seen[key] = true
				evalRuleCounted(ctx, r.ID)
				f.managers = b.managers.of(f, r.evaluate, systemID)
				if err := p.evaluateFill(ctx, tx, sys, r, f, identity, held[key], vars, now); err != nil {
					return nil, err
				}
			}
		}
	}
	keys := make([]string, 0, len(held))
	for k := range held {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, key := range keys {
		h := held[key]
		if seen[key] {
			continue
		}
		reason, why := unseenFillClear(evaluating[h.ruleID], h.identity, offChoice[h.ruleID])
		r, ok := b.rules[h.ruleID]
		rp := &r
		if !ok {
			var err error
			if rp, err = ruleForRelease(ctx, tx, h.ruleID); err != nil {
				return nil, err
			}
		}
		if err := p.endSystemFiring(ctx, tx, "", rp, sys, h.identity, h.alarmID, h.firing, nil, reason, why); err != nil {
			return nil, err
		}
	}
	return seen, nil
}

// dropStaleStreaks deletes the streaks of fills a system no longer has: those
// the batch read that no fill it evaluated named.
func dropStaleStreaks(ctx context.Context, tx pgx.Tx, seenBy map[string]map[string]bool, w *streakWrites) error {
	var rs, ss, is []string
	for k := range w.scanned {
		if k.table != streakSystem {
			continue
		}
		seen, ok := seenBy[k.owner]
		if !ok || seen[standardRuleDedup(k.rule, k.key)] {
			continue
		}
		rs, ss, is = append(rs, k.rule), append(ss, k.owner), append(is, k.key)
	}
	if len(rs) == 0 {
		return nil
	}
	if _, err := tx.Exec(ctx, `delete from system_event_rule_state s using unnest($1::uuid[], $2::uuid[], $3::text[]) as k(r, o, i)
		where s.rule_id = k.r and s.system_id = k.o and s.identity = k.i`, rs, ss, is); err != nil {
		return fmt.Errorf("storage: drop stale standard rule streaks: %w", err)
	}
	return nil
}
