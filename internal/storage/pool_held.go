package storage

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/multitracer"
	"github.com/jackc/pgx/v5/pgxpool"
)

// heldTally is how long the pool's connections are held (#3281): pgx's own
// stats count acquires and the time spent waiting for one, never how long a
// caller keeps it, which is the pool's service time. A hook stamps a
// connection as it leaves the pool and the release tracer reads the stamp as
// it comes back; the totals are two atomics, so the hot path pays one map
// store and one load.
//
// The end of a hold is a tracer, never pgx's AfterRelease hook. With that hook
// set, pgx hands the connection back on a new goroutine, so the next query can
// ask before it is back and the pool opens one more (#4109).
type heldTally struct {
	out      sync.Map // *pgx.Conn -> time.Time it was handed out
	releases atomic.Int64
	nanos    atomic.Int64
}

// install adds the stamping hook and the release tracer to cfg, beside the
// hooks and tracers it already carries. A hijacked connection never comes
// back, so it is never booked.
func (h *heldTally) install(cfg *pgxpool.Config) {
	before := cfg.BeforeAcquire
	cfg.BeforeAcquire = func(ctx context.Context, c *pgx.Conn) bool {
		if before != nil && !before(ctx, c) {
			return false
		}
		h.out.Store(c, time.Now())
		return true
	}
	// pgx finds pool tracers on the connection's one tracer, so the tally
	// joins the list there. tracerOf looks only one level into that list.
	tracers, ok := cfg.ConnConfig.Tracer.(*multitracer.Tracer)
	if !ok {
		tracers = multitracer.New()
		if cfg.ConnConfig.Tracer != nil {
			tracers = multitracer.New(cfg.ConnConfig.Tracer)
		}
		cfg.ConnConfig.Tracer = tracers
	}
	tracers.PoolReleaseTracers = append(tracers.PoolReleaseTracers, h)
}

// TraceRelease books one connection's hold, if it was stamped. pgx calls it on
// the caller, before it decides what to do with the connection, so it repeats
// pgx's own test: a connection that is closed, busy or still in a transaction
// is thrown away and does not count. One past its lifetime is thrown away too,
// which the tracer cannot see; its last hold was real, and counts.
func (h *heldTally) TraceRelease(_ *pgxpool.Pool, data pgxpool.TraceReleaseData) {
	c := data.Conn
	v, ok := h.out.LoadAndDelete(c)
	if !ok || c.IsClosed() || c.PgConn().IsBusy() || c.PgConn().TxStatus() != 'I' {
		return
	}
	h.releases.Add(1)
	h.nanos.Add(int64(time.Since(v.(time.Time))))
}
