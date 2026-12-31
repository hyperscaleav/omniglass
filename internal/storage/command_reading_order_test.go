package storage_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// walkFrom lands one complete read of the outlet table through the ingest,
// arriving now, that found outlet at value: taken at taken by outpost, which
// says it had run the commands ran first (nil for one that sends no ids).
func (r *gateRig) walkFrom(t *testing.T, outpost, outlet, value string, taken time.Time, ran ...int64) {
	t.Helper()
	ctx := context.Background()
	var task string
	if err := connectDSN(t, r.dsn).QueryRow(ctx, `select id::text from task where endpoint_id = $1::uuid and spec->>'function' = 'outlets'`, r.endpoint).Scan(&task); err != nil {
		t.Fatal(err)
	}
	res, err := r.gw.LandBatch(ctx, storage.IngestBatch{Outpost: outpost, Groups: []storage.IngestGroup{{
		TaskID: task, Writer: storage.OutpostWriter(r.comp, "snmp"), CommandsRun: ran,
		Properties: []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: r.comp, Key: "outlet-state", Instance: outlet, Value: value, Source: "snmp", TS: taken}},
		TableRead:  &storage.TableReadWrite{Instances: []string{outlet}, ReadAt: taken},
	}}})
	if err != nil || len(res.Refused) > 0 {
		t.Fatalf("land the walk: %v, refused %+v", err, res.Refused)
	}
}

// walk is walkFrom the rig's own outpost, which sends no ids.
func (r *gateRig) walk(t *testing.T, outlet, value string, taken time.Time) {
	t.Helper()
	r.walkFrom(t, r.outpost, outlet, value, taken)
}

// pollFrom lands one read of the switcher's input through the ingest, as walkFrom
// does for a table.
func (r *settleRig) pollFrom(t *testing.T, outpost, value string, taken time.Time, ran ...int64) {
	t.Helper()
	if _, err := r.gw.LandBatch(r.ctx, storage.IngestBatch{Outpost: outpost, Groups: []storage.IngestGroup{{
		Writer: storage.OutpostWriter("switcher", "tcp"), CommandsRun: ran,
		Properties: []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: "switcher", Key: "video-input", Value: value, Source: "tcp", TS: taken}},
	}}}); err != nil {
		t.Fatalf("land the poll: %v", err)
	}
}

// orderRig is one component whose value already is what each command asks
// for, so only the order of the reading and the run can tell a command that
// worked from one that did nothing.
type orderRig struct {
	gw      *storage.PG
	conn    *pgx.Conn
	outpost string
	send    func(*testing.T) int64
	read    func(t *testing.T, outpost string, taken time.Time, ran ...int64)
}

// orderRigs is the two ways an outpost reads a value: a row of a table, which
// a settle delay needs, and a value polled alone.
var orderRigs = map[string]func(*testing.T) *orderRig{
	"table row": func(t *testing.T) *orderRig {
		r := onRig(t)
		return &orderRig{gw: r.gw, conn: connectDSN(t, r.dsn), outpost: r.outpost,
			send: func(t *testing.T) int64 {
				id, _ := r.send(t, "set-outlet", `{"outlet": 1, "state": "on"}`, 0)
				return id
			},
			read: func(t *testing.T, outpost string, taken time.Time, ran ...int64) {
				r.walkFrom(t, outpost, "1", "on", taken, ran...)
			}}
	},
	"polled value": func(t *testing.T) *orderRig {
		r := newSettleRig(t, "")
		r.pollFrom(t, "edge", "hdmi3", time.Now().Add(-time.Hour))
		return &orderRig{gw: r.gw, conn: r.conn, outpost: "edge",
			send: func(t *testing.T) int64 { return r.issueAndDispatch(t, "hdmi3") },
			read: func(t *testing.T, outpost string, taken time.Time, ran ...int64) {
				r.pollFrom(t, outpost, "hdmi3", taken, ran...)
			}}
	},
}

// report is the outpost's report on the command, nothing for none.
func (r *orderRig) report(t *testing.T, id int64, how string, listed bool) {
	t.Helper()
	ctx := context.Background()
	var execErr string
	switch how {
	case "none":
		return
	case "refused":
		execErr = refusedConnect
	case "unanswered":
		execErr = "collection: context deadline exceeded"
	}
	var err error
	switch {
	case listed:
		err = r.gw.RecordListedExecution(ctx, r.outpost, id, execErr, "", how == "unanswered")
	case how == "unanswered":
		err = r.gw.RecordUnansweredExecution(ctx, r.outpost, id, execErr, "")
	default:
		err = r.gw.RecordCommandExecution(ctx, r.outpost, id, execErr, "")
	}
	if err != nil {
		t.Fatalf("report %s: %v", how, err)
	}
}

