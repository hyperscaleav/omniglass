package storage_test

import (
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A pass serves its marks on several workers at once (#3202): each mark is
// still its own transaction, but a mark's cost is mostly its commit's WAL
// flush and its round trips, which concurrent workers overlap rather than
// pay in series. Every mark is served once, whatever the workers race for.
func TestADrainPassServesMarksOnSeveralWorkersAtOnce(t *testing.T) {
	t.Parallel()
	r := newEvalRig(t)
	if _, err := r.create(storage.CalcRuleSpec{Name: "temp-mean", OwnerKind: rules.OwnerComponent,
		Inputs: []rules.CalcInput{{Alias: "t", Key: "room-temperature"}}, Reduce: rules.CalcReduce{Expr: "avg(t)"}, OutputKey: "avg-temp"}); err != nil {
		t.Fatal(err)
	}
	const owners, workers = 12, 4
	for i := 0; i < owners; i++ {
		c, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: fmt.Sprintf("wk-%02d", i)}, r.all, r.all, r.all, r.all, r.all)
		if err != nil {
			t.Fatal(err)
		}
		if err := r.gw.InsertMetricSamples(r.ctx, storage.PushWriter(), []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: c.ID,
			Key: "room-temperature", Value: float64(i), TS: time.Now()}}); err != nil {
			t.Fatal(err)
		}
	}
	var inFlight, most atomic.Int32
	r.gw.SetCalcServeHook(func(stage string) error {
		if stage != "taken" {
			return nil
		}
		n := inFlight.Add(1)
		for {
			m := most.Load()
			if n <= m || most.CompareAndSwap(m, n) {
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
		inFlight.Add(-1)
		return nil
	})
	d, err := r.gw.DrainCalcPending(r.ctx, 100, workers)
	if err != nil {
		t.Fatal(err)
	}
	if d.Served != owners || d.Deferred != 0 || d.Depth != 0 {
		t.Fatalf("drain = %+v, want %d served, none deferred or left", d, owners)
	}
	if got := most.Load(); got != workers {
		t.Fatalf("at most %d marks were in flight at once, want %d workers busy", got, workers)
	}
	var states int
	if err := r.conn.QueryRow(r.ctx, `select count(*) from calc_rule_state s join calc_rule c on c.id = s.rule_id
		where c.name = 'temp-mean' and s.value is not null`).Scan(&states); err != nil {
		t.Fatal(err)
	}
	if states != owners {
		t.Fatalf("%d owners computed, want %d", states, owners)
	}
}
