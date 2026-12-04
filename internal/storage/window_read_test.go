package storage_test

import (
	"context"
	"errors"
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
