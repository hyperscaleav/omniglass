package devseed_test

import (
	"context"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/devseed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

// seededSamples counts the server's seeded samples of every key the history
// writes, per key and instance, over the last two hours before now.
func seededSamples(t *testing.T, ctx context.Context, gw storage.Gateway, serverID string) map[[2]string]int {
	t.Helper()
	got := map[[2]string]int{}
	for _, key := range devseed.PlatformHistoryKeys() {
		samples, err := gw.ListMetricSeries(ctx, "component", serverID, key, 2*time.Hour, 10000)
		if err != nil {
			t.Fatalf("read %s: %v", key, err)
		}
		for _, s := range samples {
			if s.Source == "devseed" {
				got[[2]string{key, s.Instance}]++
			}
		}
	}
	return got
}

// Seeded platform history (#1790) lands an hour of the server's own figures on
// its platform component, a sample a minute for each key and instance the
// panels read, so a capture of platform health draws full lines. A second run
// writes nothing: the history is its own sentinel.
func TestSeedPlatformHistoryLandsAnHourOncePerSeries(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, devseed.BootSeededDSN(t), devseed.SecretProvider())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	now := time.Now()
	if err := devseed.SeedPlatformHistory(ctx, gw, "server", now); err != nil {
		t.Fatalf("seed platform history: %v", err)
	}
	serverID, err := gw.EnsureServerComponent(ctx, "server")
	if err != nil {
		t.Fatal(err)
	}
	first := seededSamples(t, ctx, gw, serverID)
	status, err := gw.RetentionStatus(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := devseed.PlatformHistorySeries(status, now)
	if len(want) == 0 {
		t.Fatal("the history names no series")
	}
	for _, s := range want {
		if n := first[s]; n != devseed.PlatformHistoryMinutes {
			t.Errorf("%s %q: %d seeded samples, want %d", s[0], s[1], n, devseed.PlatformHistoryMinutes)
		}
	}
	if err := devseed.SeedPlatformHistory(ctx, gw, "server", now.Add(5*time.Minute)); err != nil {
		t.Fatalf("seed platform history again: %v", err)
	}
	second := seededSamples(t, ctx, gw, serverID)
	for s, n := range second {
		if n != first[s] {
			t.Errorf("%s %q: a second run moved its seeded samples from %d to %d, want none added", s[0], s[1], first[s], n)
		}
	}
}

// The seeded hour's sizes end on the database as it stands once the rest of
// the hour has landed, so the thousands of rows the history itself writes are
// in the figure and the server's next live sample draws no cliff up from it
// (#1790). Measured before the seed, the metric table ends lower than that.
func TestSeedPlatformHistoryEndsTheSizesAfterItsOwnRows(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, devseed.BootSeededDSN(t), devseed.SecretProvider())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	before, err := gw.RetentionStatus(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := devseed.SeedPlatformHistory(ctx, gw, "server", time.Now()); err != nil {
		t.Fatalf("seed platform history: %v", err)
	}
	serverID, err := gw.EnsureServerComponent(ctx, "server")
	if err != nil {
		t.Fatal(err)
	}
	samples, err := gw.ListMetricSeries(ctx, "component", serverID, writerclass.TableBytes, 2*time.Hour, 10000)
	if err != nil {
		t.Fatal(err)
	}
	var newest storage.MetricSample
	for _, s := range samples {
		if s.Source == "devseed" && s.Instance == "metric" && s.TS.After(newest.TS) {
			newest = s
		}
	}
	if newest.TS.IsZero() {
		t.Fatal("no seeded metric table size")
	}
	if newest.Value <= float64(before.TableBytes["metric"]) {
		t.Fatalf("the hour ends the metric table at %v bytes, want above the %d measured before the history's own rows landed",
			newest.Value, before.TableBytes["metric"])
	}
}

// A seed that is not asked for platform history writes none: the world and
// its training scene land no sample on any platform component, so a learner's
// lab reads only what its own server measured.
func TestFleetSeedWritesNoPlatformHistory(t *testing.T) {
	t.Parallel()
	ctx, gw, conn := openSeededGateway(t)
	if _, err := devseed.SeedPlan(ctx, gw, "", corporatePlan(t, 20), devseed.PlanOptions{Endpoints: true, Scene: "training"}); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := conn.QueryRow(ctx, `
		select count(*) from metric m
		join metric_series s on s.id = m.series_id
		where s.component_id in (select platform_component_id from platform_server)
		   or s.component_id in (select platform_component_id from outpost)`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("the world seed wrote %d samples on platform components, want none", n)
	}
}
