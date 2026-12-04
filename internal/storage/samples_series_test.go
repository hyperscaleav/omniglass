package storage_test

import (
	"context"
	"github.com/jackc/pgx/v5"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// The first timeseries reads (#794): the samples BEHIND the effective reads'
// latest value, raw and capped, newest first. One shape for both owner arcs.
func TestListMetricSeries(t *testing.T) {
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
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "probe-1"}, all, all, all, all, all); err != nil {
		t.Fatalf("create component: %v", err)
	}
	now := time.Now().UTC()
	if err := insertMetrics(ctx, gw, []storage.MetricSampleWrite{
		{OwnerKind: "component", OwnerID: "probe-1", Key: "icmp-rtt-avg", Instance: "icmp", Value: 5.0, Source: "t", TS: now.Add(-3 * time.Hour)},
		{OwnerKind: "component", OwnerID: "probe-1", Key: "icmp-rtt-avg", Instance: "icmp", Value: 6.1, Source: "t", TS: now.Add(-1 * time.Minute)},
		{OwnerKind: "component", OwnerID: "probe-1", Key: "icmp-rtt-avg", Instance: "icmp", Value: 5.5, Source: "t", TS: now.Add(-30 * time.Hour)},
		{OwnerKind: "component", OwnerID: "probe-1", Key: "tcp-connect-time", Instance: "icmp", Value: 9.9, Source: "t", TS: now},
	}); err != nil {
		t.Fatalf("insert samples: %v", err)
	}

	got, err := gw.ListMetricSeries(ctx, "component", "probe-1", "icmp-rtt-avg", 24*time.Hour, 100)
	if err != nil {
		t.Fatalf("list series: %v", err)
	}
	if len(got) != 2 || got[0].Value != 6.1 || got[1].Value != 5.0 {
		t.Fatalf("series = %+v, want the two in-window rtt samples newest first, never the other key or the out-of-window row", got)
	}

	// The cap keeps the newest rows.
	capped, err := gw.ListMetricSeries(ctx, "component", "probe-1", "icmp-rtt-avg", 24*time.Hour, 1)
	if err != nil {
		t.Fatalf("capped: %v", err)
	}
	if len(capped) != 1 || capped[0].Value != 6.1 {
		t.Fatalf("capped = %+v", capped)
	}
}

// The property mirror: the change history behind the effective value.
func TestListPropertySeries(t *testing.T) {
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
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "probe-2"}, all, all, all, all, all); err != nil {
		t.Fatalf("create component: %v", err)
	}
	now := time.Now().UTC()
	if err := insertProperties(ctx, gw, []storage.PropertySampleWrite{
		{OwnerKind: "component", OwnerID: "probe-2", Key: "firmware-version", Value: "2.1.0", Source: "collection", TS: now.Add(-2 * time.Hour)},
		{OwnerKind: "component", OwnerID: "probe-2", Key: "firmware-version", Value: "2.1.4", Source: "collection", TS: now.Add(-1 * time.Hour)},
	}); err != nil {
		t.Fatalf("insert samples: %v", err)
	}
	got, err := gw.ListPropertySeries(ctx, "component", "probe-2", "firmware-version", 24*time.Hour, 100)
	if err != nil {
		t.Fatalf("list property series: %v", err)
	}
	if len(got) != 2 || got[0].Value != "2.1.4" || got[1].Value != "2.1.0" {
		t.Fatalf("series = %+v, want the change history newest first", got)
	}
}

// A range pages newest to oldest, every sample exactly once (#3111): samples
// sharing one instant (two instances) are not lost or repeated at a page edge,
// the range bounds hold, and a range older than 30 days reads within a type's
// own retention.
func TestListMetricSeriesRangePages(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("seed: %v", err)
	}
	all := scope.Set{All: true}
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "pager-1"}, all, all, all, all, all); err != nil {
		t.Fatalf("create component: %v", err)
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, `update metric_type set retention_days = 90 where name = 'icmp-rtt-avg'`); err != nil {
		t.Fatalf("lengthen retention: %v", err)
	}

	base := time.Now().UTC().Truncate(time.Second).Add(-2 * time.Hour)
	var evs []storage.MetricSampleWrite
	for i := 0; i < 40; i++ {
		ts := base.Add(-time.Duration(i) * time.Minute)
		evs = append(evs, storage.MetricSampleWrite{OwnerKind: "component", OwnerID: "pager-1", Key: "icmp-rtt-avg", Instance: "a", Value: float64(i), Source: "t", TS: ts})
		if i%3 == 0 { // a second instance on the same instant
			evs = append(evs, storage.MetricSampleWrite{OwnerKind: "component", OwnerID: "pager-1", Key: "icmp-rtt-avg", Instance: "b", Value: float64(1000 + i), Source: "t", TS: ts})
		}
	}
	old := base.Add(-45 * 24 * time.Hour)
	evs = append(evs, storage.MetricSampleWrite{OwnerKind: "component", OwnerID: "pager-1", Key: "icmp-rtt-avg", Instance: "a", Value: -1, Source: "t", TS: old})
	if err := insertMetrics(ctx, gw, evs); err != nil {
		t.Fatalf("insert: %v", err)
	}

	walk := func(r storage.SeriesRange) []storage.MetricSample {
		var got []storage.MetricSample
		for pages := 0; pages < 100; pages++ {
			page, err := gw.ListMetricSeriesRange(ctx, "component", "pager-1", "icmp-rtt-avg", r)
			if err != nil {
				t.Fatalf("page: %v", err)
			}
			got = append(got, page...)
			if r.After = storage.NextAfter(page, r.After, r.Limit); r.After == nil {
				return got
			}
		}
		t.Fatal("paging did not end")
		return nil
	}
	seen := func(got []storage.MetricSample) map[string]int {
		m := map[string]int{}
		for _, s := range got {
			m[s.Instance+"@"+s.TS.Format(time.RFC3339Nano)]++
		}
		return m
	}

	// Every sample of the last day, 7 to a page (a page edge falls inside a
	// shared instant), once each and newest first.
	got := walk(storage.SeriesRange{From: base.Add(-24 * time.Hour), To: base.Add(time.Hour), Limit: 7})
	if want := 40 + 14; len(got) != want {
		t.Fatalf("paged %d samples, want %d", len(got), want)
	}
	for k, n := range seen(got) {
		if n != 1 {
			t.Errorf("%s served %d times", k, n)
		}
	}
	for i := 1; i < len(got); i++ {
		if got[i].TS.After(got[i-1].TS) {
			t.Fatalf("not newest first at %d: %v after %v", i, got[i].TS, got[i-1].TS)
		}
	}

	// The bounds hold, both inclusive.
	bounded := walk(storage.SeriesRange{From: base.Add(-9 * time.Minute), To: base.Add(-3 * time.Minute), Limit: 4})
	if bounded[0].TS.After(base.Add(-3*time.Minute)) || bounded[len(bounded)-1].TS.Before(base.Add(-9*time.Minute)) {
		t.Fatalf("range bounds broken: %v .. %v", bounded[0].TS, bounded[len(bounded)-1].TS)
	}
	if want := 7 + 3; len(bounded) != want { // minutes 3..9, plus instance b at 3, 6, 9
		t.Fatalf("bounded = %d, want %d", len(bounded), want)
	}

	// A range older than 30 days still reads its sample.
	far := walk(storage.SeriesRange{From: old.Add(-time.Hour), To: old.Add(time.Hour), Limit: 5})
	if len(far) != 1 || far[0].Value != -1 {
		t.Fatalf("old range = %+v, want its one sample", far)
	}
}
