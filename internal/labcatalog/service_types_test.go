package labcatalog_test

import (
	"context"
	"slices"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/labcatalog"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// serviceTypes is each of the lab's services and the kind of service it is
// (#3756): the type a slot asks for one by. The support desk is of no kind a
// slot asks for, so it stays a generic service.
var serviceTypes = map[string]string{
	"ucc-platform":       "ucc-service",
	"scheduling-service": "booking-service",
	"booking-service":    "booking-service",
	"recording-service":  "recording-service",
	"support-desk":       "generic-service",
}

func TestEachLabServiceSaysWhatKindItIs(t *testing.T) {
	t.Parallel()
	got := map[string]string{}
	for _, p := range labcatalog.Products() {
		if p.Kind == "service" {
			got[p.Name] = p.ComponentType
		}
	}
	for name, want := range serviceTypes {
		if got[name] != want {
			t.Errorf("%s is classified %q, want %q", name, got[name], want)
		}
	}
	if len(got) != len(serviceTypes) {
		t.Errorf("the lab has services %v, want each one classified here", got)
	}
}

// A lab kept from an earlier release has its services on the generic service
// type, and maybe two drivers whose specs still say serves, which no longer
// parse. Its next start puts both right (#3756) and touches nothing the
// operator owns: a component keeps its id, its name and its label, a slot
// keeps who fills it, and no rule binding is lost. Recomputing the labels,
// which an operator asks for, then reads the new type.
func TestAKeptLabMovesItsServicesOntoTheServiceTypes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	gw, conn := bootSeeded(t)
	all := scope.Set{All: true}
	if err := labcatalog.Seed(ctx, gw, ""); err != nil {
		t.Fatalf("lab seed: %v", err)
	}
	// Back to what the earlier release left.
	generic := "generic-service"
	for name := range serviceTypes {
		if _, err := gw.UpdateProduct(ctx, "", name, storage.ProductPatch{ComponentType: &generic}); err != nil {
			t.Fatal(err)
		}
	}
	for _, q := range []string{
		`delete from component_type where name in ('ucc-service', 'booking-service', 'recording-service')`,
		`delete from component_type where name = 'service'`,
		`update driver set spec = jsonb_set(spec, '{provides,0,serves}', '"booking"') where name in ('scheduling-service-api', 'booking-service-push')`,
	} {
		if tag, err := conn.Exec(ctx, q); err != nil || tag.RowsAffected() == 0 {
			t.Fatalf("%s: %d rows, %v", q, tag.RowsAffected(), err)
		}
	}
	// A platform the operator added and let the server name, filling a slot
	// that asks for a generic service.
	product, one := "ucc-platform", 1
	platform, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{ProductName: &product,
		Match: storage.MatchUse{ComponentUpdate: all, SystemUpdate: all}}, all, all, all, all, all)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "briefing"}, all, all, all); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.SetSystemSlot(ctx, "", "system", "briefing", storage.SystemSlotSpec{Name: "platform", Quorum: &one, AcceptedTypes: []string{generic}}); err != nil {
		t.Fatal(err)
	}
	// That release made a service in a slot a member of the system.
	if _, err := conn.Exec(ctx, `with s as (select id from system where name = 'briefing'),
			m as (insert into membership_relationship (upstream_component_id, downstream_system_id, by) select $1::uuid, s.id, 'hand' from s returning id)
		insert into slot_fill (system_id, slot_id, membership_relationship_id, position)
		select s.id, r.id, m.id, 1 from s, m, system_slot r where r.system_id = s.id and r.name = 'platform'`, platform.ID); err != nil {
		t.Fatal(err)
	}
	bindings := func() []string {
		t.Helper()
		var out []string
		if err := conn.QueryRow(ctx, `select coalesce(array_agg(p.name || ' ' || r.name order by p.name, r.name), '{}') from component_event_rule_binding b
			join product p on p.id = b.product_id join component_event_rule r on r.id = b.rule_id where p.name = any($1)`,
			[]string{"ucc-platform", "scheduling-service", "booking-service", "recording-service", "support-desk"}).Scan(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	before := bindings()

	// The new release starts.
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("boot seed: %v", err)
	}
	if err := labcatalog.Seed(ctx, gw, ""); err != nil {
		t.Fatalf("lab seed: %v", err)
	}

	for name, want := range serviceTypes {
		p, err := gw.GetProduct(ctx, name)
		if err != nil {
			t.Fatal(err)
		}
		if p.ComponentType != want {
			t.Errorf("%s is classified %q after the upgrade, want %q", name, p.ComponentType, want)
		}
	}
	var stale int
	if err := conn.QueryRow(ctx, `select count(*) from driver where jsonb_path_exists(spec, '$.provides[*].serves')`).Scan(&stale); err != nil || stale != 0 {
		t.Errorf("%d drivers still say serves (%v)", stale, err)
	}
	if after := bindings(); !slices.Equal(before, after) {
		t.Errorf("the services' rule bindings were %v and are %v", before, after)
	}
	now, err := gw.GetComponent(ctx, platform.ID, all)
	if err != nil {
		t.Fatal(err)
	}
	if now.Name != platform.Name || now.Label != platform.Label || now.Label != "Generic Service 1" {
		t.Errorf("the platform reads %s %q after the upgrade, want %s %q kept", now.Name, now.Label, platform.Name, platform.Label)
	}
	slots, err := gw.EffectiveSlots(ctx, "briefing", all, all)
	if err != nil {
		t.Fatal(err)
	}
	if len(slots) != 1 || slots[0].Assigned() != 1 {
		t.Errorf("the slot reads %+v after the upgrade, want the platform still in it", slots)
	}

	if _, err := gw.RecomputeLabels(ctx, "", "component", all, all); err != nil {
		t.Fatal(err)
	}
	if now, err = gw.GetComponent(ctx, platform.ID, all); err != nil {
		t.Fatal(err)
	}
	if now.Label != "UCC Service 1" || now.Name != platform.Name {
		t.Errorf("after a label recompute the platform reads %s %q, want %s \"UCC Service 1\"", now.Name, now.Label, platform.Name)
	}
}
