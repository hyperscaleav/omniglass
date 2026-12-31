package bus_test

import (
	"context"
	"errors"
	"github.com/hyperscaleav/omniglass/internal/outpost/identity/identitytest"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/bus"
	"github.com/hyperscaleav/omniglass/internal/busca"
	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/delivery"
	"github.com/hyperscaleav/omniglass/internal/platformmetric"
	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
	ogv1 "github.com/hyperscaleav/omniglass/proto/og/v1"
	"github.com/nats-io/nats.go"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// The server's pipeline figures (#1628), driven through a real JetStream and
// a real Postgres: what the bus records lands, at the window's report, on the
// server's own platform component.

// pipelineRig is a delivery fixture with the server's platform component and
// the recorder the bus records into.
type pipelineRig struct {
	deliveryFixture
	rec    *platformmetric.Recorder
	server string
}

func newPipelineRig(t *testing.T) pipelineRig {
	t.Helper()
	f := newDeliveryFixture(t)
	id, err := f.gw.EnsureServerComponent(f.ctx, "pipeline-test")
	if err != nil {
		t.Fatalf("ensure the server component: %v", err)
	}
	return pipelineRig{deliveryFixture: f, rec: platformmetric.NewRecorder(time.Now), server: id}
}

// start runs the bus over store, recording into the rig's recorder.
func (r pipelineRig) start(t *testing.T, store bus.Store) *bus.Server {
	t.Helper()
	srv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1, Metrics: r.rec}, store)
	if err != nil {
		t.Fatalf("start bus: %v", err)
	}
	t.Cleanup(srv.Shutdown)
	return srv
}

// report closes the window as the server's reporter does, the bus's sampler
// included.
func (r pipelineRig) report(t *testing.T, srv *bus.Server) {
	t.Helper()
	if err := platformmetric.NewReporter(r.rec, r.gw, r.server, nil, nil, srv.Sampler()).Report(r.ctx); err != nil {
		t.Fatalf("report the window: %v", err)
	}
}

// latest reads one figure off the server's component, failing when it never
// landed.
func (r pipelineRig) latest(t *testing.T, key, instance string) float64 {
	t.Helper()
	m, err := r.gw.LatestMetricInstance(r.ctx, r.server, key, instance)
	if err != nil {
		t.Fatalf("read %s[%s]: %v", key, instance, err)
	}
	if m == nil {
		t.Fatalf("%s[%s] never landed on the server component", key, instance)
	}
	return m.Value
}

// enrollOutpost makes outpost-a with a token and connects it to srv.
func (r pipelineRig) enrollOutpost(t *testing.T, srv *bus.Server) *nats.Conn {
	t.Helper()
	all := scope.Set{All: true}
	if _, err := r.gw.CreateOutpost(r.ctx, "", storage.OutpostSpec{Name: "outpost-a"}, all, all); err != nil {
		t.Fatalf("create outpost-a: %v", err)
	}
	if _, err := r.gw.SetEnrollmentToken(r.ctx, "", "outpost-a", hashHex("secret-a"), all); err != nil {
		t.Fatalf("mint outpost-a: %v", err)
	}
	nc, err := nats.Connect(srv.ClientURL(), busca.Trust(srv.CACert()), identitytest.Login(t, srv.ClientURL(), srv.CACert(), "outpost-a", "secret-a"), nats.CustomInboxPrefix(collection.InboxPrefix("outpost-a")))
	if err != nil {
		t.Fatalf("outpost-a connect: %v", err)
	}
	t.Cleanup(nc.Close)
	return nc
}

