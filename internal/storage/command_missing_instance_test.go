package storage_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// fanCommand gives the table rig a command that sets one fan's speed, the
// fan named in its fan param (ADR-2877 point 9), with the given settle
// window, and an operator to issue it.
func (r *tableRig) fanCommand(t *testing.T, window int) (actor string) {
	t.Helper()
	if _, err := r.gw.CreateCommandType(r.ctx, "", storage.CommandTypeSpec{
		Name:          "set-fan",
		ParamsSchema:  []byte(`{"type": "object", "required": ["fan"], "properties": {"fan": {"type": "string"}}}`),
		InstanceParam: "fan", TargetMetricType: "fan-speed", SettleWindowSeconds: window,
	}); err != nil {
		t.Fatalf("create set-fan: %v", err)
	}
	_, hash, prefix, err := auth.NewBearerToken()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.gw.BootstrapOwner(r.ctx, storage.OwnerSpec{Username: "root", SecretHash: hash, Prefix: prefix}); err != nil {
		t.Fatal(err)
	}
	if err := r.conn.QueryRow(r.ctx, `select user_id from person where username = 'root'`).Scan(&actor); err != nil {
		t.Fatal(err)
	}
	return actor
}

func (r *tableRig) setFan(t *testing.T, actor, fan string, rpm float64) int64 {
	t.Helper()
	v, _ := json.Marshal(rpm)
	p, _ := json.Marshal(map[string]string{"fan": fan})
	cmd, err := r.gw.IssueCommand(r.ctx, actor, "component", r.comp, "set-fan", "", v, p)
	if err != nil {
		t.Fatalf("issue set-fan %s: %v", fan, err)
	}
	return cmd.ID
}

func (r *tableRig) commandOutcome(t *testing.T, id int64) (status, reason string) {
	t.Helper()
	if err := r.conn.QueryRow(r.ctx, `select status, coalesce(reason, '') from command where id = $1`, id).Scan(&status, &reason); err != nil {
		t.Fatal(err)
	}
	return status, reason
}

// A command on a missing instance is issued, but its instance's last reading
// is not evidence (ADR-2877 point 6, the architect's ruling of 2026-11-29 on
// #2890): only a live instance counts toward settlement. Fan f2 went missing
// reading 1400, so set-fan f2 to 1400 does not settle on that stale reading:
// at a zero window it is terminal at once, and its reason names the instance
// and since when it is missing. Fan f1, live, settles on the reading that
// follows its run.
func TestACommandOnAMissingInstanceDoesNotSettleOnItsStaleReading(t *testing.T) {
	t.Parallel()
	r := newTableRig(t)
	actor := r.fanCommand(t, 0)
	r.read(t, map[string]float64{"f1": 1200, "f2": 1400}, "f1", "f2")
	r.read(t, map[string]float64{"f1": 1210}, "f1")
	since := r.row(t, "f2").missingSince
	if since == nil {
		t.Fatal("f2 absent from the latest complete read is not missing")
	}

	stale := r.setFan(t, actor, "f2", 1400)
	status, reason := r.commandOutcome(t, stale)
	if status == "settled" {
		t.Fatalf("set-fan f2 settled on the missing instance's stale reading (%s)", reason)
	}
	want := "instance f2 missing since " + since.UTC().Format("2006-01-02 15:04") + " UTC"
	if status != "timed-out" || !strings.Contains(reason, want) {
		t.Fatalf("set-fan f2: status %q, reason %q; want timed-out saying %q", status, reason, want)
	}

	mustExec(t, r.conn, `update command_type set settle_window_seconds = 60 where name = 'set-fan'`)
	live := r.setFan(t, actor, "f1", 1210)
	mustExec(t, r.conn, `update command set executed_at = now() where id = $1`, live)
	r.read(t, map[string]float64{"f1": 1210}, "f1")
	if status, reason := r.commandOutcome(t, live); status != "settled" {
		t.Fatalf("set-fan f1 on a live instance: status %q (%s), want settled", status, reason)
	}
}

// Past a window, the sweep times a command on a missing instance out with the
// same reason, and one on an instance an operator ended says it ended.
func TestACommandOnAMissingInstanceTimesOutNamingIt(t *testing.T) {
	t.Parallel()
	r := newTableRig(t)
	actor := r.fanCommand(t, 1)
	r.read(t, map[string]float64{"f1": 1200, "f2": 1400, "f3": 900}, "f1", "f2", "f3")
	r.read(t, map[string]float64{"f1": 1210}, "f1")
	since := r.row(t, "f2").missingSince
	missing := r.setFan(t, actor, "f2", 1400)
	// f3 ends after its command is issued: an ended row refuses a new issue
	// (the architect's ruling of 2026-11-30 on #2910), so the command already
	// in flight is the one that says it ended.
	ended := r.setFan(t, actor, "f3", 900)
	all := scope.Set{All: true}
	if _, err := r.gw.EndInstance(r.ctx, actor, r.comp, "f3", nil, all, all); err != nil {
		t.Fatalf("end f3: %v", err)
	}
	v, _ := json.Marshal(900.0)
	p, _ := json.Marshal(map[string]string{"fan": "f3"})
	if _, err := r.gw.IssueCommand(r.ctx, actor, "component", r.comp, "set-fan", "", v, p); !errors.Is(err, storage.ErrCommandInstanceUnknown) ||
		!strings.Contains(err.Error(), "f1, f2") || strings.Contains(err.Error(), "f3,") {
		t.Fatalf("set-fan on the ended f3: %v, want ErrCommandInstanceUnknown naming f1, f2", err)
	}
	if status, _ := r.commandOutcome(t, missing); status != "issued" {
		t.Fatalf("within its window: status %q, want issued", status)
	}
	time.Sleep(1500 * time.Millisecond)
	if err := r.gw.SweepCommandSettlements(r.ctx); err != nil {
		t.Fatal(err)
	}
	want := "instance f2 missing since " + since.UTC().Format("2006-01-02 15:04") + " UTC"
	if status, reason := r.commandOutcome(t, missing); status != "timed-out" || !strings.Contains(reason, want) {
		t.Fatalf("set-fan f2 past its window: status %q, reason %q; want timed-out saying %q", status, reason, want)
	}
	if status, reason := r.commandOutcome(t, ended); status != "timed-out" || !strings.Contains(reason, "instance f3 ended") {
		t.Fatalf("set-fan f3 past its window: status %q, reason %q; want timed-out saying instance f3 ended", status, reason)
	}
}
