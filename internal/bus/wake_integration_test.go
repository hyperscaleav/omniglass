package bus_test

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/hyperscaleav/omniglass/internal/bus"
	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	ogv1 "github.com/hyperscaleav/omniglass/proto/og/v1"
)

// The cross-server wake (#3249), on two servers sharing one bus and one
// database, each with its own gateway. Placement is not built (#3269), so each
// node holds the split the test gives it: node 1 holds the partition of the
// fleet key (which every component without a system or location is evaluated
// under), node 0 holds the rest.

// partitionSplit is a fake EvaluationHolder: this node holds the partitions in
// parts, or every one but them when not is set.
type partitionSplit struct {
	parts []int
	not   bool
	keys  []storage.EvalKey
}

func (o partitionSplit) holds(p int) bool { return slices.Contains(o.parts, p) != o.not }

func (o partitionSplit) Holds(k storage.EvalKey) (uint64, bool) {
	return 1, o.holds(storage.PartitionOf(k))
}

func (o partitionSplit) Held() ([]storage.EvalKey, bool) {
	var out []storage.EvalKey
	for _, k := range o.keys {
		if o.holds(storage.PartitionOf(k)) {
			out = append(out, k)
		}
	}
	return out, false
}

func (o partitionSplit) HeldPartitions() ([]int, bool) {
	var out []int
	for p := range storage.PartitionCount {
		if o.holds(p) {
			out = append(out, p)
		}
	}
	return out, false
}

type wakeRig struct {
	deliveryFixture
	a, b       *bus.Server
	partition  int
	hotBatches int
}

// newWakeRig is two servers, A holding every partition but the fleet key's and
// B holding it, and a rule that fires above 30 on bar-1, whose evaluation key
// is the fleet's.
func newWakeRig(t *testing.T) *wakeRig {
	t.Helper()
	f := newDeliveryFixture(t)
	all := scope.Set{All: true}
	if _, err := f.gw.CreateEventRule(f.ctx, "", storage.EventRuleSpec{FireEventType: "rule-fired", Name: "wake-hot",
		SampleKey: "room-temperature", Fire: rules.Criteria{Expr: `value > 30`}, Severity: "warning", Message: "Running hot"}, all); err != nil {
		t.Fatalf("create rule: %v", err)
	}
	// The component reports the key only as a landing carries it, which a
	// binding's fit check does not read, so it is bound directly.
	if _, err := f.conn.Exec(f.ctx, `insert into component_event_rule_binding (rule_id, component_id)
		select r.id, c.id from component_event_rule r, component c where r.name = 'wake-hot' and c.name = 'bar-1'`); err != nil {
		t.Fatalf("bind rule: %v", err)
	}
	fleet := storage.PartitionOf(storage.FleetKey())
	keys := []storage.EvalKey{storage.FleetKey()}
	mk := func(o partitionSplit) *storage.PG {
		gw, err := storage.NewPG(f.ctx, f.dsn, storage.WithEvaluationHolder(o))
		if err != nil {
			t.Fatalf("open gateway: %v", err)
		}
		t.Cleanup(gw.Close)
		return gw
	}
	storeA := mk(partitionSplit{parts: []int{fleet}, not: true, keys: keys})
	storeB := mk(partitionSplit{parts: []int{fleet}, keys: keys})
	srvs := startClusterOf(t, []bus.Store{storeA, storeB}, "")
	t.Cleanup(func() {
		for _, s := range srvs {
			s.Shutdown()
		}
	})
	deadline := time.Now().Add(15 * time.Second)
	for !srvs[0].WakeInterest(fleet) {
		if time.Now().After(deadline) {
			t.Fatal("node A never learned that node B holds the partition")
		}
		time.Sleep(50 * time.Millisecond)
	}
	return &wakeRig{deliveryFixture: f, a: srvs[0], b: srvs[1], partition: fleet}
}

func hotBatch(c float64) *ogv1.TelemetryBatch {
	return &ogv1.TelemetryBatch{Owner: &ogv1.Owner{Kind: "component", Ref: "bar-1"}, Source: "wake-test",
		Ts: timestamppb.New(time.Now().UTC()), Metrics: []*ogv1.MetricSample{{Name: "room-temperature", Value: c}}}
}

func (r *wakeRig) alarms(t *testing.T) int {
	t.Helper()
	al, err := r.gw.ListAlarms(r.ctx, "bar-1", storage.AlarmFilter{})
	if err != nil {
		t.Fatal(err)
	}
	return len(al)
}

