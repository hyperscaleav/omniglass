package evalbench

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// What the database was doing in a step's measured window (#3454): the
// gateway pool's waits, what the database's sessions waited on, and the WAL
// written. A sampler on a connection of its own reads the first and the last
// at the window's start and end and the sessions every activityEvery.

const activityEvery = 100 * time.Millisecond

// PoolFigures are the gateway pools' acquires over the window, summed over
// the replicas (each has a pool of its own).
type PoolFigures struct {
	// Acquires are the connections taken; Waited the acquires that found the
	// pool empty and had to wait for one.
	Acquires int64 `json:"acquires"`
	Waited   int64 `json:"waited_acquires"`
	// AcquireMs is the time every acquire took together and MeanAcquireMs the
	// mean for one; WaitMs is the time the ones that waited took together and
	// MeanWaitMs the mean for one of them.
	AcquireMs     float64 `json:"acquire_ms"`
	MeanAcquireMs float64 `json:"mean_acquire_ms"`
	WaitMs        float64 `json:"wait_ms"`
	MeanWaitMs    float64 `json:"mean_wait_ms"`
	// MaxConns is the most connections the pools open; MeanAcquired and
	// MaxAcquired are the connections in use, read with the sessions.
	MaxConns     int     `json:"max_conns"`
	MeanAcquired float64 `json:"mean_acquired_conns"`
	MaxAcquired  int     `json:"max_acquired_conns"`
}

// poolFigures are the pools' figures from their stats at the window's start
// and end.
func poolFigures(from, to []storage.PoolStat) *PoolFigures {
	f := &PoolFigures{}
	var acq, wait time.Duration
	for i := range to {
		d := to[i]
		if i < len(from) {
			d.AcquireCount -= from[i].AcquireCount
			d.EmptyAcquireCount -= from[i].EmptyAcquireCount
			d.EmptyAcquireWait -= from[i].EmptyAcquireWait
			d.AcquireDuration -= from[i].AcquireDuration
		}
		f.Acquires += d.AcquireCount
		f.Waited += d.EmptyAcquireCount
		acq += d.AcquireDuration
		wait += d.EmptyAcquireWait
		f.MaxConns += to[i].Max
	}
	f.AcquireMs, f.WaitMs = millis(acq), millis(wait)
	if f.Acquires > 0 {
		f.MeanAcquireMs = round4(float64(acq) / float64(time.Millisecond) / float64(f.Acquires))
	}
	if f.Waited > 0 {
		f.MeanWaitMs = round4(float64(wait) / float64(time.Millisecond) / float64(f.Waited))
	}
	return f
}

// WaitShare is the share of the active sessions' samples that waited on one
// event.
type WaitShare struct {
	// Event is "Type:Event" as Postgres names it, or "on_cpu" for an active
	// session that waited on nothing.
	Event   string  `json:"event"`
	Samples int     `json:"samples"`
	Share   float64 `json:"share"`
}

// WALFigures are the WAL the database wrote over the window (pg_stat_wal),
// the whole database's, not one phase's. Syncs and SyncMs are left out where
// the server does not keep them (SyncMs also needs track_wal_io_timing).
type WALFigures struct {
	Records int64    `json:"records"`
	Bytes   int64    `json:"bytes"`
	Syncs   *int64   `json:"syncs,omitempty"`
	SyncMs  *float64 `json:"sync_ms,omitempty"`
}

// DBWaits is what the run's database's sessions were doing, sampled over the
// window.
type DBWaits struct {
	// Samples are the reads the sampler made, BackendSamples the sessions
	// seen in them together and ActiveSamples the ones running a statement.
	Samples        int `json:"samples"`
	BackendSamples int `json:"backend_samples"`
	ActiveSamples  int `json:"active_samples"`
	// ByState counts the sessions seen by their state.
	ByState map[string]int `json:"by_state"`
	// Waits are the ten events the active sessions waited on most, with
	// their share of the active samples.
	Waits []WaitShare `json:"waits"`
	WAL   *WALFigures `json:"wal,omitempty"`
}

// activityRow is one session in one read of pg_stat_activity.
type activityRow struct{ state, waitType, waitEvent string }

// waitTally counts what the sampler read.
type waitTally struct {
	samples, backends, active int
	byState                   map[string]int
	byEvent                   map[string]int
}

// add counts one read's sessions.
func (w *waitTally) add(rows []activityRow) {
	if w.byState == nil {
		w.byState, w.byEvent = map[string]int{}, map[string]int{}
	}
	w.samples++
	for _, r := range rows {
		w.backends++
		w.byState[r.state]++
		if r.state != "active" {
			continue
		}
		w.active++
		ev := "on_cpu"
		if r.waitType != "" || r.waitEvent != "" {
			ev = r.waitType + ":" + r.waitEvent
		}
		w.byEvent[ev]++
	}
}

// figures are the tally as a report, the ten most waited-on events.
func (w *waitTally) figures() DBWaits {
	out := DBWaits{Samples: w.samples, BackendSamples: w.backends, ActiveSamples: w.active, ByState: map[string]int{}, Waits: []WaitShare{}}
	for k, v := range w.byState {
		out.ByState[k] = v
	}
	for ev, n := range w.byEvent {
		out.Waits = append(out.Waits, WaitShare{Event: ev, Samples: n, Share: round4(float64(n) / float64(w.active))})
	}
	slices.SortFunc(out.Waits, func(a, b WaitShare) int {
		if a.Samples != b.Samples {
			return b.Samples - a.Samples
		}
		return strings.Compare(a.Event, b.Event)
	})
	if len(out.Waits) > 10 {
		out.Waits = out.Waits[:10]
	}
	return out
}

