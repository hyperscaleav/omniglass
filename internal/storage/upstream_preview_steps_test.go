package storage

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/rules"
)

// The moments a preview evaluates a series at: each of its own samples, and each
// new upstream value from its first own sample on, a value at the moment of
// another sample evaluated once with it.
func TestPreviewStepsMergeTheSeriesAndItsUpstreams(t *testing.T) {
	t.Parallel()
	base := time.Unix(1_000_000, 0)
	at := func(m int) time.Time { return base.Add(time.Duration(m) * time.Minute) }
	smp := func(m int, v any) previewSample { return previewSample{ts: at(m), value: v} }
	amps := rules.UpstreamKey{Type: "power", Key: "outlet-current"}
	link := rules.UpstreamKey{Type: "connection", Key: "link-state"}
	own := []previewSample{smp(2, "on"), smp(5, "off"), smp(5, "on")}
	ups := map[rules.UpstreamKey][]previewSample{
		amps: {smp(1, 1.2), smp(3, 0.1), smp(5, 1.1), smp(7, 0.0)},
		link: {smp(4, "up"), smp(7, "down")},
	}
	var got []string
	for _, s := range previewSteps(own, ups, []string{"power"}) {
		got = append(got, fmt.Sprintf("%d:%v:%v:%v", int(s.ts.Sub(base).Minutes()), s.value, s.upstream.Values[amps], s.upstream.Values[link]))
	}
	want := "2:on:1.2:<nil> 3:on:0.1:<nil> 4:on:0.1:up 5:off:1.1:up 5:on:1.1:up 7:on:0:down"
	if strings.Join(got, " ") != want {
		t.Errorf("steps\n got %s\nwant %s", strings.Join(got, " "), want)
	}
	if len(previewSteps(own, nil, nil)) != 3 {
		t.Errorf("a series that reads no upstream is evaluated at its own samples alone")
	}
}
