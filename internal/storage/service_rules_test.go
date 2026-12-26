package storage_test

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// What a service in a slot means when it fails (#3756): a rule of its own when it
// is down, and another when it works but no longer lists the system.

// alarmsOn is a system's open alarms from the shipped rules, as
// "rule[slot/member]", in name order.
func (r *fillRig) alarmsOn(system string) string {
	r.t.Helper()
	var out string
	r.must(r.conn.QueryRow(r.ctx, `select coalesce(string_agg(x.line, ' ' order by x.line), '') from (
		select e.name || '[' || coalesce(string_agg(s.slot_name || '/' || coalesce(c.name, ''), ',' order by s.slot_name, c.name), '') || ']' as line
		from alarm a join system_event_rule e on e.id = a.system_event_rule_id left join alarm_slot s on s.alarm_id = a.id left join component c on c.id = s.component_id
		where a.system_id = $1 and a.cleared_at is null group by a.id, e.name) x`, r.ids[system]).Scan(&out))
	return out
}

func (r *fillRig) want(when, system, health, alarms string) {
	r.t.Helper()
	if got := r.reads(system); got != health {
		r.t.Errorf("%s: %s reads %q, want %q", when, system, got, health)
	}
	if got := r.alarmsOn(system); got != alarms {
		r.t.Errorf("%s: %s holds %q, want %q", when, system, got, alarms)
	}
}

// served makes systems whose slot asks for a UCC service and which the platform
// "ucc" lists, by the records R1 on.
func (r *fillRig) served(systems ...string) {
	r.t.Helper()
	for i, s := range systems {
		r.system(s, "")
		r.slot(s, "meetings", 0, "ucc-service")
		r.manage("ucc", fmt.Sprintf("R%d", i+1), s)
	}
}

func (r *fillRig) down(component string) *storage.Alarm {
	r.t.Helper()
	a, err := r.gw.RaiseAlarm(r.ctx, "", component, storage.AlarmSpec{Severity: "high", Message: "down", DedupKey: "down"})
	r.must(err)
	return a
}

// A platform that works but stops listing one system degrades that system
// alone. The trouble is the system's own, its alarm names the slot, and the
// platform stays well. While the platform is down, nobody can say whom it
// lists, so a system it had not dropped has the outage's alarm alone, and one it
// had keeps its alarm beside it.
func TestAServiceThatDropsASystemDegradesThatSystemAlone(t *testing.T) {
	t.Parallel()
	const dropped, outage = "not-listed-by-needed-service[meetings/ucc]", "service-outage[meetings/ucc]"
	r := newFillRig(t)
	_, err := r.gw.UpdateComponent(r.ctx, "", "ucc", storage.ComponentPatch{Label: new("UCC Platform")}, all, all)
	r.must(err)
	r.served("kept", "dropped")
	r.settles()
	r.want("at first", "dropped", "healthy", "")

	r.lists("ucc", "R1")
	r.settles()
	r.want("once dropped", "dropped", "degraded", dropped)
	r.want("once the other was dropped", "kept", "healthy", "")
	if h, err := r.gw.ComponentHealth(r.ctx, r.ids["ucc"]); err != nil || h == "degraded" || h == "outage" {
		t.Errorf("the platform reads %q (%v), want nothing wrong with it", h, err)
	}
	rep, err := r.gw.SystemHealth(r.ctx, "dropped", storage.HealthRange{}, all, all)
	r.must(err)
	if s := rep.Slots[0]; s.Satisfying != 0 || s.Healthy != 0 || len(s.Down) != 0 || len(s.Services) != 1 || s.Services[0].Presence != "missing" {
		t.Errorf("its slot reads %+v, want one service, missing, and none working or down", s)
	}
	if rep.Cause != "own" || !strings.HasSuffix(rep.Reason, "A service this system needs no longer lists it") {
		t.Errorf("it reads %q, caused by %q", rep.Reason, rep.Cause)
	}

	// The alarm names the platform, also to someone who can read the system alone,
	// who gets no id to open it by.
	if a := rep.Alarms; len(a) != 1 || len(a[0].Slots) != 1 || a[0].Slots[0].ComponentLabel != "UCC Platform" || a[0].Slots[0].ComponentID != r.ids["ucc"] {
		t.Errorf("its alarms are %+v, want one that names the platform", a)
	}
	rep, err = r.gw.SystemHealth(r.ctx, "dropped", storage.HealthRange{}, all, scope.Set{})
	r.must(err)
	if a := rep.Alarms; len(a) != 1 || len(a[0].Slots) != 1 || a[0].Slots[0].ComponentLabel != "UCC Platform" || a[0].Slots[0].ComponentID != "" {
		t.Errorf("without access to the platform its alarms are %+v, want its name and no id", a)
	}

	alarm := r.down("ucc")
	r.settles()
	r.want("once the platform is down too", "dropped", "degraded", dropped+" "+outage)
	r.want("once the platform is down", "kept", "degraded by ucc", outage)
	if rep, err = r.gw.SystemHealth(r.ctx, "kept", storage.HealthRange{}, all, all); err != nil || !strings.HasSuffix(rep.Reason, "A service this system needs is down") {
		t.Errorf("a system whose platform is down reads %q (%v)", rep.Reason, err)
	}
	r.must(r.gw.ClearAlarm(r.ctx, "", "ucc", alarm.ID))
	r.settles()
	r.want("once the platform is back", "dropped", "degraded", dropped)
	r.want("once the platform is back", "kept", "healthy", "")

	r.reports("ucc", "R2")
	r.settles()
	r.want("once listed again", "dropped", "healthy", "")
}

