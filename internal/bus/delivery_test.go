package bus_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/hyperscaleav/omniglass/internal/outpost/identity/identitytest"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/bus"
	"github.com/hyperscaleav/omniglass/internal/busca"
	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/delivery"
	"github.com/hyperscaleav/omniglass/internal/labfootprint"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	ogv1 "github.com/hyperscaleav/omniglass/proto/og/v1"
	"github.com/jackc/pgx/v5"
	"github.com/nats-io/nats.go"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// The delivery half of telemetry integrity (#311, #453), driven through a
// real JetStream and a real Postgres: a batch the stream hands the consumer
// more than once lands once, whatever the reason it came again.

// deliveryFixture is a seeded database with one component to push to.
type deliveryFixture struct {
	ctx  context.Context
	dsn  string
	gw   *storage.PG
	conn *pgx.Conn
}

func newDeliveryFixture(t *testing.T) deliveryFixture {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test needs Postgres + nats-server")
	}
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	t.Cleanup(gw.Close)
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("seed: %v", err)
	}
	all := scope.Set{All: true}
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "bar-1"}, all, all, all, all, all); err != nil {
		t.Fatalf("create component: %v", err)
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	return deliveryFixture{ctx: ctx, dsn: dsn, gw: gw, conn: conn}
}

// pushBatch is one batch on every lane a push reaches, its rows told apart
// by tag.
func pushBatch(tag string) *ogv1.TelemetryBatch {
	ts := timestamppb.New(time.Now().UTC().Add(-time.Minute))
	return &ogv1.TelemetryBatch{
		Owner:      &ogv1.Owner{Kind: "component", Ref: "bar-1"},
		Source:     "delivery-test",
		Ts:         ts,
		Metrics:    []*ogv1.MetricSample{{Name: "room-temperature", Value: 21.5}},
		Properties: []*ogv1.PropertySample{{Name: "firmware-version", ValueJson: `"` + tag + `"`}},
		Events:     []*ogv1.EventSample{{Name: "input-changed", Message: tag}},
		Logs:       []*ogv1.LogLine{{Message: tag, Severity: "info"}},
	}
}

// tagged counts the rows a batch tagged tag landed on each lane.
func (f deliveryFixture) tagged(t *testing.T, tag string) (metric, property, event, logLine int) {
	t.Helper()
	err := f.conn.QueryRow(f.ctx, `select
		(select count(*) from `+storagetest.MetricRows+` metric where source = 'delivery-test'),
		(select count(*) from property where value = to_jsonb($1::text) and provenance = 'observed'),
		(select count(*) from event where message = $1 and origin = 'caught'),
		(select count(*) from log_line where message = $1)`, tag).Scan(&metric, &property, &event, &logLine)
	if err != nil {
		t.Fatalf("count rows tagged %s: %v", tag, err)
	}
	return
}

// waitLanded waits until a batch tagged tag has a log line, the last sink
// any batch reaches, then gives the consumer a beat to land anything more.
func (f deliveryFixture) waitLanded(t *testing.T, tag string) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		if _, _, _, l := f.tagged(t, tag); l > 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the batch tagged %s never landed", tag)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// assertOnce fails unless the batch tagged tag landed exactly once on every
// lane (one metric row in all, since every batch here pushes one).
func (f deliveryFixture) assertOnce(t *testing.T, tag string, metrics int) {
	t.Helper()
	m, p, e, l := f.tagged(t, tag)
	if m != metrics || p != 1 || e != 1 || l != 1 {
		t.Fatalf("batch %s landed metric=%d property=%d event=%d log=%d, want metric=%d and each other lane exactly once", tag, m, p, e, l, metrics)
	}
}

