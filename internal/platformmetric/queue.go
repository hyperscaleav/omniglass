package platformmetric

import (
	"context"
	"math"
	"sync"
	"time"

	"github.com/hyperscaleav/omniglass/internal/capacity"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

// The queue reporter (#3281): the primitive every measured queue registers
// with, once. A queue is told by three running figures, work that arrived,
// the worker time it took and the workers that served it; the reporter takes
// their difference each report window and writes the arrival rate, the mean
// service time, the workers and the utilization (capacity.Utilization,
// arrival x service / workers) as the window's platform metrics under the
// queue's name. A new queue is one Register, not new metric code.

// QueueTally is one queue's running totals since its process started: items
// that arrived (finished service, for a queue counted where it completes),
// the worker time they took in all, and how many workers serve it now.
type QueueTally struct {
	Arrivals int64
	Service  time.Duration
	Workers  int
}

// QueueSource reads a queue's running totals.
type QueueSource func() QueueTally

// QueueReadingOf is the queue's window between prev and cur, over wall: its
// arrival rate, the mean service time of those arrivals and the workers at
// cur. A total that went backwards (a counter rebuilt) reads as no arrivals,
// and a window with none reports false: there is no service time to read.
func QueueReadingOf(q capacity.Queue, prev, cur QueueTally, wall time.Duration) (capacity.QueueReading, bool) {
	rd := capacity.QueueReading{Queue: q, Workers: cur.Workers}
	n := cur.Arrivals - prev.Arrivals
	if n <= 0 || wall <= 0 {
		return rd, false
	}
	rd.ArrivalPerSecond = float64(n) / wall.Seconds()
	rd.ServiceSeconds = max(cur.Service-prev.Service, 0).Seconds() / float64(n)
	return rd, true
}

// PoolTally is the database pool as a queue: a use of a connection is an
// arrival, the time it was held its service, and the pool's most
// connections its workers.
func PoolTally(s storage.PoolStat) QueueTally {
	return QueueTally{Arrivals: s.Releases, Service: s.Held, Workers: s.Max}
}

// Queues is the set of queues a process measures.
type Queues struct {
	mu   sync.Mutex
	regs []queueReg
}

type queueReg struct {
	queue capacity.Queue
	read  QueueSource
}

// NewQueues is an empty set.
func NewQueues() *Queues { return &Queues{} }

// Register adds a queue read from read. Its name is its instance on every
// figure.
func (q *Queues) Register(queue capacity.Queue, read QueueSource) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.regs = append(q.regs, queueReg{queue: queue, read: read})
}

// Sampler writes each registered queue's figures at a window's close, as
// the window since the sampler was made or last ran.
func (q *Queues) Sampler() Sampler { return q.SamplerAt(time.Now) }

// SamplerAt is Sampler on the clock now.
func (q *Queues) SamplerAt(now func() time.Time) Sampler {
	q.mu.Lock()
	regs := append([]queueReg(nil), q.regs...)
	q.mu.Unlock()
	prev := make([]QueueTally, len(regs))
	for i, r := range regs {
		prev[i] = r.read()
	}
	prevAt := now()
	return func(_ context.Context, rec *Recorder) {
		at := now()
		wall := at.Sub(prevAt)
		prevAt = at
		for i, r := range regs {
			cur := r.read()
			rd, served := QueueReadingOf(r.queue, prev[i], cur, wall)
			prev[i] = cur
			inst := string(r.queue)
			rec.Gauge(writerclass.QueueArrivalRate, inst, rd.ArrivalPerSecond)
			if served {
				rec.Gauge(writerclass.QueueServiceTime, inst, rd.ServiceSeconds*1000)
			}
			rec.Gauge(writerclass.QueueWorkers, inst, float64(rd.Workers))
			if u := rd.Utilization(); !math.IsInf(u, 0) {
				rec.Gauge(writerclass.QueueUtilization, inst, u)
			}
		}
	}
}
