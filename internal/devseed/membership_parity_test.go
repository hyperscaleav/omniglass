package devseed_test

import (
	"flag"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// updateMembershipParity writes the golden file from this run instead of
// checking against it. It is run once, on the code before #3636, so the
// file holds what the lab fleet read before its slots moved to membership.
var updateMembershipParity = flag.Bool("update-membership-parity", false, "write testdata/membership_parity.golden from this run")

// Every lab system keeps its health, its cause, its system rule results and
// its calc values when system members and slot assignments move into
// membership and slot fills (#3636). The corporate lab at 20 systems is
// seeded, given one child system that fills a slot on its parent and one
// that fills none, and driven through the lab's outages: a PDU dark under
// what it feeds (one of the displays it feeds is in the child's slot), a
// hand-raised alarm, and the training room's routing fault. What every
// system, component and location then reads is written out by name and
// compared with the golden file, which was written by this same test on the
// code before the move. Service fills are not in it: they are new, and the
// parity is measured before them.
func TestTheLabKeepsItsSystemsAcrossMembership(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("seeds the lab fleet and drives its outages")
	}
	r := newRootRig(t)
	room, train := "hq-divisible-conference-1", "hq-training-room-1"
	c := func(slot string) string { return room + "-" + slot + "-1" }

	// A child system fills a slot on its parent: the east half of the room,
	// in a slot that holds systems, with the room's second main display in
	// its own slot. A second child fills no slot.
	if _, err := r.gw.SetSystemSlot(r.ctx, "", "system", r.systemID(t, room), storage.SystemSlotSpec{
		Name: "halves", Quorum: new(1), Holds: "systems"}); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{room + "-east", room + "-west"} {
		if _, err := r.gw.CreateSystem(r.ctx, "", storage.SystemSpec{Name: n, MemberOf: new(room), MemberOfWrite: r.all}, r.all, r.all, r.all); err != nil {
			t.Fatal(err)
		}
	}
	east := room + "-east"
	if _, err := r.gw.SetSystemSlot(r.ctx, "", "system", r.systemID(t, east), storage.SystemSlotSpec{
		Name: "display", Quorum: new(1)}); err != nil {
		t.Fatal(err)
	}
	if err := r.gw.AssignSlot(r.ctx, "", east, "display", room+"-main-display-2", r.all, r.all, r.all, r.all); err != nil {
		t.Fatal(err)
	}
	if err := r.gw.AssignChildSystem(r.ctx, "", room, "halves", east, r.all, r.all); err != nil {
		t.Fatal(err)
	}

	r.calcInputs(t)
	r.reach(t, "down", c("power"), c("video-bar"), c("codec"), c("main-display"), room+"-main-display-2", c("dsp"), c("control-system"), c("amplifier"))
	r.sweep(t)
	r.raise(t, c("codec"), "hand-check")
	r.routingFault(t, train)
	r.tick(t)
	r.sweep(t)
	r.tick(t)

	got := r.paritySnapshot(t)
	path := filepath.Join("testdata", "membership_parity.golden")
	if *updateMembershipParity {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(strings.Join(got, "\n")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Logf("wrote %d lines to %s", len(got), path)
		return
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
	if slices.Equal(got, want) {
		return
	}
	gone, extra := diffLines(want, got)
	for _, l := range gone {
		t.Errorf("before, not after: %s", l)
	}
	for _, l := range extra {
		t.Errorf("after, not before: %s", l)
	}
}

// diffLines is what each sorted list has that the other does not.
func diffLines(a, b []string) (onlyA, onlyB []string) {
	inB := map[string]int{}
	for _, l := range b {
		inB[l]++
	}
	for _, l := range a {
		if inB[l] > 0 {
			inB[l]--
			continue
		}
		onlyA = append(onlyA, l)
	}
	inA := map[string]int{}
	for _, l := range a {
		inA[l]++
	}
	for _, l := range b {
		if inA[l] > 0 {
			inA[l]--
			continue
		}
		onlyB = append(onlyB, l)
	}
	return onlyA, onlyB
}

func (r *rootRig) systemID(t *testing.T, name string) string {
	t.Helper()
	var id string
	if err := r.conn.QueryRow(r.ctx, `select id::text from system where name = $1`, name).Scan(&id); err != nil {
		t.Fatalf("system %s: %v", name, err)
	}
	return id
}

// paritySnapshot is what the fleet reads, one sorted line per fact, every
// thing by its name: each owner's health and cause and the root it names,
// each open alarm with its root and the slots it names, each system rule's
// firings and pending states, and each calc rule's value per system.
func (r *rootRig) paritySnapshot(t *testing.T) []string {
	t.Helper()
	// The name of an alarm, as a root is named: its owner and its rule.
	const alarmName = `coalesce(rc.name, rs.name, '') || ' ' || coalesce(rer.name, rsr.name, case when ra.id is null then '' else 'hand' end)`
	const rootJoins = `
		left join component rc on rc.id = ra.component_id left join system rs on rs.id = ra.system_id
		left join component_event_rule rer on rer.id = ra.raised_by_rule_id left join system_event_rule rsr on rsr.id = ra.system_event_rule_id`
	var out []string
	add := func(sql string) {
		out = append(out, r.column(t, sql)...)
	}
	add(`
		select distinct on (p.owner_kind, coalesce(p.component_id, p.system_id, p.location_id))
			'health ' || p.owner_kind || ' ' || coalesce(c.name, s.name, l.name) || ': ' || (p.value #>> '{}') || ' ' || coalesce(p.cause, '') ||
			case when ra.id is null then '' else ' root ' || ` + alarmName + ` end
		from property p join property_type pt on pt.id = p.property_type_id
		left join component c on c.id = p.component_id left join system s on s.id = p.system_id left join location l on l.id = p.location_id
		left join alarm ra on ra.id = p.root_alarm_id` + rootJoins + `
		where pt.name = 'health' and p.owner_kind in ('component', 'system', 'location')
		order by p.owner_kind, coalesce(p.component_id, p.system_id, p.location_id), p.id desc`)
	add(`
		select 'alarm ' || a.owner_kind || ' ' || coalesce(c.name, s.name) || ' ' || coalesce(er.name, sr.name, 'hand') ||
			' ' || a.severity || case when ra.id is null then '' else ' root ' || ` + alarmName + ` end
		from alarm a
		left join component c on c.id = a.component_id left join system s on s.id = a.system_id
		left join component_event_rule er on er.id = a.raised_by_rule_id left join system_event_rule sr on sr.id = a.system_event_rule_id
		left join alarm ra on ra.id = a.root_alarm_id` + rootJoins + `
		where a.cleared_at is null`)
	add(`
		select 'alarm slot ' || s.name || ' ' || sr.name || ' ' || x.slot_name || ' ' || coalesce(xc.name, xs.name, '-')
		from alarm a join system s on s.id = a.system_id join system_event_rule sr on sr.id = a.system_event_rule_id
		join alarm_slot x on x.alarm_id = a.id
		left join component xc on xc.id = x.component_id left join system xs on xs.id = x.child_system_id
		where a.cleared_at is null`)
	add(`
		select 'firing ' || s.name || ' ' || sr.name || ' ' || f.identity
		from system_event_rule_firing f join system s on s.id = f.system_id join system_event_rule sr on sr.id = f.rule_id`)
	add(`
		select 'rule state ' || s.name || ' ' || sr.name || ' ' || st.identity || ' pending ' || st.pending::text
		from system_event_rule_state st join system s on s.id = st.system_id join system_event_rule sr on sr.id = st.rule_id`)
	add(`
		select 'calc ' || s.name || ' ' || cr.name || ': ' || coalesce(st.value::text, '-') ||
			' missing ' || coalesce(st.missing::text, '-') || ' error ' || coalesce(st.error, '-') ||
			' stale ' || coalesce(st.stale::text, '-') || ' skipped ' || coalesce(st.skipped::text, '-') ||
			' empty ' || (st.no_members_since is not null)::text
		from system_calc_rule_state st join system s on s.id = st.system_id join system_calc_rule cr on cr.id = st.rule_id`)
	add(`
		select 'component calc ' || c.name || ' in ' || coalesce(s.name, '-') || ' ' || cr.name || ': ' || coalesce(st.value::text, '-') ||
			' missing ' || coalesce(st.missing::text, '-') || ' error ' || coalesce(st.error, '-')
		from component_calc_rule_state st join component c on c.id = st.component_id
		left join system s on s.id = st.system_id join component_calc_rule cr on cr.id = st.rule_id`)
	if len(out) == 0 {
		t.Fatal("the fleet read nothing")
	}
	// A firing's identity and a calc's skipped list name components by id,
	// and ids differ from run to run: each is put back as the name.
	names := map[string]string{}
	for _, l := range r.column(t, `select id::text || ' ' || name from component union all select id::text || ' ' || name from system`) {
		id, name, _ := strings.Cut(l, " ")
		names[id] = name
	}
	for i, l := range out {
		out[i] = strings.TrimSpace(uuidPattern.ReplaceAllStringFunc(l, func(id string) string {
			if n, ok := names[id]; ok {
				return n
			}
			return "?"
		}))
	}
	slices.Sort(out)
	return out
}

var uuidPattern = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)

// calcInputs lands a people count and a room temperature on the first
// three components of every system, by name, so the rooms' calc rules
// have values to fold.
func (r *rootRig) calcInputs(t *testing.T) {
	t.Helper()
	r.clock = later(r.clock)
	var evs []storage.MetricSampleWrite
	for i, l := range r.column(t, `select c.id::text from (
			select c.id, c.name, row_number() over (partition by m.downstream_system_id order by c.name) n
			from membership_relationship m join component c on c.id = m.upstream_component_id) c
		where c.n <= 3 order by c.name, c.id`) {
		evs = append(evs,
			storage.MetricSampleWrite{OwnerKind: "component", OwnerID: l, Key: "people-count", Value: float64(i % 5), TS: r.clock},
			storage.MetricSampleWrite{OwnerKind: "component", OwnerID: l, Key: "room-sensor-temperature", Value: 20 + float64(i%7)/2, TS: r.clock})
	}
	if err := r.gw.InsertMetricSamples(r.ctx, storage.PushWriter(), evs); err != nil {
		t.Fatal(err)
	}
}
