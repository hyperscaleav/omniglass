package storage

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/window"
	"github.com/jackc/pgx/v5"
)

// ErrWindowInvalid is a window expression or zone the standard windows do not
// parse; the error wraps window.Parse's own refusal, which names the
// vocabulary.
var ErrWindowInvalid = errors.New("storage: invalid window")

// WindowedRead asks for one key's value on an owner as of the end of a
// standard window's current span and of its previous span (#3173). Key is a
// name or id, resolved as a calc rule's input is (a property, then a metric).
// Read is the owner kind's read scope: a ref outside it is
// ErrViewEntityNotFound, as for any views read.
type WindowedRead struct {
	Kind, Ref, Key string
	Window, Zone   string
	Read           scope.Set
}

// WindowedSample is a recorded value and the instant it was recorded:
// a float64 (a number), a bool or a string, by the key's value type.
type WindowedSample struct {
	Value any
	At    time.Time
}

// WindowedSpan is one resolved span, [Start, End).
type WindowedSpan struct{ Start, End time.Time }

// WindowedValue is the period over period read: both spans, the key's value
// as of each, and their difference. Every instant is the database's.
type WindowedValue struct {
	Owner     ViewEntity
	Key       string
	ValueType string // number, bool or text
	// Window is the canonical expression and Zone the IANA zone it was
	// resolved in (empty for a rolling window, which has none).
	Window, Zone      string
	Now               time.Time
	Current, Previous WindowedSpan
	// CurrentValue is the value as of min(Current.End, Now): the newest
	// observed or calculated sample on the owner's aggregate instance at or
	// before it. PreviousValue is the newest one before Previous.End. Nil when
	// none is recorded; Change (current minus previous, numbers only) is nil
	// unless both are.
	CurrentValue, PreviousValue *WindowedSample
	Change                      *float64
}

// ReadWindowedValue computes a key's period over period from its recorded
// series at read time (ADR on #3103, decision 3): nothing is stored, no rule
// computes twice. The value as of an instant is the newest sample before it,
// of any age: a steady output writes a row only on change, so a value
// recorded before a span began is still the one in force at its end. A span
// with nothing recorded before its end has no value, not an invented one.
// Samples end-exclusive at a span's end (a sample at the boundary belongs to
// the next span) and inclusive at now. Metric samples come through the series
// read, bounded by the type's raw retention.
func (p *PG) ReadWindowedValue(ctx context.Context, in WindowedRead) (*WindowedValue, error) {
	w, err := window.Parse(in.Window, in.Zone)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrWindowInvalid, err)
	}
	tx, err := p.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, fmt.Errorf("storage: begin windowed read: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	owner, err := p.resolveViewRef(ctx, tx, in.Kind, in.Ref, in.Read)
	if err != nil {
		return nil, viewRefErr(in.Ref, err, notFoundOf(in.Kind))
	}
	k, ok, err := resolveSampleKey(ctx, tx, in.Key)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrSampleKeyNotFound
	}
	var now time.Time
	if err := tx.QueryRow(ctx, `select now()`).Scan(&now); err != nil {
		return nil, fmt.Errorf("storage: windowed read clock: %w", err)
	}
	cur, prev := w.Resolve(now), w.Previous(now)
	out := &WindowedValue{
		Owner: owner, Key: k.name, ValueType: k.valueType, Window: w.String(), Zone: w.Zone(), Now: now,
		Current: WindowedSpan{cur.Start, cur.End}, Previous: WindowedSpan{prev.Start, prev.End},
	}
	// As of the span's end, exclusive; as of now, inclusive, while the span
	// runs past it (a previous(...) window is over: its end is the instant).
	asOf, incl := cur.End, false
	if now.Before(cur.End) {
		asOf, incl = now, true
	}
	if out.CurrentValue, err = p.valueAsOf(ctx, tx, k, in.Kind, owner.ID, asOf, incl); err != nil {
		return nil, err
	}
	if out.PreviousValue, err = p.valueAsOf(ctx, tx, k, in.Kind, owner.ID, prev.End, false); err != nil {
		return nil, err
	}
	if k.valueType == rules.ValueNumber && out.CurrentValue != nil && out.PreviousValue != nil {
		d := out.CurrentValue.Value.(float64) - out.PreviousValue.Value.(float64)
		out.Change = &d
	}
	return out, nil
}

func notFoundOf(kind string) error {
	if kind == "system" {
		return ErrSystemNotFound
	}
	return ErrComponentNotFound
}

// valueAsOf is the newest observed or calculated sample on the owner's
// aggregate instance before t (at or before it when inclusive), nil when
// there is none.
func (p *PG) valueAsOf(ctx context.Context, q querier, k sampleKey, kind, ownerID string, t time.Time, inclusive bool) (*WindowedSample, error) {
	if inclusive {
		t = t.Add(time.Microsecond)
	}
	var raw string
	var at time.Time
	var err error
	if k.lane == rules.LaneMetric {
		var lane string
		if lane, err = p.metricLane(ctx, q); err != nil {
			return nil, err
		}
		if _, err := strconv.Atoi(lane); err != nil {
			return nil, fmt.Errorf("storage: metric lane %q: %w", lane, err)
		}
		// The lookback is the type's raw retention: no older row exists.
		err = q.QueryRow(ctx, `select r.value::text, r.ts
			from metric_series s cross join lateral (`+
			metricReadSQL("s.id", `$4::timestamptz - make_interval(days => coalesce((select retention_days from metric_type where id = $2::uuid), `+lane+`))`, "$4::timestamptz", lane)+`) r
			where s.owner_id = $1::uuid and s.owner_kind = $3 and s.metric_type_id = $2::uuid
			  and s.instance = '' and s.provenance in `+measuredProvenance+`
			order by r.ts desc, s.id desc, `+metricLineageOrder("r", true)+`
			limit 1`, ownerID, k.id, kind, t).Scan(&raw, &at)
	} else {
		col, cerr := ownerColumn(kind)
		if cerr != nil {
			return nil, cerr
		}
		err = q.QueryRow(ctx, fmt.Sprintf(`select value #>> '{}', ts from property
			where %s = $1::uuid and property_type_id = $2::uuid and instance = ''
			  and provenance in `+measuredProvenance+` and ts < $3
			order by ts desc, id desc limit 1`, col), ownerID, k.id, t).Scan(&raw, &at)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("storage: windowed read %s: %w", k.name, err)
	}
	v, err := rules.CalcValue(k.valueType, raw)
	if err != nil {
		return nil, fmt.Errorf("storage: windowed read %s: %w", k.name, err)
	}
	return &WindowedSample{Value: v, At: at}, nil
}
