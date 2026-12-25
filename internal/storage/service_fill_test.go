package storage_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A service fills a system's slot through the link that ties its record to the
// system (#3756), never by joining the system.

// fillRig is two meeting platforms and a recording service, and the systems a
// test makes for them to fill.
type fillRig struct{ *startRig }

func newFillRig(t *testing.T) *fillRig {
	r := &fillRig{newStartRig(t)}
	for name, componentType := range map[string]string{"ucc": "ucc-service", "ucc-b": "ucc-service", "recorder": "recording-service"} {
		r.serviceProduct(name+"-product", componentType)
		r.at(name, name+"-product", "")
	}
	return r
}

// serviceProduct makes a service product of a component type, with a driver
// whose records are matched.
func (r *fillRig) serviceProduct(name, componentType string) {
	r.t.Helper()
	_, err := r.gw.CreateDriver(r.ctx, "", storage.Driver{Name: name, Label: name, Version: "1.0.0", Spec: []byte(matchingSpec)})
	r.must(err)
	_, err = r.gw.CreateProduct(r.ctx, "", storage.Product{Name: name, Label: name, Kind: string(storage.ProductService), DriverID: &name, ComponentType: componentType})
	r.must(err)
}

// slot declares a slot on a system (or on a standard, as "standard/name").
func (r *fillRig) slot(owner, name string, capacity int, types ...string) {
	r.t.Helper()
	kind := "system"
	if std, ok := strings.CutPrefix(owner, "standard/"); ok {
		kind, owner = "standard", std
	}
	spec := storage.SystemSlotSpec{Name: name, Label: strings.ToUpper(name[:1]) + name[1:], AcceptedTypes: types}
	if capacity > 0 {
		spec.Capacity = &capacity
	}
	_, err := r.gw.SetSystemSlot(r.ctx, "", kind, owner, spec)
	r.must(err)
}

// room makes a system the service lists as record, holding a component that
// carries the record's ID, so the match proposes the link.
func (r *fillRig) room(name, record string) {
	r.t.Helper()
	r.at(name+"-bar", "", "")
	r.system(name, "", name+"-bar")
	r.says(name+"-bar", "ucc-room-id", record)
}

// manage links a service's record to a system by hand, and has the service
// report it: until it does, it fills nothing.
func (r *fillRig) manage(service, record, system string) *storage.Relationship {
	r.t.Helper()
	rel := r.unheard(service, record, system)
	r.reports(service, record)
	return rel
}

// reports is a batch of a service's that names the records.
func (r *fillRig) reports(service string, records ...string) {
	r.t.Helper()
	keys := make([]storage.IdentityKey, len(records))
	for i, v := range records {
		keys[i] = storage.IdentityKey{Key: "ucc-room-id", Value: v}
	}
	_, err := r.gw.ResolveRecordOwners(r.ctx, map[string][]storage.IdentityKey{r.ids[service]: keys})
	r.must(err)
}

// lists is a read of everything the service lists: a record left out is one it
// dropped.
func (r *fillRig) lists(service string, records ...string) {
	r.t.Helper()
	_, err := r.gw.LandBatch(r.ctx, storage.IngestBatch{BatchID: r.next(), Groups: []storage.IngestGroup{{
		Writer: storage.OutpostWriter(r.ids[service], "ep"), RecordRead: &storage.RecordReadWrite{Key: "ucc-room-id", Values: append([]string{}, records...)}}}})
	r.must(err)
}

// unheard links a record its service has yet to report.
func (r *fillRig) unheard(service, record, system string) *storage.Relationship {
	r.t.Helper()
	rel, err := r.gw.CreateRelationship(r.ctx, "", storage.RelationshipSpec{Type: "manages", Upstream: service, DownstreamKind: "system",
		Downstream: system, Key: "ucc-room-id", Value: record}, allRelScopes())
	r.must(err)
	return rel
}

