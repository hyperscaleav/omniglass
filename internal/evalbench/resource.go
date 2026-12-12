package evalbench

import (
	"context"
	"fmt"
	"os"
	"runtime/metrics"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
)

// The run's CPU and I/O (#3353). The evaluator's CPU is this process's user
// and system time (getrusage); the Postgres server's is the user and system
// time of the server's processes when they share this host's process table
// (a DSN on this machine, not a container or another host), read from
// /proc; the database's I/O is the block reads and writes pg_stat_io counts
// for every backend type, WAL excluded. Each is read at the start and end of
// the measured run, and apportioned to the cost rows by statements, as the
// WAL is (apportion), because the phases overlap and a per-phase reading
// would count another phase's work.

// Resources is what a run used, whole. The Postgres CPU and the I/O are nil
// when the bench could not read them, which the report says rather than
// reporting zero.
type Resources struct {
	// Seconds is the wall time the figures cover.
	Seconds        float64  `json:"seconds"`
	EvaluatorCPUMs float64  `json:"evaluator_cpu_ms"`
	PostgresCPUMs  *float64 `json:"postgres_cpu_ms,omitempty"`
	IOReadBytes    *float64 `json:"io_read_bytes,omitempty"`
	IOWriteBytes   *float64 `json:"io_write_bytes,omitempty"`
	// EvaluatorHeapPeakBytes and EvaluatorHeapMeanBytes are this whole
	// process's Go heap in use (heap objects plus the free space inside
	// in-use spans), sampled once a second, with no forced collection. The
	// process is the bench: the fleet and the stream generator are in it
	// beside the evaluator, so the figure compares two builds and is not the
	// evaluator's own memory. Like the CPU, network and Postgres memory, it
	// covers the measured window from its start (after the warm-up) to the
	// end of the drain that follows the stream, and the 1.5 s the end waits.
	EvaluatorHeapPeakBytes float64 `json:"evaluator_heap_peak_bytes,omitempty"`
	EvaluatorHeapMeanBytes float64 `json:"evaluator_heap_mean_bytes,omitempty"`
	// PostgresMemPeakBytes and PostgresMemMeanBytes are the server
	// container's anonymous plus shared memory (its cgroup's anon and shmem,
	// so page cache is left out and shared buffers count once), sampled
	// every two seconds over the same span. It is the container's, which
	// the steps of one run share: shared buffers fill as the run goes on, so
	// a later step's figure carries the earlier steps' pages. NetSentBytes is what the container received, and
	// NetReceivedBytes what it sent, over the window, as the evaluator saw
	// them: every connection the bench holds to the server, so the
	// evaluator's pool, the ingest, the action worker and the bench's own
	// probes. All are nil when the server is not a container this host
	// can see (a DSN run).
	PostgresMemPeakBytes *float64 `json:"postgres_mem_peak_bytes,omitempty"`
	PostgresMemMeanBytes *float64 `json:"postgres_mem_mean_bytes,omitempty"`
	NetSentBytes         *float64 `json:"net_sent_bytes,omitempty"`
	NetReceivedBytes     *float64 `json:"net_received_bytes,omitempty"`
}

// gauge is the peak and mean of a series of samples.
type gauge struct {
	n         int
	sum, peak float64
}

func (g *gauge) add(v float64) {
	g.n++
	g.sum += v
	g.peak = max(g.peak, v)
}

// read is the peak and the mean; ok is false when nothing was sampled.
func (g *gauge) read() (peak, mean float64, ok bool) {
	if g.n == 0 {
		return 0, 0, false
	}
	return g.peak, g.sum / float64(g.n), true
}

// parseNetDev is the bytes received and sent over every interface but
// loopback, from /proc/<pid>/net/dev.
func parseNetDev(s string) (rx, tx uint64, ok bool) {
	for _, line := range strings.Split(s, "\n") {
		name, rest, found := strings.Cut(line, ":")
		if !found || strings.TrimSpace(name) == "lo" {
			continue
		}
		f := strings.Fields(rest)
		if len(f) < 9 {
			continue
		}
		r, err1 := strconv.ParseUint(f[0], 10, 64)
		t, err2 := strconv.ParseUint(f[8], 10, 64)
		if err1 != nil || err2 != nil {
			continue
		}
		rx, tx, ok = rx+r, tx+t, true
	}
	return rx, tx, ok
}

// parseMemStat is anon plus shmem from a cgroup's memory.stat.
func parseMemStat(s string) (float64, bool) {
	var sum float64
	var found bool
	for _, line := range strings.Split(s, "\n") {
		k, v, ok := strings.Cut(line, " ")
		if !ok || (k != "anon" && k != "shmem") {
			continue
		}
		n, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		if err != nil {
			continue
		}
		sum, found = sum+n, true
	}
	return sum, found
}