// TestPushAnswers503WhenNoLandingCommits: a push whose batch no landing
// commits (the database away) answers 503, never a 202 it cannot stand behind
// (#453, #3300). The same route answers 202 once the database is back, after
// the commit.
func TestPushAnswers503WhenNoLandingCommits(t *testing.T) {
	f := newDeliveryFixture(t)
	tok, hash, prefix, err := auth.NewBearerToken()
	if err != nil {
		t.Fatalf("mint owner: %v", err)
	}
	if _, err := f.gw.BootstrapOwner(f.ctx, storage.OwnerSpec{Username: "root", SecretHash: hash, Prefix: prefix}); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	var mu sync.Mutex
	away := true
	store := &hookStore{PG: f.gw, before: func(context.Context, storage.IngestBatch) error {
		mu.Lock()
		defer mu.Unlock()
		if away {
			return errors.New("the database is away")
		}
		return nil
	}}
	srv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1}, store)
	if err != nil {
		t.Fatalf("start bus: %v", err)
	}
	defer srv.Shutdown()
	apiSrv := httptest.NewServer(api.NewHandler(f.gw, api.WithTelemetryPublisher(srv)))
	defer apiSrv.Close()

	push := func(tag string) int {
		body, _ := json.Marshal(map[string]any{
			"owner":      map[string]any{"kind": "component", "ref": "bar-1"},
			"properties": []map[string]any{{"name": "firmware-version", "value": tag}},
		})
		req, _ := http.NewRequestWithContext(f.ctx, http.MethodPost, apiSrv.URL+"/api/v1/telemetry:push", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("push: %v", err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}

	if got := push("unstored"); got != http.StatusServiceUnavailable {
		t.Fatalf("push with no landing to commit it: status %d, want 503", got)
	}
	mu.Lock()
	away = false
	mu.Unlock()
	if got := push("stored"); got != http.StatusAccepted {
		t.Fatalf("push once the database is back: status %d, want 202", got)
	}
	var n int
	if err := f.conn.QueryRow(f.ctx, `select count(*) from property where value = to_jsonb($1::text)`, "stored").Scan(&n); err != nil || n != 1 {
		t.Fatalf("the accepted push's property: %d rows, %v; want it committed by the time of the 202", n, err)
	}
}

// TestServerPrunesReceiptsPastTheHorizon: the server's retention pass
// deletes a receipt older than the horizon and keeps a fresh one.
func TestServerPrunesReceiptsPastTheHorizon(t *testing.T) {
	f := newDeliveryFixture(t)
	if _, err := f.conn.Exec(f.ctx, `insert into telemetry_receipt (batch_id, landed_at) values
		('og.v1.api.telemetry old', now() - interval '3 days'), ('og.v1.api.telemetry fresh', now())`); err != nil {
		t.Fatalf("seed receipts: %v", err)
	}
	srv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1}, f.gw)
	if err != nil {
		t.Fatalf("start bus: %v", err)
	}
	defer srv.Shutdown()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var old, fresh int
		if err := f.conn.QueryRow(f.ctx, `select
			(select count(*) from telemetry_receipt where batch_id = 'og.v1.api.telemetry old'),
			(select count(*) from telemetry_receipt where batch_id = 'og.v1.api.telemetry fresh')`).Scan(&old, &fresh); err != nil {
			t.Fatalf("count receipts: %v", err)
		}
		if fresh != 1 {
			t.Fatalf("the fresh receipt was pruned")
		}
		if old == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the receipt past the horizon was never pruned")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// TestAPushedNULLandsTheBatch: a push carrying NUL in a property's value
// lands, every lane of it, rather than answering 202 and then failing the
// whole batch at the database until the consumer gives up on it.
func TestAPushedNULLandsTheBatch(t *testing.T) {
	f := newDeliveryFixture(t)
	srv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1}, f.gw)
	if err != nil {
		t.Fatalf("start bus: %v", err)
	}
	defer srv.Shutdown()
	b := pushBatch("nul")
	b.Properties = append(b.Properties, &ogv1.PropertySample{Name: "serial-number", ValueJson: `"SN\u00001"`})
	if err := srv.PublishTelemetry(f.ctx, b); err != nil {
		t.Fatalf("publish: %v", err)
	}
	f.waitLanded(t, "nul")
	f.assertOnce(t, "nul", 1)
}

// failOnceOnValue lands batches for real, except that the first batch
// carrying a property of value fails, held until released, as a database
// blink would fail it.
type failOnceOnValue struct {
	*storage.PG
	value   string
	once    sync.Once
	entered chan struct{}
	release chan struct{}
}

func (s *failOnceOnValue) LandBatch(ctx context.Context, b storage.IngestBatch) (storage.LandResult, error) {
	for _, p := range b.Properties {
		if p.Value != s.value {
			continue
		}
		first := false
		s.once.Do(func() { first = true })
		if first {
			close(s.entered)
			<-s.release
			return storage.LandResult{}, errors.New("the database blinked")
		}
	}
	return s.PG.LandBatch(ctx, b)
}

// refuseOnValue refuses, as the gateway refuses a write it will never take,
// every batch carrying a property of value, and counts the attempts.
type refuseOnValue struct {
	*storage.PG
	value    string
	attempts atomic.Int32
}

