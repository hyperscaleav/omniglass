package bus

import (
	"context"
	"log/slog"
	"sync/atomic"
	"time"
)

// The landing pool's account of itself (#1517, #3300). Each batch a server
// lands holds a landing slot for as long as its landing runs, so the fraction
// of wall time the slots are held, over the slot count, is the pool's
// utilisation, and the mean time a batch holds a slot is its service time.
// Both come from a tally kept on every batch, whatever the outcome (landed,
// refused or failed): the slot was held either way. The server has no metrics
// endpoint, so the tally is logged as a running total every laneLogEvery, in
// the line the scale lab's harness reads (internal/labfootprint, the consumer
// lane busy row), and read in process by LaneTally.

// laneLogEvery is how often the running tally is logged, when it moved.
var laneLogEvery = 30 * time.Second

// poolLane names the landing pool in the lane log line.
const poolLane = "pool"

// laneTally is a running total: batches handled and the nanoseconds a
// landing held a slot for them.
type laneTally struct {
	batches atomic.Int64
	busy    atomic.Int64
}

// observe records one handled batch that held a slot for d.
func (t *laneTally) observe(d time.Duration) {
	t.batches.Add(1)
	t.busy.Add(int64(d))
}

func (t *laneTally) read() LaneTally {
	return LaneTally{Batches: t.batches.Load(), Busy: time.Duration(t.busy.Load())}
}

// LaneTally is the landing pool's running total since the server started: the
// batches landed and the slot time they held. The server has no metrics
// endpoint, so this and the periodic "ingest lane" log line are what a later
// one reads.
type LaneTally struct {
	Batches int64
	Busy    time.Duration
}

// LaneTally reads the landing pool's running total.
func (s *Server) LaneTally() LaneTally { return s.landBusy.read() }

// startLaneLog logs the pool's running tally every laneLogEvery, only while
// its count moves, so an idle pool stays quiet. The totals are cumulative: a
// reader takes the difference between two lines, which is why the line carries
// milliseconds of busy time rather than a fraction. The pool is one lane to
// the lab's read: its busy time is the slots' summed time over the slot count,
// so 1 is every slot busy for the whole span.
func (s *Server) startLaneLog() {
	ctx, cancel := context.WithCancel(context.Background())
	s.stopLaneLog = cancel
	s.sweepDone.Add(1)
	go func() {
		defer s.sweepDone.Done()
		t := time.NewTicker(laneLogEvery)
		defer t.Stop()
		var logged int64
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if pool := s.landBusy.read(); pool.Batches != logged {
					logged = pool.Batches
					slog.Info("ingest lane", "facility", "ingest", "partition", poolLane,
						"batches", pool.Batches, "busy_ms", (pool.Busy / time.Duration(max(s.IngestSlots(), 1))).Milliseconds())
				}
			}
		}
	}()
}
