package storage_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// settleRig is a component with a line-protocol driver attached on an outpost,
// whose set-input binding settles as settle declares.
type settleRig struct {
	ctx   context.Context
	gw    *storage.PG
	conn  *pgx.Conn
	actor string
}

func newSettleRig(t *testing.T, settle string) *settleRig {
	t.Helper()
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	all := scope.Set{All: true}
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "switcher"}, all, all, all, all, all); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: "edge"}, all, all); err != nil {
		t.Fatal(err)
	}
	settleField := ""
	if settle != "" {
		settleField = `, "settle": ` + settle
	}
	spec := fmt.Sprintf(`{"version": 1, "transport": "tcp",
		"inputs": [{"name": "host", "kind": "string", "required": true}, {"name": "port", "kind": "number", "default": "4998"}],
		"polls": [{"name": "status", "schedule": {"every": "30s"}, "request": {"line": "GET INPUT"},
			"emits": [{"name": "video-input", "extract": {"regex": "^INPUT (\\S+)$"}}]}],
		"commands": [{"command_type": "set-input", "request": {"line": "SET INPUT ${value}"}%s}]}`, settleField)
	if _, err := gw.CreateDriver(ctx, "", storage.Driver{Name: "settle-proto", Label: "Settle Proto", Version: "1.0.0", Spec: []byte(spec)}); err != nil {
		t.Fatalf("create driver: %v", err)
	}
	comp, drv, outpost := "switcher", "settle-proto", "edge"
	if _, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Driver: &drv, Component: &comp, Outpost: &outpost, Choice: storage.AnyOutpost,
		Inputs: map[string]string{"host": "10.20.4.60"}}, all); err != nil {
		t.Fatalf("attach: %v", err)
	}
	_, hash, prefix, err := auth.NewBearerToken()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gw.BootstrapOwner(ctx, storage.OwnerSpec{Username: "root", SecretHash: hash, Prefix: prefix}); err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close(ctx) })
	r := &settleRig{ctx: ctx, gw: gw, conn: conn}
	if err := conn.QueryRow(ctx, `select user_id from person where username = 'root'`).Scan(&r.actor); err != nil {
		t.Fatal(err)
	}
	return r
}

// issueAndDispatch issues set-input and has the outpost pull it.
func (r *settleRig) issueAndDispatch(t *testing.T, input string) int64 {
	t.Helper()
	cmd, err := r.gw.IssueCommand(r.ctx, r.actor, "component", "switcher", "set-input", "", json.RawMessage(`"`+input+`"`), nil)
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	got, err := r.gw.PendingOutpostCommands(r.ctx, "edge")
	if err != nil || len(got) != 1 || got[0].ID != cmd.ID {
		t.Fatalf("dispatch = %+v (%v), want command %d", got, err, cmd.ID)
	}
	return cmd.ID
}