// heapInUse is this process's Go heap in use, in bytes.
func heapInUse() float64 {
	s := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}, {Name: "/memory/classes/heap/unused:bytes"}}
	metrics.Read(s)
	var v float64
	for _, x := range s {
		if x.Value.Kind() == metrics.KindUint64 {
			v += float64(x.Value.Uint64())
		}
	}
	return v
}

// netReading is the container's byte counters at one moment; ok is false
// when they could not be read.
type netReading struct {
	rx, tx uint64
	ok     bool
}

func (c containerReader) netReading() netReading {
	rx, tx, ok := c.net()
	return netReading{rx, tx, ok}
}

// netDelta is the bytes the container received (sent by the evaluator's
// side) and sent (received by it) between two readings, nil unless both
// were read: a counter alone is bytes since the container began.
func netDelta(from, to netReading) (sent, got *float64) {
	if !from.ok || !to.ok {
		return nil, nil
	}
	s, g := float64(to.rx-from.rx), float64(to.tx-from.tx)
	return &s, &g
}

// containerReader reads a Postgres container's memory and network from the
// host's /proc and cgroup files, by the pid of its postmaster as the host
// sees it.
type containerReader struct{ pid int }

// memory is the container's anon plus shmem bytes.
func (c containerReader) memory() (float64, bool) {
	cg, err := os.ReadFile(fmt.Sprintf("/proc/%d/cgroup", c.pid))
	if err != nil {
		return 0, false
	}
	_, path, ok := strings.Cut(strings.TrimSpace(strings.SplitN(string(cg), "\n", 2)[0]), "::")
	if !ok {
		return 0, false
	}
	b, err := os.ReadFile("/sys/fs/cgroup" + path + "/memory.stat")
	if err != nil {
		return 0, false
	}
	return parseMemStat(string(b))
}

// net is the container's bytes received and sent.
func (c containerReader) net() (rx, tx uint64, ok bool) {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/net/dev", c.pid))
	if err != nil {
		return 0, 0, false
	}
	return parseNetDev(string(b))
}

// EvaluatorMillicores is the evaluator's CPU in thousandths of a core over
// the run.
func (r Resources) EvaluatorMillicores() float64 { return millicores(r.EvaluatorCPUMs, r.Seconds) }

// PostgresMillicores is the server's, or nil when it was not read.
func (r Resources) PostgresMillicores() *float64 {
	if r.PostgresCPUMs == nil {
		return nil
	}
	v := millicores(*r.PostgresCPUMs, r.Seconds)
	return &v
}

// IOBytes is the reads and writes together, nil when not read.
func (r Resources) IOBytes() *float64 {
	if r.IOReadBytes == nil || r.IOWriteBytes == nil {
		return nil
	}
	v := *r.IOReadBytes + *r.IOWriteBytes
	return &v
}

// millicores is cpuMs of CPU over seconds of wall time, in thousandths of a
// core.
func millicores(cpuMs, seconds float64) float64 {
	if seconds <= 0 {
		return 0
	}
	return round2(cpuMs / seconds)
}

// apportion is a total's share for a part of a whole: the WAL, CPU and I/O
// of a run put on each cost row by the row's share of the run's statements.
// Over no whole there is no share.
func apportion(total, part, whole float64) float64 {
	if whole <= 0 {
		return 0
	}
	return total * part / whole
}

// runTotals are the run-wide figures costs puts on its rows. The Postgres
// CPU and the I/O are nil when not read.
type runTotals struct {
	WAL int64
	// Queued is the action rows the run's alarm transitions wrote (#3354),
	// the denominator of the outbox write's per-action figures.
	Queued  int64
	CPUMs   float64
	PGCPUMs *float64
	IOBytes *float64
}

// processCPU is this process's user and system CPU time so far.
func processCPU() time.Duration {
	var ru syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &ru); err != nil {
		return 0
	}
	return time.Duration(ru.Utime.Nano() + ru.Stime.Nano())
}

// clockTicks is the kernel's USER_HZ, which /proc/<pid>/stat counts CPU in:
// 100 on every Linux the bench runs on.
const clockTicks = 100

// procStat is the fields of /proc/<pid>/stat the bench reads.
type procStat struct {
	comm     string
	ppid     int
	cpuTicks uint64 // utime + stime
}

