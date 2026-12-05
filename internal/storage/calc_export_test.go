package storage

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/hyperscaleav/omniglass/internal/rules"
)

// SetCalcServeHook installs a hook the calc drain calls at each stage of
// serving a mark ("taken": the mark is deleted in the serving transaction,
// before the compute), so a test can hold a serve mid-transaction or fail
// it. Declared in a _test.go file: it exists only in the test binary.
func (p *PG) SetCalcServeHook(h func(stage string) error) { p.calcHook = h }

// WriteMetricHeld is InsertMetricSamples with a pause before the commit: the
// batch has marked and written, and holds its locks until hold returns.
func (p *PG) WriteMetricHeld(ctx context.Context, w KeyWriter, evs []MetricSampleWrite, hold func()) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := p.writeMetricSamples(ctx, tx, w, evs); err != nil {
		return err
	}
	hold()
	return tx.Commit(ctx)
}

// ExportCalcProbeSQL is the sample write's calc rule probe, for the EXPLAIN
// guard (TestCalcProbeUsesTheInputIndexes), and the lanes and names it binds
// for keys given as lane:name.
func ExportCalcProbeSQL(keys []string) (string, []string, []string) {
	lanes, names := calcProbeArgs(keys)
	return calcProbeSQL, lanes, names
}

// SetCalcPreviewOwnerCap lowers the calc preview's owner cap for a test,
// returning the restore.
func SetCalcPreviewOwnerCap(n int) func() {
	was := calcPreviewOwnerCap
	calcPreviewOwnerCap = n
	return func() { calcPreviewOwnerCap = was }
}

// SetCalcPreviewWorkCap lowers the calc preview's work cap for a test,
// returning the restore.
func SetCalcPreviewWorkCap(n int) func() {
	was := calcPreviewWorkCap
	calcPreviewWorkCap = n
	return func() { calcPreviewWorkCap = was }
}

// ExportFoldDue is when a fold over a window computed at now is next due
// (#3168): the sooner of the window's boundary and a minute on.
var ExportFoldDue = foldDue

