package storage_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// System rules that read a slot whole, the lists over a system, and the
// system's own values (#3655, #3696).

// sensors declares a sensors slot on classroom-std and fills it on room-101
// with n sensors, sensor-1 to sensor-n.
func (f *sysAlarmFixture) sensors(t *testing.T, n int) []string {
	t.Helper()
	if _, err := f.gw.SetSystemSlot(f.ctx, "", "standard", "classroom-std", storage.SystemSlotSpec{Name: "sensors", Quorum: new(0)}); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for i := 1; i <= n; i++ {
		name := fmt.Sprintf("sensor-%d", i)
		c, err := f.gw.CreateComponent(f.ctx, "", storage.ComponentSpec{Name: name}, f.all, f.all, f.all, f.all, f.all)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.gw.AssignSlot(f.ctx, "", "room-101", "sensors", name, f.all, f.all, f.all, f.all); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, c.ID)
	}
	return ids
}

// temperatures lands a temperature sample on each component, in order.
func (f *sysAlarmFixture) temperatures(t *testing.T, ids []string, vs ...float64) {
	t.Helper()
	var ws []storage.MetricSampleWrite
	for i, id := range ids {
		ws = append(ws, storage.MetricSampleWrite{OwnerKind: "component", OwnerID: id, Key: "temperature", Value: vs[i], TS: time.Now().UTC()})
	}
	if err := f.gw.InsertMetricSamples(f.ctx, storage.PushWriter(), ws); err != nil {
		t.Fatal(err)
	}
}

// anyOff reads every slot in use: a member of any of them is off.
const anyOff = `any(slots, any(.members, #["power-state"] == "off"))`

const sensorsAverage = `sum(slot.sensors.members, #["temperature"]) / len(slot.sensors.members)`

// A system rule on the average of six temperature sensors in one slot fires
// when the average crosses the line and clears when it falls back, one alarm
// for the slot; a sample on one sensor wakes it.
func TestARuleOnTheAverageOfASlotsSensorsFiresAndClears(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	ids := f.sensors(t, 6)
	f.temperatures(t, ids, 20, 21, 22, 23, 24, 25)
	f.rule(t, "too-warm", sensorsAverage+" > 30", sensorsAverage+" < 28")
	f.sweep(t)
	if open := f.open(t); len(open) != 0 {
		t.Fatalf("an average of 22.5 opened %d alarms, want none", len(open))
	}
	f.temperatures(t, ids, 30, 31, 32, 33, 34, 35)
	f.sweep(t)
	open := f.open(t)
	if len(open) != 1 {
		t.Fatalf("an average of 32.5 opened %d alarms, want one for the slot", len(open))
	}
	if len(open[0].Slots) != 1 || open[0].Slots[0].Slot != "sensors" || open[0].Slots[0].ComponentID != "" {
		t.Fatalf("the alarm names %+v, want the sensors slot alone (every sensor counts toward it)", open[0].Slots)
	}
	// One sensor's sample wakes the rule: the average falls to 27.5.
	f.temperatures(t, ids[:1], 0)
	f.sweep(t)
	if open := f.open(t); len(open) != 0 {
		t.Fatalf("an average of 27.5 left %d alarms open, want the rule cleared", len(open))
	}
}

// A member going into outage marks its system due, durably, so a rule
// reading how many members count toward a slot fires; its alarm names the
// member that does not count.
func TestAMemberInOutageWakesARuleReadingItsSlotWhole(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	ids := f.sensors(t, 3)
	f.rule(t, "sensors-short", `slot.sensors.satisfying < 3`, `slot.sensors.satisfying == 3`)
	f.sweep(t)
	if open := f.open(t); len(open) != 0 {
		t.Fatalf("every sensor counting opened %d alarms, want none", len(open))
	}
	if _, err := f.gw.RaiseAlarm(f.ctx, "", "sensor-2", storage.AlarmSpec{Severity: "high", Message: "down", DedupKey: "down"}); err != nil {
		t.Fatal(err)
	}
	if due := f.rows(t, `select system_id::text from system_event_rule_due`); len(due) != 1 || due[0] != f.sysID {
		t.Fatalf("a sensor going into outage left due marks %v, want room-101's", due)
	}
	f.sweep(t)
	open := f.open(t)
	if len(open) != 1 || len(open[0].Slots) != 1 || open[0].Slots[0].ComponentID != ids[1] {
		t.Fatalf("open alarms %+v, want one naming sensor-2 in the sensors slot", open)
	}
}

