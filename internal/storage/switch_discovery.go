package storage

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/discovery"
	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/hyperscaleav/omniglass/internal/scope"
)

// Switch port discovery (#2875, ADR-2875): the server's pass over every
// switch whose driver reads its LLDP neighbor table or its forwarding table.
// It reads each switch's live rows of those tables and of its port table,
// pairs them with the components they name (discovery.MatchSwitchPorts) and
// reconciles the switch's pending proposals with what it found. It writes
// proposals only, never a connection.

// The keys a switch's tables are read into (internal/seed/drivers.yaml,
// gantry-poe-snmp): the port table's ifIndex, the LLDP neighbor's system
// name, chassis id and port id, and the forwarding table's port. The spec
// check refuses a poll emitting one of the last four with no port_of.
const (
	keyPortIndex     = "port-index"
	keyLLDPName      = driver.KeyLLDPNeighborName
	keyLLDPChassisID = driver.KeyLLDPNeighborChassisID
	keyLLDPPortID    = driver.KeyLLDPNeighborPortID
	keyFDBPort       = driver.KeyFDBPort
)

// The keys a component reports of itself that a neighbor may name it by.
const (
	keyHostname   = "hostname"
	keyMACAddress = "mac-address"
)

// DependencyDiscovery is what one pass did: the switches it read, and the
// proposals it opened and withdrew.
type DependencyDiscovery struct {
	Switches  int
	Opened    int
	Withdrawn int
}

