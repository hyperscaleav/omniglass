package storage

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/relationship"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/jackc/pgx/v5"
)

// How a system gets the connections its standard declares (#3809, ADR-3809).
// Filling a slot makes each declared connection whose two positions are now
// filled, through writeConnection, and the system claims it. A refill moves
// only this system's claim, so a cable another system also claims stays.
// Making one takes component:update and command:issue on both ends, checked
// for all of them before anything is written.

// ConnectionScopes are the caller's component:update and command:issue scopes,
// what making a connection takes on each end. The zero value holds nothing.
type ConnectionScopes struct {
	ComponentUpdate, ComponentCommand scope.Set
}

// ConnectionRight is a permission a caller lacks on a component, by name only:
// the component may be one the caller cannot open.
type ConnectionRight struct{ Component, Permission string }

// ConnectionRightsError refuses a write that would make or move a connection to
// a caller who lacks a right on one of its ends.
type ConnectionRightsError struct{ Missing []ConnectionRight }

func (e *ConnectionRightsError) Error() string {
	parts := make([]string, len(e.Missing))
	for i, m := range e.Missing {
		parts[i] = m.Permission + " on " + m.Component
	}
	return "storage: a connection needs " + strings.Join(parts, ", ")
}

// portsFit is whether a connection's two ports serve a declared connection: a
// port the standard does not name is any port.
func portsFit(haveFrom, haveTo, wantFrom, wantTo string) bool {
	return (wantFrom == "" || haveFrom == "" || haveFrom == wantFrom) && (wantTo == "" || haveTo == "" || haveTo == wantTo)
}

// portsHeld is whether a connection already says every port the standard names.
func portsHeld(haveFrom, haveTo, wantFrom, wantTo string) bool {
	return (wantFrom == "" || haveFrom == wantFrom) && (wantTo == "" || haveTo == wantTo)
}

// wiredCable is a live connection as the wiring reads it.
type wiredCable struct {
	ID, Kind, FromID, FromPort, ToID, ToPort string
}

// wire is one declared connection in one system whose two positions are filled.
type wire struct {
	// Line is what the system expects: the declared connection with the ports
	// the system chose in place of the standard's.
	Line StandardConnection
	// Declared is the line as the standard has it.
	Declared     StandardConnection
	Choice       connectionChoice
	FromID, ToID string
	// Claimed is the connection this system holds for the line, nil for none.
	Claimed *wiredCable
}

// settled is whether there is nothing to make for the system: it holds the
// connection the line asks for, or says the line is not wired here.
func (w wire) settled() bool {
	if w.Choice.NotWired {
		return true
	}
	c := w.Claimed
	return c != nil && c.FromID == w.FromID && c.ToID == w.ToID && c.Kind == w.Line.Kind &&
		portsHeld(c.FromPort, c.ToPort, w.Line.From.Port, w.Line.To.Port)
}

func (w wire) spec() connectionSpec {
	return connectionSpec{Kind: w.Line.Kind, FromID: w.FromID, FromPort: w.Line.From.Port, ToID: w.ToID, ToPort: w.Line.To.Port, By: relationship.ByHand}
}

// hasWiring is whether the system's standard declares any connection.
func hasWiring(ctx context.Context, q querier, systemID string) (bool, error) {
	var ok bool
	if err := q.QueryRow(ctx, `select exists (select 1 from standard_connection l join system s on s.standard_id = l.standard_id where s.id = $1::uuid)`,
		systemID).Scan(&ok); err != nil {
		return false, fmt.Errorf("storage: read the system's declared connections: %w", err)
	}
	return ok, nil
}

// lockWiring makes the writes that wire one system take turns, so two slots
// filled at once each see the other.
func lockWiring(ctx context.Context, tx pgx.Tx, systemID string) error {
	return lockAdvisory(ctx, tx, "system-wiring/"+systemID)
}

// filling is a component about to take a position, not yet written.
type filling struct {
	slot      string
	position  int
	component string
}