// inSlots is what fills each slot of a system, as "slot: name name", in name
// order.
func (r *fillRig) inSlots(system string) string {
	r.t.Helper()
	slots, err := r.gw.EffectiveSlots(r.ctx, system, all, all)
	r.must(err)
	var out []string
	for _, s := range slots {
		if len(s.AssignedTo) > 0 {
			out = append(out, s.Name+": "+strings.Join(s.AssignedTo, " "))
		}
	}
	slices.Sort(out)
	return strings.Join(out, "; ")
}

func (r *fillRig) wantSlots(when, system, want string) {
	r.t.Helper()
	if got := r.inSlots(system); got != want {
		r.t.Errorf("%s: the slots of %s hold %q, want %q", when, system, got, want)
	}
}

// memberOf is whether a component is a member of a system.
func (r *fillRig) memberOf(component, system string) bool {
	return r.count(`select count(*) from membership_relationship where upstream_component_id = $1 and downstream_system_id = $2`, r.ids[component], r.ids[system]) > 0
}

// One approval links a system and fills the one slot that fits, and the item
// names that slot. With none that fits, two that do, or a slot that takes
// anything, it only links.
func TestApprovingALinkFillsTheOneSlotThatFits(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		slots map[string]string // slot, and the type it accepts ("" for anything)
		fills string
	}{
		"the service's own type": {map[string]string{"meetings": "ucc-service", "screen": "display"}, "meetings"},
		"a type above it":        {map[string]string{"platform": "service"}, "platform"},
		"none":                   {map[string]string{"recording": "recording-service"}, ""},
		"two":                    {map[string]string{"meetings": "ucc-service", "backup": "ucc-service"}, ""},
		"anything":               {map[string]string{"spare": ""}, ""},
		"anything beside one":    {map[string]string{"spare": "", "meetings": "ucc-service"}, "meetings"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newFillRig(t)
			r.room("briefing", "R1")
			for slot, accepts := range c.slots {
				if accepts == "" {
					r.slot("briefing", slot, 0)
				} else {
					r.slot("briefing", slot, 0, accepts)
				}
			}
			r.hears("ucc", "ucc-room-id", "R1")
			r.match()
			item := r.only("R1 fits briefing")
			var named string
			if s := item.Slots[r.ids["briefing"]]; s != nil {
				named = s.Name
			}
			if named != c.fills {
				t.Errorf("the item names slot %q, want %q", named, c.fills)
			}
			before := r.audits("update", "slot_fill")
			r.must(r.approve(item.ID, "").Err)
			r.wantLink("approved", "ucc", "R1", "briefing by proposal")
			want := ""
			if c.fills != "" {
				want = c.fills + ": ucc"
			}
			r.wantSlots("approved", "briefing", want)
			if r.memberOf("ucc", "briefing") {
				t.Error("the platform joined the system")
			}
			if n := r.audits("update", "slot_fill") - before; (n == 1) != (c.fills != "") {
				t.Errorf("%d audit rows for the fill", n)
			}
		})
	}
}

// A slot that pins the service's product fits it, with no type named, and one
// that pins another does not.
func TestASlotThatPinsTheServicesProductFits(t *testing.T) {
	t.Parallel()
	r := newFillRig(t)
	r.system("one", "")
	r.system("two", "")
	for system, product := range map[string]string{"one": "ucc-product", "two": "ucc-b-product"} {
		_, err := r.gw.SetSystemSlot(r.ctx, "", "system", system, storage.SystemSlotSpec{Name: "platform", PinnedProducts: []string{product}})
		r.must(err)
	}
	r.manage("ucc", "R1", "one")
	r.manage("ucc", "R2", "two")
	r.wantSlots("its product is pinned", "one", "platform: ucc")
	r.wantSlots("another's is", "two", "")
}