func (r *settleRig) status(t *testing.T, id int64) string {
	t.Helper()
	var s string
	if err := r.conn.QueryRow(r.ctx, `select status from command where id = $1`, id).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

const valueReply = `{"from": "response", "extract": {"regex": "^INPUT (\\S+)$"}}`

// A binding that reads its reply's value settles the command on the reply,
// and the reply is recorded as an observation of the target, on the
// endpoint it came through.
func TestCommandSettlesFromItsResponse(t *testing.T) {
	t.Parallel()
	r := newSettleRig(t, valueReply)
	id := r.issueAndDispatch(t, "hdmi3")
	if err := r.gw.RecordCommandExecution(r.ctx, "edge", id, "", "INPUT hdmi3"); err != nil {
		t.Fatal(err)
	}
	if got := r.status(t, id); got != "settled" {
		t.Fatalf("status = %q, want settled from the reply", got)
	}
	latest, err := r.gw.LatestProperty(r.ctx, "switcher", "video-input", "")
	if err != nil || latest == nil || latest.Value != "hdmi3" || latest.Provenance != "observed" {
		t.Fatalf("observed video-input on the endpoint = %+v (%v), want hdmi3", latest, err)
	}
}

// A reply carrying another value, no value, or an execution error fails the
// command at once.
func TestCommandFailsOnAContraryResponse(t *testing.T) {
	t.Parallel()
	r := newSettleRig(t, valueReply)
	for _, tc := range []struct{ reply, execErr string }{
		{"INPUT hdmi1", ""},
		{"-ERR busy", ""},
		{"", "collection: line dial: connection refused"},
	} {
		id := r.issueAndDispatch(t, "hdmi3")
		if err := r.gw.RecordCommandExecution(r.ctx, "edge", id, tc.execErr, tc.reply); err != nil {
			t.Fatal(err)
		}
		if got := r.status(t, id); got != "failed" {
			t.Errorf("reply %q err %q: status = %q, want failed", tc.reply, tc.execErr, got)
		}
	}
}

// A binding whose reply only confirms settles on a matching reply and fails
// on any other.
func TestCommandSettlesFromAConfirmation(t *testing.T) {
	t.Parallel()
	r := newSettleRig(t, `{"from": "response", "success": {"regex": "^OK$"}}`)
	ok := r.issueAndDispatch(t, "hdmi2")
	if err := r.gw.RecordCommandExecution(r.ctx, "edge", ok, "", "OK"); err != nil {
		t.Fatal(err)
	}
	if got := r.status(t, ok); got != "settled" {
		t.Fatalf("confirmed: status = %q, want settled", got)
	}
	nak := r.issueAndDispatch(t, "hdmi3")
	if err := r.gw.RecordCommandExecution(r.ctx, "edge", nak, "", "NAK"); err != nil {
		t.Fatal(err)
	}
	if got := r.status(t, nak); got != "failed" {
		t.Fatalf("refused: status = %q, want failed", got)
	}
}

// A binding that settles on observation leaves the reply undecided; the
// next observation of the target on the dispatched endpoint settles it,
// though the command was issued with no instance of its own.
func TestCommandSettlesOnTheNextObservation(t *testing.T) {
	t.Parallel()
	r := newSettleRig(t, "")
	id := r.issueAndDispatch(t, "hdmi3")
	if err := r.gw.RecordCommandExecution(r.ctx, "edge", id, "", "OK"); err != nil {
		t.Fatal(err)
	}
	if got := r.status(t, id); got != "issued" {
		t.Fatalf("status after the reply = %q, want issued (observe decides)", got)
	}
	if err := r.gw.InsertPropertySamples(r.ctx, storage.PushWriter(), []storage.PropertySampleWrite{{
		OwnerKind: "component", OwnerID: "switcher", Key: "video-input", Instance: "", Value: "hdmi3", Source: "tcp",
	}}); err != nil {
		t.Fatal(err)
	}
	if got := r.status(t, id); got != "settled" {
		t.Fatalf("status after the observation = %q, want settled", got)
	}
}

// A command nothing settles is swept to timed-out once its window passes,
// without anyone issuing another.
func TestSweepTimesOutAnUnsettledCommand(t *testing.T) {
	t.Parallel()
	r := newSettleRig(t, "")
	if _, err := r.conn.Exec(r.ctx, `update command_type set settle_window_seconds = 1 where name = 'set-input'`); err != nil {
		t.Fatal(err)
	}
	id := r.issueAndDispatch(t, "hdmi3")
	if err := r.gw.SweepCommandSettlements(r.ctx); err != nil {
		t.Fatal(err)
	}
	if got := r.status(t, id); got != "issued" {
		t.Fatalf("status inside the window = %q, want issued", got)
	}
	time.Sleep(1500 * time.Millisecond)
	if err := r.gw.SweepCommandSettlements(r.ctx); err != nil {
		t.Fatal(err)
	}
	if got := r.status(t, id); got != "timed-out" {
		t.Fatalf("status past the window = %q, want timed-out", got)
	}
}

func (r *settleRig) observedRows(t *testing.T) int {
	t.Helper()
	var n int
	if err := r.conn.QueryRow(r.ctx, `select count(*) from property p join property_type pt on pt.id = p.property_type_id
		where pt.name = 'video-input' and p.provenance = 'observed'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// A reply's value is held to the target property's validation like any
// telemetry: a value outside it fails the command and records nothing.
func TestAReplyOutsideThePropertysValuesRecordsNothing(t *testing.T) {
	t.Parallel()
	r := newSettleRig(t, valueReply)
	id := r.issueAndDispatch(t, "hdmi3")
	if err := r.gw.RecordCommandExecution(r.ctx, "edge", id, "", "INPUT <img/src=x>"); err != nil {
		t.Fatal(err)
	}
	if got := r.status(t, id); got != "failed" {
		t.Fatalf("status = %q, want failed", got)
	}
	if n := r.observedRows(t); n != 0 {
		t.Fatalf("%d observed rows written from an invalid reply, want none", n)
	}
}

// A reply repeating the current value settles its command without adding a
// row: the observed series records transitions.
func TestARepeatedReplyValueIsOneTransition(t *testing.T) {
	t.Parallel()
	r := newSettleRig(t, valueReply)
	for i := 0; i < 2; i++ {
		id := r.issueAndDispatch(t, "hdmi3")
		if err := r.gw.RecordCommandExecution(r.ctx, "edge", id, "", "INPUT hdmi3"); err != nil {
			t.Fatal(err)
		}
		if got := r.status(t, id); got != "settled" {
			t.Fatalf("command %d status = %q", i, got)
		}
	}
	if n := r.observedRows(t); n != 1 {
		t.Fatalf("%d observed rows for one value, want 1", n)
	}
}

// A reply that reaches the server after the device has already pushed a newer
// value settles its command, but never overwrites that value (#1606): the
// latest observation of the target stays the push's, not the reply's.
func TestALateReplyDoesNotOverwriteANewerObservation(t *testing.T) {
	t.Parallel()
	r := newSettleRig(t, valueReply)
	id := r.issueAndDispatch(t, "hdmi3")
	// The device's own pushes land while the exchange is still retrying.
	r.observeOn(t, "tcp", "hdmi3")
	r.observeOn(t, "tcp", "dp1")
	if err := r.gw.RecordCommandExecution(r.ctx, "edge", id, "", "INPUT hdmi3"); err != nil {
		t.Fatal(err)
	}
	if got := r.status(t, id); got != "settled" {
		t.Fatalf("status = %q, want settled from its reply", got)
	}
	latest, err := r.gw.LatestProperty(r.ctx, "switcher", "video-input", "")
	if err != nil || latest == nil || latest.Value != "dp1" {
		t.Fatalf("latest video-input = %+v (%v), want the newer push dp1", latest, err)
	}
	if n := r.observedRows(t); n != 2 {
		t.Fatalf("%d observed rows, want the two pushes and no reply row", n)
	}
}

// A redelivery moves dispatched_at past a push the device made after the
// first take, yet the first delivery's report is still accepted: the reply
// must be judged against the first delivery, or that push is overwritten
// (#1606).
func TestALateReplyAfterARedeliveryDoesNotOverwriteANewerObservation(t *testing.T) {
	t.Parallel()
	r := newSettleRig(t, valueReply)
	id := r.issueAndDispatch(t, "hdmi3")
	r.observeOn(t, "tcp", "dp1")
	// The node went silent: age both stamps past the redelivery interval, so
	// the push sits after the first take and the pull below redelivers.
	if _, err := r.conn.Exec(r.ctx, `update command set dispatched_at = dispatched_at - interval '31 seconds',
		first_dispatched_at = first_dispatched_at - interval '31 seconds' where id = $1`, id); err != nil {
		t.Fatal(err)
	}
	got, err := r.gw.PendingOutpostCommands(r.ctx, "edge")
	if err != nil || len(got) != 1 || got[0].ID != id {
		t.Fatalf("redelivery = %+v (%v), want command %d again", got, err, id)
	}
	if err := r.gw.RecordCommandExecution(r.ctx, "edge", id, "", "INPUT hdmi3"); err != nil {
		t.Fatal(err)
	}
	if got := r.status(t, id); got != "settled" {
		t.Fatalf("status = %q, want settled from its reply", got)
	}
	latest, err := r.gw.LatestProperty(r.ctx, "switcher", "video-input", "")
	if err != nil || latest == nil || latest.Value != "dp1" {
		t.Fatalf("latest video-input = %+v (%v), want the newer push dp1", latest, err)
	}
}

// An observation older than the exchange does not stop the reply being
// recorded: only one taken after the command was dispatched is newer than it.
func TestAReplyIsRecordedOverAnObservationOlderThanTheExchange(t *testing.T) {
	t.Parallel()
	r := newSettleRig(t, valueReply)
	r.observeOn(t, "tcp", "dp1")
	id := r.issueAndDispatch(t, "hdmi3")
	if err := r.gw.RecordCommandExecution(r.ctx, "edge", id, "", "INPUT hdmi3"); err != nil {
		t.Fatal(err)
	}
	latest, err := r.gw.LatestProperty(r.ctx, "switcher", "video-input", "")
	if err != nil || latest == nil || latest.Value != "hdmi3" {
		t.Fatalf("latest video-input = %+v (%v), want the reply hdmi3", latest, err)
	}
}

// A reply that cannot be stored (a NUL byte) fails the command, and the
// execution is still recorded, so the command is not redelivered.
func TestAnUnstorableReplyStillRecordsTheExecution(t *testing.T) {
	t.Parallel()
	r := newSettleRig(t, valueReply)
	id := r.issueAndDispatch(t, "hdmi3")
	if err := r.gw.RecordCommandExecution(r.ctx, "edge", id, "", "INPUT hd\x00mi3"); err != nil {
		t.Fatal(err)
	}
	var executed bool
	if err := r.conn.QueryRow(r.ctx, `select executed_at is not null from command where id = $1`, id).Scan(&executed); err != nil {
		t.Fatal(err)
	}
	if !executed || r.status(t, id) != "failed" {
		t.Fatalf("executed %v status %q, want the execution recorded and the command failed", executed, r.status(t, id))
	}
}

// Inside the window, an observation that does not match, or one taken
// before the intent, leaves the command pending.
func TestNonEvidenceLeavesACommandPending(t *testing.T) {
	t.Parallel()
	r := newSettleRig(t, "")
	id := r.issueAndDispatch(t, "hdmi3")
	var issuedAt time.Time
	if err := r.conn.QueryRow(r.ctx, `select ts from command where id = $1`, id).Scan(&issuedAt); err != nil {
		t.Fatal(err)
	}
	for _, s := range []storage.PropertySampleWrite{
		{OwnerKind: "component", OwnerID: "switcher", Key: "video-input", Instance: "", Value: "hdmi1", Source: "tcp"},
		{OwnerKind: "component", OwnerID: "switcher", Key: "video-input", Instance: "", Value: "hdmi3", Source: "tcp", TS: issuedAt.Add(-time.Minute)},
	} {
		if err := r.gw.InsertPropertySamples(r.ctx, storage.PushWriter(), []storage.PropertySampleWrite{s}); err != nil {
			t.Fatal(err)
		}
		if got := r.status(t, id); got != "issued" {
			t.Fatalf("after %s at %v: status = %q, want still issued", s.Value, s.TS, got)
		}
	}
}

// issueQueued issues set-input with no instance and leaves it queued: no outpost
// has taken it, so it names no endpoint it was dispatched over.
func (r *settleRig) issueQueued(t *testing.T, input string) int64 {
	t.Helper()
	cmd, err := r.gw.IssueCommand(r.ctx, r.actor, "component", "switcher", "set-input", "", json.RawMessage(`"`+input+`"`), nil)
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	return cmd.ID
}

// observeOn lands an observation of video-input on one instance: from the
// rig's endpoint (tcp) through the outpost lane, as the consumer does for a task
// on it, at the empty instance with tcp its source (#2885); on any other
// instance as a push that names it.
func (r *settleRig) observeOn(t *testing.T, instance, value string) {
	t.Helper()
	w, at := storage.PushWriter(), instance
	if instance == "tcp" {
		w, at = storage.OutpostWriter("switcher", instance), ""
	}
	if err := r.gw.InsertPropertySamples(r.ctx, w, []storage.PropertySampleWrite{{
		OwnerKind: "component", OwnerID: "switcher", Key: "video-input", Instance: at, Value: value, Source: "tcp",
	}}); err != nil {
		t.Fatalf("observe %s on %s: %v", value, instance, err)
	}
}

// A queued un-instanced command (no outpost has taken it yet) is judged on the
// endpoint queued to carry it, the one whose driver binds its type, where
// that driver's observations of the target land (ADR-0456): another
// instance agreeing does not settle it, and its carrier agreeing does once the
// command is reported run (#4348), the computed verdict agreeing with the recorded one.
func TestAQueuedCommandIsJudgedOnTheEndpointQueuedToCarryIt(t *testing.T) {
	t.Parallel()
	r := newSettleRig(t, "")
	id := r.issueQueued(t, "hdmi3")
	r.observeOn(t, "aux", "hdmi3")
	if got := r.status(t, id); got != "issued" {
		t.Fatalf("after another instance agreed: status = %q, want issued", got)
	}
	r.observeOn(t, "tcp", "hdmi3")
	if got := r.status(t, id); got != "issued" {
		t.Fatalf("after its carrier agreed, the command still queued: status = %q, want issued", got)
	}
	mustExec(t, r.conn, `update command set executed_at = now() where id = $1`, id)
	r.observeOn(t, "aux", "hdmi3")
	if got := r.status(t, id); got != "issued" {
		t.Fatalf("run, and another instance agreed: status = %q, want issued", got)
	}
	r.observeOn(t, "tcp", "hdmi3")
	if got := r.status(t, id); got != "settled" {
		t.Fatalf("run, and its carrier agreed: status = %q, want settled", got)
	}
	verdict, err := r.gw.CommandSettlement(r.ctx, "component", "switcher", "set-input", "")
	if err != nil {
		t.Fatal(err)
	}
	if verdict != storage.SettlementSettled {
		t.Fatalf("computed verdict = %q, want settled, as recorded", verdict)
	}
}

// A command no outpost took never reached the device, so a reading of its
// target that disagrees is not the device's answer to it: past the window
// it times out, saying it stopped in the queue, whether its carrier had
// observed another value or nothing at all (ADR-0456, the commands page's
// "timed-out covers a command no outpost picked up").
func TestAQueuedCommandNoOutpostTookTimesOut(t *testing.T) {
	t.Parallel()
	r := newSettleRig(t, "")
	if _, err := r.conn.Exec(r.ctx, `update command_type set settle_window_seconds = 1 where name = 'set-input'`); err != nil {
		t.Fatal(err)
	}
	unanswered := r.issueQueued(t, "hdmi2")
	r.observeOn(t, "tcp", "hdmi1")
	answered := r.issueQueued(t, "hdmi3")
	time.Sleep(1500 * time.Millisecond)
	if err := r.gw.SweepCommandSettlements(r.ctx); err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{unanswered, answered} {
		var status, settledBy, reason string
		if err := r.conn.QueryRow(r.ctx, `select status, coalesce(settled_by, ''), coalesce(reason, '') from command where id = $1`, id).
			Scan(&status, &settledBy, &reason); err != nil {
			t.Fatal(err)
		}
		if status != "timed-out" || settledBy != "window" || !strings.Contains(reason, "queued for outpost edge") {
			t.Fatalf("command %d no outpost took: status %q by %q (%s), want timed-out by the window, queued for outpost edge", id, status, settledBy, reason)
		}
	}
}

// A queued command on an unplaced endpoint names the server as what did not
// take it only while server collection is on; with the setting off nothing
// would take it, and the reason says the endpoint is placed on no outpost
// (#3513).
func TestAQueuedCommandNamesTheServerOnlyWhileServerCollectionIsOn(t *testing.T) {
	t.Parallel()
	r := newSettleRig(t, "")
	if _, err := r.conn.Exec(r.ctx, `update endpoint set outpost_id = null`); err != nil {
		t.Fatal(err)
	}
	if _, err := r.conn.Exec(r.ctx, `update command_type set settle_window_seconds = 1 where name = 'set-input'`); err != nil {
		t.Fatal(err)
	}
	timedOut := func(id int64) string {
		t.Helper()
		var status, reason string
		if err := r.conn.QueryRow(r.ctx, `select status, coalesce(reason, '') from command where id = $1`, id).Scan(&status, &reason); err != nil {
			t.Fatal(err)
		}
		if status != "timed-out" {
			t.Fatalf("command %d status = %q (%s), want timed-out", id, status, reason)
		}
		return reason
	}
	on := r.issueQueued(t, "hdmi2")
	time.Sleep(1500 * time.Millisecond)
	if err := r.gw.SweepCommandSettlements(r.ctx); err != nil {
		t.Fatal(err)
	}
	if got := timedOut(on); !strings.Contains(got, "queued for the server") {
		t.Fatalf("with server collection on: %q, want it queued for the server", got)
	}
	if _, err := r.gw.UpsertSettingBinding(r.ctx, "", "platform", "collection", map[string]any{"server_enabled": false}, nil); err != nil {
		t.Fatal(err)
	}
	off := r.issueQueued(t, "hdmi3")
	time.Sleep(1500 * time.Millisecond)
	if err := r.gw.SweepCommandSettlements(r.ctx); err != nil {
		t.Fatal(err)
	}
	if got := timedOut(off); strings.Contains(got, "the server") || !strings.Contains(got, "placed on no outpost") {
		t.Fatalf("with server collection off: %q, want the endpoint placed on no outpost, no server named", got)
	}
	var comp string
	if err := r.conn.QueryRow(r.ctx, `select component_id::text from command where id = $1`, off).Scan(&comp); err != nil {
		t.Fatal(err)
	}
	if rec, err := r.gw.GetComponentCommand(r.ctx, comp, off, scope.Set{All: true}); err != nil || rec.Outpost != "" {
		t.Fatalf("read of a command queued with server collection off = %q, %v, want no collector named", rec.Outpost, err)
	}
}

// ownerLevelRig adds a display to the rig that no endpoint can command (no
// driver binds set-input on it), so an un-instanced set-input on it is an
// owner-level intent, judged on every observed instance of video-input.
func (r *settleRig) ownerLevelDisplay(t *testing.T) {
	t.Helper()
	all := scope.Set{All: true}
	if _, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: "display"}, all, all, all, all, all); err != nil {
		t.Fatal(err)
	}
	if _, err := r.conn.Exec(r.ctx, `update command_type set settle_window_seconds = 1 where name = 'set-input'`); err != nil {
		t.Fatal(err)
	}
}

// pushOn lands an observation of video-input on the display, on an
// instance its sender names.
func (r *settleRig) pushOn(t *testing.T, instance, value string) {
	t.Helper()
	if err := r.gw.InsertPropertySamples(r.ctx, storage.PushWriter(), []storage.PropertySampleWrite{{
		OwnerKind: "component", OwnerID: "display", Key: "video-input", Instance: instance, Value: value, Source: "push",
	}}); err != nil {
		t.Fatalf("push %s on %s: %v", value, instance, err)
	}
}

// issueOwnerLevel issues set-input on the display with no instance.
func (r *settleRig) issueOwnerLevel(t *testing.T, input string) int64 {
	t.Helper()
	cmd, err := r.gw.IssueCommand(r.ctx, r.actor, "component", "display", "set-input", "", json.RawMessage(`"`+input+`"`), nil)
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	return cmd.ID
}

// outcome reads a command's recorded status, what decided it, and the value
// it was decided on.
func (r *settleRig) outcome(t *testing.T, id int64) (status, settledBy, observed string) {
	t.Helper()
	var obs []byte
	if err := r.conn.QueryRow(r.ctx, `select status, coalesce(settled_by, ''), observed_value from command where id = $1`, id).
		Scan(&status, &settledBy, &obs); err != nil {
		t.Fatal(err)
	}
	return status, settledBy, string(obs)
}

// An owner-level command (one no endpoint can carry) is judged on every
// observed instance of its target (ADR-0456): an instance reporting another
// value leaves it pending, and, its run reported, the first instance that
// agrees settles it.
func TestAnOwnerLevelCommandSettlesWhenAnyInstanceAgrees(t *testing.T) {
	t.Parallel()
	r := newSettleRig(t, "")
	r.ownerLevelDisplay(t)
	id := r.issueOwnerLevel(t, "hdmi3")
	mustExec(t, r.conn, `update command set executed_at = now() where id = $1`, id)
	r.pushOn(t, "rx-1", "hdmi1")
	if got := r.status(t, id); got != "issued" {
		t.Fatalf("after a disagreeing instance: status = %q, want issued", got)
	}
	r.pushOn(t, "rx-2", "hdmi3")
	if got := r.status(t, id); got != "settled" {
		t.Fatalf("after an agreeing instance: status = %q, want settled", got)
	}
	verdict, err := r.gw.CommandSettlement(r.ctx, "component", "display", "set-input", "")
	if err != nil {
		t.Fatal(err)
	}
	if verdict != storage.SettlementSettled {
		t.Fatalf("computed verdict = %q, want settled, as recorded", verdict)
	}
}

// TestACommandNothingCarriesSaysNothingRanIt (#4348): no endpoint can carry the
// command, so it times out though an instance shows the value, and the reason
// does not say that no such reading arrived.
func TestACommandNothingCarriesSaysNothingRanIt(t *testing.T) {
	t.Parallel()
	sr := newSettleRig(t, "")
	sr.ownerLevelDisplay(t)
	mustExec(t, sr.conn, `update command_type set settle_window_seconds = 30 where name = 'set-input'`)
	id := sr.issueOwnerLevel(t, "hdmi3")
	sr.pushOn(t, "rx-1", "hdmi3")
	r := &orderRig{gw: sr.gw, conn: sr.conn}
	r.closeWindow(t, id)
	r.sweep(t)
	got, reason, _ := commandEnd(t, sr.conn, id)
	if want := "no endpoint of this component has a driver that binds set-input, so nothing ran it"; got != "timed-out" || reason != want {
		t.Fatalf("%s (%s), want timed-out (%s)", got, reason, want)
	}
}

// Past the window, an owner-level command whose target was observed on some
// instance and agreed on none failed, decided by the observation; with
// nothing observed on any instance it timed out.
func TestAnOwnerLevelCommandFailsWhenNoInstanceAgrees(t *testing.T) {
	t.Parallel()
	r := newSettleRig(t, "")
	r.ownerLevelDisplay(t)
	unanswered := r.issueOwnerLevel(t, "hdmi2")
	time.Sleep(1500 * time.Millisecond)
	if err := r.gw.SweepCommandSettlements(r.ctx); err != nil {
		t.Fatal(err)
	}
	if got := r.status(t, unanswered); got != "timed-out" {
		t.Fatalf("nothing observed: status = %q, want timed-out", got)
	}
	r.pushOn(t, "rx-1", "hdmi1")
	id := r.issueOwnerLevel(t, "hdmi3")
	time.Sleep(1500 * time.Millisecond)
	if err := r.gw.SweepCommandSettlements(r.ctx); err != nil {
		t.Fatal(err)
	}
	if status, by, observed := r.outcome(t, id); status != "failed" || by != "observation" || observed != `"hdmi1"` {
		t.Fatalf("observed otherwise: status %q by %q observed %s, want failed by the observation of hdmi1", status, by, observed)
	}
}

// An endpoint deleted after it observed the target is a retired observer:
// its last reading is frozen (nothing prunes a series' latest row), so an
// owner-level judgment leaves it out rather than settling a command on what
// a removed connection once saw (ADR-0456).
func TestARetiredObserverDoesNotSettleAnOwnerLevelCommand(t *testing.T) {
	t.Parallel()
	r := newSettleRig(t, "")
	r.ownerLevelDisplay(t)
	all := scope.Set{All: true}
	if _, err := r.conn.Exec(r.ctx, `insert into endpoint (name, transport, component, outpost_id, params) values
		('telnet', 'telnet', (select id from component where name = 'display'), (select user_id from outpost where name = 'edge'), '{"target":"10.20.4.61:23"}'::jsonb)`); err != nil {
		t.Fatal(err)
	}
	if err := r.gw.InsertPropertySamples(r.ctx, storage.OutpostWriter("display", "telnet"), []storage.PropertySampleWrite{{
		OwnerKind: "component", OwnerID: "display", Key: "video-input", Instance: "telnet", Value: "hdmi3", Source: "telnet",
	}}); err != nil {
		t.Fatalf("observe on telnet: %v", err)
	}
	if err := r.gw.DeleteEndpoint(r.ctx, r.actor, "display/telnet", all, all); err != nil {
		t.Fatalf("delete the telnet endpoint: %v", err)
	}
	r.pushOn(t, "rx-1", "hdmi1")
	id := r.issueOwnerLevel(t, "hdmi3")
	time.Sleep(1500 * time.Millisecond)
	if err := r.gw.SweepCommandSettlements(r.ctx); err != nil {
		t.Fatal(err)
	}
	if status, by, observed := r.outcome(t, id); status != "failed" || by != "observation" || observed != `"hdmi1"` {
		t.Fatalf("a retired observer agreed: status %q by %q observed %s, want failed on the live instance's hdmi1", status, by, observed)
	}
}

// An endpoint that still exists but whose driver's current spec no longer
// emits the target is a retired observer too (#1217): its last reading is as
// frozen as a deleted endpoint's, so an owner-level judgment leaves it out.
func TestADriverThatStoppedEmittingDoesNotSettleAnOwnerLevelCommand(t *testing.T) {
	t.Parallel()
	r := newSettleRig(t, "")
	r.ownerLevelDisplay(t)
	all := scope.Set{All: true}
	observer := func(key string) []byte {
		return []byte(fmt.Sprintf(`{"version": 1, "transport": "tcp",
			"inputs": [{"name": "host", "kind": "string", "required": true}],
			"polls": [{"name": "status", "schedule": {"every": "30s"}, "request": {"line": "GET INPUT"},
				"emits": [{"name": %q, "extract": {"regex": "^INPUT (\\S+)$"}}]}]}`, key))
	}
	drv, err := r.gw.CreateDriver(r.ctx, "", storage.Driver{Name: "observer-proto", Label: "Observer Proto", Version: "1.0.0", Spec: observer("video-input")})
	if err != nil {
		t.Fatal(err)
	}
	name, comp, node := "observer-proto", "display", "edge"
	if _, err := r.gw.CreateEndpoint(r.ctx, "", storage.EndpointSpec{Driver: &name, Component: &comp, Outpost: &node, Choice: storage.AnyOutpost,
		Inputs: map[string]string{"host": "10.20.4.61"}}, all); err != nil {
		t.Fatal(err)
	}
	if err := r.gw.InsertPropertySamples(r.ctx, storage.OutpostWriter("display", "tcp"), []storage.PropertySampleWrite{{
		OwnerKind: "component", OwnerID: "display", Key: "video-input", Instance: "", Value: "hdmi3", Source: "tcp",
	}}); err != nil {
		t.Fatalf("observe on tcp: %v", err)
	}
	if _, err := r.gw.UpdateDriver(r.ctx, "", drv.ID, storage.DriverPatch{Spec: observer("power-state")}); err != nil {
		t.Fatalf("drop the emit: %v", err)
	}
	r.pushOn(t, "rx-1", "hdmi1")
	id := r.issueOwnerLevel(t, "hdmi3")
	time.Sleep(1500 * time.Millisecond)
	if err := r.gw.SweepCommandSettlements(r.ctx); err != nil {
		t.Fatal(err)
	}
	if status, by, observed := r.outcome(t, id); status != "failed" || by != "observation" || observed != `"hdmi1"` {
		t.Fatalf("a driver that dropped the key agreed: status %q by %q observed %s, want failed on the live instance's hdmi1", status, by, observed)
	}
}

// A command dispatched over an endpoint is judged on that endpoint's series
// alone (#900, kept by ADR-0456): another instance agreeing does not settle
// it, and with nothing on its own endpoint it times out.
func TestADispatchedCommandIsJudgedOnItsEndpointAlone(t *testing.T) {
	t.Parallel()
	r := newSettleRig(t, "")
	if _, err := r.conn.Exec(r.ctx, `update command_type set settle_window_seconds = 1 where name = 'set-input'`); err != nil {
		t.Fatal(err)
	}
	id := r.issueAndDispatch(t, "hdmi3")
	r.observeOn(t, "aux", "hdmi3")
	if got := r.status(t, id); got != "issued" {
		t.Fatalf("after another instance agreed: status = %q, want issued", got)
	}
	time.Sleep(1500 * time.Millisecond)
	if err := r.gw.SweepCommandSettlements(r.ctx); err != nil {
		t.Fatal(err)
	}
	if got := r.status(t, id); got != "timed-out" {
		t.Fatalf("nothing on its own endpoint: status = %q, want timed-out", got)
	}
}

// A fire-and-forget command with no execution report is timed out by the
// sweep once its delivery window passes, saying where it stopped and writing
// command-timed-out; inside the window it stays issued (#1630).
func TestSweepTimesOutAFireAndForgetCommandPastItsDeliveryWindow(t *testing.T) {
	t.Parallel()
	r := newSettleRig(t, "")
	issueAt := func(age string) int64 {
		t.Helper()
		cmd, err := r.gw.IssueCommand(r.ctx, r.actor, "component", "switcher", "reboot", "", nil, nil)
		if err != nil {
			t.Fatalf("issue: %v", err)
		}
		if _, err := r.conn.Exec(r.ctx, `update command set ts = ts - $2::interval where id = $1`, cmd.ID, age); err != nil {
			t.Fatal(err)
		}
		return cmd.ID
	}
	past := issueAt("11 minutes")
	inside := issueAt("5 minutes")
	if err := r.gw.SweepCommandSettlements(r.ctx); err != nil {
		t.Fatal(err)
	}
	var reason, event string
	if err := r.conn.QueryRow(r.ctx, `select coalesce(c.reason, ''), coalesce(et.name, '') from command c
		left join event e on e.id = c.settled_event_id left join event_type et on et.id = e.event_type_id
		where c.id = $1`, past).Scan(&reason, &event); err != nil {
		t.Fatal(err)
	}
	if status, by, _ := r.outcome(t, past); status != "timed-out" || by != storage.SettledByWindow || event != "command-timed-out" {
		t.Fatalf("past its delivery window: %s by %q with event %q, want timed-out by the window with command-timed-out", status, by, event)
	}
	if reason != "no endpoint of this component has a driver that binds reboot" {
		t.Fatalf("reason = %q, want where it stopped", reason)
	}
	if status, _, _ := r.outcome(t, inside); status != "issued" {
		t.Fatalf("inside its delivery window: %s, want issued", status)
	}
}

// A reply recorded as an observation of a key a standard rule reads marks
// the member's system for evaluating, as a polled or pushed sample of it does
// (#3200 review, finding 2). The reconcile's watermark cannot be relied on to
// catch it: a property row's id is not in commit order.
func TestAReplyObservationMarksItsSystemForEvaluation(t *testing.T) {
	// Serial: the mark counter is the process's, so a parallel test's marks would count.
	r := newSettleRig(t, valueReply)
	all := scope.Set{All: true}
	if err := r.gw.UpsertStandard(r.ctx, storage.Standard{Name: "reply-std"}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.gw.SetSystemSlot(r.ctx, "", "standard", "reply-std", storage.SystemSlotSpec{Name: "switching", Quorum: new(1)}); err != nil {
		t.Fatal(err)
	}
	std := "reply-std"
	if _, err := r.gw.CreateSystem(r.ctx, "", storage.SystemSpec{Name: "reply-room", StandardID: &std}, all, all, all); err != nil {
		t.Fatal(err)
	}
	if err := r.gw.AssignSlot(r.ctx, "", "reply-room", "switching", "switcher", all, all, all, all); err != nil {
		t.Fatal(err)
	}
	fire, clear, sev := `slot.switching["video-input"] == "hdmi3"`, `slot.switching["video-input"] != "hdmi3"`, "high"
	if _, err := createBoundRule(r.ctx, r.gw, "reply-std", storage.SystemEventRuleSpec{ComponentRead: scope.Set{All: true}, SystemRead: scope.Set{All: true}, Name: "on-hdmi3",
		FireCriteria: &fire, ClearCriteria: &clear, Severity: &sev}); err != nil {
		t.Fatal(err)
	}
	if err := r.gw.SweepStandardRules(r.ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	marks := storage.StandardRuleMarkCount()
	id := r.issueAndDispatch(t, "hdmi3")
	if err := r.gw.RecordCommandExecution(r.ctx, "edge", id, "", "INPUT hdmi3"); err != nil {
		t.Fatal(err)
	}
	if r.observedRows(t) != 1 {
		t.Fatal("the reply was not recorded as an observation")
	}
	if n := storage.StandardRuleMarkCount() - marks; n != 1 {
		t.Fatalf("the reply observation marked %d systems, want its member's one", n)
	}
}