// TestTelemetryBatchLandsPipelineMetricsOverNATS: a batch an outpost publishes
// lands, and the window it landed in reports its lag, its samples and the
// consumer's backlog on the server's platform component. A group for a task
// that no longer exists landed nothing, so it counts toward neither, and
// reads as task-gone: accounted for, not the server's delivery loss (#3539).
func TestTelemetryBatchLandsPipelineMetricsOverNATS(t *testing.T) {
	r := newPipelineRig(t)
	srv := r.start(t, r.gw)
	nc := r.enrollOutpost(t, srv)
	if _, err := r.conn.Exec(r.ctx, `insert into endpoint (name, transport, component, outpost_id, params) values
		('bar-1-tcp', 'tcp', (select id from component where name = 'bar-1'), (select user_id from outpost where name = 'outpost-a'), '{"target":"127.0.0.1:1"}'::jsonb)`); err != nil {
		t.Fatalf("insert endpoint: %v", err)
	}
	if _, err := r.conn.Exec(r.ctx, `insert into task (id, mode, endpoint_id, enabled) values ('t-a', 'poll', (select id from endpoint where name = 'bar-1-tcp'), true)`); err != nil {
		t.Fatalf("insert task: %v", err)
	}

	sampled := time.Now().UTC().Add(-3 * time.Second)
	// t-ghost is no task at all (deleted): the fence drops its group, so its
	// sample, an hour late, is no landing and moves no figure.
	publishEvent(t, nc, "outpost-a", &ogv1.TelemetryBatch{OutpostId: "outpost-a", Groups: []*ogv1.TaskGroup{
		{TaskId: "t-a", Ts: timestamppb.New(sampled), Metrics: []*ogv1.MetricSample{{Name: "tcp-connect-time", Value: 11}, {Name: "tcp-open", Value: 1}}},
		{TaskId: "t-ghost", Ts: timestamppb.New(sampled.Add(-time.Hour)), Metrics: []*ogv1.MetricSample{{Name: "tcp-open", Value: 0}}},
	}})
	waitMetric(t, r.ctx, r.gw, "bar-1", "tcp-connect-time", func(d *storage.MetricSample) bool { return d != nil && d.Value == 11 })
	r.report(t, srv)

	if lag := r.latest(t, writerclass.IngestLag, ""); lag < 3 || lag > 30 {
		t.Fatalf("ingest-lag = %v s, want the 3 s the batch waited, give or take its landing", lag)
	}
	if lag := r.latest(t, writerclass.IngestLagMax, ""); lag < 3 || lag > 30 {
		t.Fatalf("ingest-lag-max = %v s, want about 3", lag)
	}
	if n := r.latest(t, writerclass.IngestSampleCount, ""); n != 2 {
		t.Fatalf("ingest-sample-count = %v, want the 2 the batch landed", n)
	}
	if n := r.latest(t, writerclass.IngestBatchCount, ""); n != 1 {
		t.Fatalf("ingest-batch-count = %v, want 1", n)
	}
	r.latest(t, writerclass.IngestLaneBusy, "")

	// The server's hop (#1659): the tick's 3 metrics came in and 2 went out.
	// t-ghost's is task-gone, which is out, and tcp-open is a property the
	// metric lane refuses, so the landed group stored only tcp-connect-time
	// and the one refusal is the loss (#3539). The kinds
	// the tick did not carry read a quiet window's zeros, not nothing.
	got := [3]float64{
		r.latest(t, writerclass.DeliveryInCount, string(delivery.Metric)),
		r.latest(t, writerclass.DeliveryOutCount, string(delivery.Metric)),
		r.latest(t, writerclass.DeliveryLossRatio, string(delivery.Metric)),
	}
	if want := [3]float64{3, 2, 1.0 / 3}; got != want {
		t.Fatalf("metric delivery in/out/loss = %v, want %v", got, want)
	}
	for _, k := range []delivery.Kind{delivery.Property, delivery.Event, delivery.Log} {
		if n := r.latest(t, writerclass.DeliveryInCount, string(k)); n != 0 {
			t.Fatalf("%s delivery-in-count = %v, want a quiet window's 0", k, n)
		}
		if n := r.latest(t, writerclass.DeliveryLossRatio, string(k)); n != 0 {
			t.Fatalf("%s delivery-loss-ratio = %v, want a quiet window's 0", k, n)
		}
	}
}

// alreadyLanded answers a batch carrying a property of value as LandBatch
// answers one whose receipt exists (a redelivery after a lost ack, or a
// replay past the stream's duplicate window): landed nothing, no error.
type alreadyLanded struct {
	*storage.PG
	value string
	held  atomic.Int32
}

func (s *alreadyLanded) LandBatch(ctx context.Context, b storage.IngestBatch) (storage.LandResult, error) {
	for _, p := range b.Properties {
		if p.Value == s.value {
			s.held.Add(1)
			return storage.LandResult{}, nil
		}
	}
	return s.PG.LandBatch(ctx, b)
}

