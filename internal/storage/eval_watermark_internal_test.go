package storage

import (
	"testing"

	"github.com/hyperscaleav/omniglass/internal/rules"
)

// A key is evaluated through the shared position unless a failure held it
// behind, and a scan starts from the lowest position any key holds.
func TestLanePositionHoldsAFailedKeyBehind(t *testing.T) {
	t.Parallel()
	a, b := SystemKey("a"), SystemKey("b")
	p := lanePosition{base: 10}
	if p.through(a) != 10 || p.floor() != 10 {
		t.Fatalf("a fresh position: through %d, floor %d; want 10 and 10", p.through(a), p.floor())
	}
	p = p.advanced(20, map[OwnerKey]bool{a: true})
	if p.through(a) != 10 || p.through(b) != 20 || p.floor() != 10 {
		t.Fatalf("after a's failure: a through %d, b through %d, floor %d; want 10, 20, 10", p.through(a), p.through(b), p.floor())
	}
	p = p.advanced(30, map[OwnerKey]bool{a: true})
	if p.through(a) != 10 {
		t.Fatalf("a failed twice and moved to %d, want it held at 10", p.through(a))
	}
	p = p.advanced(35, nil)
	if p.through(a) != 35 || p.floor() != 35 || len(p.behind) != 0 {
		t.Fatalf("after a's success: a through %d, floor %d, %d behind; want 35, 35, none", p.through(a), p.floor(), len(p.behind))
	}
	if p.advanced(5, nil).base != 35 {
		t.Fatal("a scan that read nothing new moved the position back")
	}
}

// A scan reads from the tick before's position, so a row that commits a
// tick late is still read.
func TestWatermarkScansFromTheTickBefore(t *testing.T) {
	t.Parallel()
	w := newWatermark(100, 7)
	if w.from(rules.LaneMetric).floor() != 100 || w.from(rules.LaneProperty).floor() != 7 {
		t.Fatal("a fresh watermark does not start at the newest rows")
	}
	w.advance(rules.LaneMetric, 150, nil)
	if got := w.from(rules.LaneMetric).floor(); got != 100 {
		t.Fatalf("after one tick the scan starts at %d, want the tick before's 100", got)
	}
	w.advance(rules.LaneMetric, 180, nil)
	if got := w.from(rules.LaneMetric).floor(); got != 150 {
		t.Fatalf("after two ticks the scan starts at %d, want 150", got)
	}
	if got := w.from(rules.LaneProperty).floor(); got != 7 {
		t.Fatalf("the property lane moved with the metric lane, to %d", got)
	}
}
