package storage

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/hyperscaleav/omniglass/internal/relationship"
	"github.com/jackc/pgx/v5"
)

// What a routed command holds is every component it takes down (#3634): the
// one it is for, what runs on it, and what its loss of power takes down in
// turn. It walks the host and power relationships below the component and
// never above it, so the PDU or switch that sends a power cycle is not held.

// powerFeed is one live power relationship: the upstream feeds the downstream,
// and a group says which of a component's supplies stand in for each other.
type powerFeed struct{ up, down, group string }

// holdGraph is the live relationships under one component.
type holdGraph struct {
	host     map[string][]string    // upstream to the components that run on it
	power    map[string][]powerFeed // upstream to the feeds it gives
	supplies map[string][]powerFeed // downstream to every live feed it has
}

// heldComponent is one component a command takes down, and whether it lost
// its power: its out-of-band endpoints (a BMC) go down with it then too.
type heldComponent struct {
	id        string
	powerLost bool
}

// holdSet is what goes down with start: start itself, what runs on any
// component that is down, and what a component that lost its power feeds.
// powerLost says start itself loses its power (a cycle through the supply
// that feeds it). dropsFeeds says a reboot of start takes the power of what it
// feeds (a PoE switch) while start itself only reboots. What runs on a
// component that lost its power lost it too. One whose supply another feed of
// the same group keeps up is not taken down. Sorted by id. Pure.
func holdSet(start string, powerLost, dropsFeeds bool, g holdGraph) []heldComponent {
	kept := map[string]bool{}
	var held, lost map[string]bool
	for range 8 {
		held, lost = walkHold(start, powerLost, dropsFeeds, g, kept)
		grew := false
		for x, feeds := range g.supplies {
			if kept[x] || x == start {
				continue
			}
			for _, f := range feeds {
				if f.group == "" || !held[f.up] {
					continue
				}
				if slices.ContainsFunc(feeds, func(o powerFeed) bool { return o.group == f.group && o.up != f.up && !held[o.up] }) {
					kept[x], grew = true, true
					break
				}
			}
		}
		if !grew {
			break
		}
	}
	out := make([]heldComponent, 0, len(held))
	for id := range held {
		out = append(out, heldComponent{id: id, powerLost: lost[id]})
	}
	slices.SortFunc(out, func(a, b heldComponent) int { return strings.Compare(a.id, b.id) })
	return out
}

// walkHold is one pass of holdSet over the components kept up by another
// supply. It returns what is down and which of those lost their power. A
// component that lost power loses what it feeds, and what runs on it loses
// power too; one down only because what it runs on rebooted does not.
func walkHold(start string, powerLost, dropsFeeds bool, g holdGraph, kept map[string]bool) (held, lost map[string]bool) {
	lost = map[string]bool{start: powerLost}
	queue := []string{start}
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		add := func(to string, noPower bool) {
			prev, seen := lost[to]
			if !seen || (noPower && !prev) {
				lost[to] = prev || noPower
				queue = append(queue, to)
			}
		}
		for _, to := range g.host[id] {
			add(to, lost[id])
		}
		if lost[id] || (id == start && dropsFeeds) {
			for _, f := range g.power[id] {
				if !kept[f.down] {
					add(f.down, true)
				}
			}
		}
	}
	held = make(map[string]bool, len(lost))
	for id := range lost {
		held[id] = true
	}
	return held, lost
}

