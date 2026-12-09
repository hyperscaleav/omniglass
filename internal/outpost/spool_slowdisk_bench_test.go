package outpost

import (
	"errors"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/collection"
)

// sleepyStore is a disk that takes a fixed time to keep each batch.
type sleepyStore struct{ d time.Duration }

func (s sleepyStore) put(b *spooledBatch) error {
	time.Sleep(s.d)
	b.size, b.data, b.onDisk = len(b.data), nil, true
	return nil
}
func (sleepyStore) load(spooledBatch) ([]byte, error)        { return nil, errors.New("not kept") }
func (sleepyStore) remove(spooledBatch)                      {}
func (sleepyStore) setAsideBatch(spooledBatch, error) string { return "" }
func (sleepyStore) close()                                   {}

// BenchmarkSpoolSendSlowDisk sends batches from many goroutines at once, with
// a disk that takes 2 ms to keep each one and the server away (#3441).
func BenchmarkSpoolSendSlowDisk(b *testing.B) {
	pub := &stubPublisher{down: true}
	s := newTelemetrySpool(collection.TelemetrySubject("edge-1"), "edge-1", pub.publish)
	s.useStore(sleepyStore{d: 2 * time.Millisecond}, nil)
	s.mu.Lock()
	s.held = true
	s.maxBatches = 1 << 30
	s.maxBytes = 1 << 40
	s.mu.Unlock()
	b.SetParallelism(8)
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if err := s.send(selfLog("bench")); err != nil {
				b.Error(err)
			}
		}
	})
}