// While the platform is down nobody can say whether it lists the system again, so
// its alarm waits (#3756). It is one alarm from the drop to the day the platform
// lists the system, with one message that it opened and one that it cleared.
func TestADroppedSystemsAlarmWaitsOutThePlatformsOutage(t *testing.T) {
	t.Parallel()
	const dropped, outage = "not-listed-by-needed-service[meetings/ucc]", "service-outage[meetings/ucc]"
	r := newFillRig(t)
	_, err := r.gw.CreateNotificationTarget(r.ctx, "", storage.NotificationTargetSpec{Name: "ops-chat", Kind: storage.ChannelWebhook, URL: "https://hooks.example.com/x"}, all, storage.SecretUse{}, storage.PeopleUse{})
	r.must(err)
	_, err = r.gw.CreateActionRule(r.ctx, "", storage.ActionRuleSpec{Name: "tell", On: []string{"raised", "cleared"}, When: `rule == "not-listed-by-needed-service"`, Targets: []string{"ops-chat"}}, all)
	r.must(err)
	r.served("listed-again", "taken-out", "never-dropped")
	r.settles()
	r.lists("ucc", "R3")
	r.settles()
	// told is the alarms and messages the rule has made for a system so far.
	told := func(when, system, want string) {
		t.Helper()
		var got string
		r.must(r.conn.QueryRow(r.ctx, `select (select count(*) from alarm a join system_event_rule e on e.id = a.system_event_rule_id where a.system_id = $1 and e.name = 'not-listed-by-needed-service')
			|| ' alarm: ' || coalesce((select string_agg(n.transition, ' ' order by n.id) from notification n join alarm a on a.id = n.alarm_id where a.system_id = $1), '')`, r.ids[system]).Scan(&got))
		if got != want {
			t.Errorf("%s: %s has %q, want %q", when, system, got, want)
		}
	}
	both := []string{"listed-again", "taken-out"}
	for _, s := range both {
		r.want("dropped", s, "degraded", dropped)
	}
	alarm := r.down("ucc")
	r.settles()
	for _, s := range both {
		r.want("the platform down", s, "degraded", dropped+" "+outage)
		told("the platform down", s, "1 alarm: raised")
	}
	// It never opens while the platform is down.
	r.want("the platform down", "never-dropped", "degraded by ucc", outage)
	r.must(r.gw.UnassignSlot(r.ctx, "", "taken-out", "meetings", "ucc", all, all, all, all))
	r.settles()
	r.want("taken out of the slot while it is down", "taken-out", "healthy", "system-incomplete[meetings/]")
	told("taken out of the slot while it is down", "taken-out", "1 alarm: raised cleared")

	r.must(r.gw.ClearAlarm(r.ctx, "", "ucc", alarm.ID))
	r.settles()
	r.want("back, and still not listing it", "listed-again", "degraded", dropped)
	told("back, and still not listing it", "listed-again", "1 alarm: raised")
	r.lists("ucc", "R1", "R3")
	r.settles()
	r.want("listed again", "listed-again", "healthy", "")
	told("listed again", "listed-again", "1 alarm: raised cleared")
	r.want("all well", "never-dropped", "healthy", "")
	told("all well", "never-dropped", "0 alarm: ")
}