// readWires is each declared connection of the system whose two positions are
// filled, with the connection the system holds for it. With in, only those the
// position in touches, with in's component in it.
//
// A write (lock) holds each line it read until it commits, so a line being
// withdrawn or edited waits for it, or it waits and reads what is left.
func readWires(ctx context.Context, q querier, systemID string, in *filling, lock bool) ([]wire, error) {
	query := standardConnectionSQL + `
		join system s on s.standard_id = l.standard_id
		where s.id = $1::uuid order by l.created_at, l.id`
	if lock {
		query += ` for share of l`
	}
	lines, err := q.Query(ctx, query, systemID)
	if err != nil {
		return nil, fmt.Errorf("storage: read declared connections: %w", err)
	}
	declared, err := pgx.CollectRows(lines, func(row pgx.CollectableRow) (StandardConnection, error) { return scanStandardConnection(row) })
	if err != nil {
		return nil, fmt.Errorf("storage: read declared connections: %w", err)
	}
	type at struct {
		slot     string
		position int
	}
	occupants := map[at]string{}
	rows, err := q.Query(ctx, `select r.name, f.position, m.upstream_component_id::text
		from slot_fill f
		join system s on s.id = f.system_id
		join system_slot r on r.id = f.slot_id and r.standard_id = s.standard_id
		join membership_relationship m on m.id = f.membership_relationship_id
		where f.system_id = $1::uuid and m.upstream_component_id is not null`, systemID)
	if err != nil {
		return nil, fmt.Errorf("storage: read who fills the slots: %w", err)
	}
	var k at
	var component string
	if _, err := pgx.ForEachRow(rows, []any{&k.slot, &k.position, &component}, func() error {
		occupants[k] = component
		return nil
	}); err != nil {
		return nil, fmt.Errorf("storage: read who fills the slots: %w", err)
	}
	if in != nil {
		occupants[at{in.slot, in.position}] = in.component
	}
	claimed := map[string]wiredCable{}
	rows, err = q.Query(ctx, `select m.standard_connection_id::text, c.id::text, c.kind, c.from_component_id::text, coalesce(c.from_port, ''),
			c.to_component_id::text, coalesce(c.to_port, '')
		from connection_claim m join connection_relationship c on c.id = m.connection_id
		where m.system_id = $1::uuid and m.standard_connection_id is not null and c.ended_at is null`, systemID)
	if err != nil {
		return nil, fmt.Errorf("storage: read the system's claims: %w", err)
	}
	var line string
	var c wiredCable
	if _, err := pgx.ForEachRow(rows, []any{&line, &c.ID, &c.Kind, &c.FromID, &c.FromPort, &c.ToID, &c.ToPort}, func() error {
		claimed[line] = c
		return nil
	}); err != nil {
		return nil, fmt.Errorf("storage: read the system's claims: %w", err)
	}
	choices, err := readChoices(ctx, q, systemID)
	if err != nil {
		return nil, err
	}
	var out []wire
	for _, l := range declared {
		from, to := at{l.From.Slot, l.From.Position}, at{l.To.Slot, l.To.Position}
		if in != nil && from != (at{in.slot, in.position}) && to != (at{in.slot, in.position}) {
			continue
		}
		choice := choices[l.ID]
		w := wire{Line: choice.on(l), Declared: l, Choice: choice, FromID: occupants[from], ToID: occupants[to]}
		if w.FromID == "" || w.ToID == "" || w.FromID == w.ToID {
			continue
		}
		if held, ok := claimed[l.ID]; ok {
			w.Claimed = &held
		}
		out = append(out, w)
	}
	return out, nil
}

// readRemovals is each connection the system still claims for a line its
// standard no longer declares (the line withdrawn, its slot gone, or the
// system moved to another standard), less those an unsettled wire takes back.
// Nothing gives one up until a person applies it (#3809).
func readRemovals(ctx context.Context, q querier, systemID string, wires []wire) (map[string]removal, error) {
	rows, err := q.Query(ctx, `select c.id::text, c.kind, c.from_component_id::text, coalesce(c.from_port, ''), c.to_component_id::text, coalesce(c.to_port, ''),
			exists (select 1 from connection_claim o where o.connection_id = c.id and o.system_id is distinct from $1::uuid)
		from connection_claim m
		join system s on s.id = m.system_id
		join connection_relationship c on c.id = m.connection_id
		where m.system_id = $1::uuid and c.ended_at is null and not exists (
			select 1 from standard_connection l where l.id = m.standard_connection_id and l.standard_id = s.standard_id)`, systemID)
	if err != nil {
		return nil, fmt.Errorf("storage: read the connections to give up: %w", err)
	}
	out := map[string]removal{}
	var r removal
	if _, err := pgx.ForEachRow(rows, []any{&r.ID, &r.Kind, &r.FromID, &r.FromPort, &r.ToID, &r.ToPort, &r.Shared}, func() error {
		taken := slices.ContainsFunc(wires, func(w wire) bool {
			return !w.settled() && w.FromID == r.FromID && w.ToID == r.ToID && w.Line.Kind == r.Kind &&
				portsFit(r.FromPort, r.ToPort, w.Line.From.Port, w.Line.To.Port)
		})
		if !taken {
			out[r.ID] = r
		}
		return nil
	}); err != nil {
		return nil, fmt.Errorf("storage: read the connections to give up: %w", err)
	}
	return out, nil
}

