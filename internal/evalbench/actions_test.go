package evalbench

import (
	"context"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

func at(s float64) time.Time { return t0.Add(time.Duration(s * float64(time.Second))) }

// A delivery's latency runs from the alarm transition's stamp, on the
// database's clock brought onto this process's by the skew, to the receiver's
// arrival; a row the receiver never got has none, and a stamp ahead of the
// arrival by its own jitter reads zero.
func TestDeliveryLatencyIsTransitionToReceiverOnOneClock(t *testing.T) {
	t.Parallel()
	skew := 2 * time.Second // the database's clock reads two seconds ahead
	rows := []queuedRowAt{
		{"a", at(10).Add(skew)},
		{"b", at(20).Add(skew)},
		{"never", at(30).Add(skew)},
		{"early", at(40).Add(skew)},
	}
	arrived := map[string]time.Time{"a": at(10.25), "b": at(21), "early": at(39.9)}
	got := deliveryLatencies(rows, arrived, skew)
	want := []time.Duration{250 * time.Millisecond, time.Second, 0}
	if len(got) != len(want) {
		t.Fatalf("latencies %v, want %v (the undelivered row has none)", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("latency %d = %v, want %v", i, got[i], want[i])
		}
	}
	s := Summarize(got)
	if s.N != 3 || s.MaxMs != 1000 || s.P50Ms != 250 {
		t.Errorf("summary %+v, want 3 deliveries, p50 250 ms, max 1000 ms", s)
	}
}

// The queue before the burst is its steady depth; after it, the peak and when;
// and the drain is the time from the peak to the first empty sample.
func TestBacklogReadsTheBurstsPeakAndDrain(t *testing.T) {
	t.Parallel()
	burst := at(10)
	samples := []backlogSample{
		{at(0), 0}, {at(2), 3}, {at(4), 0}, // before the burst: steady, at most 3
		{at(10.5), 40}, {at(11), 180}, {at(12), 150}, {at(14), 60}, {at(16), 0}, {at(17), 0},
	}
	b := backlogOf(samples, burst)
	if b.SteadyMax != 3 || b.PeakDepth != 180 || b.PeakAtS != 1 || !b.Drained || b.DrainS != 5 || b.Samples != 9 {
		t.Fatalf("backlog = %+v, want steady 3, peak 180 at 1 s, drained in 5 s", b)
	}
	// A queue that never emptied again reports it so, with how long it was
	// watched after the peak.
	b = backlogOf(samples[:6], burst)
	if b.Drained || b.PeakDepth != 180 || b.DrainS != 1 {
		t.Fatalf("an unemptied queue = %+v, want not drained, peak 180, 1 s watched after it", b)
	}
	// No burst: the whole run is read, from its first sample.
	b = backlogOf(samples[:3], time.Time{})
	if b.SteadyMax != 0 || b.PeakDepth != 3 || b.PeakAtS != 2 || !b.Drained || b.DrainS != 2 {
		t.Fatalf("no burst = %+v, want the run's own peak 3 at 2 s, drained 2 s later", b)
	}
	if b := backlogOf(nil, burst); b.Samples != 0 || b.PeakDepth != 0 {
		t.Errorf("no samples = %+v, want nothing", b)
	}
}

// The burst faults the first BurstUnits faultable units at once, off their
// phase, the same ones for one seed, each held as a fault is; none at another
// second.
func TestTheStreamBurstsFaultsAtOnce(t *testing.T) {
	t.Parallel()
	units := make([]Unit, 12)
	series := 0
	for i := range units {
		units[i] = Unit{Kind: unitComponentKey, Levels: 2, Series: []int{series}}
		series++
	}
	units[1].Kind = unitSystemCalc
	cfg := StreamConfig{Seed: 1, Cadence: 6, ChangeEvery: 6000, FaultHold: 12, BurstUnits: 5, BurstAt: 7}
	s := NewStream(cfg, units, series)
	s.Prime()
	for sec := 0; sec < 7; sec++ {
		for _, sm := range s.Step(sec) {
			if sm.Level != 0 {
				t.Fatalf("second %d: a unit faulted before the burst: %+v", sec, sm)
			}
		}
	}
	faulted := map[int]bool{}
	for _, sm := range s.Step(7) {
		if sm.Level == 1 && sm.Changed {
			faulted[sm.Unit] = true
		}
	}
	// Units 0, 2, 3, 4 and 5: the first five that may fault (1 is a calc unit).
	if len(faulted) != 5 || faulted[1] || !faulted[0] || !faulted[5] || faulted[6] {
		t.Fatalf("the burst faulted units %v, want 0, 2, 3, 4 and 5", faulted)
	}
	if got := len(s.Step(8)); got > 4 {
		t.Errorf("second 8 emitted %d samples; the burst's units are not due again off their phase", got)
	}
}

// checkActionFigures holds a run's report to every figure #3354 added: the
// action rows (the outbox write, the delivery, the idle passes) with their
// per-action costs, the rows queued and taken and the receiver's count, the
// webhook latency on the wall clock, the backlog the burst filled and its
// drain, and the deliveries in the digest.
func checkActionFigures(t *testing.T, c Candidate, wall bool) {
	t.Helper()
	a := c.Actions
	if a == nil {
		t.Fatalf("%s: no action figures", c.Name)
	}
	var write, deliver, idle *KindCost
	for i, k := range c.Costs {
		if k.Kind != ActionKind {
			continue
		}
		switch k.Role {
		case RoleOutboxWrite:
			write = &c.Costs[i]
		case RoleDelivery:
			deliver = &c.Costs[i]
		case RoleDrainIdle:
			idle = &c.Costs[i]
		default:
			t.Errorf("an action row of role %q", k.Role)
		}
	}
	if write == nil || write.Evaluations == 0 || write.Statements == 0 || write.StmtsPerEval <= 0 || write.DBMsPerEval <= 0 || write.WALPerEval <= 0 || write.Evaluations != a.Queued {
		t.Fatalf("%s: outbox write row %+v, want the queued rows (%d) with their statements, database time and WAL", c.Name, write, a.Queued)
	}
	if deliver == nil || deliver.Evaluations == 0 || deliver.Evaluations != a.Taken || deliver.StmtsPerEval <= 0 || deliver.DBMsPerEval <= 0 || deliver.WallMsPerEval <= 0 {
		t.Fatalf("%s: delivery row %+v, want the %d rows taken, each with statements, database time and wall time", c.Name, deliver, a.Taken)
	}
	if idle == nil || idle.Statements == 0 || a.Passes == 0 {
		t.Errorf("%s: drain idle row %+v over %d passes, want the worker's own statements", c.Name, idle, a.Passes)
	}
	t.Logf("%s: %d rows queued (%.1f stmts, %.2f db ms, %.0f WAL B each), %d taken (%.1f stmts, %.2f db ms each), latency %+v, backlog %+v, %d passes",
		c.Name, a.Queued, write.StmtsPerEval, write.DBMsPerEval, write.WALPerEval, a.Taken, deliver.StmtsPerEval, deliver.DBMsPerEval, a.Latency, a.Backlog, a.Passes)
	if a.Taken == 0 || a.Taken > a.Queued || a.Received < a.Taken {
		t.Errorf("%s: %d rows queued, %d taken, %d requests received; want rows taken (the webhook's) within those queued and all received", c.Name, a.Queued, a.Taken, a.Received)
	}
	status := map[string]int64{}
	for _, n := range a.Counts {
		status[n.Channel+"/"+n.Status] += n.Rows
	}
	if status["webhook/sent"] == 0 || status["inbox/sent"] == 0 || status["webhook/queued"] != 0 || status["webhook/failed"] != 0 {
		t.Errorf("%s: rows %v, want webhook and inbox rows sent and none queued or failed", c.Name, status)
	}
	if a.BurstUnits == 0 || a.Backlog.Samples == 0 || a.Backlog.PeakDepth == 0 || !a.Backlog.Drained {
		t.Errorf("%s: burst of %d units, backlog %+v; want a queue the burst filled and the worker emptied", c.Name, a.BurstUnits, a.Backlog)
	}
	if wall && (a.Latency.N == 0 || a.Latency.P50Ms <= 0 || a.Latency.MaxMs < a.Latency.P99Ms) {
		t.Errorf("%s: webhook latency %+v, want deliveries timed from their alarm", c.Name, a.Latency)
	}
	if c.Digest.Rows["deliveries"] == 0 {
		t.Errorf("%s: digest %v holds no deliveries", c.Name, c.Digest.Rows)
	}
}

// The drain does not end on a stale depth: when the sampled depth reads
// empty, a fresh count from the database must also find nothing queued, and
// while it does the drain waits on, up to its limit.
func TestDrainWaitsOnAFreshCount(t *testing.T) {
	t.Parallel()
	counts := []int{3, 1, 0}
	recounts := 0
	settled := func(context.Context) (bool, error) {
		n := counts[min(recounts, len(counts)-1)]
		recounts++
		return n == 0, nil
	}
	idle := func() bool { return false }
	if err := drainWait(t.Context(), time.Minute, time.Millisecond, idle, settled); err != nil {
		t.Fatal(err)
	}
	if recounts != 3 {
		t.Fatalf("%d fresh counts, want the drain to wait until the third found the queue empty", recounts)
	}
	// Never empty: the limit ends it.
	never := func(context.Context) (bool, error) { return false, nil }
	start := time.Now()
	if err := drainWait(t.Context(), 50*time.Millisecond, time.Millisecond, idle, never); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d < 50*time.Millisecond || d > 5*time.Second {
		t.Fatalf("a queue that never empties drained for %s, want the 50 ms limit", d)
	}
	// Busy: no fresh count is taken while awaited work is known to remain.
	busyFor, recounts := 3, 0
	busy := func() bool { busyFor--; return busyFor >= 0 }
	counted := func(context.Context) (bool, error) { recounts++; return true, nil }
	if err := drainWait(t.Context(), time.Minute, time.Millisecond, busy, counted); err != nil || recounts != 1 {
		t.Fatalf("busy then settled: %v, %d fresh counts; want one, once the work was done", err, recounts)
	}
}
