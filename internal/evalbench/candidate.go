package evalbench

import (
	"context"
	"fmt"
	"regexp"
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
// the loop moves a second at a time, so every evaluation, streak and sustain
// runs on simulated time whatever the pace. Column defaults resolved when
// their table was made (a mark's now()) would still read the real clock, so
// they are pointed at the simulated one too (simDefaults): a mark stamped by
// one comes due on simulated time. A second ends only when its ingest, calc tick and sweep have
// finished, however long they take, so on this clock no work is lost to
// lag. It changes what it measures (every now() a table read, a now() that
// can move inside a transaction), so its report is not a measurement. The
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
		if _, err := c.Exec(ctx, `insert into `+benchSchema+`.sim values ($1)`, at); err != nil {
			return err
		}
		return simDefaults(ctx, c)
	}
	return nil
}

// clockCall matches a call of a time function in a column default's
// expression as Postgres prints it.
var clockCall = regexp.MustCompile(`\b(now|transaction_timestamp|statement_timestamp|clock_timestamp)\(\)|\bCURRENT_TIMESTAMP\b`)

// simDefaults points every column default that reads the clock at the
// simulated one: a default's function was resolved when its table was made,
// so the shadowing search path does not reach it.
func simDefaults(ctx context.Context, c *pgx.Conn) error {
	rows, err := c.Query(ctx, `select a.attrelid::regclass::text, a.attname, pg_get_expr(d.adbin, d.adrelid)
		from pg_attrdef d
		join pg_attribute a on a.attrelid = d.adrelid and a.attnum = d.adnum
		join pg_class r on r.oid = d.adrelid
		join pg_namespace n on n.oid = r.relnamespace
		where n.nspname not in ('pg_catalog', 'information_schema', $1) and n.nspname not like 'pg_toast%'
			and a.attgenerated = '' and not a.attisdropped
		order by 1, 2`, benchSchema)
	if err != nil {
		return fmt.Errorf("evalbench: read the column defaults: %w", err)
	}
	type def struct{ table, column, expr string }
	var defs []def
	for rows.Next() {
		var d def
		if err := rows.Scan(&d.table, &d.column, &d.expr); err != nil {
			rows.Close()
			return err
		}
		if clockCall.MatchString(d.expr) {
			defs = append(defs, d)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, d := range defs {
		expr := clockCall.ReplaceAllStringFunc(d.expr, func(m string) string {
			if m == "CURRENT_TIMESTAMP" {
				return benchSchema + ".now()"
			}
			return benchSchema + "." + m
		})
		if _, err := c.Exec(ctx, `alter table `+d.table+` alter column `+pgx.Identifier{d.column}.Sanitize()+` set default `+expr); err != nil {
			return fmt.Errorf("evalbench: point %s.%s's default at the simulated clock: %w", d.table, d.column, err)
		}
	}
	return nil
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

// ingestBatch is samples as the writer class of each key lands them, at now:
// a collected key through the push lane, an outpost-probe key as an outpost's
// task group (its writer holding the component and the endpoint the sample
// names), a platform key as a group the process writes.
func (l *loop) ingestBatch(id string, now time.Time, samples []Sample) storage.IngestBatch {
	b := storage.IngestBatch{BatchID: id, Writer: storage.PushWriter()}
	groups := map[string]int{} // a group's writer, by the endpoint it speaks for, to its place in b.Groups
	groupOf := func(ser Series) *storage.IngestGroup {
		var key string
		var w storage.KeyWriter
		switch ser.Writer {
		case WriterProbe:
			key, w = "probe\x00"+ser.Owner+"\x00"+ser.Instance, storage.OutpostWriter(ser.Owner, ser.Instance)
		default:
			key, w = "platform", storage.ProcessWriter()
		}
		i, ok := groups[key]
		if !ok {
			b.Groups = append(b.Groups, storage.IngestGroup{TaskID: key, Writer: w})
			i = len(b.Groups) - 1
			groups[key] = i
		}
		return &b.Groups[i]
	}
	for _, s := range samples {
		ser := l.fleet.Series[s.Series]
		var metrics *[]storage.MetricSampleWrite
		var props *[]storage.PropertySampleWrite
		if rec, ok := l.fleet.Records[ser.Owner]; ok && ser.Writer == WriterPush {
			landRecord(&b, rec, ser, s.Level, now)
			continue
		}
		if ser.Writer == WriterPush {
			metrics, props = &b.Metrics, &b.Properties
		} else {
			g := groupOf(ser)
			metrics, props = &g.Metrics, &g.Properties
		}
		if ser.Lane == rules.LaneMetric {
			*metrics = append(*metrics, storage.MetricSampleWrite{OwnerKind: "component", OwnerID: ser.Owner, Key: ser.Key,
				Instance: ser.Instance, Value: ser.Num[s.Level], Source: evalbenchSource, TS: now})
			continue
		}
		*props = append(*props, storage.PropertySampleWrite{OwnerKind: "component", OwnerID: ser.Owner, Key: ser.Key,
			Instance: ser.Instance, Value: ser.Text[s.Level], Source: evalbenchSource, TS: now})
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
