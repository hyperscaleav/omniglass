package storage

import (
	"context"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/rules"
)

// What the tick's batch of component event evaluations reads once (#3355). A
// evaluation decided one series at a time asks the database for the owner's
// facts and bindings, the series' lock, its firing and its streak, each in a
// statement of its own: the work a landing held already when it evaluated at
// ingest. The tick has the batch's series in hand before it evaluates, so it asks
// for each in one statement, and each evaluation answers from what was read:
//
//   - the newest samples (newestOf, one statement a lane),
//   - the owners' facts and bindings (prefetchOwners),
//   - the series locks, taken together in key order (lockSeries),
//   - the firings in force and the pending streaks of every series the rules
//     bound to its owner reach (readStates).
//
// The rules the batch evaluates by are read once as before (newRuleEvaluator).

// prefetchOwners reads the facts of every component in comps in one
// statement, so an evaluation's ownerFacts finds them held.
func (e *ruleEvaluator) prefetchOwners(ctx context.Context, tx pgx.Tx, comps []string) error {
	var want []string
	for _, c := range comps {
		if _, ok := e.owner[c]; !ok {
			want = append(want, c)
		}
	}
	if len(want) == 0 {
		return nil
	}
	rows, err := tx.Query(ctx, `select c.id::text, c.name, coalesce(ct.name, ''), `+networkPortsSQL("c.id")+`,
			`+componentBindingsSQL("c.id", "")+` from component c
		left join product p on p.id = c.product_id left join component_type ct on ct.id = p.component_type_id
		where c.id = any($1::uuid[])`, want)
	if err != nil {
		return fmt.Errorf("storage: rule owners: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		o := &ruleOwner{}
		var bound []byte
		if err := rows.Scan(&o.comp.ID, &o.comp.Name, &o.typeName, &o.ports, &bound); err != nil {
			return fmt.Errorf("storage: rule owners: %w", err)
		}
		if o.bindings, err = decodeBindings(bound); err != nil {
			return err
		}
		e.owner[o.comp.ID] = o
	}
	return rows.Err()
}

// seriesOf is the rule series (rule, component, instance) the batch's marks
// reach: every enabled rule on a mark's key that is bound to its owner.
func (e *ruleEvaluator) seriesOf(marks []seriesMark) []streakWriteKey {
	seen := map[streakWriteKey]bool{}
	var out []streakWriteKey
	for _, m := range marks {
		o, ok := e.owner[m.component]
		if !ok {
			continue
		}
		for _, rule := range e.byKey[m.key] {
			r, on := e.bound(rule, o, m.instance)
			if !on {
				continue
			}
			k := streakWriteKey{streakComponent, r.ID, m.component, m.instance}
			if !seen[k] {
				seen[k] = true
				out = append(out, k)
			}
		}
	}
	slices.SortFunc(out, func(a, b streakWriteKey) int {
		return compareStrings(ruleSeriesLockKey(a.rule, a.owner, a.key), ruleSeriesLockKey(b.rule, b.owner, b.key))
	})
	return out
}

func compareStrings(a, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// prepare reads, for the marks a batch evaluates, everything an evaluation would
// ask the database for per series: the owners' facts, then the series locks
// (in key order, the order every sweep and every batch takes them), then the
// firings and streaks, which the locks make a consistent read. It sets what it
// read on writes, which the batch's evaluations answer from.
func (e *ruleEvaluator) prepare(ctx context.Context, tx pgx.Tx, marks []seriesMark, w *streakWrites) error {
	comps := make([]string, 0, len(marks))
	for _, m := range marks {
		comps = append(comps, m.component)
	}
	slices.Sort(comps)
	if err := e.prefetchOwners(ctx, tx, slices.Compact(comps)); err != nil {
		return err
	}
	series := e.seriesOf(marks)
	if len(series) == 0 {
		return nil
	}
	locks := make([]string, len(series))
	rs, cs, is := make([]string, len(series)), make([]string, len(series)), make([]string, len(series))
	for i, k := range series {
		locks[i] = ruleSeriesLockKey(k.rule, k.owner, k.key)
		rs[i], cs[i], is[i] = k.rule, k.owner, k.key
	}
	if err := lockSeriesKeys(ctx, tx, locks); err != nil {
		return err
	}
	w.locked = make(map[string]bool, len(locks))
	for _, l := range locks {
		w.locked[l] = true
	}
	var held, keys []string
	for _, m := range marks {
		if m.lane == rules.LaneProperty && m.instance == "" {
			held, keys = append(held, m.component), append(keys, m.key)
		}
	}
	e.hand = map[string]map[string]handValue{}
	if len(held) > 0 {
		var err error
		if e.hand, err = handValues(ctx, tx, held, keys); err != nil {
			return err
		}
	}
	// A rule series' firing is its firing row, or an alarm the rule holds open
	// on it (firingInForce says why both count).
	// The row's managers come with it (#3633), in the same statement.
	rows, err := tx.Query(ctx, `select t.r::text, t.c::text, t.i, f.rule_id is not null, coalesce(f.upstream_component_ids::text[], '{}')
		from unnest($1::uuid[], $2::uuid[], $3::text[]) as t(r, c, i)
		left join component_event_rule_firing f on f.rule_id = t.r and f.component_id = t.c and f.instance = t.i
		where f.rule_id is not null
		or exists (select 1 from alarm a where a.component_id = t.c and a.cleared_at is null
			and `+ruleAlarmOn("t.r", "t.i")+`)`, rs, cs, is)
	if err != nil {
		return fmt.Errorf("storage: rule firings: %w", err)
	}
	w.firing = make(map[streakWriteKey]firingState, len(series))
	for _, k := range series {
		w.firing[k] = firingState{}
	}
	for rows.Next() {
		var k streakWriteKey
		k.table = streakComponent
		st := firingState{inForce: true}
		if err := rows.Scan(&k.rule, &k.owner, &k.key, &st.row, &st.managers); err != nil {
			rows.Close()
			return err
		}
		w.firing[k] = st
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	srows, err := tx.Query(ctx, `select s.rule_id::text, s.component_id::text, s.instance, s.pending, s.since
		from component_event_rule_state s join unnest($1::uuid[], $2::uuid[], $3::text[]) as t(r, c, i)
			on s.rule_id = t.r and s.component_id = t.c and s.instance = t.i`, rs, cs, is)
	if err != nil {
		return fmt.Errorf("storage: rule streaks: %w", err)
	}
	defer srows.Close()
	w.scanned = make(map[streakWriteKey]rules.Streak, len(series))
	for _, k := range series {
		w.scanned[k] = rules.Streak{}
	}
	for srows.Next() {
		var k streakWriteKey
		k.table = streakComponent
		var pending string
		var st rules.Streak
		if err := srows.Scan(&k.rule, &k.owner, &k.key, &pending, &st.Since); err != nil {
			return err
		}
		st.Pending = rules.Clear
		if pending == "fire" {
			st.Pending = rules.Fire
		}
		w.scanned[k] = st
	}
	return srows.Err()
}

// lockSeriesKeys takes the series locks keys, in key order, in one statement:
// the order every sweep and batch takes them.
func lockSeriesKeys(ctx context.Context, tx pgx.Tx, keys []string) error {
	if _, err := tx.Exec(ctx, `select pg_advisory_xact_lock(hashtextextended(k, 0)) from (select k from unnest($1::text[]) as t(k) order by k) s`, keys); err != nil {
		return fmt.Errorf("storage: lock rule series: %w", err)
	}
	return nil
}

// lockMarkSeries takes the series locks the marks reach, in key order, as
// prepare does, for an evaluation that judges without prepare's reads
// (evaluateOne). The judging takes each again, which a transaction already
// holding it passes.
func (e *ruleEvaluator) lockMarkSeries(ctx context.Context, tx pgx.Tx, marks []seriesMark) error {
	comps := make([]string, 0, len(marks))
	for _, m := range marks {
		comps = append(comps, m.component)
	}
	if err := e.prefetchOwners(ctx, tx, sortedUnique(comps)); err != nil {
		return err
	}
	series := e.seriesOf(marks)
	if len(series) == 0 {
		return nil
	}
	locks := make([]string, len(series))
	for i, k := range series {
		locks[i] = ruleSeriesLockKey(k.rule, k.owner, k.key)
	}
	return lockSeriesKeys(ctx, tx, locks)
}