// walDelta is the WAL written between two reads of pg_stat_wal.
func walDelta(from, to map[string]float64) *WALFigures {
	f := &WALFigures{Records: int64(to["wal_records"] - from["wal_records"]), Bytes: int64(to["wal_bytes"] - from["wal_bytes"])}
	if _, ok := to["wal_sync"]; ok {
		v := int64(to["wal_sync"] - from["wal_sync"])
		f.Syncs = &v
	}
	if _, ok := to["wal_sync_time"]; ok {
		v := round2(to["wal_sync_time"] - from["wal_sync_time"])
		f.SyncMs = &v
	}
	return f
}

// readWAL reads pg_stat_wal's columns as numbers, whichever the server has
// (the sync columns moved to pg_stat_io in Postgres 18).
func readWAL(ctx context.Context, conn *pgx.Conn) (map[string]float64, error) {
	var raw []byte
	if err := conn.QueryRow(ctx, `select to_jsonb(w) from pg_stat_wal w`).Scan(&raw); err != nil {
		return nil, err
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	out := map[string]float64{}
	for k, v := range m {
		if n, ok := v.(float64); ok {
			out[k] = n
		}
	}
	return out, nil
}

// windowMeter reads the database over a step's measured window.
type windowMeter struct {
	dsn  string
	gws  []*storage.PG
	mu   sync.Mutex
	run  *windowRun
	last struct {
		pool  *PoolFigures
		waits *DBWaits
	}
}

// windowRun is one window's sampler.
type windowRun struct {
	conn     *pgx.Conn
	cancel   context.CancelFunc
	done     chan struct{}
	poolFrom []storage.PoolStat
	walFrom  map[string]float64
	tally    waitTally
	acquired []int
}

func newWindowMeter(dsn string, reps []replica) *windowMeter {
	m := &windowMeter{dsn: dsn}
	for _, r := range reps {
		m.gws = append(m.gws, r.gw)
	}
	return m
}

func (m *windowMeter) poolStats() []storage.PoolStat {
	out := make([]storage.PoolStat, len(m.gws))
	for i, g := range m.gws {
		out[i] = g.PoolStat()
	}
	return out
}

// begin starts a window now, dropping one already running (the warm-up's).
func (m *windowMeter) begin(ctx context.Context) {
	m.abandon()
	conn, err := pgx.Connect(ctx, m.dsn)
	if err != nil {
		return
	}
	r := &windowRun{conn: conn, done: make(chan struct{})}
	r.poolFrom = m.poolStats()
	r.walFrom, _ = readWAL(ctx, conn)
	sctx, cancel := context.WithCancel(ctx)
	r.cancel = cancel
	m.mu.Lock()
	m.run = r
	m.mu.Unlock()
	go func() {
		defer close(r.done)
		t := time.NewTicker(activityEvery)
		defer t.Stop()
		for {
			select {
			case <-sctx.Done():
				return
			case <-t.C:
			}
			rows, err := sampleActivity(sctx, conn)
			if err != nil {
				continue
			}
			r.tally.add(rows)
			n := 0
			for _, s := range m.poolStats() {
				n += s.Acquired
			}
			r.acquired = append(r.acquired, n)
		}
	}()
}

// sampleActivity reads the sessions of the run's database, the sampler's own
// left out.
func sampleActivity(ctx context.Context, conn *pgx.Conn) ([]activityRow, error) {
	rows, err := conn.Query(ctx, `select coalesce(state, ''), coalesce(wait_event_type, ''), coalesce(wait_event, '')
		from pg_stat_activity
		where datname = current_database() and pid <> pg_backend_pid() and backend_type = 'client backend'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []activityRow
	for rows.Next() {
		var r activityRow
		if err := rows.Scan(&r.state, &r.waitType, &r.waitEvent); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// abandon stops a running window and drops what it read.
func (m *windowMeter) abandon() {
	if m == nil {
		return
	}
	m.mu.Lock()
	r := m.run
	m.run = nil
	m.mu.Unlock()
	if r == nil {
		return
	}
	r.cancel()
	<-r.done
	_ = r.conn.Close(context.Background())
}

// end stops the window now and returns what it read; both are nil when no
// window ran.
func (m *windowMeter) end() (*PoolFigures, *DBWaits) {
	if m == nil {
		return nil, nil
	}
	m.mu.Lock()
	r := m.run
	m.run = nil
	m.mu.Unlock()
	if r == nil {
		return nil, nil
	}
	r.cancel()
	<-r.done
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	defer func() { _ = r.conn.Close(ctx) }()
	pool := poolFigures(r.poolFrom, m.poolStats())
	if len(r.acquired) > 0 {
		sum := 0
		for _, n := range r.acquired {
			sum += n
			pool.MaxAcquired = max(pool.MaxAcquired, n)
		}
		pool.MeanAcquired = round2(float64(sum) / float64(len(r.acquired)))
	}
	waits := r.tally.figures()
	if to, err := readWAL(ctx, r.conn); err == nil && r.walFrom != nil {
		waits.WAL = walDelta(r.walFrom, to)
	}
	return pool, &waits
}
