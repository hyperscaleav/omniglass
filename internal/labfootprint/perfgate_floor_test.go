package labfootprint

import (
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/closedloop"
)

const websocketP95 = "endpoint_latency_p95_ms/websocket"

// websocketRuns is one clean run a value, each with that websocket p95 in ms.
func websocketRuns(p95 ...float64) []ScaleReport {
	return runsWith(len(p95), func(i int, r *ScaleReport) {
		r.Endpoints.Protocols = append(r.Endpoints.Protocols, closedloop.EndpointProtocol{
			Protocol: "websocket", Latency: closedloop.Quantiles{P95: p95[i]}})
	})
}

// The set that was refused while regenerating the 300 baseline (#3142): the
// websocket p95 runs differ by 0.012 ms around 0.05 ms, which is timing
// noise on the host, so the baseline is written and a check of the same runs
// passes.
func TestBaselineAcceptsTinyLatencyNoise(t *testing.T) {
	runs := websocketRuns(0.05, 0.05, 0.062)
	base, err := GenerateBaseline(gateInputs(), runs, nil)
	if err != nil {
		t.Fatalf("GenerateBaseline: %v", err)
	}
	if f := figureNamed(t, ComparePerf(base, runs, nil), websocketP95); f.Status != PerfPass {
		t.Fatalf("figure %s (%s), want pass", f.Status, f.Note)
	}
}

// The floor does not loosen the gate past it: a tiny latency that doubles
// still fails, and runs that spread past the floor still refuse a baseline.
func TestTinyLatencyMovePastTheFloorIsStillRefused(t *testing.T) {
	base := baselineOf(t, websocketRuns(0.046, 0.046, 0.046))
	cases := []struct {
		name string
		p95  float64
		want PerfStatus
	}{
		{"inside the floor", 0.062, PerfPass},
		{"doubled", 0.092, PerfFail},
		{"fell past the floor", 0.022, PerfImproved},
	}
	for _, c := range cases {
		f := figureNamed(t, ComparePerf(base, websocketRuns(c.p95, c.p95, c.p95), nil), websocketP95)
		if f.Status != c.want {
			t.Errorf("%s: figure %s (%s), want %s", c.name, f.Status, f.Note, c.want)
		}
	}
	_, err := GenerateBaseline(gateInputs(), websocketRuns(0.046, 0.046, 0.076), nil)
	if err == nil || !strings.Contains(err.Error(), websocketP95) {
		t.Errorf("a 0.03 ms spread: err %v, want a refusal naming %s", err, websocketP95)
	}
}

// Where the floor is what a figure gates at, the verdict says so in ms
// rather than naming a percent that was not applied.
func TestPerfTableNamesTheFloorWhereItApplies(t *testing.T) {
	base := baselineOf(t, websocketRuns(0.046, 0.046, 0.046))
	v := ComparePerf(base, websocketRuns(0.092, 0.092, 0.092), nil)
	if f := figureNamed(t, v, websocketP95); !strings.Contains(f.Note, "past its 0.02 ms floor") {
		t.Errorf("note %q, want it to name the floor", f.Note)
	}
	var out strings.Builder
	v.WriteTable(&out)
	for _, line := range strings.Split(out.String(), "\n") {
		switch {
		case strings.Contains(line, websocketP95) && !strings.Contains(line, "0.02 ms"):
			t.Errorf("websocket row does not show the floor: %s", line)
		case strings.Contains(line, "endpoint_latency_p95_ms/http") && !strings.Contains(line, "20%"):
			t.Errorf("a 12 ms figure does not show its percent: %s", line)
		}
	}
	if !strings.Contains(out.String(), websocketP95) {
		t.Fatalf("no websocket row in:\n%s", out.String())
	}
}