// TestAHeldRedeliveryCountsNoLanding: a batch its receipt holds to a no-op
// landed nothing, so it adds no batch, no samples and no lag; only the batch
// that landed counts. Its delivery reads no loss.
func TestAHeldRedeliveryCountsNoLanding(t *testing.T) {
	r := newPipelineRig(t)
	store := &alreadyLanded{PG: r.gw, value: "held"}
	srv := r.start(t, store)
	held := pushBatch("held")
	held.Ts = timestamppb.New(time.Now().UTC().Add(-time.Hour))
	if err := srv.PublishTelemetry(r.ctx, held); err != nil {
		t.Fatalf("publish the held batch: %v", err)
	}
	if err := srv.PublishTelemetry(r.ctx, pushBatch("landed")); err != nil {
		t.Fatalf("publish the batch behind it: %v", err)
	}
	r.waitLanded(t, "landed")
	if n := store.held.Load(); n != 1 {
		t.Fatalf("the receipt held %d deliveries, want the 1", n)
	}
	r.report(t, srv)

	if n := r.latest(t, writerclass.IngestBatchCount, ""); n != 1 {
		t.Fatalf("ingest-batch-count = %v, want the 1 batch that landed", n)
	}
	if n := r.latest(t, writerclass.IngestSampleCount, ""); n != 3 {
		t.Fatalf("ingest-sample-count = %v, want the landed batch's 3", n)
	}
	if lag := r.latest(t, writerclass.IngestLagMax, ""); lag > 30*60 {
		t.Fatalf("ingest-lag-max = %v s, want the landed batch's minute, not the held batch's hour", lag)
	}
	// The held copy is one an earlier delivery landed: in and out alike, so
	// a redelivery reads no loss (#1659).
	r.wantDelivery(t, 2, 2, 0)
}

// TestAPushsRefusedSampleReadsAsTheServersLoss: a push's sample the server
// refuses at derivation (a key the catalog does not hold) came in and never
// went out, so the API lane reads it as the server hop's loss the way an outpost
// batch's refusal reads (#1659); the push's other kinds read no loss.
func TestAPushsRefusedSampleReadsAsTheServersLoss(t *testing.T) {
	r := newPipelineRig(t)
	srv := r.start(t, r.gw)
	push := pushBatch("refused")
	push.Metrics = append(push.Metrics, &ogv1.MetricSample{Name: "no-such-metric", Value: 1})
	if err := srv.PublishTelemetry(r.ctx, push); err != nil {
		t.Fatalf("publish the push: %v", err)
	}
	r.waitLanded(t, "refused")
	r.report(t, srv)

	got := [3]float64{
		r.latest(t, writerclass.DeliveryInCount, string(delivery.Metric)),
		r.latest(t, writerclass.DeliveryOutCount, string(delivery.Metric)),
		r.latest(t, writerclass.DeliveryLossRatio, string(delivery.Metric)),
	}
	if want := [3]float64{2, 1, 0.5}; got != want {
		t.Fatalf("metric delivery in/out/loss = %v, want %v: the refused sample in, the stored one in and out", got, want)
	}
	for _, k := range []delivery.Kind{delivery.Property, delivery.Event, delivery.Log} {
		got := [3]float64{
			r.latest(t, writerclass.DeliveryInCount, string(k)),
			r.latest(t, writerclass.DeliveryOutCount, string(k)),
			r.latest(t, writerclass.DeliveryLossRatio, string(k)),
		}
		if want := [3]float64{1, 1, 0}; got != want {
			t.Errorf("%s delivery in/out/loss = %v, want %v", k, got, want)
		}
	}
}

// wantDelivery fails unless the server's delivery figures (#1659) read in,
// out and loss for every kind.
func (r pipelineRig) wantDelivery(t *testing.T, in, out, loss float64) {
	t.Helper()
	for _, k := range delivery.Kinds {
		got := [3]float64{
			r.latest(t, writerclass.DeliveryInCount, string(k)),
			r.latest(t, writerclass.DeliveryOutCount, string(k)),
			r.latest(t, writerclass.DeliveryLossRatio, string(k)),
		}
		if got != [3]float64{in, out, loss} {
			t.Errorf("%s delivery in/out/loss = %v, want [%v %v %v]", k, got, in, out, loss)
		}
	}
}

