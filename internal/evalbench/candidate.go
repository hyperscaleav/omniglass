package evalbench

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The bench's schema in the run's database: the probe row the commit
// round trip writes, and, on the simulated clock only, the clock.
//
// The simulated clock (ClockSim, for the package's own tests and a quick
// look in development): the storage layer reads one clock, the database's
// (now() in its statements, dbNow in Go), so on it the run's database reads
// a simulated one: the time functions are shadowed, in this schema put ahead
// of pg_catalog on the database's search path, by functions reading one row
// the loop moves a second at a time, so every judgment, streak and sustain
// runs on simulated time whatever the pace. The simulated clock never reads
// behind the wall clock: column defaults resolved when their table was made
// still read the real one, and a mark stamped by one must come due. It
// changes what it measures (every now() a table read, a now() that can move
// inside a transaction), which is why its report is not a measurement. The
// wall clock (ClockWall, the default) touches nothing.
const benchSchema = "og_evalbench"

var clockFuncs = []struct{ name, volatility string }{
	{"now", "stable"},
	{"transaction_timestamp", "stable"},
	{"statement_timestamp", "stable"},
	{"clock_timestamp", "volatile"},
}

// installBench makes the bench's schema and probe row in the run database,
// and on ClockSim shadows its time functions with the simulated clock, set
// to at. Connections opened afterwards read it.
func installBench(ctx context.Context, dsn, clock string, at time.Time) error {
	c, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return err
	}
	defer func() { _ = c.Close(ctx) }()
	stmts := []string{
		`create schema if not exists ` + benchSchema,
		`create table if not exists ` + benchSchema + `.probe (n bigint not null)`,
		`delete from ` + benchSchema + `.probe`,
		`insert into ` + benchSchema + `.probe values (0)`,
	}
	if clock == ClockSim {
		stmts = append(stmts, `create table if not exists `+benchSchema+`.sim (t timestamptz not null)`, `delete from `+benchSchema+`.sim`)
		for _, f := range clockFuncs {
			stmts = append(stmts, fmt.Sprintf(`create or replace function %[1]s.%[2]s() returns timestamptz
			language sql %[3]s parallel safe as $$ select t from %[1]s.sim $$`, benchSchema, f.name, f.volatility))
		}
		stmts = append(stmts, `alter database `+pgx.Identifier{c.Config().Database}.Sanitize()+
			` set search_path = `+benchSchema+`, pg_catalog, "$user", public`)
	}
	for _, s := range stmts {
		if _, err := c.Exec(ctx, s); err != nil {
			return fmt.Errorf("evalbench: install the bench schema: %w", err)
		}
	}
	if clock == ClockSim {
		_, err = c.Exec(ctx, `insert into `+benchSchema+`.sim values ($1)`, at)
	}
	return err
}

// batches splits samples into batches of about rows rows, never splitting a
// unit: a unit's change lands in one transaction.
func batches(samples []Sample, rows int) [][]Sample {
	var out [][]Sample
	start := 0
	for i := range samples {
		last := i == len(samples)-1 || samples[i+1].Unit != samples[i].Unit
		if last && i+1-start >= rows {
			out = append(out, samples[start:i+1])
			start = i + 1
		}
	}
	if start < len(samples) {
		out = append(out, samples[start:])
	}
	return out
}

// evalbenchSource is the source every sample lands under.
const evalbenchSource = "evalbench"

// ingestBatch is samples as the push lane lands them, at now.
func (l *loop) ingestBatch(id string, now time.Time, samples []Sample) storage.IngestBatch {
	b := storage.IngestBatch{BatchID: id, Writer: storage.PushWriter()}
	for _, s := range samples {
		ser := l.fleet.Series[s.Series]
		if ser.Lane == rules.LaneMetric {
			b.Metrics = append(b.Metrics, storage.MetricSampleWrite{OwnerKind: "component", OwnerID: ser.Owner, Key: ser.Key,
				Value: ser.Num[s.Level], Source: evalbenchSource, TS: now})
			continue
		}
		b.Properties = append(b.Properties, storage.PropertySampleWrite{OwnerKind: "component", OwnerID: ser.Owner, Key: ser.Key,
			Value: ser.Text[s.Level], Source: evalbenchSource, TS: now})
	}
	return b
}

// commitRoundTrip is the p50 of single-row autocommit writes: with a
// synchronous standby, the replication round trip is in it.
func commitRoundTrip(ctx context.Context, c *pgx.Conn) (float64, error) {
	var trips []time.Duration
	for range 50 {
		t := time.Now()
		if _, err := c.Exec(ctx, `update `+benchSchema+`.probe set n = n + 1`); err != nil {
			return 0, err
		}
		trips = append(trips, time.Since(t))
	}
	return Summarize(trips).P50Ms, nil
}

// statStatementsOn makes pg_stat_statements in the run's database when the
// server preloads it, and says whether it is there.
func statStatementsOn(ctx context.Context, c *pgx.Conn) bool {
	if _, err := c.Exec(ctx, `create extension if not exists pg_stat_statements`); err != nil {
		return false
	}
	var n int
	return c.QueryRow(ctx, `select count(*) from pg_stat_statements limit 1`).Scan(&n) == nil
}

// readStatStatements totals pg_stat_statements over the run's database.
func readStatStatements(ctx context.Context, c *pgx.Conn) *StatStatements {
	var s StatStatements
	if err := c.QueryRow(ctx, `select coalesce(sum(calls), 0)::bigint, coalesce(sum(total_exec_time), 0)::float8, coalesce(sum(wal_bytes), 0)::bigint
		from pg_stat_statements where dbid = (select oid from pg_database where datname = current_database())`).Scan(&s.Calls, &s.ExecMs, &s.WALBytes); err != nil {
		return nil
	}
	s.ExecMs = round2(s.ExecMs)
	return &s
}

// replication is the primary's view of its standbys.
func replication(ctx context.Context, c *pgx.Conn) ([]map[string]any, error) {
	rows, err := c.Query(ctx, `select application_name, state, sync_state,
		coalesce(extract(epoch from write_lag) * 1000, 0)::float8, coalesce(extract(epoch from flush_lag) * 1000, 0)::float8,
		coalesce(extract(epoch from replay_lag) * 1000, 0)::float8 from pg_stat_replication order by 1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []map[string]any
	for rows.Next() {
		var name, state, sync string
		var w, f, r float64
		if err := rows.Scan(&name, &state, &sync, &w, &f, &r); err != nil {
			return nil, err
		}
		out = append(out, map[string]any{"application_name": name, "state": state, "sync_state": sync,
			"write_lag_ms": round2(w), "flush_lag_ms": round2(f), "replay_lag_ms": round2(r)})
	}
	return out, rows.Err()
}
