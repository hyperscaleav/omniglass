package storage

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/hyperscaleav/omniglass/internal/connection"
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
// Every write goes through writeConnection and endConnection, whatever its
// source. The dependency routes (dependencies.go) speak their own words (a
// power, path or signal dependency) and write connections underneath.

// The sources of a claim on a connection. The migration that moved the old
// links in wrote a third, backfill.
const (
	claimHand     = "hand"
	claimProposal = "proposal"
)

// dependencyWord is how the dependency routes name one kind of connection.
type dependencyWord struct{ connection, kind, role string }

// dependencyWords is every kind of connection the dependency routes know. A
// kind missing from here cannot be written yet: writeConnection reads back what
// it made in these words, finds no row and fails. A new kind (#4165) needs a
// line here, or its own way of being read back.
var dependencyWords = []dependencyWord{
	{connection.KindPowerCord, DependencyPower, ""},
	{connection.KindNetworkLink, DependencyPath, ""},
	{connection.KindHDMICable, DependencySignal, SignalMedia},
	{connection.KindSpeakerWire, DependencySignal, SignalAudio},
	{connection.KindRS232Control, DependencySignal, SignalControl},
}

// connectionKindOf is the kind of connection a dependency of this kind and
// role is stored as, "" for a host link, which is not a connection.
func connectionKindOf(kind, role string) string {
	for _, w := range dependencyWords {
		if w.kind == kind && w.role == role {
			return w.connection
		}
	}
	return ""
}

// connectionAsDependencySQL is connection_relationship c read as the
// dependency routes read a link: d.id, the dependent (component_id), what it
// depends on (upstream_id), and the kind, outlet, port and role in their words.
var connectionAsDependencySQL = func() string {
	rows := make([]string, len(dependencyWords))
	for i, w := range dependencyWords {
		rows[i] = fmt.Sprintf("('%s', '%s', '%s')", w.connection, w.kind, w.role)
	}
	return `select c.id, c.to_component_id as component_id, c.from_component_id as upstream_id, w.kind,
			case when w.kind = '` + DependencyPower + `' then c.from_port end as outlet, case when w.kind = '` + DependencyPath + `' then c.from_port end as port,
			w.role as signal, c.created_at
		from connection_relationship c join (values ` + strings.Join(rows, ", ") + `) w(connection, kind, role) on w.connection = c.kind`
}()

// dependencyRowsSQL is every live link the dependency routes show: the host
// links, and the connections where one end depends on the other. It joins two
// stores, so it serves a page read and never a walk.
var dependencyRowsSQL = `(select h.id, h.component_id, h.upstream_id, h.kind, null::text as outlet, null::text as port, ''::text as signal, h.created_at
		from component_dependency h
	union all
	` + connectionAsDependencySQL + `
		where c.ended_at is null and exists (select 1 from connection_edge e
			where e.connection_id = c.id and e.dependent_component_id = c.to_component_id))`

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

// refuseLoop refuses a component coming to depend on provider for protocol
// when provider already depends on it, however far up.
func refuseLoop(ctx context.Context, tx pgx.Tx, dependent, provider, protocol string) error {
	var loop bool
	if err := tx.QueryRow(ctx, `
		with recursive up(id) as (
			select provider_component_id from connection_edge where dependent_component_id = $1::uuid and protocol = any($3)
			union
			select d.provider_component_id from connection_edge d join up on d.dependent_component_id = up.id where d.protocol = any($3)
		)
		select exists (select 1 from up where id = $2::uuid)`, provider, dependent, loopProtocols(protocol)).Scan(&loop); err != nil {
		return fmt.Errorf("storage: check for a dependency loop: %w", err)
	}
	if loop {
		return ErrDependencyCycle
	}
	return nil
}

// connectionSpec is one connection to make. Carries is what it carries, nil
// for what its kind does. A port nobody named is "".
type connectionSpec struct {
	Kind             string
	FromID, FromPort string
	ToID, ToPort     string
	Source           string
	Carries          []connection.Carried
}

