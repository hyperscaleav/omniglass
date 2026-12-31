package storage_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/jackc/pgx/v5"
)

const refusedConnect = "collection: POST http://10.20.9.20:81/api/outlets/state: dial tcp 10.20.9.20:81: connect: connection refused"

// onRig is a PDU whose outlets 1 and 2 were last read on an hour ago.
func onRig(t *testing.T) *gateRig {
	t.Helper()
	r := newGateRig(t)
	before := time.Now().Add(-time.Hour)
	for _, outlet := range []string{"1", "2"} {
		r.confirm(t, outlet, before)
		r.observe(t, outlet, "on", before)
	}
	return r
}

// send issues a command ago in the past and has the outpost pull it.
func (r *gateRig) send(t *testing.T, commandType, params string, ago time.Duration) (int64, time.Time) {
	t.Helper()
	id, at := r.issueUnsent(t, commandType, params, ago)
	if !r.queued(t, id) {
		t.Fatalf("command %d is not on the outpost's queue", id)
	}
	return id, at
}

// report is the outpost's report that running the command got execErr.
func (r *gateRig) report(t *testing.T, id int64, execErr string) {
	t.Helper()
	if err := r.gw.RecordCommandExecution(context.Background(), r.outpost, id, execErr, ""); err != nil {
		t.Fatalf("report command %d: %v", id, err)
	}
}

func commandEnd(t *testing.T, conn *pgx.Conn, id int64) (status, reason, by string) {
	t.Helper()
	if err := conn.QueryRow(context.Background(),
		`select status, coalesce(reason, ''), coalesce(settled_by, '') from command where id = $1`, id).Scan(&status, &reason, &by); err != nil {
		t.Fatal(err)
	}
	return status, reason, by
}

func wantFailedRun(t *testing.T, conn *pgx.Conn, id int64, execErr string) {
	t.Helper()
	status, reason, by := commandEnd(t, conn, id)
	if status != "failed" || by != storage.SettledByReply || reason != "the execution failed: "+execErr {
		t.Fatalf("command %d = %s by %q (%q), want failed by reply with the error", id, status, by, reason)
	}
}

// TestARefusedCommandFailsThoughTheValueAlreadyMatches (#4253): an outlet
// already on is sent on, and the send is refused. It fails at once with the
// reason, whether a matching read lands before or after the report.
func TestARefusedCommandFailsThoughTheValueAlreadyMatches(t *testing.T) {
	t.Parallel()
	for name, readFirst := range map[string]bool{"report then read": false, "read then report": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := onRig(t)
			id, issued := r.send(t, "set-outlet", `{"outlet": 1, "state": "on"}`, 100*time.Second)
			if readFirst {
				r.confirm(t, "1", issued.Add(5*time.Second))
			}
			r.report(t, id, refusedConnect)
			wantFailedRun(t, connectDSN(t, r.dsn), id, refusedConnect)
			r.confirm(t, "1", time.Now())
			if err := r.gw.SweepCommandSettlements(context.Background()); err != nil {
				t.Fatal(err)
			}
			r.status(t, "set-outlet", "1", id)
			wantFailedRun(t, connectDSN(t, r.dsn), id, refusedConnect)
		})
	}
}

// TestARetryAfterARefusalSettles (#4253): the refused command stays failed,
// and the retry that ran settles on the next read.
func TestARetryAfterARefusalSettles(t *testing.T) {
	t.Parallel()
	r := onRig(t)
	first, _ := r.send(t, "set-outlet", `{"outlet": 1, "state": "on"}`, 20*time.Second)
	r.report(t, first, refusedConnect)
	retry, issued := r.send(t, "set-outlet", `{"outlet": 1, "state": "on"}`, 10*time.Second)
	r.report(t, retry, "")
	r.confirm(t, "1", issued.Add(time.Hour))
	if status, reason := r.status(t, "set-outlet", "1", retry); status != "settled" {
		t.Fatalf("retry = %s (%s), want settled", status, reason)
	}
	wantFailedRun(t, connectDSN(t, r.dsn), first, refusedConnect)
}

