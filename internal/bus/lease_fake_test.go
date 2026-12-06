package bus

import (
	"context"
	"sync"
	"time"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// memLeases is the lease table in memory, for the tests whose store is a fake:
// the same rules as the SQL (take when free, released or expired; renew only as
// the holder under its epoch; release keeps the epoch), judged by one clock.
type memLeases struct {
	mu sync.Mutex
	by map[string]*memLease
}

type memLease struct {
	holder  string
	epoch   int64
	expires time.Time
	ranAt   time.Time
	nextAt  time.Time
}

// fakeLeases is shared by every fake store in the package; each server names
// itself with a fresh random holder, and a clean shutdown releases its leases.
var fakeLeases = &memLeases{by: map[string]*memLease{}}

func (m *memLeases) take(name, holder string, lease, every time.Duration) (int64, time.Time, time.Duration, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	l := m.by[name]
	if l == nil {
		l = &memLease{}
		m.by[name] = l
	} else if l.holder != "" && l.holder != holder && !l.expires.Before(now) {
		return 0, time.Time{}, 0, false
	}
	l.holder, l.epoch, l.expires = holder, l.epoch+1, now.Add(lease)
	if l.ranAt.After(now) {
		l.ranAt = now
	}
	if limit := now.Add(every); l.nextAt.After(limit) {
		l.nextAt = limit
	}
	var in time.Duration
	if !l.nextAt.IsZero() {
		in = l.nextAt.Sub(now)
	}
	return l.epoch, l.ranAt, in, true
}

func (m *memLeases) renew(name, holder string, epoch int64, lease time.Duration, finished *time.Duration) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	l := m.by[name]
	if l == nil || l.holder != holder || l.epoch != epoch {
		return false
	}
	now := time.Now()
	l.expires = now.Add(lease)
	if finished != nil {
		l.ranAt, l.nextAt = now, now.Add(*finished)
	}
	return true
}

func (m *memLeases) release(name, holder string, epoch int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if l := m.by[name]; l != nil && l.holder == holder && l.epoch == epoch {
		// A fake forgets the lease, so the next test's server starts its job
		// as new rather than inheriting this one's schedule.
		delete(m.by, name)
	}
}

func (m *memLeases) read(name string) (storage.Lease, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	l := m.by[name]
	if l == nil {
		return storage.Lease{}, false
	}
	return storage.Lease{Holder: l.holder, Epoch: l.epoch, ExpiresIn: time.Until(l.expires)}, true
}

func (f fakeStore) TakeLease(_ context.Context, name, holder string, lease, every time.Duration) (int64, time.Time, time.Duration, bool, error) {
	e, ran, in, ok := fakeLeases.take(name, holder, lease, every)
	return e, ran, in, ok, nil
}

func (f fakeStore) RenewLease(_ context.Context, name, holder string, epoch int64, lease time.Duration, finished *time.Duration) (bool, error) {
	return fakeLeases.renew(name, holder, epoch, lease, finished), nil
}

func (f fakeStore) ReleaseLease(_ context.Context, name, holder string, epoch int64) error {
	fakeLeases.release(name, holder, epoch)
	return nil
}

func (f fakeStore) ReadLease(_ context.Context, name string) (storage.Lease, bool, error) {
	l, ok := fakeLeases.read(name)
	return l, ok, nil
}
