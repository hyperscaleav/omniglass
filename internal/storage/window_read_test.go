package storage_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/window"
)

func tempAt(owner string, v float64, ts time.Time) storage.MetricSampleWrite {
	return storage.MetricSampleWrite{OwnerKind: "component", OwnerID: owner, Key: "room-temperature", Value: v, Source: "t", TS: ts}
}

func readWindowed(t *testing.T, ctx context.Context, gw *storage.PG, ref, key, expr, zone string, read scope.Set) (*storage.WindowedValue, error) {
	t.Helper()
	return gw.ReadWindowedValue(ctx, storage.WindowedRead{Kind: "component", Ref: ref, Key: key, Window: expr, Zone: zone, Read: read})
}

// keepMetrics widens the platform's raw metric retention, so a series a
// month back is still stored: a windowed read reaches back as far as the
// samples are kept.
func keepMetrics(t *testing.T, ctx context.Context, gw *storage.PG, days int) {
	t.Helper()
	if _, err := gw.UpsertSettingBinding(ctx, "", "platform", "retention", map[string]any{"metric_days": days}, nil); err != nil {
		t.Fatalf("set metric retention: %v", err)
	}
}

func closeTo(a, b time.Time) bool { return a.Sub(b) < time.Millisecond && b.Sub(a) < time.Millisecond }

// A calendar month reads period over period: current is the newest value as
// of now (this month's span runs past it), previous the newest value at or
// before last month's end, change their difference, and each carries the
// instant it was recorded.
func TestReadWindowedValueCalendarMonth(t *testing.T) {
	t.Parallel()
	ctx, gw, _, _ := viewGateway(t)
	keepMetrics(t, ctx, gw, 90)
	now := time.Now().UTC()
	w, err := window.Parse("month", "UTC")
	if err != nil {
		t.Fatal(err)
	}
	cur, prev := w.Resolve(now), w.Previous(now)
	lastMonthEarly, lastMonthLate := prev.Start.Add(time.Hour), prev.End.Add(-time.Hour)
	// Two samples last month, the newest the previous value; one this month,
	// at the start of it (a sample a minute after the boundary is no later
	// than now unless now is that minute: stay inside it).
	thisMonth := cur.Start.Add(time.Second)
	if thisMonth.After(now) {
		thisMonth = cur.Start
	}
	if err := insertMetrics(ctx, gw, []storage.MetricSampleWrite{
		tempAt("view-a", 10, lastMonthEarly),
		tempAt("view-a", 12, lastMonthLate),
		tempAt("view-a", 20, thisMonth),
	}); err != nil {
		t.Fatalf("insert: %v", err)
	}
	got, err := readWindowed(t, ctx, gw, "view-a", "room-temperature", "month", "UTC", scope.Set{All: true})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if got.Window != "month" || got.Zone != "UTC" || got.Key != "room-temperature" || got.ValueType != "number" {
		t.Fatalf("header: %+v", got)
	}
	if !closeTo(got.Current.Start, cur.Start) || !closeTo(got.Current.End, cur.End) || !closeTo(got.Previous.Start, prev.Start) || !closeTo(got.Previous.End, prev.End) {
		t.Fatalf("spans: current %v previous %v, want %v %v", got.Current, got.Previous, cur, prev)
	}
	if got.CurrentValue == nil || got.CurrentValue.Value != 20.0 || !closeTo(got.CurrentValue.At, thisMonth) {
		t.Fatalf("current: %+v", got.CurrentValue)
	}
	if got.PreviousValue == nil || got.PreviousValue.Value != 12.0 || !closeTo(got.PreviousValue.At, lastMonthLate) {
		t.Fatalf("previous: %+v", got.PreviousValue)
	}
	if got.Change == nil || *got.Change != 8 {
		t.Fatalf("change: %v", got.Change)
	}
	if got.Now.Before(now.Add(-time.Minute)) {
		t.Fatalf("now %v is not the database clock", got.Now)
	}
}