// TestARefusalFailsOnlyItsOwnCommand (#4253): commands in flight on one
// component, one per outlet and two on one outlet: only the refused one fails.
func TestARefusalFailsOnlyItsOwnCommand(t *testing.T) {
	t.Parallel()
	r := onRig(t)
	ran, issued := r.send(t, "set-outlet", `{"outlet": 1, "state": "on"}`, 30*time.Second)
	refused, _ := r.send(t, "set-outlet", `{"outlet": 1, "state": "on"}`, 20*time.Second)
	other, _ := r.send(t, "set-outlet", `{"outlet": 2, "state": "on"}`, 20*time.Second)
	r.report(t, ran, "")
	r.report(t, refused, refusedConnect)
	r.report(t, other, "")
	wantFailedRun(t, connectDSN(t, r.dsn), refused, refusedConnect)
	for outlet, id := range map[string]int64{"1": ran, "2": other} {
		r.confirm(t, outlet, issued.Add(time.Hour))
		if status, reason := r.status(t, "set-outlet", outlet, id); status != "settled" {
			t.Fatalf("outlet %s = %s (%s), want settled", outlet, status, reason)
		}
	}
}

// TestARefusedRebootFailsAtOnce (#4253): a command with a through value fails
// with its own reason, not later as "no off observed".
func TestARefusedRebootFailsAtOnce(t *testing.T) {
	t.Parallel()
	r := onRig(t)
	id, _ := r.send(t, "set-outlet", `{"outlet": 1, "state": "reboot"}`, 0)
	r.report(t, id, refusedConnect)
	wantFailedRun(t, connectDSN(t, r.dsn), id, refusedConnect)
}

