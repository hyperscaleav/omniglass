package bus

import (
	"context"
	"encoding/json"
	"log/slog"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nats-io/nats.go"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

// The cross-server wake (#3249). In plain words: every component and system
// has an evaluation key, the keys are split into 64 groups called partitions,
// and the one server that evaluates a partition's rules is its holder (the
// glossary defines all three). A wake is a short message that tells that
// server "new samples landed for you, check them now".
//
// A landing that wrote due marks hands the
// samples it carried, after its commit, to the node that holds their
// evaluation key's partition, so the holder evaluates them at once instead of at
// its backstop's next read of the marks. The wake is a core NATS publish, fire
// and forget: nothing waits for a reply, a publish that fails is counted and
// logged and never fails the landing, and a wake lost anywhere costs latency,
// never an evaluation, because the due mark the landing wrote is the safety
// net the holder's backstop reads.
//
// The subject is per partition, WakeSubjectPrefix plus the partition number,
// and exactly one node subscribes to it: the holder of that partition, with no
// queue group. A node that lands a sample for a partition it holds hands it to
// its own pipeline directly and publishes nothing.

// WakeSubjectPrefix starts every wake subject; the partition number follows.
const WakeSubjectPrefix = "eval.wake."

// WakeMaxBytes caps one wake's payload. A partition's wakes from one landing
// that encode larger publish nothing, and the due marks carry them.
const WakeMaxBytes = 64 << 10

// wakeReconcileEvery is how often a node reads the partitions it holds and
// subscribes or unsubscribes to match, until the placement leader (#3269)
// tells it of a change.
const wakeReconcileEvery = time.Second

// WakeSubject is the subject the holder of a partition subscribes to.
func WakeSubject(partition int) string { return WakeSubjectPrefix + strconv.Itoa(partition) }

// wakeStore is a store whose landings wake an evaluator (storage.PG).
type wakeStore interface {
	SetWaker(storage.Waker)
	ReceiveWakes([]storage.Wake)
	HeldPartitions() (parts []int, all bool)
}

// WakeCounts is the running totals of the wake path, in wakes.
type WakeCounts struct {
	// Published is the wakes handed to NATS (or that failed to be), Failed
	// those of them it refused, OverCap the wakes too large to publish at all
	// (never handed over), and Received the wakes this node's subscriptions
	// delivered to its pipeline.
	Published, Failed, OverCap, Received int64
}

// wireWake is a wake as it crosses the bus.
type wireWake struct {
	Lane      rules.Lane   `json:"l"`
	Component string       `json:"c"`
	Key       string       `json:"k"`
	Instance  string       `json:"i,omitempty"`
	Source    string       `json:"s,omitempty"`
	TS        time.Time    `json:"t"`
	Value     wireValue    `json:"v"`
	Prior     []wireSample `json:"p,omitempty"`
	Unparked  bool         `json:"u,omitempty"`
}

type wireSample struct {
	TS    time.Time `json:"t"`
	Value wireValue `json:"v"`
}

// wireValue is a sample's value with its Go type and its canonical text, so
// the holder evaluates and fingerprints exactly the value the landing carried
// and Postgres stores: a metric's float64 (shortest text that parses back to
// the same bits, NaN and the infinities included), a property's string, and
// the integer, boolean and JSON values a caller may carry. A JSON number
// would turn an integer into a float64.
type wireValue struct {
	T string `json:"t"`
	X string `json:"x"`
}

func toWireValue(v any) wireValue {
	switch x := v.(type) {
	case nil:
		return wireValue{T: "n"}
	case float64:
		return wireValue{"f", strconv.FormatFloat(x, 'g', -1, 64)}
	case string:
		return wireValue{"s", x}
	case bool:
		return wireValue{"b", strconv.FormatBool(x)}
	case int:
		return wireValue{"i", strconv.FormatInt(int64(x), 10)}
	case int64:
		return wireValue{"I", strconv.FormatInt(x, 10)}
	}
	b, _ := json.Marshal(v)
	return wireValue{"j", string(b)}
}

func (w wireValue) value() any {
	switch w.T {
	case "n":
		return nil
	case "f":
		f, _ := strconv.ParseFloat(w.X, 64)
		return f
	case "s":
		return w.X
	case "b":
		return w.X == "true"
	case "i":
		n, _ := strconv.ParseInt(w.X, 10, 64)
		return int(n)
	case "I":
		n, _ := strconv.ParseInt(w.X, 10, 64)
		return n
	}
	var v any
	_ = json.Unmarshal([]byte(w.X), &v)
	return v
}

func toWire(w storage.Wake) wireWake {
	out := wireWake{Lane: w.Lane, Component: w.Component, Key: w.Key, Instance: w.Instance, Source: w.Source, TS: w.TS, Value: toWireValue(w.Value), Unparked: w.Unparked}
	for _, p := range w.Prior {
		out.Prior = append(out.Prior, wireSample{p.TS, toWireValue(p.Value)})
	}
	return out
}

func (w wireWake) wake() storage.Wake {
	out := storage.Wake{Lane: w.Lane, Component: w.Component, Key: w.Key, Instance: w.Instance, Source: w.Source, TS: w.TS, Value: w.Value.value(), Unparked: w.Unparked}
	for _, p := range w.Prior {
		out.Prior = append(out.Prior, storage.WakeSample{TS: p.TS, Value: p.Value.value()})
	}
	return out
}

// encodeWakes is the payload of one partition's wakes, and whether it fits
// WakeMaxBytes. Pure.
func encodeWakes(wakes []storage.Wake) ([]byte, bool, error) {
	w := make([]wireWake, len(wakes))
	for i := range wakes {
		w[i] = toWire(wakes[i])
	}
	b, err := json.Marshal(w)
	if err != nil {
		return nil, false, err
	}
	return b, len(b) <= WakeMaxBytes, nil
}

func decodeWakes(b []byte) ([]storage.Wake, error) {
	var w []wireWake
	if err := json.Unmarshal(b, &w); err != nil {
		return nil, err
	}
	out := make([]storage.Wake, len(w))
	for i := range w {
		out[i] = w[i].wake()
	}
	return out, nil
}

// groupByPartition splits wakes by the partition of their evaluation key; the
// wakes with no key are returned apart. Pure.
func groupByPartition(wakes []storage.Wake) (by map[int][]storage.Wake, unkeyed []storage.Wake) {
	by = map[int][]storage.Wake{}
	for _, w := range wakes {
		if w.EvalKey == (storage.EvalKey{}) {
			unkeyed = append(unkeyed, w)
			continue
		}
		p := storage.PartitionOf(w.EvalKey)
		by[p] = append(by[p], w)
	}
	return by, unkeyed
}

// wakeHub is a node's end of the wake path: the Waker its store's landings
// use, and the subscriptions of the partitions the node holds.
type wakeHub struct {
	nc    *nats.Conn
	store wakeStore

	mu   sync.Mutex
	held map[int]bool
	subs map[int]*nats.Subscription

	published, failed, overCap, received atomic.Int64
	failLog                              failOnce

	// A test's injected losses: a wake published or received and thrown away,
	// and a publish that fails.
	dropPublish, dropReceive atomic.Bool
	publishErr               atomic.Pointer[error]

	stop     chan struct{}
	stopOnce sync.Once
	done     sync.WaitGroup
}

func newWakeHub(nc *nats.Conn, store wakeStore) *wakeHub {
	return &wakeHub{nc: nc, store: store, held: map[int]bool{}, subs: map[int]*nats.Subscription{}, stop: make(chan struct{})}
}

// start subscribes to the partitions the node holds, makes the hub its
// store's Waker, and keeps the subscriptions matching what the node holds.
func (h *wakeHub) start() {
	h.reconcile()
	h.store.SetWaker(h)
	h.done.Add(1)
	go func() {
		defer h.done.Done()
		t := time.NewTicker(wakeReconcileEvery)
		defer t.Stop()
		for {
			select {
			case <-h.stop:
				return
			case <-t.C:
				h.reconcile()
			}
		}
	}()
}

// close hands the store back its in-process waker and drops the subscriptions.
func (h *wakeHub) close() {
	h.store.SetWaker(nil)
	h.stopOnce.Do(func() { close(h.stop) })
	h.done.Wait()
	h.mu.Lock()
	defer h.mu.Unlock()
	for p, sub := range h.subs {
		_ = sub.Unsubscribe()
		delete(h.subs, p)
	}
	h.held = map[int]bool{}
}

// reconcile subscribes to the partitions the node now holds and unsubscribes
// from those it no longer does.
func (h *wakeHub) reconcile() {
	parts, all := h.store.HeldPartitions()
	want := map[int]bool{}
	if all {
		for p := range storage.PartitionCount {
			want[p] = true
		}
	}
	for _, p := range parts {
		if p >= 0 && p < storage.PartitionCount {
			want[p] = true
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for p, sub := range h.subs {
		if !want[p] {
			_ = sub.Unsubscribe()
			delete(h.subs, p)
		}
	}
	for p := range want {
		if h.subs[p] != nil {
			continue
		}
		sub, err := h.nc.Subscribe(WakeSubject(p), h.receive)
		if err != nil {
			// Not subscribed: its wakes ride the due marks until the next
			// reconcile subscribes.
			slog.Warn("wake subscription failed; the due marks carry its wakes", "facility", "bus", "partition", p, "error", err.Error())
			delete(want, p)
			continue
		}
		h.subs[p] = sub
	}
	h.held = want
}

func (h *wakeHub) holds(p int) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.held[p]
}

// receive hands a published wake to this node's pipeline.
func (h *wakeHub) receive(msg *nats.Msg) {
	wakes, err := decodeWakes(msg.Data)
	if err != nil {
		slog.Warn("wake not decoded; the due mark carries it", "facility", "bus", "subject", msg.Subject, "error", err.Error())
		return
	}
	if h.dropReceive.Load() {
		return
	}
	h.received.Add(int64(len(wakes)))
	h.store.ReceiveWakes(wakes)
}

// Wake is the store's Waker: it never blocks the landing and never fails it.
func (h *wakeHub) Wake(_ context.Context, wakes []storage.Wake) {
	by, unkeyed := groupByPartition(wakes)
	if len(unkeyed) > 0 {
		h.published.Add(int64(len(unkeyed)))
		h.failed.Add(int64(len(unkeyed)))
		if h.failLog.failed("evalkey") {
			slog.Warn("wake has no evaluation key; the due mark carries it", "facility", "bus", "wakes", len(unkeyed))
		}
	}
	for p, ws := range by {
		if h.holds(p) {
			h.store.ReceiveWakes(ws)
			continue
		}
		h.publish(p, ws)
	}
}

func (h *wakeHub) publish(p int, ws []storage.Wake) {
	n := int64(len(ws))
	data, fits, err := encodeWakes(ws)
	if err == nil && !fits {
		h.overCap.Add(n)
		return
	}
	h.published.Add(n)
	if err == nil {
		if e := h.publishErr.Load(); e != nil {
			err = *e
		} else if h.dropPublish.Load() {
			return
		} else {
			err = h.nc.Publish(WakeSubject(p), data)
		}
	}
	if err != nil {
		h.failed.Add(n)
		if h.failLog.failed("publish") {
			slog.Warn("wake not published; the due mark carries it", "facility", "bus", "partition", p, "error", err.Error())
		}
		return
	}
	h.failLog.ok("publish")
}

func (h *wakeHub) counts() WakeCounts {
	return WakeCounts{Published: h.published.Load(), Failed: h.failed.Load(), OverCap: h.overCap.Load(), Received: h.received.Load()}
}

// startWake makes the server's NATS waker its store's, when the store wakes an
// evaluator.
func (s *Server) startWake() {
	if ws, ok := s.store.(wakeStore); ok {
		s.wake = newWakeHub(s.nc, ws)
		s.wake.start()
	}
}

// WakeCounts is the wake path's running totals; zero for a store that wakes no
// evaluator.
func (s *Server) WakeCounts() WakeCounts {
	if s.wake == nil {
		return WakeCounts{}
	}
	return s.wake.counts()
}

// wakeDeltas is each total's growth between two reads: the window's own, never
// negative. Pure.
func wakeDeltas(prev, cur WakeCounts) WakeCounts {
	return WakeCounts{
		Published: max(cur.Published-prev.Published, 0), Failed: max(cur.Failed-prev.Failed, 0),
		OverCap: max(cur.OverCap-prev.OverCap, 0), Received: max(cur.Received-prev.Received, 0),
	}
}

// wakeSampler reports each window's wake counts from read, the server's
// running totals. The failure count is written even at 0, beside its attempts,
// so every window reads the pair as a ratio where 0 is healthy.
func wakeSampler(read func() WakeCounts) func(pipelineMetrics) {
	prev := read()
	return func(m pipelineMetrics) {
		cur := read()
		d := wakeDeltas(prev, cur)
		prev = cur
		m.count(writerclass.EvalWakePublishCount, "", float64(d.Published))
		if m.rec != nil {
			m.rec.Count(writerclass.EvalWakePublishFailureCount, "", float64(d.Failed))
		}
		m.count(writerclass.EvalWakeOverCapCount, "", float64(d.OverCap))
		m.count(writerclass.EvalWakeReceivedCount, "", float64(d.Received))
	}
}