func (s *refuseOnValue) LandBatch(ctx context.Context, b storage.IngestBatch) (storage.LandResult, error) {
	for _, p := range b.Properties {
		if p.Value == s.value {
			s.attempts.Add(1)
			return storage.LandResult{}, fmt.Errorf("storage: property sample bar-1/firmware-version: %w", storage.ErrKeyWriterRefused)
		}
	}
	return s.PG.LandBatch(ctx, b)
}

// TestARefusedBatchIsDroppedAtOnce: a batch the gateway refuses outright (a
// write no retry can change) is dropped on its first delivery, so the batches
// behind it, which a series' order holds until it is settled, are not kept
// waiting through redeliveries that cannot succeed.
func TestARefusedBatchIsDroppedAtOnce(t *testing.T) {
	restore := bus.SetTelemetryNakDelay(2 * time.Second)
	defer restore()
	f := newDeliveryFixture(t)
	store := &refuseOnValue{PG: f.gw, value: "refused"}
	srv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1}, store)
	if err != nil {
		t.Fatalf("start bus: %v", err)
	}
	defer srv.Shutdown()
	refused := pushBatch("refused-tag")
	refused.Properties = []*ogv1.PropertySample{{Name: "firmware-version", ValueJson: `"refused"`}}
	if err := srv.PublishTelemetry(f.ctx, refused); err != nil {
		t.Fatalf("publish the refused batch: %v", err)
	}
	if err := srv.PublishTelemetry(f.ctx, pushBatch("behind")); err != nil {
		t.Fatalf("publish the batch behind it: %v", err)
	}
	start := time.Now()
	f.waitLanded(t, "behind")
	if waited := time.Since(start); waited > 1500*time.Millisecond {
		t.Fatalf("the batch behind a refused one waited %v: the refused batch was redelivered rather than dropped", waited)
	}
	if n := store.attempts.Load(); n != 1 {
		t.Fatalf("the refused batch was landed %d times, want once", n)
	}
}

// The ingest hop's loss (#1641), driven through a real JetStream and a real
// Postgres: an outpost publishes ledgered batches over its own subject, and the
// lab's read reconciles their receipts into each kind's loss.

// ledgerRig is an outpost, its credentials, and one poll task it holds.
type ledgerRig struct {
	deliveryFixture
	token string
	base  time.Time
	// ca is the install's, for a test that starts its bus more than once.
	ca *busca.CA
}

const ledgerOutpost, ledgerBoot = "outpost-ledger", "boot-ledger-1"

func newLedgerRig(t *testing.T) ledgerRig {
	t.Helper()
	f := newDeliveryFixture(t)
	all := scope.Set{All: true}
	if _, err := f.gw.CreateOutpost(f.ctx, "", storage.OutpostSpec{Name: ledgerOutpost}, all, all); err != nil {
		t.Fatalf("create outpost: %v", err)
	}
	token := "secret-ledger"
	if _, err := f.gw.SetEnrollmentToken(f.ctx, "", ledgerOutpost, hashHex(token), all); err != nil {
		t.Fatalf("mint token: %v", err)
	}
	if _, err := f.conn.Exec(f.ctx, `insert into endpoint (name, transport, component, outpost_id, params) values
		('bar-1-tcp', 'tcp', (select id from component where name = 'bar-1'), (select user_id from outpost where name = $1), '{"target":"127.0.0.1:1"}'::jsonb)`, ledgerOutpost); err != nil {
		t.Fatalf("insert endpoint: %v", err)
	}
	if _, err := f.conn.Exec(f.ctx, `insert into task (id, mode, endpoint_id, enabled) values
		('t-ledger', 'poll', (select id from endpoint where name = 'bar-1-tcp'), true)`); err != nil {
		t.Fatalf("insert task: %v", err)
	}
	return ledgerRig{deliveryFixture: f, token: token, ca: newBusCA(t), base: time.Now().UTC().Add(-10 * time.Minute).Truncate(time.Second)}
}

// connect is the outpost's own connection to srv.
func (r ledgerRig) connect(t *testing.T, srv *bus.Server) *nats.Conn {
	t.Helper()
	nc, err := nats.Connect(srv.ClientURL(), busca.Trust(srv.CACert()), identitytest.Login(t, srv.ClientURL(), srv.CACert(), ledgerOutpost, r.token),
		nats.CustomInboxPrefix(collection.InboxPrefix(ledgerOutpost)))
	if err != nil {
		t.Fatalf("outpost connect: %v", err)
	}
	t.Cleanup(nc.Close)
	return nc
}

