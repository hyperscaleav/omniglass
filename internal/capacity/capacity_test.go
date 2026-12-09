package capacity

import (
	"math"
	"testing"
)

func TestUtilization(t *testing.T) {
	cases := []struct {
		name    string
		a, s    float64
		workers int
		want    float64
	}{
		{"idle", 0, 0.01, 4, 0},
		{"half", 100, 0.02, 4, 0.5},
		{"exactly saturated", 200, 0.02, 4, 1},
		{"over saturated", 400, 0.02, 4, 2},
		{"negative arrival is nothing measured", -5, 0.02, 4, 0},
		{"NaN service is nothing measured", 10, math.NaN(), 4, 0},
		{"no workers no load", 0, 0.02, 0, 0},
		{"no workers with load", 1, 0.02, 0, math.Inf(1)},
		{"negative workers with load", 1, 0.02, -1, math.Inf(1)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := Utilization(c.a, c.s, c.workers)
			if got != c.want && math.Abs(got-c.want) > 1e-12 {
				t.Fatalf("Utilization(%v,%v,%d) = %v, want %v", c.a, c.s, c.workers, got, c.want)
			}
		})
	}
}

func TestHeadroom(t *testing.T) {
	cases := []struct{ u, want float64 }{
		{0, 1}, {0.25, 0.75}, {1, 0}, {2, 0}, {math.Inf(1), 0}, {math.NaN(), 0}, {-0.5, 1.5},
	}
	for _, c := range cases {
		if got := Headroom(c.u); got != c.want {
			t.Errorf("Headroom(%v) = %v, want %v", c.u, got, c.want)
		}
	}
}

func TestQueueReading(t *testing.T) {
	r := QueueReading{Queue: QueueIngest, ArrivalPerSecond: 40, ServiceSeconds: 0.01, Workers: 4}
	if got := r.Utilization(); math.Abs(got-0.1) > 1e-12 {
		t.Fatalf("Utilization = %v, want 0.1", got)
	}
	if !r.AboveFloor() {
		t.Fatal("0.1 is at the floor and must count as above it")
	}
	r.ArrivalPerSecond = 39
	if r.AboveFloor() {
		t.Fatal("0.0975 is below the floor")
	}
}

func TestEvaluationQueue(t *testing.T) {
	if got := EvaluationQueue(""); got != QueueEvaluation {
		t.Errorf("empty kind = %q", got)
	}
	if got := EvaluationQueue("threshold"); got != "evaluation:threshold" {
		t.Errorf("threshold = %q", got)
	}
}

func TestMeasuredAndNotMeasuredDisjoint(t *testing.T) {
	seen := map[Queue]bool{}
	for _, q := range Measured() {
		seen[q] = true
	}
	if len(seen) != 5 {
		t.Fatalf("want five measured queues, got %d", len(seen))
	}
	for _, q := range NotMeasured() {
		if seen[q] {
			t.Errorf("%q is both measured and not measured", q)
		}
	}
}

func TestPollVolumeSamplesPerSecond(t *testing.T) {
	got, ok := PollVolume{SamplesPerPoll: 12, PollsPerSecond: 0.5, State: PollObserved}.SamplesPerSecond()
	if !ok || got != 6 {
		t.Errorf("observed = %v, %v", got, ok)
	}
	if _, ok := (PollVolume{PollsPerSecond: 0.5, State: PollNeverPolled}).SamplesPerSecond(); ok {
		t.Error("a never-polled task must report unknown, not zero")
	}
}
