package storage_test

import (
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A member's metric crossing a rule's threshold is evaluated, not passed over
// by the skip, though no property moved: a metric sample marks the systems
// whose rules read its key the same way a property sample does, and the
// fingerprint must change with it.
func TestASystemWhoseMemberMetricMovedIsNotSkipped(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	spec := storage.SystemEventRuleSpec{ComponentRead: scope.Set{All: true}, SystemRead: scope.Set{All: true}, Name: "hot-lamp",
		FireCriteria: sp(`slot.projection["light-source-hours"] > 100`), Severity: sp("high")}
	if _, err := createBoundRule(f.ctx, f.gw, "classroom-std", spec); err != nil {
		t.Fatal(err)
	}
	acct := &skipAccount{}
	ctx := storage.WithEvalAccount(f.ctx, acct)
	tick := func() {
		t.Helper()
		if _, err := f.gw.CalcTick(ctx); err != nil {
			t.Fatal(err)
		}
	}
	hours := func(v float64) {
		t.Helper()
		if err := insertMetrics(f.ctx, f.gw, []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: f.projectorN,
			Key: "light-source-hours", Value: v, TS: time.Now()}}); err != nil {
			t.Fatal(err)
		}
	}
	// The first evaluation spends the system's durable marks, which keeps
	// it from being fingerprinted; the second is the one the skip remembers.
	hours(80)
	tick()
	hours(80)
	tick()
	hours(80)
	_, skipped := acct.counts()
	tick()
	if _, got := acct.counts(); got != skipped+1 {
		t.Fatalf("a repeated metric reading skipped %d systems, want 1 (the skip must still work)", got-skipped)
	}
	hours(150)
	_, skipped = acct.counts()
	tick()
	if _, got := acct.counts(); got != skipped {
		t.Errorf("a metric that crossed the threshold was passed over by the skip")
	}
	if n := len(f.open(t)); n != 1 {
		t.Fatalf("%d open alarms after the metric crossed the threshold, want one", n)
	}
}

