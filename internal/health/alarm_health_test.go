package health_test

import (
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/health"
)

// A system's health from its alarms alone (#3656): the worst of its open
// alarms' effects, and incomplete for a slot short of parts never put in.

var a0 = time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)

func since(s int) time.Time { return a0.Add(time.Duration(s) * time.Second) }

// The health is the worst of the open alarms, then incomplete, then healthy.
func TestSystemValueFromAlarms(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name       string
		alarms     []health.SystemAlarm
		incomplete bool
		want       health.Value
	}{
		{"nothing open, nothing short", nil, false, health.Healthy},
		{"a slot short of parts never put in", nil, true, health.Incomplete},
		{"an outage alarm", []health.SystemAlarm{{Effect: "outage"}}, false, health.Outage},
		{"a degraded alarm beside a short slot", []health.SystemAlarm{{Effect: "degraded"}}, true, health.Degraded},
		{"an alarm whose level moves nothing", []health.SystemAlarm{{Effect: "none"}}, false, health.Healthy},
	} {
		if got := health.SystemValueFromAlarms(c.alarms, c.incomplete); got != c.want {
			t.Errorf("%s: SystemValueFromAlarms = %v, want %v", c.name, got, c.want)
		}
	}
}

// A slot reads incomplete when fewer members were put in than its quorum and
// its impact is not none, never because one put in is failing; only the
// slots that count are read (a choice's active alternate, the
// unconditional ones).
func TestSystemIncomplete(t *testing.T) {
	t.Parallel()
	down := comp("d1", health.Outage, health.Cause{})
	for _, c := range []struct {
		name    string
		slots   []health.Slot
		choices []health.Choice
		want    bool
	}{
		{"an empty outage slot", []health.Slot{{Name: "d", Quorum: 1, Impact: "outage"}}, nil, true},
		{"an empty slot of impact none", []health.Slot{{Name: "d", Quorum: 1, Impact: "none"}}, nil, false},
		{"a full slot whose member is down", []health.Slot{{Name: "d", Quorum: 1, Impact: "outage", Assigned: []health.Component{down}}}, nil, false},
		{"a choice's alternate not taken", nil, []health.Choice{{Name: "video", Alternates: []health.Alternate{
			{Name: "bar", Slots: []health.Slot{{Name: "bar", Quorum: 1, Impact: "outage", Assigned: []health.Component{comp("b", health.Healthy, health.Cause{})}}}},
			{Name: "parts", Slots: []health.Slot{{Name: "cam", Quorum: 1, Impact: "outage"}}},
		}}}, false},
	} {
		if got := health.SystemIncomplete(c.slots, c.choices); got != c.want {
			t.Errorf("%s: SystemIncomplete = %v, want %v", c.name, got, c.want)
		}
	}
}

// The cause is impacted only when every alarm holding the system is a
// consequence of a root outside it, and the named root is the root of the
// earliest-opened holding alarm, a root alarm naming itself.
func TestSystemCauseFromAlarms(t *testing.T) {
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
		if got := health.SystemCauseFromAlarms(c.alarms); got != c.want {
			t.Errorf("%s: SystemCauseFromAlarms = %+v, want %+v", c.name, got, c.want)
		}
	}
}

// The reason names the alarm holding the system, else the slots short of
// parts, else says nothing holds it.
func TestSystemReasonFromAlarms(t *testing.T) {
	t.Parallel()
	got := health.SystemReasonFromAlarms([]health.SystemAlarm{
		{ID: "b", Effect: "outage", Since: since(3), Message: "A slot has fewer working members than it needs", Slots: []string{"display"}},
		{ID: "a", Effect: "degraded", Since: since(1), Message: "Too warm"},
	}, []health.Slot{{Name: "mic", Quorum: 1, Impact: "degraded"}}, nil)
	if got != "alarm on slot display: A slot has fewer working members than it needs" {
		t.Errorf("reason = %q, want the outage alarm holding the system, with its slot", got)
	}
	got = health.SystemReasonFromAlarms([]health.SystemAlarm{{ID: "a", Effect: "degraded", Since: since(1), Message: "Too warm"}}, nil, nil)
	if got != "alarm: Too warm" {
		t.Errorf("reason = %q, want the alarm holding the system", got)
	}
	got = health.SystemReasonFromAlarms(nil, []health.Slot{{Name: "mic", Quorum: 2, Impact: "degraded"}}, nil)
	if !strings.HasPrefix(got, "slot mic is short 2") {
		t.Errorf("reason = %q, want the short slot", got)
	}
	if got := health.SystemReasonFromAlarms(nil, nil, nil); got != "no alarm is open and no slot is short" {
		t.Errorf("reason = %q, want nothing holding it", got)
	}
}
