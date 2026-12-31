package storage_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A command that nothing proves either way ends sent, not confirmed (#4494):
// never failed, never done.

const (
	unconfirmed = "sent-not-confirmed"
	lostErr     = "collection: line session 10.20.4.90:4998: no answer within 5s"
)

// reboots is a component whose driver binds reboot, with the settle given, on
// outpost edge; it returns a function that issues one and has it pulled.
func reboots(t *testing.T, r *settleRig, name, host, settle string) func(t *testing.T) int64 {
	t.Helper()
	all := scope.Set{All: true}
	if _, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: name}, all, all, all, all, all); err != nil {
		t.Fatal(err)
	}
	if _, err := r.gw.CreateDriver(r.ctx, "", storage.Driver{Name: name, Label: name, Version: "1.0.0", Spec: []byte(`{
		"version": 1, "transport": "tcp",
		"inputs": [{"name": "host", "kind": "string", "required": true}, {"name": "port", "kind": "number", "default": "4998"}],
		"commands": [{"command_type": "reboot", "request": {"line": "REBOOT"}` + settle + `}]}`)}); err != nil {
		t.Fatalf("create driver: %v", err)
	}
	comp, drv, outpost := name, name, "edge"
	if _, err := r.gw.CreateEndpoint(r.ctx, "", storage.EndpointSpec{Driver: &drv, Component: &comp, Outpost: &outpost, Choice: storage.AnyOutpost,
		Inputs: map[string]string{"host": host}}, all); err != nil {
		t.Fatalf("attach: %v", err)
	}
	return func(t *testing.T) int64 {
		t.Helper()
		cmd, err := r.gw.IssueCommand(r.ctx, r.actor, "component", comp, "reboot", "", nil, nil)
		if err != nil {
			t.Fatalf("issue: %v", err)
		}
		got, err := r.gw.PendingOutpostCommands(r.ctx, "edge")
		if err != nil || len(got) != 1 || got[0].ID != cmd.ID {
			t.Fatalf("pull = %+v (%v), want command %d", got, err, cmd.ID)
		}
		return cmd.ID
	}
}

func lifecycle(t *testing.T, r *settleRig, id int64) string {
	t.Helper()
	var name, msg string
	if err := r.conn.QueryRow(r.ctx, `select et.name, e.message from command c join event e on e.id = c.settled_event_id
		join event_type et on et.id = e.event_type_id where c.id = $1`, id).Scan(&name, &msg); err != nil {
		t.Fatalf("lifecycle event of command %d: %v", id, err)
	}
	return name + ": " + msg
}

func wantEnd(t *testing.T, r *settleRig, id int64, status, reasonHas string) {
	t.Helper()
	got, reason, _ := commandEnd(t, r.conn, id)
	if got != status || !strings.Contains(reason, reasonHas) {
		t.Fatalf("command %d = %s (%q), want %s with %q", id, got, reason, status, reasonHas)
	}
}

// TestACommandWithNothingToReadIsNotConfirmed: an accepted reboot and a lost
// answer both read sent, not confirmed; a refusal reads failed.
func TestACommandWithNothingToReadIsNotConfirmed(t *testing.T) {
	t.Parallel()
	r := newSettleRig(t, "")
	reboot := reboots(t, r, "display", "10.20.4.90", "")

	accepted := reboot(t)
	if err := r.gw.RecordCommandExecution(r.ctx, "edge", accepted, "", "OK"); err != nil {
		t.Fatal(err)
	}
	wantEnd(t, r, accepted, unconfirmed, "accepted")
	if ev := lifecycle(t, r, accepted); !strings.HasPrefix(ev, "command-sent-not-confirmed: command reboot sent, not confirmed") {
		t.Fatalf("event = %q", ev)
	}

	lost := reboot(t)
	if err := r.gw.RecordUnansweredExecution(r.ctx, "edge", lost, lostErr, ""); err != nil {
		t.Fatal(err)
	}
	wantEnd(t, r, lost, unconfirmed, "no answer")

	refused := reboot(t)
	if err := r.gw.RecordCommandExecution(r.ctx, "edge", refused, `device refused "REBOOT": -ERR`, ""); err != nil {
		t.Fatal(err)
	}
	wantEnd(t, r, refused, "failed", "-ERR")
}

// TestAReplyThatDecidesACommandWithNothingToRead: a good reply is done, a
// reply that does not match is failed, a lost one is not confirmed.
func TestAReplyThatDecidesACommandWithNothingToRead(t *testing.T) {
	t.Parallel()
	r := newSettleRig(t, "")
	reboot := reboots(t, r, "amp", "10.20.4.91", `, "settle": {"from": "response", "success": {"regex": "^REBOOTING$"}}`)
	for _, tc := range []struct {
		reply, execErr string
		lost           bool
		want           string
	}{
		{reply: "REBOOTING", want: "settled"},
		{reply: "BUSY", want: "failed"},
		{execErr: `device refused "REBOOT": -ERR`, want: "failed"},
		{execErr: lostErr, lost: true, want: unconfirmed},
	} {
		id := reboot(t)
		record := r.gw.RecordCommandExecution
		if tc.lost {
			record = r.gw.RecordUnansweredExecution
		}
		if err := record(r.ctx, "edge", id, tc.execErr, tc.reply); err != nil {
			t.Fatal(err)
		}
		if got := r.status(t, id); got != tc.want {
			t.Fatalf("reply %q, error %q = %s, want %s", tc.reply, tc.execErr, got, tc.want)
		}
	}
}

