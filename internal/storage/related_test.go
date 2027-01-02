package storage_test

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/correlate"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A related_to correlation rule (#4198): it links two events and shows each on
// the other, and does nothing else.

type linkFixture struct {
	*corrFixture
}

func newLinkFixture(t *testing.T) *linkFixture {
	t.Helper()
	f := &linkFixture{newCorrFixture(t)}
	for _, n := range []string{"test-firmware-changed", "test-button-pressed"} {
		if _, err := f.gw.CreateEventType(f.ctx, "", storage.EventTypeSpec{Name: n}); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

var (
	noSignalEvent = storage.CorrelationEvent{SampleKey: correlate.SignalKey}
	firmwareEvent = storage.CorrelationEvent{EventType: "test-firmware-changed"}
)

// rule creates a related_to rule, by default within one component or system,
// and switches it on.
func (f *linkFixture) rule(t *testing.T, name string, event, related storage.CorrelationEvent, change ...func(*storage.CorrelationRuleSpec)) {
	t.Helper()
	spec := storage.CorrelationRuleSpec{Name: name, Event: []storage.CorrelationEvent{event}, Related: []storage.CorrelationRelated{{CorrelationEvent: related}},
		TimeLimit: 10 * time.Minute, Type: storage.CorrelationRelatedTo}
	for _, c := range change {
		c(&spec)
	}
	if _, err := f.gw.CreateCorrelationRule(f.ctx, "", spec, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	f.enable(t, name, true)
}

func (f *linkFixture) enable(t *testing.T, name string, on bool) {
	t.Helper()
	if _, err := f.gw.UpdateCorrelationRule(f.ctx, "", name, storage.CorrelationRulePatch{Enabled: &on}, storage.CorrelationInclude{Read: f.all}, f.all); err != nil {
		t.Fatal(err)
	}
}

// event lands one event of typ on comp, with the sender's clock at ago before now.
func (f *linkFixture) event(t *testing.T, comp, typ, message string, ago time.Duration) {
	t.Helper()
	if err := insertEvents(f.ctx, f.gw, []storage.EventWrite{{OwnerKind: "component", OwnerID: comp, Key: typ, Message: message, TS: time.Now().Add(-ago).UTC()}}); err != nil {
		t.Fatal(err)
	}
}

func (f *linkFixture) link(t *testing.T) {
	t.Helper()
	if err := f.gw.LinkRelated(f.ctx); err != nil {
		t.Fatal(err)
	}
}

func (f *linkFixture) sql(t *testing.T, query string, args ...any) {
	t.Helper()
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(f.ctx)
	if _, err := conn.Exec(f.ctx, query, args...); err != nil {
		t.Fatal(err)
	}
}

// received moves when the server got the event with this message to ago before now.
func (f *linkFixture) received(t *testing.T, message string, ago time.Duration) {
	t.Helper()
	f.sql(t, `update event set received_at = now() - $2::interval where message = $1`, message, ago)
}

// eventIDs is the ids of the events with this message.
func (f *linkFixture) eventID(t *testing.T, message string) int64 {
	t.Helper()
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(f.ctx)
	var id int64
	if err := conn.QueryRow(f.ctx, `select id from event where message = $1`, message).Scan(&id); err != nil {
		t.Fatalf("event %q: %v", message, err)
	}
	return id
}

// ofEvent is the messages of what the event with this message is related to.
func (f *linkFixture) ofEvent(t *testing.T, message string, components, systems scope.Set) []string {
	t.Helper()
	id := f.eventID(t, message)
	got, err := f.gw.ListRelated(f.ctx, nil, []int64{id}, components, systems)
	if err != nil {
		t.Fatal(err)
	}
	return messages(got.Events[id])
}

func (f *linkFixture) related(t *testing.T, message string) []string {
	t.Helper()
	return f.ofEvent(t, message, f.all, f.all)
}

func (f *linkFixture) ofAlarm(t *testing.T, id string, read scope.Set) []storage.Related {
	t.Helper()
	got, err := f.gw.ListRelated(f.ctx, []string{id}, nil, read, read)
	if err != nil {
		t.Fatal(err)
	}
	return got.Alarms[id]
}

func messages(rs []storage.Related) []string {
	var out []string
	for _, r := range rs {
		out = append(out, r.Message)
	}
	slices.Sort(out)
	return out
}

func wantRelated(t *testing.T, what string, got []string, expect ...string) {
	t.Helper()
	if !slices.Equal(got, expect) {
		t.Errorf("%s is related to %q, want %q", what, got, expect)
	}
}

// Two alarms a related_to rule joins each name the other. Neither is grouped,
// people are told of both, and nothing of either changes.
func TestRelatedAlarmsNameEachOtherAndNothingElseChanges(t *testing.T) {
	t.Parallel()
	f := newLinkFixture(t)
	f.rule(t, "signal-with-reach", noSignalEvent, storage.CorrelationEvent{SampleKey: correlate.ReachableKey},
		func(s *storage.CorrelationRuleSpec) {
			s.Relationship = storage.CorrelationRelationship{Side: "upstream", Protocols: []string{"network"}}
		})
	// The shipped rules would group these: off, so only the link is in play.
	for _, n := range []string{"connected-component-down", "upstream-network-lost", "source-down"} {
		f.enable(t, n, false)
	}
	cause := f.down(t, "switch-1")
	child := f.noSignal(t, "display-1")
	before := f.alarm(t, "display-1", child.ID)
	toldBefore := len(f.rows(t, child.ID)) + len(f.rows(t, cause.ID))
	f.link(t)
	f.link(t)

	a, b := f.ofAlarm(t, child.ID, f.all), f.ofAlarm(t, cause.ID, f.all)
	if len(a) != 1 || a[0].AlarmID != cause.ID || a[0].ComponentName != "switch-1" || a[0].Rule != "signal-with-reach" {
		t.Errorf("the display's alarm is related to %+v, want the switch's", a)
	}
	if len(b) != 1 || b[0].AlarmID != child.ID || b[0].ComponentName != "display-1" {
		t.Errorf("the switch's alarm is related to %+v, want the display's", b)
	}
	after := f.alarm(t, "display-1", child.ID)
	if after.Caused() || after.RootAlarmID != "" || after.Severity != before.Severity {
		t.Errorf("a related_to link changed the alarm: %+v", after)
	}
	if n := len(f.rows(t, child.ID)) + len(f.rows(t, cause.ID)); n != toldBefore || n != 2 {
		t.Errorf("%d notifications after the link, %d before, want one raise for each alarm", n, toldBefore)
	}
	for _, id := range []string{child.ID, cause.ID} {
		for _, row := range f.rows(t, id) {
			if row.Status == storage.NotificationSuppressed {
				t.Errorf("a related alarm's notification is held back: %+v", row)
			}
		}
	}
}

// An event that opened no alarm is linked to an alarm, whichever arrives first,
// and an event received after counts only within the notice gap.
func TestAnEventAndAnAlarmAreLinkedWhicheverArrivesFirst(t *testing.T) {
	t.Parallel()
	for _, eventFirst := range []bool{true, false} {
		name := "alarm first"
		if eventFirst {
			name = "event first"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newLinkFixture(t)
			f.rule(t, "no-signal-after-firmware", noSignalEvent, firmwareEvent)
			var alarm *storage.Alarm
			if eventFirst {
				f.event(t, "display-1", "test-firmware-changed", "firmware 2.1", 0)
				f.link(t)
				alarm = f.noSignal(t, "display-1")
			} else {
				alarm = f.noSignal(t, "display-1")
				f.link(t)
				f.event(t, "display-1", "test-firmware-changed", "firmware 2.1", 0)
			}
			f.event(t, "display-2", "test-firmware-changed", "another display's", 0)
			f.link(t)
			got := f.ofAlarm(t, alarm.ID, f.all)
			wantRelated(t, "the alarm", messages(got), "firmware 2.1")
			if len(got) == 1 && (got[0].AlarmID != "" || got[0].EventType != "test-firmware-changed") {
				t.Errorf("the other end is %+v, want an event that opened no alarm", got[0])
			}
			if back := f.related(t, "firmware 2.1"); len(back) != 1 {
				t.Errorf("the event is related to %q, want the alarm", back)
			}
		})
	}
}

// Of several, the nearest received before is linked, each event once a rule, and
// the server's receipt time counts, not the sender's clock.
func TestTheNearestEventReceivedBeforeIsLinked(t *testing.T) {
	t.Parallel()
	f := newLinkFixture(t)
	f.rule(t, "press-after-firmware", storage.CorrelationEvent{EventType: "test-button-pressed"}, firmwareEvent)
	// The sender's clocks say the opposite of the order of receipt.
	f.event(t, "display-1", "test-firmware-changed", "far", 0)
	f.event(t, "display-1", "test-firmware-changed", "near", 48*time.Hour)
	f.event(t, "display-1", "test-firmware-changed", "middle", -48*time.Hour)
	f.event(t, "display-1", "test-button-pressed", "pressed", 72*time.Hour)
	f.event(t, "display-1", "test-firmware-changed", "after", 0)
	f.received(t, "far", 8*time.Minute)
	f.received(t, "middle", 5*time.Minute)
	f.received(t, "near", time.Minute)
	f.link(t)
	wantRelated(t, "the press", f.related(t, "pressed"), "near")
	wantRelated(t, "the event received after", f.related(t, "after"))
	f.link(t)
	wantRelated(t, "the press, linked again", f.related(t, "pressed"), "near")
}

// Past the time limit nothing is linked, and after the event only the notice gap
// counts. A related event that commits late replaces a worse choice.
func TestTheTimeLimitAndTheNoticeGapBound(t *testing.T) {
	t.Parallel()
	f := newLinkFixture(t)
	f.rule(t, "press-after-firmware", storage.CorrelationEvent{EventType: "test-button-pressed"}, firmwareEvent,
		func(s *storage.CorrelationRuleSpec) { s.TimeLimit = time.Hour })
	f.event(t, "display-1", "test-button-pressed", "pressed", 0)
	f.event(t, "display-1", "test-firmware-changed", "too old", 0)
	f.event(t, "display-1", "test-firmware-changed", "too new", 0)
	f.received(t, "too old", 61*time.Minute)
	f.sql(t, `update event set received_at = received_at + interval '6 minutes' where message = 'too new'`)
	f.link(t)
	wantRelated(t, "the press", f.related(t, "pressed"))
	f.event(t, "display-1", "test-firmware-changed", "just after", 0)
	f.link(t)
	wantRelated(t, "the press, with one just after", f.related(t, "pressed"), "just after")
	f.event(t, "display-1", "test-firmware-changed", "long before", 0)
	f.received(t, "long before", 30*time.Minute)
	f.link(t)
	wantRelated(t, "the press, once one before turned up", f.related(t, "pressed"), "long before")
}

// Two servers matching at once make one link, and miss none.
func TestTwoMatchingPassesAtOnce(t *testing.T) {
	t.Parallel()
	f := newLinkFixture(t)
	f.rule(t, "press-after-firmware", storage.CorrelationEvent{EventType: "test-button-pressed"}, firmwareEvent)
	other, err := storage.NewPG(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(other.Close)
	f.link(t)
	var wg sync.WaitGroup
	for i := range 10 {
		f.event(t, "display-1", "test-firmware-changed", "firmware "+string(rune('a'+i)), 0)
		f.event(t, "display-1", "test-button-pressed", "press "+string(rune('a'+i)), 0)
		for _, gw := range []*storage.PG{f.gw, other} {
			wg.Go(func() {
				if err := gw.LinkRelated(f.ctx); err != nil {
					t.Error(err)
				}
			})
		}
	}
	wg.Wait()
	f.link(t)
	for i := range 10 {
		c := string(rune('a' + i))
		wantRelated(t, "press "+c, f.related(t, "press "+c), "firmware "+c)
	}
}

// same_system joins two components of one system, and a component shared by two
// systems is shown the events of both. Components that share none are not joined.
func TestSameSystemAndASharedComponent(t *testing.T) {
	t.Parallel()
	f := newLinkFixture(t)
	for _, s := range []string{"room-a", "room-b"} {
		if _, err := f.gw.CreateSystem(f.ctx, "", storage.SystemSpec{Name: s}, f.all, f.all, f.all); err != nil {
			t.Fatal(err)
		}
	}
	for s, members := range map[string][]string{"room-a": {"decoder-1", "display-1"}, "room-b": {"decoder-1", "display-2"}} {
		for _, c := range members {
			if err := f.gw.AddMember(f.ctx, "", s, c, f.all, f.all, f.all, f.all); err != nil {
				t.Fatal(err)
			}
		}
	}
	f.rule(t, "press-after-firmware", storage.CorrelationEvent{EventType: "test-button-pressed"}, firmwareEvent)
	f.event(t, "decoder-1", "test-firmware-changed", "decoder firmware", 0)
	f.event(t, "display-1", "test-button-pressed", "press in a", 0)
	f.event(t, "display-2", "test-button-pressed", "press in b", 0)
	f.event(t, "speaker-1", "test-button-pressed", "press elsewhere", 0)
	f.link(t)
	wantRelated(t, "the shared component's event", f.related(t, "decoder firmware"), "press in a", "press in b")
	wantRelated(t, "room a's press", f.related(t, "press in a"), "decoder firmware")
	wantRelated(t, "a press in no system of its", f.related(t, "press elsewhere"))
}

// A reader who may not open the other end is told the name of its component or
// system and nothing else, once however many of its events are linked, after the
// ends they may open (#4198).
func TestARelatedEventTheReaderMayNotOpenIsNamedOnly(t *testing.T) {
	t.Parallel()
	f := newLinkFixture(t)
	hall, err := f.gw.CreateSystem(f.ctx, "", storage.SystemSpec{Name: "room-a"}, f.all, f.all, f.all)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []string{"decoder-1", "display-1"} {
		if err := f.gw.AddMember(f.ctx, "", "room-a", c, f.all, f.all, f.all, f.all); err != nil {
			t.Fatal(err)
		}
	}
	f.sql(t, `update component set label = 'Lobby decoder' where name = 'decoder-1'`)
	f.sql(t, `update system set label = 'Hall A' where name = 'room-a'`)
	f.rule(t, "press-after-firmware", storage.CorrelationEvent{EventType: "test-button-pressed"}, firmwareEvent)
	f.event(t, "display-1", "test-firmware-changed", "display firmware", 0)
	f.event(t, "decoder-1", "test-button-pressed", "decoder press one", 0)
	f.event(t, "decoder-1", "test-button-pressed", "decoder press two", 0)
	if err := insertEvents(f.ctx, f.gw, []storage.EventWrite{{OwnerKind: "system", OwnerID: "room-a", Key: "test-button-pressed", Message: "hall press", TS: time.Now().UTC()}}); err != nil {
		t.Fatal(err)
	}
	f.link(t)

	decoder := storage.Related{Hidden: true, ComponentName: "decoder-1", ComponentLabel: "Lobby decoder"}
	system := storage.Related{Hidden: true, SystemName: "room-a", SystemLabel: "Hall A"}
	display, dec := f.comps["display-1"], f.comps["decoder-1"]
	read := func(components, systems scope.Set) ([]string, []storage.Related) {
		t.Helper()
		id := f.eventID(t, "display firmware")
		got, err := f.gw.ListRelated(f.ctx, nil, []int64{id}, components, systems)
		if err != nil {
			t.Fatal(err)
		}
		var open []string
		var hidden []storage.Related
		for _, r := range got.Events[id] {
			switch {
			case r.Hidden:
				hidden = append(hidden, r)
			case len(hidden) > 0:
				t.Errorf("%q comes after a hidden end", r.Message)
			default:
				open = append(open, r.Message)
			}
		}
		slices.Sort(open)
		return open, hidden
	}
	for _, c := range []struct {
		who                 string
		components, systems scope.Set
		open                []string
		hidden              []storage.Related
	}{
		{"the owner", f.all, f.all, []string{"decoder press one", "decoder press two", "hall press"}, nil},
		{"a reader of the display alone", scope.Set{IDs: []string{display}}, scope.Set{}, nil, []storage.Related{decoder, system}},
		{"a reader of both components", scope.Set{IDs: []string{display, dec}}, scope.Set{}, []string{"decoder press one", "decoder press two"}, []storage.Related{system}},
		{"a reader of the display and the system", scope.Set{IDs: []string{display}}, scope.Set{IDs: []string{hall.ID}}, []string{"hall press"}, []storage.Related{decoder}},
	} {
		open, hidden := read(c.components, c.systems)
		if !slices.Equal(open, c.open) || !slices.Equal(hidden, c.hidden) {
			t.Errorf("%s reads %v and hidden %+v, want %v and %+v", c.who, open, hidden, c.open, c.hidden)
		}
	}

	// From a system's own event, the component at the other end.
	id := f.eventID(t, "hall press")
	got, err := f.gw.ListRelated(f.ctx, nil, []int64{id}, scope.Set{}, scope.Set{IDs: []string{hall.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if want := []storage.Related{{Hidden: true, ComponentName: "display-1", ComponentLabel: got.Events[id][0].ComponentLabel}}; !slices.Equal(got.Events[id], want) {
		t.Errorf("a reader of the system alone is told %+v", got.Events[id])
	}
}

// The same for an alarm.
func TestARelatedAlarmNamesAnEndTheReaderMayNotOpen(t *testing.T) {
	t.Parallel()
	f := newLinkFixture(t)
	f.rule(t, "no-signal-after-firmware", noSignalEvent, firmwareEvent,
		func(s *storage.CorrelationRuleSpec) {
			s.Relationship = storage.CorrelationRelationship{Side: "upstream", Protocols: []string{"network"}}
		})
	f.event(t, "switch-1", "test-firmware-changed", "secret firmware", 0)
	alarm := f.noSignal(t, "display-1")
	f.link(t)
	if got := f.ofAlarm(t, alarm.ID, f.all); len(got) != 1 || got[0].Hidden || got[0].Message != "secret firmware" {
		t.Fatalf("the owner sees %+v, want the switch's event", got)
	}
	got := f.ofAlarm(t, alarm.ID, scope.Set{IDs: []string{f.comps["display-1"]}})
	if len(got) != 1 || got[0] != (storage.Related{Hidden: true, ComponentName: "switch-1", ComponentLabel: got[0].ComponentLabel}) {
		t.Errorf("a reader of the display alone is told %+v", got)
	}
}

// A rule links from when it is switched on, and a link stays when the rule goes
// off or is deleted. It goes when either end goes.
func TestALinkIsForNewEventsAndLastsAsLongAsItsEnds(t *testing.T) {
	t.Parallel()
	f := newLinkFixture(t)
	f.event(t, "display-1", "test-button-pressed", "old press", 0)
	f.event(t, "display-1", "test-firmware-changed", "old firmware", 0)
	f.rule(t, "press-after-firmware", storage.CorrelationEvent{EventType: "test-button-pressed"}, firmwareEvent)
	f.link(t)
	wantRelated(t, "a press from before the rule was on", f.related(t, "old press"))
	f.event(t, "display-1", "test-button-pressed", "new press", 0)
	f.link(t)
	wantRelated(t, "a new press", f.related(t, "new press"), "old firmware")
	f.enable(t, "press-after-firmware", false)
	f.link(t)
	f.event(t, "display-1", "test-button-pressed", "press while off", 0)
	f.link(t)
	wantRelated(t, "a press while the rule is off", f.related(t, "press while off"))
	wantRelated(t, "the link made before", f.related(t, "new press"), "old firmware")
	if err := f.gw.DeleteCorrelationRule(f.ctx, "", "press-after-firmware", storage.CorrelationInclude{Read: f.all}, f.all); err != nil {
		t.Fatal(err)
	}
	wantRelated(t, "the link once the rule is deleted", f.related(t, "new press"), "old firmware")
	f.sql(t, `delete from event where message = 'old firmware'`)
	wantRelated(t, "the link once the related event is gone", f.related(t, "new press"))
}

// A when narrows a related_to rule as it does any other, reading the values
// saved as the alarm opened and the components' types.
func TestARelatedRulesWhen(t *testing.T) {
	t.Parallel()
	f := newLinkFixture(t)
	f.rule(t, "holds", noSignalEvent, firmwareEvent, func(s *storage.CorrelationRuleSpec) {
		s.When = `event.value["signal-state"] == "absent" and related_event.type != "no-such-type"`
	})
	f.rule(t, "turns-away", storage.CorrelationEvent{EventType: "test-button-pressed"}, firmwareEvent, func(s *storage.CorrelationRuleSpec) {
		s.When = `related_event.product == "nothing-like-it"`
	})
	f.event(t, "display-1", "test-firmware-changed", "firmware", 0)
	f.event(t, "display-1", "test-button-pressed", "press", 0)
	alarm := f.noSignal(t, "display-1")
	f.link(t)
	got := f.ofAlarm(t, alarm.ID, f.all)
	wantRelated(t, "the alarm, whose saved value the when reads", messages(got), "firmware")
	wantRelated(t, "a press the when turns away", f.related(t, "press"))
}

// Changing a rule from caused_by to related_to previews like any other change,
// leaves the open alarms grouped, and the other way round groups only new ones.
func TestChangingARulesType(t *testing.T) {
	t.Parallel()
	f := newLinkFixture(t)
	for _, n := range []string{"connected-component-down", "upstream-network-lost", "source-down"} {
		f.enable(t, n, false)
	}
	f.rule(t, "signal-lost", noSignalEvent, storage.CorrelationEvent{SampleKey: correlate.ReachableKey}, func(s *storage.CorrelationRuleSpec) {
		s.Type = storage.CorrelationCausedBy
		s.Relationship = storage.CorrelationRelationship{Side: "upstream", Protocols: []string{"network"}}
	})
	cause := f.down(t, "switch-1")
	child := f.noSignal(t, "display-1")
	if a := f.alarm(t, "display-1", child.ID); a.RootAlarmID != cause.ID {
		t.Fatalf("the caused_by rule did not group: %+v", a)
	}
	to := storage.CorrelationRelatedTo
	change := storage.CorrelationRuleChange{Ref: "signal-lost", Patch: storage.CorrelationRulePatch{Type: &to}}
	preview, err := f.gw.PreviewCorrelationRule(f.ctx, change, f.all, nil)
	if err != nil {
		t.Fatal(err)
	}
	if preview.Open.Total != 1 || preview.Open.By[storage.CorrelationApart] != 1 {
		t.Errorf("the preview of caused_by to related_to says %+v, want the one alarm coming apart", preview.Open)
	}
	if _, err := f.gw.UpdateCorrelationRule(f.ctx, "", "signal-lost", change.Patch, storage.CorrelationInclude{Read: f.all}, f.all); err != nil {
		t.Fatal(err)
	}
	// An alarm opened from now on is not grouped by it.
	later := f.noSignal(t, "display-2")
	if a := f.alarm(t, "display-2", later.ID); a.Caused() {
		t.Errorf("a related_to rule grouped an alarm: %+v", a)
	}
	f.link(t)
	if got := f.ofAlarm(t, later.ID, f.all); len(got) != 1 || got[0].AlarmID != cause.ID {
		t.Errorf("the new alarm is related to %+v, want the switch's", got)
	}
	if a := f.alarm(t, "display-1", child.ID); a.RootAlarmID != cause.ID {
		t.Errorf("the open alarm came apart without the change including it: %+v", a)
	}
	// A related_to rule switched or edited keeps no earlier form: it grouped nothing.
	limit := time.Hour
	if _, err := f.gw.UpdateCorrelationRule(f.ctx, "", "signal-lost", storage.CorrelationRulePatch{TimeLimit: &limit}, storage.CorrelationInclude{Read: f.all}, f.all); err != nil {
		t.Fatal(err)
	}
	third := f.noSignal(t, "decoder-1")
	if a := f.alarm(t, "decoder-1", third.ID); a.Caused() {
		t.Errorf("an earlier form of a related_to rule grouped an alarm: %+v", a)
	}
}

// A caused_by rule is refused an event type and same_system, with why, and a
// related_to rule what it cannot read.
func TestWhatEachTypeOfRuleMayName(t *testing.T) {
	t.Parallel()
	f := newLinkFixture(t)
	ok := storage.CorrelationRuleSpec{Name: "x", Event: []storage.CorrelationEvent{noSignalEvent}, Related: []storage.CorrelationRelated{{CorrelationEvent: noSignalEvent}},
		Relationship: storage.CorrelationRelationship{Side: "upstream", Protocols: []string{"network"}}, TimeLimit: time.Minute, Type: storage.CorrelationCausedBy}
	for name, c := range map[string]struct {
		change func(*storage.CorrelationRuleSpec)
		says   string
	}{
		"an event type in caused_by": {func(s *storage.CorrelationRuleSpec) { s.Related[0].CorrelationEvent = firmwareEvent }, "Use type related_to"},
		"same_system in caused_by": {func(s *storage.CorrelationRuleSpec) {
			s.Relationship = storage.CorrelationRelationship{Side: "same_system"}
		}, "takes a connection"},
		"no relationship in caused_by": {func(s *storage.CorrelationRuleSpec) { s.Relationship = storage.CorrelationRelationship{} }, "side"},
		"both names": {func(s *storage.CorrelationRuleSpec) {
			s.Type, s.Event[0] = storage.CorrelationRelatedTo, storage.CorrelationEvent{SampleKey: correlate.SignalKey, EventType: "test-button-pressed"}
		}, "one of the two"},
		"an unknown event type": {func(s *storage.CorrelationRuleSpec) {
			s.Type, s.Event[0] = storage.CorrelationRelatedTo, storage.CorrelationEvent{EventType: "no-such"}
		}, "not a registered event type"},
		"a value of an event type": {func(s *storage.CorrelationRuleSpec) {
			s.Type, s.Related[0].CorrelationEvent, s.When = storage.CorrelationRelatedTo, firmwareEvent, `related_event.value["signal-state"] == "x"`
		}, "saved as an alarm opens"},
		"caused in related_to": {func(s *storage.CorrelationRuleSpec) {
			s.Type, s.Related[0].Caused = storage.CorrelationRelatedTo, new(true)
		}, "caused is read by a caused_by rule alone"},
		"protocols with same_system": {func(s *storage.CorrelationRuleSpec) {
			s.Type, s.Relationship = storage.CorrelationRelatedTo, storage.CorrelationRelationship{Side: "same_system", Protocols: []string{"network"}}
		}, "takes no protocols"},
	} {
		spec := ok
		spec.Event, spec.Related = slices.Clone(ok.Event), slices.Clone(ok.Related)
		c.change(&spec)
		_, err := f.gw.CreateCorrelationRule(f.ctx, "", spec, f.all, f.all)
		if !errors.Is(err, storage.ErrCorrelationRuleInvalid) || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v, want a refusal saying %q", name, err, c.says)
		}
	}
	// The issue's own example: no relationship means same_system.
	spec := storage.CorrelationRuleSpec{Name: "link-lost-after-firmware", Event: []storage.CorrelationEvent{{SampleKey: correlate.LinkKey}},
		Related: []storage.CorrelationRelated{{CorrelationEvent: firmwareEvent}}, TimeLimit: 10 * time.Minute, Type: storage.CorrelationRelatedTo}
	r, err := f.gw.CreateCorrelationRule(f.ctx, "", spec, f.all, f.all)
	if err != nil || r.Relationship.Side != storage.CorrelationSameSystem {
		t.Fatalf("the issue's example: %+v, %v, want side same_system", r, err)
	}
}

// The values a related_to rule's when reads are saved as an alarm opens, with no
// caused_by rule naming the key to do it.
func TestARelatedRulesWhenWithNoCausedByRuleOnItsKey(t *testing.T) {
	t.Parallel()
	f := newLinkFixture(t)
	f.sql(t, `update correlation_rule set enabled = false where type = 'caused_by'`)
	f.rule(t, "signal-after-firmware", noSignalEvent, firmwareEvent, func(s *storage.CorrelationRuleSpec) {
		s.When = `event.value["signal-state"] == "absent"`
	})
	f.event(t, "display-1", "test-firmware-changed", "firmware", 0)
	alarm := f.noSignal(t, "display-1")
	f.link(t)
	wantRelated(t, "the alarm", messages(f.ofAlarm(t, alarm.ID, f.all)), "firmware")
}

// A run of event ids with nothing in them, as a deleted component leaves, does
// not end the reading back a new rule does.
func TestANewRuleReadsPastAGapInTheEventIDs(t *testing.T) {
	t.Parallel()
	f := newLinkFixture(t)
	f.event(t, "display-1", "test-firmware-changed", "firmware", 0)
	f.sql(t, `select setval(pg_get_serial_sequence('event', 'id'), 50000)`)
	f.rule(t, "press-after-firmware", storage.CorrelationEvent{EventType: "test-button-pressed"}, firmwareEvent)
	f.event(t, "display-1", "test-button-pressed", "press", 0)
	f.link(t)
	wantRelated(t, "the press", f.related(t, "press"), "firmware")
}

// Events written before event.received_at was kept have none. A rule reads past
// them: it links none, and they do not stop it linking the ones that came after.
func TestEventsFromBeforeTheReceiveTimeAreNeverLinked(t *testing.T) {
	t.Parallel()
	f := newLinkFixture(t)
	f.event(t, "display-1", "test-firmware-changed", "old firmware", 0)
	f.event(t, "display-1", "test-button-pressed", "old press", 0)
	f.sql(t, `update event set received_at = null`)
	f.rule(t, "press-after-firmware", storage.CorrelationEvent{EventType: "test-button-pressed"}, firmwareEvent)
	f.link(t)
	f.event(t, "display-1", "test-firmware-changed", "firmware", 0)
	f.event(t, "display-1", "test-button-pressed", "press", 0)
	f.link(t)
	wantRelated(t, "the new press", f.related(t, "press"), "firmware")
	wantRelated(t, "the old press", f.related(t, "old press"))
}

// One event linked to by many lists the newest it may show, and no count of the
// rest.
func TestAnEventListsTheNewestOfWhatIsLinkedToIt(t *testing.T) {
	t.Parallel()
	f := newLinkFixture(t)
	f.rule(t, "press-after-firmware", storage.CorrelationEvent{EventType: "test-button-pressed"}, firmwareEvent)
	f.event(t, "display-1", "test-firmware-changed", "firmware", 0)
	for i := range 55 {
		f.event(t, "display-1", "test-button-pressed", fmt.Sprintf("press %02d", i), 0)
	}
	f.link(t)
	got := f.related(t, "firmware")
	if len(got) != 50 || !slices.Contains(got, "press 54") || slices.Contains(got, "press 04") {
		t.Errorf("the firmware change lists %d, %v", len(got), got)
	}
}
