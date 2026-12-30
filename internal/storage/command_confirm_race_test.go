package storage_test

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// TestARebootSettlesOnTheLastReadOfABatch (#4335): two reads of the outlet can
// share a batch. An on read before the outlet went off does not finish a
// reboot, though the off is in the store by the time the batch is judged.
func TestARebootSettlesOnTheLastReadOfABatch(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, tc := range []struct {
		name   string
		values []string
		want   string
	}{
		{"on, then off", []string{"on", "off"}, "issued"},
		{"off, then on", []string{"off", "on"}, "settled"},
		{"on, off, on", []string{"on", "off", "on"}, "settled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := onRig(t)
			id, _ := r.send(t, "set-outlet", `{"outlet": 1, "state": "reboot"}`, 12*time.Second)
			if err := r.gw.RecordListedExecution(ctx, r.outpost, id, "", "", false); err != nil {
				t.Fatal(err)
			}
			var task string
			if err := connectDSN(t, r.dsn).QueryRow(ctx, `select id::text from task where endpoint_id = $1::uuid and spec->>'function' = 'outlets'`, r.endpoint).Scan(&task); err != nil {
				t.Fatal(err)
			}
			b := storage.IngestBatch{Outpost: r.outpost}
			for i, value := range tc.values {
				taken := time.Now().Add(time.Duration(i-len(tc.values)) * time.Second)
				b.Groups = append(b.Groups, storage.IngestGroup{
					TaskID: task, Writer: storage.OutpostWriter(r.comp, "snmp"), CommandsRun: []int64{id},
					Properties: []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: r.comp, Key: "outlet-state", Instance: "1", Value: value, Source: "snmp", TS: taken}},
					TableRead:  &storage.TableReadWrite{Instances: []string{"1"}, ReadAt: taken},
				})
			}
			if res, err := r.gw.LandBatch(ctx, b); err != nil || len(res.Refused) > 0 {
				t.Fatalf("land: %v, refused %+v", err, res.Refused)
			}
			if got, reason, _ := commandEnd(t, connectDSN(t, r.dsn), id); got != tc.want {
				t.Fatalf("%s: %s (%s), want %s", tc.name, got, reason, tc.want)
			}
		})
	}
}

// TestAReadingLandingAsTheReportDoes (#4335): the component pushes its new
// value as it answers, so the reading and an older outpost's report land
// together. Neither can see the other's rows, and the value is pushed only
// once, so whichever comes second must wait and settle the command.
func TestAReadingLandingAsTheReportDoes(t *testing.T) {
	t.Parallel()
	r := newSettleRig(t, "")
	r.pollFrom(t, "edge", "hdmi1", time.Now().Add(-time.Hour))
	id := r.issueAndDispatch(t, "hdmi3")
	reported := make(chan error, 1)
	ctx := storage.WithLandHook(r.ctx, func(context.Context, pgx.Tx) error {
		go func() { reported <- r.gw.RecordCommandExecution(r.ctx, "edge", id, "", "") }()
		select {
		case err := <-reported: // it did not wait for the landing
			reported <- err
		case <-time.After(time.Second):
		}
		return nil
	})
	if _, err := r.gw.LandBatch(ctx, storage.IngestBatch{Outpost: "edge", Groups: []storage.IngestGroup{{
		Writer:     storage.OutpostWriter("switcher", "tcp"),
		Properties: []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: "switcher", Key: "video-input", Value: "hdmi3", Source: "tcp", TS: time.Now()}},
	}}}); err != nil {
		t.Fatal(err)
	}
	if err := <-reported; err != nil {
		t.Fatal(err)
	}
	if got, reason, _ := commandEnd(t, r.conn, id); got != "settled" {
		t.Fatalf("a push landing with the report: %s (%s), want settled", got, reason)
	}
}

// TestANoReportCommandFailsOnAnotherValue (#4348): with no report nothing
// settles the command, and one whose component still shows another value when
// the window closes fails, naming that value.
func TestANoReportCommandFailsOnAnotherValue(t *testing.T) {
	t.Parallel()
	sr := newSettleRig(t, "")
	r := &orderRig{gw: sr.gw, conn: sr.conn}
	id := sr.issueAndDispatch(t, "hdmi3")
	sr.pollFrom(t, "edge", "hdmi1", time.Now())
	r.closeWindow(t, id)
	r.sweep(t)
	if got, reason, _ := commandEnd(t, r.conn, id); got != "failed" {
		t.Fatalf("no report and another value: %s (%s), want failed", got, reason)
	}
}