// parseProcStat reads one /proc/<pid>/stat line: the command (in parentheses,
// which may hold spaces and parentheses itself) then the state, the parent
// and later fields, utime and stime the 14th and 15th.
func parseProcStat(line string) (procStat, bool) {
	open, closeP := strings.IndexByte(line, '('), strings.LastIndexByte(line, ')')
	if open < 0 || closeP < open {
		return procStat{}, false
	}
	f := strings.Fields(line[closeP+1:])
	// f[0] is the state (the 3rd field), so ppid is f[1], utime f[11], stime f[12].
	if len(f) < 13 {
		return procStat{}, false
	}
	ppid, err1 := strconv.Atoi(f[1])
	ut, err2 := strconv.ParseUint(f[11], 10, 64)
	st, err3 := strconv.ParseUint(f[12], 10, 64)
	if err1 != nil || err2 != nil || err3 != nil {
		return procStat{}, false
	}
	return procStat{comm: line[open+1 : closeP], ppid: ppid, cpuTicks: ut + st}, true
}

// subtreeTicks is the CPU ticks of the process root and every process below it,
// from a table of pid to stat.
func subtreeTicks(table map[int]procStat, root int) uint64 {
	kids := map[int][]int{}
	for pid, s := range table {
		kids[s.ppid] = append(kids[s.ppid], pid)
	}
	var sum uint64
	stack := []int{root}
	seen := map[int]bool{}
	for len(stack) > 0 {
		p := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if seen[p] {
			continue
		}
		seen[p] = true
		if s, ok := table[p]; ok {
			sum += s.cpuTicks
		}
		stack = append(stack, kids[p]...)
	}
	return sum
}

// readProcTable reads /proc's stat of every process.
func readProcTable() map[int]procStat {
	ents, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	table := map[int]procStat{}
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		b, err := os.ReadFile("/proc/" + e.Name() + "/stat")
		if err != nil {
			continue
		}
		if s, ok := parseProcStat(string(b)); ok {
			table[pid] = s
		}
	}
	return table
}

// serverCPU reads the Postgres server's CPU from /proc.
type serverCPU struct{ postmaster int }

// newServerCPU finds the postmaster of the server conn is connected to, when
// that server runs on this host and shares its process table: the connection
// is local (a unix socket or a loopback address) and its backend's pid is a
// postgres process here whose parent is a postgres process too. nil
// otherwise (a container, another host).
func newServerCPU(ctx context.Context, conn *pgx.Conn) *serverCPU {
	var pid int
	var addr *string
	if err := conn.QueryRow(ctx, `select pg_backend_pid(), host(inet_server_addr())`).Scan(&pid, &addr); err != nil {
		return nil
	}
	if addr != nil && *addr != "127.0.0.1" && *addr != "::1" {
		return nil
	}
	table := readProcTable()
	me, ok := table[pid]
	if !ok || !strings.HasPrefix(me.comm, "postgres") {
		return nil
	}
	pm, ok := table[me.ppid]
	if !ok || !strings.HasPrefix(pm.comm, "postgres") {
		return nil
	}
	return &serverCPU{postmaster: me.ppid}
}

// ticks is the CPU the server's processes have used, in ticks.
func (s *serverCPU) ticks() uint64 { return subtreeTicks(readProcTable(), s.postmaster) }

// ioReading is pg_stat_io's totals.
type ioReading struct{ read, write float64 }

// readIO is the bytes the whole cluster has read and written (relations and
// temporary relations, every backend type: the checkpointer's and
// background writer's writes are the workload's too), nil when the server has
// no pg_stat_io. It reads the bytes columns where they exist (18) and the
// operation counts times op_bytes before.
func readIO(ctx context.Context, conn *pgx.Conn) *ioReading {
	var r ioReading
	err := conn.QueryRow(ctx, `select
			coalesce(sum(coalesce((to_jsonb(s)->>'read_bytes')::numeric, (to_jsonb(s)->>'reads')::numeric * (to_jsonb(s)->>'op_bytes')::numeric)), 0)::float8,
			coalesce(sum(coalesce(coalesce((to_jsonb(s)->>'write_bytes')::numeric, (to_jsonb(s)->>'writes')::numeric * (to_jsonb(s)->>'op_bytes')::numeric), 0)
				+ coalesce(coalesce((to_jsonb(s)->>'extend_bytes')::numeric, (to_jsonb(s)->>'extends')::numeric * (to_jsonb(s)->>'op_bytes')::numeric), 0)), 0)::float8
		from pg_stat_io s where s.object in ('relation', 'temp relation')`).Scan(&r.read, &r.write)
	if err != nil {
		return nil
	}
	return &r
}