// An item read before its slot changed is refused as changed: a slot that no
// longer fits, one that fits now, and one another platform took.
func TestAnApprovalWhoseSlotChangedIsRefused(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(*fillRig){
		"the slot takes another kind": func(r *fillRig) { r.slot("briefing", "meetings", 1, "recording-service") },
		"a second slot fits":          func(r *fillRig) { r.slot("briefing", "backup", 1, "ucc-service") },
		"another platform took it":    func(r *fillRig) { r.manage("ucc-b", "B1", "briefing") },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newFillRig(t)
			r.room("briefing", "R1")
			r.slot("briefing", "meetings", 1, "ucc-service")
			r.hears("ucc", "ucc-room-id", "R1")
			r.match()
			item := r.only("R1 fits briefing")
			change(r)
			if err := r.approve(item.ID, "").Err; !errors.Is(err, storage.ErrApprovalChanged) {
				t.Fatalf("approved an item whose slot changed: %v", err)
			}
			r.wantLink("refused", "ucc", "R1", "")
			r.must(r.approve(r.only("read again").ID, "").Err)
			r.wantLink("read again and approved", "ucc", "R1", "briefing by proposal")
		})
	}
}

// Of several systems a record could be, each choice names the slot it would
// fill, and the one chosen is filled.
func TestEachChoiceNamesTheSlotItWouldFill(t *testing.T) {
	t.Parallel()
	r := newFillRig(t)
	r.room("east", "R1")
	r.room("west", "R1")
	r.slot("west", "meetings", 0, "ucc-service")
	r.hears("ucc", "ucc-room-id", "R1")
	r.match()
	item := r.only("two systems have it")
	if len(item.Slots) != 1 || item.Slots[r.ids["west"]] == nil || item.Slots[r.ids["west"]].Label != "Meetings" {
		t.Errorf("the choices' slots are %+v, want west's Meetings alone", item.Slots)
	}
	r.slot("east", "meetings", 0, "ucc-service")
	if err := r.approve(item.ID, r.ids["west"]).Err; !errors.Is(err, storage.ErrApprovalChanged) {
		t.Errorf("approved after a choice gained a slot: %v", err)
	}
	r.must(r.approve(r.only("read again").ID, r.ids["west"]).Err)
	r.wantSlots("chosen", "west", "meetings: ucc")
	r.wantSlots("not chosen", "east", "")
}

// With two platforms, the one whose link is approved fills the slot. A slot
// with room for one takes the first, and the second only links.
func TestThePlatformWhoseLinkIsApprovedFillsTheSlot(t *testing.T) {
	t.Parallel()
	r := newFillRig(t)
	r.system("open", "")
	r.system("single", "")
	r.slot("open", "meetings", 0, "ucc-service")
	r.slot("single", "meetings", 1, "ucc-service")
	r.manage("ucc-b", "B1", "open")
	r.wantSlots("the second platform's link", "open", "meetings: ucc-b")
	r.manage("ucc", "R1", "open")
	r.wantSlots("a slot with no limit", "open", "meetings: ucc-b ucc")
	r.manage("ucc-b", "B2", "single")
	r.manage("ucc", "R2", "single")
	r.wantSlots("a slot for one", "single", "meetings: ucc-b")
}

// Only a service fills a slot through a link: a component that manages a system
// some other way sits in it, or does not.
func TestAComponentThatIsNoServiceFillsNothingByItsLink(t *testing.T) {
	t.Parallel()
	r := newFillRig(t)
	r.system("briefing", "")
	r.slot("briefing", "control", 0, "generic-device")
	r.manage("codec-1", "R1", "briefing")
	r.wantSlots("a managing device", "briefing", "")
	r.must(r.gw.AssignSlot(r.ctx, "", "briefing", "control", "codec-1", all, all, all, all))
	r.wantSlots("assigned by hand", "briefing", "control: codec-1")
	if !r.memberOf("codec-1", "briefing") {
		t.Error("a device in a slot is not a member")
	}
}

