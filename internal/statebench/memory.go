package statebench

import "sync"

// guardedMap is the process-memory home: a map behind one mutex, as a
// per-replica cache is held.
type guardedMap struct {
	mu sync.Mutex
	m  map[string][]byte
}

func (g *guardedMap) put(k string, v []byte) {
	g.mu.Lock()
	g.m[k] = v
	g.mu.Unlock()
}

func (g *guardedMap) get(k string) []byte {
	g.mu.Lock()
	v := g.m[k]
	g.mu.Unlock()
	return v
}

// runMemory measures put and get. One map operation is far below a clock
// read's own cost, so each timed sample is a run of s.MemoryRun operations,
// and the latencies reported are that run's mean per operation; the keys and
// values are built before the clock starts.
func runMemory(s Settings, size int) ([]Result, error) {
	g := &guardedMap{m: make(map[string][]byte, s.Keys)}
	keys := make([]string, s.Keys)
	vals := make([][]byte, s.Keys)
	for i := range keys {
		keys[i] = key(i, s.Keys)
		vals[i] = value(size, i)
		g.put(keys[i], vals[i])
	}
	var sink []byte
	ops := []struct {
		op string
		fn call
	}{
		{OpPut, func(i int) error {
			for j := 0; j < s.MemoryRun; j++ {
				k := (i*s.MemoryRun + j) % s.Keys
				g.put(keys[k], vals[k])
			}
			return nil
		}},
		{OpGet, func(i int) error {
			for j := 0; j < s.MemoryRun; j++ {
				sink = g.get(keys[((i*s.MemoryRun+j)*7919)%s.Keys])
			}
			return nil
		}},
	}
	var out []Result
	for _, o := range ops {
		r, err := timed(HomeProcess, o.op, size, s.MemoryRun, s.Warmup, s.Iterations, nil, "", o.fn)
		if err != nil {
			return nil, err
		}
		r.Batch = 1
		r.P50Micros = round2(r.P50Micros/float64(s.MemoryRun)*1000) / 1000
		r.P99Micros = round2(r.P99Micros/float64(s.MemoryRun)*1000) / 1000
		out = append(out, r)
	}
	_ = sink
	return out, nil
}