// window is the read's window: batches 1 to 5 are minted in it, 6 and on
// after it.
func (r ledgerRig) window() delivery.Window {
	return delivery.Window{From: r.base, To: r.base.Add(5 * time.Second)}
}

// ledgered is batch seq of the boot, minted seq seconds after the base: one
// task metric and one self-log, with the ledger an outpost's spool stamps.
// resolved is the highest seq every batch at or below had left the spool.
func (r ledgerRig) ledgered(seq, resolved uint64) *ogv1.TelemetryBatch {
	minted := r.base.Add(time.Duration(seq) * time.Second)
	tag := fmt.Sprintf("ledger-%d", seq)
	return &ogv1.TelemetryBatch{
		OutpostId: ledgerOutpost,
		Groups: []*ogv1.TaskGroup{{TaskId: "t-ledger", Ts: timestamppb.New(minted),
			Metrics: []*ogv1.MetricSample{{Name: "tcp-connect-time", Value: float64(seq)}}}},
		Logs: []*ogv1.LogLine{{Message: tag, Severity: "info", Ts: timestamppb.New(minted)}},
		Ledger: &ogv1.DeliveryLedger{Boot: ledgerBoot, Seq: seq, Minted: timestamppb.New(minted), Resolved: resolved,
			Kinds: []*ogv1.KindCount{
				{Kind: string(delivery.Metric), Count: 1, Before: seq - 1},
				{Kind: string(delivery.Log), Count: 1, Before: seq - 1},
			}},
	}
}

// publish sends each batch on the outpost's subject.
func (r ledgerRig) publish(t *testing.T, nc *nats.Conn, batches ...*ogv1.TelemetryBatch) {
	t.Helper()
	for _, b := range batches {
		publishEvent(t, nc, ledgerOutpost, b)
	}
}

// waitReceipts waits until the boot has n receipts and the stream is empty.
func (r ledgerRig) waitReceipts(t *testing.T, srv *bus.Server, n int) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		var got int
		if err := r.conn.QueryRow(r.ctx, `select count(*) from telemetry_receipt where boot = $1`, ledgerBoot).Scan(&got); err != nil {
			t.Fatalf("count receipts: %v", err)
		}
		if got >= n {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the boot has %d receipts, want %d", got, n)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// read is the lab's delivery read over the rig's window.
func (r ledgerRig) read(t *testing.T) ([]labfootprint.DeliveryRow, []labfootprint.UnsettledBoot) {
	t.Helper()
	return r.readDelivery(t, r.window())
}

// readDelivery is the lab's delivery read over w, as lab measure makes it.
func (f deliveryFixture) readDelivery(t *testing.T, w delivery.Window) ([]labfootprint.DeliveryRow, []labfootprint.UnsettledBoot) {
	t.Helper()
	rows, err := f.conn.Query(f.ctx, labfootprint.ReceiptsQuery(w.From, w.To))
	if err != nil {
		t.Fatalf("read receipts: %v", err)
	}
	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan a receipt: %v", err)
		}
		lines = append(lines, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read receipts: %v", err)
	}
	receipts, err := labfootprint.ParseReceipts(strings.Join(lines, "\n"))
	if err != nil {
		t.Fatalf("parse receipts: %v", err)
	}
	out, unsettled, ended := labfootprint.DeliveryOf(labfootprint.DeliveryRead{Read: true, Window: w, Receipts: receipts})
	if len(ended) > 0 {
		t.Fatalf("a boot read as ended by a later boot: %+v", ended)
	}
	return out, unsettled
}

// wantRow fails unless the read has an ingest row for k with these figures.
func wantRow(t *testing.T, rows []labfootprint.DeliveryRow, k delivery.Kind, in, out, dedup uint64, outcomes map[delivery.Outcome]uint64) {
	t.Helper()
	wantHopRow(t, rows, delivery.Ingest, k, in, out, dedup, outcomes)
}

