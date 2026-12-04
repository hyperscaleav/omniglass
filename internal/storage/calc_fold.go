package storage

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/window"
)

// A fold input (#3168, epic #3103) reads its key over a standard window and
// folds it into one number on the server: one aggregate statement over the
// owner's series of the key, never the samples loaded into Go.

// calcFoldRefresh is how soon a windowed fold is due again with no new
// sample: a share moves as its span's covered part grows, so a fold is
// recomputed each minute (and at a calendar window's boundary, if sooner).
const calcFoldRefresh = time.Minute

// calcFoldSpan is the span one fold read: the window's resolved span, and the
// part of it recorded data covers ([CoveredFrom, CoveredThrough); zero when
// the fold found no value).
type calcFoldSpan struct {
	Window                      window.Span
	CoveredFrom, CoveredThrough time.Time
}

// calcFold is one fold's result on an owner: the number it binds (ok false
// when the key held no value in or carried into the span: the input is
// missing), the span it read, and when it is next due.
type calcFold struct {
	value float64
	ok    bool
	span  calcFoldSpan
	due   *time.Time
}

// foldDue is when a fold over w computed at now is next due: the sooner of
// the window's next boundary (a calendar window's) and now plus
// calcFoldRefresh. A previous(...) calendar window's span is closed, so
// nothing in it moves until the boundary: it is due then alone. A rolling
// window, previous(...) or not, moves continuously.
func foldDue(w window.Window, now time.Time) time.Time {
	if w.Prev && !w.Rolling() {
		return w.NextBoundary(now)
	}
	due := now.Add(calcFoldRefresh)
	if b := w.NextBoundary(now); !b.IsZero() && b.Before(due) {
		due = b
	}
	return due
}

// timeInStateSQL folds a property series into the seconds it held a value
// over a read span [$4, $5): the owner's rows of the key ($1 owner, $2 type,
// $3 instance), observed and calculated as a current-value read takes them,
// in the span, and the newest row at or before the span's start (the value
// carried in), counted from the start. Each row holds its value until the
// next row (lead(ts)), the last one until the read's end. It returns the
// first instant covered (null when no row is in or carried into the span) and
// the seconds the value equalled $6. One range read of the series index
// (property_series_idx: owner, type, instance, ts), bounded by the span's
// transitions; nothing is loaded into Go but the two figures.
const timeInStateSQL = `with s as (
		select p.value #>> '{}' as v, p.ts, p.id from property p
		where p.component_id = $1::uuid and p.property_type_id = $2::uuid and p.instance = $3
			and p.provenance in ('observed', 'calculated') and p.ts > $4 and p.ts < $5
		union all
		(select p.value #>> '{}', $4::timestamptz, p.id from property p
		where p.component_id = $1::uuid and p.property_type_id = $2::uuid and p.instance = $3
			and p.provenance in ('observed', 'calculated') and p.ts <= $4
		order by p.ts desc, p.id desc limit 1)),
	t as (select v, ts, lead(ts, 1, $5::timestamptz) over (order by ts, id) as until from s)
	select min(ts), coalesce(sum(extract(epoch from until - ts)) filter (where v = $6), 0)::float8 from t`

// readTimeInState is the seconds a property series held value over [start,
// end), and the first instant of it covered (nil when the series held no
// value in or carried into it). The span's whole hours the time-in-state
// rollup answers for are read from it (#3169), the rest from transitions
// (timeInStateSQL): the hours after the rollup's mark, and a leading part
// hour before its first. That leading part is read exactly from transitions
// while they carry a value into the span's start; once they no longer do
// (pruned) and the rollup holds the hour, the hour is read from the rollup
// whole, coverage starting where the rollup says the series first held a
// value in it, so the state says exactly what was read.
func readTimeInState(ctx context.Context, tx pgx.Tx, owner calcOwner, typeID, instance, value string, start, end time.Time) (*time.Time, float64, error) {
	transitions := func(a, b time.Time) (*time.Time, float64, error) {
		var from *time.Time
		var held float64
		if err := tx.QueryRow(ctx, timeInStateSQL, owner.id, typeID, instance, a, b, value).Scan(&from, &held); err != nil {
			return nil, 0, err
		}
		return from, held, nil
	}
	rollup := func(a time.Time) (PropertyStateHeld, error) {
		return propertyStateHeld(ctx, tx, owner.kind, owner.id, typeID, instance, window.Span{Start: a, End: end})
	}
	r, err := rollup(start)
	if err != nil {
		return nil, 0, err
	}
	if !r.From.Before(r.Through) {
		return transitions(start, end)
	}
	var edgeFrom *time.Time
	var edgeHeld float64
	if start.Before(r.From) {
		ef, eh, err := transitions(start, r.From)
		if err != nil {
			return nil, 0, err
		}
		edgeFrom, edgeHeld = ef, eh
		if ef == nil || !ef.Equal(start) {
			whole, err := rollup(r.From.Add(-time.Hour))
			if err != nil {
				return nil, 0, err
			}
			if whole.From.Before(r.From) {
				r, edgeFrom, edgeHeld = whole, nil, 0
			}
		}
	}
	held := r.Held[value].Seconds() + edgeHeld
	from := edgeFrom
	if from == nil && !r.CoveredFrom.IsZero() {
		c := r.CoveredFrom
		from = &c
	}
	if r.Through.Before(end) {
		tf, th, err := transitions(r.Through, end)
		if err != nil {
			return nil, 0, err
		}
		held += th
		if from == nil && tf != nil {
			from = tf
		}
	}
	return from, held, nil
}

