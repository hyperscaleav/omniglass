package storage

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
)

// A write that changes what an outpost's worklist holds announces the outpost on
// commit (#1945, ADR-1945; every writer beyond the endpoint's own, #1997), so
// the bus can nudge it to pull now rather than on its next scheduled pull.
// The announcement is a Postgres NOTIFY issued in the writing transaction:
// Postgres delivers it only if that transaction commits, once per outpost
// however many rows the write touched. Nothing depends on it
// arriving: a lost one costs the outpost only the wait until its scheduled pull.

// worklistChangedChannel is the NOTIFY channel; each payload is an outpost name.
const worklistChangedChannel = "og_worklist_changed"

// WorklistListenApp is the application_name of the connection WorklistChanges
// listens on, so an operator (or a test) can find it in pg_stat_activity.
const WorklistListenApp = "omniglass-worklist-listen"

// The listener's reconnect backoff after its connection drops.
const (
	listenBackoffBase = 100 * time.Millisecond
	listenBackoffCap  = 5 * time.Second
)

// notifyWorklistChanged announces the outpost each endpoint is placed on, as of
// this point in tx. A write that moves an endpoint off an outpost, or deletes it,
// calls it before the change as well as after, so both outposts hear.
func notifyWorklistChanged(ctx context.Context, tx pgx.Tx, endpointIDs ...string) error {
	return announceOutpostsOf(ctx, tx, `select pl.outpost_id, e.transport from endpoint e `+placementForSQL("e", "pl", `select unnest($2::uuid[])`)+` where e.id = any($2)`, endpointIDs)
}

// announceOutpostsOf announces each collector the endpoints endpointsSQL selects
// are held by, as of this point in tx: the query selects each endpoint's
// outpost_id and transport, and an outpost is announced by its name, the
// server by its token. The query's own arguments start at $2: $1 is the
// channel. It is the one way a writer names the collectors it touched, so each
// writer states only which endpoints.
//
// A change to what an outpost collects is also a change to the outpost's
// detail, so each outpost announced is noted on the change lane too (#3579):
// a page following outpost:<name> refetches its endpoints once the write
// commits. The server collects for no topic, so it is not noted.
func announceOutpostsOf(ctx context.Context, tx pgx.Tx, endpointsSQL string, args ...any) error {
	return noteAnnounced(ctx, tx, announceTargetsSQL(endpointsSQL), append([]any{worklistChangedChannel}, args...)...)
}

// announceEveryOutpost announces every outpost and the server, for a write every
// worklist carries (the platform report window, the server collection switch).
func announceEveryOutpost(ctx context.Context, tx pgx.Tx) error {
	return noteAnnounced(ctx, tx, `select user_id::text, pg_notify($1, name)::text from outpost
		union all select null, pg_notify($1, '`+ServerToken+`')::text`, worklistChangedChannel)
}

