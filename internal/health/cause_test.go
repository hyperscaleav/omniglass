package health_test

import (
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/health"
)

var c0 = time.Date(2026, 12, 3, 14, 2, 0, 0, time.UTC)

func rootAt(id string, s int) health.Cause {
	return health.Cause{Impacted: true, Root: id, RootSince: c0.Add(time.Duration(s) * time.Second)}
}

// A component is impacted only when every alarm pulling it down is a
// caused alarm; mixed reads own, still naming the earliest root it sits under
// (#3102, ADR-2895). An alarm whose level moves nothing pulls nothing.
func TestComponentCause(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name   string
		alarms []health.CauseAlarm
		want   health.Cause
	}{
		{"no alarm", nil, health.Cause{}},
		{"own outage", []health.CauseAlarm{{Effect: "outage"}}, health.Cause{}},
		{"a caused alarm", []health.CauseAlarm{{Effect: "outage", Root: "sw", RootSince: c0}}, rootAt("sw", 0)},
		{"an info caused alarm beside nothing", []health.CauseAlarm{{Effect: "none", Root: "sw", RootSince: c0}}, health.Cause{}},
		{"two roots, the earliest", []health.CauseAlarm{
			{Effect: "outage", Root: "late", RootSince: c0.Add(time.Minute)},
			{Effect: "outage", Root: "early", RootSince: c0},
		}, rootAt("early", 0)},
		{"mixed reads own with its root", []health.CauseAlarm{
			{Effect: "outage", Root: "sw", RootSince: c0},
			{Effect: "outage"},
		}, health.Cause{Root: "sw", RootSince: c0}},
		{"a lesser own alarm beside an impacted outage decides nothing", []health.CauseAlarm{
			{Effect: "outage", Root: "sw", RootSince: c0},
			{Effect: "degraded"},
		}, rootAt("sw", 0)},
	} {
		if got := health.ComponentCause(c.alarms); got != c.want {
			t.Errorf("%s: ComponentCause = %+v, want %+v", c.name, got, c.want)
		}
	}
}

// A location is impacted when every child pulling it down is.
func TestRollUpCause(t *testing.T) {
	t.Parallel()
	a := health.Valued{Value: health.Outage, Cause: rootAt("sw", 5)}
	b := health.Valued{Value: health.Degraded, Cause: rootAt("srv", 0)}
	fine := health.Valued{Value: health.Healthy}
	if got := health.RollUpCause([]health.Valued{a, {Value: health.Outage, Cause: rootAt("srv", 0)}, b, fine}); got != rootAt("srv", 0) {
		t.Errorf("all impacted = %+v, want impacted by the earliest root", got)
	}
	incomplete := health.Valued{Value: health.Incomplete}
	if got := health.RollUpCause([]health.Valued{a, incomplete}); got != rootAt("sw", 5) {
		t.Errorf("an impacted outage beside an incomplete child = %+v, want impacted", got)
	}
	own := health.Valued{Value: health.Outage}
	if got := health.RollUpCause([]health.Valued{a, own}); got != (health.Cause{Root: "sw", RootSince: c0.Add(5 * time.Second)}) {
		t.Errorf("mixed = %+v, want own naming sw", got)
	}
}
