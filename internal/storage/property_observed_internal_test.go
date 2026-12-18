package storage

import (
	"testing"
	"time"
)

// A series stamp names its observer as the transition guard compares it: the
// source, or for a fanned row the observing component and the source's endpoint, so a
// renamed observing component keeps one stamp (#3091).
func TestSeriesObserver(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ source, observedBy, want string }{
		{"http", "", "http"},
		{"hub-1/api", "c0ffee", "c0ffee/api"},
		{"hub-renamed/api", "c0ffee", "c0ffee/api"},
		{"api", "c0ffee", "c0ffee/api"},
	} {
		if got := seriesObserver(c.source, c.observedBy); got != c.want {
			t.Errorf("seriesObserver(%q, %q) = %q, want %q", c.source, c.observedBy, got, c.want)
		}
	}
}

// A batch's rows fold to one stamp per series at its latest time, each series
// the guard's (owner, type, instance, observer) (#3091).
func TestObservedSeriesOf(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	evs := []PropertySampleWrite{
		{OwnerKind: "component", Key: "power-state", Source: "http"},
		{OwnerKind: "component", Key: "power-state", Source: "http"},  // the same series, later
		{OwnerKind: "component", Key: "power-state", Source: "rs232"}, // another observer
		{OwnerKind: "component", Key: "outlet-state", Instance: "3", Source: "http"},
	}
	arcs := []string{"a", "a", "a", "a"}
	stamps := []time.Time{t0, t0.Add(time.Second), t0, t0}
	got := observedSeriesOf(evs, arcs, stamps, "")
	if len(got) != 3 {
		t.Fatalf("series = %+v, want three", got)
	}
	for _, s := range got {
		if s.key == "power-state" && s.observer == "http" && !s.at.Equal(t0.Add(time.Second)) {
			t.Errorf("power-state via http at %v, want the later delivery %v", s.at, t0.Add(time.Second))
		}
	}
}

// A row's observed time is the later of its stamp and its own ts, since a
// change lands at once while its stamp may stand coalesced behind; no stamp
// is no time (#3091).
func TestObservedSince(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	later := t0.Add(3 * time.Second)
	if got := observedSince(nil, t0); got != nil {
		t.Errorf("no stamp = %v, want nil", *got)
	}
	if got := observedSince(&t0, later); got == nil || !got.Equal(later) {
		t.Errorf("stamp behind its row = %v, want the row's ts %v", got, later)
	}
	if got := observedSince(&later, t0); got == nil || !got.Equal(later) {
		t.Errorf("stamp ahead of its row = %v, want the stamp %v", got, later)
	}
}
