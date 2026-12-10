package storage

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/transport"
	"github.com/jackc/pgx/v5"
)

// Server collection (#3513). The server collects the endpoints no outpost
// holds. It does it by running the outpost engine in its own process, and the
// engine and every telemetry row key on an outpost identity, so the server
// runs as one hidden outpost row flagged built_in. It is a placement, not an
// outpost an operator manages: no list, read, picker, enroll, update or delete
// reaches it, and every read says "the server" where it would name it.
//
// An endpoint with no outpost (outpost_id null) resolves to that row at the
// query (collectorSQL), never by rewriting the stored row, so a later
// placement step can put a resolver between the two.

// BuiltinOutpostName is the built-in outpost's name. It begins with an
// underscore, which the name rule refuses an operator, so no operator outpost
// can ever hold it, and CreateOutpost refuses it by name as well.
const BuiltinOutpostName = "_server"

// builtinOutpostIDSQL is the SQL scalar for the built-in outpost's user id.
const builtinOutpostIDSQL = `(select user_id from outpost where built_in)`

// pushTransportsSQL lists the push transports (a webhook), which the server
// hosts and no engine dials: an endpoint on one never resolves to the
// built-in outpost.
var pushTransportsSQL = func() string {
	var names []string
	for _, t := range transport.All() {
		if t.Push {
			names = append(names, "'"+t.Name+"'")
		}
	}
	if len(names) == 0 {
		return "''"
	}
	return strings.Join(names, ", ")
}()

// collectorSQL is the outpost that collects an endpoint: its own outpost, or
// the built-in one when it has none and is not a push endpoint. outpostCol and
// transportCol are the endpoint's columns, qualified.
func collectorSQL(outpostCol, transportCol string) string {
	return "coalesce(" + outpostCol + ", case when " + transportCol + " not in (" + pushTransportsSQL + ") then " + builtinOutpostIDSQL + " end)"
}

// collectedBySQL is the condition that the endpoint collects on the outpost
// outpostIDExpr names (a SQL scalar), for the queries an index on
// endpoint.outpost_id should still serve: the equality arm uses the index, and
// the null arm applies only when the outpost is the built-in one.
func collectedBySQL(outpostCol, transportCol, outpostIDExpr string) string {
	return "(" + outpostCol + " = " + outpostIDExpr + " or (" + outpostCol + " is null and " + transportCol + " not in (" + pushTransportsSQL + ") and " + outpostIDExpr + " = " + builtinOutpostIDSQL + "))"
}

// EnsureBuiltinOutpost is the boot seed's step for the built-in outpost: it
// creates the row the first time and leaves it alone after. It has no
// platform component and no enrollment, since nothing claims it: the server
// mints its credential in its own process (BuiltinOutpostCredential).
func (p *PG) EnsureBuiltinOutpost(ctx context.Context) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin ensure built-in outpost: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `select pg_advisory_xact_lock(hashtextextended($1, 0))`, "built-in outpost boot"); err != nil {
		return fmt.Errorf("storage: lock the built-in outpost step: %w", err)
	}
	var have bool
	if err := tx.QueryRow(ctx, `select exists(select 1 from outpost where built_in)`).Scan(&have); err != nil {
		return fmt.Errorf("storage: read the built-in outpost: %w", err)
	}
	if have {
		return nil
	}
	var uid string
	if err := tx.QueryRow(ctx, `insert into users (kind) values ('machine') returning id`).Scan(&uid); err != nil {
		return fmt.Errorf("storage: create the built-in outpost user: %w", err)
	}
	if _, err := tx.Exec(ctx, `insert into outpost (user_id, name, description, built_in) values ($1, $2, 'The server collecting the endpoints no outpost holds', true)`, uid, BuiltinOutpostName); err != nil {
		return fmt.Errorf("storage: create the built-in outpost: %w", err)
	}
	return tx.Commit(ctx)
}

