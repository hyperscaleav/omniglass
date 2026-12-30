package collection

import (
	"testing"
	"time"
)

// A component that answers nothing must not grow what it is owed (#4253).
func TestExpiredDebtsAreDroppedWhenOneIsAdded(t *testing.T) {
	t.Parallel()
	var o owedAnswers
	for range 3 {
		o.add("LINE", nil, 1, time.Now().Add(-time.Second))
	}
	o.add("LINE", nil, 1, time.Now().Add(time.Minute))
	if len(o.owed) != 1 {
		t.Fatalf("owed %d, want only the live one", len(o.owed))
	}
}
