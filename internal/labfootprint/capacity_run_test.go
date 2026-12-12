package labfootprint

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestCapacitySamples(t *testing.T) {
	for _, c := range []struct {
		window, every time.Duration
		want          int
	}{{30 * time.Minute, 30 * time.Second, 60}, {2 * time.Minute, 30 * time.Second, 4}, {45 * time.Second, 30 * time.Second, 1}, {10 * time.Second, 30 * time.Second, 0}, {time.Minute, 0, 0}} {
		if got := CapacitySamples(c.window, c.every); got != c.want {
			t.Errorf("%s/%s = %d, want %d", c.window, c.every, got, c.want)
		}
	}
}

func TestCapacityRunArgs(t *testing.T) {
	cfg := CapacityConfig{Scenario: "university", Systems: 25, ReadyTimeout: time.Minute, Image: "img:x"}
	got := strings.Join(capacityRunArgs(cfg, "/r", 7), " ")
	for _, want := range []string{"--scenario university", "--systems 25", "--while-pid 7", "--image img:x", "--ready-file /r", "--project " + CapacityProject} {
		if !strings.Contains(got, want) {
			t.Errorf("%q lacks %q", got, want)
		}
	}
	cfg.Systems = 0
	args := capacityRunArgs(cfg, "/r", 7)
	if !slices.Contains(args, "empty") || !slices.Contains(args, "--ephemeral") || slices.Contains(args, "--systems") {
		t.Errorf("size 0 is the empty install, throwaway, with no --systems: %v", args)
	}
}
