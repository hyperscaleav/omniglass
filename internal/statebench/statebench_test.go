package statebench

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPercentileIsNearestRank(t *testing.T) {
	s := make([]time.Duration, 100)
	for i := range s {
		s[i] = time.Duration(i+1) * time.Microsecond
	}
	for _, c := range []struct {
		p    float64
		want time.Duration
	}{{0.5, 50 * time.Microsecond}, {0.99, 99 * time.Microsecond}, {1, 100 * time.Microsecond}, {0, time.Microsecond}} {
		if got := Percentile(s, c.p); got != c.want {
			t.Errorf("p%v = %v, want %v", c.p, got, c.want)
		}
	}
	if got := Percentile([]time.Duration{7}, 0.99); got != 7 {
		t.Errorf("one sample p99 = %v, want it", got)
	}
}

func TestSummarizeCountsABatchsRows(t *testing.T) {
	samples := []time.Duration{3 * time.Millisecond, time.Millisecond, 2 * time.Millisecond}
	got := Summarize(samples, time.Second, 100)
	if got.P50Micros != 2000 || got.P99Micros != 3000 || got.OpsPerSec != 300 {
		t.Fatalf("summary = %+v, want p50 2000 us, p99 3000 us, 300 rows/s", got)
	}
	if (Summarize(nil, time.Second, 1) != Summary{}) {
		t.Fatal("no samples should summarize to zero")
	}
}

func TestValueDiffersByIndexAndHoldsItsSize(t *testing.T) {
	a, b := value(64, 1), value(64, 2)
	if len(a) != 64 || string(a) == string(b) {
		t.Fatalf("value(64, 1) and value(64, 2) = %x, %x; want 64 bytes each, different", a, b)
	}
}

func TestEveryResultNamesADeclaredHomeAndOp(t *testing.T) {
	homes, ops := map[string]bool{}, map[string]bool{}
	for _, h := range Homes() {
		if h.Durability == "" || h.SurvivesServerRestart == "" || h.SurvivesNATSRestart == "" ||
			h.VisibleToReplicas == "" || h.Consistency == "" || h.CostDriver == "" {
			t.Errorf("home %s leaves a column empty: %+v", h.ID, h)
		}
		homes[h.ID] = true
	}
	for _, o := range Ops() {
		ops[o.ID] = true
	}
	for _, id := range []string{HomePostgres, HomeFileR1, HomeFileSyncR1, HomeMemoryR1, HomeFileR3, HomeProcess} {
		if !homes[id] {
			t.Errorf("home %s is measured but not declared", id)
		}
	}
	for _, id := range []string{OpUpsert, OpUpsertBatch, OpGet, OpPut, OpCAS, OpPublish, OpFetch} {
		if !ops[id] {
			t.Errorf("op %s is measured but not described", id)
		}
	}
}

// TestRunWritesAReport runs the whole bench at a tiny count against a real
// Postgres container and embedded NATS (R1 and a 3-node R3), and reads the
// JSON back: every home and op it declares has a row at every size.
func TestRunWritesAReport(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a Postgres container and a 3-node NATS cluster")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	s := Settings{Iterations: 20, Warmup: 2, Keys: 40, Batch: 4, ValueSizes: []int{64}, MemoryRun: 10}
	rep, err := Run(ctx, Config{Settings: s, Dir: t.TempDir(), Now: time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC), Log: testLog{t}})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "state-bench.json")
	if err := WriteJSON(path, rep); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var got Report
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatalf("report is not valid JSON: %v", err)
	}
	if got.Date != "2026-12-05" || got.Versions.Postgres == "" || got.Versions.NATSServer == "" || got.Host.Cores < 1 {
		t.Fatalf("report header = %+v %+v %+v, want the date, both versions and the host", got.Date, got.Versions, got.Host)
	}
	if got.Versions.PostgresSettings["fsync"] != "on" || got.Versions.PostgresSettings["synchronous_commit"] != "on" {
		t.Fatalf("postgres settings = %v, want fsync and synchronous_commit on", got.Versions.PostgresSettings)
	}
	want := map[string]bool{}
	for _, k := range []string{
		"postgres/upsert", "postgres/upsert-batch", "postgres/get",
		"jetstream-file-r1/put", "jetstream-file-r1/get", "jetstream-file-r1/cas", "jetstream-file-r1/publish", "jetstream-file-r1/fetch",
		"jetstream-file-sync-r1/put", "jetstream-file-sync-r1/cas", "jetstream-file-sync-r1/publish", "jetstream-file-sync-r1/fetch",
		"jetstream-memory-r1/put", "jetstream-memory-r1/get", "jetstream-memory-r1/cas", "jetstream-memory-r1/publish", "jetstream-memory-r1/fetch",
		"jetstream-file-r3/put", "jetstream-file-r3/get", "jetstream-file-r3/cas", "jetstream-file-r3/publish", "jetstream-file-r3/fetch",
		"process-memory/put", "process-memory/get",
	} {
		want[k] = true
	}
	for _, r := range got.Results {
		k := r.Home + "/" + r.Op
		if !want[k] {
			t.Errorf("unexpected row %s", k)
		}
		delete(want, k)
		if r.P50Micros <= 0 || r.P99Micros < r.P50Micros || r.OpsPerSec <= 0 {
			t.Errorf("%s = %+v, want a positive p50, p99 at least p50 and a throughput", k, r.Summary)
		}
		if r.Home == HomePostgres && r.Op != OpGet && (r.BytesPerOp == nil || *r.BytesPerOp <= 0 || r.BytesKind != "wal") {
			t.Errorf("%s wrote no WAL bytes: %+v", k, r.BytesPerOp)
		}
	}
	for k := range want {
		t.Errorf("missing row %s", k)
	}
}

// testLog sends the run's progress to the test log.
type testLog struct{ t *testing.T }

func (l testLog) Write(p []byte) (int, error) {
	l.t.Log(strings.TrimRight(string(p), "\n"))
	return len(p), nil
}