// FoldMetricOver folds a metric key on a component over [from, to) by fold
// (#3170), as a fold input reads it on the calc tick, in a transaction it
// rolls back: the number, whether there was one, and the first instant
// covered.
func (p *PG) FoldMetricOver(ctx context.Context, componentID, key, instance, fold string, from, to time.Time) (float64, bool, time.Time, error) {
	f, err := rules.ParseFold(fold)
	if err != nil {
		return 0, false, time.Time{}, err
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return 0, false, time.Time{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var keyID string
	if err := tx.QueryRow(ctx, `select id::text from metric_type where name = $1`, key).Scan(&keyID); err != nil {
		return 0, false, time.Time{}, err
	}
	s, err := p.platformSettings(ctx, tx)
	if err != nil {
		return 0, false, time.Time{}, err
	}
	in := rules.TypedInput{Alias: "x", Key: key, KeyID: keyID, Lane: rules.LaneMetric, Instance: instance}
	m, err := foldMetric(ctx, tx, componentID, in, f, from, to, strconv.Itoa(s.Retention.MetricDays), s.Retention.TrendDays)
	return m.value, m.ok, m.from, err
}

// AdvanceFoldMarks moves the folds' marks to the current hour, as the calc
// tick does before it drains (#3103).
func (p *PG) AdvanceFoldMarks(ctx context.Context) error { return p.advanceFoldMarks(ctx) }

// FoldInputOver folds a stored rule's input at pos on an owner over [from,
// to), by fold when it is not empty (any combinable fold reads the same kept
// hours), else by the input's own (#3103). With keep it folds as the calc
// tick does, keeping and reusing the closed hours' partials, and commits;
// without, it reads the whole span, every row (the full recompute), and rolls
// back. It returns the number, whether there was one, the first instant
// covered and the rows read.
func (p *PG) FoldInputOver(ctx context.Context, ruleID string, pos int, ownerKind, ownerID, fold string, from, to time.Time, keep bool) (float64, bool, time.Time, int64, error) {
	tx, err := p.pool.BeginTx(ctx, trendTxOptions)
	if err != nil {
		return 0, false, time.Time{}, 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	r, err := readCalcRuleSQL(ctx, tx, calcRuleSelect+` where c.id::text = $1`, ruleID)
	if err != nil {
		return 0, false, time.Time{}, 0, err
	}
	plan, fault, err := p.calcPlan(ctx, tx, r)
	if err != nil || fault != "" {
		return 0, false, time.Time{}, 0, fmt.Errorf("plan: %v %s", err, fault)
	}
	in := plan.typed[pos]
	if fold != "" {
		in.Fold = fold
	}
	f, err := rules.ParseFold(in.Fold)
	if err != nil {
		return 0, false, time.Time{}, 0, err
	}
	var key *foldCacheKey
	if keep {
		key = &foldCacheKey{rule: r.ID, pos: pos}
	}
	m, err := p.foldOver(ctx, tx, calcOwner{kind: ownerKind, id: ownerID}, in, f, from, to, plan, key)
	if err != nil {
		return 0, false, time.Time{}, 0, err
	}
	if keep {
		if err := tx.Commit(ctx); err != nil {
			return 0, false, time.Time{}, 0, err
		}
	}
	return m.value, m.ok, m.from, m.rows, nil
}

// ColdFold is what a cold fold's fill costs (#3103), each from an EXPLAIN
// (ANALYZE, BUFFERS): Read is the fill's hourly read alone, Fill the whole
// fill statement (its read, its merge into periods and its writes), Whole the
// whole read of the same closed hours, in buffers; Written the periods it
// kept; Runs the runs it read; Plan the fill's plan, JSON.
type ColdFold struct {
	Read, Fill, Whole float64
	Written, Runs     int
	Plan              []byte
}

// ExplainColdFold measures a cold fold of a stored rule's input on an owner
// over [from, to) in a transaction it rolls back, after dropping the input's
// kept rows. perHour reads each hour as a run of its own, the shape a fill
// must not take.
func (p *PG) ExplainColdFold(ctx context.Context, ruleID string, pos int, ownerKind, ownerID string, from, to time.Time, perHour bool) (ColdFold, error) {
	var out ColdFold
	tx, err := p.pool.BeginTx(ctx, trendTxOptions)
	if err != nil {
		return out, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	r, err := readCalcRuleSQL(ctx, tx, calcRuleSelect+` where c.id::text = $1`, ruleID)
	if err != nil {
		return out, err
	}
	plan, fault, err := p.calcPlan(ctx, tx, r)
	if err != nil || fault != "" {
		return out, fmt.Errorf("plan: %v %s", err, fault)
	}
	in := plan.typed[pos]
	if _, err := tx.Exec(ctx, `delete from calc_fold_hour where rule_id = $1::uuid`, ruleID); err != nil {
		return out, err
	}
	owner := calcOwner{kind: ownerKind, id: ownerID}
	a := ceilHour(from)
	kept, err := readKeptHours(ctx, tx, foldCacheKey{rule: r.ID, pos: pos}, owner, in.KeyID, a, to.UTC().Truncate(time.Hour))
	if err != nil {
		return out, err
	}
	runFrom, runTo := foldRuns(kept.starts, kept.spans)
	if perHour {
		runFrom, runTo = nil, nil
		for i, s := range kept.starts {
			for h := 0; h < int(kept.spans[i]); h++ {
				runFrom, runTo = append(runFrom, s.Add(time.Duration(h)*time.Hour)), append(runTo, s.Add(time.Duration(h+1)*time.Hour))
			}
		}
	}
	out.Written, out.Runs = len(kept.starts), len(runFrom)
	explain := func(sql string, args ...any) (float64, []byte, error) {
		var raw []byte
		if err := tx.QueryRow(ctx, "explain (analyze, buffers, format json) "+sql, args...).Scan(&raw); err != nil {
			return 0, nil, err
		}
		var plans []struct{ Plan map[string]any }
		if err := json.Unmarshal(raw, &plans); err != nil {
			return 0, nil, err
		}
		// The top node's buffers, and each write's: a data-modifying CTE no
		// one reads runs after the top node, outside its count.
		n := 0.0
		count := func(m map[string]any) {
			for _, k := range []string{"Shared Hit Blocks", "Shared Read Blocks"} {
				if v, ok := m[k].(float64); ok {
					n += v
				}
			}
		}
		count(plans[0].Plan)
		var writes func(m map[string]any)
		writes = func(m map[string]any) {
			kids, _ := m["Plans"].([]any)
			for _, k := range kids {
				c, _ := k.(map[string]any)
				if c["Node Type"] == "ModifyTable" {
					count(c)
					continue
				}
				writes(c)
			}
		}
		writes(plans[0].Plan)
		return n, raw, nil
	}
	if out.Read, _, err = explain(`with r as (select * from unnest($5::timestamptz[], $6::timestamptz[]) as r(s, e))
		select count(*) from r cross join lateral (`+combinableHoursSQLOver(plan.days, "r.s", "r.e", "$4")+`) as f`,
		owner.id, in.KeyID, in.Instance, plan.trendDays, runFrom, runTo); err != nil {
		return out, err
	}
	if out.Fill, out.Plan, err = explain(foldFillSQL(plan.days, owner.col()), owner.id, in.KeyID, in.Instance, plan.trendDays,
		runFrom, runTo, kept.starts, kept.spans, r.ID, pos); err != nil {
		return out, err
	}
	out.Whole, _, err = explain(combinableFoldSQL(plan.days), owner.id, in.KeyID, in.Instance, a, kept.closed, plan.trendDays)
	return out, err
}
