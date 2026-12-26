package devseed_test

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/devseed"
	"github.com/hyperscaleav/omniglass/internal/lab/scenario"
	"github.com/hyperscaleav/omniglass/internal/labcatalog"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/sim/fleet"
	"github.com/hyperscaleav/omniglass/sim/simfleet"
)

// SeedPlan lands everything the plan planned: the systems in their rooms, the
// components in those rooms, each slot staffed by its product's components, and
// the simulated endpoints on the components.
func TestSeedPlanLandsThePlannedRows(t *testing.T) {
	t.Parallel()
	ctx, gw, conn := openSeededGateway(t)
	p := corporatePlan(t, 20)
	res, err := devseed.SeedPlan(ctx, gw, "", p, devseed.PlanOptions{Endpoints: true})
	if err != nil {
		t.Fatal(err)
	}

	var wantSystems, wantComponents, wantSlots int
	type slotKey struct{ system, slot, product string }
	wantStaffing := map[slotKey]int{}
	wantRoom := map[string]string{}
	for _, site := range p.Sites {
		for _, s := range site.Systems {
			wantSystems++
			wantRoom[s.Name] = s.Room
			for _, fill := range s.Slots {
				wantComponents += fill.Count
				if fill.Member {
					continue // a member fills no slot (#2932)
				}
				wantSlots += fill.Count
				wantStaffing[slotKey{s.Name, fill.Slot, fill.Product}] = fill.Count
			}
		}
	}
	if wantSystems != 20 || wantComponents != p.Totals.Components {
		t.Fatalf("plan has %d systems and %d slot fills, want 20 and %d components", wantSystems, wantComponents, p.Totals.Components)
	}
	// Each service (#1747, #2765, #3633) is a component of its own, staffing
	// no slot.
	for _, site := range p.Sites {
		wantComponents += len(site.Pushers)
	}
	if res.Systems != wantSystems || res.Components != wantComponents || res.Slots != wantSlots {
		t.Fatalf("result = %d systems, %d components, %d slots; want %d, %d, %d", res.Systems, res.Components, res.Slots, wantSystems, wantComponents, wantSlots)
	}

	// Systems: each planned system exists, in its planned room, and no other
	// system was made.
	gotRoom := map[string]string{}
	rows, err := conn.Query(ctx, `select s.name, l.name from system s join location l on l.id = s.location_id`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var name, room string
		if err := rows.Scan(&name, &room); err != nil {
			t.Fatal(err)
		}
		gotRoom[name] = room
	}
	rows.Close()
	if fmt.Sprint(sortedPairs(gotRoom)) != fmt.Sprint(sortedPairs(wantRoom)) {
		t.Fatalf("systems and rooms = %v, want %v", sortedPairs(gotRoom), sortedPairs(wantRoom))
	}

	// Slot assignments: each (system, slot) is staffed by the planned number of
	// components of the planned product.
	gotStaffing := map[slotKey]int{}
	rows, err = conn.Query(ctx, `
		select s.name, r.name, p.name, count(*)
		from slot_fill a
		join membership_relationship am on am.id = a.membership_relationship_id
		join system s on s.id = a.system_id
		join system_slot r on r.id = a.slot_id
		join component c on c.id = am.upstream_component_id
		join product p on p.id = c.product_id
		group by 1, 2, 3`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var k slotKey
		var n int
		if err := rows.Scan(&k.system, &k.slot, &k.product, &n); err != nil {
			t.Fatal(err)
		}
		gotStaffing[k] = n
	}
	rows.Close()
	if len(gotStaffing) != len(wantStaffing) {
		t.Fatalf("%d staffed slots, want %d", len(gotStaffing), len(wantStaffing))
	}
	for k, want := range wantStaffing {
		if gotStaffing[k] != want {
			t.Errorf("%s slot %s: %d x %s, want %d", k.system, k.slot, gotStaffing[k], k.product, want)
		}
	}

	// Components: only the planned ones, each a member of the system it staffs
	// and placed in that system's room.
	var components, misplaced, unmembered int
	if err := conn.QueryRow(ctx, `select count(*) from component`).Scan(&components); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRow(ctx, `
		select count(*) from slot_fill a
		join membership_relationship am on am.id = a.membership_relationship_id
		join system s on s.id = a.system_id
		join component c on c.id = am.upstream_component_id
		where c.location_id <> s.location_id`).Scan(&misplaced); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRow(ctx, `
		select count(*) from slot_fill a
		join membership_relationship am on am.id = a.membership_relationship_id
		where not exists (select 1 from membership_relationship m where m.downstream_system_id = a.system_id and m.upstream_component_id = am.upstream_component_id)`).Scan(&unmembered); err != nil {
		t.Fatal(err)
	}
	if components != wantComponents || misplaced != 0 || unmembered != 0 {
		t.Errorf("%d components (want %d), %d staffing a system from another room, %d staffing without membership", components, wantComponents, misplaced, unmembered)
	}

	// Endpoints: the simulated fleet's and one webhook per platform are the
	// count in the database, and every one sits on a planned component.
	var endpoints, orphaned int
	if err := conn.QueryRow(ctx, `select count(*) from endpoint`).Scan(&endpoints); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRow(ctx, `select count(*) from endpoint e where not exists (select 1 from component c where c.id = e.component)`).Scan(&orphaned); err != nil {
		t.Fatal(err)
	}
	if res.Endpoints == 0 || endpoints != res.Endpoints+res.Senders || orphaned != 0 {
		t.Errorf("%d endpoints in the database, result says %d and %d webhooks, %d on no component; want equal, non-zero, none", endpoints, res.Endpoints, res.Senders, orphaned)
	}

	// Control faces (#2649, #2754): one second face on each controlled slot's
	// device (the display's web admin, the bar's control socket), and on no
	// other component.
	wantControl := map[string]int{}
	for _, site := range p.Sites {
		for _, s := range site.Systems {
			for _, fill := range s.Slots {
				if fill.Control {
					wantControl[s.Name+"/"+fill.Slot] += fill.Count
				}
			}
		}
	}
	if len(wantControl) == 0 {
		t.Fatal("the plan controls no slot; the corporate boardrooms' displays should take commands")
	}
	gotControl := map[string]int{}
	rows, err = conn.Query(ctx, `
		select s.name || '/' || r.name
		from endpoint e
		join driver d on d.id = e.driver_id
		join membership_relationship am on am.upstream_component_id = e.component
		join slot_fill a on a.membership_relationship_id = am.id
		join system s on s.id = a.system_id
		join system_slot r on r.id = a.slot_id
		where d.name = any($1)`, slices.Collect(maps.Values(simfleet.Control)))
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			t.Fatal(err)
		}
		gotControl[k]++
	}
	rows.Close()
	if fmt.Sprint(sortedCounts(gotControl)) != fmt.Sprint(sortedCounts(wantControl)) {
		t.Errorf("control faces = %v, want %v", sortedCounts(gotControl), sortedCounts(wantControl))
	}
}

func sortedCounts(m map[string]int) []string {
	out := make([]string, 0, len(m))
	for k, v := range m {
		out = append(out, fmt.Sprintf("%s=%d", k, v))
	}
	sort.Strings(out)
	return out
}

