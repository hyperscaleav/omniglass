package bus

import (
	"context"
	"sync/atomic"
	"testing"

	ogv1 "github.com/hyperscaleav/omniglass/proto/og/v1"

	"github.com/hyperscaleav/omniglass/internal/collection"
)

// heardStore counts heard-age passes.
type heardStore struct {
	fakeStore
	passes atomic.Int64
}

func (h *heardStore) RecordHeardAges(context.Context) (int, error) {
	h.passes.Add(1)
	return 0, nil
}

func TestHeardAgeRunsOnTheClock(t *testing.T) {
	st := &heardStore{}
	runsOnTheClock(t, st, "heard-age", func() bool { return st.passes.Load() > 0 })
}

// presenceStore counts record presence passes.
type presenceStore struct {
	fakeStore
	passes atomic.Int64
}

func (h *presenceStore) RecordPresencePass(context.Context) (int, error) {
	h.passes.Add(1)
	return 0, nil
}

func TestRecordPresenceRunsOnTheClock(t *testing.T) {
	st := &presenceStore{}
	runsOnTheClock(t, st, "record-presence", func() bool { return st.passes.Load() > 0 })
}

// serviceLane is a push by the service itself: records it names, no endpoint.
func (f *fanIngest) serviceLane(ev *ogv1.TelemetryBatch, source string) (string, *ogv1.TelemetryBatch) {
	ev.Owner, ev.Source = &ogv1.Owner{Kind: "component", Ref: f.observedBy}, source
	return collection.APITelemetrySubject, ev
}

// A service's records delivered twice land once: no second value, no second
// entry or count for the unmatched one, and no second time heard.
func TestAServicesRecordsDeliveredTwiceLandOnce(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newFanIngest(t)
	state := func() (out string) {
		t.Helper()
		if err := f.conn.QueryRow(f.ctx, `select
			(select json_agg(u order by u.value)::text from unmatched_record u) || ' ' ||
			(select json_agg(l)::text from component_push_live l)`).Scan(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	subject, ev := f.serviceLane(rooms("zr-a", "zr-404", "zr-b"), "booking-sync")
	f.deliver(t, subject, ev, "records-1")
	rows, before := f.landed(t), state()
	if len(rows) != 4 {
		t.Fatalf("landed %v, want two values on each of two systems", rows)
	}
	// Age the stamp past its coalescing bound, so a second one would show.
	if _, err := f.conn.Exec(f.ctx, `update component_push_live set last_pushed_at = last_pushed_at - interval '1 minute'`); err != nil {
		t.Fatal(err)
	}
	before = state()
	f.deliver(t, subject, ev, "records-1")
	if again := f.landed(t); len(again) != len(rows) {
		t.Errorf("landed again: %v, want %v", again, rows)
	}
	if after := state(); after != before {
		t.Errorf("a second delivery changed\n%s\nto\n%s", before, after)
	}
}

// A push stamps its service heard. One that names an endpoint as its source
// is that endpoint's to stamp, and so is a webhook's.
func TestAPushStampsItsServiceHeard(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newFanIngest(t)
	const heard = `select count(*) from component_push_live where component_id = $1 and last_pushed_at > now() - interval '1 minute'`
	subject, ev := f.webhookLane(rooms("zr-a"))
	f.deliver(t, subject, ev, "")
	if n := f.count(t, heard, f.observedBy); n != 0 {
		t.Error("a batch from an endpoint stamped its component heard")
	}
	// Only records, and none of them matched, is still the service speaking.
	subject, ev = f.serviceLane(&ogv1.TelemetryBatch{Metrics: []*ogv1.MetricSample{{Name: "participant-count", Value: 2, Identity: room("zr-404")}}}, "")
	f.deliver(t, subject, ev, "")
	if n := f.count(t, heard, f.observedBy); n != 1 {
		t.Error("a service's push did not stamp it heard")
	}
}