// A system rule bound to a system built to no standard reads that system's
// own slot.
func TestARuleReadsTheOwnSlotOfASystemBuiltToNoStandard(t *testing.T) {
	t.Parallel()
	r := newSystemRig(t)
	r.assign("sys-1", "left", "m1")
	all := scope.Set{All: true}
	if _, err := r.gw.CreateSystemEventRule(r.ctx, "", storage.SystemEventRuleSpec{ComponentRead: all, Name: "left-hot",
		FireCriteria: sp(`slot.left["room-temperature"] > 30`), Severity: sp("high"), FireEventType: sp("rule-fired"),
		BindSystem: "sys-1", SystemRead: all, SystemUpdate: all, VariableRead: all}, all); err != nil {
		t.Fatalf("a rule bound to a system built to no standard, reading its own slot: %v", err)
	}
	r.temp("m1", "", 35)
	if _, err := r.gw.CalcTick(r.ctx); err != nil {
		t.Fatal(err)
	}
	got := scalar(t, r.conn, `select count(*)::text from alarm where system_id = '`+r.ids["sys-1"]+`' and cleared_at is null`)
	if got != "1" {
		t.Fatalf("sys-1 has %s open alarms, want the rule's one", got)
	}
}

// A system rule reading the system's own calc output fires, and a new output
// marks the system due.
func TestARuleReadsItsSystemsOwnCalcOutput(t *testing.T) {
	t.Parallel()
	r := newSystemRig(t)
	r.assign("sys-1", "left", "m1")
	r.systemRule("sys-avg", []string{"sys-1"}, rules.CalcReduce{Expr: "avg(t)"})
	all := scope.Set{All: true}
	if _, err := r.gw.CreateSystemEventRule(r.ctx, "", storage.SystemEventRuleSpec{ComponentRead: all, Name: "warm-system",
		FireCriteria: sp(`system["avg-temp"] > 30`), Severity: sp("high"), FireEventType: sp("rule-fired"),
		BindSystem: "sys-1", SystemRead: all, SystemUpdate: all, VariableRead: all}, all); err != nil {
		t.Fatal(err)
	}
	if _, err := r.gw.CalcTick(r.ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := r.conn.Exec(r.ctx, `delete from system_event_rule_due`); err != nil {
		t.Fatal(err)
	}
	r.temp("m1", "", 35)
	r.drain()
	if due := scalar(t, r.conn, `select count(*)::text from system_event_rule_due where system_id = '`+r.ids["sys-1"]+`'`); due != "1" {
		t.Fatalf("a new avg-temp on sys-1 left %s due marks, want one", due)
	}
	if _, err := r.gw.CalcTick(r.ctx); err != nil {
		t.Fatal(err)
	}
	got := scalar(t, r.conn, `select count(*)::text from alarm where system_id = '`+r.ids["sys-1"]+`' and cleared_at is null`)
	if got != "1" {
		t.Fatalf("sys-1 has %s open alarms, want the rule's one on its own avg-temp of 35", got)
	}
	// The system's health is the rule's alarm while it is open, and healthy
	// again once the value falls back (#1002).
	health := func() string {
		t.Helper()
		return scalar(t, r.conn, `select p.value #>> '{}' from property p join property_type pt on pt.id = p.property_type_id
			where p.system_id = '`+r.ids["sys-1"]+`' and pt.name = 'health' order by p.id desc limit 1`)
	}
	if h := health(); h != "outage" {
		t.Errorf("sys-1 reads %s with a high alarm open on its own avg-temp, want outage", h)
	}
	r.temp("m1", "", 20)
	r.drain()
	if _, err := r.gw.CalcTick(r.ctx); err != nil {
		t.Fatal(err)
	}
	got = scalar(t, r.conn, `select count(*)::text from alarm where system_id = '`+r.ids["sys-1"]+`' and cleared_at is null`)
	if h := health(); got != "0" || h != "healthy" {
		t.Errorf("with avg-temp back at 20, sys-1 has %s open alarms and reads %s, want none and healthy", got, h)
	}
}

// A rule over every slot in use, bound at the platform, opens one alarm for
// the system, naming the members that raise it. It stays the one alarm as the
// set changes, and a sample on any member wakes it. A member that does not
// report the key is left out of the list, not a reason to hold the rule.
func TestARuleOverEverySlotOpensOneAlarm(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	f.slot(t, "speakers", 1)
	f.fill(t, "room-101", "speakers", "speaker-1")
	f.report(t, f.projectorN, "power-state", "off")
	f.report(t, "core-1", "power-state", "off")
	if _, err := f.gw.CreateSystemEventRule(f.ctx, "", storage.SystemEventRuleSpec{ComponentRead: f.all, Name: "any-off",
		FireCriteria: sp(anyOff), Severity: sp("high"), FireEventType: sp("rule-fired"),
		BindPlatform: true, SystemRead: f.all, SystemUpdate: f.all, VariableRead: f.all}, f.all); err != nil {
		t.Fatalf("a rule over every slot bound at the platform: %v", err)
	}
	f.sweep(t)
	open := f.open(t)
	if len(open) != 1 {
		t.Fatalf("open alarms %+v, want one for the system", open)
	}
	// The projector's sample wakes the rule; the processor still holds it.
	f.report(t, f.projectorN, "power-state", "on")
	f.sweep(t)
	if again := f.open(t); len(again) != 1 || again[0].ID != open[0].ID {
		t.Fatalf("after the projector came on, open alarms %+v, want %s still open", again, open[0].ID)
	}
	f.report(t, "core-1", "power-state", "on")
	f.sweep(t)
	if again := f.open(t); len(again) != 0 {
		t.Fatalf("after both came on, open alarms %+v, want none", again)
	}
}

// The members list holds every component in the system, in a slot or not, and
// unslotted the ones in none, each read by key.
func TestARuleReadsTheMembersAndTheUnslotted(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ fire, want string }{
		"members":   {`count(members, #["power-state"] == "off") == 2`, "2"},
		"unslotted": {`any(unslotted, #.name == "rack-fan" && #.slot == "" && #["power-state"] == "off")`, "1"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newRuleFixture(t)
			if _, err := f.gw.CreateComponent(f.ctx, "", storage.ComponentSpec{Name: "rack-fan", SystemName: sp("room-101")}, f.all, f.all, f.all, f.all, f.all); err != nil {
				t.Fatal(err)
			}
			f.report(t, f.projectorN, "power-state", "off")
			f.report(t, "rack-fan", "power-state", "on")
			f.rule(t, "watch", c.fire, "")
			f.sweep(t)
			if open := f.open(t); len(open) != 0 {
				t.Fatalf("open alarms %+v with the fan on, want none", open)
			}
			f.report(t, "rack-fan", "power-state", "off")
			f.sweep(t)
			if open := f.open(t); len(open) != 1 {
				t.Fatalf("open alarms %+v with the fan off, want one", open)
			}
		})
	}
}