// readCalcFold folds an input's key on an owner over its window, the span
// resolved at the database clock's now: the read covers [span start, the
// sooner of the span's end and now). The share is the seconds the key held
// the fold's value over the covered seconds, where coverage starts at the
// span's start when a value is carried in, else at the key's first row in
// the span (an owner created mid-window covers less). An input naming an
// instance reads that instance, else the aggregate instance ”.
func (p *PG) readCalcFold(ctx context.Context, tx pgx.Tx, owner calcOwner, in rules.TypedInput) (calcFold, error) {
	w, f, err := rules.FoldInput(in)
	if err != nil {
		// A stored fold the compile check would refuse: the plan never gets
		// here with one.
		return calcFold{}, &calcValueError{msg: fmt.Sprintf("input %s: %v", in.Alias, err)}
	}
	// The tier is checked again here, not only at write: a retention lowered
	// under an enabled fold's reach (the setting, or the type's own) would
	// otherwise read a span whose start is pruned away. The owner's state
	// carries the refusal as its error.
	t, err := p.foldTierOf(ctx, tx, rules.CalcInput{Key: in.Key, KeyID: in.KeyID})
	if err != nil {
		return calcFold{}, err
	}
	if msg := foldReachRefusal(f, w, t); msg != "" {
		return calcFold{}, &calcValueError{msg: fmt.Sprintf("input %s: %s", in.Alias, msg)}
	}
	var now time.Time
	if err := tx.QueryRow(ctx, `select now()`).Scan(&now); err != nil {
		return calcFold{}, fmt.Errorf("storage: calc fold clock: %w", err)
	}
	span := w.Resolve(now)
	end := span.End
	if now.Before(end) {
		end = now
	}
	// Due whether or not the key held a value: an owner whose values all lie
	// past a previous(...) span, or before a calendar one, holds one once the
	// span moves, and no transition need arrive to say so.
	due := foldDue(w, now)
	out := calcFold{span: calcFoldSpan{Window: span}, due: &due}
	if !end.After(span.Start) {
		return out, nil
	}
	switch f.Kind {
	case rules.FoldTimeInState:
		from, held, err := readTimeInState(ctx, tx, owner, in.KeyID, in.Instance, f.Value, span.Start, end)
		if err != nil {
			return calcFold{}, fmt.Errorf("storage: calc fold %s %s: %w", in.Name(), f, err)
		}
		if from == nil {
			return out, nil
		}
		covered := end.Sub(*from).Seconds()
		if covered <= 0 {
			return out, nil
		}
		out.value, out.ok = math.Min(1, math.Max(0, held/covered)), true
		out.span.CoveredFrom, out.span.CoveredThrough = *from, end
	default:
		return calcFold{}, &calcValueError{msg: fmt.Sprintf("input %s: %s is not a fold this server reads", in.Alias, f.Kind)}
	}
	return out, nil
}

// foldTier is the tier a fold reads and how long it keeps it: what is kept,
// for how many days, and which setting says so.
type foldTier struct {
	what    string
	days    int
	setting string
}

// foldTierOf is the one place a fold's read tier is looked up. time_in_state
// reads the hourly time-in-state rollup (#3169), kept retention.trend_days,
// and transitions for the hours the rollup has not closed; a property's
// transitions, kept retention.property_days or the property type's own
// retention_days (#417), reach further when that is longer.
func (p *PG) foldTierOf(ctx context.Context, q querier, in rules.CalcInput) (foldTier, error) {
	s, err := p.platformSettings(ctx, q)
	if err != nil {
		return foldTier{}, err
	}
	t := foldTier{what: "property transitions", days: s.Retention.PropertyDays, setting: "retention.property_days"}
	var own *int
	err = q.QueryRow(ctx, `select retention_days from property_type where id = $1::uuid`, in.KeyID).Scan(&own)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return foldTier{}, fmt.Errorf("storage: fold tier of %s: %w", in.Key, err)
	}
	if own != nil {
		t.days, t.setting = *own, "the property type "+in.Key+"'s retention_days"
	}
	if s.Retention.TrendDays >= t.days {
		t = foldTier{what: "property time-in-state hours", days: s.Retention.TrendDays, setting: "retention.trend_days"}
	}
	return t, nil
}

// checkFoldTiers refuses a fold whose window reaches further back than its
// tier keeps (the window's Reach against the tier's days), on the input's
// window field, naming the fold, the reach and the limit. A rule's inputs
// have compiled before this runs, so every fold parses.
func (p *PG) checkFoldTiers(ctx context.Context, q querier, r CalcRule) error {
	for i, in := range r.Inputs {
		if in.Fold == "" {
			continue
		}
		w, f, err := rules.FoldInput(rules.TypedInput{WindowExpr: in.WindowExpr, Zone: in.Zone, Fold: in.Fold})
		if err != nil {
			return invalidCalc(fmt.Sprintf("inputs[%d].window", i), "%v", err)
		}
		t, err := p.foldTierOf(ctx, q, in)
		if err != nil {
			return err
		}
		if msg := foldReachRefusal(f, w, t); msg != "" {
			return invalidCalc(fmt.Sprintf("inputs[%d].window", i), "%s", msg)
		}
	}
	return nil
}

// foldReachRefusal says why a fold over a window cannot be read from its
// tier (the window's Reach past the tier's days), naming the fold, the reach
// and the limit; empty when the tier keeps enough. The one statement of the
// refusal the write and the computation both make.
func foldReachRefusal(f rules.Fold, w window.Window, t foldTier) string {
	reach := w.Reach()
	if reach <= time.Duration(t.days)*24*time.Hour {
		return ""
	}
	days := int(math.Ceil(reach.Hours() / 24))
	return fmt.Sprintf("%s over %s reaches %d days; %s are kept %d days (%s)", f.Kind, w, days, t.what, t.days, t.setting)
}
