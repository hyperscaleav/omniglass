package storage

import (
	"testing"
	"time"
)

// TestShortestPollEvery: a task baked from a driver carries its one poll's
// schedule at the top of its spec; a spec listing polls carries one per
// poll, and the shortest wins; a spec with none (a reachability task) has no
// cadence.
func TestShortestPollEvery(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		spec string
		want time.Duration
	}{
		{`{"driver":"snmp-generic","function":"scalars","schedule":{"every":"60s"}}`, time.Minute},
		{`{"polls":[{"schedule":{"every":"30s"}},{"schedule":{"every":"10s"}}]}`, 10 * time.Second},
		{`{"schedule":{"every":"5m"},"polls":[{"schedule":{"every":"1m"}}]}`, time.Minute},
		{`{}`, 0},
		{`not json`, 0},
	} {
		if got := shortestPollEvery([]byte(c.spec)); got != c.want {
			t.Errorf("shortestPollEvery(%s) = %v, want %v", c.spec, got, c.want)
		}
	}
}