// wantHopRow fails unless the read has a row of hop h for k with these
// figures.
func wantHopRow(t *testing.T, rows []labfootprint.DeliveryRow, h delivery.Hop, k delivery.Kind, in, out, dedup uint64, outcomes map[delivery.Outcome]uint64) {
	t.Helper()
	for _, row := range rows {
		if row.Kind != k || row.Hop != h {
			continue
		}
		if row.In != in || row.Out != out || row.Deduplicated != dedup {
			t.Fatalf("%s %s: in %d out %d dedup %d, want in %d out %d dedup %d", h, k, row.In, row.Out, row.Deduplicated, in, out, dedup)
		}
		for _, o := range delivery.OutcomesOf(h) {
			if row.Outcomes[o] != outcomes[o] {
				t.Fatalf("%s %s: %s = %d, want %d (all: %v)", h, k, o, row.Outcomes[o], outcomes[o], row.Outcomes)
			}
		}
		wantLoss, _ := delivery.Loss(in, out)
		if row.Loss == nil || *row.Loss != wantLoss {
			t.Fatalf("%s %s: loss %v, want %v", h, k, row.Loss, wantLoss)
		}
		return
	}
	t.Fatalf("no %s %s row in %+v", h, k, rows)
}

// TestLowerNeighborLongBeforeTheWindowOwnsItsGap: the boot's batch 1 was
// minted two hours before the window (the outpost was down in between), so
// batch 2 is the boot's first in it. Batch 1 is still the lower neighbor
// that owns the seqs below 2: the read finds it by seq, however long ago it
// was minted, and the window reads loss 0 rather than batch 1's items as
// missing.
func TestLowerNeighborLongBeforeTheWindowOwnsItsGap(t *testing.T) {
	r := newLedgerRig(t)
	srv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1}, r.gw)
	if err != nil {
		t.Fatalf("start bus: %v", err)
	}
	defer srv.Shutdown()
	nc := r.connect(t, srv)
	first := r.ledgered(1, 0)
	early := timestamppb.New(r.base.Add(-2 * time.Hour))
	first.Ledger.Minted, first.Groups[0].Ts, first.Logs[0].Ts = early, early, early
	r.publish(t, nc, first, r.ledgered(2, 1), r.ledgered(3, 2), r.ledgered(4, 3), r.ledgered(5, 4), r.ledgered(6, 5))
	r.waitReceipts(t, srv, 6)

	rows, unsettled := r.read(t)
	if len(unsettled) != 0 {
		t.Fatalf("unsettled %v, want the boot settled: batch 6 resolved past the window", unsettled)
	}
	for _, k := range []delivery.Kind{delivery.Metric, delivery.Log} {
		wantRow(t, rows, k, 4, 4, 0, map[delivery.Outcome]uint64{delivery.Stored: 4})
	}
}

// TestHeldBatchLandsLateAndReadsWhole: batch 1 is held in the outpost's spool
// while 2 to 5 land. Until it lands the boot is unsettled and reads no
// ratio; once it lands late, the read is loss 0.
func TestHeldBatchLandsLateAndReadsWhole(t *testing.T) {
	r := newLedgerRig(t)
	srv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1}, r.gw)
	if err != nil {
		t.Fatalf("start bus: %v", err)
	}
	defer srv.Shutdown()
	nc := r.connect(t, srv)
	r.publish(t, nc, r.ledgered(2, 0), r.ledgered(3, 0), r.ledgered(4, 0), r.ledgered(5, 0), r.ledgered(6, 0))
	r.waitReceipts(t, srv, 5)

	rows, unsettled := r.read(t)
	if len(rows) != 0 || len(unsettled) != 1 || unsettled[0] != (labfootprint.UnsettledBoot{Outpost: ledgerOutpost, Boot: ledgerBoot}) {
		t.Fatalf("before batch 1 lands: rows %+v unsettled %v, want no ratio and the boot named", rows, unsettled)
	}

	r.publish(t, nc, r.ledgered(1, 0), r.ledgered(7, 6))
	r.waitReceipts(t, srv, 7)
	rows, unsettled = r.read(t)
	if len(unsettled) != 0 {
		t.Fatalf("unsettled %v after batch 1 landed", unsettled)
	}
	for _, k := range []delivery.Kind{delivery.Metric, delivery.Log} {
		wantRow(t, rows, k, 5, 5, 0, map[delivery.Outcome]uint64{delivery.Stored: 5})
	}
}

// logLines is how many of the outpost's self-log lines with message msg the
// store holds.
func (r ledgerRig) logLines(t *testing.T, msg string) int {
	t.Helper()
	var n int
	if err := r.conn.QueryRow(r.ctx, `select count(*) from outpost_log where message = $1`, msg).Scan(&n); err != nil {
		t.Fatalf("count log lines: %v", err)
	}
	return n
}
