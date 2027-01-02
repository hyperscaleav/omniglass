package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/key"
	"github.com/hyperscaleav/omniglass/internal/rules"
)

// The calc rule evaluation loop (#996, epic #525; ADR-0148). A sample write
// marks every enabled calc rule that reads one of its keys pending on the
// sample's owner (calc_pending, in the write's own transaction); the server's
// calc tick drains the marks, one transaction per mark, reduces the rule's
// inputs' current values on the owner, and writes the output back through
// the same sample-write path as a calculated sample, where the event rules
// judge it and downstream calc rules are marked in turn. A rule never marks
// itself (ADR-0069 at runtime: the write knows its producer).
//
// Lock order. A sample write (the ingest's, or the tick's own output write)
// takes the event rule rows reading its keys FOR SHARE (newRuleEvaluator),
// then its marks (insert or update of calc_pending rows, in rule and owner
// order), then the series and health locks its samples' judging takes. An
// ingest batch, which writes several lanes in one transaction, takes every
// lane's rule rows and then every lane's marks before any lane writes
// (LandBatch, lockGroups), so the order holds for the batch as a whole; the
// instance-cap locks a landing takes ahead of all of them (lockInstanceCaps)
// are taken by nothing else, so they add no edge to the order. The
// tick takes a mark first (FOR UPDATE SKIP LOCKED, deleting it), then the
// calc rule's row FOR SHARE SKIP LOCKED, then, in its output write, the
// order above. It takes only a mark of an evaluation key its replica holds
// (#3311, EvaluationHolder): the claim reads the mark's evaluation key in its own
// statement, from the owner's primary membership and component row,
// unlocked, so ownership adds no lock to this order, and the marks a pass
// spends, its fold reads and its due-window marks are all of owners whose
// key it holds. A rule write takes its rule row FOR UPDATE, then the
// rule's marks. Two orders still cross: the tick holds a mark it deleted
// while its output write marks the next rule, and an ingest batch can hold
// that next mark while it waits on the deleted one. Postgres breaks that
// cycle with a deadlock error (40P01), and the ingest retries its whole
// transaction (sampleWriteAttempts), so a batch is never lost to it; a tick
// that loses defers its mark. A retype (UpdateComponent's product change,
// UpdateProduct's type change) enters the same order: the event rules it
// re-judges FOR UPDATE (lockReselect), then its marks, then the series and
// health locks its judging takes (applyReselect). It crosses the tick the
// way an ingest does, and retries whole on the abort (retryDeadlock).
//
// Bindings (#3256). A rule computes on an owner only where a binding reaches
// it, and the bindings it reaches by are read after the locks that hold them
// still. A binding write takes, in order, the names its overriding reduce
// reads (rule_variables.go), its point's rows (a product or standard FOR
// UPDATE; a component, or a system and then its standard, FOR NO KEY UPDATE and
// FOR SHARE), then the rule's row FOR KEY SHARE (readCalcRuleForBinding: it
// queues behind a rule write's FOR UPDATE, never behind a serve's FOR SHARE),
// and only then reads the owners it reaches and the bindings there: the
// order an event rule binding write takes (newRuleEvaluator,
// evaluateSystemRules), so the two kinds' writes on one product queue rather
// than cross. An owner's move off a product or standard holds its own row
// and both points' rows FOR SHARE before it reads the bindings, so it
// serializes with a binding write on either. A serve takes its mark and the
// rule's row FOR SHARE SKIP LOCKED and nothing of the owner's or the
// bindings', so neither a move nor a binding write waits on a held serve
// (TestCalcComponentRetypeWhileServing, TestCalcUnbindWhileServing); it
// reads the bindings reaching the owner when it computes, so one resumed
// after a move or an unbind committed computes nothing there, and its state
// write re-checks that a binding still reaches the owner in the statement
// that writes, its output written only after that row is, so one that read
// the bindings before the move or unbind committed leaves no state and no
// output either (TestCalcUnbindAfterTheServeReadItsBindings).

// calcMarks is a write's owners and the keys each sample on them carried,
// each key as lane:name (a property and a metric may share a name):
// components' samples, which mark component rules and the system rules of
// the systems a component staffs, and systems' own samples, which mark the
// system rules folding the key on that system (#3171).
//
// A component's metric sample also records its series and value (addSeries),
// so a rule is marked only when the value moved (#3358): series is each
// series the write carries, forced the lane:name input keys a landing marks
// whatever the value (a property's sample, a series the batch carries at two
// values).
type calcMarks struct {
	keys    map[string]map[string]bool // component id -> lane:name
	systems map[string]map[string]bool // system id -> lane:name
	series  map[string]*markSeries
}

// markSeries is one component metric series a write carries: the value of its
// samples, which the marking statement compares with the series' newest stored
// one, and the time of its first.
type markSeries struct {
	component, key, instance, source string
	value                            float64
	ts                               time.Time
	mixed                            bool // the write carries it at two values
}

func newCalcMarks() *calcMarks {
	return &calcMarks{keys: map[string]map[string]bool{}, systems: map[string]map[string]bool{},
		series: map[string]*markSeries{}}
}

// addSeries records a component's metric sample for the comparison of its
// value with the series' previous one. Any other sample is add: it marks
// whatever it carries.
func (m *calcMarks) addSeries(ownerKind, ownerID, key, instance, source string, ts time.Time, value float64) {
	m.add(ownerKind, ownerID, rules.LaneMetric, key)
	if ownerKind != rules.OwnerComponent {
		return
	}
	id := strings.Join([]string{ownerID, key, instance, source}, "\x00")
	have, ok := m.series[id]
	switch {
	case !ok:
		m.series[id] = &markSeries{component: ownerID, key: key, instance: instance, source: source, value: value, ts: ts}
	case have.value != value:
		have.mixed = true
	}
}

// add records a sample: a component's, or a system's own. A system's own
// sample feeds only a system rule's fold of the key on it (a system rule's
// plain inputs read its members); a system rule's own output marks no other
// rule but a fold of it, and never itself (the write's exceptRule). Any
// other owner's sample feeds no calc rule.
func (m *calcMarks) add(ownerKind, ownerID string, lane rules.Lane, key string) {
	set := m.keys
	switch ownerKind {
	case rules.OwnerComponent:
	case rules.OwnerSystem:
		set = m.systems
	default:
		return
	}
	if set[ownerID] == nil {
		set[ownerID] = map[string]bool{}
	}
	set[ownerID][string(lane)+":"+key] = true
}

// movedSQL is the CTE that says, for each series a write carries, whether it
// moved: a series with no sample stored, one whose newest stored value
// differs, one whose newest stored sample is older than CalcStaleAfter (the
// rule left it out of its list; this sample brings it back), and any series
// the write forces. Its arguments, from first: the series' component, lane,
// key, instance, source, value, first time and force flag, then the
// staleness bound.
func movedSQL(first int, days string) string {
	n := func(i int) string { return "$" + strconv.Itoa(first+i) }
	return `moved(component_id, lane, key, moved) as (
			select s.c, s.l, s.k, s.force or p.ts is null or p.value is distinct from s.v or p.ts < s.t - ` + n(8) + `::interval
			from unnest(` + n(0) + `::uuid[], ` + n(1) + `::text[], ` + n(2) + `::text[], ` + n(3) + `::text[], ` + n(4) + `::text[], ` + n(5) + `::float8[], ` + n(6) + `::timestamptz[], ` + n(7) + `::bool[])
				as s(c, l, k, i, src, v, t, force)
			left join lateral (select x.ts, x.value from metric_series ms cross join lateral (` + metricNewestSQL("ms.id", days) + `) x
				where s.l = 'metric' and ms.owner_id = s.c and ms.instance = s.i and ms.source = s.src
					and ms.metric_type_id = (select mt.id from metric_type_in_effect() mt where mt.name = s.k)
				order by x.ts desc limit 1) p on true)`
}

// seriesArgs is movedSQL's series arguments for a write's marks: each series
// it carries, and a forced row for each input key a landing marks no matter its
// value (a property's sample, a series the batch carries at two values, a
// system's own).
func (m *calcMarks) seriesArgs() []any {
	var comps, lanes, keys, insts, srcs []string
	var vals []float64
	var tss []time.Time
	var force []bool
	add := func(c, l, k, i, s string, v float64, t time.Time, f bool) {
		comps, lanes, keys, insts, srcs = append(comps, c), append(lanes, l), append(keys, k), append(insts, i), append(srcs, s)
		vals, tss, force = append(vals, v), append(tss, t), append(force, f)
	}
	have := map[string]map[string]bool{}
	for _, s := range slices.SortedFunc(maps.Values(m.series), func(a, b *markSeries) int {
		return strings.Compare(a.component+"\x00"+a.key+"\x00"+a.instance+"\x00"+a.source, b.component+"\x00"+b.key+"\x00"+b.instance+"\x00"+b.source)
	}) {
		add(s.component, "metric", s.key, s.instance, s.source, s.value, s.ts, s.mixed)
		if have[s.component] == nil {
			have[s.component] = map[string]bool{}
		}
		have[s.component]["metric:"+s.key] = true
	}
	for _, comp := range slices.Sorted(maps.Keys(m.keys)) {
		for _, lk := range slices.Sorted(maps.Keys(m.keys[comp])) {
			if lane, key, _ := strings.Cut(lk, ":"); !have[comp][lk] {
				add(comp, lane, key, "", "", 0, time.Time{}, true)
			}
		}
	}
	return []any{comps, lanes, keys, insts, srcs, vals, tss, force}
}

