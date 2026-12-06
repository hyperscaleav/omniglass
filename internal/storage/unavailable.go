package storage

import (
	"context"
	"errors"
	"io"
	"net"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
)

// DatabaseUnavailable reports whether a landing failed because the database
// could not be reached or would not take work, as opposed to failing while it
// answered (a constraint or data error). A batch stopped by an unavailable
// database is answered busy, which never counts toward the abandon bound
// (maxRequestAttempts), so an outage of any length loses nothing the spool
// holds. Pure.
func DatabaseUnavailable(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) ||
		errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return true
	}
	var conn *pgconn.ConnectError
	if errors.As(err, &conn) {
		return true
	}
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		switch {
		case strings.HasPrefix(pg.Code, "08"): // connection exception
			return true
		case pg.Code == "57P01", pg.Code == "57P02", pg.Code == "57P03": // shutdown, crash, starting up or in recovery
			return true
		case pg.Code == "25006": // read-only transaction: a failover in progress
			return true
		case strings.HasPrefix(pg.Code, "53"): // insufficient resources: disk full, out of memory, too many connections
			return true
		case strings.HasPrefix(pg.Code, "28"): // invalid authorization: a rotated password, an operator's fix away
			return true
		case pg.Code == "3D000": // database does not exist: not yet restored or created
			return true
		}
		return false
	}
	return strings.Contains(err.Error(), "closed pool")
}