// TestARefusedUngatedCommand (#4253): a command with no delay and no through
// value fails on a refusal though the input already matches, and though a new
// reading matches before its report lands (#4348).
func TestARefusedUngatedCommand(t *testing.T) {
	t.Parallel()
	observe := func(t *testing.T, r *settleRig, input string) {
		t.Helper()
		if err := r.gw.InsertPropertySamples(r.ctx, storage.PushWriter(), []storage.PropertySampleWrite{{
			OwnerKind: "component", OwnerID: "switcher", Key: "video-input", Value: input, Source: "tcp",
		}}); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("already matching", func(t *testing.T) {
		t.Parallel()
		r := newSettleRig(t, "")
		observe(t, r, "hdmi3")
		id := r.issueAndDispatch(t, "hdmi3")
		if err := r.gw.RecordCommandExecution(r.ctx, "edge", id, refusedConnect, ""); err != nil {
			t.Fatal(err)
		}
		wantFailedRun(t, r.conn, id, refusedConnect)
	})
	t.Run("a new reading before the report", func(t *testing.T) {
		t.Parallel()
		r := newSettleRig(t, "")
		id := r.issueAndDispatch(t, "hdmi3")
		observe(t, r, "hdmi3")
		if err := r.gw.RecordCommandExecution(r.ctx, "edge", id, refusedConnect, ""); err != nil {
			t.Fatal(err)
		}
		wantFailedRun(t, r.conn, id, refusedConnect)
	})
}

// TestASettleableCommandThatCannotRenderFails (#4253): a command that could
// not be built was never sent, so it fails at the pull that found that.
func TestASettleableCommandThatCannotRenderFails(t *testing.T) {
	t.Parallel()
	r := newSettleRig(t, "")
	all := scope.Set{All: true}
	if _, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: "broken"}, all, all, all, all, all); err != nil {
		t.Fatal(err)
	}
	if _, err := r.gw.CreateDriver(r.ctx, "", storage.Driver{Name: "broken-proto", Label: "Broken", Version: "1.0.0", Spec: []byte(`{
		"version": 1, "transport": "tcp",
		"inputs": [{"name": "host", "kind": "string", "required": true}, {"name": "port", "kind": "number", "default": "4998"}],
		"commands": [{"command_type": "set-input", "request": {"line": "SET INPUT ${arg.missing}"}}]}`)}); err != nil {
		t.Fatal(err)
	}
	comp, drv, outpost := "broken", "broken-proto", "edge"
	if _, err := r.gw.CreateEndpoint(r.ctx, "", storage.EndpointSpec{Driver: &drv, Component: &comp, Outpost: &outpost, Choice: storage.AnyOutpost,
		Inputs: map[string]string{"host": "10.20.4.61"}}, all); err != nil {
		t.Fatal(err)
	}
	cmd, err := r.gw.IssueCommand(r.ctx, r.actor, "component", "broken", "set-input", "", json.RawMessage(`"hdmi3"`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.gw.PendingOutpostCommands(r.ctx, "edge"); err != nil {
		t.Fatal(err)
	}
	status, reason, by := commandEnd(t, r.conn, cmd.ID)
	if status != "failed" || by != storage.SettledByReply || !strings.HasPrefix(reason, "the execution failed: ") || !strings.Contains(reason, "${arg.missing}") {
		t.Fatalf("unrenderable = %s by %q (%q), want failed naming the render error", status, by, reason)
	}

	// Delivered before, it may have run then: a fault now proves nothing
	// (#4253).
	again, err := r.gw.IssueCommand(r.ctx, r.actor, "component", "broken", "set-input", "", json.RawMessage(`"hdmi2"`), nil)
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, r.conn, `update command set delivery_count = 1, first_dispatched_at = now() - interval '1 minute',
		dispatched_at = now() - interval '1 minute' where id = $1`, again.ID)
	if _, err := r.gw.PendingOutpostCommands(r.ctx, "edge"); err != nil {
		t.Fatal(err)
	}
	if status, reason, _ := commandEnd(t, r.conn, again.ID); status != "issued" {
		t.Fatalf("unrenderable on a redelivery = %s (%q), want left to its reading", status, reason)
	}

	// One that settles from its reply has no reading to wait for.
	if _, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: "mute"}, all, all, all, all, all); err != nil {
		t.Fatal(err)
	}
	if _, err := r.gw.CreateDriver(r.ctx, "", storage.Driver{Name: "broken-reply", Label: "Broken reply", Version: "1.0.0", Spec: []byte(`{
		"version": 1, "transport": "tcp",
		"inputs": [{"name": "host", "kind": "string", "required": true}, {"name": "port", "kind": "number", "default": "4998"}],
		"commands": [{"command_type": "set-input", "request": {"line": "SET INPUT ${arg.missing}"},
			"settle": {"from": "response", "success": {"regex": "OK"}}}]}`)}); err != nil {
		t.Fatal(err)
	}
	comp, drv = "mute", "broken-reply"
	if _, err := r.gw.CreateEndpoint(r.ctx, "", storage.EndpointSpec{Driver: &drv, Component: &comp, Outpost: &outpost, Choice: storage.AnyOutpost,
		Inputs: map[string]string{"host": "10.20.4.62"}}, all); err != nil {
		t.Fatal(err)
	}
	replied, err := r.gw.IssueCommand(r.ctx, r.actor, "component", "mute", "set-input", "", json.RawMessage(`"hdmi2"`), nil)
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, r.conn, `update command set delivery_count = 1, first_dispatched_at = now() - interval '1 minute',
		dispatched_at = now() - interval '1 minute' where id = $1`, replied.ID)
	if _, err := r.gw.PendingOutpostCommands(r.ctx, "edge"); err != nil {
		t.Fatal(err)
	}
	if status, reason, by := commandEnd(t, r.conn, replied.ID); status != "sent-not-confirmed" || by != storage.SettledByReply || !strings.Contains(reason, "${arg.missing}") {
		t.Fatalf("unrenderable, settling from its reply, on a redelivery = %s by %q (%q), want sent, not confirmed", status, by, reason)
	}
}

