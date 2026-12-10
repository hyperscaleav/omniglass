package storage

import (
	"context"
	"strings"

	"github.com/hyperscaleav/omniglass/internal/delivery"
	"github.com/hyperscaleav/omniglass/internal/transport"
)

// Server collection (#3513). The server collects the endpoints no outpost
// holds. It does it by running the outpost engine in its own process. The
// server is not an outpost row: a blank outpost already means "the server
// received this" for webhook data (a NULL collector on the sample series), and
// server collection means the same. An endpoint with outpost_id null (and not
// a push transport) is the server's while collection.server_enabled is on, and
// an endpoint can be pinned to it (endpoint.pinned_to_server).
//
// The engine still needs a name for its bus subjects. ServerToken is that
// name, a constant and no row. Every place that turns an outpost name into an
// outpost id goes through collectedBySQL, which reads the token as "the
// endpoints whose outpost_id is null", so the rule lives here and in
// CollectorOf and nowhere else.

// ServerToken is the name the server's own collection engine uses on the bus,
// in the subjects an outpost's name fills. It begins with an underscore,
// which the name rule refuses an operator, so no outpost can ever hold it. It
// is a routing token, never a row.
const ServerToken = delivery.ServerCollector

// IsServerToken reports whether name is the server's routing token.
func IsServerToken(name string) bool { return name == ServerToken }

// pushTransportsSQL lists the push transports (a webhook), which the server
// hosts and no engine dials: an endpoint on one is never collected by the
// engine.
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

// serverCollectsSQL is the condition that the server's engine would collect
// the endpoint: no outpost, and not a push endpoint. Whether server
// collection is on is the setting, checked where the worklist is built.
func serverCollectsSQL(outpostCol, transportCol string) string {
	return "(" + outpostCol + " is null and " + transportCol + " not in (" + pushTransportsSQL + "))"
}

// collectedBySQL is the condition that the endpoint is collected by the
// collector nameExpr names (a SQL text scalar: an outpost's name, or the
// server token). The equality arm lets the index on endpoint.outpost_id
// serve; the other arm applies only to the server token.
func collectedBySQL(outpostCol, transportCol, nameExpr string) string {
	return "(" + outpostCol + " = (select user_id from outpost where name = " + nameExpr + ") or (" +
		nameExpr + " = '" + ServerToken + "' and " + serverCollectsSQL(outpostCol, transportCol) + "))"
}

// sameCollectorSQL is the condition that endpoints a and b (table aliases) are
// collected by the same collector: the same outpost, or both by the server.
func sameCollectorSQL(a, b string) string {
	return "(" + a + ".outpost_id = " + b + ".outpost_id or (" + serverCollectsSQL(a+".outpost_id", a+".transport") + " and " + serverCollectsSQL(b+".outpost_id", b+".transport") + "))"
}

// collectedByIDSQL is collectedBySQL for a collector named by its outpost id as
// text, where the empty string is the server (the way a sample's collector is
// carried).
func collectedByIDSQL(outpostCol, transportCol, idExpr string) string {
	return "(" + outpostCol + "::text = " + idExpr + " or (" + idExpr + " = '' and " + serverCollectsSQL(outpostCol, transportCol) + "))"
}

// collectorTokenSQL is the routing name of whoever collects an endpoint: its
// outpost's name, the server token when it has none and is not a push
// endpoint, null for a push endpoint.
func collectorTokenSQL(outpostCol, transportCol string) string {
	return "coalesce((select n.name from outpost n where n.user_id = " + outpostCol + "), case when " + serverCollectsSQL(outpostCol, transportCol) + " then '" + ServerToken + "' end)"
}

// collectorNameSQL is the name a read shows for whoever collects an endpoint:
// its outpost's name, or "the server" when it has none and is not a push
// endpoint. Null for a push endpoint.
func collectorNameSQL(outpostCol, transportCol string) string {
	return "coalesce((select n.name from outpost n where n.user_id = " + outpostCol + "), case when " + serverCollectsSQL(outpostCol, transportCol) + " then '" + ServerCollectorName + "' end)"
}

// announceTargetsSQL wraps a query that selects (outpost_id, transport) pairs
// as the names a worklist change announces: each pair's outpost, and the
// server token for a pair the server collects.
func announceTargetsSQL(pairs string) string {
	return `with e(outpost_id, transport) as (` + pairs + `)
		select pg_notify($1, n.name) from outpost n where n.user_id in (select outpost_id from e)
		union all
		select pg_notify($1, '` + ServerToken + `') where exists (select 1 from e where ` + serverCollectsSQL("outpost_id", "transport") + `)`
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

// ServerCollectorName is how a read names the server where it would name an
// outpost.
const ServerCollectorName = "the server"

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

// receiptOutpost is the publisher a batch's receipt records: the outpost's
// name, the server token for the server's own collection engine, and none for
// the push lane. The two server publishers keep apart in the receipt, so the
// delivery read never takes the engine's boot and the push lane's for two boots
// of one publisher. The column is text with no key to an outpost row.
func receiptOutpost(name string) *string {
	if name == "" {
		return nil
	}
	return &name
}

// serverComponentID is the platform component the server's own collection
// reports its figures on: this server's, once it has booted. Empty before
// that, when the figures have nowhere to land.
func (p *PG) serverComponentID() string {
	if id := p.serverComponent.Load(); id != nil {
		return *id
	}
	return ""
}

// serverComponentIDFor is serverComponentID when collector is the server
// token, and empty for an outpost, which has a component of its own.
func (p *PG) serverComponentIDFor(collector string) string {
	if !IsServerToken(collector) {
		return ""
	}
	return p.serverComponentID()
}