// holdToWires holds the caller to every right the unsettled wires take:
// component:update and command:issue on both ends of each, and update on an end
// of a connection the system gives up, removals included. A component is named,
// and nothing more.
func holdToWires(ctx context.Context, q querier, wires []wire, removals map[string]removal, sc ConnectionScopes) error {
	var links []linkEnds
	var left []wiredCable
	for _, r := range removals {
		left = append(left, r.wiredCable)
	}
	for _, w := range wires {
		if w.settled() {
			continue
		}
		links = append(links, linkEnds{upID: w.FromID, downKind: relationship.KindComponent, downID: w.ToID})
		if w.Claimed != nil {
			left = append(left, *w.Claimed)
		}
	}
	lacks := map[[2]string]bool{}
	if len(links) > 0 {
		rights := RelationshipScopes{ComponentUpdate: sc.ComponentUpdate, ComponentCommand: sc.ComponentCommand}
		missing, err := missingLinkRights(ctx, q, links, rights)
		if err != nil {
			return err
		}
		for i, l := range links {
			for _, r := range missing[i] {
				lacks[[2]string{l.id(r.End), r.Permission}] = true
			}
		}
	}
	for _, c := range left {
		may, err := inScopeTreeMany(ctx, q, componentTable, []string{c.FromID, c.ToID}, sc.ComponentUpdate)
		if err != nil {
			return err
		}
		if !may[c.FromID] && !may[c.ToID] {
			lacks[[2]string{c.ToID, permComponentUpdate}] = true
		}
	}
	if len(lacks) == 0 {
		return nil
	}
	out := &ConnectionRightsError{}
	for k := range lacks {
		var name string
		if err := q.QueryRow(ctx, `select name from component where id = $1::uuid`, k[0]).Scan(&name); err != nil {
			return fmt.Errorf("storage: name a component: %w", err)
		}
		out.Missing = append(out.Missing, ConnectionRight{Component: name, Permission: k[1]})
	}
	slices.SortFunc(out.Missing, func(a, b ConnectionRight) int {
		if c := strings.Compare(a.Component, b.Component); c != 0 {
			return c
		}
		return strings.Compare(a.Permission, b.Permission)
	})
	return out
}

// lockWires takes the locks a connection write takes, once for every wire and
// every connection given up, in the one order writeConnection's callers use.
func lockWires(ctx context.Context, tx pgx.Tx, wires []wire, removals map[string]removal) error {
	if err := lockProposals(ctx, tx, SourceSwitchTables); err != nil {
		return err
	}
	var kinds, protocols []string
	for _, w := range wires {
		kinds = append(kinds, w.Line.Kind)
		if w.Claimed != nil {
			kinds = append(kinds, w.Claimed.Kind)
		}
	}
	for _, r := range removals {
		kinds = append(kinds, r.Kind)
	}
	for _, name := range kinds {
		kind, _ := connection.KindByName(name)
		for _, c := range kind.Carries {
			protocols = append(protocols, c.Protocol)
		}
	}
	return lockLinks(ctx, tx, protocols)
}

// applyWires gives the system each wire's connection and gives up each removal,
// inside tx, with its audit
// rows: what it held that no longer fits is given up, and ends when no other
// claim holds it. A wire whose input is taken by another cable, or that would
// close a loop, is left as it is, for the system's page to show. It returns every
// connection it made, changed or ended, so the
// caller knows whether there is anything to settle.
func (p *PG) applyWires(ctx context.Context, tx pgx.Tx, actorID, systemID string, wires []wire, removals map[string]removal) ([]Relationship, error) {
	wires = slices.DeleteFunc(slices.Clone(wires), wire.settled)
	if len(wires) == 0 && len(removals) == 0 {
		return nil, nil
	}
	if err := lockWires(ctx, tx, wires, removals); err != nil {
		return nil, err
	}
	// Every release first, so a cable that moves frees its input before the
	// new one asks for it.
	given := slices.Collect(maps.Keys(removals))
	for _, w := range wires {
		if w.Claimed != nil {
			given = append(given, w.Claimed.ID)
		}
	}
	slices.Sort(given)
	var changed []Relationship
	for _, id := range given {
		ended, err := p.releaseClaim(ctx, tx, actorID, systemID, id)
		if err != nil {
			return nil, err
		}
		if ended != nil {
			changed = append(changed, *ended)
		}
	}
	for _, w := range wires {
		r, err := p.connectWire(ctx, tx, actorID, systemID, w)
		if errors.Is(err, ErrConnectionExists) || errors.Is(err, ErrConnectionLoop) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if r != nil {
			changed = append(changed, *r)
		}
	}
	return changed, nil
}

