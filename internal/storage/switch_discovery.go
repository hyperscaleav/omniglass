package storage

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/hyperscaleav/omniglass/internal/discovery"
	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/hyperscaleav/omniglass/internal/relationship"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/jackc/pgx/v5"
)

// Switch port discovery (#2875, ADR-2875): the server's pass over every
// switch whose driver reads its LLDP neighbor table or its forwarding table.
// It reads each switch's live rows of those tables and of its port table,
// pairs them with the components they name (discovery.MatchSwitchPorts) and
// reconciles the switch's waiting proposals with what it found. It writes
// relationship proposals only (#3754), never a relationship: a person decides
// each in the approvals inbox.

// The keys a switch's tables are read into (internal/seed/drivers.yaml,
// gantry-poe-snmp): the port table's ifIndex, the LLDP neighbor's system
// name, chassis id and port id, and the forwarding table's port.
const (
	keyPortIndex     = "port-index"
	keyLLDPName      = "lldp-neighbor-name"
	keyLLDPChassisID = "lldp-neighbor-chassis-id"
	keyLLDPPortID    = "lldp-neighbor-port-id"
	keyFDBPort       = "fdb-port"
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
	if err := lockAdvisory(ctx, tx, proposalSourceLock(SourceSwitchTables)); err != nil {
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
		var found []ProposedRelationship
		for _, m := range discovery.MatchSwitchPorts(tables, known) {
			e := ProposedRelationship{Type: relationship.TypeConnection, UpstreamID: sw, UpstreamInstance: m.Port, DownstreamID: m.Component}
			for _, ev := range m.Evidence {
				e.Evidence = append(e.Evidence, ProposalEvidence(ev))
			}
			found = append(found, e)
		}
		opened, withdrawn, err := reconcileRelationshipProposals(ctx, tx, SourceSwitchTables, sw, found, now)
		if err != nil {
			return out, err
		}
		out.Switches++
		out.Opened += opened
		out.Withdrawn += withdrawn
	}
	// A switch no longer read (its driver detached, its tables gone) keeps
	// no waiting proposal.
	tag, err := tx.Exec(ctx, `delete from relationship_proposal
		where source = $1 and state = 'waiting' and not (upstream_component_id = any($2::uuid[]))`, SourceSwitchTables, switches)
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
// not read: the switch no longer sees it.
func (p *PG) switchTables(ctx context.Context, sw string) (discovery.SwitchTables, error) {
	t := discovery.SwitchTables{Switch: sw}
	keys, err := p.ComponentInstances(ctx, sw, "", scope.Set{All: true})
	if err != nil {
		return t, fmt.Errorf("storage: the tables of switch %s: %w", sw, err)
	}
	byKey := map[string]map[string]string{}
	var lldpRows []string
	for _, k := range keys {
		vals := map[string]string{}
		for _, in := range k.Instances {
			if in.Presence != PresenceLive {
				continue
			}
			var s string
			if json.Unmarshal(in.Value, &s) != nil {
				s = strings.Trim(string(in.Value), `"`)
			}
			vals[in.Instance] = s
			if k.Key == keyPortIndex {
				t.Ports = append(t.Ports, discovery.Port{Name: in.Instance, Index: s})
			}
			if k.Key == keyLLDPName || k.Key == keyLLDPChassisID {
				if !slices.Contains(lldpRows, in.Instance) {
					lldpRows = append(lldpRows, in.Instance)
				}
			}
		}
		byKey[k.Key] = vals
	}
	for _, row := range lldpRows {
		t.Neighbors = append(t.Neighbors, discovery.LLDPRow{Row: row, SystemName: byKey[keyLLDPName][row],
			ChassisID: byKey[keyLLDPChassisID][row], PortID: byKey[keyLLDPPortID][row]})
	}
	for row, port := range byKey[keyFDBPort] {
		t.Forwarding = append(t.Forwarding, discovery.FDBRow{Row: row, Port: port})
	}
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

// ProposedRelationship is what a source found: a relationship in its own
// shape (a type, both component ends and the upstream's row) and the evidence
// for it.
type ProposedRelationship struct {
	Type             string
	UpstreamID       string
	UpstreamInstance string
	DownstreamID     string
	Evidence         []ProposalEvidence
}

// reconcileRelationshipProposals brings source's waiting proposals on one
// upstream to what it found, in tx, and returns how many it opened and
// withdrew. A finding already made exactly (a live relationship of the same
// type, ends and row) is skipped. Any other opens a proposal, or refreshes
// the one it already is: an approved one whose relationship has since ended
// or moved waits again, and a rejected one stays rejected. Every waiting
// proposal of the source on the upstream it did not find is withdrawn
// (deleted: a waiting proposal is the source's state, never an operator's).
func reconcileRelationshipProposals(ctx context.Context, tx pgx.Tx, source, upstreamID string, found []ProposedRelationship, now time.Time) (opened, withdrawn int, err error) {
	// Never nil: pgx sends a nil slice as NULL, and "not (id = any(NULL))"
	// is NULL, which would withdraw nothing when nothing is found.
	kept := []string{}
	for _, e := range found {
		t, _ := relationship.ByName(e.Type)
		var made bool
		if err := tx.QueryRow(ctx, `select exists(select 1 from `+t.Table()+` where upstream_component_id = $1 and downstream_component_id = $2
				and upstream_instance is not distinct from nullif($3, '') and downstream_instance is null and ended_at is null)`,
			e.UpstreamID, e.DownstreamID, e.UpstreamInstance).Scan(&made); err != nil {
			return 0, 0, fmt.Errorf("storage: read the relationship made: %w", err)
		}
		if made {
			continue
		}
		ev, err := json.Marshal(e.Evidence)
		if err != nil {
			return 0, 0, fmt.Errorf("storage: proposal evidence: %w", err)
		}
		var id string
		var inserted bool
		if err := tx.QueryRow(ctx, `
			insert into relationship_proposal (relationship_type, upstream_component_id, upstream_instance, downstream_component_id, source, evidence, proposed_at, observed_at)
			values ($1, $2, nullif($3, ''), $4, $5, $6, $7, $7)
			on conflict on constraint relationship_proposal_key do update set
				evidence = excluded.evidence, observed_at = excluded.observed_at, source = excluded.source,
				state = case when relationship_proposal.state = 'rejected' then 'rejected' else 'waiting' end,
				proposed_at = case when relationship_proposal.state = 'approved' then excluded.proposed_at else relationship_proposal.proposed_at end,
				decided_at = case when relationship_proposal.state = 'rejected' then relationship_proposal.decided_at end,
				decided_by = case when relationship_proposal.state = 'rejected' then relationship_proposal.decided_by end
			returning id::text, (xmax = 0) or (proposed_at = $7 and state = 'waiting')`,
			e.Type, e.UpstreamID, e.UpstreamInstance, e.DownstreamID, source, ev, now).Scan(&id, &inserted); err != nil {
			return 0, 0, fmt.Errorf("storage: write relationship proposal: %w", err)
		}
		if inserted {
			opened++
		}
		kept = append(kept, id)
	}
	tag, err := tx.Exec(ctx, `delete from relationship_proposal
		where upstream_component_id = $1 and source = $2 and state = 'waiting' and not (id = any($3::uuid[]))`, upstreamID, source, kept)
	if err != nil {
		return 0, 0, fmt.Errorf("storage: withdraw relationship proposals: %w", err)
	}
	return opened, int(tag.RowsAffected()), nil
}
