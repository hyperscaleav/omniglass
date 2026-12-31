package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/correlate"
	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

// Evaluating a system event rule (#3207, #3253, ADR-3200). A write that
// could move a system's rules marks the system due (system_event_rule_due,
// a row per write, ADR-3650): a member's sample of a key a rule reads, found through
// the dispatch index from (component, key) to the systems a binding of a
// rule reading it reaches, a membership or declaration change, and a rule or
// binding write. The rule sweep, on its tick, evaluates
// each due system once in a transaction of its own, however many samples
// marked it, and evaluates again a system whose streak's sustain has run. A
// component in no conforming system, or a key no rule reads, marks nothing,
// and a fleet is never swept.

var standardRuleMarks, standardRuleEvaluations atomic.Int64

// StandardRuleMarkCount is how many due marks writes have made, a system
// marked again counted again, so a test can prove a sample no rule reads does
// no standard-rule work.
func StandardRuleMarkCount() int64 { return standardRuleMarks.Load() }

// StandardRuleEvaluationCount is how many system evaluations the sweep has made.
func StandardRuleEvaluationCount() int64 { return standardRuleEvaluations.Load() }

// markStandardRulesDue marks the systems given due to have their rules
// evaluated: those a binding reaches, and those a rule holds anything on
// (a system that left the standard its rule's binding reached is evaluated
// to release it).
func (p *PG) markStandardRulesDue(ctx context.Context, q txQuerier, systemIDs ...string) error {
	if len(systemIDs) == 0 {
		return nil
	}
	tag, err := q.Exec(ctx, `insert into system_event_rule_due (system_id, by_change)
		select s.id, $2 from system s where s.id = any($1::uuid[])
		  and (exists (select 1 from system_event_rule_binding b where b.platform or b.system_id = s.id or b.standard_id = s.standard_id)
		    or exists (select 1 from system_event_rule_firing f where f.system_id = s.id)
		    or exists (select 1 from alarm a where a.system_id = s.id and a.cleared_at is null and a.system_event_rule_id is not null))`, systemIDs, byChange(ctx))
	if err != nil {
		return fmt.Errorf("storage: mark standard rules due: %w", err)
	}
	standardRuleMarks.Add(tag.RowsAffected())
	return nil
}

// markSystemsChanged is markStandardRulesDue for someone's write that takes
// away what a system's rules read, or changes what they ask: a component
// leaving a slot, an override, a slot, a rule, a variable. The mark carries
// the write's time, and an alarm it causes opens no earlier (#3697), since no
// reading has that time: the component behind the alarm may have been down
// for days. A mark made by a reading or a component's alarm never carries one,
// so those alarms still open at the reading's time.
func (p *PG) markSystemsChanged(ctx context.Context, q txQuerier, systemIDs ...string) error {
	return p.markStandardRulesDue(withChange(ctx), q, systemIDs...)
}

// markSystemsOf marks the systems the components a query names sit in, or, as
// services, fill a slot of: what kind of thing a member is is a fact their
// rules read (#3756). components is a query of component ids over $1.
func (p *PG) markSystemsOf(ctx context.Context, tx pgx.Tx, components string, arg any) error {
	rows, err := tx.Query(ctx, `with c(id) as (`+components+`)
		select m.downstream_system_id::text from c join membership_relationship m on m.upstream_component_id = c.id
		union select f.system_id::text from c join manages_relationship l on l.upstream_component_id = c.id and l.ended_at is null
			join slot_fill f on f.manages_relationship_id = l.id order by 1`, arg)
	if err != nil {
		return fmt.Errorf("storage: systems a component is in: %w", err)
	}
	systems, err := scanNames(rows, "systems a component is in")
	if err != nil {
		return err
	}
	return p.markSystemsChanged(ctx, tx, systems...)
}

// changeKey marks a context whose due marks carry the time of someone's write
// (markSystemsChanged), for the marks a health recompute makes on the way: an
// edit of what a severity level means.
type changeKey struct{}

func withChange(ctx context.Context) context.Context {
	return context.WithValue(ctx, changeKey{}, true)
}

func byChange(ctx context.Context) bool { return ctx.Value(changeKey{}) != nil }

// recordSystemChanges keeps the time of the newest change the marks an
// evaluation spent carried, by system, for systemAlarmOpensSQL: a rule with a
// sustain opens its alarm ticks later. Only the evaluation writes it, under
// the system's evaluating lock, just before its first firing.
func recordSystemChanges(ctx context.Context, tx pgx.Tx, changes map[string]time.Time) error {
	if len(changes) == 0 {
		return nil
	}
	ids := slices.Sorted(maps.Keys(changes))
	at := make([]time.Time, len(ids))
	for i, id := range ids {
		at[i] = changes[id]
	}
	if _, err := tx.Exec(ctx, `insert into system_event_rule_change (system_id, changed_at)
		select s.id, t.at from unnest($1::uuid[], $2::timestamptz[]) as t(id, at) join system s on s.id = t.id order by s.id
		on conflict (system_id) do update set changed_at = greatest(system_event_rule_change.changed_at, excluded.changed_at)`, ids, at); err != nil {
		return fmt.Errorf("storage: record when %d systems changed: %w", len(ids), err)
	}
	return nil
}

// noteSystemSampledDue marks due the systems that just took a sample of
// their own (pushed, or fanned from a managing component) of a key a system rule reads
// on its system, as system["<key>"] (#3655 review). A batch with no key any
// system rule reads costs no statement; one with such a key writes durable
// marks (markSystemValueReaders), since the skip's fingerprint holds no
// system value and would pass over a mark held in memory.
func (p *PG) noteSystemSampledDue(ctx context.Context, q txQuerier, systemIDs, keys []string) error {
	if len(systemIDs) == 0 {
		return nil
	}
	read := p.standardKeys.reads()
	if read == nil {
		if _, err := p.refreshStandardKeys(ctx, q); err != nil {
			return err
		}
		read = p.standardKeys.reads()
	}
	var systems, ks []string
	for i, k := range keys {
		if read[k] {
			systems, ks = append(systems, systemIDs[i]), append(ks, k)
		}
	}
	return p.markSystemValueReaders(ctx, q, systems, ks)
}

