package storage_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A system fills a slot on another system through its membership (#3636).

// plainSystem makes a system with no parent and returns its id.
func (f *sysAlarmFixture) plainSystem(t *testing.T, name string) string {
	t.Helper()
	s, err := f.gw.CreateSystem(f.ctx, "", storage.SystemSpec{Name: name}, f.all, f.all, f.all)
	if err != nil {
		t.Fatal(err)
	}
	return s.ID
}

// systemSlot gives a system a slot that holds systems.
func (f *sysAlarmFixture) systemSlot(t *testing.T, system, slot string) {
	t.Helper()
	if _, err := f.gw.SetSystemSlot(f.ctx, "", "system", system, storage.SystemSlotSpec{
		Name: slot, Quorum: new(0), Holds: "systems"}); err != nil {
		t.Fatal(err)
	}
}

// A child system fills a slot on any system the caller may write: it need not
// sit inside it. Filling makes it a member of that system, and taking it out
// of the slot ends the membership. system:update on both is still needed.
func TestASystemFillsASlotOnAnySystemTheCallerMayWrite(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	f.childRoom(t)
	elsewhere := f.plainSystem(t, "elsewhere")
	if err := f.gw.AssignChildSystem(f.ctx, "", "room-101", "codecs", "elsewhere", f.all, f.all); err != nil {
		t.Fatalf("a system outside room-101 filling its slot = %v, want filled", err)
	}
	if got := f.rows(t, `select s.name from membership_relationship m join system s on s.id = m.downstream_system_id
		where m.upstream_system_id = $1::uuid`, elsewhere); strings.Join(got, ",") != "room-101" {
		t.Fatalf("elsewhere is a member of %v, want room-101", got)
	}
	slot := effectiveSlot(t, f, "codecs")
	if strings.Join(slot.AssignedTo, ",") != "codec-a,elsewhere" {
		t.Fatalf("the codecs slot is filled by %v, want codec-a and elsewhere", slot.AssignedTo)
	}
	f.plainSystem(t, "outside")
	parentOnly := scope.Set{SelfIDs: []string{f.sysID}}
	if err := f.gw.AssignChildSystem(f.ctx, "", "room-101", "codecs", "outside", f.all, parentOnly); !errors.Is(err, storage.ErrSystemForbidden) {
		t.Fatalf("filling with system:update on room-101 alone = %v, want forbidden", err)
	}
	if err := f.gw.UnassignChildSystem(f.ctx, "", "room-101", "codecs", "elsewhere", f.all, f.all); err != nil {
		t.Fatal(err)
	}
	if got := f.rows(t, `select id::text from membership_relationship where upstream_system_id = $1::uuid`, elsewhere); len(got) != 0 {
		t.Fatalf("elsewhere is still a member of something after leaving the slot: %v", got)
	}
}

// A loop of members is refused at any depth, with a plain reason naming the
// two systems: A in B and B in A, A in B in C and C in A, and a system in its
// own slot.
func TestALoopOfMembersIsRefused(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	for _, n := range []string{"sys-a", "sys-b", "sys-c"} {
		f.plainSystem(t, n)
		f.systemSlot(t, n, "parts")
	}
	if err := f.gw.AssignChildSystem(f.ctx, "", "sys-b", "parts", "sys-a", f.all, f.all); err != nil {
		t.Fatalf("sys-a into sys-b = %v", err)
	}
	var loop *storage.MembershipLoopError
	err := f.gw.AssignChildSystem(f.ctx, "", "sys-a", "parts", "sys-b", f.all, f.all)
	if !errors.As(err, &loop) {
		t.Fatalf("sys-b into sys-a while sys-a is in sys-b = %v, want refused as a loop", err)
	}
	if want := "sys-a is already a member of sys-b"; !strings.Contains(err.Error(), want) {
		t.Fatalf("the loop reads %q, want it to say %q", err.Error(), want)
	}
	if err := f.gw.AssignChildSystem(f.ctx, "", "sys-c", "parts", "sys-b", f.all, f.all); err != nil {
		t.Fatalf("sys-b into sys-c = %v", err)
	}
	if err := f.gw.AssignChildSystem(f.ctx, "", "sys-a", "parts", "sys-c", f.all, f.all); !errors.As(err, &loop) {
		t.Fatalf("sys-c into sys-a while sys-a is in sys-b in sys-c = %v, want refused as a loop", err)
	}
	if err := f.gw.AssignChildSystem(f.ctx, "", "sys-a", "parts", "sys-a", f.all, f.all); !errors.As(err, &loop) {
		t.Fatalf("sys-a into its own slot = %v, want refused as a loop", err)
	}
	if got := f.rows(t, `select count(*)::text from membership_relationship where upstream_system_id is not null`); got[0] != "2" {
		t.Fatalf("%s system memberships after the refusals, want 2", got[0])
	}
}

// Deleting a system takes the fills on its own slots and the memberships
// where it is the downstream; the systems that filled them stay. Deleting a
// system or a component that fills a slot ends its fills in the same
// transaction (#3755), so its own admin is never stuck behind a slot on a
// system they cannot update.
func TestDeletingAnEndOfAFill(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	f.plainSystem(t, "hall")
	f.systemSlot(t, "hall", "rooms")
	filler := f.plainSystem(t, "booth")
	if err := f.gw.AssignChildSystem(f.ctx, "", "hall", "rooms", "booth", f.all, f.all); err != nil {
		t.Fatal(err)
	}
	if err := f.gw.DeleteSystem(f.ctx, "", "hall", f.all, f.all); err != nil {
		t.Fatalf("deleting the system whose slot booth fills = %v, want deleted", err)
	}
	if got := f.rows(t, `select count(*)::text from membership_relationship where upstream_system_id = $1::uuid`, filler); got[0] != "0" {
		t.Fatalf("booth keeps %s memberships after hall went, want 0", got[0])
	}
	if got := f.rows(t, `select name from system where id = $1::uuid`, filler); len(got) != 1 {
		t.Fatal("booth went with hall, want it kept")
	}
}

// A component or a system that fills a slot on a system its admin cannot
// update is still the admin's to delete: the delete ends the fill, writes an
// audit row for it, keeps the membership in the history, and marks the system
// that held the slot due for evaluation (#3755).
func TestDeletingAFillerEndsItsFillAndNeedsNoWriteOnTheSlotsSystem(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	f.childRoom(t)
	elsewhere := f.plainSystem(t, "elsewhere")
	if err := f.gw.AssignChildSystem(f.ctx, "", "room-101", "codecs", "elsewhere", f.all, f.all); err != nil {
		t.Fatal(err)
	}
	f.exec(t, `delete from system_event_rule_due`)
	auditBefore := f.rows(t, `select count(*)::text from audit_log where resource = 'slot_fill' and verb = 'delete'`)[0]

	// The admin of the projector alone: no grant on room-101 at all.
	own := scope.Set{IDs: []string{f.projector}}
	if err := f.gw.DeleteComponent(f.ctx, "", f.projectorN, own, own, storage.Edits{Components: own, Systems: own}); err != nil {
		t.Fatalf("deleting a component that fills a slot on a system outside its scope = %v, want deleted", err)
	}
	ownSys := scope.Set{IDs: []string{elsewhere}}
	if err := f.gw.DeleteSystem(f.ctx, "", "elsewhere", ownSys, ownSys); err != nil {
		t.Fatalf("deleting a system that fills a slot on a system outside its scope = %v, want deleted", err)
	}
	if got := f.rows(t, `select count(*)::text from slot_fill where system_id = $1::uuid`, f.sysID); got[0] != "1" {
		t.Fatalf("%s fills left on room-101, want only codec-a's", got[0])
	}
	if got := f.rows(t, `select coalesce(coalesce(old, new)->>'component', '') || coalesce(coalesce(old, new)->>'child_system', '')
		from audit_log where resource = 'slot_fill' and verb = 'delete' order by seq offset $1::int`, auditBefore); strings.Join(got, ",") != f.projectorN+","+"elsewhere" {
		t.Fatalf("audit rows for the ended fills = %v, want one for %s and one for elsewhere", got, f.projectorN)
	}
	if got := f.rows(t, `select count(*)::text from relationship_history where relationship_type = 'membership' and change = 'deleted'`); got[0] == "0" {
		t.Fatal("no membership history rows after the deletes, want the ended memberships kept")
	}
	if got := f.rows(t, `select distinct system_id::text from system_event_rule_due where system_id = $1::uuid`, f.sysID); len(got) != 1 {
		t.Fatalf("room-101 is due for evaluation %v, want marked once its slot lost fillers", got)
	}
}

// Membership carries a grant one way (ADR-4464): a grant on a system reaches
// its members, a grant on a component does not reach the system it is in, and a
// location grant reaches a component placed only through its primary system.
func TestMembershipCarriesAGrantFromTheSystemOnly(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	vendorTech := scope.Set{IDs: []string{f.projector}}
	if _, err := f.gw.GetComponent(f.ctx, f.projectorN, vendorTech); err != nil {
		t.Fatalf("the vendor tech reads proj-1 = %v, want read", err)
	}
	if _, err := f.gw.GetSystem(f.ctx, "room-101", vendorTech); !errors.Is(err, storage.ErrSystemNotFound) {
		t.Fatalf("a grant on proj-1 reading room-101 = %v, want not found", err)
	}
	systemGrant := scope.Set{IDs: []string{f.sysID}}
	onItsMembers := scope.Set{SystemIDs: []string{f.sysID}}
	if _, err := f.gw.GetSystem(f.ctx, "room-101", systemGrant); err != nil {
		t.Fatalf("a grant on room-101 reads it = %v, want read", err)
	}
	if _, err := f.gw.GetComponent(f.ctx, f.projectorN, onItsMembers); err != nil {
		t.Fatalf("a grant on room-101 reading proj-1 = %v, want read", err)
	}
	hq := f.rows(t, `select id::text from location where name = 'hq'`)
	locationGrant := scope.Set{LocationIDs: hq}
	if _, err := f.gw.GetComponent(f.ctx, f.projectorN, locationGrant); err != nil {
		t.Fatalf("a grant on hq reading proj-1, placed through room-101 = %v, want read", err)
	}
}

// Withdrawing a slot that a system fills ends that system's membership with
// the fill: a system is a member only while it fills a slot. Left behind, the
// membership has no route that removes it, and putting the parent in the
// child's slot reads as a loop.
func TestWithdrawingASlotEndsItsSystemsMembership(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	hall := f.plainSystem(t, "hall")
	f.systemSlot(t, "hall", "rooms")
	booth := f.plainSystem(t, "booth")
	f.systemSlot(t, "booth", "parts")
	if err := f.gw.AssignChildSystem(f.ctx, "", "hall", "rooms", "booth", f.all, f.all); err != nil {
		t.Fatal(err)
	}
	if err := f.gw.DeleteSystemSlot(f.ctx, "", "system", hall, "rooms"); err != nil {
		t.Fatal(err)
	}
	if got := f.rows(t, `select count(*)::text from membership_relationship where upstream_system_id = $1::uuid`, booth); got[0] != "0" {
		t.Fatalf("booth keeps %s memberships after the rooms slot was withdrawn, want 0", got[0])
	}
	if err := f.gw.AssignChildSystem(f.ctx, "", "booth", "parts", "hall", f.all, f.all); err != nil {
		t.Fatalf("hall into booth after booth left hall = %v, want filled", err)
	}
}

// A system's own relationship list holds both ends of a membership: the
// system it is a member of, and the systems that are members of it.
func TestASystemListsTheMembershipsItIsAnEndOf(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	f.plainSystem(t, "hall")
	f.systemSlot(t, "hall", "rooms")
	f.plainSystem(t, "booth")
	if err := f.gw.AssignChildSystem(f.ctx, "", "hall", "rooms", "booth", f.all, f.all); err != nil {
		t.Fatal(err)
	}
	all := storage.RelationshipScopes{ComponentRead: f.all, ComponentUpdate: f.all, SystemRead: f.all, SystemUpdate: f.all}
	for _, sys := range []string{"booth", "hall"} {
		l, err := f.gw.ListSystemRelationships(f.ctx, sys, all)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, r := range l.Relationships {
			got = append(got, r.Type+":"+r.UpstreamName+">"+r.DownstreamName)
		}
		if strings.Join(got, ",") != "membership:booth>hall" {
			t.Fatalf("%s's relationships = %v, want booth's membership of hall", sys, got)
		}
	}
}

// The unnarrowed fleet list leaves membership out: a row per component in
// the fleet would come back in one unpaged answer. Naming an end lists them;
// naming the type alone is refused (#3755).
func TestTheFleetListNamesMembershipOnlyWhenAsked(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	f.plainSystem(t, "hall")
	f.systemSlot(t, "hall", "rooms")
	f.plainSystem(t, "booth")
	if err := f.gw.AssignChildSystem(f.ctx, "", "hall", "rooms", "booth", f.all, f.all); err != nil {
		t.Fatal(err)
	}
	all := storage.RelationshipScopes{ComponentRead: f.all, ComponentUpdate: f.all, SystemRead: f.all, SystemUpdate: f.all}
	count := func(filter storage.RelationshipFilter) int {
		t.Helper()
		l, err := f.gw.ListRelationships(f.ctx, filter, all)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, r := range l.Relationships {
			if r.Type == "membership" {
				n++
			}
		}
		return n
	}
	if n := count(storage.RelationshipFilter{}); n != 0 {
		t.Fatalf("the unnarrowed fleet list holds %d memberships, want none", n)
	}
	if _, err := f.gw.ListRelationships(f.ctx, storage.RelationshipFilter{Type: "membership"}, all); !errors.Is(err, storage.ErrMembershipListNeedsEnd) {
		t.Fatalf("type=membership with no end named = %v, want refused", err)
	}
	if n := count(storage.RelationshipFilter{DownstreamKind: "system", Downstream: "hall"}); n != 1 {
		t.Fatalf("hall as the downstream lists %d memberships, want booth's", n)
	}
}