// TestCalcPendingDepthMatchesTheQueue: calc marks left pending (waiting out
// a backoff, so no pass serves them) read as the window's calc-pending-depth.
func TestCalcPendingDepthMatchesTheQueue(t *testing.T) {
	r := newPipelineRig(t)
	all := scope.Set{All: true}
	if _, err := r.gw.CreateMetricType(r.ctx, "", storage.MetricTypeSpec{Name: "avg-temp", DataType: "float"}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"bar-2", "bar-3"} {
		if _, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: name}, all, all, all, all, all); err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
	}
	if _, err := r.gw.CreateCalcRule(r.ctx, "", storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "avg-room", OwnerKind: rules.OwnerComponent,
		Inputs: []rules.CalcInput{{Alias: "t", Key: "room-temperature"}}, Reduce: rules.CalcReduce{Expr: "avg(t)"}, OutputKey: "avg-temp"}, all); err != nil {
		t.Fatalf("create calc rule: %v", err)
	}
	if _, err := r.conn.Exec(r.ctx, `delete from component_calc_rule_pending`); err != nil {
		t.Fatal(err)
	}
	if _, err := r.conn.Exec(r.ctx, `insert into component_calc_rule_pending (rule_id, component_id, marked_at, eval_key)
		select (select id from component_calc_rule where name = 'avg-room'), id, now() + interval '1 hour', 'fleet'
		from component where name in ('bar-1', 'bar-2', 'bar-3')`); err != nil {
		t.Fatalf("leave marks pending: %v", err)
	}
	srv := r.start(t, r.gw)
	srv.CalcPassNow(r.ctx)
	r.report(t, srv)

	if d := r.latest(t, writerclass.CalcPendingDepth, ""); d != 3 {
		t.Fatalf("calc-pending-depth = %v, want the 3 marks left pending", d)
	}
	r.latest(t, writerclass.CalcPassDuration, "")
}

// failRequests fails the command pull read and the heartbeat write, counting
// each. Every heartbeat past the second is held until hold closes: the
// heartbeats land one at a time, so the bus taking the third is the proof it
// is done with the second, and the held third adds nothing to the window.
type failRequests struct {
	*storage.PG
	pulls, beats atomic.Int32
	hold         chan struct{}
}

func (s *failRequests) PendingOutpostCommands(context.Context, string) ([]storage.CommandDelivery, error) {
	s.pulls.Add(1)
	return nil, errors.New("the database blinked")
}

func (s *failRequests) RecordHeartbeat(context.Context, string, string) error {
	if s.beats.Add(1) > 2 {
		<-s.hold
	}
	return errors.New("the database blinked")
}

// TestRequestFailuresAreCounted: a command pull whose read fails counts
// under command-pull; heartbeats whose write fails count under heartbeat,
// each one, and log one WARN for the run, not one a beat.
func TestRequestFailuresAreCounted(t *testing.T) {
	r := newPipelineRig(t)
	store := &failRequests{PG: r.gw, hold: make(chan struct{})}
	srv := r.start(t, store)
	t.Cleanup(func() { close(store.hold) }) // before the bus shuts down
	nc := r.enrollOutpost(t, srv)

	logs := &syncBuffer{}
	prior := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelWarn})))
	defer slog.SetDefault(prior)

	if _, err := nc.Request(collection.CommandSubject("outpost-a"), nil, 500*time.Millisecond); err == nil {
		t.Fatal("a command pull whose read failed was answered")
	}
	for range 3 {
		publishHeartbeat(t, nc, "outpost-a")
	}
	deadline := time.Now().Add(5 * time.Second)
	for store.beats.Load() < 3 {
		if time.Now().After(deadline) {
			t.Fatalf("the bus took %d of 3 heartbeats", store.beats.Load())
		}
		time.Sleep(20 * time.Millisecond)
	}
	r.report(t, srv)

	warned := logs.records(bus.HeartbeatFailLog)
	if len(warned) != 1 {
		t.Fatalf("two failed heartbeats logged %d warnings, want one for the run: %v", len(warned), warned)
	}
	if warned[0]["level"] != "WARN" || warned[0]["outpost"] != "outpost-a" {
		t.Fatalf("the heartbeat failure logged %v, want a WARN naming outpost-a", warned[0])
	}
	if n := r.latest(t, writerclass.BusRequestFailureCount, "command-pull"); n != 1 {
		t.Fatalf("bus-request-failure-count[command-pull] = %v, want 1", n)
	}
	if n := r.latest(t, writerclass.BusRequestFailureCount, "heartbeat"); n != 2 {
		t.Fatalf("bus-request-failure-count[heartbeat] = %v, want 2", n)
	}
	if n := r.latest(t, writerclass.BusRequestCount, "heartbeat"); n != 2 {
		t.Fatalf("bus-request-count[heartbeat] = %v, want 2", n)
	}
}