// A second platform that covers the slot ends the alarm, whatever the first one is
// doing: the slot has the working service it needs.
func TestASecondPlatformEndsTheAlarmOfADroppedSystem(t *testing.T) {
	t.Parallel()
	r := newFillRig(t)
	r.served("briefing")
	r.settles()
	r.lists("ucc")
	r.settles()
	r.down("ucc")
	r.settles()
	r.want("dropped, then down", "briefing", "degraded", "not-listed-by-needed-service[meetings/ucc] service-outage[meetings/ucc]")
	r.manage("ucc-b", "B1", "briefing")
	r.settles()
	r.want("covered by the other", "briefing", "healthy", "")
}

// A link its service never reported leaves the slot empty: a Warning, and no
// change of health. The first report fills it.
func TestALinkNeverReportedLeavesTheSlotEmpty(t *testing.T) {
	t.Parallel()
	r := newFillRig(t)
	r.system("briefing", "")
	r.slot("briefing", "meetings", 0, "ucc-service")
	r.unheard("ucc", "R1", "briefing")
	r.settles()
	r.want("before it reports", "briefing", "healthy", "system-incomplete[meetings/]")
	r.down("ucc")
	r.settles()
	r.want("while the platform is down", "briefing", "healthy", "system-incomplete[meetings/]")
	slot := func(presence string, assigned int) {
		t.Helper()
		slots, err := r.gw.EffectiveSlots(r.ctx, "briefing", all, all)
		r.must(err)
		rep, err := r.gw.SystemHealth(r.ctx, "briefing", storage.HealthRange{}, all, all)
		r.must(err)
		for from, s := range map[string][]storage.SlotService{"slots": slots[0].Services, "health": rep.Slots[0].Services} {
			if len(s) != 1 || s[0].Name != "ucc" || s[0].Presence != presence {
				t.Errorf("the %s read has %+v, want ucc, %s", from, s, presence)
			}
		}
		if slots[0].Assigned() != assigned || slots[0].Understaffed() != 1-assigned {
			t.Errorf("%d assigned and %d short while it reads %s, want %d", slots[0].Assigned(), slots[0].Understaffed(), presence, assigned)
		}
		// Someone who can't open the service is told its name alone, and only once it
		// counts as in the slot.
		slots, err = r.gw.EffectiveSlots(r.ctx, "briefing", all, scope.Set{})
		r.must(err)
		rep, err = r.gw.SystemHealth(r.ctx, "briefing", storage.HealthRange{}, all, scope.Set{})
		r.must(err)
		for from, s := range map[string][]storage.SlotService{"slots": slots[0].Services, "health": rep.Slots[0].Services} {
			if len(s) != assigned || assigned == 1 && (s[0].Name != "ucc" || s[0].Presence != "" || s[0].ID != "") {
				t.Errorf("without access to the platform the %s read has %+v, want %d by name alone", from, s, assigned)
			}
		}
	}
	slot("never_reported", 0)
	r.reports("ucc", "R1")
	r.settles()
	r.want("once it reports, still down", "briefing", "degraded by ucc", "service-outage[meetings/ucc]")
	slot("unknown", 1)
}

