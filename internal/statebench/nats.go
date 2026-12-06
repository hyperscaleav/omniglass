package statebench

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

// natsHome is one or three embedded NATS servers with JetStream, the same
// nats-server module the omniglass server embeds, and a client on loopback TCP
// as the server's own internal client connects.
type natsHome struct {
	servers []*server.Server
	nc      *nats.Conn
	js      jetstream.JetStream
}

// startNATS starts n servers (1, or a 3-node cluster on loopback routes) with
// their stores under dir; syncAlways fsyncs every write. A cluster's route
// ports are picked free and released before its servers bind them, so a
// parallel test can take one first; a cluster that does not come up is
// started again on fresh ports, in a fresh store, a few times.
func startNATS(dir string, n int, syncAlways bool) (*natsHome, error) {
	var err error
	for attempt := 0; attempt < natsStartAttempts; attempt++ {
		var h *natsHome
		if h, err = startNATSOnce(filepath.Join(dir, fmt.Sprintf("a%d", attempt)), n, syncAlways); err == nil {
			return h, nil
		}
		if n == 1 {
			break // no route port to lose: retrying would not help
		}
	}
	return nil, err
}

// natsStartAttempts bounds startNATS's retries of a cluster.
const natsStartAttempts = 3

func startNATSOnce(dir string, n int, syncAlways bool) (*natsHome, error) {
	h := &natsHome{}
	var routes []string
	ports := make([]int, n)
	if n > 1 {
		for i := range ports {
			p, err := freePort()
			if err != nil {
				return nil, err
			}
			ports[i] = p
			routes = append(routes, fmt.Sprintf("nats://127.0.0.1:%d", p))
		}
	}
	for i := 0; i < n; i++ {
		store := filepath.Join(dir, fmt.Sprintf("n%d", i))
		if err := os.MkdirAll(store, 0o755); err != nil {
			h.stop()
			return nil, err
		}
		opts := &server.Options{
			ServerName: fmt.Sprintf("n%d", i),
			Host:       "127.0.0.1",
			Port:       -1,
			JetStream:  true,
			StoreDir:   store,
			SyncAlways: syncAlways,
			NoLog:      true,
			NoSigs:     true,
		}
		if n > 1 {
			opts.Cluster = server.ClusterOpts{Name: "statebench", Host: "127.0.0.1", Port: ports[i]}
			opts.Routes = server.RoutesFromStr(strings.Join(routes, ","))
		}
		ns, err := server.NewServer(opts)
		if err != nil {
			h.stop()
			return nil, fmt.Errorf("nats server %d: %w", i, err)
		}
		ns.Start()
		h.servers = append(h.servers, ns)
		if !ns.ReadyForConnections(10 * time.Second) {
			h.stop()
			return nil, fmt.Errorf("nats server %d not ready", i)
		}
	}
	nc, err := nats.Connect(h.servers[0].ClientURL(), nats.Name("statebench"))
	if err != nil {
		h.stop()
		return nil, err
	}
	h.nc = nc
	h.js, err = jetstream.New(nc)
	if err != nil {
		h.stop()
		return nil, err
	}
	if n > 1 {
		// Nothing is created until the JetStream meta group has a leader.
		if err := waitFor(context.Background(), "JetStream meta leader", readyTimeout, func(c context.Context) (bool, error) {
			_, err := h.js.AccountInfo(c)
			return err == nil, err
		}); err != nil {
			h.stop()
			return nil, err
		}
	}
	return h, nil
}

// readyTimeout bounds each wait for a cluster to elect a leader.
const readyTimeout = 60 * time.Second