// A rolling 30 days reads the 30 days before the current 30: the previous
// value is the newest at or before now minus 30 days.
func TestReadWindowedValueRolling(t *testing.T) {
	t.Parallel()
	ctx, gw, _, _ := viewGateway(t)
	keepMetrics(t, ctx, gw, 90)
	now := time.Now().UTC()
	if err := insertMetrics(ctx, gw, []storage.MetricSampleWrite{
		tempAt("view-a", 1, now.Add(-50*24*time.Hour)),
		tempAt("view-a", 4, now.Add(-31*24*time.Hour)),
		tempAt("view-a", 9, now.Add(-29*24*time.Hour)),
		tempAt("view-a", 15, now.Add(-2*time.Hour)),
	}); err != nil {
		t.Fatalf("insert: %v", err)
	}
	got, err := readWindowed(t, ctx, gw, "view-a", "room-temperature", "last_30d", "", scope.Set{All: true})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if got.Window != "last_30d" {
		t.Fatalf("window %q", got.Window)
	}
	if d := got.Current.End.Sub(got.Current.Start); d != 30*24*time.Hour {
		t.Fatalf("current span %v", d)
	}
	if !got.Previous.End.Equal(got.Current.Start) {
		t.Fatalf("previous %v does not meet current %v", got.Previous, got.Current)
	}
	if got.CurrentValue == nil || got.CurrentValue.Value != 15.0 {
		t.Fatalf("current: %+v", got.CurrentValue)
	}
	if got.PreviousValue == nil || got.PreviousValue.Value != 4.0 {
		t.Fatalf("previous: %+v (the newest at or before 30 days ago is the 31 day old one)", got.PreviousValue)
	}
	if got.Change == nil || *got.Change != 11 {
		t.Fatalf("change: %v", got.Change)
	}
}

// A previous span with nothing recorded at or before its end has no previous
// and no change, never an invented one; a value recorded long before the
// span is still the value in force at its end (a steady output writes only
// on change), so it is the previous.
func TestReadWindowedValueNoPrevious(t *testing.T) {
	t.Parallel()
	ctx, gw, _, _ := viewGateway(t)
	now := time.Now().UTC()
	if err := insertMetrics(ctx, gw, []storage.MetricSampleWrite{tempAt("view-a", 7, now.Add(-time.Hour))}); err != nil {
		t.Fatalf("insert: %v", err)
	}
	got, err := readWindowed(t, ctx, gw, "view-a", "room-temperature", "last_30d", "", scope.Set{All: true})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if got.CurrentValue == nil || got.CurrentValue.Value != 7.0 {
		t.Fatalf("current: %+v", got.CurrentValue)
	}
	if got.PreviousValue != nil || got.Change != nil {
		t.Fatalf("previous %+v change %v, want neither", got.PreviousValue, got.Change)
	}
	// Nothing recorded at all: no current either, but the spans still answer.
	empty, err := readWindowed(t, ctx, gw, "view-b", "room-temperature", "month", "UTC", scope.Set{All: true})
	if err != nil {
		t.Fatalf("read empty: %v", err)
	}
	if empty.CurrentValue != nil || empty.PreviousValue != nil || empty.Change != nil || empty.Current.End.IsZero() {
		t.Fatalf("empty: %+v", empty)
	}
}

// A value recorded before the previous span began still holds at its end.
func TestReadWindowedValueCarriesAcrossASilentSpan(t *testing.T) {
	t.Parallel()
	ctx, gw, _, _ := viewGateway(t)
	keepMetrics(t, ctx, gw, 90)
	now := time.Now().UTC()
	if err := insertMetrics(ctx, gw, []storage.MetricSampleWrite{
		tempAt("view-a", 3, now.Add(-45*24*time.Hour)),
		tempAt("view-a", 5, now.Add(-time.Hour)),
	}); err != nil {
		t.Fatalf("insert: %v", err)
	}
	got, err := readWindowed(t, ctx, gw, "view-a", "room-temperature", "last_7d", "", scope.Set{All: true})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if got.PreviousValue == nil || got.PreviousValue.Value != 3.0 {
		t.Fatalf("previous: %+v, want the value in force at the previous span's end", got.PreviousValue)
	}
}