// What losing a service means is changed for one standard, or for one system,
// and nothing else: a dead display takes its system down everywhere.
func TestRaisingAServicesRuleLeavesTheDisplaysAlone(t *testing.T) {
	t.Parallel()
	for _, rule := range []string{"service-outage", "not-listed-by-needed-service"} {
		t.Run(rule, func(t *testing.T) {
			t.Parallel()
			r := newFillRig(t)
			_, err := r.gw.CreateStandard(r.ctx, "", storage.Standard{Name: "boardroom", Label: "Boardroom"})
			r.must(err)
			systems := []string{"on-the-standard", "on-its-own", "as-shipped"}
			r.served(systems...)
			for i, s := range systems {
				r.slot(s, "display", 0, "generic-device")
				r.must(r.gw.AssignSlot(r.ctx, "", s, "display", fmt.Sprintf("codec-%d", i+1), all, all, all, all))
			}
			std := "boardroom"
			_, err = r.gw.UpdateSystem(r.ctx, "", "on-the-standard", storage.SystemPatch{StandardID: &std}, all, all)
			r.must(err)
			for _, at := range []storage.SystemEventRuleBindingSpec{{Standard: "boardroom"}, {System: "on-its-own"}} {
				at.Overrides = storage.SystemEventRuleOverrides{Severity: new("high")}
				_, err := r.gw.CreateSystemEventRuleBinding(r.ctx, "", rule, at, all, all, all)
				r.must(err)
			}
			var alarm *storage.Alarm
			by := ""
			if rule == "service-outage" {
				alarm, by = r.down("ucc"), " by ucc"
			} else {
				r.lists("ucc")
			}
			r.settles()
			for s, want := range map[string]string{"on-the-standard": "outage" + by, "on-its-own": "outage" + by, "as-shipped": "degraded" + by} {
				if got := r.reads(s); got != want {
					t.Errorf("%s reads %q while its service fails, want %q", s, got, want)
				}
			}
			if alarm != nil {
				r.must(r.gw.ClearAlarm(r.ctx, "", "ucc", alarm.ID))
			} else {
				r.reports("ucc", "R1", "R2", "R3")
			}
			for i := range systems {
				r.down(fmt.Sprintf("codec-%d", i+1))
			}
			r.settles()
			for _, s := range systems {
				if got := r.reads(s); got != "outage" {
					t.Errorf("%s reads %q with a dead display, want outage", s, got)
				}
			}
		})
	}
}

// A service an earlier release put in a slot as a member keeps its place, and is
// read by the service's rule. So is one that is a member in no slot.
func TestAServiceThatIsAMemberDegradesItsSystem(t *testing.T) {
	t.Parallel()
	r := newFillRig(t)
	for _, s := range []string{"in-a-slot", "in-none"} {
		r.system(s, "")
		_, err := r.conn.Exec(r.ctx, `insert into membership_relationship (upstream_component_id, downstream_system_id, by) values ($1, $2, 'hand')`, r.ids["ucc"], r.ids[s])
		r.must(err)
	}
	r.slot("in-a-slot", "meetings", 0, "ucc-service")
	_, err := r.conn.Exec(r.ctx, `insert into slot_fill (system_id, slot_id, membership_relationship_id, position)
		select r.system_id, r.id, m.id, 1 from system_slot r join membership_relationship m on m.downstream_system_id = r.system_id`)
	r.must(err)
	r.down("ucc")
	r.settles()
	r.want("while it is down", "in-a-slot", "degraded", "service-outage[meetings/ucc]")
	r.want("while it is down", "in-none", "degraded", "service-outage[/ucc]")
}

// What kind of thing a member is decides which rule reads it, so a product that
// becomes a service, or a component that takes such a product, moves its systems.
func TestAMembersProductKindMovesItsRule(t *testing.T) {
	t.Parallel()
	r := newFillRig(t)
	_, err := r.gw.CreateProduct(r.ctx, "", storage.Product{Name: "box", Label: "Box", Kind: string(storage.ProductDevice), ComponentType: "generic-device"})
	r.must(err)
	r.at("box-1", "box", "")
	r.system("briefing", "", "box-1")
	r.down("box-1")
	r.settles()
	r.want("as a device", "briefing", "outage", "component-outage[/box-1]")
	service, device := string(storage.ProductService), "generic-device"
	_, err = r.gw.UpdateProduct(r.ctx, "", "box", storage.ProductPatch{Kind: &service})
	r.must(err)
	r.settles()
	r.want("once its product is a service", "briefing", "degraded", "service-outage[/box-1]")
	_, err = r.gw.UpdateComponent(r.ctx, "", "box-1", storage.ComponentPatch{ProductName: &device}, all, all)
	r.must(err)
	r.settles()
	r.want("once it takes a device's product", "briefing", "outage", "component-outage[/box-1]")
}