// claimedRelationship is a connection's audit image with the system that took
// or gave up its claim.
type claimedRelationship struct {
	relationshipAudit
	ClaimedBy string `json:"claimed_by,omitempty"`
}

func claimImages(ctx context.Context, q querier, systemID, connectionID string) (*Relationship, string, error) {
	r, err := readRelationship(ctx, q, relationship.TypeConnection, connectionID)
	if err != nil {
		return nil, "", fmt.Errorf("storage: read the connection claimed: %w", err)
	}
	var system string
	if err := q.QueryRow(ctx, `select name from system where id = $1::uuid`, systemID).Scan(&system); err != nil {
		return nil, "", fmt.Errorf("storage: name the system: %w", err)
	}
	return r, system, nil
}

// releaseClaim gives up the system's claim on a connection. One with no
// claim left ends, and is returned.
func (p *PG) releaseClaim(ctx context.Context, tx pgx.Tx, actorID, systemID, connectionID string) (*Relationship, error) {
	before, system, err := claimImages(ctx, tx, systemID, connectionID)
	if err != nil {
		return nil, err
	}
	tag, err := tx.Exec(ctx, `delete from connection_claim where connection_id = $1::uuid and system_id = $2::uuid`,
		connectionID, systemID)
	if err != nil {
		return nil, fmt.Errorf("storage: give up a claim: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return nil, nil
	}
	var held bool
	if err := tx.QueryRow(ctx, `select exists (select 1 from connection_claim where connection_id = $1::uuid)`, connectionID).Scan(&held); err != nil {
		return nil, fmt.Errorf("storage: read the claims left: %w", err)
	}
	if held {
		return nil, writeAuditRes(ctx, tx, actorID, "update", "relationship", connectionID,
			claimedRelationship{before.audit(), system}, claimedRelationship{before.audit(), ""})
	}
	if err := p.endConnection(ctx, tx, connectionID); err != nil {
		return nil, err
	}
	return before, recordConnectionEnd(ctx, tx, actorID, before)
}

// writesChosenPort is whether taking up a cable with these ports would write
// onto it a port that only this system chose.
func (w wire) writesChosenPort(fromPort, toPort string) bool {
	spec := w.spec()
	return (spec.FromPort != w.Declared.From.Port && fromPort == "") || (spec.ToPort != w.Declared.To.Port && toPort == "")
}

// reliedOnSQL is whether others rely on a cable as it is: another system or a
// person claims it, or nothing does and it is there on its own account. Writing
// a chosen port onto one would move them by a choice that is not theirs.
// connectWire and the system's list both ask it, so the list says what an apply
// would do.
func reliedOnSQL(connection, system string) string {
	return `(not exists (select 1 from connection_claim o where o.connection_id = ` + connection + `)
		or exists (select 1 from connection_claim o where o.connection_id = ` + connection + ` and o.system_id is distinct from ` + system + `))`
}

// connectWire claims the connection already there when it serves the line, or
// makes one. It returns the connection made or changed, nil when only claimed.
func (p *PG) connectWire(ctx context.Context, tx pgx.Tx, actorID, systemID string, w wire) (*Relationship, error) {
	spec := w.spec()
	kind, _ := connection.KindByName(spec.Kind)
	protocols := make([]string, len(kind.Carries))
	for i, c := range kind.Carries {
		protocols[i] = c.Protocol
	}
	there, err := connectionsInTheWay(ctx, tx, spec, protocols)
	if err != nil {
		return nil, err
	}
	if len(there) == 0 {
		spec.Claim = &standardClaim{SystemID: systemID, LineID: w.Line.ID}
		_, made, err := p.writeConnection(ctx, tx, actorID, spec)
		if err != nil {
			return nil, err
		}
		return made, withdrawDeclaredProposals(ctx, tx, connectionShape(made), "")
	}
	old := there[0]
	if len(there) > 1 || old.UpstreamID != w.FromID || old.DownstreamID != w.ToID || old.Kind != spec.Kind ||
		!portsFit(old.UpstreamInstance, portOf(old.DownstreamInstance), spec.FromPort, spec.ToPort) {
		return nil, ErrConnectionExists
	}
	// The system may hold it for another line already, which is not this one.
	// A claim left from a line no longer declared is for none, and takes this one.
	var taken bool
	if err := tx.QueryRow(ctx, `select exists (select 1 from connection_claim m join system s on s.id = m.system_id
			join standard_connection l on l.id = m.standard_connection_id and l.standard_id = s.standard_id
			where m.connection_id = $1::uuid and m.system_id = $2::uuid)`,
		old.ID, systemID).Scan(&taken); err != nil {
		return nil, fmt.Errorf("storage: read the system's claim: %w", err)
	}
	if taken {
		return nil, ErrConnectionExists
	}
	// A port only this system chose is not written onto a connection others
	// rely on (writesChosenPort, reliedOnSQL).
	if w.writesChosenPort(old.UpstreamInstance, portOf(old.DownstreamInstance)) {
		var others bool
		if err := tx.QueryRow(ctx, `select `+reliedOnSQL("$1::uuid", "$2::uuid"),
			old.ID, systemID).Scan(&others); err != nil {
			return nil, fmt.Errorf("storage: read who else claims a connection: %w", err)
		}
		if others {
			return nil, ErrConnectionExists
		}
	}
	// A connection a deleted system left with no claim is there on its own
	// account: it keeps a claim of its own, so a system letting go of it later
	// never ends it.
	if _, err := tx.Exec(ctx, `insert into connection_claim (connection_id, source)
		select $1::uuid, $2 where not exists (select 1 from connection_claim where connection_id = $1::uuid)`, old.ID, claimHand); err != nil {
		return nil, fmt.Errorf("storage: keep a connection nothing claimed: %w", err)
	}
	if _, err := tx.Exec(ctx, `insert into connection_claim (connection_id, source, system_id, standard_connection_id) values ($1::uuid, $2, $3::uuid, $4::uuid)
			on conflict (connection_id, source, system_id) do update set standard_connection_id = excluded.standard_connection_id`,
		old.ID, claimStandard, systemID, w.Line.ID); err != nil {
		return nil, connectionWriteErr(err)
	}
	changed := !portsHeld(old.UpstreamInstance, portOf(old.DownstreamInstance), spec.FromPort, spec.ToPort)
	if changed {
		if _, err := tx.Exec(ctx, `update connection_relationship set from_port = coalesce(from_port, nullif($2, '')), to_port = coalesce(to_port, nullif($3, '')) where id = $1::uuid`,
			old.ID, spec.FromPort, spec.ToPort); err != nil {
			return nil, connectionWriteErr(err)
		}
		if _, err := tx.Exec(ctx, `delete from connection_edge where connection_id = $1::uuid`, old.ID); err != nil {
			return nil, fmt.Errorf("storage: rewrite what a connection joins: %w", err)
		}
		if _, err := tx.Exec(ctx, connectionEdgesSQL, old.ID); err != nil {
			return nil, connectionWriteErr(err)
		}
		// A port named where none was gains what is connected to it.
		if err := p.rerunRules(ctx, tx, dataChange{kind: changedPorts, components: []string{old.UpstreamID},
			ports: []string{cmp.Or(old.UpstreamInstance, spec.FromPort)}}); err != nil {
			return nil, err
		}
	}
	after, system, err := claimImages(ctx, tx, systemID, old.ID)
	if err != nil {
		return nil, err
	}
	if err := writeAuditRes(ctx, tx, actorID, "update", "relationship", old.ID,
		claimedRelationship{old.audit(), ""}, claimedRelationship{after.audit(), system}); err != nil {
		return nil, err
	}
	if !changed {
		return nil, nil
	}
	return after, nil
}

func portOf(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// Where a connection on a system comes from, and how it stands.
const (
	ConnectionFromStandard = "from_standard"
	ConnectionChangedHere  = "changed_here"
	ConnectionNotWiredHere = "not_wired_here"
	ConnectionAddedHere    = "added_here"

	ConnectionNotWired = "not_wired"

	ConnectionConnected = "connected"
	ConnectionToApply   = "to_apply"
	ConnectionBlocked   = "blocked"

	// What applying a to_apply row does.
	ConnectionAdd    = "add"
	ConnectionUpdate = "change"
	ConnectionRemove = "remove"
)

// ConnectionComponent is a component on a system's connection. ID is empty for
// one the reader cannot open, which is named and no more.
type ConnectionComponent struct{ ID, Name, Label string }

// SystemConnectionEnd is one end of a connection on a system. Slot is empty for
// a component that fills none there.
type SystemConnectionEnd struct {
	Component ConnectionComponent
	Slot      string
	SlotLabel string
	Position  int
	Port      string
}

// SystemConnection is one connection on a system: one there, or one its
// standard expects that is not made yet.
type SystemConnection struct {
	// RelationshipID is the connection, empty while none is made.
	RelationshipID string
	// LineID is the line of the standard the row is for, empty on a row for
	// none. A system's choice is made against it.
	LineID string
	// Chosen is whether the system stored a choice for the line, which it can
	// go back on.
	Chosen bool
	Kind   string
	Source string
	State  string
	// Change is what applying a to_apply row does, empty on any other.
	Change   string
	From, To SystemConnectionEnd
	// Expected is what the standard names, when the row is not that.
	ExpectedKind, ExpectedFromPort, ExpectedToPort string
	// BlockedBy is what holds the input or the port the standard names.
	BlockedBy     *ConnectionComponent
	BlockedByPort string
}

// ListSystemConnections is each connection on a system: what its standard
// declares between filled slots, then every other cable into one of its
// components.
func (p *PG) ListSystemConnections(ctx context.Context, systemName string, read, compRead scope.Set) ([]SystemConnection, error) {
	sys, err := resolveScoped(ctx, p.pool, systemConfig, systemName, read, read)
	if err != nil {
		return nil, err
	}
	return systemConnections(ctx, p.pool, sys.ID, compRead)
}

// ApplySystemConnections makes what the system's standard declares and the
// system does not have yet, all in one transaction, and returns the list after.
func (p *PG) ApplySystemConnections(ctx context.Context, actorID, systemName string, read, action, compRead scope.Set, sc ConnectionScopes) ([]SystemConnection, error) {
	var made []Relationship
	out, err := retryDeadlock(ctx, func() ([]SystemConnection, error) {
		tx, err := p.pool.Begin(ctx)
		if err != nil {
			return nil, fmt.Errorf("storage: begin apply connections: %w", err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		sys, err := resolveScoped(ctx, tx, systemConfig, systemName, read, action)
		if err != nil {
			return nil, err
		}
		if err := lockSystemForStaffing(ctx, tx, sys.ID); err != nil {
			return nil, err
		}
		if err := lockWiring(ctx, tx, sys.ID); err != nil {
			return nil, err
		}
		wires, err := readWires(ctx, tx, sys.ID, nil, true)
		if err != nil {
			return nil, err
		}
		removals, err := readRemovals(ctx, tx, sys.ID, wires)
		if err != nil {
			return nil, err
		}
		if err := holdToWires(ctx, tx, wires, removals, sc); err != nil {
			return nil, err
		}
		if made, err = p.applyWires(ctx, tx, actorID, sys.ID, wires, removals); err != nil {
			return nil, err
		}
		list, err := systemConnections(ctx, tx, sys.ID, compRead)
		if err != nil {
			return nil, err
		}
		if err := tx.Commit(ctx); err != nil {
			return nil, fmt.Errorf("storage: commit apply connections: %w", err)
		}
		return list, nil
	})
	if err != nil {
		return nil, err
	}
	if len(made) > 0 {
		p.settleEvents(ctx)
	}
	return out, nil
}

// systemCable is a live connection a system's list may show.
type systemCable struct {
	wiredCable
	// Held is whether this system claims it for its standard.
	Held bool
	// ReliedOn is whether others rely on it as it is (reliedOnSQL).
	ReliedOn bool
}

// removal is a connection the system is to give up. Shared is whether another
// claim will keep it.
type removal struct {
	wiredCable
	Shared bool
}

func systemConnections(ctx context.Context, q querier, systemID string, compRead scope.Set) ([]SystemConnection, error) {
	wires, err := readWires(ctx, q, systemID, nil, false)
	if err != nil {
		return nil, err
	}
	// Every cable into a member or claimed by the system, and every one into an
	// end of a declared connection, which may hold its input.
	targets := make([]string, 0, len(wires))
	for _, w := range wires {
		targets = append(targets, w.ToID)
	}
	// A union, so each way in reads its own index rather than every cable.
	rows, err := q.Query(ctx, `with mine as (
			select id from connection_relationship where ended_at is null
				and to_component_id in (select upstream_component_id from membership_relationship where downstream_system_id = $1::uuid and upstream_component_id is not null)
			union select id from connection_relationship where ended_at is null and to_component_id = any($2::uuid[])
			union select connection_id from connection_claim where system_id = $1::uuid)
		select c.id::text, c.kind, c.from_component_id::text, coalesce(c.from_port, ''), c.to_component_id::text, coalesce(c.to_port, ''),
			exists (select 1 from connection_claim m where m.connection_id = c.id and m.system_id = $1::uuid),
			`+reliedOnSQL("c.id", "$1::uuid")+`
		from connection_relationship c
		where c.ended_at is null and c.id in (select id from mine)
		order by c.created_at, c.id`, systemID, targets)
	if err != nil {
		return nil, fmt.Errorf("storage: read the system's connections: %w", err)
	}
	cables, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (systemCable, error) {
		var c systemCable
		return c, row.Scan(&c.ID, &c.Kind, &c.FromID, &c.FromPort, &c.ToID, &c.ToPort, &c.Held, &c.ReliedOn)
	})
	if err != nil {
		return nil, fmt.Errorf("storage: read the system's connections: %w", err)
	}

	removals, err := readRemovals(ctx, q, systemID, wires)
	if err != nil {
		return nil, err
	}
	shown := map[string]bool{}
	var out []SystemConnection
	for _, w := range wires {
		row := SystemConnection{LineID: w.Line.ID, Chosen: w.Choice != (connectionChoice{}), Kind: w.Line.Kind, Source: ConnectionFromStandard, State: ConnectionToApply,
			From: wireEnd(w.FromID, w.Line.From), To: wireEnd(w.ToID, w.Line.To)}
		if w.Choice.NotWired {
			row.Source, row.State = ConnectionNotWiredHere, ConnectionNotWired
			out = append(out, row)
			continue
		}
		from := func(c wiredCable) {
			row.RelationshipID, row.Kind = c.ID, c.Kind
			row.From.Component.ID, row.From.Port = c.FromID, c.FromPort
			row.To.Component.ID, row.To.Port = c.ToID, c.ToPort
			row.ExpectedKind, row.ExpectedFromPort, row.ExpectedToPort = w.Line.Kind, w.Line.From.Port, w.Line.To.Port
			shown[c.ID] = true
		}
		switch {
		case w.settled():
			row.State = ConnectionConnected
			from(*w.Claimed)
			row.ExpectedKind, row.ExpectedFromPort, row.ExpectedToPort = "", "", ""
		case w.Claimed != nil:
			// The line or the slot has changed since: what is held shows, with
			// what the standard asks for now.
			from(*w.Claimed)
			row.From.Slot, row.From.SlotLabel, row.From.Position = "", "", 0
			row.To.Slot, row.To.SlotLabel, row.To.Position = "", "", 0
			if w.Claimed.FromID == w.FromID {
				row.From = wireEnd(w.FromID, w.Line.From)
				row.From.Port = w.Claimed.FromPort
			}
			if w.Claimed.ToID == w.ToID {
				row.To = wireEnd(w.ToID, w.Line.To)
				row.To.Port = w.Claimed.ToPort
			}
		default:
			held, same, other := inTheWayOfWire(w, cables, shown, removals)
			switch {
			case held != nil:
				// The cable is there and the system has not taken it up.
				from(held.wiredCable)
				row.ExpectedKind, row.ExpectedFromPort, row.ExpectedToPort = "", "", ""
			case same != nil:
				row.Source, row.State = ConnectionChangedHere, ConnectionConnected
				from(same.wiredCable)
			case other != nil:
				row.State = ConnectionBlocked
				row.BlockedBy, row.BlockedByPort = &ConnectionComponent{ID: other.FromID}, other.FromPort
				if other.ToID != w.ToID {
					row.BlockedBy = &ConnectionComponent{ID: other.ToID}
				}
			}
		}
		if w.changed() && row.Source == ConnectionFromStandard {
			// What the standard says, beside what this system chose.
			row.Source, row.ExpectedKind = ConnectionChangedHere, w.Declared.Kind
			row.ExpectedFromPort, row.ExpectedToPort = w.Declared.From.Port, w.Declared.To.Port
		}
		if row.State == ConnectionToApply {
			row.Change = ConnectionAdd
			if w.Claimed != nil {
				row.Change = ConnectionUpdate
			}
		}
		out = append(out, row)
	}
	members, err := memberSlots(ctx, q, systemID)
	if err != nil {
		return nil, err
	}
	for _, c := range cables {
		_, member := members[c.ToID]
		if shown[c.ID] || (!member && !c.Held) {
			continue
		}
		source := ConnectionAddedHere
		if c.Held {
			source = ConnectionFromStandard
		}
		row := SystemConnection{RelationshipID: c.ID, Kind: c.Kind, Source: source, State: ConnectionConnected,
			From: members[c.FromID], To: members[c.ToID]}
		row.From.Component.ID, row.From.Port = c.FromID, c.FromPort
		row.To.Component.ID, row.To.Port = c.ToID, c.ToPort
		if _, going := removals[c.ID]; going {
			row.State, row.Change = ConnectionToApply, ConnectionRemove
		}
		out = append(out, row)
	}
	return out, nameConnectionEnds(ctx, q, out, compRead)
}

func wireEnd(component string, end StandardConnectionEnd) SystemConnectionEnd {
	return SystemConnectionEnd{Component: ConnectionComponent{ID: component}, Slot: end.Slot, SlotLabel: end.SlotLabel, Position: end.Position, Port: end.Port}
}

// inTheWayOfWire finds, for a declared connection the system holds nothing for,
// the cable that serves it (held), else one between the same two components for
// the same thing (same), else one holding its input (other).
func inTheWayOfWire(w wire, cables []systemCable, shown map[string]bool, removals map[string]removal) (held, same, other *systemCable) {
	kind, _ := connection.KindByName(w.Line.Kind)
	carries := func(name string) bool {
		k, _ := connection.KindByName(name)
		return slices.ContainsFunc(k.Carries, func(a connection.Carried) bool {
			return slices.ContainsFunc(kind.Carries, func(b connection.Carried) bool { return a.Protocol == b.Protocol })
		})
	}
	for i := range cables {
		c := &cables[i]
		if shown[c.ID] || c.ToID != w.ToID {
			continue
		}
		onInput := w.Line.To.Port != "" && c.ToPort == w.Line.To.Port
		pair := c.FromID == w.FromID && (c.ToPort == "" || w.Line.To.Port == "" || onInput) && carries(c.Kind)
		// One the system is to give up is not what the standard asks for, and
		// one it alone holds frees its input when applied.
		r, going := removals[c.ID]
		if going {
			onInput = onInput && r.Shared
		}
		fits := pair && c.Kind == w.Line.Kind && portsFit(c.FromPort, c.ToPort, w.Line.From.Port, w.Line.To.Port)
		switch {
		// One that fits but would take a port only this system chose, while
		// others rely on it, is not taken up: it stands in the way.
		case fits && c.ReliedOn && w.writesChosenPort(c.FromPort, c.ToPort):
			other = c
		case fits:
			held = c
		case pair && !going:
			same = c
		case onInput:
			other = c
		}
	}
	return held, same, other
}

// memberSlots is each member component of a system, with the slot it fills
// there if it fills one.
func memberSlots(ctx context.Context, q querier, systemID string) (map[string]SystemConnectionEnd, error) {
	rows, err := q.Query(ctx, `select m.upstream_component_id::text, coalesce(r.name, ''), coalesce(r.label, ''), coalesce(f.position, 0)
		from membership_relationship m
		left join slot_fill f on f.membership_relationship_id = m.id
		left join system_slot r on r.id = f.slot_id
		where m.downstream_system_id = $1::uuid and m.upstream_component_id is not null`, systemID)
	if err != nil {
		return nil, fmt.Errorf("storage: read the system's members: %w", err)
	}
	out := map[string]SystemConnectionEnd{}
	var id string
	var end SystemConnectionEnd
	if _, err := pgx.ForEachRow(rows, []any{&id, &end.Slot, &end.SlotLabel, &end.Position}, func() error {
		out[id] = end
		return nil
	}); err != nil {
		return nil, fmt.Errorf("storage: read the system's members: %w", err)
	}
	return out, nil
}

// nameConnectionEnds names every component on the list. One the reader cannot
// open is its name and label alone: no id and no port (ADR-4472). The ports are
// read first all the same, since where a connection comes from is worked out from them.
func nameConnectionEnds(ctx context.Context, q querier, list []SystemConnection, compRead scope.Set) error {
	var all []*ConnectionComponent
	for i := range list {
		all = append(all, &list[i].From.Component, &list[i].To.Component)
		if list[i].BlockedBy != nil {
			all = append(all, list[i].BlockedBy)
		}
	}
	if len(all) == 0 {
		return nil
	}
	ids := make([]string, len(all))
	for i, c := range all {
		ids[i] = c.ID
	}
	slices.Sort(ids)
	ids = slices.Compact(ids)
	readable, err := inScopeTreeMany(ctx, q, componentTable, ids, compRead)
	if err != nil {
		return err
	}
	rows, err := q.Query(ctx, `select id::text, name, coalesce(label, '') from component where id = any($1::uuid[])`, ids)
	if err != nil {
		return fmt.Errorf("storage: name the connected components: %w", err)
	}
	names := map[string]ConnectionComponent{}
	var n ConnectionComponent
	if _, err := pgx.ForEachRow(rows, []any{&n.ID, &n.Name, &n.Label}, func() error {
		names[n.ID] = n
		return nil
	}); err != nil {
		return fmt.Errorf("storage: name the connected components: %w", err)
	}
	name := func(c *ConnectionComponent) (open bool) {
		id := c.ID
		*c = names[id]
		if !readable[id] {
			c.ID = ""
		}
		return readable[id]
	}
	for i := range list {
		row := &list[i]
		if !name(&row.From.Component) {
			row.From.Port, row.ExpectedFromPort = "", ""
		}
		if !name(&row.To.Component) {
			row.To.Port, row.ExpectedToPort = "", ""
		}
		if row.BlockedBy != nil && !name(row.BlockedBy) {
			row.BlockedByPort = ""
		}
	}
	return nil
}
