package storage

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/hyperscaleav/omniglass/internal/driver"
)

// A table row's lifecycle (#2887, ADR-2877 point 4). recordTableReads keeps
// a row live while its table's latest complete read saw it and missing since
// the first complete read without it; this file ends rows. A row ends when
// its table's expiry passes after it was last observed (a missing row only:
// a live one was observed by the latest read), when its driver stops
// reading the table, or when an operator ends it early (EndInstance). A row
// that returns is live again (recordTableReads clears the end), its series
// the one it had.
//
// Expiry is a periodic sweep (EndTableInstances), never an evaluation on
// read: an end is a transition later work acts on (an alarm on the instance
// clears with the end's reason, #2888; retention drops an ended row's
// series), and an evaluation on read would leave nothing to act on. The
// sweep stamps the expiry's own instant, so the record is exact whenever
// the sweep runs; between that instant and the sweep (a minute at most,
// tableInstanceSweepEvery in internal/bus) the row still reads missing.

// The end reasons a table_instance row carries (its end_reason check).
const (
	EndReasonExpired   = "expired"
	EndReasonOperator  = "operator"
	EndReasonTableGone = "table_gone"
)

// TableInstanceEnds is what one sweep ended: the missing rows past their
// table's expiry, and the rows of tables their driver no longer reads.
type TableInstanceEnds struct {
	Expired   int64
	TableGone int64
}

// readsTableSQL is whether the driver row d (an alias) still reads the
// table its poll fn (a SQL expression) names: a poll of that name reading
// records with no identity, or walking (driver.Poll.ReadsTable, the same
// predicate driverEmitsSQL holds a row's liveness to).
func readsTableSQL(d, fn string) string {
	return fmt.Sprintf(`jsonb_path_exists(%[1]s.spec, '$.polls[*] ? (@.name == $f && (exists(@.records) || exists(@.request.walk)) && !(exists(@.identity)))',
		jsonb_build_object('f', %[2]s))`, d, fn)
}

// EndTableInstances is the lifecycle's sweep as of now: every row not yet
// ended of a table its endpoint's driver no longer reads ends now
// (table_gone), and every missing row whose table's expiry has passed since
// it was last observed ends at that instant (expired). Each table's expiry
// is its poll's (driver.Poll.ExpiryOr). Idempotent: an ended row is never
// ended again.
func (p *PG) EndTableInstances(ctx context.Context, now time.Time) (TableInstanceEnds, error) {
	var out TableInstanceEnds
	tag, err := p.pool.Exec(ctx, `update table_instance ti set ended_at = $1, end_reason = '`+EndReasonTableGone+`'
		from table_read tr join endpoint e on e.id = tr.endpoint_id left join driver d on d.id = e.driver_id
		where ti.endpoint_id = tr.endpoint_id and ti.function_name = tr.function_name and ti.ended_at is null
		  and (d.id is null or not `+readsTableSQL("d", "tr.function_name")+`)`, now)
	if err != nil {
		return out, fmt.Errorf("storage: end the rows of tables no longer read: %w", err)
	}
	out.TableGone = tag.RowsAffected()

	// The tables holding a missing row, each with its poll as declared, so
	// its expiry is parsed by the one rule the spec validates by.
	rows, err := p.pool.Query(ctx, `select t.endpoint_id, t.function_name,
			coalesce(jsonb_path_query_first(d.spec, '$.polls[*] ? (@.name == $f)', jsonb_build_object('f', t.function_name)), '{}'::jsonb)
		from (select distinct endpoint_id, function_name from table_instance
			where missing_since is not null and ended_at is null) t
		join endpoint e on e.id = t.endpoint_id join driver d on d.id = e.driver_id`)
	if err != nil {
		return out, fmt.Errorf("storage: read the tables holding a missing row: %w", err)
	}
	type table struct {
		endpoint, function string
		expiry             time.Duration
	}
	var tables []table
	for rows.Next() {
		var (
			t    table
			poll []byte
		)
		if err := rows.Scan(&t.endpoint, &t.function, &poll); err != nil {
			rows.Close()
			return out, fmt.Errorf("storage: read the tables holding a missing row: %w", err)
		}
		var pl driver.Poll
		_ = json.Unmarshal(poll, &pl) // a poll that does not decode takes the default
		t.expiry = pl.ExpiryOr()
		tables = append(tables, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return out, fmt.Errorf("storage: read the tables holding a missing row: %w", err)
	}
	for _, t := range tables {
		tag, err := p.pool.Exec(ctx, `update table_instance set ended_at = last_observed_at + $3 * interval '1 microsecond', end_reason = '`+EndReasonExpired+`'
			where endpoint_id = $1 and function_name = $2 and missing_since is not null and ended_at is null
			  and last_observed_at + $3 * interval '1 microsecond' <= $4`,
			t.endpoint, t.function, t.expiry.Microseconds(), now)
		if err != nil {
			return out, fmt.Errorf("storage: end the expired rows of %s/%s: %w", t.endpoint, t.function, err)
		}
		out.Expired += tag.RowsAffected()
	}
	return out, nil
}
