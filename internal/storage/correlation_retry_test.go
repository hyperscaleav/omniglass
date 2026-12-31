package storage_test

import (
	"testing"
	"time"
)

// A check for a cause run again (#4413) goes by the rules its alarm opened under, not
// by one switched on while it waited (#4197).
func TestACheckRunAgainGoesByTheRulesTheAlarmOpenedUnder(t *testing.T) {
	t.Parallel()
	for name, check := range map[string]failingCheck{"too slow": tooSlow, "an error": anError} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newCauseRig(t)
			r.cameras(t, map[string]float64{"before": -1, "between": -1, "after": -1})
			r.own(t, powerRule(""))
			r.enable(t, "camera-lost-power", false)
			r.down(t, "strip-1")
			lift := check(t, r)
			before := r.down(t, "before")
			lift()
			r.enable(t, "camera-lost-power", true)
			r.down(t, "between") // this server reads the rule
			lift = check(t, r)
			after := r.down(t, "after")
			lift()
			r.sweepIn(t, 6*time.Second)
			if marks, _ := r.failed(t); marks != 0 {
				t.Fatalf("%d checks still wait, want them run", marks)
			}
			if got := r.root(t, before); got != "" {
				t.Errorf("the camera that went down while the rule was off is under %q, want it alone", got)
			}
			if got := r.root(t, after); got != "strip-1" {
				t.Errorf("the camera that went down while the rule was on is under %q, want strip-1", got)
			}
		})
	}
}

// The values a when reads are not saved when the check fails, and are never read
// later in place of those: the battery may have run out since.
func TestACheckRunAgainReadsNoValueFromLater(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	r.cameras(t, map[string]float64{"c1": 80})
	r.own(t, powerRule(`event.value["battery-charge"] < 10`))
	r.down(t, "strip-1")
	lift := tooSlow(t, r)
	c1 := r.down(t, "c1")
	lift()
	r.charge(t, "c1", "", 4)
	r.sweepIn(t, 6*time.Second)
	if marks, _ := r.failed(t); marks != 0 {
		t.Fatalf("%d checks still wait, want them run", marks)
	}
	if got := r.root(t, c1); got != "" {
		t.Errorf("the camera at 80%% when it went down is under %q, want it alone", got)
	}
	var saved bool
	if err := r.conn.QueryRow(r.ctx, `select correlation_facts is not null from alarm where id = $1::uuid`, c1.ID).Scan(&saved); err != nil || saved {
		t.Errorf("a value read after it opened is saved: %t, %v, want none", saved, err)
	}
}