// By hand, a service goes in through its link: with none it is refused, and
// with one it fills the slot and joins nothing. Taking it out leaves the link.
func TestAServiceIsAssignedThroughItsLink(t *testing.T) {
	t.Parallel()
	r := newFillRig(t)
	r.system("briefing", "")
	r.slot("briefing", "meetings", 0, "ucc-service")
	r.slot("briefing", "backup", 0, "ucc-service")
	assign := func(slot string) error {
		return r.gw.AssignSlot(r.ctx, "", "briefing", slot, "ucc", all, all, all, all)
	}
	var unlinked *storage.ServiceNotLinked
	if err := assign("meetings"); !errors.As(err, &unlinked) {
		t.Fatalf("assigned a service with no link: %v", err)
	}
	r.manage("ucc", "R1", "briefing")
	r.wantSlots("two fit, so only linked", "briefing", "")
	r.must(assign("backup"))
	r.must(assign("backup"))
	r.wantSlots("assigned by hand", "briefing", "backup: ucc")
	if r.memberOf("ucc", "briefing") {
		t.Error("the platform joined the system")
	}
	var held *storage.ComponentStaffedShortfall
	if err := assign("meetings"); !errors.As(err, &held) {
		t.Errorf("one service in two slots of a system: %v", err)
	}
	r.must(r.gw.UnassignSlot(r.ctx, "", "briefing", "backup", "ucc", all, all, all, all))
	r.wantSlots("taken out", "briefing", "")
	r.wantLink("taken out", "ucc", "R1", "briefing by hand")
}

// Ending a link ends its fill, audited. A link that moves takes the service out
// of the system it leaves and into the one it joins, and one that moves to a
// new ID of the same system leaves the slot as it was.
func TestAFillEndsWithItsLinkAndMovesWithIt(t *testing.T) {
	t.Parallel()
	r := newFillRig(t)
	r.room("east", "R1")
	r.room("west", "R9")
	for _, s := range []string{"east", "west"} {
		r.slot(s, "meetings", 0, "ucc-service")
	}
	link := r.manage("ucc", "R1", "east")
	r.wantSlots("linked", "east", "meetings: ucc")
	r.must(r.gw.EndRelationship(r.ctx, "", link.ID, allRelScopes()))
	r.wantSlots("ended", "east", "")
	if n := r.audits("delete", "slot_fill"); n != 1 {
		t.Errorf("%d audit rows for the ended fill, want 1", n)
	}

	r.manage("ucc", "R2", "east")
	r.says("east-bar", "ucc-room-id", "R0")
	r.says("west-bar", "ucc-room-id", "R2")
	r.hears("ucc", "ucc-room-id", "R2")
	r.match()
	r.must(r.approve(r.only("R2 moves to west").ID, "").Err)
	r.wantSlots("moved off", "east", "")
	r.wantSlots("moved to", "west", "meetings: ucc")

	r.slot("west", "backup", 0, "ucc-service")
	r.says("west-bar", "ucc-room-id", "R3")
	r.hears("ucc", "ucc-room-id", "R3")
	r.match()
	for _, a := range r.approvals(storage.ApprovalFilter{Kind: storage.ApprovalRePoint}, allApprovalScopes()) {
		r.must(r.approve(a.ID, "").Err)
	}
	r.wantLink("a new ID", "ucc", "R3", "west by proposal")
	r.wantSlots("a new ID keeps the slot", "west", "meetings: ucc")
}