// Criteria in force at the platform may name no slot, and a platform
// binding takes all-scope grants.
func TestAPlatformBindingIsHeldToEveryRead(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	f.catalogRule(t, storage.SystemEventRuleSpec{ComponentRead: scope.Set{All: true}, SystemRead: scope.Set{All: true}, Name: "dark", FireCriteria: sp(darkFire), Severity: sp("high")})
	_, err := f.gw.CreateSystemEventRuleBinding(f.ctx, "", "dark", storage.SystemEventRuleBindingSpec{Platform: true, VariableRead: f.all}, f.all, f.all, f.all)
	if !errors.Is(err, storage.ErrSystemEventRuleBindingUnfit) || !strings.Contains(err.Error(), `slot "projection"`) {
		t.Fatalf("a rule naming a slot bound at the platform = %v, want unfit naming the slot", err)
	}
	f.catalogRule(t, storage.SystemEventRuleSpec{ComponentRead: scope.Set{All: true}, SystemRead: scope.Set{All: true}, Name: "any-off",
		FireCriteria: sp(anyOff), Severity: sp("high")})
	some := scope.Set{IDs: []string{f.sysID}}
	if _, err := f.gw.CreateSystemEventRuleBinding(f.ctx, "", "any-off", storage.SystemEventRuleBindingSpec{Platform: true, VariableRead: f.all}, f.all, some, f.all); !errors.Is(err, storage.ErrSystemEventRuleForbidden) {
		t.Fatalf("a platform binding with a scoped system:update = %v, want forbidden", err)
	}
	if _, err := f.gw.CreateSystemEventRuleBinding(f.ctx, "", "any-off", storage.SystemEventRuleBindingSpec{Platform: true, VariableRead: f.all}, f.all, f.all, some); !errors.Is(err, storage.ErrSystemEventRuleCriteriaForbidden) {
		t.Fatalf("a platform binding with a scoped component:read = %v, want forbidden", err)
	}
	b := f.bind(t, "any-off", storage.SystemEventRuleBindingSpec{Platform: true, VariableRead: f.all})
	if b.Point != "platform" {
		t.Fatalf("the binding's point = %q, want platform", b.Point)
	}
	// An override at the platform naming a slot is refused too.
	if _, err := f.gw.UpdateSystemEventRuleBinding(f.ctx, "", "any-off", "platform", storage.SystemEventRuleBindingPatch{
		FireCriteria: storage.PatchField[string]{Set: true, Value: sp(darkFire)}, VariableRead: f.all}, f.all, f.all, f.all); !errors.Is(err, storage.ErrSystemEventRuleBindingUnfit) {
		t.Fatalf("a platform override naming a slot = %v, want unfit", err)
	}
}