// DiscoverSwitchPorts runs one discovery pass over every switch. Replicas
// serialize on one advisory lock, so two passes never race one proposal.
func (p *PG) DiscoverSwitchPorts(ctx context.Context, now time.Time) (DependencyDiscovery, error) {
	var out DependencyDiscovery
	switches, err := p.discoverySwitches(ctx)
	if err != nil {
		return out, err
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return out, fmt.Errorf("storage: begin switch discovery: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := lockProposals(ctx, tx, SourceSwitchTables); err != nil {
		return out, err
	}
	for _, sw := range switches {
		tables, err := p.switchTables(ctx, sw)
		if err != nil {
			return out, err
		}
		known, err := p.knownNeighbors(ctx, tables)
		if err != nil {
			return out, err
		}
		var found []foundConnection
		for _, m := range discovery.MatchSwitchPorts(tables, known) {
			f := foundConnection{linkShape: linkShape{FromID: sw, FromPort: m.Port, ToID: m.Component, Kind: connection.KindNetworkLink}, PortNeighbors: m.Neighbors}
			for _, ev := range m.Evidence {
				f.Evidence = append(f.Evidence, ProposalEvidence(ev))
			}
			found = append(found, f)
		}
		opened, withdrawn, err := reconcileProposals(ctx, tx, SourceSwitchTables, sw, found, now)
		if err != nil {
			return out, err
		}
		out.Switches++
		out.Opened += opened
		out.Withdrawn += withdrawn
	}
	// A switch no longer read (its driver detached, its tables gone) keeps
	// no pending proposal.
	tag, err := tx.Exec(ctx, `delete from connection_proposal
		where source = $1 and state = 'pending' and not (from_component_id = any($2::uuid[]))`, SourceSwitchTables, switches)
	if err != nil {
		return out, fmt.Errorf("storage: withdraw proposals of switches no longer read: %w", err)
	}
	out.Withdrawn += int(tag.RowsAffected())
	if err := tx.Commit(ctx); err != nil {
		return out, fmt.Errorf("storage: commit switch discovery: %w", err)
	}
	return out, nil
}

// discoverySwitches is every component one of whose endpoints runs a driver
// reading the neighbor or the forwarding table, by id.
func (p *PG) discoverySwitches(ctx context.Context) ([]string, error) {
	rows, err := p.pool.Query(ctx, `select id::text, spec from driver`)
	if err != nil {
		return nil, fmt.Errorf("storage: driver specs: %w", err)
	}
	var drivers []string
	for rows.Next() {
		var id string
		var raw []byte
		if err := rows.Scan(&id, &raw); err != nil {
			rows.Close()
			return nil, fmt.Errorf("storage: driver specs: %w", err)
		}
		var spec driver.Spec
		if json.Unmarshal(raw, &spec) == nil && readsSwitchTables(spec) {
			drivers = append(drivers, id)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: driver specs: %w", err)
	}
	out := []string{}
	if len(drivers) == 0 {
		return out, nil
	}
	rows, err = p.pool.Query(ctx, `select distinct component::text from endpoint
		where driver_id = any($1::uuid[]) and component is not null order by 1`, drivers)
	if err != nil {
		return nil, fmt.Errorf("storage: discovery switches: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("storage: discovery switches: %w", err)
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// readsSwitchTables reports whether a driver spec reads a neighbor or a
// forwarding table: a poll emitting the LLDP neighbor name or the forwarding
// port. Pure.
func readsSwitchTables(spec driver.Spec) bool {
	for _, pl := range spec.Polls {
		for _, e := range pl.Emits {
			if bare, _, err := driver.SplitEmitName(e.Name); err == nil && (bare == keyLLDPName || bare == keyFDBPort) {
				return true
			}
		}
	}
	return false
}

// switchTables reads a switch's live rows of its port, neighbor and
// forwarding tables. A missing row (one the latest complete read lacked) is
// not read: the switch no longer sees it. Each neighbor and forwarding row
// is on the port its driver's declared lookup finds (driver.Poll.PortOf,
// #3808); a row whose key no port carries is on the port its key names (a
// switch whose local port is not its ifIndex, ADR-2875 point 4), and a row
// whose key cannot be read is on none. The spec check refuses a poll that
// emits these keys with no port_of at save and at seed. The shipped drivers
// are re-checked by the seed on every boot; an operator's spec stored before
// #3808 is checked again only when it is next saved, and until then such a
// poll's rows sit on no port and propose nothing.
func (p *PG) switchTables(ctx context.Context, sw string) (discovery.SwitchTables, error) {
	t := discovery.SwitchTables{Switch: sw}
	keys, err := p.ComponentInstances(ctx, sw, "", scope.Set{All: true})
	if err != nil {
		return t, fmt.Errorf("storage: the tables of switch %s: %w", sw, err)
	}
	decls, err := p.componentPortPolls(ctx, sw)
	if err != nil {
		return t, err
	}
	ports, err := GroupPorts(keys, decls)
	if err != nil {
		return t, fmt.Errorf("storage: the ports of switch %s: %w", sw, err)
	}
	for _, pt := range ports {
		if pt.Presence == PresenceLive {
			t.Ports = append(t.Ports, pt.Name)
		}
	}
	rows, err := MappedPortRows(keys, decls)
	if err != nil {
		return t, fmt.Errorf("storage: the mapped rows of switch %s: %w", sw, err)
	}
	for _, r := range rows {
		if !r.Live {
			continue
		}
		port := cmp.Or(r.Port, r.Key)
		vals := map[string]string{}
		for _, v := range r.Values {
			vals[v.Key] = rawText(v.Value)
		}
		if name, chassis := vals[keyLLDPName], vals[keyLLDPChassisID]; name != "" || chassis != "" {
			t.Neighbors = append(t.Neighbors, discovery.LLDPRow{Row: r.Instance, Port: port, SystemName: name,
				ChassisID: chassis, PortID: vals[keyLLDPPortID]})
		}
		if _, ok := vals[keyFDBPort]; ok {
			t.Forwarding = append(t.Forwarding, discovery.FDBRow{Row: r.Instance, Port: port})
		}
	}
	slices.SortFunc(t.Neighbors, func(a, b discovery.LLDPRow) int { return driver.CompareOIDs(a.Row, b.Row) })
	slices.SortFunc(t.Forwarding, func(a, b discovery.FDBRow) int { return driver.CompareOIDs(a.Row, b.Row) })
	return t, nil
}

// knownNeighbors is every component a switch's tables could name: by its
// name, or by the hostname or MAC address it last reported of itself, any
// of them matching a system name (or its first label) or an address the
// tables carry.
func (p *PG) knownNeighbors(ctx context.Context, t discovery.SwitchTables) ([]discovery.Known, error) {
	var names, macs []string
	for _, n := range t.Neighbors {
		s := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(n.SystemName), "."))
		if s != "" {
			names = append(names, s)
			if first, _, ok := strings.Cut(s, "."); ok {
				names = append(names, first)
			}
		}
		if m := discovery.NormalizeMAC(n.ChassisID); m != "" {
			macs = append(macs, m)
		}
	}
	for _, f := range t.Forwarding {
		if m, ok := discovery.FDBAddress(f.Row); ok {
			macs = append(macs, m)
		}
	}
	if len(names)+len(macs) == 0 {
		return nil, nil
	}
	known := map[string]*discovery.Known{}
	var order []string
	add := func(id, name string) *discovery.Known {
		k, ok := known[id]
		if !ok {
			k = &discovery.Known{ID: id, Name: name}
			known[id] = k
			order = append(order, id)
		}
		return k
	}
	rows, err := p.pool.Query(ctx, `select id::text, name from component where lower(name) = any($1::text[])`, names)
	if err != nil {
		return nil, fmt.Errorf("storage: components a neighbor names: %w", err)
	}
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			rows.Close()
			return nil, fmt.Errorf("storage: components a neighbor names: %w", err)
		}
		add(id, name)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: components a neighbor names: %w", err)
	}
	// The latest observed hostname and MAC address of each component that
	// reports one, kept where it is one the tables carry.
	rows, err = p.pool.Query(ctx, `
		select x.id, c.name, x.key, x.v from (
			select distinct on (p.component_id, p.property_type_id) p.component_id::text as id, t.name as key,
				lower(p.value #>> '{}') as v
			from property p join property_type_in_effect() t on t.id = p.property_type_id
			where t.name in ($1, $2) and p.owner_kind = 'component' and p.instance = '' and p.provenance = 'observed'
			order by p.component_id, p.property_type_id, p.ts desc, p.id desc) x
		join component c on c.id = x.id::uuid
		where (x.key = $1 and (x.v = any($3::text[]) or split_part(x.v, '.', 1) = any($3::text[])))
		   or (x.key = $2 and x.v = any($4::text[]))`, keyHostname, keyMACAddress, names, macs)
	if err != nil {
		return nil, fmt.Errorf("storage: components a neighbor's address names: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, name, key, v string
		if err := rows.Scan(&id, &name, &key, &v); err != nil {
			return nil, fmt.Errorf("storage: components a neighbor's address names: %w", err)
		}
		k := add(id, name)
		if key == keyHostname {
			k.Hostnames = append(k.Hostnames, v)
		} else {
			k.MACs = append(k.MACs, v)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: components a neighbor's address names: %w", err)
	}
	out := make([]discovery.Known, 0, len(order))
	for _, id := range order {
		out = append(out, *known[id])
	}
	return out, nil
}
