package storage_test

import (
	"context"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// walk lands one complete read of the outlet table through the ingest, taken
// by the outpost at taken and arriving now, that found outlet at value.
func (r *gateRig) walk(t *testing.T, outlet, value string, taken time.Time) {
	t.Helper()
	ctx := context.Background()
	var task string
	if err := connectDSN(t, r.dsn).QueryRow(ctx, `select id::text from task where endpoint_id = $1::uuid and spec->>'function' = 'outlets'`, r.endpoint).Scan(&task); err != nil {
		t.Fatal(err)
	}
	res, err := r.gw.LandBatch(ctx, storage.IngestBatch{Groups: []storage.IngestGroup{{
		TaskID: task, Writer: storage.OutpostWriter(r.comp, "snmp"),
		Properties: []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: r.comp, Key: "outlet-state", Instance: outlet, Value: value, Source: "snmp", TS: taken}},
		TableRead:  &storage.TableReadWrite{Instances: []string{outlet}, ReadAt: taken},
	}}})
	if err != nil || len(res.Refused) > 0 {
		t.Fatalf("land the walk: %v, refused %+v", err, res.Refused)
	}
}

// TestAReadTakenBeforeTheRunConfirmsNothing (#4335): the outlet was read on,
// the outpost then ran the command, and a lost link held the read back until
// after the report. The component did nothing, so the command is not done.
func TestAReadTakenBeforeTheRunConfirmsNothing(t *testing.T) {
	t.Parallel()
	r := onRig(t)
	id, issued := r.send(t, "set-outlet", `{"outlet": 1, "state": "on"}`, 20*time.Second)
	taken := issued.Add(time.Second)
	r.report(t, id, "")
	r.walk(t, "1", "on", taken)
	if err := r.gw.SweepCommandSettlements(context.Background()); err != nil {
		t.Fatal(err)
	}
	if status, reason := r.status(t, "set-outlet", "1", id); status != "issued" {
		t.Fatalf("a read taken before the run: %s (%s), want still issued", status, reason)
	}
}

// TestAMatchingReadingWithNoReportNeverSettles (#4348): the input already
// matches and no outpost ever reports running the command, so it times out.
func TestAMatchingReadingWithNoReportNeverSettles(t *testing.T) {
	t.Parallel()
	r := newSettleRig(t, "")
	if _, err := r.conn.Exec(r.ctx, `update command_type set settle_window_seconds = 1 where name = 'set-input'`); err != nil {
		t.Fatal(err)
	}
	if err := r.gw.InsertPropertySamples(r.ctx, storage.PushWriter(), []storage.PropertySampleWrite{{
		OwnerKind: "component", OwnerID: "switcher", Key: "video-input", Value: "hdmi3", Source: "tcp",
	}}); err != nil {
		t.Fatal(err)
	}
	id := r.issueAndDispatch(t, "hdmi3")
	time.Sleep(1500 * time.Millisecond)
	if err := r.gw.SweepCommandSettlements(r.ctx); err != nil {
		t.Fatal(err)
	}
	if status, reason, _ := commandEnd(t, r.conn, id); status != "timed-out" {
		t.Fatalf("no report: %s (%s), want timed-out", status, reason)
	}
}
