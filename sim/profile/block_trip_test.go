package profile

import (
	"fmt"
	"testing"

	"github.com/hyperscaleav/omniglass/sim/spec/spectest"
)

func TestATripSaysEachCrossingOnce(t *testing.T) {
	b := benchOf(t, `      steps:
        - { use: trip, with: { name: heat, of: status.n, above: 30, below: 20, starts: hot, ends: cool } }
      events:
        - { name: log, on: [hot], data: { text: { text: too hot } } }
        - { name: log, on: [cool], data: { text: { text: fine } } }
`)
	hot, cool := `log {"text":"too hot"}`, `log {"text":"fine"}`
	for i, step := range []struct {
		n    float64
		want []string
	}{{10, nil}, {30, nil}, {30.1, []string{hot}}, {31, nil}, {25, nil}, {31, nil}, {20, []string{cool}}, {10, nil}, {40, []string{hot}}} {
		_ = b.Write("status.n", step.n)
		if got := b.turn(spectest.IdleRoom()); fmt.Sprint(got) != fmt.Sprint(step.want) {
			t.Errorf("step %d, %v: said %q, want %q", i, step.n, got, step.want)
		}
	}
}

func TestATripRefusesLinesAndNamesThatCannotWork(t *testing.T) {
	const with = "      steps:\n        - { use: trip, with: { name: heat, of: status.n, "
	refusedBlock(t, with+"above: 1, below: 2, starts: hot, ends: cool } }\n", "below should not be over above")
	refusedBlock(t, with+"above: 2, below: 1, starts: hot, ends: hot } }\n", "starts and ends should be two different names")
	refusedBlock(t, with+"above: 2, below: 1, starts: event, ends: cool } }\n", "starts cannot be event: the block keeps a note of that name")
	refusedBlock(t, "      steps:\n        - { use: trip, with: { name: too hot, of: status.n, above: 2, below: 1, starts: hot, ends: cool } }\n",
		`"name" should be one word of letters, digits and _, not "too hot"`)
}

// A turn it sat out would leave what it said last, to be sent again.
func TestATripCannotHaveAWhen(t *testing.T) {
	refusedBlock(t, "      steps:\n        - { use: trip, when: status.on, with: { name: heat, of: status.n, above: 2, below: 1, starts: hot, ends: cool } }\n",
		"the trip block says what happened each turn, so it cannot have a when")
}