// noteAnnounced runs an announcement whose rows select each outpost's id
// (null for the server) and notes each outpost as changed.
func noteAnnounced(ctx context.Context, tx pgx.Tx, sql string, args ...any) error {
	rows, err := tx.Query(ctx, sql, args...)
	if err != nil {
		return fmt.Errorf("storage: announce a worklist change: %w", err)
	}
	var ids []string
	for rows.Next() {
		var id *string
		var notified *string
		if err := rows.Scan(&id, &notified); err != nil {
			rows.Close()
			return fmt.Errorf("storage: announce a worklist change: %w", err)
		}
		if id != nil {
			ids = append(ids, *id)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("storage: announce a worklist change: %w", err)
	}
	for _, id := range ids {
		noteChangeOn(tx, "outpost", id)
	}
	return nil
}

// secretUserOutpostsSQL selects the outposts of the endpoints that resolve secret
// $2: an endpoint whose inputs name the secret and whose component the
// secret's owner covers (the platform, the component or an ancestor, or a
// location in the component's chain). It is a superset of the endpoints the
// secret actually wins for, which costs a spare pull at most; a shadowed
// endpoint's worklist does not change, but an announcement it did not need is
// harmless where a missed one is a wait.
var secretUserOutpostsSQL = `
	with recursive s as (
		select name, owner_kind, component_id, location_id from secret where id = $2
	), comps(id) as (
		select component_id from s where owner_kind = 'component'
		union select c.id from component c join comps on c.parent_id = comps.id
	), locs(id) as (
		select location_id from s where owner_kind = 'location'
		union select l.id from location l join locs on l.parent_id = locs.id
	), hit as (
		select e.id from endpoint e, s
		where exists (select 1 from jsonb_each_text(e.inputs) i where i.value = s.name)
		  and (s.owner_kind = 'platform'
		       or e.component in (select id from comps)
		       or e.component in (select c.id from component c where c.location_id in (select id from locs)))
	)
	select pl.outpost_id, e.transport from endpoint e ` + placementForSQL("e", "pl", `select id from hit`) + `
	where e.id in (select id from hit)`

// connectionOutpostsSQL selects the outposts whose worklist carries the
// connection of component $2 through upstream $3: those where both have an
// in-band endpoint, the join OutpostWorklist's connection upstreams make.
var connectionOutpostsSQL = `
	select pi.outpost_id, i.transport from endpoint i
	` + placementForSQL("i", "pi", `select id from endpoint where component = $2`) + `
	join endpoint u on u.component = $3 and not u.out_of_band
	` + placementForSQL("u", "pu", `select id from endpoint where component = $3`) + ` and ` + sameCollectorSQL("u", "pu", "i", "pi") + `
	where i.component = $2 and not i.out_of_band`

// connectedThroughOutpostsSQL selects the outposts whose worklist carries component $2
// as a connection upstream, by name: a rename changes each of them.
var connectedThroughOutpostsSQL = `
	select pi.outpost_id, i.transport from connection_relationship r
	join endpoint i on i.component = r.downstream_component_id and not i.out_of_band
	` + placementForSQL("i", "pi", `select i2.id from endpoint i2 join connection_relationship r2 on r2.downstream_component_id = i2.component where r2.upstream_component_id = $2 and r2.ended_at is null`) + `
	join endpoint u on u.component = r.upstream_component_id and not u.out_of_band
	` + placementForSQL("u", "pu", `select id from endpoint where component = $2`) + ` and ` + sameCollectorSQL("u", "pu", "i", "pi") + `
	where r.upstream_component_id = $2 and r.ended_at is null`

// componentOutpostsSQL selects the outposts of component $2's own endpoints: a
// relocation changes the location secrets only they resolve.
var componentOutpostsSQL = `select pl.outpost_id, e.transport from endpoint e ` + placementForSQL("e", "pl", `select id from endpoint where component = $2`) + ` where e.component = $2`

// subtreeComponentOutpostsSQL selects the outposts of every endpoint on component
// $2 or a descendant: a reparent changes which component secrets their
// inputs resolve.
var subtreeComponentOutpostsSQL = `
	with recursive sub(id) as (
		select $2::uuid union select c.id from component c join sub on c.parent_id = sub.id
	)
	select pl.outpost_id, e.transport from endpoint e ` + placementForSQL("e", "pl", `select id from endpoint where component in (select id from sub)`) + ` where e.component in (select id from sub)`

// subtreeLocationOutpostsSQL selects the outposts of every endpoint on a component
// placed in location $2 or below it: a location move changes the chain their
// location secrets resolve along.
var subtreeLocationOutpostsSQL = `
	with recursive sub(id) as (
		select $2::uuid union select l.id from location l join sub on l.parent_id = sub.id
	)
	select pl.outpost_id, e.transport from endpoint e ` + placementForSQL("e", "pl", `select e2.id from endpoint e2 join component c2 on c2.id = e2.component where c2.location_id in (select id from sub)`) + ` join component c on c.id = e.component
	where c.location_id in (select id from sub)`

// driverSpecOutpostsSQL selects the outposts of every endpoint attached through
// driver $2 when its spec now differs from $3, the spec before the write. A
// task carries its driver's session block and ladder off the live spec and no
// task id hashes them, so an edit to either alone re-derives no task and still
// changes the worklist; a label edit, or a spec rewritten unchanged, selects
// none.
var driverSpecOutpostsSQL = `
	select pl.outpost_id, e.transport from endpoint e ` + placementForSQL("e", "pl", `select e2.id from endpoint e2 join driver d2 on d2.id = e2.driver_id where d2.id = $2 and d2.spec is distinct from $3::jsonb`) + ` join driver d on d.id = e.driver_id
	where d.id = $2 and d.spec is distinct from $3::jsonb`

// priorDriverSpec reads the spec of the driver driverRowSQL selects ($1 and
// on are args) and locks the row, so the write that follows compares against
// the spec it replaced. A driver not yet written reads nil.
func priorDriverSpec(ctx context.Context, tx pgx.Tx, driverRowSQL string, args ...any) ([]byte, error) {
	var spec []byte
	err := tx.QueryRow(ctx, `select spec from driver where `+driverRowSQL+` for update`, args...).Scan(&spec)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("storage: read the driver spec before the write: %w", err)
	}
	return spec, nil
}

