package storage

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// heldTally is how long the pool's connections are held (#3281): pgx's own
// stats count acquires and the time spent waiting for one, never how long a
// caller keeps it, which is the pool's service time. A hook stamps a
// connection as it leaves the pool and another reads the stamp as it
// returns; the totals are two atomics, so the hot path pays one map store
// and one load.
type heldTally struct {
	out      sync.Map // *pgx.Conn -> time.Time it was handed out
	releases atomic.Int64
	nanos    atomic.Int64
}

// install adds the stamping hooks to cfg, after any it already carries.
func (h *heldTally) install(cfg *pgxpool.Config) {
	before, after, closing := cfg.BeforeAcquire, cfg.AfterRelease, cfg.BeforeClose
	cfg.BeforeAcquire = func(ctx context.Context, c *pgx.Conn) bool {
		if before != nil && !before(ctx, c) {
			return false
		}
		h.out.Store(c, time.Now())
		return true
	}
	cfg.AfterRelease = func(c *pgx.Conn) bool {
		h.release(c)
		return after == nil || after(c)
	}
	cfg.BeforeClose = func(c *pgx.Conn) {
		h.out.Delete(c)
		if closing != nil {
			closing(c)
		}
	}
}

// release books one connection's hold, if it was stamped.
func (h *heldTally) release(c *pgx.Conn) {
	if v, ok := h.out.LoadAndDelete(c); ok {
		h.releases.Add(1)
		h.nanos.Add(int64(time.Since(v.(time.Time))))
	}
}
