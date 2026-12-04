package storage

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/window"
	"github.com/jackc/pgx/v5"
)

// ErrZoneInvalid is a zone the standard windows do not know: an IANA name.
var ErrZoneInvalid = errors.New("storage: invalid zone")

// ErrWindowBeyondRetention is a window whose spans reach further back than
// the key's storage tier keeps; the error names the window and the limit.
var ErrWindowBeyondRetention = errors.New("storage: window beyond retention")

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
// a float64 (a number), a bool or a string, by the key's value type. A value
// read from the hourly trend (FromTrend) is the last of its hour, and At is
// the hour's start.
type WindowedSample struct {
	Value     any
	At        time.Time
	FromTrend bool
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
	// CoveredFrom is the earliest instant the key's storage tier still holds
	// on this owner: the raw samples' floor, or the hourly trend's for an
	// observed metric. A value absent for an instant before it was pruned; one
	// absent for an instant after it was never recorded.
	CoveredFrom time.Time
}

// ReadWindowedValue computes a key's period over period from its recorded
// series at read time (the ruling on issue #3103, ruling 3; views.md, a value
// period over period): nothing is stored, no rule
// computes twice. The value as of an instant is the newest sample before it,
// of any age: a steady output writes a row only on change, so a value
// recorded before a span began is still the one in force at its end. A span
// with nothing recorded before its end has no value, not an invented one.
// Samples end-exclusive at a span's end (a sample at the boundary belongs to
// the next span) and inclusive at now. Metric samples come through the series
// read, bounded by the type's raw retention.
func (p *PG) ReadWindowedValue(ctx context.Context, in WindowedRead) (*WindowedValue, error) {
	if window.IsDefault(in.Window) {
		// default is a rule owner's window, resolved through the variable
		// cascade per owner (#3172); a read names the window it means.
		return nil, fmt.Errorf("%w: the windowed read takes a standard window; default is resolved per rule owner, not here", ErrWindowInvalid)
	}
	w, err := window.Parse(in.Window, in.Zone)
	if err != nil {
		if _, utc := window.Parse(in.Window, "UTC"); utc == nil {
			return nil, fmt.Errorf("%w: %v", ErrZoneInvalid, err)
		}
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
	tier, err := p.windowTier(ctx, tx, k, in.Kind, owner.ID, now)
	if err != nil {
		return nil, err
	}
	if tier.reach > 0 && w.Reach() > tier.reach {
		return nil, fmt.Errorf("%w: %s reaches %d days; %s", ErrWindowBeyondRetention, w.String(), int((w.Reach()+24*time.Hour-1)/(24*time.Hour)), tier.limit)
	}
	cur, prev := w.Resolve(now), w.Previous(now)
	out := &WindowedValue{
		Owner: owner, Key: k.name, ValueType: k.valueType, Window: w.String(), Zone: w.Zone(), Now: now,
		Current: WindowedSpan{cur.Start, cur.End}, Previous: WindowedSpan{prev.Start, prev.End}, CoveredFrom: tier.floor,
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
	fromTrend := false
	if k.lane == rules.LaneMetric {
		var lane string
		if lane, err = p.metricLane(ctx, q); err != nil {
			return nil, err
		}
		err = q.QueryRow(ctx, `select n.value::text, n.ts
			from metric_series s cross join lateral (`+metricAsOfSQL("s.id", "$4::timestamptz", lane)+`) n
			where s.owner_id = $1::uuid and s.owner_kind = $3 and s.metric_type_id = $2::uuid
			  and s.instance = '' and s.provenance in `+measuredProvenance+`
			order by n.ts desc, s.id desc
			limit 1`, ownerID, k.id, kind, t).Scan(&raw, &at)
		if errors.Is(err, pgx.ErrNoRows) {
			// Past the raw rows an observed series still holds its hourly
			// trend: the last value of the newest hour that ended by t.
			fromTrend = true
			err = q.QueryRow(ctx, `select tr.last::text, tr.hour
				from metric_series s cross join lateral (
					select x.hour, x.last from metric_trend x where x.series_id = s.id and x.hour <= $4::timestamptz - interval '1 hour'
					order by x.hour desc limit 1) tr
				where s.owner_id = $1::uuid and s.owner_kind = $3 and s.metric_type_id = $2::uuid
				  and s.instance = '' and s.provenance = 'observed'
				order by tr.hour desc, s.id desc
				limit 1`, ownerID, k.id, kind, t).Scan(&raw, &at)
		}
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
	return &WindowedSample{Value: v, At: at, FromTrend: fromTrend}, nil
}

// windowTier is what the key's storage tier keeps on an owner: the earliest
// instant it holds (floor), and for a metric the longest reach a window may
// have (reach, zero for none to refuse by) with the sentence naming the limit.
// An observed metric series is compacted into hourly trends, kept
// retention.trend_days; a calculated one is not, so its raw samples' window
// (retention.metric_days, or the type's own) is all it has. A property keeps
// its transitions retention.property_days.
type windowTier struct {
	floor time.Time
	reach time.Duration
	limit string
}

func (p *PG) windowTier(ctx context.Context, q querier, k sampleKey, kind, ownerID string, now time.Time) (windowTier, error) {
	s, err := p.platformSettings(ctx, q)
	if err != nil {
		return windowTier{}, err
	}
	days := func(table string, platform int) (int, error) {
		var d *int
		if err := q.QueryRow(ctx, fmt.Sprintf(`select retention_days from %s where id = $1::uuid`, table), k.id).Scan(&d); err != nil {
			return 0, fmt.Errorf("storage: windowed read %s retention: %w", k.name, err)
		}
		if d != nil {
			return *d, nil
		}
		return platform, nil
	}
	day := 24 * time.Hour
	if k.lane != rules.LaneMetric {
		d, err := days("property_type", s.Retention.PropertyDays)
		if err != nil {
			return windowTier{}, err
		}
		return windowTier{floor: now.Add(-time.Duration(d) * day)}, nil
	}
	raw, err := days("metric_type", s.Retention.MetricDays)
	if err != nil {
		return windowTier{}, err
	}
	var observed, calculated bool
	if err := q.QueryRow(ctx, `select coalesce(bool_or(provenance = 'observed'), false), coalesce(bool_or(provenance = 'calculated'), false)
		from metric_series where owner_id = $1::uuid and owner_kind = $3 and metric_type_id = $2::uuid and instance = ''`,
		ownerID, k.id, kind).Scan(&observed, &calculated); err != nil {
		return windowTier{}, fmt.Errorf("storage: windowed read %s series: %w", k.name, err)
	}
	rawTier := windowTier{floor: now.Add(-time.Duration(raw) * day)}
	switch {
	case observed:
		trend := s.Retention.TrendDays
		return windowTier{
			floor: now.Add(-time.Duration(trend) * day).Truncate(time.Hour),
			reach: time.Duration(trend) * day,
			limit: fmt.Sprintf("this metric's hourly trends are kept %d days (retention.trend_days)", trend),
		}, nil
	case calculated:
		rawTier.reach = time.Duration(raw) * day
		rawTier.limit = fmt.Sprintf("this metric's samples are kept %d days (retention.metric_days)", raw)
	}
	return rawTier, nil
}