// Every place reads as the site calls it (#2934), generated from the plan and
// never the address its name spells: a building by its manifest name in words
// ("Tower", not "Hq Tower"), a floor by its number ("Floor 12"), and a room by
// what its company names it, the label of the system it holds ("Auditorium",
// not "Hq Tower 12 01"). A room holding two systems reads as the first the
// plan places there. Names stay the addresses they were.
func TestSeedPlanLabelsEveryPlaceAsTheSiteCallsIt(t *testing.T) {
	t.Parallel()
	ctx, gw, conn := openSeededGateway(t)
	p := corporatePlan(t, 20)
	if _, err := devseed.SeedPlan(ctx, gw, "", p, devseed.PlanOptions{}); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{}
	for _, site := range p.Sites {
		want[site.Name] = site.Label
		for _, b := range site.Buildings {
			want[b.Name] = b.Label
			for f := 1; f <= b.Floors; f++ {
				want[fmt.Sprintf("%s-%d", b.Name, f)] = scenario.FloorLabel(f)
			}
		}
		for _, s := range site.Systems {
			if _, ok := want[s.Room]; !ok {
				want[s.Room] = s.Label
			}
		}
	}
	got := map[string]string{}
	rows, err := conn.Query(ctx, `select name, coalesce(label, '') from location`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var name, label string
		if err := rows.Scan(&name, &label); err != nil {
			t.Fatal(err)
		}
		got[name] = label
	}
	rows.Close()
	for name, label := range want {
		if got[name] != label {
			t.Errorf("location %s reads %q, want %q", name, got[name], label)
		}
	}
	// The worked examples the docs and the walkthroughs read.
	for name, label := range map[string]string{
		"hq": "Headquarters", "hq-tower": "Tower", "hq-annex": "Annex", "hq-tower-12": "Floor 12",
		"hq-tower-12-01": "Auditorium", "hq-tower-1-01": "Hall", "hq-tower-2-01": "Training Room",
		"regional-01-main": "Main", "branch-01-main-2": "Floor 2",
	} {
		if got[name] != label {
			t.Errorf("location %s reads %q, want %q", name, got[name], label)
		}
	}
}

// The same plan seeded into two fresh databases mints the same component
// names and the same endpoint addresses, so a scale lab run is repeatable.
func TestSeedPlanIsDeterministic(t *testing.T) {
	t.Parallel()
	read := func() []string {
		ctx, gw, conn := openSeededGateway(t)
		if _, err := devseed.SeedPlan(ctx, gw, "", corporatePlan(t, 5), devseed.PlanOptions{Endpoints: true}); err != nil {
			t.Fatal(err)
		}
		rows, err := conn.Query(ctx, `
			select s.name || '/' || r.name || '/' || c.name || '/' || coalesce(e.params->>'target', '')
			from slot_fill a
			join membership_relationship am on am.id = a.membership_relationship_id
			join system s on s.id = a.system_id
			join system_slot r on r.id = a.slot_id
			join component c on c.id = am.upstream_component_id
			left join endpoint e on e.component = c.id
			order by 1`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				t.Fatal(err)
			}
			out = append(out, s)
		}
		return out
	}
	a, b := read(), read()
	if len(a) == 0 || fmt.Sprint(a) != fmt.Sprint(b) {
		t.Fatalf("two seeds of one plan differ (%d vs %d rows)", len(a), len(b))
	}
}

func sortedPairs(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k, v := range m {
		out = append(out, k+"="+v)
	}
	sort.Strings(out)
	return out
}

// planOutposts creates one outpost per name, the outposts a seed's endpoints are placed
// on (an outpost must exist before an endpoint names it).
func planOutposts(t *testing.T, ctx context.Context, gw storage.Gateway, names ...string) {
	t.Helper()
	all := scope.Set{All: true}
	for _, n := range names {
		if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: n, Label: n}, all, all); err != nil {
			t.Fatalf("create outpost %s: %v", n, err)
		}
	}
}

// endpointOutposts reads the outpost every endpoint of a seeded plan is on, by the
// site its component is in (the root of the component's location chain); one at
// no location, the meeting platform, counts at hq, whose outpost runs it. A
// platform's webhook (#1747) is server hosted, on no outpost by design, so it is
// left out.
func endpointOutposts(t *testing.T, ctx context.Context, conn *pgx.Conn, hq string) map[string]map[string]int {
	t.Helper()
	rows, err := conn.Query(ctx, `
		with recursive up as (
			select id as start_id, id, name, parent_id from location
			union all
			select up.start_id, l.id, l.name, l.parent_id from location l join up on up.parent_id = l.id
		)
		select coalesce(site.name, $1), coalesce(n.name, ''), count(*)
		from endpoint e
		join component c on c.id = e.component
		left join up site on site.start_id = c.location_id and site.parent_id is null
		left join outpost n on n.user_id = e.outpost_id
		where not exists (select 1 from webhook_token w where w.endpoint_id = e.id)
		group by 1, 2`, hq)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]map[string]int{}
	for rows.Next() {
		var site, outpost string
		var n int
		if err := rows.Scan(&site, &outpost, &n); err != nil {
			t.Fatal(err)
		}
		if out[site] == nil {
			out[site] = map[string]int{}
		}
		out[site][outpost] = n
	}
	return out
}

// OutpostFor places each site's endpoints on that site's outpost, and takes
// precedence over the single Outpost, which a caller that sets only it still gets.
func TestSeedPlanPlacesEachSitesEndpointsOnItsOutpost(t *testing.T) {
	t.Parallel()
	p := corporatePlan(t, 20)
	if len(p.Sites) < 2 {
		t.Fatalf("plan has %d sites, want at least two", len(p.Sites))
	}
	outpostOf := func(site string) string { return "edge-" + site }

	t.Run("OutpostFor wins over Outpost", func(t *testing.T) {
		t.Parallel()
		ctx, gw, conn := openSeededGateway(t)
		names := []string{"fallback"}
		for _, s := range p.Sites {
			names = append(names, outpostOf(s.Name))
		}
		planOutposts(t, ctx, gw, names...)
		res, err := devseed.SeedPlan(ctx, gw, "", p, devseed.PlanOptions{Endpoints: true, Outpost: "fallback", OutpostFor: outpostOf})
		if err != nil {
			t.Fatal(err)
		}
		got, total := endpointOutposts(t, ctx, conn, p.Sites[0].Name), 0
		if len(got) != len(p.Sites) {
			t.Fatalf("endpoints in %d sites, want %d: %v", len(got), len(p.Sites), got)
		}
		for site, byOutpost := range got {
			if len(byOutpost) != 1 || byOutpost[outpostOf(site)] == 0 {
				t.Errorf("site %s endpoints by outpost = %v, want all on %s", site, byOutpost, outpostOf(site))
			}
			total += byOutpost[outpostOf(site)]
		}
		if total != res.Endpoints {
			t.Errorf("%d endpoints on their site's outpost, result says %d", total, res.Endpoints)
		}
	})

	t.Run("a caller that sets only Outpost keeps it", func(t *testing.T) {
		t.Parallel()
		ctx, gw, conn := openSeededGateway(t)
		planOutposts(t, ctx, gw, "only")
		res, err := devseed.SeedPlan(ctx, gw, "", p, devseed.PlanOptions{Endpoints: true, Outpost: "only"})
		if err != nil {
			t.Fatal(err)
		}
		total := 0
		for site, byOutpost := range endpointOutposts(t, ctx, conn, p.Sites[0].Name) {
			if len(byOutpost) != 1 {
				t.Errorf("site %s endpoints by outpost = %v, want all on only", site, byOutpost)
			}
			total += byOutpost["only"]
		}
		if total == 0 || total != res.Endpoints {
			t.Errorf("%d endpoints on the one outpost, result says %d", total, res.Endpoints)
		}
	})
}