// WorklistChanges listens for worklist changes and sends each announced outpost
// name on the returned channel until ctx ends, when it closes. When the first
// connect succeeds it returns with the listen in place, so a change committed
// after it returns arrives. The listen holds one connection of its own,
// outside the pool. When that connection cannot be opened, or drops, it is
// retried on backoff, and the changes committed while it was down are not
// replayed: a nudge only shortens the wait, so the listener never stops the
// server, and an outpost it misses pulls on its schedule.
func (p *PG) WorklistChanges(ctx context.Context) (<-chan string, error) {
	conn, err := p.listenWorklist(ctx)
	if err != nil {
		slog.Warn("worklist change listener could not connect, retrying", "facility", "collection",
			"retry_in", listenBackoffBase.String(), "error", err.Error())
	}
	out := make(chan string, 64)
	go func() {
		defer close(out)
		backoff := listenBackoffBase
		for {
			if conn != nil {
				up := time.Now()
				err := forwardChanges(ctx, conn, out)
				cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
				_ = conn.Close(cctx)
				cancel()
				conn = nil
				if ctx.Err() != nil {
					return
				}
				// A connection that held resets the backoff; one dropped as
				// soon as it listened (a pooler that refuses LISTEN, a
				// reaper) keeps backing off, so the retry does not spin.
				if time.Since(up) >= listenBackoffCap {
					backoff = listenBackoffBase
				}
				slog.Warn("worklist change listener dropped, reconnecting", "facility", "collection",
					"retry_in", backoff.String(), "error", err.Error())
			}
			t := time.NewTimer(backoff)
			select {
			case <-ctx.Done():
				t.Stop()
				return
			case <-t.C:
			}
			backoff = min(backoff*2, listenBackoffCap)
			if conn, err = p.listenWorklist(ctx); err != nil {
				slog.Warn("worklist change listener could not reconnect", "facility", "collection",
					"retry_in", backoff.String(), "error", err.Error())
			}
		}
	}()
	return out, nil
}

// listenWorklist opens the listen connection and LISTENs on it.
func (p *PG) listenWorklist(ctx context.Context) (*pgx.Conn, error) {
	cfg := p.pool.Config().ConnConfig.Copy()
	cfg.RuntimeParams["application_name"] = WorklistListenApp
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("storage: connect the worklist change listener: %w", err)
	}
	if _, err := conn.Exec(ctx, "listen "+worklistChangedChannel); err != nil {
		_ = conn.Close(ctx)
		return nil, fmt.Errorf("storage: listen for worklist changes: %w", err)
	}
	return conn, nil
}

// forwardChanges sends each notification's outpost name to out until the
// connection fails or ctx ends, returning why.
func forwardChanges(ctx context.Context, conn *pgx.Conn, out chan<- string) error {
	for {
		n, err := conn.WaitForNotification(ctx)
		if err != nil {
			return err
		}
		if n.Payload == "" {
			continue // a bare NOTIFY names no outpost; nothing to nudge
		}
		select {
		case out <- n.Payload:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}
