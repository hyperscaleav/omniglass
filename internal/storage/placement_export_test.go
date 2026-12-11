package storage

import (
	"context"
	"fmt"
	"strings"

	"github.com/hyperscaleav/omniglass/internal/scope"
)

// PlacementWorklistSQL is the statement an outpost's worklist pull selects its
// tasks with, for the placement benchmark to explain: the routing helpers'
// own text, not a copy. It lives in a _test.go file, so it exists only in the
// test binary.
func PlacementWorklistSQL() string {
	return `select t.id, t.mode, i.id::text, i.name, i.transport, i.params, t.spec, i.inputs, i.component
		from task t
		join endpoint i on i.id = t.endpoint_id
		` + placementForSQL("i", "pl", candidateEndpointsSQL("$1")) + `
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

// PlacementRun runs sql and drains its rows, returning how many there were,
// for the benchmark to time a statement shaped as it was before placement.
func (p *PG) PlacementRun(ctx context.Context, sql string, args ...any) (int, error) {
	rows, err := p.pool.Query(ctx, sql, args...)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		n++
	}
	return n, rows.Err()
}

// PlacementMaterializePins writes every endpoint's resolved outpost onto the
// endpoint's own pin, so the statements that read the pin column (how a
// collector was chosen before bindings) give the same answer the resolver does.
// The benchmark uses it to time those statements on the same fleet.
func (p *PG) PlacementMaterializePins(ctx context.Context) error {
	_, err := p.pool.Exec(ctx, `update endpoint e set outpost_id = pl.outpost_id
		from endpoint_placement pl where pl.endpoint_id = e.id and pl.outpost_id is not null`)
	return err
}

// PlacementPinWorklistSQL, PlacementPinOwnersSQL and PlacementPinGetSQL are the
// three hot statements as they read before bindings: collector straight off
// endpoint.outpost_id.
func PlacementPinWorklistSQL() string {
	return `select t.id, t.mode, i.id::text, i.name, i.transport, i.params, t.spec, i.inputs, i.component, d.spec,
			i.session_retry, coalesce(d.id::text, '')
		from task t
		join endpoint i on i.id = t.endpoint_id
		left join driver d on d.id = i.driver_id
		where ` + collectedBySQL("i.outpost_id", "i.transport", "$1") + ` and t.enabled = true
		order by t.id`
}

func PlacementPinOwnersSQL() string {
	return `select t.id, i.component::text, i.id, i.name, i.transport, coalesce(i.outpost_id::text, '')
		from task t
		join endpoint i on i.id = t.endpoint_id
		where t.id = any($1::text[]) and ` + collectedBySQL("i.outpost_id", "i.transport", "$2") + ` and i.component is not null`
}

// PlacementGetEndpointBefore is GetEndpoint as it read before bindings: the
// same reference lookup, endpoint read and scope check, with no placement read.
func (p *PG) PlacementGetEndpointBefore(ctx context.Context, ref string, read scope.Set) (*Endpoint, error) {
	id, err := endpointIDByRef(ctx, p.pool, ref, read)
	if err != nil {
		return nil, err
	}
	it, err := scanEndpoint(p.pool.QueryRow(ctx, `select `+endpointCols+` from endpoint where id = $1`, id))
	if err != nil {
		return nil, err
	}
	if in, err := componentInScope(ctx, p.pool, it.ComponentID, read); err != nil || !in {
		return nil, ErrEndpointNotFound
	}
	return it, nil
}
