package evalbench

import (
	"context"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// TestThePlatformFleetGoesDownAndComesBack runs a small fleet whose platform
// fills a slot on every system (#3756): its outage reaches every system, its
// return clears every one, and a system it serves is edited throughout. The
// second candidate runs on a copy of the same fleet, so the outage is the run's
// and not the fleet's.
func TestThePlatformFleetGoesDownAndComesBack(t *testing.T) {
	// Serial: a wall-clock run, paced to the second.
	if testing.Short() {
		t.Skip("starts a Postgres container and runs on the wall clock")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	cfg := DefaultConfig()
	cfg.Systems, cfg.SimSeconds, cfg.DrainLimit, cfg.Platform = 20, 40, 30, true
	cfg.SweepEvery, cfg.sustainCap, cfg.platformWait = 1, time.Second, time.Minute
	cfg.Stream.Cadence, cfg.Stream.ChangeEvery = 3, 3
	cfg.Candidates = []string{storage.EvaluatorNames()[0], kickedCandidate}
	cfg.Now, cfg.Log = time.Now(), testLog{t}
	rep, err := Run(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if p := rep.Fleet.Platform; p == nil || p.Systems != 20 || p.LinkMs.N != 20 || p.SlotFillMs.N == 0 {
		t.Fatalf("the platform fleet = %+v, want a slot filled on 20 systems by 20 links", p)
	}
	for _, c := range rep.Candidates {
		p := c.Platform
		if p == nil {
			t.Fatalf("%s: no outage was timed", c.Name)
		}
		if p.Down.Reached != 20 || p.Up.Reached != 20 {
			t.Errorf("%s: the outage reached %d systems and its end %d, want all 20 twice", c.Name, p.Down.Reached, p.Up.Reached)
		}
		if p.EditsBefore.N == 0 || p.EditsDuring.N == 0 {
			t.Errorf("%s: %d edits before and %d during, want some of each", c.Name, p.EditsBefore.N, p.EditsDuring.N)
		}
	}
}

func TestThePlatformFleetNeedsTheWallClock(t *testing.T) {
	t.Parallel()
	for name, set := range map[string]func(*Config){
		"a simulated clock": func(c *Config) { c.Clock = ClockSim },
		"capacity steps":    func(c *Config) { c.CapacitySteps = []int{10} },
		"paces":             func(c *Config) { c.SaturatePaces = []float64{1} },
	} {
		cfg := DefaultConfig()
		cfg.Platform = true
		set(&cfg)
		if _, err := Run(context.Background(), cfg); err == nil {
			t.Errorf("%s: the run started", name)
		}
	}
}