// writeConnection is the one write rule, inside tx, with its audit rows. It
// makes the connection, or moves the one already there, or refuses.
//
// One is already there when it holds the same input port, or joins the same
// two components with a protocol in common and either names no input port. An
// input takes one cable. So a person's write is refused (ErrDependencyExists),
// and an accepted proposal moves it: the old connection ends and a new one is
// made. A loop is refused whatever the source (ErrDependencyCycle).
//
// It returns the connections that ended, and the one made.
func writeConnection(ctx context.Context, tx pgx.Tx, actorID string, spec connectionSpec) ([]ComponentDependency, *ComponentDependency, error) {
	kind, ok := connection.KindByName(spec.Kind)
	if !ok {
		return nil, nil, fmt.Errorf("%w: %q is no kind of connection", ErrDependencyInvalid, spec.Kind)
	}
	if spec.FromID == spec.ToID {
		return nil, nil, fmt.Errorf("%w: a component does not depend on itself", ErrDependencyInvalid)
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
	if len(there) > 0 && spec.Source != claimProposal {
		return nil, nil, ErrDependencyExists
	}
	for _, old := range there {
		if err := endConnection(ctx, tx, old.ID); err != nil {
			return nil, nil, err
		}
	}
	// After what is there has ended, so a move is not refused for the
	// connection it replaces.
	for _, c := range carries {
		switch c.Provider {
		case connection.EndFrom:
			err = refuseLoop(ctx, tx, spec.ToID, spec.FromID, c.Protocol)
		case connection.EndTo:
			err = refuseLoop(ctx, tx, spec.FromID, spec.ToID, c.Protocol)
		}
		if err != nil {
			return nil, nil, err
		}
	}
	var id string
	err = tx.QueryRow(ctx, `insert into connection_relationship (from_component_id, from_port, to_component_id, to_port, kind, medium, reached_through)
		values ($1::uuid, nullif($2, ''), $3::uuid, nullif($4, ''), $5, $6, $7) returning id::text`,
		spec.FromID, spec.FromPort, spec.ToID, spec.ToPort, kind.Name, kind.Medium, kind.ReachedThrough).Scan(&id)
	if err != nil {
		return nil, nil, connectionWriteErr(err)
	}
	if _, err := tx.Exec(ctx, `insert into connection_relationship_protocol (connection_id, protocol, direction, provider)
		select $1::uuid, * from unnest($2::text[], $3::text[], $4::text[])`, id, protocols, ways, given); err != nil {
		return nil, nil, connectionWriteErr(err)
	}
	if _, err := tx.Exec(ctx, `insert into connection_claim (connection_id, source) values ($1::uuid, $2)`, id, spec.Source); err != nil {
		return nil, nil, connectionWriteErr(err)
	}
	if _, err := tx.Exec(ctx, connectionEdgesSQL, id); err != nil {
		return nil, nil, connectionWriteErr(err)
	}
	made, err := scanDependency(tx.QueryRow(ctx, `select `+dependencyCols+` from (`+connectionAsDependencySQL+`) d`+dependencyEnds+` where d.id = $1`, id))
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

// connectionsInTheWay is the live connections spec cannot stand beside, each
// row locked: the one on its input port, and any between its two components
// that carries one of protocols while either of the two names no input port.
func connectionsInTheWay(ctx context.Context, tx pgx.Tx, spec connectionSpec, protocols []string) ([]ComponentDependency, error) {
	ids, err := collectStrings(ctx, tx, `select c.id::text from connection_relationship c
		where c.to_component_id = $2::uuid and c.ended_at is null
		  and (c.to_port = nullif($3, '')
			or (c.from_component_id = $1::uuid and (c.to_port is null or $3 = '')
				and exists (select 1 from connection_relationship_protocol p where p.connection_id = c.id and p.protocol = any($4))))
		order by c.id for update of c`, spec.FromID, spec.ToID, spec.ToPort, protocols)
	if err != nil {
		return nil, fmt.Errorf("storage: read what is already connected: %w", err)
	}
	var out []ComponentDependency
	for _, id := range ids {
		d, err := scanDependency(tx.QueryRow(ctx, `select `+dependencyCols+` from (`+connectionAsDependencySQL+`) d`+dependencyEnds+` where d.id = $1`, id))
		if err != nil {
			return nil, fmt.Errorf("storage: read what is already connected: %w", err)
		}
		out = append(out, *d)
	}
	return out, nil
}

// endConnection ends a live connection: its row stays, stamped, and its claims
// and derived rows go. ErrDependencyNotFound when it is not live, as when
// another transaction ended it first.
func endConnection(ctx context.Context, tx pgx.Tx, id string) error {
	// A transaction can start before the one that made the connection, so its
	// clock is held to no earlier than that.
	tag, err := tx.Exec(ctx, `update connection_relationship set ended_at = greatest(created_at, now()) where id = $1::uuid and ended_at is null`, id)
	if err != nil {
		return fmt.Errorf("storage: end a connection: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrDependencyNotFound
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
// outposts it concerns. A move between the same two components for the same
// thing is one update, on the connection that ended, naming the one that took
// its place. Any other connection that made way is a delete.
func recordConnectionWrite(ctx context.Context, tx pgx.Tx, actorID string, ended []ComponentDependency, made *ComponentDependency) error {
	moved := false
	for _, old := range ended {
		if !moved && old.ComponentID == made.ComponentID && old.UpstreamID == made.UpstreamID && old.Kind == made.Kind {
			// The pair still stands, so no outpost's worklist changes.
			moved = true
			after := made.audit()
			after.MovedTo = made.ID
			if err := writeAuditRes(ctx, tx, actorID, "update", "component_dependency", old.ID, old.audit(), after); err != nil {
				return err
			}
			continue
		}
		if err := recordDependencyEnd(ctx, tx, actorID, &old); err != nil {
			return err
		}
	}
	if moved {
		return nil
	}
	return recordDependencyMade(ctx, tx, actorID, made)
}

// connectionWriteErr names a refused write: a place another writer took first,
// or a shape the table refuses.
func connectionWriteErr(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505":
			return ErrDependencyExists
		case "23514":
			return fmt.Errorf("%w: %s", ErrDependencyInvalid, pgErr.ConstraintName)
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