// health is refused through every new read form, at save and in preview,
// and a calc edit that makes a value an event rule reads fold health is
// refused as a loop.
func TestHealthIsRefusedThroughEveryNewRead(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	all := scope.Set{All: true}
	for name, fire := range map[string]string{
		"system":       `system["health"] == "outage"`,
		"slot":         `slot.projection["health"] == "outage"`,
		"slot-members": `any(slot.projection.members, #["health"] == "outage")`,
		"members":      `any(members, #["health"] == "outage")`,
		"unslotted":    `any(unslotted, #["health"] == "outage")`,
		"slots":        `any(slots, any(.members, #["health"] == "outage"))`,
	} {
		_, err := f.gw.CreateSystemEventRule(f.ctx, "", storage.SystemEventRuleSpec{ComponentRead: all, SystemRead: all, Name: "h-" + name,
			FireCriteria: sp(fire), FireEventType: sp("rule-fired")}, all)
		if !errors.Is(err, storage.ErrSystemEventRuleInvalid) || !strings.Contains(err.Error(), "health may not be an input") {
			t.Errorf("%s: a rule reading health = %v, want refused", name, err)
		}
		_, err = f.gw.PreviewSystemEventRule(f.ctx, storage.SystemEventRulePreviewSpec{FireCriteria: sp(fire)}, all, all, all)
		if !errors.Is(err, storage.ErrSystemEventRuleInvalid) || !strings.Contains(err.Error(), "health may not be an input") {
			t.Errorf("%s: a preview reading health = %v, want refused", name, err)
		}
	}

	r := newSystemFoldRig(t)
	// A value made from health may not be read by an event rule.
	if _, err := r.create(storage.CalcRuleSpec{ComponentRead: all, Name: "sys-avail", OwnerKind: rules.OwnerSystem,
		Inputs: []rules.CalcInput{healthFold("previous(day)")}, Reduce: rules.CalcReduce{Expr: "avail * 100"}, OutputKey: "availability"}); err != nil {
		t.Fatal(err)
	}
	_, err := r.gw.CreateSystemEventRule(r.ctx, "", storage.SystemEventRuleSpec{ComponentRead: all, SystemRead: all, Name: "unavailable",
		FireCriteria: sp(`system["availability"] < 90`), FireEventType: sp("rule-fired")}, all)
	if !errors.Is(err, storage.ErrSystemEventRuleInvalid) || !strings.Contains(err.Error(), "made from health") {
		t.Fatalf("a rule reading a value made from health = %v, want refused", err)
	}
	// A calc edit making a value an event rule reads from health closes the
	// loop the other way.
	if _, err := r.gw.CreateSystemEventRule(r.ctx, "", storage.SystemEventRuleSpec{ComponentRead: all, SystemRead: all, Name: "warm",
		FireCriteria: sp(`system["avg-temp"] > 30`), FireEventType: sp("rule-fired")}, all); err != nil {
		t.Fatal(err)
	}
	_, err = r.create(storage.CalcRuleSpec{ComponentRead: all, Name: "sys-avail-temp", OwnerKind: rules.OwnerSystem,
		Inputs: []rules.CalcInput{healthFold("previous(day)")}, Reduce: rules.CalcReduce{Expr: "avail"}, OutputKey: "avg-temp"})
	var cyc *storage.CalcCycleError
	if !errors.As(err, &cyc) || !strings.Contains(err.Error(), "system event rule warm") {
		t.Fatalf("a calc rule making avg-temp from health = %v, want a loop through the event rule warm", err)
	}
}

