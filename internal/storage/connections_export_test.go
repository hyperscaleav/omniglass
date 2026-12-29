package storage

import (
	"context"
	"fmt"
	"time"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/jackc/pgx/v5"
)

// ExportConnection is a connection to write through the one write rule, for a
// test of what no route says yet: an input port, or what the cable carries.
type ExportConnection struct {
	Kind             string
	From, FromPort   string
	To, ToPort       string
	Source           string
	Carries          []connection.Carried
	BeforeCommitting func()
}

// ExportWriteConnection writes one connection in a transaction of its own, and
// returns the id made and the ids that ended.
func (p *PG) ExportWriteConnection(ctx context.Context, actorID string, c ExportConnection) (string, []string, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return "", nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	ended, made, err := writeConnection(ctx, tx, actorID, connectionSpec{Kind: c.Kind, FromID: c.From, FromPort: c.FromPort, ToID: c.To, ToPort: c.ToPort, Source: c.Source, Carries: c.Carries})
	if err != nil {
		return "", nil, err
	}
	ids := make([]string, len(ended))
	for i, d := range ended {
		ids[i] = d.ID
	}
	if c.BeforeCommitting != nil {
		c.BeforeCommitting()
	}
	return made.ID, ids, tx.Commit(ctx)
}

// ExportPathUpstreams is the path gate of each endpoint in held, on the
// collector named.
func (p *PG) ExportPathUpstreams(ctx context.Context, held []string, collector string) (map[string][]PathUpstream, error) {
	return pathUpstreams(ctx, p.pool, held, collector)
}

// ExportEdgeScans runs each hot read of connection_edge around component, the
// endpoint of a component that hangs off it, and alarmID, and returns how many
// times each read the whole table.
func (p *PG) ExportEdgeScans(ctx context.Context, component, port, endpoint, collector, alarmID string) (map[string]int64, error) {
	out := map[string]int64{}
	for name, read := range map[string]func(pgx.Tx) error{
		"the round of an alarm": func(tx pgx.Tx) error {
			_, _, err := p.readRound(ctx, tx, []string{alarmID}, true, 0)
			return err
		},
		"the marks a round leaves": func(tx pgx.Tx) error {
			set, err := readRuleSet(ctx, tx)
			if err != nil {
				return err
			}
			return markMovedRoots(ctx, tx, set, []string{alarmID})
		},
		"the hold on a port's link": func(tx pgx.Tx) error {
			_, err := portHeld(ctx, tx, EventRule{Name: "scan"}, component, port, time.Now())
			return err
		},
		"the ports others hang off": func(tx pgx.Tx) error {
			_, err := collectStrings(ctx, tx, `select unnest(`+dependentPortsSQL("$1::uuid")+`)`, component)
			return err
		},
		"the hold set of a command": func(tx pgx.Tx) error {
			return holdSets(ctx, tx, []holdAsk{{HoldInput: HoldInput{Target: component, Outpost: "edge", Power: true}}})
		},
		"the path gates of a poll": func(tx pgx.Tx) error {
			gates, err := pathUpstreams(ctx, tx, []string{endpoint}, collector)
			if err == nil && len(gates) == 0 {
				err = fmt.Errorf("the endpoint has no gate, so nothing was read")
			}
			return err
		},
		"the outposts a rename tells": func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `select * from (`+pathDependentOutpostsSQL+`) o where $1::text is not null`, "scan", component)
			return err
		},
		"the check for a new root": func(tx pgx.Tx) error { return p.recheckBelow(ctx, tx, []string{component}) },
		"the simulator's power feeds": func(tx pgx.Tx) error {
			return simPowerFeeds(ctx, tx, []SimDevice{{ComponentID: component}})
		},
		"the look for a loop": func(tx pgx.Tx) error {
			err := refuseLoop(ctx, tx, component, component, connection.ProtocolNetwork)
			if err == ErrDependencyCycle {
				return nil
			}
			return err
		},
	} {
		n, err := p.edgeScans(ctx, read)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		out[name] = n
	}
	return out, nil
}

func (p *PG) edgeScans(ctx context.Context, read func(pgx.Tx) error) (int64, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	const count = `select coalesce(max(seq_scan), 0) from pg_stat_xact_user_tables where relname = 'connection_edge'`
	var before, after int64
	if err := tx.QueryRow(ctx, count).Scan(&before); err != nil {
		return 0, err
	}
	if err := read(tx); err != nil {
		return 0, err
	}
	err = tx.QueryRow(ctx, count).Scan(&after)
	return after - before, err
}