// closeWindow moves the command, and what has happened to it, far enough back
// that its settle window has closed.
func (r *orderRig) closeWindow(t *testing.T, id int64) {
	t.Helper()
	mustExec(t, r.conn, `update command set ts = ts - interval '10 minutes', executed_at = executed_at - interval '10 minutes',
		confirmed_at = confirmed_at - interval '10 minutes' where id = $1 and status = 'issued'`, id)
	mustExec(t, r.conn, `update property set ts = ts - interval '10 minutes' where command_id = $1`, id)
}

func (r *orderRig) sweep(t *testing.T) {
	t.Helper()
	if err := r.gw.SweepCommandSettlements(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// TestAReadingConfirmsOnlyACommandThatRanBeforeIt (#4335, #4348) is every
// report by every reading by both kinds of outpost: a new one sends the ids of
// the commands it had run with each reading, an old one sends none. The value
// matches throughout. A reading confirms a command only once the run is
// reported, only if it was taken after the run, and only inside the window.
// An old outpost's reading that arrives after the report is taken as after the
// run, as it always was: nothing it sends says otherwise.
func TestAReadingConfirmsOnlyACommandThatRanBeforeIt(t *testing.T) {
	t.Parallel()
	const settled, failed, timedOut, unconfirmed = "settled", "failed", "timed-out", "sent-not-confirmed"
	readings := []string{"none", "before the run", "before the run, held back", "after the run", "after the run, ahead of the report", "after the window"}
	// want is by report, then by reading: the old outpost's end, the new one's.
	type ends struct{ old, new string }
	never := ends{timedOut, timedOut}
	refused := ends{failed, failed}
	decided := []ends{never, never, {settled, timedOut}, {settled, settled}, {timedOut, settled}, never}
	// A lost answer that no reading decides is not confirmed (#4494).
	noProof := ends{unconfirmed, unconfirmed}
	lost := []ends{noProof, noProof, {settled, unconfirmed}, {settled, settled}, {unconfirmed, settled}, noProof}
	want := map[string][]ends{
		"none":       {never, never, never, never, never, never},
		"ran":        decided,
		"refused":    {refused, refused, refused, refused, refused, refused},
		"unanswered": lost,
	}
	for kind, rig := range orderRigs {
		for _, listed := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/new outpost %v", kind, listed), func(t *testing.T) {
				t.Parallel()
				r := rig(t)
				for _, report := range []string{"none", "ran", "refused", "unanswered"} {
					for i, reading := range readings {
						id := r.send(t)
						taken := time.Now()
						after := func() []int64 {
							if listed {
								return []int64{id}
							}
							return nil
						}
						switch reading {
						case "before the run":
							r.read(t, r.outpost, taken)
						case "after the run, ahead of the report":
							r.read(t, r.outpost, taken, after()...)
						}
						r.report(t, id, report, listed)
						switch reading {
						case "before the run, held back":
							r.read(t, r.outpost, taken)
						case "after the run":
							r.read(t, r.outpost, time.Now(), after()...)
						}
						inside, _, _ := commandEnd(t, r.conn, id)
						r.closeWindow(t, id)
						if reading == "after the window" {
							r.read(t, r.outpost, time.Now(), after()...)
						}
						r.sweep(t)
						end := want[report][i].old
						if listed {
							end = want[report][i].new
						}
						got, reason, _ := commandEnd(t, r.conn, id)
						if got != end {
							t.Errorf("report %s, reading %s: %s (%s), want %s", report, reading, got, reason, end)
						}
						// What settles or fails does so as the proof arrives, not
						// when the window closes.
						if end != timedOut && end != unconfirmed && inside != end {
							t.Errorf("report %s, reading %s: %s while the window was open, want %s at once", report, reading, inside, end)
						}
						if report == "none" && !strings.Contains(reason, "report") {
							t.Errorf("report none, reading %s: reason %q, want it to say no run was reported", reading, reason)
						}
					}
				}
			})
		}
	}
}

