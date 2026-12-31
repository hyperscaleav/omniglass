package storage

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/correlate"
	"github.com/hyperscaleav/omniglass/internal/relationship"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Connections (#3752, ADR-3752). A connection is a cable or a link from an
// output on one component to an input on another. It is stored in
// connection_relationship, with what it carries
// (connection_relationship_protocol) and who relies on it (connection_claim).
//
// Carrying is not depending. What a cable carries says which way things flow,
// for people. What depends on what is one way only: each protocol names the
// end that provides it, and the other end depends on that one. A protocol with
// no provider is only carried, and joins nothing.
//
// connection_edge is worked out from those tables and written with them, one
// row for each protocol of a live connection that has a provider, with the
// host links of component_dependency copied in. The alarm, hold and polling
// reads walk it and nothing else.
//
// A connection is a relationship type (#4165): it is made, read, ended and
// purged through the relationship reads and writes (relationships.go), which
// come here for what is a connection's own. Every write goes through
// writeConnection and endConnection, whatever its source.

// Connection sentinels.
var (
	// ErrConnectionInvalid is a connection whose shape is wrong on its own: an
	// unknown kind, a power cord with no outlet, a port too long, or a record.
	ErrConnectionInvalid = errors.New("storage: the connection is invalid")
	// ErrConnectionExists is a connection to an input that already has one, or
	// a second between the same two components for the same thing.
	ErrConnectionExists = errors.New("storage: the two are already connected for this")
	// ErrConnectionLoop is a connection whose provider already depends, through
	// others that carry the same thing, on the end it would provide for.
	ErrConnectionLoop = errors.New("storage: the connection would close a loop")
)

// ConnectionPortMax is the longest port name a connection holds, in
// characters; the table's CHECK holds the same bound.
const ConnectionPortMax = 64

// The sources of a claim on a connection. The migration that moved the old
// links in wrote a third, backfill.
const (
	claimHand     = "hand"
	claimProposal = "proposal"
	claimStandard = "standard"
)

// linkedPairsSQL is, as a FROM item, each component (component_id) that
// depends on another (upstream_id) where the derived rows e meet where, each
// pair once. One cable can carry two protocols, so connection_edge can hold a
// pair twice: a read that counts or lists pairs goes through this. It may name
// an item to its left.
func linkedPairsSQL(where string) string {
	return `lateral (select distinct e.dependent_component_id as component_id, e.provider_component_id as upstream_id
		from connection_edge e where ` + where + `)`
}

// textArraySQL is names as a SQL array. The names are the code's own words,
// never a caller's.
func textArraySQL(names []string) string {
	return "array['" + strings.Join(names, "', '") + "']::text[]"
}

// loopProtocols is the protocols a loop is looked for along when a component
// comes to depend on another for protocol. What carries a signal is one group:
// a display fed a picture by the processor it also controls is a loop.
func loopProtocols(protocol string) []string {
	if signal := []string{connection.ProtocolAudio, connection.ProtocolRS232Control, connection.ProtocolVideo}; slices.Contains(signal, protocol) {
		return signal
	}
	return []string{protocol}
}

// lockLinks takes, in one order, the lock of each group of protocols
// (loopProtocols), so two writers of one group take turns: neither can close a
// loop, or fill a place, the other has not committed yet.
func lockLinks(ctx context.Context, tx pgx.Tx, protocols []string) error {
	groups := make([]string, 0, len(protocols))
	for _, p := range protocols {
		groups = append(groups, loopProtocols(p)[0])
	}
	slices.Sort(groups)
	for _, g := range slices.Compact(groups) {
		if err := lockAdvisory(ctx, tx, "connection:"+g); err != nil {
			return err
		}
	}
	return nil
}

// loops is whether provider already depends on dependent for protocol, however
// far up, so that dependent coming to depend on provider would close a loop.
func loops(ctx context.Context, tx pgx.Tx, dependent, provider, protocol string) (bool, error) {
	var loop bool
	if err := tx.QueryRow(ctx, `
		with recursive up(id) as (
			select provider_component_id from connection_edge where dependent_component_id = $1::uuid and protocol = any($3)
			union
			select d.provider_component_id from connection_edge d join up on d.dependent_component_id = up.id where d.protocol = any($3)
		)
		select exists (select 1 from up where id = $2::uuid)`, provider, dependent, loopProtocols(protocol)).Scan(&loop); err != nil {
		return false, fmt.Errorf("storage: check for a dependency loop: %w", err)
	}
	return loop, nil
}

// connectionSpec is one connection to make. Carries is what it carries, nil
// for what its kind does. A port nobody named is "". By is how it is made, as on
// any relationship.
type connectionSpec struct {
	Kind             string
	FromID, FromPort string
	ToID, ToPort     string
	By               string
	Carries          []connection.Carried
	// Claim is the system's line this connection is made for, nil for one a
	// person or a proposal makes.
	Claim *standardClaim
}

// standardClaim is a system's claim for one connection its standard declares.
type standardClaim struct{ SystemID, LineID string }

// writeConnection is the one write rule, inside tx, with its audit rows. It
// makes the connection, or moves the one already there, or refuses.
//
// One is already there when it holds the same input port, or joins the same
// two components with a protocol in common and either names no input port. An
// input takes one cable. So a person's write is refused (ErrConnectionExists),
// and an approved proposal moves it: the old connection ends and a new one is
// made. A loop is refused however it is made (ErrConnectionLoop).
//
// It returns the connections that ended, and the one made.
func writeConnection(ctx context.Context, tx pgx.Tx, actorID string, spec connectionSpec) ([]Relationship, *Relationship, error) {
	kind, ok := connection.KindByName(spec.Kind)
	if !ok {
		return nil, nil, fmt.Errorf("%w: %q is no kind of connection", ErrConnectionInvalid, spec.Kind)
	}
	if spec.FromID == spec.ToID {
		return nil, nil, fmt.Errorf("%w: a component does not connect to itself", ErrConnectionInvalid)
	}
	carries := spec.Carries
	if carries == nil {
		carries = kind.Carries
	}
	protocols, ways, given := make([]string, len(carries)), make([]string, len(carries)), make([]string, len(carries))
	for i, c := range carries {
		protocols[i], ways[i], given[i] = c.Protocol, c.Direction, c.Provider
	}
	if err := lockLinks(ctx, tx, protocols); err != nil {
		return nil, nil, err
	}
	there, err := connectionsInTheWay(ctx, tx, spec, protocols)
	if err != nil {
		return nil, nil, err
	}
	if len(there) > 0 && spec.By != relationship.ByProposal {
		return nil, nil, ErrConnectionExists
	}
	for _, old := range there {
		if err := endConnection(ctx, tx, old.ID); err != nil {
			return nil, nil, err
		}
	}
	// After what is there has ended, so a move is not refused for the
	// connection it replaces.
	for _, c := range carries {
		dependent, provider := spec.ToID, spec.FromID
		switch c.Provider {
		case connection.EndNone:
			continue
		case connection.EndTo:
			dependent, provider = provider, dependent
		}
		if loop, err := loops(ctx, tx, dependent, provider, c.Protocol); err != nil {
			return nil, nil, err
		} else if loop {
			return nil, nil, ErrConnectionLoop
		}
	}
	var id string
	err = tx.QueryRow(ctx, `insert into connection_relationship (from_component_id, from_port, to_component_id, to_port, kind, medium, reached_through, by)
		values ($1::uuid, nullif($2, ''), $3::uuid, nullif($4, ''), $5, $6, $7, $8) returning id::text`,
		spec.FromID, spec.FromPort, spec.ToID, spec.ToPort, kind.Name, kind.Medium, kind.ReachedThrough, spec.By).Scan(&id)
	if err != nil {
		return nil, nil, connectionWriteErr(err)
	}
	if _, err := tx.Exec(ctx, `insert into connection_relationship_protocol (connection_id, protocol, direction, provider)
		select $1::uuid, * from unnest($2::text[], $3::text[], $4::text[])`, id, protocols, ways, given); err != nil {
		return nil, nil, connectionWriteErr(err)
	}
	source, system, line := claimOf(spec.By), "", ""
	if spec.Claim != nil {
		source, system, line = claimStandard, spec.Claim.SystemID, spec.Claim.LineID
	}
	if _, err := tx.Exec(ctx, `insert into connection_claim (connection_id, source, system_id, standard_connection_id)
		values ($1::uuid, $2, nullif($3, '')::uuid, nullif($4, '')::uuid)`, id, source, system, line); err != nil {
		return nil, nil, connectionWriteErr(err)
	}
	if _, err := tx.Exec(ctx, connectionEdgesSQL, id); err != nil {
		return nil, nil, connectionWriteErr(err)
	}
	made, err := readRelationship(ctx, tx, relationship.TypeConnection, id)
	if err != nil {
		return nil, nil, fmt.Errorf("storage: read the connection made: %w", err)
	}
	if err := recordConnectionWrite(ctx, tx, actorID, there, made); err != nil {
		return nil, nil, err
	}
	return there, made, nil
}

// connectionEdgesSQL writes connection $1's derived rows: one for each
// protocol that has a provider, from the end that provides it to the end that
// depends on it.
const connectionEdgesSQL = `insert into connection_edge
		(connection_id, protocol, provider_component_id, provider_port, dependent_component_id, dependent_port, reached_through)
	select c.id, p.protocol,
		case p.provider when 'from' then c.from_component_id else c.to_component_id end,
		case p.provider when 'from' then c.from_port else c.to_port end,
		case p.provider when 'from' then c.to_component_id else c.from_component_id end,
		case p.provider when 'from' then c.to_port else c.from_port end,
		c.reached_through and p.provider = 'from'
	from connection_relationship c join connection_relationship_protocol p on p.connection_id = c.id
	where c.id = $1::uuid and c.ended_at is null and p.provider <> 'none'`

// inTheWaySQL is whether the connection c is live and a new one from from to
// to, at the input port toPort (empty when none is named), that carries one of
// protocols cannot stand beside it. It is the one place that says so: the write
// rule and what a proposal says it moves both read it.
func inTheWaySQL(from, to, toPort, protocols string) string {
	return `c.to_component_id = ` + to + ` and c.ended_at is null
		  and (c.to_port = nullif(` + toPort + `, '')
			or (c.from_component_id = ` + from + ` and (c.to_port is null or ` + toPort + ` = '')
				and exists (select 1 from connection_relationship_protocol cp where cp.connection_id = c.id and cp.protocol = any(` + protocols + `))))`
}

// connectionsInTheWay is the live connections spec cannot stand beside, each
// row locked: the one on its input port, and any between its two components
// that carries one of protocols while either of the two names no input port.
func connectionsInTheWay(ctx context.Context, tx pgx.Tx, spec connectionSpec, protocols []string) ([]Relationship, error) {
	ids, err := collectStrings(ctx, tx, `select c.id::text from connection_relationship c
		where `+inTheWaySQL("$1::uuid", "$2::uuid", "$3::text", "$4::text[]")+`
		order by c.id for update of c`, spec.FromID, spec.ToID, spec.ToPort, protocols)
	if err != nil {
		return nil, fmt.Errorf("storage: read what is already connected: %w", err)
	}
	var out []Relationship
	for _, id := range ids {
		r, err := readRelationship(ctx, tx, relationship.TypeConnection, id)
		if err != nil {
			return nil, fmt.Errorf("storage: read what is already connected: %w", err)
		}
		out = append(out, *r)
	}
	return out, nil
}

// endConnection ends a live connection: its row stays, stamped, and its claims
// and derived rows go. ErrRelationshipEnded when it is not live, as when
// another transaction ended it first.
func endConnection(ctx context.Context, tx pgx.Tx, id string) error {
	// A transaction can start before the one that made the connection, so its
	// clock is held to no earlier than that.
	tag, err := tx.Exec(ctx, `update connection_relationship set ended_at = greatest(created_at, now()) where id = $1::uuid and ended_at is null`, id)
	if err != nil {
		return fmt.Errorf("storage: end a connection: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrRelationshipEnded
	}
	if _, err := tx.Exec(ctx, `delete from connection_claim where connection_id = $1::uuid`, id); err != nil {
		return fmt.Errorf("storage: end a connection's claims: %w", err)
	}
	if _, err := tx.Exec(ctx, `delete from connection_edge where connection_id = $1::uuid`, id); err != nil {
		return fmt.Errorf("storage: end what a connection joins: %w", err)
	}
	return nil
}

// recordConnectionWrite writes a connection write's audit rows and tells the
// outposts it concerns. A move between the same two components by the same kind
// is one update, on the connection that ended, naming the one that took its
// place. Any other connection that made way is an end. What a seed makes writes
// no audit row, as with any relationship.
func recordConnectionWrite(ctx context.Context, tx pgx.Tx, actorID string, ended []Relationship, made *Relationship) error {
	moved := false
	for i := range ended {
		old := &ended[i]
		if !moved && old.DownstreamID == made.DownstreamID && old.UpstreamID == made.UpstreamID && old.Kind == made.Kind {
			// The pair still stands, so no outpost's worklist changes.
			moved = true
			after := made.audit()
			after.MovedTo = made.ID
			if err := writeAuditRes(ctx, tx, actorID, "update", "relationship", old.ID, old.audit(), after); err != nil {
				return err
			}
			continue
		}
		if err := recordConnectionEnd(ctx, tx, actorID, old); err != nil {
			return err
		}
	}
	if moved {
		return nil
	}
	if err := announceConnection(ctx, tx, made); err != nil {
		return err
	}
	if !relationship.Audited(made.By) {
		return nil
	}
	return writeAuditRes(ctx, tx, actorID, "create", "relationship", made.ID, nil, made.audit())
}

// recordConnectionEnd writes the audit row of a connection that has ended and
// tells the outposts it concerns.
func recordConnectionEnd(ctx context.Context, tx pgx.Tx, actorID string, before *Relationship) error {
	if err := announceConnection(ctx, tx, before); err != nil {
		return err
	}
	after, err := readRelationship(ctx, tx, relationship.TypeConnection, before.ID)
	if err != nil {
		return fmt.Errorf("storage: read the ended connection: %w", err)
	}
	return writeAuditRes(ctx, tx, actorID, "end", "relationship", before.ID, before.audit(), after.audit())
}

// announceConnection tells the outposts that poll either end when one end is
// reached through the other: their worklists say so.
func announceConnection(ctx context.Context, tx pgx.Tx, r *Relationship) error {
	if kind, _ := connection.KindByName(r.Kind); !kind.ReachedThrough {
		return nil
	}
	return announceOutpostsOf(ctx, tx, pathEdgeOutpostsSQL, r.DownstreamID, r.UpstreamID)
}

// claimOf is the claim a connection made this way starts with: what a person
// approved is held by its proposal, and any other by hand.
func claimOf(by string) string {
	if by == relationship.ByProposal {
		return claimProposal
	}
	return claimHand
}

// validConnection holds a new connection's shape, before any row is read: a
// kind the catalog has, the port when the kind needs one, and no record.
func (spec *RelationshipSpec) validConnection() error {
	kind, ok := connection.KindByName(spec.Kind)
	switch {
	case spec.Kind == "":
		return fmt.Errorf("%w: name its kind", ErrConnectionInvalid)
	case !ok:
		return fmt.Errorf("%w: %q is no kind of connection", ErrConnectionInvalid, spec.Kind)
	case spec.Key != "" || spec.Value != "":
		return fmt.Errorf("%w: a connection takes no key and no value", ErrConnectionInvalid)
	case spec.UpstreamInstance == "" && kind.PortRequired:
		return fmt.Errorf("%w: name the %s it comes from", ErrConnectionInvalid, kind.PortWord)
	case utf8.RuneCountInString(spec.UpstreamInstance) > ConnectionPortMax:
		return fmt.Errorf("%w: the name of the %s is at most %d characters", ErrConnectionInvalid, kind.PortWord, ConnectionPortMax)
	}
	return nil
}

// createConnection makes the connection spec asks for between two components
// already resolved, and withdraws any pending proposal of the same one.
func createConnection(ctx context.Context, tx pgx.Tx, actorID, upID, downID string, spec RelationshipSpec) (*Relationship, error) {
	// The proposal source's lock first, as an approval and a discovery pass take
	// it: a create then withdraws a proposal an approval may hold, and without
	// one order the two deadlock.
	if err := lockProposals(ctx, tx, SourceSwitchTables); err != nil {
		return nil, err
	}
	_, made, err := writeConnection(ctx, tx, actorID, connectionSpec{Kind: spec.Kind, FromID: upID, FromPort: spec.UpstreamInstance, ToID: downID, By: spec.By})
	if err != nil {
		return nil, err
	}
	return made, withdrawDeclaredProposals(ctx, tx, connectionShape(made), "")
}

// endConnectionRow ends a connection lockRelationshipToEnd holds, with its
// audit row.
func endConnectionRow(ctx context.Context, tx pgx.Tx, actorID string, before *Relationship) error {
	if err := endConnection(ctx, tx, before.ID); err != nil {
		return err
	}
	return recordConnectionEnd(ctx, tx, actorID, before)
}

// rejudgePortRules evaluates every enabled rule on a port's link again for the
// port a network link leaves from (#2895), after its write commits: a rule
// reading component.connection_ports decides differently once something is
// connected to the port or taken off it, and a port whose link holds sends no
// further reading to evaluate it by. One that fails is logged; the reconcile
// takes the series from there, and the connection stands.
func (p *PG) rejudgePortRules(ctx context.Context, r *Relationship) {
	if r == nil || r.UpstreamInstance == "" || !carriesNetwork(r.Kind) {
		return
	}
	port := r.UpstreamInstance
	rows, err := p.pool.Query(ctx, `select id::text, name from component_event_rule where enabled and sample_key = $1`, PortLinkKey)
	if err != nil {
		slog.Warn("a port's rules could not be read to judge again", "facility", "rules", "port", port, "error", err.Error())
		return
	}
	cands, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (ruleCandidate, error) {
		c := ruleCandidate{component: r.UpstreamID, instance: port}
		return c, row.Scan(&c.rule.ID, &c.rule.Name)
	})
	if err != nil {
		slog.Warn("a port's rules could not be read to judge again", "facility", "rules", "port", port, "error", err.Error())
		return
	}
	for _, c := range cands {
		if err := p.rejudgeSeries(ctx, c, false); err != nil {
			slog.Warn("a port's rule could not be judged again after its connection changed; the event rule reconcile takes it from here",
				"facility", "rules", "rule", c.rule.Name, "port", port, "error", err.Error())
		}
	}
}

func carriesNetwork(kind string) bool {
	k, _ := connection.KindByName(kind)
	return slices.ContainsFunc(k.Carries, func(c connection.Carried) bool { return c.Protocol == connection.ProtocolNetwork })
}

// PortLinkKey is the property a switch reports each port's link on, one
// instance per port named as its port table names it (link-state[ge3]): the
// state a network link's port reads as (#2875).
const PortLinkKey = correlate.LinkKey

// networkPortsSQL is the ports of component col that a network link leaves
// from, sorted: a rule's component.connection_ports.network.source.
func networkPortsSQL(col string) string {
	return `array(select distinct d.provider_port from connection_edge d where d.provider_component_id = ` + col +
		` and d.protocol = '` + connection.ProtocolNetwork + `' and d.provider_port is not null order by d.provider_port)`
}

// PortLinkRule is the shipped event rule on PortLinkKey (#2895): a port with
// something connected to it going down raises an alarm on the switch about that
// port, which roots the alarms of what is on it (ADR-2895).
const PortLinkRule = "port-link-down"

// The states a network link's port reads as (#2875): the upstream's own
// link-state of the port, up or down, or unknown while it reports none.
const (
	PortUp      = "up"
	PortDown    = "down"
	PortUnknown = ""
)

// portStateOf reads a port's link-state as a port state: up or down as
// reported, unknown for none or any other word.
func portStateOf(reported string) string {
	if reported == PortUp || reported == PortDown {
		return reported
	}
	return PortUnknown
}

// fillConnections reads what each connection of a list carries and, for a live
// one whose upstream port is named, how that port stands now: its link, and
// PoE beside the network when the port says it is giving power. PoE is read
// here and never stored, so a link made before the switch's first reading shows
// it once the reading lands (ADR-3752). Nothing is read of an upstream its
// reader cannot open. It is at most two reads, however long the list.
func (p *PG) fillConnections(ctx context.Context, q querier, rels []*Relationship) error {
	byID := map[string]*Relationship{}
	var ids []string
	for _, r := range rels {
		if r.Type == relationship.TypeConnection {
			byID[r.ID] = r
			ids = append(ids, r.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := q.Query(ctx, `select connection_id::text, protocol, direction, provider from connection_relationship_protocol
		where connection_id = any($1::uuid[]) order by connection_id, protocol`, ids)
	if err != nil {
		return fmt.Errorf("storage: read what connections carry: %w", err)
	}
	var id string
	var c connection.Carried
	if _, err := pgx.ForEachRow(rows, []any{&id, &c.Protocol, &c.Direction, &c.Provider}, func() error {
		byID[id].Carries = append(byID[id].Carries, c)
		return nil
	}); err != nil {
		return fmt.Errorf("storage: read what connections carry: %w", err)
	}
	var on []*Relationship
	var comps, ports []string
	for _, id := range ids {
		r := byID[id]
		network := slices.ContainsFunc(r.Carries, func(c connection.Carried) bool { return c.Protocol == connection.ProtocolNetwork })
		if network && !r.UpstreamHidden && r.UpstreamInstance != "" && r.EndedAt == nil {
			on, comps, ports = append(on, r), append(comps, r.UpstreamID), append(ports, r.UpstreamInstance)
		}
	}
	if len(on) == 0 {
		return nil
	}
	lane, err := p.metricLane(ctx, q)
	if err != nil {
		return err
	}
	poe, _ := connection.ProtocolByName(connection.ProtocolPoE)
	rows, err = q.Query(ctx, `select a.ord - 1,
			coalesce((select property.value #>> '{}' from property where property.component_id = a.component
				and property.property_type_id = (select t.id from property_type_in_effect() t where t.name = $3) and property.instance = a.port
				and property.provenance = 'observed' and `+liveObserverOfSQL("property", "a.component", "$3", "$5", "$6")+`
				order by property.ts desc, property.id desc limit 1), ''),
			coalesce((select n.value from metric_series s cross join lateral (`+metricNewestSQL("s.id", lane)+`) n
				where s.owner_id = a.component and s.owner_kind = 'component' and s.instance = a.port and s.provenance = 'observed'
				  and s.metric_type_id = (select t.id from metric_type_in_effect() t where t.name = $4)
				  and `+observerLiveSQL("s.instance", "s.source", "s.upstream_component_id", "s.record_id", "n.ts", "'component'", "a.component", "$5", "$4", "$6")+`
				order by n.ts desc, n.id desc limit 1), 0) > 0
		from unnest($1::uuid[], $2::text[]) with ordinality a(component, port, ord)`,
		comps, ports, PortLinkKey, poe.FactKey, transportNames(), nativeKeys())
	if err != nil {
		return fmt.Errorf("storage: read how the ports stand: %w", err)
	}
	var i int
	var link string
	var power bool
	if _, err := pgx.ForEachRow(rows, []any{&i, &link, &power}, func() error {
		on[i].PortState = portStateOf(link)
		if power {
			on[i].Carries = append(on[i].Carries, connection.Carried{Protocol: connection.ProtocolPoE, Direction: "forward", Provider: connection.EndFrom})
		}
		return nil
	}); err != nil {
		return fmt.Errorf("storage: read how the ports stand: %w", err)
	}
	return nil
}

// connectionWriteErr names a refused write: a place another writer took first,
// or a shape the table refuses.
func connectionWriteErr(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505":
			return ErrConnectionExists
		case "23514":
			return fmt.Errorf("%w: %s", ErrConnectionInvalid, pgErr.ConstraintName)
		}
	}
	return fmt.Errorf("storage: write a connection: %w", err)
}

// SeedConnectionCatalog writes the shipped media, protocols and kinds of
// connection (#3752), in one transaction. What a shipped kind carries is held
// to the catalog. No row is deleted for a kind the catalog no longer has,
// since a connection may still be one. A connection already made keeps what it
// carries, whatever its kind says now.
func (p *PG) SeedConnectionCatalog(ctx context.Context, media []connection.Medium, protocols []connection.Protocol, kinds []connection.Kind) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin seed connections: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	for _, m := range media {
		if _, err := tx.Exec(ctx, `insert into connection_medium (name) values ($1) on conflict do nothing`, m.Name); err != nil {
			return fmt.Errorf("storage: seed medium %s: %w", m.Name, err)
		}
	}
	for _, pr := range protocols {
		if _, err := tx.Exec(ctx, `insert into connection_protocol (name) values ($1) on conflict do nothing`, pr.Name); err != nil {
			return fmt.Errorf("storage: seed protocol %s: %w", pr.Name, err)
		}
	}
	for _, k := range kinds {
		if _, err := tx.Exec(ctx, `insert into connection_kind (name, medium, reached_through) values ($1, $2, $3)
			on conflict (name) do update set medium = excluded.medium, reached_through = excluded.reached_through`, k.Name, k.Medium, k.ReachedThrough); err != nil {
			return fmt.Errorf("storage: seed connection kind %s: %w", k.Name, err)
		}
		carried := make([]string, len(k.Carries))
		for i, c := range k.Carries {
			carried[i] = c.Protocol
			if _, err := tx.Exec(ctx, `insert into connection_kind_protocol (kind, protocol, direction, provider) values ($1, $2, $3, $4)
				on conflict (kind, protocol) do update set direction = excluded.direction, provider = excluded.provider`, k.Name, c.Protocol, c.Direction, c.Provider); err != nil {
				return fmt.Errorf("storage: seed what connection kind %s carries: %w", k.Name, err)
			}
		}
		if _, err := tx.Exec(ctx, `delete from connection_kind_protocol where kind = $1 and protocol <> all($2::text[])`, k.Name, carried); err != nil {
			return fmt.Errorf("storage: seed what connection kind %s carries: %w", k.Name, err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: commit seed connections: %w", err)
	}
	return nil
}
