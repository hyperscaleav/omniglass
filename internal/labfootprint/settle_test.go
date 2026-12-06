package labfootprint

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/delivery"
)

// On the request path nothing publishes to a stream, so the server gauges no
// stream position (#3302): the settle rests on the outposts' ledger alone. A
// boot whose later batch landed with its resolved reaching past the window has
// every window batch landed or dropped (an outpost holds one batch in flight
// and sends the next only after the commit's reply), so the read settles at its
// first poll and reports figures, with no backlog gauge read at all.
func TestSettleDeliverySettlesOnTheLedgerAloneOverTheRequestPath(t *testing.T) {
	t.Parallel()
	m := func(n, before uint64) delivery.Declared {
		return delivery.Declared{delivery.Metric: {Count: n, Before: before}}
	}
	w := delivery.Window{From: at(0), To: at(600)}
	rs := []delivery.Receipt{receipt("b1", 1, 100, m(10, 0), nil), receipt("b1", 2, 700, m(10, 10), nil)}
	clock := at(900)
	polls := 0
	r := settleReads{
		receipts: func(context.Context) ([]delivery.Receipt, error) { return rs, nil },
		now:      func() time.Time { return clock },
		sleep:    func(context.Context, time.Duration) error { polls++; clock = clock.Add(5 * time.Second); return nil },
	}
	d, err := settleDelivery(context.Background(), w, time.Minute, 5*time.Second, r)
	if err != nil {
		t.Fatal(err)
	}
	if polls != 0 {
		t.Fatalf("polled %d times, want the first poll to settle", polls)
	}
	rep := SummarizeScale(ScaleRun{Window: 10 * time.Minute, Delivery: d})
	if len(rep.DeliveryUnsettled) != 0 || rep.DeliveryNote != "" || len(rep.Delivery) == 0 {
		t.Fatalf("unsettled %+v, note %q, rows %+v; want the boot read", rep.DeliveryUnsettled, rep.DeliveryNote, rep.Delivery)
	}
}

// A boot whose proving batch has not landed keeps the settle polling, and the
// poll that reads it ends the settle.
func TestSettleDeliveryPollsUntilTheLedgerResolves(t *testing.T) {
	t.Parallel()
	m := func(n, before uint64) delivery.Declared {
		return delivery.Declared{delivery.Metric: {Count: n, Before: before}}
	}
	w := delivery.Window{From: at(0), To: at(600)}
	open := []delivery.Receipt{receipt("b1", 1, 100, m(10, 0), nil)}
	closed := append(slices.Clone(open), receipt("b1", 2, 700, m(10, 10), nil))
	clock := at(900)
	polls := 0
	r := settleReads{
		receipts: func(context.Context) ([]delivery.Receipt, error) {
			if polls < 2 {
				return open, nil
			}
			return closed, nil
		},
		now:   func() time.Time { return clock },
		sleep: func(context.Context, time.Duration) error { polls++; clock = clock.Add(time.Second); return nil },
	}
	if _, err := settleDelivery(context.Background(), w, time.Minute, time.Second, r); err != nil {
		t.Fatal(err)
	}
	if polls != 2 {
		t.Fatalf("polled %d times, want 2 (settled by the third read)", polls)
	}
}
