package storage

import "testing"

// A published gate holds a planned disruption when it carries a disrupted
// reason naming a command (#2927). Whether a refusal beside it still alarms is
// endpointHeld's to judge, by what the endpoint last read (ADR-4062).
func TestPlannedDisruption(t *testing.T) {
	t.Parallel()
	const at = "2026-12-02T20:00:00Z"
	cases := []struct {
		name, gate string
		command    int64
		ok         bool
	}{
		{"disrupted alone", "disrupted " + at + " command-7", 7, true},
		{"disrupted with unreachable after it", "disrupted " + at + " command-7;unreachable " + at + " probe-1", 7, true},
		{"a refusal beside it", "authenticated auth fp-1;disrupted " + at + " command-7", 7, true},
		{"unreachable alone", "unreachable " + at + " probe-1", 0, false},
		{"upstream alone", "upstream " + at + " 3f9c", 0, false},
		{"none", "none", 0, false},
		{"never published", "", 0, false},
		{"disrupted naming no command", "disrupted " + at + " probe-1", 0, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got, ok := plannedDisruption(c.gate); got != c.command || ok != c.ok {
				t.Fatalf("plannedDisruption(%q) = %d, %v; want %d, %v", c.gate, got, ok, c.command, c.ok)
			}
		})
	}
}
