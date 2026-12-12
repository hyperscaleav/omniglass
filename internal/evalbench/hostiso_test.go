package evalbench

import "testing"

// The steal share is the steal jiffies over the total jiffies across the
// window; guest time is already in user and is not counted twice.
func TestHostIsolationReadsStealAndLoad(t *testing.T) {
	t.Parallel()
	const before = "cpu  1000 0 500 8000 100 0 50 100 70 0\ncpu0 1 2 3 4 5 6 7 8 9 10\n"
	const after = "cpu  1900 0 600 8900 100 0 50 200 90 0\n"
	a, ok := parseCPUStat(before)
	if !ok || a.steal != 100 || a.total != 9750 {
		t.Fatalf("before = %+v, %v; want steal 100 of 9750", a, ok)
	}
	b, _ := parseCPUStat(after)
	l0, _ := parseLoad1("0.52 0.40 0.30 1/200 999\n")
	l1, _ := parseLoad1("3.10 1.00 0.50 2/200 1000\n")
	h := isolationOf(hostSample{a, l0, true, true}, hostSample{b, l1, true, true})
	// Over the window: steal 100 of 2000 jiffies.
	if h.StealShare == nil || *h.StealShare != 0.05 || h.Load1Start == nil || *h.Load1Start != 0.52 || h.Load1End == nil || *h.Load1End != 3.1 {
		t.Errorf("isolation %+v, want a steal share of 0.05 and loads 0.52 and 3.1", h)
	}
	// Where /proc cannot be read, the fields are left out.
	if h := isolationOf(hostSample{}, hostSample{}); h.StealShare != nil || h.Load1Start != nil || h.Load1End != nil {
		t.Errorf("unreadable host gave %+v, want none", h)
	}
	if _, ok := parseCPUStat("garbage"); ok {
		t.Error("parsed garbage")
	}
	if _, ok := parseLoad1(""); ok {
		t.Error("parsed an empty load")
	}
}