// A text key has current and previous but no change.
func TestReadWindowedValueTextHasNoChange(t *testing.T) {
	t.Parallel()
	ctx, gw, _, _ := viewGateway(t)
	now := time.Now().UTC()
	if err := insertProperties(ctx, gw, []storage.PropertySampleWrite{
		{OwnerKind: "component", OwnerID: "view-a", Key: "video-input", Value: "hdmi1", Source: "t", TS: now.Add(-20 * 24 * time.Hour)},
		{OwnerKind: "component", OwnerID: "view-a", Key: "video-input", Value: "hdmi2", Source: "t", TS: now.Add(-time.Hour)},
	}); err != nil {
		t.Fatalf("insert: %v", err)
	}
	got, err := readWindowed(t, ctx, gw, "view-a", "video-input", "last_7d", "", scope.Set{All: true})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if got.ValueType != "text" || got.CurrentValue == nil || got.CurrentValue.Value != "hdmi2" || got.PreviousValue == nil || got.PreviousValue.Value != "hdmi1" {
		t.Fatalf("text read: %+v cur %+v prev %+v", got, got.CurrentValue, got.PreviousValue)
	}
	if got.Change != nil {
		t.Fatalf("change %v on a text key", *got.Change)
	}
}

// Scope is the Gateway's: an owner outside the reader's read scope is the
// same not-found as an absent one, and a bad window or an unknown key is
// refused by name.
func TestReadWindowedValueScopeAndRefusals(t *testing.T) {
	t.Parallel()
	ctx, gw, a, _ := viewGateway(t)
	only := scope.Set{SelfIDs: []string{a.ID}, Resource: "component"}
	if _, err := readWindowed(t, ctx, gw, "view-a", "room-temperature", "month", "UTC", only); err != nil {
		t.Fatalf("in scope: %v", err)
	}
	for _, ref := range []string{"view-b", "no-such-component"} {
		if _, err := readWindowed(t, ctx, gw, ref, "room-temperature", "month", "UTC", only); !errors.Is(err, storage.ErrViewEntityNotFound) {
			t.Fatalf("ref %q: %v, want ErrViewEntityNotFound", ref, err)
		}
	}
	if _, err := readWindowed(t, ctx, gw, "view-a", "room-temperature", "fortnight", "UTC", only); !errors.Is(err, storage.ErrWindowInvalid) {
		t.Fatalf("bad window: %v, want ErrWindowInvalid", err)
	}
	if _, err := readWindowed(t, ctx, gw, "view-a", "room-temperature", "default", "UTC", only); !errors.Is(err, storage.ErrWindowInvalid) {
		t.Fatalf("default window: %v, want ErrWindowInvalid", err)
	}
	if _, err := readWindowed(t, ctx, gw, "view-a", "no-such-key", "month", "UTC", only); !errors.Is(err, storage.ErrSampleKeyNotFound) {
		t.Fatalf("unknown key: %v, want ErrSampleKeyNotFound", err)
	}
}

// At the default retention (14 days of samples) a previous span beyond the raw
// rows is answered from the hourly trend: the last value of the newest
// compacted hour ending at or before the instant, marked as the trend's,
// with the earliest instant the key's tier still holds.
func TestReadWindowedValueReadsThePreviousFromTheTrend(t *testing.T) {
	t.Parallel()
	f := newTrendRig(t)
	now := time.Now().UTC()
	// The compaction closes only hours inside the raw window, so the hour
	// closes ten days back and its trend row then ages 21 days, as the
	// hour would have by the time its raw rows had been pruned.
	closed := now.Add(-10 * 24 * time.Hour).Truncate(time.Hour)
	old := closed.Add(-21 * 24 * time.Hour)
	f.plant(closed.Add(10*time.Minute), "observed", 3)
	f.plant(closed.Add(40*time.Minute), "observed", 4)
	f.plant(now.Add(-time.Hour), "observed", 9)
	f.compact(100000)
	if f.trendOf(closed) == "" {
		t.Fatal("the hour did not close")
	}
	mustExec(t, f.conn, `update metric_trend set hour = hour - interval '21 days'`)
	mustExec(t, f.conn, `delete from metric where ts < $1`, now.Add(-time.Hour))
	got, err := f.gw.ReadWindowedValue(f.ctx, storage.WindowedRead{Kind: "component", Ref: "prune-c1", Key: "prune-rtt", Window: "last_30d", Read: scope.Set{All: true}})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if got.CurrentValue == nil || got.CurrentValue.Value != 9.0 || got.CurrentValue.FromTrend {
		t.Fatalf("current: %+v", got.CurrentValue)
	}
	if got.PreviousValue == nil || got.PreviousValue.Value != 4.0 || !got.PreviousValue.FromTrend || !got.PreviousValue.At.Equal(old) {
		t.Fatalf("previous: %+v, want the trend's last (4) at its hour %v", got.PreviousValue, old)
	}
	if got.Change == nil || *got.Change != 5 {
		t.Fatalf("change: %v", got.Change)
	}
	if got.CoveredFrom.After(got.Previous.End) || got.CoveredFrom.Before(now.Add(-731*24*time.Hour)) {
		t.Fatalf("covered_from %v, want the trend tier's floor (about 730 days back)", got.CoveredFrom)
	}
}

