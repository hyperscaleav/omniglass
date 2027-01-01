package storage

import (
	"context"
	"errors"
	"fmt"
	"unicode/utf8"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/jackc/pgx/v5"
)

// What one system decides about a connection its standard declares (#3809,
// ADR-3809): another port, or that it is not wired there. The choice is stored
// against the standard's line, so it holds through a refill and through later
// changes to the standard. The connection moves with the choice, at once and by
// this system's claim alone, or the whole write is refused.

var (
	// ErrConnectionChoiceInvalid is a choice that says nothing, or two things.
	ErrConnectionChoiceInvalid = errors.New("storage: the choice is invalid")
)

// ConnectionHeldError refuses a choice whose connection cannot be made beside
// one already there. The components are named and nothing more.
type ConnectionHeldError struct{ From, To string }

func (e *ConnectionHeldError) Error() string {
	return fmt.Sprintf("storage: %s is already connected from %s", e.To, e.From)
}

func (e *ConnectionHeldError) Unwrap() error { return ErrConnectionExists }

// ConnectionChoice is a change to what a system decided for one line. A port
// left nil stays as it is; an empty one is the standard's again.
type ConnectionChoice struct {
	NotWired         *bool
	FromPort, ToPort *string
}

// connectionChoice is what a system decided for one line, the zero value for
// nothing: the standard's say. A port left "" follows the standard.
type connectionChoice struct {
	NotWired bool   `json:"not_wired,omitempty"`
	FromPort string `json:"from_port,omitempty"`
	ToPort   string `json:"to_port,omitempty"`
}

// on is the line with the system's ports in place of the standard's.
func (c connectionChoice) on(line StandardConnection) StandardConnection {
	if c.FromPort != "" {
		line.From.Port = c.FromPort
	}
	if c.ToPort != "" {
		line.To.Port = c.ToPort
	}
	return line
}

// changed is whether the system expects other ports than the standard says.
func (w wire) changed() bool {
	return w.Line.From.Port != w.Declared.From.Port || w.Line.To.Port != w.Declared.To.Port
}

// apply is the choice after a change to it, on a line as declared.
func (c connectionChoice) apply(change ConnectionChoice, line StandardConnection) (connectionChoice, error) {
	ported := change.FromPort != nil || change.ToPort != nil
	switch {
	case change.NotWired == nil && !ported:
		return c, fmt.Errorf("%w: give a port, or say whether it is wired here", ErrConnectionChoiceInvalid)
	case change.NotWired != nil && *change.NotWired:
		if ported {
			return c, fmt.Errorf("%w: a connection not wired here has no port", ErrConnectionChoiceInvalid)
		}
		return connectionChoice{NotWired: true}, nil
	}
	c.NotWired = false
	for _, p := range []struct {
		given    *string
		held     *string
		declared string
	}{{change.FromPort, &c.FromPort, line.From.Port}, {change.ToPort, &c.ToPort, line.To.Port}} {
		if p.given == nil {
			continue
		}
		if utf8.RuneCountInString(*p.given) > ConnectionPortMax {
			return c, fmt.Errorf("%w: a port name is at most %d characters", ErrConnectionChoiceInvalid, ConnectionPortMax)
		}
		*p.held = *p.given
		if *p.given == p.declared {
			*p.held = ""
		}
	}
	return c, nil
}

// readChoices is what the system decided, by the line each is for.
func readChoices(ctx context.Context, q querier, systemID string) (map[string]connectionChoice, error) {
	rows, err := q.Query(ctx, `select standard_connection_id::text, not_wired, coalesce(from_port, ''), coalesce(to_port, '')
		from system_connection_choice where system_id = $1::uuid`, systemID)
	if err != nil {
		return nil, fmt.Errorf("storage: read the system's choices: %w", err)
	}
	out := map[string]connectionChoice{}
	var line string
	var c connectionChoice
	if _, err := pgx.ForEachRow(rows, []any{&line, &c.NotWired, &c.FromPort, &c.ToPort}, func() error {
		out[line] = c
		return nil
	}); err != nil {
		return nil, fmt.Errorf("storage: read the system's choices: %w", err)
	}
	return out, nil
}

// choiceAudit is a system's choice as the audit log keeps it.
type choiceAudit struct {
	System             string `json:"system"`
	StandardConnection string `json:"standard_connection"`
	connectionChoice
}

