package storage_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// inputAt is one reading of the switcher's input, pushed to the server when
// outpost is empty, as a webhook's is.
func (r *settleRig) inputAt(t *testing.T, outpost, value string) {
	t.Helper()
	if outpost != "" {
		r.pollFrom(t, outpost, value, time.Now())
		return
	}
	if err := r.webhook(r.ctx, value); err != nil {
		t.Fatalf("land the push: %v", err)
	}
}

func (r *settleRig) webhook(ctx context.Context, value string) error {
	_, err := r.gw.LandBatch(ctx, storage.IngestBatch{Writer: storage.PushWriter(),
		Properties: []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: "switcher", Key: "video-input", Value: value, Source: "tcp", TS: time.Now()}}})
	return err
}

// TestAChangeThatBeatsTheReportSettlesAtTheReport (#4335): a component can
// tell the server its new value, by a webhook or through another outpost,
// before the outpost that ran the command reports it, and say nothing more.
// The report settles the command on that change. Nothing else that comes
// before the report does: not a value that matched already, not a reading of
// the outpost that ran it that leaves the command out, not a change from
// before the command was handed out, and not one that has gone back since.
func TestAChangeThatBeatsTheReportSettlesAtTheReport(t *testing.T) {
	t.Parallel()
	type reading struct{ outpost, value string }
	for _, tc := range []struct {
		name   string
		held   string
		unsent bool
		before []reading
		report string
		after  []reading
		want   string
	}{
		{name: "a webhook", held: "hdmi1", before: []reading{{"", "hdmi3"}}, report: "ran", want: "settled"},
		{name: "another outpost", held: "hdmi1", before: []reading{{"edge-reader", "hdmi3"}}, report: "ran", want: "settled"},
		{name: "a first value ever", before: []reading{{"", "hdmi3"}}, report: "ran", want: "settled"},
		{name: "a webhook, then the same again", held: "hdmi1", before: []reading{{"", "hdmi3"}, {"", "hdmi3"}, {"edge", "hdmi3"}}, report: "ran", want: "settled"},
		{name: "a webhook, the answer lost", held: "hdmi1", before: []reading{{"", "hdmi3"}}, report: "unanswered", want: "settled"},
		{name: "a webhook, the run refused", held: "hdmi1", before: []reading{{"", "hdmi3"}}, report: "refused", want: "failed"},
		{name: "a webhook and no report", held: "hdmi1", before: []reading{{"", "hdmi3"}}, report: "none", want: "issued"},
		{name: "it matched already", held: "hdmi3", before: []reading{{"", "hdmi3"}, {"edge-reader", "hdmi3"}}, report: "ran", want: "issued"},
		{name: "a reading of the outpost that ran it", held: "hdmi1", before: []reading{{"edge", "hdmi3"}}, report: "ran", want: "issued"},
		{name: "a reading of the outpost that ran it, then a webhook", held: "hdmi1", before: []reading{{"edge", "hdmi3"}, {"", "hdmi3"}}, report: "ran", want: "issued"},
		{name: "it went back, and a late reading repeats it", held: "hdmi1", before: []reading{{"", "hdmi3"}, {"", "hdmi1"}}, report: "ran",
			after: []reading{{"edge", "hdmi3"}}, want: "issued"},
		{name: "before it was handed out", held: "hdmi1", unsent: true, before: []reading{{"", "hdmi3"}}, report: "ran", want: "issued"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := newSettleRig(t, "")
			o := &orderRig{gw: r.gw, conn: r.conn, outpost: "edge"}
			if tc.held != "" {
				r.pollFrom(t, "edge", tc.held, time.Now().Add(-time.Hour))
			}
			var id int64
			if tc.unsent {
				cmd, err := r.gw.IssueCommand(r.ctx, r.actor, "component", "switcher", "set-input", "", json.RawMessage(`"hdmi3"`), nil)
				if err != nil {
					t.Fatal(err)
				}
				id = cmd.ID
			} else {
				id = r.issueAndDispatch(t, "hdmi3")
			}
			for _, b := range tc.before {
				r.inputAt(t, b.outpost, b.value)
				if got, reason, _ := commandEnd(t, r.conn, id); got != "issued" {
					t.Fatalf("before the report: %s (%s), want still issued", got, reason)
				}
			}
			if tc.unsent {
				if got, err := r.gw.PendingOutpostCommands(r.ctx, "edge"); err != nil || len(got) != 1 {
					t.Fatalf("hand it out: %+v, %v", got, err)
				}
			}
			o.report(t, id, tc.report, true)
			for _, a := range tc.after {
				r.inputAt(t, a.outpost, a.value)
			}
			got, reason, _ := commandEnd(t, r.conn, id)
			if got != tc.want {
				t.Fatalf("%s (%s), want %s", got, reason, tc.want)
			}
			if got == "issued" {
				o.closeWindow(t, id)
				o.sweep(t)
				if got, reason, _ = commandEnd(t, r.conn, id); got == "settled" {
					t.Fatalf("once the window closed: %s (%s), want it not settled", got, reason)
				}
			}
		})
	}
}