// When a standard gains the slot, the links its systems already have fill it in
// that write. A later edit of the slot puts nobody back who was taken out.
func TestAStandardThatGainsTheSlotIsFilledByTheLinksThere(t *testing.T) {
	t.Parallel()
	r := newFillRig(t)
	_, err := r.gw.CreateStandard(r.ctx, "", storage.Standard{Name: "briefing-room", Label: "Briefing Room"})
	r.must(err)
	std := "briefing-room"
	for _, s := range []string{"one", "two", "three", "other"} {
		spec := storage.SystemSpec{Name: s}
		if s != "other" {
			spec.StandardID = &std
		}
		sys, err := r.gw.CreateSystem(r.ctx, "", spec, all, all, all)
		r.must(err)
		r.ids[s] = sys.ID
	}
	for record, s := range map[string]string{"R1": "one", "R2": "two", "R4": "other"} {
		r.manage("ucc", record, s)
	}
	r.slot("standard/briefing-room", "meetings", 0, "ucc-service")
	r.wantSlots("the standard gained it", "one", "meetings: ucc")
	r.wantSlots("the standard gained it", "two", "meetings: ucc")
	r.wantSlots("no link", "three", "")
	r.wantSlots("another standard", "other", "")

	r.must(r.gw.UnassignSlot(r.ctx, "", "two", "meetings", "ucc", all, all, all, all))
	label := "Meeting platform"
	_, err = r.gw.SetSystemSlot(r.ctx, "", "standard", "briefing-room", storage.SystemSlotSpec{Name: "meetings", Label: label})
	r.must(err)
	r.wantSlots("a label edit", "two", "")

	_, err = r.gw.UpdateSystem(r.ctx, "", "other", storage.SystemPatch{StandardID: &std}, all, all)
	r.must(err)
	r.wantSlots("a system that takes the standard", "other", "meetings: ucc")
	none := ""
	_, err = r.gw.UpdateSystem(r.ctx, "", "other", storage.SystemPatch{StandardID: &none}, all, all)
	r.must(err)
	r.wantSlots("and leaves it", "other", "")
	r.wantLink("and leaves it", "ucc", "R4", "other by hand")
}

// A slot for one, given to a system two platforms manage, takes the one that
// was linked first.
func TestTheOldestLinkFillsASlotForOne(t *testing.T) {
	t.Parallel()
	r := newFillRig(t)
	r.system("briefing", "")
	r.day(1)
	r.manage("ucc-b", "B1", "briefing")
	r.day(2)
	r.manage("ucc", "R1", "briefing")
	r.slot("briefing", "meetings", 1, "ucc-service")
	r.wantSlots("two linked", "briefing", "meetings: ucc-b")
}

// Deleting a service says how many systems it leaves with an empty slot, then
// ends its fills, audited. A slot another platform also fills is not empty.
func TestDeletingAServiceEmptiesItsSlots(t *testing.T) {
	t.Parallel()
	r := newFillRig(t)
	for _, s := range []string{"one", "two", "three"} {
		r.system(s, "")
		r.slot(s, "meetings", 0, "ucc-service")
		r.manage("ucc", "R-"+s, s)
	}
	r.manage("ucc-b", "B-three", "three")
	edits := storage.Edits{Components: all, Systems: all}
	lost, err := r.gw.PreviewDeleteComponent(r.ctx, "ucc", all, all, edits)
	r.must(err)
	if lost.EmptySlots != 2 {
		t.Errorf("the preview says %d systems will have an empty slot, want 2", lost.EmptySlots)
	}
	before := r.audits("delete", "slot_fill")
	r.must(r.gw.DeleteComponent(r.ctx, "", "ucc", all, all, edits))
	r.wantSlots("deleted", "one", "")
	r.wantSlots("deleted", "three", "meetings: ucc-b")
	if n := r.audits("delete", "slot_fill") - before; n != 3 {
		t.Errorf("%d audit rows for the ended fills, want 3", n)
	}
}

// Deleting a system a service fills a slot of takes the fill and the link.
func TestDeletingASystemAServiceFills(t *testing.T) {
	t.Parallel()
	r := newFillRig(t)
	r.system("briefing", "")
	r.slot("briefing", "meetings", 0, "ucc-service")
	r.manage("ucc", "R1", "briefing")
	r.must(r.gw.DeleteSystem(r.ctx, "", "briefing", all, all))
	if n := r.count(`select count(*) from slot_fill`) + r.count(`select count(*) from manages_relationship where ended_at is null`); n != 0 {
		t.Errorf("%d fills and links left", n)
	}
}

