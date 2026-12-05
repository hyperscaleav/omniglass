package health_test

import (
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/health"
)

// A system alarm (a standard rule's, #3200) moves its system's health directly
// by its level's health effect, beside the slots: the system takes the worst
// of the two, and an outage alarm takes a fully staffed system to outage.
func TestSystemValueWithAlarms(t *testing.T) {
	t.Parallel()
	staffed := health.Slot{Name: "projection", Quorum: 1, Impact: "outage", Assigned: []health.Component{comp("p1", health.Healthy, health.Cause{})}}
	short := health.Slot{Name: "mic", Quorum: 1, Impact: "degraded"}
	for _, c := range []struct {
		name   string
		slots  []health.Slot
		alarms []health.SystemAlarm
		want   health.Value
	}{
		{"no alarm, staffed", []health.Slot{staffed}, nil, health.Healthy},
		{"an outage alarm on a staffed system", []health.Slot{staffed}, []health.SystemAlarm{{Effect: "outage"}}, health.Outage},
		{"a degraded alarm beside an incomplete slot", []health.Slot{staffed, short}, []health.SystemAlarm{{Effect: "degraded"}}, health.Degraded},
		{"an alarm whose level moves nothing", []health.Slot{staffed}, []health.SystemAlarm{{Effect: "none"}}, health.Healthy},
		{"the slots worse than the alarm", []health.Slot{{Name: "d", Quorum: 1, Impact: "outage", Assigned: []health.Component{comp("d1", health.Outage, health.Cause{})}}}, []health.SystemAlarm{{Effect: "degraded"}}, health.Outage},
	} {
		if got := health.SystemValueWithAlarms(c.slots, nil, c.alarms); got != c.want {
			t.Errorf("%s: SystemValueWithAlarms = %v, want %v", c.name, got, c.want)
		}
	}
}

// A system alarm at the health state's level pulls the system there for its own
// reason unless it is itself a consequence: a routing root's no-picture alarm
// is impacted, naming its root.
func TestSystemCauseWithAlarms(t *testing.T) {
	t.Parallel()
	staffed := health.Slot{Name: "projection", Quorum: 1, Impact: "outage", Assigned: []health.Component{comp("p1", health.Healthy, health.Cause{})}}
	if got := health.SystemCauseWithAlarms([]health.Slot{staffed}, nil, []health.SystemAlarm{{Effect: "outage"}}); got != (health.Cause{}) {
		t.Errorf("an own system alarm = %+v, want own, no root", got)
	}
	if got := health.SystemCauseWithAlarms([]health.Slot{staffed}, nil, []health.SystemAlarm{{Effect: "outage", Root: "route", RootSince: c0}}); got != rootAt("route", 0) {
		t.Errorf("a consequential system alarm = %+v, want impacted by route", got)
	}
	display := health.Slot{Name: "display", Quorum: 1, Impact: "outage", Assigned: []health.Component{comp("d1", health.Outage, rootAt("sw", 0))}}
	if got := health.SystemCauseWithAlarms([]health.Slot{display}, nil, []health.SystemAlarm{{Effect: "outage"}}); got != (health.Cause{Root: "sw", RootSince: c0}) {
		t.Errorf("an own system alarm beside an impacted slot = %+v, want own naming sw", got)
	}
	if got := health.SystemCauseWithAlarms([]health.Slot{display}, nil, []health.SystemAlarm{{Effect: "degraded"}}); got != rootAt("sw", 0) {
		t.Errorf("a lesser system alarm decides nothing: got %+v", got)
	}
}

// The reason names a system alarm beside the slots, worst first.
func TestSystemReasonWithAlarms(t *testing.T) {
	t.Parallel()
	short := health.Slot{Name: "mic", Quorum: 1, Impact: "degraded"}
	got := health.SystemReasonWithAlarms([]health.Slot{short}, nil, []health.SystemAlarm{{Effect: "outage", Message: "No picture on the expected input"}})
	if !strings.HasPrefix(got, "alarm No picture on the expected input; slot mic") {
		t.Errorf("reason = %q, want the outage alarm first, then the short slot", got)
	}
	if got := health.SystemReasonWithAlarms(nil, nil, []health.SystemAlarm{{Effect: "none", Message: "x"}}); got != "no slot is impaired" {
		t.Errorf("an alarm moving nothing is no reason: got %q", got)
	}
}