// noteSampledDue marks, once the batch commits, the systems whose standard
// rules read a key a member just reported. The hot path writes nothing: a
// batch with no key any standard rule reads (the process's key set,
// standardKeys) costs no statement at all, and one with such a key costs one
// read, the dispatch index probed per (component, key), the systems it
// finds held in memory until the commit and evaluated on the next tick,
// once however many samples land. A system another process holds (#2617) is
// marked durably for its owner instead. ids, when given, are the property
// rows' ids (one per component and key, zero for none): the same commit hook
// that marks the systems notes them, so the reconcile passes over a row
// whose mark was not lost (#3535).
func (p *PG) noteSampledDue(ctx context.Context, q txQuerier, componentIDs, keys []string, ids []int64) error {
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
	var noted []int64
	for i, k := range keys {
		if read[k] {
			comps, ks = append(comps, componentIDs[i]), append(ks, k)
			if i < len(ids) && ids[i] > 0 {
				noted = append(noted, ids[i])
			}
		}
	}
	if len(comps) == 0 {
		return nil
	}
	rows, err := q.Query(ctx, `select distinct a.downstream_system_id::text
		from unnest($1::uuid[], $2::text[]) as t(component_id, key)
		join membership_relationship a on a.upstream_component_id = t.component_id
		join system s on s.id = a.downstream_system_id
		left join slot_fill sa on sa.membership_relationship_id = a.id
		left join system_slot sl on sl.id = sa.slot_id and `+slotOfSystemSQL("sl", "s")+`
		-- a read of its slot's members (one at a time or whole), or of every
		-- member of the system, in a slot or in none
		join system_event_rule_read rr on rr.key = t.key and (rr.reach = 'member' or (rr.reach = 'slot' and rr.slot_name = sl.name))
		join system_event_rule_binding b on b.rule_id = rr.rule_id and (b.platform or b.system_id = s.id or b.standard_id = s.standard_id)
			and (rr.binding_id is null or rr.binding_id = b.id)`, comps, ks)
	if err != nil {
		return fmt.Errorf("storage: standard rule dispatch: %w", err)
	}
	systems, err := scanNames(rows, "standard rule dispatch")
	if err != nil {
		return err
	}
	if len(systems) == 0 && len(noted) == 0 {
		return nil
	}
	var owned, elsewhere []string
	for _, id := range systems {
		if _, ok := p.evaluationHolder().Holds(SystemKey(id)); ok {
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
	// The rows are noted with the marks, never apart: a hook that is dropped
	// loses both, and the reconcile finds the rows unnoted.
	mark := func() {
		if p.dropStandardMarks.Load() {
			return
		}
		standardRuleMarks.Add(int64(len(owned)))
		p.standardDue.add(owned...)
		p.standardNoted.add(noted...)
	}
	if c, ok := q.(interface{ Conn() *pgx.Conn }); ok && p.changes != nil {
		p.changes.afterCommit(c.Conn(), mark)
		return nil
	}
	mark()
	return nil
}

// notedRows is the property rows whose systems this process has marked (or
// found none to mark) above the reconcile's watermark: the rows its landings
// noted and the rows the reconcile already read, which the reconcile passes
// over (#3535, #3650). It holds the rows any standard rule reads since the
// watermark, a pass or two of them, emptied up to the watermark each pass.
type notedRows struct {
	mu  sync.Mutex
	ids map[int64]struct{}
}

func (n *notedRows) add(ids ...int64) {
	if len(ids) == 0 {
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.ids == nil {
		n.ids = map[int64]struct{}{}
	}
	for _, id := range ids {
		n.ids[id] = struct{}{}
	}
}

// within is the noted ids in (from, to].
func (n *notedRows) within(from, to int64) []int64 {
	n.mu.Lock()
	defer n.mu.Unlock()
	out := make([]int64, 0, len(n.ids))
	for id := range n.ids {
		if id > from && id <= to {
			out = append(out, id)
		}
	}
	return out
}

// forget drops the noted ids at or below to, which the reconcile has read past.
func (n *notedRows) forget(to int64) {
	n.mu.Lock()
	defer n.mu.Unlock()
	for id := range n.ids {
		if id <= to {
			delete(n.ids, id)
		}
	}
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
	vars   []string // the variables any rule's criteria read (sorted)
	loaded bool
}

// variables is the names of the variables the standard rules read, which the
// fingerprint skip resolves for the systems it passes over.
func (k *keySet) variables() []string {
	k.mu.RLock()
	defer k.mu.RUnlock()
	return k.vars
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
	var keys, vars []string
	if err := q.QueryRow(ctx, `select coalesce(array_agg(distinct key), '{}'),
			(select coalesce(array_agg(distinct variable_name order by variable_name), '{}') from system_event_rule_variable_read)
		from system_event_rule_read`).Scan(&keys, &vars); err != nil {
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
	p.standardKeys.keys, p.standardKeys.vars, p.standardKeys.loaded = next, vars, true
	p.standardKeys.mu.Unlock()
	return gained, nil
}

// clearReplacedTx clears, with reason replaced, the open system alarms of a
// system that name a member leaving one of its slots: the old member's alarm
// is not the new one's (the architect's ruling of 2026-12-05).
//
// The member is a component or a child system (#3657), by id.
func (p *PG) clearReplacedTx(ctx context.Context, tx pgx.Tx, actorID, systemID, componentID string) error {
	// The system's evaluating lock before any alarm row: a evaluation holds it
	// across raises that take the health lock, so taking an alarm row first
	// and the health lock second would deadlock with it.
	if err := lockAdvisory(ctx, tx, standardRulesSystemLockKey(systemID)); err != nil {
		return err
	}
	if _, err := p.lockSystemRulesShared(ctx, tx, systemID); err != nil {
		return err
	}
	// What a rule holds on a fill naming the leaving member ends as
	// replaced: its firing with its clear event, and its alarm. The fill's
	// identity is the member's id, so a member assigned back before the
	// sweep fires afresh rather than reading as still fired.
	held, err := heldOn(ctx, tx, systemID)
	if err != nil {
		return err
	}
	keys := make([]string, 0, len(held))
	for k := range held {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		h := held[k]
		if !fillNames(h.identity, componentID) {
			continue
		}
		r, err := ruleForRelease(ctx, tx, h.ruleID)
		if err != nil {
			return err
		}
		if err := p.endSystemFiring(ctx, tx, actorID, r, ownerRef{ID: systemID}, h.identity, h.alarmID, h.firing, nil,
			ClearReasonReplaced, "its member left the slot"); err != nil {
			return err
		}
	}
	// A rule's alarm on the whole system that names the member stays open:
	// it names the slot alone where the member was the one it named there,
	// else no longer names the member (#3696).
	if _, err := tx.Exec(ctx, `delete from alarm_slot s using alarm a
		where a.id = s.alarm_id and a.system_id = $1::uuid and a.cleared_at is null and a.system_event_rule_id is not null
		  and $2::uuid in (s.component_id, s.child_system_id)
		  and (s.slot_name = '' or exists (select 1 from alarm_slot o where o.alarm_id = s.alarm_id and o.slot_name = s.slot_name and o.id <> s.id))`,
		systemID, componentID); err != nil {
		return fmt.Errorf("storage: unname a leaving member: %w", err)
	}
	if _, err := tx.Exec(ctx, `update alarm_slot s set component_id = null, child_system_id = null from alarm a
		where a.id = s.alarm_id and a.system_id = $1::uuid and a.cleared_at is null and a.system_event_rule_id is not null
		  and $2::uuid in (s.component_id, s.child_system_id)`, systemID, componentID); err != nil {
		return fmt.Errorf("storage: unname a leaving member: %w", err)
	}
	// Any other open alarm naming it (one raised by hand) clears too.
	rows, err := tx.Query(ctx, `select distinct a.id::text from alarm a join alarm_slot s on s.alarm_id = a.id
		where a.system_id = $1::uuid and a.cleared_at is null and $2::uuid in (s.component_id, s.child_system_id) order by 1`, systemID, componentID)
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

// unseenFillClear is why a held fill the evaluation did not visit clears:
// its rule no longer evaluates the system; or a slot its rule names is on
// the choice not taken (#3656), or is empty; or its member left the slot.
func unseenFillClear(evaluating bool, identity string, offChoice bool) (string, string) {
	switch {
	case !evaluating:
		return ClearReasonRule, "its rule no longer evaluates this system"
	case offChoice:
		return ClearReasonAlternate, "its slot's alternate is no longer the one its choice takes"
	case identity == "":
		return ClearReasonReplaced, "its slot is empty"
	}
	return ClearReasonReplaced, "its member left the slot"
}

// fillNames reports whether a fill's identity (slot=member,...) names the
// component.
func fillNames(identity, componentID string) bool {
	for _, part := range strings.Split(identity, ",") {
		if _, m, ok := strings.Cut(part, "="); ok && m == componentID {
			return true
		}
	}
	return false
}

// SweepStandardRules evaluates every system marked due, and every system whose
// pending streak's sustain has run by now, each in a transaction of its own.
// A system that fails to evaluate is logged and evaluated again when next marked.
// The server evaluates them on the pipeline's tick (Pipeline.SystemTick), not
// here; this is the per-system reference the bench's per-mark-serial candidate
// and the gateway's own tests drive.
func (p *PG) SweepStandardRules(ctx context.Context, now time.Time) error {
	return p.sweepStandardRulesWith(ctx, now, p.evaluateSystemsSerially)
}

// sweepStandardRulesWith is SweepStandardRules with the evaluation of the
// due systems this process holds given (sweepEventRulesWith).
func (p *PG) sweepStandardRulesWith(ctx context.Context, now time.Time, evaluate func(context.Context, []string, time.Time)) error {
	owned, err := p.dueStandardSystems(ctx, tickTimes{planned: now, now: now}, true)
	if err != nil {
		return err
	}
	evaluate(ctx, owned, now)
	return nil
}

// dueStandardSystems is the systems this process holds whose rules are to be
// evaluated by a pass at at: the durable marks, the streaks whose sustain has
// run by its tick's planned start, the alarms due by now to stand on their own
// since their root cleared (dueSystemCausedSQL: that wait starts at the
// clear's own time, not at a tick), and the marks held in memory (drained here). housekeeping also reloads the keys
// the rules read and reconciles the marks a lost write left (the pipeline's
// tick does it every standardHousekeepingEvery, not every second).
func (p *PG) dueStandardSystems(ctx context.Context, at tickTimes, housekeeping bool) ([]string, error) {
	if housekeeping {
		// The key set first: a key a rule gained elsewhere marks the systems
		// whose rules read it.
		gained, err := p.refreshStandardKeys(ctx, p.pool)
		if err != nil {
			return nil, err
		}
		if len(gained) > 0 {
			if _, err := p.pool.Exec(ctx, `insert into system_event_rule_due (system_id)
				select distinct s.id from system_event_rule_read rr
				join system_event_rule_binding b on b.rule_id = rr.rule_id and (rr.binding_id is null or rr.binding_id = b.id)
				join system s on `+bindingReachesSQL("b", "s")+`
				where rr.key = any($1::text[])`, gained); err != nil {
				return nil, fmt.Errorf("storage: mark systems for gained keys: %w", err)
			}
		}
		// The reconcile: a mark lost between a sample's commit and this process
		// noting it (a crash, a dropped hook) costs a tick, never an alarm. The
		// rows of read keys landed since the watermark that no landing here
		// noted mark their systems; with nothing lost it marks nothing.
		if err := p.reconcileStandardMarks(ctx); err != nil {
			return nil, err
		}
	}
	// The durable marks are read here and spent by the evaluation that
	// commits, so a failed evaluation, or a system another process holds, keeps its mark for a later tick.
	rows, err := p.pool.Query(ctx, `
		select system_id::text from system_event_rule_due
		union
		select system_id::text from system_event_rule_state where due_at is null or due_at <= $1
		union
		`+dueSystemCausedSQL, at.planned, at.now)
	if err != nil {
		return nil, fmt.Errorf("storage: standard rule sweep: %w", err)
	}
	ids, err := scanNames(rows, "standard rule sweep")
	if err != nil {
		return nil, err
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
	var owned []string
	for _, id := range ids {
		if _, ok := p.evaluationHolder().Holds(SystemKey(id)); ok {
			owned = append(owned, id)
		}
	}
	return owned, nil
}

// evaluateSystemsSerially evaluates each system in a transaction of its own,
// in order (evaluateSystemRules).
func (p *PG) evaluateSystemsSerially(ctx context.Context, ids []string, now time.Time) {
	for _, id := range ids {
		if err := p.evaluateSystemRules(ctx, id, now); err != nil {
			p.systemEvaluationFailed(id, err)
		}
	}
}

// systemEvaluationFailed marks a system whose evaluation failed due again,
// in memory (its durable mark, if any, was not spent; an in-memory one was
// drained by the sweep), for the next tick.
func (p *PG) systemEvaluationFailed(id string, err error) {
	p.standardDue.add(id)
	slog.Warn("standard rule evaluation failed; evaluated again on the next tick", "facility", "rules", "system", id, "error", err.Error())
}

// standardEvaluators caches a rule's compiled evaluator by its version, the
// versions of the bindings its criteria came from, and the standard it is
// compiled against.
var standardEvaluators sync.Map // rule id @ updated_at | criteria bindings | standard -> *rules.StandardEvaluator

type evaluatedRule struct {
	SystemEventRule
	evaluate *rules.StandardEvaluator
}

// standardRulesSystemLockKey serializes one system's evaluations with each
// other and with an unassign clearing its member's alarms.
func standardRulesSystemLockKey(systemID string) string { return "standard-rules:" + systemID }

// systemRuleLockKey is a rule's evaluating lock (#3253): every evaluation of
// a system the rule reaches, or holds anything on, holds it shared, and a
// write that ends what the rule holds (a rule edit or delete, a binding
// write) holds it exclusive before it locks the rule row or any alarm. A
// raise's foreign key takes a share lock on its rule's row, so an edit
// holding that row while an evaluation waits for it, and waiting itself for
// the evaluation's health lock, is the other half of the deadlock this lock
// rules out. It was a standard's lock while a rule belonged to one standard.
func systemRuleLockKey(ruleID string) string { return "system-event-rule:" + ruleID }

// maxHeld is the highest rule id held, "" for none.
func maxHeld(held map[string]bool) string {
	top := ""
	for id := range held {
		if id > top {
			top = id
		}
	}
	return top
}

// lockSystemRulesShared takes, shared, the evaluating lock of every rule that
// can act on a system: each rule a binding reaching it binds (its own, its
// standard's), and each rule holding a firing or an open alarm on it (a rule
// whose binding no longer reaches it). It takes them in id order, then reads
// the set again and takes any rule a binding committed meanwhile added,
// until a read finds none new, and returns the rules it holds: a caller acts
// on those alone. A newcomer whose id sorts below a rule already held is
// only tried, never waited on, and left unlocked when another holds it. A writer that clears a system's rule alarms takes it right
// after the system's lock, so it serializes with a rule or binding write
// (which holds one rule's lock exclusive before any alarm row) instead of
// taking alarm rows and the health lock in the write's opposite order.
func (p *PG) lockSystemRulesShared(ctx context.Context, tx pgx.Tx, systemID string) (map[string]bool, error) {
	held, passed := map[string]bool{}, map[string]bool{}
	round := 0
	for {
		rows, err := tx.Query(ctx, `select b.rule_id::text from system_event_rule_binding b join system s on s.id = $1::uuid
				where (b.platform or b.system_id = s.id or b.standard_id = s.standard_id)
			union
			select rule_id::text from system_event_rule_firing where system_id = $1::uuid
			union
			select system_event_rule_id::text from alarm where system_id = $1::uuid and cleared_at is null and system_event_rule_id is not null
			order by 1`, systemID)
		if err != nil {
			return nil, fmt.Errorf("storage: rules of system %s: %w", systemID, err)
		}
		ids, err := scanNames(rows, "rules of a system")
		if err != nil {
			return nil, err
		}
		fresh := 0
		for _, id := range ids {
			if held[id] || passed[id] {
				continue
			}
			// The first round takes every lock in id order, blocking. A
			// newcomer later sorts after the rules taken so far only by
			// chance: one above every held id is taken blocking, still in id
			// order; one below is only tried, since a writer holding several
			// rules exclusive in id order may hold it and wait on a higher one
			// this evaluation holds. A rule not taken is left unlocked, and
			// the caller acts on none of it.
			if round > 0 && id < maxHeld(held) {
				var got bool
				if err := tx.QueryRow(ctx, `select pg_try_advisory_xact_lock_shared(hashtextextended($1, 0))`, systemRuleLockKey(id)).Scan(&got); err != nil {
					return nil, fmt.Errorf("storage: try the evaluating lock of rule %s: %w", id, err)
				}
				if !got {
					passed[id] = true
					continue
				}
			} else if _, err := tx.Exec(ctx, `select pg_advisory_xact_lock_shared(hashtextextended($1, 0))`, systemRuleLockKey(id)); err != nil {
				return nil, fmt.Errorf("storage: share the evaluating lock of rule %s: %w", id, err)
			}
			held[id] = true
			fresh++
		}
		if fresh == 0 {
			return held, nil
		}
		round++
		if p.ruleLockRoundHook != nil {
			p.ruleLockRoundHook(systemID, round)
		}
	}
}

// systemRuleDedupPrefix is the start of a rule's alarm identities: the rule,
// then each read slot's member (identity).
func systemRuleDedupPrefix(ruleID string) string { return "standard-rule:" + ruleID + ":" }

// standardRuleDedup is a fill's alarm identity: the rule and each read slot's
// member.
func standardRuleDedup(ruleID, identity string) string {
	return systemRuleDedupPrefix(ruleID) + identity
}

// evaluateSystemRules evaluates the rules bound to one system in a
// transaction of its own: each rule a binding reaching it binds (its own, its
// standard's), merged field by field into the rule as it applies there and
// evaluated once however many levels bind it; each of the rule's fills (one
// per member of a multi-member slot) has its streak stepped by its decision,
// and a fill fires (its firing recorded, its fire event written owned by the
// system, the system's alarm opened when the rule carries a severity) and
// clears (its firing ended, its clear event written, its alarm resolved) as
// streaks take effect. A firing whose fill is gone (a member left its slot)
// ends as replaced; one whose rule no longer evaluates the system (disabled,
// unbound, deleted, the system's standard changed) as rule.
//
// Lock order (#3253), outermost first, for every writer that touches what a
// system event rule holds:
//
//  1. Rows a binding's reach turns on: a standard binding's write takes its
//     standard's row FOR UPDATE; a system binding's write its system's row
//     FOR NO KEY UPDATE, then its standard's FOR SHARE; a system's standard
//     change its staffing lock, then its old and new standards' rows FOR
//     SHARE, then its own row. So a binding write and a standard change on
//     the same standard or system serialize, and each reads the bindings or
//     the standard only after the other has committed. Then the rule's
//     bindings lock (systemRuleBindingsLockKey, #3655): every binding write
//     on one rule takes it, so two of them never race over whether the rule
//     is bound at the platform. A platform binding's write takes no row of
//     its own point.
//  2. A system's evaluating lock (standardRulesSystemLockKey): an evaluation
//     and an unassign clearing a member's alarms.
//     An evaluation re-checks its ownership of the system right after
//     taking it (#3311), reading nothing locked; one that finds the system
//     handed off writes the system's due mark, as a kept-due evaluation
//     does, and commits holding this lock alone.
//  3. Rules' evaluating locks (systemRuleLockKey): an evaluation and an
//     unassign take every rule acting on the system shared, in id order,
//     then read the set again and take any rule a binding added meanwhile,
//     until none is new; they act on the rules they hold alone, so a binding
//     landing mid-evaluation is evaluated on the next tick (the system is
//     kept due), never under no lock. A newcomer above every rule held is
//     taken blocking, still in id order; one below is only tried
//     (pg_try_advisory_xact_lock_shared) and left unlocked, the system kept
//     due, when a writer holds it, since that writer may hold it exclusive
//     and wait on a higher rule the evaluation holds. A rule edit or delete, or a binding
//     write, takes its one rule's exclusive; a standard created from a
//     template takes its rules' exclusive in id order, before binding any.
//     The one exception (#3655): a standard or system binding write on a
//     rule bound at the platform does not take the rule's lock, since every
//     system's evaluation holds that rule shared. It takes instead, at level
//     2, the evaluating lock of each system the binding reaches, in id
//     order, and at level 4 the rule's row FOR KEY SHARE alone. So it waits
//     only on the evaluations of the systems it changes, and turning a rule
//     off for one system holds up no other system's rule round.
//  4. Rule rows FOR UPDATE, then alarm rows and the health locks a raise or
//     clear takes, in whatever order the rules interleave them.
//
// A system's due mark is no lock: each write adds a row of its own
// (system_event_rule_due, ADR-3650), so a writer waits on no other writer's
// mark and on no evaluation. An evaluation deletes the marks it sees under
// level 2, before it reads what it evaluates; only another evaluation of the
// same system would want those rows, and level 2 keeps it out. Spending a
// mark an upgrade left shares the health switch's row as well
// (spendSystemMarks, #3697), before any health lock. The switch holds that row
// and then takes health locks alone, so an evaluation may wait for the switch
// and the switch never waits for one that does.
//
// Health locks are taken in the one global order (components, then systems,
// then locations, each by id, each kind in one statement, #3366) and once per transaction: a transaction that
// may recompute more than once defers to one recompute at its end
// (deferHealth, #3489), a settle and a rule delete among them, since a
// platform binding reaches every system. That order is the cross-holder rule (#3367): two
// evaluation holders on disjoint keys still share the health locks of a
// location over both their systems, and of the fleet, and since every holder
// takes them in the same order they wait on each other and never deadlock.
//
// Above level 1 sits a variable's name lock (#3255, rule_variables.go): a
// rule or binding write whose criteria read a variable takes it before its
// point's rows. A variable write takes it, then its row, and marks the
// systems under its level due last, after any component rule work, the place
// a sample write marks systems; it takes no lock of the levels above.
//
// Shallowest of all sit rule names' locks (systemRuleNameLockKey, #3333): a
// write adding names to an explains (a create, an edit, a template start)
// takes them shared, a rename its old and new names exclusive, in name order
// and before any other lock of the write, then checks or rewrites the names a
// statement after. A rename then takes its rule's evaluating lock and row
// (levels 3 and 4) and rewrites the explains naming it under them; nothing
// locks another rule's row to check a name. A template start takes them after
// its slot-name lock, which no rule write takes, and takes a name a reused
// rule resolves to in its rule loop, before it holds any rule's evaluating
// lock or any row it did not write. That in-loop name lies outside the sorted
// order, so a rename holding it and waiting on a name the start holds shared
// can cross the start: Postgres aborts one as a deadlock, and a template
// start, like a rename, is retried whole on that abort (retryDeadlock).
//
// Apart from that one crossing, nothing takes a lock of a level after one of
// a deeper level, so no two of them wait on each other in a cycle (#3200
// review, blocking finding 1).
func (p *PG) evaluateSystemRules(ctx context.Context, systemID string, now time.Time) error {
	ctx, done := beginEval(ctx, EvalSystemEvent)
	evalVisited(ctx, 1)
	defer done()
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin standard rule evaluation: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	commit, err := p.evaluateSystemRulesIn(ctx, tx, systemID, now)
	if err != nil || !commit {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: commit standard rule evaluation: %w", err)
	}
	return nil
}

// evaluateSystemRulesIn is evaluateSystemRules's work in the caller's
// transaction, and whether the caller should commit it: false for a system
// gone since it was marked, whose mark is then left as it was.
func (p *PG) evaluateSystemRulesIn(ctx context.Context, tx pgx.Tx, systemID string, now time.Time) (bool, error) {
	if err := lockAdvisory(ctx, tx, standardRulesSystemLockKey(systemID)); err != nil {
		return false, err
	}
	// The holder again, under the system's lock (#3311): a system handed off
	// since the sweep read it is its new holder's to evaluate. It is marked
	// due for that holder, durably (the sweep drained this process's
	// in-memory mark), and nothing else is read or written.
	owned, err := p.holdsKey(ctx, tx, rules.OwnerSystem, systemID)
	if err != nil {
		return false, err
	}
	if !owned {
		return true, p.markStandardRulesDue(ctx, tx, systemID)
	}
	locked, err := p.lockSystemRulesShared(ctx, tx, systemID)
	if err != nil {
		return false, err
	}
	if p.evaluationHook != nil {
		if err := p.evaluationHook(systemID); err != nil {
			return false, err
		}
	}
	// This evaluation spends the system's durable marks; it commits with
	// them, so a failure leaves them for the next tick. It deletes only the
	// marks it sees, each from a write already committed, so every value
	// such a write landed is read below. A mark from a write not yet
	// committed is not seen and outlives this evaluation, and the next tick
	// reads that write's values (#3650).
	kept, changes, err := spendSystemMarks(ctx, tx, []string{systemID})
	if err != nil {
		return false, err
	}
	standardRuleEvaluations.Add(1)
	sys := ownerRef{ID: systemID}
	var found bool
	if err := tx.QueryRow(ctx, `select exists (select 1 from system where id = $1::uuid)`, systemID).Scan(&found); err != nil {
		return false, fmt.Errorf("storage: read system %s: %w", systemID, err)
	}
	if !found {
		return false, nil
	}
	// Its rules compile against its slots: its standard's and its own (a
	// system built to no standard has only its own, #3655).
	evaluated, slots, unlocked, err := p.boundEvaluators(ctx, tx, systemID, locked)
	if err != nil {
		return false, err
	}
	// A rule a binding added after the locks were taken is not evaluated
	// here; the system stays due, so the next tick does.
	if unlocked {
		if _, err := tx.Exec(ctx, `insert into system_event_rule_due (system_id) values ($1::uuid)`, systemID); err != nil {
			return false, fmt.Errorf("storage: keep %s due: %w", systemID, err)
		}
	}
	held, err := heldOn(ctx, tx, systemID)
	if err != nil {
		return false, err
	}
	if err := recordSystemChanges(ctx, tx, changes); err != nil {
		return false, err
	}
	// A rule that explains others is evaluated first, so its alarm is open
	// when the alarms it explains raise.
	sort.SliceStable(evaluated, func(i, j int) bool { return len(evaluated[i].Explains) > 0 && len(evaluated[j].Explains) == 0 })
	seen := map[string]bool{}
	evaluating, offChoice := map[string]bool{}, map[string]bool{}
	if len(evaluated) > 0 {
		if readsAlarms(evaluated) {
			if err := markEffects(ctx, tx, slots); err != nil {
				return false, err
			}
		}
		props, metrics := systemKeysRead(evaluated)
		// The values the rules read name the managers behind them (#3633).
		vctx, sink := withManagerSink(ctx)
		own, err := p.systemOwnValues(vctx, tx, []string{systemID}, props, metrics)
		if err != nil {
			return false, err
		}
		// The system's number variables, resolved once for every rule that
		// reads any (#3255).
		var vars map[string]float64
		for _, r := range evaluated {
			if vars == nil && len(r.evaluate.Variables()) > 0 {
				if vars, err = ownerVariables(ctx, tx, "", systemID); err != nil {
					return false, err
				}
			}
		}
		lost, err := p.removedFrom(ctx, tx, []string{systemID}, map[string][]evaluatedRule{systemID: evaluated}, map[string]map[string]*ruleSlot{systemID: slots})
		if err != nil {
			return false, err
		}
		has := map[string]map[string]map[string]string{systemID: ownInstances(own[systemID])}
		for _, r := range evaluated {
			evaluating[r.ID] = true
			values, err := p.memberValues(vctx, tx, componentIDsOf(r.evaluate, slots), childrenIn(slots), r.evaluate)
			if err != nil {
				return false, err
			}
			addValues(has, values)
			for _, b := range fillsOf(r.evaluate, slots, values, own[systemID], lost.on(systemID)) {
				b.managers = sink.of(b, r.evaluate, systemID)
				if b.gone {
					offChoice[r.ID] = b.offChoice
					continue // a named slot with no member, or not in use: nothing to evaluate
				}
				identity := b.identity(r.evaluate.SlotsRead())
				key := standardRuleDedup(r.ID, identity)
				seen[key] = true
				evalRuleCounted(ctx, r.ID)
				if err := p.evaluateFill(ctx, tx, sys, r, b, identity, held[key], vars, now); err != nil {
					return false, err
				}
			}
		}
		if err := takeBack(ctx, tx, lost, has); err != nil {
			return false, err
		}
	}
	for key, h := range held {
		if seen[key] {
			continue
		}
		reason, why := unseenFillClear(evaluating[h.ruleID], h.identity, offChoice[h.ruleID])
		r, err := ruleForRelease(ctx, tx, h.ruleID)
		if err != nil {
			return false, err
		}
		if err := p.endSystemFiring(ctx, tx, "", r, sys, h.identity, h.alarmID, h.firing, nil, reason, why); err != nil {
			return false, err
		}
	}
	if err := p.correlateSystemAlarms(ctx, tx, sys, now); err != nil {
		return false, err
	}
	if _, err := tx.Exec(ctx, `delete from system_event_rule_state where system_id = $1::uuid
		and not ('standard-rule:' || rule_id::text || ':' || identity = any($2::text[]))`, systemID, keysOfSet(seen)); err != nil {
		return false, fmt.Errorf("storage: drop stale standard rule streaks: %w", err)
	}
	// A system that kept its health past the upgrade's switch has it worked
	// out now, whether or not an alarm of its moved.
	if len(kept) > 0 {
		if err := p.recomputeChain(ctx, tx, nil, kept, nil); err != nil {
			return false, err
		}
	}
	return true, nil
}

func keysOfSet(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// heldFill is what a rule holds on one fill of a system: its firing, its open
// alarm, or both.
type heldFill struct {
	ruleID, identity, alarmID string
	firing                    bool
	// slots is what the open alarm names now (alarm_slot), each
	// "slot/component" sorted, so a fill whose failing set moved while it
	// stays fired names its members again (#3656).
	slots []string
	// managers are the managing components the firing names (#3633).
	managers []string
	// stoodAt is since when it is known to have stood: when it took hold, or later
	// when it was seen to stand without a value that was removed (#4369).
	stoodAt time.Time
}

// heldSlotsSQL is the open alarm a's slots, each "slot/component", for
// heldFill.slots.
const heldSlotsSQL = `coalesce((select array_agg(x.slot_name || '/' || coalesce(coalesce(x.component_id, x.child_system_id)::text, '') order by 1) from alarm_slot x where x.alarm_id = a.id), '{}')`

// heldOn is what every rule holds on a system, by alarm identity: its
// firings, and its open alarms (one raised before firings were recorded
// holds alone).
func heldOn(ctx context.Context, tx pgx.Tx, systemID string) (map[string]heldFill, error) {
	rows, err := tx.Query(ctx, `
		select f.rule_id::text, f.identity, coalesce(a.id::text, ''), true, `+heldSlotsSQL+`, f.upstream_component_ids::text[], greatest(f.since, f.kept_at)
		from system_event_rule_firing f
		left join alarm a on a.system_id = f.system_id and a.cleared_at is null
			and a.dedup_key = 'standard-rule:' || f.rule_id::text || ':' || f.identity
		where f.system_id = $1::uuid
		union all
		select a.system_event_rule_id::text, substr(a.dedup_key, length('standard-rule:' || a.system_event_rule_id::text || ':') + 1), a.id::text, false, `+heldSlotsSQL+`, '{}'::text[], a.raised_at
		from alarm a
		where a.system_id = $1::uuid and a.cleared_at is null and a.system_event_rule_id is not null
		  and a.dedup_key like 'standard-rule:%'
		  and not exists (select 1 from system_event_rule_firing f where f.system_id = a.system_id and f.rule_id = a.system_event_rule_id
			and 'standard-rule:' || f.rule_id::text || ':' || f.identity = a.dedup_key)`, systemID)
	if err != nil {
		return nil, fmt.Errorf("storage: what rules hold on %s: %w", systemID, err)
	}
	defer rows.Close()
	out := map[string]heldFill{}
	for rows.Next() {
		var h heldFill
		if err := rows.Scan(&h.ruleID, &h.identity, &h.alarmID, &h.firing, &h.slots, &h.managers, &h.stoodAt); err != nil {
			return nil, err
		}
		out[standardRuleDedup(h.ruleID, h.identity)] = h
	}
	return out, rows.Err()
}

// ruleForRelease reads the rule a release ends: what its clear event needs.
func ruleForRelease(ctx context.Context, q querier, ruleID string) (*SystemEventRule, error) {
	r, err := scanSystemEventRule(q.QueryRow(ctx, `select `+systemEventRuleCols+` from system_event_rule r where r.id = $1::uuid`, ruleID))
	if errors.Is(err, pgx.ErrNoRows) {
		return &SystemEventRule{ID: ruleID}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("storage: read rule %s: %w", ruleID, err)
	}
	return r, nil
}

// boundEvaluators loads the rules bound to a system that the evaluation holds
// locked (unlocked reports a bound rule it does not hold), each merged with
// the bindings reaching it (boundOn decides whether it evaluates there) and
// compiled against the system's slots once per rule, binding and slot set;
// a rule that does not compile there evaluates nothing. It returns the
// system's slots, read when any rule is bound.
func (p *PG) boundEvaluators(ctx context.Context, tx pgx.Tx, systemID string, locked map[string]bool) ([]evaluatedRule, map[string]*ruleSlot, bool, error) {
	by, err := systemBindingsReaching(ctx, tx, systemID, "")
	if err != nil {
		return nil, nil, false, err
	}
	var ids []string
	unlocked := false
	for _, id := range boundSystemRuleIDs(by) {
		if locked[id] {
			ids = append(ids, id)
		} else {
			unlocked = true
		}
	}
	if len(ids) == 0 {
		return nil, nil, unlocked, nil
	}
	rs, err := systemRulesByID(ctx, tx, ids)
	if err != nil {
		return nil, nil, false, err
	}
	slots, err := p.systemRuleSlots(ctx, tx, systemID)
	if err != nil {
		return nil, nil, false, err
	}
	out, err := compileBound(ctx, tx, systemID, slotNamesOf(slots), by, rs)
	return out, slots, unlocked, err
}

// compileBound merges each rule with the bindings reaching the system (by,
// boundOn decides whether it evaluates there) and compiles it against the
// system's slots (slotNames, sorted), once per rule, binding and slot set;
// rs is in the order the rules evaluate.
func compileBound(ctx context.Context, tx pgx.Tx, systemID string, slotNames []string, by map[string][]systemBindingRow, rs []SystemEventRule) ([]evaluatedRule, error) {
	var spec *rules.StandardEnvSpec
	var out []evaluatedRule
	slotKey := strings.Join(slotNames, ",")
	for _, r := range rs {
		e, on := effectiveSystemRule(r, levelsOf(by[r.ID]))
		if !on {
			continue
		}
		cacheKey := r.ID + "@" + r.UpdatedAt.String() + "|" + e.criteriaFrom + "|" + slotKey
		if j, ok := standardEvaluators.Load(cacheKey); ok {
			out = append(out, evaluatedRule{e, j.(*rules.StandardEvaluator)})
			continue
		}
		if spec == nil {
			s, err := catalogEnvSpec(ctx, tx, slotNames)
			if err != nil {
				return nil, err
			}
			spec = &s
		}
		j, err := rules.CompileStandard(*spec, e.FireCriteria, e.ClearCriteria)
		if err != nil {
			slog.Warn("system event rule does not compile on this system's slots; it evaluates nothing here", "facility", "rules",
				"rule", r.Name, "system", systemID, "error", err.Error())
			continue
		}
		standardEvaluators.Store(cacheKey, j)
		out = append(out, evaluatedRule{e, j})
	}
	return out, nil
}

// evaluateFill decides one fill of a rule on a system and applies what takes effect.
func (p *PG) evaluateFill(ctx context.Context, tx pgx.Tx, sys ownerRef, r evaluatedRule, b slotFill, identity string, h heldFill, vars map[string]float64, now time.Time) error {
	action, needed := rules.Hold, false
	if b.missing == "" {
		var askErr error
		b.fill.Missing = func() (had bool) {
			had, askErr = hadValuesOf(ctx, tx, r.evaluate.QuietInLists(b.fill))
			return had
		}
		a, n, _, err := r.evaluate.DecideLeft(b.fill, vars)
		if askErr != nil {
			return askErr
		}
		if err != nil {
			slog.Warn("system event rule could not evaluate a fill", "facility", "rules", "rule", r.Name, "system", sys.ID, "error", err.Error())
			b.lostAt = time.Time{} // nothing was decided
		} else {
			action, needed = a, n
		}
	}
	ends, err := p.standsOnWhatIsLeft(ctx, tx, sys, r, b, identity, h, action, needed)
	if err != nil {
		return err
	}
	if ends {
		action = rules.Hold
	}
	if err := p.stepStandardRule(ctx, tx, sys, r, b, identity, h, action, vars, now); err != nil || !ends {
		return err
	}
	return p.endSystemFiring(ctx, tx, "", &r.SystemEventRule, sys, identity, h.alarmID, h.firing, nil,
		ClearReasonLinkEnded, "the record it stood on is not about this system any more")
}

// stepStandardRule advances one fill's streak by a decision and applies
// whatever takes effect: an action already in force (fire while fired, clear
// while not) breaks any contrary streak and does nothing. vars are the
// system's number variables the decision read.
func (p *PG) stepStandardRule(ctx context.Context, tx pgx.Tx, sys ownerRef, r evaluatedRule, b slotFill, identity string, h heldFill, action rules.Action, vars map[string]float64, now time.Time) error {
	var prev rules.Streak
	var pending string
	var since time.Time
	var prevDue *time.Time
	writes := streakWritesFrom(ctx)
	buffered, inBuffer := writes.read(streakSystem, r.ID, sys.ID, identity)
	var err error
	if !inBuffer {
		err = tx.QueryRow(ctx, `select pending, since, due_at from system_event_rule_state where rule_id = $1::uuid and system_id = $2::uuid and identity = $3`,
			r.ID, sys.ID, identity).Scan(&pending, &since, &prevDue)
	}
	switch {
	case inBuffer:
		prev = buffered
		if d, ok := writes.dueOf(streakSystem, r.ID, sys.ID, identity); ok {
			prevDue = &d
		}
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		return fmt.Errorf("storage: read standard rule streak: %w", err)
	default:
		prev = rules.Streak{Pending: rules.Clear, Since: since}
		if pending == "fire" {
			prev.Pending = rules.Fire
		}
	}
	// A rule that opens an alarm is in force only while it is open: a firing
	// left with no alarm (its alarm cleared by another writer) fires again.
	inForce := h.alarmID != "" || (h.firing && r.Severity == "")
	criteriaHold := action == rules.Fire
	if (action == rules.Fire && inForce) || (action == rules.Clear && !inForce) {
		action = rules.Hold
	}
	// A planned start can be before a streak another writer began (a server whose
	// ticks fall at another moment, a binding write while this pass ran, a server
	// from before #3534): the streak goes on from its own start, never an earlier
	// one, which would end its wait early. Only a start the database's clock has
	// not reached yet is not kept: that clock was set back. It is read as it is
	// now, since this transaction can be older than the streak.
	if prev.Pending == action && prev.Since.After(now) {
		var clock time.Time
		if err := tx.QueryRow(ctx, `select clock_timestamp()`).Scan(&clock); err != nil {
			return fmt.Errorf("storage: read database time: %w", err)
		}
		if !prev.Since.After(clock) {
			now = prev.Since
		}
	}
	next, effect := rules.Step(prev, action, now, r.FireSustain, r.ClearSustain)
	// The streak is written when it moved, or when the time it comes due moved
	// (its sustain was edited): the tick reads that time.
	due := streakDueAt(next, r.FireSustain, r.ClearSustain)
	moved := next.Pending != prev.Pending || !next.Since.Equal(prev.Since) ||
		(next.Pending != rules.Hold && (prevDue == nil || !prevDue.Equal(due)))
	switch {
	case writes != nil && moved:
		writes.inputAt = writes.newestOf(b.valuedIDs())
		writes.putDue(streakSystem, r.ID, sys.ID, identity, next, due)
	case moved:
		if next.Pending == rules.Hold {
			if _, err := tx.Exec(ctx, `delete from system_event_rule_state where rule_id = $1::uuid and system_id = $2::uuid and identity = $3`,
				r.ID, sys.ID, identity); err != nil {
				return fmt.Errorf("storage: end standard rule streak: %w", err)
			}
		} else if _, err := tx.Exec(ctx, `insert into system_event_rule_state (rule_id, system_id, identity, pending, since, due_at)
			values ($1::uuid, $2::uuid, $3, $4, $5, $6)
			on conflict (rule_id, system_id, identity) do update set pending = excluded.pending, since = excluded.since, due_at = excluded.due_at`,
			r.ID, sys.ID, identity, pendingWord(next.Pending), next.Since, due); err != nil {
			return fmt.Errorf("storage: save standard rule streak: %w", err)
		}
	}
	// What the alarm names, worked out only for a fill whose criteria hold.
	var slots []AlarmSlot
	if criteriaHold && (effect == rules.Fire || h.alarmID != "") {
		slots = b.alarmSlots(r.evaluate, vars)
	}
	// A fill that stays fired while its failing set moved names its members
	// again, so its root is chosen again over them (#3656).
	if criteriaHold && h.alarmID != "" {
		if err := renameAlarmSlots(ctx, tx, h.alarmID, h.slots, slots); err != nil {
			return err
		}
	}
	// A firing that holds names the managers behind the values it read now,
	// written only when they moved (#3633). A fill whose criteria do not hold
	// is ending, and its values say nothing about who manages it.
	if effect == rules.Hold && criteriaHold && h.firing && !slices.Equal(h.managers, b.managers) {
		if err := p.setSystemFiringManagers(ctx, tx, &r.SystemEventRule, sys.ID, identity, b.managers); err != nil {
			return err
		}
	}
	switch effect {
	case rules.Fire:
		// The newest input change the fire read: a member's failure, or a
		// sample the batch read (#3363, #3656).
		at := b.failedAt()
		if writes != nil {
			if n := writes.newestOf(b.valuedIDs()); n.After(at) {
				at = n
			}
		}
		return p.fireSystemRule(ctx, tx, sys, &r.SystemEventRule, identity, slots, b, at)
	case rules.Clear:
		return p.endSystemFiring(ctx, tx, "", &r.SystemEventRule, sys, identity, h.alarmID, h.firing, &b, ClearReasonResolved, "its rule's clear held")
	}
	return nil
}

// renameAlarmSlots rewrites an open alarm's slots to want when they differ
// from had (each "slot/component", sorted).
func renameAlarmSlots(ctx context.Context, tx pgx.Tx, alarmID string, had []string, want []AlarmSlot) error {
	names := make([]string, len(want))
	for i, w := range want {
		names[i] = w.Slot + "/" + w.member()
	}
	sort.Strings(names)
	if slices.Equal(names, had) {
		return nil
	}
	if _, err := tx.Exec(ctx, `delete from alarm_slot where alarm_id = $1::uuid`, alarmID); err != nil {
		return fmt.Errorf("storage: rename the slots of alarm %s: %w", alarmID, err)
	}
	sa, sn, sc, sk := alarmSlotArgs(alarmID, want)
	if _, err := tx.Exec(ctx, insertAlarmSlotsSQL, sa, sn, sc, sk); err != nil {
		return fmt.Errorf("storage: rename the slots of alarm %s: %w", alarmID, err)
	}
	return nil
}

// streakDueAt is when a pending streak's sustain runs out: its start plus the
// sustain it holds for (the fire sustain of a fire streak, the clear sustain
// of a clear one). Zero for no streak.
func streakDueAt(s rules.Streak, fireSustain, clearSustain time.Duration) time.Time {
	switch s.Pending {
	case rules.Fire:
		return s.Since.Add(fireSustain)
	case rules.Clear:
		return s.Since.Add(clearSustain)
	}
	return time.Time{}
}

// fireSystemRule fires a rule on one fill of a system: its firing recorded,
// the system's alarm opened when the rule (as it applies there) carries a
// severity, and its fire event written owned by the system, naming the alarm.
func (p *PG) fireSystemRule(ctx context.Context, tx pgx.Tx, sys ownerRef, r *SystemEventRule, identity string, slots []AlarmSlot, b slotFill, at time.Time) error {
	if tb := transitionsFrom(ctx); tb != nil {
		tb.sys = append(tb.sys, sysTransition{fire: true, r: r, sys: sys.ID, identity: identity, slots: slots, members: memberNames(&b), at: at, managers: b.managers})
		return nil
	}
	var eventID int64
	err := tx.QueryRow(ctx, `insert into system_event_rule_firing (rule_id, system_id, identity, upstream_component_ids, fire_event_id)
		values ($1::uuid, $2::uuid, $3, $4::uuid[], `+nextEventIDSQL+`)
		on conflict do nothing returning fire_event_id`, r.ID, sys.ID, identity, managerArray(b.managers)).Scan(&eventID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("storage: record rule %s firing on %s: %w", r.Name, sys.ID, err)
	}
	if err == nil {
		evalTransitioned(ctx)
	}
	alarmID := ""
	if r.Severity != "" {
		id := r.ID
		// An open alarm of a rule that explains this one, on a slot and
		// member both name, is its root (#3209), set before the raise's
		// notifications so they are written suppressed.
		a, opened, err := p.raiseSystemAlarmTx(ctx, tx, "", sys, SystemAlarmSpec{Severity: r.Severity, Message: standardRuleMessage(*r),
			DedupKey: standardRuleDedup(r.ID, identity), Slots: slots, StandardRuleID: &id, OpensAt: inputTime(at), ManagedBy: b.managers,
			ask: &rootAsk{sys.ID, r.Name, identity, r.FireCriteria, slots}},
			alarmOpening{eventID: eventID, write: func(alarmID string, eventID int64) error {
				return orGenericFire(r.FireEventType, func(typ string) error {
					return writeSystemRuleEvent(ctx, tx, r, typ, sys.ID, alarmID, &b, "", eventMark{id: eventID})
				})
			}})
		if err != nil {
			return err
		}
		if opened {
			return nil // the raise wrote its event
		}
		alarmID = a.ID
	}
	return admittedEvent(writeSystemRuleEvent(ctx, tx, r, r.FireEventType, sys.ID, alarmID, &b, "", eventMark{id: eventID}))
}

// admittedEvent lets a rule's transition stand when the event type it names is one
// the writer ruling now refuses (ADR-1100): the firing and the alarm still
// move, writing no event, so the rule can be released or deleted.
func admittedEvent(err error) error {
	if errors.Is(err, ErrKeyWriterRefused) {
		return nil
	}
	return err
}

// endSystemFiring ends what a rule holds on one fill of a system: its firing
// deleted, its open alarm cleared with reason, and, when a firing was
// recorded and the rule has a clear type, its clear event written naming the
// alarm. An alarm open with no firing, or a firing the upgrade recorded from
// an alarm opened before rules wrote events (from_alarm), clears with no
// event, so its episode never has an end without a start. b
// is the fill the clear read, nil for a release.
func (p *PG) endSystemFiring(ctx context.Context, tx pgx.Tx, actorID string, r *SystemEventRule, sys ownerRef, identity, alarmID string, firing bool, b *slotFill, reason, why string) error {
	if tb := transitionsFrom(ctx); tb != nil && actorID == "" {
		tb.sys = append(tb.sys, sysTransition{r: r, sys: sys.ID, identity: identity, alarmID: alarmID, firing: firing, reason: reason, why: why, members: memberNames(b)})
		return nil
	}
	if firing {
		// A firing the upgrade recorded from an alarm open before rules wrote
		// events (from_alarm) had no fire event, so it ends with no clear one.
		var fromAlarm bool
		err := tx.QueryRow(ctx, `delete from system_event_rule_firing where rule_id = $1::uuid and system_id = $2::uuid and identity = $3
			returning from_alarm`, r.ID, sys.ID, identity).Scan(&fromAlarm)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("storage: end rule %s firing on %s: %w", r.Name, sys.ID, err)
		}
		if err == nil {
			evalTransitioned(ctx)
		}
		firing = err == nil && !fromAlarm
	}
	if alarmID != "" {
		if _, err := p.clearSystemAlarmTx(ctx, tx, actorID, sys, alarmID, reason, why); err != nil {
			return err
		}
	}
	if !firing || r.ClearEventType == "" {
		return nil
	}
	if reason == ClearReasonResolved {
		reason = ""
	}
	return admittedEvent(writeSystemRuleEvent(ctx, tx, r, r.ClearEventType, sys.ID, alarmID, b, reason, eventMark{}))
}

// memberNames is a fill's member names by slot, nil for no fill (a release).
func memberNames(b *slotFill) map[string]string {
	if b == nil {
		return nil
	}
	out := make(map[string]string, len(b.members))
	for s, m := range b.members {
		out[s] = m.name
	}
	return out
}

// writeSystemRuleEvent records one of a rule's transitions as an event owned by the
// system: derived, naming the rule (by name, and by id in its attributes,
// which outlive a rename), carrying the alarm the same transaction opened or
// resolved ("" for none), with the rule's message and, for a fill read, each
// read slot's member as attributes; reason is why a release ended it, "" for
// a clear that held. mark is the event's id and time when they are already
// decided (#4196).
func writeSystemRuleEvent(ctx context.Context, tx pgx.Tx, r *SystemEventRule, eventType, systemID, alarmID string, b *slotFill, reason string, mark eventMark) error {
	// A rule's event is the rule's: never a key another writer owns (ADR-0161).
	if err := admitWrites(ctx, tx, writeEvent, gatewayWriter(writerclass.EventRule), []keyedWrite{{key: eventType}}); err != nil {
		return err
	}
	attrs := map[string]any{"rule": r.Name, "rule_id": r.ID}
	if b != nil {
		members := map[string]string{}
		for s, m := range b.members {
			members[s] = m.name
		}
		attrs["slots"] = members
	}
	if reason != "" {
		attrs["reason"] = reason
	}
	raw, err := json.Marshal(attrs)
	if err != nil {
		return fmt.Errorf("storage: rule %s event attributes: %w", r.Name, err)
	}
	if _, err := tx.Exec(ctx, `insert into event (id, ts, owner_kind, system_id, event_type_id, instance, origin, message, attributes,
			provenance, source, source_rule, alarm_id)
		overriding system value
		values (coalesce(nullif($7::bigint, 0), `+nextEventIDSQL+`), coalesce($8::timestamptz, now()), 'system', $1::uuid, (select id from event_type_in_effect() event_type where name = $2), '', 'derived', $3, $4::jsonb,
			'observed', 'rule', $5, $6::uuid)`,
		systemID, eventType, standardRuleMessage(*r), string(raw), r.Name, nullIfEmpty(alarmID), mark.id, inputTime(mark.at)); err != nil {
		return fmt.Errorf("storage: rule %s event %s on system %s: %w", r.Name, eventType, systemID, err)
	}
	return nil
}

// standardRuleMessage is a rule's message: its message, else its label, else
// its name.
func standardRuleMessage(r SystemEventRule) string {
	for _, m := range []string{r.Message, r.Label, r.Name} {
		if strings.TrimSpace(m) != "" {
			return m
		}
	}
	return r.Name
}

// reconcileStandardMarks catches a mark lost between a sample's commit and
// this process noting it (a dropped hook, a crash, a durable mark another
// process spent too early), and moves the watermark (#3207, #3535, #3650). It
// reads only the rows the landings did not note, of the keys some standard
// rule reads, landed since the watermark, and marks the systems those rows
// reach. A row a landing noted was marked with it, so a pass with nothing lost
// marks nothing, and with no rule reading any key it reads no rows at all. A
// fresh process starts from the newest row less a margin, so a mark the
// process before it lost is caught too. A mark lost in a running process is
// caught on its next housekeeping pass after its row commits, within
// standardHousekeepingEvery and a tick.
//
// The watermark is not the newest id. A row's id is taken when its insert
// runs, but the row is seen only when its transaction commits, so a row still
// open when a higher id commits would fall below a watermark at the newest id
// and never be read. So the watermark moves only to an id every transaction
// that could own a row at or below it has ended (reconcileHorizon), and the
// rows a pass reads above the watermark are noted, so the next pass, which
// reads them again, passes over them and reads only the late ones.
func (p *PG) reconcileStandardMarks(ctx context.Context) error {
	own, err := p.passTransaction(ctx)
	if err != nil {
		return err
	}
	var hi int64
	var xmin uint64
	if err := p.pool.QueryRow(ctx, `select coalesce(max(id), 0), `+oldestRunningSQL+` from property`).Scan(&hi, &xmin); err != nil {
		return fmt.Errorf("storage: reconcile watermark: %w", err)
	}
	// A fresh process starts from the newest row less the span, which a mark
	// the process before it lost falls inside. A transaction open for a long
	// time (a large backfill) holds the watermark back, and past the span it
	// is let go, so a pass never reads more than the span.
	wm := max(p.standardWatermark.Load(), hi-reconcileSpan, 0)
	safe := max(p.standardHorizon.pass(hi, xmin, own), wm)
	p.standardHorizon.forget(safe)
	if len(p.standardKeys.reads()) == 0 || hi <= wm {
		// No rule reads any key: no row can mark a system. A key gained
		// later marks every system whose rules read it (dueStandardSystems),
		// and the rows above the watermark are read once a rule reads a key.
		p.standardWatermark.Store(safe)
		p.standardNoted.forget(safe)
		return nil
	}
	noted := p.standardNoted.within(wm, hi)
	var systems []string
	var read []int64
	p.reconcileReads.Add(1)
	if err := p.pool.QueryRow(ctx, `
		with fresh as materialized (
			select p.id, p.component_id, t.name as key from property p join property_type t on t.id = p.property_type_id
			where p.id > $1 and p.id <= $2 and p.component_id is not null and p.provenance = 'observed'
				and t.name in (select rr.key from system_event_rule_read rr)
				and not exists (select 1 from unnest($3::bigint[]) n(id) where n.id = p.id)
		)
		select coalesce((select array_agg(f.id) from fresh f), '{}'),
			coalesce((select array_agg(distinct a.downstream_system_id::text) from fresh f
			join membership_relationship a on a.upstream_component_id = f.component_id
			join system s on s.id = a.downstream_system_id
			left join slot_fill sa on sa.membership_relationship_id = a.id
			left join system_slot sl on sl.id = sa.slot_id and `+slotOfSystemSQL("sl", "s")+`
			join system_event_rule_read rr on rr.key = f.key and (rr.reach = 'member' or (rr.reach = 'slot' and rr.slot_name = sl.name))
			join system_event_rule_binding b on b.rule_id = rr.rule_id and (b.platform or b.system_id = s.id or b.standard_id = s.standard_id)
				and (rr.binding_id is null or rr.binding_id = b.id)), '{}')`,
		wm, hi, noted).Scan(&read, &systems); err != nil {
		return fmt.Errorf("storage: standard rule reconcile: %w", err)
	}
	// The systems are marked before the rows are noted: a row noted is one
	// whose systems are marked.
	p.reconcileMarks.Add(int64(len(systems)))
	p.standardDue.add(systems...)
	p.standardNoted.add(read...)
	p.standardWatermark.Store(safe)
	p.standardNoted.forget(safe)
	return nil
}

// correlateSystemAlarms keeps the system's alarms' roots true (#3209, onto
// ADR-2895's model, #3656): each open alarm's root is chosen again, its
// failing members' roots first, then the explaining rules' alarms, so an
// alarm whose failing member was adopted under a root follows it, and one
// with no root is adopted by an explaining alarm that opened after it. One
// with nothing to root it any more is promoted, a root of its own, audited and
// announced as raised, unless its rule is holding its clear. A root that
// cleared is waited on first, for the rule's fire sustain as of now, so a
// recovery pages nobody. A root that is still open but no longer explains the
// alarm, or whose row was deleted, is not: nothing is recovering, and its
// clear may never come. Until it is promoted the alarm keeps its root and
// says nothing. Health is recomputed when a cause moved.
func (p *PG) correlateSystemAlarms(ctx context.Context, tx pgx.Tx, sys ownerRef, now time.Time) error {
	return p.correlateSystemAlarmsMany(ctx, tx, []string{sys.ID}, now)
}

// systemSustainRunSQL is whether the fire sustain of the rule sr that raised
// system alarm a has run since its root r cleared, as of at: the sustain as
// bound for the alarm's system, the most specific binding that sets one
// (effectiveSystemRule), else the rule's own.
func systemSustainRunSQL(at string) string {
	return `r.cleared_at is not null and r.cleared_at + coalesce((select b.fire_sustain from system_event_rule_binding b
			join system s on s.id = a.system_id
			where b.rule_id = sr.id and b.fire_sustain is not null and (b.platform or b.system_id = s.id or b.standard_id = s.standard_id)
			order by b.system_id is null, b.standard_id is null limit 1), sr.fire_sustain) <= ` + at
}

// systemFireSQL is the criteria the rule sr that raised system alarm a fires on
// for the alarm's system, by the same order as systemSustainRunSQL.
const systemFireSQL = `coalesce((select b.fire_criteria from system_event_rule_binding b
			join system s on s.id = a.system_id
			where b.rule_id = sr.id and b.fire_criteria is not null and (b.platform or b.system_id = s.id or b.standard_id = s.standard_id)
			order by b.system_id is null, b.standard_id is null limit 1), sr.fire_criteria)`

// systemAlarmIdentitySQL is the identity a system rule's alarm a holds its
// streak under: its dedup key past standardRuleDedup's prefix.
const systemAlarmIdentitySQL = `substr(a.dedup_key, length('standard-rule:' || a.system_event_rule_id::text || ':') + 1)`

// systemClearPendingSQL is whether the rule that raised system alarm a is
// holding a clear of it.
const systemClearPendingSQL = `exists (select 1 from system_event_rule_state st where st.rule_id = a.system_event_rule_id
		and st.system_id = a.system_id and st.identity = ` + systemAlarmIdentitySQL + ` and st.pending = 'clear')`

// systemRootLostSQL is whether system alarm a's root row was deleted, which
// leaves its root_alarm_id null as an alarm that never had a root.
const systemRootLostSQL = `(a.root_alarm_id is null and a.root_gone)`

// dueSystemCausedSQL is the systems with an alarm due for promotion at
// $2, the test dueCausedSQL makes for a component's: its root cleared,
// its rule's fire sustain run since, no clear pending; or its root deleted.
// (A root still open that stops explaining an alarm does so by a write that
// marks the system due: a slot, a member's health, a rule.) One with a failing
// member whose own alarm still waits under that same root waits with it
// (failingMemberRoots). dueStandardSystems reads it, so a due alarm's system
// is evaluated and correlateSystemAlarmsMany, which tests each again, acts on
// it; a waiting alarm brings no system back.
//
// offset 0 is a fence: Postgres tests the root first, and looks for a failing
// member only for the alarms whose root is over. Without it, it may read every
// open alarm under the root for each system alarm that waits, on every tick of an
// outage.
var dueSystemCausedSQL = `select d.system_id::text from (
			select a.id, a.system_id, a.root_alarm_id from alarm a
			left join alarm r on r.id = a.root_alarm_id
			join system_event_rule sr on sr.id = a.system_event_rule_id
			where a.system_id is not null and a.cleared_at is null and a.promoted_at is null
			  and (` + systemRootLostSQL + ` or (` + systemSustainRunSQL("$2") + `)) and not ` + systemClearPendingSQL + `
			offset 0) d
		where not exists (select 1 from alarm m join severity_level l on l.name = m.severity and l.health_effect <> 'none'
			join alarm_slot x on x.alarm_id = d.id and (x.component_id = m.component_id or x.child_system_id = m.system_id)
			where m.root_alarm_id = d.root_alarm_id and m.cleared_at is null and m.promoted_at is null)`

// correlateSystemAlarmsMany is correlateSystemAlarms for a batch of systems:
// the alarms to correlate are read in one statement, the chains lifted in one
// per round, and the health of every system a cause moved recomputed in one
// call. The promotion's time is now or the transaction's, the later: a root
// this same transaction cleared is cleared at its own time.
func (p *PG) correlateSystemAlarmsMany(ctx context.Context, tx pgx.Tx, systems []string, now time.Time) error {
	rows, err := tx.Query(ctx, `select a.system_id::text, a.id::text, sr.name, sr.id::text, `+systemAlarmIdentitySQL+`, `+systemFireSQL+`,
			`+systemRootLostSQL+` or (r.id is not null and (r.cleared_at is null or (`+systemSustainRunSQL("greatest($2, now())")+`))), `+systemClearPendingSQL+`,
			coalesce(a.root_alarm_id::text, ''),
			coalesce(array_agg(x.slot_name) filter (where x.slot_name is not null), '{}'),
			coalesce(array_agg(coalesce(x.component_id::text, '')) filter (where x.slot_name is not null), '{}'),
			coalesce(array_agg(coalesce(x.child_system_id::text, '')) filter (where x.slot_name is not null), '{}')
		from alarm a join system_event_rule sr on sr.id = a.system_event_rule_id
		left join alarm r on r.id = a.root_alarm_id
		left join alarm_slot x on x.alarm_id = a.id
		where a.system_id = any($1::uuid[]) and a.cleared_at is null and a.promoted_at is null
		group by a.system_id, a.id, sr.id, r.id
		order by a.system_id, a.raised_at, a.id`, systems, now)
	if err != nil {
		return fmt.Errorf("storage: system alarms to correlate: %w", err)
	}
	type cand struct {
		system, id, rule string
		ruleID, identity string
		fire             string
		// rootOver is whether the stored root, if nothing roots the alarm
		// now, is done with: deleted, open but explaining it no longer, or
		// cleared with the fire sustain run since.
		rootOver     bool
		clearPending bool
		root         string
		slots, comps []string
		children     []string
	}
	writes := streakWritesFrom(ctx)
	var cs []cand
	for rows.Next() {
		var c cand
		if err := rows.Scan(&c.system, &c.id, &c.rule, &c.ruleID, &c.identity, &c.fire, &c.rootOver, &c.clearPending, &c.root, &c.slots, &c.comps, &c.children); err != nil {
			rows.Close()
			return err
		}
		// A batch holds its streak writes until it commits (streakWrites): a
		// clear it began or dropped is read there, not from the table.
		if s, ok := writes.read(streakSystem, c.ruleID, c.system, c.identity); ok {
			c.clearPending = s.Pending == rules.Clear
		}
		cs = append(cs, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	moved := map[string]bool{}
	// Every open alarm asks for its root again, in one statement a kind
	// (systemAlarmRoots, #3656): its failing set, and each failing member's
	// root, may have moved since it was chosen.
	asks := make([]rootAsk, len(cs))
	for i, c := range cs {
		slots := make([]AlarmSlot, len(c.slots))
		for j := range c.slots {
			slots[j] = AlarmSlot{Slot: c.slots[j], ComponentID: c.comps[j], ChildSystemID: c.children[j]}
		}
		asks[i] = rootAsk{c.system, c.rule, c.identity, c.fire, slots}
	}
	roots, err := systemAlarmRoots(ctx, tx, asks, nil)
	if err != nil {
		return err
	}
	// The adopted and re-rooted, in one write.
	adopted := map[string]string{}
	for i, c := range cs {
		root := roots[i]
		if root == c.id {
			root = ""
		}
		switch {
		case root != "" && root != c.root:
			adopted[c.id] = root
			moved[c.system] = true
		case root == "" && c.rootOver && !c.clearPending:
			// Nothing explains it and it is still failing: a root of its own.
			tag, err := tx.Exec(ctx, `update alarm set promoted_at = now(), updated_at = now()
				where id = $1::uuid and cleared_at is null and promoted_at is null`, c.id)
			if err != nil {
				return fmt.Errorf("storage: promote system alarm %s: %w", c.id, err)
			}
			if tag.RowsAffected() == 0 {
				continue // cleared since it was read
			}
			alarmID := c.id
			if err := writeAlarmAudit(ctx, tx, "", "promote", alarmID, map[string]any{"promoted_at": nil},
				map[string]any{"system": c.system, "Message": CausedPromoted}); err != nil {
				return err
			}
			if err := p.queuePromotedTx(ctx, tx, alarmOwner{kind: "system", id: c.system}, c.id); err != nil {
				return err
			}
			moved[c.system] = true
		}
	}
	if err := setSystemRoots(ctx, tx, adopted); err != nil {
		return err
	}
	// A mid rule evaluated before its own explainer raised unrooted and its
	// caused alarms were rooted under it; rooting it since leaves them two
	// levels deep. The chains of roots below the systems' open alarms are
	// read in one statement, the chooser lifts each alarm onto the top of its
	// chain (correlate.Lift), and the lifted are written in one.
	rows, err = tx.Query(ctx, `with recursive chain(id) as (
			select a.id from alarm a where a.system_id = any($1::uuid[]) and a.cleared_at is null and a.promoted_at is null and a.root_alarm_id is not null
			union
			select a.root_alarm_id from alarm a join chain on chain.id = a.id where a.root_alarm_id is not null
		)
		select a.id::text, coalesce(a.root_alarm_id::text, ''), a.promoted_at is not null, a.cleared_at is not null,
			coalesce(a.system_id::text, ''), coalesce(a.system_id = any($1::uuid[]), false) and a.cleared_at is null and a.promoted_at is null
		from alarm a join chain on chain.id = a.id`, systems)
	if err != nil {
		return fmt.Errorf("storage: chained system alarms: %w", err)
	}
	links := map[string]correlate.Link{}
	systemOf := map[string]string{}
	var from []string
	for rows.Next() {
		var id, system string
		var l correlate.Link
		var start bool
		if err := rows.Scan(&id, &l.Root, &l.Promoted, &l.Cleared, &system, &start); err != nil {
			rows.Close()
			return err
		}
		links[id], systemOf[id] = l, system
		if start && l.Root != "" {
			from = append(from, id)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("storage: chained system alarms: %w", err)
	}
	lifted := correlate.Lift(from, links)
	if err := setSystemRoots(ctx, tx, lifted); err != nil {
		return err
	}
	for id := range lifted {
		moved[systemOf[id]] = true
	}
	if len(moved) == 0 {
		return nil
	}
	refs := make([]ownerRef, 0, len(moved))
	for _, id := range sortedKeys(moved) {
		refs = append(refs, ownerRef{ID: id})
	}
	return p.recomputeChain(ctx, tx, nil, refs, nil)
}

// setSystemRoots points each open system alarm of roots at its root, in one
// write.
func setSystemRoots(ctx context.Context, tx pgx.Tx, roots map[string]string) error {
	if len(roots) == 0 {
		return nil
	}
	ids, to := splitRoots(roots)
	if _, err := tx.Exec(ctx, `update alarm a set root_alarm_id = t.root, root_gone = false, updated_at = now()
		from unnest($1::uuid[], $2::uuid[]) as t(id, root) where a.id = t.id`, ids, to); err != nil {
		return fmt.Errorf("storage: root %d system alarms: %w", len(ids), err)
	}
	return nil
}

// explainedRuleNames is the names some system event rule explains.
func explainedRuleNames(ctx context.Context, tx pgx.Tx) (map[string]bool, error) {
	rows, err := tx.Query(ctx, `select distinct unnest(explains) from system_event_rule`)
	if err != nil {
		return nil, fmt.Errorf("storage: rule names explained: %w", err)
	}
	names, err := scanNames(rows, "explained rule names")
	if err != nil {
		return nil, err
	}
	out := make(map[string]bool, len(names))
	for _, n := range names {
		out[n] = true
	}
	return out, nil
}