// waitFor polls check until it reports true, or until timeout, when it fails
// naming what it waited for, how long, and the last error check returned. A
// check's error is transient (a stream not yet created, no responders while a
// leader is elected) and is retried. A context that ends returns its error.
func waitFor(ctx context.Context, what string, timeout time.Duration, check func(context.Context) (bool, error)) error {
	start := time.Now()
	var last error
	for {
		actx, cancel := context.WithTimeout(ctx, 5*time.Second)
		ok, err := check(actx)
		cancel()
		if ok {
			return nil
		}
		if err != nil {
			last = err
		}
		if ctx.Err() != nil {
			return fmt.Errorf("%s: %w", what, ctx.Err())
		}
		if time.Since(start) > timeout {
			waited := time.Since(start).Round(time.Millisecond)
			if last != nil {
				return fmt.Errorf("%s: not ready after waiting %s: %w", what, waited, last)
			}
			return fmt.Errorf("%s: not ready after waiting %s", what, waited)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// clusterReady reports whether a stream or consumer has a leader and, for
// replicas > 1, every follower current. A nil cluster is a lone server.
func clusterReady(ci *jetstream.ClusterInfo, replicas int) bool {
	if ci == nil {
		return replicas <= 1
	}
	if ci.Leader == "" {
		return false
	}
	if replicas <= 1 {
		return true
	}
	if len(ci.Replicas) < replicas-1 {
		return false
	}
	for _, r := range ci.Replicas {
		if !r.Current {
			return false
		}
	}
	return true
}

// waitStreamReady waits until the named stream has a leader and its replicas
// are current, so the first publish or get finds a responder.
func (h *natsHome) waitStreamReady(ctx context.Context, name string, replicas int) error {
	return waitFor(ctx, "stream "+name+" leader", readyTimeout, func(c context.Context) (bool, error) {
		st, err := h.js.Stream(c, name)
		if err != nil {
			return false, err
		}
		info, err := st.Info(c)
		if err != nil {
			return false, err
		}
		return clusterReady(info.Cluster, replicas), nil
	})
}

// waitConsumerReady is waitStreamReady for a consumer of stream.
func (h *natsHome) waitConsumerReady(ctx context.Context, stream, consumer string, replicas int) error {
	return waitFor(ctx, "consumer "+stream+"/"+consumer+" leader", readyTimeout, func(c context.Context) (bool, error) {
		cons, err := h.js.Consumer(c, stream, consumer)
		if err != nil {
			return false, err
		}
		info, err := cons.Info(c)
		if err != nil {
			return false, err
		}
		return clusterReady(info.Cluster, replicas), nil
	})
}

func freePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

func (h *natsHome) stop() {
	if h.nc != nil {
		h.nc.Close()
	}
	for _, s := range h.servers {
		s.Shutdown()
		s.WaitForShutdown()
	}
}

// retry repeats fn, each attempt bounded, while a cluster is still electing
// its leaders (a request no leader answers would otherwise wait forever).
func retry(ctx context.Context, fn func(context.Context) error) error {
	deadline := time.Now().Add(60 * time.Second)
	for {
		actx, cancel := context.WithTimeout(ctx, 5*time.Second)
		err := fn(actx)
		cancel()
		if err == nil || time.Now().After(deadline) || ctx.Err() != nil {
			return err
		}
		time.Sleep(250 * time.Millisecond)
	}
}

// diskCounter is the process's disk writes, or nil for memory storage, where
// there is nothing to count.
func diskCounter(storage jetstream.StorageType) counter {
	if storage == jetstream.MemoryStorage {
		return nil
	}
	if _, err := diskWrites(); err != nil {
		return nil
	}
	return diskWrites
}

// runKV measures put, get and compare-and-swap on a bucket of keys keys.
func (h *natsHome) runKV(ctx context.Context, home string, storage jetstream.StorageType, replicas int, s Settings, size int, ops []string) ([]Result, error) {
	bucket := fmt.Sprintf("statebench_%s_%d", strings.ReplaceAll(home, "-", "_"), size)
	var kv jetstream.KeyValue
	if err := retry(ctx, func(actx context.Context) error {
		var err error
		kv, err = h.js.CreateKeyValue(actx, jetstream.KeyValueConfig{Bucket: bucket, History: 1, Storage: storage, Replicas: replicas})
		return err
	}); err != nil {
		return nil, fmt.Errorf("%s: create bucket: %w", home, err)
	}
	if err := h.waitStreamReady(ctx, "KV_"+bucket, replicas); err != nil {
		return nil, fmt.Errorf("%s: %w", home, err)
	}
	revs := make([]uint64, s.Keys)
	for i := 0; i < s.Keys; i++ {
		rev, err := kv.Put(ctx, key(i, s.Keys), value(size, 0))
		if err != nil {
			return nil, fmt.Errorf("%s: prefill: %w", home, err)
		}
		revs[i] = rev
	}
	disk := diskCounter(storage)
	var out []Result
	for _, op := range ops {
		var fn call
		var bytes counter
		switch op {
		case OpPut:
			bytes = disk
			fn = func(i int) error {
				rev, err := kv.Put(ctx, key(i, s.Keys), value(size, i))
				revs[i%s.Keys] = rev
				return err
			}
		case OpGet:
			fn = func(i int) error {
				_, err := kv.Get(ctx, key(i*7919, s.Keys))
				return err
			}
		case OpCAS:
			bytes = disk
			fn = func(i int) error {
				k := i % s.Keys
				rev, err := kv.Update(ctx, key(k, s.Keys), value(size, i), revs[k])
				revs[k] = rev
				return err
			}
		}
		r, err := timed(home, op, size, 1, s.Warmup, s.Iterations, bytes, "disk", fn)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, h.js.DeleteKeyValue(ctx, bucket)
}

// runStream measures a publish to a coalescing stream (one subject per key,
// MaxMsgsPerSubject 1) and a durable pull consumer draining it in batches.
func (h *natsHome) runStream(ctx context.Context, home string, storage jetstream.StorageType, replicas int, s Settings, size int) ([]Result, error) {
	name := fmt.Sprintf("STATEBENCH_%s_%d", strings.ToUpper(strings.ReplaceAll(home, "-", "_")), size)
	subj := strings.ToLower(name)
	var st jetstream.Stream
	if err := retry(ctx, func(actx context.Context) error {
		var err error
		st, err = h.js.CreateStream(actx, jetstream.StreamConfig{
			Name: name, Subjects: []string{subj + ".>"}, MaxMsgsPerSubject: 1,
			Storage: storage, Replicas: replicas,
		})
		return err
	}); err != nil {
		return nil, fmt.Errorf("%s: create stream: %w", home, err)
	}
	if err := h.waitStreamReady(ctx, name, replicas); err != nil {
		return nil, fmt.Errorf("%s: %w", home, err)
	}
	disk := diskCounter(storage)
	pub, err := timed(home, OpPublish, size, 1, s.Warmup, s.Iterations, disk, "disk", func(i int) error {
		_, err := h.js.Publish(ctx, subj+"."+key(i, s.Keys), value(size, i))
		return err
	})
	if err != nil {
		return nil, err
	}

	// The stream now holds one mark per key; refill it so every fetch has a
	// full batch: fetches * batch distinct subjects.
	fetches := max(10, s.Iterations/s.Batch)
	need := fetches*s.Batch + s.Batch*max(1, s.Warmup/s.Batch)
	for i := 0; i < need; i++ {
		if _, err := h.js.Publish(ctx, fmt.Sprintf("%s.f.%07d", subj, i), value(size, i)); err != nil {
			return nil, fmt.Errorf("%s: fill: %w", home, err)
		}
	}
	cons, err := st.CreateOrUpdateConsumer(ctx, jetstream.ConsumerConfig{
		Durable: "drain", AckPolicy: jetstream.AckAllPolicy, FilterSubject: subj + ".f.*",
	})
	if err != nil {
		return nil, fmt.Errorf("%s: consumer: %w", home, err)
	}
	if err := h.waitConsumerReady(ctx, name, "drain", replicas); err != nil {
		return nil, fmt.Errorf("%s: %w", home, err)
	}
	fetch, err := timed(home, OpFetch, size, s.Batch, max(1, s.Warmup/s.Batch), fetches, nil, "", func(int) error {
		batch, err := cons.FetchNoWait(s.Batch)
		if err != nil {
			return err
		}
		var last jetstream.Msg
		n := 0
		for m := range batch.Messages() {
			last = m
			n++
		}
		if err := batch.Error(); err != nil {
			return err
		}
		if n != s.Batch || last == nil {
			return fmt.Errorf("fetched %d marks, want %d", n, s.Batch)
		}
		return last.DoubleAck(ctx)
	})
	if err != nil {
		return nil, err
	}
	if err := h.js.DeleteStream(ctx, name); err != nil && !errors.Is(err, jetstream.ErrStreamNotFound) {
		return nil, err
	}
	return []Result{pub, fetch}, nil
}
