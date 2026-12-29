package collection

import (
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/obsstat"
)

// A poll run counts once under the protocol its endpoint's transport speaks:
// a TLS transport under its plain one, and a transport with no protocol in
// the lab (icmp, serial) nowhere.
func TestAPollRunCountsUnderItsProtocol(t *testing.T) {
	tally := NewRequestTally()
	tally.PollRan("http", 10*time.Millisecond)
	tally.PollRan("https", 10*time.Millisecond)
	tally.PollRan("ssh", 10*time.Millisecond)
	tally.PollRan("icmp", 10*time.Millisecond)

	got := map[string]uint64{}
	for _, p := range tally.Snapshot(time.Now()).PollRuns {
		for _, n := range p.Latency {
			got[p.Transport] += n
		}
	}
	if len(got) != 2 || got["http"] != 2 || got["ssh"] != 1 {
		t.Fatalf("poll runs = %v, want http 2 and ssh 1", got)
	}
	want := obsstat.LatencyBucket(10_000)
	if h := tally.Snapshot(time.Now()).PollRuns[0].Latency; len(h) != want+1 {
		t.Fatalf("histogram holds %d buckets, want the 10 ms run in bucket %d", len(h), want)
	}
	var none *RequestTally
	none.PollRan("http", time.Millisecond)
}
