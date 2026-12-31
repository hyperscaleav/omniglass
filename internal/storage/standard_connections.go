package storage

import (
	"context"
	"errors"
	"fmt"
	"unicode/utf8"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// The connections a standard declares (#3809, ADR-3809): a cable or a link from
// a position in one of its slots to a position in another. Declaring one writes
// nothing to any system built from the standard: a system gets it when a slot
// is filled, or when someone applies it (system_connections.go).

var (
	// ErrStandardConnectionNotFound is a connection the standard does not declare.
	ErrStandardConnectionNotFound = errors.New("storage: the standard declares no such connection")
	// ErrStandardConnectionExists is a second connection into one input, or a
	// second of one kind between two positions that name no input.
	ErrStandardConnectionExists = errors.New("storage: the standard already declares a connection there")
)

// StandardConnectionEnd is one end of a declared connection.
type StandardConnectionEnd struct {
	Slot      string `json:"slot"`
	SlotLabel string `json:"slot_label"`
	Position  int    `json:"position"`
	Port      string `json:"port,omitempty"`
}

// StandardConnection is one connection a standard declares.
type StandardConnection struct {
	ID   string                `json:"id"`
	Kind string                `json:"kind"`
	From StandardConnectionEnd `json:"from"`
	To   StandardConnectionEnd `json:"to"`
}

// StandardConnectionSpec is one connection to declare. A position of 0 is 1.
type StandardConnectionSpec struct {
	Kind             string
	FromSlot, ToSlot string
	FromPosition     int
	ToPosition       int
	FromPort, ToPort string
}

const standardConnectionSQL = `select l.id::text, l.kind,
		f.name, coalesce(f.label, ''), l.from_position, coalesce(l.from_port, ''),
		t.name, coalesce(t.label, ''), l.to_position, coalesce(l.to_port, '')
	from standard_connection l
	join system_slot f on f.id = l.from_slot_id
	join system_slot t on t.id = l.to_slot_id`

func scanStandardConnection(row pgx.Row) (StandardConnection, error) {
	var c StandardConnection
	err := row.Scan(&c.ID, &c.Kind, &c.From.Slot, &c.From.SlotLabel, &c.From.Position, &c.From.Port,
		&c.To.Slot, &c.To.SlotLabel, &c.To.Position, &c.To.Port)
	return c, err
}

// ListStandardConnections is what a standard declares, in the order declared.
func (p *PG) ListStandardConnections(ctx context.Context, standard string) ([]StandardConnection, error) {
	id, _, err := standardRef(ctx, p.pool, standard)
	if err != nil {
		return nil, err
	}
	rows, err := p.pool.Query(ctx, standardConnectionSQL+` where l.standard_id = $1::uuid order by l.created_at, l.id`, id)
	if err != nil {
		return nil, fmt.Errorf("storage: list standard connections: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (StandardConnection, error) { return scanStandardConnection(row) })
	if err != nil {
		return nil, fmt.Errorf("storage: list standard connections: %w", err)
	}
	return out, nil
}

// checkPorts holds the port names of a declared connection to its kind.
func checkPorts(kind connection.Kind, fromPort, toPort string) error {
	if fromPort == "" && kind.PortRequired {
		return fmt.Errorf("%w: name the %s it comes from", ErrConnectionInvalid, kind.PortWord)
	}
	for _, port := range []string{fromPort, toPort} {
		if utf8.RuneCountInString(port) > ConnectionPortMax {
			return fmt.Errorf("%w: a port name is at most %d characters", ErrConnectionInvalid, ConnectionPortMax)
		}
	}
	return nil
}

// standardSlotEnd is the id of the slot one end of a declared connection names:
// a slot of this standard that holds components, at a position it can have.
func standardSlotEnd(ctx context.Context, tx pgx.Tx, standardID, slot string, position int) (string, error) {
	var id, holds string
	var capacity *int
	err := tx.QueryRow(ctx, `select id::text, holds, capacity from system_slot
		where owner_kind = 'standard' and standard_id = $1::uuid and name = $2 for key share`, standardID, slot).Scan(&id, &holds, &capacity)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", fmt.Errorf("%w: the standard has no slot %q", ErrConnectionInvalid, slot)
	}
	if err != nil {
		return "", fmt.Errorf("storage: read slot %s: %w", slot, err)
	}
	switch {
	case holds != SlotHoldsComponents:
		return "", fmt.Errorf("%w: slot %q holds systems, and a connection runs between components", ErrConnectionInvalid, slot)
	case position < 1:
		return "", fmt.Errorf("%w: a position is 1 or more", ErrConnectionInvalid)
	case capacity != nil && position > *capacity:
		return "", fmt.Errorf("%w: slot %q takes at most %d", ErrConnectionInvalid, slot, *capacity)
	}
	return id, nil
}

// CreateStandardConnection declares one connection on a standard.
func (p *PG) CreateStandardConnection(ctx context.Context, actorID, standard string, spec StandardConnectionSpec) (*StandardConnection, error) {
	kind, ok := connection.KindByName(spec.Kind)
	if !ok {
		return nil, fmt.Errorf("%w: %q is no kind of connection", ErrConnectionInvalid, spec.Kind)
	}
	if err := checkPorts(kind, spec.FromPort, spec.ToPort); err != nil {
		return nil, err
	}
	spec.FromPosition, spec.ToPosition = max(spec.FromPosition, 0), max(spec.ToPosition, 0)
	if spec.FromPosition == 0 {
		spec.FromPosition = 1
	}
	if spec.ToPosition == 0 {
		spec.ToPosition = 1
	}
	if spec.FromSlot == spec.ToSlot && spec.FromPosition == spec.ToPosition {
		return nil, fmt.Errorf("%w: a component does not connect to itself", ErrConnectionInvalid)
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin declare connection: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	standardID, _, err := standardRef(ctx, tx, standard)
	if err != nil {
		return nil, err
	}
	fromID, err := standardSlotEnd(ctx, tx, standardID, spec.FromSlot, spec.FromPosition)
	if err != nil {
		return nil, err
	}
	toID, err := standardSlotEnd(ctx, tx, standardID, spec.ToSlot, spec.ToPosition)
	if err != nil {
		return nil, err
	}
	var id string
	if err := tx.QueryRow(ctx, `insert into standard_connection
			(standard_id, kind, from_slot_id, from_position, from_port, to_slot_id, to_position, to_port)
		values ($1::uuid, $2, $3::uuid, $4, nullif($5, ''), $6::uuid, $7, nullif($8, '')) returning id::text`,
		standardID, kind.Name, fromID, spec.FromPosition, spec.FromPort, toID, spec.ToPosition, spec.ToPort).Scan(&id); err != nil {
		return nil, standardConnectionWriteErr(err)
	}
	made, err := scanStandardConnection(tx.QueryRow(ctx, standardConnectionSQL+` where l.id = $1::uuid`, id))
	if err != nil {
		return nil, fmt.Errorf("storage: read the declared connection: %w", err)
	}
	if err := writeAuditRes(ctx, tx, actorID, "create", "standard_connection", made.ID, nil, made); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit declare connection: %w", err)
	}
	return &made, nil
}

// lockStandardConnection reads one declared connection of a standard, locked.
func lockStandardConnection(ctx context.Context, tx pgx.Tx, standard, id string) (StandardConnection, error) {
	standardID, _, err := standardRef(ctx, tx, standard)
	if err != nil {
		return StandardConnection{}, err
	}
	c, err := scanStandardConnection(tx.QueryRow(ctx, standardConnectionSQL+` where l.standard_id = $1::uuid and l.id::text = $2 for update of l`, standardID, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return StandardConnection{}, ErrStandardConnectionNotFound
	}
	if err != nil {
		return StandardConnection{}, fmt.Errorf("storage: read the declared connection: %w", err)
	}
	return c, nil
}

// UpdateStandardConnection changes the port names of a declared connection,
// each one that is given; an empty string clears one.
func (p *PG) UpdateStandardConnection(ctx context.Context, actorID, standard, id string, fromPort, toPort *string) (*StandardConnection, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin change declared connection: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	before, err := lockStandardConnection(ctx, tx, standard, id)
	if err != nil {
		return nil, err
	}
	after := before
	if fromPort != nil {
		after.From.Port = *fromPort
	}
	if toPort != nil {
		after.To.Port = *toPort
	}
	kind, _ := connection.KindByName(before.Kind)
	if err := checkPorts(kind, after.From.Port, after.To.Port); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `update standard_connection set from_port = nullif($2, ''), to_port = nullif($3, ''), updated_at = now() where id = $1::uuid`,
		before.ID, after.From.Port, after.To.Port); err != nil {
		return nil, standardConnectionWriteErr(err)
	}
	if err := writeAuditRes(ctx, tx, actorID, "update", "standard_connection", before.ID, before, after); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit change declared connection: %w", err)
	}
	return &after, nil
}

// DeleteStandardConnection withdraws a declared connection. Systems keep the
// cables they have.
func (p *PG) DeleteStandardConnection(ctx context.Context, actorID, standard, id string) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin withdraw connection: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	before, err := lockStandardConnection(ctx, tx, standard, id)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `delete from standard_connection where id = $1::uuid`, before.ID); err != nil {
		return fmt.Errorf("storage: withdraw declared connection: %w", err)
	}
	if err := writeAuditRes(ctx, tx, actorID, "delete", "standard_connection", before.ID, before, nil); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: commit withdraw connection: %w", err)
	}
	return nil
}

// auditWithdrawnBySlot writes the delete row of each declared connection that
// deleting a standard's slot takes with it, before the cascade does.
func auditWithdrawnBySlot(ctx context.Context, tx pgx.Tx, actorID, slotID string) error {
	rows, err := tx.Query(ctx, standardConnectionSQL+`
		where $1::uuid in (l.from_slot_id, l.to_slot_id) order by l.created_at, l.id for update of l`, slotID)
	if err != nil {
		return fmt.Errorf("storage: read the slot's declared connections: %w", err)
	}
	lines, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (StandardConnection, error) { return scanStandardConnection(row) })
	if err != nil {
		return fmt.Errorf("storage: read the slot's declared connections: %w", err)
	}
	for _, l := range lines {
		if err := writeAuditRes(ctx, tx, actorID, "delete", "standard_connection", l.ID, l, nil); err != nil {
			return err
		}
	}
	return nil
}

func standardConnectionWriteErr(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505":
			return ErrStandardConnectionExists
		case "23514":
			return fmt.Errorf("%w: %s", ErrConnectionInvalid, pgErr.ConstraintName)
		}
	}
	return fmt.Errorf("storage: write a declared connection: %w", err)
}
