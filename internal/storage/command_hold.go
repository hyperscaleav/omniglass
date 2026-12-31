package storage

import (
	"context"
	"fmt"

	"github.com/hyperscaleav/omniglass/internal/collection/probekeys"
	"github.com/jackc/pgx/v5"
)

// command_hold is the server's own record of what a command sent through a
// managing component takes down (#3633). The gate an outpost closes covers
// only the endpoints it reads itself, and a managed component is often read by
// another outpost: a reboot sent by the platform's outpost leaves the codec's
// outpost none the wiser. The row holds the codec's reachability alarm
// wherever it is read (endpointHeld).
//
// A hold starts with the command's first delivery, and a redelivery adds no
// row. It is over once the component has come back (an endpoint read up after
// the command ran, and none reads down) or the manager answered that it would
// not do it, and never outlasts the command type's hold_seconds from its last
// delivery. A send with no answer keeps its hold: the command may have run.

// startCommandHolds writes the hold of each of these commands the caller's
// transaction has just claimed for delivery. In the claim's transaction, a
// command is never delivered without its hold, nor held without being
// delivered.
func startCommandHolds(ctx context.Context, tx pgx.Tx, holds map[int64]bool, claimed map[int64]int) error {
	var ids []int64
	for id := range holds {
		if claimed[id] > 0 {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	if _, err := tx.Exec(ctx, `insert into command_hold (command_id, component_id)
		select c.id, c.target_id from command c where c.id = any($1::bigint[]) and c.target_kind = 'component'
		order by c.id
		on conflict on constraint command_hold_key do nothing`, ids); err != nil {
		return fmt.Errorf("storage: hold what %d commands take down: %w", len(ids), err)
	}
	return nil
}

// commandRefusedSQL is whether command c was answered with a refusal: a reply
// came back, and it failed the command. One that ended sent, not confirmed was
// not refused: it may have run (#4494).
const commandRefusedSQL = `(c.reply is not null and c.status <> '` + StatusSentNotConfirmed + `' and (c.exec_error is not null or c.status = 'failed'))`

// holdRunningSQL is whether command c of type ct is inside its hold at now
// (an SQL expression): its last delivery plus the type's hold_seconds, unless
// it was refused.
func holdRunningSQL(now string) string {
	return `(not ` + commandRefusedSQL + ` and c.dispatched_at + make_interval(secs => ct.hold_seconds) > ` + now + `)`
}

// backUpSinceSQL is whether an endpoint (component and name SQL expressions)
// read up after command c ran. An up row lands only when the reading changes,
// so it means the endpoint was down and came back.
func backUpSinceSQL(component, name string) string {
	return `exists (select 1 from property up where up.owner_kind = 'component' and up.component_id = ` + component + ` and up.instance = ` + name + `
		and up.provenance = 'observed' and up.value #>> '{}' = 'up' and up.ts > c.executed_at
		and up.property_type_id = (select id from property_type where namespace = 'builtin' and name = '` + probekeys.EndpointReachable + `'))`
}

// endCommandHolds ends every hold that is over, in one statement.
func (p *PG) endCommandHolds(ctx context.Context) error {
	if _, err := p.pool.Exec(ctx, `
		with over as materialized (
			select h.id from command_hold h join command c on c.id = h.command_id join command_type ct on ct.id = c.command_type_id
			cross join lateral (select bool_or(`+backUpSinceSQL("e.component", "e.name")+`) as back,
				bool_or(`+latestReachSQL("e.component", "e.name")+` = 'down') as down
				from endpoint e where e.component = h.component_id and not e.out_of_band) now_reads
			where h.ended_at is null and (not (`+holdRunningSQL("now()")+`) or (now_reads.back and now_reads.down is not true))
			order by h.id for update of h skip locked)
		update command_hold h set ended_at = now() from over where h.id = over.id`); err != nil {
		return fmt.Errorf("storage: end command holds: %w", err)
	}
	return nil
}