func (r *wakeRig) waitAlarms(t *testing.T, within time.Duration) {
	t.Helper()
	for deadline := time.Now().Add(within); r.alarms(t) == 0; time.Sleep(25 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("no alarm after %v", within)
		}
	}
}

// A landing on node A for a key node B holds is evaluated by B, from the wake A
// published: B received it, A did not, and the alarm opens.
func TestALandingIsEvaluatedByTheHolderOfItsPartition(t *testing.T) {
	r := newWakeRig(t)
	if err := r.a.PublishTelemetry(r.ctx, hotBatch(35)); err != nil {
		t.Fatalf("land on A: %v", err)
	}
	r.waitAlarms(t, 20*time.Second)
	a, b := r.a.WakeCounts(), r.b.WakeCounts()
	if a.Published != 1 || a.Failed != 0 || a.Received != 0 {
		t.Errorf("node A's wake counts %+v, want one wake published and none received", a)
	}
	if b.Received != 1 || b.Published != 0 {
		t.Errorf("node B's wake counts %+v, want the one wake received", b)
	}
}

// With the wake lost on its way in, B's backstop evaluates the series from the
// due mark the landing wrote.
func TestALostWakeIsEvaluatedFromItsDueMarkOnTheHolder(t *testing.T) {
	r := newWakeRig(t)
	r.b.DropWakeReceive(true)
	if err := r.a.PublishTelemetry(r.ctx, hotBatch(35)); err != nil {
		t.Fatalf("land on A: %v", err)
	}
	r.waitAlarms(t, 30*time.Second)
	if got := r.b.WakeCounts().Received; got != 0 {
		t.Errorf("node B received %d wakes with the receive dropped", got)
	}
	if got := r.a.WakeCounts().Published; got != 1 {
		t.Errorf("node A published %d wakes, want 1", got)
	}
}

// A publish that fails is counted and never fails the landing; the due mark
// carries the series to the holder's backstop.
func TestAFailedWakePublishDoesNotFailTheLanding(t *testing.T) {
	r := newWakeRig(t)
	r.a.FailWakePublish(errors.New("bus down"))
	if err := r.a.PublishTelemetry(r.ctx, hotBatch(35)); err != nil {
		t.Fatalf("a failed wake publish failed the landing: %v", err)
	}
	r.waitAlarms(t, 30*time.Second)
	if c := r.a.WakeCounts(); c.Failed != 1 || c.Published != 1 {
		t.Errorf("node A's wake counts %+v, want one failed publish", c)
	}
	if got := r.b.WakeCounts().Received; got != 0 {
		t.Errorf("node B received %d wakes of a failed publish", got)
	}
}

// A carried value is the value Postgres stores: what a landing carries, sent
// over the wire, equals what the pipeline's read path gets back from the row
// (a metric's float64 from its text, a property's string), and fingerprints the
// same.
func TestACarriedValueIsTheStoredValue(t *testing.T) {
	f := newDeliveryFixture(t)
	srv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1}, f.gw)
	if err != nil {
		t.Fatalf("start bus: %v", err)
	}
	defer srv.Shutdown()
	b := pushBatch("fp-tag")
	b.Metrics[0].Value = 21.1
	if err := srv.PublishTelemetry(f.ctx, b); err != nil {
		t.Fatalf("land: %v", err)
	}
	var raw string
	if err := f.conn.QueryRow(f.ctx, `select value::text from `+storagetest.MetricRows+` metric where source = 'delivery-test'`).Scan(&raw); err != nil {
		t.Fatalf("read the metric: %v", err)
	}
	var stored float64
	if _, err := fmt.Sscan(raw, &stored); err != nil {
		t.Fatal(err)
	}
	var storedText string
	if err := f.conn.QueryRow(f.ctx, `select value #>> '{}' from property where value = to_jsonb($1::text) and provenance = 'observed'`, "fp-tag").Scan(&storedText); err != nil {
		t.Fatalf("read the property: %v", err)
	}
	for _, c := range []struct{ carried, stored any }{{21.1, stored}, {"fp-tag", storedText}} {
		got := bus.WireRoundTrip(c.carried)
		if !reflect.DeepEqual(got, c.stored) {
			t.Errorf("carried %#v arrived as %#v, the stored value is %#v", c.carried, got, c.stored)
		}
		if storage.SampleFingerprint(got) != storage.SampleFingerprint(c.stored) {
			t.Errorf("fingerprint of the carried %#v is %q, of the stored %q", c.carried, storage.SampleFingerprint(got), storage.SampleFingerprint(c.stored))
		}
	}
}