// Criteria that read what is wrong with a service are held to the writer's read
// of it, as those that read a component's are.
func TestCriteriaReadingAServiceAreHeldToItsRead(t *testing.T) {
	t.Parallel()
	r := newFillRig(t)
	r.served("briefing")
	fire := `any(slots, any(.members, .alarm_effect == "outage"))`
	for who, c := range map[string]struct {
		read    scope.Set
		refused bool
	}{"can't read it": {scope.Set{IDs: []string{r.ids["codec-1"]}}, true}, "can read it": {scope.Set{IDs: []string{r.ids["ucc"]}}, false}} {
		_, err := r.gw.CreateSystemEventRuleBinding(r.ctx, "", "service-outage", storage.SystemEventRuleBindingSpec{System: "briefing",
			Overrides: storage.SystemEventRuleOverrides{FireCriteria: &fire}}, all, all, c.read)
		if errors.Is(err, storage.ErrSystemEventRuleCriteriaForbidden) != c.refused || (!c.refused && err != nil) {
			t.Errorf("someone who %s: %v, want refused %v", who, err, c.refused)
		}
	}
}

// Acknowledging or snoozing a service's alarm names the page of each system it
// fills a slot of, whose alarms list it.
func TestActingOnAServicesAlarmPublishesTheSystemsItFills(t *testing.T) {
	t.Parallel()
	r := newFillRig(t)
	r.served("one", "two")
	r.system("linked", "")
	r.manage("ucc", "R9", "linked")
	alarm := r.down("ucc")
	r.settles()
	defer r.gw.ViewTail().FollowChanges()()
	want := []string{"component:" + r.ids["ucc"], "system:" + r.ids["one"], "system:" + r.ids["two"]}
	slices.Sort(want)
	for what, act := range map[string]func() error{
		"acknowledge": func() error { _, err := r.gw.AcknowledgeAlarm(r.ctx, "", "ucc", alarm.ID); return err },
		"snooze":      func() error { _, err := r.gw.SnoozeAlarm(r.ctx, "", "ucc", alarm.ID, time.Hour); return err },
	} {
		cursor := r.gw.ViewTail().Cursor()
		r.must(act())
		got, _ := changesSince(t, r.gw, cursor)
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("%s named %v, want %v", what, got, want)
		}
	}
}

// A message about a system's alarm names the service behind it, by its label, and
// never a component: a person who is told may not be allowed to see that one.
func TestAMessageNamesTheServiceBehindASystemsAlarm(t *testing.T) {
	t.Parallel()
	r := newFillRig(t)
	_, err := r.gw.UpdateComponent(r.ctx, "", "ucc", storage.ComponentPatch{Label: new("UCC Platform")}, all, all)
	r.must(err)
	_, err = r.gw.CreateNotificationTarget(r.ctx, "", storage.NotificationTargetSpec{Name: "ops-chat", Kind: storage.ChannelWebhook, URL: "https://hooks.example.com/x"}, all, storage.SecretUse{}, storage.PeopleUse{})
	r.must(err)
	_, err = r.gw.CreateActionRule(r.ctx, "", storage.ActionRuleSpec{Name: "tell", On: []string{"raised"}, When: `system != ""`, Targets: []string{"ops-chat"}}, all)
	r.must(err)
	r.served("dropped")
	r.at("panel", "", "")
	r.system("dark", "", "panel")
	r.slot("dark", "display", 0)
	r.must(r.gw.AssignSlot(r.ctx, "", "dark", "display", "panel", all, all, all, all))
	r.settles()
	r.lists("ucc")
	_, _, err = r.gw.ExportRaiseSystemAlarm(r.ctx, r.ids["dark"], storage.SystemAlarmSpec{Severity: "high", Message: "No picture", DedupKey: "standard-rule:test",
		Slots: []storage.AlarmSlot{{Slot: "display", ComponentID: r.ids["panel"]}}})
	r.must(err)
	r.settles()
	for system, want := range map[string]string{
		"dropped": "[Average] dropped: A service this system needs no longer lists it on UCC Platform",
		"dark":    "[High] dark: No picture",
	} {
		var got string
		r.must(r.conn.QueryRow(r.ctx, `select coalesce(string_agg(n.subject, ' | ' order by n.subject), '') from notification n join alarm a on a.id = n.alarm_id where a.system_id = $1`, r.ids[system]).Scan(&got))
		if got != want {
			t.Errorf("the message about %s is %q, want %q", system, got, want)
		}
	}
}