// A calculated metric series is not compacted: a window that reaches past its
// raw retention is refused naming the limit, and one inside it reads, with
// covered_from the raw floor so an absent previous reads as pruned or never
// recorded by comparing it to the span.
func TestReadWindowedValueRefusesAWindowItsTierCannotReach(t *testing.T) {
	t.Parallel()
	f := newPruneFixture(t)
	now := time.Now().UTC()
	f.plant(now.Add(-time.Hour), "calculated", 7)
	read := func(expr string) (*storage.WindowedValue, error) {
		return f.gw.ReadWindowedValue(f.ctx, storage.WindowedRead{Kind: "component", Ref: "prune-c1", Key: "prune-rtt", Window: expr, Read: scope.Set{All: true}})
	}
	_, err := read("month")
	if !errors.Is(err, storage.ErrWindowBeyondRetention) {
		t.Fatalf("month over 14 days of calculated samples: %v, want ErrWindowBeyondRetention", err)
	}
	for _, want := range []string{"month", "days", "14 days", "retention.metric_days"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal %q does not name %q", err, want)
		}
	}
	got, err := read("last_7d")
	if err != nil {
		t.Fatalf("last_7d: %v", err)
	}
	if got.CurrentValue == nil || got.CurrentValue.Value != 7.0 || got.PreviousValue != nil || got.Change != nil {
		t.Fatalf("last_7d: current %+v previous %+v", got.CurrentValue, got.PreviousValue)
	}
	if d := got.CoveredFrom.Sub(now.Add(-14 * 24 * time.Hour)); d > time.Minute || d < -time.Minute {
		t.Fatalf("covered_from %v, want the raw floor 14 days back", got.CoveredFrom)
	}
}

// An absent previous is told from a pruned one by covered_from: with nothing
// ever recorded the floor sits before the previous span, so the key was
// simply never recorded there.
func TestReadWindowedValueCoveredFromTellsNeverRecordedFromPruned(t *testing.T) {
	t.Parallel()
	f := newPruneFixture(t)
	now := time.Now().UTC()
	f.plant(now.Add(-time.Hour), "observed", 1)
	got, err := f.gw.ReadWindowedValue(f.ctx, storage.WindowedRead{Kind: "component", Ref: "prune-c1", Key: "prune-rtt", Window: "last_7d", Read: scope.Set{All: true}})
	if err != nil {
		t.Fatal(err)
	}
	if got.PreviousValue != nil || got.CoveredFrom.After(got.Previous.Start) {
		t.Fatalf("previous %+v covered_from %v, want none recorded and a floor before the previous span %v", got.PreviousValue, got.CoveredFrom, got.Previous.Start)
	}
}

// A zone the windows do not know is its own refusal, not the window's.
func TestReadWindowedValueNamesABadZone(t *testing.T) {
	t.Parallel()
	ctx, gw, _, _ := viewGateway(t)
	_, err := readWindowed(t, ctx, gw, "view-a", "room-temperature", "month", "Mars/Olympus", scope.Set{All: true})
	if !errors.Is(err, storage.ErrZoneInvalid) || errors.Is(err, storage.ErrWindowInvalid) {
		t.Fatalf("bad zone: %v, want ErrZoneInvalid alone", err)
	}
}