// Turning a platform-bound rule off for one system holds up no other
// system's rule round: the write holds that system, not the rule.
func TestTurningAPlatformRuleOffForOneSystemHoldsUpNoOther(t *testing.T) {
	t.Parallel()
	for _, wide := range []bool{false, true} {
		t.Run(fmt.Sprintf("wide=%v", wide), func(t *testing.T) {
			t.Parallel()
			f := newRuleFixture(t)
			f.secondRoom(t)
			f.catalogRule(t, storage.SystemEventRuleSpec{ComponentRead: scope.Set{All: true}, SystemRead: scope.Set{All: true}, Name: "any-off",
				FireCriteria: sp(anyOff), Severity: sp("high")})
			f.bind(t, "any-off", storage.SystemEventRuleBindingSpec{Platform: true, VariableRead: f.all})
			f.sweep(t)
			var other string
			if err := f.gw.ExportSystemIDByName(f.ctx, "room-202", &other); err != nil {
				t.Fatal(err)
			}
			f.gw.ExportSetWideBindingWrites(wide)
			held, release := make(chan struct{}), make(chan struct{})
			f.gw.ExportSetBindingWriteHook(func(string) error {
				close(held)
				<-release
				return nil
			})
			done := make(chan error, 1)
			go func() {
				_, err := f.gw.CreateSystemEventRuleBinding(f.ctx, "", "any-off", storage.SystemEventRuleBindingSpec{System: "room-101",
					Overrides: storage.SystemEventRuleOverrides{Enabled: boolp(false)}, VariableRead: f.all}, f.all, f.all, f.all)
				done <- err
			}()
			<-held
			ctx, cancel := context.WithTimeout(f.ctx, 3*time.Second)
			err := f.gw.ExportEvaluateSystemRules(ctx, other, time.Now())
			cancel()
			close(release)
			if werr := <-done; werr != nil {
				t.Fatal(werr)
			}
			if wide && err == nil {
				t.Fatal("with the wide lock, room-202's round ran past the write; the test proves nothing")
			}
			if !wide && err != nil {
				t.Fatalf("room-202's round while room-101's binding was written = %v, want it run", err)
			}
		})
	}
}

func boolp(b bool) *bool { return &b }

// A sample pushed onto a system itself, a metric or a property, marks due,
// durably, the systems whose rules read that key as system["<key>"], and the
// rule's alarm opens on the next sweep (#3655 review): the skip's
// fingerprint holds no system value, so a mark held only in memory could be
// passed over.
func TestASamplePushedToASystemWakesARuleReadingIt(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		fire string
		push func(f *sysAlarmFixture) error
	}{
		"metric": {`system["occupancy-count"] > 30`, func(f *sysAlarmFixture) error {
			return f.gw.InsertMetricSamples(f.ctx, storage.PushWriter(), []storage.MetricSampleWrite{{OwnerKind: "system", OwnerID: f.sysID,
				Key: "occupancy-count", Value: 40, Source: "test", TS: time.Now().UTC()}})
		}},
		"property": {`system["occupancy-state"] == "occupied"`, func(f *sysAlarmFixture) error {
			return f.gw.InsertPropertySamples(f.ctx, storage.PushWriter(), []storage.PropertySampleWrite{{OwnerKind: "system", OwnerID: f.sysID,
				Key: "occupancy-state", Value: "occupied", Source: "test", TS: time.Now().UTC()}})
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newRuleFixture(t)
			f.rule(t, "full", c.fire, "")
			f.sweep(t)
			if open := f.open(t); len(open) != 0 {
				t.Fatalf("open = %+v before any sample, want none", open)
			}
			if err := c.push(f); err != nil {
				t.Fatal(err)
			}
			if due := f.rows(t, `select system_id::text from system_event_rule_due`); len(due) != 1 || due[0] != f.sysID {
				t.Fatalf("a sample on room-101 left due marks %v, want room-101's", due)
			}
			f.sweep(t)
			if open := f.open(t); len(open) != 1 {
				t.Fatalf("open = %+v after the sample, want the rule's alarm", open)
			}
		})
	}
}
