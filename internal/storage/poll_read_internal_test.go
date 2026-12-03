package storage

import (
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/valueorigin"
)

// A value's observed_at is the last complete read of the poll that emits it
// (#3091): the latest of its polls when several emit it, on the conduit's
// component for a fanned value, its endpoint's probe for a probed value, and
// none for any origin no poll reads.
func TestObservedAtReadsTheEmittingPoll(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	reads := readsOf([]PollRead{
		{ComponentID: "disp", Endpoint: "http", Poll: "status", ReadAt: t0},
		{ComponentID: "disp", Endpoint: "http", Poll: "status", ReadAt: t0.Add(-time.Minute)}, // a retired task's
		{ComponentID: "disp", Endpoint: "http", Poll: "inputs", ReadAt: t0.Add(time.Second)},
		{ComponentID: "disp", Endpoint: "http", Poll: "", ReadAt: t0.Add(2 * time.Second)},
		{ComponentID: "hub", Endpoint: "api", Poll: "rooms", ReadAt: t0.Add(3 * time.Second)},
		{ComponentID: "disp", Endpoint: "http", Poll: "status", Instance: "ge3", ReadAt: t0.Add(-time.Hour)}, // a row the latest read lacked
	})
	at := func(d time.Duration) *time.Time { v := t0.Add(d); return &v }
	cases := []struct {
		name      string
		origin    valueorigin.Origin
		ownerKind string
		instance  string
		want      *time.Time
	}{
		{"one poll", valueorigin.Origin{Kind: valueorigin.KindPolled, Endpoint: "http", Polls: []string{"status"}}, "component", "", at(0)},
		{"a table row gone from its table", valueorigin.Origin{Kind: valueorigin.KindPolled, Endpoint: "http", Polls: []string{"status"}}, "component", "ge3", at(-time.Hour)},
		{"an instance that is no table row", valueorigin.Origin{Kind: valueorigin.KindPolled, Endpoint: "http", Polls: []string{"status"}}, "component", "intake", at(0)},
		{"the latest of two polls", valueorigin.Origin{Kind: valueorigin.KindPolled, Endpoint: "http", Polls: []string{"status", "inputs"}}, "component", "", at(time.Second)},
		{"a probe", valueorigin.Origin{Kind: valueorigin.KindProbed, Endpoint: "http"}, "component", "", at(2 * time.Second)},
		{"a fanned value on a system", valueorigin.Origin{Kind: valueorigin.KindPolled, Endpoint: "api", Polls: []string{"rooms"}, Conduit: "hub", ConduitID: "hub"}, "system", "", at(3 * time.Second)},
		{"a poll not yet read", valueorigin.Origin{Kind: valueorigin.KindPolled, Endpoint: "http", Polls: []string{"power"}}, "component", "", nil},
		{"a listener", valueorigin.Origin{Kind: valueorigin.KindListened, Endpoint: "http", Listeners: []string{"status"}}, "component", "", nil},
		{"a calc rule", valueorigin.Calculated("rollup", "r1"), "component", "", nil},
		{"a push", valueorigin.Origin{Kind: valueorigin.KindPushed, Sender: "crestron"}, "component", "", nil},
		{"a system's own polled value", valueorigin.Origin{Kind: valueorigin.KindPolled, Endpoint: "http", Polls: []string{"status"}}, "system", "", nil},
	}
	for _, c := range cases {
		got := reads.observedAt(c.origin, readComponent(c.origin, c.ownerKind, "disp"), c.instance)
		switch {
		case c.want == nil && got != nil:
			t.Errorf("%s: observed at %v, want none", c.name, *got)
		case c.want != nil && (got == nil || !got.Equal(*c.want)):
			t.Errorf("%s: observed at %v, want %v", c.name, got, *c.want)
		}
	}
}
