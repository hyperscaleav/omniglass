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

// projectorRig is a seeded store with one projector (#3175).
type projectorRig struct {
	t   *testing.T
	ctx context.Context
	gw  *storage.PG
	all scope.Set
	ids map[string]string
}

func newProjectorRig(t *testing.T) *projectorRig {
	t.Helper()
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, storagetest.NewDSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	r := &projectorRig{t: t, ctx: ctx, gw: gw, all: scope.Set{All: true}, ids: map[string]string{}}
	product := storagetest.MintProduct(t, ctx, gw, "projector").Name
	c, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "projector-1", ProductName: &product}, r.all, r.all, r.all, r.all, r.all)
	if err != nil {
		t.Fatal(err)
	}
	r.ids["projector-1"] = c.ID
	bindOfficialRules(t, gw, product)
	return r
}

func (r *projectorRig) land(ownerKind, owner, key, value string) {
	r.t.Helper()
	if err := insertProperties(r.ctx, r.gw, []storage.PropertySampleWrite{{OwnerKind: ownerKind, OwnerID: r.ids[owner], Key: key,
		Value: value, TS: time.Now().UTC()}}); err != nil {
		r.t.Fatal(err)
	}
}

// The lamp and filter rules (#3175) judge what the projector reports of
// itself: under a tenth of its rated life left, and its filter due.
func TestTheLampAndFilterRulesJudgeTheProjectorsOwnReadings(t *testing.T) {
	t.Parallel()
	r := newProjectorRig(t)
	count := func(rule string) int {
		t.Helper()
		as, err := r.gw.ListAlarms(r.ctx, "projector-1", storage.AlarmFilter{})
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, a := range as {
			if a.RaisedByRule != nil && *a.RaisedByRule == rule {
				n++
			}
		}
		return n
	}
	life := func(v float64) {
		t.Helper()
		if err := r.gw.InsertMetricSamples(r.ctx, storage.PushWriter(), []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: r.ids["projector-1"],
			Key: "light-source-life", Value: v, Source: "test", TS: time.Now()}}); err != nil {
			t.Fatal(err)
		}
	}
	life(0.38)
	if count("light-source-worn") != 0 {
		t.Fatal("38% of its life left raised light-source-worn")
	}
	life(0.03)
	if count("light-source-worn") != 1 {
		t.Fatal("3% of its life left did not raise light-source-worn")
	}
	life(1)
	if count("light-source-worn") != 0 {
		t.Fatal("a new light source did not clear light-source-worn")
	}
	r.land("component", "projector-1", "filter-state", "due")
	if count("filter-due") != 1 {
		t.Fatal("a filter due did not raise filter-due")
	}
	r.land("component", "projector-1", "filter-state", "clean")
	if count("filter-due") != 0 {
		t.Fatal("a cleaned filter did not clear filter-due")
	}
}
