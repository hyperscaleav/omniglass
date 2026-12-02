package storage_test

import (
	"context"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// TestInsertMetricSamples proves an observed, component-owned reachability
// sample is written and read back, and that the owner-arc CHECK rejects a
// sample whose owner component does not exist (FK) as a write error.
func TestInsertMetricSamples(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, storagetest.NewDSN(t))
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("seed: %v", err)
	}

	all := scope.Set{All: true}
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "disp-1"}, all, all, all, all, all); err != nil {
		t.Fatalf("create component: %v", err)
	}

	now := time.Now().UTC()
	err = insertMetrics(ctx, gw, []storage.MetricSampleWrite{
		{OwnerKind: "component", OwnerID: "disp-1", Key: "icmp-rtt-avg", Instance: "tcp", Value: 1, Source: "tcp", TS: now},
		{OwnerKind: "component", OwnerID: "disp-1", Key: "tcp-connect-time", Instance: "tcp", Value: 3.2, Source: "tcp", TS: now},
	})
	if err != nil {
		t.Fatalf("insert samples: %v", err)
	}

	dp, err := gw.LatestMetric(ctx, "disp-1", "icmp-rtt-avg")
	if err != nil {
		t.Fatalf("latest metric: %v", err)
	}
	if dp == nil || dp.Value != 1 || dp.Provenance != "observed" {
		t.Fatalf("latest icmp-rtt-avg: want value 1 observed, got %+v", dp)
	}

	// An owner component that does not exist violates the component FK.
	err = insertMetrics(ctx, gw, []storage.MetricSampleWrite{
		{OwnerKind: "component", OwnerID: "ghost", Key: "tcp-connect-time", Instance: "tcp", Value: 0, Source: "tcp", TS: now},
	})
	if err == nil {
		t.Fatal("insert with unknown owner: want error, got nil")
	}
}