// TestAnotherOutpostsReadingConfirmsAfterTheReport (#4335, the architect's
// ruling of 2026-12-30): an outpost that did not run the command cannot list
// it, so the server decides: its reading counts once it arrives after the
// report, and not before.
func TestAnotherOutpostsReadingConfirmsAfterTheReport(t *testing.T) {
	t.Parallel()
	for kind, rig := range orderRigs {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			r := rig(t)
			id := r.send(t)
			r.read(t, "edge-reader", time.Now())
			r.report(t, id, "ran", true)
			if got, reason, _ := commandEnd(t, r.conn, id); got != "issued" {
				t.Fatalf("another outpost's reading before the report: %s (%s), want still issued", got, reason)
			}
			r.read(t, "edge-reader", time.Now())
			if got, reason, _ := commandEnd(t, r.conn, id); got != "settled" {
				t.Fatalf("another outpost's reading after the report: %s (%s), want settled", got, reason)
			}
		})
	}
}

// TestAReadingListsOneOfTwoCommands (#4335): two commands to one component,
// close together. The reading between their runs settles the first alone.
func TestAReadingListsOneOfTwoCommands(t *testing.T) {
	t.Parallel()
	r := onRig(t)
	conn := connectDSN(t, r.dsn)
	first, _ := r.send(t, "set-outlet", `{"outlet": 1, "state": "on"}`, 0)
	second, _ := r.send(t, "set-outlet", `{"outlet": 1, "state": "on"}`, 0)
	ctx := context.Background()
	for _, id := range []int64{first, second} {
		if err := r.gw.RecordListedExecution(ctx, r.outpost, id, "", "", false); err != nil {
			t.Fatal(err)
		}
	}
	for i, step := range []struct {
		ran  []int64
		want [2]string
	}{
		{nil, [2]string{"issued", "issued"}},
		{[]int64{first}, [2]string{"settled", "issued"}},
		{[]int64{first, second}, [2]string{"settled", "settled"}},
	} {
		r.walkFrom(t, r.outpost, "1", "on", time.Now(), step.ran...)
		a, _, _ := commandEnd(t, conn, first)
		b, _, _ := commandEnd(t, conn, second)
		if got := [2]string{a, b}; got != step.want {
			t.Fatalf("reading %d, listing %v: %v, want %v", i, step.ran, got, step.want)
		}
	}
}

// TestALateOrRepeatedReportChangesNothing (#4335): a report that comes after
// the window closed settles nothing, whether the command was ended by then or
// not, and a second copy of a report is refused.
func TestALateOrRepeatedReportChangesNothing(t *testing.T) {
	t.Parallel()
	for kind, rig := range orderRigs {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			r := rig(t)
			for _, listed := range []bool{false, true} {
				id := r.send(t)
				r.closeWindow(t, id)
				r.report(t, id, "ran", listed)
				r.sweep(t)
				// A table row says first that no read confirmed it.
				why := map[string]string{"table row": "not confirmed by a complete read", "polled value": "only after its"}[kind]
				if got, reason, _ := commandEnd(t, r.conn, id); got != "timed-out" || !strings.Contains(reason, why) {
					t.Fatalf("new outpost %v: a report after the window: %s (%s), want timed-out saying so", listed, got, reason)
				}

				id = r.send(t)
				r.closeWindow(t, id)
				r.sweep(t)
				_, was, _ := commandEnd(t, r.conn, id)
				r.report(t, id, "ran", listed)
				r.read(t, r.outpost, time.Now(), id)
				if got, reason, _ := commandEnd(t, r.conn, id); got != "timed-out" || reason != was {
					t.Fatalf("new outpost %v: a report on a command already timed out: %s (%s), want it as it was (%s)", listed, got, reason, was)
				}

				id = r.send(t)
				r.report(t, id, "ran", listed)
				if err := r.gw.RecordListedExecution(context.Background(), r.outpost, id, refusedConnect, "", false); err == nil {
					t.Fatal("a second report was taken")
				}
				if got, _, _ := commandEnd(t, r.conn, id); got != "issued" {
					t.Fatalf("new outpost %v: after a second report: %s, want still issued", listed, got)
				}
				r.closeWindow(t, id)
				r.sweep(t)
			}
		})
	}
}

