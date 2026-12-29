package storage_test

import (
	"context"
	"strings"
	"testing"
	"time"
)

// TestAPlainOutletOnSettlesOnTheNextCompleteRead (#4176): outlet 2 was last
// read on, and a property is stored only when it changes, so the next walk
// writes nothing for an on sent to it. The complete read after issue settles
// it, without waiting out the window.
func TestAPlainOutletOnSettlesOnTheNextCompleteRead(t *testing.T) {
	t.Parallel()
	r := newGateRig(t)
	before := time.Now().Add(-time.Hour)
	r.confirm(t, "2", before)
	r.observe(t, "2", "on", before)

	id, issued := r.issue(t, "set-outlet", `{"outlet": 2, "state": "on"}`, 20*time.Second)
	if status, reason := r.status(t, "set-outlet", "2", id); status != "issued" {
		t.Fatalf("on sent to an outlet last read on, no read since: status %s (%s), want still issued", status, reason)
	}
	r.confirm(t, "2", issued.Add(5*time.Second))
	// The sweep judges it: a complete read that changed nothing wakes nothing.
	if err := r.gw.SweepCommandSettlements(context.Background()); err != nil {
		t.Fatal(err)
	}
	var status, reason string
	if err := connectDSN(t, r.dsn).QueryRow(context.Background(),
		`select status, coalesce(reason, '') from command where id = $1`, id).Scan(&status, &reason); err != nil {
		t.Fatal(err)
	}
	if status != "settled" {
		t.Fatalf("on sent to an outlet last read on, a complete read after issue: status %s (%s), want settled inside the window", status, reason)
	}
}

// TestAPlainOutletCommandWithNoReadAfterItTimesOut (#4176): a power strip
// that stopped answering leaves the old matching reading behind. A plain on
// or off with no complete read since it was sent times out, never settles.
func TestAPlainOutletCommandWithNoReadAfterItTimesOut(t *testing.T) {
	t.Parallel()
	for _, state := range []string{"on", "off"} {
		t.Run(state, func(t *testing.T) {
			t.Parallel()
			r := newGateRig(t)
			before := time.Now().Add(-time.Hour)
			r.confirm(t, "2", before)
			r.observe(t, "2", state, before)

			id, _ := r.issue(t, "set-outlet", `{"outlet": 2, "state": "`+state+`"}`, 100*time.Second)
			if status, reason := r.status(t, "set-outlet", "2", id); status != "timed-out" || !strings.Contains(reason, "not confirmed by a complete read") {
				t.Fatalf("%s with no read after it, past its window: %s (%s), want timed out saying no complete read confirmed it", state, status, reason)
			}
		})
	}
}

// confirmRig is what the unsent test drives, an outlet or a switch port.
type confirmRig interface {
	confirm(t *testing.T, instance string, at time.Time)
	observe(t *testing.T, instance, value string, at time.Time)
	queued(t *testing.T, id int64) bool
	ran(t *testing.T, id int64, at time.Time)
}

// TestACommandTheOutpostHasNotRunIsNotConfirmed (#4176): a read that reaches
// the server after the command was issued, but before the outpost ran it, may
// have been taken before it (held through a lost link), or before an earlier
// off still on its way. It must not settle the command, or the on is never
// sent. The first read after the outpost ran it settles it.
func TestACommandTheOutpostHasNotRunIsNotConfirmed(t *testing.T) {
	t.Parallel()
	for name, setup := range map[string]func(t *testing.T) (r confirmRig, instance string, issue func() (int64, time.Time), status func(int64) (string, string)){
		"outlet": func(t *testing.T) (confirmRig, string, func() (int64, time.Time), func(int64) (string, string)) {
			r := newGateRig(t)
			return r, "2",
				func() (int64, time.Time) {
					return r.issueUnsent(t, "set-outlet", `{"outlet": 2, "state": "on"}`, 20*time.Second)
				},
				func(id int64) (string, string) { return r.status(t, "set-outlet", "2", id) }
		},
		"port": func(t *testing.T) (confirmRig, string, func() (int64, time.Time), func(int64) (string, string)) {
			r := newPortRig(t)
			return r, "ge2",
				func() (int64, time.Time) {
					return r.issueUnsent(t, `{"port": "ge2", "state": "on"}`, 20*time.Second)
				},
				func(id int64) (string, string) { return r.status(t, "ge2", id) }
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r, instance, issue, status := setup(t)
			before := time.Now().Add(-time.Hour)
			r.confirm(t, instance, before)
			r.observe(t, instance, "on", before)

			id, issued := issue()
			// The held read lands: after issue on the server's clock.
			r.confirm(t, instance, issued.Add(5*time.Second))
			if got, reason := status(id); got != "issued" {
				t.Fatalf("a read landed before the outpost ran the command: %s (%s), want still issued", got, reason)
			}
			if !r.queued(t, id) {
				t.Fatal("the command is not on the outpost's queue, so it is never sent")
			}
			r.ran(t, id, issued.Add(10*time.Second))
			if got, reason := status(id); got != "issued" {
				t.Fatalf("no read since the outpost ran it: %s (%s), want still issued", got, reason)
			}
			r.confirm(t, instance, issued.Add(12*time.Second))
			if got, reason := status(id); got != "settled" {
				t.Fatalf("a read after the outpost ran it: %s (%s), want settled", got, reason)
			}
		})
	}
}

// TestAnOnTheOutpostNeverRanSaysWhereItStopped (#4176): a value that already
// matches does not settle a command the outpost never ran, and its timeout
// says how far the command got.
func TestAnOnTheOutpostNeverRanSaysWhereItStopped(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		pulled bool
		want   string
	}{
		"never taken": {false, "which did not take it"},
		"no report":   {true, "which sent no execution report"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newGateRig(t)
			before := time.Now().Add(-time.Hour)
			r.confirm(t, "2", before)
			r.observe(t, "2", "on", before)
			id, issued := r.issueUnsent(t, "set-outlet", `{"outlet": 2, "state": "on"}`, 100*time.Second)
			if tc.pulled && !r.queued(t, id) {
				t.Fatal("the command is not on the outpost's queue")
			}
			r.confirm(t, "2", issued.Add(5*time.Second))
			if status, reason := r.status(t, "set-outlet", "2", id); status != "timed-out" || !strings.Contains(reason, tc.want) {
				t.Fatalf("%s (%s), want timed out saying %q", status, reason, tc.want)
			}
		})
	}
}