// BuiltinOutpostCredential mints a fresh credential for the built-in outpost
// and returns it: the outpost's name and a token that is also its bus
// password. It replaces any earlier one, so only the process that minted it
// connects. The token is held only as a hash and is never logged or audited.
// It exists for the server's own process: no route reaches it.
func (p *PG) BuiltinOutpostCredential(ctx context.Context) (name, token string, err error) {
	token, hash, _, err := auth.NewBearerToken()
	if err != nil {
		return "", "", fmt.Errorf("storage: mint the built-in outpost credential: %w", err)
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return "", "", fmt.Errorf("storage: begin the built-in outpost credential: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var uid string
	if err := tx.QueryRow(ctx, `select user_id from outpost where built_in for update`).Scan(&uid); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", "", errors.New("storage: the built-in outpost is not seeded")
		}
		return "", "", fmt.Errorf("storage: read the built-in outpost: %w", err)
	}
	if _, err := tx.Exec(ctx, `delete from credential where user_id = $1 and kind = 'bearer'`, uid); err != nil {
		return "", "", fmt.Errorf("storage: clear the built-in outpost credential: %w", err)
	}
	if _, err := tx.Exec(ctx, `insert into credential (user_id, kind, secret_hash, prefix) values ($1, 'bearer', $2, $3)`, uid, hash, BuiltinOutpostName); err != nil {
		return "", "", fmt.Errorf("storage: set the built-in outpost credential: %w", err)
	}
	if _, err := tx.Exec(ctx, `update outpost set enrolled_at = coalesce(enrolled_at, now()) where user_id = $1`, uid); err != nil {
		return "", "", fmt.Errorf("storage: stamp the built-in outpost: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return "", "", fmt.Errorf("storage: commit the built-in outpost credential: %w", err)
	}
	return BuiltinOutpostName, token, nil
}

// ServerCollectionEnabled reads the collection.server_enabled setting.
func (p *PG) ServerCollectionEnabled(ctx context.Context) (bool, error) {
	s, err := p.platformSettings(ctx, p.pool)
	if err != nil {
		return false, err
	}
	return s.Collection.ServerEnabled, nil
}

// ServerPrivateRangesAllowed reads the collection.server_private_ranges_allowed
// setting: whether the server may dial private addresses when it collects.
func (p *PG) ServerPrivateRangesAllowed(ctx context.Context) (bool, error) {
	s, err := p.platformSettings(ctx, p.pool)
	if err != nil {
		return false, err
	}
	return s.Collection.ServerPrivateRangesAllowed, nil
}

// ServerCollectorName is how a read names the server where it would name the
// built-in outpost: never the row's own name (#3513).
const ServerCollectorName = "the server"

// collectorNameSQL is the name a read shows for the outpost row alias: the
// outpost's name, or "the server" for the built-in one.
func collectorNameSQL(alias string) string {
	return "case when " + alias + ".built_in then '" + ServerCollectorName + "' else " + alias + ".name end"
}

// queuedCollectorName is the collector a command read names. The server is
// named for a command still queued only while server collection is on, since
// with it off nothing would take the command; a command the server already
// took keeps its name, which was true when it was delivered (#3513).
func (p *PG) queuedCollectorName(ctx context.Context, name string, delivered bool) (string, error) {
	if name != ServerCollectorName || delivered {
		return name, nil
	}
	on, err := p.ServerCollectionEnabled(ctx)
	if err != nil {
		return "", err
	}
	if !on {
		return "", nil
	}
	return name, nil
}

// collectorPhrase is a collector name as a noun phrase: "outpost edge-a", or
// "the server".
func collectorPhrase(name string) string {
	if name == ServerCollectorName {
		return name
	}
	return "outpost " + name
}

// The collectors an endpoint read names.
const (
	CollectedByOutpost = "outpost"
	CollectedByServer  = "server"
	CollectedByNone    = "none"
)

// ServerCollectionOffNote is why an unplaced endpoint is collected by no one
// while server collection is off.
const ServerCollectionOffNote = "Server collection is off (the collection setting server_enabled), so nothing collects this endpoint. Place it on an outpost, or turn server collection on."

// CollectorOf says who collects an endpoint and, when no one does, why. An
// endpoint on an outpost is that outpost's. One with no outpost, or pinned to
// the server, is the server's while server collection is on, and no one's
// while it is off. A push endpoint (a webhook) is received by the server
// whatever the setting, since it dials nothing. Pure: serverOn is the
// setting, read once by the caller.
func CollectorOf(e *Endpoint, serverOn bool) (kind, note string) {
	switch {
	case transport.IsPush(e.Transport):
		return CollectedByServer, ""
	case e.Outpost != nil:
		return CollectedByOutpost, ""
	case !serverOn:
		return CollectedByNone, ServerCollectionOffNote
	default:
		return CollectedByServer, ""
	}
}
