package storage

import (
	"context"
	"fmt"
	"strings"
)

// PlacementWorklistSQL is the statement an outpost's worklist pull selects its
// tasks with, for the placement benchmark to explain: the routing helpers'
// own text, not a copy. It lives in a _test.go file, so it exists only in the
// test binary.
func PlacementWorklistSQL() string {
	return `select t.id, t.mode, i.id::text, i.name, i.transport, i.params, t.spec, i.inputs, i.component
		from task t
		join endpoint i on i.id = t.endpoint_id
		` + placementJoinSQL("i", "pl") + `
		where ` + collectedBySQL("pl.outpost_id", "i.transport", "$1") + ` and t.enabled = true
		order by t.id`
}

// PlacementExplain runs EXPLAIN (ANALYZE, BUFFERS) on sql with args and
// returns the plan text.
func (p *PG) PlacementExplain(ctx context.Context, sql string, args ...any) (string, error) {
	rows, err := p.pool.Query(ctx, "explain (analyze, buffers) "+sql, args...)
	if err != nil {
		return "", fmt.Errorf("storage: explain: %w", err)
	}
	defer rows.Close()
	var b strings.Builder
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			return "", err
		}
		b.WriteString(line + "\n")
	}
	return b.String(), rows.Err()
}

// PlacementCount reads the number of endpoints endpoint_placement resolves.
func (p *PG) PlacementCount(ctx context.Context) (int, error) {
	var n int
	err := p.pool.QueryRow(ctx, `select count(*) from endpoint_placement where outpost_id is not null or source_kind <> 'default'`).Scan(&n)
	return n, err
}

// SetPlacementHook installs a function the secret guard of a placement write
// calls once its snapshots are read and before it commits, so a test can hold
// one write open while another runs.
func (p *PG) SetPlacementHook(f func()) { p.placementHook = f }
