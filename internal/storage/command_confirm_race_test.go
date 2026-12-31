package storage_test

import (
	"context"
	"strings"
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

// awaitBlocked waits until a query on the test's database waits on another's
// lock, so what follows is sure to run while who waits.
func awaitBlocked(t *testing.T, conn *pgx.Conn, who string) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		var waiting bool
		if err := conn.QueryRow(context.Background(), `select exists (select 1 from pg_stat_activity
			where datname = current_database() and cardinality(pg_blocking_pids(pid)) > 0)`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s never waited", who)
		}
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
		awaitBlocked(t, r.conn, "the report")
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

// TestAReportCommittedWhileAReadingLands (#4335): the report commits after the
// landing began and before its readings are judged. The report cannot see the
// value, and it is dated after the landing's own start, so the landing must
// still settle the command, and no earlier than it ran.
func TestAReportCommittedWhileAReadingLands(t *testing.T) {
	t.Parallel()
	for name, listed := range map[string]bool{"older outpost": false, "outpost that lists its runs": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newSettleRig(t, "")
			r.pollFrom(t, "edge", "hdmi1", time.Now().Add(-time.Hour))
			id := r.issueAndDispatch(t, "hdmi3")
			group := storage.IngestGroup{
				Writer:     storage.OutpostWriter("switcher", "tcp"),
				Properties: []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: "switcher", Key: "video-input", Value: "hdmi3", Source: "tcp", TS: time.Now()}},
			}
			report := r.gw.RecordCommandExecution
			if listed {
				group.CommandsRun = []int64{id}
				report = func(ctx context.Context, outpost string, id int64, execErr, reply string) error {
					return r.gw.RecordListedExecution(ctx, outpost, id, execErr, reply, false)
				}
			}

			// Holding the row the landing stamps stops it after it began.
			hold, err := connectDSN(t, r.conn.Config().ConnString()).Begin(r.ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = hold.Rollback(r.ctx) }()
			if _, err := hold.Exec(r.ctx, `select 1 from property_observed for update`); err != nil {
				t.Fatal(err)
			}
			landed := make(chan error, 1)
			go func() {
				_, err := r.gw.LandBatch(r.ctx, storage.IngestBatch{Outpost: "edge", Groups: []storage.IngestGroup{group}})
				landed <- err
			}()
			awaitBlocked(t, r.conn, "the landing")
			if err := report(r.ctx, "edge", id, "", ""); err != nil {
				t.Fatal(err)
			}
			if err := hold.Rollback(r.ctx); err != nil {
				t.Fatal(err)
			}
			if err := <-landed; err != nil {
				t.Fatal(err)
			}
			if got, reason, _ := commandEnd(t, r.conn, id); got != "settled" {
				t.Fatalf("a report committed while the reading landed: %s (%s), want settled", got, reason)
			}
			var ordered bool
			if err := r.conn.QueryRow(r.ctx, `select settled_at >= executed_at from command where id = $1`, id).Scan(&ordered); err != nil {
				t.Fatal(err)
			}
			if !ordered {
				t.Fatal("the command reads as settled before it ran")
			}
		})
	}
}

// TestANoReportCommandTimesOutOnAnotherValue (#4494): with no report nobody
// knows that the command was sent, so one whose component still shows another
// value when the window closes is timed out, never failed. The reason still
// gives the value that was read (ruled by the architect on #4494).
func TestANoReportCommandTimesOutOnAnotherValue(t *testing.T) {
	t.Parallel()
	for name, gated := range map[string]string{"plain": "", "with a settle delay": "settle_after_seconds = 1", "with a value to pass through": `settle_through = '"off"'`} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			sr := newSettleRig(t, "")
			r := &orderRig{gw: sr.gw, conn: sr.conn}
			id := sr.issueAndDispatch(t, "hdmi3")
			if gated != "" {
				mustExec(t, sr.conn, `update command set `+gated+` where id = $1`, id)
			}
			sr.pollFrom(t, "edge", "hdmi1", time.Now())
			r.closeWindow(t, id)
			r.sweep(t)
			got, reason, _ := commandEnd(t, r.conn, id)
			if got != "timed-out" || !strings.Contains(reason, "no execution report") || !strings.Contains(reason, "hdmi1") {
				t.Fatalf("no report and another value: %s (%s), want timed-out naming the value read", got, reason)
			}
		})
	}
}
