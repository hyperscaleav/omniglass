package devseed_test

import (
	"fmt"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/health"
)

// What the release before #3697 recorded as health, worked out again here so
// the upgrade test has a before to compare with: the product no longer holds
// any of it. A slot with too few working components gave its system the
// slot's impact, or incomplete when the missing ones were never put in. A
// Warning degraded a component. A component in no slot moved nothing.

// recorded is an owner's last recorded health.
type recorded struct{ value, cause, root string }

func (h recorded) String() string { return fmt.Sprintf("%s %s %q", h.value, h.cause, h.root) }

// oldRank orders the old values, worst last.
var oldRank = map[string]int{"healthy": 0, "incomplete": 1, "degraded": 2, "outage": 3}

// oldImpact is the impact a slot declared before the upgrade: the lab's main
// displays an outage, the test's own "optional" slot none, every other slot
// the default, degraded.
func oldImpact(slot string) string {
	switch slot {
	case "main-display":
		return "outage"
	case "optional":
		return "healthy"
	}
	return "degraded"
}

// puller is one thing that gave an owner a value: whether it came from an
// outside cause, and the roots it named.
type puller struct {
	value    string
	impacted bool
	roots    []oldRoot
}

type oldRoot struct {
	id string
	at time.Time
}

// foldOld is the worst of the pullers, impacted when each one at that value
// was, under the earliest root any of them named.
func foldOld(ps []puller) (recorded, *oldRoot) {
	worst := "healthy"
	for _, p := range ps {
		if oldRank[p.value] > oldRank[worst] {
			worst = p.value
		}
	}
	h := recorded{value: worst, cause: "own"}
	if worst == "healthy" {
		h.cause = ""
		return h, nil
	}
	n, impacted := 0, 0
	var first *oldRoot
	for _, p := range ps {
		if p.value != worst {
			continue
		}
		n++
		if p.impacted {
			impacted++
		}
		for _, r := range p.roots {
			if first == nil || r.at.Before(first.at) || r.at.Equal(first.at) && r.id < first.id {
				first = &r
			}
		}
	}
	if n == impacted {
		h.cause = "impacted"
	}
	if first != nil {
		h.root = first.id
	}
	return h, first
}

// oldHealth is one owner's old health with the root it named.
type oldHealth struct {
	recorded
	first *oldRoot
}

func (h oldHealth) puller(value string) puller {
	p := puller{value: value, impacted: h.cause == "impacted"}
	if h.first != nil {
		p.roots = []oldRoot{*h.first}
	}
	return p
}

// oldHealths is what the release before would have recorded for every
// component, system and location, as "<kind> <id>", from the alarms open now.
func (r *rootRig) oldHealths(t *testing.T) map[string]recorded {
	t.Helper()
	out := map[string]oldHealth{}
	put := func(owner string, ps []puller) {
		h, first := foldOld(ps)
		out[owner] = oldHealth{h, first}
	}

	// A component's own alarms, a Warning among them. A system's own alarm
	// was a caused alarm only of another alarm of that system.
	alarms := map[string][]puller{}
	type alarm struct {
		Owner, Effect, Root string
		At                  *time.Time
	}
	for _, a := range collect[alarm](t, r, `
		select a.owner_kind || ' ' || coalesce(a.component_id, a.system_id)::text,
			case when a.severity = 'warning' then 'degraded' when l.health_effect = 'none' then 'healthy' else l.health_effect end,
			coalesce(case when a.promoted_at is null and (a.component_id is not null or root.system_id is not null) then root.id::text end, ''), root.raised_at
		from alarm a join severity_level l on l.name = a.severity left join alarm root on root.id = a.root_alarm_id
		where a.cleared_at is null`) {
		p := puller{value: a.Effect, impacted: a.Root != ""}
		if a.Root != "" {
			p.roots = []oldRoot{{a.Root, *a.At}}
		}
		alarms[a.Owner] = append(alarms[a.Owner], p)
	}
	for _, id := range r.column(t, `select id::text from component`) {
		put("component "+id, alarms["component "+id])
	}

	type slot struct {
		System, Name, Choice, Alternate string
		Position, Quorum                int
		Members                         []string
	}
	unconditional, choices := map[string][]slot{}, map[string]map[string][]slot{}
	for _, s := range collect[slot](t, r, `
		select s.id::text, x.name, coalesce(ca.choice_id::text, ''), coalesce(ca.name, ''), coalesce(ca.position, 0)::int, x.quorum,
			array(select ram.upstream_component_id::text from slot_fill ra
				join membership_relationship ram on ram.id = ra.membership_relationship_id where ra.system_id = s.id and ra.slot_id = x.id)
		from system s join system_slot x on x.system_id = s.id or x.standard_id = s.standard_id
		left join choice_alternate ca on ca.id = x.alternate_id
		order by s.id, ca.position, x.name`) {
		if s.Choice == "" {
			unconditional[s.System] = append(unconditional[s.System], s)
			continue
		}
		if choices[s.System] == nil {
			choices[s.System] = map[string][]slot{}
		}
		choices[s.System][s.Choice] = append(choices[s.System][s.Choice], s)
	}
	working := func(s slot) (n int) {
		for _, m := range s.Members {
			if out["component "+m].value != "outage" {
				n++
			}
		}
		return n
	}
	for _, id := range r.column(t, `select id::text from system`) {
		slots := unconditional[id]
		for _, c := range choices[id] {
			// The alternate with the largest share of its slots staffed by
			// working components, the first declared on a tie.
			by := map[string][]slot{}
			var order []string
			for _, s := range c {
				if by[s.Alternate] == nil {
					order = append(order, s.Alternate)
				}
				by[s.Alternate] = append(by[s.Alternate], s)
			}
			best, share := "", -1.0
			for _, a := range order {
				n := 0
				for _, s := range by[a] {
					if working(s) >= s.Quorum {
						n++
					}
				}
				if f := float64(n) / float64(len(by[a])); f > share {
					best, share = a, f
				}
			}
			slots = append(slots, by[best]...)
		}
		ps := alarms["system "+id]
		for _, s := range slots {
			switch n := working(s); {
			case n < len(s.Members) && n < s.Quorum:
				p := puller{value: oldImpact(s.Name), impacted: true}
				for _, m := range s.Members {
					if c := out["component "+m]; c.value == "outage" {
						p.impacted = p.impacted && c.cause == "impacted"
						p.roots = append(p.roots, c.puller("").roots...)
					}
				}
				ps = append(ps, p)
			case len(s.Members) < s.Quorum && oldImpact(s.Name) != "healthy":
				ps = append(ps, puller{value: "incomplete"})
			}
		}
		put("system "+id, ps)
	}

	// A location is the worst of the systems and locations under it, its
	// children worked out before it.
	type child struct{ Parent, Owner string }
	under := map[string][]string{}
	for _, c := range collect[child](t, r, `select location_id::text, 'system ' || id::text from system where location_id is not null
		union all select parent_id::text, 'location ' || id::text from location where parent_id is not null`) {
		under[c.Parent] = append(under[c.Parent], c.Owner)
	}
	var place func(id string)
	place = func(id string) {
		var ps []puller
		for _, o := range under[id] {
			if kind, child := splitOwner(o); kind == "location" {
				place(child)
			}
			ps = append(ps, out[o].puller(out[o].value))
		}
		put("location "+id, ps)
	}
	for _, id := range r.column(t, `select id::text from location where parent_id is null`) {
		place(id)
	}

	all := map[string]recorded{}
	for o, h := range out {
		all[o] = h.recorded
	}
	return all
}