func (m *calcMarks) allKeys() []string {
	set := map[string]bool{}
	for _, owners := range []map[string]map[string]bool{m.keys, m.systems} {
		for _, ks := range owners {
			for k := range ks {
				set[k] = true
			}
		}
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// calcProbeArgs splits lane:name keys into the lanes and names the probe
// binds.
func calcProbeArgs(keys []string) (lanes, names []string) {
	for _, k := range keys {
		lane, name, _ := strings.Cut(k, ":")
		lanes, names = append(lanes, lane), append(names, name)
	}
	return lanes, names
}

// markCalcPending inserts a mark for every enabled component calc rule that
// reads one of the keys a write's samples carried on an owner a binding of it
// reaches (whether it computes there, under its bindings' overrides, is the
// serve's to settle), except the rule that produced the write. One indexed probe finds
// the rules; when none reads the keys the write pays nothing more. A mark
// already present keeps its marked_at (coalescing) but goes through the
// conflict's update, not do nothing: the update locks the row until this
// write commits, so a drain (SKIP LOCKED) cannot serve it from the values
// before this write and drop the change. Its guard is false (the update
// would change nothing), and Postgres locks a conflicting row before it
// judges the guard, so the lock holds and no tuple is written (#1928). The
// marks are inserted in (rule, owner) order. A landing batch
// that already marked these samples for every lane (lockGroups) holds the
// marks' rows for the rest of its transaction, so a lane's mark is skipped
// rather than probed and upserted again (#1928).
func (p *PG) markCalcPending(ctx context.Context, tx pgx.Tx, marks *calcMarks, exceptRule string) error {
	keys := marks.allKeys()
	if len(keys) == 0 {
		return nil
	}
	if b, ok := tx.(*batchTx); ok && b.heldMarks(marks, exceptRule) {
		return nil
	}
	lanes, names := calcProbeArgs(keys)
	var systemRules []string
	type candidate struct {
		id             string
		inputs, exempt map[string]bool
	}
	var found []candidate
	rows, err := tx.Query(ctx, calcProbeSQL, lanes, names, exceptRule)
	if err != nil {
		return fmt.Errorf("storage: find calc rules to mark: %w", err)
	}
	for rows.Next() {
		var c candidate
		var kind string
		var ins, exempt []string
		if err := rows.Scan(&kind, &c.id, &ins, &exempt); err != nil {
			rows.Close()
			return fmt.Errorf("storage: find calc rules to mark: %w", err)
		}
		if kind == rules.OwnerSystem {
			systemRules = append(systemRules, c.id)
			continue
		}
		c.inputs = map[string]bool{}
		for _, in := range ins {
			c.inputs[in] = true
		}
		c.exempt = map[string]bool{}
		for _, in := range exempt {
			c.exempt[in] = true
		}
		found = append(found, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if len(systemRules) > 0 {
		if err := p.markSystemRulesBySamples(ctx, tx, systemRules, marks); err != nil {
			return err
		}
	}
	if len(found) == 0 {
		return nil
	}
	owners := make([]string, 0, len(marks.keys))
	for id := range marks.keys {
		owners = append(owners, id)
	}
	slices.Sort(owners)
	var ruleIDs, compIDs, laneKeys []string
	var always []bool
	for _, c := range found {
		for _, owner := range owners {
			for k := range marks.keys[owner] {
				if c.inputs[k] {
					ruleIDs, compIDs, laneKeys, always = append(ruleIDs, c.id), append(compIDs, owner), append(laneKeys, k), append(always, c.exempt[k])
				}
			}
		}
	}
	if len(ruleIDs) == 0 {
		return nil
	}
	// A rule is marked on an owner when a sample of one of its inputs moved
	// (movedSQL), or when the input reads time as well as the value. One
	// statement however many series the write carries (#3358).
	days, err := p.metricLaneOf(ctx, tx)
	if err != nil {
		return err
	}
	_, keyVal := componentCalc.markKey("m.c")
	args := append([]any{ruleIDs, compIDs, laneKeys, always}, marks.seriesArgs()...)
	args = append(args, CalcStaleAfter, calcMarkRecheck)
	if _, err := tx.Exec(ctx, `with `+movedSQL(5, days)+`
		insert into component_calc_rule_pending (rule_id, component_id, eval_key)
		select m.r, m.c`+keyVal+` from (
			select distinct x.r, x.c from unnest($1::uuid[], $2::uuid[], $3::text[], $4::bool[]) as x(r, c, lk, always)
			where x.always or exists (select 1 from moved d where d.component_id = x.c and d.lane || ':' || d.key = x.lk and d.moved)
				or not exists (select 1 from component_calc_rule_state st where st.rule_id = x.r and st.component_id = x.c and st.computed_at > now() - $14::interval)) m
		join component o on o.id = m.c
		where `+componentCalc.boundSQL("m.r", "o")+` order by m.r, m.c
		on conflict on constraint component_calc_rule_pending_key do update set marked_at = component_calc_rule_pending.marked_at where false`,
		args...); err != nil {
		return fmt.Errorf("storage: mark calc rules pending: %w", err)
	}
	return nil
}

// CalcStaleAfter is the staleness bound on an input's list: an instance
// whose value was last seen longer ago (propertySeenSQL, metricSeenSQL) is left out (a collector
// that stopped reporting it should not hold the result), and is named in the
// rule's state as stale.
const CalcStaleAfter = time.Hour

// calcMarkRecheck is how long a rule may go without computing on an owner
// before a landing marks it again though the value did not change (#3358):
// a steady owner is computed again about this often, after its remembered
// fingerprint has expired (calcPrintTTL), so a metric output the skip would
// leave stale is rewritten at calcOutputRefresh and a rule's state does not
// outlive a change nothing marked.
//
// It is also how far a running rule's computed_at may lag, which is what says
// its steady output is still worked out (calcWorkedOutSQL, #4268), so it is
// under half of CalcStaleAfter: an input read every C lands the rule's next
// computation within calcMarkRecheck + C, or within C when C is the longer.
// A rule that reads another calc rule's output is not left to landings: a
// steady output lands nothing, so the reader comes due by the clock this long
// after it last computed (window_due_at), whatever its input's own pace.
const calcMarkRecheck = 25 * time.Minute

// calcStaleRecheck is calcMarkRecheck for a reader that left something out as
// stale: the rule it reads may come back at the value it held, which lands
// nothing either, so the reader looks again sooner.
const calcStaleRecheck = 5 * time.Minute

// calcWorkedOutSQL is when a tier's rule last worked out the value it holds on
// an owner (SQL expressions for the two ids): its last computation's time, NULL
// when that gave no value (an error, a missing input) or the rule has no state
// there (deleted, turned off, unbound) or writes another key now (typeID is the
// lane's type the value is of). An output is stored only when it moves, so
// this, not the row's ts, says whether it still stands (#4268).
//
// A rule reading nothing but folds over closed spans (previous month) is due
// again only when the span rolls over, so its value stands until then, however
// long ago it was computed; from then it has the same hour as any other to be
// worked out again.
func calcWorkedOutSQL(t calcTier, lane rules.Lane, rule, typeID, owner string) string {
	return `(select case when st.window_due_at is not null and not exists (select 1 from ` + t.input + ` fi where fi.rule_id = st.rule_id and fi.fold is null)
			then least(now(), st.window_due_at) else st.computed_at end from ` + t.state + ` st join ` + t.rule + ` wr on wr.id = st.rule_id and wr.` + calcOutputCol(lane) + ` = ` + typeID + `
		where st.rule_id = ` + rule + ` and st.` + t.ownerCol + ` = ` + owner + `
		and st.value is not null and st.error = '' and st.missing = '[]'::jsonb)`
}

// calcOutputCol is the rule column that names the type an output is of.
func calcOutputCol(lane rules.Lane) string {
	if lane == rules.LaneMetric {
		return "output_metric_type_id"
	}
	return "output_property_type_id"
}

// propertySeenSQL is when the value of the property row aliased alias, on a
// tier's owner, was last seen: observed for a collected one (its stamp),
// worked out for a calc rule's, and never before the row's own ts. A property
// is stored only when it changes, so ts alone is when it last changed.
func propertySeenSQL(t calcTier, alias, owner string) string {
	// A value set by hand stands until it is cleared, so it is never stale.
	return `greatest(` + alias + `.ts, case when ` + alias + `.provenance = 'declared' then now() when ` + alias + `.provenance = 'observed' then ` + observedStampSQL(alias, owner) + `
		else ` + calcWorkedOutSQL(t, rules.LaneProperty, alias+".source_rule_id", alias+".property_type_id", owner) + ` end)`
}

// metricSeenSQL is propertySeenSQL for a metric series' newest sample, n of the
// series s: every reading is stored, so only a calc rule's output, stored when
// it moves, is seen later than its ts.
func metricSeenSQL(t calcTier) string {
	return `greatest(n.ts, ` + calcWorkedOutSQL(t, rules.LaneMetric, "n.source_rule_id", "s.metric_type_id", "s.owner_id") + `)`
}

// calcRetryBackoff is how far a mark whose computation failed (a database
// fault) is pushed back, so one bad mark cannot hold the head of the queue.
const calcRetryBackoff = 30 * time.Second

// CalcDrain is one drain pass: the marks it served, the marks it deferred
// after a failure, and the depth after it of the queue it serves (the marks
// of the evaluation keys its replica holds).
type CalcDrain struct {
	Served   int
	Deferred int
	Depth    int
	// Folds is what the pass's fold computations cost (#3103).
	Folds FoldCost
}

// DrainCalcPending serves up to limit due marks, oldest first, each in its
// own transaction. It serves only the marks of evaluation keys this replica
// holds (#3311), so no replica claims another's; a mark is taken FOR UPDATE
// SKIP LOCKED, so this replica's workers draining at once never serve one
// mark twice, and deleted in the
// transaction that computes it, so a crash before the commit leaves it for
// the next drain. A mark whose rule a rule write holds is passed over for
// this pass; a mark whose computation fails is recorded in the rule's state
// and pushed back by calcRetryBackoff, and the pass goes on.
//
// Whatever ends the pass (its deadline included), it reports what its folds
// cost so far: a pass cut short is when the figure matters most.
func (p *PG) DrainCalcPending(ctx context.Context, limit int) (CalcDrain, error) {
	return p.drainCalcHeld(ctx, limit, p.heldNow, func(ctx context.Context, holding heldKeys) (int, int, error) {
		return p.serveMarksSerially(ctx, holding, limit)
	})
}

// drainCalcHeld is a drain pass with its held keys and its serving given: it
// marks up to windows due windows of the keys held, then serves, reporting how
// many marks it served and deferred. DrainCalcPending serves up to a count of
// marks one a transaction, in order; the pipeline serves in batches until
// none is due or its time budget is spent (#3419), with the held keys
// filtered in Go (#3340). The depth it reports with a Go filter is the whole
// queue's, which only SQL could split by holder.
func (p *PG) drainCalcHeld(ctx context.Context, windows int, held func() heldKeys, serve func(context.Context, heldKeys) (int, int, error)) (d CalcDrain, err error) {
	// The folds' marks move first, so the pass keeps the hour that just
	// closed (#3103). A drain that times out on a long insert is not the
	// pass's failure: the hour stays unkept, read whole, until a later tick
	// moves the mark, no sooner than foldMarkBackoff on.
	if err := p.advanceFoldMarks(ctx); err != nil {
		if ctx.Err() != nil {
			return d, err
		}
		slog.Warn("the calc folds' hour mark did not move; the hours since read whole until it does", "facility", "rules",
			"retry_in", foldMarkBackoff.String(), "error", err.Error())
	}
	ctx, stats := withFoldStats(ctx)
	defer func() { d.Folds = stats.cost() }()
	// The evaluation keys this replica holds, read once for the pass (#3311): the
	// pass marks, claims and computes only theirs.
	holding := held()
	if err := p.markCalcWindowsDue(ctx, holding, windows); err != nil {
		return d, err
	}
	if d.Served, d.Deferred, err = serve(ctx, holding); err != nil {
		return d, err
	}
	// The outputs the pass wrote are evaluated by the event rules like any
	// other sample, off the drain's transactions: a gateway nobody drives
	// evaluates them here, the server's tick on the kick the outputs' wakes sent.
	if d.Served > 0 && ingestEventsOf(ctx) == eventsDue {
		p.settleEvents(ctx)
	}
	// The depth of the marks this replica may serve: those of the keys it
	// holds (#3311), the whole queue while it holds every key.
	depthC, depthArgs := holding.where(pendingKeySQL(componentCalc, componentCalc.pending), 1)
	depthS, _ := holding.where(pendingKeySQL(systemCalc, systemCalc.pending), 1)
	if depthC != "" {
		depthC, depthS = " where true"+depthC, " where true"+depthS
	}
	if err := p.pool.QueryRow(ctx, `select (select count(*) from component_calc_rule_pending`+depthC+`) + (select count(*) from system_calc_rule_pending`+depthS+`)`, depthArgs...).Scan(&d.Depth); err != nil {
		return d, fmt.Errorf("storage: calc pending depth: %w", err)
	}
	return d, nil
}

// serveMarksSerially serves up to limit due marks of holding, one transaction
// each, oldest first (serveCalcMark), passing over the marks of a rule a
// rule write holds.
func (p *PG) serveMarksSerially(ctx context.Context, holding heldKeys, limit int) (served, deferred int, err error) {
	held := []string{}
	for served+deferred < limit {
		res, err := p.serveCalcMark(ctx, holding, held)
		if err != nil {
			return served, deferred, err
		}
		switch res.outcome {
		case markNone:
			return served, deferred, nil
		case markHeld:
			held = append(held, res.ruleID)
		case markServed:
			served++
		case markDeferred:
			deferred++
		}
	}
	return served, deferred, nil
}

// markCalcWindowsDue marks, for the pass, up to limit owners whose windowed
// rule's oldest sample has left its window since the rule last computed there,
// or whose fold is due (calc_rule_state.window_due_at, set by that
// computation), so a window that ages out with no new sample still recomputes
// (#1142). Owners are components and systems alike: a system's fold of its
// own series rolls over as a component's does (#3171). Each mark is its own
// statement, so it holds no other mark while it waits on one a serve holds.
// It takes the rule's row FOR SHARE SKIP LOCKED, as a serve does: a rule a
// write holds FOR UPDATE (whose reset re-marks its owners anyway, or whose
// delete takes its state with it) is passed over rather than waited on,
// since the mark's foreign key check would otherwise wait on the write while
// the write's reset waits on the mark. A due time stays set until the
// recompute replaces it, so a mark passed over or lost to a crash is made
// again on the next tick.
func (p *PG) markCalcWindowsDue(ctx context.Context, holding heldKeys, limit int) error {
	for _, t := range calcTiers {
		if err := p.markTierWindowsDue(ctx, t, holding, limit); err != nil {
			return err
		}
	}
	return nil
}

// markTierWindowsDue is markCalcWindowsDue over one tier.
func (p *PG) markTierWindowsDue(ctx context.Context, t calcTier, holding heldKeys, limit int) error {
	mine, args := holding.where(calcEvalKeySQL(t, t.state), 2)
	rows, err := p.pool.Query(ctx, `select rule_id::text, coalesce(component_id, system_id)::text from `+t.state+`
		where window_due_at <= now() and computed_at < window_due_at and (component_id is not null or system_id is not null)
			and not `+waitsSQL(t.state+"."+t.ownerCol)+mine+`
		order by window_due_at, rule_id limit $1`, append([]any{limit}, args...)...)
	if err != nil {
		return fmt.Errorf("storage: find due calc windows: %w", err)
	}
	type due struct {
		rule  string
		owner calcOwner
	}
	var found []due
	for rows.Next() {
		x := due{owner: calcOwner{kind: t.kind}}
		if err := rows.Scan(&x.rule, &x.owner.id); err != nil {
			rows.Close()
			return fmt.Errorf("storage: find due calc windows: %w", err)
		}
		if holding.kept(t.kind, x.owner.id) {
			found = append(found, x)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, x := range found {
		keyCol, keyVal := t.markKey("$2::uuid")
		if _, err := p.pool.Exec(ctx, `insert into `+t.pending+` (rule_id, `+x.owner.col()+keyCol+`)
			select r.id, $2::uuid`+keyVal+` from `+t.rule+` r where r.id = $1::uuid and r.enabled for share skip locked
			on conflict on constraint `+t.pending+`_key do update set marked_at = `+t.pending+`.marked_at`, x.rule, x.owner.id); err != nil {
			return fmt.Errorf("storage: mark a due calc window: %w", err)
		}
	}
	return nil
}

type markOutcome int

const (
	markNone markOutcome = iota
	markHeld
	markServed
	markDeferred
)

type markResult struct {
	outcome markOutcome
	ruleID  string
}

// serveCalcMark serves the oldest due mark it can lock whose rule is not in
// held, from the tier whose oldest due mark is older (the other when that
// tier has none it can take).
func (p *PG) serveCalcMark(ctx context.Context, holding heldKeys, held []string) (markResult, error) {
	var heads [2]*time.Time
	mineC, args := holding.where(pendingKeySQL(componentCalc, componentCalc.pending), 2)
	mineS, _ := holding.where(pendingKeySQL(systemCalc, systemCalc.pending), 2)
	if err := p.pool.QueryRow(ctx, `select (select min(marked_at) from component_calc_rule_pending where marked_at <= now() and not (rule_id = any($1::uuid[]))`+mineC+`),
		(select min(marked_at) from system_calc_rule_pending where marked_at <= now() and not (rule_id = any($1::uuid[]))`+mineS+`)`, append([]any{held}, args...)...).
		Scan(&heads[0], &heads[1]); err != nil {
		return markResult{}, fmt.Errorf("storage: calc mark heads: %w", err)
	}
	order := []calcTier{componentCalc, systemCalc}
	if heads[0] == nil || (heads[1] != nil && heads[1].Before(*heads[0])) {
		order = []calcTier{systemCalc, componentCalc}
	}
	for _, t := range order {
		res, err := p.serveTierMark(ctx, t, holding, held)
		if err != nil || res.outcome != markNone {
			return res, err
		}
	}
	return markResult{outcome: markNone}, nil
}

// serveTierMark is serveCalcMark over one tier.
func (p *PG) serveTierMark(ctx context.Context, t calcTier, holding heldKeys, held []string) (markResult, error) {
	kind := EvalComponentCalc
	if t.kind == systemCalc.kind {
		kind = EvalSystemCalc
	}
	ctx, done := beginEval(ctx, kind)
	defer done()
	// READ COMMITTED (trendTxOptions), whatever the operator's default: a
	// calc output is a metric insert, which takes the trend lock shared and
	// can land in a day the block fold or a late merge is working on, and
	// what it reads after that lock must be what committed before the lock
	// was granted, as on every other metric write.
	tx, err := p.pool.BeginTx(ctx, trendTxOptions)
	if err != nil {
		return markResult{}, fmt.Errorf("storage: begin calc mark: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var ruleID string
	owner := calcOwner{kind: t.kind}
	// Only a mark of an evaluation key this replica holds (#3311): another
	// replica's marks are never locked here, so the SKIP LOCKED below is
	// contention among this replica's own workers alone.
	sql, args := markClaimSQL(t, holding, held)
	err = tx.QueryRow(ctx, sql, args...).Scan(&ruleID, &owner.id)
	if errors.Is(err, pgx.ErrNoRows) {
		return markResult{outcome: markNone}, nil
	}
	if err != nil {
		return markResult{}, fmt.Errorf("storage: take a calc mark: %w", err)
	}
	// A mark whose carried key a move left behind is re-keyed and released
	// (dropStaleKeyed), then the claim is made again: the mark is no longer
	// this replica's, so it does not come back.
	if kept, _, err := dropStaleKeyed(ctx, tx, t, holding, []calcClaim{{rule: ruleID, owner: owner.id}}); err != nil {
		return markResult{}, err
	} else if len(kept) == 0 {
		if err := tx.Commit(ctx); err != nil {
			return markResult{}, fmt.Errorf("storage: commit a re-keyed calc mark: %w", err)
		}
		return p.serveTierMark(ctx, t, holding, held)
	}
	// The rule's row FOR SHARE, SKIP LOCKED: a rule write holding it FOR
	// UPDATE (and about to reset this rule's marks) is not waited on while
	// this mark is held; the rule's marks are passed over for this pass.
	r, err := readCalcRuleSQL(ctx, tx, calcRuleSelect(t)+` where c.id::text = $1 for share of c skip locked`, ruleID)
	if errors.Is(err, ErrCalcRuleNotFound) {
		return markResult{outcome: markHeld, ruleID: ruleID}, nil
	}
	if err != nil {
		return markResult{}, err
	}
	if _, err := tx.Exec(ctx, `delete from `+t.pending+` where rule_id = $1::uuid
		and `+owner.col()+` = $2::uuid`, ruleID, owner.id); err != nil {
		return markResult{}, fmt.Errorf("storage: clear a calc mark: %w", err)
	}
	evalRuleCounted(ctx, ruleID)
	if err := p.computeServed(ctx, tx, r, owner); err != nil {
		_ = tx.Rollback(ctx)
		if derr := p.deferCalcMark(ctx, r, owner, err); derr != nil {
			return markResult{}, derr
		}
		return markResult{outcome: markDeferred, ruleID: ruleID}, nil
	}
	if err := tx.Commit(ctx); err != nil {
		if derr := p.deferCalcMark(ctx, r, owner, err); derr != nil {
			return markResult{}, derr
		}
		return markResult{outcome: markDeferred, ruleID: ruleID}, nil
	}
	return markResult{outcome: markServed, ruleID: ruleID}, nil
}

// markClaimSQL is the claim of one due mark of a tier's pending table, the
// oldest whose rule is not in held and whose evaluation key this replica holds,
// locked SKIP LOCKED, with its arguments. On the component tier the key is
// the mark's own indexed column (#3322): a peer's marks at the head of the
// queue are not visited.
func markClaimSQL(t calcTier, holding heldKeys, held []string) (string, []any) {
	mine, args := holding.where(pendingKeySQL(t, t.pending), 2)
	return `select rule_id::text, coalesce(component_id, system_id)::text from ` + t.pending + `
		where marked_at <= now() and not (rule_id = any($1::uuid[]))` + mine + `
		order by marked_at, rule_id for update skip locked limit 1`, append([]any{held}, args...)
}

// calcEvalKeySQL is the evaluation key (evalKeySQL) of a row of a calc tier's
// table with the owner arc (its pending marks or its state), named by table.
// The tier says what the owner is: its tables carry no owner kind (#3329).
func calcEvalKeySQL(t calcTier, table string) string {
	return evalKeySQL("'"+t.kind+"'", table+".component_id", table+".system_id", "null::uuid")
}

// calcOwner is the owner a mark, a computation or a state row is about: a
// component or a system, by id.
type calcOwner struct {
	kind, id string
}

// col is the owner's arc column on calc_pending, calc_rule_state and the
// sample tables.
func (o calcOwner) col() string {
	if o.kind == rules.OwnerSystem {
		return "system_id"
	}
	return "component_id"
}

// computeServed runs the test hook, then computes an enabled rule on the
// owner its mark names, as the bindings reaching the owner make the rule
// there (effectiveCalc), read now, under the locks the serve holds. When no
// binding reaches the owner any more, or an override turned the rule off
// there, the rule's work there goes (its kept fold hours, then its state) and
// nothing is computed.
func (p *PG) computeServed(ctx context.Context, tx pgx.Tx, r CalcRule, owner calcOwner) error {
	if p.calcHook != nil {
		if err := p.calcHook("taken"); err != nil {
			return err
		}
	}
	if !r.Enabled || owner.kind != r.OwnerKind {
		return nil
	}
	levels, err := calcLevelsOn(ctx, tx, r, owner.id)
	if err != nil {
		return err
	}
	if p.calcHook != nil {
		if err := p.calcHook("levels"); err != nil {
			return err
		}
	}
	e, on := effectiveCalc(r, levels)
	if !on {
		return dropCalcWorkOn(ctx, tx, r.OwnerKind, owner.id, r.ID)
	}
	return p.computeCalc(ctx, tx, e, owner)
}

// dropCalcWorkOn drops rules' kept fold hours and state on one owner, in the
// order a serve writes them (hours, then state): the rules no longer compute
// there.
func dropCalcWorkOn(ctx context.Context, tx pgx.Tx, kind, ownerID string, ruleIDs ...string) error {
	t := calcTierOf(kind)
	if _, err := tx.Exec(ctx, `delete from `+t.foldHour+` where `+t.ownerCol+` = $1::uuid and rule_id = any($2::uuid[])`, ownerID, ruleIDs); err != nil {
		return fmt.Errorf("storage: drop unbound calc fold hours: %w", err)
	}
	if _, err := tx.Exec(ctx, `delete from `+t.state+` where `+t.ownerCol+` = $1::uuid and rule_id = any($2::uuid[])`, ownerID, ruleIDs); err != nil {
		return fmt.Errorf("storage: drop unbound calc state: %w", err)
	}
	return nil
}

// deferCalcMark records a failed computation in the rule's state and puts
// its mark back, due after calcRetryBackoff, in a transaction of its own
// (the failed one is rolled back, its mark with it).
func (p *PG) deferCalcMark(ctx context.Context, r CalcRule, owner calcOwner, cause error) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin defer calc mark: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	t := calcTierOf(r.OwnerKind)
	keyCol, keyVal := t.markKey("$2::uuid")
	if _, err := tx.Exec(ctx, `insert into `+t.pending+` (rule_id, `+owner.col()+`, marked_at`+keyCol+`)
		select $1::uuid, $2::uuid, now() + make_interval(secs => $3)`+keyVal+`
		where exists (select 1 from `+t.rule+` where id = $1::uuid)
		on conflict on constraint `+t.pending+`_key do update set marked_at = greatest(`+t.pending+`.marked_at, excluded.marked_at)`,
		r.ID, owner.id, calcRetryBackoff.Seconds()); err != nil {
		return fmt.Errorf("storage: defer calc mark: %w", err)
	}
	if _, err := recordCalcState(ctx, tx, r, owner, calcOutcome{err: cause.Error()}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// calcOutcome is one computation's result on an owner, for its state row.
type calcOutcome struct {
	value   any
	missing []string
	stale   []staleInstance
	skipped []skippedMember
	// over is whether the output can't be worked out without an input whose value
	// was removed (#4369), so the last one worked out is over.
	over bool
	// removed names the inputs with no value because it was removed, what the next
	// computation tells a new gap by (calcBefore). Nil when it did not get that far.
	removed []string
	// fedBy is the components that gave each input of a system's rule its value, by
	// input name; one with none keeps those it had. Nil when it did not get that far.
	fedBy map[string][]string
	// noMembers is a system with no slot-bound member.
	noMembers bool
	err       string
	// windowDue is when the soonest windowed input's oldest sample leaves its
	// window, or a fold input is next due (foldDue); nil when no windowed
	// input held a sample and the rule reads no fold.
	windowDue *time.Time
	// recheck is how long after this computation the rule runs again whatever
	// lands, for one that reads another calc rule's output; 0 for any other. It
	// is added to the database's clock, the one that says when a row is due.
	recheck time.Duration
	// span is the first fold input's span (in input order): its window's
	// resolved span and the part recorded data covers; nil when the rule
	// reads no fold.
	span *calcFoldSpan
	// capturedAt is the newest input sample's time the reduce read (#3363);
	// zero when it read none.
	capturedAt time.Time
	// inputsPrint is a hash of each input series' newest sample time the
	// reduce read (inputTimes.print); empty when it read none.
	inputsPrint string
}

// inputTimes collects the input sample times a reduce reads (#3363): the
// readers observe each row they take, by the series it is of, and the reduce
// records the newest as the state row's inputs_captured_at and a print of
// each series' newest as its inputs_print, so a late, older sample on one
// input still reads as a change.
type inputTimes struct {
	newest time.Time
	series map[string]time.Time
}

type inputTimesKey struct{}

func (t *inputTimes) observe(series string, ts time.Time) {
	if t == nil {
		return
	}
	if ts.After(t.newest) {
		t.newest = ts
	}
	if t.series == nil {
		t.series = map[string]time.Time{}
	}
	if have, ok := t.series[series]; !ok || ts.After(have) {
		t.series[series] = ts
	}
}

// print is a hash of each series' newest time, "" when none was observed.
func (t *inputTimes) print() string {
	if len(t.series) == 0 {
		return ""
	}
	ids := make([]string, 0, len(t.series))
	for id := range t.series {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	var b strings.Builder
	for _, id := range ids {
		fmt.Fprintf(&b, "%s=%d;", id, t.series[id].UnixNano())
	}
	return ownerPrint(b.String())
}

// observeInput notes a row a reduce read: series names the input and the
// series it is of (the input, the owner or member, the instance), ts its time.
func observeInput(ctx context.Context, series string, ts time.Time) {
	if t, ok := ctx.Value(inputTimesKey{}).(*inputTimes); ok {
		t.observe(series, ts)
	}
}

// staleInstance is an instance an input's list left out as stale: the component
// it is on (by id; its name resolves at read time, under the reader's
// scope), the key and the instance.
type staleInstance struct {
	Component string `json:"component"`
	Key       string `json:"key"`
	Instance  string `json:"instance"`
}

// skippedMember is a system's member that held no value of an input, by the
// member's id (its name resolves at read time, under the reader's scope).
type skippedMember struct {
	Key       string `json:"key"`
	Component string `json:"component"`
}

// fedByJSON is a state row's fed_by, null when the computation does not say.
func fedByJSON(fed map[string][]string) *string {
	if fed == nil {
		return nil
	}
	b, _ := json.Marshal(fed) // strings always marshal
	return new(string(b))
}

// computeCalc reduces a rule's inputs on one owner and, when the result
// differs from the output's current value, writes it as a calculated sample
// on the owner's aggregate instance. Every outcome (a value, the inputs that
// had none, the instances skipped as stale, the members skipped, an error)
// is recorded in calc_rule_state; only a database fault is returned.
func (p *PG) computeCalc(ctx context.Context, tx pgx.Tx, r CalcRule, owner calcOwner) error {
	out, err := p.reduceCalc(ctx, tx, r, owner)
	if err != nil {
		return err
	}
	// The state first, written only where a binding still reaches the owner
	// (recordCalcState): a serve that read its bindings before an unbind or a
	// move committed writes nothing, its output included, on an owner the
	// write settled.
	reached, err := recordCalcState(ctx, tx, r, owner, out)
	if err != nil || !reached {
		return err
	}
	if out.over {
		days, err := p.metricLane(ctx, tx)
		if err != nil {
			return err
		}
		return p.endCalcValues(ctx, tx, r, []string{owner.id}, days)
	}
	if out.value != nil && out.err == "" && len(out.missing) == 0 {
		err := p.writeCalcOutput(ctx, tx, r, owner, out.value)
		var refused *calcOutputRefusal
		if errors.As(err, &refused) {
			// A rule outcome: nothing was written, and a retry cannot succeed.
			out.value, out.err = nil, refused.Error()
			_, err = recordCalcState(ctx, tx, r, owner, out)
			return err
		}
		return err
	}
	return nil
}

// calcMember is a component an input is read from: the owner itself for a
// component rule, each slot-bound member for a system rule.
type calcMember struct {
	id, name string
}

// calcPlan is a rule's reduce ready to run: its inputs typed from the
// catalogs and its program, read and compiled once per computation (or
// once per preview), and the metric lane's days its metric inputs are read
// through the series read by (metricLane), and the trend tier's days a
// metric fold reads hourly trends back to (retention.trend_days).
type calcPlan struct {
	typed     []rules.TypedInput
	prog      *rules.CalcProgram
	days      string
	trendDays int
	// keep is whether the computation keeps its folds' closed hour partials
	// (#3103): the calc tick's, never a preview's, whose rule may be an
	// unsaved edit of the stored one.
	keep bool
}

// calcPlan types a rule's inputs and compiles its reduce; a non-empty fault
// is a rule that cannot reduce (an input key gone, a reduce that no longer
// compiles), recorded rather than returned.
func (p *PG) calcPlan(ctx context.Context, tx pgx.Tx, r CalcRule) (calcPlan, string, error) {
	typed := typedInputs(r)
	var prog *rules.CalcProgram
	var err error
	if r.candidate {
		// A preview's candidate has no id or version to cache under.
		prog, err = rules.CompileCalc(r.OwnerKind, typed, r.Reduce, r.outputType)
	} else {
		prog, err = p.calcs.program(r, typed, r.outputType)
	}
	if err != nil {
		return calcPlan{}, err.Error(), nil
	}
	set, err := p.platformSettings(ctx, tx)
	if err != nil {
		return calcPlan{}, "", err
	}
	return calcPlan{typed: typed, prog: prog, days: strconv.Itoa(set.Retention.MetricDays), trendDays: set.Retention.TrendDays}, "", nil
}

func (p *PG) reduceCalc(ctx context.Context, tx pgx.Tx, r CalcRule, owner calcOwner) (calcOutcome, error) {
	plan, fault, err := p.calcPlan(ctx, tx, r)
	if err != nil {
		return calcOutcome{}, err
	}
	if fault != "" {
		return calcOutcome{err: fault}, nil
	}
	plan.keep = true
	return p.reduceWith(ctx, tx, r, owner, plan)
}

// reduceWith reads a rule's inputs on one owner and reduces them by a plan.
func (p *PG) reduceWith(ctx context.Context, tx pgx.Tx, r CalcRule, owner calcOwner, plan calcPlan) (calcOutcome, error) {
	seen := &inputTimes{}
	out, err := p.reduceRead(context.WithValue(ctx, inputTimesKey{}, seen), tx, r, owner, plan)
	out.capturedAt, out.inputsPrint = seen.newest, seen.print()
	return out, err
}

func (p *PG) reduceRead(ctx context.Context, tx pgx.Tx, r CalcRule, owner calcOwner, plan calcPlan) (calcOutcome, error) {
	typed, prog := plan.typed, plan.prog
	var err error
	members := []calcMember{{id: owner.id}}
	if owner.kind == rules.OwnerSystem {
		if members, err = systemMembers(ctx, tx, owner.id); err != nil {
			return calcOutcome{}, err
		}
	}
	var out calcOutcome
	if owner.kind == rules.OwnerSystem && len(members) == 0 && !allFolded(typed) {
		// No member to read: nothing is written, and the last calculated value
		// ends, which the state names unsupported. A rule whose inputs are all
		// folds reads the system itself (#3171) and needs no member.
		out.noMembers = true
		out.missing = inputKeys(r.Inputs)
		// Every component that could give a value left, so the value is over (#4546).
		out.over = true
		return out, nil
	}
	values := make([][]any, len(typed))
	own := make([]any, len(typed))
	read := make([]rules.CalcMember, len(members))
	for j, m := range members {
		read[j] = rules.CalcMember{ID: m.id, Name: m.name, Values: make([][]any, len(typed)), Record: make([]any, len(typed)), Lost: make([]bool, len(typed)), Shorter: make([]bool, len(typed))}
	}
	var askGone goneAsk // what became of the rest, asked only when the reduce fails to run
	removed, err := calcRemoved(ctx, tx, members, typed)
	if err != nil {
		return calcOutcome{}, err
	}
	var before calcBefore
	var asked bool
	stateBefore := func() (err error) {
		if !asked {
			before, err = calcStateBefore(ctx, tx, r, owner)
			asked = true
		}
		return err
	}
	if len(removed) > 0 {
		if err := stateBefore(); err != nil {
			return calcOutcome{}, err
		}
	}
	if owner.kind == rules.OwnerSystem {
		out.fedBy = map[string][]string{}
	}
	wentWithALink := func(i int) bool { // why an input has no value, when it has none
		return slices.ContainsFunc(members, func(m calcMember) bool { return before.explains(removed, m.id, typed[i]) })
	}
	gone := []string{}
	lost := make([]bool, len(typed)) // the inputs with no value that lost it
	waits := false                   // an input has none for another reason
	back := map[string]map[string]map[string]string{}
	none := func(i int, stale, left bool) {
		out.missing = append(out.missing, typed[i].Name())
		lost[i] = !stale && (left || wentWithALink(i))
		waits = waits || !lost[i]
	}
	chained := false // an input is another calc rule's output
	for i, in := range typed {
		if in.Folded() {
			// A fold reads the owner's own series, a component's or a
			// system's (#3171), never a member's. It binds one number.
			var key *foldCacheKey
			if plan.keep && !r.candidate {
				key = &foldCacheKey{rule: r.ID, pos: i}
			}
			fold, err := p.readOwnerFold(ctx, tx, owner, in, plan, key)
			if err != nil {
				var bad *calcValueError
				if !errors.As(err, &bad) {
					return calcOutcome{}, err
				}
				// A refused fold (its window past its tier, a default that
				// resolves past it) stays due on the refresh: what lifts the
				// refusal (retention raised, the owner moved under another
				// default) marks no rule, so the tick must come back to it.
				var due time.Time
				if err := tx.QueryRow(ctx, `select now()`).Scan(&due); err != nil {
					return calcOutcome{}, fmt.Errorf("storage: calc fold clock: %w", err)
				}
				due = due.Add(calcFoldRefresh)
				return calcOutcome{err: err.Error(), windowDue: &due}, nil
			}
			if out.span == nil {
				out.span = &fold.span
			}
			observeInput(ctx, "fold/"+in.Alias, fold.span.CoveredThrough)
			if fold.due != nil && (out.windowDue == nil || fold.due.Before(*out.windowDue)) {
				out.windowDue = fold.due
			}
			if !fold.ok {
				out.missing, waits = append(out.missing, in.Name()), true
				continue
			}
			values[i], own[i] = []any{fold.value}, fold.value
			continue
		}
		if in.Window > 0 {
			// A windowed input is a component rule's (rules.checkWindow): one
			// member, the owner.
			vs, due, err := readCalcWindow(ctx, tx, owner, in, plan.days)
			if err != nil {
				var bad *calcValueError
				if errors.As(err, &bad) {
					return calcOutcome{err: err.Error()}, nil
				}
				return calcOutcome{}, err
			}
			if due != nil && (out.windowDue == nil || due.Before(*out.windowDue)) {
				out.windowDue = due
			}
			values[i] = vs
			if len(vs) == 0 {
				none(i, false, false)
			}
			if plan.keep && len(removed.lost(owner.id, in)) > 0 {
				// The window may still hold what the ended link gave, so whether a
				// value came back is asked of the current one.
				got, err := readCalcInput(context.WithValue(ctx, inputTimesKey{}, nil), tx, owner, in, calcReadLeft, plan.days)
				var bad *calcValueError
				if err != nil && !errors.As(err, &bad) {
					return calcOutcome{}, err
				}
				addValues(back, map[string]map[string]map[string]string{owner.id: {in.KeyID: got.instances}})
				if len(got.instances) == 0 && wentWithALink(i) {
					gone = append(gone, in.Name())
				}
			}
			continue
		}
		stale := false
		var from []string // the members that give it a value, now or when they last said
		for j, m := range members {
			mode := calcReadAll
			if len(removed.lost(m.id, in)) > 0 {
				mode = calcReadLeft
			}
			got, err := readCalcInput(ctx, tx, calcOwner{kind: rules.OwnerComponent, id: m.id}, in, mode, plan.days)
			if err != nil {
				var bad *calcValueError
				if errors.As(err, &bad) {
					return calcOutcome{err: err.Error()}, nil
				}
				return calcOutcome{}, err
			}
			chained = chained || got.writer != ""
			out.stale = append(out.stale, got.stale...)
			stale = stale || len(got.stale) > 0
			if len(got.instances) > 0 {
				addValues(back, map[string]map[string]map[string]string{m.id: {in.KeyID: got.instances}})
			}
			if len(got.values) == 0 && owner.kind == rules.OwnerSystem {
				out.skipped = append(out.skipped, skippedMember{Key: in.Name(), Component: m.id})
			}
			values[i] = append(values[i], got.values...)
			if len(got.values) > 0 || len(got.stale) > 0 {
				from = append(from, m.id)
			}
			read[j].Values[i], read[j].Record[i] = got.values, got.own
			_, has := got.instances[in.Instance]
			_, gone := removed[m.id][in.KeyID][in.Instance]
			read[j].Lost[i] = gone && !has
			if len(removed) == 0 {
				continue
			}
			went := removed.lost(m.id, in)
			read[j].Shorter[i] = slices.ContainsFunc(went, func(inst string) bool { _, back := got.instances[inst]; return !back })
			if in.Instance == "" {
				askGone.any(m.id, in.KeyID, append(went, slices.Collect(maps.Keys(got.instances))...))
			} else if !has && !gone {
				askGone.one(m.id, in.KeyID, in.Instance)
			}
		}
		left := false
		if owner.kind == rules.OwnerSystem {
			if len(values[i]) == 0 {
				if err := stateBefore(); err != nil {
					return calcOutcome{}, err
				}
				// With the quiet ones, which a reset state has not seen give it.
				from = append(from, before.fedBy[in.Name()]...)
				slices.Sort(from)
				from = slices.Compact(from)
				if !stale && len(from) > 0 {
					if left, err = feederLeft(ctx, tx, from, members, in, removed); err != nil {
						return calcOutcome{}, err
					}
				}
			}
			if len(from) > 0 {
				out.fedBy[in.Name()] = from
			}
		}
		if len(values[i]) == 0 {
			none(i, stale, left)
			if lost[i] && wentWithALink(i) {
				gone = append(gone, in.Name())
			}
		}
	}
	out.removed = gone
	if plan.keep {
		if err := takeBack(ctx, tx, removed, back); err != nil {
			return calcOutcome{}, err
		}
	}
	if chained {
		out.recheck = calcMarkRecheck
		if len(out.stale) > 0 {
			out.recheck = calcStaleRecheck
		}
	}
	if waits {
		return out, nil
	}
	// The owner's variables (#3256), resolved down its cascade, only for a
	// reduce that reads any.
	var vars map[string]float64
	if prog.ReadsVariables() {
		comp, sys := owner.id, ""
		if owner.kind == rules.OwnerSystem {
			comp, sys = "", owner.id
		}
		if vars, err = ownerVariables(ctx, tx, comp, sys); err != nil {
			return calcOutcome{}, err
		}
	}
	short := partlyLost(typed, read)
	if len(out.missing) > 0 || len(short) > 0 {
		// Worked out again on what is left, when it can be.
		if owner.kind == rules.OwnerComponent {
			read[0].Values = values // with its windows and folds, which are read apart
		}
		var askErr error
		v, known, err := prog.ReduceLeft(own, read, vars, lost, func() (had bool) {
			if len(out.stale) > 0 {
				return true
			}
			had, askErr = hadValues(ctx, tx, askGone)
			return had
		})
		if askErr != nil {
			return calcOutcome{}, askErr
		}
		switch {
		case err != nil:
			out.err = err.Error()
		case known:
			out.value, out.missing = v, nil
		default:
			out.over = true
			if len(out.missing) == 0 {
				out.missing = short
			}
		}
		return out, nil
	}
	var v any
	if owner.kind == rules.OwnerSystem {
		v, err = prog.ReduceSystemVars(own, read, vars)
	} else {
		v, err = prog.ReduceVars(values, vars)
	}
	if err != nil {
		out.err = err.Error()
		return out, nil
	}
	out.value = v
	return out, nil
}

// partlyLost is the inputs some member lost a value of with a link.
func partlyLost(typed []rules.TypedInput, read []rules.CalcMember) []string {
	var out []string
	for i, in := range typed {
		if slices.ContainsFunc(read, func(m rules.CalcMember) bool { return m.Lost[i] || m.Shorter[i] }) {
			out = append(out, in.Name())
		}
	}
	return out
}

// allFolded reports whether every input is a fold: a system rule reading
// only its own series, which needs no member.
func allFolded(typed []rules.TypedInput) bool {
	for _, in := range typed {
		if !in.Folded() {
			return false
		}
	}
	return true
}

// slotOfSystemSQL is the predicate that a system_slot row (alias r) is one
// of a system's slots (alias s): declared on the system, or inherited from
// its standard. The one statement of the fact the health rollup's slot
// resolution (resolveHealthSlots), a system rule's members and its marking
// all read.
func slotOfSystemSQL(r, s string) string {
	return fmt.Sprintf(`((%[1]s.owner_kind = 'standard' and %[1]s.standard_id = %[2]s.standard_id)
		or (%[1]s.owner_kind = 'system' and %[1]s.system_id = %[2]s.id))`, r, s)
}

// systemMembers is a system's slot-bound members: the components assigned
// to one of its slots, the set the health rollup resolves, by id order.
func systemMembers(ctx context.Context, tx pgx.Tx, systemID string) ([]calcMember, error) {
	if ms, ok := calcPrefetchFrom(ctx).systemMembers(systemID); ok {
		return ms, nil
	}
	rows, err := tx.Query(ctx, `select distinct c.id::text, c.name from system s
		join slot_fill ra on ra.system_id = s.id
		join membership_relationship ram on ram.id = ra.membership_relationship_id
		join system_slot r on r.id = ra.slot_id and `+slotOfSystemSQL("r", "s")+`
		join component c on c.id = ram.upstream_component_id
		where s.id = $1::uuid order by 1`, systemID)
	if err != nil {
		return nil, fmt.Errorf("storage: system %s members: %w", systemID, err)
	}
	defer rows.Close()
	var out []calcMember
	for rows.Next() {
		var m calcMember
		if err := rows.Scan(&m.id, &m.name); err != nil {
			return nil, fmt.Errorf("storage: system %s members: %w", systemID, err)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// calcValueError is a stored input value its type cannot read.
type calcValueError struct{ msg string }

func (e *calcValueError) Error() string { return e.msg }

// calcSeries is the table, type column and value text a lane's samples are
// read by.
func calcSeries(lane rules.Lane) (table, typeCol, value string) {
	if lane == rules.LaneMetric {
		return "metric", "metric_type_id", "value::text"
	}
	return "property", "property_type_id", "value #>> '{}'"
}

// readCalcWindow is one key's samples on an owner over a windowed input's
// window (#1142), oldest first, each a rules.CalcSample: observed and
// calculated values only, as readCalcInput reads; the named instances' when
// the window holds one, else the aggregate instance's; the newest
// rules.MaxCalcWindowSamples kept. due is when the oldest kept sample leaves
// the window (nil for an empty window). The series index leads with owner
// and type, then instance, so the read touches every in-window sample of the
// key before it keeps the newest: its cost is the window's volume, bounded by
// rules.MaxCalcWindow. The window is in the samples' own time (ts) against
// the server's now. ts leads the order, not id (#712): the lane is observed
// and calculated, whose ts a caller supplies, so insertion order is not their
// order. days is the metric lane's days (metricLane). An input holding an
// instance reads that instance's samples alone.
func readCalcWindow(ctx context.Context, tx pgx.Tx, owner calcOwner, in rules.TypedInput, days string) (samples []any, due *time.Time, err error) {
	got, cached := calcPrefetchFrom(ctx).window(calcInputKey{owner: owner.id, keyID: in.KeyID, instance: in.Instance, one: in.Instance != ""})
	if !cached {
		read, err := readCalcWindows(ctx, tx, owner.col(), []string{owner.id}, in, days)
		if err != nil {
			return nil, nil, err
		}
		got = read[owner.id]
	}
	named := false
	for _, x := range got {
		named = named || x.instance != ""
	}
	for i := len(got) - 1; i >= 0; i-- {
		x := got[i]
		if named && x.instance == "" {
			continue
		}
		v, err := rules.CalcValue(in.ValueType, x.raw)
		if err != nil {
			return nil, nil, &calcValueError{msg: fmt.Sprintf("input %s: %v", in.Alias, err)}
		}
		if due == nil {
			d := x.ts.Add(time.Duration(in.Window) * time.Second)
			due = &d
		}
		observeInput(ctx, "window/"+in.Alias+"/"+owner.id+"/"+x.instance, x.ts)
		samples = append(samples, rules.CalcSample{Value: v, At: x.ts, Instance: x.instance})
	}
	return samples, due, nil
}

// readCalcWindows is readCalcWindow's read for many owners in one statement
// (#3419): each owner's samples of the key inside the window, newest first,
// the newest rules.MaxCalcWindowSamples kept, exactly as one owner's read
// orders and limits them. col is the owners' column on the property lane.
func readCalcWindows(ctx context.Context, tx pgx.Tx, col string, owners []string, in rules.TypedInput, days string) (map[string][]calcInputRow, error) {
	out := make(map[string][]calcInputRow, len(owners))
	if len(owners) == 0 {
		return out, nil
	}
	table, typeCol, value := calcSeries(in.Lane)
	held := ""
	if in.Instance != "" {
		held = `and instance = $5`
	}
	inner := fmt.Sprintf(`select instance, %[3]s as v, ts, row_number() over (order by ts desc, id desc) as n from %[1]s
		where %[4]s = o.c and %[2]s = $2::uuid and provenance in ('observed', 'calculated') %[5]s
			and ts > now() - make_interval(secs => $3)
		order by ts desc, id desc limit $4`, table, typeCol, value, col, held)
	if in.Lane == rules.LaneMetric {
		// The owner's series of the key, observed and calculated, and their
		// samples inside the window through the series read (ADR-1530), so a
		// window reads the same over a folded day as over its raw rows. One
		// instant's samples order by series, then as the read orders them
		// (metricLineageOrder), never by a raw row's id, which a block
		// does not keep.
		if held != "" {
			held = `and s.instance = $5`
		}
		order := `r.ts desc, s.id desc, ` + metricLineageOrder("r", true)
		inner = `select s.instance, r.value::text as v, r.ts, row_number() over (order by ` + order + `) as n from metric_series s
			cross join lateral (` + metricReadSQL("s.id", "now() - make_interval(secs => $3)", "'infinity'::timestamptz", days) + `) r
			where s.owner_id = o.c and s.metric_type_id = $2::uuid and s.provenance in ('observed', 'calculated') ` + held + `
				and r.ts > now() - make_interval(secs => $3)
			order by ` + order + ` limit $4`
	}
	sql := `select o.c::text, w.instance, w.v, w.ts from unnest($1::uuid[]) with ordinality as o(c, k)
		cross join lateral (` + inner + `) w order by o.k, w.n`
	args := []any{owners, in.KeyID, in.Window, rules.MaxCalcWindowSamples}
	if held != "" {
		args = append(args, in.Instance)
	}
	for _, o := range owners {
		out[o] = nil
	}
	rows, err := tx.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("storage: read calc window %s: %w", in.Key, err)
	}
	defer rows.Close()
	for rows.Next() {
		var o string
		var x calcInputRow
		if err := rows.Scan(&o, &x.instance, &x.raw, &x.ts); err != nil {
			return nil, fmt.Errorf("storage: read calc window %s: %w", in.Key, err)
		}
		out[o] = append(out[o], x)
	}
	return out, rows.Err()
}

// calcReadMode is what readCalcInput reads an input for.
type calcReadMode int

const (
	calcReadAll    calcReadMode = iota // the values an owner has
	calcReadOutput                     // an output's current value, however old
	calcReadLeft                       // what an owner that lost one of them has left
)

// readCalcLeft is readCalcInput's read on the components that lost a value of the key,
// in one statement: it passes over what an endpoint since deleted once read, as
// noteLost did, so that is not taken for the value come back.
func readCalcLeft(ctx context.Context, tx pgx.Tx, owners []string, in rules.TypedInput, days string) (map[string][]calcInputRow, error) {
	out := make(map[string][]calcInputRow, len(owners))
	for _, o := range owners {
		out[o] = nil
	}
	// As in noteLost: it is priced far above what it costs.
	if err := noJIT(ctx, tx); err != nil {
		return nil, err
	}
	args := []any{owners, in.KeyID, transportNames(), nativeKeys()}
	only, instances := "", `with recursive inst(instance) as (
			(select x.instance from property x where x.component_id = o.id and x.property_type_id = $2::uuid order by x.instance limit 1)
			union all
			select (select x.instance from property x where x.component_id = o.id and x.property_type_id = $2::uuid and x.instance > inst.instance
				order by x.instance limit 1) from inst where inst.instance is not null)
		select inst.instance from inst where inst.instance is not null`
	if in.Instance != "" {
		args = append(args, in.Instance)
		only, instances = ` and s.instance = $5`, `select $5::text as instance`
	}
	sql := `select n.owner_id::text, n.instance, n.value #>> '{}', n.ts, ` + propertySeenSQL(componentCalc, "n", "n.owner_id") + `, ` + calcWriterSQL("n") + `
		from (select o.id as owner_id, $2::uuid as property_type_id, i.instance from unnest($1::uuid[]) o(id) cross join lateral (` + instances + `) i) d
		cross join lateral ((select h.* from (` + handSetSQL("component_id", "d.owner_id", "d.property_type_id") + `) h where d.instance = '')
			union all (` + standingRowSQL(rules.OwnerComponent, "", "("+liveRowSQL("$3::text[]", "$4::text[]")+
		" or "+heldByRowSQL("p.component_id", "p.source", "p.instance", "(select k.name from property_type k where k.id = p.property_type_id)")+")") + `) limit 1) n
		order by 1, 2`
	if in.Lane == rules.LaneMetric {
		sql = `select distinct on (s.owner_id, s.instance) s.owner_id::text, s.instance, n.value::text, n.ts, ` + metricSeenSQL(componentCalc) + `, ` + calcMetricWriterSQL + `
			from metric_series s cross join lateral (` + metricNewestSQL("s.id", days) + `) n
			where s.owner_id = any($1::uuid[]) and s.metric_type_id = $2::uuid and s.provenance in ('observed', 'calculated')` + only + `
				and ` + seriesStandsSQL("s", "n.ts") + ` and (` + liveSampleSQL("$3::text[]", "$4::text[]") + `
					or ` + heldByRowSQL("s.owner_id", "s.source", "s.instance", "(select k.name from metric_type k where k.id = s.metric_type_id)") + `)
			order by s.owner_id, s.instance, n.ts desc, n.id desc`
	}
	rows, err := tx.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("storage: read what is left of calc input %s: %w", in.Key, err)
	}
	defer rows.Close()
	for rows.Next() {
		var o string
		var x calcInputRow
		if err := rows.Scan(&o, &x.instance, &x.raw, &x.ts, &x.seen, &x.writer); err != nil {
			return nil, fmt.Errorf("storage: read what is left of calc input %s: %w", in.Key, err)
		}
		out[o] = append(out[o], x)
	}
	return out, rows.Err()
}

// readCalcInput is one key's current values on an owner, each the newest whose
// link still stands (rowStandsSQL and seriesStandsSQL, #4369), held by its key's
// id on its lane. A property's value set by hand on the empty instance is read first
// (ADR-4549), else what was observed or calculated; an intended value is never
// read. It is each instance's newest value, the
// per-instance values only, the aggregate instance ” joining only when the
// key has no other instance on the owner, and an instance whose newest
// sample is older than CalcStaleAfter left out and returned as stale. own is
// the aggregate instance's newest value (nil when there is none, or it is
// stale), the value a system member's record carries. Instances are walked one index probe at
// a time (the series index leads with owner, type and instance). Each newest
// row is by `ts desc, id desc` and must stay so (#712): observed and
// calculated rows carry a caller-supplied ts, and a late-arriving older sample
// must not become current by being written last. Only the declared and intended lanes order
// by insertion (seriesOrderSQL). mode says what for: of an output it reads the
// aggregate instance alone, as own. An input holding an instance (#2905) reads that instance
// alone, its newest value the list's one value (left out as stale like any
// other) and own. days is the metric lane's days (metricLane).
func readCalcInput(ctx context.Context, tx pgx.Tx, owner calcOwner, in rules.TypedInput, mode calcReadMode, days string) (out calcRead, err error) {
	aggregateOnly := mode == calcReadOutput
	table, typeCol, _ := calcSeries(in.Lane)
	col := owner.col()
	one := ""
	switch {
	case aggregateOnly:
		in.Instance = ""
		one = "''"
	case in.Instance != "":
		one = "$3"
	}
	args := []any{owner.id, in.KeyID}
	if one == "$3" {
		args = append(args, in.Instance)
	}
	var sql string
	t := calcTierOf(owner.kind)
	seen, writer := propertySeenSQL(t, "n", "$1::uuid"), calcWriterSQL("n")
	// An input reads a value set by hand first; a rule's own output is what it
	// wrote.
	standing, newest := handFirstSQL, newestHandPropertySQL
	if aggregateOnly {
		standing, newest = newestStandingSQL, newestPropertySQL
	}
	if one == "" {
		sql = fmt.Sprintf(`with recursive inst(instance) as (
				(select instance from %[1]s where %[4]s = $1::uuid and %[2]s = $2::uuid order by instance limit 1)
				union all
				select (select x.instance from %[1]s x where x.%[4]s = $1::uuid and x.%[2]s = $2::uuid and x.instance > inst.instance
					order by x.instance limit 1) from inst where inst.instance is not null)
			select i.instance, n.value #>> '{}', n.ts, %[5]s, %[6]s from inst i cross join lateral (%[3]s) n
			where i.instance is not null`, table, typeCol, standing(owner.kind, newest(col, "$1::uuid", "$2::uuid", "i.instance")), col, seen, writer)
	} else {
		sql = `select n.instance, n.value #>> '{}', n.ts, ` + seen + `, ` + writer + ` from (` + standing(owner.kind, newest(col, "$1::uuid", "$2::uuid", one)) + `) n`
	}
	if in.Lane == rules.LaneMetric {
		// Each instance's newest observed or calculated sample, across the
		// instance's series (one per provenance, source and collecting outpost).
		only := ""
		if one != "" {
			only = `and s.instance = ` + one
		}
		sql = `select x.instance, x.v, x.ts, x.seen, x.writer from (
				select distinct on (s.instance) s.instance, n.value::text as v, n.ts, ` + metricSeenSQL(t) + ` as seen, ` + calcMetricWriterSQL + ` as writer
				from metric_series s cross join lateral (` + metricNewestSQL("s.id", days) + `) n
				where s.owner_id = $1::uuid and s.metric_type_id = $2::uuid and s.provenance in ('observed', 'calculated') ` + only + `
					and ` + seriesStandsSQL("s", "n.ts") + `
				order by s.instance, n.ts desc, n.id desc) x
			order by x.instance`
	}
	got, cached := calcPrefetchFrom(ctx).input(calcInputKey{owner: owner.id, keyID: in.KeyID, instance: in.Instance, one: one != "", left: mode == calcReadLeft})
	if mode == calcReadLeft && !cached {
		left, err := readCalcLeft(ctx, tx, []string{owner.id}, in, days)
		if err != nil {
			return calcRead{}, err
		}
		got, cached = left[owner.id], true
	}
	if !cached {
		rows, err := tx.Query(ctx, sql, args...)
		if err != nil {
			return calcRead{}, fmt.Errorf("storage: read calc input %s: %w", in.Key, err)
		}
		for rows.Next() {
			var x calcInputRow
			if err := rows.Scan(&x.instance, &x.raw, &x.ts, &x.seen, &x.writer); err != nil {
				rows.Close()
				return calcRead{}, fmt.Errorf("storage: read calc input %s: %w", in.Key, err)
			}
			got = append(got, x)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return calcRead{}, err
		}
	}
	if !aggregateOnly {
		out.instances = make(map[string]string, len(got))
		for _, x := range got {
			out.instances[x.instance] = x.raw
			observeInput(ctx, "point/"+in.Alias+"/"+owner.id+"/"+x.instance, x.ts)
		}
	}
	read := func(raw string) (any, error) {
		v, err := rules.CalcValue(in.ValueType, raw)
		if err != nil {
			return nil, &calcValueError{msg: fmt.Sprintf("input %s: %v", in.Alias, err)}
		}
		return v, nil
	}
	cutoff := time.Now().Add(-CalcStaleAfter)
	var named []calcInputRow
	for _, x := range got {
		if x.writer != "" {
			out.writer = x.writer
		}
		if x.instance == in.Instance {
			// A stale value is no more a member's own than it is one of the
			// list. An output's current value (aggregateOnly) is what is
			// stored, however old.
			if aggregateOnly || !x.seen.Before(cutoff) {
				if out.own, err = read(x.raw); err != nil {
					return calcRead{}, err
				}
			}
			if in.Instance == "" {
				continue
			}
		}
		named = append(named, x)
	}
	if aggregateOnly {
		return out, nil
	}
	if len(named) == 0 {
		named = got
	}
	for _, x := range named {
		if x.seen.Before(cutoff) {
			out.stale = append(out.stale, staleInstance{Component: owner.id, Key: in.Key, Instance: x.instance})
			continue
		}
		v, err := read(x.raw)
		if err != nil {
			return calcRead{}, err
		}
		out.values = append(out.values, v)
	}
	return out, nil
}

// currentOutput is a rule's output's current value on an owner (its
// aggregate instance's), nil when it has none or cannot be read, and whether
// this rule wrote it. A value another rule left is not this rule's, however
// equal: the row's rule is what says the value still stands (calcWorkedOutSQL).
func currentOutput(ctx context.Context, tx pgx.Tx, r CalcRule, owner calcOwner, days string) (v any, mine bool, err error) {
	got, err := readCalcInput(ctx, tx, owner, rules.TypedInput{Key: r.OutputKey, KeyID: r.outputID, Lane: r.OutputLane, ValueType: r.outputType}, calcReadOutput, days)
	var bad *calcValueError
	if errors.As(err, &bad) {
		return nil, false, nil
	}
	return got.own, got.writer == r.ID, err
}

// writeCalcOutput writes a rule's output on its owner's aggregate instance
// through the sample-write path, as calculated, unless it equals the
// output's current value and that is the rule's own (so an unchanged result writes no row, on either
// lane, and storage grows only with change). The lane and type are the ones
// the rule holds its output by, never re-resolved by name. A system-owned
// output marks the system due when a rule bound there reads it (#3655).
func (p *PG) writeCalcOutput(ctx context.Context, tx pgx.Tx, r CalcRule, owner calcOwner, v any) error {
	days, err := p.metricLane(ctx, tx)
	if err != nil {
		return err
	}
	current, mine, err := currentOutput(ctx, tx, r, owner, days)
	if err != nil {
		return err
	}
	if current != nil && current == v && mine {
		if r.OutputLane != rules.LaneMetric {
			return nil
		}
		// The metric lane keeps no floor (ADR-1275): a series with no row
		// inside its window reads as no value. An output that holds steady
		// is written again once its newest row is calcOutputRefresh old, so
		// a rule still producing it keeps a value within retention.
		fresh, err := metricOutputFresh(ctx, tx, r, owner, days)
		if err != nil || fresh {
			return err
		}
	}
	if current == nil || current != v {
		evalTransitioned(ctx)
	}
	w := calcWriter(&sampleLineage{ruleID: r.ID, ruleName: r.Name, version: r.Version})
	ts := time.Now().UTC()
	if r.OutputLane == rules.LaneMetric {
		f, ok := v.(float64)
		if !ok {
			return fmt.Errorf("storage: calc rule %s produced %T for metric output %s", r.Name, v, r.OutputKey)
		}
		if err := p.writeMetricSamples(ctx, tx, w, []MetricSampleWrite{{OwnerKind: owner.kind, OwnerID: owner.id, Key: r.OutputKey,
			Value: f, Source: calcSource, TS: ts}}); err != nil {
			return err
		}
	} else {
		if err := checkCalcPropertyValue(ctx, tx, r, v); err != nil {
			return err
		}
		if err := p.writePropertySamples(ctx, tx, w, []PropertySampleWrite{{OwnerKind: owner.kind, OwnerID: owner.id, Key: r.OutputKey,
			Value: rules.FormatCalcValue(v), Source: calcSource, TS: ts}}, false); err != nil {
			return err
		}
	}
	if owner.kind == rules.OwnerSystem {
		return p.markSystemValueReaders(ctx, tx, []string{owner.id}, []string{r.OutputKey})
	}
	return nil
}

// calcRead is one input read on one owner: its list, the aggregate instance's
// own value, the instances left out as stale, and the calc rule that wrote a
// row of it ("" when none did).
type calcRead struct {
	// instances is every instance read, a stale one too.
	instances map[string]string
	values    []any
	own       any
	stale     []staleInstance
	writer    string
}

// calcWriterSQL is the id of the calc rule that wrote a property row, "" for
// any other; calcMetricWriterSQL the same of a series s's newest sample n.
func calcWriterSQL(alias string) string {
	return `case when ` + alias + `.provenance = 'calculated' then coalesce(` + alias + `.source_rule_id::text, '') else '' end`
}

const calcMetricWriterSQL = `case when s.provenance = 'calculated' then coalesce(n.source_rule_id::text, '') else '' end`

// calcOutputRefusal is a property output's value the property cannot hold: a
// rule's outcome (recorded in its state), not a database fault, so it is not
// retried.
type calcOutputRefusal struct{ msg string }

func (e *calcOutputRefusal) Error() string { return e.msg }

// checkCalcPropertyValue holds a property output to the check ingest applies
// (key.ValidateValue against the property's data type and validation), read
// by the id the rule holds the output by. A refusal names the output key and
// the validator's reason.
func checkCalcPropertyValue(ctx context.Context, tx pgx.Tx, r CalcRule, v any) error {
	var dataType string
	var validation []byte
	if err := tx.QueryRow(ctx, `select data_type, validation from property_type where id = $1::uuid`, r.outputID).Scan(&dataType, &validation); err != nil {
		return fmt.Errorf("storage: calc output %s data type: %w", r.OutputKey, err)
	}
	// A json property holds the document the formatted text spells, as ingest
	// validates it; string and bool hold the value itself.
	var raw json.RawMessage
	var err error
	if dataType == "json" {
		raw = json.RawMessage(rules.FormatCalcValue(v))
	} else {
		raw, err = json.Marshal(v)
	}
	if err == nil {
		err = key.ValidateValue(dataType, raw, validation)
	}
	if err != nil {
		return &calcOutputRefusal{msg: fmt.Sprintf("output %s refused %s: %v", r.OutputKey, rules.FormatCalcValue(v), err)}
	}
	return nil
}

// calcOutputRefresh is how old a metric calc output's newest row may grow
// before an unchanged result is written again: under the shortest window a
// metric type may keep (one day), so a steady output a rule still produces
// always has a row within retention.
const calcOutputRefresh = 12 * time.Hour

// metricOutputFresh reports whether a rule's metric output on an owner has an
// aggregate-instance row newer than calcOutputRefresh.
func metricOutputFresh(ctx context.Context, tx pgx.Tx, r CalcRule, owner calcOwner, days string) (bool, error) {
	var fresh bool
	err := tx.QueryRow(ctx, `select exists (select 1 from metric_series s cross join lateral (`+metricNewestSQL("s.id", days)+`) n
		where s.owner_id = $1::uuid and s.metric_type_id = $2::uuid and s.instance = ''
		  and s.provenance in ('observed', 'calculated') and n.ts > now() - make_interval(secs => $3))`,
		owner.id, r.outputID, calcOutputRefresh.Seconds()).Scan(&fresh)
	if err != nil {
		return false, fmt.Errorf("storage: calc output %s freshness: %w", r.OutputKey, err)
	}
	return fresh, nil
}

// calcSource is the source a calculated sample records; its producer is in
// source_rule.
const calcSource = "calc"

// calcMayLookBackSQL is the condition a rule's outcome on an owner (o) is kept
// under when one of its inputs is a window or a fold: that none of the owner's
// values are still changing hands (waitsSQL). It is asked as the outcome is
// written, after every read of the past it stands on, and costs no statement of
// its own. An outcome refused here is computed again when the values have moved.
func calcMayLookBackSQL(r CalcRule) string {
	for _, in := range typedInputs(r) {
		if in.Window > 0 || in.Folded() {
			return " and not " + waitsSQL("o.id")
		}
	}
	return ""
}

// recordCalcState upserts a rule's last outcome on an owner, only where a
// binding of the rule still reaches it (one statement), and reports whether it
// wrote: an owner no binding reaches gets no state.
func recordCalcState(ctx context.Context, tx pgx.Tx, r CalcRule, owner calcOwner, out calcOutcome) (bool, error) {
	jsonList := func(v any, n int) []byte {
		if n == 0 {
			return []byte("[]")
		}
		b, _ := json.Marshal(v)
		return b
	}
	var value any
	if out.value != nil {
		b, _ := json.Marshal(out.value)
		value = b
	}
	// The fold's span: the window's, and the covered part when it found a
	// value; nulls otherwise.
	var spanStart, spanEnd, coveredFrom, coveredThrough *time.Time
	if s := out.span; s != nil {
		spanStart, spanEnd = &s.Window.Start, &s.Window.End
		if !s.CoveredFrom.IsZero() {
			coveredFrom, coveredThrough = &s.CoveredFrom, &s.CoveredThrough
		}
	}
	t := calcTierOf(r.OwnerKind)
	tag, err := tx.Exec(ctx, `insert into `+t.state+` (rule_id, `+owner.col()+`, computed_at, rule_version, value, missing, stale, skipped, error,
			no_members_since, window_due_at, window_start, window_end, covered_from, covered_through, inputs_captured_at, inputs_changed_at, inputs_print, removed, fed_by)
		select $1::uuid, $2::uuid, now(), $3, $4::jsonb, $5::jsonb, $6::jsonb, $7::jsonb, $8, case when $9::bool then now() end, least($10::timestamptz, now() + nullif($17::interval, interval '0')),
			$11::timestamptz, $12::timestamptz, $13::timestamptz, $14::timestamptz, $15::timestamptz, $15::timestamptz, nullif($16, ''), to_jsonb($18::text[]), $19::jsonb
		from `+string(t.ownerTable)+` o where o.id = $2::uuid and `+t.boundSQL("$1::uuid", "o")+calcMayLookBackSQL(r)+`
		on conflict on constraint `+t.state+`_key do update set computed_at = excluded.computed_at, rule_version = excluded.rule_version,
			value = excluded.value, missing = excluded.missing, stale = excluded.stale, skipped = excluded.skipped, error = excluded.error,
			no_members_since = case when $9::bool then coalesce(`+t.state+`.no_members_since, excluded.no_members_since) end,
			window_due_at = excluded.window_due_at, window_start = excluded.window_start, window_end = excluded.window_end,
			covered_from = excluded.covered_from, covered_through = excluded.covered_through,
			inputs_captured_at = excluded.inputs_captured_at,
			inputs_changed_at = `+calcInputsChangedSQL(t.state)+`,
			inputs_print = excluded.inputs_print, removed = excluded.removed,
			fed_by = coalesce(excluded.fed_by, `+t.state+`.fed_by)
		`,
		r.ID, owner.id, r.Version, value, jsonList(out.missing, len(out.missing)), jsonList(out.stale, len(out.stale)),
		jsonList(out.skipped, len(out.skipped)), out.err, out.noMembers, out.windowDue, spanStart, spanEnd, coveredFrom, coveredThrough, zeroNil(out.capturedAt), out.inputsPrint, out.recheck, out.removed, fedByJSON(out.fedBy))
	if err != nil {
		return false, fmt.Errorf("storage: record calc state: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}

// resetCalcRuleWork brings a rule's pending work and state in line with a
// write that bumped its version, in the write's transaction (which holds the
// rule's row FOR UPDATE): the rule's marks and state rows go (a disabled rule
// keeps neither, and every owner is recomputed at the new version), and an
// enabled rule marks the owners its bindings reach (markCalcRuleOwners), so it
// computes over the values already stored without waiting for a new sample.
func resetCalcRuleWork(ctx context.Context, tx pgx.Tx, r CalcRule) error {
	t := calcTierOf(r.OwnerKind)
	// Its kept fold hours first, in the order a serve writes them (hours,
	// then state): a new version may fold another key or value (#3103).
	if _, err := tx.Exec(ctx, `delete from `+t.foldHour+` where rule_id = $1::uuid`, r.ID); err != nil {
		return fmt.Errorf("storage: reset calc fold hours: %w", err)
	}
	if _, err := tx.Exec(ctx, `delete from `+t.state+` where rule_id = $1::uuid`, r.ID); err != nil {
		return fmt.Errorf("storage: reset calc state: %w", err)
	}
	if _, err := tx.Exec(ctx, `delete from `+t.pending+` where rule_id = $1::uuid`, r.ID); err != nil {
		return fmt.Errorf("storage: reset calc marks: %w", err)
	}
	if !r.Enabled {
		return nil
	}
	return markCalcRuleOwners(ctx, tx, r, nil)
}

// markCalcRuleOwners marks an enabled rule on the owners its bindings reach
// (only, when it is set, those of owners), so it computes over the values
// already stored: a component rule each reached component holding a value of
// one of its inputs, a system rule each reached system. One statement. A
// serve settles whether it computes there (the overrides'); a reached
// component holding no input has nothing to compute until a sample of one
// lands, which marks it. The caller holds the rule's row (FOR UPDATE on a
// rule or binding write, FOR SHARE on a default window write), so the marks'
// foreign key checks wait on nothing.
func markCalcRuleOwners(ctx context.Context, tx pgx.Tx, r CalcRule, owners []string) error {
	t := calcTierOf(r.OwnerKind)
	held := "true"
	args := []any{r.ID, owners}
	if t.kind == rules.OwnerComponent {
		metricIDs, propertyIDs := inputTypeIDs(r.Inputs)
		args = append(args, metricIDs, propertyIDs)
		held = `(` + metricHeldSQL("o.id", "any($3::uuid[])") + `
				or exists (select 1 from property x where x.component_id = o.id and x.property_type_id = any($4::uuid[])))`
	}
	keyCol, keyVal := t.markKey("o.id")
	if _, err := tx.Exec(ctx, `insert into `+t.pending+` (rule_id, `+t.ownerCol+keyCol+`)
		select $1::uuid, o.id`+keyVal+` from `+string(t.ownerTable)+` o
		where ($2::uuid[] is null or o.id = any($2::uuid[])) and `+t.boundSQL("$1::uuid", "o")+` and `+held+`
		order by o.id
		on conflict on constraint `+t.pending+`_key do update set marked_at = `+t.pending+`.marked_at`,
		args...); err != nil {
		return fmt.Errorf("storage: mark a calc rule's owners: %w", err)
	}
	return nil
}

// calcProbeSQL finds the enabled rules of both tiers reading any of a
// write's keys (lane:name, resolved to their ids in the catalogs), except the
// write's own rule, each with its tier and its input keys as lane:name: one
// statement, an index probe of each tier's inputs by key id
// (TestCalcProbeUsesTheInputIndexes), so a write no rule reads pays for
// nothing more and a landing batch probes once (#1928). Each rule comes with
// its inputs and, apart, the keys of those that read time as well as the
// value, a window of samples or a fold, which a landing marks whatever the
// value (#3358).
var calcProbeSQL = func() string {
	parts := make([]string, len(calcTiers))
	for i, t := range calcTiers {
		parts[i] = `(select '` + t.kind + `', r.id::text,
		(select array_agg(i.lane || ':' || coalesce(ipt.name, imt.name)) from ` + t.input + ` i
			left join property_type ipt on ipt.id = i.property_type_id left join metric_type imt on imt.id = i.metric_type_id
			where i.rule_id = r.id),
		(select coalesce(array_agg(i.lane || ':' || coalesce(ipt.name, imt.name)) filter (where i.fold is not null or i.window_seconds is not null), '{}') from ` + t.input + ` i
			left join property_type ipt on ipt.id = i.property_type_id left join metric_type imt on imt.id = i.metric_type_id
			where i.rule_id = r.id)
	from ` + t.rule + ` r join (select i.rule_id from ` + t.input + ` i join pk on i.property_type_id = pk.id
		union select i.rule_id from ` + t.input + ` i join mk on i.metric_type_id = mk.id) hit on hit.rule_id = r.id
	where r.enabled and r.id::text <> $3 order by r.id)`
	}
	return `with k(lane, name) as (select * from unnest($1::text[], $2::text[])),
	pk as (select pt.id from property_type pt join k on k.lane = 'property' and k.name = pt.name),
	mk as (select mt.id from metric_type mt join k on k.lane = 'metric' and k.name = mt.name)
	` + strings.Join(parts, "\n\tunion all ")
}()

// markSystemRulesBySamples marks, for the system rules a write's keys
// reach, every system a binding of the rule reaches that a sampled component
// is a slot-bound member of and whose rule reads a key that component's
// samples carried as a plain input (a fold reads the system's own series,
// never a member's), and every reached system whose own sample carried a key
// the rule folds (#3171). One statement over both hit sets, so the marks go
// in (rule, system) order across them, as markCalcPending's component insert
// does. health is not written through here (the rollup records it under its
// own lock), so a fold of a system's health is moved by its due time.
func (p *PG) markSystemRulesBySamples(ctx context.Context, tx pgx.Tx, ruleIDs []string, marks *calcMarks) error {
	var systems, sysLanes, sysKeys []string
	for sys, ks := range marks.systems {
		for k := range ks {
			lane, name, _ := strings.Cut(k, ":")
			systems, sysLanes, sysKeys = append(systems, sys), append(sysLanes, lane), append(sysKeys, name)
		}
	}
	if len(marks.keys) == 0 && len(systems) == 0 {
		return nil
	}
	days, err := p.metricLaneOf(ctx, tx)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `with `+movedSQL(2, days)+`,
		own(system_id, lane, key) as (select * from unnest($12::uuid[], $13::text[], $14::text[])),
		hits as (
			select r.id as rule_id, s.id as system_id
			from system_calc_rule r
			join system_calc_rule_input i on i.rule_id = r.id and i.fold is null
			left join property_type ipt on ipt.id = i.property_type_id
			left join metric_type imt on imt.id = i.metric_type_id
			join moved x on x.lane = i.lane and x.key = coalesce(ipt.name, imt.name)
			join membership_relationship ram on ram.upstream_component_id = x.component_id
			join slot_fill ra on ra.membership_relationship_id = ram.id
			join system s on s.id = ra.system_id
			join system_slot sr on sr.id = ra.slot_id and `+slotOfSystemSQL("sr", "s")+`
			where r.id = any($1::uuid[]) and `+systemCalc.boundSQL("r.id", "s")+`
				and (x.moved or i.window_seconds is not null
					or not exists (select 1 from system_calc_rule_state st where st.rule_id = r.id and st.system_id = s.id and st.computed_at > now() - $11::interval))
			union
			select r.id, s.id
			from system_calc_rule r
			join system_calc_rule_input i on i.rule_id = r.id and i.fold is not null
			left join property_type ipt on ipt.id = i.property_type_id
			left join metric_type imt on imt.id = i.metric_type_id
			join own x on x.lane = i.lane and x.key = coalesce(ipt.name, imt.name)
			join system s on s.id = x.system_id
			where r.id = any($1::uuid[]) and `+systemCalc.boundSQL("r.id", "s")+`
		)
		insert into system_calc_rule_pending (rule_id, system_id)
		select rule_id, system_id from hits order by rule_id, system_id
		on conflict on constraint system_calc_rule_pending_key do update set marked_at = system_calc_rule_pending.marked_at`,
		append(append([]any{ruleIDs}, append(marks.seriesArgs(), CalcStaleAfter, calcMarkRecheck)...), systems, sysLanes, sysKeys)...); err != nil {
		return fmt.Errorf("storage: mark system calc rules: %w", err)
	}
	return nil
}

// markSystemCalcRules brings the system rules in line with a write that
// changed which components are a system's slot-bound members, or which
// bindings reach it (a slot assigned or unassigned, a slot declared or
// withdrawn, a system created or re-standarded): every enabled system rule a
// binding reaches one of the systems by is marked on it, and a rule no
// binding reaches it by any more drops its mark and work there. Called before
// the write's health recompute, so its marks come before any health lock.
func markSystemCalcRules(ctx context.Context, tx pgx.Tx, systemIDs ...string) error {
	return settleCalcOwnersOf(ctx, tx, systemCalc, systemIDs, "")
}

// markComponentCalcRules is markSystemCalcRules for a component whose
// product changed, and with it the product bindings reaching it (#1015,
// #3256): every enabled component rule reaching it is marked there when it
// holds a value of one of the rule's inputs (the criterion a written rule
// marks by), and a rule no binding reaches it by any more drops its mark and
// work there. The caller holds the component's row and both products' rows,
// taken before it read any binding.
func (p *PG) markComponentCalcRules(ctx context.Context, tx pgx.Tx, componentID string) error {
	return settleCalcOwnersOf(ctx, tx, componentCalc, []string{componentID}, "")
}

// settleCalcOwnersOf is the one settle of a tier's owners whose reach moved
// (an owner's product, standard or members changed; a binding written), of
// one rule when rule is set: each enabled rule a binding still reaches an
// owner by is marked there (a component only when it holds one of the rule's
// inputs, or work of the rule a serve will settle), and a rule no binding
// reaches it by any more drops its marks first, skipping one a serve holds
// (it reads the bindings after its owner lock and drops its own work:
// computeServed), then its fold hours and state, in the order a serve
// writes them. The serve settles the rest: a reached owner whose bindings
// turned the rule off there drops its work when its mark is served.
func settleCalcOwnersOf(ctx context.Context, tx pgx.Tx, t calcTier, owners []string, rule string) error {
	if len(owners) == 0 {
		return nil
	}
	held := "true"
	if t.kind == rules.OwnerComponent {
		held = `(` + calcInputHeldSQL("r.id", "o.id") + ` or exists (select 1 from ` + t.state + ` st where st.rule_id = r.id and st.component_id = o.id))`
	}
	keyCol, keyVal := t.markKey("o.id")
	if _, err := tx.Exec(ctx, `insert into `+t.pending+` (rule_id, `+t.ownerCol+keyCol+`)
		select r.id, o.id`+keyVal+` from `+t.rule+` r, `+string(t.ownerTable)+` o
		where r.enabled and ($2 = '' or r.id::text = $2) and o.id = any($1::uuid[]) and `+t.boundSQL("r.id", "o")+` and `+held+`
		order by r.id, o.id
		on conflict on constraint `+t.pending+`_key do update set marked_at = `+t.pending+`.marked_at`, owners, rule); err != nil {
		return fmt.Errorf("storage: mark calc rules: %w", err)
	}
	if _, err := tx.Exec(ctx, `delete from `+t.pending+` d where (d.rule_id, d.`+t.ownerCol+`) in (
			select p.rule_id, p.`+t.ownerCol+` from `+t.pending+` p join `+string(t.ownerTable)+` o on o.id = p.`+t.ownerCol+`
			where o.id = any($1::uuid[]) and ($2 = '' or p.rule_id::text = $2) and not `+t.boundSQL("p.rule_id", "o")+`
			for update of p skip locked)`, owners, rule); err != nil {
		return fmt.Errorf("storage: drop unbound calc marks: %w", err)
	}
	if _, err := tx.Exec(ctx, `delete from `+t.foldHour+` d using `+string(t.ownerTable)+` o
		where d.`+t.ownerCol+` = o.id and o.id = any($1::uuid[]) and ($2 = '' or d.rule_id::text = $2) and not `+t.boundSQL("d.rule_id", "o"),
		owners, rule); err != nil {
		return fmt.Errorf("storage: drop unbound calc fold hours: %w", err)
	}
	if _, err := tx.Exec(ctx, `delete from `+t.state+` d using `+string(t.ownerTable)+` o
		where d.`+t.ownerCol+` = o.id and o.id = any($1::uuid[]) and ($2 = '' or d.rule_id::text = $2) and not `+t.boundSQL("d.rule_id", "o"),
		owners, rule); err != nil {
		return fmt.Errorf("storage: drop unbound calc state: %w", err)
	}
	return nil
}

// calcInputHeldSQL is the predicate that a component holds a stored value of
// one of a component calc rule's inputs, the criterion a rule marks a
// component by: rule and component are SQL expressions for their ids.
func calcInputHeldSQL(rule, component string) string {
	return `exists (select 1 from component_calc_rule_input i where i.rule_id = ` + rule + ` and (
			` + metricHeldSQL(component, "i.metric_type_id") + `
			or exists (select 1 from property x where x.component_id = ` + component + ` and x.property_type_id = i.property_type_id)))`
}

// inputsChangedSQL is the upsert's value for inputs_changed_at (#3363): the
// time of the newest input sample when it is newer than the one the row last
// saw (an input moved), else what the row held. An evaluation that read no
// input leaves it alone.
func inputsChangedSQL(table string) string {
	return `case when excluded.inputs_captured_at is not null and (` + table + `.inputs_captured_at is null
				or excluded.inputs_captured_at > ` + table + `.inputs_captured_at) then excluded.inputs_captured_at
			else ` + table + `.inputs_changed_at end`
}

// calcInputsChangedSQL is inputsChangedSQL for a calc state row, which also
// keeps its inputs' print: an input whose newest sample is newer than any
// before moves it to that sample's time, as inputsChangedSQL does; a print
// that differs with no newer sample (a late, older sample on one input) moves
// it to the computation's time, when the change was found. A row with no
// print yet (written before the print was kept) moves only on a newer sample.
func calcInputsChangedSQL(table string) string {
	return `case when excluded.inputs_captured_at is null then ` + table + `.inputs_changed_at
			when ` + table + `.inputs_captured_at is null or excluded.inputs_captured_at > ` + table + `.inputs_captured_at
				then excluded.inputs_captured_at
			when ` + table + `.inputs_print is not null and excluded.inputs_print is distinct from ` + table + `.inputs_print
				then now()
			else ` + table + `.inputs_changed_at end`
}

// zeroNil is nil for the zero time, so a column reads null rather than year 1.
func zeroNil(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}
