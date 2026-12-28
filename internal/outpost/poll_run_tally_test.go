package outpost

import (
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/obsstat"
)

// Every poll run the report counts is also timed into the tally the lab
// reads, under its task's protocol, so a slow run shows there as slow.
func TestARunIsTimedIntoTheTally(t *testing.T) {
	t.Parallel()
	report := newCollectionReport(time.Minute, 0, gateT0)
	report.requests = collection.NewRequestTally()
	task := collection.TaskSpec{EndpointID: "ep", Transport: "snmp"}
	report.ran(task, measureRun(func() { time.Sleep(50 * time.Millisecond) }), false)

	runs := report.requests.Snapshot(time.Now()).PollRuns
	if len(runs) != 1 || runs[0].Transport != "snmp" {
		t.Fatalf("poll runs = %+v, want one snmp row", runs)
	}
	if ms := obsstat.LatencyQuantile(runs[0].Latency, 0.95) / 1000; ms < 45 {
		t.Fatalf("p95 = %v ms, want the 50 ms run", ms)
	}
}
