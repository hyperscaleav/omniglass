package storage_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

func metricAt(t *testing.T, f *healthFixture, comp string, v float64, ts time.Time) {
	t.Helper()
	if err := insertMetrics(context.Background(), f.gw, []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: comp,
		Key: "room-temperature", Value: v, TS: ts}}); err != nil {
		t.Fatal(err)
	}
}

func propAt(t *testing.T, f *healthFixture, comp, v string, ts time.Time) {
	t.Helper()
	if err := insertProperties(context.Background(), f.gw, []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: comp,
		Key: "endpoint-reachable", Instance: "tcp", Value: v, TS: ts}}); err != nil {
		t.Fatal(err)
	}
}

func mkComponents(t *testing.T, f *healthFixture, names ...string) {
	t.Helper()
	product := f.bar.Name
	for _, n := range names {
		if _, err := f.gw.CreateComponent(context.Background(), "", storage.ComponentSpec{Name: n, ProductName: &product}, f.all, f.all, f.all, f.all, f.all); err != nil {
			t.Fatal(err)
		}
	}
}

func transitionKinds(p *storage.RulePreview) []string {
	var out []string
	for _, e := range p.Transitions {
		out = append(out, e.ComponentName+":"+e.Kind)
	}
	return out
}

// A rule with hysteresis (fire above 80, clear below 70) starts the window
// from the newest DECISIVE sample before it, not the newest: 85 then 75
// before the window leave it in force, so the 60 inside it is a clear transition,
// as the ingest judged it.
func TestPreviewSeedsFromTheNewestDecisiveSample(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()
	mkComponents(t, f, "hy-1")
	now := time.Now()
	metricAt(t, f, "hy-1", 85, now.Add(-30*time.Hour))
	metricAt(t, f, "hy-1", 75, now.Add(-26*time.Hour))
	metricAt(t, f, "hy-1", 60, now.Add(-2*time.Hour))
	p, err := f.gw.PreviewEventRule(ctx, storage.RulePreviewSpec{SampleKey: "room-temperature", Fire: rules.Criteria{Expr: "value > 80"},
		Clear: &rules.Criteria{Expr: "value < 70"}, Component: "hy-1"}, f.all)
	if err != nil {
		t.Fatal(err)
	}
	if got := transitionKinds(p); len(got) != 1 || got[0] != "hy-1:clear" || len(p.InForce) != 0 || len(p.StateUnknown) != 0 {
		t.Fatalf("transitions %v in force %+v unknown %+v, want one clear and nothing in force", got, p.InForce, p.StateUnknown)
	}
}

// A series with no decisive sample within the lookback starts unknown, and
// says so rather than guessing: its first decisive sample sets the state
// without a transition.
func TestPreviewStateUnknown(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()
	mkComponents(t, f, "un-1")
	now := time.Now()
	propAt(t, f, "un-1", "down", now.Add(-3*time.Hour))
	propAt(t, f, "un-1", "up", now.Add(-2*time.Hour))
	p, err := f.gw.PreviewEventRule(ctx, storage.RulePreviewSpec{SampleKey: "endpoint-reachable", Fire: rules.Criteria{Expr: `value == "down"`},
		Component: "un-1"}, f.all)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.StateUnknown) != 1 || p.StateUnknown[0].ComponentName != "un-1" {
		t.Fatalf("unknown %+v, want un-1/tcp", p.StateUnknown)
	}
	if got := transitionKinds(p); len(got) != 1 || got[0] != "un-1:clear" {
		t.Fatalf("transitions %v, want only the clear after the first decisive sample set the state", got)
	}
}

// A sample that arrives older than its series' newest is history to the
// ingest, which judges nothing by it; the preview walks the same way.
func TestPreviewSkipsLateSamples(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()
	mkComponents(t, f, "late-1")
	base := time.Now().Add(-time.Hour)
	propAt(t, f, "late-1", "up", base.Add(-48*time.Hour)) // a decisive seed: out of force
	propAt(t, f, "late-1", "up", base.Add(20*time.Second))
	propAt(t, f, "late-1", "down", base.Add(10*time.Second)) // late
	p, err := f.gw.PreviewEventRule(ctx, storage.RulePreviewSpec{SampleKey: "endpoint-reachable", Fire: rules.Criteria{Expr: `value == "down"`},
		Component: "late-1"}, f.all)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Transitions) != 0 || len(p.InForce) != 0 {
		t.Fatalf("transitions %v in force %+v, want none: the late down is history", transitionKinds(p), p.InForce)
	}
}