// SeedPlan seeds each service the plan says sends its own data (#3633) as its
// own user holding the pusher role (telemetry:push alone) on exactly that one
// component, and no token: the lab mints one per run. Which systems it speaks
// for is its manages relationships' to say: one for each system the plan
// gives it, on the record key its driver declares, marked as made by the seed
// and so never audited.
func TestSeedPlanGivesEachPusherItsComponentAndItsRelationships(t *testing.T) {
	t.Parallel()
	ctx, gw, conn := openSeededGateway(t)
	p := corporatePlan(t, 20)
	keyOf := map[string]string{"booking-service": "booking-room-id", "support-desk": "support-space-id"}
	want := map[string][]string{}
	for _, site := range p.Sites {
		for _, ps := range site.Pushers {
			if !ps.Pushes {
				continue // a platform posts webhooks and a service is polled: neither holds a grant
			}
			for _, sys := range ps.Systems {
				want[ps.Name] = append(want[ps.Name], keyOf[ps.Profile]+"="+sys+" on "+sys)
			}
			sort.Strings(want[ps.Name])
		}
	}
	if len(want) < 2 {
		t.Fatalf("the corporate plan declares %d services that push, want the booking services and the support desk", len(want))
	}
	planOutposts(t, ctx, gw, "only")
	res, err := devseed.SeedPlan(ctx, gw, "", p, devseed.PlanOptions{Endpoints: true, Outpost: "only"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Pushers != len(want) {
		t.Errorf("result = %d pushers, want %d", res.Pushers, len(want))
	}
	granted := map[string]int{}
	rows, err := conn.Query(ctx, `
		select s.name, r.name, r.permissions::text, g.scope_kind, g.scope_op, c.name
		from machine s join user_grant g on g.user_id = s.user_id
		join role r on r.id = g.role_id
		left join component c on c.id::text = g.scope_id::text`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var svc, role, perms, kind, op string
		var comp *string
		if err := rows.Scan(&svc, &role, &perms, &kind, &op, &comp); err != nil {
			t.Fatal(err)
		}
		if role != devseed.PusherRole || perms != "{telemetry:push}" || kind != "component" || op != "self" || comp == nil || *comp != svc {
			t.Errorf("pusher %s holds %s %s on %s %s, want the pusher role on its own component alone", svc, role, perms, kind, op)
			continue
		}
		granted[svc]++
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for name := range want {
		if granted[name] != 1 {
			t.Errorf("pusher %s holds %d grants, want one", name, granted[name])
		}
	}
	if len(granted) != len(want) {
		t.Errorf("%d pushers hold a grant, want %d", len(granted), len(want))
	}

	got := map[string][]string{}
	var made []string
	// A booking service's rooms are schedules rows, the support desk's manages
	// rows (#3633).
	rels, err := conn.Query(ctx, `
		select o.id::text, c.name, pt.name || '=' || o.value || ' on ' || y.name, o.by, o.relationship_type
		from (select id, 'manages' as relationship_type, upstream_component_id, key_id, value, downstream_system_id, by, ended_at from manages_relationship
			union all select id, 'schedules', upstream_component_id, key_id, value, downstream_system_id, by, ended_at from schedules_relationship) o
		join component c on c.id = o.upstream_component_id
		join property_type pt on pt.id = o.key_id join system y on y.id = o.downstream_system_id
		where c.name = any($1) and o.ended_at is null`, slices.Collect(maps.Keys(want)))
	if err != nil {
		t.Fatal(err)
	}
	defer rels.Close()
	for rels.Next() {
		var id, comp, what, by, typ string
		if err := rels.Scan(&id, &comp, &what, &by, &typ); err != nil {
			t.Fatal(err)
		}
		if wantType := map[bool]string{true: "schedules", false: "manages"}[strings.Contains(comp, "booking")]; typ != wantType {
			t.Errorf("%s: %s is a %s row, want %s", comp, what, typ, wantType)
		}
		if by != "seed" {
			t.Errorf("%s: %s was made by %q, want the seed", comp, what, by)
		}
		made = append(made, id)
		got[comp] = append(got[comp], what)
	}
	if err := rels.Err(); err != nil {
		t.Fatal(err)
	}
	for name := range got {
		sort.Strings(got[name])
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("relationships = %v, want %v", got, want)
	}
	var audited int
	if err := conn.QueryRow(ctx, `select count(*) from audit_log where resource_id = any($1)`, made).Scan(&audited); err != nil {
		t.Fatal(err)
	}
	if audited != 0 {
		t.Errorf("the seeded relationships wrote %d audit rows, want none", audited)
	}
	var tokens int
	if err := conn.QueryRow(ctx, `select count(*) from credential c join machine s on s.user_id = c.user_id`).Scan(&tokens); err != nil {
		t.Fatal(err)
	}
	if tokens != 0 {
		t.Errorf("the seeded pushers hold %d tokens, want none until the lab mints them", tokens)
	}
}

// A lab with no outpost runs no simulator, so nothing would ever push for a
// service that only pushes: the seed leaves it out, rather than hand the
// learner a not-heard alarm for a fault nobody planted (#3633).
func TestSeedPlanLeavesOutAServiceNobodyWouldPushFor(t *testing.T) {
	t.Parallel()
	ctx, gw, conn := openSeededGateway(t)
	if _, err := devseed.SeedPlan(ctx, gw, "", corporatePlan(t, 20), devseed.PlanOptions{}); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := conn.QueryRow(ctx, `select count(*) from component c join product p on p.id = c.product_id where p.name = 'booking-service'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("%d booking services seeded with no outpost to run them, want none", n)
	}
}

// SeedPlan seeds the fleet's one meeting platform (#1747, #2790) as a component
// holding one webhook endpoint (server hosted, so on no outpost), signing with a
// secret minted for this seed. It sits at no location, since the account holds
// every site's rooms and a service matches only at its location and below. With
// no endpoints nothing polls it, so the seed links it to the systems it lists,
// whose slot it fills (#3756), and to none of the components in them.
func TestSeedPlanSeedsTheMeetingPlatformAndItsSystems(t *testing.T) {
	t.Parallel()
	ctx, gw, conn := openSeededGateway(t)
	p := corporatePlan(t, 20)
	wantSite, _ := senderSites(p)
	for range 2 { // a second run of the seed makes no more
		res, err := devseed.SeedPlan(ctx, gw, "", p, devseed.PlanOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if res.Senders != len(wantSite) || res.Services != 4 {
			t.Errorf("result = %d senders and %d services, want %d and 4", res.Senders, res.Services, len(wantSite))
		}
	}
	var comp, secretName, secretType string
	var nowhere, noOutpost, tokened bool
	if err := conn.QueryRow(ctx, `
		select c.id::text, c.location_id is null and c.parent_id is null, e.outpost_id is null, e.inputs->>'signing-key', coalesce(t.name, ''),
		       exists (select 1 from webhook_token w where w.endpoint_id = e.id)
		from endpoint e
		join driver d on d.id = e.driver_id
		join component c on c.id = e.component
		left join secret s on s.name = e.inputs->>'signing-key'
		left join secret_type t on t.id = s.secret_type
		where d.name = 'ucc-webhook'`).Scan(&comp, &nowhere, &noOutpost, &secretName, &secretType, &tokened); err != nil {
		t.Fatalf("want exactly one ucc-webhook endpoint: %v", err)
	}
	if !nowhere || !noOutpost || !tokened || secretType != "hmac-key" {
		t.Errorf("platform at no location %v, no outpost %v, token %v, secret %q of type %q; want no location, no outpost, a token, an hmac-key", nowhere, noOutpost, tokened, secretName, secretType)
	}
	var systems, heard, components, scheduled, short int
	if err := conn.QueryRow(ctx, `select count(r.downstream_system_id), count(l.last_reported_at), count(r.downstream_component_id),
			(select count(*) from schedules_relationship where upstream_component_id = $1::uuid),
			(select count(*) from system_slot o join system s on s.standard_id = o.standard_id where o.name = 'meeting-service'
				and not exists (select 1 from slot_fill f where f.slot_id = o.id and f.system_id = s.id))
		from manages_relationship r left join manages_relationship_live l on l.relationship_id = r.id where r.upstream_component_id = $1::uuid`, comp).
		Scan(&systems, &heard, &components, &scheduled, &short); err != nil {
		t.Fatal(err)
	}
	if systems == 0 || heard != systems || components+scheduled != 0 || short != 1 {
		t.Errorf("the platform is linked to %d systems (%d reported) and %d components, schedules %d, and %d systems wait for it; want systems alone, each reported, and one waiting",
			systems, heard, components, scheduled, short)
	}
	// A membership is audited as a relationship too (#3636), and the seed
	// puts components in systems, so only the manages and schedules rows count.
	var audited int
	if err := conn.QueryRow(ctx, `select count(*) from audit_log where resource = 'relationship'
		and resource_id::text not in (select id::text from membership_relationship)`).Scan(&audited); err != nil {
		t.Fatal(err)
	}
	if audited != 0 {
		t.Errorf("the seed wrote %d manages or schedules audit rows, want none", audited)
	}
}

// Every service comes up linked by the seed (#3889). The meeting platform, the
// only one whose driver has match lines, sits at no location, so it matches
// every site's rooms.
func TestEveryServiceComesUpLinked(t *testing.T) {
	t.Parallel()
	ctx, gw, conn := openSeededGateway(t)
	p := corporatePlan(t, 5)
	if _, err := devseed.SeedPlan(ctx, gw, "", p, devseed.PlanOptions{Endpoints: true}); err != nil {
		t.Fatal(err)
	}
	rows, err := conn.Query(ctx, `
		select pr.name, bool_or(c.location_id is not null),
			(select count(*) from manages_relationship r join component x on x.id = r.upstream_component_id where x.product_id = pr.id and r.by = 'seed'),
			(select count(*) from schedules_relationship r join component x on x.id = r.upstream_component_id where x.product_id = pr.id and r.by = 'seed')
		from component c join product pr on pr.id = c.product_id
		where pr.name in ('ucc-platform', 'booking-service', 'scheduling-service', 'recording-service', 'support-desk')
		group by pr.id, pr.name`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var product string
		var placed bool
		var manages, schedules int
		if err := rows.Scan(&product, &placed, &manages, &schedules); err != nil {
			t.Fatal(err)
		}
		n++
		// A booking service schedules its rooms, a
		// schedules row the seed keeps making until bookings come (#3062).
		// The rest manage what they report on.
		switch product {
		case "ucc-platform":
			if manages == 0 || schedules != 0 || placed {
				t.Errorf("the platform has %d manages and %d schedules rows seeded, placed %v; want manages rows only and no location", manages, schedules, placed)
			}
		case "booking-service", "scheduling-service":
			if manages != 0 || schedules == 0 || !placed {
				t.Errorf("%s has %d manages and %d schedules rows seeded, placed %v; want schedules rows only", product, manages, schedules, placed)
			}
		default:
			if manages == 0 || schedules != 0 || !placed {
				t.Errorf("%s has %d manages and %d schedules rows seeded, placed %v; want manages rows only", product, manages, schedules, placed)
			}
		}
	}
	if n < 4 {
		t.Errorf("%d services seeded, want the platform and the ones that keep their links", n)
	}
}

// What the seed links is what the platform's records match (#3889): the plan's
// components say the serial number their driver reads, the platform lists each
// device with the one it says, and the match agrees with every link the seed
// made. One room is left to approve: its devices wait as first matches, and once
// they are approved the room itself waits. A scheduling panel whose serial
// number a person also typed on a speaker is ambiguous, and a device nobody
// added matches nothing.
func TestThePlatformsRecordsMatchWhatTheSeedLinked(t *testing.T) {
	t.Parallel()
	ctx, gw, conn := openSeededGateway(t)
	p := corporatePlan(t, 20)
	if _, err := devseed.SeedPlan(ctx, gw, "", p, devseed.PlanOptions{Endpoints: true}); err != nil {
		t.Fatal(err)
	}
	m, err := scenario.Shipped("corporate")
	if err != nil {
		t.Fatal(err)
	}
	cat, err := scenario.ShippedCatalog()
	if err != nil {
		t.Fatal(err)
	}
	worlds, err := scenario.SiteWorlds(m, cat, p)
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]string{}
	rows, err := conn.Query(ctx, `select name, id::text from component`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var name, id string
		if err := rows.Scan(&name, &id); err != nil {
			t.Fatal(err)
		}
		ids[name] = id
	}
	rows.Close()
	platform := p.Sites[0].Name + "-meeting-1"
	links := func() map[string]string {
		t.Helper()
		out := map[string]string{}
		rows, err := conn.Query(ctx, `
			select r.value, coalesce(s.name, c.name) from manages_relationship r
			left join system s on s.id = r.downstream_system_id
			left join component c on c.id = r.downstream_component_id
			where r.upstream_component_id = $1::uuid and r.ended_at is null`, ids[platform])
		if err != nil {
			t.Fatal(err)
		}
		var value, name string
		if _, err := pgx.ForEachRow(rows, []any{&value, &name}, func() error { out[value] = name; return nil }); err != nil {
			t.Fatal(err)
		}
		return out
	}
	seeded := links()
	now := time.Now()
	var own storage.IngestBatch
	own.BatchID, own.Writer = "own", storage.PushWriter()
	lists := storage.IngestBatch{BatchID: "lists", Writer: storage.PushWriter()}
	record := func(key, value string, fields map[string]string) {
		lists.Records = append(lists.Records, storage.ServiceRecordWrite{ServiceID: ids[platform], Key: key, Value: value, Fields: fields})
		if seeded[value] == "" {
			lists.Unmatched = append(lists.Unmatched, storage.UnmatchedRecordWrite{ManagedByID: ids[platform], Key: key, Value: value, Count: 1, FirstAt: now, LastAt: now})
		}
	}
	device, room, system := map[string]string{}, map[string]string{}, map[string]string{}
	for _, l := range worlds[scenario.SiteOutpost(p.Sites[0].Name)].Listed(platform) {
		if !scenario.PlatformManages(l.Type) {
			continue
		}
		if !devseed.ProductReports(l.Product, "serial-number") {
			t.Errorf("%s is a %s, whose driver reads no serial number, so nothing can match it", l.Name, l.Product)
			continue
		}
		own.Properties = append(own.Properties, storage.PropertySampleWrite{OwnerKind: "component", OwnerID: ids[l.Name], Key: "serial-number", Value: fleet.Serial(l.ID), TS: now})
		record("ucc-device-id", l.ID, map[string]string{"serial-number": fleet.Serial(l.ID), "mac-address": fleet.MAC(l.ID), "ucc-room-id": l.System})
		device[l.ID], room[l.System], system[l.Name] = l.Name, l.System, l.System
	}
	for sys := range room {
		record("ucc-room-id", sys, map[string]string{"ucc-room-id": sys})
	}
	record("ucc-device-id", "zd-spare-bar", map[string]string{"serial-number": "SN-0000SPARE1", "mac-address": "02:00:5e:00:53:01"})
	for _, b := range []storage.IngestBatch{own, lists} {
		if _, err := gw.LandBatch(ctx, b); err != nil {
			t.Fatal(err)
		}
	}
	pass := func() {
		t.Helper()
		if _, err := gw.MatchRecords(ctx); err != nil {
			t.Fatal(err)
		}
	}
	pass()
	linked := links()
	if !maps.Equal(linked, seeded) {
		t.Errorf("the match changed the links the seed made")
	}
	left := map[string]bool{}
	for value, name := range linked {
		if want := cmp.Or(device[value], room[value]); name != want {
			t.Errorf("%s is linked to %s, want %q", value, name, want)
		}
	}
	for id, name := range device {
		if linked[id] == "" {
			left[system[name]] = true
		}
	}
	for sys := range room {
		if (linked[sys] == "") != left[sys] {
			t.Errorf("room %s linked: %v, its devices left: %v", sys, linked[sys] != "", left[sys])
		}
	}
	if len(left) != 1 {
		t.Fatalf("the rooms left to approve are %v, want one", left)
	}
	// A link fills the slot its room's standard has for a meeting service (#3756),
	// so the one room left is the one whose slot waits.
	rows, err = conn.Query(ctx, `select s.name, exists (select 1 from slot_fill f join manages_relationship r on r.id = f.manages_relationship_id
			where f.system_id = s.id and f.slot_id = l.id and r.upstream_component_id = $1::uuid)
		from system_slot l join system s on s.standard_id = l.standard_id where l.name = 'meeting-service'`, ids[platform])
	if err != nil {
		t.Fatal(err)
	}
	asked, waits := 0, map[string]bool{}
	var name string
	var filled bool
	if _, err := pgx.ForEachRow(rows, []any{&name, &filled}, func() error {
		if asked++; !filled {
			waits[name] = true
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if asked < 2 || !maps.Equal(waits, left) {
		t.Errorf("of %d rooms that ask for a meeting service, %v wait for one, want %v", asked, waits, left)
	}
	// A record the seed linked and its platform has not reported yet has a row
	// (#3820) and nothing found for it.
	var disagree int
	if err := conn.QueryRow(ctx, `select count(*) from service_record s join manages_relationship r on r.upstream_component_id = s.service_id
		and r.key_id = s.key_id and r.value = s.value where s.outcome <> 'matched' or s.moved`).Scan(&disagree); err != nil {
		t.Fatal(err)
	}
	if disagree != 0 {
		t.Errorf("the match disagrees with %d of the links the seed made", disagree)
	}

	all := scope.Set{All: true}
	sc := storage.ApprovalScopes{LocationRead: all, RelationshipScopes: storage.RelationshipScopes{ComponentRead: all, ComponentUpdate: all, SystemRead: all, SystemUpdate: all, ComponentCommand: all}}
	approve := func() (kinds map[string]int) {
		t.Helper()
		kinds = map[string]int{}
		items, err := gw.ListApprovals(ctx, storage.ApprovalFilter{}, sc)
		if err != nil {
			t.Fatal(err)
		}
		var ds []storage.ApprovalDecision
		for _, a := range items {
			kinds[a.Kind]++
			if a.Kind == storage.ApprovalFirstMatch {
				ds = append(ds, storage.ApprovalDecision{ID: a.ID})
			}
		}
		res, err := gw.ApproveApprovals(ctx, "", ds, sc)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range res {
			if r.Err != nil {
				t.Error(r.Err)
			}
		}
		pass()
		return kinds
	}
	if k := approve(); k[storage.ApprovalFirstMatch] == 0 || k[storage.ApprovalAmbiguousMatch] != 1 || len(k) != 2 {
		t.Errorf("%v wait, want some first matches and one ambiguous match", k)
	}
	if k := approve(); k[storage.ApprovalFirstMatch] != 1 {
		t.Errorf("once its devices are linked %v wait, want the room as a first match", k)
	}
	linked = links()
	for sys := range left {
		if linked[sys] != sys {
			t.Errorf("room %s is linked to %q once approved, want itself", sys, linked[sys])
		}
	}
	unmatched, err := gw.ListUnmatchedRecords(ctx, platform, all, all)
	if err != nil {
		t.Fatal(err)
	}
	why := map[string]string{}
	for _, u := range unmatched {
		why[u.Value] = u.Match.Outcome + " " + u.Match.MatchedOn.Value
	}
	if len(why) != 2 || why["zd-spare-bar"] != "none SN-0000SPARE1" {
		t.Errorf("unmatched records say %v, want two of them, one the device nobody added", why)
	}
	for v, found := range why {
		if v != "zd-spare-bar" && !strings.HasPrefix(found, "several SN-") {
			t.Errorf("%s says %q, want that more than one component has its serial number", v, found)
		}
	}

	// A link a person ends stays ended when the lab starts again.
	var ended, value string
	if err := conn.QueryRow(ctx, `select id::text, value from manages_relationship where upstream_component_id = $1::uuid and by = 'seed' limit 1`, ids[platform]).Scan(&ended, &value); err != nil {
		t.Fatal(err)
	}
	if err := gw.EndRelationship(ctx, "", ended, sc.RelationshipScopes); err != nil {
		t.Fatal(err)
	}
	if _, err := devseed.SeedPlan(ctx, gw, "", p, devseed.PlanOptions{Endpoints: true}); err != nil {
		t.Fatal(err)
	}
	if got := links()[value]; got != "" {
		t.Errorf("a second seed linked %s to %s again after a person ended it", value, got)
	}
}

// A component at no location takes no outpost from one (#3760), so the platform's
// endpoint is pinned to its site's outpost, or nothing would ever poll it.
func TestAServiceAtNoLocationIsPolledFromItsSitesOutpost(t *testing.T) {
	t.Parallel()
	ctx, gw, conn := openSeededGateway(t)
	p := corporatePlan(t, 5)
	names := make([]string, 0, len(p.Sites))
	for _, s := range p.Sites {
		names = append(names, scenario.SiteOutpost(s.Name))
	}
	planOutposts(t, ctx, gw, names...)
	if _, err := devseed.SeedPlan(ctx, gw, "", p, devseed.PlanOptions{Endpoints: true, OutpostFor: scenario.SiteOutpost, Unpinned: true}); err != nil {
		t.Fatal(err)
	}
	var outpost string
	var others int
	if err := conn.QueryRow(ctx, `
		select coalesce(max(o.name) filter (where d.name = 'ucc-rooms'), ''), count(e.outpost_id) filter (where d.name <> 'ucc-rooms')
		from endpoint e join driver d on d.id = e.driver_id left join outpost o on o.user_id = e.outpost_id`).Scan(&outpost, &others); err != nil {
		t.Fatal(err)
	}
	if want := scenario.SiteOutpost(p.Sites[0].Name); outpost != want || others != 0 {
		t.Errorf("the platform is polled from %q with %d other endpoints pinned, want %q and none", outpost, others, want)
	}
}

// The serial number typed on the wrong component is put there once (#3760): an
// operator who clears or corrects it keeps that after the lab's next start.
func TestAReseedLeavesACorrectedSerialNumberAlone(t *testing.T) {
	t.Parallel()
	ctx, gw, conn := openSeededGateway(t)
	p := corporatePlan(t, 20)
	typed := func() (component, value string) {
		t.Helper()
		if err := conn.QueryRow(ctx, `
			select p.component_id::text, p.value #>> '{}' from property p
			join property_type pt on pt.id = p.property_type_id
			where pt.name = 'serial-number' and p.provenance = 'declared' order by p.ts desc limit 1`).Scan(&component, &value); err != nil {
			t.Fatalf("want a typed serial number: %v", err)
		}
		return
	}
	if _, err := devseed.SeedPlan(ctx, gw, "", p, devseed.PlanOptions{}); err != nil {
		t.Fatal(err)
	}
	comp, _ := typed()
	all := scope.Set{All: true}
	if _, err := gw.SetProperty(ctx, "", "component", comp, "serial-number", "", json.RawMessage(`"SN-RIGHT"`), all, all); err != nil {
		t.Fatal(err)
	}
	if _, err := devseed.SeedPlan(ctx, gw, "", p, devseed.PlanOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, v := typed(); v != "SN-RIGHT" {
		t.Errorf("after a second seed the serial number reads %q, want the corrected one", v)
	}
}

// SeedPlan routes the fleet's one recording service (#2757) as an installer
// does, through manages relationships: a component at the headquarters, every system of every site by its name
// on recording-room-id, and no slot of any standard names a recorder, so a
// room's recordings land on its system from the account's one component.
func TestSeedPlanManagesEveryRoomFromTheRecordingService(t *testing.T) {
	t.Parallel()
	ctx, gw, conn := openSeededGateway(t)
	p := corporatePlan(t, 20)
	if _, err := devseed.SeedPlan(ctx, gw, "", p, devseed.PlanOptions{}); err != nil {
		t.Fatal(err)
	}
	var profile string
	for _, ps := range p.Sites[0].Pushers {
		if ps.Service && strings.HasSuffix(ps.Name, "-recording-1") {
			profile = ps.Profile
		}
	}
	if profile == "" {
		t.Fatal("the plan places no recording service at the headquarters")
	}
	var comp, site string
	var n int
	if err := conn.QueryRow(ctx, `
		select c.id::text, l.name from component c
		join location l on l.id = c.location_id
		join product pr on pr.id = c.product_id
		where pr.name = $1`, profile).Scan(&comp, &site); err != nil {
		t.Fatalf("want exactly one recording service: %v", err)
	}
	if site != p.Sites[0].Name {
		t.Errorf("the recording service sits at %s, want the headquarters %s", site, p.Sites[0].Name)
	}
	rows, err := conn.Query(ctx, `
		select r.value, s.name from manages_relationship r
		join property_type pt on pt.id = r.key_id
		join system s on s.id = r.downstream_system_id
		where r.upstream_component_id = $1::uuid and pt.name = 'recording-room-id' and r.by = 'seed' and r.ended_at is null`, comp)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	observed := map[string]string{}
	for rows.Next() {
		var v, owner string
		if err := rows.Scan(&v, &owner); err != nil {
			t.Fatal(err)
		}
		observed[v] = owner
	}
	for _, sys := range roomSystems(p) {
		n++
		if observed[sys] != sys {
			t.Errorf("room %s is observed on %q, want the system of that name", sys, observed[sys])
		}
	}
	if len(observed) != n {
		t.Errorf("the service manages %d rooms, want every room of the fleet, %d", len(observed), n)
	}
	var slots int
	if err := conn.QueryRow(ctx, `select count(*) from system_slot where name = 'recorder'`).Scan(&slots); err != nil {
		t.Fatal(err)
	}
	if slots != 0 {
		t.Errorf("%d systems carry a recorder slot, want none: the service is the account's one component", slots)
	}
}

// inducedTasks counts the tasks whose baked spec names the induced key.
func inducedTasks(t *testing.T, ctx context.Context, conn *pgx.Conn) int {
	t.Helper()
	var n int
	if err := conn.QueryRow(ctx, `select count(*) from task where spec::text like '%' || $1 || '%'`, devseed.InducedKey).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// The induced refusal (#1698): with the knob on, one simulated device's
// endpoint is attached through a driver that also answers a key, and that key
// is then taken out of every catalog. The task still carries it, so the outpost
// collects it and the server has no type to land it on: a refusal by design.
func TestSeedPlanInducesOneUnregisteredKey(t *testing.T) {
	t.Parallel()
	ctx, gw, conn := openSeededGateway(t)
	res, err := devseed.SeedPlan(ctx, gw, "", corporatePlan(t, 3), devseed.PlanOptions{Endpoints: true, InduceUnregistered: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.Induced == nil || res.Induced.Key != devseed.InducedKey || res.Induced.Component == "" || res.Induced.Driver == "" {
		t.Fatalf("induced = %+v, want the component, driver and key named", res.Induced)
	}
	t.Logf("induced %+v", *res.Induced)
	if n := inducedTasks(t, ctx, conn); n != 1 {
		t.Errorf("%d tasks carry the induced key, want 1", n)
	}
	if _, err := gw.GetPropertyType(ctx, devseed.InducedKey); !errors.Is(err, storage.ErrPropertyTypeNotFound) {
		t.Errorf("the induced key's type: %v, want it in no catalog", err)
	}
	// The lab's own drivers are custom rows too (ADR-3250); the induced one is
	// the only custom driver outside the lab catalog.
	var labDrivers []string
	for _, d := range labcatalog.Drivers() {
		labDrivers = append(labDrivers, d.Name)
	}
	var drivers int
	if err := conn.QueryRow(ctx, `select count(distinct d.name) from endpoint e join driver d on d.id = e.driver_id
		where not d.official and d.name <> all($1)`, labDrivers).Scan(&drivers); err != nil {
		t.Fatal(err)
	}
	if drivers != 1 {
		t.Errorf("%d custom drivers outside the lab catalog attached, want the one induced", drivers)
	}
}

// Off by default: a plain seed answers no unregistered key.
func TestSeedPlanInducesNothingByDefault(t *testing.T) {
	t.Parallel()
	ctx, gw, conn := openSeededGateway(t)
	res, err := devseed.SeedPlan(ctx, gw, "", corporatePlan(t, 3), devseed.PlanOptions{Endpoints: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.Induced != nil {
		t.Errorf("induced = %+v by default", res.Induced)
	}
	if n := inducedTasks(t, ctx, conn); n != 0 {
		t.Errorf("%d tasks carry the induced key by default", n)
	}
}

// The world owns component names (#2773): the seed onboards every planned
// component under exactly the name its site's world gives it, in the room the
// world puts it in. Seed a plan, then read each outpost's sim device list, the
// list a simulator pulls: every device it names is a device of its site's
// world, placed by an exact lookup of its name, and the platform minted no name
// of its own for a component of the plan.
func TestSeedPlanOnboardsEveryComponentUnderTheWorldsName(t *testing.T) {
	t.Parallel()
	ctx, gw, conn := openSeededGateway(t)
	m, err := scenario.Shipped("corporate")
	if err != nil {
		t.Fatal(err)
	}
	cat, err := scenario.ShippedCatalog()
	if err != nil {
		t.Fatal(err)
	}
	p := corporatePlan(t, 20)
	outpostOf := func(site string) string { return "edge-" + site }
	var names []string
	for _, s := range p.Sites {
		names = append(names, outpostOf(s.Name))
	}
	planOutposts(t, ctx, gw, names...)
	if _, err := devseed.SeedPlan(ctx, gw, "", p, devseed.PlanOptions{Endpoints: true, OutpostFor: outpostOf}); err != nil {
		t.Fatal(err)
	}
	worlds, err := scenario.SiteWorlds(m, cat, p)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := conn.Query(ctx, `select c.id::text, c.name, coalesce(l.name, ''), c.name_generated from component c left join location l on l.id = c.location_id
		where l.id is not null or exists (select 1 from endpoint e where e.component = c.id)`)
	if err != nil {
		t.Fatal(err)
	}
	type seeded struct {
		name, room string
		generated  bool
	}
	byID := map[string]seeded{}
	for rows.Next() {
		var id string
		var c seeded
		if err := rows.Scan(&id, &c.name, &c.room, &c.generated); err != nil {
			t.Fatal(err)
		}
		byID[id] = c
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	want := 0
	for _, w := range worlds {
		for _, r := range w.Sites[0].Rooms {
			want += len(r.Components)
		}
		want += len(w.Services)
	}
	if len(byID) != want {
		t.Fatalf("the plan seeded %d components, the worlds name %d", len(byID), want)
	}
	for id, c := range byID {
		if c.generated {
			t.Errorf("component %s (%s) carries a platform-minted name, the world's is owed", id, c.name)
		}
	}
	listed := 0
	for _, s := range p.Sites {
		w := worlds[outpostOf(s.Name)]
		devices, err := gw.OutpostSimDevices(ctx, outpostOf(s.Name), scope.Set{All: true}, scope.Set{All: true})
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range devices {
			listed++
			c := byID[d.ComponentID]
			if c.name != d.Name {
				t.Fatalf("the list names %s, the component is %s", d.Name, c.name)
			}
			place, ok := w.PlaceComponent(d.Name)
			if !ok {
				// A service sits at its site, or, where it matches its
				// records (#3760), at no location.
				if (c.room == s.Name || c.room == "") && w.Covered(d.Name) != nil {
					continue
				}
				t.Fatalf("%s lists %s (%s in %s), which its world does not name", outpostOf(s.Name), d.Name, d.Product, c.room)
			}
			if place.Room != c.room || place.Site != s.Name {
				t.Fatalf("%s: the seed put %s in %s, the world in %s/%s", outpostOf(s.Name), d.Name, c.room, place.Site, place.Room)
			}
		}
	}
	if listed == 0 {
		t.Fatal("no outpost listed a device")
	}
}

// A component's label tells its siblings apart (#2757): the world names a
// component `<system>-<slot>-<n>`, a name the operator typed as far as the
// platform is concerned, so the platform's label rule finds no number of its
// own and two displays of one room would both read "Display". The seed gives a
// slot's components their ordinal in the label, as a dev fleet's read
// "Display 1" and "Display 2", and leaves the name as the world gave it. A
// slot holding one component reads bare. An account-wide service reads as the
// manifest labels it, not as its component type's "UCC Service".
func TestSeedPlanLabelsComponentsWithTheirOrdinalAndServicesByManifest(t *testing.T) {
	t.Parallel()
	ctx, gw, conn := openSeededGateway(t)
	m, err := scenario.Shipped("corporate")
	if err != nil {
		t.Fatal(err)
	}
	p := corporatePlan(t, 20)
	if _, err := devseed.SeedPlan(ctx, gw, "", p, devseed.PlanOptions{}); err != nil {
		t.Fatal(err)
	}
	rows, err := conn.Query(ctx, `select c.name, coalesce(c.label, '') from component c`)
	if err != nil {
		t.Fatal(err)
	}
	labels := map[string]string{}
	for rows.Next() {
		var name, label string
		if err := rows.Scan(&name, &label); err != nil {
			t.Fatal(err)
		}
		labels[name] = label
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	multi := 0
	for _, site := range p.Sites {
		for _, s := range site.Systems {
			seen := map[string]string{}
			for _, fill := range s.Slots {
				for n := 1; n <= fill.Count; n++ {
					name := scenario.ComponentName(s.Name, fill.Slot, n)
					label, ok := labels[name]
					if !ok {
						t.Fatalf("component %s was not seeded under the world's name", name)
					}
					if other, dup := seen[label]; dup && fill.Count > 1 {
						t.Errorf("%s and %s of %s both read %q, want the ordinal to tell them apart", other, name, s.Name, label)
					}
					seen[label] = name
					if fill.Count > 1 {
						multi++
						if want := fmt.Sprintf(" %d", n); !strings.HasSuffix(label, want) {
							t.Errorf("%s reads %q, want its slot's ordinal %q at the end", name, label, want)
						}
					} else if strings.HasSuffix(label, " 1") {
						t.Errorf("%s is the only one of its slot and reads %q, want it bare", name, label)
					}
				}
			}
		}
	}
	if multi == 0 {
		t.Fatal("the corporate plan has no slot of several components to judge the ordinal on")
	}
	for _, svc := range m.Services {
		if svc.Label == "" {
			t.Errorf("service %s declares no label", svc.Name.Name)
		}
		name := fmt.Sprintf("%s-%s-1", p.Sites[0].Name, svc.Name.Name)
		if got := labels[name]; got != svc.Label {
			t.Errorf("service %s reads %q, want the manifest's %q", name, got, svc.Label)
		}
	}
}

// A corporate room's occupancy-count follows its people counter (#2757). The
// standard declares occupancy-count on the system, and nothing but a rule can
// carry a member's reading up to it: the counter's raw-TCP feed reports
// people-count on the component, and the plan seeds the one calc rule that
// reads it from the system's slot-bound members. Land a count on a conference
// room's counter and the room's own occupancy-count follows it, by that rule.
func TestSeedPlanRoomOccupancyFollowsItsPeopleCounter(t *testing.T) {
	t.Parallel()
	ctx, gw, conn := openSeededGateway(t)
	if _, err := devseed.SeedPlan(ctx, gw, "", corporatePlan(t, 20), devseed.PlanOptions{Endpoints: true}); err != nil {
		t.Fatal(err)
	}
	const system = "hq-divisible-conference-1"
	var counter, sysID string
	if err := conn.QueryRow(ctx, `select c.id::text, s.id::text from component c, system s where c.name = $1 and s.name = $2`,
		scenario.ComponentName(system, "people-counter", 1), system).Scan(&counter, &sysID); err != nil {
		t.Fatalf("the plan seeds no people counter in %s: %v", system, err)
	}
	if err := gw.InsertMetricSamples(ctx, storage.PushWriter(), []storage.MetricSampleWrite{
		{OwnerKind: "component", OwnerID: counter, Key: "people-count", Value: 7, Source: "test", TS: time.Now()},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.DrainCalcPending(ctx, 1000); err != nil {
		t.Fatal(err)
	}
	eff, err := gw.EffectiveMetrics(ctx, "system", sysID, scope.Set{All: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range eff {
		if m.MetricTypeName != "occupancy-count" {
			continue
		}
		if !m.IsSampled || string(m.Value) != "7" || m.SourceRule != "room-occupancy" {
			t.Fatalf("%s occupancy-count = %s (sampled %v, by rule %q), want the counter's 7 by room-occupancy", system, m.Value, m.IsSampled, m.SourceRule)
		}
		return
	}
	t.Fatalf("%s declares no occupancy-count", system)
}

// A video bar counts people too (#2757): its camera reports people-count, so
// a huddle room, which has a bar and no separate counter, fills its
// occupancy-count by the same one rule, with no rule of its own.
func TestSeedPlanHuddleOccupancyFollowsItsVideoBar(t *testing.T) {
	t.Parallel()
	ctx, gw, conn := openSeededGateway(t)
	plan := corporatePlan(t, 20)
	if _, err := devseed.SeedPlan(ctx, gw, "", plan, devseed.PlanOptions{Endpoints: true}); err != nil {
		t.Fatal(err)
	}
	var system string
	for _, sp := range plan.Sites {
		for _, sys := range sp.Systems {
			if sys.Standard == "huddle-room" && system == "" {
				system = sys.Name
			}
		}
	}
	if system == "" {
		t.Fatal("the corporate plan holds no huddle room")
	}
	var bar, sysID string
	if err := conn.QueryRow(ctx, `select c.id::text, s.id::text from component c, system s where c.name = $1 and s.name = $2`,
		scenario.ComponentName(system, "conf-bar", 1), system).Scan(&bar, &sysID); err != nil {
		t.Fatalf("the plan seeds no video bar in %s: %v", system, err)
	}
	if err := gw.InsertMetricSamples(ctx, storage.PushWriter(), []storage.MetricSampleWrite{
		{OwnerKind: "component", OwnerID: bar, Key: "people-count", Value: 4, Source: "test", TS: time.Now()},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.DrainCalcPending(ctx, 1000); err != nil {
		t.Fatal(err)
	}
	eff, err := gw.EffectiveMetrics(ctx, "system", sysID, scope.Set{All: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range eff {
		if m.MetricTypeName != "occupancy-count" {
			continue
		}
		if !m.IsSampled || string(m.Value) != "4" || m.SourceRule != "room-occupancy" {
			t.Fatalf("%s occupancy-count = %s (sampled %v, by rule %q), want the bar's 4 by room-occupancy", system, m.Value, m.IsSampled, m.SourceRule)
		}
		return
	}
	t.Fatalf("%s declares no occupancy-count", system)
}

// A corporate room's room-temperature follows its control processor (#2757).
// The standard declares room-temperature on the system, and the processor
// reports it on its component, so the plan seeds the one calc rule that
// carries it up: the same primitive as the room's occupancy, with no second
// mechanism. Land a reading on a conference room's processor and the room's
// own room-temperature follows it, by that rule.
func TestSeedPlanRoomTemperatureFollowsItsControlProcessor(t *testing.T) {
	t.Parallel()
	ctx, gw, conn := openSeededGateway(t)
	if _, err := devseed.SeedPlan(ctx, gw, "", corporatePlan(t, 20), devseed.PlanOptions{Endpoints: true}); err != nil {
		t.Fatal(err)
	}
	const system = "hq-divisible-conference-1"
	var processor, sysID string
	if err := conn.QueryRow(ctx, `select c.id::text, s.id::text from component c, system s where c.name = $1 and s.name = $2`,
		scenario.ComponentName(system, "control-system", 1), system).Scan(&processor, &sysID); err != nil {
		t.Fatalf("the plan seeds no control processor in %s: %v", system, err)
	}
	if err := gw.InsertMetricSamples(ctx, storage.PushWriter(), []storage.MetricSampleWrite{
		{OwnerKind: "component", OwnerID: processor, Key: "room-sensor-temperature", Value: 23.4, Source: "test", TS: time.Now()},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.DrainCalcPending(ctx, 1000); err != nil {
		t.Fatal(err)
	}
	eff, err := gw.EffectiveMetrics(ctx, "system", sysID, scope.Set{All: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range eff {
		if m.MetricTypeName != "room-temperature" {
			continue
		}
		if !m.IsSampled || string(m.Value) != "23.4" || m.SourceRule != "room-temperature" {
			t.Fatalf("%s room-temperature = %s (sampled %v, by rule %q), want the processor's 23.4 by room-temperature", system, m.Value, m.IsSampled, m.SourceRule)
		}
		return
	}
	t.Fatalf("%s declares no room-temperature", system)
}

// The counter's feed rides the counter's own second face: a corporate
// conference room's people counter has the http API's endpoint and the raw-TCP
// feed's, the one that reports the head-count (#2757).
func TestSeedPlanWiresThePeopleCountersFeed(t *testing.T) {
	t.Parallel()
	ctx, gw, conn := openSeededGateway(t)
	if _, err := devseed.SeedPlan(ctx, gw, "", corporatePlan(t, 20), devseed.PlanOptions{Endpoints: true}); err != nil {
		t.Fatal(err)
	}
	name := scenario.ComponentName("hq-divisible-conference-1", "people-counter", 1)
	rows, err := conn.Query(ctx, `select d.name from endpoint e join driver d on d.id = e.driver_id join component c on c.id = e.component where c.name = $1 order by 1`, name)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			t.Fatal(err)
		}
		got = append(got, d)
	}
	rows.Close()
	if want := []string{"tessellate-census-feed", "tessellate-census-http"}; !slices.Equal(got, want) {
		t.Errorf("%s has endpoints on drivers %v, want %v", name, got, want)
	}
}

// roomSystems is each room of a plan by the first system the plan puts there:
// what the fleet's polled services cover, a room a sign shares once (#2934).
func roomSystems(p *scenario.Plan) []string {
	var out []string
	seen := map[string]bool{}
	for _, st := range p.Sites {
		for _, sys := range st.Systems {
			if !seen[sys.Room] {
				seen[sys.Room] = true
				out = append(out, sys.Name)
			}
		}
	}
	return out
}

// openSeededGateway is a gateway and a raw connection on a clone of a database
// holding the boot seed only: the platform's own reference rows, no fleet.
func openSeededGateway(t *testing.T) (context.Context, *storage.PG, *pgx.Conn) {
	t.Helper()
	dsn := devseed.BootSeededDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn, devseed.SecretProvider())
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	t.Cleanup(gw.Close)
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close(ctx) })
	return ctx, gw, conn
}

// A component placed in a standard's slot reads by the slot's label, not its
// type's generic one (#3192): the lectern PC is "Lectern PC", not "Computer".
// A slot of several numbers its members as labels always have; a component
// outside any slot (a service, a sender) keeps its type's label.
func TestPlannedComponentsReadBySlotLabel(t *testing.T) {
	t.Parallel()
	m, err := scenario.Shipped("university")
	if err != nil {
		t.Fatal(err)
	}
	cat, err := scenario.ShippedCatalog()
	if err != nil {
		t.Fatal(err)
	}
	p, err := scenario.Resolve(m, cat, 20)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, c := range devseed.PlannedComponentLabels(p) {
		got[c.Component] = c.Label
	}
	checked := map[string]bool{}
	for _, site := range p.Sites {
		for _, s := range site.Systems {
			for _, fill := range s.Slots {
				if fill.Member {
					continue
				}
				for n := 1; n <= fill.Count; n++ {
					name := scenario.ComponentName(s.Name, fill.Slot, n)
					switch {
					case fill.Slot == "lectern-pc" && fill.Count == 1:
						checked["lectern"] = true
						if got[name] != "Lectern PC" {
							t.Errorf("%s reads %q, want %q", name, got[name], "Lectern PC")
						}
					case fill.Slot == "capture-appliance" && fill.Count == 1:
						checked["capture"] = true
						if got[name] != "Lecture Capture" {
							t.Errorf("%s reads %q, want %q", name, got[name], "Lecture Capture")
						}
					case fill.Slot == "camera" && fill.Count > 1:
						checked["camera"] = true
						if want := fmt.Sprintf("Camera %d", n); got[name] != want {
							t.Errorf("%s reads %q, want %q", name, got[name], want)
						}
					}
				}
			}
		}
	}
	for _, k := range []string{"lectern", "capture", "camera"} {
		if !checked[k] {
			t.Errorf("the university plan has no %s slot to judge", k)
		}
	}
	for _, c := range devseed.PlannedComponentLabels(corporatePlan(t, 20)) {
		if c.System == "" && (c.Label == "" || strings.Contains(c.Label, "Lectern")) {
			t.Errorf("unslotted %s reads %q, want its type's label", c.Component, c.Label)
		}
	}
}

// A kept lab seeded before the slot labels (#3192) holds the labels the seed
// used to write, and a re-seed brings them to the plan's: a component still
// reading as the seed once labelled it is relabelled, one an operator renamed
// keeps its name.
func TestSeedPlanRelabelsOnlyWhatTheSeedLabelledBefore(t *testing.T) {
	t.Parallel()
	ctx, gw, conn := openSeededGateway(t)
	p := corporatePlan(t, 20)
	if _, err := devseed.SeedPlan(ctx, gw, "", p, devseed.PlanOptions{}); err != nil {
		t.Fatal(err)
	}
	all := scope.Set{All: true}
	old, renamed := "", ""
	for _, site := range p.Sites {
		for _, s := range site.Systems {
			if s.Standard != "mr65" {
				continue
			}
			old = scenario.ComponentName(s.Name, "touch-control", 1)
			renamed = scenario.ComponentName(s.Name, "scheduling-panel", 1)
		}
	}
	if old == "" {
		t.Fatal("the corporate plan has no mr65 room to judge on")
	}
	set := func(name, label string) {
		if _, err := gw.UpdateComponent(ctx, "", name, storage.ComponentPatch{Label: &label}, all, all); err != nil {
			t.Fatal(err)
		}
	}
	set(old, "Touch Panel")
	set(renamed, "Front Desk Panel")
	if _, err := devseed.SeedPlan(ctx, gw, "", p, devseed.PlanOptions{}); err != nil {
		t.Fatal(err)
	}
	read := func(name string) string {
		var l string
		if err := conn.QueryRow(ctx, `select coalesce(label, '') from component where name = $1`, name).Scan(&l); err != nil {
			t.Fatal(err)
		}
		return l
	}
	if got := read(old); got != "Touch Control" {
		t.Errorf("%s reads %q after the re-seed, want the plan's %q", old, got, "Touch Control")
	}
	if got := read(renamed); got != "Front Desk Panel" {
		t.Errorf("%s reads %q after the re-seed, want the operator's rename kept", renamed, got)
	}
}

// A system's name is unique only within its location, so a kept lab whose
// operator added a system named like a planned room at another location still
// re-seeds (#3632): the room's manages relationship names its system by
// uuid, not by a name two systems now share.
func TestSeedPlanReseedsBesideASystemOfTheSameNameElsewhere(t *testing.T) {
	t.Parallel()
	ctx, gw, conn := openSeededGateway(t)
	p := corporatePlan(t, 20)
	if _, err := devseed.SeedPlan(ctx, gw, "", p, devseed.PlanOptions{}); err != nil {
		t.Fatal(err)
	}
	var room, home, other string
	if err := conn.QueryRow(ctx, `
		select s.name, l.name, (select o.name from location o where o.id <> s.location_id order by o.name limit 1)
		from manages_relationship r
		join system s on s.id = r.downstream_system_id
		join location l on l.id = s.location_id
		where r.ended_at is null order by s.name limit 1`).Scan(&room, &home, &other); err != nil {
		t.Fatal(err)
	}
	all := scope.Set{All: true}
	if _, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: room, LocationName: &other}, all, all, all); err != nil {
		t.Fatalf("add a second %s at %s (the first is at %s): %v", room, other, home, err)
	}
	if _, err := devseed.SeedPlan(ctx, gw, "", p, devseed.PlanOptions{}); err != nil {
		t.Fatalf("re-seed beside a second system named %s: %v", room, err)
	}
}

// A webhook sender that is not also a polled service seeds its rooms on its
// driver's room identity itself (#1747). Today no shipped sender-only driver
// names ucc-room-id alone (the meeting platform's webhook names rooms and
// devices, so it is planned only as a service), but when one does, its room
// record reaches its system through a manages relationship as the
// service's does (#3632).
func TestSeedPlanSendersManageTheMeetingPlatformsRooms(t *testing.T) {
	t.Parallel()
	ctx, gw, conn := openSeededGateway(t)
	p := corporatePlan(t, 5)
	if _, err := devseed.SeedPlan(ctx, gw, "", p, devseed.PlanOptions{}); err != nil {
		t.Fatal(err)
	}
	senders, err := devseed.PlanSenders(p)
	if err != nil || len(senders) != 1 {
		t.Fatalf("senders = %v, %v; want the fleet's one meeting platform", senders, err)
	}
	s := senders[0]
	var compID, loc string
	if err := conn.QueryRow(ctx, `select c.id::text, (select name from location order by name limit 1)
		from component c where c.name = $1`, s.Component).Scan(&compID, &loc); err != nil {
		t.Fatal(err)
	}
	all := scope.Set{All: true}
	room, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "sender-room", LocationName: &loc}, all, all, all)
	if err != nil {
		t.Fatal(err)
	}
	s.Comp, s.Key, s.Systems = 0, "ucc-room-id", []string{"sender-room"}
	if _, err := devseed.SeedPlanSenders(ctx, gw, "", []devseed.PlannedSender{s}, []string{compID}, map[string]string{"sender-room": room.ID}); err != nil {
		t.Fatal(err)
	}
	var observed int
	if err := conn.QueryRow(ctx, `select count(*) from manages_relationship where value = 'sender-room'
		and downstream_system_id = $1 and by = 'seed' and ended_at is null`, room.ID).Scan(&observed); err != nil {
		t.Fatal(err)
	}
	if observed != 1 {
		t.Errorf("the sender seeded %d manages relationships for its room, want one", observed)
	}
}