// Someone who can't open the service sees what it is called in the slot, and
// nothing that opens it. A component they can't open stays only counted.
func TestASlotNamesAServiceItsReaderCannotOpen(t *testing.T) {
	t.Parallel()
	r := newFillRig(t)
	r.system("briefing", "")
	r.slot("briefing", "meetings", 0, "ucc-service")
	r.slot("briefing", "control", 0, "generic-device")
	label := "UCC Platform"
	_, err := r.gw.UpdateComponent(r.ctx, "", "ucc", storage.ComponentPatch{Label: &label}, all, all)
	r.must(err)
	r.manage("ucc", "R1", "briefing")
	r.must(r.gw.AssignSlot(r.ctx, "", "briefing", "control", "codec-1", all, all, all, all))
	slots, err := r.gw.EffectiveSlots(r.ctx, "briefing", all, scope.Set{IDs: []string{r.ids["codec-2"]}})
	r.must(err)
	for _, s := range slots {
		want := []storage.SlotService{}
		if s.Name == "meetings" {
			want = []storage.SlotService{{Name: "ucc", Label: "UCC Platform"}}
		}
		if len(s.AssignedTo) != 0 || !slices.Equal(s.Services, want) || s.Assigned() != 1 {
			t.Errorf("%s names %v, services %+v of %d", s.Name, s.AssignedTo, s.Services, s.Assigned())
		}
	}
}

// settles evaluates every system due, as the server's tick does.
func (r *fillRig) settles() {
	r.t.Helper()
	_, err := r.gw.CalcTick(r.ctx)
	r.must(err)
}

// reads is a system's health and what it is impacted by, as "outage by ucc".
func (r *fillRig) reads(system string) string {
	r.t.Helper()
	rep, err := r.gw.SystemHealth(r.ctx, system, storage.HealthRange{}, all, all)
	r.must(err)
	if rep.Cause == "impacted" {
		return rep.Verdict + " by " + rep.RootComponentName
	}
	return rep.Verdict
}

// A platform that goes down marks the systems it fills a slot of, and no
// other, in that one write, without computing any system's health there. Their
// rules then read them impacted by it, under its one alarm, and they recover
// when it does. A second platform in the slot covers for it.
func TestAPlatformOutageReachesTheSystemsItFills(t *testing.T) {
	t.Parallel()
	r := newFillRig(t)
	for _, s := range []string{"one", "two", "covered", "linked", "apart"} {
		r.system(s, "")
	}
	for _, s := range []string{"one", "two", "covered"} {
		r.slot(s, "meetings", 0, "ucc-service")
	}
	for i, s := range []string{"one", "two", "covered", "linked"} {
		r.manage("ucc", "R"+string(rune('1'+i)), s)
	}
	r.manage("ucc-b", "B1", "covered")
	r.settles()
	alarm, err := r.gw.RaiseAlarm(r.ctx, "", "ucc", storage.AlarmSpec{Severity: "high", Message: "down", DedupKey: "down"})
	r.must(err)
	due := `select coalesce(string_agg(distinct s.name, ' ' order by s.name), '') from system_event_rule_due d join system s on s.id = d.system_id`
	var marked string
	r.must(r.conn.QueryRow(r.ctx, due).Scan(&marked))
	if marked != "covered one two" {
		t.Errorf("the alarm marked %q, want the systems it fills", marked)
	}
	r.settles()
	for s, want := range map[string]string{"one": "degraded by ucc", "two": "degraded by ucc", "covered": "healthy", "linked": "healthy", "apart": "healthy"} {
		if got := r.reads(s); got != want {
			t.Errorf("%s reads %q while the platform is down, want %q", s, got, want)
		}
	}
	if n := r.count(`select count(*) from alarm where system_id is not null and cleared_at is null and root_alarm_id is distinct from $1::uuid and severity <> 'warning'`, alarm.ID); n != 0 {
		t.Errorf("%d system alarms stand on their own, want each under the platform's", n)
	}
	r.must(r.gw.ClearAlarm(r.ctx, "", "ucc", alarm.ID))
	r.settles()
	for _, s := range []string{"one", "two"} {
		if got := r.reads(s); got != "healthy" {
			t.Errorf("%s reads %q once the platform is back", s, got)
		}
	}
}