// loadHoldGraph reads the live host and power relationships below the starts,
// a level of the walk at a time, however many starts there are.
func loadHoldGraph(ctx context.Context, q querier, starts []string) (holdGraph, error) {
	g := holdGraph{host: map[string][]string{}, power: map[string][]powerFeed{}, supplies: map[string][]powerFeed{}}
	seen := map[string]bool{}
	var frontier []string
	for _, id := range starts {
		if !seen[id] {
			seen[id] = true
			frontier = append(frontier, id)
		}
	}
	for len(frontier) > 0 {
		var next []string
		rows, err := q.Query(ctx, `select 'host', upstream_component_id::text, downstream_component_id::text, ''
			from host_relationship where upstream_component_id = any($1::uuid[]) and ended_at is null
			union all
			select 'power', upstream_component_id::text, downstream_component_id::text, coalesce(quorum_group, '')
			from power_relationship where upstream_component_id = any($1::uuid[]) and ended_at is null`, frontier)
		if err != nil {
			return g, fmt.Errorf("storage: what runs on or is fed by %v: %w", frontier, err)
		}
		for rows.Next() {
			var kind string
			var f powerFeed
			if err := rows.Scan(&kind, &f.up, &f.down, &f.group); err != nil {
				rows.Close()
				return g, err
			}
			if kind == "host" {
				g.host[f.up] = append(g.host[f.up], f.down)
			} else {
				g.power[f.up] = append(g.power[f.up], f)
			}
			if !seen[f.down] {
				seen[f.down] = true
				next = append(next, f.down)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return g, err
		}
		frontier = next
	}
	all := make([]string, 0, len(seen))
	for id := range seen {
		all = append(all, id)
	}
	rows, err := q.Query(ctx, `select upstream_component_id::text, downstream_component_id::text, coalesce(quorum_group, '')
		from power_relationship where downstream_component_id = any($1::uuid[]) and ended_at is null`, all)
	if err != nil {
		return g, fmt.Errorf("storage: what feeds %v: %w", all, err)
	}
	defer rows.Close()
	for rows.Next() {
		var f powerFeed
		if err := rows.Scan(&f.up, &f.down, &f.group); err != nil {
			return g, err
		}
		g.supplies[f.down] = append(g.supplies[f.down], f)
	}
	return g, rows.Err()
}

// dropWhatTheyFeed is the components, of those asked, with a driver that says
// a reboot of the component takes the power of what it feeds (a PoE switch).
func dropWhatTheyFeed(ctx context.Context, q querier, ids []string) (map[string]bool, error) {
	out := map[string]bool{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := q.Query(ctx, `select e.component::text, d.spec from endpoint e join driver d on d.id = e.driver_id
		where e.component = any($1::uuid[]) and jsonb_path_exists(d.spec, '$.provides[*] ? (@.reboot_drops_power == true)')`, ids)
	if err != nil {
		return nil, fmt.Errorf("storage: drivers of %v: %w", ids, err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var raw []byte
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		if sp, err := driver.Parse(raw); err == nil && sp.RebootDropsPower() {
			out[id] = true
		}
	}
	return out, rows.Err()
}

// holdTargets writes the hold of each command in ids: one row for each
// component the command takes down. It reads the relationships once for all
// of them, and writes the rows in one statement.
func holdTargets(ctx context.Context, tx pgx.Tx, ids []int64) error {
	rows, err := tx.Query(ctx, `select c.id, coalesce(c.target_id, c.component_id)::text, coalesce(c.relationship_type, '') from command c
		where c.id = any($1::bigint[]) and c.owner_kind = 'component' order by c.id`, ids)
	if err != nil {
		return fmt.Errorf("storage: what %d commands act on: %w", len(ids), err)
	}
	type cmd struct {
		id            int64
		target, rtype string
	}
	var cmds []cmd
	var targets, notPower []string
	for rows.Next() {
		var c cmd
		if err := rows.Scan(&c.id, &c.target, &c.rtype); err != nil {
			rows.Close()
			return err
		}
		cmds = append(cmds, c)
		targets = append(targets, c.target)
		if c.rtype != relationship.TypePower {
			notPower = append(notPower, c.target)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if len(cmds) == 0 {
		return nil
	}
	drops, err := dropWhatTheyFeed(ctx, tx, notPower)
	if err != nil {
		return err
	}
	g, err := loadHoldGraph(ctx, tx, targets)
	if err != nil {
		return err
	}
	var holdIDs []int64
	var holdComponents []string
	var holdLost []bool
	for _, c := range cmds {
		for _, h := range holdSet(c.target, c.rtype == relationship.TypePower, c.rtype != relationship.TypePower && drops[c.target], g) {
			holdIDs, holdComponents, holdLost = append(holdIDs, c.id), append(holdComponents, h.id), append(holdLost, h.powerLost)
		}
	}
	if _, err := tx.Exec(ctx, `insert into command_hold (command_id, component_id, power_lost) select * from unnest($1::bigint[], $2::uuid[], $3::bool[])
		on conflict on constraint command_hold_key do nothing`, holdIDs, holdComponents, holdLost); err != nil {
		return fmt.Errorf("storage: hold what %d commands take down: %w", len(cmds), err)
	}
	return nil
}
