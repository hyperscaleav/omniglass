package evalbench

import (
	"context"
	"fmt"
	"os"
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
}

func newMeter(ctx context.Context, conn *pgx.Conn) *meter {
	return &meter{conn: conn, srv: newServerCPU(ctx, conn)}
}

// begin takes the starting readings.
func (m *meter) begin(ctx context.Context) {
	m.start, m.cpu0 = time.Now(), processCPU()
	if m.srv != nil {
		m.ticks0 = m.srv.ticks()
	}
	m.io0, m.startedSet = readIO(ctx, m.conn), true
}

// end takes the closing readings and returns the run's. The statistics
// collector flushes a backend's counts when it goes idle and the shared ones
// at about a second, so end waits for them.
func (m *meter) end(ctx context.Context) *Resources {
	if !m.startedSet {
		return nil
	}
	time.Sleep(1500 * time.Millisecond)
	r := &Resources{Seconds: round2(time.Since(m.start).Seconds()), EvaluatorCPUMs: millis(processCPU() - m.cpu0)}
	if m.srv != nil {
		v := round2(float64(m.srv.ticks()-m.ticks0) * 1000 / clockTicks)
		r.PostgresCPUMs = &v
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