// Taking a platform that is down out of a slot, or ending its link, ends what
// its outage did to the system: the slot is empty, which is a warning.
func TestAPlatformThatLeavesTakesItsOutageWithIt(t *testing.T) {
	t.Parallel()
	for name, leave := range map[string]func(*fillRig, *storage.Relationship){
		"taken out": func(r *fillRig, _ *storage.Relationship) {
			r.must(r.gw.UnassignSlot(r.ctx, "", "briefing", "meetings", "ucc", all, all, all, all))
		},
		"its link ended": func(r *fillRig, l *storage.Relationship) {
			r.must(r.gw.EndRelationship(r.ctx, "", l.ID, allRelScopes()))
		},
		"deleted": func(r *fillRig, _ *storage.Relationship) {
			r.must(r.gw.DeleteComponent(r.ctx, "", "ucc", all, all, storage.Edits{Components: all, Systems: all}))
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newFillRig(t)
			r.system("briefing", "")
			r.slot("briefing", "meetings", 0, "ucc-service")
			link := r.manage("ucc", "R1", "briefing")
			_, err := r.gw.RaiseAlarm(r.ctx, "", "ucc", storage.AlarmSpec{Severity: "high", Message: "down", DedupKey: "down"})
			r.must(err)
			r.settles()
			if got := r.reads("briefing"); got != "degraded by ucc" {
				t.Fatalf("briefing reads %q, want degraded by ucc", got)
			}
			leave(r, link)
			r.settles()
			if got := r.reads("briefing"); got != "healthy" {
				t.Errorf("briefing reads %q, want healthy", got)
			}
			if n := r.count(`select count(*) from alarm a join system_event_rule e on e.id = a.system_event_rule_id where a.cleared_at is null and e.name = 'system-incomplete' and a.system_id = $1`, r.ids["briefing"]); n != 1 {
				t.Errorf("%d warnings that the slot is empty, want 1", n)
			}
		})
	}
}

// A system's rule never reads a platform's own values as if the platform sat in
// the system: they say how the platform is. What a component in the same slot
// says, it reads.
func TestARuleReadsNoValueOfAServiceInASlot(t *testing.T) {
	t.Parallel()
	r := newFillRig(t)
	r.system("served", "")
	r.system("staffed", "")
	for _, s := range []string{"served", "staffed"} {
		r.slot(s, "source", 0, "ucc-service", "generic-device")
	}
	r.manage("ucc", "R1", "served")
	r.must(r.gw.AssignSlot(r.ctx, "", "staffed", "source", "codec-1", all, all, all, all))
	for _, s := range []string{"served", "staffed"} {
		_, err := r.gw.CreateSystemEventRule(r.ctx, "", storage.SystemEventRuleSpec{ComponentRead: all, SystemRead: all, SystemUpdate: all, VariableRead: all, Name: s + "-off", BindSystem: s,
			FireCriteria: new(`slot.source["power-state"] == "off"`), FireEventType: new("rule-fired"), Severity: new("high"), Message: new("off")}, all)
		r.must(err)
	}
	r.says("ucc", "power-state", "off")
	r.says("codec-1", "power-state", "off")
	r.settles()
	for s, want := range map[string]int{"served": 0, "staffed": 1} {
		if n := r.count(`select count(*) from alarm where system_id = $1 and message = 'off'`, r.ids[s]); n != want {
			t.Errorf("%s has %d alarms from the value, want %d", s, n, want)
		}
	}
}