// TestAPushLandsItsTurnOnTheServerComponent (#1746): a push through the
// server's push lane lands, at the window's report, one publish, a refusal
// count beside it (zero, so the refusal ratio reads healthy rather than
// absent), and its turn's wait as the window's p99 and max, well under the
// bound on an idle lane.
func TestAPushLandsItsTurnOnTheServerComponent(t *testing.T) {
	r := newPipelineRig(t)
	srv := r.start(t, r.gw)
	if err := srv.PublishTelemetry(r.ctx, pushBatch("turn")); err != nil {
		t.Fatalf("publish the push: %v", err)
	}
	r.report(t, srv)

	if n := r.latest(t, writerclass.PushLanePublishCount, ""); n != 1 {
		t.Errorf("push-lane-publish-count = %v, want 1", n)
	}
	for _, key := range []string{writerclass.PushLaneTurnWaitP99, writerclass.PushLaneTurnWaitMax} {
		if ms := r.latest(t, key, ""); ms < 0 || ms >= 1000 {
			t.Errorf("%s = %v ms, want an idle lane's wait, well under a second", key, ms)
		}
	}
	if n := r.latest(t, writerclass.PushLaneRefusalCount, ""); n != 0 {
		t.Errorf("push-lane-refusal-count = %v, want a landed 0", n)
	}
}

// deadlineDrain is the store with a calc drain that served folds and then
// ran out of its pass's deadline.
type deadlineDrain struct{ *storage.PG }

func (deadlineDrain) CalcTick(context.Context) (storage.CalcDrain, error) {
	return storage.CalcDrain{Served: 3, Folds: storage.FoldCost{Folds: 3, Rows: 120, Time: 30 * time.Millisecond}}, context.DeadlineExceeded
}

// TestCalcFoldCostLandsFromAPassThatHitItsDeadline: a calc pass that ends on
// its deadline still reports what its folds cost (#3103), since a saturated
// drain is when the figure matters most.
func TestCalcFoldCostLandsFromAPassThatHitItsDeadline(t *testing.T) {
	r := newPipelineRig(t)
	srv := r.start(t, deadlineDrain{r.gw})
	srv.CalcPassNow(r.ctx)
	r.report(t, srv)
	if n := r.latest(t, writerclass.CalcFoldCount, ""); n != 3 {
		t.Errorf("calc-fold-count = %v, want the 3 folds served before the deadline", n)
	}
	if n := r.latest(t, writerclass.CalcFoldRows, ""); n != 120 {
		t.Errorf("calc-fold-rows = %v, want 120", n)
	}
	if ms := r.latest(t, writerclass.CalcFoldDuration, ""); ms != 10 {
		t.Errorf("calc-fold-duration = %v ms, want 10, a fold's mean", ms)
	}
}

// evaluationCounts is a store whose failed rule evaluation totals are fixed, as
// the gateway keeps them.
type evaluationCounts struct {
	*storage.PG
	evaluated, marked int64
}

func (j evaluationCounts) RuleEvaluationFailures() (int64, int64) { return j.evaluated, j.marked }

// TestRuleEvaluationFailuresReportAsPlatformMetrics: the failed evaluations the
// store has counted land on the server component as the window's counts
// (#3341).
func TestRuleEvaluationFailuresReportAsPlatformMetrics(t *testing.T) {
	r := newPipelineRig(t)
	srv := r.start(t, evaluationCounts{PG: r.gw, evaluated: 3, marked: 1})
	srv.RuleSweepTickNow(r.ctx)
	r.report(t, srv)
	if got := r.latest(t, writerclass.RuleEvaluationFailureCount, ""); got != 3 {
		t.Fatalf("rule-evaluation-failure-count = %v, want 3", got)
	}
	if got := r.latest(t, writerclass.RuleEvaluationMarkFailureCount, ""); got != 1 {
		t.Fatalf("rule-evaluation-mark-failure-count = %v, want 1", got)
	}
}

// evalLagFixed is a store whose evaluation lag is fixed.
type evalLagFixed struct{ *storage.PG }

func (evalLagFixed) OldestDueMarkAges(context.Context) (map[string]time.Duration, error) {
	return map[string]time.Duration{storage.MarkKindCalcComponent: 42 * time.Second, storage.MarkKindSystemEvent: 7 * time.Second}, nil
}

