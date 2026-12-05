package statebench

import (
	"context"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go/jetstream"
)

// Config is one run's knobs.
type Config struct {
	Settings
	// Dir holds the NATS stores; a temporary directory under it is made and
	// removed by the run.
	Dir string
	// Now stamps the report's date.
	Now time.Time
	// Log receives progress; nil is silent.
	Log io.Writer
}

// DefaultSettings are make state-bench's.
func DefaultSettings() Settings {
	return Settings{Iterations: 10000, Warmup: 500, Keys: 10000, Batch: 100, ValueSizes: []int{64, 1024}, MemoryRun: 1000}
}

// Run measures every home at every value size and returns the report.
func Run(ctx context.Context, cfg Config) (Report, error) {
	s := cfg.Settings
	if s.Iterations < 1 || s.Keys < s.Batch || s.Batch < 1 || s.MemoryRun < 1 || len(s.ValueSizes) == 0 {
		return Report{}, fmt.Errorf("statebench: settings %+v: need iterations, batch and memory run of at least 1, keys of at least batch, and a value size", s)
	}
	logf := func(format string, a ...any) {
		if cfg.Log != nil {
			fmt.Fprintf(cfg.Log, format+"\n", a...)
		}
	}
	rep := Report{
		GeneratedBy: "make state-bench (internal/statebench)",
		Date:        cfg.Now.UTC().Format("2006-01-02"),
		Host:        ReadHost(),
		Versions:    Versions{NATSServer: server.VERSION},
		Settings:    s,
		Homes:       Homes(),
		Ops:         Ops(),
		NotMeasured: []Omission{
			{"Concurrent throughput", "every figure is one client issuing one operation at a time; Postgres group commit and NATS pipelining under many writers are not measured"},
			{"A network hop between hosts", "every store runs on the one host; a real cluster adds the network round trip to every Postgres and JetStream figure, and none to process memory"},
			{"Postgres bytes beyond the WAL", "the Postgres bytes are WAL only (the insert position's delta); heap and index pages written back at checkpoint are not counted"},
			{"JetStream R3 across hosts", "R3 is three NATS servers in one process on loopback routes, so its replication cost is CPU and loopback, not a network"},
		},
	}

	logf("postgres: starting %s", PostgresImage)
	pg, ver, err := startPostgres(ctx)
	if err != nil {
		return Report{}, err
	}
	defer pg.stop()
	rep.Versions.Postgres = ver
	if rep.Versions.PostgresSettings, err = pg.durabilitySettings(ctx); err != nil {
		return Report{}, err
	}

	dir, err := os.MkdirTemp(cfg.Dir, "statebench-")
	if err != nil {
		return Report{}, err
	}
	defer os.RemoveAll(dir)

	type natsCase struct {
		home     string
		storage  jetstream.StorageType
		replicas int
		sync     bool
		kvOps    []string
		stream   bool
	}
	cases := []natsCase{
		{HomeFileR1, jetstream.FileStorage, 1, false, []string{OpPut, OpGet, OpCAS}, true},
		{HomeFileSyncR1, jetstream.FileStorage, 1, true, []string{OpPut, OpCAS}, true},
		{HomeMemoryR1, jetstream.MemoryStorage, 1, false, []string{OpPut, OpGet, OpCAS}, true},
		{HomeFileR3, jetstream.FileStorage, 3, false, []string{OpPut, OpGet, OpCAS}, true},
	}
	nats := map[string]*natsHome{}
	defer func() {
		for _, h := range nats {
			h.stop()
		}
	}()
	for _, c := range cases {
		key := fmt.Sprintf("%d-%v", c.replicas, c.sync)
		if _, ok := nats[key]; ok {
			continue
		}
		logf("nats: starting %d server(s), sync always %v", c.replicas, c.sync)
		h, err := startNATS(dir+"/"+key, c.replicas, c.sync)
		if err != nil {
			return Report{}, err
		}
		nats[key] = h
	}

	for _, size := range s.ValueSizes {
		logf("postgres %d B", size)
		rs, err := pg.run(ctx, s, size)
		if err != nil {
			return Report{}, err
		}
		rep.Results = append(rep.Results, rs...)
		for _, c := range cases {
			h := nats[fmt.Sprintf("%d-%v", c.replicas, c.sync)]
			logf("%s %d B", c.home, size)
			rs, err := h.runKV(ctx, c.home, c.storage, c.replicas, s, size, c.kvOps)
			if err != nil {
				return Report{}, err
			}
			rep.Results = append(rep.Results, rs...)
			if c.stream {
				rs, err := h.runStream(ctx, c.home, c.storage, c.replicas, s, size)
				if err != nil {
					return Report{}, err
				}
				rep.Results = append(rep.Results, rs...)
			}
		}
		logf("process memory %d B", size)
		rs, err = runMemory(s, size)
		if err != nil {
			return Report{}, err
		}
		rep.Results = append(rep.Results, rs...)
	}
	return rep, nil
}
