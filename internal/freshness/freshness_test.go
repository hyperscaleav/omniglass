package freshness_test

import (
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/freshness"
)

var t0 = time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)

func TestDue(t *testing.T) {
	if got := freshness.Due(t0, 30*time.Second); !got.Equal(t0.Add(30 * time.Second)) {
		t.Errorf("due %v, want 30s after the last sample", got)
	}
	if got := freshness.Due(t0, 0); !got.IsZero() {
		t.Errorf("a push-only source has no due time, got %v", got)
	}
}

func TestMissing(t *testing.T) {
	every := 30 * time.Second
	cases := []struct {
		name  string
		now   time.Time
		every time.Duration
		count int
		want  bool
	}{
		{"fresh", t0.Add(10 * time.Second), every, 3, false},
		{"just due is not missing", t0.Add(30 * time.Second), every, 3, false},
		{"overdue by less than the count", t0.Add(90 * time.Second), every, 3, false},
		{"overdue by the count", t0.Add(121 * time.Second), every, 3, true},
		{"push only is never missing", t0.Add(24 * time.Hour), 0, 3, false},
		{"a count under one reads as one", t0.Add(61 * time.Second), every, 0, true},
	}
	for _, c := range cases {
		if got := freshness.Missing(c.now, t0, c.every, c.count); got != c.want {
			t.Errorf("%s: missing = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestMissingNeverSeen(t *testing.T) {
	if freshness.Missing(t0, time.Time{}, 30*time.Second, 3) {
		t.Error("a value never seen has no due time to be overdue against")
	}
}
