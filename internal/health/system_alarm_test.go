package health_test

import (
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/health"
)

// A system's health comes from its alarms alone (#3645).

var a0 = time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)

func since(s int) time.Time { return a0.Add(time.Duration(s) * time.Second) }

// The health is the worst of the open alarms, and healthy when none affects
// health.
func TestSystemValue(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name   string
		alarms []health.SystemAlarm
		want   health.Value
	}{
		{"nothing open", nil, health.Healthy},
		{"an outage alarm", []health.SystemAlarm{{Effect: "outage"}}, health.Outage},
		{"a degraded alarm", []health.SystemAlarm{{Effect: "degraded"}}, health.Degraded},
		{"a degraded alarm beside an outage", []health.SystemAlarm{{Effect: "degraded"}, {Effect: "outage"}}, health.Outage},
		{"an alarm whose level moves nothing", []health.SystemAlarm{{Effect: "none"}}, health.Healthy},
	} {
		if got := health.SystemValue(c.alarms); got != c.want {
			t.Errorf("%s: SystemValue = %v, want %v", c.name, got, c.want)
		}
	}
}

// The cause is impacted only when every alarm holding the system is a
// consequence of a root outside it, and the named root is the root of the
// earliest-opened holding alarm, a root alarm naming itself.
func TestSystemCause(t *testing.T) {
	t.Parallel()
	own := health.SystemAlarm{ID: "slot", Effect: "outage", Since: since(5)}
	inside := health.SystemAlarm{ID: "slot", Effect: "outage", Since: since(5), Root: "display", RootSince: since(1)}
	outside := health.SystemAlarm{ID: "slot", Effect: "outage", Since: since(5), Root: "pdu", RootSince: since(0), RootOutside: true}
	for _, c := range []struct {
		name   string
		alarms []health.SystemAlarm
		want   health.Cause
	}{
		{"no alarm", nil, health.Cause{}},
		{"only an alarm that moves nothing", []health.SystemAlarm{{ID: "w", Effect: "none", Root: "pdu", RootOutside: true}}, health.Cause{}},
		{"a root alarm names itself", []health.SystemAlarm{own}, health.Cause{Root: "slot", RootSince: since(5)}},
		{"a root inside is own", []health.SystemAlarm{inside}, health.Cause{Root: "display", RootSince: since(1)}},
		{"a root outside is impacted", []health.SystemAlarm{outside}, health.Cause{Impacted: true, Root: "pdu", RootSince: since(0)}},
		{"one inside and one outside is own, naming the earliest-opened alarm's root", []health.SystemAlarm{
			{ID: "late", Effect: "outage", Since: since(9), Root: "pdu", RootSince: since(0), RootOutside: true},
			{ID: "early", Effect: "outage", Since: since(2), Root: "display", RootSince: since(1)},
		}, health.Cause{Root: "display", RootSince: since(1)}},
		{"a lesser alarm decides nothing", []health.SystemAlarm{outside, {ID: "warn", Effect: "degraded", Since: since(1)}},
			health.Cause{Impacted: true, Root: "pdu", RootSince: since(0)}},
	} {
		if got := health.SystemCause(c.alarms); got != c.want {
			t.Errorf("%s: SystemCause = %+v, want %+v", c.name, got, c.want)
		}
	}
}

// The reason names the alarm holding the system, with its slots when it has
// any, or says none does.
func TestSystemReason(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name   string
		alarms []health.SystemAlarm
		want   string
	}{
		{"the outage alarm holds it", []health.SystemAlarm{
			{ID: "b", Effect: "outage", Since: since(3), Message: "A component is down", Slots: []string{"display", "mic"}},
			{ID: "a", Effect: "degraded", Since: since(1), Message: "Too warm"},
		}, "alarm on slot display, mic: A component is down"},
		{"an alarm on no slot", []health.SystemAlarm{{ID: "a", Effect: "degraded", Since: since(1), Message: "Too warm"}}, "alarm: Too warm"},
		{"a warning holds nothing", []health.SystemAlarm{{ID: "a", Effect: "none", Message: "A slot is empty"}}, "no open alarm affects its health"},
		{"nothing open", nil, "no open alarm affects its health"},
	} {
		if got := health.SystemReason(c.alarms); got != c.want {
			t.Errorf("%s: reason = %q, want %q", c.name, got, c.want)
		}
	}
}
