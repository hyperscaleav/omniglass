package bus

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// fakeWakeStore records what a hub hands its pipeline.
type fakeWakeStore struct {
	mu       sync.Mutex
	received []storage.Wake
}

func (f *fakeWakeStore) SetWaker(storage.Waker)        {}
func (f *fakeWakeStore) HeldPartitions() ([]int, bool) { return nil, false }
func (f *fakeWakeStore) ReceiveWakes(ws []storage.Wake) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.received = append(f.received, ws...)
}

func wakeOf(key storage.OwnerKey, value any) storage.Wake {
	return storage.Wake{Lane: rules.LaneMetric, Component: "c1", Key: "room-temperature", TS: time.Unix(1700000000, 0).UTC(), Value: value, EvalKey: key}
}

func TestAWakeSurvivesTheWire(t *testing.T) {
	in := wakeOf(storage.SystemKey("s1"), 35.5)
	in.Prior = []storage.WakeSample{{TS: in.TS.Add(-time.Second), Value: 20.0}}
	b, fits, err := encodeWakes([]storage.Wake{in})
	if err != nil || !fits {
		t.Fatalf("encode: fits %v, err %v", fits, err)
	}
	out, err := decodeWakes(b)
	if err != nil || len(out) != 1 {
		t.Fatalf("decode: %v, %d wakes", err, len(out))
	}
	got := out[0]
	if got.Component != in.Component || got.Key != in.Key || got.Lane != in.Lane || !got.TS.Equal(in.TS) || got.Value != 35.5 {
		t.Errorf("decoded %+v, want %+v", got, in)
	}
	if len(got.Prior) != 1 || !got.Prior[0].TS.Equal(in.Prior[0].TS) || got.Prior[0].Value != 20.0 {
		t.Errorf("prior %+v, want %+v", got.Prior, in.Prior)
	}
}

func TestWakesGroupByTheirKeysPartition(t *testing.T) {
	a, b := storage.SystemKey("s1"), storage.LocationKey("l1")
	by, unkeyed := groupByPartition([]storage.Wake{wakeOf(a, 1.0), wakeOf(a, 2.0), wakeOf(b, 3.0), wakeOf(storage.OwnerKey{}, 4.0)})
	if len(unkeyed) != 1 {
		t.Errorf("%d unkeyed wakes, want 1", len(unkeyed))
	}
	if n := len(by[storage.PartitionOf(a)]); n < 2 {
		t.Errorf("partition of %v holds %d wakes, want at least its 2", a, n)
	}
	total := 0
	for p, ws := range by {
		if p < 0 || p >= storage.PartitionCount {
			t.Errorf("partition %d outside [0, %d)", p, storage.PartitionCount)
		}
		total += len(ws)
	}
	if total != 3 {
		t.Errorf("%d keyed wakes grouped, want 3", total)
	}
}

// A wake over the cap publishes nothing, so it needs no connection: it is
// counted and the due mark carries it.
func TestAWakeOverTheCapPublishesNothing(t *testing.T) {
	st := &fakeWakeStore{}
	h := newWakeHub(nil, st)
	big := wakeOf(storage.SystemKey("s1"), strings.Repeat("x", WakeMaxBytes))
	h.Wake(context.Background(), []storage.Wake{big})
	if c := h.counts(); c.OverCap != 1 || c.Published != 0 || c.Failed != 0 {
		t.Errorf("counts %+v, want one over-cap wake and nothing published", c)
	}
	if len(st.received) != 0 {
		t.Errorf("the pipeline received %d wakes of an over-cap publish", len(st.received))
	}
}

// A partition the node holds goes to its own pipeline, not the bus.
func TestAHeldPartitionIsDeliveredInProcess(t *testing.T) {
	st := &fakeWakeStore{}
	h := newWakeHub(nil, st)
	k := storage.SystemKey("s1")
	h.held[storage.PartitionOf(k)] = true
	h.Wake(context.Background(), []storage.Wake{wakeOf(k, 1.0)})
	if len(st.received) != 1 {
		t.Fatalf("the pipeline received %d wakes, want 1", len(st.received))
	}
	if c := h.counts(); c.Published != 0 {
		t.Errorf("published %d wakes of a held partition", c.Published)
	}
}

func TestAWakeWithNoEvaluationKeyCountsAsAFailure(t *testing.T) {
	h := newWakeHub(nil, &fakeWakeStore{})
	h.Wake(context.Background(), []storage.Wake{wakeOf(storage.OwnerKey{}, 1.0)})
	if c := h.counts(); c.Failed != 1 || c.Published != 1 {
		t.Errorf("counts %+v, want one failed publish", c)
	}
}

func TestWakeDeltasAreTheWindowsOwn(t *testing.T) {
	d := wakeDeltas(WakeCounts{Published: 5, Failed: 2, Received: 9}, WakeCounts{Published: 8, Failed: 1, OverCap: 1, Received: 9})
	if d != (WakeCounts{Published: 3, OverCap: 1}) {
		t.Errorf("deltas %+v", d)
	}
}