// Filling a slot gives nobody a reach they did not have: what each kind of
// grant admits is the same before and after, for the platform and the system,
// and a person with the system alone still can't open the platform.
func TestAFilledSlotWidensNoGrant(t *testing.T) {
	t.Parallel()
	r := newFillRig(t)
	r.location("hq", "")
	r.room("briefing", "R1")
	r.system("annex", "hq")
	r.slot("briefing", "meetings", 0, "ucc-service")
	r.slot("annex", "meetings", 0, "ucc-service")
	grants := map[string]scope.Set{
		"the platform":            {IDs: []string{r.ids["ucc"]}},
		"the system":              {IDs: []string{r.ids["briefing"]}},
		"the system alone":        {SelfIDs: []string{r.ids["briefing"]}},
		"the location":            {LocationIDs: []string{r.ids["hq"]}},
		"a component in a system": {IDs: []string{r.ids["briefing-bar"]}},
	}
	var ids []string
	for _, id := range r.ids {
		ids = append(ids, id)
	}
	reach := func() map[string]string {
		out := map[string]string{}
		for name, set := range grants {
			for _, kind := range []string{"component", "system"} {
				got, err := r.gw.InScopeIDs(r.ctx, kind, ids, set)
				r.must(err)
				var names []string
				for n, id := range r.ids {
					if got[id] {
						names = append(names, n)
					}
				}
				slices.Sort(names)
				out[name+" / "+kind] = strings.Join(names, " ")
			}
		}
		return out
	}
	before := reach()
	r.manage("ucc", "R1", "briefing")
	r.manage("ucc", "R2", "annex")
	r.wantSlots("linked", "briefing", "meetings: ucc")
	r.wantSlots("linked", "annex", "meetings: ucc")
	for grant, now := range reach() {
		if now != before[grant] {
			t.Errorf("a grant on %s admits %q, and admitted %q before the slot was filled", grant, now, before[grant])
		}
	}
	if members, err := r.gw.ListMembers(r.ctx, "briefing", all, all); err != nil || len(members) != 1 {
		t.Errorf("briefing has members %+v (%v), want its one component", members, err)
	}
}

// A service linked twice to one system stays in its slot when the first link
// ends, and leaves it when the last does.
func TestAServiceStaysInItsSlotWhileAnyLinkStands(t *testing.T) {
	t.Parallel()
	r := newFillRig(t)
	r.system("briefing", "")
	r.slot("briefing", "meetings", 0, "ucc-service")
	first := r.manage("ucc", "R1", "briefing")
	second := r.manage("ucc", "R2", "briefing")
	r.wantSlots("two links", "briefing", "meetings: ucc")
	r.must(r.gw.EndRelationship(r.ctx, "", first.ID, allRelScopes()))
	r.wantSlots("first link ended", "briefing", "meetings: ucc")
	r.must(r.gw.EndRelationship(r.ctx, "", second.ID, allRelScopes()))
	r.wantSlots("last link ended", "briefing", "")
}

// The health report names a service its reader cannot open by name and label
// alone: its own health is not served (ADR-3869).
func TestTheHealthReportServesNoHealthOfAServiceItsReaderCannotOpen(t *testing.T) {
	t.Parallel()
	r := newFillRig(t)
	r.system("briefing", "")
	r.slot("briefing", "meetings", 0, "ucc-service")
	r.manage("ucc", "R1", "briefing")
	for _, tc := range []struct {
		name string
		read scope.Set
		want bool
	}{{"may read", all, true}, {"may not", scope.Set{IDs: []string{r.ids["ucc-b"]}}, false}} {
		rep, err := r.gw.SystemHealth(r.ctx, "briefing", storage.HealthRange{}, all, tc.read)
		r.must(err)
		var seen int
		for _, s := range rep.Slots {
			for _, sv := range s.Services {
				seen++
				if (sv.Health != "") != tc.want || (sv.ID != "") != tc.want {
					t.Errorf("%s: service %+v", tc.name, sv)
				}
			}
		}
		if seen != 1 {
			t.Errorf("%s: %d services", tc.name, seen)
		}
	}
}