// The selector is applied before anything is read: a one-component selector
// on a fleet with more samples than the cap judges its component whole.
// The cap takes whole series, counted.
func TestPreviewSelectsAndCapsWholeSeries(t *testing.T) {
	// Serial: it lowers a package-level preview cap (a Set*Cap hook), which
	// every parallel test would otherwise see.
	f := newHealthFixture(t)
	ctx := context.Background()
	var names []string
	for i := 0; i < 6; i++ {
		names = append(names, fmt.Sprintf("fl-%d", i))
	}
	mkComponents(t, f, names...)
	now := time.Now()
	for _, n := range names {
		propAt(t, f, n, "down", now.Add(-3*time.Hour))
		propAt(t, f, n, "up", now.Add(-2*time.Hour))
	}
	defer storage.SetRulePreviewRowCap(3)()
	one, err := f.gw.PreviewEventRule(ctx, storage.RulePreviewSpec{SampleKey: "endpoint-reachable", Fire: rules.Criteria{Expr: `value == "down"`},
		Component: "fl-5"}, f.all)
	if err != nil {
		t.Fatal(err)
	}
	if one.Truncated || one.SeriesJudged != 1 || one.SeriesTotal != 1 || len(one.StateUnknown) != 1 {
		t.Fatalf("one component on a big fleet: truncated %v judged %d/%d", one.Truncated, one.SeriesJudged, one.SeriesTotal)
	}
	// With no point it judges every component: six series of 2 rows at a
	// cap of 3 judge one whole, and its component alone is judged.
	two, err := f.gw.PreviewEventRule(ctx, storage.RulePreviewSpec{SampleKey: "endpoint-reachable", Fire: rules.Criteria{Expr: `value == "down"`}}, f.all)
	if err != nil {
		t.Fatal(err)
	}
	if !two.Truncated || two.SeriesJudged != 1 || two.SeriesTotal < 6 || two.OwnersJudged != 1 || two.OwnersTotal < 6 {
		t.Fatalf("six series of 2 rows at a cap of 3: truncated %v judged %d/%d series, %d/%d owners, want 1 judged whole",
			two.Truncated, two.SeriesJudged, two.SeriesTotal, two.OwnersJudged, two.OwnersTotal)
	}
	for _, e := range two.Transitions {
		if e.ComponentName != two.Transitions[0].ComponentName {
			t.Fatalf("transitions from a series past the cap: %v", transitionKinds(two))
		}
	}
}

// Every per-series read is an index probe on the series index, never a scan
// of the lane.
func TestPreviewReadsAreIndexProbes(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()
	if _, err := f.conn.Exec(ctx, "set enable_seqscan = off"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ lane, index, table string }{
		{"property", "property_series_idx", "property"},
		{"metric", "series_id_ts_id_idx", "metric_p"},
	} {
		for _, part := range []string{"instances", "seed", "window"} {
			var args []any
			switch part {
			case "instances":
				args = []any{uuid.NewString(), []string{uuid.NewString(), uuid.NewString()}}
			case "seed":
				args = []any{uuid.NewString(), uuid.NewString(), "tcp", time.Now(), time.Now().Add(-time.Hour), 10}
			default:
				args = []any{uuid.NewString(), uuid.NewString(), "tcp", time.Now(), 10}
			}
			rows, err := f.conn.Query(ctx, "explain "+storage.ExportPreviewSQL(tc.lane, part), args...)
			if err != nil {
				t.Fatalf("explain %s %s: %v", tc.lane, part, err)
			}
			var plan string
			for rows.Next() {
				var line string
				if err := rows.Scan(&line); err != nil {
					t.Fatal(err)
				}
				plan += line + "\n"
			}
			rows.Close()
			if !strings.Contains(plan, tc.index) || strings.Contains(plan, "Seq Scan on "+tc.table+" ") || strings.Contains(plan, "Seq Scan on "+tc.table+"\n") || tc.table == "metric_p" && strings.Contains(plan, "Seq Scan on metric_p") {
				t.Errorf("the %s lane's %s read is not an index probe on %s:\n%s", tc.lane, part, tc.index, plan)
			}
		}
	}
}