// TestAChangeCountsOnATableRowAndAMetric (#4335): the same for a row of a
// table and for a metric, which another outpost reads.
func TestAChangeCountsOnATableRowAndAMetric(t *testing.T) {
	t.Parallel()
	t.Run("table row", func(t *testing.T) {
		t.Parallel()
		r := onRig(t)
		id, _ := r.send(t, "set-outlet", `{"outlet": 1, "state": "off"}`, 0)
		r.walkFrom(t, "edge-reader", "1", "off", time.Now())
		if err := r.gw.RecordListedExecution(context.Background(), r.outpost, id, "", "", false); err != nil {
			t.Fatal(err)
		}
		if got, reason, _ := commandEnd(t, connectDSN(t, r.dsn), id); got != "settled" {
			t.Fatalf("%s (%s), want settled", got, reason)
		}
	})
	t.Run("reboot", func(t *testing.T) {
		t.Parallel()
		r := onRig(t)
		id, _ := r.send(t, "set-outlet", `{"outlet": 1, "state": "reboot"}`, 12*time.Second)
		mustExec(t, connectDSN(t, r.dsn), `update command set first_dispatched_at = ts where id = $1`, id)
		r.walkFrom(t, "edge-reader", "1", "off", time.Now())
		r.walkFrom(t, "edge-reader", "1", "on", time.Now())
		if err := r.gw.RecordListedExecution(context.Background(), r.outpost, id, "", "", false); err != nil {
			t.Fatal(err)
		}
		if got, reason, _ := commandEnd(t, connectDSN(t, r.dsn), id); got != "settled" {
			t.Fatalf("%s (%s), want settled", got, reason)
		}
	})
	for held, want := range map[float64]string{900: "settled", 1200: "issued"} {
		t.Run("metric", func(t *testing.T) {
			t.Parallel()
			r := newTableRig(t)
			actor := r.fanCommand(t, 60)
			r.read(t, map[string]float64{"f1": held}, "f1")
			id := r.setFan(t, actor, "f1", 1200)
			// The rig's driver runs no command, so it is handed out by hand.
			mustExec(t, r.conn, `update command set dispatched_at = now(), first_dispatched_at = now(),
				dispatched_endpoint_id = (select id from endpoint where component = $2::uuid limit 1) where id = $1`, id, r.comp)
			if res, err := r.gw.LandBatch(r.ctx, storage.IngestBatch{Writer: storage.PushWriter(), Metrics: []storage.MetricSampleWrite{{
				OwnerKind: "component", OwnerID: r.comp, Key: "fan-speed", Instance: "f1", Source: "http", Value: 1200, TS: r.base.Add(2 * time.Minute)}}}); err != nil || len(res.Refused) > 0 {
				t.Fatalf("push: %v, refused %+v", err, res.Refused)
			}
			if err := r.gw.RecordListedExecution(r.ctx, "edge-t", id, "", "", false); err != nil {
				t.Fatal(err)
			}
			if got, reason := r.commandOutcome(t, id); got != want {
				t.Fatalf("from %v: %s (%s), want %s", held, got, reason, want)
			}
		})
	}
}

// TestAReportCommittedWhileAWebhookLands (#4335): the webhook's landing began
// before the report and is judged after it, so the report could not see the
// change. The landing settles the command.
func TestAReportCommittedWhileAWebhookLands(t *testing.T) {
	t.Parallel()
	r := newSettleRig(t, "")
	r.pollFrom(t, "edge", "hdmi1", time.Now().Add(-time.Hour))
	id := r.issueAndDispatch(t, "hdmi3")
	hold, err := connectDSN(t, r.conn.Config().ConnString()).Begin(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = hold.Rollback(r.ctx) }()
	if _, err := hold.Exec(r.ctx, `select 1 from property_observed for update`); err != nil {
		t.Fatal(err)
	}
	landed := make(chan error, 1)
	go func() { landed <- r.webhook(r.ctx, "hdmi3") }()
	awaitBlocked(t, r.conn, "the landing")
	if err := r.gw.RecordListedExecution(r.ctx, "edge", id, "", "", false); err != nil {
		t.Fatal(err)
	}
	if err := hold.Rollback(r.ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-landed; err != nil {
		t.Fatal(err)
	}
	if got, reason, _ := commandEnd(t, r.conn, id); got != "settled" {
		t.Fatalf("%s (%s), want settled", got, reason)
	}
}

// TestAnOldFlipOnAValueThatMatchedIsNoChange (#4335): another outpost sends
// two readings it held back, in one batch: the value went away and came back.
// The server already knew the value, so the batch did not change it.
func TestAnOldFlipOnAValueThatMatchedIsNoChange(t *testing.T) {
	t.Parallel()
	r := newSettleRig(t, "")
	r.pollFrom(t, "edge", "hdmi3", time.Now().Add(-time.Hour))
	id := r.issueAndDispatch(t, "hdmi3")
	b := storage.IngestBatch{Outpost: "edge-reader"}
	for i, value := range []string{"hdmi1", "hdmi3"} {
		b.Groups = append(b.Groups, storage.IngestGroup{Writer: storage.OutpostWriter("switcher", "tcp"),
			Properties: []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: "switcher", Key: "video-input", Value: value, Source: "tcp",
				TS: time.Now().Add(time.Duration(i-10) * time.Minute)}}})
	}
	if res, err := r.gw.LandBatch(r.ctx, b); err != nil || len(res.Refused) > 0 {
		t.Fatalf("land: %v, refused %+v", err, res.Refused)
	}
	if err := r.gw.RecordListedExecution(r.ctx, "edge", id, "", "", false); err != nil {
		t.Fatal(err)
	}
	if got, reason, _ := commandEnd(t, r.conn, id); got != "issued" {
		t.Fatalf("%s (%s), want still issued", got, reason)
	}
}
