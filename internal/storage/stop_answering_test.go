package storage_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/collection/probekeys"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// stopAnswering has comp's probe read down and returns the "Reachability lost"
// alarm it opens, as an outage does in a real fleet: one component's alarm
// causes another's only when their rules read the values a defined cause names
// (ADR-3737), so a hand-raised alarm cannot stand in for an outage. The shipped
// rule waits 15 s before it fires; here it is bound to fire at once, or, where the fixture bound it already,
// swept a minute on.
func stopAnswering(t testing.TB, ctx context.Context, gw *storage.PG, comp string) *storage.Alarm {
	t.Helper()
	err := storage.ExportBindRule(ctx, gw, "reachability-lost", storage.EventRuleBindingSpec{Component: comp,
		Overrides: storage.EventRuleOverrides{FireSustain: new(time.Duration(0))}})
	bound := errors.Is(err, storage.ErrEventRuleBindingExists)
	if err != nil && !bound {
		t.Fatalf("bind reachability-lost to %s: %v", comp, err)
	}
	readsReachable(t, ctx, gw, comp, "down")
	if bound {
		if err := gw.SweepEventRules(ctx, time.Now().Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	as, err := gw.ListAlarms(ctx, comp, storage.AlarmFilter{})
	if err != nil {
		t.Fatal(err)
	}
	for i := range as {
		if as[i].RaisedByRule != nil && *as[i].RaisedByRule == "reachability-lost" {
			return &as[i]
		}
	}
	t.Fatalf("%s read down and opened no reachability alarm", comp)
	return nil
}

// readsReachable lands one reading of comp's probe, up or down.
func readsReachable(t testing.TB, ctx context.Context, gw *storage.PG, comp, value string) {
	t.Helper()
	if err := insertProperties(ctx, gw, []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: comp,
		Key: probekeys.EndpointReachable, Instance: "tcp", Value: value, TS: time.Now().UTC()}}); err != nil {
		t.Fatal(err)
	}
}