// TestALostReplyThatWouldDecideIsNotConfirmed: a command whose reply was to
// decide, with its answer lost.
func TestALostReplyThatWouldDecideIsNotConfirmed(t *testing.T) {
	t.Parallel()
	r := newSettleRig(t, valueReply)
	id := r.issueAndDispatch(t, "hdmi3")
	if err := r.gw.RecordUnansweredExecution(r.ctx, "edge", id, lostErr, ""); err != nil {
		t.Fatal(err)
	}
	wantEnd(t, r, id, unconfirmed, "no answer")
	verdict, err := r.gw.CommandSettlement(r.ctx, "component", "switcher", "set-input", "")
	if err != nil || string(verdict) != unconfirmed {
		t.Fatalf("settlement = %q (%v), want %s", verdict, err, unconfirmed)
	}
}

// TestAReplyTheServerCannotProcessIsNotConfirmed: the write of the reply's
// value fails, so nothing is known.
func TestAReplyTheServerCannotProcessIsNotConfirmed(t *testing.T) {
	t.Parallel()
	r := newSettleRig(t, valueReply)
	id := r.issueAndDispatch(t, "hdmi3")
	mustExec(t, r.conn, `create function refuse_observed() returns trigger language plpgsql as
		$$ begin if new.provenance = 'observed' then raise exception 'no'; end if; return new; end $$`)
	mustExec(t, r.conn, `create trigger refuse_observed before insert on property for each row execute function refuse_observed()`)
	if err := r.gw.RecordCommandExecution(r.ctx, "edge", id, "", "INPUT hdmi3"); err != nil {
		t.Fatal(err)
	}
	wantEnd(t, r, id, unconfirmed, "could not be judged")
}

// TestALostAnswerWithNoReadingIsNotConfirmed: the reading decides, and none
// comes before the window closes. With a good answer it stays timed out.
func TestALostAnswerWithNoReadingIsNotConfirmed(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		lost, stale, before, after, silent bool
		want                               string
	}{
		"lost, nothing read":        {lost: true, want: unconfirmed},
		"lost, only an old reading": {lost: true, stale: true, want: unconfirmed},
		"answered, nothing read":    {want: "timed-out"},
		// A lost answer never reads as failed: not from a value read
		// before the run, and not from one read after it.
		"lost, another value read before the run": {lost: true, before: true, want: unconfirmed},
		"lost, another value read after the run":  {lost: true, after: true, want: unconfirmed},
		// An outpost that never reports: nobody knows that it was sent.
		"never reported, nothing read":   {silent: true, want: "timed-out"},
		"never reported, an old reading": {stale: true, silent: true, want: "timed-out"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newSettleRig(t, "")
			if tc.stale {
				r.observeOn(t, "", "hdmi1")
				mustExec(t, r.conn, `update property set ts = ts - interval '1 hour' where provenance = 'observed'`)
			}
			id := r.issueAndDispatch(t, "hdmi3")
			if tc.before {
				r.observeOn(t, "", "hdmi1")
			}
			record := r.gw.RecordCommandExecution
			execErr := ""
			if tc.lost {
				record, execErr = r.gw.RecordUnansweredExecution, lostErr
			}
			if !tc.silent {
				if err := record(r.ctx, "edge", id, execErr, ""); err != nil {
					t.Fatal(err)
				}
			}
			if tc.after {
				r.observeOn(t, "", "hdmi1")
			}
			if got := r.status(t, id); got != "issued" {
				t.Fatalf("status = %s, want it left to a reading", got)
			}
			mustExec(t, r.conn, `update command set ts = ts - interval '1 hour', executed_at = executed_at - interval '1 hour' where id = $1`, id)
			mustExec(t, r.conn, `update property set ts = ts - interval '1 hour' where command_id = $1`, id)
			if err := r.gw.SweepCommandSettlements(r.ctx); err != nil {
				t.Fatal(err)
			}
			wantEnd(t, r, id, tc.want, "")
		})
	}
}

// TestAnEarlierDeliveryOfAnUnrenderableCommandIsNotAFailure: a repeat delivery
// whose request cannot be built may have gone out before.
func TestAnEarlierDeliveryOfAnUnrenderableCommandIsNotAFailure(t *testing.T) {
	t.Parallel()
	r := newSettleRig(t, "")
	all := scope.Set{All: true}
	if _, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: "broken"}, all, all, all, all, all); err != nil {
		t.Fatal(err)
	}
	if _, err := r.gw.CreateDriver(r.ctx, "", storage.Driver{Name: "broken-reboot", Label: "Broken", Version: "1.0.0", Spec: []byte(`{
		"version": 1, "transport": "tcp",
		"inputs": [{"name": "host", "kind": "string", "required": true}, {"name": "port", "kind": "number", "default": "4998"}],
		"commands": [{"command_type": "reboot", "request": {"line": "REBOOT ${arg.missing}"}}]}`)}); err != nil {
		t.Fatal(err)
	}
	comp, drv, outpost := "broken", "broken-reboot", "edge"
	if _, err := r.gw.CreateEndpoint(r.ctx, "", storage.EndpointSpec{Driver: &drv, Component: &comp, Outpost: &outpost, Choice: storage.AnyOutpost,
		Inputs: map[string]string{"host": "10.20.4.92"}}, all); err != nil {
		t.Fatal(err)
	}
	cmd, err := r.gw.IssueCommand(r.ctx, r.actor, "component", comp, "reboot", "", json.RawMessage(nil), nil)
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, r.conn, `update command set delivery_count = 1, first_dispatched_at = $2, dispatched_at = $2 where id = $1`,
		cmd.ID, time.Now().Add(-time.Minute))
	if _, err := r.gw.PendingOutpostCommands(context.Background(), "edge"); err != nil {
		t.Fatal(err)
	}
	wantEnd(t, r, cmd.ID, unconfirmed, "an earlier delivery may have gone out")
}