// TestAnOutpostIsToldTheRunsStillOpen (#4335): an outpost that restarts has
// forgotten what it ran, so the server says which of its commands still wait
// for a reading, and for how long.
func TestAnOutpostIsToldTheRunsStillOpen(t *testing.T) {
	t.Parallel()
	r := orderRigs["polled value"](t)
	ctx := context.Background()
	open := func() []storage.CommandRun {
		got, err := r.gw.OpenCommandRuns(ctx, r.outpost)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	id := r.send(t)
	if got := open(); len(got) != 0 {
		t.Fatalf("before the report: %+v, want none", got)
	}
	r.report(t, id, "ran", true)
	if got := open(); len(got) != 1 || got[0].ID != id || got[0].SettleMs <= 0 {
		t.Fatalf("after the report: %+v, want command %d with time left", got, id)
	}
	if got, err := r.gw.OpenCommandRuns(ctx, "edge-other"); err != nil || len(got) != 0 {
		t.Fatalf("another outpost is told %+v (%v), want none", got, err)
	}
	r.read(t, r.outpost, time.Now(), id)
	if got := open(); len(got) != 0 {
		t.Fatalf("once settled: %+v, want none", got)
	}
}

// TestAMetricTargetIsConfirmedByAReadingAfterTheRun (#4335): a metric is held
// to the same order as a property.
func TestAMetricTargetIsConfirmedByAReadingAfterTheRun(t *testing.T) {
	t.Parallel()
	r := newTableRig(t)
	actor := r.fanCommand(t, 60)
	r.read(t, map[string]float64{"f1": 1200}, "f1")
	id := r.setFan(t, actor, "f1", 1200)
	r.read(t, map[string]float64{"f1": 1200}, "f1")
	if status, reason := r.commandOutcome(t, id); status != "issued" {
		t.Fatalf("a reading before the report: %s (%s), want still issued", status, reason)
	}
	mustExec(t, r.conn, `update command set executed_at = now() where id = $1`, id)
	r.read(t, map[string]float64{"f1": 1200}, "f1")
	if status, reason := r.commandOutcome(t, id); status != "settled" {
		t.Fatalf("a reading after the report: %s (%s), want settled", status, reason)
	}
}

// TestAReadingIsTypedAsTheStoreTypesIt: a reading not yet stored is compared
// as observedValueExpr would read it back.
func TestAReadingIsTypedAsTheStoreTypesIt(t *testing.T) {
	t.Parallel()
	conn := connectDSN(t, newSettleRig(t, "").conn.Config().ConnString())
	for _, dataType := range []string{"string", "bool", "json", ""} {
		for _, text := range []string{"true", "false", "yes", "3", "3.0", `{"a": [1, 2]}`, "null", "not json", "", `"quoted"`} {
			stored, _ := json.Marshal(text)
			var want []byte
			if err := conn.QueryRow(context.Background(), `select `+storage.ObservedValueExpr("v", "t")+` from (select $1::jsonb as v, $2::text as t) r`,
				string(stored), dataType).Scan(&want); err != nil {
				t.Fatal(err)
			}
			if got := storage.ObservedValue(stored, dataType); !storage.SameValue(got, want) {
				t.Errorf("%q as %q = %s, want %s, as the store reads it", text, dataType, got, want)
			}
		}
	}
}

// TestAMatchingReadingWithNoReportNeverSettles (#4348): the input already
// matches and no outpost ever reports running the command, so it times out.
func TestAMatchingReadingWithNoReportNeverSettles(t *testing.T) {
	t.Parallel()
	r := newSettleRig(t, "")
	if err := r.gw.InsertPropertySamples(r.ctx, storage.PushWriter(), []storage.PropertySampleWrite{{
		OwnerKind: "component", OwnerID: "switcher", Key: "video-input", Value: "hdmi3", Source: "tcp",
	}}); err != nil {
		t.Fatal(err)
	}
	id := r.issueAndDispatch(t, "hdmi3")
	// The window closes by moving everything back, not by waiting on the host.
	mustExec(t, r.conn, `update command set ts = ts - interval '10 minutes' where id = $1`, id)
	mustExec(t, r.conn, `update property set ts = ts - interval '10 minutes'`)
	if err := r.gw.SweepCommandSettlements(r.ctx); err != nil {
		t.Fatal(err)
	}
	if status, reason, _ := commandEnd(t, r.conn, id); status != "timed-out" {
		t.Fatalf("no report: %s (%s), want timed-out", status, reason)
	}
}