// recordOld leaves the database as the release before left it: each owner
// whose last recorded health is not its old one gets it recorded.
func (r *rootRig) recordOld(t *testing.T, old map[string]recorded) {
	t.Helper()
	now := r.healths(t)
	for _, o := range slices.Sorted(maps.Keys(old)) {
		h := old[o]
		if last, ok := now[o]; ok && last == h {
			continue
		}
		kind, id := splitOwner(o)
		if _, err := r.conn.Exec(r.ctx, `
			insert into property (property_type_id, owner_kind, `+kind+`_id, instance, provenance, source_rule, value, cause, root_alarm_id, ts)
			select id, $2, $1::uuid, '', 'calculated', 'health-rollup', to_jsonb($3::text), nullif($4, ''), nullif($5, '')::uuid, clock_timestamp()
			from property_type where name = 'health'`, id, kind, h.value, h.cause, h.root); err != nil {
			t.Fatalf("record %s as %s: %v", o, h, err)
		}
	}
}

// healths is the last recorded health of every component, system and location
// that has one, by "<kind> <id>".
func (r *rootRig) healths(t *testing.T) map[string]recorded {
	t.Helper()
	type row struct{ Owner, Value, Cause, Root string }
	out := map[string]recorded{}
	for _, h := range collect[row](t, r, `
		select distinct on (p.owner_kind, coalesce(p.component_id, p.system_id, p.location_id))
			p.owner_kind || ' ' || coalesce(p.component_id, p.system_id, p.location_id)::text,
			p.value #>> '{}', coalesce(p.cause, ''), coalesce(p.root_alarm_id::text, '')
		from property p join property_type pt on pt.id = p.property_type_id
		where pt.name = 'health' and p.owner_kind in ('component', 'system', 'location')
		order by p.owner_kind, coalesce(p.component_id, p.system_id, p.location_id), p.id desc`) {
		v := health.ParseValue(h.Value).String()
		out[h.Owner] = recorded{v, h.Cause, h.Root}
	}
	return out
}

func splitOwner(o string) (kind, id string) {
	for i := range o {
		if o[i] == ' ' {
			return o[:i], o[i+1:]
		}
	}
	return o, ""
}

func collect[T any](t *testing.T, r *rootRig, sql string) []T {
	t.Helper()
	rows, err := r.conn.Query(r.ctx, sql)
	if err != nil {
		t.Fatal(err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[T])
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func (r *rootRig) column(t *testing.T, sql string) []string {
	t.Helper()
	rows, err := r.conn.Query(r.ctx, sql)
	if err != nil {
		t.Fatal(err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	return out
}
