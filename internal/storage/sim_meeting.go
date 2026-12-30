package storage

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/sim/calendar"
)

var (
	// ErrSimMeetingRunning is a start in a room that already holds a meeting a
	// person started.
	ErrSimMeetingRunning = errors.New("storage: a meeting is already running in the simulated room")
	// ErrNoSimMeeting is a change to a meeting a person started where none runs.
	ErrNoSimMeeting = errors.New("storage: no meeting started by hand is running in the simulated room")
)

// MaxSimMeeting is the longest a meeting started by hand may run.
const MaxSimMeeting = 8 * time.Hour

// simMeetingKept is how long a meeting started by hand is kept: the widest
// window the lab calendar answers, and a day.
const simMeetingKept = 32 * 24 * time.Hour

// SimMeeting is a meeting a person started in a simulated room (#4301), on the
// simulated world's clock.
type SimMeeting struct {
	ID   string
	Room calendar.Room
	calendar.HandMeeting
}

// SimMeetings is the meetings people started within the last while, by the
// server's clock, in start order: every room's, since a service in one site's
// simulator reads the rooms of others.
func (p *PG) SimMeetings(ctx context.Context, within time.Duration) ([]SimMeeting, error) {
	rows, err := p.pool.Query(ctx, `select id, site, building, room, origin, attendees, started_at, ends_at
		from sim_meeting where created_at > now() - make_interval(secs => $1) order by started_at, id`, within.Seconds())
	if err != nil {
		return nil, fmt.Errorf("storage: sim meetings: %w", err)
	}
	defer rows.Close()
	var out []SimMeeting
	for rows.Next() {
		m, err := scanSimMeeting(rows)
		if err != nil {
			return nil, fmt.Errorf("storage: scan sim meeting: %w", err)
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: sim meetings: %w", err)
	}
	return out, nil
}

func scanSimMeeting(r pgx.Row) (SimMeeting, error) {
	var m SimMeeting
	err := r.Scan(&m.ID, &m.Room.Site, &m.Room.Building, &m.Room.Room, &m.Origin, &m.Attendees, &m.Start, &m.End)
	m.Start, m.End = m.Start.UTC(), m.End.UTC()
	return m, err
}

// changeSimMeeting runs one change to a room's meetings, audited in the same
// transaction. It holds the room, so two people cannot both start one, and
// hands change the meeting a person started that has not ended by the instant, or
// nil. One that starts just after it counts: another request took its instant
// later and the room first.
func (p *PG) changeSimMeeting(ctx context.Context, actorID string, room calendar.Room, at time.Time,
	change func(tx pgx.Tx, running *SimMeeting) (verb string, after SimMeeting, err error)) (SimMeeting, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return SimMeeting{}, fmt.Errorf("storage: begin sim meeting: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `select pg_advisory_xact_lock(hashtextextended($1, 0))`, "sim_meeting:"+room.Key()); err != nil {
		return SimMeeting{}, fmt.Errorf("storage: hold the simulated room: %w", err)
	}
	var running *SimMeeting
	m, err := scanSimMeeting(tx.QueryRow(ctx, `select id, site, building, room, origin, attendees, started_at, ends_at
		from sim_meeting where site = $1 and building = $2 and room = $3 and ends_at > $4
		order by started_at desc limit 1`, room.Site, room.Building, room.Room, at))
	switch {
	case err == nil:
		running = &m
	case !errors.Is(err, pgx.ErrNoRows):
		return SimMeeting{}, fmt.Errorf("storage: read the simulated room's meeting: %w", err)
	}
	verb, after, err := change(tx, running)
	if err != nil {
		return SimMeeting{}, err
	}
	var before any
	if running != nil {
		before = simMeetingAudit(*running)
	}
	if err := writeAuditRes(ctx, tx, actorID, verb, "sim_meeting", after.ID, before, simMeetingAudit(after)); err != nil {
		return SimMeeting{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return SimMeeting{}, fmt.Errorf("storage: commit sim meeting: %w", err)
	}
	return after, nil
}

// simMeetingAudit is a meeting as the audit trail keeps it.
func simMeetingAudit(m SimMeeting) map[string]any {
	return map[string]any{"room": m.Room.Key(), "origin": m.Origin, "attendees": m.Attendees, "started_at": m.Start, "ends_at": m.End}
}

func insertSimMeeting(ctx context.Context, tx pgx.Tx, room calendar.Room, h calendar.HandMeeting) (SimMeeting, error) {
	m, err := scanSimMeeting(tx.QueryRow(ctx, `insert into sim_meeting (site, building, room, origin, attendees, started_at, ends_at)
		values ($1, $2, $3, $4, $5, $6, $7) returning id, site, building, room, origin, attendees, started_at, ends_at`,
		room.Site, room.Building, room.Room, h.Origin, h.Attendees, h.Start, h.End))
	if err != nil {
		return SimMeeting{}, fmt.Errorf("storage: write sim meeting: %w", err)
	}
	return m, nil
}

// StartSimMeeting starts a meeting in a simulated room, from h.Start, and drops
// the ones too old for the lab calendar to show. The caller has checked who may,
// and that no meeting of the calendar's own is running.
func (p *PG) StartSimMeeting(ctx context.Context, actorID string, room calendar.Room, h calendar.HandMeeting) (SimMeeting, error) {
	return p.changeSimMeeting(ctx, actorID, room, h.Start, func(tx pgx.Tx, running *SimMeeting) (string, SimMeeting, error) {
		if running != nil {
			return "", SimMeeting{}, ErrSimMeetingRunning
		}
		if _, err := tx.Exec(ctx, `delete from sim_meeting where created_at < now() - make_interval(secs => $1)`, simMeetingKept.Seconds()); err != nil {
			return "", SimMeeting{}, fmt.Errorf("storage: drop old sim meetings: %w", err)
		}
		m, err := insertSimMeeting(ctx, tx, room, h)
		return "create", m, err
	})
}

// SetSimMeetingAttendees sets how many people are in the meeting a person
// started that runs at the instant.
func (p *PG) SetSimMeetingAttendees(ctx context.Context, actorID string, room calendar.Room, at time.Time, attendees int) (SimMeeting, error) {
	return p.changeSimMeeting(ctx, actorID, room, at, func(tx pgx.Tx, running *SimMeeting) (string, SimMeeting, error) {
		if running == nil {
			return "", SimMeeting{}, ErrNoSimMeeting
		}
		m := *running
		m.Attendees = attendees
		if _, err := tx.Exec(ctx, `update sim_meeting set attendees = $2 where id = $1`, m.ID, attendees); err != nil {
			return "", SimMeeting{}, fmt.Errorf("storage: set sim meeting attendees: %w", err)
		}
		return "update", m, nil
	})
}

// EndSimMeeting ends the meeting running in a simulated room at the instant: the
// one a person started, or else, with a meeting of no length, the calendar's
// own, which the caller has checked is running.
func (p *PG) EndSimMeeting(ctx context.Context, actorID string, room calendar.Room, at time.Time) (SimMeeting, error) {
	return p.changeSimMeeting(ctx, actorID, room, at, func(tx pgx.Tx, running *SimMeeting) (string, SimMeeting, error) {
		if running == nil {
			m, err := insertSimMeeting(ctx, tx, room, calendar.HandMeeting{Origin: calendar.OriginWalkIn, Start: at, End: at})
			return "end", m, err
		}
		m := *running
		if m.End = at; at.Before(m.Start) {
			m.End = m.Start
		}
		if _, err := tx.Exec(ctx, `update sim_meeting set ends_at = $2 where id = $1`, m.ID, m.End); err != nil {
			return "", SimMeeting{}, fmt.Errorf("storage: end sim meeting: %w", err)
		}
		return "end", m, nil
	})
}

// ComponentsNamed is the id of every component with one of the names, in any
// location: what a change to a whole simulated room is checked against. The lab
// names its components uniquely; one a person made elsewhere with the same name
// is checked too, which can only refuse more.
func (p *PG) ComponentsNamed(ctx context.Context, names []string) ([]string, error) {
	rows, err := p.pool.Query(ctx, `select id::text from component where name = any($1) order by id`, names)
	if err != nil {
		return nil, fmt.Errorf("storage: components named: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("storage: components named: %w", err)
	}
	return ids, nil
}