// meter takes a run's resource readings.
type meter struct {
	conn *pgx.Conn
	srv  *serverCPU

	start      time.Time
	cpu0       time.Duration
	ticks0     uint64
	io0        *ioReading
	startedSet bool

	// box reads the server container's memory and network, when the bench
	// started it and can see it (serverPID is its postmaster's host pid).
	box          *containerReader
	net0         netReading
	stopSampling func() gauge2
}

// gauge2 is what the sampler hands back when stopped.
type gauge2 struct{ heap, pgMem gauge }

// newMeter meters the run. serverPID is the host pid of a container's
// postmaster, or 0: with it the server's CPU, memory and network are read
// from the container; without it the CPU is read only when the server
// shares this host's process table.
func newMeter(ctx context.Context, conn *pgx.Conn, serverPID int) *meter {
	m := &meter{conn: conn}
	if serverPID > 0 {
		if s, ok := readProcTable()[serverPID]; ok && strings.HasPrefix(s.comm, "postgres") {
			m.srv, m.box = &serverCPU{postmaster: serverPID}, &containerReader{pid: serverPID}
			return m
		}
	}
	m.srv = newServerCPU(ctx, conn)
	return m
}

// sample runs until stopped, taking the evaluator's heap every second and
// the server's memory every other second.
func (m *meter) sample() {
	done, out := make(chan struct{}), make(chan gauge2)
	go func() {
		var g gauge2
		g.heap.add(heapInUse())
		t := time.NewTicker(time.Second)
		defer t.Stop()
		for i := 0; ; i++ {
			select {
			case <-done:
				out <- g
				return
			case <-t.C:
				g.heap.add(heapInUse())
				if m.box != nil && i%2 == 0 {
					if v, ok := m.box.memory(); ok {
						g.pgMem.add(v)
					}
				}
			}
		}
	}()
	m.stopSampling = func() gauge2 { close(done); return <-out }
}

// begin takes the starting readings.
func (m *meter) begin(ctx context.Context) {
	m.start, m.cpu0 = time.Now(), processCPU()
	if m.srv != nil {
		m.ticks0 = m.srv.ticks()
	}
	m.io0, m.startedSet = readIO(ctx, m.conn), true
	if m.stopSampling != nil {
		m.stopSampling()
	}
	if m.box != nil {
		m.net0 = m.box.netReading()
	}
	m.sample()
}

// stop ends the sampler if it is running, so a run that returns early
// leaks no goroutine.
func (m *meter) stop() {
	if m.stopSampling != nil {
		m.stopSampling()
		m.stopSampling = nil
	}
}

// end takes the closing readings and returns the run's. The statistics
// collector flushes a backend's counts when it goes idle and the shared ones
// at about a second, so end waits for them.
func (m *meter) end(ctx context.Context) *Resources {
	if !m.startedSet {
		return nil
	}
	time.Sleep(1500 * time.Millisecond)
	var g gauge2
	if m.stopSampling != nil {
		g = m.stopSampling()
		m.stopSampling = nil
	}
	r := &Resources{Seconds: round2(time.Since(m.start).Seconds()), EvaluatorCPUMs: millis(processCPU() - m.cpu0)}
	if m.srv != nil {
		v := round2(float64(m.srv.ticks()-m.ticks0) * 1000 / clockTicks)
		r.PostgresCPUMs = &v
	}
	if peak, mean, ok := g.heap.read(); ok {
		r.EvaluatorHeapPeakBytes, r.EvaluatorHeapMeanBytes = round2(peak), round2(mean)
	}
	if m.box != nil {
		if peak, mean, ok := g.pgMem.read(); ok {
			peak, mean = round2(peak), round2(mean)
			r.PostgresMemPeakBytes, r.PostgresMemMeanBytes = &peak, &mean
		}
		r.NetSentBytes, r.NetReceivedBytes = netDelta(m.net0, m.box.netReading())
	}
	if m.io0 != nil {
		if io1 := readIO(ctx, m.conn); io1 != nil {
			rd, wr := io1.read-m.io0.read, io1.write-m.io0.write
			r.IOReadBytes, r.IOWriteBytes = &rd, &wr
		}
	}
	return r
}

// String is the resources in one line, for the log.
func (r Resources) String() string {
	s := fmt.Sprintf("evaluator %.0f millicores", r.EvaluatorMillicores())
	if m := r.PostgresMillicores(); m != nil {
		s += fmt.Sprintf(", postgres %.0f millicores", *m)
	}
	if b := r.IOBytes(); b != nil {
		s += fmt.Sprintf(", %.1f MiB of I/O", *b/(1<<20))
	}
	return s
}
