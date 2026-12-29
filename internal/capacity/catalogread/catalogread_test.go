package catalogread

import (
	"reflect"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/capacity"
	"github.com/hyperscaleav/omniglass/internal/driver"
)

// A poll samples each key it emits once a poll: two polls of one key sum, an
// instance is its key, and an event, a log line or a poll with no interval
// is no key.
func TestPolledKeysAreEachPollsKeys(t *testing.T) {
	t.Parallel()
	polls := []driver.Poll{
		{Schedule: driver.Schedule{Every: "30s"}, Emits: []driver.Emit{{Name: "power-state"}, {Name: "input[1]"}, {Name: "booted", Message: &driver.Field{}}}},
		{Schedule: driver.Schedule{Every: "60s"}, Emits: []driver.Emit{{Name: "power-state"}, {Name: "line", Log: &driver.LogEmit{}}}},
		{Schedule: driver.Schedule{Every: "bad"}, Emits: []driver.Emit{{Name: "never"}}},
	}
	want := []PolledKey{{Key: "power-state", SamplesPerS: 1.0/30 + 1.0/60}, {Key: "input", SamplesPerS: 1.0 / 30}}
	if got := PolledKeys(polls); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

// A component rule fires on a fault of its key when it reads the value
// alone; a window, a variable or more of the sample than its value reads
// time or does not fire.
func TestAComponentRuleFiresWhenItReadsTheValueAlone(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		r               ComponentRuleText
		readsTime, fire bool
	}{
		{ComponentRuleText{Fire: `.value == false`}, false, true},
		{ComponentRuleText{Fire: `.value == false && .instance == "1"`}, false, false},
		{ComponentRuleText{Fire: `.value > 1`, Windowed: true}, true, false},
	} {
		got := ComponentRule(c.r)
		if got.ReadsTime != c.readsTime || got.Fires != c.fire {
			t.Errorf("%q: %+v", c.r.Fire, got)
		}
	}
}

// A platform rule reads the components' alarms of one effect, or none.
func TestAPlatformRuleReadsItsEffect(t *testing.T) {
	t.Parallel()
	if r := PlatformRule("o", `any(.members, .product_kind != "service" && .alarm_effect == "outage")`); r.Alarm != capacity.EffectOutage {
		t.Errorf("%+v", r)
	}
	if r := PlatformRule("i", `.incomplete`); r.Alarm != "" {
		t.Errorf("%+v", r)
	}
}