// writeChoice stores the system's choice for a line, or removes it when it says
// nothing, with its audit row.
func writeChoice(ctx context.Context, tx pgx.Tx, actorID, systemID, system, lineID string, before, after connectionChoice) error {
	if before == after {
		return nil
	}
	image := func(c connectionChoice) any { return choiceAudit{system, lineID, c} }
	verb, old, new := "update", image(before), image(after)
	var err error
	switch {
	case after == connectionChoice{}:
		verb, new = "delete", nil
		_, err = tx.Exec(ctx, `delete from system_connection_choice where system_id = $1::uuid and standard_connection_id = $2::uuid`, systemID, lineID)
	default:
		if (before == connectionChoice{}) {
			verb, old = "create", nil
		}
		_, err = tx.Exec(ctx, `insert into system_connection_choice (system_id, standard_connection_id, not_wired, from_port, to_port)
			values ($1::uuid, $2::uuid, $3, nullif($4, ''), nullif($5, ''))
			on conflict (system_id, standard_connection_id) do update
				set not_wired = excluded.not_wired, from_port = excluded.from_port, to_port = excluded.to_port, updated_at = now()`,
			systemID, lineID, after.NotWired, after.FromPort, after.ToPort)
	}
	if err != nil {
		return fmt.Errorf("storage: write a system's choice: %w", err)
	}
	return writeAuditRes(ctx, tx, actorID, verb, "system_connection_choice", systemID, old, new)
}

// declaredLine is one line of the system's own standard, held until the write
// commits, so it cannot be withdrawn or edited under it.
func declaredLine(ctx context.Context, tx pgx.Tx, systemID, lineID string) (StandardConnection, error) {
	line, err := scanStandardConnection(tx.QueryRow(ctx, standardConnectionSQL+`
		join system s on s.standard_id = l.standard_id
		where s.id = $1::uuid and l.id::text = $2 for share of l`, systemID, lineID))
	if errors.Is(err, pgx.ErrNoRows) {
		return StandardConnection{}, ErrStandardConnectionNotFound
	}
	if err != nil {
		return StandardConnection{}, fmt.Errorf("storage: read the declared connection: %w", err)
	}
	return line, nil
}