// Everything a rule can read on a system is seen past the skip: a fingerprint
// is kept first, over ticks that change nothing, and then the one input moves.
// A component in no slot is the case a fingerprint read from the slots alone
// missed: rack-fan at 40 was passed over until the fingerprint ran out.
func TestNothingARuleReadsIsPassedOver(t *testing.T) {
	t.Parallel()
	temperature := func(t *testing.T, f *sysAlarmFixture, comp string, v float64) {
		t.Helper()
		if err := insertMetrics(f.ctx, f.gw, []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: comp,
			Key: "temperature", Value: v, TS: time.Now()}}); err != nil {
			t.Fatal(err)
		}
	}
	fan := func(v float64) func(*testing.T, *sysAlarmFixture) {
		return func(t *testing.T, f *sysAlarmFixture) { temperature(t, f, "rack-fan", v) }
	}
	power := func(v string) func(*testing.T, *sysAlarmFixture) {
		return func(t *testing.T, f *sysAlarmFixture) { f.report(t, "rack-fan", "power-state", v) }
	}
	powerAgo := func(t *testing.T, f *sysAlarmFixture, v string, ago time.Duration) {
		t.Helper()
		if err := insertProperties(f.ctx, f.gw, []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: "rack-fan",
			Key: "power-state", Value: v, TS: time.Now().UTC().Add(-ago)}}); err != nil {
			t.Fatal(err)
		}
	}
	onSystem := func(system, key string, v float64) func(*testing.T, *sysAlarmFixture) {
		return func(t *testing.T, f *sysAlarmFixture) {
			id := f.rows(t, `select id::text from system where name = $1`, system)[0]
			if err := f.gw.InsertMetricSamples(f.ctx, storage.PushWriter(), []storage.MetricSampleWrite{{OwnerKind: "system", OwnerID: id,
				Key: key, Value: v, Source: "test", TS: time.Now().UTC()}}); err != nil {
				t.Fatal(err)
			}
		}
	}
	must := func(do func(f *sysAlarmFixture) error) func(*testing.T, *sysAlarmFixture) {
		return func(t *testing.T, f *sysAlarmFixture) {
			if err := do(f); err != nil {
				t.Fatal(err)
			}
		}
	}
	const anyHot = `any(unslotted, #["temperature"] > 30)`
	for name, c := range map[string]struct {
		fire string
		// quiet lands a reading that leaves the rule quiet, before each tick
		// that must be passed over; change is the one input that moves.
		quiet, change func(*testing.T, *sysAlarmFixture)
	}{
		"a metric of a member in no slot, through unslotted":   {anyHot, fan(20), fan(40)},
		"a metric of a member in no slot, through members":     {`any(members, #["temperature"] > 30)`, fan(20), fan(40)},
		"a property of a member in no slot, through unslotted": {`any(unslotted, #["power-state"] == "off")`, power("on"), power("off")},
		"a property of a member in no slot, through members":   {`any(members, #["power-state"] == "off")`, power("on"), power("off")},
		// A rule reads what was observed, never what was declared, so the
		// declared value must not hide the reading behind it.
		"a reading stamped before a declared value": {`any(unslotted, #["power-state"] == "off" || #["temperature"] > 30)`,
			func(t *testing.T, f *sysAlarmFixture) {
				powerAgo(t, f, "on", 2*time.Minute)
				if _, err := f.gw.SetProperty(f.ctx, "", "component", "rack-fan", "power-state", "", []byte(`"on"`), f.all, f.all); err != nil {
					t.Fatal(err)
				}
				temperature(t, f, "rack-fan", 20)
			}, func(t *testing.T, f *sysAlarmFixture) { powerAgo(t, f, "off", time.Minute) }},
		"the system's own metric": {`system["occupancy-count"] > 30 || ` + anyHot, fan(20), onSystem("room-101", "occupancy-count", 40)},
		"a child system's metric": {`any(slot.codecs.members, #["occupancy-count"] > 30) || ` + anyHot, fan(20),
			onSystem("codec-a", "occupancy-count", 40)},
		"a member joining": {`len(unslotted) > 1 || ` + anyHot, fan(20), must(func(f *sysAlarmFixture) error {
			return f.gw.AddMember(f.ctx, "", "room-101", "spare-fan", f.all, f.all, f.all, f.all)
		})},
		"a member leaving": {`len(unslotted) < 1 || ` + anyHot, fan(20), must(func(f *sysAlarmFixture) error {
			return f.gw.RemoveMember(f.ctx, "", "room-101", "rack-fan", f.all, f.all, f.all, f.all)
		})},
		"a member losing its slot": {`len(unslotted) > 1 || ` + anyHot, fan(20), must(func(f *sysAlarmFixture) error {
			return f.gw.UnassignSlot(f.ctx, "", "room-101", "control-system", "core-1", f.all, f.all, f.all, f.all)
		})},
		"a quorum override": {`any(slots, .quorum > 1) || ` + anyHot, fan(20), must(func(f *sysAlarmFixture) error {
			return f.gw.SetSlotOverride(f.ctx, "", "room-101", "projection", storage.SlotOverrideSpec{Quorum: new(2)}, f.all, f.all)
		})},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newRuleFixture(t)
			f.childRoom(t)
			for _, n := range []storage.ComponentSpec{{Name: "rack-fan", SystemName: sp("room-101")}, {Name: "spare-fan"}} {
				if _, err := f.gw.CreateComponent(f.ctx, "", n, f.all, f.all, f.all, f.all, f.all); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := f.gw.CreateSystemEventRule(f.ctx, "", storage.SystemEventRuleSpec{ComponentRead: f.all, SystemRead: f.all, SystemUpdate: f.all, VariableRead: f.all,
				Name: "watch", FireCriteria: sp(c.fire), Severity: sp("high"), FireEventType: sp("rule-fired"), BindSystem: "room-101"}, f.all); err != nil {
				t.Fatal(err)
			}
			// A component that reports no temperature is in no list a rule
			// reads temperatures through, so the two that join one report it.
			temperature(t, f, "spare-fan", 20)
			temperature(t, f, "core-1", 20)
			acct := &skipAccount{}
			ctx := storage.WithEvalAccount(f.ctx, acct)
			tick := func() {
				t.Helper()
				if _, err := f.gw.CalcTick(ctx); err != nil {
					t.Fatal(err)
				}
			}
			watching := func() int {
				t.Helper()
				n := 0
				for _, a := range f.open(t) {
					if a.RaisedByRule != nil && *a.RaisedByRule == "watch" {
						n++
					}
				}
				return n
			}
			for range 3 {
				c.quiet(t, f)
				tick()
			}
			// Only a system whose fingerprint is kept can be passed over, so
			// the skip is seen working before the input moves.
			c.quiet(t, f)
			_, skipped := acct.counts()
			tick()
			if _, got := acct.counts(); got != skipped+1 {
				t.Fatalf("a repeated reading skipped %d systems, want 1 (the skip must still work)", got-skipped)
			}
			if n := watching(); n != 0 {
				t.Fatalf("%d open alarms before the change, want none", n)
			}
			c.change(t, f)
			tick()
			if n := watching(); n != 1 {
				t.Fatalf("%d open alarms a tick after the change, want one: the system was passed over", n)
			}
		})
	}
}