// A service linked twice to one system, as when its record was made again under a
// new id, has dropped the system only when it lists it under neither (#3756). The
// rules, the slot and the health report agree, whichever link holds the fill, and
// they still do once that link ends.
func TestAServiceDropsASystemOnlyWhenNoLinkIsListed(t *testing.T) {
	t.Parallel()
	const dropped = "not-listed-by-needed-service[meetings/ucc]"
	r := newFillRig(t)
	r.system("briefing", "")
	r.slot("briefing", "meetings", 0, "ucc-service")
	first := r.manage("ucc", "R1", "briefing")
	second := r.unheard("ucc", "R2", "briefing")
	want := func(when, health, alarms, presence string) {
		t.Helper()
		r.settles()
		r.want(when, "briefing", health, alarms)
		slots, err := r.gw.EffectiveSlots(r.ctx, "briefing", all, all)
		r.must(err)
		rep, err := r.gw.SystemHealth(r.ctx, "briefing", storage.HealthRange{}, all, all)
		r.must(err)
		for from, s := range map[string][]storage.SlotService{"slots": slots[0].Services, "health": rep.Slots[0].Services} {
			if len(s) != 1 || s[0].Presence != presence {
				t.Errorf("%s: the %s read has %+v, want one service, %s", when, from, s, presence)
			}
		}
	}
	want("with one listed and one never reported", "healthy", "", "live")
	r.lists("ucc")
	want("the listed one gone, the other never reported", "degraded", dropped, "missing")
	r.reports("ucc", "R2")
	want("the other reported", "healthy", "", "live")
	r.lists("ucc", "R1")
	want("the first listed and the other gone", "healthy", "", "live")
	r.lists("ucc")
	want("neither listed", "degraded", dropped, "missing")
	r.lists("ucc", "R1")
	want("the first listed again", "healthy", "", "live")
	r.must(r.gw.EndRelationship(r.ctx, "", first.ID, allRelScopes()))
	want("the listed one ended", "degraded", dropped, "missing")
	r.lists("ucc", "R2")
	want("the one that is left listed", "healthy", "", "live")
	r.must(r.gw.EndRelationship(r.ctx, "", second.ID, allRelScopes()))
	r.settles()
	r.want("both ended", "briefing", "healthy", "system-incomplete[meetings/]")
}

// The fill is the older link's. When the other one ends, or is heard for the first
// time, the rules read it all the same.
func TestALinkThatHoldsNoFillStillMarksItsSystem(t *testing.T) {
	t.Parallel()
	const dropped = "not-listed-by-needed-service[meetings/ucc]"
	r := newFillRig(t)
	r.system("briefing", "")
	r.slot("briefing", "meetings", 0, "ucc-service")
	r.manage("ucc", "R1", "briefing")
	second := r.manage("ucc", "R2", "briefing")
	r.lists("ucc", "R2")
	r.settles()
	r.want("only the second listed", "briefing", "healthy", "")
	r.must(r.gw.EndRelationship(r.ctx, "", second.ID, allRelScopes()))
	r.settles()
	r.want("the second ended", "briefing", "degraded", dropped)
	r.manage("ucc", "R3", "briefing")
	r.settles()
	r.want("a third linked and listed", "briefing", "healthy", "")
}
