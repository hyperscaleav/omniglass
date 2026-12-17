package querycost

import (
	"context"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

// ours names this package's own statements, so a report leaves them out. It is
// an alias and not a comment, which Postgres drops when it records a statement.
const ours = "querycost_watcher"

// locksRows is a statement that leaves rows or a name locked until its
// transaction ends.
var locksRows = regexp.MustCompile(`(?is)\bfor\s+(no\s+key\s+)?update\b|\bfor\s+(key\s+)?share\b|\bupdate\s+\S+.*\bset\b|\bdelete\s+from\b|pg_advisory_xact_lock`)

// lockTracer measures what each transaction of a path locks: how long it held
// rows or names, from its first statement that takes any to its end, and how
// many table and advisory locks it held at its end. Those share one table of a
// fixed size, and a transaction keeps them until it ends, so the count just
// before the end is the most it held. It is asked on a connection of its own.
type lockTracer struct {
	mu    sync.Mutex
	ask   *pgx.Conn
	since map[*pgx.Conn]time.Time
	locks int           // the most one transaction held
	held  time.Duration // the longest one held its rows
	spent time.Duration // asking, which is not the path's own time
	err   error
}

func newLockTracer(ask *pgx.Conn) *lockTracer {
	return &lockTracer{ask: ask, since: map[*pgx.Conn]time.Time{}}
}

// reset forgets what Setup did.
func (l *lockTracer) reset() {
	l.mu.Lock()
	defer l.mu.Unlock()
	clear(l.since)
	l.locks, l.held, l.spent = 0, 0, 0
}

func (l *lockTracer) totals() (locks int, held, spent time.Duration, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.locks, l.held, l.spent, l.err
}

func (l *lockTracer) TraceQueryStart(ctx context.Context, conn *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	if conn.PgConn().TxStatus() != 'T' {
		return ctx
	}
	sql := strings.ToLower(strings.TrimSpace(d.SQL))
	l.mu.Lock()
	defer l.mu.Unlock()
	if !strings.HasPrefix(sql, "commit") && (!strings.HasPrefix(sql, "rollback") || strings.HasPrefix(sql, "rollback to")) {
		if _, held := l.since[conn]; !held && locksRows.MatchString(sql) {
			l.since[conn] = time.Now()
		}
		return ctx
	}
	at := time.Now()
	if since, held := l.since[conn]; held {
		l.held = max(l.held, at.Sub(since))
		delete(l.since, conn)
	}
	var n int
	if err := l.ask.QueryRow(context.WithoutCancel(ctx), `select count(*)::int from pg_locks `+ours+` where pid = $1 and granted`, conn.PgConn().PID()).Scan(&n); err != nil {
		l.err = err
	}
	l.locks = max(l.locks, n)
	l.spent += time.Since(at)
	return ctx
}

func (l *lockTracer) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}