// SetSystemConnectionChoice changes what a system decided for one line of its
// standard, and moves its connection to match. A nil change goes back to what
// the standard says. It returns the system's connections after.
func (p *PG) SetSystemConnectionChoice(ctx context.Context, actorID, systemName, lineID string, change *ConnectionChoice,
	read, action, compRead scope.Set, sc ConnectionScopes) ([]SystemConnection, error) {
	var moved []Relationship
	out, err := retryDeadlock(ctx, func() ([]SystemConnection, error) {
		moved = nil
		tx, err := p.pool.Begin(ctx)
		if err != nil {
			return nil, fmt.Errorf("storage: begin choose a connection: %w", err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		sys, err := resolveScoped(ctx, tx, systemConfig, systemName, read, action)
		if err != nil {
			return nil, err
		}
		// The order a fill takes them, and the turn it takes (lockWiring).
		if err := lockSystemForStaffing(ctx, tx, sys.ID); err != nil {
			return nil, err
		}
		if err := lockWiring(ctx, tx, sys.ID); err != nil {
			return nil, err
		}
		line, err := declaredLine(ctx, tx, sys.ID, lineID)
		if err != nil {
			return nil, err
		}
		choices, err := readChoices(ctx, tx, sys.ID)
		if err != nil {
			return nil, err
		}
		before, after := choices[line.ID], connectionChoice{}
		if change != nil {
			if after, err = before.apply(*change, line); err != nil {
				return nil, err
			}
		}
		if err := writeChoice(ctx, tx, actorID, sys.ID, sys.Name, line.ID, before, after); err != nil {
			return nil, err
		}
		if before != after {
			if moved, err = p.moveToChoice(ctx, tx, actorID, sys.ID, line.ID, sc); err != nil {
				return nil, err
			}
		}
		list, err := systemConnections(ctx, tx, sys.ID, compRead)
		if err != nil {
			return nil, err
		}
		// Going back can have nothing left to write once the system's delete has
		// taken the choice with it, and would answer as if it had worked (#4557).
		var there bool
		if err := tx.QueryRow(ctx, `select exists (select 1 from system where id = $1::uuid)`, sys.ID).Scan(&there); err != nil {
			return nil, fmt.Errorf("storage: read the system again: %w", err)
		}
		if !there {
			return nil, ErrSystemNotFound
		}
		if err := tx.Commit(ctx); err != nil {
			return nil, fmt.Errorf("storage: commit choose a connection: %w", err)
		}
		return list, nil
	})
	if err != nil {
		return nil, p.orSystemGone(ctx, err, systemName, read, action)
	}
	if len(moved) > 0 {
		p.settleEvents(ctx)
	}
	return out, nil
}

// moveToChoice moves the system's claim for one line to what it now expects,
// inside tx. A line whose positions are not both filled has nothing to move.
// Every right is checked first, and a connection that cannot be made refuses
// the write, so a system never gives one up for one it does not get.
func (p *PG) moveToChoice(ctx context.Context, tx pgx.Tx, actorID, systemID, lineID string, sc ConnectionScopes) ([]Relationship, error) {
	wires, err := readWires(ctx, tx, systemID, nil, true)
	if err != nil {
		return nil, err
	}
	var w *wire
	for i := range wires {
		if wires[i].Line.ID == lineID {
			w = &wires[i]
		}
	}
	choices, err := readChoices(ctx, tx, systemID)
	if err != nil {
		return nil, err
	}
	if choices[lineID].NotWired {
		return p.letGoOfLine(ctx, tx, actorID, systemID, lineID, sc)
	}
	if w == nil || w.settled() {
		return nil, nil
	}
	if err := holdToWires(ctx, tx, []wire{*w}, nil, sc); err != nil {
		return nil, err
	}
	if err := lockWires(ctx, tx, []wire{*w}, nil); err != nil {
		return nil, err
	}
	var moved []Relationship
	if w.Claimed != nil {
		ended, err := p.releaseClaim(ctx, tx, actorID, systemID, w.Claimed.ID)
		if err != nil {
			return nil, err
		}
		if ended != nil {
			moved = append(moved, *ended)
		}
	}
	made, err := p.connectWire(ctx, tx, actorID, systemID, *w)
	if errors.Is(err, ErrConnectionExists) || errors.Is(err, ErrConnectionLoop) {
		// Going back with nothing given up is never stuck: what is there stays,
		// and the system's row says how it differs.
		if w.Claimed == nil && (w.Choice == connectionChoice{}) {
			return nil, nil
		}
		if errors.Is(err, ErrConnectionLoop) {
			return nil, err
		}
		return nil, heldBy(ctx, tx, *w, err)
	}
	if err != nil {
		return nil, err
	}
	if made != nil {
		moved = append(moved, *made)
	}
	return moved, nil
}

// letGoOfLine gives up what the system holds for a line it says is not wired
// here, whether or not its positions are filled now.
func (p *PG) letGoOfLine(ctx context.Context, tx pgx.Tx, actorID, systemID, lineID string, sc ConnectionScopes) ([]Relationship, error) {
	var c wiredCable
	err := tx.QueryRow(ctx, `select c.id::text, c.kind, c.from_component_id::text, coalesce(c.from_port, ''), c.to_component_id::text, coalesce(c.to_port, '')
		from connection_claim m join connection_relationship c on c.id = m.connection_id
		where m.system_id = $1::uuid and m.standard_connection_id = $2::uuid and c.ended_at is null`,
		systemID, lineID).Scan(&c.ID, &c.Kind, &c.FromID, &c.FromPort, &c.ToID, &c.ToPort)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("storage: read the system's claim: %w", err)
	}
	gives := map[string]removal{c.ID: {wiredCable: c}}
	if err := holdToWires(ctx, tx, nil, gives, sc); err != nil {
		return nil, err
	}
	if err := lockWires(ctx, tx, nil, gives); err != nil {
		return nil, err
	}
	ended, err := p.releaseClaim(ctx, tx, actorID, systemID, c.ID)
	if err != nil || ended == nil {
		return nil, err
	}
	return []Relationship{*ended}, nil
}

// heldBy names the connection that stands in the way of a wire, or returns err
// as it is when there is none to name.
func heldBy(ctx context.Context, tx pgx.Tx, w wire, err error) error {
	kind, _ := connection.KindByName(w.Line.Kind)
	protocols := make([]string, len(kind.Carries))
	for i, c := range kind.Carries {
		protocols[i] = c.Protocol
	}
	there, readErr := connectionsInTheWay(ctx, tx, w.spec(), protocols)
	if readErr != nil {
		return readErr
	}
	if len(there) == 0 {
		return err
	}
	held := &ConnectionHeldError{}
	if scanErr := tx.QueryRow(ctx, `select a.name, b.name from component a, component b where a.id = $1::uuid and b.id = $2::uuid`,
		there[0].UpstreamID, there[0].DownstreamID).Scan(&held.From, &held.To); scanErr != nil {
		return fmt.Errorf("storage: name what is connected: %w", scanErr)
	}
	return held
}