// TestALostAnswerLeavesTheReadingToDecide (#4253): nobody knows whether a
// command whose answer was lost ran, so it is not failed for that. A read
// after the report settles it, and with none it ends sent, not confirmed,
// saying the error (#4494).
func TestALostAnswerLeavesTheReadingToDecide(t *testing.T) {
	t.Parallel()
	const lost = "collection: POST http://10.20.9.20/api/outlets/state: context deadline exceeded"
	for name, confirmed := range map[string]bool{"then read": true, "then no read": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := onRig(t)
			// Reported inside the 90 s window for a read to count, or past it.
			ago := 100 * time.Second
			if confirmed {
				ago = 20 * time.Second
			}
			id, issued := r.send(t, "set-outlet", `{"outlet": 1, "state": "on"}`, ago)
			if err := r.gw.RecordUnansweredExecution(context.Background(), r.outpost, id, lost, ""); err != nil {
				t.Fatal(err)
			}
			if status, reason, _ := commandEnd(t, connectDSN(t, r.dsn), id); status == "failed" {
				t.Fatalf("a lost answer failed the command: %s", reason)
			}
			if confirmed {
				r.walk(t, "1", "on", issued.Add(time.Second))
				if status, reason := r.status(t, "set-outlet", "1", id); status != "settled" {
					t.Fatalf("confirmed = %s (%s), want settled", status, reason)
				}
				return
			}
			if status, reason := r.status(t, "set-outlet", "1", id); status != "sent-not-confirmed" || !strings.Contains(reason, lost) || !strings.Contains(reason, "not confirmed by a complete read") {
				t.Fatalf("unconfirmed = %s (%s), want sent, not confirmed", status, reason)
			}
		})
	}
}

// TestARefusalForAMissingOutletStillNamesIt (#4253): the component refuses a
// command for an outlet the reads no longer find: the failed reason names the
// absence beside the refusal.
func TestARefusalForAMissingOutletStillNamesIt(t *testing.T) {
	t.Parallel()
	r := onRig(t)
	r.exec(t, `update table_instance set missing_since = '2026-11-29 14:02+00' where instance = '1'`)
	id, _ := r.send(t, "set-outlet", `{"outlet": 1, "state": "on"}`, 0)
	r.report(t, id, "http 400: no such outlet")
	status, reason, _ := commandEnd(t, connectDSN(t, r.dsn), id)
	want := "instance 1 missing since 2026-11-29 14:02 UTC, so its last reading does not count; the execution failed: http 400: no such outlet"
	if status != "failed" || reason != want {
		t.Fatalf("command = %s (%q), want failed with %q", status, reason, want)
	}
}

// TestARedeliveryIsMarked (#4253): the outpost is told it has been handed a
// command before, and the reply of an unanswered run is kept as evidence.
func TestARedeliveryIsMarked(t *testing.T) {
	t.Parallel()
	r := onRig(t)
	id, _ := r.issueUnsent(t, "set-outlet", `{"outlet": 1, "state": "on"}`, 100*time.Second)
	pull := func() bool {
		got, err := r.gw.PendingOutpostCommands(context.Background(), r.outpost)
		if err != nil || len(got) != 1 || got[0].ID != id {
			t.Fatalf("pull = %+v, %v, want the command", got, err)
		}
		return got[0].Redelivery
	}
	if pull() {
		t.Error("first delivery marked a redelivery")
	}
	r.exec(t, `update command set dispatched_at = dispatched_at - interval '31 seconds' where id = $1`, id)
	if !pull() {
		t.Error("second delivery not marked")
	}
	if err := r.gw.RecordUnansweredExecution(context.Background(), r.outpost, id, "http 302: Found", "moved"); err != nil {
		t.Fatal(err)
	}
	var reply, status string
	if err := connectDSN(t, r.dsn).QueryRow(context.Background(), `select coalesce(reply, ''), status from command where id = $1`, id).Scan(&reply, &status); err != nil {
		t.Fatal(err)
	}
	if reply != "moved" || status != "issued" {
		t.Fatalf("reply %q, status %s, want the reply kept and the command left to its reading", reply, status)
	}
}
