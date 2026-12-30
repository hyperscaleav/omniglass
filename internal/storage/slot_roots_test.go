package storage_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// A system's cause from its alarms' roots (#3656): impacted only when every
// alarm holding it stands under a root outside it.

// component makes a plain component and returns its id.
func (f *sysAlarmFixture) component(t *testing.T, name string) string {
	t.Helper()
	c, err := f.gw.CreateComponent(f.ctx, "", storage.ComponentSpec{Name: name}, f.all, f.all, f.all, f.all, f.all)
	if err != nil {
		t.Fatal(err)
	}
	return c.ID
}

// powers declares that pdu powers comp, on an outlet.
func (f *sysAlarmFixture) powers(t *testing.T, pdu, comp string, outlet int) {
	t.Helper()
	if _, err := storagetest.Connect(f.ctx, f.gw, "", comp, storagetest.Link{Upstream: pdu,
		Kind: connection.KindPowerCord, Port: fmt.Sprint(outlet)}, f.all); err != nil {
		t.Fatal(err)
	}
}

// pager pages every system alarm raised and cleared.
func (f *sysAlarmFixture) pager(t *testing.T) {
	t.Helper()
	if _, err := f.gw.CreateNotificationTarget(f.ctx, "", storage.NotificationTargetSpec{Name: "hook", Kind: storage.ChannelWebhook,
		URL: "https://hooks.example.com/ops"}, f.all, storage.SecretUse{}, storage.PeopleUse{}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.CreateActionRule(f.ctx, "", storage.ActionRuleSpec{Name: "page-rooms", On: []string{"raised", "cleared"},
		When: `system != ""`, Targets: []string{"hook"}}, f.all); err != nil {
		t.Fatal(err)
	}
}

// paged counts the raised notifications told (not suppressed) of the
// system's open alarms.
func (f *sysAlarmFixture) paged(t *testing.T) int {
	t.Helper()
	n := 0
	for _, a := range f.open(t) {
		ns, err := f.gw.ListNotifications(f.ctx, storage.NotificationFilter{AlarmID: a.ID}, scope.Set{}, f.all, storage.RecipientView{All: true})
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range ns {
			if x.Transition == "raised" && x.Status != storage.NotificationSuppressed {
				n++
			}
		}
	}
	return n
}

// health is room-101's health, cause and root, as one line.
func (f *sysAlarmFixture) health(t *testing.T) string {
	t.Helper()
	rep := f.healthReport(t, f.all)
	return rep.Verdict + " " + rep.Cause + " " + rep.RootAlarmID
}

// A PDU outside every system goes down: the system it powers reads
// impacted, names the PDU's alarm as its root, and nothing pages for it.
func TestAPDUOutsideEverySystemMakesItImpacted(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	f.pager(t)
	f.component(t, "pdu-1")
	f.powers(t, "pdu-1", f.projectorN, 1)
	f.sweep(t)
	pdu := f.down(t, "pdu-1")
	f.down(t, f.projectorN)
	f.sweep(t)
	if got, want := f.health(t), "outage impacted "+pdu.ID; got != want {
		t.Fatalf("health = %q, want %q", got, want)
	}
	if n := f.paged(t); n != 0 {
		t.Fatalf("%d raises paged on room-101, want none: its alarm is the PDU's caused alarm", n)
	}
	// Once the PDU is back, nothing open holds it: never impacted.
	if err := f.gw.ClearAlarm(f.ctx, "", "pdu-1", pdu.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.gw.ClearAlarm(f.ctx, "", f.projectorN, f.openOnComponent(t, f.projectorN)); err != nil {
		t.Fatal(err)
	}
	f.sweep(t)
	if got := f.health(t); got != "healthy  " {
		t.Fatalf("with no open alarm, health = %q, want healthy with no cause", got)
	}
}

// openOnComponent is the id of a component's one open alarm.
func (f *sysAlarmFixture) openOnComponent(t *testing.T, comp string) string {
	t.Helper()
	ids := f.rows(t, `select a.id::text from alarm a join component c on c.id = a.component_id where c.name = $1 and a.cleared_at is null`, comp)
	if len(ids) != 1 {
		t.Fatalf("%s has open alarms %v, want one", comp, ids)
	}
	return ids[0]
}

// A PDU that is a member of the system, in a slot or not, goes down: the
// system reads own.
func TestAPDUInsideTheSystemMakesItOwn(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	f.component(t, "pdu-1")
	if err := f.gw.AddMember(f.ctx, "", "room-101", "pdu-1", f.all, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	f.powers(t, "pdu-1", f.projectorN, 1)
	f.sweep(t)
	pdu := f.down(t, "pdu-1")
	f.down(t, f.projectorN)
	f.sweep(t)
	if got, want := f.health(t), "outage own "+pdu.ID; got != want {
		t.Fatalf("health = %q, want %q: the PDU is the system's own", got, want)
	}
}

// A display alarm that opens before its PDU's alarm, then is adopted under
// it, moves the system to impacted once adopted.
func TestAMemberAlarmAdoptedUnderAnOutsideRootMakesItImpacted(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	f.component(t, "pdu-1")
	f.powers(t, "pdu-1", f.projectorN, 1)
	f.sweep(t)
	dead := f.down(t, f.projectorN)
	f.sweep(t)
	if got, want := f.health(t), "outage own "+dead.ID; got != want {
		t.Fatalf("before the PDU: health = %q, want %q", got, want)
	}
	pdu := f.down(t, "pdu-1")
	f.settle(t)
	if got, want := f.health(t), "outage impacted "+pdu.ID; got != want {
		t.Fatalf("once the PDU adopted the projector's alarm: health = %q, want %q", got, want)
	}
}

// In one slot, a display down because of an outside PDU and a second
// display dead on its own make the system own, whichever opened first.
func TestAnOwnFailureBesideAnOutsideOneInOneSlotIsOwn(t *testing.T) {
	t.Parallel()
	for _, pduFirst := range []bool{true, false} {
		t.Run(fmt.Sprintf("pdu-first=%v", pduFirst), func(t *testing.T) {
			t.Parallel()
			f := newSysAlarmFixture(t)
			if _, err := f.gw.SetSystemSlot(f.ctx, "", "standard", "classroom-std", storage.SystemSlotSpec{Name: "projection", Quorum: new(2)}); err != nil {
				t.Fatal(err)
			}
			if _, err := f.gw.CreateComponent(f.ctx, "", storage.ComponentSpec{Name: "proj-2", ProductName: f.productOf(t, f.projectorN)}, f.all, f.all, f.all, f.all, f.all); err != nil {
				t.Fatal(err)
			}
			if err := f.gw.AssignSlot(f.ctx, "", "room-101", "projection", "proj-2", f.all, f.all, f.all, f.all); err != nil {
				t.Fatal(err)
			}
			f.component(t, "pdu-1")
			f.powers(t, "pdu-1", f.projectorN, 1)
			f.sweep(t)
			var own *storage.Alarm
			if pduFirst {
				f.down(t, "pdu-1")
				f.down(t, f.projectorN)
				f.sweep(t)
				own = f.down(t, "proj-2")
			} else {
				own = f.down(t, "proj-2")
				f.sweep(t)
				f.down(t, "pdu-1")
				f.down(t, f.projectorN)
			}
			f.sweep(t)
			if got, want := f.shipped(t, "room-101"), "component-outage[projection/proj-1,projection/proj-2]"; got != want {
				t.Fatalf("shipped alarms = %q, want %q", got, want)
			}
			if got, want := f.health(t), "outage own "+own.ID; got != want {
				t.Fatalf("health = %q, want %q: proj-2 died on its own", got, want)
			}
		})
	}
}

// settle runs the event rule sweep, which recomputes the health of the
// components a correlation adopted, then the tick that evaluates the
// systems they marked: the two loops a server runs.
func (f *sysAlarmFixture) settle(t *testing.T) {
	t.Helper()
	if err := f.gw.SweepEventRules(f.ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	f.sweep(t)
}

// productOf is a component's product name.
func (f *sysAlarmFixture) productOf(t *testing.T, comp string) *string {
	t.Helper()
	p := f.rows(t, `select p.name from component c join product p on p.id = c.product_id where c.name = $1`, comp)[0]
	return &p
}

// A hand-written system alarm whose failing member is a root becomes that
// root's caused alarm and stops paging; its cause word is unchanged.
func TestAHandWrittenAlarmOnAFailingMemberIsItsCausedAlarm(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	f.pager(t)
	// The shipped rule off here, so the hand-written rule's alarm alone
	// holds the system.
	if _, err := f.gw.CreateSystemEventRuleBinding(f.ctx, "", "component-outage", storage.SystemEventRuleBindingSpec{System: "room-101",
		Overrides: storage.SystemEventRuleOverrides{Enabled: boolp(false)}, VariableRead: f.all}, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	f.rule(t, "projector-out", `slot.projection.satisfying == 0`, `slot.projection.satisfying > 0`)
	f.sweep(t)
	dead := f.down(t, f.projectorN)
	f.sweep(t)
	open := f.open(t)
	if len(open) != 1 || open[0].RootAlarmID != dead.ID {
		t.Fatalf("open system alarms %+v, want the hand-written one rooted at the projector's alarm %s", open, dead.ID)
	}
	if n := f.paged(t); n != 0 {
		t.Fatalf("%d raises paged, want none: the alarm is the projector's caused alarm", n)
	}
	if got, want := f.health(t), "outage own "+dead.ID; got != want {
		t.Fatalf("health = %q, want %q", got, want)
	}
}