func (evalLagFixed) PartitionPassLags(context.Context) (map[int]time.Duration, error) {
	return map[int]time.Duration{3: 2 * time.Second, 9: 11 * time.Second}, nil
}

// TestEvaluationLagReportsAsPlatformMetrics: the oldest due mark of each kind
// and each partition's pass lag land as the window's gauges by their instance,
// and a pass counts toward the window's passes (#3363).
func TestEvaluationLagReportsAsPlatformMetrics(t *testing.T) {
	r := newPipelineRig(t)
	srv := r.start(t, evalLagFixed{r.gw})
	srv.CalcPassNow(r.ctx)
	r.report(t, srv)
	for kind, want := range map[string]float64{storage.MarkKindCalcComponent: 42, storage.MarkKindSystemEvent: 7, storage.MarkKindCalcSystem: 0} {
		if got := r.latest(t, writerclass.EvalMarkOldestAge, kind); got != want {
			t.Errorf("eval-mark-oldest-age %s = %v, want %v", kind, got, want)
		}
	}
	if got := r.latest(t, writerclass.EvalPassLag, "9"); got != 11 {
		t.Errorf("eval-pass-lag 9 = %v, want 11", got)
	}
	if got := r.latest(t, writerclass.EvalPassCount, ""); got != 1 {
		t.Errorf("eval-pass-count = %v, want the 1 pass", got)
	}
}

// TestTelemetryBatchForAnotherOutpostsTaskReadsAsLoss: a group for a task that
// exists but is placed on another outpost is orphaned, and orphaned stays the
// server's delivery loss, unlike a task that is gone (#3539).
func TestTelemetryBatchForAnotherOutpostsTaskReadsAsLoss(t *testing.T) {
	r := newPipelineRig(t)
	srv := r.start(t, r.gw)
	nc := r.enrollOutpost(t, srv)
	all := scope.Set{All: true}
	if _, err := r.gw.CreateOutpost(r.ctx, "", storage.OutpostSpec{Name: "outpost-b"}, all, all); err != nil {
		t.Fatalf("create outpost-b: %v", err)
	}
	if _, err := r.conn.Exec(r.ctx, `insert into endpoint (name, transport, component, outpost_id, params) values
		('bar-1-tcp', 'tcp', (select id from component where name = 'bar-1'), (select user_id from outpost where name = 'outpost-a'), '{"target":"127.0.0.1:1"}'::jsonb),
		('bar-2-tcp', 'tcp', (select id from component where name = 'bar-1'), (select user_id from outpost where name = 'outpost-b'), '{"target":"127.0.0.1:2"}'::jsonb)`); err != nil {
		t.Fatalf("insert endpoints: %v", err)
	}
	if _, err := r.conn.Exec(r.ctx, `insert into task (id, mode, endpoint_id, enabled) values
		('t-a', 'poll', (select id from endpoint where name = 'bar-1-tcp'), true),
		('t-b', 'poll', (select id from endpoint where name = 'bar-2-tcp'), true)`); err != nil {
		t.Fatalf("insert tasks: %v", err)
	}
	sampled := time.Now().UTC().Add(-3 * time.Second)
	publishEvent(t, nc, "outpost-a", &ogv1.TelemetryBatch{OutpostId: "outpost-a", Groups: []*ogv1.TaskGroup{
		{TaskId: "t-a", Ts: timestamppb.New(sampled), Metrics: []*ogv1.MetricSample{{Name: "tcp-connect-time", Value: 11}}},
		{TaskId: "t-b", Ts: timestamppb.New(sampled), Metrics: []*ogv1.MetricSample{{Name: "tcp-connect-time", Value: 12}}},
	}})
	waitMetric(t, r.ctx, r.gw, "bar-1", "tcp-connect-time", func(d *storage.MetricSample) bool { return d != nil && d.Value == 11 })
	r.report(t, srv)
	got := [3]float64{
		r.latest(t, writerclass.DeliveryInCount, string(delivery.Metric)),
		r.latest(t, writerclass.DeliveryOutCount, string(delivery.Metric)),
		r.latest(t, writerclass.DeliveryLossRatio, string(delivery.Metric)),
	}
	if want := [3]float64{2, 1, 0.5}; got != want {
		t.Fatalf("metric delivery in/out/loss = %v, want %v: the other outpost's task is loss", got, want)
	}
}
